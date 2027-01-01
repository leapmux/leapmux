package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

const (
	alertFailed    = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_FAILED
	alertTimeLimit = leapmuxv1.AutomationRunAlertKind_AUTOMATION_RUN_ALERT_KIND_TIME_LIMIT
)

// openEntry returns the kind of the entry of a tab that nobody acknowledged, or UNSPECIFIED.
func openEntry(t *testing.T, svc *Service, tabID string) leapmuxv1.TabAttentionKind {
	t.Helper()
	items, err := svc.SnapshotTabAttention(t.Context(), []string{tabID}, []string{tabID})
	require.NoError(t, err)
	if len(items) == 0 || items[0].GetAttentionSeq() <= items[0].GetAckSeq() {
		return attentionIsEmpty
	}
	return items[0].GetKind()
}

// scheduled stores an input for later, from the user or from an agent.
func (f *engineFixture) scheduled(t *testing.T, caller channel.Caller, agentID, inputID string) {
	t.Helper()
	request := messageTo(agentID, inputID, inputID)
	request.ScheduledAt = queueScheduleProto(f.later(time.Hour))
	require.Empty(t, f.send(t, caller, request))
}

func (f *engineFixture) inputIDs(t *testing.T, agentID string) []string {
	t.Helper()
	ids := []string{}
	for _, item := range f.queue(t, agentID).Items {
		ids = append(ids, item.ID)
	}
	slices.Sort(ids)
	return ids
}

// startsShell runs a real shell in a terminal that an agent of the run opened.
func (f *engineFixture) startsShell(t *testing.T, terminalID string, openers ...string) {
	t.Helper()
	seedTerminalOpenedBy(t, f.svc, terminalID, openers...)
	require.NoError(t, f.svc.Terminals.StartTerminal(t.Context(), terminal.Options{
		ID: terminalID, Shell: testutil.TestShell(), WorkingDir: t.TempDir(), Cols: 80, Rows: 24,
	}, func(terminal.Output) {}, f.svc.makeTerminalExitFn()))
	testutil.RegisterTerminalCleanup(t, f.svc.Terminals, terminalID)
}

// turnsEndAtTheInterrupt lets each program end its turn when it gets the interrupt.
func (f *engineFixture) turnsEndAtTheInterrupt(t *testing.T) {
	t.Helper()
	sinks := map[string]*agentOutputSink{"own": f.sink(t, "own"), "helper": f.sink(t, "helper")}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onInterrupt = func(agentID string) { f.reportTurn(sinks[agentID], false) }
}

func (f *engineFixture) requireClosed(t *testing.T) {
	t.Helper()
	for _, agentID := range []string{"own", "helper"} {
		assert.False(t, f.svc.Agents.HasAgent(agentID), agentID)
		assert.Equal(t, pausedByRunEnd, f.queue(t, agentID).PauseReason, agentID)
	}
	assert.True(t, f.run(t).ReleasedAt.Valid)
}

// Stop ends every program of the run: its agent, its helper, and a terminal that the helper opened. Nothing of the run
// starts another turn, and the messages of everybody else stay.
func TestRunEnd_StopClosesTheWholeRun(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.openProgram(t, "ordinary")
	f.startsShell(t, "terminal", "helper", "own")
	f.startsShell(t, "terminal-of-user")
	f.turn(t, "own", true)
	f.turn(t, "helper", true)
	f.turnsEndAtTheInterrupt(t)
	f.plansRetry(t, "own")
	f.scheduled(t, userCaller(), "own", "of-the-user")
	f.scheduled(t, agentTabCaller("ordinary"), "own", "of-another-agent")
	f.scheduled(t, agentTabCaller("own"), "own", "of-itself")
	f.scheduled(t, tabCaller("helper", claudeAgent("helper"), claudeAgent("own")), "own", "of-its-helper")
	f.scheduled(t, agentTabCaller("own"), "helper", "to-the-helper")
	f.says(t, "own", "Half of the work.")

	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
	run := f.run(t)
	assert.Equal(t, runStopped, run.Status, "from the first moment, also while the programs still stop")
	assert.Nil(t, run.Alert)
	assert.Empty(t, run.Failure)
	f.stopped(t)

	f.requireClosed(t)
	assert.False(t, f.svc.Terminals.IsRunning("terminal"))
	assert.True(t, f.svc.Terminals.IsRunning("terminal-of-user"))
	assert.True(t, f.svc.Agents.HasAgent("ordinary"))
	assert.ElementsMatch(t, []string{"own", "helper"}, f.interrupted)
	assert.Equal(t, []string{"of-another-agent", "of-the-user"}, f.inputIDs(t, "own"))
	assert.Empty(t, f.inputIDs(t, "helper"))
	for _, tabID := range []string{"own", "helper", "terminal"} {
		assert.Equal(t, attentionIsEmpty, storedAttention(t, f.svc, tabID), "nobody hears of the end of %s", tabID)
	}
	assert.Equal(t, "Half of the work.", f.run(t).LastReply)
	assert.Equal(t, 30*time.Minute, f.nextLook(t, "event-own"))

	before := f.run(t)
	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"), "a second stop changes nothing")
	require.ErrorIs(t, f.engine().stopRun(t.Context(), "a-run-that-does-not-exist"), sql.ErrNoRows)
	assert.Equal(t, before, f.run(t))
}

// A turn that ignores the interrupt gets one minute. The run is over from the first moment, and a message of the user
// in this minute reaches a new program, once.
func TestRunEnd_AMessageWhileATurnDoesNotEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end   func(*testing.T, *engineFixture)
		alert *leapmuxv1.AutomationRunAlertKind
	}{
		"at the time limit": {func(t *testing.T, f *engineFixture) { f.passInMinutes(t, testRunLimit) }, new(alertTimeLimit)},
		"after Stop":        {func(t *testing.T, f *engineFixture) { require.NoError(t, f.engine().stopRun(t.Context(), "run-own")) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.turn(t, "own", true)
			tc.end(t, f)
			run := f.run(t)
			require.Equal(t, runStopped, run.Status)
			require.Equal(t, tc.alert, run.Alert)
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the turn gets an interrupt")
			assert.True(t, f.svc.Agents.HasAgent("own"), "the turn may still end")

			require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
			f.requireStatus(t, runWorking, "the user continued the run")
			assert.Nil(t, f.run(t).Alert, "and its entry is gone")
			assert.Empty(t, f.texts(), "the old program gets nothing")

			f.passTurnEndLimit(t)
			f.awaitTexts(t, "own: go on")
			f.stopped(t)
			assert.Equal(t, []string{"own session-own", "helper session-helper", "own session-own"}, f.starts())
			assert.Equal(t, []string{"own: go on"}, f.texts(), "exactly once")
			f.requireStatus(t, runWorking, "the turn of the message runs")

			f.turnsEndAtTheInterruptOf(t, "own")
			require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
			f.stopped(t)
			assert.Equal(t, runStopped, f.run(t).Status, "a Stop after it ends the run for good")
		})
	}
}

func (f *runFixture) interruptions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.interrupted)
}

func (f *engineFixture) turnsEndAtTheInterruptOf(t *testing.T, agentID string) {
	t.Helper()
	sink := f.sink(t, agentID)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onInterrupt = func(string) { f.reportTurn(sink, false) }
}

// passTurnEndLimit lets the minute pass that a turn has after its interrupt, and waits until the old programs are gone.
func (f *engineFixture) passTurnEndLimit(t *testing.T) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		if next, armed := f.clock.Peek(); armed && next <= turnEndLimit {
			f.clock.Advance(next).MustWait(testutil.DeadlineContext(t))
		}
		return !f.engine().stops.isRunning("run-own")
	}, "the end of the run waits for the turn no longer")
}

// Each failure has one entry, and it stands at the run, whatever the run or its tab says about quiet ends.
func TestRunEnd_OneEntryForEachFailure(t *testing.T) {
	t.Parallel()
	paused := func(reason leapmuxv1.AgentInputQueuePauseReason) func(*testing.T, *engineFixture) {
		return func(t *testing.T, f *engineFixture) { f.pausedWith(t, "own", reason, "The sign-in expired.") }
	}
	for name, tc := range map[string]struct {
		fail    func(*testing.T, *engineFixture)
		status  leapmuxv1.AutomationRunStatus
		alert   leapmuxv1.AutomationRunAlertKind
		failure string
	}{
		"a turn that failed": {func(t *testing.T, f *engineFixture) {
			f.hears(t, "own", "work")
			f.endsTurnOf(t, "own", turnFailed)
			f.pass(t, 9*time.Second)
			assert.False(t, f.run(t).EndedAt.Valid, "a retry can follow")
			f.pass(t, 2*time.Second)
		}, runFailed, alertFailed, "The last turn of the agent failed."},
		"a failed delivery": {
			paused(leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED),
			runFailed, alertFailed, "The sign-in expired.",
		},
		"an uncertain delivery": {
			paused(leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_UNCERTAIN),
			runInterrupted, alertFailed, "The sign-in expired.",
		},
		"a crash in a turn": {func(t *testing.T, f *engineFixture) {
			f.turn(t, "own", true)
			f.crash(t, "own")
		}, runFailed, alertFailed, "The program of the agent ended."},
		"a crash with an open question": {func(t *testing.T, f *engineFixture) {
			f.ask(t, f.sink(t, "own"), "prompt")
			f.pass(t, 11*time.Second)
			f.crash(t, "own")
		}, runFailed, alertFailed, "The program of the agent ended."},
		"a crash while only a message for later waits": {func(t *testing.T, f *engineFixture) {
			f.scheduled(t, agentTabCaller("ordinary"), "own", "later")
			f.crash(t, "own")
		}, runFailed, alertFailed, "The program of the agent ended."},
		"a crash while its helper works": {func(t *testing.T, f *engineFixture) {
			f.turn(t, "helper", true)
			f.turnsEndAtTheInterrupt(t)
			f.crash(t, "own")
		}, runFailed, alertFailed, "The program of the agent ended."},
		"a failed new start after a changed setting": {func(t *testing.T, f *engineFixture) {
			f.mu.Lock()
			f.startFails = errors.New("no such model")
			f.mu.Unlock()
			_, err := f.svc.restartAgentPreservingSession(requireAgentRow(t, f.svc, "own"), storedRestartOptions, settingsRestartMessages, restartTurnEndPending, nil, nil)
			require.ErrorContains(t, err, "no such model")
		}, runFailed, alertFailed, "no such model"},
		"the time limit": {func(t *testing.T, f *engineFixture) {
			f.turn(t, "own", true)
			f.turnsEndAtTheInterrupt(t)
			f.passInMinutes(t, testRunLimit)
		}, runStopped, alertTimeLimit, "Stopped after 2 hours."},
	} {
		for setting, set := range map[string]string{"quiet": runWorks, "tells me": runWorks + `, ` + runTellsMe, "after an input of the user": runWorks + `, ` + runHasUserInput} {
			if tc.alert == alertTimeLimit && setting == "after an input of the user" {
				continue // Such a run has no limit.
			}
			t.Run(name+", "+setting, func(t *testing.T) {
				t.Parallel()
				f := newEngineFixture(t)
				setAutomationRun(t, f.svc, "own", set)
				f.svc.RecordTabAttention(t.Context(), agentTabType, "own", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, nil)
				tc.fail(t, f)
				testutil.RequireEventually(t, func() bool { return f.run(t).ReleasedAt.Valid }, "the run ends")
				f.stopped(t)

				run := f.run(t)
				assert.Equal(t, tc.status, run.Status)
				require.NotNil(t, run.Alert)
				assert.Equal(t, tc.alert, *run.Alert)
				assert.Equal(t, tc.failure, run.Failure)
				f.requireClosed(t)
				// The settle of the activity comes seconds later, so the test reports it.
				f.svc.Output.onActivityPublished("own", activityPublishDecision{published: true, settling: true, settleCause: settleExit, isRoot: true})
				f.svc.Output.onActivityPublished("own", activityPublishDecision{published: true, settling: true, settleCause: settleTurnEnded, isRoot: true})
				assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "own"), "nothing waits at the tab")
				assert.Equal(t, 30*time.Minute, f.nextLook(t, "event-own"))
			})
		}
	}
}

// A program that ends after the finish of its run changes nothing for the user. Its helper closes also.
func TestRunEnd_AProgramThatEndsAfterItsRun(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *engineFixture){
		"it crashes": func(t *testing.T, f *engineFixture) { f.crash(t, "own") },
		"a new start with another setting fails": func(t *testing.T, f *engineFixture) {
			f.mu.Lock()
			f.startFails = errors.New("no such model")
			f.mu.Unlock()
			_, err := f.svc.restartAgentPreservingSession(requireAgentRow(t, f.svc, "own"), storedRestartOptions, settingsRestartMessages, restartTurnEndPending, nil, nil)
			require.Error(t, err)
		},
		"the user closes its tab": func(t *testing.T, f *engineFixture) {
			f.svc.closeAgentTabCommon("user", "own", keepWorktreeChoice, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.pass(t, 11*time.Second)
			before := f.run(t)
			require.Equal(t, runFinished, before.Status)
			end(t, f)
			testutil.RequireEventually(t, func() bool { return f.run(t).ReleasedAt.Valid }, "the programs of the run are closed")
			f.stopped(t)
			run := f.run(t)
			assert.Equal(t, runFinished, run.Status)
			assert.Equal(t, before.EndedAt, run.EndedAt)
			assert.Nil(t, run.Alert)
			assert.Empty(t, run.Failure)
			assert.False(t, f.svc.Agents.HasAgent("helper"))
			assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "own"))
		})
	}
}

// A message comes to a finished run whose queue somebody paused with an interrupt. By the table of the states, the run
// is stopped then, although nothing worked meanwhile.
func TestRunEnd_AMessageToAnInterruptedQueueOfAFinishedRun(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "nothing works")
	f.pausedWith(t, "own", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_INTERRUPTED, "")
	f.pass(t, time.Minute)
	f.requireStatus(t, runFinished, "an empty queue changes nothing")
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "go on")))
	f.stopped(t)
	assert.Equal(t, runStopped, f.run(t).Status)
	f.requireClosed(t)
	assert.Equal(t, []string{"in"}, f.inputIDs(t, "own"), "the message stays")
}

// Nothing waits for the program of an agent whose tab the user closes, also when no program runs.
func TestRunEnd_TheUserClosesATabWithoutAProgram(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.scheduled(t, agentTabCaller("own"), "own", "later")
	f.svc.Agents.StopAndWaitAgent("own")
	f.svc.Output.WaitActivityRefreshes()
	f.requireStatus(t, runWorking, "the message for later starts the program again")
	// The engine reads everything that the teardown reports, before the row says that the tab is closed.
	f.svc.beforeAgentRetirementFn = func(string) {
		f.svc.Output.WaitActivityRefreshes()
		f.quiet(t)
	}
	f.svc.closeAgentTabCommon("user", "own", keepWorktreeChoice, nil)
	f.stopped(t)
	assert.Equal(t, runStopped, f.run(t).Status)
	assert.False(t, f.svc.Agents.HasAgent("helper"))
}

// A run to which the user wrote has no time limit that would look at it later. When its program is gone, its finish
// closes the other ones at once.
func TestRunEnd_AFinishWithoutAProgram(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
	f.svc.Agents.StopAndWaitAgent("own")
	f.pass(t, time.Second)
	f.pass(t, 11*time.Second)
	f.stopped(t)
	assert.Equal(t, runFinished, f.run(t).Status)
	f.requireClosed(t)
}

// Only the own agent makes the run fail.
func TestRunEnd_TheProgramOfAHelperEnds(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	f.crash(t, "helper")
	f.pass(t, time.Minute)
	f.requireStatus(t, runWorking, "the own agent works on")
	assert.Empty(t, f.engine().notes.programEnd("own"))

	f.engine().noteProgramEnd("own", "the first start failed")
	f.quiet(t)
	assert.Equal(t, "the first start failed", f.engine().notes.programEnd("own"))
	ended := f.engine().noteStart("own")
	assert.Empty(t, f.engine().notes.programEnd("own"), "a new program has no old reason")
	ended(errRunMayNotStart)
	assert.Empty(t, f.engine().notes.programEnd("own"), "a refused start is no failed one")
	ended(errors.New("no such model"))
	assert.Equal(t, "no such model", f.engine().notes.programEnd("own"))
}

// A restart by the user continues the run without an input. The reason of the old crash must not end the run before the
// new program starts, also when the old program crashed while it stopped.
func TestRunEnd_ARestartForgetsTheOldCrash(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *engineFixture){
		"the crash ended the run": func(t *testing.T, f *engineFixture) { f.crash(t, "own") },
		"the crash came during the stop": func(t *testing.T, f *engineFixture) {
			f.turn(t, "own", true)
			require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the turn gets an interrupt")
			f.crash(t, "own")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			end(t, f)
			testutil.RequireEventually(t, func() bool { return f.run(t).ReleasedAt.Valid }, "the run ends")
			f.stopped(t)
			require.NoError(t, f.svc.continueRunForRestart(t.Context(), userCaller(), "own"))
			f.requireStatus(t, runWorking, "the new program did not start yet")
		})
	}
}

// The program crashes while the engine looks at its run. The look then finds the paused queue, and it must know the
// reason also, because a waiting input alone says less.
func TestRunEnd_ACrashDuringALook(t *testing.T) {
	t.Parallel()
	var crashes atomic.Bool
	var f *engineFixture
	f = newEngineFixture(t, withQueryRewrite(func(query string) string {
		// A look calls this query directly before it reads the own agent.
		if strings.Contains(query, "-- name: ListHeldAgentsOfRun ") && crashes.CompareAndSwap(true, false) {
			f.crash(t, "own")
		}
		return query
	}))
	f.scheduled(t, agentTabCaller("ordinary"), "own", "later")
	f.quiet(t)
	crashes.Store(true)
	f.engine().look("run-own", false)
	f.stopped(t)
	assert.Equal(t, runFailed, f.run(t).Status)
	assert.Equal(t, "The program of the agent ended.", f.run(t).Failure)
}

// The user restarts a crashed agent while a helper still stops. The old crash is not the end of the continued run.
func TestRunEnd_ARestartWhileAHelperStops(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "helper", true)
	f.crash(t, "own")
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "helper") }, "the helper has a minute")
	require.Equal(t, runFailed, f.run(t).Status)
	payload, err := proto.Marshal(&leapmuxv1.RestartAgentRequest{AgentId: "own", AllowSelf: true})
	require.NoError(t, err)
	ctx, w, answered := testutil.DeadlineContext(t), newTestWriter(), make(chan struct{})
	go func() {
		defer close(answered)
		dispatchTestRequest(f.d, ctx, userCaller(), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, Payload: payload}, w)
	}()
	f.passTurnEndLimit(t)
	testutil.Receive(t, answered, "the restart waits for the old programs")
	require.Empty(t, w.rejections())
	f.stopped(t)
	f.requireStatus(t, runWorking, "the new program runs")
	assert.True(t, f.svc.Agents.HasAgent("own"))
	assert.Nil(t, f.run(t).Alert)
}

// LeapMux replaces a program for a changed setting. The run works on with the new one.
func TestRunEnd_AReplacedProgramEndsNothing(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.scheduled(t, agentTabCaller("ordinary"), "own", "later")
	f.set(&f.duringStart, func() {
		f.quiet(t)
		assert.Equal(t, runWorking, f.run(t).Status, "while the new program starts")
	})
	_, err := f.svc.restartAgentPreservingSession(requireAgentRow(t, f.svc, "own"), storedRestartOptions, settingsRestartMessages, restartTurnEndPending, nil, nil)
	require.NoError(t, err)
	f.passInMinutes(t, 10*time.Minute)
	f.requireStatus(t, runWorking, "the message for later waits")
	assert.True(t, f.svc.Agents.HasAgent("own"))
	assert.False(t, f.run(t).UserInputAt.Valid)
}

// A run ends while a program of it starts, also while the start waits for an answer.
func TestRunEnd_WhileAProgramStarts(t *testing.T) {
	t.Parallel()
	for _, agentID := range []string{"own", "helper"} {
		for name, asks := range map[string]bool{"it starts": false, "it asks the user": true} {
			t.Run(agentID+": "+name, func(t *testing.T) {
				t.Parallel()
				f := newEngineFixture(t)
				f.svc.Agents.StopAndWaitAgent(agentID)
				started := make(chan struct{})
				original := f.svc.startAgentFn
				f.svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
					close(started)
					if asks {
						_, err := opts.ConfirmStartupPrompt(ctx, testStartupPrompt())
						return nil, err
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}
				failed := make(chan error, 1)
				go func() { failed <- f.svc.ensureAgentRunning(agentID, resumeStoredSession, interactiveStart) }()
				testutil.Receive(t, started, "the start of the program")
				if asks {
					waitForPendingPrompt(t, f.svc, agentID)
				}
				require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
				require.ErrorIs(t, testutil.Receive(t, failed, "the end of the start"), errRunMayNotStart)
				f.stopped(t)
				f.requireClosed(t)
				assert.Equal(t, runStopped, f.run(t).Status, "a start that the run stopped is no failure")
				assert.Empty(t, requireAgentRow(t, f.svc, agentID).StartupError)

				f.svc.startAgentFn = original
				f.continueRun(t, "go on")
				f.awaitTexts(t, "own: go on")
			})
		}
	}
}

// The first start of the agent of a run fails, as the engine opens it.
func TestRunEnd_AFailedFirstStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(*testing.T, *engineFixture, string)
		setup   *leapmuxv1.GitSetup
		failure string
	}{
		"the program does not start": {func(_ *testing.T, f *engineFixture, _ string) { f.startFails = errors.New("claude: not found") }, nil, "claude: not found"},
		"the branch exists already": {func(t *testing.T, _ *engineFixture, repo string) {
			require.NoError(t, gitutil.Run(t.Context(), repo, "branch", "automation/deps"))
		}, createWorktreeSetup("automation/deps", ""), "automation/deps"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			defer drainAllInFlight(f.svc)
			repo := initRepo(t)
			tc.prepare(t, f, repo)
			seedAutomationRun(t, f.svc, "first", runStarts)
			f.engine().look("run-first", false)
			method, request := withGitSetup(leapmuxv1.TabType_TAB_TYPE_AGENT, "first", repo, tc.setup)
			errs := callAs(t, f.d, userCaller(), method, request)
			if len(errs) > 0 { // A refusal before the tab exists. The engine ends the run with this text.
				require.NoError(t, f.engine().endRun(t.Context(), "run-first", endOf(runEndsNow(runFailed, errs[0].message))))
			}
			run := func() db.AutomationRun {
				run, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-first")
				require.NoError(t, err)
				return run
			}
			testutil.RequireEventually(t, func() bool { return run().ReleasedAt.Valid }, "the run ends")
			require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), "run-first"))
			assert.Equal(t, runFailed, run().Status)
			assert.Contains(t, run().Failure, tc.failure)
			assert.Equal(t, new(alertFailed), run().Alert)
			assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "first"))

			require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
				Tab: &leapmuxv1.TabIdent{TabType: agentTabType, TabId: "first"},
			}))
			assert.Nil(t, run().Alert, "the user closes the tab of the run")
		})
	}
}

// Each of these stops the program of the run for good or replaces it, and nobody hears of a failure.
func TestRunEnd_WhatIsNoFailure(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act    func(*testing.T, *engineFixture)
		status leapmuxv1.AutomationRunStatus
	}{
		"the workspace goes to the archive": {func(t *testing.T, f *engineFixture) {
			f.turn(t, "own", true)
			_, err := f.svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, f.svc.RegisteredBy(),
				[]*leapmuxv1.TabIdent{{TabType: agentTabType, TabId: "own"}, {TabType: agentTabType, TabId: "helper"}})
			require.NoError(t, err)
		}, runStopped},
		"the user interrupts the turn": {func(t *testing.T, f *engineFixture) {
			f.hears(t, "own", "work")
			require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: "own"}))
			f.endsTurnOf(t, "own", turnInterrupted)
			f.pass(t, 11*time.Second)
		}, runStopped},
		"the user interrupts the turn, and another message waits": {func(t *testing.T, f *engineFixture) {
			f.hears(t, "own", "work")
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "next", "next")))
			require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: "own"}))
			f.turn(t, "own", false)
			f.quiet(t)
		}, runStopped},
		"the user closes the tab": {func(t *testing.T, f *engineFixture) {
			f.turn(t, "own", true)
			f.svc.closeAgentTabCommon("user", "own", keepWorktreeChoice, nil)
		}, runStopped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			tc.act(t, f)
			testutil.RequireEventually(t, func() bool { return f.run(t).ReleasedAt.Valid }, "the run ends")
			f.stopped(t)
			run := f.run(t)
			assert.Equal(t, tc.status, run.Status)
			assert.Nil(t, run.Alert)
			assert.Empty(t, run.Failure)
			assert.False(t, f.svc.Agents.HasAgent("own"))
			assert.False(t, f.svc.Agents.HasAgent("helper"))
			assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "own"))
			assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "helper"))
		})
	}
}

// A clear stops the program and starts a new one. The run goes on, and it fails when the new start fails.
func TestRunEnd_AClear(t *testing.T) {
	t.Parallel()
	for name, fails := range map[string]error{"the new program starts": nil, "the new start fails": errors.New("claude: not found")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.mu.Lock()
			f.startFails = fails
			f.mu.Unlock()
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "clear", "/clear")))
			f.settle(t)
			if fails == nil {
				f.requireStatus(t, runWorking, "the new program runs")
				f.pass(t, 11*time.Second)
				f.requireStatus(t, runFinished, "a clear has no outcome")
				assert.False(t, f.run(t).ReleasedAt.Valid)
				return
			}
			testutil.RequireEventually(t, func() bool { return f.run(t).ReleasedAt.Valid }, "the run ends")
			f.stopped(t)
			assert.Equal(t, runFailed, f.run(t).Status)
			assert.Contains(t, f.run(t).Failure, "claude: not found")
			assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, "own"))
		})
	}
}

// The last turn plans a retry while the run ends, and the program refuses an input that was on its way. Neither starts
// the agent later.
func TestRunEnd_NothingOfTheRunIsLeftInItsQueue(t *testing.T) {
	t.Parallel()
	t.Run("a retry that a turn plans during the end", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.turn(t, "own", true)
		f.turnsEndAtTheInterrupt(t)
		f.set(&f.onStop, func() { f.plansRetry(t, "own"); f.plansRetry(t, "helper") })
		require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
		f.stopped(t)
		assert.Empty(t, f.queue(t, "own").Items)
		assert.Empty(t, f.queue(t, "helper").Items)
		f.requireClosed(t)
	})
	for _, agentID := range []string{"own", "helper"} {
		t.Run("a message to the agent "+agentID+" behind its turn", func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			f.hears(t, agentID, "work")
			f.turn(t, agentID, true)
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo(agentID, "next", "next")))
			f.turnsEndAtTheInterruptOf(t, agentID)
			require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
			f.stopped(t)
			assert.Equal(t, []string{agentID + ": work"}, f.texts(), "the program that stops gets nothing")
			assert.Equal(t, []string{"next"}, f.inputIDs(t, agentID))
			f.requireClosed(t)
		})
	}
	t.Run("a message to an idle helper, while the turn of the own agent does not end", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.turn(t, "own", true)
		require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
		testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the turn gets an interrupt")
		require.True(t, f.svc.Agents.HasAgent("helper"))
		assert.Equal(t, pausedByRunEnd, f.queue(t, "helper").PauseReason, "from the start of the end on")
		require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "next", "next")))
		f.passTurnEndLimit(t)
		f.stopped(t)
		assert.Empty(t, f.texts(), "the program that stops gets nothing")
		assert.Equal(t, []string{"next"}, f.inputIDs(t, "helper"))
		f.requireClosed(t)
	})
	t.Run("the first input, on its way", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		onItsWay, answers := make(chan struct{}), make(chan struct{})
		f.mu.Lock()
		f.refuseInput = func() error {
			close(onItsWay)
			<-answers
			return agent.ErrAgentNotFound
		}
		f.mu.Unlock()
		_, err := f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{
			ID: "input-own", AgentID: "own", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION, Text: "Work.",
		})
		require.NoError(t, err)
		testutil.Receive(t, onItsWay, "the first input")
		require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
		testutil.RequireEventually(t, func() bool { return !f.svc.Agents.HasAgent("own") && !f.svc.Agents.HasAgent("helper") }, "the programs are gone")
		// The answer of the program comes only now, and the end of the run waits for it.
		assert.Never(t, func() bool { return !f.engine().stops.isRunning("run-own") }, 200*time.Millisecond, 10*time.Millisecond)
		close(answers)
		f.stopped(t)
		assert.Empty(t, f.queue(t, "own").Items)
		f.requireClosed(t)

		f.continueRun(t, "go on")
		f.awaitTexts(t, "own: go on")
		f.settle(t)
		assert.Equal(t, []string{"own: go on"}, f.texts(), "the instruction does not come again")
	})
}

// seedEndedRun stores a run of another agent that ended.
func (f *engineFixture) seedEndedRun(t *testing.T, id, eventID string, status leapmuxv1.AutomationRunStatus) {
	t.Helper()
	_, err := f.svc.DB.ExecContext(t.Context(), `INSERT INTO automation_runs (id, automation_id, event_id, status, title, agent_id, input_id, notify_when_done, started_at, ended_at, released_at)
		VALUES (?1, 'automation', ?2, ?3, 'run', 'agent-' || ?1, 'input-' || ?1, 0, ?4, ?4, ?4)`, id, eventID, status, sqltime.NewSQLiteTime(f.clock.Now()))
	require.NoError(t, err)
}

func (f *engineFixture) pauseReason(t *testing.T) *leapmuxv1.AutomationPauseReason {
	t.Helper()
	row, err := f.svc.Queries.GetAutomation(t.Context(), "automation")
	require.NoError(t, err)
	return row.PauseReason
}

func (f *engineFixture) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	_, err := f.svc.DB.ExecContext(t.Context(), statement, args...)
	require.NoError(t, err)
}

// Three failed runs in a row since the last Resume pause the Automation.
func TestRunEnd_ThreeFailedRunsPauseTheAutomation(t *testing.T) {
	t.Parallel()
	fail := func(t *testing.T, f *engineFixture) {
		t.Helper()
		f.crash(t, "own")
		testutil.RequireEventually(t, func() bool { return f.run(t).Status == runFailed }, "the run fails")
		f.stopped(t)
	}
	for name, tc := range map[string]struct {
		earlier []leapmuxv1.AutomationRunStatus
		pauses  bool
	}{
		"the first failure":               {nil, false},
		"the second one":                  {[]leapmuxv1.AutomationRunStatus{runFailed}, false},
		"the third one":                   {[]leapmuxv1.AutomationRunStatus{runFinished, runFailed, runFailed}, true},
		"a finished run between them":     {[]leapmuxv1.AutomationRunStatus{runFailed, runFailed, runFinished}, false},
		"a stopped run between them":      {[]leapmuxv1.AutomationRunStatus{runFailed, runStopped, runFailed}, false},
		"an interrupted run between them": {[]leapmuxv1.AutomationRunStatus{runFailed, runFailed, runInterrupted}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			// The run of the fixture is the newest one.
			f.exec(t, `UPDATE automation_runs SET sequence = 1000`)
			seedAutomationRun(t, f.svc, "ordinary", runEndedOpen)
			f.exec(t, `UPDATE automation_runs SET sequence = 0 WHERE id = 'run-ordinary'`)
			for i, status := range tc.earlier {
				f.seedEndedRun(t, string(rune('a'+i)), "event-own", status)
				f.exec(t, `UPDATE automation_runs SET sequence = ? WHERE id = ?`, i+1, string(rune('a'+i)))
			}
			fail(t, f)
			testutil.RequireEventually(t, func() bool {
				ended, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-ordinary")
				return err == nil && ended.ReleasedAt.Valid == tc.pauses
			}, "a pause closes the programs of the ended runs")
			if tc.pauses {
				require.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED), f.pauseReason(t))
			} else {
				require.Nil(t, f.pauseReason(t))
			}
		})
	}
	t.Run("a finished run that works again and fails is one of them", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.exec(t, `UPDATE automation_runs SET sequence = 2`)
		f.seedEndedRun(t, "before", "event-own", runFailed)
		f.exec(t, `UPDATE automation_runs SET sequence = 1 WHERE id = 'before'`)
		f.seedEndedRun(t, "after", "event-own", runFailed)
		f.pass(t, 11*time.Second)
		require.Equal(t, runFinished, f.run(t).Status)
		f.turn(t, "own", true)
		f.quiet(t)
		fail(t, f)
		assert.NotNil(t, f.pauseReason(t))
	})
	t.Run("only the runs after the last Resume count, and no line without a run", func(t *testing.T) {
		t.Parallel()
		f := newEngineFixture(t)
		f.exec(t, `UPDATE automation_runs SET sequence = 1000`)
		for _, id := range []string{"a", "b", "c"} {
			f.seedEndedRun(t, id, "event-own", runFailed)
		}
		f.exec(t, `UPDATE automation_runs SET sequence = unicode(id) WHERE id IN ('a', 'b', 'c')`)
		f.exec(t, `UPDATE automations SET resumed_after_run = unicode('b')`)
		f.exec(t, `INSERT INTO automation_runs (sequence, id, automation_id, event_id, status, title, notify_when_done, started_at, ended_at, released_at, cleaned_at)
			VALUES (500, 'line', 'automation', 'event-own', 7, 'line', 0, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`)
		fail(t, f)
		assert.Nil(t, f.pauseReason(t), "c and this run are only two")
		f.exec(t, `UPDATE automations SET resumed_after_run = unicode('a')`)
		f.continueRun(t, "go on")
		f.awaitTexts(t, "own: go on")
		f.settle(t)
		fail(t, f)
		assert.NotNil(t, f.pauseReason(t), "b, c, and this run are three")
	})
}

// Each pause closes the open programs of the ended runs, and it lets a run that works go on. A run that is finished in a
// paused Automation closes its programs at once.
func TestRunEnd_APauseClosesTheProgramsOfEndedRuns(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	seedAutomationRun(t, f.svc, "ordinary", runWorks)
	f.openProgram(t, "ordinary")
	f.engine().look("run-ordinary", false)
	f.pass(t, 11*time.Second)
	other := func() db.AutomationRun {
		run, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-ordinary")
		require.NoError(t, err)
		return run
	}
	require.Equal(t, runFinished, other().Status)

	f.exec(t, `INSERT INTO automation_snoozes (automation_id, entry, snoozed_until) VALUES ('automation', 'paused', '2030-01-01T00:00:00.000Z')`)
	require.NoError(t, f.svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
		paused, err := pauseAutomation(t.Context(), f.svc.Queries.WithTx(tx), "automation", leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER, f.clock.Now())
		assert.True(t, paused)
		return err
	}))
	require.NoError(t, f.svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
		paused, err := pauseAutomation(t.Context(), f.svc.Queries.WithTx(tx), "automation", leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_RUNS_FAILED, f.clock.Now())
		assert.False(t, paused, "the first reason stays")
		return err
	}))
	assert.Equal(t, new(leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER), f.pauseReason(t))
	assert.Empty(t, f.snoozes(t), "a new reason is a new entry")
	row, err := f.svc.Queries.GetAutomation(t.Context(), "automation")
	require.NoError(t, err)
	assert.Equal(t, int64(2), row.Revision)

	require.NoError(t, f.engine().closeEndedRuns(t.Context(), "automation"))
	require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), "run-ordinary"))
	assert.True(t, other().ReleasedAt.Valid)
	assert.False(t, f.svc.Agents.HasAgent("ordinary"))
	f.requireStatus(t, runWorking, "a run that works goes on")

	f.turn(t, "own", false)
	f.pass(t, 11*time.Second)
	f.stopped(t)
	assert.Equal(t, runFinished, f.run(t).Status)
	f.requireClosed(t)
}

func (f *engineFixture) snoozes(t *testing.T) []string {
	t.Helper()
	rows, err := f.svc.DB.QueryContext(t.Context(), `SELECT entry FROM automation_snoozes ORDER BY entry`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	entries := []string{}
	for rows.Next() {
		var entry string
		require.NoError(t, rows.Scan(&entry))
		entries = append(entries, entry)
	}
	require.NoError(t, rows.Err())
	return entries
}

// The count of the runs that did not solve a problem comes from the rows, so a run that works again leaves it.
func TestReadUnsolvedRuns(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.exec(t, `UPDATE automation_runs SET sequence = 10`)
	read := func(after int64) unsolvedRuns {
		t.Helper()
		unsolved, err := readUnsolvedRuns(t.Context(), f.svc.Queries, "automation", "event-own", after)
		require.NoError(t, err)
		return unsolved
	}
	assert.Zero(t, read(0), "the run works still")
	for i, id := range []string{"a", "b"} {
		f.clock.jump(time.Minute)
		f.seedEndedRun(t, id, "event-own", runFailed)
		f.exec(t, `UPDATE automation_runs SET sequence = ? WHERE id = ?`, i+1, id)
	}
	f.seedEndedRun(t, "of-another-event", "event-other", runFailed)
	assert.Equal(t, 2, read(0).count)
	assert.False(t, read(0).isPaused())
	assert.Equal(t, 1, read(1).count, "a look without a problem came after the first one")
	f.pass(t, 11*time.Second)
	unsolved := read(0)
	assert.Equal(t, 3, unsolved.count)
	assert.True(t, unsolved.isPaused())
	assert.Equal(t, f.run(t).EndedAt.Time.UTC(), unsolved.pausedSince.UTC())
	f.turn(t, "own", true)
	f.quiet(t)
	assert.Equal(t, 2, read(0).count, "it works again")
	assert.False(t, read(0).isPaused())
}

// The changed lines are the ones since LeapMux created the branch of the run, with and without a commit.
func TestChangedLinesOfRun(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	write := func(dir, name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	write(repo, "a.txt", "1\n2\n3\n")
	require.NoError(t, gitutil.Run(t.Context(), repo, "add", "."))
	require.NoError(t, gitutil.Run(t.Context(), repo, "commit", "-m", "a"))
	worktree := filepath.Join(t.TempDir(), "run")
	require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "automation/deps", worktree))
	lines := func(run db.AutomationRun, dir string) [2]int64 {
		t.Helper()
		added, deleted, err := changedLinesOfRun(t.Context(), &run, dir)
		require.NoError(t, err)
		return [2]int64{added, deleted}
	}
	run := db.AutomationRun{Branch: "automation/deps"}
	assert.Equal(t, [2]int64{0, 0}, lines(run, worktree))

	write(worktree, "a.txt", "1\n2\n3\n4\n5\n")
	require.NoError(t, gitutil.Run(t.Context(), worktree, "commit", "-am", "of the run"))
	write(worktree, "a.txt", "2\n3\n4\n5\n6\n")
	assert.Equal(t, [2]int64{3, 1}, lines(run, worktree), "the commit and the change without one")

	write(repo, "a.txt", "1\n2\n3\nof the shared folder\n")
	assert.Equal(t, [2]int64{1, 0}, lines(db.AutomationRun{}, repo))
	assert.Equal(t, [2]int64{0, 0}, lines(run, t.TempDir()), "Scratch is no repository")
}

func TestLastReplyOf(t *testing.T) {
	t.Parallel()
	f := newUnwatchedFixture(t)
	reply := func() string {
		t.Helper()
		row := requireAgentRow(t, f.svc, "own")
		text, err := f.svc.lastReplyOf(t.Context(), &row)
		require.NoError(t, err)
		return text
	}
	assert.Empty(t, reply())
	f.says(t, "own", "Before the input.")
	f.hears(t, "own", "work")
	assert.Empty(t, reply(), "the last turn has no reply yet")
	f.says(t, "own", "The last reply.")
	for range replyPageSize + 10 {
		require.NoError(t, f.svc.Output.persistAndEnqueue("own", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			agent.MessageContent{Original: []byte(`{"type":"system","subtype":"status"}`)}, agent.SpanInfo{}, nil))
	}
	assert.Equal(t, "The last reply.", reply(), "over more than one page")
	long := make([]byte, 3*lastReplyMaxBytes)
	for i := range long {
		long[i] = 'a'
	}
	f.says(t, "own", string(long))
	assert.Len(t, reply(), lastReplyMaxBytes)
}

// endsTheStop lets the clock pass the minute of a turn that does not end, until no old program of the run is left.
func (f *engineFixture) endsTheStop(t *testing.T) {
	t.Helper()
	f.passTurnEndLimit(t)
	f.stopped(t)
	f.settle(t)
	f.quiet(t)
}

// pausesAutomation pauses the Automation as a round or a call does. Then the programs of its ended runs close.
func (f *engineFixture) pausesAutomation(t *testing.T) {
	t.Helper()
	require.NoError(t, f.engine().pause(t.Context(), "automation", leapmuxv1.AutomationPauseReason_AUTOMATION_PAUSE_REASON_USER))
}

// The user writes between the decision that ends a run and the transaction that stores this end. The run works again, and
// its present program gets the message, once.
func TestRunEnd_AMessageInTheMomentOfTheEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before, ends func(*testing.T, *engineFixture)
	}{
		"the time limit": {
			func(t *testing.T, f *engineFixture) { f.passInMinutes(t, testRunLimit-10*time.Second) },
			func(t *testing.T, f *engineFixture) { f.pass(t, 10*time.Second) },
		},
		"the end of the wait after a finish": {
			func(t *testing.T, f *engineFixture) {
				f.turn(t, "own", false)
				f.passInMinutes(t, closesAfterWork-10*time.Second)
				f.requireStatus(t, runFinished, "nothing works")
			},
			func(t *testing.T, f *engineFixture) { f.pass(t, 10*time.Second) },
		},
		"a pause after the finish": {
			func(t *testing.T, f *engineFixture) {
				f.turn(t, "own", false)
				f.pass(t, 11*time.Second)
				f.requireStatus(t, runFinished, "nothing works")
			},
			func(t *testing.T, f *engineFixture) { f.pausesAutomation(t) },
		},
		"a finish in a paused Automation": {
			func(t *testing.T, f *engineFixture) { f.pausesAutomation(t); f.turn(t, "own", false) },
			func(t *testing.T, f *engineFixture) { f.pass(t, 11*time.Second) },
		},
		"a turn that failed": {
			func(t *testing.T, f *engineFixture) { f.hears(t, "own", "work"); f.endsTurnOf(t, "own", turnFailed) },
			func(t *testing.T, f *engineFixture) { f.pass(t, 11*time.Second) },
		},
	} {
		for _, agentID := range []string{"own", "helper"} {
			for _, taken := range []bool{false, true} {
				if taken && name == "the time limit" {
					continue // The turn of the own agent still runs, so its program takes no message.
				}
				t.Run(name+", to "+agentID+map[bool]string{true: ", and the program takes it at once"}[taken], func(t *testing.T) {
					t.Parallel()
					option, between := justBefore("ListAgentIDsOfRun")
					f := newEngineFixture(t, option)
					if name != "a turn that failed" {
						f.turn(t, "own", true)
					}
					tc.before(t, f)
					earlier := f.texts()
					sends := func() {
						require.Empty(t, f.send(t, userCaller(), messageTo(agentID, "in", "go on")))
						if taken {
							testutil.RequireEventually(t, func() bool { return len(f.texts()) > len(earlier) }, "the program has the message")
						}
					}
					between.Store(&sends)
					tc.ends(t, f)
					require.Nil(t, between.Load(), "the engine decided to end the run")
					f.endsTheStop(t)
					f.turn(t, "own", false)
					testutil.RequireEventually(t, func() bool { return len(f.texts()) > len(earlier) }, "the message arrives")
					f.quiet(t)

					run := f.run(t)
					assert.Equal(t, runWorking, run.Status)
					assert.False(t, run.EndedAt.Valid)
					assert.False(t, run.ReleasedAt.Valid)
					assert.True(t, run.UserInputAt.Valid)
					assert.Nil(t, run.Alert)
					assert.Equal(t, append(earlier, agentID+": go on"), f.texts())
					assert.Equal(t, []string{"own session-own", "helper session-helper"}, f.starts(), "the same programs")
				})
			}
		}
	}
}

// Stop ends the run also when the user wrote a moment before. The message waits then, as for each Stop.
func TestRunEnd_StopInTheMomentOfAMessage(t *testing.T) {
	t.Parallel()
	option, between := justBefore("ListAgentIDsOfRun")
	f := newEngineFixture(t, option)
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "nothing works")
	_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
	require.NoError(t, err)
	sends := func() { require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on"))) }
	between.Store(&sends)
	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
	require.Nil(t, between.Load())
	f.endsTheStop(t)
	assert.Equal(t, runStopped, f.run(t).Status, "the run worked again, and Stop ended it")
	assert.Equal(t, []string{"in"}, f.inputIDs(t, "own"))
	assert.Empty(t, f.texts())
	f.requireClosed(t)
}

// A message of the user and the end of the run come at the same time, without a help for the order.
func TestRunEnd_AMessageAndACloseAtOnce(t *testing.T) {
	t.Parallel()
	for i := range 16 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t, withDatabasePath(filepath.Join(t.TempDir(), "worker.db")))
			f.pass(t, 11*time.Second)
			f.requireStatus(t, runFinished, "nothing works")
			payload, err := proto.Marshal(messageTo("own", "in", "go on"))
			require.NoError(t, err)
			ctx, w := testutil.DeadlineContext(t), newTestWriter()
			var both sync.WaitGroup
			both.Go(func() {
				time.Sleep(time.Duration(i) * 700 * time.Microsecond)
				dispatchTestRequest(f.d, ctx, userCaller(), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, Payload: payload}, w)
			})
			f.pausesAutomation(t)
			both.Wait()
			require.Empty(t, w.rejections())
			f.endsTheStop(t)
			f.awaitTexts(t, "own: go on")
			f.quiet(t)
			assert.Equal(t, runWorking, f.run(t).Status)
			assert.False(t, f.run(t).ReleasedAt.Valid)
			assert.True(t, f.svc.Agents.HasAgent("own"), "the program that got the message runs")
		})
	}
}

// An input is on its way at the Stop. The program takes it, and it is gone before the queue stored the acceptance. This
// turn has no program that can end it, so the end of the run does.
func TestRunEnd_AnInputThatTheOldProgramTook(t *testing.T) {
	t.Parallel()
	for name, reports := range map[string]bool{"the program reports its turn": true, "the program reports no turn": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEngineFixture(t)
			sink := f.sink(t, "own")
			onItsWay := make(chan struct{})
			f.mu.Lock()
			f.refuseInput = func() error { // It refuses nothing.
				close(onItsWay)
				testutil.RequireEventually(t, func() bool { return !f.svc.Agents.HasAgent("own") }, "the program is gone")
				if reports {
					f.reportTurn(sink, true)
				}
				return nil
			}
			f.mu.Unlock()
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "on-its-way", "work")))
			testutil.Receive(t, onItsWay, "the input is on its way")
			require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
			f.stopped(t)
			assert.False(t, f.queue(t, "own").ActiveTurn)
			f.requireClosed(t)

			f.continueRun(t, "go on")
			f.awaitTexts(t, "own: go on")
		})
	}
}

// A program that hangs takes no interrupt: the call waits behind a full pipe until the stop closes the pipe. The program
// stops nevertheless after its minute.
func TestRunEnd_AnInterruptThatDoesNotReturn(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	stopped := make(chan struct{})
	f.mu.Lock()
	f.onInterrupt = func(string) { <-stopped }
	f.mu.Unlock()
	f.set(&f.onStop, func() { close(stopped) })
	f.passInMinutes(t, testRunLimit)
	require.Equal(t, runStopped, f.run(t).Status)
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the interrupt")
	assert.True(t, f.svc.Agents.HasAgent("own"), "the turn has a minute")
	f.passTurnEndLimit(t)
	f.stopped(t)
	f.requireClosed(t)
}

// The program ends by itself right after its handshake, before the start returns.
func TestRunEnd_ACrashAtTheEndOfAStart(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.hears(t, "own", "work")
	f.turn(t, "own", false)
	f.svc.Agents.StopAndWaitAgent("own")
	f.quiet(t)
	start := f.svc.startAgentFn
	f.svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		settings, err := start(ctx, opts, sink)
		f.crash(t, opts.AgentID)
		return settings, err
	}
	require.NoError(t, f.svc.ensureAgentRunning("own", resumeStoredSession, interactiveStart))
	f.stopped(t)
	run := f.run(t)
	assert.Equal(t, runFailed, run.Status)
	assert.Equal(t, "The program of the agent ended.", run.Failure)
	assert.Equal(t, new(alertFailed), run.Alert)
}

// A run in a paused Automation closes at its finish. An input that no queue delivers does not hold it, and one that a queue
// will deliver keeps it, also when it came in the moment of the end and is for later.
func TestRunEnd_AFinishAndTheInputsOfItsQueues(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		sends  func(*testing.T, *engineFixture)
		closes bool
	}{
		"for later, to own":    {func(t *testing.T, f *engineFixture) { f.scheduled(t, agentTabCaller("ordinary"), "own", "in") }, false},
		"for later, to helper": {func(t *testing.T, f *engineFixture) { f.scheduled(t, agentTabCaller("ordinary"), "helper", "in") }, false},
		"to a helper whose queue is paused": {func(t *testing.T, f *engineFixture) {
			_, err := f.svc.InputQueue.SetPaused(t.Context(), "helper", true)
			require.NoError(t, err)
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "in", "wait")))
		}, true},
		"that failed": {func(t *testing.T, f *engineFixture) {
			f.exec(t, `INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, idempotency_key, state, error) VALUES ('in', 'own', 1, ?, 'failed', 'key', ?, 'refused')`,
				leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			option, between := justBefore("ListAgentIDsOfRun")
			f := newEngineFixture(t, option)
			f.turn(t, "own", true)
			f.pausesAutomation(t)
			f.turn(t, "own", false)
			sends := func() { tc.sends(t, f) }
			between.Store(&sends)
			f.pass(t, 11*time.Second)
			require.Nil(t, between.Load(), "the engine decided to end the run")
			f.stopped(t)
			f.pass(t, time.Minute)
			f.pass(t, 11*time.Second)
			f.stopped(t)
			if !tc.closes {
				assert.Equal(t, runWorking, f.run(t).Status, "the message waits")
				return
			}
			assert.Equal(t, runFinished, f.run(t).Status)
			f.requireClosed(t)
		})
	}
}

// An input that keeps the run is no fault of a look. A decision about a new run looks at the older ones, and it goes on.
func TestRunEnd_ALookThatMeetsAMessage(t *testing.T) {
	t.Parallel()
	option, between := justBefore("ListAgentIDsOfRun")
	f := newEngineFixture(t, option)
	f.turn(t, "own", true)
	f.passInMinutes(t, testRunLimit-time.Second)
	sends := func() { require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on"))) }
	between.Store(&sends)
	f.clock.jump(time.Second)
	require.NoError(t, f.engine().underLock(func() ([]func(), error) { return f.engine().lookLocked(t.Context(), "run-own", false) }))
	require.Nil(t, between.Load())
	f.requireStatus(t, runWorking, "the run has an input of the user")
}

// The sign-in of the program expired, so a message of the user fails. The user signs in and writes again, but the queue
// delivers nothing behind the first message. The run fails again with this reason, so the user hears of it, and its check
// goes on. A retry of the first message lets both arrive.
func TestRunEnd_AMessageBehindOneThatFailed(t *testing.T) {
	t.Parallel()
	f := newEventsFixture(t, scratchSpec(checkEvent("check", 5*time.Minute)))
	f.checkGives(1, "a problem")
	f.lookAt(t, "check", "08:05:00")
	f.at(t, "08:05:00")
	run := f.finishes(t)
	f.refuseInput = func() error { return errors.New("not signed in") }
	for _, message := range []string{"look at the logs", "try again"} {
		require.Empty(t, f.send(t, userCaller(), messageTo(run.AgentID, strings.ReplaceAll(message, " ", "-"), message)))
		testutil.RequireEventually(t, func() bool { return f.newest(t).Status == runFailed }, "nothing of %q arrives", message)
		require.NoError(t, f.engine().stops.wait(testutil.DeadlineContext(t), run.ID))
		f.quiet(t)
		assert.Contains(t, f.newest(t).Failure, "not signed in")
		alerts := f.alerts(t)
		require.Len(t, alerts, 1)
		assert.Equal(t, alertFailed, alerts[0].GetKind())
		assert.Equal(t, []string{run.AgentID}, alerts[0].GetAgentIds())
		assert.Equal(t, attentionIsEmpty, openEntry(t, f.svc, run.AgentID), "one failure has one entry, and it stands at the Automation")
		if message == "look at the logs" {
			f.clock.jump(time.Second)
		}
	}
	assert.Equal(t, []string{"look-at-the-logs", "try-again"}, f.inputIDs(t, run.AgentID))

	require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure,
		&leapmuxv1.RetryQueuedAgentInputRequest{AgentId: run.AgentID, InputId: "look-at-the-logs"}))
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), run.AgentID+": look at the logs") }, "the first message arrives")
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), run.AgentID))
	f.turn(t, run.AgentID, false)
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), run.AgentID+": try again") }, "and the second one")
	assert.Empty(t, f.alerts(t))
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), run.AgentID))
	f.finishes(t)
	f.passes(t, 31*time.Minute)
	f.works(t)
	assert.Len(t, f.lines(t), 2, "the check starts the next run")
}

// The turn of an ended run ends by itself while its interrupt is still on its way, and the user continues the run at once.
// The late interrupt must not reach the new turn.
func TestRunEnd_ALateInterrupt(t *testing.T) {
	t.Parallel()
	option, before := justBefore("CanWatchAgentHistory")
	f := newEngineFixture(t, option)
	f.reportsTurns = true
	f.turn(t, "own", true)
	f.quiet(t)
	late := func() {
		f.turn(t, "own", false)
		testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "own: go on") }, "the new program has the message")
	}
	before.Store(&late)
	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
	f.continueRun(t, "go on")
	f.awaitTexts(t, "own: go on")
	f.stopped(t)
	assert.Never(t, func() bool { return len(f.interruptions()) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
	assert.Equal(t, runWorking, f.run(t).Status)
	assert.False(t, f.queue(t, "own").Paused)
}

// A /clear or /compact command queued by an agent of the run is dropped when the run ends,
// while one queued by the user or an outside agent stays.
func TestRunEnd_RemovesOnlyRunOwnClearAndCompactCommands(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	f.turn(t, "own", true)
	f.turnsEndAtTheInterrupt(t)

	enqueueCmd := func(caller channel.Caller, id string, kind leapmuxv1.AgentInputKind, text string) {
		t.Helper()
		require.Empty(t, f.send(t, caller, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: "own", InputId: id, Kind: kind, Text: text,
		}))
	}
	enqueueCmd(agentTabCaller("own"), "run-clear", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear")
	enqueueCmd(tabCaller("helper", claudeAgent("helper"), claudeAgent("own")), "helper-compact", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT, "/compact")
	enqueueCmd(userCaller(), "user-clear", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, "/clear")
	enqueueCmd(agentTabCaller("ordinary"), "other-agent-compact", leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT, "/compact")

	require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
	f.stopped(t)

	assert.Equal(t, []string{"other-agent-compact", "user-clear"}, f.inputIDs(t, "own"))
}
