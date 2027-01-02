// Package tunnel provides a public E2EE channel client for the desktop app
// to communicate with Workers via the Hub relay.
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/logging"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/workerkeys"
	"github.com/leapmux/leapmux/util/ctxutil"
)

// sessionVerifyTimeout bounds the open-time Ping round trip (see OpenChannel). It
// is the open's budget, not a normal RPC's: the claim exchange it replaced used the
// same 10s, and callers with an unbounded context rely on it to fail rather than
// hang on a worker whose session is wedged. The browser's channelSession keeps the
// same budget as its REKEY_TIMEOUT_MS; both are generated from contracts/wire.json.
const sessionVerifyTimeout = contracts.SessionVerifyTimeout

// The channel retires if a frame cannot finish writing within this limit.
// The budget belongs to the transport and also applies to rekey frames.
const channelFrameWriteTimeout = 10 * time.Second

// defaultCallRPCTimeout is the fallback response timeout applied by CallRequest
// when the caller passes a context with no deadline.
const defaultCallRPCTimeout = 30 * time.Second

// Channel manages a single E2EE channel from the desktop app to a Worker
// via the Hub's WebSocket relay.
//
// In-band Noise rekey (Request/Ack/Reject) rotates transport keys without
// closing the channel, so multiplexed tunnel.Conn port-forwards and SOCKS
// sessions survive. Clients initiate at SessionKeyMaxAge (1h) or SoftNonceLimit;
// the worker rejects age-only attempts inside MinRekeyInterval (50m) unless
// SoftNonceLimit is exceeded. Soft/hard nonce ceilings still fail closed on
// HardNonceLimit. See channelwire.AllowRekey / ShouldInitiateRekey.
type Channel struct {
	channelID string
	// userID is the identity the Hub authenticated this channel's open as. It is
	// the one fact the Hub goes out of its way to return, and it is immutable for
	// the channel's life -- exposed via UserID so a caller that pools channels can
	// key on what the Hub actually said rather than on what it asked for.
	userID  string
	session *noiseutil.Session
	ws      *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc

	// maxReassembled is the send/reassembly ceiling derived from the
	// negotiated OpenChannelResponse.max_message_size payload budget
	// (channelwire.MaxReassembledMessageSize): payload plus envelope headroom.
	// Clients never configure this; OpenChannel refuses a missing or
	// out-of-bounds announcement.
	maxReassembled int

	// sendGate serializes outbound frames under two permits (one per chunk's
	// encrypt+write, one across a multi-chunk message) so a small tunnel frame
	// can overtake a large RPC without abandoning a committed multi-chunk send.
	// See channelwire.SendGate.
	sendGate channelwire.SendGate
	mu       sync.Mutex

	nextReqID  uint64 // last allocated correlation id; guarded by mu (see allocateReqIDLocked)
	pending    map[uint64]chan<- *leapmuxv1.InnerRpcResponse
	streamCbs  map[uint64]*streamCallback
	reassembly map[uint64]*channelwire.ChunkBuffer
	closed     atomic.Bool
	closeErrMu sync.Mutex
	closeErr   error

	// The first Close caller signals closeFinished. The receiver also has
	// to return, since a WebSocket read can initiate transport close itself.
	closeFinished chan struct{}
	closeDone     chan struct{}

	// rekey holds the in-band-rekey state machine (fresh key-agreement material,
	// multi-waiter broadcast, policy fields, watchdog disarm signal). See
	// rekeyController for the two-lock invariant that governs its fields.
	rekey rekeyController

	// callClock supplies the timer for CallRequest's no-deadline fallback.
	// Production channels leave it nil and use quartz.NewReal(); unit tests
	// inject a quartz.Mock so fallback timeout tests run deterministically
	// against the real defaultCallRPCTimeout without sleeps.
	callClock quartz.Clock
}

const callRequestTimeoutTag = "tunnel.callRequestTimeout"

func (ch *Channel) callTimeoutClock() quartz.Clock {
	if ch.callClock != nil {
		return ch.callClock
	}
	return quartz.NewReal()
}

// (rekeyController, rekeyOutcome, rekeySecrets, and the in-band rekey methods
// live in channel_rekey.go — the rekey state machine is one cohesive unit.)

// The per-message chunk buffer (accumulate, cap, poison) is the shared
// channelwire.ChunkBuffer. The worker session (internal/worker/channel.reassembler)
// wraps the SAME struct in a DELIBERATELY different state machine -- peer-initiated
// requests, no handler registry, separate live and tombstone caps, final-chunk
// reaping, single-goroutine access. Read that type before changing the reassembly
// here: the struct is shared, but the machines around it encode each receiver's own
// trust model.

// liveReassemblyLocked counts the reassembly entries still accumulating bytes --
// reassembly minus its tombstones -- which, not len(reassembly), is what the
// DefaultMaxIncompleteChunked cap is applied to: a tombstone holds no bytes (poison
// releases its parts) and exists only so an errored id's remaining chunks are
// recognised and dropped, so letting one burn a cap slot would let four protocol
// violations permanently reject every subsequent chunked message on an otherwise
// healthy channel -- the exact denial of service the cap exists to prevent. The
// count is the shared channelwire.CountByState's live half (the tunnel client
// takes only live because its tombstones are reaped by handler unregistration,
// unlike the worker session which bounds tombstones itself). Derived rather than
// kept as a running total so it can never drift from the map it describes. Caller
// holds ch.mu. The browser client derives the same count
// (frontend/src/lib/reassembler.ts, Reassembler.liveCount).
func (ch *Channel) liveReassemblyLocked() int {
	live, _ := channelwire.CountByState(ch.reassembly)
	return live
}

// startReassemblyLocked registers a fresh accumulation buffer for correlationID.
// Caller holds ch.mu.
func (ch *Channel) startReassemblyLocked(correlationID uint64) *channelwire.ChunkBuffer {
	buf := &channelwire.ChunkBuffer{}
	ch.reassembly[correlationID] = buf
	return buf
}

// poisonReassemblyLocked turns correlationID's entry into a tombstone: it
// releases whatever bytes were accumulated but KEEPS the map entry so the id's
// remaining chunks are recognised and silently dropped instead of re-accumulating
// or re-erroring the request once per chunk. It creates the entry when the id has
// none, which is the over-cap case -- that violation is detected before any buffer
// exists, yet still needs a tombstone, or chunks 2..N of the rejected message each
// storm the channel's sole receive goroutine. Idempotent. Caller holds ch.mu.
func (ch *Channel) poisonReassemblyLocked(correlationID uint64) {
	buf, ok := ch.reassembly[correlationID]
	if !ok {
		buf = &channelwire.ChunkBuffer{}
		ch.reassembly[correlationID] = buf
	}
	buf.Poison()
}

// dropReassemblyLocked removes correlationID's entry, live or tombstone. Caller
// holds ch.mu.
func (ch *Channel) dropReassemblyLocked(correlationID uint64) {
	delete(ch.reassembly, correlationID)
}

const streamCallbackQueueSize = 64

// RPCHandlers are installed atomically before an inner RPC is sent. Response
// must be buffered so delivery rarely blocks the channel's sole receive loop;
// when a saturated stream consumer does stall it, recvLoop applies backpressure
// (it stops reading) rather than tearing down the channel. Stream callbacks run
// on a per-request dispatcher so a slow consumer does not hold the channel lock
// or run on the receive goroutine; note the backpressure is channel-wide: a
// consumer stalled past its 64-message queue eventually stalls dispatch of
// unrelated responses too, until the channel closes or the consumer drains.
//
// Stream receives every frame that the worker sends. A frame that this channel
// rejects for a request before any handler saw it, such as a message over the
// negotiated size, reaches Response when the request has one. Otherwise it
// reaches StreamRejected, never Stream: the worker sent no error, so a consumer
// must not read the rejection as the worker's answer. A tunnel dial, for one,
// reads a stream error frame before `opened` as a refusal that left no conn on
// the worker, and a rejection as a failure after which the worker may still
// hold one. So a request with Stream and no Response must set StreamRejected,
// and StreamRejected needs Stream. SendRPCNoWait refuses anything else. Stream
// and StreamRejected run in arrival order on the request's one dispatcher
// goroutine.
type RPCHandlers struct {
	Response       chan<- *leapmuxv1.InnerRpcResponse
	Stream         func(*leapmuxv1.InnerStreamMessage)
	StreamRejected func(error)
	// StreamClosed runs on the stream's dispatcher goroutine after the channel
	// closes and every already-queued Stream/StreamRejected delivery has run.
	// Explicit UnregisterStream stops the dispatcher without calling StreamClosed.
	StreamClosed func(error)
}

// streamDelivery is one entry of a stream handler's queue: a frame that the
// worker sent, or the error of a frame that the channel rejected. Only
// streamCallback.deliver and streamCallback.reject build one, and each sets
// exactly one field.
type streamDelivery struct {
	message  *leapmuxv1.InnerStreamMessage
	rejected error
}

type streamCallback struct {
	onMessage  func(*leapmuxv1.InnerStreamMessage)
	onRejected func(error)
	onClosed   func(error)
	deliveries chan streamDelivery
	done       chan struct{}
	chClosed   chan struct{}
	// chDone is the owning channel's lifetime Done channel. enqueue selects on
	// it so that a channel-wide cancel (a peer write failure calling ch.cancel,
	// or Close) unblocks recvLoop even when a saturated stream consumer has
	// stalled the dispatcher -- otherwise recvLoop would wedge forever with the
	// channel reporting healthy, leaking the channel and its goroutines.
	chDone       <-chan struct{}
	closeErr     error
	stopOnce     sync.Once
	chClosedOnce sync.Once
}

func newStreamCallback(onMessage func(*leapmuxv1.InnerStreamMessage), onRejected func(error), chDone <-chan struct{}) *streamCallback {
	return newStreamCallbackWithClose(onMessage, onRejected, nil, chDone)
}

func newStreamCallbackWithClose(onMessage func(*leapmuxv1.InnerStreamMessage), onRejected func(error), onClosed func(error), chDone <-chan struct{}) *streamCallback {
	stream := &streamCallback{
		onMessage:  onMessage,
		onRejected: onRejected,
		onClosed:   onClosed,
		deliveries: make(chan streamDelivery, streamCallbackQueueSize),
		done:       make(chan struct{}),
		chClosed:   make(chan struct{}),
		chDone:     chDone,
	}
	go stream.run()
	return stream
}

func (s *streamCallback) deliverOne(delivery streamDelivery) {
	if delivery.rejected != nil {
		s.onRejected(delivery.rejected)
	} else {
		s.onMessage(delivery.message)
	}
}

func (s *streamCallback) run() {
	for {
		select {
		case delivery := <-s.deliveries:
			s.deliverOne(delivery)
		case <-s.done:
			return
		case <-s.chClosed:
			for {
				select {
				case <-s.done:
					return
				default:
				}
				select {
				case delivery := <-s.deliveries:
					s.deliverOne(delivery)
				default:
					if s.onClosed != nil {
						s.onClosed(s.closeErr)
					}
					return
				}
			}
		}
	}
}

// deliver queues a stream message for the callback's dispatcher goroutine.
func (s *streamCallback) deliver(message *leapmuxv1.InnerStreamMessage) {
	s.enqueue(streamDelivery{message: message})
}

// reject queues err, the error of a frame that the channel rejected for this
// stream, behind every frame already queued. A stream with no StreamRejected
// handler has a Response handler, which took the request's first rejection and
// so ended the request. A later rejection has no reader, and reject drops it.
func (s *streamCallback) reject(err error) {
	if s.onRejected == nil {
		return
	}
	s.enqueue(streamDelivery{rejected: err})
}

// enqueue blocks until delivery is queued, the callback is stopped, or the
// owning channel's lifetime ends, applying backpressure to recvLoop (and
// through it the WebSocket/TCP read loop) so a slow stream consumer never
// tears down the shared channel. Selecting on chDone ensures a channel-wide
// cancel still unblocks recvLoop when a saturated consumer has stalled the
// dispatcher, so a wedged stream cannot pin a "healthy" channel forever.
func (s *streamCallback) enqueue(delivery streamDelivery) {
	select {
	case s.deliveries <- delivery:
	case <-s.done:
	case <-s.chDone:
	}
}

func (s *streamCallback) stop() {
	s.stopOnce.Do(func() { close(s.done) })
}

func (s *streamCallback) closeChannel(err error) {
	s.chClosedOnce.Do(func() {
		s.closeErr = err
		close(s.chClosed)
	})
}

// OpenChannelOptions configures how OpenChannel connects to the Hub.
type OpenChannelOptions struct {
	// HTTPClient is the HTTP client for ConnectRPC calls (GetWorkerHandshakeParams, etc.).
	// When nil, a default client with 30s timeout is used.
	HTTPClient *http.Client

	// WebSocketHTTPClient is the HTTP/1.1 client used for WebSocket upgrade.
	// When nil, websocket.Dial uses the default transport.
	WebSocketHTTPClient *http.Client

	// LifetimeContext owns the established channel after the handshake. It is
	// required so a request-scoped operation context can never accidentally own
	// a cached or shared channel.
	LifetimeContext context.Context

	// BearerToken, when non-empty, is sent as "Authorization: Bearer
	// <token>" on every hub call (GetWorkerHandshakeParams, OpenChannel,
	// /ws/channel upgrade). Used by the leapmux control CLI and the
	// worker-side cross-worker client.
	//
	// Apply it with applyAuthTo rather than by hand: an open touches the Hub four
	// times and a fifth call that forgets the header would not fail loudly -- it
	// would authenticate as nobody and read as a permission bug at the Hub.
	BearerToken string

	// ExpectedUserID, when non-empty, is the identity the caller believes its
	// credential authenticates as. OpenChannel fails if the Hub authenticated the
	// open as anyone else.
	//
	// It is a CROSS-CHECK, not an assertion: the Hub's answer stays authoritative
	// and is never overridden by this value. What it catches is the caller and the
	// Hub silently disagreeing -- a pooled channel keyed by the identity the caller
	// ASKED for while the Hub authenticated the bearer as someone else would route
	// every later call on it as the wrong user, with nothing in the stack able to
	// notice. Callers that pool or key by identity (crossworker.Client) must set it,
	// as must any caller that resolves other state under its credential's identity
	// (remote.Client: the CLI resolves workspaces and workers under its creds'
	// user_id, so a hub that disagreed would have it resolving as X while running
	// channel RPCs as Y). It is left empty only when the caller genuinely has no
	// expectation — creds carrying no resolved user_id, where the cross-check is a
	// no-op by construction.
	ExpectedUserID string

	// KeyPin, when non-nil, verifies (and on first contact records) the
	// worker's public keys against a TOFU pin store. A mismatch aborts
	// the handshake — defends against a compromised hub substituting
	// keys.
	KeyPin KeyPinStore
}

// KeyPinStore captures the per-hub TOFU key-pinning behaviour the
// CLI / cross-worker callers need. Implementations are responsible for
// persistence (CLI: ~/.local/state/leapmux/control/<hub-host>/pins.json;
// worker: <state-dir>/cross-worker-pins.json).
type KeyPinStore interface {
	// Resolve checks the presented keys against the durable pin and
	// returns a commit function that publishes the result after the
	// channel proves the session (after Ping). On first contact the
	// commit records the pin. On a match the commit bumps LastUsedAt.
	// On a mismatch Resolve returns an error and OpenChannel aborts.
	//
	// Only a stateless immutable pin policy may return a nil commit.
	// A matching stateful resolve returns a revalidation callback even
	// inside a timestamp throttle.
	Resolve(ctx context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (commit func(context.Context) error, err error)
}

// OpenChannel opens a new E2EE channel to the specified worker via Hub.
// Authentication is handled via cookies in the HTTP client's cookie jar
// (default) or, when opts.BearerToken is set, via "Authorization:
// Bearer <token>" on every hub call.
// DefaultChannelOpenTimeout bounds a single OpenChannel: two ConnectRPC calls, the
// Noise handshake, the /ws/channel WebSocket dial, and the open-time Ping.
//
// It lives here, beside the call it bounds, because every caller needs the same
// bound for the same reason and none of them can see each other's copy: an open runs
// under a lifetime context with no deadline (crossworker.Client's, the desktop
// TunnelManager's epoch context) and the clients carry no http.Client.Timeout, so a
// hub that accepts the connection but stalls the upgrade would wedge the open -- and
// every caller pooled behind it -- indefinitely.
//
// OpenChannel does NOT apply this itself: it takes the caller's context, and callers
// legitimately tighten it. It is the default a caller wraps with, and the figure this
// file's own budget reasoning (see sessionVerifyTimeout) is written against -- that
// reasoning previously cited "crossworker's 30s channelOpenTimeout" from a package
// that could not see it, which is exactly the coupling-by-comment this replaces.
const DefaultChannelOpenTimeout = 30 * time.Second

// applyAuthTo adds this client's Hub credential through set, if it has one.
//
// It is the single home of "how this client authenticates to the Hub" because one
// open touches the Hub four times -- the handshake-params call, the open call, the
// /ws/channel upgrade, and the rollback close -- and each spelled the same
// `if bearer != "" { set Authorization }` by hand. A fifth call that omits it does
// not fail loudly at the call site; it authenticates as nobody and surfaces as a
// permission error from the Hub, at a layer that cannot tell the two apart.
//
// It takes a setter rather than a header so the one home covers both header
// shapes an open touches: the *connect.Header carrying Connect request metadata,
// and http.Header on the WebSocket upgrade.
//
// Nil-receiver-safe so callers need no guard: OpenChannel rejects a nil opts up
// front, and rollbackRegisteredChannel runs on a failure path where defensiveness
// is cheaper than a nil-check at each site.
func (o *OpenChannelOptions) applyAuthTo(set func(key, value string)) {
	if o == nil || o.BearerToken == "" {
		return
	}
	set("Authorization", "Bearer "+o.BearerToken)
}

// authedCtx returns ctx carrying Connect request metadata with this client's Hub
// credential applied. Deriving the CallInfo here rather than at each call is what
// keeps the fifth-call hazard the comment above describes impossible on the RPC
// paths.
func (o *OpenChannelOptions) authedCtx(ctx context.Context) context.Context {
	ctx, info := connect.NewClientContext(ctx)
	o.applyAuthTo(info.RequestHeader().Set)
	return ctx
}

func startInitiatorHandshake(workerID string, params *leapmuxv1.GetWorkerHandshakeParamsResponse) (*noiseutil.HandshakeState, []byte, error) {
	keys := params.GetKeys()
	return noiseutil.InitiatorHandshake1(workerID, params.GetEncryptionMode(), keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa())
}

func OpenChannel(ctx context.Context, hubURL, workerID string, opts *OpenChannelOptions) (*Channel, error) {
	if ctx == nil {
		return nil, errors.New("open channel: operation context is required")
	}
	if opts == nil || opts.LifetimeContext == nil {
		return nil, errors.New("open channel: lifetime context is required")
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	lifetimeCtx := opts.LifetimeContext
	if opts.HTTPClient != nil {
		httpClient = opts.HTTPClient
	}
	pinStore := opts.KeyPin
	channelClient := leapmuxv1connect.NewChannelServiceClient(connect.NewClient(connecthttp.NewTransport(httpClient, hubURL, connecthttp.WithReadMaxBytes(0))))

	// 1. Get Worker's public key and encryption mode in one round trip.
	paramsReq := &leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: workerID}
	paramsResp, err := channelClient.GetWorkerHandshakeParams(opts.authedCtx(ctx), paramsReq)
	if err != nil {
		return nil, fmt.Errorf("get worker handshake params: %w", err)
	}
	if _, err := noiseutil.ProtocolNameForMode(paramsResp.GetEncryptionMode()); err != nil {
		return nil, fmt.Errorf("get worker handshake params: %w", err)
	}
	// Refuse an absent, partial or wrongly sized key set before any pin
	// decision. On first contact the pin store records whatever it is handed,
	// so an incomplete set would become the pin that every later open is
	// compared against. Without a pin store, the handshake would fail later
	// with a cryptographic error that does not say what the hub sent.
	if err := workerkeys.Validate(paramsResp.GetKeys()); err != nil {
		return nil, fmt.Errorf("get worker handshake params: the hub announced an unusable key set: %w", err)
	}

	// TOFU key pinning — resolve the pin decision now, commit it after
	// Ping proves the session. On first contact the commit records the
	// pin. On a mismatch Resolve returns an error and we abort.
	//
	// The commit runs only after the encrypted Ping, so a handshake or
	// Ping failure records no pin. https://github.com/leapmux/leapmux/issues/661
	var pinCommit func(context.Context) error
	if pinStore != nil {
		keys := proto.Clone(paramsResp.GetKeys()).(*leapmuxv1.WorkerPublicKeys)
		commit, err := pinStore.Resolve(ctx, workerID, keys)
		if err != nil {
			return nil, fmt.Errorf("worker key pin: %w", err)
		}
		pinCommit = commit
	}

	// 2. Perform Noise_NK handshake (message 1).
	hs, msg1, err := startInitiatorHandshake(workerID, paramsResp)
	if err != nil {
		return nil, fmt.Errorf("handshake1: %w", err)
	}
	defer hs.Clear()

	// 3. Open channel via Hub.
	openReq := &leapmuxv1.OpenChannelRequest{
		WorkerId:         workerID,
		HandshakePayload: msg1,
		ChannelClass:     leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
	}
	openResp, err := channelClient.OpenChannel(opts.authedCtx(ctx), openReq)
	if err != nil {
		return nil, fmt.Errorf("open channel: %w", err)
	}
	channelID := openResp.GetChannelId()
	if channelID == "" {
		return nil, errors.New("open channel: hub returned an empty channel id")
	}
	rollback := true
	defer func() {
		if rollback {
			hs.Clear()
			rollbackRegisteredChannel(ctx, channelClient, opts, channelID)
		}
	}()
	// The Hub establishes channel identity and names it here; this end never
	// asserts a locally-known id, because a stale one (an account or impersonation
	// switch) must never be able to speak for the channel.
	userID := openResp.GetUserId()
	if userID == "" {
		return nil, errors.New("open channel: hub returned an empty authenticated user id")
	}
	// Cross-check it against what the caller expected, when the caller has an
	// expectation. Taking the Hub's answer and DISCARDING it -- which is what this
	// did before -- means a caller that pools or keys by identity can hold a channel
	// the Hub authenticated as someone else and never find out: every later call on
	// it silently runs as the wrong user. Comparing is not asserting; the Hub still
	// wins, the open just fails instead of proceeding on a disagreement.
	if opts.ExpectedUserID != "" && userID != opts.ExpectedUserID {
		return nil, fmt.Errorf(
			"open channel: hub authenticated this channel as %q, not the expected %q",
			userID, opts.ExpectedUserID)
	}

	// Adopt the negotiated payload budget. Clients do not configure this knob:
	// a missing or out-of-bounds announcement means the peer is too old or
	// misconfigured, and opening with a guessed default would silently disagree
	// with the worker's send/reassembly ceiling.
	maxMessageSize, err := channelwire.AdoptWireMaxMessageSize(openResp.GetMaxMessageSize())
	if err != nil {
		return nil, fmt.Errorf("open channel: hub returned %w", err)
	}
	maxReassembled := channelwire.MaxReassembledMessageSize(maxMessageSize)

	// 4. Complete handshake (message 2) in the state's own mode.
	session, err := hs.Finish(openResp.GetHandshakePayload())
	if err != nil {
		return nil, fmt.Errorf("handshake2: %w", err)
	}
	sessionNeedsZero := true
	defer func() {
		if sessionNeedsZero {
			session.Zero()
		}
	}()

	// 5. Connect to Hub's WebSocket relay.
	wsURL := channelwire.HTTPToWS(hubURL) + contracts.WSRouteChannel

	wsDialOpts := &websocket.DialOptions{
		Subprotocols: []string{contracts.WSSubprotocolChannelRelay},
		HTTPHeader:   http.Header{},
	}
	if opts.WebSocketHTTPClient != nil {
		wsDialOpts.HTTPClient = opts.WebSocketHTTPClient
	}
	opts.applyAuthTo(wsDialOpts.HTTPHeader.Set)
	wsConn, _, err := websocket.Dial(ctx, wsURL, wsDialOpts)
	if err != nil {
		return nil, fmt.Errorf("websocket dial: %w", err)
	}
	wsConn.SetReadLimit(channelwire.WSReadLimit)

	if err := checkOpenCanceled(ctx, lifetimeCtx); err != nil {
		_ = wsConn.CloseNow()
		return nil, err
	}
	chCtx, chCancel := context.WithCancel(lifetimeCtx)
	ch := &Channel{
		channelID:      channelID,
		userID:         userID,
		session:        session,
		ws:             wsConn,
		ctx:            chCtx,
		cancel:         chCancel,
		maxReassembled: maxReassembled,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
		closeFinished:  make(chan struct{}),
		closeDone:      make(chan struct{}),
		rekey: rekeyController{
			lastRekeyAt:    time.Now(),
			mode:           paramsResp.GetEncryptionMode(),
			workerMlkemPub: slices.Clone(paramsResp.GetKeys().GetMlkem()),
		},
	}

	// 6. Start receiving. The Hub already told both ends who the caller is (this
	// side reads it from OpenChannelResponse.user_id, the Worker from
	// ChannelOpenRequest.user_id), so there is no identity to claim over the channel --
	// and with no claim there is no reserved correlation id and no pre-recvLoop
	// pending[0] registration.
	go func() {
		ch.recvLoop()
		<-ch.closeFinished
		close(ch.closeDone)
	}()
	sessionNeedsZero = false
	defer func() {
		if rollback {
			ch.Close()
			<-ch.CloseDone()
		}
	}()
	go ch.rekeyIdleLoop()

	// 7. Prove the session works end to end before handing the channel out.
	//
	// The Noise_NK handshake only proves THIS side can encrypt to the worker's
	// static key; it proves nothing about the worker's session decrypting, or its
	// replies decrypting back here. Without a round trip now, a session broken in
	// either direction opens "successfully" and fails on the caller's first real
	// call -- and channels are POOLED (crossworker.Client, the desktop
	// TunnelManager), so the broken one is cached and handed to every later caller
	// until something evicts it. One Ping keeps the failure at the open, where it
	// is attributable and the caller re-resolves.
	//
	// Bounded by sessionVerifyTimeout rather than CallRPC's generic 30s: this runs
	// INSIDE the open, so its budget is the open's, not a normal RPC's. Callers whose
	// own context is unbounded (the `leapmux control` commands) would otherwise hang
	// for 30s on a wedged worker, and a caller's DefaultChannelOpenTimeout would be
	// consumed entirely by this one round trip. The claim exchange this replaced
	// bounded itself at 10s for the same reason.
	pingCtx, cancelPing := context.WithTimeout(ctx, sessionVerifyTimeout)
	defer cancelPing()
	if _, err := ch.CallRPC(pingCtx, leapmuxv1connect.WorkerSystemServicePingProcedure, nil); err != nil {
		if errors.Is(err, net.ErrClosed) && pingCtx.Err() == nil {
			// The WebSocket can close the connection before the reader
			// returns the peer's close frame. The failed write started
			// teardown. Join the reader before choosing the error to return.
			<-ch.CloseDone()
			if peerErr := ch.transportCloseErr(); websocket.CloseStatus(peerErr) != -1 {
				err = peerErr
			}
		}
		return nil, fmt.Errorf("verify channel session: %w", err)
	}

	// Pin publication is an independent outcome once Ping has proved the
	// session. A handshake or Ping failure records no pin.
	// https://github.com/leapmux/leapmux/issues/661
	if pinCommit != nil {
		if err := checkOpenCanceled(ctx, lifetimeCtx); err != nil {
			return nil, err
		}
		if ch.Closed() {
			if err := ch.transportCloseErr(); err != nil {
				return nil, fmt.Errorf("open channel: channel closed during pin commit: %w", err)
			}
			return nil, errors.New("open channel: channel closed during pin commit")
		}
		commitCtx, cancelCommit := ctxutil.WithLinkedCancel(ctx, ch.Context())
		commitErr := pinCommit(commitCtx)
		cancelCommit()
		// A commit failure (a removal or replacement of the pin during the
		// open, or a read/write failure) refuses the channel: the trust
		// decision is no longer valid. A committed pin survives concurrent
		// cancellation that prevents channel handout.
		// https://github.com/leapmux/leapmux/issues/661
		if commitErr != nil {
			return nil, fmt.Errorf("commit worker key pin: %w", commitErr)
		}
	}

	if err := checkOpenCanceled(ctx, lifetimeCtx); err != nil {
		return nil, err
	}
	if ch.Closed() {
		if err := ch.transportCloseErr(); err != nil {
			return nil, fmt.Errorf("open channel: channel closed before handout: %w", err)
		}
		return nil, errors.New("open channel: channel closed before handout")
	}

	logging.FromContext(ctx).Debug("tunnel E2EE channel opened", "channel_id", channelID, "worker_id", workerID)
	rollback = false
	return ch, nil
}

// checkOpenCanceled checks the operation and lifetime contexts in order.
func checkOpenCanceled(ctx, lifetimeCtx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return lifetimeCtx.Err()
}

func rollbackRegisteredChannel(parent context.Context, client leapmuxv1connect.ChannelServiceClient, opts *OpenChannelOptions, channelID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	req := &leapmuxv1.CloseChannelRequest{ChannelId: channelID}
	if _, err := client.CloseChannel(opts.authedCtx(ctx), req); err != nil {
		logging.FromContext(ctx).Warn("failed to roll back registered channel", "channel_id", channelID, "error", err)
	}
}

// Closed returns true if the channel is no longer usable -- either Close has
// run, OR its lifetime context has been cancelled. A shared-transport write
// failure calls ch.cancel() (see sendInnerContext) and only recvLoop's deferred
// Close later sets `closed`, so checking `closed` alone would briefly report a
// dead channel as live. A pooled/cached caller (crossworker.channelFor, the
// desktop TunnelManager) that reused it in that window would dial through a
// channel whose next SendRPCNoWait fails "channel closed" instead of
// re-resolving a fresh one -- exactly the self-heal this predicate gates.
func (ch *Channel) Closed() bool {
	return ch.closed.Load() || ch.ctx.Err() != nil
}

// TransportClosedError reports a peer or relay closure and retains its cause.
type TransportClosedError struct{ cause error }

func (e *TransportClosedError) Error() string { return e.cause.Error() }
func (e *TransportClosedError) Unwrap() error { return e.cause }

// Keep the first transport error unless a write observed a closed socket
// before the reader delivered the peer's WebSocket close reason.
func (ch *Channel) recordCloseErr(err error) {
	if err == nil {
		return
	}
	ch.closeErrMu.Lock()
	if ch.closeErr == nil || (errors.Is(ch.closeErr, net.ErrClosed) && websocket.CloseStatus(err) != -1) {
		ch.closeErr = &TransportClosedError{cause: err}
	}
	ch.closeErrMu.Unlock()
}

// transportCloseErr returns the recorded transport close error, if any.
func (ch *Channel) transportCloseErr() error {
	ch.closeErrMu.Lock()
	defer ch.closeErrMu.Unlock()
	return ch.closeErr
}

// ClosedErr returns the recorded transport close error when present, falling
// back to ch.ctx.Err(). Streaming callers use it after <-ch.Context().Done()
// to distinguish a transport drop (*TransportClosedError) from local closure.
func (ch *Channel) ClosedErr() error {
	if err := ch.transportCloseErr(); err != nil {
		return err
	}
	return ch.ctx.Err()
}

// Close closes the channel.
//
// It cancels ch.ctx and DROPS the pending map; it deliberately does not close each
// pending response channel. Closing them would be a send-on-closed-channel panic:
// recvLoop delivers into those channels without holding ch.mu across the send, so a
// close here races a delivery in flight. Dropping the map is what makes the send
// safe -- a delivery to a channel nobody will read is a buffered no-op.
//
// The contract that follows, and that EVERY waiter must honour: a pending response
// channel is never closed and never receives nil, so a bare `<-respCh` after Close
// blocks forever. Every wait MUST also select on ch.Context().Done(), which Close
// cancels. That is the only wake-up Close provides to pending calls. Duplicate
// calls return immediately. Use CloseDone to wait for transport release.
func (ch *Channel) Close() {
	if ch.closed.CompareAndSwap(false, true) {
		if ch.closeFinished != nil {
			defer close(ch.closeFinished)
		}
		ch.cancel()
		_ = ch.ws.CloseNow()

		ch.mu.Lock()
		streams := make([]*streamCallback, 0, len(ch.streamCbs))
		for _, stream := range ch.streamCbs {
			streams = append(streams, stream)
		}
		ch.pending = make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse)
		ch.streamCbs = make(map[uint64]*streamCallback)
		ch.reassembly = make(map[uint64]*channelwire.ChunkBuffer)
		ch.mu.Unlock()
		closeErr := ch.ClosedErr()
		for _, stream := range streams {
			stream.closeChannel(closeErr)
		}
	}
}

// CloseDone returns a channel that closes after the relay is released and
// close cleanup finishes. Context().Done() signals loss of usability earlier.
func (ch *Channel) CloseDone() <-chan struct{} {
	return ch.closeDone
}

// CallRPC sends a unary inner RPC and waits for the response. An error that
// the worker answers in-band comes back as a *channelwire.RPCError, so a caller
// reads the worker's code with errors.As instead of parsing the message.
//
// Worst-case latency is the in-band rekey RTT (up to sessionVerifyTimeout)
// plus the response wait below, because SendRPCNoWait may block on
// ensureRekeyed before the wait starts. CallRequest preserves an explicit
// caller deadline (including budgets longer than 30s, such as SSH bootstrap)
// and applies defaultCallRPCTimeout (30s) to ordinary calls with no deadline.
// The rekey Ack wait uses the channel lifetime and Ack timer.
func (ch *Channel) CallRPC(ctx context.Context, method string, payload []byte) (*leapmuxv1.InnerRpcResponse, error) {
	return ch.CallRequest(ctx, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload})
}

// CallRequest is CallRPC for a request that the caller built whole, such as a
// call that a Worker relays with the CallSource of the tab that made it.
func (ch *Channel) CallRequest(ctx context.Context, req *leapmuxv1.InnerRpcRequest) (*leapmuxv1.InnerRpcResponse, error) {
	if ctx == nil {
		return nil, errors.New("rpc operation context is required")
	}
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	reqID, err := ch.SendRequestNoWait(ctx, req, RPCHandlers{Response: respCh})
	if err != nil {
		return nil, err
	}
	// deliverResponse retires a pending registration on delivery; this defer
	// covers only the timeout/cancel path where no response arrived.
	defer func() {
		ch.UnregisterPending(reqID)
	}()
	return ch.waitForRPCResponse(ctx, respCh)
}

func (ch *Channel) waitForRPCResponse(ctx context.Context, respCh <-chan *leapmuxv1.InnerRpcResponse) (*leapmuxv1.InnerRpcResponse, error) {
	var fallbackCh <-chan time.Time
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		fallbackTimer := ch.callTimeoutClock().NewTimer(defaultCallRPCTimeout, callRequestTimeoutTag)
		defer fallbackTimer.Stop(callRequestTimeoutTag)
		fallbackCh = fallbackTimer.C
	}
	// The receiver never closes respCh. A peer can close the channel
	// immediately after sending a complete response.
	var resp *leapmuxv1.InnerRpcResponse
	select {
	case resp = <-respCh:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-fallbackCh:
		return nil, fmt.Errorf("rpc timeout: %w", context.DeadlineExceeded)
	case <-ch.ctx.Done():
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case resp = <-respCh:
		default:
			return nil, ch.ClosedErr()
		}
	}
	if err := channelwire.ErrorOf(resp.GetError()); err != nil {
		return nil, err
	}
	return resp, nil
}

// SendRPCNoWait sends an inner RPC after atomically installing all handlers.
func (ch *Channel) SendRPCNoWait(ctx context.Context, method string, payload []byte, handlers RPCHandlers) (uint64, error) {
	return ch.SendRequestNoWait(ctx, &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, handlers)
}

// SendRequestNoWait is SendRPCNoWait for a request that the caller built
// whole. It sends req as it is; the caller must not change it afterwards.
func (ch *Channel) SendRequestNoWait(ctx context.Context, req *leapmuxv1.InnerRpcRequest, handlers RPCHandlers) (uint64, error) {
	if req == nil {
		return 0, errors.New("rpc request is required")
	}
	if ctx == nil {
		return 0, errors.New("rpc operation context is required")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := ch.ctx.Err(); err != nil {
		return 0, fmt.Errorf("channel closed: %w", ch.ClosedErr())
	}
	// deliverResponse delivers with a non-blocking send so one slow caller can
	// never wedge the sole receive goroutine, which makes buffering the caller's
	// contract: an unbuffered channel would have its ONLY response dropped rather
	// than delivered. Enforce it here instead of leaving it to a doc comment, so a
	// future caller fails loudly at the call rather than silently losing a
	// response at delivery.
	if handlers.Response != nil && cap(handlers.Response) < 1 {
		return 0, errors.New("rpc response channel must be buffered (cap >= 1)")
	}
	// A rejection that reaches no handler would vanish, and the stream's consumer
	// would wait until its own context ends. Refuse such handlers here, where the
	// caller learns of it at once.
	if handlers.Stream != nil && handlers.Response == nil && handlers.StreamRejected == nil {
		return 0, errors.New("rpc stream handler with no response handler must set StreamRejected")
	}
	if handlers.Stream == nil && handlers.StreamRejected != nil {
		return 0, errors.New("rpc StreamRejected handler requires a Stream handler")
	}
	if handlers.Stream == nil && handlers.StreamClosed != nil {
		return 0, errors.New("rpc StreamClosed handler requires a Stream handler")
	}
	var stream *streamCallback
	if handlers.Stream != nil {
		stream = newStreamCallbackWithClose(handlers.Stream, handlers.StreamRejected, handlers.StreamClosed, ch.ctx.Done())
	}
	ch.mu.Lock()
	if ch.closed.Load() {
		ch.mu.Unlock()
		if stream != nil {
			stream.stop()
		}
		if closeErr := ch.transportCloseErr(); closeErr != nil {
			return 0, fmt.Errorf("channel closed: %w", closeErr)
		}
		return 0, netClosedError()
	}
	reqID := ch.allocateReqIDLocked()
	if handlers.Response != nil {
		ch.pending[reqID] = handlers.Response
	}
	if stream != nil {
		ch.streamCbs[reqID] = stream
	}
	ch.mu.Unlock()
	innerReq := &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Request{Request: req},
	}

	if err := ch.sendInnerContext(ctx, reqID, innerReq); err != nil {
		ch.unregisterRequest(reqID, true, true)
		return 0, err
	}
	return reqID, nil
}

// UnregisterPending removes a pending response channel.
func (ch *Channel) UnregisterPending(reqID uint64) {
	ch.unregisterRequest(reqID, true, false)
}

// UnregisterStream removes a stream callback.
func (ch *Channel) UnregisterStream(reqID uint64) {
	ch.unregisterRequest(reqID, false, true)
}

// SendStreamRequest puts a revision, an InnerStreamRequest that carries
// payload, on an already-open stream's correlation id. Unlike SendRPCNoWait it
// allocates no id: the frame is addressed to the stream that reqID identifies.
// An empty payload is a revision too.
func (ch *Channel) SendStreamRequest(ctx context.Context, reqID uint64, payload []byte) error {
	return ch.sendStreamAction(ctx, reqID, &leapmuxv1.InnerStreamRequest{
		Action: &leapmuxv1.InnerStreamRequest_Payload{Payload: payload},
	})
}

// CancelStream tells the worker to release the stream, then drops the local
// registrations. Replaces the bare UnregisterStream teardown, which left the
// worker's subscriber alive.
func (ch *Channel) CancelStream(ctx context.Context, reqID uint64) error {
	err := ch.sendStreamAction(ctx, reqID, &leapmuxv1.InnerStreamRequest{
		Action: &leapmuxv1.InnerStreamRequest_Cancel{Cancel: &leapmuxv1.StreamCancel{}},
	})
	ch.UnregisterStream(reqID)
	return err
}

// sendStreamAction sends request, a frame that selects one action, on the
// stream that reqID identifies.
func (ch *Channel) sendStreamAction(ctx context.Context, reqID uint64, request *leapmuxv1.InnerStreamRequest) error {
	if ctx == nil {
		return errors.New("rpc operation context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ch.ctx.Err(); err != nil {
		return fmt.Errorf("channel closed: %w", ch.ClosedErr())
	}
	inner := &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_StreamRequest{StreamRequest: request},
	}
	return ch.sendInnerContext(ctx, reqID, inner)
}

// allocateReqIDLocked returns the next outbound correlation id, skipping any id
// whose handler is still registered.
//
// The counter itself cannot wrap -- correlation_id is uint64, so at the ~640
// ids/sec a saturated tunnel burns (one per 32 KiB write, one per credit grant)
// exhausting it takes longer than the heat death of anything that matters. This
// skip is therefore not the wrap defence; the WIRE TYPE is (see channel.proto).
//
// What the skip still buys is an in-window guarantee: a live registration is never
// handed to a second request, so the invariant holds by construction rather than by
// arithmetic about counter ranges. 0 is skipped too: it is a legal id, but leaving
// it out keeps a zero-valued correlation id distinguishable from an allocated one.
//
// Terminates by pigeonhole: at most len(pending)+len(streamCbs)+1 values are
// skipped. Caller holds ch.mu.
func (ch *Channel) allocateReqIDLocked() uint64 {
	for {
		ch.nextReqID++
		if ch.nextReqID == 0 {
			continue
		}
		if !ch.hasHandlerLocked(ch.nextReqID) {
			return ch.nextReqID
		}
	}
}

// allocatedLocked reports whether this client ever allocated reqID, whether its
// request is still live or has retired.
//
// Every id comes from allocateReqIDLocked, which only increments nextReqID and
// skips 0, so the client allocated exactly the ids in [1, nextReqID]. This reads
// that range and keeps no record of its own. The counter never wraps in practice
// (see channel.proto's correlation_id), so the range stays exact. Caller holds
// ch.mu.
func (ch *Channel) allocatedLocked(reqID uint64) bool {
	return reqID != 0 && reqID <= ch.nextReqID
}

// hasHandlerLocked reports whether reqID still has a live response or stream
// handler -- i.e. whether an inbound message for it can still be delivered.
// Caller holds ch.mu.
func (ch *Channel) hasHandlerLocked(reqID uint64) bool {
	if _, ok := ch.pending[reqID]; ok {
		return true
	}
	_, ok := ch.streamCbs[reqID]
	return ok
}

func (ch *Channel) unregisterRequest(reqID uint64, pending, stream bool) {
	var callback *streamCallback
	ch.mu.Lock()
	if pending {
		delete(ch.pending, reqID)
	}
	if stream {
		callback = ch.streamCbs[reqID]
		delete(ch.streamCbs, reqID)
	}
	// Drop any partial reassembly once the request has no handler left to receive
	// it: the buffer exists only to feed this request, so outliving it would pin
	// its bytes (up to maxReassembled) and consume a slot of the
	// incomplete-chunked cap for the channel's whole life.
	if !ch.hasHandlerLocked(reqID) {
		ch.dropReassemblyLocked(reqID)
	}
	ch.mu.Unlock()
	if callback != nil {
		callback.stop()
	}
}

// Context returns the channel's context.
func (ch *Channel) Context() context.Context {
	return ch.ctx
}

// UserID returns the identity the Hub authenticated this channel's open as.
//
// This is what the channel actually IS, as opposed to what its opener asked for.
// A caller that pools or keys channels by identity should reconcile against this
// rather than its own request -- OpenChannel's ExpectedUserID does exactly that at
// open time, and this exposes the same fact afterwards.
func (ch *Channel) UserID() string {
	return ch.userID
}

func (ch *Channel) sendInnerContext(ctx context.Context, correlationID uint64, msg *leapmuxv1.InnerMessage) error {
	if ch.session == nil {
		// Unit tests construct partial Channels (send-gate / deadline only).
		return ch.sendInnerRaw(ctx, correlationID, msg)
	}
	// Start or join any rekey that age / soft-nonce policy requires, then send.
	// sendInnerRaw holds rekeyMu only per-frame (around each Encrypt callback),
	// so a rekey in flight does NOT block other outbound frames: they keep
	// encrypting under the current key while the Ack round-trips, and the
	// worker decrypts them via the grace-window previous key. rekeyMu still
	// serializes Encrypt against the swap that handleRekeyAck performs on
	// Ack, so no Encrypt observes a half-rotated CipherState.
	if err := ch.ensureRekeyed(ctx); err != nil {
		return err
	}
	return ch.sendInnerRaw(ctx, correlationID, msg)
}

// rekeyIdleLoop periodically checks age-based rekey for long-lived channels
// that may be idle (desktop tunnels) so keys still rotate without waiting for
// the next outbound send. The interval is the browser's IDLE_REKEY_INTERVAL_MS
// twin; both are generated from contracts/wire.json.
func (ch *Channel) rekeyIdleLoop() {
	ticker := time.NewTicker(contracts.IdleRekeyInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ch.ctx.Done():
			return
		case <-ticker.C:
			if err := ch.ensureRekeyed(ch.ctx); err != nil && ch.ctx.Err() == nil {
				logging.FromContext(ch.ctx).Warn("idle rekey failed", "channel_id", ch.channelID, "error", err)
			}
		}
	}
}

func (ch *Channel) sendInnerRaw(ctx context.Context, correlationID uint64, msg *leapmuxv1.InnerMessage) error {
	plaintext, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal inner message: %w", err)
	}
	if len(plaintext) > ch.maxReassembled {
		return fmt.Errorf("inner message too large: %d > %d", len(plaintext), ch.maxReassembled)
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ch.ctx.Err(); err != nil {
		return fmt.Errorf("channel closed: %w", ch.ClosedErr())
	}
	// Write under the channel's LIFETIME context, not the caller's ctx:
	// coder/websocket registers context.AfterFunc(ctx, c.close) for any
	// cancellable context passed to Write, so a per-RPC ctx would let one
	// caller's cancel tear down the shared E2EE transport. The caller's ctx
	// still gates ENTRY, inside the gate (see SendGate.Send).
	if err := ch.sendGate.Send(ctx, ch.ctx, correlationID, plaintext,
		func(chunk []byte, flags leapmuxv1.ChannelMessageFlags) error {
			if ch.ws == nil {
				// Partial Channels in unit tests have no websocket; the send
				// gate path is what we exercise, not the wire write.
				return nil
			}
			// Encrypt under rekeyMu so the CipherState key swap that
			// handleRekeyAck performs on Ack (recvLoop goroutine) cannot
			// observe a half-incremented nonce or rotate Send mid-Encrypt.
			// The lock is held only across Encrypt, not the network Write
			// below, so the SendGate's two-permit concurrency is preserved.
			//
			// Because the lock is per-chunk (not across the whole multi-chunk
			// message), an Ack can rotate Send BETWEEN chunks of one logical
			// RPC: the first chunks encrypt under key K (nonces a, a+1…) and
			// later chunks under K' (nonces 0, 1…). This is safe ONLY because
			// reassembly is per-correlation-id and each chunk decrypts
			// independently (the worker's grace-window prev key covers the
			// straddling chunks). Do not make chunk crypto stateful across
			// chunks of one message without re-establishing that here.
			ch.rekey.rekeyMu.Lock()
			frame, err := channelwire.SealChannelMessage(ch.session, ch.channelID, correlationID, flags, chunk)
			ch.rekey.rekeyMu.Unlock()
			if err != nil {
				return fmt.Errorf("encrypt inner message: %w", err)
			}
			writeCtx, cancelWrite := context.WithTimeout(ch.ctx, channelFrameWriteTimeout)
			defer cancelWrite()
			err = channelwire.WriteChannelMessage(writeCtx, ch.ws, frame)
			if err != nil && !ch.Closed() {
				ch.recordCloseErr(err)
			}
			return err
		}); err != nil {
		// An encrypt failure (nonce exhaustion) abandons this message BETWEEN
		// chunks and a write failure means the transport is broken: either way
		// the channel must be cancelled, or it keeps reporting healthy and every
		// pooled caller keeps handing out a dead channel. A gate abort is NOT
		// that -- it means this caller gave up before its frame was written, or
		// the channel is already cancelled -- so it must not take the channel
		// down with it.
		if !errors.Is(err, channelwire.ErrSendAborted) {
			ch.cancel()
		}
		if ctx.Err() == nil {
			if closeErr := ch.transportCloseErr(); closeErr != nil {
				return fmt.Errorf("channel closed: %w", closeErr)
			}
		}
		return err
	}
	return nil
}

// reassembleOutcome is what reassembleLocked decided about one inbound chunk,
// carried back to reassemble so every dispatch happens with ch.mu RELEASED.
//
// reassembleAction is what reassembleLocked tells reassemble to do with the
// chunk it was handed. Replacing the prior bag of optional fields (assembled /
// parts / ok / unknownID / tooLarge string) with a typed action makes the
// outcome read as the decision it is, and stops the dispatch in reassemble from
// reasoning its way out of a set of booleans and a string. Mirrors the worker's
// reassemblyAction in internal/worker/channel/chunker.go.
type reassembleAction int

const (
	// reassembleActBuffered: the chunk was buffered, or a poisoned id's chunk was
	// dropped. reassemble moves on to the next frame.
	reassembleActBuffered reassembleAction = iota
	// reassembleActDropRetiredID: a first chunk arrived for a correlation id that
	// this client allocated and has since retired: the late reply to a CallRPC
	// that timed out, or tunnel data that was in flight when CancelStream released
	// the stream. That is expected traffic, so reassemble logs it at debug level
	// and drops the chunk. A duplicate chunked reply to a request that already
	// completed lands here too, because nothing records why an id retired.
	reassembleActDropRetiredID
	// reassembleActDropUnknownID: a first chunk arrived for a correlation id that
	// this client never allocated, which is a protocol violation. reassemble logs
	// a warning and drops the chunk.
	reassembleActDropUnknownID
	// reassembleActTooLarge: the message breached the size cap or the in-flight
	// cap. reassemble delivers the error to the offending request only.
	reassembleActTooLarge
	// reassembleActDeliver: a complete message is ready to dispatch. Exactly one
	// of assembled (a message that was never chunked, returned as-is) or parts (a
	// chunked message's pieces in order, for reassemble to JOIN outside the lock)
	// is set; the join copies up to the channel's maxReassembled ceiling, and every
	// RPC, stream and tunnel on this channel contends for ch.mu.
	reassembleActDeliver
)

// reassembleOutcome carries reassembleAction plus the payload reassemble needs to
// act on a Deliver or TooLarge decision.
type reassembleOutcome struct {
	action reassembleAction
	// assembled is the complete message when it was never chunked (Deliver only).
	assembled []byte
	// buf carries a chunked message's accumulating buffer for reassemble to JOIN
	// outside the lock (Deliver only). The pointer survives the buffer-map delete
	// reassembleLocked issues before returning, so buf.Join() reads the same slices
	// AppendChunk filled without holding the reassembly lock through the join. nil
	// for an unchunked delivery.
	buf *channelwire.ChunkBuffer
	// tooLargeMessage is the error a TooLarge outcome must deliver to its request.
	tooLargeMessage string
}

// reassembleLocked folds one inbound chunk into the message it belongs to and
// reports what should happen next. It owns ch.mu for its whole body (defer
// Unlock) and performs NO dispatch, because deliverTooLarge/deliverRPCError run
// handler code and must not be called under the lock: hand-unlocking at each of
// the seven exits was the only reason those exits existed separately, and one
// missed unlock would deadlock recvLoop and every RPC, stream and tunnel
// multiplexed on the channel. Splitting the decision from the dispatch makes the
// discipline mechanical instead of a rule each new exit must remember.
func (ch *Channel) reassembleLocked(correlationID uint64, more bool, plaintext []byte) reassembleOutcome {
	ch.mu.Lock()
	defer ch.mu.Unlock()

	buf, buffering := ch.reassembly[correlationID]

	// An id already errored for breaching a limit: drop the rest of its message
	// without re-buffering a byte, and without erroring the request again.
	//
	// Deleting the buffer instead (as this once did) only works when the failure
	// also unregisters the request. It does not for a stream handler -- a tunnel
	// Conn's onStreamMessage latches its terminal error but never unregisters -- so
	// hasHandlerLocked stayed true, the next MORE chunk allocated a fresh buffer,
	// and the peer could drive re-accumulation to the channel's maxReassembled
	// ceiling indefinitely, burning allocate-and-discard cycles on the channel's
	// sole receive goroutine and stalling every other RPC, stream and tunnel
	// multiplexed on it. The entry is cheap (its parts are released by poison, and
	// it holds no cap slot) and unregisterRequest reaps it.
	if buffering && buf.Poisoned {
		if !more {
			ch.dropReassemblyLocked(correlationID)
		}
		return reassembleOutcome{action: reassembleActBuffered}
	}

	// Every new inbound message needs a consumer, regardless of its chunk flags.
	// Otherwise a late final chunk would reach the decoder without its prefix.
	// Rekey replies use their own registration, rather than the RPC handler maps.
	// Both rekey fields are guarded by ch.mu; taking rekeyMu here would invert
	// the rekeyMu -> ch.mu order used when a rekey starts.
	inFlightRekey := len(ch.rekey.rekeyWaiters) > 0 && ch.rekey.rekeyReqID == correlationID
	if !buffering && !ch.hasHandlerLocked(correlationID) && !inFlightRekey {
		if ch.allocatedLocked(correlationID) {
			return reassembleOutcome{action: reassembleActDropRetiredID}
		}
		return reassembleOutcome{action: reassembleActDropUnknownID}
	}

	if more {
		if !buffering {
			if ch.liveReassemblyLocked() >= contracts.DefaultMaxIncompleteChunked {
				// Tombstone the rejected id BEFORE erroring it, exactly as the oversize
				// path below does. Erroring without one left chunks 2..N of the message
				// unrecognised: each re-entered this branch and errored the request
				// again (a stream handler latches its error without unregistering, so it
				// never stops arriving), storming the channel's sole receive goroutine
				// and stalling every unrelated RPC ack on it -- including the tunnel
				// send-window releases that unrelated writes are parked on.
				ch.poisonReassemblyLocked(correlationID)
				return reassembleOutcome{action: reassembleActTooLarge, tooLargeMessage: "too many incomplete chunked messages"}
			}
			buf = ch.startReassemblyLocked(correlationID)
		}
		total, breached := buf.AppendChunk(plaintext, ch.maxReassembled)
		if breached {
			ch.poisonReassemblyLocked(correlationID)
			return reassembleOutcome{action: reassembleActTooLarge, tooLargeMessage: fmt.Sprintf(
				"chunked message too large: %d bytes exceeds %d byte limit", total, ch.maxReassembled)}
		}
		return reassembleOutcome{action: reassembleActBuffered}
	}

	// Final chunk, or a message that was never chunked at all.
	if !buffering {
		if len(plaintext) > ch.maxReassembled {
			return reassembleOutcome{action: reassembleActTooLarge, tooLargeMessage: fmt.Sprintf(
				"message too large: %d bytes exceeds %d byte limit", len(plaintext), ch.maxReassembled)}
		}
		return reassembleOutcome{action: reassembleActDeliver, assembled: plaintext}
	}

	_, breached := buf.AppendChunk(plaintext, ch.maxReassembled)
	// buf leaves the buffer map here, but the *ChunkBuffer pointer is carried in
	// the outcome so reassemble can join it outside the lock -- the slices
	// AppendChunk filled are still live on the heap, and nothing else still reads
	// buf (its map entry is gone).
	ch.dropReassemblyLocked(correlationID)
	if breached {
		return reassembleOutcome{action: reassembleActTooLarge, tooLargeMessage: fmt.Sprintf(
			"chunked message too large: exceeds %d byte limit", ch.maxReassembled)}
	}
	return reassembleOutcome{action: reassembleActDeliver, buf: buf}
}

// reassemble folds one inbound chunk into the message it belongs to.
//
// Returns (payload, true) when a complete message is ready to dispatch, and
// (nil, false) when the chunk was buffered, dropped, or errored to its own request
// -- in which case recvLoop simply moves on to the next frame.
//
// A cap/oversize violation errors ONLY the offending request (via deliverRPCError)
// rather than tearing down the shared channel, mirroring the worker's per-request
// sendError: otherwise one oversized message would abort every unrelated in-flight
// RPC, stream, and tunnel sharing this transport. Each violation is errored ONCE:
// reassembleLocked tombstones the id, so the message's remaining chunks are
// dropped silently.
//
// It is separate from recvLoop because it is a state machine with its own locking
// discipline, and burying that inside the transport read loop made both harder to
// follow than either is alone. This half runs entirely with ch.mu released: it
// dispatches into handler code and joins multi-megabyte messages, neither of which
// may happen under the channel's lock.
func (ch *Channel) reassemble(correlationID uint64, flags leapmuxv1.ChannelMessageFlags, plaintext []byte) ([]byte, bool) {
	// An out-of-spec flags value (e.g. MORE|CLOSE combined) is a protocol
	// violation dropped here rather than misread as a final chunk, which
	// would hand a truncated assembly to proto.Unmarshal (see
	// channelwire.ChunkContinuation). The frame was already decrypted by
	// recvLoop, so dropping it does not desync the session.
	more, validFlags := channelwire.ChunkContinuation(flags)
	if !validFlags {
		logging.FromContext(ch.ctx).Warn("tunnel channel dropped message with out-of-spec flags",
			"channel_id", ch.channelID, "correlation_id", correlationID, "flags", flags)
		return nil, false
	}
	out := ch.reassembleLocked(correlationID, more, plaintext)

	switch out.action {
	case reassembleActBuffered:
		return nil, false
	case reassembleActDropRetiredID:
		logging.FromContext(ch.ctx).Debug("tunnel channel dropped a late chunk for a retired correlation id",
			"channel_id", ch.channelID, "correlation_id", correlationID)
		return nil, false
	case reassembleActDropUnknownID:
		logging.FromContext(ch.ctx).Warn("tunnel channel dropped a chunk for a correlation id that it never allocated",
			"channel_id", ch.channelID, "correlation_id", correlationID)
		return nil, false
	case reassembleActTooLarge:
		ch.deliverTooLarge(correlationID, out.tooLargeMessage)
		return nil, false
	case reassembleActDeliver:
		if out.buf == nil {
			return out.assembled, true
		}
		return out.buf.Join(), true
	}
	return nil, false
}

// recvLoop reads messages from the WebSocket and dispatches them.
func (ch *Channel) recvLoop() {
	defer ch.Close()
	// Serialize destruction with senders that have already acquired a frame
	// permit. The cipher rejects any operation that reaches it after this.
	defer func() {
		if ch.session != nil {
			ch.rekey.rekeyMu.Lock()
			ch.session.Zero()
			ch.rekey.rekeyMu.Unlock()
		}
	}()

	for {
		chMsg, err := channelwire.ReadChannelMessage(ch.ctx, ch.ws)
		if err != nil {
			closing := ch.closed.Load() || ch.ctx.Err() != nil
			// A failed write can cancel the channel while the reader is
			// handling a close frame. Keep that frame's error.
			if !closing || websocket.CloseStatus(err) != -1 {
				ch.recordCloseErr(err)
			}
			if !closing {
				logging.FromContext(ch.ctx).Error("tunnel channel recv error", "channel_id", ch.channelID, "error", err)
			}
			return
		}

		if chMsg.GetChannelId() != ch.channelID {
			logging.FromContext(ch.ctx).Error("tunnel frame belongs to a different channel",
				"channel_id", ch.channelID, "received_channel_id", chMsg.GetChannelId())
			return
		}
		if channelwire.IsCloseNotification(chMsg) {
			ch.recordCloseErr(errors.New("worker channel closed"))
			logging.FromContext(ch.ctx).Debug("tunnel channel received close frame", "channel_id", ch.channelID)
			return
		}
		correlationID, plaintext, decErr := channelwire.OpenChannelMessage(ch.session, chMsg)
		if decErr != nil {
			logging.FromContext(ch.ctx).Error("tunnel channel decrypt error", "channel_id", ch.channelID, "error", decErr)
			return
		}

		assembled, complete := ch.reassemble(correlationID, chMsg.GetFlags(), plaintext)
		if !complete {
			continue
		}
		plaintext = assembled

		var inner leapmuxv1.InnerMessage
		if err := proto.Unmarshal(plaintext, &inner); err != nil {
			logging.FromContext(ch.ctx).Error("tunnel channel unmarshal error", "channel_id", ch.channelID, "error", err)
			continue
		}

		switch kind := inner.GetKind().(type) {
		case *leapmuxv1.InnerMessage_Response:
			ch.routeResponse(correlationID, kind.Response)

		case *leapmuxv1.InnerMessage_Stream:
			ch.deliverStream(correlationID, kind.Stream)

		case *leapmuxv1.InnerMessage_RekeyAck:
			ch.handleRekeyAck(correlationID, kind.RekeyAck)

		case *leapmuxv1.InnerMessage_RekeyReject:
			retryAfter := time.Duration(kind.RekeyReject.GetRetryAfterMs()) * time.Millisecond
			ch.handleRekeyReject(correlationID, retryAfter)

		case *leapmuxv1.InnerMessage_RekeyRequest:
			// Clients initiate; workers never send Request to us.
			logging.FromContext(ch.ctx).Warn("tunnel channel ignored unexpected rekey request",
				"channel_id", ch.channelID, "correlation_id", correlationID)
		}
	}
}

func netClosedError() error {
	return fmt.Errorf("channel closed: %w", net.ErrClosed)
}

// errCodeResourceExhausted mirrors gRPC's RESOURCE_EXHAUSTED (8), which the
// worker uses for the same chunked-size/cap conditions. Inlined as a constant
// rather than importing grpc/codes because the channel client otherwise has no
// gRPC dependency.
const errCodeResourceExhausted int32 = 8

// deliverResponse routes resp to correlationID's pending response handler and
// reports whether one was registered. A pending handler is ONE-SHOT: delivery
// takes and deletes the registration under ch.mu (and drops any orphaned
// partial reassembly, matching unregisterRequest), so a second response for the
// same id finds no entry and is dropped by the !ok path -- the prior
// "duplicate response" non-blocking-send rationale is gone. The non-blocking
// send remains only as a defence against a saturated shared ack channel (see
// Conn.acks); for a correct one-shot handler it always finds room.
func (ch *Channel) deliverResponse(correlationID uint64, resp *leapmuxv1.InnerRpcResponse) bool {
	ch.mu.Lock()
	respCh, ok := ch.pending[correlationID]
	if ok {
		// A pending response handler is ONE-SHOT, so its response is what
		// retires it. Consuming the registration here makes that true by
		// construction instead of depending on every caller remembering
		// UnregisterPending -- which is what lets a tunnel Conn register ONE
		// shared ack channel for all of its in-flight frames without a reqID to
		// unregister by, and what stops a closed conn's outstanding entries
		// lingering in this map for the channel's life.
		delete(ch.pending, correlationID)
		if !ch.hasHandlerLocked(correlationID) {
			ch.dropReassemblyLocked(correlationID)
		}
	}
	ch.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case respCh <- resp:
	default:
		// Unreachable for a correct handler: a one-shot registration is
		// consumed above, and the tunnel's shared ack channel is sized so it
		// cannot fill (see Conn.acks). Logged as the anomaly it would be.
		logging.FromContext(ch.ctx).Warn("tunnel channel dropped response for correlation id: handler buffer full",
			"channel_id", ch.channelID, "correlation_id", correlationID)
	}
	return true
}

// deliverStream queues msg for correlationID's stream handler and reports
// whether one was registered. A message for an id with no stream handler is
// dropped.
func (ch *Channel) deliverStream(correlationID uint64, msg *leapmuxv1.InnerStreamMessage) bool {
	stream, ok := ch.streamCallbackFor(correlationID)
	if ok {
		stream.deliver(msg)
	}
	return ok
}

// rejectStream queues err, the error of a frame that this channel rejected,
// for correlationID's stream handler and reports whether one was registered.
func (ch *Channel) rejectStream(correlationID uint64, err error) bool {
	stream, ok := ch.streamCallbackFor(correlationID)
	if ok {
		stream.reject(err)
	}
	return ok
}

func (ch *Channel) streamCallbackFor(correlationID uint64) (*streamCallback, bool) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	stream, ok := ch.streamCbs[correlationID]
	return stream, ok
}

// routeResponse delivers an InnerRpcResponse that arrived on correlationID.
//
// The pending response handler receives it when the request has one. A request
// that has only a stream handler receives an ERROR response as a stream error
// frame instead, as the browser's channelRpc.ts routes it. A server-streaming
// call registers only a stream handler (OpenTunnelConn does), and a worker can
// still refuse it with a unary error, such as for a method that it cannot
// dispatch. Dropping that error would leave the caller waiting until its own
// context ends. A NON-error response on such an id carries nothing that a
// stream handler can read, so it is dropped.
func (ch *Channel) routeResponse(correlationID uint64, resp *leapmuxv1.InnerRpcResponse) {
	if ch.deliverResponse(correlationID, resp) {
		return
	}
	if rpcErr := resp.GetError(); rpcErr != nil {
		ch.deliverStream(correlationID, channelwire.NewStreamErrorWithDetails(
			rpcErr.GetCode(), rpcErr.GetMessage(), rpcErr.GetDomain(), rpcErr.GetReason(),
		))
	}
}

// deliverTooLarge logs a rejected oversized/over-cap frame and fails only its
// own request via deliverRPCError, mirroring the worker's per-request sendError,
// so one bad frame never tears down the shared channel.
func (ch *Channel) deliverTooLarge(correlationID uint64, message string) {
	logging.FromContext(ch.ctx).Warn("tunnel channel rejected the frame and failed the request",
		"channel_id", ch.channelID, "correlation_id", correlationID, "reason", message)
	ch.deliverRPCError(correlationID, errCodeResourceExhausted, message)
}

// deliverRPCError fails a single request with an error that this channel
// produced, so a malformed or oversized message aborts only its own RPC
// instead of the shared E2EE channel (which would abort every unrelated
// in-flight RPC, stream, and tunnel on it). The pending response handler gets
// the error as an error response when the request has one, so CallRPC returns
// it as a *channelwire.RPCError. A stream handler gets it through
// StreamRejected instead, as a *channelwire.RPCError and NOT as a stream error
// frame: the worker refused nothing, and a frame would make the rejection
// indistinguishable from a refusal that the worker sent. A tunnel Conn
// registers only a stream handler, so its dial or its Conn.Read gets the error
// rather than blocking until the whole channel dies. Mirrors the worker-side
// per-request sendError.
func (ch *Channel) deliverRPCError(correlationID uint64, code int32, message string) {
	if ch.deliverResponse(correlationID, channelwire.NewErrorResponse(code, message)) {
		return
	}
	ch.rejectStream(correlationID, &channelwire.RPCError{Code: code, Message: message})
}
