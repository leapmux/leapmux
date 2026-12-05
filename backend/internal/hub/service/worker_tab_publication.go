package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workerTabPublisher struct {
	workerID string
	owner    userid.UserID
	manager  *crdt.Manager
}

// authenticateTabPublisher derives the tenant and Worker for publication calls.
// The Worker checks the originating caller's grant before resource persistence.
func (s *WorkerConnectorService) authenticateTabPublisher(ctx context.Context, request *leapmuxv1.TabPublication) (*workerTabPublisher, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	if err := tabcreation.Validate(request.GetCreation(), request.GetTabType()); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	if s.crdtRegistry == nil {
		return nil, connect.NewError(connect.CodeInternal, "tab publication is not configured")
	}
	manager, err := s.crdtRegistry.Get(ctx, owner.String())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &workerTabPublisher{workerID: worker.ID, owner: owner, manager: manager}, nil
}

// catchUpFreshTabPublication applies committed workspace lifecycle inputs before
// a fresh intent can be rejected against an incomplete canonical workspace.
// A ready destination and existing receipts do not depend on unrelated rows.
func (s *WorkerConnectorService) catchUpFreshTabPublication(ctx context.Context, publisher *workerTabPublisher, request *leapmuxv1.TabPublication) error {
	_, err := s.store.WorkerTabPublications().Get(ctx, store.WorkerTabPublicationKey{UserID: publisher.owner, WorkerID: publisher.workerID, TabID: request.GetCreation().GetTabId()})
	if err == nil {
		return nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	workspaceID := request.GetCreation().GetPlacement().GetWorkspaceId()
	workspaceReady := func() bool {
		ready := false
		publisher.manager.WithStateRLock(func(state *leapmuxv1.UserCrdtState) {
			ready = state.GetWorkspaces()[workspaceID] != nil
		})
		return ready
	}
	if workspaceReady() {
		return nil
	}
	if err := s.crdtRegistry.DrainLifecycle(ctx, publisher.owner.String()); err != nil && !workspaceReady() {
		return err
	}
	return nil
}

// PublishTab authenticates the hosting Worker and commits its owner's tab.
func (s *WorkerConnectorService) PublishTab(ctx context.Context, request *leapmuxv1.PublishTabRequest) (*leapmuxv1.PublishTabResponse, error) {
	publication := request.GetPublication()
	publisher, err := s.authenticateTabPublisher(ctx, publication)
	if err != nil {
		return nil, err
	}
	if err := s.catchUpFreshTabPublication(ctx, publisher, publication); err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	reach := s.publicationReach(publisher.owner, publication.GetInitiatingWorkerId(), publication.GetDirectClient() != nil)
	response, err := publisher.manager.PublishTab(ctx, publisher.workerID, publication, reach)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return response, nil
}

// CancelTabPublication prevents a delayed creation from publishing after close.
func (s *WorkerConnectorService) CancelTabPublication(ctx context.Context, request *leapmuxv1.CancelTabPublicationRequest) (*leapmuxv1.CancelTabPublicationResponse, error) {
	publication := request.GetPublication()
	publisher, err := s.authenticateTabPublisher(ctx, publication)
	if err != nil {
		return nil, err
	}
	mode := request.GetMode()
	if mode < leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_UNPUBLISHED_ONLY ||
		mode > leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE {
		return nil, connect.NewError(connect.CodeInvalidArgument, "tab cancellation requires a valid mode")
	}
	outcome, err := publisher.manager.CancelTabPublication(ctx, publisher.workerID, publication, mode)
	if errors.Is(err, crdt.ErrNotFound) || errors.Is(err, crdt.ErrTabPublicationConflict) {
		return nil, wrappedConnectError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CancelTabPublicationResponse{Outcome: outcome}, nil
}

func (s *WorkerConnectorService) publicationReach(owner userid.UserID, minterID string, direct bool) crdt.PublicationReach {
	return func(ctx context.Context, workers ...string) (bool, error) {
		if direct {
			return true, nil
		}
		if minterID == "" {
			return false, nil
		}
		scope, err := auth.ResolveStampedWorkerScope(ctx, s.store, owner, minterID)
		if err != nil {
			return false, err
		}
		for _, workerID := range workers {
			if !scope.Allows(workerID) {
				return false, nil
			}
		}
		return true, nil
	}
}

// ResolveTabPublication reads current hosting state without changing its receipt.
func (s *WorkerConnectorService) ResolveTabPublication(ctx context.Context, request *leapmuxv1.ResolveTabPublicationRequest) (*leapmuxv1.ResolveTabPublicationResponse, error) {
	publication := request.GetPublication()
	publisher, err := s.authenticateTabPublisher(ctx, publication)
	if err != nil {
		return nil, err
	}
	response, err := publisher.manager.ResolveTabPublication(ctx, publisher.workerID, publication)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return response, nil
}
