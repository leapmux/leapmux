package streamevents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli/control/innerstream"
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
//     then `innerstream.OpenChannel`.
//   - local-IPC: call `ControlIPCService.StreamInner` via `innerstream.OpenLocalIPC`
//     over the per-agent socket.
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

type streamHandle struct {
	*endReason
	stream *innerstream.Stream
}

func (h *streamHandle) Update(req *leapmuxv1.WatchEventsRequest) error {
	// Guard against a trailing Update that races Cancel/Done: once closed,
	// the worker has retired the stream ID and silently drops frames, so surface
	// errHandleClosed instead of letting the caller advance local interest.
	if h.stream.Closed() {
		return errHandleClosed
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal WatchEventsRequest: %w", err)
	}
	if err := h.stream.Send(h.stream.Context(), payload); err != nil {
		if errors.Is(err, innerstream.ErrClosed) {
			return errHandleClosed
		}
		return err
	}
	return nil
}

func (h *streamHandle) Cancel()               { h.stream.Cancel() }
func (h *streamHandle) Done() <-chan struct{} { return h.stream.Done() }

func frameHandler(logger *slog.Logger, transportName string, reason *endReason, deliver func([]byte)) func(*leapmuxv1.InnerStreamMessage) bool {
	return func(msg *leapmuxv1.InnerStreamMessage) bool {
		if rpcErr := msg.GetError(); rpcErr != nil {
			logEndingStreamError(logger, transportName, rpcErr)
			reason.record(channelwire.ErrorOf(rpcErr))
			return true
		}
		if len(msg.GetPayload()) > 0 {
			deliver(msg.GetPayload())
		}
		return msg.GetEnd()
	}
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
	channel innerstream.Channel
	logger  *slog.Logger
}

// NewChannelTransport wraps ch. A nil logger falls back to slog.Default() so the
// transport never nil-derefs when surfacing a malformed frame.
func NewChannelTransport(ch innerstream.Channel, logger *slog.Logger) *ChannelTransport {
	return &ChannelTransport{channel: ch, logger: transportLogger(logger)}
}

func (t *ChannelTransport) open(parentCtx context.Context, method string, payload []byte, deliver func([]byte)) (*streamHandle, error) {
	reason := &endReason{}
	stream, err := innerstream.OpenChannel(parentCtx, t.channel, method, payload, innerstream.Callbacks{
		OnFrame: frameHandler(t.logger, "channel", reason, deliver),
		OnRejected: func(rejErr error) {
			if rpcErr, ok := errors.AsType[*channelwire.RPCError](rejErr); ok {
				logEndingStreamError(t.logger, "channel", &leapmuxv1.RpcError{Code: rpcErr.Code, Message: rpcErr.Message})
			}
			reason.record(rejErr)
		},
		OnClosed: func(closeErr error) {
			if closeErr == nil {
				closeErr = context.Cause(t.channel.Context())
			}
			reason.record(fmt.Errorf("%w: %w", errChannelClosed, closeErr))
		},
	})
	if err != nil {
		return nil, err
	}
	return &streamHandle{endReason: reason, stream: stream}, nil
}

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
	return t.open(parentCtx, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, payload, func(raw []byte) {
		if resp, ok := decodeWatchFrame(t.logger, "channel", raw); ok {
			onFrame(resp)
		}
	})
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
	return t.open(parentCtx, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, payload, func(raw []byte) {
		if evt, ok := decodePrivateFrame(t.logger, "channel", raw); ok && onEvent != nil {
			onEvent(evt)
		}
	})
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

func (t *LocalIPCTransport) open(parentCtx context.Context, method string, payload []byte, transportErrMsg string, deliver func([]byte)) (*streamHandle, error) {
	reason := &endReason{}
	stream, err := innerstream.OpenLocalIPC(parentCtx, t.client, t.targetWorkerID, method, payload, innerstream.Callbacks{
		OnFrame: frameHandler(t.logger, "local-ipc", reason, deliver),
		OnClosed: func(recvErr error) {
			if recvErr == nil {
				return
			}
			t.logger.Error(transportErrMsg, "transport", "local-ipc", "error", recvErr)
			reason.record(recvErr)
		},
	})
	if err != nil {
		return nil, err
	}
	return &streamHandle{endReason: reason, stream: stream}, nil
}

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
	return t.open(parentCtx, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, payload,
		"streamevents: subscription ended with a transport error",
		func(raw []byte) {
			if resp, ok := decodeWatchFrame(t.logger, "local-ipc", raw); ok {
				onFrame(resp)
			}
		})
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
	return t.open(parentCtx, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, payload,
		"streamevents: private stream ended with a transport error",
		func(raw []byte) {
			if evt, ok := decodePrivateFrame(t.logger, "local-ipc", raw); ok && onEvent != nil {
				onEvent(evt)
			}
		})
}
