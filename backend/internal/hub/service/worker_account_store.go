package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// This file serves the five calls of the account store. store/account_store.go has the
// rules. The handlers check only the form of a request, because the Hub reads no content.
// No error text quotes a sealed value or an ID that a Worker sent.

// accountStoreNudger tells a Worker to ask for the account store now.
type accountStoreNudger interface {
	NudgeAccountStore(workerID string)
}

// nudgeAccountStores tells every connected Worker of a user that the list of the Workers
// changed, or that a workspace is deleted. A Worker that misses it asks at its next
// connection, so a failed read costs only time.
func nudgeAccountStores(ctx context.Context, st store.Store, nudger accountStoreNudger, owner userid.UserID) {
	if st == nil || nudger == nil {
		return
	}
	snapshot, err := st.Workers().InventorySnapshot(ctx, owner)
	if err != nil {
		return
	}
	for _, workerID := range snapshot.WorkerIDs {
		nudger.NudgeAccountStore(workerID)
	}
}

// lastAccountCopyError refuses a removal that would lose the titles and the shared memory.
// The detail lets a client offer the confirmation without a look at the text.
func lastAccountCopyError() error {
	const message = "no other machine holds the workspace titles and the shared memory, so they would be lost"
	value, err := proto.Marshal(&leapmuxv1.RpcError{
		Code: int32(connect.CodeFailedPrecondition), Message: message, Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_LAST_ACCOUNT_COPY,
	})
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, fmt.Errorf("encode the reason of the refusal: %w", err))
	}
	return connect.NewError(connect.CodeFailedPrecondition, message).WithCause(store.ErrLastAccountCopy).WithDetail(&connect.ErrorDetail{
		Type: string((*leapmuxv1.RpcError)(nil).ProtoReflect().Descriptor().FullName()), Value: value,
	})
}

// refuseLastAccountCopy stands in the transaction of each removal that a person asks for,
// before the removal and under the lock of the user. So two devices cannot remove the last
// two machines at the same moment.
func refuseLastAccountCopy(ctx context.Context, tx store.Store, owner userid.UserID, workerID string, now time.Time, accepted bool) error {
	if accepted {
		return nil
	}
	only, err := store.IsOnlyAccountCopy(ctx, tx, owner, workerID, now)
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	if only {
		return lastAccountCopyError()
	}
	return nil
}

// NudgeAccountStores tells the machines of a user that a new one is registered. The next
// change needs a key for it, and one of them can send it the first full copy.
func (s *WorkerConnectorService) NudgeAccountStores(ctx context.Context, owner userid.UserID) {
	if s != nil {
		nudgeAccountStores(ctx, s.store, s.accountNudger, owner)
	}
}

func (s *WorkerConnectorService) accountStoreCaller(ctx context.Context) (store.AccountStoreCaller, error) {
	worker, owner, err := s.authenticateWorkerOwner(ctx)
	if err != nil {
		return store.AccountStoreCaller{}, err
	}
	return store.AccountStoreCaller{UserID: owner, WorkerID: worker.ID, Now: s.clock.Now()}, nil
}

// inAccountStore runs one step in a transaction, and sends the nudges after its commit. fn
// can run more than once, so only its last result counts.
func (s *WorkerConnectorService) inAccountStore(ctx context.Context, fn func(tx store.Store) (nudge []string, err error)) error {
	var nudge []string
	if err := s.store.RunInTransaction(ctx, func(tx store.Store) error {
		var err error
		nudge, err = fn(tx)
		return err
	}); err != nil {
		switch {
		case errors.Is(err, store.ErrAccountStoreCaller):
			return wrappedConnectError(connect.CodeUnauthenticated, err)
		case errors.Is(err, store.ErrInvalidArgument):
			return wrappedConnectError(connect.CodeInvalidArgument, err)
		case errors.Is(err, store.ErrNotFound):
			return connect.Errorf(connect.CodeNotFound, "this page does not exist")
		default:
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("account store: %w", err))
		}
	}
	for _, workerID := range nudge {
		s.accountNudger.NudgeAccountStore(workerID)
	}
	return nil
}

// SyncAccountStore confirms what the calling Worker holds, and returns its next step.
func (s *WorkerConnectorService) SyncAccountStore(ctx context.Context, req *leapmuxv1.SyncAccountStoreRequest) (*leapmuxv1.SyncAccountStoreResponse, error) {
	caller, err := s.accountStoreCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateAccountPosition(req.GetHeld()); err != nil {
		return nil, err
	}
	if req.GetProposed() != nil {
		if err := validateAccountPosition(req.GetProposed()); err != nil {
			return nil, err
		}
	}
	if req.GetRefusedCopyId() != "" {
		if err := invalidAccountArgument(seal.ValidateChangeID(req.GetRefusedCopyId())); err != nil {
			return nil, err
		}
	}
	for _, workspaceID := range req.GetUntitledWorkspaceIds() {
		if err := invalidAccountArgument(seal.ValidateObjectID(seal.WorkspaceObjectPrefix + workspaceID)); err != nil {
			return nil, err
		}
	}
	var resp *leapmuxv1.SyncAccountStoreResponse
	err = s.inAccountStore(ctx, func(tx store.Store) (nudge []string, err error) {
		resp, nudge, err = store.SyncAccountStore(ctx, tx, caller, req)
		return nudge, err
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// CommitAccountChange gives a change of the calling Worker its position.
func (s *WorkerConnectorService) CommitAccountChange(ctx context.Context, req *leapmuxv1.CommitAccountChangeRequest) (*leapmuxv1.CommitAccountChangeResponse, error) {
	caller, err := s.accountStoreCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateAccountChange(req); err != nil {
		return nil, err
	}
	var resp *leapmuxv1.CommitAccountChangeResponse
	err = s.inAccountStore(ctx, func(tx store.Store) (nudge []string, err error) {
		resp, nudge, err = store.CommitAccountChange(ctx, tx, caller, req)
		return nudge, err
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// PutAccountCopyPage stores one page of a full copy for another Worker of the same user.
func (s *WorkerConnectorService) PutAccountCopyPage(ctx context.Context, req *leapmuxv1.PutAccountCopyPageRequest) (*leapmuxv1.PutAccountCopyPageResponse, error) {
	caller, err := s.accountStoreCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateAccountCopyPage(req); err != nil {
		return nil, err
	}
	var resp *leapmuxv1.PutAccountCopyPageResponse
	err = s.inAccountStore(ctx, func(tx store.Store) (nudge []string, err error) {
		resp, nudge, err = store.PutAccountCopyPage(ctx, tx, caller, req)
		return nudge, err
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// GetAccountCopyPage returns one page of the full copy for the calling Worker.
func (s *WorkerConnectorService) GetAccountCopyPage(ctx context.Context, req *leapmuxv1.GetAccountCopyPageRequest) (*leapmuxv1.GetAccountCopyPageResponse, error) {
	caller, err := s.accountStoreCaller(ctx)
	if err != nil {
		return nil, err
	}
	var sealed []byte
	err = s.inAccountStore(ctx, func(tx store.Store) ([]string, error) {
		var err error
		sealed, err = store.GetAccountCopyPage(ctx, tx, caller, req.GetCopyId(), req.GetPage())
		return nil, err
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetAccountCopyPageResponse{Sealed: sealed}, nil
}

// RebuildAccountStore starts the order of the user again from the calling Worker.
func (s *WorkerConnectorService) RebuildAccountStore(ctx context.Context, req *leapmuxv1.RebuildAccountStoreRequest) (*leapmuxv1.RebuildAccountStoreResponse, error) {
	caller, err := s.accountStoreCaller(ctx)
	if err != nil {
		return nil, err
	}
	for _, position := range []*leapmuxv1.AccountStorePosition{req.GetHeld(), req.GetProposed()} {
		if err := validateAccountPosition(position); err != nil {
			return nil, err
		}
	}
	if err := validateAccountObjects(req.GetObjects()); err != nil {
		return nil, err
	}
	resp := &leapmuxv1.RebuildAccountStoreResponse{}
	err = s.inAccountStore(ctx, func(tx store.Store) (nudge []string, err error) {
		resp.Rebuilt, nudge, err = store.RebuildAccountStore(ctx, tx, caller, req)
		return nudge, err
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func invalidAccountArgument(err error) error {
	if err == nil {
		return nil
	}
	return wrappedConnectError(connect.CodeInvalidArgument, err)
}

func validateAccountPosition(position *leapmuxv1.AccountStorePosition) error {
	_, err := seal.ParseHistoryHash(position.GetHistoryHash())
	return invalidAccountArgument(err)
}

// validateAccountObjects checks the IDs and the revisions, and that no object comes twice.
func validateAccountObjects(objects []*leapmuxv1.AccountChangeObject) error {
	seen := make(map[string]struct{}, len(objects))
	for _, object := range objects {
		if err := invalidAccountArgument(seal.ValidateObjectID(object.GetObjectId())); err != nil {
			return err
		}
		if object.GetRevision() == 0 {
			return connect.Errorf(connect.CodeInvalidArgument, "the first revision of an object is 1")
		}
		if _, ok := seen[object.GetObjectId()]; ok {
			return connect.Errorf(connect.CodeInvalidArgument, "one object stands twice in the request")
		}
		seen[object.GetObjectId()] = struct{}{}
	}
	return nil
}

func validateAccountChange(req *leapmuxv1.CommitAccountChangeRequest) error {
	if err := invalidAccountArgument(seal.ValidateChangeID(req.GetChangeId())); err != nil {
		return err
	}
	if err := validateAccountPosition(req.GetHeld()); err != nil {
		return err
	}
	if count := len(req.GetObjects()); count == 0 || count > contracts.MemoryLimitsObjectsPerChange {
		return connect.Errorf(connect.CodeInvalidArgument, "a change has 1 to %d objects, not %d", contracts.MemoryLimitsObjectsPerChange, count)
	}
	if err := validateAccountObjects(req.GetObjects()); err != nil {
		return err
	}
	if err := invalidAccountArgument(seal.ValidateChangeEnvelope(req.GetSealed())); err != nil {
		return err
	}
	for _, key := range req.GetKeys() {
		if err := invalidAccountArgument(seal.ValidateWrappedChangeKey(key.GetWrappedKey())); err != nil {
			return err
		}
	}
	return nil
}

func validateAccountCopyPage(req *leapmuxv1.PutAccountCopyPageRequest) error {
	if err := invalidAccountArgument(seal.ValidateChangeID(req.GetCopyId())); err != nil {
		return err
	}
	if err := validateAccountPosition(req.GetHeld()); err != nil {
		return err
	}
	if pages := req.GetPages(); pages == 0 || pages > store.MaxAccountCopyPages {
		return connect.Errorf(connect.CodeInvalidArgument, "a copy has 1 to %d pages, not %d", store.MaxAccountCopyPages, pages)
	}
	if page := req.GetPage(); page == 0 || page > req.GetPages() {
		return connect.Errorf(connect.CodeInvalidArgument, "page %d does not exist in a copy with %d pages", page, req.GetPages())
	}
	if err := invalidAccountArgument(seal.ValidateChangeEnvelope(req.GetSealed())); err != nil {
		return err
	}
	if req.GetPage() == 1 {
		return invalidAccountArgument(seal.ValidateWrappedChangeKey(req.GetWrappedKey()))
	}
	return nil
}
