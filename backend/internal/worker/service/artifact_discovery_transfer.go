package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	artifactDiscoveryChunkLimit    = 48 * 1024
	artifactDiscoveryTransferLimit = contracts.MaxArtifactSourceBytes + 64*1024
	maxArtifactDiscoveryTransfers  = 4
	artifactDiscoveryIdleTimeout   = 60 * time.Second
)

type artifactDiscoveryTransfers struct {
	mu     sync.Mutex
	stages map[string]*artifactDiscoveryTransfer
}

type artifactDiscoveryTransfer struct {
	id, messageID    string
	owner            userid.UserID
	lifetime         *channel.ChannelLifetime
	digest           [sha256.Size]byte
	data             []byte
	committing       bool
	progress         uint64
	timer            *quartz.Timer
	stopCancellation func() bool
}

func (stages *artifactDiscoveryTransfers) retireLocked(stage *artifactDiscoveryTransfer) {
	if stages.stages[stage.id] != stage {
		return
	}
	delete(stages.stages, stage.id)
	stage.stopStaging()
}

func (stage *artifactDiscoveryTransfer) stopStaging() {
	if stage.timer != nil {
		stage.timer.Stop()
		stage.timer = nil
	}
	if stage.stopCancellation != nil {
		stage.stopCancellation()
		stage.stopCancellation = nil
	}
}

func (stages *artifactDiscoveryTransfers) refreshLocked(stage *artifactDiscoveryTransfer, clock quartz.Clock) {
	if stage.timer != nil {
		stage.timer.Stop()
	}
	stage.progress++
	progress := stage.progress
	stage.timer = clock.AfterFunc(artifactDiscoveryIdleTimeout, func() {
		stages.mu.Lock()
		defer stages.mu.Unlock()
		if !stage.committing && stage.progress == progress {
			stages.retireLocked(stage)
		}
	})
}

func (stages *artifactDiscoveryTransfers) authorizedStageLocked(caller channel.Caller, transferID string) *artifactDiscoveryTransfer {
	stage := stages.stages[transferID]
	if stage == nil || !stage.owner.MatchesUser(caller.UserID) || stage.lifetime != caller.ChannelLifetime ||
		stage.lifetime.Context().Err() != nil {
		return nil
	}
	return stage
}

func (svc *Service) stageArtifactDiscovery(ctx context.Context, caller channel.Caller, req *leapmuxv1.StageArtifactDiscoveryRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactDiscoveryProgress, error) {
	if !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	if start := req.GetStart(); start != nil {
		return svc.startArtifactDiscoveryTransfer(ctx, caller, start)
	}
	stages := &svc.artifactTransfers
	stages.mu.Lock()
	defer stages.mu.Unlock()
	switch action := req.GetAction().(type) {
	case *leapmuxv1.StageArtifactDiscoveryRequest_CancelTransferId:
		stage := stages.authorizedStageLocked(caller, action.CancelTransferId)
		if stage == nil {
			return nil, errArtifactAccess
		}
		if stage.committing {
			return nil, artifactInvalid("artifact discovery is already committing")
		}
		stages.retireLocked(stage)
		return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: stage.id}, nil
	case *leapmuxv1.StageArtifactDiscoveryRequest_Append:
		chunk := action.Append
		stage := stages.authorizedStageLocked(caller, chunk.GetTransferId())
		if stage == nil {
			return nil, errArtifactAccess
		}
		if stage.committing {
			return nil, artifactInvalid("artifact discovery is already committing")
		}
		offset, data := chunk.GetOffset(), chunk.GetData()
		received := uint64(len(stage.data))
		if len(data) == 0 || len(data) > artifactDiscoveryChunkLimit || offset > received ||
			uint64(len(data)) > uint64(cap(stage.data))-offset {
			return nil, artifactInvalid("invalid artifact discovery chunk length or offset")
		}
		end := offset + uint64(len(data))
		if offset == received {
			stage.data = append(stage.data, data...)
			stages.refreshLocked(stage, svc.Clock)
		} else if end > received || !bytes.Equal(stage.data[offset:end], data) {
			return nil, artifactInvalid("artifact discovery chunk overlaps different data")
		}
		return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: stage.id, Received: uint64(len(stage.data))}, nil
	default:
		return nil, artifactInvalid("select a discovery transfer action")
	}
}

func (svc *Service) startArtifactDiscoveryTransfer(ctx context.Context, caller channel.Caller, request *leapmuxv1.StartArtifactDiscovery) (*leapmuxv1.ArtifactDiscoveryProgress, error) {
	size, digest := request.GetSize(), request.GetSha256()
	if request.GetMessageId() == "" || size == 0 || size > artifactDiscoveryTransferLimit || len(digest) != sha256.Size {
		return nil, artifactInvalid("invalid size or digest for an artifact discovery transfer")
	}
	row, err := svc.Queries.GetArtifactDiscoveryMessage(ctx, request.GetMessageId())
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(storedArtifactFingerprint(row)) == 0) {
		return nil, errArtifactAccess
	}
	if err != nil {
		return nil, err
	}
	stages := &svc.artifactTransfers
	stages.mu.Lock()
	defer stages.mu.Unlock()
	if !isDirectArtifactCaller(caller) || ctx.Err() != nil {
		return nil, errArtifactAccess
	}
	if len(stages.stages) >= maxArtifactDiscoveryTransfers {
		return nil, &artifactRequestError{code: codes.ResourceExhausted, message: "too many discovery transfers"}
	}
	stage := &artifactDiscoveryTransfer{
		id: id.Generate(), messageID: row.ID, owner: caller.UserID, lifetime: caller.ChannelLifetime,
		digest: [sha256.Size]byte(digest), data: make([]byte, 0, int(size)),
	}
	stage.stopCancellation = context.AfterFunc(stage.lifetime.Context(), func() {
		stages.mu.Lock()
		defer stages.mu.Unlock()
		if !stage.committing {
			stages.retireLocked(stage)
		}
	})
	if stages.stages == nil {
		stages.stages = make(map[string]*artifactDiscoveryTransfer)
	}
	stages.stages[stage.id] = stage
	stages.refreshLocked(stage, svc.Clock)
	return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: stage.id}, nil
}

func (svc *Service) loadDiscoveryBatch(caller channel.Caller, request *leapmuxv1.DiscoverArtifactsRequest) (*leapmuxv1.ArtifactDiscoveryBatch, func(), error) {
	switch input := request.GetInput().(type) {
	case *leapmuxv1.DiscoverArtifactsRequest_Batch:
		if proto.Size(request) > artifactDiscoveryChunkLimit {
			return nil, nil, artifactInvalid("large discovery batches must use a staged transfer")
		}
		return input.Batch, func() {}, nil
	case *leapmuxv1.DiscoverArtifactsRequest_StagedTransferId:
		stages := &svc.artifactTransfers
		stages.mu.Lock()
		stage := stages.authorizedStageLocked(caller, input.StagedTransferId)
		if stage == nil {
			stages.mu.Unlock()
			return nil, nil, errArtifactAccess
		}
		if stage.committing || len(stage.data) != cap(stage.data) {
			stages.mu.Unlock()
			return nil, nil, artifactInvalid("artifact discovery transfer is incomplete or already committing")
		}
		// The commit owns the bytes and keeps the transfer slot until finish.
		// An idle timeout or channel close can no longer release that slot.
		stage.committing = true
		stage.stopStaging()
		data := stage.data
		stage.data = nil
		stages.mu.Unlock()

		finish := func() {
			stages.mu.Lock()
			defer stages.mu.Unlock()
			stages.retireLocked(stage)
		}
		var batch leapmuxv1.ArtifactDiscoveryBatch
		if sha256.Sum256(data) != stage.digest || proto.Unmarshal(data, &batch) != nil ||
			batch.GetMessageId() != stage.messageID {
			finish()
			return nil, nil, artifactInvalid("artifact discovery transfer does not match its source or digest")
		}
		return &batch, finish, nil
	default:
		return nil, nil, artifactInvalid("artifact discovery requires a direct or staged batch")
	}
}
