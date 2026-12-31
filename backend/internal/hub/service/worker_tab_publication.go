package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workerTabPublisher struct {
	workerID string
	owner    userid.UserID
	engine   *layout.Engine
}

// authenticateTabPublisher derives the tenant and Worker for publication calls.
func (s *WorkerConnectorService) authenticateTabPublisher(ctx context.Context, request *leapmuxv1.TabPublication) (*workerTabPublisher, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return nil, err
	}
	if err := tabcreation.Validate(request.GetCreation(), request.GetTabType()); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	engine, err := s.workerLayoutEngine()
	if err != nil {
		return nil, err
	}
	return &workerTabPublisher{workerID: worker.ID, owner: owner, engine: engine}, nil
}

// PublishTab authenticates the hosting Worker and commits its owner's tab atomically in SQL.
func (s *WorkerConnectorService) PublishTab(ctx context.Context, request *leapmuxv1.PublishTabRequest) (*leapmuxv1.PublishTabResponse, error) {
	publication := request.GetPublication()
	publisher, err := s.authenticateTabPublisher(ctx, publication)
	if err != nil {
		return nil, err
	}
	reach := s.publicationReach(publisher.owner, publication.GetInitiatingWorkerId(), publication.GetDirectClient() != nil)
	response, err := publisher.engine.PublishTab(ctx, publisher.owner, publisher.workerID, publication, reach)
	if errors.Is(err, layout.ErrTabPublicationConflict) {
		return nil, wrappedConnectError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return response, nil
}

// ReplacePublishedTab replaces one live agent owned by the authenticating Worker.
func (s *WorkerConnectorService) ReplacePublishedTab(ctx context.Context, request *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error) {
	publisher, err := s.authenticateTabPublisher(ctx, request.GetPublication())
	if err != nil {
		return nil, err
	}
	if err := layout.ValidateTabReplacement(request); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}
	response, err := publisher.engine.ReplacePublishedTab(ctx, publisher.owner, publisher.workerID, request)
	switch {
	case err == nil:
		return response, nil
	case errors.Is(err, layout.ErrTabPublicationConflict),
		errors.Is(err, layout.ErrTabReplacementUnavailable),
		errors.Is(err, layout.ErrTabReplacementRemoteChild),
		errors.Is(err, layout.ErrTabPinned),
		errors.Is(err, layout.ErrWorkspaceArchived):
		return nil, wrappedConnectError(connect.CodeFailedPrecondition, err)
	default:
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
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
		mode > leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER {
		return nil, connect.NewError(connect.CodeInvalidArgument, "tab cancellation requires a valid mode")
	}
	outcome, err := publisher.engine.CancelTabPublication(ctx, publisher.owner, publisher.workerID, publication, mode)
	if errors.Is(err, layout.ErrNotFound) || errors.Is(err, layout.ErrTabPublicationConflict) {
		return nil, wrappedConnectError(connect.CodeFailedPrecondition, err)
	}
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return &leapmuxv1.CancelTabPublicationResponse{Outcome: outcome}, nil
}

func (s *WorkerConnectorService) publicationReach(owner userid.UserID, minterID string, direct bool) layout.PublicationReach {
	return func(ctx context.Context, tx store.Store, workers ...string) (bool, error) {
		if direct {
			return true, nil
		}
		if minterID == "" {
			return false, nil
		}
		st := tx
		if st == nil {
			st = s.store
		}
		scope, err := auth.ResolveStampedWorkerScope(ctx, st, owner, minterID)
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
	response, err := publisher.engine.ResolveTabPublication(ctx, publisher.owner, publisher.workerID, publication)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	return response, nil
}
