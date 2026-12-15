package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// TestClearAgentRuntimeState_DeletesPendingAndBroadcastsCancels covers the
// crash / stop cleanup contract: every pending control_request row for the
// agent must be deleted from the DB, and an empty AgentControlsState must be
// published over PrivateEvents so any still-connected tabs drop the prompt
// without waiting for a reconnect-and-replay round trip.
func TestClearAgentRuntimeState_DeletesPendingAndBroadcastsCancels(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	// Two pending requests so we can verify both get cancelled.
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", Payload: []byte(`{"a":1}`),
	})
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-2", Payload: []byte(`{"b":2}`), NonBlocking: true,
	})

	// Subscribe to controls on PrivateEvents and verify both requests appear in bootstrap.
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	initial, ok := bootstrapAgentControls(rec, "agent-1")
	require.True(t, ok, "expected bootstrap AgentControlsState for agent-1")
	assert.ElementsMatch(t, []string{"req-1", "req-2"}, controlRequestIDs(initial))

	registerAgentWatch(svc, "test-ch", "agent-1", w)

	svc.Output.ClearAgentRuntimeState("agent-1")

	// Pending requests are gone from both memory and SQLite.
	remaining, err := svc.Output.ListControlRequests(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, remaining, "expected all control requests to be deleted")

	// Live PrivateEvents update clears both previously pending prompts.
	testutil.AssertEventually(t, func() bool {
		ctrl, ok := latestLiveAgentControls(rec, "agent-1")
		return ok && len(ctrl.GetRequests()) == 0
	}, "expected live empty AgentControlsState after ClearAgentRuntimeState")
}

// TestClearAgentRuntimeState_NoPendingIsNoOp ensures the helper is safe to
// call on agents with nothing to clean up — the common case for stop paths
// that fire on every CloseTab / restart regardless of whether a prompt
// was open.
func TestClearAgentRuntimeState_NoPendingIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-empty",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)
	registerAgentWatch(svc, "test-ch", "agent-empty", w)

	svc.Output.ClearAgentRuntimeState("agent-empty")

	remaining, err := svc.Output.ListControlRequests(ctx, "agent-empty")
	require.NoError(t, err)
	assert.Empty(t, remaining)
	assert.Empty(t, w.streamsSnapshot(), "expected no WatchEvents frames when nothing was pending")
	for _, evt := range rec.snapshot() {
		if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == "agent-empty" {
			assert.Empty(t, ctrl.GetRequests())
		}
	}
}

func bootstrapAgentControls(rec *privateEventRecorder, agentID string) (*leapmuxv1.AgentControlsState, bool) {
	var found *leapmuxv1.AgentControlsState
	for _, evt := range rec.snapshot() {
		if evt.GetStateUpdate().GetBootstrapComplete() != nil {
			break
		}
		if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == agentID {
			found = ctrl
		}
	}
	return found, found != nil
}

func latestLiveAgentControls(rec *privateEventRecorder, agentID string) (*leapmuxv1.AgentControlsState, bool) {
	afterBootstrap := false
	var found *leapmuxv1.AgentControlsState
	for _, evt := range rec.snapshot() {
		if evt.GetStateUpdate().GetBootstrapComplete() != nil {
			afterBootstrap = true
			continue
		}
		if !afterBootstrap {
			continue
		}
		if ctrl := evt.GetStateUpdate().GetAgentControls(); ctrl != nil && ctrl.GetAgentId() == agentID {
			found = ctrl
		}
	}
	return found, found != nil
}

func controlRequestIDs(ctrl *leapmuxv1.AgentControlsState) []string {
	ids := make([]string, 0, len(ctrl.GetRequests()))
	for _, req := range ctrl.GetRequests() {
		ids = append(ids, req.GetRequestId())
	}
	return ids
}
