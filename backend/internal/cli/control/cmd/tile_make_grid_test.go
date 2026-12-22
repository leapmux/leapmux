package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// tabAtPos registers a live tab on a tile with an explicit position.
func (b *stateBuilder) tabAtPos(tabID, tileID, position string, tabType leapmuxv1.TabType) *stateBuilder {
	return b.tabAt(tabID, tileID, position, tabType)
}

func TestTabsOnTile_PositionOrder(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "T").
		leafNode("T", "", "").
		tabAtPos("tab-mid", "T", "b", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("tab-last", "T", "c", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabAtPos("tab-first", "T", "a", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		indexed()

	got := tabsOnTile(state, "T")
	require.Len(t, got, 3)
	assert.Equal(t, "tab-first", got[0].TabID)
	assert.Equal(t, "tab-mid", got[1].TabID)
	assert.Equal(t, "tab-last", got[2].TabID)
}

func TestTabsOnTile_TiebreakByTabID(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "T").
		leafNode("T", "", "").
		tabAtPos("tab-z", "T", "same", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("tab-a", "T", "same", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("tab-m", "T", "same", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		indexed()

	got := tabsOnTile(state, "T")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"tab-a", "tab-m", "tab-z"}, []string{got[0].TabID, got[1].TabID, got[2].TabID})
}

func TestTabsOnTile_EmptyPositionsTreatedAsEqual(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "T").
		leafNode("T", "", "").
		tabAtPos("tab-with-pos", "T", "z", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-b-no-pos", "T", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tab("tab-a-no-pos", "T", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		indexed()

	got := tabsOnTile(state, "T")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"tab-a-no-pos", "tab-b-no-pos", "tab-with-pos"},
		[]string{got[0].TabID, got[1].TabID, got[2].TabID})
}

// TestMakeGridMigration_PreservesTabOrder runs cmdMakeGrid through the Hub
// layout engine and verifies that tabs on the converted leaf migrate to the
// first cell in strictly-increasing position order matching their pre-grid order.
func TestMakeGridMigration_PreservesTabOrder(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "T").
		leafNode("T", "", "").
		tabAtPos("tab-mid", "T", "m", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("tab-last", "T", "z", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabAtPos("tab-first", "T", "a", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdMakeGrid("T", 2, 2, []*leapmuxv1.GridCellSeed{
			{NodeId: "cell-00", Position: "0,0"},
			{NodeId: "cell-01", Position: "0,1"},
			{NodeId: "cell-10", Position: "1,0"},
			{NodeId: "cell-11", Position: "1,1"},
		}, nil, nil),
	})
	got := tabsOnTile(next, "cell-00")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"tab-first", "tab-mid", "tab-last"}, []string{got[0].TabID, got[1].TabID, got[2].TabID})
	assert.Less(t, next.Tabs["tab-first"].GetPosition(), next.Tabs["tab-mid"].GetPosition())
	assert.Less(t, next.Tabs["tab-mid"].GetPosition(), next.Tabs["tab-last"].GetPosition())
}

// TestInverseSplitMigration_PreservesSiblingTabOrder runs cmdCloseTile through
// the Hub layout engine and verifies that collapsing a 2-leaf SPLIT migrates
// the sibling's tabs onto the surviving parent in their original order.
func TestInverseSplitMigration_PreservesSiblingTabOrder(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "P").
		splitNode("P", "", "").
		leafNode("childA", "P", "a").
		leafNode("childB", "P", "b").
		tabAtPos("sib-mid", "childB", "m", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabAtPos("sib-last", "childB", "z", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabAtPos("sib-first", "childB", "a", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st

	next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{
		cmdCloseTile(&leapmuxv1.CloseTileCommand{TileId: "childA"}),
	})
	got := tabsOnTile(next, "P")
	require.Len(t, got, 3)
	assert.Equal(t, []string{"sib-first", "sib-mid", "sib-last"}, []string{got[0].TabID, got[1].TabID, got[2].TabID})
	assert.Less(t, next.Tabs["sib-first"].GetPosition(), next.Tabs["sib-mid"].GetPosition())
	assert.Less(t, next.Tabs["sib-mid"].GetPosition(), next.Tabs["sib-last"].GetPosition())
}

// A script makes a grid to put something in each cell, so -q prints the cells, one per line in
// row-major order, the way `tile split -q` prints the tile that it made. The first cell holds the
// tabs of the tile that became the grid. The grid's own id stays in the JSON.
func TestTileMakeGridResult_QuietLinesPrintsTheCells(t *testing.T) {
	t.Parallel()
	res := tileMakeGridResult{
		GridTileID:                 "grid",
		Rows:                       2,
		Cols:                       2,
		LeafTileIDs:                []string{"cell-1", "cell-2", "cell-3", "cell-4"},
		LeafTileWithExistingTabsID: "cell-1",
	}
	assert.Equal(t, []string{"cell-1", "cell-2", "cell-3", "cell-4"}, res.QuietLines())
}
