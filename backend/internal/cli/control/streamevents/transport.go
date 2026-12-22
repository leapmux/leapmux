package streamevents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/tunnel"
)

// errHandleClosed is returned by a Handle method invoked after the stream has
// been cancelled or the transport ended. It tells the caller the revision did
// not land (so it must re-state it later) rather than letting a silently-dropped
// UpdateStream advance local state.
var errHandleClosed = errors.New("streamevents: handle is closed")

// transportLogger returns logger, or slog.Default() when nil, so a transport never
// nil-derefs when surfacing a malformed frame. Shared by both transport constructors.
func transportLogger(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		return slog.Default()
	}
	return logger
}

// decodeWatchFrame unmarshals a stream payload into a WatchEventsResponse, returning
// (resp, true) on success. On failure it logs a warning tagged with transportName and
// returns (nil, false): a frame that doesn't decode is a protocol violation (the worker
// always marshals a valid response), so it is surfaced rather than dropped silently,
// while the caller keeps the stream alive -- one corrupt frame shouldn't tear down an
// otherwise-healthy subscription. The single decode+warn both transports share, so
// their malformed-frame handling can't drift.
func decodeWatchFrame(logger *slog.Logger, transportName string, payload []byte) (*leapmuxv1.WatchEventsResponse, bool) {
	var resp leapmuxv1.WatchEventsResponse
	if err := proto.Unmarshal(payload, &resp); err != nil {
		logger.Warn("streamevents: dropping malformed WatchEvents frame", "transport", transportName, "error", err)
		return nil, false
	}
	return &resp, true
}

func decodePrivateFrame(logger *slog.Logger, transportName string, payload []byte) (*leapmuxv1.WorkerPrivateEvent, bool) {
	var evt leapmuxv1.WorkerPrivateEvent
	if err := proto.Unmarshal(payload, &evt); err != nil {
		logger.Warn("streamevents: dropping malformed WatchWorkerPrivateEvents frame", "transport", transportName, "error", err)
		return nil, false
	}
	return &evt, true
}

// logEndingStreamError reports the error envelope that ended a WatchEvents
// subscription.
//
// A subscription can die on a server-side rejection ("only the worker owner...",
// a permission denial, an oversize/cap violation) rather than on a clean end. The
// envelope carrying that reason used to be received and discarded, so a
// `--follow` consumer just went quiet -- or resubscribed into the same rejection
// forever -- with nothing to diagnose from. The Transport contract signals
// termination through a reason-less `done` channel, so each handle also records
// the reason for Handle.EndErr and Subscription.EndErr. The log keeps it for a
// caller that does not read it, and mirrors both the malformed-frame log above
// and crossworker.Client.StreamInner, which surfaces the identical envelope.
func logEndingStreamError(logger *slog.Logger, transportName string, rpcErr *leapmuxv1.RpcError) {
	logger.Error("streamevents: subscription ended with a server error",
		"transport", transportName, "code", rpcErr.GetCode(), "error", rpcErr.GetMessage())
}

// Handle is a live WatchEvents subscription on one transport stream.
// Revisions ride Update; retirement is Cancel.
//
// EndErr returns the error that ended the stream, or nil while it runs and
// after an end that reported none.
type Handle interface {
	Update(*leapmuxv1.WatchEventsRequest) error
	Cancel()
	Done() <-chan struct{}
	EndErr() error
}

// endReason holds the first error that ended a stream. The goroutine that
// sees the end records it before Done closes, so a caller that waited for
// Done reads it.
type endReason struct {
	mu  sync.Mutex
	err error
}

// record keeps err unless an earlier error ended the stream already. A nil
// err records nothing.
func (r *endReason) record(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
	}
}

// EndErr returns the recorded end error, or nil when none was recorded.
func (r *endReason) EndErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// PrivateStreamHandle is a live WatchWorkerPrivateEvents subscription on one
// transport stream. Unlike WatchEvents, WatchWorkerPrivateEvents is a single
// server-streaming RPC with upfront domain/entity filters and no in-stream
// revisions.
type PrivateStreamHandle interface {
	Cancel()
	Done() <-chan struct{}
	EndErr() error
}

// PrivateTransport opens a filtered WatchWorkerPrivateEvents stream against a
// Worker over either an E2EE tunnel channel or the local control IPC socket.
type PrivateTransport interface {
	OpenWorkerPrivateEvents(ctx context.Context, req *leapmuxv1.WatchWorkerPrivateEventsRequest,
		onEvent func(*leapmuxv1.WorkerPrivateEvent)) (PrivateStreamHandle, error)
}

// Transport abstracts "stream a WatchEvents subscription against
// some backend." Two production wirings exist:
//
//   - hub-bound: open an E2EE channel via `*control.Client.OpenE2EEChannel`,
//     then `SendRPCNoWait` with atomically registered response and stream handlers.
//   - local-IPC: call `ControlIPCService.StreamInner` with method
//     `"worker." + WorkerWatchServiceWatchEventsProcedure` over the per-agent
//     socket.
//
// Both flows decode the same `WatchEventsResponse` payload off the
// wire. Its callers -- `agent messages --follow`, `agent wait`, and `agent send
// --wait` -- write their reconnect logic against this interface, so one
// implementation serves both modes.
type Transport interface {
	// OpenWatchEvents starts a WatchEvents subscription with the
	// given request. onFrame is called once per delivered
	// WatchEventsResponse. The returned Handle sends revisions on
	// the same stream and cancels it when done.
	OpenWatchEvents(ctx context.Context, req *leapmuxv1.WatchEventsRequest,
		onFrame func(*leapmuxv1.WatchEventsResponse)) (Handle, error)
}

// channelLike is the subset of `*tunnel.Channel` Transport needs.
// Pulled into an interface so tests don't need a real Noise_NK
// responder; production wires it to *tunnel.Channel directly.
//
// Close() is deliberately absent: the transport does NOT own the channel's
// lifecycle (see ChannelTransport's doc), so exposing Close here would invite a
// future teardown edit to close a channel a caller still expects to reuse. The
// interface is exactly the subset the transport calls, no more.
type channelLike interface {
	SendRPCNoWait(ctx context.Context, method string, payload []byte, handlers tunnel.RPCHandlers) (uint64, error)
	SendStreamRequest(ctx context.Context, reqID uint64, payload []byte) error
	CancelStream(ctx context.Context, reqID uint64) error
	UnregisterStream(reqID uint64)
	UnregisterPending(reqID uint64)
	Context() context.Context
}

// ChannelTransport runs a WatchEvents subscription over an existing
// E2EE channel. Use this in hub-bound mode where the channel was
// opened via `*control.Client.OpenE2EEChannel`.
//
// The transport does NOT own the channel's lifecycle — callers open
// the channel, hand it in, and close it when they're done with the
// worker (e.g. on snapshot eviction). Multiple revisions on one
// stream are sent via Handle.Update; CancelStream retires it.
type ChannelTransport struct {
	channel channelLike
	logger  *slog.Logger
}

// NewChannelTransport wraps ch. A nil logger falls back to slog.Default() so the
// transport never nil-derefs when surfacing a malformed frame.
func NewChannelTransport(ch channelLike, logger *slog.Logger) *ChannelTransport {
	return &ChannelTransport{channel: ch, logger: transportLogger(logger)}
}

type channelHandle struct {
	*endReason
	ch         channelLike
	reqID      uint64
	ctx        context.Context
	cancel     context.CancelFunc
	done       <-chan struct{}
	cancelled  atomic.Bool
	cancelSent atomic.Bool
}

func (h *channelHandle) sendCancelStream() {
	if h.cancelSent.Swap(true) {
		return
	}
	// Detach from the stream ctx so a Done-raced cancel still reaches the worker.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.ctx), 5*time.Second)
	defer cancel()
	if err := h.ch.CancelStream(ctx, h.reqID); err != nil {
		slog.Debug("channelHandle: CancelStream failed", "error", err)
	}
}

func (h *channelHandle) Update(req *leapmuxv1.WatchEventsRequest) error {
	// A trailing Update after Cancel/Done silently drops on the wire; surface
	// it so the caller knows the revision did not land (see localIPCHandle).
	if h.cancelled.Load() {
		return errHandleClosed
	}
	select {
	case <-h.done:
		return errHandleClosed
	default:
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal WatchEventsRequest: %w", err)
	}
	return h.ch.SendStreamRequest(h.ctx, h.reqID, payload)
}

func (h *channelHandle) Cancel() {
	if h.cancelled.Swap(true) {
		return
	}
	// Stop the local stream before the remote cancellation runs, so a
	// concurrent Update fails immediately and teardown does not wait for
	// CancelStream's round trip.
	h.cancel()
	h.sendCancelStream()
}

func (h *channelHandle) Done() <-chan struct{} { return h.done }

// OpenWatchEvents implements Transport.
func (t *ChannelTransport) OpenWatchEvents(parentCtx context.Context, req *leapmuxv1.WatchEventsRequest,
	onFrame func(*leapmuxv1.WatchEventsResponse),
) (Handle, error) {
	if t.channel == nil {
		return nil, errors.New("nil channel")
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parentCtx)
	// `closed` lets a frame already in flight when teardown runs observe that the
	// subscription has ended and drop itself: the channel demux invokes this cb from
	// its OWN goroutine and releases the channel lock before calling it, so a frame
	// can race teardown.
	var closed atomic.Bool
	reason := &endReason{}
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	reqID, err := t.channel.SendRPCNoWait(ctx, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, payload, tunnel.RPCHandlers{
		Response: respCh,
		Stream: func(msg *leapmuxv1.InnerStreamMessage) {
			if closed.Load() {
				return
			}
			if rpcErr := msg.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "channel", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
				cancel()
				return
			}
			if len(msg.GetPayload()) == 0 {
				if msg.GetEnd() {
					cancel()
				}
				return
			}
			resp, ok := decodeWatchFrame(t.logger, "channel", msg.GetPayload())
			if ok {
				onFrame(resp)
			}
			if msg.GetEnd() {
				cancel()
			}
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	done := make(chan struct{})
	handle := &channelHandle{endReason: reason, ch: t.channel, reqID: reqID, ctx: ctx, cancel: cancel, done: done}
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			if parentCtx.Err() != nil {
				handle.sendCancelStream()
			}
		case <-t.channel.Context().Done():
			reason.record(fmt.Errorf("%w: %w", errChannelClosed, context.Cause(t.channel.Context())))
		case resp := <-respCh:
			if rpcErr := resp.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "channel", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
			}
		}
		closed.Store(true)
		t.channel.UnregisterStream(reqID)
		t.channel.UnregisterPending(reqID)
		cancel()
	}()
	return handle, nil
}

// OpenWorkerPrivateEvents implements PrivateTransport over an E2EE channel.
func (t *ChannelTransport) OpenWorkerPrivateEvents(parentCtx context.Context, req *leapmuxv1.WatchWorkerPrivateEventsRequest,
	onEvent func(*leapmuxv1.WorkerPrivateEvent),
) (PrivateStreamHandle, error) {
	if t.channel == nil {
		return nil, errors.New("nil channel")
	}
	if req == nil {
		req = &leapmuxv1.WatchWorkerPrivateEventsRequest{}
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parentCtx)
	var closed atomic.Bool
	reason := &endReason{}
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	reqID, err := t.channel.SendRPCNoWait(ctx, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, payload, tunnel.RPCHandlers{
		Response: respCh,
		Stream: func(msg *leapmuxv1.InnerStreamMessage) {
			if closed.Load() {
				return
			}
			if rpcErr := msg.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "channel", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
				cancel()
				return
			}
			if len(msg.GetPayload()) == 0 {
				if msg.GetEnd() {
					cancel()
				}
				return
			}
			if evt, ok := decodePrivateFrame(t.logger, "channel", msg.GetPayload()); ok && onEvent != nil {
				onEvent(evt)
			}
			if msg.GetEnd() {
				cancel()
			}
		},
	})
	if err != nil {
		cancel()
		return nil, err
	}
	done := make(chan struct{})
	handle := &channelHandle{endReason: reason, ch: t.channel, reqID: reqID, ctx: ctx, cancel: cancel, done: done}
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			if parentCtx.Err() != nil {
				handle.sendCancelStream()
			}
		case <-t.channel.Context().Done():
			reason.record(fmt.Errorf("%w: %w", errChannelClosed, context.Cause(t.channel.Context())))
		case resp := <-respCh:
			if rpcErr := resp.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "channel", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
			}
		}
		closed.Store(true)
		t.channel.UnregisterStream(reqID)
		t.channel.UnregisterPending(reqID)
		cancel()
	}()
	return handle, nil
}

// errChannelClosed is the end reason of a subscription whose E2EE channel
// closed under it: the hub dropped the relay, or the Worker went away.
var errChannelClosed = errors.New("the channel to the Worker closed")

// LocalIPCTransport runs a WatchEvents subscription via the per-agent
// IPC server's StreamInner method. Used by worker-spawned CLI mode
// (`LEAPMUX_CONTROL_SOCK`). The router on the worker side proxies the
// stream to the appropriate inner-RPC handler.
type LocalIPCTransport struct {
	client leapmuxv1connect.ControlIPCServiceClient
	// targetWorkerID is the worker the WatchEvents subscription is
	// for. Local-IPC routes to the spawning worker by default; this
	// lets `agent messages --follow` direct its subscription to a
	// sibling worker via the router's cross-worker dispatch.
	targetWorkerID string
	logger         *slog.Logger
}

// NewLocalIPCTransport wires the local-IPC client + target. A nil
// logger falls back to slog.Default() so a malformed frame is never nil-deref.
func NewLocalIPCTransport(client leapmuxv1connect.ControlIPCServiceClient, targetWorkerID string, logger *slog.Logger) *LocalIPCTransport {
	return &LocalIPCTransport{client: client, targetWorkerID: targetWorkerID, logger: transportLogger(logger)}
}

type localIPCHandle struct {
	*endReason
	client      leapmuxv1connect.ControlIPCServiceClient
	clientReqID string
	ctx         context.Context
	cancel      context.CancelFunc
	done        <-chan struct{}
	cancelled   atomic.Bool
}

func (h *localIPCHandle) Update(req *leapmuxv1.WatchEventsRequest) error {
	// Guard against a trailing Update that races Cancel/Done: once cancelled
	// the worker side has retired the clientReqID and the router silently drops
	// the frame while returning nil — so without this the caller would advance
	// its local interest believing the revision landed, and never re-state it.
	// Return a non-nil error so the caller treats the revision as unsent.
	if h.cancelled.Load() {
		return errHandleClosed
	}
	select {
	case <-h.done:
		return errHandleClosed
	default:
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal WatchEventsRequest: %w", err)
	}
	_, err = h.client.UpdateStream(h.ctx, &leapmuxv1.UpdateStreamRequest{
		ClientRequestId: h.clientReqID,
		Action:          &leapmuxv1.UpdateStreamRequest_Payload{Payload: payload},
	})
	return err
}

func (h *localIPCHandle) Cancel() {
	if h.cancelled.Swap(true) {
		return
	}
	// Stop the local stream before the remote cancellation can end it. Its
	// receive loop must recognize this shutdown even while cleanup waits.
	h.cancel()
	// Detach from ctx so a cancelled stream still retires the worker stream.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(h.ctx), 5*time.Second)
	defer cancel()
	if _, err := h.client.UpdateStream(ctx, &leapmuxv1.UpdateStreamRequest{
		ClientRequestId: h.clientReqID,
		Action:          &leapmuxv1.UpdateStreamRequest_Cancel{Cancel: &leapmuxv1.StreamCancel{}},
	}); err != nil {
		slog.Debug("localIPCHandle.Cancel failed", "error", err)
	}
}

func (h *localIPCHandle) Done() <-chan struct{} { return h.done }

// OpenWatchEvents implements Transport.
func (t *LocalIPCTransport) OpenWatchEvents(parentCtx context.Context, req *leapmuxv1.WatchEventsRequest,
	onFrame func(*leapmuxv1.WatchEventsResponse),
) (Handle, error) {
	if t.client == nil {
		return nil, errors.New("nil ControlIPCService client")
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	// Unique across processes, not only within this one: every CLI process that
	// runs under one agent or terminal shares the router of that tab's control
	// socket, which keys a stream by this id, and a reused id would retire
	// another process's stream.
	clientReqID := id.Generate()
	ctx, cancel := context.WithCancel(parentCtx)
	stream, err := t.client.StreamInner(ctx, &leapmuxv1.StreamInnerRequest{
		Method:          "worker." + leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure,
		Payload:         payload,
		TargetWorkerId:  t.targetWorkerID,
		ClientRequestId: clientReqID,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	reason := &endReason{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer func() { _ = stream.Close() }()
		for {
			msg, err := stream.Receive()
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					break
				}
				t.logger.Error("streamevents: subscription ended with a transport error",
					"transport", "local-ipc", "error", err)
				reason.record(err)
				return
			}
			env := msg
			if rpcErr := env.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "local-ipc", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
				return
			}
			if len(env.GetPayload()) == 0 {
				if env.GetEnd() {
					return
				}
				continue
			}
			resp, ok := decodeWatchFrame(t.logger, "local-ipc", env.GetPayload())
			if !ok {
				continue
			}
			onFrame(resp)
			if env.GetEnd() {
				return
			}
		}
	}()
	return &localIPCHandle{
		endReason:   reason,
		client:      t.client,
		clientReqID: clientReqID,
		ctx:         ctx,
		cancel:      cancel,
		done:        done,
	}, nil
}

// OpenWorkerPrivateEvents implements PrivateTransport over local control IPC.
func (t *LocalIPCTransport) OpenWorkerPrivateEvents(parentCtx context.Context, req *leapmuxv1.WatchWorkerPrivateEventsRequest,
	onEvent func(*leapmuxv1.WorkerPrivateEvent),
) (PrivateStreamHandle, error) {
	if t.client == nil {
		return nil, errors.New("nil ControlIPCService client")
	}
	if req == nil {
		req = &leapmuxv1.WatchWorkerPrivateEventsRequest{}
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	clientReqID := id.Generate()
	ctx, cancel := context.WithCancel(parentCtx)
	stream, err := t.client.StreamInner(ctx, &leapmuxv1.StreamInnerRequest{
		Method:          "worker." + leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
		Payload:         payload,
		TargetWorkerId:  t.targetWorkerID,
		ClientRequestId: clientReqID,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	reason := &endReason{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		defer func() { _ = stream.Close() }()
		for {
			msg, err := stream.Receive()
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					break
				}
				t.logger.Error("streamevents: private stream ended with a transport error",
					"transport", "local-ipc", "error", err)
				reason.record(err)
				return
			}
			if rpcErr := msg.GetError(); rpcErr != nil {
				logEndingStreamError(t.logger, "local-ipc", rpcErr)
				reason.record(channelwire.ErrorOf(rpcErr))
				return
			}
			if len(msg.GetPayload()) == 0 {
				if msg.GetEnd() {
					return
				}
				continue
			}
			if evt, ok := decodePrivateFrame(t.logger, "local-ipc", msg.GetPayload()); ok && onEvent != nil {
				onEvent(evt)
			}
			if msg.GetEnd() {
				return
			}
		}
	}()
	return &localIPCHandle{
		endReason:   reason,
		client:      t.client,
		clientReqID: clientReqID,
		ctx:         ctx,
		cancel:      cancel,
		done:        done,
	}, nil
}
