package cmd

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// userControlsBrowserMessage is the refusal of a delegated close under user control.
const userControlsBrowserMessage = "the user controls this browser tab"

func committedLayoutCommandsResponse(body []byte, rev uint64) (*leapmuxv1.ExecuteLayoutCommandsResponse, error) {
	var req leapmuxv1.ExecuteLayoutCommandsRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	results := make([]*leapmuxv1.LayoutCommandResult, len(req.GetCommands()))
	for i, env := range req.GetCommands() {
		results[i] = &leapmuxv1.LayoutCommandResult{
			ClientSeq:      env.GetClientSeq(),
			IdempotencyKey: env.GetIdempotencyKey(),
			Outcome:        &leapmuxv1.LayoutCommandResult_Committed{Committed: &leapmuxv1.LayoutCommandCommitted{Rev: rev}},
		}
	}
	return &leapmuxv1.ExecuteLayoutCommandsResponse{Rev: rev, Results: results}, nil
}

// browserCloseRefusingWorker answers both close inspections as the Worker
// does for an agent trying to close a user-controlled Browser tab. It returns FailedPrecondition for
// any request that includes a BROWSER tab, and a clean inspection otherwise. It
// records every CloseTab, which a refused close must never reach.
type browserCloseRefusingWorker struct {
	mu     sync.Mutex
	closes int
	feed   closeOutcomeFeed
}

func (w *browserCloseRefusingWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure:
		w.feed.serve(ctx, rw)
		return
	case leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure:
		var in leapmuxv1.CheckBrowserCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if len(in.GetTabIds()) > 0 {
			_ = rw.SendErrorWithDetails(int32(codes.FailedPrecondition), userControlsBrowserMessage, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.CheckBrowserCloseResponse{})
	case leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure:
		writeProtoResponse(rw, &leapmuxv1.InspectLastTabCloseResponse{})
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		items := make([]*leapmuxv1.TabCloseInspection, 0, len(in.GetTabs()))
		for _, tab := range in.GetTabs() {
			items = append(items, &leapmuxv1.TabCloseInspection{Tab: tab, GitState: &leapmuxv1.BranchGitState{}})
		}
		writeProtoResponse(rw, &leapmuxv1.InspectTabsCloseResponse{Items: items})
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{})
	case leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure:
		writeProtoResponse(rw, &leapmuxv1.InspectTerminalProcessesResponse{})
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		w.mu.Lock()
		w.closes++
		w.mu.Unlock()
		w.feed.answer(rw, req.GetPayload(), &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED})
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func (w *browserCloseRefusingWorker) closeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closes
}

// TestTabClose_StopsBeforeTheTombstoneWhenTheWorkerRefusesABrowserClose
// covers `leapmux tab close` of a Browser tab whose close the Worker's
// inspection refuses: the CLI prints the Worker's message and submits no CRDT
// op, so the Hub never removes the tab.
func TestTabClose_StopsBeforeTheTombstoneWhenTheWorkerRefusesABrowserClose(t *testing.T) {
	browserID := fullTestID("browser-foreign")
	row := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: browserID}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker(browserID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
		st
	var (
		mu          sync.Mutex
		submitCount int
	)
	w := &browserCloseRefusingWorker{}
	startSpawnIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				if req.GetTabId() != browserID {
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				}
				return &leapmuxv1.LocateTabResponse{Tab: row}, nil
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				mu.Lock()
				submitCount++
				mu.Unlock()
				return committedLayoutCommandsResponse(body, 1)
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{row}}, nil
			}
		}}
	})

	// tab close keeps its conversion of a Worker refusal: FailedPrecondition is
	// a conflict, which exits 1, even when --worktree keep is passed.
	for _, args := range [][]string{
		{"tab", "close", browserID},
		{"tab", "close", browserID, "--worktree", "keep"},
	} {
		f := runControl(t, args...).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
	}
	mu.Lock()
	assert.Zero(t, submitCount, "a refused inspection submits no tombstone")
	mu.Unlock()
	assert.Zero(t, w.closeCount())
}

// TestBulkCloses_RunTheBrowserRuleEvenWithAllowBusy covers every bulk close:
// --allow-busy overrides the busy and dirty checks only, so a Browser tab of
// under user control still stops the close before any CRDT op or Hub delete.
func TestBulkCloses_RunTheBrowserRuleEvenWithAllowBusy(t *testing.T) {
	t.Run("workspace delete", func(t *testing.T) {
		rootID := fullTestID("root-ws")
		state := newStateBuilder().
			workspace("ws-1", rootID).
			leafNode(rootID, "", "a0").
			tabOnWorker(fullTestID("br-guard"), rootID, "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
		startSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "workspace", "delete", "ws-1", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	})

	t.Run("tile close with its tabs", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			leafNode("leaf-b", "root", "b").
			tabOnWorker("br-tile", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "tile", "close", "leaf-a", "--with-tabs", "close", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.Empty(t, hub.submitted)
	})

	t.Run("tile remove-grid", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			gridNode("grid-b", "root", "b").
			leafNode("cell-00", "grid-b", "0,0").
			tabOnWorker("br-grid", "cell-00", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "tile", "remove-grid", "grid-b", "--with-tabs", "close", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.Empty(t, hub.submitted)
	})

	t.Run("window close", func(t *testing.T) {
		state := (&stateBuilder{st: floatingWindowFixture()}).
			tabOnWorker("br-window", "fw-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "window", "close", "win-1234", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.Empty(t, hub.submitted)
	})

	t.Run("a set without a Browser tab closes under allow-busy", func(t *testing.T) {
		state := floatingWindowFixture()
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		data := runControl(t, "window", "close", "win-1234", "--allow-busy").Data(t)
		assert.Equal(t, true, data["closed"])
	})
}

// answerTabsClose makes a fake Worker answer InspectTabsClose with a clean
// inspection of each tab that the request lists.
func answerTabsClose(payload []byte) (proto.Message, error) {
	var in leapmuxv1.InspectTabsCloseRequest
	if err := proto.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	items := make([]*leapmuxv1.TabCloseInspection, 0, len(in.GetTabs()))
	for _, tab := range in.GetTabs() {
		items = append(items, &leapmuxv1.TabCloseInspection{Tab: tab, GitState: &leapmuxv1.BranchGitState{}})
	}
	return &leapmuxv1.InspectTabsCloseResponse{Items: items}, nil
}

// askedTabs returns the tab ids of each InspectTabsClose request that w
// received, in order.
func askedTabs(t *testing.T, w *fakeBrowserWorker) [][]string {
	t.Helper()
	var out [][]string
	for _, call := range w.recorded(leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure) {
		req := decodeCall(t, call, &leapmuxv1.InspectTabsCloseRequest{}).(*leapmuxv1.InspectTabsCloseRequest)
		var ids []string
		for _, tab := range req.GetTabs() {
			ids = append(ids, tab.GetTabId())
		}
		out = append(out, ids)
	}
	return out
}

// checkedBrowserTabs returns the tab ids of each CheckBrowserClose request that
// w received, in order.
func checkedBrowserTabs(t *testing.T, w *fakeBrowserWorker) [][]string {
	t.Helper()
	var out [][]string
	for _, call := range w.recorded(leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure) {
		req := decodeCall(t, call, &leapmuxv1.CheckBrowserCloseRequest{}).(*leapmuxv1.CheckBrowserCloseRequest)
		out = append(out, append([]string(nil), req.GetTabIds()...))
	}
	return out
}

// workspaceWithBrowserTabs is workspace ws-1 with an agent tab on worker-A
// and one Browser tab on each Worker of workers.
func workspaceWithBrowserTabs(workers ...string) *leapmuxv1.LayoutStateSnapshot {
	rootID := fullTestID("root-ws")
	b := newStateBuilder().
		workspace("ws-1", rootID).
		leafNode(rootID, "", "a0").
		tabOnWorker(fullTestID("agent-ws"), rootID, "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT)
	for _, worker := range workers {
		b = b.tabOnWorker(fullTestID("br-"+worker), rootID, worker, leapmuxv1.TabType_TAB_TYPE_BROWSER)
	}
	return b.st
}

// The Browser rule asks each Worker about its own Browser tabs only, and a
// refusal of any one Worker stops the whole close. A Worker that the relay
// cannot reach raises no objection.
func TestBulkCloses_AskEachWorkerAboutItsBrowserTabs(t *testing.T) {
	t.Run("one Worker refuses", func(t *testing.T) {
		local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: answerTabsClose,
		}}
		remote := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure: func([]byte) (proto.Message, error) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, userControlsBrowserMessage)
			},
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: answerTabsClose,
		}}
		hub := &recordingHub{workers: workerRows("worker-A", "worker-B"), layout: workspaceWithBrowserTabs("worker-A", "worker-B")}
		startBrowserIPCWithSibling(t, hub, local, remote)

		f := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.Equal(t, [][]string{{fullTestID("br-worker-A")}}, checkedBrowserTabs(t, local))
		assert.Equal(t, [][]string{{fullTestID("br-worker-B")}}, checkedBrowserTabs(t, remote))
		localAsked := askedTabs(t, local)
		assert.Len(t, localAsked, 1, "each Worker is inspected once per bulk close")
		assert.ElementsMatch(t, []string{fullTestID("agent-ws"), fullTestID("br-worker-A")}, localAsked[0])
		assert.Equal(t, [][]string{{fullTestID("br-worker-B")}}, askedTabs(t, remote))
	})

	t.Run("an unreachable Worker", func(t *testing.T) {
		local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: answerTabsClose,
		}}
		hub := &recordingHub{workers: workerRows("worker-A", "worker-B", "worker-C"), layout: workspaceWithBrowserTabs("worker-A", "worker-C")}
		startBrowserIPCWithSibling(t, hub, local, &fakeBrowserWorker{})

		// recordingHub refuses DeleteWorkspace, so reaching it shows that the
		// guard let the delete through.
		runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.Len(t, askedTabs(t, local), 1, "local Worker is inspected only once even when the guard succeeds")
	})
}

// A failure of the Browser question that is not a refusal raises no objection
// of its own: --allow-busy lets the close through, and without it the dirty
// probe fails closed with the hint to pass --allow-busy.
func TestBulkCloses_LeaveAFailedBrowserQuestionToAllowBusy(t *testing.T) {
	failing := func() *fakeBrowserWorker {
		return &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: func([]byte) (proto.Message, error) {
				return nil, connect.NewError(connect.CodeInternal, "the git probe crashed")
			},
		}}
	}

	t.Run("with --allow-busy", func(t *testing.T) {
		hub := &recordingHub{workers: workerRows("worker-A"), layout: workspaceWithBrowserTabs("worker-A")}
		startBrowserIPC(t, hub, failing())
		runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("without --allow-busy", func(t *testing.T) {
		// Only a Browser tab, so the dirty probe is the one probe that fails:
		// a viewer tab needs no busy probe.
		rootID := fullTestID("root-ws")
		state := newStateBuilder().
			workspace("ws-1", rootID).
			leafNode(rootID, "", "a0").
			tabOnWorker(fullTestID("br-worker-A"), rootID, "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
		w := failing()
		startBrowserIPC(t, hub, w)
		f := runControl(t, "workspace", "delete", "ws-1", "--allow-self").Failure(t)
		assert.Contains(t, f.Message, "the git probe crashed")
		assert.Contains(t, f.Hints, "pass --allow-busy to close even if activity cannot be verified")
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})
}

// Without --allow-busy, the Browser rule still runs first: its refusal is the
// Worker's own, with no hint to pass --allow-busy, which cannot override it.
func TestBulkCloses_RunTheBrowserRuleBeforeTheBusyProbes(t *testing.T) {
	state := (&stateBuilder{st: floatingWindowFixture()}).
		tabOnWorker("br-window", "fw-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
		st
	hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state}}
	w := &browserCloseRefusingWorker{}
	startCustomSpawnIPC(t, hub, w)

	f := runControl(t, "window", "close", "win-1234").requireFailure(t, cli.CodeConflict)
	assert.Equal(t, userControlsBrowserMessage, f.Message)
	assert.NotContains(t, f.Hints, "pass --allow-busy to close even if activity cannot be verified")
	assert.Empty(t, hub.submitted)
	assert.Zero(t, w.closeCount())
}

// The Browser rule needs the CRDT even under --allow-busy, so a delete whose
// CRDT does not open fails before the hub deletes anything.
func TestWorkspaceDelete_FailsUnderAllowBusyWhenTheLayoutDoesNotOpen(t *testing.T) {
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout:  workspaceWithBrowserTabs("worker-A"),
		onGetLayoutSnapshot: func(context.Context) ([]byte, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "the layout store is down")
		},
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, hub, w)

	f := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").Failure(t)
	assert.Contains(t, f.Message, "the layout store is down")
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	assert.Empty(t, w.methods(), "no Worker is asked about a tab that the layout did not list")
}

// Under --worktree keep, closing a Browser tab calls CheckBrowserClose under
// SCOPE_BROWSER_WRITE and does not call WorkerGitService.InspectTabsClose, so
// SCOPE_GIT_READ is not required. Omitting --worktree keep still calls
// InspectTabsClose after CheckBrowserClose.
func TestTabClose_BrowserKeepDoesNotRequireGitReadScope(t *testing.T) {
	t.Run("worktree keep skips InspectTabsClose and succeeds without git:read", func(t *testing.T) {
		env := startBrowserCloseEnv(t, nil)
		env.worker.setAnswer(leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_GIT_READ))
		})
		env.worker.setAnswer(leapmuxv1connect.WorkerTabServiceCloseTabProcedure, func([]byte) (proto.Message, error) {
			return &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED}, nil
		})
		data := runControl(t, "tab", "close", testBrowserTabID, "--worktree", "keep").Data(t)
		assert.Equal(t, testBrowserTabID, data["id"])
		assert.Equal(t, "ok", data["status"])
		assert.NotContains(t, data, "inspect_hint")
		assert.Equal(t, []string{"CheckBrowserClose", "ExecuteLayoutCommands", "CloseTab"}, env.closeSteps())
	})

	t.Run("worktree keep still refuses before tombstone on browser:write denial", func(t *testing.T) {
		env := startBrowserCloseEnv(t, func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_WRITE))
		})
		f := runControl(t, "tab", "close", testBrowserTabID, "--worktree", "keep").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, f.Message, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_WRITE))
		assert.Equal(t, []string{"CheckBrowserClose"}, env.closeSteps())
	})

	t.Run("default worktree still refuses on git:read denial after CheckBrowserClose", func(t *testing.T) {
		env := startBrowserCloseEnv(t, nil)
		env.worker.setAnswer(leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_GIT_READ))
		})
		f := runControl(t, "tab", "close", testBrowserTabID).requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, f.Message, authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_GIT_READ))
		assert.Equal(t, []string{"CheckBrowserClose", "InspectTabsClose"}, env.closeSteps())
	})
}

// A PermissionDenied refusal from CheckBrowserClose on a Browser tab cannot be
// overridden by --allow-busy in a bulk close.
func TestBulkCloses_RefusePermissionDeniedEvenWithAllowBusy(t *testing.T) {
	denial := authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, denial)
		},
	}}
	hub := &recordingHub{workers: workerRows("worker-A"), layout: workspaceWithBrowserTabs("worker-A")}
	startBrowserIPC(t, hub, w)

	f := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, f.Message, denial)
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
}

func TestTabClose_BrowserKeepStopsBeforeTombstoneWhenCheckBrowserCloseRefuses(t *testing.T) {
	env := startBrowserCloseEnv(t, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, userControlsBrowserMessage)
	})

	f := runControl(t, "tab", "close", testBrowserTabID, "--worktree", "keep").requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, userControlsBrowserMessage)
	assert.Equal(t, []string{"CheckBrowserClose"}, env.closeSteps(), "refused CheckBrowserClose must stop before ExecuteLayoutCommands")
}

func TestWorkspaceDelete_AllowsArchivedBrowserTabUnderAllowBusy(t *testing.T) {
	archivedErr := func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code:    int32(codes.FailedPrecondition),
			Message: "browser tab belongs to an archived workspace",
			Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
			Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED,
		}
	}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure: archivedErr,
	}}
	hub := &recordingHub{workers: workerRows("worker-A"), layout: workspaceWithBrowserTabs("worker-A")}
	startBrowserIPC(t, hub, w)

	// recordingHub refuses DeleteWorkspace with PermissionDenied, proving the
	// guard allowed workspace delete to proceed past the archived-browser error.
	runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
}

func TestBulkCloses_DoNotTreatGitReadDenialAsFatalBrowserRefusal(t *testing.T) {
	gitReadDenial := authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_GIT_READ)

	t.Run("workspace delete under allow-busy proceeds past git:read denial", func(t *testing.T) {
		w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: func([]byte) (proto.Message, error) {
				return nil, connect.NewError(connect.CodePermissionDenied, gitReadDenial)
			},
		}}
		hub := &recordingHub{workers: workerRows("worker-A"), layout: workspaceWithBrowserTabs("worker-A")}
		startBrowserIPC(t, hub, w)

		runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("multi-tab close with worktree keep proceeds past git:read denial", func(t *testing.T) {
		b1 := fullTestID("br-multi-1")
		b2 := fullTestID("br-multi-2")
		rows := []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: b1}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: b2}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
		}
		state := newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tabOnWorker(b1, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			tabOnWorker(b2, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: func([]byte) (proto.Message, error) {
				return nil, connect.NewError(connect.CodePermissionDenied, gitReadDenial)
			},
			leapmuxv1connect.WorkerTabServiceCloseTabProcedure: func([]byte) (proto.Message, error) {
				return &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED}, nil
			},
		}}
		startBrowserIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
			r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
				switch method {
				case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
					var req leapmuxv1.LocateTabRequest
					if err := proto.Unmarshal(body, &req); err != nil {
						return nil, err
					}
					for _, row := range rows {
						if row.GetTab().GetTabId() == req.GetTabId() {
							return &leapmuxv1.LocateTabResponse{Tab: row}, nil
						}
					}
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
					return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
				case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
					return committedLayoutCommandsResponse(body, 1)
				default:
					return &leapmuxv1.ListTabsResponse{Tabs: rows}, nil
				}
			}}
		})

		data := runControl(t, "tab", "close", b1, b2, "--worktree", "keep").Data(t)
		closed, ok := data["closed"].([]any)
		assert.True(t, ok)
		assert.Len(t, closed, 2)
	})
}
