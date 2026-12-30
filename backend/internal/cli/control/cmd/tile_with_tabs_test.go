package cmd

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

func TestParseWithTabsPolicy(t *testing.T) {
	cases := []struct {
		in   string
		want withTabsPolicy
		ok   bool
	}{
		{"", withTabsUnspecified, true},
		{"close", withTabsClose, true},
		{"move", withTabsMove, true},
	}
	for _, c := range cases {
		got, err := parseWithTabsPolicy(c.in)
		assert.NoError(t, err, "parseWithTabsPolicy(%q)", c.in)
		assert.Equal(t, c.want, got, "parseWithTabsPolicy(%q)", c.in)
	}

	code, msg := captureEmit(t, func() error {
		_, err := parseWithTabsPolicy("delete")
		return err
	})
	assert.Equal(t, "usage", code)
	assert.Contains(t, msg, "close")
	assert.Contains(t, msg, "move")
}

func TestKindLabel(t *testing.T) {
	assert.Equal(t, "leaf", kindLabel(leapmuxv1.NodeKind_NODE_KIND_LEAF))
	assert.Equal(t, "split", kindLabel(leapmuxv1.NodeKind_NODE_KIND_SPLIT))
	assert.Equal(t, "grid", kindLabel(leapmuxv1.NodeKind_NODE_KIND_GRID))
	assert.Equal(t, "unknown", kindLabel(leapmuxv1.NodeKind_NODE_KIND_UNSPECIFIED))
	assert.Equal(t, "unknown", kindLabel(leapmuxv1.NodeKind(99)))
}

func TestFindHeirTileID_TwoLeafSplit(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		leafNode("A", "T", "a").
		leafNode("B", "T", "b").
		indexed()

	assert.Equal(t, "B", findHeirTileID(state, "A", "T"), "left leaf's heir is the right leaf")
	assert.Equal(t, "A", findHeirTileID(state, "B", "T"), "right leaf's heir prefers the left neighbour")
}

func TestFindHeirTileID_NestedSplit(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "R").
		splitNode("R", "", "").
		splitNode("S", "R", "a").
		leafNode("SA", "S", "a").
		leafNode("SB", "S", "b").
		leafNode("C", "R", "b").
		indexed()

	assert.Equal(t, "SB", findHeirTileID(state, "SA", "R"))
	assert.Equal(t, "SA", findHeirTileID(state, "C", "R"), "C's heir descends into S's first leaf")
}

func TestFindHeirTileID_SingleLeaf(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		leafNode("root", "", "").
		indexed()

	assert.Equal(t, "", findHeirTileID(state, "root", "root"))
}

// The positions alone, and the tab IDs alone, give another order here.
func TestTabsOnTileAndInSubtreeUseTheTabBarOrder(t *testing.T) {
	t.Parallel()
	const terminal, agent = leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_AGENT
	b := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		leafNode("A", "T", "a").
		leafNode("B", "T", "b").
		tabAt("a-second", "A", "b", terminal).
		tabAt("a-first", "A", "a", terminal).
		tabAt("a-pinned-second", "A", "nn", agent).
		tabAt("a-pinned-first", "A", "n", agent).
		tabAt("b-tie-2", "B", "n", agent).
		tabAt("b-tie-1", "B", "n", agent)
	b.tabRecord("a-pinned-first").Pinned = true
	b.tabRecord("a-pinned-second").Pinned = true
	state := b.indexed()

	onA := []layoutTabRef{{agent, "a-pinned-first"}, {agent, "a-pinned-second"}, {terminal, "a-first"}, {terminal, "a-second"}}
	onB := []layoutTabRef{{agent, "b-tie-1"}, {agent, "b-tie-2"}}
	assert.Equal(t, onA, tabsOnTile(state, "A"))
	assert.Equal(t, onB, tabsOnTile(state, "B"))
	assert.Equal(t, append(onA, onB...), tabsInSubtree(state, "T"))
	assert.Empty(t, tabsOnTile(state, "T"))
	assert.Empty(t, tabsInSubtree(state, "missing"))
}

func TestRunTileCloseRecursiveProtectsTheCallingTabInADescendant(t *testing.T) {
	for _, override := range []bool{false, true} {
		name := "refuses the close"
		if override {
			name = "allows the explicit override"
		}
		t.Run(name, func(t *testing.T) {
			hub := &recordingHub{
				onExecuteCommands: func(context.Context) ([]byte, error) {
					return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{{}}})
				},
				layout: newStateBuilder().
					workspace("ws-1", "root").
					splitNode("root", "", "m").
					splitNode("inner", "root", "a").
					leafNode("own-leaf", "inner", "a").
					leafNode("other-leaf", "inner", "b").
					leafNode("survivor", "root", "b").
					tabOnWorker("agent-1", "own-leaf", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
					st,
			}
			startSpawnIPC(t, hub, &deleteGuardDispatcher{})
			t.Setenv("LEAPMUX_CONTROL_TAB_ID", "agent-1")
			args := []string{"tile", "close", "inner", "--recursive", "--with-tabs", "close"}
			if override {
				out := runControl(t, append(args, "--allow-self")...)
				assert.Equal(t, float64(1), out.Data(t)["tabs_closed"])
				assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
				return
			}
			out := runControl(t, args...)
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
			failure := out.requireFailure(t, cli.CodeSelfTargetRefused)
			assert.Contains(t, failure.Message, "inner")
			assert.Contains(t, failure.Hints, "pass --allow-self to do it anyway")
		})
	}
}

func TestRunTileClose_MoveInTwoLeafSplitLandsOnCollapsedAncestor(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		leafNode("leaf-a", "root", "a").
		leafNode("leaf-b", "root", "b").
		tabAtPos("tab-a1", "leaf-a", "n", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("tab-b1", "leaf-b", "n", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, nil)

	data := runControl(t, "tile", "close", "leaf-a", "--with-tabs", "move").Data(t)
	assert.Equal(t, float64(1), data["tabs_moved"])
	assert.Equal(t, "root", data["heir_tile_id"], "heir_tile_id must report the surviving collapsed ancestor")

	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	assert.Nil(t, next.Nodes["leaf-a"])
	assert.Nil(t, next.Nodes["leaf-b"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["root"].GetKind())
	assert.Equal(t, "root", next.Tabs["tab-a1"].GetTileId())
	assert.Equal(t, "root", next.Tabs["tab-b1"].GetTileId())
	assert.Equal(t, "n", next.Tabs["tab-a1"].GetPosition())
	assert.Equal(t, "n", next.Tabs["tab-b1"].GetPosition())
}

func TestRunTileClose_MoveInsideSplitFloatingWindow(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "ws-root").
		leafNode("ws-root", "", "").
		splitNode("fw-root", "", "").
		leafNode("fw-leaf-a", "fw-root", "a").
		leafNode("fw-leaf-b", "fw-root", "b").
		tabAtPos("tab-fa", "fw-leaf-a", "n", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		floatingWindow("fw-1", "ws-1", "fw-root", 100, 100, 640, 420, 1.0).
		st
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, nil)

	data := runControl(t, "tile", "close", "fw-leaf-a", "--with-tabs", "move").Data(t)
	assert.Equal(t, float64(1), data["tabs_moved"])
	assert.Equal(t, "fw-root", data["heir_tile_id"])

	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	assert.Equal(t, "fw-root", next.Tabs["tab-fa"].GetTileId())
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["fw-root"].GetKind())
}

func TestRunTileClose_WithTabsCloseClosesTabOnce(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		leafNode("leaf-a", "root", "a").
		leafNode("leaf-b", "root", "b").
		tabOnWorker("tab-a1", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, &closeDispatcher{})

	data := runControl(t, "tile", "close", "leaf-a", "--with-tabs", "close", "--allow-busy").Data(t)
	assert.Equal(t, float64(1), data["tabs_closed"])
	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	assert.Nil(t, next.Tabs["tab-a1"])
	assert.Nil(t, next.Nodes["leaf-a"])
}

func TestRunTileSplit_RejectsNonLeafTile(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		leafNode("leaf-a", "root", "a").
		gridNode("grid-b", "root", "b").
		leafNode("cell-00", "grid-b", "0,0").
		st
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, nil)

	for _, target := range []string{"root", "grid-b"} {
		f := runControl(t, "tile", "split", target).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "only leaf tiles can be split")
	}
	assert.Empty(t, hub.submitted, "rejected splits must submit no layout commands")
}

func TestRunTileClose_RecursiveOnRootKeepsRootAndFlipsToLeaf(t *testing.T) {
	for _, mode := range []string{"close", "move"} {
		t.Run("with-tabs="+mode, func(t *testing.T) {
			state := newStateBuilder().
				workspace("ws-1", "root-split").
				splitNode("root-split", "", "").
				leafNode("leaf-a", "root-split", "a").
				leafNode("leaf-b", "root-split", "b").
				tabOnWorker("tab-a1", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
				st
			hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
			startCustomSpawnIPC(t, hub, &closeDispatcher{})

			args := []string{"tile", "close", "root-split", "--recursive", "--with-tabs", mode}
			if mode == "close" {
				args = append(args, "--allow-busy")
			}
			out := runControl(t, args...).Data(t)
			require.Len(t, hub.submitted, 1)

			next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
			assert.Nil(t, next.Nodes["leaf-a"])
			assert.Nil(t, next.Nodes["leaf-b"])
			require.NotNil(t, next.Nodes["root-split"])
			assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["root-split"].GetKind())
			if mode == "move" {
				assert.Equal(t, "root-split", out["heir_tile_id"])
				assert.Equal(t, "root-split", next.Tabs["tab-a1"].GetTileId())
			} else {
				assert.Nil(t, next.Tabs["tab-a1"])
			}
		})
	}
}

func TestMigrateTabs_PreservesWorkspacePositions(t *testing.T) {
	t.Parallel()

	t.Run("non-collapsing leaf close", func(t *testing.T) {
		t.Parallel()
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			leafNode("leaf-b", "root", "b").
			leafNode("leaf-c", "root", "c").
			tabAtPos("tab-a1", "leaf-a", "d", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-b1", "leaf-b", "n", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-b2", "leaf-b", "nn", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		heir := "leaf-b"
		next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
			cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "leaf-a", MigrateTabsToTileId: &heir}),
		})
		require.NotNil(t, next.Tabs["tab-a1"])
		assert.Equal(t, "leaf-b", next.Tabs["tab-a1"].GetTileId())
		assert.Equal(t, "d", next.Tabs["tab-a1"].GetPosition())
		assert.Equal(t, "n", next.Tabs["tab-b1"].GetPosition())
		assert.Equal(t, "nn", next.Tabs["tab-b2"].GetPosition())
	})

	t.Run("recursive subtree close", func(t *testing.T) {
		t.Parallel()
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			splitNode("inner", "root", "a").
			leafNode("inner-a", "inner", "a").
			leafNode("inner-b", "inner", "b").
			leafNode("heir", "root", "b").
			tabAtPos("tab-h1", "heir", "p", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-ia", "inner-a", "d", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-ib", "inner-b", "t", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		heir := "heir"
		next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
			cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "inner", Recursive: true, MigrateTabsToTileId: &heir}),
		})
		require.NotNil(t, next.Tabs["tab-ia"])
		require.NotNil(t, next.Tabs["tab-ib"])
		assert.Equal(t, "root", next.Tabs["tab-ia"].GetTileId())
		assert.Equal(t, "root", next.Tabs["tab-ib"].GetTileId())
		assert.Equal(t, "d", next.Tabs["tab-ia"].GetPosition())
		assert.Equal(t, "p", next.Tabs["tab-h1"].GetPosition())
		assert.Equal(t, "t", next.Tabs["tab-ib"].GetPosition())
	})
}

func TestTileCommands_ValidateFlagsBeforeOpeningSession(t *testing.T) {
	isolateCLIEnv(t)
	cases := [][]string{
		{"tile", "split", "ab12cd34", "--direction", "diagonal"},
		{"tile", "close", "ab12cd34", "--with-tabs", "bogus"},
		{"tile", "make-grid", "ab12cd34", "--rows", "0", "--cols", "2"},
		{"tile", "remove-grid", "ab12cd34", "--with-tabs", "bogus"},
		{"tile", "set-ratios", "ab12cd34", "--ratios", "abc"},
		{"tile", "set-grid-ratios", "ab12cd34"},
		{"tile", "set-grid-ratios", "ab12cd34", "--row-ratios", "-1,2"},
		{"tile", "resize", "ab12cd34", "--ratio", "1.5"},
	}
	for _, args := range cases {
		t.Run(args[1], func(t *testing.T) {
			runControl(t, args...).requireFailure(t, cli.CodeUsage)
		})
	}
}

func TestRunTileSwap_SiblingAndCrossParent(t *testing.T) {
	t.Run("sibling swap keeps IDs and swaps positions", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			leafNode("leaf-b", "root", "b").
			tabAtPos("tab-a", "leaf-a", "m", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabAtPos("tab-b", "leaf-b", "n", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, nil)

		data := runControl(t, "tile", "swap", "leaf-a", "leaf-b").Data(t)
		assert.Equal(t, "leaf-a", data["tile_a"])
		assert.Equal(t, "leaf-b", data["tile_b"])
		assert.Equal(t, "ws-1", data["workspace_id"])
		assert.Equal(t, false, data["reissued_ids"])

		require.Len(t, hub.submitted, 1)
		next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
		assert.Equal(t, "b", next.Nodes["leaf-a"].GetPosition())
		assert.Equal(t, "a", next.Nodes["leaf-b"].GetPosition())
		assert.Equal(t, "leaf-a", next.Tabs["tab-a"].GetTileId())
		assert.Equal(t, "leaf-b", next.Tabs["tab-b"].GetTileId())
	})

	t.Run("cross-parent leaf-to-leaf swaps parent and position in place", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			splitNode("left-split", "root", "a").
			leafNode("left-top", "left-split", "a").
			leafNode("left-bot", "left-split", "b").
			splitNode("right-split", "root", "b").
			leafNode("right-top", "right-split", "a").
			leafNode("right-bot", "right-split", "b").
			tabAtPos("tab-lt-1", "left-top", "h", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabAtPos("tab-lt-2", "left-top", "s", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-rb-1", "right-bot", "k", leapmuxv1.TabType_TAB_TYPE_FILE).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, nil)

		data := runControl(t, "tile", "swap", "left-top", "right-bot").Data(t)
		assert.Equal(t, "left-top", data["tile_a"])
		assert.Equal(t, "right-bot", data["tile_b"])
		assert.Equal(t, false, data["reissued_ids"])

		require.Len(t, hub.submitted, 1)
		next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
		assert.Equal(t, "right-split", next.Nodes["left-top"].GetParentId())
		assert.Equal(t, "b", next.Nodes["left-top"].GetPosition())
		assert.Equal(t, "left-split", next.Nodes["right-bot"].GetParentId())
		assert.Equal(t, "a", next.Nodes["right-bot"].GetPosition())
		assert.Equal(t, "left-top", next.Tabs["tab-lt-1"].GetTileId())
		assert.Equal(t, "h", next.Tabs["tab-lt-1"].GetPosition())
		assert.Equal(t, "left-top", next.Tabs["tab-lt-2"].GetTileId())
		assert.Equal(t, "s", next.Tabs["tab-lt-2"].GetPosition())
		assert.Equal(t, "right-bot", next.Tabs["tab-rb-1"].GetTileId())
		assert.Equal(t, "k", next.Tabs["tab-rb-1"].GetPosition())
	})

	t.Run("cross-parent leaf-to-grid-cell preserves grid coordinate and split position", func(t *testing.T) {
		b := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("side-leaf", "root", "a").
			gridNode("grid-1", "root", "b").
			leafNode("cell-00", "grid-1", "0,0").
			leafNode("cell-01", "grid-1", "0,1").
			tabAtPos("tab-side", "side-leaf", "p", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabAtPos("tab-cell", "cell-01", "q", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
		grid := b.nodeRecord("grid-1")
		grid.GridRows = 1
		grid.GridCols = 2
		grid.RowRatios = []float64{1}
		grid.ColRatios = []float64{0.4, 0.6}

		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: b.st}}
		startCustomSpawnIPC(t, hub, nil)

		data := runControl(t, "tile", "swap", "side-leaf", "cell-01").Data(t)
		assert.Equal(t, "side-leaf", data["tile_a"])
		assert.Equal(t, "cell-01", data["tile_b"])

		require.Len(t, hub.submitted, 1)
		next := validateCommandsAgainstSnapshot(t, b.st, hub.submitted[0])
		assert.Equal(t, "grid-1", next.Nodes["side-leaf"].GetParentId())
		assert.Equal(t, "0,1", next.Nodes["side-leaf"].GetPosition())
		assert.Equal(t, "root", next.Nodes["cell-01"].GetParentId())
		assert.Equal(t, "a", next.Nodes["cell-01"].GetPosition())
		assert.Equal(t, "side-leaf", next.Tabs["tab-side"].GetTileId())
		assert.Equal(t, "cell-01", next.Tabs["tab-cell"].GetTileId())
	})

	t.Run("cross-parent split-subtree-to-leaf preserves split ratios, children, and tabs", func(t *testing.T) {
		b := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			splitNode("left-branch", "root", "a").
			splitNode("nested-split", "left-branch", "a").
			leafNode("nested-c1", "nested-split", "a").
			leafNode("nested-c2", "nested-split", "b").
			leafNode("left-other", "left-branch", "b").
			leafNode("right-leaf", "root", "b").
			tabAtPos("tab-c1", "nested-c1", "d", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabAtPos("tab-c2", "nested-c2", "e", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
			tabAtPos("tab-r", "right-leaf", "f", leapmuxv1.TabType_TAB_TYPE_FILE)
		ns := b.nodeRecord("nested-split")
		ns.Direction = leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL
		ns.Ratios = []float64{0.3, 0.7}

		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: b.st}}
		startCustomSpawnIPC(t, hub, nil)

		data := runControl(t, "tile", "swap", "nested-split", "right-leaf").Data(t)
		assert.Equal(t, "nested-split", data["tile_a"])
		assert.Equal(t, "right-leaf", data["tile_b"])

		require.Len(t, hub.submitted, 1)
		next := validateCommandsAgainstSnapshot(t, b.st, hub.submitted[0])

		swappedSplit := next.Nodes["nested-split"]
		require.NotNil(t, swappedSplit)
		assert.Equal(t, "root", swappedSplit.GetParentId())
		assert.Equal(t, "b", swappedSplit.GetPosition())
		assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, swappedSplit.GetKind())
		assert.Equal(t, leapmuxv1.SplitDirection_SPLIT_DIRECTION_HORIZONTAL, swappedSplit.GetDirection())
		assert.Equal(t, []float64{0.3, 0.7}, swappedSplit.GetRatios())

		assert.Equal(t, "left-branch", next.Nodes["right-leaf"].GetParentId())
		assert.Equal(t, "a", next.Nodes["right-leaf"].GetPosition())
		assert.Equal(t, "right-leaf", next.Tabs["tab-r"].GetTileId())
		assert.Equal(t, "nested-c1", next.Tabs["tab-c1"].GetTileId())
		assert.Equal(t, "nested-c2", next.Tabs["tab-c2"].GetTileId())
	})
}

func TestTileCloseAndRemoveGrid_DirtyWorktreeGuard(t *testing.T) {
	t.Run("tile close refuses dirty worktree unless --allow-busy", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			leafNode("leaf-b", "root", "b").
			tabOnWorker("ag-dirty", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
		disp := &deleteGuardDispatcher{dirtyWorktree: true, sharedPath: "/repo/wt-tile"}
		startCustomSpawnIPC(t, hub, disp)

		f := runControl(t, "tile", "close", "leaf-a", "--with-tabs", "close").requireFailure(t, cli.CodeTabBusyRefused)
		assert.Contains(t, f.Message, "feature/wip")
		assert.Contains(t, f.Message, "/repo/wt-tile")
		assert.Empty(t, hub.submitted, "dirty worktree must refuse before submitting layout commands")

		data := runControl(t, "tile", "close", "leaf-a", "--with-tabs", "close", "--allow-busy").Data(t)
		assert.Equal(t, float64(1), data["tabs_closed"])
		assert.Equal(t, true, data["busy_override"])
		require.Len(t, data["checkouts"], 1)
		assert.Equal(t, "/repo/wt-tile", data["checkouts"].([]any)[0].(map[string]any)["checkout_path"])
		assert.Len(t, hub.submitted, 1)
	})

	t.Run("tile remove-grid refuses dirty worktree and fails closed on error_hint", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			gridNode("grid-b", "root", "b").
			leafNode("cell-00", "grid-b", "0,0").
			tabOnWorker("ag-grid-dirty", "cell-00", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
		startCustomSpawnIPC(t, hub, &deleteGuardDispatcher{dirtyWorktree: true, sharedPath: "/repo/wt-grid"})

		f := runControl(t, "tile", "remove-grid", "grid-b", "--with-tabs", "close").requireFailure(t, cli.CodeTabBusyRefused)
		assert.Contains(t, f.Message, "/repo/wt-grid")
		assert.Empty(t, hub.submitted)

		startCustomSpawnIPC(t, hub, &deleteGuardDispatcher{inspectErrorHint: "corrupt git index"})
		f2 := runControl(t, "tile", "remove-grid", "grid-b", "--with-tabs", "close").requireFailure(t, cli.CodeUnavailable)
		assert.Contains(t, f2.Message, "corrupt git index")
		assert.Empty(t, hub.submitted)
	})
}

func TestDirtyCloseReasonsFromReview_FormatsCheckoutAndTabFailures(t *testing.T) {
	t.Parallel()
	items := []*leapmuxv1.TabCloseInspection{
		nil,
		{
			Tab:          &leapmuxv1.TabIdent{TabId: "clean-1"},
			WorkingDir:   "/repo/used",
			ShouldPrompt: false,
			GitState:     &leapmuxv1.BranchGitState{HasUncommittedChanges: true},
		},
		{
			Tab:          &leapmuxv1.TabIdent{TabId: "empty-state"},
			WorkingDir:   "/repo/clean",
			ShouldPrompt: true,
			GitState:     &leapmuxv1.BranchGitState{},
		},
		{
			Tab:          &leapmuxv1.TabIdent{TabId: "dirty-dup-1"},
			ShouldPrompt: true,
			BranchName:   "feat/a",
			WorktreePath: "/repo/wt-a",
			GitState:     &leapmuxv1.BranchGitState{HasUncommittedChanges: true, Comparison: fixtureCommitComparison(fetchedOriginComparison, proto.Int32(2)), RemoteBranchMissing: true},
		},
		{
			Tab:          &leapmuxv1.TabIdent{TabId: "dirty-dup-2"},
			ShouldPrompt: true,
			BranchName:   "feat/a",
			WorktreePath: "/repo/wt-a",
			GitState:     &leapmuxv1.BranchGitState{HasUncommittedChanges: true},
		},
		{
			Tab:          &leapmuxv1.TabIdent{TabId: "unpushed-branch"},
			ShouldPrompt: true,
			WorkingDir:   "/repo/main",
			GitState:     &leapmuxv1.BranchGitState{RemoteBranchMissing: true},
		},
		{
			Tab:       &leapmuxv1.TabIdent{TabId: "broken-git"},
			ErrorHint: "  git status timed out  ",
		},
	}

	dirty, probeErr := dirtyCloseReasonsFromReview(closeCheckoutFixture(items))
	require.Len(t, dirty, 2)
	assert.Equal(t, "dirty-dup-1", dirty[0].tabID)
	assert.Equal(t, "branch feat/a at /repo/wt-a has uncommitted changes and missing upstream ref and 2 commits absent from fetched origin refs", dirty[0].detail)
	assert.Equal(t, "unpushed-branch", dirty[1].tabID)
	assert.Equal(t, "git checkout at /repo/main has missing upstream ref and commit comparison unavailable", dirty[1].detail)

	require.Error(t, probeErr)
	assert.Equal(t, cli.CodeUnavailable, cli.FromError(probeErr).Code)
	assert.Contains(t, probeErr.Error(), "broken-git")
	assert.Contains(t, probeErr.Error(), "git status timed out")
}

func TestStructuralClose_ReviewsExternalChildAndPinsPhysicalMembership(t *testing.T) {
	for _, test := range []struct {
		name           string
		args           []string
		grid, floating bool
	}{
		{name: "tile", args: []string{"tile", "close", "within", "--with-tabs", "close"}},
		{name: "main grid", args: []string{"tile", "remove-grid", "grid", "--with-tabs", "close"}, grid: true},
		{name: "floating grid", args: []string{"tile", "remove-grid", "grid", "--with-tabs", "close"}, grid: true, floating: true},
		{name: "floating window", args: []string{"window", "close", "win-1234"}, floating: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent, child := fullTestID("physical-parent"), fullTestID("external-child")
			stateBuild := newStateBuilder().workspace("ws-1", "root").splitNode("root", "", "m").
				leafNode("outside", "root", "a")
			container := "root"
			if test.floating {
				stateBuild.leafNode("main-right", "root", "b")
				container = ""
			}
			if test.grid {
				stateBuild.gridNode("grid", container, "b").leafNode("within", "grid", "0,0")
			} else {
				stateBuild.leafNode("within", container, "b")
			}
			stateBuild.tabOnWorker(parent, "within", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).
				tabOnWorker(child, "outside", "worker-B", leapmuxv1.TabType_TAB_TYPE_AGENT)
			stateBuild.tabRecord(child).ParentTabId = parent
			if test.floating {
				windowRoot := "within"
				if test.grid {
					windowRoot = "grid"
				}
				stateBuild.floatingWindow("win-1234", "ws-1", windowRoot, 100, 100, 640, 420, 1.0)
			}
			state := stateBuild.st
			worker := &childCloseWorker{
				agents: []*leapmuxv1.AgentInfo{{Id: child, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING}},
			}
			hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A", "worker-B")}
			var submitMu sync.Mutex
			var submitted []*leapmuxv1.LayoutCommand
			hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				submitMu.Lock()
				defer submitMu.Unlock()
				assert.Empty(t, worker.closed(), "all teardown must follow the exact acknowledgement")
				cmd := proto.Clone(env.GetCommand()).(*leapmuxv1.LayoutCommand)
				submitted = append(submitted, cmd)

				var physical []*leapmuxv1.TabIdent
				switch {
				case cmd.GetCloseTile() != nil:
					physical = cmd.GetCloseTile().GetExpectedPhysicalTabs()
				case cmd.GetReplaceGridWithLeaf() != nil:
					physical = cmd.GetReplaceGridWithLeaf().GetExpectedPhysicalTabs()
				case cmd.GetCloseFloatingWindow() != nil:
					physical = cmd.GetCloseFloatingWindow().GetCloseTabs().GetExpectedPhysicalTabs()
				}
				require.Len(t, physical, 1)
				assert.Equal(t, parent, physical[0].GetTabId())

				if len(submitted) == 1 {
					return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{
						Rejected: &leapmuxv1.LayoutCommandRejected{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID},
					}}, nil
				}
				if len(submitted) == 2 {
					return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{
						Rejected: &leapmuxv1.LayoutCommandRejected{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_FORBIDDEN_WORKSPACE},
					}}, nil
				}
				return &leapmuxv1.LayoutCommandResult{}, nil
			}
			harness := startHubChannelHarness(t, hub, worker)
			args := append(slices.Clone(test.args), testHubArgs(harness.url)...)
			runControl(t, slices.Clone(args)...).requireFailure(t, cli.CodeTabBusyRefused)
			assert.Empty(t, worker.closed())
			assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)

			withOverride := append(slices.Clone(args), "--allow-busy")
			refused := runControl(t, slices.Clone(withOverride)...)
			refused.requireFailure(t, cli.CodeConflict)
			assert.Contains(t, refused.Stderr, "--allow-busy overrides the close review")
			assert.Empty(t, worker.closed())

			runControl(t, slices.Clone(withOverride)...).requireFailure(t, cli.CodeConflict)
			assert.Empty(t, worker.closed(), "an authorization refusal must not dispatch cleanup")

			data := runControl(t, withOverride...).Data(t)
			assert.Equal(t, true, data["busy_override"])
			require.Len(t, data["worker_cleanup"], 2)
			reviews := worker.reviewedTabs()
			require.Len(t, reviews, 8, "each attempt reviews one close set per Worker")
			var reviewed []string
			for _, set := range reviews {
				require.Len(t, set, 1)
				reviewed = append(reviewed, set[0].GetTabId())
			}
			assert.ElementsMatch(t, []string{parent, child, parent, child, parent, child, parent, child}, reviewed)
			for _, closeReq := range worker.recordedCloseReqs() {
				assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED, closeReq.GetWorktreeAction(), "nobody asked the user")
			}
			assert.ElementsMatch(t, []string{parent, child}, worker.closed())

			submitMu.Lock()
			defer submitMu.Unlock()
			require.Len(t, submitted, 3, "one command per submitted close")
			next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{submitted[2]})
			assert.Nil(t, next.Tabs[parent])
			assert.Nil(t, next.Tabs[child])
		})
	}
}

func TestStructuralClose_RejectsLateArrivalsAndSeparatesNativeTeardown(t *testing.T) {
	for _, kind := range []struct {
		name   string
		native bool
	}{
		{"ordinary", false},
		{"native", true},
	} {
		t.Run(kind.name, func(t *testing.T) {
			root, arrived := fullTestID("outside-root"), fullTestID("arrived-tab")
			b := newStateBuilder().workspace("ws-1", "root").splitNode("root", "", "m").
				leafNode("outside", "root", "a").leafNode("within", "root", "b").
				tabOnWorker(root, "outside", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
			state := b.st
			worker := &childCloseWorker{}
			hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A")}
			arrival := &leapmuxv1.LayoutTabRecord{
				Tab:         &leapmuxv1.TabIdent{TabId: arrived, TabType: leapmuxv1.TabType_TAB_TYPE_FILE},
				WorkspaceId: "ws-1",
				WorkerId:    "worker-A",
				TileId:      "within",
				Position:    "m",
			}
			if kind.native {
				arrival.Tab.TabType = leapmuxv1.TabType_TAB_TYPE_AGENT
				arrival.NativeRootAgentId = root
			}
			var submitMu sync.Mutex
			var attempts int
			hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				submitMu.Lock()
				defer submitMu.Unlock()
				attempts++
				closeTile := env.GetCommand().GetCloseTile()
				require.NotNil(t, closeTile)
				assert.Equal(t, "within", closeTile.GetTileId())
				assert.Empty(t, worker.closed())
				if attempts == 1 {
					assert.Empty(t, closeTile.GetExpectedPhysicalTabs())
					assert.True(t, closeTile.GetEnforceExpectedPhysicalTabs())
					state.Tabs = append(state.Tabs, arrival)
					return &leapmuxv1.LayoutCommandResult{Outcome: &leapmuxv1.LayoutCommandResult_Rejected{
						Rejected: &leapmuxv1.LayoutCommandRejected{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID},
					}}, nil
				}
				require.Len(t, closeTile.GetExpectedPhysicalTabs(), 1)
				assert.Equal(t, arrived, closeTile.GetExpectedPhysicalTabs()[0].GetTabId())
				return &leapmuxv1.LayoutCommandResult{}, nil
			}
			harness := startHubChannelHarness(t, hub, worker)
			args := []string{"tile", "close", "within", "--with-tabs", "close", "--hub", harness.url}
			runControl(t, slices.Clone(args)...).requireFailure(t, cli.CodeConflict)
			assert.Empty(t, worker.reviewedTabs())
			assert.Empty(t, worker.closed())

			data := runControl(t, args...).Data(t)
			assert.Equal(t, float64(1), data["tabs_closed"])
			if kind.native {
				assert.Empty(t, worker.reviewedTabs())
				assert.Empty(t, worker.closed())
			} else {
				require.Len(t, worker.reviewedTabs(), 1)
				assert.Equal(t, []string{arrived}, worker.closed())
			}
		})
	}
}
