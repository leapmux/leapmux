package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
)

// fakeSleepLock records whether the computer must stay awake.
type fakeSleepLock struct{ held atomic.Bool }

func (l *fakeSleepLock) Acquire() error { l.held.Store(true); return nil }
func (l *fakeSleepLock) Release() error { l.held.Store(false); return nil }

// awakeProbe is a Service whose sleep lock runs on a clock of the test.
type awakeProbe struct {
	t       *testing.T
	svc     *Service
	clock   *quartz.Mock
	tracker *wakelock.ActivityTracker
	lock    *fakeSleepLock
}

func newAwakeProbe(t *testing.T) *awakeProbe {
	t.Helper()
	p := &awakeProbe{t: t, clock: testutil.NewQuartzMock(t), lock: &fakeSleepLock{}}
	p.tracker = wakelock.NewActivityTrackerWithLock(p.lock, p.clock)
	t.Cleanup(p.tracker.Close)
	p.svc, _, _ = setupTestService(t, withWakeLock(p.tracker))
	return p
}

// awakeAfter reports whether the lock is held after a period in which no agent
// writes anything.
func (p *awakeProbe) awakeAfter(silence time.Duration) bool {
	p.t.Helper()
	ctx := testutil.DeadlineContext(p.t)
	for {
		next, pending := p.clock.Peek()
		if !pending || next > silence {
			p.clock.Advance(silence).MustWait(ctx)
			return p.lock.held.Load()
		}
		p.clock.Advance(next).MustWait(ctx)
		silence -= next
	}
}

const (
	// longSilence is longer than the delay of a release, and shorter than the
	// limit for silent work.
	longSilence = 45 * time.Minute
	// releaseDelay is the longest time that the lock outlives the last activity.
	releaseDelay = time.Minute
)

func TestKeepAwake_SilentTurnHoldsTheLockUntilItEnds(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Silent build")
	require.False(t, p.awakeAfter(longSilence), "an idle agent lets the computer sleep")

	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.True(t, p.lock.held.Load(), "the start of the turn takes the lock, without a stored message")
	require.True(t, p.awakeAfter(longSilence), "the turn writes nothing, and the agent works")

	sink.SetTurnState(agent.TurnState{}, 2)
	assert.False(t, p.awakeAfter(releaseDelay))
}

func TestKeepAwake_AgentThatWaitsForTheUserLetsTheComputerSleep(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Asks for permission")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte("{}")}))
	require.False(t, p.awakeAfter(releaseDelay))
	require.False(t, p.awakeAfter(8*time.Hour), "nobody answers during the night")

	// The answer starts a silent tool call.
	sink.CancelControlRequest("req-1")
	require.True(t, p.lock.held.Load())
	assert.True(t, p.awakeAfter(longSilence))
}

func TestKeepAwake_SubagentThatWaitsForTheUserLetsTheComputerSleep(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Has a subagent")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "child", Title: "Reviewer",
	})
	require.NoError(t, err)
	child := sink.ChildSink(childID)
	require.True(t, p.awakeAfter(longSilence), "the subagent works")

	require.NoError(t, child.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte("{}")}))
	require.True(t, p.svc.Output.AgentBusy("agent-1", "agent-1"), "the root alone still looks busy")
	require.False(t, p.awakeAfter(releaseDelay))
	require.False(t, p.awakeAfter(8*time.Hour))

	// The answer changes the published activity of no agent, and the subagent
	// starts a silent tool call.
	child.CancelControlRequest("req-1")
	require.True(t, p.lock.held.Load())
	assert.True(t, p.awakeAfter(longSilence))
}

func TestKeepAwake_BackgroundWorkAfterTheTurn(t *testing.T) {
	t.Parallel()
	const rowKey = "task-1"
	for name, start := range map[string]func(sink agent.ProviderServices) error{
		"background command": func(sink agent.ProviderServices) error {
			return sink.UpsertBackgroundTask(bgtask.Upsert{
				Role: bgtask.RoleTaskOutcome, RowKey: rowKey, Kind: bgtask.KindShell, Title: "Test suite", Status: bgtask.StatusRunning,
			})
		},
		"subagent": func(sink agent.ProviderServices) error {
			_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask, ProviderChildKey: rowKey, Title: "Reviewer",
			})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newAwakeProbe(t)
			sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Background")
			sink.SetTurnState(agent.TurnState{Active: true}, 1)
			require.NoError(t, start(sink))
			sink.SetTurnState(agent.TurnState{}, 2)
			require.True(t, p.awakeAfter(longSilence), "the task runs after the turn")

			require.NoError(t, sink.CloseBackgroundTask(rowKey, bgtask.StatusSucceeded))
			assert.False(t, p.awakeAfter(releaseDelay))
		})
	}
}

func TestKeepAwake_BackgroundServerCannotKeepTheComputerAwakeForEver(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Development server")
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleTaskOutcome, RowKey: "server", Kind: bgtask.KindShell, Title: "npm run dev", Status: bgtask.StatusRunning,
	}))
	require.True(t, p.awakeAfter(longSilence))
	assert.False(t, p.awakeAfter(2*time.Hour))
	assert.True(t, p.svc.Output.AgentBusy("agent-1", "agent-1"), "the server still runs")
}

func TestKeepAwake_ProcessThatDiesDuringATurnReleasesTheLock(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Crashes")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.True(t, p.awakeAfter(longSilence))

	// No report of the end of the turn follows.
	unlock := p.svc.Agents.LockAgent("agent-1")
	p.svc.Agents.StopAndWaitAgent("agent-1")
	unlock()
	assert.False(t, p.awakeAfter(releaseDelay))
}

func TestKeepAwake_NewProcessOwnsNoTurnOfTheOldOne(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Restarts")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.True(t, p.awakeAfter(longSilence))

	p.svc.Output.NoteAgentProcessStarted("agent-1")
	p.svc.Output.WaitActivityRefreshes()
	assert.False(t, p.awakeAfter(releaseDelay))
}

func TestKeepAwake_ScheduledRetryLetsTheComputerSleep(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	startLiveBusyTestAgent(t, p.svc, "agent-1", "Usage limit")
	require.NoError(t, p.svc.InputQueue.ScheduleAutoRetry(t.Context(), "agent-1", retrySchedule(
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, time.Now().Add(5*time.Hour))))
	assert.False(t, p.awakeAfter(releaseDelay))
}

func TestKeepAwake_OneWorkingAgentIsEnough(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	first := startLiveBusyTestAgent(t, p.svc, "agent-1", "First")
	second := startLiveBusyTestAgent(t, p.svc, "agent-2", "Second")
	startLiveBusyTestAgent(t, p.svc, "agent-3", "Idle")
	first.SetTurnState(agent.TurnState{Active: true}, 1)
	second.SetTurnState(agent.TurnState{Active: true}, 1)

	first.SetTurnState(agent.TurnState{}, 2)
	require.True(t, p.awakeAfter(longSilence))
	second.SetTurnState(agent.TurnState{}, 2)
	assert.False(t, p.awakeAfter(releaseDelay))
}

func TestKeepAwake_ShutdownReleasesTheLockOfARunningTurn(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	sink := startLiveBusyTestAgent(t, p.svc, "agent-1", "Works at the shutdown")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.True(t, p.lock.held.Load())

	p.tracker.Close()
	require.False(t, p.lock.held.Load())
	sink.SetTurnState(agent.TurnState{}, 2)
	assert.False(t, p.lock.held.Load(), "late activity of the shutdown takes no lock")
}

func TestKeepAwake_TerminalHoldsTheLockOnlyWhileItIsActive(t *testing.T) {
	t.Parallel()
	p := newAwakeProbe(t)
	output := p.svc.makeTerminalOutputFn("term-1")
	output(terminal.Output{Resize: &terminal.ScreenGeometry{}})
	require.False(t, p.lock.held.Load(), "a resize is no output")

	output(terminal.Output{Data: []byte("compiling")})
	require.True(t, p.lock.held.Load())
	require.True(t, p.awakeAfter(releaseDelay-time.Second))
	assert.False(t, p.awakeAfter(time.Second), "a silent command keeps nothing awake")
}

func TestAnyAgentWorks_CanceledCheckReportsNoWork(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	sink := startLiveBusyTestAgent(t, svc, "agent-1", "Works")
	require.False(t, svc.anyAgentWorks(context.Background()))
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.True(t, svc.anyAgentWorks(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.False(t, svc.anyAgentWorks(ctx))
}
