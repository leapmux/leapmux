// Package innerstream provides a raw-frame dual-transport adapter for
// bidirectional inner RPC streams over an E2EE tunnel channel or the local
// control IPC socket.
package innerstream

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/tunnel"
)

// DefaultCancelTimeout bounds the remote cancel RPC sent when Callbacks does
// not specify a positive CancelTimeout.
const DefaultCancelTimeout = 5 * time.Second

// ErrClosed is returned by Send after the stream has been canceled or ended.
var ErrClosed = errors.New("innerstream: stream is closed")

// Channel is the subset of *tunnel.Channel that OpenChannel uses.
//
// Close is deliberately absent: Stream does not own the channel lifecycle.
type Channel interface {
	SendRPCNoWait(ctx context.Context, method string, payload []byte, handlers tunnel.RPCHandlers) (uint64, error)
	SendStreamRequest(ctx context.Context, reqID uint64, payload []byte) error
	CancelStream(ctx context.Context, reqID uint64) error
	UnregisterStream(reqID uint64)
	UnregisterPending(reqID uint64)
	Context() context.Context
}

// Callbacks receives inbound stream frames and lifecycle notifications.
//
// All fields are optional. OnFrame runs for each non-nil inbound frame;
// returning true tells Stream that the frame ended the stream remotely (for
// example, an in-band RpcError or End: true) so Stream finishes locally
// without sending a redundant remote cancel.
type Callbacks struct {
	OnFrame func(msg *leapmuxv1.InnerStreamMessage) (ended bool)
	// OnRejected runs on a channel stream when tunnel.Channel rejects the
	// stream locally before or during streaming.
	OnRejected func(err error)
	// OnClosed runs when the underlying transport closes before OnFrame ended
	// the stream. On a channel stream, err is the close error from
	// tunnel.Channel.StreamClosed. On local IPC, err is nil on clean io.EOF
	// and non-nil on a receive error when the stream was not canceled locally.
	OnClosed func(err error)
	// OnCancel runs when parentCtx cancels before the stream ends.
	OnCancel func(err error)
	// CancelTimeout bounds the remote cancel RPC on local or parentCtx
	// cancellation. Defaults to DefaultCancelTimeout when <= 0.
	CancelTimeout time.Duration
}

// Stream is a live raw-frame inner RPC stream over either a tunnel channel or
// the local control IPC socket.
type Stream struct {
	ctx           context.Context
	cancel        context.CancelFunc
	cancelBaseCtx context.Context
	cancelTimeout time.Duration
	done          chan struct{}

	sendFn         func(ctx context.Context, payload []byte) error
	cancelRemoteFn func(ctx context.Context) error

	closed       atomic.Bool
	remoteClosed atomic.Bool
	cancelled    atomic.Bool
	cancelSent   atomic.Bool
}

func newStream(parentCtx context.Context, cancelTimeout time.Duration) *Stream {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if cancelTimeout <= 0 {
		cancelTimeout = DefaultCancelTimeout
	}
	ctx, cancel := context.WithCancel(parentCtx)
	return &Stream{
		ctx:           ctx,
		cancel:        cancel,
		cancelBaseCtx: parentCtx,
		cancelTimeout: cancelTimeout,
		done:          make(chan struct{}),
	}
}

// OpenChannel starts an inner RPC stream over ch for bare procedure method.
//
// It omits tunnel.RPCHandlers.Response so tunnel.Channel routes unary Worker
// refusals through Stream in frame arrival order, local channel rejections
// through StreamRejected, and channel closure through StreamClosed after
// draining queued frames.
func OpenChannel(parentCtx context.Context, ch Channel, method string, payload []byte, cb Callbacks) (*Stream, error) {
	if ch == nil {
		return nil, errors.New("nil channel")
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	s := newStream(parentCtx, cb.CancelTimeout)
	var reqID uint64
	s.sendFn = func(sendCtx context.Context, framePayload []byte) error {
		return ch.SendStreamRequest(sendCtx, reqID, framePayload)
	}
	s.cancelRemoteFn = func(cancelCtx context.Context) error {
		return ch.CancelStream(cancelCtx, reqID)
	}

	var cancelNotifyOnce sync.Once
	notifyCancel := func(err error) {
		if cb.OnCancel == nil {
			return
		}
		cancelNotifyOnce.Do(func() { cb.OnCancel(err) })
	}

	var err error
	reqID, err = ch.SendRPCNoWait(s.ctx, method, payload, tunnel.RPCHandlers{
		Stream: func(msg *leapmuxv1.InnerStreamMessage) {
			if msg == nil || s.closed.Load() {
				return
			}
			if cb.OnFrame != nil && cb.OnFrame(msg) {
				s.finishRemote()
			}
		},
		StreamRejected: func(rejErr error) {
			s.remoteClosed.Store(true)
			if !s.closed.Swap(true) && cb.OnRejected != nil {
				cb.OnRejected(rejErr)
			}
			s.cancel()
		},
		StreamClosed: func(closeErr error) {
			s.remoteClosed.Store(true)
			if !s.closed.Swap(true) {
				if parentCtx.Err() != nil {
					notifyCancel(parentCtx.Err())
				} else if cb.OnClosed != nil {
					cb.OnClosed(closeErr)
				}
			}
			s.cancel()
		},
	})
	if err != nil {
		s.cancel()
		return nil, err
	}

	go func() {
		defer close(s.done)
		defer s.cancel()
		<-s.ctx.Done()
		if parentCtx.Err() != nil && !s.remoteClosed.Load() {
			s.closed.Store(true)
			s.sendRemoteCancel()
			notifyCancel(parentCtx.Err())
		}
		s.closed.Store(true)
		ch.UnregisterStream(reqID)
		ch.UnregisterPending(reqID)
	}()

	return s, nil
}

// OpenLocalIPC starts an inner RPC stream over client for bare procedure
// method ("worker." is prepended for ControlIPCService.StreamInner).
func OpenLocalIPC(parentCtx context.Context, client leapmuxv1connect.ControlIPCServiceClient, targetWorkerID, method string, payload []byte, cb Callbacks) (*Stream, error) {
	if client == nil {
		return nil, errors.New("nil ControlIPCService client")
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	// Unique across processes, not only within this one: every CLI process that
	// runs under one agent or terminal shares the router of that tab's control
	// socket, which keys a stream by this ID.
	clientReqID := id.Generate()
	s := newStream(parentCtx, cb.CancelTimeout)
	ipcStream, err := client.StreamInner(s.ctx, &leapmuxv1.StreamInnerRequest{
		Method:          "worker." + method,
		Payload:         payload,
		TargetWorkerId:  targetWorkerID,
		ClientRequestId: clientReqID,
	})
	if err != nil {
		s.cancel()
		return nil, err
	}

	s.sendFn = func(sendCtx context.Context, framePayload []byte) error {
		_, err := client.UpdateStream(sendCtx, &leapmuxv1.UpdateStreamRequest{
			ClientRequestId: clientReqID,
			Action:          &leapmuxv1.UpdateStreamRequest_Payload{Payload: framePayload},
		})
		return err
	}
	s.cancelRemoteFn = func(cancelCtx context.Context) error {
		_, err := client.UpdateStream(cancelCtx, &leapmuxv1.UpdateStreamRequest{
			ClientRequestId: clientReqID,
			Action:          &leapmuxv1.UpdateStreamRequest_Cancel{Cancel: &leapmuxv1.StreamCancel{}},
		})
		return err
	}

	go func() {
		defer close(s.done)
		defer s.cancel()
		defer func() { _ = ipcStream.Close() }()
		for {
			msg, recvErr := ipcStream.Receive()
			if recvErr != nil {
				if errors.Is(recvErr, io.EOF) {
					s.remoteClosed.Store(true)
					if !s.closed.Swap(true) && cb.OnClosed != nil {
						cb.OnClosed(nil)
					}
					return
				}
				if s.ctx.Err() != nil {
					if parentCtx.Err() != nil && !s.closed.Swap(true) && cb.OnCancel != nil {
						cb.OnCancel(parentCtx.Err())
					}
					return
				}
				s.remoteClosed.Store(true)
				if !s.closed.Swap(true) && cb.OnClosed != nil {
					cb.OnClosed(recvErr)
				}
				return
			}
			if msg == nil || s.closed.Load() {
				continue
			}
			if cb.OnFrame != nil && cb.OnFrame(msg) {
				s.remoteClosed.Store(true)
				s.closed.Store(true)
				return
			}
			if s.closed.Load() {
				return
			}
		}
	}()

	return s, nil
}

// Context returns the stream's cancellable context, which cancels when the
// stream ends remotely, when Cancel is called, or when parentCtx cancels.
func (s *Stream) Context() context.Context { return s.ctx }

// Done is closed when the stream's transport lifecycle has finished.
func (s *Stream) Done() <-chan struct{} { return s.done }

// Closed reports whether the stream has been canceled or ended.
func (s *Stream) Closed() bool {
	if s.closed.Load() {
		return true
	}
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Send delivers a client-to-worker payload frame on the open stream. It returns
// ErrClosed if the stream has already been canceled or ended.
func (s *Stream) Send(ctx context.Context, payload []byte) error {
	if s.Closed() {
		return ErrClosed
	}
	if ctx == nil {
		ctx = s.ctx
	}
	return s.sendFn(ctx, payload)
}

// Cancel stops the stream locally and, unless the remote already ended the
// stream, sends a bounded remote cancel RPC. It is idempotent and non-blocking
// on subsequent calls.
func (s *Stream) Cancel() {
	if s.cancelled.Swap(true) {
		return
	}
	s.closed.Store(true)
	// Stop the local stream before the remote cancel RPC runs so a concurrent
	// Send fails immediately and teardown does not wait for the round trip.
	s.cancel()
	if s.remoteClosed.Load() {
		return
	}
	s.sendRemoteCancel()
}

func (s *Stream) finishRemote() {
	s.remoteClosed.Store(true)
	s.closed.Store(true)
	s.cancel()
}

func (s *Stream) sendRemoteCancel() {
	if s.cancelSent.Swap(true) || s.cancelRemoteFn == nil {
		return
	}
	cancelCtx, stop := context.WithTimeout(context.WithoutCancel(s.cancelBaseCtx), s.cancelTimeout)
	defer stop()
	if err := s.cancelRemoteFn(cancelCtx); err != nil {
		slog.Debug("innerstream: remote cancel failed", "error", err)
	}
}
