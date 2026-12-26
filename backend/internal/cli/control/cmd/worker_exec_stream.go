package cmd

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/tunnel"
)

type execChannelTransport interface {
	Context() context.Context
	ClosedErr() error
	SendRPCNoWait(ctx context.Context, method string, payload []byte, handlers tunnel.RPCHandlers) (uint64, error)
	SendStreamRequest(ctx context.Context, reqID uint64, payload []byte) error
	CancelStream(ctx context.Context, reqID uint64) error
	UnregisterPending(reqID uint64)
	UnregisterStream(reqID uint64)
}

type execProcessStream struct {
	stdinEnabled bool

	mu                sync.Mutex
	inputWindow       *tunnelflow.Window
	chunkLimit        int
	outputCreditBatch int
	startedSeen       bool
	closed            bool
	failed            bool
	err               error

	events          chan *pb.ExecuteProcessEvent
	done            chan struct{}
	doneOnce        sync.Once
	inputClosed     chan struct{}
	inputClosedOnce sync.Once

	sendFrameFn func(ctx context.Context, payload []byte) error
	cancelFn    func()
	cancelOnce  sync.Once
}

func newExecProcessStream(stdinEnabled bool) *execProcessStream {
	return &execProcessStream{
		stdinEnabled:      stdinEnabled,
		outputCreditBatch: channelwire.ExecOutputCreditBatch,
		events:            make(chan *pb.ExecuteProcessEvent, channelwire.ExecClientEventBuf),
		done:              make(chan struct{}),
		inputClosed:       make(chan struct{}),
	}
}

func openExecProcessStream(ctx context.Context, w workerCall, req *pb.ExecuteProcessRequest) (*execProcessStream, error) {
	if w.openErr != nil {
		return nil, w.openErr
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	stdinEnabled := req.GetSpec().GetStdin()
	if w.ipc != nil {
		return openLocalIPCExecStream(ctx, w.ipc, w.workerID, stdinEnabled, payload)
	}
	if w.ch == nil {
		return nil, &codedRPCError{Code: stageInvalidRequest, Cause: errors.New("worker_id is required")}
	}
	return openChannelExecStream(ctx, w.ch, stdinEnabled, payload)
}

func openChannelExecStream(ctx context.Context, ch execChannelTransport, stdinEnabled bool, payload []byte) (*execProcessStream, error) {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	stream := newExecProcessStream(stdinEnabled)
	respCh := make(chan *pb.InnerRpcResponse, 1)
	reqID, err := ch.SendRPCNoWait(ctx, method, payload, tunnel.RPCHandlers{
		Response: respCh,
		Stream:   stream.handleFrame,
		StreamRejected: func(rejErr error) {
			stream.failLocal(channelRPCError(rejErr))
		},
	})
	if err != nil {
		return nil, channelRPCError(err)
	}

	stream.sendFrameFn = func(sendCtx context.Context, framePayload []byte) error {
		if err := ch.SendStreamRequest(sendCtx, reqID, framePayload); err != nil {
			if sendCtx.Err() != nil {
				return sendCtx.Err()
			}
			return channelRPCError(classifyChannelTransportErr(ch, err))
		}
		return nil
	}
	stream.cancelFn = func() {
		stream.closeLocal()
		cancelCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = ch.CancelStream(cancelCtx, reqID)
	}

	go func() {
		defer ch.UnregisterPending(reqID)
		defer ch.UnregisterStream(reqID)
		select {
		case <-stream.done:
		case resp := <-respCh:
			if rpcErr := channelwire.ErrorOf(resp.GetError()); rpcErr != nil {
				stream.failLocal(channelRPCError(rpcErr))
			} else {
				stream.failLocal(&codedRPCError{Code: stageRPCFailed, Cause: errors.New("unexpected unary response on process stream")})
			}
		case <-ch.Context().Done():
			if ctx.Err() != nil {
				stream.failLocal(ctx.Err())
				return
			}
			stream.failLocal(channelRPCError(classifyChannelTransportErr(ch, ch.Context().Err())))
		case <-ctx.Done():
			stream.failLocal(ctx.Err())
		}
	}()

	return stream, nil
}

func classifyChannelTransportErr(ch execChannelTransport, err error) error {
	if errors.As(err, new(*channelwire.RPCError)) || errors.As(err, new(*tunnel.TransportClosedError)) {
		return err
	}
	if closedErr := ch.ClosedErr(); closedErr != nil {
		err = closedErr
	}
	if errors.As(err, new(*channelwire.RPCError)) || errors.As(err, new(*tunnel.TransportClosedError)) {
		return err
	}
	if err == nil {
		err = errors.New("worker channel closed")
	}
	return connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err)
}

func openLocalIPCExecStream(ctx context.Context, ipc *control.WorkerIPCClient, workerID string, stdinEnabled bool, payload []byte) (*execProcessStream, error) {
	ipcClient, err := ipc.ControlIPCStreamService()
	if err != nil {
		return nil, &codedRPCError{Code: stageInvalidRequest, Cause: err}
	}
	return openLocalIPCClientExecStream(ctx, ipcClient, workerID, stdinEnabled, payload)
}

func openLocalIPCClientExecStream(ctx context.Context, ipcClient rpc.ControlIPCServiceClient, workerID string, stdinEnabled bool, payload []byte) (*execProcessStream, error) {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	clientReqID := id.Generate()
	streamCtx, cancelStream := context.WithCancel(ctx)
	ipcStream, err := ipcClient.StreamInner(streamCtx, &pb.StreamInnerRequest{
		Method:          "worker." + method,
		Payload:         payload,
		TargetWorkerId:  workerID,
		ClientRequestId: clientReqID,
	})
	if err != nil {
		cancelStream()
		return nil, classifyLocalIPCExecErr(err, false)
	}

	stream := newExecProcessStream(stdinEnabled)
	stream.sendFrameFn = func(sendCtx context.Context, framePayload []byte) error {
		_, err := ipcClient.UpdateStream(sendCtx, &pb.UpdateStreamRequest{
			ClientRequestId: clientReqID,
			Action:          &pb.UpdateStreamRequest_Payload{Payload: framePayload},
		})
		if err != nil {
			if sendCtx.Err() != nil {
				return sendCtx.Err()
			}
			return classifyLocalIPCExecErr(err, true)
		}
		return nil
	}
	stream.cancelFn = func() {
		stream.closeLocal()
		cancelStream()
		cancelCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_, _ = ipcClient.UpdateStream(cancelCtx, &pb.UpdateStreamRequest{
			ClientRequestId: clientReqID,
			Action:          &pb.UpdateStreamRequest_Cancel{Cancel: &pb.StreamCancel{}},
		})
	}

	go func() {
		defer func() {
			_ = ipcStream.Close()
			cancelStream()
		}()
		for {
			msg, recvErr := ipcStream.Receive()
			if recvErr != nil {
				if errors.Is(recvErr, io.EOF) {
					stream.closeLocal()
					return
				}
				if ctx.Err() != nil {
					stream.failLocal(ctx.Err())
					return
				}
				stream.mu.Lock()
				alreadySettled := stream.closed || stream.failed
				started := stream.startedSeen
				stream.mu.Unlock()
				if alreadySettled {
					return
				}
				stream.failLocal(classifyLocalIPCExecErr(recvErr, started))
				return
			}
			stream.handleFrame(msg)
		}
	}()

	return stream, nil
}

func classifyLocalIPCExecErr(err error, startedSeen bool) error {
	if !startedSeen {
		if classifyConnectCode(err) {
			return &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
		}
		return &codedRPCError{Code: stageRPCFailed, Cause: err}
	}
	// After ProcessStarted, a dropped local IPC socket surfaces as CodeUnavailable,
	// usually with io.ErrUnexpectedEOF as its cause. An aborted or failed handler
	// surfaces as CodeInternal. Classify each one, and any error with no Connect
	// code, as CodeUnavailable so outcome_unknown and ExitUnavailable hold.
	if errors.Is(err, io.ErrUnexpectedEOF) || !errors.As(err, new(*connect.Error)) || connect.CodeOf(err) == connect.CodeInternal {
		return &codedRPCError{
			Code:  stageRPCFailed,
			Cause: connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err),
		}
	}
	return &codedRPCError{Code: stageRPCFailed, Cause: err}
}

func (s *execProcessStream) handleFrame(msg *pb.InnerStreamMessage) {
	if msg == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.failed {
		s.mu.Unlock()
		return
	}
	if rpcErr := msg.GetError(); rpcErr != nil {
		err := &codedRPCError{Code: stageRPCError, Cause: inBandError(channelwire.ErrorOf(rpcErr))}
		if rpcErr.GetReason() == pb.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED {
			err = &codedRPCError{Code: stageRPCFailed, Cause: inBandError(channelwire.ErrorOf(rpcErr))}
		}
		win := s.failLocked(err)
		s.mu.Unlock()
		s.finishShutdown(win)
		return
	}
	s.mu.Unlock()

	if len(msg.GetPayload()) > 0 {
		var ev pb.ExecuteProcessEvent
		if err := proto.Unmarshal(msg.GetPayload(), &ev); err != nil {
			s.failLocal(errors.New("malformed process event"))
			return
		}
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Started:
			s.mu.Lock()
			if s.closed || s.failed {
				s.mu.Unlock()
				return
			}
			if s.startedSeen {
				win := s.failLocked(errors.New("duplicate process started event"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			started := kind.Started
			if started.GetId() == "" ||
				started.GetChunkLimit() <= 0 || started.GetChunkLimit() > channelwire.ExecMaxChunkBytes ||
				started.GetInitialOutputCredit() == 0 ||
				(s.stdinEnabled && (started.GetInitialInputCredit() == 0 || started.GetInitialInputCredit() > channelwire.ExecMaxOrderedRelayFrames)) {
				win := s.failLocked(errors.New("invalid process session"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			s.startedSeen = true
			s.chunkLimit = int(started.GetChunkLimit())
			s.outputCreditBatch = min(channelwire.ExecOutputCreditBatch, max(1, int(started.GetInitialOutputCredit())/2))
			if s.stdinEnabled {
				s.inputWindow = tunnelflow.NewWindow(int(started.GetInitialInputCredit()))
			}
			select {
			case s.events <- &ev:
			default:
				win := s.failLocked(errors.New("process output credit exceeded"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			s.mu.Unlock()

		case *pb.ExecuteProcessEvent_InputCredit:
			s.mu.Lock()
			if s.closed || s.failed {
				s.mu.Unlock()
				return
			}
			if !s.startedSeen {
				win := s.failLocked(errors.New("process event received before started"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			if !s.stdinEnabled || s.inputWindow == nil || kind.InputCredit == 0 {
				win := s.failLocked(errors.New("invalid process input credit"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			win := s.inputWindow
			s.mu.Unlock()
			win.Grant(uint64(kind.InputCredit))

		case *pb.ExecuteProcessEvent_InputClosed:
			s.mu.Lock()
			if s.closed || s.failed {
				s.mu.Unlock()
				return
			}
			if !s.startedSeen {
				win := s.failLocked(errors.New("process event received before started"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			if !s.stdinEnabled || s.inputWindow == nil || !kind.InputClosed {
				win := s.failLocked(errors.New("invalid process input closed event"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			win := s.inputWindow
			s.mu.Unlock()
			s.closeInputClosed()
			win.Close()

		case *pb.ExecuteProcessEvent_Stdout:
			s.enqueueOutputEvent(&ev, len(kind.Stdout))

		case *pb.ExecuteProcessEvent_Stderr:
			s.enqueueOutputEvent(&ev, len(kind.Stderr))

		case *pb.ExecuteProcessEvent_Exited:
			s.mu.Lock()
			if s.closed || s.failed {
				s.mu.Unlock()
				return
			}
			if !s.startedSeen {
				win := s.failLocked(errors.New("process event received before started"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			select {
			case s.events <- &ev:
			default:
				win := s.failLocked(errors.New("process output credit exceeded"))
				s.mu.Unlock()
				s.finishShutdown(win)
				return
			}
			s.mu.Unlock()

		default:
			s.failLocal(errors.New("empty process event"))
			return
		}
	}

	if msg.GetEnd() {
		s.closeLocal()
	}
}

func (s *execProcessStream) enqueueOutputEvent(ev *pb.ExecuteProcessEvent, size int) {
	s.mu.Lock()
	if s.closed || s.failed {
		s.mu.Unlock()
		return
	}
	if !s.startedSeen {
		win := s.failLocked(errors.New("process event received before started"))
		s.mu.Unlock()
		s.finishShutdown(win)
		return
	}
	if size > s.chunkLimit || size > channelwire.ExecMaxChunkBytes {
		win := s.failLocked(errors.New("process output chunk exceeds limit"))
		s.mu.Unlock()
		s.finishShutdown(win)
		return
	}
	select {
	case s.events <- ev:
	default:
		win := s.failLocked(errors.New("process output credit exceeded"))
		s.mu.Unlock()
		s.finishShutdown(win)
		return
	}
	s.mu.Unlock()
}

func (s *execProcessStream) failLocked(err error) *tunnelflow.Window {
	if !s.failed && !s.closed {
		s.err = err
	}
	s.failed = true
	s.closed = true
	return s.inputWindow
}

func (s *execProcessStream) failLocal(err error) {
	s.mu.Lock()
	win := s.failLocked(err)
	s.mu.Unlock()
	s.finishShutdown(win)
}

func (s *execProcessStream) closeLocal() {
	s.mu.Lock()
	s.closed = true
	win := s.inputWindow
	s.mu.Unlock()
	s.finishShutdown(win)
}

func (s *execProcessStream) finishShutdown(win *tunnelflow.Window) {
	s.closeInputClosed()
	if win != nil {
		win.Close()
	}
	s.doneOnce.Do(func() { close(s.done) })
}

func (s *execProcessStream) closeInputClosed() {
	s.inputClosedOnce.Do(func() { close(s.inputClosed) })
}

func (s *execProcessStream) terminalErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *execProcessStream) Next(ctx context.Context) (*pb.ExecuteProcessEvent, error) {
	select {
	case ev := <-s.events:
		return ev, nil
	default:
	}
	select {
	case ev := <-s.events:
		return ev, nil
	case <-s.done:
		select {
		case ev := <-s.events:
			return ev, nil
		default:
		}
		if err := s.terminalErr(); err != nil {
			return nil, err
		}
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *execProcessStream) OutputCreditBatch() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outputCreditBatch
}

func (s *execProcessStream) InputClosed() <-chan struct{} {
	return s.inputClosed
}

func (s *execProcessStream) Done() <-chan struct{} {
	return s.done
}

func (s *execProcessStream) AcquireInputCredit(ctx context.Context) error {
	s.mu.Lock()
	closed := s.closed || s.failed
	win := s.inputWindow
	s.mu.Unlock()
	if closed || win == nil {
		return tunnelflow.ErrWindowClosed
	}
	select {
	case <-s.inputClosed:
		return tunnelflow.ErrWindowClosed
	case <-s.done:
		return tunnelflow.ErrWindowClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if err := win.Acquire(ctx); err != nil {
		return err
	}
	select {
	case <-s.inputClosed:
		return tunnelflow.ErrWindowClosed
	case <-s.done:
		return tunnelflow.ErrWindowClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.mu.Lock()
	stillClosed := s.closed || s.failed
	s.mu.Unlock()
	if stillClosed {
		return tunnelflow.ErrWindowClosed
	}
	return nil
}

func (s *execProcessStream) SendInput(ctx context.Context, data []byte, eof bool) error {
	select {
	case <-s.done:
		return nil
	case <-s.inputClosed:
		return nil
	default:
	}
	payload, err := proto.Marshal(&pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Stdin{
			Stdin: &pb.ProcessStdinChunk{Data: data, Eof: eof},
		},
	})
	if err != nil {
		return &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	if s.sendFrameFn == nil {
		return nil
	}
	return s.sendFrameFn(ctx, payload)
}

func (s *execProcessStream) SendOutputCredit(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	select {
	case <-s.done:
		return nil
	default:
	}
	payload, err := proto.Marshal(&pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(n)},
	})
	if err != nil {
		return &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	if s.sendFrameFn == nil {
		return nil
	}
	return s.sendFrameFn(ctx, payload)
}

func (s *execProcessStream) Cancel() {
	s.cancelOnce.Do(func() {
		if s.cancelFn != nil {
			s.cancelFn()
		} else {
			s.closeLocal()
		}
	})
}
