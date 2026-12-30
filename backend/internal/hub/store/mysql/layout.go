package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/mysql/generated/db"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type layoutStore struct {
	conn *mysqlConn
}

var _ store.LayoutStore = (*layoutStore)(nil)

func nullInt32FromInt32Ptr(v *int32) sql.NullInt32 {
	if v == nil {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: *v, Valid: true}
}

func int32PtrFromNullInt32(v sql.NullInt32) *int32 {
	if !v.Valid {
		return nil
	}
	n := v.Int32
	return &n
}

func layoutNodeFromDB(r gendb.LayoutNode) store.LayoutNode {
	return store.LayoutNode{
		UserID:        r.UserID,
		NodeID:        r.NodeID,
		WorkspaceID:   r.WorkspaceID,
		Kind:          r.Kind,
		LeafRev:       uint64(r.LeafRev),
		ParentID:      r.ParentID,
		Position:      r.Position,
		Direction:     r.Direction,
		RatiosJSON:    ptrconv.NullStringToPtr(r.RatiosJson),
		GridRows:      int32PtrFromNullInt32(r.GridRows),
		GridCols:      int32PtrFromNullInt32(r.GridCols),
		RowRatiosJSON: ptrconv.NullStringToPtr(r.RowRatiosJson),
		ColRatiosJSON: ptrconv.NullStringToPtr(r.ColRatiosJson),
	}
}

func layoutFloatingWindowFromDB(r gendb.LayoutFloatingWindow) store.LayoutFloatingWindow {
	return store.LayoutFloatingWindow{
		UserID:      r.UserID,
		WindowID:    r.WindowID,
		WorkspaceID: r.WorkspaceID,
		RootNodeID:  r.RootNodeID,
		X:           r.X,
		Y:           r.Y,
		Width:       r.Width,
		Height:      r.Height,
		Opacity:     r.Opacity,
	}
}

func layoutTabFromDB(t gendb.LayoutTab, nativeRootAgentID string) store.LayoutTab {
	return store.LayoutTab{
		UserID:            t.UserID,
		TabID:             t.TabID,
		WorkspaceID:       t.WorkspaceID,
		TileID:            t.TileID,
		TabType:           t.TabType,
		WorkerID:          t.WorkerID,
		Position:          t.Position,
		ParentTabID:       t.ParentTabID,
		ParentRev:         uint64(t.ParentRev),
		CreatedRev:        uint64(t.CreatedRev),
		UpdatedRev:        uint64(t.UpdatedRev),
		NativeRootAgentID: nativeRootAgentID,
		DisplayMode:       t.DisplayMode,
		FileViewMode:      t.FileViewMode,
		FileDiffBase:      t.FileDiffBase,
		ArtifactViewMode:  t.ArtifactViewMode,
		AttentionMode:     t.AttentionMode,
		Pinned:            t.Pinned,
	}
}

func nativeAgentLineageFromDB(r gendb.NativeAgentTabLineage) store.NativeAgentTabLineage {
	return store.NativeAgentTabLineage{
		UserID:      r.UserID,
		TabID:       r.TabID,
		WorkerID:    r.WorkerID,
		RootAgentID: r.RootAgentID,
	}
}

func checkoutPinFromDB(r gendb.WorkspaceCheckoutPin) store.WorkspaceCheckoutPin {
	return store.WorkspaceCheckoutPin{
		UserID:      r.UserID,
		WorkspaceID: r.WorkspaceID,
		PinID:       r.PinID,
		WorkerID:    r.WorkerID,
		CreatedAt:   r.CreatedAt.Time,
	}
}

// --- Nodes ---

func (s *layoutStore) ListNodesByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutNode, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutNodesByWorkspaces(ctx, gendb.ListLayoutNodesByWorkspacesParams{
		UserID:       owner,
		WorkspaceIds: workspaceIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, layoutNodeFromDB), nil
}

func (s *layoutStore) ListNodesByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]store.LayoutNode, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutNodesByWorkspace(ctx, gendb.ListLayoutNodesByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, layoutNodeFromDB), nil
}

func (s *layoutStore) ListNodesByIDs(ctx context.Context, userID userid.UserID, nodeIDs []string) ([]store.LayoutNode, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(nodeIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutNodesByIDs(ctx, gendb.ListLayoutNodesByIDsParams{
		UserID:  owner,
		NodeIds: nodeIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, layoutNodeFromDB), nil
}

func (s *layoutStore) GetNode(ctx context.Context, userID userid.UserID, nodeID string) (*store.LayoutNode, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || nodeID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetLayoutNode(ctx, gendb.GetLayoutNodeParams{
		UserID: owner,
		NodeID: nodeID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := layoutNodeFromDB(row)
	return &out, nil
}

func (s *layoutStore) LocateTile(ctx context.Context, userID userid.UserID, tileID string) (*store.LayoutNode, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || tileID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.LocateLayoutTile(ctx, gendb.LocateLayoutTileParams{
		UserID: owner,
		NodeID: tileID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := layoutNodeFromDB(row)
	return &out, nil
}

func (s *layoutStore) UpsertNode(ctx context.Context, p store.UpsertLayoutNodeParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	if err := p.Validate(); err != nil {
		return err
	}
	return s.conn.queryError(s.conn.q.UpsertLayoutNode(ctx, gendb.UpsertLayoutNodeParams{
		UserID:        owner,
		NodeID:        p.NodeID,
		WorkspaceID:   p.WorkspaceID,
		Kind:          p.Kind,
		LeafRev:       int64(p.LeafRev),
		ParentID:      p.ParentID,
		Position:      p.Position,
		Direction:     p.Direction,
		RatiosJson:    ptrconv.PtrToNullString(p.RatiosJSON),
		GridRows:      nullInt32FromInt32Ptr(p.GridRows),
		GridCols:      nullInt32FromInt32Ptr(p.GridCols),
		RowRatiosJson: ptrconv.PtrToNullString(p.RowRatiosJSON),
		ColRatiosJson: ptrconv.PtrToNullString(p.ColRatiosJSON),
	}))
}

func (s *layoutStore) UpdateNodesWorkspace(ctx context.Context, userID userid.UserID, nodeIDs []string, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	if len(nodeIDs) == 0 {
		return nil
	}
	return s.conn.queryError(s.conn.q.UpdateLayoutNodesWorkspace(ctx, gendb.UpdateLayoutNodesWorkspaceParams{
		WorkspaceID: workspaceID,
		UserID:      owner,
		NodeIds:     nodeIDs,
	}))
}

func (s *layoutStore) DeleteNodesByIDs(ctx context.Context, userID userid.UserID, nodeIDs []string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	if len(nodeIDs) == 0 {
		return nil
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutNodesByIDs(ctx, gendb.DeleteLayoutNodesByIDsParams{
		UserID:  owner,
		NodeIds: nodeIDs,
	}))
}

func (s *layoutStore) DeleteNodesByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutNodesByWorkspace(ctx, gendb.DeleteLayoutNodesByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	}))
}

// --- Floating windows ---

func (s *layoutStore) ListFloatingWindowsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutFloatingWindow, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutFloatingWindowsByWorkspaces(ctx, gendb.ListLayoutFloatingWindowsByWorkspacesParams{
		UserID:       owner,
		WorkspaceIds: workspaceIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, layoutFloatingWindowFromDB), nil
}

func (s *layoutStore) ListFloatingWindowsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]store.LayoutFloatingWindow, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutFloatingWindowsByWorkspace(ctx, gendb.ListLayoutFloatingWindowsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, layoutFloatingWindowFromDB), nil
}

func (s *layoutStore) GetFloatingWindow(ctx context.Context, userID userid.UserID, windowID string) (*store.LayoutFloatingWindow, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || windowID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetLayoutFloatingWindow(ctx, gendb.GetLayoutFloatingWindowParams{
		UserID:   owner,
		WindowID: windowID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := layoutFloatingWindowFromDB(row)
	return &out, nil
}

func (s *layoutStore) UpsertFloatingWindow(ctx context.Context, p store.UpsertLayoutFloatingWindowParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
		return store.ErrInvalidArgument
	}
	if err := p.Validate(); err != nil {
		return err
	}
	// Update by primary key first so a new window_id that collides on the
	// secondary UNIQUE (user_id, root_node_id) constraint fails on insert
	// instead of silently overwriting the existing window row (which MySQL
	// ON DUPLICATE KEY UPDATE would do). clientFoundRows is forced on for
	// this connection, so rowsAffected == 1 even when values are unchanged.
	n, err := s.conn.rowsAffected(s.conn.q.UpdateLayoutFloatingWindow(ctx, gendb.UpdateLayoutFloatingWindowParams{
		WorkspaceID: p.WorkspaceID,
		RootNodeID:  p.RootNodeID,
		X:           p.X,
		Y:           p.Y,
		Width:       p.Width,
		Height:      p.Height,
		Opacity:     p.Opacity,
		UserID:      owner,
		WindowID:    p.WindowID,
	}))
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	return s.conn.queryError(s.conn.q.InsertLayoutFloatingWindow(ctx, gendb.InsertLayoutFloatingWindowParams{
		UserID:      owner,
		WindowID:    p.WindowID,
		WorkspaceID: p.WorkspaceID,
		RootNodeID:  p.RootNodeID,
		X:           p.X,
		Y:           p.Y,
		Width:       p.Width,
		Height:      p.Height,
		Opacity:     p.Opacity,
	}))
}

func (s *layoutStore) DeleteFloatingWindow(ctx context.Context, userID userid.UserID, windowID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || windowID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutFloatingWindow(ctx, gendb.DeleteLayoutFloatingWindowParams{
		UserID:   owner,
		WindowID: windowID,
	}))
}

func (s *layoutStore) DeleteFloatingWindowsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutFloatingWindowsByWorkspace(ctx, gendb.DeleteLayoutFloatingWindowsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	}))
}

// --- Tabs ---

func (s *layoutStore) ListTabsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutTabsByWorkspaces(ctx, gendb.ListLayoutTabsByWorkspacesParams{
		UserID:       owner,
		WorkspaceIds: workspaceIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListLayoutTabsByWorkspacesRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) ListTabsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutTabsByWorkspace(ctx, gendb.ListLayoutTabsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListLayoutTabsByWorkspaceRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) ListTabsByTile(ctx context.Context, userID userid.UserID, tileID string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || tileID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutTabsByTile(ctx, gendb.ListLayoutTabsByTileParams{
		UserID: owner,
		TileID: tileID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListLayoutTabsByTileRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) ListTabsByIDs(ctx context.Context, userID userid.UserID, tabIDs []string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(tabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutTabsByIDs(ctx, gendb.ListLayoutTabsByIDsParams{
		UserID: owner,
		TabIds: tabIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListLayoutTabsByIDsRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) ListTabsByParentIDs(ctx context.Context, userID userid.UserID, parentTabIDs []string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(parentTabIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLayoutTabsByParentIDs(ctx, gendb.ListLayoutTabsByParentIDsParams{
		UserID:       owner,
		ParentTabIds: parentTabIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListLayoutTabsByParentIDsRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) ListTabsByIDPrefix(ctx context.Context, p store.ListLayoutTabsByIDPrefixParams) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok {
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
	switch {
	case len(p.WorkspaceIDs) == 0 && filter.Exact:
		rows, err := s.conn.q.ListTabsByIDExact(ctx, gendb.ListTabsByIDExactParams{
			UserID: owner,
			TabID:  filter.Lower,
		})
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		return store.MapSlice(rows, func(r gendb.ListTabsByIDExactRow) store.LayoutTab {
			return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
		}), nil
	case len(p.WorkspaceIDs) == 0:
		rows, err := s.conn.q.ListTabsByIDPrefix(ctx, gendb.ListTabsByIDPrefixParams{
			UserID: owner,
			IDLo:   filter.Lower,
			IDHi:   filter.Upper,
		})
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		return store.MapSlice(rows, func(r gendb.ListTabsByIDPrefixRow) store.LayoutTab {
			return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
		}), nil
	case filter.Exact:
		rows, err := s.conn.q.ListTabsByIDExactInWorkspaces(ctx, gendb.ListTabsByIDExactInWorkspacesParams{
			UserID:       owner,
			TabID:        filter.Lower,
			WorkspaceIds: p.WorkspaceIDs,
		})
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		return store.MapSlice(rows, func(r gendb.ListTabsByIDExactInWorkspacesRow) store.LayoutTab {
			return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
		}), nil
	default:
		rows, err := s.conn.q.ListTabsByIDPrefixInWorkspaces(ctx, gendb.ListTabsByIDPrefixInWorkspacesParams{
			UserID:       owner,
			IDLo:         filter.Lower,
			IDHi:         filter.Upper,
			WorkspaceIds: p.WorkspaceIDs,
		})
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		return store.MapSlice(rows, func(r gendb.ListTabsByIDPrefixInWorkspacesRow) store.LayoutTab {
			return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
		}), nil
	}
}

func (s *layoutStore) GetTab(ctx context.Context, userID userid.UserID, tabID string) (*store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || tabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetLayoutTab(ctx, gendb.GetLayoutTabParams{
		UserID: owner,
		TabID:  tabID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := layoutTabFromDB(row.LayoutTab, row.NativeRootAgentID)
	return &out, nil
}

func (s *layoutStore) LocateTab(ctx context.Context, p store.LocateLayoutTabParams) (*store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" {
		return nil, store.ErrNotFound
	}
	if p.TabType == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
		row, err := s.conn.q.LocateLayoutTabAnyType(ctx, gendb.LocateLayoutTabAnyTypeParams{
			UserID: owner,
			TabID:  p.TabID,
		})
		if err != nil {
			return nil, s.conn.queryError(err)
		}
		out := layoutTabFromDB(row.LayoutTab, row.NativeRootAgentID)
		return &out, nil
	}
	row, err := s.conn.q.LocateLayoutTabByType(ctx, gendb.LocateLayoutTabByTypeParams{
		UserID:  owner,
		TabID:   p.TabID,
		TabType: p.TabType,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := layoutTabFromDB(row.LayoutTab, row.NativeRootAgentID)
	return &out, nil
}

func (s *layoutStore) ListOwnedTabsByWorker(ctx context.Context, userID userid.UserID, workerID string) ([]store.OwnedTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListOwnedTabsByWorker(ctx, gendb.ListOwnedTabsByWorkerParams{
		ArchivedSectionType:  leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		ArchivedArchiveState: int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED),
		ActiveArchiveState:   int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE),
		UserID:               owner,
		WorkerID:             workerID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListOwnedTabsByWorkerRow) store.OwnedTab {
		return store.OwnedTab{
			LayoutTab:    layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID),
			ArchiveState: leapmuxv1.WorkspaceArchiveState(r.ArchiveState),
		}
	}), nil
}

func (s *layoutStore) GetOwnedTabState(ctx context.Context, userID userid.UserID, workerID, tabID string) (*store.OwnedTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" || tabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetOwnedTabState(ctx, gendb.GetOwnedTabStateParams{
		ArchivedSectionType:  leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		ArchivedArchiveState: int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED),
		ActiveArchiveState:   int64(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE),
		UserID:               owner,
		WorkerID:             workerID,
		TabID:                tabID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := store.OwnedTab{
		LayoutTab:    layoutTabFromDB(row.LayoutTab, row.NativeRootAgentID),
		ArchiveState: leapmuxv1.WorkspaceArchiveState(row.ArchiveState),
	}
	return &out, nil
}

func (s *layoutStore) UpsertTab(ctx context.Context, p store.UpsertLayoutTabParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.WorkspaceID == "" || p.TileID == "" ||
		p.CreatedRev > math.MaxInt64 || p.ParentRev > math.MaxInt64 || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpsertLayoutTab(ctx, gendb.UpsertLayoutTabParams{
		UserID:           owner,
		TabID:            p.TabID,
		WorkspaceID:      p.WorkspaceID,
		TileID:           p.TileID,
		TabType:          p.TabType,
		WorkerID:         p.WorkerID,
		Position:         p.Position,
		ParentTabID:      p.ParentTabID,
		ParentRev:        int64(p.ParentRev),
		CreatedRev:       int64(p.CreatedRev),
		UpdatedRev:       int64(p.UpdatedRev),
		DisplayMode:      p.DisplayMode,
		FileViewMode:     p.FileViewMode,
		FileDiffBase:     p.FileDiffBase,
		ArtifactViewMode: p.ArtifactViewMode,
		AttentionMode:    store.NormalizeTabAttentionMode(p.AttentionMode),
		Pinned:           p.Pinned,
	}))
}

func (s *layoutStore) RepointTabsTile(ctx context.Context, p store.RepointTabTileParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.WorkspaceID == "" || p.TileID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.RepointLayoutTabTile(ctx, gendb.RepointLayoutTabTileParams{
		WorkspaceID: p.WorkspaceID,
		TileID:      p.TileID,
		Position:    p.Position,
		UpdatedRev:  int64(p.UpdatedRev),
		UserID:      owner,
		TabID:       p.TabID,
	}))
}

func (s *layoutStore) RepointTabsTileBulk(ctx context.Context, p store.RepointTabsTileBulkParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.ToWorkspaceID == "" || p.ToTileID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	if len(p.FromTileIDs) == 0 {
		return nil
	}
	return s.conn.queryError(s.conn.q.RepointLayoutTabsTileBulk(ctx, gendb.RepointLayoutTabsTileBulkParams{
		ToWorkspaceID: p.ToWorkspaceID,
		ToTileID:      p.ToTileID,
		UpdatedRev:    int64(p.UpdatedRev),
		UserID:        owner,
		FromTileIds:   p.FromTileIDs,
	}))
}

func (s *layoutStore) UpdateTabParent(ctx context.Context, p store.UpdateTabParentParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpdateLayoutTabParent(ctx, gendb.UpdateLayoutTabParentParams{
		ParentTabID:   p.ParentTabID,
		UpdatedRev:    int64(p.UpdatedRev),
		DelegatedMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
		NormalMode:    leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		UserID:        owner,
		TabID:         p.TabID,
	}))
}

func (s *layoutStore) DetachTabsByParentIDs(ctx context.Context, p store.DetachTabsByParentIDsParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.UpdatedRev > math.MaxInt64 {
		return 0, store.ErrInvalidArgument
	}
	if len(p.ParentTabIDs) == 0 {
		return 0, nil
	}
	return s.conn.rowsAffected(s.conn.q.DetachLayoutTabsByParentIDs(ctx, gendb.DetachLayoutTabsByParentIDsParams{
		UpdatedRev:    int64(p.UpdatedRev),
		DelegatedMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
		NormalMode:    leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_NORMAL,
		UserID:        owner,
		ParentTabIds:  p.ParentTabIDs,
	}))
}

func (s *layoutStore) UpdateTabPresentation(ctx context.Context, p store.UpdateTabPresentationParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpdateLayoutTabPresentation(ctx, gendb.UpdateLayoutTabPresentationParams{
		DisplayMode:      p.DisplayMode,
		FileViewMode:     p.FileViewMode,
		FileDiffBase:     p.FileDiffBase,
		ArtifactViewMode: p.ArtifactViewMode,
		UpdatedRev:       int64(p.UpdatedRev),
		UserID:           owner,
		TabID:            p.TabID,
	}))
}

func (s *layoutStore) UpdateTabAttentionMode(ctx context.Context, p store.UpdateTabAttentionModeParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpdateLayoutTabAttentionMode(ctx, gendb.UpdateLayoutTabAttentionModeParams{
		AttentionMode: p.AttentionMode,
		UpdatedRev:    int64(p.UpdatedRev),
		UserID:        owner,
		TabID:         p.TabID,
	}))
}

func (s *layoutStore) UpdateTabPinned(ctx context.Context, p store.UpdateTabPinnedParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.UpdatedRev > math.MaxInt64 {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpdateLayoutTabPinned(ctx, gendb.UpdateLayoutTabPinnedParams{
		Pinned:     p.Pinned,
		Position:   p.Position,
		UpdatedRev: int64(p.UpdatedRev),
		UserID:     owner,
		TabID:      p.TabID,
	}))
}
func (s *layoutStore) DeleteTabsByIDs(ctx context.Context, userID userid.UserID, tabIDs []string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return store.ErrInvalidArgument
	}
	if len(tabIDs) == 0 {
		return nil
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutTabsByIDs(ctx, gendb.DeleteLayoutTabsByIDsParams{
		UserID: owner,
		TabIds: tabIDs,
	}))
}

func (s *layoutStore) DeleteTabsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteLayoutTabsByWorkspace(ctx, gendb.DeleteLayoutTabsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	}))
}

// --- Native agent tab lineages ---

func (s *layoutStore) GetNativeAgentLineage(ctx context.Context, userID userid.UserID, tabID string) (*store.NativeAgentTabLineage, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || tabID == "" {
		return nil, store.ErrNotFound
	}
	row, err := s.conn.q.GetNativeAgentLineage(ctx, gendb.GetNativeAgentLineageParams{
		UserID: owner,
		TabID:  tabID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	out := nativeAgentLineageFromDB(row)
	return &out, nil
}

func (s *layoutStore) ListNativeViewsByRoots(ctx context.Context, userID userid.UserID, workerID string, rootAgentIDs []string) ([]store.LayoutTab, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" || len(rootAgentIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListNativeViewsByRoots(ctx, gendb.ListNativeViewsByRootsParams{
		UserID:       owner,
		WorkerID:     workerID,
		RootAgentIds: rootAgentIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(r gendb.ListNativeViewsByRootsRow) store.LayoutTab {
		return layoutTabFromDB(r.LayoutTab, r.NativeRootAgentID)
	}), nil
}

func (s *layoutStore) UpsertNativeAgentLineage(ctx context.Context, p store.UpsertNativeAgentLineageParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.TabID == "" || p.WorkerID == "" || p.RootAgentID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.UpsertNativeAgentLineage(ctx, gendb.UpsertNativeAgentLineageParams{
		UserID:      owner,
		TabID:       p.TabID,
		WorkerID:    p.WorkerID,
		RootAgentID: p.RootAgentID,
	}))
}

func (s *layoutStore) UpdateTabRank(ctx context.Context, p store.UpdateTabRankParams) (int64, error) {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.WorkspaceID == "" || p.TabID == "" || p.Position == "" || p.UpdatedRev > math.MaxInt64 {
		return 0, store.ErrInvalidArgument
	}
	n, err := s.conn.q.UpdateLayoutTabRank(ctx, gendb.UpdateLayoutTabRankParams{
		UserID: owner, WorkspaceID: p.WorkspaceID, TabID: p.TabID, Position: p.Position, UpdatedRev: int64(p.UpdatedRev),
	})
	return n, s.conn.queryError(err)
}

func (s *layoutStore) MarkLocationsArranged(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.MarkLocationsArranged(ctx, gendb.MarkLocationsArrangedParams{UserID: owner, WorkspaceID: workspaceID}))
}

func (s *layoutStore) ListLocationRanksByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.LocationRank, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListLocationRanksByWorkspaces(ctx, gendb.ListLocationRanksByWorkspacesParams{UserID: owner, WorkspaceIds: workspaceIDs})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, func(row gendb.WorkspaceLocationOrder) store.LocationRank {
		return store.LocationRank{UserID: userID, WorkspaceID: row.WorkspaceID, WorkerID: row.WorkerID, LocationID: row.LocationID, Ordinal: row.Ordinal}
	}), nil
}

func (s *layoutStore) DeleteLocationRanksByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteLocationRanksByWorkspace(ctx, gendb.DeleteLocationRanksByWorkspaceParams{UserID: owner, WorkspaceID: workspaceID}))
}

func (s *layoutStore) InsertLocationRank(ctx context.Context, p store.LocationRank) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.WorkspaceID == "" || p.WorkerID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.InsertLocationRank(ctx, gendb.InsertLocationRankParams{
		UserID: owner, WorkspaceID: p.WorkspaceID, WorkerID: p.WorkerID, LocationID: p.LocationID, Ordinal: p.Ordinal,
	}))
}

// --- Workspace checkout pins ---

func (s *layoutStore) ListCheckoutPinsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]store.WorkspaceCheckoutPin, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || len(workspaceIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListCheckoutPinsByWorkspaces(ctx, gendb.ListCheckoutPinsByWorkspacesParams{
		UserID:       owner,
		WorkspaceIds: workspaceIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, checkoutPinFromDB), nil
}

func (s *layoutStore) ListCheckoutPinsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]store.WorkspaceCheckoutPin, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return nil, nil
	}
	rows, err := s.conn.q.ListCheckoutPinsByWorkspace(ctx, gendb.ListCheckoutPinsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, checkoutPinFromDB), nil
}

func (s *layoutStore) ListCheckoutPinsByWorkerAndIDs(ctx context.Context, userID userid.UserID, workerID string, pinIDs []string) ([]store.WorkspaceCheckoutPin, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workerID == "" || len(pinIDs) == 0 {
		return nil, nil
	}
	rows, err := s.conn.q.ListCheckoutPinsByWorkerAndIDs(ctx, gendb.ListCheckoutPinsByWorkerAndIDsParams{
		UserID:   owner,
		WorkerID: workerID,
		PinIds:   pinIDs,
	})
	if err != nil {
		return nil, s.conn.queryError(err)
	}
	return store.MapSlice(rows, checkoutPinFromDB), nil
}

func (s *layoutStore) UpsertCheckoutPin(ctx context.Context, p store.UpsertCheckoutPinParams) error {
	owner, ok := userid.OwnerFilter(p.UserID)
	if !ok || p.WorkspaceID == "" || p.PinID == "" || p.WorkerID == "" {
		return store.ErrInvalidArgument
	}
	createdAt := p.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return s.conn.queryError(s.conn.q.UpsertCheckoutPin(ctx, gendb.UpsertCheckoutPinParams{
		UserID:      owner,
		WorkspaceID: p.WorkspaceID,
		PinID:       p.PinID,
		WorkerID:    p.WorkerID,
		CreatedAt:   sqltime.NewMySQLTime(createdAt),
	}))
}

func (s *layoutStore) DeleteCheckoutPin(ctx context.Context, userID userid.UserID, workspaceID, pinID string) (int64, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" || pinID == "" {
		return 0, store.ErrInvalidArgument
	}
	return s.conn.rowsAffected(s.conn.q.DeleteWorkspaceCheckoutPin(ctx, gendb.DeleteWorkspaceCheckoutPinParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
		PinID:       pinID,
	}))
}

func (s *layoutStore) DeleteCheckoutPinsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error {
	owner, ok := userid.OwnerFilter(userID)
	if !ok || workspaceID == "" {
		return store.ErrInvalidArgument
	}
	return s.conn.queryError(s.conn.q.DeleteCheckoutPinsByWorkspace(ctx, gendb.DeleteCheckoutPinsByWorkspaceParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
	}))
}
