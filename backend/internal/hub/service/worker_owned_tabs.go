package service

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
	"google.golang.org/protobuf/types/known/emptypb"
)

// ListOwnedTabsForWorker resolves the calling worker via its bearer token (the
// same token the Worker's WebSocket stream uses) and returns every owned-tab row for that
// worker. It gives the periodic worker-side orphan reconciler a snapshot of
// `workspace_tab_owned` filtered to the calling worker.
func (s *WorkerConnectorService) ListOwnedTabsForWorker(
	ctx context.Context,
	req *leapmuxv1.ListOwnedTabsForWorkerRequest,
) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
	// The bearer resolves the worker AND its registrant, so the owner axis is
	// in hand here. Binding it in the query narrows what the response means,
	// and OwnerUserId states that owner once for the reconciler.
	w, registeredBy, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.WorkspaceTabIndex().ListOwnedByWorker(ctx, store.ListOwnedTabsByWorkerParams{
		UserID:   registeredBy,
		WorkerID: w.ID,
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("list owned tabs: %w", err))
	}
	// Each row carries only its tab: the query binds one owner, so OwnerUserId
	// below states every row's owner once, and the reconciler keys its
	// (tab_type, tab_id, user_id) comparison by that owner.
	out := make([]*leapmuxv1.WorkerTabState, 0, len(rows))
	for _, r := range rows {
		out = append(out, &leapmuxv1.WorkerTabState{
			Tab:          &leapmuxv1.TabIdent{TabType: r.TabType, TabId: r.TabID},
			ArchiveState: r.ArchiveState,
		})
	}
	return &leapmuxv1.ListOwnedTabsForWorkerResponse{
		TabStates:   out,
		OwnerUserId: registeredBy.String(),
	}, nil
}

// CheckArtifactViewerRevocations returns only positive proofs for the exact
// Worker and owner identified by the bearer.
func (s *WorkerConnectorService) CheckArtifactViewerRevocations(
	ctx context.Context,
	req *leapmuxv1.CheckArtifactViewerRevocationsRequest,
) (*leapmuxv1.CheckArtifactViewerRevocationsResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	ids := req.GetTabIds()
	if len(ids) > contracts.MaxArtifactBatch {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "too many artifact viewer IDs")
	}
	for _, tabID := range ids {
		if tabID == "" || len(tabID) > tabcreation.MaxTabIDBytes {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid artifact viewer ID")
		}
	}
	confirmed, err := s.store.ArtifactViewerLifetimes().ListRevoked(ctx, owner, worker.ID, ids)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CheckArtifactViewerRevocationsResponse{
		OwnerUserId: owner.String(), WorkerId: worker.ID, ConfirmedTabIds: confirmed,
	}, nil
}

func (s *WorkerConnectorService) CheckTabRetirement(ctx context.Context, request *leapmuxv1.CheckTabRetirementRequest) (*leapmuxv1.CheckTabRetirementResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	tabs := request.GetTabs()
	if len(tabs) > contracts.MaxArtifactBatch {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "too many tab retirement checks")
	}
	for _, tab := range tabs {
		tabID := tab.GetTabId()
		if tabID == "" || len(tabID) > tabcreation.MaxTabIDBytes {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid tab ID")
		}
	}
	manager, err := s.workerLayoutManager(ctx, owner.String())
	if err != nil {
		return nil, err
	}
	retired, err := manager.CheckTabRetirement(ctx, worker.ID, tabs)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CheckTabRetirementResponse{RetiredTabs: retired}, nil
}

func (s *WorkerConnectorService) PlaceNativeAgentTab(ctx context.Context, request *leapmuxv1.PlaceNativeAgentTabRequest) (*leapmuxv1.PublishedTab, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	manager, err := s.workerLayoutManager(ctx, owner.String())
	if err != nil {
		return nil, err
	}
	reach := s.publicationReach(owner, request.GetInitiatingWorkerId(), request.GetDirectClient() != nil)
	placement, err := manager.PlaceNativeAgentTab(ctx, worker.ID, request, reach)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeFailedPrecondition, err)
	}
	return placement, nil
}

func (s *WorkerConnectorService) RetireNativeAgentTabs(ctx context.Context, request *leapmuxv1.RetireNativeAgentTabsRequest) (*emptypb.Empty, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	manager, err := s.workerLayoutManager(ctx, owner.String())
	if err != nil {
		return nil, err
	}
	if err := manager.RetireNativeAgentTabs(ctx, worker.ID, request.GetRetiredRoot()); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &emptypb.Empty{}, nil
}

func (s *WorkerConnectorService) workerLayoutManager(ctx context.Context, owner string) (*crdt.Manager, error) {
	if s.crdtRegistry == nil {
		return nil, connect.NewError(connect.CodeInternal, "the Worker layout is not configured")
	}
	manager, err := s.crdtRegistry.Get(ctx, owner)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return manager, nil
}

func (s *WorkerConnectorService) ReserveCheckoutPin(ctx context.Context, _ *leapmuxv1.ReserveCheckoutPinRequest) (*leapmuxv1.ReserveCheckoutPinResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	ws := s.store.Workspaces()
	if err := ws.ExpirePinReservations(ctx, now.UnixMilli()); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	pin := store.PinReservation{OwnerUserID: owner, WorkerID: worker.ID, PinID: id.Generate(), ExpiresMS: now.Add(10 * time.Minute).UnixMilli()}
	if err := ws.ReservePin(ctx, pin); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.ReserveCheckoutPinResponse{OwnerUserId: owner.String(), PinId: pin.PinID}, nil
}

func (s *WorkerConnectorService) CheckPinRetirement(ctx context.Context, req *leapmuxv1.CheckPinRetirementRequest) (*leapmuxv1.CheckPinRetirementResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	ids := req.GetPinIds()
	if len(ids) == 0 || len(ids) > contracts.MaxArtifactBatch {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid pin count")
	}
	seen := make(map[string]bool, len(ids))
	for _, pin := range ids {
		if !id.IsGenerated(pin) || seen[pin] {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid or repeated pin ID")
		}
		seen[pin] = true
	}
	manager, err := s.workerLayoutManager(ctx, owner.String())
	if err != nil {
		return nil, err
	}
	retired, err := manager.CheckPinRetirement(ctx, worker.ID, ids, func() ([]string, error) {
		cutoff := s.clock.Now().UnixMilli()
		ws := s.store.Workspaces()
		// Commit expiration before issuing proof so moving the clock back
		// cannot make an expired reservation usable again.
		if err := ws.ExpirePinReservations(ctx, cutoff); err != nil {
			return nil, err
		}
		return ws.LivePinReservations(ctx, owner, worker.ID, ids, cutoff)
	})
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: owner.String(), RetiredPinIds: retired}, nil
}
