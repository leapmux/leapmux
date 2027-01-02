// Package service implements the Worker-side business logic for E2EE channel
// requests. Each service registers its handlers with the inner RPC dispatcher,
// which routes decrypted InnerRpcRequests from the Frontend to the appropriate
// handler function.
package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/devtools"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/notify"
	"github.com/leapmux/leapmux/internal/worker/notify/messaging"
	"github.com/leapmux/leapmux/internal/worker/notify/webpush"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/accountstore"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/internal/worker/development"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/usage"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/validate"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// SendFunc sends a ConnectRequest message to the Hub.
type SendFunc func(msg *leapmuxv1.ConnectRequest) error

// Service holds the shared dependencies and runtime state behind every
// worker-side RPC handler. Its methods ARE the handlers; RegisterAll wires
// them into the inner-RPC dispatcher.
type Service struct {
	workerLifecycle   workerLifecycleState
	gatewayRestart    gatewayRestartState
	nativeForkMu      sync.Mutex
	nativeForkReaders map[nativeSessionKey]int
	development       *development.Manager
	tabSnooze         tabSnoozeTimer
	// memoryOriginTimeout and memoryCloneReadTimeout are fields, because a loaded test machine needs longer for Git than
	// a user should wait.
	memoryOriginTimeout    time.Duration
	memoryCloneReadTimeout time.Duration
	// tidyGitTimeout limits each Git command during memory tidying; tests can override it to exercise timeouts.
	tidyGitTimeout     time.Duration
	setupLifecycle     sync.Mutex
	setupRefresh       drain.Counter
	setupStartupArmed  atomic.Bool
	setupStartupDone   chan struct{}
	setupStartupOnce   sync.Once
	refreshSetupSkills func(context.Context, *devtools.Host) error
	setupContext       context.Context
	cancelSetup        context.CancelFunc

	// ---- Injected wiring: assigned during construction and bootstrap
	// (New, then the worker entry points cmd/leapmux/worker.go and
	// worker/runner.go; test setup additionally substitutes the function
	// seams, always before the first dispatch). Nothing here is written
	// once handlers start dispatching, so handlers read these without
	// synchronisation.
	//
	// Keep it that way: what makes it safe is bootstrap sequence, not a
	// lock. Every field here is assigned before RegisterAll, which is the
	// last point at which a write is unambiguously ordered ahead of any
	// handler goroutine. A write added after it would be a data race on
	// whatever handler reads the field. ----

	// Config is embedded rather than copied field by field, so a field
	// added to Config is reachable on Service the moment it is declared.
	// A hand-written copy in New made "declared but never wired" a silent
	// failure -- the one hazard a parameter object otherwise introduces
	// while removing the swapped-argument one.
	Config

	scratchMu           sync.Mutex
	scratchBaseToken    string
	creations           *tabCreationCoordinator
	archiveObservations archiveObservationTracker
	semanticEvents      semanticEventCapture
	discoveryUploads    stagedUploadManager
	groupUploads        stagedUploadManager
	thumbnailCache      *artifactThumbnailCache
	archiveCache        *artifactArchiveCache
	reviewClaims        reviewClaims
	skillsMu            sync.Mutex
	identityWriteMu     sync.Mutex
	identityMu          sync.RWMutex
	displayName         string
	icon                string
	color               leapmuxv1.WorkerColor

	Queries    *db.Queries
	Watchers   *WatcherManager // Fan-out manager for event broadcasting
	Output     *OutputHandler  // Agent output NDJSON processor
	InputQueue *inputqueue.Manager
	commands   *agentCommandsStore
	// ModelCatalog supplies the prices and the context windows of the models.
	ModelCatalog *modelcatalog.Service
	Usage        *usage.Engine

	// ControlIPC supplies per-agent local-IPC servers for the
	// `leapmux control` CLI. Nil disables remote control (env vars are
	// not injected and no socket is created).
	//
	// It is NOT part of Config: controlipc.Factory takes the Service as its
	// Authorizers, so it cannot be built until New has returned. Bootstrap
	// assigns it before RegisterAll, which keeps it inside this block's
	// contract.
	ControlIPC ControlIPCFactory

	// Search owns the disposable document (search.db) and adaptive code
	// (search-code.db) indexes. Assigned by bootstrap before RegisterAll; nil
	// in minimal unit tests without a search engine.
	Search *SearchEngine

	startAgentFn func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error)
	// startBackgroundAgentFn is startAgentFn's sibling for a spawn nobody waits
	// on. The two are separate seams because they reach different manager entry
	// points, and only the background one takes a startup permit.
	startBackgroundAgentFn func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error)
	startTerminalFn        terminalLauncher
	scanTerminalProcesses  func(context.Context, []string) ([]terminal.TerminalProcesses, error)
	// commitCreationFn lets tests lose the response after SQLite commits.
	commitCreationFn func(*sql.Tx) error
	// beforeBrowserBindingWriteFn holds a browser association before its write transaction in tests.
	beforeBrowserBindingWriteFn func(string)
	// scratchMarkerHooks injects failures while an OpenAgent request allocates Scratch.
	scratchMarkerHooks *markerHooks
	// beforeAgentCloseTeardownFn holds a close after admission closes in tests.
	beforeAgentCloseTeardownFn func(string)
	// beforeAgentRetirementFn holds a close before the subtree transaction in tests.
	beforeAgentRetirementFn func(string)
	// afterTabRowRetiredFn holds a close in tests after it retires the tab's
	// row and before its teardown ends.
	afterTabRowRetiredFn func(tabID string)
	// readTabCreationIdentityFn lets resource fixtures provide their Hub-backed
	// creation identity without launching a process during fixture setup.
	readTabCreationIdentityFn func(context.Context, db.GetTabCreationParams) (db.TabCreation, error)
	// beforeWorktreeRemovalFn controls the final removal boundary in tests.
	beforeWorktreeRemovalFn func()
	// beforeTabStatusSetFn runs between SetTabStatus's lookup and its store write
	// in tests, so a test can interleave a concurrent tab close inside that window.
	beforeTabStatusSetFn func()
	// afterPayloadPersistenceFn pauses payload creation before Hub publication in tests.
	afterPayloadPersistenceFn func(context.Context)
	// beforeArtifactDiscoveryWriteFn pauses a prepared discovery before its write transaction in tests.
	beforeArtifactDiscoveryWriteFn func()
	// afterWorktreeBranchProbeFn controls the branch-selection boundary in tests.
	afterWorktreeBranchProbeFn func()
	// beforeGitIndexLockFn synchronizes the point before withGitIndexLock
	// acquires its mutex in tests. The caller already resolved its key.
	beforeGitIndexLockFn  func(string)
	createAgentRecordFn   func(context.Context, *db.Queries, db.CreateAgentParams) error
	getAgentByIDFn        func(context.Context, string) (db.Agent, error)
	sendControlResponseFn func(agentID string, answer agent.RawInput) error
	updateAgentSettingsFn func(string, OptionMap) agent.SettingsApplyResult
	// batchGitStatusFn runs the concurrent git-status batch for a watch
	// catch-up. A seam (same contract as its siblings above) so tests can
	// observe the overlap's cancellation without spawning real git processes.
	batchGitStatusFn func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus

	// ---- Mutable runtime state: everything that changes over the worker's
	// life, touched concurrently by the handler goroutines DispatchAsync
	// spawns. The fields mutated in place (owner, Cleanup, the two
	// cleanup registries, the sync.Maps) each carry their own
	// synchronisation. The pointer fields are assigned once but own the
	// mutable state behind them -- the startup registries and PrivateEvents
	// guard theirs internally, and TabPayloads keeps its rows in the DB.
	// Do not add a plain, unsynchronised mutable field to this block. ----

	// owner is the user who registered this worker -- the fact the owner
	// gate (guardOwnerOnly in accessRefusal) restricts every machine-scoped RPC family
	// (file, git, sysinfo, tunnel) on -- and that user's username. The Hub
	// delivers both on every Connect (leapmuxv1.WorkerIdentity); see
	// ApplyWorkerIdentity.
	//
	// Atomic rather than a plain field because the two accesses genuinely race: the
	// connect loop writes it once per connection, while handlers read it per-RPC on
	// goroutines DispatchAsync spawned. Within ONE connection the spawn orders them,
	// but a RECONNECT does not -- Manager.CloseAll cancels session contexts without
	// waiting for in-flight handlers, so a handler from the previous connection can
	// still be inside the owner gate when the next connection's receive loop
	// writes. The value is identical every time, which is exactly what makes a plain
	// field's race invisible until the detector or a torn read finds it.
	//
	// One pointer to an immutable workerOwner, rather than one atomic per field,
	// so a reader never pairs one owner's id with another owner's username.
	owner         atomic.Pointer[workerOwner]
	ownerChangeMu sync.Mutex
	restartOwners sync.Map // agent ID to restartRegistration while a manual restart owns publication

	// AgentStartup / TerminalStartup track in-flight startups — the
	// window between OpenAgent/OpenTerminal returning and the subprocess
	// being ready. See startupstate.go.
	AgentStartup    *startupRegistry[leapmuxv1.AgentStatus]
	TerminalStartup *startupRegistry[leapmuxv1.TerminalStatus]

	// QuakeTerminals holds active quake terminals strictly in memory.
	QuakeTerminals *QuakeTerminalStore

	// PrivateEvents is the worker-local pub/sub for the E2EE-only events of
	// WorkerPrivateEvent (see PrivateEventsBus). Always non-nil after New.
	PrivateEvents *PrivateEventsBus
	// GitRepos maintains a deduped per-git_toplevel async git-status cache so
	// WatchWorkerPrivateEvents snapshots serve git metadata in O(1) without
	// spawning git subprocesses on the subscribe path. Always non-nil after New.
	GitRepos      *gitRepoCache
	checkoutRoots *checkoutRootPool
	fileFinder    *filePathIndexCache
	// closeOutcomes keeps the outcome of each close that a client requested
	// with a close_id, and publishes it on PrivateEvents. Always non-nil after
	// New.
	closeOutcomes   *tabCloseOutcomes
	branchDeletions *branchDeletionOutcomes
	notifications   recentNotifications
	// sendInputReceipts deduplicates keyed WorkerTerminalService/SendInput
	// retries per (terminal_id, request_id) with payload-fingerprint checks.
	sendInputReceipts terminalSendInputReceipts

	// TabPayloads persists (user_id, tab_id) -> TabPayload for every
	// payload-backed tab kind (FILE, IMAGE, BROWSER). Always non-nil after
	// New. The hub never sees these rows; clients fetch payloads over E2EE.
	TabPayloads *TabPayloadStore

	// AccountStore holds the titles of the workspaces and the shared memory of the owner.
	// Bootstrap sets it with SetUpAccountStore; nil in a Service that a test builds without
	// one, which answers no call of the account store.
	AccountStore *accountstore.Store

	// Browsers runs the Chromium behind the BROWSER tabs. Bootstrap sets it;
	// nil in a Service that a test builds without one, where a close of a
	// BROWSER tab releases nothing.
	Browsers            browserManager
	Notifications       *notify.Dispatcher
	WebPush             *webpush.Sender
	defaultWebPushOnce  sync.Once
	defaultWebPush      *webpush.Sender
	Messaging           *messaging.Manager
	MessagingHub        messaging.Hub
	sendWebPushTestFn   func(context.Context, db.WebPushSubscription, webpush.Payload) error
	sendMessagingTestFn func(context.Context, *leapmuxv1.MessagingChannelConfig) error
	LocateBrowserAgent  func(context.Context, userid.UserID, string) (string, error)
	// BrowserEgress is the one dial of every browser egress path: the same
	// dialer that the browser manager's sessions use, and the dial of a
	// browser_egress tunnel open, through which a routed browser session of a
	// sibling Worker reaches this Worker's network. Bootstrap sets it before
	// RegisterAll; nil in a Service that a test builds without one, which
	// refuses every browser_egress open.
	BrowserEgress *browser.EgressDialer
	// browserTabs is the per-tab state of the BROWSER tabs: their locks and
	// their pending page metadata updates. Always non-nil after New.
	browserTabs *browserTabState
	// Computer manages host-local Computer Use sessions and the leapmux-computer-use
	// companion IPC server. Bootstrap sets it before RegisterAll; nil disables
	// Computer Use in tests that build Service without one.
	Computer *computer.Manager
	// computerTabs is the per-tab state of TAB_TYPE_COMPUTER tabs: locks,
	// active uses, and close-retirement exclusion. Always non-nil after New.
	computerTabs *computerTabState
	// startedAt is when this Service was built. A BROWSER tab whose row is
	// older was restored across a restart, so its session reports SUSPENDED
	// until it opens.
	startedAt time.Time
	// devServers caches the list of ListBrowserDevServers. Always non-nil
	// after New.
	devServers *devServerLister

	// TabStatuses holds the status entries for each hosted tab in memory.
	// Always non-nil after New.
	TabStatuses *TabStatusStore

	// TabTunnels holds the tunnel sessions that the processes of this worker's
	// tabs hold open, in memory. Always non-nil after New.
	TabTunnels *TabTunnelStore

	// sshSupervisor supervises remote SSH Workers when SshEnabled is true.
	// Nil when SshEnabled is false.
	sshSupervisor *sshworker.Supervisor
	sshHostAccess sshHostAccess
	// sshPublishMu serializes SQLite ssh_hosts reads, live status overlays, and
	// SshHostsChanged broadcasts so concurrent supervisor callbacks and CRUD
	// mutations cannot reorder snapshots and resurrect deleted hosts.
	sshPublishMu sync.Mutex
	// sshHostsCache holds decoded ssh_hosts rows per (owner, hub_url) to avoid
	// repeated SQLite reads and JSON unmarshaling on supervisor progress ticks.
	sshHostsCache sshHostsCache
	// sshPublishBatch coalesces overlapping supervisor status callbacks during
	// multi-step mutations and startup auto-connect batches.
	sshPublishBatch sshPublishBatcher
	// sshAutoConnectedOwners records each owner for which ApplyWorkerIdentity
	// has already started auto_connect SSH hosts.
	sshAutoConnectedOwners sync.Map
	// sshAutoConnectGate and sshAutoConnectCtx track and cancel asynchronous
	// startup auto-connect goroutines so Shutdown drains them before DB close.
	sshAutoConnectGate   drain.Gate
	sshAutoConnectCtx    context.Context
	sshAutoConnectCancel context.CancelFunc

	// Cleanup tracks in-flight close handlers so Shutdown() can wait for
	// them to finish before DB/data-dir teardown. Close handlers must
	// Add() at entry and defer Done() so the wait in Shutdown observes
	// them even if a handler panics. A counter rather than a
	// sync.WaitGroup, because Shutdown waits for it only until the shutdown
	// deadline.
	Cleanup drain.Counter

	// remoteQuestions has each question about a changed remote that is on its way to the Hub.
	remoteQuestions sync.Map
	// passageLooks asks the loop of the passages for a look (StartMemoryPassageLoop).
	passageLooks chan struct{}
	// mergedWork caches proven HasWorkOf == Yes answers from background branch looks so
	// readCheckout recognizes a branch reused immediately after a squash merge without extra Git calls.
	mergedWorkMu sync.RWMutex
	mergedWork   map[workQuestion]bool
	// automationWorkspaces asks the loop of the workspaces of the Automations for a pass (StartAutomationWorkspaceLoop).
	automationWorkspaces chan struct{}

	// forceStops shares a process replacement result for one captured process and turn scope.
	// Closing the result channel publishes its error to every concurrent caller.
	forceStops sync.Map

	// Native tool changes can require a replacement before queued input runs.
	// The lifecycle mutex makes restart and cleanup admission atomic with shutdown.
	lifecycleMu          sync.Mutex
	sideChats            sideChatRegistry
	failoverProcessExits sync.Map // agent ID to unexpected exit sequence
	// shutdownDone closes when the one cleanup owner returns. lifecycleMu
	// protects publication, and every later shutdown caller joins this signal.
	shutdownDone       chan struct{}
	settingsUpdates    map[string]int
	queueObservation   atomic.Uint64
	automations        *AutomationEngine
	nativeTurnRestarts map[string]struct{}
	// nativeTurnRestartsInFlight counts the restart goroutines that
	// reserveNativeTurnRestart admitted, so Shutdown can wait for them until
	// its deadline.
	nativeTurnRestartsInFlight drain.Counter

	// tunnels is the worker-singleton tunnel manager built in RegisterAll. It
	// owns the half-closed idle reaper goroutine, which Shutdown stops for clean
	// teardown hygiene. registerAllWithGuards stops any prior manager before
	// reassigning this field, so a re-registration (production reconnect, or a
	// test that re-runs RegisterAll to inspect the gate map on a throwaway
	// dispatcher) cannot orphan the prior manager's reaper goroutine -- its Stop
	// would otherwise never be called, the exact leak the reaper exists to
	// prevent.
	//
	// It is an atomic.Pointer (not a plain field) for the same reason
	// owner is: the connect loop / a reconnect can re-run RegisterAll on
	// one goroutine while a signal-driven Shutdown reads it on another, with no
	// lock ordering them in code. The bootstrap sequence makes that race latent
	// today, but a plain field would be a data race under -race and a torn/nil
	// read under a future reconnect-during-shutdown; atomic.Load/Store make the
	// access safe by construction rather than by convention. nil in tests that
	// never call RegisterAll; Shutdown's nil guard covers those.
	tunnels atomic.Pointer[tunnelManager]

	// shuttingDown is set as Shutdown's FIRST act and never cleared -- the
	// process is on its way out.
	//
	// Shutdown documents a precondition ("callers must have already stopped
	// dispatching new Open/Close requests") that nothing enforced: both entry
	// points deliberately keep the Hub stream live ACROSS Shutdown so its
	// broadcasts can leave, and the dispatcher has no gate. So an OpenTerminal
	// arriving during the drains spawned a PTY that installed after both
	// disconnect-notice sweeps -- an orphaned shell with no notice -- and did
	// `wg.Add(1)` on the startup WaitGroup that WaitForInFlight was already
	// inside, which is a documented sync.WaitGroup misuse rather than merely a
	// missed message. The tab-opening handlers refuse once it is set.
	shuttingDown atomic.Bool

	// shutdownNotifiedTerminals records successful disconnect notices for
	// this shutdown. Both sweeps finish before publishing the immutable set.
	// An exit handler combines it with the terminal's hang-up request to keep
	// the existing notice while saving the latest shutdown snapshot.
	shutdownNotifiedTerminals atomic.Pointer[map[string]struct{}]

	// stopBackgroundLoops stops the service's background loops -- the orphan
	// reconciler, the boot-time agent resume sweep and the periodic retention and
	// sweep loops -- and blocks until an in-flight pass returns or the deadline
	// it receives passes. Assigned by bootstrap after the loops start, read
	// by Shutdown. See SetStopBackgroundLoops for why it cannot be part of
	// Config.
	//
	// One field for both, composed at the call site: bootstrap starts the loops
	// and is therefore the only place that knows what order they must stop in.
	stopBackgroundLoops func(*drain.Deadline)
	resumeSchedulerMu   sync.Mutex
	agentResumer        *AgentResumer

	// agentCleanups / terminalCleanups hold per-tab cleanup callbacks
	// registered by spawn*RemoteIPC and fired on close (or before a
	// restart mints a new token). Same shape, two embeddings keep the
	// terminal-vs-agent intent at the call site.
	agentCleanups    cleanupRegistry
	terminalCleanups cleanupRegistry

	// worktreeRemovalLocks serializes close and link cleanup for each tracked worktree ID.
	// WorktreeLifecycle separately protects physical directories during tab admission and removal.
	// Each map retains one lock per distinct key for the life of the Worker.
	worktreeRemovalLocks      sync.Map
	worktreeLifecycle         WorktreeLifecycle
	worktreeRemovalSelections worktreeRemovalSelections
	reviewedPushSelections    reviewedPushSelections
	// Tests can pin a loopback server CA independently of source Git config.
	reviewedPushCAFile string
	// Tests can synchronize the native invocation or supply its result.
	beforeReviewedPushLaunch           func()
	reviewedWorktreeRemoveRun          func(context.Context, gitutil.Repository, string, bool) error
	beforeReviewedTrackingRetirementFn func()
	// archiveTabLocks serializes one tab's whole archive lifecycle -- the flag
	// write AND the process teardown or resume that follows it -- keyed by tab.
	//
	// It must span both, not the write alone. The teardown reads no state after
	// the transaction commits, so an unarchive that committed in between would
	// have its freshly resumed process stopped by the earlier archive's still
	// running drain, its runtime state cleared, and an INACTIVE broadcast sent
	// for a tab whose row says active. The user sees an agent they just
	// unarchived go inactive again, with no error.
	//
	// Keyed by tab rather than one process-wide mutex, because the drain has no
	// upper time limit: StopAndWaitAgent and WaitForExit both wait for a
	// subprocess. A global lock made every archive on the worker -- and the
	// orphan reconciler's whole loop, which runs this teardown inline -- queue
	// behind one agent that ignores its stop signal. Different tabs never
	// contend. Entries are never deleted, limited by the worker's distinct-tab
	// count over its lifetime, exactly like worktreeRemovalLocks above.
	archiveTabLocks sync.Map

	// gitIndexLocks serializes INDEX-MUTATING git commands per repository:
	// `worktree add`/`remove`, `checkout`, `checkout -b`, `branch -D`, `add -A`,
	// `commit`, and local push preparation. Git guards its index with `index.lock` and simply
	// FAILS when another process holds it -- "Unable to create
	// '.git/worktrees/<branch>/index.lock': File exists. Another git process
	// seems to be running in this repository" -- so two of the worker's own git
	// commands in one repo do not queue, they break the loser.
	//
	// That is reachable on ordinary paths, not just under test load: two agents
	// can be starting in the same repository at once (each running its git-mode
	// mutation on its own startup goroutine), and DeleteBranchDialog fires every
	// tab's REMOVE close concurrently.
	//
	// Keyed by COMMON ADMINISTRATIVE DIRECTORY (gitPathInfo.CommonDir): linked
	// worktrees share one object store and one `.git/worktrees/` admin tree, so a
	// checkout inside a worktree and a `worktree add` in the main repo contend on
	// the same locks. Keying by working dir would let exactly the observed failure
	// through. Entries are never deleted, limited by the worker's distinct-repo
	// count over its lifetime.
	//
	// LOCK ORDER: worktreeRemovalLocks -> worktreeLifecycle -> gitIndexLocks.
	// closeTabCommon holds the per-worktree removal lock across a sequence that
	// ends in `git worktree remove`, so the inner acquisition happens there.
	// Nothing may take a removal lock while holding an index lock.
	gitIndexLocks sync.Map

	// terminalTitleMu keeps the saved and live titles in order across startup,
	// rename, and exit. Release it before sending events or waiting for a shell.
	terminalTitleMu sync.Mutex

	// terminalBellMu / lastBellAt coalesce TerminalBell broadcasts per terminal
	// (programs can emit BEL per keystroke).
	terminalBellMu sync.Mutex
	lastBellAt     map[string]time.Time

	// terminalLiveSignals tracks ephemeral OSC title and progress signals so
	// TerminalStateLevel snapshots and updates stay current.
	terminalLiveSignalsMu sync.Mutex
	terminalLiveSignals   map[string]terminalLiveSignal

	// activeControlDeliveries tracks in-flight control response deliveries by
	// deliveryID -> originClientID strictly in RAM. Cleared on Worker restart so
	// recovered PENDING rows still surface ErrDeliveryUncertain.
	activeControlDeliveriesMu sync.Mutex
	activeControlDeliveries   map[string]string
}

// cleanupRegistry holds id → cleanup callbacks under a single mutex.
// Used twice on Service (agentCleanups, terminalCleanups) so the two
// tab kinds keep distinct namespaces.
type tabCleanupLock struct {
	mutex sync.Mutex
	users int
}

type cleanupRegistry struct {
	mu sync.Mutex
	m  map[string]controlIPCResource
	// claimed holds ids whose row exists but whose cleanup has not been
	// registered yet -- the startup window between createAgentRecord / the
	// terminal upsert and spawnControlIPC's register call.
	claimed map[string]struct{}
	// closedWhileClaimed holds claimed ids that run() was called for before their
	// cleanup arrived. register() sees the mark and retires the new resource
	// immediately instead of storing a cleanup for a tab that is already closed.
	//
	// Without this pair, a reap landing in that window made run() a silent no-op
	// and the cleanup registered afterwards was never fired by anyone: the tab's
	// unix-socket listener stayed open and its delegation token unrevoked for the
	// life of the worker process. It is also what lets the orphan reconciler read
	// only OPEN rows -- it no longer needs to re-tear-down closed rows on every
	// pass just to cover this gap.
	closedWhileClaimed map[string]struct{}
	// locks serializes per-tab resource transitions (register/replace/close/retire)
	// with per-tab artifact publication transactions without holding the
	// worker-wide r.mu across SQLite I/O.
	locks map[string]*tabCleanupLock
}

func (r *cleanupRegistry) lockTab(id string) func() {
	r.mu.Lock()
	if r.locks == nil {
		r.locks = make(map[string]*tabCleanupLock)
	}
	entry := r.locks[id]
	if entry == nil {
		entry = &tabCleanupLock{}
		r.locks[id] = entry
	}
	entry.users++
	r.mu.Unlock()
	entry.mutex.Lock()
	return func() {
		entry.mutex.Unlock()
		r.mu.Lock()
		entry.users--
		if entry.users == 0 {
			delete(r.locks, id)
		}
		r.mu.Unlock()
	}
}

type controlIPCResource struct {
	cleanup  func()
	launchID string
}

// claim records that id's row exists and a cleanup for it is coming. Callers
// claim as soon as the row is durable, and must abandonClaim if they abort
// before registering.
func (r *cleanupRegistry) claim(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimLocked(id)
}

// claimLocked is claim for a caller that already holds r.mu, so the claimed
// map's lazy initialization has one definition. replace claims as part of a
// wider critical section and cannot call claim itself.
func (r *cleanupRegistry) claimLocked(id string) {
	if r.claimed == nil {
		r.claimed = map[string]struct{}{}
	}
	r.claimed[id] = struct{}{}
}

// abandonClaim drops a claim whose spawn aborted before registering, so a failed
// startup cannot leave an entry behind.
//
// It leaves closedWhileClaimed alone. That mark records a fact -- a close ran
// for this tab -- and abandoning a claim does not undo it. Erasing it lets a
// LATER spawn for the same tab store a cleanup that nothing will ever run: a
// relaunch whose factory degrades abandons its claim, and the relaunch after
// that one registers a live socket for a tab whose teardown already finished.
// register is the only consumer of the mark, and it deletes it when it acts on
// it, so the mark costs one empty map entry for a tab that closes and never
// registers again.
func (r *cleanupRegistry) abandonClaim(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.claimed, id)
}

// register stores the cleanup for id, and reports whether it stored it. A false
// return means register retired the resource on the spot because the tab closed
// while the spawn was still starting; the caller then owns nothing, and a
// deferred retire of its own would find no entry and do nothing.
func (r *cleanupRegistry) register(id string, fn func()) (stored bool) {
	return r.registerResource(id, controlIPCResource{cleanup: fn})
}

func (r *cleanupRegistry) registerResource(id string, resource controlIPCResource) bool {
	unlock := r.lockTab(id)
	r.mu.Lock()
	if _, closed := r.closedWhileClaimed[id]; closed {
		// The tab was closed while this spawn was still starting. Retire the
		// resource now rather than storing a cleanup nobody will ever run.
		delete(r.closedWhileClaimed, id)
		delete(r.claimed, id)
		r.mu.Unlock()
		unlock()
		if resource.cleanup != nil {
			resource.cleanup()
		}
		return false
	}
	delete(r.claimed, id)
	if r.m == nil {
		r.m = make(map[string]controlIPCResource)
	}
	r.m[id] = resource
	r.mu.Unlock()
	unlock()
	return true
}

// replace retires the cleanup currently registered for id and claims id for the
// incoming one, for a caller that is SWAPPING one live resource for another
// rather than tearing the tab down. It returns after the old cleanup runs.
//
// It is not run()+claim(), and the difference is the closedWhileClaimed mark.
// run() leaves that mark when it finds a claim and no cleanup -- the window in
// which a spawn's row exists but its cleanup has not landed yet -- and the mark
// means "the tab was closed". A re-mint is not a close, so re-adding a claim
// after run() left one would make the re-mint's OWN register retire the socket
// it just created, and the relaunched process would come up with no remote
// control. Consuming the claim silently is the honest reading: nobody closed
// anything, the earlier spawn's cleanup is simply obsolete.
//
// A mark that was ALREADY there is left alone: that one records a real close,
// and the caller's register must still honour it.
func (r *cleanupRegistry) replace(id string) {
	unlock := r.lockTab(id)
	r.mu.Lock()
	resource := r.m[id]
	delete(r.m, id)
	// The claim is set, not deleted and re-added: a claim already here belongs to
	// a spawn whose cleanup did not land yet, and this one subsumes it.
	r.claimLocked(id)
	r.mu.Unlock()
	unlock()
	if resource.cleanup != nil {
		resource.cleanup()
	}
}

// closeTab retires the cleanup for a tab that is going away FOR EVER, and marks
// the id so nothing registers a fresh resource under it again.
//
// The mark is unconditional, which is the whole difference from retire. A close
// runs its teardown BEFORE it stamps closed_at, so between the two a relaunch
// reads an open row, passes every guard, mints a socket and registers it -- and
// nothing runs that cleanup again, because this close already fired. Marking on
// the way out is what makes register retire such a socket on the spot instead of
// storing it for a tab no client can see.
//
// register consumes the mark, so it costs one empty map entry for a tab that
// closes and never registers again. Tab ids are unique and never reused, so a
// leftover entry can only ever be read by a spawn for that same dead tab.
func (r *cleanupRegistry) closeTab(id string) {
	r.runAndMark(id, true)
}

// retire runs the cleanup for id WITHOUT marking the tab closed, for a caller
// rolling back its own startup rather than tearing the tab down.
//
// A failed startup is not a close: the tab stays open and the user can restart
// it. Marking here would tombstone a live tab, and the next restart's register
// would retire the socket it had just minted -- the process would come up with
// no remote control, which is the exact failure the mark exists to prevent,
// reintroduced by the mark itself.
func (r *cleanupRegistry) retire(id string) {
	r.runAndMark(id, false)
}

// retireAll starts one retire per stored id, counted into wait.
//
// Shutdown runs it for both registries: after a SwitchMode the previous
// server still answers its socket, removeStaleSocket then fails with "already
// in use", and spawnControlIPC starts the replacement tab with no
// LEAPMUX_CONTROL_* -- and the delegation is never released. The retires run
// concurrently, because each cleanup can spend releaseRevokeTimeout on a
// network revoke. retire marks nothing closed, so a tab stays restorable
// after the process exits.
func (r *cleanupRegistry) retireAll(wait *drain.Counter) {
	r.mu.Lock()
	ids := make([]string, 0, len(r.m))
	for id := range r.m {
		ids = append(ids, id)
	}
	r.mu.Unlock()
	for _, id := range ids {
		wait.Add()
		go func(id string) {
			defer wait.Done()
			r.retire(id)
		}(id)
	}
}

func (r *cleanupRegistry) runAndMark(id string, markClosed bool) {
	unlock := r.lockTab(id)
	r.mu.Lock()
	resource, ok := r.m[id]
	delete(r.m, id)
	_, claimed := r.claimed[id]
	delete(r.claimed, id)
	// Mark when the tab is gone, or when a spawn claimed the id and its cleanup
	// is still on its way -- register acts on the mark in both cases.
	if markClosed || (!ok && claimed) {
		if r.closedWhileClaimed == nil {
			r.closedWhileClaimed = map[string]struct{}{}
		}
		r.closedWhileClaimed[id] = struct{}{}
	}
	r.mu.Unlock()
	unlock()
	if ok && resource.cleanup != nil {
		resource.cleanup()
	}
}

// spawnControlIPC mints LEAPMUX_CONTROL_* env vars and registers the
// matching cleanup so a later close (or pre-restart re-mint) retires
// the token. kind is the user-facing tab type ("agent" or "terminal")
// — embedded in the log message and the slog id field. phase is an
// optional correlation tag ("open" / "restart" for terminals, empty
// for agents). Returns (nil, nil) when RemoteIPC is disabled or the
// factory fails DEGRADABLY; in both cases the tab still spawns, just
// without remote control.
//
// It returns a non-nil error ONLY for ErrMissingIdentity, which is
// fatal: callers MUST abort the spawn rather than continue without
// remote control, because a tab started as nobody surfaces to the user
// as an unrelated "socket not configured" error from `leapmux control`
// with nothing naming the cause. The factory call is supplied as a closure so the
// generic helper doesn't have to know about the AgentSpawnInfo /
// TerminalSpawnInfo type split.
func (svc *Service) spawnControlIPC(
	kind, tabID, phase string,
	register func(string, func()) bool,
	call func() ([]string, func(), error),
) (envs []string, owned bool, err error) {
	if svc.ControlIPC == nil {
		return nil, false, nil
	}
	envs, cleanup, err := call()
	if err != nil {
		attrs := []any{kind + "_id", tabID, "error", err}
		if phase != "" {
			attrs = append(attrs, "phase", phase)
		}
		// A missing identity is FATAL, not degradable. Every other factory
		// failure loses remote control and keeps the tab; this one would start
		// the tab as nobody, and the symptom the user hits is an unrelated
		// "socket not configured" error from `leapmux control` with nothing
		// naming the cause. Fail the spawn so it reports itself.
		if errors.Is(err, ErrMissingIdentity) {
			slog.Error("remote IPC spawn has no user identity; refusing to start "+kind, attrs...)
			return nil, false, err
		}
		slog.Warn("remote IPC factory failed; "+kind+" will start without remote control", attrs...)
		return nil, false, nil
	}
	// owned is what the registry STORED, not what the env vars imply. The two
	// come from different values, so a factory result with one and not the other
	// would leave a caller's deferred retire pointed at an entry that is not
	// there -- and register itself declines to store when the tab closed while
	// this spawn was starting, because it retires the resource on the spot.
	if cleanup != nil {
		owned = register(tabID, cleanup)
	}
	return envs, owned, nil
}

// agentStartupTimeout returns the configured agent startup timeout,
// or the default if not set.
func (svc *Service) agentStartupTimeout() time.Duration {
	if svc.AgentStartupTimeout > 0 {
		return svc.AgentStartupTimeout
	}
	return config.DefaultAgentStartupTimeout
}

// clockTimeout returns a context that svc.Clock cancels after d, so that a test
// can expire it on a mock clock. A context.WithTimeout would expire on the wall
// clock only. tag identifies the timer to a test clock.
func (svc *Service) clockTimeout(ctx context.Context, d time.Duration, tag string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	timer := svc.Clock.AfterFunc(d, cancel, tag)
	return ctx, func() {
		timer.Stop(tag)
		cancel()
	}
}

// agentAPITimeout returns the configured API timeout, or the default if not set.
func (svc *Service) agentAPITimeout() time.Duration {
	if svc.APITimeout > 0 {
		return svc.APITimeout
	}
	return agent.DefaultAPITimeout
}

// Config is the full injected wiring for a Service. Every field a worker
// entry point supplies lives here, so "did I remember to set Send?" is a
// question the struct literal answers rather than one Init discovers at
// runtime.
//
// It is a struct rather than a parameter list because the two adjacent
// path strings are otherwise silently swappable, and because the set has
// grown past what positional arguments can keep readable. Service embeds
// it, so every field below is readable as svc.<Field>.
type Config struct {
	LifecycleInventory func(context.Context, userid.UserID, string) (*LifecycleInventory, error)
	WorkerControl      lifecycle.WorkerControl
	SetupAccount       func(context.Context) (devtools.Account, error)
	SetupCommandSource string

	ResolveTabPublication func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.ResolveTabPublicationResponse, error)
	HubAuthorityID        string
	ReplacePublishedTab   func(context.Context, *leapmuxv1.ReplacePublishedTabRequest) (*leapmuxv1.ReplacePublishedTabResponse, error)
	// PublishTab and CancelTabPublication use this Worker's captured Hub credential.
	PublishTab            func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error)
	CancelTabPublication  func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error)
	ReserveCheckoutPin    func(context.Context) (*leapmuxv1.ReserveCheckoutPinResponse, error)
	CheckPinRetirement    func(context.Context, []string) (*leapmuxv1.CheckPinRetirementResponse, error)
	CheckTabRetirement    func(context.Context, []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error)
	PlaceNativeAgentTab   func(context.Context, *leapmuxv1.PlaceNativeAgentTabRequest) (*leapmuxv1.PublishedTab, error)
	RetireNativeAgentTabs func(context.Context, *leapmuxv1.TabIdent) error
	// CheckNotificationWorkspace verifies a workspace under the Worker's owner.
	CheckNotificationWorkspace func(context.Context, string) error

	// CreateAutomationWorkspace and DeleteAutomationWorkspace create and delete the workspace of an Automation at the Hub.
	// ListAutomationWorkspaces returns those of the given ones that exist.
	CreateAutomationWorkspace func(ctx context.Context, workspaceID string) error
	DeleteAutomationWorkspace func(ctx context.Context, workspaceID string) error
	ListAutomationWorkspaces  func(ctx context.Context, workspaceIDs []string) ([]*leapmuxv1.AutomationWorkspace, error)
	// ListOwnedTabs returns each tab of this Worker that the Hub has, with its workspace.
	ListOwnedTabs func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error)
	// HubConnected reports whether the Worker has a connection to its Hub. Nil means that it has none, and then no event of
	// an Automation starts a run. Report each change with NoteHubConnection.
	HubConnected func() bool

	// Enforced: New panics if Channels, Send, or Agents is missing.
	Channels *channel.Manager // E2EE channel manager (for session lookups)
	Send     SendFunc         // Forwards messages to the Hub via WebSocket
	Agents   *agent.Manager

	// Supplied by every worker entry point, but not validated by New.
	// A nil dependency fails when an operation first uses it.
	DB        *sql.DB
	Terminals *terminal.Manager

	HomeDir string // Empty disables ~ expansion in workspace paths
	DataDir string // Empty makes data-dir-relative paths resolve to CWD

	// Optional.
	WorkerID string                // This worker's ID (set after registration)
	Name     string                // Worker display name (from LEAPMUX_WORKER_NAME, defaults to hostname)
	Icon     string                // Worker icon identifier (os:<name>, platform:<name>, or lucide:<name>)
	Color    leapmuxv1.WorkerColor // Worker theme palette color slot
	// ControlCLI is the absolute path of the leapmux binary used for control IPC
	// links and local-binary SSH provisioning (never falls back to os.Executable).
	ControlCLI string
	// HubEndpoint is the Worker's Hub transport endpoint. Used to derive the
	// canonical Hub scope for ssh_hosts SQLite rows and as the SSH bridge
	// upstream when HubBridgeDial is nil.
	HubEndpoint *hubtransport.Endpoint
	// EncryptionMode is the gateway Worker's configured E2EE encryption mode
	// ("classic" or "post-quantum"), forwarded to remote SSH Workers spawned by
	// sshSupervisor. Empty defaults to post-quantum.
	EncryptionMode string
	// SshEnabled enables Worker-hosted SshHostService supervision.
	SshEnabled bool
	// SshAuthBroker, when non-nil, supplies Desktop interactive SSH sign-in
	// grants, local askpass IPC, conditional HostAgentProxy, and session/OS
	// keyring credentials. Nil on headless/remote Workers (strict BatchMode=yes).
	SshAuthBroker sshworker.InteractiveAuthBroker
	// BrowserEnabled is --browser-enabled: false refuses every browser tab
	// and every WorkerBrowserService call.
	BrowserEnabled bool
	// ModelCatalogSettings decides whether and from where the Worker downloads
	// the model catalog. The zero value never downloads.
	ModelCatalogSettings modelcatalog.Settings
	// HubBridgeDial, when non-nil, takes precedence over HubEndpoint as the SSH
	// bridge proxy upstream so Solo Workers never dial local IPC.
	HubBridgeDial func(context.Context) (net.Conn, error)
	// DirectHubURL supplies the HTTP(S) Hub URL used for SSH_TRANSPORT_MODE_DIRECT.
	DirectHubURL func(context.Context) string
	// SeedRegisteredBy seeds the worker owner. The Hub is the authority
	// and re-delivers it on every Connect, so an entry point that expects
	// the Hub to supply it leaves this empty (see ApplyWorkerIdentity).
	//
	// Named "Seed" rather than "RegisteredBy" because Service embeds
	// Config and already has a RegisteredBy() accessor over the atomic the
	// Hub writes; a promoted field of that name would compile while
	// shadowing nothing and reading like the live value.
	SeedRegisteredBy    string
	AgentStartupTimeout time.Duration             // Timeout for agent startup handshake (default: 5m)
	APITimeout          time.Duration             // Timeout for JSON-RPC requests (default: 10s)
	UseLoginShell       bool                      // Wrap claude invocation in user's login shell
	WakeLock            *wakelock.ActivityTracker // Keep-awake tracker (nil = disabled)
	// MaxMessageSize is the worker's configured application payload budget
	// (0 = contracts.MaxMessageSize). Raises agent stdout scanner ceiling
	// and ReadFile's payload budget; other stream sends still reject at
	// sendEncrypted when the reassembled frame exceeds the negotiated gate.
	MaxMessageSize int
	// Clock supplies the startup and output-retry timers. Nil installs the real clock.
	//
	// bootstrap.Wire passes the Client's clock, so the reader-drain grace inside
	// a tab's terminal and that same tab's pending-resize wait run on ONE clock.
	// Built here instead, they would run on two, and a test could drive only the
	// half it reached.
	Clock quartz.Clock
	// ShutdownDeadline ends every wait of Shutdown; see
	// lifecycle.ShutdownDrainTimeout. worker.Run starts it when the run
	// context ends, and a combined instance shares it with its Hub. Nil
	// installs an unstarted deadline on Clock, which Shutdown never starts.
	ShutdownDeadline *drain.Deadline
}

// New creates a fully wired Service.
//
// It panics if Channels, Send, or Agents is missing. Both worker entry
// points supply all three. Config makes an omission visible at the struct
// literal; these checks also reject an empty or partially filled value
// during construction.
//
// There is no second Init step. There used to be, because Channels and
// Send arrived after construction -- Config carries them now, so a
// separate call could only be forgotten. What genuinely cannot happen in
// a constructor is the DB work that restores persisted runtime state; that is
// RestoreState, which says so in its name.
func New(cfg Config) *Service {
	if cfg.Channels == nil {
		panic("service.New: Channels must be set")
	}
	if cfg.Send == nil {
		panic("service.New: Send must be set")
	}
	// Every provider plugin the service consults comes from the manager's
	// registry, so a Service without one could not start or read any agent.
	if cfg.Agents == nil {
		panic("service.New: Agents must be set")
	}
	if cfg.PublishTab == nil {
		panic("service.New: PublishTab must be set")
	}
	if cfg.ResolveTabPublication == nil {
		panic("service.New: ResolveTabPublication must be set")
	}
	if cfg.CancelTabPublication == nil {
		panic("service.New: CancelTabPublication must be set")
	}

	// Written back into cfg before the copy below, so Service.Clock reads the
	// installed clock rather than nil.
	if cfg.Clock == nil {
		cfg.Clock = quartz.NewReal()
	}
	if cfg.ShutdownDeadline == nil {
		cfg.ShutdownDeadline = drain.NewDeadline(cfg.Clock, lifecycle.ShutdownDrainTimeout)
	}

	queries := db.New(cfg.DB)
	watchers := NewWatcherManager()
	output := NewOutputHandler(cfg.DB, queries, watchers, cfg.Agents, cfg.WakeLock, cfg.Clock)
	sshAutoConnectCtx, sshAutoConnectCancel := context.WithCancel(context.Background())
	setupContext, cancelSetup := context.WithCancel(context.Background())
	svc := &Service{development: development.New(cfg.DataDir, cfg.HomeDir, cfg.Clock), setupContext: setupContext, cancelSetup: cancelSetup, setupStartupDone: make(chan struct{}), passageLooks: make(chan struct{}, 1), automationWorkspaces: make(chan struct{}, 1),
		Config:                 cfg,
		checkoutRoots:          newCheckoutRootPool(),
		memoryOriginTimeout:    defaultMemoryOriginTimeout,
		memoryCloneReadTimeout: defaultMemoryCloneReadTimeout,
		displayName:            cfg.Name,
		icon:                   cfg.Icon,
		color:                  cfg.Color,
		Queries:                queries,
		Watchers:               watchers,
		Output:                 output,
		commands:               newAgentCommandsStore(cfg.Clock),
		AgentStartup:           newAgentStartupRegistry(cfg.Clock),
		TerminalStartup:        newTerminalStartupRegistry(cfg.Clock),
		QuakeTerminals:         NewQuakeTerminalStore(),
		PrivateEvents:          NewPrivateEventsBus(),
		ModelCatalog: modelcatalog.NewService(modelcatalog.Config{
			Settings: cfg.ModelCatalogSettings,
			Dir:      filepath.Join(cfg.DataDir, "model-catalog"),
			Clock:    cfg.Clock,
		}),
		sshAutoConnectCtx:       sshAutoConnectCtx,
		sshAutoConnectCancel:    sshAutoConnectCancel,
		lastBellAt:              make(map[string]time.Time),
		terminalLiveSignals:     make(map[string]terminalLiveSignal),
		activeControlDeliveries: make(map[string]string),
	}
	svc.automations = newAutomationEngine(svc, automation.NewCheckRunner(cfg.Clock), rand.Int64N)
	watchers.recordTerminalFact = svc.recordTerminalFact
	watchers.recordAgentFact = svc.recordAgentFact
	watchers.resolveReplyText = svc.replyTextOfMessage
	// The seed is config data, so it is minted here -- the one place the raw
	// string exists -- rather than inside the setter.
	if seed, ok := userid.New(cfg.SeedRegisteredBy); ok {
		svc.SetRegisteredBy(seed)
		svc.inspectScratchInventory(setupContext)
	}
	svc.TabPayloads = NewTabPayloadStore(svc.Queries, svc.PrivateEvents, &svc.worktreeLifecycle, svc.DisplayName)
	svc.browserTabs = newBrowserTabState()
	svc.computerTabs = newComputerTabState()
	svc.discoveryUploads.label = "artifact discovery"
	svc.groupUploads.label = "artifact group upload"
	svc.thumbnailCache = newArtifactThumbnailCache()
	svc.archiveCache = newArtifactArchiveCache()
	svc.reviewedPushSelections.clock = cfg.Clock
	svc.worktreeRemovalSelections.clock = cfg.Clock
	svc.startedAt = cfg.Clock.Now()
	svc.devServers = svc.newDevServerLister(cfg.Clock, machineDevServerSources())
	svc.TabStatuses = NewTabStatusStore(svc.PrivateEvents)
	svc.TabTunnels = NewTabTunnelStore(svc.PrivateEvents)
	svc.branchDeletions = &branchDeletionOutcomes{}
	svc.closeOutcomes = newTabCloseOutcomes(svc.Clock, svc.PrivateEvents)
	if cfg.SshEnabled {
		svc.sshSupervisor = newWorkerSshSupervisor(svc)
	}
	queueAdapter := &agentInputQueueAdapter{svc: svc}
	svc.creations = newTabCreationCoordinator(svc)
	queueStore := inputqueue.NewStore(cfg.DB, cfg.Clock)
	queueStore.SetCreationScope(func() (string, string, string, bool) {
		if svc.WorkerID == "" {
			return "", "", "", false
		}
		owner, ok := userid.OwnerFilter(svc.RegisteredBy())
		if !ok {
			return "", "", "", false
		}
		return owner, svc.WorkerID, svc.HubAuthorityID, true
	})
	queueStore.SetSpanLinesSnapshot(func(agentID string) string {
		return svc.Output.snapshotSpanLines(agentID, "")
	})
	queueStore.SetCanSteerText(svc.canSteerText)
	svc.InputQueue = inputqueue.NewManager(queueStore, queueAdapter, queueAdapter)
	svc.Output.onCommandsChanged = svc.handleCommandsChanged
	svc.Output.publishCommandsChanged = svc.publishCommandsChanged
	svc.Output.SetQueuedInputDispatchFunc(svc.queuedInputDispatch)
	svc.Output.SetInputProcessStateFunc(func(agentID string) {
		if _, err := svc.InputQueue.RefreshSnapshot(bgCtx(), agentID); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Warn("refresh agent input metadata after process state changed failed", "agent_id", agentID, "error", err)
		}
	})
	svc.Output.SetBackgroundWorkFunc(func(rootAgentID string) {
		if err := svc.InputQueue.BackgroundWorkChangedTree(bgCtx(), rootAgentID); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Warn("reconcile agent input queue tree after background work changed failed", "root_agent_id", rootAgentID, "error", err)
		}
	})
	svc.Output.SetActivityPublishedFunc(func(agentID string, decision activityPublishDecision) {
		if decision.settling {
			switch decision.settleCause {
			case leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED:
				if decision.isRoot {
					svc.recordTabEnd(bgCtx(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
				}
			case leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_PROCESS_EXIT:
				svc.recordTabEnd(bgCtx(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, nil)
			case leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_UNSPECIFIED,
				// The control request itself records the attention (reconcileInputTabAttention via onControlsChanged), because a
				// second request or a non-blocking question settles nothing.
				leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_INPUT_REQUIRED:
			}
		}
		svc.publishAgentState(bgCtx(), agentID, "", 0)
		if decision.state == leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING {
			svc.automations.noteWork(agentID)
		} else {
			svc.automations.note(agentID)
		}
	})
	svc.Output.SetUntrustedFolderFunc(svc.automations.noteUntrustedFolder)
	cfg.WakeLock.SetWorkCheck(svc.workRuns)
	svc.Output.SetAutomaticAnswerFuncs(func() bool { return svc.sharedMemoryOn(bgCtx()) }, svc.startAutomaticAnswer)
	svc.Output.SetPrivateEventCallbacks(
		func(agentID string) {
			svc.publishAgentState(bgCtx(), agentID, "", 0)
			svc.automations.note(agentID)
		},
		func(agentID string, requested bool) {
			svc.publishAgentControls(bgCtx(), agentID)
			svc.reconcileInputTabAttention(bgCtx(), agentID, requested)
			svc.automations.note(agentID)
		},
		func(agentID string) {
			if owner := svc.RegisteredBy(); !owner.IsZero() && svc.PrivateEvents != nil {
				svc.PrivateEvents.PublishAgentTurnEnd(owner, agentID)
			}
		},
		func(agentID string) {
			if owner := svc.RegisteredBy(); !owner.IsZero() && svc.PrivateEvents != nil {
				svc.PrivateEvents.PublishAgentInputReplyChanged(owner, agentID)
			}
		},
		func(workingDir string) {
			if workingDir != "" && svc.GitRepos != nil {
				svc.GitRepos.TriggerRefresh(workingDir)
			}
		},
	)
	// The one turn flag every provider publishes. A queue that already closed
	// admission refuses it, and a Worker shutdown stops every agent it runs --
	// so that refusal is the expected end of the signal, not a fault to report.
	svc.Output.SetTurnStateFunc(func(agentID string, admission agent.TurnStateAdmission) {
		state, lease := admission.Acquire()
		if lease == nil {
			return
		}
		lease.Release()
		if !state.Active && svc.Agents.NativeTurnRestartRequired(agentID) && svc.scheduleNativeTurnRestart(agentID, admission) {
			return
		}
		_, err := svc.InputQueue.ReconcileProviderTurn(bgCtx(), agentID, admission)
		if err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Warn("reconcile agent input queue with the provider's turn flag failed",
				"agent_id", agentID, "error", err)
		}
	})
	svc.Output.SetCompactionEndedFunc(svc.InputQueue.NotifyDependencyReady)
	svc.Output.SetRequeueDroppedInputFunc(svc.requeueDroppedInput)
	svc.Output.resolveSteer = func(agentID string, resolution agent.SteerResolution) (bool, error) {
		matched, err := svc.InputQueue.ResolveSteer(bgCtx(), agentID, resolution)
		if errors.Is(err, inputqueue.ErrManagerStopped) {
			return false, nil
		}
		return matched, err
	}
	svc.Output.SetSteerEchoFuncs(func(agentID string, count int) error {
		_, err := svc.InputQueue.AcceptEchoedSteers(bgCtx(), agentID, count)
		if errors.Is(err, inputqueue.ErrManagerStopped) {
			return nil
		}
		return err
	}, func(agentID string, count int) error {
		_, err := svc.InputQueue.RequeueDroppedSteers(bgCtx(), agentID, count)
		if errors.Is(err, inputqueue.ErrManagerStopped) {
			return nil
		}
		return err
	}, func(agentID string, count int) error {
		_, err := svc.InputQueue.ResolveUnechoedSteers(bgCtx(), agentID, count)
		if errors.Is(err, inputqueue.ErrManagerStopped) {
			return nil
		}
		return err
	})
	svc.startAgentFn = svc.initialAgentLauncher()
	svc.startBackgroundAgentFn = svc.Agents.StartBackgroundAgent
	svc.createAgentRecordFn = func(ctx context.Context, q *db.Queries, p db.CreateAgentParams) error { return q.CreateAgent(ctx, p) }
	svc.getAgentByIDFn = svc.Queries.GetAgentByID
	svc.sendControlResponseFn = func(agentID string, answer agent.RawInput) error {
		return svc.Agents.SendRawInput(agentID, answer)
	}
	svc.updateAgentSettingsFn = svc.Agents.UpdateSettings
	svc.batchGitStatusFn = gitutil.BatchGetGitStatus
	// Sharing svc.Clock with GitRepos is impossible here because quartz.Mock.Advance
	// refuses to advance past an earlier pending timer (even with timer tags), which
	// breaks tests that pass a mock svc.Clock and advance 250ms..5m for retry,
	// worktree, or deletion timers while a 200ms git debounce timer is armed.
	svc.GitRepos = newGitRepoCache(quartz.NewReal(), gitRepoCacheDebounce,
		func(ctx context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
			return svc.batchGitStatusFn(ctx, dirs)
		},
		func(toplevel string, status *leapmuxv1.GitRepoStatus) {
			if owner := svc.RegisteredBy(); !owner.IsZero() {
				svc.PrivateEvents.PublishGitRepoState(owner, toplevel, status)
			}
		},
	)
	svc.fileFinder = newFilePathIndexCache(svc.Clock)
	svc.GitRepos.SetOnDirsResolved(svc.republishTabsForGitDirs)
	svc.GitRepos.SetOnFlushed(svc.lookForMemoryPassages)
	svc.GitRepos.SetOnToplevelChanged(svc.fileFinder.InvalidateToplevel)

	// Wire automatic retries to the input queue, which owns the scheduled
	// items, their deadlines, and the server-error backoff. A provider asks
	// through its service facet; the queue publishes like any other input.
	svc.Output.SetAutoRetryFuncs(
		func(agentID string, schedule agent.AutoRetrySchedule) {
			logAutoRetryError("schedule an automatic retry", agentID,
				svc.InputQueue.ScheduleAutoRetry(bgCtx(), agentID, schedule), "kind", schedule.Kind.String())
		},
		func(agentID string, kind leapmuxv1.AgentInputKind, admission agent.AutoRetryAdmission, match agent.UsageLimitMatch) {
			logAutoRetryError("cancel an automatic retry", agentID,
				svc.InputQueue.CancelAutoRetry(bgCtx(), agentID, kind, admission, match), "kind", kind.String())
		},
		func(agentID string) {
			logAutoRetryError("cancel the automatic retries", agentID, svc.InputQueue.CancelAutoRetries(bgCtx(), agentID))
		},
	)
	// Let PersistSettingsRefresh detect the startup window so it doesn't
	// clobber a settings change made mid-startup (see SetAgentStartingFunc).
	// Read through svc, as the closure below does.
	svc.Output.SetAgentStartingFunc(func(agentID string) bool {
		return svc.AgentStartup.startupWindowOpen(agentID)
	})
	// Keep a late provider push from reporting ACTIVE while a close of its tab
	// is in progress (see SetAgentClosingFunc). Read through svc, as above, so
	// a test that replaces the registry is still the one consulted.
	svc.Output.SetAgentClosingFunc(func(agentID string) bool {
		return svc.AgentStartup.closing(agentID)
	})

	return svc
}

func (svc *Service) startAgent(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
	return svc.startAgentWithTurnReset(ctx, opts, sink, svc.agentLauncher())
}

func (svc *Service) agentLauncher() agentLauncher {
	if svc.startAgentFn != nil {
		return svc.startAgentFn
	}
	return svc.Agents.StartAgent
}

// startAgentWithTurnReset retires stopped-process controls and reconciles queue
// activity around a process startup. The caller owns its lifecycle or startup.
func (svc *Service) startAgentWithTurnReset(ctx context.Context, opts agent.Options, sink agent.ProviderServices, start agentLauncher) (settings map[string]string, err error) {
	noteEnd := svc.automations.noteStart(opts.AgentID)
	defer func() { noteEnd(err) }()
	finish := svc.semanticEvents.agentMutations.begin(opts.AgentID)
	defer finish()
	live, err := svc.Queries.CanWatchAgentHistory(ctx, opts.AgentID)
	if err != nil {
		return nil, fmt.Errorf("check the agent before starting its process: %w", err)
	}
	if !live || svc.AgentStartup.closing(opts.AgentID) {
		return nil, errAgentClosedDuringLaunch
	}
	// Every start of an agent passes here, also a second program of one start, so no
	// path can go around the rule.
	if err := svc.checkProgramStart(ctx, opts.AgentID); err != nil {
		return nil, err
	}
	// Again at each start, because the first input of the user changes the answer.
	if opts.RunTrust, err = svc.runTrust(ctx, opts.AgentID, opts.WorkingDir); err != nil {
		return nil, fmt.Errorf("%w: %w", errAgentProcessStartBlocked, notReadyStoreFault(err))
	}
	if err := svc.verifyAgentDirectories(ctx, agentDirectories{WorkingDir: opts.WorkingDir, AdditionalDirs: opts.AdditionalDirs, ScratchID: opts.ScratchID}); err != nil {
		return nil, err
	}
	selection, err := svc.tabWorktreeForLaunch(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, opts.AgentID, opts.WorkingDir)
	if err != nil {
		return nil, err
	}
	if selection != nil {
		opts.LaunchVerification = selection.launchVerification()
	} else if opts.ScratchID != "" {
		owner, id, path := svc.RegisteredBy(), opts.ScratchID, opts.WorkingDir
		opts.LaunchVerification = &launch.Verification{VerifyDestination: func(ctx context.Context) error {
			return svc.verifyScratchFolder(ctx, owner, id, path)
		}}
	}
	if err := svc.retireStoppedProcessControls(opts.AgentID); err != nil {
		return nil, fmt.Errorf("%w: %w", errAgentProcessStartBlocked, notReadyStoreFault(err))
	}
	opts, err = svc.preparePendingPermissionPreset(ctx, opts)
	if err != nil {
		return nil, err
	}
	// Release ConfirmStartupPrompt's captured startupEntry/GitRepoStatus once
	// startup returns, because several providers retain opts by value for the
	// running agent's lifetime.
	if opts.ConfirmStartupPrompt != nil {
		var active atomic.Pointer[agent.StartupPromptConfirmer]
		fn := opts.ConfirmStartupPrompt
		active.Store(&fn)
		defer active.Store(nil)
		opts.ConfirmStartupPrompt = func(promptCtx context.Context, prompt agent.StartupPrompt) (bool, error) {
			if cur := active.Load(); cur != nil {
				return (*cur)(promptCtx, prompt)
			}
			return false, errors.New("agent startup is no longer active")
		}
	}
	// A new process owns no turn. See NoteAgentProcessStarted for why this does
	// not wait for the old process's exit handler to have said so.
	svc.failoverProcessExits.Delete(opts.AgentID)
	svc.Output.NoteAgentProcessStarted(opts.AgentID)
	svc.abandonUnownedTurn(opts.AgentID)
	opts.MemoryStartText = svc.memoryStartText(context.WithoutCancel(ctx), opts)
	opts.SharedMemory = svc.sharedMemoryOn(ctx)
	settings, err = start(ctx, opts, sink)
	if err == nil {
		// A handshake can publish provider activity before the process accepts
		// input. Clear that unowned state after the handshake. A concurrent queue
		// dispatch records its input ID, so TurnAbandoned preserves its turn.
		svc.abandonUnownedTurn(opts.AgentID)
	}
	return settings, err
}

// backgroundAgentLauncher starts a process nobody is waiting on. The manager
// uses its startup permit pool to limit concurrent boot-time resumes.
func (svc *Service) backgroundAgentLauncher() agentLauncher {
	if svc.startBackgroundAgentFn != nil {
		return svc.startBackgroundAgentFn
	}
	return svc.Agents.StartBackgroundAgent
}

func (svc *Service) guardedAgentLauncher(destination *directoryGuards, start agentLauncher) agentLauncher {
	return func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.startAgentWithTurnReset(ctx, opts, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
			if destination != nil {
				isWorktree := opts.LaunchVerification != nil && opts.LaunchVerification.GitCommonDir != ""
				if err := guardAgentLaunch(&opts, func() error {
					err := destination.verify()
					if err != nil && isWorktree {
						return errors.Join(errSelectedWorktreeChanged, err)
					}
					return err
				}); err != nil {
					return nil, err
				}
			}
			return start(ctx, opts, sink)
		})
	}
}

// Check before the service launcher seam and carry the same check through
// the Manager's waits. A launcher that uses the seam may dispatch directly.
func guardAgentLaunch(opts *agent.Options, verify func() error) error {
	verification := launch.Verification{VerifyDirectories: verify}
	if opts.LaunchVerification != nil {
		verification = *opts.LaunchVerification
		verifyRegistration := verification.VerifyDirectories
		verification.VerifyDirectories = func() error {
			if err := verify(); err != nil {
				return err
			}
			if verifyRegistration != nil {
				return verifyRegistration()
			}
			return nil
		}
	}
	opts.LaunchVerification = &verification
	return verification.VerifyDirectories()
}

// restartAgentLocked preserves Manager.RestartAgent's stop-before-start ordering
// while routing the new process through the service-level starter seam. The
// caller must already hold the per-agent lifecycle lock.
//
// The lock belongs to the caller rather than to this function because every
// relaunch has to do work of its own inside it: minting the relaunch's control
// socket retires the previous spawn's cleanup and registers a new one under the
// same tab id, and two relaunches for one tab that interleaved those two steps
// would leave one socket registered to nobody. LockAgent is not reentrant, so
// the mint and the restart cannot each take it.
func (svc *Service) restartAgentLocked(ctx context.Context, row db.Agent, opts agent.Options, sink agent.ProviderServices) (map[string]string, bool, error) {
	guards, err := svc.guardSavedAgentDestination(ctx, svc.RegisteredBy(), row)
	if err != nil {
		return nil, false, err
	}
	defer guards.close()
	start := svc.guardedAgentLauncher(guards, svc.agentLauncher())
	return svc.mintAndLaunchReportingStep(ctx, "restart", opts, sink, func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		svc.Agents.StopAndWaitAgent(opts.AgentID)
		return start(ctx, opts, sink)
	}, nil)
}

type terminalLauncher func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error

// Restore a stopped shell without losing its screen or metadata. Startup
// admission serializes this preparation with archive and explicit restart.
func (svc *Service) terminalProcessLauncher(ctx context.Context, terminalID string) (terminalLauncher, error) {
	if !svc.Terminals.HasTerminal(terminalID) {
		if err := svc.Terminals.WaitForTabPublishers(ctx, terminalID); err != nil {
			return nil, err
		}
		return svc.Terminals.StartTerminal, nil
	}
	if svc.Terminals.IsRunning(terminalID) {
		return nil, fmt.Errorf("%w: %s", terminal.ErrTerminalStillRunning, terminalID)
	}
	if err := svc.Terminals.WaitForExitContext(ctx, terminalID); err != nil {
		return nil, err
	}
	row, err := svc.Queries.GetTerminalForRestart(ctx, terminalID)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, opts terminal.Options, outputFn terminal.OutputHandler, exitFn terminal.ExitHandler) error {
		return svc.Terminals.RestartTerminal(ctx, opts, row.ScreenLength.Int64, outputFn, exitFn)
	}, nil
}

func (svc *Service) createAgentRecord(ctx context.Context, params db.CreateAgentParams) error {
	return svc.createAgentRecordUsing(ctx, svc.Queries, params)
}

func (svc *Service) createAgentRecordUsing(ctx context.Context, q *db.Queries, params db.CreateAgentParams) error {
	if err := validateAgentRecordProvider(params); err != nil {
		return err
	}
	if svc.createAgentRecordFn != nil {
		return svc.createAgentRecordFn(ctx, q, params)
	}
	return q.CreateAgent(ctx, params)
}

func validateAgentRecordProvider(params db.CreateAgentParams) error {
	// Every agent row must carry a real provider: the client renders each of the
	// agent's messages through that provider's renderers, and createMessageRow
	// refuses to persist a message row for an UNSPECIFIED provider. Enforce the
	// invariant where rows are born so a misconfigured caller fails at creation
	// with a clear error, rather than later with a confusing "failed to persist
	// message" on the agent's first output. Agent creation already
	// selects a real provider before reaching here, so
	// this is a backstop that should never fire in practice.
	if params.AgentProvider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		return fmt.Errorf("refusing to create agent %q with UNSPECIFIED agent provider", params.ID)
	}
	return nil
}

// clearAgentSessionID forgets the session an agent was in, so the next cold
// start does not ask its provider to resume a session no process holds.
//
// Every relaunch failure path calls it: a relaunch that could not start left
// the row pointing at a session the previous process owned, and the next
// message would relaunch with --resume against it. A context clear calls it
// also, before its launch, because that launch never resumes the cleared
// session (see prepareClearContext).
//
// The write is best-effort, so the error is logged rather than returned. On a
// failure path, the relaunch already failed, and the caller reports that
// failure to the user. In a context clear, the old process already stopped, and
// the launch that follows still replaces the session for each provider that
// states its new session at the launch.
func (svc *Service) clearAgentSessionID(agentID string) {
	if err := svc.resetStoredSession(agentID); err != nil {
		slog.Warn("failed to clear the stored agent session ID", "agent_id", agentID, "error", err)
	}
}

func (svc *Service) resetStoredSession(agentID string) error {
	if err := svc.Queries.UpdateAgentSessionID(bgCtx(), db.UpdateAgentSessionIDParams{ID: agentID}); err != nil {
		return err
	}
	// The next start opens a new Codex thread, so the questions of the cleared
	// session can never be answered.
	svc.Output.RetireNonBlockingControlRequestsOutsideSession(agentID, "")
	return nil
}

// inTransaction commits what fn writes, or nothing of it.
func (svc *Service) inTransaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("start a transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (svc *Service) getAgentByID(ctx context.Context, agentID string) (db.Agent, error) {
	if svc.getAgentByIDFn != nil {
		return svc.getAgentByIDFn(ctx, agentID)
	}
	return svc.Queries.GetAgentByID(ctx, agentID)
}

// RestoreState reconciles what a previous worker process left persisted. It
// updates interrupted queue and background-task state, and the queue recovery
// itself re-arms every scheduled item's deadline timer. Recovered queue
// dispatch waits for Hub reconciliation.
//
// Separate from New because it reads the database and starts timers.
// Construction should not do either: it is what lets every unit test
// build a Service without touching the queue tables or arming a
// background goroutine it then has to stop.
//
// Agents and terminals need no equivalent: their status is derived from
// runtime state (HasAgent/HasTerminal), not from the DB, so there is no
// stale row to clear at startup.
func (svc *Service) RestoreState() {
	ctx := bgCtx()
	svc.recoverBrowserProfileDeletions(ctx)
	if err := svc.Queries.RetireNativeInputsAfterRestart(ctx, db.RetireNativeInputsAfterRestartParams{
		UnprovedOutcome: workerdb.OptionalStorageEnum(leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED),
		UserSource:      leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
	}); err != nil {
		slog.Warn("recover native input outcomes failed", "error", err)
	}
	// Sweep still-active background tasks and recover input queues inside one
	// SQLite transaction so Store.Recover identifies agents held by active
	// background work, marks those tasks interrupted, and snapshots the
	// post-sweep queues atomically (ActiveBackgroundWork == false).
	// One boot-time instant for ended_at/updated_at so every swept row carries
	// the same stamp (in-memory caches do not exist yet at boot).
	bootNow := nowMillis()
	var endedCount int64
	if err := svc.InputQueue.RecoverState(ctx, func(txCtx context.Context, tx *sql.Tx) error {
		if err := svc.automations.noteTasksAtStop(txCtx, svc.Queries.WithTx(tx)); err != nil {
			return err
		}
		var sweepErr error
		endedCount, sweepErr = svc.Queries.WithTx(tx).MarkAllActiveAgentBackgroundTasksInterrupted(txCtx, db.MarkAllActiveAgentBackgroundTasksInterruptedParams{
			Status:         leapmuxv1.BackgroundTaskStatus(bgtask.StatusInterrupted),
			MinFinalStatus: leapmuxv1.BackgroundTaskStatus(bgtask.MinFinalStatus),
			EndedAt:        sqltime.SQLiteNullTimeOf(bootNow),
			UpdatedAt:      sqltime.NewSQLiteTime(bootNow),
		})
		return sweepErr
	}); err != nil {
		slog.Warn("recover agent input queues and background tasks failed", "error", err)
	} else if endedCount > 0 {
		slog.Info("marked background tasks interrupted on boot", "count", endedCount)
	}
	if err := failAbandonedSideChatTurns(ctx, svc.Queries, ""); err != nil {
		slog.Warn("end the side chat turns of the previous process failed", "error", err)
	}
	svc.recordAutomaticAnswersAfterRestart(ctx)
	// A deadline that passed while the Worker was off is due at once.
	svc.armTabSnooze(0)
}

// logAutoRetryError logs a failed automatic-retry request from a provider or
// from lifecycle cleanup. Two refusals are expected, not faults: a stopped
// queue refuses every request during a Worker shutdown, and a closed or
// archived agent refuses a late provider report. Both log at Debug.
func logAutoRetryError(action, agentID string, err error, attributes ...any) {
	if err == nil {
		return
	}
	level := slog.LevelError
	if errors.Is(err, inputqueue.ErrManagerStopped) || errors.Is(err, inputqueue.ErrConflict) {
		level = slog.LevelDebug
	}
	slog.Log(bgCtx(), level, "failed to "+action, append([]any{"agent_id", agentID, "error", err}, attributes...)...)
}

// HandleAgentProcessExit is the ExitHandler body: it clears the exited
// process's pending control requests (so request_ids bound to it don't reappear
// stale on resume) and gives its background-task registry a final status (stopped on an
// explicit Stop, interrupted on a crash). It fires for every exit including a
// relaunch's old-process stop; stopAndWait serializes this hook before a new
// process registers. Registry finalization retains the original output generation
// in its queue, so a later retry cannot close fresh replacement rows.
func (svc *Service) HandleAgentProcessExit(exit agent.ProcessExit) {
	agentID, stopped := exit.AgentID, exit.Stopped
	// First, so the engine knows the reason when the changes below make it look at the run of the agent.
	svc.automations.noteExit(exit)
	subtreeIDs := svc.agentSubtreeIDs(agentID)
	for _, id := range subtreeIDs {
		if _, err := svc.InputQueue.ResolveUnechoedSteers(bgCtx(), id, -1); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Error("resolve unechoed steers after process exit failed", "agent_id", id, "error", err)
		}
	}
	for _, id := range subtreeIDs {
		svc.Output.ClearPendingControlRequests(id)
	}
	if svc.Usage != nil {
		for _, id := range subtreeIDs {
			svc.Usage.OnTurnStateChanged(id, false, nil)
		}
	}
	if err := svc.Output.enqueueBackgroundTaskExit(exit.Output, stopped); err != nil {
		slog.Error("retain the exited process registry", "agent_id", agentID, "error", err)
	}
	// Re-publish the session goal, which now reads DORMANT: the projection
	// derives that from the running-agent map, and AgentAlive already answers
	// false inside this callback. Nothing is written -- this only tells a browser
	// holding the tab open, which would otherwise keep a live Active dot and
	// working Pause and Clear buttons until its next cold load.
	svc.Output.publishGoalCapabilities(agentID)
	for _, queueAgentID := range subtreeIDs {
		if stopped {
			// An explicit stop does NOT pause: the user asked for this exit, and
			// the queue's own /clear dispatch stops the process on purpose. The
			// turn still has to go, because the process that would have ended it
			// is gone -- otherwise the queue holds every later message and the
			// stop the user just made is what stranded it.
			svc.abandonUnownedTurn(queueAgentID)
			continue
		}
		// A crash pauses, and the pause ends the turn with it. A pause that
		// the input queue's own Stop refused is not a warning: an exit that
		// runs during a shutdown finds the queue already stopped, and its
		// sibling call in abandonUnownedTurn filters the same error.
		if _, err := svc.InputQueue.Pause(bgCtx(), queueAgentID, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
			slog.Warn("pause agent input queue after process exit failed", "agent_id", queueAgentID, "error", err)
		}
	}
	// Last, so it observes cleared prompts and admitted registry finalization. This
	// is also the only signal a client gets that a CRASHED agent stopped working:
	// this handler broadcasts no AgentStatusChange, so without it a lost process
	// left every watching tab showing work that had already died.
	if !stopped && !svc.shuttingDown.Load() {
		// Set the high bit to keep exit events distinct from transcript rows.
		svc.failoverProcessExits.Store(agentID, uint64(1)<<63|svc.queueObservation.Add(1))
	}
	svc.Output.NoteAgentProcessExited(agentID, exit.Output)
	svc.finishRejectedResume(exit)
}

// abandonUnownedTurn reconciles the input queue with a process boundary. It is
// the queue's half of NoteAgentProcessStarted / NoteAgentProcessExited, which
// reset the activity latch for the same reason: no turn is in flight across a
// process boundary.
//
// A turn the queue itself dispatched is left alone. That dispatch is still in
// flight -- ensureAgentRunning starts the process from INSIDE it -- and its own
// acceptance resolves the turn.
func (svc *Service) abandonUnownedTurn(agentID string) {
	if _, err := svc.InputQueue.TurnAbandoned(bgCtx(), agentID); err != nil && !errors.Is(err, inputqueue.ErrManagerStopped) {
		slog.Warn("clear agent input queue turn at a process boundary failed", "agent_id", agentID, "error", err)
	}
}

// logShutdownStragglers lists the tabs whose teardown a shutdown deadline
// abandoned, as one Error line.
//
// A returned ID means a registered tab whose process was still going when
// Shutdown stopped waiting: its exit handler runs later, past the database
// close, and its writes fail with "sql: database is closed". For a startup
// kind, it means a tab whose startup the shutdown deadline cancelled: its
// startup goroutine unwinds later in the same way. That outcome must be loud
// here rather than surface later as mystery lines, so every limited sweep in
// Shutdown passes what it came back with. An empty list logs nothing.
func logShutdownStragglers(kind string, ids []string) {
	if len(ids) == 0 {
		return
	}
	slog.Error("shutdown abandoned tabs that were still registered",
		"kind", kind, "ids", strings.Join(ids, ", "))
}

// beginCleanup admits asynchronous service cleanup before shutdown starts its join.
func (svc *Service) beginCleanup() bool {
	svc.lifecycleMu.Lock()
	defer svc.lifecycleMu.Unlock()
	if svc.shuttingDown.Load() {
		return false
	}
	svc.Cleanup.Add()
	return true
}

// agentSubtreeIDs returns the agent and every descendant of it. A subagent
// runs inside its parent's process and owns no tab, so every path that stops
// or archives one agent must reach the whole subtree: a child queue that keeps
// dispatching after its owner stops fails each item permanently.
func (svc *Service) agentSubtreeIDs(agentID string) []string {
	agentIDs := []string{agentID}
	descendantIDs, err := svc.Queries.ListDescendantAgentIDs(bgCtx(), sql.NullString{String: agentID, Valid: true})
	if err != nil {
		slog.Warn("list descendant agents failed", "agent_id", agentID, "error", err)
		return agentIDs
	}
	return append(agentIDs, descendantIDs...)
}

// Shutdown persists the final state and joins process cleanup before the
// caller closes the database. Callers must have already stopped dispatching
// new OpenAgent/OpenTerminal/CloseTab requests; otherwise the waits below
// can race with a fresh registration.
func (svc *Service) Shutdown() {
	svc.lifecycleMu.Lock()
	if done := svc.shutdownDone; done != nil {
		svc.lifecycleMu.Unlock()
		<-done
		return
	}
	done := make(chan struct{})
	svc.shutdownDone = done
	// Every accepted cleanup increment precedes this latch. Later callers
	// join completion rather than inferring completion from the latch.
	svc.shuttingDown.Store(true)
	svc.checkoutRoots.cancel()
	svc.sideChats.cancelAll(errSideChatShutdown)
	svc.lifecycleMu.Unlock()
	svc.workerLifecycle.invalidate()
	svc.gatewayRestart.shutdown()
	svc.reviewedPushSelections.shutdown()
	svc.worktreeRemovalSelections.shutdown()
	defer close(done)
	svc.shutdown()
}

func (svc *Service) shutdown() {
	svc.setupLifecycle.Lock()
	svc.cancelSetup()
	svc.setupLifecycle.Unlock()

	// Set the Output-level shutdown latch too: a shutdown-driven StopAll below
	// must leave background-task rows ACTIVE so the NEXT boot's RestoreState
	// sweep labels them 'interrupted' (a truthful "worker restart" label)
	// rather than MarkAgentBackgroundTasksExited stamping them 'stopped'.
	svc.Output.SetShuttingDown()
	// The control of a desktop ends at once, and it waits for none of the drains below: a
	// key or a mouse button that an agent or a viewer holds would stay pressed until then.
	// The companion stays connected, because a Browser recording encodes its last frames
	// with it. It ends after the browser, further below.
	//
	// computerStopTimeout limits each of the two steps.
	const computerStopTimeout = 10 * time.Second
	svc.computerTabs.stopUses()
	computersSuspended := make(chan struct{})
	go func() {
		defer close(computersSuspended)
		if svc.Computer != nil {
			svc.Computer.SuspendAll(svc.ShutdownDeadline.Cap(computerStopTimeout))
		}
	}()
	// The end of the Worker is no end of an Automation run, so the engine must not see one in the steps below.
	svc.automations.stop()
	// Close queue admission before any blocking shutdown work. The background
	// resumer can otherwise schedule a recovered input while its Stop waits.
	inputQueueIdle := svc.InputQueue.Stop()

	// The user-visible goodbye goes FIRST, before anything that can block.
	//
	// This broadcast is the only chance a browser has to learn its terminal
	// died -- the process is about to exit, so there is no replay afterwards.
	// Everything below is about leaving the DB and filesystem consistent, and
	// the drains in particular can park for tens of seconds on an agent startup
	// that is still handshaking with its CLI. Long enough, under load, for the
	// Hub's idle timeout to declare this worker gone and tear down its channels
	// -- after which the notice is written to a stream nobody is relaying and
	// the terminal in the browser simply stops, with no error anywhere. Sending
	// first costs the drains nothing and is what makes the notice reliable.
	//
	// `notified` carries the ids the first pass stamped over to the second, so
	// "exactly once per terminal" is a property of the sweep rather than of
	// what the screen bytes happen to end with. See broadcastTerminalsDisconnected.
	notified := make(map[string]struct{})
	svc.broadcastTerminalsDisconnected(notified)
	svc.tabSnooze.stop()
	developmentDone := make(chan struct{})
	go func() {
		defer close(developmentDone)
		svc.development.Close()
	}()
	svc.ShutdownDeadline.Wait(svc.setupRefresh.DoneChan(), "skill refresh did not finish before Worker shutdown")
	// Cancel startups waiting on interactive user confirmation prompts before
	// stopping creations, background loops, or waiting on inputQueueIdle so
	// graceful shutdown never stalls behind an open modal dialog.
	svc.AgentStartup.cancelPendingPromptsForShutdown()
	svc.creations.stop()
	svc.GitRepos.Stop()
	if svc.Search != nil {
		svc.Search.Stop()
	}
	svc.sshAutoConnectGate.Close(svc.sshAutoConnectCancel)
	if svc.sshSupervisor != nil {
		svc.sshSupervisor.BeginDrain()
	}

	// Stop the background loops before the drains below: the orphan reconciler,
	// the boot-time agent resume sweep and the periodic retention and sweep loops.
	//
	// They run work that svc.Cleanup does not cover, because only the
	// dispatcher's tracked handlers are registered with it. The reconciler runs
	// teardowns of its own (Close*TabForReconcile -> closeTabCommon), and the
	// resume sweep starts agent processes and registers a remote-IPC cleanup for
	// each one. A deregistered worker runs Shutdown BEFORE the context those
	// loops are bound to ends, and a canceled loop still finishes its current
	// pass. So without this stop a nudge-triggered pass -- or a sweep still
	// working through its candidates -- runs DB writes straight into the
	// deferred sqlDB.Close().
	//
	// stop() blocks until every loop is quiet: the reconciler and the periodic
	// loops until an in-flight pass returns, and the sweep until it joins the
	// resumes it already handed off. The wait for the sweep is not an added cost.
	// Those resumes are registered with svc.AgentStartup, so drainForShutdown
	// below waits for exactly the same startups; joining here only moves the
	// wait earlier, to the point where the sweep can still be observed as
	// running.
	//
	// Every wait from here to the end ends at the shutdown deadline at the
	// latest, so the database writes and the database close that follow start
	// in time (see lifecycle.ShutdownDrainTimeout). A wait with a limit of its
	// own takes the smaller of the two; a wait without one ends at the
	// deadline and logs what it abandoned. The work it abandons can then race
	// the database close, which is the price of a shutdown that must not
	// outlast SIGKILL. The steps that persist state keep their own limits
	// after the deadline: the second notice pass, the join of the terminal
	// exits that save each final screen, and StopOutputRetries.
	if stop := svc.stopBackgroundLoops; stop != nil {
		stop(svc.ShutdownDeadline)
	}

	// Queue dispatch runs outside the RPC handler that created it. Join those
	// goroutines before the startup drains and provider teardown below.
	inputQueueFinished := svc.ShutdownDeadline.Wait(inputQueueIdle,
		"shutdown deadline passed while input queue dispatches still ran; abandoning them")
	nativeRestartsFinished := svc.ShutdownDeadline.Wait(svc.nativeTurnRestartsInFlight.DoneChan(),
		"shutdown deadline passed while native turn restarts still ran; abandoning them")

	// Drain any goroutines spawned by OpenAgent/OpenTerminal so their
	// trailing DB writes and filesystem work land before the caller
	// closes the DB or removes data directories. closeClaims runs FIRST,
	// in the same critical section that guards the counter's Add: an
	// OpenTerminal that passed refuseIfShuttingDown and sits in
	// validateGitMode can still claim afterwards, and a claim that added
	// to a counter already being waited on would be an unjoined startup.
	//
	// At the shutdown deadline the drain cancels the startups still in
	// flight instead of waiting: a provider that is still in its handshake
	// would otherwise hold the shutdown until its own startup timeout. A
	// cancelled startup records no startup failure (see cancelForShutdown).
	svc.AgentStartup.closeClaims()
	svc.TerminalStartup.closeClaims()
	agentStartups := svc.AgentStartup.drainForShutdown(svc.ShutdownDeadline)
	logShutdownStragglers("agent startup", agentStartups)
	terminalStartups := svc.TerminalStartup.drainForShutdown(svc.ShutdownDeadline)
	logShutdownStragglers("terminal startup", terminalStartups)
	// Browser streams can outlive the shutdown request's transport. End them
	// before waiting for tracked calls, while the browser can still stop cleanly.
	svc.browserTabs.stopUses()
	// Also drain in-flight close handlers. The frontend fires close RPCs
	// as fire-and-forget, so a close can still be running on the
	// dispatcher goroutine while the worker receives a deregister/SIGTERM.
	closesFinished := svc.ShutdownDeadline.Wait(svc.Cleanup.DoneChan(),
		"shutdown deadline passed while close handlers still ran; abandoning them")

	// Re-run after the drains: a terminal whose startup was still in flight
	// above is only in the manager now, so the first pass could not have seen
	// it. Terminals the first pass already stamped are skipped by id.
	svc.broadcastTerminalsDisconnected(notified)

	// Both notice sweeps have ended. Freeze their successful IDs before
	// either stop begins. Exit handlers combine this immutable set with the
	// terminal's hang-up state to save the final screen without another notice.
	svc.shutdownNotifiedTerminals.Store(&notified)

	// agentStopTimeout limits StopAll's wait for every agent's exit handler.
	// One provider's Stop can take 2s of capture, 6s of grace and 30s
	// of DefaultWriteTimeout with a stalled writer, and they run
	// concurrently, so the budget covers the worst single agent plus a
	// margin rather than their sum.
	const agentStopTimeout = 45 * time.Second
	// browserStopTimeout limits the browser's stop: Browser.close, a 5 s
	// wait for Chromium to exit, then the kill of its tree.
	const browserStopTimeout = 10 * time.Second
	// Setsid (DetachFromTerminal, go-pty) takes agent CLIs out of the
	// worker's process group. Ctrl+C and SIGHUP therefore no longer
	// reap them. Stop them here, after the startup drain, while
	// Output.SetShuttingDown already latched so background-task rows
	// stay ACTIVE for the next boot. StopAll joins exit handlers within its
	// budget and reports stragglers before the caller closes the database.
	var stops sync.WaitGroup
	var agentExits []string
	stops.Go(func() {
		if svc.Agents != nil {
			agentExits = svc.Agents.StopAll(svc.ShutdownDeadline.Cap(agentStopTimeout))
			logShutdownStragglers("agent", agentExits)
		}
	})
	// PTYs outlive Service.Shutdown otherwise: in the sidecar's SwitchMode the
	// shell runs until the sidecar exits, Enter starts a second shell, and a
	// late exit runs persistTerminalOnExit on a closed database. The hang-up
	// is what a process exit delivers, and only a shell that ignores it meets
	// the escalation; see Manager.HangUpAll for the join that makes this a
	// shutdown primitive rather than a stop.
	//
	// The deadline caps the grace, the wait for a shell to exit on its own.
	// It does not cap the join after the escalation: that join is where each
	// exit handler saves the final screen, a database write, so it keeps its
	// own few seconds even after the deadline.
	var terminalExits []string
	stops.Go(func() {
		terminalExits = svc.Terminals.HangUpAll(svc.ShutdownDeadline.Cap(terminalHangUpGrace))
		logShutdownStragglers("terminal", terminalExits)
	})
	// The browser closes its sessions, asks Chromium to close, and kills its
	// process tree after the grace.
	browsersStopped := make(chan struct{})
	stops.Go(func() {
		if svc.devServers != nil {
			svc.devServers.shutdown()
		}
		sessions := svc.stopBrowserPageRewrites()
		if svc.Browsers != nil {
			svc.Browsers.Shutdown(svc.ShutdownDeadline.Cap(browserStopTimeout))
		}
		close(browsersStopped)
		// Chromium can commit a navigation while shutdown starts. The
		// sessions still hold their final URLs after Chromium stops.
		for _, session := range sessions {
			unlock := svc.browserTabs.lock(session.TabID())
			svc.rewriteBrowserPageLocked(bgCtx(), session)
			unlock()
		}
	})
	// The companion ends when no Browser recording needs its encoder any more. The
	// recordings are on the disk when the stop of the browser returns.
	stops.Go(func() {
		<-computersSuspended
		<-browsersStopped
		if svc.Computer != nil {
			svc.Computer.ShutdownWithin(svc.ShutdownDeadline.Cap(computerStopTimeout))
		}
	})
	stops.Wait()
	// The end of a run waits for the programs that just stopped.
	svc.automations.drained(svc.ShutdownDeadline.Cap(agentStopTimeout))

	// Stop the tunnel idle reaper goroutine. The worker process is exiting, so
	// correctness does not depend on it, but stopping it keeps the goroutine
	// count tidy for an orderly shutdown and for tests that call Shutdown.
	if t := svc.tunnels.Load(); t != nil {
		t.Stop()
	}

	svc.sshAutoConnectGate.Drain(
		svc.ShutdownDeadline.Cap(sshDrainTimeout),
		"ssh auto-connect did not finish within the shutdown budget",
	)
	if svc.sshSupervisor != nil {
		sshDrainCtx, cancelSSHDrain := context.WithTimeout(bgCtx(), svc.ShutdownDeadline.Cap(sshDrainTimeout))
		if err := svc.sshSupervisor.Shutdown(sshDrainCtx); err != nil {
			slog.Warn("ssh supervisor shutdown did not finish within the shutdown budget", "error", err)
		}
		cancelSSHDrain()
	}

	// Stop the outbound notification dispatcher after background loops and agent/browser teardown.
	if svc.Notifications != nil {
		notifyDone := make(chan struct{})
		go func() {
			defer close(notifyDone)
			svc.Notifications.Close()
		}()
		svc.ShutdownDeadline.Wait(notifyDone, "notification dispatcher did not drain before Worker shutdown")
	}

	// Signal private-event subscribers whose transport contexts remain live.
	// Stop wakes their loops and prevents later admission before the handler join.
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.Stop()
	}

	// Retire the control IPC servers of every tab, agents and shells alike.
	// Agents and shells are gone before this runs, so nothing is using the
	// sockets; srv.Close inside each cleanup frees the socket even when its
	// network revoke is slow, which is why the limit gives one revoke its
	// full budget. The shutdown deadline caps that limit. retire marks nothing
	// closed, so every tab stays restorable after the restart.
	const controlIPCRetireTimeout = 6 * time.Second
	var controlIPCRetire drain.Counter
	svc.agentCleanups.retireAll(&controlIPCRetire)
	svc.terminalCleanups.retireAll(&controlIPCRetire)
	controlIPCRetire.Wait(svc.ShutdownDeadline.Cap(controlIPCRetireTimeout),
		"control IPC retires did not finish in the shutdown budget; the sockets free when the process exits")

	// Drop every settle still waiting out its debounce window FIRST. The exits
	// above cancel each window they reach, and this holds however they ran. A
	// timer that survived would read the registry and broadcast after
	// CancelBackgroundCtx below cancels the context and the caller closes the
	// database.
	//
	// Before the join and not after, because an armed window holds one of the
	// counts that join waits on -- joining first would park Shutdown here for a
	// whole settleDelay. Nothing can re-open a window afterwards: the
	// SetShuttingDown latch at the top of this function makes holdSettleLocked
	// refuse.
	// Output retries can publish completion and start an activity refresh. Stop them before the final activity drain.
	outputFinished := svc.Output.StopOutputRetries()
	svc.Output.CancelHeldSettles()
	if svc.Usage != nil {
		svc.Usage.Stop(svc.ShutdownDeadline)
	}

	// Then join the deferred activity refreshes the exits above spawned. Each
	// one reads the registry and broadcasts, so both must finish while the
	// context below is still live and before the caller closes the database.
	// After StopAll, which is what produces the exits that spawn them.
	svc.ShutdownDeadline.Wait(developmentDone, "development operations still ran at Worker shutdown")
	activityFinished := svc.Output.waitActivityRefreshesUntil(svc.ShutdownDeadline)
	svc.stopSemanticEventReaders(inputQueueFinished && nativeRestartsFinished && closesFinished && outputFinished && activityFinished &&
		len(agentStartups) == 0 && len(terminalStartups) == 0 && len(agentExits) == 0 && len(terminalExits) == 0)

	// Cancel the background-task write context last, AFTER every drain. Any
	// in-flight bgtask write the drains did not cover now fails fast
	// (context.Canceled) instead of racing the caller's sqlDB.Close() and
	// leaving the in-memory cache disagreeing with the DB.
	svc.Output.CancelBackgroundCtx()
}

// broadcastTerminalsDisconnected appends the "[Worker disconnected]" notice to
// every live terminal's screen, which both persists it and pushes it to
// subscribers.
//
// `notified` is the set of terminal ids an earlier pass in the same shutdown
// already stamped; ids in it are skipped and ids stamped here are added. It
// exists because Shutdown sweeps twice and persistTerminalDisconnected's own
// idempotency check looks for the notice suffix,
// which only holds while the screen STOPS at the notice. Shutdown hangs up
// the PTYs after its drains, so a running build can append more output
// between the two passes -- across stopBackgroundLoops, two startup drains
// that can park for tens of seconds, and the Cleanup wait. The suffix
// check then fails and the user gets the notice twice
// with live output sandwiched between. Tracking ids makes the guard independent
// of what the terminal did in between.
func (svc *Service) broadcastTerminalsDisconnected(notified map[string]struct{}) {
	for _, tid := range svc.Terminals.ListTerminalIDs() {
		if _, done := notified[tid]; done {
			continue
		}
		if svc.QuakeTerminals.Has(tid) {
			continue
		}
		// Already-exited terminals were persisted with their real exit
		// notice by makeTerminalExitFn; don't clobber it with the shutdown
		// notice.
		if svc.Terminals.IsExited(tid) {
			continue
		}
		if svc.persistTerminalDisconnected(tid) {
			notified[tid] = struct{}{}
		}
	}
}

// terminalHangUpGrace is the escalation grace Shutdown gives each terminal's
// shell: about the time a shell needs to notice the hang-up and exit, and
// short enough that a wedge costs the shutdown little. A shell that ignores
// the hang-up meets the escalation, which is why the sweep joins the shell's
// own exit and not the reader drain, whose budget equals this grace.
const terminalHangUpGrace = 2 * time.Second

// Both the exit and disconnect notices end with the same hint for a given terminal.
// This lets shutdown preserve an exit notice that the shell already wrote.
var terminalExitedNoticeSuffix = []byte(" - Press Enter to restart or Ctrl+D to close]\r\n")

func (snapshot *terminalExitSnapshot) formatTerminalExitedNotice(exitCode int) []byte {
	return append([]byte("\r\n\r\n[Terminal process exited ("+strconv.Itoa(exitCode)+")"), snapshot.noticeSuffix()...)
}

func (snapshot *terminalExitSnapshot) noticeSuffix() []byte {
	if snapshot.ExitAfterCommand {
		return []byte(" - Use Run Now for another run or Ctrl+D to close]\r\n")
	}
	return terminalExitedNoticeSuffix
}

// persistTerminalOnExit injects the exit notice into the live terminal's
// screen buffer and saves the exit snapshot for the next Worker start.
// Single snapshot pass — the snapshot taken up front feeds both the
// idempotency check (skip AppendOutput when the notice is already there)
// and the DB-bound screen, avoiding the redundant RLock + HasSuffix that
// a separate appendTerminalExitedNotice + persist sequence would do.
// Falls back to metadata-only when no screen exists (e.g. terminal was
// killed before rendering) so the title and dimensions are still saved. Returns false
// when neither snapshot nor meta is available — the row stays untouched.
//
// Native status values do not select shutdown behavior. The shutdown sweep
// uses persistTerminalDisconnected and preserves an already-saved exit.
func (svc *Service) persistTerminalOnExit(tid string, exitCode int) bool {
	if svc.QuakeTerminals.Has(tid) {
		return false
	}
	snapshot, ok := svc.captureTerminalExit(tid)
	if !ok {
		return false
	}
	svc.appendTerminalNotice(tid, &snapshot, snapshot.formatTerminalExitedNotice(exitCode))
	return svc.saveTerminalExit(tid, snapshot)
}

// persistTerminalDisconnected records a shutdown notice while preserving an
// exit that another handler already saved. It does not classify native codes.
func (svc *Service) persistTerminalDisconnected(tid string) bool {
	if svc.QuakeTerminals.Has(tid) {
		return false
	}
	snapshot, ok := svc.captureTerminalExit(tid)
	if !ok {
		return false
	}
	if bytes.HasSuffix(snapshot.screen, snapshot.noticeSuffix()) {
		return true
	}
	svc.appendTerminalNotice(tid, &snapshot, append([]byte("\r\n\r\n[Worker disconnected"), snapshot.noticeSuffix()...))
	return svc.saveTerminalExit(tid, snapshot)
}

func (svc *Service) appendTerminalNotice(tid string, snapshot *terminalExitSnapshot, notice []byte) {
	if bytes.HasSuffix(snapshot.screen, snapshot.noticeSuffix()) {
		return
	}
	written, ok := svc.Terminals.ResetModesAndAppendOutput(tid, notice)
	if !ok {
		written = append(terminal.DefaultModeResetSequence(), notice...)
	}
	// SnapshotTerminal returns a freshly-allocated slice (tailBytesLocked),
	// so append can extend it directly without aliasing the manager's buffer.
	snapshot.screen = append(snapshot.screen, written...)
}

type terminalExitSnapshot struct {
	terminal.TerminalMeta
	screen        []byte
	previousTitle string
}

func (svc *Service) captureTerminalExit(tid string) (terminalExitSnapshot, bool) {
	svc.terminalTitleMu.Lock()
	defer svc.terminalTitleMu.Unlock()
	storedTitle, err := svc.Queries.GetTerminalTitle(bgCtx(), tid)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("failed to read terminal state before persisting exit", "terminal_id", tid, "error", err)
		}
		return terminalExitSnapshot{}, false
	}
	snapshot := terminalExitSnapshot{previousTitle: storedTitle}
	if live, ok := svc.Terminals.SnapshotTerminal(tid); ok {
		snapshot.TerminalMeta, snapshot.screen = live.TerminalMeta, live.Screen
	} else if meta, ok := svc.Terminals.GetMeta(tid); ok {
		snapshot.TerminalMeta = meta
	} else {
		return terminalExitSnapshot{}, false
	}
	return snapshot, true
}

func (svc *Service) saveTerminalExit(tid string, snapshot terminalExitSnapshot) bool {
	// The screen column is NOT NULL. The metadata-only fallback leaves it nil
	// when no notice was appended. Store an empty buffer so the row still
	// receives its dimensions and title.
	if snapshot.screen == nil {
		snapshot.screen = []byte{}
	}
	// A concurrent close and a renamed title remain authoritative.
	params := db.SaveTerminalExitParams{
		ID: tid, Cols: int64(snapshot.Cols), Rows: int64(snapshot.Rows), Screen: snapshot.screen,
		Title: snapshot.Title, PreviousTitle: snapshot.previousTitle,
	}
	if err := svc.Queries.SaveTerminalExit(bgCtx(), params); err != nil {
		slog.Error("failed to save terminal on exit", "terminal_id", tid, "error", err)
		return false
	}
	return true
}

// ownerOnlyRegistrar registers handlers that ONLY the worker's registered owner
// may call -- which, since the Worker stopped tracking workspaces, is every
// handler except Ping.
//
// It exists so a family cannot register an ungated handler by accident: every
// family except Ping's is handed this instead of the raw *channel.Dispatcher or
// the registrar, and so is every helper it registers through
// (registerOwnerGuarded, the row guards in registrar.go, registerConnHandler).
// The gate is a property of the type the family receives rather than a line
// each author must remember. Both entry points (Register and RegisterMode)
// register under guardOwnerOnly -- restricting only one would leave a silent
// hole (git registers both plain and tracked methods). register records that
// gate on the shared registrar, so TestEveryRegisteredMethodIsClassified sees
// the method without replaying the family register functions, and applies it
// through accessRefusal (registrar.go), which refuses every caller but the
// owner.
type ownerOnlyRegistrar struct {
	r                       registrar
	metadataOnlyPayloadLogs bool
	refusesAgents           bool
}

// userOnly registers procedures of userOnlyProcedures. The returned registrar refuses every
// agent before the handler runs.
func (o ownerOnlyRegistrar) userOnly() ownerOnlyRegistrar {
	o.refusesAgents = true
	return o
}

// withMetadataOnlyPayloadLogs keeps structured payload contents out of the
// logs for methods registered through the returned registrar.
func (o ownerOnlyRegistrar) withMetadataOnlyPayloadLogs() ownerOnlyRegistrar {
	o.metadataOnlyPayloadLogs = true
	return o
}

// metadataOnlyPayloadWriter carries the registration's logging policy through
// request decoding and response serialization. It forwards transport calls,
// including detailed diagnostic errors, to the original writer.
type metadataOnlyPayloadWriter struct {
	channel.ResponseWriter
	procedure string
}

// Register registers a plain owner-only handler.
func (o ownerOnlyRegistrar) Register(procedure string, handler channel.HandlerFunc) {
	o.RegisterMode(procedure, dispatchPlain, handler)
}

// RegisterMode registers an owner-only handler in the given dispatch mode, so
// a helper restricted to the owner can take the mode as a parameter instead of
// existing twice. dispatchTracked makes Shutdown wait for the in-flight calls.
func (o ownerOnlyRegistrar) RegisterMode(procedure string, mode dispatchMode, handler channel.HandlerFunc) {
	if o.metadataOnlyPayloadLogs || rpcaccess.MetadataOnlyLogging(procedure) {
		handle := handler
		handler = func(ctx context.Context, caller channel.Caller, request *leapmuxv1.InnerRpcRequest, sender channel.ResponseWriter) {
			handle(ctx, caller, request, metadataOnlyPayloadWriter{ResponseWriter: sender, procedure: procedure})
		}
	}
	if o.refusesAgents {
		o.r.userOnly[procedure] = true
		handler = refuseAgents(userOnlyProcedures[procedure], handler)
	}
	o.r.register(procedure, guardOwnerOnly, mode, handler)
}

// workerOwner is the account that registered this worker, as the Hub last
// delivered it. Immutable once stored: a change stores a new value.
type workerOwner struct {
	id userid.UserID
	// username is display only: nothing authorizes on it. Empty while it is
	// unknown -- a seeded owner, or a delivery whose username read failed.
	username string
}

// DisplayName returns the Worker's current display name.
func (svc *Service) DisplayName() string {
	svc.identityMu.RLock()
	name := svc.displayName
	svc.identityMu.RUnlock()
	if name != "" {
		return name
	}
	return svc.Name
}

// Identity returns a consistent snapshot of the Worker's current display name,
// icon identifier, and theme palette color.
func (svc *Service) Identity() (name, icon string, color leapmuxv1.WorkerColor) {
	svc.identityMu.RLock()
	name = svc.displayName
	icon = svc.icon
	color = svc.color
	svc.identityMu.RUnlock()
	if name == "" {
		name = svc.Name
	}
	return name, icon, color
}

// setDisplayName updates the Worker's in-memory display name. Callers must hold
// svc.identityWriteMu and persist the name to worker_settings before calling this.
func (svc *Service) setDisplayName(name string) {
	svc.identityMu.Lock()
	svc.displayName = name
	svc.identityMu.Unlock()
}

// setAppearance updates the Worker's in-memory icon and color. Callers must hold
// svc.identityWriteMu and persist the appearance to worker_settings before calling this.
func (svc *Service) setAppearance(icon string, color leapmuxv1.WorkerColor) {
	svc.identityMu.Lock()
	svc.icon = icon
	svc.color = color
	svc.identityMu.Unlock()
}

// SetRegisteredBy seeds the worker's owner before the Hub has delivered one.
//
// This is the SEED path only: the startup DB/config value, which is a cache the
// first connect overrides. The Hub owns workers.registered_by and is the only
// authority, so the connect loop must use ApplyWorkerIdentity instead -- it
// carries a drift warning a seed has no basis to emit. A seed carries no
// username; the first delivery supplies it.
//
// It takes an already-minted userid.UserID rather than a string so there is no
// blank-input branch to disagree with ApplyWorkerIdentity about. Those two took
// the same shape and answered a blank id differently -- this one cleared the
// owner, that one keeps it -- which is a trap for a reader picking between
// them. New() is the single caller and already requires a non-empty
// cfg.SeedRegisteredBy, so the branch this removes was unreachable anyway.
func (svc *Service) SetRegisteredBy(userID userid.UserID) {
	if userID.IsZero() {
		return
	}
	svc.ownerChangeMu.Lock()
	defer svc.ownerChangeMu.Unlock()
	svc.publishOwner(&workerOwner{id: userID}, !svc.RegisteredBy().MatchesUser(userID))
}

// The caller holds ownerChangeMu. Scratch inventory and allocation see
// the new owner and its empty cache together.
func (svc *Service) publishOwner(next *workerOwner, changed bool) {
	if changed {
		svc.workerLifecycle.invalidate()
		svc.sideChats.cancelAll(errSideChatOwnerChanged)
	}
	svc.scratchMu.Lock()
	defer svc.scratchMu.Unlock()
	if changed {
		svc.scratchBaseToken = ""
	}
	svc.owner.Store(next)
}

// SetStopBackgroundLoops registers a function that stops the service's background
// loops and blocks until an in-flight pass returns, but not past the deadline that
// Shutdown passes it. Shutdown calls it before any drain. One function for every
// loop: the caller starts them and is the only place that knows what order they
// must stop in.
//
// Wired late, like Service.RemoteIPC: the loops need a fully-built Service, so
// they cannot exist when New runs. Left unset -- every test that never starts
// them -- Shutdown skips it.
func (svc *Service) SetStopBackgroundLoops(stop func(*drain.Deadline)) {
	svc.stopBackgroundLoops = stop
}

// IdentityOutcome is what ApplyWorkerIdentity did with one WorkerIdentity.
type IdentityOutcome int

const (
	// IdentityRefused: the identity carried no owner, so nothing was stored.
	// It is the zero value, so an outcome that nobody set reads as a refusal.
	IdentityRefused IdentityOutcome = iota
	// IdentitySameOwner: the identity carried the owner that the worker held,
	// and the worker stored it again with its username.
	IdentitySameOwner
	// IdentityNewOwner: the worker held no owner, or a different one, and it
	// stored the identity's owner.
	IdentityNewOwner
)

// ApplyWorkerIdentity applies the owner the Hub delivered: on every connect,
// and again on a live connection when the owner's account changes. It reports
// what it did, so the caller can tell a refused identity from an applied one,
// and an owner that arrived or changed from the same owner delivered again.
//
// bootstrap.Wire wires this for every worker, through nudgeOnNewOwner, which
// also starts a reconciler pass when the owner changes. The compare/warn/store
// policy therefore lives once next to the state it guards.
//
// An empty owner is refused rather than stored: the owner gate denies an empty
// owner, so clobbering a good owner with "" would make the worker deny its own
// legitimate user for the life of the connection, indistinguishably from a real
// cross-tenant refusal -- the failure this owner became Hub-pushed to avoid.
// Keeping the previous owner is the safe direction: the Hub cannot legitimately
// un-own a live worker (deregistration flows through OnDeregister instead), so an
// empty push is a bug or a truncated payload, never an instruction. The whole
// frame is ignored then, because its username belongs to the owner it failed to
// identify.
//
// A username is never empty, so an empty one means the Hub could not read it.
// For the same owner, the worker then keeps the username it holds. For a
// different owner, it stores none: the previous owner's name must not carry over.
func (svc *Service) ApplyWorkerIdentity(identity *leapmuxv1.WorkerIdentity) IdentityOutcome {
	uid, ok := userid.New(identity.GetRegisteredBy())
	if !ok {
		slog.Warn("hub delivered an empty worker owner, keeping current",
			"current", svc.RegisteredBy())
		return IdentityRefused
	}
	next := &workerOwner{id: uid, username: identity.GetRegisteredByUsername()}
	outcome := IdentityNewOwner
	svc.ownerChangeMu.Lock()
	if prev := svc.owner.Load(); prev != nil && !prev.id.IsZero() {
		if prev.id.MatchesUser(uid) {
			outcome = IdentitySameOwner
			if next.username == "" {
				next.username = prev.username
			}
		} else {
			slog.Warn("hub reported a different worker owner",
				"previous", prev.id, "current", uid)
		}
	}
	svc.publishOwner(next, outcome == IdentityNewOwner)
	svc.ownerChangeMu.Unlock()
	if outcome == IdentityNewOwner {
		svc.inspectScratchInventory(bgCtx())
		if svc.Search != nil {
			_ = svc.Search.ApplyOwner(bgCtx(), uid)
		}
	}
	svc.bindSemanticEvents()
	svc.startSshAutoConnect(uid)
	return outcome
}

// RegisteredBy returns the user who registered this worker, or the zero UserID
// if the Hub has not delivered it yet. The owner gate refuses a zero id
// via MatchesUser, so an undelivered identity fails closed rather than matching
// another empty id.
func (svc *Service) RegisteredBy() userid.UserID {
	if p := svc.owner.Load(); p != nil {
		return p.id
	}
	return userid.UserID{}
}

// OwnerUsername returns the username of this worker's owner when user is that
// owner, and "" otherwise or while the username is unknown. The control IPC
// Whoami reports it for the token's user. Access is owner-only, so the token's
// user is the owner, and the comparison only keeps a mismatch from reporting
// another account's name.
func (svc *Service) OwnerUsername(user userid.UserID) string {
	p := svc.owner.Load()
	if p == nil || !p.id.MatchesUser(user) {
		return ""
	}
	return p.username
}

// callerIsWorkerOwner reports whether the caller is the registered owner of
// this Worker. accessRefusal refuses every other caller of a guardOwnerOnly
// method with workerOwnerDenial.
//
// It is the ONLY authorization axis the Worker has, and that is by construction
// rather than by simplification: a Worker is registered by exactly one user
// (workers.registered_by), a workspace restricts nobody, and the Hub opens a
// channel only for that user -- so "the caller owns this Worker" and "the caller
// owns every row this Worker holds" are the same statement. There is nothing
// finer to narrow on.
//
// It matters most for the families whose reach is the MACHINE -- tunnels
// (arbitrary TCP out of the host), the file and git handlers (any absolute path;
// validate.SanitizePath normalizes and blocks traversal, it does not confine to
// a root), and sysinfo (which discloses the owner's home path). The owner
// already has all of this: their agents run as them on their own machine, so
// granting it over the channel adds nothing. Anyone ELSE holding a channel must
// not have it. Since the Hub only ever opens a channel for the worker's own
// owner, the gate is defence in depth today; it is what keeps any future way of
// reaching a Worker failing closed rather than silently exposing the filesystem.
//
// An empty id on either side is refused rather than matched. MatchesUser
// fails closed when either side is zero, so a worker whose owner never got populated
// would refuse a caller the Hub named with an empty user id -- a gate whose
// whole purpose is to fail closed, failing closed on the one input it cannot
// judge. An empty owner now means only "the Hub has not delivered WorkerIdentity
// yet", which no handler can observe (identity precedes the first ChannelOpen
// on the same stream), but the refusal stays as the layer that makes that
// ordering non-load-bearing. Its sibling in this package's Hub counterpart
// (verifyDelegationWorkerScope) refuses an unrecorded minter for the same reason.
func callerIsWorkerOwner(svc *Service, userID userid.UserID) bool {
	return userID.MatchesUser(svc.RegisteredBy())
}

// workerOwnerDenial is quoted in crossworker/client.go's comments, so keep the
// wording and this constant in step.
const workerOwnerDenial = "only the worker owner may use this"

// RegisterAll registers all service handlers with the dispatcher.
//
// Every method records a methodGate at registration time (default-deny: a
// method with no recorded gate fails TestEveryRegisteredMethodIsClassified):
//
//   - guardOwnerOnly — everything except Ping, through ownerOnlyRegistrar.
//     A handler that decodes its request registers through the typed
//     registerOwnerGuarded helper, which layers the unmarshal on the gate,
//     or through registerAgentGuarded / registerTerminalGuarded, which also
//     load the row. The ByID variants resolve the tab through an id-only
//     existence probe for handlers that never read the row. The tunnel
//     family registers through registerConnHandler, which builds on
//     registerOwnerGuarded. Only GetWorkerSystemInfo, which reads no
//     request, registers through ownerOnlyRegistrar.Register directly.
//   - gateNone      — Ping; a liveness probe that does no work and discloses
//     nothing, ungated by design.
//
// RegisterAll also binds svc.Cleanup as the drain every dispatchTracked
// registration requires, so a dispatcher cannot carry this service's tracked
// handlers without the WaitGroup Shutdown waits on. Both objects are
// already arguments here, which is what makes the binding derivable from
// the call rather than a second one an entry point has to remember: a
// worker entry point once shipped without it, and registering tracked
// handlers against an unbound dispatcher is silent -- the Add(1)/Done()
// pair is skipped, so Shutdown waits on an always-zero WaitGroup and
// returns while a close handler is still mutating the DB that teardown is
// about to shut.
func RegisterAll(d *channel.Dispatcher, svc *Service) {
	d.BindCleanup(&svc.Cleanup)
	_ = registerAllWithGuards(d, svc)
}

// registerAllWithGuards is the registration body shared by RegisterAll and
// tests that need the gate map. Production call sites use RegisterAll; tests
// call this on a throwaway dispatcher so the gate map and Methods() come from
// the same function production runs — replay drift is impossible. Each
// method's scope and reply shape are read from its proto declaration
// (rpcaccess), not recorded here.
func registerAllWithGuards(d *channel.Dispatcher, svc *Service) map[string]methodGate {
	r := newRegistrar(d, svc)
	// Ping is the one method that is not owner-only (gateNone), so its family
	// is the one that receives the registrar itself.
	registerPingHandler(r, svc)
	// Every other family is owner-only by construction: it receives only the
	// owner gate (see ownerOnlyRegistrar).
	ownerOnly := r.ownerOnly()
	registerDevelopmentHandlers(ownerOnly, svc)
	registerFileHandlers(ownerOnly, svc)
	registerGitHandlers(ownerOnly, svc)
	registerTerminalHandlers(ownerOnly, svc)
	registerAgentHandlers(ownerOnly, svc)
	registerAgentCommandsHandler(ownerOnly, svc)
	registerAgentSessionHandlers(ownerOnly, svc)
	registerArtifactHandlers(ownerOnly, svc)
	registerSearchHandlers(ownerOnly, svc)
	registerSemanticEventsHandler(ownerOnly, svc)
	registerCloseTabHandler(ownerOnly, svc)
	registerWorkerPrivateCommandHandlers(ownerOnly, svc)
	registerUsageHandlers(ownerOnly, svc)
	registerModelCatalogHandlers(ownerOnly, svc)
	registerCleanupHandlers(ownerOnly, svc)
	registerSysInfoHandlers(ownerOnly, svc)
	registerSshHostHandlers(ownerOnly, svc)
	registerBrowserHandlers(ownerOnly, svc)
	registerNotificationChannelHandlers(ownerOnly, svc)
	registerComputerHandlers(ownerOnly, svc)
	tunnels := registerTunnelHandlers(ownerOnly, svc.BrowserEgress)
	// Swap in the new manager and Stop the prior one it displaced. A
	// re-registration (a future reconnect flow, or a test re-running RegisterAll
	// on a throwaway dispatcher) would otherwise orphan the prior manager's
	// reaper goroutine -- its Stop would never be called, the exact leak the
	// reaper exists to prevent. Stopping the displaced manager makes "no orphaned
	// sweeper" an invariant rather than a convention. Stop is a no-op on a manager
	// whose sweeper never started (the common case for re-registration before any
	// half-close). The Swap is atomic so a concurrent Shutdown.Load sees either
	// the prior or the new manager, never a torn pointer -- the same reason
	// owner is an atomic.Pointer.
	if prior := svc.tunnels.Swap(tunnels); prior != nil {
		prior.Stop()
	}
	return r.gates
}

// optionGroupLabelInGroups returns the display label of the option group with the
// given id within a specific catalog, falling back to the id when the group is absent
// or unlabeled. The catalog-scanning core shared by buildSettingsChanges /
// applyOptionChanges (which fetch the catalog once and pass it in) and the sink's
// server-initiated settings_changed notifications (NotifyPermissionModeChanged).
func optionGroupLabelInGroups(groups []*leapmuxv1.AvailableOptionGroup, key string) string {
	if label := optionids.GroupByID(groups, key).GetLabel(); label != "" {
		return label
	}
	return key
}

// findOptionInGroup returns the option with id `value` in the group keyed by `key`, or nil
// when the group or option is absent. Shared by optionLabelInGroups and optionGroupOffersValue,
// which differ only in what they read off the match (its display name vs its mere presence).
func findOptionInGroup(groups []*leapmuxv1.AvailableOptionGroup, key, value string) *leapmuxv1.AvailableOption {
	for _, opt := range optionids.GroupByID(groups, key).GetOptions() {
		if opt.GetId() == value {
			return opt
		}
	}
	return nil
}

// optionLabelInGroups resolves an option value's display name within a specific
// option-group catalog, falling back to the raw value when the group or option is
// absent (or carries no name). The catalog-scanning core shared by applyOptionChanges,
// which feeds it the agent's live catalog, and resolveOptionValueLabel, which also
// consults the catalog persisted on the agent row.
func optionLabelInGroups(groups []*leapmuxv1.AvailableOptionGroup, key, value string) string {
	if opt := findOptionInGroup(groups, key, value); opt != nil {
		if name := opt.GetName(); name != "" {
			return name
		}
	}
	return value
}

// resolveOptionValueLabel resolves an option value's display name, preferring the
// live catalog and falling back to a historical (e.g. row-persisted) catalog, then
// the raw value. The live label wins so a still-offered value shows its current
// name; a value the live catalog has since dropped -- the model a session just
// switched away from (Claude hides standard-context Opus behind "default", so
// "opus[1m]" is listed only while active), or an effort tier the new model doesn't
// offer (e.g. "xhigh" after Opus->Sonnet) -- still resolves via the historical
// catalog instead of leaking the raw bracketed id into the settings_changed
// notification.
func resolveOptionValueLabel(live, prev []*leapmuxv1.AvailableOptionGroup, key, value string) string {
	// Prefer the live catalog when it actually OFFERS the value -- a presence check, not a
	// label-equality one. A self-named option (display name == id, e.g. a primary-agent id or
	// a sandbox policy like "read-only") has label == value, which a `label != value` test
	// would misread as "absent from live" and then let a stale historical name from prev win.
	// Only when the value is genuinely absent from the live catalog do we fall back to prev.
	if optionGroupOffersValue(live, key, value) {
		return optionLabelInGroups(live, key, value)
	}
	return optionLabelInGroups(prev, key, value)
}

// optionGroupOffersValue reports whether the group keyed by `key` lists `value` as one of
// its selectable options, regardless of whether that option carries a display name.
func optionGroupOffersValue(groups []*leapmuxv1.AvailableOptionGroup, key, value string) bool {
	return findOptionInGroup(groups, key, value) != nil
}

// protoJSONValue defers protojson.Format until a handler actually emits
// the record it is attached to.
//
// Go evaluates call arguments eagerly, so passing protojson.Format(msg)
// straight to slog.Debug runs a full reflection-driven proto->JSON
// serialization on every call and throws the string away at the default
// INFO level. These payloads ride the per-RPC and per-event hot paths,
// so that is real work per request and per streamed frame. slog resolves
// a LogValuer only once the record survives the level check, which for
// a disabled level is never.
type protoJSONValue struct{ msg proto.Message }

// LogValue implements slog.LogValuer.
func (p protoJSONValue) LogValue() slog.Value {
	return slog.StringValue(protojson.Format(p.msg))
}

// lazyProtoJSON wraps msg so its protojson rendering happens only if the
// log record is actually emitted.
func lazyProtoJSON(msg proto.Message) protoJSONValue {
	return protoJSONValue{msg: msg}
}

// sendProtoResponse is a helper that serializes a proto response and sends it.
func sendProtoResponse(sender channel.ResponseWriter, msg proto.Message) {
	_ = sendProtoResponseErr(sender, msg)
}

// sendProtoResponseErr serializes a proto response, sends it while preserving
// metadata-only logging and the ResourceExhausted fallback, and returns any
// transport or channel rejection error from SendResponse.
func sendProtoResponseErr(sender channel.ResponseWriter, msg proto.Message) error {
	private, metadataOnly := sender.(metadataOnlyPayloadWriter)
	if !metadataOnly {
		slog.Debug("response payload", "payload", lazyProtoJSON(msg))
	}
	data, err := proto.Marshal(msg)
	if err != nil {
		if metadataOnly {
			slog.Error("marshal private response", "method", private.procedure, "status", codes.Internal)
		} else {
			slog.Error("failed to marshal response", "error", err)
		}
		sendInternalError(sender, "internal: marshal response")
		return err
	}
	if metadataOnly {
		slog.Debug("private response", "method", private.procedure, "status", codes.OK, "bytes", len(data))
	}
	return sendInnerResponseErr(sender, channelwire.NewPayloadResponse(data))
}

// sendInnerResponse preserves the channel's explicit oversized-response failure.
func sendInnerResponse(sender channel.ResponseWriter, response *leapmuxv1.InnerRpcResponse) {
	_ = sendInnerResponseErr(sender, response)
}

func sendInnerResponseErr(sender channel.ResponseWriter, response *leapmuxv1.InnerRpcResponse) error {
	err := sender.SendResponse(response)
	if err != nil {
		// A rejected message is the one send failure worth answering: the
		// channel refused THIS payload on its own terms (it is over the
		// size cap), so the transport is fine and a small reply will get
		// through. Discarding it left the caller with nothing at all on
		// the wire, waiting out its request timeout with no diagnosis --
		// and every oversize unary response looked identical to a hung
		// worker.
		//
		// Any other error means the transport itself is gone, where a
		// second send would fail the same way and there is nobody left to
		// read it.
		if errors.Is(err, channel.ErrMessageRejected) {
			slog.Warn("response too large for the channel; answering with an error instead",
				"bytes", len(response.GetPayload()), "status", codes.ResourceExhausted)
			_ = sender.SendError(int32(codes.ResourceExhausted),
				"response too large to deliver; request a smaller range")
		}
	}
	return err
}

// unmarshalRequest is a helper that deserializes an InnerRpcRequest payload.
func unmarshalRequest(req *leapmuxv1.InnerRpcRequest, msg proto.Message, sender channel.ResponseWriter) error {
	err := proto.Unmarshal(req.GetPayload(), msg)
	if rpcaccess.MetadataOnlyLogging(req.GetMethod()) {
		status := codes.OK
		if err != nil {
			status = codes.InvalidArgument
		}
		slog.Debug("private request", "method", req.GetMethod(), "status", status, "bytes", len(req.GetPayload()))
		return err
	}
	if err != nil {
		return err
	}
	if _, metadataOnly := sender.(metadataOnlyPayloadWriter); metadataOnly {
		slog.Debug("request payload metadata", "method", req.GetMethod(), "bytes", len(req.GetPayload()))
		return nil
	}
	slog.Debug("request payload",
		"method", req.GetMethod(),
		"payload", lazyProtoJSON(msg),
	)
	return nil
}

// sendInternalError sends an Internal error response.
func sendInternalError(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.Internal), msg)
}

// sendNotFoundError sends a NotFound error response.
func sendNotFoundError(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.NotFound), msg)
}

// sendPermissionDenied sends a PermissionDenied error response.
func sendPermissionDenied(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.PermissionDenied), msg)
}

// sendInvalidArgument sends an InvalidArgument error response.
func sendInvalidArgument(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.InvalidArgument), msg)
}

// refuseIfShuttingDown rejects a tab-opening request once Shutdown has begun,
// and reports whether it did. The three handlers that call `begin` on a startup
// registry use it: an explicit error is a better answer than a tab whose
// process is about to be killed unannounced, and it is what makes Shutdown's
// documented "no new requests" precondition true rather than merely asserted.
// holdRelaunch claims a startup entry too. It reads shuttingDown itself, because
// the requests that reach it still run during Shutdown.
func (svc *Service) refuseIfShuttingDown(sender channel.ResponseWriter) bool {
	if !svc.shuttingDown.Load() {
		return false
	}
	sendFailedPrecondition(sender, "worker is shutting down")
	return true
}

// sendStartupRefused answers a tab-opening request whose startup claim the
// registry refused. During a shutdown the refusal is the shutdown: the worker
// is going away, and that is the answer a client needs, whatever raced the
// claim. Any other refusal states the race that holds the id. shuttingDown is
// set before closeClaims, so a claim refused by the latch always reads the
// latch here too.
func (svc *Service) sendStartupRefused(sender channel.ResponseWriter, inProgressMessage string) {
	if svc.refuseIfShuttingDown(sender) {
		return
	}
	sendFailedPrecondition(sender, inProgressMessage)
}

// sendFailedPrecondition sends a FailedPrecondition error response.
// Used when the request is valid but the target is not in a state that
// permits the operation (e.g. sending a message to an agent that is
// still starting up).
func sendFailedPrecondition(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.FailedPrecondition), msg)
}

// sendUnavailable signals a transient failure. The frontend RPC layer retries
// this code with a restricted exponential backoff.
func sendUnavailable(sender channel.ResponseWriter, msg string) {
	_ = sender.SendError(int32(codes.Unavailable), msg)
}

// sendValidationError routes a validation failure to the most accurate
// gRPC code. A canceled or expired context gets its own status. A worktree
// lookup preserves its refusal, missing result, or execution failure. Other
// validation errors describe invalid arguments. Without the split, a client
// disconnect during a slow `git worktree list` validation surfaced as
// "invalid_argument: context canceled", which is misleading both for
// the user-facing toast and for any client-side telemetry that filters
// by code.
func sendValidationError(sender channel.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		_ = sender.SendError(int32(codes.Canceled), err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		_ = sender.SendError(int32(codes.DeadlineExceeded), err.Error())
	case errors.Is(err, errGitWorktreeReadScope):
		sendPermissionDenied(sender, err.Error())
	case errors.Is(err, errGitWorktreeNotFound):
		sendNotFoundError(sender, err.Error())
	case errors.Is(err, errGitWorktreeAmbiguous), errors.Is(err, errSelectedWorktreeChanged):
		_ = sender.SendError(int32(codes.FailedPrecondition), err.Error())
	case errors.Is(err, errGitWorktreeLookup):
		sendInternalError(sender, err.Error())
	default:
		sendInvalidArgument(sender, err.Error())
	}
}

// sendGitCreationValidationError marks definitive selection failures as editable.
func sendGitCreationValidationError(sender channel.ResponseWriter, err error) {
	if errors.Is(err, errGitWorktreeAmbiguous) || errors.Is(err, errSelectedWorktreeChanged) {
		sendCreationRefused(sender, err.Error())
		return
	}
	sendValidationError(sender, err)
}

// normalizeWorkingDir resolves the working directory for unpinned tab payloads
// and Quake terminal addresses. The fallback supplies a directory when the
// request omits the path or sends only whitespace.
//
// The absolute-path requirement is the point of sharing this. A working dir is
// the one field every branch-context operation hands to `git -C` --
// getTabWorkingDir, linkTabToWorktree, the branch-sibling scan, PushBranch
// -- and `git -C` resolves a relative path against the WORKER PROCESS's cwd,
// which is never the client's. A stored `.` or `../peer-repo` therefore does not
// fail loudly; it silently answers for whatever repository the worker happens to
// sit in, so a close inspection reports the wrong branch's dirty state and
// `--worktree=push` can commit and push a repository the user never named.
// Refusing at the write point is the same call TabPayloadStore.Register already
// makes for file_path, applied to the other half of the same lookup.
//
// Quake terminal lookups use the same normalizer. The lookup and the write
// both clean a path such as `/repo/` to `/repo` so they use the same address.
//
// SanitizePath also refuses `..`, which this function used to accept whenever
// the path was otherwise absolute. That is the same hazard the paragraph above
// describes, one level down: `/repo/../other` is absolute, so it passed, and it
// answers for a repository the user never named.
// The error identifies the field because file_path's guard refuses with the
// same "must be absolute" tail: a caller that reads only the tail cannot tell
// which half of a file-tab registration it broke.
func normalizeWorkingDir(raw, fallback, homeDir string) (string, error) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		dir = fallback
	}
	clean, err := validate.SanitizePath(dir, homeDir)
	if err != nil {
		if errors.Is(err, validate.ErrNotAbsolute) {
			return "", fmt.Errorf("working_dir must be absolute, got %q: %w", dir, err)
		}
		return "", fmt.Errorf("working_dir is not a usable path, got %q: %w", dir, err)
	}
	return clean, nil
}

// expandTilde expands a leading `~` in a path against the PROCESS's home
// directory. Other forms (`~user/`, `~~`) are left unchanged.
//
// The rule lives in pathutil; this wrapper supplies only the home. Its one
// caller is the terminal's shell start directory, which a client may send in
// the `~/proj` form the shell itself would accept.
func expandTilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return pathutil.ExpandHome(path, home)
}

// bgCtx returns a background context for database operations.
func bgCtx() context.Context {
	return context.Background()
}
