package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const testRunLimit = 2 * time.Hour

// engineFixture is a Worker whose engine looks at the runs. The run "run-own" works, its program and the one of its
// helper are open, and its event is a check.
type engineFixture struct {
	*runFixture
	clock *jumpingClock

	// changes counts the reports of the engine that the runs or the alerts of the Automation changed.
	changes atomic.Int64
}

func (f *engineFixture) engine() *AutomationEngine { return f.svc.automations }

func newEngineFixture(t *testing.T, opts ...setupOption) *engineFixture {
	t.Helper()
	f := newUnwatchedFixture(t, opts...)
	require.NoError(t, f.engine().watchRuns(t.Context()))
	f.quiet(t)
	return f
}

// newUnwatchedFixture is newEngineFixture with an engine that looks at nothing. A test can then read a state that would
// end the run.
func newUnwatchedFixture(t *testing.T, opts ...setupOption) *engineFixture {
	t.Helper()
	clock := newJumpingClock(t)
	f := engineFixtureOf(t, newRunFixture(t, append(opts, withClock(clock))...), clock)
	f.saveSpec(t, &leapmuxv1.AutomationSpec{Name: "Automation", RunLimitMs: uint64(testRunLimit / time.Millisecond)})
	f.saveCheck(t, "event-own")
	f.openProgram(t, "own")
	f.openProgram(t, "helper")
	return f
}

func engineFixtureOf(t *testing.T, worker *runFixture, clock *jumpingClock) *engineFixture {
	t.Helper()
	f := &engineFixture{runFixture: worker, clock: clock}
	f.engine().changed = func(automationID string) {
		assert.Equal(t, "automation", automationID)
		f.changes.Add(1)
	}
	t.Cleanup(func() {
		// No goroutine of the engine may outlive the database.
		f.engine().stop()
		f.engine().drained(time.Minute)
	})
	return f
}

// readAlerts returns the runs that the user should look at.
func (f *engineFixture) readAlerts(t *testing.T) ([]*leapmuxv1.AutomationRunAlert, error) {
	t.Helper()
	row, err := f.svc.Queries.GetAutomation(t.Context(), "automation")
	require.NoError(t, err)
	open, err := f.svc.Queries.ListOpenRunsOfAutomation(t.Context(), "automation")
	require.NoError(t, err)
	return f.engine().runAlerts(t.Context(), &row, open)
}

func (f *engineFixture) saveSpec(t *testing.T, spec *leapmuxv1.AutomationSpec) {
	t.Helper()
	encoded, err := proto.Marshal(spec)
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(t.Context(), `UPDATE automations SET spec = ?`, encoded)
	require.NoError(t, err)
}

func (f *engineFixture) saveCheck(t *testing.T, eventID string) {
	t.Helper()
	_, err := f.svc.DB.ExecContext(t.Context(), `INSERT INTO automation_events (automation_id, event_id, next_due_at, solved_after_run) VALUES ('automation', ?, ?, 0)`,
		eventID, sqltime.NewSQLiteTime(f.clock.Now()))
	require.NoError(t, err)
}

// nextLook returns when a check looks again, from now on.
func (f *engineFixture) nextLook(t *testing.T, eventID string) time.Duration {
	t.Helper()
	var at sqltime.SQLiteTime
	require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT next_due_at FROM automation_events WHERE event_id = ?`, eventID).Scan(&at))
	return f.clock.Until(at.Time)
}

func (f *engineFixture) openProgram(t *testing.T, agentID string) {
	t.Helper()
	require.NoError(t, f.svc.ensureAgentRunning(agentID, resumeStoredSession, interactiveStart))
}

func (f *engineFixture) sink(t *testing.T, agentID string) *agentOutputSink {
	t.Helper()
	return requireRootOutputSink(t, f.svc.Output, agentID)
}

// turn starts or ends the turn of an agent, as its program reports it.
func (f *engineFixture) turn(t *testing.T, agentID string, active bool) {
	t.Helper()
	f.reportTurn(f.sink(t, agentID), active)
}

func (f *engineFixture) reportTurn(sink *agentOutputSink, active bool) {
	f.mu.Lock()
	f.turnSeq++
	seq := f.turnSeq
	f.mu.Unlock()
	sink.SetTurnState(agent.TurnState{Active: active}, seq)
}

// ask opens a prompt of an agent or a subagent.
func (f *engineFixture) ask(t *testing.T, sink *agentOutputSink, requestID string) {
	t.Helper()
	publishStopControl(t, agent.NewProviderServices(sink), requestID)
	f.quiet(t)
}

func (f *engineFixture) answer(t *testing.T, agentID string) {
	t.Helper()
	f.svc.Output.ClearPendingControlRequests(agentID)
	f.quiet(t)
}

// quiet waits until the engine read every note, stored every finish, and has no round and no opening any more.
func (f *engineFixture) quiet(t *testing.T) {
	t.Helper()
	e := f.engine()
	// The check can still run when the message of a timeout reads this text.
	var open atomic.Value
	testutil.RequireEventually(t, func() bool {
		e.notes.mu.Lock()
		reading, agents := e.notes.reading, slices.Collect(maps.Keys(e.notes.agents))
		e.notes.mu.Unlock()
		e.mu.Lock()
		defer e.mu.Unlock()
		finishing := 0
		for _, w := range e.watches {
			if w.finishing {
				finishing++
			}
		}
		open.Store(fmt.Sprintf("reads notes: %v %v, finishes: %d, rounds: %d, openings: %d", reading, agents, finishing, len(e.rounds), len(e.openings)))
		return !reading && finishing+len(e.rounds)+len(e.openings) == 0
	}, "the engine did everything, but %s", description(func() string { return fmt.Sprint(open.Load()) }))
}

// pass moves the clock, and lets the loop of the engine handle what is due then. The loop looks at each open run once a
// minute.
func (f *engineFixture) pass(t *testing.T, d time.Duration) {
	t.Helper()
	f.quiet(t)
	f.clock.jump(d)
	f.engine().handleDue()
	if d >= clockReadInterval {
		f.engine().lookAtOpenRuns()
	}
	f.quiet(t)
}

// justBefore returns an option for a Worker, and a place for a function that runs once, directly before the next call of
// a query. So something can happen between two steps of the engine.
func justBefore(query string) (setupOption, *atomic.Pointer[func()]) {
	next := &atomic.Pointer[func()]{}
	return withQueryRewrite(func(statement string) string {
		if strings.HasPrefix(statement, "-- name: "+query+" ") {
			if act := next.Swap(nil); act != nil {
				(*act)()
			}
		}
		return statement
	}), next
}

// passInMinutes lets the time pass as the loop does, which looks at least once a minute.
func (f *engineFixture) passInMinutes(t *testing.T, d time.Duration) {
	t.Helper()
	for ; d > 0; d -= time.Minute {
		f.pass(t, min(d, time.Minute))
	}
}

// stopped waits until every old program of the run is gone.
func (f *engineFixture) stopped(t *testing.T) {
	t.Helper()
	f.quiet(t)
	require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), "run-own"))
	f.quiet(t)
}

func (f *engineFixture) requireStatus(t *testing.T, want leapmuxv1.AutomationRunStatus, why string) {
	t.Helper()
	f.quiet(t)
	require.Equal(t, want, f.run(t).Status, why)
}

// hears sends a message to an agent, and its program takes it.
func (f *engineFixture) hears(t *testing.T, agentID, text string) {
	t.Helper()
	before := len(f.texts())
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo(agentID, "in-"+text, text)))
	testutil.RequireEventually(t, func() bool { return len(f.texts()) > before }, "the program gets the message")
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), agentID))
	f.quiet(t)
}

// says stores a reply of an agent.
func (f *engineFixture) says(t *testing.T, agentID, text string) {
	t.Helper()
	require.NoError(t, f.svc.Output.persistAndEnqueue(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: fmt.Appendf(nil, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, text)}, agent.SpanInfo{}, nil))
}

// endsTurnOf ends the turn of the last input that an agent took, with an outcome that the program proved.
func (f *engineFixture) endsTurnOf(t *testing.T, agentID string, outcome leapmuxv1.AgentInputTurnOutcome) {
	t.Helper()
	inputID, err := f.svc.Queries.GetLastAcceptedInput(t.Context(), agentID)
	require.NoError(t, err)
	message, err := f.svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{ID: inputID, AgentID: agentID})
	require.NoError(t, err)
	require.NoError(t, f.sink(t, agentID).RetireNativeInputTurn(agent.NativeInputReceipt{SessionID: message.AgentSessionID, InputID: message.NativeInputID}, outcome))
	f.turn(t, agentID, true)
	f.turn(t, agentID, false)
	f.quiet(t)
}

const (
	turnFailed      = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED
	turnInterrupted = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED
	turnUnproved    = leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED
)

// A run is finished 10 seconds after its last turn. A second turn that follows at once is the same run without a pause.
func TestEngine_AFinishSettles(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	f.quiet(t)
	f.pass(t, time.Minute)
	f.requireStatus(t, runWorking, "the turn runs")

	f.turn(t, "own", false)
	f.pass(t, 9*time.Second)
	f.requireStatus(t, runWorking, "the state must hold for 10 seconds")
	f.turn(t, "own", true)
	f.turn(t, "own", false)
	f.pass(t, 9*time.Second)
	f.requireStatus(t, runWorking, "a second turn starts the 10 seconds again, also a very short one")

	f.pass(t, 2*time.Second)
	f.requireStatus(t, runFinished, "nothing worked for 11 seconds")
	run := f.run(t)
	assert.True(t, run.EndedAt.Valid)
	assert.False(t, run.ReleasedAt.Valid, "its program stays open")
	assert.Nil(t, run.Alert)
	assert.True(t, f.svc.Agents.HasAgent("own"))
	assert.False(t, f.queue(t, "own").Paused)
	assert.Equal(t, 30*time.Minute, f.nextLook(t, "event-own"), "the check looks again half an hour after this end")
	testutil.RequireEventually(t, func() bool { return f.changes.Load() > 0 }, "the app hears of the end")
}

// A run starts until its agent took an input. The app hears of this step once, and not of each look at a run that works.
func TestEngine_ARunWorksOnceItsAgentTookAnInput(t *testing.T) {
	t.Parallel()
	f := newUnwatchedFixture(t)
	f.exec(t, `UPDATE automation_runs SET status = ?`, runStarting)
	f.waits(t, "own", "later", f.later(time.Hour)) // The first input is on its way, so the run is not over.
	require.NoError(t, f.engine().watchRuns(t.Context()))
	f.pass(t, time.Minute)
	f.requireStatus(t, runStarting, "the agent has no input yet")
	before := f.changes.Load()

	f.hears(t, "own", "work")
	f.requireStatus(t, runWorking, "the agent took one")
	require.Equal(t, before+1, f.changes.Load())
	f.turn(t, "helper", true)
	f.passInMinutes(t, 5*time.Minute)
	f.requireStatus(t, runWorking, "nothing else changed")
	assert.Equal(t, before+1, f.changes.Load())
}

// An alarm of the agent, a message, and a question make the same run work again.
func TestEngine_AFinishedRunWorksAgain(t *testing.T) {
	t.Parallel()
	for name, wake := range map[string]func(*testing.T, *engineFixture){
		"a turn of its own":         func(t *testing.T, f *engineFixture) { f.turn(t, "own", true) },
		"a turn of its helper":      func(t *testing.T, f *engineFixture) { f.turn(t, "helper", true) },
		"a message":                 func(t *testing.T, f *engineFixture) { f.hears(t, "own", "again") },
		"a question of the program": func(t *testing.T, f *engineFixture) { f.ask(t, f.sink(t, "own"), "prompt") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.says(t, "own", "First result.")
			f.pass(t, 11*time.Second)
			f.requireStatus(t, runFinished, "nothing works")
			assert.Equal(t, "First result.", f.run(t).LastReply)

			f.pass(t, closesAfterWork-time.Minute)
			wake(t, f)
			f.requireStatus(t, runWorking, "the same run works again")
			assert.False(t, f.run(t).EndedAt.Valid)

			f.answer(t, "own")
			f.says(t, "own", "Second result.")
			f.turn(t, "own", false)
			f.turn(t, "helper", false)
			f.pass(t, 11*time.Second)
			f.requireStatus(t, runFinished, "nothing works again")
			assert.Equal(t, "Second result.", f.run(t).LastReply, "the reply of the last turn")
			assert.Equal(t, 30*time.Minute, f.nextLook(t, "event-own"), "the wait starts again")
			closes, _ := f.limitDeadline(t)
			assert.Equal(t, closesAfterWork-11*time.Second, closes, "and so does the one of its program")
			runs, err := f.svc.Queries.ListOpenRunsOfAutomation(t.Context(), "automation")
			require.NoError(t, err)
			assert.Len(t, runs, 1, "no second row")
		})
	}
}

// A turn can start and end between two looks. The run worked nevertheless, so its end moves.
func TestEngine_ATurnBetweenTwoLooks(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.pass(t, 11*time.Second)
	first := f.run(t).EndedAt.Time
	f.pass(t, 5*time.Minute)

	f.engine().mu.Lock() // No look runs until the turn is over.
	f.turn(t, "own", true)
	f.turn(t, "own", false)
	f.engine().mu.Unlock()
	f.requireStatus(t, runWorking, "the run worked again")
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "it is finished again")
	assert.Greater(t, f.run(t).EndedAt.Time, first)
}

// limitDeadline returns the time until the engine ends the run, or false when no limit counts now.
func (f *engineFixture) limitDeadline(t *testing.T) (time.Duration, bool) {
	t.Helper()
	run := f.run(t)
	_, deadline := f.engine().liveRun(&run)
	if deadline == nil {
		return 0, false
	}
	return f.clock.Until(*deadline), true
}

// The time limit counts the work, and neither the sleep of the machine nor the wait for the user.
func TestEngine_WhatCountsForTheTimeLimit(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	f.quiet(t)
	left := func(want time.Duration, why string) {
		t.Helper()
		got, limited := f.limitDeadline(t)
		require.True(t, limited, why)
		require.Equal(t, want, got, why)
	}
	left(testRunLimit, "nothing is used")
	f.passInMinutes(t, 10*time.Minute)
	left(testRunLimit-10*time.Minute, "a turn of 10 minutes")

	f.pass(t, 5*time.Hour)
	left(testRunLimit-12*time.Minute, "a sleep counts as one step of 2 minutes at most")
	f.pass(t, time.Minute)
	f.ask(t, f.sink(t, "own"), "prompt")
	_, limited := f.limitDeadline(t)
	assert.False(t, limited, "the run waits for an answer")
	f.pass(t, 30*time.Second)
	f.pass(t, 100*time.Hour)
	f.requireStatus(t, runWorking, "a run waits as long as the user needs")
	f.answer(t, "own")
	left(testRunLimit-13*time.Minute, "the wait counts as nothing")

	f.passInMinutes(t, testRunLimit-13*time.Minute-time.Second)
	f.requireStatus(t, runWorking, "one second is left")
	f.pass(t, time.Second)
	f.requireStatus(t, runStopped, "the limit is reached")
	run := f.run(t)
	assert.Equal(t, "Stopped after 2 hours.", run.Failure)
	require.NotNil(t, run.Alert)
	assert.Equal(t, leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT, *run.Alert)
	assert.True(t, run.ReleasedAt.Valid, "no program starts any more from this moment on")
	assert.Equal(t, 30*time.Minute, f.nextLook(t, "event-own"))
}

func TestRunWatch_Count(t *testing.T) {
	t.Parallel()
	start := time.Unix(1000, 0)
	w := runWatch{}
	at := func(d time.Duration) time.Duration { w.count(start.Add(d)); return w.used }
	assert.Zero(t, at(0), "the time counts from the first look on")
	assert.Equal(t, time.Minute, at(time.Minute))
	assert.Equal(t, 3*time.Minute, at(time.Minute+limitStepMax))
	assert.Equal(t, 5*time.Minute, at(10*time.Hour), "one step is at most 2 minutes")
	assert.Equal(t, 5*time.Minute, at(time.Hour), "a clock that goes back counts as nothing")
	assert.Equal(t, 5*time.Minute+time.Second, at(time.Hour+time.Second))
	w.state.kind = runAsks
	assert.Equal(t, 5*time.Minute+time.Second, at(time.Hour+time.Minute), "the run waited until this look")
	w.state.kind = runHeld
	assert.Equal(t, 5*time.Minute+2*time.Second, at(time.Hour+time.Minute+time.Second))
}

// A pause of the user stops no clock, and it is no alert.
func TestEngine_AQueueThatTheUserPaused(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
	require.NoError(t, err)
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
	f.passInMinutes(t, 20*time.Minute)
	f.requireStatus(t, runWorking, "the input waits for the user")
	run := f.run(t)
	waits, deadline := f.engine().liveRun(&run)
	assert.True(t, waits)
	require.NotNil(t, deadline)
	assert.Equal(t, testRunLimit-20*time.Minute, f.clock.Until(*deadline))
	alerts, err := f.readAlerts(t)
	require.NoError(t, err)
	assert.Empty(t, alerts)
}

func TestEngine_NoTimeLimitAfterAnInputOfTheUser(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agentID string
		caller  bool // of the user
		limited bool
	}{
		"the user writes to the own agent":      {"own", true, false},
		"the user writes to a helper":           {"helper", true, false},
		"another agent writes to the own agent": {"own", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			caller := userCaller()
			if !tc.caller {
				caller = agentTabCaller("ordinary")
			}
			require.Empty(t, f.send(t, caller, messageTo(tc.agentID, "in", "go on")))
			f.awaitTexts(t, tc.agentID+": go on")
			require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), tc.agentID))
			f.quiet(t)
			_, limited := f.limitDeadline(t)
			assert.Equal(t, tc.limited, limited)
			f.passInMinutes(t, testRunLimit+time.Minute)
			if tc.limited {
				f.requireStatus(t, runStopped, "the limit counts on")
				return
			}
			f.requireStatus(t, runWorking, "the turn still runs")
			f.turn(t, tc.agentID, false)
			f.pass(t, 11*time.Second)
			f.requireStatus(t, runFinished, "the answer is complete")
			assert.True(t, f.svc.Agents.HasAgent("own"), "and its program stays open")
			f.pass(t, 1000*time.Hour)
			assert.False(t, f.run(t).ReleasedAt.Valid)
		})
	}
}

// These changes come through no queue and no activity of the agent, only through the callbacks of its private state.
func TestEngine_HearsOfAGoalAndOfAPromptThatGoes(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	goal := func(status agent.GoalStatus) {
		f.sink(t, "own").UpsertGoal(agent.GoalUpdate{Objective: "Find the cause.", Status: status})
		f.quiet(t)
	}
	goal(agent.GoalStatusActive)
	f.pass(t, 30*time.Second)
	f.requireStatus(t, runWorking, "the goal starts the next turn")
	goal(agent.GoalStatusPaused)
	f.pass(t, 9*time.Second)
	f.requireStatus(t, runWorking, "the pause of the goal starts the 10 seconds")
	f.pass(t, 2*time.Second)
	f.requireStatus(t, runFinished, "nothing works any more")

	// A task in the background asks after the turn, and its program takes the question back while the task ends.
	f.startsTask(t, "own")
	f.ask(t, f.sink(t, "own"), "prompt")
	f.pass(t, 11*time.Second)
	assert.Equal(t, []string{"own"}, f.engine().askingAgents("run-own"))
	require.NoError(t, f.sink(t, "own").UpsertBackgroundTask(bgtask.Upsert{RowKey: "task", Kind: bgtask.KindShell, Status: bgtask.StatusSucceeded}))
	f.answer(t, "own")
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "nothing works, and nobody asks")
}

// A goal of the user changes no queue, and the limit of the run goes at once.
func TestEngine_AGoalOfTheUserEndsTheLimit(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	f.quiet(t)
	_, due := f.engine().nextDeadline()
	require.True(t, due)
	_, err := f.svc.applyUserAction(t.Context(), userCaller(), "own", userGoal)
	require.NoError(t, err)
	f.quiet(t)
	_, due = f.engine().nextDeadline()
	assert.False(t, due)
}

// The programs of a finished run close 10 minutes after its work, or at its time limit when that comes first. The run keeps
// its end, and nobody hears of it.
func TestEngine_TheProgramsOfAFinishedRunClose(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ works, open time.Duration }{
		"10 minutes after its work":   {0, closesAfterWork},
		"with just enough time left":  {testRunLimit - closesAfterWork, closesAfterWork},
		"at the time limit before it": {testRunLimit - 4*time.Minute, 4 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.turn(t, "own", true)
			f.passInMinutes(t, tc.works)
			f.turn(t, "own", false)
			f.pass(t, 11*time.Second)
			before := f.run(t)
			require.Equal(t, runFinished, before.Status)
			closes, limited := f.limitDeadline(t)
			require.True(t, limited)
			assert.Equal(t, tc.open-11*time.Second, closes)
			at, due := f.engine().nextDeadline()
			require.True(t, due)
			assert.Equal(t, closes, f.clock.Until(at), "the loop wakes up then")

			f.passInMinutes(t, closes-time.Second)
			assert.False(t, f.run(t).ReleasedAt.Valid)
			assert.True(t, f.svc.Agents.HasAgent("own"))
			f.pass(t, time.Second)
			f.stopped(t)
			run := f.run(t)
			assert.Equal(t, runFinished, run.Status)
			assert.Equal(t, before.EndedAt, run.EndedAt)
			assert.Nil(t, run.Alert)
			assert.True(t, run.ReleasedAt.Valid)
			assert.False(t, f.svc.Agents.HasAgent("own"))
			assert.False(t, f.svc.Agents.HasAgent("helper"))
			assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
			assert.Equal(t, pausedByRunEnd, f.queue(t, "helper").PauseReason)
			assert.Equal(t, attentionIsEmpty, storedAttention(t, f.svc, "own"))
			_, due = f.engine().nextDeadline()
			assert.False(t, due, "nothing is left to look at")
		})
	}
}

// A message for later is work, so the program stays open until it arrives, also after more than 10 minutes.
func TestEngine_AMessageForLaterKeepsTheProgramOpen(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.scheduled(t, agentTabCaller("own"), "own", "in-an-hour")
	f.passInMinutes(t, 3*closesAfterWork)
	f.requireStatus(t, runWorking, "the message is ahead")
	assert.True(t, f.svc.Agents.HasAgent("own"))
}

// A start can hang without a question, also before the tab of the agent exists.
func TestEngine_TheTimeLimitOfARunThatStarts(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	seedAutomationRun(t, f.svc, "not-there-yet", runStarts)
	run := func() db.AutomationRun {
		run, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-not-there-yet")
		require.NoError(t, err)
		return run
	}
	f.engine().look("run-not-there-yet", false)
	f.passInMinutes(t, testRunLimit-time.Minute)
	assert.Equal(t, runStarting, run().Status)
	f.pass(t, time.Minute)
	assert.Equal(t, runStopped, run().Status)
	assert.True(t, run().ReleasedAt.Valid)
	require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), "run-not-there-yet"))
}

// The loop sleeps until the next deadline, so each state must give the right one.
func TestEngine_NextDeadline(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	next := func() time.Duration {
		t.Helper()
		f.quiet(t)
		at, due := f.engine().nextDeadline()
		require.True(t, due)
		return f.clock.Until(at)
	}
	assert.Equal(t, 10*time.Second, next(), "nothing works, so the run settles")
	f.turn(t, "own", true)
	assert.Equal(t, testRunLimit, next(), "the time limit")
	f.pass(t, time.Minute)
	assert.Equal(t, testRunLimit-time.Minute, next(), "the time that is left")
	f.turn(t, "own", false)
	f.pass(t, 4*time.Second)
	assert.Equal(t, 10*time.Second, func() time.Duration {
		f.turn(t, "own", true)
		f.turn(t, "own", false)
		return next()
	}(), "the state settles again")
	f.ask(t, f.sink(t, "own"), "prompt")
	assert.Equal(t, 10*time.Second, next(), "the question becomes an alert")
	f.pass(t, 10*time.Second)
	_, due := f.engine().nextDeadline()
	assert.False(t, due, "a run that waits needs no clock")
	f.answer(t, "own")
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "it settled")
	assert.Equal(t, closesAfterWork-11*time.Second, next(), "the program of a finished run closes 10 minutes after its work")

	select {
	case <-f.engine().deadlineMoved:
	default:
		assert.Fail(t, "each look tells the loop to ask again")
	}
}

// An agent without a run costs one look at the database, and never more.
func TestEngine_AnAgentWithoutARunCostsNothing(t *testing.T) {
	t.Parallel()
	var lookups atomic.Int64
	f := newEngineFixture(t, withQueryRewrite(func(query string) string {
		if strings.Contains(query, "-- name: GetRootAgentID ") {
			lookups.Add(1)
		}
		return query
	}))
	f.engine().note("ordinary")
	f.quiet(t)
	before := lookups.Load()
	for range 1000 {
		f.engine().noteWork("ordinary")
	}
	f.quiet(t)
	assert.Equal(t, before, lookups.Load())

	f.engine().note("a-tab-that-does-not-exist-yet")
	f.quiet(t)
	assert.NotContains(t, f.engine().notes.strangers, "a-tab-that-does-not-exist-yet", "the tab can still belong to a run")
}

// Several notes come together while a look runs. Not the last one counts, but each agent that worked.
func TestEngine_NotesThatComeTogether(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.pass(t, 11*time.Second)
	for range 8 { // The order of the agents in the notes is random.
		f.requireStatus(t, runFinished, "nothing works")
		f.engine().mu.Lock()
		f.engine().note("own")
		testutil.RequireEventually(t, func() bool {
			f.engine().notes.mu.Lock()
			defer f.engine().notes.mu.Unlock()
			return len(f.engine().notes.agents) == 0
		}, "a look waits for the lock")
		f.engine().noteWork("helper")
		f.engine().note("helper")
		f.engine().note("own")
		f.engine().mu.Unlock()
		f.requireStatus(t, runWorking, "the helper worked")
		f.pass(t, 11*time.Second)
	}
}

// A callback of an agent never waits for a look.
func TestEngine_ANoteNeverWaits(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.engine().mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.engine().noteWork("own")
		f.engine().note("helper")
		f.engine().noteProgramEnd("own", "")
		f.engine().noteRun("run-own")
	}()
	testutil.Receive(t, done, "each note returns while a look holds the lock")
	f.engine().mu.Unlock()
	f.quiet(t)
}

// Before the Worker decided about the runs of the last start, and after its shutdown began, the engine looks at nothing.
func TestEngine_LooksOnlyWhileItWatches(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	setAutomationRun(t, f.svc, "own", runEndedOpen)
	f.svc.automations.noteWork("own")
	assert.Empty(t, f.svc.automations.notes.agents)
	assert.Equal(t, runFinished, f.run(t).Status)

	watching := newEngineFixture(t)
	watching.pass(t, 11*time.Second)
	watching.requireStatus(t, runFinished, "nothing works")
	watching.engine().stop()
	watching.engine().noteWork("own")
	require.True(t, watching.engine().drained(time.Minute))
	assert.Equal(t, runFinished, watching.run(t).Status)
}

// A fault of the database costs one minute at most, and no end.
func TestEngine_TriesAgainAfterAFault(t *testing.T) {
	t.Parallel()
	refusesEnds := func(t *testing.T, f *engineFixture) (repair func()) {
		f.exec(t, `CREATE TRIGGER refuses BEFORE UPDATE OF ended_at ON automation_runs WHEN NEW.ended_at IS NOT NULL BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
		return func() { f.exec(t, `DROP TRIGGER refuses`) }
	}
	for name, tc := range map[string]struct {
		breaks func(*testing.T, *engineFixture) (repair func())
		end    func(*testing.T, *engineFixture)
		want   leapmuxv1.AutomationRunStatus
	}{
		"of the time limit": {func(t *testing.T, f *engineFixture) func() {
			setAutomationRun(t, f.svc, "own", runWorks)
			f.turn(t, "own", true)
			f.turnsEndAtTheInterrupt(t)
			return refusesEnds(t, f)
		}, func(t *testing.T, f *engineFixture) { f.passInMinutes(t, testRunLimit) }, runStopped},
		"of a finish": {refusesEnds, func(t *testing.T, f *engineFixture) { f.pass(t, 11*time.Second) }, runFinished},
		"of a finish in a paused Automation": {refusesEnds, func(t *testing.T, f *engineFixture) {
			f.exec(t, `UPDATE automations SET pause_reason = 1`)
			f.pass(t, 11*time.Second)
		}, runFinished},
		"of a failure": {refusesEnds, func(t *testing.T, f *engineFixture) { f.crash(t, "own") }, runFailed},
		"of a look": {func(t *testing.T, f *engineFixture) func() {
			f.exec(t, `ALTER TABLE automation_runs RENAME COLUMN notice TO gone`)
			return func() { f.exec(t, `ALTER TABLE automation_runs RENAME COLUMN gone TO notice`) }
		}, func(t *testing.T, f *engineFixture) { f.pass(t, 11*time.Second) }, runFinished},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			// An input of the user, so no time limit looks at the run either.
			setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
			f.engine().look("run-own", false)
			repair := tc.breaks(t, f)
			tc.end(t, f)
			f.quiet(t)
			_, due := f.engine().nextDeadline()
			assert.False(t, due, "the engine does not try again before the loop looks at each open run")
			var status leapmuxv1.AutomationRunStatus
			require.NoError(t, f.svc.DB.QueryRowContext(t.Context(), `SELECT status FROM automation_runs`).Scan(&status))
			assert.Equal(t, runWorking, status, "nothing ended")
			repair()
			f.pass(t, time.Minute)
			f.pass(t, 11*time.Second)
			f.stopped(t)
			f.requireStatus(t, tc.want, "the next try")
		})
	}
}

// failsOnce returns an option for a Worker, and a switch that lets the next call of a query fail.
func failsOnce(query string) (setupOption, *atomic.Bool) {
	fails := &atomic.Bool{}
	return withQueryRewrite(func(statement string) string {
		if strings.HasPrefix(statement, "-- name: "+query+" ") && fails.CompareAndSwap(true, false) {
			return "SELECT * FROM no_such_table"
		}
		return statement
	}), fails
}

// A fault loses the first look at a run, or the last note about it. The loop looks at each open run once a minute.
func TestEngine_AFaultLosesNoRun(t *testing.T) {
	t.Parallel()
	t.Run("the first look", func(t *testing.T) {
		t.Parallel()
		option, fails := failsOnce("GetAutomation")
		f := newUnwatchedFixture(t, option)
		f.turn(t, "own", true)
		fails.Store(true)
		require.NoError(t, f.engine().watchRuns(t.Context()))
		f.quiet(t)
		require.False(t, fails.Load())
		f.passInMinutes(t, testRunLimit+time.Minute)
		f.requireStatus(t, runStopped, "the run has its time limit")
	})
	t.Run("the last note", func(t *testing.T) {
		t.Parallel()
		option, fails := failsOnce("GetRootAgentID")
		f := newEngineFixture(t, option)
		setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput) // It has no time limit.
		f.turn(t, "own", true)
		f.quiet(t)
		f.engine().look("run-own", false)
		// The reader of the notes looks up the run of an agent before it waits for the lock. So a note about a run that
		// does not exist brings the reader to the lock first, and every note about the end of the turn then comes together.
		f.engine().mu.Lock()
		f.engine().noteRun("no-such-run")
		testutil.RequireEventually(t, func() bool {
			f.engine().notes.mu.Lock()
			defer f.engine().notes.mu.Unlock()
			return len(f.engine().notes.runs) == 0
		}, "the reader took the note about the other run")
		f.turn(t, "own", false)
		fails.Store(true)
		f.engine().note("own") // The reader can have all earlier notes already, so one more must meet the fault.
		f.engine().mu.Unlock()
		f.quiet(t)
		require.False(t, fails.Load())
		_, due := f.engine().nextDeadline()
		require.False(t, due, "the fault lost the note, so the engine does not know that the turn ended")
		f.pass(t, time.Minute)
		f.pass(t, 11*time.Second)
		f.requireStatus(t, runFinished, "nothing works")
	})
}

// The Worker stopped between the continuation of a run and the release of its last queue. The next look repairs it.
func TestEngine_ReleasesAQueueThatStillHasThePause(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	_, err := f.svc.InputQueue.EndAgentWork(t.Context(), "helper", nil, nil)
	require.NoError(t, err)
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "in", "still there")))
	f.awaitTexts(t, "helper: still there")
	f.quiet(t)
	assert.False(t, f.queue(t, "helper").Paused)
	assert.Equal(t, runWorking, f.run(t).Status)
}

func inputKinds(queue inputqueue.Snapshot) []leapmuxv1.AgentInputKind {
	kinds := make([]leapmuxv1.AgentInputKind, 0, len(queue.Items))
	for i := range queue.Items {
		kinds = append(kinds, queue.Items[i].Kind)
	}
	slices.Sort(kinds)
	return kinds
}

// The first look at a run fails, and the Automation has no event that wakes the loop. The loop looks at the run
// nevertheless.
func TestEngine_TheLoopLooksWithoutAnEvent(t *testing.T) {
	t.Parallel()
	option, fails := failsOnce("GetAutomation")
	f := newUnwatchedFixture(t, option)
	f.turn(t, "own", true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := f.svc.StartAutomationLoop(ctx)
	// The loop read the events and slept again before the first look.
	for _, sign := range []chan struct{}{f.engine().eventsMoved, f.engine().deadlineMoved} {
		signal(sign)
		testutil.RequireEventually(t, func() bool { return len(sign) == 0 }, "the loop takes the sign")
	}
	fails.Store(true)
	require.NoError(t, f.engine().watchRuns(t.Context()))
	testutil.RequireEventually(t, func() bool { _, limited := f.limitDeadline(t); return limited }, "the run has its time limit")
	require.False(t, fails.Load())
	cancel()
	testutil.Receive(t, done, "the loop ends")
}
