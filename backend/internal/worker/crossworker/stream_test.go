package crossworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/tunnel"
)

// scriptedStreamChannel stands in for the dedicated channel of one cross-worker
// stream. SendRequestNoWait records the request and answers it the way a
// sibling worker would: it hands frames to the stream handler and response to
// the response handler, on a goroutine of its own, as tunnel.Channel's
// dispatcher does.
type scriptedStreamChannel struct {
	ctx       context.Context
	closedErr error
	frames    []*leapmuxv1.InnerStreamMessage
	response  *leapmuxv1.InnerRpcResponse
	rejection error
	onSendReq func(context.Context, uint64, []byte) error
	// requestErr makes SendRequestNoWait fail, so the sibling answers nothing.
	requestErr error

	mu                 sync.Mutex
	sent               *leapmuxv1.InnerRpcRequest
	unregisteredStream bool
}

func (c *scriptedStreamChannel) Context() context.Context { return c.ctx }

func (c *scriptedStreamChannel) ClosedErr() error {
	c.mu.Lock()
	err := c.closedErr
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return c.ctx.Err()
}

func (c *scriptedStreamChannel) SendStreamRequest(ctx context.Context, id uint64, payload []byte) error {
	if c.onSendReq != nil {
		return c.onSendReq(ctx, id, payload)
	}
	return nil
}

func (*scriptedStreamChannel) CancelStream(context.Context, uint64) error { return nil }

func (c *scriptedStreamChannel) SendRequestNoWait(_ context.Context, req *leapmuxv1.InnerRpcRequest, handlers tunnel.RPCHandlers) (uint64, error) {
	if c.requestErr != nil {
		return 0, c.requestErr
	}
	c.mu.Lock()
	c.sent = req
	c.mu.Unlock()
	go func() {
		for _, frame := range c.frames {
			handlers.Stream(frame)
		}
		if rpcErr := c.response.GetError(); rpcErr != nil {
			handlers.Stream(channelwire.NewStreamErrorWithDetails(
				rpcErr.GetCode(), rpcErr.GetMessage(), rpcErr.GetDomain(), rpcErr.GetReason(),
			))
		}
		if c.rejection != nil && handlers.StreamRejected != nil {
			handlers.StreamRejected(c.rejection)
		}
		<-c.ctx.Done()
		if handlers.StreamClosed != nil {
			handlers.StreamClosed(c.ClosedErr())
		}
	}()
	return 1, nil
}

func (c *scriptedStreamChannel) UnregisterPending(uint64) {}

func (c *scriptedStreamChannel) UnregisterStream(uint64) {
	c.mu.Lock()
	c.unregisteredStream = true
	c.mu.Unlock()
}

// frameRecorder collects the frames that runStream forwards to onMsg.
type frameRecorder struct {
	mu     sync.Mutex
	frames []*leapmuxv1.InnerStreamMessage
}

func (r *frameRecorder) onMsg(m *leapmuxv1.InnerStreamMessage) error {
	r.mu.Lock()
	r.frames = append(r.frames, m)
	r.mu.Unlock()
	return nil
}

func (r *frameRecorder) recorded() []*leapmuxv1.InnerStreamMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*leapmuxv1.InnerStreamMessage(nil), r.frames...)
}

func runScriptedStream(t *testing.T, ch *scriptedStreamChannel) ([]*leapmuxv1.InnerStreamMessage, error) {
	t.Helper()
	recorder := &frameRecorder{}
	err := runStream(testutil.DeadlineContext(t), ch, watchRequest(), recorder.onMsg, nil)
	ch.mu.Lock()
	assert.True(t, ch.unregisteredStream, "the stream releases its stream handler")
	ch.mu.Unlock()
	return recorder.recorded(), err
}

// A sibling worker that ends the stream with an error frame must reach the
// caller as that frame, with its code, before the stream ends. The same-worker
// path forwards it too (controlipc.streamCollector), and the CLI reports the
// worker's error from the frame.
func TestRunStream_ForwardsTheErrorFrameThatEndsTheStream(t *testing.T) {
	errorFrame := channelwire.NewStreamError(5, "agent not found")
	ch := &scriptedStreamChannel{
		ctx:    t.Context(),
		frames: []*leapmuxv1.InnerStreamMessage{{Payload: []byte("first")}, errorFrame},
	}

	frames, err := runScriptedStream(t, ch)

	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr, "the stream returns the sibling's error with its code")
	assert.Equal(t, int32(5), rpcErr.Code)
	assert.EqualError(t, err, "rpc error (code 5): agent not found")
	require.Len(t, frames, 2, "the error frame reaches the caller after the frames before it")
	assert.Equal(t, []byte("first"), frames[0].GetPayload())
	assert.Same(t, errorFrame, frames[1])
}

// A stream that ends cleanly forwards every frame, the End frame included, and
// returns no error.
func TestRunStream_ForwardsEveryFrameOfACleanStream(t *testing.T) {
	ch := &scriptedStreamChannel{
		ctx: t.Context(),
		frames: []*leapmuxv1.InnerStreamMessage{
			{Payload: []byte("first")},
			{Payload: []byte("last"), End: true},
		},
	}

	frames, err := runScriptedStream(t, ch)

	require.NoError(t, err)
	require.Len(t, frames, 2)
	assert.Equal(t, []byte("first"), frames[0].GetPayload())
	assert.True(t, frames[1].GetEnd())
}

// A sibling worker can refuse a stream with a unary error. runStream returns
// it as a channelwire.RPCError that keeps the code, and forwards the same error
// as a frame. The frame tells the CLI that the sibling answered: the local
// socket reports its own refusal as a Connect error only.
func TestRunStream_ForwardsAUnaryRefusalWithItsCode(t *testing.T) {
	t.Parallel()
	ch := &scriptedStreamChannel{
		ctx:      t.Context(),
		response: channelwire.NewErrorResponse(12, "unknown method"),
	}

	frames, err := runScriptedStream(t, ch)

	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(12), rpcErr.Code)
	assert.Equal(t, "unknown method", rpcErr.Message)
	require.Len(t, frames, 1)
	assert.True(t, frames[0].GetEnd())
	assert.Equal(t, int32(12), frames[0].GetError().GetCode())
	assert.Equal(t, "unknown method", frames[0].GetError().GetMessage())
}

// The sibling channel can end before or while the relay sends the request. The
// caller must learn of a lost connection, as it does when the channel ends later.
func TestRunStream_ReportsAChannelThatEndsBeforeTheRequest(t *testing.T) {
	t.Parallel()
	closed := errors.New("peer websocket closed unexpectedly")
	requestErr := fmt.Errorf("channel closed: %w", closed)

	t.Run("channel ended", func(t *testing.T) {
		t.Parallel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		cancelCh()
		recorder := &frameRecorder{}
		err := runStream(testutil.DeadlineContext(t), &scriptedStreamChannel{ctx: chCtx, closedErr: closed, requestErr: requestErr}, watchRequest(), recorder.onMsg, nil)
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(connect.CodeUnavailable), rpcErr.Code)
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, rpcErr.Reason)
		assert.Contains(t, rpcErr.Message, closed.Error())
		frames := recorder.recorded()
		require.Len(t, frames, 1)
		assert.True(t, frames[0].GetEnd())
		assert.Equal(t, int32(connect.CodeUnavailable), frames[0].GetError().GetCode())
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, frames[0].GetError().GetReason())
	})

	t.Run("live channel refuses the request", func(t *testing.T) {
		t.Parallel()
		recorder := &frameRecorder{}
		refused := errors.New("inner message too large")
		err := runStream(testutil.DeadlineContext(t), &scriptedStreamChannel{ctx: t.Context(), requestErr: refused}, watchRequest(), recorder.onMsg, nil)
		require.ErrorIs(t, err, refused)
		assert.Empty(t, recorder.recorded())
	})

	t.Run("caller gave up", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		cancelCh()
		recorder := &frameRecorder{}
		err := runStream(ctx, &scriptedStreamChannel{ctx: chCtx, requestErr: context.Canceled}, watchRequest(), recorder.onMsg, nil)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, recorder.recorded())
	})
}

// A caller that gives up ends the stream with its own context's error.
func TestRunStream_EndsWhenTheCallerGivesUp(t *testing.T) {
	ch := &scriptedStreamChannel{ctx: t.Context()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := runStream(ctx, ch, watchRequest(), func(*leapmuxv1.InnerStreamMessage) error {
		t.Error("a stream that sent nothing forwards nothing")
		return nil
	}, nil)

	require.ErrorIs(t, err, context.Canceled)
}

// watchRequest is the request of a WatchEvents stream with no payload.
func watchRequest() *leapmuxv1.InnerRpcRequest {
	return &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure}
}

// A relayed stream sends the request that the router built, its source
// included, so the sibling stamps the tab that opened the stream.
func TestRunStream_SendsTheRequestWithItsSource(t *testing.T) {
	end := &leapmuxv1.InnerStreamMessage{End: true}
	ch := &scriptedStreamChannel{ctx: t.Context(), frames: []*leapmuxv1.InnerStreamMessage{end}}
	req := watchRequest()
	req.Source = &leapmuxv1.CallSource{TabId: "agent-1"}

	require.NoError(t, runStream(testutil.DeadlineContext(t), ch, req, func(*leapmuxv1.InnerStreamMessage) error { return nil }, nil))
	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Same(t, req, ch.sent)
}

func TestRunStream_WaitsForInFlightOnMsgBeforeReturningOnCancel(t *testing.T) {
	inOnMsg := make(chan struct{})
	releaseOnMsg := make(chan struct{})
	var onMsgDone bool
	var mu sync.Mutex

	ch := &scriptedStreamChannel{
		ctx:    t.Context(),
		frames: []*leapmuxv1.InnerStreamMessage{{Payload: []byte("first")}},
	}
	ctx, cancel := context.WithCancel(t.Context())
	returned := make(chan error, 1)
	go func() {
		returned <- runStream(ctx, ch, watchRequest(), func(*leapmuxv1.InnerStreamMessage) error {
			close(inOnMsg)
			<-releaseOnMsg
			mu.Lock()
			onMsgDone = true
			mu.Unlock()
			return nil
		}, nil)
	}()

	<-inOnMsg
	cancel()
	// Wait until UnregisterStream has run (teardown started), then confirm runStream
	// is still blocked waiting for onMsg to finish.
	testutil.RequireEventually(t, func() bool {
		ch.mu.Lock()
		defer ch.mu.Unlock()
		return ch.unregisteredStream
	})
	select {
	case err := <-returned:
		require.Failf(t, "runStream returned early", "returned (%v) while onMsg was still in flight", err)
	default:
	}
	close(releaseOnMsg)
	require.ErrorIs(t, <-returned, context.Canceled)
	mu.Lock()
	assert.True(t, onMsgDone)
	mu.Unlock()
}

func TestRunStream_AbortsAndReturnsOnMsgError(t *testing.T) {
	sendErr := assert.AnError
	ch := &scriptedStreamChannel{
		ctx: t.Context(),
		frames: []*leapmuxv1.InnerStreamMessage{
			{Payload: []byte("one")},
			{Payload: []byte("two"), End: true},
		},
	}
	var seen int
	err := runStream(testutil.DeadlineContext(t), ch, watchRequest(), func(*leapmuxv1.InnerStreamMessage) error {
		seen++
		return sendErr
	}, nil)
	require.ErrorIs(t, err, sendErr)
	assert.Equal(t, 1, seen, "frames after a delivery error must not be forwarded")
}

func TestRunStream_OrderedExecuteProcessAndOnErrorTeardown(t *testing.T) {
	t.Parallel()

	t.Run("ordered FIFO delivery", func(t *testing.T) {
		t.Parallel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		defer cancelCh()

		payloads := []string{"first", "second", "third", "fourth"}
		firstSendStarted := make(chan struct{})
		releaseSends := make(chan struct{})
		var sendOnce sync.Once
		sent := make(chan string, len(payloads))

		ch := &scriptedStreamChannel{
			ctx: chCtx,
			onSendReq: func(ctx context.Context, _ uint64, payload []byte) error {
				sendOnce.Do(func() { close(firstSendStarted) })
				select {
				case <-releaseSends:
				case <-ctx.Done():
					return ctx.Err()
				}
				sent <- string(payload)
				return nil
			},
		}

		ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
		defer cancel()
		ctrlCh := make(chan channel.StreamController, 1)
		errCh := make(chan error, 1)
		req := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure}
		go func() {
			errCh <- runStream(ctx, ch, req, nil, func(ctrl channel.StreamController) {
				ctrlCh <- ctrl
			})
		}()

		// Hold the first send, so every later frame waits in the queue at the
		// same time and the controller must choose which one goes next.
		ctrl := testutil.Receive(t, ctrlCh, "bound stream controller")
		ctrl.OnClientFrame([]byte(payloads[0]))
		testutil.Receive(t, firstSendStarted, "the first send")
		for _, payload := range payloads[1:] {
			ctrl.OnClientFrame([]byte(payload))
		}
		close(releaseSends)

		var sentPayloads []string
		for range payloads {
			sentPayloads = append(sentPayloads, testutil.Receive(t, sent, "a sent frame"))
		}
		assert.Equal(t, payloads, sentPayloads)

		cancel()
		require.ErrorIs(t, testutil.Receive(t, errCh, "runStream cancellation"), context.Canceled)
	})

	t.Run("ordered queue overflow while onMsg holds sendMu", func(t *testing.T) {
		t.Parallel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		defer cancelCh()

		firstSendStarted := make(chan struct{})
		releaseSends := make(chan struct{})
		var sendOnce sync.Once

		ch := &scriptedStreamChannel{
			ctx:    chCtx,
			frames: []*leapmuxv1.InnerStreamMessage{{Payload: []byte("started")}},
			onSendReq: func(ctx context.Context, _ uint64, _ []byte) error {
				sendOnce.Do(func() { close(firstSendStarted) })
				select {
				case <-releaseSends:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}

		inOnMsg := make(chan struct{})
		releaseOnMsg := make(chan struct{})
		var framesMu sync.Mutex
		var gotFrames []*leapmuxv1.InnerStreamMessage

		ctrlCh := make(chan channel.StreamController, 1)
		errCh := make(chan error, 1)
		req := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure}
		go func() {
			errCh <- runStream(testutil.DeadlineContext(t), ch, req, func(m *leapmuxv1.InnerStreamMessage) error {
				framesMu.Lock()
				first := len(gotFrames) == 0
				gotFrames = append(gotFrames, m)
				framesMu.Unlock()
				if first {
					close(inOnMsg)
					<-releaseOnMsg
				}
				return nil
			}, func(ctrl channel.StreamController) {
				ctrlCh <- ctrl
			})
		}()

		ctrl := testutil.Receive(t, ctrlCh, "bound stream controller")
		<-inOnMsg

		// Block first send, then overflow the ordered queue while onMsg holds sendMu.
		ctrl.OnClientFrame([]byte("first"))
		<-firstSendStarted
		for range channelwire.ExecMaxOrderedRelayFrames {
			ctrl.OnClientFrame([]byte("queued"))
		}
		// Must not block waiting on sendMu held by in-flight onMsg.
		overflowReturned := make(chan struct{})
		go func() {
			ctrl.OnClientFrame([]byte("overflow"))
			close(overflowReturned)
		}()
		testutil.Receive(t, overflowReturned, "OnClientFrame must not block on sendMu")

		close(releaseOnMsg)
		close(releaseSends)

		err := testutil.Receive(t, errCh, "runStream overflow completion")
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(connect.CodeResourceExhausted), rpcErr.Code)

		framesMu.Lock()
		require.Len(t, gotFrames, 2)
		assert.Equal(t, []byte("started"), gotFrames[0].GetPayload())
		assert.True(t, gotFrames[1].GetEnd())
		require.NotNil(t, gotFrames[1].GetError())
		assert.Equal(t, int32(connect.CodeResourceExhausted), gotFrames[1].GetError().GetCode())
		framesMu.Unlock()
	})

	t.Run("ordered SendStreamRequest transport error settles via ctrlErrCh", func(t *testing.T) {
		t.Parallel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		defer cancelCh()

		writeErr := errors.New("sibling relay write failed")
		ch := &scriptedStreamChannel{
			ctx: chCtx,
		}
		ch.onSendReq = func(context.Context, uint64, []byte) error {
			ch.mu.Lock()
			ch.closedErr = writeErr
			ch.mu.Unlock()
			return writeErr
		}

		recorder := &frameRecorder{}
		ctrlCh := make(chan channel.StreamController, 1)
		errCh := make(chan error, 1)
		req := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure}
		go func() {
			errCh <- runStream(testutil.DeadlineContext(t), ch, req, recorder.onMsg, func(ctrl channel.StreamController) {
				ctrlCh <- ctrl
			})
		}()

		ctrl := testutil.Receive(t, ctrlCh, "bound stream controller")
		ctrl.OnClientFrame([]byte("stdin-1"))

		err := testutil.Receive(t, errCh, "runStream transport error completion")
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(connect.CodeUnavailable), rpcErr.Code)
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, rpcErr.Reason)
		assert.Contains(t, rpcErr.Message, writeErr.Error())

		frames := recorder.recorded()
		require.Len(t, frames, 1)
		assert.True(t, frames[0].GetEnd())
		require.NotNil(t, frames[0].GetError())
		assert.Equal(t, int32(connect.CodeUnavailable), frames[0].GetError().GetCode())
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, frames[0].GetError().GetReason())
	})

	t.Run("ordered SendStreamRequest live-channel rejection is not misclassified as relay disconnect", func(t *testing.T) {
		t.Parallel()
		chCtx, cancelCh := context.WithCancel(t.Context())
		defer cancelCh()

		sizeErr := errors.New("inner message too large")
		ch := &scriptedStreamChannel{
			ctx: chCtx,
			onSendReq: func(context.Context, uint64, []byte) error {
				return sizeErr
			},
		}

		recorder := &frameRecorder{}
		ctrlCh := make(chan channel.StreamController, 1)
		errCh := make(chan error, 1)
		req := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure}
		go func() {
			errCh <- runStream(testutil.DeadlineContext(t), ch, req, recorder.onMsg, func(ctrl channel.StreamController) {
				ctrlCh <- ctrl
			})
		}()

		ctrl := testutil.Receive(t, ctrlCh, "bound stream controller")
		ctrl.OnClientFrame([]byte("too-big"))

		err := testutil.Receive(t, errCh, "runStream live-channel rejection completion")
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr)
		assert.Equal(t, int32(connect.CodeInvalidArgument), rpcErr.Code)
		assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, rpcErr.Reason)
		assert.Contains(t, rpcErr.Message, sizeErr.Error())
	})

	t.Run("local channel StreamRejected surfaces without synthesizing Worker refusal frame", func(t *testing.T) {
		t.Parallel()
		ch := &scriptedStreamChannel{
			ctx:       t.Context(),
			rejection: &channelwire.RPCError{Code: int32(connect.CodeResourceExhausted), Message: "frame exceeds limit"},
		}
		recorder := &frameRecorder{}
		err := runStream(testutil.DeadlineContext(t), ch, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure,
		}, recorder.onMsg, nil)
		require.Error(t, err)
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
		assert.Empty(t, recorder.recorded())
	})
}

func TestRunStream_ChannelCloseForwardsRelayDisconnected(t *testing.T) {
	t.Parallel()
	chCtx, cancelCh := context.WithCancel(t.Context())
	transportErr := errors.New("peer websocket closed unexpectedly")
	ch := &scriptedStreamChannel{
		ctx:       chCtx,
		closedErr: transportErr,
	}

	recorder := &frameRecorder{}
	errCh := make(chan error, 1)
	go func() {
		errCh <- runStream(testutil.DeadlineContext(t), ch, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure,
		}, recorder.onMsg, nil)
	}()

	cancelCh()

	err := testutil.Receive(t, errCh, "runStream channel close completion")
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(connect.CodeUnavailable), rpcErr.Code)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, rpcErr.Reason)
	assert.Contains(t, rpcErr.Message, transportErr.Error())

	frames := recorder.recorded()
	require.Len(t, frames, 1)
	assert.True(t, frames[0].GetEnd())
	require.NotNil(t, frames[0].GetError())
	assert.Equal(t, int32(connect.CodeUnavailable), frames[0].GetError().GetCode())
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED, frames[0].GetError().GetReason())
}

func TestRunStream_CleanEndNotOverwrittenByChannelClose(t *testing.T) {
	t.Parallel()
	chCtx, cancelCh := context.WithCancel(t.Context())
	ch := &scriptedStreamChannel{
		ctx:       chCtx,
		closedErr: errors.New("late transport drop"),
		frames: []*leapmuxv1.InnerStreamMessage{
			{Payload: []byte("done"), End: true},
		},
	}

	inEndFrame := make(chan struct{})
	releaseEndFrame := make(chan struct{})
	var mu sync.Mutex
	var got []*leapmuxv1.InnerStreamMessage
	errCh := make(chan error, 1)
	go func() {
		errCh <- runStream(testutil.DeadlineContext(t), ch, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure,
		}, func(m *leapmuxv1.InnerStreamMessage) error {
			mu.Lock()
			got = append(got, m)
			mu.Unlock()
			close(inEndFrame)
			<-releaseEndFrame
			return nil
		}, nil)
	}()

	<-inEndFrame
	// Trigger channel close while End: true is still inside onMsg holding sendMu.
	cancelCh()
	close(releaseEndFrame)

	err := testutil.Receive(t, errCh, "runStream clean end")
	require.NoError(t, err)
	mu.Lock()
	require.Len(t, got, 1, "no trailing relay disconnect frame may follow clean End: true")
	assert.True(t, got[0].GetEnd())
	assert.Nil(t, got[0].GetError())
	mu.Unlock()
}

func TestIsChannelTransportOpenErr(t *testing.T) {
	t.Parallel()
	assert.True(t, isChannelTransportOpenErr(net.ErrClosed))
	assert.True(t, isChannelTransportOpenErr(io.EOF))
	assert.True(t, isChannelTransportOpenErr(io.ErrUnexpectedEOF))
	assert.True(t, isChannelTransportOpenErr(context.Canceled))
	assert.True(t, isChannelTransportOpenErr(websocket.CloseError{Code: websocket.StatusGoingAway}))
	assert.False(t, isChannelTransportOpenErr(errors.New("local bug")))
	assert.False(t, isChannelTransportOpenErr(connect.NewError(connect.CodePermissionDenied, "denied")))
	assert.False(t, isChannelTransportOpenErr(&channelwire.RPCError{Code: int32(connect.CodeNotFound), Message: "missing"}))
}
