package sqlite

import (
	"context"
	"errors"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workspaceStore struct {
	conn *sqliteConn
}

var _ store.WorkspaceStore = (*workspaceStore)(nil)

func (c *sqliteConn) fromDBWorkspace(w gendb.Workspace) (store.Workspace, error) {
	title, err := c.ks.OpenString(w.Title, sqlutil.WorkspaceTitleAAD(w.ID))
	if err != nil {
		return store.Workspace{}, err
	}
	return store.Workspace{
		ID:          w.ID,
		OwnerUserID: w.OwnerUserID,
		Title:       title,
		RootNodeID:  w.RootNodeID,
		CreatedAt:   w.CreatedAt.Time,
		DeletedAt:   w.DeletedAt.Ptr(),
	}, nil
}

func (s *workspaceStore) Create(ctx context.Context, p store.CreateWorkspaceParams) error {
	title, err := s.conn.ks.SealString(p.Title, sqlutil.WorkspaceTitleAAD(p.ID))
	if err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.CreateWorkspace(ctx, gendb.CreateWorkspaceParams{
		ID:          p.ID,
		OwnerUserID: p.OwnerUserID.String(),
		Title:       title,
		RootNodeID:  p.RootNodeID,
	}))
}

func (s *workspaceStore) SaveWorkspaceCreation(ctx context.Context, p store.WorkspaceCreationRequest) error {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok || !s.conn.inTx() {
		return store.ErrInvalidArgument
	}
	title, err := s.conn.ks.SealString(p.OriginalTitle, sqlutil.WorkspaceCreationTitleAAD(p.WorkspaceID))
	if err != nil {
		return err
	}
	if err := s.conn.q.ClaimWorkspaceCreation(ctx, gendb.ClaimWorkspaceCreationParams{OwnerUserID: owner, RequestID: p.RequestID}); err != nil {
		return s.conn.queryError(err)
	}
	return s.conn.queryError(s.conn.q.SaveWorkspaceCreation(ctx, gendb.SaveWorkspaceCreationParams{
		OwnerUserID: owner, RequestID: p.RequestID, WorkspaceID: p.WorkspaceID, SectionID: p.SectionID, OriginalTitle: title,
	}))
}

func (s *workspaceStore) WorkspaceCreation(ctx context.Context, userID userid.UserID, requestID string) (*store.WorkspaceCreationRequest, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	// Check the key first. A concurrent commit between a receipt miss and a key
	// lookup would otherwise look like a purge.
	claimed, err := s.conn.q.HasWorkspaceCreationKey(ctx, gendb.HasWorkspaceCreationKeyParams{OwnerUserID: owner, RequestID: requestID})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	if !claimed {
		return nil, store.ErrNotFound
	}
	result := &store.WorkspaceCreationRequest{OwnerUserID: userID, RequestID: requestID}
	row, err := s.conn.q.WorkspaceCreation(ctx, gendb.WorkspaceCreationParams{OwnerUserID: owner, RequestID: requestID})
	if err != nil {
		err = s.conn.queryError(err)
		if errors.Is(err, store.ErrNotFound) {
			return result, nil
		}
		return nil, err
	}
	title, err := s.conn.ks.OpenString(row.OriginalTitle, sqlutil.WorkspaceCreationTitleAAD(row.WorkspaceID))
	if err != nil {
		return nil, err
	}
	result.WorkspaceID = row.WorkspaceID
	result.SectionID = row.SectionID
	result.OriginalTitle = title
	return result, nil
}

func (s *workspaceStore) ReservePin(ctx context.Context, p store.PinReservation) error {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.ReservePin(ctx, gendb.ReservePinParams{
		OwnerUserID: owner, WorkerID: p.WorkerID, PinID: p.PinID, ExpiresMs: p.ExpiresMS,
	}))
}

func (s *workspaceStore) ConsumePin(ctx context.Context, p store.PinReservation) (bool, error) {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		return false, store.ErrInvalidArgument
	}
	n, err := s.conn.rowsAffected(s.conn.q.ConsumePin(ctx, gendb.ConsumePinParams{
		OwnerUserID: owner, WorkerID: p.WorkerID, PinID: p.PinID, ExpiresMs: p.ExpiresMS,
	}))
	return n == 1, err
}

func (s *workspaceStore) LivePinReservations(ctx context.Context, userID userid.UserID, workerID string, pinIDs []string, cutoffMS int64) ([]string, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, store.ErrInvalidArgument
	}
	if len(pinIDs) == 0 {
		return nil, nil
	}
	ids, err := s.conn.q.LivePinReservations(ctx, gendb.LivePinReservationsParams{
		OwnerUserID: owner, WorkerID: workerID, PinIds: pinIDs, ExpiresMs: cutoffMS,
	})
	return ids, s.conn.queryError(err)
}

func (s *workspaceStore) ExpirePinReservationsByIDs(ctx context.Context, userID userid.UserID, workerID string, pinIDs []string, cutoffMS int64) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return 0, store.ErrInvalidArgument
	}
	if len(pinIDs) == 0 {
		return 0, nil
	}
	return s.conn.rowsAffected(s.conn.q.ExpirePinReservationsByIDs(ctx, gendb.ExpirePinReservationsByIDsParams{
		OwnerUserID: owner, WorkerID: workerID, ExpiresMs: cutoffMS, PinIds: pinIDs,
	}))
}

func (s *workspaceStore) GetByID(ctx context.Context, id string) (*store.Workspace, error) {
	w, err := s.conn.q.GetWorkspaceByID(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBWorkspace(w)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *workspaceStore) GetByIDIncludeDeleted(ctx context.Context, id string) (*store.Workspace, error) {
	w, err := s.conn.q.GetWorkspaceByIDIncludeDeleted(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBWorkspace(w)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *workspaceStore) ListByIDs(ctx context.Context, ids []string) ([]store.Workspace, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListWorkspacesByIDs(ctx, ids)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBWorkspace)
}

func (s *workspaceStore) ListAccessible(ctx context.Context, p store.ListAccessibleWorkspacesParams) ([]store.Workspace, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	filter, hasPrefix, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return nil, err
	}
	if hasPrefix {
		if !filter.Exact && !filter.HasUpper {
			return nil, nil
		}
		var rows []gendb.Workspace
		if filter.Exact {
			rows, err = s.conn.q.ListAccessibleWorkspacesByIDExact(ctx, gendb.ListAccessibleWorkspacesByIDExactParams{
				ID:     filter.Lower,
				UserID: owner,
			})
		} else {
			rows, err = s.conn.q.ListAccessibleWorkspacesByIDPrefix(ctx, gendb.ListAccessibleWorkspacesByIDPrefixParams{
				IDLo:   filter.Lower,
				IDHi:   filter.Upper,
				UserID: owner,
			})
		}
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		return store.MapSliceErr(rows, s.conn.fromDBWorkspace)
	}
	rows, err := s.conn.q.ListAccessibleWorkspaces(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSliceErr(rows, s.conn.fromDBWorkspace)
}

func (s *workspaceStore) Rename(ctx context.Context, p store.RenameWorkspaceParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	title, err := s.conn.ks.SealString(p.Title, sqlutil.WorkspaceTitleAAD(p.ID))
	if err != nil {
		return 0, err
	}
	return s.conn.rowsAffected(s.conn.q.RenameWorkspace(ctx, gendb.RenameWorkspaceParams{
		Title:       title,
		ID:          p.ID,
		OwnerUserID: owner,
	}))
}

func (s *workspaceStore) SoftDelete(ctx context.Context, p store.SoftDeleteWorkspaceParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	return s.conn.rowsAffected(s.conn.q.SoftDeleteWorkspace(ctx, gendb.SoftDeleteWorkspaceParams{
		Now:         sqltime.SQLiteNullTimeOf(time.Now().UTC()),
		ID:          p.ID,
		OwnerUserID: owner,
	}))
}

func (s *workspaceStore) SoftDeleteAllByUser(ctx context.Context, ownerUserID userid.UserID) error {
	owner, ok := userid.OwnerFilter(ownerUserID)
	if !ok {
		// An unminted caller specifies no user, so a bulk mutation must refuse
		// rather than address every blank-owner row -- or report success
		// having changed nothing. See userid.OwnerFilter.
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.SoftDeleteAllWorkspacesByUser(ctx, gendb.SoftDeleteAllWorkspacesByUserParams{
		Now:         sqltime.SQLiteNullTimeOf(time.Now().UTC()),
		OwnerUserID: owner,
	}))
}

func (s *workspaceStore) LockForArtifactViewer(ctx context.Context, id string) (*store.Workspace, error) {
	if !s.conn.inTx() {
		return nil, store.ErrLockingReadOutsideTransaction
	}
	w, err := s.conn.q.LockWorkspaceForArtifactViewer(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out, err := s.conn.fromDBWorkspace(w)
	if err != nil {
		return nil, err
	}
	return &out, nil
}
