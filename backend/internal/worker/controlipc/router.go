package controlipc

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/service"
	"github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/ctxutil"
)

// LocalDispatcher exposes the dispatcher operation that accepts a local inter-process communication (IPC) response writer.
type LocalDispatcher interface {
	DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter)
}

// CrossWorkerClient sends remote procedure calls (RPCs) through the hub's end-to-end encrypted channel relay.
// The delegation bearer applies to one user and minting worker. The channel pool key contains the target and user.
// CallInner returns an error that the sibling worker's handler answers in-band as a *channelwire.RPCError, which keeps its code.
// StreamInner supplies a controller for revisions and cancellation on the dedicated stream channel.
// Each method takes the whole request, so a relayed call carries the CallSource
// of the tab that made it.
type CrossWorkerClient interface {
	CallInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error)
	StreamInner(ctx context.Context, targetWorkerID string, userID userid.UserID, req *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, bindCtrl func(channel.StreamController)) error
}

// SiblingTunnelOpener opens a tunnel session to one target on a sibling Worker,
// on a channel that the session owns. target.WorkerID identifies the sibling,
// and each connection of the session dials target.Addr and target.Port. The
// caller must Close the session. It is a separate interface from
// CrossWorkerClient, so an implementation of that interface needs no tunnel
// method.
type SiblingTunnelOpener interface {
	OpenTunnelSession(ctx context.Context, userID userid.UserID, target service.TabTunnelTarget) (service.TabTunnelSession, error)
}

// LocalTunnelDialer dials a tunnel target from this Worker's own network, after
// the checks that the Worker's tunnel handlers apply (see
// service.Service.DialLocalTunnel).
type LocalTunnelDialer interface {
	DialLocalTunnel(ctx context.Context, caller channel.Caller, targetAddr string, targetPort uint32) (service.TabTunnelConn, error)
}

// HubClient sends hub requests for the spawning user with a delegation token.
// procedure is the full procedure path of the hub method.
// The hub enforces the token's grant through auth.CeilingFor. A channel.Caller grant here would add an unenforced second authority.
type HubClient interface {
	CallInner(ctx context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error)
}

// HubStreamer forwards a server-streaming hub RPC with the spawning user's delegation token.
// procedure is the stream's address, hubrpc.WatchUserStream for the one stream that the hub serves.
// payload contains the serialized request protobuf. onPayload receives serialized response protobufs.
type HubStreamer interface {
	StreamHub(ctx context.Context, userID userid.UserID, procedure string, payload []byte, onPayload func([]byte) error) error
}

// CallSourceFunc states the source of a call that a tab of this Worker makes to a
// sibling Worker. It returns nil for a call without a source, such as one from a
// quake terminal of the user.
type CallSourceFunc func(ctx context.Context, caller channel.Caller) (*leapmuxv1.CallSource, error)

// LocalStreams releases subscriptions for a synthetic local stream ID.
// Local stream IDs do not reach the channel manager's close callback. ReleaseLocalStream supplies their cleanup.
type LocalStreams interface {
	ReleaseLocalStream(streamID string)
}

// Router dispatches local-IPC requests to the appropriate backend.
//
// Method names are namespaced, and both namespaces address a method by its
// full procedure path:
//   - "worker.<procedure>", such as
//     "worker./leapmux.v1.WorkerAgentService/OpenAgent": the local worker's
//     inner-RPC dispatcher when target_worker_id is empty or this worker's id,
//     and a cross-worker channel for any other id.
//   - "hub.<procedure>", such as "hub./leapmux.v1.WorkspaceService/LocateTab":
//     the hub-bound client, which resolves the procedure through
//     internal/hubrpc. The streamed "hub./ws/userevents"
//     (hubrpc.WatchUserStream) goes through HubStreams instead.
//
// The router never reads a payload to choose the destination.
type Router struct {
	WorkerID        string
	UserID          userid.UserID
	LocalDispatcher LocalDispatcher
	CrossWorker     CrossWorkerClient
	// CallSource states the source of a call that CrossWorker relays, from the
	// rows of this Worker (see service.Service.CallSource). A relayed call needs
	// both fields.
	CallSource CallSourceFunc
	Hub        HubClient
	HubStreams HubStreamer
	Streams    LocalStreams
	// ArtifactRelayRefusal checks the calling tab on the Worker that owns its launch.
	ArtifactRelayRefusal func(context.Context, channel.Caller) *channelwire.RPCError
	// SiblingTunnels opens a tunnel session to a sibling Worker, and
	// LocalTunnels dials a tunnel target from this Worker. A nil one answers
	// Unimplemented for its destination, and leaves the other one working.
	SiblingTunnels SiblingTunnelOpener
	LocalTunnels   LocalTunnelDialer
	// StreamCancellers maps the IPC stream's client_request_id to a
	// streamCancelEntry. StreamInner stores the entry when its stream starts
	// and removes it in a defer when the call returns, on every path, a
	// panicking handler included. The map therefore holds exactly the live
	// streams, and no entry needs a sweep: an old entry is a long stream.
	StreamCancellers sync.Map // string → *streamCancelEntry
}

// streamCancelEntry retains frames before binding and cancels its stream context on retirement.
type streamCancelEntry struct {
	cancel context.CancelFunc
	inbox  channel.StreamInbox
}

// selectsThisWorker reports whether targetWorkerID selects this Worker as the
// destination of a route: an empty id and this Worker's own id select this
// Worker, and any other id selects a sibling Worker. CallInner, StreamInner
// and OpenTunnelSession each select their destination with it.
func (r *Router) selectsThisWorker(targetWorkerID string) bool {
	return targetWorkerID == "" || targetWorkerID == r.WorkerID
}

// CallInner executes a unary inner-RPC.
func (r *Router) CallInner(ctx context.Context, info TokenInfo, method string, payload []byte, targetWorkerID string) (*leapmuxv1.InnerRpcResponse, error) {
	switch ns := namespaceOf(method); ns {
	case namespaceWorker:
		bare := stripNamespace(method)
		if r.selectsThisWorker(targetWorkerID) {
			return r.dispatchLocal(ctx, info, bare, payload), nil
		}
		request, refusal, err := r.relayRequest(ctx, info, bare, payload)
		if refusal != nil {
			return channelwire.NewErrorResponseWithDetails(refusal.Code, refusal.Message, refusal.Domain, refusal.Reason), nil
		}
		if err != nil {
			return nil, err
		}
		out, err := r.CrossWorker.CallInner(ctx, targetWorkerID, r.UserID, request)
		// The sibling's handler answered the call with an error. Keep it
		// in-band with its code, domain, and reason, as dispatchLocal keeps a
		// local handler's: the caller reads a Connect error as a failure to reach the worker.
		if siblingErr, ok := errors.AsType[*channelwire.RPCError](err); ok {
			return channelwire.NewErrorResponseWithDetails(siblingErr.Code, siblingErr.Message, siblingErr.Domain, siblingErr.Reason), nil
		}
		if err != nil {
			return nil, relayError(err)
		}
		return channelwire.NewPayloadResponse(out), nil
	case namespaceHub:
		if r.Hub == nil {
			return nil, connect.Errorf(connect.CodeUnimplemented, "hub client not configured")
		}
		out, err := r.Hub.CallInner(ctx, r.UserID, stripNamespace(method), payload)
		if err != nil {
			if refusal, ok := errors.AsType[*connect.Error](err); ok {
				return channelwire.NewErrorResponse(int32(refusal.Code()), refusal.Message()), nil
			}
			return nil, relayError(err)
		}
		return channelwire.NewPayloadResponse(out), nil
	default:
		return nil, connect.Errorf(connect.CodeInvalidArgument, "unknown method namespace: %s", method)
	}
}

// relayRequest builds the request that a sibling Worker receives: the method, the
// payload, and the source of the call. The source holds the tab of the token that
// made the call, the agents that it acts for, and the Automation run that it belongs
// to. The sibling holds no row for them, and it trusts the source because the Hub
// states that this Worker opened the channel (see
// ChannelOpenRequest.relay_worker_id).
//
// A Quake terminal has no tab. The artifact service requires a tab even
// when the terminal acts for an agent. Otherwise a Quake terminal that the
// user opened states no source, so its call reaches the sibling as the user's own.
//
// A source that this Worker cannot read fails the call. Without its run, a guard of
// the sibling would let a call pass that it must refuse.
func (r *Router) relayRequest(ctx context.Context, info TokenInfo, method string, payload []byte) (*leapmuxv1.InnerRpcRequest, *channelwire.RPCError, error) {
	if r.CrossWorker == nil {
		return nil, nil, connect.Errorf(connect.CodeUnimplemented, "cross-worker client not configured")
	}
	if strings.HasPrefix(method, "/"+leapmuxv1connect.WorkerArtifactServiceName+"/") ||
		method == leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure {
		const domain = leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT
		switch method {
		case leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure,
			leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure:
			return nil, &channelwire.RPCError{Code: int32(codes.PermissionDenied), Domain: domain, Message: "artifact publication requires a local agent or workspace terminal launch"}, nil
		}
		if r.ArtifactRelayRefusal == nil {
			return nil, &channelwire.RPCError{Code: int32(codes.PermissionDenied), Domain: domain, Message: "this Worker cannot verify the calling tab"}, nil
		}
		if refusal := r.ArtifactRelayRefusal(ctx, r.caller(info)); refusal != nil {
			return nil, refusal, nil
		}
	}
	if r.CallSource == nil {
		return nil, nil, connect.Errorf(connect.CodeUnimplemented, "cross-worker client not configured")
	}
	source, err := r.CallSource(ctx, r.caller(info))
	if err != nil {
		return nil, nil, relayError(err)
	}
	return &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload, Source: source}, nil, nil
}

// relayError preserves the Connect error code of a relay failure to reach the
// hub or a sibling worker, such as a channel that cannot open, a streamed hub
// call that fails, or a plain transport error. Callers use these codes to
// distinguish missing resources from unavailable workers. Unary hub Connect
// errors and worker handler errors stay in-band on CallInner instead, so the
// CLI reads them the same way as a direct call.
func relayError(err error) *connect.Error {
	// An established sibling channel can return a wrapped context deadline or
	// transport failure without a Connect code.
	code := connect.CodeOf(err)
	if code == connect.CodeUnknown {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			code = connect.CodeDeadlineExceeded
		case isRelayTransportError(err):
			code = connect.CodeUnavailable
		default:
			code = connect.CodeInternal
		}
	}
	return connect.NewError(code, relayMessage(err)).WithCause(err)
}

func isRelayTransportError(err error) bool {
	return errors.As(err, new(*tunnel.TransportClosedError)) ||
		errors.As(err, new(*net.OpError)) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		websocket.CloseStatus(err) != -1
}

// relayMessage returns the text of err for a new Connect error. The text of a
// Connect error starts with its code, and connect.NewError prints the code in
// front of its message, so the relay carries the Connect error's own message
// instead. The text that a wrapper added stays, because it says which step of
// the relay failed.
func relayMessage(err error) string {
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		return err.Error()
	}
	return strings.Replace(err.Error(), connectErr.Error(), connectErr.Message(), 1)
}

// withLocalStream creates one synthetic stream ID and releases its subscriptions after dispatch.
// Unary and streaming local calls share this lifecycle.
func (r *Router) withLocalStream(info TokenInfo, fn func(streamID string)) {
	streamID := newLocalStreamID(info)
	if r.Streams != nil {
		defer r.Streams.ReleaseLocalStream(streamID)
	}
	fn(streamID)
}

// dispatchLocal collects a same-worker unary response synchronously.
// The handler receives the caller's context, so cancellation stops subprocesses that use exec.CommandContext.
func (r *Router) dispatchLocal(ctx context.Context, info TokenInfo, method string, payload []byte) *leapmuxv1.InnerRpcResponse {
	if r.LocalDispatcher == nil {
		return channelwire.NewErrorResponse(int32(codes.Unimplemented), "local dispatcher not configured")
	}
	collector := &responseCollector{}
	r.withLocalStream(info, func(streamID string) {
		collector.streamID = streamID
		r.LocalDispatcher.DispatchWith(ctx, r.caller(info), &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, collector)
	})
	return collector.toResponse()
}

// StreamInner runs a server-streaming inner RPC. A stream that ends with an
// error that a worker's handler answered in-band returns it as a Connect error
// with the same code, so the caller reads the code that CallInner keeps
// in-band for a unary call.
func (r *Router) StreamInner(ctx context.Context, info TokenInfo, method string, payload []byte, targetWorkerID, clientReqID string, onMsg func(*leapmuxv1.InnerStreamMessage) error) error {
	err := r.streamInner(ctx, info, method, payload, targetWorkerID, clientReqID, onMsg)
	if refusal, ok := errors.AsType[*channelwire.RPCError](err); ok {
		return refusal.ConnectError()
	}
	return err
}

func (r *Router) streamInner(ctx context.Context, info TokenInfo, method string, payload []byte, targetWorkerID, clientReqID string, onMsg func(*leapmuxv1.InnerStreamMessage) error) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	entry := &streamCancelEntry{cancel: cancel}
	defer entry.inbox.Cancel()
	if clientReqID != "" {
		if previous, loaded := r.StreamCancellers.Swap(clientReqID, entry); loaded {
			if old, ok := previous.(*streamCancelEntry); ok {
				old.retire()
			}
		}
		defer r.StreamCancellers.CompareAndDelete(clientReqID, entry)
	}

	switch ns := namespaceOf(method); ns {
	case namespaceWorker:
		bare := stripNamespace(method)
		if r.selectsThisWorker(targetWorkerID) {
			return r.streamLocal(streamCtx, info, bare, payload, entry, onMsg)
		}
		request, refusal, err := r.relayRequest(streamCtx, info, bare, payload)
		if refusal != nil {
			return refusal
		}
		if err != nil {
			return err
		}
		err = r.CrossWorker.StreamInner(streamCtx, targetWorkerID, r.UserID, request, onMsg, func(ctrl channel.StreamController) {
			if !entry.bind(ctrl) {
				ctrl.OnCancel()
			}
		})
		if err != nil {
			var rpcErr *channelwire.RPCError
			if errors.As(err, &rpcErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return relayError(err)
		}
		return nil
	case namespaceHub:
		if r.HubStreams == nil {
			return connect.Errorf(connect.CodeUnimplemented, "hub streamer not configured")
		}
		bare := stripNamespace(method)
		err := r.HubStreams.StreamHub(streamCtx, r.UserID, bare, payload, func(p []byte) error {
			return onMsg(&leapmuxv1.InnerStreamMessage{Payload: p})
		})
		if err != nil {
			// Preserve the hub Connect code on the stream, and turn a plain
			// transport error into CodeInternal with its own message.
			return relayError(err)
		}
		return nil
	default:
		return connect.Errorf(connect.CodeInvalidArgument, "unknown method namespace: %s", method)
	}
}

// OpenTunnelSession opens a tunnel session of the token's process to one
// target, and returns the session with the resolved target, whose WorkerID is
// never empty. The caller must Close the session.
//
// It selects the Worker that dials as every route of the Router selects its
// Worker, with selectsThisWorker: an empty id or this Worker's id selects this
// Worker, and any other id selects the sibling.
//
// A session to this Worker holds no channel: each of its connections is a TCP
// connection that this Worker dials directly, under the caller of the token. A
// session to a sibling holds one dedicated channel.
//
// A target that no dial can use fails with the *channelwire.RPCError of
// service.ValidateTunnelTarget, before any Worker is asked. A failure to open
// the sibling session returns the error of SiblingTunnels unchanged. The
// caller maps each error to the error of its stream (see tunnelConnectError).
func (r *Router) OpenTunnelSession(ctx context.Context, info TokenInfo, target service.TabTunnelTarget) (service.TabTunnelSession, service.TabTunnelTarget, error) {
	if err := service.ValidateTunnelTarget(target.Addr, target.Port); err != nil {
		return nil, service.TabTunnelTarget{}, err
	}
	if r.selectsThisWorker(target.WorkerID) {
		if r.LocalTunnels == nil {
			return nil, service.TabTunnelTarget{}, connect.Errorf(connect.CodeUnimplemented, "local tunnel dialer not configured")
		}
		target.WorkerID = r.WorkerID
		return newLocalTunnelSession(r.LocalTunnels, r.caller(info), target), target, nil
	}
	if r.SiblingTunnels == nil {
		return nil, service.TabTunnelTarget{}, connect.Errorf(connect.CodeUnimplemented, "cross-worker client not configured")
	}
	session, err := r.SiblingTunnels.OpenTunnelSession(ctx, r.UserID, target)
	if err != nil {
		return nil, service.TabTunnelTarget{}, err
	}
	return session, target, nil
}

// localTunnelSession is the service.TabTunnelSession of this Worker. It dials
// each connection with LocalTunnels and holds no channel, so only Close ends
// it.
type localTunnelSession struct {
	dialer LocalTunnelDialer
	caller channel.Caller
	target service.TabTunnelTarget
	// ctx ends on Close. Its Done is the Done of the session.
	ctx    context.Context
	cancel context.CancelFunc
}

func newLocalTunnelSession(dialer LocalTunnelDialer, caller channel.Caller, target service.TabTunnelTarget) *localTunnelSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &localTunnelSession{dialer: dialer, caller: caller, target: target, ctx: ctx, cancel: cancel}
}

// Dial dials the target of the session. The dial ends with ctx and with the
// session, so a session that closed dials nothing, as a session to a sibling
// dials nothing on a closed channel.
func (s *localTunnelSession) Dial(ctx context.Context) (service.TabTunnelConn, error) {
	dialCtx, cancel := ctxutil.WithLinkedCancel(ctx, s.ctx)
	defer cancel()
	return s.dialer.DialLocalTunnel(dialCtx, s.caller, s.target.Addr, s.target.Port)
}

func (s *localTunnelSession) Done() <-chan struct{} { return s.ctx.Done() }

// Close ends the session. It is idempotent and safe from any goroutine. The
// handler of each connection closes its own connection when Done ends.
func (s *localTunnelSession) Close() { s.cancel() }

func (r *Router) streamLocal(ctx context.Context, info TokenInfo, method string, payload []byte, entry *streamCancelEntry, onMsg func(*leapmuxv1.InnerStreamMessage) error) error {
	if r.LocalDispatcher == nil {
		return connect.Errorf(connect.CodeUnimplemented, "local dispatcher not configured")
	}
	var collector *streamCollector
	r.withLocalStream(info, func(streamID string) {
		collector = newStreamCollector(ctx, streamID, onMsg)
		collector.entry = entry
		r.LocalDispatcher.DispatchWith(ctx, r.caller(info), &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload}, collector)
		collector.wait()
		// The HTTP handler closes the stream once this returns. close waits
		// for a frame that a broadcaster still forwards and refuses every
		// later one, so no Send reaches a stream that the handler closes.
		collector.close()
	})
	return collector.outcome()
}

// bind uses the entry that this stream created. A replacement owns a different inbox.
// StreamInbox serializes binding and cancellation. A refused controller needs its own cleanup.
func (entry *streamCancelEntry) bind(ctrl channel.StreamController) bool {
	return entry != nil && entry.inbox.Bind(ctrl)
}

// UpdateStream applies the action of request to the stream that its
// client_request_id identifies: a revision goes to the stream, and a cancel
// retires it. An unknown or empty id is a no-op: the stream already ended, and
// its entry went with it. An update that selects no action fails with
// InvalidArgument, because it states nothing that the router could apply.
//
// A revision waits in the stream's inbox until its controller is ready. An
// inbox that overflows CANCELS the stream, and UpdateStream fails with
// ResourceExhausted. Dropping the frame instead would leave the client believing
// its revision landed, and reading the wrong events for as long as the stream
// lives. The cancel is what makes the loss visible: the client's handle closes,
// and its next update opens a fresh stream that carries the current interest.
func (r *Router) UpdateStream(request *leapmuxv1.UpdateStreamRequest) error {
	clientReqID := request.GetClientRequestId()
	switch action := request.GetAction().(type) {
	case *leapmuxv1.UpdateStreamRequest_Cancel:
		if value, ok := r.StreamCancellers.LoadAndDelete(clientReqID); ok {
			if entry, ok := value.(*streamCancelEntry); ok {
				entry.retire()
			}
		}
		return nil
	case *leapmuxv1.UpdateStreamRequest_Payload:
		value, ok := r.StreamCancellers.Load(clientReqID)
		if !ok {
			return nil
		}
		entry, ok := value.(*streamCancelEntry)
		if !ok {
			return nil
		}
		if err := entry.inbox.Deliver(action.Payload); err != nil {
			entry.retire()
			return connect.NewError(connect.CodeResourceExhausted, err.Error()).WithCause(err)
		}
		return nil
	default:
		return connect.NewError(connect.CodeInvalidArgument, "the update selects neither a revision nor a cancel")
	}
}

// retire ends the stream that entry belongs to. It cancels the inbox, which
// calls OnCancel on a bound controller and refuses a later binding, and then
// cancels the stream's context. The order does not matter for correctness; one
// method keeps the three retirement sites alike.
func (entry *streamCancelEntry) retire() {
	entry.inbox.Cancel()
	entry.cancel()
}

// --- ResponseWriter implementations ---

// responseCollector is a one-shot ResponseWriter for unary calls.
type responseCollector struct {
	streamID string
	mu       sync.Mutex
	resp     *leapmuxv1.InnerRpcResponse
	errSent  *struct {
		code   int32
		msg    string
		domain leapmuxv1.RpcErrorDomain
		reason leapmuxv1.RpcErrorReason
	}
}

func (c *responseCollector) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	c.mu.Lock()
	c.resp = resp
	c.mu.Unlock()
	return nil
}

func (c *responseCollector) SendError(code int32, msg string) error {
	return c.SendErrorWithDetails(code, msg, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (c *responseCollector) SendErrorWithDetails(code int32, msg string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	c.mu.Lock()
	c.errSent = &struct {
		code   int32
		msg    string
		domain leapmuxv1.RpcErrorDomain
		reason leapmuxv1.RpcErrorReason
	}{code: code, msg: msg, domain: domain, reason: reason}
	c.mu.Unlock()
	return nil
}

func (c *responseCollector) SendStream(context.Context, *leapmuxv1.InnerStreamMessage) error {
	return errors.New("unary call cannot stream")
}

func (c *responseCollector) ChannelID() string   { return c.streamID }
func (*responseCollector) MaxPayloadBudget() int { return 0 }
func (*responseCollector) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

func (c *responseCollector) toResponse() *leapmuxv1.InnerRpcResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.errSent != nil {
		return channelwire.NewErrorResponseWithDetails(c.errSent.code, c.errSent.msg, c.errSent.domain, c.errSent.reason)
	}
	if c.resp == nil {
		return &leapmuxv1.InnerRpcResponse{}
	}
	return c.resp
}

// streamCollector forwards stream frames and waits for completion or context cancellation.
// claim gives one caller ownership of the result. settle records that result before it releases wait.
// The result mutex also protects readers that return through context cancellation before settle finishes.
//
// A Worker broadcasts each event from its own goroutine, so several frames can
// arrive at once, and one can arrive while the stream ends. forward hands them
// to onMsg one at a time, because a connect stream takes one Send at a time,
// and close refuses every frame after the stream ended.
type streamCollector struct {
	ctx      context.Context
	onMsg    func(*leapmuxv1.InnerStreamMessage) error
	streamID string
	// Retain the original entry even if another stream reuses its request ID.
	entry *streamCancelEntry

	finished atomic.Bool
	done     chan struct{}

	mu  sync.Mutex
	err error

	// sendMu serializes the calls of onMsg, and closed refuses a frame once
	// streamLocal hands the stream back to its HTTP handler.
	sendMu sync.Mutex
	closed bool
}

// errStreamClosed reports a frame that arrived after its stream ended.
var errStreamClosed = errors.New("the stream ended")

func newStreamCollector(ctx context.Context, streamID string, onMsg func(*leapmuxv1.InnerStreamMessage) error) *streamCollector {
	return &streamCollector{
		ctx:      ctx,
		streamID: streamID,
		onMsg:    onMsg,
		done:     make(chan struct{}),
	}
}

// claim gives the first caller sole ownership of the result.
// That caller must call settle exactly once. claim alone does not release wait.
func (c *streamCollector) claim() bool {
	return c.finished.CompareAndSwap(false, true)
}

// settle records the final error, or nil for success, and releases wait.
// Only the caller that succeeds at claim can call settle.
func (c *streamCollector) settle(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	close(c.done)
}

// outcome returns the recorded error. Explicit cancellation without a final result is a clean close.
func (c *streamCollector) outcome() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *streamCollector) SendResponse(resp *leapmuxv1.InnerRpcResponse) error {
	if !c.claim() {
		return nil
	}
	if resp == nil {
		c.settle(nil)
		return nil
	}
	if err := channelwire.ErrorOf(resp.GetError()); err != nil {
		c.settle(err)
		return nil
	}
	// SendResponse can complete a stream with a final payload. Forward that payload before completion.
	// An empty response carries only the completion signal.
	var outcome error
	if len(resp.GetPayload()) > 0 {
		outcome = c.forward(&leapmuxv1.InnerStreamMessage{
			Payload: resp.GetPayload(),
			End:     true,
		})
	}
	c.settle(outcome)
	return nil
}

func (c *streamCollector) SendError(code int32, msg string) error {
	return c.SendErrorWithDetails(code, msg, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (c *streamCollector) SendErrorWithDetails(code int32, msg string, domain leapmuxv1.RpcErrorDomain, reason leapmuxv1.RpcErrorReason) error {
	if !c.claim() {
		return nil
	}
	c.settle(&channelwire.RPCError{Code: code, Message: msg, Domain: domain, Reason: reason})
	return nil
}

func (c *streamCollector) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	err := c.forward(m)

	// End, error frames, and delivery failures complete the collector, as SendResponse and SendError do.
	streamErr := channelwire.ErrorOf(m.GetError())
	if err != nil || m.GetEnd() || streamErr != nil {
		if c.claim() {
			// Preserve delivery failures on a clean End or data frame. An explicit provider error takes precedence.
			outcome := err
			if streamErr != nil {
				outcome = streamErr
			}
			c.settle(outcome)
		}
	}
	return err
}

// forward hands m to the stream, one frame at a time. It refuses a frame
// that arrives after close.
func (c *streamCollector) forward(m *leapmuxv1.InnerStreamMessage) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if c.closed {
		return errStreamClosed
	}
	return c.onMsg(m)
}

// close refuses every later frame. It takes the send lock, so it returns only
// after a frame in flight finished, and the caller may then close the stream.
func (c *streamCollector) close() {
	c.sendMu.Lock()
	c.closed = true
	c.sendMu.Unlock()
}

func (c *streamCollector) ChannelID() string   { return c.streamID }
func (*streamCollector) MaxPayloadBudget() int { return 0 }

// BindStream installs the controller on this stream's original entry.
// If binding fails, the handler must cancel its context and release its ownership.
func (c *streamCollector) BindStream(ctrl channel.StreamController) (release func(), ok bool) {
	if !c.entry.bind(ctrl) {
		return func() {}, false
	}
	// Capture this inbox so an old release cannot alter a replacement stream.
	return c.entry.inbox.Release, true
}

// wait blocks until the handler settles its result or the request context ends.
// withLocalStream then releases the subscriptions without waiting for the client to close the connection.
func (c *streamCollector) wait() {
	select {
	case <-c.done:
	case <-c.ctx.Done():
		// A local stream inherits the CLI deadline. If it expires here first,
		// the CLI still needs the timeout to stop the work behind the stream.
		if err := c.ctx.Err(); errors.Is(err, context.DeadlineExceeded) && c.claim() {
			c.settle(connect.NewError(connect.CodeDeadlineExceeded, err.Error()).WithCause(err))
		}
	}
}

// --- Method namespacing helpers ---

const (
	namespaceWorker = "worker"
	namespaceHub    = "hub"
)

func namespaceOf(method string) string {
	if i := strings.IndexByte(method, '.'); i > 0 {
		return method[:i]
	}
	return ""
}

func stripNamespace(method string) string {
	if i := strings.IndexByte(method, '.'); i > 0 {
		return method[i+1:]
	}
	return method
}

// newLocalStreamID returns the synthetic stream identity used to key
// per-stream state inside the worker handlers (e.g. the WatchEvents
// watcher cleanup map). The shape is `localipc:<token-id>:<request-id>`
// — token-id is stable for the lifetime of one spawned-process bearer
// (so multiple streams from the same agent share a prefix and log
// correlation works), and request-id is a fresh nanoid per call so
// each stream has its own row in the watcher map.
//
// The id has to be stable for the lifetime of one server-streaming RPC and
// distinct per call: the agent/terminal id gives the first, and the
// per-request suffix keeps every WatchEvents registration its own row.
func newLocalStreamID(info TokenInfo) string {
	return service.LocalIPCStreamPrefix + tokenIdentitySegment(info) + ":" + id.Generate()
}

// tokenIdentitySegment derives a stable, non-empty identifier from a
// TokenInfo. The tab id is preferred (one per spawn, prefixed with
// tab type for readability); fallback is the user id; final fallback
// "anon" never trips because the auth layer always sets at least
// UserID, but is defensive.
func tokenIdentitySegment(info TokenInfo) string {
	switch {
	case info.TabID != "" && info.TabType != leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		return tabTypeWireName(info.TabType) + "-" + info.TabID
	case info.TabID != "":
		return "tab-" + info.TabID
	case !info.UserID.IsZero():
		return "user-" + info.UserID.String()
	default:
		return "anon"
	}
}

// caller is the identity AND authority every LOCAL dispatch runs under.
//
// It narrows the local IPC grant to authscope.DelegationCeiling() via
// channel.LocalIPCCaller so processes running inside agent tabs, terminal tabs,
// or quake terminals (where TabID is empty) have the same ceiling on this
// Worker as on sibling Workers and cannot call SCOPE_WORKER_ADMIN procedures.
//
// The caller also carries the tab of the token that made the call, so a
// handler can stamp it as provenance (see channel.Caller.SourceTabID). The
// token store, not the request, supplies it, so a process cannot claim
// another tab.
func (r *Router) caller(info TokenInfo) channel.Caller {
	c := channel.LocalIPCCaller(r.UserID)
	c.SourceTabID = info.TabID
	c.Agents, c.Run = info.Agents, info.Run
	c.SourceTabType = info.TabType
	if info.TabType == leapmuxv1.TabType_TAB_TYPE_AGENT || info.TabType == leapmuxv1.TabType_TAB_TYPE_TERMINAL {
		c.ControlLaunchID = info.ControlLaunchID
	}
	c.InitiatingWorkerID = r.WorkerID
	return c
}
