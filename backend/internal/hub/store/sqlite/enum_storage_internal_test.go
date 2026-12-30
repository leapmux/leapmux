package sqlite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
)

// TestEnumColumnsRefuseValuesOutsideTheirOrdinals proves with real writes what
// TestSQLiteEnumColumnsStoreIntegersOnly and
// TestEnumColumnChecksMatchTheirProtoRanges prove from the migration text.
//
// SQLite stores any value in an INTEGER column, so a range CHECK alone admits
// 1.5, and the row then reads back as an ordinal no Go constant has. Each
// column refuses a fraction, the UNSPECIFIED zero, and the first ordinal past
// the last one it admits.
func TestEnumColumnsRefuseValuesOutsideTheirOrdinals(t *testing.T) {
	t.Parallel()

	st, db := newSessionTestStore(t)
	ctx := context.Background()
	user := storetest.SeedUser(t, st, "enum-storage-user")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)
	tileID := id.Generate()
	_, err := db.ExecContext(ctx,
		`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, parent_id, position)
		 VALUES (?, ?, ?, ?, '', '')`,
		user.ID, tileID, workspaceID, int32(leapmuxv1.NodeKind_NODE_KIND_LEAF))
	require.NoError(t, err)

	for _, c := range []struct {
		column string
		valid  int32
		// last is the highest ordinal the column admits.
		last   int32
		insert func(value any) error
	}{
		{
			column: "layout_nodes.kind",
			valid:  int32(leapmuxv1.NodeKind_NODE_KIND_LEAF),
			last:   int32(leapmuxv1.NodeKind_NODE_KIND_GRID),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, parent_id, position)
					 VALUES (?, ?, ?, ?, '', '')`,
					user.ID, id.Generate(), workspaceID, value)
				return err
			},
		},
		{
			column: "layout_nodes.direction",
			valid:  int32(leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL),
			last:   int32(leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, parent_id, position, direction)
					 VALUES (?, ?, ?, ?, '', '', ?)`,
					user.ID, id.Generate(), workspaceID, int32(leapmuxv1.NodeKind_NODE_KIND_SPLIT), value)
				return err
			},
		},
		{
			column: "layout_tabs.tab_type",
			valid:  int32(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
			last:   int32(leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a')`,
					user.ID, id.Generate(), workspaceID, tileID, value)
				return err
			},
		},
		{
			column: "layout_tabs.display_mode",
			valid:  int32(leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SPLIT),
			last:   int32(leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SPLIT),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, display_mode)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a', ?)`,
					user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_FILE), value)
				return err
			},
		},
		{
			column: "layout_tabs.file_view_mode",
			valid:  int32(leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_SPLIT_DIFF),
			last:   int32(leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_MERGE_BASE),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, file_view_mode)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a', ?)`,
					user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_FILE), value)
				return err
			},
		},
		{
			column: "layout_tabs.file_diff_base",
			valid:  int32(leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_HEAD_VS_STAGED),
			last:   int32(leapmuxv1.TabFileDiffBase_TAB_FILE_DIFF_BASE_MERGE_BASE_VS_HEAD),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, file_diff_base)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a', ?)`,
					user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_FILE), value)
				return err
			},
		},
		{
			column: "layout_tabs.artifact_view_mode",
			valid:  int32(leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_COMPARE),
			last:   int32(leapmuxv1.TabArtifactViewMode_TAB_ARTIFACT_VIEW_MODE_COMPARE),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, artifact_view_mode)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a', ?)`,
					user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_ARTIFACT), value)
				return err
			},
		},
		{
			column: "layout_tabs.attention_mode",
			valid:  int32(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED),
			last:   int32(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, attention_mode)
					 VALUES (?, ?, ?, ?, ?, 'worker', 'a', ?)`,
					user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_AGENT), value)
				return err
			},
		},
		{
			column: "workspace_sections.section_type",
			// CUSTOM, the one type a user may hold more than once.
			valid: int32(leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS),
			last:  int32(leapmuxv1.SectionType_SECTION_TYPE_USAGE),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO workspace_sections (id, user_id, name, position, section_type, sidebar)
					 VALUES (?, ?, 'section', 'a', ?, ?)`,
					id.Generate(), user.ID, value, int32(leapmuxv1.Sidebar_SIDEBAR_LEFT))
				return err
			},
		},
		{
			column: "workspace_sections.sidebar",
			valid:  int32(leapmuxv1.Sidebar_SIDEBAR_LEFT),
			last:   int32(leapmuxv1.Sidebar_SIDEBAR_RIGHT),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO workspace_sections (id, user_id, name, position, section_type, sidebar)
					 VALUES (?, ?, 'section', 'a', ?, ?)`,
					id.Generate(), user.ID, int32(leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED), value)
				return err
			},
		},
		{
			column: "revocation_events.kind",
			valid:  int32(leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN_NARROWED),
			last:   int32(leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN_NARROWED),
			insert: func(value any) error {
				_, err := db.ExecContext(ctx,
					`INSERT INTO revocation_events (id, kind, subject_id, user_id, user_auth_generation)
					 VALUES (?, ?, 'sub', ?, 0)`,
					id.Generate(), value, user.ID)
				return err
			},
		},
	} {
		t.Run(c.column, func(t *testing.T) {
			require.NoError(t, c.insert(c.valid), "a declared ordinal must be storable")
			for name, value := range map[string]any{
				"a fraction":                    1.5,
				"the UNSPECIFIED zero":          0,
				"the ordinal past the last one": c.last + 1,
			} {
				err := c.insert(value)
				if assert.Error(t, err, "%s must refuse %s", c.column, name) {
					assert.Contains(t, err.Error(), "CHECK constraint failed", "%s must refuse %s with its CHECK", c.column, name)
				}
			}
		})
	}
}

func TestLayoutTabsAttentionModeParentConstraint(t *testing.T) {
	t.Parallel()

	st, db := newSessionTestStore(t)
	ctx := context.Background()
	user := storetest.SeedUser(t, st, "attention-parent-user")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)
	tileID := id.Generate()
	_, err := db.ExecContext(ctx,
		`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, parent_id, position)
		 VALUES (?, ?, ?, ?, '', '')`,
		user.ID, tileID, workspaceID, int32(leapmuxv1.NodeKind_NODE_KIND_LEAF))
	require.NoError(t, err)

	// DELEGATED without a parent must fail the cross-column CHECK.
	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, parent_tab_id, attention_mode)
		 VALUES (?, ?, ?, ?, ?, 'worker', 'a', '', ?)`,
		user.ID, id.Generate(), workspaceID, tileID,
		int32(leapmuxv1.TabType_TAB_TYPE_AGENT),
		int32(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "CHECK constraint failed")

	// DELEGATED with a parent succeeds.
	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, parent_tab_id, attention_mode)
		 VALUES (?, ?, ?, ?, ?, 'worker', 'a', 'parent-1', ?)`,
		user.ID, id.Generate(), workspaceID, tileID,
		int32(leapmuxv1.TabType_TAB_TYPE_AGENT),
		int32(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED))
	require.NoError(t, err)

	// MUTED without a parent succeeds.
	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, parent_tab_id, attention_mode)
		 VALUES (?, ?, ?, ?, ?, 'worker', 'b', '', ?)`,
		user.ID, id.Generate(), workspaceID, tileID,
		int32(leapmuxv1.TabType_TAB_TYPE_AGENT),
		int32(leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED))
	require.NoError(t, err)
}

func TestSQLiteLocationOrderAndRevisionTypes(t *testing.T) {
	t.Parallel()

	st, db := newSessionTestStore(t)
	ctx := context.Background()
	user := storetest.SeedUser(t, st, "location-type-user")
	workspaceID := storetest.SeedWorkspace(t, st, user.ID)
	tileID := id.Generate()
	_, err := db.ExecContext(ctx,
		`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, parent_id, position)
		 VALUES (?, ?, ?, ?, '', '')`,
		user.ID, tileID, workspaceID, int32(leapmuxv1.NodeKind_NODE_KIND_LEAF))
	require.NoError(t, err)

	// 32-character TEXT must fail workspace_location_order.location_id BLOB check.
	_, err = db.ExecContext(ctx,
		`INSERT INTO workspace_location_order (user_id, workspace_id, worker_id, location_id, ordinal)
		 VALUES (?, ?, 'worker-1', '12345678901234567890123456789012', 0)`,
		user.ID, workspaceID)
	require.Error(t, err)

	// Fractional ordinal must fail workspace_location_order.ordinal integer check.
	_, err = db.ExecContext(ctx,
		`INSERT INTO workspace_location_order (user_id, workspace_id, worker_id, location_id, ordinal)
		 VALUES (?, ?, 'worker-1', ?, 1.5)`,
		user.ID, workspaceID, make([]byte, 32))
	require.Error(t, err)

	// Fractional revision columns must fail their integer type checks.
	_, err = db.ExecContext(ctx,
		`INSERT INTO user_sync_heads (user_id, rev, last_layout_rev) VALUES (?, 2, 1.5)`,
		user.ID)
	require.Error(t, err)

	_, err = db.ExecContext(ctx,
		`INSERT INTO workspace_section_items (workspace_id, user_id, position, archived_layout_rev)
		 VALUES (?, ?, 'n', 1.5)`,
		workspaceID, user.ID)
	require.Error(t, err)

	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_nodes (user_id, node_id, workspace_id, kind, leaf_rev, parent_id, position)
		 VALUES (?, ?, ?, ?, 1.5, '', '')`,
		user.ID, id.Generate(), workspaceID, int32(leapmuxv1.NodeKind_NODE_KIND_LEAF))
	require.Error(t, err)

	_, err = db.ExecContext(ctx,
		`INSERT INTO layout_tabs (user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position, created_rev)
		 VALUES (?, ?, ?, ?, ?, 'worker', 'c', 1.5)`,
		user.ID, id.Generate(), workspaceID, tileID, int32(leapmuxv1.TabType_TAB_TYPE_AGENT))
	require.Error(t, err)
}
