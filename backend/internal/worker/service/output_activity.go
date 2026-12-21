package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/drain"
)

// The Worker owns the answer to "is this agent busy".
//
// It used to have no answer at all: each provider kept a private turn flag for
// its own control flow and published nothing, so the browser re-derived the
// state on every render by scanning the transcript backwards, and the Control
// CLI could not ask the question at all. This file is the one derivation, and
// both surfaces read it.
//
// The state is EDGE-TRIGGERED. A notification-class broadcast pays a snapshot,
// a marshal and one SendStream per subscribed channel whether or not any tab is
// on screen, so refreshActivity broadcasts only when the derived value actually
// changes -- never per output line.
//
// One edge is DEBOUNCED: the stop. A settle waits out settleDelay before it
// reaches a client, and work that resumes
// inside that window cancels it. So a wake or
// a subagent restart never rings the
// completion sound at the moment the agent
// starts again. The broadcast alone waits, and this derivation stays
// exact throughout: AgentActivitySnapshot answers from the inputs and never
// consults the window, so ListAgents and the CLI close guard are unaffected. A
// client that CACHES the published state is not -- see settleDelay for what
// that costs.
//
// It is also PURELY IN MEMORY, and must stay that way. Do not add a column for
// it. Every process boundary resets it (see NoteAgentProcessStarted), so a
// persisted value could only ever be a lie waiting to be read: a worker restart
// would load "busy" for an agent whose process died with the previous one, and
// nothing about that stored row would say so. The registry and control-request
// tables this derivation reads are persisted for their own reasons; the answer
// derived from them is not.

// agentActivity is one agent's activity inputs plus the last value published
// for it. Every field is guarded by mu.
//
// One entry per AGENT id, roots and virtual children alike, because a child tab
// shows its own spinner and its own Interrupt button.
type agentActivity struct {
	mu sync.Mutex

	// rootAgentID is the id whose PROCESS feeds this agent; it equals the agent's
	// own id for a root. Recorded the first time a sink touches the entry,
	// because the handler-level control-request paths know only an agent id and
	// resolving a child against ITSELF would report every child idle the moment
	// a prompt was answered.
	rootAgentID string

	// turnActive records the provider's last accepted SetTurnState value.
	// activityStateLocked reads this flag only for a root.
	// It derives a child's visible state from its background-task registry row.
	// A child with native turns still publishes this flag for its own input queue.
	// Retirement also reads the flag and retains its ordering token.
	// setTurnActive keeps root count changes away from a child entry.
	turnActive bool
	// wakeupPending records the provider's last accepted SetTurnState.WakeupPending
	// value while turnActive is false.
	wakeupPending bool
	// turnActiveAtomic mirrors turnActive for lock-free span-activity skips.
	// Every write holds mu via setTurnActiveLocked.
	turnActiveAtomic atomic.Bool
	// turnSteerable retains the accepted provider classification under mu.
	turnSteerable bool

	// turnSeq is the ordering token of the last publish this entry accepted. A
	// provider reads its flag under a lock and calls the sink without one, so
	// two goroutines reach here unordered and the older value can arrive second.
	// Comparing the token drops what it overtook.
	//
	// The token is monotonic within ONE provider process. It restarts at zero in
	// the next one, so acceptTurnPublish resets this whenever the publisher
	// changes -- see turnPublisher.
	turnSeq uint64

	// pendingControl holds the request ids of the unanswered control requests
	// (permission prompts) this agent is blocked on. An agent waiting for the
	// user is NOT busy -- it is waiting, and the user is looking straight at the
	// prompt.
	//
	// Tracked in memory rather than counted in agent_background_tasks' sibling
	// table because every mutation already funnels through this handler, and a
	// COUNT on the settle path would put a DB round trip inside the registry
	// chokepoint. A worker restart drops the map, which is correct: the boot
	// sweep marks every active row interrupted and no process is running yet, so
	// the agent derives idle either way.
	pendingControl map[string]ownedControlRequest

	// settledToolUses carries the tool-call count of the turn that most recently
	// ended, waiting for the busy->false edge that turn leads to. A turn that
	// spawns a subagent keeps the agent busy past its own end, so the count has
	// to outlive the turn to reach the settle it belongs to. Cleared when a new
	// turn starts and consumed by the edge.
	settledToolUses    *int32
	acceptedTurnEnd    bool
	exitedBeforeSettle bool

	// childRetireGen increments on a root entry before any child under that root
	// leaves h.activity. refreshOwnedActivityTree samples it before reading
	// background-task rows and retries if it changed, so stale active rows cannot
	// recreate a child entry that CleanupChildAgent or automatic retirement just
	// deleted.
	childRetireGen atomic.Uint64

	// settleTimer runs the debounce window for a settle this entry derived but
	// did not publish. See settleDelay.
	//
	// The handle alone answers nothing, because three paths release it early:
	// deliverHeldSettle spends it before the re-derivation, and settleImmediate
	// and ForgetActivity both cancel it. Read settlePending for the STATE and
	// this field only to stop the timer.
	settleTimer settleStopper

	// settlePending says a settle waits: this entry derived a stop and no client
	// knows about it. `published` still says WORKING, and the client still holds
	// WORKING, so the window can still end in silence.
	//
	// It is the state that settleTimer only looks like. voidHeldSettleLocked and
	// setTurnActive both read it, and both were wrong while they read the handle.
	// Cleared where the settle reaches the wire, and where the work comes back.
	settlePending bool

	// scope owns concurrent stop attempts and pending controls for one runtime turn.
	scope *activityScope
	// controlMu serializes control publication and withdrawal across database calls.
	// Take controlMu before mu when an operation needs both locks.
	controlMu sync.Mutex
	// controlMutations retains this entry while a mutation owns or waits for controlMu.
	controlMutations int

	// settleGen counts the windows this entry opened. holdSettleLocked captures
	// the current value in the timer's closure, and deliverHeldSettle publishes
	// only when the entry still carries it.
	//
	// A Stop cannot recall a callback that already started -- see
	// cancelSettleLocked. Without the token, a spent callback publishes for an
	// agent ForgetActivity retired. It also destroys the handle of a window that
	// a later stop opened. Every cancel moves the token, which retires the
	// callback it could not stop.
	settleGen uint64

	// published is the last state broadcast, and hasPublished distinguishes
	// "published IDLE" from "never published". Without the second field the
	// first genuine idle transition after startup would look like a no-op and
	// never reach a client.
	published    leapmuxv1.AgentActivityState
	hasPublished bool

	// settleSeq, lastSettleCause, and lastSettleToolUses record the latest
	// published settle edge so AgentStateLevel snapshots carry monotonic settle
	// metadata across coalesced bursts and reconnects.
	settleSeq          uint64
	lastSettleCause    leapmuxv1.AgentSettleCause
	lastSettleToolUses *int32

	// publishedSeq is the ticket of the freshest refresh this entry acted on --
	// one that published, one that agreed with what stands, or one that opened a
	// settle window. A refresh that read its registry rows EARLIER carries a
	// lower ticket and is dropped, so a slow reader cannot latch a stale answer.
	// Without it the edge trigger then swallows the correction. The next real
	// change compares equal to what the stale publish recorded, so the tab keeps a
	// spinner for a whole turn and misses its settle.
	publishedSeq uint64
}

// settleDelay is how long a WORKING -> not-WORKING publish waits before it
// reaches a client.
//
// The window exists because the worker sees work ending and the same work
// resuming as two events microseconds apart. A backgrounded shell completes and
// the CLI wakes the agent into a new turn. A subagent's own shell completes and
// the CLI restarts that subagent, which ends its registry row and reopens it in
// the same output burst. Publishing the gap rings the completion sound and drops
// the spinner for an instant, and the work then carries on -- which tells the
// user their agent finished at the moment it started again.
//
// Every genuine settle pays it, and the price rises with the value. The sound,
// the thinking indicator and the Interrupt button are all this much late. The
// browser's close guard is late too, because it reads its cached copy of the
// published state rather than asking the Worker. A tab closed inside the window
// therefore warns about work that already finished. Three seconds covers a wake
// that needs the CLI to start a whole new turn. A few hundred milliseconds would
// cover only the same-burst reopen, so the window takes the longer value and
// pays the cost above.
//
// Only a stop that something can RESUME pays it. A stop the user must clear --
// a permission prompt -- publishes at once, because no wake can arrive while the
// agent waits for an answer. See settleCanResumeLocked.
//
// This derivation is exact while a settle waits. AgentActivitySnapshot reads the
// inputs and never consults the window, so ListAgents and the CLI close guard
// answer correctly throughout; only what was BROADCAST lags. A client that
// CACHES the published state must therefore read the PUBLISHED value and not
// this one, or its cache and the later broadcast disagree and the settle edge
// disappears between them. AgentActivityPublished is that read.
const settleDelay = 3 * time.Second

// settleStopper is the part of *time.Timer a held settle needs.
type settleStopper interface{ Stop() bool }

// settleMode says what a refresh does with a settle it derives.
//
// An int, not a bool, so the ZERO value is the debounced mode. A bool put
// settleImmediate at zero, which made a forgotten field or an unset variable
// silently turn the debounce off.
type settleMode int

const (
	// settleHeld waits out the debounce window, so work that resumes at once
	// never reaches a client as a stop. Every ordinary input uses it, and it is
	// the zero value.
	settleHeld settleMode = iota
	// settleImmediate publishes at once, and supersedes any window in flight.
	// Three reasons ask for it. The window closing, which IS the settle's
	// delivery. An entry about to be retired, whose held settle has no later
	// refresh to deliver it. And a process boundary -- for the START, not the
	// exit: resetAgentActivity clears pendingControl and the new process is
	// alive, so settleCanResumeLocked calls that stop RESUMABLE and would hold
	// the "a new process took over and it owns no turn" publish for a whole
	// window. NoteAgentProcessStarted says why idle is the only honest answer
	// there, and a spinner that waits three seconds for it is not one.
	//
	// "nothing can resume this stop" is NOT one of them. That rule belongs to the
	// derivation, which reads it from its own inputs -- see settleCanResumeLocked.
	// The two overlap on a dead process and separate on a live one, so neither
	// replaces the other. Do not delete a settleImmediate because the derivation
	// appears to cover it: check whether the process is alive at that call site.
	settleImmediate
)

// afterSettleDelay schedules f at the end of the settle window.
//
// It goes through the seam rather than calling time.AfterFunc directly, so a
// test fires the window on demand. Sizing this window with a real timer would
// let the machine that runs the suite decide whether a case passes.
func (h *OutputHandler) afterSettleDelay(f func()) settleStopper {
	if h.newSettleTimer != nil {
		return h.newSettleTimer(settleDelay, f)
	}
	return time.AfterFunc(settleDelay, f)
}

// holdSettleLocked opens the window for a settle, unless one already runs.
// Caller must hold st.mu.
//
// It never RE-arms. The window opens at the edge that stopped the work, and a
// second derivation of the same stop is not a second edge.
// Restarting there would let a busy registry push a real
// settle out indefinitely.
//
// It reports whether a window now runs, which is false only when Shutdown
// latched h.shuttingDown. The caller must then PUBLISH rather than return: a
// refusal that swallowed the settle would lose it for good, because the client
// still holds WORKING and no later refresh can find the edge again. The
// counterpart of the latch is activityRefreshes: every armed window holds one
// count, which Shutdown joins after it cancels.
func (h *OutputHandler) holdSettleLocked(st *agentActivity, agentID, rootAgentID string) bool {
	if st.settlePending {
		return true
	}
	finish := h.beginActivityRefresh(rootAgentID)
	if finish == nil {
		return false
	}
	st.settleGen++
	gen := st.settleGen
	st.settlePending = true
	timer := h.afterSettleDelay(func() {
		defer finish()
		h.deliverHeldSettle(agentID, rootAgentID, gen)
	})
	st.settleTimer = &trackedSettleTimer{timer: timer, finish: finish}
	return true
}

type trackedSettleTimer struct {
	timer  settleStopper
	finish func()
}

func (t *trackedSettleTimer) Stop() bool {
	if !t.timer.Stop() {
		return false
	}
	t.finish()
	return true
}

// cancelSettleLocked stops a held settle's timer. Caller must hold st.mu.
//
// A Stop that reports false means the timer already fired and its callback runs
// now. This call cannot recall it, so it retires the callback instead: moving
// settleGen makes deliverHeldSettle return without publishing. That token is
// what the comment here used to claim the re-derivation gave for free, and the
// re-derivation does not give it. Against a retired entry or a dead process,
// the callback derives a state that DIFFERS from `published` and publishes it.
//
// It leaves settlePending alone. Stopping the timer says nothing about whether a
// client learned the work stopped; only a publish and voidHeldSettleLocked do.
func (st *agentActivity) cancelSettleLocked() {
	if st.settleTimer == nil {
		return
	}
	st.settleGen++
	st.settleTimer.Stop()
	st.settleTimer = nil
}

// cancelSettle is cancelSettleLocked with the entry's lock. Caller must NOT hold
// st.mu.
func (st *agentActivity) cancelSettle() {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.cancelSettleLocked()
}

// voidHeldSettleLocked drops a held settle because the work came back, and drops
// the count that settle was carrying with it. Caller must hold st.mu.
//
// The count described the turn that stopped, and that stop did not last. The
// settle that eventually comes belongs to the work running NOW, so it must alert
// unconditionally -- the same rule setTurnActive applies to a clear that settles
// nothing. Keeping a zero here would silence the settle that follows, which is
// the failure that rule exists to prevent.
//
// It reads settlePending, not settleTimer. The handle is already nil on both
// paths that reach here through settleImmediate, so testing it made this
// function a no-op exactly when a resume raced the window's own delivery.
func (st *agentActivity) voidHeldSettleLocked() {
	if !st.settlePending {
		return
	}
	st.cancelSettleLocked()
	st.settlePending = false
	st.settledToolUses = nil
	st.acceptedTurnEnd = false
}

// deliverHeldSettle publishes the settle whose window just closed. `gen`
// identifies the window, and a later cancel retires this call by moving it.
//
// It re-derives rather than replaying the value the window captured, so a state
// that moved inside the window reaches the client as what it IS. An agent that
// went back to working publishes nothing at all, which is the case the window
// exists for.
//
// It resolves the entry with Load and not activityFor. Minting here would
// re-create the entry ForgetActivity just deleted, and publish for an agent that
// no longer has a tab.
func (h *OutputHandler) deliverHeldSettle(agentID, rootAgentID string, gen uint64) {
	v, ok := h.activity.Load(agentID)
	if !ok {
		return
	}
	st := v.(*agentActivity)
	st.mu.Lock()
	if st.settleGen != gen {
		// A cancel retired this window. Whatever it did with the settle stands,
		// and the handle now standing belongs to a LATER window that must keep it.
		st.mu.Unlock()
		return
	}
	// Release the slot, so the ticket guard below can drop this call without
	// leaving a handle that blocks every later settle from opening a window.
	st.settleTimer = nil
	st.mu.Unlock()
	seq := h.activitySeq.Add(1)
	h.refreshActivityIn(st, agentID, rootAgentID, h.backgroundTaskRows(rootAgentID), seq, settleImmediate)
}

// publishStopMark republishes agentID after its stop mark moved, off the
// caller's goroutine.
//
// The broadcast ends in SendStream, which blocks on a slow watcher, and the stop
// itself is on the other side of this call: a delivery that waited here would be
// as late as the slowest open tab. resetAgentActivity defers its publish for the
// same reason, and the two share the WaitActivityRefreshes join that keeps a
// refresh from reading the registry after Shutdown closed the database.
//
// The TICKET is taken HERE and not inside the goroutine. A refused stop calls
// both halves in order, and the ticket is what makes the entry apply them in
// that order however the two goroutines are scheduled -- otherwise the
// withdrawal could publish first and the optimistic stop would overwrite it,
// leaving a running agent reading idle.
//
// settleImmediate, because no wake can undo a stop the reader asked for, and
// because the withdrawal that follows a refusal must void a window rather than
// land behind one.
func (h *OutputHandler) publishStopMark(agentID, rootAgentID string) {
	// The count this takes is the GOROUTINE's, which Shutdown joins. Without it the
	// goroutine reads the registry and broadcasts after the caller closed the
	// database. holdSettleLocked takes its count the same way.
	rootAgentID = h.resolveRoot(agentID, rootAgentID)
	finish := h.beginActivityRefresh(rootAgentID)
	if finish == nil {
		return
	}
	seq := h.activitySeq.Add(1)
	go func() {
		defer finish()
		h.refreshActivityFrom(agentID, rootAgentID, h.backgroundTaskRows(rootAgentID), seq, settleImmediate)
	}()
}

func (st *agentActivity) setTurnActiveLocked(active bool) {
	st.turnActive = active
	st.turnActiveAtomic.Store(active)
}

func (h *OutputHandler) isTurnActiveFast(agentID string) bool {
	if v, ok := h.activity.Load(agentID); ok {
		return v.(*agentActivity).turnActiveAtomic.Load()
	}
	return false
}

// publishSpanActivity republishes a root agent's activity after its open-span
// set transitions between empty and non-empty, off the caller's goroutine so
// OpenSpan/CloseSpan/ResetSpans never block stdout readers or acquire st.mu
// under provider locks. When turnActive is already true, activityStateLocked is
// invariant to hasOpenSpans, so the refresh is skipped; a concurrent
// setTurnActive(false) still observes the span change under the tracker mutex.
func (h *OutputHandler) publishSpanActivity(rootAgentID string, mode settleMode) {
	if rootAgentID == "" || h.isTurnActiveFast(rootAgentID) {
		return
	}
	finish := h.beginActivityRefresh(rootAgentID)
	if finish == nil {
		return
	}
	seq := h.activitySeq.Add(1)
	go func() {
		defer finish()
		h.refreshActivityFrom(rootAgentID, rootAgentID, h.backgroundTaskRows(rootAgentID), seq, mode)
	}()
}

// CancelHeldSettles drops every settle window still open. Shutdown calls it
// BEFORE it joins the deferred refreshes, so no timer reads the registry or
// broadcasts once the caller closes the database.
//
// The order matters in both directions. An armed window holds an
// activityRefreshes count, so joining first would park Shutdown for a whole
// settleDelay. And holdSettleLocked refuses to arm once the latch is set, so
// nothing can open a window after this call.
//
// The process exits already cancel each window they reach, because they publish
// through settleImmediate. This call is the redundant guard: it stays correct
// whatever order the exits ran in. It costs one pass over a map that holds one
// entry per open tab.
func (h *OutputHandler) CancelHeldSettles() {
	h.activity.Range(func(_, v any) bool {
		v.(*agentActivity).cancelSettle()
		return true
	})
}

// activityInputs are the derivation's inputs from OUTSIDE the entry. Reading
// them takes the registry cache lock and can reach the database, so they are
// read before the entry's own lock and never underneath it.
type activityInputs struct {
	registryWorking bool
	activeTasks     int32
	// taskStatus is the canonical background-task status for a virtual child
	// agent (bgtask.StatusUnspecified for roots or children without a row).
	taskStatus bgtask.Status
	// hasOpenSpans is populated under st.mu so it stays atomic with
	// SettleIdleRootStop resetting spans and rotating st.scope.
	hasOpenSpans bool
	processAlive bool
	// childID is empty for a root, which is what selects the roll-up rule.
	childID string
}

// activityStateLocked is THE rule, against inputs the caller already gathered.
// Caller must hold st.mu, so the entry's own inputs are read in the same
// critical section that records the answer.
//
// The order is not arbitrary. A dead process is idle whatever else is recorded.
// An agent blocked on a permission prompt is WAITING even mid-turn, because the
// user is the one holding it up -- the indicator must not spin, and the close
// guard must still warn. Only then does running work count.
func activityStateLocked(st *agentActivity, in activityInputs) leapmuxv1.AgentActivityState {
	if !in.processAlive {
		return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	}
	// A child's visible state follows its canonical activity row.
	// Related task outcomes cannot keep the child working.
	// This derivation ignores the child's native turn flag and pending prompts.
	// A registry-only child needs no turn-start signal.
	// A child with native turns still retains that signal for its queue and retirement.
	if in.childID != "" {
		return idleOrWorking(in.registryWorking || in.activeTasks > 0)
	}
	// The turn and open root spans the provider reports, minus a stop the user
	// requested. The flags stay true until the provider answers the stop, and
	// that answer is a whole round trip away -- so every read below uses these
	// values, or the Interrupt button puts its own spinner back. See
	// stopRequestedLocked.
	//
	// Background tasks in the registry outlive a root stop, so activeTasks and
	// registryWorking are not masked by stopRequestedLocked.
	stopped := st.stopRequestedLocked()
	turnRunning := st.turnActive && !stopped
	spansRunning := in.hasOpenSpans && !stopped
	wakeupPending := st.wakeupPending && !stopped
	// A prompt with neither an active turn nor an open root span behind it does
	// NOT make the agent wait: a background task can ask for permission after
	// its agent's turn ended, and what a close would interrupt there is the
	// task, which activeTasks already reports.
	if len(st.pendingControl) > 0 && (turnRunning || spansRunning) {
		return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
	}
	if len(st.pendingControl) > 0 {
		return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
	}
	return idleOrWorking(turnRunning || spansRunning || wakeupPending || in.registryWorking || in.activeTasks > 0)
}

// settleCanResumeLocked answers whether a wake can undo the stop this refresh
// derived, which is the only case the debounce window is worth paying for.
// Caller must hold st.mu.
//
// The window exists for a stop the CLI takes back microseconds later. A
// backgrounded shell completes and wakes the agent into a new turn, or a
// subagent's shell completes and the CLI restarts that subagent. An agent
// blocked on a permission prompt is a different stop. Nothing can resume it
// until the user answers, so holding it spins the thinking indicator at somebody
// who is being asked a question, and delays the alert that asks them.
//
// Worse than late. If the answer arrives inside the window, the refresh it
// drives derives WORKING again and VOIDS the settle. The prompt's state then
// never reaches the client at all, and no alert ever rings for it.
//
// A dead process is the same class, reached the other way: nothing can resume a
// stop whose process is gone. So is a stop the USER asked for -- see
// NoteAgentStopRequested. The rule lives here rather than at each call site, so
// no caller can hold a settle that nothing can ever undo.
//
// Only a ROOT can be blocked, because activityStateLocked answers a child from
// its registry row and never reads pendingControl.
func settleCanResumeLocked(st *agentActivity, in activityInputs) bool {
	if !in.processAlive || st.stopRequestedLocked() {
		return false
	}
	return in.childID != "" || len(st.pendingControl) == 0
}

func idleOrWorking(working bool) leapmuxv1.AgentActivityState {
	if working {
		return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	}
	return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE
}

// activityFor returns agentID's entry, creating it on first sight. A non-empty
// rootAgentID is recorded so later callers that know only an agent id can still
// resolve the feeding process.
func (h *OutputHandler) activityFor(agentID, rootAgentID string) *agentActivity {
	v, ok := h.activity.Load(agentID)
	if !ok {
		v, _ = h.activity.LoadOrStore(agentID, &agentActivity{rootAgentID: rootAgentID})
	}
	st := v.(*agentActivity)
	if rootAgentID != "" {
		st.mu.Lock()
		st.rootAgentID = rootAgentID
		st.mu.Unlock()
		h.indexTreeChild(agentID, rootAgentID, st)
	}
	return st
}

// indexTreeChild records a child under its root, so treeChildIDs can ask for one
// tree instead of walking every agent this worker ever published for.
//
// A derived copy, not a second source of truth: the entry's own rootAgentID is
// the authority, this is written from the same call that writes it, and
// ForgetActivity deletes from both. The data flows one way, and rebuilding this
// from the map is a walk of the map.
func (h *OutputHandler) indexTreeChild(agentID, rootAgentID string, st *agentActivity) {
	if agentID == rootAgentID {
		return
	}
	v, _ := h.treeChildren.LoadOrStore(rootAgentID, &sync.Map{})
	v.(*sync.Map).Store(agentID, st)
}

// resolveRoot fills in the feeding process's id when the caller does not know
// it, falling back to the agent's own id for an agent no sink ever registered.
func (h *OutputHandler) resolveRoot(agentID, rootAgentID string) string {
	if rootAgentID != "" {
		return rootAgentID
	}
	if v, ok := h.activity.Load(agentID); ok {
		st := v.(*agentActivity)
		st.mu.Lock()
		known := st.rootAgentID
		st.mu.Unlock()
		if known != "" {
			return known
		}
	}
	return agentID
}

// activityRemoval retains one exact entry and its prepared held-settle inputs.
type activityRemoval struct {
	activity    *agentActivity
	agentID     string
	rootAgentID string
	inputs      activityInputs
	sequence    uint64
	deliver     bool
}

// prepareActivityRemoval reads external inputs before a mutation lease begins.
// It changes no activity field or timer.
// An active control mutation retains the entry and refuses preparation.
func (h *OutputHandler) prepareActivityRemoval(agentID string) *activityRemoval {
	value, exists := h.activity.Load(agentID)
	if !exists {
		return nil
	}
	activity := value.(*agentActivity)
	activity.mu.Lock()
	if activity.controlMutations > 0 {
		activity.mu.Unlock()
		return nil
	}
	removal := &activityRemoval{activity: activity, agentID: agentID, rootAgentID: activity.rootAgentID, deliver: activity.settlePending}
	activity.mu.Unlock()
	if removal.rootAgentID == "" {
		removal.rootAgentID = agentID
	}
	if removal.deliver {
		removal.sequence = h.activitySeq.Add(1)
		removal.inputs = h.externalActivityInputs(agentID, removal.rootAgentID, h.backgroundTaskRows(removal.rootAgentID))
	}
	return removal
}

// removeActivityLocked checks and removes only the prepared entry.
// The caller holds the root mutation lease.
// True means that this attempt completed or met a retention guard.
// False requires fresh external preparation before any timer or map mutation.
func (h *OutputHandler) removeActivityLocked(removal *activityRemoval) (bool, activityPublishDecision) {
	if removal == nil {
		return true, activityPublishDecision{}
	}
	activity := removal.activity
	activity.mu.Lock()
	current, exists := h.activity.Load(removal.agentID)
	if !exists || current != activity || activity.controlMutations > 0 {
		activity.mu.Unlock()
		return true, activityPublishDecision{}
	}
	if activity.settlePending && (!removal.deliver || removal.sequence < activity.publishedSeq) {
		activity.mu.Unlock()
		return false, activityPublishDecision{}
	}
	activity.cancelSettleLocked()
	activity.mu.Unlock()
	var decision activityPublishDecision
	if removal.deliver {
		decision = h.enqueueActivity(activity, removal.agentID, removal.rootAgentID, removal.inputs, removal.sequence, settleImmediate)
	}
	activity.mu.Lock()
	if activity.controlMutations > 0 {
		activity.mu.Unlock()
		return true, decision
	}
	h.noteChildRetired(removal.agentID, removal.rootAgentID)
	removed := h.activity.CompareAndDelete(removal.agentID, activity)
	activity.mu.Unlock()
	if removed {
		h.removeActivityIndex(removal.agentID, removal.rootAgentID, activity)
	}
	return true, decision
}

// ForgetActivity removes an agent's exact activity entry during per-agent cleanup.
// It prepares held-settle inputs outside the root lease and delivers after release.
func (h *OutputHandler) ForgetActivity(agentID string) {
	for {
		removal := h.prepareActivityRemoval(agentID)
		if removal == nil {
			return
		}
		mutation := h.transcriptMutationMutex(removal.rootAgentID)
		mutation.Lock()
		completed, decision := h.removeActivityLocked(removal)
		mutation.Unlock()
		if !completed {
			continue
		}
		h.notifyActivityPublished(agentID, decision)
		return
	}
}

func (h *OutputHandler) removeActivityIndex(agentID, rootAgentID string, st *agentActivity) {
	if rootAgentID != agentID {
		if v, ok := h.treeChildren.Load(rootAgentID); ok {
			v.(*sync.Map).CompareAndDelete(agentID, st)
		}
	}
	// A root takes its whole index with it, so a tree that closes leaves nothing.
	h.treeChildren.Delete(agentID)
}

// retireActivity rechecks automatic retirement after the activity broadcast.
// A newer turn or control mutation can supersede the earlier idle decision.
// CompareAndDelete preserves a replacement entry with the same agent ID.
func (h *OutputHandler) retireActivity(agentID string, st *agentActivity) {
	st.mu.Lock()
	if !st.retirableLocked() || st.published == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING {
		st.mu.Unlock()
		return
	}
	rootAgentID := st.rootAgentID
	h.noteChildRetired(agentID, rootAgentID)
	removed := h.activity.CompareAndDelete(agentID, st)
	st.mu.Unlock()
	if removed {
		h.removeActivityIndex(agentID, rootAgentID, st)
	}
}

func (h *OutputHandler) noteChildRetired(agentID, rootAgentID string) {
	if agentID == "" || rootAgentID == "" || agentID == rootAgentID {
		return
	}
	if v, ok := h.activity.Load(rootAgentID); ok {
		v.(*agentActivity).childRetireGen.Add(1)
	}
}

// AgentActivity is what the Worker knows about one agent's work: the state,
// the count that lets a close guard name what it would interrupt, and (for a
// virtual child agent) the status of its canonical background-task row.
type AgentActivity struct {
	State                  leapmuxv1.AgentActivityState
	ActiveTasks            int32
	TaskStatus             bgtask.Status
	PendingControlRequests int32
}

// Working reports whether a turn or a background task is in flight. The
// thinking indicator and the Interrupt button read this one, and a permission
// prompt deliberately turns it off: the user is looking straight at the prompt.
func (a AgentActivity) Working() bool {
	return a.State == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
}

// InterruptsWork reports whether closing this tab would stop something. It
// differs from Working precisely for a blocked agent, whose turn a close still
// kills.
//
// Both close guards resolve to this RULE, but they no longer read the same
// value, and the debounce is why. The CLI guard asks the Worker and gets the
// exact derivation; the browser guard reads its cached copy of the published
// state, which lags by up to settleDelay. So for the length of one window the
// CLI lets a close through and the browser still warns. See settleDelay.
func (a AgentActivity) InterruptsWork() bool {
	return a.State == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING ||
		a.State == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER
}

// AgentBusy reports whether agentID is working, without broadcasting. The READ
// path behind the thinking indicator, so a list query and a live event can never
// disagree about the rule.
func (h *OutputHandler) AgentBusy(agentID, rootAgentID string) bool {
	return h.AgentActivitySnapshot(agentID, rootAgentID).Working()
}

// AgentActivitySnapshot is THE definition of "what is this agent doing". Every
// surface -- the thinking indicator, the Interrupt button, the close guard in
// the browser and in the CLI -- resolves to this one rule.
//
// It returns State and ActiveTasks together because callers that read the
// activity state also need the active background-task count (for AgentInfo and
// CLI refusal messages). Asking separately read the registry twice per agent,
// on a path that runs for every row of a ListAgents reply.
//
// The order is not arbitrary. A dead process is idle whatever else is recorded.
// An agent blocked on a permission prompt reports WAITING_FOR_USER (not
// WORKING, because the user is holding it up, while InterruptsWork still treats
// it as active work). Only then does running work report WORKING.
func (h *OutputHandler) AgentActivitySnapshot(agentID, rootAgentID string) AgentActivity {
	activity, _ := h.agentActivityWithRows(agentID, rootAgentID)
	return activity
}

// agentActivityWithRows resolves rootAgentID, reads the root's background-task
// rows once, and returns both the derived activity and the rows slice.
func (h *OutputHandler) agentActivityWithRows(agentID, rootAgentID string) (AgentActivity, []bgtask.Item) {
	return h.agentActivityWithRowsCtx(context.Background(), agentID, rootAgentID)
}

// agentActivityWithRowsCtx is agentActivityWithRows with an optional caller
// context linked to shutdown so an external inspection cancels cold-cache
// SQLite loads promptly when the caller or shutdown cancels.
func (h *OutputHandler) agentActivityWithRowsCtx(ctx context.Context, agentID, rootAgentID string) (AgentActivity, []bgtask.Item) {
	rootAgentID = h.resolveRoot(agentID, rootAgentID)
	rows := h.backgroundTaskRowsCtx(ctx, rootAgentID)
	return h.activitySnapshotFrom(agentID, rootAgentID, rows), rows
}

// AgentActivityPublished is the last state this Worker BROADCAST for agentID,
// which is what a client that caches the pushed state already holds.
//
// The catch-up baseline reads this rather than AgentActivitySnapshot, and the
// difference is a lost alert. While a settle waits out its window the snapshot
// answers IDLE and the broadcast still says WORKING. A tab that promotes to FULL
// inside the window is then seeded with the exact IDLE. The window's own
// AgentActivityChanged arrives as a no-op, the client sees no WORKING ->
// not-WORKING edge, and neither the completion sound nor the tab badge comes. A
// baseline drawn from the value the live events carry cannot lose that edge.
// Every other reader wants the exact answer -- see AgentActivitySnapshot.
//
// It falls back to the exact derivation when this Worker published nothing yet.
// That is safe rather than a hole: a window opens only where `published` is
// WORKING, and `published` is written only together with hasPublished, so no
// window can be open when this returns the fallback.
func (h *OutputHandler) AgentActivityPublished(agentID, rootAgentID string) leapmuxv1.AgentActivityState {
	if state, ok := h.loadPublishedActivity(agentID); ok {
		return state
	}
	return h.AgentActivitySnapshot(agentID, rootAgentID).State
}

// agentActivityForReply reuses the exact sample when nothing was published.
func (h *OutputHandler) agentActivityForReply(ctx context.Context, agentID, rootAgentID string) (AgentActivity, leapmuxv1.AgentActivityState) {
	exact, _ := h.agentActivityWithRowsCtx(ctx, agentID, rootAgentID)
	published, ok := h.loadPublishedActivity(agentID)
	if !ok {
		published = exact.State
	}
	return exact, published
}

func (h *OutputHandler) loadPublishedActivity(agentID string) (leapmuxv1.AgentActivityState, bool) {
	// Load, not activityFor: a pure read must not mint an entry.
	if v, ok := h.activity.Load(agentID); ok {
		st := v.(*agentActivity)
		st.mu.Lock()
		published, has := st.published, st.hasPublished
		st.mu.Unlock()
		return published, has
	}
	return leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED, false
}

// activitySnapshotFrom derives activity for a resolved root and an existing registry snapshot.
func (h *OutputHandler) activitySnapshotFrom(agentID, rootAgentID string, rows []bgtask.Item) AgentActivity {
	in := h.externalActivityInputs(agentID, rootAgentID, rows)
	if !in.processAlive {
		// Answered without touching the entry, so a pure read of a dead agent
		// creates none. A process that is gone waits for nobody either.
		return AgentActivity{
			State:       leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
			ActiveTasks: in.activeTasks,
			TaskStatus:  in.taskStatus,
		}
	}
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	defer st.mu.Unlock()
	if in.childID == "" {
		// Read open root spans under st.mu so this snapshot stays atomic with
		// SettleIdleRootStop resetting spans and rotating st.scope.
		in.hasOpenSpans = h.hasOpenRootSpans(rootAgentID)
	}
	return AgentActivity{
		State:                  activityStateLocked(st, in),
		ActiveTasks:            in.activeTasks,
		TaskStatus:             in.taskStatus,
		PendingControlRequests: int32(len(st.pendingControl)),
	}
}

// externalActivityInputs gathers everything the derivation needs from outside
// the entry.
func (h *OutputHandler) externalActivityInputs(agentID, rootAgentID string, rows []bgtask.Item) activityInputs {
	childID := ""
	if agentID != rootAgentID {
		childID = agentID
	}
	// Outcomes and canonical activity are independent. Child tabs select only
	// canonical authority, while root tabs consider the whole registry.
	activity := backgroundTaskActivityFor(rows, childID)
	// The cap can hide canonical activity while a related outcome remains
	// visible. Only canonical presence permits skipping the storage fallback.
	if childID != "" && !activity.found {
		activity = h.storedChildActivity(childID)
	}
	if childID == "" {
		// Retained hidden work must prevent an early root settle. Its activity
		// and task count remain separate even when the display cap hides it.
		hidden := h.hiddenBackgroundTaskActivity(rootAgentID)
		activity.activeTasks += hidden.activeTasks
		activity.working = activity.working || hidden.working
	}
	return activityInputs{
		activeTasks:     activity.activeTasks,
		registryWorking: activity.working,
		taskStatus:      activity.taskStatus,
		processAlive:    h.isProcessRunning(rootAgentID),
		childID:         childID,
	}
}

// hiddenActiveTasks reports how many still-running rows the display cap dropped
// from this root's list.
func (h *OutputHandler) hiddenActiveTasks(rootAgentID string) int32 {
	return h.hiddenBackgroundTaskActivity(rootAgentID).activeTasks
}

func (h *OutputHandler) hiddenBackgroundTaskActivity(rootAgentID string) backgroundTaskActivity {
	if h.queries == nil {
		return backgroundTaskActivity{}
	}
	value, exists := h.bgtasks.Load(rootAgentID)
	if !exists {
		return backgroundTaskActivity{}
	}
	cache := value.(*bgTaskCache)
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	return backgroundTaskActivity{activeTasks: cache.evictedActive.count(), working: cache.evictedActive.hasWorking()}
}

// isProcessRunning answers the process path through the seam, falling back to
// the agent manager. A handler with neither reports idle: no process, no work.
//
// AgentAlive, not HasAgent. The Manager keeps the slot registered through the
// whole exit callback, so that callback can pause durable input before another
// process starts -- and the same callback clears the pending prompts and ends
// the registry rows. HasAgent answers yes for all of it, so the removal of the
// LAST prompt derives busy (the turn flag is still set) and broadcasts it. The
// client then shows the spinner and the Interrupt button again, for an agent
// whose process already died.
func (h *OutputHandler) isProcessRunning(rootAgentID string) bool {
	if h.processRunning != nil {
		return h.processRunning(rootAgentID)
	}
	return h.agents.AgentAlive(rootAgentID)
}

// backgroundTaskRows returns the root's registry display list.
//
// The DISPLAY list rather than a table count, so the root pays no DB round trip
// on the registry chokepoint and its answer matches the Background tasks list
// the client renders. The COUNT saturates at bgtask.MaxTasks per kind, which is
// what a display count should do -- it is the number the sidebar shows.
//
// The list alone is NOT exact for the root, and the caller corrects it. The cap
// gives up an ACTIVE row when a full pool of 64 holds no finished one
// (makeRoomLocked falls through to evictOldestInBucketLocked), and a row that
// arrives already final evicts a running one the same way. A LINKED row survives
// that in the table (retention.keep), so the subagent keeps running with no row
// here. externalActivityInputs adds those back from the registry's own count of
// what it hid -- see hiddenActiveTasks -- because without it a root that fanned
// out that wide settles while a subagent still runs.
//
// Working unlinked rows also survive eviction. Their hidden keys contribute to
// the root's count until completion, including shell tasks and child rows whose
// transcript linkage is not available yet.
//
// A CHILD's question is different, and the cap changes it sooner: see the miss
// path in AgentActivitySnapshot.
func (h *OutputHandler) backgroundTaskRows(rootAgentID string) []bgtask.Item {
	return h.backgroundTaskRowsCtx(context.Background(), rootAgentID)
}

func (h *OutputHandler) backgroundTaskRowsCtx(ctx context.Context, rootAgentID string) []bgtask.Item {
	if h.queries == nil {
		// No store, so no registry: there is no work to report.
		return nil
	}
	return h.backgroundTaskRowsIn(ctx, rootAgentID, h.bgTaskCache(rootAgentID))
}

func (h *OutputHandler) backgroundTaskRowsIn(ctx context.Context, rootAgentID string, cache *bgTaskCache) []bgtask.Item {
	rows, err := h.loadActivityRows(ctx, rootAgentID, cache)
	if err != nil {
		// This display read remains best effort when seeding fails. Raw turn
		// state is independent. Process recovery requires explicit approval
		// because native work can start after the Worker observes idleness.
		slog.Warn("activity: load background tasks", "agent_id", rootAgentID, "error", err)
		return nil
	}
	return rows
}

func (h *OutputHandler) loadActivityRows(ctx context.Context, rootAgentID string, cache *bgTaskCache) ([]bgtask.Item, error) {
	if cache == nil {
		return nil, nil
	}
	loadCtx := h.bgTaskCtx()
	if ctx != nil && ctx.Done() != nil {
		linked, cancel := ctxutil.WithLinkedCancel(loadCtx, ctx)
		defer cancel()
		loadCtx = linked
	}
	return h.loadBackgroundTasks(loadCtx, rootAgentID, cache)
}

// hasRegistryRowFor reports whether the display list holds a row for this child
// at all, which is what separates "this subagent finished" from "the list cannot
// say".
//
// An empty id is nobody's row. A registry-only row -- a shell task -- carries no
// child agent id, so a blank query would match the first one and report an
// answer the list never gave. The caller guards this today; the guard is here so
// it does not have to.
func hasRegistryRowFor(rows []bgtask.Item, childAgentID string) bool {
	if childAgentID == "" {
		return false
	}
	return backgroundTaskActivityFor(rows, childAgentID).found
}

type backgroundTaskActivity struct {
	activeTasks int32
	working     bool
	taskStatus  bgtask.Status
	found       bool
}

// storedChildActivity reads canonical authority outside the display list.
// A read failure reports idle with no tasks, which hides the child's spinner and
// Interrupt button. It changes no close warning: closing a subagent tab stops
// nothing, so both close guards exempt it.
func (h *OutputHandler) storedChildActivity(childAgentID string) backgroundTaskActivity {
	if h.queries == nil {
		return backgroundTaskActivity{}
	}
	row, err := h.queries.GetAgentBackgroundTaskByChildAgentID(h.bgTaskCtx(), childAgentID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("activity: read child background task", "child_agent_id", childAgentID, "error", err)
		}
		return backgroundTaskActivity{}
	}
	return backgroundTaskActivityFor([]bgtask.Item{h.bgItemFromRow(row.OwnerAgentID, row)}, childAgentID)
}

// backgroundTaskActivityFor keeps actual task counts separate from working activity.
// Child tabs select only their canonical row; root tabs consider the whole registry.
func backgroundTaskActivityFor(rows []bgtask.Item, childAgentID string) backgroundTaskActivity {
	var activity backgroundTaskActivity
	if childAgentID != "" {
		for i := range rows {
			row := &rows[i]
			if row.ChildAgentID != childAgentID || !row.Role.IsCanonicalChildActivity() {
				continue
			}
			activity.found = true
			activity.taskStatus = row.Status
			if row.Status.IsWorking() {
				activity.working = true
				if row.Role.CountsAsTask() {
					activity.activeTasks = 1
				}
			}
			return activity
		}
		return activity
	}
	for i := range rows {
		row := &rows[i]
		if !row.Status.IsWorking() {
			continue
		}
		activity.working = true
		if row.Role.CountsAsTask() {
			activity.activeTasks++
		}
	}
	return activity
}

// countActiveBackgroundTasks counts task outcomes and combined child-task rows.
func countActiveBackgroundTasks(rows []bgtask.Item, childAgentID string) int32 {
	return backgroundTaskActivityFor(rows, childAgentID).activeTasks
}

// refreshActivity recomputes agentID's activity and broadcasts it if it changed.
// Every input site calls this; none of them broadcasts on its own.
//
// The caller must hold no registry cache lock: this reads the background-task
// cache and then calls BroadcastAgentEvent, which can block on a slow transport.
func (h *OutputHandler) refreshActivity(agentID, rootAgentID string) {
	if agentID == "" {
		return
	}
	rootAgentID = h.resolveRoot(agentID, rootAgentID)
	// The ticket is taken BEFORE the rows are read, so it orders refreshes by
	// the age of the inputs they derive from.
	seq := h.activitySeq.Add(1)
	h.refreshActivityFrom(agentID, rootAgentID, h.backgroundTaskRows(rootAgentID), seq, settleHeld)
}

// refreshActivityForEntry recomputes activity against an entry the caller
// already resolved without minting a replacement entry if ForgetActivity
// removed st from h.activity.
func (h *OutputHandler) refreshActivityForEntry(st *agentActivity, agentID, rootAgentID string) {
	if agentID == "" || st == nil {
		return
	}
	if rootAgentID == "" {
		st.mu.Lock()
		rootAgentID = st.rootAgentID
		st.mu.Unlock()
	}
	rootAgentID = h.resolveRoot(agentID, rootAgentID)
	seq := h.activitySeq.Add(1)
	h.refreshActivityIn(st, agentID, rootAgentID, h.backgroundTaskRows(rootAgentID), seq, settleHeld)
}

// refreshActivityFrom is refreshActivity against a root the caller already
// resolved, registry rows it already holds, and the ticket it took before
// reading them.
//
// The entry's own inputs are read INSIDE the same critical section that records
// the answer. Reading them separately let two refreshes derive, then publish in
// the reverse order, so a stale value latched.
//
// A settle it derives is HELD rather than published, unless the caller asks for
// settleImmediate. See settleDelay for what the window is worth and what it
// costs.
//
// The activity decision and event enqueue share the activity mutex.
// The per-agent FIFO therefore retains the order of accepted transitions.
// Delivery starts after the mutex releases, so a slow watcher holds no activity lock.
func (h *OutputHandler) refreshActivityFrom(agentID, rootAgentID string, rows []bgtask.Item, seq uint64, mode settleMode) {
	h.refreshActivityIn(h.activityFor(agentID, rootAgentID), agentID, rootAgentID, rows, seq, mode)
}

// refreshActivityIn is refreshActivityFrom against an entry the caller already
// resolved.
//
// A held settle's delivery needs this: it holds the entry its window was opened
// on, and resolving again would MINT a replacement for an agent ForgetActivity
// retired in the meantime. See deliverHeldSettle.
func (h *OutputHandler) refreshActivityIn(
	st *agentActivity, agentID, rootAgentID string, rows []bgtask.Item, seq uint64, mode settleMode,
) {
	in := h.externalActivityInputs(agentID, rootAgentID, rows)
	h.finishActivityRefresh(st, agentID, h.enqueueActivity(st, agentID, rootAgentID, in, seq, mode))
}

// activityPublishDecision carries the post-unlock effects of one enqueueActivity
// decision so finishActivityRefresh can record Needs Attention and publish
// AgentStateLevel without holding agentActivity.mu or transcriptMutationMutex.
type activityPublishDecision struct {
	published   bool
	retire      bool
	isRoot      bool
	settling    bool
	state       leapmuxv1.AgentActivityState
	settleSeq   uint64
	settleCause leapmuxv1.AgentSettleCause
	toolUses    *int32
}

// AgentPublishedActivityMeta returns the latest published activity state and
// settle metadata for agentID (used to populate AgentStateLevel).
func (h *OutputHandler) AgentPublishedActivityMeta(agentID, rootAgentID string) (
	state leapmuxv1.AgentActivityState,
	settleSeq uint64,
	lastCause leapmuxv1.AgentSettleCause,
	lastToolUses *int32,
) {
	if v, ok := h.activity.Load(agentID); ok {
		st := v.(*agentActivity)
		st.mu.Lock()
		has := st.hasPublished
		state = st.published
		settleSeq = st.settleSeq
		lastCause = st.lastSettleCause
		if st.lastSettleToolUses != nil {
			n := *st.lastSettleToolUses
			lastToolUses = &n
		}
		st.mu.Unlock()
		if has {
			return state, settleSeq, lastCause, lastToolUses
		}
	}
	if v, ok := h.settleSeqs.Load(agentID); ok {
		settleSeq = v.(*atomic.Uint64).Load()
	}
	return h.AgentActivitySnapshot(agentID, rootAgentID).State, settleSeq, lastCause, lastToolUses
}

func (h *OutputHandler) nextSettleSeq(agentID string) uint64 {
	v, ok := h.settleSeqs.Load(agentID)
	if !ok {
		v, _ = h.settleSeqs.LoadOrStore(agentID, &atomic.Uint64{})
	}
	return v.(*atomic.Uint64).Add(1)
}

func (h *OutputHandler) notifyActivityPublished(agentID string, decision activityPublishDecision) {
	if decision.published && h.onActivityPublished != nil {
		h.onActivityPublished(agentID, decision)
	}
}

func (h *OutputHandler) finishActivityRefresh(st *agentActivity, agentID string, decision activityPublishDecision) {
	h.notifyActivityPublished(agentID, decision)
	if decision.retire {
		h.retireActivity(agentID, st)
	}
}

// enqueueActivity records the activity decision without provider reads or watcher delivery.
func (h *OutputHandler) enqueueActivity(st *agentActivity, agentID, rootAgentID string, in activityInputs, seq uint64, mode settleMode) activityPublishDecision {
	st.mu.Lock()
	if current, _ := h.activity.Load(agentID); current != st {
		st.mu.Unlock()
		return activityPublishDecision{}
	}
	if st.hasPublished && seq < st.publishedSeq {
		// This refresh read its rows before the one that already published. Its
		// answer is older, so it must not overwrite a fresher one.
		st.mu.Unlock()
		return activityPublishDecision{}
	}
	if mode == settleImmediate {
		// A process boundary supersedes any window in flight: no wake can follow a
		// dead process. AFTER the ticket guard, never before -- an older refresh
		// that cancels and then drops itself takes the settle with it, and the tab
		// keeps a spinner for an agent whose process is gone.
		st.cancelSettleLocked()
	}
	if in.childID == "" && in.processAlive {
		// Read open root spans under st.mu so this derivation stays atomic with
		// SettleIdleRootStop resetting spans and rotating st.scope.
		in.hasOpenSpans = h.hasOpenRootSpans(rootAgentID)
	}
	state := activityStateLocked(st, in)
	if st.hasPublished && st.published == state {
		st.publishedSeq = seq
		// The agent is doing what the client already believes it is doing. A held
		// settle described a stop that did not last, so it is void -- this is the
		// cancel that a wake, a subagent restart and a drained input queue all
		// reach. The ticket guard above is what makes it safe: a stale reader
		// cannot cancel a window a fresher one opened.
		st.voidHeldSettleLocked()
		st.mu.Unlock()
		return activityPublishDecision{}
	}
	var toolUses *int32
	var settleCause leapmuxv1.AgentSettleCause
	working := leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING
	settling := state != working && st.published == working
	if settling && mode == settleHeld && settleCanResumeLocked(st, in) {
		// A settle, and this client still does not know the work stopped. Hold
		// it: the CLI resumes the same work microseconds later often enough that
		// publishing here rings the completion sound at the moment the agent
		// starts again. `published` stays WORKING, so the window ending re-derives
		// against the state the client actually holds.
		if h.holdSettleLocked(st, agentID, rootAgentID) {
			st.publishedSeq = seq
			st.mu.Unlock()
			return activityPublishDecision{}
		}
		// Shutdown refused the window. Fall through and publish: the settle has
		// nowhere else to come from once this process stops.
	}
	if settling {
		// The settle edge spends the count the last turn end recorded. A settle
		// that follows no turn end -- a control request, a process exit -- leaves
		// it unset, which is what tells the client to alert unconditionally.
		//
		// Only the WORKING -> not-WORKING edge spends it. A move between IDLE and
		// WAITING_FOR_USER is not a settle, and consuming the count there would
		// silence the settle the turn is still heading for.
		switch {
		case state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER:
			settleCause = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_INPUT_REQUIRED
		case st.acceptedTurnEnd:
			settleCause = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED
			toolUses = st.settledToolUses
		case st.exitedBeforeSettle || !in.processAlive:
			settleCause = leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_PROCESS_EXIT
		}
		st.settledToolUses = nil
		st.acceptedTurnEnd = false
		st.exitedBeforeSettle = false
		st.settleSeq = h.nextSettleSeq(agentID)
		st.lastSettleCause = settleCause
		if toolUses != nil {
			n := *toolUses
			st.lastSettleToolUses = &n
		} else {
			st.lastSettleToolUses = nil
		}
	}
	st.published = state
	st.hasPublished = true
	st.publishedSeq = seq
	decision := activityPublishDecision{
		published:   true,
		isRoot:      in.childID == "",
		settling:    settling,
		state:       state,
		settleSeq:   st.settleSeq,
		settleCause: settleCause,
		toolUses:    toolUses,
	}
	// A finished child can retire after its activity event is published
	// synchronously under agentEvents.run. Read this decision under the mutex
	// that protects its activity fields; retirement runs after the publish call
	// returns and repeats the retention checks.
	retire := in.childID != "" && state != working && in.activeTasks == 0
	// The client learns the state below, so nothing is pending any more --
	// whether this publish delivers a held settle or supersedes one.
	//
	// Cancel the window with it. A fall-through publish reaches here with a
	// window still armed: a prompt, a dead process, the shutdown latch. A handle
	// left behind is one the NEXT settle adopts without opening a window of its
	// own. That settle then lands on somebody else's deadline, and setTurnActive
	// drops the count it should have carried.
	st.cancelSettleLocked()
	st.settlePending = false
	// An activity publication retires no stop attempt. It does not confirm native delivery.
	// A changed turn publication retires the previous scope in setTurnActive.
	decision.retire = retire && st.retirableLocked()
	h.watcher.RecordAgentFact(agentID, semanticevents.AgentFactInput{
		Activity: &semanticevents.AgentActivityFact{
			State:     state,
			ToolCalls: toolUses,
		},
	})
	st.mu.Unlock()
	return decision
}

// retirableLocked reports whether the entry retains no outstanding operation.
// The caller must hold st.mu.
// A published value alone needs no retention. A restarted child publishes a new transition.
// An unspent count or held settle still belongs to an undelivered completion.
// Pending prompts, stop attempts, and control mutations retain their original entry.
// A child with native turns retains its turn flag and publication token for its queue.
// Recreating that entry would reset the token and admit an older turn publication.
func (st *agentActivity) retirableLocked() bool {
	return !st.turnActive && !st.wakeupPending && st.turnSeq == 0 && len(st.pendingControl) == 0 &&
		st.settledToolUses == nil && !st.acceptedTurnEnd && !st.settlePending && st.settleTimer == nil && !st.stopRequestedLocked() && st.controlMutations == 0
}

// refreshActivityTree recomputes the root and every child that owns a registry
// row under it. A process exit and a registry change both move more than one
// tab's answer at once, and a child that is never recomputed keeps a spinner
// that nothing will ever clear.
func (h *OutputHandler) refreshActivityTree(rootAgentID string, mode settleMode) {
	if rootAgentID == "" {
		return
	}
	mutation := h.transcriptMutationMutex(rootAgentID)
	mutation.RLock()
	owner := activityTreeOwner{
		rootAgentID: rootAgentID,
		entry:       h.activityFor(rootAgentID, rootAgentID),
		sink:        h.sinkForAgent(rootAgentID),
	}
	mutation.RUnlock()
	h.refreshOwnedActivityTree(owner, mode)
}

// activityTreeOwner keeps the sink as well as the entry because a control
// mutation can retain the entry after cleanup retires the sink.
type activityTreeOwner struct {
	rootAgentID string
	entry       *agentActivity
	sink        *agentOutputSink
}

// current requires the root transcript mutation lease.
func (owner activityTreeOwner) current(h *OutputHandler) bool {
	entry, _ := h.activity.Load(owner.rootAgentID)
	return entry == owner.entry && h.sinkForAgent(owner.rootAgentID) == owner.sink
}

// refreshOwnedActivityTree takes the cache and activity entries under the root
// mutation lease. It reads the registry and delivers watcher events outside that
// lease. Only the current tree can enqueue a new activity event.
func (h *OutputHandler) refreshOwnedActivityTree(owner activityTreeOwner, mode settleMode) {
	rootAgentID := owner.rootAgentID
	mutation := h.transcriptMutationMutex(rootAgentID)
	type activityRefreshTarget struct {
		id    string
		entry *agentActivity
	}
	var (
		seq     uint64
		rows    []bgtask.Item
		targets []activityRefreshTarget
	)
	for {
		mutation.RLock()
		if !owner.current(h) {
			mutation.RUnlock()
			return
		}
		var cache *bgTaskCache
		if h.queries != nil {
			cache = h.bgTaskCache(rootAgentID)
		}
		mutation.RUnlock()

		// ONE read for the whole tree, and ONE ticket: every tab here derives from
		// the same instant, so they share the age that orders them against a
		// concurrent refresh. Asking per tab reloaded the same list once for the
		// root and once more for every child, and each tab then derived from a
		// different instant.
		retireGen := owner.entry.childRetireGen.Load()
		seq = h.activitySeq.Add(1)
		rows = h.backgroundTaskRowsIn(context.Background(), rootAgentID, cache)
		if h.afterTreeRowsRead != nil {
			h.afterTreeRowsRead(rootAgentID)
		}

		mutation.RLock()
		if !owner.current(h) {
			mutation.RUnlock()
			return
		}
		if owner.entry.childRetireGen.Load() != retireGen {
			mutation.RUnlock()
			continue
		}
		childIDs := h.treeChildIDs(rootAgentID, rows)
		targets = make([]activityRefreshTarget, 1, 1+len(childIDs))
		targets[0] = activityRefreshTarget{id: rootAgentID, entry: owner.entry}
		for _, childID := range childIDs {
			targets = append(targets, activityRefreshTarget{id: childID, entry: h.activityFor(childID, rootAgentID)})
		}
		mutation.RUnlock()
		break
	}

	for _, target := range targets {
		inputs := h.externalActivityInputs(target.id, rootAgentID, rows)
		mutation.RLock()
		if !owner.current(h) {
			mutation.RUnlock()
			return
		}
		decision := h.enqueueActivity(target.entry, target.id, rootAgentID, inputs, seq, mode)
		mutation.RUnlock()
		h.finishActivityRefresh(target.entry, target.id, decision)
	}
}

// treeChildIDs lists every child that needs recomputing under this root.
//
// The display list alone does not answer this. Its cap gives up the oldest
// ACTIVE row when the pool is full, which is exactly why
// AgentActivitySnapshot answers a missing child from the TABLE instead -- so
// the cap can hide a child that was already published BUSY. Recomputing only
// the listed rows leaves that child with a spinner and an Interrupt button
// that nothing ever clears, on a run that already ended.
//
// The activity map holds every child this worker published for, and the cap
// cannot truncate it. Union the two: the list supplies a child whose row
// arrived before any entry did, and the map supplies the child the cap
// dropped.
func (h *OutputHandler) treeChildIDs(rootAgentID string, rows []bgtask.Item) []string {
	seen := make(map[string]struct{}, len(rows))
	childIDs := make([]string, 0, len(rows))
	add := func(childID string) {
		// A root is not its own child, and an empty id is nobody.
		if childID == "" || childID == rootAgentID {
			return
		}
		if _, dup := seen[childID]; dup {
			return
		}
		seen[childID] = struct{}{}
		childIDs = append(childIDs, childID)
	}
	for i := range rows {
		// An ACTIVE row only. A child whose run ended needs recomputing exactly
		// while it still holds an entry, and the index below supplies every one
		// of those. Adding it from a finished row as well would re-create the entry
		// the reap just dropped, on every mutation for the life of the
		// root. That is the accumulation this pair exists to stop.
		if !rows[i].Status.IsFinished() {
			add(rows[i].ChildAgentID)
		}
	}
	if v, ok := h.treeChildren.Load(rootAgentID); ok {
		v.(*sync.Map).Range(func(key, _ any) bool {
			if childID, ok := key.(string); ok {
				add(childID)
			}
			return true
		})
	}
	return childIDs
}

// setTurnActive records the provider's turn bookkeeping and republishes.
// Providers reach it through ProviderServices.SetTurnState.
type turnActiveChange struct {
	activity                       *agentActivity
	scope                          *activityScope
	agentID, rootAgentID           string
	root, active, changed, stopped bool
}

func (h *OutputHandler) setTurnActive(agentID, rootAgentID string, active bool) {
	mutation := h.transcriptMutationMutex(rootAgentID)
	mutation.Lock()
	change := h.recordTurnActive(agentID, rootAgentID, agent.TurnState{Active: active})
	mutation.Unlock()
	h.finishTurnActive(change)
}

// recordTurnActive changes only activity inputs. The caller holds the root mutation lock.
func (h *OutputHandler) recordTurnActive(agentID, rootAgentID string, state agent.TurnState) turnActiveChange {
	root := agentID == rootAgentID
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	active := state.Active
	wakeupPending := !active && state.WakeupPending
	previous := h.scopeLocked(st, rootAgentID)
	newSequence := active && state.TurnSequence != 0 && state.TurnSequence != previous.turnSequence
	turnChanged := st.turnActive != active || newSequence
	changed := turnChanged || st.wakeupPending != wakeupPending
	stopped := st.stopRequestedLocked()
	if turnChanged {
		st.scope = &activityScope{publisher: previous.publisher, turnSequence: state.TurnSequence}
		st.turnSteerable = false
	}
	scope := st.scope
	st.setTurnActiveLocked(active)
	st.wakeupPending = wakeupPending
	if active && (turnChanged || root) {
		st.settledToolUses = nil
		st.acceptedTurnEnd = false
		st.exitedBeforeSettle = false
	}
	st.mu.Unlock()
	return turnActiveChange{activity: st, scope: scope, agentID: agentID, rootAgentID: rootAgentID,
		root: root, active: active, changed: changed, stopped: stopped}
}

// finishTurnActive publishes after the mutation lock is released.
func (h *OutputHandler) finishTurnActive(change turnActiveChange) {
	if !change.changed {
		// A REPEAT publish reports the state the entry already holds, so it
		// answers no stop and must spend no mark: see stopRequestedLocked.
		return
	}
	if change.stopped {
		h.refreshActivityTree(change.rootAgentID, settleImmediate)
	} else {
		h.refreshActivity(change.agentID, change.rootAgentID)
	}
	if change.active || !change.root {
		return
	}
	// Only the settle that THIS clear produces may spend the count. When the
	// refresh above settled the agent it already spent it; when the agent
	// stayed busy, the work still running belongs to some other turn, so the
	// settle that eventually comes is not this turn's. Drop the count there and
	// let that settle alert unconditionally.
	//
	// Without this, a turn that used no tool while an unrelated shell task ran
	// left a zero behind, and the client suppresses a zero. The shell task then
	// finished hours later in silence.
	//
	// A HELD settle is exempt, and reading settlePending is what tells the two
	// apart. That settle IS the one this clear produced, and it still waits in
	// its window. Its count is therefore still unspent. Clearing here would make
	// every ordinary turn end ring, zero-tool turns included.
	change.activity.mu.Lock()
	if change.activity.scope == change.scope && !change.activity.settlePending {
		change.activity.settledToolUses = nil
		change.activity.acceptedTurnEnd = false
	}
	change.activity.mu.Unlock()
}

// acceptTurnPublish answers whether one publish of the turn flag is current,
// and records it when it is.
//
// Two publishes can arrive out of order, and the wrong one winning latches a
// turn that is over: nothing later clears it, so the input queue holds every
// message the user sends after it. Two things can reorder them.
//
// Inside ONE provider process, the reader goroutine that ends a turn and the
// drain goroutine that a busy refusal answers both reach here. Their tokens come
// from one counter under the provider's own lock, so the later token is the
// later read of the flag, and a lower one is stale.
//
// ACROSS processes, a replaced process can still publish: its reader is draining
// the pipe of an agent the Worker already stopped. Its tokens mean nothing to
// the new process, whose counter restarted at zero. publisher identifies the
// SINK the publish came through -- one sink per launch -- so a publish from a
// superseded sink is dropped whatever its token, and the first publish of a new
// one is accepted whatever its token.
func (h *OutputHandler) acceptTurnPublish(agentID, rootAgentID string, publisher any, seq uint64) bool {
	current, ok := h.turnPublisher.Load(rootAgentID)
	if ok && current != publisher {
		return false
	}
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	defer st.mu.Unlock()
	if !ok {
		// No launch adopted a publisher yet, which is the state a bare unit test
		// and the window before the first NoteAgentProcessStarted both leave.
		// Accept, because dropping here would lose the only publisher there is.
		st.turnSeq = seq
		return true
	}
	if seq <= st.turnSeq {
		return false
	}
	st.turnSeq = seq
	return true
}

// adoptTurnPublisher makes one sink the only publisher of an agent's turn flag,
// and forgets the token of the process that came before it. A launch calls it:
// the sink it registers is the one the new process publishes through, and every
// later publish from the old process is answering for a turn that died with it.
func (h *OutputHandler) adoptTurnPublisher(rootAgentID string, publisher any) {
	mutation := h.transcriptMutationMutex(rootAgentID)
	mutation.Lock()
	defer mutation.Unlock()
	st := h.activityFor(rootAgentID, rootAgentID)
	st.mu.Lock()
	h.turnPublisher.Store(rootAgentID, publisher)
	st.turnSeq = 0
	st.mu.Unlock()
}

// TurnActive reports the flag the agent's provider last published. It is the
// SAME value the provider's own SendInput refuses input from, and the same one
// the input queue's dispatch guard follows -- so a caller that must not run into
// a turn asks here rather than deriving an answer of its own.
//
// The clear-context dispatch calls this method for a root.
// A child can still publish its own turn flag for input queue admission.
func (h *OutputHandler) TurnActive(agentID string) bool {
	v, ok := h.activity.Load(agentID)
	if !ok {
		return false
	}
	st := v.(*agentActivity)
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.turnActive
}

// noteTurnEnded records the finished turn's tool-call count for the settle edge
// this turn leads to. It publishes nothing itself: the turn may leave a subagent
// running, in which case the agent stays busy and the count waits.
//
// It takes the root like every other mutator. A child's FIRST touch can be a
// turn end -- a subagent whose result envelope arrives before its task_started,
// so no registry row links it yet -- and an entry created with no root resolves
// against ITSELF. That asks whether a process named after the CHILD runs, and
// none ever does, so the subagent reads idle for the rest of its run.
func (h *OutputHandler) noteTurnEnded(agentID, rootAgentID string, count int32, ok bool) {
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	st.acceptTurnEndLocked(count, ok)
	st.mu.Unlock()
}

// An accepted turn end may omit its tool count. The settle needs both facts.
func (st *agentActivity) acceptTurnEndLocked(count int32, countKnown bool) {
	st.acceptedTurnEnd = true
	st.settledToolUses = nil
	if countKnown {
		st.settledToolUses = &count
	}
}

// noteControlRequestAdded records a permission prompt the agent is now blocked
// on, and republishes: an agent waiting for the user is not busy.
func (h *OutputHandler) noteControlRequestAdded(agentID, rootAgentID, requestID, claimToken string) {
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	if st.pendingControl == nil {
		st.pendingControl = make(map[string]ownedControlRequest, 1)
	}
	previous, dup := st.pendingControl[requestID]
	st.pendingControl[requestID] = ownedControlRequest{claimToken: claimToken, scope: h.scopeLocked(st, rootAgentID)}
	st.mu.Unlock()
	if dup && previous.claimToken == claimToken {
		return
	}
	h.refreshActivity(agentID, rootAgentID)
}

// controlRequestInstance distinguishes replacements that reuse a provider request ID.
type controlRequestInstance struct {
	RequestID  string
	ClaimToken string
}

// noteControlRequestsRemoved removes only the supplied request instances.
// An empty list clears all pending requests during process teardown.
func (h *OutputHandler) noteControlRequestsRemoved(agentID, rootAgentID string, requests ...controlRequestInstance) {
	if h.recordControlRequestsRemoved(agentID, rootAgentID, requests...) {
		h.refreshActivity(agentID, rootAgentID)
	}
}

// recordControlRequestsRemoved changes pending requests without external reads or publication.
func (h *OutputHandler) recordControlRequestsRemoved(agentID, rootAgentID string, requests ...controlRequestInstance) bool {
	st := h.activityFor(agentID, rootAgentID)
	st.mu.Lock()
	changed := false
	if len(requests) == 0 {
		changed = len(st.pendingControl) > 0
		st.pendingControl = nil
	} else {
		for _, request := range requests {
			if control, ok := st.pendingControl[request.RequestID]; ok && control.claimToken == request.ClaimToken {
				delete(st.pendingControl, request.RequestID)
				changed = true
			}
		}
	}
	st.mu.Unlock()
	return changed
}

// NoteAgentProcessExited forces the whole tree idle when the feeding process
// goes away.
//
// This is also the one place that reports a CRASH. HandleAgentProcessExit
// broadcasts no AgentStatusChange, so before this existed a client that lost the
// process kept whatever activity it last saw until some unrelated event
// corrected it.
func (h *OutputHandler) NoteAgentProcessExited(rootAgentID string, output agent.OutputEffectServices) {
	clearedAgents := h.invalidateExitedProcessSessionInfo(rootAgentID, output)
	h.resetProcessActivity(rootAgentID, output, true)
	// Process exit can hold a lifecycle lock. Drain transport work outside that lock.
	if len(clearedAgents) > 0 {
		if finish := h.beginActivityRefresh(rootAgentID); finish != nil {
			go func() {
				defer finish()
				for _, agentID := range clearedAgents {
					h.watcher.DrainAgentEvents(agentID)
				}
			}()
		}
	}
}

func (h *OutputHandler) invalidateExitedProcessSessionInfo(rootAgentID string, output agent.OutputEffectServices) []string {
	mutation := h.transcriptMutationMutex(rootAgentID)
	mutation.Lock()
	defer mutation.Unlock()
	value, registered := h.rootSinks.Load(rootAgentID)
	if !registered {
		return nil
	}
	root := value.(*agentOutputSink)
	// The manager returns the original bundle from NewRootSink. A successor
	// can have registered its own bundle before the old manager callback.
	if output != agent.NewProviderServices(root) {
		return nil
	}
	var clearedAgents []string
	for _, sink := range root.originalSinkTree() {
		if !sink.registeredCurrent() {
			continue
		}
		if h.clearProcessSessionInfo(sink) {
			clearedAgents = append(clearedAgents, sink.agentID)
		}
	}
	return clearedAgents
}

// clearProcessSessionInfo retires the live metadata of this exact sink.
func (h *OutputHandler) clearProcessSessionInfo(sink *agentOutputSink) bool {
	sink.sessionInfoMu.Lock()
	defer sink.sessionInfoMu.Unlock()
	sink.processOutputRetired.Store(true)
	cleared := false
	for _, key := range processExitSessionInfoKeys {
		cleared = h.invalidateCachedLiveSessionInfoLocked(sink, key) || cleared
	}
	return cleared
}

// NoteAgentProcessStarted forces the agent idle as a NEW process takes over.
//
// A restart NEVER resumes a turn, and nothing here tries to bring one back.
// Whatever the old process did died with it: no envelope arrives to close that
// turn, and the new process never began one. The only honest state for a freshly
// started agent is idle, and it stays idle until its provider reports a turn of
// its own.
//
// This runs at the START rather than trusting the exit path to have run first.
// The two are wired independently -- a worker that restarted while the agent was
// mid-turn never ran an exit handler at all -- and a turn flag that survives
// into a new process is one nothing will ever clear: the indicator spins
// forever, the Interrupt button offers to cancel a turn that does not exist, and
// the close guard refuses a tab on work that already stopped.
func (h *OutputHandler) NoteAgentProcessStarted(rootAgentID string) {
	// The sink registered now belongs to the process starting now, and it is the
	// only one whose turn flag counts from here on. See acceptTurnPublish.
	if sink, ok := h.rootSinks.Load(rootAgentID); ok {
		h.adoptTurnPublisher(rootAgentID, sink)
	}
	h.resetAgentActivity(rootAgentID)
}

// resetAgentActivity drops every input and republishes the tree. Shared by the
// two process boundaries, which want exactly the same thing for the same reason:
// no turn is in flight across them.
//
// The reset writes the inputs under the entry's mutex before the process starts. The
// PUBLISH is not: restartAgentLocked calls this holding the per-agent lifecycle
// lock, and a broadcast reaches SendStream, which blocks on a slow transport.
// Publishing there would stall every relaunch behind the slowest watcher, which
// is the rule broadcastBackgroundTasks already states for the registry.
//
// The deferred refresh derives activity from the current inputs of the same tree.
// If a turn starts before the refresh runs, it can publish that turn's activity.
func (h *OutputHandler) resetAgentActivity(rootAgentID string) {
	h.resetProcessActivity(rootAgentID, nil, false)
}

func (h *OutputHandler) resetProcessActivity(rootAgentID string, output agent.OutputEffectServices, exited bool) {
	if rootAgentID == "" {
		return
	}
	mutation := h.transcriptMutationMutex(rootAgentID)
	mutation.Lock()
	if value, registered := h.rootSinks.Load(rootAgentID); exited && output != nil &&
		registered && output != agent.NewProviderServices(value.(*agentOutputSink)) {
		mutation.Unlock()
		return
	}
	st := h.activityFor(rootAgentID, rootAgentID)
	st.mu.Lock()
	st.setTurnActiveLocked(false)
	st.wakeupPending = false
	st.turnSteerable = false
	st.pendingControl = nil
	// The exact exiting process can finish before its held settle reaches the
	// client. Preserve the accepted completion for that transition.
	st.exitedBeforeSettle = exited
	if !exited {
		st.settledToolUses = nil
		st.acceptedTurnEnd = false
	}
	// The stop mark belongs to the process that carried it, so it dies with that
	// process rather than exempting the next one's first stop.
	publisher, _ := h.turnPublisher.Load(rootAgentID)
	st.scope = &activityScope{publisher: publisher}
	st.mu.Unlock()
	owner := activityTreeOwner{rootAgentID: rootAgentID, entry: st, sink: h.sinkForAgent(rootAgentID)}
	mutation.Unlock()
	// The field writes above run whatever the latch says, because
	// AgentActivitySnapshot reads them and a process boundary must leave the
	// entry truthful. Only the deferred refresh is refused: see publishStopMark.
	finish := h.beginActivityRefresh(rootAgentID)
	if finish == nil {
		return
	}
	go func() {
		defer finish()
		h.refreshOwnedActivityTree(owner, settleImmediate)
	}()
}

// beginActivityRefresh tracks an admitted refresh until its finish function
// runs. It returns nil after shutdown closes admission.
//
// The latch test and the Add share refreshLifecycleMu with SetShuttingDown, which
// is what makes the Add happen-before the Wait that Shutdown runs afterwards. The
// caller invokes the finish function exactly once.
func (h *OutputHandler) beginActivityRefresh(rootAgentID string) func() {
	h.refreshLifecycleMu.Lock()
	defer h.refreshLifecycleMu.Unlock()
	if h.shuttingDown.Load() {
		return nil
	}
	h.activityRefreshes.Add()
	finishRoot := h.activityByRoot.begin(rootAgentID)
	return func() {
		finishRoot()
		h.activityRefreshes.Done()
	}
}

// WaitActivityRefreshes joins the deferred tree refreshes resetAgentActivity
// spawned, with no limit. A test uses it as a barrier; Shutdown uses
// waitActivityRefreshesUntil instead.
func (h *OutputHandler) WaitActivityRefreshes() {
	<-h.activityRefreshes.DoneChan()
}

// waitActivityRefreshesUntil joins the deferred tree refreshes
// resetAgentActivity spawned, but not past deadline. Shutdown calls it after
// the processes stop and before it cancels the background-task context, so no
// refresh reads the registry or broadcasts after the caller closes the
// database.
func (h *OutputHandler) waitActivityRefreshesUntil(deadline *drain.Deadline) bool {
	return deadline.Wait(h.activityRefreshes.DoneChan(),
		"shutdown deadline passed while activity refreshes still ran; abandoning them")
}
