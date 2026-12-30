package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/drain"
	"google.golang.org/protobuf/proto"
)

// failedEntryTTL limits how long a FINISHED failure entry stays in the
// registry after fail(), so a long-lived worker with user churn does not
// accumulate entries for failed tabs that nobody closes. The DB
// startup_error column is the authoritative source across restarts, so
// expiry only evicts the in-memory copy; a later read falls back to
// the DB path.
const (
	failedEntryTTL = 5 * time.Minute

	startupAwaitTimerTag         = "startup-await"
	startupPendingResizeTimerTag = "startup-pending-resize"
	startupFailedEvictionTag     = "startup-failed-eviction"
)

// startupEntry tracks the in-flight (or recently-failed) startup of a single
// agent or terminal. It exists to:
//   - expose STARTING / STARTUP_FAILED status to callers of ListAgents /
//     ListTerminals and to Service.agentToProto — status is otherwise derived from
//     "is the process in the Manager?" which doesn't distinguish "starting"
//     from "inactive".
//   - let CloseTab cancel an in-flight startup goroutine.
//   - retain the startup error so the frontend can re-fetch it after a
//     page refresh. The database startup_error column supplies it after
//     registry eviction or a worker restart.
//   - hold a pending terminal resize (cols/rows) that arrived before the
//     PTY was registered in the Manager, so runTerminalStartup can apply
//     it the moment StartTerminal returns.
type startupEntry struct {
	launchDirectories *directoryGuards
	destinationGuards *directoryGuards
	manualRestart     bool
	creation          *creationOperation
	creationResult    creationStartupOutcome
	creationHandedOff bool
	// id is the agent or terminal this entry claims. It travels ON the entry so
	// every transition can check that the map slot still holds THIS entry: a
	// startup goroutine that a close already retired must not retire the
	// replacement startup that reclaimed the same id.
	id string
	// failed is set once startup reaches its failed state. While false and cancel
	// is non-nil, startup is still in progress (STARTING).
	failed       bool
	startupError string
	// startupMessage is the current phase label ("Checking Git status…",
	// "Starting zsh…"). Stored so a late WatchEvents subscriber —
	// typically the client that just opened the tab and subscribed after
	// the initial STARTING broadcast already fired — can surface it
	// through catch-up replay instead of showing a generic fallback.
	startupMessage string
	// prompt holds the provider's active one-time startup confirmation dialog
	// while startup pauses for user input. Nil whenever no prompt is pending.
	prompt *pendingStartupPrompt
	// prompted records that this claim opened an interactive startup prompt.
	// Replacements keep their launch context uncanceled on close/archive unless
	// prompted is true, so post-Proceed OS dialogs (such as macOS Keychain)
	// abort immediately while non-prompted replacements preserve the
	// validateLaunchedAgent late-process stop invariant.
	prompted bool
	cancel   context.CancelFunc
	// evictTimer fires failedEntryTTL after fail() to drop the entry.
	// Stored so cancelAndClear/succeed can Stop() it and release the
	// runtime timer slot early.
	evictTimer *quartz.Timer
	// pendingResize carries the latest ResizeTerminal dims that arrived
	// while the PTY was still being spawned. The backend PTY is created
	// with the placeholder 80x24 from the OpenTerminal request; the
	// frontend's first fit() fires long before the Manager holds the
	// terminal, so without this stash its RPC would land on a not-yet-
	// registered terminal, be dropped, and vim/nvim would see 80x24 on
	// its first TIOCGWINSZ query. runTerminalStartup calls
	// takePendingResize after StartTerminal and applies the result.
	pendingResize    [2]uint16
	hasPendingResize bool
	// resizeSignal notifies waitForPendingResize that a resize has been
	// stashed. Buffered size 1 with non-blocking send so repeated
	// setPendingResize calls don't block and a late wait still sees the
	// most-recent signal — takePendingResize under the lock is the
	// authoritative read.
	resizeSignal chan struct{}
	// resizePermit serializes pending updates and physical resize operations for this startup.
	resizePermit chan struct{}
	// closeDisposition / closeRaced record what a close that landed on this
	// IN-FLIGHT startup decided about the worktree, and that such a close
	// happened at all.
	//
	// They live on the entry rather than in a map keyed by id, because
	// cancelAndClear REMOVES the entry and the startup goroutine reads them
	// afterwards -- holding the entry is what keeps them reachable, and it is
	// what makes them impossible to strand. A parallel map needed two guards to
	// stay correct (skip a FAILED entry, and drop the id from fail()'s evict
	// timer), because fail() installs a FRESH entry for the same id while the
	// goroutine still holds the old one. With the state on the entry that falls
	// out for free: a close after fail() writes to the new entry, which no
	// goroutine is reading.
	closeDisposition closeWorktreeDisposition
	closeRaced       bool
	archiveStopped   bool
	// runEnded marks a startup that the end of its Automation run stopped. Like
	// archiveStopped, it is no failure: the creation keeps its state, and the
	// program starts when the user continues the run. See cancelForRunEnd.
	runEnded bool
	// shutdownStopped marks a startup that the worker shutdown cancelled at
	// its deadline. Like archiveStopped, it keeps the failure that the
	// cancellation causes out of the record; see cancelForShutdown.
	shutdownStopped bool
	phase0Complete  bool
	// replacement marks an entry that holds the id for a PROCESS REPLACEMENT: a
	// restart, a clear or a forced stop, which stops a running process and
	// launches another. Such an entry makes the agent read STARTING, as every
	// entry does. It is not a startup window: the settings handoff that the
	// window defers a refresh to belongs to an open and to a cold start, and a
	// replacement keeps the refresh behavior that it had before it held an entry.
	replacement bool
	// done is closed when this startup stops being IN FLIGHT -- when succeed,
	// fail or cancelAndClear takes the entry out of the map. awaitInFlight
	// waits on it, so a caller that finds the id claimed can wait for the claim
	// holder instead of refusing.
	//
	// Only an entry that begin created carries one. The entry fail installs is a
	// finished record with no goroutine behind it, so awaitInFlight skips a
	// failed entry: nothing behind it is left to wait for.
	done chan struct{}
	// finished closes after the startup goroutine completes its trailing
	// rollback and cleanup work. Archival waits on it before it permits an
	// unarchive resume to register replacement resources for the same tab.
	finished chan struct{}
	// enclosing is the claim of this id whose goroutine still ran when this entry
	// claimed the id, or nil. An entry leaves the map at succeed, fail or a
	// close, and its goroutine returns later. A later claim can therefore find
	// the id free while the goroutine of the earlier claim runs its tail. A
	// process replacement does so on the goroutine of the open that it follows.
	// A close or an archive that reaches this entry must reach that goroutine
	// too, and an archive waits for it. claim sets the field once, before it
	// publishes the entry, and nothing changes it afterwards.
	enclosing *startupEntry
}

// hasFinished reports whether the goroutine of this claim returned. finishEntry
// closes `finished` while it holds startupCore.mu, so a caller that holds the
// lock reads a state that finishEntry cannot change at the same time.
func (e *startupEntry) hasFinished() bool {
	select {
	case <-e.finished:
		return true
	default:
		return false
	}
}

// unfinishedEnclosing returns the nearest enclosing claim whose goroutine did not
// return, or nil. The caller holds startupCore.mu.
func (e *startupEntry) unfinishedEnclosing() *startupEntry {
	for enclosing := e.enclosing; enclosing != nil; enclosing = enclosing.enclosing {
		if !enclosing.hasFinished() {
			return enclosing
		}
	}
	return nil
}

// release closes e.done, so every awaitInFlight waiting on this startup stops
// waiting. The caller holds r.mu and has already taken the entry out of the
// map, which is what makes the close happen exactly once: begin is the only
// writer of an in-flight entry, and one entry leaves the map one time.
func (e *startupEntry) release() {
	if e != nil && e.done != nil {
		close(e.done)
	}
}

// stopEviction stops the pending eviction of a failed entry that left its map
// slot, which releases the runtime timer slot early. It does nothing for an
// entry that never failed.
//
// The caller must NOT hold r.mu. A quartz trap on TimerStop parks the calling
// goroutine inside Stop, and a park under r.mu blocks every other registry
// method until the test releases the trap.
func (e *startupEntry) stopEviction() {
	if e != nil && e.evictTimer != nil {
		e.evictTimer.Stop(startupFailedEvictionTag)
	}
}

// startupCore is the shared state-machine for tracking a set of in-flight
// or recently-failed startups keyed by id. It is embedded by the agent
// and terminal registries which add typed status accessors.
//
// The embedded counter tracks goroutine lifecycles independently of the
// entries map: state transitions (succeed / fail / cancelAndClear) can
// fire while the startup goroutine is still doing trailing work (DB
// writes, broadcasts, git rollback). WaitForInFlight and drainForShutdown
// drain that trailing work so callers — test cleanups and the graceful
// shutdown — observe the filesystem and DB in a quiescent state.
type startupCore struct {
	mu      sync.Mutex
	entries map[string]*startupEntry
	// inflight holds the newest claim of each id whose goroutine did not return
	// (see finishEntry). The claims behind it are reachable through
	// startupEntry.enclosing. A close and an archive reach, through this map, a
	// goroutine whose entry left `entries`.
	inflight map[string]*startupEntry
	// closeInProgress prevents a new start after close cancels the old one
	// but before close stamps the row under the lifecycle lock.
	closeInProgress map[string]int
	// running counts the startup goroutines that did not return. A counter
	// rather than a sync.WaitGroup, because the shutdown waits for it only
	// until its deadline (see drainForShutdown).
	running drain.Counter
	// clock supplies all startup timers. newStartupCore requires a non-nil clock
	// and sets it once, and nothing replaces it after construction, so
	// awaitInFlight, fail and waitForPendingResize read it without r.mu. A test
	// substitutes a fake before it starts the first startup. A write after the
	// first begin is a data race against those three reads.
	clock quartz.Clock
	// claimsClosed refuses every later claim. closeClaims sets it directly
	// before the caller's WaitForInFlight or drainForShutdown: the counter's
	// contract needs that no Add follows the sample a wait takes, and nothing
	// else in the registry enforced it.
	claimsClosed   bool
	claimsClosedCh chan struct{}
	// promptsClosed latches true when graceful shutdown begins canceling
	// pending startup prompts (or when closeClaims runs) so a late setPrompt
	// cannot park on a dialog after shutdown started draining.
	promptsClosed bool
	// entityName labels this registry in wait error messages ("agent" or
	// "terminal"). Empty defaults to "entity".
	entityName string
	// onWaitEnter is an optional test hook invoked right before WaitForStartup
	// blocks on an in-flight entry's done channel.
	onWaitEnter func(id string)
}

func (r *startupCore) entityLabel() string {
	if r.entityName != "" {
		return r.entityName
	}
	return "entity"
}

func newStartupCore(clock quartz.Clock) startupCore {
	if clock == nil {
		panic("service: startup clock must not be nil")
	}
	return startupCore{
		entries:         make(map[string]*startupEntry),
		inflight:        make(map[string]*startupEntry),
		closeInProgress: make(map[string]int),
		clock:           clock,
		claimsClosedCh:  make(chan struct{}),
	}
}

// holdCloseAdmission refuses starts until the caller finishes its close.
// Each concurrent close releases only its own hold. The caller sets this hold
// before it cancels a startup and releases it after the database close.
func (r *startupCore) holdCloseAdmission(id string) func() {
	r.mu.Lock()
	r.closeInProgress[id]++
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			if r.closeInProgress[id] <= 1 {
				delete(r.closeInProgress, id)
			} else {
				r.closeInProgress[id]--
			}
			r.mu.Unlock()
		})
	}
}

func (r *startupCore) closing(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeInProgress[id] > 0
}

// hasUnfinishedClaim reports whether a startup goroutine can still consume a close disposition.
func (r *startupCore) hasUnfinishedClaim(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inflight[id] != nil
}

// begin records an entry in STARTING state, adds one to the in-flight counter,
// and returns the entry as the startup goroutine's HANDLE. The cancel function
// should be the one tied to that goroutine's context. Must be paired with a
// deferred finishEntry() inside the goroutine.
//
// The handle is what lets a close reach the goroutine after cancelAndClear has
// removed the entry from the map: the goroutine reads its own object, not an
// id-keyed lookup that a later fail() may have replaced.
//
// It claims the id, and returns nil when another startup or a close holds it.
// A caller that gets nil started nothing and must not call finishEntry(). The claim
// keeps two startups for one tab from sharing one map slot: the second used to
// overwrite the first, which stranded the first goroutine's handle -- a later
// cancelAndClear then cancelled the wrong context and stamped its close
// disposition on the wrong entry, so the first goroutine read "no close raced
// me" and kept its worktree. That is reachable today, because a message that
// arrives during an open's startup window takes the auto-start path: the send
// gate refuses only a permanent startup failure, and the manager holds no entry
// yet, so HasAgent is false.
//
// begin replaces a FAILED entry. A failed entry is a finished startup that
// lingers for failedEntryTTL so a status query can still read the error, and a
// start that a user asks for (an open, a terminal restart) must not wait five
// minutes for it. An automatic cold start uses beginColdStart, which refuses it.
//
// An open that creates the row of its tab calls begin BEFORE it writes the row.
// The registry is the only source of STARTING, so a reader that finds a row with
// no entry and no process takes the tab for one that is not starting. An open
// that fails before it launches the startup goroutine gives the claim back with
// abandon.
func (r *startupCore) begin(id string, cancel context.CancelFunc) *startupEntry {
	entry, _ := r.claim(id, cancel, claimMode{replaceFailed: true})
	return entry
}

type pendingStartupPrompt struct {
	proto          *leapmuxv1.AgentStartupPrompt
	proceedMessage string
	decision       chan bool
}

// beginReplacement is begin for a process replacement. See startupEntry.replacement.
//
// It refuses a FAILED entry, as beginColdStart does, because a replacement must
// not erase the record of a startup that failed. It returns nil when the claim
// is refused, and the caller then replaces the process with no entry. The holder
// of the id already keeps the agent from reading INACTIVE, or a close holds it.
func (r *startupCore) beginReplacement(id string, cancel context.CancelFunc) *startupEntry {
	if cancel == nil {
		cancel = func() {}
	}
	entry, _ := r.claim(id, cancel, claimMode{replacement: true})
	return entry
}

// startupWindowOpen reports whether a startup holds id and owns the settings
// handoff. A replacement does not, although its entry reports STARTING. A
// FAILED entry still counts, as it did before replacements held entries.
func (r *startupCore) startupWindowOpen(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, held := r.entries[id]
	return held && !entry.replacement
}

// claimMode states how claim treats the id and what the new entry means.
type claimMode struct {
	manualRestart bool
	// replaceFailed lets the claim replace a FAILED entry. See begin.
	replaceFailed bool
	// replacement marks the new entry as a process replacement.
	replacement bool
}

// claimOutcome states whether a claim admitted the caller, and why it refused
// when it did not.
type claimOutcome int

const (
	// claimAdmitted: the caller holds the claim and must pair it with
	// finishEntry.
	claimAdmitted claimOutcome = iota
	// claimRefusedClosing: a close holds the id.
	claimRefusedClosing
	// claimRefusedInFlight: another startup holds the id.
	claimRefusedInFlight
	// claimRefusedFailed: the last startup for the id failed, and the caller
	// may not replace that failure.
	claimRefusedFailed
	// claimRefusedShuttingDown: closeClaims ran, and a claim would add to the
	// counter that Shutdown's drainForShutdown is about to join.
	claimRefusedShuttingDown
)

// beginColdStart is begin for a start that the Worker makes on its own: a
// queued input, a control request, or the resume sweep reaches a tab that has
// no process. It reports why it refused, so the caller can tell the user.
//
// It refuses a FAILED entry, and that refusal is the reason it exists. The
// entry records a startup that failed for good (see failStartup), and the
// queue already refuses input to that tab. A cold start that replaced the entry
// would launch the refused startup again, and it would erase the failure that
// the next input must find. A provider can also damage its stored copy of a
// session on each launch, so a repeated refused resume can make the session
// impossible to resume.
//
// The refusal sits under r.mu, together with the claim. A check of the status
// before the claim cannot carry it alone: fail() can land between that check
// and the claim, and the claim then replaces the entry that fail() just wrote.
func (r *startupCore) beginColdStart(id string, cancel context.CancelFunc) (*startupEntry, claimOutcome) {
	return r.claim(id, cancel, claimMode{})
}

// closeClaims refuses every later claim, so no Add can follow the
// WaitForInFlight or drainForShutdown that the caller runs directly after it.
// Shutdown calls it on both registries. A claim refused here starts nothing
// and adds nothing, so the counter the drain joins counts exactly the
// goroutines that were in flight when the latch closed.
func (r *startupCore) closeClaims() {
	r.mu.Lock()
	r.promptsClosed = true
	if !r.claimsClosed {
		r.claimsClosed = true
		close(r.claimsClosedCh)
	}
	r.mu.Unlock()
}

func (r *startupCore) beginManualRestart(id string, cancel context.CancelFunc) *startupEntry {
	h, _ := r.claim(id, cancel, claimMode{replaceFailed: true, manualRestart: true})
	return h
}

// claim admits a startup and records its ownership until finishEntry.
func (r *startupCore) claim(id string, cancel context.CancelFunc, mode claimMode) (*startupEntry, claimOutcome) {
	r.mu.Lock()
	if r.claimsClosed || mode.manualRestart && r.promptsClosed {
		r.mu.Unlock()
		return nil, claimRefusedShuttingDown
	}
	if r.closeInProgress[id] > 0 {
		r.mu.Unlock()
		return nil, claimRefusedClosing
	}
	if mode.manualRestart && r.inflight[id] != nil {
		r.mu.Unlock()
		return nil, claimRefusedInFlight
	}
	var replaced *startupEntry
	if existing, claimed := r.entries[id]; claimed {
		if !existing.failed {
			r.mu.Unlock()
			return nil, claimRefusedInFlight
		}
		if !mode.replaceFailed {
			r.mu.Unlock()
			return nil, claimRefusedFailed
		}
		// A failed entry this startup replaces leaves the map below, so its
		// pending eviction has nothing left to evict. Stopping it after the
		// unlock keeps the timer call out of the lock.
		replaced = existing
	}
	entry := &startupEntry{
		id:            id,
		cancel:        cancel,
		resizeSignal:  make(chan struct{}, 1),
		resizePermit:  make(chan struct{}, 1),
		done:          make(chan struct{}),
		finished:      make(chan struct{}),
		replacement:   mode.replacement,
		manualRestart: mode.manualRestart,
		enclosing:     r.inflight[id],
	}
	r.entries[id] = entry
	r.inflight[id] = entry
	r.running.Add()
	r.mu.Unlock()
	replaced.stopEviction()
	return entry, claimAdmitted
}

// startupWait is what awaitInFlight learned about the startup it waited for.
type startupWait struct {
	// settled is false when the wait reached its limit while the startup still
	// held the id. The caller then knows nothing about that startup's outcome.
	settled bool
	// closed reports that a CLOSE ended the startup, rather than a success or a
	// failure of its own. A caller must not start a replacement process on this
	// outcome: the tab is going away, and the DB row that says so is written
	// several steps later, so the closed_at guard downstream still reads false.
	//
	// A FAILED end needs no field here. fail() leaves the failure in the map,
	// and beginColdStart refuses it, so the record that the caller reads next is
	// the one that stops a replacement process.
	closed bool
}

// awaitInFlight blocks until no startup for id is in flight, and reports what
// ended it. It settles at once when the id is unclaimed, and when the entry
// holding it already FAILED: in both states no startup is in flight to wait
// for. A failed entry is not an outcome to start a replacement on; see
// beginColdStart.
//
// It exists so a caller that must have a running process can wait for the
// startup that is already producing one, rather than refuse. The refusal is
// what a user saw as a message that vanished: a message sent inside the open
// path's startup window reached ensureAgentRunning, which found the id claimed
// and reported "not running", and nothing ever handed that message to the
// process the open path then started.
//
// The wait has a LIMIT because a startup goroutine can stop on a provider that
// never answers, and the caller answers a user. On a timeout the caller keeps
// whatever it does today for a startup it cannot join.
func (r *startupCore) awaitInFlight(id string, limit time.Duration) startupWait {
	// Take the entry under the lock and read only its done channel here: every
	// other field belongs to the goroutine that owns the entry or to a caller
	// holding r.mu, and the one field this function needs afterwards --
	// closeRaced -- it reads back through dispositionOf, which takes r.mu.
	r.mu.Lock()
	var entry *startupEntry
	if e, busy := r.entries[id]; busy && !e.failed {
		entry = e
	}
	r.mu.Unlock()
	if entry == nil {
		return startupWait{settled: true}
	}
	timer := r.clock.NewTimer(limit, startupAwaitTimerTag)
	defer timer.Stop(startupAwaitTimerTag)
	select {
	case <-entry.done:
		// cancelAndClear stamps closeRaced on this same entry BEFORE it closes
		// done, so the read below sees the close that woke this waiter.
		_, closed := r.dispositionOf(entry)
		return startupWait{settled: true, closed: closed}
	case <-timer.C:
		return startupWait{}
	}
}

// finishEntry marks one startup goroutine as returned. runAgentStartup and
// runTerminalStartup always call it via `defer` at the top, so it fires
// regardless of which branch the goroutine exits through (succeed, fail,
// close-detected, archive-stopped, panic recovery elsewhere, …).
//
// It does two things, and the pairing is why there is no counter-only variant.
// The counter is what WaitForInFlight and drainForShutdown join. `finished` is what
// cancelForArchive's caller waits on before it clears the tab's runtime state,
// and `inflight` is what makes the handle reachable from a tab id at all. A
// caller that dropped the counter alone would leave a live-looking inflight
// entry whose `finished` nobody ever closes, and the next archive of that tab
// would block for ever waiting on it.
//
// Release directory handles before signaling completion and outside the registry mutex.
//
// When the entry is the newest claim of its id, the slot goes back to the nearest
// claim behind it whose goroutine still runs, so a close that lands later still
// reaches that goroutine. The slot is empty when no such claim exists.
func (r *startupCore) finishEntry(entry *startupEntry) {
	if entry != nil {
		entry.launchDirectories.close()
		entry.destinationGuards.close()
		r.mu.Lock()
		close(entry.finished)
		if r.inflight[entry.id] == entry {
			if behind := entry.unfinishedEnclosing(); behind != nil {
				r.inflight[entry.id] = behind
			} else {
				delete(r.inflight, entry.id)
			}
		}
		r.mu.Unlock()
	}
	r.running.Done()
}

// abandon ends a startup that no goroutine will ever run, because the open that
// claimed the id failed before it launched one. It takes the claim out of the
// map as succeed does, so the id derives its status from the manager again. Then
// it cancels the context that begin received, and it releases the in-flight
// count, which Shutdown's drainForShutdown joins.
//
// A startup that failed in a way that the user must see is not abandoned. fail
// records that outcome.
func (r *startupCore) abandon(entry *startupEntry) {
	if entry == nil {
		return
	}
	r.succeed(entry.id, entry)
	if entry.cancel != nil {
		entry.cancel()
	}
	r.finishEntry(entry)
}

// WaitForInFlight blocks until every startup goroutine counted by begin
// has returned. Callers must guarantee no new begin() invocations land
// after Wait starts — typically by stopping request dispatch first. The
// trailing DB writes and git rollback inside runAgentStartup /
// runTerminalStartup are joined by this call, which is why tests use it to
// avoid racing TempDir cleanup or DB close. The shutdown uses
// drainForShutdown, which stops waiting at its deadline.
func (r *startupCore) WaitForInFlight() {
	<-r.running.DoneChan()
}

// drainForShutdown waits until every startup goroutine counted by begin has
// returned, as WaitForInFlight does, but not past the deadline. At the
// deadline it cancels the startups still in flight, and returns their ids
// without waiting for them: their trailing writes then race the database
// close, which is the price of a shutdown that must not outlast SIGKILL. A
// provider that is still in its handshake would otherwise hold the shutdown
// until its own startup timeout.
//
// The caller must run closeClaims first, for the reason WaitForInFlight
// states, so a startup that the deadline cancels cannot be replaced by one
// that nothing cancels.
func (r *startupCore) drainForShutdown(deadline *drain.Deadline) []string {
	if deadline.Wait(r.running.DoneChan(), "") {
		return nil
	}
	return r.cancelForShutdown()
}

// cancelForShutdown cancels every startup in flight, and every claim of the
// same id whose goroutine still runs behind it, and returns the ids, sorted.
//
// It stamps each claim as stopped by the shutdown before it cancels it. A
// shutdown is not a startup failure, for the reason an archive is not: a
// STARTUP_FAILED record would refuse the user's next message after the
// restart and make the resume sweep skip the tab. failStartup reads the
// stamp and records nothing, so the next boot finds the tab as a process
// that ended with the worker.
func stampShutdownClaim(e *startupEntry) {
	if !e.closeRaced && !e.archiveStopped && !e.runEnded {
		e.shutdownStopped = true
	}
}

func (e *startupEntry) unfinishedClaimsLocked() []*startupEntry {
	reached := []*startupEntry{e}
	for behind := e.unfinishedEnclosing(); behind != nil; behind = behind.unfinishedEnclosing() {
		reached = append(reached, behind)
	}
	return reached
}

// detachEntryLocked stamps entry and its unfinished enclosing claims, clears
// any pending prompt, removes entry from r.entries if it is still live, and
// releases entry.done. The caller holds r.mu.
func (r *startupCore) detachEntryLocked(entry *startupEntry, stamp func(*startupEntry)) []*startupEntry {
	reached := entry.unfinishedClaimsLocked()
	for _, claim := range reached {
		stamp(claim)
	}
	entry.prompt = nil
	if r.entries[entry.id] == entry {
		delete(r.entries, entry.id)
		entry.release()
	}
	return reached
}

func (r *startupCore) cancelForShutdown() []string {
	r.mu.Lock()
	ids := make([]string, 0, len(r.inflight))
	for id := range r.inflight {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	slices.Sort(ids)
	for _, id := range ids {
		r.cancelStartup(id, false, stampShutdownClaim)
	}
	return ids
}

// setMessage records the current phase label for id. No-op if the entry
// is absent. Call this before firing the STARTING broadcast so that a
// watcher that arrives after the broadcast (via WatchEvents catch-up)
// still reads the same phase label.
func (r *startupCore) setMessage(id, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry, ok := r.entries[id]; ok {
		entry.startupMessage = message
	}
}

var (
	errStartupPromptNotFound = errors.New("no startup confirmation prompt is pending")
	errStartupPromptMismatch = errors.New("startup confirmation prompt id does not match")
)

// setPrompt attaches a pending startup confirmation prompt to the live,
// identity-matched entry h and returns a buffered decision channel plus the
// effective waiting message. When shutdown has already closed prompts, it
// stamps shutdownStopped on h and its unfinished enclosing claims, retires h
// from entries, releases h.done, and returns ok=false.
func (r *startupCore) setPrompt(h *startupEntry, prompt *leapmuxv1.AgentStartupPrompt, waitingMsg, proceedMsg string) (decisionCh <-chan bool, effectiveWaitingMsg string, ok bool) {
	if h == nil || prompt == nil {
		return nil, "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[h.id] != h || h.failed || h.closeRaced || h.archiveStopped || h.runEnded || h.shutdownStopped {
		return nil, "", false
	}
	if r.promptsClosed || r.claimsClosed {
		r.detachEntryLocked(h, stampShutdownClaim)
		return nil, "", false
	}
	cloned, _ := proto.Clone(prompt).(*leapmuxv1.AgentStartupPrompt)
	ch := make(chan bool, 1)
	h.prompted = true
	h.prompt = &pendingStartupPrompt{
		proto:          cloned,
		proceedMessage: proceedMsg,
		decision:       ch,
	}
	if waitingMsg != "" {
		h.startupMessage = waitingMsg
	}
	return ch, h.startupMessage, true
}

// clearPrompt drops h's pending prompt when h is still the live entry and the
// active prompt matches promptID.
func (r *startupCore) clearPrompt(h *startupEntry, promptID string) {
	if h == nil || promptID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[h.id] != h {
		return
	}
	if h.prompt != nil && h.prompt.proto.GetPromptId() == promptID {
		h.prompt = nil
	}
}

// resolvePrompt delivers the user's proceed/cancel decision to the pending
// prompt matching (id, promptID) and atomically clears the prompt from the
// registry before waking the startup goroutine.
func (r *startupCore) resolvePrompt(id, promptID string, proceed bool) error {
	if id == "" || promptID == "" {
		return errStartupPromptNotFound
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, found := r.entries[id]
	if !found || entry.failed || entry.prompt == nil {
		return errStartupPromptNotFound
	}
	if entry.prompt.proto.GetPromptId() != promptID {
		return errStartupPromptMismatch
	}
	pending := entry.prompt
	entry.prompt = nil
	if proceed && pending.proceedMessage != "" {
		entry.startupMessage = pending.proceedMessage
	}
	pending.decision <- proceed
	return nil
}

// cancelPendingPromptsForShutdown latches promptsClosed and unblocks every
// manual restart and each startup waiting on a prompt so graceful shutdown
// never stalls behind a modal dialog or records a spurious STARTUP_FAILED.
func (r *startupCore) cancelPendingPromptsForShutdown() {
	r.mu.Lock()
	r.promptsClosed = true
	var toCancel []context.CancelFunc
	for _, entry := range r.entries {
		if entry == nil || entry.failed || entry.prompt == nil && !entry.manualRestart {
			continue
		}
		for _, claim := range r.detachEntryLocked(entry, stampShutdownClaim) {
			if claim.cancel != nil && (!claim.replacement || claim.prompted) {
				toCancel = append(toCancel, claim.cancel)
			}
		}
	}
	r.mu.Unlock()
	for _, cancel := range toCancel {
		cancel()
	}
}

// succeed removes h's entry (on successful startup the runtime state comes
// from the Manager, not from this registry).
//
// handle, when set, makes the removal IDENTITY-GUARDED: the entry goes only
// when it is still the one the caller started. Pass it from every path that
// can run after another succeed already released the id, and pass nil only
// when the caller is the sole owner of the claim.
//
// Why the guard exists. succeed frees the id, and begin admits a new startup
// the moment it is free. Two paths reach it after the id was released. A
// goroutine whose tail reaches succeed a second time -- which the
// close-after-succeed branch does, because cancelAndClear stamps closeRaced on
// an entry it finds through inflight. And a goroutine whose post-spawn re-read
// still saw an open row, because a close retires the entry several steps before
// it stamps closed_at. Either would otherwise delete and release whatever claim
// currently holds that id. That is a SECOND startup's claim, and freeing it
// admits a third: two startup goroutines for one tab, the exact state begin
// exists to prevent. It also left the second startup's context uncancelled, so
// its process outlived the tab.
func (r *startupCore) succeed(id string, handle *startupEntry) {
	r.mu.Lock()
	entry := r.entries[id]
	if entry != nil && (handle == nil || entry == handle) {
		if entry.creation != nil && entry.creationResult.kind == creationStartupIncomplete {
			entry.creationResult = creationStartupOutcome{kind: creationStartupSucceeded}
		}
		delete(r.entries, id)
		entry.release()
	} else {
		entry = nil
	}
	r.mu.Unlock()
	entry.stopEviction()
}

// retireInterrupted stamps an interruption that the database states onto h before
// removing h from r.entries and closing h.done. Callers use it instead of
// succeed when a startup ends due to a close, an archive, or the end of a run that
// did not arrive through cancelAndClear, cancelForArchive, or cancelForRunEnd, so
// WaitForStartup callers observe the interruption rather than a clean completion.
func (r *startupCore) retireInterrupted(id string, h *startupEntry, stored interruptionFacts) {
	if h == nil {
		return
	}
	r.mu.Lock()
	if stored.closed {
		h.closeRaced = true
	}
	if stored.archived && !h.closeRaced {
		h.archiveStopped = true
	}
	if stored.runEnded && !h.closeRaced {
		h.runEnded = true
	}
	entry := r.entries[id]
	if entry == h {
		delete(r.entries, id)
		entry.release()
	} else {
		entry = nil
	}
	r.mu.Unlock()
	entry.stopEviction()
}

// fail retains the entry with the error string for later observation and
// schedules its eviction after failedEntryTTL so a failed tab the user
// never closes eventually drops out of the in-memory map. Status queries
// after eviction fall back to the persisted startup_error column.
//
// It takes the HANDLE begin returned, for the reason succeed states: a startup
// that a close already retired must not overwrite the entry of the replacement
// startup that reclaimed the same id.
func (r *startupCore) fail(h *startupEntry, startupError string) {
	r.recordFailure(h, startupError)
}

// recordFailure retains a diagnostic only while its startup owns the transition.
// A manual restart can end the status override before the queue settlement
// completes, so its in-flight entry supplies ownership even after succeed.
func (r *startupCore) recordFailure(h *startupEntry, startupError string) bool {
	if h == nil {
		return false
	}
	id := h.id
	entry := &startupEntry{id: id, failed: true, startupError: startupError}
	entry.evictTimer = r.clock.AfterFunc(failedEntryTTL, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if current, ok := r.entries[id]; ok && current == entry {
			delete(r.entries, id)
		}
	}, startupFailedEvictionTag)
	r.mu.Lock()
	prev, held := r.entries[id]
	if held && prev != h || h.manualRestart && (r.inflight[id] != h || r.closeInProgress[id] > 0 ||
		h.closeRaced || h.archiveStopped || h.runEnded || h.shutdownStopped || r.promptsClosed) {
		// A canceled manual restart cannot report a failure. A newer claim
		// owns its own outcome even if this startup still runs.
		r.mu.Unlock()
		entry.stopEviction()
		return false
	}
	if h.creation != nil {
		message := startupError
		if message == "" {
			message = "The process failed during startup."
		}
		h.creationResult = creationStartupOutcome{kind: creationStartupFailed, message: message}
	}
	h.failed = true
	h.startupError = startupError
	// Release the startup this failure replaces: an awaited startup that FAILS
	// has stopped being in flight just as surely as one that succeeded.
	prev.release()
	r.entries[id] = entry
	r.mu.Unlock()
	// Stop any prior pending eviction, after the unlock, so a trapped Stop
	// cannot park this goroutine inside r.mu. h is never a failed entry, so
	// prev carries a timer only when a caller failed the same handle twice.
	prev.stopEviction()
	return true
}

// cancelAndClear triggers the cancel func if one is registered and removes
// the entry. Called from Close handlers so an in-flight startup is torn
// down along with the agent/terminal.
//
// disposition is stamped on the entry that was in the map, which is the handle
// the startup goroutine holds -- so it reaches that goroutine and lets it
// honour this close's worktree decision instead of treating its own
// cancellation as a failed startup. When nothing was in flight there is no
// entry and nothing to record; when the startup already FAILED, fail() has
// installed a different entry and this stamps that one, which no goroutine is
// reading. Both fall out of the handle rather than needing a guard.
func (r *startupCore) cancelAndClear(id string, disposition closeWorktreeDisposition) *startupEntry {
	return r.cancelStartup(id, true, func(e *startupEntry) {
		e.closeDisposition = disposition
		e.closeRaced = true
	})
}

// cancelForArchive stops an in-flight startup without marking the tab closed
// or failed. It returns the startup handle so archival can wait for all
// rollback and resource cleanup work to finish.
func (r *startupCore) cancelForArchive(id string) *startupEntry {
	return r.cancelStartup(id, false, func(e *startupEntry) {
		// A permanent close carries the user's worktree decision and wins if
		// both lifecycle operations reach the same startup.
		e.archiveStopped = !e.closeRaced
	})
}

// cancelForRunEnd stops an in-flight startup because the Automation run of its
// tab ends. The tab stays and records no failure. The caller stored the end of
// the run before, so a startup that this call does not find meets the rule
// instead (see Service.mayStartProgram). It returns the startup handle, as
// cancelForArchive does. After waitForFinished, the caller stops the program and
// publishes the state of the tab.
func (r *startupCore) cancelForRunEnd(id string) *startupEntry {
	return r.cancelStartup(id, false, func(e *startupEntry) {
		e.runEnded = !e.closeRaced
	})
}

// cancelStartup is the one detach-and-cancel body the lifecycle
// operations share: stamp the caller's disposition, drop the entry when it is
// still the live one, then stop the evict timer and cancel the context outside
// the lock. Sharing it is what keeps a close and an archive from drifting in
// the ORDER they release `done`, stop the timer, and cancel.
//
// preferFinished picks which map answers first, and that is the only real
// difference between the callers. A close must reach a startup that
// already FAILED, because fail() installed a different entry under the same id
// and the close's worktree decision belongs on that one; the others must not,
// because a failed startup owns no process for them to stop.
//
// The entry that answers is not the only claim that the caller must reach. The
// goroutine of an earlier claim can still run its tail behind it (see
// startupEntry.enclosing), and that goroutine reads the stamp from its own entry.
// So the body stamps and cancels the entry and every enclosing claim whose
// goroutine did not return. It returns the entry that answered, and
// waitForFinished follows the same links.
func (r *startupCore) cancelStartup(id string, preferFinished bool, stamp func(*startupEntry)) *startupEntry {
	r.mu.Lock()
	var entry *startupEntry
	if preferFinished {
		entry = r.entries[id]
	}
	if entry == nil {
		entry = r.inflight[id]
	}
	var reached []*startupEntry
	var toCancel []context.CancelFunc
	if entry != nil {
		reached = r.detachEntryLocked(entry, stamp)
		for _, claim := range reached {
			if claim.cancel != nil && (!claim.replacement || claim.prompted) {
				toCancel = append(toCancel, claim.cancel)
			}
		}
	}
	r.mu.Unlock()
	for _, claim := range reached {
		claim.stopEviction()
	}
	for _, cancel := range toCancel {
		cancel()
	}
	return entry
}

// waitForFinished joins canceled process startups and their enclosing claims.
// Creation owns its publication admission before handoff. Archive teardown must
// not join that admission while it holds locks the publisher still needs.
func (r *startupCore) waitForFinished(entry *startupEntry) {
	for ; entry != nil; entry = entry.enclosing {
		r.mu.Lock()
		join := entry.finished != nil && (entry.creation == nil || entry.creationHandedOff)
		finished := entry.finished
		r.mu.Unlock()
		if join {
			<-finished
		}
	}
}

func (r *startupCore) markPhase0Complete(entry *startupEntry) {
	if entry == nil {
		return
	}
	r.mu.Lock()
	entry.phase0Complete = true
	r.mu.Unlock()
}

// startupInterruption names the lifecycle event that must stop a startup
// short of reporting success, and states their PRECEDENCE in one place.
type startupInterruption int

const (
	// interruptionNone: nothing raced this startup; finish normally.
	interruptionNone startupInterruption = iota
	// interruptionClosed: the tab was closed. Its teardown owns the worktree
	// decision the user made, so the goroutine must run the close tail.
	interruptionClosed
	// interruptionArchived: the workspace was archived. The tab and all of its
	// data survive; only the process stops.
	interruptionArchived
	// interruptionRunEnded: the Automation run of the tab ended, or the engine did
	// not admit it yet. The tab and its creation survive; only the process stops.
	interruptionRunEnded
)

// interruptionFacts states which lifecycle events the database, or the error of a
// launch, holds for a tab.
type interruptionFacts struct {
	closed, archived, runEnded bool
}

// interruptionOf resolves the dispositions of the entry against the stored facts
// and answers with the one that wins.
//
// A CLOSE BEATS AN ARCHIVE. A close is permanent and carries the user's
// worktree decision; an archive is reversible and keeps every row. Reporting
// the archive for a tab that was also closed would skip that decision and
// leave the worktree on disk. An archive beats the end of a run. Both keep the tab,
// and the end of the run then decides about a start after the unarchive.
//
// This function is why that precedence is stated once. Four startup paths ask
// it -- agent start, agent post-relaunch, terminal start, terminal restart --
// and each of them used to spell the same two checks in sequence, so the order
// was an invisible property of statement placement at four sites, and a fifth
// path could get it backwards without contradicting anything.
func (r *startupCore) interruptionOf(h *startupEntry, stored interruptionFacts) startupInterruption {
	var stamped interruptionFacts
	if h != nil {
		r.mu.Lock()
		stamped = interruptionFacts{closed: h.closeRaced, archived: h.archiveStopped, runEnded: h.runEnded}
		r.mu.Unlock()
	}
	switch {
	case stamped.closed || stored.closed:
		return interruptionClosed
	case stamped.archived || stored.archived:
		return interruptionArchived
	case stamped.runEnded || stored.runEnded:
		return interruptionRunEnded
	default:
		return interruptionNone
	}
}

// archiveStopped reports whether an archive cancelled this startup.
func (r *startupCore) archiveStopped(entry *startupEntry) bool {
	if entry == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry.archiveStopped
}

// runEnded reports whether the end of its Automation run stopped this startup.
func (r *startupCore) runEnded(entry *startupEntry) bool {
	if entry == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry.runEnded
}

// shutdownStopped reports whether the worker shutdown cancelled this startup
// at its deadline (see cancelForShutdown).
func (r *startupCore) shutdownStopped(entry *startupEntry) bool {
	if entry == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry.shutdownStopped
}

// phase0Complete reports whether the startup got past phase 0, so its git-mode
// mutation is already linked to the tab and a rollback must not undo it.
//
// It is a SEPARATE accessor from archiveStopped on purpose. The two answer
// unrelated questions -- one about the archive, one about the worktree -- and
// only failStartup reads this one. Returning them as one unnamed (bool, bool)
// meant four call sites wrote `archiveStopped, _ :=` and a reader had to open
// the implementation to tell the two apart. Both flags are monotonic, so
// reading them under two separate locks loses nothing.
func (r *startupCore) phase0Complete(entry *startupEntry) bool {
	if entry == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry.phase0Complete
}

// setPendingResize records dimensions only for the captured startup. Returns
// false if that startup no longer owns its entry (caller should treat that as
// "terminal not found"). Overwrites any prior stashed dims so only the
// most recent resize is applied when startup completes.
func (r *startupCore) setPendingResize(entry *startupEntry, cols, rows uint16) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry == nil || r.entries[entry.id] != entry || entry.failed {
		return false
	}
	entry.pendingResize = [2]uint16{cols, rows}
	entry.hasPendingResize = true
	// Non-blocking send keeps the lock-hold trivially short. Signal goes
	// to the entry's own channel, so even if this entry is cleared and
	// recreated later the new channel starts fresh.
	if entry.resizeSignal != nil {
		select {
		case entry.resizeSignal <- struct{}{}:
		default:
		}
	}
	return true
}

// takePendingResize returns the stashed dims (if any) and clears the
// slot. Called by runTerminalStartup after StartTerminal registers the
// PTY so the stored size lands on the real terminal.
//
// It takes the HANDLE begin returned, and it succeeds only while the map slot
// still holds that entry. An id alone would let a startup that a close already
// retired consume the dims of the REPLACEMENT startup that reclaimed the id,
// and then size a PTY it does not own.
func (r *startupCore) takePendingResize(h *startupEntry) (cols, rows uint16, ok bool) {
	if h == nil {
		return 0, 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[h.id] != h || !h.hasPendingResize {
		return 0, 0, false
	}
	cols, rows = h.pendingResize[0], h.pendingResize[1]
	h.hasPendingResize = false
	return cols, rows, true
}

// waitForPendingResize is takePendingResize with a limited wait. Used
// before the shell is spawned so the PTY can be sized correctly on the
// first call to cmd.Start — otherwise the shell paints its first prompt
// at the placeholder 80x24 and zsh's SIGWINCH handler leaves a
// PROMPT_SP '%' in the buffer when the resize lands a moment later.
// Returns false if the entry is cleared/failed or the timeout elapses
// without a stashed resize.
func (r *startupCore) waitForPendingResize(id string, timeout time.Duration) (cols, rows uint16, ok bool) {
	r.mu.Lock()
	entry, found := r.entries[id]
	if !found || entry.failed {
		r.mu.Unlock()
		return 0, 0, false
	}
	ch := entry.resizeSignal
	r.mu.Unlock()

	// The already-stashed case takes the same path as the woken one, so one
	// implementation of "take the stashed dims" serves both. It also arms no
	// timer, which is what makes the fast path fast.
	if cols, rows, ok := r.takePendingResize(entry); ok {
		return cols, rows, true
	}

	timer := r.clock.NewTimer(timeout, startupPendingResizeTimerTag)
	defer timer.Stop(startupPendingResizeTimerTag)
	select {
	case <-ch:
	case <-entry.done:
		return 0, 0, false
	case <-timer.C:
	}

	return r.takePendingResize(entry)
}

// clearPendingResize drops dimensions only for the captured startup. Called from the
// ResizeTerminal handler when the PTY is already in the Manager so the
// direct Resize call has already been applied; leaving a stale stash in
// place would cause runTerminalStartup to overwrite the newer size.
// Also drains the buffered resizeSignal so a later waitForPendingResize
// on the same entry can't wake on a stash that no longer exists.
func (r *startupCore) clearPendingResize(entry *startupEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry == nil || r.entries[entry.id] != entry || entry.failed {
		return
	}
	entry.hasPendingResize = false
	if entry.resizeSignal != nil {
		select {
		case <-entry.resizeSignal:
		default:
		}
	}
}

// dispositionOf reports what a close that landed during THIS startup decided
// about the worktree, and whether such a close happened at all.
//
// ok=false means no close raced this startup, so the caller is on a genuine
// startup-failure path and owns the rollback itself. That distinction is
// load-bearing: without it a KEEP close and an uncontested failure both read as
// the zero value, and one of the two is always handled wrongly.
func (r *startupCore) dispositionOf(h *startupEntry) (closeWorktreeDisposition, bool) {
	if h == nil {
		return keepWorktreeOnClose, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return h.closeDisposition, h.closeRaced
}

// startupRegistry wraps startupCore with typed status accessors for a
// specific proto enum (AgentStatus, TerminalStatus). Callers supply the
// three enum values at construction time so each registry instance
// returns values in its own proto namespace.
type startupRegistry[S ~int32] struct {
	startupCore
	unspecifiedStatus S
	startingStatus    S
	failedStatus      S
}

func newStartupRegistry[S ~int32](clock quartz.Clock, entityName string, unspec, starting, failed S) *startupRegistry[S] {
	r := &startupRegistry[S]{
		startupCore:       newStartupCore(clock),
		unspecifiedStatus: unspec,
		startingStatus:    starting,
		failedStatus:      failed,
	}
	r.entityName = entityName
	return r
}

// startupState is one atomic snapshot of a tracked entry in startupRegistry.
type startupState[S ~int32] struct {
	manualRestart  bool
	status         S
	startupError   string
	startupMessage string
	startupPrompt  *leapmuxv1.AgentStartupPrompt
}

// readSnapshot returns the tracked status, startupError, startupMessage, and a
// cloned startupPrompt (only while STARTING) atomically under r.mu. ok=false
// means the id is not in the registry.
func (r *startupRegistry[S]) readSnapshot(id string) (startupState[S], bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, found := r.entries[id]
	if !found {
		return startupState[S]{status: r.unspecifiedStatus}, false
	}
	if entry.failed {
		return startupState[S]{status: r.failedStatus, startupError: entry.startupError}, true
	}
	var prompt *leapmuxv1.AgentStartupPrompt
	if entry.prompt != nil {
		prompt, _ = proto.Clone(entry.prompt.proto).(*leapmuxv1.AgentStartupPrompt)
	}
	return startupState[S]{
		status:         r.startingStatus,
		manualRestart:  entry.manualRestart,
		startupMessage: entry.startupMessage,
		startupPrompt:  prompt,
	}, true
}

// status returns the status override, startup_error, and the current
// phase message for an id, if one is currently tracked. ok=false means
// the id is not in the registry and the caller should derive status
// from the runtime Manager and persisted startup_error (agents default
// to INACTIVE and terminals default to EXITED when no process runs and
// no startup_error is persisted).
func (r *startupRegistry[S]) status(id string) (status S, startupError, startupMessage string, ok bool) {
	snap, found := r.readSnapshot(id)
	if !found {
		return r.unspecifiedStatus, "", "", false
	}
	return snap.status, snap.startupError, snap.startupMessage, true
}

func newAgentStartupRegistry(clock quartz.Clock) *startupRegistry[leapmuxv1.AgentStatus] {
	return newStartupRegistry(
		clock,
		"agent",
		leapmuxv1.AgentStatus_AGENT_STATUS_UNSPECIFIED,
		leapmuxv1.AgentStatus_AGENT_STATUS_STARTING,
		leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED,
	)
}

func newTerminalStartupRegistry(clock quartz.Clock) *startupRegistry[leapmuxv1.TerminalStatus] {
	return newStartupRegistry(
		clock,
		"terminal",
		leapmuxv1.TerminalStatus_TERMINAL_STATUS_UNSPECIFIED,
		leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING,
		leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
	)
}

var (
	errStartupEntryChanged = errors.New("terminal startup changed during resize")
	errStartupClaimsClosed = errors.New("terminal resize refused during shutdown")
	errStartupFailed       = errors.New("startup failed")
	errStartupWaitShutdown = errors.New("startup interrupted by shutdown")
	errStartupWaitClosed   = errors.New("closed during startup")
	errStartupWaitArchived = errors.New("archived during startup")
	errStartupWaitRunEnded = errors.New("stopped during startup by the end of its run")
)

// WaitForStartup blocks while a startup entry for id is in flight. It returns
// nil once that startup succeeds or when no startup is tracked for id, returns
// ctx.Err() if ctx ends while waiting, and returns a wrapped sentinel error
// when startup fails or is stopped by close, archive, the end of its run, or
// worker shutdown.
func (r *startupCore) WaitForStartup(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	h := r.entries[id]
	if h == nil {
		r.mu.Unlock()
		return nil
	}
	if h.failed {
		msg := h.startupError
		r.mu.Unlock()
		if msg == "" {
			return fmt.Errorf("%s %w", r.entityLabel(), errStartupFailed)
		}
		return fmt.Errorf("%s %w: %s", r.entityLabel(), errStartupFailed, msg)
	}
	if r.claimsClosed {
		r.mu.Unlock()
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitShutdown)
	}
	done := h.done
	onWaitEnter := r.onWaitEnter
	r.mu.Unlock()
	if done == nil {
		return nil
	}
	if onWaitEnter != nil {
		onWaitEnter(id)
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	case <-r.claimsClosedCh:
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitShutdown)
	}
	r.mu.Lock()
	failed := h.failed
	errMsg := h.startupError
	closed := h.closeRaced
	archived := h.archiveStopped
	runEnded := h.runEnded
	shutdown := h.shutdownStopped
	r.mu.Unlock()
	switch {
	case shutdown:
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitShutdown)
	case closed:
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitClosed)
	case archived:
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitArchived)
	case runEnded:
		return fmt.Errorf("%s %w", r.entityLabel(), errStartupWaitRunEnded)
	case failed:
		if errMsg == "" {
			return fmt.Errorf("%s %w", r.entityLabel(), errStartupFailed)
		}
		return fmt.Errorf("%s %w: %s", r.entityLabel(), errStartupFailed, errMsg)
	default:
		return nil
	}
}

// withTerminalResize captures one startup owner before any physical I/O.
// An operation with no startup owner cannot mutate a later startup's dimensions.
func (r *startupCore) withTerminalResize(ctx context.Context, id string, operation func(*startupEntry) error) error {
	r.mu.Lock()
	h := r.entries[id]
	r.mu.Unlock()
	if h == nil {
		if err := r.terminalResizeState(ctx, nil); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return operation(nil)
	}
	return r.withTerminalResizeEntry(ctx, h, func() error { return operation(h) })
}

// withTerminalResizeEntry serializes pending replay with direct resize requests.
// Cancellation and shutdown release queued startup work without waiting for an
// already admitted native operation. Native I/O never holds the registry mutex.
func (r *startupCore) withTerminalResizeEntry(ctx context.Context, h *startupEntry, operation func() error) error {
	if h == nil {
		return errStartupEntryChanged
	}
	if err := r.terminalResizeState(ctx, h); err != nil {
		return err
	}
	select {
	case h.resizePermit <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-h.done:
		return errStartupEntryChanged
	case <-r.claimsClosedCh:
		return errStartupClaimsClosed
	}
	defer func() { <-h.resizePermit }()
	// A select can acquire an available permit when cancellation is also ready.
	// Recheck all admission conditions before invoking the physical operation.
	if err := r.terminalResizeState(ctx, h); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return operation()
}

func (r *startupCore) terminalResizeState(ctx context.Context, h *startupEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claimsClosed {
		return errStartupClaimsClosed
	}
	if h != nil && (r.entries[h.id] != h || h.failed) {
		return errStartupEntryChanged
	}
	return nil
}

func (r *startupCore) bindCreation(handle *startupEntry, op *creationOperation) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if handle == nil || r.entries[handle.id] != handle {
		return false
	}
	handle.creation = op
	return true
}
func (r *startupCore) creationOutcome(handle *startupEntry) creationStartupOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	if handle == nil {
		return creationStartupOutcome{}
	}
	if handle.archiveStopped || handle.runEnded || handle.shutdownStopped || handle.closeRaced {
		return creationStartupOutcome{kind: creationStartupInterrupted}
	}
	return handle.creationResult
}

// creationCheckpointDone includes an original creation behind an internal relaunch.
// The registry already retains that chain until every startup tail returns.
func (r *startupCore) creationCheckpointDone(id string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	for entry := r.inflight[id]; entry != nil; entry = entry.enclosing {
		if entry.creation != nil && !entry.hasFinished() {
			return entry.finished
		}
	}
	return nil
}

func (r *startupCore) ownsCreation(entry *startupEntry, op *creationOperation) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry != nil && r.entries[entry.id] == entry && entry.creation == op && !entry.failed && !r.claimsClosed
}
func (r *startupCore) creationProcessOwns(entry *startupEntry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return entry != nil && entry.creationHandedOff
}
func (r *startupCore) admitCreationProcess(entry *startupEntry, op *creationOperation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if entry == nil || r.entries[entry.id] != entry || entry.creation != op || entry.failed || r.claimsClosed || entry.archiveStopped || entry.runEnded || entry.shutdownStopped || entry.closeRaced || r.closeInProgress[entry.id] > 0 {
		return errors.New("the startup no longer owns its creation admission")
	}
	entry.creationHandedOff = true
	return nil
}
func (r *startupCore) hasProcessStartup(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for entry := r.inflight[id]; entry != nil; entry = entry.enclosing {
		if !entry.hasFinished() && (entry.creation == nil || entry.creationHandedOff) {
			return true
		}
	}
	return false
}

func (r *startupCore) waitForFinishedContext(ctx context.Context, entry *startupEntry) error {
	return r.waitForClaimContext(ctx, entry, false)
}

// Retirement releases the creation lock before joining every claimed startup.
// Archive holds locks that an unhanded creation still needs.
func (r *startupCore) waitForRetirement(ctx context.Context, entry *startupEntry) error {
	return r.waitForClaimContext(ctx, entry, true)
}

func (r *startupCore) waitForClaimContext(ctx context.Context, entry *startupEntry, includeUnhandedCreation bool) error {
	for ; entry != nil; entry = entry.enclosing {
		r.mu.Lock()
		join := entry.finished != nil && (includeUnhandedCreation || entry.creation == nil || entry.creationHandedOff)
		finished := entry.finished
		r.mu.Unlock()
		if join {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-finished:
			}
		}
	}
	return nil
}

func (r *startupCore) waitForTabStartup(ctx context.Context, tabID string) error {
	r.mu.Lock()
	entry := r.inflight[tabID]
	r.mu.Unlock()
	return r.waitForFinishedContext(ctx, entry)
}

func (r *startupCore) hasPendingStartup() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, entry := range r.inflight {
		if len(entry.unfinishedClaimsLocked()) != 0 {
			return true
		}
	}
	return false
}
