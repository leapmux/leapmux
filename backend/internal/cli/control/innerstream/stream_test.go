package innerstream

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/tunnel"
)

type stubChannel struct {
	mu           sync.Mutex
	ctx          context.Context
	method       string
	payload      []byte
	handlers     tunnel.RPCHandlers
	sent         [][]byte
	cancels      []uint64
	unregistered []uint64
	sendErr      error
	cancelBlock  chan struct{}
	cancelHit    chan struct{}
}

func (c *stubChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, handlers tunnel.RPCHandlers) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sendErr != nil {
		return 0, c.sendErr
	}
	c.method = method
	c.payload = append([]byte(nil), payload...)
	c.handlers = handlers
	return 42, nil
}

func (c *stubChannel) SendStreamRequest(_ context.Context, _ uint64, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, append([]byte(nil), payload...))
	return nil
}

func (c *stubChannel) CancelStream(_ context.Context, reqID uint64) error {
	c.mu.Lock()
	c.cancels = append(c.cancels, reqID)
	hit := c.cancelHit
	block := c.cancelBlock
	c.mu.Unlock()
	if hit != nil {
		close(hit)
	}
	if block != nil {
		<-block
	}
	return nil
}

func (c *stubChannel) UnregisterStream(reqID uint64) {
	c.mu.Lock()
	c.unregistered = append(c.unregistered, reqID)
	c.mu.Unlock()
}

func (c *stubChannel) UnregisterPending(_ uint64) {}

func (c *stubChannel) Context() context.Context {
	if c.ctx != nil {
		return c.ctx
	}
	return context.Background()
}

func TestOpenChannel_ValidationAndLifecycle(t *testing.T) {
	t.Parallel()

	_, err := OpenChannel(t.Context(), nil, "/svc/M", nil, Callbacks{})
	require.Error(t, err)

	ch := &stubChannel{}
	var got [][]byte
	s, err := OpenChannel(t.Context(), ch, "/svc/M", []byte("open"), Callbacks{
		OnFrame: func(msg *leapmuxv1.InnerStreamMessage) bool {
			got = append(got, append([]byte(nil), msg.GetPayload()...))
			return msg.GetEnd()
		},
	})
	require.NoError(t, err)
	assert.Nil(t, ch.handlers.Response, "OpenChannel must omit Response so tunnel.Channel routes refusals in frame order")
	assert.Equal(t, "/svc/M", ch.method)
	assert.Equal(t, []byte("open"), ch.payload)

	require.NoError(t, s.Send(t.Context(), []byte("ping")))
	ch.mu.Lock()
	assert.Equal(t, [][]byte{[]byte("ping")}, ch.sent)
	ch.mu.Unlock()

	ch.handlers.Stream(&leapmuxv1.InnerStreamMessage{Payload: []byte("f1")})
	ch.handlers.Stream(&leapmuxv1.InnerStreamMessage{Payload: []byte("f2"), End: true})

	select {
	case <-s.Done():
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("stream did not close after End frame")
	}
	assert.Equal(t, [][]byte{[]byte("f1"), []byte("f2")}, got)
	assert.ErrorIs(t, s.Send(t.Context(), []byte("late")), ErrClosed)

	// Cancel after remote End must not send a redundant CancelStream.
	s.Cancel()
	ch.mu.Lock()
	assert.Empty(t, ch.cancels)
	assert.Equal(t, []uint64{42}, ch.unregistered)
	ch.mu.Unlock()
}

func TestOpenChannel_CancelIsNonBlockingOnSecondCallAndParentCancelNotifies(t *testing.T) {
	t.Parallel()

	t.Run("double cancel does not block", func(t *testing.T) {
		t.Parallel()
		ch := &stubChannel{
			cancelHit:   make(chan struct{}),
			cancelBlock: make(chan struct{}),
		}
		s, err := OpenChannel(t.Context(), ch, "/svc/M", nil, Callbacks{})
		require.NoError(t, err)

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			s.Cancel()
		}()
		<-ch.cancelHit
		<-s.Done()
		assert.ErrorIs(t, s.Send(t.Context(), []byte("x")), ErrClosed)

		// Second Cancel returns immediately without deadlocking on the blocked RPC.
		s.Cancel()
		close(ch.cancelBlock)
		<-firstDone

		ch.mu.Lock()
		assert.Equal(t, []uint64{42}, ch.cancels)
		ch.mu.Unlock()
	})

	t.Run("parent cancel sends remote cancel and calls OnCancel", func(t *testing.T) {
		t.Parallel()
		parent, cancelParent := context.WithCancel(t.Context())
		ch := &stubChannel{}
		canceled := make(chan error, 1)
		s, err := OpenChannel(parent, ch, "/svc/M", nil, Callbacks{
			OnCancel: func(err error) { canceled <- err },
		})
		require.NoError(t, err)

		cancelParent()
		<-s.Done()
		assert.ErrorIs(t, <-canceled, context.Canceled)
		ch.mu.Lock()
		assert.Equal(t, []uint64{42}, ch.cancels)
		ch.mu.Unlock()
	})

	t.Run("rejected and closed callbacks", func(t *testing.T) {
		t.Parallel()
		ch := &stubChannel{}
		rejErr := errors.New("rejected")
		gotRej := make(chan error, 1)
		s, err := OpenChannel(t.Context(), ch, "/svc/M", nil, Callbacks{
			OnRejected: func(err error) { gotRej <- err },
		})
		require.NoError(t, err)
		ch.handlers.StreamRejected(rejErr)
		<-s.Done()
		assert.ErrorIs(t, <-gotRej, rejErr)
		s.Cancel()
		ch.mu.Lock()
		assert.Empty(t, ch.cancels)
		ch.mu.Unlock()

		ch2 := &stubChannel{}
		closeErr := errors.New("dropped")
		gotClose := make(chan error, 1)
		s2, err := OpenChannel(t.Context(), ch2, "/svc/M", nil, Callbacks{
			OnClosed: func(err error) { gotClose <- err },
		})
		require.NoError(t, err)
		ch2.handlers.StreamClosed(closeErr)
		<-s2.Done()
		assert.ErrorIs(t, <-gotClose, closeErr)
	})
}

type stubIPCHandler struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler
	frames      []*leapmuxv1.InnerStreamMessage
	holdOpen    chan struct{}
	streamErr   error
	gotMethod   atomic.Value
	gotWorker   atomic.Value
	gotReqID    atomic.Value
	updates     chan *leapmuxv1.UpdateStreamRequest
	cancelCount atomic.Int32
}

func (h *stubIPCHandler) StreamInner(ctx context.Context, req *leapmuxv1.StreamInnerRequest, stream leapmuxv1connect.ControlIPCServiceStreamInnerServerStream) error {
	h.gotMethod.Store(req.GetMethod())
	h.gotWorker.Store(req.GetTargetWorkerId())
	h.gotReqID.Store(req.GetClientRequestId())
	for _, f := range h.frames {
		if err := stream.Send(f); err != nil {
			return err
		}
	}
	if h.holdOpen != nil {
		select {
		case <-h.holdOpen:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return h.streamErr
}

func (h *stubIPCHandler) UpdateStream(_ context.Context, req *leapmuxv1.UpdateStreamRequest) (*leapmuxv1.UpdateStreamResponse, error) {
	if req.GetCancel() != nil {
		h.cancelCount.Add(1)
	}
	if h.updates != nil {
		h.updates <- req
	}
	return &leapmuxv1.UpdateStreamResponse{}, nil
}

func startStubIPC(t *testing.T, handler leapmuxv1connect.ControlIPCServiceHandler) leapmuxv1connect.ControlIPCServiceClient {
	t.Helper()
	srv := connect.NewServer()
	leapmuxv1connect.RegisterControlIPCServiceHandler(srv, handler)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return leapmuxv1connect.NewControlIPCServiceClient(connect.NewClient(connecthttp.NewTransport(hs.Client(), hs.URL)))
}

func TestOpenLocalIPC_LifecycleAndErrors(t *testing.T) {
	t.Parallel()

	_, err := OpenLocalIPC(t.Context(), nil, "w-1", "/svc/M", nil, Callbacks{})
	require.Error(t, err)

	t.Run("frames, update, clean EOF, and no redundant cancel", func(t *testing.T) {
		t.Parallel()
		h := &stubIPCHandler{
			frames:   []*leapmuxv1.InnerStreamMessage{{Payload: []byte("hello")}},
			holdOpen: make(chan struct{}),
			updates:  make(chan *leapmuxv1.UpdateStreamRequest, 2),
		}
		client := startStubIPC(t, h)
		gotFrame := make(chan []byte, 1)
		closedErr := make(chan error, 1)
		s, err := OpenLocalIPC(t.Context(), client, "worker-2", "/svc/M", []byte("init"), Callbacks{
			OnFrame: func(msg *leapmuxv1.InnerStreamMessage) bool {
				gotFrame <- msg.GetPayload()
				return msg.GetEnd()
			},
			OnClosed: func(err error) { closedErr <- err },
		})
		require.NoError(t, err)
		assert.Equal(t, []byte("hello"), <-gotFrame)
		assert.Equal(t, "worker./svc/M", h.gotMethod.Load())
		assert.Equal(t, "worker-2", h.gotWorker.Load())

		require.NoError(t, s.Send(s.Context(), []byte("client-msg")))
		upd := <-h.updates
		assert.Equal(t, h.gotReqID.Load(), upd.GetClientRequestId())
		assert.Equal(t, []byte("client-msg"), upd.GetPayload())

		close(h.holdOpen)
		<-s.Done()
		assert.NoError(t, <-closedErr, "clean EOF reports nil error to OnClosed")
		s.Cancel()
		assert.Zero(t, h.cancelCount.Load(), "clean remote close must skip UpdateStream(Cancel)")
		assert.ErrorIs(t, s.Send(t.Context(), []byte("after")), ErrClosed)
	})

	t.Run("remote error reports to OnClosed and explicit cancel does not", func(t *testing.T) {
		t.Parallel()
		h := &stubIPCHandler{
			frames:    []*leapmuxv1.InnerStreamMessage{{Payload: []byte("ok")}},
			holdOpen:  make(chan struct{}),
			streamErr: connect.NewError(connect.CodeUnavailable, "worker down"),
		}
		client := startStubIPC(t, h)
		gotFrame := make(chan struct{}, 1)
		closedErr := make(chan error, 1)
		s, err := OpenLocalIPC(t.Context(), client, "worker-2", "/svc/M", nil, Callbacks{
			OnFrame:  func(*leapmuxv1.InnerStreamMessage) bool { gotFrame <- struct{}{}; return false },
			OnClosed: func(err error) { closedErr <- err },
		})
		require.NoError(t, err)
		<-gotFrame
		close(h.holdOpen)
		<-s.Done()
		err = <-closedErr
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))

		// Explicit cancel sends UpdateStream(Cancel) and does not call OnClosed.
		h2 := &stubIPCHandler{
			frames:   []*leapmuxv1.InnerStreamMessage{{Payload: []byte("ok")}},
			holdOpen: make(chan struct{}),
		}
		client2 := startStubIPC(t, h2)
		gotFrame2 := make(chan struct{}, 1)
		var sawClosed atomic.Bool
		s2, err := OpenLocalIPC(t.Context(), client2, "worker-2", "/svc/M", nil, Callbacks{
			OnFrame:       func(*leapmuxv1.InnerStreamMessage) bool { gotFrame2 <- struct{}{}; return false },
			OnClosed:      func(error) { sawClosed.Store(true) },
			CancelTimeout: 2 * time.Second,
		})
		require.NoError(t, err)
		<-gotFrame2
		s2.Cancel()
		<-s2.Done()
		assert.False(t, sawClosed.Load())
		assert.Equal(t, int32(1), h2.cancelCount.Load())
	})
}
