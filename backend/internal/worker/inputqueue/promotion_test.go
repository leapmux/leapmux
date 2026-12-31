package inputqueue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// A steer or a preemption may address an input that waits behind the head. The
// store moves that input to the head first, by the rule of a user's Move, and a
// refused request leaves the order as it was.

const (
	userMessage  = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
	clearContext = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT
)

// enqueueMessages queues one user message for each ID, in order, through the
// store, so no drain runs.
func enqueueMessages(t *testing.T, store *Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		_, err := store.Enqueue(t.Context(), NewItem{ID: id, AgentID: "agent-1", Kind: userMessage, Text: id})
		require.NoError(t, err)
	}
}

// startTurn records a running turn, steerable or not.
func startTurn(t *testing.T, store *Store, steerable bool) {
	t.Helper()
	_, _, err := store.TurnStarted(t.Context(), "agent-1", steerable)
	require.NoError(t, err)
}

func storedSnapshot(t *testing.T, store *Store) Snapshot {
	t.Helper()
	snapshot, err := store.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	return snapshot
}

func snapshotItem(t *testing.T, snapshot Snapshot, id string) SnapshotItem {
	t.Helper()
	for _, item := range snapshot.Items {
		if item.ID == id {
			return item
		}
	}
	require.Failf(t, "missing queued input", "the queue holds no input %s", id)
	return SnapshotItem{}
}

func TestStorePrepareSteerMovesARowBehindTheHeadToTheHead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	enqueueMessages(t, store, "a", "b", "c")
	startTurn(t, store, true)

	prepared, snapshot, err := store.PrepareSteer(ctx, "agent-1", "c", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	assert.Equal(t, "c", prepared.Item.ID)
	assert.True(t, prepared.Steering, "the input joins the running turn")
	assert.Positive(t, prepared.ReservedSeq)
	assertQueueOrder(t, snapshot, "c", "a", "b")
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, snapshot.Items[0].State)
	assert.Equal(t, 0, snapshot.HeadIndex(), "the steered input is the head while it dispatches")
	assertQueueOrder(t, storedSnapshot(t, store), "c", "a", "b")

	_, accepted, err := store.Accept(ctx, *prepared, DispatchResult{})
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, itemIDs(accepted), "the inputs that wait for the turn end keep their order")
	for _, item := range accepted.Items {
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, item.State)
	}
}

// A failed head stops the drain, but a user may move input ahead of it, and a
// steer moves input by the same rule.
func TestStorePrepareSteerMovesARowAheadOfAFailedHead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	enqueueMessages(t, store, "a", "b")
	dispatched, _, err := store.PrepareDispatch(ctx, "agent-1", false)
	require.NoError(t, err)
	require.NotNil(t, dispatched)
	require.Equal(t, "a", dispatched.Item.ID)
	_, err = store.FailDispatch(ctx, "agent-1", "a", errors.New("the provider refused the input"), false)
	require.NoError(t, err)
	// The failure pauses the queue, and no steer goes through a pause, so the
	// user resumes it first. The failed input still holds the head.
	_, err = store.SetPaused(ctx, "agent-1", false, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED)
	require.NoError(t, err)
	startTurn(t, store, true)

	prepared, snapshot, err := store.PrepareSteer(ctx, "agent-1", "b", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	assertQueueOrder(t, snapshot, "b", "a")
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, snapshot.Items[1].State)
}

// Steers that await an echo stay first, in steer order, so each echo matches
// the input that the provider read.
func TestStorePrepareSteerPlacesARowBehindTheSteersThatAwaitAnEcho(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	enqueueMessages(t, store, "a", "b", "c")
	startTurn(t, store, true)

	first, _, err := store.PrepareSteer(ctx, "agent-1", "a", true)
	require.NoError(t, err)
	_, err = store.HoldForEcho(ctx, *first)
	require.NoError(t, err)
	second, snapshot, err := store.PrepareSteer(ctx, "agent-1", "c", true)
	require.NoError(t, err)
	assertQueueOrder(t, snapshot, "a", "c", "b")
	_, err = store.HoldForEcho(ctx, *second)
	require.NoError(t, err)

	accepted, _, _, err := store.AcceptEchoedSteers(ctx, "agent-1", 1, "")
	require.NoError(t, err)
	require.Len(t, accepted, 1)
	assert.Equal(t, "a", accepted[0].ID, "the first echo is the first steer")
	accepted, _, snapshot, err = store.AcceptEchoedSteers(ctx, "agent-1", 1, "")
	require.NoError(t, err)
	require.Len(t, accepted, 1)
	assert.Equal(t, "c", accepted[0].ID)
	assert.Equal(t, []string{"b"}, itemIDs(snapshot))
}

// A provider that drops the steer returns the input to the queue, and the input
// keeps the head that the steer gave it: the user asked for it first.
func TestStoreRequeuedSteerOfARowBehindTheHeadKeepsTheHead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	enqueueMessages(t, store, "a", "b")
	startTurn(t, store, true)
	prepared, _, err := store.PrepareSteer(ctx, "agent-1", "b", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)

	snapshot, err := store.RequeuePrepared(ctx, "agent-1", "b")
	require.NoError(t, err)
	assertQueueOrder(t, snapshot, "b", "a")
	for _, item := range snapshot.Items {
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, item.State)
	}
}

func TestStorePrepareSteerOfARowBehindTheHeadLeavesTheOrderWhenRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// arrange leaves a queue of "a" then "b", and the state that refuses a
		// steer of "b".
		arrange func(t *testing.T, store *Store)
		want    error
	}{
		{
			name: "no turn runs",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a", "b")
			},
			want: ErrTurnEnded,
		},
		{
			name: "the running turn cannot be steered",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a", "b")
				startTurn(t, store, false)
			},
			want: ErrSteeringState,
		},
		{
			// A steer never goes through a pause, even into a turn that
			// accepts steering.
			name: "the queue is paused",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a", "b")
				startTurn(t, store, true)
				_, err := store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
				require.NoError(t, err)
			},
			want: ErrSteeringState,
		},
		{
			name: "another client edits the row",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a", "b")
				startTurn(t, store, true)
				_, _, _, err := store.BeginEdit(t.Context(), "agent-1", "b", "other-client", false)
				require.NoError(t, err)
			},
			want: ErrSteeringState,
		},
		{
			name: "the row is a kind that the model cannot take mid-turn",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a")
				_, err := store.Enqueue(t.Context(), NewItem{ID: "b", AgentID: "agent-1", Kind: clearContext, Text: "/clear"})
				require.NoError(t, err)
				startTurn(t, store, true)
			},
			want: ErrSteeringState,
		},
		{
			name: "a dispatch in flight holds the head",
			arrange: func(t *testing.T, store *Store) {
				enqueueMessages(t, store, "a", "b")
				dispatched, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
				require.NoError(t, err)
				require.NotNil(t, dispatched)
				startTurn(t, store, true)
			},
			want: ErrSteeringState,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			tc.arrange(t, store)
			before := storedSnapshot(t, store)
			require.Equal(t, []string{"a", "b"}, itemIDs(before))

			prepared, _, err := store.PrepareSteer(t.Context(), "agent-1", "b", false)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, prepared)
			after := storedSnapshot(t, store)
			assert.Equal(t, itemIDs(before), itemIDs(after))
			for i := range after.Items {
				assert.Equal(t, before.Items[i].Order, after.Items[i].Order, "the refusal writes no slot")
				assert.Equal(t, before.Items[i].State, after.Items[i].State)
			}
			assert.False(t, snapshotItem(t, after, "b").CanSteer, "the snapshot offers no steer that the store refuses")
		})
	}
}

func TestStorePrepareSteerRefusesAnInputThatTheQueueDoesNotHold(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	enqueueMessages(t, store, "a")
	startTurn(t, store, true)

	_, _, err := store.PrepareSteer(t.Context(), "agent-1", "ghost", false)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.Equal(t, []string{"a"}, itemIDs(storedSnapshot(t, store)))
}

// A future input never shares the head's reorder segment, so neither a steer
// nor a preemption moves it, and each states the schedule.
func TestStorePromotionRefusesAFutureInput(t *testing.T) {
	t.Parallel()
	_, _, store := newPriorityFixture(t)
	ctx := t.Context()
	enqueueAt(t, store, "now", nil, userMessage)
	enqueueAt(t, store, "later", scheduled(t, time.Hour), userMessage)
	startTurn(t, store, true)

	_, _, err := store.PrepareSteer(ctx, "agent-1", "later", false)
	assert.ErrorIs(t, err, ErrScheduled)
	_, snapshot, err := store.PreparePreempt(ctx, "agent-1", "later", false)
	assert.ErrorIs(t, err, ErrScheduled)
	assert.Equal(t, []string{"now", "later"}, itemIDs(snapshot))
	assert.Equal(t, []string{"now", "later"}, itemIDs(storedSnapshot(t, store)))
}

// Between turns, a steer delivers past the background work that holds the
// queue, and a row behind the head moves to the head for that too.
func TestStorePrepareSteerMovesARowBehindTheHeadPastBackgroundWork(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
		leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
	enqueueMessages(t, store, "a", "b")

	prepared, snapshot, err := store.PrepareSteer(t.Context(), "agent-1", "b", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	assert.False(t, prepared.Steering, "no turn runs, so the input starts its own turn")
	assertQueueOrder(t, snapshot, "b", "a")
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, snapshot.Items[0].State)
	assert.True(t, snapshot.ActiveTurn)
}

// A preemption that the store admits still cannot move a row past a dispatch
// in flight, and that refusal writes nothing.
func TestStorePreparePreemptOfARowBehindADispatchInFlightLeavesTheOrder(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	enqueueMessages(t, store, "a", "b")
	dispatched, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
	require.NoError(t, err)
	require.NotNil(t, dispatched)

	prepared, snapshot, err := store.PreparePreempt(t.Context(), "agent-1", "b", false)
	require.ErrorIs(t, err, ErrPreemptionState)
	assert.Nil(t, prepared)
	assert.Equal(t, []string{"a", "b"}, itemIDs(snapshot))
	assert.Empty(t, snapshot.BypassBackgroundWorkInputID)
	stored := storedSnapshot(t, store)
	assert.Equal(t, []string{"a", "b"}, itemIDs(stored))
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, stored.Items[0].State)
	assert.Empty(t, stored.BypassBackgroundWorkInputID)
}

// The snapshot states CanSteer and CanPreempt on each row that the store would
// admit, so the browser offers each action that the Worker takes, and no other.
func TestStoreSnapshotStatesTheActionsOfEveryRowThatCanReachTheHead(t *testing.T) {
	t.Parallel()
	type actions struct{ steer, preempt bool }
	for _, tc := range []struct {
		name string
		// turn is nil for no turn, or the steerable flag of the running turn.
		turn *bool
		// backgroundWork runs a background task that holds the queue.
		backgroundWork bool
		// paused pauses the queue.
		paused bool
		want   map[string]actions
	}{
		{
			name: "no turn runs",
			want: map[string]actions{"a": {}, "clear": {}, "b": {}, "later": {}},
		},
		{
			// A steer between turns delivers past the background work, as
			// the ordinary drain would without it, so no kind filter applies.
			name:           "background work holds an idle queue",
			backgroundWork: true,
			want: map[string]actions{
				"a":     {steer: true, preempt: true},
				"clear": {steer: true, preempt: true},
				"b":     {steer: true, preempt: true},
				"later": {},
			},
		},
		{
			name: "a steerable turn runs",
			turn: new(true),
			want: map[string]actions{
				"a":     {steer: true, preempt: true},
				"clear": {steer: false, preempt: true},
				"b":     {steer: true, preempt: true},
				"later": {},
			},
		},
		{
			// Neither a steer nor a preemption goes through a pause.
			name:   "a steerable turn runs but the queue is paused",
			turn:   new(true),
			paused: true,
			want:   map[string]actions{"a": {}, "clear": {}, "b": {}, "later": {}},
		},
		{
			name: "an unsteerable turn runs",
			turn: new(false),
			want: map[string]actions{
				"a":     {preempt: true},
				"clear": {preempt: true},
				"b":     {preempt: true},
				"later": {},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, database, store := newPriorityFixture(t)
			if tc.backgroundWork {
				insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
					leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
			}
			enqueueAt(t, store, "a", nil, userMessage)
			enqueueAt(t, store, "clear", nil, clearContext)
			enqueueAt(t, store, "b", nil, userMessage)
			enqueueAt(t, store, "later", scheduled(t, time.Hour), userMessage)
			if tc.turn != nil {
				startTurn(t, store, *tc.turn)
			}
			if tc.paused {
				_, err := store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
				require.NoError(t, err)
			}
			snapshot := storedSnapshot(t, store)
			require.Equal(t, []string{"a", "clear", "b", "later"}, itemIDs(snapshot))
			for id, want := range tc.want {
				item := snapshotItem(t, snapshot, id)
				assert.Equal(t, want.steer, item.CanSteer, "CanSteer of %s", id)
				assert.Equal(t, want.preempt, item.CanPreempt, "CanPreempt of %s", id)
			}
		})
	}
}

// A dispatch in flight holds the head, and no row may move past it, so no row
// behind it offers an action.
func TestStoreSnapshotOffersNoActionBehindADispatchInFlight(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	enqueueMessages(t, store, "a", "b")
	dispatched, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
	require.NoError(t, err)
	require.NotNil(t, dispatched)
	startTurn(t, store, true)

	snapshot := storedSnapshot(t, store)
	for _, item := range snapshot.Items {
		assert.False(t, item.CanSteer, "CanSteer of %s", item.ID)
		assert.False(t, item.CanPreempt, "CanPreempt of %s", item.ID)
	}
}

func TestStorePreparePreemptMovesARowBehindTheHeadToTheHead(t *testing.T) {
	t.Parallel()

	t.Run("records the bypass on the moved row while a turn runs", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		enqueueMessages(t, store, "a", "b")
		startTurn(t, store, false)

		prepared, snapshot, err := store.PreparePreempt(t.Context(), "agent-1", "b", false)
		require.NoError(t, err)
		assert.Nil(t, prepared, "the drain after the interrupt delivers the input")
		assertQueueOrder(t, snapshot, "b", "a")
		assert.Equal(t, "b", snapshot.BypassBackgroundWorkInputID)
		assertQueueOrder(t, storedSnapshot(t, store), "b", "a")
	})

	t.Run("reserves the moved row while only background work holds the queue", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		enqueueMessages(t, store, "a", "b")

		prepared, snapshot, err := store.PreparePreempt(t.Context(), "agent-1", "b", false)
		require.NoError(t, err)
		require.NotNil(t, prepared)
		assert.Equal(t, "b", prepared.Item.ID)
		assertQueueOrder(t, snapshot, "b", "a")
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, snapshot.Items[0].State)
	})
}

func TestManagerSteerDeliversARowBehindTheHeadIntoTheRunningTurn(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	startTurn(t, store, true)
	enqueueMessages(t, store, "a", "b")

	snapshot, err := manager.Steer(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, itemIDs(snapshot), "the earlier input still waits for the turn to end")
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Equal(t, []string{"b"}, dispatcher.steered)
}

// The keyboard advance acts on the first row that offers Steer, so a head that
// the model cannot take mid-turn no longer stops it.
func TestManagerAdvanceSteersTheFirstRowThatOffersSteer(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	startTurn(t, store, true)
	_, err := store.Enqueue(t.Context(), NewItem{ID: "clear", AgentID: "agent-1", Kind: clearContext, Text: "/clear"})
	require.NoError(t, err)
	enqueueMessages(t, store, "b", "c")

	snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"clear", "c"}, itemIDs(snapshot))
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Equal(t, []string{"b"}, dispatcher.steered)
}

// The keyboard advance preempts for the first row that offers Preempt, so a
// head that another client edits no longer stops it.
func TestManagerAdvancePreemptsForTheFirstRowThatOffersPreempt(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	startTurn(t, store, false)
	enqueueMessages(t, store, "a", "b")
	_, _, _, err := store.BeginEdit(t.Context(), "agent-1", "a", "other-client", false)
	require.NoError(t, err)

	snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())
	assertQueueOrder(t, snapshot, "b", "a")
	assert.Equal(t, "b", snapshot.BypassBackgroundWorkInputID)
}

// A preemption of a row behind the head interrupts the turn, and the drain
// after the turn end delivers that row before the earlier one.
func TestManagerPreemptDeliversARowBehindTheHeadNext(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	startTurn(t, store, false)
	enqueueMessages(t, store, "a", "b")

	result, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.True(t, result.InterruptRequested)
	assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())
	assertQueueOrder(t, result.Snapshot, "b", "a")

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"b"})
}

// A steer in flight holds the head, and no row moves past a dispatch in flight.
// So a second steer waits for the first: the Worker refuses it, and the
// snapshot offers it no Steer, until the first steer reaches the provider. The
// refusal leaves the order as it was, and the second steer then succeeds.
func TestManagerSteerOfARowBehindTheHeadWaitsForTheSteerInFlight(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	dispatcher := &recordingDispatcher{
		steering: true, policy: agent.SteerPolicy{Disposition: agent.InputPendingEcho},
		steerStarted: started, steerRelease: release,
	}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	startTurn(t, store, true)
	enqueueMessages(t, store, "a", "b", "c")

	firstDone := make(chan error, 1)
	go func() {
		_, err := manager.Steer(context.Background(), "agent-1", "b")
		firstDone <- err
	}()
	select {
	case <-started:
	case err := <-firstDone:
		require.FailNow(t, "the first steer returned before it reached the provider", "error: %v", err)
	case <-time.After(eventuallyWait):
		require.FailNow(t, "the first steer never reached the provider")
	}

	inFlight := storedSnapshot(t, store)
	assert.Equal(t, []string{"b", "a", "c"}, itemIDs(inFlight))
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, inFlight.Items[0].State)
	assert.False(t, snapshotItem(t, inFlight, "c").CanSteer, "no row moves past a dispatch in flight")
	_, err := manager.Steer(t.Context(), "agent-1", "c")
	require.ErrorIs(t, err, ErrSteeringState)
	assert.Equal(t, []string{"b", "a", "c"}, itemIDs(storedSnapshot(t, store)), "the refusal leaves the order as it was")

	dispatcher.mu.Lock()
	dispatcher.steerStarted, dispatcher.steerRelease = nil, nil
	dispatcher.mu.Unlock()
	close(release)
	require.NoError(t, <-firstDone)
	assert.True(t, snapshotItem(t, storedSnapshot(t, store), "c").CanSteer,
		"a steer that awaits its echo no longer holds the head")

	_, err = manager.Steer(t.Context(), "agent-1", "c")
	require.NoError(t, err)
	snapshot := storedSnapshot(t, store)
	assertQueueOrder(t, snapshot, "b", "c", "a")
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[1].State)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[2].State)
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Equal(t, []string{"b", "c"}, dispatcher.steered)
}

func TestAdvanceTargetFindsTheFirstRowThatOffersTheAction(t *testing.T) {
	t.Parallel()
	row := func(id string, kind leapmuxv1.AgentInputKind, canSteer bool) SnapshotItem {
		var item SnapshotItem
		item.ID, item.Kind, item.CanSteer = id, kind, canSteer
		return item
	}
	answer := leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER
	snapshot := Snapshot{Items: []SnapshotItem{
		row("clear", clearContext, false),
		row("message", userMessage, true),
		row("answer", answer, true),
	}}

	assert.Equal(t, 1, steerTarget(snapshot, true, false))
	assert.Equal(t, 2, steerTarget(snapshot, true, true), "login recovery lets only a question answer go first")
	assert.Equal(t, -1, steerTarget(snapshot, false, false), "a provider that cannot steer offers no target")
	assert.Equal(t, -1, preemptTarget(snapshot, true, false), "no row offers Preempt")
	assert.Equal(t, -1, steerTarget(Snapshot{}, true, false))
}
