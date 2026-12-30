package inputqueue

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	pauseRunEnded     = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED
	kindUserMessage   = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE
	kindAutomation    = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION
	kindServerError   = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR
	stateQueued       = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
	stateFailed       = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED
	stateUncertain    = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN
	stateDispatching  = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING
	stateAwaitingEcho = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO
)

func storedPause(t *testing.T, database *sql.DB) (leapmuxv1.AgentInputQueuePauseReason, pauseOwner) {
	t.Helper()
	var reason, owner sql.NullInt64
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT pause_reason, pause_owner FROM agent_input_queue_state WHERE agent_id = 'agent-1'`).Scan(&reason, &owner))
	return leapmuxv1.AgentInputQueuePauseReason(reason.Int64), pauseOwner(owner.Int64)
}

func requireRunEnded(t *testing.T, database *sql.DB, why string) {
	t.Helper()
	reason, owner := storedPause(t, database)
	assert.Equal(t, pauseRunEnded, reason, why)
	assert.Equal(t, pauseOwnerRunEnded, owner, why)
}

func ofKinds(kinds ...leapmuxv1.AgentInputKind) func(ItemMetadata) bool {
	return func(item ItemMetadata) bool { return slices.Contains(kinds, item.Kind) }
}

func endWork(t *testing.T, m *Manager, match func(ItemMetadata) bool) Snapshot {
	t.Helper()
	snapshot, err := m.EndAgentWork(t.Context(), "agent-1", match, nil)
	require.NoError(t, err)
	return snapshot
}

func enqueueKind(t *testing.T, m *Manager, id string, kind leapmuxv1.AgentInputKind) {
	t.Helper()
	_, err := m.Enqueue(t.Context(), NewItem{ID: id, AgentID: "agent-1", Kind: kind, Text: id})
	require.NoError(t, err)
}

func admitAll(context.Context, string) (bool, error) { return true, nil }

func continueRun(*sql.Tx) (bool, error) { return true, nil }

func TestEndAgentWork_RemovesPausesAndAppliesInOneTransaction(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	observer := &recordingObserver{}
	m := NewManager(store, &recordingDispatcher{}, observer)
	t.Cleanup(m.StopAndWait)
	// A turn that runs keeps the drain away from the messages.
	_, err := m.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	enqueueKind(t, m, "event", kindAutomation)
	enqueueKind(t, m, "user", kindUserMessage)
	_, err = m.Enqueue(t.Context(), NewItem{ID: "agent", AgentID: "agent-1", Kind: kindUserMessage, Text: "agent",
		Sender: &AgentSender{TabID: "helper", Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}})
	require.NoError(t, err)
	require.NoError(t, m.ScheduleAutoRetry(t.Context(), "agent-1", agent.AutoRetrySchedule{Kind: kindServerError}))
	before, err := m.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	require.Len(t, before.Items, 4)

	refused := errors.New("the row of the run changed")
	_, err = m.EndAgentWork(t.Context(), "agent-1", func(ItemMetadata) bool { return true }, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE agents SET title = 'changed' WHERE id = 'agent-1'`)
		require.NoError(t, err)
		return refused
	})
	require.ErrorIs(t, err, refused)
	after, err := m.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, before, after, "a refused write changes nothing")
	var title string
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT title FROM agents WHERE id = 'agent-1'`).Scan(&title))
	assert.Empty(t, title)

	match := func(item ItemMetadata) bool {
		return item.Kind == kindAutomation || IsAutoRetryKind(item.Kind) || item.Sender != nil && item.Sender.TabID == "helper"
	}
	ended, err := m.EndAgentWork(t.Context(), "agent-1", match, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE agents SET title = 'ended' WHERE id = 'agent-1'`)
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"user"}, itemIDs(ended))
	assert.Equal(t, pauseRunEnded, ended.PauseReason)
	assert.Greater(t, ended.Revision, before.Revision, "the browser sees a new revision")
	assert.Equal(t, ended.Revision, lastObservedRevision(observer))
	assert.True(t, ended.ActiveTurn, "the caller interrupts the turn afterwards")
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT title FROM agents WHERE id = 'agent-1'`).Scan(&title))
	assert.Equal(t, "ended", title)
	delay, err := readServerErrorDelay(t.Context(), database, "agent-1")
	require.NoError(t, err)
	assert.Equal(t, autoRetryInitialDelay, delay, "the cycle of the removed retry is over")

	_, receipt, err := m.EnqueueWithReceipt(t.Context(), NewItem{ID: "event", AgentID: "agent-1", Kind: kindAutomation, Text: "event"})
	require.NoError(t, err)
	assert.Equal(t, EnqueueReceipt{}, receipt, "a repeated request for a removed input queues nothing")
}

func TestEndAgentWork_WorksASecondTime(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, nil)
	t.Cleanup(m.StopAndWait)
	first := endWork(t, m, ofKinds(kindAutomation, kindServerError))
	enqueueKind(t, m, "event", kindAutomation)
	enqueueKind(t, m, "user", kindUserMessage)
	require.NoError(t, m.ScheduleAutoRetry(t.Context(), "agent-1", agent.AutoRetrySchedule{Kind: kindServerError}))
	second := endWork(t, m, ofKinds(kindAutomation, kindServerError))
	assert.Equal(t, []string{"user"}, itemIDs(second))
	assert.Greater(t, second.Revision, first.Revision)
	requireRunEnded(t, database, "after the second call")
}

func TestEndAgentWork_ReplacesEveryOtherPause(t *testing.T) {
	t.Parallel()
	for name, pause := range map[string]func(*testing.T, *Manager){
		"none": func(*testing.T, *Manager) {},
		"by hand": func(t *testing.T, m *Manager) {
			_, err := m.SetPaused(t.Context(), "agent-1", true)
			require.NoError(t, err)
		},
		"archive": func(t *testing.T, m *Manager) {
			_, err := m.PauseForArchive(t.Context(), "agent-1")
			require.NoError(t, err)
		},
		"a planned restart": func(t *testing.T, m *Manager) {
			restart, err := m.BeginPlannedRestart(t.Context(), "agent-1")
			require.NoError(t, err)
			t.Cleanup(func() { _ = restart.Finish(context.Background(), true, true) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			m := NewManager(store, &recordingDispatcher{}, nil)
			t.Cleanup(m.StopAndWait)
			pause(t, m)
			endWork(t, m, nil)
			requireRunEnded(t, database, name)
		})
	}
}

// A message that arrives at the same moment waits for the lock of the queue, and then behind the pause.
func TestEndAgentWork_AMessageAtTheSameMomentWaits(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{}
	m := NewManager(store, dispatcher, nil)
	t.Cleanup(m.StopAndWait)
	arrived := make(chan error, 1)
	_, err := m.EndAgentWork(t.Context(), "agent-1", nil, func(*sql.Tx) error {
		go func() {
			_, err := m.Enqueue(context.Background(), NewItem{ID: "late", AgentID: "agent-1", Kind: kindUserMessage, Text: "late"})
			arrived <- err
		}()
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, <-arrived)
	waitForDrainToSettle(t, m, "agent-1")
	snapshot, err := m.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"late"}, itemIDs(snapshot))
	assert.Equal(t, pauseRunEnded, snapshot.PauseReason)
	assert.Empty(t, dispatcher.dispatches())
}

func TestEndAgentWork_TheTimeOfALaterInputStartsNothing(t *testing.T) {
	t.Parallel()
	clock, dispatcher, observer, m, _ := newDeadlineFixture(t)
	enqueueScheduled(t, m, "later", time.Hour)
	ended := endWork(t, m, nil)
	advanceClock(t, clock, 2*time.Hour)
	waitForDrainToSettle(t, m, "agent-1")
	assert.Empty(t, dispatchedIDs(dispatcher))
	assert.Greater(t, lastObservedRevision(observer), ended.Revision, "the timer still publishes the new order")

	_, err := m.ContinueEndedRun(t.Context(), "agent-1", continueRun)
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"later"})
}

// The pause is a rule of the queue: no path except a continuation replaces it, ends it, or delivers through it.
func TestRunEnded_NoOtherPathEndsThePause(t *testing.T) {
	t.Parallel()
	type fixture struct {
		database   *sql.DB
		store      *Store
		m          *Manager
		dispatcher *recordingDispatcher
	}
	ctx := context.Background()
	const id = "agent-1"
	seedFailed := func(t *testing.T, f fixture) { seedFailedRestartInput(t, f.store) }
	finish := func(end func(context.Context) error, err error) func(*testing.T) {
		return func(t *testing.T) {
			require.NoError(t, err)
			require.NoError(t, end(ctx))
		}
	}
	recovery := func(begin func(*Manager, context.Context, string) (*InputRecoveryRestart, error), ended bool, reason leapmuxv1.AgentInputQueuePauseReason) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			guard, err := begin(f.m, ctx, id)
			finish(func(ctx context.Context) error { return guard.FinishInputRecovery(ctx, ended, reason) }, err)(t)
		}
	}
	planned := func(oldTurnEnded, succeeded bool) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			guard, err := f.m.BeginPlannedRestart(ctx, id)
			finish(func(ctx context.Context) error { return guard.Finish(ctx, oldTurnEnded, succeeded) }, err)(t)
		}
	}
	// reserve puts an input on its way before the run ends.
	reserve := func(t *testing.T, f fixture) {
		_, err := f.store.Enqueue(ctx, NewItem{ID: "failed", AgentID: id, Kind: kindUserMessage, Text: "on its way"})
		require.NoError(t, err)
		prepared, _, err := f.store.PrepareDispatch(ctx, id, false)
		require.NoError(t, err)
		require.NotNil(t, prepared)
	}
	steer := func(t *testing.T, f fixture) {
		_, _, err := f.store.TurnStarted(ctx, id, true)
		require.NoError(t, err)
		_, err = f.store.Enqueue(ctx, NewItem{ID: "failed", AgentID: id, Kind: kindUserMessage, Text: "a steer"})
		require.NoError(t, err)
		prepared, _, err := f.store.PrepareSteer(ctx, id, "failed", true)
		require.NoError(t, err)
		_, err = f.store.HoldForEcho(ctx, *prepared)
		require.NoError(t, err)
	}
	ok := func(_ Snapshot, err error) func(*testing.T) {
		return func(t *testing.T) { require.NoError(t, err) }
	}
	for name, tc := range map[string]struct {
		before func(*testing.T, fixture)
		act    func(*testing.T, fixture)
		want   leapmuxv1.AgentInputState
	}{
		"a resume by hand":  {seedFailed, func(t *testing.T, f fixture) { ok(f.m.SetPaused(ctx, id, false))(t) }, stateFailed},
		"a pause by hand":   {seedFailed, func(t *testing.T, f fixture) { ok(f.m.SetPaused(ctx, id, true))(t) }, stateFailed},
		"an advance":        {seedFailed, func(t *testing.T, f fixture) { ok(f.m.Advance(ctx, id, nil))(t) }, stateFailed},
		"a retry":           {seedFailed, func(t *testing.T, f fixture) { ok(f.m.Retry(ctx, id, "failed", false))(t) }, stateQueued},
		"an archive":        {seedFailed, func(t *testing.T, f fixture) { ok(f.m.PauseForArchive(ctx, id))(t) }, stateFailed},
		"after an archive":  {seedFailed, func(t *testing.T, f fixture) { ok(f.m.ResumeAfterArchive(ctx, id))(t) }, stateFailed},
		"a failed delivery": {reserve, func(t *testing.T, f fixture) { ok(f.store.FailDispatch(ctx, id, "failed", assert.AnError, false))(t) }, stateFailed},
		"an uncertain delivery": {reserve, func(t *testing.T, f fixture) {
			ok(f.store.FailDispatch(ctx, id, "failed", assert.AnError, true))(t)
		}, stateUncertain},
		"an agent that is not ready": {reserve, func(t *testing.T, f fixture) {
			ok(f.store.RequeueAndPause(ctx, id, "failed", assert.AnError, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED))(t)
		}, stateQueued},
		"a delivery for later": {reserve, func(t *testing.T, f fixture) { ok(f.store.RequeuePending(ctx, id, "failed"))(t) }, stateQueued},
		"a busy agent":         {reserve, func(t *testing.T, f fixture) { ok(f.store.RequeueBusy(ctx, id, "failed", true))(t) }, stateQueued},
		"a steer without its echo": {steer, func(t *testing.T, f fixture) {
			ok(f.m.ResolveUnechoedSteers(ctx, id, -1))(t)
		}, stateUncertain},
		"a dropped steer":                     {steer, func(t *testing.T, f fixture) { ok(f.m.RequeueDroppedSteers(ctx, id, 1))(t) }, stateQueued},
		"the end of the turn":                 {steer, func(t *testing.T, f fixture) { ok(f.m.TurnEnded(ctx, id))(t) }, stateAwaitingEcho},
		"the end of the process":              {seedFailed, func(t *testing.T, f fixture) { ok(f.m.TurnAbandoned(ctx, id))(t) }, stateFailed},
		"a planned restart":                   {seedFailed, planned(true, true), stateFailed},
		"a planned restart in a turn":         {seedFailed, planned(false, true), stateFailed},
		"a planned restart that fails":        {seedFailed, planned(true, false), stateFailed},
		"a login recovery":                    {seedFailed, recovery((*Manager).BeginInputRecovery, true, 0), stateFailed},
		"a login recovery that fails":         {seedFailed, recovery((*Manager).BeginInputRecovery, true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY), stateFailed},
		"a login recovery before the stop":    {seedFailed, recovery((*Manager).BeginInputRecovery, false, 0), stateFailed},
		"a manual restart":                    {seedFailed, recovery((*Manager).BeginManualRestart, true, 0), stateFailed},
		"a restart of a late child":           {seedFailed, recovery((*Manager).BeginLateChildRestart, true, 0), stateFailed},
		"a Worker start":                      {seedFailed, func(t *testing.T, f fixture) { require.NoError(t, f.m.RecoverState(ctx, nil)) }, stateFailed},
		"a Worker start during a delivery":    {reserve, func(t *testing.T, f fixture) { require.NoError(t, f.m.RecoverState(ctx, nil)) }, stateUncertain},
		"the release of the recovered queues": {seedFailed, func(t *testing.T, f fixture) { require.NoError(t, f.m.DrainRecovered(ctx, admitAll)) }, stateFailed},
		"a continuation that did not happen": {seedFailed, func(t *testing.T, f fixture) {
			ok(f.m.ContinueEndedRun(ctx, id, func(*sql.Tx) (bool, error) { return false, nil }))(t)
		}, stateFailed},
		"a new message that continues nothing": {seedFailed, func(t *testing.T, f fixture) {
			_, receipt, err := f.m.EnqueueForRun(ctx, NewItem{ID: "next", AgentID: id, Kind: kindUserMessage, Text: "next"},
				func(_ *sql.Tx, added bool) (bool, error) { return !added, nil })
			require.NoError(t, err)
			assert.True(t, receipt.Added)
		}, stateFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{}
			f := fixture{database, store, NewManager(store, dispatcher, nil), dispatcher}
			t.Cleanup(f.m.StopAndWait)
			tc.before(t, f)
			endWork(t, f.m, nil)
			tc.act(t, f)
			waitForDrainToSettle(t, f.m, id)
			requireRunEnded(t, database, name)
			assert.Empty(t, dispatcher.dispatches(), "nothing reaches the agent")
			assert.Empty(t, dispatcher.interrupts())
			snapshot, err := f.m.Snapshot(ctx, id)
			require.NoError(t, err)
			require.NotEmpty(t, snapshot.Items)
			assert.Equal(t, tc.want, snapshot.Items[0].State)
			assert.False(t, snapshot.Items[0].CanSteer || snapshot.Items[0].CanPreempt || snapshot.Items[0].DispatchesNow)
		})
	}
	for _, reason := range leapmuxv1.AgentInputQueuePauseReason_value {
		reason := leapmuxv1.AgentInputQueuePauseReason(reason)
		if reason == 0 {
			continue
		}
		t.Run("pause "+reason.String(), func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			m := NewManager(store, &recordingDispatcher{}, nil)
			t.Cleanup(m.StopAndWait)
			endWork(t, m, nil)
			_, err := m.Pause(ctx, id, reason)
			require.NoError(t, err)
			requireRunEnded(t, database, reason.String())
		})
	}
}

// A delivery that is on its way keeps its row until it settled, and the second call then removes it.
func TestEndAgentWork_ADeliveryOnItsWay(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]error{
		"the agent accepts it": nil,
		"it is uncertain":      &DeliveryError{Err: assert.AnError, Outcome: DispatchUncertain},
		"it fails":             assert.AnError,
		"it comes back":        &DeliveryError{Err: assert.AnError, Outcome: DispatchNotReady},
		"it waits for later":   &DeliveryError{Err: assert.AnError, Outcome: DispatchPending},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			release := make(chan struct{})
			dispatcher := &recordingDispatcher{dispatchStarted: make(chan struct{}), dispatchRelease: release, fail: fail}
			m := NewManager(store, dispatcher, nil)
			t.Cleanup(m.StopAndWait)
			enqueueKind(t, m, "event", kindAutomation)
			<-dispatcher.dispatchStarted

			first := endWork(t, m, ofKinds(kindAutomation))
			require.Equal(t, []string{"event"}, itemIDs(first), "the delivery still needs the row")
			assert.Equal(t, stateDispatching, first.Items[0].State)
			close(release)
			require.NoError(t, m.WaitForRetiredDispatch(t.Context(), "agent-1"))
			requireRunEnded(t, database, "after the answer of the agent")

			second := endWork(t, m, ofKinds(kindAutomation))
			assert.Empty(t, second.Items)
			requireRunEnded(t, database, "after the second call")
			assert.Equal(t, []string{"event"}, dispatcher.dispatches())
		})
	}
}

func TestContinueEndedRun_ReleasesTheMessagesInTheirOrder(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{}
	observer := &recordingObserver{}
	m := NewManager(store, dispatcher, observer)
	t.Cleanup(m.StopAndWait)
	endWork(t, m, nil)
	enqueueKind(t, m, "first", kindUserMessage)
	enqueueKind(t, m, "second", kindUserMessage)

	refused := errors.New("the cleanup deletes the run")
	_, err := m.ContinueEndedRun(t.Context(), "agent-1", func(*sql.Tx) (bool, error) { return true, refused })
	require.ErrorIs(t, err, refused)
	requireRunEnded(t, database, "after a refusal")

	before := lastObservedRevision(observer)
	continued, err := m.ContinueEndedRun(t.Context(), "agent-1", func(tx *sql.Tx) (bool, error) {
		_, err := tx.ExecContext(t.Context(), `UPDATE agents SET title = 'continued' WHERE id = 'agent-1'`)
		return true, err
	})
	require.NoError(t, err)
	assert.False(t, continued.Paused)
	assert.Greater(t, continued.Revision, before)
	assert.GreaterOrEqual(t, lastObservedRevision(observer), continued.Revision, "the browser sees the new revision")
	var title string
	require.NoError(t, database.QueryRowContext(t.Context(), `SELECT title FROM agents WHERE id = 'agent-1'`).Scan(&title))
	assert.Equal(t, "continued", title)
	eventuallyDispatches(t, dispatcher, []string{"first"})
	_, err = m.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"first", "second"})
}

func TestContinueEndedRun_LeavesEveryOtherPause(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, nil)
	t.Cleanup(m.StopAndWait)
	paused, err := m.SetPaused(t.Context(), "agent-1", true)
	require.NoError(t, err)
	after, err := m.ContinueEndedRun(t.Context(), "agent-1", continueRun)
	require.NoError(t, err)
	assert.Equal(t, paused.Revision, after.Revision)
	reason, owner := storedPause(t, database)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, reason)
	assert.Equal(t, pauseOwnerManual, owner)
}

// The retry of a failed input behind the pause only gives the input back to the queue. The agent gets it once,
// after the run continues.
func TestContinueEndedRun_AfterARetry(t *testing.T) {
	t.Parallel()
	store, dispatcher, m := newRecordingManager(t)
	seedFailedRestartInput(t, store)
	endWork(t, m, nil)
	_, err := m.Retry(t.Context(), "agent-1", "failed", false)
	require.NoError(t, err)
	_, err = m.ContinueEndedRun(t.Context(), "agent-1", continueRun)
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"failed"})
}

func TestEnqueueForRun(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	dispatcher := &recordingDispatcher{}
	m := NewManager(store, dispatcher, nil)
	t.Cleanup(m.StopAndWait)
	endWork(t, m, nil)
	message := NewItem{ID: "in", AgentID: "agent-1", Kind: kindUserMessage, Text: "go on"}

	refused := errors.New("only the user can continue it")
	_, receipt, err := m.EnqueueForRun(t.Context(), message, func(_ *sql.Tx, added bool) (bool, error) {
		assert.True(t, added)
		return true, refused
	})
	require.ErrorIs(t, err, refused)
	assert.Equal(t, EnqueueReceipt{}, receipt)
	empty, err := m.Snapshot(t.Context(), "agent-1")
	require.NoError(t, err)
	assert.Empty(t, empty.Items, "a refused input is not in the queue")
	requireRunEnded(t, database, "after a refused input")

	continued, receipt, err := m.EnqueueForRun(t.Context(), message, func(tx *sql.Tx, added bool) (bool, error) {
		var held bool
		require.NoError(t, tx.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM agent_input_queue_items WHERE id = 'in')`).Scan(&held))
		assert.True(t, held, "the input is in the transaction already")
		return added, nil
	})
	require.NoError(t, err)
	assert.True(t, receipt.Added)
	assert.Equal(t, []string{"in"}, itemIDs(continued))
	assert.False(t, continued.Paused)
	eventuallyDispatches(t, dispatcher, []string{"in"})

	endWork(t, m, nil)
	repeated, receipt, err := m.EnqueueForRun(t.Context(), message, func(_ *sql.Tx, added bool) (bool, error) { return added, nil })
	require.NoError(t, err)
	assert.False(t, receipt.Added, "a repeated request is no new input")
	assert.Equal(t, pauseRunEnded, repeated.PauseReason)
	waitForDrainToSettle(t, m, "agent-1")
	assert.Equal(t, []string{"in"}, dispatcher.dispatches())
}

// The pause is stored, so it holds after a start of the Worker also.
func TestRunEnded_AfterAWorkerStart(t *testing.T) {
	t.Parallel()
	database, store := newStoreFixture(t)
	before := NewManager(store, &recordingDispatcher{}, nil)
	endWork(t, before, nil)
	enqueueKind(t, before, "waits", kindUserMessage)
	before.StopAndWait()

	dispatcher := &recordingDispatcher{}
	after := NewManager(NewStore(database, nil), dispatcher, nil)
	t.Cleanup(after.StopAndWait)
	require.NoError(t, after.RecoverState(t.Context(), nil))
	requireRunEnded(t, database, "after the start")
	require.NoError(t, after.DrainRecovered(t.Context(), admitAll))
	waitForDrainToSettle(t, after, "agent-1")
	assert.Empty(t, dispatcher.dispatches())
	_, err := after.ContinueEndedRun(t.Context(), "agent-1", continueRun)
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"waits"})
}

func TestForgetEndedRun(t *testing.T) {
	t.Parallel()
	forget := func(t *testing.T, database *sql.DB, commit bool) bool {
		t.Helper()
		tx, err := database.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		forgot, err := ForgetEndedRun(t.Context(), tx, "agent-1", time.Now())
		require.NoError(t, err)
		if commit {
			require.NoError(t, tx.Commit())
		} else {
			require.NoError(t, tx.Rollback())
		}
		return forgot
	}
	for name, tc := range map[string]struct {
		waits  bool
		reason leapmuxv1.AgentInputQueuePauseReason
		owner  pauseOwner
		first  string
	}{
		"an empty queue": {false, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, 0, "next"},
		"an input waits": {true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, pauseOwnerAgentStopped, "message"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{}
			m := NewManager(store, dispatcher, nil)
			t.Cleanup(m.StopAndWait)
			before := endWork(t, m, nil)
			if tc.waits {
				enqueueKind(t, m, "message", kindUserMessage)
			}

			assert.True(t, forget(t, database, false))
			requireRunEnded(t, database, "a deletion that does not commit changes nothing")
			assert.True(t, forget(t, database, true))
			reason, owner := storedPause(t, database)
			assert.Equal(t, tc.reason, reason)
			assert.Equal(t, tc.owner, owner)
			after, err := m.RefreshSnapshot(t.Context(), "agent-1")
			require.NoError(t, err)
			assert.Greater(t, after.Revision, before.Revision, "the browser sees a new revision")
			assert.Empty(t, dispatcher.dispatches(), "nothing starts by itself")
			assert.False(t, forget(t, database, true), "the queue is an ordinary one now")

			// The tab is an ordinary one from now on.
			enqueueKind(t, m, "next", kindUserMessage)
			if tc.waits {
				assert.Empty(t, dispatcher.dispatches(), "as for each stopped agent")
				_, err = m.SetPaused(t.Context(), "agent-1", false)
				require.NoError(t, err)
			}
			require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, 10*time.Millisecond)
			assert.Equal(t, tc.first, dispatcher.dispatches()[0], "in the order of the queue")
		})
	}

	// Another pause belongs to somebody else.
	database, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, nil)
	t.Cleanup(m.StopAndWait)
	_, err := m.Pause(t.Context(), "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL)
	require.NoError(t, err)
	reason, owner := storedPause(t, database)
	assert.False(t, forget(t, database, true))
	stillReason, stillOwner := storedPause(t, database)
	assert.Equal(t, reason, stillReason)
	assert.Equal(t, owner, stillOwner)
}
