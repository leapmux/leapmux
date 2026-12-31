package inputqueue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/db/dbtest"
	gendb "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// eventuallyWait limits each wait for work that the manager does on a goroutine
// of its own. A wait that succeeds returns at once, so the limit is generous
// for a loaded machine: a short limit fails a correct test when the machine is
// busy.
const eventuallyWait = 30 * time.Second

type recordingDispatcher struct {
	completed             bool
	loginRecoveryRequired func(string) bool
	// refusedKind lets a test refuse one kind the way a subagent refuses a
	// clear or a compact.
	refusedKind      leapmuxv1.AgentInputKind
	mu               sync.Mutex
	dispatched       []string
	dispatchRelease  <-chan struct{}
	dispatchStarted  chan struct{}
	steered          []string
	prepared         []string
	onPrepare        func(string)
	policy           agent.SteerPolicy
	policyErr        error
	onSteer          func(DispatchItem)
	fail             error
	steering         bool
	steerStarted     chan struct{}
	steerRelease     <-chan struct{}
	steerFail        error
	steerReceipt     agent.NativeInputReceipt
	interrupted      []string
	interruptFail    error
	preemption       bool
	compacting       bool
	prepareContextFn func(DispatchItem) error
}

func (d *recordingDispatcher) PrepareContext(item DispatchItem) error {
	d.mu.Lock()
	fn := d.prepareContextFn
	d.mu.Unlock()
	if fn != nil {
		return fn(item)
	}
	return nil
}

func (d *recordingDispatcher) Dispatch(item DispatchItem) (DispatchResult, error) {
	d.mu.Lock()
	d.dispatched = append(d.dispatched, item.ID)
	started, release, dispatchErr := d.dispatchStarted, d.dispatchRelease, d.fail
	d.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return DispatchResult{Disposition: agent.InputStartedTurn, TurnSteerable: d.steering}, dispatchErr
}

func (d *recordingDispatcher) Steer(item DispatchItem) (DispatchResult, error) {
	d.mu.Lock()
	d.steered = append(d.steered, item.ID)
	started, release, steerFail := d.steerStarted, d.steerRelease, d.steerFail
	onSteer := d.onSteer
	delivery := agent.InputDelivery{Receipt: d.steerReceipt, Disposition: d.policy.Disposition}
	if d.completed {
		delivery.Disposition = agent.InputCompleted
	}
	d.mu.Unlock()
	if onSteer != nil {
		onSteer(item)
	}
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return DispatchResult{InputDelivery: delivery}, steerFail
}

func (d *recordingDispatcher) SupportsSteering(string) bool { return d.steering }

func (d *recordingDispatcher) SteerPolicy(string) (agent.SteerPolicy, error) {
	return d.policy, d.policyErr
}

func TestManagerSteerLeavesInputQueuedWhenItsPolicyCannotBeRead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	policyErr := errors.New("the child route is unavailable")
	dispatcher := &recordingDispatcher{steering: true, policyErr: policyErr}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	_, _, err := store.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{
		ID: "steer", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Change the answer.",
	})
	require.NoError(t, err)

	_, err = manager.Steer(t.Context(), "agent-1", "steer")
	require.ErrorIs(t, err, policyErr)
	snapshot, err := store.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	assert.Empty(t, dispatcher.prepared)
	assert.Empty(t, dispatcher.steered)
}

// A steer of a future head answers with the schedule while the turn runs, and
// steers nothing.
func TestManagerSteerOfAFutureHeadReportsTheSchedule(t *testing.T) {
	t.Parallel()
	_, _, store := newPriorityFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	enqueueAt(t, store, "future", scheduled(t, time.Hour), leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE)
	_, _, err := store.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)

	_, err = manager.Steer(t.Context(), "agent-1", "future")
	assert.ErrorIs(t, err, ErrScheduled)
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Empty(t, dispatcher.steered)
}

// `leapmux agent send --steer` and `--preempt` queue the message, and then ask
// for the steer or the preemption in a second call. The enqueue schedules a
// drain, so the second call can arrive before any turn runs, or after the
// drain took the message for a turn of its own. The manager refuses the steer
// and the preemption in both cases, although nothing holds the message back,
// and the drain delivers the message. The CLI reads the queue after such a
// refusal (deliverQueuedInput), so that it does not report a message that the
// agent reads at once as a message that waits.
func TestManagerRefusesASteerOrPreemptionWhenNoTurnHoldsTheInputBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		deliver func(*Manager, context.Context, string, string) (Snapshot, error)
		// idleErr is the refusal before any turn runs, and takenErr the
		// refusal after the drain took the input.
		idleErr, takenErr error
	}{
		{name: "steer", deliver: (*Manager).Steer, idleErr: ErrTurnEnded, takenErr: ErrSteeringState},
		{name: "preempt", deliver: func(manager *Manager, ctx context.Context, agentID, inputID string) (Snapshot, error) {
			result, err := manager.Preempt(ctx, agentID, inputID)
			return result.Snapshot, err
		}, idleErr: ErrPreemptionState, takenErr: ErrPreemptionState},
	} {
		input := NewItem{ID: "in-1", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Read this now."}
		t.Run(tc.name+" before the drain", func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{steering: true, preemption: true}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)
			// An enqueue through the store schedules no drain, so the queue
			// stays as it is between the enqueue and its drain.
			_, err := store.Enqueue(t.Context(), input)
			require.NoError(t, err)

			_, err = tc.deliver(manager, t.Context(), "agent-1", "in-1")
			require.ErrorIs(t, err, tc.idleErr)
			snapshot, err := store.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			assert.False(t, snapshot.ActiveTurn)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State, "the drain still delivers the input")
			dispatcher.mu.Lock()
			defer dispatcher.mu.Unlock()
			assert.Empty(t, dispatcher.steered)
			assert.Empty(t, dispatcher.interrupted)
		})
		t.Run(tc.name+" after the drain took the input", func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			started := make(chan struct{})
			release := make(chan struct{})
			dispatcher := &recordingDispatcher{steering: true, preemption: true, dispatchStarted: started, dispatchRelease: release}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)
			var releaseOnce sync.Once
			releaseDispatch := func() { releaseOnce.Do(func() { close(release) }) }
			// A cleanup runs before the ones registered earlier, so a failed
			// assertion releases the provider call before StopAndWait joins it.
			t.Cleanup(releaseDispatch)
			_, err := manager.Enqueue(t.Context(), input)
			require.NoError(t, err)
			select {
			case <-started:
			case <-time.After(eventuallyWait):
				t.Fatal("the drain did not dispatch the input")
			}

			_, err = tc.deliver(manager, t.Context(), "agent-1", "in-1")
			require.ErrorIs(t, err, tc.takenErr)
			releaseDispatch()
			assert.Equal(t, []string{"in-1"}, dispatcher.dispatches(), "the drain delivers the input")
			dispatcher.mu.Lock()
			defer dispatcher.mu.Unlock()
			assert.Empty(t, dispatcher.steered)
			assert.Empty(t, dispatcher.interrupted)
		})
	}
}

func TestManagerSteerOfASurvivorIsNotRequeuedWhenTheTurnEndsDuringTheCall(t *testing.T) {
	t.Parallel()
	for _, disposition := range []agent.InputDisposition{agent.InputAdmitted, agent.InputPendingEcho} {
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{steering: true, policy: agent.SteerPolicy{Disposition: disposition, SurvivesTurnEnd: true}}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)
		_, err := manager.TurnStarted(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "steer", AgentID: "agent-1", Text: "read this once", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		dispatcher.onSteer = func(DispatchItem) {
			_, err := manager.TurnEnded(t.Context(), "agent-1")
			require.NoError(t, err)
		}
		snapshot, err := manager.Steer(t.Context(), "agent-1", "steer")
		require.NoError(t, err)
		if disposition == agent.InputPendingEcho {
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
		} else {
			assert.Empty(t, snapshot.Items)
		}
	}
}

func TestManagerSteerRetainsANativeAdmissionWhenTheTurnEndsDuringTheCall(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	native := agent.NativeInputReceipt{SessionID: "ses_demo", InputID: "receipt", TurnID: "receipt"}
	dispatcher := &recordingDispatcher{steering: true, steerReceipt: native}
	observer := &recordingObserver{}
	manager := NewManager(store, dispatcher, observer)
	t.Cleanup(manager.StopAndWait)
	_, err := manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "steer", AgentID: "agent-1", Text: "read this once", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	dispatcher.onSteer = func(DispatchItem) {
		_, err := manager.TurnEnded(t.Context(), "agent-1")
		require.NoError(t, err)
	}
	snapshot, err := manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
	assert.False(t, snapshot.ActiveTurn)
	var sessionID, inputID, turnID string
	require.NoError(t, store.db.QueryRowContext(t.Context(), `
		SELECT m.agent_session_id, m.native_input_id, binding.native_turn_id
		FROM messages m JOIN native_agent_inputs binding USING (agent_id, agent_session_id, native_input_id)
		WHERE m.id = 'steer'`).Scan(&sessionID, &inputID, &turnID))
	assert.Equal(t, agent.NativeInputReceipt{SessionID: sessionID, InputID: inputID, TurnID: turnID}, native)
}

func (d *recordingDispatcher) PrepareSteer(agentID string) {
	d.mu.Lock()
	d.prepared = append(d.prepared, agentID)
	prepare := d.onPrepare
	d.mu.Unlock()
	if prepare != nil {
		prepare(agentID)
	}
}

func TestManagerSteerPreparesTheProviderBeforeItReservesTheSequence(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	_, err := manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	// TurnStarted schedules a drain (a turn that just became steerable can
	// deliver a question answer), and that drain holds the coordinator lock
	// across its store call. Let it finish before the steer runs.
	drainCoordinator := manager.coordinator("agent-1")
	require.Eventually(t, func() bool {
		drainCoordinator.mu.Lock()
		defer drainCoordinator.mu.Unlock()
		return !drainCoordinator.draining
	}, eventuallyWait, 10*time.Millisecond)
	// Seed through the store so an unrelated drain cannot hold the lock during the assertion.
	_, err = store.Enqueue(t.Context(), NewItem{ID: "steer", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Change the answer"})
	require.NoError(t, err)
	dispatcher.onPrepare = func(agentID string) {
		coordinator := manager.coordinator(agentID)
		if coordinator.mu.TryLock() {
			coordinator.mu.Unlock()
		} else {
			t.Error("the queue lock must stay outside the provider call")
		}
		snapshot, err := store.Snapshot(t.Context(), agentID)
		require.NoError(t, err)
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	}
	_, err = manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Equal(t, []string{"agent-1"}, dispatcher.prepared)
}

func (d *recordingDispatcher) CaptureInterrupt(agentID string) func() error {
	return func() error {

		d.mu.Lock()
		d.interrupted = append(d.interrupted, agentID)
		err := d.interruptFail
		d.mu.Unlock()
		return err
	}
}

func (d *recordingDispatcher) SupportsPreemption(string) bool { return d.preemption }

func (d *recordingDispatcher) CompactionRuns(string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.compacting
}

func (d *recordingDispatcher) setCompacting(compacting bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.compacting = compacting
}

func (d *recordingDispatcher) interrupts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.interrupted...)
}

// AcceptsKind admits every kind unless a test narrows refusedKind.
func (d *recordingDispatcher) AcceptsKind(_ string, kind leapmuxv1.AgentInputKind) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return kind != d.refusedKind
}

func (d *recordingDispatcher) dispatches() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.dispatched...)
}

type recordingObserver struct {
	mu        sync.Mutex
	accepted  []AcceptedTranscript
	snapshots []Snapshot
}

type echoQueueFixture struct {
	store      *Store
	manager    *Manager
	dispatcher *recordingDispatcher
	observer   *recordingObserver
}

func newEchoQueueFixture(t *testing.T, survives bool) echoQueueFixture {
	t.Helper()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, policy: agent.SteerPolicy{Disposition: agent.InputPendingEcho, SurvivesTurnEnd: survives}}
	observer := &recordingObserver{}
	manager := NewManager(store, dispatcher, observer)
	t.Cleanup(manager.StopAndWait)
	// The running turn keeps the drain away from the queued messages. No pause
	// may do it: a steer never goes through a pause.
	_, err := manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	return echoQueueFixture{store: store, manager: manager, dispatcher: dispatcher, observer: observer}
}

func (f echoQueueFixture) enqueue(t *testing.T, id string) {
	t.Helper()
	_, err := f.store.Enqueue(t.Context(), NewItem{ID: id, AgentID: "agent-1", Text: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
}

func TestManagerSteerHoldsARowAtEchoSteerUntilItsEcho(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, false)
	f.enqueue(t, "steer")
	snapshot, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	f.observer.mu.Lock()
	assert.Empty(t, f.observer.accepted)
	f.observer.mu.Unlock()
	snapshot, err = f.manager.AcceptEchoedSteers(t.Context(), "agent-1", 1)
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
	f.observer.mu.Lock()
	defer f.observer.mu.Unlock()
	require.Len(t, f.observer.accepted, 1)
	assert.Equal(t, "steer", f.observer.accepted[0].ID)
}

func TestManagerAcceptEchoedSteersIsFIFO(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	for _, id := range []string{"first", "second"} {
		f.enqueue(t, id)
		_, err := f.manager.Steer(t.Context(), "agent-1", id)
		require.NoError(t, err)
	}
	_, err := f.manager.AcceptEchoedSteers(t.Context(), "agent-1", 2)
	require.NoError(t, err)
	f.observer.mu.Lock()
	defer f.observer.mu.Unlock()
	require.Len(t, f.observer.accepted, 2)
	assert.Equal(t, "first", f.observer.accepted[0].ID)
	assert.Equal(t, "second", f.observer.accepted[1].ID)
	assert.Less(t, f.observer.accepted[0].Seq, f.observer.accepted[1].Seq)
}

func TestManagerEchoDuringTheSteerCallWritesTheRowOnce(t *testing.T) {
	t.Parallel()
	for _, lateError := range []error{nil, errors.New("late refusal")} {
		f := newEchoQueueFixture(t, true)
		f.enqueue(t, "steer")
		f.dispatcher.steerFail = lateError
		f.dispatcher.onSteer = func(DispatchItem) {
			_, err := f.manager.AcceptEchoedSteers(t.Context(), "agent-1", 1)
			require.NoError(t, err)
		}
		snapshot, err := f.manager.Steer(t.Context(), "agent-1", "steer")
		require.NoError(t, err)
		assert.Empty(t, snapshot.Items)
		f.observer.mu.Lock()
		assert.Len(t, f.observer.accepted, 1)
		f.observer.mu.Unlock()
	}
}

func TestManagerRequeueDroppedSteersReturnsThemToTheHeadWithNoRow(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "steer")
	_, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	f.enqueue(t, "later")
	snapshot, err := f.manager.RequeueDroppedSteers(t.Context(), "agent-1", 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"steer", "later"}, queueSnapshotIDs(snapshot))
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	f.observer.mu.Lock()
	assert.Empty(t, f.observer.accepted)
	f.observer.mu.Unlock()
}

func TestManagerDropDuringTheSteerCallRequeuesTheInput(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "steer")
	f.dispatcher.onSteer = func(DispatchItem) {
		_, err := f.manager.RequeueDroppedSteers(t.Context(), "agent-1", 1)
		require.NoError(t, err)
	}
	snapshot, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	f.observer.mu.Lock()
	assert.Empty(t, f.observer.accepted)
	f.observer.mu.Unlock()
}

func TestManagerAnEarlyEchoKeepsItsReceiptWhenTheNextSteerStarts(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "first")
	f.enqueue(t, "second")
	calls := 0
	f.dispatcher.onSteer = func(DispatchItem) {
		calls++
		if calls != 1 {
			return
		}
		_, err := f.manager.AcceptEchoedSteers(t.Context(), "agent-1", 1)
		require.NoError(t, err)
		_, err = f.manager.Steer(t.Context(), "agent-1", "second")
		require.NoError(t, err)
	}
	snapshot, err := f.manager.Steer(t.Context(), "agent-1", "first")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "second", snapshot.Items[0].ID)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	f.observer.mu.Lock()
	assert.Len(t, f.observer.accepted, 1)
	f.observer.mu.Unlock()
}

func TestManagerTurnEndRequeuesUnechoedSteersOfANonSurvivor(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, false)
	f.enqueue(t, "steer")
	_, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	// Pause so the drain after the turn end leaves the requeued input observable.
	_, err = f.manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	snapshot, err := f.manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
}

func TestManagerTurnEndKeepsASurvivorsUnechoedSteerAndHoldsTheDrain(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "steer")
	_, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	f.enqueue(t, "later")
	_, err = f.manager.SetPaused(t.Context(), "agent-1", false)
	require.NoError(t, err)
	snapshot, err := f.manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	f.manager.StopAndWait()
	assert.Empty(t, f.dispatcher.dispatches())
}

func TestManagerResolveUnechoedSteersMarksThemUncertainAndPauses(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "steer")
	_, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	snapshot, err := f.manager.ResolveUnechoedSteers(t.Context(), "agent-1", -1)
	require.NoError(t, err)
	assert.True(t, snapshot.Paused)
	assert.False(t, snapshot.ActiveTurn)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
}

func TestManagerFailedEchoHoldMarksDeliveryUncertain(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "steer")
	_, err := f.store.db.ExecContext(t.Context(), `CREATE TRIGGER refuse_echo_hold BEFORE UPDATE ON agent_input_queue_items WHEN NEW.state = 5 BEGIN SELECT RAISE(ABORT, 'refused hold'); END`)
	require.NoError(t, err)
	snapshot, err := f.manager.Steer(t.Context(), "agent-1", "steer")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
	assert.True(t, snapshot.Paused)
}

func (o *recordingObserver) QueueChanged(snapshot Snapshot) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.snapshots = append(o.snapshots, snapshot)
}

func (o *recordingObserver) InputAccepted(message AcceptedTranscript) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.accepted = append(o.accepted, message)
}

func TestManagerDispatchesOneTurnAtATime(t *testing.T) {
	t.Parallel()

	_, dispatcher, manager := newRecordingManager(t)
	ctx := context.Background()
	for _, inputID := range []string{"one", "two"} {
		_, err := manager.Enqueue(ctx, NewItem{ID: inputID, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: inputID})
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one"}, dispatcher.dispatches())
	_, err := manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 2 }, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one", "two"}, dispatcher.dispatches())
}

// TestManagerEnqueueReportingAddedReportsOnlyTheCallThatAddsTheItem pins the
// answer that a caller acts on once per item: true for the call that adds the
// item, and false for each repeat, whether the queue still holds the item or
// already delivered it.
func TestManagerEnqueueReportingAddedReportsOnlyTheCallThatAddsTheItem(t *testing.T) {
	t.Parallel()

	_, dispatcher, manager := newRecordingManager(t)
	ctx := context.Background()
	// The running turn keeps the item in the queue until the test ends it.
	_, err := manager.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	input := NewItem{ID: "dropped", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "dropped"}

	snapshot, added, err := manager.EnqueueReportingAdded(ctx, input, nil)
	require.NoError(t, err)
	assert.True(t, added)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "dropped", snapshot.Items[0].ID)

	snapshot, added, err = manager.EnqueueReportingAdded(ctx, input, nil)
	require.NoError(t, err)
	assert.False(t, added, "the queue holds the item already")
	assert.Len(t, snapshot.Items, 1)

	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		snapshot, err := manager.Snapshot(ctx, "agent-1")
		return err == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)

	snapshot, added, err = manager.EnqueueReportingAdded(ctx, input, nil)
	require.NoError(t, err)
	assert.False(t, added, "the queue delivered the item already")
	assert.Empty(t, snapshot.Items)

	conflicting := input
	conflicting.Text = "different"
	_, added, err = manager.EnqueueReportingAdded(ctx, conflicting, nil)
	require.ErrorIs(t, err, ErrConflict)
	assert.False(t, added)

	manager.StopAndWait()
	_, added, err = manager.EnqueueReportingAdded(ctx, NewItem{ID: "late", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "late"}, nil)
	require.ErrorIs(t, err, ErrManagerStopped)
	assert.False(t, added)
}

// TestManagerEnqueueReportingAddedReportsNothingForARefusal pins the refusals
// that come before the store adds anything: a kind the agent does not accept,
// an input with no id, and a full queue. Each one adds nothing, so a caller that
// acts once for each added item acts on none of them.
func TestManagerEnqueueReportingAddedReportsNothingForARefusal(t *testing.T) {
	t.Parallel()

	database, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{refusedKind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	_, added, err := manager.EnqueueReportingAdded(ctx, NewItem{
		ID: "clear", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, Text: "/clear",
	}, nil)
	require.ErrorIs(t, err, ErrInvalidInput, "the agent does not accept the kind")
	assert.False(t, added)

	_, added, err = manager.EnqueueReportingAdded(ctx, NewItem{
		AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "no id",
	}, nil)
	require.ErrorIs(t, err, ErrInvalidInput, "an input with no id")
	assert.False(t, added)

	for i := 1; i <= MaxItems; i++ {
		_, err := database.ExecContext(ctx, `
			INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, idempotency_key)
			VALUES (?, 'agent-1', ?, 1, 'queued', ?)`, fmt.Sprintf("input-%d", i), i, fmt.Sprintf("key-%d", i))
		require.NoError(t, err)
	}
	_, added, err = manager.EnqueueReportingAdded(ctx, NewItem{
		ID: "overflow", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "overflow",
	}, nil)
	require.ErrorIs(t, err, ErrQueueFull)
	assert.False(t, added)
	snapshot, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Len(t, snapshot.Items, MaxItems, "a refusal adds nothing to the queue")
}

// Several callers can hand back the same item at once. The coordinator of the
// agent serializes them, so exactly one call reports that it added the item.
func TestManagerEnqueueReportingAddedReportsOneAddAcrossConcurrentCalls(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	input := NewItem{ID: "dropped", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "dropped"}

	const callers = 16
	var wg sync.WaitGroup
	results := make(chan bool, callers)
	for range callers {
		wg.Go(func() {
			_, added, err := manager.EnqueueReportingAdded(ctx, input, nil)
			assert.NoError(t, err)
			results <- added
		})
	}
	wg.Wait()
	close(results)
	adds := 0
	for added := range results {
		if added {
			adds++
		}
	}
	assert.Equal(t, 1, adds, "one call added the item, and every other call found it")
	snapshot, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Len(t, snapshot.Items, 1)
}

func TestManagerWaitsForExternallyStartedChildTurn(t *testing.T) {
	t.Parallel()

	_, dispatcher, manager := newRecordingManager(t)
	ctx := context.Background()
	_, err := manager.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	_, err = manager.Enqueue(ctx, NewItem{ID: "next", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "next"})
	require.NoError(t, err)
	assert.Never(t, func() bool { return len(dispatcher.dispatches()) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
}

func TestManagerWaitsForActiveTurnBeforeCompactOperation(t *testing.T) {
	t.Parallel()

	_, dispatcher, manager := newRecordingManager(t)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{ID: "message", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "message"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{ID: "compact", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT, Text: "/compact"})
	require.NoError(t, err)
	assert.Never(t, func() bool { return len(dispatcher.dispatches()) > 1 }, 50*time.Millisecond, 5*time.Millisecond)
	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 2 }, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"message", "compact"}, dispatcher.dispatches())
}

func TestManagerEditBarrierAndSteer(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	_, err = manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)
	_, _, _, err = manager.BeginEdit(ctx, "agent-1", "one", "client", false)
	require.NoError(t, err)
	_, err = manager.SetPaused(ctx, "agent-1", false)
	require.NoError(t, err)
	assert.Never(t, func() bool { return len(dispatcher.dispatches()) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
	snapshot, err := manager.CancelEdit(ctx, "agent-1", "one", "client")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items[0].EditOwner)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)

	_, err = manager.Enqueue(ctx, NewItem{ID: "two", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "two"})
	require.NoError(t, err)
	_, err = manager.Steer(ctx, "agent-1", "two")
	require.NoError(t, err)
	dispatcher.mu.Lock()
	assert.Equal(t, []string{"two"}, dispatcher.steered)
	dispatcher.mu.Unlock()
}

func TestManagerFailurePausesAndRetryDispatchesOnlyHead(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{fail: &DeliveryError{Err: assert.AnError}}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && snapshot.Paused && len(snapshot.Items) == 1 && snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
	}, eventuallyWait, 10*time.Millisecond)
	dispatcher.mu.Lock()
	dispatcher.fail = nil
	dispatcher.mu.Unlock()
	snapshot, err := manager.Retry(ctx, "agent-1", "one", false)
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
}

func TestManagerSteerRequeuesWhenTurnEndsDuringRequest(t *testing.T) {
	t.Parallel()
	testManagerSteerTurnEndRace(t, ErrTurnEnded)
}

func TestManagerSteerRequeuesTurnEndWhenProviderReturnsSuccess(t *testing.T) {
	t.Parallel()
	testManagerSteerTurnEndRace(t, nil)
}

func TestManagerSteerRequeuesWhenCapabilityDisappears(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, steerFail: ErrSteeringUnsupported}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "steer", AgentID: "agent-1", Text: "guide",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot, err := manager.Steer(ctx, "agent-1", "steer")
	assert.ErrorIs(t, err, ErrSteeringUnsupported)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	assert.False(t, snapshot.Paused)
}

// A provider that refuses one steer states why, and the refusal of the queue
// keeps that reason for the reader. The input waits for the next turn.
func TestManagerSteerKeepsTheReasonOfTheProvidersRefusal(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	refusal := fmt.Errorf("%w: a steer to the probe needs text, so this input goes in the next turn", ErrSteeringUnsupported)
	dispatcher := &recordingDispatcher{steering: true, steerFail: refusal}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "steer", AgentID: "agent-1", Text: "guide",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot, err := manager.Steer(ctx, "agent-1", "steer")
	require.ErrorIs(t, err, ErrSteeringUnsupported)
	assert.EqualError(t, err, refusal.Error())
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
}

func TestManagerSteerMarksUncertainDelivery(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{
		steering:  true,
		steerFail: &DeliveryError{Err: assert.AnError, Outcome: DispatchUncertain},
	}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "steer", AgentID: "agent-1", Text: "guide",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot, err := manager.Steer(ctx, "agent-1", "steer")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
	assert.True(t, snapshot.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN, snapshot.PauseReason)
}

func TestManagerDrainsNormallyAfterSuccessfulSteerTurnEnds(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "steer", AgentID: "agent-1", Text: "guide",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	_, err = manager.Steer(ctx, "agent-1", "steer")
	require.NoError(t, err)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "later", AgentID: "agent-1", Text: "later",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"active"}, dispatcher.dispatches())

	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 2 }, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"active", "later"}, dispatcher.dispatches())
}

func TestManagerPreemptInterruptsAndDrainsOnTurnEnd(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "next", AgentID: "agent-1", Text: "next",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot, err := manager.Preempt(ctx, "agent-1", "next")
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())
	// Preempt delivers nothing itself: the item stays queued for the drain the
	// cancelled turn's end triggers.
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	assert.Equal(t, []string{"active"}, dispatcher.dispatches())

	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 2 }, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"active", "next"}, dispatcher.dispatches())
}

func TestManagerPreemptRefusesWithoutCapability(t *testing.T) {
	t.Parallel()

	_, dispatcher, manager := newRecordingManager(t)
	_, err := manager.Preempt(context.Background(), "agent-1", "one")
	assert.ErrorIs(t, err, ErrPreemptionUnsupported)
	assert.Empty(t, dispatcher.interrupts())
}

func TestManagerPreemptRefusesWithoutAnActiveTurn(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	// A paused queue holds the items without a turn, so the head is addressable
	// but there is nothing to cancel.
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot, err := manager.Preempt(ctx, "agent-1", "one")
	assert.ErrorIs(t, err, ErrPreemptionState)
	require.Len(t, snapshot.Items, 1)
	assert.Empty(t, dispatcher.interrupts())
}

func TestManagerPreemptRefusesARowBehindTheHeadOfAPausedQueue(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	for _, inputID := range []string{"one", "two"} {
		_, err = manager.Enqueue(ctx, NewItem{
			ID: inputID, AgentID: "agent-1", Text: inputID,
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		})
		require.NoError(t, err)
	}

	// A preemption of a row behind the head moves that row to the head first,
	// but only when the preemption is admitted. A paused queue admits none, so
	// the refusal states the preemption's own state and leaves the order as it
	// was. ErrTurnEnded is wrong here: nothing steered, and no turn ended.
	snapshot, err := manager.Preempt(ctx, "agent-1", "two")
	assert.ErrorIs(t, err, ErrPreemptionState)
	assert.NotErrorIs(t, err, ErrTurnEnded)
	assertQueueOrder(t, snapshot.Snapshot, "one", "two")
	stored, err := store.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assertQueueOrder(t, stored, "one", "two")
	assert.Empty(t, dispatcher.interrupts())
}

// The head is refused because ANOTHER tab holds its edit, not because a turn
// ended. The message the user reads must not claim one for the other.
func TestManagerPreemptRefusesAnEditedHead(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{preemption: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	// The setup runs through the STORE, not the manager: manager.Enqueue drains, and
	// this fixture needs the item to stay queued behind a turn the drain must not
	// end. The sibling tests pause the queue for that, which this one cannot -- it
	// needs an ACTIVE turn, and that is exactly what a pause ends.
	_, err := store.Enqueue(ctx, NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	// An unsteerable active turn is exactly the turn Preempt cancels, so the only
	// term left refusing the head is the edit another tab holds.
	_, _, err = store.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	_, _, _, err = store.BeginEdit(ctx, "agent-1", "one", "other-tab", false)
	require.NoError(t, err)

	_, err = manager.Preempt(ctx, "agent-1", "one")
	assert.ErrorIs(t, err, ErrPreemptionState)
	assert.NotErrorIs(t, err, ErrTurnEnded)
	assert.Empty(t, dispatcher.interrupts())
}

func testManagerSteerTurnEndRace(t *testing.T, providerErr error) {
	t.Helper()

	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{ID: "active", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "active"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
	_, err = manager.Enqueue(ctx, NewItem{ID: "next", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "next"})
	require.NoError(t, err)
	started := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	dispatcher.mu.Lock()
	dispatcher.steerStarted = started
	dispatcher.steerRelease = release
	dispatcher.steerFail = providerErr
	dispatcher.mu.Unlock()
	steerDone := make(chan struct{})
	var snapshot Snapshot
	var steerErr error
	go func() {
		snapshot, steerErr = manager.Steer(ctx, "agent-1", "next")
		close(steerDone)
	}()
	<-started
	turnEndDone := make(chan error, 1)
	go func() {
		_, turnEndErr := manager.TurnEnded(ctx, "agent-1")
		turnEndDone <- turnEndErr
	}()
	require.Eventually(t, func() bool { return len(turnEndDone) == 1 }, eventuallyWait, 10*time.Millisecond)
	require.NoError(t, <-turnEndDone)
	close(release)
	<-steerDone
	err = steerErr
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
	assert.False(t, snapshot.ActiveTurn)
}

func TestManagerRecoverDrainsUnpausedQueuedInput(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	ctx := context.Background()
	_, err := store.Enqueue(ctx, NewItem{ID: "queued", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued"})
	require.NoError(t, err)
	dispatcher := &recordingDispatcher{}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	require.NoError(t, manager.Recover(ctx, approveRecoveredQueue))
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
}

func TestManagerRecoverStateWaitsForRecoveredDrain(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	ctx := context.Background()
	_, err := store.Enqueue(ctx, NewItem{ID: "queued", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued"})
	require.NoError(t, err)
	dispatcher := &recordingDispatcher{}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	require.NoError(t, manager.RecoverState(ctx, nil))
	assert.Never(t, func() bool { return len(dispatcher.dispatches()) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
	require.NoError(t, manager.DrainRecovered(ctx, approveRecoveredQueue))
	require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
}

func TestManagerRecoveredDrainSkipsAnAgentRemovedDuringReconciliation(t *testing.T) {
	t.Parallel()

	database, store := newStoreFixture(t)
	ctx := context.Background()
	_, err := store.Enqueue(ctx, NewItem{ID: "queued", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued"})
	require.NoError(t, err)
	dispatcher := &recordingDispatcher{}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	require.NoError(t, manager.RecoverState(ctx, nil))
	_, err = database.ExecContext(ctx, `DELETE FROM agents WHERE id = 'agent-1'`)
	require.NoError(t, err)

	require.NoError(t, manager.DrainRecovered(ctx, approveRecoveredQueue))
	assert.Never(t, func() bool { return len(dispatcher.dispatches()) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
}

func TestManagerPausesAsUncertainWhenAcceptedTranscriptCannotPersist(t *testing.T) {
	t.Parallel()

	database, store := newStoreFixture(t)
	_, err := database.Exec(`CREATE TRIGGER reject_queue_transcript BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'transcript unavailable'); END`)
	require.NoError(t, err)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err = manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && snapshot.Paused && len(snapshot.Items) == 1 &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
	}, eventuallyWait, 10*time.Millisecond)
}

func TestManagerSerializesConcurrentClientMutations(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	var wait sync.WaitGroup
	for i := range 20 {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			_, enqueueErr := manager.Enqueue(ctx, NewItem{
				ID: fmt.Sprintf("input-%02d", index), AgentID: "agent-1",
				Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued",
			})
			assert.NoError(t, enqueueErr)
		}(i)
	}
	wait.Wait()
	snapshot, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Len(t, snapshot.Items, 20)
	assert.Equal(t, uint64(21), snapshot.Revision)
}

func TestManagerPlannedRestartPreservesQueueState(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name              string
		manualPause       bool
		nativeEndObserved bool
		oldTurnEnded      bool
		restartSucceeded  bool
		wantActive        bool
		wantPaused        bool
		wantPauseReason   leapmuxv1.AgentInputQueuePauseReason
	}{
		{
			name:         "successful replacement",
			oldTurnEnded: true, restartSucceeded: true,
		},
		{
			name:         "failure before replacement",
			oldTurnEnded: false, restartSucceeded: false,
			wantActive: true,
		},
		{
			name:         "failed replacement",
			oldTurnEnded: true, restartSucceeded: false,
			wantPaused:      true,
			wantPauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED,
		},
		{
			name:              "failed restart after native turn end",
			nativeEndObserved: true, oldTurnEnded: true, restartSucceeded: false,
			wantPaused:      true,
			wantPauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED,
		},
		{
			name:        "existing manual pause",
			manualPause: true, oldTurnEnded: true, restartSucceeded: true,
			wantPaused:      true,
			wantPauseReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)
			ctx := context.Background()
			_, err := manager.TurnStarted(ctx, "agent-1", false)
			require.NoError(t, err)
			if test.manualPause {
				_, err = manager.SetPaused(ctx, "agent-1", true)
				require.NoError(t, err)
			}

			restart, err := manager.BeginPlannedRestart(ctx, "agent-1")
			require.NoError(t, err)
			during, err := store.Snapshot(ctx, "agent-1")
			require.NoError(t, err)
			assert.True(t, during.Paused)
			assert.True(t, during.ActiveTurn)
			if test.nativeEndObserved {
				_, err = manager.Pause(ctx, "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED)
				require.NoError(t, err)
			}

			require.NoError(t, restart.Finish(ctx, test.oldTurnEnded, test.restartSucceeded))
			after, err := manager.Snapshot(ctx, "agent-1")
			require.NoError(t, err)
			assert.Equal(t, test.wantActive, after.ActiveTurn)
			assert.Equal(t, test.wantPaused, after.Paused)
			assert.Equal(t, test.wantPauseReason, after.PauseReason)
		})
	}
}

// A planned restart takes NO lock that an explicit resume can wait on. It held
// one before, and that deadlocked the Worker whenever the old process crashed
// during the stop: the exit goroutine calls Pause, Pause took the restart's
// lock, and the stop waits for that same exit goroutine. The durable
// pause_owner column carries what the lock protected, so the restart never
// blocks a caller and never resumes a pause that a different cause created.
func TestManagerPlannedRestartNeverBlocksAnExplicitResume(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	restart, err := manager.BeginPlannedRestart(ctx, "agent-1")
	require.NoError(t, err)
	resumeDone := make(chan error, 1)
	go func() {
		_, resumeErr := manager.SetPaused(ctx, "agent-1", false)
		resumeDone <- resumeErr
	}()
	select {
	case resumeErr := <-resumeDone:
		require.NoError(t, resumeErr)
	case <-time.After(eventuallyWait):
		t.Fatal("an explicit resume waited on the planned restart")
	}

	// The user owns the queue state now, so finishing the restart must not
	// pause it again or resume something it no longer owns.
	require.NoError(t, restart.Finish(ctx, true, true))
	after, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.False(t, after.Paused)
}

// A pause that a crash records during a planned restart must survive the
// restart. The crash takes ownership, so Finish leaves it in place.
func TestManagerPlannedRestartKeepsACrashPause(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	restart, err := manager.BeginPlannedRestart(ctx, "agent-1")
	require.NoError(t, err)
	_, err = manager.Pause(ctx, "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
	require.NoError(t, err)

	require.NoError(t, restart.Finish(ctx, true, true))
	after, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, after.Paused, "the crash pause must outlive the restart that did not create it")
}

// The pause alone does not tell a restart from a stopped agent, because both carry the reason AGENT_STOPPED.
func TestManagerSnapshotWithRestart(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := t.Context()
	requireRestarting := func(want bool, wantReason leapmuxv1.AgentInputQueuePauseReason) {
		t.Helper()
		snapshot, restarting, err := manager.SnapshotWithRestart(ctx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, want, restarting)
		assert.Equal(t, wantReason, snapshot.PauseReason)
	}
	const (
		unpaused     = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED
		agentStopped = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	)
	requireRestarting(false, unpaused)

	restart, err := manager.BeginPlannedRestart(ctx, "agent-1")
	require.NoError(t, err)
	requireRestarting(true, agentStopped)
	require.NoError(t, restart.Finish(ctx, true, true))
	requireRestarting(false, unpaused)

	restart, err = manager.BeginPlannedRestart(ctx, "agent-1")
	require.NoError(t, err)
	require.NoError(t, restart.Finish(ctx, true, false))
	requireRestarting(false, agentStopped)

	manager.StopAndWait()
	_, _, err = manager.SnapshotWithRestart(ctx, "agent-1")
	assert.ErrorIs(t, err, ErrManagerStopped)
}

// A transaction that ends the work of an agent asks for the queue again. It sees its own changes, and it commits nothing.
func TestManagerSnapshotIn(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := t.Context()
	_, err := manager.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)
	for _, id := range []string{"goes", "stays"} {
		_, err := manager.Enqueue(ctx, NewItem{ID: id, AgentID: "agent-1", Text: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
	}
	refused := errors.New("the end does not hold any more")
	_, err = manager.EndAgentWork(ctx, "agent-1", func(item ItemMetadata) bool { return item.ID == "goes" }, func(tx *sql.Tx) error {
		inside, err := manager.SnapshotIn(ctx, tx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED, inside.PauseReason)
		require.Len(t, inside.Items, 1)
		assert.Equal(t, "stays", inside.Items[inside.HeadIndex()].ID)
		unknown, err := manager.SnapshotIn(ctx, tx, "agent-without-a-queue")
		require.NoError(t, err)
		assert.Empty(t, unknown.Items)
		return refused
	})
	require.ErrorIs(t, err, refused)
	after, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, after.PauseReason)
	assert.Len(t, after.Items, 2)
}

// Retry and Steer write into the provider, so they must refuse while the
// Worker replaces the process. The old code relied on a mutex for this; the
// durable owner keeps the refusal after a Worker restart too.
func TestManagerRetryRefusesDuringAPlannedRestart(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	// THROUGH THE STORE, like the two calls below it. `Manager.Enqueue` starts a
	// drain goroutine, which claims the item with its own `PrepareDispatch` --
	// so the one here answers nil whenever that goroutine reaches the store
	// first, which a loaded CI runner does. The subject is what `Retry` refuses,
	// and the item it refuses for is store state, so the setup belongs there.
	_, err := store.Enqueue(ctx, NewItem{
		ID: "one", AgentID: "agent-1", Text: "hello",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	prepared, _, err := store.PrepareDispatch(ctx, "agent-1", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	_, err = store.FailDispatch(ctx, "agent-1", "one", assert.AnError, false)
	require.NoError(t, err)

	restart, err := manager.BeginPlannedRestart(ctx, "agent-1")
	require.NoError(t, err)
	_, err = manager.Retry(ctx, "agent-1", "one", false)
	assert.ErrorIs(t, err, ErrPlannedRestart)
	require.NoError(t, restart.Finish(ctx, true, true))
}

func TestManagerStopRefusesNewWorkAndWaitJoinsDispatch(t *testing.T) {
	t.Parallel()

	_, store := newStoreFixture(t)
	dispatchStarted := make(chan struct{})
	dispatchRelease := make(chan struct{})
	dispatcher := &recordingDispatcher{dispatchStarted: dispatchStarted, dispatchRelease: dispatchRelease}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	var releaseOnce sync.Once
	releaseDispatch := func() { releaseOnce.Do(func() { close(dispatchRelease) }) }
	t.Cleanup(releaseDispatch)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "active", AgentID: "agent-1", Text: "active",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	<-dispatchStarted

	stoppedIdle := manager.Stop()
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "late", AgentID: "agent-1", Text: "late",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	assert.ErrorIs(t, err, ErrManagerStopped)

	stopped := make(chan struct{})
	go func() {
		<-stoppedIdle
		close(stopped)
	}()
	assert.Never(t, func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}, 50*time.Millisecond, 5*time.Millisecond, "Wait returned while dispatch was active")
	releaseDispatch()
	<-stopped
}

// onceDispatcher acts on the FIRST dispatch alone and takes every later one
// normally, so a test can watch the queue continue past the one event it
// stages. firstEffect runs from inside the provider call, which is where a
// provider's reader goroutine reports a turn that ends while the dispatch it
// belongs to is still in flight. firstErr, when set, is what that first
// dispatch returns instead of a result.
type onceDispatcher struct {
	recordingDispatcher
	firstEffect func()
	firstErr    error
	once        sync.Once
}

func (d *onceDispatcher) Dispatch(item DispatchItem) (DispatchResult, error) {
	result, err := d.recordingDispatcher.Dispatch(item)
	first := false
	d.once.Do(func() {
		first = true
		if d.firstEffect != nil {
			d.firstEffect()
		}
	})
	if first && d.firstErr != nil {
		return DispatchResult{}, d.firstErr
	}
	return result, err
}

func TestManagerKeepsDrainingWhenTheTurnEndsDuringItsOwnDispatch(t *testing.T) {
	t.Parallel()

	// The manager releases the coordinator lock across the provider call, so a
	// turn that ends inside it commits its clear first, and the drain it
	// scheduled finds this loop still marked draining and does nothing. The
	// acceptance must neither write that turn back nor stop the loop, or every
	// item behind the first waits for a turn that already ended.
	_, store := newStoreFixture(t)
	dispatcher := &onceDispatcher{}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	dispatcher.firstEffect = func() { _, _ = manager.TurnEnded(context.Background(), "agent-1") }
	ctx := context.Background()
	for _, inputID := range []string{"one", "two"} {
		_, err := manager.Enqueue(ctx, NewItem{ID: inputID, AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: inputID})
		require.NoError(t, err)
	}

	// recordingDispatcher records the call before it returns, and the drain
	// commits the acceptance after it. Waiting on the count alone would let the
	// assertions below read the queue while the second item is still
	// DISPATCHING, which snapshotTx still lists.
	require.Eventually(t, func() bool {
		s, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(dispatcher.dispatches()) == 2 && len(s.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one", "two"}, dispatcher.dispatches())
	snapshot, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
	assert.True(t, snapshot.ActiveTurn, "the second dispatch's own turn is the one that stands")
}

func TestManagerTurnSignalIsIdempotentInBothDirections(t *testing.T) {
	t.Parallel()

	// Every publish of a provider's turn flag reaches the manager, and a
	// provider republishes the unchanged value freely. A repeat must move no
	// revision, or every watcher takes a snapshot that says what it already
	// holds.
	_, store := newStoreFixture(t)
	observer := &recordingObserver{}
	manager := NewManager(store, &recordingDispatcher{}, observer)
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()

	started, err := manager.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	require.True(t, started.ActiveTurn)

	repeated, err := manager.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	assert.Equal(t, started.Revision, repeated.Revision)

	ended, err := manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.False(t, ended.ActiveTurn)
	assert.Greater(t, ended.Revision, started.Revision)

	endedAgain, err := manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, ended.Revision, endedAgain.Revision)

	observer.mu.Lock()
	broadcasts := len(observer.snapshots)
	observer.mu.Unlock()
	assert.Equal(t, 2, broadcasts, "only the two real transitions broadcast")
}

func TestManagerTurnStartedKeepsTheTurnADispatchAlreadyOwns(t *testing.T) {
	t.Parallel()

	// A provider publishes "a turn is in flight" for the very turn the queue
	// just dispatched. That report carries no input id, so adopting it would
	// drop the identity the dispatch recorded -- and the acceptance, which
	// writes the turn back only while the state still holds its own dispatch,
	// would then find no match and treat the live turn as finished.
	_, store := newStoreFixture(t)
	release := make(chan struct{})
	dispatcher := &recordingDispatcher{dispatchStarted: make(chan struct{}), dispatchRelease: release}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	var releaseOnce sync.Once
	releaseDispatch := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseDispatch)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)
	<-dispatcher.dispatchStarted

	_, err = manager.TurnStarted(ctx, "agent-1", false)
	require.NoError(t, err)
	releaseDispatch()

	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	snapshot, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveTurn, "the dispatched turn survives the provider's own report of it")
}

// busyRefusal is what a provider returns when a dispatch collided with a turn
// of its own.
func busyRefusal() error {
	return &DeliveryError{Err: errors.New("turn-1"), Outcome: DispatchBusy}
}

func requireBusyRequeue(t *testing.T, manager *Manager, enqueued Snapshot) Snapshot {
	t.Helper()
	require.Len(t, enqueued.Items, 1)
	ctx := t.Context()
	var snapshot Snapshot
	// The item is queued before dispatch too. Use the revision from the same
	// snapshot to distinguish the requeue from the initial enqueue.
	require.Eventually(t, func() bool {
		var err error
		snapshot, err = manager.Snapshot(ctx, enqueued.AgentID)
		return err == nil && snapshot.Revision > enqueued.Revision && len(snapshot.Items) == 1 &&
			snapshot.Items[0].ID == enqueued.Items[0].ID &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
	}, eventuallyWait, 10*time.Millisecond, "the refused input must return to the queue in a newer revision")
	return snapshot
}

func TestManagerBusyRefusalHoldsTheItemWithoutPausingTheQueue(t *testing.T) {
	t.Parallel()

	// The provider refused because a turn of its own is in flight. Nothing
	// failed, so the item waits with no error and the queue stays open: the
	// turn that refused it ends and delivers it. A pause here stopped a healthy
	// queue until the user resumed it by hand.
	_, store := newStoreFixture(t)
	dispatcher := &onceDispatcher{firstErr: busyRefusal()}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	enqueued, err := manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)

	snapshot := requireBusyRequeue(t, manager, enqueued)
	assert.Equal(t, []string{"one"}, dispatcher.dispatches())
	assert.False(t, snapshot.Paused, "a busy agent is not a stopped one")
	assert.Empty(t, snapshot.Items[0].Error, "nothing failed, so the item carries no error")
	assert.True(t, snapshot.ActiveTurn, "the turn the item collided with is what holds it")

	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, err = manager.Snapshot(ctx, "agent-1")
		return err == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one", "one"}, dispatcher.dispatches(),
		"the same item goes out again once the turn that refused it ends")
}

func TestManagerBusyRefusalRepeatsWhenTheTurnEndsInsideIt(t *testing.T) {
	t.Parallel()

	// The turn ends while the provider call that it refused is still running.
	// Its drain request finds this loop still marked draining, so nothing else
	// can act on it -- and the item would then wait for a turn that already
	// ended, with no later event to release it.
	_, store := newStoreFixture(t)
	dispatcher := &onceDispatcher{firstErr: busyRefusal()}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	dispatcher.firstEffect = func() { _, _ = manager.TurnEnded(context.Background(), "agent-1") }
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one", "one"}, dispatcher.dispatches(),
		"the loop repeats for the turn end it could not see, with no outside trigger")
}

func TestManagerBusyRefusalReleasesTheTurnIdentityItClaimed(t *testing.T) {
	t.Parallel()

	// PrepareDispatch records the item's kind and id as the running turn's
	// BEFORE the provider call. A busy refusal means that dispatch never
	// happened, so the turn that stands is the provider's own. This refusal
	// supplies no classification. A claim left behind makes CanSteer and
	// PrepareSteer judge the running turn by the refused item's kind. A bounced
	// /compact hides Steer for a plain reply. A bounced plain message offers it
	// for a compaction.
	_, store := newStoreFixture(t)
	dispatcher := &onceDispatcher{firstErr: busyRefusal()}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	enqueued, err := manager.Enqueue(ctx, NewItem{
		ID: "compact", AgentID: "agent-1", Text: "/compact",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT,
	})
	require.NoError(t, err)

	snapshot := requireBusyRequeue(t, manager, enqueued)
	assert.Equal(t, []string{"compact"}, dispatcher.dispatches())
	assert.True(t, snapshot.ActiveTurn, "the refusal proves a turn is in flight")
	assert.Empty(t, store.ephemeralForTest(enqueued.AgentID).activeInputID, "the refusal releases the provisional input ID")
	assert.False(t, snapshot.ActiveTurnSteerable,
		"the refused item's kind does not describe the provider's own turn")

	// The identity is gone, so the head item is judged against a turn the queue
	// admits it knows nothing about, and the steer is refused rather than
	// misrouted into whatever the provider actually runs.
	_, err = manager.Enqueue(ctx, NewItem{
		ID: "reply", AgentID: "agent-1", Text: "and also",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	snapshot, err = manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 2)
	assert.False(t, snapshot.Items[0].CanSteer,
		"a turn the queue did not dispatch states no kind, so no steer is offered")
}

func TestManagerBusyRefusalKeepsTheProviderTurnClassification(t *testing.T) {
	t.Parallel()

	// A dispatch can collide during the short interval before the queue sees the
	// provider's turn start. The refused item temporarily owns the turn columns.
	// RequeueBusy must replace that identity with the provider's classification.
	_, store := newStoreFixture(t)
	dispatcher := &onceDispatcher{firstErr: &DeliveryError{
		Err:                 errors.New("turn-1"),
		Outcome:             DispatchBusy,
		ActiveTurnSteerable: true,
	}}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	enqueued, err := manager.Enqueue(ctx, NewItem{
		ID: "reply", AgentID: "agent-1", Text: "steer this turn",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)

	snapshot := requireBusyRequeue(t, manager, enqueued)
	assert.Equal(t, []string{"reply"}, dispatcher.dispatches())
	assert.True(t, snapshot.ActiveTurn)
	assert.True(t, snapshot.ActiveTurnSteerable)
	assert.True(t, snapshot.Items[0].CanSteer,
		"the classified provider turn must keep Steer after the collided dispatch returns to the queue")
}

func TestManagerRetryBusyRefusalDrainsWhenTheTurnEndsInsideIt(t *testing.T) {
	t.Parallel()

	// Retry runs its own dispatch outside the drain loop, so the drainAgain
	// latch cannot cover it: the TurnEnded that lands during the provider call
	// schedules a drain that finds the item still DISPATCHING and gives up.
	// Retry must re-read the committed state and drain for itself, or the item
	// waits for a turn that already ended.
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{fail: errors.New("provider exploded")}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	ctx := context.Background()
	_, err := manager.Enqueue(ctx, NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 1 &&
			snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
	}, eventuallyWait, 10*time.Millisecond)

	// The retry collides with a turn, and that turn ends inside the refusal.
	busy := &onceDispatcher{firstErr: busyRefusal()}
	busy.firstEffect = func() { _, _ = manager.TurnEnded(context.Background(), "agent-1") }
	manager.dispatcher = busy
	_, err = manager.Retry(ctx, "agent-1", "one", false)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one", "one"}, busy.dispatches(),
		"the retried item goes out again with no further user action")
}

func TestManagerRepeatedTurnEndRestartsADrainAStoreErrorStopped(t *testing.T) {
	t.Parallel()

	// A store error stops the drain loop with the items still queued, the queue
	// unpaused and no turn in flight. Nothing schedules another drain, so the
	// only event left is the provider's turn flag -- which repeats a state the
	// queue already holds, and therefore moves no revision.
	store, dispatcher, manager := newRecordingManager(t)
	ctx := context.Background()

	// Enqueue through the STORE, which writes the item and schedules nothing.
	// That is exactly what the drain loop leaves behind when PrepareDispatch
	// fails: an item queued, the queue open, and no turn in flight.
	_, err := store.Enqueue(ctx, NewItem{
		ID: "one", AgentID: "agent-1", Text: "one",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	before, err := manager.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, before.Items, 1)
	require.False(t, before.ActiveTurn)
	require.False(t, before.Paused)
	require.Empty(t, dispatcher.dispatches(), "nothing scheduled a drain")

	// The clear repeats a state the queue already holds, so it moves no
	// revision -- and a drain that fires only on a real change never runs.
	_, err = manager.TurnEnded(ctx, "agent-1")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(ctx, "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"one"}, dispatcher.dispatches(),
		"the repeated clear restarted the loop the store error stopped")
}

type reentryQueueObserver struct {
	NopObserver
	changed  func(Snapshot)
	accepted func(AcceptedTranscript)
}

func (observer *reentryQueueObserver) QueueChanged(snapshot Snapshot) {
	if observer.changed != nil {
		observer.changed(snapshot)
	}
}

func (observer *reentryQueueObserver) InputAccepted(transcript AcceptedTranscript) {
	if observer.accepted != nil {
		observer.accepted(transcript)
	}
}

func TestManagerObserversCanReadCommittedQueueStateDuringReentry(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"enqueue", "pause", "manual pause", "retry", "steer", "drain", "restart begin", "restart finish"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			ctx := t.Context()
			input := NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"}
			if operation == "enqueue" {
				_, _, err := store.TurnStarted(ctx, "agent-1", false)
				require.NoError(t, err)
			}
			if operation == "retry" || operation == "steer" || operation == "drain" {
				_, err := store.Enqueue(ctx, input)
				require.NoError(t, err)
			}
			if operation == "retry" {
				prepared, _, err := store.PrepareDispatch(ctx, "agent-1", false)
				require.NoError(t, err)
				require.NotNil(t, prepared)
				_, err = store.FailDispatch(ctx, "agent-1", "one", assert.AnError, false)
				require.NoError(t, err)
			}
			if operation == "steer" {
				_, _, err := store.TurnStarted(ctx, "agent-1", true)
				require.NoError(t, err)
			}
			observer := &reentryQueueObserver{}
			manager := NewManager(store, &recordingDispatcher{steering: true}, observer)
			t.Cleanup(manager.StopAndWait)
			var restart *PlannedRestart
			if operation == "restart finish" {
				var err error
				restart, err = manager.BeginPlannedRestart(ctx, "agent-1")
				require.NoError(t, err)
			}
			var entered atomic.Bool
			observed := make(chan error, 1)
			nestedFinished := make(chan struct{})
			observer.changed = func(committed Snapshot) {
				if !entered.CompareAndSwap(false, true) {
					return
				}
				nestedResult := make(chan error, 1)
				go func() {
					current, err := manager.Snapshot(ctx, "agent-1")
					if err == nil && current.Revision < committed.Revision {
						err = fmt.Errorf("the observer read revision %d before committed revision %d", current.Revision, committed.Revision)
					}
					nestedResult <- err
					close(nestedFinished)
				}()
				select {
				case err := <-nestedResult:
					observed <- err
				case <-time.After(eventuallyWait):
					observed <- errors.New("the queue observer holds the coordinator lock across reentry")
				}
			}
			completed := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "enqueue":
					_, err = manager.Enqueue(ctx, input)
				case "pause":
					_, err = manager.Pause(ctx, "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
				case "manual pause":
					_, err = manager.SetPaused(ctx, "agent-1", true)
				case "retry":
					_, err = manager.Retry(ctx, "agent-1", "one", false)
				case "steer":
					_, err = manager.Steer(ctx, "agent-1", "one")
				case "drain":
					manager.NotifyDependencyReady("agent-1")
				case "restart begin":
					var hold *PlannedRestart
					hold, err = manager.BeginPlannedRestart(ctx, "agent-1")
					if err == nil {
						err = hold.Finish(ctx, false, true)
					}
				case "restart finish":
					err = restart.Finish(ctx, false, true)
				}
				completed <- err
			}()
			var observerErr error
			select {
			case observerErr = <-observed:
			case <-time.After(2 * eventuallyWait):
				t.Fatal("the queue observer blocked when it read the committed queue")
			}
			select {
			case err := <-completed:
				require.NoError(t, err)
			case <-time.After(eventuallyWait):
				t.Fatal("the queue operation did not finish after observer reentry")
			}
			select {
			case <-nestedFinished:
			case <-time.After(eventuallyWait):
				t.Fatal("the queue read did not finish after the observer returned")
			}
			manager.StopAndWait()
			assert.NoError(t, observerErr)
		})
	}
}

type afterAcceptDispatcher struct {
	recordingDispatcher
	afterAccept func()
}

func (dispatcher *afterAcceptDispatcher) Dispatch(item DispatchItem) (DispatchResult, error) {
	result, err := dispatcher.recordingDispatcher.Dispatch(item)
	result.AfterAccept = dispatcher.afterAccept
	return result, err
}

func TestManagerAfterAcceptCanReconcileTheNextTurnInOrder(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	_, err := store.Enqueue(ctx, NewItem{ID: "one", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "one"})
	require.NoError(t, err)
	observer := &reentryQueueObserver{}
	dispatcher := &afterAcceptDispatcher{}
	manager := NewManager(store, dispatcher, observer)
	t.Cleanup(manager.StopAndWait)
	var orderMu sync.Mutex
	var order []string
	appendOrder := func(value string) {
		orderMu.Lock()
		order = append(order, value)
		orderMu.Unlock()
	}
	observer.accepted = func(AcceptedTranscript) { appendOrder("accepted") }
	observer.changed = func(snapshot Snapshot) {
		if len(snapshot.Items) == 0 {
			appendOrder("accepted snapshot")
		}
	}
	completed := make(chan error, 1)
	nestedFinished := make(chan struct{})
	dispatcher.afterAccept = func() {
		appendOrder("after accept")
		nestedResult := make(chan error, 1)
		go func() {
			_, err := manager.TurnStarted(ctx, "agent-1", true)
			nestedResult <- err
			close(nestedFinished)
		}()
		select {
		case err := <-nestedResult:
			completed <- err
		case <-time.After(eventuallyWait):
			completed <- errors.New("the accepted-input handler holds the coordinator lock across reentry")
		}
	}
	manager.NotifyDependencyReady("agent-1")
	var callbackErr error
	select {
	case callbackErr = <-completed:
	case <-time.After(2 * eventuallyWait):
		t.Fatal("the accepted-input handler blocked when it reconciled the next turn")
	}
	select {
	case <-nestedFinished:
	case <-time.After(eventuallyWait):
		t.Fatal("the next turn did not finish after the accepted-input handler returned")
	}
	manager.StopAndWait()
	assert.NoError(t, callbackErr)
	orderMu.Lock()
	assert.Equal(t, []string{"accepted", "accepted snapshot", "after accept", "accepted snapshot"}, order)
	orderMu.Unlock()
	snapshot, err := store.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveTurn)
	assert.True(t, snapshot.ActiveTurnSteerable)
}

func TestManagerUncertaintyDuringTheSteerCallKeepsTheInput(t *testing.T) {
	t.Parallel()
	for _, providerErr := range []error{nil, ErrTurnEnded, ErrSteeringUnsupported, assert.AnError} {
		t.Run(fmt.Sprint(providerErr), func(t *testing.T) {
			f := newEchoQueueFixture(t, true)
			f.enqueue(t, "steer")
			f.dispatcher.onSteer = func(DispatchItem) {
				_, err := f.manager.ResolveUnechoedSteers(t.Context(), "agent-1", 1)
				require.NoError(t, err)
			}
			f.dispatcher.steerFail = providerErr
			snapshot, err := f.manager.Steer(t.Context(), "agent-1", "steer")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
			assert.True(t, snapshot.Paused)
			f.manager.StopAndWait()
			assert.Empty(t, f.dispatcher.dispatches())
			f.observer.mu.Lock()
			assert.Empty(t, f.observer.accepted)
			f.observer.mu.Unlock()
		})
	}
}

func TestManagerMixedSteerOutcomesKeepTheirInputIdentity(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	for _, id := range []string{"echo", "uncertain", "drop", "pending"} {
		f.enqueue(t, id)
		_, err := f.manager.Steer(t.Context(), "agent-1", id)
		require.NoError(t, err)
	}
	_, err := f.manager.AcceptEchoedSteers(t.Context(), "agent-1", 1)
	require.NoError(t, err)
	_, err = f.manager.ResolveUnechoedSteers(t.Context(), "agent-1", 1)
	require.NoError(t, err)
	snapshot, err := f.manager.RequeueDroppedSteers(t.Context(), "agent-1", 1)
	require.NoError(t, err)
	require.Equal(t, []string{"pending", "drop", "uncertain"}, queueSnapshotIDs(snapshot))
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[1].State)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[2].State)
	assert.True(t, snapshot.Paused)
	f.observer.mu.Lock()
	require.Len(t, f.observer.accepted, 1)
	assert.Equal(t, "echo", f.observer.accepted[0].ID)
	f.observer.mu.Unlock()
}

func TestAutomaticQuestionSteeringAfterABusyDispatch(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, fail: &DeliveryError{
		Err: errors.New("a turn already runs"), Outcome: DispatchBusy, ActiveTurnSteerable: true,
	}}
	observer := &recordingObserver{}
	manager := NewManager(store, dispatcher, observer)
	t.Cleanup(manager.StopAndWait)
	_, err := manager.Enqueue(t.Context(), NewItem{ID: "answer", AgentID: "agent-1",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: "Red"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		observer.mu.Lock()
		defer observer.mu.Unlock()
		return len(observer.accepted) == 1
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"answer"}, dispatcher.dispatches())
	dispatcher.mu.Lock()
	assert.Equal(t, []string{"answer"}, dispatcher.steered)
	dispatcher.mu.Unlock()
}

type queueTurnAdmission struct{ state agent.TurnState }
type queueTurnLease struct{}

func (queueTurnLease) Release()            {}
func (queueTurnAdmission) IsCurrent() bool { return true }
func (a queueTurnAdmission) Acquire() (agent.TurnState, agent.TurnStateLease) {
	return a.state, queueTurnLease{}
}

func TestAutomaticQuestionSteeringAfterTheTurnBecomesSteerable(t *testing.T) {
	t.Parallel()
	for _, providerReport := range []bool{false, true} {
		t.Run(fmt.Sprint(providerReport), func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			_, _, err := store.TurnStarted(t.Context(), "agent-1", false)
			require.NoError(t, err)
			dispatcher := &recordingDispatcher{steering: true}
			observer := &recordingObserver{}
			manager := NewManager(store, dispatcher, observer)
			t.Cleanup(manager.StopAndWait)
			_, err = manager.Enqueue(t.Context(), NewItem{ID: "answer", AgentID: "agent-1",
				Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: "Red"})
			require.NoError(t, err)
			coordinator := manager.coordinator("agent-1")
			require.Eventually(t, func() bool {
				coordinator.mu.Lock()
				defer coordinator.mu.Unlock()
				return !coordinator.draining
			}, eventuallyWait, 10*time.Millisecond)
			if providerReport {
				_, err = manager.ReconcileProviderTurn(t.Context(), "agent-1", queueTurnAdmission{state: agent.TurnState{Active: true, Steerable: true}})
			} else {
				_, err = manager.TurnStarted(t.Context(), "agent-1", true)
			}
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				observer.mu.Lock()
				defer observer.mu.Unlock()
				return len(observer.accepted) == 1
			}, eventuallyWait, 10*time.Millisecond)
			assert.Empty(t, dispatcher.dispatches())
			dispatcher.mu.Lock()
			assert.Equal(t, []string{"answer"}, dispatcher.steered)
			dispatcher.mu.Unlock()
		})
	}
}

// A provider whose user steers land at the echo still accepts a question
// answer's row at the steer: the row is LeapMux's own record, and no echo
// report is awaited for it.
func TestAutomaticQuestionSteeringAcceptsItsRowAtTheSteer(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, policy: agent.SteerPolicy{Disposition: agent.InputPendingEcho}}
	observer := &recordingObserver{}
	manager := NewManager(store, dispatcher, observer)
	t.Cleanup(manager.StopAndWait)
	_, _, err := store.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = manager.Enqueue(t.Context(), NewItem{ID: "answer", AgentID: "agent-1",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: "Red"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		snapshot, snapshotErr := manager.Snapshot(t.Context(), "agent-1")
		return snapshotErr == nil && len(snapshot.Items) == 0
	}, eventuallyWait, 10*time.Millisecond)
	dispatcher.mu.Lock()
	assert.Equal(t, []string{"answer"}, dispatcher.steered)
	dispatcher.mu.Unlock()
	// The acceptance is published to the observer after the transaction that
	// consumed the item has committed, so the snapshot poll above can observe
	// the empty queue while the InputAccepted publication is still in flight.
	require.Eventually(t, func() bool {
		observer.mu.Lock()
		defer observer.mu.Unlock()
		return len(observer.accepted) == 1
	}, eventuallyWait, 10*time.Millisecond)
	observer.mu.Lock()
	defer observer.mu.Unlock()
	assert.Equal(t, "answer", observer.accepted[0].ID)
}

func TestAutomaticQuestionSteeringDoesNotRepeatARefusedDelivery(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		err    error
		state  leapmuxv1.AgentInputState
		paused bool
	}{
		{name: "unsupported", err: ErrSteeringUnsupported, state: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED},
		{name: "ended", err: ErrTurnEnded, state: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED},
		{name: "uncertain", err: &DeliveryError{Err: assert.AnError, Outcome: DispatchUncertain}, state: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, paused: true},
		{name: "failed", err: assert.AnError, state: leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, paused: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			_, _, err := store.TurnStarted(t.Context(), "agent-1", true)
			require.NoError(t, err)
			dispatcher := &recordingDispatcher{steering: true, steerFail: test.err}
			observer := &recordingObserver{}
			manager := NewManager(store, dispatcher, observer)
			t.Cleanup(manager.StopAndWait)
			_, err = manager.Enqueue(t.Context(), NewItem{ID: "answer", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: "Red"})
			require.NoError(t, err)
			coordinator := manager.coordinator("agent-1")
			require.Eventually(t, func() bool {
				coordinator.mu.Lock()
				defer coordinator.mu.Unlock()
				return !coordinator.draining
			}, eventuallyWait, 10*time.Millisecond)
			snapshot, err := manager.Snapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, test.state, snapshot.Items[0].State)
			assert.Equal(t, test.paused, snapshot.Paused)
			assert.Empty(t, dispatcher.dispatches())
			dispatcher.mu.Lock()
			assert.Equal(t, []string{"answer"}, dispatcher.steered)
			dispatcher.mu.Unlock()
			observer.mu.Lock()
			assert.Empty(t, observer.accepted)
			observer.mu.Unlock()
		})
	}
}

func TestManagerAdvanceSteersAndResumesPausedQueue(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "steer me", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)

	snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.False(t, snapshot.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, snapshot.PauseReason)
	assert.Empty(t, snapshot.Items)

	dispatcher.mu.Lock()
	defer dispatcher.mu.Unlock()
	assert.Equal(t, []string{"agent-1"}, dispatcher.prepared)
	assert.Equal(t, []string{"h1"}, dispatcher.steered)
}

func TestManagerAdvancePreservesThePauseWhenSteerPolicyCannotBeRead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	policyErr := errors.New("the child route is unavailable")
	dispatcher := &recordingDispatcher{steering: true, policyErr: policyErr}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
	require.NoError(t, err)
	_, _, err = store.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "Steer the child.", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	before, err := store.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)

	_, err = manager.Advance(t.Context(), "agent-1", nil)
	require.ErrorIs(t, err, policyErr)
	after, err := store.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Empty(t, dispatcher.prepared)
	assert.Empty(t, dispatcher.steered)
}

func TestManagerAdvanceResumesAndDrainsAfterCleanTurnEndRequeue(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, steerFail: ErrTurnEnded}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "follow up", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	dispatcher.onSteer = func(DispatchItem) {
		_, err := manager.TurnEnded(t.Context(), "agent-1")
		require.NoError(t, err)
	}

	snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.False(t, snapshot.Paused)
	require.Eventually(t, func() bool {
		return len(dispatcher.dispatches()) == 1
	}, eventuallyWait, 10*time.Millisecond)
	assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
}

// Advance resumes a paused queue before its steer, because no steer goes
// through a pause. A crash during that steer pauses the queue again by its own
// path, so Advance never relaunches the crashed process.
func TestManagerAdvanceStaysPausedAfterACrashDuringItsSteer(t *testing.T) {
	t.Parallel()
	for _, surv := range []bool{false, true} {
		t.Run(fmt.Sprintf("survives=%t", surv), func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{
				steering: true,
				policy:   agent.SteerPolicy{SurvivesTurnEnd: surv},
			}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)

			_, err := manager.SetPaused(t.Context(), "agent-1", true)
			require.NoError(t, err)
			_, err = manager.TurnStarted(t.Context(), "agent-1", true)
			require.NoError(t, err)
			_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "steer", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			_, err = store.Enqueue(t.Context(), NewItem{ID: "h2", AgentID: "agent-1", Text: "later", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			dispatcher.onSteer = func(DispatchItem) {
				_, err := manager.Pause(t.Context(), "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
				require.NoError(t, err)
			}

			snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
			require.NoError(t, err)
			assert.True(t, snapshot.Paused)
			assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, snapshot.PauseReason)
			assert.Empty(t, dispatcher.dispatches())
		})
	}
}

// An earlier echo that turns uncertain during the advance's steer pauses the
// queue again, after the advance resumed it.
func TestManagerAdvanceStaysPausedWhenAnEarlierEchoTurnsUncertainDuringItsSteer(t *testing.T) {
	t.Parallel()
	f := newEchoQueueFixture(t, true)
	f.enqueue(t, "e0")
	f.enqueue(t, "h1")
	_, err := f.manager.Steer(t.Context(), "agent-1", "e0")
	require.NoError(t, err)
	_, err = f.manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)

	f.dispatcher.onSteer = func(DispatchItem) {
		_, err := f.manager.ResolveUnechoedSteers(t.Context(), "agent-1", 1)
		require.NoError(t, err)
	}

	snapshot, err := f.manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.True(t, snapshot.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN, snapshot.PauseReason)
	require.NotEmpty(t, snapshot.Items)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, snapshot.Items[0].State)
}

// Advance resumes a paused queue before its steer. A steer that fails, or that
// finds the agent not ready, pauses the queue again for its own cause.
func TestManagerAdvanceStaysPausedWhenItsSteerFailsOrIsNotReady(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		initial    leapmuxv1.AgentInputQueuePauseReason
		steerErr   error
		wantState  leapmuxv1.AgentInputState
		wantReason leapmuxv1.AgentInputQueuePauseReason
	}{
		{
			name:       "not ready pauses for the stopped agent",
			initial:    leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL,
			steerErr:   &DeliveryError{Err: errors.New("not ready"), Outcome: DispatchNotReady},
			wantState:  leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED,
			wantReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED,
		},
		{
			name:       "failed pauses for the failed delivery",
			initial:    leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED,
			steerErr:   errors.New("write failed"),
			wantState:  leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED,
			wantReason: leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{steering: true, steerFail: tc.steerErr}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)

			_, err := store.SetPaused(t.Context(), "agent-1", true, tc.initial)
			require.NoError(t, err)
			_, err = manager.TurnStarted(t.Context(), "agent-1", true)
			require.NoError(t, err)
			_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "steer", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)

			snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
			require.NoError(t, err)
			assert.True(t, snapshot.Paused)
			assert.Equal(t, tc.wantReason, snapshot.PauseReason)
			require.Len(t, snapshot.Items, 1)
			assert.Equal(t, tc.wantState, snapshot.Items[0].State)
			assert.NotEmpty(t, snapshot.Items[0].Error)
		})
	}
}

func TestManagerAdvanceRespectsLoginRecovery(t *testing.T) {
	t.Parallel()
	for _, required := range []bool{true, false} {
		t.Run(fmt.Sprintf("live requirement %v", required), func(t *testing.T) {
			t.Parallel()

			t.Run("blocks user message steer and resume when recovery is required", func(t *testing.T) {
				t.Parallel()
				_, store := newStoreFixture(t)
				dispatcher := &recordingDispatcher{steering: true}
				manager := NewManager(store, dispatcher, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)

				_, err := store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY)
				require.NoError(t, err)
				_, err = manager.TurnStarted(t.Context(), "agent-1", true)
				require.NoError(t, err)
				_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "blocked", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
				require.NoError(t, err)

				snapshot, err := manager.Advance(t.Context(), "agent-1", func(string) bool { return required })
				require.NoError(t, err)
				assert.True(t, snapshot.Paused)
				assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY, snapshot.PauseReason)
				dispatcher.mu.Lock()
				assert.Empty(t, dispatcher.steered)
				assert.Empty(t, dispatcher.prepared)
				dispatcher.mu.Unlock()
			})

			// A user's steer never goes through a pause, so the advance leaves the
			// answer alone. The automatic drain still steers it through the
			// process-recovery pause, because the agent waits for that answer.
			t.Run("leaves a question answer to the automatic drain when recovery is required", func(t *testing.T) {
				t.Parallel()
				_, store := newStoreFixture(t)
				dispatcher := &recordingDispatcher{steering: true}
				manager := NewManager(store, dispatcher, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)

				_, err := store.SetPaused(t.Context(), "agent-1", true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY)
				require.NoError(t, err)
				// Set the active turn without waking the background drain. This test drives Advance itself.
				_, _, err = store.TurnStarted(t.Context(), "agent-1", true)
				require.NoError(t, err)
				_, err = store.Enqueue(t.Context(), NewItem{ID: "q1", AgentID: "agent-1", Text: "yes", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER})
				require.NoError(t, err)

				snapshot, err := manager.Advance(t.Context(), "agent-1", func(string) bool { return required })
				require.NoError(t, err)
				assert.True(t, snapshot.Paused)
				require.Len(t, snapshot.Items, 1)
				assert.False(t, snapshot.Items[0].CanSteer, "no user steer goes through the pause")
				assert.True(t, snapshot.SteersAnswerAutomatically)
				dispatcher.mu.Lock()
				assert.Empty(t, dispatcher.steered)
				dispatcher.mu.Unlock()

				manager.scheduleDrain("agent-1")
				require.Eventually(t, func() bool {
					dispatcher.mu.Lock()
					defer dispatcher.mu.Unlock()
					return slices.Equal(dispatcher.steered, []string{"q1"})
				}, eventuallyWait, 10*time.Millisecond)
				waitForDrainToSettle(t, manager, "agent-1")
				after, err := store.Snapshot(t.Context(), "agent-1")
				require.NoError(t, err)
				assert.True(t, after.Paused, "the drain keeps the recovery pause")
				assert.Empty(t, after.Items)
			})

		})
	}
	// The advance resumes before it steers, so a recovery proposal that appears
	// during the steer stops nothing. The recovery's own path pauses the queue.
	t.Run("resumes before a steer that a later recovery proposal does not stop", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		var recovery atomic.Bool
		dispatcher := &recordingDispatcher{
			steering: true,
			onSteer:  func(DispatchItem) { recovery.Store(true) },
		}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = manager.TurnStarted(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "steer", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", func(string) bool { return recovery.Load() })
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Empty(t, snapshot.Items)
		dispatcher.mu.Lock()
		defer dispatcher.mu.Unlock()
		assert.Equal(t, []string{"h1"}, dispatcher.steered)
	})
}

func TestManagerAdvanceResumesAndPreemptsAtomically(t *testing.T) {
	t.Parallel()

	t.Run("resumes paused queue and interrupts active turn for the original head", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = manager.TurnStarted(t.Context(), "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "preempt me", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, "h1", snapshot.Items[0].ID)
	})

	t.Run("resumes idle paused queue without interrupting", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "send next", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Empty(t, dispatcher.interrupts())
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
	})

	t.Run("preempts a running queue directly", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(t.Context(), "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "cut in", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())
	})
}

func TestManagerAdvanceIgnoresOverlappingAdvanceAndDispatchingHead(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	dispatcher := &recordingDispatcher{
		steering:     true,
		steerStarted: started,
		steerRelease: release,
		steerFail:    errors.New("delivery failed"),
	}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)

	firstDone := make(chan Snapshot, 1)
	go func() {
		snap, advanceErr := manager.Advance(t.Context(), "agent-1", nil)
		assert.NoError(t, advanceErr)
		firstDone <- snap
	}()
	<-started

	// An overlapping Advance while the first steer is in flight is a no-op. The
	// first Advance resumed the queue before its steer, because no steer goes
	// through a pause.
	overlap, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.False(t, overlap.Paused)
	require.Len(t, overlap.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING, overlap.Items[0].State)

	close(release)
	first := <-firstDone
	assert.True(t, first.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED, first.PauseReason)

	dispatcher.mu.Lock()
	assert.Equal(t, []string{"h1"}, dispatcher.steered)
	dispatcher.mu.Unlock()
}

func TestManagerAdvanceDoesNotResumeWhileExternalSteerIsDispatching(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	started := make(chan struct{})
	release := make(chan struct{})
	dispatcher := &recordingDispatcher{
		steering:     true,
		steerStarted: started,
		steerRelease: release,
	}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)

	steerDone := make(chan error, 1)
	go func() {
		_, steerErr := manager.Steer(t.Context(), "agent-1", "h1")
		steerDone <- steerErr
	}()
	<-started
	// The user pauses while the steer is in flight. The pause cannot come
	// first, because no steer goes through a pause.
	_, err = manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)

	snap, err := manager.Advance(t.Context(), "agent-1", nil)
	require.NoError(t, err)
	assert.True(t, snap.Paused, "Advance must not resume while an external Steer holds an item DISPATCHING")

	close(release)
	require.NoError(t, <-steerDone)
}

func TestManagerAdvanceSteersRunningQueueAndNoOpsWhenIdle(t *testing.T) {
	t.Parallel()

	t.Run("steers running queue and holds row when RowAtEcho is set", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{
			steering: true,
			policy:   agent.SteerPolicy{Disposition: agent.InputPendingEcho},
		}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "steer running", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, "h1", snapshot.Items[0].ID)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)

		dispatcher.mu.Lock()
		assert.Equal(t, []string{"agent-1"}, dispatcher.prepared)
		assert.Equal(t, []string{"h1"}, dispatcher.steered)
		dispatcher.mu.Unlock()
	})

	t.Run("does nothing on a running idle queue", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Empty(t, snapshot.Items)
		assert.Empty(t, dispatcher.interrupts())
		dispatcher.mu.Lock()
		assert.Empty(t, dispatcher.prepared)
		assert.Empty(t, dispatcher.steered)
		dispatcher.mu.Unlock()
	})
}

func TestManagerAdvanceRefusesStoppedManagerAndRetiredAgent(t *testing.T) {
	t.Parallel()

	t.Run("stopped manager returns ErrManagerStopped", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		manager := NewManager(store, &recordingDispatcher{steering: true}, &recordingObserver{})
		manager.StopAndWait()

		_, err := manager.Advance(t.Context(), "agent-1", nil)
		assert.ErrorIs(t, err, ErrManagerStopped)
	})

	t.Run("retired agent returns snapshot without steering or resuming", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = manager.TurnStarted(t.Context(), "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "closed", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		require.NoError(t, manager.RetireAgent(t.Context(), "agent-1"))

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.True(t, snapshot.Paused)
		require.Len(t, snapshot.Items, 1)
		dispatcher.mu.Lock()
		assert.Empty(t, dispatcher.steered)
		assert.Empty(t, dispatcher.prepared)
		dispatcher.mu.Unlock()
	})
}

// Advance resumes the paused queue before its steer. A provider that turns out
// not to support the steer leaves the input queued in the resumed queue.
func TestManagerAdvanceResumesAndRequeuesOnSteeringUnsupported(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, steerFail: ErrSteeringUnsupported}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)

	_, err := manager.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "unsupported", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)

	snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
	assert.ErrorIs(t, err, ErrSteeringUnsupported)
	assert.False(t, snapshot.Paused)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snapshot.Items[0].State)
}

func TestManagerAdvanceRespectsAwaitingEchoHeadAndPlannedRestart(t *testing.T) {
	t.Parallel()

	t.Run("resumes paused queue with only awaiting-echo items without interrupting", func(t *testing.T) {
		t.Parallel()
		f := newEchoQueueFixture(t, true)
		f.enqueue(t, "e0")
		_, err := f.manager.Steer(t.Context(), "agent-1", "e0")
		require.NoError(t, err)
		// The steer goes first, because no steer goes through a pause.
		_, err = f.manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		f.dispatcher.mu.Lock()
		f.dispatcher.steering = false
		f.dispatcher.preemption = true
		f.dispatcher.mu.Unlock()

		snapshot, err := f.manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Empty(t, f.dispatcher.interrupts())
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
	})

	t.Run("resumes paused queue and preempts although an earlier steer awaits its echo", func(t *testing.T) {
		t.Parallel()
		f := newEchoQueueFixture(t, true)
		f.enqueue(t, "e0")
		f.enqueue(t, "h1")
		_, err := f.manager.Steer(t.Context(), "agent-1", "e0")
		require.NoError(t, err)
		// The steer goes first, because no steer goes through a pause.
		_, err = f.manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)
		f.dispatcher.mu.Lock()
		f.dispatcher.steering = false
		f.dispatcher.preemption = true
		f.dispatcher.mu.Unlock()

		snapshot, err := f.manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		assert.Equal(t, []string{"agent-1"}, f.dispatcher.interrupts())
		assert.Equal(t, []string{"e0", "h1"}, itemIDs(snapshot), "a row that the agent already holds keeps its place")
		assert.Equal(t, "h1", snapshot.BypassBackgroundWorkInputID)
	})

	t.Run("steers the queued head behind an awaiting-echo row and resumes", func(t *testing.T) {
		t.Parallel()
		f := newEchoQueueFixture(t, true)
		f.enqueue(t, "e0")
		f.enqueue(t, "h1")
		_, err := f.manager.Steer(t.Context(), "agent-1", "e0")
		require.NoError(t, err)
		// The steer goes first, because no steer goes through a pause.
		_, err = f.manager.SetPaused(t.Context(), "agent-1", true)
		require.NoError(t, err)

		snapshot, err := f.manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snapshot.Paused)
		require.Len(t, snapshot.Items, 2)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[0].State)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, snapshot.Items[1].State)
		f.dispatcher.mu.Lock()
		assert.Equal(t, []string{"e0", "h1"}, f.dispatcher.steered)
		f.dispatcher.mu.Unlock()
	})

	t.Run("keeps planned restart pause intact without interrupting or dispatching", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(t.Context(), "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(t.Context(), NewItem{ID: "h1", AgentID: "agent-1", Text: "wait", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		restart, err := manager.BeginPlannedRestart(t.Context(), "agent-1")
		require.NoError(t, err)

		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.True(t, snapshot.Paused)
		assert.Empty(t, dispatcher.interrupts())
		assert.Empty(t, dispatcher.dispatches())

		require.NoError(t, restart.Finish(t.Context(), true, true))
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
	})
}

func TestManagerBackgroundWorkBypassSteerPreemptAdvance(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("Steer dispatches head via Dispatch without PrepareSteer or Steer and leaves item 2 queued", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = manager.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		// Drain loop must not auto-dispatch while background task runs.
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		assert.Empty(t, dispatcher.dispatches())

		snap, err := manager.Steer(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(snap))
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		dispatcher.mu.Lock()
		assert.Empty(t, dispatcher.steered)
		assert.Empty(t, dispatcher.prepared)
		dispatcher.mu.Unlock()
		assert.Empty(t, dispatcher.interrupts())
	})

	t.Run("Preempt dispatches head via Dispatch without Interrupt and leaves item 2 queued", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = manager.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snap, err := manager.Preempt(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(snap.Snapshot))
		assert.False(t, snap.InterruptRequested)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		assert.Empty(t, dispatcher.interrupts())
	})

	t.Run("paused queue: Steer and Preempt refuse, Advance resumes first and checks hasRecovery outside the lock", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true, preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		// Neither a preemption nor a steer goes through a pause.
		_, err = manager.Preempt(ctx, "agent-1", "h1")
		assert.ErrorIs(t, err, ErrPreemptionState)
		_, err = manager.Steer(ctx, "agent-1", "h1")
		assert.ErrorIs(t, err, ErrSteeringState)
		assert.Empty(t, dispatcher.dispatches())

		var recoveryCalls atomic.Int32
		snap, err := manager.Advance(ctx, "agent-1", func(agentID string) bool {
			recoveryCalls.Add(1)
			// Re-entering Manager proves this goroutine does not hold c.mu.
			_, snapErr := manager.Snapshot(ctx, agentID)
			require.NoError(t, snapErr)
			return false
		})
		require.NoError(t, err)
		assert.False(t, snap.Paused, "Advance resumes the paused queue before its steer")
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		assert.Positive(t, recoveryCalls.Load())
		dispatcher.mu.Lock()
		assert.Empty(t, dispatcher.prepared, "Advance on idle+background work must not call PrepareSteer")
		assert.Empty(t, dispatcher.steered)
		dispatcher.mu.Unlock()
	})

	t.Run("mid-turn Steer calls PrepareSteer outside c.mu and falls through on steerTurnEnded with active background work", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(ctx, "agent-1", true)
		require.NoError(t, err)
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "steer", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		dispatcher.onPrepare = func(agentID string) {
			// Re-entering Manager from PrepareSteer proves c.mu is NOT held.
			_, snapErr := manager.Snapshot(ctx, agentID)
			require.NoError(t, snapErr)
		}
		dispatcher.onSteer = func(DispatchItem) {
			_, turnErr := manager.TurnEnded(ctx, "agent-1")
			require.NoError(t, turnErr)
		}
		dispatcher.steerFail = ErrTurnEnded

		snap, err := manager.Steer(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.Empty(t, snap.Items)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches(), "steerTurnEnded with active background work must fall through to Dispatch")
	})

	t.Run("mid-turn Steer bypasses via Dispatch when turn ends during PrepareSteer while background work stays active", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(ctx, "agent-1", true)
		require.NoError(t, err)
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		dispatcher.onPrepare = func(string) {
			_, turnErr := manager.TurnEnded(ctx, "agent-1")
			require.NoError(t, turnErr)
		}

		snap, err := manager.Steer(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		dispatcher.mu.Lock()
		assert.Empty(t, dispatcher.steered)
		assert.Equal(t, []string{"agent-1"}, dispatcher.prepared)
		dispatcher.mu.Unlock()
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(snap))
	})

	t.Run("Advance mid-turn steerTurnEnded falls through to bypass and resumes paused queue", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)
		_, err = manager.TurnStarted(ctx, "agent-1", true)
		require.NoError(t, err)
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		dispatcher.onSteer = func(DispatchItem) {
			_, turnErr := manager.TurnEnded(ctx, "agent-1")
			require.NoError(t, turnErr)
		}
		dispatcher.steerFail = ErrTurnEnded

		snap, err := manager.Advance(ctx, "agent-1", func(string) bool { return false })
		require.NoError(t, err)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		assert.False(t, snap.Paused)
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(snap))
	})

	// The advance resumed the queue before its steer, so a busy bypass after the
	// turn ended during that steer leaves the queue open, holding both inputs.
	t.Run("Advance mid-turn steerTurnEnded with a busy bypass leaves the resumed queue open", func(t *testing.T) {
		t.Parallel()

		t.Run("bypass DispatchBusy requeues the input", func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
				leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
			dispatcher := &recordingDispatcher{
				steering:  true,
				steerFail: ErrTurnEnded,
				fail:      &DeliveryError{Outcome: DispatchBusy, Err: agent.ErrAgentBusy},
			}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)

			_, err := manager.SetPaused(ctx, "agent-1", true)
			require.NoError(t, err)
			_, err = manager.TurnStarted(ctx, "agent-1", true)
			require.NoError(t, err)
			c := manager.coordinator("agent-1")
			require.Eventually(t, func() bool {
				c.mu.Lock()
				defer c.mu.Unlock()
				return !c.draining
			}, eventuallyWait, 10*time.Millisecond)
			_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)

			dispatcher.onSteer = func(DispatchItem) {
				_, turnErr := manager.TurnEnded(ctx, "agent-1")
				require.NoError(t, turnErr)
			}

			snap, err := manager.Advance(ctx, "agent-1", func(string) bool { return false })
			require.NoError(t, err)
			assert.False(t, snap.Paused)
			assert.Equal(t, []string{"h1", "h2"}, queueSnapshotIDs(snap))
		})
	})

	t.Run("Advance on paused idle queue with active background work and supportsPreempt resumes and bypasses without Interrupt", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snap, err := manager.Advance(ctx, "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snap.Paused)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		assert.Empty(t, dispatcher.interrupts())
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(snap))
	})
}

func TestManagerPreemptAndAdvanceDuringActiveTurnWithBackgroundWork(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("Preempt records bypass so TurnEnded dispatches head while item 2 stays held", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(ctx, "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h2", AgentID: "agent-1", Text: "second", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snap, err := manager.Preempt(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.Equal(t, "h1", snap.BypassBackgroundWorkInputID)
		assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())

		// Ending turn while background task still runs must dispatch h1 only.
		_, err = manager.TurnEnded(ctx, "agent-1")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())

		// End h1's turn while background task STILL runs: h2 must remain held.
		_, err = manager.TurnEnded(ctx, "agent-1")
		require.NoError(t, err)
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
		after, err := manager.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		assert.Equal(t, []string{"h2"}, queueSnapshotIDs(after))
		assert.Empty(t, after.BypassBackgroundWorkInputID)
	})

	t.Run("failed Interrupt clears recorded preempt bypass", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{preemption: true, interruptFail: assert.AnError}
		observer := &recordingObserver{}
		manager := NewManager(store, dispatcher, observer)
		t.Cleanup(manager.StopAndWait)

		_, err := manager.TurnStarted(ctx, "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snap, err := manager.Preempt(ctx, "agent-1", "h1")
		assert.ErrorIs(t, err, assert.AnError)
		assert.Empty(t, snap.BypassBackgroundWorkInputID, "failed Interrupt must clear bypass_background_work_input_id")
		after, err := manager.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		assert.Empty(t, after.BypassBackgroundWorkInputID)

		observer.mu.Lock()
		sawRecorded := false
		for _, s := range observer.snapshots {
			if s.BypassBackgroundWorkInputID == "h1" {
				sawRecorded = true
			}
		}
		lastBypass := observer.snapshots[len(observer.snapshots)-1].BypassBackgroundWorkInputID
		observer.mu.Unlock()
		assert.True(t, sawRecorded, "Preempt must record bypass before calling Interrupt")
		assert.Empty(t, lastBypass, "failed Interrupt must publish cleared bypass snapshot")
	})

	t.Run("Advance during active turn with background work records bypass and dispatches on TurnEnded", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{preemption: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.SetPaused(ctx, "agent-1", true)
		require.NoError(t, err)
		_, err = manager.TurnStarted(ctx, "agent-1", false)
		require.NoError(t, err)
		_, err = store.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "first", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		// Paused -> Advance resumes then records bypass + interrupts atomically.
		snap, err := manager.Advance(ctx, "agent-1", nil)
		require.NoError(t, err)
		assert.False(t, snap.Paused)
		assert.Equal(t, "h1", snap.BypassBackgroundWorkInputID)
		assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())

		_, err = manager.TurnEnded(ctx, "agent-1")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
	})
}

func TestManagerBackgroundWorkHoldAutoDrainAndBusyRequeue(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("holds behind running background task and auto-drains on BackgroundWorkChanged", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "wait for bg", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		c := manager.coordinator("agent-1")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		assert.Empty(t, dispatcher.dispatches())

		// Close background task and notify BackgroundWorkChanged -> drains automatically.
		_, err = database.ExecContext(ctx, `UPDATE agent_background_tasks SET status = ? WHERE owner_agent_id = 'agent-1' AND row_key = 'task-1'`, bgtask.StatusSucceeded)
		require.NoError(t, err)
		_, err = manager.BackgroundWorkChanged(ctx, "agent-1")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"h1"}, dispatcher.dispatches())
	})

	t.Run("BackgroundWorkChangedTree wakes a queued child whose grandchild finished", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		createChildAgentRow(t, database, "child-a", "agent-1")
		createChildAgentRow(t, database, "grandchild", "child-a")
		insertBackgroundTaskRow(t, database, "agent-1", "child-row", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SUBAGENT, bgtask.RoleChildTask, "child-a", "", bgtask.StatusSucceeded)
		insertBackgroundTaskRow(t, database, "agent-1", "grand-row", 2,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SUBAGENT, bgtask.RoleChildTask, "grandchild", "child-a", bgtask.StatusRunning)

		dispatcher := &recordingDispatcher{steering: true}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.Enqueue(ctx, NewItem{ID: "c1", AgentID: "child-a", Text: "hi child", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
		c := manager.coordinator("child-a")
		require.Eventually(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return !c.draining
		}, eventuallyWait, 10*time.Millisecond)
		assert.Empty(t, dispatcher.dispatches())

		_, err = database.ExecContext(ctx, `UPDATE agent_background_tasks SET status = ? WHERE owner_agent_id = 'agent-1' AND row_key = 'grand-row'`, bgtask.StatusSucceeded)
		require.NoError(t, err)
		require.NoError(t, manager.BackgroundWorkChangedTree(ctx, "agent-1"))
		require.Eventually(t, func() bool {
			return len(dispatcher.dispatches()) == 1
		}, eventuallyWait, 10*time.Millisecond)
		assert.Equal(t, []string{"c1"}, dispatcher.dispatches())
	})

	t.Run("ErrAgentBusy during bypass dispatch requeues cleanly via RequeueBusy", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		dispatcher := &recordingDispatcher{
			steering: true,
			fail:     &DeliveryError{Outcome: DispatchBusy, Err: agent.ErrAgentBusy},
		}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		_, err := manager.Enqueue(ctx, NewItem{ID: "h1", AgentID: "agent-1", Text: "race wake turn", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)

		snap, err := manager.Steer(ctx, "agent-1", "h1")
		require.NoError(t, err)
		assert.False(t, snap.Paused, "busy refusal must keep the queue open")
		require.Len(t, snap.Items, 1)
		assert.Equal(t, "h1", snap.Items[0].ID)
		assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, snap.Items[0].State)
		assert.Empty(t, snap.Items[0].Error)
	})
}

func TestManagerRecoverStateRunsBeforeRecoverAtomically(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("publishes post-sweep snapshot with WORKER_RESTARTED pause and ActiveBackgroundWork false", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		_, err := store.Enqueue(ctx, NewItem{
			ID: "in-1", AgentID: "agent-1",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "waiting",
		})
		require.NoError(t, err)

		observer := &recordingObserver{}
		manager := NewManager(NewStore(database, nil), &recordingDispatcher{}, observer)
		t.Cleanup(manager.StopAndWait)

		require.NoError(t, manager.RecoverState(ctx, func(txCtx context.Context, tx *sql.Tx) error {
			_, execErr := tx.ExecContext(txCtx, `UPDATE agent_background_tasks SET status = ? WHERE status IN (?, ?)`,
				bgtask.StatusInterrupted, bgtask.StatusPending, bgtask.StatusRunning)
			return execErr
		}))

		observer.mu.Lock()
		snapshots := append([]Snapshot(nil), observer.snapshots...)
		observer.mu.Unlock()
		require.Len(t, snapshots, 1)
		assert.True(t, snapshots[0].Paused)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_WORKER_RESTARTED, snapshots[0].PauseReason)
		assert.False(t, snapshots[0].ActiveBackgroundWork)
	})

	t.Run("rolls back and publishes nothing when beforeRecover fails", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		_, err := store.Enqueue(ctx, NewItem{
			ID: "in-1", AgentID: "agent-1",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "waiting",
		})
		require.NoError(t, err)

		observer := &recordingObserver{}
		manager := NewManager(NewStore(database, nil), &recordingDispatcher{}, observer)
		t.Cleanup(manager.StopAndWait)

		wantErr := errors.New("sweep failed")
		err = manager.RecoverState(ctx, func(txCtx context.Context, tx *sql.Tx) error {
			if _, execErr := tx.ExecContext(txCtx, `UPDATE agent_background_tasks SET status = ? WHERE status IN (?, ?)`,
				bgtask.StatusInterrupted, bgtask.StatusPending, bgtask.StatusRunning); execErr != nil {
				return execErr
			}
			return wantErr
		})
		require.ErrorIs(t, err, wantErr)
		observer.mu.Lock()
		published := len(observer.snapshots)
		observer.mu.Unlock()
		assert.Zero(t, published)

		var status bgtask.Status
		require.NoError(t, database.QueryRowContext(ctx, `SELECT status FROM agent_background_tasks WHERE owner_agent_id = 'agent-1' AND row_key = 'task-1'`).Scan(&status))
		assert.Equal(t, bgtask.StatusRunning, status)
	})
}

func TestManagerStageInitialMessage_CustomIDAndFallback(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("stores trimmed caller-supplied input ID", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		tx, err := database.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, manager.StageInitialMessage(ctx, tx, "agent-1", "  custom-req-99  ", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "Start the run", nil, nil))
		require.NoError(t, tx.Commit())

		snapshot, err := manager.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, "custom-req-99", snapshot.Items[0].ID)
		assert.Equal(t, "Start the run", snapshot.Items[0].TextPreview)
	})

	t.Run("falls back to generated ID when input ID is blank", func(t *testing.T) {
		t.Parallel()
		for _, blankID := range []string{"", "   ", "\t\n "} {
			database, store := newStoreFixture(t)
			manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)

			tx, err := database.BeginTx(ctx, nil)
			require.NoError(t, err)
			require.NoError(t, manager.StageInitialMessage(ctx, tx, "agent-1", blankID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "Start the run", nil, nil))
			require.NoError(t, tx.Commit())

			snapshot, err := manager.Snapshot(ctx, "agent-1")
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 1)
			gotID := snapshot.Items[0].ID
			assert.NotEmpty(t, strings.TrimSpace(gotID), "blank input ID %q must generate a non-blank ID", blankID)
			assert.Equal(t, strings.TrimSpace(gotID), gotID)
		}
	})

	t.Run("accepts a custom input ID at the 256-byte limit", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		maxID := strings.Repeat("a", maxQueueIdentityByteCount)
		tx, err := database.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, manager.StageInitialMessage(ctx, tx, "agent-1", maxID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "Start the run", nil, nil))
		require.NoError(t, tx.Commit())

		snapshot, err := manager.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		require.Len(t, snapshot.Items, 1)
		assert.Equal(t, maxID, snapshot.Items[0].ID)
	})

	t.Run("rejects invalid custom input ID", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			id   string
		}{
			{name: "embedded NUL byte", id: "bad\x00id"},
			{name: "exceeds 256 bytes", id: strings.Repeat("a", maxQueueIdentityByteCount+1)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				database, store := newStoreFixture(t)
				manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)

				tx, err := database.BeginTx(ctx, nil)
				require.NoError(t, err)
				err = manager.StageInitialMessage(ctx, tx, "agent-1", tc.id, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "Start the run", nil, nil)
				require.ErrorIs(t, err, ErrInvalidInput)
				require.NoError(t, tx.Rollback())
			})
		}
	})

	t.Run("stages text with attachments and attachment-only inputs in one tx", func(t *testing.T) {
		t.Parallel()
		pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00, 0x0d}
		cases := []struct {
			name    string
			inputID string
			text    string
		}{
			{name: "text and PNG attachment", inputID: "with-text-1", text: "Inspect this screenshot"},
			{name: "attachment-only with custom ID", inputID: "attach-only-1", text: ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				database, store := newStoreFixture(t)
				manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)

				tx, err := database.BeginTx(ctx, nil)
				require.NoError(t, err)
				require.NoError(t, manager.StageInitialMessage(ctx, tx, "agent-1", tc.inputID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, tc.text, []Attachment{
					{Filename: "shot.png", MimeType: "image/png", Data: pngBytes},
				}, nil))
				require.NoError(t, tx.Commit())

				snapshot, err := manager.Snapshot(ctx, "agent-1")
				require.NoError(t, err)
				require.Len(t, snapshot.Items, 1)
				assert.Equal(t, tc.inputID, snapshot.Items[0].ID)
				assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, snapshot.Items[0].Kind)
				assert.Equal(t, tc.text, snapshot.Items[0].TextPreview)
				require.Len(t, snapshot.Items[0].Metadata, 1)
				assert.Equal(t, "shot.png", snapshot.Items[0].Metadata[0].Filename)
				assert.Equal(t, "image/png", snapshot.Items[0].Metadata[0].MimeType)
				assert.Equal(t, int64(len(pngBytes)), snapshot.Items[0].Metadata[0].Size)
			})
		}
	})
}

func TestManagerExecuteDispatch_TwoPhasePrepareContext(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("runs PrepareContext before reserving seq and calling Dispatch", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		var order []string
		var dispatchedSeq int64
		var mu sync.Mutex
		dispatcher := &recordingDispatcher{
			prepareContextFn: func(item DispatchItem) error {
				mu.Lock()
				order = append(order, "prepare:"+item.ID)
				mu.Unlock()
				// No reserved sequence exists before ReservePrepared runs.
				assert.Zero(t, item.ReservedSeq)
				return nil
			},
		}
		wrappingDispatcher := &prepareOrderDispatcher{
			recordingDispatcher: dispatcher,
			onDispatch: func(item DispatchItem) {
				mu.Lock()
				order = append(order, "dispatch:"+item.ID)
				dispatchedSeq = item.ReservedSeq
				mu.Unlock()
			},
		}
		manager := NewManager(store, wrappingDispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		require.NoError(t, dbtest.StoreControlResponse(ctx, database, gendb.ControlResponseAnswer{
			AgentID:              "agent-1",
			RequestID:            "req-plan-1",
			ClaimToken:           "claim-1",
			State:                leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED,
			InputID:              "plan-exec-1",
			PlanApprovalSettings: []byte(`{"clearContext":true}`),
		}))
		_, err := manager.Enqueue(ctx, NewItem{
			ID:             "plan-exec-1",
			AgentID:        "agent-1",
			Kind:           leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
			Text:           "Execute the approved plan.",
			PrepareContext: true,
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			snapshot, snapErr := manager.Snapshot(ctx, "agent-1")
			return snapErr == nil && len(snapshot.Items) == 0
		}, eventuallyWait, 10*time.Millisecond)

		mu.Lock()
		gotOrder := append([]string(nil), order...)
		gotSeq := dispatchedSeq
		mu.Unlock()
		assert.Equal(t, []string{"prepare:plan-exec-1", "dispatch:plan-exec-1"}, gotOrder)
		assert.Positive(t, gotSeq, "ReservePrepared must assign a positive sequence before Dispatch")

		var storedSeq int64
		require.NoError(t, database.QueryRowContext(ctx, `SELECT seq FROM messages WHERE agent_id = 'agent-1' ORDER BY seq DESC LIMIT 1`).Scan(&storedSeq))
		assert.Equal(t, gotSeq, storedSeq)
	})

	t.Run("PrepareContext failure pauses item without calling Dispatch or writing a row", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		prepareErr := errors.New("clear context refused")
		dispatcher := &recordingDispatcher{
			prepareContextFn: func(DispatchItem) error {
				return prepareErr
			},
		}
		manager := NewManager(store, dispatcher, &recordingObserver{})
		t.Cleanup(manager.StopAndWait)

		require.NoError(t, dbtest.StoreControlResponse(ctx, database, gendb.ControlResponseAnswer{
			AgentID:              "agent-1",
			RequestID:            "req-plan-fail",
			ClaimToken:           "claim-fail",
			State:                leapmuxv1.ControlDeliveryState_CONTROL_DELIVERY_STATE_COMPLETED,
			InputID:              "plan-exec-fail",
			PlanApprovalSettings: []byte(`{"clearContext":true}`),
		}))
		_, err := manager.Enqueue(ctx, NewItem{
			ID:             "plan-exec-fail",
			AgentID:        "agent-1",
			Kind:           leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_PLAN_EXECUTION,
			Text:           "Execute the approved plan.",
			PrepareContext: true,
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			snapshot, snapErr := manager.Snapshot(ctx, "agent-1")
			return snapErr == nil && snapshot.Paused && len(snapshot.Items) == 1 &&
				snapshot.Items[0].State == leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
		}, eventuallyWait, 10*time.Millisecond)

		dispatcher.mu.Lock()
		dispatched := append([]string(nil), dispatcher.dispatched...)
		dispatcher.mu.Unlock()
		assert.Empty(t, dispatched, "Dispatch must not run when PrepareContext fails")

		var msgCount int
		require.NoError(t, database.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE agent_id = 'agent-1'`).Scan(&msgCount))
		assert.Zero(t, msgCount, "PrepareContext failure must leave no persisted or reserved message row")
	})
}

type prepareOrderDispatcher struct {
	*recordingDispatcher
	onDispatch func(DispatchItem)
}

func (d *prepareOrderDispatcher) Dispatch(item DispatchItem) (DispatchResult, error) {
	if d.onDispatch != nil {
		d.onDispatch(item)
	}
	return d.recordingDispatcher.Dispatch(item)
}

func approveRecoveredQueue(context.Context, string) (bool, error) { return true, nil }

func TestOverlappingForkReadersReleaseSourceInputOnce(t *testing.T) {
	t.Parallel()
	_, dispatcher, manager := newRecordingManager(t)
	ctx, cancel := context.WithTimeout(t.Context(), eventuallyWait)
	defer cancel()
	const id = "agent-1"
	first, err := manager.HoldForkSource(ctx, id)
	require.NoError(t, err)
	second, err := manager.HoldForkSource(ctx, id)
	require.NoError(t, err)
	waiting, err := manager.Enqueue(ctx, NewItem{ID: "after-fork", AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "Continue here."})
	require.NoError(t, err)

	assert.False(t, waiting.Items[0].DispatchesNow)
	current, err := manager.Snapshot(ctx, id)
	require.NoError(t, err)
	assert.False(t, current.Items[0].DispatchesNow)
	var releases sync.WaitGroup
	for range 2 {
		releases.Go(first)
	}
	releases.Wait()
	require.NoError(t, manager.WaitForRetiredDispatch(ctx, id))
	assert.Empty(t, dispatcher.dispatches(), "the second fork still reads the original session")
	second()
	require.NoError(t, manager.WaitForRetiredDispatch(ctx, id))
	assert.Equal(t, []string{"after-fork"}, dispatcher.dispatches())
	_, err = manager.HoldForkSource(ctx, id)
	require.ErrorIs(t, err, ErrConflict, "the dispatched input now owns the active turn")
}

func TestForkSourceRejectsDirectDispatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	database, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{steering: true, preemption: true}
	m := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(m.StopAndWait)
	const id = "agent-1"
	_, err := store.Enqueue(ctx, NewItem{ID: "one", AgentID: id, Text: "test", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	_, _, err = store.PrepareDispatch(ctx, id, false)
	require.NoError(t, err)
	_, err = store.FailDispatch(ctx, id, "one", assert.AnError, false)
	require.NoError(t, err)
	release, err := m.HoldForkSource(ctx, id)
	require.NoError(t, err)
	defer release()
	if restart, err := m.BeginPlannedRestart(ctx, id); err == nil {
		require.NoError(t, restart.Finish(ctx, false, true))
		assert.Fail(t, "restart took a fork source")
	} else {
		assert.ErrorIs(t, err, ErrConflict)
	}
	_, err = m.Retry(ctx, id, "one", false)
	assert.ErrorIs(t, err, ErrConflict)
	assert.Empty(t, dispatcher.dispatches())
	insertBackgroundTaskRow(t, database, id, "shell", 1, leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
	_, err = m.Steer(ctx, id, "one")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = m.Preempt(ctx, id, "one")
	assert.ErrorIs(t, err, ErrConflict)
}
func TestForkSourceMustExist(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	t.Cleanup(m.StopAndWait)
	release, err := m.HoldForkSource(t.Context(), "missing")
	if release != nil {
		release()
	}
	assert.ErrorIs(t, err, ErrNotFound)
	assert.NotContains(t, m.coordinators, "missing")
}

func newRecordingManager(t *testing.T) (*Store, *recordingDispatcher, *Manager) {
	t.Helper()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{}
	manager := NewManager(store, dispatcher, &recordingObserver{})
	t.Cleanup(manager.StopAndWait)
	return store, dispatcher, manager
}

func (d *recordingDispatcher) LoginRecoveryRequired(id string) bool {
	return d.loginRecoveryRequired != nil && d.loginRecoveryRequired(id)
}

func TestManagerRetryLoginAdmission(t *testing.T) {
	t.Parallel()
	for _, conflict := range []string{"issue", "revision", "restart"} {
		t.Run(conflict, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			_, store := newStoreFixture(t)
			d := &recordingDispatcher{}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			const id = "agent-1"
			_, err := store.Enqueue(ctx, NewItem{ID: "retry", AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "uncertain"})
			require.NoError(t, err)
			prepared, _, err := store.PrepareDispatch(ctx, id, false)
			require.NoError(t, err)
			require.NotNil(t, prepared)
			before, err := store.FailDispatch(ctx, id, "retry", assert.AnError, true)
			require.NoError(t, err)
			var guard *InputRecoveryRestart
			d.loginRecoveryRequired = func(id string) bool {
				_, err := m.Snapshot(ctx, id)
				require.NoError(t, err)
				switch conflict {
				case "revision":
					_, err = m.RefreshSnapshot(ctx, id)
				case "restart":
					guard, err = m.BeginManualRestart(ctx, id)
				case "issue":
					return true
				}
				require.NoError(t, err)
				return false
			}
			_, err = m.Retry(ctx, id, "retry", true)
			if guard != nil {
				require.NoError(t, guard.FinishInputRecovery(ctx, false, 0))
				require.ErrorIs(t, err, ErrPlannedRestart)
			} else {
				require.ErrorIs(t, err, ErrConflict)
			}
			after, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before.Items, after.Items)
			assert.Equal(t, before.PauseReason, after.PauseReason)
			assert.Empty(t, d.dispatches())
			d.loginRecoveryRequired = nil
			_, err = m.Retry(ctx, id, "retry", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"retry"}, d.dispatches())
		})
	}
}

func TestManagerSteer_CompletedWithoutTurnAcceptsImmediatelyOnRowAtEcho(t *testing.T) {
	t.Parallel()
	for _, turnEndsConcurrently := range []bool{false, true} {
		name := "turn stays active"
		if turnEndsConcurrently {
			name = "turn ends concurrently"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			_, store := newStoreFixture(t)
			observer := &recordingObserver{}
			dispatcher := &recordingDispatcher{
				steering:     true,
				policy:       agent.SteerPolicy{Disposition: agent.InputPendingEcho, SurvivesTurnEnd: false},
				completed:    true,
				steerReceipt: agent.NativeInputReceipt{SessionID: "session", InputID: "command"},
			}
			manager := NewManager(store, dispatcher, observer)
			t.Cleanup(manager.StopAndWait)

			_, err := manager.TurnStarted(ctx, "agent-1", true)
			require.NoError(t, err)
			_, err = store.Enqueue(ctx, NewItem{
				ID: "cmd-steer", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "/status",
			})
			require.NoError(t, err)

			if turnEndsConcurrently {
				dispatcher.onSteer = func(DispatchItem) {
					_, turnErr := manager.TurnEnded(ctx, "agent-1")
					require.NoError(t, turnErr)
				}
			}

			snap, err := manager.Steer(ctx, "agent-1", "cmd-steer")
			require.NoError(t, err)
			assert.Empty(t, snap.Items, "synchronous steered command must accept immediately without entering AWAITING_ECHO")
			assert.Equal(t, !turnEndsConcurrently, snap.ActiveTurn)
			observer.mu.Lock()
			accepted := slices.Clone(observer.accepted)
			observer.mu.Unlock()
			require.Len(t, accepted, 1)
			assert.Positive(t, accepted[0].Seq)
		})
	}
}
