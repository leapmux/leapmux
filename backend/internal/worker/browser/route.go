package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"connectrpc.com/connect/v2"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// Route carries the connections of a routed session through another Worker of
// the user, the session's network Worker. That Worker applies the browser
// egress policy after it resolves each name, and states the class of each
// address that it dialed, LOCAL meaning its own loopback or interfaces.
type Route interface {
	// Dial reaches host:port from the network Worker and returns the class
	// of the address that it reached. The session's proxy closes and refuses
	// a connection whose class is ClassUnknown, so a network Worker that
	// states no class never makes a remote origin an app origin.
	Dial(ctx context.Context, host string, port uint16, pin EgressPin) (net.Conn, EgressPin, error)
	// Done ends when the route can carry no more connections: after Close,
	// and when the network Worker or the Hub ends it.
	Done() <-chan struct{}
	// Close ends the route and every connection that it carries. It is
	// idempotent and safe from any goroutine.
	Close()
}

// OpenRouteFunc opens a route to networkWorkerID as userID. ctx limits only
// the open.
type OpenRouteFunc func(ctx context.Context, userID userid.UserID, networkWorkerID string) (Route, error)

// MsgNoRoutes is the status of a routed session on a Worker that cannot open
// a route: it has no cross-Worker client.
const MsgNoRoutes = "this Worker cannot reach other Workers"

// RouteError is a route that did not open: the network Worker is offline, or
// that Worker or the Hub refused the channel (see Refused). A session whose
// open fails with it reports SUSPENDED, so its next use opens the route again.
// A call fails with PermissionDenied after a refusal, and with Unavailable
// otherwise.
type RouteError struct {
	NetworkWorkerID string
	Cause           error
}

// Refused reports whether the network Worker or the Hub answered and refused the
// route. A network Worker whose option accept_worker_calls is off refuses each one.
func (e *RouteError) Refused() bool {
	return connect.CodeOf(e.Cause) == connect.CodePermissionDenied
}

func (e *RouteError) Error() string {
	if e.Refused() {
		return fmt.Sprintf("the network Worker %s refused the connection: %v", e.NetworkWorkerID, e.Cause)
	}
	return fmt.Sprintf("the network Worker %s is offline or unreachable: %v", e.NetworkWorkerID, e.Cause)
}

func (e *RouteError) Unwrap() error { return e.Cause }

// errRouteClosed is the error of a dial through the route of a session that
// suspended or closed.
var errRouteClosed = errors.New("the browser tab's network route is closed")

// sessionRoute is the route of one routed session, and the dial of its
// proxy. When the route ended, the next dial opens it again, so a network
// Worker that went offline and came back carries the session again without a
// new browser context. While an open fails, the session's status message
// states the network Worker that it cannot reach.
type sessionRoute struct {
	s               *Session
	networkWorkerID string
	open            func(ctx context.Context) (Route, error)
	ctx             context.Context
	cancel          context.CancelFunc

	mu      sync.Mutex
	current Route
	closed  bool
	// flight is the open in progress, which every concurrent dial shares; nil
	// when none runs.
	flight *routeFlight
}

// routeFlight is one open of a route, shared by every dial that waits for it.
type routeFlight struct {
	done  chan struct{}
	route Route
	err   error
}

func newSessionRoute(s *Session, userID userid.UserID, networkWorkerID string, open OpenRouteFunc) *sessionRoute {
	ctx, cancel := context.WithCancel(context.Background())
	return &sessionRoute{
		s:               s,
		networkWorkerID: networkWorkerID,
		ctx:             ctx,
		cancel:          cancel,
		open: func(ctx context.Context) (Route, error) {
			return open(ctx, userID, networkWorkerID)
		},
	}
}

// Dial is the DialFunc of the session's proxy: it dials through the current
// route, and opens the route again first when it ended.
func (r *sessionRoute) Dial(ctx context.Context, host string, port uint16, pin EgressPin) (net.Conn, EgressPin, error) {
	route, err := r.ensure(ctx)
	if err != nil {
		return nil, EgressPin{}, err
	}
	return route.Dial(ctx, host, port, pin)
}

// ensure returns a route that has not ended, and opens one when none has.
// Concurrent calls share one open, and its outcome: a failed open fails every
// call that waited for it. An open that ends after the route closed closes
// the route that it opened.
func (r *sessionRoute) ensure(ctx context.Context) (Route, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errRouteClosed
	}
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if r.current != nil && !ended(r.current.Done()) {
		route := r.current
		r.mu.Unlock()
		return route, nil
	}
	flight := r.flight
	if flight == nil {
		flight = &routeFlight{done: make(chan struct{})}
		r.flight = flight
		stale := r.current
		r.current = nil
		r.mu.Unlock()
		go r.runOpen(flight, stale)
	} else {
		r.mu.Unlock()
	}
	select {
	case <-flight.done:
	case <-r.ctx.Done():
		return nil, errRouteClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if r.ctx.Err() != nil {
		return nil, errRouteClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if flight.err != nil {
		return nil, flight.err
	}
	return flight.route, nil
}

// runOpen opens the route for flight, publishes the outcome, and reports it in
// the session's status message.
func (r *sessionRoute) runOpen(flight *routeFlight, stale Route) {
	if stale != nil {
		stale.Close()
	}
	route, err := r.open(r.ctx)
	var failure *RouteError
	if err != nil {
		failure = &RouteError{NetworkWorkerID: r.networkWorkerID, Cause: err}
		err = failure
	}
	// Status publication takes the session lock. Reserve the flight until
	// that publication finishes, so a later open cannot publish ahead of it.
	statusChanged := r.s.setRouteStatus(r, failure)
	r.mu.Lock()
	if r.closed && err == nil {
		r.mu.Unlock()
		route.Close()
		route, err = nil, errRouteClosed
		r.mu.Lock()
	}
	if err == nil {
		r.current = route
	}
	flight.route, flight.err = route, err
	close(flight.done)
	r.flight = nil
	r.mu.Unlock()
	if statusChanged {
		r.s.changed()
	}
}

// close ends the route for good: the current route closes, and an open in
// flight closes the route that it opens.
func (r *sessionRoute) close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.cancel()
	route := r.current
	r.current = nil
	r.mu.Unlock()
	if route != nil {
		route.Close()
	}
}

// ended reports whether done is closed.
func ended(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// openRoute opens the route of a routed session before its browser context,
// and returns nil for a session that dials from this Worker. The open checks
// the session's closed state when it ends, and closes the route that it
// opened when the session closed meanwhile.
func (s *Session) openRoute(ctx context.Context, flight *sessionOpen) (*sessionRoute, error) {
	s.mu.Lock()
	userID, networkWorkerID := s.key.UserID, s.key.NetworkWorkerID
	s.mu.Unlock()
	if networkWorkerID == "" {
		// No route: the session dials from this Worker.
		return nil, nil
	}
	if s.m.cfg.OpenRoute == nil {
		return nil, &UnavailableError{Reason: MsgNoRoutes}
	}
	// Initial setup owns this route until it publishes the browser context.
	// Wait for the open here so setup can close a late success before it returns.
	open := s.m.cfg.OpenRoute
	initial, err := open(ctx, userID, networkWorkerID)
	if err != nil {
		return nil, &RouteError{NetworkWorkerID: networkWorkerID, Cause: err}
	}
	r := newSessionRoute(s, userID, networkWorkerID, open)
	r.current = initial
	if err := s.checkOpening(ctx, flight, nil); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

// setRouteStatus records an open failure for the route the session still
// owns. BrowserState gives an active route failure precedence over other
// status messages until the route recovers.
func (s *Session) setRouteStatus(r *sessionRoute, failure *RouteError) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.route != r || r.ctx.Err() != nil {
		return false
	}
	before := s.routeError
	s.routeError = failure
	if before == nil || failure == nil {
		return before != failure
	}
	return before.NetworkWorkerID != failure.NetworkWorkerID || before.Error() != failure.Error()
}
