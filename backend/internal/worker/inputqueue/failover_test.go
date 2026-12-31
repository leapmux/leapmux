package inputqueue

import (
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestMigrateQueueForFailover_PreservesScheduledInputAndReceipt(t *testing.T) {
	t.Parallel()
	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	schedule := time.Now().UTC().Add(time.Hour).Truncate(time.Millisecond)
	sourceInput := NewItem{
		ID: "queued", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "inspect the results", ScheduledAt: &schedule,
		Attachments: []Attachment{{Filename: "results.txt", MimeType: "text/plain", Data: []byte("results")}},
	}
	_, err := queue.Enqueue(ctx, sourceInput)
	require.NoError(t, err)
	_, err = queue.SetPaused(ctx, "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	require.Equal(t, FailoverQueueTransfer{Migrated: 1}, transfer)
	require.NoError(t, tx.Commit())

	old, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, old.Items)
	newState, err := queue.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, newState.Items, 1)
	assert.Equal(t, "queued", newState.Items[0].ID)
	assert.Equal(t, schedule, *newState.Items[0].ScheduledAt)
	assert.True(t, newState.Paused)

	sourceInput.AgentID = "successor"
	replayed, err := queue.Enqueue(ctx, sourceInput)
	require.NoError(t, err)
	assert.Len(t, replayed.Items, 1)
	sourceInput.Text = "different request"
	_, err = queue.Enqueue(ctx, sourceInput)
	assert.ErrorIs(t, err, ErrConflict)

	_, text, attachments, err := queue.BeginEdit(ctx, "successor", sourceInput.ID, "editor", false)
	require.NoError(t, err)
	assert.Equal(t, "inspect the results", text)
	require.Len(t, attachments, 1)
	assert.Equal(t, "results.txt", attachments[0].Filename)
	assert.Equal(t, "text/plain", attachments[0].MimeType)
	assert.Equal(t, []byte("results"), attachments[0].Data)
}

func TestMigrateQueueForFailover_EmptySourcePreservesStagedHandoff(t *testing.T) {
	t.Parallel()

	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := queue.Enqueue(ctx, NewItem{
		ID: "handoff", AgentID: "successor", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "Continue the review.",
	})
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	assert.Equal(t, FailoverQueueTransfer{}, transfer)
	require.NoError(t, tx.Commit())

	source, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, source.Items)
	successor, err := queue.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, successor.Items, 1)
	assert.Equal(t, "handoff", successor.Items[0].ID)
	assert.Equal(t, "Continue the review.", successor.Items[0].TextPreview)
	assert.False(t, successor.Paused)
}

func TestMigrateQueueForFailover_DoesNotStrandPortableInputBehindOldApproval(t *testing.T) {
	t.Parallel()

	database, queue := newStoreFixture(t)
	ctx := t.Context()
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := queue.Enqueue(ctx, NewItem{
		ID: "approval", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		Text: "Execute the approved plan.", PrepareContext: true,
	})
	require.NoError(t, err)
	require.NoError(t, dbtest.StoreControlResponse(ctx, database, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "plan-request", ClaimToken: "claim",
		State:   leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED,
		InputID: "approval", PlanApprovalSettings: []byte(`{"clearContext":true}`),
	}))
	_, err = queue.Enqueue(ctx, NewItem{
		ID: "message", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text: "Summarize the changes.",
	})
	require.NoError(t, err)

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := queue.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	require.Equal(t, FailoverQueueTransfer{Migrated: 1, Undelivered: 1}, transfer)
	require.NoError(t, tx.Commit())

	source, err := queue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, source.Items, 1)
	assert.Equal(t, "approval", source.Items[0].ID)
	prepared, _, err := queue.PrepareDispatch(ctx, "successor", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	assert.Equal(t, "message", prepared.Item.ID)
}

func TestFailoverRefusesPublicQueueMutationsBeforeSuccessorAdmission(t *testing.T) {
	t.Parallel()

	database, store := newStoreFixture(t)
	ctx := t.Context()
	queries := db.New(database)
	require.NoError(t, queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	store.SetCreationScope(func() (string, string, string, bool) {
		return "owner", "worker", "hub", true
	})
	manager := NewManager(store, &recordingDispatcher{}, NopObserver{})
	t.Cleanup(manager.StopAndWait)
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	for _, inputID := range []string{"first", "second"} {
		_, err := store.Enqueue(ctx, NewItem{
			AgentID: "agent-1", ID: inputID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: inputID,
		})
		require.NoError(t, err)
	}
	require.NoError(t, manager.AdmitFailover(ctx, "agent-1", func() error {
		return queries.CreateAgentFailover(ctx, db.CreateAgentFailoverParams{
			ID: "failover", RequestID: "request", OwnerUserID: "owner", WorkerID: "worker", HubAuthorityID: "hub",
			OldAgentID: "agent-1", NewAgentID: "successor", TargetProvider: int64(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX),
			State: int64(leapmuxv1.AgentFailoverState_AGENT_FAILOVER_STATE_HUB_REPLACED), RequestPayload: []byte{},
		})
	}))
	require.NoError(t, manager.MigrateQueueForFailover(ctx, "agent-1", "successor", func(*sql.Tx, FailoverQueueTransfer) error {
		return nil
	}))

	_, _, _, err = manager.BeginEdit(ctx, "successor", "first", "client", false)
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Update(ctx, UpdateRequest{AgentID: "successor", InputID: "first", ClientID: "client", Text: "changed"})
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.CancelEdit(ctx, "successor", "first", "client")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Move(ctx, "successor", "second", "first")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Delete(ctx, "successor", "first")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Advance(ctx, "successor", func(string) bool { return false })
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Retry(ctx, "successor", "first", true)
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Steer(ctx, "successor", "first")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Preempt(ctx, "successor", "first")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = manager.Enqueue(ctx, NewItem{
		AgentID: "successor", ID: "new-input", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "new",
	})
	assert.ErrorIs(t, err, ErrConflict)
	_, receipt, err := manager.EnqueueWithReceipt(ctx, NewItem{
		AgentID: "successor", ID: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "first",
	})
	assert.NoError(t, err)
	assert.False(t, receipt.Added)

	for _, agentID := range []string{"agent-1", "successor"} {
		_, err := manager.SetPaused(ctx, agentID, false)
		assert.ErrorIs(t, err, ErrConflict)
		snapshot, err := manager.Snapshot(ctx, agentID)
		require.NoError(t, err)
		assert.True(t, snapshot.Paused, "failover must preserve the manual pause of %s", agentID)
	}
	_, err = queries.UpdateAgentFailoverState(ctx, db.UpdateAgentFailoverStateParams{
		ID: "failover", PreviousState: int64(leapmuxv1.AgentFailoverState_AGENT_FAILOVER_STATE_HUB_REPLACED),
		NextState: int64(leapmuxv1.AgentFailoverState_AGENT_FAILOVER_STATE_COMPLETED),
	})
	require.NoError(t, err)
	snapshot, err := manager.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 2)
	assert.Equal(t, "first", snapshot.Items[0].ID)
	_, err = manager.Delete(ctx, "successor", "first")
	require.NoError(t, err)
	snapshot, err = manager.SetPaused(ctx, "successor", false)
	require.NoError(t, err)
	assert.False(t, snapshot.Paused)
}

func TestMigrateQueueForFailover_RearmsTheSuccessorTimerForMixedInput(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	database := newQueueDatabase(t)
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	clock.Set(priorityBaseTime())
	store := NewStore(database, clock)
	dispatcher := &recordingDispatcher{}
	manager := NewManager(store, dispatcher, NopObserver{})
	t.Cleanup(manager.StopAndWait)
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	scheduledAt := clock.Now().Add(time.Minute)
	sender := &AgentSender{TabID: "peer", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}
	inputs := []NewItem{
		{ID: "first", Text: "First message", Attachments: []Attachment{{Filename: "review.txt", MimeType: "text/plain", Data: []byte("review")}}},
		{ID: "agent-message", Text: "The peer's observations", Sender: sender},
		{ID: "scheduled", Text: "Inspect the result", ScheduledAt: &scheduledAt},
		{ID: "approval", Text: "Execute the plan", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION, PrepareContext: true},
		{ID: "last", Text: "Last message"},
	}
	for i := range inputs {
		inputs[i].AgentID = "agent-1"
		if inputs[i].Kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_UNSPECIFIED {
			inputs[i].Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
		}
		_, err := manager.Enqueue(ctx, inputs[i])
		require.NoError(t, err)
	}
	require.NoError(t, dbtest.StoreControlResponse(ctx, database, db.ControlResponseAnswer{
		AgentID: "agent-1", RequestID: "plan-request", ClaimToken: "claim",
		State: leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED, InputID: "approval",
		PlanApprovalSettings: []byte(`{"clearContext":true}`),
	}))
	_, err = store.Enqueue(ctx, NewItem{
		ID: "handoff", AgentID: "successor", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Start with the handoff",
	})
	require.NoError(t, err)
	waitForDrainToSettle(t, manager, "agent-1")
	require.NoError(t, manager.MigrateQueueForFailover(ctx, "agent-1", "successor", func(_ *sql.Tx, transfer FailoverQueueTransfer) error {
		assert.Equal(t, FailoverQueueTransfer{Migrated: 4, Undelivered: 1}, transfer)
		return nil
	}))
	require.NoError(t, manager.RetireAgent(ctx, "agent-1"))
	manager.NotifyDependencyReady("successor")
	waitForDrainToSettle(t, manager, "successor")
	_, armed := clock.Peek()
	assert.True(t, armed, "the successor arms the transferred schedule while paused")
	assert.Empty(t, dispatchedIDs(dispatcher))

	source, err := store.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, source.Items, 1)
	assert.Equal(t, "approval", source.Items[0].ID)
	successor, err := store.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, successor.Items, 5)
	assert.True(t, successor.Paused)
	assert.Equal(t, sender, successor.Items[2].Sender)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AGENT_MESSAGE, successor.Items[2].Kind)
	assert.Equal(t, scheduledAt, *successor.Items[4].ScheduledAt)
	assert.Equal(t, []AttachmentMetadata{{Filename: "review.txt", MimeType: "text/plain", Size: 6}}, successor.Items[1].Metadata)
	first := inputs[0]
	first.AgentID = "successor"
	replayed, err := manager.Enqueue(ctx, first)
	require.NoError(t, err)
	assert.Len(t, replayed.Items, 5, "retry keeps the original receipt after transfer")

	_, err = manager.SetPaused(ctx, "successor", false)
	require.NoError(t, err)
	immediate := []string{"handoff", "first", "agent-message", "last"}
	for i := range immediate {
		eventuallyDispatches(t, dispatcher, immediate[:i+1])
		waitForDrainToSettle(t, manager, "successor")
		_, err := manager.TurnEnded(ctx, "successor")
		require.NoError(t, err)
	}
	advanceClock(t, clock, time.Minute-time.Millisecond)
	assert.Equal(t, immediate, dispatchedIDs(dispatcher))
	advanceClock(t, clock, time.Millisecond)
	eventuallyDispatches(t, dispatcher, append(slices.Clone(immediate), "scheduled"))
}

func TestFailoverLineageIdempotentRetryAndUnscopedDispatchGate(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	database := newQueueDatabase(t)
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	clock.Set(priorityBaseTime())
	store := NewStore(database, clock)
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "unrelated", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	// Record an active failover in state 2 (between 1 and 4): unscoped dispatch gate must block.
	_, err := database.ExecContext(ctx, `
		INSERT INTO agent_failovers (id, request_id, owner_user_id, worker_id, hub_authority_id, old_agent_id, new_agent_id, target_provider, state, request_payload)
		VALUES ('fo-1', 'req-1', 'owner-1', 'worker-1', 'hub-1', 'agent-1', 'successor', 2, 2, X'01')
	`)
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, NewItem{
		ID: "queued-1", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "hold during failover",
	})
	require.NoError(t, err)
	gate, err := readDispatchGateFor(ctx, database, "agent-1", clock.Now(), dispatchCandidate{ID: "queued-1"}, true, nil, creationOwnerScope{}, nil)
	require.NoError(t, err)
	assert.True(t, gate.CreationBlocksDispatch, "unscoped dispatch gate must block during active failover")

	// Clear failover, link lineage, and leave an approval-bound item on agent-1.
	_, err = database.ExecContext(ctx, `DELETE FROM agent_failovers WHERE id = 'fo-1'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE agents SET replaces_agent_id = 'agent-1' WHERE id = 'successor'`)
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, `UPDATE agents SET replaced_by_agent_id = 'successor' WHERE id = 'agent-1'`)
	require.NoError(t, err)

	// Retrying the same input against the successor succeeds idempotently instead of returning ErrConflict.
	_, receipt, err := store.enqueue(ctx, NewItem{
		ID: "queued-1", AgentID: "successor", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "hold during failover",
	}, nil)
	require.NoError(t, err)
	assert.False(t, receipt.Added)

	// An unrelated agent reusing the same input ID still fails with ErrConflict.
	_, _, err = store.enqueue(ctx, NewItem{
		ID: "queued-1", AgentID: "unrelated", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "hold during failover",
	}, nil)
	require.ErrorIs(t, err, ErrConflict)
}

func TestMigrateQueueForFailover_CancelsAutoRetriesWithoutMigratingOrCountingUndelivered(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	database := newQueueDatabase(t)
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	clock.Set(priorityBaseTime())
	store := NewStore(database, clock)
	require.NoError(t, db.New(database).CreateAgent(ctx, db.CreateAgentParams{
		ID: "successor", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	// Queue an ordinary user message, an approval-bound plan execution, a usage-limit
	// auto-retry with a future reset time, and a server-error auto-retry with elevated backoff.
	_, err := store.Enqueue(ctx, NewItem{
		ID: "user-msg", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Continue with the patch.",
	})
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, NewItem{
		ID: "approval", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
		Text: "Execute the approved plan.", PrepareContext: true,
	})
	require.NoError(t, err)
	resetAt := clock.Now().Add(2 * time.Hour)
	_, err = store.scheduleAutoRetry(ctx, "agent-1", agent.AutoRetrySchedule{
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, ResetAt: resetAt,
	})
	require.NoError(t, err)
	// Escalate server-error backoff before scheduling so we verify migration resets it too.
	_, err = store.scheduleAutoRetry(ctx, "agent-1", agent.AutoRetrySchedule{
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
	})
	require.NoError(t, err)
	require.NoError(t, writeServerErrorDelay(ctx, database, "agent-1", 4*autoRetryInitialDelay, clock.Now()))

	tx, err := database.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	transfer, err := store.MigrateQueueForFailover(ctx, tx, "agent-1", "successor")
	require.NoError(t, err)
	require.Equal(t, FailoverQueueTransfer{Migrated: 1, Undelivered: 1}, transfer,
		"auto-retries must neither migrate nor count as undelivered")
	require.NoError(t, tx.Commit())

	successor, err := store.Snapshot(ctx, "successor")
	require.NoError(t, err)
	require.Len(t, successor.Items, 1)
	assert.Equal(t, "user-msg", successor.Items[0].ID)

	source, err := store.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, source.Items, 1, "cancelled auto-retries must not remain queued on the source")
	assert.Equal(t, "approval", source.Items[0].ID)

	delay, err := readServerErrorDelay(ctx, database, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, autoRetryInitialDelay, delay, "cancelling server-error auto-retry resets source backoff")

	var removedCount int
	require.NoError(t, database.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_input_queue_removed`).Scan(&removedCount))
	assert.Zero(t, removedCount, "cancelling auto-retries during failover leaves no removal tombstones")
}
