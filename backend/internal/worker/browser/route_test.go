package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// routeTestWorker is the network Worker of the routed sessions of these tests.
const routeTestWorker = "worker-net"

// fakeRoute is a Route whose dials reach upstream, a loopback echo server,
// whatever host they specify, and state the class that classes gives the host.
type fakeRoute struct {
	upstream string
	classes  map[string]AddressClass

	mu     sync.Mutex
	dialed []string

	done      chan struct{}
	endOnce   sync.Once
	closeRuns atomic.Int32
}

func (r *fakeRoute) Dial(ctx context.Context, host string, _ uint16, _ EgressPin) (net.Conn, EgressPin, error) {
	r.mu.Lock()
	r.dialed = append(r.dialed, host)
	r.mu.Unlock()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", r.upstream)
	if err != nil {
		return nil, EgressPin{}, err
	}
	return conn, EgressPin{Class: r.classes[host]}, nil
}

func (r *fakeRoute) Done() <-chan struct{} { return r.done }

func (r *fakeRoute) Close() {
	r.closeRuns.Add(1)
	r.end()
}

// end ends the route as the network Worker or the Hub would: Done closes,
// and nobody called Close.
func (r *fakeRoute) end() { r.endOnce.Do(func() { close(r.done) }) }

func (r *fakeRoute) hosts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.dialed...)
}

func (r *fakeRoute) closed() bool { return r.closeRuns.Load() > 0 }

// fakeRouter is a manager's OpenRoute. Each open makes a new fakeRoute, or
// fails with the error that fail sets. With a gate, an open waits until the
// test releases it, and reports its start on started.
type fakeRouter struct {
	upstream string
	classes  map[string]AddressClass

	mu      sync.Mutex
	routes  []*fakeRoute
	opens   []string
	fail    error
	gate    chan struct{}
	started chan struct{}
}

func newFakeRouter(t *testing.T, classes map[string]AddressClass) *fakeRouter {
	t.Helper()
	return &fakeRouter{upstream: testutil.StartEchoServer(t), classes: classes, started: make(chan struct{}, 8)}
}

func (r *fakeRouter) open(ctx context.Context, userID userid.UserID, networkWorkerID string) (Route, error) {
	r.mu.Lock()
	r.opens = append(r.opens, userID.String()+"@"+networkWorkerID)
	gate, fail := r.gate, r.fail
	r.mu.Unlock()
	r.started <- struct{}{}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail != nil {
		return nil, fail
	}
	route := &fakeRoute{upstream: r.upstream, classes: r.classes, done: make(chan struct{})}
	r.mu.Lock()
	r.routes = append(r.routes, route)
	r.mu.Unlock()
	return route, nil
}

func (r *fakeRouter) setFail(err error) {
	r.mu.Lock()
	r.fail = err
	r.mu.Unlock()
}

// block makes each later open wait until the returned release runs.
func (r *fakeRouter) block(t *testing.T) (release func()) {
	gate := make(chan struct{})
	r.mu.Lock()
	r.gate = gate
	r.mu.Unlock()
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return release
}

func (r *fakeRouter) openCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.opens)
}

func (r *fakeRouter) route(t *testing.T, i int) *fakeRoute {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Greater(t, len(r.routes), i, "route %d never opened", i)
	return r.routes[i]
}

// unusedDialer is a Worker egress dialer that records every use; a routed
// session must never reach it.
func unusedDialer(used *atomic.Int32) *EgressDialer {
	return &EgressDialer{
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			used.Add(1)
			return nil, errors.New("a routed session resolved a name on its own Worker")
		},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			used.Add(1)
			return nil, errors.New("a routed session dialed from its own Worker")
		},
	}
}

// routedFixture is a session fixture whose manager opens routes through
// router.
func routedFixture(t *testing.T, router *fakeRouter, configure ...func(*ManagerConfig)) *sessionFixture {
	t.Helper()
	return newSessionFixture(t, nil, append([]func(*ManagerConfig){func(cfg *ManagerConfig) {
		cfg.OpenRoute = router.open
	}}, configure...)...)
}

func (f *sessionFixture) routedSession(tabID string) *Session {
	f.t.Helper()
	s, err := f.m.Session(f.t.Context(), SessionKey{
		UserID: userid.MustNew("user-1"), TabID: tabID, URL: AboutBlank, NetworkWorkerID: routeTestWorker,
	})
	require.NoError(f.t, err)
	return s
}

func TestRoutedSessionDialsThroughItsRouteAndNeverFromItsWorker(t *testing.T) {
	t.Parallel()
	var used atomic.Int32
	router := newFakeRouter(t, map[string]AddressClass{"public.test": ClassPublic})
	f := routedFixture(t, router, func(cfg *ManagerConfig) { cfg.Dialer = unusedDialer(&used) })
	s := f.routedSession("tab-routed")
	f.open(s)
	router.mu.Lock()
	assert.Equal(t, []string{"user-1@" + routeTestWorker}, router.opens, "the route opens as the tab's user, to its network Worker")
	router.mu.Unlock()

	// Through the session's SOCKS5 listener, as Chromium dials it.
	conn, err := socksClient(t, f.lastProxy()).DialContext(t.Context(), "tcp", "public.test:443")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	echoed := make([]byte, 4)
	_, err = io.ReadFull(conn, echoed)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(echoed), "the bytes travel through the route's connection")

	assert.Equal(t, []string{"public.test"}, router.route(t, 0).hosts())
	assert.Zero(t, used.Load(), "a routed session never resolves or dials from its own Worker")
	class, ok := s.Proxy().HostClass("public.test")
	require.True(t, ok)
	assert.Equal(t, ClassPublic, class, "the proxy pins the class that the route stated")
}

// The proxy pins each host's class from the route's answers, as it does from
// a local dial, so the rebinding check and the trust zones of the session work
// the same way.
func TestRoutedSessionPinsTheClassThatTheRouteStates(t *testing.T) {
	t.Parallel()
	classes := map[string]AddressClass{
		"rebind.test":  ClassPublic,
		"devbox.test":  ClassLocal,
		"lan.test":     ClassPrivate,
		"silent.test":  ClassUnknown,
		"public2.test": ClassPublic,
	}
	router := newFakeRouter(t, classes)
	f := routedFixture(t, router)
	s := f.routedSession("tab-pins")
	f.open(s)
	proxy := s.Proxy()
	require.NotNil(t, proxy)

	for _, host := range []string{"rebind.test", "devbox.test", "lan.test", "public2.test"} {
		conn, err := proxy.Dial(t.Context(), host, 80)
		require.NoError(t, err, "dial %s", host)
		_ = conn.Close()
	}

	// The network Worker's answer for the host flips from PUBLIC to LOCAL.
	classes["rebind.test"] = ClassLocal
	_, err := proxy.Dial(t.Context(), "rebind.test", 80)
	var refused *EgressRefusedError
	require.ErrorAs(t, err, &refused, "a host whose class changes is refused")
	assert.Contains(t, refused.Reason, "moved from a public to a local address")

	// A dial whose route states no class is refused, and pins nothing.
	_, err = proxy.Dial(t.Context(), "silent.test", 80)
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Reason, "stated no address class")
	_, ok := proxy.HostClass("silent.test")
	assert.False(t, ok)

	// The trust zones read the classes that the route stated: a host on the
	// network Worker's own loopback or interfaces is an app origin.
	for url, app := range map[string]bool{
		"http://devbox.test:3000/": true,
		"http://lan.test/":         false,
		"https://public2.test/":    false,
		"https://silent.test/":     false,
	} {
		_, host := originOf(url)
		assert.Equal(t, app, s.isAppHost(host), "%s is an app origin", url)
	}
}

func TestRoutedSessionClosesItsRouteWhenItsOpenFails(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	f := routedFixture(t, router)
	f.server.hook("Target.createBrowserContext", func(json.RawMessage) (any, error) {
		return nil, errors.New("Failed to create a browser context")
	})
	s := f.routedSession("tab-open-fails")
	require.ErrorContains(t, s.EnsureOpen(t.Context()), "open the tab's browser context")
	assert.True(t, router.route(t, 0).closed(), "the rollback of a failed open closes the route that it opened")
	assert.Nil(t, s.Proxy())
}

// A suspension, a close, and the manager's shutdown each close the route of
// an open session, as they close its proxy.
func TestRoutedSessionClosesItsRouteWithItsOpen(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(f *sessionFixture, s *Session){
		"suspend":  func(f *sessionFixture, s *Session) { f.m.SuspendSession(s.TabID()) },
		"close":    func(f *sessionFixture, s *Session) { f.m.CloseSession(userid.MustNew("user-1"), s.TabID()) },
		"shutdown": func(f *sessionFixture, _ *Session) { f.m.Shutdown(5 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			router := newFakeRouter(t, nil)
			f := routedFixture(t, router)
			s := f.routedSession("tab-" + name)
			f.open(s)
			proxyURL := f.lastProxy()
			route := router.route(t, 0)
			require.False(t, route.closed())

			end(f, s)
			assert.True(t, route.closed(), "the route closes with the session's open")
			requirePortRefuses(t, proxyURL)
		})
	}
}

// The suspended session opens a new route on its next use.
func TestRoutedSessionOpensANewRouteAfterASuspension(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	f := routedFixture(t, router)
	s := f.routedSession("tab-reopen")
	f.open(s)
	f.m.SuspendSession("tab-reopen")
	f.open(s)
	assert.Equal(t, 2, router.openCount())
	assert.True(t, router.route(t, 0).closed())
	assert.False(t, router.route(t, 1).closed())
}

// A close while the route opens: the open ends after the close, closes the
// route that it opened, and starts nothing else.
func TestRoutedSessionCloseDuringTheRouteOpenLeavesNothing(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	release := router.block(t)
	f := routedFixture(t, router, func(cfg *ManagerConfig) {
		cfg.OpenRoute = func(ctx context.Context, userID userid.UserID, workerID string) (Route, error) {
			// The remote Worker has already accepted the open.
			return router.open(context.WithoutCancel(ctx), userID, workerID)
		}
	})
	s := f.routedSession("tab-close-during-route")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-router.started
	f.m.CloseSession(userid.MustNew("user-1"), "tab-close-during-route")
	release()

	require.ErrorIs(t, <-opened, errSessionClosed)
	assert.True(t, router.route(t, 0).closed(), "the route that the open made is closed")
	assert.Nil(t, s.Proxy())
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "no browser context, so no proxy that Chromium could reach")
	f.m.mu.Lock()
	assert.Nil(t, f.m.proc, "a session that closed during its route's open starts no browser")
	f.m.mu.Unlock()
}

func TestRoutedSessionSuspendsDuringTheRouteOpen(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	release := router.block(t)
	f := routedFixture(t, router, func(cfg *ManagerConfig) {
		cfg.OpenRoute = func(ctx context.Context, userID userid.UserID, workerID string) (Route, error) {
			// The remote Worker has already accepted the open.
			return router.open(context.WithoutCancel(ctx), userID, workerID)
		}
	})
	s := f.routedSession("tab-suspend-route")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-router.started
	f.m.SuspendSession(s.TabID())
	release()
	require.Error(t, <-opened)
	assert.True(t, router.route(t, 0).closed(), "the invalidated route is closed")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
	assert.Nil(t, s.Proxy())
	assert.Zero(t, f.server.called("Target.createBrowserContext"))
}

// When the route ends, the next dial opens it again. While that open fails,
// the session's status message states the network Worker; a later open that
// succeeds clears it.
func TestRoutedSessionReopensAnEndedRouteOnItsNextUse(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, map[string]AddressClass{"app.test": ClassLocal})
	f := routedFixture(t, router)
	s := f.routedSession("tab-offline")
	f.open(s)
	proxy := s.Proxy()
	first := router.route(t, 0)

	first.end()
	offline := errors.New("worker is offline")
	router.setFail(offline)
	_, err := proxy.Dial(t.Context(), "app.test", 80)
	var routeErr *RouteError
	require.ErrorAs(t, err, &routeErr)
	assert.Equal(t, routeTestWorker, routeErr.NetworkWorkerID)
	assert.ErrorIs(t, err, offline, "the route error unwraps to the open's own error")
	assert.Equal(t, "the network Worker "+routeTestWorker+" is offline or unreachable: worker is offline", routeErr.Error())
	assert.True(t, first.closed(), "the ended route is closed before the new open")
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus(), "the pages stay open")
	assert.Contains(t, state.GetStatusMessage(), "the network Worker "+routeTestWorker+" is offline")
	assert.Contains(t, state.GetStatusMessage(), "worker is offline")
	assert.Equal(t, routeTestWorker, state.GetUnreachableNetworkWorkerId(), "the pane identifies the Worker that the message reports")

	router.setFail(nil)
	conn, err := proxy.Dial(t.Context(), "app.test", 80)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, []string{"app.test"}, router.route(t, 1).hosts(), "the dial went through the new route")
	assert.Empty(t, s.State().GetStatusMessage(), "the message clears once the route opens again")
	assert.Empty(t, s.State().GetUnreachableNetworkWorkerId())
	assert.Equal(t, 3, router.openCount(), "one open at the start, one that failed, one that succeeded")
}

func TestRouteRecoveryPreservesAnIndependentStatusMessage(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	f := routedFixture(t, router)
	s := f.routedSession("tab-with-status")
	f.open(s)
	s.mu.Lock()
	route := s.route
	s.statusMessage = "The page was closed, so the tab opened it again."
	s.mu.Unlock()
	failure := &RouteError{NetworkWorkerID: routeTestWorker, Cause: errors.New("worker is offline")}
	require.True(t, s.setRouteStatus(route, failure))
	assert.Equal(t, failure.Error(), s.State().GetStatusMessage())
	assert.Equal(t, routeTestWorker, s.State().GetUnreachableNetworkWorkerId())
	assert.False(t, s.setRouteStatus(route, &RouteError{NetworkWorkerID: routeTestWorker, Cause: errors.New("worker is offline")}))

	require.True(t, s.setRouteStatus(route, nil))
	assert.Equal(t, "The page was closed, so the tab opened it again.", s.State().GetStatusMessage())
	assert.Empty(t, s.State().GetUnreachableNetworkWorkerId())
}

// Concurrent dials that find the route ended share one open, and its outcome.
func TestRoutedSessionSharesOneReopenAcrossConcurrentDials(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, map[string]AddressClass{"app.test": ClassLocal})
	f := routedFixture(t, router)
	s := f.routedSession("tab-shared-reopen")
	f.open(s)
	<-router.started
	proxy := s.Proxy()
	router.route(t, 0).end()
	release := router.block(t)

	const dials = 4
	results := make(chan error, dials)
	for range dials {
		go func() {
			conn, err := proxy.Dial(t.Context(), "app.test", 80)
			if conn != nil {
				_ = conn.Close()
			}
			results <- err
		}()
	}
	// The open of the ended route started and waits; a dial that comes now
	// waits for it instead of starting another.
	<-router.started
	release()
	for range dials {
		require.NoError(t, <-results)
	}
	assert.Equal(t, 2, router.openCount(), "the dials shared one open")
}

func TestRoutedSessionIsUnavailableWithoutRoutes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.routedSession("tab-no-routes")
	err := s.EnsureOpen(t.Context())
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, MsgNoRoutes, err.Error())
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, state.GetStatus())
	assert.Equal(t, "this Worker cannot reach other Workers", state.GetStatusMessage())
	f.m.mu.Lock()
	assert.Nil(t, f.m.proc, "a session that cannot route starts no browser")
	f.m.mu.Unlock()
}

// A route that does not open suspends the session with the message, so the
// next use tries again; a call fails with the route's error.
func TestRoutedSessionIsSuspendedWhileItsNetworkWorkerIsOffline(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	router.setFail(errors.New("worker is offline"))
	f := routedFixture(t, router)
	s := f.routedSession("tab-first-open-offline")
	err := s.EnsureOpen(t.Context())
	var routeErr *RouteError
	require.ErrorAs(t, err, &routeErr)
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
	assert.Contains(t, state.GetStatusMessage(), "the network Worker "+routeTestWorker+" is offline")
	assert.Equal(t, routeTestWorker, state.GetUnreachableNetworkWorkerId())

	// A message of another cause states no Worker.
	s.suspend("the browser stopped")
	assert.Empty(t, s.State().GetUnreachableNetworkWorkerId())

	router.setFail(nil)
	f.open(s)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.Empty(t, s.State().GetStatusMessage())
	assert.Empty(t, s.State().GetUnreachableNetworkWorkerId())
}

// A network Worker that refuses the route is not offline, so the message states the
// refusal with its reason, and the state reports no unreachable Worker: the pane replaces
// the message of an unreachable Worker with words of its own.
func TestRoutedSessionStatesTheRefusalOfItsNetworkWorker(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, nil)
	const refusal = "worker rejected channel: this Worker accepts no calls (accept_worker_calls is off)"
	router.setFail(fmt.Errorf("open channel: %w", connect.NewError(connect.CodePermissionDenied, refusal)))
	f := routedFixture(t, router)
	s := f.routedSession("tab-refused")
	var routeErr *RouteError
	require.ErrorAs(t, s.EnsureOpen(t.Context()), &routeErr)
	assert.True(t, routeErr.Refused())
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
	assert.Contains(t, state.GetStatusMessage(), "the network Worker "+routeTestWorker+" refused the connection")
	assert.Contains(t, state.GetStatusMessage(), "accept_worker_calls is off")
	assert.NotContains(t, state.GetStatusMessage(), "offline")
	assert.Empty(t, state.GetUnreachableNetworkWorkerId())

	router.setFail(nil)
	f.open(s)
	assert.Empty(t, s.State().GetStatusMessage(), "the next use opens the route after the Worker accepts calls again")
}

// The tunnel wire form of a class reads back as the same class; UNSPECIFIED
// and a value that this Worker does not know read as ClassUnknown.
func TestAddressClassTunnelWireForm(t *testing.T) {
	t.Parallel()
	for _, class := range []AddressClass{ClassLocal, ClassPrivate, ClassPublic} {
		wire := class.TunnelAddressClass()
		assert.NotEqual(t, leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED, wire, class.String())
		assert.Equal(t, class, AddressClassOfTunnel(wire), class.String())
	}
	assert.Equal(t, leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED, ClassUnknown.TunnelAddressClass())
	assert.Equal(t, leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED, AddressClass(99).TunnelAddressClass())
	assert.Equal(t, ClassUnknown, AddressClassOfTunnel(leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED))
	assert.Equal(t, ClassUnknown, AddressClassOfTunnel(leapmuxv1.TunnelAddressClass(99)))
}

// routeOf is the route of a session while the session is open.
func routeOf(s *Session) *sessionRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.route
}

// A dial that reaches the route of a session that suspended meanwhile is
// refused, and opens nothing; the route's close runs once.
func TestRoutedSessionRouteRefusesADialAfterItsClose(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, map[string]AddressClass{"app.test": ClassLocal})
	f := routedFixture(t, router)
	s := f.routedSession("tab-route-closed")
	f.open(s)
	r := routeOf(s)
	require.NotNil(t, r)
	f.m.SuspendSession("tab-route-closed")
	require.True(t, router.route(t, 0).closed())

	_, class, err := r.Dial(t.Context(), "app.test", 80, EgressPin{})
	require.ErrorIs(t, err, errRouteClosed)
	assert.Equal(t, ClassUnknown, class.Class)
	assert.Equal(t, 1, router.openCount(), "a closed route opens nothing")
	assert.Empty(t, router.route(t, 0).hosts())
	r.close()
	assert.Equal(t, int32(1), router.route(t, 0).closeRuns.Load(), "a second close does nothing")
}

// The route of a session closes while its open runs: the open that ends
// afterwards closes the route that it opened, and the dial that waited for it
// is refused. The open's outcome never reaches the session's status.
func TestRoutedSessionRouteOpenThatEndsAfterItsCloseClosesItsRoute(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]error{
		"an open that succeeds": nil,
		"an open that fails":    errors.New("worker is offline"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			router := newFakeRouter(t, map[string]AddressClass{"app.test": ClassLocal})
			f := routedFixture(t, router)
			s := f.routedSession("tab-route-race")
			f.open(s)
			<-router.started
			r := routeOf(s)
			require.NotNil(t, r)
			router.route(t, 0).end()
			router.setFail(fail)
			release := router.block(t)
			open := r.open
			r.open = func(ctx context.Context) (Route, error) {
				return open(context.WithoutCancel(ctx))
			}

			done := make(chan error, 1)
			go func() {
				_, _, err := r.Dial(t.Context(), "app.test", 80, EgressPin{})
				done <- err
			}()
			<-router.started
			r.mu.Lock()
			flight := r.flight
			r.mu.Unlock()
			require.NotNil(t, flight)
			f.m.SuspendSession("tab-route-race")
			require.ErrorIs(t, <-done, errRouteClosed)
			release()
			<-flight.done
			if fail == nil {
				assert.True(t, router.route(t, 1).closed(), "the route that the open made after the close is closed")
				assert.Empty(t, router.route(t, 1).hosts(), "nothing was dialed through it")
			} else {
				var routeErr *RouteError
				require.ErrorAs(t, flight.err, &routeErr)
			}
			state := s.State()
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
			assert.Empty(t, state.GetStatusMessage(), "a route that the session no longer holds states nothing")
			assert.Empty(t, state.GetUnreachableNetworkWorkerId())
		})
	}
}

// A dial that waits for another dial's open of the route stops with its own
// context; the open goes on, and the dial that started it gets the route.
func TestRoutedSessionDialStopsWaitingForASharedOpenWithItsContext(t *testing.T) {
	t.Parallel()
	router := newFakeRouter(t, map[string]AddressClass{"app.test": ClassLocal})
	f := routedFixture(t, router)
	s := f.routedSession("tab-route-wait")
	f.open(s)
	<-router.started
	r := routeOf(s)
	require.NotNil(t, r)
	router.route(t, 0).end()
	release := router.block(t)

	opener := make(chan error, 1)
	go func() {
		conn, _, err := r.Dial(t.Context(), "app.test", 80, EgressPin{})
		if conn != nil {
			_ = conn.Close()
		}
		opener <- err
	}()
	<-router.started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, class, err := r.Dial(ctx, "app.test", 80, EgressPin{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, ClassUnknown, class.Class)

	release()
	require.NoError(t, <-opener)
	assert.Equal(t, 2, router.openCount(), "the dial that stopped waiting started no open of its own")
	assert.Equal(t, []string{"app.test"}, router.route(t, 1).hosts())
}

func TestRouteOpenOutlivesTheCallerThatStartedIt(t *testing.T) {
	t.Parallel()
	s := newSessionFixture(t, nil).session("route-opener-cancelled", "")
	started := make(chan context.Context, 2)
	release := make(chan struct{})
	finishOpen := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finishOpen)
	want := &fakeRoute{done: make(chan struct{})}
	var opens atomic.Int32
	r := newSessionRoute(s, userid.MustNew("user-1"), routeTestWorker, func(ctx context.Context, _ userid.UserID, _ string) (Route, error) {
		opens.Add(1)
		started <- ctx
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return want, nil
		}
	})
	t.Cleanup(r.close)
	caller, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := r.ensure(caller)
		result <- err
	}()

	openContext := <-started
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	assert.NoError(t, openContext.Err(), "the shared operation remains live")
	finishOpen()

	got, err := r.ensure(t.Context())
	require.NoError(t, err)
	assert.Same(t, want, got)
	assert.Equal(t, int32(1), opens.Load(), "the next caller uses the same open")
}

func TestRouteKeepsReopenReservedUntilStatusPublishes(t *testing.T) {
	t.Parallel()
	s := newSessionFixture(t, nil).session("route-publish", "")
	failure := errors.New("route test failure")
	publishing := make(chan struct{})
	r := newSessionRoute(s, userid.MustNew("user-1"), routeTestWorker, func(context.Context, userid.UserID, string) (Route, error) {
		close(publishing)
		return nil, failure
	})
	t.Cleanup(r.close)
	s.mu.Lock()
	s.route = r
	first := make(chan error, 1)
	go func() {
		_, err := r.ensure(t.Context())
		first <- err
	}()
	<-publishing
	r.mu.Lock()
	stillReserved := r.flight != nil
	r.mu.Unlock()
	s.mu.Unlock()
	assert.True(t, stillReserved, "the next attempt must wait for status publication")
	assert.ErrorIs(t, <-first, failure)
	assert.Equal(t, routeTestWorker, s.State().GetUnreachableNetworkWorkerId())
}
