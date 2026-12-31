// Package service persists and broadcasts agent output. OutputHandler supplies
// the focused facets that agent.NewProviderServices composes.
package service

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/util/drain"

	"github.com/coder/quartz"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/semanticevents"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/timefmt"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/spantrack"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
	"github.com/leapmux/leapmux/internal/worker/usage"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
)

// The span engine lives in its own package (see spantrack) so the agent
// package's test double can delegate to the real thing instead of
// re-implementing it. These aliases keep this package's API unchanged for its
// callers and its tests.
type (
	SpanTracker  = spantrack.SpanTracker
	SpanLine     = spantrack.SpanLine
	SpanLineType = spantrack.SpanLineType
	ActiveSpan   = spantrack.ActiveSpan
)

const (
	SpanLineActive       = spantrack.SpanLineActive
	SpanLineConnector    = spantrack.SpanLineConnector
	SpanLineConnectorEnd = spantrack.SpanLineConnectorEnd
	SpanLinePassthrough  = spantrack.SpanLinePassthrough
)

// resolveConnectorSpanID determines which span a message should visually
// connect to. Explicit overrides win, then span closers connect to their own
// open span, then span openers connect to their parent without self-connecting,
// and other messages connect to their parent or own span.
func resolveConnectorSpanID(span agent.SpanInfo) string {
	if span.ConnectorSpanID != "" {
		return span.ConnectorSpanID
	}
	if span.Closing && span.SpanID != "" {
		return span.SpanID
	}
	if span.Opening {
		return span.ParentSpanID
	}
	if span.ParentSpanID != "" {
		return span.ParentSpanID
	}
	return span.SpanID
}

func resolveSpanColor(span agent.SpanInfo, connectorColor int32) int32 {
	// Resolve span color: if the span is already active (e.g. tool_result
	// inside an open span), use the connector color from the snapshot.
	//
	// NoSpan opts out. A row that owns no span reports color 0 as its answer,
	// so filling it from the connector would tint a subagent spawn card with a
	// color no rail anywhere draws.
	if span.SpanID == "" {
		return 0
	}
	if span.SpanColor == 0 && connectorColor > 0 && !span.NoSpan {
		return connectorColor
	}
	return span.SpanColor
}

func snapshotSpanGeometry(tracker spanSnapshotter, span agent.SpanInfo) (depth, spanColor int32, spanLines string) {
	connector := resolveConnectorSpanID(span)
	depth, spanLines, connectorColor := tracker.Snapshot(span.ParentSpanID, connector, span.Closing)
	return depth, resolveSpanColor(span, connectorColor), spanLines
}

var errDuplicateMessageRow = errors.New("duplicate message row")

// --- Notification threading ---

// notifThreadRef tracks the current notification thread for an agent.
// `source` lets the cross-source guard short-circuit before the DB read —
// adjacent USER↔AGENT↔LEAPMUX flips just open a new thread and never
// touch sqlite or zstd.
type notifThreadRef struct {
	msgID     string
	seq       int64
	source    leapmuxv1.MessageSource
	sessionID string
	provider  leapmuxv1.AgentProvider
}

// notifThreadWrapperType is the constant value of the wrapper's `type`
// discriminator. The frontend's content-shape probe keys on this string
// alone, so it must never collide with any inner-envelope `type` value
// produced by an agent provider.
const notifThreadWrapperType = contracts.NotificationThreadWrapperType

// notifThreadWrapper is the content envelope stored in the DB for notification
// thread messages. It consolidates multiple notifications into a single DB row.
// The Type field is an explicit discriminator so consumers can identify the
// wrapper from content shape alone, decoupled from the persisted source.
type notifThreadWrapper struct {
	Type     string            `json:"type"`
	OldSeqs  []int64           `json:"old_seqs,omitempty"`
	Messages []json.RawMessage `json:"messages"`
}

// wrapNotifContent wraps a single raw notification JSON into a notifThreadWrapper.
func wrapNotifContent(rawJSON []byte) []byte {
	w := notifThreadWrapper{
		Type:     notifThreadWrapperType,
		Messages: []json.RawMessage{rawJSON},
	}
	var data []byte
	var err error
	if utf8.Valid(rawJSON) && json.Valid(rawJSON) {
		data, err = json.Marshal(w)
	} else {
		err = errors.New("the notification payload is not valid UTF-8 JSON")
	}
	if err != nil {
		slog.Warn("marshal notification wrapper", "error", err)
		// A hand-written copy of the envelope, because the fallback must not depend on
		// the marshal that just failed.
		//
		// The `type` key comes from the contract, and the struct tag above spells the
		// same key because a Go struct tag cannot hold a constant. Two tests keep the
		// two copies together: TestNotifThreadWrapperTagsComeFromTheContract pins the
		// tag to this constant, and TestWrapNotifContentFallbackMatchesTheStruct holds
		// both branches to the same bytes. `messages` stays a literal, because it is
		// LeapMux's own wrapper field and no contract table holds it.
		return []byte(`{"` + contracts.NotificationFieldType + `":"` + notifThreadWrapperType + `","messages":[]}`)
	}
	return data
}

// unwrapNotifContent parses a notifThreadWrapper from content bytes.
func unwrapNotifContent(data []byte) (*notifThreadWrapper, error) {
	var w notifThreadWrapper
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// --- OutputHandler ---

// OutputHandler manages agent output persistence and broadcasting.
// It holds shared state accessed by per-agent ProviderServices instances.
type OutputHandler struct {
	beforeRepeatedControlCommit func()
	planStates                  sync.Map // agent ID -> *planState
	outputQueueMu               sync.Mutex
	outputQueues                map[string]*agent.OutputQueue
	outputClock                 quartz.Clock
	outputRetriesStopped        bool
	queries                     *db.Queries
	// db backs the agent_todos snapshot transaction (delete-all + N
	// inserts). Tests that don't exercise the snapshot path may pass
	// nil; the snapshot writer then falls back to a non-transactional
	// loop.
	db      *sql.DB
	watcher *WatcherManager
	agents  *agent.Manager

	// Per-agent notification threading state (concurrent access).
	notifMu         sync.Map // agentID -> *sync.Mutex
	lastNotifThread sync.Map // agentID -> *notifThreadRef
	transcriptMu    sync.Map // root agent ID -> *transcriptMutationLock

	// Per-agent session-goal mutex. The goal applier is a read-modify-write
	// over the agents row (compare the stored goal, write only the difference),
	// and three writers reach it: the provider's output-read loop, the
	// UpdateAgentGoal RPC, and a cold-load read. Without this, two reports that
	// arrive together both read the old row, both decide they are the
	// transition, and both write a transcript row for one change. Separate from
	// notifMu so a goal write never waits on notification threading for an
	// unrelated message.
	goalMu sync.Map // agentID -> *sync.Mutex

	// Goal publication queues retain immutable records until each stage succeeds.
	// Root replacement and runtime cleanup preserve pending captured notifications.
	goalPublicationMu sync.Mutex
	goalPublications  map[string]*goalPublicationQueue

	// Per-agent span tracking. The registry records whether each tracker
	// belongs to a root main agent or a virtual child, so cleanup and the
	// orphan sweep can reason about each population explicitly. See
	// spanTrackerRegistry for the lifecycle contract.
	trackers *spanTrackerRegistry

	// Per-agent in-memory to-do mirror. Keyed by agent_id; each
	// agentTodoCache carries its own mutex for the multi-step event
	// transitions, matching the sync.Map pattern used by the other
	// per-agent state above.
	todos sync.Map // agentID -> *agentTodoCache

	// Per-ROOT-agent in-memory background-task registry mirror. Keyed by the
	// ROOT owner agent id; each bgTaskCache carries its own mutex. Rows for
	// descendants at any depth live under the root, so a child sink writes
	// through to its root's cache. Mirrors `todos`.
	bgtasks sync.Map // rootAgentID -> *bgTaskCache

	// Process-wide monotonic physical output generation counter and per-root
	// ephemeral state (current generation, per-row fencing generations, and
	// live active_form text). Never persisted to SQLite.
	outputGenSeq     atomic.Int64
	currentOutputGen sync.Map // rootAgentID -> int64
	bgTaskMeta       sync.Map // rootAgentID -> *bgTaskEphemeral

	// Pending blocking control requests, kept strictly in memory because a
	// blocking prompt belongs only to the live subprocess that asked it.
	// Mutated only while holding lockControlMutation.
	controls controlRequestStore

	// Per-agent derived activity ("is this agent busy") plus the last value
	// published for it. Keyed by AGENT id, children included. See
	// output_activity.go for the derivation and the edge-trigger rule.
	activity sync.Map // agentID -> *agentActivity

	// activitySeq tickets each activity refresh at the moment it reads its
	// registry rows, so a publish can tell a stale derivation from a fresh one.
	// See refreshActivityFrom.
	activitySeq atomic.Uint64

	// activityRefreshes tracks the deferred tree refreshes resetAgentActivity
	// spawns, so Shutdown joins them. Each one reads the registry and
	// broadcasts, and neither may run against a closed database or a stream
	// that already flushed. The zero value works, so nothing constructs it.
	// refreshLifecycleMu serializes the shuttingDown latch against every Add on
	// activityRefreshes. drain.Counter states that no Add may follow the sample
	// a wait takes, and a bare latch test cannot promise that: a caller that
	// read the latch false could be descheduled past Shutdown's whole drain and
	// land its Add after WaitActivityRefreshes sampled the counter, a refresh
	// that the join then misses. See beginActivityRefresh.
	//
	// A counter rather than a sync.WaitGroup, because Shutdown waits for it
	// only until the shutdown deadline.
	refreshLifecycleMu sync.Mutex
	activityRefreshes  drain.Counter
	activityByRoot     agentPublicationDrain

	// newSettleTimer schedules the end of a settle's debounce window. Defaults to
	// time.AfterFunc; a test replaces it to fire the window on demand, because a
	// window sized by a real timer lets the machine running the suite decide
	// whether a case passes. See settleDelay.
	newSettleTimer func(d time.Duration, f func()) settleStopper

	// processRunning reports whether the feeding process for a ROOT agent id is
	// up. Defaults to the agent manager; a test replaces it to drive the other
	// activity inputs in isolation, because a real subprocess is not a seam the
	// derivation's own rules should depend on.
	processRunning func(rootAgentID string) bool

	// afterTreeRowsRead runs in tests after refreshOwnedActivityTree reads the
	// background-task snapshot and before it re-acquires the mutation lease.
	afterTreeRowsRead func(rootAgentID string)

	// treeChildren indexes the activity map by ROOT, so a tree refresh asks for
	// one tree rather than walking every agent this worker ever published for.
	// Derived from the rootAgentID that activityFor already records, written by
	// the same call, and pruned by ForgetActivity. See indexTreeChild.
	treeChildren sync.Map // rootAgentID -> *sync.Map[childAgentID]*agentActivity

	// rootSinks stores each root's current sink.
	// NewRootSink creates each entry. CleanupAgent removes it.
	// Child cleanup reads this registry to release the parent's child sink.
	// Otherwise the parent retains the child's tracker and handler until the parent ends.
	// Settings refreshes use this registry as their source identity also.
	rootSinks sync.Map // rootAgentID -> *agentOutputSink
	// progressPublishers includes retired publishers until their callbacks return.
	progressPublishers drain.Counter
	// rootSinkMu serializes source replacement with settings settlement.
	// rootSinkMutations counts mutation holders and waiters for controlled tests.
	rootSinkMu        sync.RWMutex
	rootSinkMutations atomic.Int64
	// sinksByAgent indexes both root and child sinks for replay lookup.
	sinksByAgent sync.Map // agentID -> *agentOutputSink

	// shuttingDown is set by Service.Shutdown so a shutdown-driven StopAll
	// leaves background-task rows active (the next boot marks them
	// 'interrupted' -- a truthful "worker restart" label -- rather than
	// 'stopped'). MarkAgentBackgroundTasksExited observes it.
	shuttingDown atomic.Bool

	// shutdownCtx is cancelled (via shutdownCancel) AFTER the Shutdown drains
	// finish, right before the caller closes the DB. The bgtask write paths use
	// it instead of a bare context.Background() so an in-flight write that the
	// drains did not cover fails fast (context.Canceled) instead of racing
	// sqlDB.Close() and leaving the in-memory cache disagreeing with the DB.
	shutdownCtx    context.Context
	shutdownCancel context.CancelFunc

	// Auto-retry wiring: providers ask for a scheduled retry through their
	// service facet, and the input queue owns the item. Set via
	// SetAutoRetryFuncs in service.New; nil in tests that build an
	// OutputHandler directly, where a request is logged and dropped.
	scheduleAutoRetry  func(agentID string, schedule agent.AutoRetrySchedule)
	cancelAutoRetry    func(agentID string, kind leapmuxv1.AgentInputKind, admission agent.AutoRetryAdmission, match agent.UsageLimitMatch)
	cancelAllAutoRetry func(agentID string)

	// queuedInputDispatch answers how a queued input reaches the agent while its
	// turn runs (see Service.queuedInputDispatch). Set via
	// SetQueuedInputDispatchFunc in service.New; nil in tests that build an
	// OutputHandler directly, where the answer is NONE. buildStatusChange must
	// carry it, because the frontend applies the field on every full status it
	// receives -- a status built without it turns the tab's Steer or Preempt
	// action off for a provider that does support it.
	//
	// It takes the row the caller already holds and whether the status it
	// builds says the agent runs, so the answer cannot disagree with the status
	// beside it and costs no second read of the row.
	queuedInputDispatch func(row *db.Agent, running bool) leapmuxv1.QueuedInputDispatch

	// agentStarting reports whether the agent is still in its startup window
	// (registered in the AgentStartup registry). Set via SetAgentStartingFunc
	// in service.New; nil in tests that build an OutputHandler directly, where
	// no startup is in progress.
	// PersistSettingsRefresh consults it to avoid clobbering a settings change
	// that landed mid-startup with the agent's confirmed launch settings.
	agentStarting func(agentID string) bool
	// agentClosing reports whether a close of the agent's tab is in progress
	// (the close admission in the AgentStartup registry). Set via
	// SetAgentClosingFunc in service.New; nil in tests that build an
	// OutputHandler directly, where no close is in progress. buildStatusChange
	// consults it, because a close stamps closed_at only after it stopped the
	// process, and a late process can push ACTIVE inside that window.
	agentClosing func(agentID string) bool
	// turnActive carries the provider's turn state to the input queue. It takes
	// the flag and the provider's optional kind, not one callback for each edge.
	// The queue's dispatch guard must follow the SAME signal that SendInput
	// reads, and a wiring that sets one edge and not the other is the exact
	// fault this callback exists to prevent.
	turnState func(agentID string, admission agent.TurnStateAdmission)
	// compactionEnded tells the input queue that the compaction of a root
	// agent's context ended. A preemption waits for it (see
	// inputqueue.Dispatcher.CompactionRuns).
	compactionEnded func(agentID string)
	// inputProcessState refreshes root metadata after process health changes.
	// It reads current health rather than retaining provider-supplied state.
	inputProcessState func(agentID string)
	// onCommandsChanged updates the lock-free steerable-command snapshot and
	// publishes AgentCommandsRevisionLevel when a live provider updates its catalog.
	onCommandsChanged func(agentID string, provider leapmuxv1.AgentProvider, commands []agent.CommandEntry)
	// onRootSinkCreated records the provider for a newly registered root sink so
	// lock-free steering gates know the provider before the first command push.
	onRootSinkCreated func(agentID string, provider leapmuxv1.AgentProvider)
	// commandQueueRefreshes coalesces asynchronous InputQueue.RefreshSnapshot calls
	// triggered by NotifyCommandsChanged per root agent.
	commandQueueRefreshes sync.Map // rootAgentID -> *commandQueueRefreshState
	// untrustedFolder receives each report of a folder that the program of an agent does not
	// trust. Set via SetUntrustedFolderFunc; nil drops the report.
	untrustedFolder func(agentID string, provider leapmuxv1.AgentProvider, path string, configuration []string)
	// backgroundWorkChanged reconciles queued input across a root agent's tree
	// after a committed background-task mutation. Set via SetBackgroundWorkFunc
	// in service.New; nil in tests that build an OutputHandler directly.
	backgroundWorkChanged func(rootAgentID string)
	// requeueDroppedInput queues a steer that a provider dropped as the
	// reader's next input, and reports whether this call added it. Set via
	// SetRequeueDroppedInputFunc in service.New. nil in a test that builds an
	// OutputHandler directly, where RequeueDroppedInput then refuses.
	requeueDroppedInput func(agentID string, dropped agent.SteerRequest) (bool, error)
	steersEchoed        func(agentID string, count int) error
	resolveSteer        func(agentID string, resolution agent.SteerResolution) (bool, error)
	steersDropped       func(agentID string, count int) error
	steersUncertain     func(agentID string, count int) error

	// turnPublisher holds, for each root agent id, the sink whose turn flag
	// counts. A launch adopts one; a publish from any other sink comes from a
	// process the Worker already replaced. See acceptTurnPublish.
	turnPublisher sync.Map

	// settleSeqs holds monotonic per-agent settle counters that survive child
	// activity retirement and are cleared on ForgetAgentGenerationState.
	settleSeqs sync.Map // agentID -> *atomic.Uint64

	// onActivityPublished runs after an activity transition is decided and
	// drained, outside both st.mu and the root transcript mutation lock.
	onActivityPublished func(agentID string, decision activityPublishDecision)

	// Option 1b PrivateEvents callbacks wired by service.New.
	onAgentStateChanged func(agentID string)
	onControlsChanged   func(agentID string, requested bool)
	// sharedMemoryOn and answerAutomatically let LeapMux answer the prompt of a plain memory command
	// (automatic_answer.go).
	sharedMemoryOn           func() bool
	answerAutomatically      func(answer automaticAnswer)
	onAgentTurnEnd           func(agentID string)
	onAgentInputReplyChanged func(agentID string)
	onGitRefresh             func(workingDir string)

	// wakeLock keeps the computer awake (nil = disabled). Service.New gives it
	// the work check; this handler reports the activity.
	wakeLock *wakelock.ActivityTracker

	// usage captures live provider token usage, account info, quota snapshots,
	// and rolling burn activity. Set by Service.SetUsageEngine before agents run.
	usage              atomic.Pointer[usage.Engine]
	usageWorkspaceHint atomic.Pointer[func(string) string]

	now func() time.Time
}

// NewOutputHandler creates a new OutputHandler. sqlDB is used for the
// agent_todos snapshot transaction; tests that never trigger a
// snapshot may pass nil.
//
// agents must not be nil: every provider plugin the handler consults comes from
// its registry, so a handler without one could not classify a single frame.
// NewOutputHandler panics on nil, at construction, rather than at the first
// frame.
func NewOutputHandler(sqlDB *sql.DB, queries *db.Queries, watcher *WatcherManager, agents *agent.Manager, wl *wakelock.ActivityTracker, clock quartz.Clock) *OutputHandler {
	if agents == nil {
		panic("service: NewOutputHandler requires an agent manager")
	}
	if clock == nil {
		clock = quartz.NewReal()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &OutputHandler{
		outputClock:    clock,
		queries:        queries,
		db:             sqlDB,
		watcher:        watcher,
		agents:         agents,
		wakeLock:       wl,
		now:            time.Now,
		shutdownCtx:    ctx,
		shutdownCancel: cancel,
		trackers:       newSpanTrackerRegistry(),
	}
}

// CancelBackgroundCtx cancels the shutdown context used by the background-task
// write paths. Service.Shutdown calls it AFTER the in-flight drains finish, so
// any write the drains did not cover fails fast instead of racing sqlDB.Close().
func (h *OutputHandler) CancelBackgroundCtx() {
	h.StopOutputRetries()
	if h.shutdownCancel != nil {
		h.shutdownCancel()
	}
}

// bgTaskCtx returns the shutdown-aware context for background-task DB work.
// Falls back to context.Background() when no shutdown context is wired (a
// hand-built OutputHandler in a test that never shuts down).
//
// It carries NO DEADLINE, deliberately. Every caller reaches it from the agent's
// stdout-parse goroutine, so a stalled database blocks that goroutine and the
// agent parses no further output. Two facts make a deadline the worse trade.
// Lock contention, the stall that actually happens, ends when the other writer
// commits its short transaction, and SQLite waits for that without a practical
// limit (`sqlitedb.Open`). And a caller here only LOGS a refused write, so a
// deadline that fires on a slow but working database drops a close or a status
// update for good, and the row then reads Running for the life of the agent.
// That is the failure the registry exists to prevent, traded for a hang nobody
// has observed.
//
// The case a deadline would cover is a stall that never ends, such as a hung
// filesystem.
func (h *OutputHandler) bgTaskCtx() context.Context {
	if h.shutdownCtx != nil {
		return h.shutdownCtx
	}
	return context.Background()
}

// ResetSpanTracker clears live span geometry before a context replacement.
func (h *OutputHandler) ResetSpanTracker(agentID string) {
	mutation := h.transcriptMutationMutex(agentID)
	mutation.Lock()
	var publish bool
	if value, found := h.rootSinks.Load(agentID); found {
		sink := value.(*agentOutputSink)
		publish = sink.rebindSpanTrackerLocked()
	} else if h.trackers != nil {
		if tracker, kind, ok := h.trackers.get(agentID); ok {
			publish = tracker.Reset() && kind == spanTrackerRoot
		}
	}
	mutation.Unlock()
	if publish {
		h.publishSpanActivity(agentID, settleImmediate)
	}
}

// hasOpenRootSpans reports whether the root agent currently holds any active
// span without allocating.
func (h *OutputHandler) hasOpenRootSpans(rootAgentID string) bool {
	if rootAgentID == "" {
		return false
	}
	if value, ok := h.rootSinks.Load(rootAgentID); ok {
		return value.(*agentOutputSink).currentSpanTracker().HasActiveSpans()
	}
	if h.trackers != nil {
		if tracker, kind, ok := h.trackers.get(rootAgentID); ok && kind == spanTrackerRoot {
			return tracker.HasActiveSpans()
		}
	}
	return false
}

// SetAutoRetryFuncs wires the automatic-retry callbacks the input queue owns:
// one schedule request per provider report, one kind-scoped cancellation for a
// provider's own cancel, and one both-kinds cancellation for lifecycle
// cleanup. Call before any agent output is processed.
func (h *OutputHandler) SetAutoRetryFuncs(
	schedule func(agentID string, schedule agent.AutoRetrySchedule),
	cancel func(agentID string, kind leapmuxv1.AgentInputKind, admission agent.AutoRetryAdmission, match agent.UsageLimitMatch),
	cancelAll func(agentID string),
) {
	h.scheduleAutoRetry = schedule
	h.cancelAutoRetry = cancel
	h.cancelAllAutoRetry = cancelAll
}

// scheduleAutoRetryRequest forwards one provider schedule request to the
// queue. A late request for a closed agent is refused by the queue itself.
func (h *OutputHandler) scheduleAutoRetryRequest(agentID string, schedule agent.AutoRetrySchedule) {
	if h.scheduleAutoRetry == nil {
		slog.Warn("auto-retry request dropped: no queue wiring", "agent_id", agentID, "kind", schedule.Kind.String())
		return
	}
	h.scheduleAutoRetry(agentID, schedule)
}

// cancelAutoRetryKind forwards one provider cancellation of its retry kind.
func (h *OutputHandler) cancelAutoRetryKind(agentID string, kind leapmuxv1.AgentInputKind, admission agent.AutoRetryAdmission, match agent.UsageLimitMatch) {
	if h.cancelAutoRetry == nil {
		return
	}
	h.cancelAutoRetry(agentID, kind, admission, match)
}

// cancelAllAutoRetries removes every pending retry of one agent. Runtime
// cleanup calls it after the transcript mutation lock is released.
func (h *OutputHandler) cancelAllAutoRetries(agentID string) {
	if h.cancelAllAutoRetry == nil {
		return
	}
	h.cancelAllAutoRetry(agentID)
}

// SetQueuedInputDispatchFunc wires the queue-head dispatch answer that every
// full status change carries. Call before any agent output is processed.
func (h *OutputHandler) SetQueuedInputDispatchFunc(fn func(row *db.Agent, running bool) leapmuxv1.QueuedInputDispatch) {
	h.queuedInputDispatch = fn
}

// SetAgentStartingFunc wires the predicate PersistSettingsRefresh uses to detect
// the startup window (see the agentStarting field). Call before any agent output
// is processed.
func (h *OutputHandler) SetAgentStartingFunc(fn func(agentID string) bool) {
	h.agentStarting = fn
}

// SetAgentClosingFunc wires the predicate buildStatusChange uses to detect a
// close in progress (see the agentClosing field). Call before any agent output
// is processed.
func (h *OutputHandler) SetAgentClosingFunc(fn func(agentID string) bool) {
	h.agentClosing = fn
}

// SetTurnStateFunc wires the input queue's turn state to the turn flag every
// provider publishes. Call it before any agent output is processed.
func (h *OutputHandler) SetTurnStateFunc(fn func(agentID string, admission agent.TurnStateAdmission)) {
	h.turnState = fn
}

// SetCompactionEndedFunc wires the input queue to the end of a compaction. Call
// it before any agent output is processed.
func (h *OutputHandler) SetCompactionEndedFunc(fn func(agentID string)) {
	h.compactionEnded = fn
}

// SetUntrustedFolderFunc wires the report of a folder that the program of an agent does not trust
// (agent.SessionServices.NoteUntrustedFolder). Without a function, the report is dropped. Call it
// before any agent output is processed.
func (h *OutputHandler) SetUntrustedFolderFunc(fn func(agentID string, provider leapmuxv1.AgentProvider, path string, configuration []string)) {
	h.untrustedFolder = fn
}

// SetInputProcessStateFunc wires process-readiness publication before output starts.
func (h *OutputHandler) SetInputProcessStateFunc(fn func(agentID string)) {
	h.inputProcessState = fn
}

// SetCommandsChangedFunc wires live provider command-catalog updates before output starts.
func (h *OutputHandler) SetCommandsChangedFunc(fn func(agentID string, provider leapmuxv1.AgentProvider, commands []agent.CommandEntry)) {
	h.onCommandsChanged = fn
}

// SetRootSinkCreatedFunc wires root-sink provider registration before output starts.
func (h *OutputHandler) SetRootSinkCreatedFunc(fn func(agentID string, provider leapmuxv1.AgentProvider)) {
	h.onRootSinkCreated = fn
}

// SetBackgroundWorkFunc wires background-task registry mutations to the input
// queue before output processing starts.
func (h *OutputHandler) SetBackgroundWorkFunc(fn func(rootAgentID string)) {
	h.backgroundWorkChanged = fn
}

// SetActivityPublishedFunc wires post-unlock activity transition notifications
// (Needs Attention recording and Option 1b AgentStateLevel publication).
func (h *OutputHandler) SetActivityPublishedFunc(fn func(agentID string, decision activityPublishDecision)) {
	h.onActivityPublished = fn
}

// SetPrivateEventCallbacks wires Option 1b PrivateEvents publishers from Service
// into OutputHandler. onControlsChanged receives requested=true when a new
// control request was published; it runs after the request has been drained to
// watchers so clients learn of the request before any attention update.
func (h *OutputHandler) SetPrivateEventCallbacks(
	onAgentStateChanged func(agentID string),
	onControlsChanged func(agentID string, requested bool),
	onAgentTurnEnd func(agentID string),
	onAgentInputReplyChanged func(agentID string),
	onGitRefresh func(workingDir string),
) {
	h.onAgentStateChanged = onAgentStateChanged
	h.onControlsChanged = onControlsChanged
	h.onAgentTurnEnd = onAgentTurnEnd
	h.onAgentInputReplyChanged = onAgentInputReplyChanged
	h.onGitRefresh = onGitRefresh
}

// SetRequeueDroppedInputFunc wires the input queue that takes back the steer a
// provider dropped. Call it before any agent output is processed.
func (h *OutputHandler) SetRequeueDroppedInputFunc(fn func(agentID string, dropped agent.SteerRequest) (bool, error)) {
	h.requeueDroppedInput = fn
}

// SetSteerEchoFuncs connects provider reports to the queue before output processing starts.
func (h *OutputHandler) SetSteerEchoFuncs(echoed func(agentID string, count int) error, dropped, uncertain func(agentID string, count int) error) {
	h.steersEchoed, h.steersDropped, h.steersUncertain = echoed, dropped, uncertain
}

// CleanupAgent removes all per-agent state from the handler's maps.
// Call this when an agent is permanently closed.
func (h *OutputHandler) CleanupAgent(agentID string) {
	rootID, retiredIDs, retiredSink, retired := h.retireAgentState(agentID)
	if !retired {
		return
	}
	h.clearBlockingControlsForCleanup(agentID, rootID, retiredSink)
	h.finishAgentCleanup(agentID, retiredIDs)
}

func (h *OutputHandler) retireAgentState(agentID string) (rootID string, retiredIDs []string, retiredSink *agentOutputSink, retired bool) {
	target := h.sinkForAgent(agentID)
	rootID = h.resolveRoot(agentID, "")
	if target != nil {
		rootID = target.rootAgentID
	}
	mutation := h.transcriptMutationMutex(rootID)
	for {
		removal := h.prepareActivityRemoval(agentID)
		mutation.Lock()
		if h.sinkForAgent(agentID) != target {
			mutation.Unlock()
			return "", nil, nil, false
		}
		completed, decision := h.cleanupChildMapsLocked(agentID, removal)
		if !completed {
			mutation.Unlock()
			continue
		}
		if v, ok := h.bgTaskMeta.Load(agentID); ok {
			meta := v.(*bgTaskEphemeral)
			meta.opMu.Lock()
			h.bgtasks.Delete(agentID)
			meta.mu.Lock()
			clear(meta.activeForm)
			meta.mu.Unlock()
			meta.opMu.Unlock()
		} else {
			h.bgtasks.Delete(agentID)
		}
		h.goalMu.Delete(agentID)
		unlockRootSinks := h.lockRootSinkMutation()
		root, removed := h.rootSinks.LoadAndDelete(agentID)
		unlockRootSinks()
		if removed {
			retiredSink = root.(*agentOutputSink)
			retiredIDs = retiredSink.retireRegisteredTree()
		} else if target != nil {
			if root, present := h.rootSinks.Load(rootID); present {
				root.(*agentOutputSink).detachChildSink(agentID)
			}
			retiredSink = target
			retiredIDs = target.retireRegisteredTree()
		}
		h.enqueueProgressClears(retiredIDs)
		mutation.Unlock()
		h.notifyActivityPublished(agentID, decision)
		return rootID, retiredIDs, retiredSink, true
	}
}

func (h *OutputHandler) finishAgentCleanup(agentID string, retiredIDs []string) {
	h.watcher.DrainAgentEvents(agentID)
	h.drainProgressClears(retiredIDs)
	// Retries die with the agent. The queue's own coordinator and observer
	// work must not run beneath the transcript mutation lock.
	h.cancelAllAutoRetries(agentID)
}

// CleanupChildAgents prunes per-child state for a set of descendants in one
// pass when a root closes, instead of calling CleanupAgent per child. Each
// per-child CleanupAgent call would otherwise do a full rootSinks.Range scan to
// find the child's cached sink (O(children x roots) on a root close). Here the
// root is known, so its whole childSinks map clears once and only the cheap
// per-agent maps (trackers/todos/etc.) delete per child.
func (h *OutputHandler) CleanupChildAgents(childIDs []string) {
	for _, childID := range childIDs {
		h.cleanupChildMaps(childID)
	}
}

// cleanupChildMaps deletes the cheap per-agent maps for one child. Shared by
// CleanupChildAgents (root close, many children) and CleanupChildAgent (a single
// child's closing update driven from a provider's ProviderServices). Does NOT touch
// rootSinks/bgtasks: those are keyed by root owner and are reaped on root close.
func (h *OutputHandler) cleanupChildMaps(childID string) {
	target := h.sinkForAgent(childID)
	rootID := h.resolveRoot(childID, "")
	if target != nil {
		rootID = target.rootAgentID
	}
	mutation := h.transcriptMutationMutex(rootID)
	for {
		removal := h.prepareActivityRemoval(childID)
		mutation.Lock()
		if h.sinkForAgent(childID) != target {
			mutation.Unlock()
			return
		}
		completed, decision := h.cleanupChildMapsLocked(childID, removal)
		if !completed {
			mutation.Unlock()
			continue
		}
		mutation.Unlock()
		h.notifyActivityPublished(childID, decision)
		h.clearBlockingControlsForCleanup(childID, rootID, target)
		h.watcher.DrainAgentEvents(childID)
		// The child's retries die with its transcript, outside the
		// transcript mutation lock like every queue operation here.
		h.cancelAllAutoRetries(childID)
		return
	}
}

// cleanupChildMapsLocked removes data before the current child's sink detaches.
func (h *OutputHandler) cleanupChildMapsLocked(childID string, removal *activityRemoval) (bool, activityPublishDecision) {
	completed, decision := h.removeActivityLocked(removal)
	if !completed {
		return false, activityPublishDecision{}
	}
	h.notifMu.Delete(childID)
	h.lastNotifThread.Delete(childID)
	h.trackers.delete(childID)
	h.todos.Delete(childID)
	return true, decision
}

// ForgetChildSinks clears a root's entire cached childSinks map. Called on
// root teardown alongside CleanupChildAgents so no closed child sink outlives
// the root. No-op when the root has no cached sink.
func (h *OutputHandler) ForgetChildSinks(rootID string) {
	mutation := h.transcriptMutationMutex(rootID)
	mutation.Lock()
	var retiredIDs []string
	if root, ok := h.rootSinks.Load(rootID); ok {
		rootSink := root.(*agentOutputSink)
		rootSink.childMu.Lock()
		children := make([]*agentOutputSink, 0, len(rootSink.childSinks))
		for _, child := range rootSink.childSinks {
			children = append(children, child)
		}
		rootSink.childSinks = nil
		rootSink.childMu.Unlock()
		for _, child := range children {
			retiredIDs = append(retiredIDs, child.retireRegisteredTree()...)
		}
	}
	h.enqueueProgressClears(retiredIDs)
	mutation.Unlock()
	h.drainProgressClears(retiredIDs)
}

func (h *OutputHandler) hasBlockingControlsOrActiveMutation(agentID string) bool {
	if h.controls.hasBlocking(agentID) {
		return true
	}
	if v, ok := h.activity.Load(agentID); ok {
		st := v.(*agentActivity)
		st.mu.Lock()
		active := st.controlMutations > 0
		st.mu.Unlock()
		return active
	}
	return false
}

// clearBlockingControlsForCleanup serializes blocking-control teardown with
// lockControlMutation after cleanup releases the transcript mutation lock.
// If a concurrent PublishControlRequest was in flight for retiredSink, this
// waits for it to finish, drains any control it wrote, broadcasts cancellations
// in order, and removes the retained activity entry when no replacement sink
// took over.
func (h *OutputHandler) clearBlockingControlsForCleanup(agentID, rootID string, retiredSink *agentOutputSink) {
	if !h.hasBlockingControlsOrActiveMutation(agentID) {
		if current := h.sinkForAgent(agentID); current == nil || current == retiredSink {
			h.ForgetActivity(agentID)
		}
		return
	}
	st, _, release := h.lockControlMutation(agentID, rootID)
	publication := controlPublication{}
	current := h.sinkForAgent(agentID)
	var drained []blockingControlRecord
	if current != nil && current != retiredSink {
		if retiredSink != nil {
			drained = h.controls.drainBlockingForPublisher(agentID, retiredSink)
		}
	} else {
		drained = h.controls.drainBlocking(agentID)
	}
	for _, request := range drained {
		publication.enqueueCancellation(h, agentID, request.RequestID, request.ClaimToken)
	}
	if current == nil || current == retiredSink {
		publication.activityChanged = h.recordControlRequestsRemoved(agentID, rootID) || publication.activityChanged
	}
	h.finishControlPublication(st, agentID, rootID, publication, release)
	if current := h.sinkForAgent(agentID); current == nil || current == retiredSink {
		h.ForgetActivity(agentID)
	}
}

// LookupControlRequest resolves a pending control request from memory (blocking)
// or SQLite (non-blocking).
func (h *OutputHandler) LookupControlRequest(ctx context.Context, agentID, requestID string) (storedControlRequest, bool, error) {
	return h.controls.lookup(ctx, h.queries, agentID, requestID)
}

// ListControlRequests returns all pending control requests for an agent across
// in-memory blocking requests and SQLite non-blocking requests, ordered by
// creation time ascending.
func (h *OutputHandler) ListControlRequests(ctx context.Context, agentID string) ([]storedControlRequest, error) {
	return h.controls.list(ctx, h.queries, agentID)
}

// HasPendingControlRequests reports whether agentID has any pending control
// request without fetching payloads or sorting rows.
func (h *OutputHandler) HasPendingControlRequests(ctx context.Context, agentID string) (bool, error) {
	return h.controls.hasPending(ctx, h.queries, agentID)
}

// claimControlResponseAnswer reserves one request instance before delivery.
// A database failure must prevent delivery because the worker cannot establish ownership.
func (h *OutputHandler) claimControlResponseAnswer(
	params db.StoreControlResponseAnswerParams,
	reserveTranscriptRow bool,
	connectorSpanID string,
	admit ...func() error,
) (string, error) {
	_, _, release := h.lockControlMutation(params.AgentID, "")
	defer release()
	identity := controlDeliveryIdentity{
		agentID: params.AgentID, kind: leapmuxv1.ControlDeliveryKind_CONTROL_DELIVERY_KIND_CONTROL_RESPONSE,
		operationID: params.RequestID, instanceID: params.ClaimToken, deliveryID: params.DeliveryID,
	}
	reserveRow := func(queries *db.Queries) (int64, string, error) {
		if !reserveTranscriptRow {
			return 0, "[]", nil
		}
		seq, err := queries.ReserveAgentMessageSeq(bgCtx(), params.AgentID)
		if err != nil {
			return 0, "", err
		}
		return seq, h.snapshotSpanLines(params.AgentID, connectorSpanID), nil
	}
	if !params.NonBlocking && !h.controls.hasBlockingSnapshot(params.AgentID, params.RequestID, params.ClaimToken, params.AgentSessionID, params.RequestPayload) {
		return "", nil
	}
	if len(admit) != 0 && admit[0] != nil {
		if err := admit[0](); err != nil {
			return "", controlAdmissionRefusal{err: err}
		}
	}
	return reserveControlDelivery(h.db, identity, func(queries *db.Queries, deliveryID string) (int64, error) {
		reservedSeq, spanLines, err := reserveRow(queries)
		if err != nil {
			return 0, err
		}
		if !params.NonBlocking {
			return queries.StoreBlockingControlResponseAnswer(bgCtx(), db.StoreBlockingControlResponseAnswerParams{
				DeliveryID:           deliveryID,
				RequestPayload:       params.RequestPayload,
				ResponseContent:      params.ResponseContent,
				ResolvedContent:      params.ResolvedContent,
				PlanApprovalSettings: params.PlanApprovalSettings,
				SourceSeq:            params.SourceSeq,
				FollowUp:             params.FollowUp,
				FollowUpKind:         params.FollowUpKind,
				NonBlocking:          false,
				AgentSessionID:       params.AgentSessionID,
				InputID:              params.InputID,
				Decision:             params.Decision,
				ByLeapmux:            params.ByLeapmux,
				ClientID:             params.ClientID,
				Prompt:               params.Prompt,
				ReservedSeq:          reservedSeq,
				SpanLines:            spanLines,
			})
		}
		params.DeliveryID = deliveryID
		params.ReservedSeq = reservedSeq
		params.SpanLines = spanLines
		return queries.StoreControlResponseAnswer(bgCtx(), params)
	})
}

// ForgetAgentGenerationState drops the per-root output-generation and
// background-task fencing state for a permanently closed or deleted agent.
// Transient restarts (CleanupAgent) preserve this state so stale writers stay
// fenced across context clears and workspace archives.
func (h *OutputHandler) ForgetAgentGenerationState(agentID string) {
	h.bgTaskMeta.Delete(agentID)
	h.currentOutputGen.Delete(agentID)
	h.settleSeqs.Delete(agentID)
}

func (h *OutputHandler) currentOutputGeneration(agentID string) int64 {
	if v, ok := h.currentOutputGen.Load(agentID); ok {
		return v.(int64)
	}
	return 0
}

// TrackedAgentIDs returns the set of agent ids that currently hold any in-memory
// per-agent tracker state (notification thread, todos, span hierarchy). The periodic
// orphan sweep uses it to find state that outlived its agent -- e.g. a subprocess that
// crashed and was later closed without routing through ClearAgentRuntimeState (the
// per-exit handler keeps this state for a possible relaunch, so it isn't cleared there).
func (h *OutputHandler) TrackedAgentIDs() []string {
	seen := make(map[string]struct{})
	// rootSinks is keyed by ROOT owner id (each entry caches that root's child
	// sinks). Include it so the orphan sweep can reclaim a root sink whose
	// agent was closed through a path that bypassed ClearAgentRuntimeState --
	// otherwise the root sink (and every cached child sink) leaks for the
	// worker's lifetime.
	//
	// goalMu is here for exactly that reason too: it is the only trace a closed
	// agent leaves when its close bypassed CleanupAgent, so a sweep that omitted
	// it could not see the residue it exists to reclaim.
	//
	// activity is keyed by AGENT id, children included, and a pure READ creates
	// an entry: AgentActivitySnapshot records the resolved root so a later
	// caller that knows only an agent id can still find the feeding process. So
	// a ListAgents reply alone can leave an entry for an agent this worker never
	// tore down, and only the sweep reclaims it.
	for _, m := range []*sync.Map{&h.notifMu, &h.lastNotifThread, &h.todos, &h.bgtasks, &h.bgTaskMeta, &h.currentOutputGen, &h.rootSinks, &h.goalMu, &h.activity} {
		m.Range(func(key, _ any) bool {
			if id, ok := key.(string); ok {
				seen[id] = struct{}{}
			}
			return true
		})
	}
	// The span-tracker registry holds root and child trackers in one typed
	// container; fold both populations into the candidate set.
	h.trackers.rangeAll(func(id string) bool {
		seen[id] = struct{}{}
		return true
	})
	h.controls.rangeBlockingAgentIDs(func(id string) {
		seen[id] = struct{}{}
	})
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	return ids
}

type controlPublicationFailure struct {
	message    string
	attributes []any
}

// controlPublication retains local effects until the control mutation releases.
type controlPublication struct {
	activityChanged bool
	// requested reports a new control request, as opposed to a repeat of a stored one.
	requested bool
	// automatic is the request that LeapMux answers in place of the user.
	automatic *automaticAnswer
	failures  []controlPublicationFailure
}

func (publication *controlPublication) recordFailure(message string, attributes ...any) {
	publication.failures = append(publication.failures, controlPublicationFailure{message: message, attributes: slices.Clone(attributes)})
}

func (publication *controlPublication) enqueueCancellation(handler *OutputHandler, agentID, requestID, claimToken string) {
	changed, err := handler.enqueueControlCancel(agentID, requestID, claimToken)
	publication.activityChanged = changed || publication.activityChanged
	if err != nil {
		publication.recordFailure("could not read response state after control cancellation", "agent_id", agentID, "request_id", requestID, "error", err)
	}
}

// enqueueControlCancel records and queues one exact cancellation without watcher delivery or logging.
// Nobody saw a hidden request, so its end is no event.
func (h *OutputHandler) enqueueControlCancel(agentID, requestID, claimToken string) (bool, error) {
	if h.activityFor(agentID, "").forgetHiddenControl(requestID, claimToken) {
		return false, nil
	}
	changed := h.recordControlRequestsRemoved(agentID, "", controlRequestInstance{RequestID: requestID, ClaimToken: claimToken})
	state, err := controlResponseState(bgCtx(), h, agentID, requestID, claimToken)
	h.watcher.RecordAgentFact(agentID, semanticevents.AgentFactInput{
		ControlCancel: &semanticevents.AgentControlCancelFact{
			RequestID:     requestID,
			ClaimToken:    claimToken,
			ResponseState: state,
		},
	})
	return changed, err
}

// finishControlPublication releases the mutation before logging, external reads, or watcher delivery.
// It refreshes activity against st rather than calling activityFor, so a concurrent
// ForgetActivity after release cannot be undone by re-minting a deleted entry.
func (h *OutputHandler) finishControlPublication(st *agentActivity, agentID, rootAgentID string, publication controlPublication, release func()) {
	release()
	for _, failure := range publication.failures {
		slog.Error(failure.message, failure.attributes...)
	}
	if publication.activityChanged {
		h.refreshActivityForEntry(st, agentID, rootAgentID)
	}
	// A prompt that waits lets the computer sleep. Its answer can start silent
	// work without a new activity state: see Service.anyAgentWorks.
	h.wakeLock.RecordActivity()
	h.watcher.DrainAgentEvents(agentID)
	if h.onControlsChanged != nil {
		h.onControlsChanged(agentID, publication.requested)
	}
	if publication.automatic != nil {
		h.answerAutomatically(*publication.automatic)
	}
}

func (s *agentOutputSink) finishControlPublication(st *agentActivity, publication controlPublication, release func()) {
	s.h.finishControlPublication(st, s.agentID, s.rootAgentID, publication, release)
	if s.retired.Load() && s.h.sinkForAgent(s.agentID) == nil {
		s.h.ForgetActivity(s.agentID)
	}
}

// clearControlRequests runs one delete over the agent's control request rows and
// broadcasts a controlCancel for each deleted row. The delete query is a
// parameter because three retirements choose different row sets:
//   - A process exit keeps the questions.
//   - A teardown drops every row.
//   - A session change keeps only the questions of its own session.
//
// agentKeepsRunning is true for the session change alone. Its agent keeps
// running, so the retirement keeps the activity entry (see
// lockControlMutationRetainingEntry) and every blocking prompt in memory: the
// agent still waits for those prompts, and a later interrupt withdraws them. An
// exit and a teardown end the lifetime that owned the prompts, so they clear
// every prompt, not only the deleted ids.
func (h *OutputHandler) clearControlRequests(agentID, failureMessage string, agentKeepsRunning bool, deleteRequests func(context.Context) ([]db.ControlRequest, error)) error {
	lock := h.lockControlMutation
	if agentKeepsRunning {
		lock = h.lockControlMutationRetainingEntry
	}
	st, _, release := lock(agentID, "")
	publication := controlPublication{}
	defer func() { h.finishControlPublication(st, agentID, "", publication, release) }()
	deleted, err := deleteRequests(bgCtx())
	if err != nil {
		publication.recordFailure(failureMessage, "agent_id", agentID, "error", err)
	}
	// Each cancellation also removes its own instance from the live prompts.
	for _, request := range deleted {
		publication.enqueueCancellation(h, agentID, request.RequestID, request.ClaimToken)
	}
	if agentKeepsRunning {
		return err
	}
	publication.activityChanged = h.recordControlRequestsRemoved(agentID, "") || publication.activityChanged
	return err
}

// ClearPendingControlRequests drops the agent's pending BLOCKING control
// requests from memory and broadcasts a controlCancel for each, so request_ids
// bound to a now-exited subprocess don't reappear stale on resume. A
// non-blocking request belongs to the conversation, not to the process, so an
// exit keeps it in SQLite. It clears by agent id ALONE, so it must run only when
// no LATER process for the same agent id could own pending requests. The worker
// wires it as the per-exit onExit handler, where that holds:
// agent.Manager.stopAndWait blocks every relaunch until the OLD process's exit goroutine
// (this handler included) has fully finished BEFORE registering the new provider, so a
// relaunch's old-process onExit can only ever clear requests that genuinely belong to the
// process that just went away -- never the freshly-restarted one's. It deliberately does NOT
// touch the TIMELINE per-agent trackers (CleanupAgent): the open notification thread, the to-do
// list, and the span hierarchy must SURVIVE a relaunch, or two settings-change notifications
// bracketing a model/effort switch land in separate threads and can no longer consolidate/cancel.
// The durable control-response answer claims are likewise untouched here -- a duplicate straddling the
// restart stays deduped because its claim survives, and a genuinely reissued request_id is disambiguated
// per instance by its fresh claim_token rather than by clearing the prior claim.
func (h *OutputHandler) ClearPendingControlRequests(agentID string) {
	_ = h.clearPendingControlRequests(agentID)
}

func (h *OutputHandler) clearPendingControlRequests(agentID string) error {
	st, _, release := h.lockControlMutation(agentID, "")
	publication := controlPublication{}
	defer func() { h.finishControlPublication(st, agentID, "", publication, release) }()
	for _, request := range h.controls.drainBlocking(agentID) {
		publication.enqueueCancellation(h, agentID, request.RequestID, request.ClaimToken)
	}
	publication.activityChanged = h.recordControlRequestsRemoved(agentID, "") || publication.activityChanged
	return nil
}

// RetireNonBlockingControlRequestsOutsideSession removes the questions that belong
// to another conversation. A stored session change leaves the Codex thread that
// asked them, so no user can answer them there.
func (h *OutputHandler) RetireNonBlockingControlRequestsOutsideSession(agentID, sessionID string) {
	_ = h.clearControlRequests(agentID, "retire non-blocking control requests outside the session: delete rows", true, func(ctx context.Context) ([]db.ControlRequest, error) {
		return h.queries.DeleteNonBlockingControlRequestsOutsideSession(ctx, db.DeleteNonBlockingControlRequestsOutsideSessionParams{
			AgentID: agentID, AgentSessionID: sessionID,
		})
	})
}

// ClearAgentRuntimeState tears down the state tied to a dying SUBPROCESS: pending
// blocking control requests in memory, pending non-blocking control_requests in
// the DB, plus the in-memory trackers cleared by CleanupAgent.
// It leaves the durable control-response answer claims intact, so a duplicate answer
// straddling a transient restart stays deduped.
//
// Call it when the current subprocess instance shuts down (close, context
// clear, plan-exec restart) -- NOT from the per-exit onExit handler, which a
// relaunch also triggers and which must keep the in-memory timeline state (see
// ClearPendingControlRequests).
func (h *OutputHandler) ClearAgentRuntimeState(agentID string) {
	_ = h.clearAgentControlRequests(bgCtx(), agentID)
	// Blocking controls were already drained under lockControlMutation above;
	// retire the remaining agent state without re-clearing controls published
	// by callbacks after finishControlPublication released the lock.
	if _, retiredIDs, _, retired := h.retireAgentState(agentID); retired {
		h.finishAgentCleanup(agentID, retiredIDs)
		if eng := h.usage.Load(); eng != nil {
			for _, id := range retiredIDs {
				eng.OnAgentClosed(id)
			}
		}
	}
	if eng := h.usage.Load(); eng != nil {
		eng.OnAgentClosed(agentID)
	}
}

func (h *OutputHandler) clearAgentControlRequests(ctx context.Context, agentID string) error {
	st, _, release := h.lockControlMutation(agentID, "")
	publication := controlPublication{}
	for _, request := range h.controls.drainBlocking(agentID) {
		publication.enqueueCancellation(h, agentID, request.RequestID, request.ClaimToken)
	}
	deleted, err := h.queries.DeleteControlRequestsByAgentID(ctx, agentID)
	if err != nil {
		publication.recordFailure("clear agent runtime state: delete control requests", "agent_id", agentID, "error", err)
	}
	for _, request := range deleted {
		publication.enqueueCancellation(h, agentID, request.RequestID, request.ClaimToken)
	}
	publication.activityChanged = h.recordControlRequestsRemoved(agentID, "") || publication.activityChanged
	h.finishControlPublication(st, agentID, "", publication, release)
	return err
}

// rootTracker returns the SpanTracker for a ROOT main agent, creating one if
// needed. Used by NewRootSink; the kind is recorded so cleanup and the orphan sweep
// can distinguish root trackers from child trackers.
func (h *OutputHandler) rootTracker(agentID string) *SpanTracker {
	return h.trackers.getOrCreate(agentID, spanTrackerRoot)
}

// childTracker returns the SpanTracker for a virtual child agent, creating one
// if needed. Used by ChildSink; the kind is recorded as child. A child id
// registered earlier as root (or vice versa) panics — see
// spanTrackerRegistry.getOrCreate.
func (h *OutputHandler) childTracker(agentID string) *SpanTracker {
	return h.trackers.getOrCreate(agentID, spanTrackerChild)
}

// trackerForSnapshot resolves the tracker for a read-only snapshot without
// seeding an entry. Used by paths whose agent is expected to already have a
// sink (and thus a tracker); creating one here would mask a missing-sink bug.
// Returns a zero-value fallback only when the agent is genuinely unknown so
// the snapshot still renders "[]" instead of nil-dereferencing, and logs a
// warning so a real missing-sink regression surfaces in telemetry instead of
// rendering silently empty spans.
func (h *OutputHandler) trackerForSnapshot(agentID string) *SpanTracker {
	if t, _, ok := h.trackers.get(agentID); ok {
		return t
	}
	slog.Warn("snapshot resolved no span tracker for agent; expected a sink to own one",
		"agent_id", agentID)
	return &SpanTracker{}
}

// snapshotSpanLines returns the JSON-encoded span lines for a root-level
// message outside the provider's own span tree. When connectorSpanID matches an
// active span, that column renders a horizontal branch while active columns to
// its right carry passthrough connectors. Returns "[]" silently when no tracker
// is registered or no spans are active.
func (h *OutputHandler) snapshotSpanLines(agentID, connectorSpanID string) string {
	tracker, _, ok := h.trackers.get(agentID)
	if !ok || tracker == nil {
		return "[]"
	}
	_, lines, _ := tracker.Snapshot("", connectorSpanID, false)
	return lines
}

// NewRootSink creates the checked output services of one physical root process.
// Virtual children retain their creating parent's services through ChildSink.
func (h *OutputHandler) NewRootSink(agentID string, agentProvider leapmuxv1.AgentProvider) (agent.ProviderServices, error) {
	root, err := h.newRootSink(agentID, agentProvider, false)
	if err != nil {
		return nil, err
	}
	return agent.NewProviderServices(root), nil
}

func (h *OutputHandler) newRootSink(agentID string, agentProvider leapmuxv1.AgentProvider, holdStatus bool) (*agentOutputSink, error) {
	if h.queries == nil {
		return nil, errors.New("the root output source has no store")
	}
	mutation := h.transcriptMutationMutex(agentID)
	mutation.Lock()
	sessionID, err := h.queries.GetRootAgentSessionID(h.bgTaskCtx(), agentID)
	if err != nil {
		mutation.Unlock()
		return nil, fmt.Errorf("allocate the root output source for %s: %w", agentID, err)
	}
	gen := h.outputGenSeq.Add(1)
	h.currentOutputGen.Store(agentID, gen)
	s := &agentOutputSink{restartStatusHeld: holdStatus,
		h: h, agentID: agentID, rootAgentID: agentID,
		agentProvider: agentProvider, plugin: h.agents.Registry().Plugin(agentProvider),
		outputGeneration: gen,
		messageSession:   newNativeSessionFact(sessionID),
	}
	s.spanTracker.Store(h.trackers.replace(agentID, spanTrackerRoot))
	s.progress = newGenerationProgressPublisher(&h.progressPublishers, func(info map[string]any) {
		h.broadcastAgentSessionInfo(agentID, info)
	}, s.currentMessageSessionID)
	unlockRootSinks := h.lockRootSinkMutation()
	h.sinksByAgent.Store(agentID, s)
	previous, replaced := h.rootSinks.Swap(agentID, s)
	unlockRootSinks()
	var retiredIDs []string
	if replaced {
		previousSink := previous.(*agentOutputSink)
		for _, retired := range previousSink.originalSinkTree() {
			h.clearProcessSessionInfo(retired)
		}
		retiredIDs = append([]string{agentID}, previousSink.retireRegisteredTree()...)
	}
	h.enqueueProgressClears(retiredIDs)
	mutation.Unlock()
	h.drainProgressClears(retiredIDs)
	if h.onRootSinkCreated != nil {
		h.onRootSinkCreated(agentID, agentProvider)
	}
	return s, nil
}

// lockRootSinkMutation records admission before it waits for settings settlement.
// Release this lock before taking childMu or calling providers or watchers.
func (h *OutputHandler) lockRootSinkMutation() func() {
	h.rootSinkMutations.Add(1)
	h.rootSinkMu.Lock()
	return func() {
		h.rootSinkMu.Unlock()
		h.rootSinkMutations.Add(-1)
	}
}

// enqueueProgressClears fixes retirement revisions before the root lease releases.
func (h *OutputHandler) enqueueProgressClears(agentIDs []string) {
	for _, agentID := range agentIDs {
		if event := sessionInfoEvent(agentID, progressInfo(agent.ProgressSnapshot{}, generationProgressRevision.Add(1))); event != nil {
			h.watcher.EnqueueAgentEvent(agentID, event)
		}
	}
}

func (h *OutputHandler) drainProgressClears(agentIDs []string) {
	for _, agentID := range agentIDs {
		h.watcher.DrainAgentEvents(agentID)
	}
}

// closeProgressTree stops this sink and every cached descendant from
// publishing counters after a process replacement.
func (s *agentOutputSink) closeProgressTree() []string {
	if s == nil {
		return nil
	}
	s.childMu.Lock()
	children := slices.Collect(maps.Values(s.childSinks))
	s.childSinks = nil
	s.progressClosed = true
	s.childMu.Unlock()

	if s.progress != nil {
		s.progress.close()
	}
	agentIDs := []string{s.agentID}
	for _, child := range children {
		agentIDs = append(agentIDs, child.closeProgressTree()...)
	}
	return agentIDs
}

// retireRegisteredTree closes the original tree and deletes only its exact registrations.
// The caller holds the root mutation lease.
func (s *agentOutputSink) retireRegisteredTree() []string {
	sinks := s.originalSinkTree()
	s.closeProgressTree()
	agentIDs := make([]string, 0, len(sinks))
	for _, sink := range sinks {
		sink.retired.Store(true)
		if sink.h.sinksByAgent.CompareAndDelete(sink.agentID, sink) {
			agentIDs = append(agentIDs, sink.agentID)
		}
	}
	return agentIDs
}

func (s *agentOutputSink) originalSinkTree() []*agentOutputSink {
	s.childMu.Lock()
	children := slices.Collect(maps.Values(s.childSinks))
	s.childMu.Unlock()
	sinks := []*agentOutputSink{s}
	for _, child := range children {
		sinks = append(sinks, child.originalSinkTree()...)
	}
	return sinks
}

func (s *agentOutputSink) detachChildSink(agentID string) *agentOutputSink {
	s.childMu.Lock()
	if child := s.childSinks[agentID]; child != nil {
		delete(s.childSinks, agentID)
		s.childMu.Unlock()
		return child
	}
	children := slices.Collect(maps.Values(s.childSinks))
	s.childMu.Unlock()
	for _, child := range children {
		if found := child.detachChildSink(agentID); found != nil {
			return found
		}
	}
	return nil
}

// agentOutputSink supplies every provider-service facet for one agent.
type agentOutputSink struct {
	restartStatusMu   sync.Mutex
	restartStatusHeld bool
	resumeOutput      *agent.ResumeOutput
	h                 *OutputHandler
	// agentID is THIS sink's agent id (a child id for a child sink).
	agentID string
	// root is the sink this one came from, and nil for a root sink. It is the
	// PROCESS identity that acceptTurnPublish compares: a child sink stands for
	// the same process as the root that produced it.
	root *agentOutputSink
	// rootAgentID is the ROOT main agent id that owns the registry; it equals
	// agentID for a root sink. A child sink shares its parent's rootAgentID so
	// every registry write (EnsureChildAgent, UpsertBackgroundTask, ...) lands
	// under the root and a child's own TodoWrite feeds agent_todos under the
	// child id (correct for the child tab).
	rootAgentID string
	// outputGeneration belongs to this physical root and is inherited by its children.
	outputGeneration int64
	agentProvider    leapmuxv1.AgentProvider
	plugin           agent.Provider
	// A native lifetime can replace the live tracker while its captured frames finish.
	spanTracker atomic.Pointer[SpanTracker]
	// childSinks caches ChildSink results by child agent id so repeated
	// PersistChild* / nested-spawn calls reuse the same child sink (and its
	// span tracker). Guarded by childMu.
	childMu    sync.Mutex
	childSinks map[string]*agentOutputSink
	// childLifetime is this child's cleanup authority. A write holds both the
	// root mutation lock and activity mutex. A reader holds either lock.
	childLifetime *childSinkLifetime
	// initialUserMessage retains this transcript's opening assignment until
	// its shared output queue completes the emptiness check and write.
	initialUserMessage agent.InitialUserMessage
	// progressClosed prevents a replaced process from caching a new child
	// publisher after closeProgressTree detached its old children.
	progressClosed bool
	// historicalActivity belongs only to this retired sink's captures.
	historicalActivity *agentActivity

	// sessionInfoMu guards lastSessionInfo against concurrent
	// BroadcastSessionInfo calls. Agent handlers may broadcast from
	// multiple goroutines (Pi fans out from many event handlers in
	// particular), so the dedup state needs synchronized access.
	//
	// Values are stored as their JSON-marshaled bytes (not the original
	// `any` value) so per-key dedup is a `bytes.Equal` instead of a
	// recursive `reflect.DeepEqual`. The wire encoding of these values
	// is JSON anyway, so the cached bytes line up exactly with what the
	// frontend would observe.
	sessionInfoMu   sync.Mutex
	usageMetaMu     sync.Mutex
	usageMetaLoaded bool
	usageTitle      string
	usageWorkingDir string
	lastSessionInfo map[string][]byte
	// The root mutation lock and sessionInfoMu both protect retirement writes.
	processOutputRetired atomic.Bool
	retired              atomic.Bool
	activeToolSpans      map[runningToolSpanKey]activeToolSpan
	progress             *generationProgressPublisher

	// catalogMu protects comparison identity and final catalog admission.
	// A nested no-op replaces the identity without storing another catalog value.
	// Provider samples, configured callbacks, logs, and transport run outside this mutex.
	catalogMu          sync.Mutex
	catalogComparison  *catalogComparisonIdentity
	sessionObservation *sessionObservationIdentity
	messageSessionMu   sync.RWMutex
	messageSession     *nativeSessionFact
	// turnEndMu keeps message publication before its completion event during concurrent replay.
	turnEndMu sync.Mutex
}

// --- Provider-service facets ---

func (s *agentOutputSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	content, owner, err := s.captureWrite(content, span)
	if err != nil {
		return err
	}
	todoEvent, err := s.h.prepareMessageTodo(s.agentID, s.agentProvider, content, span)
	if err != nil {
		return err
	}
	mutation := s.h.transcriptMutationMutex(s.rootAgentID)
	mutation.RLock()
	result, err := s.h.persistPreparedMessage(s.agentID, s.agentProvider, source, s.scopeMessage(content), span, s.currentSpanTracker(), todoEvent)
	if err == nil {
		if len(result.closedSpanIDs) > 0 && content.WriteReceipt.ClaimOutputCompletion() {
			for _, spanID := range result.closedSpanIDs {
				owner.dropOutputTail(spanID)
			}
		}
		s.applyPersistedToolSpans(&result)
	}
	mutation.RUnlock()
	s.finishSpanTransition(result)
	logTodoPersistenceFailure(s.agentID, span.SpanType, result.todoError)
	s.h.watcher.DrainAgentEvents(s.agentID)
	return err
}

// PersistTurnEnd stores the provider's turn-end envelope and publishes completion.
// Provider completion handlers call this method explicitly.
// Examples include:
//   - Claude type:"result".
//   - Codex turn/completed.
//   - The ACP prompt response.
//   - Pi agent_end.
//
// A native key permits only one completion event in its exact agent and session.
// BroadcastGitStatus runs in a goroutine, so database reads and git commands do not block the provider's stdout reader.
func (s *agentOutputSink) PersistTurnEnd(content agent.MessageContent, span agent.SpanInfo) error {
	return s.persistTurnEnd(content, span, true)
}

// PersistTurnEndUnpublished stores a turn-end divider row with
// LANDMARK_KIND_TURN_END and empty-completion validation, without emitting
// live turn-end activity effects (AgentEvent_TurnEnd, git-status broadcast,
// permission-check pruning, or running-tool pruning).
func (s *agentOutputSink) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	return s.persistTurnEnd(content, span, false)
}

func (s *agentOutputSink) persistTurnEnd(content agent.MessageContent, span agent.SpanInfo, publish bool) error {
	content.LandmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END
	if content.Completion == "" {
		slog.Error("turn end persisted with empty completion", "agent_id", s.agentID)
	}
	if !publish {
		return s.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span)
	}
	content, owner, err := s.captureWrite(content, span)
	if err != nil {
		return err
	}
	count, countKnown := s.plugin.TurnEndToolUses(agent.ResolveMessageContent(s.plugin, content))
	todoEvent, err := s.h.prepareMessageTodo(s.agentID, s.agentProvider, content, span)
	if err != nil {
		return err
	}
	mutation := s.h.transcriptMutationMutex(s.rootAgentID)
	mutation.RLock()
	s.turnEndMu.Lock()
	published := false
	wrote := false
	var result messagePersistenceResult
	defer func() {
		s.turnEndMu.Unlock()
		mutation.RUnlock()
		if !wrote {
			return
		}
		s.finishSpanTransition(result)
		logTodoPersistenceFailure(s.agentID, span.SpanType, result.todoError)
		s.h.watcher.DrainAgentEvents(s.agentID)
		// Counted like every other deferred refresh: Shutdown's
		// WaitActivityRefreshes joins it, so the broadcast's reads and
		// publishes land before the caller closes the database. A shutdown
		// that already began admits nothing, and the refused edge is lost
		// with the process.
		if published {
			if s.h.onAgentTurnEnd != nil {
				s.h.onAgentTurnEnd(s.agentID)
			}
			if finish := s.h.beginActivityRefresh(s.rootAgentID); finish != nil {
				go func() {
					defer finish()
					s.BroadcastGitStatus()
				}()
			}
		}
	}()
	if content.IdempotencyKey != "" {
		stored, err := s.h.queries.HasAgentTurnEnd(bgCtx(), db.HasAgentTurnEndParams{
			AgentID: s.agentID, AgentSessionID: content.AgentSessionID, IdempotencyKey: content.IdempotencyKey,
		})
		if err != nil {
			return fmt.Errorf("read native turn completion: %w", err)
		}
		if stored {
			return nil
		}
	}
	result, err = s.h.persistPreparedMessage(s.agentID, s.agentProvider, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span, s.currentSpanTracker(), todoEvent)
	if err != nil {
		return err
	}
	wrote = true
	if len(result.closedSpanIDs) > 0 && content.WriteReceipt.ClaimOutputCompletion() {
		for _, spanID := range result.closedSpanIDs {
			owner.dropOutputTail(spanID)
		}
	}
	s.applyPersistedToolSpans(&result)
	if content.IdempotencyKey != "" {
		rows, err := s.h.queries.ClaimAgentTurnEnd(bgCtx(), db.ClaimAgentTurnEndParams{
			AgentID: s.agentID, AgentSessionID: content.AgentSessionID, IdempotencyKey: content.IdempotencyKey,
		})
		if err != nil {
			return fmt.Errorf("claim native turn completion: %w", err)
		}
		if rows == 0 {
			return nil
		}
	}
	content.WriteReceipt.RecordStoredWrite(true)
	turnEndFact := semanticevents.AgentFactInput{TurnEnd: true}
	owner.activity.mu.Lock()
	if owner.currentLocked() {
		tracker := s.currentSpanTracker()
		s.sessionInfoMu.Lock()
		for key := range s.activeToolSpans {
			if !tracker.HasSpan(key.spanID) {
				delete(s.activeToolSpans, key)
			}
		}
		s.sessionInfoMu.Unlock()
		owner.activity.acceptTurnEndLocked(count, countKnown)
		s.h.watcher.RecordAgentFact(s.agentID, turnEndFact)
		published = true
	} else if _, stored := content.WriteReceipt.StoredMessageSequence(); (stored || content.IdempotencyKey != "") && s.h.watcher.recordAgentFact != nil {
		// The stored row or native claim proves a completion of the older turn.
		// Only the current scope can change live activity.
		s.h.watcher.recordAgentFact(s.agentID, turnEndFact)
	}
	owner.activity.mu.Unlock()
	return nil
}

// SetTurnState publishes the provider's own turn bookkeeping. Providers call
// it from the same site that mutates their private flag, so the two cannot
// drift.
//
// Both consumers are here, because one state answers both: the activity latch
// that a client renders, and the input queue that holds a message. The queue
// uses kind to offer steering only when the provider classifies the turn. The
// queue used to have a signal of its own. Only a queue dispatch raised it.
// Thus, the queue did not see a turn that the agent process started. The next
// user message then entered that turn instead of waiting behind it.
//
// The queue call does NOT depend on the latch's edge. The latch resets its
// record at every process boundary, and a reconciliation that the reset drops
// leaves the queue on a turn state the provider no longer reports. The queue
// answers idempotently instead, and reports its own change.
func (s *agentOutputSink) SetTurnState(state agent.TurnState, seq uint64) {
	// Both consumers are downstream of ONE ordering test, because both latch: a
	// stale value that reaches either one is never corrected by a later publish
	// of the same state. A child publishes through its own sink, so the test
	// keys on this sink's agent id but identifies the publisher by the ROOT
	// sink, which is what a launch adopts.
	mutation := s.h.transcriptMutationMutex(s.rootAgentID)
	mutation.Lock()
	if !s.registeredCurrent() || s.turnPublisherSink().processOutputRetired.Load() ||
		!s.h.acceptTurnPublish(s.agentID, s.rootAgentID, s.turnPublisher(), seq) {
		mutation.Unlock()
		return
	}
	change := s.h.recordTurnActive(s.agentID, s.rootAgentID, state)
	change.activity.mu.Lock()
	change.activity.turnSteerable = state.Steerable
	admission := &providerTurnAdmission{sink: s, activity: change.activity, scope: s.h.scopeLocked(change.activity, s.rootAgentID),
		publisher: s.turnPublisherSink(), session: s.currentMessageSessionFact(), sequence: seq, state: state}
	change.activity.mu.Unlock()
	mutation.Unlock()
	s.h.finishTurnActive(change)
	if eng := s.h.usage.Load(); eng != nil {
		var meta *usage.LiveAgentMeta
		if state.Active {
			m := s.resolveUsageAgentMeta(s.h.bgTaskCtx(), "")
			meta = &m
		}
		eng.OnTurnStateChanged(s.agentID, state.Active, meta)
	}
	if s.h.turnState != nil {
		s.h.turnState(s.agentID, admission)
	}
}

// RequeueDroppedInput queues the dropped steer as the reader's next input (see
// Service.requeueDroppedInput). It writes the row that states why the message
// appears again only when this call added the item, so a repeat of one drop
// writes nothing twice.
//
// The row and the queued message are written independently. The queue can
// deliver the message before this writes the row, so the row's words read
// correctly on either side of the message.
//
// A child sink refuses. The queue steers a subagent's input through
// ChildSteerer.SteerChildInput, which states no queue item, so no steer of a
// subagent can specify the item to take back.
func (s *agentOutputSink) RequeueDroppedInput(dropped agent.SteerRequest) error {
	if s.root != nil {
		return fmt.Errorf("requeue dropped input: a steer of subagent %s states no queue item", s.agentID)
	}
	if s.h.requeueDroppedInput == nil {
		return errors.New("requeue dropped input: no input queue is wired")
	}
	added, err := s.h.requeueDroppedInput(s.agentID, dropped)
	if err != nil {
		return err
	}
	if added {
		s.PersistLeapMuxNotification(map[string]any{
			contracts.NotificationFieldType: contracts.NotificationTypeInputRequeued,
		})
	}
	return nil
}

// ReportSteersEchoed writes the oldest steers at their provider echo.
func (s *agentOutputSink) ReportSteersEchoed(count int) {
	s.reportSteers(count, agent.SteerOutcomeEchoed)
}

// ReportSteersDropped requeues the oldest dropped steers without writing their rows.
func (s *agentOutputSink) ReportSteersDropped(count int) {
	s.reportSteers(count, agent.SteerOutcomeDropped)
}

// ReportSteersUncertain retains unproved deliveries without an automatic replay.
func (s *agentOutputSink) ReportSteersUncertain(count int) {
	s.reportSteers(count, agent.SteerOutcomeUncertain)
}

func (s *agentOutputSink) reportSteers(count int, outcome agent.SteerOutcome) {
	if err := s.CaptureSteerReport(count, outcome)(); err != nil {
		slog.Error("report steer outcome failed", "agent_id", s.agentID, "outcome", outcome, "count", count, "error", err)
	}
}

// CaptureSteerReport keeps the original process publisher while inputqueue
// snapshots live span lines inside its commit transaction.
// A native session replacement keeps the publisher. A new process must not resolve the old process's steers.
func (s *agentOutputSink) CaptureSteerReport(count int, outcome agent.SteerOutcome) func() error {
	if count <= 0 {
		return func() error { return nil }
	}
	if s.root != nil {
		slog.Debug("ignore child steer report", "agent_id", s.agentID, "outcome", outcome, "count", count)
		return func() error { return nil }
	}
	return func() error {
		if !s.registeredCurrent() {
			return nil
		}
		switch outcome {
		case agent.SteerOutcomeEchoed:
			if s.h.steersEchoed == nil {
				return errors.New("the steer echo has no queue callback")
			}
			return s.h.steersEchoed(s.agentID, count)
		case agent.SteerOutcomeDropped:
			if s.h.steersDropped == nil {
				return errors.New("the dropped steer has no queue callback")
			}
			return s.h.steersDropped(s.agentID, count)
		case agent.SteerOutcomeUncertain:
			if s.h.steersUncertain == nil {
				return errors.New("the uncertain steer has no queue callback")
			}
			return s.h.steersUncertain(s.agentID, count)
		default:
			return fmt.Errorf("invalid steer outcome: %d", outcome)
		}
	}
}

func (s *agentOutputSink) CaptureSteerResolution(resolution agent.SteerResolution) func() error {
	return func() error {
		if !s.registeredCurrent() {
			return nil
		}
		if s.h.resolveSteer == nil {
			return errors.New("the steer resolution has no queue callback")
		}
		matched, err := s.h.resolveSteer(s.agentID, resolution)
		if err == nil && matched && resolution.Outcome == agent.SteerOutcomeDropped {
			s.PersistLeapMuxNotification(map[string]any{
				contracts.NotificationFieldType: contracts.NotificationTypeInputRequeued,
			})
		}
		return err
	}
}

// turnPublisher identifies the PROCESS behind this sink. A child sink stands for
// the same process as the root it came from, so it reports the root.
func (s *agentOutputSink) turnPublisher() any { return s.turnPublisherSink() }

func (s *agentOutputSink) turnPublisherSink() *agentOutputSink {
	if s.root != nil {
		return s.root
	}
	return s
}

func (s *agentOutputSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	content = s.CaptureMessage(content, agent.SpanInfo{})
	if _, err := s.capturedOwner(content); err != nil {
		return false, err
	}
	mode := notificationModeForType(notificationTypeOf(content.Original), notificationThreaded)
	return s.h.writeNotification(s.agentID, s.agentProvider, s.plugin, source, content, mode)
}

func (s *agentOutputSink) currentSpanTracker() *SpanTracker {
	return s.spanTracker.Load()
}

func (s *agentOutputSink) deleteActiveToolSpans(spanIDs ...string) {
	if s == nil || len(spanIDs) == 0 {
		return
	}
	s.sessionInfoMu.Lock()
	if len(s.activeToolSpans) > 0 {
		for key := range s.activeToolSpans {
			if key.spanID != "" && slices.Contains(spanIDs, key.spanID) {
				delete(s.activeToolSpans, key)
			}
		}
	}
	s.sessionInfoMu.Unlock()
}

func (s *agentOutputSink) clearActiveToolSpans() {
	if s == nil {
		return
	}
	s.sessionInfoMu.Lock()
	clear(s.activeToolSpans)
	s.sessionInfoMu.Unlock()
}

func runningToolStartPayload(sessionID, spanID string, elapsedMs int64) map[string]any {
	return map[string]any{
		contracts.RunningToolFieldSpanId:         spanID,
		contracts.RunningToolFieldAgentSessionId: sessionID,
		contracts.RunningToolFieldElapsedMs:      max(int64(0), elapsedMs),
	}
}

func (s *agentOutputSink) now() time.Time {
	if s != nil && s.h != nil && s.h.outputClock != nil {
		return s.h.outputClock.Now()
	}
	return time.Now()
}

// recordRunningToolStarts records when live tool spans opened and returns
// initial elapsed_ms: 0 running_tool events to enqueue after lock release so
// connected browsers can anchor a local timer without client/Worker clock skew.
// Re-recording an already open span preserves its original start instant and
// emits nothing.
func (s *agentOutputSink) recordRunningToolStarts(sessionID string, spanIDs ...string) []*leapmuxv1.AgentEvent {
	if s == nil || len(spanIDs) == 0 {
		return nil
	}
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	if !s.registeredCurrent() || s.turnPublisherSink().processOutputRetired.Load() {
		return nil
	}
	var events []*leapmuxv1.AgentEvent
	for _, spanID := range spanIDs {
		if spanID == "" {
			continue
		}
		key := runningToolSpanKey{sessionID: sessionID, spanID: spanID}
		entry := s.activeToolSpans[key]
		if entry.hasStartedAt {
			continue
		}
		if s.activeToolSpans == nil {
			s.activeToolSpans = make(map[runningToolSpanKey]activeToolSpan)
		}
		entry.startedAt = s.now()
		entry.hasStartedAt = true
		s.activeToolSpans[key] = entry
		if s.h == nil || s.h.watcher == nil {
			continue
		}
		if event := sessionInfoEvent(s.agentID, map[string]any{
			contracts.SessionInfoKeyRunningTool: runningToolStartPayload(sessionID, spanID, 0),
		}); event != nil {
			events = append(events, event)
		}
	}
	return events
}

// applyPersistedToolSpans updates activeToolSpans while the caller still holds
// the transcript mutation read lock, preventing concurrent updateSessionID,
// SettleIdleStop, or process-exit retirement from racing with span recording.
func (s *agentOutputSink) applyPersistedToolSpans(result *messagePersistenceResult) {
	if s == nil || result == nil {
		return
	}
	s.deleteActiveToolSpans(result.closedSpanIDs...)
	result.startedEvents = s.recordRunningToolStarts(result.toolSessionID, result.startedToolIDs...)
}

func (s *agentOutputSink) rebindSpanTrackerLocked() bool {
	s.clearActiveToolSpans()
	hadActive := s.currentSpanTracker() != nil && s.currentSpanTracker().HasActiveSpans()
	kind := spanTrackerRoot
	if s.root != nil {
		kind = spanTrackerChild
	}
	s.spanTracker.Store(s.h.trackers.replace(s.agentID, kind))
	return s.root == nil && s.registeredCurrent() && hadActive
}

func (s *agentOutputSink) rebindSpanTracker() {
	if s.rebindSpanTrackerLocked() {
		s.h.publishSpanActivity(s.agentID, settleImmediate)
	}
}

func (s *agentOutputSink) finishSpanTransition(result messagePersistenceResult) {
	if s == nil {
		return
	}
	if s.h != nil && s.h.watcher != nil {
		for _, event := range result.startedEvents {
			s.h.watcher.EnqueueAgentEvent(s.agentID, event)
		}
	}
	if s.root == nil && s.registeredCurrent() {
		if result.spanCommit.BecameActive {
			s.h.publishSpanActivity(s.agentID, settleImmediate)
		} else if result.spanCommit.BecameEmpty {
			s.h.publishSpanActivity(s.agentID, settleHeld)
		}
	}
	// The user can look at a request that arrived before the row of its call. Its prompt changes with this row.
	if result.openedCallID != "" && s.h.onControlsChanged != nil && s.h.controls.showsRequestOf(s.agentID, result.openedCallID) {
		s.h.onControlsChanged(s.agentID, false)
	}
}

func (s *agentOutputSink) openSpanOnTracker(tracker *SpanTracker, spanID, parentSpanID string) {
	if tracker.OpenSpan(spanID, parentSpanID) && s.root == nil && s.registeredCurrent() {
		s.h.publishSpanActivity(s.agentID, settleImmediate)
	}
	if events := s.recordRunningToolStarts(s.currentMessageSessionID(), spanID); len(events) > 0 && s.h != nil && s.h.watcher != nil {
		for _, event := range events {
			s.h.watcher.EnqueueAgentEvent(s.agentID, event)
		}
		s.h.watcher.DrainAgentEvents(s.agentID)
	}
}

func (s *agentOutputSink) closeSpanOnTracker(tracker *SpanTracker, spanID string) {
	s.deleteActiveToolSpans(spanID)
	s.releaseSpanRailOnTracker(tracker, spanID)
}

func (s *agentOutputSink) releaseSpanRailOnTracker(tracker *SpanTracker, spanID string) {
	if tracker.CloseSpan(spanID) && s.root == nil && s.registeredCurrent() {
		s.h.publishSpanActivity(s.agentID, settleHeld)
	}
}

func (s *agentOutputSink) resetSpansOnTracker(tracker *SpanTracker) {
	s.clearActiveToolSpans()
	if tracker.Reset() && s.root == nil && s.registeredCurrent() {
		s.h.publishSpanActivity(s.agentID, settleImmediate)
	}
}

func (s *agentOutputSink) OpenSpan(spanID, parentSpanID string) {
	s.openSpanOnTracker(s.currentSpanTracker(), spanID, parentSpanID)
}

func (s *agentOutputSink) CloseSpan(spanID string) {
	// The call behind a closed span keeps no live tail. See PersistMessage for why
	// the drop sits on both events.
	s.progress.dropTail(spanID)
	s.closeSpanOnTracker(s.currentSpanTracker(), spanID)
}

func (s *agentOutputSink) ReleaseSpanRail(spanID string) {
	s.releaseSpanRailOnTracker(s.currentSpanTracker(), spanID)
}

func (s *agentOutputSink) ResetSpans() {
	s.resetSpansOnTracker(s.currentSpanTracker())
}

func (s *agentOutputSink) SetSpanType(spanID, spanType string) {
	s.currentSpanTracker().SetSpanType(spanID, spanType)
}

func (s *agentOutputSink) GetSpanType(spanID string) string {
	return s.currentSpanTracker().GetSpanType(spanID)
}

func (s *agentOutputSink) ReserveSpanColor(spanID, parentSpanID string) int32 {
	return s.currentSpanTracker().ReserveSpanColor(spanID, parentSpanID)
}

func (s *agentOutputSink) ReportProgress(update agent.ProgressUpdate) {
	s.progress.report(update)
}

func (s *agentOutputSink) PublishControlRequest(request agent.ControlRequest) error {
	if request.AgentSessionID == "" {
		request.AgentSessionID = s.currentMessageSessionID()
	}
	requestID := request.RequestID
	if requestID == "" {
		return fmt.Errorf("control request ID is empty")
	}
	if request.SourceSeq < 0 {
		return fmt.Errorf("control source sequence is negative")
	}
	if request.NativeTurnID != "" && request.AgentSessionID == "" {
		return errors.New("a native control turn requires an agent session")
	}
	var nativeInputIDs []string
	if len(request.NativeInputIDs) > 0 {
		if request.NonBlocking || request.AgentSessionID == "" {
			return errors.New("native control inputs require a stored blocking request with a session")
		}
		var err error
		nativeInputIDs, err = normalizeNativeControlInputIDs(request.NativeInputIDs)
		if err != nil {
			return err
		}
	}
	if !s.ownsControlPublisher() {
		return nil
	}
	call := s.h.callOfRequest(s.agentID, request.SpanID)
	if call != nil {
		request.SourceSeq = call.Row()
	}
	prompt := controlRequestPrompt(s.h.queries, s.plugin, s.agentID, request)
	plan, asksForPlan := agent.RequestedPlan(prompt, request)
	request.Plan = plan
	if asksForPlan {
		s.h.dropOtherPlan(s.agentID, plan)
	}
	automaticOption := ""
	if call != unknownCall {
		automaticOption = s.automaticOption(request, prompt)
	}
	source := nativeSessionSource{sink: s, publisher: s.turnPublisherSink()}
	source.session = s.currentMessageSessionFact()
	source.publisherSession = source.publisher.currentMessageSessionFact()
	var prior string
	for {
		err := s.publishControlFrom(source, request, call, nativeInputIDs, automaticOption, &prior)
		if !errors.Is(err, errControlLeaseBusy) {
			return err
		}
		release := source.lock()
		current := source.currentLocked()
		release()
		if !current {
			return nil
		}
	}
}

var errControlLeaseBusy = errors.New("the control publisher is changing")

// publishControlFrom stores and announces one request. call is the tool call that the request is about, or nil
// when no such call runs. automaticOption is the option that answers the request in place of the user, or ""
// for a request of the user. Such a request stays hidden.
func (s *agentOutputSink) publishControlFrom(source nativeSessionSource, request agent.ControlRequest, call *spantrack.Call, nativeInputIDs []string, automaticOption string, prior *string) error {
	requestID, payload := request.RequestID, request.Payload
	st, scope, release := s.h.lockControlMutation(s.agentID, s.rootAgentID)
	publication := controlPublication{}
	defer func() { s.finishControlPublication(st, publication, release) }()
	st.mu.Lock()
	// A stop suppresses the blocking requests of its scope: the process no longer
	// waits for them. A non-blocking request is a question that outlives the stop,
	// so a stop does not withdraw it.
	if scope.controlsStopped && !request.NonBlocking {
		st.mu.Unlock()
		return nil
	}
	previous, known := st.pendingControl[requestID]
	st.mu.Unlock()
	hidden := false
	if request.NonBlocking {
		currentAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
		if err != nil {
			return fmt.Errorf("read the question's current session: %w", err)
		}
		if currentAgent.AgentSessionID != request.AgentSessionID {
			return nil
		}
		if request.InstanceID != "" {
			answer, err := s.h.queries.GetControlResponseAnswer(bgCtx(), db.GetControlResponseAnswerParams{
				AgentID: s.agentID, RequestID: requestID, ClaimToken: request.InstanceID,
			})
			if err == nil && answer.State == storedStateCompleted {
				return nil
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("read the question's recorded answer: %w", err)
			}
		}
	}
	var storedClaimToken string
	var storedSourceSeq int64
	var storedSpanID string
	var storedSessionID string
	var isNewClaim bool
	if !request.NonBlocking {
		if !s.ownsControlPublisher() {
			return nil
		}
		// Keep (agentID, requestID) unique across both stores without deleting a
		// replacement publisher's live SQLite non-blocking row if ownership changes.
		existingSQL, err := s.h.queries.GetControlRequest(bgCtx(), db.GetControlRequestParams{AgentID: s.agentID, RequestID: requestID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read non-blocking control request before blocking publish: %w", err)
		}
		hasExistingSQL := err == nil
		if !s.ownsControlPublisher() {
			return nil
		}
		current, hasCurrent := s.h.controls.getBlocking(s.agentID, requestID)
		claimToken := request.InstanceID
		if err := validateControlInstanceReuse(claimToken, hasExistingSQL, existingSQL.ClaimToken, hasCurrent, current.InstanceID, current.Payload, current.AgentSessionID, payload, request.AgentSessionID); err != nil {
			return err
		}
		repeats := hasCurrent && (claimToken == "" || claimToken == current.InstanceID) && current.sameRequest(request, call)
		if repeats && current.answering {
			// The answer of LeapMux to this very request is on its way.
			return nil
		}
		var deletedSQL db.ControlRequest
		var deletedSQLRow bool
		if hasExistingSQL {
			deleted, delErr := s.h.queries.DeleteControlRequestInstance(bgCtx(), db.DeleteControlRequestInstanceParams{
				AgentID: s.agentID, RequestID: requestID, ClaimToken: existingSQL.ClaimToken,
			})
			if delErr != nil && !errors.Is(delErr, sql.ErrNoRows) {
				return fmt.Errorf("clear non-blocking control request before blocking publish: %w", delErr)
			}
			deletedSQL = deleted
			deletedSQLRow = delErr == nil
			if !s.ownsControlPublisher() {
				if deletedSQLRow {
					if restoreErr := s.restoreDeletedNonBlockingControl(deletedSQL); restoreErr != nil {
						return restoreErr
					}
				}
				return nil
			}
		}
		switch {
		case repeats && (request.InstanceID != "" || known && previous.claimToken == current.ClaimToken && previous.scope == scope):
			claimToken = current.ClaimToken
		case claimToken == "" || hasCurrent && claimToken == current.InstanceID:
			// The program can publish its own instance again for another call. An answer to the first prompt must not count.
			claimToken = id.Generate()
		}
		hidden = automaticOption != "" && (!hasCurrent || current.ClaimToken != claimToken) && s.h.controls.noteAnswered(s.agentID, requestID)
		stored := s.h.controls.upsertBlocking(blockingControlRecord{
			AgentID:        s.agentID,
			AgentSessionID: request.AgentSessionID,
			NativeTurnID:   request.NativeTurnID,
			NativeInputIDs: nativeInputIDs,
			RequestID:      requestID,
			Payload:        payload,
			InstanceID:     request.InstanceID,
			ClaimToken:     claimToken,
			Plan:           request.Plan,
			SourceSeq:      request.SourceSeq,
			SpanID:         request.SpanID,
			call:           call,
			CreatedAt:      nowMillis(),
			publisher:      s,
			hidden:         hidden,
			answering:      hidden,
		})
		if !s.ownsControlPublisher() {
			s.h.controls.deleteBlocking(s.agentID, requestID, stored.ClaimToken)
			if deletedSQLRow {
				if restoreErr := s.restoreDeletedNonBlockingControl(deletedSQL); restoreErr != nil {
					return restoreErr
				}
			}
			return nil
		}
		enqueueReplacedClaimCancellation(&publication, s.h, s.agentID, requestID, hasCurrent, current.ClaimToken, stored.ClaimToken)
		enqueueReplacedClaimCancellation(&publication, s.h, s.agentID, requestID, deletedSQLRow, deletedSQL.ClaimToken, stored.ClaimToken)
		// The user sees a request that LeapMux tried to answer for the first time here.
		isNewClaim = !hasCurrent || current.ClaimToken != stored.ClaimToken || current.hidden
		// A call that started after the look of PublishControlRequest did not find this request in the store.
		s.h.controls.beginCall(s.agentID, stored.SpanID, s.h.callOfRequest(s.agentID, stored.SpanID))
		if latest, found := s.h.controls.updateBlocking(s.agentID, requestID, stored.ClaimToken, func(record *blockingControlRecord) {
			if isNewClaim {
				record.lostRow = 0 // Nobody saw a prompt under this claim.
			}
			if record.call == unknownCall {
				// LeapMux wanted to answer for the first call. The request can be about the second one, so the user decides.
				record.hidden, record.answering, hidden = false, false, false
			}
		}); found {
			stored = latest
		}
		storedClaimToken = stored.ClaimToken
		storedSourceSeq = stored.sourceRow()
		storedSpanID = stored.SpanID
		storedSessionID = stored.AgentSessionID
		st.putControl(requestID, ownedControlRequest{claimToken: stored.ClaimToken, scope: scope}, hidden)
		publication.activityChanged = publication.activityChanged || known == hidden || known && previous.claimToken != stored.ClaimToken
	} else {
		// The database owns persisted non-blocking values. A non-blocking request
		// outlives its scope, so its claim reuse reads only the stored row.
		current, getErr := s.h.queries.GetControlRequest(bgCtx(), db.GetControlRequestParams{AgentID: s.agentID, RequestID: requestID})
		if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
			return fmt.Errorf("read the pending control request: %w", getErr)
		}
		hasCurrent := getErr == nil
		if !s.ownsControlPublisher() {
			return nil
		}
		claimToken := request.InstanceID
		existingBlocking, hasBlocking := s.h.controls.getBlocking(s.agentID, requestID)
		if err := validateControlInstanceReuse(claimToken, hasBlocking, existingBlocking.InstanceID, hasCurrent, current.ClaimToken, current.Payload, current.AgentSessionID, payload, request.AgentSessionID); err != nil {
			return err
		}
		if claimToken == "" {
			claimToken = id.Generate()
		}
		if hasCurrent && request.InstanceID == "" &&
			bytes.Equal(current.Payload, payload) && current.AgentSessionID == request.AgentSessionID {
			claimToken = current.ClaimToken
		}
		params := db.StoreControlRequestParams{
			AgentID:        s.agentID,
			AgentSessionID: request.AgentSessionID,
			RequestID:      requestID,
			Payload:        payload,
			ClaimToken:     claimToken,
			SourceSeq:      request.SourceSeq,
			SpanID:         request.SpanID,
		}
		var stored db.StoreControlRequestRow
		var err error
		if *prior != "" && (!hasCurrent || current.ClaimToken != *prior) {
			return nil
		}
		if hasCurrent {
			*prior = current.ClaimToken
			var committed bool
			stored, committed, err = s.storeRepeatedControl(source, params, *prior)
			if err == nil && !committed {
				return nil
			}
		} else {
			stored, err = s.h.queries.StoreControlRequest(bgCtx(), params)
		}
		if err != nil {
			return fmt.Errorf("store control request: %w", err)
		}
		if !hasCurrent && !s.ownsControlPublisher() {
			_, retireErr := s.h.queries.DeleteControlRequestInstance(bgCtx(), db.DeleteControlRequestInstanceParams{
				AgentID: s.agentID, RequestID: requestID, ClaimToken: stored.ClaimToken,
			})
			if retireErr != nil && !errors.Is(retireErr, sql.ErrNoRows) {
				return fmt.Errorf("retire the obsolete control instance: %w", retireErr)
			}
			return nil
		}
		enqueueReplacedClaimCancellation(&publication, s.h, s.agentID, requestID, hasCurrent, current.ClaimToken, stored.ClaimToken)
		// Only after the durable write commits and publisher ownership still holds,
		// drop any same-requestID blocking entry from memory to keep (agentID, requestID) unique.
		if removedBlocking, ok := s.h.controls.deleteBlocking(s.agentID, requestID, ""); ok {
			if removedBlocking.ClaimToken != "" && removedBlocking.ClaimToken != stored.ClaimToken {
				publication.enqueueCancellation(s.h, s.agentID, requestID, removedBlocking.ClaimToken)
			} else {
				publication.activityChanged = s.h.recordControlRequestsRemoved(s.agentID, s.rootAgentID, controlRequestInstance{
					RequestID: removedBlocking.RequestID, ClaimToken: removedBlocking.ClaimToken,
				}) || publication.activityChanged
			}
		}
		storedClaimToken = stored.ClaimToken
		storedSourceSeq = stored.SourceSeq
		storedSpanID = stored.SpanID
		storedSessionID = stored.AgentSessionID
		isNewClaim = !hasCurrent || current.ClaimToken != stored.ClaimToken
	}
	if hidden {
		publication.automatic = &automaticAnswer{agentID: s.agentID, requestID: requestID, claimToken: storedClaimToken, optionID: automaticOption}
		return nil
	}
	request.SourceSeq = storedSourceSeq
	request.SpanID = storedSpanID
	request.AgentSessionID = storedSessionID
	if request.NativeTurnID != "" || len(request.NativeInputIDs) > 0 {
		s.h.enqueueInputReplyChanged(s.agentID)
	}
	prepared, stateErr := buildAgentControlRequest(s.h, s.plugin, s.agentID, s.agentProvider, request, storedClaimToken)
	if stateErr != nil {
		publication.recordFailure("could not read the control response state", "agent_id", s.agentID, "request_id", requestID, "error", stateErr)
	}
	if isNewClaim {
		publication.requested = true
		s.h.watcher.RecordAgentFact(s.agentID, semanticevents.AgentFactInput{
			ControlRequest: prepared,
		})
	}
	return nil
}

func validateControlInstanceReuse(
	claimToken string,
	hasOtherStore bool,
	otherStoreClaim string,
	hasCurrent bool,
	currentClaim string,
	currentPayload []byte,
	currentSessionID string,
	payload []byte,
	sessionID string,
) error {
	if claimToken == "" {
		return nil
	}
	if hasOtherStore && otherStoreClaim == claimToken {
		return errors.New("the control request instance changed without a new instance ID")
	}
	if hasCurrent && currentClaim == claimToken &&
		(!bytes.Equal(currentPayload, payload) || currentSessionID != sessionID) {
		return errors.New("the control request instance changed without a new instance ID")
	}
	return nil
}

func enqueueReplacedClaimCancellation(
	publication *controlPublication,
	h *OutputHandler,
	agentID, requestID string,
	hasOld bool,
	oldClaim, newClaim string,
) {
	if hasOld && oldClaim != "" && oldClaim != newClaim {
		publication.enqueueCancellation(h, agentID, requestID, oldClaim)
	}
}

func (s *agentOutputSink) restoreDeletedNonBlockingControl(row db.ControlRequest) error {
	_, err := s.h.queries.StoreControlRequest(bgCtx(), db.StoreControlRequestParams{
		AgentID:        row.AgentID,
		AgentSessionID: row.AgentSessionID,
		RequestID:      row.RequestID,
		Payload:        row.Payload,
		ClaimToken:     row.ClaimToken,
		SourceSeq:      row.SourceSeq,
		SpanID:         row.SpanID,
	})
	if err != nil {
		return fmt.Errorf("restore non-blocking control request after ownership loss: %w", err)
	}
	return nil
}

func (s *agentOutputSink) CancelControlRequest(requestID string) {
	s.cancelControlRequest(requestID, "")
}

// CancelControlRequestInstance cannot cancel a replacement with the same request ID.
func (s *agentOutputSink) CancelControlRequestInstance(requestID, instanceID string) {
	if instanceID == "" {
		return
	}
	s.cancelControlRequest(requestID, instanceID)
}

func (s *agentOutputSink) cancelControlRequest(requestID, instanceID string) {
	if !s.ownsControlPublisher() {
		return
	}
	st, _, release := s.h.lockControlMutation(s.agentID, s.rootAgentID)
	publication := controlPublication{}
	defer func() { s.finishControlPublication(st, publication, release) }()
	if !s.ownsControlPublisher() {
		return
	}
	if removed, ok := s.h.controls.deleteBlockingInstance(s.agentID, requestID, instanceID); ok {
		publication.enqueueCancellation(s.h, s.agentID, removed.RequestID, removed.ClaimToken)
		return
	}
	var request db.ControlRequest
	var err error
	if instanceID == "" {
		request, err = s.h.queries.CancelControlRequest(bgCtx(), db.CancelControlRequestParams{AgentID: s.agentID, RequestID: requestID})
	} else {
		request, err = s.h.queries.DeleteControlRequestInstance(bgCtx(), db.DeleteControlRequestInstanceParams{AgentID: s.agentID, RequestID: requestID, ClaimToken: instanceID})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return
	}
	if err != nil {
		publication.recordFailure("cancel control request", "agent_id", s.agentID, "request_id", requestID, "error", err)
		return
	}
	publication.enqueueCancellation(s.h, s.agentID, request.RequestID, request.ClaimToken)
}

// MessageSessionID is the session this sink stamps on the rows it writes.
func (s *agentOutputSink) MessageSessionID() string {
	return s.currentMessageSessionID()
}

func (s *agentOutputSink) UpdateSessionID(sessionID string) {
	_ = s.updateSessionID(sessionID, updateNativeSession)
}

func (s *agentOutputSink) NoteEarlierCompaction() {
	ctx := bgCtx()
	present, err := s.h.queries.GetPresentMemorySession(ctx, s.agentID)
	if err == nil {
		err = s.h.forgetMemoryBlocks(ctx, s.h.queries, s.agentID, present.AgentSessionID, s.agentProvider)
	}
	if err != nil {
		slog.Error("cannot record an earlier compaction; the agent can lack a part of the shared memory", "agent_id", s.agentID, "error", err)
	}
}

func (s *agentOutputSink) NoteMemoryBlocksLost() {
	ctx := bgCtx()
	present, err := s.h.queries.GetPresentMemorySession(ctx, s.agentID)
	if err == nil {
		err = s.h.queries.DoubtMemoryBlocks(ctx, db.DoubtMemoryBlocksParams{AgentID: s.agentID, AgentSessionID: present.AgentSessionID})
	}
	if err != nil {
		slog.Error("cannot record that a session lost the shared memory; the agent can lack a part of it", "agent_id", s.agentID, "error", err)
	}
}

func (s *agentOutputSink) NoteUntrustedFolder(path string, configuration []string) {
	if s.h.untrustedFolder != nil {
		s.h.untrustedFolder(s.agentID, s.agentProvider, path, configuration)
	}
}

func (s *agentOutputSink) UpdateSessionHandle(handle string) {
	if handle == "" {
		return
	}
	mutation := s.h.transcriptMutationMutex(s.rootAgentID)
	mutation.Lock()
	var failureMessage string
	var failure error
	var broadcast bool
	defer func() {
		mutation.Unlock()
		if failure != nil {
			slog.Error(failureMessage, "agent_id", s.agentID, "error", failure)
			return
		}
		if broadcast && s.h.onAgentStateChanged != nil {
			s.h.onAgentStateChanged(s.agentID)
		}
	}()
	if !s.registeredCurrent() || s.agentID == s.rootAgentID && s.processOutputRetired.Load() {
		return
	}
	existingAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
	if err != nil {
		failureMessage, failure = "failed to fetch agent for session handle comparison", err
		return
	}
	if existingAgent.ResumeHandle == handle {
		return
	}
	if err := s.storeSessionHandle(s.h.queries, handle); err != nil {
		failureMessage, failure = "failed to store agent session handle", err
		return
	}
	broadcast = true
}

func (s *agentOutputSink) AdoptNativeSession(sessionID string) {
	_ = s.updateSessionID(sessionID, adoptNativeSession)
}

func (s *agentOutputSink) BindChildSessionID(sessionID string) error {
	if sessionID == "" || s.agentID == s.rootAgentID {
		return agent.ErrChildIdentityRefused
	}
	return s.updateSessionID(sessionID, bindInitialChildSession)
}

type nativeSessionUpdate uint8

const (
	updateNativeSession nativeSessionUpdate = iota
	adoptNativeSession
	bindInitialChildSession
)

func (s *agentOutputSink) updateSessionID(sessionID string, update nativeSessionUpdate) error {
	bindChild := update == bindInitialChildSession
	newLifetime := update == adoptNativeSession
	mutation := s.h.transcriptMutationMutex(s.rootAgentID)
	mutation.Lock()
	var failureMessage string
	var failure error
	var sessionChanged bool
	var liveCleared bool
	defer func() {
		mutation.Unlock()
		if liveCleared {
			// Transport work drains after the mutation and activity locks are
			// released, so a slow watcher cannot stall the replacement.
			s.h.watcher.DrainAgentEvents(s.agentID)
		}
		if failure != nil {
			slog.Error(failureMessage, "agent_id", s.agentID, "error", failure)
			return
		}
		if sessionChanged {
			slog.Info("agent session ID updated", "agent_id", s.agentID, "session_id", sessionID)
			// The questions of the previous session belong to the Codex thread
			// that just went away. This runs after the transcript mutex release,
			// so the control mutation is never taken under it.
			s.h.RetireNonBlockingControlRequestsOutsideSession(s.agentID, sessionID)
		}
	}()
	if !s.registeredCurrent() || s.agentID == s.rootAgentID && s.processOutputRetired.Load() {
		if bindChild {
			return agent.ErrChildIdentityRefused
		}
		return nil
	}
	if bindChild {
		var err error
		sessionChanged, err = s.bindChildSessionLocked(sessionID)
		if err != nil {
			return err
		}
	}
	activity := s.h.activityFor(s.agentID, s.rootAgentID)
	activity.mu.Lock()
	s.messageSessionMu.Lock()
	previousSessionID := ""
	if s.messageSession != nil {
		previousSessionID = s.messageSession.id
	}
	nativeSessionChanged := newLifetime || s.messageSession == nil || previousSessionID != sessionID
	if nativeSessionChanged {
		s.messageSession = newNativeSessionFact(sessionID)
		if !bindChild && (newLifetime || previousSessionID != "") {
			s.rebindSpanTracker()
		}
	}
	s.messageSessionMu.Unlock()
	activity.mu.Unlock()
	s.sessionInfoMu.Lock()
	if nativeSessionChanged {
		delete(s.lastSessionInfo, contracts.SessionInfoKeyContextUsage)
		delete(s.lastSessionInfo, contracts.SessionInfoKeyTotalCostUsd)
		// A native session replacement ends the previous model retry, even
		// when both lifetimes use the same native ID.
		liveCleared = s.h.invalidateCachedLiveSessionInfoLocked(s, contracts.SessionInfoKeyModelAPIRetry)
	}
	for key := range s.activeToolSpans {
		if newLifetime || key.sessionID != sessionID {
			delete(s.activeToolSpans, key)
		}
	}
	s.sessionInfoMu.Unlock()
	if bindChild {
		return nil
	}
	existingAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
	if err != nil {
		failureMessage, failure = "failed to fetch agent for session ID comparison", err
		return err
	}

	if existingAgent.AgentSessionID != sessionID {
		if err := s.storeSessionIdentity(s.h.queries, sessionID); err != nil {
			failureMessage, failure = "failed to store agent session ID", err
			return err
		}

		sessionChanged = true
	}
	return nil
}

// bindChildSessionLocked stores the session before the sink uses it for new writes.
// The caller holds the transcript mutation mutex.
func (s *agentOutputSink) bindChildSessionLocked(sessionID string) (bool, error) {
	child, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
	if err != nil {
		return false, err
	}
	if !child.ParentAgentID.Valid || child.ClosedAt.Valid ||
		child.AgentSessionID != "" && child.AgentSessionID != sessionID {
		return false, agent.ErrChildIdentityRefused
	}
	if child.AgentSessionID == sessionID {
		return false, nil
	}
	changed, err := s.h.queries.BindChildSessionID(bgCtx(), db.BindChildSessionIDParams{
		ID: s.agentID, AgentSessionID: sessionID,
	})
	if err != nil {
		return false, err
	}
	if changed != 1 {
		return false, agent.ErrChildIdentityRefused
	}
	return true, nil
}

func (s *agentOutputSink) UpdatePermissionMode(mode string) {
	source := nativeSessionSource{sink: s, publisher: s.turnPublisherSink()}
	release := source.lock()
	source.session = s.currentMessageSessionFact()
	source.publisherSession = source.publisher.currentMessageSessionFact()
	current := source.currentPermissionPublisherLocked()
	release()
	if !current {
		return
	}

	dbAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
	if err != nil {
		slog.Warn("failed to read the agent for a permission mode update", "agent_id", s.agentID, "error", err)
		return
	}
	oldMode := parseOptions(dbAgent.Options)[agent.OptionIDPermissionMode]
	release = source.lock()
	if !source.currentPermissionPublisherLocked() {
		release()
		return
	}
	// Merge only the permission mode. A concurrent settings write can confirm
	// this mode first, so even a no-op comparison returns the confirmed options.
	settled, err := s.casPersistOptions(dbAgent.Options, map[string]string{agent.OptionIDPermissionMode: mode})
	release()
	settled.report(s.agentID)
	if err != nil {
		slog.Warn("failed to persist permission mode", "agent_id", s.agentID, "error", err)
	} else {
		dbAgent.Options = settled.options
	}

	sc := s.buildStatusChange(dbAgent, leapmuxv1.AgentStatus_AGENT_STATUS_ACTIVE, dbAgent.AgentSessionID)
	optChanged := newAgentOptionGroupsChanged(s.h.agents, &dbAgent, sc.GetOptionGroups())
	release = source.lock()
	if !source.currentPermissionPublisherLocked() {
		release()
		return
	}
	s.enqueueProviderStatus(&leapmuxv1.AgentEvent{
		AgentId: s.agentID,
		Event:   &leapmuxv1.AgentEvent_OptionGroupsChanged{OptionGroupsChanged: optChanged},
	}, semanticevents.AgentFactInput{
		Status: &semanticevents.AgentStatusFact{Status: sc.GetStatus()},
	})
	release()
	s.h.watcher.DrainAgentEvents(s.agentID)
	if s.h.onAgentStateChanged != nil {
		s.h.onAgentStateChanged(s.agentID)
	}
	s.NotifyPermissionModeChanged(oldMode, mode)
}

// NotifyPermissionModeChanged emits the chat-view settings_changed notification for
// a permission-mode transition, without persisting the mode or broadcasting a
// StatusChange. A no-op when oldMode is empty (unknown prior value) or unchanged.
//
// Display labels are resolved here at the emit site -- exactly as the RPC-driven
// buildSettingsChanges path does -- so the notification is self-describing. The
// server-initiated mode change (an ACP config_option_update routed through
// UpdatePermissionMode) would otherwise carry only raw ids and depend entirely on the
// frontend settings-label cache being primed, rendering an opaque mode id (e.g. a
// Copilot session-mode URL) on a cache miss.
func (s *agentOutputSink) NotifyPermissionModeChanged(oldMode, newMode string) {
	if oldMode == "" || oldMode == newMode {
		return
	}
	// On a successful row fetch, resolve labels through the shared typed builder
	// (optionGroupChangeEntry) so the {old,new,old_label,new_label,label} keys are spelled in exactly
	// one place -- a misspelled key is a compile error, not a silently-absent UI field -- the same
	// goal the RPC-driven buildSettingsChanges path already relies on. On a fetch failure, fall back
	// to the bare {old,new} ids (no label keys), so the frontend resolves labels from its cache
	// rather than rendering blank for an explicit empty-string label (it honors an explicit "" over
	// the cache; see notificationRenderers). optionChangeEntry cannot supply that shape, because
	// its five fields carry no `omitempty` and an empty label is not the same answer as an absent
	// one.
	//
	// The fallback therefore spells two of the five keys again. It takes them from the contract,
	// and TestOptionChangeEntryTagsComeFromTheContract pins the builder's struct tags to the same
	// constants -- a Go struct tag cannot hold one, so a test is what keeps the two copies from
	// drifting apart.
	var change any = map[string]string{contracts.NotificationFieldOld: oldMode, contracts.NotificationFieldNew: newMode}
	if dbAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID); err == nil {
		groups := optionGroupsView(s.h.agents, &dbAgent, nil)
		change = optionGroupChangeEntry(oldMode, newMode,
			func(v string) string { return optionLabelInGroups(groups, agent.OptionIDPermissionMode, v) },
			optionGroupLabelInGroups(groups, agent.OptionIDPermissionMode))
	}
	s.PersistLeapMuxNotification(map[string]any{
		contracts.NotificationFieldType: contracts.NotificationTypeSettingsChanged,
		contracts.NotificationFieldChanges: map[string]any{
			agent.OptionIDPermissionMode: change,
		},
	})
}

// currentSettingsSource reads the source identity while rootSinkMu stays locked.
func (s *agentOutputSink) currentSettingsSource() bool {
	current, registered := s.h.rootSinks.Load(s.rootAgentID)
	return registered && current == s.turnPublisherSink()
}

func (s *agentOutputSink) isCurrentSettingsSource() bool {
	s.h.rootSinkMu.RLock()
	defer s.h.rootSinkMu.RUnlock()
	return s.currentSettingsSource()
}

// casPersistOptions persists a settings refresh for this sink's agent via the shared
// compare-and-swap helper. See casPersistAgentOptions for the contract.
func (s *agentOutputSink) casPersistOptions(expected string, refresh map[string]string) (optionsCASResult, error) {
	return casPersistAgentOptions(bgCtx(), s.h.queries, s.agentID, expected, refresh)
}

// BroadcastGitStatus emits a partial AgentStatusChange that carries only a
// freshly-computed git status; the AgentEvent envelope carries the agent id.
// Auto-fired by PersistTurnEnd so the working-tree view stays in sync without
// provider involvement; providers do not call this directly.
//
// The frontend's statusChange handler treats events whose Status is
// UNSPECIFIED as partial updates and applies only the populated fields,
// so this avoids re-shipping the full catalog/settings payload that
// BroadcastStatusActive carries. It also leaves queued_input_dispatch
// UNSPECIFIED, which the frontend reads as "no update".
func (s *agentOutputSink) BroadcastGitStatus() {
	dbAgent, err := s.h.queries.GetAgentByID(bgCtx(), s.agentID)
	if err != nil {
		slog.Error("failed to fetch agent for git status broadcast",
			"agent_id", s.agentID, "error", err)
		return
	}
	if s.h.onGitRefresh != nil && dbAgent.WorkingDir != "" {
		s.h.onGitRefresh(dbAgent.WorkingDir)
	}
}

// dedupExemptSessionInfoKeys identifies updates that always broadcast.
// The browser removes tool progress when its result arrives. A repeated update must restore it.
// Active permission checks use a separate cache for replay, without suppressing live updates.
var dedupExemptSessionInfoKeys = map[string]struct{}{
	contracts.SessionInfoKeyRunningTool: {},
}

// processExitSessionInfoKeys are cached live values cleared on process exit.
var processExitSessionInfoKeys = []string{
	contracts.SessionInfoKeyCompaction,
	contracts.SessionInfoKeyModelAPIRetry,
}

// invalidateCachedLiveSessionInfoLocked replaces a cached live value with its
// explicit null and enqueues the authoritative clear under the same admission,
// so a browser that missed the live broadcast still learns the state ended.
// The caller holds sessionInfoMu. It reports whether a live value was active.
func (h *OutputHandler) invalidateCachedLiveSessionInfoLocked(sink *agentOutputSink, key string) bool {
	raw, found := sink.lastSessionInfo[key]
	if !found || string(raw) == "null" {
		return false
	}
	sink.lastSessionInfo[key] = []byte("null")
	h.watcher.EnqueueAgentEvent(sink.agentID, sessionInfoEvent(sink.agentID, map[string]any{key: nil}))
	return true
}

// BroadcastSessionInfo emits an ephemeral agent_session_info update,
// but only for keys whose values changed since the previous broadcast.
// Agent handlers commonly re-emit identical payloads (Pi especially,
// since it fans out from many event handlers, but Claude/Codex/ACP also
// repeat usage and rate-limit values across successive turns); shipping
// unchanged keys wakes reactive frontend consumers for nothing. When
// every key is equal to the cached value, the broadcast is dropped
// entirely.
//
// Equality is per-key on the JSON-marshaled bytes of each value: scalars
// short-circuit to a tiny `bytes.Equal`, and nested maps (contextUsage,
// rateLimits) compare as their canonical JSON encoding (Go marshals map
// keys in sorted order). Any change inside a nested map ships the whole
// sub-map, which matches the frontend store's per-key merge semantics
// in agentSession.store.ts. A marshal failure skips the broadcast.
func (s *agentOutputSink) BroadcastSessionInfo(info map[string]any) {
	var retrySource nativeSessionSource
	if _, hasRetry := info[contracts.SessionInfoKeyModelAPIRetry]; hasRetry {
		publisher := s.turnPublisherSink()
		retrySource = nativeSessionSource{
			sink: s, publisher: publisher, session: s.currentMessageSessionFact(),
			publisherSession: publisher.currentMessageSessionFact(),
		}
	}
	prepared, err := prepareSessionInfo(info)
	if err != nil {
		slog.Warn("marshal agent session info", "agent_id", s.agentID, "error", err)
		return
	}
	var enqueued bool
	if retrySource.sink != nil {
		release := retrySource.lock()
		if !retrySource.currentLocked() {
			delete(prepared, contracts.SessionInfoKeyModelAPIRetry)
		}
		enqueued = s.enqueuePreparedSessionInfo(prepared)
		release()
	} else {
		enqueued = s.enqueuePreparedSessionInfo(prepared)
	}
	if enqueued {
		s.h.watcher.DrainAgentEvents(s.agentID)
		s.notifyCompactionEnd(info)
		s.notifyContextUsage(info)
	}
}

// notifyContextUsage gives the usage engine a new reading of the context when info, which the sink just published,
// states a value that the reading depends on. The token count and the threshold of the automatic compaction arrive in
// separate updates, so this reads both from the cached session info.
func (s *agentOutputSink) notifyContextUsage(info map[string]any) {
	_, statesUsage := info[contracts.SessionInfoKeyContextUsage]
	_, statesAutoCompact := info[contracts.SessionInfoKeyAutoCompact]
	if !statesUsage && !statesAutoCompact {
		return
	}
	eng := s.h.usage.Load()
	if eng == nil {
		return
	}
	s.sessionInfoMu.Lock()
	contextUsage := s.lastSessionInfo[contracts.SessionInfoKeyContextUsage]
	autoCompact := s.lastSessionInfo[contracts.SessionInfoKeyAutoCompact]
	s.sessionInfoMu.Unlock()
	if reading, ok := extractContextUsage(contextUsage, autoCompact); ok {
		m := s.resolveUsageAgentMeta(s.h.bgTaskCtx(), "")
		eng.OnContextUsage(s.agentID, reading, &m)
	}
}

// CompactionRuns reports whether the provider states a compaction of the agent's
// context that runs now. The cached session info is the one record of that fact:
// each provider publishes it there, whatever started the compaction, and the
// chat draws its running indicator from the same value. An exit of the process
// clears it.
//
// It takes only the mutex of the session-info cache, so a caller can hold the
// lock of the input queue.
func (h *OutputHandler) CompactionRuns(agentID string) bool {
	sink := h.sinkForAgent(agentID)
	return sink != nil && sink.compactionRuns()
}

func (s *agentOutputSink) compactionRuns() bool {
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	value, found := s.lastSessionInfo[contracts.SessionInfoKeyCompaction]
	return found && string(value) != "null"
}

// notifyCompactionEnd tells the input queue when info, which the sink just
// published, ended a compaction of a root agent. A subagent takes no
// preemption, so nothing waits for its compaction. Call it with no lock of the
// sink held, because the queue takes its own lock.
func (s *agentOutputSink) notifyCompactionEnd(info map[string]any) {
	if _, stated := info[contracts.SessionInfoKeyCompaction]; !stated || s.root != nil || s.h.compactionEnded == nil || s.compactionRuns() {
		return
	}
	s.h.compactionEnded(s.agentID)
}

// PublishInputProcessState refreshes the feeding process's input metadata.
func (s *agentOutputSink) PublishInputProcessState() {
	if !s.registeredCurrent() || s.h.inputProcessState == nil {
		return
	}
	// Carry only the root identity, and hold no source lock across the
	// callback. It reads the current process if replacement overtook this call.
	s.h.inputProcessState(s.rootAgentID)
}

type commandQueueRefreshState struct {
	mu      sync.Mutex
	running bool
	pending bool
}

// NotifyCommandsChanged updates the lock-free steerable-command snapshot,
// publishes AgentCommandsRevisionLevel, and schedules a coalesced async
// InputQueue.RefreshSnapshot without blocking the provider's reader goroutine.
func (s *agentOutputSink) NotifyCommandsChanged(commands []agent.CommandEntry) {
	if s.root != nil || s.retired.Load() || !s.registeredCurrent() {
		return
	}
	cloned := agent.CloneCommands(commands)
	if s.h.onCommandsChanged != nil {
		s.h.onCommandsChanged(s.rootAgentID, s.agentProvider, cloned)
	}
	s.h.scheduleCommandQueueRefresh(s.rootAgentID)
}

func (h *OutputHandler) scheduleCommandQueueRefresh(rootAgentID string) {
	if h.inputProcessState == nil {
		return
	}
	raw, _ := h.commandQueueRefreshes.LoadOrStore(rootAgentID, &commandQueueRefreshState{})
	state := raw.(*commandQueueRefreshState)
	state.mu.Lock()
	if state.running {
		state.pending = true
		state.mu.Unlock()
		return
	}
	finish := h.beginActivityRefresh(rootAgentID)
	if finish == nil {
		state.mu.Unlock()
		return
	}
	state.running = true
	state.mu.Unlock()
	go func() {
		defer finish()
		for {
			if !h.shuttingDown.Load() {
				h.inputProcessState(rootAgentID)
			}
			state.mu.Lock()
			if !state.pending || h.shuttingDown.Load() {
				state.running = false
				state.pending = false
				state.mu.Unlock()
				return
			}
			state.pending = false
			state.mu.Unlock()
		}
	}()
}

type runningToolSpanKey struct {
	sessionID string
	spanID    string
}

type activeToolSpan struct {
	startedAt       time.Time
	hasStartedAt    bool
	permissionCheck json.RawMessage
}

// cachePermissionCheckLocked retains active checks only. The caller holds sessionInfoMu.
func (s *agentOutputSink) cachePermissionCheckLocked(value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(encoded, &fields) != nil {
		return
	}
	var key runningToolSpanKey
	if json.Unmarshal(fields[contracts.RunningToolFieldSpanId], &key.spanID) != nil || key.spanID == "" {
		return
	}
	if session, present := fields[contracts.RunningToolFieldAgentSessionId]; present {
		if json.Unmarshal(session, &key.sessionID) != nil {
			return
		}
	}
	switch string(fields[contracts.RunningToolFieldPermissionCheck]) {
	case "true":
		if s.activeToolSpans == nil {
			s.activeToolSpans = make(map[runningToolSpanKey]activeToolSpan)
		}
		entry := s.activeToolSpans[key]
		entry.permissionCheck = encoded
		s.activeToolSpans[key] = entry
	case "null":
		entry, ok := s.activeToolSpans[key]
		if !ok {
			return
		}
		entry.permissionCheck = nil
		if !entry.hasStartedAt {
			delete(s.activeToolSpans, key)
		} else {
			s.activeToolSpans[key] = entry
		}
	}
}

func (s *agentOutputSink) sortedActiveToolSpanKeysLocked() []runningToolSpanKey {
	keys := make([]runningToolSpanKey, 0, len(s.activeToolSpans))
	for key := range s.activeToolSpans {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b runningToolSpanKey) int {
		return cmp.Or(cmp.Compare(a.sessionID, b.sessionID), cmp.Compare(a.spanID, b.spanID))
	})
	return keys
}

// permissionCheckSnapshots returns active checks in session and span order.
func (s *agentOutputSink) permissionCheckSnapshots() []json.RawMessage {
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	if len(s.activeToolSpans) == 0 {
		return nil
	}
	var checks []json.RawMessage
	for _, key := range s.sortedActiveToolSpanKeysLocked() {
		if check := s.activeToolSpans[key].permissionCheck; len(check) > 0 {
			checks = append(checks, check)
		}
	}
	return checks
}

// runningToolSnapshots returns active running-tool elapsed_ms payloads in
// deterministic (sessionID, spanID) order for reconnect replay.
func (s *agentOutputSink) runningToolSnapshots() []map[string]any {
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	if s.processOutputRetired.Load() || len(s.activeToolSpans) == 0 {
		return nil
	}
	now := s.now()
	var snapshots []map[string]any
	for _, key := range s.sortedActiveToolSpanKeysLocked() {
		entry := s.activeToolSpans[key]
		if !entry.hasStartedAt {
			continue
		}
		elapsedMs := now.Sub(entry.startedAt).Milliseconds()
		snapshots = append(snapshots, runningToolStartPayload(key.sessionID, key.spanID, elapsedMs))
	}
	return snapshots
}

// snapshotRunningTool returns the single running_tool object for
// SessionInfoSnapshot. An active permission_check wins over plain running
// tools and includes elapsed_ms when that same span has a live start instant.
func (s *agentOutputSink) snapshotRunningTool() any {
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	if len(s.activeToolSpans) == 0 {
		return nil
	}
	retired := s.processOutputRetired.Load()
	var (
		hasCheck   bool
		checkEntry activeToolSpan
		hasRunning bool
		runKey     runningToolSpanKey
		runEntry   activeToolSpan
	)
	for _, key := range s.sortedActiveToolSpanKeysLocked() {
		entry := s.activeToolSpans[key]
		if len(entry.permissionCheck) > 0 {
			hasCheck, checkEntry = true, entry
		}
		if !retired && entry.hasStartedAt {
			hasRunning, runKey, runEntry = true, key, entry
		}
	}
	if hasCheck {
		if !retired && checkEntry.hasStartedAt {
			var merged map[string]any
			if json.Unmarshal(checkEntry.permissionCheck, &merged) == nil && merged != nil {
				merged[contracts.RunningToolFieldElapsedMs] = max(int64(0), s.now().Sub(checkEntry.startedAt).Milliseconds())
				return merged
			}
		}
		return checkEntry.permissionCheck
	}
	if hasRunning {
		return runningToolStartPayload(runKey.sessionID, runKey.spanID, s.now().Sub(runEntry.startedAt).Milliseconds())
	}
	return nil
}

// sessionInfoSnapshot returns the last value this sink broadcast for every
// CACHED key, as the JSON bytes it shipped. json.RawMessage re-marshals those
// bytes unchanged, so the replayed frame carries the exact encoding the live
// one did.
//
// A dedup-exempt key is absent by construction. The separate progress
// publisher supplies active counter snapshots during replay.
func (s *agentOutputSink) sessionInfoSnapshot() map[string]any {
	s.sessionInfoMu.Lock()
	defer s.sessionInfoMu.Unlock()
	if len(s.lastSessionInfo) == 0 {
		return nil
	}
	info := make(map[string]any, len(s.lastSessionInfo))
	for key, encoded := range s.lastSessionInfo {
		info[key] = json.RawMessage(encoded)
	}
	return info
}

// PersistWorkerNotification preserves a captured owner and the worker envelope's reduction mode.
func (s *agentOutputSink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	content = s.CaptureMessage(content, agent.SpanInfo{})
	if _, err := s.capturedOwner(content); err != nil {
		return false, err
	}
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(content.Original, &envelope); err != nil {
		return false, err
	}
	mode := notificationModeForType(envelope.Type, notificationThreaded)
	return s.h.writeNotification(s.agentID, s.agentProvider, s.plugin, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, content, mode)
}

func (s *agentOutputSink) PersistLeapMuxNotification(content map[string]any) {
	s.h.persistLeapMuxNotification(s.agentID, s.agentProvider, content, s)
}

func (s *agentOutputSink) PersistSubagentReport(write agent.SubagentReportWrite) (bool, error) {
	if write.RowKey != "" {
		item, found, err := s.lookupBackgroundTask(write.RowKey)
		if err != nil {
			return false, err
		}
		if found {
			write.ReportID = agent.ScopeSubagentReportID(write.ReportID, item.ReviveCount)
		}
		write.RowKey = ""
	}
	captured, present, err := agent.CaptureSubagentReport(s, write)
	if err != nil || !present {
		return false, err
	}
	return captured.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX)
}

func (s *agentOutputSink) PersistChildSubagentReport(write agent.ChildSubagentReportWrite) (bool, error) {
	// The COMPLETE native key, never a trimmed one: trimming maps two provider
	// identities onto one string, and the report then lands on a different
	// child than the one the provider named. lookupBackgroundTask normalizes
	// the full key, so a spaced native key finds the row its spaced key opened.
	if write.RowKey == "" {
		return false, fmt.Errorf("child subagent report has no row key")
	}
	item, found, err := s.lookupBackgroundTask(write.RowKey)
	if err != nil {
		return false, err
	}
	if !found || item.ChildAgentID == "" {
		return false, fmt.Errorf("subagent report child for row %q is unavailable", write.RowKey)
	}
	childSink := s.ChildSink(item.ChildAgentID)
	if childSink == nil {
		return false, fmt.Errorf("subagent report child %q is unavailable", item.ChildAgentID)
	}
	reportWrite := write.Write
	reportWrite.ReportID = agent.ScopeSubagentReportID(reportWrite.ReportID, item.ReviveCount)
	reportWrite.RowKey = ""
	return childSink.PersistSubagentReport(reportWrite)
}

func (sink *agentOutputSink) UpdatePlan(content []byte, compression leapmuxv1.ContentCompression, title string) {
	captured := agent.CaptureTranscript(sink, agent.MessageContent{}, agent.SpanInfo{})
	writer, err := sink.PlanWriterFor(captured)
	if err == nil {
		err = writer.UpdatePlan(content, compression, title)
	}
	if err != nil {
		slog.Warn("The Worker could not update the saved plan.", "agent_id", sink.agentID, "error", err)
	}
}

func (s *agentOutputSink) ScheduleUsageLimitRetry(resetAt time.Time, sourcePayload []byte) {
	s.CaptureAutoRetry().ScheduleUsageLimitRetry(resetAt, sourcePayload)
}

func (s *agentOutputSink) ScheduleServerErrorRetry(sourcePayload []byte) {
	s.CaptureAutoRetry().ScheduleServerErrorRetry(sourcePayload)
}

func (s *agentOutputSink) CancelUsageLimitRetry(match agent.UsageLimitMatch) {
	s.CaptureAutoRetry().CancelUsageLimitRetry(match)
}

func (s *agentOutputSink) CancelServerErrorRetry() {
	s.CaptureAutoRetry().CancelServerErrorRetry()
}

// --- Internal helpers ---

// notifMutex returns a per-agent mutex for notification threading.
func (h *OutputHandler) notifMutex(agentID string) *sync.Mutex {
	v, _ := h.notifMu.LoadOrStore(agentID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// clearNotifThread clears the current notification thread boundary so
// that the next notification starts a new wrapper.
func (h *OutputHandler) clearNotifThread(agentID string, owner *transcriptOwner) {
	mu := h.notifMutex(agentID)
	mu.Lock()
	defer mu.Unlock()
	if owner != nil {
		if !owner.IsCurrent() {
			return
		}
		owner.thread.reference = nil
	}
	h.lastNotifThread.Delete(agentID)
}

func validateMessageRowParams(params *db.CreateMessageParams) error {
	// An EMPTY supplement carries no compression, and NONE is what an empty
	// blob is. The column says the same thing with DEFAULT 1, but the generated
	// INSERT binds every column, so no caller ever reaches that default. A
	// non-empty supplement keeps whatever it states, and the column's CHECK
	// refuses an UNSPECIFIED one -- a supplement no reader can decompress.
	if params.SupplementalContentCompression == leapmuxv1.ContentCompression_CONTENT_COMPRESSION_UNSPECIFIED &&
		len(params.SupplementalContent) == 0 {
		params.SupplementalContentCompression = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	}
	if params.Source < leapmuxv1.MessageSource_MESSAGE_SOURCE_USER || params.Source > leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX {
		return fmt.Errorf("message %q has an unknown source %d", params.ID, params.Source)
	}
	if params.AssembledKind != nil && (*params.AssembledKind < leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_TEXT || *params.AssembledKind > leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_PLAN) {
		return fmt.Errorf("message %q has an unknown assembled kind %d", params.ID, *params.AssembledKind)
	}
	if params.Completion != nil && (*params.Completion < leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED ||
		*params.Completion > leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED) {
		return fmt.Errorf("refusing to persist message %q with unknown completion %d", params.ID, *params.Completion)
	}
	return nil
}

// createMessageRow persists a chat-message row, refusing invalid boundary values.
func createMessageRow(ctx context.Context, q *db.Queries, params db.CreateMessageParams) (int64, error) {
	if err := validateMessageRowParams(&params); err != nil {
		return 0, err
	}
	return q.CreateMessage(ctx, params)
}

// createMessageRowAtSeq persists a chat-message row at a pre-reserved sequence
// number, refusing invalid boundary values.
func createMessageRowAtSeq(ctx context.Context, q *db.Queries, params db.CreateMessageParams, seq int64) (int64, error) {
	if seq <= 0 {
		return 0, fmt.Errorf("message %q has a non-positive reserved sequence %d", params.ID, seq)
	}
	params.Seq = seq
	return createMessageRow(ctx, q, params)
}

// messageWrite retains prepared database and event fields until the write commits.
type messageWrite struct {
	params  db.CreateMessageParams
	message *leapmuxv1.AgentChatMessage
	owner   *transcriptOwner
}

func (w *messageWrite) setSpanGeometry(depth, spanColor int32, spanLines string) {
	w.params.Depth = int64(depth)
	w.params.SpanColor = int64(spanColor)
	w.params.SpanLines = spanLines
	w.message.Depth = depth
	w.message.SpanColor = spanColor
	w.message.SpanLines = spanLines
}

// prepareMessageWithSpanLines compresses and packages one message row using
// caller-supplied span geometry without touching SpanTracker.
func (h *OutputHandler) prepareMessageWithSpanLines(
	agentID string,
	agentProvider leapmuxv1.AgentProvider,
	source leapmuxv1.MessageSource,
	content agent.MessageContent,
	span agent.SpanInfo,
	depth, spanColor int32,
	spanLines string,
) messageWrite {
	if content.AgentSessionID == "" && content.Publication == nil {
		content.AgentSessionID = h.messageSessionID(agentID)
	}
	contentJSON := content.Original
	h.wakeLock.RecordActivity()
	var owner *transcriptOwner
	if content.Publication != nil {
		owner, _ = content.Publication.Owner().(*transcriptOwner)
	}

	msgID := id.Generate()
	assembledKind, completion := agent.MessageMetadata(content)
	landmarkKind := content.LandmarkKind
	if !agent.StorableLandmarkKind(landmarkKind) {
		slog.Error("ignoring unstorable landmark kind", "agent_id", agentID, "message_id", msgID, "landmark_kind", landmarkKind)
		landmarkKind = leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED
	}
	compressed, compressionType := msgcodec.Compress(contentJSON)
	supplementalJSON, supplementalErr := agent.EncodeMessageSupplement(content)
	if supplementalErr != nil {
		// Invalid supplemental JSON must not prevent persistence of the original output.
		slog.Warn("encode message supplement", "agent_id", agentID, "error", supplementalErr)
	}
	supplemental, supplementalCompression := msgcodec.Compress(supplementalJSON)
	now := nowMillis()

	transcriptOnly := owner != nil && !owner.IsCurrent()
	params := db.CreateMessageParams{
		TranscriptOnly:                 transcriptOnly,
		ID:                             msgID,
		AgentID:                        agentID,
		AgentSessionID:                 content.AgentSessionID,
		NativeInputID:                  content.NativeInputID,
		NativeTurnID:                   content.NativeTurnID,
		InputTurnOutcome:               workerdb.OptionalStorageEnum(content.InputTurnOutcome),
		IdempotencyKey:                 content.IdempotencyKey,
		Source:                         source,
		Content:                        compressed,
		ContentCompression:             compressionType,
		SupplementalContent:            supplemental,
		SupplementalContentCompression: supplementalCompression,
		Depth:                          int64(depth),
		SpanID:                         span.SpanID,
		ParentSpanID:                   span.ParentSpanID,
		SpanType:                       span.SpanType,
		SpanColor:                      int64(spanColor),
		SpanLines:                      spanLines,
		LandmarkKind:                   workerdb.OptionalStorageEnum(landmarkKind),
		AssembledKind:                  workerdb.OptionalStorageEnum(assembledKind),
		Completion:                     workerdb.OptionalStorageEnum(completion),
		CreatedAt:                      sqltime.NewSQLiteTime(now),
	}
	message := &leapmuxv1.AgentChatMessage{
		TranscriptOnly:                 transcriptOnly,
		Id:                             msgID,
		Source:                         source,
		Content:                        compressed,
		ContentCompression:             compressionType,
		SupplementalContent:            supplemental,
		SupplementalContentCompression: supplementalCompression,
		AgentProvider:                  agentProvider,
		CreatedAt:                      timefmt.Format(now),
		AgentSessionId:                 content.AgentSessionID,
		Depth:                          depth,
		SpanId:                         span.SpanID,
		ParentSpanId:                   span.ParentSpanID,
		SpanType:                       span.SpanType,
		SpanColor:                      spanColor,
		SpanLines:                      spanLines,
		LandmarkKind:                   agent.EffectiveLandmarkKind(landmarkKind, completion),
		AssembledKind:                  assembledKind,
		Completion:                     completion,
		ArtifactDiscoveryFingerprint: artifactMessageFingerprint(compressed, supplemental, source,
			assembledKind, completion, compressionType, supplementalCompression),
	}
	return messageWrite{params: params, message: message, owner: owner}
}

// persistAndBroadcast stores the message before it broadcasts the event.
// A nil tracker uses the agent's current span snapshot.
func (h *OutputHandler) persistAndBroadcast(agentID string, agentProvider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo, tracker *SpanTracker) error {
	err := h.persistAndEnqueue(agentID, agentProvider, source, content, span, tracker)
	h.watcher.DrainAgentEvents(agentID)
	return err
}

func (h *OutputHandler) persistAndEnqueue(agentID string, agentProvider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo, tracker *SpanTracker) error {
	if content.Publication == nil {
		if sink := h.sinkForAgent(agentID); sink != nil {
			content = sink.CaptureMessage(content, span)
		}
	}
	if content.AgentSessionID == "" && content.Publication == nil {
		content.AgentSessionID = h.messageSessionID(agentID)
	}
	event, err := h.prepareMessageTodo(agentID, agentProvider, content, span)
	if err != nil {
		return err
	}
	var sink *agentOutputSink
	rootID := h.resolveRoot(agentID, "")
	if content.Publication != nil {
		owner := content.Publication.Owner().(*transcriptOwner)
		sink = owner.sink
		rootID = owner.sink.rootAgentID
	}
	mutation := h.transcriptMutationMutex(rootID)
	mutation.RLock()
	var result messagePersistenceResult
	defer func() {
		mutation.RUnlock()
		sink.finishSpanTransition(result)
		logTodoPersistenceFailure(agentID, span.SpanType, result.todoError)
	}()
	result, err = h.persistPreparedMessage(agentID, agentProvider, source, content, span, tracker, event)
	if err == nil {
		sink.applyPersistedToolSpans(&result)
	}
	return err
}

// prepareMessageTodo reads provider data before storage admission starts.
func (h *OutputHandler) prepareMessageTodo(agentID string, agentProvider leapmuxv1.AgentProvider, content agent.MessageContent, span agent.SpanInfo) (*todoevents.Event, error) {
	if err := agent.ValidateMessageCompletion(content); err != nil {
		return nil, err
	}
	if err := agent.ValidateIncomingMessageMetadata(content.Metadata); err != nil {
		return nil, err
	}
	if content.Publication != nil {
		owner, err := readCapturedOwner(content)
		if err != nil {
			return nil, err
		}
		if owner.sink.h != h || owner.sink.agentID != agentID || owner.sink.agentProvider != agentProvider {
			return nil, errors.New("the captured transcript owner does not match its destination")
		}
		if !owner.IsCurrent() {
			return nil, nil
		}
	}
	provider := h.agents.Registry().Plugin(agentProvider)
	resolved := agent.ResolveMessageContent(provider, content.Clone())
	event, present := provider.ExtractTodoEvent(span.SpanType, slices.Clone(resolved), h.pairedToolUseLookup(provider, agentID, content.AgentSessionID, span))
	if !present {
		return nil, nil
	}
	frozen := cloneTodoEvent(event)
	return &frozen, nil
}

func cloneTodoEvent(event todoevents.Event) todoevents.Event {
	event.Items = slices.Clone(event.Items)
	event.Snapshot = slices.Clone(event.Snapshot)
	event.Patch.Content = cloneValuePointer(event.Patch.Content)
	event.Patch.ActiveForm = cloneValuePointer(event.Patch.ActiveForm)
	event.Patch.Description = cloneValuePointer(event.Patch.Description)
	event.Patch.Status = cloneValuePointer(event.Patch.Status)
	return event
}

func cloneValuePointer[T any](pointer *T) *T {
	if pointer == nil {
		return nil
	}
	value := *pointer
	return &value
}

// messagePersistenceResult retains post-commit work until the admission lease releases.
type messagePersistenceResult struct {
	todoError      error
	spanCommit     spantrack.CommitResult
	closedSpanIDs  []string
	startedToolIDs []string
	toolSessionID  string
	startedEvents  []*leapmuxv1.AgentEvent
	// openedCallID is the ID of the tool call that the stored row opens, or "".
	openedCallID string
}

// recordCallRow records the stored row of the tool call that it opens (transcriptOwner.trackCalls), and returns the ID
// of the call, or "" for a row that opens none.
func recordCallRow(owner *transcriptOwner, seq int64) string {
	if owner == nil || owner.call == nil {
		return ""
	}
	owner.call.SetRow(seq)
	return owner.span.SpanID
}

func (h *OutputHandler) persistMessageRow(
	ctx context.Context,
	agentID string,
	agentProvider leapmuxv1.AgentProvider,
	source leapmuxv1.MessageSource,
	content agent.MessageContent,
	span agent.SpanInfo,
	tracker *SpanTracker,
) (messageWrite, int64, bool, messagePersistenceResult, error) {
	if h.db == nil {
		return messageWrite{}, 0, false, messagePersistenceResult{}, errors.New("the output handler has no database")
	}
	var owner *transcriptOwner
	if content.Publication != nil {
		owner, _ = content.Publication.Owner().(*transcriptOwner)
	}
	effectiveSpan := span
	if owner != nil {
		effectiveSpan = owner.span
	}
	liveTracker := tracker
	if liveTracker == nil {
		if owner != nil && owner.sink != nil {
			liveTracker = owner.sink.currentSpanTracker()
		} else {
			liveTracker = h.trackerForSnapshot(agentID)
		}
	}
	liveCurrent := owner == nil || owner.ownsLiveSpans(liveTracker)
	recomputeSnapshot := liveTracker != nil && liveCurrent && (owner == nil || owner.captureMode.usesLiveSpanSnapshot())

	var (
		transition     spantrack.SpanTransition
		closedSpanIDs  []string
		startedToolIDs []string
	)
	if liveCurrent && liveTracker != nil {
		transition = effectiveSpan.Transition()
		closedSpanIDs = effectiveSpan.RunningCloses()
		if content.Completion == "" {
			startedToolIDs = effectiveSpan.RunningStartsExcluding(closedSpanIDs)
		}
	}

	var depth, spanColor int32
	spanLines := "[]"
	if !recomputeSnapshot {
		if owner != nil {
			depth, spanColor, spanLines = owner.depth, owner.spanColor, owner.spanLines
			if spanLines == "" {
				spanLines = "[]"
			}
		} else if liveTracker != nil {
			depth, spanColor, spanLines = snapshotSpanGeometry(liveTracker, effectiveSpan)
		}
	}
	write := h.prepareMessageWithSpanLines(agentID, agentProvider, source, content, effectiveSpan, depth, spanColor, spanLines)

	endsCompaction := content.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION
	if !recomputeSnapshot && transition.IsZero() && !endsCompaction {
		seq, err := createMessageRow(ctx, h.queries, write.params)
		if errors.Is(err, sql.ErrNoRows) && content.IdempotencyKey != "" {
			return messageWrite{}, 0, false, messagePersistenceResult{}, nil
		}
		if err != nil {
			return messageWrite{}, 0, false, messagePersistenceResult{}, err
		}
		// Retired frame-authority owners (such as a superseded Claude session
		// draining buffered output) commit row-coupled transitions onto their
		// own retired SpanTracker without touching the active live tracker.
		if owner != nil && owner.frameAuthority && owner.tracker != nil && !liveCurrent {
			if owner.tracker != liveTracker || owner.sink == nil || !owner.sink.registeredCurrent() || owner.sink.turnPublisherSink().processOutputRetired.Load() {
				if retiredTransition := effectiveSpan.Transition(); !retiredTransition.IsZero() {
					_, _ = owner.tracker.Commit(retiredTransition, func() error { return nil })
				}
			}
		}
		return write, seq, true, messagePersistenceResult{
			closedSpanIDs:  closedSpanIDs,
			startedToolIDs: startedToolIDs,
			toolSessionID:  write.params.AgentSessionID,
			openedCallID:   recordCallRow(owner, seq),
		}, nil
	}

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return messageWrite{}, 0, false, messagePersistenceResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var req *spantrack.SnapshotRequest
	if recomputeSnapshot {
		req = &spantrack.SnapshotRequest{
			ParentSpanID:    effectiveSpan.ParentSpanID,
			ConnectorSpanID: resolveConnectorSpanID(effectiveSpan),
			Closing:         effectiveSpan.Closing,
		}
	}
	var (
		seq       int64
		duplicate bool
	)
	commitResult, err := liveTracker.CommitWithSnapshot(transition, req, func(depth int32, spanLines string, connectorColor int32) error {
		if recomputeSnapshot {
			write.setSpanGeometry(depth, resolveSpanColor(effectiveSpan, connectorColor), spanLines)
		}
		var insertErr error
		seq, insertErr = createMessageRow(ctx, h.queries.WithTx(tx), write.params)
		if errors.Is(insertErr, sql.ErrNoRows) && content.IdempotencyKey != "" {
			duplicate = true
			return errDuplicateMessageRow
		}
		if insertErr != nil {
			return insertErr
		}
		if endsCompaction {
			if err := h.forgetMemoryBlocks(ctx, h.queries.WithTx(tx), agentID, write.params.AgentSessionID, agentProvider); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
	if duplicate {
		return messageWrite{}, 0, false, messagePersistenceResult{}, nil
	}
	if err != nil {
		return messageWrite{}, 0, false, messagePersistenceResult{}, err
	}
	return write, seq, true, messagePersistenceResult{
		spanCommit:     commitResult,
		closedSpanIDs:  closedSpanIDs,
		startedToolIDs: startedToolIDs,
		toolSessionID:  write.params.AgentSessionID,
		openedCallID:   recordCallRow(owner, seq),
	}, nil
}

func logTodoPersistenceFailure(agentID, spanType string, err error) {
	if err != nil {
		slog.Warn("apply todo event", "agent_id", agentID, "span_type", spanType, "error", err)
	}
}

// persistPreparedMessage stores a frozen provider result under the caller's root lease.
func (h *OutputHandler) persistPreparedMessage(agentID string, agentProvider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo, tracker *SpanTracker, event *todoevents.Event) (messagePersistenceResult, error) {
	if event != nil && (content.Publication == nil || content.Publication.Owner().IsCurrent()) {
		return h.persistMessageWithTodoEvent(agentID, agentProvider, source, content, span, tracker, *event)
	}
	write, seq, inserted, result, err := h.persistMessageRow(bgCtx(), agentID, agentProvider, source, content, span, tracker)
	if err != nil || !inserted {
		return messagePersistenceResult{}, err
	}
	content.WriteReceipt.RecordStoredMessage(seq)
	content.WriteReceipt.RecordStoredWrite(true)
	h.publishMessageWrite(write, seq)
	return result, nil
}

// publishMessageWrite runs only after the database commits the message.
func (h *OutputHandler) publishMessageWrite(write messageWrite, seq int64) {
	agentID := write.params.AgentID
	h.clearNotifThread(agentID, write.owner)
	write.message.Seq = seq
	if write.owner != nil {
		write.owner.enqueueMessage(write.message)
	} else {
		h.enqueueMessage(agentID, write.message)
	}
	if write.params.InputTurnOutcome != nil {
		h.enqueueInputReplyChanged(agentID)
	}
	if h.onAgentStateChanged != nil {
		h.onAgentStateChanged(agentID)
	}
}

func (h *OutputHandler) enqueueInputReplyChanged(agentID string) {
	if h.onAgentInputReplyChanged != nil {
		h.onAgentInputReplyChanged(agentID)
	}
}

// persistMessageWithTodoEvent stores one provider message and applies its extracted
// to-do mutation while the canonical list stays locked. A TaskUpdate snapshot enters
// the message's initial supplement before the transcript row commits.
func (h *OutputHandler) persistMessageWithTodoEvent(
	agentID string,
	agentProvider leapmuxv1.AgentProvider,
	source leapmuxv1.MessageSource,
	content agent.MessageContent,
	span agent.SpanInfo,
	tracker *SpanTracker,
	event todoevents.Event,
) (messagePersistenceResult, error) {
	ctx := bgCtx()
	cache := h.todoCache(agentID)
	cache.Mu.Lock()
	reg := cache.on(h.queries, agentID)
	if err := reg.ensureSeededLocked(ctx); err != nil {
		cache.Mu.Unlock()
		return messagePersistenceResult{}, err
	}
	var updateMutation todoUpdateMutation
	if event.Kind == todoevents.KindUpdate {
		mutation, ok := reduceTodoUpdate(cache.Rows, event)
		if !ok {
			if content.IdempotencyKey != "" {
				stored, err := h.queries.HasMessageByIdempotencyKey(ctx, db.HasMessageByIdempotencyKeyParams{
					AgentID: agentID, AgentSessionID: content.AgentSessionID, IdempotencyKey: content.IdempotencyKey,
				})
				if err != nil {
					cache.Mu.Unlock()
					return messagePersistenceResult{}, fmt.Errorf("read immutable message key: %w", err)
				}
				if stored {
					cache.Mu.Unlock()
					return messagePersistenceResult{}, nil
				}
				retracted, err := h.queries.HasMessageRetraction(ctx, db.HasMessageRetractionParams{
					AgentID: agentID, AgentSessionID: content.AgentSessionID, IdempotencyKey: content.IdempotencyKey,
				})
				if err != nil {
					cache.Mu.Unlock()
					return messagePersistenceResult{}, fmt.Errorf("read message retraction: %w", err)
				}
				if retracted {
					// A retained key follows the immutable duplicate path: this
					// early retry must mutate no to-do state before the insert
					// that would be skipped.
					cache.Mu.Unlock()
					return messagePersistenceResult{}, nil
				}
			}
			cache.Mu.Unlock()
			return messagePersistenceResult{}, fmt.Errorf("cannot persist TaskUpdate snapshot for unknown task %q", event.ID)
		}
		updateMutation = mutation
		var err error
		content, err = withTodoSnapshot(content, mutation.item)
		if err != nil {
			cache.Mu.Unlock()
			return messagePersistenceResult{}, err
		}
	}

	write, seq, inserted, result, err := h.persistMessageRow(ctx, agentID, agentProvider, source, content, span, tracker)
	if err != nil || !inserted {
		cache.Mu.Unlock()
		return messagePersistenceResult{}, err
	}
	var (
		items   []todoevents.Item
		mutated bool
		todoErr error
	)
	if event.Kind == todoevents.KindUpdate {
		items, mutated, todoErr = applyPreparedTodoUpdateLocked(ctx, reg, updateMutation)
	} else {
		items, mutated, todoErr = applyTodoEventLocked(ctx, reg, h.db, event)
	}
	cache.Mu.Unlock()

	content.WriteReceipt.RecordStoredMessage(seq)
	content.WriteReceipt.RecordStoredWrite(true)
	h.publishMessageWrite(write, seq)
	if todoErr != nil {
		result.todoError = todoErr
		return result, nil
	}
	if mutated {
		h.enqueueTodoChange(agentID, items)
		if h.onAgentStateChanged != nil {
			h.onAgentStateChanged(agentID)
		}
	}
	return result, nil
}

func withTodoSnapshot(content agent.MessageContent, item todoevents.Item) (agent.MessageContent, error) {
	snapshot, err := protojson.Marshal(item.ToProto())
	if err != nil {
		return content, fmt.Errorf("encode todo snapshot: %w", err)
	}
	fields := make(map[string]json.RawMessage)
	if len(content.Metadata) > 0 {
		if err := json.Unmarshal(content.Metadata, &fields); err != nil {
			return content, fmt.Errorf("decode message metadata for todo snapshot: %w", err)
		}
	}
	fields[contracts.MessageMetadataFieldTodoSnapshot] = snapshot
	metadata, err := json.Marshal(fields)
	if err != nil {
		return content, fmt.Errorf("encode message metadata for todo snapshot: %w", err)
	}
	content.Metadata = metadata
	return content, nil
}

func (h *OutputHandler) enqueueTodoChange(agentID string, items []todoevents.Item) {
	h.watcher.EnqueueAgentEvent(agentID, &leapmuxv1.AgentEvent{
		AgentId: agentID,
		Event:   &leapmuxv1.AgentEvent_TodosChanged{TodosChanged: todoevents.SnapshotToProto(items)},
	})
}

// pairedToolUseLookup returns the reader a provider's to-do extractor calls to get
// the tool_use message that OPENED this row's span — the half that carries the
// input, for a provider whose result half does not repeat it.
//
// It is a function rather than a value because resolving it is a database read.
// Most messages never need one, and of those that do, only some parsers ask.
// sync.OnceValue memoizes the result, so two parsers reading the same row cost one
// query -- and it is the repo's own preference over a hand-rolled flag-and-value pair
// (see internal/util/testutil/gitrepo.go). It also makes the memo safe to call from
// more than one goroutine, which a captured pair only DOCUMENTED.
//
// Every failure yields nil rather than an error: a row that is not there yet, and a
// read that failed, both mean the same thing to the caller, which is that it builds
// the less detailed row instead of none at all. The nil is memoized too, so a miss
// costs one query rather than one per parser.
//
// provider is the agent's own plugin: the paired request belongs to the same
// agent, and an agent never changes provider.
func (h *OutputHandler) pairedToolUseLookup(provider agent.Provider, agentID, sessionID string, span agent.SpanInfo) func() []byte {
	return sync.OnceValue(func() []byte {
		message, err := h.readToolRequest(agentID, sessionID, span.SpanID)
		if err != nil {
			slog.Warn("read paired tool request", "agent_id", agentID, "span_id", span.SpanID, "error", err)
			return nil
		}
		if message == nil {
			return nil
		}
		return agent.ResolveMessageContent(provider, message.Content)
	})
}

func (h *OutputHandler) enqueueMessage(agentID string, msg *leapmuxv1.AgentChatMessage) {
	h.watcher.EnqueueAgentEvent(agentID, &leapmuxv1.AgentEvent{
		AgentId: agentID,
		Event: &leapmuxv1.AgentEvent_AgentMessage{
			AgentMessage: msg,
		},
	})
}

// sessionInfoEvent builds the ephemeral agent_session_info frame, or nil when
// the payload does not marshal.
//
// Two callers share it: the live broadcast below, which fans it out to every
// watcher, and SessionInfoReplayEvents, which sends it to one subscriber.
// One builder, so the replayed frame cannot differ from the live one.
func sessionInfoEvent(agentID string, info map[string]any) *leapmuxv1.AgentEvent {
	content := map[string]any{
		contracts.NotificationFieldType: contracts.NotificationTypeAgentSessionInfo,
		"info":                          info,
	}
	contentJSON, err := json.Marshal(content)
	if err != nil {
		slog.Warn("marshal agent session info", "agent_id", agentID, "error", err)
		return nil
	}
	compressed, compressionType := msgcodec.Compress(contentJSON)
	return &leapmuxv1.AgentEvent{
		AgentId: agentID,
		Event: &leapmuxv1.AgentEvent_AgentMessage{
			AgentMessage: &leapmuxv1.AgentChatMessage{
				Id:                 id.Generate(),
				Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
				Content:            compressed,
				ContentCompression: compressionType,
				Seq:                -1, // Ephemeral sentinel
			},
		},
	}
}

// broadcastAgentSessionInfo broadcasts ephemeral agent session metadata.
func (h *OutputHandler) broadcastAgentSessionInfo(agentID string, info map[string]any) {
	if event := sessionInfoEvent(agentID, info); event != nil {
		h.watcher.BroadcastAgentEvent(agentID, event)
	}
}

func (s *agentOutputSink) mergedSessionInfo() map[string]any {
	info := s.sessionInfoSnapshot()
	if info == nil {
		info = make(map[string]any)
	}
	if s.progress != nil {
		maps.Copy(info, s.progress.snapshotInfo())
	}
	return info
}

// SessionInfoSnapshot returns the agent's current ephemeral session info map
// (cached fields merged with live progress counters), or nil when no live sink
// exists for agentID.
func (h *OutputHandler) SessionInfoSnapshot(agentID string) map[string]any {
	sink := h.sinkForAgent(agentID)
	if sink == nil {
		return nil
	}
	info := sink.mergedSessionInfo()
	if runningTool := sink.snapshotRunningTool(); runningTool != nil {
		info[contracts.SessionInfoKeyRunningTool] = runningTool
	}
	return info
}

// SessionInfoReplayEvents restores cached state, active running tools, active
// running-tool output tails, and active permission checks after a reconnect.
// The counters come first, followed by each active running tool, each active
// tail, and each check in session and span order. These events use sequence -1
// because no transcript row stores live state.
func (h *OutputHandler) SessionInfoReplayEvents(agentID string) []*leapmuxv1.AgentEvent {
	sink := h.sinkForAgent(agentID)
	if sink == nil {
		return nil
	}
	info := sink.mergedSessionInfo()
	var events []*leapmuxv1.AgentEvent
	if len(info) > 0 {
		events = append(events, sessionInfoEvent(agentID, info))
	}
	for _, running := range sink.runningToolSnapshots() {
		events = append(events, sessionInfoEvent(agentID, map[string]any{contracts.SessionInfoKeyRunningTool: running}))
	}
	for _, tail := range sink.progress.tailSnapshots() {
		events = append(events, sessionInfoEvent(agentID, map[string]any{contracts.SessionInfoKeyRunningTool: tail}))
	}
	for _, check := range sink.permissionCheckSnapshots() {
		events = append(events, sessionInfoEvent(agentID, map[string]any{contracts.SessionInfoKeyRunningTool: check}))
	}
	return events
}

func (h *OutputHandler) sinkForAgent(agentID string) *agentOutputSink {
	value, ok := h.sinksByAgent.Load(agentID)
	if !ok {
		return nil
	}
	return value.(*agentOutputSink)
}

// PersistLeapMuxNotification persists and broadcasts a LEAPMUX notification.
func (h *OutputHandler) PersistLeapMuxNotification(agentID string, agentProvider leapmuxv1.AgentProvider, content map[string]any) {
	h.persistLeapMuxNotification(agentID, agentProvider, content, nil)
}

func (h *OutputHandler) persistLeapMuxNotification(agentID string, agentProvider leapmuxv1.AgentProvider, content map[string]any, sink *agentOutputSink) {
	var message agent.MessageContent
	if sink != nil {
		message = sink.CaptureMessage(message, agent.SpanInfo{})
	}
	contentJSON, err := json.Marshal(content)
	if err != nil {
		slog.Warn("marshal notification content", "agent_id", agentID, "error", err)
		return
	}
	mode := notificationThreaded
	message.Original = contentJSON
	if content[contracts.NotificationFieldType] == contracts.NotificationTypeApiRetryResolved {
		mode = notificationRetryResolution
	}
	if _, err := h.writeNotification(agentID, agentProvider, h.agents.Registry().Plugin(agentProvider), leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, message, mode); err != nil {
		slog.Warn("failed to persist notification", "agent_id", agentID, "error", err)
	}
}

// updatePlan snapshots the agent's prior plan file (if any), writes the new
// content to a fresh canonical path, and emits a `plan_updated` notification
// when the user-visible title or path changed. The on-disk plan file is the
// sole source of truth for content; the agents row only stores the path and
// the most recent title. The canonical path is `<sanitized_title>.md` for
// the first plan with a given title in a month directory, and
// `<sanitized_title>.<n>.md` for subsequent agents that pick the same title.
// updatePlan keeps the canonical-file operation independently testable without a native runtime.
func (h *OutputHandler) updatePlan(agentID string, content []byte, compression leapmuxv1.ContentCompression, title string) {
	if err := h.updatePlanFrom(planOperation{agentID: agentID}, content, compression, title); err != nil {
		slog.Warn("The Worker could not update the saved plan.", "agent_id", agentID, "error", err)
	}
}

func (sink *agentOutputSink) ReserveTranscriptOutput(queue *agent.OutputQueue, writes ...agent.OutputWrite) ([]*agent.OutputTicket, error) {
	if queue == nil {
		return nil, errors.New("the transcript reservation has no output queue")
	}
	return queue.Append(writes...), nil
}

func (sink *agentOutputSink) ValidateTranscriptOutput(ticket *agent.OutputTicket) error {
	return agent.ValidateTranscriptOutputTicket(ticket)
}

func (s *agentOutputSink) captureWrite(content agent.MessageContent, span agent.SpanInfo) (agent.MessageContent, *transcriptOwner, error) {
	if content.WriteReceipt == nil {
		content.WriteReceipt = agent.NewTranscriptWriteReceipt()
	}
	content = s.CaptureMessage(content, span)
	owner, err := s.capturedOwner(content)
	return content, owner, err
}

// A repeated question can keep its claim while changing its span. Roll back
// the update if its publisher retired while SQLite was writing it.
func (s *agentOutputSink) storeRepeatedControl(source nativeSessionSource, params db.StoreControlRequestParams, prior string) (db.StoreControlRequestRow, bool, error) {
	var zero db.StoreControlRequestRow
	ctx := bgCtx()
	tx, err := s.h.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.h.queries.WithTx(tx)
	current, err := q.GetControlRequest(ctx, db.GetControlRequestParams{AgentID: params.AgentID, RequestID: params.RequestID})
	if errors.Is(err, sql.ErrNoRows) {
		return zero, false, nil
	}
	if err != nil || current.ClaimToken != prior {
		return zero, false, err
	}
	updated, err := q.StoreControlRequest(ctx, params)
	if err != nil {
		return zero, false, err
	}
	if hook := s.h.beforeRepeatedControlCommit; hook != nil {
		hook()
	}
	// Never wait for a transcript writer while holding the SQLite writer.
	lock := s.h.transcriptMutationMutex(s.rootAgentID)
	if !lock.TryRLock() {
		return zero, false, errControlLeaseBusy
	}
	defer lock.RUnlock()
	if !s.h.rootSinkMu.TryRLock() {
		return zero, false, errControlLeaseBusy
	}
	defer s.h.rootSinkMu.RUnlock()
	if !source.currentLocked() || !s.ownsControlPublisher() || source.publisher.processOutputRetired.Load() {
		return zero, false, nil
	}
	if err = tx.Commit(); err != nil {
		return zero, false, err
	}
	return updated, true, nil
}

// SetUsageEngine wires the Worker usage Engine and optional workspace hint
// resolver onto OutputHandler.
func (h *OutputHandler) SetUsageEngine(eng *usage.Engine, hintFn func(string) string) {
	h.usage.Store(eng)
	if hintFn != nil {
		h.usageWorkspaceHint.Store(&hintFn)
	} else {
		h.usageWorkspaceHint.Store(nil)
	}
}

func (s *agentOutputSink) resolveUsageAgentMeta(ctx context.Context, workingDir string) usage.LiveAgentMeta {
	meta := usage.LiveAgentMeta{
		AgentID:    s.agentID,
		Provider:   s.agentProvider,
		WorkingDir: workingDir,
	}
	s.usageMetaMu.Lock()
	loaded := s.usageMetaLoaded
	cachedTitle := s.usageTitle
	cachedDir := s.usageWorkingDir
	s.usageMetaMu.Unlock()

	if !loaded && s.h.queries != nil {
		if row, err := s.h.queries.GetAgentByID(ctx, s.agentID); err == nil {
			cachedTitle = row.Title
			cachedDir = row.WorkingDir
			s.usageMetaMu.Lock()
			s.usageTitle = cachedTitle
			s.usageWorkingDir = cachedDir
			s.usageMetaLoaded = true
			s.usageMetaMu.Unlock()
		}
	}
	meta.Title = cachedTitle
	if meta.WorkingDir == "" {
		meta.WorkingDir = cachedDir
	}
	if meta.WorkingDir != "" {
		if hintFnPtr := s.h.usageWorkspaceHint.Load(); hintFnPtr != nil && *hintFnPtr != nil {
			meta.WorkspaceHint = (*hintFnPtr)(meta.WorkingDir)
		}
	}
	return meta
}

// extractContextUsage reads how full the context is from the context_usage and auto_compact values of the session info.
//
// The percentage has one of these bases, in this order:
//   - The token count at which the provider compacts the context by itself, so 100% is the moment of the compaction.
//   - The percentage that the provider reports.
//   - The context window.
//
// computePercentage in the browser applies the same order.
func extractContextUsage(contextUsage, autoCompact json.RawMessage) (usage.ContextUsageReading, bool) {
	var obj map[string]any
	if json.Unmarshal(contextUsage, &obj) != nil || obj == nil {
		return usage.ContextUsageReading{}, false
	}
	// An absent or unreadable value leaves the map empty, and it then states no window and no threshold.
	var compact map[string]any
	_ = json.Unmarshal(autoCompact, &compact)

	var reading usage.ContextUsageReading

	var tokensFloat float64
	var hasTokens bool
	if tokens, ok := jsonNumberFloat(obj[contracts.ContextUsageFieldContextTokens]); ok && !math.IsNaN(tokens) && !math.IsInf(tokens, 0) && tokens >= 0 {
		tokensFloat = tokens
		hasTokens = true
	} else {
		var componentSum float64
		for _, key := range []string{
			contracts.ContextUsageFieldInputTokens,
			contracts.ContextUsageFieldCacheCreationInputTokens,
			contracts.ContextUsageFieldCacheReadInputTokens,
			contracts.ContextUsageFieldOutputTokens,
		} {
			if n, ok := jsonNumberFloat(obj[key]); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
				if n > 0 {
					componentSum += n
				}
				hasTokens = true
			}
		}
		if hasTokens {
			tokensFloat = componentSum
		}
	}
	if hasTokens {
		reading.ContextTokens = roundedInt64(tokensFloat)
	}

	window := positiveJSONNumber(compact[contracts.AutoCompactFieldWindow])
	if window == 0 {
		window = positiveJSONNumber(obj[contracts.ContextUsageFieldContextWindow])
	}
	reading.ContextWindow = roundedInt64(window)

	if threshold := positiveJSONNumber(compact[contracts.AutoCompactFieldThreshold]); threshold > 0 && hasTokens {
		v := (tokensFloat / threshold) * 100
		reading.ContextPercent = &v
	}
	if reading.ContextPercent == nil {
		for _, key := range []string{contracts.ContextUsageFieldUsagePercent, "percentage"} {
			if f, ok := jsonNumberFloat(obj[key]); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
				v := f
				reading.ContextPercent = &v
				break
			}
		}
	}
	if reading.ContextPercent == nil && window > 0 && hasTokens {
		v := (tokensFloat / window) * 100
		reading.ContextPercent = &v
	}

	if reading.ContextPercent == nil && reading.ContextTokens == 0 && reading.ContextWindow == 0 {
		return usage.ContextUsageReading{}, false
	}
	return reading, true
}

// positiveJSONNumber returns the finite positive number that v holds, or 0.
func positiveJSONNumber(v any) float64 {
	n, ok := jsonNumberFloat(v)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0
	}
	return n
}

// roundedInt64 rounds a non-negative number to an int64 and caps it at the largest one.
func roundedInt64(n float64) int64 {
	if n >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(math.Round(n))
}

func jsonNumberFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func (s *agentOutputSink) RecordUsage(rec agent.UsageRecord) {
	eng := s.h.usage.Load()
	if eng == nil {
		return
	}
	ctx := s.h.bgTaskCtx()
	meta := s.resolveUsageAgentMeta(ctx, rec.WorkingDir)
	if rec.WorkingDir == "" {
		rec.WorkingDir = meta.WorkingDir
	}
	eng.RecordLiveUsage(ctx, s.agentProvider, meta, rec)
}

func (s *agentOutputSink) RecordUsageAccount(info agent.UsageAccountInfo) {
	eng := s.h.usage.Load()
	if eng == nil {
		return
	}
	eng.RecordLiveAccount(s.h.bgTaskCtx(), s.agentProvider, info)
}

func (s *agentOutputSink) RecordUsageQuota(accountIdentityKey string, observations []agent.UsageQuotaObservation) {
	eng := s.h.usage.Load()
	if eng == nil {
		return
	}
	eng.RecordLiveQuota(s.h.bgTaskCtx(), s.agentProvider, accountIdentityKey, observations)
}
