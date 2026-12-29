package sqlite

import (
	"context"
	"errors"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type accountStoreRows struct {
	conn *sqliteConn
}

var _ store.AccountStoreRows = (*accountStoreRows)(nil)

func (s *accountStoreRows) GetHead(ctx context.Context, userID userid.UserID) (store.AccountStoreHead, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.AccountStoreHead{}, store.ErrInvalidArgument
	}
	row, err := s.conn.q.GetAccountStoreHead(ctx, owner)
	if err != nil {
		if err = s.conn.queryError(err); errors.Is(err, store.ErrNotFound) {
			return store.AccountStoreHead{}, nil
		}
		return store.AccountStoreHead{}, err
	}
	return store.AccountStoreHead{
		Position: uint64(row.ChangePosition), Hash: seal.HistoryHash(row.HistoryHash),
		DroppedPosition: uint64(row.DroppedPosition), DroppedHash: seal.HistoryHash(row.DroppedHash),
	}, nil
}

func (s *accountStoreRows) PutHead(ctx context.Context, userID userid.UserID, head store.AccountStoreHead) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.PutAccountStoreHead(ctx, gendb.PutAccountStoreHeadParams{
		UserID: owner, ChangePosition: int64(head.Position), HistoryHash: head.Hash[:],
		DroppedPosition: int64(head.DroppedPosition), DroppedHash: head.DroppedHash[:],
	}))
}

func (s *accountStoreRows) DeleteHead(ctx context.Context, userID userid.UserID) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteAccountStoreHead(ctx, owner))
}

func (s *accountStoreRows) ListRevisions(ctx context.Context, userID userid.UserID, objectIDs []string) ([]store.AccountObjectRevision, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	if len(objectIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListAccountStoreRevisions(ctx, gendb.ListAccountStoreRevisionsParams{UserID: owner, ObjectIds: objectIDs})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.ListAccountStoreRevisionsRow) store.AccountObjectRevision {
		return store.AccountObjectRevision{ObjectID: row.ObjectID, Revision: uint64(row.Revision), Deleted: ptrconv.Int64ToBool(row.Deleted)}
	}), nil
}

func (s *accountStoreRows) HasPresentObject(ctx context.Context, userID userid.UserID) (bool, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return false, store.ErrInvalidArgument
	}
	present, err := s.conn.q.HasPresentAccountStoreObject(ctx, owner)
	return present, s.conn.queryError(err)
}

func (s *accountStoreRows) PutRevision(ctx context.Context, userID userid.UserID, object store.AccountObjectRevision) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.PutAccountStoreRevision(ctx, gendb.PutAccountStoreRevisionParams{
		UserID: owner, ObjectID: object.ObjectID, Revision: int64(object.Revision), Deleted: ptrconv.BoolToInt64(object.Deleted),
	}))
}

func (s *accountStoreRows) DeleteRevisions(ctx context.Context, userID userid.UserID) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteAccountStoreRevisions(ctx, owner))
}

func (s *accountStoreRows) CreateChange(ctx context.Context, userID userid.UserID, change store.AccountStoreChange) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.CreateAccountStoreChange(ctx, gendb.CreateAccountStoreChangeParams{
		UserID: owner, ChangePosition: int64(change.Position), ChangeID: change.ChangeID, HistoryHash: change.Hash[:],
		CommittedMs: change.CommittedAt.UnixMilli(), Sealed: change.Sealed,
	}))
}

func (s *accountStoreRows) CreateChangeKey(ctx context.Context, userID userid.UserID, position uint64, workerID string, wrappedKey []byte) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.CreateAccountStoreChangeKey(ctx, gendb.CreateAccountStoreChangeKeyParams{
		UserID: owner, ChangePosition: int64(position), WorkerID: workerID, WrappedKey: wrappedKey,
	}))
}

func (s *accountStoreRows) GetChangeByID(ctx context.Context, userID userid.UserID, changeID string) (store.AccountStoreChange, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.AccountStoreChange{}, store.ErrInvalidArgument
	}
	row, err := s.conn.q.GetAccountStoreChangeByID(ctx, gendb.GetAccountStoreChangeByIDParams{UserID: owner, ChangeID: changeID})
	if err != nil {
		return store.AccountStoreChange{}, s.conn.queryError(err)
	}
	return store.AccountStoreChange{Position: uint64(row.ChangePosition), ChangeID: changeID, CommittedAt: time.UnixMilli(row.CommittedMs)}, nil
}

func (s *accountStoreRows) GetChangeHash(ctx context.Context, userID userid.UserID, position uint64) (seal.HistoryHash, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return seal.HistoryHash{}, store.ErrInvalidArgument
	}
	hash, err := s.conn.q.GetAccountStoreChangeHash(ctx, gendb.GetAccountStoreChangeHashParams{UserID: owner, ChangePosition: int64(position)})
	if err != nil {
		return seal.HistoryHash{}, s.conn.queryError(err)
	}
	return seal.HistoryHash(hash), nil
}

func (s *accountStoreRows) ListChangeSizes(ctx context.Context, userID userid.UserID, after uint64, limit int64) ([]store.AccountStoreChangeSize, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.ListAccountStoreChangeSizes(ctx, gendb.ListAccountStoreChangeSizesParams{UserID: owner, AfterPosition: int64(after), RowLimit: int64(limit)})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.ListAccountStoreChangeSizesRow) store.AccountStoreChangeSize {
		return store.AccountStoreChangeSize{Position: uint64(row.ChangePosition), Size: row.Size}
	}), nil
}

func (s *accountStoreRows) SumChangeSizes(ctx context.Context, userID userid.UserID) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	size, err := s.conn.q.SumAccountStoreChangeSizes(ctx, owner)
	return size, s.conn.queryError(err)
}

func (s *accountStoreRows) ListChanges(ctx context.Context, userID userid.UserID, workerID string, after, last uint64) ([]store.AccountStoreChange, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.ListAccountStoreChanges(ctx, gendb.ListAccountStoreChangesParams{
		UserID: owner, WorkerID: workerID, AfterPosition: int64(after), LastPosition: int64(last),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.ListAccountStoreChangesRow) store.AccountStoreChange {
		return store.AccountStoreChange{
			Position: uint64(row.ChangePosition), ChangeID: row.ChangeID, CommittedAt: time.UnixMilli(row.CommittedMs), Sealed: row.Sealed, WrappedKey: row.WrappedKey,
		}
	}), nil
}

func (s *accountStoreRows) FirstChangeSince(ctx context.Context, userID userid.UserID, since time.Time) (uint64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	position, err := s.conn.q.FirstAccountStoreChangeSince(ctx, gendb.FirstAccountStoreChangeSinceParams{UserID: owner, SinceMs: since.UnixMilli()})
	return uint64(position), s.conn.queryError(err)
}

func (s *accountStoreRows) CountChangesWithoutKey(ctx context.Context, userID userid.UserID, workerID string, after uint64) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	count, err := s.conn.q.CountAccountStoreChangesWithoutKey(ctx, gendb.CountAccountStoreChangesWithoutKeyParams{UserID: owner, WorkerID: workerID, AfterPosition: int64(after)})
	return count, s.conn.queryError(err)
}

func (s *accountStoreRows) HasChangeOnlyFor(ctx context.Context, userID userid.UserID, workerID, otherID string, after uint64) (bool, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return false, store.ErrInvalidArgument
	}
	has, err := s.conn.q.HasAccountStoreChangeOnlyFor(ctx, gendb.HasAccountStoreChangeOnlyForParams{UserID: owner, WorkerID: workerID, OtherWorkerID: otherID, AfterPosition: int64(after)})
	return has, s.conn.queryError(err)
}

func (s *accountStoreRows) DeleteChangesTo(ctx context.Context, userID userid.UserID, position uint64) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	if err := s.conn.q.DeleteAccountStoreChangeKeysTo(ctx, gendb.DeleteAccountStoreChangeKeysToParams{UserID: owner, ChangePosition: int64(position)}); err != nil {
		return s.conn.queryError(err)
	}
	return s.conn.queryError(s.conn.q.DeleteAccountStoreChangesTo(ctx, gendb.DeleteAccountStoreChangesToParams{UserID: owner, ChangePosition: int64(position)}))
}

func (s *accountStoreRows) DeleteChangeKeysOfWorker(ctx context.Context, userID userid.UserID, workerID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteAccountStoreChangeKeysOfWorker(ctx, gendb.DeleteAccountStoreChangeKeysOfWorkerParams{UserID: owner, WorkerID: workerID}))
}

func (s *accountStoreRows) ListProgress(ctx context.Context, userID userid.UserID) ([]store.AccountStoreProgress, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.ListAccountStoreWorkers(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.AccountStoreWorker) store.AccountStoreProgress {
		return store.AccountStoreProgress{
			WorkerID: row.WorkerID, ConfirmedPosition: uint64(row.ConfirmedPosition), StatedPosition: uint64(row.StatedPosition),
			NeedsCopy: ptrconv.Int64ToBool(row.NeedsCopy), ContactAt: time.UnixMilli(row.ContactMs),
		}
	}), nil
}

func (s *accountStoreRows) PutProgress(ctx context.Context, userID userid.UserID, progress store.AccountStoreProgress) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.PutAccountStoreWorker(ctx, gendb.PutAccountStoreWorkerParams{
		UserID: owner, WorkerID: progress.WorkerID, ConfirmedPosition: int64(progress.ConfirmedPosition), StatedPosition: int64(progress.StatedPosition),
		NeedsCopy: ptrconv.BoolToInt64(progress.NeedsCopy), ContactMs: progress.ContactAt.UnixMilli(),
	}))
}

func (s *accountStoreRows) DeleteProgress(ctx context.Context, workerID string) error {
	return s.conn.queryError(s.conn.q.DeleteAccountStoreWorker(ctx, workerID))
}

func (s *accountStoreRows) ListCopies(ctx context.Context, userID userid.UserID) ([]store.AccountStoreCopy, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	rows, err := s.conn.q.ListAccountStoreCopies(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.AccountStoreCopy) store.AccountStoreCopy {
		return store.AccountStoreCopy{
			ForWorkerID: row.ForWorkerID, SourceWorkerID: row.SourceWorkerID, CopyID: row.CopyID, Position: uint64(row.ChangePosition), Hash: seal.HistoryHash(row.HistoryHash),
			Pages: uint32(row.Pages), Complete: ptrconv.Int64ToBool(row.Complete), StartedAt: time.UnixMilli(row.StartedMs), WrappedKey: row.WrappedKey,
		}
	}), nil
}

func (s *accountStoreRows) CreateCopy(ctx context.Context, claim store.AccountStoreCopy) error {
	return s.conn.queryError(s.conn.q.CreateAccountStoreCopy(ctx, gendb.CreateAccountStoreCopyParams{
		ForWorkerID: claim.ForWorkerID, SourceWorkerID: claim.SourceWorkerID, CopyID: claim.CopyID, ChangePosition: int64(claim.Position), HistoryHash: claim.Hash[:],
		Pages: int64(claim.Pages), StartedMs: claim.StartedAt.UnixMilli(), WrappedKey: claim.WrappedKey,
	}))
}

func (s *accountStoreRows) CompleteCopy(ctx context.Context, forWorkerID string) error {
	return s.conn.queryError(s.conn.q.CompleteAccountStoreCopy(ctx, forWorkerID))
}

func (s *accountStoreRows) DeleteCopy(ctx context.Context, forWorkerID string) error {
	if err := s.conn.q.DeleteAccountStoreCopyPages(ctx, forWorkerID); err != nil {
		return s.conn.queryError(err)
	}
	return s.conn.queryError(s.conn.q.DeleteAccountStoreCopy(ctx, forWorkerID))
}

func (s *accountStoreRows) PutCopyPage(ctx context.Context, forWorkerID string, page uint32, sealed []byte) error {
	return s.conn.queryError(s.conn.q.PutAccountStoreCopyPage(ctx, gendb.PutAccountStoreCopyPageParams{ForWorkerID: forWorkerID, Page: int64(page), Sealed: sealed}))
}

func (s *accountStoreRows) CountCopyPages(ctx context.Context, forWorkerID string) (int64, error) {
	count, err := s.conn.q.CountAccountStoreCopyPages(ctx, forWorkerID)
	return count, s.conn.queryError(err)
}

func (s *accountStoreRows) GetCopyPage(ctx context.Context, forWorkerID string, page uint32) ([]byte, error) {
	sealed, err := s.conn.q.GetAccountStoreCopyPage(ctx, gendb.GetAccountStoreCopyPageParams{ForWorkerID: forWorkerID, Page: int64(page)})
	return sealed, s.conn.queryError(err)
}

func (s *accountStoreRows) ListDeletedWorkspacesWithTitle(ctx context.Context, userID userid.UserID) ([]string, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	ids, err := s.conn.q.ListDeletedWorkspacesWithTitle(ctx, owner)
	return ids, s.conn.queryError(err)
}

func (s *accountStoreRows) ListWorkspaceStates(ctx context.Context, workspaceIDs []string) ([]store.WorkspaceState, error) {
	if len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListWorkspaceStates(ctx, workspaceIDs)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.ListWorkspaceStatesRow) store.WorkspaceState {
		return store.WorkspaceState{WorkspaceID: row.ID, OwnerUserID: row.OwnerUserID, Deleted: row.DeletedAt.Valid}
	}), nil
}

func (s *accountStoreRows) ListToClean(ctx context.Context, p store.AccountStoreCleanupParams) ([]userid.UserID, error) {
	ids, err := s.conn.q.ListAccountStoresToClean(ctx, gendb.ListAccountStoresToCleanParams{
		ChangesBeforeMs: p.ChangesBefore.UnixMilli(), CopiesBeforeMs: p.CopiesBefore.UnixMilli(), ClaimsBeforeMs: p.ClaimsBefore.UnixMilli(), RowLimit: int64(p.Limit),
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	users := make([]userid.UserID, 0, len(ids))
	for _, id := range ids {
		if userID, ok := userid.New(id); ok {
			users = append(users, userID)
		}
	}
	return users, nil
}
