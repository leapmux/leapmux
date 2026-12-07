package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// bulkUpsertChunkRows is the per-statement row cap for bulk-upsert
// SQL constructed at runtime. MySQL allows up to 65535 placeholders per
// prepared statement; the ten-column upsert uses 10 per row, so 4096
// rows (40960 placeholders) stays well under that limit while still
// avoiding pathological packet sizes (max_allowed_packet defaults to
// 64 MB, way more than 4096 rows worth of small VARCHARs).
const bulkUpsertChunkRows = 4096

// bulkDeleteChunkRows is the per-statement key cap for bulk-delete
// SQL. Two placeholders per (user_id, tab_id) pair -> 16384 keys per
// chunk under the 65535-placeholder cap.
const bulkDeleteChunkRows = 16384

type workspaceTabIndexStore struct {
	conn *mysqlConn
}

var _ store.WorkspaceTabIndexStore = (*workspaceTabIndexStore)(nil)

func (s *workspaceTabIndexStore) UpsertOwned(ctx context.Context, p store.UpsertTabParams) error {
	return s.conn.queryError(s.conn.q.UpsertOwnedTab(ctx, gendb.UpsertOwnedTabParams{
		UserID:            p.UserID.String(),
		WorkspaceID:       p.WorkspaceID,
		TabType:           p.TabType,
		TabID:             p.TabID,
		WorkerID:          p.WorkerID,
		TileID:            p.TileID,
		Position:          p.Position,
		ParentTabID:       p.ParentTabID,
		NativeRootAgentID: p.NativeRootAgentID,
		Rendered:          p.Rendered,
	}))
}

// BulkUpsert runs each chunk of up to bulkUpsertChunkRows rows as a single
// INSERT ... VALUES (...), (...) ON DUPLICATE KEY UPDATE statement.
func (s *workspaceTabIndexStore) BulkUpsert(ctx context.Context, rows []store.UpsertTabParams) error {
	return sqlutil.BulkUpsertTabs(ctx, s.conn.exec, rows, sqlutil.BulkUpsertTabsConfig{
		ConflictSuffix: " ON DUPLICATE KEY UPDATE workspace_id = VALUES(workspace_id), tab_type = VALUES(tab_type), worker_id = VALUES(worker_id), tile_id = VALUES(tile_id), position = VALUES(position), parent_tab_id = VALUES(parent_tab_id), native_root_agent_id = VALUES(native_root_agent_id), rendered = VALUES(rendered)",
		ChunkRows:      bulkUpsertChunkRows,
	}, s.conn.queryError)
}

// BulkDelete runs each chunk as a single DELETE ... WHERE (user_id, tab_id)
// IN ((?, ?), ...) statement.
func (s *workspaceTabIndexStore) BulkDelete(ctx context.Context, keys []store.TabIndexKey) error {
	return sqlutil.BulkDeleteTabs(ctx, s.conn.exec, keys, bulkDeleteChunkRows, s.conn.queryError)
}

func (s *workspaceTabIndexStore) ListOwnedByWorker(ctx context.Context, p store.ListOwnedTabsByWorkerParams) ([]store.WorkerTabStateRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	rows, err := s.conn.q.ListOwnedTabsByWorker(ctx, gendb.ListOwnedTabsByWorkerParams{
		ArchivedSectionType:  leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		ArchivedArchiveState: int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED),
		ActiveArchiveState:   int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE),
		UserID:               owner,
		WorkerID:             p.WorkerID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, ownedTabStateRowFromDB), nil
}

func (s *workspaceTabIndexStore) ListOwnedTabsByWorkspace(ctx context.Context, p store.ListOwnedTabsByWorkspaceParams) ([]store.OwnedTabRef, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// See ListOwnedByWorker above.
		return nil, nil
	}
	rows, err := s.conn.q.ListOwnedTabsByWorkspace(ctx, gendb.ListOwnedTabsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: p.WorkspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, ownedTabRefFromDB), nil
}

func (s *workspaceTabIndexStore) GetOwned(ctx context.Context, p store.GetOwnedTabParams) (*store.WorkspaceTabRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// See ListOwnedByWorker above; an ownership gate must refuse rather
		// than bind a blank owner.
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetOwnedTab(ctx, gendb.GetOwnedTabParams{
		UserID: owner,
		TabID:  p.TabID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, s.conn.queryError(err)
	}
	out := tabRowFromDB(row)
	return &out, nil
}

func (s *workspaceTabIndexStore) ListOwnedByIDs(ctx context.Context, p store.ListOwnedTabsByIDsParams) ([]store.WorkspaceTabRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || len(p.TabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListOwnedTabsByIDs(ctx, gendb.ListOwnedTabsByIDsParams{
		UserID: owner,
		TabIds: p.TabIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, tabRowFromDB), nil
}

func (s *workspaceTabIndexStore) ListRenderedByWorkspaceIDs(ctx context.Context, p store.ListRenderedTabsByWorkspaceIDsParams) ([]store.WorkspaceTabRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, nil
	}
	if len(p.WorkspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListRenderedTabsByWorkspaceIDs(ctx, gendb.ListRenderedTabsByWorkspaceIDsParams{
		UserID:       owner,
		WorkspaceIds: p.WorkspaceIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, tabRowFromDB), nil
}

func (s *workspaceTabIndexStore) ListRenderedByIDPrefix(ctx context.Context, p store.ListRenderedTabsByIDPrefixParams) ([]store.WorkspaceTabRow, error) {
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
	if !hasPrefix {
		return nil, fmt.Errorf("%w: id_prefix is required", store.ErrInvalidArgument)
	}
	if !filter.Exact && !filter.HasUpper {
		return nil, nil
	}
	var rows []gendb.WorkspaceTabOwned
	switch {
	case len(p.WorkspaceIDs) == 0 && filter.Exact:
		rows, err = s.conn.q.ListRenderedTabsByExactID(ctx, gendb.ListRenderedTabsByExactIDParams{
			UserID: owner,
			TabID:  filter.Lower,
		})
	case len(p.WorkspaceIDs) == 0:
		rows, err = s.conn.q.ListRenderedTabsByIDPrefix(ctx, gendb.ListRenderedTabsByIDPrefixParams{
			UserID: owner,
			IDLo:   filter.Lower,
			IDHi:   filter.Upper,
		})
	case filter.Exact:
		rows, err = s.conn.q.ListRenderedTabsByWorkspaceIDsAndExactID(ctx, gendb.ListRenderedTabsByWorkspaceIDsAndExactIDParams{
			UserID:       owner,
			WorkspaceIds: p.WorkspaceIDs,
			TabID:        filter.Lower,
		})
	default:
		rows, err = s.conn.q.ListRenderedTabsByWorkspaceIDsAndIDPrefix(ctx, gendb.ListRenderedTabsByWorkspaceIDsAndIDPrefixParams{
			UserID:       owner,
			WorkspaceIds: p.WorkspaceIDs,
			IDLo:         filter.Lower,
			IDHi:         filter.Upper,
		})
	}
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, tabRowFromDB), nil
}

func (s *workspaceTabIndexStore) LocateAccessibleRendered(ctx context.Context, p store.LocateAccessibleRenderedTabParams) (*store.WorkspaceTabRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		// An unminted caller owns nothing; binding "" would MATCH every
		// blank-owner row rather than none. See userid.OwnerFilter.
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.LocateAccessibleRenderedTab(ctx, gendb.LocateAccessibleRenderedTabParams{
		UserID:  owner,
		TabID:   p.TabID,
		TabType: p.TabType,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, s.conn.queryError(err)
	}
	out := tabRowFromDB(row)
	return &out, nil
}

// ownedTabRefFromDB converts a workspace snapshot row to the store type.
func ownedTabRefFromDB(r gendb.ListOwnedTabsByWorkspaceRow) store.OwnedTabRef {
	return store.OwnedTabRef{
		WorkerID:          r.WorkerID,
		TabType:           r.TabType,
		TabID:             r.TabID,
		NativeRootAgentID: r.NativeRootAgentID,
	}
}

func ownedTabStateRowFromDB(r gendb.ListOwnedTabsByWorkerRow) store.WorkerTabStateRow {
	return store.WorkerTabStateRow{
		UserID:       r.UserID,
		WorkspaceID:  r.WorkspaceID,
		TabType:      r.TabType,
		TabID:        r.TabID,
		WorkerID:     r.WorkerID,
		ArchiveState: leapmuxv1.WorkspaceArchiveState(r.ArchiveState),
	}
}

// tabRowFromDB converts one generated workspace_tab_owned row to the store
// shape.
func tabRowFromDB(r gendb.WorkspaceTabOwned) store.WorkspaceTabRow {
	return store.WorkspaceTabRow{
		UserID:            r.UserID,
		WorkspaceID:       r.WorkspaceID,
		TabType:           r.TabType,
		TabID:             r.TabID,
		WorkerID:          r.WorkerID,
		TileID:            r.TileID,
		Position:          r.Position,
		ParentTabID:       r.ParentTabID,
		NativeRootAgentID: r.NativeRootAgentID,
		Rendered:          r.Rendered,
	}
}

func (s *workspaceTabIndexStore) GetOwnedState(ctx context.Context, p store.GetWorkerOwnedTabStateParams) (*store.WorkerTabStateRow, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.WorkerID == "" || p.TabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetWorkerOwnedTabState(ctx, gendb.GetWorkerOwnedTabStateParams{ArchivedSectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, ArchivedArchiveState: int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED), ActiveArchiveState: int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE), UserID: owner, WorkerID: p.WorkerID, TabID: p.TabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	result := ownedTabStateRowFromDB(gendb.ListOwnedTabsByWorkerRow(row))
	return &result, nil
}
