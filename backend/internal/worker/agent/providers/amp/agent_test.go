package amp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func TestStartNoProcessBeforeTheFirstMessage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Empty(t, h.startedThreads(), "an agent that sends nothing leaves no thread in the account")
	assert.False(t, h.turnActive())
}

func TestFirstMessageStartsANewThreadAndWritesTheLine(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("hello")

	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads(), "a new thread")
	lines := fp.lines()
	require.Len(t, lines, 1)
	assert.Equal(t, "user", lines[0]["type"])
	assert.Nil(t, lines[0]["steer"], "a new turn is not a steering line")
	message := lines[0]["message"].(map[string]any)
	assert.Equal(t, "user", message["role"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "hello"}}, message["content"])
	assert.True(t, h.turnActive(), "the turn is armed from the moment the line leaves")
}

func TestSecondMessageReusesTheRunningProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("one")
	h.feed(fp, textLine("done", stopReasonEndTurn))
	require.NoError(t, agenttest.SendInput(h.agent, "two", nil))
	assert.Len(t, h.startedThreads(), 1)
	assert.Len(t, fp.lines(), 2)
}

// The LeapMux input queue owns queueing: a plain line during a turn would go to
// Amp's own server queue and run out of LeapMux's sight.
func TestBusyRefusalRepublishesTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("one")
	_, err := h.agent.SendInput("two", nil)
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, &h.sink.Sink, h.agent, err)
	assert.Len(t, fp.lines(), 1, "the refused message reached no stdin")
}

func TestRisingTurnTokens(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	agenttest.AssertRisingTurnTokens(t, &h.sink.Sink, h.agent)
}

func TestSendInputForSessionRejectsMissingAndReplacedSessions(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-current"))
	agenttest.AssertRejectsMissingAndReplacedSessions(t, h.agent)
	assert.Empty(t, h.startedThreads())
	require.NoError(t, agenttest.SendInputForSession(h.agent, "T-current", "go", nil))
	assert.Equal(t, []string{"T-current"}, h.startedThreads(), "a resumed agent continues its thread")
}

func TestSteeringWritesASteerLineIntoTheRunningTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("sleep")
	h.feed(fp, initLine("T-1"))
	require.NoError(t, agenttest.SteerInput(h.agent, agent.SteerRequest{Content: "also say steered"}))
	lines := fp.lines()
	require.Len(t, lines, 2)
	assert.Equal(t, true, lines[1]["steer"])
	assert.True(t, h.agent.SupportsSteering())
}

func TestSteerabilityStartsWhenTheThreadIdentityArrives(t *testing.T) {
	h := newHarness(t)
	fp := h.send("first turn")
	state := h.agent.PublishTurnActive()
	assert.True(t, state.Active)
	assert.False(t, state.Steerable, "the first unfinished message supplies no thread identity for the native history read")
	require.ErrorIs(t, agenttest.SteerInput(h.agent, agent.SteerRequest{Content: "wait in the queue"}), agent.ErrSteeringUnsupported)
	assert.Len(t, fp.lines(), 1)
	h.feed(fp, initLine("T-1"))
	kinds := h.sink.TurnKinds()
	require.NotEmpty(t, kinds)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, kinds[len(kinds)-1], "the native init must publish the available steer action")
}

func TestSteeringNeedsARunningTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.ErrorIs(t, agenttest.SteerInput(h.agent, agent.SteerRequest{Content: "nothing runs"}), agent.ErrNoActiveTurn)
	fp := h.send("one")
	h.feed(fp, textLine("done", stopReasonEndTurn))
	assert.ErrorIs(t, agenttest.SteerInput(h.agent, agent.SteerRequest{Content: "the turn ended"}), agent.ErrNoActiveTurn)
}

// A process that an interrupt signalled is on its way out, so a steering line
// has no turn left to join, although the turn stays armed until the exit.
func TestSteeringIsRefusedWhileTheProcessEnds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("sleep")
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	require.True(t, h.turnActive(), "the turn ends at Amp's result, not at the signal")

	assert.ErrorIs(t, agenttest.SteerInput(h.agent, agent.SteerRequest{Content: "too late"}), agent.ErrNoActiveTurn)
	assert.Len(t, fp.lines(), 1, "the steering line never reached the process")
}

func TestARefusedMessageStartsNoProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, err := h.agent.SendInput("", []*leapmuxv1.Attachment{{Filename: "a.pdf", MimeType: "application/pdf"}})
	require.Error(t, err)
	assert.Empty(t, h.startedThreads())
	assert.False(t, h.turnActive())
}

func TestAFailedStartDisarmsNothingAndReportsTheError(t *testing.T) {
	t.Parallel()
	t.Run("thread creation failure", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.agent.createThreadFn = func(context.Context, threadConfiguration) (string, error) {
			return "", errors.New("amp: command not found")
		}
		_, err := h.agent.SendInput("go", nil)
		require.ErrorContains(t, err, "command not found")
		assert.False(t, h.turnActive(), "the agent armed no turn for a message that never left")
		assert.Empty(t, h.sink.TurnActives(), "the agent published no turn for a message that never left")
		assert.False(t, h.agent.modeLocked, "a thread that never existed keeps a mutable mode")
	})
	t.Run("process start failure", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.agent.startFn = func(string, threadConfiguration) (*ampProcess, error) {
			return nil, errors.New("amp: failed to exec")
		}
		_, err := h.agent.SendInput("go", nil)
		require.ErrorContains(t, err, "failed to exec")
		assert.False(t, h.turnActive(), "the agent armed no turn for a message whose process did not start")
		assert.Empty(t, h.sink.TurnActives(), "the agent published no turn for a message whose process did not start")
		assert.True(t, h.agent.modeLocked, "creating the thread fixed its mode on Amp")
	})
}

// A message whose write fails never reached Amp, so the agent releases the turn
// that it armed for the message. Thread creation already fixed the thread's mode
// on Amp's server.
func TestAFailedWriteDisarmsTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.startFn = func(threadID string, config threadConfiguration) (*ampProcess, error) {
		proc, err := h.start(threadID, config)
		if err != nil {
			return nil, err
		}
		// A stdin that refuses every write, although the process still runs.
		fp := h.nextProc()
		fp.stdin.mu.Lock()
		fp.stdin.closed = true
		fp.stdin.mu.Unlock()
		return proc, nil
	}
	statusBefore := h.sink.StatusActiveCount()
	_, err := h.agent.SendInput("go", nil)
	require.ErrorContains(t, err, "deliver the message to amp")
	assert.False(t, h.turnActive())
	assert.Equal(t, []bool{true, false}, h.sink.TurnActives(), "the agent armed the turn before the write and released it after the failure")
	assert.True(t, h.agent.modeLocked, "creating the thread fixed its mode on Amp")
	assert.Equal(t, statusBefore+1, h.sink.StatusActiveCount(), "creating the thread announced the active session")
	assert.False(t, groupByID(t, h.agent.OptionGroups(), contracts.AmpOptionAgentMode).GetMutable())
}

// Two messages at the same moment start one turn in one process. The second
// finds the turn of the first, and the agent refuses it as busy, so the input
// queue holds it.
func TestConcurrentMessagesStartOneTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gate := make(chan struct{})
	errs := make(chan error, 2)
	for _, text := range []string{"one", "two"} {
		go func() {
			<-gate
			errs <- agenttest.SendInput(h.agent, text, nil)
		}()
	}
	close(gate)
	first, second := <-errs, <-errs

	accepted, busy := 0, 0
	for _, err := range []error{first, second} {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, agent.ErrAgentBusy):
			busy++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	assert.Equal(t, 1, accepted)
	assert.Equal(t, 1, busy)
	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads(), "one process starts")
	fp := h.nextProc()
	assert.Len(t, fp.lines(), 1, "one message reached Amp")
}

// nextProcAfter drains started processes until one other than fp arrives.
func (h *harness) nextProcAfter(fp *fakeProc) *fakeProc {
	h.t.Helper()
	for {
		next := h.nextProc()
		if next != fp {
			return next
		}
	}
}

func TestModeLocksAtTheFirstMessage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.UpdateSettings(map[string]string{contracts.AmpOptionAgentMode: agentModeHigh})
	assert.Equal(t, agentModeHigh, h.agent.agentMode)
	statusBefore := h.sink.StatusActiveCount()

	h.send("go")
	assert.True(t, h.agent.modeLocked)
	assert.Greater(t, h.sink.StatusActiveCount(), statusBefore, "the settings view learns at once that the mode is fixed")

	h.agent.UpdateSettings(map[string]string{contracts.AmpOptionAgentMode: agentModeLow})
	assert.Equal(t, agentModeHigh, h.agent.agentMode, "the thread keeps the mode of its first message")
}

// A mode change that lands while the first process starts does not reach the
// thread, because the process already took its mode. The mode locks at the
// value that the thread really has.
func TestModeLocksAtTheModeThatTheThreadStartedWith(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	entered := make(chan threadConfiguration, 1)
	gate := make(chan struct{})
	h.agent.startFn = func(threadID string, config threadConfiguration) (*ampProcess, error) {
		entered <- config
		<-gate
		return h.start(threadID, config)
	}
	sent := make(chan error, 1)
	go func() { sent <- agenttest.SendInput(h.agent, "go", nil) }()
	started := <-entered
	h.agent.UpdateSettings(map[string]string{contracts.AmpOptionAgentMode: agentModeHigh, OptionFastMode: "true"})
	close(gate)
	require.NoError(t, <-sent)

	assert.Equal(t, agentModeMedium, started.mode, "the thread started in the mode that it read")
	group := groupByID(t, h.agent.OptionGroups(), contracts.AmpOptionAgentMode)
	assert.False(t, group.GetMutable())
	assert.Equal(t, started.mode, group.GetCurrentValue(), "the locked mode is the thread's mode")
	assert.False(t, started.fast)
	assert.Equal(t, "false", groupByID(t, h.agent.OptionGroups(), OptionFastMode).CurrentValue)
	assert.Equal(t, "false", h.sink.LastSettingsRefresh().Options[OptionFastMode])
}

func TestResumedAgentStartsWithTheModeLocked(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-old"))
	assert.True(t, h.agent.modeLocked)
}

func TestInterruptSignalsTheProcessAndTheResultEndsTheTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("sleep 40")
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	assert.True(t, fp.ending(), "no new line goes to a process an interrupt signalled")
	h.feed(fp, errorResult(interruptedMessage))
	fp.exit()
	fp.awaitHandled(t)

	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, ends[0].Completion)
	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads(), "an interrupt does not resume at once")

	// The next message resumes the thread in a new process.
	h.feed(fp, initLine("T-1"))
	require.NoError(t, agenttest.SendInput(h.agent, "next", nil))
	assert.Equal(t, []string{testCreatedThreadID, "T-1"}, h.startedThreads())
}

func TestInterruptWithNoTurnIsANoop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	assert.Empty(t, h.sink.Messages())
}

// A process that dies with no `result` in its interrupted turn -- the stop that
// replaces the signal on Windows -- still ends the turn as an interruption.
func TestExitAfterInterruptWithNoResultEndsTheTurnInterrupted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("sleep 40")
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	fp.exit()
	fp.awaitHandled(t)
	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, ends[0].Completion)
	assert.Equal(t, interruptedMessage, decodeRow(t, ends[0].Content)["error"])
}

// The agent stops a process that ignores the interrupt after the API timeout.
func TestInterruptThatAmpIgnoresStopsTheProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	trap := h.clock.Trap().NewTimer("amp", "interrupt-escalation")
	defer trap.Close()
	fp := h.send("sleep 40")
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	call := trap.MustWait(t.Context())
	call.MustRelease(t.Context())
	h.clock.Advance(10 * time.Second).MustWait(t.Context())
	fp.awaitHandled(t)
	assert.Len(t, h.turnEnds(), 1)
}

// An error that ends a turn resumes the thread in a new process at once, so the
// thread has an executor again. It happens once, and never loops.
func TestErrorExitMidTurnResumesTheThreadOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, initLine("T-9"))
	h.feed(fp, errorResult("Model Provider Overloaded"))
	fp.exit()
	fp.awaitHandled(t)

	resumed := h.nextProcAfter(fp)
	assert.Equal(t, []string{testCreatedThreadID, "T-9"}, h.startedThreads())
	assert.True(t, resumed.resumed)
	assert.Empty(t, resumed.lines(), "the resume writes nothing; the next message does")

	// The resumed process dies while idle: it states the failure and resumes nothing.
	resumed.exit()
	resumed.awaitHandled(t)
	assert.Equal(t, []string{testCreatedThreadID, "T-9"}, h.startedThreads(), "no retry loop")
	notifications := h.sink.Notifications()
	require.Len(t, notifications, 1)
	assert.Contains(t, notifications[0][contracts.NotificationFieldError], "send /clear", "a resume that fails before its init line says how to start fresh")
}

// A resume after an error that the agent's Stop overtakes writes no notice: the
// start fails because the agent stopped, and a stopped agent reports nothing.
//
// The start fails with an error that is neither errAgentStopped nor a context
// error, as a process that the stop killed fails, so only the check of the
// agent's own state can keep the notice out.
func TestResumeThatStopOvertakesWritesNoNotice(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, initLine("T-6"))

	entered := make(chan struct{})
	gate := make(chan struct{})
	h.agent.startFn = func(string, threadConfiguration) (*ampProcess, error) {
		close(entered)
		<-gate
		return nil, errors.New("signal: killed")
	}
	fp.exit()
	<-entered
	h.agent.Stop()
	close(gate)
	// The resume holds sendMu for its whole run, so this waits for its end.
	h.agent.sendMu.Lock()
	stopped := h.agent.IsStopped()
	h.agent.sendMu.Unlock()
	require.True(t, stopped)

	for _, notification := range h.sink.Notifications() {
		assert.NotContains(t, notification[contracts.NotificationFieldError], "could not resume", "a stopped agent reports no failed resume")
	}
}

// A resume after an error that fails while the agent runs states the failure,
// so the reader learns that the thread has no executor until the next message.
func TestAFailedResumeStatesTheFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, initLine("T-6"))
	h.mu.Lock()
	h.startErr = errors.New("amp: command not found")
	h.mu.Unlock()
	fp.exit()
	fp.awaitHandled(t)

	require.Eventually(t, func() bool {
		for _, notification := range h.sink.Notifications() {
			if message, _ := notification[contracts.NotificationFieldError].(string); strings.Contains(message, "could not resume the Amp thread T-6") {
				return strings.Contains(message, "command not found")
			}
		}
		return false
	}, 30*time.Second, 2*time.Millisecond, "the failed resume states the thread and the reason")
	assert.Equal(t, []string{testCreatedThreadID, "T-6"}, h.startedThreads(), "the resume ran once")
	assert.False(t, h.turnActive(), "a failed resume arms no turn")
}

// A process that printed its `result` and does not exit holds the next
// message only until the API timeout: the agent then stops the process and
// starts the next one. An idle process that the agent stopped on purpose states
// no error.
func TestNewMessageStopsAnOldProcessThatDoesNotExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	trap := h.clock.Trap().NewTimer("amp", "await-exit")
	defer trap.Close()
	fp := h.send("go")
	h.feed(fp, initLine("T-4"))
	h.feed(fp, textLine("done", stopReasonEndTurn))
	h.feed(fp, `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"done","session_id":"T-4"}`)
	require.True(t, fp.ending())

	h.drainStarted()
	sent := make(chan error, 1)
	go func() { sent <- agenttest.SendInput(h.agent, "next", nil) }()
	ctx := testutil.DeadlineContext(t)
	trap.MustWait(ctx).MustRelease(ctx)
	h.clock.Advance(10 * time.Second).MustWait(ctx)
	require.NoError(t, <-sent)

	assert.True(t, fp.IntentionalStopRequested(), "the agent stopped the old process")
	next := h.nextProc()
	assert.True(t, next.resumed)
	assert.Equal(t, []string{testCreatedThreadID, "T-4"}, h.startedThreads())
	assert.True(t, h.turnActive(), "the stopped process ended no new turn")
	assert.Len(t, h.turnEnds(), 1)
	assert.Empty(t, h.sink.Notifications(), "an idle process that the agent stopped states no error")
}

// A stop ends a message that waits for the old process, and no new process
// runs after the stop.
func TestStopEndsAMessageThatWaitsForTheOldProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	trap := h.clock.Trap().NewTimer("amp", "await-exit")
	defer trap.Close()
	fp := h.send("go")
	h.feed(fp, initLine("T-4"))
	h.feed(fp, textLine("done", stopReasonEndTurn))
	h.feed(fp, `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"done","session_id":"T-4"}`)

	h.drainStarted()
	sent := make(chan error, 1)
	go func() { sent <- agenttest.SendInput(h.agent, "next", nil) }()
	ctx := testutil.DeadlineContext(t)
	trap.MustWait(ctx).MustRelease(ctx)
	h.agent.Stop()

	assert.ErrorIs(t, <-sent, errAgentStopped)
	fp.awaitHandled(t)
	h.agent.mu.Lock()
	proc := h.agent.proc
	h.agent.mu.Unlock()
	assert.Nil(t, proc, "no process runs after the stop")
	assert.Len(t, h.turnEnds(), 1, "the refused message armed no turn")
}

// Amp answers the stop's SIGINT with an error `result`, which the reader
// handles before the stop ends the turn itself. The stop marks the turn as
// interrupted first, so that result ends the turn as an interruption, with
// Amp's own row, and resumes nothing.
func TestStopMakesAmpsCancelResultAnInterruption(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("hang")
	h.feed(fp, initLine("T-3"))
	// Amp prints its cancellation when the stop closes its input, and then
	// exits.
	fp.stdin.onClose = func() {
		h.feed(fp, errorResult(interruptedMessage))
		fp.exit()
	}

	h.agent.Stop()
	fp.awaitHandled(t)
	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, ends[0].Completion)
	row := decodeRow(t, ends[0].Content)
	assert.Equal(t, interruptedMessage, row["error"])
	assert.EqualValues(t, 5, row["duration_ms"], "the turn end is Amp's own result row")
	assert.False(t, fp.resumeAfterExit.Load(), "an interruption resumes nothing")
	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads())
	assert.Empty(t, h.sink.Notifications())
}

// Output that the service discards before a restart persists nothing at the
// exit either: no turn-end row, no error notice, and no resume.
func TestDiscardedOutputEndsNoTurnAtTheExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, initLine("T-2"))
	h.agent.DiscardOutput()
	fp.exit()
	fp.awaitHandled(t)

	assert.Empty(t, h.turnEnds())
	assert.Empty(t, h.sink.Notifications())
	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads(), "a discarded agent resumes nothing")
}

// A crash mid-turn -- a process that printed no `result` -- ends the turn with
// the reason and resumes the thread.
func TestCrashMidTurnEndsTheTurnWithTheReasonAndResumes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, initLine("T-5"))
	fp.exit()
	fp.awaitHandled(t)

	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionError, ends[0].Completion)
	assert.Contains(t, decodeRow(t, ends[0].Content)["error"], "exited unexpectedly")
	h.nextProcAfter(fp)
	assert.Equal(t, []string{testCreatedThreadID, "T-5"}, h.startedThreads())
}

// A new thread whose process died before its init line has no thread to
// resume: the next message starts a new one.
func TestCrashBeforeTheThreadExistedResumesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	fp.exit()
	fp.awaitHandled(t)
	assert.Len(t, h.turnEnds(), 1)
	assert.Equal(t, []string{testCreatedThreadID}, h.startedThreads())
}

func TestIdleExitWithAResultStatesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, textLine("done", stopReasonEndTurn))
	h.feed(fp, `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"done","session_id":"T-1"}`)
	fp.exit()
	fp.awaitHandled(t)
	assert.Empty(t, h.sink.Notifications())
}

// awaitExitWait returns once a message waits for the exit of the last process:
// the agent arms the timer of that wait. A new process that starts first fails
// the test, because then the message did not wait. The caller drains h.started
// before it sends the message.
func awaitExitWait(t *testing.T, h *harness, trap *quartz.Trap) {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	calls := make(chan *quartz.Call, 1)
	go func() {
		if call, err := trap.Wait(ctx); err == nil {
			calls <- call
		}
	}()
	select {
	case call := <-calls:
		call.MustRelease(ctx)
	case <-h.started:
		t.Fatal("a new process started before the last one finished its exit")
	case <-ctx.Done():
		t.Fatal("the message did not wait for the last process")
	}
	select {
	case <-h.started:
		t.Fatal("a new process started while the message waited")
	default:
	}
}

// A message that arrives while the last process is on its way out waits for
// that process's exit handler, so the handler cannot end the new turn.
func TestNewMessageWaitsForTheOldProcessExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	trap := h.clock.Trap().NewTimer("amp", "await-exit")
	defer trap.Close()
	fp := h.send("go")
	h.feed(fp, initLine("T-2"))
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	h.feed(fp, errorResult(interruptedMessage))

	h.drainStarted()
	sent := make(chan error, 1)
	go func() { sent <- agenttest.SendInput(h.agent, "next", nil) }()
	awaitExitWait(t, h, trap)
	fp.exit()
	require.NoError(t, <-sent)
	assert.Equal(t, []string{testCreatedThreadID, "T-2"}, h.startedThreads())
	assert.True(t, h.turnActive(), "the old process's exit did not end the new turn")
}

// A message that arrives while the exit handler of the last process still runs
// waits for that handler, although the process already exited. Otherwise the
// handler refuses the new process's permission requests, closes its shell rows,
// and ends its turn with the old exit's error.
func TestNewMessageWaitsForTheWholeExitHandler(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	trap := h.clock.Trap().NewTimer("amp", "await-exit")
	defer trap.Close()
	fp := startBackgroundCommand(h, "npm run dev", 4242)
	h.feed(fp, textLine("The server runs.", stopReasonEndTurn))
	require.Len(t, h.turnEnds(), 1)

	// The exit handler blocks in the close of the shell row, after the process
	// exited.
	entered := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once
	h.sink.OnCloseBackgroundTask = func(string, bgtask.Status) {
		once.Do(func() { close(entered) })
		<-gate
	}
	fp.exit()
	<-entered

	h.drainStarted()
	sent := make(chan error, 1)
	go func() { sent <- agenttest.SendInput(h.agent, "next", nil) }()
	awaitExitWait(t, h, trap)
	close(gate)
	require.NoError(t, <-sent)
	h.nextProc()
	assert.True(t, h.turnActive(), "the old exit handler did not end the new turn")
	assert.Len(t, h.turnEnds(), 1, "no turn ended with the old exit's error")
}

func TestStopEndsTheRunningTurnAndRemovesTheDirectory(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	fp := h.send("go")
	h.feed(fp, assistantLine(`[`+toolUseBlock("TU-a", "shell_command", `{"command":"sleep 40"}`)+`]`, "tool_use"))
	h.agent.Stop()

	assert.True(t, h.agent.IsStopped())
	assert.True(t, fp.stdin.closed)
	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, ends[0].Completion)
	_, err := os.Stat(h.agent.launch.stateDir)
	assert.True(t, os.IsNotExist(err), "the agent's directory is gone")
	require.NoError(t, h.agent.Wait())

	assert.ErrorContains(t, agenttest.SendInput(h.agent, "after", nil), "stopped")
	assert.ErrorContains(t, h.agent.Interrupt(agent.StopContext{}), "stopped")
	h.agent.Stop() // idempotent
}

func TestStopWithNoProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.Stop()
	assert.Empty(t, h.turnEnds())
	require.NoError(t, h.agent.Wait())
}

func TestClearContextAsksForARestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, err := h.agent.ClearContext()
	assert.ErrorIs(t, err, agent.ErrContextClearUnsupported)
}

func TestRawInputReachesTheRunningProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	userLine := []byte(`{"type":"user","message":{"role":"user","content":[]}}`)
	assert.ErrorContains(t, h.agent.SendRawInput(agent.RawInput{Data: userLine}), "no Amp process")
	fp := h.send("go")
	require.NoError(t, h.agent.SendRawInput(agent.RawInput{Data: userLine}))
	assert.Len(t, fp.lines(), 2)

	// A process that an interrupt signalled takes no new line.
	require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
	assert.ErrorContains(t, h.agent.SendRawInput(agent.RawInput{Data: userLine}), "no Amp process")
	assert.Len(t, fp.lines(), 2)

	h.agent.Stop()
	assert.ErrorIs(t, h.agent.SendRawInput(agent.RawInput{Data: userLine}), errAgentStopped)
}

func TestStderrComesFromTheLastProcess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	assert.Empty(t, h.agent.Stderr())
	fp := h.send("go")
	_, _ = fp.StderrWriterForTest().Write([]byte("Error: boom\n"))
	assert.Equal(t, "Error: boom\n", h.agent.Stderr())
	fp.exit()
	fp.awaitHandled(t)
	assert.Equal(t, "Error: boom\n", h.agent.Stderr(), "the last process's stderr survives its exit")
}

func TestTrimStderrDropsTheCommandPaletteHint(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Error: Thread not found or you don't have access.",
		trimStderr("\nError: Thread not found or you don't have access.\nUse 'feedback: report bug' from the command palette to report it.\n"))
	assert.Empty(t, trimStderr("  \n"))
	assert.Equal(t, "Error: a\nat b", trimStderr("Error: a\r\n\r\n  at b\r\nUse the command palette.\r\n"), "Windows line ends and blank lines go")
	assert.Empty(t, trimStderr(""))
}

// The stderr read of an exited process can wait seconds for the drain, for
// example when an MCP server inherited Amp's stderr and outlives it. The exit
// handler therefore reads it with no lock held, so the agent answers while the
// read waits.
func TestExitHandlerReadsStderrWithNoLockHeld(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var reads, readsUnderLock atomic.Int32
	h.agent.stderrFn = func(*ampProcess) string {
		reads.Add(1)
		if h.agent.mu.TryLock() {
			h.agent.mu.Unlock()
		} else {
			readsUnderLock.Add(1)
		}
		return "Error: boom\n"
	}
	fp := h.send("go")
	h.feed(fp, initLine("T-3"))
	fp.exit()
	fp.awaitHandled(t)

	ends := h.turnEnds()
	require.Len(t, ends, 1)
	assert.Contains(t, decodeRow(t, ends[0].Content)["error"], "Error: boom")
	assert.Equal(t, int32(1), reads.Load(), "the handler reads stderr once")
	assert.Zero(t, readsUnderLock.Load(), "no read waits while the agent's lock is held")
}

func TestDescribeExitStatesTheStderr(t *testing.T) {
	t.Parallel()
	fp := newFakeProc("agent-1", false)
	_, _ = fp.StderrWriterForTest().Write([]byte("Error: API request for getUserInfo failed: 401\n"))
	assert.True(t, strings.HasSuffix(describeExit(fp.ampProcess, fp.Stderr()), "Error: API request for getUserInfo failed: 401"))
}

func TestSteerEchoAtTheUserLine(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-1"))
	lead, err := h.agent.SendInput("first", nil)
	require.NoError(t, err)
	fp := h.nextProc()
	require.NoError(t, agenttest.SteerInput(h.agent, agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: "second"}))
	steer := steerReceiptFromLine(t, fp, 1, "T-1")
	var consumed atomic.Bool
	h.agent.exportFn = func(_ context.Context, threadID string) ([]byte, error) {
		if !consumed.Load() {
			return []byte(`{"id":"` + threadID + `","messages":[{"protocolMessageID":"` + lead.InputID + `","role":"user"}]}`), nil
		}
		return []byte(`{"id":"` + threadID + `","messages":[{"protocolMessageID":"` + lead.InputID + `","role":"user"},{"protocolMessageID":"` + steer.InputID + `","role":"user","meta":{"steer":true}}]}`), nil
	}
	assert.Empty(t, h.sink.SteerResolutions())
	// The native echo shape comes from .tmp/verify-c29/amp/run1.
	h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":[{"type":"text","text":"unrelated"}]}}`)
	h.agent.waitSteerWork()
	assert.Empty(t, h.sink.SteerResolutions())
	consumed.Store(true)
	h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":[{"type":"text","text":"second"}]}}`)
	h.agent.waitSteerWork()
	assert.Equal(t, []agent.SteerResolution{{InputID: "q-1", AttemptID: "att-1", Outcome: agent.SteerOutcomeEchoed, Receipt: steer}}, h.sink.SteerResolutions())
}

type steerLifecycleSink struct {
	agent.ProviderServices
	mu     sync.Mutex
	events []string
}

func (s *steerLifecycleSink) SetTurnState(state agent.TurnState, seq uint64) {
	s.mu.Lock()
	s.events = append(s.events, fmt.Sprintf("turn_active:%t", state.Active))
	s.mu.Unlock()
	s.ProviderServices.SetTurnState(state, seq)
}

func (s *steerLifecycleSink) CaptureSteerResolution(resolution agent.SteerResolution) func() error {
	write := s.ProviderServices.CaptureSteerResolution(resolution)
	return func() error {
		if err := write(); err != nil {
			return err
		}
		s.mu.Lock()
		s.events = append(s.events, "steer-resolution:"+resolution.InputID)
		s.mu.Unlock()
		return nil
	}
}

func (s *steerLifecycleSink) lifecycle() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.events...)
}

func TestSteerAfterEndTurnIsNotRunTwice(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-1"))
	lifecycleSink := &steerLifecycleSink{ProviderServices: h.agent.sink}
	h.agent.sink = lifecycleSink
	var steerID atomic.Value
	h.agent.exportFn = func(_ context.Context, threadID string) ([]byte, error) {
		id, _ := steerID.Load().(string)
		if id == "" {
			return []byte(`{"id":"` + threadID + `","messages":[]}`), nil
		}
		return []byte(`{"id":"` + threadID + `","messages":[{"protocolMessageID":"` + id + `","role":"user","meta":{"steer":true}}]}`), nil
	}
	fp := h.send("first")
	fp.stdin.mu.Lock()
	fp.stdin.beforeWrite = func() { h.feed(fp, textLine("first answer", stopReasonEndTurn)) }
	fp.stdin.mu.Unlock()
	require.NoError(t, agenttest.SteerInput(h.agent, agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: "second"}))
	steer := steerReceiptFromLine(t, fp, 1, "T-1")
	h.agent.waitSteerWork()
	steerID.Store(steer.InputID)
	require.False(t, h.turnActive())
	survivor, ok := any(h.agent).(agent.SteerSurvivor)
	require.True(t, ok)
	assert.True(t, survivor.SteerSurvivesTurnEnd())
	h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":[{"type":"text","text":"second"}]}}`)
	h.agent.waitSteerWork()
	assert.True(t, h.turnActive(), "the echoed steer must hold the queue until its answer ends")
	lifecycle := lifecycleSink.lifecycle()
	matched := false
	for i, event := range lifecycle {
		if strings.HasPrefix(event, "steer-resolution:") {
			matched = true
			require.Positive(t, i)
			assert.Equal(t, "turn_active:true", lifecycle[i-1], "publish the active turn before the echo can release the queue")
		}
	}
	assert.True(t, matched, "steer-resolution lifecycle event must be observed")
	h.feed(fp, textLine("second answer", stopReasonEndTurn))
	h.agent.waitSteerWork()
	assert.Len(t, fp.lines(), 2)
	assert.Equal(t, []agent.SteerResolution{{InputID: "q-1", AttemptID: "att-1", Outcome: agent.SteerOutcomeEchoed, Receipt: steer}}, h.sink.SteerResolutions())
}

func TestAmpSteerWriteFailuresAndPartialIdentity(t *testing.T) {
	t.Parallel()

	t.Run("tracked steer write failure removes unconsumed submission", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withResume("T-1"))
		fp := h.send("initial")
		fp.stdin.mu.Lock()
		fp.stdin.closed = true
		fp.stdin.mu.Unlock()

		_, err := h.agent.SteerInput(agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: "steer"})
		require.ErrorContains(t, err, "deliver the message to amp")
		h.agent.mu.Lock()
		count := len(h.agent.nativeSteers)
		h.agent.mu.Unlock()
		assert.Zero(t, count, "unconsumed tracked steer must be removed after write failure")
	})

	t.Run("untracked steer write failure returns error without panicking", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withResume("T-1"))
		fp := h.send("initial")
		fp.stdin.mu.Lock()
		fp.stdin.closed = true
		fp.stdin.mu.Unlock()

		_, err := h.agent.SteerInput(agent.SteerRequest{Content: "untracked steer"})
		require.ErrorContains(t, err, "deliver the message to amp")
		h.agent.mu.Lock()
		count := len(h.agent.nativeSteers)
		h.agent.mu.Unlock()
		assert.Zero(t, count)
	})

	t.Run("tracked steer write failure after submission was already claimed returns nil", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withResume("T-1"))
		fp := h.send("initial")
		fp.stdin.mu.Lock()
		fp.stdin.beforeWrite = func() {
			h.agent.mu.Lock()
			require.Len(t, h.agent.nativeSteers, 1)
			h.agent.nativeSteers[0].nativeID = "M-claimed"
			h.agent.mu.Unlock()
			fp.stdin.mu.Lock()
			fp.stdin.closed = true
			fp.stdin.mu.Unlock()
		}
		fp.stdin.mu.Unlock()

		receipt, err := h.agent.SteerInput(agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: "claimed"})
		require.NoError(t, err)
		assert.Empty(t, receipt)
		h.agent.mu.Lock()
		require.Len(t, h.agent.nativeSteers, 1)
		assert.Equal(t, "M-claimed", h.agent.nativeSteers[0].nativeID)
		h.agent.mu.Unlock()
	})

	t.Run("partial identity InputID-only and AttemptID-only send untracked", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withResume("T-1"))
		fp := h.send("initial")

		_, err := h.agent.SteerInput(agent.SteerRequest{InputID: "q-only", Content: "steer-1"})
		require.NoError(t, err)
		_, err = h.agent.SteerInput(agent.SteerRequest{AttemptID: "att-only", Content: "steer-2"})
		require.NoError(t, err)
		assert.Len(t, fp.lines(), 3)
		h.agent.mu.Lock()
		count := len(h.agent.nativeSteers)
		h.agent.mu.Unlock()
		assert.Zero(t, count, "partial identity steers must not register tracked submissions")
	})

	t.Run("rememberSteer on exited process returns ErrNoActiveTurn", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, withResume("T-1"))
		exited := newFakeProc(h.agent.agentID, true)
		exited.exit()
		h.agent.mu.Lock()
		h.agent.proc = exited.ampProcess
		h.agent.turn = turnState{active: true}
		generation := h.agent.turnGeneration
		h.agent.mu.Unlock()

		sub, err := h.agent.rememberSteer(exited.ampProcess, "T-1", generation, agent.SteerResolution{
			InputID: "q-1", AttemptID: "att-1",
			Receipt: agent.NativeInputReceipt{SessionID: "T-1", InputID: "M-1"},
		})
		h.agent.mu.Lock()
		h.agent.proc = nil
		h.agent.mu.Unlock()
		exited.Stop()
		assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
		assert.Nil(t, sub)
	})
}

func TestAmpCreateReplyThreadRacingStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	h.agent.createThreadFn = func(context.Context, threadConfiguration) (string, error) {
		close(entered)
		<-release
		return testCreatedThreadID, nil
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := h.agent.SendInput("go", nil)
		errCh <- err
	}()

	ctx := testutil.DeadlineContext(t)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("createThreadFn did not start")
	}
	h.agent.Stop()
	close(release)

	assert.ErrorIs(t, <-errCh, errAgentStopped)
	h.agent.mu.Lock()
	threadID := h.agent.threadID
	locked := h.agent.modeLocked
	h.agent.mu.Unlock()
	assert.Empty(t, threadID)
	assert.False(t, locked)
	assert.Empty(t, h.startedThreads())
	assert.Empty(t, h.sink.SessionIDs())
}

func TestSteerEchoWithAnImageOnlyMessage(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-1"))
	lead, err := h.agent.SendInput("first", nil)
	require.NoError(t, err)
	fp := h.nextProc()
	require.NoError(t, agenttest.SteerInput(h.agent, agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: "", Attachments: []*leapmuxv1.Attachment{{Filename: "image.png", MimeType: "image/png", Data: pngBytes(t, 1, 1)}}}))
	steer := steerReceiptFromLine(t, fp, 1, "T-1")
	h.agent.exportFn = func(_ context.Context, threadID string) ([]byte, error) {
		return []byte(`{"id":"` + threadID + `","messages":[{"protocolMessageID":"` + lead.InputID + `","role":"user"},{"protocolMessageID":"` + steer.InputID + `","role":"user","meta":{"steer":true}}]}`), nil
	}
	h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.test/image"}}]}}`)
	h.agent.waitSteerWork()
	assert.Equal(t, []agent.SteerResolution{{InputID: "q-1", AttemptID: "att-1", Outcome: agent.SteerOutcomeEchoed, Receipt: steer}}, h.sink.SteerResolutions())
}

func TestSteerIgnoresAMalformedEmptyEcho(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withResume("T-1"))
	lead, err := h.agent.SendInput("first", nil)
	require.NoError(t, err)
	fp := h.nextProc()
	require.NoError(t, agenttest.SteerInput(h.agent, agent.SteerRequest{InputID: "q-1", AttemptID: "att-1", Content: ""}))
	steer := steerReceiptFromLine(t, fp, 1, "T-1")
	h.agent.exportFn = func(_ context.Context, threadID string) ([]byte, error) {
		return []byte(`{"id":"` + threadID + `","messages":[{"protocolMessageID":"` + lead.InputID + `","role":"user"},{"protocolMessageID":"` + steer.InputID + `","role":"user","meta":{"steer":true}}]}`), nil
	}
	for _, content := range []string{`[{"type":"text"}]`, `[{"type":"text","text":null}]`, `[{"type":"text","text":7}]`} {
		h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":`+content+`}}`)
	}
	h.agent.waitSteerWork()
	assert.Empty(t, h.sink.SteerResolutions())
	h.feed(fp, `{"type":"user","session_id":"T-1","message":{"role":"user","content":[{"type":"text","text":""}]}}`)
	h.agent.waitSteerWork()
	assert.Equal(t, []agent.SteerResolution{{InputID: "q-1", AttemptID: "att-1", Outcome: agent.SteerOutcomeEchoed, Receipt: steer}}, h.sink.SteerResolutions())
}

func TestAmpIdleInterruptAndIdleProcessExitCloseOpenToolsAndResetSpans(t *testing.T) {
	t.Parallel()

	t.Run("idle interrupt closes open tools and resets spans and progress", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		fp := h.send("run command")
		h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-1","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(fp, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())
		require.Empty(t, h.sink.ClosedSpans())

		require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
		assert.Contains(t, h.sink.ClosedSpans(), "tu-1")
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())

		var foundClosing bool
		for _, m := range h.sink.Messages() {
			if m.Closing && m.SpanID == "tu-1" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
			}
		}
		assert.True(t, foundClosing, "idle interrupt must persist a closing row for the open tool")
	})

	t.Run("idle process exit closes open tools with process exit completion and resets spans", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		fp := h.send("run command")
		h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-2","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(fp, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())
		require.Empty(t, h.sink.ClosedSpans())

		fp.exit()
		fp.awaitHandled(t)

		assert.Contains(t, h.sink.ClosedSpans(), "tu-2")
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())

		var foundClosing bool
		for _, m := range h.sink.Messages() {
			if m.Closing && m.SpanID == "tu-2" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionError, m.Completion)
			}
		}
		assert.True(t, foundClosing, "unexpected idle process exit must close open tools as error")
	})

	t.Run("idle discarding process exit closes open tools and resets spans without persisting rows", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		fp := h.send("run command")
		h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-discard","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(fp, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())
		require.Empty(t, h.sink.ClosedSpans())

		msgsBefore := h.sink.MessageCount()
		h.agent.DiscardOutput()
		fp.exit()
		fp.awaitHandled(t)

		assert.Equal(t, msgsBefore, h.sink.MessageCount(), "discarding exit must persist no closing or turn-end rows")
		assert.Contains(t, h.sink.ClosedSpans(), "tu-discard")
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("idle Stop closes open tools and resets spans and progress", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		fp := h.send("run command")
		h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-stop","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(fp, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())
		require.Empty(t, h.sink.ClosedSpans())

		h.agent.Stop()

		assert.Contains(t, h.sink.ClosedSpans(), "tu-stop")
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())

		var foundClosing bool
		for _, m := range h.sink.Messages() {
			if m.Closing && m.SpanID == "tu-stop" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
			}
		}
		assert.True(t, foundClosing, "idle Stop must persist an interrupted closing row for the open tool")
	})

	t.Run("idle Stop without a live process closes remaining open tools and resets spans and progress", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		h.feed(nil, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-stop-noproc","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(nil, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())
		require.Empty(t, h.sink.ClosedSpans())

		h.agent.Stop()

		assert.Contains(t, h.sink.ClosedSpans(), "tu-stop-noproc")
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())

		var foundClosing bool
		for _, m := range h.sink.Messages() {
			if m.Closing && m.SpanID == "tu-stop-noproc" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
			}
		}
		assert.True(t, foundClosing, "idle Stop without a live process must persist an interrupted closing row for remaining open tools")
	})

	t.Run("concurrent idle interrupt and stdout output serialize without racing", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		fp := h.send("run command")
		h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-race-1","name":"Bash","input":{"cmd":"sleep 30"}}],"stop_reason":"tool_use"}}`)
		h.feed(fp, textLine("still running", stopReasonEndTurn))
		require.False(t, h.turnActive())

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			assert.NoError(t, h.agent.Interrupt(agent.StopContext{}))
		}()
		go func() {
			defer wg.Done()
			h.feed(fp, `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu-race-2","name":"Bash","input":{"cmd":"echo hi"}}],"stop_reason":"tool_use"}}`)
			h.feed(fp, textLine("done", stopReasonEndTurn))
		}()
		wg.Wait()
	})
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, steer := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("steer=%t/mixed=%t", steer, mixed), func(t *testing.T) {
				t.Parallel()
				const threadID = "T-current"
				h := newHarness(t, withResume(threadID))
				dir := h.agent.launch.opts.WorkingDir
				pdf := []*leapmuxv1.Attachment{agenttest.PDFAttachment()}
				receipt, err := h.agent.SendInputForSession("old", "", pdf)
				require.ErrorIs(t, err, agent.ErrInputSessionChanged)
				assert.Empty(t, receipt)
				large := strings.Repeat("a", maxLineContentBytes-80)
				_, err = buildUserLine(large, nil, false, "")
				require.NoError(t, err)
				_, err = h.agent.SendInput(large, pdf)
				require.ErrorContains(t, err, "too large")
				require.Empty(t, h.startedThreads())
				observed := make(chan error, 1)
				h.observeInput = func(data []byte) {
					var line struct {
						Message struct {
							Content []struct{ Text string }
						}
					}
					err := json.Unmarshal(data, &line)
					if err == nil {
						if len(line.Message.Content) == 0 {
							err = errors.New("Amp received an empty user message")
						} else if line.Message.Content[0].Text == "Hold." {
							return
						} else {
							err = agenttest.CheckPDFPrompt(dir, line.Message.Content[0].Text)
						}
					}
					select {
					case observed <- err:
					default:
						t.Error("Amp received an extra PDF input frame")
					}
				}
				var fp *fakeProc
				if steer {
					fp = h.send("Hold.")
					h.feed(fp, initLine(threadID))
				}
				h.agent.mu.Lock()
				originalTurn := h.agent.turnGeneration
				originalReply := h.agent.turn.reply
				h.agent.mu.Unlock()
				agenttest.PDFDispatch(t, dir, mixed, func(text string, files []*leapmuxv1.Attachment) error {
					if steer {
						receipt, err = h.agent.SteerInput(agent.SteerRequest{
							InputID: "queue-pdf", AttemptID: "attempt-pdf", Content: text, Attachments: files,
						})
						assert.Empty(t, receipt, "Amp reports tracked steers at echo")
					} else {
						receipt, err = h.agent.SendInputForSession(threadID, text, files)
					}
					if err != nil {
						assert.Empty(t, receipt)
						h.agent.mu.Lock()
						assert.Empty(t, h.agent.nativeSteers)
						assert.Equal(t, originalTurn, h.agent.turnGeneration)
						assert.Same(t, originalReply, h.agent.turn.reply)
						assert.Equal(t, steer, h.agent.turn.active)
						h.agent.mu.Unlock()
						assert.Empty(t, observed)
						assert.Empty(t, h.sink.SteerResolutions())
					}
					return err
				})
				n := 1
				if steer {
					n++
				} else {
					fp = h.nextProc()
				}
				lines := fp.lines()
				require.Len(t, lines, n)
				require.Len(t, observed, 1)
				require.NoError(t, <-observed)
				line := lines[n-1]
				assert.Equal(t, steer, line["steer"] == true)
				wantReceipt := steerReceiptFromLine(t, fp, n-1, threadID)
				if steer {
					h.agent.mu.Lock()
					submissions := append([]*ampSteerSubmission(nil), h.agent.nativeSteers...)
					h.agent.mu.Unlock()
					require.Len(t, submissions, 1)
					assert.Equal(t, agent.SteerResolution{InputID: "queue-pdf", AttemptID: "attempt-pdf", Receipt: wantReceipt}, submissions[0].resolution)
				} else {
					assert.Equal(t, wantReceipt, receipt)
				}
				input := line["message"].(map[string]any)["content"].([]any)
				if mixed {
					require.Len(t, input, 2)
					assert.Contains(t, input[1].(map[string]any)["text"], "KEEP_TEXT")
				} else {
					require.Len(t, input, 1)
				}
			})
		}
	}
}

func TestPDFSendRefusesUnsafeWorkspaceBeforeUpload(t *testing.T) {
	t.Parallel()
	for _, reuse := range []bool{false, true} {
		t.Run(fmt.Sprintf("reuse=%t", reuse), func(t *testing.T) {
			t.Parallel()
			dir := canonicalTemp(t)
			h := newHarness(t, withWorkingDir(dir))
			var process *fakeProc
			if reuse {
				process = h.send("First.")
				h.feed(process, textLine("Done.", stopReasonEndTurn))
			}
			writeFile(t, filepath.Join(dir, ".amp", "settings.json"), `{"amp.dangerouslyAllowAll": true}`)
			receipt, err := h.agent.SendInput("", []*leapmuxv1.Attachment{agenttest.PDFAttachment()})
			var refused *workspaceBypassError
			require.ErrorAs(t, err, &refused)
			assert.Empty(t, receipt)
			assert.NoDirExists(t, filepath.Join(dir, ".leapmux", "uploads", "pdfs"))
			assert.False(t, h.turnActive())
			if reuse {
				assert.Len(t, h.startedThreads(), 1)
				assert.Len(t, process.lines(), 1)
			} else {
				assert.Empty(t, h.startedThreads())
			}
		})
	}
}

func TestPDFSendRechecksAmpAdmissionAfterUpload(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"stopped", "busy", "replaced session", "unsafe workspace"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			dir := testutil.NewGitRepo(t)
			h := newHarness(t, withWorkingDir(dir), withResume("T-original"))
			var process *fakeProc
			if change == "busy" || change == "replaced session" {
				process = h.send("First.")
				h.feed(process, textLine("Done.", stopReasonEndTurn))
			}
			uploadObserved := false
			t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
				uploadObserved = true
				switch change {
				case "stopped":
					h.agent.Stop()
				case "busy":
					h.agent.ensureTurn()
				case "replaced session":
					h.feed(process, initLine("T-replacement"))
				case "unsafe workspace":
					writeFile(t, filepath.Join(dir, ".amp", "settings.json"), `{"amp.dangerouslyAllowAll": true}`)
				}
			}))
			receipt, err := h.agent.SendInputForSession("T-original", "", []*leapmuxv1.Attachment{agenttest.PDFAttachment()})
			require.True(t, uploadObserved)
			assert.Empty(t, receipt)
			switch change {
			case "stopped":
				assert.ErrorIs(t, err, errAgentStopped)
				assert.Empty(t, h.startedThreads())
			case "busy":
				assert.ErrorIs(t, err, agent.ErrAgentBusy)
				assert.Len(t, process.lines(), 1)
				assert.True(t, h.turnActive(), "the new turn remains active")
			case "replaced session":
				assert.ErrorIs(t, err, agent.ErrInputSessionChanged)
				assert.Len(t, process.lines(), 1)
				assert.False(t, h.turnActive())
			case "unsafe workspace":
				var refused *workspaceBypassError
				assert.ErrorAs(t, err, &refused)
				assert.Empty(t, h.startedThreads())
			}
		})
	}
}

func TestPDFSteerRechecksAmpTurnAfterUpload(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		t.Run(fmt.Sprintf("replaced=%t", replaced), func(t *testing.T) {
			t.Parallel()
			dir := testutil.NewGitRepo(t)
			h := newHarness(t, withWorkingDir(dir), withResume("T-original"))
			process := h.send("First.")
			h.feed(process, initLine("T-original"))
			uploadObserved := false
			t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
				uploadObserved = true
				h.feed(process, textLine("Done.", stopReasonEndTurn))
				if replaced {
					h.agent.ensureTurn()
				}
			}))
			receipt, err := h.agent.SteerInput(agent.SteerRequest{
				InputID: "queue-pdf", AttemptID: "attempt-pdf", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()},
			})
			require.True(t, uploadObserved)
			assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
			assert.Empty(t, receipt)
			assert.Len(t, process.lines(), 1)
			assert.Equal(t, replaced, h.turnActive())
			h.agent.mu.Lock()
			assert.Empty(t, h.agent.nativeSteers)
			h.agent.mu.Unlock()
			assert.Empty(t, h.sink.SteerResolutions())
		})
	}
}

func TestPDFUploadReleasesSendMu(t *testing.T) {
	t.Parallel()

	t.Run("normal turn", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		h := newHarness(t, withWorkingDir(dir), withResume("T-original"))
		lockedDuringUpload := true
		t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
			if h.agent.sendMu.TryLock() {
				lockedDuringUpload = false
				h.agent.sendMu.Unlock()
			}
		}))
		_, err := h.agent.SendInput("Read.", []*leapmuxv1.Attachment{agenttest.PDFAttachment()})
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "PDF upload on normal turn must not hold sendMu")
	})

	t.Run("steer", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		h := newHarness(t, withWorkingDir(dir), withResume("T-original"))
		process := h.send("First.")
		h.feed(process, initLine("T-original"))
		lockedDuringUpload := true
		t.Cleanup(providerkit.BeforeUploadReturnsForTest(dir, func() {
			if h.agent.sendMu.TryLock() {
				lockedDuringUpload = false
				h.agent.sendMu.Unlock()
			}
		}))
		_, err := h.agent.SteerInput(agent.SteerRequest{
			InputID: "queue-pdf", AttemptID: "attempt-pdf", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()},
		})
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "PDF upload on steer must not hold sendMu")
	})
}
