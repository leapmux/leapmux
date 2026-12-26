package service

import (
	"context"
	"database/sql"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const artifactDiscoveryTransferLimit = contracts.MaxArtifactSourceBytes + 64*1024

func (svc *Service) stageArtifactDiscovery(ctx context.Context, caller channel.Caller, req *leapmuxv1.StageArtifactDiscoveryRequest, _ channel.ResponseWriter) (*leapmuxv1.ArtifactDiscoveryProgress, error) {
	if !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	uploads := &svc.discoveryUploads
	switch action := req.GetAction().(type) {
	case *leapmuxv1.StageArtifactDiscoveryRequest_Start:
		return svc.startArtifactDiscoveryTransfer(ctx, caller, action.Start)
	case *leapmuxv1.StageArtifactDiscoveryRequest_CancelTransferId:
		if err := uploads.cancel(caller, artifactLaunch{}, action.CancelTransferId); err != nil {
			return nil, err
		}
		return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: action.CancelTransferId}, nil
	case *leapmuxv1.StageArtifactDiscoveryRequest_Append:
		chunk := action.Append
		received, err := uploads.append(svc.Clock, caller, artifactLaunch{}, chunk.GetTransferId(), chunk.GetOffset(), chunk.GetData(), contracts.MaxArtifactDiscoveryChunkBytes)
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: chunk.GetTransferId(), Received: received}, nil
	default:
		return nil, artifactInvalid("select a discovery transfer action")
	}
}

func (svc *Service) startArtifactDiscoveryTransfer(ctx context.Context, caller channel.Caller, request *leapmuxv1.StartArtifactDiscovery) (*leapmuxv1.ArtifactDiscoveryProgress, error) {
	size := request.GetSize()
	if request.GetMessageId() == "" || size == 0 || size > artifactDiscoveryTransferLimit {
		return nil, artifactInvalid("invalid size or digest for an artifact discovery transfer")
	}
	row, err := svc.Queries.GetArtifactDiscoveryMessage(ctx, request.GetMessageId())
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(storedArtifactFingerprint(row)) == 0) {
		return nil, errArtifactAccess
	}
	if err != nil {
		return nil, err
	}
	if !isDirectArtifactCaller(caller) {
		return nil, errArtifactAccess
	}
	upload, err := svc.discoveryUploads.start(ctx, svc.Clock, stagedUploadPrincipalOf(caller, artifactLaunch{}), row.ID, size, request.GetSha256())
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.ArtifactDiscoveryProgress{TransferId: upload.id}, nil
}

func (svc *Service) loadDiscoveryBatch(caller channel.Caller, request *leapmuxv1.DiscoverArtifactsRequest) (*leapmuxv1.ArtifactDiscoveryBatch, func(), error) {
	switch input := request.GetInput().(type) {
	case *leapmuxv1.DiscoverArtifactsRequest_Batch:
		if proto.Size(request) > contracts.MaxArtifactDiscoveryChunkBytes {
			return nil, nil, artifactInvalid("large discovery batches must use a staged transfer")
		}
		return input.Batch, func() {}, nil
	case *leapmuxv1.DiscoverArtifactsRequest_StagedTransferId:
		data, messageID, finish, err := svc.discoveryUploads.take(caller, artifactLaunch{}, input.StagedTransferId)
		if err != nil {
			return nil, nil, err
		}
		var batch leapmuxv1.ArtifactDiscoveryBatch
		if proto.Unmarshal(data, &batch) != nil || batch.GetMessageId() != messageID {
			finish()
			return nil, nil, svc.discoveryUploads.mismatch()
		}
		return &batch, finish, nil
	default:
		return nil, nil, artifactInvalid("artifact discovery requires a direct or staged batch")
	}
}
