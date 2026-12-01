// Package hub provides a reusable Hub server that can be embedded
// in other binaries (e.g. the solo/dev all-in-one binary).
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/bootstrap"
	"github.com/leapmux/leapmux/internal/hub/captcha"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/cleanup"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hub/frontend"
	"github.com/leapmux/leapmux/internal/hub/httpsec"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/listenset"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/notifier"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/ratelimit"
	"github.com/leapmux/leapmux/internal/hub/requestsource"
	"github.com/leapmux/leapmux/internal/hub/revocationwatcher"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/settingsregistry"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/storeopen"
	"github.com/leapmux/leapmux/internal/hub/usernames"
	hubwebauthn "github.com/leapmux/leapmux/internal/hub/webauthn"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/metrics"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/memlimit"
	"github.com/leapmux/leapmux/internal/util/periodic"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/sshworker"
	"github.com/leapmux/leapmux/util/clockjump"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/errwrap"
	"github.com/leapmux/leapmux/util/version"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// loadOrInitKeystore loads the Hub's encryption key ring, or generates a fresh
// key ring only when the target database contains no existing encrypted data.
// Refusing to auto-generate a key file against an existing database prevents a
// missing encryption.key from silently creating a mismatched key file on disk.
func loadOrInitKeystore(ctx context.Context, cfg *config.Config) (*keystore.Keystore, error) {
	keyPath := cfg.EncryptionKeyFilePath()
	_, err := keystore.LoadFromFile(keyPath)
	if err == nil {
		// Existing file found. LoadOrGenerate handles read-only rings and
		// upgrades legacy pre-pepper key files in place.
		return keystore.LoadOrGenerate(keyPath)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := ensureDatabaseHasNoEncryptedData(ctx, cfg, keyPath); err != nil {
		return nil, err
	}
	return keystore.LoadOrGenerate(keyPath)
}

func ensureDatabaseHasNoEncryptedData(ctx context.Context, cfg *config.Config, keyPath string) error {
	if cfg.Storage.Type == "" || cfg.Storage.Type == config.StorageTypeSQLite {
		if _, err := os.Stat(cfg.SQLiteDBPath()); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	probeKS, err := keystore.NewRandom()
	if err != nil {
		return fmt.Errorf("create probe keystore: %w", err)
	}
	probeStore, err := storeopen.OpenWithoutMigrate(ctx, cfg, probeKS)
	if err != nil {
		return fmt.Errorf("probe database before generating %s: %w", keyPath, err)
	}
	defer func() { _ = probeStore.Close() }()

	curVer, err := probeStore.Migrator().CurrentVersion(ctx)
	if err != nil {
		return fmt.Errorf("check schema version before generating %s: %w", keyPath, err)
	}
	if curVer == 0 {
		return nil
	}
	if err := probeStore.KeyMaintenance().VerifyKeyring(ctx); err != nil {
		return fmt.Errorf("encryption key file %s is missing, but the database already contains encrypted data; restore %s before starting: %w", keyPath, keyPath, err)
	}
	return nil
}

// crdtShutdownTimeout caps the CRDT registry's drain, both on a construction
// failure and on runtime shutdown -- one constant so the two paths cannot drift.
const crdtShutdownTimeout = 10 * time.Second

// handlerGrace is how long the server gives in-flight HTTP handlers to finish on
// their own once shutdown begins, before it cancels their shared base context to
// force unwinding. It must stay strictly below httpDrainTimeout (asserted in
// server_handler_context_test.go) so the forced cancellation still leaves the
// drain time to observe the handlers returning and close their connections. 5s is
// generous for a handler making progress (a Connect unary is already capped at
// APITimeout) and far short of the drain's 10s. See BaseContext on the http.Server
// literal in NewServer and the grace timer in the shutdown goroutine in Serve.
const handlerGrace = 5 * time.Second

// httpDrainTimeout caps http.Server.Shutdown's wait for in-flight handlers to
// return. handlerGrace cancels the laggards before this expires, so the drain
// should not need its full budget in practice; the constant is the hard ceiling.
const httpDrainTimeout = 10 * time.Second

// sshDrainTimeout caps the SSH supervisor's shutdown drain (covering persistent
// bridge closes and ephemeral remote Worker teardown).
const sshDrainTimeout = 40 * time.Second

// maxConnectRequestBytes limits every inbound message on the hub's Connect
// surface. Per MESSAGE, not per stream -- see connecthttp.WithReadMaxBytes.
// The budget is stated here rather than inherited, because connect v2's
// own default is 4 MiB per message where v1 allowed any size: leaving it to
// the default would move this number silently on a library upgrade. Without
// a cap the hub buffers an authenticated SubmitOps body whole before the
// handler ever sees it, and then applies it on that user's SINGLE-WRITER
// manager goroutine, so one oversized batch serializes every other tab's
// submits behind its own unmarshal + validate.
//
// Sized from crdt.MaxResumeDeltaBytes, the budget a resume may read back out of
// the journal, rather than from a round number: a batch bigger than that is one
// whose OWN later resume is guaranteed to exceed the budget and force that client
// onto a full snapshot, so accepting it buys nothing. It is far above any
// ordinary layout batch on this surface. Worker inventories and encrypted
// channel messages use the read limits of their own WebSocket routes.
//
// READS only; mountConnect deliberately caps no response (no
// connecthttp.WithSendMaxBytes), because GetMaterialized legitimately returns a multi-MB snapshot for a large
// account.
//
// A constant rather than a setting. There is no operator-facing knob for it,
// and max_message_size is a different layer and must not be reused: see
// https://github.com/leapmux/leapmux/issues/554
const maxConnectRequestBytes = crdt.MaxResumeDeltaBytes

// mountConnect mounts the hub's Connect services on mux with the
// request-size cap applied.
//
// It is the one place that applies the cap. Production and the test use
// this helper, so the test verifies the effective cap through the same mount.
// The test documents why the current library default masks an omitted option.
func mountConnect(mux connecthttp.ServeMux, server *connect.Server) {
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(maxConnectRequestBytes))
}

// logQueueMemoryBudgets writes the startup account of outbound queue memory:
// the process's memory basis ONCE, each budget that divides it, and -- only
// when the cgroup probe actually failed -- a warning of its own.
//
// Once, because the basis is a property of the process, probed once
// (config.QueueMemoryBasis), and not of any one budget. It used to be rendered
// into every budget's Source, so a machine whose cgroup limit could not be read
// printed that diagnosis three times inside this single line, which hid the
// thing it exists to surface. Each budget still accounts for its own figure:
// Source states the share it took of the basis logged beside it, or says the
// operator set it outright.
//
// The failure gets a Warn of its own rather than riding the Info line because
// it is an operational problem, not a fact: a confined host that sized its
// queues off the HOST's memory budgets whatever the ratio between the two
// is, and the next place that surfaces is the OOM kill. It carries the error
// and not the figure, which the Info record beside it already states -- the
// whole point here is that one probe produces one mention. This function emits
// nothing at all on a healthy host: CgroupErr is nil both when a cgroup limit WAS the
// basis and when the probe ran fine and found none, so an unconfined machine
// gains no new line, and a warning that is always on is not one.
//
// Each budget is keyed by its own Name, the string that also labels its
// /metrics series, so the log and the metric cannot drift apart.
func logQueueMemoryBudgets(logger *slog.Logger, basis memlimit.Basis, budgets ...config.QueueMemoryBudget) {
	attrs := make([]any, 0, 2+2*len(budgets))
	attrs = append(attrs, "basis", basis.Figure())
	for _, b := range budgets {
		attrs = append(attrs, b.Name, b.Source)
	}
	logger.Info("outbound queue memory budgets", attrs...)
	if basis.CgroupErr != nil {
		logger.Warn("cgroup memory limit could not be read; outbound queue budgets may be sized off a figure that does not bind this process",
			"error", basis.CgroupErr)
	}
}

// resolveFrontend picks the handler that serves "/" and the
// Content-Security-Policy that goes with it.
//
// The two are returned TOGETHER, from one function, because the script-src
// hashes come from the assets that this process actually mounts. Choosing the
// handler in one place and the policy in another lets the two drift, and a
// policy built for a different frontend than the one this process serves is an
// OUTAGE rather than a weaker defence: the browser refuses the app's own
// script and the user gets a blank page.
//
// A function rather than an inline branch so all three branches are reachable
// from a test without standing up a whole Server, which needs a live store,
// listeners and a keystore.
//
// The three branches, in the order this function tests them:
//
//   - An INJECTED handler (hub.WithFrontendHandler) brings assets this process
//     cannot read, so it gets no policy at all. See
//     frontend.UnknownAssetsPolicy.
//   - A DEV proxy fronts the Vite dev server, whose HMR client injects inline
//     scripts and evaluates source maps, so its policy is report-only. See
//     frontend.DevPolicy.
//   - Otherwise the hub serves the EMBEDDED assets, under an enforced policy
//     derived from those exact bytes. See frontend.Policy.
func resolveFrontend(injected http.Handler, devFrontend string) (http.Handler, httpsec.Policy, error) {
	if injected != nil {
		return injected, frontend.UnknownAssetsPolicy(), nil
	}
	if devFrontend != "" {
		devProxy, err := frontend.DevProxy(devFrontend)
		if err != nil {
			return nil, httpsec.Policy{}, fmt.Errorf("create dev proxy: %w", err)
		}
		slog.Info("dev mode: proxying frontend", "target", devFrontend)
		return devProxy, frontend.DevPolicy(), nil
	}
	return frontend.Handler(), frontend.Policy(), nil
}

// ServerOption configures optional aspects of a Hub server.
type ServerOption func(*serverOptions)

type serverOptions struct {
	frontendHandler http.Handler
	// listenLocal lets shutdown tests use in-memory listeners. Windows pipe
	// completions use a process-wide goroutine, which cannot send across
	// synctest bubble boundaries.
	listenLocal func(string) (net.Listener, error)
	// mailSender, when set, replaces the Hub's sender, so a test can hold a
	// send open and observe what the shutdown joins.
	mailSender mail.Sender
	// localWorkerBinary is the absolute path to the leapmux CLI executable
	// uploaded to same-OS/same-arch SSH hosts when binary_source is auto/local.
	localWorkerBinary string
	// sshEphemeralRunID puts the Hub's SSH supervisor into ephemeral mode when
	// non-empty (used by StartEphemeralSshHub for one-shot CLI commands).
	sshEphemeralRunID string
}

// WithFrontendHandler overrides the default frontend handler.
func WithFrontendHandler(h http.Handler) ServerOption {
	return func(o *serverOptions) {
		o.frontendHandler = h
	}
}

// WithLocalWorkerBinary specifies the host-architecture leapmux CLI binary
// uploaded to matching SSH hosts. Empty disables local-binary upload so remote
// hosts fall through to release download (or LEAPMUX_SSH_WORKER_BINARY).
func WithLocalWorkerBinary(path string) ServerOption {
	return func(o *serverOptions) {
		o.localWorkerBinary = path
	}
}

// WithSshEphemeral configures the Hub's SSH supervisor to run remote Workers
// in isolated ephemeral directories tagged with runID and clean them up on exit.
func WithSshEphemeral(runID string) ServerOption {
	return func(o *serverOptions) {
		o.sshEphemeralRunID = runID
	}
}

// withMailSender replaces the Hub's mail sender for a test. It is unexported on
// purpose: production reads SMTP from the settings.
func withMailSender(sender mail.Sender) ServerOption {
	return func(o *serverOptions) {
		o.mailSender = sender
	}
}

// runtimeLeaseWatcher is the watcher lifecycle that the Hub owns through shutdown.
type runtimeLeaseWatcher interface {
	AcquireLease(context.Context, time.Duration) error
	StartLoop(context.Context)
	Errors() <-chan error
	Close(context.Context) error
}

// Server is a reusable Hub server instance.
type Server struct {
	hasher           auth.SecretHasher
	cfg              *config.Config
	store            store.Store
	keystore         *keystore.Keystore
	settings         *settings.Manager
	idpHandler       *service.IdPHandler
	oauthStates      service.OAuthStateStore
	pendingSignups   *service.PendingOAuthSignupStore
	webauthnSessions *hubwebauthn.SessionStore
	deviceAuths      service.DeviceAuthorizationStore
	server           *http.Server
	// listeners owns every TCP socket, including the one --listen gave, and
	// rebinds them when the extra_listen_addresses setting changes.
	listeners *listenerSet
	// listenerErrs carries a TCP listener that stopped without being asked
	// to. Serve selects on it; a deliberate close never reaches it.
	listenerErrs    chan error
	localLns        []net.Listener
	localListenURLs []string
	// bridgeListener is the in-process net.Pipe listener for SSH Worker stdio
	// bridges. It is strictly excluded from localIPC so bridged requests never
	// receive peer.WithLocalIPC.
	bridgeListener *pipeListener
	// statePath is the state file NewServer wrote; every teardown that
	// releases the listeners removes it again.
	statePath      string
	cancelHandlers context.CancelFunc
	// cancelServing ends servingCtx, the hub's own lifetime context; see the
	// comment where it is created.
	cancelServing context.CancelFunc
	shutdownCh    chan struct{}
	// leaseHeld closes after lease acquisition and account-state initialization.
	// A bound socket alone cannot prove that this Hub holds the runtime lease.
	leaseHeld chan struct{}
	// webSockets counts the hijacked handlers of every WebSocket route.
	// The shutdown closes admission directly after shutdownCh, cancels the
	// handlers, and drains them before the store closes: http.Server.Shutdown
	// and Close cannot reach a hijacked handler, and nothing else joined one.
	webSockets *drain.Gate
	// credentialNotices owns the detached credential-notice emails both
	// mint surfaces send, so the shutdown joins them up to a limit before the
	// store closes.
	credentialNotices *service.CredentialNotices
	// servingCtx is the hub's own lifetime; see the comment where it is
	// created. Serve cancels it beside the store close.
	servingCtx context.Context
	// backgroundLoops holds the stopped-channels of every periodic loop Serve
	// started, so the shutdown joins a pass in flight before the store
	// closes. The early SeedCursor failure path starts none.
	backgroundLoops   []<-chan struct{}
	authContexts      *auth.AuthContextRegistry
	workerMgr         *workermgr.Manager
	workerConnector   *service.WorkerConnectorService
	authService       *service.AuthService
	workspaceSvc      *service.WorkspaceService
	crdtRegistry      *crdt.Registry
	revocationWatcher runtimeLeaseWatcher
	// workerEffects runs the out-of-database half of a worker's removal, for
	// the per-user and admin surfaces, the user-deletion cascade and
	// RetireLocalWorker.
	workerEffects *service.WorkerDeregisterEffects
	sshSupervisor *sshworker.Supervisor
	sshHostSvc    *service.SshHostService
	// directory is the data-directory lease this server owns. Serve
	// releases it with the rest of its teardown, after the store closes;
	// a construction that fails releases it through acquiredResources.
	directory *lifecycle.DirectoryLease
	// shutdownDeadline ends every wait of the shutdown, so the store close and
	// the lease release start in time; see lifecycle.ShutdownDrainTimeout.
	// Serve starts it when the shutdown begins. A solo Hub shares it with the
	// Worker, whose drain already ran against it.
	shutdownDeadline *drain.Deadline
	// ready closes when required Hub initialization has completed and
	// serving has begun: the point a caller's readiness wait may treat
	// as "the Hub answers". A bound socket alone does not close it.
	ready chan struct{}
}

// Ready reports when required Hub initialization completes and serving
// begins: database, runtime lease, listeners, and the seeded revocation
// cursor. A socket that accepts connections does not by itself mean any
// of that finished.
func (s *Server) Ready() <-chan struct{} {
	return s.ready
}

// NewServer creates a new Hub server. It binds every address of the bind set
// (to fail fast on conflicts), opens the database, runs migrations,
// bootstraps defaults, and wires all services. Call Serve() to start listening.
//
// directory is the held, ownership-validated lease of the Hub's data
// directory. NewServer takes ownership of it: it validates the lease
// against cfg.DataDir and the Hub component before anything opens, a
// construction failure releases it through acquiredResources, and a
// successful construction hands it to the returned Server, whose Serve
// releases it after the store and listener cleanup.
func NewServer(cfg *config.Config, directory *lifecycle.DirectoryLease, opts ...ServerOption) (*Server, error) {
	// Record each resource as it is acquired, so every failure closes
	// exactly what is open without restating the subset (see acquiredResources).
	// Retain the supplied lease from entry. Every rejection releases it,
	// including validation that must precede configuration writes.
	acquired := acquiredResources{directory: directory}
	if cfg == nil {
		return nil, acquired.close(errors.New("hub: NewServer requires a configuration"))
	}
	if err := validateHubLease(cfg, directory); err != nil {
		return nil, acquired.close(err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, acquired.close(fmt.Errorf("validate config: %w", err))
	}

	// One deadline ends every wait of the shutdown. A standalone Hub owns it;
	// solo hands in the one it shares with its Worker.
	shutdownDeadline := cfg.ShutdownDeadline
	if shutdownDeadline == nil {
		shutdownDeadline = drain.NewDeadline(quartz.NewReal(), lifecycle.ShutdownDrainTimeout)
	}

	so := serverOptions{listenLocal: locallisten.Listen}
	for _, opt := range opts {
		opt(&so)
	}

	// Bind the whole bind set before any database work so that concurrent
	// instances (e.g. solo + CLI, or two desktop apps sharing the per-user
	// pipe name) fail fast on conflict without a TOCTOU window. Binding
	// local listeners here also reports same-name conflicts during
	// construction, before serving or application readiness.
	// The extra listen addresses do NOT join here, although they are bound
	// the same way. They live in a settings row, which is unreadable until
	// the store opens below, and moving this bind after the store would give
	// up the fail-fast property the paragraph above describes. The listener
	// set applies them further down, once the settings manager has loaded.
	entries, err := cfg.ListenEntries()
	if err != nil {
		return nil, acquired.close(
			fmt.Errorf("resolve listen addresses: %w", err))
	}
	tcpEntries, localEntries := config.SplitListen(entries)
	// resolvedTCP[i] is what tcpEntries[i] resolved to, in the DIAL form a
	// client connects to: a `--listen :0` request shows the port the operating
	// system chose. One entry per OCCURRENCE, not per spelling: two identical
	// port-zero requests bind two sockets and resolve to two ports, and each
	// occurrence keeps its own report.
	resolvedTCP := make([]string, 0, len(tcpEntries))
	var bound []baseBinding
	for _, e := range tcpEntries {
		parsed, parseErr := listenset.Parse(e)
		if parseErr != nil {
			return nil, acquired.close(
				fmt.Errorf("listen tcp %q: %w", e, parseErr))
		}
		ln, listenErr := net.Listen("tcp", parsed.DialAddr())
		if listenErr != nil {
			return nil, acquired.close(
				fmt.Errorf("listen tcp %q: %w", e, listenErr))
		}
		resolved := resolvePort(parsed, ln)
		bound = append(bound, baseBinding{ln: ln, resolved: resolved})
		acquired.tcpLns = append(acquired.tcpLns, ln)
		resolvedTCP = append(resolvedTCP, resolved.DialAddr())
	}
	// The local IPC URLs come from the same list. The default factory uses
	// locallisten so each gets the platform socket. Unix listeners check native
	// peer credentials before accepting HTTP and also use mode 0600.
	// ListenEntries guarantees at least one; see its INVARIANT.
	var localLns []net.Listener
	localListenURLs := append([]string(nil), localEntries...)
	for _, e := range localEntries {
		ln, listenErr := so.listenLocal(e)
		if listenErr != nil {
			return nil, acquired.close(
				fmt.Errorf("listen local %q: %w", e, listenErr))
		}
		localLns = append(localLns, ln)
		acquired.localLns = localLns
	}

	// The state file, written only now that every listener is bound and every
	// address resolved: it must never claim an address the hub does not answer
	// on. It is removed on every teardown that releases the listeners (see
	// serverTeardownErrors and acquiredResources.close), so a failed start
	// leaves no file claiming a hub that is not running. A crash leaves it;
	// the pid is what tells a reader it is stale.
	//
	// The resolutions replay in the ORIGINAL bind order, local URLs at their
	// own positions: each occurrence keeps the address its own listener
	// resolved to. locallisten.IsLocal is the predicate config.SplitListen
	// classifies with, so the replay and the split cannot disagree.
	stateListen := make([]string, 0, len(entries))
	tcpAt := 0
	for _, e := range entries {
		if locallisten.IsLocal(e) {
			stateListen = append(stateListen, e)
			continue
		}
		stateListen = append(stateListen, resolvedTCP[tcpAt])
		tcpAt++
	}
	statePath, stateErr := writeStateFile(cfg.DataDir, stateListen)
	if stateErr != nil {
		return nil, acquired.close(
			fmt.Errorf("write state file: %w", stateErr))
	}
	acquired.statePath = statePath
	// Services that build browser origins must use the assigned port. Keep the
	// configured bind request intact for a later start with the same config.
	if len(resolvedTCP) > 0 {
		cfg = cfg.WithResolvedPrimaryTCPListen(resolvedTCP[0])
	}

	// The listener set takes over the base listeners HERE, so the failure paths
	// below release them through the set rather than twice, and so the reporter
	// can hold them by value. It gets its http.Server later, once the mux and the
	// CSP that server is built from exist; see setServer.
	//
	// listenerErrs is buffered by one: Serve reads the FIRST fault and tears
	// the hub down, so a listener that fails while that teardown runs must not
	// park its goroutine on an unread channel.
	listenerErrs := make(chan error, 1)
	listeners := newListenerSet(bound, listenerErrs)
	acquired.tcpLns = nil
	acquired.listeners = listeners

	// listenReports answers "which TCP address does a browser reach this hub
	// at", and every URL the hub derives for a browser or a remote worker asks
	// it instead of cfg.Listen -- because cfg.Listen is no longer the whole
	// answer: a desktop hub binds NO TCP address and can still gain one from
	// the extra_listen_addresses setting.
	//
	// The REPORTER owns the fallback to cfg.Listen, so the rule has one home
	// and no consumer repeats it. Extra addresses are hidden_in_hub, so only a
	// solo hub has any, and in `leapmux hub` and `leapmux dev` this returns
	// exactly what it always did. The local IPC URLs travel beside the TCP
	// bases: they bind on their own startup path and are reported separately,
	// never as part of the TCP merge input.
	listenReports := listenReporter{set: listeners, configured: tcpEntries, local: localListenURLs}

	ks, err := loadOrInitKeystore(context.Background(), cfg)
	if err != nil {
		return nil, acquired.close(
			fmt.Errorf("load encryption keystore: %w", err))
	}
	slog.Info("encryption keystore loaded", "active_version", ks.ActiveVersion(), "versions", len(ks.Versions()))

	st, err := storeopen.Open(context.Background(), cfg, ks)
	if err != nil {
		return nil, acquired.close(
			fmt.Errorf("open store: %w", err))
	}
	acquired.store = st

	// The settings manager is the hub's runtime configuration authority:
	// every DB-backed setting (auth policy, SMTP, timeouts, limits,
	// captcha, rate limits) resolves through its snapshot, so admin CLI
	// writes propagate within the TTL and restart-class values (queue
	// budgets, max message size) are fixed for the process's life. Loaded
	// synchronously so a broken store fails startup, before the hub constructs
	// any pool from a value it must never see change.
	setMgr := settingsregistry.NewManager(st)
	if err := setMgr.Load(context.Background()); err != nil {
		return nil, acquired.close(fmt.Errorf("load settings: %w", err))
	}
	startupSnap := setMgr.Snapshot(context.Background())
	startupLimits := settings.KeyLimits.Of(startupSnap)

	if err := bootstrap.Run(context.Background(), st, cfg.SoloMode); err != nil {
		return nil, acquired.close(
			fmt.Errorf("bootstrap: %w", err))
	}

	// In solo mode, bootstrap just created the solo user; load it once so
	// the auth interceptor and channel relay can synthesize auth without
	// repeating the lookup. A failure here indicates a broken bootstrap or
	// a DB fault — fail startup rather than letting every subsequent request
	// fail with an opaque 500.
	var soloUser *auth.UserInfo
	if cfg.SoloMode {
		u, loadErr := auth.LoadSoloUser(context.Background(), st)
		if loadErr != nil {
			return nil, acquired.close(
				fmt.Errorf("load solo user: %w", loadErr))
		}
		soloUser = u
	}

	shutdownCh := make(chan struct{})
	leaseHeld := make(chan struct{})
	webSockets := &drain.Gate{}

	// Bot-protection managers, shared between the interceptor chain and the
	// auth service so issuance and enforcement cannot disagree.
	captchaMgr := captcha.NewManager(st, setMgr, cfg.SoloMode)
	rateLimitMgr := ratelimit.NewManager(setMgr)

	// Provision the default captcha row at startup so the request path
	// never writes: a first Login on a fresh install must not depend on a
	// store write completing mid-request (a read-only or locked store
	// would deny logins with the uniform captcha error, and the first
	// admin setup flow would fail the same opaque way). Failing startup
	// here states the real problem. The resolve path's lazy provisioning
	// stays as an idempotent self-heal behind it.
	if err := captchaMgr.EnsureProvisioned(context.Background()); err != nil {
		return nil, acquired.close(fmt.Errorf("provision captcha config: %w", err))
	}

	// servingCtx is the hub's OWN lifetime. It outlives handlerCtx -- which is
	// canceled handlerGrace into shutdown -- and ends only when the teardown
	// has joined every drain and is about to close the store. Work detached
	// from its request's context (the refresh flight or the bearer-validation
	// flight) ends here, so none of it reads a
	// closed store. Canceled beside the store close below.
	servingCtx, cancelServing := context.WithCancel(context.Background())
	acquired.cancelServing = cancelServing

	// handlerCtx is the parent of every in-flight HTTP handler's request context
	// (via http.Server.BaseContext below). It is cancelled handlerGrace into
	// shutdown so a handler the per-registry teardown paths cannot reach (every
	// mux route, not just the worker WebSocket streams) is forced to unwind before
	// the drain's deadline. Created beside shutdownCh so the two shutdown signals
	// live together; cancelHandlers is released through acquiredResources on any
	// construction failure.
	handlerCtx, cancelHandlers := context.WithCancel(context.Background())
	acquired.cancelHandlers = cancelHandlers

	// The registry is built WITH its gate: ConnForUser cannot serve a
	// user-supplied worker id without the ownership + delegation-scope check,
	// and a composition that forgot to supply one would not compile.
	wMgr := workermgr.New(service.NewWorkerReachAuthorizer(st))
	// Restart-class: the reassembly ceiling is fixed for the process's
	// life, read once here from the startup snapshot.
	cMgr := channelmgr.New(channelwire.ResolveMaxMessageSize(
		int(settings.KeyMaxMessageSizeBytes.Of(startupSnap))))

	// Outbound queue memory, limited per CLASS of connection rather than per
	// connection: a per-connection budget does not compose into a process limit
	// when nothing limits the connection count.
	//
	// Three pools, not one shared total. Within a pool the admission rule
	// reclaims from the largest holder, and no class may reclaim from another,
	// because the three failures cost wildly different things: dropping a
	// channel relay costs a reconnect plus a Noise re-handshake per channel,
	// dropping a worker takes every user's channels on that machine and has no
	// replay in the frontend->worker direction, and dropping a user-event
	// subscriber costs a reconnect and a delta resume. Separate budgets make
	// that scope of damage structural rather than a property of whichever
	// connection happened to be biggest.
	// Each pool is built from its class's whole budget, not just the total:
	// QueueMemoryBudget.PoolConfig carries the class's largest frame through to
	// sendq as the guaranteed working set, so an otherwise-idle member can
	// always place one legitimate message. Built with sendq's generic defaults
	// instead, a merely-full user-events pool refused every 16 MiB bootstrap
	// against a 4 MiB floor.
	// newQueuePool is the one place a budget becomes a pool AND gets published,
	// so a fourth class cannot arrive with its metrics registration forgotten.
	// The name travels on the budget (see queueClass.name) rather than being
	// spelled here, which is what keeps the config key, the metric label and the
	// startup log's key for this pool from drifting apart.
	newQueuePool := func(budget config.QueueMemoryBudget) *sendq.Pool {
		pool := sendq.NewPool(budget.PoolConfig())
		metrics.SetSendqPool(budget.Name, pool)
		return pool
	}
	// Probed ONCE, here, and handed to all three: the three shares divide one
	// number because there is one number, not because three accessors agreed.
	queueBasis := memlimit.Detect()
	// Restart-class like max_message_size: pool minimum floors are derived
	// from these at startup, so an admin's change applies on the next
	// restart. An unset (zero) field still auto-sizes from the process's
	// own memory limit, keeping per-process budgets on multi-instance
	// deployments.
	startupBudgets := settings.KeyQueueBudget.Of(startupSnap)
	relayBudget := config.ResolveRelayQueueMemoryBudget(startupBudgets.RelayBytes, queueBasis)
	relayQueuePool := newQueuePool(relayBudget)

	workerBudget := config.ResolveWorkerQueueMemoryBudget(startupBudgets.WorkerBytes, queueBasis)
	workerQueuePool := newQueuePool(workerBudget)

	userEventsBudget := config.ResolveUserEventsQueueMemoryBudget(startupBudgets.UserEventsBytes, queueBasis)
	userEventsQueuePool := newQueuePool(userEventsBudget)

	logQueueMemoryBudgets(slog.Default(), queueBasis,
		relayBudget, workerBudget, userEventsBudget)
	// The API timeout is hot: the closure re-resolves the snapshot on every
	// call, exactly like the per-request config reads it replaces.
	apiTimeout := func() time.Duration {
		return settings.KeyTimeouts.Of(setMgr.Snapshot(context.Background())).APITimeout()
	}
	pendingReqs := workermgr.NewPendingRequests(apiTimeout)

	apiTokenPepper := ks.Pepper()
	tokenValidator, tvErr := auth.NewTokenValidator(st, apiTokenPepper[:])
	if tvErr != nil {
		return nil, acquired.close(
			fmt.Errorf("create token validator: %w", tvErr))
	}
	hasher := tokenValidator.Hasher()
	authInterceptor, authContexts := auth.NewInterceptor(auth.InterceptorOptions{
		SessionHasher:  hasher,
		Store:          st,
		SoloUser:       soloUser,
		TokenValidator: tokenValidator,
		ServingCtx:     servingCtx,
		// The auth policy (cookie name, verification gate, session
		// duration) is DB-backed and hot: re-resolved per use so an admin
		// change applies to the next request.
		Policy: func(ctx context.Context) auth.Policy {
			return auth.PolicyFromSettings(ctx, setMgr.Snapshot(ctx))
		},
	})
	acquired.authContexts = authContexts
	// Let a sliding cookie session (and a rotated bearer, via the credential
	// lifecycle) extend its already-open channels' expiry, not just its leases
	// (which the registry owns directly).
	authContexts.SetChannelExpiryRescheduler(cMgr)
	// The count term the queue pools cannot supply themselves: they limit the
	// bytes one CLASS of connection may hold, and this limits how many one user
	// may open, so a member's guaranteed working set stops multiplying by a
	// number nothing limits.
	authContexts.SetMaxConnectionsPerUser(startupLimits.MaxConnectionsPerUser)
	// Logged like the queue budgets beside it, and for the same reason: the
	// setter is one unenforced line, so a wiring omission is otherwise invisible
	// until the day the cap was supposed to hold and did not.
	slog.Info("per-user connection limit",
		"max_connections_per_user", startupLimits.MaxConnectionsPerUser, "unlimited", startupLimits.MaxConnectionsPerUser == 0)
	// The ONE Connect server every procedure on the hub mux registers on.
	// One interceptor chain, built here, and one request-size cap, applied
	// once at the connecthttp.Mount call below. Both are structural: no
	// handler can be mounted with a hand-rolled option list that quietly
	// omits the cap, because there is no per-handler option list to write.
	connectServer := connect.NewServer(
		auth.NewShutdownInterceptor(shutdownCh),
		metrics.NewInterceptor(),
		auth.NewTimeoutInterceptor(apiTimeout),
		authInterceptor,
		// AFTER the auth interceptor, because it reports state that belongs to
		// the credential that one resolved. It installs the holder
		// slideElevation writes into, copies the new deadline onto the
		// response so a client learns that its own restricted action moved
		// the window, and marks a refusal whose remedy is a proven factor.
		// Without it the client's deadline mirror is early by up to
		// auth.ElevationWindow for the whole window, because a slide
		// deliberately emits no event.
		service.NewElevationResponseInterceptor(),
		captcha.NewInterceptor(captchaMgr),
		ratelimit.NewInterceptor(rateLimitMgr),
	)

	mux := http.NewServeMux()

	// Mail sender: resolves the SMTP configuration from the settings
	// snapshot on every Send, so `admin settings set smtp ...` applies to
	// the next email without a restart. With SMTP unconfigured it returns
	// the loud, matchable ErrEmailDisabled rather than silently dropping
	// mail. Email verification follows SMTP: EmailVerificationEffective is
	// true only when SMTP is enabled (no separate toggle). The recipient
	// cap wraps it so every mail type -- verification, recovery, worker
	// instructions, credential notices -- shares one per-recipient budget.
	mailSender := so.mailSender
	if mailSender == nil {
		mailSender = mail.NewRecipientLimitedSender(mail.NewSettingsSender(setMgr), setMgr, time.Now)
	}
	// The renderer derives its base URL per render so a public_url change
	// reaches the next email's links and footers without a restart.
	// ONE closure for the browser-facing base URL. The mail renderer and the
	// OAuth issuer both need it, and two copies of the same two-call body are
	// two places a later edit can change one of.
	hubBaseURL := func() string {
		return settings.BaseURL(setMgr.Snapshot(context.Background()), listenReports.PrimaryListenAddr())
	}
	mailRenderer := mail.Renderer{BaseURL: hubBaseURL}
	// Both mint surfaces and shutdown share one notice owner.
	credentialNotices := service.NewCredentialNotices(mailSender, mailRenderer)

	// Per-user CRDT manager registry. The factory constructs a fully
	// bootstrapped manager (state loaded from disk, ops replayed) on
	// first reference per user. Lifecycle outbox / regular submits
	// route through the same registry. Built early so it can be
	// passed by constructor to every service that drives it (no
	// post-construction injection or initialization-order hazards).
	crdtJournal := service.NewCRDTJournal(st)
	crdtAuth := service.NewCRDTAuthChecker(st)
	// wMgr is already built above, so the nudger can be constructed here and
	// handed to every manager -- no post-construction injection.
	reconcileNudger := service.NewReconcileNudger(wMgr, slog.Default())
	crdtRegistry := crdt.NewRegistry(func(ctx context.Context, owner userid.UserID) (*crdt.Manager, error) {
		mgr := crdt.NewManager(owner, crdtJournal, crdtAuth, slog.Default(), time.Now,
			crdt.WithReconcileNudger(reconcileNudger))
		if err := mgr.Bootstrap(ctx); err != nil {
			return nil, err
		}
		return mgr, nil
	}, slog.Default(), crdt.WithLifecycleOutbox(service.NewLifecycleOutboxReader(st)))
	acquired.crdtRegistry = crdtRegistry

	// A deletion the notifier completes tells the owner's /ws/userevents
	// subscribers that its worker list changed.
	notifierSvc := notifier.New(wMgr, pendingReqs, apiTimeout)

	// One delegation-scope cache shared by SubmitOps (resolve) and worker
	// deregistration (evict); see auth.DelegationScopeCache.
	scopeCache := auth.NewDelegationScopeCache(st)
	// The post-deregister effects, shared by the per-user and admin surfaces,
	// the user-deletion cascade and Server.RetireLocalWorker -- so a worker
	// torn down by any of the four is told to stop, loses its memoized
	// delegation scope, and leaves its owner's client informed.
	workerEffects := service.NewWorkerDeregisterEffects(scopeCache, notifierSvc, crdtRegistry.BroadcastWorkersChanged)
	connectorSvc := service.NewWorkerConnectorService(service.WorkerConnectorServiceDeps{
		Hasher:            hasher,
		Store:             st,
		WorkerManager:     wMgr,
		ChannelManager:    cMgr,
		PendingRequests:   pendingReqs,
		Notifier:          notifierSvc,
		Registry:          crdtRegistry,
		QueuePool:         workerQueuePool,
		Clock:             quartz.NewReal(),
		DeregisterEffects: workerEffects,
	})
	// The worker pool's count term. Its members take no lease, so the per-user
	// connection cap cannot see them, and nothing else keeps the floors this
	// pool guarantees from summing without limit.
	//
	// One config key, two enforcement points, because one of them cannot do the
	// job alone. The service caps ACTIVE ROWS, which is the refusal an operator
	// can act on -- it states the key and happens at registration. The registry
	// caps LIVE CONNECTIONS, which is the one the pool actually feels: a
	// deregistering worker keeps its stream (that is how it learns to stop) but
	// stops counting as a row, so the row cap alone lets register/deregister
	// cycles add members forever.
	connectorSvc.SetMaxWorkersPerUser(startupLimits.MaxWorkersPerUser)
	wMgr.SetMaxWorkersPerUser(startupLimits.MaxWorkersPerUser)
	// Logged like the connection limit above, and for the same reason: two
	// unenforced setter lines, so a wiring omission is otherwise invisible until
	// the day the cap was supposed to hold and did not.
	slog.Info("per-user worker limit",
		"max_workers_per_user", startupLimits.MaxWorkersPerUser, "unlimited", startupLimits.MaxWorkersPerUser <= 0)
	// Hot propagation for both per-user caps: the settings manager fires
	// subscribers on every effective snapshot change, and the push lands in
	// the same atomic setters the startup values used, so an admin's
	// `settings set limits ...` holds from the next registration onward
	// without a restart.
	var limitsStateMu sync.Mutex
	lastLimits := startupLimits
	setMgr.Subscribe(func(s *settings.Snapshot) {
		l := settings.KeyLimits.Of(s)
		authContexts.SetMaxConnectionsPerUser(l.MaxConnectionsPerUser)
		connectorSvc.SetMaxWorkersPerUser(l.MaxWorkersPerUser)
		wMgr.SetMaxWorkersPerUser(l.MaxWorkersPerUser)
		// The subscription fires on every effective snapshot change, not
		// only the limits: the log reports the limits, so it fires only when
		// they actually moved (an smtp write must not tell the operator a
		// limits change happened).
		limitsStateMu.Lock()
		changed := l != lastLimits
		lastLimits = l
		limitsStateMu.Unlock()
		if changed {
			slog.Info("per-user limits changed",
				"max_connections_per_user", l.MaxConnectionsPerUser,
				"max_workers_per_user", l.MaxWorkersPerUser)
		}
	})
	leapmuxv1connect.RegisterWorkerConnectorServiceHandler(connectServer, connectorSvc)
	mux.Handle(channelwire.WSRouteWorker, trackWebSocket(webSockets, service.NewWorkerStreamHandler(connectorSvc)))
	mgmtSvc := service.NewWorkerManagementService(st, hasher, wMgr, workerEffects, mailSender, mailRenderer, setMgr)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(connectServer, mgmtSvc)

	// Short-lived ceremony stores held in memory and swept periodically in Serve.
	oauthStates := service.NewMemoryOAuthStateStore()
	pendingSignups := service.NewPendingOAuthSignupStore()
	webauthnSessions := hubwebauthn.NewSessionStore()
	deviceAuths := service.NewMemoryDeviceAuthorizationStore()

	channelSvc := service.NewChannelService(st, wMgr, cMgr, pendingReqs, authContexts)
	// A connected worker reports its owner's username, so it follows a rename
	// through the user-info effect. In-memory per-user ceremonies follow
	// user-wide revocations (including replays from revocationwatcher).
	lifecycle := auth.NewCredentialLifecycleEffects(authContexts, channelSvc, cMgr,
		auth.WithUserInfoObserver(connectorSvc.RedeliverWorkerIdentity),
		auth.WithUserRevokedObserver(func(userID string, gen int64) {
			if uid, ok := userid.New(userID); ok {
				webauthnSessions.DeleteByUserBeforeGeneration(uid, gen)
				deviceAuths.ConsumeApprovedForUserBeforeGeneration(uid, gen, time.Now().UTC())
			}
		}),
	)
	leapmuxv1connect.RegisterChannelServiceHandler(connectServer, channelSvc)

	authSvc := service.NewAuthService(service.AuthServiceDeps{
		SessionHasher: hasher,
		Store:         st, Config: cfg, Settings: setMgr, Lifecycle: lifecycle,
		Mail: mailSender, Renderer: mailRenderer, Captcha: captchaMgr,
		Listen: listenReports, SoloGate: authContexts.SoloGate(),
		PendingOAuthSignups: pendingSignups, WebAuthnSessions: webauthnSessions,
	})
	leapmuxv1connect.RegisterAuthServiceHandler(connectServer, authSvc)
	leapmuxv1connect.RegisterSystemServiceHandler(connectServer, service.NewSystemService(authSvc, setMgr))

	// WebSocket endpoint for encrypted channel relay (Frontend <-> Worker).
	// The cookie-name policy resolves per connection, so a secure_cookies
	// change applies to the next socket (existing sockets keep the name
	// they authenticated under).
	secureCookies := func(ctx context.Context) bool {
		return settings.SecureCookiesFor(ctx, setMgr.Snapshot(ctx))
	}
	channelRelay := service.NewChannelRelayHandler(st, hasher, wMgr, cMgr, authContexts, soloUser, secureCookies, relayQueuePool).
		WithTokenValidator(tokenValidator).
		WithChannelCloseEnqueuer(channelSvc)
	mux.Handle(contracts.WSRouteChannel, trackWebSocket(webSockets, channelRelay))

	// INBOUND OAuth: the hub as a client of an identity provider, at
	// /auth/idp/*.
	idpHandler := service.NewIdPHandler(service.IdPHandlerDeps{
		SessionHasher:       hasher,
		Store:               st,
		Config:              cfg,
		Settings:            setMgr,
		Lifecycle:           lifecycle,
		OAuthStates:         oauthStates,
		PendingOAuthSignups: pendingSignups,
	})
	idpHandler.RegisterRoutes(mux)

	// OUTBOUND OAuth: the hub as an OAuth 2.1 authorization server, at
	// /oauth/* plus the two well-known metadata documents.
	oauthServer := service.NewOAuthServerHandler(service.OAuthServerDeps{
		SessionHasher: hasher,
		SoloUser:      soloUser,
		SoloGate:      authContexts.SoloGate(),
		Store:         st,
		Validator:     tokenValidator,
		Lifecycle:     lifecycle,
		Settings:      setMgr,
		HubURL:        hubBaseURL,
		// The three anonymous legs share the interceptor's budget table; see
		// ratelimit.AllowHTTP.
		Limiter:              rateLimitMgr,
		Notices:              credentialNotices,
		ServingCtx:           servingCtx,
		DeviceAuthorizations: deviceAuths,
	})
	oauthServer.RegisterRoutes(mux)

	// Worker-issued delegation token mint/revoke endpoints. The credential
	// lifecycle effects are wired so revoking a delegation token evicts its
	// cached validation and authenticated leases and tears down any open E2EE
	// channels authorized by it (lifecycle.BearerRevoked).
	delegationHandler := service.NewWorkerDelegationHandler(st, tokenValidator, lifecycle)
	delegationHandler.RegisterRoutes(mux)

	// UserService drives credential-rotation paths (ChangePassword) through the
	// shared lifecycle, whose RevokeUserPreservingSession hard-closes every
	// channel a user owns alongside the delegation-token revocation.
	userSvc := service.NewUserService(service.UserServiceDeps{
		Store:                st,
		Config:               cfg,
		Settings:             setMgr,
		Lifecycle:            lifecycle,
		Mail:                 mailSender,
		Renderer:             mailRenderer,
		WebAuthnSessions:     webauthnSessions,
		DeviceAuthorizations: deviceAuths,
	})
	leapmuxv1connect.RegisterUserServiceHandler(connectServer, userSvc)

	// The admin services: the authenticated, online surface of hub
	// administration, restricted to admin users by the auth interceptor's
	// Admin* procedure prefix (tripwired against these handlers' proto
	// descriptors in internal/hub/auth and against the mounted mux paths
	// in this package's tests). `leapmux control admin ...` and the
	// preferences dialog's administration panels are the callers; the
	// offline break-glass tree is `leapmux recover`.
	//
	// The per-key rules the admin surface reports through. Each one is a
	// property of its KEY, so it is registered on the settings manager and
	// every surface that asks "what is in effect" gets the same answer; a
	// handler that held them would carry per-key knowledge it cannot keep
	// correct. They are registered HERE rather than at NewManager because
	// each closes over something that exists only after the manager loads:
	// the pool capacities are sized from the startup snapshot, and the
	// captcha manager is itself built on this manager.
	setMgr.Configure(
		settings.WithEffective(settings.KeySignupEnabled.Name(), func(s *settings.Snapshot) (any, bool) {
			return settings.SignupEnabledEffective(s, cfg.DevMode), true
		}),
		// A captcha the operator enabled can still stand down at read time,
		// because ALTCHA needs a secure browser context this hub cannot
		// publish. Report the flag that is ENFORCED beside the one that is
		// stored, so the admin surface cannot say "enabled" for a control
		// that admits every request.
		settings.WithEffective(captcha.CaptchaEnabledKey.Name(), captcha.EnabledEffective),
		settings.WithEffective(captcha.CaptchaSelectedKey.Name(), func(s *settings.Snapshot) (any, bool) {
			// A selected provider that is not fully configured degrades at
			// read time; report the provider that actually serves challenges.
			// A complete selection needs no override.
			effective, note := captcha.Effective(s)
			if note == "" {
				return nil, false
			}
			return captcha.ProviderAlias(effective.Provider), true
		}),
		settings.WithEffective(settings.KeyQueueBudget.Name(), func(*settings.Snapshot) (any, bool) {
			// The startup-resolved capacities, not the stored document: a
			// stored 0 auto-sizes from the process memory limit, and reporting
			// that 0 told an admin the pool was zero-sized. queue_budget is
			// restart-class, so these stay correct for the life of the process.
			return settings.QueueBudgetValue{
				RelayBytes:      relayBudget.Capacity,
				WorkerBytes:     workerBudget.Capacity,
				UserEventsBytes: userEventsBudget.Capacity,
			}, true
		}),
		// A reset of the ALTCHA row removes the signing key every outstanding
		// challenge carries. Re-provision before the reset answers, so the
		// next unauthenticated login does not write hub_settings from inside
		// its own request handler.
		settings.WithAfterReset(captcha.AltchaKey.Name(), captchaMgr.EnsureProvisioned),
		// The one rule that spans a settings key and an ACCOUNT: a solo hub
		// may not store an address other machines can reach while the account
		// that would guard it has no password. It is attached here rather than
		// in settingsregistry because it needs the gate, which the interceptor
		// above owns.
		settings.WithCrossValidation(refuseUnguardedExposure(cfg.SoloMode, authContexts.SoloGate())),
	)
	adminNetworkSvc := service.NewAdminNetworkService(service.AdminNetworkServiceDeps{
		Config: cfg, Settings: setMgr, Listen: listenReports,
	})
	leapmuxv1connect.RegisterAdminNetworkServiceHandler(connectServer, adminNetworkSvc)

	adminSettingsSvc := service.NewAdminSettingsService(setMgr, cfg, st)
	leapmuxv1connect.RegisterAdminSettingsServiceHandler(connectServer, adminSettingsSvc)

	bridgeListener := newPipeListener()
	acquired.bridgeListener = bridgeListener

	var sshSupervisor *sshworker.Supervisor
	if cfg.EffectiveSshEnabled() {
		var supErr error
		sshSupervisor, supErr = sshworker.NewSupervisor(sshworker.SupervisorConfig{
			Runner:          &sshworker.Runner{ConfineIdentityFileToSSHDir: true},
			LocalBinaryPath: so.localWorkerBinary,
			Version:         version.Value,
			Commit:          version.CommitHash,
			DialPipe:        bridgeListener.Dial,
			Callbacks: &service.HubSshCallbacks{
				Store:                    st,
				Hasher:                   hasher,
				WorkerMgr:                wMgr,
				Registry:                 crdtRegistry,
				BroadcastSshHostsChanged: crdtRegistry.BroadcastSshHostsChanged,
			},
			OnStatusChange: func(ownerUserID, _, _ string, _ *leapmuxv1.SshHostStatus, _ int64) {
				if ownerUserID != "" {
					crdtRegistry.BroadcastSshHostsChanged(ownerUserID)
				}
			},
		})
		if supErr != nil {
			return nil, acquired.close(fmt.Errorf("create ssh supervisor: %w", supErr))
		}
		acquired.sshSupervisor = sshSupervisor
	}
	sshHostSvc := service.NewSshHostService(service.SshHostServiceDeps{
		Store:                    st,
		Supervisor:               sshSupervisor,
		WorkerEffects:            workerEffects,
		BroadcastSshHostsChanged: crdtRegistry.BroadcastSshHostsChanged,
		SshEnabled:               cfg.EffectiveSshEnabled(),
		SoloMode:                 cfg.SoloMode,
		DirectHubURL:             func(context.Context) string { return hubBaseURL() },
		OverrideBinaryPath:       os.Getenv(sshworker.EnvSSHWorkerBinary),
		EphemeralRunID:           so.sshEphemeralRunID,
	})
	workerEffects.SetSshDeregisterHook(sshHostSvc.HandleWorkerDeregistered)
	leapmuxv1connect.RegisterSshHostServiceHandler(connectServer, sshHostSvc)

	adminUserSvc := service.NewAdminUserService(service.AdminUserServiceDeps{
		Store:         st,
		Settings:      setMgr,
		Validator:     tokenValidator,
		Lifecycle:     lifecycle,
		WorkerEffects: workerEffects,
		Notices:       credentialNotices,
		DisconnectUserSsh: func(ownerUserID string) {
			if sshSupervisor != nil {
				sshSupervisor.DisconnectByOwner(ownerUserID)
			}
		},
	})
	leapmuxv1connect.RegisterAdminUserServiceHandler(connectServer, adminUserSvc)

	adminWorkerSvc := service.NewAdminWorkerService(st, wMgr, workerEffects)
	leapmuxv1connect.RegisterAdminWorkerServiceHandler(connectServer, adminWorkerSvc)

	adminIdPSvc := service.NewAdminIdPService(st, idpHandler)
	leapmuxv1connect.RegisterAdminIdPServiceHandler(connectServer, adminIdPSvc)

	// AppService is the app REGISTRATION surface, and it is deliberately NOT an
	// admin service: an ordinary user registers apps for themself through it,
	// and the ownership rule -- not a role -- decides what each caller sees.
	// The two verbs that do need an administrator (a hub-wide registration and
	// a vouch) say so in their own handlers.
	appSvc := service.NewAppService(st, setMgr, tokenValidator, lifecycle, deviceAuths)
	leapmuxv1connect.RegisterAppServiceHandler(connectServer, appSvc)

	sectionSvc := service.NewSectionService(st)
	leapmuxv1connect.RegisterSectionServiceHandler(connectServer, sectionSvc)

	workspaceSvc := service.NewWorkspaceService(st, crdtRegistry, reconcileNudger)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer, workspaceSvc)

	crdtSvc := service.NewCRDTService(st, crdtRegistry, slog.Default(), scopeCache)
	leapmuxv1connect.RegisterUserCRDTHandler(connectServer, crdtSvc)

	// WebSocket endpoint for the CRDT event stream. Frontend opens a
	// single `/ws/userevents?workspace_ids=...` connection per session
	// and reads length-prefixed `WatchUserEvent` proto frames. This is
	// the sole transport for user-event subscriptions — the UserCRDT
	// ConnectRPC service exposes unary calls only (SubmitOps,
	// UpdatePresence). The WS path bypasses HTTP/1.1 chunked-stream
	// buffering hazards (some proxies / Tauri's buffered fetch) that
	// motivated retiring the streaming RPC.
	userEventsHandler := service.NewUserEventsHandler(st, hasher, crdtRegistry, authContexts, soloUser, secureCookies, userEventsQueuePool).
		WithTokenValidator(tokenValidator)
	mux.Handle(contracts.WSRouteUserEvents, trackWebSocket(webSockets, userEventsHandler))

	// Every registered Connect procedure, mounted once, with the shared
	// request-size cap of maxConnectRequestBytes applied to all of them.
	// Register must run first: Mount installs one route per registered
	// procedure, plus a per-service subtree, and leaves unknown services to
	// fall through to the catch-all below.
	mountConnect(mux, connectServer)

	// Prometheus metrics endpoint.
	mux.Handle("/metrics", promhttp.Handler())

	// Unauthenticated /version endpoint. Exposes the hub's build
	// identity so `leapmux control version` can report both CLI and
	// hub versions without needing an authenticated session.
	mux.HandleFunc("/version", versionHandler)

	// Frontend handler.
	frontendHandler, csp, frontendErr := resolveFrontend(so.frontendHandler, cfg.DevFrontend)
	if frontendErr != nil {
		return nil, acquired.close(frontendErr)
	}
	// The one application route that lives UNDER a Go subtree, mounted with an
	// EXACT pattern so http.ServeMux prefers it to idpHandler's `/auth/idp/`.
	// See service.IdPCompleteSignupPath: without this line the subtree swallows
	// the page every provider sign-up redirects to, and answers 400.
	mux.Handle(service.IdPCompleteSignupPath, frontendHandler)
	mux.Handle("/", frontendHandler)

	protocols := &http.Protocols{}
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	// BaseContext seeds the context of EVERY accepted connection (and thus every
	// request and h2c stream) with handlerCtx. Cancelling handlerCtx during
	// shutdown cascades to r.Context() for in-flight handlers on both HTTP/1.1
	// and h2c, without per-handler wiring -- the structural limit for the class
	// of bug where a mux route doing unlimited I/O parks the drain. net/http
	// derives connCtx from BaseContext in Serve->conn.serve, and h2c's
	// sc.baseCtx comes from the same chain.
	// localIPC is exactly the set of listeners the local-listener factory created.
	// BaseContext marks a request local-IPC only when its listener is in this
	// set -- never from the peer's address -- so a TCP listener can never grant
	// the credential-free path SoloGate opens for local IPC. A listener added
	// later (an extra address) is bound by listenerSet through net.Listen and
	// lands outside this set by construction.
	localIPC := make(map[net.Listener]struct{}, len(localLns))
	for _, ln := range localLns {
		localIPC[ln] = struct{}{}
	}

	server := &http.Server{
		// httpsec wraps the WHOLE mux, not the frontend handler alone: nosniff
		// and Referrer-Policy protect every response, and the hub renders HTML
		// outside the frontend handler (the device-code and PKCE callback
		// pages), which deserve the same treatment as the app document.
		Handler: requestsource.Middleware(requestsource.RangesFromSettings(setMgr),
			logging.HTTPMiddleware(metrics.HTTPMiddleware(httpsec.Middleware(csp, mux)))),
		// Limits reading request HEADERS on HTTP/1.1 connections (the
		// slowloris guard). It must NOT govern h2c connections, whose streams
		// outlive any header deadline. net/http disarms this deadline itself at
		// the HTTP/2 handoff, so the two shapes that also avoid the problem --
		// ReadHeaderTimeout=0 (which drops the slowloris guard on the public
		// listener) and ReadTimeout>0 (which arms a per-stream watchdog that
		// kills ACTIVE streams) -- are both unnecessary here. See
		// TestH2CStreamSurvivesHeaderTimeout, which pins that stdlib contract.
		ReadHeaderTimeout: 10 * time.Second,
		// The LISTENER decides whether a caller may skip authentication, and
		// this is where the hub records which one accepted the connection.
		// Solo authenticates a local IPC caller with no credentials, and every
		// TCP caller signs in once the account holds a password; see
		// auth.SoloGate.CredentialFree, which both ladders ask.
		//
		// Comparing the listener rather than the accepted connection's address
		// is what makes the mark reliable. A named-pipe connection reports a
		// network name that a third-party package owns, so a rename there
		// would silently turn every desktop request into a remote one -- while
		// this pointer is the listener the hub itself created. The set is the
		// local-listener factory's results only; see localIPC above.
		BaseContext: func(ln net.Listener) context.Context {
			if _, isLocal := localIPC[ln]; isLocal {
				return peer.WithLocalIPC(handlerCtx)
			}
			return handlerCtx
		},
		// The UNCHANGED address of the accepted connection. It is the fallback
		// key for the address-keyed budgets that guard the unauthenticated
		// endpoints: the request-source middleware prefers the verified client
		// IP, and this is what the budget uses when no header could name one.
		// No header can set it, so a caller cannot move itself between
		// budgets. ConnContext derives from BaseContext, so a local IPC
		// connection carries this mark and the local-IPC one.
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return peer.WithTransportAddr(ctx, c.RemoteAddr())
		},
		Protocols: protocols,
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams: 1000,
			// End an HTTP/2 API response's socket write after 30 seconds with
			// no byte progress. Each written byte extends the timeout, so a
			// slow peer that keeps receiving does not hit a limit on the
			// response's total duration, even for a large response. Thirty
			// seconds lets a paused VM or saturated link recover without
			// letting a stalled socket write wait forever.
			//
			// An HTTP/2 flow-control stall attempts no socket write, so this
			// timeout does not cover it. Worker WebSocket writes instead use
			// their queue watchdog and cancellation of the connection context.
			WriteByteTimeout: 30 * time.Second,
		},
	}

	// Watcher for cross-process revocations: admin CLI commands mutate
	// auth state and record durable revocation events, and the watcher
	// publishes + consumes that stream to drive the matching cache
	// eviction + channel teardown. In-process callers
	// (UserService.ChangePassword, the per-token revoke handler)
	// continue to invoke the close paths inline so they observe
	// zero-latency revocation; the watcher is the cross-process
	// safeguard.
	revWatcher := revocationwatcher.New(st, lifecycle)

	// The set serves through THIS server from here on; see setServer.
	listeners.setServer(server)

	// Bind the stored extra addresses, BEST EFFORT. A stored address stops
	// existing whenever a VPN drops or a DHCP lease moves, and a hub that
	// refuses to start because one of them is gone is worse than a hub that
	// starts and reports it: the operator needs the hub running to correct
	// the setting. The failures travel to the administration surface.
	//
	// This is also where a merge takes effect at startup: a stored `*:4327`
	// closes the `127.0.0.1:4327` socket bound above and takes the port.
	//
	// SOLO ONLY, and the mode test is here rather than in the listener set
	// because the key is HiddenInHub: `leapmux hub` and `leapmux dev` do not
	// list it, do not let an operator write it, and refuse the write with
	// "not administrable in hub mode". A data directory a `leapmux solo` run
	// wrote `0.0.0.0:8080` into and a later `leapmux hub` opened would
	// otherwise bind that address at every start, with no surface an operator
	// could see it in and no verb that could clear it.
	if cfg.SoloMode {
		extraAddrs, extraErr := settings.ExtraListenAddresses(startupSnap)
		if extraErr != nil {
			slog.Warn("the stored extra listen addresses could not be read; serving only the --listen address",
				"error", extraErr)
		} else {
			listeners.ApplyBestEffort(extraAddrs)
		}
	}

	// Apply a later change to the same row, so an operator who adds an address
	// in the preferences dialog is served on it without a restart. That is the
	// whole point of the setting; a restart-class key would store the intent
	// and answer nothing.
	//
	// A SECOND subscription rather than a branch inside the limits one above:
	// the two push unrelated state, the limits callback runs long before this
	// set exists, and the manager appends subscribers.
	//
	// BEST EFFORT, because the write already committed by the time this runs.
	// Refusing to bind the rest of the list would leave the hub in a state its
	// stored row does not describe, and would hide which entry is the problem;
	// the administration surface reports each failure against its address.
	//
	// The manager fires EVERY subscriber on every write -- a subscriber is
	// registered for the snapshot, not for one key -- so this runs for a
	// session duration or an SMTP change too. ApplyBestEffort returns at once
	// when the address list did not change, which is what keeps an unrelated
	// save off the sockets.
	//
	// SOLO ONLY, for the reason the startup apply gives.
	if cfg.SoloMode {
		setMgr.Subscribe(func(s *settings.Snapshot) {
			addrs, err := settings.ExtraListenAddresses(s)
			if err != nil {
				slog.Warn("the stored extra listen addresses could not be read; the served addresses are unchanged",
					"error", err)
				return
			}
			listeners.ApplyBestEffort(addrs)
		})
	}

	hubServer := &Server{
		hasher:            hasher,
		cfg:               cfg,
		store:             st,
		keystore:          ks,
		settings:          setMgr,
		idpHandler:        idpHandler,
		oauthStates:       oauthStates,
		pendingSignups:    pendingSignups,
		webauthnSessions:  webauthnSessions,
		deviceAuths:       deviceAuths,
		server:            server,
		listeners:         listeners,
		listenerErrs:      listenerErrs,
		localLns:          localLns,
		localListenURLs:   localListenURLs,
		bridgeListener:    bridgeListener,
		statePath:         statePath,
		cancelHandlers:    cancelHandlers,
		shutdownCh:        shutdownCh,
		leaseHeld:         leaseHeld,
		credentialNotices: credentialNotices,
		servingCtx:        servingCtx,
		cancelServing:     cancelServing,
		webSockets:        webSockets,
		authContexts:      authContexts,
		workerMgr:         wMgr,
		workerConnector:   connectorSvc,
		authService:       authSvc,
		workspaceSvc:      workspaceSvc,
		crdtRegistry:      crdtRegistry,
		revocationWatcher: revWatcher,
		workerEffects:     workerEffects,
		sshSupervisor:     sshSupervisor,
		sshHostSvc:        sshHostSvc,
		directory:         directory,
		shutdownDeadline:  shutdownDeadline,
		ready:             make(chan struct{}),
	}
	// The lease is the Server's now; a failure below this point goes
	// through Serve's teardown, not the construction close.
	acquired.directory = nil
	return hubServer, nil
}

// Store returns the Hub's store for direct database access
// (e.g. for solo/dev auto-registration).
func (s *Server) Store() store.Store {
	return s.store
}

// SettingsManager returns the Hub's settings manager; the solo/dev
// launchers read instance settings through it when bringing up the local
// worker.
func (s *Server) SettingsManager() *settings.Manager {
	return s.settings
}

// PrimaryListenAddr is the TCP address a browser reaches this hub at, in the
// form --listen carries, or "" when the hub binds no TCP address at all.
//
// The launchers print it. They cannot read cfg.Listen for that any more: a
// stored extra address can widen it (127.0.0.1:4327 merged into *:4327) or
// supply the only one there is (a desktop hub, which starts with none), and a
// banner naming an address the hub no longer answers on is worse than none.
func (s *Server) PrimaryListenAddr() string {
	return s.listeners.PrimaryListenAddr()
}

// AccessURL is the address an operator should open: the public_url setting
// when it is set, otherwise one derived from the address this hub answers
// on. It is empty for a hub that binds no TCP address.
//
// The launchers print it and report it in the lifecycle status. Both inputs
// are facts this server owns, so a launcher calls this rather than gathering
// them again. The RULE that public_url wins lives once, in logging.AccessURL.
func (s *Server) AccessURL() string {
	return logging.AccessURL(
		settings.KeyPublicURL.Of(s.settings.Snapshot(context.Background())),
		s.PrimaryListenAddr())
}

// HasNonLoopbackAddress reports whether the hub answers on an address another
// machine can reach.
//
// The solo launcher asks, AFTER NewServer returns, so its exposure warning
// reads the sockets the hub actually bound rather than the --listen string. A
// stored extra address is bound by then, and that is the whole difference:
// --listen alone cannot see the address a settings row published.
func (s *Server) HasNonLoopbackAddress() bool {
	return listenset.AnyNonLoopback(s.listeners.Bound())
}

// WorkerCredentials holds the credentials for a registered worker.
type WorkerCredentials struct {
	WorkerID  string
	AuthToken string
}

// RegisterWorker creates a worker record directly in the database,
// bypassing the normal registration-key flow. This is the in-process
// path used by the solo/dev binary to auto-register a co-located worker:
// since the caller already runs inside the same process as the
// hub, presenting a bearer token to a local RPC would add no
// security. Outside solo mode, all worker registration must go
// through WorkerConnectorService.Register with a real registration key.
//
// Rows created here are flagged auto_registered. The owner's and the admin's
// deregistration paths refuse one while it is connected: the running worker
// would stop until the next launch, and re-registration on that launch would
// undo the user's action. An offline one is removable, because that is the only
// cleanup for the row that a launch leaves behind when its state file was lost.
//
// The keys are the ones the co-located Worker will present in every
// WorkerHello. The Hub pins them to the new row, exactly as Register does, so a
// later hello that presents other keys is refused.
func (s *Server) RegisterWorker(ctx context.Context, registeredBy string, keys *leapmuxv1.WorkerPublicKeys) (*WorkerCredentials, error) {
	workerID := id.Generate()
	authToken := id.Generate()

	// A worker with a blank registrant is owned by nobody: the worker's owner
	// gate would refuse its real owner for the process's life. Refuse to create it.
	registrantUID, ok := userid.New(registeredBy)
	if !ok {
		return nil, errors.New("register worker: registeredBy is required")
	}
	if err := s.store.RunInUserAuthTransaction(ctx, registrantUID, func(tx store.Store) error {
		return tx.Workers().Create(ctx, store.CreateWorkerParams{
			ID:             workerID,
			AuthTokenHash:  s.hasher.Hash(authToken),
			RegisteredBy:   registrantUID,
			AutoRegistered: true,
			PublicKeys:     store.WorkerPublicKeysFromProto(keys),
		})
	}); err != nil {
		return nil, fmt.Errorf("create worker: %w", err)
	}

	return &WorkerCredentials{
		WorkerID:  workerID,
		AuthToken: authToken,
	}, nil
}

// WorkerRegistration is what a launcher needs to decide whether its saved local
// Worker state is still usable: the row's owner and state, its pinned keys,
// and whether the saved token is accepted.
//
// It exists rather than three separate reads so a launcher cannot pair a row
// with keys from another, and so the status check it makes is the one the
// pinned row reported.
type WorkerRegistration struct {
	AuthTokenAccepted bool
	Owner             string
	Status            leapmuxv1.WorkerStatus
	PublicKeys        *leapmuxv1.WorkerPublicKeys
}

// GetWorkerRegistration returns the registration of workerID, and an error when
// the worker is unknown (or soft-deleted, which GetByID filters).
//
// It returns the owner rather than just an existence check because workers.registered_by
// is the AUTHORITY on who owns a worker -- it is NOT NULL, set at registration, and
// the fact every machine-scoped gate (the worker's owner gate) keys on. A caller that has
// the worker's id therefore never needs to source the owner from anywhere else, and
// must not: a local state file can lag or lose it, and "whoever the admin is now" is
// a different question that happens to share an answer on a fresh single-user install.
//
// The read is GetByID, not GetByIDIncludeDeleted, on purpose: the solo launcher's
// not-found branch (and RetireLocalWorker's own rationale) relies on a soft-deleted
// row reading as absent. Handing it over would send the launcher down the
// unusable-state path and rename its state file to .corrupt-*.
func (s *Server) GetWorkerRegistration(ctx context.Context, workerID, authToken string) (WorkerRegistration, error) {
	w, err := s.store.Workers().GetByID(ctx, workerID)
	if err != nil {
		return WorkerRegistration{}, err
	}
	matched, err := s.store.Workers().GetByAuthTokenHashIncludeDeleted(ctx, s.hasher.Hash(authToken))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return WorkerRegistration{}, err
	}
	accepted := err == nil && matched.ID == workerID
	return WorkerRegistration{
		AuthTokenAccepted: accepted,
		Owner:             w.RegisteredBy,
		Status:            w.Status,
		PublicKeys:        w.PublicKeys.Proto(),
	}, nil
}

// ErrNotAutoRegistered refuses a launcher mutation on a standalone Worker.
// The launcher may only retire or reissue tokens for its bundled Worker.
var ErrNotAutoRegistered = errors.New("worker was not auto-registered")

// ReissueLocalWorkerToken replaces the token of an active bundled Worker.
// This is an in-process launcher operation with the same authority as RegisterWorker.
func (s *Server) ReissueLocalWorkerToken(ctx context.Context, workerID string) (string, error) {
	worker, err := s.store.Workers().GetByIDIncludeDeleted(ctx, workerID)
	if err != nil {
		return "", err
	}
	if !worker.AutoRegistered {
		return "", ErrNotAutoRegistered
	}
	token := id.Generate()
	rows, err := s.workerConnector.RotateWorkerAuthToken(ctx, store.RotateWorkerAuthTokenParams{ID: workerID, AuthTokenHash: s.hasher.Hash(token), ExpectedAuthTokenHash: worker.AuthTokenHash})
	if err != nil {
		return "", err
	}
	if rows == 0 {
		current, readErr := s.store.Workers().GetByIDIncludeDeleted(ctx, workerID)
		if readErr != nil {
			return "", fmt.Errorf("read local worker after token replacement: %w", readErr)
		}
		if current.DeletedAt != nil {
			return "", fmt.Errorf("reissue local worker %s: %w", workerID, store.ErrNotFound)
		}
		return "", fmt.Errorf("reissue local worker %s: token changed concurrently: %w", workerID, store.ErrConflict)
	}
	return token, nil
}

// RetireLocalWorker removes the solo launcher's unusable local worker row at
// once, then runs the deregistration effects for it.
//
// A row that is already gone is a no-op -- there is nothing to retire.
func (s *Server) RetireLocalWorker(ctx context.Context, workerID string) error {
	w, err := s.store.Workers().GetByID(ctx, workerID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("read local worker %s to retire it: %w", workerID, err)
	}
	if !w.AutoRegistered {
		return fmt.Errorf("retire local worker %s: %w", workerID, ErrNotAutoRegistered)
	}
	if err := s.store.Workers().MarkDeleted(ctx, workerID); err != nil {
		return fmt.Errorf("retire local worker %s: %w", workerID, err)
	}
	s.workerEffects.Apply(ctx, workerID, w.RegisteredBy)
	return nil
}

// GetAdminUser returns the ID of the user to attribute auto-registered
// local workers to. In solo mode this is the bootstrapped solo user. In
// dev/hub mode this is the first admin user registered via the /setup
// flow; the caller gets store.ErrNotFound when no admin exists yet and
// should retry once one does.
func (s *Server) GetAdminUser(ctx context.Context) (userID string, err error) {
	if s.cfg.SoloMode {
		user, err := s.store.Users().GetByUsername(ctx, usernames.Solo)
		if err != nil {
			return "", fmt.Errorf("get solo user: %w", err)
		}
		return user.ID, nil
	}

	user, err := s.store.Users().GetFirstAdmin(ctx)
	if err != nil {
		return "", fmt.Errorf("get first admin: %w", err)
	}
	return user.ID, nil
}

// LeaseHeld closes after the Hub acquires its runtime lease and initializes
// account admission, before Serve accepts on its listeners.
// NewServer binds before Serve runs, so a bound socket alone does
// not prove that this Hub acquired its runtime lease. Solo waits for Ready,
// which also includes listener startup.
func (s *Server) LeaseHeld() <-chan struct{} {
	return s.leaseHeld
}

// Serve starts the Hub server on the listeners that NewServer pre-bound.
// It blocks until ctx is cancelled, then performs graceful shutdown.
func (s *Server) Serve(ctx context.Context) error {
	serveCtx, cancelServe := context.WithCancelCause(ctx)
	defer cancelServe(nil)

	// Register the watcher before starting listeners or other background work.
	// Without the singleton runtime lease, serving authenticated traffic would let
	// cleanup compact revocations this process did not observe.
	initializationErr := s.revocationWatcher.AcquireLease(serveCtx, s.cfg.RuntimeLeaseWait)
	if initializationErr == nil {
		initializationErr = s.authService.InitializeAccountState(serveCtx)
	}
	if err := initializationErr; err != nil {
		// Failed initialization never reaches the teardown below, so this path
		// ends the Hub's lifetime before its store closes. It is a shutdown
		// as well, so the shutdown deadline limits its waits too.
		s.shutdownDeadline.Start()
		s.cancelServing()
		s.authContexts.Stop()
		if s.sshSupervisor != nil {
			sshCtx, cancelSsh := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(sshDrainTimeout))
			_ = s.sshSupervisor.Shutdown(sshCtx)
			cancelSsh()
		}
		s.crdtRegistry.Shutdown(s.shutdownDeadline.Cap(crdtShutdownTimeout))
		watcherCloseCtx, cancelWatcherClose := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(10*time.Second))
		watcherCloseErr := s.revocationWatcher.Close(watcherCloseCtx)
		cancelWatcherClose()
		// Cancellation during lease seeding is a requested exit. SQLite can
		// report a typed SQLITE_INTERRUPT instead of wrapping context.Canceled.
		// Suppress only cancellation causes; retain independent storage and
		// teardown failures even when a stop request arrives concurrently.
		primary := fmt.Errorf("initialize hub runtime: %w", err)
		if errors.Is(serveCtx.Err(), context.Canceled) && errwrap.IsCancellationWith(err, sqlitedb.IsInterruption) {
			primary = nil
		}
		initLocalLns := append(append([]net.Listener(nil), s.localLns...), s.bridgeListener)
		return serverTeardownErrors{
			primary:        primary,
			tcpListener:    s.listeners.Close(),
			localListener:  closeServerListeners(initLocalLns),
			stateFile:      removeStateFile(s.statePath),
			httpClose:      s.server.Close(),
			watcherClose:   watcherCloseErr,
			storeClose:     s.store.Close(),
			directoryLease: s.directory.Close(),
		}.finalize()
	}

	// The lease is held. Closing here is what LeaseHeld's waiter reads.
	close(s.leaseHeld)

	// Start periodic cleanup of soft-deleted records and expired in-memory
	// ceremony state.
	s.backgroundLoops = append(s.backgroundLoops,
		cleanup.StartLoop(serveCtx, s.store),
		periodic.Start(serveCtx, periodic.Schedule{
			Interval:     5 * time.Minute,
			SkipFirstRun: true,
		}, func(context.Context) {
			now := time.Now().UTC()
			s.oauthStates.DeleteExpired(now)
			s.pendingSignups.DeleteExpired(now)
			s.webauthnSessions.DeleteExpired(now)
			s.deviceAuths.DeleteExpired(now)
		}),
	)

	// Report the periods in which this process did not run, so a suspended laptop
	// explains the expired leases, ended streams, and refused credentials that
	// follow it instead of each one being read as its own failure. Process-wide
	// and idempotent, so a solo process starting a Hub and a Worker reports each
	// pause once.
	clockjump.StartLoop(serveCtx)

	// Start the revocation watcher: publishes and consumes the durable
	// revocation stream so admin-CLI mutations land in the hub's
	// in-memory caches and channelmgr without IPC. Seed past events that
	// predate this process so the first sweep only handles fresh work.
	// WithoutCancel: renewal must keep running through the whole drain. A
	// lease that stops renewing when shutdown begins lapses while the CRDT
	// drain still writes. Watcher.Close ends the loop on every teardown path.
	s.revocationWatcher.StartLoop(context.WithoutCancel(serveCtx))

	shutdownDone := make(chan serverTeardownErrors, 1)
	go func() {
		<-serveCtx.Done()
		// The shutdown begins here. From now on every wait below and in the
		// Serve goroutine ends at the deadline, at the latest, so the store
		// close and the lease release start before it.
		s.shutdownDeadline.Start()
		logShutdownCause(serveCtx)

		// 1. Reject all new RPCs and stop background tasks.
		close(s.shutdownCh)
		s.webSockets.Close(nil)
		s.authContexts.Stop()
		if s.sshSupervisor != nil {
			// Stop new SSH connects and reconnect backoff timers while keeping
			// already-connected bridges open so SSH Workers receive the
			// graceful shutdown notification in step 2.
			s.sshSupervisor.BeginDrain()
		}

		// 2. Notify connected workers to delay reconnection, then end their
		// WebSocket streams. Both halves matter to the drain below: a notified
		// worker still holds its stream until it decides to reconnect, and the
		// drain waits on the handler that stream is parked in. This releases the
		// drain for the handlers the worker registry knows about. The handlerCtx
		// cancel below releases the handlers it does not know about.
		notifyCtx, cancelNotify := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(2*time.Second))
		s.workerMgr.NotifyShutdownAndFence(notifyCtx, 10)
		cancelNotify()

		// 3. Cancel every in-flight handler the per-registry teardown above did
		// not reach, then drain what is left. handlerCtx is the BaseContext of
		// the http.Server, so cancelling it cascades to r.Context() for every
		// in-flight request (HTTP/1.1 and h2c). handlerGrace lets short handlers
		// finish on their own before the forced unwind, so a quick store read is
		// not cut off; only a handler parked past the grace (e.g. a mux route on
		// unlimited outbound I/O) is cancelled. This is the structural limit
		// FenceAll cannot express, since FenceAll only reaches handlers the
		// worker registry knows about.
		//
		// The shutdown deadline caps the grace and the drain below alike. With
		// less than handlerGrace left, both end at the deadline, and the drain
		// gets no time after the forced cancellation: the deadline wins over
		// the gap that TestShutdownTimeoutsAreOrdered keeps between the two.
		graceTimer := time.AfterFunc(s.shutdownDeadline.Cap(handlerGrace), s.cancelHandlers)
		defer graceTimer.Stop()

		// Drain in-flight HTTP requests, then force-close any connections
		// the drain left behind. On Windows each accepted named-pipe
		// connection is its own pipe instance; if any survive, the next
		// ListenPipe with FILE_FLAG_FIRST_PIPE_INSTANCE on the same name
		// fails with ERROR_ACCESS_DENIED.
		//
		// http.Server.Close() only iterates net/http's activeConn map. Every
		// WebSocket upgrade hijacks its connection and removes it from that
		// map, including the Worker stream and both browser routes. The HTTP
		// drain therefore cannot join those handlers. locallisten.CloseAccepted
		// closes underlying pipe handles through the listener's own tracking,
		// the only level that sees every connection that listener accepted.
		//
		// This is a safeguard, not the primary teardown. Worker fencing and
		// browser lease teardown above end established streams, and the
		// WebSocket gate below joins their handlers. This also catches a
		// socket hijacked before its lease or registry entry existed. TCP
		// needs no equivalent: a lingering accepted TCP connection does not
		// block rebinding its port, whereas a surviving named-pipe instance
		// blocks the next ListenPipe(FILE_FLAG_FIRST_PIPE_INSTANCE).
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(httpDrainTimeout))
		defer cancel()
		httpShutdownErr := s.server.Shutdown(shutdownCtx)
		httpCloseErr := s.server.Close()
		for _, ln := range s.localLns {
			locallisten.CloseAccepted(ln)
		}
		if s.bridgeListener != nil {
			s.bridgeListener.CloseAccepted()
		}
		// CloseAccepted reached the sockets net/http lost with the hijack.
		// Cancel what remains -- a handler admitted before the gate closed
		// can still hold a lease, because bind derives from r.Context(),
		// whose parent is BaseContext -- and then join every WebSocket
		// handler, so none reads the store after it closes.
		s.cancelHandlers()
		s.webSockets.Drain(s.shutdownDeadline.Cap(webSocketDrainTimeout),
			"hub: websocket handler drain timed out during shutdown; abandoning hijacked handlers")

		// 4. Shut down the SSH supervisor after the HTTP server and hijacked
		// WebSocket handlers have drained, joining all supervisor goroutines
		// before CRDT and store teardown.
		if s.sshSupervisor != nil {
			sshDrainCtx, cancelSshDrain := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(sshDrainTimeout))
			_ = s.sshSupervisor.Shutdown(sshDrainCtx)
			cancelSshDrain()
		}

		shutdownDone <- serverTeardownErrors{
			httpShutdown:   httpShutdownErr,
			httpClose:      httpCloseErr,
			storeClose:     nil,
			directoryLease: nil,
		}
	}()

	// The TCP listeners are a SET that changes while the hub runs, so their
	// goroutines and their fan-in belong to it: it starts one per listener
	// here, starts another whenever a settings write adds an address, and
	// filters out the returns caused by its own deliberate closes. Only a
	// listener that stopped without being asked to reaches listenerErrs.
	//
	// The local IPC listeners stay here, served directly. They are bound once
	// and never rebound, so they need none of that machinery. Each Serve return
	// still lands on localErrCh, so the first fault tears the hub down and the
	// drain below gathers the rest.
	s.listeners.Serve()
	localTotal := len(s.localLns)
	if s.bridgeListener != nil {
		localTotal++
	}
	localErrCh := make(chan error, localTotal)
	for _, ln := range s.localLns {
		go func(ln net.Listener) { localErrCh <- s.server.Serve(ln) }(ln)
	}
	if s.bridgeListener != nil {
		go func(ln net.Listener) { localErrCh <- s.server.Serve(ln) }(s.bridgeListener)
	}
	// Start auto-connect for saved SSH hosts AFTER the bridge listener is
	// serving, and track the startup sweep in backgroundLoops so shutdown joins
	// it before closing the store.
	if s.sshHostSvc != nil {
		autoConnectDone := make(chan struct{})
		s.backgroundLoops = append(s.backgroundLoops, autoConnectDone)
		go func() {
			defer close(autoConnectDone)
			s.sshHostSvc.StartAutoConnect(serveCtx)
		}()
	}

	if bound := s.listeners.Bound(); len(bound) > 0 {
		slog.Info("hub listening", "listen", boundAddressesForLog(bound), "local", s.localListenURLs)
	} else {
		slog.Info("hub listening", "local", s.localListenURLs)
	}

	// Required initialization is complete and serving has begun: the
	// database is open and migrated, the runtime lease is held, every
	// listener of the bind set answers, and the revocation cursor is
	// seeded. This -- not the bound socket a probe can reach earlier --
	// is the Hub's readiness.
	close(s.ready)

	var teardownErrs serverTeardownErrors
	localsHeard := 0
	recordLocalResult := func(err error) {
		localsHeard++
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return
		}
		teardownErrs.localListener = errors.Join(teardownErrs.localListener, fmt.Errorf("serve: %w", err))
	}
	select {
	case err := <-localErrCh:
		recordLocalResult(err)
		cancelServe(err)
	case err := <-s.listenerErrs:
		teardownErrs.tcpListener = errors.Join(teardownErrs.tcpListener, err)
		cancelServe(err)
	case err := <-s.revocationWatcher.Errors():
		teardownErrs.primary = fmt.Errorf("revocation watcher failed: %w", err)
		cancelServe(err)
	case <-serveCtx.Done():
	}

	// Shutdown closes every listener. Drain their results before releasing
	// the store so no handler can race a closed database. The select above
	// consumed at most one local result; the rest are read here.
	for localsHeard < localTotal {
		recordLocalResult(<-localErrCh)
	}
	// The set's goroutines end when Shutdown closes their listeners; Close
	// waits for every one of them, so no handler outlives the store below.
	teardownErrs.tcpListener = errors.Join(teardownErrs.tcpListener, s.listeners.Close())
	// With the listeners released, the state file would claim a hub that is no
	// longer running; it goes beside them.
	teardownErrs.stateFile = removeStateFile(s.statePath)

	// 5. Wait for the shutdown goroutine to complete.
	shutdownErrs := <-shutdownDone
	teardownErrs.httpShutdown = shutdownErrs.httpShutdown
	teardownErrs.httpClose = shutdownErrs.httpClose

	// Join the periodic loops before anything closes the store: a pass in
	// flight reads it through every one of its steps. The loops stop when
	// serveCtx ended, and run skips its remaining steps once it did, so this
	// wait is the pass that already started.
	joinLoops(s.shutdownDeadline.Cap(backgroundLoopDrainTimeout), s.backgroundLoops)

	// Join the detached credential-notice emails: each is capped at
	// service.CredentialNoticeTimeout on its own detached budget, and the
	// notice a mint just queued is the one an exit in this window would
	// lose. The budget below is that send budget plus a scheduling margin,
	// so one full SMTP exchange fits.
	s.credentialNotices.Wait(s.shutdownDeadline.Cap(service.CredentialNoticeJoinTimeout),
		"hub: credential notice sends did not finish in the shutdown budget; abandoning the emails")

	// 5b. End the hub's own lifetime context: every piece of detached work it
	// carries, such as the refresh flight and the bearer-validation flight,
	// ends here, so none of it reads the store the steps below close.
	s.cancelServing()

	// 6. Stop CRDT lifecycle drains and managers while their journal store is
	// still available.
	s.crdtRegistry.Shutdown(s.shutdownDeadline.Cap(crdtShutdownTimeout))

	// 7. Stop the watcher before removing its durable cursor, then close the
	// store. A context with a deadline stops a broken backend from hanging shutdown.
	// The deadline limits only the wait for the watcher's loop: the release of
	// the runtime lease is a write, and Close gives it a limit of its own
	// even when this context has already ended.
	watcherCloseCtx, cancelWatcherClose := context.WithTimeout(context.Background(), s.shutdownDeadline.Cap(10*time.Second))
	teardownErrs.watcherClose = s.revocationWatcher.Close(watcherCloseCtx)
	cancelWatcherClose()
	// A watcher lease-loss can race a listener error into the select above; when
	// the listener case wins, the fatal watcher cause is left buffered in Errors()
	// and would otherwise be discarded, leaving the aggregate reporting only the
	// listener error and the watcher's separate Close() error -- not the lease-loss
	// that is the most process-fatal cause. Close has now drained the watcher's
	// goroutines, so any pending fatal is available; fold it in.
	teardownErrs.foldPendingListenerError(s.listenerErrs)
	teardownErrs.foldPendingWatcherError(s.revocationWatcher.Errors())
	teardownErrs.storeClose = s.store.Close()
	// The lease releases after the store it guards closed, exactly as
	// the construction-failure path orders it.
	teardownErrs.directoryLease = s.directory.Close()
	return teardownErrs.finalize()
}

// logShutdownCause reports why the Hub stops, at the moment it decides to.
//
// Every cancelServe call site passes a cause, and without this the log could not
// tell them apart: a user bug report showed "hub shutting down..." reading
// identically for an ordinary Ctrl-C and for a fatal revocation-watcher failure,
// with the real reason surfacing only much later, folded into the aggregate
// error Serve returns. An operator reading forward saw a Hub stop for no stated
// reason.
//
// A plain cancellation is an exit somebody asked for and carries nothing worth a
// field, so it keeps the bare line it always had.
func logShutdownCause(serveCtx context.Context) {
	if cause := context.Cause(serveCtx); cause != nil && !errors.Is(cause, context.Canceled) {
		slog.Error("hub shutting down after a fatal error", "cause", cause)
		return
	}
	slog.Info("hub shutting down...")
}

// foldPendingListenerError folds a still-buffered TCP listener fault into
// tcpListener. Serve's teardown select consumes exactly ONE of its cases, so a
// listener that died on its own while another cause was also ready leaves its
// error unread in the buffered channel -- and unlike the local listener, which
// the drain below it reads, nothing else ever reads this one. The aggregate
// then reports the winning cause and says nothing about the address the hub
// stopped answering on. This is a non-blocking drain, and a no-op when the
// select already consumed the fault or none occurred.
func (e *serverTeardownErrors) foldPendingListenerError(listenerErrs <-chan error) {
	select {
	case listenerErr := <-listenerErrs:
		if listenerErr != nil {
			e.tcpListener = errors.Join(e.tcpListener, listenerErr)
		}
	default:
	}
}

// foldPendingWatcherError folds a still-buffered fatal watcher error into
// primary. Serve's teardown select consumes exactly one of {listener error,
// watcher error, ctx-done}; a watcher lease-loss racing a listener error is left
// unread in the buffered Errors() channel, so the aggregate would otherwise drop
// the most process-fatal cause. This is a non-blocking drain: it is a no-op when
// the select already consumed the watcher error (primary set), when the store
// construction/seed path set primary, or when no fatal occurred.
func (e *serverTeardownErrors) foldPendingWatcherError(watcherErrors <-chan error) {
	if e.primary != nil {
		return
	}
	select {
	case watcherErr := <-watcherErrors:
		if watcherErr != nil {
			e.primary = fmt.Errorf("revocation watcher failed: %w", watcherErr)
		}
	default:
	}
}

// serverTeardownErrors is the single error boundary for acquired Hub
// resources. Construction failures, watcher startup failures, and normal
// runtime shutdown all populate the resources they owned so no cleanup error
// is silently dropped.
type serverTeardownErrors struct {
	primary        error
	tcpListener    error
	localListener  error
	stateFile      error
	httpShutdown   error
	httpClose      error
	watcherClose   error
	storeClose     error
	directoryLease error
}

func (e serverTeardownErrors) finalize() error {
	return errors.Join(
		e.primary,
		errwrap.Wrap(e.tcpListener, "TCP listener"),
		errwrap.Wrap(e.localListener, "local listener"),
		errwrap.Wrap(e.stateFile, "remove state file"),
		errwrap.Wrap(e.httpShutdown, "shut down HTTP server"),
		errwrap.Wrap(e.httpClose, "force-close HTTP server"),
		errwrap.Wrap(e.watcherClose, "close revocation watcher"),
		errwrap.Wrap(e.storeClose, "close store"),
		errwrap.Wrap(e.directoryLease, "release the data directory lease"),
	)
}

// acquiredResources tracks the Hub resources NewServer acquired so far, so
// a construction failure closes exactly what was opened and aggregates every
// cleanup error.
//
// NewServer keeps ONE of these and records each resource as it is obtained, so a
// failure site says only "close whatever is open" (`acquired.close(err)`) rather
// than restating the subset it believes is open. Re-listing the subset per site
// made every new acquisition step -- or any reordering of the existing ones -- a
// silent chance to leak a listener or a store handle by forgetting to extend the
// sites below it; the accumulator can only ever describe what was actually
// acquired. Nil fields are no-ops.
//
// It covers EVERY resource NewServer acquires, not just the cheap ones. The two
// that hold goroutines -- the auth-context registry and the CRDT registry -- were
// hand-closed at the one failure site that happened to sit below them, which is the
// same "remember to extend the sites below" trap in miniature: a new acquired.close
// site added after them would have leaked both.
type acquiredResources struct {
	// tcpLns are the base listeners BEFORE the listener set exists to own them.
	// NewServer clears them and sets listeners at the handover, so the two are
	// never both populated and a socket is never closed twice.
	tcpLns         []net.Listener
	listeners      *listenerSet
	localLns       []net.Listener
	bridgeListener *pipeListener
	// statePath is the state file this construction wrote, empty until it did.
	// A construction that never wrote removes nothing: see removeStateFile.
	statePath      string
	store          store.Store
	authContexts   *auth.AuthContextRegistry
	crdtRegistry   *crdt.Registry
	sshSupervisor  *sshworker.Supervisor
	cancelHandlers context.CancelFunc
	cancelServing  context.CancelFunc
	// directory is the data-directory lease the construction owns until
	// it succeeds. The SERVER owns it afterwards, so a successful
	// construction clears it here and Serve releases it instead.
	directory *lifecycle.DirectoryLease
}

// close releases the acquired resources, joining the primary construction
// error with every cleanup error.
//
// Order mirrors reverse acquisition: the subsystems that hold goroutines and
// live state come down before the store they read through, which comes down before
// the listeners.
func (r acquiredResources) close(primary error) error {
	if r.sshSupervisor != nil {
		sshCtx, cancelSsh := context.WithTimeout(context.Background(), sshDrainTimeout)
		_ = r.sshSupervisor.Shutdown(sshCtx)
		cancelSsh()
	}
	if r.crdtRegistry != nil {
		r.crdtRegistry.Shutdown(crdtShutdownTimeout)
	}
	if r.authContexts != nil {
		r.authContexts.Stop()
	}
	if r.cancelHandlers != nil {
		r.cancelHandlers()
	}
	if r.cancelServing != nil {
		r.cancelServing()
	}
	allLocalLns := append([]net.Listener(nil), r.localLns...)
	if r.bridgeListener != nil {
		allLocalLns = append(allLocalLns, r.bridgeListener)
	}
	return serverTeardownErrors{
		primary:       primary,
		storeClose:    closeStore(r.store),
		localListener: closeServerListeners(allLocalLns),
		stateFile:     removeStateFile(r.statePath),
		tcpListener:   errors.Join(closeServerListeners(r.tcpLns), closeListenerSet(r.listeners)),
		// The lease releases after the storage it guards closed.
		directoryLease: r.directory.Close(),
	}.finalize()
}

// validateHubLease states what NewServer accepts as its directory lease:
// a live lease for the Hub component over this configuration's data
// directory. Anything else is refused before a listener binds or a store
// opens, so no half-constructed server ever holds a foreign lease.
func validateHubLease(cfg *config.Config, directory *lifecycle.DirectoryLease) error {
	if directory == nil {
		return errors.New("hub: NewServer requires the data directory's lease")
	}
	if directory.Closed() {
		return errors.New("hub: NewServer received a closed lease; acquire a fresh one")
	}
	if directory.Mode() != lifecycle.RoleHub {
		return fmt.Errorf("hub: NewServer requires the hub component's lease, not %s", directory.Mode())
	}
	canonical, err := lifecycle.CanonicalDir(cfg.DataDir)
	if err != nil {
		return err
	}
	if directory.Path() != canonical {
		return fmt.Errorf("hub: the lease holds %s, not the configured data directory %s", directory.Path(), canonical)
	}
	return nil
}

func closeListenerSet(set *listenerSet) error {
	if set == nil {
		return nil
	}
	return set.Close()
}

func closeStore(st store.Store) error {
	if st == nil {
		return nil
	}
	return st.Close()
}

func closeServerListeners(listeners []net.Listener) error {
	var errs []error
	for _, listener := range listeners {
		if listener == nil {
			continue
		}
		// Return the raw error; finalize() adds the "TCP listener" / "local
		// listener" prefix, mirroring closeStore so every teardown error reads
		// at a single depth instead of nesting ("TCP listener: close: <err>").
		errs = append(errs, listener.Close())
	}
	return errors.Join(errs...)
}
