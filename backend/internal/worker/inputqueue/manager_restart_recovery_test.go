package inputqueue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestartCompletionTypes(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	defer m.StopAndWait()
	guard, err := m.BeginInputRecovery(t.Context(), "agent-1")
	require.NoError(t, err)
	defer func() { _ = guard.FinishInputRecovery(t.Context(), false, 0) }()
	_, wrong := any(guard).(interface {
		Finish(context.Context, bool, bool) error
	})
	assert.False(t, wrong, "recovery must not expose ordinary completion")
}

type queueRestartTestMode struct {
	name  string
	begin func(context.Context, *Manager) (func(context.Context) error, error)
}

func queueRestartTestModes() []queueRestartTestMode {
	return []queueRestartTestMode{
		{"planned restart", func(ctx context.Context, m *Manager) (func(context.Context) error, error) {
			r, err := m.BeginPlannedRestart(ctx, "agent-1")
			if err != nil {
				return nil, err
			}
			return func(ctx context.Context) error { return r.Finish(ctx, true, true) }, nil
		}},
		recoveryTestMode("input recovery", (*Manager).BeginInputRecovery),
	}
}

func recoveryTestMode(name string, begin func(*Manager, context.Context, string) (*InputRecoveryRestart, error)) queueRestartTestMode {
	return queueRestartTestMode{name, func(ctx context.Context, m *Manager) (func(context.Context) error, error) {
		r, err := begin(m, ctx, "agent-1")
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return r.FinishInputRecovery(ctx, true, 0) }, nil
	}}
}

func readQueueRestarting(t *testing.T, store *Store) bool {
	t.Helper()
	return store.isRestartingForTest("agent-1")
}

func seedFailedRestartInput(t *testing.T, store *Store) {
	t.Helper()
	_, err := store.Enqueue(t.Context(), NewItem{ID: "failed", AgentID: "agent-1", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "retry this only when requested"})
	require.NoError(t, err)
	prepared, _, err := store.PrepareDispatch(t.Context(), "agent-1", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	_, err = store.FailDispatch(t.Context(), "agent-1", "failed", assert.AnError, false)
	require.NoError(t, err)
}

func rejectRestartFinalization(t *testing.T, store *Store) func() {
	t.Helper()
	store.ephemeralMu.Lock()
	store.beforeCommit = func() error {
		return errors.New("restart finalization failed")
	}
	store.ephemeralMu.Unlock()
	restore := func() {
		store.ephemeralMu.Lock()
		store.beforeCommit = nil
		store.ephemeralMu.Unlock()
	}
	t.Cleanup(restore)
	return restore
}

func TestManagerRejectsOverlappingRestartGuards(t *testing.T) {
	modes := append(queueRestartTestModes(),
		recoveryTestMode("manual restart", (*Manager).BeginManualRestart),
		recoveryTestMode("late child", (*Manager).BeginLateChildRestart))
	for _, firstMode := range modes {
		for _, secondMode := range modes {
			t.Run(firstMode.name+" then "+secondMode.name, func(t *testing.T) {
				t.Parallel()
				_, store := newStoreFixture(t)
				manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)
				first, err := firstMode.begin(t.Context(), manager)
				require.NoError(t, err)
				t.Cleanup(func() { _ = first(context.Background()) })
				before, err := manager.Snapshot(t.Context(), "agent-1")
				require.NoError(t, err)
				require.True(t, readQueueRestarting(t, store))
				second, err := secondMode.begin(t.Context(), manager)
				if second != nil {
					t.Cleanup(func() { _ = second(context.Background()) })
				}
				require.ErrorIs(t, err, ErrPlannedRestart)
				assert.Nil(t, second)
				during, err := manager.Snapshot(t.Context(), "agent-1")
				require.NoError(t, err)
				assert.Equal(t, before, during, "a refused restart cannot change the first guard's pause or revision")
				assert.True(t, readQueueRestarting(t, store))
				require.NoError(t, first(t.Context()))
				after, err := manager.Snapshot(t.Context(), "agent-1")
				require.NoError(t, err)
				assert.False(t, after.Paused)
				assert.False(t, readQueueRestarting(t, store))
				newer, err := secondMode.begin(t.Context(), manager)
				require.NoError(t, err)
				defer func() { _ = newer(t.Context()) }()
				require.NoError(t, first(t.Context()))
				assert.True(t, readQueueRestarting(t, store), "a repeated finish must not release a later guard")
			})
		}
	}
}

func TestManagerResumeRepairsACompletedRestartMarkerAfterFinishFailure(t *testing.T) {
	for _, mode := range queueRestartTestModes() {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			dispatcher := &recordingDispatcher{}
			manager := NewManager(store, dispatcher, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)
			seedFailedRestartInput(t, store)
			restart, err := mode.begin(t.Context(), manager)
			require.NoError(t, err)
			t.Cleanup(func() { _ = restart(context.Background()) })
			restore := rejectRestartFinalization(t, store)
			err = restart(t.Context())
			require.ErrorContains(t, err, "restart finalization failed")
			require.True(t, readQueueRestarting(t, store), "the failed transaction keeps the restart marker")
			coordinator := manager.coordinator("agent-1")
			coordinator.mu.Lock()
			activeRestart := coordinator.restart
			coordinator.mu.Unlock()
			assert.Nil(t, activeRestart, "the completed guard no longer owns a native restart")
			restore()
			_, err = store.SetPaused(t.Context(), "agent-1", false, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED)
			require.NoError(t, err)
			assert.True(t, readQueueRestarting(t, store), "the raw store cannot judge whether a restart still runs")
			resumed, err := manager.SetPaused(t.Context(), "agent-1", false)
			require.NoError(t, err)
			assert.False(t, readQueueRestarting(t, store), "explicit resume clears a marker that no active guard owns")
			require.Len(t, resumed.Items, 1)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, resumed.Items[0].State, "resume never replays failed input")
			_, err = manager.Retry(t.Context(), "agent-1", "failed", false)
			require.NoError(t, err, "the stale marker cannot refuse the user's later retry")
			dispatcher.mu.Lock()
			assert.Equal(t, []string{"failed"}, dispatcher.dispatched)
			dispatcher.mu.Unlock()
		})
	}
}

func TestManagerResumePreservesAnActiveRestartMarker(t *testing.T) {
	for _, mode := range queueRestartTestModes() {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
			t.Cleanup(manager.StopAndWait)
			seedFailedRestartInput(t, store)
			restart, err := mode.begin(t.Context(), manager)
			require.NoError(t, err)
			t.Cleanup(func() { _ = restart(context.Background()) })
			_, err = manager.SetPaused(t.Context(), "agent-1", false)
			require.NoError(t, err)
			assert.True(t, readQueueRestarting(t, store), "resume cannot remove an active guard's delivery barrier")
			_, err = manager.Retry(t.Context(), "agent-1", "failed", false)
			require.ErrorIs(t, err, ErrPlannedRestart)
			require.NoError(t, restart(t.Context()))
			assert.False(t, readQueueRestarting(t, store))
		})
	}
}

func TestManagerInputRecoveryAdoptsAnOrphanedRestartMarker(t *testing.T) {
	for _, firstMode := range queueRestartTestModes() {
		for _, completed := range []bool{false, true} {
			outcome := map[bool]string{false: "refused recovery", true: "completed recovery"}[completed]
			t.Run(firstMode.name+" then "+outcome, func(t *testing.T) {
				t.Parallel()
				database, store := newStoreFixture(t)
				manager := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
				t.Cleanup(manager.StopAndWait)
				first, err := firstMode.begin(t.Context(), manager)
				require.NoError(t, err)
				t.Cleanup(func() { _ = first(context.Background()) })
				restore := rejectRestartFinalization(t, store)
				require.ErrorContains(t, first(t.Context()), "restart finalization failed")
				orphan := readQueuePauseState(t, database)
				require.Equal(t, pauseOwnerPlannedRestart, orphan.owner)
				require.True(t, readQueueRestarting(t, store))
				restore()
				second, err := manager.BeginInputRecovery(t.Context(), "agent-1")
				require.NoError(t, err, "a later recovery approval must adopt a marker that has no active guard")
				t.Cleanup(func() {
					_ = second.FinishInputRecovery(context.Background(), false, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
				})
				failureReason := leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
				if completed {
					failureReason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED
				}
				require.NoError(t, second.FinishInputRecovery(t.Context(), completed, failureReason))
				after := readQueuePauseState(t, database)
				if completed {
					assert.Equal(t, pauseOwnerNone, after.owner)
					assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED, after.reason)
				} else {
					assert.Equal(t, pauseOwnerAgentStopped, after.owner, "a refused recovery cannot restore authority to a guard that already ended")
					assert.Equal(t, orphan.reason, after.reason)
				}
				assert.False(t, readQueueRestarting(t, store))
			})
		}
	}
}

func TestRestartSkipsUnusedChildCoordinator(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	m := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	defer m.StopAndWait()
	require.NoError(t, m.SettleUnsentChild(t.Context(), "agent-1"))
	_, err := m.RestartSnapshot(t.Context(), "agent-1", true)
	require.NoError(t, err)
	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Empty(t, m.coordinators)
}

func TestRestartStateTracksAdmissionFacts(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	const id = "agent-1"
	read := func() RestartState {
		state, err := store.restartState(ctx, id)
		require.NoError(t, err)
		return state
	}
	assert.Empty(t, read())
	_, err := store.Enqueue(ctx, NewItem{ID: "next", AgentID: id, Text: "queued", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	assert.Equal(t, RestartState{HasItems: true}, read())
	_, _, err = store.PrepareDispatch(ctx, id, false)
	require.NoError(t, err)
	assert.True(t, read().Dispatching)
	const reason = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
	_, err = store.RequeueAndPause(ctx, id, "next", assert.AnError, reason)
	require.NoError(t, err)
	assert.Equal(t, RestartState{HasItems: true, PauseReason: reason}, read())
	_, _, err = store.TurnStarted(ctx, id, true)
	require.NoError(t, err)
	assert.True(t, read().ActiveTurn)
}

type replacementDispatcher struct {
	recordingDispatcher
	current *recordingDispatcher
}

func (d *replacementDispatcher) CaptureInterrupt(id string) func() error {
	return d.current.CaptureInterrupt(id)
}

func TestPreemptKeepsRegistrationAcrossPublication(t *testing.T) {
	t.Parallel()
	const id = "agent-1"
	ctx := t.Context()
	_, store := newStoreFixture(t)
	old, next := &recordingDispatcher{}, &recordingDispatcher{}
	d := &replacementDispatcher{recordingDispatcher: recordingDispatcher{preemption: true}, current: old}
	observer := &reentryQueueObserver{changed: func(Snapshot) { d.current = next }}
	m := NewManager(store, d, observer)
	defer m.StopAndWait()
	_, _, err := store.TurnStarted(ctx, id, false)
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, NewItem{ID: "next", AgentID: id, Text: "queued", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	_, err = m.Preempt(ctx, id, "next")
	require.NoError(t, err)
	assert.Equal(t, []string{id}, old.interrupts())
	assert.Empty(t, next.interrupts())
}

type heldInterruptDispatcher struct {
	recordingDispatcher
	entered chan chan error
	ctx     context.Context
}

func (d *heldInterruptDispatcher) CaptureInterrupt(string) func() error {
	return func() error {
		result := make(chan error, 1)
		select {
		case d.entered <- result:
		case <-d.ctx.Done():
			return d.ctx.Err()
		}
		select {
		case err := <-result:
			return err
		case <-d.ctx.Done():
			return d.ctx.Err()
		}
	}
}

func TestManagerManualRestart(t *testing.T) {
	t.Parallel()
	const id = "agent-1"
	const stopped = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED
	enqueue := func(t *testing.T, store *Store) {
		t.Helper()
		_, err := store.Enqueue(t.Context(), NewItem{ID: "next", AgentID: id, Text: "held", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
		require.NoError(t, err)
	}
	t.Run("resume cannot remove the pause during replacement", func(t *testing.T) {
		t.Parallel()
		_, store := newStoreFixture(t)
		d := &recordingDispatcher{}
		m := NewManager(store, d, &recordingObserver{})
		defer m.StopAndWait()
		ctx := t.Context()
		enqueue(t, store)
		r, err := m.BeginManualRestart(ctx, id)
		require.NoError(t, err)
		defer func() { _ = r.FinishInputRecovery(ctx, true, stopped) }()
		_, err = m.SetPaused(ctx, id, false)
		assert.ErrorIs(t, err, ErrPlannedRestart)
		require.NoError(t, r.FinishInputRecovery(ctx, true, stopped))
		s, err := m.Snapshot(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, stopped, s.PauseReason)
		assert.Len(t, s.Items, 1)
		assert.Empty(t, d.dispatches())
	})
	t.Run("preemption blocks replacement until both interrupts finish", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		_, store := newStoreFixture(t)
		d := &heldInterruptDispatcher{recordingDispatcher: recordingDispatcher{preemption: true}, entered: make(chan chan error), ctx: ctx}
		m := NewManager(store, d, &recordingObserver{})
		defer m.StopAndWait()
		defer cancel()
		_, _, err := store.TurnStarted(ctx, id, false)
		require.NoError(t, err)
		enqueue(t, store)
		interrupt := func() (chan error, chan error) {
			done := make(chan error, 1)
			go func() { _, err := m.Preempt(ctx, id, "next"); done <- err }()
			select {
			case ch := <-d.entered:
				return ch, done
			case err := <-done:
				t.Fatalf("preemption stopped early: %v", err)
			}
			return nil, nil
		}
		refuse := func() {
			t.Helper()
			before, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			r, err := m.BeginManualRestart(ctx, id)
			if r != nil {
				require.NoError(t, r.FinishInputRecovery(ctx, false, 0))
			}
			require.ErrorIs(t, err, ErrConflict)
			after, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		}
		one, a := interrupt()
		two, b := interrupt()
		refuse()
		one <- nil
		require.NoError(t, <-a)
		refuse()
		two <- assert.AnError
		require.ErrorIs(t, <-b, assert.AnError)
		r, err := m.BeginManualRestart(ctx, id)
		require.NoError(t, err)
		require.NoError(t, r.FinishInputRecovery(ctx, true, stopped))
		assert.Empty(t, d.dispatches())
	})

	for _, kind := range []string{"manual before", "manual during", "manual login", "login", "stopped", "rollback", "finalization fault", "fork", "dispatch", "retired"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			_, store := newStoreFixture(t)
			d := &recordingDispatcher{}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			const login = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY
			const manual = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL
			want := stopped
			switch kind {
			case "manual before":
				_, err := m.SetPaused(ctx, id, true)
				require.NoError(t, err)
				want = manual
			case "login":
				previous, err := m.BeginInputRecovery(ctx, id)
				require.NoError(t, err)
				require.NoError(t, previous.FinishInputRecovery(ctx, true, login))
				want = login
			case "manual login":
				_, err := m.Pause(ctx, id, login)
				require.NoError(t, err)
				want = login
			case "stopped":
				_, err := m.Pause(ctx, id, stopped)
				require.NoError(t, err)
			case "fork":
				release, err := m.HoldForkSource(ctx, id)
				require.NoError(t, err)
				defer release()
			case "retired":
				require.NoError(t, m.RetireAgent(ctx, id))
			case "dispatch":
				enqueue(t, store)
				item, _, err := store.PrepareDispatch(ctx, id, false)
				require.NoError(t, err)
				require.NotNil(t, item)
			case "rollback":
				_, _, err := store.TurnStarted(ctx, id, false)
				require.NoError(t, err)
				enqueue(t, store)
				_, _, err = store.PreparePreempt(ctx, id, "next", false)
				require.NoError(t, err)
			}
			r, err := m.BeginManualRestart(ctx, id)
			if r != nil {
				defer func() { _ = r.FinishInputRecovery(ctx, false, 0) }()
			}
			if kind == "fork" || kind == "retired" || kind == "dispatch" {
				require.ErrorIs(t, err, ErrConflict)
				assert.False(t, readQueueRestarting(t, store))
				return
			}
			require.NoError(t, err)
			_, err = m.BeginManualRestart(ctx, id)
			require.ErrorIs(t, err, ErrPlannedRestart)
			s, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, want, s.PauseReason)
			switch kind {
			case "manual during":
				_, err = m.SetPaused(ctx, id, true)
				require.NoError(t, err)
				want = manual
			case "rollback":
				require.NoError(t, r.FinishInputRecovery(ctx, false, 0))
				s, err = m.Snapshot(ctx, id)
				require.NoError(t, err)
				assert.False(t, s.Paused)
				assert.Equal(t, "next", s.BypassBackgroundWorkInputID)
				return
			case "finalization fault":
				restore := rejectRestartFinalization(t, store)
				require.Error(t, r.FinishInputRecovery(ctx, true, stopped))
				restore()
				_, err = m.SetPaused(ctx, id, false)
				require.NoError(t, err)
				assert.False(t, readQueueRestarting(t, store))
				return
			}
			if kind == "login" {
				want = stopped
			}
			require.NoError(t, r.FinishInputRecovery(ctx, true, stopped))
			s, err = m.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, want, s.PauseReason)
			assert.Empty(t, d.dispatches())
		})
	}

	for _, kind := range []string{"held advance", "held dispatch"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			ctx := testutil.WallClockContext(t)
			started, release := make(chan struct{}), make(chan struct{})
			d := &recordingDispatcher{dispatchStarted: started, dispatchRelease: release}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			defer close(release)
			if kind == "held advance" {
				go func() { _, _ = m.Advance(ctx, id, func(string) bool { close(started); <-release; return false }) }()
			} else {
				_, err := m.Enqueue(ctx, NewItem{ID: "held", AgentID: id, Text: "hold", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
				require.NoError(t, err)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			r, err := m.BeginManualRestart(ctx, id)
			if r != nil {
				_ = r.FinishInputRecovery(ctx, false, 0)
			}
			require.ErrorIs(t, err, ErrConflict)
			assert.False(t, readQueueRestarting(t, store))
		})
	}
	t.Run("edit invalidates bypass without losing the scheduled item", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		_, store := newStoreFixture(t)
		d := &recordingDispatcher{}
		m := NewManager(store, d, &recordingObserver{})
		defer m.StopAndWait()
		_, _, err := store.TurnStarted(ctx, id, false)
		require.NoError(t, err)
		enqueue(t, store)
		later := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
		_, err = store.Enqueue(ctx, NewItem{AgentID: id, ID: "scheduled", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "later", ScheduledAt: &later})
		require.NoError(t, err)
		_, _, err = store.PreparePreempt(ctx, id, "next", false)
		require.NoError(t, err)
		r, err := m.BeginManualRestart(ctx, id)
		require.NoError(t, err)
		defer func() { _ = r.FinishInputRecovery(ctx, false, 0) }()
		_, _, _, err = m.BeginEdit(ctx, id, "next", "editor", false)
		require.NoError(t, err)
		require.NoError(t, r.FinishInputRecovery(ctx, false, 0))
		s, err := m.Snapshot(ctx, id)
		require.NoError(t, err)
		require.Len(t, s.Items, 2)
		assert.Empty(t, s.BypassBackgroundWorkInputID)
		assert.Equal(t, "editor", s.Items[0].EditOwner)
		require.NotNil(t, s.Items[1].ScheduledAt)
		assert.True(t, later.Equal(*s.Items[1].ScheduledAt))
		assert.True(t, s.ActiveTurn)
		assert.Empty(t, d.dispatches())
	})
}

type childAdmissionDispatcher struct {
	recordingDispatcher
	refusal error
}

func (d *childAdmissionDispatcher) CheckChildSteer(string) error { return d.refusal }

func TestManagerManualRestartChild(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	const id = "agent-1"
	d := &childAdmissionDispatcher{recordingDispatcher: recordingDispatcher{steering: true}}
	d.policy.RowAtEcho = true
	m := NewManager(store, d, &recordingObserver{})
	defer m.StopAndWait()
	_, _, err := store.TurnStarted(ctx, id, true)
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, NewItem{ID: "item", AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "queued"})
	require.NoError(t, err)
	for _, errWant := range []error{ErrPlannedRestart, assert.AnError} {
		d.refusal = errWant
		_, err = m.Steer(ctx, id, "item")
		assert.ErrorIs(t, err, errWant)
		assert.Empty(t, d.steered)
		s, err := m.ResolveUnechoedSteers(ctx, id, -1)
		require.NoError(t, err)
		require.Len(t, s.Items, 1)
		require.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, s.Items[0].State)
	}
	d.refusal = nil
	s, err := m.Steer(ctx, id, "item")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_AWAITING_ECHO, s.Items[0].State)
	assert.Equal(t, []string{"item"}, d.steered)
}

func TestManagerManualRestartDeferral(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, store := newStoreFixture(t)
	d := &recordingDispatcher{steering: true, preemption: true}
	m := NewManager(store, d, &recordingObserver{})
	defer m.StopAndWait()
	const id = "agent-1"
	r, err := m.BeginManualRestart(ctx, id)
	require.NoError(t, err)
	defer func() { _ = r.FinishInputRecovery(ctx, false, 0) }()
	_, err = m.Steer(ctx, id, "held")
	assert.ErrorIs(t, err, ErrPlannedRestart)
	_, err = m.Preempt(ctx, id, "held")
	assert.ErrorIs(t, err, ErrPlannedRestart)
	called := false
	_, err = m.Advance(ctx, id, func(string) bool { called = true; return false })
	require.NoError(t, err)
	assert.False(t, called)
}

func TestManagerManualRestartSettlement(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"deferred", "store failure", "retired", "new sequence", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			_, store := newStoreFixture(t)
			ctx := testutil.WallClockContext(t)
			const id = "agent-1"
			started, release := make(chan struct{}), make(chan struct{})
			d := &recordingDispatcher{steering: true, preemption: true, dispatchStarted: started, dispatchRelease: release, fail: &DeliveryError{Err: ErrChildRestartPending, Outcome: DispatchPending}}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			_, err := m.Enqueue(ctx, NewItem{ID: "held", AgentID: id, Text: "wait", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			r, err := m.BeginLateChildRestart(ctx, id)
			require.NoError(t, err)
			defer func() {
				_ = r.FinishInputRecovery(context.Background(), true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
			}()
			if kind == "cancel" {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				require.ErrorIs(t, r.WaitForRestartDispatch(canceled), context.Canceled)
			}
			_, err = m.Enqueue(ctx, NewItem{ID: "next", AgentID: id, Text: "later", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			_, err = m.Preempt(ctx, id, "next")
			assert.ErrorIs(t, err, ErrPlannedRestart)
			_, err = m.Steer(ctx, id, "next")
			assert.ErrorIs(t, err, ErrPlannedRestart)
			_, err = m.Retry(ctx, id, "next", false)
			assert.ErrorIs(t, err, ErrPlannedRestart)
			c := m.coordinator(id)
			advanceWhileHeld := func() {
				t.Helper()
				_, err := m.Advance(ctx, id, func(string) bool {
					t.Error("Advance entered dispatch during the restart hold")
					return false
				})
				require.NoError(t, err)
			}
			advanceWhileHeld()
			m.NotifyDependencyReady(id)
			if kind == "retired" {
				require.NoError(t, m.RetireAgent(ctx, id))
			}
			if kind == "store failure" || kind == "new sequence" || kind == "retired" {
				restore := rejectRestartFinalization(t, store)
				unblock()
				require.NoError(t, r.WaitForRestartDispatch(ctx))
				if kind != "retired" {
					require.Error(t, m.SettleUnsentChild(ctx, id))
				}
				restore()
			} else {
				unblock()
				require.NoError(t, r.WaitForRestartDispatch(ctx))
			}
			if kind == "deferred" {
				testutil.Receive(t, c.dispatches.DoneChan(), "zero dispatches before settlement")
				_, err := m.Enqueue(ctx, NewItem{ID: "late", AgentID: id, Text: "after the wait", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
				require.NoError(t, err)
				before, err := m.Snapshot(ctx, id)
				require.NoError(t, err)
				advanceWhileHeld()
				_, err = m.Steer(ctx, id, "late")
				assert.ErrorIs(t, err, ErrPlannedRestart)
				after, err := m.Snapshot(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, before, after)
				select {
				case <-c.dispatches.DoneChan():
				default:
					t.Fatal("a new dispatch entered before the restart guard finished")
				}
				assert.Equal(t, []string{"held"}, d.dispatches())
				d.mu.Lock()
				d.dispatchStarted, d.dispatchRelease, d.fail = nil, nil, nil
				d.mu.Unlock()
				require.NoError(t, r.FinishInputRecovery(ctx, true, 0))
				testutil.RequireEventually(t, func() bool { return len(d.dispatches()) > 1 }, "eligible dispatch after settlement")
				return
			}

			if kind == "new sequence" {
				_, err = store.RequeuePending(ctx, id, "held")
				require.NoError(t, err)
				require.NoError(t, r.FinishInputRecovery(ctx, true, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED))
				_, err = store.SetPaused(ctx, id, false, 0)
				require.NoError(t, err)
				next, _, err := store.PrepareDispatch(ctx, id, false)
				require.NoError(t, err)
				require.NotNil(t, next)
			}
			if kind == "retired" {
				coordinator := m.coordinator(id)
				coordinator.mu.Lock()
				assert.Nil(t, coordinator.unsentChild)
				coordinator.mu.Unlock()
			}
			require.NoError(t, m.SettleUnsentChild(ctx, id))
			snapshot, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			require.Len(t, snapshot.Items, 2)
			assert.Equal(t, []string{"held"}, d.dispatches())
			if kind == "retired" || kind == "new sequence" {
				assert.True(t, hasDispatchingItem(snapshot))
			} else {
				assert.False(t, hasDispatchingItem(snapshot))
			}
		})
	}
}

func TestManagerManualRestartDuringProviderGap(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := t.Context()
	const id = "agent-1"
	m := NewManager(store, &recordingDispatcher{}, &recordingObserver{})
	defer m.StopAndWait()

	guard, err := m.BeginManualRestart(ctx, id)
	require.NoError(t, err)
	defer func() { _ = guard.FinishInputRecovery(ctx, false, 0) }()

	_, err = m.Steer(ctx, id, "held")
	assert.ErrorIs(t, err, ErrPlannedRestart)
	_, err = m.Preempt(ctx, id, "held")
	assert.ErrorIs(t, err, ErrPlannedRestart)
}

func TestManagerAdvanceKeepsProcessPauseArrivingAfterAdmission(t *testing.T) {
	t.Parallel()
	_, store := newStoreFixture(t)
	ctx := testutil.WallClockContext(t)
	d := &recordingDispatcher{steering: true}
	m := NewManager(store, d, &recordingObserver{})
	defer m.StopAndWait()
	const id = "agent-1"
	_, _, err := store.TurnStarted(ctx, id, true)
	require.NoError(t, err)
	_, err = store.Enqueue(ctx, NewItem{AgentID: id, ID: "held", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "steer"})
	require.NoError(t, err)
	predicate, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	result := make(chan Snapshot, 1)
	errs := make(chan error, 1)
	go func() {
		snapshot, err := m.Advance(ctx, id, func(string) bool {
			close(predicate)
			<-release
			return false
		})
		result <- snapshot
		errs <- err
	}()
	testutil.Receive(t, predicate, "Advance recovery predicate")
	paused, err := m.Pause(ctx, id, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY)
	require.NoError(t, err)
	unblock()
	require.NoError(t, testutil.Receive(t, errs, "Advance result"))
	assert.Equal(t, paused, testutil.Receive(t, result, "Advance snapshot"))
	assert.Empty(t, d.steered)
	assert.Empty(t, d.dispatches())
}

func TestManagerRetryLoginAdmissionReadFaultAndPriorDispatch(t *testing.T) {
	t.Parallel()
	for _, failRead := range []bool{false, true} {
		name := "dispatch first"
		if failRead {
			name = "read fault"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			ctx := testutil.WallClockContext(t)
			started, release := make(chan struct{}), make(chan struct{})
			d := &recordingDispatcher{dispatchStarted: started, dispatchRelease: release}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			const id = "agent-1"
			_, err := store.Enqueue(ctx, NewItem{ID: "held", AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "retry"})
			require.NoError(t, err)
			prepared, _, err := store.PrepareDispatch(ctx, id, false)
			require.NoError(t, err)
			require.NotNil(t, prepared)
			before, err := store.FailDispatch(ctx, id, "held", assert.AnError, true)
			require.NoError(t, err)
			if failRead {
				called := false
				d.loginRecoveryRequired = func(string) bool { called = true; return false }
				_, err = database.ExecContext(ctx, "ALTER TABLE agent_input_queue_items RENAME TO unreadable_queue_items")
				require.NoError(t, err)
				_, err = m.Retry(ctx, id, "held", true)
				require.ErrorContains(t, err, "no such table")
				_, err = database.ExecContext(ctx, "ALTER TABLE unreadable_queue_items RENAME TO agent_input_queue_items")
				require.NoError(t, err)
				after, err := m.Snapshot(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, before, after)
				assert.False(t, called)
				assert.Empty(t, d.dispatches())
			}
			result := make(chan error, 1)
			go func() {
				_, err := m.Retry(ctx, id, "held", true)
				result <- err
			}()
			testutil.Receive(t, started, "Retry Native dispatch")
			guard, err := m.BeginManualRestart(ctx, id)
			require.ErrorIs(t, err, ErrConflict)
			require.Nil(t, guard)
			unblock()
			require.NoError(t, testutil.Receive(t, result, "Retry result"))
			assert.Equal(t, []string{"held"}, d.dispatches())
		})
	}
}

func TestManagerManualRestartSettlesOnlyProvenEchoAttempt(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"same attempt", "new attempt", "already requeued", "retired", "Worker recovery"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			database, store := newStoreFixture(t)
			ctx := testutil.WallClockContext(t)
			const id = "agent-1"
			const input = "held"
			d := &recordingDispatcher{steering: true}
			d.policy.RowAtEcho = true
			d.steerFail = &DeliveryError{Err: ErrChildRestartPending, Outcome: DispatchPending}
			var restore func()
			d.onSteer = func(DispatchItem) { restore = rejectRestartFinalization(t, store) }
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			_, _, err := store.TurnStarted(ctx, id, true)
			require.NoError(t, err)
			_, err = store.Enqueue(ctx, NewItem{ID: input, AgentID: id, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "steer once"})
			require.NoError(t, err)
			_, err = m.Steer(ctx, id, input)
			require.ErrorContains(t, err, "restart finalization failed")
			restore()
			c := m.coordinator(id)
			require.NotNil(t, c.unsentChild)
			assert.Zero(t, c.unsentChild.seq)
			assert.NotEmpty(t, c.unsentChild.attempt)
			if mode == "Worker recovery" {
				m.StopAndWait()
				recovered := NewManager(NewStore(database, nil), &recordingDispatcher{}, &recordingObserver{})
				defer recovered.StopAndWait()
				require.NoError(t, recovered.SettleUnsentChild(ctx, id))
				require.NoError(t, recovered.RecoverState(ctx, nil))
				after, err := recovered.Snapshot(ctx, id)
				require.NoError(t, err)
				require.Len(t, after.Items, 1)
				assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, after.Items[0].State)
				return
			}
			want := leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
			switch mode {
			case "new attempt":
				_, err := database.ExecContext(ctx, "UPDATE agent_input_queue_items SET steer_attempt_id = 'different-attempt' WHERE agent_id = ? AND id = ?", id, input)
				require.NoError(t, err)
				want = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING
			case "already requeued":
				_, err := store.RequeuePending(ctx, id, input)
				require.NoError(t, err)
			case "retired":
				require.NoError(t, m.RetireAgent(ctx, id))
				assert.Nil(t, c.unsentChild)
				want = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING
			}
			before, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			require.NoError(t, m.SettleUnsentChild(ctx, id))
			assert.Nil(t, c.unsentChild)
			after, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			require.Len(t, after.Items, 1)
			assert.Equal(t, input, after.Items[0].ID)
			assert.Equal(t, want, after.Items[0].State)
			assert.Equal(t, []string{input}, d.steered)
			assert.Empty(t, d.dispatches())
			if mode != "same attempt" {
				assert.Equal(t, before, after)
			}
		})
	}
}

type gatedQueueCapability struct {
	recordingDispatcher
	probe func() bool
}

func (d *gatedQueueCapability) SupportsSteering(string) bool   { return d.probe() }
func (d *gatedQueueCapability) SupportsPreemption(string) bool { return d.probe() }

func TestManagerManualRestartAdmittedDuringCapabilityRead(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"steer", "preempt"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			const id = "agent-1"
			_, store := newStoreFixture(t)
			// SQLite setup is real work and must not consume the operation
			// window. Gate waits still use Receive's DeadlineContext.
			ctx := testutil.WallClockContext(t)
			probeReached, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			d := &gatedQueueCapability{probe: func() bool { close(probeReached); <-release; return false }}
			m := NewManager(store, d, &recordingObserver{})
			defer m.StopAndWait()
			defer unblock()
			result := make(chan error, 1)
			go func() {
				if operation == "steer" {
					_, err := m.Steer(ctx, id, "held")
					result <- err
				} else {
					_, err := m.Preempt(ctx, id, "held")
					result <- err
				}
			}()
			testutil.Receive(t, probeReached, "provider capability read")
			guard, err := m.BeginManualRestart(ctx, id)
			require.NoError(t, err)
			defer func() { _ = guard.FinishInputRecovery(ctx, false, 0) }()
			before, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			unblock()
			require.ErrorIs(t, testutil.Receive(t, result, "input operation result"), ErrPlannedRestart)
			after, err := m.Snapshot(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}
