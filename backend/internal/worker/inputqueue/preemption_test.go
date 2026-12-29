package inputqueue

import (
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const compactContext = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT

// newPreemptionFixture starts a manager whose agent accepts a preemption, with a
// running turn and the queued messages ids. The agent can steer, as every agent
// provider can: a preemption must not depend on that.
func newPreemptionFixture(t *testing.T, ids ...string) (*Store, *recordingDispatcher, *Manager) {
	t.Helper()
	store, dispatcher, manager := newRecordingManager(t)
	dispatcher.steering, dispatcher.preemption = true, true
	startTurn(t, store, true)
	enqueueMessages(t, store, ids...)
	return store, dispatcher, manager
}

// settleDrain waits until no drain of the agent runs, so a test can assert what
// the drain did not do.
func settleDrain(t *testing.T, manager *Manager) {
	t.Helper()
	c := manager.coordinator("agent-1")
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.draining && c.preempting == 0
	}, eventuallyWait, time.Millisecond)
}

// endCompaction ends the compaction that the provider reports, and tells the
// queue, as the output handler does.
func endCompaction(dispatcher *recordingDispatcher, manager *Manager) {
	dispatcher.setCompacting(false)
	manager.NotifyDependencyReady("agent-1")
}

func waitingPreemption(snapshot Snapshot) string {
	for _, item := range snapshot.Items {
		if item.PreemptsAfterCompaction {
			return item.ID
		}
	}
	return ""
}

func TestPreemptInterruptsTheTurnOfAnAgentThatCanSteer(t *testing.T) {
	t.Parallel()
	_, dispatcher, manager := newPreemptionFixture(t, "a", "b")

	result, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.True(t, result.InterruptRequested)
	assert.Empty(t, waitingPreemption(result.Snapshot))
	assert.Equal(t, []string{"agent-1"}, dispatcher.interrupts())

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"b"})
	assert.Empty(t, dispatcher.steered, "a preemption never steers")
}

func TestPreemptWaitsForACompactionAndThenInterruptsTheTurnThatGoesOn(t *testing.T) {
	t.Parallel()
	store, dispatcher, manager := newPreemptionFixture(t, "a", "b", "c")
	dispatcher.setCompacting(true)

	result, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.False(t, result.InterruptRequested, "the preemption never interrupts the compaction")
	assert.Equal(t, []string{"b", "a", "c"}, itemIDs(result.Snapshot))
	assert.Equal(t, "b", waitingPreemption(result.Snapshot))
	assert.False(t, result.Items[0].CanPreempt, "the preemption of the row is already on its way")
	assert.True(t, result.Items[1].CanPreempt, "another row can still take the place")

	// A report that changes nothing about the compaction does not end the wait.
	_, err = manager.TurnStarted(t.Context(), "agent-1", false)
	require.NoError(t, err)
	settleDrain(t, manager)
	assert.Empty(t, dispatcher.interrupts())
	assert.Equal(t, "b", waitingPreemption(storedSnapshot(t, store)))

	endCompaction(dispatcher, manager)
	require.Eventually(t, func() bool { return len(dispatcher.interrupts()) == 1 }, eventuallyWait, time.Millisecond)
	settleDrain(t, manager)
	assert.Empty(t, waitingPreemption(storedSnapshot(t, store)))

	// A second report of the end interrupts nothing more.
	manager.NotifyDependencyReady("agent-1")
	settleDrain(t, manager)
	assert.Len(t, dispatcher.interrupts(), 1)
	assert.Empty(t, dispatcher.dispatches(), "the turn still ends")

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"b"})
}

// A provider can fail to report the end of a compaction. The end of the turn
// then delivers the input, and nothing interrupts.
func TestPreemptIsDeliveredWhenTheTurnEndsAndTheCompactionNeverReportsItsEnd(t *testing.T) {
	t.Parallel()
	_, dispatcher, manager := newPreemptionFixture(t, "a", "b")
	dispatcher.setCompacting(true)
	_, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"b"})
	assert.Empty(t, dispatcher.interrupts())
}

// The turn that the queue opened with a compaction does nothing else, so a
// preemption waits for its end even when the provider reports no compaction, or
// reports its end before the end of the turn.
func TestPreemptNeverInterruptsTheTurnOfAQueuedCompaction(t *testing.T) {
	t.Parallel()
	store, dispatcher, manager := newRecordingManager(t)
	dispatcher.steering, dispatcher.preemption = true, true
	_, err := manager.Enqueue(t.Context(), NewItem{ID: "compact", AgentID: "agent-1", Kind: compactContext, Text: "/compact"})
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"compact"})
	settleDrain(t, manager)
	_, err = manager.TurnStarted(t.Context(), "agent-1", true)
	require.NoError(t, err)
	enqueueMessages(t, store, "a", "b")

	result, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.Equal(t, "b", waitingPreemption(result.Snapshot))
	endCompaction(dispatcher, manager)
	settleDrain(t, manager)
	assert.Empty(t, dispatcher.interrupts())
	assert.Equal(t, "b", waitingPreemption(storedSnapshot(t, store)))

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"compact", "b"})
	settleDrain(t, manager)

	// The next turn is an ordinary one again.
	result, err = manager.Preempt(t.Context(), "agent-1", "a")
	require.NoError(t, err)
	assert.True(t, result.InterruptRequested)
}

// Some providers return from the dispatch of a compaction only when it ends.
func TestPreemptWaitsBehindACompactionThatTheAgentStillTakes(t *testing.T) {
	t.Parallel()
	store, dispatcher, manager := newRecordingManager(t)
	release := make(chan struct{})
	dispatcher.preemption, dispatcher.dispatchRelease = true, release
	_, err := manager.Enqueue(t.Context(), NewItem{ID: "compact", AgentID: "agent-1", Kind: compactContext, Text: "/compact"})
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"compact"})
	enqueueMessages(t, store, "a", "b")
	before := storedSnapshot(t, store)
	assert.True(t, snapshotItem(t, before, "b").CanPreempt)
	assert.False(t, snapshotItem(t, before, "b").CanSteer, "nothing steers past a dispatch in flight")

	result, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	assert.False(t, result.InterruptRequested)
	assert.Equal(t, []string{"compact", "b", "a"}, itemIDs(result.Snapshot))
	assert.Equal(t, "b", waitingPreemption(result.Snapshot))

	// The provider ends its turn before the dispatch returns.
	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	close(release)
	eventuallyDispatches(t, dispatcher, []string{"compact", "b"})
	assert.Empty(t, dispatcher.interrupts())
}

func TestASecondPreemptTakesThePlaceOfTheOneThatWaits(t *testing.T) {
	t.Parallel()
	_, dispatcher, manager := newPreemptionFixture(t, "a", "b", "c")
	dispatcher.setCompacting(true)
	for _, id := range []string{"b", "b", "c"} {
		result, err := manager.Preempt(t.Context(), "agent-1", id)
		require.NoError(t, err)
		assert.Equal(t, id, waitingPreemption(result.Snapshot))
	}
	endCompaction(dispatcher, manager)
	require.Eventually(t, func() bool { return len(dispatcher.interrupts()) == 1 }, eventuallyWait, time.Millisecond)
	_, err := manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"c"})
	settleDrain(t, manager)
	assert.Equal(t, []string{"b", "a"}, itemIDs(storedSnapshot(t, manager.store)), "the earlier one waits as an ordinary input")
	assert.Len(t, dispatcher.interrupts(), 1)
}

// Each of these ends the wait. The turn then goes on after the compaction.
func TestAWaitingPreemptionEndsWithItsInputOrWithAPause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cancel func(t *testing.T, manager *Manager)
		// resume lifts the pause that cancel left.
		resume bool
		// turnEnded reports that cancel ended the turn.
		turnEnded bool
	}{
		{name: "a removal", cancel: func(t *testing.T, manager *Manager) {
			_, err := manager.Delete(t.Context(), "agent-1", "b")
			require.NoError(t, err)
		}},
		{name: "an edit", cancel: func(t *testing.T, manager *Manager) {
			_, _, _, err := manager.BeginEdit(t.Context(), "agent-1", "b", "client", false)
			require.NoError(t, err)
			_, err = manager.CancelEdit(t.Context(), "agent-1", "b", "client")
			require.NoError(t, err)
		}},
		{name: "another input in front of it", cancel: func(t *testing.T, manager *Manager) {
			_, err := manager.Move(t.Context(), "agent-1", "a", "b")
			require.NoError(t, err)
		}},
		{name: "an interrupt by the user", resume: true, cancel: func(t *testing.T, manager *Manager) {
			_, err := manager.Pause(t.Context(), "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED)
			require.NoError(t, err)
		}},
		{name: "an exit of the agent", resume: true, turnEnded: true, cancel: func(t *testing.T, manager *Manager) {
			_, err := manager.Pause(t.Context(), "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
			require.NoError(t, err)
		}},
		{name: "the end of the Automation run", cancel: func(t *testing.T, manager *Manager) {
			_, err := manager.EndAgentWork(t.Context(), "agent-1", nil, nil)
			require.NoError(t, err)
		}},
		{name: "a planned restart", cancel: func(t *testing.T, manager *Manager) {
			restart, err := manager.BeginPlannedRestart(t.Context(), "agent-1")
			require.NoError(t, err)
			require.NoError(t, restart.Finish(t.Context(), false, true))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, dispatcher, manager := newPreemptionFixture(t, "a", "b")
			dispatcher.setCompacting(true)
			_, err := manager.Preempt(t.Context(), "agent-1", "b")
			require.NoError(t, err)

			tc.cancel(t, manager)
			assert.Empty(t, waitingPreemption(storedSnapshot(t, store)))
			endCompaction(dispatcher, manager)
			if tc.resume {
				settleDrain(t, manager)
				assert.Empty(t, dispatcher.dispatches(), "a preemption never goes through a pause")
				_, err = manager.SetPaused(t.Context(), "agent-1", false)
				require.NoError(t, err)
			}
			if tc.turnEnded {
				eventuallyDispatches(t, dispatcher, []string{"b"})
			}
			settleDrain(t, manager)
			assert.Empty(t, dispatcher.interrupts())
		})
	}
}

// A manual restart that the Worker refuses leaves the old process and its turn,
// so the preemption goes on. A restart that replaced the process leaves neither.
func TestAWaitingPreemptionDuringAManualRestart(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		name := "refused"
		if replaced {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, dispatcher, manager := newPreemptionFixture(t, "a", "b")
			dispatcher.setCompacting(true)
			_, err := manager.Preempt(t.Context(), "agent-1", "b")
			require.NoError(t, err)
			restart, err := manager.BeginManualRestart(t.Context(), "agent-1")
			require.NoError(t, err)

			// The end arrives while the guard refuses every drain.
			endCompaction(dispatcher, manager)
			settleDrain(t, manager)
			assert.Empty(t, dispatcher.interrupts())
			if replaced {
				_, err = manager.Pause(t.Context(), "agent-1", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
				require.NoError(t, err)
			}
			require.NoError(t, restart.FinishInputRecovery(t.Context(), replaced, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED))
			if !replaced {
				require.Eventually(t, func() bool { return len(dispatcher.interrupts()) == 1 }, eventuallyWait, time.Millisecond)
				return
			}
			settleDrain(t, manager)
			assert.Empty(t, dispatcher.interrupts())
		})
	}
}

func TestAFailedInterruptAfterACompactionStatesItsReasonOnTheRow(t *testing.T) {
	t.Parallel()
	store, dispatcher, manager := newPreemptionFixture(t, "a", "b")
	dispatcher.interruptFail = assert.AnError
	dispatcher.setCompacting(true)
	_, err := manager.Preempt(t.Context(), "agent-1", "b")
	require.NoError(t, err)
	endCompaction(dispatcher, manager)
	require.Eventually(t, func() bool { return snapshotItem(t, storedSnapshot(t, store), "b").Error != "" }, eventuallyWait, time.Millisecond)

	failed := snapshotItem(t, storedSnapshot(t, store), "b")
	assert.Contains(t, failed.Error, assert.AnError.Error())
	assert.Contains(t, failed.Error, "waits for the end of the turn")
	assert.False(t, failed.PreemptsAfterCompaction)
	assert.True(t, failed.CanPreempt, "the user can ask again")

	// A new request replaces the reason, and the caller of a direct request gets
	// the failure itself.
	_, err = manager.Preempt(t.Context(), "agent-1", "b")
	require.ErrorIs(t, err, ErrPreemptionInterrupt)
	require.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, snapshotItem(t, storedSnapshot(t, store), "b").Error)

	_, err = manager.TurnEnded(t.Context(), "agent-1")
	require.NoError(t, err)
	eventuallyDispatches(t, dispatcher, []string{"b"})
}

// A turn can end by itself just before the interrupt. The message then starts the
// next turn, and the interrupt must not reach that one.
func TestTheDrainHoldsWhileAPreemptionInterrupts(t *testing.T) {
	t.Parallel()
	for _, interruptErr := range []error{nil, assert.AnError} {
		name := "accepted"
		if interruptErr != nil {
			name = "refused because the turn ended"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			startTurn(t, store, true)
			enqueueMessages(t, store, "a", "b")
			ctx := testutil.WallClockContext(t)
			dispatcher := &heldInterruptDispatcher{
				preemption: true, entered: make(chan chan error), ctx: ctx,
			}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)

			type answer struct {
				result PreemptResult
				err    error
			}
			answered := make(chan answer, 1)
			go func() {
				result, err := manager.Preempt(ctx, "agent-1", "b")
				answered <- answer{result, err}
			}()
			var interrupt chan error
			select {
			case interrupt = <-dispatcher.entered:
			case <-ctx.Done():
				require.FailNow(t, "the preemption never interrupted")
			}
			_, err := manager.TurnEnded(ctx, "agent-1")
			require.NoError(t, err)
			c := manager.coordinator("agent-1")
			c.mu.Lock()
			assert.True(t, c.drainPending, "the end of the turn asks for a drain, and the interrupt holds it")
			assert.False(t, c.draining)
			c.mu.Unlock()
			assert.Empty(t, dispatcher.dispatches())

			interrupt <- interruptErr
			got := <-answered
			require.NoError(t, got.err, "a turn that already ended needs no interrupt")
			assert.Equal(t, interruptErr == nil, got.result.InterruptRequested)
			require.Eventually(t, func() bool { return len(dispatcher.dispatches()) == 1 }, eventuallyWait, time.Millisecond)
			assert.Equal(t, []string{"b"}, dispatcher.dispatches())
		})
	}
}

func TestAdvancePreemptsOnceForACompactionAndNeverForAnAgentThatCanSteer(t *testing.T) {
	t.Parallel()

	t.Run("an agent that cannot steer during its compaction", func(t *testing.T) {
		t.Parallel()
		_, dispatcher, manager := newPreemptionFixture(t, "a", "b")
		dispatcher.steering = false
		dispatcher.setCompacting(true)
		for range 2 {
			snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
			require.NoError(t, err)
			assert.Equal(t, "a", waitingPreemption(snapshot), "a repeated step keeps the row that waits")
			assert.Equal(t, []string{"a", "b"}, itemIDs(snapshot))
		}
		assert.Empty(t, dispatcher.interrupts())
	})

	t.Run("an agent that can steer", func(t *testing.T) {
		t.Parallel()
		store, dispatcher, manager := newRecordingManager(t)
		dispatcher.steering, dispatcher.preemption = true, true
		// The turn takes no steer at this moment, so no row offers one.
		startTurn(t, store, false)
		enqueueMessages(t, store, "a")
		snapshot, err := manager.Advance(t.Context(), "agent-1", nil)
		require.NoError(t, err)
		assert.True(t, snapshot.Items[0].CanPreempt)
		assert.Empty(t, dispatcher.interrupts())
		assert.Empty(t, waitingPreemption(snapshot))
	})
}

func TestStoreWaitingPreemptionStates(t *testing.T) {
	t.Parallel()
	take := func(t *testing.T, store *Store, compactionRuns bool) bool {
		t.Helper()
		_, taken, err := store.takeDuePreemption(t.Context(), "agent-1", compactionRuns)
		require.NoError(t, err)
		return taken
	}
	preempt := func(t *testing.T, store *Store, id string) {
		t.Helper()
		prepared, snapshot, err := store.PreparePreempt(t.Context(), "agent-1", id, true)
		require.NoError(t, err)
		require.Nil(t, prepared)
		require.Equal(t, id, waitingPreemption(snapshot))
	}

	t.Run("the interrupt is due once, after the compaction", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		startTurn(t, store, true)
		enqueueMessages(t, store, "a")
		preempt(t, store, "a")
		before := storedSnapshot(t, store).Revision
		assert.False(t, take(t, store, true))
		assert.Equal(t, before, storedSnapshot(t, store).Revision, "a check that changes nothing publishes nothing")
		assert.True(t, take(t, store, false))
		assert.False(t, take(t, store, false))
		assert.Equal(t, "a", storedSnapshot(t, store).BypassBackgroundWorkInputID, "background work still does not hold the input")
	})

	t.Run("a turn that the agent starts itself does not end the wait", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		startTurn(t, store, true)
		enqueueMessages(t, store, "a")
		preempt(t, store, "a")
		_, _, err := store.TurnEnded(t.Context(), "agent-1", false)
		require.NoError(t, err)
		assert.False(t, take(t, store, false), "no turn runs")
		startTurn(t, store, true)
		assert.True(t, take(t, store, false))
	})

	t.Run("only background work holds the input", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		insertBackgroundTaskRow(t, database, "agent-1", "task-1", 1,
			leapmuxv1.BackgroundTaskKind_BACKGROUND_TASK_KIND_SHELL, bgtask.RoleTaskOutcome, "", "", bgtask.StatusRunning)
		enqueueMessages(t, store, "a")
		prepared, _, err := store.PreparePreempt(t.Context(), "agent-1", "a", true)
		require.NoError(t, err)
		require.NotNil(t, prepared, "no turn runs, so the message goes out at once and interrupts nothing")
	})

	t.Run("a compaction that returns to the queue holds no turn", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		_, err := store.Enqueue(t.Context(), NewItem{ID: "compact", AgentID: "agent-1", Kind: compactContext, Text: "/compact"})
		require.NoError(t, err)
		prepared, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
		require.NoError(t, err)
		require.NotNil(t, prepared)
		assert.Equal(t, "compact", store.ephemeralForTest("agent-1").compactionInputID)
		// The provider reports a turn of its own while it refuses the compaction.
		startTurn(t, store, true)
		_, err = store.RequeueBusy(t.Context(), "agent-1", "compact", true)
		require.NoError(t, err)
		assert.Empty(t, store.ephemeralForTest("agent-1").compactionInputID)
	})

	t.Run("a Worker restart", func(t *testing.T) {
		t.Parallel()
		database, store := newStoreFixture(t)
		startTurn(t, store, true)
		enqueueMessages(t, store, "a", "b")
		preempt(t, store, "b")
		snapshots, err := NewStore(database, nil).Recover(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, snapshots, 1)
		assert.Empty(t, waitingPreemption(snapshots[0]))
		assert.Equal(t, []string{"b", "a"}, itemIDs(snapshots[0]))
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_WORKER_RESTARTED, snapshots[0].PauseReason)
	})
}
