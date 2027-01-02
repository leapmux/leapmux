package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	tunnelpkg "github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/worker/busywork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetWindowSizePersistsMode(t *testing.T) {
	setTestHome(t)
	a := &App{config: &DesktopConfig{WindowWidth: 1280, WindowHeight: 800, WindowMode: WindowModeNormal}}

	// Entering fullscreen: the frontend sends 0 dimensions so the last windowed
	// size survives while the mode flips.
	if err := a.SetWindowSize(0, 0, WindowModeFullscreen); err != nil {
		t.Fatalf("SetWindowSize: %v", err)
	}
	if a.config.WindowWidth != 1280 || a.config.WindowHeight != 800 {
		t.Fatalf("windowed size not preserved: got %dx%d", a.config.WindowWidth, a.config.WindowHeight)
	}
	if a.config.WindowMode != WindowModeFullscreen {
		t.Fatalf("mode = %q, want %q", a.config.WindowMode, WindowModeFullscreen)
	}

	// The change round-trips to disk.
	reloaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if reloaded.WindowMode != WindowModeFullscreen || reloaded.WindowWidth != 1280 || reloaded.WindowHeight != 800 {
		t.Fatalf("reloaded config = %+v", reloaded)
	}

	// Returning to a windowed size updates both dimensions and mode.
	if err := a.SetWindowSize(1000, 700, WindowModeNormal); err != nil {
		t.Fatalf("SetWindowSize: %v", err)
	}
	if a.config.WindowWidth != 1000 || a.config.WindowHeight != 700 || a.config.WindowMode != WindowModeNormal {
		t.Fatalf("windowed restore failed: %+v", a.config)
	}
}

func TestShutdownWaitsForAdmittedConfigPersistence(t *testing.T) {
	setTestHome(t)
	app := NewApp("")

	app.configMu.Lock()
	setterStarted := make(chan struct{})
	setterDone := make(chan error, 1)
	go func() {
		close(setterStarted)
		setterDone <- app.SetWindowSize(900, 700, WindowModeNormal)
	}()
	<-setterStarted
	// The setter is now admitted but blocked on configMu.
	time.Sleep(20 * time.Millisecond)

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.Shutdown() }()
	select {
	case err := <-shutdownDone:
		app.configMu.Unlock()
		assert.NoError(t, <-setterDone)
		t.Fatalf("Shutdown returned before admitted persistence completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	app.configMu.Unlock()
	require.NoError(t, <-setterDone)
	require.NoError(t, <-shutdownDone)
}

// A shutdown must not hang forever on an admitted operation that ignores a.ctx
// (a non-cancellable editor launch or filesystem scan). drainOperations bounds
// the wait, mirroring the sibling handler/relay drains bounded in this change.
func TestShutdownBoundsCtxIgnoringOperation(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	orig := operationDrainTimeout
	operationDrainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { operationDrainTimeout = orig })

	// Hold configMu so an admitted SetWindowSize blocks past a.ctx cancellation,
	// standing in for a ctx-ignoring editor/filesystem operation.
	app.configMu.Lock()
	setterStarted := make(chan struct{})
	setterDone := make(chan struct{})
	go func() {
		defer close(setterDone)
		close(setterStarted)
		_ = app.SetWindowSize(900, 700, WindowModeNormal)
	}()
	<-setterStarted
	time.Sleep(20 * time.Millisecond)

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.Shutdown() }()
	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
		// Returned despite the still-blocked operation: the drain is bounded.
	case <-time.After(2 * time.Second):
		app.configMu.Unlock()
		t.Fatal("Shutdown did not bound its wait on a ctx-ignoring admitted operation")
	}
	app.configMu.Unlock()
	// The abandoned straggler writes the config once it finally takes configMu.
	// Join it before returning: otherwise that write races t.TempDir()'s cleanup
	// (HOME points there), which intermittently fails the test with "directory not
	// empty" -- an artefact of the abandonment this test exists to assert.
	<-setterDone
}

// Shutdown's bounded drain is worthless if the step after it is unbounded. The
// straggler the drain abandons is precisely the one holding the transition gate
// -- ConnectSolo's beginOperation done() runs AFTER its transition release
// (defers unwind LIFO), so the drain can only time out while the gate is still
// held -- and the gate holder is parked in hub.NewServer (net.Listen, store open,
// migrations), which takes no context and so cannot be cancelled. Blocking on the
// gate would therefore hang Shutdown, and with it the process exit main defers it
// from, indefinitely.
func TestShutdownBoundsWaitForStuckTransition(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	orig := operationDrainTimeout
	operationDrainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { operationDrainTimeout = orig })

	// An un-cancellable startSolo, standing in for a flocked SQLite file or a
	// stuck migration: it ignores ctx exactly as hub.NewServer's context-less
	// store open does.
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSolo := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSolo) // so a failed assertion below never leaks the goroutine
	app.startSolo = func(context.Context) (*soloRuntime, error) {
		close(entered)
		<-release
		return nil, errors.New("solo startup abandoned")
	}

	connectDone := make(chan error, 1)
	go func() { connectDone <- app.ConnectSolo(context.Background()) }()
	<-entered

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.Shutdown() }()
	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
		// Returned while the transition is still stuck: the wait is bounded.
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown blocked on the transition gate held by an un-cancellable operation")
	}

	// The abandoned straggler must still unwind cleanly once released, without
	// committing a connection into the torn-down app.
	releaseSolo()
	require.Error(t, <-connectDone, "a solo start abandoned by shutdown must not commit")
	app.lifecycleMu.RLock()
	defer app.lifecycleMu.RUnlock()
	assert.Nil(t, app.connection)
}

// setTestHome sets HOME and USERPROFILE to one t.TempDir and returns it.
// os.UserHomeDir reads HOME on Unix and USERPROFILE on Windows; setting both
// ensures the redirect takes on every GOOS. It also clears the XDG base
// directory variables (and on Windows redirects APPDATA and LOCALAPPDATA under
// home) so that desktop config, data, state, and cache stay inside that home
// whatever the machine sets.
func setTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}
	return home
}

func makeConfigUnwritable(t *testing.T) {
	t.Helper()
	setTestHome(t)
	cfgPath, err := configPath()
	require.NoError(t, err)
	blocker := filepath.Dir(filepath.Dir(cfgPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(blocker), 0o700))
	require.NoError(t, os.WriteFile(blocker, []byte("not a directory"), 0o600))
}

func installTestConnection(app *App, proxy *HubProxy, solo soloInstance, hubURL string) *desktopConnection {
	// Through the production helper, not context.WithCancel(app.ctx): how the
	// connection lifetime relates to the App's IS what the ordering tests below
	// pin, so restating it here would let a revert pass them.
	ctx, stop := app.newConnectionContext()
	connection := &desktopConnection{
		ctx:    ctx,
		stop:   stop,
		proxy:  proxy,
		hubURL: hubURL,
	}
	if solo != nil {
		connection.solo = &soloRuntime{instance: solo}
	}
	// Under the lock: a ceremony goroutine reads app.connection there too, and
	// an unlocked write here races it.
	app.lifecycleMu.Lock()
	app.connection = connection
	app.lifecycleMu.Unlock()
	return connection
}

func TestConnectDistributedRollsBackWhenConfigSaveFails(t *testing.T) {
	makeConfigUnwritable(t)
	hub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hub.Close)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	require.Error(t, app.ConnectDistributed(context.Background(), hub.URL))
	require.Nil(t, app.connection)
	require.Empty(t, app.config.Mode)
	require.Empty(t, app.config.HubURL)
}

func TestConnectDistributedClosesTheEndpointAfterConfigSaveFails(t *testing.T) {
	makeConfigUnwritable(t)
	connected := make(chan struct{}, 1)
	closed := make(chan struct{}, 1)
	hub := hubtransporttest.NewUnstartedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	hub.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			select {
			case connected <- struct{}{}:
			default:
			}
		case http.StateClosed, http.StateHijacked:
			select {
			case closed <- struct{}{}:
			default:
			}
		case http.StateActive, http.StateIdle:
		}
	}
	hub.Start()
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	deadline, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)

	require.Error(t, app.ConnectDistributed(t.Context(), hub.URL))
	select {
	case <-connected:
	case <-deadline.Done():
		t.Fatal("the Hub probe did not establish a connection")
	}
	select {
	case <-closed:
	case <-deadline.Done():
		t.Fatal("the failed connection did not close its idle endpoint")
	}
}

// TestConnectDistributedWithStoredSessionCarriesTheCookieOnTheFirstProxiedRequest
// pins the wiring inside ConnectDistributed: the proxy that commits takes the
// PERSISTENT jar over sessionsDir(), so a session file left by the previous run
// reaches the first proxied request. A regression that passes a fresh in-memory
// jar instead silently drops the persisted session on every restart.
func TestConnectDistributedWithStoredSessionCarriesTheCookieOnTheFirstProxiedRequest(t *testing.T) {
	setTestHome(t)

	var mu sync.Mutex
	var proxiedCookie string
	hub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The probe shares the server; only the proxied request is under test.
		if r.URL.Path == "/first" {
			mu.Lock()
			proxiedCookie = r.Header.Get("Cookie")
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hub.Close)

	// A session file for this Hub's origin, as the run before a restart leaves it.
	base := mustParse(t, hub.URL)
	dir := sessionsDir()
	require.NotEmpty(t, dir)
	jar := openPersistentJar(base, dir)
	jar.SetCookies(base, []*http.Cookie{cookieFor(testSessionCookieName, "abc123")})
	require.FileExists(t, filepath.Join(dir, sessionFileName(base)))

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	require.NoError(t, app.ConnectDistributed(context.Background(), hub.URL))

	resp, _, err := app.ProxyHTTP(context.Background(), http.MethodGet, "/first", nil, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.Status)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, testSessionCookieName+"=abc123", proxiedCookie,
		"the first proxied request must carry the stored session cookie")
}

type recordingSoloInstance struct {
	workerID        string
	stops           int
	inspectBusyWork func(context.Context) busywork.Snapshot
}

func (*recordingSoloInstance) LocalListenURL() string { return "" }
func (*recordingSoloInstance) Wait() error            { return nil }
func (s *recordingSoloInstance) Stop() error {
	s.stops++
	return nil
}
func (s *recordingSoloInstance) InspectBusyWork(ctx context.Context) busywork.Snapshot {
	if s.inspectBusyWork != nil {
		return s.inspectBusyWork(ctx)
	}
	return busywork.Snapshot{}
}

// inspectingSoloInstance runs onStop while the solo runtime is stopping, which
// is the only moment from which the teardown's ORDER is observable.
type inspectingSoloInstance struct {
	onStop  func()
	stopErr error
}

func (*inspectingSoloInstance) LocalListenURL() string { return "" }
func (*inspectingSoloInstance) Wait() error            { return nil }
func (*inspectingSoloInstance) InspectBusyWork(context.Context) busywork.Snapshot {
	return busywork.Snapshot{}
}
func (s *inspectingSoloInstance) Stop() error {
	if s.onStop != nil {
		s.onStop()
	}
	return s.stopErr
}

// idleTestRelay returns a channel relay on a live WebSocket that never speaks,
// with its lifetime parented on the connection exactly as openRelay does. A real
// socket is needed because detach force-closes it; nothing is read from it
// because these tests are about WHEN it is torn down, not what crossed it.
//
// The parent matters more than the socket: a relay built on context.Background()
// survives any teardown order, so a test using one can only ever observe
// bookkeeping.
func idleTestRelay(t *testing.T, parent context.Context) *ChannelRelay {
	t.Helper()
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"channel-relay"}})
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(parent)
	t.Cleanup(cancel)
	wsURL := "ws" + server.URL[len("http"):]
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"channel-relay"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &ChannelRelay{
		kind:   controlRelayKind,
		ws:     ws,
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
		emit:   func(*desktoppb.Event) {},
	}
}

// The Worker's shutdown ends with a broadcast that travels Worker -> Hub ->
// channel relay -> webview, so the relay has to outlive the solo runtime. It
// used to be closed first, which meant the terminal-disconnect notice was
// written to a transport with no far end.
func TestShutdownStopsSoloBeforeClosingTheRelay(t *testing.T) {
	setTestHome(t)
	app := NewApp("")

	var relayLiveDuringStop atomic.Bool
	solo := &inspectingSoloInstance{}
	connection := installTestConnection(app, nil, solo, "")
	relay := idleTestRelay(t, connection.ctx)
	connection.relay = relay
	// The relay's own context, captured directly -- not app.connection.relay
	// under the lock. The slot being populated says only that phase C has not
	// run; what the Worker's farewell actually needs is a transport that is
	// still LIVE, and readLoop exits without emitting the moment this context is
	// done. Holding the relay directly also means no lock is taken here, so a
	// regression that puts phase B back under the write lock fails the assertion
	// instead of deadlocking the suite.
	solo.onStop = func() { relayLiveDuringStop.Store(relay.ctx.Err() == nil) }

	require.NoError(t, app.Shutdown())

	assert.True(t, relayLiveDuringStop.Load(),
		"the relay's transport must still be live while the worker drains through it")
	assert.Error(t, relay.ctx.Err(), "and must be torn down once the hub has stopped")
	assert.Nil(t, app.connection, "the connection must be gone once the hub has stopped")
}

func TestSwitchModeStopsSoloBeforeClosingTheRelay(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	var relayLiveDuringStop atomic.Bool
	solo := &inspectingSoloInstance{}
	connection := installTestConnection(app, nil, solo, "")
	relay := idleTestRelay(t, connection.ctx)
	connection.relay = relay
	app.config.Mode = "solo"
	solo.onStop = func() { relayLiveDuringStop.Store(relay.ctx.Err() == nil) }

	outcome, err := app.SwitchMode()
	require.NoError(t, err)
	require.Empty(t, outcome.cleanupErrors)

	assert.True(t, relayLiveDuringStop.Load(),
		"the relay's transport must still be live while the worker drains through it")
	assert.Error(t, relay.ctx.Err(), "and must be torn down once the hub has stopped")
	assert.Nil(t, app.connection)
}

// Shutdown proceeds WITHOUT the transition gate when a concurrent SwitchMode
// overruns the drain deadline, so two teardowns can run against one connection.
// Phase A claims it under the lock that read it, so only the first ever reaches
// the runtime. When the claim was deferred to phase C instead, the second
// teardown got the same *soloRuntime and re-entered Instance.Stop -- whose final
// Worker join is unbounded -- wedging main's deferred exit on exactly the hazard
// Shutdown's bounded drain exists to avoid.
//
// The re-entry is driven from inside phase B (where no lock is held), which is
// precisely the window the real race opens.
func TestDisconnectClaimsTheConnectionSoOnlyOneTeardownStopsSolo(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { _ = app.Shutdown() })

	var stops, reentries atomic.Int32
	var nestedErr error
	solo := &inspectingSoloInstance{}
	solo.onStop = func() {
		stops.Add(1)
		// Bounded so a regression fails the assertion instead of recursing until
		// the stack blows.
		if reentries.Add(1) == 1 {
			nestedErr = app.disconnectAndStopLocalRuntime()
		}
	}
	installTestConnection(app, nil, solo, "")

	require.NoError(t, app.disconnectAndStopLocalRuntime())
	require.NoError(t, nestedErr)

	assert.Equal(t, int32(1), stops.Load(),
		"a second teardown entering during phase B must not stop the same runtime again")
	assert.Nil(t, app.connection)
}

// idleClosingTransport records http.Client.CloseIdleConnections reaching the
// transport. net/http forwards that call to any Transport exposing the method,
// which is what makes the timing observable at all.
type idleClosingTransport struct{ onCloseIdle func() }

func (*idleClosingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("idleClosingTransport does not serve requests")
}

func (t *idleClosingTransport) CloseIdleConnections() { t.onCloseIdle() }

// The mirror image of the relay ordering: idle proxy connections must be
// dropped BEFORE the Hub stops, or on Windows they pin named-pipe handles
// across solo.Stop() and the next ListenPipe fails. Splitting the teardown so
// relays outlive the Hub must not carry this along with them.
func TestShutdownClosesIdleProxyConnectionsBeforeStoppingSolo(t *testing.T) {
	setTestHome(t)
	app := NewApp("")

	var idleClosed atomic.Bool
	transport := &idleClosingTransport{onCloseIdle: func() { idleClosed.Store(true) }}
	proxy := &HubProxy{
		client:   &http.Client{Transport: transport},
		wsClient: &http.Client{Transport: transport},
	}

	var closedBeforeStop atomic.Bool
	solo := &inspectingSoloInstance{
		onStop: func() { closedBeforeStop.Store(idleClosed.Load()) },
	}
	installTestConnection(app, proxy, solo, "")

	require.NoError(t, app.Shutdown())

	assert.True(t, closedBeforeStop.Load(),
		"idle proxy connections must be dropped before the hub stops")
}

// A solo runtime that fails to stop still leaves relays and tunnels pointing at
// a Hub that is going away, so the second phase is not conditional on the first
// having succeeded.
func TestShutdownClosesTheRelayWhenStoppingSoloFails(t *testing.T) {
	setTestHome(t)
	app := NewApp("")

	wantErr := errors.New("hub serve failed")
	connection := installTestConnection(app, nil, &inspectingSoloInstance{stopErr: wantErr}, "")
	relay := idleTestRelay(t, connection.ctx)
	connection.relay = relay

	require.ErrorIs(t, app.Shutdown(), wantErr)

	assert.Nil(t, app.connection)
	assert.Error(t, relay.ctx.Err(), "the relay must be detached even when the hub stop failed")
}

func TestSwitchModeDoesNotDisconnectWhenConfigSaveFails(t *testing.T) {
	makeConfigUnwritable(t)
	solo := &recordingSoloInstance{}
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, "https://hub.example"), solo, "https://hub.example")
	app.config.Mode = "solo"

	_, err := app.SwitchMode()
	require.Error(t, err)
	require.Equal(t, solo, app.connection.solo.instance)
	require.NotNil(t, app.connection.proxy)
	require.Equal(t, "solo", app.config.Mode)
	require.Zero(t, solo.stops)

	app.config = &DesktopConfig{}
	require.NoError(t, app.Shutdown())
}

func TestShutdownCancelsDistributedProbe(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	hub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(hub.Close)
	setTestHome(t)
	app := NewApp("")
	connectDone := make(chan error, 1)
	go func() { connectDone <- app.ConnectDistributed(context.Background(), hub.URL) }()
	<-entered

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- app.Shutdown() }()
	select {
	case err := <-shutdownDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		close(release)
		assert.ErrorIs(t, <-connectDone, context.Canceled)
		assert.NoError(t, <-shutdownDone)
		t.Fatal("Shutdown did not cancel the in-flight Hub probe")
	}
	require.ErrorIs(t, <-connectDone, context.Canceled)
	close(release)
}

func TestConnectRequiresLauncherState(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	installTestConnection(app, mustNewProxy(t, "https://original.example"), nil, "https://original.example")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	err := app.ConnectDistributed(context.Background(), "https://replacement.example")
	require.ErrorContains(t, err, "already connected")
	require.Equal(t, "https://original.example", app.connection.proxy.baseURL)
}

func TestConnectDistributedRepeatsTheCurrentCanonicalHub(t *testing.T) {
	server := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	require.NoError(t, app.ConnectDistributed(t.Context(), server.URL))
	connection := app.connection
	require.NoError(t, app.ConnectDistributed(t.Context(), server.URL))

	assert.Same(t, connection, app.connection)
}

func TestConnectDistributedRejectsInvalidHubOrigin(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	for _, raw := range []string{
		"https://.",
		"https://-bad.example",
	} {
		t.Run(raw, func(t *testing.T) {
			err := app.ConnectDistributed(t.Context(), raw)
			require.Error(t, err)
			assert.ErrorContains(t, err, raw, "error must keep the rejected Hub URL instead of an empty string")
		})
	}
}

// The window mode crosses the wire as the CONTRACT TOKEN, unchanged. There is
// no enum to bridge and therefore nothing that can rewrite an unrecognized
// value to a default behind the shell's back -- the shell normalizes once,
// where the policy that reads the mode lives.
func TestWindowModeCrossesTheWireVerbatim(t *testing.T) {
	for _, mode := range []string{WindowModeNormal, WindowModeMaximized, WindowModeFullscreen, "", "bogus"} {
		assert.Equal(t, mode, configToProto(&DesktopConfig{WindowMode: mode}).WindowMode,
			"the sidecar stores this vocabulary and must not interpret it")
	}
	// The Go constants ARE the contract tokens, so no second spelling exists.
	assert.Equal(t, contracts.WindowModeMaximized, WindowModeMaximized)
	assert.Equal(t, contracts.WindowModeFullscreen, WindowModeFullscreen)
}

// TestConnectSoloDoesNotBlockLifecycleReadersDuringStartup guards the invariant
// that ConnectSolo releases lifecycleMu across solo.Start: SidecarInfo,
// ProxyHTTP, SendChannelMessage and CreateTunnel take the read lock, so
// holding the write lock across the (multi-second on a cold DB) Hub startup
// wedges every frontend reader. The sibling relay/distributed paths release
// the lock across their blocking I/O for the same reason.
func TestConnectSoloDoesNotBlockLifecycleReadersDuringStartup(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	entered := make(chan struct{})
	app.startSolo = func(ctx context.Context) (*soloRuntime, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}

	connectDone := make(chan error, 1)
	go func() { connectDone <- app.ConnectSolo(context.Background()) }()
	<-entered

	// ConnectSolo is still parked in startSolo here.
	select {
	case err := <-connectDone:
		t.Fatalf("ConnectSolo returned before the simulated startup completed: %v", err)
	default:
	}

	// SidecarInfo takes lifecycleMu.RLock(); it must complete while the
	// (simulated) Hub startup is still in flight.
	readerDone := make(chan struct{})
	go func() {
		_ = app.SidecarInfo()
		close(readerDone)
	}()
	select {
	case <-readerDone:
	case <-time.After(time.Second):
		t.Fatal("SidecarInfo blocked behind the in-flight solo startup")
	}

	// Cleanup's Shutdown cancels a.ctx (and thus connectionCtx), which unblocks
	// startSolo; ConnectSolo then unwinds without ever committing a connection.
}

// TestSwitchModeDoesNotBlockLifecycleReadersDuringSoloStop guards the symmetric
// invariant to the start path above: SwitchMode/Shutdown must release
// lifecycleMu across the blocking solo.Stop() (the Hub's full graceful
// shutdown), or every SidecarInfo/ProxyHTTP/SendChannelMessage reader wedges
// behind the write lock for that whole window.
func TestSwitchModeDoesNotBlockLifecycleReadersDuringSoloStop(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	entered := make(chan struct{})
	release := make(chan struct{})
	solo := blockingSoloInstance{entered: entered, release: release}
	installTestConnection(app, mustNewProxy(t, "https://hub.example"), solo, "https://hub.example")
	app.config.Mode = "solo"

	switchDone := make(chan error, 1)
	go func() {
		_, err := app.SwitchMode()
		switchDone <- err
	}()
	<-entered

	// SwitchMode is parked in solo.Stop() here.
	select {
	case err := <-switchDone:
		t.Fatalf("SwitchMode returned before the simulated solo stop completed: %v", err)
	default:
	}

	// SidecarInfo takes lifecycleMu.RLock(); it must complete while solo.Stop()
	// is still in flight, i.e. lifecycleMu is released across stopSolo.
	readerDone := make(chan struct{})
	go func() {
		_ = app.SidecarInfo()
		close(readerDone)
	}()
	select {
	case <-readerDone:
	case <-time.After(time.Second):
		t.Fatal("SidecarInfo blocked behind the in-flight solo stop")
	}

	close(release)
	require.NoError(t, <-switchDone)
}

// TestResetTunnelsBumpsChannelEpochAndKeepsConnection pins the identity-change
// reset the frontend fires on logout: ResetTunnels must tear down tunnels and
// invalidate the pooled-channel epoch (so a cached channel authenticated as the
// previous user can never be reused) WITHOUT dropping the sidecar<->Hub
// connection, which the next login still needs.
func TestResetTunnelsBumpsChannelEpochAndKeepsConnection(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	// Simulate an established connection; ResetTunnels must leave it alone.
	connectionCtx, connectionStop := context.WithCancel(context.Background())
	defer connectionStop()
	app.lifecycleMu.Lock()
	app.connection = &desktopConnection{ctx: connectionCtx, stop: connectionStop, hubURL: "https://hub.example"}
	app.lifecycleMu.Unlock()

	before := app.tunnels.currentEpoch()
	require.NoError(t, app.ResetTunnels(before))

	assert.NotEqual(t, before, app.tunnels.currentEpoch(),
		"ResetTunnels must rotate the channel epoch so no cached channel survives the identity change")
	assert.Empty(t, listTunnelRows(t, app.tunnels, testTunnelOwner), "no tunnel may survive the reset")
	app.lifecycleMu.RLock()
	defer app.lifecycleMu.RUnlock()
	require.NotNil(t, app.connection, "ResetTunnels must not drop the sidecar<->Hub connection")
	assert.NoError(t, app.connection.ctx.Err(), "the connection lifetime must survive the reset")
}

// TestResetTunnelsReplayOfRetiredEpochIsANoOp pins the reset's fencing: a
// request that specifies an epoch an earlier reset already retired is a replay of that
// reset. It must succeed WITHOUT touching the successor state, so a late
// identity-change teardown can never clear the next identity's tunnels and a
// retry after an uncertain delivery is harmless.
func TestResetTunnelsReplayOfRetiredEpochIsANoOp(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	retired := app.tunnels.currentEpoch()
	require.NoError(t, app.ResetTunnels(retired))
	successor := app.tunnels.currentEpoch()
	require.NotEqual(t, retired, successor)

	require.NoError(t, app.ResetTunnels(retired),
		"a replay of a retired epoch succeeds")
	assert.Equal(t, successor, app.tunnels.currentEpoch(),
		"a replay must not rotate the successor epoch")
}

func TestResetTunnelsReplayDoesNotLockSshCredentials(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	retired := app.tunnels.currentEpoch()
	require.NoError(t, app.ResetTunnels(retired))

	// Unlock a credential AFTER the first reset rotated the epoch.
	seedVaultPasswordForTest(t, app.sshAuth, "host-keep", "fresh-secret")
	_, pwds := app.sshAuth.Counts()
	require.Equal(t, 1, pwds)

	// Replaying the retired epoch must NOT lock the new session's SSH credentials.
	require.NoError(t, app.ResetTunnels(retired))
	_, pwds = app.sshAuth.Counts()
	assert.Equal(t, 1, pwds, "retired-epoch ResetTunnels replay must not lock SSH credentials")

	// Resetting the active epoch MUST lock SSH credentials.
	require.NoError(t, app.ResetTunnels(app.tunnels.currentEpoch()))
	_, pwds = app.sshAuth.Counts()
	assert.Zero(t, pwds, "active-epoch ResetTunnels must lock SSH credentials")
}

func TestCreateTunnelDistributedPartitionsChannelByProxyJarCookie(t *testing.T) {
	setTestHome(t)

	var seenCookies []string
	var seenMu sync.Mutex
	hub := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMu.Lock()
		seenCookies = append(seenCookies, r.Header.Get("Cookie"))
		seenMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hub.Close)

	proxy := mustNewProxy(t, hub.URL)
	hubURLParsed, err := url.Parse(hub.URL)
	require.NoError(t, err)
	proxy.client.Jar.SetCookies(hubURLParsed, []*http.Cookie{{
		Name:  contracts.SessionCookieName,
		Value: "session-A",
		Path:  "/",
	}})

	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	installTestConnection(app, proxy, nil, hub.URL)
	app.applyProxyToTunnels(proxy)

	app.tunnels.listen = func(network, _ string) (net.Listener, error) {
		return net.Listen(network, "127.0.0.1:0")
	}

	var openCalls atomic.Int32
	app.tunnels.pool.openCh = func(ctx context.Context, _ string, _ string, opts *tunnelpkg.OpenChannelOptions) (*managedChannel, error) {
		openCalls.Add(1)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, hub.URL+"/probe", nil)
		if reqErr != nil {
			return nil, reqErr
		}
		resp, doErr := opts.HTTPClient.Do(req)
		if doErr != nil {
			return nil, doErr
		}
		_ = resp.Body.Close()
		ch, _ := newTestManagedChannel()
		return ch, nil
	}

	epoch := app.tunnels.currentEpoch()
	t1, err := app.CreateTunnel(t.Context(), TunnelConfig{
		WorkerID:              "worker-1",
		Type:                  tunnelTypeSocks5,
		BindAddr:              "127.0.0.1",
		BindPort:              0,
		ExpectedUserID:        testTunnelOwner,
		ExpectedWorkerKeysHex: testExpectedWorkerKeysHex,
		ChannelEpoch:          epoch,
	})
	require.NoError(t, err)
	require.NotNil(t, t1)
	assert.Equal(t, int32(1), openCalls.Load())

	wantKeyA := sha256.Sum256([]byte(contracts.SessionCookieName + "=session-A"))
	app.tunnels.mu.Lock()
	tun1 := app.tunnels.tunnels[t1.ID]
	app.tunnels.mu.Unlock()
	require.NotNil(t, tun1)
	assert.Equal(t, wantKeyA, tun1.expect.credentialKey,
		"CreateTunnel must partition pooled channel by sha256 of proxy jar Cookie header")

	// Rotate proxy jar cookie to session-B; next CreateTunnel must open a distinct
	// channel rather than reusing session-A's cached channel.
	proxy.client.Jar.SetCookies(hubURLParsed, []*http.Cookie{{
		Name:  contracts.SessionCookieName,
		Value: "session-B",
		Path:  "/",
	}})

	t2, err := app.CreateTunnel(t.Context(), TunnelConfig{
		WorkerID:              "worker-1",
		Type:                  tunnelTypeSocks5,
		BindAddr:              "127.0.0.1",
		BindPort:              0,
		ExpectedUserID:        testTunnelOwner,
		ExpectedWorkerKeysHex: testExpectedWorkerKeysHex,
		ChannelEpoch:          epoch,
	})
	require.NoError(t, err)
	require.NotNil(t, t2)
	assert.Equal(t, int32(2), openCalls.Load(),
		"rotating proxy jar cookie must open a distinct pooled channel instead of reusing session-A")

	seenMu.Lock()
	assert.Equal(t, []string{
		contracts.SessionCookieName + "=session-A",
		contracts.SessionCookieName + "=session-B",
	}, seenCookies)
	seenMu.Unlock()
}

// TestResetTunnelsRejectedDuringShutdown confirms the reset rides the same
// operation gate as every other RPC: once shutdown begins it is refused
// instead of racing the teardown.
func TestResetTunnelsRejectedDuringShutdown(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	require.NoError(t, app.Shutdown())

	err := app.ResetTunnels(app.tunnels.currentEpoch())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutting down")
}

// TestShutdownClosesIdleConnectionsOfARealProxy is the half the fake could not
// carry.
//
// TestShutdownClosesIdleProxyConnectionsBeforeStoppingSolo builds a HubProxy
// literal over idleClosingTransport, which implements CloseIdleConnections
// itself — so it proves the ORDER and nothing about the transport a production
// proxy actually holds. A lane client's transport is a wrapper chain, and
// net/http reaches idle connections through an OPTIONAL interface, so a wrapper
// that carries RoundTrip alone makes the whole teardown a silent no-op. This
// builds the real thing and measures the connection.
func TestShutdownClosesIdleConnectionsOfARealProxy(t *testing.T) {
	setTestHome(t)

	var conns atomic.Int64
	hub := hubtransporttest.NewUnstartedServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	hub.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			conns.Add(1)
		case http.StateClosed, http.StateHijacked:
			conns.Add(-1)
		case http.StateActive, http.StateIdle:
			// Both are transitions of a connection this already counted.
		}
	}
	hub.Start()

	endpoint, err := hubtransport.New(hub.URL)
	require.NoError(t, err)
	proxy := newProxyForEndpoint(endpoint, mustNewMemoryJar())
	require.NotNil(t, proxy.endpoint, "a production proxy holds the endpoint that owns every transport")

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, hub.URL+"/rpc", nil)
	require.NoError(t, err)
	resp, err := proxy.client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Eventually(t, func() bool { return conns.Load() > 0 }, time.Second, 5*time.Millisecond,
		"the request must leave a connection for the teardown to close")

	proxy.closeIdleConnections()

	assert.Eventually(t, func() bool { return conns.Load() == 0 }, time.Second, 5*time.Millisecond,
		"the teardown must reach the transport behind the lane wrappers")
}

// TestSetDesktopBehaviorPersists is the twin of TestSetWindowSizePersistsMode
// for the window-behaviour cache. The shell reads that cache at launch, before
// the webview exists, so a value that does not reach disk means the next login
// launch decides on the built-in defaults instead of the user's choice.
func TestSetDesktopBehaviorPersists(t *testing.T) {
	setTestHome(t)
	a := &App{config: &DesktopConfig{WindowWidth: 1280, WindowHeight: 800, WindowMode: WindowModeNormal}}

	err := a.SetDesktopBehavior(DesktopBehavior{
		TrayEnabled:    true,
		TrayOnClose:    contracts.TrayOnCloseQuit,
		TrayOnMinimize: contracts.TrayOnMinimizeTray,
		StartMinimized: contracts.StartMinimizedMinimized,
	})
	require.NoError(t, err)

	reloaded, err := LoadConfig()
	require.NoError(t, err)
	assert.True(t, reloaded.TrayEnabled)
	// The expected side carries the field's DEFINED type. testify compares
	// dynamic types, so an untyped constant would arrive as a plain `string`
	// and never match.
	assert.Equal(t, TrayOnClose(contracts.TrayOnCloseQuit), reloaded.TrayOnClose)
	assert.Equal(t, TrayOnMinimize(contracts.TrayOnMinimizeTray), reloaded.TrayOnMinimize)
	assert.Equal(t, StartMinimized(contracts.StartMinimizedMinimized), reloaded.StartMinimized)

	// The geometry beside it is untouched: the two writes go through the same
	// updateConfig, and one clobbering the other would lose the window size.
	assert.Equal(t, 1280, reloaded.WindowWidth)
	assert.Equal(t, WindowModeNormal, reloaded.WindowMode)

	// Every push carries the whole set, so turning the tray off must clear the
	// behaviour that only applied while it was on.
	err = a.SetDesktopBehavior(DesktopBehavior{
		TrayEnabled:    false,
		TrayOnClose:    contracts.TrayOnCloseTray,
		TrayOnMinimize: contracts.TrayOnMinimizeTaskbar,
		StartMinimized: contracts.StartMinimizedWindow,
	})
	require.NoError(t, err)
	reloaded, err = LoadConfig()
	require.NoError(t, err)
	assert.False(t, reloaded.TrayEnabled)
	assert.Equal(t, TrayOnClose(contracts.TrayOnCloseTray), reloaded.TrayOnClose)
}

// A push that changes nothing must not rewrite the file. The shell sends the
// whole resolved set on every webview mount, and this guard is what makes that
// free -- so the shell needs no second copy of the set to compare against, and
// no copy can drift from the config that is the authority.
func TestUpdateConfigSkipsAWriteThatChangesNothing(t *testing.T) {
	makeConfigUnwritable(t)
	behavior := DesktopBehavior{
		TrayEnabled:    true,
		TrayOnClose:    contracts.TrayOnCloseQuit,
		TrayOnMinimize: contracts.TrayOnMinimizeTray,
		StartMinimized: contracts.StartMinimizedMinimized,
	}
	a := &App{config: &DesktopConfig{
		TrayEnabled:    behavior.TrayEnabled,
		TrayOnClose:    behavior.TrayOnClose,
		TrayOnMinimize: behavior.TrayOnMinimize,
		StartMinimized: behavior.StartMinimized,
	}}

	// The config already holds this set, so nothing reaches a disk that
	// SaveConfig cannot write to.
	require.NoError(t, a.SetDesktopBehavior(behavior))

	// A set that DIFFERS still reaches SaveConfig and still reports its
	// failure: the guard must skip a no-op write, never a real one.
	behavior.TrayEnabled = false
	require.Error(t, a.SetDesktopBehavior(behavior))
}

// A config written before these fields existed, or by a shell that never
// pushed, carries the EMPTY token, and the sidecar passes that through
// unchanged: normalizing it here would be a second authority over a rule the
// Rust shell already applies where the policy lives.
func TestUnsetDesktopBehaviorCrossesTheWireEmpty(t *testing.T) {
	proto := configToProto(&DesktopConfig{})
	assert.False(t, proto.TrayEnabled)
	assert.Empty(t, proto.TrayOnClose)
	assert.Empty(t, proto.TrayOnMinimize)
	assert.Empty(t, proto.StartMinimized)
	assert.Empty(t, proto.WindowMode)
}

// Each token crosses to the wire unchanged, or the cache the shell reads at
// launch would disagree with the preference that wrote it.
func TestDesktopBehaviorTokensCrossTheWireVerbatim(t *testing.T) {
	for _, token := range []TrayOnClose{contracts.TrayOnCloseTray, contracts.TrayOnCloseQuit} {
		assert.Equal(t, string(token), configToProto(&DesktopConfig{TrayOnClose: token}).TrayOnClose)
	}
	for _, token := range []TrayOnMinimize{contracts.TrayOnMinimizeTray, contracts.TrayOnMinimizeTaskbar} {
		assert.Equal(t, string(token), configToProto(&DesktopConfig{TrayOnMinimize: token}).TrayOnMinimize)
	}
	for _, token := range []StartMinimized{contracts.StartMinimizedWindow, contracts.StartMinimizedMinimized} {
		assert.Equal(t, string(token), configToProto(&DesktopConfig{StartMinimized: token}).StartMinimized)
	}
}

// The RPC arm is what wires the four payload fields onto the four config
// fields, and two of them accept the same token ("tray" is both
// contracts.TrayOnCloseTray and contracts.TrayOnMinimizeTray). A swap there was
// invisible while the setter took four positional strings; the defined types
// make it a compile error, and this pins the mapping itself.
func TestSetDesktopBehaviorMapsEachFieldToItsOwnSetting(t *testing.T) {
	setTestHome(t)
	a := &App{config: &DesktopConfig{}}

	// Deliberately asymmetric: every field takes a value no other field can
	// take, so a crossed wire changes the answer.
	require.NoError(t, a.SetDesktopBehavior(DesktopBehavior{
		TrayEnabled:    true,
		TrayOnClose:    contracts.TrayOnCloseQuit,
		TrayOnMinimize: contracts.TrayOnMinimizeTaskbar,
		StartMinimized: contracts.StartMinimizedMinimized,
	}))

	proto := configToProto(a.config)
	assert.True(t, proto.TrayEnabled)
	assert.Equal(t, contracts.TrayOnCloseQuit, proto.TrayOnClose)
	assert.Equal(t, contracts.TrayOnMinimizeTaskbar, proto.TrayOnMinimize)
	assert.Equal(t, contracts.StartMinimizedMinimized, proto.StartMinimized)
}

func TestAppInspectLocalBusyWork_LauncherAndDistributedModes(t *testing.T) {
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

	// Disconnected (launcher) mode returns empty snapshot with nil error.
	got, err := app.InspectLocalBusyWork(context.Background())
	require.NoError(t, err)
	assert.Zero(t, got)

	// Distributed mode without a running local Worker returns empty snapshot with nil error.
	installTestConnection(app, nil, nil, "https://remote.example.com")

	got, err = app.InspectLocalBusyWork(context.Background())
	require.NoError(t, err)
	assert.Zero(t, got)
}

func TestAppInspectLocalBusyWork_SoloForwardsSnapshotLinksCancelAndReleasesLifecycleLock(t *testing.T) {
	t.Run("forwards snapshot and releases lifecycleMu during scan", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		want := busywork.Snapshot{
			Agents: []busywork.Agent{
				{
					TabID:                 "agent-1",
					Title:                 "Refactor auth",
					ActiveBackgroundTasks: []string{"Run unit tests"},
					ActiveChildAgents:     []string{"Codebase reviewer"},
				},
			},
			Terminals: []busywork.Terminal{
				{
					TabID:      "term-1",
					Title:      "Dev server",
					Processes:  []busywork.TerminalProcess{{PID: 51234, Name: "node"}},
					TotalCount: 1,
				},
			},
			SideChats: []busywork.SideChat{{ChatID: "chat-1", Title: "Why does the retry wait twice?"}},
		}

		entered := make(chan struct{})
		release := make(chan struct{})
		inst := &recordingSoloInstance{
			inspectBusyWork: func(context.Context) busywork.Snapshot {
				close(entered)
				<-release
				return want
			},
		}

		installTestConnection(app, nil, inst, "")

		type result struct {
			busy busywork.Snapshot
			err  error
		}
		resCh := make(chan result, 1)
		go func() {
			busy, err := app.InspectLocalBusyWork(context.Background())
			resCh <- result{busy: busy, err: err}
		}()

		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			t.Fatal("InspectBusyWork was not entered")
		}

		// Acquire the write lock on lifecycleMu while InspectBusyWork is blocked.
		// Holding the read lock across InspectBusyWork would deadlock here.
		lockAcquired := make(chan struct{})
		go func() {
			app.lifecycleMu.Lock()
			close(lockAcquired)
			app.lifecycleMu.Unlock()
		}()
		select {
		case <-lockAcquired:
		case <-time.After(30 * time.Second):
			close(release)
			t.Fatal("lifecycleMu write lock blocked while InspectBusyWork was in flight")
		}

		close(release)
		res := <-resCh
		require.NoError(t, res.err)
		assert.Equal(t, want, res.busy)
	})

	t.Run("cancelling connection lifetime context cancels inspection context", func(t *testing.T) {
		app := NewApp("")
		t.Cleanup(func() { require.NoError(t, app.Shutdown()) })

		entered := make(chan struct{})
		observedCancel := make(chan error, 1)
		inst := &recordingSoloInstance{
			inspectBusyWork: func(ctx context.Context) busywork.Snapshot {
				close(entered)
				<-ctx.Done()
				observedCancel <- ctx.Err()
				return busywork.Snapshot{}
			},
		}

		conn := installTestConnection(app, nil, inst, "")

		done := make(chan error, 1)
		go func() {
			_, err := app.InspectLocalBusyWork(context.Background())
			done <- err
		}()

		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			conn.stop()
			t.Fatal("InspectBusyWork was not entered")
		}

		conn.stop()

		select {
		case err := <-observedCancel:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(30 * time.Second):
			t.Fatal("InspectBusyWork context did not cancel when connection.ctx ended")
		}
		require.NoError(t, <-done)
	})
}

func TestAppInspectLocalBusyWork_ShutdownInProgress(t *testing.T) {
	app := NewApp("")
	require.NoError(t, app.Shutdown())

	got, err := app.InspectLocalBusyWork(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutting down")
	assert.Zero(t, got)
}

func (w *recordingSoloInstance) WorkerID() string {
	return w.workerID
}

func (*inspectingSoloInstance) WorkerID() string { return "solo-worker-inspecting" }
