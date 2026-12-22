package cmd

import (
	"encoding/json"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
)

// stateBuilder accumulates a minimal LayoutStateSnapshot covering the
// shapes preflightTile / preflightTab and layout tests inspect: workspaces
// with root node ids, nodes parented in a tree, floating windows, and live
// tabs anchored to specific tiles.
type stateBuilder struct {
	st *leapmuxv1.LayoutStateSnapshot
}

func newStateBuilder() *stateBuilder {
	return &stateBuilder{
		st: &leapmuxv1.LayoutStateSnapshot{
			UserId: "u-1",
			Rev:    1,
		},
	}
}

func (b *stateBuilder) syncWorkspaces() {
	nodeByID := make(map[string]*leapmuxv1.LayoutNodeRecord, len(b.st.Nodes))
	for _, n := range b.st.Nodes {
		nodeByID[n.GetNodeId()] = n
	}
	wsByRoot := make(map[string]string, len(b.st.Workspaces)+len(b.st.FloatingWindows))
	for _, ws := range b.st.Workspaces {
		wsByRoot[ws.GetRootNodeId()] = ws.GetWorkspaceId()
	}
	for _, fw := range b.st.FloatingWindows {
		wsByRoot[fw.GetRootNodeId()] = fw.GetWorkspaceId()
	}
	resolveWS := func(nodeID string) string {
		cur := nodeID
		visited := map[string]bool{}
		for cur != "" && !visited[cur] {
			visited[cur] = true
			if wsID, ok := wsByRoot[cur]; ok {
				return wsID
			}
			n := nodeByID[cur]
			if n == nil {
				return ""
			}
			cur = n.GetParentId()
		}
		return ""
	}
	for _, n := range b.st.Nodes {
		if wsID := resolveWS(n.GetNodeId()); wsID != "" {
			n.WorkspaceId = wsID
		}
	}
	for _, tab := range b.st.Tabs {
		if wsID := resolveWS(tab.GetTileId()); wsID != "" {
			tab.WorkspaceId = wsID
		}
	}
}

func (b *stateBuilder) workspace(workspaceID, rootNodeID string) *stateBuilder {
	b.st.Workspaces = append(b.st.Workspaces, &leapmuxv1.WorkspaceLayoutSummary{
		WorkspaceId: workspaceID,
		RootNodeId:  rootNodeID,
	})
	b.syncWorkspaces()
	return b
}

func (b *stateBuilder) floatingWindow(windowID, workspaceID, rootNodeID string, x, y, width, height, opacity float64) *stateBuilder {
	b.st.FloatingWindows = append(b.st.FloatingWindows, &leapmuxv1.LayoutFloatingWindowRecord{
		WindowId:    windowID,
		WorkspaceId: workspaceID,
		RootNodeId:  rootNodeID,
		X:           x,
		Y:           y,
		Width:       width,
		Height:      height,
		Opacity:     opacity,
	})
	b.syncWorkspaces()
	return b
}

func (b *stateBuilder) node(nodeID, parentID string) *stateBuilder {
	b.st.Nodes = append(b.st.Nodes, &leapmuxv1.LayoutNodeRecord{
		NodeId:   nodeID,
		ParentId: parentID,
		Kind:     leapmuxv1.NodeKind_NODE_KIND_LEAF,
	})
	b.syncWorkspaces()
	return b
}

// leafNode registers a live leaf with an explicit lexorank position.
// Used by `firstLiveLeaf` tests where the DFS ordering depends on the
// child position field that the bare `node` helper leaves unset.
func (b *stateBuilder) leafNode(nodeID, parentID, position string) *stateBuilder {
	b.st.Nodes = append(b.st.Nodes, &leapmuxv1.LayoutNodeRecord{
		NodeId:   nodeID,
		ParentId: parentID,
		Kind:     leapmuxv1.NodeKind_NODE_KIND_LEAF,
		Position: position,
	})
	b.syncWorkspaces()
	return b
}

// splitNode registers a live SPLIT node with an explicit lexorank
// position. Children are added via leafNode/splitNode parented to this
// id.
func (b *stateBuilder) splitNode(nodeID, parentID, position string) *stateBuilder {
	b.st.Nodes = append(b.st.Nodes, &leapmuxv1.LayoutNodeRecord{
		NodeId:    nodeID,
		ParentId:  parentID,
		Kind:      leapmuxv1.NodeKind_NODE_KIND_SPLIT,
		Position:  position,
		Direction: leapmuxv1.SplitDirection_SPLIT_DIRECTION_VERTICAL,
	})
	b.syncWorkspaces()
	return b
}

func (b *stateBuilder) tab(tabID, tileID string, tabType leapmuxv1.TabType) *stateBuilder {
	b.st.Tabs = append(b.st.Tabs, &leapmuxv1.LayoutTabRecord{
		Tab:    &leapmuxv1.TabIdent{TabId: tabID, TabType: tabType},
		TileId: tileID,
	})
	b.syncWorkspaces()
	return b
}

// tabAt is the position-aware variant used by resolvePositionSpec tests.
func (b *stateBuilder) tabAt(tabID, tileID, position string, tabType leapmuxv1.TabType) *stateBuilder {
	b.st.Tabs = append(b.st.Tabs, &leapmuxv1.LayoutTabRecord{
		Tab:      &leapmuxv1.TabIdent{TabId: tabID, TabType: tabType},
		TileId:   tileID,
		Position: position,
	})
	b.syncWorkspaces()
	return b
}

func (b *stateBuilder) indexed() *layoutSnapshot {
	return indexLayoutSnapshot(b.st)
}

func (b *stateBuilder) nodeRecord(nodeID string) *leapmuxv1.LayoutNodeRecord {
	for _, n := range b.st.Nodes {
		if n.GetNodeId() == nodeID {
			return n
		}
	}
	return nil
}

func (b *stateBuilder) tabRecord(tabID string) *leapmuxv1.LayoutTabRecord {
	for _, t := range b.st.Tabs {
		if t.GetTab().GetTabId() == tabID {
			return t
		}
	}
	return nil
}

func TestPreflightTile_AcceptsLiveTileInWorkspace(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		node("child-A", "root-1").
		indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTile(state, "ws-1", "child-A")
	})
	assert.Empty(t, code, "live tile in workspace must pass preflight: %s", msg)
}

func TestPreflightTile_RejectsEmptyTileID(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").node("root-1", "").indexed()
	code, _ := captureEmit(t, func() error {
		return preflightTile(state, "ws-1", "")
	})
	assert.Equal(t, "usage", code)
}

func TestPreflightTile_RejectsUnknownTile(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").node("root-1", "").indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTile(state, "ws-1", "ghost")
	})
	assert.Equal(t, "not_found", code)
	assert.Contains(t, msg, "ghost")
}

func TestPreflightTile_RejectsWrongWorkspace(t *testing.T) {
	// child-A lives under ws-1; asking for it under ws-2 must fail.
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		workspace("ws-2", "root-2").
		node("root-1", "").
		node("root-2", "").
		node("child-A", "root-1").
		indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTile(state, "ws-2", "child-A")
	})
	assert.Equal(t, "not_found", code)
	assert.Contains(t, msg, "ws-2")
}

func TestPreflightTile_EmptyWorkspaceSkipsPlacementCheck(t *testing.T) {
	// `tab move` accepts cross-workspace destinations and passes
	// workspaceID="" to skip the placement assertion.
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		workspace("ws-2", "root-2").
		node("root-1", "").
		node("root-2", "").
		node("child-A", "root-1").
		indexed()
	code, _ := captureEmit(t, func() error {
		return preflightTile(state, "", "child-A")
	})
	assert.Empty(t, code, "empty workspaceID must skip the cross-workspace placement check")
}

func TestPreflightTab_AcceptsLiveAgent(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		tab("agent-A", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTab(state, "ws-1", "agent-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	})
	assert.Empty(t, code, "live agent tab must pass preflight: %s", msg)
}

func TestPreflightTab_RejectsTypeMismatch(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		tab("agent-A", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTab(state, "ws-1", "agent-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL)
	})
	assert.Equal(t, "usage", code)
	assert.Contains(t, msg, "type agent")
	assert.Contains(t, msg, "expected terminal")
}

func TestPreflightTab_RejectsUnknownTab(t *testing.T) {
	state := newStateBuilder().workspace("ws-1", "root-1").node("root-1", "").indexed()
	code, _ := captureEmit(t, func() error {
		return preflightTab(state, "ws-1", "ghost", leapmuxv1.TabType_TAB_TYPE_AGENT)
	})
	assert.Equal(t, "not_found", code)
}

func TestPreflightTab_RejectsTabInOtherWorkspace(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		workspace("ws-2", "root-2").
		node("root-1", "").
		node("root-2", "").
		tab("agent-A", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		indexed()
	code, msg := captureEmit(t, func() error {
		return preflightTab(state, "ws-2", "agent-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	})
	assert.Equal(t, "not_found", code)
	assert.Contains(t, msg, "ws-2")
}

func TestPreflightTab_UnspecifiedTypeSkipsTypeCheck(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		tab("agent-A", "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		indexed()
	code, _ := captureEmit(t, func() error {
		return preflightTab(state, "ws-1", "agent-A", leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED)
	})
	assert.Empty(t, code, "passing TAB_TYPE_UNSPECIFIED must skip the type-match assertion")
}

func TestNodeWorkspaceFromState_WalksParentChain(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		node("mid", "root-1").
		node("leaf", "mid").
		indexed()
	assert.Equal(t, "ws-1", nodeWorkspaceFromState(state, "leaf"))
	assert.Equal(t, "ws-1", nodeWorkspaceFromState(state, "mid"))
	assert.Equal(t, "ws-1", nodeWorkspaceFromState(state, "root-1"))
}

func TestNodeWorkspaceFromState_EmptyForOrphan(t *testing.T) {
	t.Parallel()
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		node("orphan", "missing-parent").
		indexed()
	assert.Empty(t, nodeWorkspaceFromState(state, "orphan"))
}

func TestNodeWorkspaceFromState_BreaksCycleSafely(t *testing.T) {
	t.Parallel()
	// A malformed state where two nodes parent each other must not
	// loop forever; the visited-set bails out and returns "".
	state := newStateBuilder().
		node("a", "b").
		node("b", "a").
		indexed()
	assert.Empty(t, nodeWorkspaceFromState(state, "a"))
}

func TestNodeWorkspaceFromState_ResolvesLiveFloatingWindows(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		node("root-1", "").
		node("fw-root", "").
		node("fw-split", "fw-root").
		node("fw-leaf", "fw-split").
		node("orphan-fw-root", "").
		node("orphan-fw-leaf", "orphan-fw-root").
		tab("tab-in-fw", "fw-leaf", leapmuxv1.TabType_TAB_TYPE_AGENT).
		floatingWindow("fw-1", "ws-1", "fw-root", 100, 100, 640, 420, 1.0).
		indexed()

	assert.Equal(t, "ws-1", nodeWorkspaceFromState(state, "fw-root"))
	assert.Equal(t, "ws-1", nodeWorkspaceFromState(state, "fw-leaf"))
	wsID, rootID, isFloat := nodeRootFromState(state, "fw-leaf")
	assert.Equal(t, "ws-1", wsID)
	assert.Equal(t, "fw-root", rootID)
	assert.True(t, isFloat)
	wsID, rootID, isFloat = nodeRootFromState(state, "root-1")
	assert.Equal(t, "ws-1", wsID)
	assert.Equal(t, "root-1", rootID)
	assert.False(t, isFloat)
	assert.Empty(t, nodeWorkspaceFromState(state, "orphan-fw-root"))
	assert.Empty(t, nodeWorkspaceFromState(state, "orphan-fw-leaf"))
	assert.NoError(t, preflightTile(state, "ws-1", "fw-leaf"))
	assert.NoError(t, preflightTab(state, "ws-1", "tab-in-fw", leapmuxv1.TabType_TAB_TYPE_AGENT))
}

// TestIsWorkerUnreachable_ExistenceAuthClass guards the close-path
// fallback that lets `tab close` tombstone a
// tab whose worker is gone. We MUST match the four existence/auth
// connect codes (NotFound, PermissionDenied, Unauthenticated,
// Unavailable) and ONLY those — transient failures like Internal
// or DeadlineExceeded would tombstone an agent that's actually
// alive on the worker, which is far worse than the user pressing
// retry.
func TestIsWorkerUnreachable_ExistenceAuthClass(t *testing.T) {
	cases := []struct {
		name string
		code connect.Code
		want bool
	}{
		{"not found", connect.CodeNotFound, true},
		{"permission denied", connect.CodePermissionDenied, true},
		{"unauthenticated", connect.CodeUnauthenticated, true},
		{"unavailable", connect.CodeUnavailable, true},
		{"internal stays hard", connect.CodeInternal, false},
		{"deadline exceeded stays hard", connect.CodeDeadlineExceeded, false},
		{"unknown stays hard", connect.CodeUnknown, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := &codedRPCError{
				Code:  stageChannelOpenFailed,
				Cause: connect.NewError(tc.code, "worker gone"),
			}
			assert.Equal(t, tc.want, isWorkerUnreachable(err))
		})
	}
}

// TestIsWorkerUnreachable_OnlyChannelOpenFailures pins the
// codedRPCError gating: a NotFound surfaced through some path OTHER
// than channel_open_failed must NOT trigger the fallback. The
// fallback's whole purpose is "worker side of an inner RPC isn't
// reachable"; an unmarshal error that happens to wrap NotFound (it
// wouldn't, but defensively) shouldn't tombstone a live agent.
func TestIsWorkerUnreachable_OnlyChannelOpenFailures(t *testing.T) {
	other := &codedRPCError{
		Code:  stageUnmarshalFailed,
		Cause: connect.NewError(connect.CodeNotFound, "bytes"),
	}
	assert.False(t, isWorkerUnreachable(other),
		"non-channel-open coded errors must not be treated as worker-unreachable")
}

// TestIsWorkerUnreachable_PlainConnectErrorAlsoMatches covers a bare
// connect.Error reaching the predicate unwrapped.
//
// This is a defensive branch, not the local-IPC path: localIPCCallInnerBest
// always wraps in a codedRPCError, so local IPC arrives through the coded
// branch instead -- see
// TestIsWorkerUnreachable_MatchesLocalIPCShape below, which is the case the old
// comment here claimed to cover but did not.
func TestIsWorkerUnreachable_PlainConnectErrorAlsoMatches(t *testing.T) {
	err := connect.NewError(connect.CodeNotFound, "worker absent")
	assert.True(t, isWorkerUnreachable(err))

	transient := connect.NewError(connect.CodeInternal, "boom")
	assert.False(t, isWorkerUnreachable(transient))
}

// TestIsWorkerUnreachable_MatchesLocalIPCShape pins the fallback on the
// transport a worker-spawned agent actually uses.
//
// The whole chain has to hold for `tab close` to tombstone a tab whose worker
// is gone: controlipc.relayError preserves the upstream code, then
// localIPCCallInnerBest tags an existence-class code as channel_open_failed
// rather than rpc_failed. Break either link and this predicate silently returns
// false forever, `tab close` reports inspect_failed, and the tab becomes
// unremovable from inside an agent -- while the same command over the hub
// transport keeps working, which is what made the gap easy to miss.
func TestIsWorkerUnreachable_MatchesLocalIPCShape(t *testing.T) {
	for _, code := range []connect.Code{
		connect.CodeUnavailable,
		connect.CodeNotFound,
		connect.CodePermissionDenied,
		connect.CodeUnauthenticated,
	} {
		t.Run(code.String(), func(t *testing.T) {
			// Exactly what localIPCCallInnerBest builds for a relayed failure.
			err := &codedRPCError{
				Code:  stageChannelOpenFailed,
				Cause: connect.NewError(code, "relayed from the hub"),
			}
			assert.True(t, isWorkerUnreachable(err),
				"the CRDT-only tombstone fallback must fire on local IPC too")
		})
	}

	// A genuine transport failure is NOT unreachable: it must surface rather
	// than silently tombstone a tab whose worker may be perfectly alive.
	transient := &codedRPCError{
		Code:  stageRPCFailed,
		Cause: connect.NewError(connect.CodeInternal, "boom"),
	}
	assert.False(t, isWorkerUnreachable(transient))
}

// TestIsWorkerUnreachable_NilSafe is the obvious negative — nil err
// must report "reachable" so callers can use the predicate in the
// post-call branch without a nil check.
func TestIsWorkerUnreachable_NilSafe(t *testing.T) {
	assert.False(t, isWorkerUnreachable(nil))
	assert.False(t, isWorkerUnreachable(fmt.Errorf("bare error with no code")))
}

// preflightOutcome runs `terminal shells` inside a spawn whose worker is
// workerID, and returns the error envelope that it printed, or nil.
// `terminal shells` is the smallest command that preflights its worker and
// then calls it, and "self" costs no list call, so the hub sees only the
// preflight.
func preflightOutcome(t *testing.T, hub *recordingHub, disp *shellsDispatcher, workerID string) (errEnvelope map[string]any) {
	t.Helper()
	startSpawnIPC(t, hub, disp)
	t.Setenv("LEAPMUX_CONTROL_WORKER_ID", workerID)
	o := runControl(t, "terminal", "shells")
	lines := o.lines()
	// Exactly one envelope: a second line would mean the command printed
	// a result and an error, or two errors.
	require.Len(t, lines, 1, "exactly one envelope: %s", o.Stdout)
	var env struct {
		Data  map[string]any `json:"data"`
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &env))
	return env.Error
}

// The worker preflight asks the hub's point lookup for the one id. It used to
// read every page of ListWorkers to test one id, which cost one round trip per
// 500 workers on nearly every command that an agent issues, and a worker past
// the page limit of the loop read as not_found.
func TestMaybePreflightWorker_AsksGetWorkerForTheOneID(t *testing.T) {
	disp := &shellsDispatcher{}
	// worker-A is the spawn's own worker, so the command dispatches locally
	// once the preflight finds it.
	hub := &recordingHub{workers: workerRows("worker-B", "worker-A", "worker-C")}

	errEnvelope := preflightOutcome(t, hub, disp, "worker-A")

	require.Nil(t, errEnvelope, "a worker that GetWorker answers must pass the preflight")
	assert.Equal(t, []string{leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure}, hub.called(), "the preflight is one GetWorker round trip")
	assert.Equal(t, []string{leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure}, disp.called())
}

// A worker that GetWorker does not find is refused as not_found before the
// command reaches any worker. The hub answers NotFound for an id that is not
// the caller's too, so the refusal says nothing about another account.
func TestMaybePreflightWorker_RefusesAWorkerThatGetWorkerDoesNotFind(t *testing.T) {
	disp := &shellsDispatcher{}
	hub := &recordingHub{workers: workerRows("worker-B")}

	errEnvelope := preflightOutcome(t, hub, disp, "worker-A")

	require.NotNil(t, errEnvelope)
	assert.Equal(t, "not_found", errEnvelope["code"])
	assert.Equal(t, "no such Worker: worker-A", errEnvelope["message"])
	assert.Equal(t, []string{leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure}, hub.called())
	assert.Empty(t, disp.called(), "a refused worker id must not reach the worker")
}

// A bearer that may not ask GetWorker gets a denial, and the preflight is
// advisory, so the command proceeds unvalidated. Both denial codes count:
// the interceptor can reject the procedure or the credential.
func TestMaybePreflightWorker_ToleratesADenial(t *testing.T) {
	for _, code := range []connect.Code{connect.CodePermissionDenied, connect.CodeUnauthenticated} {
		t.Run(code.String(), func(t *testing.T) {
			disp := &shellsDispatcher{}
			hub := &recordingHub{getWorkerErr: connect.NewError(code, "this bearer cannot read workers")}

			errEnvelope := preflightOutcome(t, hub, disp, "worker-A")

			require.Nil(t, errEnvelope, "a denied preflight must not fail the command")
			assert.Equal(t, []string{leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure}, disp.called(),
				"the command must reach the worker after a denied preflight")
		})
	}
}

// Any other failure of the lookup is reported with the code of the hub's
// answer, and the command stops before the worker. Treating it as a denial would downgrade
// the check to "unvalidated" without a word.
func TestMaybePreflightWorker_ReportsALookupThatFailed(t *testing.T) {
	for _, code := range []connect.Code{connect.CodeUnavailable, connect.CodeInternal, connect.CodeDeadlineExceeded} {
		t.Run(code.String(), func(t *testing.T) {
			disp := &shellsDispatcher{}
			hub := &recordingHub{getWorkerErr: connect.NewError(code, "the hub could not answer")}

			errEnvelope := preflightOutcome(t, hub, disp, "worker-A")

			require.NotNil(t, errEnvelope)
			assert.Equal(t, string(cli.FromError(connect.NewError(code, "x")).Code), errEnvelope["code"],
				"the failure keeps the code of the hub's answer")
			assert.Contains(t, errEnvelope["message"], "the hub could not answer")
			assert.Empty(t, disp.called(), "a failed preflight must not reach the worker")
		})
	}
}

// An empty worker id skips the preflight without a round trip: every caller
// treats --worker-id as optional and resolves the worker later.
func TestMaybePreflightWorker_SkipsAnEmptyWorkerID(t *testing.T) {
	hub := &recordingHub{}
	startSpawnIPC(t, hub, nil)
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)

	require.NoError(t, maybePreflightWorker(t.Context(), c, ""))
	assert.Empty(t, hub.called(), "a skipped preflight asks the hub nothing")
}
