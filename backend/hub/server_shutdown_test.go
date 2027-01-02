package hub

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/drain"
)

// A Hub that stops because something failed must SAY so, at the moment it
// stops. Reporting the cause only through the aggregate error Serve returns is
// what left a user's bug report showing a Hub that stopped for no stated
// reason.
func TestLogShutdownCauseReportsAFatalCause(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	fatal := errors.New("revocation watcher lease lost: holder h1")
	cancel(fatal)

	logShutdownCause(ctx)

	out := logs.String()
	assert.Contains(t, out, "hub shutting down after a fatal error")
	assert.Contains(t, out, "revocation watcher lease lost", "the cause must be readable without the returned error")
	assert.Contains(t, out, "level=ERROR", "a fatal stop must not be logged at INFO alongside ordinary shutdowns")
}

// An exit somebody asked for carries nothing worth a field, and must not be
// dressed up as a failure: a Ctrl-C that logged at ERROR would train operators
// to ignore the level that matters.
func TestLogShutdownCauseStaysQuietForARequestedStop(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(nil) // what a Ctrl-C reaching Serve's parent context looks like

	logShutdownCause(ctx)

	out := logs.String()
	assert.Contains(t, out, "hub shutting down...")
	assert.NotContains(t, out, "fatal")
	assert.NotContains(t, out, "level=ERROR")
}

type closeErrorListener struct {
	err error
}

func (*closeErrorListener) Accept() (net.Conn, error) { return nil, net.ErrClosed }
func (l *closeErrorListener) Close() error            { return l.err }
func (*closeErrorListener) Addr() net.Addr            { return &net.TCPAddr{} }

func TestServerTeardownErrorsPreserveServeAndCleanupFailures(t *testing.T) {
	serveErr := errors.New("serve failed")
	tcpListenerErr := errors.New("tcp listener failed")
	localListenerErr := errors.New("local listener failed")
	httpShutdownErr := errors.New("http shutdown failed")
	httpCloseErr := errors.New("http close failed")
	watcherErr := errors.New("watcher close failed")
	storeErr := errors.New("store close failed")

	err := serverTeardownErrors{
		primary:       serveErr,
		tcpListener:   tcpListenerErr,
		localListener: localListenerErr,
		httpShutdown:  httpShutdownErr,
		httpClose:     httpCloseErr,
		watcherClose:  watcherErr,
		storeClose:    storeErr,
	}.finalize()
	require.ErrorIs(t, err, serveErr)
	require.ErrorIs(t, err, tcpListenerErr)
	require.ErrorIs(t, err, localListenerErr)
	require.ErrorIs(t, err, httpShutdownErr)
	require.ErrorIs(t, err, httpCloseErr)
	require.ErrorIs(t, err, watcherErr)
	require.ErrorIs(t, err, storeErr)
	require.ErrorContains(t, err, "TCP listener")
	require.ErrorContains(t, err, "local listener")
	require.ErrorContains(t, err, "shut down HTTP server")
	require.ErrorContains(t, err, "force-close HTTP server")
	require.ErrorContains(t, err, "close revocation watcher")
	require.ErrorContains(t, err, "close store")
}

func TestServerTeardownErrorsReturnNilWithoutFailures(t *testing.T) {
	require.NoError(t, (serverTeardownErrors{}).finalize())
}

// A watcher lease-loss that raced a listener error into Serve's select is left
// buffered in Errors() when the listener case wins; foldPendingWatcherError must
// recover it into primary so the aggregate reports the most process-fatal cause.
func TestFoldPendingWatcherErrorRecoversRacedLeaseLoss(t *testing.T) {
	leaseLost := errors.New("revocation watcher lease lost")
	watcherErrors := make(chan error, 1)
	watcherErrors <- leaseLost

	// The listener case won the select, so primary carries only the listener error.
	teardownErrs := serverTeardownErrors{tcpListener: errors.New("serve: use of closed network connection")}
	teardownErrs.foldPendingWatcherError(watcherErrors)

	require.ErrorIs(t, teardownErrs.finalize(), leaseLost, "the raced lease-loss must not be dropped")
	require.ErrorContains(t, teardownErrs.finalize(), "revocation watcher failed")
}

// When the select already consumed the watcher error (primary set),
// foldPendingWatcherError must NOT drain the channel again or overwrite it.
func TestFoldPendingWatcherErrorSkipsWhenPrimarySet(t *testing.T) {
	watcherErrors := make(chan error, 1)
	watcherErrors <- errors.New("a second fatal that must be ignored")

	primary := errors.New("revocation watcher failed: original cause")
	teardownErrs := serverTeardownErrors{primary: primary}
	teardownErrs.foldPendingWatcherError(watcherErrors)

	require.Equal(t, primary, teardownErrs.primary, "an already-set primary must be preserved")
	require.Len(t, watcherErrors, 1, "the channel must not be drained when primary is already set")
}

// With no fatal buffered, foldPendingWatcherError must be a non-blocking no-op.
func TestFoldPendingWatcherErrorNoOpWhenEmpty(t *testing.T) {
	teardownErrs := serverTeardownErrors{}
	teardownErrs.foldPendingWatcherError(make(chan error, 1))
	require.NoError(t, teardownErrs.finalize())
}

func TestConstructionServerErrorsPreserveListenerCloseFailures(t *testing.T) {
	primaryErr := errors.New("construction failed")
	tcpErr := errors.New("close TCP failed")
	localErr := errors.New("close local failed")

	err := acquiredResources{
		tcpLns:   []net.Listener{&closeErrorListener{err: tcpErr}},
		localLns: []net.Listener{&closeErrorListener{err: localErr}},
	}.close(primaryErr)
	require.ErrorIs(t, err, primaryErr)
	require.ErrorIs(t, err, tcpErr)
	require.ErrorIs(t, err, localErr)
	require.ErrorContains(t, err, "TCP listener")
	require.ErrorContains(t, err, "local listener")
}

// A canceled request can leave a pooled h2c connection with no streams.
// Its preface can reach the Hub after HTTP/2 shutdown has started.
func TestServeDrainsALateH2CHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newShutdownTestServer(t)
		cancel, served := serveForShutdownTest(t, srv)
		conn, err := srv.BridgeDial(t.Context())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, err = io.WriteString(conn, http2.ClientPreface[:1])
		require.NoError(t, err)

		// Stop partway through the HTTP/2 preface. Let net/http run
		// its shutdown hooks before the client completes the handshake.
		cancel()
		synctest.Wait()
		go func() { _, _ = io.Copy(io.Discard, conn) }()
		if _, err := io.WriteString(conn, http2.ClientPreface[1:]); err == nil {
			require.NoError(t, http2.NewFramer(conn, conn).WriteSettings())
		} else {
			require.ErrorIs(t, err, io.ErrClosedPipe)
		}
		require.NoError(t, <-served)
	})
}

func TestHTTPHandshakesForgetDisconnectsAndRefuseLateAccepts(t *testing.T) {
	t.Parallel()
	h := &httpHandshakes{pending: make(map[net.Conn]struct{})}
	server, client := net.Pipe()
	defer func() { _ = client.Close() }()
	h.observe(server, http.StateNew)
	require.NoError(t, server.Close())
	h.observe(server, http.StateClosed)
	assert.Empty(t, h.pending)

	h.stop()
	late, peer := net.Pipe()
	defer func() { _ = late.Close() }()
	defer func() { _ = peer.Close() }()
	require.NoError(t, peer.SetReadDeadline(time.Now().Add(time.Second)))
	h.observe(late, http.StateNew)
	_, err := peer.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF)
}

func TestServeFinishesAnActiveRequestDuringShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		srv := newShutdownTestServer(t, WithFrontendHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(entered)
			<-release
			_, _ = io.WriteString(w, "finished")
		})))
		cancel, served := serveForShutdownTest(t, srv)
		conn, err := srv.BridgeDial(t.Context())
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, err = io.WriteString(conn, "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
		require.NoError(t, err)
		<-entered
		cancel()
		synctest.Wait()
		close(release)
		response, err := io.ReadAll(conn)
		require.NoError(t, err)
		assert.Contains(t, string(response), "\r\n\r\nfinished")
		require.NoError(t, <-served)
	})
}

// Serve must join a hijacked WebSocket handler before closing the store, so
// the handler can still read the store after shutdown starts.
func TestServeWaitsForARunningWebSocketHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newShutdownTestServer(t)
		release := make(chan struct{})
		releaseFn := sync.OnceFunc(func() { close(release) })
		defer releaseFn()
		entered := make(chan struct{})
		readDone := make(chan error, 1)
		go trackWebSocket(srv.webSockets, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(entered)
			<-release
			_, err := srv.store.Settings().Get(r.Context(), "nonexistent-key")
			readDone <- err
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ws", nil))
		<-entered
		cancel, served := serveForShutdownTest(t, srv)
		cancel()
		synctest.Wait()
		select {
		case err := <-served:
			t.Fatalf("Serve returned before the WebSocket handler finished: %v", err)
		default:
		}
		releaseFn()
		assert.ErrorIs(t, <-readDone, store.ErrNotFound, "the joined handler must read an open store")
		require.NoError(t, <-served)
	})
}

// Every WebSocket route answers 503 after the shutdown closes admission.
func TestNewServerTracksEveryWebSocketRoute(t *testing.T) {
	srv := startTestServer(t, &config.Config{})
	srv.webSockets.Close(nil)

	for _, route := range []string{
		contracts.WSRouteChannel, contracts.WSRouteChannelMedia, contracts.WSRouteUserEvents,
		channelwire.WSRouteWorker, channelwire.WSRouteWorkerMedia,
	} {
		rec := httptest.NewRecorder()
		localHandler(srv).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s must answer 503 behind a closed gate", route)
	}
}

// joinLoops waits under one deadline for the whole set: one already-stopped
// loop must not extend the wait past the budget, and one open loop must
// surface the expiry as exactly one Warn.
func TestJoinLoopsWaitsUnderOneDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closed := make(chan struct{})
		close(closed)
		open := make(chan struct{})
		defer close(open)

		previousLogger := slog.Default()
		var warns atomic.Int32
		slog.SetDefault(slog.New(&warnCountingHandler{warns: &warns}))
		t.Cleanup(func() { slog.SetDefault(previousLogger) })

		done := make(chan struct{})
		go func() {
			joinLoops(time.Second, []<-chan struct{}{closed, open})
			close(done)
		}()

		// The budget is fake time in the bubble, so the deadline arrives
		// without spending real seconds.
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("joinLoops did not return at the deadline")
		}
		assert.Equal(t, int32(1), warns.Load(), "the expiry must surface as exactly one Warn")
	})
}

// Serve must join each background loop before closing the store, so a loop
// can still read the store after shutdown starts.
func TestServeWaitsForABackgroundLoopBeforeClosingTheStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newShutdownTestServer(t)
		release := make(chan struct{})
		releaseFn := sync.OnceFunc(func() { close(release) })
		defer releaseFn()
		readDone := make(chan error, 1)
		loop := make(chan struct{})
		go func() {
			defer close(loop)
			<-release
			_, err := srv.store.Settings().Get(t.Context(), "nonexistent-key")
			readDone <- err
		}()
		srv.backgroundLoops = append(srv.backgroundLoops, loop)
		cancel, served := serveForShutdownTest(t, srv)
		cancel()
		synctest.Wait()
		select {
		case err := <-served:
			t.Fatalf("Serve returned before its background loop finished: %v", err)
		default:
		}
		releaseFn()
		assert.ErrorIs(t, <-readDone, store.ErrNotFound, "the joined loop must read an open store")
		require.NoError(t, <-served)
	})
}

// The shutdown deadline ends every wait of the shutdown, so the store close and
// the lease release start in time. A background loop that never stops stands
// for any wait: without the deadline, Serve would wait backgroundLoopDrainTimeout
// for it before it closed the store.
func TestServeStopsWaitingAtTheShutdownDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Second
		// The real clock reads the bubble's fake time.
		deadline := drain.NewDeadline(quartz.NewReal(), budget)
		srv := newShutdownTestServerWithConfig(t, func(cfg *config.Config) { cfg.ShutdownDeadline = deadline })
		require.Same(t, deadline, srv.shutdownDeadline, "NewServer must take the shutdown deadline from its configuration")

		release := make(chan struct{})
		defer close(release)
		loop := make(chan struct{})
		go func() {
			defer close(loop)
			<-release
		}()
		srv.backgroundLoops = append(srv.backgroundLoops, loop)

		cancel, served := serveForShutdownTest(t, srv)
		assert.Equal(t, time.Hour, deadline.Cap(time.Hour), "serving must not start the shutdown deadline")
		began := time.Now()
		cancel()
		err := <-served
		elapsed := time.Since(began)
		if err != nil {
			// The deadline also leaves no time to join the revocation watcher's
			// loop, and Close reports that. Nothing else may fail.
			assert.ErrorIs(t, err, context.DeadlineExceeded, "only a wait that the deadline cut short may fail")
		}

		assertChannelOpen(t, loop, "the loop must still run: Serve abandoned it rather than joined it")
		assert.GreaterOrEqual(t, elapsed, budget, "Serve must wait for the loop until the deadline")
		assert.Less(t, elapsed, backgroundLoopDrainTimeout, "Serve must stop waiting for the loop at the deadline")
		// Serve uses the remaining budget. The timer callback can close Done
		// after Serve returns.
		assert.Zero(t, deadline.Cap(time.Hour), "Serve must exhaust the shutdown budget")
		assert.True(t, srv.directory.Closed(), "the lease release must still run after the deadline")
		_, err = srv.store.Settings().Get(context.Background(), "nonexistent-key")
		assert.ErrorContains(t, err, "database is closed", "the store close must still run after the deadline")
	})
}

// A standalone Hub has no deadline handed in, so it creates its own, and only
// the shutdown starts it.
func TestServeStartsItsOwnShutdownDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newShutdownTestServer(t)
		require.NotNil(t, srv.shutdownDeadline, "NewServer must create a shutdown deadline when none is handed in")

		cancel, served := serveForShutdownTest(t, srv)
		assert.Equal(t, time.Hour, srv.shutdownDeadline.Cap(time.Hour), "serving must not start the shutdown deadline")
		cancel()
		require.NoError(t, <-served)

		left := srv.shutdownDeadline.Cap(time.Hour)
		assert.Positive(t, left, "an ordinary shutdown must finish well before the deadline")
		assert.LessOrEqual(t, left, lifecycle.ShutdownDrainTimeout,
			"the shutdown must start a deadline of lifecycle.ShutdownDrainTimeout")
	})
}

// assertChannelOpen fails the test if ch is closed.
func assertChannelOpen(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal(msg)
	default:
	}
}

// warnCountingHandler counts Warn records, so a test can assert the expiry
// logged once.
type warnCountingHandler struct {
	warns *atomic.Int32
	mu    sync.Mutex
}

func (h *warnCountingHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (h *warnCountingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Level == slog.LevelWarn {
		h.warns.Add(1)
	}
	return nil
}

func (h *warnCountingHandler) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h *warnCountingHandler) WithGroup(name string) slog.Handler       { return h }

// The Hub must keep the watcher's context alive until shutdown drains finish.
// The watcher and store suites cover renewal and expiry; this test checks the
// context and close ordering without depending on a database clock.
func TestServeKeepsTheLeaseWatcherAliveDuringTheDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newShutdownTestServer(t)
		require.NoError(t, srv.revocationWatcher.Close(t.Context()))
		watcher := &drainWatcherProbe{started: make(chan context.Context, 1), closed: make(chan struct{})}
		srv.revocationWatcher = watcher

		release := make(chan struct{})
		releaseDrain := sync.OnceFunc(func() { close(release) })
		t.Cleanup(releaseDrain)
		loopDone := make(chan struct{})
		go func() {
			defer close(loopDone)
			<-release
		}()
		srv.backgroundLoops = append(srv.backgroundLoops, loopDone)

		cancelServe, served := serveForShutdownTest(t, srv)
		loopCtx := <-watcher.started
		cancelServe()
		synctest.Wait()

		require.NoError(t, loopCtx.Err(), "serving cancellation must not stop lease renewal during the drain")
		assertChannelOpen(t, watcher.closed, "the watcher must stay open while the drain is blocked")
		select {
		case err := <-served:
			t.Fatalf("Serve returned before the drain finished: %v", err)
		default:
		}

		releaseDrain()
		require.NoError(t, <-served)
		assert.ErrorIs(t, loopCtx.Err(), context.Canceled, "watcher Close must end its owned loop after the drain")
		select {
		case <-watcher.closed:
		default:
			t.Fatal("Serve returned without closing the lease watcher")
		}
	})
}

type drainWatcherProbe struct {
	started    chan context.Context
	closed     chan struct{}
	cancelLoop context.CancelFunc
	closeOnce  sync.Once
}

func (*drainWatcherProbe) AcquireLease(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func (w *drainWatcherProbe) StartLoop(ctx context.Context) {
	loopCtx, cancel := context.WithCancel(ctx)
	w.cancelLoop = cancel
	w.started <- loopCtx
}

func (*drainWatcherProbe) Errors() <-chan error { return nil }

func (w *drainWatcherProbe) Close(context.Context) error {
	w.closeOnce.Do(func() {
		if w.cancelLoop != nil {
			w.cancelLoop()
		}
		close(w.closed)
	})
	return nil
}

// servingCtx carries the detached work of every request, so it must end on each
// path out of Serve, also when the Hub never served.
func TestServeEndsServingCtxWhenTheLeaseIsRefused(t *testing.T) {
	cfg := &config.Config{
		DataDir: t.TempDir(),
		Listen:  []string{locallistentest.UniqueListenURL(t, "lmx-hub-test")},
		Storage: config.StorageConfig{Type: config.StorageTypeSQLite},
	}
	srv, err := NewServer(cfg, testHubLease(t, cfg.DataDir))
	require.NoError(t, err)
	_, err = srv.store.RevocationEvents().AcquireHubRuntimeLease(context.Background(), store.AcquireHubRuntimeLeaseParams{
		HolderID: "rival-holder", LeaseDuration: time.Hour,
	})
	require.NoError(t, err)

	require.ErrorIs(t, srv.Serve(context.Background()), store.ErrHubAlreadyRunning)

	require.ErrorIs(t, srv.servingCtx.Err(), context.Canceled)
}

// A credential notice can outlive every other drain, so Serve must join it, and
// servingCtx must stay live until it ends. On return servingCtx must have ended.
func TestServeJoinsACredentialNoticeBeforeItEndsServingCtx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender := &parkedMailSender{entered: make(chan struct{}, 1), release: make(chan struct{})}
		finishNotice := sync.OnceFunc(func() { close(sender.release) })
		defer finishNotice()
		srv := newShutdownTestServer(t, withMailSender(sender))
		api := httptest.NewServer(srv.server.Handler)
		defer api.Close()
		identity := newWiringIdentity(t, srv, api.URL)
		identity.mintThroughAdmin(t)
		<-sender.entered
		// A live HTTP listener prevents synctest from reaching quiescence. The
		// notice already runs, so its issuer no longer needs the HTTP fixture.
		api.Close()

		cancel, served := serveForShutdownTest(t, srv)
		cancel()
		synctest.Wait()
		select {
		case err := <-served:
			t.Fatalf("Serve returned while a notice still ran: %v", err)
		default:
		}
		assert.False(t, srv.credentialNotices.Wait(0, ""), "shutdown must retain the active notice")
		assert.NoError(t, srv.servingCtx.Err(), "servingCtx must outlive the notice join")
		finishNotice()
		require.NoError(t, <-served)
		assert.ErrorIs(t, srv.servingCtx.Err(), context.Canceled)
	})
}

func newShutdownTestServer(t *testing.T, opts ...ServerOption) *Server {
	t.Helper()
	return newShutdownTestServerWithConfig(t, func(*config.Config) {}, opts...)
}

// newShutdownTestServerWithConfig is newShutdownTestServer with a configuration
// that configure adjusts before NewServer reads it.
func newShutdownTestServerWithConfig(t *testing.T, configure func(*config.Config), opts ...ServerOption) *Server {
	t.Helper()
	// Real listeners can retain I/O goroutines outside a synctest bubble.
	// These tests need only an accept that shutdown releases by closing it.
	opts = append(opts, func(options *serverOptions) {
		options.listenLocal = func(string) (net.Listener, error) {
			return &shutdownTestListener{closed: make(chan struct{})}, nil
		}
	})
	cfg := &config.Config{DataDir: t.TempDir(), Listen: []string{locallistentest.UniqueListenURL(t, "lmx-hub-test")}, Storage: config.StorageConfig{Type: config.StorageTypeSQLite}}
	configure(cfg)
	srv, err := NewServer(cfg, testHubLease(t, cfg.DataDir), opts...)
	require.NoError(t, err)
	return srv
}

type shutdownTestListener struct {
	closed   chan struct{}
	closeErr error
	once     sync.Once
}

func (l *shutdownTestListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *shutdownTestListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.closeErr
}

func (*shutdownTestListener) Addr() net.Addr {
	return &net.UnixAddr{Net: "unix", Name: "shutdown-test"}
}

func TestNewServerClosesLocalListenersAfterBindFailure(t *testing.T) {
	bindErr := errors.New("local bind failed")
	closeErr := errors.New("local close failed")
	for _, tc := range []struct {
		name      string
		failAfter int
		closeErr  error
	}{
		{name: "first listener"},
		{name: "second listener", failAfter: 1},
		{name: "second listener with a cleanup error", failAfter: 1, closeErr: closeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := []string{
				locallistentest.UniqueListenURL(t, "first"),
				locallistentest.UniqueListenURL(t, "second"),
			}
			listener := &shutdownTestListener{closed: make(chan struct{}), closeErr: tc.closeErr}
			var calls []string
			cfg := &config.Config{
				DataDir: t.TempDir(), Listen: entries,
				Storage: config.StorageConfig{Type: config.StorageTypeSQLite},
			}
			lease := testHubLease(t, cfg.DataDir)
			srv, err := NewServer(cfg, lease, func(options *serverOptions) {
				options.listenLocal = func(entry string) (net.Listener, error) {
					calls = append(calls, entry)
					if len(calls) > tc.failAfter {
						return nil, bindErr
					}
					return listener, nil
				}
			})
			if srv != nil {
				t.Cleanup(func() {
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					_ = srv.Serve(ctx)
				})
			}
			require.ErrorIs(t, err, bindErr)
			assert.True(t, lease.Closed(), "construction failure must release the directory lease")
			assert.Nil(t, srv)
			assert.Equal(t, entries[:tc.failAfter+1], calls)
			if tc.failAfter > 0 {
				select {
				case <-listener.closed:
				default:
					t.Error("construction did not close the acquired listener")
				}
			}
			if tc.closeErr != nil {
				assert.ErrorIs(t, err, tc.closeErr)
			}
		})
	}
}

// serveForShutdownTest runs the Hub until the test cancels it. A test that calls it in a synctest bubble must not be
// parallel: Serve holds the clock loop of the process (see clockjump.StartLoop). A Hub of another test would then keep
// the loop of this bubble running, or end it from outside, and both stop the whole test process.
func serveForShutdownTest(t *testing.T, srv *Server) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ctx) }()
	select {
	case <-srv.LeaseHeld():
	case err := <-served:
		t.Fatalf("Serve ended before it held the runtime lease: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Serve never acquired its runtime lease")
	}
	return cancel, served
}

// A construction failure has no Serve to end servingCtx, so its teardown must.
func TestAcquiredResourcesCloseEndsServingCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	require.NoError(t, acquiredResources{cancelServing: cancel}.close(nil))

	require.ErrorIs(t, ctx.Err(), context.Canceled)
}
