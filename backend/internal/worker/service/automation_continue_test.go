package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/inputwait"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"google.golang.org/protobuf/proto"
)

const pausedByRunEnd = leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_RUN_ENDED

// runFixture is a Worker with a run whose own agent "own" opened the agent "helper". "ordinary" belongs to no run.
type runFixture struct {
	svc *Service
	d   testRPCDispatcher

	mu sync.Mutex
	// started has each start of a program, with the session that it resumes.
	started []string
	// trusts has the trust of the folder of each start.
	trusts []*agent.RunTrust
	// sent has each text that a program got.
	sent []string
	// published has each status of "own" that the browsers got.
	published []leapmuxv1.AgentStatus
	// onStop and duringStart run once, at the next stop of a program, and inside the next start of one.
	onStop, duringStart func()
	// interrupted has each agent whose turn got an interrupt. onInterrupt runs for each of them.
	interrupted []string
	onInterrupt func(agentID string)
	// programs has the running program of each agent.
	programs map[string]*listeningAgent
	// startFails is the error of each start, or nil.
	startFails error
	// refuseInput takes the next input in place of the program, and returns why the program did not take it.
	refuseInput func() error
	// inputs counts the inputs, so each one gets its own native ID.
	inputs int
	// turnSeq orders the turn states of the programs.
	turnSeq uint64
	// reportsTurns: a program reports its turn when it takes an input, as each real one does.
	reportsTurns bool
}

// listeningAgent is a program that takes each input.
type listeningAgent struct {
	*agenttest.RunningAgent
	id   string
	f    *runFixture
	sink agent.ProviderServices
	// crashed says that the program ended by itself.
	crashed atomic.Bool
}

func (a *listeningAgent) IsStopped() bool { return !a.crashed.Load() && a.RunningAgent.IsStopped() }

func (a *listeningAgent) SendInput(input agent.Input) (agent.InputDelivery, error) {
	if refuses := a.f.takeRefusal(); refuses != nil {
		return agent.InputDelivery{}, refuses()
	}
	a.f.mu.Lock()
	a.f.sent = append(a.f.sent, a.id+": "+input.Text)
	a.f.inputs++
	a.f.turnSeq++
	receipt := agent.NativeInputReceipt{SessionID: "session-" + a.id, InputID: fmt.Sprintf("native-%d", a.f.inputs)}
	reports, seq := a.f.reportsTurns, a.f.turnSeq
	a.f.mu.Unlock()
	if reports && !a.crashed.Load() && !a.RunningAgent.IsStopped() { // A program that ended reports nothing.
		a.sink.SetTurnState(agent.TurnState{Active: true}, seq)
	}
	return agent.InputStartedTurn.WithReceipt(receipt, nil)
}

func (a *listeningAgent) Interrupt(agent.StopContext) error {
	a.f.mu.Lock()
	a.f.interrupted = append(a.f.interrupted, a.id)
	onInterrupt := a.f.onInterrupt
	a.f.mu.Unlock()
	if onInterrupt != nil {
		onInterrupt(a.id)
	}
	return nil
}

func (a *listeningAgent) SendInputForSession(_ string, input agent.Input) (agent.InputDelivery, error) {
	return a.SendInput(input)
}

func (a *listeningAgent) Stop() {
	a.f.take(&a.f.onStop)()
	a.RunningAgent.Stop()
}

func (f *runFixture) takeRefusal() func() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	refuses := f.refuseInput
	f.refuseInput = nil
	return refuses
}

// beginCrash ends the program of an agent as if it ended by itself.
func (f *runFixture) beginCrash(agentID string) {
	f.mu.Lock()
	program := f.programs[agentID]
	f.mu.Unlock()
	program.crashed.Store(true)
	program.RunningAgent.Stop()
}

// crash is beginCrash, and it waits until the program is gone.
func (f *runFixture) crash(t *testing.T, agentID string) {
	t.Helper()
	f.beginCrash(agentID)
	testutil.RequireEventually(t, func() bool { return !f.svc.Agents.HasAgent(agentID) }, "the program of %s is gone", agentID)
}

// take returns the function that hook holds, and empties it.
func (f *runFixture) take(hook *func()) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn := *hook
	*hook = nil
	if fn == nil {
		return func() {}
	}
	return fn
}

func (f *runFixture) set(hook *func(), fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*hook = fn
}

func (f *runFixture) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

func (f *runFixture) statuses() []leapmuxv1.AgentStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.published)
}

func (f *runFixture) starts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.started)
}

func newRunFixture(t *testing.T, opts ...setupOption) *runFixture {
	t.Helper()
	f := newRunWorker(t, opts...)
	seedAgentOpenedBy(t, f.svc, "own")
	seedAgentOpenedBy(t, f.svc, "helper", "own")
	seedAgentOpenedBy(t, f.svc, "ordinary")
	seedAutomationRun(t, f.svc, "own", runWorks)
	return f
}

// newRunWorker is a Worker whose programs take each input. It has no agent and no run.
func newRunWorker(t *testing.T, opts ...setupOption) *runFixture {
	t.Helper()
	svc, d, _ := setupTestService(t, opts...)
	f := &runFixture{svc: svc, d: d}
	record := svc.Watchers.recordAgentFact
	svc.Watchers.recordAgentFact = func(id string, fact semanticevents.AgentFactInput) {
		record(id, fact)
		if id == "own" && fact.Status != nil {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.published = append(f.published, fact.Status.Status)
		}
	}
	svc.Agents.SetOnExit(svc.HandleAgentProcessExit)
	start := func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		f.mu.Lock()
		f.started = append(f.started, opts.AgentID+" "+opts.Session.ResumeID())
		f.trusts = append(f.trusts, opts.RunTrust)
		fails := f.startFails
		f.mu.Unlock()
		f.take(&f.duringStart)()
		if fails != nil {
			return nil, fails
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(_ context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			if opts.ResumeOutput != nil {
				if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: opts.Session.ResumeID(), ObservedID: opts.Session.ResumeID()}); err != nil {
					return nil, err
				}
			}
			program := &listeningAgent{RunningAgent: agenttest.NewRunningAgent(opts.AgentID), id: opts.AgentID, f: f, sink: sink}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.programs == nil {
				f.programs = make(map[string]*listeningAgent)
			}
			f.programs[opts.AgentID] = program
			return program, nil
		})
	}
	svc.startAgentFn, svc.startBackgroundAgentFn = start, start
	t.Cleanup(func() { svc.AgentResumer().Stop(nil) })
	return f
}

// end stores a state of the run, and pauses the queues of its agents, as endRun does.
func (f *runFixture) end(t *testing.T, set string) {
	t.Helper()
	for _, agentID := range []string{"own", "helper"} {
		_, err := f.svc.InputQueue.EndAgentWork(t.Context(), agentID, nil, nil)
		require.NoError(t, err)
	}
	setAutomationRun(t, f.svc, "own", set)
}

func (f *runFixture) run(t *testing.T) db.AutomationRun {
	t.Helper()
	run, err := f.svc.Queries.GetAutomationRun(t.Context(), "run-own")
	require.NoError(t, err)
	return run
}

func (f *runFixture) queue(t *testing.T, agentID string) inputqueue.Snapshot {
	t.Helper()
	snapshot, err := f.svc.InputQueue.Snapshot(t.Context(), agentID)
	require.NoError(t, err)
	return snapshot
}

func (f *runFixture) awaitTexts(t *testing.T, want ...string) {
	t.Helper()
	testutil.RequireEventually(t, func() bool { return slices.Equal(want, f.texts()) }, "the programs got %v and not %v", f.texts(), want)
}

// settle waits until nothing of the Worker can still start a program.
func (f *runFixture) settle(t *testing.T) {
	t.Helper()
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), "own"))
	require.NoError(t, f.svc.InputQueue.WaitForRetiredDispatch(testutil.DeadlineContext(t), "helper"))
	awaitCreationRecovery(t, f.svc)
	select {
	case <-f.svc.AgentResumer().scheduledJobs.DoneChan():
	case <-testutil.DeadlineContext(t).Done():
		require.Fail(t, "the release of the queues did not end")
	}
}

func userCaller() channel.Caller { return tabCaller("") }

func messageTo(agentID, inputID, text string) *leapmuxv1.EnqueueAgentInputRequest {
	return &leapmuxv1.EnqueueAgentInputRequest{AgentId: agentID, InputId: inputID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: text}
}

func (f *runFixture) send(t *testing.T, caller channel.Caller, request *leapmuxv1.EnqueueAgentInputRequest) []testError {
	t.Helper()
	return callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, request)
}

// The user continues a run that failed, with a message to each of its agents. The program of this agent starts, and
// each queue of the run lost its pause.
func TestUserMessage_ContinuesAnEndedRun(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"own", "helper"} {
		for name, set := range map[string]string{
			"stopped":    `status = 4, ended_at = '2026-01-01T01:00:00.000Z', released_at = '2026-01-01T01:00:00.000Z'`,
			"failed":     runFailedAndEnded + `, alert = 2, failure = 'the turn failed'`,
			"time limit": `status = 4, ended_at = '2026-01-01T01:00:00.000Z', released_at = '2026-01-01T01:00:00.000Z', alert = 3`,
			"finished":   runEndedClosed,
		} {
			t.Run(name+" "+target, func(t *testing.T) {
				t.Parallel()
				f := newRunFixture(t)
				f.end(t, set)
				require.Empty(t, f.send(t, userCaller(), messageTo(target, "in", "go on")))

				run := f.run(t)
				assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, run.Status)
				assert.False(t, run.EndedAt.Valid)
				assert.False(t, run.ReleasedAt.Valid)
				assert.True(t, run.UserInputAt.Valid)
				assert.Nil(t, run.Alert)
				assert.Empty(t, run.Failure)
				f.awaitTexts(t, target+": go on")
				f.settle(t)
				assert.Equal(t, []string{target + " session-" + target}, f.starts(), "the program resumes its session, and the other one has no input")
				for _, agentID := range []string{"own", "helper"} {
					assert.False(t, f.queue(t, agentID).Paused, agentID)
				}
			})
		}
	}
}

// A newer run of the same event works already. The old run works again beside it, and the newer one does not change.
// Two runs of one event can work at the same time only in this way.
func TestUserMessage_ContinuesAnOldRunBesideANewOne(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runFailedAndEnded)
	seedAutomationRun(t, f.svc, "ordinary", runWorks+`, event_id = 'event-own'`)
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
	f.awaitTexts(t, "own: go on")
	assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, f.run(t).Status)
}

func TestUserMessage_ReleasesTheWaitingMessagesInTheirOrder(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "first", "from an agent")))
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "other", "for the helper")))
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "second", "from the user")))
	testutil.RequireEventually(t, func() bool { return len(f.texts()) == 2 }, "both programs start")
	assert.ElementsMatch(t, []string{"own: from an agent", "helper: for the helper"}, f.texts())
	_, err := f.svc.InputQueue.TurnEnded(t.Context(), "own")
	require.NoError(t, err)
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "own: from the user") }, "the second message follows")
}

// The program of the run is open: the message ends the time limit, and a finished run works again at once. The Worker can
// stop before the next look of the engine.
func TestUserMessage_ToARunWithAnOpenProgram(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]string{"it works": runWorks, "it is finished": runEndedOpen} {
		for _, kind := range []leapmuxv1.AgentInputKind{
			leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CLEAR_CONTEXT, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_COMPACT_CONTEXT,
		} {
			t.Run(name+" "+kind.String(), func(t *testing.T) {
				t.Parallel()
				f := newRunFixture(t)
				setAutomationRun(t, f.svc, "own", set)
				before := f.run(t)
				// The queue is paused by hand, so the state of the run is the only thing that can change.
				_, err := f.svc.InputQueue.SetPaused(t.Context(), "helper", true)
				require.NoError(t, err)
				request := messageTo("helper", "in", "/compact")
				request.Kind = kind
				require.Empty(t, f.send(t, userCaller(), request))
				after := f.run(t)
				assert.True(t, after.UserInputAt.Valid)
				first := after.UserInputAt
				before.UserInputAt = after.UserInputAt
				before.Status, before.EndedAt = runWorking, sqltime.SQLiteNullTime{}
				assert.Equal(t, before, after)

				request.InputId = "in-2"
				require.Empty(t, f.send(t, userCaller(), request))
				assert.Equal(t, first, f.run(t).UserInputAt, "the first input stays")
			})
		}
	}
}

// The run is ended, and its old programs still stop. The user continues the run at once, and a new program gets the
// message after the old one is gone.
func TestUserMessage_WhileTheProgramsStop(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(*testing.T, *runFixture){
		"a message": func(t *testing.T, f *runFixture) {
			require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
		},
		"a resume of a message that waits": func(t *testing.T, f *runFixture) {
			require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "go on")))
			resume := queueActions("own")["resume"]
			require.Empty(t, callAs(t, f.d, userCaller(), resume.procedure, resume.request))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.open(t)
			endStop := f.svc.beginRunStop("run-own")
			f.end(t, runEndedClosed)

			act(t, f)
			assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, f.run(t).Status)
			require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "run-own"), "a look of the engine changes nothing")
			f.settle(t)
			assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
			assert.True(t, f.svc.Agents.HasAgent("own"))
			assert.Empty(t, f.texts(), "the old program gets nothing")

			f.svc.Agents.StopAndWaitAgent("own")
			_, err := f.svc.InputQueue.EndAgentWork(t.Context(), "own", func(item inputqueue.ItemMetadata) bool {
				return item.Kind == leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTOMATION
			}, nil)
			require.NoError(t, err)
			assert.Len(t, f.starts(), 1)
			endStop()
			endStop()
			f.awaitTexts(t, "own: go on")
			f.settle(t)
			assert.Equal(t, []string{"own: go on"}, f.texts())
			assert.Len(t, f.starts(), 2, "one new program")
			assert.False(t, f.queue(t, "helper").Paused)
		})
	}
	t.Run("nobody continues the run", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		endStop := f.svc.beginRunStop("run-own")
		f.end(t, runEndedClosed)
		require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
		endStop()
		f.settle(t)
		assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
		assert.Empty(t, f.starts())
	})
}

func TestUserMessage_ToARunThatTheCleanupClaimed(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	f.svc.automations.claims.claim("run-own")
	before := f.run(t)
	for _, agentID := range []string{"own", "helper"} {
		errs := f.send(t, userCaller(), messageTo(agentID, "in-"+agentID, "go on"))
		require.Len(t, errs, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
		assert.Equal(t, "LeapMux deletes this old run now. Open a new tab to go on.", errs[0].message)
		assert.Empty(t, f.queue(t, agentID).Items)
	}
	assert.Equal(t, before, f.run(t))
	assert.Empty(t, f.starts())

	f.svc.automations.claims.release("run-own")
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in-later", "go on")), "the cleanup gave the run back")
	f.awaitTexts(t, "own: go on")
}

// The deletion of the Automation decides about its runs. A message waits until the last transaction of the deletion.
func TestUserMessage_WhileTheAutomationIsDeleted(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE automations SET workspace_state = 3`)
	require.NoError(t, err)
	before := f.run(t)
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
	f.settle(t)
	assert.Equal(t, before, f.run(t))
	assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
	assert.Empty(t, f.starts())
}

func TestUserMessage_ARepeatedRequestIsNoNewInput(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
	f.awaitTexts(t, "own: go on")
	f.end(t, runEndedClosed)
	before := f.run(t)
	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in", "go on")))
	f.settle(t)
	assert.Equal(t, before, f.run(t))
	assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
	assert.Equal(t, []string{"own: go on"}, f.texts())
}

// An answer to a prompt is no input that changes a run, and a text in a terminal is none either.
func TestUserInput_AnAnswerToAPromptChangesNoRun(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	setAutomationRun(t, f.svc, "own", runEndedOpen)
	before := f.run(t)
	_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
	require.NoError(t, err)
	request := messageTo("own", "in", "No, use the other file")
	request.Kind = leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK
	require.Empty(t, f.send(t, userCaller(), request))
	_, err = f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "answer", AgentID: "own", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: "yes"})
	require.NoError(t, err)
	seedTerminalOpenedBy(t, f.svc, "terminal", "own")
	callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{TerminalId: "terminal", Data: []byte("ls\n")})
	assert.Equal(t, before, f.run(t))
}

// A subagent has no program of its own. Its message lifts the time limit of a run with an open program, and it
// cannot start the closed program of its root.
func TestUserMessage_ToASubagentOfARun(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	require.NoError(t, f.svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID: "child", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, WorkingDir: t.TempDir(),
		ParentAgentID: sql.NullString{String: "helper", Valid: true},
	}))
	_, err := f.svc.InputQueue.SetPaused(t.Context(), "child", true)
	require.NoError(t, err)
	apply := func() (change runChange) {
		require.NoError(t, f.svc.inTransaction(t.Context(), func(tx *sql.Tx) (err error) {
			change, err = f.svc.applyUserInput(t.Context(), f.svc.Queries.WithTx(tx), "child", userMessage)
			return err
		}))
		return change
	}
	assert.Equal(t, runChange{runID: "run-own", automationID: "automation"}, apply())
	assert.True(t, f.run(t).UserInputAt.Valid)
	assert.Zero(t, apply(), "only the first input changes the run")

	f.end(t, runEndedClosed)
	before := f.run(t)
	require.False(t, before.UserInputAt.Valid)
	assert.Equal(t, runChange{runID: "run-own", automationID: "automation"}, apply())
	after := f.run(t)
	assert.True(t, after.UserInputAt.Valid, "the message waits, so the cleanup must not delete the run")
	before.UserInputAt = after.UserInputAt
	assert.Equal(t, before, after, "the run does not work again")
}

// queueActions are the calls that let a queue go on. Each one gets a queue whose first input failed.
func queueActions(agentID string) map[string]struct {
	procedure string
	request   proto.Message
} {
	type call = struct {
		procedure string
		request   proto.Message
	}
	return map[string]call{
		"resume":         {leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: agentID}},
		"advance":        {leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: agentID}},
		"retry":          {leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure, &leapmuxv1.RetryQueuedAgentInputRequest{AgentId: agentID, InputId: "failed"}},
		"login recovery": {leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure, &leapmuxv1.RecoverAgentInputProcessRequest{AgentId: agentID}},
	}
}

// failInput puts an input that failed at the front of the queue, and one behind it.
func (f *runFixture) failInput(t *testing.T, agentID string) {
	t.Helper()
	store := inputqueue.NewStore(f.svc.DB, f.svc.Clock)
	_, err := store.Enqueue(t.Context(), inputqueue.NewItem{ID: "failed", AgentID: agentID, Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "failed"})
	require.NoError(t, err)
	_, err = f.svc.DB.ExecContext(t.Context(), `UPDATE agent_input_queue_items SET state = 3, error = 'no login' WHERE id = 'failed'`)
	require.NoError(t, err)
}

func TestUserQueueAction_ContinuesAnEndedRunWithAnInput(t *testing.T) {
	t.Parallel()
	for name, call := range queueActions("helper") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			if name == "retry" {
				f.failInput(t, "helper")
			}
			f.end(t, runFailedAndEnded)
			if name != "retry" {
				_, err := f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "waits", AgentID: "helper", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "failed"})
				require.NoError(t, err)
			}
			require.Empty(t, callAs(t, f.d, userCaller(), call.procedure, call.request))
			f.awaitTexts(t, "helper: failed")
			run := f.run(t)
			assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, run.Status)
			assert.True(t, run.UserInputAt.Valid)
			assert.False(t, f.queue(t, "own").Paused)
		})
	}
}

// Without an input, an action on the queue starts nothing, so it changes no run.
func TestUserQueueAction_ChangesNothingWithoutAnInput(t *testing.T) {
	t.Parallel()
	for name, call := range queueActions("own") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.end(t, runEndedClosed)
			before := f.run(t)
			errs := callAs(t, f.d, userCaller(), call.procedure, call.request)
			switch name {
			case "retry":
				require.Len(t, errs, 1)
			case "login recovery":
				require.Len(t, errs, 1)
				assert.Equal(t, "This run has ended. Send a message to continue it.", errs[0].message)
			default:
				require.Empty(t, errs)
			}
			f.settle(t)
			assert.Equal(t, before, f.run(t))
			assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
			assert.Empty(t, f.starts())
		})
	}
}

// The queue refuses the action, so the user did nothing that the run can continue with.
func TestUserQueueAction_ARefusedActionChangesNothing(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	_, err := f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "waits", AgentID: "own", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "waits"})
	require.NoError(t, err)
	before := f.run(t)
	retry := queueActions("own")["retry"]
	require.Len(t, callAs(t, f.d, userCaller(), retry.procedure, retry.request), 1, "the queue has no such input")
	f.settle(t)
	assert.Equal(t, before, f.run(t))
	assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
	assert.Empty(t, f.starts())
}

// An action on the queue is an input only after the end of the run.
func TestUserQueueAction_ByTheStateOfTheRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set   string
		input bool
	}{
		"it works": {runWorks, false},
		"it is finished, and its program is open": {runEndedOpen, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
			require.NoError(t, err)
			_, err = f.svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "waits", AgentID: "own", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "waits"})
			require.NoError(t, err)
			setAutomationRun(t, f.svc, "own", tc.set)
			call := queueActions("own")["resume"]
			require.Empty(t, callAs(t, f.d, userCaller(), call.procedure, call.request))
			assert.Equal(t, tc.input, f.run(t).UserInputAt.Valid)
			f.awaitTexts(t, "own: waits")
		})
	}
}

// A restart asks for the program itself, so it needs no input.
func TestUserRestart_ContinuesAnEndedRun(t *testing.T) {
	t.Parallel()
	restart := func(t *testing.T, f *runFixture, caller channel.Caller) []testError {
		return callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: "own", AllowSelf: true})
	}
	for name, waiting := range map[string]bool{"an empty queue": false, "a waiting message": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.end(t, runEndedClosed)
			var want []string
			if waiting {
				require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
				want = []string{"own: for later"}
			}
			require.Empty(t, restart(t, f, userCaller()))
			run := f.run(t)
			assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, run.Status)
			assert.True(t, run.UserInputAt.Valid)
			f.awaitTexts(t, want...)
			f.settle(t)
			assert.True(t, f.svc.Agents.HasAgent("own"))
			assert.Equal(t, []string{"own session-own"}, f.starts(), "one program, with its session")
			assert.False(t, f.queue(t, "own").Paused)
			assert.False(t, f.queue(t, "helper").Paused)
		})
	}
	for name, tc := range map[string]struct {
		before func(*runFixture)
		text   string
		caller channel.Caller
	}{
		"by an agent":      {func(*runFixture) {}, "This run has ended. Only the user can continue it.", agentTabCaller("ordinary")},
		"of a claimed run": {func(f *runFixture) { f.svc.automations.claims.claim("run-own") }, "LeapMux deletes this old run now. Open a new tab to go on.", userCaller()},
		"of a deleted Automation": {func(f *runFixture) {
			_, err := f.svc.DB.ExecContext(t.Context(), `UPDATE automations SET workspace_state = 3`)
			require.NoError(t, err)
		}, "This run has ended. Send a message to continue it.", userCaller()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.end(t, runEndedClosed)
			tc.before(f)
			before := f.run(t)
			errs := restart(t, f, tc.caller)
			require.Len(t, errs, 1)
			assert.Equal(t, tc.text, errs[0].message)
			assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
			f.settle(t)
			assert.Equal(t, before, f.run(t))
			assert.Empty(t, f.starts())
			assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
			assert.Empty(t, requireAgentRow(t, f.svc, "own").StartupError)
			assert.False(t, f.svc.AgentStartup.hasUnfinishedClaim("own"))
		})
	}
	t.Run("while the old program stops", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.open(t)
		endStop := f.svc.beginRunStop("run-own")
		f.end(t, runEndedClosed)
		payload, err := proto.Marshal(&leapmuxv1.RestartAgentRequest{AgentId: "own"})
		require.NoError(t, err)
		call := func(ctx context.Context) []testError {
			w := newTestWriter()
			dispatchTestRequest(f.d, ctx, userCaller(), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, Payload: payload}, w)
			return w.errors
		}
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		require.Len(t, call(gone), 1, "the call waits for the stop, and its client is gone")
		assert.True(t, f.run(t).ReleasedAt.Valid, "nothing changed")

		answer := make(chan []testError, 1)
		go func() { answer <- call(t.Context()) }()
		f.svc.Agents.StopAndWaitAgent("own")
		assert.Len(t, f.starts(), 1, "no new program starts beside the one that stops")
		endStop()
		require.Empty(t, testutil.Receive(t, answer, "the answer of the restart"))
		assert.Equal(t, leapmuxv1.AutomationRunStatus_AUTOMATION_RUN_STATUS_WORKING, f.run(t).Status)
		assert.Len(t, f.starts(), 2)
		assert.True(t, f.svc.Agents.HasAgent("own"))
	})
	t.Run("the run ends after the old program stopped", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.open(t)
		f.endInTheMiddle(t)
		errs := restart(t, f, userCaller())
		require.Len(t, errs, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
		f.settle(t)
		f.requireKept(t)
		assert.Len(t, f.starts(), 1, "no second program")
	})
	t.Run("of a run that works", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		require.Empty(t, restart(t, f, userCaller()))
		assert.False(t, f.run(t).UserInputAt.Valid, "a restart is no message")
	})
	t.Run("of a finished run with an open program", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		setAutomationRun(t, f.svc, "own", runEndedOpen)
		require.Empty(t, restart(t, f, userCaller()))
		run := f.run(t)
		assert.True(t, run.UserInputAt.Valid)
		assert.Equal(t, runWorking, run.Status, "as after the restart of a run with closed programs")
	})
}

// goalAgent takes a goal beside its input.
type goalAgent struct {
	*listeningAgent
	command string
}

func (goalAgent) SupportedGoalActions() []agent.GoalAction {
	return []agent.GoalAction{agent.GoalActionSet}
}

func (a goalAgent) PerformGoalAction(agent.GoalAction, string) (agent.GoalOutcome, error) {
	return agent.GoalOutcome{QueuedInput: a.command}, nil
}

func TestUserGoal(t *testing.T) {
	t.Parallel()
	goal := func(t *testing.T, f *runFixture, caller channel.Caller) []testError {
		return callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{
			AgentId: "own", Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET, Objective: "finish the migration",
		})
	}
	for name, command := range map[string]string{"beside the input": "", "as a text": "/goal finish the migration"} {
		for state, set := range map[string]string{"it works": runWorks, "it is finished": runEndedOpen} {
			t.Run(name+", "+state, func(t *testing.T) {
				t.Parallel()
				f := newRunFixture(t)
				setAutomationRun(t, f.svc, "own", set)
				f.svc.Agents.PutAgentForTest("own", goalAgent{&listeningAgent{RunningAgent: agenttest.NewRunningAgent("own"), id: "own", f: f}, command})
				_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
				require.NoError(t, err)
				require.Empty(t, goal(t, f, agentTabCaller("ordinary")))
				assert.False(t, f.run(t).UserInputAt.Valid, "a goal of an agent is no input of the user")
				require.Empty(t, goal(t, f, userCaller()))
				assert.True(t, f.run(t).UserInputAt.Valid)
			})
		}
	}
	t.Run("a goal goes with the program that stops", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.svc.Agents.PutAgentForTest("own", goalAgent{&listeningAgent{RunningAgent: agenttest.NewRunningAgent("own"), id: "own", f: f}, ""})
		f.end(t, runEndedClosed)
		before := f.run(t)
		require.Empty(t, goal(t, f, userCaller()))
		assert.Equal(t, before, f.run(t))
	})
	t.Run("a closed program takes no goal", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.end(t, runEndedClosed)
		before := f.run(t)
		require.Len(t, goal(t, f, userCaller()), 1)
		assert.Equal(t, before, f.run(t))
		assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
	})
}

// A message of another agent waits. It starts nothing, and it is no input of the user, also from another machine.
func TestAgentMessage_ToAnEndedRunWaits(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]channel.Caller{
		"from this machine":    agentTabCaller("ordinary"),
		"from another machine": relayedCaller("agent-on-A", claudeAgent("agent-on-A")),
		"from the run itself":  tabCaller("helper", claudeAgent("helper"), claudeAgent("own")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.end(t, runEndedClosed)
			before := f.run(t)
			for i, text := range []string{"look at this", "/clear", "/compact"} {
				require.Empty(t, f.send(t, caller, messageTo("own", fmt.Sprint("in-", i), text)), text)
			}
			f.settle(t)
			queue := f.queue(t, "own")
			assert.Len(t, queue.Items, 3)
			assert.Equal(t, pausedByRunEnd, queue.PauseReason)
			assert.Empty(t, f.starts())
			assert.Equal(t, before, f.run(t))
			assert.False(t, inputwait.QueuedForDispatch(f.svc.queueSnapshotProto(queue), f.svc.Clock.Now()), "agent wait ends")

			must := messageTo("own", "must", "answer me")
			must.MustReachAgent = true
			errs := f.send(t, caller, must)
			require.Len(t, errs, 1)
			assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code)
			assert.Equal(t, "This run has ended, and its agent reads this only when the user continues the run.", errs[0].message)
			assert.Len(t, f.queue(t, "own").Items, 3, "a refused message is not in the queue")

			known := messageTo("own", "in-0", "look at this")
			known.MustReachAgent = true
			assert.Empty(t, f.send(t, caller, known), "the Worker knows this one, so the wait for its reply goes on")
		})
	}
}

// must_reach_agent refuses only what nobody but the user can deliver.
func TestMustReachAgent_IsTakenWhereTheMessageArrives(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, f *runFixture, caller channel.Caller, agentID string) []testError {
		request := messageTo(agentID, "must", "answer me")
		request.MustReachAgent = true
		return f.send(t, caller, request)
	}
	for name, set := range map[string]string{"it works": runWorks, "it is finished, and its program is open": runEndedOpen} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			setAutomationRun(t, f.svc, "own", set)
			require.Empty(t, send(t, f, agentTabCaller("ordinary"), "own"))
			f.awaitTexts(t, "own: answer me")
			assert.False(t, f.run(t).UserInputAt.Valid)
		})
	}
	t.Run("from the user", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.end(t, runEndedClosed)
		require.Empty(t, send(t, f, userCaller(), "own"))
		f.awaitTexts(t, "own: answer me")
	})
	t.Run("to an agent without a run", func(t *testing.T) {
		t.Parallel()
		f := newRunFixture(t)
		f.end(t, runEndedClosed)
		require.Empty(t, send(t, f, agentTabCaller("own"), "ordinary"))
	})
}

// No call of an agent brings an ended run back, and none of them ends the pause.
func TestAgentCall_CannotContinueAnEndedRun(t *testing.T) {
	t.Parallel()
	for name, caller := range map[string]channel.Caller{
		"another agent":  agentTabCaller("ordinary"),
		"the helper":     tabCaller("helper", claudeAgent("helper"), claudeAgent("own")),
		"another Worker": relayedCaller("agent-on-A", claudeAgent("agent-on-A")),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			f.failInput(t, "own")
			f.end(t, runFailedAndEnded)
			before := f.run(t)
			calls := queueActions("own")
			calls["restart"] = struct {
				procedure string
				request   proto.Message
			}{leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: "own", AllowSelf: true}}
			for _, first := range []proto.Message{nil, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: "own", Paused: true}, &leapmuxv1.InterruptAgentRequest{AgentId: "own"}} {
				switch request := first.(type) {
				case *leapmuxv1.SetAgentInputQueuePausedRequest:
					require.Empty(t, callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, request))
				case *leapmuxv1.InterruptAgentRequest:
					callAs(t, f.d, caller, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, request)
				}
				for call, c := range calls {
					errs := callAs(t, f.d, caller, c.procedure, c.request)
					if assert.Len(t, errs, 1, call) {
						assert.Equal(t, int32(codes.FailedPrecondition), errs[0].code, call)
						assert.Equal(t, "This run has ended. Only the user can continue it.", errs[0].message, call)
					}
				}
			}
			f.settle(t)
			assert.Equal(t, before, f.run(t))
			assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
			assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_FAILED, f.queue(t, "own").Items[0].State)
			assert.Empty(t, f.starts())

			setAutomationRun(t, f.svc, "own", runEndedOpen)
			resume := calls["resume"]
			assert.Empty(t, callAs(t, f.d, caller, resume.procedure, resume.request), "the program is open, so an agent may let its queue go on")
		})
	}
}

// The Worker stopped after it continued the run, and before it released the queue of the helper.
func TestReleaseQueuesOfRun(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("helper", "in", "for the helper")))
	require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "run-own"))
	require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "a-run-that-does-not-exist"))
	f.settle(t)
	assert.Equal(t, pausedByRunEnd, f.queue(t, "helper").PauseReason, "the programs of the run are closed")
	assert.Empty(t, f.starts())

	setAutomationRun(t, f.svc, "own", runWorks)
	require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "run-own"))
	f.awaitTexts(t, "helper: for the helper")
	assert.False(t, f.queue(t, "own").Paused)
	revision := f.queue(t, "own").Revision
	require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "run-own"))
	assert.Equal(t, revision, f.queue(t, "own").Revision, "a second call changes nothing")
}

// A pause that somebody else set is no pause of the run.
func TestReleaseQueuesOfRun_LeavesEveryOtherPause(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	_, err := f.svc.InputQueue.SetPaused(t.Context(), "own", true)
	require.NoError(t, err)
	require.NoError(t, f.svc.releaseQueuesOfRun(t.Context(), "run-own"))
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, f.queue(t, "own").PauseReason)
}

// The workspace goes to the archive and returns, and the Worker restarts: the message of an agent still waits.
func TestEndedRun_SurvivesAnArchiveAndARestart(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	f.end(t, runEndedClosed)
	require.Empty(t, f.send(t, agentTabCaller("ordinary"), messageTo("own", "in", "for later")))
	for _, state := range []leapmuxv1.WorkspaceArchiveState{leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE} {
		_, err := f.svc.ApplyTabArchiveState(t.Context(), state, f.svc.RegisteredBy(), []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "own"}})
		require.NoError(t, err)
	}
	f.svc.RestoreState()
	runSweep(t, f.svc)
	f.settle(t)
	assert.Equal(t, pausedByRunEnd, f.queue(t, "own").PauseReason)
	assert.Len(t, f.queue(t, "own").Items, 1)
	assert.NotContains(t, f.starts(), "own session-own")
	assert.NotContains(t, f.starts(), "helper session-helper")

	require.Empty(t, f.send(t, userCaller(), messageTo("own", "in-2", "go on")))
	testutil.RequireEventually(t, func() bool { return slices.Contains(f.texts(), "own: for later") }, "the user continues the run")
}
