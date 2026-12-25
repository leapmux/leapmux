package service

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/id"
)

// ListOwnedTabsForWorker resolves the calling worker via its bearer token and
// returns every live layout_tabs row hosted by that worker together with each
// workspace's derived archive state.
func (s *WorkerConnectorService) ListOwnedTabsForWorker(
	ctx context.Context,
	req *leapmuxv1.ListOwnedTabsForWorkerRequest,
) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
	w, registeredBy, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.Layout().ListOwnedTabsByWorker(ctx, registeredBy, w.ID)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, fmt.Errorf("list owned tabs: %w", err))
	}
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

// GetMySealedAccountKey returns every keyring that a client of the owner sealed to the
// calling Worker, the oldest epoch first. The Worker cannot ask for the envelopes of
// another Worker, because its token identifies it.
func (s *WorkerConnectorService) GetMySealedAccountKey(ctx context.Context, _ *leapmuxv1.GetMySealedAccountKeyRequest) (*leapmuxv1.GetMySealedAccountKeyResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	envelopes, err := s.store.AccountKeys().ListEnvelopes(ctx, owner, worker.ID)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.GetMySealedAccountKeyResponse{
		SealedKeyrings: store.MapSlice(envelopes, func(e store.WorkerSealedAccountKey) []byte { return e.SealedKeyring }),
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
	engine, err := s.workerLayoutEngine()
	if err != nil {
		return nil, err
	}
	retired, err := engine.CheckTabRetirement(ctx, owner, worker.ID, tabs)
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
	engine, err := s.workerLayoutEngine()
	if err != nil {
		return nil, err
	}
	reach := s.publicationReach(owner, request.GetInitiatingWorkerId(), request.GetDirectClient() != nil)
	placement, err := engine.PlaceNativeAgentTab(ctx, owner, worker.ID, request, reach)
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
	engine, err := s.workerLayoutEngine()
	if err != nil {
		return nil, err
	}
	if err := engine.RetireNativeAgentTabs(ctx, owner, worker.ID, request.GetRetiredRoot()); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &emptypb.Empty{}, nil
}

func (s *WorkerConnectorService) workerLayoutEngine() (*layout.Engine, error) {
	if s.layoutEngine == nil {
		return nil, connect.NewError(connect.CodeInternal, "the Worker layout is not configured")
	}
	return s.layoutEngine, nil
}

func (s *WorkerConnectorService) ReserveCheckoutPin(ctx context.Context, _ *leapmuxv1.ReserveCheckoutPinRequest) (*leapmuxv1.ReserveCheckoutPinResponse, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	ws := s.store.Workspaces()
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
	engine, err := s.workerLayoutEngine()
	if err != nil {
		return nil, err
	}
	retired, err := engine.CheckPinRetirement(ctx, owner, worker.ID, ids)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CheckPinRetirementResponse{OwnerUserId: owner.String(), RetiredPinIds: retired}, nil
}
