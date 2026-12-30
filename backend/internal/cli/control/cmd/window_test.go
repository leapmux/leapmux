package cmd

import (
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

func startCustomSpawnIPC(t *testing.T, hub controlipc.HubClient, disp controlipc.LocalDispatcher) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses unix sockets; npipe variant exercised elsewhere")
	}
	clearRemoteEnv(t)

	router := &controlipc.Router{
		WorkerID:        "worker-A",
		UserID:          userid.MustNew("u-spawn"),
		Hub:             hub,
		LocalDispatcher: titleDispatcher{titles: newFakeTitles(nil), next: disp},
	}
	sockURL := shortIPCSocket(t)
	rawToken := controlipc.MintToken()
	srv, err := controlipc.Listen(controlipc.Options{
		SocketURL: sockURL,
		Token:     rawToken,
		TokenInfo: controlipc.TokenInfo{
			UserID:   userid.MustNew("u-spawn"),
			WorkerID: "worker-A",
			TabID:    "agent-1",
			TabType:  leapmuxv1.TabType_TAB_TYPE_AGENT,
		},
		Router: router,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })
	t.Setenv("LEAPMUX_CONTROL_SOCK", sockURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", rawToken)
}

func floatingWindowFixture() *leapmuxv1.LayoutStateSnapshot {
	return newStateBuilder().
		workspace("ws-1", "ws-root").
		leafNode("ws-root", "", "").
		splitNode("fw-root", "", "").
		leafNode("fw-a", "fw-root", "a").
		leafNode("fw-b", "fw-root", "b").
		tabOnWorker("tab-1", "fw-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		tabOnWorker("tab-2", "fw-b", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("tab-3", "fw-b", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		floatingWindow("win-1234", "ws-1", "fw-root", 100, 120, 640, 420, 1.0).
		st
}

func TestRunWindowClose_ClosesWindowAndProtectsCallingTab(t *testing.T) {
	t.Run("closes window and passes layout engine validation", func(t *testing.T) {
		state := floatingWindowFixture()
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, &closeDispatcher{})

		data := runControl(t, "window", "close", "win-1234", "--allow-busy").Data(t)
		assert.Equal(t, "win-1234", data["id"])
		assert.Equal(t, true, data["closed"])
		assert.Equal(t, float64(3), data["tabs_closed"])

		require.Len(t, hub.submitted, 1)
		cmds := hub.submitted[0]
		require.Len(t, cmds, 1)
		require.NotNil(t, cmds[0].GetCloseFloatingWindow())
		assert.Equal(t, "win-1234", cmds[0].GetCloseFloatingWindow().GetWindowId())

		next := validateCommandsAgainstSnapshot(t, state, cmds)
		assert.Nil(t, next.FloatingWindows["win-1234"])
		assert.Nil(t, next.Nodes["fw-root"])
		assert.Nil(t, next.Tabs["tab-1"])
		assert.Nil(t, next.Tabs["tab-2"])
		assert.Nil(t, next.Tabs["tab-3"])
	})

	t.Run("refuses when calling tab lives inside window", func(t *testing.T) {
		state := floatingWindowFixture()
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, &closeDispatcher{})
		t.Setenv("LEAPMUX_CONTROL_TAB_ID", "tab-2")

		f := runControl(t, "window", "close", "win-1234").requireFailure(t, cli.CodeSelfTargetRefused)
		assert.Contains(t, f.Message, "win-1234")
		assert.Empty(t, hub.submitted)

		data := runControl(t, "window", "close", "win-1234", "--allow-self", "--allow-busy").Data(t)
		assert.Equal(t, true, data["closed"])
		assert.Len(t, hub.submitted, 1)
	})
}

func TestRunWindowMutations_ReportActualLiveTabCount(t *testing.T) {
	state := floatingWindowFixture()
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, nil)

	moved := runControl(t, "window", "move", "win-1234", "--x", "250").Data(t)
	assert.Equal(t, float64(3), moved["tabs"])
	assert.Equal(t, float64(250), moved["x"])

	resized := runControl(t, "window", "resize", "win-1234", "--width", "800").Data(t)
	assert.Equal(t, float64(3), resized["tabs"])
	assert.Equal(t, float64(800), resized["width"])

	opacity := runControl(t, "window", "set-opacity", "win-1234", "0.75").Data(t)
	assert.Equal(t, float64(3), opacity["tabs"])
	assert.Equal(t, float64(0.75), opacity["opacity"])
}

func TestRunWindowCommands_RejectMissingExplicitWorkspace(t *testing.T) {
	hub := &strictWorkspaceHub{
		recordingHub:       &recordingHub{layout: floatingWindowFixture()},
		existingWorkspaces: map[string]bool{"ws-1": true},
	}
	startCustomSpawnIPC(t, hub, nil)

	runControl(t, "window", "list", "id:missing-ws").requireFailure(t, cli.CodeNotFound)
	runControl(t, "window", "create", "id:missing-ws").requireFailure(t, cli.CodeNotFound)
	runControl(t, "window", "move", "win-1234", "--workspace", "id:missing-ws").requireFailure(t, cli.CodeNotFound)
	assert.Empty(t, hub.submitted, "missing workspace must prevent layout submission")
}

func TestResolveFloatingWindow_DeterministicOrderAndHandleNormalization(t *testing.T) {
	t.Parallel()
	state := indexLayoutSnapshot(&leapmuxv1.LayoutStateSnapshot{
		FloatingWindows: []*leapmuxv1.LayoutFloatingWindowRecord{
			{WindowId: "wxyz-c"},
			{WindowId: "wxyz-a"},
			{WindowId: "wxyz-b"},
			{WindowId: "uniq-1"},
			{WindowId: "w1"},
		},
	})

	_, err := resolveFloatingWindow(state, "")
	require.Error(t, err)
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

	_, err = resolveFloatingWindow(state, "id:   ")
	require.Error(t, err)
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

	fw, err := resolveFloatingWindow(state, "id:uniq-1")
	require.NoError(t, err)
	assert.Equal(t, "uniq-1", fw.GetWindowId())

	fw, err = resolveFloatingWindow(state, "id:w1")
	require.NoError(t, err)
	assert.Equal(t, "w1", fw.GetWindowId())

	fw, err = resolveFloatingWindow(state, "uniq")
	require.NoError(t, err)
	assert.Equal(t, "uniq-1", fw.GetWindowId())

	fw, err = resolveFloatingWindow(state, "id:uniq")
	require.NoError(t, err)
	assert.Equal(t, "uniq-1", fw.GetWindowId())

	_, err = resolveFloatingWindow(state, "id:uni")
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)

	_, err = resolveFloatingWindow(state, "id:wxyz")
	require.Error(t, err)
	ambig := cli.FromError(err)
	assert.Equal(t, cli.CodeAmbiguousTarget, ambig.Code)
	require.Len(t, ambig.Candidates, 3)
	assert.Equal(t, []string{"wxyz-a", "wxyz-b", "wxyz-c"}, []string{
		ambig.Candidates[0].ID,
		ambig.Candidates[1].ID,
		ambig.Candidates[2].ID,
	})

	_, err = resolveFloatingWindow(state, "missing-1")
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)

	for range 10 {
		_, err := resolveFloatingWindow(state, "wxyz")
		require.Error(t, err)
		cliErr := cli.FromError(err)
		assert.Equal(t, cli.CodeAmbiguousTarget, cliErr.Code)
		require.Len(t, cliErr.Candidates, 3)
		assert.Equal(t, []string{"wxyz-a", "wxyz-b", "wxyz-c"}, []string{
			cliErr.Candidates[0].ID,
			cliErr.Candidates[1].ID,
			cliErr.Candidates[2].ID,
		})
	}
}

type recordingBusyWorker struct {
	mu            sync.Mutex
	queriedAgents []string
}

func (w *recordingBusyWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var in leapmuxv1.ListAgentsRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		w.queriedAgents = append(w.queriedAgents, in.GetTabIds()...)
		w.mu.Unlock()
		agents := make([]*leapmuxv1.AgentInfo, 0, len(in.GetTabIds()))
		for _, id := range in.GetTabIds() {
			agents = append(agents, &leapmuxv1.AgentInfo{
				Id:            id,
				ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
			})
		}
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: agents})
		return
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		writeProtoResponse(rw, &leapmuxv1.InspectTabsCloseResponse{})
		return
	}
	_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
}

func TestRunWindowClose_DeterministicTabOrderForBusyGuard(t *testing.T) {
	state := newStateBuilder().
		workspace("ws-1", "ws-root").
		leafNode("ws-root", "", "").
		leafNode("fw-root", "", "").
		tabOnWorker("ag-c", "fw-root", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("ag-a", "fw-root", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("ag-b", "fw-root", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		floatingWindow("win-busy", "ws-1", "fw-root", 100, 100, 640, 420, 1.0).
		st

	for range 5 {
		w := &recordingBusyWorker{}
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, w)

		runControl(t, "window", "close", "win-busy").requireFailure(t, cli.CodeTabBusyRefused)
		assert.Equal(t, []string{"ag-a", "ag-b", "ag-c"}, w.queriedAgents)
		assert.Empty(t, hub.submitted)
	}
}

func TestRunWindowClose_DirtyWorktreeGuard(t *testing.T) {
	state := floatingWindowFixture()
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	disp := &deleteGuardDispatcher{dirtyWorktree: true}
	startCustomSpawnIPC(t, hub, disp)

	f := runControl(t, "window", "close", "win-1234").requireFailure(t, cli.CodeTabBusyRefused)
	assert.Contains(t, f.Message, "uncommitted changes")
	assert.Empty(t, hub.submitted)

	data := runControl(t, "window", "close", "win-1234", "--allow-busy").Data(t)
	assert.Equal(t, true, data["closed"])
	assert.Len(t, hub.submitted, 1)
}

func TestRunWindowClose_DoesNotProbeAnOfflineArtifactWorker(t *testing.T) {
	state := floatingWindowFixture()
	state.Tabs = append(state.Tabs, &leapmuxv1.LayoutTabRecord{
		Tab:         &leapmuxv1.TabIdent{TabId: "artifact", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
		WorkspaceId: "ws-1",
		TileId:      "fw-a",
		Position:    "z",
		WorkerId:    "offline-worker",
	})
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, &closeDispatcher{})

	data := runControl(t, "window", "close", "win-1234").Data(t)
	require.Equal(t, float64(4), data["tabs_closed"])
	require.Len(t, hub.submitted, 1)
	next := validateCommandsAgainstSnapshot(t, state, hub.submitted[0])
	for _, id := range []string{"artifact", "tab-1", "tab-2", "tab-3"} {
		require.Nil(t, next.Tabs[id], id)
	}
	require.Nil(t, next.FloatingWindows["win-1234"])
}

func TestRunWindowList_CountsSubtreeTabsAndFiltersWorkspace(t *testing.T) {
	state := floatingWindowFixture()
	state.Workspaces = append(state.Workspaces, &leapmuxv1.WorkspaceLayoutSummary{WorkspaceId: "ws-2", RootNodeId: "ws2-root"})
	state.Nodes = append(state.Nodes,
		&leapmuxv1.LayoutNodeRecord{NodeId: "ws2-root", WorkspaceId: "ws-2", Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
		&leapmuxv1.LayoutNodeRecord{NodeId: "fw2-root", WorkspaceId: "ws-2", Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF},
	)
	state.FloatingWindows = append(state.FloatingWindows, &leapmuxv1.LayoutFloatingWindowRecord{
		WindowId:    "win-2222",
		WorkspaceId: "ws-2",
		RootNodeId:  "fw2-root",
	})
	hub := &strictWorkspaceHub{
		recordingHub:       &recordingHub{layout: state},
		existingWorkspaces: map[string]bool{"ws-1": true, "ws-2": true},
	}
	startCustomSpawnIPC(t, hub, nil)

	all := runControl(t, "window", "list").Data(t)
	allWins := all["windows"].([]any)
	require.Len(t, allWins, 2)
	assert.Equal(t, "win-1234", allWins[0].(map[string]any)["id"])
	assert.Equal(t, float64(3), allWins[0].(map[string]any)["tabs"])
	assert.Equal(t, "win-2222", allWins[1].(map[string]any)["id"])
	assert.Equal(t, float64(0), allWins[1].(map[string]any)["tabs"])

	scoped := runControl(t, "window", "list", "id:ws-1").Data(t)
	scopedWins := scoped["windows"].([]any)
	require.Len(t, scopedWins, 1)
	assert.Equal(t, "win-1234", scopedWins[0].(map[string]any)["id"])
}

func TestRunWindowClose_BlocksPinnedTabsBeforeWorkerProbes(t *testing.T) {
	state := floatingWindowFixture()
	state.Tabs[0].Pinned = true
	worker := &recordingBusyWorker{}
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	startCustomSpawnIPC(t, hub, worker)

	f := runControl(t, "window", "close", "win-1234").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, "tab-1")
	assert.Empty(t, hub.submitted)
	assert.Empty(t, worker.queriedAgents)
}
