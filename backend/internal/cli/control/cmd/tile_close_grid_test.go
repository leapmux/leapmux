package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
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

func TestTileRemoveGrid_PinnedTabsBlockCloseAndAllowMove(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "grid-1").
		gridNode("grid-1", "", "").
		leafNode("cell-00", "grid-1", "0,0").
		leafNode("cell-01", "grid-1", "0,1").
		tabOnWorker("grid-pinned", "cell-00", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	state.Tabs[0].Pinned = true

	worker := &recordingBusyWorker{}
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, worker)

	f := runControl(t, "tile", "remove-grid", "id:grid-1", "--with-tabs", "close").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "grid-pinned")
	assert.Empty(t, hub.submitted)
	assert.Empty(t, worker.queriedAgents)

	data := runControl(t, "tile", "remove-grid", "id:grid-1", "--with-tabs", "move").Data(t)
	assert.Equal(t, float64(1), data["tabs_moved"])
	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	require.NotNil(t, next.Tabs["grid-pinned"])
	assert.True(t, next.Tabs["grid-pinned"].GetPinned())
	assert.Equal(t, "grid-1", next.Tabs["grid-pinned"].GetTileId())
}
