package layout_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func agentID(key string) *pb.TabIdent {
	return &pb.TabIdent{TabType: pb.TabType_TAB_TYPE_AGENT, TabId: key}
}
func splitLeaf(root, left, right string) *pb.LayoutCommand {
	return &pb.LayoutCommand{Kind: &pb.LayoutCommand_SplitTile{SplitTile: &pb.SplitTileCommand{TileId: root, ChildAId: left, ChildBId: right, Direction: pb.SplitDirection_SPLIT_DIRECTION_HORIZONTAL}}}
}
func (f *layoutFixture) submit(t *testing.T, cmd *pb.LayoutCommand) *pb.LayoutCommandCommitted {
	t.Helper()
	entry := env(1, id.Generate(), cmd)
	result := f.exec(t, id.Generate(), entry).GetResults()[0]
	require.NotNil(t, result.GetCommitted(), result.GetRejected())
	replay := f.exec(t, "", entry).GetResults()[0]
	require.True(t, proto.Equal(result, replay))
	return result.GetCommitted()
}

func (f *layoutFixture) graph(t *testing.T) *pb.LayoutStateSnapshot {
	t.Helper()
	snap, err := f.engine.GetSnapshot(t.Context(), f.owner, []string{f.ws1, f.ws2})
	require.NoError(t, err)
	return snap
}

func (f *layoutFixture) refuse(t *testing.T, cmd *pb.LayoutCommand) {
	t.Helper()
	before := f.graph(t)
	result := f.exec(t, "", env(1, id.Generate(), cmd)).GetResults()[0]
	require.NotNil(t, result.GetRejected(), cmd)
	assert.Nil(t, result.GetCommitted())
	assert.True(t, proto.Equal(before, f.graph(t)))
}

type failingLayoutWrite struct {
	store.Store
	failure string
}

func (s failingLayoutWrite) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error { s.Store = tx; return fn(s) })
}
func (s failingLayoutWrite) Layout() store.LayoutStore {
	return faultLayout{s.Store.Layout(), s.failure}
}
func (s failingLayoutWrite) WorkspaceSectionItems() store.WorkspaceSectionItemStore {
	return faultItems{s.Store.WorkspaceSectionItems(), s.failure}
}
func (s failingLayoutWrite) UserSync() store.UserSyncStore {
	return faultSync{s.Store.UserSync(), s.failure}
}

type faultSync struct {
	store.UserSyncStore
	failure string
}
type faultItems struct {
	store.WorkspaceSectionItemStore
	failure string
}
type faultLayout struct {
	store.LayoutStore
	failure string
}

var errLayoutWrite = errors.New("injected layout failure")

func (s faultSync) GetClientAck(ctx context.Context, owner userid.UserID, client string) (uint64, error) {
	if s.failure == "ack" {
		return 0, errLayoutWrite
	}
	return s.UserSyncStore.GetClientAck(ctx, owner, client)
}
func (s faultItems) SetArchivedLayoutRev(ctx context.Context, owner userid.UserID, ws string, rev uint64) (int64, error) {
	if s.failure == "stamp" {
		return 0, errLayoutWrite
	}
	return s.WorkspaceSectionItemStore.SetArchivedLayoutRev(ctx, owner, ws, rev)
}
func (s faultLayout) InsertLocationRank(ctx context.Context, p store.LocationRank) error {
	if s.failure == "insert" && p.Ordinal == 1 {
		return errLayoutWrite
	}
	return s.LayoutStore.InsertLocationRank(ctx, p)
}
func (s faultLayout) DeleteNodesByIDs(ctx context.Context, user userid.UserID, ids []string) error {
	if s.failure == "delete" {
		return errLayoutWrite
	}
	return s.LayoutStore.DeleteNodesByIDs(ctx, user, ids)
}
func (s faultLayout) RepointTabsTile(ctx context.Context, p store.RepointTabTileParams) error {
	if s.failure == "repoint" {
		return errLayoutWrite
	}
	return s.LayoutStore.RepointTabsTile(ctx, p)
}

func (f *layoutFixture) rollback(t *testing.T, failure string, cmd *pb.LayoutCommand) {
	t.Helper()
	before := f.graph(t)
	engine := layout.NewEngine(failingLayoutWrite{f.st, failure}, f.broadcaster, stubAuthChecker{})
	defer engine.Close()
	key := id.Generate()
	_, err := engine.ExecuteCommands(t.Context(), layout.ExecuteInput{Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "rollback", CanArrangeSidebar: true, Commands: []*pb.LayoutCommandEnvelope{env(1, key, cmd)}})
	require.ErrorIs(t, err, errLayoutWrite)
	require.True(t, proto.Equal(before, f.graph(t)))
	receipts, err := f.st.CommandReceipts().ListCommandReceiptsByKeys(t.Context(), f.owner, []string{key})
	require.NoError(t, err)
	require.Empty(t, receipts)
}

func TestMoveCleanupAtomic(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"promote", "arrival", "different split", "transfer"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			f.submit(t, splitLeaf(f.ws1Root, "left", "right"))
			f.seedPinnedTab(t, f.ws1, "left", f.worker1, pb.TabType_TAB_TYPE_AGENT, "agent", "g", "")
			f.seedTab(t, f.ws1, "right", f.worker1, pb.TabType_TAB_TYPE_AGENT, "sibling", "n", "")
			pop := &pb.AddFloatingWindowCommand{WorkspaceId: f.ws1, WindowId: "window", RootNodeId: "floating", Width: 300, Height: 200, Opacity: 1,
				InitialTab: agentID("agent"), SourceTileId: "left", Cleanup: &pb.SourceCleanup{Source: &pb.SourceCleanup_MainParentSplitId{MainParentSplitId: f.ws1Root}}}
			command := &pb.LayoutCommand{Kind: &pb.LayoutCommand_AddFloatingWindow{AddFloatingWindow: pop}}
			for _, change := range []func(*pb.AddFloatingWindowCommand){
				func(c *pb.AddFloatingWindowCommand) { c.WindowId = "bad\x00id" },
				func(c *pb.AddFloatingWindowCommand) { c.InitialTab = nil },
				func(c *pb.AddFloatingWindowCommand) { c.SourceTileId = "" },
				func(c *pb.AddFloatingWindowCommand) { c.SourceTileId = "right" },
				func(c *pb.AddFloatingWindowCommand) { c.InitialTab.TabType = pb.TabType_TAB_TYPE_FILE },
				func(c *pb.AddFloatingWindowCommand) { c.WorkspaceId = f.ws2 },
			} {
				invalid := proto.CloneOf(command)
				change(invalid.GetAddFloatingWindow())
				f.refuse(t, invalid)
			}
			f.rollback(t, "repoint", command)
			f.rollback(t, "delete", command)
			switch scenario {
			case "arrival":
				f.seedTab(t, f.ws1, "left", f.worker1, pb.TabType_TAB_TYPE_FILE, "arrival", "c", "")
			case "different split":
				pop.Cleanup.Source = &pb.SourceCleanup_MainParentSplitId{MainParentSplitId: "changed"}
			}
			result := f.submit(t, command)
			f.refuse(t, command)
			require.Equal(t, "floating", result.Effects.DestinationTileId)
			target, ws := f.ws1Root, f.ws1
			expectedRank := "g"
			if scenario == "arrival" || scenario == "different split" {
				require.Empty(t, result.Effects.RemovedNodeIds)
				target = "right"
			} else {
				require.Equal(t, []string{"left", "right"}, result.Effects.RemovedNodeIds)
				require.Len(t, result.Effects.Promotions, 1)
				assert.Equal(t, "right", result.Effects.Promotions[0].FromTileId)
				assert.Equal(t, f.ws1Root, result.Effects.Promotions[0].ToTileId)
			}
			if scenario == "transfer" {
				target, ws = f.ws2Root, f.ws2
				expectedRank = "n"
			}
			move := &pb.MoveTabCommand{Tab: pop.InitialTab, SourceWorkspaceId: f.ws1, SourceTileId: "floating", TargetWorkspaceId: ws, TargetTileId: target,
				Cleanup: &pb.SourceCleanup{Source: &pb.SourceCleanup_FloatingWindowId{FloatingWindowId: "window"}}}
			dock := &pb.LayoutCommand{Kind: &pb.LayoutCommand_MoveTab{MoveTab: move}}
			missing := proto.CloneOf(dock)
			missing.GetMoveTab().TargetTileId = "gone"
			f.refuse(t, missing)
			f.rollback(t, "delete", dock)
			if scenario == "arrival" {
				f.seedTab(t, f.ws1, "floating", f.worker1, pb.TabType_TAB_TYPE_AGENT, "late", "h", "")
			}
			committed := f.submit(t, dock)
			assert.Equal(t, expectedRank, committed.MovedTabPosition)
			if scenario == "arrival" {
				assert.Empty(t, committed.Effects.RemovedWindowIds)
			} else {
				assert.Equal(t, []string{"window"}, committed.Effects.RemovedWindowIds)
			}
			row, err := f.st.Layout().GetTab(t.Context(), f.owner, "agent")
			require.NoError(t, err)
			assert.Equal(t, target, row.TileID)
			assert.Equal(t, ws, row.WorkspaceID)
			assert.True(t, row.Pinned)
			assert.Equal(t, expectedRank, row.Position)
			if scenario == "transfer" {
				f.refuse(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_SetTabPinned{SetTabPinned: &pb.SetTabPinnedCommand{Tab: agentID("agent"), ExpectedWorkspaceId: &f.ws1}}})
			}
		})
	}
}

func TestMoveTabsAndClose(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"window", "grid", "nested grid", "tile"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			cmd := &pb.MoveTabsAndCloseCommand{WorkspaceId: f.ws1, TargetTileId: f.ws1Root}
			root := f.ws1Root
			switch kind {
			case "window":
				root = "floating"
				f.submit(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_AddFloatingWindow{AddFloatingWindow: &pb.AddFloatingWindowCommand{WorkspaceId: f.ws1, WindowId: "win", RootNodeId: root, Width: 300, Height: 300, Opacity: 1}}})
				cmd.Source = &pb.MoveTabsAndCloseCommand_FloatingWindowId{FloatingWindowId: "win"}
			case "tile":
				f.submit(t, splitLeaf(root, "left", "right"))
				cmd.TargetTileId = "right"
				cmd.Source = &pb.MoveTabsAndCloseCommand_TileId{TileId: "left"}
			case "nested grid":
				root = "grid"
				f.submit(t, splitLeaf(f.ws1Root, root, "surviving"))
				cmd.TargetTileId = "replacement"
				cmd.Source = &pb.MoveTabsAndCloseCommand_GridNodeId{GridNodeId: root}
			case "grid":
				cmd.Source = &pb.MoveTabsAndCloseCommand_GridNodeId{GridNodeId: root}
			}
			if kind != "tile" {
				f.submit(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_MakeGrid{MakeGrid: &pb.MakeGridCommand{TileId: root, Rows: 1, Cols: 3, Cells: []*pb.GridCellSeed{{NodeId: "left", Position: "0,0"}, {NodeId: "right", Position: "0,1"}, {NodeId: "empty", Position: "0,2"}}}}})
			}
			f.seedPinnedTab(t, f.ws1, "left", f.worker1, pb.TabType_TAB_TYPE_AGENT, "one", "j", "")
			f.seedTab(t, f.ws1, "right", f.worker2, pb.TabType_TAB_TYPE_AGENT, "two", "k", "one")
			cmd.Leaves = []*pb.ReviewedLeaf{{TileId: "left", Tabs: []*pb.TabIdent{agentID("one")}}}
			if kind != "tile" {
				cmd.Leaves = append(cmd.Leaves, &pb.ReviewedLeaf{TileId: "right", Tabs: []*pb.TabIdent{agentID("two")}}, &pb.ReviewedLeaf{TileId: "empty"})
			}
			action := &pb.LayoutCommand{Kind: &pb.LayoutCommand_MoveTabsAndClose{MoveTabsAndClose: cmd}}
			for _, change := range []func(*pb.MoveTabsAndCloseCommand){
				func(m *pb.MoveTabsAndCloseCommand) { m.Leaves = m.Leaves[:len(m.Leaves)-1] },
				func(m *pb.MoveTabsAndCloseCommand) { m.Leaves = append(m.Leaves, m.Leaves[0]) },
				func(m *pb.MoveTabsAndCloseCommand) { m.Leaves[0].Tabs[0].TabType = pb.TabType_TAB_TYPE_FILE },
				func(m *pb.MoveTabsAndCloseCommand) { m.Leaves[0].Tabs = append(m.Leaves[0].Tabs, agentID("one")) },
				func(m *pb.MoveTabsAndCloseCommand) { m.TargetTileId = "left" },
				func(m *pb.MoveTabsAndCloseCommand) { m.TargetTileId = "bad\x00id" },
				func(m *pb.MoveTabsAndCloseCommand) { m.WorkspaceId = f.ws2 },
			} {
				bad := proto.CloneOf(action)
				change(bad.GetMoveTabsAndClose())
				f.refuse(t, bad)
			}
			if kind != "tile" {
				bad := proto.CloneOf(action)
				leaves := bad.GetMoveTabsAndClose().Leaves
				leaves[0].Tabs, leaves[1].Tabs = leaves[1].Tabs, leaves[0].Tabs
				f.refuse(t, bad)
			}
			f.rollback(t, "delete", action)
			result := f.submit(t, action)
			target := f.ws1Root
			if kind == "nested grid" {
				target = "replacement"
			}
			assert.Equal(t, target, result.Effects.DestinationTileId)
			for _, row := range f.graph(t).Tabs {
				assert.Equal(t, target, row.TileId)
				if row.Tab.TabId == "one" {
					assert.True(t, row.Pinned)
					assert.Equal(t, "j", row.Position)
				} else {
					assert.Equal(t, "one", row.ParentTabId)
					assert.Equal(t, "k", row.Position)
				}
			}
		})
	}
}
