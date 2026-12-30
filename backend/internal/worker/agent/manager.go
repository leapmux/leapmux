package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/util/drain"
)

// ErrAgentNotFound is returned when an agent process does not exist.
var ErrAgentNotFound = errors.New("agent not found")

// Manager tracks active agents and routes messages.
type Manager struct {
	mu                 sync.RWMutex
	agents             map[string]*agentRegistration // agentID -> runtime registration
	cachedOptionGroups map[string]cachedCatalog      // agentID -> last known option groups
	lifecycleLocks     map[string]*lifecycleEntry    // agentID -> refcounted mutex
	onExit             ExitHandler
	// registry states every provider this manager can start. It is fixed at
	// construction and never nil, so every read of a provider's registration goes
	// through the one value the worker was wired with.
	registry *Registry

	// agentDirs is where the agents of this worker create their private
	// directories. PrepareAgentDirs sets it once, before anything can start an
	// agent, and startAgentWith hands it to each start through Options.
	agentDirs *agentdir.Dirs

	// startupSlots caps how many BACKGROUND agent startups run at once: one
	// token is held from just before the provider's start func spawns the
	// process until that func returns, which is the point the provider has
	// completed its handshake (the initialize control_response, thread/start,
	// session/new, get_state -- one per provider). It never covers a running
	// agent, so it does not limit how many agents this machine hosts.
	//
	// Only a background spawn draws on it. A spawn the user asked for -- an
	// open, a restart, a /clear, a cold start behind a message -- takes no
	// permit and never waits, because the user is waiting on it: the send path
	// calls the cold start INLINE, and the client gives that RPC about fifteen
	// seconds, so a permit wait would fail the send although the message row is
	// already durable. The boot-time resume sweep is the one caller nobody is
	// waiting on, and it is the one this pool exists to hold back.
	//
	// Buffered and never nil: NewManager fills it, because a nil channel blocks
	// for ever and this manager is constructed before the startup concurrency is
	// read from the configuration. SetStartupConcurrency replaces it.
	startupSlots chan struct{}

	// modelFacts is the source of SetModelFactsLookup, or nil.
	modelFacts func(provider leapmuxv1.AgentProvider, model string) ModelFacts

	// turnRetries counts the goroutines that run accepted turn retries. StopAll
	// joins it, and WaitTurnRetriesForTest waits on it in a test. RetryTurn
	// holds m.mu across its closed check and its Add, so no Add can land once
	// StopAll's join has started, and no retry that StopAll must join can be
	// missed.
	turnRetries sync.WaitGroup

	// catalogProbes deduplicates concurrent live option-catalog probes per
	// provider and options key so two callers do not spawn duplicate CLIs
	// simultaneously. activeCatalogProbes tracks every running probe goroutine
	// (including superseded probes) so StopAll cancels all of them.
	// catalogProbeWG counts every active probe goroutine so StopAll joins all
	// of them. All are guarded by m.mu for registration/closure.
	catalogProbes       map[catalogProbeKey]*catalogProbeCall
	activeCatalogProbes map[*catalogProbeCall]struct{}
	catalogProbeCache   map[catalogProbeKey]cachedCatalogProbe
	sideQuestionProbes  map[leapmuxv1.AgentProvider]*sideQuestionProbeState
	catalogProbeWG      sync.WaitGroup

	// catalogProbeSlots caps how many catalog probes run at once. The model
	// menu can ask for the catalogs of all installed providers together, and
	// each probe starts the CLI of its provider. A probe holds its permit until
	// the ProbeCatalog of its provider returns.
	//
	// It is not startupSlots, because a CLI that hangs holds its permit for the
	// whole startup timeout. In a shared pool, a few such probes would stop the
	// boot-time resume sweep for that time.
	catalogProbeSlots chan struct{}

	// closed refuses every later start and turn retry. StopAll sets it once
	// and nothing clears it: a manager that is shutting down admits no new
	// process, because nothing would stop a process started after the sweep
	// snapshot it was closed against.
	closed bool
}

// ErrManagerClosed is returned when a start or a turn retry arrives after
// StopAll began closing the manager.
var ErrManagerClosed = errors.New("agent manager is closed")

// lifecycleEntry is a per-agent mutex whose refcount is guarded by Manager.mu.
// Entries are evicted when no caller holds or is waiting for the lock.
type lifecycleEntry struct {
	mu       sync.Mutex
	refcount int
}

// NewManager creates a new agent Manager that starts the providers registry
// states. The optional onExit handler is called when any agent process exits.
//
// It panics on a nil registry: a manager without one could start nothing, and
// every caller that reads a provider's registration would read nothing, so the
// wiring mistake must surface at construction rather than at the first spawn.
func NewManager(registry *Registry, onExit ExitHandler) *Manager {
	if registry == nil {
		panic("agent: NewManager requires a registry")
	}
	return &Manager{
		registry:            registry,
		agents:              make(map[string]*agentRegistration),
		cachedOptionGroups:  make(map[string]cachedCatalog),
		lifecycleLocks:      make(map[string]*lifecycleEntry),
		catalogProbes:       make(map[catalogProbeKey]*catalogProbeCall),
		activeCatalogProbes: make(map[*catalogProbeCall]struct{}),
		catalogProbeCache:   make(map[catalogProbeKey]cachedCatalogProbe),
		sideQuestionProbes:  make(map[leapmuxv1.AgentProvider]*sideQuestionProbeState),
		onExit:              onExit,
		startupSlots:        newStartupSlots(config.ResolveStartupConcurrency(0)),
		catalogProbeSlots:   newStartupSlots(config.ResolveStartupConcurrency(0)),
	}
}

// newStartupSlots builds a permit channel of capacity n. n is already resolved
// by config.ResolveStartupConcurrency, so a non-positive value here would be a
// caller bug; the max keeps it from producing an unbuffered channel, which
// admits nobody and would wedge every background spawn.
func newStartupSlots(n int) chan struct{} {
	return make(chan struct{}, max(n, 1))
}

// SetStartupConcurrency replaces the background startup permit pool. n <= 0
// restores the default (see config.ResolveStartupConcurrency).
//
// Call it before the manager is reachable by anything that spawns. Wire does,
// beside SetOnExit and well before SetChannelMgr publishes the manager to the
// connect loop, so no in-flight startup can be holding a permit from the pool
// this discards -- a swap under load would let the two pools admit
// old+new callers at once, briefly doubling the configured concurrency.
func (m *Manager) SetStartupConcurrency(n int) {
	slots := newStartupSlots(config.ResolveStartupConcurrency(n))
	m.mu.Lock()
	m.startupSlots = slots
	m.mu.Unlock()
}

// errAgentDirsPrepared refuses a second PrepareAgentDirs.
var errAgentDirsPrepared = errors.New("agent: the agent directories are prepared already")

// StartSideQuestion starts an ephemeral provider without adding it to the live
// agent registry. The caller owns the resulting process and joins it after use.
func (m *Manager) StartSideQuestion(ctx context.Context, opts Options, sink ProviderServices) (Agent, error) {
	reg := m.registry.byProvider[opts.AgentProvider]
	if reg.SideQuestionOptions == nil {
		return nil, errors.New("this agent does not support read-only side questions")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	opts.AgentDirs = m.agentDirs
	m.mu.Unlock()
	opts.SideQuestion = true
	opts.SkipGitExclude = true
	opts.LoginShell = false
	opts.Options = reg.SideQuestionOptions(opts.Options)
	return reg.Start(ctx, opts, sink)
}

// PrepareAgentDirs prepares the private directories of this worker's agents,
// with the spec of each provider that the registry states one for, and with a
// base under dataDir. It starts the sweep of the directories that ended
// workers left, and returns without waiting for it: an agent that creates its
// directory waits for the sweep of that directory's parent. The sweep stops
// early when ctx ends.
//
// Call it once, before anything can start an agent. Wire does. It fails only
// for a wiring mistake: specs that NewRegistry would refuse, or a second call.
func (m *Manager) PrepareAgentDirs(ctx context.Context, dataDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.agentDirs != nil {
		return errAgentDirsPrepared
	}
	dirs, err := agentdir.Start(ctx, agentdir.Config{DataDir: dataDir, Specs: m.registry.AgentDirSpecs()})
	if err != nil {
		return fmt.Errorf("prepare the agent directories: %w", err)
	}
	m.agentDirs = dirs
	return nil
}

// StartupConcurrency reports the background permit pool's current capacity.
//
// It is the ONE source of truth for the configured number. The resume sweep
// reads it to size its own fan-out, so the depth of the queue in front of the
// pool matches the pool, and neither can drift when a wiring line is missed.
// A caller must not branch on it to decide WHETHER to spawn -- the pool itself
// enforces that, on the spawn path, for every background caller.
func (m *Manager) StartupConcurrency() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cap(m.startupSlots)
}

// acquireStartupSlot takes one background startup permit, blocking while the
// configured number of background startups are already in flight. The returned
// function releases it. Defer it around the start func, so a start that returns
// an error AND a start that panics both give the permit back -- a leaked permit
// shrinks the pool for the life of the process.
//
// It selects on ctx.Done() so a startup whose tab is closed while it waits
// gives its place up instead of spawning a process nobody wants. The permit is
// read once under the lock rather than through m.startupSlots at both ends, so
// a concurrent SetStartupConcurrency cannot make the release land in a
// different pool than the acquire.
func (m *Manager) acquireStartupSlot(ctx context.Context) (release func(), err error) {
	m.mu.RLock()
	slots := m.startupSlots
	m.mu.RUnlock()
	return acquireSlot(ctx, slots)
}

// acquireSlot takes one permit from slots, and blocks while none is free. It
// gives up when ctx ends. The returned function releases the permit.
func acquireSlot(ctx context.Context, slots chan struct{}) (release func(), err error) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SetOnExit replaces the exit handler. The runner uses this to wire a
// service-aware handler (which has access to OutputHandler / DB queries)
// after the service.Service is constructed. The handler is read inside
// the per-agent Wait goroutine under m.mu so a concurrent swap is
// observed atomically by every in-flight exit.
func (m *Manager) SetOnExit(onExit ExitHandler) {
	m.mu.Lock()
	m.onExit = onExit
	m.mu.Unlock()
}

// ExitHandlerForTest returns the installed exit handler so a wiring test can
// RUN it.
//
// A non-nil check proves only that some handler is installed. Only the
// handler's BEHAVIOR identifies the service-aware one. Nothing else fails when
// the wiring is dropped: a dead process leaves every in-flight subagent and
// shell row 'running' for good. The sidebar then shows work that does not
// happen, and no error leads back to the missing call.
func (m *Manager) ExitHandlerForTest() ExitHandler {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.onExit
}

// PutAgentForTest registers a as the running agent agentID, without a process,
// so a test can reach the manager's dispatch for an agent it built itself. It
// replaces any agent already registered under that id, and starts no Wait
// goroutine, so nothing removes the entry when a exits.
func (m *Manager) PutAgentForTest(agentID string, a Agent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.agents[agentID] = newAgentRegistration(a, nil)
}

// WaitTurnRetriesForTest waits until every turn retry that RetryTurn accepted
// finished its phases. A test reads the phases that ran after this returns,
// instead of a sleep that guesses when the retry goroutine ends.
func (m *Manager) WaitTurnRetriesForTest() {
	m.turnRetries.Wait()
}

// LifecycleLockCallersForTest reports how many callers hold or wait for the
// lifecycle lock of agentID. LockAgent counts a caller before it blocks on the
// lock, so a count of two while one caller holds the lock proves that a second
// caller waits on it. A test reads that instead of a sleep that guesses how
// long the second caller takes to arrive.
func (m *Manager) LifecycleLockCallersForTest(agentID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if entry, ok := m.lifecycleLocks[agentID]; ok {
		return entry.refcount
	}
	return 0
}

// LockAgent acquires a per-agent mutex that serializes multi-step lifecycle
// operations (typically stop-then-start) against concurrent callers. Without
// this, a second restart can slip in between the first's stop and start and
// race the "agent already running" check in StartAgent. The returned function
// releases the lock — callers should defer it.
func (m *Manager) LockAgent(agentID string) func() {
	entry, release := m.retainLifecycleLock(agentID)
	entry.mu.Lock()
	return func() { entry.mu.Unlock(); release() }
}

// TryLockAgent refuses contention instead of queuing another replacement.
func (m *Manager) TryLockAgent(agentID string) (func(), bool) {
	entry, release := m.retainLifecycleLock(agentID)
	if !entry.mu.TryLock() {
		release()
		return nil, false
	}
	return func() { entry.mu.Unlock(); release() }, true
}

func (m *Manager) retainLifecycleLock(agentID string) (*lifecycleEntry, func()) {
	m.mu.Lock()
	entry, ok := m.lifecycleLocks[agentID]
	if !ok {
		entry = &lifecycleEntry{}
		m.lifecycleLocks[agentID] = entry
	}
	entry.refcount++
	m.mu.Unlock()

	return entry, func() {
		m.mu.Lock()
		entry.refcount--
		if entry.refcount == 0 {
			delete(m.lifecycleLocks, agentID)
		}
		m.mu.Unlock()
	}
}

// RestartAgent atomically stops any running agent for opts.AgentID, waits
// for it to fully exit, then starts a new one. Concurrent restarts for the
// same agent ID are serialized via LockAgent. Callers that need to interleave
// work between stop and start should use LockAgent directly.
//
// stopAndWait waits for the old process's background exit goroutine to finish -- including its
// onExit cleanup (ClearPendingControlRequests, keyed by agent id) -- BEFORE returning, so the
// new provider started here can never have its freshly-persisted control requests wiped by the
// old process's late onExit.
func (m *Manager) RestartAgent(ctx context.Context, opts Options, sink ProviderServices) (map[string]string, error) {
	unlock := m.LockAgent(opts.AgentID)
	defer unlock()

	m.stopAndWait(opts.AgentID, false)
	return m.StartAgent(ctx, opts, sink)
}

// StartAgent spawns an agent for the given agent ID, dispatching based on
// opts.AgentProvider.
// The sink receives parsed output events.
// Returns the confirmed option values from the startup handshake (e.g.
// permission mode, discovered model), keyed by option-group id.
func (m *Manager) StartAgent(ctx context.Context, opts Options, sink ProviderServices) (map[string]string, error) {
	return m.startAgent(ctx, opts, sink, false)
}

// StartBackgroundAgent is StartAgent for a spawn nobody is waiting on -- today
// the boot-time resume sweep. It is the only entry point that draws on the
// startup permit pool, so a machine restoring two hundred tabs cannot run two
// hundred handshakes at once, while a tab the user opens by hand never waits
// behind them.
func (m *Manager) StartBackgroundAgent(ctx context.Context, opts Options, sink ProviderServices) (map[string]string, error) {
	return m.startAgent(ctx, opts, sink, true)
}

func (m *Manager) startAgent(ctx context.Context, opts Options, sink ProviderServices, background bool) (map[string]string, error) {
	reg, ok := m.registry.Registration(opts.AgentProvider)
	if !ok {
		return nil, fmt.Errorf("unsupported agent provider: %v", opts.AgentProvider)
	}
	if err := reg.Directories.Validate(opts.Session.Kind, opts.AdditionalDirs); err != nil {
		return nil, err
	}
	return m.startAgentWith(ctx, opts, sink, reg.Start, background)
}

// StartAgentWith is StartAgent with the start function supplied by the caller
// instead of read from the registry. Everything else is StartAgent's own path:
// the duplicate-agent check, the registration of the running agent, and its exit
// handling. A caller that must run a program other than the provider's own -- a
// test that stands a mock process in for a provider -- uses it, and the Manager
// treats the result exactly as it treats any other agent.
func (m *Manager) StartAgentWith(ctx context.Context, opts Options, sink ProviderServices, start StartFunc) (map[string]string, error) {
	return m.startAgentWith(ctx, opts, sink, start, false)
}

// Keep the source alive from the session check through the last native fork request.
func (m *Manager) forkHeldSession(ctx context.Context, sourceID, sessionID string) (string, bool, error) {
	source, release := m.LockProvider(sourceID)
	defer release()
	forker, ok := source.(SessionForker)
	if !ok {
		return "", false, nil
	}
	return forker.ForkHeldSession(ctx, sessionID)
}

// retainFailedStartBackgroundTasks ends only output accepted by an invoked failed attempt.
// It does not run registered-process cleanup or enter lifecycle APIs from publication.
func retainFailedStartBackgroundTasks(agentID string, output OutputEffectServices) {
	if output == nil {
		return
	}
	operation := output.CaptureBackgroundTaskStartFailure()
	if operation == nil {
		return
	}
	queue := output.OutputQueue()
	if queue == nil {
		slog.Error("the failed startup registry has no output queue", "agent_id", agentID)
		return
	}
	queue.Append(OutputWrite{Label: "finalize the failed startup registry", Run: operation})
	if err := queue.Flush(); OutputFailed(err) {
		slog.Warn("retain background tasks after startup failure", "agent_id", agentID, "error", err)
	}
}

// Registry returns the registry this manager was built with. Every caller that
// reads a provider's registration reads it here, so the worker has exactly one.
func (m *Manager) Registry() *Registry {
	return m.registry
}

func (m *Manager) startAgentWith(ctx context.Context, opts Options, sink ProviderServices, start StartFunc, background bool) (map[string]string, error) {
	decision := opts.ResumeOutput
	registered := false
	if decision != nil {
		defer func() {
			if !registered {
				decision.Reject(ErrResumeUnverified)
			}
		}()
	}
	commitPendingPreset := opts.CommitPendingPermissionPreset
	opts.CommitPendingPermissionPreset = nil
	verification := opts.LaunchVerification
	opts.LaunchVerification = nil
	if err := opts.CheckRequiredPermissionPreset(opts.Get); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if _, exists := m.agents[opts.AgentID]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("agent already running for agent %s", opts.AgentID)
	}
	// The worker's one set of agent directories, unless the caller states its
	// own: a test that starts a provider through the manager does.
	if opts.AgentDirs == nil {
		opts.AgentDirs = m.agentDirs
	}
	m.mu.Unlock()
	if source := opts.ForkSourceAgentID; opts.ForkHeldSession == nil && source != "" && source != opts.AgentID {
		opts.ForkHeldSession = func(ctx context.Context, sessionID string) (string, bool, error) {
			return m.forkHeldSession(ctx, source, sessionID)
		}
	}

	// Keep the launch's LeapMux directory out of `git status`.
	// If Git cannot write the exclude file, it can still show the directory.
	// The agent can run either way. The file I/O stays outside m.mu.
	if !opts.SkipGitExclude {
		excludeErr, verifyErr := verification.EnsureExcluded(opts.WorkingDir)
		if verifyErr != nil {
			return nil, verifyErr
		}
		if excludeErr != nil {
			slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.",
				"agent_id", opts.AgentID, "working_dir", opts.WorkingDir, "error", excludeErr)
		}
	}

	// Throttle the SPAWN, not the agent, and only a background one. start blocks
	// from the exec through the provider's startup handshake, so the permit is
	// held for exactly the window this cap is about and is given back before the
	// agent is registered.
	//
	// A spawn the user asked for takes no permit and never waits. That is the
	// whole point of the split: the cap exists so a boot-time sweep does not
	// start two hundred CLIs at once, and a user who opens a tab in the middle of
	// that sweep is not the one who should pay for it.
	//
	// The release is deferred inside a closure rather than called after start
	// returns. A provider that panics mid-handshake would otherwise keep its
	// permit for the life of the process: a recovered panic leaves the worker
	// running one permit short, and after enough of them the sweep blocks in
	// acquireStartupSlot with nothing logged.
	startInvoked := false
	invokeStart := func() (Agent, error) {
		if err := verification.Verify(ctx); err != nil {
			return nil, err
		}
		startInvoked = true
		return start(ctx, opts, servicesForResume(decision, sink))
	}
	provider, err := func() (Agent, error) {
		if !background {
			return invokeStart()
		}
		release, err := m.acquireStartupSlot(ctx)
		if err != nil {
			return nil, fmt.Errorf("wait for an agent startup slot: %w", err)
		}
		defer release()
		return invokeStart()
	}()
	if err != nil {
		if decision != nil {
			decision.Reject(err)
		}
		if startInvoked {
			retainFailedStartBackgroundTasks(opts.AgentID, sink)
		}
		return nil, err
	}

	abandon := func(cause error) (map[string]string, error) {
		if decision != nil {
			decision.Reject(cause)
		}
		provider.Stop()
		_ = provider.Wait()
		retainFailedStartBackgroundTasks(opts.AgentID, sink)
		return nil, cause
	}

	groups := provider.OptionGroups()
	confirmedOptions := provider.SettingsSnapshot().ConfirmedOptions()
	if err := opts.CheckRequiredPermissionPreset(confirmedOptions.Get); err != nil {
		return abandon(err)
	}
	deferred := false
	if decision != nil {
		deferred, err = decision.deferSettings(confirmedOptions, groups)
		if err != nil {
			return abandon(err)
		}
	}
	if commitPendingPreset != nil && !deferred {
		if err := commitPendingPreset(ctx); err != nil {
			return abandon(err)
		}
	}

	// done is closed once the exit goroutine below has fully finished (past onExit), so
	// stopAndWait waits on it before returning, so a restart's new provider is
	// not registered until this process's onExit (which clears control_requests by agent id)
	// has run, and so cannot have its own requests wiped by it.
	done := make(chan struct{})
	entry := newAgentRegistration(provider, done)
	entry.agentProvider = opts.AgentProvider
	entry.withoutOwnMemory = opts.SharedMemory
	entry.resumeOutput = decision

	m.mu.Lock()
	if m.closed {
		// StopAll ran while this start was inside its provider handshake. The
		// sweep snapshotted before this provider existed, so its goroutines
		// know nothing about it: stop it here and wait it out, or its exit
		// handler would run unjoined against a closed database.
		m.mu.Unlock()
		return abandon(ErrManagerClosed)
	}
	m.agents[opts.AgentID] = entry
	registered = true
	if !deferred && len(groups) > 0 {
		m.cachedOptionGroups[opts.AgentID] = cachedCatalog{groups: groups, model: optionids.CurrentValue(groups, OptionIDModel), registration: entry}
	}
	m.mu.Unlock()

	// Wait for the agent to exit in the background, then clean up.
	go func() {
		// Close done after onExit returns, so stopAndWait observes completed cleanup.
		// The registration drops its channel under the lock first.
		defer func() {
			m.mu.Lock()
			entry.done = nil
			m.mu.Unlock()
			close(done)
		}()

		err := provider.Wait()
		// The process ended. The slot stays registered until onExit finishes,
		// so record the state that the slot no longer carries.
		m.mu.Lock()
		entry.exiting = true
		m.mu.Unlock()

		// Read IsStopped once. It reflects mutable process state; reading it
		// twice (once for the log, once for onExit) could diverge if it changed
		// between the reads, mislabeling the registry rows as 'interrupted'
		// (crash) instead of 'stopped' (user action).
		stopped := provider.IsStopped()
		if decision != nil {
			if stopped {
				decision.Reject(context.Canceled)
			} else {
				decision.Reject(ErrResumeUnverified)
			}
		}
		if stopped {
			slog.Info("agent stopped",
				"agent_id", opts.AgentID,
			)
		} else if err != nil {
			stderr := provider.Stderr()
			slog.Warn("agent exited with error",
				"agent_id", opts.AgentID,
				"error", err,
				// The text of another program. It can quote the conversation.
				"stderr", logging.ConsoleOnly(stderr),
			)
		} else {
			slog.Info("agent exited",
				"agent_id", opts.AgentID,
			)
		}

		// onExit clears the exited process's pending control_requests (by agent id). It fires
		// for EVERY exit including a relaunch's old-process stop; this is safe because
		// stopAndWait blocks until this goroutine (and thus this onExit) completes before any
		// new provider for the same agent id is registered -- so the requests it clears
		// genuinely belong only to the process that just went away.
		m.mu.RLock()
		onExit := m.onExit
		m.mu.RUnlock()
		if onExit != nil {
			onExit(ProcessExit{ResumeOutput: opts.ResumeOutput, AgentID: opts.AgentID, Err: err, Stopped: stopped, Output: sink})
		}

		m.mu.Lock()
		// Clear this registration's exit state even if another registration replaced it.
		entry.exiting = false
		// Release the slot only after onExit pauses durable input. A turn-end
		// drain can otherwise see no provider and restart a process after a crash.
		// Only remove entries that still point at this provider. The identity
		// check protects a defensive replacement from an old exit goroutine.
		if m.agents[opts.AgentID] == entry {
			delete(m.agents, opts.AgentID)
			delete(m.cachedOptionGroups, opts.AgentID)
		}
		m.mu.Unlock()
	}()
	// Both callbacks can synchronously wait for process exit. Start the exit
	// goroutine first, and publish only after registration makes current state
	// readable. Startup output can have reported health before registration.
	sink.PublishGoalCapabilities()
	sink.PublishInputProcessState()

	return confirmedOptions, nil
}

// SendInput routes a user message to the specified agent, waiting out any
// lifecycle operation that is in flight for it.
//
// A restart stops the old process and starts a new process. Resolve the provider
// under the lifecycle lock so input that arrives during this interval reaches
// the new process.
//
// The lock covers only provider resolution. Preparation and provider writes run
// after it releases, so neither can prevent a restart or explicit steering.
// Delivery prepares and retains that instance, and the provider checks native
// admission if its process or session changes before the write.
// A text-route provider observes the goal command after a successful delivery.
//
// Never call this from a caller that already holds the lifecycle lock
// (LockAgent, RestartAgent): the lock is not reentrant, so it deadlocks. Send
// after the lifecycle call returns, the way the plan-execution path does. The
// same applies to an ExitHandler, which runs while a lifecycle caller waits --
// see the contract on that type.
func (m *Manager) SendInput(agentID string, input Input) (NativeInputReceipt, error) {

	p, err := m.providerAfterLifecycle(agentID)
	if err != nil {
		return NativeInputReceipt{}, err
	}
	return deliverProviderInput(p, nil, input)
}

// SendInputToSession uses a provider instance that the caller validated under its lifecycle lock.
// The provider checks the expected session while constructing the native request.
func SendInputToSession(provider Agent, sessionID string, input Input) (NativeInputReceipt, error) {
	return deliverProviderInput(provider, &sessionID, input)
}

func deliverProviderInput(p Agent, expected *string, input Input) (NativeInputReceipt, error) {
	if err := prepareProviderProcessForInput(p); err != nil {
		return NativeInputReceipt{}, err
	}
	var err error
	var receipt NativeInputReceipt
	if expected != nil {
		receipt, err = p.SendInputForSession(*expected, input)
	} else {
		receipt, err = p.SendInput(input)
	}
	if errors.Is(err, ErrAgentBusy) {
		// The refusal disproves the Worker's view of the turn, and both consumers
		// of the turn flag -- the activity state and the input queue's dispatch
		// guard -- are wrong at exactly this moment. Repairing here rather than
		// in each provider's SendInput stops another provider from
		// leaving it out. SendChildInput does NOT do this: a collab child's
		// activity comes from its background-task registry row.
		state := p.PublishTurnActive()
		return NativeInputReceipt{}, &AgentBusyError{Err: err, ActiveTurnSteerable: state.Steerable}
	}
	if err != nil {
		return NativeInputReceipt{}, err
	}
	observeGoalCommand(p, GoalDeliverySend, input.Text)
	return receipt, nil
}

// Prepare the retained delivery target. A readiness check in the service may
// precede a lifecycle replacement, so its result cannot authorize this instance.
func prepareProviderProcessForInput(p Agent) error {
	if preparer, ok := p.(InputProcessPreparer); ok {
		return preparer.PrepareInputProcess()
	}
	return nil
}

// InputProcessRecoveryState reads health and identity from the same physical
// process registration. It performs no native I/O and takes no lifecycle lock.
// A replacement during the provider read invalidates the complete result.
func (m *Manager) InputProcessRecoveryState(agentID string) (required bool, instanceID string) {
	m.mu.RLock()
	entry := m.agents[agentID]
	available := entry != nil && !entry.exiting
	provider := entry.providerOrNil()
	m.mu.RUnlock()
	preparer, supports := provider.(InputProcessPreparer)
	if !available || !supports {
		return false, ""
	}
	required = preparer.InputProcessRecoveryRequired()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.agents[agentID] != entry || entry.exiting {
		return false, ""
	}
	return required, entry.instanceID
}

// observeGoalCommand tells a text-route provider what LeapMux just delivered.
//
// Every route that reaches a provider process calls this, because the provider
// alone knows which channel its command parser reads. A route that skipped it
// would leave the CLI holding a goal the card never shows, for the life of the
// session.
func observeGoalCommand(p Agent, delivery GoalCommandDelivery, content string) {
	if commander, ok := p.(GoalTextCommander); ok {
		commander.ObserveGoalCommand(delivery, content)
	}
}

func (m *Manager) CompactContext(agentID string) error {
	p, err := m.providerAfterLifecycle(agentID)
	if err != nil {
		return err
	}
	compactor, ok := p.(ContextCompactor)
	if !ok {
		return ErrCompactionUnsupported
	}
	if err := prepareProviderProcessForInput(p); err != nil {
		return err
	}
	return compactor.CompactContext()
}

// SteerInput interrupts the active turn with more text.
//
// A queued goal command is an ordinary user message, so the user can steer it.
// The provider decides whether its steer channel reaches its command parser.
// Claude Code steers by writing the same user message.
//
// It refuses a request that states no queue item before any provider reads it.
func (m *Manager) SteerInput(agentID string, request SteerRequest) (NativeInputReceipt, error) {
	if err := request.validate(); err != nil {
		return NativeInputReceipt{}, err
	}
	p, err := m.providerAfterLifecycle(agentID)
	if err != nil {
		return NativeInputReceipt{}, err
	}
	steerer, ok := p.(InputSteerer)
	if !ok {
		return NativeInputReceipt{}, ErrSteeringUnsupported
	}
	if err := prepareProviderProcessForInput(p); err != nil {
		return NativeInputReceipt{}, err
	}
	receipt, err := steerer.SteerInput(request)
	if err == nil {
		if reporter, ok := p.(SteerEchoReporter); ok {
			receipt, err = validateSteerReceipt(reporter.SteerRowAtEcho(), receipt)
		}
	}
	if err == nil {
		observeGoalCommand(p, GoalDeliverySteer, request.Content)
	}
	return receipt, err
}

func validateSteerReceipt(rowAtEcho bool, receipt NativeInputReceipt) (NativeInputReceipt, error) {
	if rowAtEcho && (receipt.SessionID != "" || receipt.InputID != "" || receipt.TurnID != "") {
		return NativeInputReceipt{}, fmt.Errorf("%w: SteerRowAtEcho provider returned a synchronous native input receipt", ErrDeliveryUncertain)
	}
	return receipt, nil
}

// SteerPolicy reads the running provider's constant steering declarations.
func (m *Manager) SteerPolicy(agentID string) SteerPolicy {
	m.mu.RLock()
	provider := m.agents[agentID].providerOrNil()
	m.mu.RUnlock()
	var policy SteerPolicy
	if reporter, ok := provider.(SteerEchoReporter); ok {
		policy.RowAtEcho = reporter.SteerRowAtEcho()
	}
	if survivor, ok := provider.(SteerSurvivor); ok {
		policy.SurvivesTurnEnd = survivor.SteerSurvivesTurnEnd()
	}
	return policy
}

// PrepareSteer lets the provider persist buffered text before a steer row.
// The provider call runs outside the manager lock. An unknown agent changes nothing.
func (m *Manager) PrepareSteer(agentID string) {
	m.mu.RLock()
	provider := m.agents[agentID].providerOrNil()
	m.mu.RUnlock()
	if preparer, ok := provider.(SteerPreparer); ok {
		preparer.PrepareSteer()
	}
}

// SteerInputToSession uses the provider instance and session that the caller validated.
// It refuses a request that states no queue item, as Manager.SteerInput does.
func SteerInputToSession(provider Agent, sessionID string, request SteerRequest) (NativeInputReceipt, error) {
	if err := request.validate(); err != nil {
		return NativeInputReceipt{}, err
	}
	steerer, ok := provider.(SessionInputSteerer)
	if !ok {
		return NativeInputReceipt{}, ErrSteeringUnsupported
	}
	receipt, err := steerer.SteerInputForSession(sessionID, request)
	if err == nil {
		if reporter, ok := provider.(SteerEchoReporter); ok {
			receipt, err = validateSteerReceipt(reporter.SteerRowAtEcho(), receipt)
		}
	}
	if err == nil {
		observeGoalCommand(provider, GoalDeliverySteer, request.Content)
	}
	return receipt, err
}

// SupportsSteering reports whether the running agent can steer its active turn.
// It asks the provider and reports the answer. It answers false for an agent
// that does not run, and for a provider that does not implement InputSteerer.
func (m *Manager) SupportsSteering(agentID string) bool {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return false
	}
	steerer, ok := p.(InputSteerer)
	return ok && steerer.SupportsSteering()
}

// providerAfterLifecycle resolves an agent's running provider, first waiting out
// any lifecycle operation in flight for it.
//
// The whole reason to take the lifecycle lock on an input path: the map read
// must happen AFTER a restart finishes, or it hands back the process that
// restart is destroying. The lock is released before the caller writes, so
// nothing that blocks on a provider ever holds it.
func (m *Manager) providerAfterLifecycle(agentID string) (Agent, error) {
	provider, release := m.LockProvider(agentID)
	release()
	if provider == nil {
		return nil, fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}
	return provider, nil
}

// LockProvider returns the current provider, which can be nil, and retains the lifecycle lock.
// Always call release. Release the lock before an input operation waits for its response.
func (m *Manager) LockProvider(agentID string) (Agent, func()) {
	entry, unlock := m.lockRegistration(agentID)
	return entry.providerOrNil(), unlock
}

// lockRegistration returns the current registration, which can be nil, and
// retains the lifecycle lock. Always call release.
func (m *Manager) lockRegistration(agentID string) (*agentRegistration, func()) {
	unlock := m.LockAgent(agentID)

	m.mu.RLock()
	entry := m.agents[agentID]
	m.mu.RUnlock()

	return entry, unlock
}

// SendRawInput delivers one frame in the provider's own wire format to the
// specified agent, without wrapping it in a UserInputMessage.
func (m *Manager) SendRawInput(agentID string, input RawInput) error {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()

	if !ok {
		return fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}

	return p.SendRawInput(input)
}

// Interrupt aborts the agent's current turn using the provider-specific
// signal. Returns ErrAgentNotFound when the agent isn't running.
func (m *Manager) Interrupt(agentID string, stop StopContext) error {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}
	return p.Interrupt(stop)
}

// InterruptEscalationReady reports whether an earlier interrupt of this agent
// was PROVEN ineffective and the caller may escalate the next one past the
// provider's own signal -- the ZCode case, whose app-server acknowledges a stop
// and then ignores it. Only a provider that can state the fact implements the
// probe; every other provider answers false and every interrupt stays ordinary.
func (m *Manager) InterruptEscalationReady(agentID string) bool {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return false
	}
	escalatable, ok := p.(interface{ InterruptEscalationReady() bool })
	return ok && escalatable.InterruptEscalationReady()
}

// SendChildInput routes a user message to a subagent conversation (identified
// by childKey, the provider linkage key stored in the registry row_key) inside
// the owner process rootAgentID. It type-asserts the running Agent to
// ChildSteerer; providers that cannot steer a subagent return
// ErrChildOperationUnsupported. The service resolves childKey from the registry
// before calling here.
// Like SendInput, it waits for an active lifecycle operation on the owner.
// The lock covers only provider resolution because child steering can block.
func (m *Manager) SendChildInput(rootAgentID, childKey string, input ChildInput) (ChildInputResult, error) {
	p, err := m.providerAfterLifecycle(rootAgentID)
	if err != nil {
		return ChildInputResult{StartsTurn: true}, err
	}
	steerer, ok := p.(ChildSteerer)
	if !ok {
		return ChildInputResult{StartsTurn: true}, ErrChildOperationUnsupported
	}
	result, err := steerer.SendChildInput(childKey, input)
	if errors.Is(err, ErrAgentBusy) {
		return ChildInputResult{StartsTurn: true}, &AgentBusyError{Err: err, ActiveTurnSteerable: steerer.ActiveChildTurnState(childKey).Steerable}
	}
	return result, err
}

func (m *Manager) SteerChildInput(rootAgentID, childKey string, request SteerRequest) (NativeInputReceipt, error) {
	if err := request.validate(); err != nil {
		return NativeInputReceipt{}, err
	}
	p, err := m.providerAfterLifecycle(rootAgentID)
	if err != nil {
		return NativeInputReceipt{}, err
	}
	steerer, ok := p.(ChildSteerer)
	if !ok {
		return NativeInputReceipt{}, ErrChildOperationUnsupported
	}
	receipt, err := steerer.SteerChildInput(childKey, request)
	if err == nil {
		receipt, err = validateSteerReceipt(steerer.ChildSteerPolicy().RowAtEcho, receipt)
	}
	return receipt, err
}

// ChildSteerPolicy reads the owner's declarations for its child queues.
func (m *Manager) ChildSteerPolicy(ownerAgentID string) SteerPolicy {
	m.mu.RLock()
	provider := m.agents[ownerAgentID].providerOrNil()
	m.mu.RUnlock()
	if steerer, ok := provider.(ChildSteerer); ok {
		return steerer.ChildSteerPolicy()
	}
	return SteerPolicy{}
}

// InterruptChild aborts a subagent's current turn inside the owner process.
// Input and interrupt capabilities stay separate because Codex Multi-Agent V2
// permits direct interruption but rejects direct input.
func (m *Manager) InterruptChild(rootAgentID, childKey string, stop StopContext) error {
	m.mu.RLock()
	entry, ok := m.agents[rootAgentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrAgentNotFound, rootAgentID)
	}
	interrupter, ok := p.(ChildInterrupter)
	if !ok {
		return ErrChildOperationUnsupported
	}
	return interrupter.InterruptChild(childKey, stop)
}

// SupportedGoalActions reports the session-goal actions the RUNNING agent can
// perform, by type-asserting it to GoalCapable.
//
// An agent that is not running answers with nothing, and so does a provider
// that reports its goal without being able to change it (Oh My Pi). The browser
// disables every control it does not find here, so "nothing" is the safe answer
// in both cases -- and it is why this is read from the live process rather than
// a per-provider table: goal support is version-dependent (Claude Code shipped
// /goal in 2.1.139, ZCode in 3.10.2), so a table would offer a button that does
// nothing against an older CLI.
//
// Same shape as the AgentInfo.accepts_messages decision, which reads the
// provider capability that owns direct child input.
// It reads the agent map DIRECTLY rather than through providerAfterLifecycle,
// and that is deliberate: StartAgent publishes the capabilities while a
// lifecycle caller holds LockAgent, and the ExitHandler broadcasts them while
// RestartAgent waits on it. The lifecycle lock is not reentrant, so taking it
// here deadlocks both paths. A capability read is safe on a stale entry -- the
// worst answer is one extra broadcast that names what the old process could do.
func (m *Manager) SupportedGoalActions(agentID string) []GoalAction {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	exiting := entry != nil && entry.exiting
	m.mu.RUnlock()
	// An EXITING process can do nothing, and the exit handler is exactly when
	// this is asked: onExit runs before the map entry is deleted, so a bare
	// lookup still finds the dying process and answers with its full action
	// list. The broadcast that exists to settle the controls would then ship
	// live Pause and Clear for a process that is gone.
	if !ok || exiting {
		return nil
	}
	capable, ok := p.(GoalCapable)
	if !ok {
		return nil
	}
	return capable.SupportedGoalActions()
}

// UpdateGoal performs one session-goal action on the running agent. A non-empty
// result is user-message text that the caller must enqueue before it takes effect.
//
// It refuses an action the agent does not list in SupportedGoalActions, so a
// browser acting on a stale capability list gets a refusal instead of a call
// the provider silently ignores. That check lives here, beside the dispatch,
// rather than in the service: the two answers must come from the same agent
// instance, and a service-side check would read the capability through a second
// lookup that could resolve a different process.
func (m *Manager) UpdateGoal(agentID string, action GoalAction, objective string) (string, error) {
	// providerAfterLifecycle, like every other command dispatch here: the map
	// read must happen AFTER a restart finishes, or it hands back the process
	// that restart is destroying. A bare read can also miss the window between
	// stopAndWait clearing the old entry and StartAgent registering the new
	// one, and answer ErrAgentNotFound for an agent the user can see running.
	//
	// The two capability queries beside this one must NOT take that lock. Read
	// their comment: both run from callers that already hold it.
	p, err := m.providerAfterLifecycle(agentID)
	if err != nil {
		return "", err
	}
	writer, ok := p.(GoalWriter)
	if !ok {
		return "", ErrGoalControlUnsupported
	}
	if !slices.Contains(writer.SupportedGoalActions(), action) {
		return "", ErrGoalControlUnsupported
	}
	outcome, err := writer.PerformGoalAction(action, objective)
	return outcome.QueuedInput, err
}

// ApproveAutoReviewDenial asks the agent's running provider to record the user's
// approval of one denied automatic review, as AutoReviewDenialApprover states. A
// provider without that capability answers ErrAutoReviewApprovalUnsupported.
func (m *Manager) ApproveAutoReviewDenial(agentID string, entries []json.RawMessage, reviewID string) error {
	// providerAfterLifecycle for the reason UpdateGoal states: a bare read during a
	// restart hands back the process that the restart is destroying.
	p, err := m.providerAfterLifecycle(agentID)
	if err != nil {
		return err
	}
	approver, ok := p.(AutoReviewDenialApprover)
	if !ok {
		return ErrAutoReviewApprovalUnsupported
	}
	return approver.ApproveAutoReviewDenial(entries, reviewID)
}

// RetryTurn stops the running turn and sends its input again on another model.
//
// It returns when the provider accepts the retry. A separate goroutine changes history and resends the input.
// Each phase reports its failure in the transcript. The RPC caller waits for validation only.
//
// BeginTurnRetry runs under the lifecycle lock, so the offer check addresses one
// provider instance. Replace submits the history change under that lock.
// Start confirms the change after the lock releases, so context clear remains available during a delayed reply.
func (m *Manager) RetryTurn(agentID, turnID, model string, complete func()) error {
	entry, release := m.lockRegistration(agentID)
	p := entry.providerOrNil()
	if p == nil {
		release()
		return fmt.Errorf("%w: %s", ErrAgentNotFound, agentID)
	}
	retrier, ok := p.(TurnRetrier)
	if !ok {
		release()
		return ErrTurnRetryUnavailable
	}
	retry, err := retrier.BeginTurnRetry(turnID, model)
	release()
	if err != nil {
		return err
	}
	// One critical section across the closed check and the Add: a StopAll
	// that sets closed cannot run between them, so no retry is counted after
	// StopAll's join started, and none that StopAll must join is missed.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		retry.Abandon(ErrManagerClosed)
		return ErrManagerClosed
	}
	m.turnRetries.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.turnRetries.Done()
		if complete != nil {
			defer complete()
		}
		m.runTurnRetry(agentID, entry, retry)
	}()
	return nil
}

// runTurnRetry runs the phases of one accepted turn retry.
//
// The registration pointer identifies the provider instance that accepted the
// retry. A provider value cannot do that, because a provider type need not be
// comparable. A restart or a stop between the acceptance and this goroutine
// replaces or retires the registration, and the retry then ends without a
// request.
func (m *Manager) runTurnRetry(agentID string, accepted *agentRegistration, retry TurnRetry) {
	entry, release := m.lockRegistration(agentID)
	m.mu.RLock()
	current := entry == accepted && !entry.exiting
	m.mu.RUnlock()
	if !current {
		release()
		retry.Abandon(fmt.Errorf("the agent %s restarted or stopped before the turn retry ran", agentID))
		return
	}
	err := retry.Replace()
	release()
	// The provider states each failure in the transcript and logs it, and a user
	// stop also ends a phase with an error. So these records are for debugging
	// only.
	if err != nil {
		slog.Debug("turn retry ended before the history change", "agent_id", agentID, "error", err)
		return
	}
	if err := retry.Start(); err != nil {
		slog.Debug("turn retry ended before its turn started", "agent_id", agentID, "error", err)
	}
}

// StopAgent stops the agent with the given agent ID.
// Returns true if the agent was found (and will eventually trigger onExit),
// false if the agent had already exited.
func (m *Manager) StopAgent(agentID string) bool {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()

	if ok {
		p.Stop()
	}
	return ok
}

// WaitForAgentExit joins the registered process and its exit callback.
// The caller closes startup admission and joins any existing startup first.
func (m *Manager) WaitForAgentExit(ctx context.Context, agentID string) error {
	m.mu.RLock()
	entry := m.agents[agentID]
	if entry == nil || entry.done == nil {
		m.mu.RUnlock()
		return nil
	}
	done := entry.done
	m.mu.RUnlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// StopAndWaitAgent stops the agent and waits for it to fully exit and be
// removed from the manager's map. This is necessary before restarting an
// agent to avoid the "agent already running" error from StartAgent.
// Returns true if the agent was found and stopped, false if it was not running.
func (m *Manager) StopAndWaitAgent(agentID string) bool {
	return m.stopAndWait(agentID, false)
}

// DiscardOutputAndStopAgent marks the agent to discard remaining output,
// then stops and waits for it to exit. Use this when restarting an agent
// (e.g. plan execution) to avoid persisting spurious error messages from
// closed streams.
func (m *Manager) DiscardOutputAndStopAgent(agentID string) bool {
	return m.stopAndWait(agentID, true)
}

func (m *Manager) stopAndWait(agentID string, discardOutput bool) bool {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	var done chan struct{}
	if ok {
		done = entry.done
	}
	m.mu.RUnlock()

	if !ok {
		return false
	}
	if done == nil {
		// Production registration creates the provider and its done channel in one critical section.
		// A missing channel prevents the wait for onExit and can let cleanup remove replacement controls.
		slog.Error("agent registration has no completion channel; restart cleanup can remove replacement controls",
			"agent_id", agentID)
	}

	if discardOutput {
		p.DiscardOutput()
	}
	p.Stop()
	_ = p.Wait()

	// p.Wait() only guarantees the process is gone, NOT that p's background exit goroutine has
	// run its cleanup. Block until that goroutine has fully finished -- past its onExit, which
	// clears the agent's pending control_requests by agent id alone. Without this wait, a caller
	// that re-registers a NEW provider for this agent id after we return (every restart does)
	// could race the old goroutine: the new process persists a control request and the old
	// goroutine's late onExit then deletes it. Waiting here makes the old process's full
	// teardown happen-before the new provider is ever registered, so it can only ever clear its
	// own (now-gone) requests. We hold no lock across the wait, so the exit goroutine -- which
	// takes m.mu for its own cleanup -- can make progress.
	if done != nil {
		<-done
	}

	// Remove the map entry and its cache eagerly so that StartAgent can proceed
	// immediately. The background goroutine's identity-checked delete already ran (we waited
	// for it above), so these deletes are typically no-ops; they also cover the rare path where
	// the agent was registered but its exit goroutine had not yet been scheduled.
	m.mu.Lock()
	if m.agents[agentID] == entry {
		delete(m.agents, agentID)
		delete(m.cachedOptionGroups, agentID)
	}
	m.mu.Unlock()

	return true
}

// ClearContext returns the new session ID or the provider's refusal or failure.
func (m *Manager) ClearContext(agentID, memoryStartText string) (string, error) {
	unlock := m.LockAgent(agentID)
	defer unlock()

	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return "", ErrAgentNotFound
	}
	return p.ClearContext(memoryStartText)
}

// UpdateSettings applies the included options to a running agent. The result
// identifies live confirmations and values that still need a restart.
func (m *Manager) UpdateSettings(agentID string, options optionmap.Map) SettingsApplyResult {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return RestartRequiredSettings(options)
	}
	return p.UpdateSettings(options)
}

// CurrentSettings returns the running provider's typed settings snapshot.
func (m *Manager) CurrentSettings(agentID string) SettingsApplyResult {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	m.mu.RUnlock()
	if !ok {
		return SettingsApplyResult{}
	}
	return p.SettingsSnapshot()
}

// NativeTurnRestartRequired asks the running provider whether its native turn
// changed launch-only state. A stopped or other provider needs no replacement.
func (m *Manager) NativeTurnRestartRequired(agentID string) bool {
	m.mu.RLock()
	entry, ok := m.agents[agentID]
	p := entry.providerOrNil()
	if ok {
		if exiting := entry != nil && entry.exiting; exiting {
			ok = false
		}
	}
	m.mu.RUnlock()
	if !ok {
		return false
	}
	restarter, ok := p.(NativeTurnRestarter)
	return ok && restarter.NativeTurnRestartRequired()
}

// HasAgent returns true while the Manager owns the agent's lifecycle slot. The
// slot stays owned through the exit callback so that callback can pause input
// before another process starts.
func (m *Manager) HasAgent(agentID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.agents[agentID]
	return ok
}

// OwnMemoryChanges counts the running agents whose own memory goes on or off at their next start,
// because the shared memory is on or off now.
func (m *Manager) OwnMemoryChanges(sharedMemory bool) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for _, entry := range m.agents {
		registration, _ := m.registry.Registration(entry.agentProvider)
		if registration.OwnMemory.StartsWithout && !entry.exiting && entry.withoutOwnMemory != sharedMemory {
			count++
		}
	}
	return count
}

// AgentReportsRunning samples one registration for status. Ordinary registrations
// remain active through cleanup. A failed resume reports its failure during cleanup.
func (m *Manager) AgentReportsRunning(agentID string) bool {
	m.mu.RLock()
	entry := m.agents[agentID]
	if entry == nil {
		m.mu.RUnlock()
		return false
	}
	exiting, decision := entry.exiting, entry.resumeOutput
	m.mu.RUnlock()
	if !exiting || decision == nil {
		return true
	}
	_, _, failure := decision.Decision()
	return failure == nil || errors.Is(failure, context.Canceled)
}

// RunningAgent returns the live provider of an agent, or nil when none runs.
//
// It takes NO lifecycle lock, so a caller that already holds LockAgent can use
// it where LockProvider would deadlock on the non-reentrant mutex. The agent
// may stop right after the read; a caller that needs it to stay must hold the
// lifecycle lock itself.
func (m *Manager) RunningAgent(agentID string) Agent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if entry := m.agents[agentID]; entry != nil {
		return entry.provider
	}
	return nil
}

// AgentAlive reports whether a LIVE process serves the agent.
//
// HasAgent answers a different question: it keeps the slot registered through
// the whole exit callback, so that the callback pauses durable input before a
// drain can restart the process. Between the process exit and the end of that
// callback the two answers differ, and the callback does several database
// writes, so the window is wide enough to lose a race. A caller that is about
// to WRITE to the provider must ask this one, or it writes to a closed pipe.
func (m *Manager) AgentAlive(agentID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.agents[agentID]
	if !ok {
		return false
	}
	return !entry.exiting
}

// RootPIDs returns the root PID of each agent whose process runs, keyed by
// agent id. An agent whose process exited, or that runs no process now, is
// absent: the OS can give an exited process's PID to a new process.
func (m *Manager) RootPIDs() map[string]int32 {
	type running struct {
		id       string
		provider Agent
	}
	m.mu.RLock()
	agents := make([]running, 0, len(m.agents))
	for id, entry := range m.agents {
		if !entry.exiting {
			agents = append(agents, running{id: id, provider: entry.provider})
		}
	}
	m.mu.RUnlock()
	// RootPID runs outside m.mu. A provider can take its own lock there, and
	// a provider that calls the manager while it holds that lock would
	// otherwise deadlock against this read.
	pids := make(map[string]int32, len(agents))
	for _, a := range agents {
		if pid := a.provider.RootPID(); pid > 0 {
			pids[a.id] = int32(pid)
		}
	}
	return pids
}

// LiveQuotaCandidate pairs an active agent's ID and provider with its
// LiveQuotaRefresher implementation.
type LiveQuotaCandidate struct {
	AgentID       string
	AgentProvider leapmuxv1.AgentProvider
	Refresher     LiveQuotaRefresher
}

// LiveQuotaCandidates returns all non-exiting agents that implement
// LiveQuotaRefresher, taking a single read-lock snapshot.
func (m *Manager) LiveQuotaCandidates() []LiveQuotaCandidate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []LiveQuotaCandidate
	for id, entry := range m.agents {
		if entry == nil || entry.exiting {
			continue
		}
		if refresher, ok := entry.provider.(LiveQuotaRefresher); ok {
			out = append(out, LiveQuotaCandidate{
				AgentID:       id,
				AgentProvider: entry.agentProvider,
				Refresher:     refresher,
			})
		}
	}
	slices.SortFunc(out, func(a, b LiveQuotaCandidate) int {
		if a.AgentID < b.AgentID {
			return -1
		}
		if a.AgentID > b.AgentID {
			return 1
		}
		return 0
	})
	return out
}

// ListAgentIDs returns the IDs of all currently tracked agents.
func (m *Manager) ListAgentIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.agents))
	for id := range m.agents {
		ids = append(ids, id)
	}
	return ids
}

// StopAll closes admission for new processes, then stops every running agent
// and joins the exit goroutine of each one, limited by timeout. It returns the
// IDs still registered at the deadline, or nil when every one finished.
//
// It must join, not merely stop: worker.Run closes the database once
// Service.Shutdown returns, and an exit goroutine still parked in its onExit --
// which clears pending control requests -- would write into it. That join is
// the fix for the shutdown log lines of the shape
// "clear pending control requests: delete rows ... sql: database is closed".
//
// Each provider stops on its own goroutine, because a provider whose Stop
// waits out a stalled writer would otherwise cost its whole timeout once per
// agent in sequence. The same fan-out shape runs in
// service.workspace_archive's archive path. No lock is held across Stop or
// the receive, because the exit goroutine takes m.mu for its own cleanup.
//
// A nil done means the entry came from PutAgentForTest, or its exit goroutine
// already finished; there is nothing to join.
func (m *Manager) StopAll(timeout time.Duration) []string {
	m.mu.Lock()
	m.closed = true
	type stoppage struct {
		id       string
		provider Agent
		done     chan struct{}
	}
	stoppages := make([]stoppage, 0, len(m.agents))
	for id, entry := range m.agents {
		stoppages = append(stoppages, stoppage{id: id, provider: entry.provider, done: entry.done})
	}
	activeProbes := make([]*catalogProbeCall, 0, len(m.activeCatalogProbes))
	for probe := range m.activeCatalogProbes {
		activeProbes = append(activeProbes, probe)
		delete(m.activeCatalogProbes, probe)
	}
	clear(m.catalogProbes)
	sideQuestionCancels := make([]context.CancelFunc, 0, len(m.sideQuestionProbes))
	for _, state := range m.sideQuestionProbes {
		if state.cancel != nil {
			sideQuestionCancels = append(sideQuestionCancels, state.cancel)
			state.cancel = nil
		}
	}
	m.mu.Unlock()

	for _, probe := range activeProbes {
		probe.closedByStopAll.Store(true)
		probe.cancel()
	}
	for _, cancel := range sideQuestionCancels {
		cancel()
	}

	var drain drain.Counter
	drain.Add()
	go func() {
		defer drain.Done()
		m.catalogProbeWG.Wait()
	}()
	for _, s := range stoppages {
		drain.Add()
		go func(s stoppage) {
			defer drain.Done()
			s.provider.Stop()
			if s.done != nil {
				<-s.done
			}
		}(s)
	}
	// Join the accepted turn retries through the same counter, so one budget
	// covers both waits: a retry parked in Replace is a goroutine whose writes
	// must land before the database closes, exactly like an exit handler.
	drain.Add()
	go func() {
		defer drain.Done()
		m.turnRetries.Wait()
	}()

	if drain.Wait(timeout, "") {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.agents))
	for id := range m.agents {
		ids = append(ids, id)
	}
	return ids
}

// ExitHandler is called when an agent process exits.
// ProcessExit keeps the agent, the provider Wait error, and its original output.
// Stopped is true when the exit was driven by an explicit Stop (a user
// interrupt, a relaunch, or a shutdown) rather than a crash. The
// background-task registry uses stopped to label rows 'stopped' vs
// 'interrupted'.
//
// Err is nil after a clean exit. A non-zero exit status is an *exec.ExitError
// inside err, which a provider's Wait can join with other errors, so read it
// with errors.As, never with a type assertion.
//
// The Manager keeps the exiting provider registered until this handler returns.
// This lets the handler pause durable input before the slot permits a restart.
//
// A handler must NEVER acquire the agent's lifecycle lock, directly or through
// a Manager method that takes it (SendInput, SendChildInput, RestartAgent,
// StopAndWaitAgent). It runs on the exit goroutine, and a lifecycle caller is
// normally waiting for that goroutine to finish while it holds that very lock,
// so an acquire here deadlocks the agent for the life of the process. Do the
// work that needs the lock AFTER the lifecycle call returns, the way the
// plan-execution path does.
type ExitHandler func(ProcessExit)

// ProcessExit retains the output services of the physical process that ended.
// A replacement may already have published a different sink for the same agent ID.
type ProcessExit struct {
	ResumeOutput *ResumeOutput
	AgentID      string
	Err          error
	Stopped      bool
	Output       OutputEffectServices
}

// GatewayViewerBinding samples the viewer without holding the manager
// mutex. A replacement cannot inherit the sampled connection.
func (m *Manager) GatewayViewerBinding(id string) (GatewayBinding, string, bool) {
	target, err := m.CaptureStopTarget(id)
	if err != nil {
		return GatewayBinding{}, "", false
	}
	viewer, ok := target.entry.provider.(GatewayViewer)
	if !ok {
		return GatewayBinding{}, "", false
	}
	binding, ok := viewer.GatewayBinding()
	if !ok || !target.IsCurrent() {
		return GatewayBinding{}, "", false
	}
	return binding, target.InstanceID(), true
}
