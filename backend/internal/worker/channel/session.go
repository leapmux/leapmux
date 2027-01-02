// Package channel manages encrypted E2EE channels on the Worker side.
// It handles Noise_NK handshakes, session encryption/decryption,
// and inner RPC message dispatch.
package channel

import (
	"context"
	"crypto/mlkem"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// ErrMessageRejected marks a send that the channel refused on the
// message's own terms -- it was unmarshalable or over the size cap --
// rather than because the transport failed. The channel stays healthy
// and later sends on it can still succeed.
//
// It exists so fan-out callers can tell the two apart. Retiring a
// subscriber on one of these would silently deafen a live client: no
// transport error follows, so nothing trips the frontend's reconnect and
// the subscription is never re-established.
var ErrMessageRejected = errors.New("channel rejected the message")

// ErrTransportGone is ErrMessageRejected's opposite, and SendFunc's contract for
// the case where there is no connection left to send on: the Hub stream is down,
// so no message will succeed until it comes back.
//
// It lives here rather than in the hub client because SendFunc is the interface
// the client implements, and because the classification is only useful to the
// layers above it -- see sendFailureLevel, which stops a disconnect from
// producing one warning per stream that was open when it happened.
var ErrTransportGone = errors.New("channel transport is not connected")

// SendFunc sends a ConnectRequest (containing ChannelMessage) to the Hub.
// It returns ErrTransportGone when no Connect stream is active.
type SendFunc func(msg *leapmuxv1.ConnectRequest) error

// TrySendFunc enqueues a ConnectRequest if the connection writer's budget
// allows, without blocking. Used from the shared Connect receive goroutine.
type TrySendFunc func(msg *leapmuxv1.ConnectRequest) bool

// errorSendQueueSize bounds a sender's error-send queue. Sized for a burst of
// protocol-violation responses; a peer that overflows it is already
// misbehaving, and a dropped error response costs it nothing its own refusal
// to drain was not already costing (see queueError).
const errorSendQueueSize = 16

// errorSend is one queued error response from the receive loop (see
// channelSender.errorSends).
type errorSend struct {
	method    string
	requestID uint64
	code      int32
	message   string
	// stream sends the error as a stream error frame that ends the stream,
	// for a correlation id that the client holds as a stream. Otherwise the
	// error is a unary InnerRpcResponse.
	stream    bool
	afterSend func(error)
}

// channelSession tracks an active encrypted channel.
type channelSession struct {
	encryptionMode leapmuxv1.EncryptionMode
	ChannelID      string
	ChannelClass   leapmuxv1.ChannelClass
	UserID         userid.UserID
	// Scopes is what the credential that opened this channel was GRANTED, as
	// the Hub announced it at the handshake. It is fixed for the life of the
	// session: the Hub cannot renegotiate a channel it cannot read, so a
	// narrowing of the grant CLOSES the channel instead (see
	// auth.BearerRotated).
	Scopes authscope.ScopeSet
	// RelayWorkerID is the sibling Worker that opened this channel to relay
	// the calls of its tabs, as the Hub announced it at the handshake; empty
	// for every other channel. Like Scopes it is fixed for the life of the
	// session, and it is the only reason a request may state a CallSource.
	RelayWorkerID string
	Session       *noiseutil.Session
	sender        *channelSender // shared sender for this channel (protects Encrypt+Send)
	// ctx is the session-scoped context handed to every inner-RPC
	// handler dispatched on this channel. cancel fires on HandleClose
	// (and CloseAll) so handlers that pass ctx to subprocesses /
	// `exec.CommandContext` see the cancellation as soon as the
	// channel goes away — no waiting for a 30s read timeout to bite.
	ctx      context.Context
	cancel   context.CancelFunc
	lifetime *ChannelLifetime
	// stopSends ends sender.lifetime, a child of ctx. close calls it before it
	// does anything else, so the session sends nothing once its close begins.
	stopSends  context.CancelFunc
	reassembly *reassembler // per-channel chunk-reassembly state machine (see chunker.go)
	// lastRekeyAt is the handshake time until the first successful in-band
	// rekey, then the time of the latest accepted rekey. Captured via
	// time.Now(); Go embeds a monotonic reading so MinRekeyInterval checks
	// via Before/Sub are immune to NTP wall-clock steps within the process.
	lastRekeyAt time.Time
	now         func() time.Time
	// rekeyDecapsulationKey is set only on post-quantum channels.
	rekeyDecapsulationKey *mlkem.DecapsulationKey1024
	// streams maps live server-stream correlation ids to their controllers so
	// client->worker InnerStreamRequest frames can revise or cancel a
	// subscription without tearing the channel down.
	streams streamRegistry
}

// close ends a session that its caller already removed from Manager.sessions.
// The caller must not hold the manager's lock, so a handler's cleanup can take
// the lock again. The order of the steps matters:
//
//  1. stopSends ends the sender's lifetime, so the session sends nothing more.
//     The Hub forgets a channel before it tells the Worker to close it, so a
//     frame sent after this point reaches a Hub that cannot route the frame.
//     A stream that ends with a final frame, such as the End frame of
//     WatchEvents, would otherwise send that frame on every close.
//  2. releaseAll calls the OnCancel of each stream controller while ctx is
//     still live. A handler that saw ctx end first could release its stream,
//     and its controller would then never see OnCancel.
//  3. cancel ends ctx, which every handler of this channel holds, so a handler
//     that waits on a subprocess unwinds at once.
//  4. Zero destroys both ciphers. Later operations through a captured
//     session fail even when their caller already entered the send gate.
func (sess *channelSession) close() {
	sess.stopSends()
	sess.streams.releaseAll()
	sess.cancel()
	sess.Session.Zero()
}

// CloseCallback is called when a channel is closed, allowing cleanup
// of associated resources (e.g. removing watchers).
type CloseCallback func(channelID string)

type pendingOpen struct {
	generation uint64
	class      leapmuxv1.ChannelClass
}

// Manager manages encrypted channel sessions on the Worker side.
type Manager struct {
	mu                   sync.RWMutex
	sessions             map[string]*channelSession // channelID -> session
	pendingOpens         map[string]pendingOpen     // channelID -> reserved attempt + class
	nextOpenAttempt      uint64
	workerID             string
	compositeKey         *noiseutil.CompositeKeypair // Worker's composite keypair.
	encryptionMode       leapmuxv1.EncryptionMode    // Encryption mode
	sendFn               SendFunc                    // Function to send control messages to Hub
	trySendFn            TrySendFunc                 // Non-blocking control send for the receive goroutine
	mediaSendFn          SendFunc                    // Function to send media messages to Hub (/ws/worker-media)
	mediaTrySendFn       TrySendFunc                 // Non-blocking media send for the receive goroutine
	mediaConnected       bool                        // True while /ws/worker-media is attached and ready
	dispatcher           *Dispatcher                 // Inner RPC dispatcher
	closeCallback        CloseCallback               // Called when a channel is closed
	maxMessageSize       int                         // configured application payload budget (0 resolved to MaxMessageSize)
	maxIncompleteChunked int                         // maximum in-flight chunked sequences per channel
	// reassembledOverride, when > 0, forces the per-session reassembled
	// ceiling (test harness only). Production always derives
	// MaxReassembledMessageSize(effectivePayload).
	reassembledOverride int
	// onNegotiatedMaxMessageSize, when set, is called after a successful
	// open with the channel id and effective payload budget (min(hub,
	// worker)). Bootstrap wires agent.ObserveNegotiatedMaxMessageSize so
	// agent stdout scanners adopt the Hub↔Worker negotiated ceiling.
	onNegotiatedMaxMessageSize func(channelID string, effectiveMax int)
	// onReleasedMaxMessageSize, when set, is called from HandleClose so
	// producers can drop that channel's open ref and recompute.
	onReleasedMaxMessageSize func(channelID string)
	// onReleasedAllMaxMessageSizes, when set, is called from CloseAll to
	// clear every open-channel ref in one shot.
	onReleasedAllMaxMessageSizes func()
	responderHandshake           func(*noiseutil.CompositeKeypair, string, leapmuxv1.EncryptionMode, []byte) ([]byte, *noiseutil.Session, error)
	now                          func() time.Time // defaults to time.Now; overridden in tests for deterministic rekey checks
	// refuseRelays is guarded by mu. SetRefuseRelays changes it, also while
	// channels are open.
	refuseRelays bool
}

// OpenAttempt is one reserved channel id. Its opaque generation prevents a
// canceled attempt from publishing over a close, disconnect, or successor.
type OpenAttempt struct {
	channelID  string
	generation uint64
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// NewManager creates a new channel Manager.
// Pass 0 for maxMessageSize / maxIncompleteChunked to use the defaults.
//
// The close callback is wired separately via SetOnChannelClose rather
// than taken here, because its only real implementation reaches into the
// worker service -- which cannot be constructed until this Manager
// exists. Taking it as a constructor argument forced both entry points
// to declare a nil *service.Service, capture it in the callback, and
// assign it afterwards: safe only for as long as nothing closed a
// channel during bootstrap, and a nil dereference the day something did.
func NewManager(
	workerID string,
	compositeKey *noiseutil.CompositeKeypair,
	encryptionMode leapmuxv1.EncryptionMode,
	sendFn SendFunc,
	trySendFn TrySendFunc,
	maxMessageSize int,
	maxIncompleteChunked int,
) *Manager {
	maxMessageSize = channelwire.ResolveMaxMessageSize(maxMessageSize)
	if maxIncompleteChunked <= 0 {
		maxIncompleteChunked = contracts.DefaultMaxIncompleteChunked
	}
	return &Manager{
		sessions:             make(map[string]*channelSession),
		pendingOpens:         make(map[string]pendingOpen),
		workerID:             workerID,
		compositeKey:         compositeKey,
		encryptionMode:       encryptionMode,
		sendFn:               sendFn,
		trySendFn:            trySendFn,
		maxMessageSize:       maxMessageSize,
		maxIncompleteChunked: maxIncompleteChunked,
		responderHandshake:   noiseutil.ResponderHandshake,
	}
}

// SetMediaTransport wires the outbound send functions for CHANNEL_CLASS_MEDIA
// sessions (carried over /ws/worker-media).
func (m *Manager) SetMediaTransport(sendFn SendFunc, trySendFn TrySendFunc) {
	m.mu.Lock()
	m.mediaSendFn = sendFn
	m.mediaTrySendFn = trySendFn
	m.mu.Unlock()
}

// SetMediaConnected updates whether the Worker's /ws/worker-media stream is
// currently connected and ready to carry CHANNEL_CLASS_MEDIA channels.
func (m *Manager) SetMediaConnected(connected bool) {
	m.mu.Lock()
	m.mediaConnected = connected
	m.mu.Unlock()
}

// ReserveOpen claims channelID for a control channel before expensive handshake
// work starts.
func (m *Manager) ReserveOpen(channelID string) (OpenAttempt, bool) {
	return m.ReserveOpenWithClass(channelID, leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL)
}

// ReserveOpenWithClass claims channelID with its channel class before expensive
// handshake work starts, so CloseByClass can cancel in-flight opens of a single
// class without disturbing the other class.
func (m *Manager) ReserveOpenWithClass(channelID string, class leapmuxv1.ChannelClass) (OpenAttempt, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.sessions[channelID]; exists {
		return OpenAttempt{}, false
	}
	if _, exists := m.pendingOpens[channelID]; exists {
		return OpenAttempt{}, false
	}
	for {
		m.nextOpenAttempt++
		if m.nextOpenAttempt == 0 {
			continue
		}
		collision := false
		for _, pending := range m.pendingOpens {
			if pending.generation == m.nextOpenAttempt {
				collision = true
				break
			}
		}
		if !collision {
			break
		}
	}
	attempt := OpenAttempt{channelID: channelID, generation: m.nextOpenAttempt}
	m.pendingOpens[channelID] = pendingOpen{generation: attempt.generation, class: class}
	return attempt, true
}

// CancelOpen invalidates attempt without touching a successor with the same id.
func (m *Manager) CancelOpen(attempt OpenAttempt) {
	m.mu.Lock()
	if m.pendingOpens[attempt.channelID].generation == attempt.generation {
		delete(m.pendingOpens, attempt.channelID)
	}
	m.mu.Unlock()
}

// SetDispatcher sets the inner RPC dispatcher for handling decrypted requests.
func (m *Manager) SetDispatcher(d *Dispatcher) {
	m.dispatcher = d
}

// SetOnChannelClose registers an optional callback fired when a channel
// closes. WatchEvents subscriptions are NOT retired here — each stream's
// StreamController.OnCancel (via streams.releaseAll) owns that teardown.
// Call it after the service exists and before the Manager is reachable from
// the connect loop (SetChannelMgr); like SetDispatcher, it is a bootstrap
// write, not a runtime one.
func (m *Manager) SetOnChannelClose(cb CloseCallback) {
	m.closeCallback = cb
}

// SetOnNegotiatedMaxMessageSize registers a callback invoked with the
// channel id and effective application payload budget after each
// successful HandleOpen. Bootstrap wires producer clamps (agent stdout) here.
func (m *Manager) SetOnNegotiatedMaxMessageSize(cb func(channelID string, effectiveMax int)) {
	m.onNegotiatedMaxMessageSize = cb
}

// SetRefuseRelays sets whether the Worker refuses every channel that another
// Worker of the owner opens, and so every call of an agent or a terminal that
// runs there. It can change while the Worker runs. A refusal also ends the
// channels that the other Workers hold open, and no other channel: a stream, a
// tunnel, or a browser route on such a channel ends with it. The agents and the
// terminals of this Worker keep running, also those that such a channel started.
func (m *Manager) SetRefuseRelays(refuse bool) {
	var refused []*channelSession
	m.mu.Lock()
	m.refuseRelays = refuse
	for _, sess := range m.sessions {
		if m.refusesRelayLocked(sess.RelayWorkerID) {
			refused = append(refused, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range refused {
		slog.Info("ending channel: this worker accepts no more calls from other workers",
			"channel_id", sess.ChannelID, "relay_worker_id", sess.RelayWorkerID,
		)
		m.endSession(sess)
	}
}

// refusesRelayLocked reports whether the Worker refuses a channel that
// relayWorkerID opened; "" is a channel that no Worker opened. The caller holds
// m.mu.
//
// A Worker can relay to itself, when a process uses the delegation token of its
// own Worker. That process already reaches this Worker without a channel.
func (m *Manager) refusesRelayLocked(relayWorkerID string) bool {
	return m.refuseRelays && relayWorkerID != "" && relayWorkerID != m.workerID
}

// SetOnReleasedMaxMessageSize registers a callback invoked when a channel
// session is removed via HandleClose so producers can release that
// channel's negotiated budget.
func (m *Manager) SetOnReleasedMaxMessageSize(cb func(channelID string)) {
	m.onReleasedMaxMessageSize = cb
}

// SetOnReleasedAllMaxMessageSizes registers a callback invoked from
// CloseAll to clear every open-channel budget in one shot.
func (m *Manager) SetOnReleasedAllMaxMessageSizes(cb func()) {
	m.onReleasedAllMaxMessageSizes = cb
}

// Dispatcher returns the inner RPC dispatcher.
func (m *Manager) Dispatcher() *Dispatcher {
	return m.dispatcher
}

// rejectChannelReopen logs and builds the response for a channel id that an
// active session or a reserved attempt already owns.
func rejectChannelReopen(channelID string) *leapmuxv1.ChannelOpenResponse {
	slog.Warn("rejecting channel re-open: channel id already active",
		"channel_id", channelID,
	)
	return channelwire.NewChannelOpenError(
		channelID,
		"channel id already active",
		leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE,
	)
}

// rejectCanceledOpen builds the response for an open that lost its reservation. The
// Worker cancels a media open when the media stream disconnects (CloseByClass), so
// the response reports that cause. It holds even when a replacement stream is
// already connected.
func rejectCanceledOpen(req *leapmuxv1.ChannelOpenRequest, message string) *leapmuxv1.ChannelOpenResponse {
	code := leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE
	if req.GetChannelClass() == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		code = leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_MEDIA_UNAVAILABLE
	}
	return channelwire.NewChannelOpenError(req.GetChannelId(), message, code)
}

// rejectInvalidHubMaxMessageSize logs and builds the structured open reject
// for an unusable hub max_message_size (overflow or out of bounds).
func (m *Manager) rejectInvalidHubMaxMessageSize(channelID string, hubMax any, err error) *leapmuxv1.ChannelOpenResponse {
	slog.Warn("rejecting channel open: hub max_message_size invalid",
		"channel_id", channelID,
		"hub_max_message_size", hubMax,
		"error", err,
	)
	return channelwire.NewChannelOpenError(
		channelID,
		fmt.Sprintf("invalid hub max_message_size: %v", err),
		leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_INVALID_MAX_MESSAGE_SIZE,
	)
}

// rejectRelay logs and builds the response for a channel of another Worker that
// SetRefuseRelays refuses.
func rejectRelay(req *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
	slog.Info("rejecting channel open: this worker accepts no calls from other workers",
		"channel_id", req.GetChannelId(), "relay_worker_id", req.GetRelayWorkerId(),
	)
	return channelwire.NewChannelOpenError(
		req.GetChannelId(),
		"this Worker accepts no calls from the agents and terminals of your other Workers (accept_worker_calls is off)",
		leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED,
	)
}

// HandleOpen processes a ChannelOpenRequest from the Hub.
// It performs the Noise_NK responder handshake and returns the response.
func (m *Manager) HandleOpen(req *leapmuxv1.ChannelOpenRequest) *leapmuxv1.ChannelOpenResponse {
	attempt, ok := m.ReserveOpenWithClass(req.GetChannelId(), req.GetChannelClass())
	if !ok {
		return rejectChannelReopen(req.GetChannelId())
	}
	return m.HandleOpenAttempt(req, attempt)
}

// HandleOpenAttempt performs one reserved handshake and publishes only while
// attempt still owns its channel id.
func (m *Manager) HandleOpenAttempt(req *leapmuxv1.ChannelOpenRequest, attempt OpenAttempt) *leapmuxv1.ChannelOpenResponse {
	defer m.CancelOpen(attempt)
	if attempt.channelID != req.GetChannelId() {
		return channelwire.NewChannelOpenError(req.GetChannelId(), "channel open reservation does not match the request", leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_CHANNEL_ALREADY_ACTIVE)
	}
	channelClass := req.GetChannelClass()
	if channelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL && channelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		slog.Warn("rejecting channel open: unspecified or unknown channel class",
			"channel_id", req.GetChannelId(),
			"channel_class", channelClass,
		)
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			"channel_class must be CHANNEL_CLASS_CONTROL or CHANNEL_CLASS_MEDIA",
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_HANDSHAKE_FAILED,
		)
	}
	m.mu.RLock()
	current := m.pendingOpens[attempt.channelID].generation == attempt.generation
	refusesRelay := m.refusesRelayLocked(req.GetRelayWorkerId())
	mediaReady := m.mediaConnected && m.mediaSendFn != nil
	m.mu.RUnlock()
	if !current {
		return rejectCanceledOpen(req, "channel open was canceled before handshake")
	}
	if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA && !mediaReady {
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			"worker media stream is not connected",
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_MEDIA_UNAVAILABLE,
		)
	}

	// The Hub establishes channel identity and names it here, so an empty user id is
	// not an anonymous caller -- it is the Hub failing to say who this is, which it
	// has no legitimate path to do. Refuse rather than install a session with one.
	//
	// A session's UserID is the ONLY thing scoping every handler on this channel:
	// the owner gate (accessRefusal in internal/worker/service) matches it
	// against the Worker's registrant, and the
	// owner-scoped stores (worker_tab_payloads, worktree_tabs) bind it as half their
	// key. An empty one would simply run as nobody -- denied by the owner gate
	// but reaching no row either way, with every audit line recording nobody.
	//
	// This is the fourth boundary of this handshake, and the same rule the other
	// three already apply: the owner gate refuses an empty identity on either
	// side rather than matching two empty strings, verifyDelegationWorkerScope
	// refuses an unrecorded minter, and both channel clients reject a Hub response
	// that omits the identity. Fail closed here too.
	uid, ok := userid.New(req.GetUserId())
	if !ok {
		slog.Warn("rejecting channel open: hub named no authenticated user",
			"channel_id", req.GetChannelId(),
		)
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			"no authenticated user id",
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_NO_AUTHENTICATED_USER,
		)
	}

	// The GRANT, on the same terms as the identity above and refused the same
	// way. An empty list means the Hub failed to say -- a first-party
	// credential sends the explicit SCOPE_ALL -- so a Hub that dropped the
	// field opens no channel at all rather than silently promoting a narrow
	// app to full authority. The failure is loud and immediate; the
	// alternative is silent and total.
	scopes, scopesOK := authscope.ScopesFromWire(req.GetGrantedScopes())
	if !scopesOK {
		slog.Warn("rejecting channel open: hub announced no usable grant",
			"channel_id", req.GetChannelId(),
			"user_id", req.GetUserId(),
		)
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			"no granted scopes",
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_NO_AUTHENTICATED_USER,
		)
	}

	if refusesRelay {
		return rejectRelay(req)
	}

	hubMax, err := channelwire.IntFromUint64(req.GetMaxMessageSize())
	if err != nil {
		return m.rejectInvalidHubMaxMessageSize(req.GetChannelId(), req.GetMaxMessageSize(), err)
	}
	if err := channelwire.ValidateMaxMessageSize(hubMax); err != nil {
		return m.rejectInvalidHubMaxMessageSize(req.GetChannelId(), hubMax, err)
	}
	effectiveMax := channelwire.NegotiatePayloadBudget(hubMax, m.maxMessageSize)
	maxPayload := effectiveMax
	reassembledMax := channelwire.MaxReassembledMessageSize(effectiveMax)
	if m.reassembledOverride > 0 {
		reassembledMax = m.reassembledOverride
		// Test harness may force a tiny reassembled gate below the
		// validated payload floor. Keep MaxPayloadBudget from advertising
		// a larger producer clamp than the send/reassembly ceiling.
		if maxPayload > reassembledMax {
			maxPayload = reassembledMax
		}
	}

	handshakeResp, session, err := m.responderHandshake(
		m.compositeKey,
		m.workerID,
		m.encryptionMode,
		req.GetHandshakePayload(),
	)

	if err != nil {
		slog.Error("channel handshake failed",
			"channel_id", req.GetChannelId(),
			"error", err,
		)
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			fmt.Sprintf("handshake failed: %v", err),
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_HANDSHAKE_FAILED,
		)
	}

	ctx, cancel := context.WithCancel(context.Background())
	sendLifetime, stopSends := context.WithCancel(ctx)

	m.mu.Lock()
	if m.pendingOpens[req.GetChannelId()].generation != attempt.generation {
		m.mu.Unlock()
		stopSends()
		cancel()
		session.Zero()
		return rejectCanceledOpen(req, "channel open was canceled before publication")
	}
	delete(m.pendingOpens, req.GetChannelId())
	if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA && (!m.mediaConnected || m.mediaSendFn == nil) {
		m.mu.Unlock()
		stopSends()
		cancel()
		session.Zero()
		return channelwire.NewChannelOpenError(
			req.GetChannelId(),
			"worker media stream disconnected during handshake",
			leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_MEDIA_UNAVAILABLE,
		)
	}
	// SetRefuseRelays can run during the handshake. It ends only the sessions that
	// it finds in the map, so this session must not enter the map after it.
	if m.refusesRelayLocked(req.GetRelayWorkerId()) {
		m.mu.Unlock()
		stopSends()
		cancel()
		session.Zero()
		return rejectRelay(req)
	}
	// Reject re-open of an already-active channel id rather than
	// trying to swap the session in place. A swap-then-cancel sequence
	// has two unsafe windows:
	//
	//  1. OLD's noise session may still encrypt+send a final response
	//     after NEW is installed but before OLD's cancel propagates.
	//     The wire bytes ride the same channel id but the frontend has
	//     rekeyed, so they decrypt to garbage and may force a tear-down.
	//  2. closeCallback(channelID) unregisters subscriptions keyed by
	//     channelID — those subscriptions may already belong to NEW
	//     (e.g. a fresh tab-event watcher registered on the new session),
	//     and dropping them leaves NEW silently event-less.
	//
	// Returning an error here keeps OLD intact and tells the hub its
	// re-open attempt was rejected. The hub must close OLD first (which
	// will fire closeCallback against the right session) before opening
	// a new channel with the same id.
	if _, exists := m.sessions[req.GetChannelId()]; exists {
		m.mu.Unlock()
		stopSends()
		cancel()
		session.Zero()
		return rejectChannelReopen(req.GetChannelId())
	}
	sendFn := m.sendFn
	if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		sendFn = m.mediaSendFn
	}
	sess := &channelSession{
		ChannelID:     req.GetChannelId(),
		ChannelClass:  channelClass,
		UserID:        uid,
		Scopes:        scopes,
		RelayWorkerID: req.GetRelayWorkerId(),
		Session:       session,
		sender: &channelSender{
			channelID:      req.GetChannelId(),
			session:        session,
			sendFn:         sendFn,
			maxPayload:     maxPayload,
			maxReassembled: reassembledMax,
			lifetime:       sendLifetime,
			errorSends:     make(chan errorSend, errorSendQueueSize),
		},
		ctx:                   ctx,
		cancel:                cancel,
		lifetime:              NewChannelLifetime(ctx),
		stopSends:             stopSends,
		reassembly:            newReassembler(reassembledMax, m.maxIncompleteChunked),
		lastRekeyAt:           m.currentTime(),
		now:                   m.now,
		encryptionMode:        m.encryptionMode,
		rekeyDecapsulationKey: m.compositeKey.MlkemDecapsulationKey,
	}
	sess.sender.streams = &sess.streams
	m.sessions[req.GetChannelId()] = sess
	// Observe while still holding m.mu so HandleClose cannot Release
	// (no-op) between insert and Observe and leave an orphan budget that
	// permanently ratchets the process-wide scanner ceiling down.
	if m.onNegotiatedMaxMessageSize != nil {
		m.onNegotiatedMaxMessageSize(req.GetChannelId(), effectiveMax)
	}
	m.mu.Unlock()
	// One drainer per session; it exits when the sender's lifetime ends (see
	// channelSession.close and channelSender.errorSends).
	go sess.sender.drainErrorSends()

	slog.Info("channel opened",
		"channel_id", req.GetChannelId(),
		"user_id", req.GetUserId(),
		"encryption_mode", m.encryptionMode,
		"max_message_size", effectiveMax,
	)

	return &leapmuxv1.ChannelOpenResponse{
		ChannelId:        req.GetChannelId(),
		HandshakePayload: handshakeResp,
		MaxMessageSize:   uint64(effectiveMax),
	}
}

// getSession looks up a channel's session under the manager's read lock and
// releases the lock before returning, so callers hold only the per-session
// state (the reassembler's implicit single-goroutine access) while they
// act on it. It is the one place the "RLock, look up m.sessions, RUnlock, bail
// on miss" contract lives, so a new read-side Manager method cannot get the
// locking subtly wrong. HandleClose is the deliberate exception: it takes the
// write lock and deletes under it, so it does not route through here.
func (m *Manager) getSession(channelID string) (*channelSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[channelID]
	return sess, ok
}

// isMediaAllowedProcedure restricts CHANNEL_CLASS_MEDIA channels to liveness
// verification and high-bandwidth media watch streams. Control mutations and
// privileged RPCs must use CHANNEL_CLASS_CONTROL.
func isMediaAllowedProcedure(method string) bool {
	switch method {
	case leapmuxv1connect.WorkerSystemServicePingProcedure,
		leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure,
		leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure:
		return true
	default:
		return false
	}
}

// HandleMessage processes an encrypted ChannelMessage arriving on the control
// worker stream (/ws/worker).
func (m *Manager) HandleMessage(msg *leapmuxv1.ChannelMessage) {
	m.HandleMessageForClass(msg, leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL)
}

// HandleMessageForClass processes an encrypted ChannelMessage arriving on a
// socket of socketClass. The class check runs BEFORE touching Noise CipherState
// so a misrouted frame arriving on the wrong socket can never race decryption
// on the channel's real receive goroutine.
func (m *Manager) HandleMessageForClass(msg *leapmuxv1.ChannelMessage, socketClass leapmuxv1.ChannelClass) {
	sess, ok := m.getSession(msg.GetChannelId())
	if !ok {
		slog.Warn("received message for unknown channel", "channel_id", msg.GetChannelId())
		return
	}
	if sess.ChannelClass != socketClass {
		slog.Warn("dropping channel message received on mismatched transport class",
			"channel_id", msg.GetChannelId(),
			"channel_class", sess.ChannelClass,
			"socket_class", socketClass,
		)
		return
	}

	// Decrypt. This must remain sequential in the receive loop because
	// the receive cipher state tracks a nonce counter.
	requestID, decrypted, err := channelwire.OpenChannelMessage(sess.Session, msg)
	if err != nil {
		if sess.ctx.Err() != nil {
			return
		}
		channelID := msg.GetChannelId()
		slog.Error("failed to decrypt channel message, closing channel",
			"channel_id", channelID,
			"ciphertext_len", len(msg.GetCiphertext()),
			"error", err,
		)
		m.endSession(sess)
		return
	}

	// The flags read runs AFTER the decrypt so a dropped frame still advances
	// the receive nonce; an out-of-spec value is a
	// protocol violation dropped here rather than misread as a chunk boundary
	// (see channelwire.ChunkContinuation).
	more, validFlags := channelwire.ChunkContinuation(msg.GetFlags())
	if !validFlags {
		slog.Debug("dropping channel message with out-of-spec flags",
			"channel_id", msg.GetChannelId(),
			"correlation_id", requestID,
			"flags", msg.GetFlags(),
		)
		return
	}

	// The reassembler owns the chunk state machine -- buffering, the in-flight
	// cap, oversize poisoning, and tombstone reaping (see its doc in
	// chunker.go). Acting on its decision -- logging with channel context and
	// erroring the peer through the session's error-send queue -- lives in
	// reactToReassembly, so HandleMessage reads as decrypt -> reassemble ->
	// dispatch.
	outcome := sess.reassembly.accept(requestID, decrypted, more)
	plaintext, deliver := m.reactToReassembly(sess, msg.GetChannelId(), requestID, len(decrypted), outcome)
	if !deliver {
		return
	}
	if outcome.chunked {
		slog.Debug("reassembled chunked message",
			"channel_id", msg.GetChannelId(),
			"correlation_id", requestID,
			"total_size", len(plaintext),
		)
	}

	slog.Debug("received channel message",
		"channel_id", msg.GetChannelId(),
		"correlation_id", requestID,
	)

	// Use the per-session sender so all messages on this channel share
	// a single mutex protecting Encrypt+Send (prevents nonce reuse).
	// Wrap it with boundSender to bind the request ID for responses.
	bs := &boundSender{sender: sess.sender, requestID: requestID}

	// Parse InnerMessage envelope.
	var envelope leapmuxv1.InnerMessage
	if err := proto.Unmarshal(plaintext, &envelope); err != nil {
		slog.Error("failed to unmarshal inner message",
			"channel_id", msg.GetChannelId(),
			"error", err,
		)
		return
	}

	switch kind := envelope.GetKind().(type) {
	case *leapmuxv1.InnerMessage_Request:
		bs.method = kind.Request.GetMethod()
		slog.Debug("received inner RPC request",
			"channel_id", msg.GetChannelId(),
			"correlation_id", requestID,
			"method", bs.method,
		)
		if sess.ChannelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA && !isMediaAllowedProcedure(bs.method) {
			isStream := m.dispatcher != nil && m.dispatcher.IsStreaming(bs.method)
			sess.sender.queueError(errorSend{
				requestID: requestID,
				method:    bs.method,
				code:      int32(codes.PermissionDenied),
				message:   "method is not permitted on a media channel: " + bs.method,
				stream:    isStream,
			})
			return
		}
		if m.dispatcher != nil {
			// Dispatch on a fresh goroutine so the receive loop isn't
			// blocked by slow handlers (e.g. WatchEvents with git ops).
			// sess.ctx is cancelled on channel close, so handlers
			// that pass it to subprocesses get free cleanup.
			//
			// DispatchAsync (not `go DispatchWith`) is what guarantees
			// Shutdown.Wait can't slip past a tracked mutation's
			// Add(1): the dispatcher increments its bound cleanup
			// WaitGroup BEFORE launching the goroutine for tracked
			// methods.
			m.dispatcher.DispatchAsync(sess.ctx, sess.Caller(), kind.Request, bs)
		} else {
			// No dispatcher: route the error through the sender's error-send
			// queue so this receive-goroutine send can neither block the loop
			// under backpressure nor spawn a goroutine per frame (see
			// channelSender.errorSends).
			sess.sender.queueError(errorSend{requestID: requestID, method: bs.method, code: int32(codes.Unimplemented), message: "no dispatcher configured"})
		}

	case *leapmuxv1.InnerMessage_RekeyRequest:
		if !sess.handleRekeyRequest(requestID, kind.RekeyRequest) {
			m.endSession(sess)
		}

	case *leapmuxv1.InnerMessage_StreamRequest:
		if cleanup, err := sess.streams.deliver(requestID, kind.StreamRequest); err != nil {
			afterSend := func(sendErr error) {
				if sendErr != nil {
					// Stop sends before cancellation can report success for this
					// failed stream. HandleClose also stops them, but it finds the
					// session by its ID, and a close that runs at the same time
					// can remove the session from the map before it stops sends.
					sess.stopSends()
					m.HandleClose(sess.ChannelID)
				}
				cleanup()
			}
			// The frame arrived on a live stream's correlation id, which the
			// client holds as a stream, so the error is a stream error frame.
			if !sess.sender.enqueueError(errorSend{requestID: requestID, code: int32(streamFrameErrorCode(err)), message: err.Error(), stream: true, afterSend: afterSend}) {
				afterSend(ErrStreamInboxFull)
			}
		}

	default:
		slog.Warn("unexpected inner message kind",
			"channel_id", msg.GetChannelId(),
			"kind", fmt.Sprintf("%T", envelope.GetKind()),
		)
	}
}

func (sess *channelSession) currentTime() time.Time {
	if sess.now != nil {
		return sess.now()
	}
	return time.Now()
}

// handleRekeyRequest reports whether the session can stay open. A valid
// request can be rejected by rate policy. An accepted request rotates receive
// before the Ack and rotates send under the same frame permit as the Ack.
func (sess *channelSession) handleRekeyRequest(requestID uint64, req *leapmuxv1.RekeyRequest) bool {
	if sess.encryptionMode != leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM {
		return false
	}
	initiatorPub, err := noiseutil.ParseP521PublicKey(req.GetDhPub())
	if err != nil {
		slog.Error("invalid rekey public point",
			"channel_id", sess.ChannelID,
			"correlation_id", requestID,
			"error", err,
		)
		return false
	}

	pqRequest, err := noiseutil.ParseRekeyPQRequest(
		sess.rekeyDecapsulationKey, req.GetMlkemStaticCt(), req.GetMlkemEphemeralPub(),
	)
	if err != nil {
		slog.Error("rekey request has invalid ML-KEM material, closing channel",
			"channel_id", sess.ChannelID,
			"correlation_id", requestID,
			"error", err,
		)
		return false
	}

	now := sess.currentTime()
	soft := sess.Session.Receive.NeedsRekey() || sess.sender.peekSendNeedsRekey()
	if !channelwire.AllowRekey(now, sess.lastRekeyAt, soft) {
		retryAfter := channelwire.RejectRetryAfter(now, sess.lastRekeyAt)
		if err := sess.sender.sendEncrypted(requestID, &leapmuxv1.InnerMessage{
			Kind: &leapmuxv1.InnerMessage_RekeyReject{RekeyReject: &leapmuxv1.RekeyReject{
				RetryAfterMs: retryAfter.Milliseconds(),
			}},
		}); err != nil {
			slog.Log(context.Background(), sendFailureLevel(err), "failed to send rekey reject",
				"channel_id", sess.ChannelID,
				"correlation_id", requestID,
				"error", err,
			)
			return false
		}
		return true
	}

	pqSecret, ephemeralCiphertext, err := pqRequest.Answer()
	if err != nil {
		slog.Error("rekey ML-KEM exchange failed, closing channel",
			"channel_id", sess.ChannelID, "correlation_id", requestID, "error", err)
		return false
	}
	defer noiseutil.Zero(pqSecret)

	// Generate the responder's fresh ephemeral and complete the DH agreement.
	ephemeralKey, err := noiseutil.GenerateEphemeralP521Key()
	if err != nil {
		slog.Error("rekey ephemeral generation failed; closing channel",
			"channel_id", sess.ChannelID,
			"correlation_id", requestID,
			"error", err,
		)
		return false
	}
	responderPub := ephemeralKey.PublicKey().Bytes()

	dhSecret, pq, dhErr := noiseutil.DeriveRekeySecrets(noiseutil.RekeyMaterial{
		LocalEphemeralPriv: ephemeralKey,
		PeerEphemeralPub:   initiatorPub,
		PQSharedSecret:     pqSecret,
	})
	if dhErr != nil {
		slog.Error("rekey DH derivation failed; closing channel",
			"channel_id", sess.ChannelID,
			"correlation_id", requestID,
			"error", dhErr,
		)
		return false
	}

	// Rotate receive first, retaining the previous key for the grace window so
	// any initiator data frame still in flight under the old key decrypts.
	// Give the send rotation its own copies: rekeyWithSecret zeroes its inputs,
	// and both directions must mix the SAME secrets.
	dhForSend := append([]byte(nil), dhSecret...)
	pqForSend := append([]byte(nil), pq...)
	sess.Session.RekeyReceiveWithSecret(dhSecret, pq)
	if err := sess.sender.sendEncryptedAfter(requestID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_RekeyAck{RekeyAck: &leapmuxv1.RekeyAck{
			DhPub:            responderPub,
			MlkemEphemeralCt: ephemeralCiphertext,
		}},
	}, func() {
		// Still holding the frame permit: no concurrent Encrypt can observe
		// a half-rotated Send CipherState. The send direction does not keep
		// a previous key (only the receiver needs the grace window).
		sess.Session.RekeySendWithSecret(dhForSend, pqForSend)
	}); err != nil {
		// Receive is already rotated; without an Ack the initiator will not
		// rotate Send and the session is desynced. Fail closed. A session that
		// is already closing loses nothing to the desync, so that failure is
		// the expected end of the session, not a fault.
		level := slog.LevelError
		if IsTransportTeardown(err) {
			level = slog.LevelDebug
		}
		slog.Log(context.Background(), level, "failed to send rekey ack after receive rekey; closing channel",
			"channel_id", sess.ChannelID,
			"correlation_id", requestID,
			"error", err,
		)
		noiseutil.Zero(dhForSend)
		noiseutil.Zero(pqForSend)
		return false
	}
	sess.lastRekeyAt = sess.currentTime()
	return true
}

// reactToReassembly acts on one reassembly outcome: it logs each arm with
// channel context, routes protocol-violation errors through the sender's
// error-send queue (never inline on the receive goroutine -- see
// channelSender.errorSends), and reports whether the frame completed a
// message to dispatch. chunkLen is the decrypted frame's size, logged on the
// buffered arm. The DECISION (buffer / drop / poison / deliver) belongs to
// reassembler.accept; only the reaction lives here.
func (m *Manager) reactToReassembly(
	sess *channelSession,
	channelID string,
	requestID uint64,
	chunkLen int,
	outcome reassemblyOutcome,
) (plaintext []byte, deliver bool) {
	switch outcome.action {
	case reassemblyDropPoisoned:
		slog.Debug("dropping chunk for a poisoned correlation id",
			"channel_id", channelID,
			"correlation_id", requestID,
		)
		return nil, false
	case reassemblyDropCapped:
		// Both the live and tombstone budgets are saturated, so the chunk was
		// dropped without an error or a tombstone. Logging at Debug (not Warn)
		// because a peer that has exhausted both budgets is misbehaving, and the
		// cap is working as designed -- there is nothing for the caller to do.
		slog.Debug("dropping chunk: reassembly budgets saturated",
			"channel_id", channelID,
			"correlation_id", requestID,
		)
		return nil, false
	case reassemblyTooManyIncomplete:
		slog.Warn("too many incomplete chunked messages",
			"channel_id", channelID,
			"correlation_id", requestID,
			"count", outcome.incomplete,
		)
		sess.sender.queueError(errorSend{requestID: requestID, code: int32(codes.ResourceExhausted), message: "too many incomplete chunked messages"})
		return nil, false
	case reassemblyTooLarge:
		slog.Warn("chunked message exceeds max size",
			"channel_id", channelID,
			"correlation_id", requestID,
			"size", outcome.size,
			"max", sess.sender.maxReassembled,
		)
		sess.sender.queueError(errorSend{
			requestID: requestID,
			code:      int32(codes.ResourceExhausted),
			message:   fmt.Sprintf("chunked message too large: %d bytes exceeds %d byte limit", outcome.size, sess.sender.maxReassembled),
		})
		return nil, false
	case reassemblyBuffered:
		slog.Debug("buffered chunk",
			"channel_id", channelID,
			"correlation_id", requestID,
			"chunk_size", chunkLen,
			"total", outcome.size,
		)
		return nil, false
	case reassemblyDeliver:
		return outcome.plaintext, true
	}
	return nil, false
}

// endSession tells the peer that this Worker ends the session and runs the same
// local cleanup as a Hub-requested close. TrySendOrReset enqueues the
// notification or resets a saturated connection so the Hub can clean it up.
func (m *Manager) endSession(sess *channelSession) {
	if sess.ctx.Err() != nil {
		return
	}
	channelID := sess.ChannelID
	m.mu.RLock()
	trySend := m.trySendFn
	if sess.ChannelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		trySend = m.mediaTrySendFn
	}
	m.mu.RUnlock()
	if trySend != nil {
		_ = trySend(&leapmuxv1.ConnectRequest{
			Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{
				ChannelMessageResp: channelwire.CloseNotification(channelID),
			},
		})
	}
	m.HandleClose(channelID)
}

// HandleClose removes a channel session and invokes the close callback.
func (m *Manager) HandleClose(channelID string) {
	m.mu.Lock()
	delete(m.pendingOpens, channelID)
	sess, ok := m.sessions[channelID]
	delete(m.sessions, channelID)
	m.mu.Unlock()
	// Do NOT nil sess.reassembly here: a concurrent receive-loop call
	// to HandleMessage may have already snapshotted *sess (its lookup at
	// the top takes only an RLock, then drops it) and is about to mutate
	// the reassembler's buffers outside m.mu. Clearing it from
	// HandleClose under m.mu.Lock races that write and panics with
	// `assignment to entry in nil map`. The reassembler will be
	// collected once the in-flight handler returns and sess is
	// unreferenced; the delete above ensures no future receive iteration
	// finds the session.

	if ok {
		sess.close()
		if m.onReleasedMaxMessageSize != nil {
			m.onReleasedMaxMessageSize(channelID)
		}
	}

	if m.closeCallback != nil {
		m.closeCallback(channelID)
	}

	slog.Info("channel closed", "channel_id", channelID)
}

// CloseByClass cancels in-flight opens and closes only sessions belonging to
// class, invoking onReleasedMaxMessageSize and closeCallback per closed
// session (never onReleasedAllMaxMessageSizes). Used when /ws/worker-media
// disconnects so control channels stay unaffected.
func (m *Manager) CloseByClass(class leapmuxv1.ChannelClass) {
	m.mu.Lock()
	for id, pending := range m.pendingOpens {
		if pending.class == class {
			delete(m.pendingOpens, id)
		}
	}
	var closed []*channelSession
	for id, sess := range m.sessions {
		if sess.ChannelClass == class {
			closed = append(closed, sess)
			delete(m.sessions, id)
		}
	}
	m.mu.Unlock()

	for _, sess := range closed {
		sess.close()
		if m.onReleasedMaxMessageSize != nil {
			m.onReleasedMaxMessageSize(sess.ChannelID)
		}
		if m.closeCallback != nil {
			m.closeCallback(sess.ChannelID)
		}
		slog.Info("channel closed (transport class reset)", "channel_id", sess.ChannelID, "channel_class", class)
	}
}

// CloseAll removes all channel sessions and closes each one after it drops the
// lock, in the order that channelSession.close states, as HandleClose does.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	sessions := m.sessions
	m.sessions = make(map[string]*channelSession)
	m.pendingOpens = make(map[string]pendingOpen)
	m.mu.Unlock()

	for _, sess := range sessions {
		sess.close()
	}

	if m.onReleasedAllMaxMessageSizes != nil {
		m.onReleasedAllMaxMessageSizes()
	} else if m.onReleasedMaxMessageSize != nil {
		// Fallback when only the per-channel hook is wired (unit tests).
		// Production bootstrap always sets onReleasedAllMaxMessageSizes so
		// agent refcount clears under one lock instead of N times.
		for id := range sessions {
			m.onReleasedMaxMessageSize(id)
		}
	}

	if m.closeCallback != nil {
		for id := range sessions {
			m.closeCallback(id)
		}
	}
}

// channelSender sends encrypted responses back through a channel.
//
// It owns the session's whole outbound side: the encryption SendGate (so
// ciphertext order equals wire order and a single-chunk frame can overtake a
// multi-chunk message), the Connect send, and the receive-goroutine error
// queue that drains through the same gate.
type channelSender struct {
	gate      channelwire.SendGate // zero value usable
	channelID string
	session   *noiseutil.Session
	sendFn    SendFunc
	// maxPayload is the negotiated application payload budget (min(hub, worker)).
	// maxReassembled is the send/reassembly ceiling (payload + envelope headroom).
	maxPayload     int
	maxReassembled int
	// lifetime admits this session's frames to the wire. It is a child of the
	// session's context, and the session's close ends it first (see
	// channelSession.close). Once it ends, the gate refuses every send, and a
	// sender that waits on the gate returns, so a closed session never strands
	// one. nil in focused unit tests, which the gate accepts.
	lifetime context.Context
	// streams is the session's client-frame registry. Bound after the session
	// is constructed so boundSender.BindStream can register without holding
	// the session itself.
	streams *streamRegistry
	// errorSends carries error responses issued from the worker's SHARED
	// Connect receive goroutine to this session's drainer. It stays even though
	// the connection writer removed network blocking, because the receive
	// goroutine faces a second blocking point: the encryption gate above,
	// which a handler parked on the writer's byte budget still holds. A
	// try-once gate acquire would drop error responses on ordinary momentary
	// contention; this 16-deep queue only drops when the link is genuinely
	// backed up. Enqueue is non-blocking; overflow drops the response.
	errorSends chan errorSend
}

// queueError hands an error response to the sender's drainer without
// blocking the receive loop. Drop-on-full is deliberate: the queue only
// overflows when the send path is already backpressured or the peer is
// streaming violations, and in both cases the error response is best-effort
// -- the caller's own RPC timeout is the backstop, exactly as if the frame
// had been lost in flight.
func (s *channelSender) queueError(response errorSend) {
	if !s.enqueueError(response) {
		slog.Debug("dropping error response: error-send queue is full",
			"channel_id", s.channelID,
			"correlation_id", response.requestID,
			"method", response.method,
			"status", response.code,
		)
	}
}

func (s *channelSender) enqueueError(response errorSend) bool {
	select {
	case s.errorSends <- response:
		return true
	default:
		return false
	}
}

// drainErrorSends is the session's sole consumer of errorSends. It exits when
// the session lifetime is cancelled (HandleClose / CloseAll); anything still
// queued then is dropped with the session it belonged to.
func (s *channelSender) drainErrorSends() {
	var life <-chan struct{}
	if s.lifetime != nil {
		life = s.lifetime.Done()
	}
	for {
		select {
		case <-life:
			return
		case es := <-s.errorSends:
			err := s.sendQueuedError(es)
			if es.afterSend != nil {
				es.afterSend(err)
			}
			if err != nil {
				// The one send path with no boundSender behind it, so nothing
				// else would report this. Classified like the others rather
				// than dropped: a marshal or encrypt failure here is a real
				// fault, and silence made it indistinguishable from the
				// disconnect that legitimately eats a queued error response.
				attrs := []any{"channel_id", s.channelID, "correlation_id", es.requestID, "method", es.method, "status", es.code}
				if !rpcaccess.MetadataOnlyLogging(es.method) {
					attrs = append(attrs, "error", err)
				}
				slog.Log(context.Background(), sendFailureLevel(err), "failed to send queued inner RPC error", attrs...)
			}
		}
	}
}

// sendQueuedError sends one queued error in the shape that it states.
func (s *channelSender) sendQueuedError(es errorSend) error {
	if es.stream {
		return s.sendStream(es.requestID, channelwire.NewStreamError(es.code, es.message))
	}
	return s.sendError(es.requestID, es.code, es.message)
}

// sendEncrypted marshals an InnerMessage envelope, encrypts it, and sends it as
// one or more channel frames. The chunk-split lives in channelwire.SendGate /
// SendChannelFrames, shared with the tunnel client's send path, so this sender
// stays responsible only for what is specific to the worker side: marshalling,
// the size cap, and wrapping each frame in the ConnectRequest the Hub relay
// expects (the tunnel writes raw ChannelMessages instead).
func (s *channelSender) sendEncrypted(requestID uint64, envelope *leapmuxv1.InnerMessage) error {
	return s.sendEncryptedAfter(requestID, envelope, nil)
}

// peekSendNeedsRekey reads Send.NeedsRekey under the frame permit so it cannot
// race a concurrent Encrypt incrementing the nonce.
func (s *channelSender) peekSendNeedsRekey() bool {
	var needs bool
	if err := s.gate.WithFrame(context.Background(), s.lifetime, func() error {
		needs = s.session.Send.NeedsRekey()
		return nil
	}); err != nil {
		// Lifetime ended or aborted — treat as not soft; age gate still applies.
		return false
	}
	return needs
}

// sendEncryptedAfter is sendEncrypted plus an optional hook that runs after the
// final chunk is on the wire, while the SendGate frame permit is still held.
func (s *channelSender) sendEncryptedAfter(requestID uint64, envelope *leapmuxv1.InnerMessage, afterFinal func()) error {
	return s.sendEncryptedContext(context.Background(), requestID, envelope, afterFinal)
}

func (s *channelSender) sendEncryptedContext(ctx context.Context, requestID uint64, envelope *leapmuxv1.InnerMessage, afterFinal func()) error {
	data, err := proto.Marshal(envelope)
	if err != nil {
		// Deliberately NOT ErrMessageRejected. That sentinel means "this
		// message was refused, the channel is fine and the next one may
		// well succeed" -- true of the size cap below, which is a property
		// of the payload. A marshal failure is a defect in an envelope the
		// worker built itself, so it is neither client-attributable nor
		// likely to stop recurring; classifying it as a per-message
		// rejection would keep the subscriber, log a warning, and drop
		// every affected event forever with no transport error to trip a
		// reconnect.
		return fmt.Errorf("marshal inner message: %w", err)
	}

	if len(data) > s.maxReassembled {
		return fmt.Errorf("message too large: %d > %d: %w",
			len(data), s.maxReassembled, ErrMessageRejected)
	}

	started := false
	return s.gate.Send(ctx, s.lifetime, requestID, data,
		func(chunk []byte, flags leapmuxv1.ChannelMessageFlags) error {
			if !started {
				// The gate can grant an uncontended permit to a canceled
				// caller. Check again before encrypting the first frame.
				if err := ctx.Err(); err != nil {
					return err
				}
				started = true
			}
			frame, err := channelwire.SealChannelMessage(s.session, s.channelID, requestID, flags, chunk)
			if err != nil {
				return fmt.Errorf("encrypt inner message: %w", err)
			}
			slog.Debug("sending channel message",
				"channel_id", s.channelID,
				"correlation_id", requestID,
				"ciphertext_len", len(frame.GetCiphertext()),
				"flags", flags)
			if err := s.sendFn(&leapmuxv1.ConnectRequest{
				Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{
					ChannelMessageResp: frame,
				},
			}); err != nil {
				return fmt.Errorf("send channel message: %w", err)
			}
			if afterFinal != nil && flags != leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE {
				afterFinal()
			}
			return nil
		})
}

// sendResponse sends an InnerRpcResponse (encrypted) back to the frontend.
func (s *channelSender) sendResponse(requestID uint64, resp *leapmuxv1.InnerRpcResponse) error {
	return s.sendEncrypted(requestID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{Response: resp},
	})
}

// sendError sends an error InnerRpcResponse.
func (s *channelSender) sendError(requestID uint64, code int32, message string) error {
	return s.sendErrorWithDetails(requestID, code, message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (s *channelSender) sendErrorWithDetails(requestID uint64, code int32, message string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	return s.sendResponse(requestID, channelwire.NewErrorResponseWithDetails(code, message, domain, reason))
}

// ChannelID returns the E2EE channel ID for this sender.
func (s *channelSender) ChannelID() string {
	return s.channelID
}

// MaxPayloadBudget returns the negotiated application payload budget for
// this channel (min(hub, worker) at open).
func (s *channelSender) MaxPayloadBudget() int {
	return s.maxPayload
}

// sendStream sends an InnerStreamMessage (encrypted) back to the frontend.
func (s *channelSender) sendStream(requestID uint64, msg *leapmuxv1.InnerStreamMessage) error {
	return s.sendEncrypted(requestID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Stream{Stream: msg},
	})
}

// boundSender wraps a channelSender with a fixed requestID and method name.
// This is needed because the channelSender is shared per channel but each
// incoming message has its own ID, and dispatch runs in goroutines concurrently.
type boundSender struct {
	sender      *channelSender
	requestID   uint64
	method      string
	streamInbox *StreamInbox
}

func (b *boundSender) prepareStream() (func(), bool) {
	if b.sender.streams == nil {
		return nil, false
	}
	inbox, ok := b.sender.streams.reserve(b.requestID)
	if !ok {
		return nil, false
	}
	b.streamInbox = inbox
	return func() {
		if !inbox.IsBound() {
			b.sender.streams.remove(b.requestID, inbox)
			inbox.Release()
		}
	}, true
}

// sendFailureLevel picks the level a failed send is reported at.
//
// A send that failed because this session or its connection was being torn down
// is the EXPECTED outcome of a disconnect, not a fault: every handler holding an
// open stream when the Hub link drops tries one last frame on the way out (the
// WatchEvents terminator is the reliable one), and reporting each of those as a
// warning turns one ordinary reconnect into a burst of alarms proportional to
// how many streams happened to be open.
//
// The two teardown errors are the same event a moment apart. ErrTransportGone
// means the writer was already gone when the frame reached it;
// channelwire.ErrSendAborted means the session lifetime was cancelled while the
// frame was at the gate. Anything else -- a marshal failure, an oversized
// frame, a transport error on a LIVE connection -- is still a warning, because
// nothing was tearing down and the frame was lost anyway.
func sendFailureLevel(err error) slog.Level {
	if IsTransportTeardown(err) {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}

// IsTransportTeardown reports whether err means "this send failed because the
// connection was going away", as opposed to a genuine fault.
//
// Exported because the send methods here are NOT the only reporters of these
// errors: watcherRegistry.broadcast, the tunnel relay loops and the hub client's
// heartbeat all log their own line for the same failure. A private helper
// consulted by one of them left the others warning once per watcher, per tunnel
// and per heartbeat on an ordinary disconnect -- the exact per-stream noise this
// classification exists to remove, just under different message text.
//
// Deliberately NOT the same question as service.transportDead, whose job is
// "should this subscriber be retired?" and which answers true for a transport
// error on a LIVE connection too. That case is a real fault and must stay a
// warning.
func IsTransportTeardown(err error) bool {
	return errors.Is(err, ErrTransportGone) ||
		errors.Is(err, channelwire.ErrSendAborted) ||
		errors.Is(err, noiseutil.ErrCipherDestroyed)
}

// logSendFailure logs a failed send with the channel/correlation/method
// attributes every boundSender send shares, and returns err unchanged so each
// method can `return b.logSendFailure(...)` on its error path. Named once here
// rather than triplicated so the attribute set cannot drift between the three
// send methods.
func (b *boundSender) logSendFailure(what string, err error) error {
	attrs := []any{
		"channel_id", b.sender.channelID,
		"correlation_id", b.requestID,
		"method", b.method,
	}
	if !rpcaccess.MetadataOnlyLogging(b.method) {
		attrs = append(attrs, "error", err)
	}
	slog.Log(context.Background(), sendFailureLevel(err), "failed to send "+what, attrs...)
	return err
}

func (b *boundSender) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	attrs := []any{
		"channel_id", b.sender.channelID,
		"correlation_id", b.requestID,
		"method", b.method,
		"is_error", resp.GetError() != nil,
		"error_code", resp.GetError().GetCode(),
		"payload_len", len(resp.GetPayload()),
	}
	if !rpcaccess.MetadataOnlyLogging(b.method) {
		attrs = append(attrs, "error_message", resp.GetError().GetMessage())
	}
	slog.Debug("sending inner RPC response", attrs...)
	if err := b.sender.sendResponse(b.requestID, resp); err != nil {
		return b.logSendFailure("inner RPC response", err)
	}
	return nil
}

func (b *boundSender) SendError(code int32, message string) error {
	return b.SendErrorWithDetails(code, message, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (b *boundSender) SendErrorWithDetails(code int32, message string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	attrs := []any{
		"channel_id", b.sender.channelID,
		"correlation_id", b.requestID,
		"method", b.method,
		"code", code,
	}
	if domain != leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED {
		attrs = append(attrs, "domain", domain.String())
	}
	if reason != leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED {
		attrs = append(attrs, "reason", reason.String())
	}
	if !rpcaccess.MetadataOnlyLogging(b.method) {
		attrs = append(attrs, "message", message)
	}
	slog.Debug("sending inner RPC error", attrs...)
	if err := b.sender.sendErrorWithDetails(b.requestID, code, message, domain, reason); err != nil {
		return b.logSendFailure("inner RPC error", err)
	}
	return nil
}

// QueueError hands a unary error to the session's error-send drainer without
// blocking. Implements errorQueuer for DispatchAsync's own refusals.
func (b *boundSender) QueueError(code int32, message string) {
	b.sender.queueError(errorSend{requestID: b.requestID, method: b.method, code: code, message: message})
}

// QueueStreamError hands a stream error frame to the session's error-send
// drainer without blocking. Implements errorQueuer for DispatchAsync's own
// refusals.
func (b *boundSender) QueueStreamError(code int32, message string) {
	b.sender.queueError(errorSend{requestID: b.requestID, method: b.method, code: code, message: message, stream: true})
}

// SendStream allows a canceled caller to withdraw a stream message
// that has yet to start sending. An in-progress message sends every chunk.
func (b *boundSender) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if slog.Default().Enabled(ctx, slog.LevelDebug) {
		attrs := make([]any, 0, 16)
		attrs = append(attrs,
			"channel_id", b.sender.channelID,
			"correlation_id", b.requestID,
			"method", b.method,
			"end", msg.GetEnd(),
			"is_error", msg.GetError() != nil,
			"error_code", msg.GetError().GetCode(),
			"payload_len", len(msg.GetPayload()),
		)
		if !rpcaccess.MetadataOnlyLogging(b.method) {
			attrs = append(attrs, "error_message", msg.GetError().GetMessage())
		}
		slog.Debug("sending inner stream message", attrs...)
	}
	if err := b.sender.sendEncryptedContext(ctx, b.requestID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Stream{Stream: msg},
	}, nil); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return b.logSendFailure("inner stream message", err)
	}
	return nil
}

func (b *boundSender) ChannelID() string {
	return b.sender.ChannelID()
}

// MaxPayloadBudget returns the negotiated application payload budget.
func (b *boundSender) MaxPayloadBudget() int {
	return b.sender.MaxPayloadBudget()
}

// BindStream installs ctrl as the receiver of client frames on this writer's
// correlation id. ok is false when the sender has no stream registry (tests
// stubs, or a miswired sender) — callers must not start a long-lived session
// that expects revise/cancel frames.
func (b *boundSender) BindStream(ctrl StreamController) (release func(), ok bool) {
	if b.sender.streams == nil {
		return nil, false
	}
	if b.streamInbox != nil {
		return b.sender.streams.bindReserved(b.requestID, b.streamInbox, ctrl)
	}
	inbox, prepared := b.sender.streams.reserve(b.requestID)
	if !prepared {
		return nil, false
	}
	return b.sender.streams.bindReserved(b.requestID, inbox, ctrl)
}

// Caller pairs this session's identity with its grant, which is what every
// inner-RPC handler receives. Building it here rather than at the dispatch site
// keeps the two facts together from the handshake onwards.
func (s *channelSession) Caller() Caller {
	caller := NewCaller(s.UserID, s.Scopes)
	caller.RelayWorkerID = s.RelayWorkerID
	caller.ChannelLifetime = s.lifetime
	caller.InitiatingWorkerID = s.RelayWorkerID
	if s.RelayWorkerID != "" {
		caller.Origin = CallerOriginRelay
	}
	return caller
}
