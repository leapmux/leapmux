package service

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedActivityEvent captures one published activity transition emitted by
// OutputHandler.SetActivityPublishedFunc (which feeds Option 1b PrivateEvents
// AgentStateLevel and Needs Attention).
type recordedActivityEvent struct {
	State       leapmuxv1.AgentActivityState
	SettleCause leapmuxv1.AgentSettleCause
	NumToolUses *int32
	SettleSeq   uint64
}

func (e *recordedActivityEvent) GetState() leapmuxv1.AgentActivityState {
	if e == nil {
		return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED
	}
	return e.State
}

func (e *recordedActivityEvent) GetSettleCause() leapmuxv1.AgentSettleCause {
	if e == nil {
		return leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_UNSPECIFIED
	}
	return e.SettleCause
}

func (e *recordedActivityEvent) GetNumToolUses() int32 {
	if e == nil || e.NumToolUses == nil {
		return 0
	}
	return *e.NumToolUses
}

// activityRecorder captures the published activity transitions for watched
// agent IDs. The COUNT is as much the assertion as the values: the state is
// edge-triggered, and a level-emitted version would flood publications on
// every output line and ring the doorbell over and over.
type activityRecorder struct {
	mu     sync.Mutex
	events []*recordedActivityEvent
	agents []string
}

func attachActivityRecorder(h *OutputHandler, agentIDs ...string) *activityRecorder {
	rec := &activityRecorder{}
	var watched map[string]bool
	if len(agentIDs) > 0 {
		watched = make(map[string]bool, len(agentIDs))
		for _, id := range agentIDs {
			watched[id] = true
		}
	}
	prev := h.onActivityPublished
	h.SetActivityPublishedFunc(func(agentID string, decision activityPublishDecision) {
		if len(watched) == 0 || watched[agentID] {
			var toolUses *int32
			if decision.toolUses != nil {
				n := *decision.toolUses
				toolUses = &n
			}
			rec.mu.Lock()
			rec.events = append(rec.events, &recordedActivityEvent{
				State:       decision.state,
				SettleCause: decision.settleCause,
				NumToolUses: toolUses,
				SettleSeq:   decision.settleSeq,
			})
			rec.agents = append(rec.agents, agentID)
			rec.mu.Unlock()
		}
		if prev != nil {
			prev(agentID, decision)
		}
	})
	return rec
}

func (r *activityRecorder) busyStates() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]bool, 0, len(r.events))
	for _, e := range r.events {
		out = append(out, e.GetState() == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING)
	}
	return out
}

func (r *activityRecorder) last() *recordedActivityEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		return nil
	}
	return r.events[len(r.events)-1]
}

func (r *activityRecorder) agentIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.agents...)
}

// settleWindows drives the settle debounce in a test.
//
// The handler holds a WORKING -> not-WORKING publish for settleDelay, so a case
// that asserts a settle has to say WHEN that window closes. Letting the real
// delay run would make the machine that runs the suite decide the outcome, which
// is the reason the handler takes its timer through a seam at all.
//
// A window cannot deliver while holdSettleLocked arms it, because
// holdSettleLocked arms under the entry's mutex and the delivery takes that
// mutex again.
type settleWindows struct {
	t    *testing.T
	mu   sync.Mutex
	open []*heldWindow
}

type heldWindow struct {
	windows *settleWindows
	deliver func()
	// closed covers both ends: delivered, and stopped before it could deliver.
	closed bool
}

func (w *settleWindows) timer(d time.Duration, deliver func()) settleStopper {
	// The fake ignores the delay otherwise, so nothing else would catch a seam
	// invoked with the wrong one. assert and not require: a window can be armed
	// off the test goroutine, where FailNow is undefined.
	assert.Equal(w.t, settleDelay, d, "every window is sized by settleDelay")
	w.mu.Lock()
	defer w.mu.Unlock()
	held := &heldWindow{windows: w, deliver: deliver}
	w.open = append(w.open, held)
	return held
}

// Stop reports whether this window was still open, matching *time.Timer.Stop.
func (h *heldWindow) Stop() bool {
	h.windows.mu.Lock()
	defer h.windows.mu.Unlock()
	if h.closed {
		return false
	}
	h.closed = true
	return true
}

// expire fires every window open right now, but hands the deliveries back
// instead of running them.
//
// time.AfterFunc runs a callback on its own goroutine, so a window FIRES and
// lands later, and a cancel and a re-arm both fit in that gap. A case that needs
// the gap drives the two halves itself; close runs them back to back.
func (w *settleWindows) expire() []func() {
	w.mu.Lock()
	defer w.mu.Unlock()
	deliveries := make([]func(), 0, len(w.open))
	for _, held := range w.open {
		if !held.closed {
			held.closed = true
			deliveries = append(deliveries, held.deliver)
		}
	}
	w.open = nil
	return deliveries
}

// close ends every window open right now, exactly as the delay expiring would.
// It reports how many delivered, so a case can prove a window was open at all
// rather than asserting against a settle that never waited.
func (w *settleWindows) close() int {
	// Outside the lock: each delivery re-derives, which can arm the NEXT window.
	deliveries := w.expire()
	for _, deliver := range deliveries {
		deliver()
	}
	return len(deliveries)
}

// openWindows lists the windows still waiting, so a case can assert that a
// cancel left none rather than that a delivery did not happen.
func (w *settleWindows) openWindows() []*heldWindow {
	w.mu.Lock()
	defer w.mu.Unlock()
	still := make([]*heldWindow, 0, len(w.open))
	for _, held := range w.open {
		if !held.closed {
			still = append(still, held)
		}
	}
	return still
}

// settleFakes remembers the fake already installed on a handler, so holdSettles
// is idempotent. Package-level because the handler cannot carry a test type.
var settleFakes sync.Map // *OutputHandler -> *settleWindows

// holdSettles puts a controllable settle window on h and returns it.
//
// Every handler a test builds gets one from its own constructor, so no case ever
// arms a real settleDelay timer that outlives it. A case that drives the window
// calls this again for the handle, and gets the SAME fake back.
//
// Idempotent, and that is load-bearing rather than tidy. Installing a second
// fake would leave any window already open on the first one stranded: nothing
// can ever fire it, so a settle disappears and close reports zero while a
// spinner is genuinely stuck. The old form was safe only while every case
// happened to call this before any output flowed.
func holdSettles(t *testing.T, h *OutputHandler) *settleWindows {
	t.Helper()
	if v, ok := settleFakes.Load(h); ok {
		return v.(*settleWindows)
	}
	w := &settleWindows{t: t}
	settleFakes.Store(h, w)
	t.Cleanup(func() { settleFakes.Delete(h) })
	h.newSettleTimer = w.timer
	return w
}

// newActivityHandler wires a handler whose process-running check always answers
// true, so a test can drive the other inputs in isolation. `agents` is nil here,
// which the derivation reads as "no process": the fake below replaces that.
func newActivityHandler(t *testing.T, agentID string) (*OutputHandler, *activityRecorder) {
	t.Helper()
	m := NewWatcherManager()
	h := &OutputHandler{watcher: m, processRunning: func(string) bool { return true }}
	rec := attachActivityRecorder(h, agentID)
	holdSettles(t, h)
	return h, rec
}

func TestActivity_TurnOpensAndClosesTheBusyState(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)

	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	// Opening the turn is published at once; the settle waits out its window,
	// because work that resumes inside it never reaches a client as a stop.
	assert.Equal(t, []bool{true}, rec.busyStates())
	require.Equal(t, 1, settles.close(), "the clear opened a settle window")

	assert.Equal(t, []bool{true, false}, rec.busyStates())
	assert.Equal(t, []string{"agent-1", "agent-1"}, rec.agentIDs())
}

func TestActivity_EdgeTriggeredSoARepeatBroadcastsNothing(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")

	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", true)
	h.refreshActivity("agent-1", "agent-1")
	h.refreshActivity("agent-1", "agent-1")

	// A notification-class broadcast pays a snapshot, a marshal and one
	// SendStream per subscribed channel whether or not a tab is on screen. A
	// level-emitted version would do that per output line.
	assert.Equal(t, []bool{true}, rec.busyStates(), "only the transition is published")
}

func TestActivity_FirstIdleIsPublishedEvenThoughFalseIsTheZeroValue(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")

	// Without the "has published" mark, an agent's first genuine settle looks
	// like a no-op against the zero value and never reaches a client.
	h.refreshActivity("agent-1", "agent-1")

	assert.Equal(t, []bool{false}, rec.busyStates())
}

func TestActivityAnOlderControlCancellationKeepsTheReplacementWaiting(t *testing.T) {
	t.Parallel()
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "request", "old-claim")
	h.noteControlRequestAdded("agent-1", "agent-1", "request", "new-claim")
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "request", ClaimToken: "old-claim"})
	require.Zero(t, settles.close())
	require.Equal(t, []bool{true, false}, rec.busyStates())
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "request", ClaimToken: "new-claim"})
	require.Equal(t, []bool{true, false, true}, rec.busyStates())
}

func TestActivity_PendingControlRequestMakesAnAgentIdleMidTurn(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// The agent is blocked on the user, and the user is looking straight at the
	// prompt. Reporting busy there would spin an indicator at somebody who is
	// being asked a question.
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	require.Equal(t, 0, settles.close(), "a prompt publishes at once, so there is no window")
	assert.Equal(t, []bool{true, false}, rec.busyStates())

	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-1"})
	assert.Equal(t, []bool{true, false, true}, rec.busyStates(),
		"answering the prompt hands the turn back")
}

func TestActivity_APromptMidTurnIsWaitingRatherThanIdle(t *testing.T) {
	t.Parallel()

	// The indicator and the close guard need OPPOSITE answers here, which one
	// boolean could not give: the spinner must stop, because the user is looking
	// straight at the prompt, but the turn is still in flight and closing the tab
	// kills it along with every subagent under it.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")

	got := h.AgentActivitySnapshot("agent-1", "agent-1")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER, got.State)
	assert.False(t, got.Working(), "the indicator must not spin at somebody being asked a question")
	assert.True(t, got.InterruptsWork(), "but a close would still kill the turn")

	// No window: only the user can answer a prompt, so no wake can undo this
	// stop. See settleCanResumeLocked.
	assert.Equal(t, 0, settles.close(), "a prompt waits out no window")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		rec.last().GetState(), "and the state reaches the wire, so both surfaces read the same rule")
}

func TestActivity_APromptWithNoTurnBehindItIsPlainIdle(t *testing.T) {
	t.Parallel()

	// A shell task can ask for permission after its agent's turn ended. What a
	// close interrupts there is the task, which the count already reports -- so
	// claiming a turn is waiting would name work that does not exist.
	h, _ := newActivityHandler(t, "agent-1")
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")

	got := h.AgentActivitySnapshot("agent-1", "agent-1")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, got.State)
	assert.False(t, got.InterruptsWork())
}

func TestActivity_DuplicateControlRequestPublishesOnce(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)

	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-unknown"})

	require.Equal(t, 0, settles.close(), "a prompt publishes at once, so there is no window")
	assert.Equal(t, []bool{true, false}, rec.busyStates())
}

func TestActivity_TwoPromptsNeedBothAnswersBeforeWorkResumes(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	h.noteControlRequestAdded("agent-1", "agent-1", "req-2", "")
	require.Equal(t, 0, settles.close(), "a prompt publishes at once, so there is no window")
	require.Equal(t, []bool{true, false}, rec.busyStates())

	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-1"})
	assert.Equal(t, []bool{true, false}, rec.busyStates(), "still blocked on the second prompt")

	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-2"})
	assert.Equal(t, []bool{true, false, true}, rec.busyStates())
}

func TestActivity_DeadProcessIsIdleWhateverElseIsRecorded(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	running := true
	h.processRunning = func(string) bool { return running }

	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// A crash leaves the turn flag set: no envelope arrives to clear it. The
	// process check is what stops a lost agent from showing work forever.
	running = false
	h.refreshActivity("agent-1", "agent-1")

	require.Equal(t, 0, settles.close(), "a dead process resumes nothing, so its settle publishes at once")
	assert.Equal(t, []bool{true, false}, rec.busyStates())
}

func TestActivity_ProcessExitClearsEverythingAndSettles(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	require.Equal(t, 0, settles.close(), "a prompt publishes at once, so there is no window")
	require.Equal(t, []bool{true, false}, rec.busyStates())

	// HandleAgentProcessExit broadcasts no AgentStatusChange, so this is the only
	// signal a client gets that a crashed agent stopped working.
	h.NoteAgentProcessExited("agent-1", nil)
	h.WaitActivityRefreshes()

	// The settle half, which the name promises and nothing else covers: a dead
	// process is IDLE, not still waiting on the prompt it died holding.
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, rec.last().GetState())
	assert.Equal(t, 0, settles.close(), "and a process boundary opens no window")

	// The reset lands synchronously even though its broadcast does not.
	st := h.activityFor("agent-1", "agent-1")
	st.mu.Lock()
	defer st.mu.Unlock()
	assert.False(t, st.turnActive)
	assert.Empty(t, st.pendingControl)
}

func TestActivity_RestartNeverResumesTheOldTurn(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// The old process died mid-turn without an exit handler ever running -- a
	// worker that restarted, a stop that raced the relaunch. The flag is still
	// set, and no envelope is coming to clear it.
	h.NoteAgentProcessStarted("agent-1")

	// The publish is deferred off the caller's lifecycle lock; the state reset
	// itself is not, and is asserted synchronously below.
	assert.Eventually(t, func() bool {
		return len(rec.busyStates()) == 2
	}, time.Second, 5*time.Millisecond)
	assert.Equal(t, []bool{true, false}, rec.busyStates(),
		"a new process owns no turn, so it starts idle")

	st := h.activityFor("agent-1", "agent-1")
	st.mu.Lock()
	defer st.mu.Unlock()
	assert.False(t, st.turnActive, "nothing restores the old process's turn")
	assert.Empty(t, st.pendingControl, "the prompts the dead process was blocked on died with it")
	assert.Nil(t, st.settledToolUses)
}

func TestActivity_RestartWhileBlockedOnAPromptAlsoStartsIdle(t *testing.T) {
	t.Parallel()

	h, _ := newActivityHandler(t, "agent-1")
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")

	h.NoteAgentProcessStarted("agent-1")

	// Nothing will ever answer a prompt whose process is gone, so a retained one
	// would pin the agent idle-because-blocked rather than genuinely idle -- and
	// the next real turn could not report busy through it.
	assert.False(t, h.AgentBusy("agent-1", "agent-1"))
	h.setTurnActive("agent-1", "agent-1", true)
	assert.True(t, h.AgentBusy("agent-1", "agent-1"), "the restarted agent can report a turn again")
}

func TestActivity_SettleCarriesTheToolCountOfTheTurnThatEnded(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)

	h.noteTurnEnded("agent-1", "agent-1", 3, true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close())

	last := rec.last()
	require.NotNil(t, last)
	assert.NotEqual(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, last.GetState())
	require.NotNil(t, last.NumToolUses, "the settle spends the count the turn end recorded")
	assert.Equal(t, int32(3), last.GetNumToolUses())
}

func TestActivity_ZeroToolTurnStaysDistinguishableFromNoCount(t *testing.T) {
	t.Parallel()

	// The client suppresses the alert for a zero-tool turn, so 0 and unset must
	// not collapse: unset means "ring", 0 means "this turn did nothing worth
	// interrupting the user for".
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 0, true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close())

	last := rec.last()
	require.NotNil(t, last.NumToolUses)
	assert.Equal(t, int32(0), last.GetNumToolUses())
}

func TestActivity_ProviderThatReportsNoCountLeavesItUnset(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 0, false)
	h.setTurnActive("agent-1", "agent-1", false)
	// The settle waits out its window, so the count has to be read from the
	// event the window DELIVERS. Read rec.last() before this and it answers with
	// the busy publish, whose count is nil whatever the settle path decides.
	require.Equal(t, 1, settles.close(), "the clear opened the settle window")

	require.Equal(t, []bool{true, false}, rec.busyStates(), "the settle reached the wire")
	assert.Nil(t, rec.last().NumToolUses, "unset, so the client rings rather than guessing 0")
}

func TestActivity_SettleWithNoTurnEndCarriesNoCount(t *testing.T) {
	t.Parallel()

	// A control request arriving mid-turn, and a process exit, both settle the
	// agent without a turn ending. Neither should inherit an earlier turn's
	// count, which would silence an alert the user needs.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)

	// An earlier turn ends and spends its count, so there IS one to inherit.
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 5, true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close())
	require.Equal(t, int32(5), rec.last().GetNumToolUses())

	// The next turn is blocked on a prompt. That settle carries no count, and it
	// publishes at once, because only the user can answer.
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")

	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		rec.last().GetState())
	assert.Nil(t, rec.last().NumToolUses)
}

func TestActivity_NewTurnDropsAnUnspentCount(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.noteTurnEnded("agent-1", "agent-1", 9, true)

	// A fresh turn supersedes whatever the previous one left unspent, so a stale
	// count cannot silence the alert for the turn now starting.
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close(), "the clear opened the settle window")

	require.Equal(t, []bool{true, false}, rec.busyStates())
	assert.Nil(t, rec.last().NumToolUses)
}

// --- The settle debounce window. See settleDelay. ---

func TestActivity_WorkThatResumesInsideTheWindowNeverSettles(t *testing.T) {
	t.Parallel()

	// The window's whole reason. A backgrounded shell completes and the CLI wakes
	// the agent into a new turn; publishing the gap between the two rings the
	// completion sound at the moment the agent starts again.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.setTurnActive("agent-1", "agent-1", false)
	h.setTurnActive("agent-1", "agent-1", true)

	assert.Equal(t, 0, settles.close(), "the wake voided the window")
	assert.Equal(t, []bool{true}, rec.busyStates(),
		"the client was never told the work stopped, so there is nothing to correct")
}

func TestActivity_ASubagentRestartDoesNotSettleTheRoot(t *testing.T) {
	t.Parallel()

	// The same flicker through the registry. A subagent's own shell completes,
	// the CLI restarts that subagent, and the row ends and reopens in one output
	// burst. The root has no turn of its own here, so the row IS its work.
	const rootID = "root-1"
	svc, sink, _ := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	rec := watchActivity(t, svc, rootID)
	settles := holdSettles(t, svc.Output)
	require.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working())

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	assert.Equal(t, 0, settles.close(), "the restart voided the window")
	assert.Empty(t, rec.busyStates(), "the root published nothing at all")
	assert.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working())
}

func TestActivity_AFallThroughPublishSupersedesTheWindow(t *testing.T) {
	t.Parallel()

	// A stop that cannot be resumed publishes at once even while a window runs,
	// and it must take that window with it. A handle left behind is one the NEXT
	// settle adopts. holdSettleLocked finds
	// a window already open, so that settle
	// never opens one of its own, never owns
	// its count, and lands on the leftover
	// of somebody else's deadline.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Len(t, settles.openWindows(), 1, "the clear opened the window this case supersedes")

	// A shell task asks for permission after the turn ended, so the agent is
	// plain idle and only the user can move it. That publishes at once.
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")

	assert.Empty(t, settles.openWindows(), "the publish superseded the window")
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, rec.last().GetState(),
		"a prompt with no turn behind it is plain idle, and that is what lands")

	// The next turn's settle must own its own window and its own count.
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-1"})
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 7, true)
	h.setTurnActive("agent-1", "agent-1", false)

	require.Equal(t, 1, settles.close(), "and opens a window of its own")
	require.NotNil(t, rec.last().NumToolUses, "carrying the count its turn recorded")
	assert.Equal(t, int32(7), rec.last().GetNumToolUses())
}

func TestActivity_ASecondDerivationDoesNotRestartTheWindow(t *testing.T) {
	t.Parallel()

	// The window opens at the edge that stopped the work. A refresh that derives
	// the same stop again is not a second edge, and re-arming there would let a
	// busy registry push a real settle out for as long as it kept mutating.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)
	h.refreshActivity("agent-1", "agent-1")
	h.refreshActivity("agent-1", "agent-1")

	require.Equal(t, 1, settles.close(), "three derivations of one stop, one window")
	assert.Equal(t, []bool{true, false}, rec.busyStates())
}

func TestActivity_AVoidedWindowDropsTheCountItCarried(t *testing.T) {
	t.Parallel()

	// A zero-tool turn ends, work resumes inside the window, and the settle that
	// eventually comes belongs to that work. Keeping the zero would silence it --
	// the same failure AClearThatDoesNotSettleDropsTheCount prevents, reached
	// through the window instead of through the clear.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 0, true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.NotNil(t, unspentToolCount(h, "agent-1"), "the held settle still owns the count")

	// The wake, then a stop that really lasts.
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, 0, settles.close())
	assert.Nil(t, unspentToolCount(h, "agent-1"), "the voided window dropped it")

	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close())
	assert.Nil(t, rec.last().NumToolUses, "so this settle alerts unconditionally")
}

func TestActivity_AProcessBoundaryPublishesWithoutWaiting(t *testing.T) {
	t.Parallel()

	// A dead process resumes nothing, so there is nothing to wait for -- and a
	// window held there would leave a timer to fire after shutdown closed the
	// database it reads.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.NoteAgentProcessExited("agent-1", nil)
	h.WaitActivityRefreshes()

	assert.Equal(t, []bool{true, false}, rec.busyStates(), "the exit lands with no window")
	assert.Equal(t, 0, settles.close(), "and opened none")
}

func TestActivity_ShutdownDropsAWindowStillOpen(t *testing.T) {
	t.Parallel()

	// Shutdown is the redundant guard behind the process exits. A timer that
	// survived shutdown would read the registry and broadcast after the caller
	// closed the database.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	h.CancelHeldSettles()

	assert.Equal(t, 0, settles.close(), "the window was already dropped")
	assert.Equal(t, []bool{true}, rec.busyStates(), "and nothing reached the wire")
}

func TestActivity_ForgettingAnAgentDeliversItsHeldSettle(t *testing.T) {
	t.Parallel()

	// Retiring an agent is the LAST chance a held settle has. A subagent's row
	// closes and the
	// provider retires the
	// child on the next
	// line, which lands
	// inside the window
	// that close opened.
	// Dropping it there
	// loses the settle for
	// good: the entry that
	// held the edge is
	// gone, and no later
	// refresh can find it. The child's tab kept a spinner on a run that ended.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, []bool{true}, rec.busyStates(), "the settle is still waiting")

	h.ForgetActivity("agent-1")

	assert.Equal(t, []bool{true, false}, rec.busyStates(), "the settle landed on the way out")
	assert.Equal(t, 0, settles.close(), "and its window is gone, not left to fire later")
	_, alive := h.activity.Load("agent-1")
	assert.False(t, alive, "the delivery must not leave the entry behind")
}

func TestActivity_AStaleRefreshDoesNotCancelAFresherWindow(t *testing.T) {
	t.Parallel()

	// The ticket guard covers the settle window too, and the ORDER inside
	// refreshActivityFrom is what makes it hold. A refresh that cancels before it
	// checks its ticket takes a fresher window down and then drops itself, so the
	// settle is lost and the tab keeps a spinner nothing will ever clear.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// A process-boundary refresh, parked between taking its ticket and deriving.
	staleSeq := h.activitySeq.Add(1)

	// The turn ends meanwhile, on a fresher ticket, and opens the window.
	h.setTurnActive("agent-1", "agent-1", false)

	// Now the parked one lands, carrying inputs older than that.
	h.refreshActivityFrom("agent-1", "agent-1", nil, staleSeq, settleImmediate)

	require.Equal(t, 1, settles.close(), "the older refresh must leave the window alone")
	assert.Equal(t, []bool{true, false}, rec.busyStates(), "so the settle still lands")
}

func TestActivity_AChildSettleIsHeldAndDeliveredUnderItsOwnID(t *testing.T) {
	t.Parallel()

	// The window is per AGENT, and the delivery has to address the agent it was
	// opened for. A subagent tab shows its own spinner, so a settle delivered
	// under the root's id would leave the child spinning and drop the parent's
	// indicator instead.
	const rootID = "root-1"
	svc, sink, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	rec := watchActivity(t, svc, rootID, childID)
	settles := holdSettles(t, svc.Output)
	// The root owes the user a reply, so only the CHILD settles when the row ends.
	svc.Output.setTurnActive(rootID, rootID, true)

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	assert.Empty(t, rec.agentIDs(), "the child's settle waits out its window")

	require.Equal(t, 1, settles.close(), "one window, for the child alone")

	assert.Equal(t, []string{childID}, rec.agentIDs())
	assert.Equal(t, []bool{false}, rec.busyStates())
	assert.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working(),
		"and the root's turn is untouched")
}

func TestActivity_TreeChildIDsIncludeAChildTheDisplayCapDropped(t *testing.T) {
	t.Parallel()

	// The cap gives up the oldest ACTIVE row when the pool is full, which is
	// exactly why the snapshot answers a missing child from the table instead.
	// So a child can be published BUSY and then vanish from the display list.
	// Enumerating only the listed rows leaves that child spinning forever, on a
	// run that already ended.
	h, _ := newActivityHandler(t, "root-1")
	h.setTurnActive("child-1", "root-1", true)

	// An empty list stands in for the cap having dropped every row.
	assert.Equal(t, []string{"child-1"}, h.treeChildIDs("root-1", nil),
		"the activity map is the one child source the cap cannot truncate")
}

func TestActivity_TreeChildrenUnionTheListAndTheMapWithoutDuplicates(t *testing.T) {
	t.Parallel()

	h, _ := newActivityHandler(t, "root-1")
	h.setTurnActive("child-1", "root-1", true)
	h.setTurnActive("root-1", "root-1", true)
	// A child of a DIFFERENT root must not leak into this tree.
	h.setTurnActive("child-9", "root-2", true)

	rows := []bgtask.Item{
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "a", ChildAgentID: "child-1", Status: bgtask.StatusRunning},
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "b", ChildAgentID: "child-2", Status: bgtask.StatusRunning},
		{RowKey: "c", Status: bgtask.StatusRunning},
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "d", ChildAgentID: "root-1", Status: bgtask.StatusRunning},
	}

	got := h.treeChildIDs("root-1", rows)

	assert.ElementsMatch(t, []string{"child-1", "child-2"}, got)
	assert.Len(t, got, 2, "child-1 is in both sources, and a root is not its own child")
}

func TestActivity_ATurnEndRootsAChildEntryItCreates(t *testing.T) {
	t.Parallel()

	// A subagent's result envelope can arrive before its task_started, so no
	// registry row links it yet and the turn end is the FIRST touch of its
	// entry. An entry created with no root resolves against ITSELF, which asks
	// whether a process named after the child runs. None ever does, so the
	// subagent would read idle for the rest of its run.
	h, _ := newActivityHandler(t, "child-1")
	h.noteTurnEnded("child-1", "root-1", 2, true)

	assert.Equal(t, "root-1", h.resolveRoot("child-1", ""),
		"the turn end records the feeding process like every other mutator")
}

func TestActivity_AChildTurnEndLeavesTheRootWorking(t *testing.T) {
	t.Parallel()

	// The main tab's thinking indicator reads the ROOT's activity, and a
	// subagent is one step of the root's turn. A child that ended its own turn
	// must not settle the root: the root still owes the user a reply, and
	// dropping the spinner there says it finished while the root still runs.
	h, rec := newActivityHandler(t, "root-1")
	settles := holdSettles(t, h)
	h.setTurnActive("root-1", "root-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// What a child sink does at its own turn end: it records the count against
	// the CHILD, and any turn flag it publishes identifies the CHILD too.
	h.noteTurnEnded("child-1", "root-1", 4, true)
	h.setTurnActive("child-1", "root-1", false)

	assert.Equal(t, []bool{true}, rec.busyStates(), "the root published no settle")
	// The window would SWALLOW a wrong settle, so an unchanged wire is not on its
	// own proof that the root's derivation stayed WORKING.
	require.Equal(t, 0, settles.close(), "and opened no window on the root either")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		h.AgentActivitySnapshot("root-1", "root-1").State)

	// And the count stays the child's. The root's own settle carries none,
	// because no turn end of the ROOT's recorded one -- which is what tells the
	// client to ring rather than to read a zero.
	h.setTurnActive("root-1", "root-1", false)
	require.Equal(t, 1, settles.close(), "the root's own clear is the settle that waits")
	require.Equal(t, []bool{true, false}, rec.busyStates())
	assert.Nil(t, rec.last().NumToolUses, "a child's count belongs to the child's settle")
}

func TestCountActiveBackgroundTasks(t *testing.T) {
	t.Parallel()

	rows := []bgtask.Item{
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "a", ChildAgentID: "child-1", Status: bgtask.StatusSucceeded},
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "b", ChildAgentID: "child-2", Status: bgtask.StatusRunning},
		{Role: bgtask.RoleTaskOutcome, RowKey: "c", Status: bgtask.StatusPending},
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "d", ChildAgentID: "child-3", Status: bgtask.StatusPaused},
	}

	// A ROOT counts every descendant's row; that roll-up is what the root tab has
	// always meant.
	assert.Equal(t, int32(2), countActiveBackgroundTasks(rows, ""))
	// A CHILD counts only its own -- counting the root's whole registry kept a
	// finished subagent spinning for as long as any SIBLING ran.
	assert.Equal(t, int32(0), countActiveBackgroundTasks(rows, "child-1"), "its row finished")
	assert.Equal(t, int32(1), countActiveBackgroundTasks(rows, "child-2"))
	assert.Equal(t, int32(0), countActiveBackgroundTasks(rows, "child-3"), "its row is paused")
	assert.Equal(t, int32(0), countActiveBackgroundTasks(rows, "child-unknown"), "no row means no run")
	assert.Equal(t, int32(0), countActiveBackgroundTasks(nil, ""))
}

// --- The registry inputs, against a real store -----------------------------
//
// The tests above drive the in-memory inputs with no database, so the
// background-task input of the derivation -- the one that carries the root/child
// split -- never runs there. These wire the real registry.

// setupActivityRegistryTest gives a root, one linked child and a handler whose
// process check answers true, so the registry is the only input that moves.
func setupActivityRegistryTest(t *testing.T) (*Service, agent.ProviderServices, string, string) {
	t.Helper()
	svc, _, childID, rootID := setupChildAgentTest(t)
	// A running process is a precondition of every busy answer, and this suite
	// is about what the registry says. The real check reads the agent manager,
	// which holds no subprocess in a test.
	svc.Output.processRunning = func(string) bool { return true }
	return svc, newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX), rootID, childID
}

// unspentToolCount reads the count waiting for an agent's next settle. The
// latch is the mechanism behind NumToolUses, and reading it directly lets a case
// pin WHICH settle may spend it without having to drive the settle itself.
func unspentToolCount(h *OutputHandler, agentID string) *int32 {
	st := h.activityFor(agentID, "")
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.settledToolUses
}

func TestActivity_ARootCountsTheRunningRowsTheCapHid(t *testing.T) {
	t.Parallel()

	// Active rows are never evicted past the cap, so every running subagent
	// stays in the display list and counts toward root activity until process exit.
	svc, sink, childID := setupRunningSubagent(t, "root-1", bgtask.StatusRunning)

	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.True(t, hasRegistryRowFor(displayed, childID),
		"an active row is never dropped from the display list")

	got := svc.Output.AgentActivitySnapshot("root-1", "root-1")

	assert.True(t, got.Working(), "the subagent is still running")
	assert.Equal(t, int32(bgtask.MaxTasks+1), got.ActiveTasks,
		"all running rows count toward root activity")

	svc.Output.MarkAgentBackgroundTasksExited("root-1", false)
	assert.Equal(t, int32(0), svc.Output.AgentActivitySnapshot("root-1", "root-1").ActiveTasks,
		"the process exit closes all running rows, clearing the active count")
}

func TestActivity_APausedRowHiddenByTheCapStaysIdle(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-paused", ProviderChildKey: "task-paused", Title: "Paused child"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-paused", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "Paused child", Status: bgtask.StatusPaused,
	}))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)

	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.True(t, hasRegistryRowFor(displayed, childID), "paused non-final row is not evicted")
	assert.Equal(t, int32(0), svc.Output.hiddenActiveTasks("root-1"))
	assert.Equal(t, int32(bgtask.MaxTasks), svc.Output.AgentActivitySnapshot("root-1", "root-1").ActiveTasks)
	assert.Equal(t, int32(0), svc.Output.AgentActivitySnapshot(childID, "root-1").ActiveTasks)
}

func TestActivity_AReadmittedRowStopsBeingCountedTwice(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	upsertChild := func(title string) {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask,

			RowKey: "task-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
			Title: title, Status: bgtask.StatusRunning,
		}))
	}
	upsertChild("SCAN")
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.Equal(t, int32(0), svc.Output.hiddenActiveTasks("root-1"), "active rows are never hidden by the cap")
	require.Equal(t, int32(bgtask.MaxTasks+1),
		svc.Output.AgentActivitySnapshot("root-1", "root-1").ActiveTasks)

	// Repeated updates on an active row past MaxTasks keep the count exact.
	upsertChild("SCAN two")
	upsertChild("SCAN three")

	assert.Equal(t, int32(0), svc.Output.hiddenActiveTasks("root-1"))
	assert.Equal(t, int32(bgtask.MaxTasks+1),
		svc.Output.AgentActivitySnapshot("root-1", "root-1").ActiveTasks,
		"65 subagents run with no double-counting across updates")
}

func TestActivity_AStaleDerivationDoesNotLatchOverAFresherOne(t *testing.T) {
	t.Parallel()
	// Two refreshes for one agent derive from registry reads taken at different
	// moments, and neither holds a lock across the derivation. Without the
	// ticket the slower reader publishes LAST and its older answer wins.
	//
	// The edge trigger then makes that permanent: the next genuine change
	// compares equal to what the stale publish recorded, so nothing is sent. The
	// tab keeps no spinner for the whole turn AND misses its settle.
	svc, sink, rootID, _ := setupActivityRegistryTest(t)

	// The slow refresh, up to the point where it holds its inputs but has not
	// published. Taking the ticket and reading the rows is exactly what
	// refreshActivity does before it derives, so this is that refresh parked
	// mid-flight -- driven directly, because a seam that parks the FIRST
	// derivation cannot tell which caller it caught.
	staleSeq := svc.Output.activitySeq.Add(1)
	// An empty list is what that read returned: it happened before any task of
	// this root's existed.
	var staleRows []bgtask.Item
	stale := svc.Output.activitySnapshotFrom(rootID, rootID, staleRows)
	require.False(t, stale.Working(), "the slow refresh would derive idle from what it read")

	// A task starts and publishes busy while that refresh is still in flight.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "row-shell", Kind: bgtask.KindShell,
		Title: "npm run build", Status: bgtask.StatusRunning,
	}))
	require.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working(),
		"the running task makes the agent busy")

	// Now the slow refresh finishes, carrying its older rows.
	svc.Output.refreshActivityFrom(rootID, rootID, staleRows, staleSeq, settleHeld)

	st := svc.Output.activityFor(rootID, rootID)
	st.mu.Lock()
	published, hasPublished := st.published, st.hasPublished
	st.mu.Unlock()
	require.True(t, hasPublished)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, published,
		"the older derivation must not overwrite the answer a fresher one already published")
}

func TestActivity_ShutdownJoinsTheDeferredTreeRefresh(t *testing.T) {
	t.Parallel()
	// resetAgentActivity publishes on its own goroutine, so a relaunch is not
	// stalled behind a slow watcher. Nothing joined that goroutine, so the
	// refresh could still be reading the registry and broadcasting after
	// Shutdown returned and the caller closed the database.
	svc, _, rootID, _ := setupActivityRegistryTest(t)

	var calls atomic.Int32
	parked, release := make(chan struct{}), make(chan struct{})
	// Only the FIRST derivation parks. refreshActivityTree asks once for the
	// root and once per child, and sync.Once would block the second caller
	// instead of letting it through.
	svc.Output.processRunning = func(string) bool {
		if calls.Add(1) == 1 {
			close(parked)
			<-release
		}
		return false
	}

	svc.Output.NoteAgentProcessExited(rootID, nil)
	<-parked

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.Shutdown()
	}()
	select {
	case <-done:
		t.Fatal("Shutdown returned while a deferred activity refresh was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-done
}

func TestActivity_AClearThatDoesNotSettleDropsTheCount(t *testing.T) {
	t.Parallel()

	// The count describes the turn that ENDED, and only the settle that turn's
	// own clear produces may spend it.
	//
	// Here a shell task from an earlier turn is still running, so this turn's
	// clear settles nothing. The settle arrives later, when that task ends, and
	// it belongs to the task rather than to the zero-tool turn. Spending the
	// stale 0 there makes the client suppress the alert, so the user never
	// learns the long task finished.
	svc, sink, rootID, _ := setupActivityRegistryTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "row-shell", Kind: bgtask.KindShell,
		Title: "npm run build", Status: bgtask.StatusRunning,
	}))

	svc.Output.setTurnActive(rootID, rootID, true)
	svc.Output.noteTurnEnded(rootID, rootID, 0, true)
	svc.Output.setTurnActive(rootID, rootID, false)

	require.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working(),
		"the shell task holds the agent past its own turn end")
	assert.Nil(t, unspentToolCount(svc.Output, rootID),
		"the settle the shell task causes belongs to the task, so it must alert")
}

// setupRunningSubagent builds a root whose single subagent row is open, which is
// where most of the cases below start. The row's status is the one input that
// varies, so it is the one parameter.
//
// The caller may replace processRunning afterwards: this leaves it answering
// true, so a case drives the registry inputs in isolation.
func setupRunningSubagent(
	t *testing.T, rootID string, status bgtask.Status,
) (*Service, agent.ProviderServices, string) {
	t.Helper()
	svc, sink := setupRootSink(t, rootID)
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "SCAN", Status: status,
	}))
	return svc, sink, childID
}

// unspentTurnActive reads the turn flag an entry still holds, which for a collab
// child is what its input queue follows.
func unspentTurnActive(h *OutputHandler, agentID string) bool {
	v, ok := h.activity.Load(agentID)
	if !ok {
		return false
	}
	st := v.(*agentActivity)
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.turnActive
}

// watchActivity attaches a recorder to a service-backed test, so a case can
// assert what activity transitions were published rather than only what a
// snapshot read derives.
func watchActivity(t *testing.T, svc *Service, agentIDs ...string) *activityRecorder {
	t.Helper()
	return attachActivityRecorder(svc.Output, agentIDs...)
}

func TestActivity_TheLastBackgroundTaskSettlesTheAgent(t *testing.T) {
	t.Parallel()

	// The other end of AClearThatDoesNotSettleDropsTheCount, which stops at the
	// unspent count. A turn that leaves a shell task running rings nothing, and
	// the ring the user waits for is the one that task's END produces. Without
	// this the whole path is asserted up to the last hop and never through it.
	// setupRootSink, not setupActivityRegistryTest: the latter leaves a running
	// subagent row behind, and a second live row means the shell task's close is
	// never the LAST one.
	const rootID = "root-1"
	svc, sink := setupRootSink(t, rootID)
	svc.Output.processRunning = func(string) bool { return true }
	rec := watchActivity(t, svc, rootID)
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	require.Equal(t, []bool{true}, rec.busyStates())
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "row-shell", Kind: bgtask.KindShell,
		Title: "npm run build", Status: bgtask.StatusRunning,
	}))

	svc.Output.noteTurnEnded(rootID, rootID, 4, true)
	svc.Output.setTurnActive(rootID, rootID, false)
	assert.Equal(t, []bool{true}, rec.busyStates(),
		"the shell task holds the agent past its own turn end, so nothing rings yet")
	require.Equal(t, 0, settles.close(), "and no window is waiting to ring it late either")

	require.NoError(t, sink.CloseBackgroundTask("row-shell", bgtask.StatusSucceeded))
	require.Equal(t, 1, settles.close(), "the last task's close opened the settle window")

	require.Equal(t, []bool{true, false}, rec.busyStates(), "the last task ends the work")
	assert.Nil(t, rec.last().NumToolUses,
		"the settle belongs to the task, not to the turn, so it alerts unconditionally")
}

func TestActivity_AnEarlierBackgroundTaskSettlesNothing(t *testing.T) {
	t.Parallel()

	// LAST, not any. A task that ends while a sibling runs moved nothing the
	// user is waiting for, and ringing there is the same early alert the
	// subagent rule exists to prevent.
	const rootID = "root-1"
	svc, sink := setupRootSink(t, rootID)
	svc.Output.processRunning = func(string) bool { return true }
	rec := watchActivity(t, svc, rootID)
	settles := holdSettles(t, svc.Output)
	for _, rowKey := range []string{"row-shell-1", "row-shell-2"} {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: rowKey, Kind: bgtask.KindShell,
			Title: rowKey, Status: bgtask.StatusRunning,
		}))
	}
	require.Equal(t, []bool{true}, rec.busyStates())

	require.NoError(t, sink.CloseBackgroundTask("row-shell-1", bgtask.StatusSucceeded))

	// The window would SWALLOW a wrong settle, so "nothing was published" alone
	// no longer distinguishes "no settle derived" from "a settle is waiting".
	assert.Equal(t, 0, settles.close(), "one of two tasks ending opens no window")
	assert.Equal(t, []bool{true}, rec.busyStates(), "one of two tasks ending is not a settle")
	assert.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working())
}

func TestActivity_AClearThatSettlesStillSpendsTheCount(t *testing.T) {
	t.Parallel()

	// The other half of the rule: when the clear DOES settle the agent, the
	// count reaches that settle. Dropping it here would ring the completion
	// sound for every turn that used no tool, which is the case it exists to
	// suppress.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 0, true)
	h.setTurnActive("agent-1", "agent-1", false)
	// The clear runs while the settle it produced still waits, so the count has
	// to survive the window. Clearing it there made every ordinary turn end ring,
	// zero-tool turns included.
	require.Equal(t, 1, settles.close())

	last := rec.last()
	require.NotNil(t, last)
	assert.NotEqual(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, last.GetState())
	require.NotNil(t, last.NumToolUses, "the settle this clear produced spends the count")
	assert.Equal(t, int32(0), last.GetNumToolUses())
}

func TestActivity_RootRollsUpDescendantsAndAChildReadsOnlyItsOwnRow(t *testing.T) {
	t.Parallel()

	svc, sink, rootID, childID := setupActivityRegistryTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "row-key-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "child task", Status: bgtask.StatusRunning,
	}))

	// A subagent's registry row IS its run, so the child needs no turn of its
	// own. The root rolls the same row up: its tab has always meant "anything
	// under me is working".
	root := svc.Output.AgentActivitySnapshot(rootID, rootID)
	assert.True(t, root.Working(), "a running descendant makes the root busy with no turn of its own")
	assert.Equal(t, int32(1), root.ActiveTasks)
	child := svc.Output.AgentActivitySnapshot(childID, rootID)
	assert.True(t, child.Working())
	assert.Equal(t, int32(1), child.ActiveTasks)
}

func TestActivity_AFinishedChildIsIdleWhileASiblingKeepsRunning(t *testing.T) {
	t.Parallel()

	svc, sink, rootID, childID := setupActivityRegistryTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "row-key-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "child task", Status: bgtask.StatusRunning,
	}))
	siblingID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-2", ProviderChildKey: "row-key-2", Title: "sibling task"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "row-key-2", Kind: bgtask.KindSubagent, ChildAgentID: siblingID,
		Title: "sibling task", Status: bgtask.StatusRunning,
	}))

	require.NoError(t, sink.CloseBackgroundTask("row-key-1", bgtask.StatusSucceeded))

	// Counting the root's whole registry for a child was the bug this split
	// exists to prevent: it kept a finished subagent spinning for as long as any
	// sibling ran.
	child := svc.Output.AgentActivitySnapshot(childID, rootID)
	assert.False(t, child.Working(), "a child whose own row ended is done, whatever its siblings do")
	assert.True(t, svc.Output.AgentActivitySnapshot(siblingID, rootID).Working())
	root := svc.Output.AgentActivitySnapshot(rootID, rootID)
	assert.True(t, root.Working(), "the root still rolls up the sibling")
	assert.Equal(t, int32(1), root.ActiveTasks, "the finished row drops out of the count")
}

func TestActivity_ChildIsIdleWhenTheFeedingProcessIsGone(t *testing.T) {
	t.Parallel()

	svc, sink, rootID, childID := setupActivityRegistryTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "row-key-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "child task", Status: bgtask.StatusRunning,
	}))
	// A child owns no process. Both paths ask about the root, because a child tab
	// is working only while the process feeding it runs -- and a crash leaves
	// registry rows that never reached a final status.
	svc.Output.processRunning = func(string) bool { return false }

	child := svc.Output.AgentActivitySnapshot(childID, rootID)
	assert.False(t, child.Working())
	assert.Equal(t, int32(1), child.ActiveTasks, "the count still reports the stranded row")
	assert.False(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working())
}

func TestAgentToProto_CarriesTheDerivedActivity(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, rootID, childID := setupActivityRegistryTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "row-key-1", Kind: bgtask.KindSubagent, ChildAgentID: childID,
		Title: "child task", Status: bgtask.StatusRunning,
	}))

	// The hydration path. A tab watching in NOTIFY mode gets no catch-up replay,
	// so a list read is the only place it learns the current value -- and both
	// close guards start from a list read.
	rootRow, err := svc.Queries.GetAgentByID(ctx, rootID)
	require.NoError(t, err)
	rootInfo := svc.agentToProto(&rootRow, agentLiveness{running: true}, nil)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, rootInfo.GetActivityState())
	assert.Equal(t, int32(1), rootInfo.GetActiveBackgroundTasks())

	childRow, err := svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	childInfo := svc.agentToProto(&childRow, agentLiveness{}, nil)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, childInfo.GetActivityState(),
		"a child is working while its own row runs")
	assert.Equal(t, int32(1), childInfo.GetActiveBackgroundTasks())

	require.NoError(t, sink.CloseBackgroundTask("row-key-1", bgtask.StatusSucceeded))
	childRow, err = svc.Queries.GetAgentByID(ctx, childID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.agentToProto(&childRow, agentLiveness{}, nil).GetActivityState())

	// The third state reaches the wire too. It is the one a close guard reading
	// a single "is it working" boolean could not see, so a list read that
	// flattened it back to IDLE would let a mid-turn tab close unwarned.
	svc.Output.setTurnActive(rootID, rootID, true)
	svc.Output.noteControlRequestAdded(rootID, rootID, "req-1", "")
	rootRow, err = svc.Queries.GetAgentByID(ctx, rootID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.agentToProto(&rootRow, agentLiveness{running: true}, nil).GetActivityState())
}

// --- The terminal half of the close guard ----------------------------------

// TestInspectTerminalProcesses_OmitsWhatItCannotWarnAbout pins the handler's
// contract at the boundary the guard reads.
//
// Four situations answer alike, and they have to: the terminal sits idle, its
// shell exited, the PTY has not spawned yet, or the Worker no longer holds the
// id. These cases give the close guard a confirmed empty process list. A scan
// failure instead reports that the Worker could not check the activity.
func TestInspectTerminalProcesses_OmitsWhatItCannotWarnAbout(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure, &leapmuxv1.InspectTerminalProcessesRequest{
		// A blank id, and one no PTY was ever started for.
		TerminalIds: []string{"", "no-such-terminal"},
	}, w)

	assert.Empty(t, w.errors, "the Worker holds no shell for these ids")
	var resp leapmuxv1.InspectTerminalProcessesResponse
	lastResponse(t, w, &resp)
	assert.Empty(t, resp.GetTerminals())
}

// TestActivity_AChildStaysBusyAfterTheCapDropsItsRow is the boundary the display
// list cannot answer on its own.
//
// The registry cap gives up its oldest ACTIVE row when the pool is full of
// running work, so a subagent that still runs can be missing from the list.
// Reading that as idle drops the spinner and hides the Interrupt button on a run
// the user can watch happening -- the load-bearing case, because the button is
// how they cancel it.
func TestActivity_AChildStaysBusyAfterTheCapDropsItsRow(t *testing.T) {
	t.Parallel()

	svc, sink, childID := setupRunningSubagent(t, "root-1", bgtask.StatusRunning)
	before := svc.Output.AgentActivitySnapshot(childID, "root-1")
	require.True(t, before.Working(), "the child is running before the cap moves")
	require.Equal(t, int32(1), before.ActiveTasks)

	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.True(t, hasRegistryRowFor(displayed, childID),
		"an active child row is never dropped from the display list")

	after := svc.Output.AgentActivitySnapshot(childID, "root-1")

	assert.True(t, after.Working(), "the active child remains busy")
	assert.Equal(t, int32(1), after.ActiveTasks)
}

// The mirror. The table fallback must not resurrect a subagent that really
// finished, or a closed child tab would spin for the life of the session.
func TestActivity_AFinishedChildStaysIdlePastTheCap(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "root-1")
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)

	got := svc.Output.AgentActivitySnapshot(childID, "root-1")

	assert.False(t, got.Working())
	assert.Zero(t, got.ActiveTasks)
}

// An agent id that owns no registry row at all -- a child whose spawn never
// reached the registry, or one the caller made up -- is idle, not an error.
func TestActivity_AChildWithNoRowAnywhereIsIdle(t *testing.T) {
	t.Parallel()

	svc, _ := setupRootSink(t, "root-1")
	svc.Output.processRunning = func(string) bool { return true }

	got := svc.Output.AgentActivitySnapshot("never-spawned", "root-1")

	assert.False(t, got.Working())
	assert.Zero(t, got.ActiveTasks)
}

func TestHasRegistryRowFor(t *testing.T) {
	t.Parallel()

	rows := []bgtask.Item{
		{
			Role:   bgtask.RoleChildTask,
			RowKey: "a", ChildAgentID: "child-1", Status: bgtask.StatusSucceeded},
		{RowKey: "b", Status: bgtask.StatusRunning},
	}

	// "This child's row says finished" and "the list cannot say" are different
	// facts, and only the second one may fall through to the table. A finished
	// row that re-read the store on every snapshot would put a query on the
	// settle path of every closed subagent.
	assert.True(t, hasRegistryRowFor(rows, "child-1"), "a finished row is still an answer")
	assert.False(t, hasRegistryRowFor(rows, "child-2"), "no row for this child at all")
	// A shell task carries no child agent id, so a blank query would match the
	// first one and report an answer the list never gave.
	assert.False(t, hasRegistryRowFor(rows, ""), "an empty id is nobody's row")
	assert.False(t, hasRegistryRowFor(nil, "child-1"))
}

func TestActivity_AChildIsIdleWhenThereIsNoStoreToAsk(t *testing.T) {
	t.Parallel()

	// The in-memory handler owns no queries, and the child miss path runs before
	// anything else can stop it. Reporting idle is the same stance
	// backgroundTaskRows takes for a failed read: a wrong busy strands a tab the
	// user can no longer close by any route.
	h, rec := newActivityHandler(t, "child-1")

	got := h.AgentActivitySnapshot("child-1", "root-1")

	assert.False(t, got.Working())
	assert.Zero(t, got.ActiveTasks)
	assert.Empty(t, rec.busyStates(), "a read publishes nothing")
}

func TestActivity_APendingChildRowCountsAsWorkPastTheCap(t *testing.T) {
	t.Parallel()

	// A subagent that the agent spawned but that never reported yet is PENDING, and
	// that is the state it sits in for the whole window where the user is most
	// likely to close the tab by accident. The fallback has to treat it as work,
	// not just `running`.
	svc, sink, childID := setupRunningSubagent(t, "root-1", bgtask.StatusPending)
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	displayed, err := svc.Output.LoadBackgroundTasks(context.Background(), "root-1")
	require.NoError(t, err)
	require.True(t, hasRegistryRowFor(displayed, childID), "a pending child row stays displayed past the cap")

	got := svc.Output.AgentActivitySnapshot(childID, "root-1")

	assert.True(t, got.Working())
	assert.Equal(t, int32(1), got.ActiveTasks)
}

func TestActivity_AChildTurnFlagKeepsTheCountItsTurnEndRecorded(t *testing.T) {
	t.Parallel()

	// A collab child publishes SetTurnState on its OWN sink, because the input
	// queue follows that flag and a child owns a queue of its own. The publish
	// must not touch the settle count: activityStateLocked answers a child from
	// its registry row and never reads the flag, so the refresh cannot spend the
	// count, and clearing it would only destroy what PersistTurnEnd recorded one
	// call earlier. The child's settle then reports no tool count at all, and a
	// client that reads a missing count alerts unconditionally.
	h, _ := newActivityHandler(t, "root-1")
	h.setTurnActive("child-1", "root-1", true)
	h.noteTurnEnded("child-1", "root-1", 4, true)

	h.setTurnActive("child-1", "root-1", false)
	require.NotNil(t, unspentToolCount(h, "child-1"),
		"the child's clear must not discard the count its own turn end recorded")
	assert.Equal(t, int32(4), *unspentToolCount(h, "child-1"))

	// A new turn supersedes the accepted end of the previous generation.
	h.setTurnActive("child-1", "root-1", true)
	assert.Nil(t, unspentToolCount(h, "child-1"))
	activity := h.activityFor("child-1", "root-1")
	activity.mu.Lock()
	defer activity.mu.Unlock()
	assert.False(t, activity.acceptedTurnEnd)
}

func TestActivity_ARootTurnFlagStillOwnsTheCount(t *testing.T) {
	t.Parallel()

	// The counterpart to the child rule above: a ROOT's flag keeps both effects.
	// A fresh turn supersedes an unspent count, and a clear whose refresh could
	// not spend it drops it so the settle that eventually comes alerts rather
	// than reading a stale zero.
	h, _ := newActivityHandler(t, "agent-1")
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 7, true)
	require.NotNil(t, unspentToolCount(h, "agent-1"))

	h.setTurnActive("agent-1", "agent-1", true)
	assert.Nil(t, unspentToolCount(h, "agent-1"), "a fresh turn supersedes an unspent count")
}

// --- What a Stop cannot recall. See agentActivity.settleGen. ---

func TestActivity_ALateCallbackDoesNotStealTheNextWindow(t *testing.T) {
	t.Parallel()

	// time.AfterFunc runs a callback on its own goroutine, so a window FIRES and
	// lands later. A cancel and a re-arm both fit in that gap, and the spent
	// callback then owns a handle that belongs to a window it never opened.
	// Without the generation token it clears that handle and publishes at once, so
	// the SECOND stop skips its whole window. That is the early completion sound
	// this file exists to remove, reached the long way round.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	deliveries := settles.expire()
	require.Len(t, deliveries, 1, "the clear opened one window, and it has now fired")

	// Work resumes and stops again inside the gap, which voids the first settle
	// and opens a SECOND window.
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	deliveries[0]()

	assert.Equal(t, []bool{true}, rec.busyStates(), "the spent callback published nothing")
	require.Equal(t, 1, settles.close(), "the second window still owns the delivery")
	assert.Equal(t, []bool{true, false}, rec.busyStates())
	// A window holds one activityRefreshes count, released by whichever of the
	// cancel and the callback got there. A missing release parks Shutdown for
	// good; a double release panics. This returns at once when they balance.
	h.WaitActivityRefreshes()
}

func TestActivity_ALateCallbackDoesNotResurrectAForgottenAgent(t *testing.T) {
	t.Parallel()

	// ForgetActivity cannot recall a callback that already fired. Before the
	// token, that
	// callback called
	// activityFor,
	// whose
	// LoadOrStore
	// MINTED a
	// replacement
	// entry for the
	// agent just
	// retired. It
	// broadcast for a
	// closed tab, and
	// nothing ever
	// reaped that
	// entry, because
	// the one cleanup
	// that deletes it
	// already ran.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	deliveries := settles.expire()
	require.Len(t, deliveries, 1)

	// The tab closes while that callback is on its way. The settle it was
	// carrying lands here, on the way out.
	h.ForgetActivity("agent-1")
	require.Equal(t, []bool{true, false}, rec.busyStates())

	deliveries[0]()

	assert.Equal(t, []bool{true, false}, rec.busyStates(), "the spent callback published nothing")
	_, alive := h.activity.Load("agent-1")
	assert.False(t, alive, "and minted no replacement entry for a retired agent")
	h.WaitActivityRefreshes()
}

func TestActivity_AResumeThatRacesTheDeliveryStillDropsTheCount(t *testing.T) {
	t.Parallel()

	// The count-void has to key on the SETTLE, not on the timer handle. The
	// delivery
	// releases
	// that
	// handle
	// before it
	// re-derives,
	// so a
	// resume
	// that lands
	// in between
	// found a
	// nil handle
	// and kept
	// the count.
	// A
	// zero-tool
	// turn then
	// left a
	// zero
	// behind,
	// and the
	// client
	// suppresses
	// a zero. The background task
	// still running finished later in silence.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteTurnEnded("agent-1", "agent-1", 0, true)
	h.setTurnActive("agent-1", "agent-1", false)
	require.NotNil(t, unspentToolCount(h, "agent-1"), "the held settle still owns the count")

	// The window fires, so deliverHeldSettle releases the handle and then
	// re-derives. The work comes back in that gap. Setting the flag directly is
	// what makes the gap reachable. A
	// provider publishes its turn
	// flag a moment before the
	// refresh that reads it lands, so
	// the delivery's own derivation
	// sees WORKING while no refresh
	// has run to void anything.
	deliveries := settles.expire()
	require.Len(t, deliveries, 1)
	st := h.activityFor("agent-1", "agent-1")
	st.mu.Lock()
	st.turnActive = true
	st.mu.Unlock()

	deliveries[0]()

	assert.Nil(t, unspentToolCount(h, "agent-1"), "the resume voided the count the settle carried")
	assert.Equal(t, []bool{true}, rec.busyStates(), "and published nothing, because the work resumed")

	// A stop that really lasts must now alert unconditionally.
	st.mu.Lock()
	st.turnActive = false
	st.mu.Unlock()
	h.refreshActivity("agent-1", "agent-1")
	require.Equal(t, 1, settles.close())
	assert.Nil(t, rec.last().NumToolUses, "so this settle rings rather than reading a stale zero")
}

func TestActivity_APromptAnsweredAtOnceStillReachesTheClient(t *testing.T) {
	t.Parallel()

	// The severe half of holding a prompt. A held WAITING is not merely late. An
	// answer arriving inside the window
	// derives WORKING again, which VOIDS the
	// settle, so the prompt's state never
	// reaches the client at all and nothing
	// ever alerts for it. Publishing at once is what makes the state survive an
	// answer of any speed.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "")
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-1"})

	assert.Equal(t, 0, settles.close(), "a prompt opens no window, whoever answers it")
	assert.Equal(t, []bool{true, false, true}, rec.busyStates(),
		"the prompt reached the client even though the answer followed at once")
}

func TestActivity_PersistedTurnEndSettlesWithItsCause(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		body      string
		exits     bool
		wantCount *int32
	}{
		{name: "settles with a known zero", body: `{"type":"result","num_tool_uses":0}`, wantCount: new(int32)},
		{name: "settles on process exit with an omitted count", body: `{"type":"result","subtype":"success"}`, exits: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const rootID = "accepted-turn-end"
			svc, sink := setupRootSink(t, rootID)
			held := holdSettles(t, svc.Output)
			var alive atomic.Bool
			alive.Store(true)
			svc.Output.processRunning = func(string) bool { return alive.Load() }
			svc.Output.NoteAgentProcessStarted(rootID)
			svc.Output.WaitActivityRefreshes()
			rec := watchActivity(t, svc, rootID)

			sink.SetTurnState(agent.TurnState{Active: true}, 1)
			require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete, Original: []byte(tc.body)}, agent.SpanInfo{}))
			sink.SetTurnState(agent.TurnState{Active: false}, 2)
			require.Equal(t, []bool{true}, rec.busyStates(), "the settle is still held")
			if tc.exits {
				alive.Store(false)
				svc.Output.NoteAgentProcessExited(rootID, sink)
				svc.Output.WaitActivityRefreshes()
				assert.Equal(t, 0, held.close(), "exit cancels the held publication")
			} else {
				require.Equal(t, 1, held.close())
			}
			require.Equal(t, []bool{true, false}, rec.busyStates())
			assert.Equal(t, leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED, rec.last().GetSettleCause())
			assert.Equal(t, tc.wantCount, rec.last().NumToolUses)
		})
	}
}

func TestActivity_ProcessExitSettlesOnlyItsOwnGeneration(t *testing.T) {
	t.Parallel()

	const rootID = "process-exit-generation"
	svc, predecessor := setupRootSink(t, rootID)
	held := holdSettles(t, svc.Output)
	var alive atomic.Bool
	alive.Store(true)
	svc.Output.processRunning = func(string) bool { return alive.Load() }
	svc.Output.NoteAgentProcessStarted(rootID)
	svc.Output.WaitActivityRefreshes()
	rec := watchActivity(t, svc, rootID)

	predecessor.SetTurnState(agent.TurnState{Active: true}, 1)
	require.NoError(t, predecessor.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete, Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))
	predecessor.SetTurnState(agent.TurnState{Active: false}, 2)
	require.Equal(t, []bool{true}, rec.busyStates())

	successor := newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	svc.Output.NoteAgentProcessStarted(rootID)
	svc.Output.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false}, rec.busyStates())
	assert.Equal(t, leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_UNSPECIFIED, rec.last().GetSettleCause())

	successor.SetTurnState(agent.TurnState{Active: true}, 1)
	svc.Output.NoteAgentProcessExited(rootID, predecessor)
	svc.Output.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false, true}, rec.busyStates(), "an earlier exit leaves the successor working")

	alive.Store(false)
	svc.Output.NoteAgentProcessExited(rootID, successor)
	svc.Output.WaitActivityRefreshes()
	assert.Equal(t, 0, held.close())
	require.Equal(t, []bool{true, false, true, false}, rec.busyStates())
	assert.Equal(t, leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_PROCESS_EXIT, rec.last().GetSettleCause())
	assert.Nil(t, rec.last().NumToolUses)
}

func TestActivity_AProcessExitPublishesTheTreeWithoutWaiting(t *testing.T) {
	t.Parallel()

	// MarkAgentBackgroundTasksExited is a process-death boundary: a dead process
	// resumes nothing. Holding there parked every descendant's idle publish for a
	// whole settleDelay, and on the tab-close path nothing later delivered it --
	// the cleanup that follows retires the entry instead. A watcher of a subagent
	// transcript kept a spinner on work whose process was already gone.
	const rootID = "root-1"
	svc, _, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	alive := true
	svc.Output.processRunning = func(string) bool { return alive }
	rec := watchActivity(t, svc, rootID, childID)
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())

	alive = false
	svc.Output.MarkAgentBackgroundTasksExited(rootID, true)

	assert.Equal(t, 0, settles.close(), "a dead process opens no window")
	assert.Contains(t, rec.agentIDs(), childID, "the child's idle publish landed at once")
	assert.False(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())
}

func TestActivity_TheCatchUpBaselineIsWhatTheClientWasTold(t *testing.T) {
	t.Parallel()

	// A client that CACHES the pushed state has to be seeded from the same
	// version the live events carry. Seeded from the exact derivation instead, a
	// tab that promotes inside a settle window
	// holds IDLE before the window's own
	// AgentActivityChanged arrives. That event then
	// moves nothing, the client sees no WORKING ->
	// not-WORKING edge, and the completion sound
	// never rings.
	h, _ := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivitySnapshot("agent-1", "agent-1").State,
		"the derivation is exact throughout, which is what ListAgents and the CLI read")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		h.AgentActivityPublished("agent-1", "agent-1"),
		"but the baseline reports what the client actually holds")

	require.Equal(t, 1, settles.close())
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivityPublished("agent-1", "agent-1"),
		"and the two agree again once the settle lands")
}

func TestActivity_ThePublishedBaselineFallsBackBeforeAnythingIsPublished(t *testing.T) {
	t.Parallel()

	// An agent this Worker never published for has no cached client answer to
	// match, so the exact derivation IS the right baseline. The fallback cannot
	// hide a window either: one opens only where `published` says WORKING, which
	// requires the publish this branch is the absence of.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)

	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivityPublished("agent-1", "agent-1"),
		"nothing was published, so the exact answer is what a client should hold")
	assert.Empty(t, rec.busyStates(), "and reading the baseline broadcasts nothing")

	// The read above minted the entry, so the fallback now runs its INNER
	// branch: an entry that exists and has published nothing. Dropping the
	// hasPublished guard answers UNSPECIFIED here, which the client would ignore.
	_, minted := h.activity.Load("agent-1")
	require.True(t, minted, "a read mints the entry this branch is about")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivityPublished("agent-1", "agent-1"),
		"an entry that published nothing still falls back to the exact answer")

	// A turn then runs and settles. The fallback is gone from here on, because
	// the first publish supplies the value.
	h.setTurnActive("agent-1", "agent-1", true)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		h.AgentActivityPublished("agent-1", "agent-1"))
	h.setTurnActive("agent-1", "agent-1", false)
	require.Equal(t, 1, settles.close())
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivityPublished("agent-1", "agent-1"))
}

func TestActivity_ShutdownCancelsHeldSettlesBeforeItJoins(t *testing.T) {
	t.Parallel()

	// The WIRING, not the method. Deleting the CancelHeldSettles call in
	// Service.Shutdown, or moving it after the join, broke no case before this
	// one -- and both are load-bearing. A window that survives reads the registry
	// and broadcasts after the caller closes the
	// database. And because an armed window
	// holds one of the counts the join waits on,
	// joining FIRST parks Shutdown for a whole
	// settleDelay.
	const rootID = "root-1"
	svc, _ := setupRootSink(t, rootID)
	svc.Output.processRunning = func(string) bool { return true }
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	svc.Output.setTurnActive(rootID, rootID, false)
	require.Equal(t, 1, len(settles.openWindows()), "this case needs an open window to survive")

	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.Shutdown()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Shutdown parked: it joined the refreshes before it cancelled the windows")
	}

	assert.Empty(t, settles.openWindows(), "Shutdown left no window to fire against a closed database")
}

func TestActivity_AWindowCannotOpenOnceShutdownBegins(t *testing.T) {
	t.Parallel()

	// The latch, which is what makes the cancel above final. Without it the sweep
	// is a one-shot pass. A
	// refresh that lands
	// after it, such as a
	// provider still
	// draining its pipe,
	// opens a window that
	// fires three seconds
	// later against a
	// database the caller
	// already closed.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.SetShuttingDown()
	h.setTurnActive("agent-1", "agent-1", false)

	assert.Empty(t, settles.openWindows(), "no window opened after the latch")
	assert.Equal(t, []bool{true, false}, rec.busyStates(),
		"and the settle publishes at once rather than disappearing")
}

func TestActivity_ASubagentSettlesWhenTheProviderRetiresIt(t *testing.T) {
	t.Parallel()

	// A provider can close its last child row and immediately retire the child.
	// Cleanup must deliver the child's held settle before it removes the activity.
	// Otherwise, no later refresh can find that settle.
	// The child's tab then keeps a spinner and an enabled Interrupt button after the run ends.
	const rootID = "root-1"
	svc, sink, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	root := requireRootOutputSink(t, svc.Output, rootID)
	root.childMu.Lock()
	cached := root.childSinks[childID]
	root.childMu.Unlock()
	require.Nil(t, cached, "the registry owns activity before the child receives a cached sink")
	rec := watchActivity(t, svc, rootID, childID)
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.Empty(t, rec.agentIDs(), "the child's settle is still waiting out its window")
	sink.CleanupChildAgent(childID)

	assert.Equal(t, []string{childID}, rec.agentIDs(), "the retire delivered it")
	assert.Equal(t, []bool{false}, rec.busyStates())
	assert.Equal(t, 0, settles.close(), "and left no window to fire against a retired agent")
	assert.True(t, svc.Output.AgentActivitySnapshot(rootID, rootID).Working(),
		"the root's own turn is untouched")
	sink.CleanupChildAgent(childID)
	assert.Equal(t, []string{childID}, rec.agentIDs(), "repeated cleanup must not deliver another settle")
	assert.Equal(t, 0, settles.close())
}

func TestSettleWindows_HoldSettlesKeepsTheFakeAlreadyInstalled(t *testing.T) {
	t.Parallel()

	// The harness's own invariant. A case takes its handle from a SECOND call,
	// after the constructor already installed one. If that call swapped the fake,
	// a window opened in between
	// would be stranded on the
	// discarded instance. Nothing
	// could fire it, so a real settle
	// would vanish and close would
	// report zero while a spinner
	// stayed stuck.
	h, _ := newActivityHandler(t, "agent-1")
	first := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	second := holdSettles(t, h)

	assert.Same(t, first, second, "the second call must hand back the fake in use")
	assert.Equal(t, 1, second.close(), "so the window opened in between is still reachable")
}

// --- The activity map's own lifecycle. See retirableLocked. ---

func TestActivity_AFinishedSubagentLeavesNoEntryBehind(t *testing.T) {
	t.Parallel()

	// Only Codex, ZCode and the ACP providers retire a child. Under Claude and Pi
	// every subagent a
	// session ever spawned
	// kept its entry until
	// the tab closed. Each
	// one then cost a
	// point query per
	// registry mutation,
	// once the display cap
	// evicted its row. A run that ended, and whose end the
	// client knows, has nothing left to remember.
	const rootID = "root-1"
	svc, sink, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	rec := watchActivity(t, svc, rootID, childID)
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())
	_, held := svc.Output.activity.Load(childID)
	require.True(t, held, "the running child owns an entry")

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.Equal(t, 1, settles.close(), "the close opened the child's settle window")

	require.Equal(t, []string{childID}, rec.agentIDs(), "the settle reached the client first")
	_, kept := svc.Output.activity.Load(childID)
	assert.False(t, kept, "and then the finished child's entry went with it")
	assert.NotContains(t, svc.Output.treeChildIDs(rootID, nil), childID,
		"so a later tree refresh does not derive it again")
	assert.False(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working(),
		"a read still answers correctly from the registry")
}

func TestActivity_ARunningSubagentKeepsItsEntryPastTheCap(t *testing.T) {
	t.Parallel()

	// The mirror, and the reason the reap tests the derived state rather than
	// the display list. The cap gives up an ACTIVE row when the pool is full, so a
	// child that is still going can vanish from that list. The
	// map is the one source the cap cannot truncate.
	const rootID = "root-1"
	svc, _, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	holdSettles(t, svc.Output)
	svc.Output.refreshActivityTree(rootID, settleHeld)
	require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())

	// An empty list stands in for the cap having dropped every row.
	assert.Contains(t, svc.Output.treeChildIDs(rootID, nil), childID,
		"a running child stays reachable when the display list cannot show it")
	_, kept := svc.Output.activity.Load(childID)
	assert.True(t, kept, "and keeps the entry that carries its published state")
}

func TestActivity_ACollabChildKeepsItsEntryWhileItsTurnRuns(t *testing.T) {
	t.Parallel()

	// A collab child publishes its own turn flag, because its input queue
	// follows that flag. Its registry row can end while that turn is still open,
	// and the row's end is what publishes IDLE. The reap then
	// sees a finished child. It would drop the flag its queue
	// depends on, plus the token that orders two publishes
	// arriving out of order. Only an entry that holds
	// nothing may go.
	const rootID = "root-1"
	svc, sink, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
	settles := holdSettles(t, svc.Output)
	svc.Output.setTurnActive(rootID, rootID, true)
	require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())

	// The child opens a turn of its own, which changes no derived state: a
	// child answers from its registry row and never reads the flag.
	svc.Output.setTurnActive(childID, rootID, true)

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.Equal(t, 1, settles.close(), "the row's end settles the child")

	_, kept := svc.Output.activity.Load(childID)
	assert.True(t, kept, "the open turn keeps the entry the reap would have taken")
	assert.True(t, unspentTurnActive(svc.Output, childID), "and the flag its input queue follows")
	assert.Contains(t, svc.Output.treeChildIDs(rootID, nil), childID)
}

func TestActivity_AChildWithAnUnspentCountIsNotReaped(t *testing.T) {
	t.Parallel()

	// The other half of the same rule. A count its turn end recorded belongs to
	// a settle that has not landed, so an entry holding one is not empty.
	h, _ := newActivityHandler(t, "root-1")
	holdSettles(t, h)
	h.setTurnActive("child-1", "root-1", true)
	h.noteTurnEnded("child-1", "root-1", 4, true)
	h.setTurnActive("child-1", "root-1", false)

	require.NotNil(t, unspentToolCount(h, "child-1"), "the child's count survives its own clear")
	assert.Equal(t, int32(4), *unspentToolCount(h, "child-1"))
	assert.Contains(t, h.treeChildIDs("root-1", nil), "child-1",
		"and the entry that carries it is still reachable")
}

func TestActivity_AUserStopPublishesWithoutWaiting(t *testing.T) {
	t.Parallel()

	// The window exists for a stop the CLI takes back microseconds later. An
	// interrupt is the opposite: InterruptAgent pauses the input queue before it
	// signals, so no wake follows. Holding it left the thinking indicator and
	// the Interrupt button on screen for three seconds after the user cancelled,
	// which invites a second interrupt.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	// The press alone drops the spinner. The provider's answer is a whole round
	// trip away, and the turn flag reads WORKING until it lands.
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	assert.Equal(t, 0, settles.close(), "the user stopped it, so nothing can resume it")
	assert.Equal(t, []bool{true, false}, rec.busyStates())

	h.setTurnActive("agent-1", "agent-1", false)
	assert.Equal(t, 0, settles.close(), "the answer agrees with what the client holds")
	assert.Equal(t, []bool{true, false}, rec.busyStates(), "and says nothing twice")
}

// The regression this pairs with. Stopping a turn that is BLOCKED on a prompt
// withdraws that prompt, and the withdrawal re-derives against a turn flag the
// provider has not answered yet.
//
// That re-derivation used to publish WORKING -- the spinner restarted at the
// moment the reader pressed Stop -- and spend the mark with it, so the real stop
// then waited out settleDelay behind it. Both halves are asserted here.
func TestActivity_StoppingAnAgentBlockedOnAPromptNeverRestartsTheSpinner(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "tok-1")
	require.Equal(t, []bool{true, false}, rec.busyStates(), "the prompt stops the indicator")

	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	// What cancelControlRequestsForStop does once the stop is delivered.
	h.noteControlRequestsRemoved("agent-1", "agent-1")
	h.setTurnActive("agent-1", "agent-1", false)

	assert.Equal(t, 0, settles.close(), "the stop the reader asked for waits for nothing")
	// Three publishes, and none of them is WORKING: the turn opens, the prompt
	// stops the indicator, and the stop moves the agent off WAITING -- nobody is
	// waiting for an answer to a question that is being withdrawn, and a tab
	// closed here interrupts nothing.
	assert.Equal(t, []bool{true, false, false}, rec.busyStates(),
		"withdrawing the stopped turn's question is not the agent going back to work")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivitySnapshot("agent-1", "agent-1").State)
}

// A stop that never reached the agent puts the indicator back. The agent runs
// whatever it was running, and the button that stops it belongs on screen --
// hiding it is the one failure the button exists to prevent.
func TestActivity_ARefusedStopPutsTheIndicatorBack(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	stop := h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false}, rec.busyStates())

	stop.Failed()
	h.WaitActivityRefreshes()

	assert.Equal(t, []bool{true, false, true}, rec.busyStates(), "the turn never stopped")
	assert.Equal(t, 0, settles.close(), "a WORKING publish opens no window")

	// And the turn that eventually ends settles like any other, because no stop
	// stands behind it any more.
	h.setTurnActive("agent-1", "agent-1", false)
	assert.Equal(t, 1, settles.close(), "an ordinary stop waits out its window")
}

func TestActivity_AnIgnoredInterruptPutsTheIndicatorAndButtonBack(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	stop := h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false}, rec.busyStates())

	reporter := stop.Context()
	reporter.ReportIgnored()
	h.WaitActivityRefreshes()

	assert.Equal(t, []bool{true, false, true}, rec.busyStates(),
		"the running turn restores the indicator and the Interrupt button")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		h.AgentActivitySnapshot("agent-1", "agent-1").State)

	reporter.ReportIgnored()
	h.WaitActivityRefreshes()
	assert.Equal(t, []bool{true, false, true}, rec.busyStates(),
		"a duplicate report publishes no duplicate activity transition")
}

// A stop reaches the TURN. Every background task the agent launched runs on, and
// the tab must keep saying so: closing it still kills them.
func TestActivity_AStopLeavesABackgroundTaskRunning(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	holdSettles(t, h)
	rows := []bgtask.Item{{RowKey: "a", Status: bgtask.StatusRunning}}
	h.setTurnActive("agent-1", "agent-1", true)
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()

	h.refreshActivityFrom("agent-1", "agent-1", rows, h.activitySeq.Add(1), settleHeld)

	assert.Equal(t, []bool{true, false, true}, rec.busyStates(),
		"the shell the agent started is not what the reader stopped")
}

func TestActivity_AnIgnoredStopDoesNotExemptTheNextTurn(t *testing.T) {
	t.Parallel()

	// The bound on that mark, and the reason it is not simply latched. An agent
	// can IGNORE a stop and keep working. The stop that eventually comes then
	// belongs to work the user never cancelled, and it is resumable like any
	// other -- so it must wait out its window.
	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	require.Equal(t, 0, settles.close(), "the stop published at once")

	// The agent carries on: it answers the stop by opening another turn, and
	// that turn flag is what says the stop did not land.
	h.setTurnActive("agent-1", "agent-1", false)
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	require.Equal(t, 1, settles.close(), "the next stop is an ordinary settle again")
	assert.Equal(t, []bool{true, false, true, false}, rec.busyStates())
}

// A REPEAT publish of the turn flag is not the provider's answer to a stop. It
// reports the state the entry already holds, so it withdraws nothing and must
// leave the mark for the answer that really comes. Two providers send one: pi
// republishes the flag on a retried run, and zcode publishes it at every turn
// start.
func TestActivity_ARepeatTurnFlagDoesNotSpendTheStopMark(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.noteControlRequestAdded("agent-1", "agent-1", "req-1", "tok-1")
	require.Equal(t, []bool{true, false}, rec.busyStates(), "the prompt stops the indicator")

	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false, false}, rec.busyStates(), "the stop moves the agent off WAITING")

	// The repeat. Nothing changed, so nothing is published either.
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true, false, false}, rec.busyStates(), "a repeat publishes nothing")

	// The withdrawal of the question the stopped turn was blocked on. With the
	// mark spent, this re-derives WORKING and puts the spinner back at the
	// moment the reader pressed Stop.
	h.noteControlRequestsRemoved("agent-1", "agent-1", controlRequestInstance{RequestID: "req-1", ClaimToken: "tok-1"})

	assert.Equal(t, []bool{true, false, false}, rec.busyStates(),
		"withdrawing the stopped turn's question is not the agent going back to work")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivitySnapshot("agent-1", "agent-1").State)
	assert.Equal(t, 0, settles.close(), "the stop the reader asked for waits for nothing")
}

// The turn flag that CHANGES still spends the mark, whichever way it moved.
func TestActivity_AChangedTurnFlagStillSpendsTheStopMark(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	settles := holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()
	require.Equal(t, []bool{true, false}, rec.busyStates())

	// The provider ends the turn: its answer to the stop. The mark has nothing
	// left to describe.
	h.setTurnActive("agent-1", "agent-1", false)
	// The next turn is ordinary again, so its own stop waits out a window.
	h.setTurnActive("agent-1", "agent-1", true)
	h.setTurnActive("agent-1", "agent-1", false)

	assert.Equal(t, 1, settles.close(), "the mark cannot exempt a later turn")
	assert.Equal(t, []bool{true, false, true, false}, rec.busyStates())
}

// Shutdown latches, then joins the deferred refreshes. A count taken after that
// join starts is a WaitGroup misuse, and the goroutine it guards reads the
// registry after the caller closes the database. holdSettleLocked already tests
// the latch; these two paths must too.
//
// The synchronous field writes are exempt, because AgentActivitySnapshot reads
// them and the entry must stay truthful whatever the latch says.
func TestActivity_AStopAfterShutdownWritesTheMarkAndPublishesNothing(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.SetShuttingDown()
	h.NoteAgentStopRequested("agent-1", "agent-1")
	h.WaitActivityRefreshes()

	assert.Equal(t, []bool{true}, rec.busyStates(), "no broadcast leaves after the latch")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivitySnapshot("agent-1", "agent-1").State, "the mark itself is still recorded")
}

func TestActivity_AProcessBoundaryAfterShutdownClearsTheEntryAndPublishesNothing(t *testing.T) {
	t.Parallel()

	h, rec := newActivityHandler(t, "agent-1")
	holdSettles(t, h)
	h.setTurnActive("agent-1", "agent-1", true)
	require.Equal(t, []bool{true}, rec.busyStates())

	h.SetShuttingDown()
	h.resetAgentActivity("agent-1")
	h.WaitActivityRefreshes()

	assert.Equal(t, []bool{true}, rec.busyStates(), "no broadcast leaves after the latch")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		h.AgentActivitySnapshot("agent-1", "agent-1").State, "the turn flag is still cleared")
}

func TestBackgroundTaskRolesKeepChildActivitySeparate(t *testing.T) {
	t.Parallel()
	rows := []bgtask.Item{
		{RowKey: "task", Role: bgtask.RoleTaskOutcome, ChildAgentID: "child", Status: bgtask.StatusRunning},
		{RowKey: "child", Role: bgtask.RoleChildActivity, ChildAgentID: "child", Status: bgtask.StatusSucceeded},
	}
	assert.Zero(t, countActiveBackgroundTasks(rows, "child"), "a running related task does not revive canonical child activity")
	assert.Equal(t, int32(1), countActiveBackgroundTasks(rows, ""))
	assert.False(t, hasRegistryRowFor(rows[:1], "child"), "a related outcome does not suppress canonical storage fallback")
	rows[0].Status = bgtask.StatusSucceeded
	rows[1].Status = bgtask.StatusRunning
	assert.Zero(t, countActiveBackgroundTasks(rows, "child"), "child activity does not invent a task count")
	assert.True(t, backgroundTaskActivityFor(rows, "child").working)
	assert.Zero(t, countActiveBackgroundTasks(rows, ""), "an activity-only marker is not another task")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		activityStateLocked(&agentActivity{}, activityInputs{processAlive: true, registryWorking: true}),
		"root work can exist without another task count")
}

func TestBackgroundTaskRolesRoutePastAnEarlierOutcome(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "role-root")
	svc.Output.processRunning = func(string) bool { return true }
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "earlier-task", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindSubagent, Title: "Coordinator task", Status: bgtask.StatusRunning}))
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "canonical-child", SpawnSpanID: "role-spawn", Title: "Child activity"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("canonical-child", bgtask.StatusSucceeded))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "earlier-task", Role: bgtask.RoleTaskOutcome, Kind: bgtask.KindSubagent, ChildAgentID: childID, Status: bgtask.StatusRunning}))
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, "canonical-child", row.RowKey, "routing must select canonical authority rather than creation order")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, svc.Output.AgentActivitySnapshot(childID, "role-root").State)
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks-1)
	rows, err := svc.Output.LoadBackgroundTasks(t.Context(), "role-root")
	require.NoError(t, err)
	for _, item := range rows {
		require.NotEqual(t, "canonical-child", item.RowKey, "the cap must hide the completed canonical row")
	}
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, svc.Output.AgentActivitySnapshot(childID, "role-root").State, "a visible outcome must not hide canonical storage fallback")
}

func TestBackgroundTaskRolesPreserveHiddenActivityWithoutAnotherTask(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "hidden-role-root")
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "hidden-child", SpawnSpanID: "hidden-role-span", Title: "Child activity"})
	require.NoError(t, err)
	for index := range bgtask.MaxTasks {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{Role: bgtask.RoleTaskOutcome, RowKey: "filler-" + strconv.Itoa(index), Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning}))
	}
	rows, err := svc.Output.LoadBackgroundTasks(t.Context(), "hidden-role-root")
	require.NoError(t, err)
	require.True(t, hasRegistryRowFor(rows, childID), "the active activity marker stays displayed past MaxTasks")
	for index := range bgtask.MaxTasks {
		require.NoError(t, sink.CloseBackgroundTask("filler-"+strconv.Itoa(index), bgtask.StatusSucceeded))
	}
	for _, cold := range []bool{false, true} {
		if cold {
			cache := svc.Output.bgTaskCache("hidden-role-root")
			cache.Mu.Lock()
			cache.seeded = false
			cache.Rows = nil
			cache.evictedActive = registryWorkingSet[string]{}
			cache.Mu.Unlock()
		}
		root := svc.Output.AgentActivitySnapshot("hidden-role-root", "hidden-role-root")
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, root.State, "cold=%v", cold)
		assert.Zero(t, root.ActiveTasks, "an activity-only marker is not another task; cold=%v", cold)
		child := svc.Output.AgentActivitySnapshot(childID, "hidden-role-root")
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, child.State)
		assert.Zero(t, child.ActiveTasks)
	}
}

func TestBackgroundTaskRolesConcurrentOutcomesShareOneChildActivity(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "concurrent-role-root")
	svc.Output.processRunning = func(string) bool { return true }
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "concurrent-child", SpawnSpanID: "concurrent-role-span", Title: "Child activity"})
	require.NoError(t, err)
	const tasks = 16
	var writes sync.WaitGroup
	results := make(chan error, tasks)
	for index := range tasks {
		writes.Go(func() {
			results <- sink.UpsertBackgroundTask(bgtask.Upsert{Role: bgtask.RoleTaskOutcome, RowKey: "task-" + strconv.Itoa(index), Kind: bgtask.KindSubagent, ChildAgentID: childID, Status: bgtask.StatusRunning})
		})
	}
	writes.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(tasks), svc.Output.AgentActivitySnapshot("concurrent-role-root", "concurrent-role-root").ActiveTasks)
	child := svc.Output.AgentActivitySnapshot(childID, "concurrent-role-root")
	assert.True(t, child.Working())
	assert.Zero(t, child.ActiveTasks)
	for index := range tasks {
		require.NoError(t, sink.CloseBackgroundTask("task-"+strconv.Itoa(index), bgtask.StatusSucceeded))
	}
	root := svc.Output.AgentActivitySnapshot("concurrent-role-root", "concurrent-role-root")
	assert.True(t, root.Working(), "child activity outlives independent task outcomes")
	assert.Zero(t, root.ActiveTasks)
	require.NoError(t, sink.CloseBackgroundTask("concurrent-child", bgtask.StatusEndedWithUnknownOutcome))
	assert.False(t, svc.Output.AgentActivitySnapshot("concurrent-role-root", "concurrent-role-root").Working())
}

func TestBackgroundTaskRolesValidateCanonicalAuthority(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "validated-role-root")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, ProviderChildKey: "canonical-role", SpawnSpanID: "validated-role-span", Title: "Child"})
	require.NoError(t, err)
	for _, invalid := range []bgtask.Upsert{
		{Role: bgtask.Role(99), RowKey: "unknown-role", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning},
		{Role: bgtask.RoleChildTask, RowKey: "unlinked-activity", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning},
		{Role: bgtask.RoleChildTask, RowKey: "duplicate-activity", Kind: bgtask.KindSubagent, ChildAgentID: childID, Status: bgtask.StatusRunning},
	} {
		assert.Error(t, sink.UpsertBackgroundTask(invalid))
	}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "canonical-role", Title: "Updated title", Status: bgtask.StatusRunning}))
	rows, err := svc.Output.LoadBackgroundTasks(t.Context(), "validated-role-root")
	require.NoError(t, err)
	require.Len(t, rows, 1, "refused roles and duplicate authority cannot leave partial rows")
	assert.Equal(t, bgtask.RoleChildActivity, rows[0].Role, "a partial update preserves canonical authority")
	assert.Equal(t, "Updated title", rows[0].Title)
	canonical, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(t.Context(), childID)
	require.NoError(t, err)
	assert.Equal(t, "canonical-role", canonical.RowKey)
}

func TestBackgroundTaskRolesRefusedAdoptionPreservesChildIdentity(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "role-adoption-root")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, SpawnSpanID: "role-adoption-span", Title: "Child"})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{Role: bgtask.RoleChildTask, RowKey: "existing-route", Kind: bgtask.KindSubagent, ChildAgentID: childID, Status: bgtask.StatusRunning}))
	_, err = sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildActivity, SpawnSpanID: "role-adoption-span", ProviderChildKey: "refused-route", Title: "Child"})
	require.Error(t, err)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	assert.Empty(t, child.ProviderChildKey)
	rows, err := svc.Output.LoadBackgroundTasks(t.Context(), "role-adoption-root")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "existing-route", rows[0].RowKey)
}

func TestBackgroundTaskRolesRenamePreservesCanonicalRouting(t *testing.T) {
	t.Parallel()
	for _, role := range []bgtask.Role{bgtask.RoleChildTask, bgtask.RoleChildActivity} {
		t.Run(strconv.Itoa(int(role)), func(t *testing.T) {
			svc, sink := setupRootSink(t, "rename-role-root")
			childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: role, ProviderChildKey: "canonical", SpawnSpanID: "rename-role-span", Title: "Child"})
			require.NoError(t, err)
			require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{Role: bgtask.RoleTaskOutcome, RowKey: "outcome", Kind: bgtask.KindSubagent, ChildAgentID: childID, Status: bgtask.StatusRunning}))
			before, err := svc.Queries.ListAllAgentBackgroundTasksForResume(t.Context(), "rename-role-root")
			require.NoError(t, err)
			err = sink.RenameBackgroundTask("canonical", "outcome")
			expectedKey := "canonical"
			if role == bgtask.RoleChildActivity {
				assert.Error(t, err)
				after, readErr := svc.Queries.ListAllAgentBackgroundTasksForResume(t.Context(), "rename-role-root")
				require.NoError(t, readErr)
				assert.Equal(t, before, after, "an incompatible rename cannot change claims or rows")
			} else {
				require.NoError(t, err)
				expectedKey = "outcome"
			}
			canonical, readErr := svc.Queries.GetAgentBackgroundTaskByChildAgentID(t.Context(), childID)
			require.NoError(t, readErr, "the child route must survive alias resolution")
			assert.Equal(t, expectedKey, canonical.RowKey)
			assert.Equal(t, leapmuxv1.BackgroundTaskRole(role), canonical.Role)
		})
	}
}

func TestOpenRootSpanKeepsAgentWorkingAcrossTurnEnd(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "open-span-root")
	settles := holdSettles(t, svc.Output)
	svc.Output.processRunning = func(string) bool { return true }
	svc.Output.NoteAgentProcessStarted("open-span-root")
	svc.Output.WaitActivityRefreshes()

	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	sink.OpenSpan("bg-cmd", "")
	svc.Output.WaitActivityRefreshes()

	// Ending the turn leaves the root WORKING while the open span remains active.
	sink.SetTurnState(agent.TurnState{Active: false}, 2)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("open-span-root", "open-span-root").State)
	assert.False(t, svc.Output.TurnActive("open-span-root"), "TurnActive still reflects turnActive alone")

	// A child open span does not override the child's canonical bgtask activity.
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "spawn-1",
		ProviderChildKey: "child-key",
		Title:            "Child",
	})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("child-key", bgtask.StatusSucceeded))
	childSink := sink.ChildSink(childID)
	childSink.OpenSpan("child-span", "")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot(childID, "open-span-root").State)

	// Closing the last root span drops root snapshot activity to IDLE and opens a held settle window.
	beforeWindows := len(settles.openWindows())
	sink.CloseSpan("bg-cmd")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot("open-span-root", "open-span-root").State)
	testutil.RequireEventually(t, func() bool { return len(settles.openWindows()) == beforeWindows+1 })
	require.Equal(t, beforeWindows+1, settles.close())
	svc.Output.WaitActivityRefreshes()
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivityPublished("open-span-root", "open-span-root"))
}

func TestOpenRootSpanWithPendingControlIsWaitingForUser(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "open-span-wait")
	svc.Output.processRunning = func(string) bool { return true }
	svc.Output.NoteAgentProcessStarted("open-span-wait")
	svc.Output.WaitActivityRefreshes()

	sink.OpenSpan("bg-cmd", "")
	svc.Output.WaitActivityRefreshes()
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("open-span-wait", "open-span-wait").State)

	svc.Output.noteControlRequestAdded("open-span-wait", "open-span-wait", "req-1", "claim-1")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("open-span-wait", "open-span-wait").State)

	svc.Output.noteControlRequestsRemoved("open-span-wait", "open-span-wait", controlRequestInstance{RequestID: "req-1", ClaimToken: "claim-1"})
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("open-span-wait", "open-span-wait").State)

	sink.ResetSpans()
	svc.Output.WaitActivityRefreshes()
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot("open-span-wait", "open-span-wait").State)
}

func TestNewRootSinkIsolatesProcessRestartSpans(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.Output.processRunning = func(string) bool { return true }
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID:            "codex-restart",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	oldSink, err := svc.Output.NewRootSink("codex-restart", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, err)
	svc.Output.NoteAgentProcessStarted("codex-restart")
	svc.Output.WaitActivityRefreshes()

	oldSink.OpenSpan("stale-span", "")
	svc.Output.WaitActivityRefreshes()
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("codex-restart", "codex-restart").State)

	// Starting a replacement process allocates an empty isolated tracker for non-Claude providers too.
	newSink, err := svc.Output.NewRootSink("codex-restart", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, err)
	svc.Output.NoteAgentProcessStarted("codex-restart")
	svc.Output.WaitActivityRefreshes()

	assert.False(t, svc.Output.hasOpenRootSpans("codex-restart"))
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot("codex-restart", "codex-restart").State)

	// Mutating the retired sink must not affect the replacement process's tracker or activity.
	oldSink.OpenSpan("retired-late", "")
	assert.False(t, svc.Output.hasOpenRootSpans("codex-restart"))
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
		svc.Output.AgentActivitySnapshot("codex-restart", "codex-restart").State)

	newSink.OpenSpan("live-new", "")
	assert.True(t, svc.Output.hasOpenRootSpans("codex-restart"))
	oldSink.ResetSpans()
	assert.True(t, svc.Output.hasOpenRootSpans("codex-restart"), "retired ResetSpans must not clear replacement tracker")
}

func TestSpanActivitySkipsRefreshWhileTurnActive(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "span-skip-active-turn")
	svc.Output.processRunning = func(string) bool { return true }
	svc.Output.NoteAgentProcessStarted("span-skip-active-turn")
	svc.Output.WaitActivityRefreshes()

	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	svc.Output.WaitActivityRefreshes()
	seqBefore := svc.Output.activitySeq.Load()

	for i := range 10 {
		id := "tool-" + strconv.Itoa(i)
		sink.OpenSpan(id, "")
		sink.CloseSpan(id)
	}
	svc.Output.WaitActivityRefreshes()

	assert.Equal(t, seqBefore, svc.Output.activitySeq.Load(),
		"0<->1 span transitions while turnActive is true must not spawn activity refreshes")
}

func TestSpanActivityConcurrentOpenCloseVsTurnEnd(t *testing.T) {
	t.Parallel()

	svc, sink := setupRootSink(t, "span-race-turn-end")
	settles := holdSettles(t, svc.Output)
	svc.Output.processRunning = func(string) bool { return true }
	svc.Output.NoteAgentProcessStarted("span-race-turn-end")
	svc.Output.WaitActivityRefreshes()

	var turnSeq uint64
	for i := range 30 {
		turnSeq++
		sink.SetTurnState(agent.TurnState{Active: true}, turnSeq)
		spanID := "race-span-" + strconv.Itoa(i)
		turnSeq++
		endSeq := turnSeq

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			sink.OpenSpan(spanID, "")
		}()
		go func() {
			defer wg.Done()
			sink.SetTurnState(agent.TurnState{Active: false}, endSeq)
		}()
		wg.Wait()
		svc.Output.WaitActivityRefreshes()

		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
			svc.Output.AgentActivitySnapshot("span-race-turn-end", "span-race-turn-end").State)
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
			svc.Output.AgentActivityPublished("span-race-turn-end", "span-race-turn-end"))

		beforeWindows := len(settles.openWindows())
		sink.CloseSpan(spanID)
		testutil.RequireEventually(t, func() bool { return len(settles.openWindows()) == beforeWindows+1 })
		require.Equal(t, beforeWindows+1, settles.close())
		svc.Output.WaitActivityRefreshes()

		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
			svc.Output.AgentActivitySnapshot("span-race-turn-end", "span-race-turn-end").State)
		assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
			svc.Output.AgentActivityPublished("span-race-turn-end", "span-race-turn-end"))
	}
}

func TestAgentActivitySnapshotReportsPendingControlRequestsWhenIdle(t *testing.T) {
	t.Parallel()

	svc, _ := setupRootSink(t, "root-pending-idle")
	svc.Output.processRunning = func(string) bool { return true }
	svc.Output.NoteAgentProcessStarted("root-pending-idle")
	svc.Output.WaitActivityRefreshes()

	// Root agent with no active turn/spans but a pending control request reports
	// IDLE activity_state yet PendingControlRequests == 1.
	svc.Output.noteControlRequestAdded("root-pending-idle", "root-pending-idle", "req-root", "claim-root")
	rootSnap := svc.Output.AgentActivitySnapshot("root-pending-idle", "root-pending-idle")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, rootSnap.State)
	assert.Equal(t, int32(1), rootSnap.PendingControlRequests)

	// Virtual child agent with a pending control request also reports
	// PendingControlRequests == 1 even though child state ignores pendingControl.
	svc.Output.noteControlRequestAdded("child-pending-idle", "root-pending-idle", "req-child", "claim-child")
	childSnap := svc.Output.AgentActivitySnapshot("child-pending-idle", "root-pending-idle")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, childSnap.State)
	assert.Equal(t, int32(1), childSnap.PendingControlRequests)

	// Clearing the request drops PendingControlRequests back to 0.
	svc.Output.noteControlRequestsRemoved("child-pending-idle", "root-pending-idle", controlRequestInstance{RequestID: "req-child", ClaimToken: "claim-child"})
	assert.Equal(t, int32(0), svc.Output.AgentActivitySnapshot("child-pending-idle", "root-pending-idle").PendingControlRequests)
}

func TestActivity_SettleSeqIncrementsMonotonicallyOnEverySettle(t *testing.T) {
	t.Parallel()

	svc, _ := setupRootSink(t, "root-settle-seq")
	svc.Output.processRunning = func(string) bool { return true }
	settles := holdSettles(t, svc.Output)
	actRec := attachActivityRecorder(svc.Output, "root-settle-seq")
	privRec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	for expected := uint64(1); expected <= 3; expected++ {
		before := len(privRec.snapshot())
		svc.Output.setTurnActive("root-settle-seq", "root-settle-seq", true)
		// IDLE -> WORKING is not a settle; settle_seq must not increment yet.
		assert.Equal(t, expected-1, actRec.last().SettleSeq)

		svc.Output.noteTurnEnded("root-settle-seq", "root-settle-seq", int32(expected), true)
		svc.Output.setTurnActive("root-settle-seq", "root-settle-seq", false)
		require.Equal(t, 1, settles.close())

		assert.Equal(t, expected, actRec.last().SettleSeq, "settle %d must increment settle_seq monotonically", expected)
		assert.Equal(t, leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED, actRec.last().GetSettleCause())

		require.Eventuallyf(t, func() bool {
			for _, evt := range privRec.snapshot()[before:] {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil &&
					st.GetAgentId() == "root-settle-seq" &&
					st.GetSettleSeq() == expected &&
					st.GetPublishedActivityState() == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE {
					return true
				}
			}
			return false
		}, 2*time.Second, 5*time.Millisecond, "PrivateEvents AgentStateLevel must carry settle_seq=%d", expected)
	}
}
