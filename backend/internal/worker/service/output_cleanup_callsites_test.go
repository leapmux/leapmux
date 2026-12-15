package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// These tests pin the contract that every agent-process stop path drives
// OutputHandler.ClearAgentRuntimeState — the helper is unit-tested
// elsewhere; here we prove each call site actually reaches it. A
// regression that drops one of those calls would let stale
// control_requests survive the process restart and reappear on the next
// WatchEvents subscribe.

// seedPendingControlRequest creates a DB row + starts a PrivateEvents controls
// recorder and returns the request ID and recorder, ready for assertions on cleanup behavior.
func seedPendingControlRequest(t *testing.T, ctx context.Context, svc *Service, w *testResponseWriter, agentID, workspaceID string) (string, *privateEventRecorder) {
	t.Helper()

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            agentID,
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	requestID := "req-" + agentID
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:   agentID,
		RequestID: requestID,
		Payload:   []byte(`{"jsonrpc":"2.0","id":1,"method":"tool/permission"}`),
	})

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	initial, ok := bootstrapAgentControls(rec, agentID)
	require.True(t, ok, "expected bootstrap AgentControlsState for %s", agentID)
	require.Contains(t, controlRequestIDs(initial), requestID)

	registerAgentWatch(svc, w.channelID, agentID, w)
	return requestID, rec
}

func assertControlRequestsCleared(t *testing.T, ctx context.Context, svc *Service, rec *privateEventRecorder, agentID, expectedRequestID string) {
	t.Helper()

	rows, err := svc.Output.ListControlRequests(ctx, agentID)
	require.NoError(t, err)
	assert.Empty(t, rows, "pending control requests should be deleted")

	testutil.AssertEventually(t, func() bool {
		ctrl, ok := latestLiveAgentControls(rec, agentID)
		if !ok {
			return false
		}
		for _, req := range ctrl.GetRequests() {
			if req.GetRequestId() == expectedRequestID {
				return false
			}
		}
		return len(ctrl.GetRequests()) == 0
	}, "expected live AgentControlsState clearing request %s", expectedRequestID)
}

// TestCloseAgent_ClearsPendingControlRequests proves that the stop
// callback of a CloseTab for an agent tab drives ClearAgentRuntimeState. A
// regression dropping the call from closeAgentTabCommon (close_tab.go) would
// leave stale rows that the next WatchEvents replay would re-emit as
// unanswerable prompts.
func TestCloseAgent_ClearsPendingControlRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	requestID, rec := seedPendingControlRequest(t, ctx, svc, w, "agent-close", "ws-1")

	closeTabAndWait(t, svc, d, &leapmuxv1.CloseTabRequest{
		Tab: agentTabIdent("agent-close"),
	})
	assertControlRequestsCleared(t, ctx, svc, rec, "agent-close", requestID)
}

// TestInitiatePlanExecutionRestart_ClearsPendingControlRequests proves
// the plan-approval restart path drives ClearAgentRuntimeState before
// the new subprocess starts. The new process has its own request_id
// namespace, so any stale row would be unanswerable by it.
func TestInitiatePlanExecutionRestart_ClearsPendingControlRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	defer drainAllInFlight(svc)

	// Mock a successful restart so the test exercises only the cleanup
	// path, not a real Claude Code subprocess.
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return map[string]string{}, nil
	}

	requestID, rec := seedPendingControlRequest(t, ctx, svc, w, "agent-plan", "ws-1")
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-plan")
	require.NoError(t, err)

	require.NoError(t, svc.initiatePlanExecutionRestart(dbAgent.ID, contracts.ClaudeModeDefault))

	assertControlRequestsCleared(t, ctx, svc, rec, "agent-plan", requestID)
}

// TestHandleClearContext_ClearsPendingControlRequests proves the /clear
// command drives ClearAgentRuntimeState before restarting the agent
// with a fresh context.
func TestHandleClearContext_ClearsPendingControlRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	defer drainAllInFlight(svc)

	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return map[string]string{}, nil
	}

	requestID, rec := seedPendingControlRequest(t, ctx, svc, w, "agent-clear", "ws-1")

	clearFinish, clearErr := svc.prepareClearContext("agent-clear")
	require.NoError(t, clearErr)
	clearFinish()

	assertControlRequestsCleared(t, ctx, svc, rec, "agent-clear", requestID)
}

// TestSubprocessCrash_DropsPendingControlRequests wires the runner-style
// onExit handler and proves a subprocess exit (graceful or otherwise)
// drops the dying process's pending control_requests. This is the only place
// outside an explicit RPC where stale request rows could survive into the next
// session, so the chain {Manager.startAgentWith Wait goroutine → onExit →
// ClearPendingControlRequests} is the sole guard. The handler deliberately does
// NOT run the full ClearAgentRuntimeState: a relaunch fires this same onExit, and
// the in-memory notification thread must survive it (see
// TestRelaunchOnExitPreservesNotificationThread).
func TestSubprocessCrash_DropsPendingControlRequests(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	defer drainAllInFlight(svc)

	// Mirror runner.go's wiring: every subprocess exit drops pending control
	// requests against svc.Output (without the in-memory tracker cleanup).
	cleared := make(chan string, 1)
	svc.Agents.SetOnExit(func(processExit agent.ProcessExit) {
		agentID := processExit.AgentID

		svc.Output.ClearPendingControlRequests(agentID)
		cleared <- agentID
	})

	requestID, rec := seedPendingControlRequest(t, ctx, svc, w, "agent-crash", "ws-1")

	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID:    "agent-crash",
		Options:    map[string]string{agent.OptionIDModel: "test"},
		WorkingDir: t.TempDir(),
	}, newTestRootOutputSink(t, svc.Output, "agent-crash", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)

	svc.Agents.StopAgent("agent-crash")

	select {
	case got := <-cleared:
		assert.Equal(t, "agent-crash", got)
	case <-time.After(2 * time.Second):
		t.Fatal("onExit handler never fired after subprocess stop")
	}

	assertControlRequestsCleared(t, ctx, svc, rec, "agent-crash", requestID)
}
