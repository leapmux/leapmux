package sqlite

import (
	"context"
	"math"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type workspaceStore struct {
	conn *sqliteConn
}

var _ store.WorkspaceStore = (*workspaceStore)(nil)

func fromDBWorkspace(w gendb.Workspace) store.Workspace {
	return store.Workspace{
		ID:          w.ID,
		OwnerUserID: w.OwnerUserID,
		SealedMeta:  w.SealedMeta,
		Revision:    uint64(w.Revision),
		Pinned:      w.Pinned != 0,
		RootNodeID:  w.RootNodeID,
		CreatedAt:   w.CreatedAt.Time,
		DeletedAt:   w.DeletedAt.Ptr(),
	}
}

func (s *workspaceStore) Create(ctx context.Context, p store.CreateWorkspaceParams) error {
	return s.conn.queryError(s.conn.q.CreateWorkspace(ctx, gendb.CreateWorkspaceParams{
		ID:          p.ID,
		OwnerUserID: p.OwnerUserID.String(),
		SealedMeta:  p.SealedMeta,
		Pinned:      ptrconv.BoolToInt64(p.Pinned),
		RootNodeID:  p.RootNodeID,
	}))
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
	out := fromDBWorkspace(w)
	return &out, nil
}

func (s *workspaceStore) GetByIDIncludeDeleted(ctx context.Context, id string) (*store.Workspace, error) {
	w, err := s.conn.q.GetWorkspaceByIDIncludeDeleted(ctx, id)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := fromDBWorkspace(w)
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
	return store.MapSlice(rows, fromDBWorkspace), nil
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
		return store.MapSlice(rows, fromDBWorkspace), nil
	}
	rows, err := s.conn.q.ListAccessibleWorkspaces(ctx, owner)
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, fromDBWorkspace), nil
}

func (s *workspaceStore) ListActive(ctx context.Context, p store.ListAccessibleWorkspacesParams) ([]store.Workspace, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	filter, _, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return nil, err
	}
	lo, hi, empty := filter.Range()
	if empty {
		return nil, nil
	}
	rows, err := s.conn.q.ListActiveWorkspaces(ctx, gendb.ListActiveWorkspacesParams{
		UserID:              owner,
		IDLo:                lo,
		IDHi:                hi,
		ArchivedSectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return filter.OrderWorkspaces(store.MapSlice(rows, fromDBWorkspace)), nil
}

func (s *workspaceStore) ListArchived(ctx context.Context, p store.ListArchivedWorkspacesParams) (store.ArchivedWorkspacePage, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return store.ArchivedWorkspacePage{}, nil
	}
	filter, _, err := store.ParseIDPrefix(p.IDPrefix)
	if err != nil {
		return store.ArchivedWorkspacePage{}, err
	}
	cursor, err := store.ParseRankCursor(p.Cursor)
	if err != nil {
		return store.ArchivedWorkspacePage{}, err
	}
	lo, hi, empty := filter.Range()
	if empty {
		return store.ArchivedWorkspacePage{}, nil
	}
	rows, err := s.conn.q.ListArchivedWorkspaces(ctx, gendb.ListArchivedWorkspacesParams{
		UserID:              owner,
		ArchivedSectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		IDLo:                lo,
		IDHi:                hi,
		CursorPosition:      cursor.Position,
		CursorID:            cursor.ID,
		Limit:               store.FetchLimit(p.Limit),
	})
	if err != nil {
		return store.ArchivedWorkspacePage{}, s.conn.queryError(err)
	}
	return store.NewArchivedWorkspacePage(rows, p.Limit,
		func(r gendb.ListArchivedWorkspacesRow) store.Workspace { return fromDBWorkspace(r.Workspace) },
		func(r gendb.ListArchivedWorkspacesRow) string { return r.SectionPosition },
	), nil
}

func (s *workspaceStore) UpdateMeta(ctx context.Context, p store.UpdateWorkspaceMetaParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	if p.ExpectedRevision > math.MaxInt64 {
		return 0, nil // No stored revision reaches this value.
	}
	return s.conn.rowsAffected(s.conn.q.UpdateWorkspaceMeta(ctx, gendb.UpdateWorkspaceMetaParams{
		SealedMeta:       p.SealedMeta,
		ID:               p.ID,
		OwnerUserID:      owner,
		ExpectedRevision: int64(p.ExpectedRevision),
	}))
}

func (s *workspaceStore) SetPinned(ctx context.Context, p store.SetWorkspacePinnedParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.OwnerUserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return 0, nil
	}
	return s.conn.rowsAffected(s.conn.q.SetWorkspacePinned(ctx, gendb.SetWorkspacePinnedParams{
		Pinned:      ptrconv.BoolToInt64(p.Pinned),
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
	out := fromDBWorkspace(w)
	return &out, nil
}
