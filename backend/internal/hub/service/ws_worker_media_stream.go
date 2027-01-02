package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/nilcheck"
	"github.com/leapmux/leapmux/internal/wskeepalive"
)

// WorkerMediaStreamHandler authenticates and serves the worker's dedicated
// /ws/worker-media WebSocket stream. Media connections attach to an already
// registered control Conn by exact worker_conn_id and draw outbound send memory
// from an isolated worker media pool.
type WorkerMediaStreamHandler struct {
	connector       *WorkerConnectorService
	queuePool       *sendq.Pool
	closeDispatcher channelCloseEnqueuer
	keepalive       wskeepalive.Pace
}

// NewWorkerMediaStreamHandler constructs the /ws/worker-media handler.
func NewWorkerMediaStreamHandler(connector *WorkerConnectorService, queuePool *sendq.Pool) *WorkerMediaStreamHandler {
	if connector == nil {
		panic("service: WorkerMediaStreamHandler requires a connector")
	}
	if queuePool == nil {
		panic("service: WorkerMediaStreamHandler requires a queue pool")
	}
	return &WorkerMediaStreamHandler{
		connector:       connector,
		queuePool:       queuePool,
		closeDispatcher: newWorkerCloseDispatcher(connector.workerMgr),
		keepalive:       wskeepalive.Production(),
	}
}

// WithChannelCloseEnqueuer shares the Hub's channel-close dispatcher so media
// teardown sends ChannelCloseNotification over the live control stream.
func (h *WorkerMediaStreamHandler) WithChannelCloseEnqueuer(enqueuer channelCloseEnqueuer) *WorkerMediaStreamHandler {
	if !nilcheck.IsNilDependency(enqueuer) {
		h.closeDispatcher = enqueuer
	}
	return h
}

func (h *WorkerMediaStreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	socket := workerSocket{endpoint: endpointWorkerMedia, subprotocol: channelwire.WSSubprotocolWorkerMediaStream, keepalive: h.keepalive}
	h.connector.serveWorkerSocket(w, r, socket, func(worker *store.Worker, stream *wsWorkerStream) error {
		return h.serveMediaStream(r.Context(), worker, stream)
	})
}

func (h *WorkerMediaStreamHandler) receiveMediaHello(ctx context.Context, stream *wsWorkerStream) (*leapmuxv1.WorkerMediaHello, error) {
	type helloResult struct {
		hello *leapmuxv1.WorkerMediaHello
		err   error
	}
	resCh := make(chan helloResult, 1)
	go func() {
		hello, err := stream.ReceiveMediaHello()
		resCh <- helloResult{hello: hello, err: err}
	}()
	timer := h.connector.clock.NewTimer(workerHelloTimeout, workerHelloTimerTag)
	defer timer.Stop(workerHelloTimerTag)
	select {
	case res := <-resCh:
		if workerClosedStream(res.err) {
			return nil, nil
		}
		if res.err != nil {
			return nil, res.err
		}
		if res.hello.GetWorkerConnId() == 0 {
			return nil, refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, errors.New("worker_conn_id is required in WorkerMediaHello"))
		}
		return res.hello, nil
	case <-timer.C:
		return nil, refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonHelloTimeout, fmt.Errorf("the worker sent no media hello within %s", workerHelloTimeout))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *WorkerMediaStreamHandler) serveMediaStream(reqCtx context.Context, worker *store.Worker, stream *wsWorkerStream) error {
	connCtx, cancelConnCause := context.WithCancelCause(reqCtx)
	cancelConn := func() { cancelConnCause(nil) }
	defer cancelConn()

	hello, err := h.receiveMediaHello(connCtx, stream)
	if err != nil {
		slog.Warn("worker media stream ended before a valid hello", "worker_id", worker.ID, "reason", err)
		return err
	}
	if hello == nil {
		slog.Info("worker closed the media stream before its hello", "worker_id", worker.ID)
		return nil
	}

	workerConnID := hello.GetWorkerConnId()
	var mediaConn *workermgr.Conn
	var pump *workermgr.SendPump
	mediaConn, pump = workermgr.NewMediaConn(connCtx, cancelConn, workermgr.MediaConnConfig{
		WorkerID: worker.ID,
		Owner:    worker.RegisteredBy,
		Pool:     h.queuePool,
		Write:    stream.Send,
		OnChannelShed: func(channelID string) {
			h.closeMediaChannel(worker.ID, mediaConn.ConnID(), "", channelID)
		},
	})

	replaced, err := h.connector.workerMgr.AttachMediaConn(worker.ID, workerConnID, mediaConn)
	if err != nil {
		switch {
		case errors.Is(err, workermgr.ErrRegistryFenced):
			return refuseWorkerStream(websocket.StatusServiceRestart, channelwire.WorkerCloseReasonHubShuttingDown, err)
		case errors.Is(err, workermgr.ErrMediaControlConnMismatch):
			return refuseWorkerStream(websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonMediaConnMismatch, err)
		default:
			return refuseWorkerStream(websocket.StatusInternalError, channelwire.WorkerCloseReasonHubInternalError, err)
		}
	}

	// Single teardown defer preserves exact detach -> drain -> fence -> channel
	// cleanup ordering. Only channels pinned to this mediaConn.ConnID() close;
	// control channels and any replacement media connection stay untouched.
	defer func() {
		h.connector.workerMgr.DetachMediaConn(worker.ID, workerConnID, mediaConn)
		_ = pump.Drain()
		mediaConn.Fence()
		h.closeMediaConnChannels(worker.ID, mediaConn.ConnID())
	}()

	if replaced != nil {
		h.closeMediaConnChannels(worker.ID, replaced.ConnID())
	}

	received := startWorkerReceivePump(connCtx, stream)
	stream.startLiveness(connCtx, func() { cancelConnCause(errWorkerStoppedAnsweringPings) }, nil)

	slog.Info("worker media stream connected", "worker_id", worker.ID, "worker_conn_id", workerConnID, "media_conn_id", mediaConn.ConnID())
	var exitReason string
	defer func() {
		if exitReason == "" {
			exitReason = "handler returned without classifying its exit"
		}
		slog.Info("worker media stream disconnected",
			"worker_id", worker.ID,
			"worker_conn_id", workerConnID,
			"media_conn_id", mediaConn.ConnID(),
			"reason", exitReason)
	}()

	for {
		select {
		case result := <-received:
			if result.err != nil {
				if _, ok := errors.AsType[*workerStreamRefusal](result.err); ok {
					exitReason = fmt.Sprintf("invalid worker media message: %v", result.err)
					return result.err
				}
				exitReason = streamEndReason(result.err)
				return nil
			}
			if err := h.processMediaMessage(worker.ID, mediaConn.ConnID(), result.msg); err != nil {
				exitReason = fmt.Sprintf("invalid worker media message: %v", err)
				return refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, err)
			}

		case <-pump.Ready():
			if err := pump.DrainTurn(); err != nil {
				if connCtx.Err() != nil {
					exitReason = connectionEndReason(reqCtx, connCtx)
				} else {
					exitReason = "outbound media queue gave up (see preceding writer warning)"
				}
				return nil
			}

		case <-connCtx.Done():
			exitReason = connectionEndReason(reqCtx, connCtx)
			return nil
		}
	}
}

func (h *WorkerMediaStreamHandler) processMediaMessage(workerID string, mediaConnID uint64, msg *leapmuxv1.ConnectRequest) error {
	chMsg := msg.GetChannelMessageResp()
	if chMsg == nil {
		return errors.New("worker media stream accepts only channel messages")
	}
	if h.connector.channelMgr == nil {
		return nil
	}
	if channelwire.IsCloseNotification(chMsg) {
		h.connector.channelMgr.CloseByIDIf(chMsg.GetChannelId(), func(info channelmgr.ChannelInfo) bool {
			return info.WorkerID == workerID &&
				info.ChannelClass == leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA &&
				info.MediaConnID == mediaConnID
		})
		return nil
	}
	matched, connID, err := h.connector.channelMgr.RelayWorkerMessageForClass(chMsg, workerID, leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA, mediaConnID)
	if !matched {
		logUnmatchedWorkerFrame(h.connector.channelMgr, endpointWorkerMedia, workerID, chMsg.GetChannelId())
		return nil
	}
	if err != nil {
		slog.Warn("channel relay: fatal worker-to-frontend media failure",
			"worker_id", workerID,
			"channel_id", chMsg.GetChannelId(),
			"error", err,
		)
		h.closeMediaChannel(workerID, mediaConnID, connID, chMsg.GetChannelId())
	}
	return nil
}

// logUnmatchedWorkerFrame reports a frame that a worker sent on endpoint for a channel
// that the connection does not own. A close always races with the frames that the
// worker already sent, so a frame for a channel that no longer exists is ordinary. A
// frame for a live channel of another connection or class is a fault of the worker.
func logUnmatchedWorkerFrame(channels *channelmgr.Manager, endpoint, workerID, channelID string) {
	level, message := slog.LevelDebug, "channel relay: dropped a frame of a worker for a closed channel"
	if channels.Exists(channelID) {
		level, message = slog.LevelWarn, "channel relay: worker sent a frame for a channel that its connection does not own"
	}
	slog.Log(context.Background(), level, message,
		"worker_id", workerID, "endpoint", endpoint, "channel_id", channelID)
}

func (h *WorkerMediaStreamHandler) closeMediaChannel(workerID string, mediaConnID uint64, connID, channelID string) {
	if h.connector.channelMgr == nil {
		return
	}
	closed := h.connector.channelMgr.CloseByIDIf(channelID, func(info channelmgr.ChannelInfo) bool {
		if info.WorkerID != workerID ||
			info.ChannelClass != leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA ||
			info.MediaConnID != mediaConnID {
			return false
		}
		return connID == "" || info.ConnID == connID
	})
	if len(closed) > 0 {
		h.closeDispatcher.enqueueChannelCloses(closed)
	}
}

func (h *WorkerMediaStreamHandler) closeMediaConnChannels(workerID string, mediaConnID uint64) {
	if h.connector.channelMgr == nil {
		return
	}
	closed := h.connector.channelMgr.UnregisterByMediaConn(workerID, mediaConnID)
	if len(closed) > 0 {
		slog.Info("closed media channels for disconnected worker media stream",
			"worker_id", workerID,
			"media_conn_id", mediaConnID,
			"count", len(closed),
		)
		h.closeDispatcher.enqueueChannelCloses(closed)
	}
}
