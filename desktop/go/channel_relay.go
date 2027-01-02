package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/util/ctxutil"
	"github.com/leapmux/leapmux/util/drain"
)

const (
	// relayDialTimeout bounds a relay WebSocket handshake. The distributed hub
	// path has no other dial deadline, so without this a non-responsive hub
	// could hold the relay open path (and, before the lock was released across
	// the dial, all lifecycle readers) indefinitely.
	relayDialTimeout = 10 * time.Second
)

// relayDrainTimeout limits how long a close of a relay waits for the read loop to
// exit. The loop's in-flight emit can block on a full shell pipe;
// bounding the wait prevents a permanently stalled peer from deadlocking every
// lifecycle operation behind lifecycleMu. It is a var so tests can shorten it.
var relayDrainTimeout time.Duration = 5 * time.Second

// wsRelay is the shared lifecycle core of the control, media and userevents relays: a
// single WebSocket bound to a lifetime context, a done channel closed when the
// read loop exits, and a bounded shutdown that does not wedge lifecycleMu when
// the peer stops draining the shell pipe. Subtypes embed it and supply their
// own read loop, which emits the relay-specific events.
type wsRelay struct {
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	emit   func(*desktoppb.Event)
	// owner is the frontend wrapper that owns this relay. The channel relay
	// can transfer ownership while the read loop is running. ownerMu makes
	// the health check and that transfer atomic with read-side cancellation.
	ownerMu sync.Mutex
	owner   uint64
}

func (r *wsRelay) ownerNow() uint64 {
	r.ownerMu.Lock()
	defer r.ownerMu.Unlock()
	return r.owner
}

func (r *wsRelay) stampOwner(id uint64) {
	r.ownerMu.Lock()
	defer r.ownerMu.Unlock()
	r.owner = id
}

// adoptChannelOwner transfers a live channel relay to its next owner. A read
// failure can cancel the context concurrently. Either the transfer completes
// first and the close carries the new owner, or the open starts a new relay.
func (r *wsRelay) adoptChannelOwner(relayID uint64) (bool, error) {
	r.ownerMu.Lock()
	defer r.ownerMu.Unlock()
	if r.ctx.Err() != nil {
		return false, nil
	}
	if r.owner > relayID {
		return false, fmt.Errorf("channel relay superseded by a newer open")
	}
	r.owner = relayID
	return true, nil
}

// rejectOlderOpen returns an error when a newer open already owns the relay. The
// relay IDs increase in the order in which the frontend sends the opens. A relay
// that each open replaces checks this before the dial, because a late open must
// not close the relay of its successor, and again at install, because the
// successor can land during the dial.
func (r *wsRelay) rejectOlderOpen(relayID uint64, label string) error {
	if r.ownerNow() <= relayID {
		return nil
	}
	return fmt.Errorf("%s superseded by a newer open", label)
}

// newWSRelay records the owner and lifetime before either read loop starts.
func newWSRelay(ws *websocket.Conn, ctx context.Context, cancel context.CancelFunc, relayID uint64) wsRelay {
	return wsRelay{ws: ws, ctx: ctx, cancel: cancel, done: make(chan struct{}), owner: relayID}
}

// closeIfOwner runs closeRelay only while relayID still owns relay, returning the
// done channel it produced (nil when the close was stale) so the caller can drain
// it OUTSIDE lifecycleMu. Both exported closers route through it so the stale-close
// rule is defined once for every relay (see wsRelay.owner). Caller holds lifecycleMu
// for writing.
func closeIfOwner(relay *wsRelay, relayID uint64, closeRelay func() <-chan struct{}) <-chan struct{} {
	if relay.ownerNow() != relayID {
		// Stale: the relay has already been handed to someone else. Not an error --
		// the caller's intent, "my relay should be closed", is already satisfied.
		return nil
	}
	return closeRelay()
}

// run signals completion via done when readLoop returns. Subtypes call it from
// their runReadLoop: r.run(r.readLoop).
func (r *wsRelay) run(readLoop func()) {
	defer close(r.done)
	readLoop()
}

// detach cancels the relay's lifetime and force-closes its socket, then returns the
// done channel to drain WITHOUT waiting. Splitting the fast teardown (cancel +
// CloseNow) from the bounded drain (drainRelay) lets a caller hold lifecycleMu only
// across the detach and drain AFTER releasing it: the read loop's in-flight emit (a
// synchronous write to the shell pipe) can block when the peer stops draining, and
// holding the write lock across that drain would freeze every
// SidecarInfo/ProxyHTTP/SendChannelMessage reader for relayDrainTimeout. cancel and
// CloseNow are idempotent. Caller holds lifecycleMu for writing.
func (r *wsRelay) detach() <-chan struct{} {
	r.cancel()
	_ = r.ws.CloseNow()
	return r.done
}

// drainRelay waits, bounded by relayDrainTimeout, for a detached relay's read loop
// to exit. Call it AFTER releasing lifecycleMu (see wsRelay.detach). A nil done
// means no relay was installed, so it is a no-op. The bound keeps a permanently
// stalled emit (a peer that stopped draining the shell pipe) from hanging the close.
func drainRelay(done <-chan struct{}) {
	if done == nil {
		return
	}
	drain.WaitBounded(done, relayDrainTimeout, "relay read loop did not drain during close")
}

// emitClose cancels the lifetime before the close event. It ends adoption
// under the same lock that transfers ownership, then releases that lock before
// writing to the shell pipe.
func (r *wsRelay) emitClose(err error, build func(code uint32, reason string, wasClean bool) *desktoppb.Event) {
	r.ownerMu.Lock()
	r.cancel()
	r.ownerMu.Unlock()
	code, reason, wasClean := channelwire.WebSocketCloseDetails(err)
	r.emit(build(code, reason, wasClean))
}

// relayOpenSpec bundles openRelay's per-relay policy closures under named
// fields, so a call-site transposition of two same-typed closures -- which the
// compiler cannot catch positionally -- is unrepresentable.
//
// All fields are invoked under the write lock (except dial, which runs
// unlocked):
type relayOpenSpec struct {
	// policy is the relay-specific decision about the relay that is ALREADY
	// installed -- adopt it (handled=true: openRelay stops and returns nil),
	// refuse a superseded open (err), or proceed (false, nil). It runs TWICE:
	// once before the pre-dial teardown, and again at install, because
	// whatever it decided before the dial may have been overtaken while the
	// lock was released. One field rather than a pre/install pair: both
	// relays pass the same decision at both points, so a second field only
	// re-created the transposition hazard the named fields exist to remove.
	// Per-relay argument checks live in the caller, before openRelay. On a
	// post-dial handled/err, openRelay cancels the lifetime and closes the
	// freshly dialed socket.
	policy func(connection *desktopConnection) (handled bool, err error)
	// closePrior tears down the prior relay. Called before the dial and
	// again at install (a concurrent open may have installed a fresh relay
	// while the lock was released). It DETACHES the prior relay (cancel +
	// force-close) without draining its read loop: openRelay holds the write
	// lock across it, so a bounded drain here would reintroduce the reader
	// freeze detach exists to avoid. The superseded relay's read loop
	// self-cleans; its socket is already force-closed.
	closePrior func()
	// dial opens the WebSocket and wraps its own error; it owns URL,
	// options, and read limits.
	dial func(dialCtx context.Context, proxy *HubProxy) (*websocket.Conn, error)
	// commit builds the relay around the dialed socket, stamps its owner
	// before installing it in the connection and launching the read loop.
	commit func(connection *desktopConnection, ws *websocket.Conn, ctx context.Context, cancel context.CancelFunc)
}

// openRelay is the shared open sequence of the control, media and userevents relays.
// The scaffolding it owns is exactly the part whose invariants are easy to fix
// in one relay and silently miss in the others:
//
//   - the write lock is RELEASED across the dial: holding lifecycleMu across
//     websocket.Dial would block every SidecarInfo/ProxyHTTP (read lock) for
//     the handshake, and the distributed hub path has no dial deadline of its
//     own;
//   - the dial is bounded by relayDialTimeout and bridged to the caller's
//     request context only for the dial's duration (cancelBridge);
//   - every abandon path after the lifetime context is created cancels it, and
//     every abandon path after the dial succeeds also closes the socket, so an
//     abandoned open leaks neither a context, nor a goroutine parked on one,
//     nor a WebSocket;
//   - after the dial, the connection is re-acquired and re-checked
//     (reacquireConnectionForInstall), so an open that raced a mode transition
//     abandons itself instead of installing onto a dead or replaced
//     connection, and the install policy runs AGAIN -- whatever it decided
//     before the dial may have been overtaken while the lock was released.
//
// What genuinely differs per relay arrives via spec (see relayOpenSpec).
func (a *App) openRelay(requestCtx context.Context, spec relayOpenSpec) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()

	// Decide and tear down any prior relay under the write lock, then RELEASE
	// it for the dial (see the doc above).
	unlock, err := a.acquireLifecycleLock()
	if err != nil {
		return err
	}
	connection := a.connection
	if connection == nil {
		unlock()
		return fmt.Errorf("not connected")
	}
	if handled, perr := spec.policy(connection); handled || perr != nil {
		unlock()
		return perr
	}
	spec.closePrior()
	baseCtx := connection.ctx
	proxy := connection.proxy
	unlock()

	ctx, cancel := context.WithCancel(baseCtx)
	cancelCtx, cancelBridge := ctxutil.WithLinkedCancel(ctx, requestCtx)
	defer cancelBridge() // cancelCtx only bridges the request context during the dial
	dialCtx, cancelDial := context.WithTimeout(cancelCtx, relayDialTimeout)
	defer cancelDial() // released after the post-dial Err() check
	ws, err := spec.dial(dialCtx, proxy)
	if err != nil {
		cancel()
		return err
	}
	if err := dialCtx.Err(); err != nil {
		cancel()
		_ = ws.CloseNow()
		return err
	}

	// Re-acquire the write lock to install. Abandon if a transition tore the
	// connection down while we dialed. On success unlock holds the write lock
	// this function now owes.
	unlock, err = a.reacquireConnectionForInstall(connection)
	if err != nil {
		cancel()
		_ = ws.CloseNow()
		return err
	}
	defer unlock()
	// Re-run the policy: whatever it decided before the dial may have been
	// overtaken while the lock was released.
	if handled, err := spec.policy(connection); handled || err != nil {
		cancel()
		_ = ws.CloseNow()
		return err
	}
	spec.closePrior()
	spec.commit(connection, ws, ctx, cancel)
	return nil
}

// dialChannelRelayAt opens a channel relay WebSocket at route/subprotocol.
func dialChannelRelayAt(ctx context.Context, proxy *HubProxy, route, subprotocol, label string) (*websocket.Conn, error) {
	wsURL := channelwire.HTTPToWS(proxy.baseURL) + route
	// Fail closed on a missing WS client (see HubProxy.requireWSClient): a nil
	// wsClient makes websocket.Dial fall back to http.DefaultClient, which
	// carries neither the cookie jar nor pinRedirectsToOrigin and would let a
	// hub-side off-origin 3xx on /ws/channel lead the CORS-free desktop process
	// off-origin.
	if err := proxy.requireWSClient(label); err != nil {
		return nil, err
	}
	client := *proxy.wsClient
	if proxy.jar != nil {
		client.Jar = proxy.jar.requestJar(proxy.base)
	}
	opts := &websocket.DialOptions{
		Subprotocols: []string{subprotocol},
		HTTPClient:   &client,
	}
	ws, _, err := websocket.Dial(ctx, wsURL, opts)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", label, err)
	}
	ws.SetReadLimit(channelwire.WSReadLimit)
	return ws, nil
}

// dialChannelRelay opens the channel WebSocket. A package var (mirroring
// dialUserEvents) so tests can hold a dial open and drive the adopt-vs-supersede
// fence deterministically -- the concurrent-open window is otherwise a race no
// test could pin down.
var dialChannelRelay = func(ctx context.Context, proxy *HubProxy) (*websocket.Conn, error) {
	return dialChannelRelayAt(ctx, proxy, contracts.WSRouteChannel, contracts.WSSubprotocolChannelRelay, "channel relay")
}

// dialMediaRelay opens the dedicated media channel WebSocket.
var dialMediaRelay = func(ctx context.Context, proxy *HubProxy) (*websocket.Conn, error) {
	return dialChannelRelayAt(ctx, proxy, contracts.WSRouteChannelMedia, contracts.WSSubprotocolChannelMediaRelay, "media relay")
}

// ChannelRelay bridges WebSocket channel relay traffic between the sidecar
// and the Tauri shell.
type ChannelRelay struct {
	wsRelay
	mu   sync.Mutex
	kind *relayKind
}

// relayKind holds what differs between the control relay and the media relay.
type relayKind struct {
	// label identifies the relay in errors and logs.
	label string
	// slot returns the field of the connection that holds the relay.
	slot func(*desktopConnection) **ChannelRelay
	dial func(context.Context, *HubProxy) (*websocket.Conn, error)
	// takeOver decides what an open does with the relay that the slot holds. It
	// has the results of relayOpenSpec.policy.
	takeOver     func(live *ChannelRelay, relayID uint64) (handled bool, err error)
	messageEvent func(data []byte, channelID string) *desktoppb.Event
	closeEvent   func(code uint32, reason string, wasClean bool) *desktoppb.Event
}

// controlRelayKind describes the relay for /ws/channel.
//
// An open adopts a live control relay. The sidecar persists across dev refreshes,
// so the frontend's reconnect attempt would otherwise tear down the hub-side
// binding and trigger a cleanup race that wipes channels the freshly-loaded page
// is about to use.
var controlRelayKind = &relayKind{
	label: "channel relay",
	slot:  func(c *desktopConnection) **ChannelRelay { return &c.relay },
	dial: func(ctx context.Context, proxy *HubProxy) (*websocket.Conn, error) {
		return dialChannelRelay(ctx, proxy)
	},
	takeOver: (*ChannelRelay).adoptOwner,
	messageEvent: func(data []byte, channelID string) *desktoppb.Event {
		return &desktoppb.Event{
			Payload: &desktoppb.Event_ChannelMessage{
				ChannelMessage: &desktoppb.ChannelMessageEvent{Data: data, ChannelId: channelID},
			},
		}
	},
	closeEvent: func(code uint32, reason string, wasClean bool) *desktoppb.Event {
		return &desktoppb.Event{
			Payload: &desktoppb.Event_ChannelClose{
				ChannelClose: &desktoppb.ChannelCloseEvent{Code: code, Reason: reason, WasClean: wasClean},
			},
		}
	},
}

// mediaRelayKind describes the relay for /ws/channel-media.
//
// An open replaces a live media relay. A media channel carries a stream that runs
// until its socket closes, and a reloaded page cannot close the streams of the
// page before it. Closing the old socket makes the Hub close those channels, so
// the Worker ends their capture and an active Private Entry.
var mediaRelayKind = &relayKind{
	label: "media relay",
	slot:  func(c *desktopConnection) **ChannelRelay { return &c.mediaRelay },
	dial:  func(ctx context.Context, proxy *HubProxy) (*websocket.Conn, error) { return dialMediaRelay(ctx, proxy) },
	takeOver: func(live *ChannelRelay, relayID uint64) (bool, error) {
		return false, live.rejectOlderOpen(relayID, live.kind.label)
	},
	messageEvent: func(data []byte, channelID string) *desktoppb.Event {
		return &desktoppb.Event{
			Payload: &desktoppb.Event_MediaMessage{
				MediaMessage: &desktoppb.MediaMessageEvent{Data: data, ChannelId: channelID},
			},
		}
	},
	closeEvent: func(code uint32, reason string, wasClean bool) *desktoppb.Event {
		return &desktoppb.Event{
			Payload: &desktoppb.Event_MediaClose{
				MediaClose: &desktoppb.MediaCloseEvent{Code: code, Reason: reason, WasClean: wasClean},
			},
		}
	},
}

// installed returns the relay of this kind on connection, or nil.
func (k *relayKind) installed(connection *desktopConnection) *wsRelay {
	if relay := *k.slot(connection); relay != nil {
		return &relay.wsRelay
	}
	return nil
}

// detachFrom detaches the relay of this kind (cancel + force-close its socket) and
// clears its slot, returning the done channel for the caller to drainRelay AFTER
// releasing lifecycleMu (nil if no relay was installed). It is the internal teardown
// used by the open paths (replacing a relay) and by connection teardown; the
// ownership fence lives in the exported CloseChannelRelay and CloseMediaRelay, which
// are the only entries a frontend wrapper can reach.
//
// It takes the connection explicitly, because a teardown that has already claimed it
// out of the App (see beginDisconnect) can no longer reach it through a.connection.
//
// Caller holds a.lifecycleMu for writing.
func (k *relayKind) detachFrom(connection *desktopConnection) <-chan struct{} {
	if connection == nil {
		return nil
	}
	slot := k.slot(connection)
	if *slot == nil {
		return nil
	}
	done := (*slot).detach()
	// Ownership is dropped with the relay it named: the id lives on the relay itself,
	// so a close from that owner cannot reach a LATER relay -- the exact confusion the
	// id exists to prevent.
	*slot = nil
	return done
}

// detachRelays detaches every relay of connection without draining. Each teardown
// of a connection calls it, so none can omit a relay.
//
// Caller holds a.lifecycleMu for writing.
func detachRelays(connection *desktopConnection) {
	_ = controlRelayKind.detachFrom(connection)
	_ = mediaRelayKind.detachFrom(connection)
	_ = closeUserEventsRelayOn(connection)
}

// OpenChannelRelay establishes (or adopts) the channel relay for relayID, the
// frontend wrapper making the request. See wsRelay.owner for why the id travels
// with the request.
func (a *App) OpenChannelRelay(requestCtx context.Context, relayID uint64) error {
	return a.openRelayOfKind(requestCtx, controlRelayKind, relayID)
}

// OpenMediaRelay establishes the media relay for relayID and closes the media relay
// of any earlier wrapper. See mediaRelayKind for the reason.
func (a *App) OpenMediaRelay(requestCtx context.Context, relayID uint64) error {
	return a.openRelayOfKind(requestCtx, mediaRelayKind, relayID)
}

func (a *App) openRelayOfKind(requestCtx context.Context, kind *relayKind, relayID uint64) error {
	return a.openRelay(requestCtx, relayOpenSpec{
		policy: func(connection *desktopConnection) (handled bool, err error) {
			live := *kind.slot(connection)
			if live == nil {
				return false, nil
			}
			return kind.takeOver(live, relayID)
		},
		closePrior: func() { _ = kind.detachFrom(a.connection) }, // detach without draining under the lock
		dial:       kind.dial,
		commit: func(connection *desktopConnection, ws *websocket.Conn, ctx context.Context, cancel context.CancelFunc) {
			relay := &ChannelRelay{
				wsRelay: newWSRelay(ws, ctx, cancel, relayID),
				kind:    kind,
			}
			// Read the current owner on each emit because another wrapper can
			// adopt this relay while the reader runs.
			relay.emit = a.emitForOwner(&relay.wsRelay)
			*kind.slot(connection) = relay
			go relay.runReadLoop()
		},
	})
}

// adoptOwner makes relayID the owner of a live relay ONLY when that open is at least
// as new as the present owner: a stale open (an earlier wrapper whose request the
// sidecar ran late) must abandon itself rather than stealing ownership back. Without
// it a slow open from wrapper 1 re-stamps owner=1 after wrapper 2 already committed,
// and wrapper 1's later Close then tears the relay down out from under the active
// wrapper 2. openRelay asks both before the dial and again at install, where a
// concurrent open may have beaten this one.
func (r *ChannelRelay) adoptOwner(relayID uint64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.adoptChannelOwner(relayID)
}

func (a *App) SendChannelMessage(requestCtx context.Context, relayID uint64, data []byte) error {
	return a.sendRelayMessage(requestCtx, controlRelayKind, relayID, data)
}

func (a *App) SendMediaMessage(requestCtx context.Context, relayID uint64, data []byte) error {
	return a.sendRelayMessage(requestCtx, mediaRelayKind, relayID, data)
}

func (a *App) sendRelayMessage(requestCtx context.Context, kind *relayKind, relayID uint64, data []byte) error {
	done, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer done()
	unlock, err := a.acquireLifecycleRLock()
	if err != nil {
		return err
	}
	connection := a.connection
	var relay *ChannelRelay
	if connection != nil {
		relay = *kind.slot(connection)
	}
	if relay == nil {
		unlock()
		return fmt.Errorf("%s not open", kind.label)
	}
	unlock()

	// Gate entry on the request context, then write under the relay's LIFETIME
	// context. coder/websocket force-closes the underlying connection for any
	// cancellable context passed to Write that cancels -- it registers
	// context.AfterFunc(ctx, c.close) -- so binding the write to the per-RPC
	// requestCtx would let one caller's cancel or an expired deadline tear down
	// the shared relay for every subscriber. This mirrors the E2EE channel
	// (tunnel.Channel.sendInnerContext), which writes under the channel lifetime
	// for the same reason. A write blocked on a slow peer is bounded by the read
	// loop, which cancels relay.ctx once the relay stops reading.
	if err := requestCtx.Err(); err != nil {
		return err
	}
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if relay.ownerNow() != relayID {
		return fmt.Errorf("%s owner changed", kind.label)
	}
	if err := relay.ctx.Err(); err != nil {
		return fmt.Errorf("%s closed: %w", kind.label, err)
	}
	if err := relay.ws.Write(relay.ctx, websocket.MessageBinary, data); err != nil {
		// A write failure ends a WebSocket, and coder/websocket does NOT
		// force-close the conn on a data-frame write error. Close the socket so the
		// parked read loop unblocks into its emit path and delivers the relay close to
		// the frontend, which re-resolves. Otherwise a half-open connection (writes
		// fail while the read stays blocked with no inbound frame to fail on) leaves
		// the relay at readyState OPEN with every later send -- including a fresh
		// channel's Noise handshake -- failing silently until a manual reload. The
		// E2EE channel tears down on the same signal (tunnel.Channel.sendInnerContext).
		// CloseNow, not r.cancel(): cancelling the lifetime makes the read loop return
		// WITHOUT emitting (the stale-close gap the owner fence guards against), so the
		// frontend would never learn the relay died.
		_ = relay.ws.CloseNow()
		return err
	}
	return nil
}

// CloseChannelRelay tears down the relay IF relayID still owns it.
//
// A close names the relay it means, because it cannot rely on arriving before a
// successor's open: RPCSession runs every request on its own goroutine with no
// ordering, so this can execute after a later OpenChannelRelay handed the relay to
// another wrapper. Closing that relay would wedge the successor silently -- the
// teardown cancels the relay context before the read loop can emit, so no
// channel relay close ever reaches the frontend and the socket stays OPEN forever with
// every send failing. Ignoring a stale close makes the outcome independent of how
// the sidecar happens to schedule the two requests.
func (a *App) CloseChannelRelay(relayID uint64) error {
	return a.closeRelayOfKind(controlRelayKind, relayID)
}

// CloseMediaRelay tears down the dedicated media relay IF relayID still owns it.
func (a *App) CloseMediaRelay(relayID uint64) error {
	return a.closeRelayOfKind(mediaRelayKind, relayID)
}

func (a *App) closeRelayOfKind(kind *relayKind, relayID uint64) error {
	return a.closeRelayIfOwner(relayID, kind.installed, func() <-chan struct{} { return kind.detachFrom(a.connection) })
}

// closeRelayIfOwner is the shared body of CloseChannelRelay, CloseMediaRelay and
// CloseUserEventsRelay: begin an operation, detach the relay under lifecycleMu
// only while relayID still owns it, then drain OUTSIDE the write lock -- the
// detach (cancel + force-close) is fast and safe under the lock, but the read
// loop's wedged emit can take up to relayDrainTimeout to unblock, and waiting
// for it under lifecycleMu would freeze every SidecarInfo/ProxyHTTP/
// SendChannelMessage reader for that window. The open path already routes all
// relays through one dial-and-install core (openRelay); this is the close
// side's counterpart, so the ownership fence and the drain-off-the-lock rule
// land once. getRelay picks the relay slot this close names (nil when none is
// installed); closeRelay is the internal per-relay teardown.
func (a *App) closeRelayIfOwner(relayID uint64, getRelay func(*desktopConnection) *wsRelay, closeRelay func() <-chan struct{}) error {
	opDone, err := a.beginOperation()
	if err != nil {
		return err
	}
	defer opDone()
	a.lifecycleMu.Lock()
	var drain <-chan struct{}
	if a.connection != nil {
		if relay := getRelay(a.connection); relay != nil {
			drain = closeIfOwner(relay, relayID, closeRelay)
		}
	}
	a.lifecycleMu.Unlock()
	drainRelay(drain)
	return nil
}

func (r *ChannelRelay) runReadLoop() { r.run(r.readLoop) }

func (r *ChannelRelay) readLoop() {
	defer r.cancel()
	for {
		_, data, err := r.ws.Read(r.ctx)
		if err != nil {
			if r.ctx.Err() != nil {
				return
			}
			slog.Debug(r.kind.label+" read error", "error", err)
			// emitClose cancels before emitting; see wsRelay.emitClose for why the
			// order matters (a concurrent adoptOwner gates on ctx.Err()==nil).
			r.emitClose(err, r.kind.closeEvent)
			return
		}

		// The shell queues each frame under its channel, so it can shed the one
		// channel that holds the most when the renderer falls behind. A frame
		// whose id cannot be read goes with an empty id, which the shell treats
		// as a frame of no channel.
		channelID, _ := channelwire.PeekChannelID(data)
		r.emit(r.kind.messageEvent(data, channelID))
	}
}
