package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestIsGridCell pins the `tile close` rejection check for grid
// cells. Returns true (and the grid id) only for a live leaf whose
// parent is a live GRID; every other configuration (leaf under a
// SPLIT, leaf without a parent, grid node itself, dangling cell whose
// parent is absent from the snapshot) must fall through so the handler's
// main close flow handles those cases.
func TestIsGridCell(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		gridNode("g", "root", "a").
		leafNode("cell-00", "g", "0,0").
		leafNode("cell-01", "g", "0,1").
		splitNode("s", "root", "b").
		leafNode("sLeaf", "s", "a").
		leafNode("orphan", "", "").                       // no parent
		leafNode("dangling-cell", "missing-grid", "0,0"). // parent absent from snapshot
		indexed()

	cases := []struct {
		nodeID     string
		wantGridID string
		wantOK     bool
		why        string
	}{
		{"cell-00", "g", true, "live grid cell"},
		{"cell-01", "g", true, "live grid cell (second)"},
		{"sLeaf", "", false, "leaf under a SPLIT is not a grid cell"},
		{"orphan", "", false, "leaf without a parent isn't a grid cell"},
		{"g", "", false, "the grid node itself isn't a grid cell"},
		{"s", "", false, "a SPLIT node isn't a grid cell"},
		{"dangling-cell", "", false, "leaf whose grid parent is absent isn't a live grid cell"},
		{"nonexistent", "", false, "unknown node id"},
	}
	for _, c := range cases {
		got, ok := isGridCell(state, c.nodeID)
		assert.Equal(t, c.wantOK, ok, "isGridCell(%q) ok: %s", c.nodeID, c.why)
		assert.Equal(t, c.wantGridID, got, "isGridCell(%q) gridID: %s", c.nodeID, c.why)
	}
}
