package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// childRoutingTestProvider keeps the real parser and supplies the routes this fixture exercises.
type childRoutingTestProvider struct{ agent.Provider }

func (childRoutingTestProvider) ChildCapabilities(optionmap.Map) agent.ChildCapabilities {
	return agent.ChildCapabilities{AcceptsMessages: true, AcceptsInterrupt: true}
}

func setupChildRoutingService(t *testing.T) (*Service, testRPCDispatcher, *testResponseWriter) {
	t.Helper()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	plugin := childRoutingTestProvider{Provider: testRegistry.Plugin(provider)}
	return setupTestService(t, withRegistry(registryWithPlugin(t, provider, plugin)))
}

// setupChildAgentTest provisions a root + child agent pair for child-routing
// tests. The child is linked to the root via a background-task registry row so
// queue dispatch and InterruptAgent can resolve (ownerID, rowKey). Returns the
// service, dispatcher, the child agent id, and the root agent id.
func setupChildAgentTest(t *testing.T) (*Service, testRPCDispatcher, string, string) {
	t.Helper()
	ctx := context.Background()
	svc, d, _ := setupChildRoutingService(t)

	// This fixture explicitly permits the direct child routes that these tests exercise.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	// EnsureChildAgent creates the child row + registry row in one idempotent
	// call; the returned id is the virtual child agent id.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-1", ProviderChildKey: "row-key-1", Title: "child task"})
	require.NoError(t, err)
	require.NotEmpty(t, childID)

	return svc, d, childID, "root-1"
}

// An owner process that is not running is a TRANSIENT condition: the Worker
// restarts the owner and the same input then delivers. The item stays QUEUED
// and only the queue pauses, so the user does not have to retry a message by
// hand because the agent was between processes.
func TestEnqueueAgentInputToChildOwnerNotRunningStaysInQueue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, childID, _ := setupChildAgentTest(t)

	w := newTestWriter()
	inputID := newTestAgentInputID()
	dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		InputId: inputID,
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		AgentId: childID,
		Text:    "hello child",
	}, w)
	require.Empty(t, w.errors)

	require.Eventually(t, func() bool {
		snapshot, err := svc.InputQueue.Snapshot(ctx, childID)
		return err == nil && len(snapshot.Items) == 1 &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED &&
			snapshot.Paused
	}, inputQueueWait, 10*time.Millisecond)
	msgs, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{
		AgentID: childID, Seq: 0,
	})
	require.NoError(t, err)
	require.Empty(t, msgs, "undelivered input must not enter the transcript")
}

// A subagent runs inside its owner's process, so it takes a message or control
// feedback only. The classifier rewrites "/clear" to a clear-context input,
// which a subagent can NEVER take -- so the enqueue itself must refuse it.
//
// Storing it and failing it at dispatch was worse than useless: the whole
// child queue paused, a retry classified the text the same way and failed
// again, and every message behind it stopped. The only escape was to delete
// the item.
func TestQueuedClearForChildIsRefusedAtEnqueue(t *testing.T) {
	t.Parallel()

	svc, d, childID, _ := setupChildAgentTest(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		InputId: newTestAgentInputID(),
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		AgentId: childID,
		Text:    "/clear",
	}, w)

	require.NotEmpty(t, w.errors, "the RPC states the refusal")
	snapshot, err := svc.InputQueue.Snapshot(context.Background(), childID)
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items, "a refused input is never stored")
	assert.False(t, snapshot.Paused, "and it never stops the queue")

	// A plain message still reaches the same child.
	plain := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		InputId: newTestAgentInputID(),
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		AgentId: childID,
		Text:    "hello child",
	}, plain)
	require.Empty(t, plain.errors)
}

// This test verifies that a transient registry miss leaves the child input failed.
func TestQueuedChildInputWaitsAsFailedWhenRegistryIsMissing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupChildRoutingService(t)

	// A root + a child agent with NO registry row linking them.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-x",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID:            "orphan-child",
		ParentAgentID: sql.NullString{String: "root-x", Valid: true},
		SpawnSpanID:   "span-x",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
		InputId: newTestAgentInputID(),
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		AgentId: "orphan-child",
		Text:    "hello",
	}, w)

	require.Empty(t, w.rejections())
	require.Eventually(t, func() bool {
		snapshot, err := svc.InputQueue.Snapshot(ctx, "orphan-child")
		return err == nil && len(snapshot.Items) == 1 &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
	}, inputQueueWait, 10*time.Millisecond)
}

// TestCloseAgentOnChildKeepsRowAndTranscript verifies closing a child tab is
// tab-only: the child row is NOT marked closed_at and the transcript + registry
// row survive.
func TestCloseAgentOnChildKeepsRowAndTranscript(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, childID, _ := setupChildAgentTest(t)

	// Seed a message into the child transcript so we can confirm it survives.
	_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:      "cm-1",
		AgentID: childID,
		Source:  leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content: []byte("keep me"),
	})
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab: agentTabIdent(childID),
	}, w)
	require.Empty(t, w.errors)

	// The child row must NOT be marked closed_at.
	child, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.False(t, child.ClosedAt.Valid, "closing a child tab must not stamp closed_at")

	// The transcript survives.
	msgs, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{
		AgentID: childID, Seq: 0,
	})
	require.NoError(t, err)
	require.Len(t, msgs, 1, "the child transcript survives a tab close")

	// The registry row survives too.
	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "root-1", Limit: 100,
	})
	require.NoError(t, err)
	require.NotEmpty(t, rows, "the registry row survives a child tab close")
}

// TestListAgentMessagesChildReturnsEmptyTasks is a lightweight cross-check that
// the present-snapshot contract for background tasks holds end-to-end for a
// registry-backed child. (The dedicated test in list_messages_anchor_test.go
// covers the present, empty snapshot against the root's seeded task in full.)
func TestListAgentMessagesChildReturnsEmptyTasks(t *testing.T) {
	t.Parallel()

	svc, d, childID, _ := setupChildAgentTest(t)

	// Seed a task on the ROOT so a leak would be observable on the child.
	require.NoError(t, newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX).
		UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "rtask", Kind: bgtask.KindShell, Title: "r", Status: bgtask.StatusRunning,
		}))

	// The root has a registry row; the child must not inherit it.
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{
		AgentId: childID,
		Anchor:  leapmuxv1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_LATEST,
		Limit:   10,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListAgentMessagesResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	require.NotNil(t, resp.GetBackgroundTasks(),
		"child LATEST page must carry a present snapshot, so the client overwrites stale state")
	assert.Empty(t, resp.GetBackgroundTasks().GetTasks(), "a child owns no registry")
}

// TestInterruptAgentOnChildRoutesViaChildInterrupter verifies InterruptAgent on a
// child agent routes through the child-steering path (Agents.InterruptChild on
// the owner) rather than interrupting the child id directly. The strongest
// feasible service-level assertions use the rejection dispositions unique to
// that path -- the direct-interrupt arm (owner not running, or a non-child
// target) produces NotFound for every case below, so observing any other
// disposition proves the routing went via Agents.InterruptChild(ownerID,
// rowKey):
//
//   - a RUNNING owner that does NOT implement ChildInterrupter makes the
//     Manager's capability check return ErrChildOperationUnsupported, which the
//     handler maps to FailedPrecondition "this subagent cannot be interrupted";
//   - a RUNNING owner that implements ChildInterrupter but holds no route to
//     the child returns ErrChildRouteNotReady, which the handler maps to
//     Unavailable "route is not ready ... retry";
//   - with no owner process at all, InterruptChild returns ErrAgentNotFound and
//     the handler reports NotFound "agent not found or not running".
func TestInterruptAgentOnChildRoutesViaChildInterrupter(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("runningOwnerWithoutChildInterrupterReportsFailedPrecondition", func(t *testing.T) {
		t.Parallel()
		svc, d, childID, rootID := setupChildAgentTest(t)

		// Start a mock owner process. agenttest.NonSteerable wraps
		// claudetest.StartEcho's claude.Agent through the Agent INTERFACE, so
		// the concrete type's optional child methods -- InterruptChild, which
		// Claude implements so a subagent tab can stop one -- are not promoted
		// and the Manager's ChildInterrupter assertion answers false. That
		// yields the unique FailedPrecondition disposition below.
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID:    rootID,
			WorkingDir: t.TempDir(),
			HomeDir:    t.TempDir(),
		}, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), agenttest.NonSteerable(claudetest.StartEcho))
		require.NoError(t, err)
		defer svc.Agents.StopAgent(rootID)

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{
			AgentId: childID,
		}, w)

		rejs := w.rejections()
		require.Len(t, rejs, 1, "the child-steering-unsupported path must reject")
		assert.Equal(t, int32(codes.FailedPrecondition), rejs[0].code,
			"ErrChildOperationUnsupported maps to FailedPrecondition, proving InterruptChild routing")
		assert.Contains(t, rejs[0].message, "cannot be interrupted")
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, childID)
		require.NoError(t, snapshotErr)
		assert.True(t, snapshot.Paused)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED, snapshot.PauseReason)
	})

	t.Run("runningOwnerWithUnreadyChildRouteReportsUnavailable", func(t *testing.T) {
		t.Parallel()
		svc, d, childID, rootID := setupChildAgentTest(t)

		// An UNWRAPPED claudetest.StartEcho is a claude.Agent, which implements
		// ChildInterrupter: a subagent's tab stops one through the stop_task
		// control_request. The mock process never announced a task_started, so
		// the owner's task index holds no route to this child and InterruptChild
		// reports ErrChildRouteNotReady -- the retryable disposition, unique to
		// the child path.
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID:    rootID,
			WorkingDir: t.TempDir(),
			HomeDir:    t.TempDir(),
		}, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
		require.NoError(t, err)
		defer svc.Agents.StopAgent(rootID)

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{
			AgentId: childID,
		}, w)

		rejs := w.rejections()
		require.Len(t, rejs, 1, "an unready child route must reject with a retryable disposition")
		assert.Equal(t, int32(codes.Unavailable), rejs[0].code,
			"ErrChildRouteNotReady maps to Unavailable, proving InterruptChild routing")
		assert.Contains(t, rejs[0].message, "route is not ready")
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, childID)
		require.NoError(t, snapshotErr)
		assert.True(t, snapshot.Paused)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED, snapshot.PauseReason)
	})

	t.Run("ownerNotRunningReportsNotFoundViaChildPath", func(t *testing.T) {
		t.Parallel()
		// No mock owner is registered, so Agents.InterruptChild(ownerID, rowKey)
		// returns ErrAgentNotFound (the owner has no process); the handler maps
		// that to NotFound. This is the child-routing NotFound arm -- a direct
		// Interrupt on a non-child root id would only run AFTER the
		// ParentAgentID check, which this child never reaches.
		svc, d, childID, _ := setupChildAgentTest(t)

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{
			AgentId: childID,
		}, w)

		rejs := w.rejections()
		require.Len(t, rejs, 1)
		assert.Equal(t, int32(codes.NotFound), rejs[0].code,
			"owner-not-running routes through InterruptChild -> ErrAgentNotFound -> NotFound")
		assert.Contains(t, rejs[0].message, "not found or not running")
		snapshot, snapshotErr := svc.InputQueue.Snapshot(ctx, childID)
		require.NoError(t, snapshotErr)
		assert.True(t, snapshot.Paused)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED, snapshot.PauseReason)
	})
}

// TestEnsureAgentRunningRefusesChildAgent verifies that a child agent (a
// subagent transcript) is refused on the raw-control surface. SendAgentRawMessage
// rejects children with FailedPrecondition ("this subagent cannot be messaged")
// before any process spawn -- a child never owns a process. This guards the
// ensureAgentRunning choke point indirectly: SendAgentRawMessage is the
// dispatchable entry that refuses children at the service boundary.
func TestEnsureAgentRunningRefusesChildAgent(t *testing.T) {
	t.Parallel()

	_, d, childID, _ := setupChildAgentTest(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{
		AgentId: childID,
		Content: `{"jsonrpc":"2.0","method":"session/interrupt"}`,
	}, w)

	rejs := w.rejections()
	require.Len(t, rejs, 1, "a child agent must be refused on the raw-control surface")
	assert.Equal(t, int32(codes.FailedPrecondition), rejs[0].code)
	assert.Contains(t, rejs[0].message, "subagent cannot be messaged",
		"the rejection message must explain the child has no process of its own")
}

// TestUpdateAgentSettingsRejectsChildAgent verifies a settings change against a
// virtual child is rejected before the database write. A child has no
// process and no settings of its own (it inherits the owner's), so persisting
// divergent options to the child row would store options no live process honors.
func TestUpdateAgentSettingsRejectsChildAgent(t *testing.T) {
	t.Parallel()

	_, d, childID, _ := setupChildAgentTest(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
		AgentId: childID,
		Settings: &leapmuxv1.AgentSettings{
			Options: map[string]string{"model": "gpt-5"},
		},
	}, w)

	rejs := w.rejections()
	require.Len(t, rejs, 1, "a child agent must reject settings changes")
	assert.Equal(t, int32(codes.FailedPrecondition), rejs[0].code)
	assert.Contains(t, rejs[0].message, "subagent",
		"the rejection message must explain a child has no settings of its own")
}

// TestAgentToProto_RootAgentIdResolved verifies agentToProto stamps the
// root_agent_id wire field: a root maps to its own id, a child maps to the
// resolved root owner. The frontend reads the registry owner and the NOTIFY
// subscription from this field instead of walking a client-side chain.
func TestAgentToProto_RootAgentIdResolved(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, childID, rootID := setupChildAgentTest(t)

	rootRow, err := svc.Queries.GetAgentByID(ctx, rootID)
	require.NoError(t, err)
	rootInfo := svc.agentToProto(&rootRow, agentLiveness{}, nil)
	assert.Equal(t, rootID, rootInfo.GetRootAgentId(), "a root's root_agent_id is its own id")

	childRow, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	childInfo := svc.agentToProto(&childRow, agentLiveness{}, nil)
	assert.Equal(t, rootID, childInfo.GetRootAgentId(),
		"a child's root_agent_id resolves up the parent chain to the root owner")
}

// TestAgentToProto_ChildCapabilitiesFollowTheProvider pins what a child tab may
// do, per provider: send a message (accepts_messages) and interrupt its turn
// (accepts_interrupt). A root accepts both. The expected values state each
// provider's native child operations independently from its plugin.
func TestAgentToProto_ChildCapabilitiesFollowTheProvider(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider              leapmuxv1.AgentProvider
		acceptsMessages       bool
		acceptsChildInterrupt bool
	}{
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false, true},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_KIMI_CODE, true, false},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, true, true},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_QWEN_CODE, false, true},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE, true, false},
		{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, false, true},
	} {
		t.Run(tc.provider.String(), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, _, _ := setupTestService(t)
			rootID := "root-" + tc.provider.String()
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID: rootID, WorkingDir: t.TempDir(), AgentProvider: tc.provider,
			}))
			childID, err := newTestRootOutputSink(t, svc.Output, rootID, tc.provider).EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "spawn-span-1", ProviderChildKey: "row-key-1", Title: "child task"})
			require.NoError(t, err)

			rootRow, err := svc.Queries.GetAgentByID(ctx, rootID)
			require.NoError(t, err)
			rootInfo := svc.agentToProto(&rootRow, agentLiveness{}, nil)
			assert.True(t, rootInfo.GetAcceptsMessages(), "a root accepts a message")
			assert.True(t, rootInfo.GetAcceptsInterrupt(), "a root accepts an interrupt")

			childRow, err := svc.Queries.GetAgentByID(ctx, childID)
			require.NoError(t, err)
			childInfo := svc.agentToProto(&childRow, agentLiveness{}, nil)
			assert.Equal(t, tc.acceptsMessages, childInfo.GetAcceptsMessages(), "accepts_messages of a child")
			assert.Equal(t, tc.acceptsChildInterrupt, childInfo.GetAcceptsInterrupt(), "accepts_interrupt of a child")
		})
	}
}

// TestCloseAgentOnRootClosesDescendantsAndMarksTasksStopped verifies closing a
// ROOT agent tears down the whole tree: every descendant child row is stamped
// closed_at (via ListAgentTreeIDs + CloseAgent), each descendant's span tracker
// is cleaned up (CleanupAgent), and each background-task row of the root that
// is still active gets the final status 'stopped' (MarkAgentBackgroundTasksExited
// with stopped=true). This mirrors the existing child-close test but exercises the
// ROOT close path in closeAgentTabCommon.rootTeardown/rootClose.
func TestCloseAgentOnRootClosesDescendantsAndMarksTasksStopped(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, childID, rootID := setupChildAgentTest(t)

	// Seed an ACTIVE registry row under the root so the 'stopped' final-status write
	// is observable. setupChildAgentTest already inserted the spawn row via
	// EnsureChildAgent; assert it is present and active, then add a second
	// running shell row to exercise a non-subagent active row too.
	require.NoError(t, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX).
		UpsertBackgroundTask(bgtask.Upsert{
			RowKey: "bg-shell-1", Kind: bgtask.KindShell, Title: "bg shell",
			Status: bgtask.StatusRunning,
		}))

	rowsBefore, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: rootID, Limit: 100,
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(rowsBefore), 2, "spawn row + seeded shell row")
	hasActiveBefore := false
	for _, r := range rowsBefore {
		if !bgtask.Status(r.Status).IsFinished() {
			hasActiveBefore = true
		}
	}
	require.True(t, hasActiveBefore, "there must be at least one active row before the close")

	// Precondition: neither row is closed yet.
	rootBefore, err := svc.Queries.GetAgentByID(ctx, rootID)
	require.NoError(t, err)
	require.False(t, rootBefore.ClosedAt.Valid, "root must start open")
	childBefore, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	require.False(t, childBefore.ClosedAt.Valid, "child must start open")

	// Close the ROOT (not the child tab). This drives rootTeardown +
	// rootClose: CloseAgent over the whole tree id list, CleanupAgent per
	// descendant, and MarkAgentBackgroundTasksExited(root, stopped=true).
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
		Tab: agentTabIdent(rootID),
	}, w)
	require.Empty(t, w.errors, "CloseTab on the root must succeed")

	// Both the root and the descendant child are stamped closed_at.
	rootAfter, err := svc.Queries.GetAgentByID(ctx, rootID)
	require.NoError(t, err)
	assert.True(t, rootAfter.ClosedAt.Valid, "closing the root must stamp closed_at on the root")
	childAfter, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.True(t, childAfter.ClosedAt.Valid,
		"closing the root must stamp closed_at on every descendant child too")

	// Every background-task row owned by the root is now final, and the
	// previously-active rows are 'stopped' (the explicit-close disposition).
	rowsAfter, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: rootID, Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, rowsAfter, len(rowsBefore),
		"rows are retained (not deleted) -- only given a final status")
	for _, r := range rowsAfter {
		status := bgtask.Status(r.Status)
		assert.True(t, status.IsFinished(),
			"row %s must be final after root close, got %s", r.RowKey, bgtask.Status(r.Status))
		if r.RowKey == "bg-shell-1" {
			assert.Equal(t, bgtask.StatusStopped, status,
				"the active shell row must be given a final status as 'stopped' (explicit close)")
		}
	}
}

// TestCloseAgentReportsDescendantTabsToTheCaller verifies CloseTab tells the
// caller which subagent tabs went with the one it closed.
//
// An agent id IS its tab id, and only the worker holds the parent chain, so a
// client cannot work this out for itself: the CRDT's TabRecord carries no
// parent link. Without the answer, `leapmux control tab close <root>` retires
// the root and leaves every subagent tab behind -- a transcript nothing can add
// to, hanging off a parent row that is gone.
func TestCloseAgentReportsDescendantTabsToTheCaller(t *testing.T) {
	t.Parallel()

	svc, d, childID, rootID := setupChildAgentTest(t)

	// A grandchild, so the answer is the whole subtree rather than one level.
	childSink := requireRootOutputSink(t, svc.Output, rootID).ChildSink(childID)
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-2", ProviderChildKey: "row-key-2", Title: "grandchild task"})
	require.NoError(t, err)
	require.NotEmpty(t, grandchildID)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(rootID)}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.CloseTabResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.ElementsMatch(t, []string{childID, grandchildID}, resp.GetDescendantAgentIds(),
		"every subagent below the closed agent is reported, at any depth")
	assert.NotContains(t, resp.GetDescendantAgentIds(), rootID,
		"the closed agent itself is the caller's own tab, not a descendant")
}

// The subtree is reported by the INSPECT too, and that is what lets a client
// order the tombstones.
//
// A client that learns the ids only from CloseTab must tombstone the parent
// first, because it has nothing else to go on until the response lands. Every
// peer then briefly promotes the orphaned children to top-level rows claiming a
// lineage the user can no longer see -- and for a close that removes a worktree,
// "briefly" is the whole teardown. Reported here, the client submits children
// and parent in one ordered batch before any of that starts.
func TestInspectLastTabCloseReportsTheSubtreeSoAClientCanOrderIt(t *testing.T) {
	t.Parallel()

	svc, d, childID, rootID := setupChildAgentTest(t)
	childSink := requireRootOutputSink(t, svc.Output, rootID).ChildSink(childID)
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-2", ProviderChildKey: "row-key-2", Title: "grandchild task"})
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.InspectLastTabCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.ElementsMatch(t, []string{childID, grandchildID}, resp.GetDescendantAgentIds(),
		"every subagent below the tab, at any depth, before the close runs")
	assert.NotContains(t, resp.GetDescendantAgentIds(), rootID,
		"the tab being closed is the caller's own, not a descendant")
}

// Only an AGENT tab owns subagents. Answering for any other type would hand the
// client ids to tombstone that belong to nothing.
func TestInspectLastTabCloseReportsNoSubtreeForANonAgentTab(t *testing.T) {
	t.Parallel()

	_, d, _, rootID := setupChildAgentTest(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: rootID}}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.InspectLastTabCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Empty(t, resp.GetDescendantAgentIds())
}

// The child close is UI-only on the worker -- no teardown, no closed_at -- but
// the child's OWN subagents still go with its tab, so the report is owed there
// too. This is the branch that returns before any teardown runs.
func TestCloseAgentOnChildStillReportsItsOwnDescendants(t *testing.T) {
	t.Parallel()

	svc, d, childID, rootID := setupChildAgentTest(t)
	childSink := requireRootOutputSink(t, svc.Output, rootID).ChildSink(childID)
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-2", ProviderChildKey: "row-key-2", Title: "grandchild task"})
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(childID)}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.CloseTabResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Equal(t, []string{grandchildID}, resp.GetDescendantAgentIds())

	// ...and the child close is still UI-only: no closed_at on the child row.
	childRow, err := svc.Queries.GetAgentByID(context.Background(), childID)
	require.NoError(t, err)
	assert.False(t, childRow.ClosedAt.Valid, "a child close stamps no closed_at")
}

// An agent with no subagents reports none, rather than a one-element list
// that holds its own id -- a caller that tombstoned that would close the tab twice.
func TestCloseAgentReportsNoDescendantsForALeafAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "leaf-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent("leaf-1")}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.CloseTabResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Empty(t, resp.GetDescendantAgentIds())
}

// A child that accepts messages follows its owner's steering: its queued
// input can join the owner's running turn. A child never offers Preempt, and a
// child whose owner does not run has no turn for the input to join.
func TestChildQueuedInputDispatchFollowsItsOwnersSteering(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, childID, rootID := setupChildAgentTest(t)
	child, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.Equal(t, queueHeadNone, svc.queuedInputDispatch(&child, true),
		"a child whose owner does not run has no turn to join")

	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: rootID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(rootID) })
	require.True(t, svc.Agents.SupportsSteering(rootID), "the mock owner must expose regular steering")

	assert.Equal(t, queueHeadSteer, svc.queuedInputDispatch(&child, true))
	assert.Equal(t, queueHeadNone, svc.queuedInputDispatch(&child, false),
		"a status that says the child does not run offers no dispatch")
	assert.Equal(t, queueHeadSteer, svc.agentToProto(&child, agentLiveness{running: true}, nil).GetQueuedInputDispatch(),
		"the listing states the same dispatch the status changes carry")
}
