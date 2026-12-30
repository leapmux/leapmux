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
	"github.com/leapmux/leapmux/internal/hub/syncbus"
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
	failure          string
	failureWorkspace string
}

func (s failingLayoutWrite) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error { s.Store = tx; return fn(s) })
}
func (s failingLayoutWrite) Layout() store.LayoutStore {
	return faultLayout{s.Store.Layout(), s.failure, s.failureWorkspace}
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
	failure          string
	failureWorkspace string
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
	if s.failure == "insert" && p.Ordinal == 1 && (s.failureWorkspace == "" || p.WorkspaceID == s.failureWorkspace) {
		return errLayoutWrite
	}
	return s.LayoutStore.InsertLocationRank(ctx, p)
}
func (s faultLayout) InsertLocationRanks(ctx context.Context, rows []store.LocationRank) error {
	if s.failure == "insert" {
		for _, p := range rows {
			if p.Ordinal == 1 && (s.failureWorkspace == "" || p.WorkspaceID == s.failureWorkspace) {
				return errLayoutWrite
			}
		}
	}
	return s.LayoutStore.InsertLocationRanks(ctx, rows)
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
	engine := layout.NewEngine(failingLayoutWrite{Store: f.st, failure: failure}, f.broadcaster, stubAuthChecker{})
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
			pop := &pb.AddFloatingWindowCommand{
				WorkspaceId: f.ws1, WindowId: "window", RootNodeId: "floating", Width: 300, Height: 200, Opacity: 1,
				PopOut: &pb.PopOutSource{InitialTab: agentID("agent"), SourceTileId: "left", CleanupMainParentSplitId: f.ws1Root},
			}
			command := &pb.LayoutCommand{Kind: &pb.LayoutCommand_AddFloatingWindow{AddFloatingWindow: pop}}
			for _, change := range []func(*pb.AddFloatingWindowCommand){
				func(c *pb.AddFloatingWindowCommand) { c.WindowId = "bad\x00id" },
				func(c *pb.AddFloatingWindowCommand) { c.PopOut.InitialTab = nil },
				func(c *pb.AddFloatingWindowCommand) { c.PopOut.SourceTileId = "" },
				func(c *pb.AddFloatingWindowCommand) { c.PopOut.SourceTileId = "right" },
				func(c *pb.AddFloatingWindowCommand) { c.PopOut.InitialTab.TabType = pb.TabType_TAB_TYPE_FILE },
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
				pop.PopOut.CleanupMainParentSplitId = "changed\x00split"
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
			move := &pb.MoveTabCommand{
				Tab: pop.PopOut.InitialTab, SourceWorkspaceId: f.ws1, SourceTileId: "floating", TargetWorkspaceId: ws, TargetTileId: target,
				CleanupFloatingWindowId: "window",
			}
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

func addTestWindow(workspace, window, root string) *pb.LayoutCommand {
	return &pb.LayoutCommand{Kind: &pb.LayoutCommand_AddFloatingWindow{AddFloatingWindow: &pb.AddFloatingWindowCommand{
		WorkspaceId: workspace, WindowId: window, RootNodeId: root, Width: 300, Height: 200, Opacity: 1,
	}}}
}

func TestSidebarWindowAndEmbeddedParentGuards(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	f.submit(t, addTestWindow(f.ws1, "float", "float-root"))
	for _, change := range []func(*pb.EmptyFloatingWindowSweep){
		func(s *pb.EmptyFloatingWindowSweep) { s.ExpectedRootTileId = "wrong" },
		func(s *pb.EmptyFloatingWindowSweep) { s.ExpectedRootTileId = "" },
		func(s *pb.EmptyFloatingWindowSweep) { s.ExpectedWorkspaceId = "" },
		func(s *pb.EmptyFloatingWindowSweep) { s.ExpectedWorkspaceId = f.ws2 },
	} {
		sweepSpec := &pb.EmptyFloatingWindowSweep{ExpectedRootTileId: "float-root", ExpectedWorkspaceId: f.ws1}
		change(sweepSpec)
		guarded := &pb.CloseFloatingWindowCommand{
			WindowId: "float",
			Mode:     &pb.CloseFloatingWindowCommand_EmptySweep{EmptySweep: sweepSpec},
		}
		f.refuse(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_CloseFloatingWindow{CloseFloatingWindow: guarded}})
	}
	sweep := &pb.LayoutCommand{Kind: &pb.LayoutCommand_CloseFloatingWindow{CloseFloatingWindow: &pb.CloseFloatingWindowCommand{
		WindowId: "float",
		Mode: &pb.CloseFloatingWindowCommand_EmptySweep{EmptySweep: &pb.EmptyFloatingWindowSweep{
			ExpectedRootTileId:  "float-root",
			ExpectedWorkspaceId: f.ws1,
		}},
	}}}
	assert.Equal(t, []string{"float"}, f.submit(t, sweep).Effects.RemovedWindowIds)

	f.submit(t, addTestWindow(f.ws1, "multi", "multi-root"))
	f.submit(t, splitLeaf("multi-root", "a", "b"))
	f.seedTab(t, f.ws1, "a", f.worker1, pb.TabType_TAB_TYPE_AGENT, "root", "g", "")
	f.seedTab(t, f.ws1, "b", f.worker1, pb.TabType_TAB_TYPE_AGENT, "peer", "n", "")
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, pb.TabType_TAB_TYPE_AGENT, "child", "t", "root")
	reparents := []*pb.SetTabParentCommand{{Tab: agentID("child"), ExpectedParent: &pb.ExpectedTabParent{WorkspaceId: f.ws1, ParentTabId: "root"}}}
	closeWindow := &pb.LayoutCommand{Kind: &pb.LayoutCommand_CloseFloatingWindow{CloseFloatingWindow: &pb.CloseFloatingWindowCommand{
		WindowId: "multi",
		Mode: &pb.CloseFloatingWindowCommand_CloseTabs{CloseTabs: &pb.CloseFloatingWindowTabs{
			EnforceExpectedPhysicalTabs: true,
			ExpectedPhysicalTabs:        []*pb.TabIdent{agentID("root"), agentID("peer")},
			TabGuards: []*pb.TabCloseGuard{
				{Tab: agentID("root"), ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1},
				{Tab: agentID("peer"), ExpectedWorkspaceId: f.ws1, ExpectedWorkerId: f.worker1},
			},
			Reparents: reparents,
		}},
	}}}
	f.refuse(t, closeWindow)
	reparents[0].ExpectedParent = nil
	effects := f.submit(t, closeWindow).Effects
	assert.Equal(t, []string{"multi"}, effects.RemovedWindowIds)
	assert.ElementsMatch(t, []string{"a", "b", "multi-root"}, effects.RemovedNodeIds)
	tabs := f.graph(t).GetTabs()
	require.Len(t, tabs, 1)
	assert.Equal(t, "child", tabs[0].Tab.TabId)
	assert.Empty(t, tabs[0].ParentTabId)
	assert.Equal(t, uint64(1), tabs[0].ParentRev)
}

func TestSidebarGuardedLeafProducers(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"split", "grid", "pop out", "replacement", "promotion"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			makeGrid := func(tile string) *pb.LayoutCommand {
				return &pb.LayoutCommand{Kind: &pb.LayoutCommand_MakeGrid{MakeGrid: &pb.MakeGridCommand{
					TileId: tile, Rows: 1, Cols: 2, Cells: []*pb.GridCellSeed{{NodeId: "cell-a", Position: "0,0"}, {NodeId: "cell-b", Position: "0,1"}},
				}}}
			}
			sweep := func(tile string) *pb.LayoutCommand {
				return &pb.LayoutCommand{Kind: &pb.LayoutCommand_CloseTile{CloseTile: &pb.CloseTileCommand{
					TileId: tile, ExpectedWorkspaceId: &f.ws1, EnforceExpectedPhysicalTabs: true,
				}}}
			}
			var producer *pb.LayoutCommand
			var target string
			switch kind {
			case "split":
				target = "split-a"
				producer = splitLeaf(f.ws1Root, target, "split-b")
			case "grid":
				target = "cell-a"
				producer = makeGrid(f.ws1Root)
			case "pop out":
				target = "float"
				f.seedTab(t, f.ws1, f.ws1Root, f.worker1, pb.TabType_TAB_TYPE_AGENT, "launcher", "g", "")
				producer = addTestWindow(f.ws1, "window", target)
				producer.GetAddFloatingWindow().PopOut = &pb.PopOutSource{
					InitialTab:   agentID("launcher"),
					SourceTileId: f.ws1Root,
				}
				f.rollback(t, "repoint", producer)
				_, err := f.st.Layout().GetNode(t.Context(), f.owner, target)
				require.ErrorIs(t, err, store.ErrNotFound)
			case "replacement":
				target = "new-leaf"
				f.submit(t, splitLeaf(f.ws1Root, "nested-grid", "side"))
				f.submit(t, makeGrid("nested-grid"))
				producer = &pb.LayoutCommand{Kind: &pb.LayoutCommand_ReplaceGridWithLeaf{ReplaceGridWithLeaf: &pb.ReplaceGridWithLeafCommand{
					GridNodeId: "nested-grid", ReplacementLeafId: target,
				}}}
			case "promotion":
				target = f.ws1Root
				f.submit(t, splitLeaf(target, "remove", "survive"))
				producer = sweep("remove")
			}
			written := f.submit(t, producer)
			node, err := f.st.Layout().GetNode(t.Context(), f.owner, target)
			require.NoError(t, err)
			require.Equal(t, written.Rev, node.LeafRev)

			f.seedTab(t, f.ws2, f.ws2Root, f.worker1, pb.TabType_TAB_TYPE_AGENT, "subject", "n", "")
			entry := env(1, id.Generate(), &pb.LayoutCommand{
				ExpectedLeaves: []*pb.ExpectedLayoutLeaf{{WorkspaceId: f.ws1, TileId: target, LeafRev: written.Rev}},
				Kind: &pb.LayoutCommand_MoveTab{MoveTab: &pb.MoveTabCommand{
					Tab: agentID("subject"), SourceWorkspaceId: f.ws2, SourceTileId: f.ws2Root, TargetWorkspaceId: f.ws1, TargetTileId: target,
				}},
			})
			result := f.exec(t, "dependent", entry).Results[0]
			require.Equal(t, target, result.GetCommitted().GetEffects().GetDestinationTileId())
			moved, err := f.st.Layout().GetTab(t.Context(), f.owner, "subject")
			require.NoError(t, err)
			assert.Equal(t, target, moved.TileID)
			assert.Equal(t, f.ws1, moved.WorkspaceID)
			f.submit(t, splitLeaf(target, "replaced-left", "replaced-right"))
			replacement := f.submit(t, sweep("replaced-right"))
			leaf, err := f.st.Layout().GetNode(t.Context(), f.owner, target)
			require.NoError(t, err)
			require.Equal(t, replacement.Rev, leaf.LeafRev)
			require.Greater(t, leaf.LeafRev, written.Rev)
			graph := f.graph(t)
			replayed := f.exec(t, "dependent", entry).Results[0]
			assert.True(t, proto.Equal(result, replayed))
			f.refuse(t, entry.Command)
			assert.True(t, proto.Equal(graph, f.graph(t)))
		})
	}
}

type layoutNotificationRecorder struct {
	syncbus.SyncBroadcaster
	notifications []syncbus.Notification
}

func (r *layoutNotificationRecorder) Publish(owner userid.UserID, note syncbus.Notification) {
	r.notifications = append(r.notifications, note)
	r.SyncBroadcaster.Publish(owner, note)
}

func TestSidebarLocationBatchRollsBackAnEarlierFirstArrangement(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	var commands []*pb.LayoutCommandEnvelope
	for i, workspace := range []struct{ id, root string }{{f.ws1, f.ws1Root}, {f.ws2, f.ws2Root}} {
		f.seedTab(t, workspace.id, workspace.root, f.worker1, pb.TabType_TAB_TYPE_AGENT, id.Generate(), "g", "")
		f.seedTab(t, workspace.id, workspace.root, f.worker1, pb.TabType_TAB_TYPE_AGENT, id.Generate(), "n", "")
		first, second := make([]byte, 32), make([]byte, 32)
		second[0] = 1
		inv := f.inventory(t, workspace.id)
		inv.AddedLocations = []*pb.SidebarLocationRank{{WorkerId: f.worker1, LocationId: first}, {WorkerId: f.worker1, LocationId: second}}
		commands = append(commands, env(uint64(i+2), id.Generate(), orderLocations(workspace.id, second, first, [][]byte{first, second}, inv)))
	}
	ctx := t.Context()
	const lane = "location-batch"
	require.NoError(t, f.st.UserSync().UpsertClientAck(ctx, f.owner, lane, 1, f.now))
	before := f.graph(t)
	previousLayout, err := f.st.UserSync().GetLastLayoutRev(ctx, f.owner)
	require.NoError(t, err)
	notifications := &layoutNotificationRecorder{SyncBroadcaster: f.broadcaster}
	faulty := layout.NewEngine(failingLayoutWrite{Store: f.st, failure: "insert", failureWorkspace: f.ws2}, notifications, stubAuthChecker{})
	t.Cleanup(faulty.Close)
	_, err = faulty.ExecuteCommands(ctx, layout.ExecuteInput{Owner: f.owner, PrincipalID: f.owner.String(), ClientID: lane, CanArrangeSidebar: true, Commands: commands})
	require.ErrorIs(t, err, errLayoutWrite)
	assert.True(t, proto.Equal(before, f.graph(t)))
	layoutRev, err := f.st.UserSync().GetLastLayoutRev(ctx, f.owner)
	require.NoError(t, err)
	assert.Equal(t, previousLayout, layoutRev)
	keys := []string{commands[0].IdempotencyKey, commands[1].IdempotencyKey}
	receipts, err := f.st.CommandReceipts().ListCommandReceiptsByKeys(ctx, f.owner, keys)
	require.NoError(t, err)
	assert.Empty(t, receipts)
	acked, err := f.st.UserSync().GetClientAck(ctx, f.owner, lane)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), acked)
	assert.Empty(t, notifications.notifications)

	control := f.exec(t, lane, commands...)
	require.Equal(t, uint64(3), control.AckedClientSeq)
	for i, result := range control.Results {
		require.NotNil(t, result.GetCommitted())
		assert.Equal(t, commands[i].Command.GetMoveLocation().WorkspaceId, result.GetCommitted().GetEffects().GetLocationOrder().GetWorkspaceId())
	}
}

func TestMoveCleanupSourceShapes(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"multi-level promotion", "last main leaf", "multi-leaf window"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			source := f.ws1Root
			pop := addTestWindow(f.ws1, "new-window", "new-float")
			var move *pb.LayoutCommand
			switch scenario {
			case "multi-level promotion":
				f.submit(t, splitLeaf(f.ws1Root, "middle", "unused-top"))
				f.submit(t, splitLeaf("middle", "bottom", "unused-middle"))
				f.submit(t, splitLeaf("bottom", "source", "survivor"))
				for _, tile := range []string{"unused-top", "unused-middle"} {
					f.submit(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_CloseTile{CloseTile: &pb.CloseTileCommand{
						TileId: tile, ExpectedWorkspaceId: &f.ws1, EnforceExpectedPhysicalTabs: true,
					}}})
				}
				f.seedTab(t, f.ws1, "survivor", f.worker1, pb.TabType_TAB_TYPE_AGENT, "peer", "n", "")
				source = "source"
				pop.GetAddFloatingWindow().PopOut = &pb.PopOutSource{CleanupMainParentSplitId: "bottom"}
			case "last main leaf":
				pop.GetAddFloatingWindow().PopOut = &pb.PopOutSource{CleanupMainParentSplitId: f.ws1Root}
			case "multi-leaf window":
				f.submit(t, addTestWindow(f.ws1, "existing-window", "float-root"))
				f.submit(t, splitLeaf("float-root", "floating-left", "floating-right"))
				source = "floating-left"
				move = &pb.LayoutCommand{Kind: &pb.LayoutCommand_MoveTab{MoveTab: &pb.MoveTabCommand{
					Tab: agentID("mover"), SourceWorkspaceId: f.ws1, SourceTileId: source,
					TargetWorkspaceId: f.ws1, TargetTileId: f.ws1Root,
					CleanupFloatingWindowId: "existing-window",
				}}}
			}
			f.seedTab(t, f.ws1, source, f.worker1, pb.TabType_TAB_TYPE_AGENT, "mover", "g", "")
			target := f.ws1Root
			if move == nil {
				target = "new-float"
				if pop.GetAddFloatingWindow().PopOut == nil {
					pop.GetAddFloatingWindow().PopOut = &pb.PopOutSource{}
				}
				pop.GetAddFloatingWindow().PopOut.InitialTab = agentID("mover")
				pop.GetAddFloatingWindow().PopOut.SourceTileId = source
				move = pop
			}
			moved := f.submit(t, move)
			assert.Equal(t, target, moved.Effects.DestinationTileId)
			row, err := f.st.Layout().GetTab(t.Context(), f.owner, "mover")
			require.NoError(t, err)
			assert.Equal(t, target, row.TileID)
			assert.Equal(t, "g", row.Position)
			if scenario == "multi-level promotion" {
				assert.ElementsMatch(t, []string{"source", "survivor", "bottom", "middle"}, moved.Effects.RemovedNodeIds)
				require.Len(t, moved.Effects.Promotions, 1)
				assert.Equal(t, "survivor", moved.Effects.Promotions[0].FromTileId)
				assert.Equal(t, f.ws1Root, moved.Effects.Promotions[0].ToTileId)
				peer, err := f.st.Layout().GetTab(t.Context(), f.owner, "peer")
				require.NoError(t, err)
				assert.Equal(t, f.ws1Root, peer.TileID)
				return
			}
			assert.Empty(t, moved.Effects.RemovedNodeIds)
			assert.Empty(t, moved.Effects.RemovedWindowIds)
			_, err = f.st.Layout().GetNode(t.Context(), f.owner, source)
			require.NoError(t, err)
			if scenario == "multi-leaf window" {
				_, err = f.st.Layout().GetFloatingWindow(t.Context(), f.owner, "existing-window")
				require.NoError(t, err)
			}
		})
	}
}

func TestMoveTabsAndClose_RefusalIsIsolatedWithinTheBatch(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	f.submit(t, addTestWindow(f.ws1, "stale-window", "stale-root"))
	f.submit(t, addTestWindow(f.ws1, "empty-window", "empty-root"))
	f.submit(t, addTestWindow(f.ws1, "live-window", "live-root"))
	publish := func(tab, tile string) *pb.TabIdent {
		t.Helper()
		request := agentPublication(f.ws1, tab)
		request.Creation.Placement.Destination = &pb.TabPlacement_TileId{TileId: tile}
		placed, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, request, nil)
		require.NoError(t, err)
		require.NotNil(t, placed.GetPublished(), placed.GetRejected())
		return placed.GetPublished().GetTab()
	}
	mover, traveler := publish("mover", "live-root"), publish("traveler", f.ws1Root)
	review := func(window, root string, tabs ...*pb.TabIdent) *pb.LayoutCommand {
		return &pb.LayoutCommand{Kind: &pb.LayoutCommand_MoveTabsAndClose{MoveTabsAndClose: &pb.MoveTabsAndCloseCommand{
			WorkspaceId: f.ws1, Source: &pb.MoveTabsAndCloseCommand_FloatingWindowId{FloatingWindowId: window},
			TargetTileId: f.ws1Root, Leaves: []*pb.ReviewedLeaf{{TileId: root, Tabs: tabs}},
		}}}
	}
	stale := review("stale-window", "stale-root")
	f.submit(t, &pb.LayoutCommand{Kind: &pb.LayoutCommand_UpdateFloatingWindow{UpdateFloatingWindow: &pb.UpdateFloatingWindowCommand{
		WindowId: "stale-window", WorkspaceId: &f.ws2,
	}}})
	emptyReview := review("empty-window", "empty-root")
	emptyReview.GetMoveTabsAndClose().Leaves = nil
	f.refuse(t, emptyReview)
	assert.Equal(t, []string{"empty-window"}, f.submit(t, review("empty-window", "empty-root")).Effects.RemovedWindowIds)
	notifications := &layoutNotificationRecorder{SyncBroadcaster: f.broadcaster}
	nudges := &nudgeRecorder{}
	engine := layout.NewEngine(f.st, notifications, stubAuthChecker{}, layout.WithReconcileNudger(nudges))
	t.Cleanup(engine.Close)
	before := f.layoutState(t)
	batch := []*pb.LayoutCommandEnvelope{
		env(1, id.Generate(), review("live-window", "live-root", mover)),
		env(2, id.Generate(), stale),
		env(3, id.Generate(), orderPeers(f.ws1, traveler.TabId, mover.TabId, false)),
	}
	input := layout.ExecuteInput{Owner: f.owner, PrincipalID: f.owner.String(), ClientID: "mixed-batch", CanArrangeSidebar: true, Commands: batch}
	result, err := engine.ExecuteCommands(t.Context(), input)
	require.NoError(t, err)
	require.Len(t, result.Results, 3)
	assert.Equal(t, []string{"live-window"}, result.Results[0].GetCommitted().GetEffects().GetRemovedWindowIds())
	assert.Equal(t, f.ws1Root, result.Results[0].GetCommitted().GetEffects().GetDestinationTileId())
	assert.Equal(t, pb.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_ORDER_CHANGED, result.Results[1].GetRejected().GetReason())
	require.Len(t, result.Results[2].GetCommitted().GetEffects().GetRankChanges(), 1)
	assert.Equal(t, traveler.TabId, result.Results[2].GetCommitted().Effects.RankChanges[0].Tab.TabId)
	assert.Equal(t, before.rev+1, result.Rev)
	assert.Equal(t, []syncbus.Notification{{Rev: result.Rev, Domains: syncbus.DomainLayout}}, notifications.notifications)
	assert.Empty(t, nudges.workers)
	after := f.layoutState(t)
	assert.Equal(t, before.events, after.events)
	require.Len(t, after.tabs, 2)
	assert.Equal(t, traveler.TabId, after.tabs[0].TabID)
	assert.Equal(t, mover.TabId, after.tabs[1].TabID)
	for _, tab := range after.tabs {
		assert.Equal(t, f.ws1Root, tab.TileID)
	}
	window, err := f.st.Layout().GetFloatingWindow(t.Context(), f.owner, "stale-window")
	require.NoError(t, err)
	assert.Equal(t, f.ws2, window.WorkspaceID)
	retired, err := f.engine.CheckTabRetirement(t.Context(), f.owner, f.worker1, []*pb.TabIdent{mover, traveler})
	require.NoError(t, err)
	assert.Empty(t, retired)

	replayed, err := engine.ExecuteCommands(t.Context(), input)
	require.NoError(t, err)
	assert.True(t, proto.Equal(result, replayed))
	assert.Len(t, notifications.notifications, 1)
	assert.Equal(t, after, f.layoutState(t))
}
