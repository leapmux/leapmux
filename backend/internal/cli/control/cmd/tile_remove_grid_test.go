package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

// gridNode registers a live GRID node with an explicit position.
func (b *stateBuilder) gridNode(nodeID, parentID, position string) *stateBuilder {
	b.st.Nodes = append(b.st.Nodes, &leapmuxv1.LayoutNodeRecord{
		NodeId:   nodeID,
		ParentId: parentID,
		Kind:     leapmuxv1.NodeKind_NODE_KIND_GRID,
		Position: position,
		GridRows: 1,
		GridCols: 2,
	})
	b.syncWorkspaces()
	return b
}

func TestRemoveGrid_NonRoot_MoveMigratesTabsToFreshLeaf(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "R").
		splitNode("R", "", "").
		leafNode("sibling", "R", "a").
		gridNode("G", "R", "b").
		leafNode("c00", "G", "0,0").
		leafNode("c01", "G", "0,1").
		tab("tab-1", "c00", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-2", "c01", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
			GridNodeId:          "G",
			ReplacementLeafId:   "new-leaf",
			MigrateTabsToLeafId: "new-leaf",
		}),
	})
	require.NotNil(t, next.Nodes["new-leaf"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["new-leaf"].GetKind())
	assert.Nil(t, next.Nodes["G"])
	assert.Nil(t, next.Nodes["c00"])
	assert.Nil(t, next.Nodes["c01"])
	require.NotNil(t, next.Tabs["tab-1"])
	require.NotNil(t, next.Tabs["tab-2"])
	assert.Equal(t, "new-leaf", next.Tabs["tab-1"].GetTileId())
	assert.Equal(t, "new-leaf", next.Tabs["tab-2"].GetTileId())
}

func TestRemoveGrid_RootMoveKeepsRoot(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "G").
		gridNode("G", "", "").
		leafNode("c00", "G", "0,0").
		leafNode("c01", "G", "0,1").
		tab("tab-1", "c00", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
			GridNodeId:          "G",
			MigrateTabsToLeafId: "G",
		}),
	})
	require.NotNil(t, next.Nodes["G"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["G"].GetKind())
	assert.Nil(t, next.Nodes["c00"])
	assert.Nil(t, next.Nodes["c01"])
	require.NotNil(t, next.Tabs["tab-1"])
	assert.Equal(t, "G", next.Tabs["tab-1"].GetTileId())
}

func TestRemoveGrid_RootClosePolicyKeepsRoot(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "G").
		gridNode("G", "", "").
		leafNode("c00", "G", "0,0").
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
			GridNodeId: "G",
		}),
	})
	require.NotNil(t, next.Nodes["G"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["G"].GetKind())
	assert.Nil(t, next.Nodes["c00"])
}

func TestRemoveGrid_NonRootCloseReplacesWithEmptyLeaf(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "R").
		splitNode("R", "", "").
		leafNode("sibling", "R", "a").
		gridNode("G", "R", "b").
		leafNode("c00", "G", "0,0").
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdReplaceGridWithLeaf(&leapmuxv1.ReplaceGridWithLeafCommand{
			GridNodeId:        "G",
			ReplacementLeafId: "new-leaf",
		}),
	})
	assert.Nil(t, next.Nodes["G"])
	assert.Nil(t, next.Nodes["c00"])
	require.NotNil(t, next.Nodes["new-leaf"])
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_LEAF, next.Nodes["new-leaf"].GetKind())
}

// `tile close` refuses a grid and a cell of a grid, and the hint states the
// command that removes the grid.
func TestRunTileClose_RefusesAGridAndAGridCell(t *testing.T) {
	gridHub := func() *recordingHub {
		return &recordingHub{
			workers: workerRows("worker-A"),
			layout: newStateBuilder().
				workspace("ws-1", "root").
				splitNode("root", "", "m").
				leafNode("side", "root", "a").
				gridNode("grid-1", "root", "b").
				leafNode("cell-00", "grid-1", "0,0").
				leafNode("cell-01", "grid-1", "0,1").
				st,
		}
	}

	hub := gridHub()
	startSpawnIPC(t, hub, &closeDispatcher{})
	f := runControl(t, "tile", "close", "grid-1").requireFailure(t, "usage")
	assert.Equal(t, "tile grid-1 is a grid", f.Message)
	require.Len(t, f.Hints, 1)
	assert.Contains(t, f.Hints[0], `"leapmux tile remove-grid grid-1"`)

	hub = gridHub()
	startSpawnIPC(t, hub, &closeDispatcher{})
	f = runControl(t, "tile", "close", "cell-00").requireFailure(t, "usage")
	assert.Contains(t, f.Message, "is a cell of grid grid-1")
	require.Len(t, f.Hints, 1)
	assert.Contains(t, f.Hints[0], `"leapmux tile remove-grid grid-1"`)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure, "a refusal submits nothing")
}
