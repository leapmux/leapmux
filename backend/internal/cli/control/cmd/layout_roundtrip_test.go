package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestProjectLayoutNode_OrdersSplitAndGridChildren(t *testing.T) {
	builder := newStateBuilder().
		splitNode("root", "", "").
		leafNode("left", "root", "a").
		leafNode("left-other", "root", "a").
		gridNode("grid", "root", "b")
	const columns = 11
	grid := builder.nodeRecord("grid")
	grid.GridRows = 1
	grid.GridCols = columns
	var wantGrid []string
	for col := range columns {
		if col == 4 {
			continue
		}
		id := fmt.Sprintf("cell-%d", col)
		builder.leafNode(id, "grid", fmt.Sprintf("0,%d", col))
		wantGrid = append(wantGrid, id)
	}

	tree := projectLayoutNode(builder.indexed(), "root")
	require.Len(t, tree.Children, 3)
	assert.Equal(t, "left", tree.Children[0].NodeID)
	assert.Equal(t, "left-other", tree.Children[1].NodeID)
	require.Equal(t, "grid", tree.Children[2].NodeID)
	gridNodes := tree.Children[2].Children
	require.Len(t, gridNodes, len(wantGrid))
	for i, node := range gridNodes {
		assert.Equal(t, wantGrid[i], node.NodeID)
		assert.Equal(t, "leaf", node.Kind)
	}
}

func TestFirstLiveLeaf_SkipsVacantCellsInRowMajorOrder(t *testing.T) {
	b := newStateBuilder().
		gridNode("grid", "", "").
		leafNode("tenth", "grid", "0,10").
		leafNode("second", "grid", "0,2")
	grid := b.nodeRecord("grid")
	grid.GridRows = 1
	grid.GridCols = 11
	assert.Equal(t, "second", firstLiveLeaf(b.indexed(), "grid"))
}

func TestBuildRewriteLayoutCommand_WritesGridCellCoordinates(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().workspace("workspace", "root").leafNode("root", "", "").indexed()
	target := &layoutNode{Kind: "grid", Rows: 2, Cols: 2, Children: []*layoutNode{
		{Kind: "leaf"}, {Kind: "leaf"}, {Kind: "leaf"}, {Kind: "leaf"},
	}}
	cmd, rootID, firstLeaf, _, _, err := buildRewriteLayoutCommand(&LayoutBootstrap{State: state}, "workspace", target, nil, false)
	require.NoError(t, err)
	require.Equal(t, "root", rootID)
	var positions []string
	for _, node := range cmd.GetRewriteWorkspaceLayout().GetNodes() {
		if node.GetParentId() == "root" {
			positions = append(positions, node.GetPosition())
			if node.GetNodeId() == firstLeaf {
				assert.Equal(t, "0,0", node.GetPosition())
			}
		}
	}
	assert.Equal(t, []string{"0,0", "0,1", "1,0", "1,1"}, positions)
}

func TestBuildRewriteLayoutCommand_ResetsRatiosForANewGridShape(t *testing.T) {
	t.Parallel()
	b := newStateBuilder().workspace("workspace", "root").gridNode("root", "", "")
	grid := b.nodeRecord("root")
	grid.GridRows, grid.GridCols = 2, 2
	grid.RowRatios = []float64{0.4, 0.6}
	grid.ColRatios = []float64{0.5, 0.5}
	target := &layoutNode{Kind: "grid", Rows: 1, Cols: 3, Children: []*layoutNode{
		{Kind: "leaf"}, {Kind: "leaf"}, {Kind: "leaf"},
	}}
	cmd, _, _, _, _, err := buildRewriteLayoutCommand(&LayoutBootstrap{State: b.indexed()}, "workspace", target, nil, false)
	require.NoError(t, err)
	var rootRec *leapmuxv1.LayoutNodeRecord
	for _, n := range cmd.GetRewriteWorkspaceLayout().GetNodes() {
		if n.GetNodeId() == "root" {
			rootRec = n
			break
		}
	}
	require.NotNil(t, rootRec)
	assert.Equal(t, []float64{1}, rootRec.GetRowRatios())
	assert.Equal(t, []float64{1.0 / 3, 1.0 / 3, 1.0 / 3}, rootRec.GetColRatios())
}

func TestProjectLayoutNode_ExportsAReshapedGridWithValidRatios(t *testing.T) {
	b := newStateBuilder().gridNode("grid", "", "")
	grid := b.nodeRecord("grid")
	grid.GridRows, grid.GridCols = 1, 3
	grid.RowRatios = []float64{0.4, 0.6}
	grid.ColRatios = []float64{0.5, 0.5}
	tree := projectLayoutNode(b.indexed(), "grid")
	assert.Equal(t, uint32(1), tree.Rows)
	assert.Equal(t, uint32(3), tree.Cols)
}

func TestLayoutSetReadsTheLayoutGetEnvelopeFromStdin(t *testing.T) {
	const workspaceID = "layout-round-trip"
	b := newStateBuilder().
		workspace(workspaceID, "root").
		splitNode("root", "", "").
		leafNode("left", "root", "a").
		gridNode("grid", "root", "b").
		leafNode("cell-00", "grid", "0,0").
		leafNode("cell-01", "grid", "0,1").
		leafNode("cell-10", "grid", "1,0").
		leafNode("cell-11", "grid", "1,1")
	root, grid := b.nodeRecord("root"), b.nodeRecord("grid")
	root.Direction = leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL
	root.Ratios = []float64{0.25, 0.75}
	grid.GridRows, grid.GridCols = 2, 2
	grid.RowRatios = []float64{0.4, 0.6}
	grid.ColRatios = []float64{0.5, 0.5}
	hub := &recordingHub{
		workspaces:        []*leapmuxv1.Workspace{{Id: workspaceID}},
		layout:            b.st,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
	}
	startSpawnIPC(t, hub, nil)

	saved := runControl(t, "layout", "get", "id:"+workspaceID)
	require.Equal(t, cli.ExitOK, saved.Code, saved.Stderr)
	require.Len(t, saved.lines(), 1)
	decoded, err := decodeTargetTree(strings.NewReader(saved.Stdout))
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_SPLIT, decoded.parsedKind())
	assert.Equal(t, leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL, decoded.parsedDirection())
	assert.Equal(t, []float64{0.25, 0.75}, decoded.Ratios)
	require.Len(t, decoded.Children, 2)
	assert.Equal(t, leapmuxv1.NodeKind_NODE_KIND_GRID, decoded.Children[1].parsedKind())
	assert.Equal(t, []float64{0.4, 0.6}, decoded.Children[1].RowRatios)
	require.Len(t, decoded.Children[1].Children, 4)

	result := runControlIn(t, saved.Stdout, "layout", "set", "id:"+workspaceID, "-", "--json").Data(t)
	assert.Equal(t, workspaceID, result["workspace_id"])
	assert.Equal(t, "root", result["root_node_id"])
	assert.NotEmpty(t, result["new_first_leaf_id"])
	assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
}

func TestBuildRewriteLayoutCommand_PreservesFloatingWindowTabs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setup  func() *leapmuxv1.LayoutStateSnapshot
		target *layoutNode
	}{
		{
			name: "split main tree to grid keeps floating leaf and split tabs in place",
			setup: func() *leapmuxv1.LayoutStateSnapshot {
				return newStateBuilder().
					workspace("ws-1", "R").
					splitNode("R", "", "").
					leafNode("left", "R", "a").
					leafNode("right", "R", "b").
					tab("main-1", "left", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
					tab("main-2", "right", leapmuxv1.TabType_TAB_TYPE_AGENT).
					leafNode("fw-root", "", "").
					tab("float-1", "fw-root", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
					splitNode("fw-split", "", "").
					leafNode("fw-a", "fw-split", "a").
					leafNode("fw-b", "fw-split", "b").
					tab("float-2", "fw-b", leapmuxv1.TabType_TAB_TYPE_AGENT).
					floatingWindow("fw-1", "ws-1", "fw-root", 10, 10, 400, 300, 1).
					floatingWindow("fw-2", "ws-1", "fw-split", 20, 20, 400, 300, 1).
					st
			},
			target: &layoutNode{
				Kind: "grid",
				Rows: 1,
				Cols: 2,
				Children: []*layoutNode{
					{Kind: "leaf"},
					{Kind: "leaf"},
				},
			},
		},
		{
			name: "leaf main root to split migrates root tab while keeping floating tab in place",
			setup: func() *leapmuxv1.LayoutStateSnapshot {
				return newStateBuilder().
					workspace("ws-1", "R").
					leafNode("R", "", "").
					tab("main-1", "R", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
					leafNode("fw-root", "", "").
					tab("float-1", "fw-root", leapmuxv1.TabType_TAB_TYPE_AGENT).
					floatingWindow("fw-1", "ws-1", "fw-root", 10, 10, 400, 300, 1).
					st
			},
			target: &layoutNode{
				Kind:      "split",
				Direction: "vertical",
				Children: []*layoutNode{
					{Kind: "leaf"},
					{Kind: "leaf"},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := tc.setup()
			for i, tab := range state.Tabs {
				tab.Position = string(rune('c' + i))
			}
			cmd, rootID, firstLeaf, _, _, err := buildRewriteLayoutCommand(&LayoutBootstrap{State: indexLayoutSnapshot(state)}, "ws-1", tc.target, nil, false)
			require.NoError(t, err)
			assert.Equal(t, "R", rootID)
			assert.NotEmpty(t, firstLeaf)

			next := validateCommandsAgainstSnapshot(t, state, []*leapmuxv1.LayoutCommand{cmd})
			assert.Equal(t, firstLeaf, next.Tabs["main-1"].GetTileId())
			for _, tab := range state.Tabs {
				assert.Equal(t, tab.Position, next.Tabs[tab.Tab.TabId].Position)
			}
			assert.Equal(t, "fw-root", next.Tabs["float-1"].GetTileId())
			if next.Tabs["float-2"] != nil {
				assert.Equal(t, "fw-b", next.Tabs["float-2"].GetTileId())
			}
		})
	}
}

func TestLayoutTree_JSONIncludesEmptyTabsByTile(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().workspace("ws-1", "root").leafNode("root", "", "").indexed()
	tree := buildLayoutTreeForWorkspace(state, "ws-1")
	raw, err := json.Marshal(tree)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"tabs_by_tile":{}`)
}

func TestTreeBranch(t *testing.T) {
	conn, next := treeBranch("", false)
	assert.Equal(t, "├─ ", conn)
	assert.Equal(t, "│  ", next)

	conn, next = treeBranch("", true)
	assert.Equal(t, "└─ ", conn)
	assert.Equal(t, "   ", next)

	conn, next = treeBranch("│  ", false)
	assert.Equal(t, "├─ ", conn)
	assert.Equal(t, "│  │  ", next)

	conn, next = treeBranch("│  ", true)
	assert.Equal(t, "└─ ", conn)
	assert.Equal(t, "│     ", next)
}

func TestLayoutSet_RejectsMissingExplicitWorkspace(t *testing.T) {
	hub := &strictWorkspaceHub{
		recordingHub: &recordingHub{
			layout: newStateBuilder().workspace("ws-1", "root").leafNode("root", "", "").st,
		},
		existingWorkspaces: map[string]bool{"ws-1": true},
	}
	startCustomSpawnIPC(t, hub, nil)

	out := runControlIn(t, `{"kind":"leaf"}`, "layout", "set", "id:missing-ws", "-", "--json")
	out.requireFailure(t, cli.CodeNotFound)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
}

type strictWorkspaceHub struct {
	*recordingHub
	existingWorkspaces map[string]bool
	submitMu           sync.Mutex
	submitted          [][]*leapmuxv1.LayoutCommand
}

func (h *strictWorkspaceHub) CallInner(ctx context.Context, uid userid.UserID, procedure string, payload []byte) ([]byte, error) {
	if procedure == leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure {
		var req leapmuxv1.GetWorkspaceRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		h.mu.Lock()
		h.procedures = append(h.procedures, procedure)
		h.mu.Unlock()
		if !h.existingWorkspaces[req.GetWorkspaceId()] {
			return nil, connect.NewError(connect.CodeNotFound, "workspace not found")
		}
		return proto.Marshal(&leapmuxv1.GetWorkspaceResponse{
			Workspace: &leapmuxv1.Workspace{Id: req.GetWorkspaceId()},
		})
	}
	if procedure == leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure {
		var req leapmuxv1.ExecuteLayoutCommandsRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		var cmds []*leapmuxv1.LayoutCommand
		for _, env := range req.GetCommands() {
			cmds = append(cmds, env.GetCommand())
		}
		h.submitMu.Lock()
		h.submitted = append(h.submitted, cmds)
		h.submitMu.Unlock()
	}
	return h.recordingHub.CallInner(ctx, uid, procedure, payload)
}

func TestLayoutSet_PreservesCLIErrorFromReadTargetTree(t *testing.T) {
	var out, errOut bytes.Buffer
	code := cli.Execute(
		context.Background(),
		NewCommand(),
		[]string{"layout", "set", "ws-1", "-", "--json"},
		failingReader{err: errors.New("broken pipe")},
		&out,
		&errOut,
	)
	res := cliOutcome{Stdout: out.String(), Stderr: errOut.String(), Code: code}
	res.requireFailure(t, cli.CodeInternal)
}

func TestOpenTile_PrefixUsesSingleGetLayoutSnapshot(t *testing.T) {
	tileID := fullTestID("tile-fast")
	state := newStateBuilder().
		workspace("ws-1", tileID).
		leafNode(tileID, "", "").
		st
	hub := &recordingHub{
		layout:            state,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
	}
	startSpawnIPC(t, hub, nil)

	out := runControl(t, "tile", "split", tileID[:8])
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)

	getSnapCalls := 0
	locateTileCalls := 0
	for _, proc := range hub.called() {
		switch proc {
		case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
			getSnapCalls++
		case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
			locateTileCalls++
		}
	}
	assert.Equal(t, 1, getSnapCalls, "prefix lookup must bootstrap GetLayoutSnapshot only once")
	assert.Equal(t, 0, locateTileCalls, "prefix lookup must not issue LocateTile")
}

func TestSubmitLayoutRewrite_RetriesOnTabPlacementInvalid(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		leafNode("root", "", "").
		st
	submitAttempt := 0
	hub := &recordingHub{
		layout: state,
		onExecuteCommands: func(_ context.Context) ([]byte, error) {
			submitAttempt++
			if submitAttempt == 1 {
				return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{
					Rev: 1,
					Results: []*leapmuxv1.LayoutCommandResult{{
						Outcome: &leapmuxv1.LayoutCommandResult_Rejected{
							Rejected: &leapmuxv1.LayoutCommandRejected{
								Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PLACEMENT_INVALID,
							},
						},
					}},
				})
			}
			return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Rev: 2, Results: []*leapmuxv1.LayoutCommandResult{{}}})
		},
	}
	startSpawnIPC(t, hub, nil)

	cmd := NewCommand()
	inv := &cli.Invocation{Command: cmd, Context: t.Context()}
	s, err := openSession(inv)
	require.NoError(t, err)
	defer s.Close()
	lc, err := s.openLayout("ws-1")
	require.NoError(t, err)

	target := &layoutNode{
		Kind:      "split",
		Direction: "vertical",
		Children: []*layoutNode{
			{Kind: "leaf", TileRef: "main-left"},
			{Kind: "leaf", TileRef: "main-right"},
		},
	}
	tileMap, res, err := submitLayoutRewrite(lc, "ws-1", target, nil, false)
	require.NoError(t, err)
	assert.Equal(t, 2, submitAttempt)
	assert.Equal(t, 2, res.Attempts)
	assert.Equal(t, res.NewFirstLeafID, tileMap["main-left"])
	assert.NotEmpty(t, tileMap["main-right"])
}
