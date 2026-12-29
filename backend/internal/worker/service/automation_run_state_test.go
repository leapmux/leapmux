package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// waits stores an input that the queue of an agent holds.
func (f *engineFixture) waits(t *testing.T, agentID, inputID string, at *time.Time) {
	t.Helper()
	_, err := f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
		ID: inputID, AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: inputID, ScheduledAt: at,
	})
	require.NoError(t, err)
}

// pausedWith pauses the queue of an agent for a reason. With inputError, the queue holds an input with this error. The
// input stands there before the pause, because the engine can end the run at the pause.
func (f *engineFixture) pausedWith(t *testing.T, agentID string, reason leapmuxv1.AgentInputQueuePauseReason, inputError string) {
	t.Helper()
	if inputError != "" {
		f.exec(t, `INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, idempotency_key, state, error) VALUES (?, ?, 100, ?, 'held', 'key', ?, ?)`,
			"held-"+agentID, agentID, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, inputError)
	}
	_, err := f.svc.InputQueue.Pause(t.Context(), agentID, reason)
	require.NoError(t, err)
}

// state reads the state of the run. programEnd is why the program of the own agent is gone, or "".
func (f *engineFixture) state(t *testing.T, programEnd string) runState {
	t.Helper()
	f.engine().notes.mu.Lock()
	f.engine().notes.programEnds = map[string]string{"own": programEnd}
	f.engine().notes.mu.Unlock()
	run := f.run(t)
	state, err := f.svc.readRunState(t.Context(), &run)
	require.NoError(t, err)
	return state
}

func (f *engineFixture) later(d time.Duration) *time.Time {
	at := f.clock.Now().Add(d)
	return &at
}

func (f *engineFixture) startsTask(t *testing.T, agentID string) {
	t.Helper()
	require.NoError(t, f.sink(t, agentID).UpsertBackgroundTask(bgtask.Upsert{RowKey: "task", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
}

func (f *engineFixture) plansRetry(t *testing.T, agentID string) {
	t.Helper()
	require.NoError(t, f.svc.InputQueue.ScheduleAutoRetry(t.Context(), agentID, agent.AutoRetrySchedule{
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT, ResetAt: f.clock.Now().Add(time.Hour),
	}))
}

// workOfAnAgent has everything that makes an agent work.
var workOfAnAgent = map[string]func(t *testing.T, f *engineFixture, agentID string){
	"a turn":                   func(t *testing.T, f *engineFixture, agentID string) { f.turn(t, agentID, true) },
	"a task in the background": func(t *testing.T, f *engineFixture, agentID string) { f.startsTask(t, agentID) },
	"a planned retry":          func(t *testing.T, f *engineFixture, agentID string) { f.plansRetry(t, agentID) },
	"an active goal": func(t *testing.T, f *engineFixture, agentID string) {
		f.sink(t, agentID).UpsertGoal(agent.GoalUpdate{Objective: "Find the cause.", Status: agent.GoalStatusActive})
	},
	"a message for later": func(t *testing.T, f *engineFixture, agentID string) {
		f.waits(t, agentID, "later-"+agentID, f.later(time.Hour))
	},
}

// Everything that one agent of the run does keeps the run at work, whoever of the run does it. An open prompt of this
// agent wins over all of it.
func TestRunState_AnAgentWorksOrWaits(t *testing.T) {
	t.Parallel()
	for name, work := range workOfAnAgent {
		for _, agentID := range []string{"own", "helper"} {
			t.Run(name+" of "+agentID, func(t *testing.T) {
				t.Parallel()
				f := newUnwatchedFixture(t)
				require.Equal(t, runIsOver, f.state(t, "").kind, "nothing works yet")
				work(t, f, agentID)
				assert.Equal(t, runState{kind: runGoesOn}, f.state(t, ""))

				f.ask(t, f.sink(t, agentID), "prompt")
				assert.Equal(t, runState{kind: runAsks, asking: []string{agentID}}, f.state(t, ""), "it goes on only after the answer")
				f.answer(t, agentID)
				if name != "a turn" { // The end of the prompts of an agent does not end its turn.
					assert.Equal(t, runGoesOn, f.state(t, "").kind)
				}
			})
		}
	}
	t.Run("one agent works while another one waits", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.ask(t, f.sink(t, "own"), "prompt")
		f.turn(t, "helper", true)
		assert.Equal(t, runState{kind: runGoesOn}, f.state(t, ""))
		f.ask(t, f.sink(t, "helper"), "prompt")
		assert.Equal(t, runState{kind: runAsks, asking: []string{"own", "helper"}}, f.state(t, ""))
	})
	t.Run("a prompt of a subagent, while the turn of its root is active", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.turn(t, "own", true)
		sink := f.sink(t, "own")
		child, err := sink.EnsureChildAgent(agent.ChildAgentSpec{ProviderChildKey: "task", Title: "Child", RegistryRole: bgtask.RoleChildTask})
		require.NoError(t, err)
		f.ask(t, requireChildOutputSink(t, sink, child), "prompt")
		assert.Equal(t, runState{kind: runAsks, asking: []string{child}}, f.state(t, ""))
		f.answer(t, child)
		assert.Equal(t, runGoesOn, f.state(t, "").kind, "the turn of the root still runs")
	})
	t.Run("a question that does not block the turn", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		createTestControlRequest(t, t.Context(), f.svc.Output, testControlRequestParams{
			AgentID: "own", AgentSessionID: "session-own", RequestID: "question", Payload: []byte(`{}`), ClaimToken: "claim", NonBlocking: true,
		})
		f.turn(t, "own", true)
		assert.Equal(t, runGoesOn, f.state(t, "").kind, "the agent works beside its question")
		f.turn(t, "own", false)
		assert.Equal(t, runState{kind: runAsks, asking: []string{"own"}}, f.state(t, ""), "and then it waits for the answer")
	})
	t.Run("a goal that is not active", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		for _, status := range []agent.GoalStatus{agent.GoalStatusPaused, agent.GoalStatusBlocked, agent.GoalStatusDone} {
			f.sink(t, "own").UpsertGoal(agent.GoalUpdate{Objective: "Find the cause.", Status: status})
			assert.Equal(t, runIsOver, f.state(t, "").kind, "%v", status)
		}
	})
}

// Each reason of a paused queue, with an input in it and without one, for the own agent and for a helper.
func TestRunState_APausedQueue(t *testing.T) {
	t.Parallel()
	finished := decision{runIsOver, runFinished, ""}
	const prefix = "AGENT_INPUT_QUEUE_PAUSE_REASON_"
	wants := map[string]decision{
		"MANUAL":             {runHeld, 0, ""},
		"INTERRUPTED":        {runIsOver, runStopped, ""},
		"AGENT_STOPPED":      {runIsOver, runFailed, "The sign-in expired."},
		"DELIVERY_FAILED":    {runIsOver, runFailed, "The sign-in expired."},
		"DELIVERY_UNCERTAIN": {runIsOver, runInterrupted, "The sign-in expired."},
		"STORE_FAULT":        {runIsOver, runFailed, "The sign-in expired."},
		"PROCESS_RECOVERY":   {runIsOver, runFailed, "The sign-in expired."},
		"WORKER_RESTARTED":   {runIsOver, runInterrupted, "The sign-in expired."},
	}
	for number, name := range leapmuxv1.AgentInputQueuePauseReason_name {
		reason := leapmuxv1.AgentInputQueuePauseReason(number)
		if reason == leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_UNSPECIFIED || reason == pausedByRunEnd {
			continue // No pause, and the pause that the engine releases first.
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want, known := wants[name[len(prefix):]]
			require.True(t, known, "a new reason needs a row in the table of the states")

			f := newUnwatchedFixture(t)
			f.pausedWith(t, "own", reason, "The sign-in expired.")
			state := f.state(t, "")
			assert.Equal(t, want, decisionOf(state))
			assert.False(t, state.settles, "an input that waits needs no time to settle")
			assert.Equal(t, want.kind == runIsOver, state.ofNewInput)

			f = newUnwatchedFixture(t)
			f.pausedWith(t, "own", reason, "")
			state = f.state(t, "")
			assert.Equal(t, finished, decisionOf(state), "without an input, the last turn decides")
			assert.True(t, state.settles)

			f = newUnwatchedFixture(t)
			f.pausedWith(t, "helper", reason, "The sign-in expired.")
			assert.Equal(t, finished, decisionOf(f.state(t, "")), "an opened agent never makes the run fail")

			f = newUnwatchedFixture(t)
			f.pausedWith(t, "own", reason, "The sign-in expired.")
			f.ask(t, f.sink(t, "own"), "prompt")
			assert.Equal(t, runAsks, f.state(t, "").kind, "the queue of an agent that waits does not count")
		})
	}
}

// An input at the head of the queue that failed waits for the user, and nothing behind it arrives. This holds without a
// pause also: the user can have continued the run, or resumed the queue.
func TestRunState_AnInputBehindOneThatFailed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state leapmuxv1.AgentInputState
		want  decision
	}{
		"it failed":                  {leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, decision{runIsOver, runFailed, "refused"}},
		"nobody knows if it arrived": {leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DELIVERY_UNCERTAIN, decision{runIsOver, runInterrupted, "refused"}},
	} {
		for behind, waits := range map[string]*time.Duration{"alone": nil, "a message waits": new(time.Duration(0)), "a message for later waits": new(time.Hour)} {
			t.Run(name+", "+behind, func(t *testing.T) {
				t.Parallel()
				seed := func(agentID string) *engineFixture {
					f := newUnwatchedFixture(t)
					f.pausedWith(t, agentID, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, "refused")
					f.exec(t, `UPDATE agent_input_queue_items SET state = ?`, tc.state)
					if waits != nil {
						f.waits(t, agentID, "behind", f.later(*waits))
					}
					_, err := f.svc.InputQueue.SetPaused(t.Context(), agentID, false)
					require.NoError(t, err)
					return f
				}
				f := seed("own")
				state := f.state(t, "")
				assert.Equal(t, tc.want, decisionOf(state))
				assert.True(t, state.ofNewInput, "a finished run hears of it also")
				assert.False(t, state.settles)
				f.turn(t, "own", true)
				assert.Equal(t, runGoesOn, f.state(t, "").kind, "the agent works for something else")

				f = seed("helper")
				assert.Equal(t, decision{runIsOver, runFinished, ""}, decisionOf(f.state(t, "")), "an opened agent makes no run fail, and holds none")
			})
		}
	}
}

// decision is the part of a state without its details.
type decision struct {
	kind    runStateKind
	status  leapmuxv1.AutomationRunStatus
	failure string
}

func decisionOf(state runState) decision {
	return decision{state.kind, state.status, state.failure}
}

// The outcome of the last input of the own agent decides when nothing works. A later input takes its place.
func TestRunState_TheLastInputDecides(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[leapmuxv1.AgentInputTurnOutcome]leapmuxv1.AutomationRunStatus{
		turnFailed: runFailed, turnInterrupted: runStopped, turnUnproved: runFinished,
	} {
		t.Run(outcome.String(), func(t *testing.T) {
			t.Parallel()
			f := newUnwatchedFixture(t)
			f.hears(t, "own", "first")
			assert.Equal(t, runGoesOn, f.state(t, "").kind)
			f.endsTurnOf(t, "own", outcome)
			state := f.state(t, "")
			assert.Equal(t, want, state.status)
			assert.True(t, state.settles, "a retry or a second turn can follow")
			assert.Equal(t, want == runFailed, state.failure != "")

			f.hears(t, "own", "correction")
			f.endsTurnOf(t, "own", turnUnproved)
			assert.Equal(t, runFinished, f.state(t, "").status, "the agent did the correction")

			f.hears(t, "helper", "other work")
			f.endsTurnOf(t, "helper", turnFailed)
			assert.Equal(t, runFinished, f.state(t, "").status, "an opened agent never makes the run fail")
		})
	}
}

func TestRunState_TheProgramOfTheOwnAgent(t *testing.T) {
	t.Parallel()
	exec := func(t *testing.T, f *engineFixture, statement string) {
		t.Helper()
		_, err := f.svc.DB.ExecContext(t.Context(), statement)
		require.NoError(t, err)
	}
	t.Run("the tab does not exist yet", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		run := f.run(t)
		run.AgentID, run.Status = "not-there", runStarting
		state, err := f.svc.readRunState(t.Context(), &run)
		require.NoError(t, err)
		assert.Equal(t, runState{kind: runStays}, state)
		run.Status = runWorking
		state, err = f.svc.readRunState(t.Context(), &run)
		require.NoError(t, err)
		assert.Equal(t, runStopped, state.status, "the tab of a run that worked is gone")
	})
	for name, statement := range map[string]string{
		"the user closed the tab":           `UPDATE agents SET closed_at = '2026-01-01T00:00:00.000Z' WHERE id = 'own'`,
		"the workspace went to the archive": `UPDATE agents SET workspace_archived = 1 WHERE id = 'own'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newUnwatchedFixture(t)
			f.turn(t, "helper", true)
			exec(t, f, statement)
			state := f.state(t, "The program of the agent ended.")
			assert.Equal(t, runStopped, state.status)
			assert.False(t, state.settles)
			assert.True(t, state.noProgram)
		})
	}
	t.Run("it did not start", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.svc.Agents.StopAndWaitAgent("own")
		exec(t, f, `UPDATE agents SET startup_error = 'claude: not found' WHERE id = 'own'`)
		state := f.state(t, "")
		assert.Equal(t, runFailed, state.status)
		assert.Equal(t, "claude: not found", state.failure)
		assert.False(t, state.settles)
	})
	t.Run("it ended by itself", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.svc.Agents.StopAndWaitAgent("own")
		state := f.state(t, "exit status 1")
		assert.Equal(t, runFailed, state.status)
		assert.Equal(t, "exit status 1", state.failure)
		assert.False(t, state.settles)

		f.waits(t, "own", "later", f.later(time.Hour))
		assert.Equal(t, runGoesOn, f.state(t, "exit status 1").kind, "an input starts the program again")
	})
	t.Run("it is gone, and nobody knows why", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.svc.Agents.StopAndWaitAgent("own")
		state := f.state(t, "")
		assert.Equal(t, runFinished, state.status)
		assert.True(t, state.settles)
		assert.True(t, state.noProgram, "so its end closes the other programs")
	})
	t.Run("LeapMux replaces it", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.waits(t, "own", "later", f.later(time.Hour))
		restart, err := f.svc.InputQueue.BeginPlannedRestart(t.Context(), "own")
		require.NoError(t, err)
		assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, f.queue(t, "own").PauseReason)
		assert.Equal(t, runState{kind: runStays}, f.state(t, ""), "the pause of a restart is no failure")
		f.svc.Agents.StopAndWaitAgent("own")
		assert.Equal(t, runState{kind: runStays}, f.state(t, "the last start failed"))
		require.NoError(t, restart.Finish(t.Context(), true, false))
		assert.Equal(t, runFailed, f.state(t, "").status, "the restart failed, and an input waits")
	})
	t.Run("it starts", func(t *testing.T) {
		t.Parallel()
		f := newUnwatchedFixture(t)
		f.svc.Agents.StopAndWaitAgent("own")
		claim := f.svc.AgentStartup.begin("own", func() {})
		require.NotNil(t, claim)
		defer f.svc.AgentStartup.abandon(claim)
		assert.Equal(t, runState{kind: runStays}, f.state(t, "the last start failed"))
	})
}

// A question at the start of a program waits for the user also, and only the registry of the starts knows it. A start
// that hangs without a question waits for nobody.
func TestRunState_AQuestionAtTheStart(t *testing.T) {
	t.Parallel()
	for _, agentID := range []string{"own", "helper"} {
		t.Run(agentID, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.svc.Agents.StopAndWaitAgent(agentID)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			claim := f.svc.AgentStartup.begin(agentID, cancel)
			require.NotNil(t, claim)
			defer f.svc.AgentStartup.abandon(claim)
			answered := make(chan error, 1)
			go func() {
				proceed, err := f.svc.startupPromptConfirmer(agentID, claim, nil)(ctx, testStartupPrompt())
				if err == nil && !proceed {
					err = errors.New("the user refused")
				}
				answered <- err
			}()
			prompt := waitForPendingPrompt(t, f.svc, agentID)
			assert.Equal(t, runState{kind: runAsks, asking: []string{agentID}}, f.state(t, ""))

			// The engine hears of the question, and of its end.
			testutil.RequireEventually(t, func() bool {
				f.engine().mu.Lock()
				defer f.engine().mu.Unlock()
				return f.engine().watches["run-own"].state.kind == runAsks
			}, "the start reports the question")
			f.pass(t, 11*time.Second)
			testutil.RequireEventually(t, func() bool { return len(f.engine().askingAgents("run-own")) == 1 }, "the run stands in the alerts")
			require.NoError(t, f.svc.AgentStartup.resolvePrompt(agentID, prompt.GetPromptId(), true))
			require.NoError(t, testutil.Receive(t, answered, "the start goes on"))
			testutil.RequireEventually(t, func() bool { return len(f.engine().askingAgents("run-own")) == 0 }, "the answer ends the alert")
		})
	}
}
