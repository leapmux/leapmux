package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/devtools"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/sshworker/sshauth"
	tunnelpkg "github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/drain"
	"github.com/leapmux/leapmux/util/errwrap"
	"github.com/leapmux/leapmux/util/huburl"
	"github.com/leapmux/leapmux/worker/busywork"
)

// operationDrainTimeout bounds Shutdown's wait for admitted operations after
// a.ctx is cancelled. Network/lifecycle operations honor a.ctx and unwind
// promptly; the filesystem/exec operations (OpenInExternalApp, ListExternalApps,
// OpenFullDiskAccessSettings) ignore it, so an unbounded
// wait would let one stuck launch hang shutdown -- and the process -- forever.
// Mirrors the bounded RPCSession.drainHandlers and drainRelay drains. A
// var so tests can shorten it.
var operationDrainTimeout time.Duration = 5 * time.Second

// App is the desktop sidecar state managed over stdio RPC by the Tauri shell.
type App struct {
	ctx          context.Context
	cancel       context.CancelFunc
	shutdownOnce sync.Once
	// ops admits and drains side-effecting operations, and is closed (with a.cancel
	// run inside its critical section) by Shutdown.
	ops drain.Gate
	// transitionMu is the transition gate; see beginTransition. A context-bounded
	// ctxutil.Mutex rather than a sync.Mutex because Shutdown must be able to GIVE
	// UP on acquiring it. Its zero value is a usable unlocked mutex, so a
	// bare-struct App keeps working.
	transitionMu           ctxutil.Mutex
	lifecycleMu            sync.RWMutex
	shutdownErr            error
	configMu               sync.RWMutex
	config                 *DesktopConfig
	connection             *desktopConnection
	tunnels                *TunnelManager
	localWorker            *DesktopLocalWorkerManager
	sshAuth                *sshauth.Broker
	sshAuthSettingsMu      ctxutil.Mutex
	sshAuthSweepMu         sync.Mutex
	sshAuthSweepStop       func()
	afterSshAuthConfigSave func()
	externalApps           *ExternalAppRegistry
	setup                  *devtools.Host
	setupRefreshDone       <-chan struct{}
	// startSolo launches the in-process Hub+Worker. A function field (mirroring
	// TunnelManager.openCh/dial) so tests can block startup and assert
	// lifecycleMu is released across it rather than held for the whole boot.
	startSolo  func(context.Context) (*soloRuntime, error)
	binaryHash string
	// browserAuth is the current ceremony, guarded by lifecycleMu.
	browserAuth *browserAuthCeremony
	// browserAuthClock schedules the ceremony's timers. NewApp sets the real
	// clock; a test replaces it to drive the timeouts.
	browserAuthClock quartz.Clock
	// sessionFiles orders browser sign-in writes with reconnects to the same Hub.
	sessionFiles sessionFileAccess
	// events is the event pub-sub: a generic sink and a relay-aware variant
	// behind one RWMutex. Extracted into its own type so App's mutex surface is
	// just the lifecycle/config locks. See event_sink.go and #295.
	events eventSink
}

type desktopConnection struct {
	ctx        context.Context
	stop       context.CancelFunc
	proxy      *HubProxy
	solo       *soloRuntime
	relay      *ChannelRelay
	mediaRelay *ChannelRelay
	hubURL     string
	// browserAuthRedemptionMu serializes token exchanges on this proxy's jar.
	browserAuthRedemptionMu ctxutil.Mutex
	// All relays carry their own owner id (see wsRelay.owner), so ownership dies
	// with the relay it named rather than lingering on the connection.
	userEventsRelay *UserEventsRelay
}

const protocolVersion = "1"

func NewApp(binaryHash string) *App {
	ctx, cancel := context.WithCancel(context.Background())
	cli := bundledCliPath()
	app := &App{
		setup:            devtools.New(devtools.Config{Generator: cli, CommandSource: cli}),
		ctx:              ctx,
		cancel:           cancel,
		tunnels:          NewTunnelManager(),
		externalApps:     defaultExternalAppRegistry(),
		binaryHash:       binaryHash,
		browserAuthClock: quartz.NewReal(),
	}
	app.localWorker = NewDesktopLocalWorkerManager(cli, app.sshAuthBrokerForWorker, app.lockSshCredentials)
	// A mismatch transition stops a tunnel inside the manager; the hint that
	// tells the webview to re-read the tunnel list rides the app's event sink.
	app.tunnels.onChanged = app.emitTunnelsChanged
	app.tunnels.SetOnBeforeResetComplete(app.lockSshCredentials)
	app.localWorker.onStatus = app.emitLocalWorkerStatusChanged
	app.startSolo = app.defaultStartSolo
	app.startup()
	app.setSshAuthBroker(newDesktopSshAuthBroker(app, app.config))
	return app
}

// emitTunnelsChanged publishes the TunnelsChangedEvent hint: a native tunnel
// status changed (a tunnel stopped with a Worker key mismatch). It carries no
// data -- the webview re-reads the tunnel list to learn what changed.
func (a *App) emitTunnelsChanged() {
	a.EmitEvent(&desktoppb.Event{
		Payload: &desktoppb.Event_TunnelsChanged{
			TunnelsChanged: &desktoppb.TunnelsChangedEvent{},
		},
	})
}

// emitLocalWorkerStatusChanged publishes LocalWorkerStatusChangedEvent so the
// Distributed-mode webview and Tauri shell observe local Worker state transitions.
func (a *App) emitLocalWorkerStatusChanged(status *desktoppb.LocalWorkerStatus) {
	if status == nil {
		return
	}
	// Each failure of the local Worker reaches the app as a status, and only the
	// webview shows it. Log it here too, because a user reads the log file after
	// the window is gone.
	if status.GetState() == desktoppb.LocalWorkerState_LOCAL_WORKER_STATE_ERROR {
		slog.Error("the local Worker failed", "worker_id", status.GetWorkerId(), "error", status.GetErrorMessage())
	}
	a.EmitEvent(&desktoppb.Event{
		Payload: &desktoppb.Event_LocalWorkerStatusChanged{
			LocalWorkerStatusChanged: &desktoppb.LocalWorkerStatusChangedEvent{
				Status: status,
			},
		},
	})
}

func (a *App) startup() {
	cfg, err := LoadConfig()
	if err != nil {
		cfg = &DesktopConfig{}
	}
	a.config = cfg
}

func (a *App) Shutdown() error {
	a.shutdownOnce.Do(func() {
		// Shut the gate and cancel under one lock, so no operation can be admitted
		// after cancellation; admitted network operations then unwind on a.ctx.
		a.ops.Close(a.cancel)
		a.stopSshAuthSweep()
		// ONE deadline spans the drain AND the transition-gate acquisition below.
		// They wait on the same straggler -- a transition's beginOperation done()
		// runs after its endTransition (defers unwind LIFO), so the drain can only
		// time out while the gate is still held -- and budgeting them separately
		// would double the worst case before the teardown runs.
		deadline := time.Now().Add(operationDrainTimeout)
		// Drain every admitted side effect before shared lifecycle state is destroyed.
		a.drainOperations(time.Until(deadline))
		// Tear down with or without the gate. Proceeding without it is safe:
		// lifecycleMu is never held across blocking work, and a straggling
		// ConnectSolo/ConnectDistributed that later reaches its commit hits
		// rejectIfShuttingDown() under the write lock and rolls itself back. Waiting
		// for it unboundedly is NOT safe: the gate holder's blocking step
		// (hub.NewServer -- net.Listen, store open, migrations) takes no context, so
		// a flocked SQLite file or a stuck migration would wedge Shutdown, and with
		// it main's deferred exit, forever.
		if a.tryBeginTransition(time.Until(deadline)) {
			defer a.endTransition()
		} else {
			slog.Warn("desktop sidecar: transition gate not acquired during shutdown; tearing down without it")
		}
		a.shutdownErr = errors.Join(a.shutdownErr, a.disconnectAndStopLocalRuntime())
	})
	return a.shutdownErr
}

// drainOperations waits (bounded by timeout) for admitted operations to finish so
// their side effects complete before shared lifecycle state is torn down. A
// straggler that ignores a.ctx (a non-cancellable application launch or
// filesystem scan) is abandoned after the timeout; those operations touch only
// their own subsystem (the app registry, OS settings), never the connection state
// disconnectAndStopLocalRuntime destroys, so proceeding is safe.
func (a *App) drainOperations(timeout time.Duration) {
	a.ops.Drain(timeout,
		"desktop sidecar: operation drain timed out during shutdown; abandoning in-flight operations")
}

// beginTransition takes the transition gate, blocking until it is free. The gate
// (transitionMu) serializes the mode transitions (SwitchMode, ConnectSolo,
// ConnectDistributed) against each other and against Shutdown's teardown.
//
// It is a context-bounded ctxutil.Mutex rather than a sync.Mutex because Shutdown
// must be able to GIVE UP on it (see tryBeginTransition). Shutdown bounds its
// operation drain precisely because a straggler may ignore cancellation -- and a
// straggling transition is exactly what holds this gate, since its blocking step
// (hub.NewServer: net.Listen, store open, migrations) takes no context and so
// cannot observe the cancelled connection context at all. A sync.Mutex.Lock after
// that bounded drain would silently give the wait back its unbounded shape and
// hang the process exit main defers Shutdown from; a context-bounded acquire can
// give up.
func (a *App) beginTransition() {
	// context.Background never cancels, so this unbounded acquire can never fail;
	// the error is safe to ignore.
	_ = a.transitionMu.Lock(context.Background())
}

// endTransition releases the transition gate. Only the holder may call it.
func (a *App) endTransition() {
	a.transitionMu.Unlock()
}

// tryBeginTransition takes the transition gate, giving up after timeout, and
// reports whether it took it. The caller must endTransition only if it did.
//
// A free gate wins outright even on an exhausted (<= 0) budget, because
// Mutex.Lock's fast path takes a free lock before consulting the context:
// Shutdown shares one deadline across its drain and this acquisition, so timeout
// is routinely <= 0 here, and a plain select would otherwise pick at random
// between two ready cases and abandon a gate that was in fact free. The parent is
// context.Background, NOT a.ctx: Shutdown cancels a.ctx before it reaches here, so
// parenting on it would collapse the wait to the fast path alone.
func (a *App) tryBeginTransition(timeout time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return a.transitionMu.Lock(ctx) == nil
}

func (a *App) beginOperation() (func(), error) {
	done, ok := a.ops.Begin(nil)
	if !ok {
		return nil, fmt.Errorf("LeapMux Desktop is shutting down")
	}
	// A bare-struct App (focused tests) has no context; a real one may have been
	// cancelled by something other than Shutdown.
	if a.ctx != nil && a.ctx.Err() != nil {
		done()
		return nil, fmt.Errorf("LeapMux Desktop is shutting down")
	}
	return done, nil
}

func (a *App) rejectIfShuttingDown() error {
	if a.ctx != nil && a.ctx.Err() != nil {
		return fmt.Errorf("LeapMux Desktop is shutting down")
	}
	return nil
}

// acquireLifecycleLock takes the write side of lifecycleMu and rejects the
// operation if the sidecar is shutting down, returning the func that releases
// the lock for the caller to defer or call explicitly. Collapsing the
// lock→reject→early-unlock ladder into one helper puts the "is the lock held on
// this return path?" question in the SIGNATURE (the returned unlock func) rather
// than restating it at each early-return site -- the asymmetric postcondition
// the six sites that used to spell it by hand could each get wrong. The caller
// that releases mid-function (e.g. openRelay, which drops the lock across the
// dial) calls unlock() explicitly; the caller that holds for the whole function
// defers it.
func (a *App) acquireLifecycleLock() (func(), error) {
	a.lifecycleMu.Lock()
	if err := a.rejectIfShuttingDown(); err != nil {
		a.lifecycleMu.Unlock()
		return nil, err
	}
	return a.lifecycleMu.Unlock, nil
}

// acquireLifecycleRLock is the read-side counterpart, for handlers that only
// read shared state (the currently-installed relay or connection) rather than
// mutating it.
func (a *App) acquireLifecycleRLock() (func(), error) {
	a.lifecycleMu.RLock()
	if err := a.rejectIfShuttingDown(); err != nil {
		a.lifecycleMu.RUnlock()
		return nil, err
	}
	return a.lifecycleMu.RUnlock, nil
}

// CloseRelayForUndeliverableEvent tears down the relay whose ordered stream just
// lost a frame, and reports the close to the frontend so it reconnects.
//
// A relay stream tolerates no gap (Noise ciphertext advances a per-message nonce;
// user-events sync deltas carry partial domain updates), so a frame the sidecar could not deliver
// leaves the stream permanently desynced while still reporting healthy. Closing
// the relay converts that into the one failure the frontend already recovers from
// -- it reconnects, re-handshakes and re-bootstraps -- and scopes the damage to
// the affected relay instead of the whole sidecar session.
//
// The event carries the owner that emitted it. If another owner has since
// adopted or replaced the relay, leave it running.
// The close event must be emitted explicitly: tearing a relay down cancels its
// context first, so its read loop exits WITHOUT emitting the close it would send
// on a network error, and the frontend would otherwise just go quiet. The event is
// tiny, so it fits the frame budget even when the data frame that failed did not.
// An undeliverable close event is dropped rather than retried -- only *Message
// payloads reach this path -- so this can never recurse.
//
// Must not run on the failing relay's own read-loop goroutine: the teardown joins
// that loop (see RPCSession.failFrameForRelay, which dispatches it asynchronously).
func (a *App) CloseRelayForUndeliverableEvent(event *desktoppb.Event) {
	emitterOwner := event.GetRelayId()
	if emitterOwner == 0 {
		return
	}
	switch event.GetPayload().(type) {
	case *desktoppb.Event_ChannelMessage:
		a.closeUndeliverableRelayOfKind(controlRelayKind, emitterOwner)
	case *desktoppb.Event_MediaMessage:
		a.closeUndeliverableRelayOfKind(mediaRelayKind, emitterOwner)
	case *desktoppb.Event_UserEventsMessage:
		a.closeUndeliverableRelay(
			func(c *desktopConnection) *wsRelay {
				if c.userEventsRelay == nil {
					return nil
				}
				return &c.userEventsRelay.wsRelay
			},
			emitterOwner,
			a.closeUserEventsRelay,
			"userevents relay frame was undeliverable; closing the relay so the frontend re-bootstraps",
			&desktoppb.Event{
				Payload: &desktoppb.Event_UserEventsClose{
					UserEventsClose: &desktoppb.UserEventsCloseEvent{
						Code:     uint32(websocket.StatusInternalError),
						Reason:   "sidecar could not deliver a userevents frame",
						WasClean: false,
					},
				},
			})
	}
}

func (a *App) closeUndeliverableRelayOfKind(kind *relayKind, emitterOwner uint64) {
	a.closeUndeliverableRelay(
		kind.installed,
		emitterOwner,
		func() <-chan struct{} { return kind.detachFrom(a.connection) },
		kind.label+" frame was undeliverable; closing the relay so the frontend re-handshakes",
		kind.closeEvent(uint32(websocket.StatusInternalError), "the sidecar could not deliver a frame of the "+kind.label, false),
	)
}

// closeUndeliverableRelay is the shared lock/gate/close/drain/log/emit
// choreography behind the cases of CloseRelayForUndeliverableEvent; the cases
// differ only in which relay slot they name, the owning wrapper id, what the
// log says, and which close event the frontend receives, so those ride as
// parameters the way wsRelay.emitClose takes its event builder.
//
// The ownership gate (getRelay(...).ownerNow() == emitterOwner) is the point of the
// emitterOwner parameter: without it, a close spawned by emitter A's read loop
// could execute after emitter B's open superseded A and tear down B's relay,
// forcing B to reconnect for A's fault. The gate makes the close a no-op when
// the installed relay is no longer the emitter's, matching closeRelayIfOwner.
// The close event is emitted ONLY when a relay was actually closed, so a
// superseded emitter does not push a spurious close into a successor's stream.
func (a *App) closeUndeliverableRelay(getRelay func(*desktopConnection) *wsRelay, emitterOwner uint64, closeRelay func() <-chan struct{}, logMsg string, closeEvent *desktoppb.Event) {
	a.lifecycleMu.Lock()
	var drain <-chan struct{}
	if a.connection != nil {
		if relay := getRelay(a.connection); relay != nil && relay.ownerNow() == emitterOwner {
			drain = closeRelay()
		}
	}
	a.lifecycleMu.Unlock()
	if drain == nil {
		// The emitter's relay is no longer installed (superseded) or never was;
		// nothing to close, and a close event would land on a successor that
		// never saw the failing frame.
		slog.Error(logMsg + " (relay superseded or gone; no close emitted)")
		return
	}
	drainRelay(drain)
	slog.Error(logMsg)
	a.events.EmitRelay(emitterOwner, closeEvent)
}

func (a *App) SetEventSink(sink func(*desktoppb.Event)) {
	a.events.Set(sink)
}

// emitForOwner reads the relay's owner each time the read loop emits an event.
func (a *App) emitForOwner(relay *wsRelay) func(*desktoppb.Event) {
	return a.events.forOwner(relay)
}

func (a *App) EmitEvent(event *desktoppb.Event) {
	a.events.Emit(event)
}

func (a *App) localWorkerInfoLocked(c *desktopConnection) (desktoppb.SidecarShellMode, bool, string) {
	if c == nil {
		return desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_LAUNCHER, false, ""
	}
	if c.solo != nil {
		var id string
		if c.solo.instance != nil {
			id = c.solo.instance.WorkerID()
		}
		return desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_SOLO, id != "", id
	}
	var running bool
	var id string
	if a.localWorker != nil {
		running, id = a.localWorker.RunningInfo()
	}
	return desktoppb.SidecarShellMode_SIDECAR_SHELL_MODE_DISTRIBUTED, running, id
}

func (a *App) SidecarInfo() *desktoppb.SidecarInfo {
	a.lifecycleMu.RLock()
	defer a.lifecycleMu.RUnlock()
	connection := a.connection
	mode, localWorkerRunning, localWorkerID := a.localWorkerInfoLocked(connection)

	return &desktoppb.SidecarInfo{
		ProtocolVersion:    protocolVersion,
		BinaryHash:         a.binaryHash,
		Pid:                int64(os.Getpid()),
		ShellMode:          mode,
		Connected:          connection != nil,
		HubUrl:             connectionHubURL(connection),
		LocalWorkerRunning: localWorkerRunning,
		LocalWorkerId:      localWorkerID,
	}
}

func (a *App) GetConfig() *DesktopConfig {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	config := *a.config
	return &config
}

// SetWindowSize persists the window geometry and display mode. width/height of
// 0 leave the stored windowed size untouched -- the frontend sends 0 while
// maximized or fullscreen so the last windowed dimensions survive.
func (a *App) SetWindowSize(width, height int, mode string) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	return a.updateConfig(func(config *DesktopConfig) {
		if width > 0 {
			config.WindowWidth = width
		}
		if height > 0 {
			config.WindowHeight = height
		}
		config.WindowMode = mode
	})
}

// SetDesktopBehavior caches the resolved Desktop preferences for this device.
//
// Unlike SetWindowSize there is no "0 means keep" rule: the webview always
// pushes the whole resolved set, so a partial update would be a state no caller
// can produce. See DesktopConfig for the direction of flow.
func (a *App) SetDesktopBehavior(behavior DesktopBehavior) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	return a.updateConfig(func(config *DesktopConfig) {
		config.TrayEnabled = behavior.TrayEnabled
		config.TrayOnClose = behavior.TrayOnClose
		config.TrayOnMinimize = behavior.TrayOnMinimize
		config.StartMinimized = behavior.StartMinimized
	})
}

// updateConfig applies update to a copy of the current config and persists it.
//
// An update that changes nothing writes nothing. a.config holds exactly what
// the last successful SaveConfig wrote, so the file already carries next and a
// rewrite would produce identical bytes. This is what lets the shell push the
// whole resolved behaviour set on every webview mount without keeping a second
// copy of that set to compare against: the authority does the comparison, so
// nothing can drift from it.
//
// DesktopConfig is comparable -- every field is a string, an int, a bool, or a
// defined string type -- so == compares every field, and it covers a new field
// the moment somebody adds one.
func (a *App) updateConfig(update func(*DesktopConfig)) error {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	next := *a.config
	update(&next)
	if next == *a.config {
		return nil
	}
	if err := SaveConfig(&next); err != nil {
		return err
	}
	a.config = &next
	return nil
}

// clearDesktopMode resets the persisted desktop mode/HubURL back to launcher.
// Shared by the SwitchMode transition and the solo/distributed rollback paths
// so the three cannot drift apart.
func clearDesktopMode(config *DesktopConfig) {
	config.Mode = ""
	config.HubURL = ""
}

func (a *App) requireLauncher() error {
	if a.connection != nil {
		return fmt.Errorf("already connected; switch to launcher mode first")
	}
	return nil
}

// rejectIfCannotConnect reports why a fresh connection cannot begin -- the
// sidecar is shutting down, or it is already connected -- so the solo and
// distributed connect paths cannot drift on which precondition they check,
// or in what order. Caller holds lifecycleMu.
func (a *App) rejectIfCannotConnect() error {
	if err := a.rejectIfShuttingDown(); err != nil {
		return err
	}
	return a.requireLauncher()
}

// reacquireConnectionForInstall re-takes the lifecycle write lock after an
// unlocked dial and confirms the app has not shut down or swapped out the
// connection snapshotted before the dial. On success it returns the unlock the
// caller now owes (defer it); on failure unlock is nil and the lock is already
// released. Returning the unlock -- rather than leaving the lock silently held
// on one return path -- puts the asymmetric postcondition in the signature, so
// a caller cannot compile without deciding what to do with the lock it may
// hold. Shared by the control, media and userevents relay opens so the post-dial
// install guard cannot drift between them.
func (a *App) reacquireConnectionForInstall(connection *desktopConnection) (unlock func(), err error) {
	unlock, err = a.acquireLifecycleLock()
	if err != nil {
		return nil, err
	}
	if a.connection != connection {
		unlock()
		return nil, fmt.Errorf("connection changed during relay setup")
	}
	return unlock, nil
}

func (a *App) CheckFullDiskAccess() bool {
	return checkFullDiskAccess()
}

func (a *App) OpenFullDiskAccessSettings() error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	return openFullDiskAccessSettings()
}

type lifecycleOutcome struct {
	cleanupErrors []error
}

func (a *App) SwitchMode() (lifecycleOutcome, error) {
	done, err := a.beginOperation()
	if err != nil {
		return lifecycleOutcome{}, err
	}
	defer done()
	a.beginTransition()
	defer a.endTransition()
	if err := a.rejectIfShuttingDown(); err != nil {
		return lifecycleOutcome{}, err
	}
	if err := a.updateConfig(clearDesktopMode); err != nil {
		return lifecycleOutcome{}, fmt.Errorf("save cleared desktop mode: %w", err)
	}
	if stopErr := a.disconnectAndStopLocalRuntime(); stopErr != nil {
		return lifecycleOutcome{cleanupErrors: []error{fmt.Errorf("stop local runtime: %w", stopErr)}}, nil
	}
	return lifecycleOutcome{}, nil
}

// disconnectAndStopLocalRuntime tears the current connection down in the order
// the Worker's last frames need, and returns any error stopping the solo
// runtime.
//
// The Worker's shutdown ends with a broadcast the frontend has to receive -- the
// terminal "[Worker disconnected - Press Enter to restart]" notice -- and that
// broadcast travels Worker -> Hub -> channel relay -> webview. So the relays
// cannot be part of the same breath that stops the Hub or the Distributed local
// Worker: closing them first guaranteed the notice was written to a transport
// that no longer had a far end. Hence three phases rather than two:
//
//	A. under the lock: CLAIM the connection and drop IDLE proxy connections
//	B. outside the lock: stop the solo runtime (Worker drains, then the Hub) and
//	   reset any active Distributed local Worker
//	C. under the lock: end the connection's lifetime, close the relays and tunnels
//
// B stays outside lifecycleMu because it blocks for graceful shutdown, and
// holding the write lock across it would wedge every
// SidecarInfo/ProxyHTTP/SendChannelMessage reader for that window.
//
// What makes the ordering real is WHERE the connection context is cancelled, not
// which function runs first: every relay's lifetime is a child of it, so phase A
// cancelling it force-closed the very read loop phase B was waiting to let the
// farewell through. That cancel is phase C's job now, and connectionCtx is
// detached from a.ctx so Shutdown's own cancel cannot do it early either.
func (a *App) disconnectAndStopLocalRuntime() error {
	connection, finish := a.beginDisconnect()
	// Phase C runs on every path out, including a panic in stopSolo: phase A has
	// already claimed the connection, so nothing else will ever finish it.
	defer finish()

	var runtime *soloRuntime
	if connection != nil {
		runtime = connection.solo
	}
	// Not skipped on error: a solo runtime that failed to stop still leaves
	// relays and tunnels pointing at a Hub that is going away, and callers
	// (Shutdown, SwitchMode) rely on the connection being gone either way.
	soloErr := stopSolo(runtime)
	if a.localWorker != nil {
		a.localWorker.CloseAll()
	}
	a.lockSshCredentials()
	return soloErr
}

// beginDisconnect is phase A of the teardown (see disconnectAndStopLocalRuntime):
// everything that must happen BEFORE the Hub stops. It returns the claimed
// connection and the finisher that runs phase C.
//
// Returning the finisher rather than exporting a second *Locked half puts the
// ordering in the signature, the way acquireLifecycleLock and
// commitSoloConnection's returned rollback already do here: phase C cannot run
// first, cannot be skipped, and cannot run without phase A.
//
// It deliberately leaves the relays and the tunnels in place -- the Worker's
// farewell broadcast still has to travel through them.
func (a *App) beginDisconnect() (*desktopConnection, func()) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()

	connection := a.connection
	// CLAIMED under the same lock that read it. The two-phase teardown this
	// replaced unlinked it here for the same reason; deferring that to phase C
	// let a Shutdown which gave up on the transition gate hand a concurrent
	// SwitchMode's runtime to a second stopSolo, where it parked forever in
	// Instance.Stop's unbounded Worker join and wedged main's deferred exit.
	// Unlinking here also keeps SidecarInfo and openRelay reporting "not
	// connected" for the whole stop window, as they did before the split.
	a.connection = nil
	finish := func() { a.finishDisconnect(connection) }
	if connection == nil {
		return nil, finish
	}
	// Drop idle proxy connections before stopping the Hub so they don't pin
	// named-pipe handles open across solo.Stop() and block the next ListenPipe.
	// IDLE is the operative word, and why this belongs in phase A rather than
	// with the relays: it closes connections nobody is using, so it cannot cut
	// short the traffic phase B is waiting to let through.
	if connection.proxy != nil {
		connection.proxy.retireSession()
		connection.proxy.closeIdleConnections()
	}
	return connection, finish
}

// finishDisconnect is phase C of the teardown (see disconnectAndStopLocalRuntime): the
// connection's lifetime and its transports, now that the Hub they carried has
// stopped and there is nothing left to deliver.
func (a *App) finishDisconnect(connection *desktopConnection) {
	var ceremony *browserAuthCeremony
	// Wait for the loopback listener only after releasing lifecycleMu.
	defer func() { ceremony.closeListener() }()
	a.lifecycleMu.Lock()

	if a.browserAuth != nil && a.browserAuth.connection == connection {
		ceremony = a.detachBrowserAuthLocked()
	}

	// The connection's lifetime ends HERE. openRelay parents every relay context
	// on it and coder/websocket force-closes a socket whose context is
	// cancelled, so cancelling it any earlier retires the read loop that carries
	// the Worker's "[Worker disconnected - Press Enter to restart]" notice to the
	// webview -- silently, since readLoop returns without emitting once its
	// context is done.
	if connection != nil {
		connection.stop()
	}
	// Detach the relays without draining under the lock: this is a full teardown,
	// so no successor relay is installed and the detached read-loop goroutines
	// self-clean once their force-closed sockets error out. Draining here would
	// freeze every lifecycle reader for relayDrainTimeout (see wsRelay.detach).
	detachRelays(connection)
	a.lifecycleMu.Unlock()

	// The transition gate keeps a successor connection from committing while
	// this cleanup runs. Keep lifecycle readers available while tunnel opens,
	// listeners, and owned connections finish retiring.
	a.tunnels.CloseAll()
}

// newConnectionContext derives a connection's lifetime from the App's. It is the
// ONE place that decides how the two relate, so the tests that pin the teardown
// ordering build their fixtures through it rather than restating the rule.
//
// DETACHED from a.ctx (values kept, cancellation not). Shutdown cancels a.ctx as
// its very first act, and every relay's context is a child of this one -- so an
// attached lifetime force-closed the relays at t=0, before the ordered teardown
// had stopped anything, and the Worker's farewell had nowhere to land. The
// connection is ended deliberately instead, by finishDisconnect, once the Hub is
// down. A Shutdown racing a connect is still caught by the post-start
// rejectIfShuttingDown re-validation, which rolls the started Hub back.
func (a *App) newConnectionContext() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.WithoutCancel(a.ctx))
}

func connectionHubURL(connection *desktopConnection) string {
	if connection == nil {
		return ""
	}
	return connection.hubURL
}

func (a *App) ConnectSolo(ctx context.Context) (result error) {
	defer func() {
		if result != nil {
			slog.Error("could not connect in solo mode", "error", result)
		}
	}()
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	if ctx == nil {
		ctx = context.Background()
	}
	a.beginTransition()
	defer a.endTransition()

	// Validate and create the connection lifetime under the write lock, then
	// RELEASE it across solo.Start (DB open, migrations, bootstrap, listener
	// bind, worker bring-up) so a cold Hub does not block every
	// SidecarInfo/ProxyHTTP/SendChannelMessage reader behind a write lock. The
	// sibling relay/distributed paths release lifecycleMu across their blocking
	// I/O for the same reason; the transition gate still serializes this
	// transition, and a concurrent Shutdown cancels a.ctx and is caught by the
	// post-start re-validation below.
	a.lifecycleMu.Lock()
	if err := a.rejectIfCannotConnect(); err != nil {
		a.lifecycleMu.Unlock()
		return err
	}
	connectionCtx, connectionStop := a.newConnectionContext()
	stopRequestCancellation := context.AfterFunc(ctx, connectionStop)
	defer stopRequestCancellation()
	a.lifecycleMu.Unlock()

	soloRuntime, err := a.startSolo(connectionCtx)
	if err != nil {
		connectionStop()
		return err
	}

	// solo.Start already blocked until the Hub's local listener was reachable,
	// so no extra polling is needed before building the proxy.
	proxy, err := newProxy(soloRuntime.instance.LocalListenURL())
	if err != nil {
		return a.rollbackSolo(fmt.Errorf("build local proxy: %w", err), connectionStop, soloRuntime, false)
	}
	if ctx.Err() != nil || !stopRequestCancellation() {
		return a.rollbackSolo(ctx.Err(), connectionStop, soloRuntime, false)
	}

	// Re-acquire the write lock to commit. A Shutdown that fired during
	// solo.Start cancelled a.ctx; reject it and roll back the started Hub.
	// commitSoloConnection does the validation + commit under the lock and
	// returns a rollback to perform OUTSIDE it, so rollbackSolo's stopSolo does
	// not wedge lifecycle readers during the Hub's graceful shutdown.
	a.lifecycleMu.Lock()
	rb := a.commitSoloConnection(connectionCtx, connectionStop, soloRuntime, proxy)
	a.lifecycleMu.Unlock()
	if rb != nil {
		return a.rollbackSolo(rb.primary, rb.stop, soloRuntime, rb.clearConfig)
	}
	return nil
}

// soloRollback describes how to undo a partially-committed solo connection.
// commitSoloConnection returns one (instead of rolling back inline) so the
// caller can run rollbackSolo -- and its blocking stopSolo -- OUTSIDE the
// lifecycle write lock.
type soloRollback struct {
	primary     error
	stop        context.CancelFunc
	clearConfig bool
}

// commitSoloConnection validates the post-start state and commits the solo
// connection under the lifecycle write lock. Returns nil once committed, or a
// soloRollback describing how to undo it. Caller holds lifecycleMu for writing.
func (a *App) commitSoloConnection(connectionCtx context.Context, connectionStop context.CancelFunc, runtime *soloRuntime, proxy *HubProxy) *soloRollback {
	if err := a.rejectIfShuttingDown(); err != nil {
		return &soloRollback{primary: err, stop: connectionStop}
	}
	if err := a.updateConfig(func(config *DesktopConfig) {
		config.Mode = "solo"
		config.HubURL = ""
	}); err != nil {
		return &soloRollback{primary: fmt.Errorf("save config: %w", err), stop: connectionStop}
	}
	if err := connectionCtx.Err(); err != nil {
		return &soloRollback{primary: err, clearConfig: true}
	}
	a.applyProxyToTunnels(proxy)
	a.connection = &desktopConnection{
		ctx:   connectionCtx,
		stop:  connectionStop,
		proxy: proxy,
		solo:  runtime,
	}
	return nil
}

// rollbackSolo undoes a partially-committed solo connection, joining the primary
// error with any cleanup failures. stop cancels the connection's lifetime
// context (nil when it is already cancelled). clearConfig reverts the desktop
// mode/HubURL that was already saved to disk.
func (a *App) rollbackSolo(primary error, stop context.CancelFunc, runtime *soloRuntime, clearConfig bool) error {
	if stop != nil {
		stop()
	}
	var cleanup []error
	if clearConfig {
		cleanup = append(cleanup, errwrap.Wrap(
			a.updateConfig(clearDesktopMode), "rollback solo config"))
	}
	cleanup = append(cleanup, errwrap.Wrap(stopSolo(runtime), "rollback solo mode"))
	return errors.Join(append([]error{primary}, cleanup...)...)
}

// rollbackDistributed undoes a partially-committed distributed connection whose
// config was already saved: cancels the connection context and reverts the
// desktop mode/HubURL.
func (a *App) rollbackDistributed(primary error, stop context.CancelFunc) error {
	if stop != nil {
		stop()
	}
	rollbackErr := a.updateConfig(clearDesktopMode)
	return errors.Join(primary, errwrap.Wrap(rollbackErr, "rollback distributed config"))
}

func (a *App) ConnectDistributed(ctx context.Context, hubURL string) (result error) {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	a.beginTransition()
	defer a.endTransition()
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" {
		return fmt.Errorf("hub URL is required")
	}
	if !strings.HasPrefix(hubURL, "http://") && !strings.HasPrefix(hubURL, "https://") {
		hubURL = "https://" + hubURL
	}
	parsedHubURL, err := url.Parse(hubURL)
	if err != nil {
		return fmt.Errorf("unsupported Hub URL %q: %w", hubURL, err)
	}
	canonicalURL, err := huburl.Origin(parsedHubURL)
	if err != nil {
		return fmt.Errorf("unsupported Hub URL %q: %w", hubURL, err)
	}
	hubURL = canonicalURL
	// Only from here can the log hold the address. The text that the user typed
	// can contain a password, and an error above quotes that text. The canonical
	// address is an origin, which contains no password.
	defer func() {
		if result != nil {
			slog.Error("could not connect to the Hub", "hub_url", hubURL, "error", result)
		}
	}()
	a.lifecycleMu.Lock()
	if connection := a.connection; connection != nil && connection.solo == nil && connection.hubURL == hubURL {
		a.lifecycleMu.Unlock()
		return nil
	}
	if err := a.rejectIfCannotConnect(); err != nil {
		a.lifecycleMu.Unlock()
		return err
	}
	a.lifecycleMu.Unlock()

	// ONE endpoint for the whole connect: the probe below and the proxy that
	// commits share its h2c verdict and its connection pools, so the hub is
	// probed once and the proxy's first request reuses the probe's connection.
	hubEndpoint, err := hubtransport.New(hubURL)
	if err != nil {
		return fmt.Errorf("unsupported hub URL %q: %w", hubURL, err)
	}
	endpointAdopted := false
	defer func() {
		if !endpointAdopted {
			hubEndpoint.CloseIdleConnections()
		}
	}()
	probeCtx, cancelProbe := ctxutil.WithLinkedCancel(a.ctx, ctx)
	defer cancelProbe()
	if err := probeHub(probeCtx, hubEndpoint); err != nil {
		hubEndpoint.CloseIdleConnections()
		return fmt.Errorf("cannot reach Hub at %s: %w", hubURL, err)
	}
	base := mustParseURL(hubEndpoint.BaseURL())
	releaseSessionFile, err := a.sessionFiles.lock(probeCtx, sessionFileName(base))
	if err != nil {
		hubEndpoint.CloseIdleConnections()
		return err
	}
	jar := openPersistentJar(base, sessionsDir())
	releaseSessionFile()
	if err := probeCtx.Err(); err != nil {
		return err
	}
	// The endpoint the probe already used and already settled the protocol on.
	proxy := newProxyForEndpoint(hubEndpoint, jar)
	// Bind proxy outside lifecycleMu: SetDistributedProxy retires any prior
	// epoch and waits on any in-flight ResetLocalWorker, so holding lifecycleMu
	// across it would block lifecycle readers. The deferred detach runs AFTER
	// the inner deferred lifecycleMu.Unlock() (LIFO), so rollback stays outside
	// lifecycleMu on every return path.
	if a.localWorker != nil {
		a.localWorker.SetDistributedProxy(proxy)
		defer func() {
			if !endpointAdopted {
				a.localWorker.DetachDistributedProxy(proxy)
			}
		}()
	}

	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.rejectIfCannotConnect(); err != nil {
		return err
	}
	if err := probeCtx.Err(); err != nil {
		return err
	}
	// The successful probe is the transition's admission point. Stop observing
	// the short-lived RPC context before the durable config commit.
	cancelProbe()
	if err := a.updateConfig(func(config *DesktopConfig) {
		config.Mode = "distributed"
		config.HubURL = hubURL
	}); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	connectionCtx, connectionStop := a.newConnectionContext()
	if err := connectionCtx.Err(); err != nil {
		return a.rollbackDistributed(err, connectionStop)
	}
	a.applyProxyToTunnels(proxy)
	a.connection = &desktopConnection{
		ctx:    connectionCtx,
		stop:   connectionStop,
		proxy:  proxy,
		hubURL: hubURL,
	}
	endpointAdopted = true
	return nil
}

// InspectLocalBusyWork inspects the embedded Solo Worker or the opt-in
// Distributed local Worker for active work. Disconnected (launcher) mode or
// Distributed mode without a running local Worker returns an empty snapshot
// with nil error. It releases lifecycleMu before calling the inspector so
// SwitchMode or Shutdown cannot deadlock behind a terminal process scan.
func (a *App) InspectLocalBusyWork(requestCtx context.Context) (busywork.Snapshot, error) {
	done, err := a.beginOperation()
	if err != nil {
		return busywork.Snapshot{}, err
	}
	defer done()

	unlock, err := a.acquireLifecycleRLock()
	if err != nil {
		return busywork.Snapshot{}, err
	}
	connection := a.connection
	if connection == nil {
		unlock()
		return busywork.Snapshot{}, nil
	}
	lifetimeCtx := connection.ctx
	var soloInst soloInstance
	if connection.solo != nil {
		soloInst = connection.solo.instance
	}
	localWorker := a.localWorker
	isDistributed := connection.solo == nil
	unlock()

	operationCtx, cancelOperation := ctxutil.WithLinkedCancel(lifetimeCtx, requestCtx)
	defer cancelOperation()
	if soloInst != nil {
		return soloInst.InspectBusyWork(operationCtx), nil
	}
	if isDistributed && localWorker != nil {
		return localWorker.InspectBusyWork(operationCtx), nil
	}
	return busywork.Snapshot{}, nil
}

func (a *App) CreateTunnel(requestCtx context.Context, config TunnelConfig) (*TunnelInfo, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	// Snapshot the connection under the read lock, then RELEASE it across the
	// blocking E2EE channel open + TCP listener bind (mirroring the relay and
	// connect paths) so a cold handshake cannot wedge SwitchMode/Shutdown behind a
	// write lock. The tunnel binds to connection.ctx as its lifetime, and
	// TunnelManager.CreateTunnel rejects a cancelled lifetime before registering
	// the tunnel, so a connection torn down during the open is handled without
	// holding lifecycleMu.
	unlock, err := a.acquireLifecycleRLock()
	if err != nil {
		return nil, err
	}
	connection := a.connection
	if connection == nil {
		unlock()
		return nil, fmt.Errorf("not connected")
	}
	config.HubURL = connection.proxy.baseURL
	if cookieHeader := connection.proxy.cookieHeader().Get("Cookie"); cookieHeader != "" {
		config.credentialKey = sha256.Sum256([]byte(cookieHeader))
	}
	lifetimeCtx := connection.ctx
	// The returned unlock, not a bare RUnlock: mixing the two here is what
	// acquireLifecycleRLock's doc says the helper exists to prevent, and a
	// future change that wraps the unlock would reach only one of the paths.
	unlock()

	operationCtx, cancelOperation := ctxutil.WithLinkedCancel(lifetimeCtx, requestCtx)
	defer cancelOperation()
	return a.tunnels.CreateTunnel(operationCtx, lifetimeCtx, config)
}

// applyProxyToTunnels wires the current proxy's HTTP clients into the tunnel
// manager so subsequent CreateTunnel calls dial through them.
func (a *App) applyProxyToTunnels(proxy *HubProxy) {
	if proxy == nil {
		return
	}
	a.tunnels.SetChannelOptions(&tunnelpkg.OpenChannelOptions{
		HTTPClient:          proxy.client,
		WebSocketHTTPClient: proxy.wsClient,
	})
}

func (a *App) DeleteTunnel(tunnelID string, channelEpoch string, expectedUserID string) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	return a.tunnels.DeleteTunnel(tunnelID, channelEpoch, expectedUserID)
}

// ListTunnels reports the current channel epoch and the tunnels owned by
// expectedUserID from one manager snapshot. See TunnelManager.ListTunnels for
// the ownership and snapshot rules.
func (a *App) ListTunnels(expectedUserID string) (string, []TunnelInfo, error) {
	return a.tunnels.ListTunnels(expectedUserID)
}

// ResetTunnels tears down every tunnel and invalidates the pooled E2EE channels
// without dropping the sidecar<->Hub connection, so the proxy stays usable for
// the next login. The frontend fires it on a logout / auth change: the sidecar
// authenticates to the Hub purely by the proxy's cookie jar and has no user
// identity of its own, so a distributed-mode user switch would otherwise leave
// the previous user's tunnels relaying (and their cached channels reusable)
// under the old identity until the Hub revokes the session.
//
// channelEpoch is the epoch the caller read from its tunnel listing. A replay
// waits for that epoch's cleanup and leaves the successor unchanged. Reset
// finishes the cleanup even if the caller has disconnected, so a replay can
// recover from an uncertain acknowledgment.
func (a *App) ResetTunnels(channelEpoch string) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	a.tunnels.ResetTunnels(channelEpoch)
	return nil
}

func (a *App) ensureLocalWorkerManager() (*DesktopLocalWorkerManager, error) {
	if a.localWorker == nil {
		return nil, errors.New("desktop local worker manager is unavailable")
	}
	return a.localWorker, nil
}

func (a *App) snapshotDistributedConnection() (*desktopConnection, error) {
	unlock, err := a.acquireLifecycleRLock()
	if err != nil {
		return nil, err
	}
	connection := a.connection
	unlock()
	if connection == nil || connection.solo != nil {
		return nil, errors.New("local Worker controls require a Distributed Hub connection")
	}
	return connection, nil
}

// GetLocalWorkerStatus reports the current opt-in state and runtime status of
// the Distributed local Worker for expected_user_id without acquiring opMu or
// checking Hub session cookies.
func (a *App) GetLocalWorkerStatus(req *desktoppb.GetLocalWorkerStatusRequest) (*desktoppb.GetLocalWorkerStatusResponse, error) {
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	unlock, err := a.acquireLifecycleRLock()
	if err != nil {
		return nil, err
	}
	connection := a.connection
	unlock()
	var proxy *HubProxy
	if connection != nil && connection.solo == nil {
		proxy = connection.proxy
	}
	status, err := mgr.GetStatus(proxy, req.GetExpectedUserId())
	if err != nil {
		return nil, err
	}
	return &desktoppb.GetLocalWorkerStatusResponse{Status: status}, nil
}

// SetLocalWorkerEnabled persists the per-account local Worker opt-in and starts
// or stops the Distributed local Worker.
func (a *App) SetLocalWorkerEnabled(ctx context.Context, req *desktoppb.SetLocalWorkerEnabledRequest) (*desktoppb.SetLocalWorkerEnabledResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	connection, err := a.snapshotDistributedConnection()
	if err != nil {
		return nil, err
	}
	var status *desktoppb.LocalWorkerStatus
	if guard := req.GetStopReview(); guard != nil {
		if req.GetEnabled() {
			return nil, errors.New("a stop review cannot enable a Worker")
		}
		status, err = mgr.DisableReviewedWorker(ctx, connection.ctx, a.ctx, connection.proxy, req.GetExpectedUserId(), req.GetResetEpoch(), guard)
	} else {
		status, err = mgr.SetLocalWorkerEnabled(
			ctx,
			connection.ctx,
			a.ctx,
			connection.proxy,
			req.GetExpectedUserId(),
			req.GetResetEpoch(),
			req.GetEnabled(),
		)
	}
	if errors.Is(err, errElevationRequired) {
		return &desktoppb.SetLocalWorkerEnabledResponse{ElevationRequired: true}, nil
	}
	if err != nil {
		return nil, err
	}
	return &desktoppb.SetLocalWorkerEnabledResponse{Status: status}, nil
}

// ReconcileLocalWorker reads desktop-worker.json without writing it and starts
// the Distributed local Worker only when the user previously opted in.
func (a *App) ReconcileLocalWorker(ctx context.Context, req *desktoppb.ReconcileLocalWorkerRequest) (*desktoppb.ReconcileLocalWorkerResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	connection, err := a.snapshotDistributedConnection()
	if err != nil {
		return nil, err
	}
	status, err := mgr.ReconcileLocalWorker(
		ctx,
		connection.ctx,
		a.ctx,
		connection.proxy,
		req.GetExpectedUserId(),
		req.GetResetEpoch(),
	)
	if err != nil {
		return nil, err
	}
	return &desktoppb.ReconcileLocalWorkerResponse{Status: status}, nil
}

// WakeLocalWorkerReconnect requests a retry on the current Distributed connection.
func (a *App) WakeLocalWorkerReconnect(ctx context.Context, req *desktoppb.WakeLocalWorkerReconnectRequest) (*desktoppb.WakeLocalWorkerReconnectResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	connection, err := a.snapshotDistributedConnection()
	if err != nil {
		return nil, err
	}
	status, err := mgr.WakeLocalWorkerReconnect(
		ctx,
		connection.ctx,
		a.ctx,
		connection.proxy,
		req.GetExpectedUserId(),
		req.GetResetEpoch(),
		req.GetWorkerId(),
		req.GetInstanceId(),
	)
	if err != nil {
		return nil, err
	}
	return &desktoppb.WakeLocalWorkerReconnectResponse{Status: status}, nil
}

// SetLocalWorkerRefuseCalls stores whether the Distributed local Worker refuses the
// agents and terminals on the user's other Workers, and applies it without a restart.
func (a *App) SetLocalWorkerRefuseCalls(ctx context.Context, req *desktoppb.SetLocalWorkerRefuseCallsRequest) (*desktoppb.SetLocalWorkerRefuseCallsResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	connection, err := a.snapshotDistributedConnection()
	if err != nil {
		return nil, err
	}
	status, err := mgr.SetRefuseWorkerCalls(
		ctx,
		connection.ctx,
		a.ctx,
		connection.proxy,
		req.GetExpectedUserId(),
		req.GetResetEpoch(),
		req.GetRefuseWorkerCalls(),
	)
	if err != nil {
		return nil, err
	}
	return &desktoppb.SetLocalWorkerRefuseCallsResponse{Status: status}, nil
}

// ResetLocalWorker retires the requested epoch and stops any active Distributed
// local Worker without acquiring opMu or checking Hub session cookies.
func (a *App) ResetLocalWorker(req *desktoppb.ResetLocalWorkerRequest) (*desktoppb.ResetLocalWorkerResponse, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	mgr, err := a.ensureLocalWorkerManager()
	if err != nil {
		return nil, err
	}
	epoch, err := mgr.ResetLocalWorker(req.GetResetEpoch())
	if err != nil {
		return nil, err
	}
	return &desktoppb.ResetLocalWorkerResponse{ResetEpoch: epoch}, nil
}

// ListExternalApps reports the applications the machine can open a directory
// in, probing the filesystem when the registry has no cached answer yet.
//
// It takes an operation token for BOTH paths, not only the refresh. The first
// uncached List runs the same whole-table scan that Refresh runs -- Stat,
// LookPath and Glob across /Applications, the JetBrains Toolbox directory and
// Program Files -- and that scan ignores a.ctx, which is exactly what
// operationDrainTimeout exists to wait for.
func (a *App) ListExternalApps(refresh bool) ([]ExternalApp, error) {
	done, err := a.beginOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	if refresh {
		return a.externalApps.Refresh(), nil
	}
	return a.externalApps.List(), nil
}

func (a *App) OpenInExternalApp(appID, path string) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	return a.externalApps.Open(appID, path)
}
