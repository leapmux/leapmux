package controlipc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"

	"log/slog"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// DelegationLifecycle is the worker-side hook the IPC factory uses to
// pin the per-user delegation-token slot for the lifetime of a spawn.
// Implemented by *crossworker.DelegationStore. Splitting it from
// DelegationProvider keeps the per-call mint API independent from the
// spawn-bookkeeping API and lets the factory be wired with a nil lifecycle
// in tests / minimal configurations without forcing
// crossworker.DelegationStore in.
//
// Acquire holds one reference for the user. The mint reads the tab identity
// from the Worker's live inventory; concurrent spawns share the cached bearer.
type DelegationLifecycle interface {
	Acquire(userID userid.UserID)
	Release(ctx context.Context, userID userid.UserID) error
}

// releaseRevokeTimeout caps the hub call we make from the cleanup
// goroutine. Spawn cleanups need to return promptly; the delegation
// row will expire on its own if the revoke RPC doesn't land in time.
const releaseRevokeTimeout = 5 * time.Second

// Factory implements service.ControlIPCFactory by minting a per-agent
// (or per-terminal) socket + token, wiring it into a Router that knows
// how to talk to the local dispatcher, sibling workers via
// crossworker.Client, and the hub via a hub-bound HTTP client.
type Factory struct {
	// SocketDir is the absolute private directory for Unix control sockets.
	// PrepareSocketDirectory sets it for production. Configure the factory before
	// its first spawn; configuration must remain unchanged while it serves.
	SocketDir   string
	WorkerID    string
	Dispatcher  *channel.Dispatcher
	CrossWorker *crossworker.Client
	HubBridge   HubBridge
	HubStreams  HubStreamer
	// Streams is the worker service.Service wearing its ReleaseLocalStream
	// hat. The router uses it to retire the event subscriptions a local-IPC
	// dispatch leaves behind.
	Streams LocalStreams
	// ArtifactRelayRefusal verifies the tab on this Worker before a relay.
	ArtifactRelayRefusal func(context.Context, channel.Caller) *channelwire.RPCError
	// CallSource is service.Service.CallSource. The router states the source of
	// each call to a sibling Worker with it. nil turns these calls off.
	CallSource CallSourceFunc
	// LocalTunnels is the worker service.Service wearing its DialLocalTunnel
	// hat. The router dials a tunnel target of this Worker through it. nil
	// answers Unimplemented for a tunnel to this Worker.
	LocalTunnels LocalTunnelDialer
	// TabTunnels is the store of the tunnel sessions that the processes of
	// the tabs open. Every socket of the factory registers its sessions in
	// it. nil turns the tunnel methods of the sockets off.
	TabTunnels *service.TabTunnelStore
	// Lifetime ends when the Worker starts to stop. Every socket of the factory
	// takes it as Options.Lifetime, so a stop of the Worker ends each tunnel
	// session of a tab with the reason `worker_stopping`. nil never ends.
	Lifetime context.Context

	// Delegation pins the per-user bearer slot for the lifetime of every
	// spawn so the last referencing close hits the hub revoke endpoint
	// instead of leaving the row to expire. nil is allowed (tests) and
	// disables the revoke-on-close path.
	Delegation DelegationLifecycle

	// OwnerUsername answers the username Whoami reports for a token's user:
	// the worker owner's username when the user is the owner, "" otherwise.
	// It is the worker service's OwnerUsername, read at every Whoami so a
	// spawned process sees a rename. nil is allowed (tests) and reports "".
	OwnerUsername func(userid.UserID) string
	// HubURL is the Hub URL this Worker connects to; reported by Whoami when set.
	HubURL string

	mu        sync.Mutex
	directory *SocketDirectory
	// cliDirectory holds the link to the CLI that serves this Worker, which
	// every spawn advertises as LEAPMUX_CONTROL_CLI. It stays nil until
	// PrepareCLIDirectory succeeds, and while it is nil, spawns advertise no
	// CLI.
	cliDirectory   *CLIDirectory
	preparationErr error
	started        bool
	prepared       bool
	closed         bool
	servers        map[*Server]func()
	closeOnce      sync.Once
	closeErr       error
}

// HubBridge is the subset of hub-side calls the IPC router needs.
//
// **Why an adapter instead of extending `internal/worker/hub/client.go`
// directly?** The plan originally proposed teaching the worker's hub
// client to switch between the worker's own AuthToken and a
// per-user delegation bearer per-call. That would have
// pushed delegation-token plumbing into the long-lived registration /
// channel-handler client whose lifetime is process-scoped. Putting it
// behind a narrow interface here keeps:
//
//  1. The user-scoped path (CallHub here, StreamHub in HubStreamer)
//     separate from the worker-self-scoped registration path. Either
//     side can evolve without touching the other.
//  2. The delegation-bearer minting + caching localised to one
//     adapter (`internal/worker/crossworker/delegation.go`) the IPC
//     Factory wires up at spawn time, instead of leaking through
//     hub.Client's API.
//  3. Tests free to stub the bridge without standing up the real
//     worker→hub registration loop.
//
// The trade-off: anyone reading hub/client.go sees only the
// worker-self-scoped paths. The HubBridge adapter that the spawned
// agent actually goes through lives in this package next to the rest
// of the IPC dispatch, with `hubBridgeAdapter` translating
// `HubClient.CallInner(userID, ...)` calls into `CallHub(userID, ...)`
// delegation-bearer-authenticated requests.
type HubBridge interface {
	CallHub(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error)
}

// spawnCommon carries the union of fields AgentSpawning and
// TerminalSpawning need to build the per-spawn IPC server. The two
// exported entrypoints project their service-package input into this
// shape so the listen/acquire/cleanup wiring is in one place.
type spawnCommon struct {
	ResumeAuthority service.ResumeAuthority `json:"-"`
	UserID          userid.UserID
	WorkerID        string
	// SocketID identifies the spawned entity's socket. A quake terminal has
	// no TabID, so its own identity must determine the socket path.
	SocketID string
	// TabID is the tab the spawn ADVERTISES as ambient, which every
	// `leapmux control` command resolves through the hub's LocateTab. Empty
	// when there is no such tab; EnvVars then omits LEAPMUX_CONTROL_TAB_ID.
	TabID           string
	TabType         leapmuxv1.TabType
	ControlLaunchID string
	WorkingDir      string
	AgentProvider   string
	Agents          []channel.CallingAgent
	Run             *leapmuxv1.CallingRun
}

func (f *Factory) spawn(socketKind SocketKind, sc spawnCommon) ([]string, func(), error) {
	// The identity is typed all the way from the channel session, so a blank one
	// is already a compile-time impossibility at every call site. This is the
	// residual zero-value guard, and it is FATAL rather than degrading: a spawn
	// that cannot name its user must not start as nobody. See ErrMissingIdentity.
	if sc.UserID.IsZero() {
		return nil, nil, service.ErrMissingIdentity
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, nil, errors.New("control IPC factory is closed")
	}
	if f.preparationErr != nil {
		return nil, nil, f.preparationErr
	}
	if f.directory != nil && f.SocketDir != f.directory.Path() {
		return nil, nil, errors.New("control IPC socket directory differs from its prepared namespace")
	}
	f.started = true
	if runtime.GOOS != "windows" {
		if !filepath.IsAbs(f.SocketDir) {
			return nil, nil, fmt.Errorf("controlipc: socket directory must be absolute, got %q", f.SocketDir)
		}
		if err := atomicfile.MkdirAllPrivate(f.SocketDir); err != nil {
			return nil, nil, fmt.Errorf("controlipc: prepare socket directory %s: %w", f.SocketDir, err)
		}
	}
	socketURL := SocketURL(f.SocketDir, sc.WorkerID, socketKind, sc.SocketID)
	token := MintToken()
	tokenInfo := TokenInfo{
		ResumeAuthority: sc.ResumeAuthority,
		UserID:          sc.UserID,
		WorkerID:        sc.WorkerID,
		TabID:           sc.TabID,
		TabType:         sc.TabType,
		ControlLaunchID: sc.ControlLaunchID,
		WorkingDir:      sc.WorkingDir,
		AgentProvider:   sc.AgentProvider,
		Agents:          sc.Agents,
		Run:             sc.Run,
	}
	// Derived from the socket KIND rather than carried as another spawnCommon
	// field, because SocketID already IS the spawned entity's own id -- so for
	// a terminal spawn the two cannot disagree, and an agent spawn cannot set
	// it by mistake. See TokenInfo.TerminalID.
	if socketKind == SocketKindTerminal {
		tokenInfo.TerminalID = sc.SocketID
	}
	router := f.newRouter(sc.UserID)
	srv, err := Listen(Options{
		SocketURL:     socketURL,
		Token:         token,
		TokenInfo:     tokenInfo,
		Router:        router,
		OwnerUsername: f.OwnerUsername,
		HubURL:        f.HubURL,
		TabTunnels:    f.TabTunnels,
		Lifetime:      f.Lifetime,
	})
	if err != nil {
		return nil, nil, err
	}
	if f.Delegation != nil {
		f.Delegation.Acquire(sc.UserID)
	}
	cleanup := f.makeCleanup(socketKind, sc, srv)
	if f.servers == nil {
		f.servers = make(map[*Server]func())
	}
	f.servers[srv] = cleanup
	return EnvVars(socketURL, token, tokenInfo, f.cliDirectory.Executable()), cleanup, nil
}

// AgentSpawning satisfies service.ControlIPCFactory.
func (f *Factory) AgentSpawning(info service.AgentSpawnInfo) ([]string, func(), error) {
	return f.spawn(SocketKindAgent, spawnCommon{
		ResumeAuthority: info.ResumeAuthority,
		UserID:          info.UserID,
		WorkerID:        info.WorkerID,
		SocketID:        info.TabID,
		TabID:           info.TabID,
		TabType:         leapmuxv1.TabType_TAB_TYPE_AGENT,
		ControlLaunchID: info.ControlLaunchID,
		WorkingDir:      info.WorkingDir,
		AgentProvider:   info.AgentProvider,
		Agents:          info.Agents,
	})
}

// TerminalSpawning satisfies service.ControlIPCFactory.
//
// A terminal TAB advertises itself as the ambient tab. A QUAKE terminal
// advertises NO TAB: LEAPMUX_CONTROL_TAB_ID exists to be resolved through the
// hub's LocateTab, and a quake terminal has no CRDT tab for the hub to find --
// so its own id would resolve to `not_found`, and any OTHER tab in its
// directory would be a target the user never chose. Both env vars are simply
// omitted, and a command that acts on a tab asks for --tab-id.
//
// What the panel keeps is its own identity: LEAPMUX_CONTROL_TERMINAL_ID gives
// the shell (see TokenInfo.TerminalID), and WORKER_ID + WORKING_DIR are what
// `terminal quake ...` needs, so those still run with no flags.
//
// The SOCKET stays keyed on the terminal's own id either way -- see
// spawnCommon.SocketID.
func (f *Factory) TerminalSpawning(info service.TerminalSpawnInfo) ([]string, func(), error) {
	tabID, tabType, launchID := info.TabID, leapmuxv1.TabType_TAB_TYPE_TERMINAL, info.ControlLaunchID
	if info.IsQuake {
		tabID, tabType, launchID = "", leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, ""
	}
	return f.spawn(SocketKindTerminal, spawnCommon{
		UserID:          info.UserID,
		WorkerID:        info.WorkerID,
		SocketID:        info.TabID,
		TabID:           tabID,
		TabType:         tabType,
		ControlLaunchID: launchID,
		WorkingDir:      info.WorkingDir,
		Agents:          info.Agents,
		Run:             info.Run,
	})
}

// makeCleanup builds the spawn-teardown function: close the local
// listener, then drop the delegation refcount (which revokes the
// hub-side row when this was the last referencing spawn for the user).
//
// The revoke runs synchronously with a short timeout — failures here
// are non-fatal because the row's TTL bounds the worst-case lifetime,
// but logging makes silent revoke leaks observable.
//
// It closes over the whole spawnCommon rather than the two fields it reads:
// they both come from the same spawn, and re-listing them as bare parameters
// invites a caller to pass one spawn's user with another's tab.
// The attribute NAME comes from the socket kind (see SocketKind.logKey), so an
// agent spawn cannot be logged under "terminal_id". Its VALUE is SocketID, the
// spawn's own entity: a quake terminal has no advertised TabID, so logging
// TabID would omit the identity of the terminal being stopped.
func (f *Factory) makeCleanup(socketKind SocketKind, sc spawnCommon, srv *Server) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			if err := srv.Close(); err != nil {
				slog.Warn("remote IPC close failed", socketKind.logKey(), sc.SocketID, "error", err)
			}
			f.mu.Lock()
			delete(f.servers, srv)
			f.mu.Unlock()
			if f.Delegation != nil {
				ctx, cancel := context.WithTimeout(context.Background(), releaseRevokeTimeout)
				defer cancel()
				if err := f.Delegation.Release(ctx, sc.UserID); err != nil {
					slog.Warn("delegation release failed", socketKind.logKey(), sc.SocketID, "user_id", sc.UserID, "error", err)
				}
			}
		})
	}
}

// RewriteCallingAgent updates the caller ancestry of this owner's live child processes.
func (f *Factory) RewriteCallingAgent(owner userid.UserID, workerID, sourceID string, replacement channel.CallingAgent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for server := range f.servers {
		server.tokens.RewriteCallingAgent(owner, workerID, sourceID, replacement)
	}
}

// HoldDelegation takes one reference on userID's delegation and returns the
// release, so a caller that retires a spawn and mints its replacement keeps the
// reference count off zero across the swap.
//
// Without it that count reaches zero for a user whose only live spawn is the one
// being replaced, and Release revokes the token through a blocking call to the
// hub -- inside the per-tab lifecycle lock -- after which the next call from the
// relaunched tab pays a second round trip to mint a fresh one.
func (f *Factory) HoldDelegation(userID userid.UserID) func() {
	if f.Delegation == nil || userID.IsZero() {
		return func() {}
	}
	f.Delegation.Acquire(userID)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), releaseRevokeTimeout)
		defer cancel()
		if err := f.Delegation.Release(ctx, userID); err != nil {
			slog.Warn("delegation release failed after a spawn swap", "user_id", userID, "error", err)
		}
	}
}

// newRouter builds a router scoped to userID.
func (f *Factory) newRouter(userID userid.UserID) *Router {
	r := &Router{
		WorkerID:             f.WorkerID,
		UserID:               userID,
		HubStreams:           f.HubStreams,
		Streams:              f.Streams,
		ArtifactRelayRefusal: f.ArtifactRelayRefusal,
		CallSource:           f.CallSource,
		LocalTunnels:         f.LocalTunnels,
	}
	if f.Dispatcher != nil {
		r.LocalDispatcher = dispatcherAdapter{f.Dispatcher}
	}
	// A nil *crossworker.Client in an interface value is not a nil interface,
	// so both sibling fields stay nil without a client. Sibling tunnels are
	// then off, as sibling calls are, and a tunnel to this Worker still works.
	if f.CrossWorker != nil {
		r.CrossWorker = crossWorkerAdapter{f.CrossWorker}
		r.SiblingTunnels = siblingTunnelAdapter{f.CrossWorker}
	}
	if f.HubBridge != nil {
		r.Hub = hubBridgeAdapter{f.HubBridge}
	}
	return r
}

// dispatcherAdapter satisfies LocalDispatcher.
type dispatcherAdapter struct{ d *channel.Dispatcher }

func (a dispatcherAdapter) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	a.d.DispatchWith(ctx, caller, req, w)
}

// crossWorkerAdapter satisfies CrossWorkerClient.
type crossWorkerAdapter struct{ c *crossworker.Client }

func (a crossWorkerAdapter) CallInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	return a.c.CallInner(ctx, targetWorkerID, userID, req)
}

func (a crossWorkerAdapter) StreamInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, bindCtrl func(channel.StreamController)) error {
	return a.c.StreamInner(ctx, targetWorkerID, userID, req, onMsg, bindCtrl)
}

// siblingTunnelAdapter satisfies SiblingTunnelOpener.
type siblingTunnelAdapter struct{ c *crossworker.Client }

func (a siblingTunnelAdapter) OpenTunnelSession(ctx context.Context, userID userid.UserID, target service.TabTunnelTarget) (service.TabTunnelSession, error) {
	session, err := a.c.OpenTunnelSession(ctx, target.WorkerID, userID)
	if err != nil {
		// A nil interface, never the typed nil *crossworker.TunnelSession:
		// the caller would read it as a session.
		return nil, err
	}
	return siblingTunnelSession{session: session, target: target}, nil
}

// siblingTunnelSession is the service.TabTunnelSession of a sibling Worker:
// one dedicated channel, and the one target that its connections dial.
type siblingTunnelSession struct {
	session *crossworker.TunnelSession
	target  service.TabTunnelTarget
}

func (s siblingTunnelSession) Dial(ctx context.Context) (service.TabTunnelConn, error) {
	conn, err := s.session.Dial(ctx, s.target.Addr, s.target.Port)
	if err != nil {
		// A nil interface, never the typed nil *tunnel.Conn.
		return nil, err
	}
	return conn, nil
}

func (s siblingTunnelSession) Done() <-chan struct{} { return s.session.Done() }

func (s siblingTunnelSession) Close() { s.session.Close() }

// hubBridgeAdapter satisfies HubClient. The user id is forwarded verbatim --
// it is the whole scope the hub validates on /worker/delegation-tokens/mint.
type hubBridgeAdapter struct{ b HubBridge }

func (a hubBridgeAdapter) CallInner(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error) {
	return a.b.CallHub(ctx, userID, procedure, payload)
}

// PrepareSocketDirectory acquires and sweeps the selected namespace before the
// factory serves a spawn. A refusal remains attached to every later spawn.
func (f *Factory) PrepareSocketDirectory(dataDir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.started || f.prepared {
		return errors.New("control IPC directory must be prepared once before spawning")
	}
	f.prepared = true
	directory, err := PrepareSocketDirectory(dataDir)
	if err == nil {
		err = directory.Sweep()
	}
	if err != nil {
		f.preparationErr = errors.Join(err, directory.Close())
		return f.preparationErr
	}
	f.directory = directory
	f.SocketDir = directory.Path()
	f.preparationErr = nil
	return nil
}

// PrepareCLIDirectory links executable, the program that serves
// `leapmux control` for this Worker, into a directory of this Worker process
// in the run directory of dataDir (see CLIDirectory). Each later spawn then
// advertises the link as LEAPMUX_CONTROL_CLI, and the spawn path puts its
// directory first on PATH (see controlenv.Apply). Close removes the directory.
//
// A failure is not fatal: the spawns keep their remote control and advertise
// no CLI. Call it once, before the first spawn. It holds the factory mutex
// while it works, so a second call cannot remove the directory of the first as
// one that an ended process left.
func (f *Factory) PrepareCLIDirectory(dataDir, executable string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.started || f.cliDirectory != nil {
		return errors.New("control CLI directory must be prepared once before spawning")
	}
	directory, err := PrepareCLIDirectory(dataDir, executable)
	if err != nil {
		return err
	}
	f.cliDirectory = directory
	return nil
}

// Close stops admission and closes every retained listener before releasing the
// directory lock. Delegation cleanup completes outside the factory mutex. The
// CLI directory goes last. bootstrap.Wiring.Shutdown closes the factory after
// the service stopped its agents and terminals, so normally no process runs
// the link any more. On Windows, a process that still runs a copied link keeps
// the directory, and the next start removes it.
func (f *Factory) Close() error {
	if f == nil {
		return nil
	}
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		cleanups := make([]func(), 0, len(f.servers))
		var failures []error
		for server, cleanup := range f.servers {
			failures = append(failures, server.Close())
			cleanups = append(cleanups, cleanup)
		}
		failures = append(failures, f.directory.Close())
		cliDirectory := f.cliDirectory
		f.mu.Unlock()
		var pending sync.WaitGroup
		for _, cleanup := range cleanups {
			pending.Go(cleanup)
		}
		pending.Wait()
		failures = append(failures, cliDirectory.Close())
		f.closeErr = errors.Join(failures...)
	})
	return f.closeErr
}
