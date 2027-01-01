package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

type childCloseWorker struct {
	mu                   sync.Mutex
	agents               []*leapmuxv1.AgentInfo
	closedTabs           []string
	closeReqs            []*leapmuxv1.CloseTabRequest
	listDescendantsCalls int
	lineageOnlyCalls     int
	inspectResp          *leapmuxv1.InspectLastTabCloseResponse
	inspectLastCalls     int
	inspectBatchResp     *leapmuxv1.InspectTabsCloseResponse
	// One reply per read, consumed in order. A read after the queue is empty
	// takes `inspectBatchResp`.
	inspectBatchQueue []*leapmuxv1.InspectTabsCloseResponse
	inspectBatchReqs  []*leapmuxv1.InspectTabsCloseRequest
	closeResp         *leapmuxv1.TabCloseOutcome
	// feed streams the outcome of each CloseTab, as the Worker's private
	// events do.
	feed            closeOutcomeFeed
	privateReqs     []*leapmuxv1.WatchWorkerPrivateEventsRequest
	pushRequests    []*leapmuxv1.PushBranchRequest
	pushResp        *leapmuxv1.PushBranchResponse
	preparePushReqs []*leapmuxv1.PrepareReviewedPushRequest
	preparePushResp *leapmuxv1.PrepareReviewedPushResponse
	removeReqs      []*leapmuxv1.RemoveReviewedWorktreeRequest
	removeResp      *leapmuxv1.RemoveReviewedWorktreeResponse
	beforePushReply func()
}

func (w *childCloseWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch req.GetMethod() {
	case leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure:
		var in leapmuxv1.WatchWorkerPrivateEventsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.privateReqs = append(w.privateReqs, &in)
		w.mu.Unlock()
		w.feed.serve(ctx, rw)
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		var in leapmuxv1.ListAgentsRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		var out []*leapmuxv1.AgentInfo
		if in.GetIncludeDescendants() {
			w.listDescendantsCalls++
			if in.GetLineageOnly() {
				w.lineageOnlyCalls++
			}
			out = append(out, w.agents...)
		} else {
			want := make(map[string]struct{}, len(in.GetTabIds()))
			for _, id := range in.GetTabIds() {
				want[id] = struct{}{}
			}
			for _, a := range w.agents {
				if len(want) == 0 {
					out = append(out, a)
					continue
				}
				if _, ok := want[a.GetId()]; ok {
					out = append(out, a)
				}
			}
		}
		w.mu.Unlock()
		writeProtoResponse(rw, &leapmuxv1.ListAgentsResponse{Agents: out})
	case leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure:
		w.mu.Lock()
		w.inspectLastCalls++
		resp := w.inspectResp
		w.mu.Unlock()
		if resp == nil {
			resp = &leapmuxv1.InspectLastTabCloseResponse{}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var in leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.inspectBatchReqs = append(w.inspectBatchReqs, &in)
		resp, legacy := w.inspectBatchResp, w.inspectResp
		if len(w.inspectBatchQueue) > 0 {
			resp = w.inspectBatchQueue[0]
			w.inspectBatchQueue = w.inspectBatchQueue[1:]
		}
		w.mu.Unlock()
		if resp == nil {
			resp = singleCheckoutInspectionFixture(legacy, in.GetTabs(), in.GetPrepareCheckoutActions())
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure:
		writeProtoResponse(rw, &leapmuxv1.InspectTerminalProcessesResponse{})
	case leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure:
		var in leapmuxv1.PrepareReviewedPushRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.preparePushReqs = append(w.preparePushReqs, &in)
		resp := w.preparePushResp
		w.mu.Unlock()
		if resp == nil {
			resp = &leapmuxv1.PrepareReviewedPushResponse{Push: &leapmuxv1.TabCloseReviewedPush{
				SelectionId: "sel-push-" + in.GetCheckoutPath(), WorkingDir: in.GetWorkingDir(),
			}}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServicePushBranchProcedure:
		var in leapmuxv1.PushBranchRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		w.pushRequests = append(w.pushRequests, &in)
		beforeReply := w.beforePushReply
		resp := w.pushResp
		w.mu.Unlock()
		if beforeReply != nil {
			beforeReply()
		}
		if resp == nil {
			resp = &leapmuxv1.PushBranchResponse{ReviewedOutcome: leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_CONFIRMED}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure:
		var in leapmuxv1.RemoveReviewedWorktreeRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = rw.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		w.mu.Lock()
		w.removeReqs = append(w.removeReqs, &in)
		resp := w.removeResp
		w.mu.Unlock()
		if resp == nil {
			resp = &leapmuxv1.RemoveReviewedWorktreeResponse{Outcome: leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED}
		}
		writeProtoResponse(rw, resp)
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		var in leapmuxv1.CloseTabRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		w.mu.Lock()
		w.closedTabs = append(w.closedTabs, in.GetTab().GetTabId())
		w.closeReqs = append(w.closeReqs, &in)
		outcome := w.closeResp
		w.mu.Unlock()
		if outcome == nil {
			outcome = &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED}
		}
		w.feed.answer(rw, req.GetPayload(), outcome)
	default:
		_ = rw.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func singleCheckoutInspectionFixture(legacy *leapmuxv1.InspectLastTabCloseResponse, tabs []*leapmuxv1.TabIdent, prepare bool) *leapmuxv1.InspectTabsCloseResponse {
	response := &leapmuxv1.InspectTabsCloseResponse{}
	for _, tab := range tabs {
		workingDir := legacy.GetWorkingDir()
		if workingDir == "" {
			workingDir = legacy.GetWorktreePath()
		}
		response.Items = append(response.Items, &leapmuxv1.TabCloseInspection{Tab: tab, WorkingDir: workingDir})
	}
	if legacy.GetShouldPrompt() {
		path := legacy.GetWorkingDir()
		if legacy.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE {
			path = legacy.GetWorktreePath()
		}
		checkout := &leapmuxv1.TabCloseCheckoutReview{
			Tabs: tabs, Target: legacy.GetTarget(), CheckoutPath: path, BranchName: legacy.GetBranchName(),
			GitState: legacy.GetGitState(), WorktreeRemovalVerdict: legacy.GetWorktreeRemovalVerdict(),
			Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
		}
		if prepare {
			if legacy.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE && legacy.GetWorktreeRemovalVerdict().GetBlockedReason() == "" {
				checkout.RemovalSelectionId = "sel-remove-" + path
			}
			if legacy.GetGitState().GetCanPush() {
				checkout.PushWorkingDir = path
			}
		}
		response.Checkouts = []*leapmuxv1.TabCloseCheckoutReview{checkout}
	}
	return response
}

func (w *childCloseWorker) recordedRemoveReqs() []*leapmuxv1.RemoveReviewedWorktreeRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.RemoveReviewedWorktreeRequest(nil), w.removeReqs...)
}

func (w *childCloseWorker) closed() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.closedTabs...)
}

func (w *childCloseWorker) recordedCloseReqs() []*leapmuxv1.CloseTabRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.CloseTabRequest(nil), w.closeReqs...)
}

func (w *childCloseWorker) descendantsCalls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.listDescendantsCalls
}

func (w *childCloseWorker) reviewedTabs() [][]*leapmuxv1.TabIdent {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([][]*leapmuxv1.TabIdent, 0, len(w.inspectBatchReqs))
	for _, req := range w.inspectBatchReqs {
		out = append(out, req.GetTabs())
	}
	return out
}

func (w *childCloseWorker) recordedPushes() []*leapmuxv1.PushBranchRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.PushBranchRequest(nil), w.pushRequests...)
}

func (w *childCloseWorker) recordedPrivateReqs() []*leapmuxv1.WatchWorkerPrivateEventsRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*leapmuxv1.WatchWorkerPrivateEventsRequest(nil), w.privateReqs...)
}

func (b *stateBuilder) nativeTabOnWorker(tabID, rootID, tileID, workerID string) *stateBuilder {
	b.tabOnWorker(tabID, tileID, workerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	b.tabRecord(tabID).NativeRootAgentId = rootID
	return b
}

func TestFreezeTabCloseIncludesOrdinaryChildrenAcrossWorkers(t *testing.T) {
	t.Parallel()
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	const terminal = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	const file = leapmuxv1.TabType_TAB_TYPE_FILE
	parent := layoutTabRef{TabType: terminal, TabID: "parent"}
	child := layoutTabRef{TabType: agent, TabID: "child"}
	grandchild := layoutTabRef{TabType: file, TabID: "grandchild"}
	transcript := layoutTabRef{TabType: agent, TabID: "transcript"}
	for _, tc := range []struct {
		name     string
		selected []layoutTabRef
		ordinary []layoutTabRef
	}{
		{"parent before grandchild", []layoutTabRef{parent, grandchild}, []layoutTabRef{parent, child, grandchild}},
		{"grandchild before parent", []layoutTabRef{grandchild, parent}, []layoutTabRef{parent, child, grandchild}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newStateBuilder().
				workspace("ws", "leaf").leafNode("leaf", "", "m").
				tabOnWorker(parent.TabID, "leaf", "worker-A", terminal).
				tabOnWorker(child.TabID, "leaf", "worker-B", agent).
				tabOnWorker(grandchild.TabID, "leaf", "worker-B", file).
				tabOnWorker("unrelated", "leaf", "worker-A", agent).
				nativeTabOnWorker(transcript.TabID, child.TabID, "leaf", "worker-B")
			b.tabRecord(child.TabID).ParentTabId = parent.TabID
			b.tabRecord(grandchild.TabID).ParentTabId = child.TabID
			state := b.indexed()

			topology := freezeTabClose(state, tc.selected)

			require.True(t, topology.cascade())
			require.Equal(t, tc.ordinary, topology.ordinary)
			require.Equal(t, []layoutTabRef{transcript}, topology.native)
			require.Equal(t, append(slices.Clone(tc.ordinary), transcript), topology.all())
			require.Equal(t, tc.selected, topology.requested)
			require.Len(t, topology.guards, len(tc.ordinary))
		})
	}
}

func TestFreezeTabCloseKeepsSiblingRootsAndMergesOverlap(t *testing.T) {
	t.Parallel()
	const agent = leapmuxv1.TabType_TAB_TYPE_AGENT
	const terminal = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	const file = leapmuxv1.TabType_TAB_TYPE_FILE
	top := layoutTabRef{TabType: terminal, TabID: "top"}
	first, second := layoutTabRef{TabType: agent, TabID: "first"}, layoutTabRef{TabType: agent, TabID: "second"}
	nested := layoutTabRef{TabType: file, TabID: "nested"}
	build := func() *layoutSnapshot {
		b := newStateBuilder().
			workspace("ws", "leaf").leafNode("leaf", "", "m").
			tabOnWorker(top.TabID, "leaf", "worker-A", terminal).
			tabOnWorker(first.TabID, "leaf", "worker-A", agent).
			tabOnWorker(second.TabID, "leaf", "worker-B", agent).
			tabOnWorker(nested.TabID, "leaf", "worker-B", file)
		b.tabRecord(first.TabID).ParentTabId = top.TabID
		b.tabRecord(second.TabID).ParentTabId = top.TabID
		b.tabRecord(nested.TabID).ParentTabId = first.TabID
		return b.indexed()
	}

	t.Run("two sibling roots", func(t *testing.T) {
		topology := freezeTabClose(build(), []layoutTabRef{second, first})
		require.Equal(t, []layoutTabRef{second, first}, topology.requested)
		require.Equal(t, []layoutTabRef{second, first, nested}, topology.ordinary)
		require.Len(t, topology.guards, 3)
	})

	t.Run("an ancestor selected with its descendants", func(t *testing.T) {
		topology := freezeTabClose(build(), []layoutTabRef{first, top, nested})
		require.Equal(t, []layoutTabRef{first, top, nested}, topology.requested)
		require.Equal(t, []layoutTabRef{top, first, second, nested}, topology.ordinary)
		require.True(t, topology.cascade())
		require.Len(t, topology.guards, 4)
	})
}

func TestTabCloseBatchTextListsReviewedCheckouts(t *testing.T) {
	t.Parallel()
	result := tabCloseBatchResult{Checkouts: []*leapmuxv1.TabCloseCheckoutReview{
		{CheckoutPath: "/src/payments", BranchName: "main"},
		{CheckoutPath: "/src/review", BranchName: "review/auth"},
	}}
	var out bytes.Buffer
	require.NoError(t, result.RenderText(&out))
	require.Equal(t, "Checkout /src/payments (main)\nCheckout /src/review (review/auth)\n", out.String())
}

func TestTabCloseReportsUnknownWhenTheRetryFails(t *testing.T) {
	tabID := fullTestID("lost-close")
	ident := &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	located := &leapmuxv1.WorkspaceTab{Tab: ident, WorkspaceId: "workspace", TileId: "root-1", WorkerId: "worker-A"}
	state := newStateBuilder().workspace("workspace", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", ident.TabType).st
	worker := &childCloseWorker{agents: []*leapmuxv1.AgentInfo{{Id: tabID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}}}
	var mu sync.Mutex
	var envelopes []*leapmuxv1.LayoutCommandEnvelope
	startSpawnIPC(t, &recordingHub{}, worker, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: located}, nil
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				request := &leapmuxv1.ExecuteLayoutCommandsRequest{}
				if err := proto.Unmarshal(body, request); err != nil {
					return nil, err
				}
				env := request.GetCommands()[0]
				mu.Lock()
				defer mu.Unlock()
				envelopes = append(envelopes, env)
				return nil, connect.NewError(connect.CodeUnavailable, "the close reply was lost")
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{located}}, nil
			}
		}}
	})

	failure := runControl(t, "tab", "close", tabID, "--worktree", "keep").requireFailure(t, cli.CodeConflict)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, envelopes, 2)
	require.True(t, proto.Equal(envelopes[0], envelopes[1]), "retries must preserve the original idempotency key and command body")
	require.Empty(t, worker.closed())
	require.Contains(t, failure.Message, "outcome is unknown")
	require.Contains(t, failure.Hints, "Tab "+tabID+" is still open in workspace workspace.")
}

func TestAgentCloseChildren_ClosesDirectChildrenAndDeduplicates(t *testing.T) {
	parentID := fullTestID("parent")
	child1 := fullTestID("child1")
	child2 := fullTestID("child2")
	grandchild := fullTestID("grand1")

	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker(parentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		nativeTabOnWorker(child1, parentID, "root-1", "worker-A").
		nativeTabOnWorker(child2, parentID, "root-1", "worker-A").
		nativeTabOnWorker(grandchild, parentID, "root-1", "worker-A").
		st
	hub := &recordingHub{
		workers:           workerRows("worker-A"),
		layout:            state,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
	}
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			{Id: child1, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: child2, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: grandchild, ParentAgentId: child1, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, w)
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// Passing child1 explicitly alongside "children" closes each direct child once in first-seen order.
	data := runControl(t, "agent", "close", child1, "children").Data(t)
	closedRows, ok := data["closed"].([]any)
	require.True(t, ok)
	require.Len(t, closedRows, 3)
	assert.Equal(t, child1, closedRows[0].(map[string]any)["id"])
	assert.Equal(t, child2, closedRows[1].(map[string]any)["id"])
	assert.Equal(t, grandchild, closedRows[2].(map[string]any)["id"])
	assert.Empty(t, w.closed(), "native transcript views need no Worker teardown")
}

func TestTabClosePreservesExplicitOrderAcrossTabKinds(t *testing.T) {
	native, file, root := fullTestID("native-first"), fullTestID("file-second"), fullTestID("native-root")
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(root, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		nativeTabOnWorker(native, root, "root-1", "worker-A").
		tabOnWorker(file, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE)
	rows := []*leapmuxv1.WorkspaceTab{
		{Tab: identForTab(refForTab(b.tabRecord(native))), WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
		{Tab: identForTab(refForTab(b.tabRecord(file))), WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
	}
	hub := &recordingHub{workers: workerRows("worker-A"), tabs: rows, canonicalPlacement: true, layout: b.st, onExecuteCommands: tabCloseHub().onExecuteCommands}
	worker := &childCloseWorker{}
	startSpawnIPC(t, hub, worker)

	data := runControl(t, "tab", "close", "id:"+native, "id:"+file, "--worktree", "keep").Data(t)
	closed, ok := data["closed"].([]any)
	require.True(t, ok)
	require.Len(t, closed, 2)
	assert.Equal(t, native, closed[0].(map[string]any)["id"])
	assert.Equal(t, file, closed[1].(map[string]any)["id"])
	assert.Equal(t, []string{file}, worker.closed())
}

func TestAgentCloseChildren_ClosesSingleChildAndPreservesBusyGuardForRootAgents(t *testing.T) {
	parentID := fullTestID("parent")
	child1 := fullTestID("child1")
	busyRoot := fullTestID("busy01")

	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab(child1, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab(busyRoot, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	hub := &recordingHub{
		workers:           workerRows("worker-A"),
		layout:            state,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
	}
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: child1, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			{Id: busyRoot, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
		},
	}
	startSpawnIPC(t, hub, w)
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	// Closing a single direct child returns the single-tab payload shape.
	data := runControl(t, "agent", "close", "children").Data(t)
	assert.Equal(t, child1, data["id"])
	assert.Equal(t, []string{child1}, w.closed())

	// A busy root agent still trips the busy guard until --allow-busy is passed.
	runControl(t, "agent", "close", busyRoot).requireFailure(t, cli.CodeTabBusyRefused)
	assert.Equal(t, []string{child1}, w.closed(), "refused busy agent must not close without --allow-busy")

	data = runControl(t, "agent", "close", busyRoot, "--allow-busy").Data(t)
	assert.Equal(t, busyRoot, data["id"])
	assert.Equal(t, true, data["busy_override"])
	assert.Equal(t, []string{child1, busyRoot}, w.closed())
}

func TestAgentCloseChildren_ErrorsOutsideAgentTabOrWithNoChildren(t *testing.T) {
	parentID := fullTestID("parent")
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		layout: newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
	}
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, w)

	t.Setenv(controlenv.TabIDVariable, "term-1")
	t.Setenv(controlenv.TabTypeVariable, "terminal")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	runControl(t, "agent", "close", "children").requireFailure(t, cli.CodeUsage)

	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	runControl(t, "agent", "close", "children").requireFailure(t, cli.CodeNotFound)
}

func TestResolveVariadicAgentTargets_DeduplicatesPreservingOrder(t *testing.T) {
	parentID := fullTestID("parent")
	child1 := fullTestID("child1")
	child2 := fullTestID("child2")
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: child1}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: child2}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: child1, ParentAgentId: parentID, Title: "Child One"},
			{Id: child2, ParentAgentId: parentID, Title: "Child Two"},
		},
	}
	startSpawnIPC(t, hub, w)
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	root := NewCommand()
	waitCmd, _, err := root.Find([]string{"agent", "wait"})
	require.NoError(t, err)
	s, err := openSession(&cli.Invocation{Context: testutil.DeadlineContext(t), Command: waitCmd})
	require.NoError(t, err)
	defer s.Close()

	got, err := s.resolveVariadicTabs(resolve.KindAgent, []string{"title:Child Two", "CHILDREN", "title:Child One", "children"}, resolve.Need{WorkerID: true})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, child2, got[0].ID)
	assert.Equal(t, child1, got[1].ID)

	listTabsCalls := 0
	for _, proc := range hub.called() {
		if proc == leapmuxv1connect.WorkspaceServiceListTabsProcedure {
			listTabsCalls++
		}
	}
	assert.Equal(t, 1, listTabsCalls, "resolveVariadicAgentTargets must memoize ListTabs across inputs")
	assert.Equal(t, 1, w.descendantsCalls(), "resolveVariadicAgentTargets must memoize children resolution across repeated selectors")
}

func TestResolveVariadicAgentTargets_PropagatesMissingTargetError(t *testing.T) {
	parentID := fullTestID("parent-err")
	child1 := fullTestID("child-ok")
	missingID := fullTestID("child-missing")

	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab(child1, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	hub := &recordingHub{
		workers:           workerRows("worker-A"),
		layout:            state,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: child1}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1"},
		},
	}
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: child1, ParentAgentId: parentID, Title: "Child One", ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, hub, w)
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	root := NewCommand()
	waitCmd, _, err := root.Find([]string{"agent", "wait"})
	require.NoError(t, err)
	s, err := openSession(&cli.Invocation{Context: testutil.DeadlineContext(t), Command: waitCmd})
	require.NoError(t, err)
	defer s.Close()

	_, err = s.resolveVariadicTabs(resolve.KindAgent, []string{"title:Child One", "title:Does Not Exist"}, resolve.Need{WorkerID: true})
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)

	// `agent close` resolves all targets before closing any, so a missing second target leaves child1 untouched.
	// Using "title:Child One" ensures the first target resolves cleanly from ListTabs while missingID fails LocateTab.
	hub.unlocatableTab = true
	runControl(t, "agent", "close", "title:Child One", missingID).requireFailure(t, cli.CodeNotFound)
	assert.Empty(t, w.closed(), "missing second target must abort before closing the first target")
}

func TestAgentCloseChildren_WorktreeAndAllowBusyEdgeCases(t *testing.T) {
	t.Run("worktree prompt refuses without --worktree and forwards --worktree keep", func(t *testing.T) {
		parentID := fullTestID("wt-parent")
		child1 := fullTestID("wt-child1")

		state := newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tab(child1, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		hub := &recordingHub{
			workers:           workerRows("worker-A"),
			layout:            state,
			onExecuteCommands: tabCloseHub().onExecuteCommands,
		}
		w := &childCloseWorker{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: child1, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
				ShouldPrompt: true,
				Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				WorktreePath: "/repo/.worktrees/child-branch",
			},
		}
		startSpawnIPC(t, hub, w)
		t.Setenv(controlenv.TabIDVariable, parentID)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		f := runControl(t, "agent", "close", "children").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "/repo/.worktrees/child-branch")
		assert.Empty(t, w.closed(), "missing --worktree must refuse before closing child tab")

		data := runControl(t, "agent", "close", "children", "--worktree", "keep").Data(t)
		assert.Equal(t, child1, data["id"])
		assert.Equal(t, "keep", data["worktree"])
		reqs := w.recordedCloseReqs()
		require.Len(t, reqs, 1)
		assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, reqs[0].GetWorktreeAction())
	})

	t.Run("worktree discard failure exits non-zero while reporting partial failure", func(t *testing.T) {
		parentID := fullTestID("wt-disc-p")
		child1 := fullTestID("wt-disc-c")

		state := newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tab(child1, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		hub := &recordingHub{
			workers:           workerRows("worker-A"),
			layout:            state,
			onExecuteCommands: tabCloseHub().onExecuteCommands,
		}
		w := &childCloseWorker{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: child1, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			},
			inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
				ShouldPrompt: true,
				Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				WorktreePath: "/repo/.worktrees/child-discard",
				WorkingDir:   "/repo/.worktrees/child-discard",
			},
			removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
				Outcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED,
				ErrorHint: "git worktree remove failed",
			},
		}
		startSpawnIPC(t, hub, w)
		t.Setenv(controlenv.TabIDVariable, parentID)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		out := runControl(t, "agent", "close", "children", "--worktree", "discard")
		assert.Equal(t, cli.ExitFailure, out.Code)
		var env struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(out.Stdout), &env))
		assert.Equal(t, "failed", env.Data["worktree_removal"])
		assert.Equal(t, "partial_failure", env.Data["status"])
		reqs := w.recordedCloseReqs()
		require.Len(t, reqs, 1)
		assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED, reqs[0].GetWorktreeAction())
		remReqs := w.recordedRemoveReqs()
		require.Len(t, remReqs, 1)
		assert.Equal(t, "/repo/.worktrees/child-discard", remReqs[0].GetPath())
		assert.NotEmpty(t, remReqs[0].GetRemovalSelectionId())
	})

	t.Run("combining busy root agent with children honors --allow-busy", func(t *testing.T) {
		parentID := fullTestID("busy-par")
		child1 := fullTestID("busy-ch1")
		busyRoot := fullTestID("busy-rt1")

		state := newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tabOnWorker(parentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			nativeTabOnWorker(child1, parentID, "root-1", "worker-A").
			tabOnWorker(busyRoot, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			st
		hub := &recordingHub{
			workers:           workerRows("worker-A"),
			layout:            state,
			onExecuteCommands: tabCloseHub().onExecuteCommands,
		}
		w := &childCloseWorker{
			agents: []*leapmuxv1.AgentInfo{
				{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: child1, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
				{Id: busyRoot, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING},
			},
		}
		startSpawnIPC(t, hub, w)
		t.Setenv(controlenv.TabIDVariable, parentID)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		runControl(t, "agent", "close", busyRoot, "children").requireFailure(t, cli.CodeTabBusyRefused)
		assert.Empty(t, w.closed(), "busy first target must abort before closing children")

		data := runControl(t, "agent", "close", busyRoot, "children", "--allow-busy").Data(t)
		closedRows, ok := data["closed"].([]any)
		require.True(t, ok)
		require.Len(t, closedRows, 2)
		assert.Equal(t, busyRoot, closedRows[0].(map[string]any)["id"])
		assert.Equal(t, true, closedRows[0].(map[string]any)["busy_override"])
		assert.Equal(t, child1, closedRows[1].(map[string]any)["id"])
		assert.Equal(t, []string{busyRoot}, w.closed())
	})
}

// SCAN-20: non-agent close verbs (`tab close`, `terminal close`) deduplicate
// repeated targets instead of closing the same tab twice.
func TestRunTabClose_DeduplicatesNonAgentTargets(t *testing.T) {
	termID := fullTestID("term-dup")
	termRow := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: termID},
		TileId:      "root-1",
		WorkerId:    "worker-A",
		WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab(termID, "root-1", leapmuxv1.TabType_TAB_TYPE_TERMINAL).
		st
	hub := &recordingHub{
		workers:           workerRows("worker-A"),
		layout:            state,
		onExecuteCommands: tabCloseHub().onExecuteCommands,
		locateTab:         termRow,
		tabs:              []*leapmuxv1.WorkspaceTab{termRow},
	}
	w := &childCloseWorker{}
	startSpawnIPC(t, hub, w)

	data := runControl(t, "tab", "close", termID, termID).Data(t)
	assert.Equal(t, termID, data["id"])
	assert.Equal(t, []string{termID}, w.closed())
}

func TestRunTabClose_ArtifactOnlySkipsWorkerChannels(t *testing.T) {
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP} {
		t.Run(resolve.TabTypeWireName(kind), func(t *testing.T) { testArtifactViewerCloseSkipsWorkerChannels(t, kind) })
	}
}

func testArtifactViewerCloseSkipsWorkerChannels(t *testing.T, kind leapmuxv1.TabType) {
	first := fullTestID("viewer-first")
	second := fullTestID("viewer-second")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m")
	hub := tabCloseHub()
	hub.workers = workerRows("worker-A", "worker-B")
	for i, tabID := range []string{first, second} {
		tab := &leapmuxv1.WorkspaceTab{
			Tab:    &leapmuxv1.TabIdent{TabType: kind, TabId: tabID},
			TileId: "root-1", WorkerId: hub.workers[i].GetId(), WorkspaceId: "ws-1",
		}
		hub.tabs = append(hub.tabs, tab)
		state.tab(tabID, "root-1", kind)
	}
	hub.layout = state.st
	var submitted []*leapmuxv1.LayoutCommand
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		submitted = append(submitted, proto.Clone(env.GetCommand()).(*leapmuxv1.LayoutCommand))
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	harness := startHubChannelHarness(t, hub, &childCloseWorker{})
	data := runControl(t, "tab", "close", "viewer-first", "viewer-second", "--hub", harness.url).Data(t)
	closed, ok := data["closed"].([]any)
	require.True(t, ok, "%v", data)
	require.Len(t, closed, 2)
	for i, tabID := range []string{first, second} {
		item, ok := closed[i].(map[string]any)
		require.True(t, ok, "%v", closed[i])
		require.Equal(t, tabID, item["id"])
		require.Equal(t, resolve.TabTypeWireName(kind), item["type"])
		require.Equal(t, true, item["tombstoned"])
	}
	submits := slices.DeleteFunc(hub.called(), func(procedure string) bool {
		return procedure != leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure
	})
	require.Len(t, submits, 1)
	require.Len(t, submitted, 1)
	var closedIDs []string
	for _, ident := range submitted[0].GetCloseTabs().GetTabs() {
		closedIDs = append(closedIDs, ident.GetTabId())
	}
	assert.ElementsMatch(t, []string{first, second}, closedIDs)
	// One viewer closes on a path of its own, with the same single command to the Hub.
	alone := runControl(t, "tab", "close", "viewer-first", "--hub", harness.url).Data(t)
	require.Equal(t, first, alone["id"])
	require.Equal(t, resolve.TabTypeWireName(kind), alone["type"])
	require.Equal(t, true, alone["tombstoned"])
	require.Len(t, submitted, 2)
	require.Len(t, submitted[1].GetCloseTabs().GetTabs(), 1)
	assert.Equal(t, kind, submitted[1].GetCloseTabs().GetTabs()[0].GetTabType())
	require.Zero(t, harness.channelOpens())
}

func TestRunTabClose_ArtifactsLibrarySkipsGitInspectAndRefusesDiscard(t *testing.T) {
	libA := fullTestID("artifacts-lib-a")
	libB := fullTestID("artifacts-lib-b")
	viewerID := fullTestID("artifact-viewer")
	groupViewerID := fullTestID("artifact-group-viewer")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m")
	hub := tabCloseHub()
	hub.workers = workerRows("worker-A")
	hub.tabs = []*leapmuxv1.WorkspaceTab{
		{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, TabId: libA},
			TileId:      "root-1",
			WorkerId:    hub.workers[0].GetId(),
			WorkspaceId: "ws-1",
		},
		{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, TabId: libB},
			TileId:      "root-1",
			WorkerId:    hub.workers[0].GetId(),
			WorkspaceId: "ws-1",
		},
		{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: viewerID},
			TileId:      "root-1",
			WorkerId:    hub.workers[0].GetId(),
			WorkspaceId: "ws-1",
		},
		{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, TabId: groupViewerID},
			TileId:      "root-1",
			WorkerId:    hub.workers[0].GetId(),
			WorkspaceId: "ws-1",
		},
	}
	state.
		tabOnWorker(libA, "root-1", hub.workers[0].GetId(), leapmuxv1.TabType_TAB_TYPE_ARTIFACTS).
		tabOnWorker(libB, "root-1", hub.workers[0].GetId(), leapmuxv1.TabType_TAB_TYPE_ARTIFACTS).
		tabOnWorker(viewerID, "root-1", hub.workers[0].GetId(), leapmuxv1.TabType_TAB_TYPE_ARTIFACT).
		tabOnWorker(groupViewerID, "root-1", hub.workers[0].GetId(), leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP)
	hub.layout = state.st

	worker := &childCloseWorker{}
	harness := startHubChannelHarness(t, hub, worker)

	// --worktree=discard must be refused upfront for both ARTIFACTS and ARTIFACT tabs.
	for _, target := range []string{"artifacts-lib-a", "artifact-viewer", "artifact-group-viewer"} {
		res := runControl(t, "tab", "close", target, "--worktree", "discard", "--hub", harness.url)
		res.requireFailure(t, cli.CodeUsage)
		assert.Contains(t, res.Stdout+res.Stderr, "cannot discard")
	}
	assert.Zero(t, harness.channelOpens())

	// Single-tab normal close of an ARTIFACTS tab skips Git inspection and returns
	// the single-tab JSON object with id, type, and tombstoned fields.
	singleLib := fullTestID("artifacts-lib-single")
	hub.tabs = append(hub.tabs, &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, TabId: singleLib},
		TileId:      "root-1",
		WorkerId:    hub.workers[0].GetId(),
		WorkspaceId: "ws-1",
	})
	state.tabOnWorker(singleLib, "root-1", hub.workers[0].GetId(), leapmuxv1.TabType_TAB_TYPE_ARTIFACTS)
	singleData := runControl(t, "tab", "close", "artifacts-lib-single", "--hub", harness.url).Data(t)
	assert.Equal(t, singleLib, singleData["id"])
	assert.Equal(t, "artifacts", singleData["type"])
	assert.Equal(t, true, singleData["tombstoned"])
	assert.Equal(t, []string{singleLib}, worker.closed())

	// Batch close of 2 ARTIFACTS tabs skips InspectTabsClose and InspectLastTabClose
	// while still closing both payload rows on the Worker.
	data := runControl(t, "tab", "close", "artifacts-lib-a", "artifacts-lib-b", "--hub", harness.url).Data(t)
	closed, ok := data["closed"].([]any)
	require.True(t, ok, "%v", data)
	require.Len(t, closed, 2)
	// The batch closes its tabs concurrently, so the Worker may receive them
	// in either order. The single close above came first in its own command.
	workerCloses := worker.closed()
	require.Len(t, workerCloses, 3)
	assert.Equal(t, singleLib, workerCloses[0])
	assert.ElementsMatch(t, []string{libA, libB}, workerCloses[1:])
	worker.mu.Lock()
	inspectLastCalls := worker.inspectLastCalls
	inspectBatchCalls := len(worker.inspectBatchReqs)
	worker.mu.Unlock()
	assert.Zero(t, inspectLastCalls)
	assert.Zero(t, inspectBatchCalls)
}

// SWEEP-9: guardTabClose must reject a self target before closing any earlier
// target in the same variadic `tab close` batch.
func TestRunTabClose_SelfTargetRefusesBeforeClosingOtherTabs(t *testing.T) {
	selfID := fullTestID("self-tab")
	otherID := fullTestID("other-tab")
	selfRow := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	otherRow := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: otherID}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab(selfID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab(otherID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	var (
		mu          sync.Mutex
		submitCount int
	)
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: selfID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: otherID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); !assert.NoError(t, err) {
					return nil, err
				}
				switch req.GetTabId() {
				case selfID:
					return &leapmuxv1.LocateTabResponse{Tab: selfRow}, nil
				case otherID:
					return &leapmuxv1.LocateTabResponse{Tab: otherRow}, nil
				default:
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				}
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				mu.Lock()
				submitCount++
				mu.Unlock()
				return committedLayoutCommandsResponse(body, 1)
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{selfRow, otherRow}}, nil
			}
		}}
	})
	t.Setenv(controlenv.TabIDVariable, selfID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	runControl(t, "tab", "close", otherID, "self").requireFailure(t, cli.CodeSelfTargetRefused)
	assert.Empty(t, w.closed(), "self-target refusal must abort before closing earlier tabs")
	mu.Lock()
	assert.Zero(t, submitCount, "self-target refusal must abort before submitting any CRDT op")
	mu.Unlock()
}

// RIPPLE-10: expanding "children" in `agent close children` skips child
// subagents that were never opened as tabs in the Hub CRDT instead of failing
// the whole command.
func TestAgentCloseChildren_SkipsUnopenedSubagents(t *testing.T) {
	parentID := fullTestID("par-skip")
	openedChild := fullTestID("ch-open1")
	unopenedChild := fullTestID("ch-unop1")

	parentRow := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: parentID}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	openedRow := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: openedChild}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tab(parentID, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tab(openedChild, "root-1", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: openedChild, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: unopenedChild, ParentAgentId: parentID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
	}
	startSpawnIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); !assert.NoError(t, err) {
					return nil, err
				}
				switch req.GetTabId() {
				case parentID:
					return &leapmuxv1.LocateTabResponse{Tab: parentRow}, nil
				case openedChild:
					return &leapmuxv1.LocateTabResponse{Tab: openedRow}, nil
				default:
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				}
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				return committedLayoutCommandsResponse(body, 1)
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{parentRow, openedRow}}, nil
			}
		}}
	})
	t.Setenv(controlenv.TabIDVariable, parentID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	data := runControl(t, "agent", "close", "children").Data(t)
	assert.Equal(t, openedChild, data["id"])
	assert.Equal(t, []string{openedChild}, w.closed())
}

// ALTITUDE-3: closing 2+ sibling tabs on a dirty worktree without --worktree
// must preflight the full closing set via InspectTabsClose and refuse BEFORE
// tombstoning or closing tab 1.
func TestRunTabClose_MultiTabPreflightsDirtyWorktreeBeforeClosingFirstTab(t *testing.T) {
	tab1 := fullTestID("wt-sib-1")
	tab2 := fullTestID("wt-sib-2")
	row1 := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: tab1}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	row2 := &leapmuxv1.WorkspaceTab{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: tab2}, TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker(tab1, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(tab2, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		st
	var (
		mu          sync.Mutex
		submitCount int
	)
	w := &childCloseWorker{
		agents: []*leapmuxv1.AgentInfo{
			{Id: tab1, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
			{Id: tab2, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE},
		},
		// Single-tab InspectLastTabClose would see the sibling and return false,
		// so only the batch InspectTabsClose preflight catches the dirty worktree.
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{ShouldPrompt: false},
		inspectBatchResp: closeCheckoutFixture([]*leapmuxv1.TabCloseInspection{
			{
				Tab:          &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: tab1},
				ShouldPrompt: true,
				IsWorktree:   true,
				WorktreePath: "/repo/.worktrees/shared-dirty",
				BranchName:   "feature/shared-dirty",
				GitState: &leapmuxv1.BranchGitState{
					HasUncommittedChanges: true,
					DiffAdded:             3,
					Comparison:            fixtureCommitComparison(upstreamComparison, proto.Int32(1)),
				},
			},
		}),
	}
	startSpawnIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); !assert.NoError(t, err) {
					return nil, err
				}
				switch req.GetTabId() {
				case tab1:
					return &leapmuxv1.LocateTabResponse{Tab: row1}, nil
				case tab2:
					return &leapmuxv1.LocateTabResponse{Tab: row2}, nil
				default:
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				}
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				mu.Lock()
				submitCount++
				mu.Unlock()
				return committedLayoutCommandsResponse(body, 1)
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{row1, row2}}, nil
			}
		}}
	})

	f := runControl(t, "tab", "close", tab1, tab2).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "/repo/.worktrees/shared-dirty")
	assert.Contains(t, f.Hints, "pass --worktree keep and use the Git commands for individual checkouts")
	assert.Empty(t, w.closed(), "dirty-worktree batch preflight must refuse before closing tab 1")
	mu.Lock()
	assert.Zero(t, submitCount, "dirty-worktree batch preflight must refuse before submitting any CRDT op")
	mu.Unlock()
	require.Len(t, w.inspectBatchReqs, 1)
	require.Len(t, w.inspectBatchReqs[0].GetTabs(), 2)
}

func TestRunTabClose_MultiTabRequiresKeepBeforeAnyMutation(t *testing.T) {
	first, second := fullTestID("first-tab"), fullTestID("second-tab")
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(first, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).
		tabOnWorker(second, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_FILE).st
	hub := &recordingHub{
		layout: state, canonicalPlacement: true,
		tabs: []*leapmuxv1.WorkspaceTab{
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: first}, WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
			{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: second}, WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
		},
	}
	worker := &childCloseWorker{
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE},
	}
	startSpawnIPC(t, hub, worker)
	for _, action := range []string{"discard", "push"} {
		failure := runControl(t, "tab", "close", first, second, "--worktree", action).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, failure.Message, "applies to a single tab only")
	}
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
	assert.Empty(t, worker.closed())
}

func TestTabClose_RecoversExactCommittedReceiptBeforeWorkerTeardown(t *testing.T) {
	tabID := fullTestID("committed-tab")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", kind).st
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A")}
	worker := &childCloseWorker{}
	var mu sync.Mutex
	var submitted *leapmuxv1.LayoutCommandEnvelope
	var attempts int
	startSpawnIPC(t, hub, worker, func(router *controlipc.Router) {
		router.Hub = &interceptHub{base: router.Hub, handler: func(_ context.Context, _ userid.UserID, method string, body []byte) ([]byte, error, bool) {
			if method != leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure {
				return nil, nil, false
			}
			mu.Lock()
			defer mu.Unlock()
			var request leapmuxv1.ExecuteLayoutCommandsRequest
			if err := proto.Unmarshal(body, &request); err != nil {
				return nil, err, true
			}
			attempts++
			assert.Empty(t, worker.closed(), "teardown before exact layout acknowledgement")
			assert.Empty(t, worker.recordedPushes())
			env := request.GetCommands()[0]
			if attempts == 1 {
				submitted = proto.Clone(env).(*leapmuxv1.LayoutCommandEnvelope)
				assert.Equal(t, tabID, env.GetCommand().GetCloseTabs().GetTabs()[0].GetTabId())
				state.Tabs = nil
				return nil, connect.NewError(connect.CodeUnavailable, "reply lost after commit"), true
			}
			assert.True(t, proto.Equal(submitted, env))
			assert.Empty(t, state.Tabs)
			reply, err := marshalCommandFixture(body, &leapmuxv1.ExecuteLayoutCommandsResponse{})
			return reply, err, true
		}}
	})

	data := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "keep").Data(t)
	assert.Equal(t, true, data["tombstoned"])
	assert.Equal(t, "confirmed", data["worker_teardown"])
	mu.Lock()
	assert.Equal(t, 2, attempts)
	mu.Unlock()
	closes := worker.recordedCloseReqs()
	require.Len(t, closes, 1)
	assert.Equal(t, tabID, closes[0].GetTab().GetTabId())
	assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, closes[0].GetWorktreeAction())
}

func TestTabClose_SinglePushReportsConfirmationAfterLateChildRefusal(t *testing.T) {
	for _, alreadyAttached := range []bool{false, true} {
		t.Run(fmt.Sprint(alreadyAttached), func(t *testing.T) {
			parent, child := fullTestID("push-parent"), fullTestID("push-child")
			kind := leapmuxv1.TabType_TAB_TYPE_FILE
			b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
				tabOnWorker(parent, "root-1", "worker-A", kind).tabOnWorker(child, "root-1", "worker-A", kind)
			if alreadyAttached {
				b.tabRecord(child).ParentTabId = parent
			}
			hub := &recordingHub{layout: b.st, canonicalPlacement: true, workers: workerRows("worker-A")}
			worker := &childCloseWorker{
				inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
					ShouldPrompt: true, WorkingDir: "/repo", Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, GitState: &leapmuxv1.BranchGitState{CanPush: true},
				},
			}
			var attachment sync.Mutex
			worker.beforePushReply = func() {
				attachment.Lock()
				b.tabRecord(child).ParentTabId = parent
				attachment.Unlock()
			}
			hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
				attachment.Lock()
				defer attachment.Unlock()
				assert.Equal(t, parent, b.tabRecord(child).GetParentTabId())
				assert.Empty(t, worker.closed())
				return &leapmuxv1.LayoutCommandResult{
					Outcome: &leapmuxv1.LayoutCommandResult_Rejected{Rejected: &leapmuxv1.LayoutCommandRejected{Reason: leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_SUBTREE_CHANGED}},
				}, nil
			}
			startSpawnIPC(t, hub, worker)
			if alreadyAttached {
				runControl(t, "tab", "close", "id:"+parent, "--worktree", "push").requireFailure(t, cli.CodeUsage)
				assert.Empty(t, worker.recordedPushes())
				assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
			} else {
				out := runControl(t, "tab", "close", "id:"+parent, "--worktree", "push").requireFailure(t, cli.CodeConflict)
				assert.Contains(t, out.Hints, "the requested Git push completed before the layout close was checked")
				assert.Contains(t, out.Message, "the tabs changed before the close committed")
				pushes := worker.recordedPushes()
				require.Len(t, pushes, 1)
				assert.Equal(t, "/repo", pushes[0].GetWorkingDir())
			}
			assert.Empty(t, worker.closed())
		})
	}
}

func TestTabClose_MultiCheckoutKeepAndIndirectSelfGuard(t *testing.T) {
	parent, child := fullTestID("multi-parent"), fullTestID("multi-child")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	b := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(parent, "root-1", "worker-A", kind).tabOnWorker(child, "root-1", "worker-A", kind)
	childIdent := identForTab(refForTab(b.tabRecord(child)))
	rows := []*leapmuxv1.WorkspaceTab{
		{Tab: identForTab(refForTab(b.tabRecord(parent))), WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
		{Tab: childIdent, WorkspaceId: "ws-1", TileId: "root-1", WorkerId: "worker-A"},
	}
	worker := &childCloseWorker{inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
		Items: []*leapmuxv1.TabCloseInspection{{Tab: childIdent, WorkingDir: "/repo/main", GitState: &leapmuxv1.BranchGitState{}}},
		Checkouts: []*leapmuxv1.TabCloseCheckoutReview{
			{Tabs: []*leapmuxv1.TabIdent{childIdent}, CheckoutPath: "/repo/wt", Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED},
			{Tabs: []*leapmuxv1.TabIdent{childIdent}, CheckoutPath: "/repo/main",
				Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_STILL_IN_USE},
		},
	}}
	hub := &recordingHub{layout: b.st, canonicalPlacement: true, tabs: rows, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
	startSpawnIPC(t, hub, worker)
	result := runControl(t, "tab", "close", "id:"+parent, "id:"+child)
	assert.Contains(t, result.requireFailure(t, cli.CodeUsage).Message, "/repo/wt")
	assert.Contains(t, result.Stderr, "/repo/main")
	assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)

	b.tabRecord(child).ParentTabId = parent
	t.Setenv(controlenv.TabIDVariable, child)
	runControl(t, "tab", "close", "id:"+parent, "--worktree", "keep").requireFailure(t, cli.CodeSelfTargetRefused)
	require.Len(t, worker.reviewedTabs(), 1, "self refusal must precede inspection")
	assert.Empty(t, worker.closed())
	t.Setenv(controlenv.TabIDVariable, "")
	data := runControl(t, "tab", "close", "id:"+parent, "--worktree", "keep").Data(t)
	require.Len(t, data["checkouts"], 2)
	require.Len(t, data["closed"], 2)
	closes := worker.recordedCloseReqs()
	require.Len(t, closes, 2)
	assert.ElementsMatch(t, []string{parent, child}, worker.closed())
	for _, close := range closes {
		assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, close.GetWorktreeAction())
	}
}

// A Push rests on a complete checkout review. An item error that has no
// checkout row is an incomplete decision, also when the older single-tab
// inspection reports a branch that can be pushed.
func TestTabCloseSinglePushRequiresACompleteCheckoutReview(t *testing.T) {
	const kind = leapmuxv1.TabType_TAB_TYPE_FILE
	const checkout = "/repo"
	tab := fullTestID("push-review-file")
	ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tab}
	pushable := &leapmuxv1.BranchGitState{CanPush: true, OriginExists: true, UpstreamExists: true}
	incomplete := &leapmuxv1.InspectTabsCloseResponse{Items: []*leapmuxv1.TabCloseInspection{{
		Tab: ident, ErrorHint: "The Worker could not read the checkout for this tab",
	}}}
	review := func(disposition leapmuxv1.TabCloseCheckoutDisposition) *leapmuxv1.InspectTabsCloseResponse {
		return &leapmuxv1.InspectTabsCloseResponse{
			Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: checkout, GitState: pushable}},
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs: []*leapmuxv1.TabIdent{ident}, CheckoutPath: checkout,
				Target:      leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH,
				Disposition: disposition,
				GitState:    pushable,
				BranchName:  "feature", HeadSha: "abc123", PushWorkingDir: checkout,
			}},
		}
	}
	// The fixture serves one ordinary File tab and counts the layout submissions.
	start := func(t *testing.T, worker *childCloseWorker) *recordingHub {
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tab, "root-1", "worker-A", kind).st
		hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A")}
		hub.onExecuteCommands = func(context.Context) ([]byte, error) {
			return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{{}}})
		}
		startSpawnIPC(t, hub, worker)
		return hub
	}
	args := []string{"tab", "close", "id:" + tab, "--worktree", "push"}

	t.Run("an incomplete review refuses the push", func(t *testing.T) {
		worker := &childCloseWorker{inspectBatchResp: incomplete}
		hub := start(t, worker)

		failure := runControl(t, args...).requireFailure(t, cli.CodeUsage)

		assert.Contains(t, failure.Message, "cannot push")
		assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		assert.Empty(t, worker.recordedPushes())
		assert.Empty(t, worker.closed())
		require.Len(t, worker.reviewedTabs(), 1)
	})

	t.Run("a prepared checkout review runs a reviewed push with its selection ID", func(t *testing.T) {
		worker := &childCloseWorker{
			inspectBatchResp: review(leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED),
		}
		hub := start(t, worker)
		hub.onExecuteCommands = func(context.Context) ([]byte, error) {
			require.Len(t, worker.recordedPushes(), 1, "the layout commit follows the acknowledged push")
			return proto.Marshal(&leapmuxv1.ExecuteLayoutCommandsResponse{Results: []*leapmuxv1.LayoutCommandResult{{}}})
		}

		data := runControl(t, args...).Data(t)

		assert.Equal(t, "ok", data["status"])
		assert.Equal(t, "confirmed", data["worktree_push"])
		require.Len(t, worker.recordedPushes(), 1)
		assert.Equal(t, checkout, worker.recordedPushes()[0].GetWorkingDir())
		assert.Equal(t, "sel-push-"+checkout, worker.recordedPushes()[0].GetReviewedPushSelectionId())
		require.Len(t, worker.preparePushReqs, 1)
		assert.True(t, proto.Equal(&leapmuxv1.PrepareReviewedPushRequest{
			WorkingDir: checkout, CheckoutPath: checkout, BranchName: "feature", HeadSha: "abc123",
		}, worker.preparePushReqs[0]), "the Worker checks the push against the reviewed commit")
		assert.Equal(t, []string{tab}, worker.closed())
	})

	t.Run("a push that the Worker cannot prepare aborts before the push and the close", func(t *testing.T) {
		worker := &childCloseWorker{
			inspectBatchResp: review(leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED),
			preparePushResp:  &leapmuxv1.PrepareReviewedPushResponse{UnavailableReason: "the Worker could not verify Push access"},
		}
		hub := start(t, worker)

		failure := runControl(t, args...).requireFailure(t, cli.CodeUsage)

		assert.Contains(t, failure.Message, "could not verify Push access")
		assert.Empty(t, worker.recordedPushes())
		assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		assert.Empty(t, worker.closed())
	})

	t.Run("a refused reviewed push aborts before close", func(t *testing.T) {
		worker := &childCloseWorker{
			inspectBatchResp: review(leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED),
			pushResp: &leapmuxv1.PushBranchResponse{
				ReviewedOutcome:   leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED,
				ReviewedErrorHint: "HEAD moved since review",
			},
		}
		hub := start(t, worker)

		failure := runControl(t, args...).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, failure.Message, "HEAD moved since review")
		assert.NotContains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		assert.Empty(t, worker.closed())
	})

	t.Run("a verified no-action checkout skips the push", func(t *testing.T) {
		worker := &childCloseWorker{
			inspectBatchResp: review(leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_NO_ACTION),
		}
		hub := start(t, worker)

		data := runControl(t, args...).Data(t)

		assert.Equal(t, "ok", data["status"])
		assert.Equal(t, "skipped", data["worktree_push"])
		assert.Contains(t, hub.called(), leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure)
		assert.Empty(t, worker.recordedPushes())
		assert.Equal(t, []string{tab}, worker.closed())
	})
}

func TestTabClose_ReportsUnavailablePushAndPendingOfflineCleanup(t *testing.T) {
	tabID := fullTestID("offline-tab")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", kind).st
	worker := &childCloseWorker{}
	hub := &recordingHub{
		layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands,
		refuseChannelOpen: connect.NewError(connect.CodeUnavailable, "Worker offline"),
	}
	harness := startHubChannelHarness(t, hub, worker)
	data := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "push", "--allow-busy", "--hub", harness.url).Data(t)
	assert.Equal(t, true, data["tombstoned"])
	assert.Equal(t, "pending", data["worker_teardown"])
	assert.Equal(t, "unavailable", data["worktree_push"])
	assert.Empty(t, worker.recordedPushes())
	assert.Empty(t, worker.closed())
}

func TestTabCloseUsesTheFrozenNativeCompanionsInOneCommand(t *testing.T) {
	root, native := fullTestID("ordinary-root"), fullTestID("open-native-view")
	const kind = leapmuxv1.TabType_TAB_TYPE_AGENT
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(root, "root-1", "worker-A", kind).nativeTabOnWorker(native, root, "root-1", "worker-A").st
	var mu sync.Mutex
	var submitted []*leapmuxv1.LayoutCommand
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A")}
	hub.onExecuteCommand = func(env *leapmuxv1.LayoutCommandEnvelope) (*leapmuxv1.LayoutCommandResult, error) {
		mu.Lock()
		defer mu.Unlock()
		submitted = append(submitted, proto.Clone(env.GetCommand()).(*leapmuxv1.LayoutCommand))
		return &leapmuxv1.LayoutCommandResult{}, nil
	}
	worker := &childCloseWorker{
		agents:    []*leapmuxv1.AgentInfo{{Id: root, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
		closeResp: &leapmuxv1.TabCloseOutcome{DescendantAgentIds: []string{native}, TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED},
	}
	startSpawnIPC(t, hub, worker)
	data := runControl(t, "tab", "close", "id:"+root, "--worktree", "keep").Data(t)
	assert.Equal(t, "ok", data["status"])
	assert.Equal(t, []any{native}, data["closed_subagent_ids"])
	assert.Equal(t, []string{root}, worker.closed())
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, submitted, 1)
	var closed []string
	for _, ident := range submitted[0].GetCloseTabs().GetTabs() {
		closed = append(closed, ident.GetTabId())
	}
	assert.ElementsMatch(t, []string{root, native}, closed)
}

func TestSingleCloseCheckoutPromptMatchesSymlinkedPaths(t *testing.T) {
	t.Parallel()
	realDir := t.TempDir()
	aliasParent := t.TempDir()
	aliasDir := filepath.Join(aliasParent, "checkout-alias")
	require.NoError(t, os.Symlink(realDir, aliasDir))
	canonical, err := filepath.EvalSymlinks(realDir)
	require.NoError(t, err)
	require.NotEqual(t, aliasDir, canonical)

	checkout := &leapmuxv1.TabCloseCheckoutReview{
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		CheckoutPath: canonical,
		BranchName:   "feature/symlink",
		Disposition:  leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
		GitState:     &leapmuxv1.BranchGitState{CanPush: true},
	}
	review := &leapmuxv1.InspectTabsCloseResponse{
		Items:     []*leapmuxv1.TabCloseInspection{{WorkingDir: aliasDir}},
		Checkouts: []*leapmuxv1.TabCloseCheckoutReview{checkout},
	}
	_, promptErr := singleCloseCheckout(review, closeWorktreeUnspecified)
	require.Error(t, promptErr)
	assert.Contains(t, cli.FromError(promptErr).Hints, "pass --worktree=keep|push|discard to say what happens to it")
}

func TestRunTabClose_ReviewedDiscardRemovesUntrackedWorktreeAfterTeardown(t *testing.T) {
	tabID := fullTestID("untracked-wt-discard")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", kind).st
	ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
	worker := &childCloseWorker{
		inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
			Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: "/repo/untracked-wt"}},
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs:               []*leapmuxv1.TabIdent{ident},
				CheckoutPath:       "/repo/untracked-wt",
				Target:             leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				WorktreeId:         "", // untracked linked worktree
				RemovalSelectionId: "sel-untracked-1",
				Disposition:        leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
			}},
		},
	}
	worker.removeResp = &leapmuxv1.RemoveReviewedWorktreeResponse{
		Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
		BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "untracked"},
	}
	startSpawnIPC(t, hub, worker)

	data := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "discard").Data(t)
	assert.Equal(t, "ok", data["status"])
	assert.Equal(t, "removed", data["worktree_removal"])
	assert.Equal(t, "/repo/untracked-wt", data["worktree_path"])
	assert.Equal(t, "untracked", data["worktree_branch"])
	assert.Equal(t, "deleted", data["worktree_branch_removal"])
	assert.NotContains(t, data, "worktree_branch_kept_reason")
	require.Len(t, worker.recordedCloseReqs(), 1)
	assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED, worker.recordedCloseReqs()[0].GetWorktreeAction(), "the Worker can still refuse the deletion, and the user did not say Keep")
	require.Len(t, worker.recordedRemoveReqs(), 1)
	assert.Equal(t, "/repo/untracked-wt", worker.recordedRemoveReqs()[0].GetPath())
	assert.Equal(t, "sel-untracked-1", worker.recordedRemoveReqs()[0].GetRemovalSelectionId())
	closing := worker.recordedRemoveReqs()[0].GetClosingTabs()
	require.Len(t, closing, 1, "the removal lists exactly the tab that the command closed")
	assert.True(t, proto.Equal(ident, closing[0]), "closing tab %v, want %v", closing[0], ident)
}

func TestRunTabClose_WorktreeKeepSkipsCheckoutInspection(t *testing.T) {
	tabID := fullTestID("keep-skip-inspect")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", kind).st
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
	worker := &childCloseWorker{}
	startSpawnIPC(t, hub, worker)

	data := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "keep").Data(t)
	assert.Equal(t, "ok", data["status"])
	assert.Empty(t, worker.reviewedTabs(), "--worktree keep should skip InspectTabsClose on a single-tab close")
	assert.Equal(t, []string{tabID}, worker.closed())
	privateReqs := worker.recordedPrivateReqs()
	require.NotEmpty(t, privateReqs)
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES}, privateReqs[0].GetDomains())
}

// TestDispatchWorkerCloseWaitsForTheOutcomeEvent pins how the CLI learns the
// outcome of a background close: from the Worker's private events, matched by
// the close_id that it sent.
func TestDispatchWorkerCloseWaitsForTheOutcomeEvent(t *testing.T) {
	outcome := &leapmuxv1.TabCloseOutcome{
		TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED, DescendantAgentIds: []string{"child-1"},
	}
	type result struct {
		outcome *leapmuxv1.TabCloseOutcome
		err     error
	}
	dispatch := func(t *testing.T, call workerCaller, watch closeOutcomeWatch) <-chan result {
		t.Helper()
		done := make(chan result, 1)
		go func() {
			got, err := dispatchWorkerClose(t.Context(), call, watch, "w1", "agent-1",
				leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)
			done <- result{got, err}
		}()
		return done
	}
	await := func(t *testing.T, done <-chan result) result {
		t.Helper()
		select {
		case r := <-done:
			return r
		case <-testutil.DeadlineContext(t).Done():
			require.FailNow(t, "the close did not return")
			return result{}
		}
	}
	// reported is the JSON result that the command prints for r.
	reported := func(t *testing.T, r result) string {
		t.Helper()
		out, err := json.Marshal(topologyCloseResult(layoutTabRef{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "agent-1"}, "keep", false, r.outcome, r.err))
		require.NoError(t, err)
		return string(out)
	}
	// confirmedJSON is the JSON result of the outcome, as the command printed
	// it when CloseTab returned the outcome in its reply.
	const confirmedJSON = `{"id":"agent-1","type":"agent","status":"ok","tombstoned":true,"worktree":"keep","worker_teardown":"confirmed","closed_subagent_ids":["child-1"]}`

	t.Run("the outcome arrives after the reply", func(t *testing.T) {
		feed := &closeOutcomeFeed{}
		sent := make(chan *leapmuxv1.CloseTabRequest, 1)
		call := func(_ string, in, _ proto.Message) error {
			sent <- in.(*leapmuxv1.CloseTabRequest)
			return nil
		}
		done := dispatch(t, call, closeWatchOf(t, feed))
		request := <-sent
		require.NotEmpty(t, request.GetCloseId(), "the request carries the close_id of the waiter")
		feed.report(request, outcome)

		r := await(t, done)
		require.NoError(t, r.err)
		assert.True(t, proto.Equal(outcome, r.outcome))
		assert.JSONEq(t, confirmedJSON, reported(t, r))
	})

	t.Run("an in-flight callback can deliver the outcome as the stream ends", func(t *testing.T) {
		requests := make(chan *leapmuxv1.CloseTabRequest, 1)
		call := func(_ string, in, _ proto.Message) error {
			requests <- in.(*leapmuxv1.CloseTabRequest)
			return nil
		}
		source := func(_ context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
			// UnregisterStream stops new deliveries without joining the callback
			// that already took this event from the channel.
			feed := &closeOutcomeFeed{}
			feed.report(<-requests, outcome)
			go onEvent(feed.finished[0])
			return nil
		}
		got := await(t, dispatch(t, call, closeOutcomeWatch{source: source, clock: testutil.NewQuartzMock(t)}))
		require.NoError(t, got.err)
		assert.True(t, proto.Equal(outcome, got.outcome))
	})

	t.Run("the watch subscribes again when the stream ends", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		feed := &closeOutcomeFeed{}
		var sessions atomic.Int32
		source := func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
			if sessions.Add(1) == 1 {
				return errors.New("the Worker ended the private event stream")
			}
			return feed.source(ctx, onEvent)
		}
		resubscribe := clock.Trap().NewTimer(closeOutcomeResubscribeTimerTag)
		defer resubscribe.Close()
		var calls []recordedWorkerCall
		done := dispatch(t, answeringWorkerCaller(&calls, feed, outcome), closeOutcomeWatch{source: source, clock: clock})

		timer := resubscribe.MustWait(ctx)
		timer.MustRelease(ctx)
		clock.Advance(timer.Duration).MustWait(ctx)

		r := await(t, done)
		require.NoError(t, r.err)
		assert.True(t, proto.Equal(outcome, r.outcome), "the bootstrap of the new subscription replays the outcome")
		assert.JSONEq(t, confirmedJSON, reported(t, r))
		assert.EqualValues(t, 2, sessions.Load())
	})

	t.Run("no outcome arrives within the client wait", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		feed := &closeOutcomeFeed{}
		wait := clock.Trap().NewTimer(closeOutcomeWaitTimerTag)
		defer wait.Close()
		call := func(string, proto.Message, proto.Message) error { return nil }
		done := dispatch(t, call, closeOutcomeWatch{source: feed.source, clock: clock})

		wait.MustWait(ctx).MustRelease(ctx)
		clock.Advance(contracts.TabCloseClientWait).MustWait(ctx)

		r := await(t, done)
		require.ErrorIs(t, r.err, errCloseOutcomeMissing)
		assert.JSONEq(t,
			`{"id":"agent-1","type":"agent","status":"partial_failure","tombstoned":true,"worktree":"keep","worker_teardown":"pending","worker_close_error":"unavailable: the Worker did not report the outcome of the close"}`,
			reported(t, r), "the JSON result carries the error code, as for every other Worker error")
	})

	t.Run("an outcome of another close of the same tab is ignored", func(t *testing.T) {
		feed := &closeOutcomeFeed{}
		earlier := &leapmuxv1.TabCloseOutcome{
			TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_PENDING, FailureMessage: "The Worker is still closing this tab",
		}
		feed.report(&leapmuxv1.CloseTabRequest{
			Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}, CloseId: "earlier-close",
		}, earlier)
		var calls []recordedWorkerCall
		done := dispatch(t, answeringWorkerCaller(&calls, feed, outcome), closeWatchOf(t, feed))

		r := await(t, done)
		require.NoError(t, r.err)
		assert.True(t, proto.Equal(outcome, r.outcome), "the command reports the outcome of its own close_id")
	})

	t.Run("ignores unrelated state updates before TabCloseFinished", func(t *testing.T) {
		feed := &closeOutcomeFeed{}
		sent := make(chan *leapmuxv1.CloseTabRequest, 1)
		call := func(_ string, in, _ proto.Message) error {
			sent <- in.(*leapmuxv1.CloseTabRequest)
			return nil
		}
		source := func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
			onEvent(&leapmuxv1.WorkerPrivateEvent{
				Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
					StateUpdate: &leapmuxv1.WorkerStateUpdate{
						Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
							BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{},
						},
					},
				},
			})
			return feed.source(ctx, onEvent)
		}
		done := dispatch(t, call, closeOutcomeWatch{source: source, clock: testutil.NewQuartzMock(t)})
		request := <-sent
		feed.report(request, outcome)

		r := await(t, done)
		require.NoError(t, r.err)
		assert.True(t, proto.Equal(outcome, r.outcome))
	})
}

// The watch of a close through the Hub subscribes on the channel that the
// close holds. A channel ends with its connection, so after the Hub connection
// dropped during a slow close, the watch must open a fresh channel: the
// bootstrap of that subscription replays the outcome that the Worker keeps.
// The closes of one topology close share one watch, and their subscriptions
// share the fresh channel.
func TestCloseOutcomeWatchOpensAFreshChannelAfterItsChannelEnded(t *testing.T) {
	workerID := fullTestID("worker-A")
	disp := &closeDispatcher{}
	harness := startHubChannelHarness(t, &recordingHub{workers: workerRows(workerID)}, disp)
	// Each post-quantum handshake is real work.
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	hub, err := control.NewClientForHub(harness.url)
	require.NoError(t, err)
	ch, err := hub.OpenE2EEChannel(ctx, context.Background(), workerID)
	require.NoError(t, err)
	t.Cleanup(ch.Close)
	harness.closeChannelSockets()
	select {
	case <-ch.Context().Done():
	case <-ctx.Done():
		require.FailNow(t, "the channel did not end with its socket")
	}

	outcome := &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED}
	disp.feed.report(&leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}, CloseId: "after-drop",
	}, outcome)

	const subscriptions = 2
	finished := make(chan *leapmuxv1.TabCloseFinished, subscriptions)
	ended := make(chan error, subscriptions)
	watch := newCloseOutcomeWatch(hub, workerCall{workerID: workerID, ch: ch})
	for range subscriptions {
		go func() {
			ended <- watch.source(ctx, func(evt *leapmuxv1.WorkerPrivateEvent) {
				if f := evt.GetStateUpdate().GetTabCloseFinished(); f != nil {
					finished <- f
				}
			})
		}()
	}

	for range subscriptions {
		select {
		case f := <-finished:
			assert.Equal(t, "after-drop", f.GetCloseId())
			assert.True(t, proto.Equal(outcome, f.GetOutcome()))
		case err := <-ended:
			require.FailNow(t, "a subscription ended without the outcome", "%v", err)
		case <-ctx.Done():
			require.FailNow(t, "the outcome did not arrive")
		}
	}
	assert.Equal(t, 2, harness.channelOpens(), "the subscriptions share one fresh channel")
}

func TestRunTabClose_ReviewedDiscardReportsAKeptBranch(t *testing.T) {
	const reason = "The branch moved to another commit before the Worker could delete it."
	tabID := fullTestID("kept-branch-discard")
	kind := leapmuxv1.TabType_TAB_TYPE_FILE
	state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
		tabOnWorker(tabID, "root-1", "worker-A", kind).st
	ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
	hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
	worker := &childCloseWorker{
		inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
			Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: "/repo/kept-wt"}},
			Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
				Tabs:               []*leapmuxv1.TabIdent{ident},
				CheckoutPath:       "/repo/kept-wt",
				Target:             leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
				RemovalSelectionId: "sel-kept-1",
				Disposition:        leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
			}},
		},
		removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "kept", KeptReason: reason},
		},
	}
	startSpawnIPC(t, hub, worker)

	out := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "discard")

	assert.Equal(t, cli.ExitFailure, out.Code, "a kept branch fails the discard")
	var env struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.Stdout), &env), "stdout: %s", out.Stdout)
	assert.Equal(t, "partial_failure", env.Data["status"])
	assert.Equal(t, "removed", env.Data["worktree_removal"])
	assert.Equal(t, "kept", env.Data["worktree_branch"])
	assert.Equal(t, "kept", env.Data["worktree_branch_removal"])
	assert.Equal(t, reason, env.Data["worktree_branch_kept_reason"])
}

func TestTabCloseResultRenderTextNamesTheBranch(t *testing.T) {
	render := func(t *testing.T, result *tabCloseResult) string {
		t.Helper()
		var out bytes.Buffer
		require.NoError(t, result.RenderText(&out))
		return out.String()
	}
	base := tabCloseResult{
		ID: "a1b2c3d4e5f6", Type: "file", Status: "ok", Worktree: "discard", Teardown: "confirmed",
		WorktreeRemoval: "removed", WorktreeBranch: "x",
	}

	deleted := base
	deleted.WorktreeBranchRemoval = "deleted"
	text := render(t, &deleted)
	assert.Contains(t, text, "(worktree: removed) (branch x: deleted)")
	assert.NotContains(t, text, "warning:")

	kept := base
	kept.Status, kept.WorktreeBranchRemoval, kept.WorktreeBranchKeptReason = "partial_failure", "kept", "Another worktree has this branch checked out."
	text = render(t, &kept)
	assert.Contains(t, text, "(worktree: removed) (branch x: kept)")
	assert.Contains(t, text, "warning: kept branch x: Another worktree has this branch checked out.\n")
	assert.True(t, kept.worktreeDiscardFailed(), "a kept branch fails the discard")
	assert.False(t, deleted.worktreeDiscardFailed())
}

func TestRunTabClose_ForceDiscardPolicy(t *testing.T) {
	t.Run("force without discard is usage error", func(t *testing.T) {
		tabID := fullTestID("force-without-discard")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
		hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
		worker := &childCloseWorker{}
		startSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+tabID, "--force").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--force requires --worktree discard")
		assert.Empty(t, worker.recordedRemoveReqs())

		f2 := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "keep", "--force").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f2.Message, "--force requires --worktree discard")
	})

	t.Run("discard without force refused when force reasons exist before CRDT submit", func(t *testing.T) {
		tabID := fullTestID("discard-needs-force")
		kind := leapmuxv1.TabType_TAB_TYPE_FILE
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", kind).st
		ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
		submitted := 0
		hub := &recordingHub{
			layout: state, canonicalPlacement: true, workers: workerRows("worker-A"),
			onExecuteCommands: func(ctx context.Context) ([]byte, error) {
				submitted++
				return tabCloseHub().onExecuteCommands(ctx)
			},
		}
		worker := &childCloseWorker{
			inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
				Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: "/repo/sub-wt"}},
				Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
					Tabs:               []*leapmuxv1.TabIdent{ident},
					CheckoutPath:       "/repo/sub-wt",
					Target:             leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
					RemovalSelectionId: "sel-sub-1",
					WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
						State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
							ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
								Reasons: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
							},
						},
					},
					Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
				}},
			},
		}
		startSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "discard").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, `Initialized submodule "vendor/lib"`)
		assert.Contains(t, strings.Join(f.Hints, " "), "--force")
		assert.Equal(t, 0, submitted, "must refuse before submitting CRDT tombstone batch")
		assert.Empty(t, worker.recordedRemoveReqs())
	})

	t.Run("discard with force forwards Force=true to RemoveReviewedWorktree", func(t *testing.T) {
		tabID := fullTestID("discard-with-force")
		kind := leapmuxv1.TabType_TAB_TYPE_FILE
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", kind).st
		ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
		hub := &recordingHub{layout: state, canonicalPlacement: true, workers: workerRows("worker-A"), onExecuteCommands: tabCloseHub().onExecuteCommands}
		worker := &childCloseWorker{
			inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
				Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: "/repo/sub-wt"}},
				Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
					Tabs:               []*leapmuxv1.TabIdent{ident},
					CheckoutPath:       "/repo/sub-wt",
					Target:             leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
					RemovalSelectionId: "sel-sub-force",
					WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
						State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
							ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
								Reasons: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
							},
						},
					},
					Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
				}},
			},
			removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
				Outcome: leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			},
		}
		startSpawnIPC(t, hub, worker)

		data := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "discard", "--force").Data(t)
		assert.Equal(t, "removed", data["worktree_removal"])
		reqs := worker.recordedRemoveReqs()
		require.Len(t, reqs, 1)
		assert.True(t, reqs[0].GetForce())
		assert.Equal(t, "sel-sub-force", reqs[0].GetRemovalSelectionId())
	})

	t.Run("discard with force still refused on hard block before CRDT submit", func(t *testing.T) {
		tabID := fullTestID("discard-hard-block")
		kind := leapmuxv1.TabType_TAB_TYPE_FILE
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", kind).st
		ident := &leapmuxv1.TabIdent{TabType: kind, TabId: tabID}
		submitted := 0
		hub := &recordingHub{
			layout: state, canonicalPlacement: true, workers: workerRows("worker-A"),
			onExecuteCommands: func(ctx context.Context) ([]byte, error) {
				submitted++
				return tabCloseHub().onExecuteCommands(ctx)
			},
		}
		worker := &childCloseWorker{
			inspectBatchResp: &leapmuxv1.InspectTabsCloseResponse{
				Items: []*leapmuxv1.TabCloseInspection{{Tab: ident, WorkingDir: "/repo/locked-wt"}},
				Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{
					Tabs:         []*leapmuxv1.TabIdent{ident},
					CheckoutPath: "/repo/locked-wt",
					Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
					WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
						State: &leapmuxv1.WorktreeRemovalVerdict_BlockedReason{
							BlockedReason: "This worktree is locked. Unlock it with `git worktree unlock` first.",
						},
					},
					Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED,
				}},
			},
		}
		startSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+tabID, "--worktree", "discard", "--force").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "locked")
		assert.Equal(t, 0, submitted)
		assert.Empty(t, worker.recordedRemoveReqs())
	})
}

func TestTabClose_BlocksPinnedTabsBeforeWorkerProbes(t *testing.T) {
	t.Run("direct pinned tab fails fast before worker probe", func(t *testing.T) {
		tabID := fullTestID("pinned-direct")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
		state.Tabs[0].Pinned = true
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state, canonicalPlacement: true}}
		worker := &childCloseWorker{}
		startCustomSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+tabID).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, tabID)
		assert.Empty(t, hub.submitted)
		assert.Empty(t, worker.inspectBatchReqs)
		assert.Empty(t, worker.closedTabs)
	})

	t.Run("layout-only blocks pinned stale tab before GetWorker", func(t *testing.T) {
		tabID := fullTestID("pinned-stale")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-gone", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
		state.Tabs[0].Pinned = true
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state, canonicalPlacement: true}}
		startCustomSpawnIPC(t, hub, nil)

		f := runControl(t, "tab", "close", "id:"+tabID, "--layout-only").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, tabID)
		assert.Empty(t, hub.submitted)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure)
	})

	t.Run("parent with pinned ordinary child fails fast", func(t *testing.T) {
		parentID := fullTestID("parent-unpin")
		childID := fullTestID("child-pinned")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(parentID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabOnWorker(childID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_TERMINAL).st
		state.Tabs[1].ParentTabId = parentID
		state.Tabs[1].Pinned = true
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state, canonicalPlacement: true}}
		worker := &childCloseWorker{}
		startCustomSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+parentID, "--worktree", "keep").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, childID)
		assert.Empty(t, hub.submitted)
		assert.Empty(t, worker.inspectBatchReqs)
	})

	t.Run("root agent with pinned native subagent fails fast", func(t *testing.T) {
		rootID := fullTestID("root-unpin")
		nativeID := fullTestID("native-pinned")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(rootID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabOnWorker(nativeID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).st
		state.Tabs[1].NativeRootAgentId = rootID
		state.Tabs[1].Pinned = true
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state, canonicalPlacement: true}}
		worker := &childCloseWorker{}
		startCustomSpawnIPC(t, hub, worker)

		f := runControl(t, "tab", "close", "id:"+rootID).requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, nativeID)
		assert.Empty(t, hub.submitted)
		assert.Empty(t, worker.inspectBatchReqs)
	})

	t.Run("layout-only blocks unpinned stale root agent with live pinned native subagent before GetWorker", func(t *testing.T) {
		rootID := fullTestID("stale-root-unpin")
		nativeID := fullTestID("stale-native-pin")
		state := newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(rootID, "root-1", "worker-gone", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabOnWorker(nativeID, "root-1", "worker-gone", leapmuxv1.TabType_TAB_TYPE_AGENT).st
		state.Tabs[1].NativeRootAgentId = rootID
		state.Tabs[1].Pinned = true
		hub := &cmdCaptureHub{recordingHub: &recordingHub{layout: state, canonicalPlacement: true}}
		startCustomSpawnIPC(t, hub, nil)

		f := runControl(t, "tab", "close", "id:"+rootID, "--layout-only").requireFailure(t, cli.CodeConflict)
		assert.Contains(t, f.Message, nativeID)
		assert.Empty(t, hub.submitted)
		assert.NotContains(t, hub.called(), leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure)
	})
}
