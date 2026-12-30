// Package worker provides an exported entry point for running the
// LeapMux worker as a library (e.g. from the solo/dev binary).
package worker

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/devtools"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/logging"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/bootstrap"
	"github.com/leapmux/leapmux/internal/worker/browser"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/internal/worker/wakelock"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/clockjump"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/validate"
	"github.com/leapmux/leapmux/worker/busywork"
)

const busyWorkInspectDrainTimeout = 5 * time.Second

// RunConfig holds configuration for running the worker as a library.
type RunConfig struct {
	WorkerControl       lifecycle.WorkerControl
	OnLifecycleVerifier func(lifecycle.WorkerLifecycleVerifier)
	HubURL              string // Hub server URL: http[s]://host:port, unix:<socket-path>, or npipe:<name>
	// HubEndpoint, when non-nil, replaces HubURL. A caller that registered this
	// worker passes the endpoint it registered through, so it and its spawned
	// agents share transport configuration and the h2c verdict. Unary calls
	// reuse its connection pools; the Worker stream uses its WebSocket lane.
	HubEndpoint *hubtransport.Endpoint

	// Directory is the held, ownership-validated lease of the worker's
	// data directory. Run takes ownership of it: it validates the lease
	// before anything opens, derives every storage path from
	// Directory.Path(), and releases it after the database closes on
	// every return path.
	Directory            *lifecycle.DirectoryLease
	AuthToken            string                      // Pre-provisioned auth token Run connects with
	HubAuthorityID       string                      // Durable authority returned at registration
	CompositeKey         *noiseutil.CompositeKeypair // Worker's composite keypair for E2EE channels
	WorkerID             string                      // Worker ID (from registration)
	Name                 string                      // Worker display name (from LEAPMUX_WORKER_NAME, defaults to hostname)
	DBMaxConns           int                         // Maximum number of open database connections (0 = default)
	DBCacheSize          int                         // SQLite page cache size (positive = pages, negative = KiB; 0 = default)
	DBMmapSize           int                         // SQLite memory-mapped I/O size in bytes (0 = disabled)
	MaxIncompleteChunked int                         // Maximum in-flight chunked sequences per channel (0 = 4 default)
	MaxMessageSize       int                         // Maximum application payload size in bytes (0 = 16 MiB default)
	AgentStartupTimeout  time.Duration               // Timeout for agent startup handshake (0 = 5m default)
	APITimeout           time.Duration               // Timeout for JSON-RPC requests (0 = 10s default)
	// AgentStartupConcurrency caps how many agent processes may be inside their
	// startup handshake at once (0 = 4, or the CPU core count when that is
	// lower). It does not limit how many agents run.
	AgentStartupConcurrency int
	EncryptionMode          leapmuxv1.EncryptionMode // Supported encryption mode for the Worker hello and channel handshakes.
	UseLoginShell           bool                     // Wrap claude invocation in user's login shell
	// SshEnabled enables Worker-hosted SshHostService supervision.
	SshEnabled bool
	// RefuseWorkerCalls refuses the calls of the agents and terminals that run on
	// the owner's other Workers (accept_worker_calls: false). It is the value at the
	// start; see OnWorkerCallsHandler.
	RefuseWorkerCalls bool
	// SshAuthBroker, when non-nil, supplies Desktop interactive SSH sign-in
	// grants, local askpass IPC, conditional HostAgentProxy, and session/OS
	// keyring credentials. Nil on headless/remote Workers.
	SshAuthBroker sshworker.InteractiveAuthBroker
	// Browser holds the browser flags. Start from browser.DefaultSettings:
	// the zero value disables browser tabs.
	Browser browser.Settings
	// ModelCatalog decides whether and from where the Worker downloads the model
	// catalog.
	ModelCatalog modelcatalog.Settings
	// HubBridgeDial, when non-nil, dials the Hub's non-IPC bridge listener for
	// SSH bridge proxying (used by Solo mode so local Workers never tunnel SSH
	// over peer.IsLocalIPC == true).
	HubBridgeDial func(context.Context) (net.Conn, error)
	// DirectHubURL, when non-nil, supplies the HTTP(S) Hub URL that remote SSH
	// Workers use in SSH_TRANSPORT_MODE_DIRECT. When nil, defaults to the
	// configured Hub endpoint URL when it parses as http or https with a host.
	DirectHubURL func(context.Context) string
	// ControlCLI is the absolute path of the program that serves
	// `leapmux control` for this worker. Every process that the worker spawns
	// with remote control receives a link to it in LEAPMUX_CONTROL_CLI, and the
	// directory of the link first on PATH. Pass the executable of this process
	// only when it serves the CLI; "" gives the spawns neither. See
	// bootstrap.Params.ControlCLI.
	ControlCLI string
	// RegisteredBy seeds the worker's owner, which restricts every machine-scoped
	// RPC family (tunnels, file, git, sysinfo) -- see service.ownerOnlyRegistrar. It is a
	// DB-sourced seed for the in-process launchers (solo reads it from
	// workers.registered_by); the Hub's connect-time WorkerIdentity overrides it, and
	// is the authority. Leave it empty and the Hub still establishes it.
	RegisteredBy string
	// Drained, when non-nil, is called once the shutdown that NEEDS A LIVE HUB
	// has finished -- the goodbye broadcast and the outbound flush -- and before
	// the purely local teardown (connect loop, database, wake locks) that
	// follows it.
	//
	// It exists for the in-process launchers, which stop the Hub themselves: the
	// only signal they had was the whole of Run returning, so they either
	// stopped the Hub while the goodbye was still in flight or padded a
	// wall-clock guess over work the Hub has no reason to outlive. Called at
	// most once, on the shutdown path only; a Run that fails before shutdown
	// never calls it, so callers must not treat it as a required signal.
	Drained func()
	// OnDeregister, when non-nil, is called when the Hub tells this worker to
	// stop for good: a deregistration notification on the stream, or a Connect
	// refusal that says the worker was deleted. The Hub-directed path calls it
	// before requesting drain. Cancellation can begin draining concurrently;
	// Run still joins the callback before closing storage.
	// Run drains, calls Drained, and returns callback or cleanup failures.
	OnDeregister func() error
	// OnBusyWorkInspector, when non-nil, receives a shutdown-safe inspector for
	// the wired Worker service before OnReady runs. In-process launchers use it
	// to check whether quitting or switching mode would stop local work.
	OnBusyWorkInspector func(busywork.Inspector)
	// OnWorkerCallsHandler, when non-nil, receives a callback before OnReady runs.
	// The callback replaces RefuseWorkerCalls while the Worker runs, and a refusal
	// also ends the channels that the other Workers hold open. The callback does not
	// wait for the Hub. A call after Run returned finds no channel to end.
	OnWorkerCallsHandler func(func(refuse bool))
	// SetupAccount optionally overrides OS account discovery for developer tools
	// (used by tests to isolate startup refresh from the real host $HOME).
	SetupAccount func(context.Context) (devtools.Account, error)
	// OnReady, when non-nil, runs after local database initialization
	// and runtime wiring complete: the point at which the worker is
	// locally ready whatever its Hub connection is doing. It runs at
	// most once, and never on a startup that fails before it.
	OnReady func()
	// ShutdownDeadline ends every wait of the shutdown; see
	// lifecycle.ShutdownDrainTimeout. Run starts it when ctx ends. A combined
	// instance passes the one it shares with its Hub; the combined shutdown
	// starts it before it cancels ctx. Nil makes Run create its own.
	//
	// A shutdown that the Hub starts by deregistering this worker does not
	// start it: no service manager counts down to SIGKILL then. A cancelled
	// ctx starts it, also during that shutdown, and its waits then end at
	// the deadline.
	ShutdownDeadline *drain.Deadline
	// OnConnectionState, when non-nil, reports the Hub connection's
	// transitions: the accepted Hub identity once the first stream is
	// admitted, and each later disconnection. A worker whose Hub is
	// unavailable becomes locally ready and reports reconnecting through
	// this hook, so a launcher can distinguish "registered and ready"
	// from "registered and connected".
	OnConnectionState func(state ConnectionState)
	// ReconnectWake lets a launcher skip a pending Hub retry delay. Signals
	// sent during a dial or live stream do not carry to the next wait.
	ReconnectWake <-chan struct{}
	// OnDisplayNameHandler, when non-nil, receives a bound callback once the
	// Worker service is ready so the launcher's control endpoint (/v1/reconnect)
	// can persist and apply an updated display name atomically while the Worker
	// is running. Passed nil during shutdown before the database closes.
	OnDisplayNameHandler func(fn func(context.Context, string) error)
}

// ConnectionState is one Hub-connection transition a launcher observes.
type ConnectionState struct {
	// Connected is true when the Hub accepted this worker's identity.
	Connected bool
	// HubURL is the endpoint the transition concerns.
	HubURL string
	// Err states the disconnection's cause when Connected is false.
	Err error
}

type runCleanup struct {
	configureService func(*service.Service)
	setupAccount     func(context.Context) (devtools.Account, error)
	inspectGate      *drain.Gate
	closeDatabase    func(*sql.DB) error
	closeDirectory   func(*lifecycle.DirectoryLease) error
}

// Run starts the worker and blocks until ctx is cancelled, the Hub stops this
// worker for good, or a local failure ends it, such as a database that does not
// open. The Hub stops a worker by deregistering it, reporting it deleted, or
// refusing its keys. A nil return with ctx still live means that the Hub deleted
// or deregistered the worker. A refusal of the keys returns an error that wraps
// hub.ErrKeysRefused.
//
// Run can return while ctx is still live, so nothing it starts depends on ctx to
// end. Wiring.Shutdown stops and waits for every loop that reads the database
// before Run closes it: the reconciler, the resume sweep and the periodic loops.
// Each of those waits ends at the shutdown deadline at the latest (see
// RunConfig.ShutdownDeadline), so the database close starts in time.
// Run also waits for its own goroutine that watches ctx. Everything else is only
// cancelled, and ends shortly after Run returns: the delegation janitor, the
// clock-jump detector and the goroutines of the Hub connection.
//
// It requires a keypair with a complete key set, an auth token, a Worker id and
// an encryption mode. The Hub pins the keys a Worker registers with and refuses
// a hello that presents others, so a Worker with no usable keypair could never
// connect. An empty token or Worker id, and an unspecified encryption mode, are
// refused for ever. So Run states all four as errors instead of starting a
// process that cannot work. Its three callers always pass them:
// solo.bringUpLocalWorker (which solo, dev, and the desktop app in Solo mode
// reach), worker.StartManaged (which the desktop app in Distributed mode
// reaches), and the `leapmux worker` command.
func Run(ctx context.Context, cfg RunConfig) error {
	return run(ctx, cfg, runCleanup{closeDatabase: (*sql.DB).Close, closeDirectory: (*lifecycle.DirectoryLease).Close})
}

func run(ctx context.Context, cfg RunConfig, cleanup runCleanup) (result error) {
	// The lease is required, held for the worker component, and not
	// already released: every storage path below derives from it, and
	// its lock is what makes this process the directory's only worker.
	if cfg.Directory == nil {
		return errors.New("worker: RunConfig.Directory is required: Run owns the worker data directory's lease")
	}
	// Every supplied lease transfers at entry. The database's later close
	// defer runs first, so even rejection keeps the ownership contract.
	defer func() {
		if err := cleanup.closeDirectory(cfg.Directory); err != nil {
			result = errors.Join(result, fmt.Errorf("close worker data directory %s: %w", cfg.Directory.Path(), err))
		}
	}()
	if cfg.Directory.Mode() != lifecycle.RoleWorker {
		return fmt.Errorf("worker: RunConfig.Directory must hold the worker component's lease, not %s", cfg.Directory.Mode())
	}
	if cfg.Directory.Closed() {
		return errors.New("worker: RunConfig.Directory is a closed lease: acquire a fresh one for this run")
	}
	dataDir := cfg.Directory.Path()

	// workerkeys.Of refuses a nil keypair too. Checking here, before anything
	// opens, also keeps bootstrap.Wire from panicking on a keypair it cannot
	// describe, on a goroutine that solo does not recover.
	publicKeys, err := workerkeys.Of(cfg.CompositeKey)
	if err != nil {
		return fmt.Errorf("worker: RunConfig.CompositeKey must hold a complete key set, because the Hub pins the keys a Worker registers with: %w", err)
	}
	if cfg.AuthToken == "" {
		return errors.New("worker: RunConfig.AuthToken is required: the Hub refuses a Worker with no auth token")
	}
	if cfg.WorkerID == "" {
		return errors.New("worker: RunConfig.WorkerID is required: the channel handshake hashes the Worker id")
	}
	if _, err := noiseutil.ProtocolNameForMode(cfg.EncryptionMode); err != nil {
		return fmt.Errorf("worker: invalid RunConfig.EncryptionMode: %w", err)
	}
	publicKeyBundle, err := workerkeys.Encode(publicKeys)
	if err != nil {
		return fmt.Errorf("worker: encode the public key bundle: %w", err)
	}
	if err := channelwire.ValidateConfiguredMaxMessageSize(cfg.MaxMessageSize); err != nil {
		return fmt.Errorf("worker: validate runtime configuration: %w", err)
	}

	// Report the periods in which this process did not run. A standalone Worker
	// suspends with its laptop exactly as the desktop app does, and wakes into
	// closed streams and a Hub that already dropped its registration; without
	// this each of those reads as its own failure. Process-wide and idempotent,
	// so a solo process that also runs a Hub reports each pause once. Its context
	// ends with Run, which can return while ctx is live.
	clockCtx, cancelClock := context.WithCancel(ctx)
	defer cancelClock()
	clockjump.StartLoop(clockCtx)

	// Open the Worker-local database for persistent state.
	dbPath := filepath.Join(dataDir, "worker.db")
	sqlDB, err := workerdb.Open(dbPath, sqlitedb.Config{
		MaxConns:  cfg.DBMaxConns,
		CacheSize: cfg.DBCacheSize,
		MmapSize:  cfg.DBMmapSize,
	})
	if err != nil {
		return fmt.Errorf("open worker db: %w", err)
	}
	defer func() {
		if closeErr := cleanup.closeDatabase(sqlDB); closeErr != nil {
			result = errors.Join(result, fmt.Errorf("close worker database %s: %w", dbPath, closeErr))
		}
	}()

	if err := workerdb.Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate worker db: %w", err)
	}

	// One endpoint supplies transport configuration and the h2c verdict for
	// the whole process. Unary calls share its connection pools, while the
	// Worker stream uses its WebSocket lane.
	hubEndpoint := cfg.HubEndpoint
	if hubEndpoint == nil {
		hubEndpoint, err = hubtransport.New(cfg.HubURL)
		if err != nil {
			return fmt.Errorf("hub URL %q: %w", cfg.HubURL, err)
		}
	}
	if err := logging.InfoAlways(ctx, "worker initialized",
		"worker_id", cfg.WorkerID,
		"hub", hubEndpoint.URL(),
		"public_key_hex", hex.EncodeToString(publicKeyBundle),
		"key_sha256", noiseutil.KeyFingerprint(publicKeyBundle),
		"encryption_mode", cfg.EncryptionMode,
	); err != nil {
		return fmt.Errorf("write Worker key comparison record: %w", err)
	}
	client := hub.New(hubEndpoint, hub.WithReconnectSignal(cfg.ReconnectWake))
	// wiring is nil on every return before Wire succeeds, and WaitHandlers
	// tolerates nil. The closure is required: `defer wiring.WaitHandlers()`
	// captures its receiver here, while it is still nil, and so would skip the
	// join on every path. Deferred ABOVE client.Stop, so the LIFO unwind closes
	// the channels first, which ends the streaming handlers, then joins them,
	// and closes the database last:
	//   client.Stop -> WaitHandlers -> sqlDB.Close.
	var wiring *bootstrap.Wiring
	defer func() { wiring.WaitHandlers() }()
	defer client.Stop()

	homeDir, _ := os.UserHomeDir()

	wakeLockTracker := wakelock.NewActivityTracker(quartz.NewReal())
	defer wakeLockTracker.Close()

	hostname, _ := os.Hostname()
	workerName, err := resolveWorkerDisplayName(ctx, sqlDB, cfg.Name, os.Getenv("LEAPMUX_WORKER_NAME"), hostname)
	if err != nil {
		return err
	}
	appearance, err := workerdb.EnsureAppearance(ctx, sqlDB, runtime.GOOS)
	if err != nil {
		return err
	}

	shutdownDeadline := cfg.ShutdownDeadline
	if shutdownDeadline == nil {
		shutdownDeadline = drain.NewDeadline(quartz.NewReal(), lifecycle.ShutdownDrainTimeout)
	}

	// wireCtx limits what Wire starts: the delegation janitor, the cross-worker
	// client and the background loops, which runShutdown stops first. It ends with
	// ctx, and Run also ends it after its teardown, because Run can return while
	// ctx is live, when the Hub stops this worker for good. Deferred before
	// runShutdown, so it ends after the drain.
	wireCtx, cancelWire := context.WithCancel(ctx)
	defer cancelWire()

	setupAccount := cfg.SetupAccount
	if setupAccount == nil {
		setupAccount = cleanup.setupAccount
	}
	wiring = bootstrap.Wire(bootstrap.Params{
		WorkerControl:        cfg.WorkerControl,
		Ctx:                  wireCtx,
		Client:               client,
		DB:                   sqlDB,
		CompositeKey:         cfg.CompositeKey,
		EncryptionMode:       cfg.EncryptionMode,
		MaxIncompleteChunked: cfg.MaxIncompleteChunked,
		MaxMessageSize:       cfg.MaxMessageSize,
		WorkerID:             cfg.WorkerID,
		Name:                 workerName,
		Icon:                 appearance.Icon,
		Color:                appearance.Color,
		HomeDir:              homeDir,
		DataDir:              dataDir,
		ControlCLI:           cfg.ControlCLI,
		AuthToken:            cfg.AuthToken,
		HubAuthorityID:       cfg.HubAuthorityID,
		SeedRegisteredBy:     cfg.RegisteredBy,
		SetupAccount:         setupAccount,
		AgentStartupTimeout:  cfg.AgentStartupTimeout,
		APITimeout:           cfg.APITimeout,
		// 0 (the default) lets the worker resolve the concurrency from this
		// machine's core count.
		AgentStartupConcurrency: cfg.AgentStartupConcurrency,
		UseLoginShell:           cfg.UseLoginShell,
		SshEnabled:              cfg.SshEnabled,
		RefuseWorkerCalls:       cfg.RefuseWorkerCalls,
		SshAuthBroker:           cfg.SshAuthBroker,
		Browser:                 cfg.Browser,
		ModelCatalog:            cfg.ModelCatalog,
		HubBridgeDial:           cfg.HubBridgeDial,
		DirectHubURL:            cfg.DirectHubURL,
		WakeLock:                wakeLockTracker,
		ShutdownDeadline:        shutdownDeadline,
	})

	if cleanup.configureService != nil {
		cleanup.configureService(wiring.Service)
	}

	// Track external busy-work inspections so shutdown closes and drains them
	// before wiring.Shutdown and before the deferred database close run.
	inspectCtx, cancelInspect := context.WithCancel(context.WithoutCancel(ctx))
	inspectGate := cleanup.inspectGate
	if inspectGate == nil {
		inspectGate = new(drain.Gate)
	}
	var stopInspectOnce sync.Once
	stopInspect := func() {
		stopInspectOnce.Do(func() {
			inspectGate.Close(cancelInspect)
			inspectGate.Drain(
				shutdownDeadline.Cap(busyWorkInspectDrainTimeout),
				"worker busy-work inspection did not finish before shutdown",
			)
		})
	}
	defer stopInspect()

	if cfg.OnLifecycleVerifier != nil && (cfg.WorkerControl.LaunchKind == leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_DESKTOP || cfg.WorkerControl.LaunchKind == leapmuxv1.WorkerLaunchKind_WORKER_LAUNCH_KIND_SSH) {
		cfg.OnLifecycleVerifier(func(reqCtx context.Context, reviewID, stageID string, action leapmuxv1.WorkerLifecycleAction, admit func() error) (string, error) {
			release, ok := inspectGate.Begin(nil)
			if !ok {
				return "", lifecycle.ErrInstanceStopping
			}
			defer release()
			linked, cancel := ctxutil.WithLinkedCancel(inspectCtx, reqCtx)
			defer cancel()
			return wiring.Service.AdmitWorkerLifecycle(linked, reviewID, stageID, action, admit)
		})
		defer cfg.OnLifecycleVerifier(nil)
	}

	if cfg.OnBusyWorkInspector != nil {
		cfg.OnBusyWorkInspector(func(reqCtx context.Context) busywork.Snapshot {
			release, ok := inspectGate.Begin(nil)
			if !ok {
				return busywork.Snapshot{}
			}
			defer release()
			linkedCtx, cancelLinked := ctxutil.WithLinkedCancel(inspectCtx, reqCtx)
			defer cancelLinked()
			return wiring.Service.InspectBusyWork(linkedCtx)
		})
	}

	if cfg.OnWorkerCallsHandler != nil {
		cfg.OnWorkerCallsHandler(wiring.Service.Channels.SetRefuseRelays)
	}

	if cfg.OnDisplayNameHandler != nil {
		cfg.OnDisplayNameHandler(func(reqCtx context.Context, name string) error {
			release, ok := inspectGate.Begin(nil)
			if !ok {
				return lifecycle.ErrInstanceStopping
			}
			defer release()
			linkedCtx, cancelLinked := ctxutil.WithLinkedCancel(inspectCtx, reqCtx)
			defer cancelLinked()
			_, err := wiring.Service.RenameDisplayName(linkedCtx, name)
			return err
		})
		defer cfg.OnDisplayNameHandler(nil)
	}

	// Local readiness: the database is open, migrated, and wired. A
	// registered worker with an unavailable Hub is ready HERE, and its
	// connection state says reconnecting -- local readiness and Hub
	// connectivity are separate facts and both hooks report them.
	if cfg.OnReady != nil {
		cfg.OnReady()
	}

	// runShutdown drains service state. It must run BEFORE the bidi
	// stream is torn down, not merely before client.Stop(): Client.Connect
	// unregisters every watcher via channelMgr.CloseAll() as it unwinds,
	// so a Shutdown deferred behind ConnectWithReconnect broadcasts the
	// "[Worker disconnected - Press Enter to restart or Ctrl+D to close]" notice to an empty
	// registry and only reaches the database. The sync.Once lets all exit paths
	// (ctx, a deregistration, the deferred fallback) converge on one invocation.
	var shutdownOnce sync.Once
	runShutdown := func() {
		shutdownOnce.Do(func() {
			slog.Info("draining worker state for graceful shutdown")
			stopInspect()
			wiring.Shutdown()
			slog.Info("worker state drained")
		})
	}
	defer runShutdown()

	// Detach the connect loop from ctx so cancellation reaches it only
	// after runShutdown has finished. Watching ctx directly here instead
	// would race: the loop and this goroutine would both observe the
	// cancellation, and CloseAll could win.
	runCtx, cancelRun := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRun()

	// stopGracefully is the one shutdown order of a worker that was told to
	// stop. Cancelling runCtx BEFORE announcing Drained ensures
	// ConnectWithReconnect already observes a cancelled context if a launcher
	// stops the Hub and closes the stream as soon as Drained fires (so
	// receiveEndError classifies the close as a worker stop rather than a Hub
	// disconnect error). Announcing Drained immediately after cancelRun still
	// lets the launcher stop the Hub before ConnectWithReconnect unwinds and
	// the database closes.
	var stopOnce sync.Once
	stopGracefully := func() {
		stopOnce.Do(func() {
			runShutdown()
			cancelRun()
			if cfg.Drained != nil {
				cfg.Drained()
			}
		})
	}

	var deregisterErr error
	client.OnDeregister = func() {
		if cfg.OnDeregister != nil {
			if err := cfg.OnDeregister(); err != nil {
				deregisterErr = errors.Join(deregisterErr, err)
			}
		}
		stopGracefully()
	}

	// The goroutine that waits for ctx also ends when Run returns, and Run
	// waits for it. Run can return while ctx is live (the Hub stopped this
	// worker for good), and a goroutine still waiting then would hold the
	// whole wiring until the caller's context ends, and would call Drained
	// after Run had already torn down what Drained reports on.
	runReturned := make(chan struct{})
	var watcher sync.WaitGroup
	watcher.Go(func() {
		select {
		case <-ctx.Done():
			// The shutdown begins here. If a deregistration began it earlier,
			// its waits from now on end at the deadline too.
			shutdownDeadline.Start()
			stopGracefully()
		case <-runReturned:
		}
	})
	defer func() {
		close(runReturned)
		watcher.Wait()
	}()

	// The connection transitions reach the launcher before the stream
	// loop takes over. The Automations start runs only while the Worker is
	// connected.
	client.OnConnectionState = func(connected bool, err error) {
		wiring.Service.NoteHubConnection(connected)
		if cfg.OnConnectionState != nil {
			cfg.OnConnectionState(ConnectionState{Connected: connected, HubURL: hubEndpoint.URL(), Err: err})
		}
	}
	connectionErr := client.ConnectWithReconnect(runCtx, cfg.AuthToken)
	if deregisterErr != nil {
		return errors.Join(connectionErr, deregisterErr)
	}
	return connectionErr
}

// resolveWorkerDisplayName picks the Worker's startup display name with
// persisted worker.db names taking precedence over startup config, env, and
// hostname so UI/CLI renames and `register --name` survive restarts.
func resolveWorkerDisplayName(ctx context.Context, sqlDB *sql.DB, cfgName, envName, hostname string) (string, error) {
	if name, err := workerdbqueries.New(sqlDB).GetWorkerDisplayName(ctx); err == nil {
		if cleaned := validate.CleanName(name); cleaned != "" {
			return cleaned, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read worker display name: %w", err)
	}
	switch {
	case cfgName != "":
		return cfgName, nil
	case envName != "":
		return envName, nil
	default:
		return hostname, nil
	}
}
