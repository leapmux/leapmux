package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// revokeArtifactViewerLocked releases a viewer pin after direct owner admission
// or a positive Hub proof. The caller holds the lifecycle lock for this tab, and
// tabType is the stored type, because the status of the tab uses it as a key.
func (svc *Service) revokeArtifactViewerLocked(ctx context.Context, owner userid.UserID, tabType leapmuxv1.TabType, tabID string) error {
	key := newOwnedTabKey(tabType, tabID, owner.String())
	retirement, err := svc.retireTabResource(ctx, svc.Queries, key)
	if err != nil {
		return err
	}
	return svc.applyTabCloseEffects(ctx, key, retirement)
}

// errArtifactViewerReconcileOwner refuses reconciliation before the Hub
// delivers a Worker owner. A zero owner would match every blank-owner row.
var errArtifactViewerReconcileOwner = errors.New("artifact viewer reconciliation requires a Worker owner")

type artifactViewerProofCheck func(context.Context, []string, func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error

const artifactViewerProofTimeout = 15 * time.Second

// StartArtifactViewerReconciler joins positive proof polling to the Worker's
// shutdown. Its retry timer is independent of agent inventory and recovery.
func (svc *Service) StartArtifactViewerReconciler(ctx context.Context, check artifactViewerProofCheck) (func(), <-chan struct{}) {
	trigger, done := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(done)
		delay := time.Duration(0)
		timer := svc.Clock.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-trigger:
			case <-timer.C:
			}
			if ctx.Err() != nil {
				return
			}
			err := svc.reconcileArtifactViewers(ctx, check)
			if err == nil {
				delay = cleanupInterval
			} else if delay == 0 || delay == cleanupInterval {
				delay = time.Second
			} else {
				delay = min(2*delay, cleanupInterval)
			}
			timer.Stop()
			select {
			case <-timer.C:
			default:
			}
			timer.Reset(delay)
		}
	}()
	return func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}, done
}

func (svc *Service) reconcileArtifactViewers(ctx context.Context, check artifactViewerProofCheck) error {
	owner := svc.owner.Load()
	if owner == nil {
		return errArtifactViewerReconcileOwner
	}
	ownerID, ok := userid.OwnerFilter(owner.id)
	if !ok {
		return errArtifactViewerReconcileOwner
	}
	rows, err := svc.Queries.ListArtifactViewerTabIDs(ctx, db.ListArtifactViewerTabIDsParams{
		UserID:               ownerID,
		ArtifactTabType:      int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT),
		ArtifactGroupTabType: int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
	})
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(rows, contracts.MaxArtifactBatch) {
		ids := make([]string, len(batch))
		tabTypes := make(map[string]leapmuxv1.TabType, len(batch))
		for i, row := range batch {
			ids[i], tabTypes[row.TabID] = row.TabID, leapmuxv1.TabType(row.TabType)
		}
		requestCtx, cancel := context.WithTimeout(ctx, artifactViewerProofTimeout)
		err := check(requestCtx, ids, func(reply *leapmuxv1.CheckArtifactViewerRevocationsResponse) error {
			return svc.applyArtifactViewerProofs(requestCtx, owner, reply, tabTypes)
		})
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

// applyArtifactViewerProofs runs under the Hub client's registration fence
// and keeps the owner stable through each guarded deletion. tabTypes holds the
// stored type of each tab that the request asked about.
func (svc *Service) applyArtifactViewerProofs(ctx context.Context, owner *workerOwner, reply *leapmuxv1.CheckArtifactViewerRevocationsResponse, tabTypes map[string]leapmuxv1.TabType) error {
	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	if svc.owner.Load() != owner || !owner.id.Matches(reply.GetOwnerUserId()) || svc.WorkerID != reply.GetWorkerId() {
		return errors.New("artifact viewer close proof has a different registration")
	}
	for _, tabID := range reply.GetConfirmedTabIds() {
		if _, requested := tabTypes[tabID]; !requested {
			return errors.New("artifact viewer close proof contains an unrequested tab")
		}
	}
	for _, tabID := range reply.GetConfirmedTabIds() {
		if err := ctx.Err(); err != nil {
			return err
		}
		unlock := svc.creations.lock(creationKey{owner: owner.id.String(), tabID: tabID})
		err := svc.revokeArtifactViewerLocked(ctx, owner.id, tabTypes[tabID], tabID)
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}
