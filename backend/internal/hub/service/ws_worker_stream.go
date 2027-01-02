package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/wskeepalive"
)

// WorkerStreamHandler authenticates and serves the worker's WebSocket stream.
type WorkerStreamHandler struct {
	connector *WorkerConnectorService
	keepalive wskeepalive.Pace
}

func NewWorkerStreamHandler(connector *WorkerConnectorService) *WorkerStreamHandler {
	if connector == nil {
		panic("service: WorkerStreamHandler requires a connector")
	}
	return &WorkerStreamHandler{connector: connector, keepalive: wskeepalive.Production()}
}

func (h *WorkerStreamHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	socket := workerSocket{endpoint: endpointWorker, subprotocol: channelwire.WSSubprotocolWorkerStream, keepalive: h.keepalive}
	h.connector.serveWorkerSocket(w, r, socket, func(worker *store.Worker, stream *wsWorkerStream) error {
		return h.connector.serveWorkerStream(r.Context(), worker, stream)
	})
}

// workerSocket describes one of the two WebSockets that a Worker opens to the Hub.
type workerSocket struct {
	endpoint    string
	subprotocol string
	keepalive   wskeepalive.Pace
}

// serveWorkerSocket authenticates a Worker, upgrades its request, and runs serve on the
// stream. It closes the WebSocket with the refusal that serve returns. Both sockets of a
// Worker use it, so they cannot differ in whom they refuse.
func (s *WorkerConnectorService) serveWorkerSocket(
	w http.ResponseWriter,
	r *http.Request,
	socket workerSocket,
	serve func(*store.Worker, *wsWorkerStream) error,
) {
	worker, err := auth.AuthenticateWorkerBearer(r.Context(), s.store, s.hasher, r.Header.Get("Authorization"))
	deleted := errors.Is(err, auth.ErrWorkerDeleted)
	if err != nil && !deleted {
		if auth.IsWorkerCredentialError(err) {
			http.Error(w, err.Error(), http.StatusUnauthorized)
		} else {
			slog.Error("failed to authenticate worker stream", "endpoint", socket.endpoint, "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}
		return
	}
	subject := workerSubject("")
	if worker != nil {
		subject = workerSubject(worker.ID)
	}
	w.Header().Set(channelwire.WorkerHubAuthorityHeader, s.hubAuthorityID)
	conn, ok := acceptWebSocket(w, r, socket.endpoint, socket.subprotocol, channelwire.WorkerStreamReadLimit, subject)
	if !ok {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	if deleted {
		// A retained deleted row proves that this Hub removed the Worker.
		// Unknown tokens receive HTTP 401 before the upgrade: a proxy or a
		// restored Hub must not make the Worker destroy its own identity.
		// A permanent close after the upgrade states the Hub's decision.
		slog.Info("refusing a deleted worker's stream", "endpoint", socket.endpoint, "reason", channelwire.WorkerCloseReasonDeleted)
		closeWorkerStream(conn, refuseWorkerStream(websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonDeleted, err))
		return
	}
	err = serve(worker, &wsWorkerStream{conn: conn, ctx: r.Context(), socket: socket, subject: subject})
	closeWorkerStream(conn, err)
}

func closeWorkerStream(conn *websocket.Conn, err error) {
	if refusal, ok := errors.AsType[*workerStreamRefusal](err); ok {
		_ = conn.Close(refusal.status, refusal.reason)
	} else {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}
}

// wsWorkerStream is the message stream on one WebSocket of a Worker.
type wsWorkerStream struct {
	conn    *websocket.Conn
	ctx     context.Context
	socket  workerSocket
	subject wsSubject
}

func (s *wsWorkerStream) read(msg proto.Message) error {
	err := channelwire.ReadProtoFrame(s.ctx, s.conn, msg)
	if errors.Is(err, channelwire.ErrMalformedFrame) {
		return refuseWorkerStream(websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage, err)
	}
	return err
}

func (s *wsWorkerStream) Receive() (*leapmuxv1.ConnectRequest, error) {
	msg := &leapmuxv1.ConnectRequest{}
	if err := s.read(msg); err != nil {
		return nil, err
	}
	return msg, nil
}

// ReceiveMediaHello reads the first message of a media stream. It has its own type, so
// Receive cannot read it.
func (s *wsWorkerStream) ReceiveMediaHello() (*leapmuxv1.WorkerMediaHello, error) {
	msg := &leapmuxv1.WorkerMediaHello{}
	if err := s.read(msg); err != nil {
		return nil, err
	}
	return msg, nil
}

func (s *wsWorkerStream) Send(ctx context.Context, msg *leapmuxv1.ConnectResponse) error {
	return channelwire.WriteProtoFrame(ctx, s.conn, msg)
}

func (s *wsWorkerStream) startLiveness(ctx context.Context, cancel func(), onAnswer func()) {
	s.socket.keepalive.StartBesideAReadLoop(ctx, wskeepalive.Probe{
		Conn:     s.conn,
		Cancel:   cancel,
		OnAnswer: onAnswer,
		Attrs:    s.subject.logAttrs(s.socket.endpoint),
	})
}
