package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/nilcheck"
	"github.com/leapmux/leapmux/internal/wskeepalive"
)

// ChannelRelayHandler handles multiplexed WebSocket connections for encrypted
// channel relay. The frontend can open the shared socket while the Hub
// registers a channel. The Hub relays encrypted traffic after registration.
//
// Authentication accepts:
//   - Solo mode: auto-authed as the solo user.
//   - Cookie: Set-Cookie session, set by /auth/login.
//   - Bearer: "Authorization: Bearer lmx_..." for the CLI / agents that
//     hold api_tokens or delegation_tokens.
//
// URL: /ws/channel (control) or /ws/channel-media (media)
type ChannelRelayHandler struct {
	wsAuthenticator
	channelClass    leapmuxv1.ChannelClass
	workerMgr       *workermgr.Manager
	channelMgr      *channelmgr.Manager
	closeDispatcher channelCloseEnqueuer
	// queuePool is the RELAY outbound queue budget every relay connection's
	// writer draws from. Deliberately not shared with the worker Connect
	// streams or the opposite channel class: reclaiming can only ever cost a
	// member of the same pool, so a backed-up browser tab can only ever cost
	// another browser tab, and media can never cost control. See sendq.Pool on
	// membership as a blast radius.
	queuePool *sendq.Pool
}

type channelCloseEnqueuer interface {
	enqueueChannelCloses([]channelmgr.ClosedChannel)
}

var errTerminalChannelRelay = errors.New("channel relay cannot continue")

// NewChannelRelayHandler creates a new control WebSocket relay handler for
// /ws/channel.
func NewChannelRelayHandler(
	st store.Store,
	sessionHasher auth.SecretHasher,
	wMgr *workermgr.Manager,
	cMgr *channelmgr.Manager,
	authContexts *auth.AuthContextRegistry,
	soloUser *auth.UserInfo,
	secureCookie func(context.Context) bool,
	queuePool *sendq.Pool,
) *ChannelRelayHandler {
	return NewChannelRelayHandlerForClass(
		st,
		sessionHasher,
		wMgr,
		cMgr,
		authContexts,
		soloUser,
		secureCookie,
		queuePool,
		leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
	)
}

// NewChannelRelayHandlerForClass creates a WebSocket relay handler for the
// specified channel class (CHANNEL_CLASS_CONTROL or CHANNEL_CLASS_MEDIA).
func NewChannelRelayHandlerForClass(
	st store.Store,
	sessionHasher auth.SecretHasher,
	wMgr *workermgr.Manager,
	cMgr *channelmgr.Manager,
	authContexts *auth.AuthContextRegistry,
	soloUser *auth.UserInfo,
	secureCookie func(context.Context) bool,
	queuePool *sendq.Pool,
	channelClass leapmuxv1.ChannelClass,
) *ChannelRelayHandler {
	if queuePool == nil {
		panic("service: NewChannelRelayHandler requires a queue pool")
	}
	if channelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL && channelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		panic("service: NewChannelRelayHandlerForClass requires CONTROL or MEDIA channel class")
	}
	// worker:read is what OPENING a channel of either class needs: the socket
	// carries a Noise tunnel to a machine. Every inner method then states its own
	// scope, which the Worker enforces from the grant the Hub announces at the
	// handshake -- see ChannelOpenRequest.granted_scopes.
	wsAuth := newWSAuthenticator(st, sessionHasher, authContexts, soloUser, secureCookie,
		leapmuxv1.Scope_SCOPE_WORKER_READ)
	if channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		wsAuth.authLease = newWebSocketAuthLeaseForBucket(authContexts, auth.LeaseBucketMedia)
	}
	return &ChannelRelayHandler{
		wsAuthenticator: wsAuth,
		channelClass:    channelClass,
		workerMgr:       wMgr,
		channelMgr:      cMgr,
		closeDispatcher: newWorkerCloseDispatcher(wMgr),
		queuePool:       queuePool,
	}
}

func (h *ChannelRelayHandler) endpointAndSubprotocol() (string, string) {
	if h.channelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		return endpointChannelMedia, contracts.WSSubprotocolChannelMediaRelay
	}
	return endpointChannel, contracts.WSSubprotocolChannelRelay
}

// WithChannelCloseEnqueuer shares the service's worker-close admission
// with relay-disconnect teardown.
func (h *ChannelRelayHandler) WithChannelCloseEnqueuer(enqueuer channelCloseEnqueuer) *ChannelRelayHandler {
	if !nilcheck.IsNilDependency(enqueuer) {
		h.closeDispatcher = enqueuer
	}
	return h
}

// WithTokenValidator wires Bearer-auth support into the relay handler.
// Returns the receiver for chaining at construction time.
func (h *ChannelRelayHandler) WithTokenValidator(v *auth.TokenValidator) *ChannelRelayHandler {
	h.tokenValidator = v
	return h
}

// ServeHTTP upgrades the connection to a multiplexed WebSocket and relays
// channel messages for all channels belonging to the authenticated user.
func (h *ChannelRelayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, err := h.authenticate(r)
	if err != nil {
		writeHTTPAuthError(w, "channel relay", err)
		return
	}

	endpoint, subprotocol := h.endpointAndSubprotocol()
	wsConn, ok := acceptWebSocket(w, r, endpoint, subprotocol, channelwire.WSReadLimit, userSubject(user.ID.String()))
	if !ok {
		return
	}

	// bind has already closed the socket with the reason on any refusal, so
	// there is nothing to report here and nothing acquired to release.
	ctx, cleanupLease, outcome := h.authLease.bind(r.Context(), user, wsConn)
	if outcome != auth.LeaseGranted {
		return
	}
	defer cleanupLease()
	cancel := cleanupLease

	// Each multiplexed WS gets a unique connection ID so multiple connections
	// for the same user (e.g. browser + test helper) can coexist.
	connID := id.Generate()

	// All writes to this websocket go through one sendq drain goroutine,
	// so the hub's per-worker read loop never blocks on this client's
	// socket. See relayWriter for why that matters and why a lagging
	// channel is closed rather than having its frames dropped.
	//
	// No deferred close here: sendq.Writer.run owns that (`defer
	// w.Close()`), and a defer registered at this point would run AFTER
	// the disconnect block below has already closed the socket --
	// discarding the queue strictly after the close frame went out,
	// which reads as a decision but would be an accident of LIFO
	// ordering.
	writer := newRelayWriter(ctx, h.queuePool, func(writeCtx context.Context, msg *leapmuxv1.ChannelMessage) error {
		return channelwire.WriteChannelMessage(writeCtx, wsConn, msg)
	}, cancel, func(channelID string) {
		h.closeShedChannel(user.ID.String(), connID, channelID)
	}, endpoint, user.ID.String(), connID)

	// Register this connection for receiving channel messages of its class.
	h.channelMgr.BindUserForClass(user.ID.String(), connID, h.channelClass, func(msg *leapmuxv1.ChannelMessage) error {
		slog.Debug("relaying channel message to frontend",
			"channel_id", msg.GetChannelId(),
			"endpoint", endpoint,
		)
		return writer.enqueue(msg)
	}, cancel)

	slog.Info("channel relay connected", "user_id", user.ID, "conn_id", connID, "endpoint", endpoint)
	defer func() {
		slog.Info("channel relay disconnected", "user_id", user.ID, "conn_id", connID, "endpoint", endpoint)
		// Stop accepting and discard the backlog BEFORE the socket goes, so
		// no NEW frame starts once teardown has begun (pop refuses after
		// close). It does not join the drain goroutine, so a write already
		// in flight can still be running when wsConn.Close lands below --
		// which is safe rather than merely tolerated: coder/websocket
		// documents every method except Reader/Read as callable
		// concurrently, and Close unblocks goroutines inside the conn.
		// Joining instead would make this defer wait out a wedged client's
		// full write timeout before unbinding, delaying the revocation
		// promptness UnbindUserAndCleanup exists to provide.
		writer.close()
		closed := h.channelMgr.UnbindUserAndCleanup(user.ID.String(), connID)

		for _, cc := range closed {
			slog.Info("channel closed (relay disconnected)",
				"channel_id", cc.ChannelID,
				"worker_id", cc.WorkerID,
				"user_id", user.ID,
			)
		}
		h.closeDispatcher.enqueueChannelCloses(closed)

		_ = wsConn.Close(websocket.StatusNormalClosure, "")
	}()

	// A half-open peer is otherwise invisible on this socket: every bound here
	// fires on a write, and the read loop below simply parks. Its lease counts
	// against the user's cap the whole time.
	//
	// Armed HERE, one statement before the loop that reads: a probe's pong is
	// processed on the read path, so every statement between the two would be a
	// window in which the probe cannot be answered and the loop would disconnect
	// a healthy client for it.
	h.keepalive.StartBesideAReadLoop(ctx, wskeepalive.Probe{Conn: wsConn, Cancel: cancel, Attrs: userSubject(user.ID.String()).logAttrs(endpoint)})

	// Read messages from frontend and route to the correct worker.
	for {
		msg, err := channelwire.ReadChannelMessage(ctx, wsConn)
		if err != nil {
			if ctx.Err() != nil {
				return // Context cancelled.
			}
			slog.Debug("channel relay read error", "user_id", user.ID, "error", err)
			return
		}

		channelID := msg.GetChannelId()
		if channelID == "" {
			slog.Debug("channel relay: message missing channel_id", "user_id", user.ID)
			continue
		}

		// Verify the channel belongs to this user, matches this socket's
		// channel class, and, for delegation bearers, was opened by the same
		// scoped bearer. Otherwise a delegated relay connection could attach
		// to an unrestricted same-user channel by guessing its id.
		_, ok, relayErr := h.channelMgr.UseAuthorizedChannel(
			channelID,
			connID,
			func(info channelmgr.ChannelInfo) bool {
				return info.ChannelClass == h.channelClass && userCanUseChannel(user, info.AuthInfo, info.UserID)
			},
			func(info channelmgr.ChannelInfo) error {
				return h.relayFrontendMessageToWorker(info, msg)
			},
		)
		if !ok {
			// ok=false is authorize failure, dead channel, class mismatch, or
			// refuse-to-bind when the target conn is gone — not authorize-only.
			slog.Debug("channel relay: channel unavailable for user",
				"channel_id", channelID, "user_id", user.ID, "endpoint", endpoint)
			h.answerUnavailableChannel(writer, channelID)
			continue
		}
		if errors.Is(relayErr, errTerminalChannelRelay) {
			closed := h.channelMgr.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
				return info.ChannelClass == h.channelClass && userCanUseChannel(user, info.AuthInfo, info.UserID)
			})
			h.closeDispatcher.enqueueChannelCloses(closed)
		}
	}
}

// closeShedChannel closes, end to end, a channel that connID's relay queue
// shed because it held the most queued bytes. Removing the channel sends its
// close sentinel to the frontend through that same queue, and the dispatcher
// tells the Worker. The predicate matches the connection as well as the
// channel: a tab that reconnected may have rebound the channel to a fresh
// connection, and the shed belongs to the old one.
//
// The relay writer runs this on a goroutine of its own, never inline; see
// newRelayWriter.
func (h *ChannelRelayHandler) closeShedChannel(userID, connID, channelID string) {
	closed := h.channelMgr.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
		return info.ConnID == connID
	})
	for _, cc := range closed {
		slog.Info("channel closed (relay queue shed it)",
			"channel_id", cc.ChannelID,
			"worker_id", cc.WorkerID,
			"user_id", userID,
			"conn_id", connID,
		)
	}
	h.closeDispatcher.enqueueChannelCloses(closed)
}

// answerUnavailableChannel tells this connection that a channel it sent a frame
// for is closed, so the frontend fails the requests on it at once and opens a
// new channel for the next one.
//
// The close that tore the channel down cannot always reach the frontend. A
// worker disconnect sends it only to the relay connection that the channel is
// bound to, and a channel binds at its first frame. A channel opened just before
// its worker went away therefore closed with no connection to tell. A Hub
// restart forgets every channel the same way. Without this answer, each request
// on such a channel waited out its RPC timeout.
//
// The answer is the same for a channel that does not exist and for one that this
// connection may not use, so it reveals nothing about which channel IDs exist.
func (h *ChannelRelayHandler) answerUnavailableChannel(writer *relayWriter, channelID string) {
	if err := writer.enqueue(channelwire.CloseNotification(channelID)); err != nil {
		slog.Debug("channel relay: failed to answer an unavailable channel",
			"channel_id", channelID, "error", err)
	}
}

// relayFrontendMessageToWorker forwards one authorized frontend ciphertext frame
// to the channel's worker: it enforces chunk-reassembly limits, resolves the
// worker connection, and sends. A chunk-protocol violation, an offline worker,
// a broken worker stream, or a worker queue that shed this channel returns
// errTerminalChannelRelay so the read loop tears the channel down; a channel
// with no worker (already gone) is a no-op.
func (h *ChannelRelayHandler) relayFrontendMessageToWorker(info channelmgr.ChannelInfo, msg *leapmuxv1.ChannelMessage) error {
	channelID := info.ChannelID
	workerID := info.WorkerID
	if workerID == "" {
		slog.Debug("channel relay: channel not found", "channel_id", channelID)
		return nil
	}

	slog.Debug("relaying channel message from frontend",
		"worker_id", workerID,
		"channel_id", channelID,
		"ciphertext_len", len(msg.GetCiphertext()),
	)

	if err := h.channelMgr.AdmitFrame(channelID, channelmgr.FrontendToWorker, msg.GetFlags(), len(msg.GetCiphertext())); err != nil {
		slog.Warn("channel relay: chunk validation failed",
			"channel_id", channelID,
			"error", err,
		)
		return errTerminalChannelRelay
	}

	conn := h.workerMgr.ConnForTrustedPath(workerID)
	if conn == nil {
		slog.Warn("channel relay: worker offline",
			"channel_id", channelID, "worker_id", workerID)
		return errTerminalChannelRelay
	}

	target := conn
	if info.ChannelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA {
		mediaConn := conn.MediaConn()
		if mediaConn == nil || mediaConn.ConnID() != info.MediaConnID {
			slog.Warn("channel relay: worker media stream unavailable or replaced",
				"channel_id", channelID, "worker_id", workerID, "expected_media_conn_id", info.MediaConnID)
			return errTerminalChannelRelay
		}
		target = mediaConn
	}

	if err := target.Send(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: msg,
		},
	}); err != nil {
		// workermgr.ErrChannelShed ends this channel only: the Worker's queue
		// shed it because it held the most queued bytes, and the read loop's
		// close of this channel is the same close the shed asks for. Any other
		// error means the Worker connection is gone. Either way the channel
		// ends; unlike the frontend relay there is no documented replay for
		// this direction, and recovery is the frontend reopening the channel.
		slog.Debug("channel relay: failed to relay to worker",
			"channel_id", channelID, "error", err)
		return errTerminalChannelRelay
	}
	return nil
}
