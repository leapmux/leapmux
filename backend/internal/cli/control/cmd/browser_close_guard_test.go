package cmd

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// userControlsBrowserMessage is the refusal of a delegated close under user control.
const userControlsBrowserMessage = "the user controls this browser tab"

// browserCloseRefusingWorker answers both close inspections as the Worker
// does for an agent trying to close a user-controlled Browser tab. It returns FailedPrecondition for
// any request that names a BROWSER tab, and a clean inspection otherwise. It
// records every CloseTab, which a refused close must never reach.
type browserCloseRefusingWorker struct {
	mu     sync.Mutex
	closes int
}

func namesABrowserTab(tabs ...*leapmuxv1.TabIdent) bool {
	for _, tab := range tabs {
		if tab.GetTabType() == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			return true
		}
	}
	return false
}

func (w *browserCloseRefusingWorker) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure:
		var in leapmuxv1.InspectLastTabCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if namesABrowserTab(in.GetTab()) {
			_ = rw.SendError(int32(codes.FailedPrecondition), userControlsBrowserMessage)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.InspectLastTabCloseResponse{})
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		if namesABrowserTab(in.GetTabs()...) {
			_ = rw.SendError(int32(codes.FailedPrecondition), userControlsBrowserMessage)
			return
		}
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
		writeProtoResponse(rw, &leapmuxv1.CloseTabResponse{})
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
			case leapmuxv1connect.UserCRDTGetMaterializedProcedure:
				return &leapmuxv1.GetMaterializedResponse{State: state}, nil
			case leapmuxv1connect.UserCRDTSubmitOpsProcedure:
				mu.Lock()
				submitCount++
				mu.Unlock()
				return &leapmuxv1.SubmitOpsResponse{Results: []*leapmuxv1.BatchResult{{}}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{row}}, nil
			}
		}}
	})

	// tab close keeps its conversion of a Worker refusal: FailedPrecondition is
	// a conflict, which exits 1.
	f := runControl(t, "tab", "close", browserID).requireFailure(t, cli.CodeConflict)
	assert.Contains(t, f.Message, userControlsBrowserMessage)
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
		hub := &recordingHub{workers: workerRows("worker-A"), materialized: state}
		startSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "workspace", "delete", "ws-1", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.NotContains(t, hub.called(), leapmuxv1connect.UserCRDTSubmitOpsProcedure)
	})

	t.Run("tile close with its tabs", func(t *testing.T) {
		state := newStateBuilder().
			workspace("ws-1", "root").
			splitNode("root", "", "").
			leafNode("leaf-a", "root", "a").
			leafNode("leaf-b", "root", "b").
			tabOnWorker("br-tile", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
			st
		hub := &opCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), materialized: state}}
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
		hub := &opCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), materialized: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "tile", "remove-grid", "grid-b", "--with-tabs", "close", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.Empty(t, hub.submitted)
	})

	t.Run("window close", func(t *testing.T) {
		state := floatingWindowFixture()
		state.Tabs["br-window"] = newStateBuilder().tabOnWorker("br-window", "fw-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).st.Tabs["br-window"]
		hub := &opCaptureHub{recordingHub: &recordingHub{materialized: state}}
		startCustomSpawnIPC(t, hub, &browserCloseRefusingWorker{})

		f := runControl(t, "window", "close", "win-1234", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.Empty(t, hub.submitted)
	})

	t.Run("a set without a Browser tab closes under allow-busy", func(t *testing.T) {
		state := floatingWindowFixture()
		hub := &opCaptureHub{recordingHub: &recordingHub{materialized: state}}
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

// workspaceWithBrowserTabs is workspace ws-1 with an agent tab on worker-A
// and one Browser tab on each Worker of workers.
func workspaceWithBrowserTabs(workers ...string) *leapmuxv1.UserMaterialized {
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
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: func([]byte) (proto.Message, error) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, userControlsBrowserMessage)
			},
		}}
		hub := &recordingHub{workers: workerRows("worker-A", "worker-B"), materialized: workspaceWithBrowserTabs("worker-A", "worker-B")}
		startBrowserIPCWithSibling(t, hub, local, remote)

		f := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, userControlsBrowserMessage)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
		assert.Equal(t, [][]string{{fullTestID("br-worker-A")}}, askedTabs(t, local), "the agent tab is not a Browser tab, so the rule asks nothing about it")
		assert.Equal(t, [][]string{{fullTestID("br-worker-B")}}, askedTabs(t, remote))
	})

	t.Run("an unreachable Worker", func(t *testing.T) {
		local := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure: answerTabsClose,
		}}
		hub := &recordingHub{workers: workerRows("worker-A", "worker-B", "worker-C"), materialized: workspaceWithBrowserTabs("worker-A", "worker-C")}
		startBrowserIPCWithSibling(t, hub, local, &fakeBrowserWorker{})

		// recordingHub refuses DeleteWorkspace, so reaching it shows that the
		// guard let the delete through.
		runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, cli.CodePermissionDenied)
		assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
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
		hub := &recordingHub{workers: workerRows("worker-A"), materialized: workspaceWithBrowserTabs("worker-A")}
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
		hub := &recordingHub{workers: workerRows("worker-A"), materialized: state}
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
	state := floatingWindowFixture()
	state.Tabs["br-window"] = newStateBuilder().tabOnWorker("br-window", "fw-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).st.Tabs["br-window"]
	hub := &opCaptureHub{recordingHub: &recordingHub{materialized: state}}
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
func TestWorkspaceDelete_FailsUnderAllowBusyWhenTheCRDTDoesNotOpen(t *testing.T) {
	hub := &recordingHub{
		workers:      workerRows("worker-A"),
		materialized: workspaceWithBrowserTabs("worker-A"),
		onGetMaterialized: func(context.Context) ([]byte, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "the CRDT store is down")
		},
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, hub, w)

	f := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").Failure(t)
	assert.Contains(t, f.Message, "the CRDT store is down")
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	assert.Empty(t, w.methods(), "no Worker is asked about a tab that the CRDT did not list")
}
