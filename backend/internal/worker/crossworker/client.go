package crossworker

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/ctxutil"
)

// channelOpenTimeout limits a single cross-worker E2EE channel open (the
// delegation mint plus the Noise_NK handshake). The open runs under the
// Client's lifetime context, which has no deadline, so without this a hub that
// accepts the connection but stalls the handshake could wedge the shared open
// -- and every caller waiting on it -- indefinitely.
//
// Sourced from the tunnel package rather than restated: it bounds tunnel.OpenChannel,
// so the figure belongs beside that call, where the open's own internal budgets
// (sessionVerifyTimeout) are reasoned against it. The desktop sidecar bounds the same
// call and had its own hand-copied 30s.
const channelOpenTimeout = tunnel.DefaultChannelOpenTimeout

// DelegationProvider supplies a fresh delegation-token bearer for the user
// the spawning worker needs to act as. The implementation calls the hub's
// /worker/delegation-tokens/mint endpoint with the worker's own AuthToken
// and caches the result.
type DelegationProvider interface {
	GetBearer(ctx context.Context, userID userid.UserID) (string, error)
	// DropBearer forgets and revokes the cached token of userID when that
	// token is still bearer, so the next GetBearer mints a new one. The Client
	// calls it when the Hub refused bearer.
	DropBearer(ctx context.Context, userID userid.UserID, bearer string) error
}

// Client maintains a pool of E2EE channels keyed by (target_worker, user) so
// calls with different delegation scopes never share a Noise_NK session.
//
// All hub calls (GetWorkerHandshakeParams, OpenChannel, /ws/channel)
// authenticate with a delegation token obtained via DelegationProvider.
type Client struct {
	Pins       *tofupins.Store
	Delegation DelegationProvider
	endpoint   *hubtransport.Endpoint
	// The two lanes an open needs, built ONCE. Every other consumer of the lane
	// API takes its clients at construction (NewHubUnaryBridge,
	// NewHubEventStreamer, NewDelegationStore, hub.New); this one built a pair
	// per channel open, on a path that already holds the pool mutex.
	unaryClient     *http.Client
	webSocketClient *http.Client
	ctx             context.Context
	cancel          context.CancelFunc

	mu       sync.Mutex
	channels map[clientKey]*tunnel.Channel
	// inflight single-flights concurrent opens for the same key: the first
	// caller to miss the cache starts the open and later callers wait on it.
	inflight map[clientKey]*channelOpen
}

type clientKey struct {
	WorkerID string
	UserID   string
}

// channelOpen is a single in-flight channel open shared by every caller that
// requested the same (worker, user) while it runs, so a burst of concurrent
// calls mints one delegation token and dials one Noise_NK handshake instead
// of N (all but one otherwise discarded).
type channelOpen struct {
	done chan struct{}
	ch   *tunnel.Channel
	err  error
	// joiners counts the callers that found this open in flight and waited on
	// it instead of starting their own. Client.mu guards it. Only a test reads
	// it: the test waits until every concurrent caller joined before it lets
	// the open finish, so that no caller arrives after the open ended.
	joiners int
}

// New returns a ready-to-use Client.
func New(lifetimeCtx context.Context, endpoint *hubtransport.Endpoint, pins *tofupins.Store, dp DelegationProvider) *Client {
	if lifetimeCtx == nil {
		panic("crossworker.New: lifetime context is required")
	}
	ctx, cancel := context.WithCancel(lifetimeCtx)
	return &Client{
		Pins:            pins,
		Delegation:      dp,
		endpoint:        endpoint,
		unaryClient:     endpoint.UnaryClient(hubtransport.DefaultUnaryTimeout),
		webSocketClient: endpoint.WebSocketClient(),
		ctx:             ctx,
		cancel:          cancel,
		channels:        make(map[clientKey]*tunnel.Channel),
		inflight:        make(map[clientKey]*channelOpen),
	}
}

// channelFor returns a (cached) E2EE channel to targetWorkerID for
// userID. Mints a fresh delegation token + channel on cache miss.
func (c *Client) channelFor(ctx context.Context, targetWorkerID string, userID userid.UserID) (*tunnel.Channel, error) {
	if err := c.validateOpen(targetWorkerID, userID); err != nil {
		return nil, err
	}
	key := clientKey{WorkerID: targetWorkerID, UserID: userID.String()}

	c.mu.Lock()
	if existing, ok := c.channels[key]; ok && existing != nil {
		if !existing.Closed() {
			c.mu.Unlock()
			return existing, nil
		}
		// Evict the dead channel now rather than leaving it referenced until a
		// later successful open overwrites it: runChannelOpen only writes
		// c.channels[key] on success, so a persistent open failure would keep the
		// torn-down *tunnel.Channel pinned in the map. Mirrors desktop
		// channelPool.getOrOpen, which deletes a closed entry inline. The two
		// single-flight opener skeletons are deliberately duplicated: desktop
		// owns epoch/revision cancel + eager eviction; this client owns
		// ExpectedUserID identity pinning + lazy eviction. A shared generic
		// opener was rejected — see https://github.com/leapmux/leapmux/issues/281.
		delete(c.channels, key)
	}
	// Single-flight: reuse an in-flight open for this key instead of minting a
	// second delegation token and running a redundant Noise_NK handshake. The
	// open runs on its own goroutine under the Client's lifetime context (not any
	// one caller's), so a caller cancelling only unblocks that caller -- the
	// shared open, and every other waiter, keeps going.
	open, inFlight := c.inflight[key]
	if inFlight {
		open.joiners++
	} else {
		open = &channelOpen{done: make(chan struct{})}
		c.inflight[key] = open
		go c.runChannelOpen(open, key, targetWorkerID, userID)
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	case <-open.done:
		if open.err != nil {
			return nil, open.err
		}
		return open.ch, nil
	}
}

// dedicatedChannel opens an unpooled channel to targetWorkerID. The
// caller owns it and must Close it.
//
// It shares channelFor's argument validation but deliberately not its
// cache: see StreamInner for why a subscriber needs a channel id nobody
// else is registering against.
func (c *Client) dedicatedChannel(ctx context.Context, targetWorkerID string, userID userid.UserID) (*tunnel.Channel, error) {
	if err := c.validateOpen(targetWorkerID, userID); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Bound the open by the CALLER's context as well as the Client's.
	//
	// The pooled path deliberately does not do this -- its open is shared,
	// so one caller walking away must not abort it for the others -- but
	// this channel has exactly one caller by construction. Without the
	// join, a cancelled StreamInner stayed parked here for up to
	// channelOpenTimeout completing a handshake it then immediately
	// closed, holding the worker-side stream handler goroutine open long
	// after the client was gone.
	openCtx, cancel := ctxutil.WithLinkedCancel(ctx, c.ctx)
	defer cancel()

	return c.openChannel(openCtx, targetWorkerID, userID)
}

// validateOpen rejects the arguments no channel open can proceed without,
// and the already-shut-down Client. Shared by both open paths so a new
// required field cannot be enforced on one and forgotten on the other.
func (c *Client) validateOpen(targetWorkerID string, userID userid.UserID) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if targetWorkerID == "" {
		return errors.New("crossworker: target_worker_id required")
	}
	if userID.IsZero() {
		return errors.New("crossworker: user_id required")
	}
	return nil
}

// runChannelOpen performs a single shared channel open and publishes the result
// to every waiter. It caches a successful channel and always clears the
// in-flight marker so the next cache miss starts a fresh open.
func (c *Client) runChannelOpen(open *channelOpen, key clientKey, targetWorkerID string, userID userid.UserID) {
	ch, err := c.openChannel(c.ctx, targetWorkerID, userID)

	c.mu.Lock()
	defer c.mu.Unlock()
	if cur := c.inflight[key]; cur == open {
		delete(c.inflight, key)
	}
	if err == nil {
		if cerr := c.ctx.Err(); cerr != nil {
			// The Client was closed while dialing; do not pool a channel whose
			// lifetime context is already cancelled.
			ch.Close()
			ch, err = nil, cerr
		} else {
			c.channels[key] = ch
		}
	}
	open.ch, open.err = ch, err
	close(open.done)
}

// openChannel mints a delegation token and opens a fresh E2EE channel, bounded
// by channelOpenTimeout so a stalled hub cannot wedge the shared open. A token
// that the Hub refuses is dropped, and the open runs once more with a new one
// (see WithBearer).
//
// parent decides what else can abort it: the pooled path passes the
// Client's lifetime, because that open is shared and no single waiter may
// cancel it, while the dedicated path passes a context joined with its
// one caller's.
func (c *Client) openChannel(parent context.Context, targetWorkerID string, userID userid.UserID) (*tunnel.Channel, error) {
	openCtx, cancel := context.WithTimeout(parent, channelOpenTimeout)
	defer cancel()

	return WithBearer(openCtx, c.Delegation, userID, func(bearer string) (*tunnel.Channel, error) {
		return c.openChannelWith(openCtx, targetWorkerID, userID, bearer)
	})
}

// openChannelWith opens a fresh E2EE channel to targetWorkerID that
// authenticates with bearer.
func (c *Client) openChannelWith(openCtx context.Context, targetWorkerID string, userID userid.UserID, bearer string) (*tunnel.Channel, error) {
	var pinStore tunnel.KeyPinStore
	if c.Pins != nil {
		pinStore = c.Pins
	}
	openOpts := &tunnel.OpenChannelOptions{
		LifetimeContext: c.ctx,
		BearerToken:     bearer,
		KeyPin:          pinStore,
		// Both clients come from the endpoint. Left nil, tunnel.OpenChannel
		// falls back to http.DefaultClient, which knows nothing about a
		// `unix:`/`npipe:` hub -- so a cross-worker call on a socket hub could
		// not open a channel at all -- and which shares the process-global
		// pool with every other caller.
		HTTPClient:          c.unaryClient,
		WebSocketHTTPClient: c.webSocketClient,
		// The pool key includes userID, so the channel must authenticate as that
		// user. A DelegationProvider returning another user's bearer -- a cache
		// keyed on too few fields, a mint response that does not
		// match its request -- would otherwise pool a channel the Hub authenticated
		// as X under the key for Y, and every later CallInner on it would silently
		// run as X with nothing in the stack able to detect it.
		ExpectedUserID: userID.String(),
	}
	// BaseURL, not HubURL: a `unix:`/`npipe:` hub presents the placeholder
	// origin that its transport dials, and every other scheme is unchanged.
	ch, err := tunnel.OpenChannel(openCtx, c.endpoint.BaseURL(), targetWorkerID, openOpts)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeUnknown && openCtx.Err() == nil && isChannelTransportOpenErr(err) {
			return nil, connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err)
		}
		return nil, err
	}
	return ch, nil
}

// isChannelTransportOpenErr reports whether an uncoded OpenChannel failure came
// from the sibling channel dropping during handshake or session verification
// (e.g., right after the open Ping reply) rather than a local bug.
func isChannelTransportOpenErr(err error) bool {
	return errors.As(err, new(*tunnel.TransportClosedError)) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, context.Canceled) ||
		websocket.CloseStatus(err) != -1
}

// CallInner sends a unary inner RPC to a sibling worker. userID is the
// delegation scope used both for minting the bearer and for keying the
// channel pool. An error that the sibling's handler answers comes back as the
// *channelwire.RPCError that tunnel.Channel.CallRPC returns, which keeps its code.
func (c *Client) CallInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	ch, err := c.channelFor(ctx, targetWorkerID, userID)
	if err != nil {
		return nil, err
	}
	resp, err := ch.CallRequest(ctx, req)
	if err != nil {
		if _, ok := errors.AsType[*tunnel.TransportClosedError](err); ok {
			// Preserve the dispatch phase across IPC. A Connect failure here
			// would let tab close treat a lost reply as an offline Worker.
			return nil, relayDisconnected(err)
		}
		return nil, err
	}
	return resp.GetPayload(), nil
}

// StreamInner subscribes to a server-streaming inner RPC and invokes
// onMsg for every message. Returns when the stream ends or ctx is
// cancelled. userID semantics match CallInner.
//
// Unlike CallInner this does NOT use the pooled channel: it opens a
// dedicated one and closes it when the stream ends.
//
// Subscription state on the target worker is keyed by channel id -- the
// watcher registry holds one registration per (entity, channel) -- and a
// WatchEvents request states that channel's whole current interest. Two
// concurrent streams sharing a pooled channel therefore overwrite each
// other: the second subscription silently unsubscribes every entity the
// first one uniquely held, with no error on either side, so the first
// CLI simply stops receiving events and never learns why. Pooling is a
// connection-reuse optimisation; it must not make two independent
// subscribers share an identity.
func (c *Client) StreamInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, bindCtrl func(channel.StreamController)) error {
	ch, err := c.dedicatedChannel(ctx, targetWorkerID, userID)
	if err != nil {
		return err
	}
	defer ch.Close()
	return runStream(ctx, ch, req, onMsg, bindCtrl)
}

// streamRPCChannel is what runStream needs from a dedicated channel.
// *tunnel.Channel implements it, and a test substitutes a fake.
type streamRPCChannel interface {
	streamChannel
	ClosedErr() error
	SendRequestNoWait(ctx context.Context, req *leapmuxv1.InnerRpcRequest, handlers tunnel.RPCHandlers) (uint64, error)
	UnregisterPending(reqID uint64)
	UnregisterStream(reqID uint64)
}

// runStream runs one server-streaming inner RPC on ch, which belongs to this
// stream alone, and returns when the stream ends, onMsg fails, or ctx cancels.
func runStream(ctx context.Context, ch streamRPCChannel, req *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, bindCtrl func(channel.StreamController)) error {
	done := make(chan struct{})
	var doneOnce sync.Once
	var streamErr error
	finish := func(err error) {
		doneOnce.Do(func() {
			streamErr = err
			close(done)
		})
	}
	// stopping drops queued frames as soon as teardown begins, while sendMu and
	// closed act as the single settlement gate across all final paths so no
	// frame is delivered after End: true or an error frame, and teardown waits
	// for any in-flight onMsg before runStream returns.
	var stopping atomic.Bool
	var sendMu sync.Mutex
	var closed bool
	forward := func(m *leapmuxv1.InnerStreamMessage) (settled bool, sendErr error) {
		if stopping.Load() {
			return false, nil
		}
		sendMu.Lock()
		defer sendMu.Unlock()
		if closed {
			return false, nil
		}
		if onMsg != nil {
			sendErr = onMsg(m)
		}
		if sendErr != nil || m.GetEnd() || m.GetError() != nil {
			closed = true
			stopping.Store(true)
			settled = true
		}
		return settled, sendErr
	}
	// settleError ends the stream with rpcErr, unless another outcome settled it
	// first. The caller also gets the error as a frame, because the Connect error
	// that the router makes of the returned one has no reason, and it looks like
	// an error of the local socket.
	settleError := func(rpcErr *channelwire.RPCError) error {
		frame := channelwire.NewStreamErrorWithDetails(rpcErr.Code, rpcErr.Message, rpcErr.Domain, rpcErr.Reason)
		if settled, _ := forward(frame); settled {
			finish(rpcErr)
		}
		<-done
		return streamErr
	}
	// settleTransportError ends the stream without synthesizing an in-band Worker
	// refusal frame, so local channel rejections surface as transport errors rather
	// than pretending the sibling Worker refused the call.
	settleTransportError := func(err error) {
		sendMu.Lock()
		if closed {
			sendMu.Unlock()
			return
		}
		closed = true
		stopping.Store(true)
		sendMu.Unlock()
		finish(err)
	}
	// Register Stream, StreamRejected, and StreamClosed without Response:
	// tunnel.Channel.routeResponse converts unary Worker refusals into ordered
	// stream error frames delivered on Stream, local channel frame rejections
	// arrive on StreamRejected, and StreamClosed runs only after the callback
	// dispatcher drains every already-queued frame (such as ProcessExited).
	reqID, err := ch.SendRequestNoWait(ctx, req, tunnel.RPCHandlers{
		Stream: func(m *leapmuxv1.InnerStreamMessage) {
			settled, sendErr := forward(m)
			if !settled {
				return
			}
			switch {
			case m.GetError() != nil:
				finish(channelwire.ErrorOf(m.GetError()))
			case sendErr != nil:
				finish(sendErr)
			default:
				finish(nil)
			}
		},
		StreamRejected: func(rejErr error) {
			if rpcErr, ok := errors.AsType[*channelwire.RPCError](rejErr); ok {
				settleTransportError(connect.NewError(connect.Code(rpcErr.Code), rpcErr.Message).WithCause(rpcErr))
				return
			}
			settleTransportError(rejErr)
		},
		StreamClosed: func(closeErr error) {
			if err := ctx.Err(); err != nil {
				settleTransportError(err)
				return
			}
			if closeErr == nil {
				closeErr = ch.ClosedErr()
			}
			if closeErr == nil {
				closeErr = errors.New("sibling worker channel closed")
			}
			frame := channelwire.NewStreamErrorWithDetails(
				int32(connect.CodeUnavailable),
				closeErr.Error(),
				leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED,
				leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED,
			)
			if settled, _ := forward(frame); settled {
				finish(relayDisconnected(closeErr))
			}
		},
	})
	if err != nil {
		if ctx.Err() == nil && ch.Context().Err() != nil {
			// The channel ended before it accepted the request.
			return settleError(relayDisconnected(err))
		}
		return err
	}
	// Defers run LIFO: stop admitting new frames first, unregister handlers
	// next, then take sendMu to wait for any in-flight onMsg before returning.
	defer func() {
		sendMu.Lock()
		closed = true
		sendMu.Unlock()
	}()
	defer ch.UnregisterStream(reqID)
	defer stopping.Store(true)
	// Expose a controller so the local-IPC router can forward UpdateStream
	// frames and cancellations onto this dedicated channel's correlation id.
	var ctrlErrCh chan error
	if bindCtrl != nil {
		if rpcaccess.CoalescesClientStreamFrames(req.GetMethod()) {
			bindCtrl(newCoalescingStreamCtrl(ch, reqID))
		} else {
			ctrlErrCh = make(chan error, 1)
			bindCtrl(newOrderedStreamCtrl(ch, reqID, func(err error) {
				select {
				case ctrlErrCh <- err:
				default:
				}
			}))
		}
	}
	select {
	case <-done:
		return streamErr
	case ctrlErr := <-ctrlErrCh:
		if errors.Is(ctrlErr, errStreamQueueOverflow) {
			return settleError(&channelwire.RPCError{Code: int32(connect.CodeResourceExhausted), Message: ctrlErr.Error()})
		}
		if cause := ch.ClosedErr(); cause != nil {
			return settleError(relayDisconnected(cause))
		}
		if _, ok := errors.AsType[*tunnel.TransportClosedError](ctrlErr); ok {
			return settleError(relayDisconnected(ctrlErr))
		}
		return settleError(&channelwire.RPCError{Code: int32(connect.CodeInvalidArgument), Message: ctrlErr.Error()})
	case <-ctx.Done():
		return ctx.Err()
	}
}

// relayDisconnected is the error of a call that lost the channel to its sibling
// worker. The reason lets the CLI tell the lost reply from an offline worker.
func relayDisconnected(cause error) *channelwire.RPCError {
	return &channelwire.RPCError{
		Code:    int32(connect.CodeUnavailable),
		Message: cause.Error(),
		Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED,
	}
}

// Close terminates all pooled channels.
func (c *Client) Close() {
	c.mu.Lock()
	c.cancel()
	channels := c.channels
	c.channels = make(map[clientKey]*tunnel.Channel)
	c.mu.Unlock()
	for _, ch := range channels {
		if ch != nil {
			ch.Close()
		}
	}
}

// AcquireChannelForTest exposes channel acquisition for cross-package integration tests.
func (c *Client) AcquireChannelForTest(ctx context.Context, workerID string, userID userid.UserID) (*tunnel.Channel, error) {
	return c.channelFor(ctx, workerID, userID)
}
