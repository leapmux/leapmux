package service

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

// restart stops the Worker, and starts another one with the same database. between changes the database while no Worker
// runs. The new Worker decided about the runs, and it started nothing yet.
func (f *engineFixture) restart(t *testing.T, path string, between func(*engineFixture)) *engineFixture {
	t.Helper()
	if f.engine().ctx.Err() == nil { // A test can stop the engine before.
		f.quiet(t)
	}
	f.svc.Shutdown()
	next := engineFixtureOf(t, newRunWorker(t, withDatabasePath(path), withClock(f.clock)), f.clock)
	if between != nil {
		between(next)
	}
	next.svc.RestoreState()
	next.svc.DecideRunsAfterRestart(t.Context())
	return next
}

// goesOn lets the restarted Worker look at its runs, and starts the programs and the queues that may start.
func (f *engineFixture) goesOn(t *testing.T) {
	t.Helper()
	require.NoError(t, f.engine().watchRuns(t.Context()))
	runSweep(t, f.svc)
	f.settle(t)
	f.quiet(t)
}

func (f *engineFixture) firstInput(t *testing.T, state leapmuxv1.AgentInputState) {
	t.Helper()
	f.exec(t, `INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, idempotency_key, state) VALUES ('input-own', 'own', 100, ?, 'Work.', 'key', ?)`,
		leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION, state)
}

// The table "The first input" of the runs after a restart of the Worker.
func TestRestart_TheFirstInputDecides(t *testing.T) {
	t.Parallel()
	const (
		queued      = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED
		dispatching = leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING
	)
	starts := func(f *engineFixture) { f.exec(t, `UPDATE automation_runs SET status = 1 WHERE agent_id = 'own'`) }
	for name, tc := range map[string]struct {
		before  func(*testing.T, *engineFixture)
		between func(*testing.T, *engineFixture)
		status  leapmuxv1.AutomationRunStatus
		goesOn  bool
		alert   bool
	}{
		"it does not exist": {
			before: func(_ *testing.T, f *engineFixture) { starts(f) },
			status: runStarting, goesOn: true,
		},
		"it still waits": {
			before:  func(_ *testing.T, f *engineFixture) { starts(f) },
			between: func(t *testing.T, f *engineFixture) { f.firstInput(t, queued) },
			status:  runStarting, goesOn: true,
		},
		"it was on its way": {
			before:  func(_ *testing.T, f *engineFixture) { starts(f) },
			between: func(t *testing.T, f *engineFixture) { f.firstInput(t, dispatching) },
			status:  runInterrupted, alert: true,
		},
		"the agent took it, and its turn ran": {
			before: func(t *testing.T, f *engineFixture) { f.hears(t, "own", "work") },
			status: runInterrupted, alert: true,
		},
		"the agent took it, and only a task in the background ran": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.startsTask(t, "own")
			},
			status: runInterrupted, alert: true,
		},
		"the agent took it, and only a task of a helper ran": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.startsTask(t, "helper")
			},
			status: runInterrupted, alert: true,
		},
		"the agent took it, and only the turn of a helper ran": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.hears(t, "helper", "help")
			},
			status: runInterrupted, alert: true,
		},
		"the agent took it, and a message for later waits": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.scheduled(t, agentTabCaller("own"), "own", "later")
			},
			status: runWorking, goesOn: true,
		},
		"the agent took it, and a message for its helper waits": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.scheduled(t, agentTabCaller("own"), "helper", "later")
			},
			status: runWorking, goesOn: true,
		},
		"the agent took it, and nothing worked or waited": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
			},
			status: runFinished,
		},
		"the agent took it, its turn ended, and its helper crashed before": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.turn(t, "own", false)
				f.crash(t, "helper")
				testutil.RequireEventually(t, func() bool { return f.queue(t, "helper").Paused }, "the exit pauses the queue")
			},
			status: runFinished,
		},
		"the agent took it, and its turn failed": {
			before: func(t *testing.T, f *engineFixture) {
				f.hears(t, "own", "work")
				f.endsTurnOf(t, "own", turnFailed)
			},
			status: runFailed, alert: true,
		},
		"the user continued the run, and a message waits": {
			before: func(t *testing.T, f *engineFixture) {
				f.scheduled(t, userCaller(), "own", "later")
			},
			status: runWorking, goesOn: true,
		},
		"the user continued the run, and nothing waited": {
			between: func(t *testing.T, f *engineFixture) {
				f.exec(t, `UPDATE automation_runs SET user_input_at = started_at WHERE agent_id = 'own'`)
			},
			status: runFinished,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "worker.db")
			f := newEngineFixture(t, withDatabasePath(path))
			if tc.before != nil {
				tc.before(t, f)
			}
			next := f.restart(t, path, func(next *engineFixture) {
				if tc.between != nil {
					tc.between(t, next)
				}
			})
			run := next.run(t)
			require.Equal(t, tc.status, run.Status)
			assert.Equal(t, tc.goesOn, !run.ReleasedAt.Valid)
			assert.Equal(t, tc.alert, run.Alert != nil)
			assert.Equal(t, tc.alert, run.Failure != "")
			assert.Empty(t, next.starts(), "the decision starts nothing")
			if tc.goesOn {
				assert.False(t, run.EndedAt.Valid)
				assert.False(t, next.queue(t, "own").Paused)
				next.goesOn(t)
				assert.Contains(t, next.starts(), "own session-own")
				if tc.status == runWorking {
					deadline, limited := next.limitDeadline(t)
					if run.UserInputAt.Valid {
						assert.False(t, limited)
					} else {
						assert.Equal(t, testRunLimit, deadline, "the time limit starts again")
					}
				}
				return
			}
			assert.Equal(t, 30*time.Minute, next.nextLook(t, "event-own"))
			assert.Equal(t, pausedByRunEnd, next.queue(t, "own").PauseReason)
			assert.Equal(t, pausedByRunEnd, next.queue(t, "helper").PauseReason)
			assert.Empty(t, next.inputIDs(t, "own"))
			next.goesOn(t)
			assert.Equal(t, []string{"ordinary session-ordinary"}, next.starts(), "no program of an ended run starts")
			assert.Equal(t, tc.status, next.run(t).Status)
		})
	}
}

// A message for later survives the restart. The run ends after its turn, and the instruction does not come again.
func TestRestart_AMessageForLaterArrives(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEngineFixture(t, withDatabasePath(path))
	f.hears(t, "own", "work")
	f.turn(t, "own", false)
	f.scheduled(t, agentTabCaller("own"), "own", "later")
	next := f.restart(t, path, nil)
	next.goesOn(t)
	next.pass(t, 11*time.Second)
	next.requireStatus(t, runWorking, "the message waits")
	next.clock.advanceInSteps(t, time.Hour)
	next.awaitTexts(t, "own: later")
	require.NoError(t, next.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), "own"))
	next.turn(t, "own", false)
	next.pass(t, 11*time.Second)
	next.requireStatus(t, runFinished, "its turn is over")
	assert.False(t, next.run(t).ReleasedAt.Valid)
}

// A run that ended with an open program keeps its state, and its queues get the pause.
func TestRestart_AFinishedRun(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEngineFixture(t, withDatabasePath(path))
	f.pass(t, 11*time.Second)
	before := f.run(t)
	require.Equal(t, runFinished, before.Status)
	next := f.restart(t, path, nil)
	run := next.run(t)
	assert.Equal(t, runFinished, run.Status)
	assert.Equal(t, before.EndedAt, run.EndedAt)
	assert.Nil(t, run.Alert)
	assert.True(t, run.ReleasedAt.Valid)
	assert.Equal(t, pausedByRunEnd, next.queue(t, "own").PauseReason)
	assert.Equal(t, pausedByRunEnd, next.queue(t, "helper").PauseReason)
	next.goesOn(t)
	assert.Equal(t, []string{"ordinary session-ordinary"}, next.starts())

	require.Empty(t, next.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
	next.settle(t)
	assert.Empty(t, next.texts(), "a message of an agent waits behind the pause")
	next.continueRun(t, "go on")
	next.awaitTexts(t, "own: for later")
}

// The Worker stops while the programs of an ended run stop. The next one has the end and its entry, and nothing of the
// run is left in a queue.
func TestRestart_InTheMiddleOfAnEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		end    func(*testing.T, *engineFixture)
		status leapmuxv1.AutomationRunStatus
		alert  bool
	}{
		"for Stop":           {func(t *testing.T, f *engineFixture) { require.NoError(t, f.engine().stopRun(t.Context(), "run-own")) }, runStopped, false},
		"for the time limit": {func(t *testing.T, f *engineFixture) { f.passInMinutes(t, testRunLimit) }, runStopped, true},
		"for a failure": {func(t *testing.T, f *engineFixture) {
			f.pausedWith(t, "own", leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_DELIVERY_FAILED, "refused")
		}, runFailed, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "worker.db")
			f := newEngineFixture(t, withDatabasePath(path))
			f.turn(t, "own", true)
			f.turn(t, "helper", true)
			tc.end(t, f)
			testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the turn gets its minute")
			// The programs plan retries before they are gone, and the Worker does not reach its last step.
			next := f.restart(t, path, func(next *engineFixture) {
				next.exec(t, `UPDATE agent_input_queue_state SET pause_reason = NULL, pause_owner = NULL WHERE agent_id = 'helper'`)
				next.firstInput(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING)
				next.exec(t, `INSERT INTO agent_input_queue_items (id, agent_id, order_index, kind, text, idempotency_key, scheduled_at) VALUES ('retry', 'helper', 1, ?, 'Retry.', 'key', '2030-01-01T00:00:00.000Z')`,
					leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_USAGE_LIMIT)
			})
			run := next.run(t)
			assert.Equal(t, tc.status, run.Status)
			assert.Equal(t, tc.alert, run.Alert != nil)
			assert.True(t, run.ReleasedAt.Valid)
			for _, agentID := range []string{"own", "helper"} {
				queue := next.queue(t, agentID)
				assert.Equal(t, pausedByRunEnd, queue.PauseReason, agentID)
				assert.NotContains(t, inputKinds(queue), leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION)
				assert.False(t, slices.ContainsFunc(queue.Items, func(item inputqueue.SnapshotItem) bool { return inputqueue.IsAutoRetryKind(item.Kind) }))
			}
			next.goesOn(t)
			assert.Equal(t, []string{"ordinary session-ordinary"}, next.starts())
		})
	}
}

// The stop of the Worker came before the last step of an end. One thing is left: the pause of the helper, or an input of the
// run behind the pause.
func TestRestart_OneThingIsLeftOfAnEnd(t *testing.T) {
	t.Parallel()
	for name, leaves := range map[string]func(*testing.T, *engineFixture){
		"the pause of the helper": func(t *testing.T, next *engineFixture) {
			next.exec(t, `UPDATE agent_input_queue_state SET pause_reason = NULL, pause_owner = NULL WHERE agent_id = 'helper'`)
		},
		"the first input": func(t *testing.T, next *engineFixture) {
			next.firstInput(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_DISPATCHING)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "worker.db")
			f := newEngineFixture(t, withDatabasePath(path))
			require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
			f.stopped(t)
			next := f.restart(t, path, func(next *engineFixture) { leaves(t, next) })
			for _, agentID := range []string{"own", "helper"} {
				assert.Equal(t, pausedByRunEnd, next.queue(t, agentID).PauseReason, agentID)
				assert.Empty(t, next.inputIDs(t, agentID), agentID)
			}
			assert.False(t, next.queue(t, "ordinary").Paused, "an agent without a run")
		})
	}
}

// A fault of one run leaves it as it is, and the other runs get their decision.
func TestRestart_AFaultOfOneRun(t *testing.T) {
	t.Parallel()
	f := engineFixtureOf(t, newRunFixture(t), newJumpingClock(t))
	seedAutomationRun(t, f.svc, "ordinary", runEndedOpen)
	setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
	f.exec(t, `CREATE TRIGGER refuses BEFORE UPDATE OF status ON automation_runs WHEN NEW.agent_id = 'own' BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
	require.ErrorContains(t, f.engine().decideAfterRestart(t.Context()), "the disk is full")
	assert.Equal(t, runWorking, f.run(t).Status)
	other, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-ordinary")
	require.NoError(t, err)
	assert.True(t, other.ReleasedAt.Valid)
}

// The user continued an ended run, and the Worker stops before the old programs are gone. The run goes on, and the message
// arrives, also when an old program had a task in the background.
func TestRestart_KeepsTheMessageThatContinuedTheRun(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*testing.T, *engineFixture){
		"after Stop":        func(t *testing.T, f *engineFixture) { require.NoError(t, f.engine().stopRun(t.Context(), "run-own")) },
		"at the time limit": func(t *testing.T, f *engineFixture) { f.passInMinutes(t, testRunLimit) },
	} {
		for _, agentID := range []string{"own", "helper"} {
			t.Run(name+", to "+agentID, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), "worker.db")
				f := newEngineFixture(t, withDatabasePath(path))
				f.hears(t, "own", "work")
				f.turn(t, "own", true)
				f.startsTask(t, "helper")
				end(t, f)
				testutil.RequireEventually(t, func() bool { return slices.Contains(f.interruptions(), "own") }, "the turn gets its minute")
				require.Empty(t, f.send(t, userCaller(), messageTo(agentID, "in", "go on")))
				require.Equal(t, runWorking, f.run(t).Status)
				require.Equal(t, []string{"in"}, f.inputIDs(t, agentID))

				next := f.restart(t, path, nil)
				run := next.run(t)
				assert.Equal(t, runWorking, run.Status)
				assert.False(t, run.ReleasedAt.Valid)
				assert.Nil(t, run.Alert)
				next.goesOn(t)
				next.awaitTexts(t, agentID+": go on")
			})
		}
	}
}

// The user continued an ended run, and the Worker stops between the release of its two queues. The helper is free already,
// and it worked for the message of the user, so the run was interrupted. The own agent worked only before the end.
func TestRestart_BetweenTheReleaseOfTwoQueues(t *testing.T) {
	t.Parallel()
	for name, works := range map[string]bool{"the free agent works": true, "it does nothing": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "worker.db")
			f := newEngineFixture(t, withDatabasePath(path))
			setAutomationRun(t, f.svc, "own", runWorks+`, `+runHasUserInput)
			next := f.restart(t, path, func(next *engineFixture) {
				next.exec(t, `UPDATE agent_input_queue_state SET active_turn = 1, pause_reason = ?, pause_owner = ? WHERE agent_id = 'own'`,
					pausedByRunEnd, leapmuxv1.AgentInputQueuePauseOwner_AGENT_INPUT_QUEUE_PAUSE_OWNER_RUN_ENDED)
				if works {
					next.exec(t, `UPDATE agent_input_queue_state SET active_turn = 1 WHERE agent_id = 'helper'`)
				}
			})
			run := next.run(t)
			if works {
				assert.Equal(t, runInterrupted, run.Status)
				assert.NotNil(t, run.Alert)
				return
			}
			assert.Equal(t, runWorking, run.Status)
			next.goesOn(t)
			assert.False(t, next.queue(t, "own").Paused)
		})
	}
}

// The user writes to a finished run with an open program, and the Worker stops before the engine looked at the run. The
// turn of this message was interrupted, so the user hears of it.
func TestRestart_AMessageToAFinishedRun(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEngineFixture(t, withDatabasePath(path))
	f.pass(t, 11*time.Second)
	f.requireStatus(t, runFinished, "nothing works")
	f.engine().stop() // It looks at nothing any more.
	before := f.changes.Load()
	f.continueRun(t, "go on")
	assert.Greater(t, f.changes.Load(), before, "the app hears that the run works again")
	f.awaitTexts(t, "own: go on")
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), "own"))
	next := f.restart(t, path, nil)
	run := next.run(t)
	assert.Equal(t, runInterrupted, run.Status)
	assert.NotNil(t, run.Alert)
}

// The machine stops, and it ends the Worker and each program at the same moment. So a program can end by itself while the
// Worker stops, and the engine does not store this any more. The turn never ended, so the run is not finished. Nobody can
// tell it from a crash of the program afterwards, so the run was interrupted.
func TestRestart_TheProgramEndedWithTheWorker(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEngineFixture(t, withDatabasePath(path))
	f.hears(t, "own", "work")
	f.turn(t, "own", true)
	f.quiet(t)
	f.engine().stop()
	f.crash(t, "own")
	testutil.RequireEventually(t, func() bool { return f.queue(t, "own").Paused }, "the exit pauses the queue")
	next := f.restart(t, path, nil)
	run := next.run(t)
	assert.Equal(t, runInterrupted, run.Status)
	assert.Equal(t, "LeapMux restarted while the agent worked.", run.Failure)
	assert.NotNil(t, run.Alert)
	assert.True(t, run.ReleasedAt.Valid)
}

// The machine stops during the run of three days. No run of the Automation failed, so it does not pause.
func TestRestart_TheMachineStopsInThreeRuns(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEventsFixture(t, scratchSpec(timeEvent("time", "daily 09:00")), withDatabasePath(path))
	for _, day := range []string{"28", "29", "30"} {
		f.at(t, day+" 09:00:00")
		run := f.works(t)
		f.engine().notes.mu.Lock()
		f.engine().notes.isOpen = false // The Worker stops before the engine reads the note about the exit.
		f.engine().notes.mu.Unlock()
		f.crash(t, run.AgentID)
		testutil.RequireEventually(t, func() bool { return f.queue(t, run.AgentID).Paused }, "the exit pauses the queue")
		f.svc.Shutdown()
		next := f.restartWorker(t, path)
		next.svc.DataDir, next.svc.HomeDir = f.svc.DataDir, f.svc.HomeDir
		f = next
		assert.Equal(t, runInterrupted, f.newest(t).Status)
		assert.NotNil(t, f.newest(t).Alert, "the user hears of each one")
	}
	assert.Nil(t, f.automation(t).PauseReason)
}

// description is a text that only a failed check needs.
type description func() string

func (d description) String() string { return d() }

// Random steps of the user, of agents, and of the programs, with a stop of the Worker at a random moment, and that several
// times. The last message of the user arrives once, or the user hears of the run. The seeds are fixed, so each sequence
// comes again. The larger ones found a fault once.
//
// In the second half, the sign-in of the program expires again and again, so it refuses about each third message of the
// user. In both, the run ends once every turn ended: nothing waits for ever.
func TestRestart_RandomSteps(t *testing.T) {
	t.Parallel()
	for _, seed := range []uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 20, 22, 26, 29, 32, 36, 43, 2089} {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) { randomSteps(t, seed, false) })
	}
	for seed := range uint64(16) {
		t.Run(fmt.Sprintf("%d, with messages that fail", seed), func(t *testing.T) { randomSteps(t, seed, true) })
	}
}

func randomSteps(t *testing.T, seed uint64, signInExpires bool) {
	t.Helper()
	t.Parallel()
	random := rand.New(rand.NewPCG(seed, 1))
	signIn := rand.New(rand.NewPCG(seed, 2)) // Its own numbers, so the steps of a seed stay the same.
	path := filepath.Join(t.TempDir(), "worker.db")
	f := newEngineFixture(t, withDatabasePath(path))
	f.reportsTurns = true
	var steps, earlier []string // earlier has the texts of the programs of the Workers before.
	var last string             // The last message of the user after which the user stopped nothing.
	texts := func() []string { return append(slices.Clone(earlier), f.texts()...) }
	turnsEnd := func() {
		for _, agentID := range []string{"own", "helper"} {
			if root, ok := f.svc.Output.rootSinks.Load(agentID); ok && f.svc.Agents.HasAgent(agentID) && (f.svc.Output.TurnActive(agentID) || f.queue(t, agentID).ActiveTurn) {
				f.reportTurn(root.(*agentOutputSink), false)
			}
		}
	}
	for life := range 2 + random.IntN(3) {
		for step := range random.IntN(7) {
			agentID := []string{"own", "own", "helper"}[random.IntN(3)]
			text := fmt.Sprintf("message-%d-%d", life, step)
			switch random.IntN(8) {
			case 0, 1:
				steps = append(steps, "the user writes "+text+" to "+agentID)
				if signInExpires && signIn.IntN(3) == 0 {
					steps = append(steps, "   and the program refuses the next input")
					f.mu.Lock()
					f.refuseInput = func() error { return errors.New("not signed in") }
					f.mu.Unlock()
				}
				require.Empty(t, f.send(t, userCaller(), messageTo(agentID, text, text)))
				last = agentID + ": " + text
			case 2:
				steps = append(steps, "an agent writes "+text+" to "+agentID)
				require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo(agentID, text, text)))
			case 3:
				steps = append(steps, "Stop")
				require.NoError(t, f.engine().stopRun(t.Context(), "run-own"))
				last = ""
			case 4:
				steps = append(steps, "the turns end")
				turnsEnd()
			case 5:
				steps = append(steps, "11 seconds pass")
				f.clock.jump(11 * time.Second)
				f.engine().handleDue()
			case 6:
				steps = append(steps, "the old programs are gone")
				f.passTurnEndLimit(t)
			case 7:
				if f.svc.Agents.HasAgent("own") {
					steps = append(steps, "the program of own crashes")
					f.beginCrash("own") // A new program can start at once, so nobody waits for the end.
					last = ""           // The run fails, and the user hears of it.
				}
			}
			if random.IntN(2) == 0 {
				f.quiet(t)
			}
		}
		steps = append(steps, "the Worker restarts")
		before := f
		f = f.restart(t, path, nil)
		earlier = append(earlier, before.texts()...)
		f.reportsTurns = true
		if f.run(t).Alert != nil {
			last = ""
		}
		f.goesOn(t)
	}
	describe := func() string {
		run := f.run(t)
		queue := func(agentID string) string {
			q := f.queue(t, agentID)
			return fmt.Sprintf("%s: %v %+v", agentID, q.PauseReason, q.Items)
		}
		return fmt.Sprintf("%s\nstatus %v, closed %v, alert %v\n%s\n%s\ntexts %v", strings.Join(steps, "\n"),
			run.Status, run.ReleasedAt.Valid, run.Alert != nil, queue("own"), queue("helper"), texts())
	}
	// A stop can meet a message on its way, or the program refuses it. Then this message and each one behind it wait for
	// the user, and the tab of the agent shows the error.
	waitsWithError := func() bool {
		agentID, _, _ := strings.Cut(last, ":")
		return slices.ContainsFunc(f.queue(t, agentID).Items, func(item inputqueue.SnapshotItem) bool { return item.Error != "" })
	}
	f.passTurnEndLimit(t)
	testutil.RequireEventually(t, func() bool {
		turnsEnd()
		return last == "" || f.run(t).Alert != nil || slices.Contains(texts(), last) || waitsWithError()
	}, "the last message of the user does not arrive: %s", description(describe))
	counts := map[string]int{}
	for _, text := range texts() {
		counts[text]++
		assert.Equal(t, 1, counts[text], "%s arrived again\n%s", text, describe())
	}
	testutil.RequireEventually(t, func() bool {
		turnsEnd()
		f.clock.jump(settleTime)
		f.engine().handleDue()
		return f.run(t).EndedAt.Valid
	}, "nothing works, and the run does not end: %s", description(describe))
}

// The Worker stops in the moment in which the queue starts the program for an input. Nothing failed, so the queue gets no
// pause, and the next Worker delivers the input: to an agent of a run, to its helper, and to each other agent.
func TestRestart_AnInputThatTheShutdownRefused(t *testing.T) {
	t.Parallel()
	for _, agentID := range []string{"own", "helper", "ordinary"} {
		t.Run(agentID, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "worker.db")
			f := newEngineFixture(t, withDatabasePath(path))
			f.hears(t, "own", "work")
			f.turn(t, "own", false)
			f.svc.Agents.StopAndWaitAgent(agentID)
			f.quiet(t)
			f.svc.shuttingDown.Store(true)
			require.Empty(t, f.send(t, userCaller(), messageTo(agentID, "in", "go on")))
			require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), agentID))
			assert.False(t, f.queue(t, agentID).Paused)
			f.svc.shuttingDown.Store(false) // Shutdown sets it itself.

			next := f.restart(t, path, nil)
			if agentID != "ordinary" {
				assert.Equal(t, runWorking, next.run(t).Status)
			}
			assert.Nil(t, next.run(t).Alert)
			next.goesOn(t)
			next.awaitTexts(t, agentID+": go on")
		})
	}
}
