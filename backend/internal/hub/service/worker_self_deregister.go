package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// DeregisterSelf removes exactly the worker its token identifies. The
// empty request is the whole design: the Authorization bearer is the
// only identity, so a caller cannot choose another worker to remove.
//
// Rules the handler keeps:
//
//   - A bundled (auto-registered) worker is refused, online or offline.
//     Those rows belong to the solo launcher's lifecycle, and removing
//     one out from under it is the accident both owner surfaces guard
//     against.
//   - Deletion completes BEFORE the reply, so the CLI removes its local
//     credentials only once the Hub no longer knows the worker.
//   - The deregistration effects run after the commit, exactly as every
//     other removal surface runs them.
//   - A repeated call for the same retained deleted row succeeds: the
//     first call's reply may have been lost, and the end state -- the
//     row deleted -- is what the caller needs to see.
//
// The lookup is deliberately NOT auth.AuthenticateWorkerBearer: that
// shared helper refuses a deleted row on every ordinary credential
// path, and this handler must admit one for its repeat-accept rule. The
// narrower lookup here cannot widen anything else.
func (s *WorkerConnectorService) DeregisterSelf(
	ctx context.Context,
	req *leapmuxv1.DeregisterSelfRequest,
) (*leapmuxv1.DeregisterSelfResponse, error) {
	info := serverCallInfo(ctx)
	token, ok := auth.BearerToken(info.RequestHeader().Get("Authorization"))
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, auth.ErrMissingBearer.Error())
	}
	digest := s.hasher.Hash(token)
	worker, err := s.store.Workers().GetByAuthTokenHashIncludeDeleted(ctx, digest)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeUnauthenticated,
				"the worker token is unknown; deregister this installation only with its own credentials")
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if worker.AutoRegistered {
		return nil, connect.Errorf(connect.CodeFailedPrecondition,
			"the bundled local worker cannot deregister itself; use its own launcher")
	}

	// A retained deleted row confirms the commit. The prior call may have
	// stopped before its effects, so complete those before local cleanup.
	if worker.DeletedAt != nil {
		var rev uint64
		if owner, ok := s.ownerOfWorker(worker); ok {
			if curRev, revErr := s.store.UserSync().GetRev(ctx, owner); revErr == nil {
				rev = curRev
			}
		}
		s.deregisterEffects.ApplyWithRev(ctx, worker.ID, worker.RegisteredBy, rev)
		return &leapmuxv1.DeregisterSelfResponse{}, nil
	}

	// Complete deletion inside the user's transaction, fencing the same
	// admission races every other removal fences while preserving strict
	// user_sync_heads -> users lock order.
	owner, ownerOK := s.ownerOfWorker(worker)
	if !ownerOK {
		return nil, wrappedConnectError(connect.CodeInternal,
			errors.New("the worker row identifies an unusable owner"))
	}
	var rev uint64
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		curRev, err := tx.UserSync().EnsureAndLockRev(ctx, owner)
		if err != nil {
			return err
		}
		rev = curRev
		return tx.RunInUserAuthTransaction(ctx, owner, func(tx store.Store) error {
			// Re-read under the owner's lock: a concurrent deregistration or
			// deletion must not be double-counted or outrun.
			fresh, freshErr := tx.Workers().GetByAuthTokenHashIncludeDeleted(ctx, digest)
			if freshErr != nil {
				return freshErr
			}
			if fresh.DeletedAt != nil {
				return nil
			}
			if fresh.AutoRegistered {
				return connect.Errorf(connect.CodeFailedPrecondition,
					"the bundled local worker cannot deregister itself; use its own launcher")
			}
			if err := refuseLastAccountCopy(ctx, tx, owner, fresh.ID, s.clock.Now(), req.GetAcceptLastCopy()); err != nil {
				return err
			}
			if err := tx.Workers().MarkDeleted(ctx, fresh.ID); err != nil {
				return err
			}
			nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, owner)
			if err != nil {
				return err
			}
			rev = nextRev
			return nil
		})
	}); err != nil {
		// A transaction callback may run more than once; publish only the
		// final verdict.
		return nil, err
	}

	s.deregisterEffects.ApplyWithRev(ctx, worker.ID, worker.RegisteredBy, rev)
	return &leapmuxv1.DeregisterSelfResponse{}, nil
}

// ownerOfWorker mints the worker row's registrant as the transaction
// owner the self-deletion runs under.
func (s *WorkerConnectorService) ownerOfWorker(worker *store.Worker) (userid.UserID, bool) {
	return userid.New(worker.RegisteredBy)
}
