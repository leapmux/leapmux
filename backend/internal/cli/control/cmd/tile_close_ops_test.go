package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
)

func TestCloseTile_InverseSplit_EmptySibling(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		leafNode("childA", "T", "0").
		leafNode("childB", "T", "1").
		tab("tab-1", "childA", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-2", "childA", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	sibID, destID, collapses := findInverseSplitCollapse(indexLayoutSnapshot(state), "childB")
	assert.True(t, collapses)
	assert.Equal(t, "childA", sibID)
	assert.Equal(t, "T", destID)

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "childB"}),
	})
	assert.Nil(t, next.Nodes["childB"])
	assert.Nil(t, next.Nodes["childA"])
	require.NotNil(t, next.Nodes["T"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["T"].GetKind())
	assert.Equal(t, "T", next.Tabs["tab-1"].GetTileId())
	assert.Equal(t, "T", next.Tabs["tab-2"].GetTileId())
}

func TestCloseTile_InverseSplit_TabbedSibling(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		leafNode("childA", "T", "0").
		leafNode("childB", "T", "1").
		tab("tab-1", "childA", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "childA"}),
	})
	assert.Nil(t, next.Tabs["tab-1"])
	assert.Nil(t, next.Nodes["childA"])
	assert.Nil(t, next.Nodes["childB"])
	require.NotNil(t, next.Nodes["T"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["T"].GetKind())
}

func TestCloseTile_NoInverseSplit_GridSibling(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		gridNode("G", "T", "0").
		leafNode("cellA", "G", "0,0").
		leafNode("cellB", "G", "0,1").
		leafNode("emptyLeaf", "T", "1").
		tab("tab-1", "cellA", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-2", "cellB", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	_, _, collapses := findInverseSplitCollapse(indexLayoutSnapshot(state), "emptyLeaf")
	assert.False(t, collapses)

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "emptyLeaf"}),
	})
	assert.Nil(t, next.Nodes["emptyLeaf"])
	require.NotNil(t, next.Nodes["G"])
	require.NotNil(t, next.Nodes["cellA"])
	require.NotNil(t, next.Nodes["cellB"])
	assert.Equal(t, "cellA", next.Tabs["tab-1"].GetTileId())
	assert.Equal(t, "cellB", next.Tabs["tab-2"].GetTileId())
}

func TestCloseTile_NoInverseSplit_SplitSibling(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		splitNode("S", "T", "0").
		leafNode("leafA", "S", "0").
		leafNode("leafB", "S", "1").
		leafNode("emptyLeaf", "T", "1").
		tab("tab-1", "leafA", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	_, _, collapses := findInverseSplitCollapse(indexLayoutSnapshot(state), "emptyLeaf")
	assert.False(t, collapses)

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "emptyLeaf"}),
	})
	assert.Nil(t, next.Nodes["emptyLeaf"])
	require.NotNil(t, next.Nodes["S"])
	require.NotNil(t, next.Nodes["leafA"])
	require.NotNil(t, next.Nodes["leafB"])
	assert.Equal(t, "leafA", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_InverseSplit_StrandedGrandparent(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "A").
		splitNode("A", "", "").
		splitNode("A_top", "A", "0").
		leafNode("A_TL", "A_top", "0").
		leafNode("A_TR", "A_top", "1").
		tab("tab-1", "A_TL", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	sibID, destID, collapses := findInverseSplitCollapse(indexLayoutSnapshot(state), "A_TR")
	assert.True(t, collapses)
	assert.Equal(t, "A_TL", sibID)
	assert.Equal(t, "A", destID)

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "A_TR"}),
	})
	assert.Nil(t, next.Nodes["A_TR"])
	assert.Nil(t, next.Nodes["A_TL"])
	assert.Nil(t, next.Nodes["A_top"])
	require.NotNil(t, next.Nodes["A"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["A"].GetKind())
	assert.Equal(t, "A", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_InverseSplit_DeepChain(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "R").
		splitNode("R", "", "").
		splitNode("M", "R", "0").
		splitNode("P", "M", "0").
		leafNode("L", "P", "0").
		leafNode("K", "P", "1").
		tab("tab-1", "L", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "K"}),
	})
	assert.Nil(t, next.Nodes["K"])
	assert.Nil(t, next.Nodes["L"])
	assert.Nil(t, next.Nodes["P"])
	assert.Nil(t, next.Nodes["M"])
	require.NotNil(t, next.Nodes["R"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["R"].GetKind())
	assert.Equal(t, "R", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_InverseSplit_StopsAtMultiChildAncestor(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "R").
		splitNode("R", "", "").
		splitNode("P", "R", "0").
		leafNode("R_other", "R", "1").
		leafNode("L", "P", "0").
		leafNode("K", "P", "1").
		tab("tab-1", "L", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "K"}),
	})
	assert.Nil(t, next.Nodes["K"])
	assert.Nil(t, next.Nodes["L"])
	require.NotNil(t, next.Nodes["P"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["P"].GetKind())
	require.NotNil(t, next.Nodes["R"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, next.Nodes["R"].GetKind())
	assert.Equal(t, "P", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_NoInverseSplit_ThreeChildSplit(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "T").
		splitNode("T", "", "").
		leafNode("childA", "T", "0").
		leafNode("childB", "T", "1").
		leafNode("childC", "T", "2").
		tab("tab-1", "childA", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	_, _, collapses := findInverseSplitCollapse(indexLayoutSnapshot(state), "childB")
	assert.False(t, collapses)

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "childB"}),
	})
	assert.Nil(t, next.Nodes["childB"])
	require.NotNil(t, next.Nodes["childA"])
	require.NotNil(t, next.Nodes["childC"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, next.Nodes["T"].GetKind())
}

func TestCloseTile_InverseSplit_FloatingWindowRoot(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "wsRoot").
		leafNode("wsRoot", "", "").
		splitNode("F", "", "").
		splitNode("F_top", "F", "0").
		leafNode("F_TL", "F_top", "0").
		leafNode("F_TR", "F_top", "1").
		tab("tab-1", "F_TL", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		floatingWindow("fw1", "ws-1", "F", 100, 100, 640, 420, 1.0).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "F_TR"}),
	})
	assert.Nil(t, next.Nodes["F_TR"])
	assert.Nil(t, next.Nodes["F_TL"])
	assert.Nil(t, next.Nodes["F_top"])
	require.NotNil(t, next.Nodes["F"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["F"].GetKind())
	assert.Equal(t, "F", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_InverseSplit_StopsAtGridAncestor(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "G").
		gridNode("G", "", "").
		splitNode("P", "G", "0,0").
		leafNode("L", "P", "0").
		leafNode("K", "P", "1").
		tab("tab-1", "L", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "K"}),
	})
	assert.Nil(t, next.Nodes["K"])
	assert.Nil(t, next.Nodes["L"])
	require.NotNil(t, next.Nodes["P"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["P"].GetKind())
	require.NotNil(t, next.Nodes["G"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_GRID, next.Nodes["G"].GetKind())
	assert.Equal(t, "P", next.Tabs["tab-1"].GetTileId())
}

func TestCloseTile_InverseSplit_TabsOnBothSidesWithChain(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "A").
		splitNode("A", "", "").
		splitNode("A_top", "A", "0").
		leafNode("A_TL", "A_top", "0").
		leafNode("A_TR", "A_top", "1").
		tab("tab-keep", "A_TL", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab("tab-die", "A_TR", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "A_TR"}),
	})
	assert.Nil(t, next.Tabs["tab-die"])
	require.NotNil(t, next.Tabs["tab-keep"])
	assert.Equal(t, "A", next.Tabs["tab-keep"].GetTileId())
	assert.Nil(t, next.Nodes["A_top"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["A"].GetKind())
}

func TestTileClose_PinnedTabsBlockCloseAndAllowMove(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		leafNode("tile-keep", "root", "a").
		leafNode("tile-src", "root", "b").
		tabOnWorker("tab-pinned", "tile-src", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	state.Tabs[0].Pinned = true

	worker := &recordingBusyWorker{}
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, worker)

	f := runControl(t, "tile", "close", "id:tile-src", "--with-tabs", "close").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "tab-pinned")
	assert.Empty(t, hub.submitted)
	assert.Empty(t, worker.queriedAgents)

	data := runControl(t, "tile", "close", "id:tile-src", "--with-tabs", "move").Data(t)
	assert.Equal(t, float64(1), data["tabs_moved"])
	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	require.NotNil(t, next.Tabs["tab-pinned"])
	assert.True(t, next.Tabs["tab-pinned"].GetPinned())
	assert.Equal(t, "root", next.Tabs["tab-pinned"].GetTileId())
}
