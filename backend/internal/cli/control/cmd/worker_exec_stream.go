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
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/tunnel"
)

const execCancelTimeout = 3 * time.Second

// errExecInputClosed reports that the remote process or stream stopped
// accepting standard input before the caller finished sending it.
var errExecInputClosed = errors.New("process input closed")

type execChannelTransport interface {
	Context() context.Context
	ClosedErr() error
	SendRPCNoWait(ctx context.Context, method string, payload []byte, handlers tunnel.RPCHandlers) (uint64, error)
	SendStreamRequest(ctx context.Context, reqID uint64, payload []byte) error
	CancelStream(ctx context.Context, reqID uint64) error
	UnregisterPending(reqID uint64)
	UnregisterStream(reqID uint64)
}

type execStreamTransport struct {
	sendFrame    func(ctx context.Context, payload []byte) error
	cancelRemote func(ctx context.Context)
	closeReader  func()
}

type execProcessStream struct {
	stdinEnabled  bool
	cancelBaseCtx context.Context
	tr            execStreamTransport

	mu                sync.Mutex
	inputWindow       *tunnelflow.Window
	chunkLimit        int
	outputCreditBatch int
	unackedOutput     int
	startedSeen       bool
	closed            bool
	remoteClosed      bool
	err               error

	events          chan *pb.ExecuteProcessEvent
	done            chan struct{}
	doneOnce        sync.Once
	inputClosed     chan struct{}
	inputClosedOnce sync.Once
	cancelOnce      sync.Once
}

func newExecProcessStream(stdinEnabled bool, cancelBaseCtx context.Context, tr execStreamTransport) *execProcessStream {
	if cancelBaseCtx == nil {
		cancelBaseCtx = context.Background()
	}
	return &execProcessStream{
		stdinEnabled:      stdinEnabled,
		cancelBaseCtx:     cancelBaseCtx,
		tr:                tr,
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
		ipcClient, err := w.ipc.ControlIPCStreamService()
		if err != nil {
			return nil, &codedRPCError{Code: stageInvalidRequest, Cause: err}
		}
		return openLocalIPCClientExecStream(ctx, ipcClient, w.workerID, stdinEnabled, payload)
	}
	if w.ch == nil {
		return nil, &codedRPCError{Code: stageInvalidRequest, Cause: errors.New("worker_id is required")}
	}
	return openChannelExecStream(ctx, w.ch, stdinEnabled, payload)
}

func openChannelExecStream(ctx context.Context, ch execChannelTransport, stdinEnabled bool, payload []byte) (*execProcessStream, error) {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	var reqID uint64
	stream := newExecProcessStream(stdinEnabled, ctx, execStreamTransport{
		sendFrame: func(sendCtx context.Context, framePayload []byte) error {
			if err := ch.SendStreamRequest(sendCtx, reqID, framePayload); err != nil {
				if sendCtx.Err() != nil {
					return sendCtx.Err()
				}
				return channelStreamError(ch, err)
			}
			return nil
		},
		cancelRemote: func(cancelCtx context.Context) {
			_ = ch.CancelStream(cancelCtx, reqID)
		},
	})
	var err error
	// Omit Response so tunnel.Channel routes unary Worker refusals through
	// Stream in frame order, local channel rejections through StreamRejected,
	// and channel closure through StreamClosed after draining queued frames.
	reqID, err = ch.SendRPCNoWait(ctx, method, payload, tunnel.RPCHandlers{
		Stream: stream.handleFrame,
		StreamRejected: func(rejErr error) {
			stream.failRemote(&codedRPCError{Code: stageRPCFailed, Cause: inBandError(rejErr)})
		},
		StreamClosed: func(closeErr error) {
			if ctx.Err() != nil {
				stream.failRemote(ctx.Err())
				return
			}
			stream.failRemote(channelStreamError(ch, closeErr))
		},
	})
	if err != nil {
		return nil, channelRPCError(err)
	}

	go func() {
		defer ch.UnregisterPending(reqID)
		defer ch.UnregisterStream(reqID)
		select {
		case <-stream.done:
		case <-ctx.Done():
			stream.failLocal(ctx.Err())
		}
	}()

	return stream, nil
}

func channelStreamError(ch execChannelTransport, err error) *codedRPCError {
	if err == nil || (!errors.As(err, new(*channelwire.RPCError)) && !errors.As(err, new(*tunnel.TransportClosedError))) {
		if closedErr := ch.ClosedErr(); closedErr != nil {
			err = closedErr
		}
	}
	if errors.As(err, new(*channelwire.RPCError)) || errors.As(err, new(*tunnel.TransportClosedError)) {
		return channelRPCError(err)
	}
	if err == nil {
		err = errors.New("worker channel closed")
	}
	return &codedRPCError{
		Code:  stageRPCFailed,
		Cause: connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err),
	}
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

	stream := newExecProcessStream(stdinEnabled, ctx, execStreamTransport{
		sendFrame: func(sendCtx context.Context, framePayload []byte) error {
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
		},
		closeReader: cancelStream,
		cancelRemote: func(cancelCtx context.Context) {
			_, _ = ipcClient.UpdateStream(cancelCtx, &pb.UpdateStreamRequest{
				ClientRequestId: clientReqID,
				Action:          &pb.UpdateStreamRequest_Cancel{Cancel: &pb.StreamCancel{}},
			})
		},
	})

	go func() {
		defer func() {
			_ = ipcStream.Close()
			cancelStream()
		}()
		for {
			msg, recvErr := ipcStream.Receive()
			if recvErr != nil {
				if errors.Is(recvErr, io.EOF) {
					stream.closeRemote()
					return
				}
				if ctx.Err() != nil {
					stream.failLocal(ctx.Err())
					return
				}
				stream.mu.Lock()
				alreadyClosed := stream.closed
				started := stream.startedSeen
				stream.mu.Unlock()
				if alreadyClosed {
					return
				}
				stream.failRemote(classifyLocalIPCExecErr(recvErr, started))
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
	if rpcErr := inBandRPCError(msg.GetError()); rpcErr != nil {
		s.failRemote(rpcErr)
		return
	}

	var ev pb.ExecuteProcessEvent
	hasPayload := len(msg.GetPayload()) > 0
	if hasPayload {
		if err := proto.Unmarshal(msg.GetPayload(), &ev); err != nil {
			s.failLocal(errors.New("malformed process event"))
			return
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	var (
		grantInput    uint64
		grantWin      *tunnelflow.Window
		closeInputWin *tunnelflow.Window
		protoErr      error
	)
	if hasPayload {
		grantWin, grantInput, closeInputWin, protoErr = s.applyEventLocked(&ev)
	}
	if protoErr != nil {
		win := s.failLocked(protoErr, false)
		s.mu.Unlock()
		s.finishShutdown(win)
		return
	}
	var shutdownWin *tunnelflow.Window
	end := msg.GetEnd()
	if end {
		s.closed = true
		s.remoteClosed = true
		shutdownWin = s.inputWindow
	}
	s.mu.Unlock()

	if grantWin != nil && grantInput > 0 {
		grantWin.Grant(grantInput)
	}
	if closeInputWin != nil {
		s.closeInputClosed()
		closeInputWin.Close()
	}
	if end {
		s.finishShutdown(shutdownWin)
	}
}

func (s *execProcessStream) applyEventLocked(ev *pb.ExecuteProcessEvent) (grantWin *tunnelflow.Window, grantInput uint64, closeInputWin *tunnelflow.Window, err error) {
	switch kind := ev.Event.(type) {
	case *pb.ExecuteProcessEvent_Started:
		if s.startedSeen {
			return nil, 0, nil, errors.New("duplicate process started event")
		}
		started := kind.Started
		// Reserve two slots in s.events for ProcessStarted and ProcessExited so
		// a full initial output window can never overflow the receive buffer.
		if started.GetId() == "" ||
			started.GetChunkLimit() <= 0 || started.GetChunkLimit() > channelwire.ExecMaxChunkBytes ||
			started.GetInitialOutputCredit() == 0 || started.GetInitialOutputCredit() > channelwire.ExecClientEventBuf-2 ||
			(s.stdinEnabled && (started.GetInitialInputCredit() == 0 || started.GetInitialInputCredit() > channelwire.ExecMaxOrderedRelayFrames)) {
			return nil, 0, nil, errors.New("invalid process session")
		}
		s.startedSeen = true
		s.chunkLimit = int(started.GetChunkLimit())
		s.outputCreditBatch = min(channelwire.ExecOutputCreditBatch, max(1, int(started.GetInitialOutputCredit())/2))
		if s.stdinEnabled {
			s.inputWindow = tunnelflow.NewWindow(int(started.GetInitialInputCredit()))
		}
		return nil, 0, nil, s.enqueueEventLocked(ev)

	case *pb.ExecuteProcessEvent_InputCredit:
		if !s.startedSeen {
			return nil, 0, nil, errors.New("process event received before started")
		}
		if !s.stdinEnabled || s.inputWindow == nil || kind.InputCredit == 0 {
			return nil, 0, nil, errors.New("invalid process input credit")
		}
		return s.inputWindow, uint64(kind.InputCredit), nil, nil

	case *pb.ExecuteProcessEvent_InputClosed:
		if !s.startedSeen {
			return nil, 0, nil, errors.New("process event received before started")
		}
		if !s.stdinEnabled || s.inputWindow == nil || !kind.InputClosed {
			return nil, 0, nil, errors.New("invalid process input closed event")
		}
		return nil, 0, s.inputWindow, nil

	case *pb.ExecuteProcessEvent_Stdout:
		return nil, 0, nil, s.enqueueOutputLocked(ev, len(kind.Stdout))

	case *pb.ExecuteProcessEvent_Stderr:
		return nil, 0, nil, s.enqueueOutputLocked(ev, len(kind.Stderr))

	case *pb.ExecuteProcessEvent_Exited:
		if !s.startedSeen {
			return nil, 0, nil, errors.New("process event received before started")
		}
		if kind.Exited == nil || (kind.Exited.ExitCode == nil && !kind.Exited.TimedOut && kind.Exited.Failure == "") {
			return nil, 0, nil, errors.New("invalid process exit event")
		}
		return nil, 0, nil, s.enqueueEventLocked(ev)

	default:
		return nil, 0, nil, errors.New("empty process event")
	}
}

func (s *execProcessStream) enqueueOutputLocked(ev *pb.ExecuteProcessEvent, size int) error {
	if !s.startedSeen {
		return errors.New("process event received before started")
	}
	if size > s.chunkLimit || size > channelwire.ExecMaxChunkBytes {
		return errors.New("process output chunk exceeds limit")
	}
	return s.enqueueEventLocked(ev)
}

func (s *execProcessStream) enqueueEventLocked(ev *pb.ExecuteProcessEvent) error {
	select {
	case s.events <- ev:
		return nil
	default:
		return errors.New("process output credit exceeded")
	}
}

func (s *execProcessStream) failLocked(err error, remote bool) *tunnelflow.Window {
	if !s.closed {
		s.err = err
	}
	s.closed = true
	if remote {
		s.remoteClosed = true
	}
	return s.inputWindow
}

func (s *execProcessStream) failLocal(err error) {
	s.mu.Lock()
	win := s.failLocked(err, false)
	s.mu.Unlock()
	s.finishShutdown(win)
}

func (s *execProcessStream) failRemote(err error) {
	s.mu.Lock()
	win := s.failLocked(err, true)
	s.mu.Unlock()
	s.finishShutdown(win)
}

func (s *execProcessStream) closeLocal() (wasRemoteClosed bool) {
	s.mu.Lock()
	wasRemoteClosed = s.remoteClosed
	s.closed = true
	win := s.inputWindow
	s.mu.Unlock()
	s.finishShutdown(win)
	return wasRemoteClosed
}

func (s *execProcessStream) closeRemote() {
	s.mu.Lock()
	s.closed = true
	s.remoteClosed = true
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

func (s *execProcessStream) Next(ctx context.Context) (*pb.ExecuteProcessEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case ev := <-s.events:
		return ev, nil
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case ev := <-s.events:
		return ev, nil
	case <-s.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		select {
		case ev := <-s.events:
			return ev, nil
		default:
		}
		s.mu.Lock()
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, io.EOF
	}
}

// InputEnded reports whether standard input has already been closed by the
// remote process or by stream shutdown.
func (s *execProcessStream) InputEnded() bool {
	select {
	case <-s.inputClosed:
		return true
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *execProcessStream) checkInputOpen(ctx context.Context) error {
	if s.InputEnded() {
		return errExecInputClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errExecInputClosed
	}
	return nil
}

func (s *execProcessStream) acquireInputCredit(ctx context.Context) error {
	s.mu.Lock()
	closed := s.closed
	win := s.inputWindow
	s.mu.Unlock()
	if closed || win == nil {
		return errExecInputClosed
	}
	if err := s.checkInputOpen(ctx); err != nil {
		return err
	}
	if err := win.Acquire(ctx); err != nil {
		if errors.Is(err, tunnelflow.ErrWindowClosed) {
			return errExecInputClosed
		}
		return err
	}
	return s.checkInputOpen(ctx)
}

func (s *execProcessStream) sendInputFrame(ctx context.Context, input *pb.ExecuteProcessInput) error {
	select {
	case <-s.done:
		return nil
	default:
	}
	payload, err := proto.Marshal(input)
	if err != nil {
		return &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	if s.tr.sendFrame == nil {
		return nil
	}
	return s.tr.sendFrame(ctx, payload)
}

func (s *execProcessStream) SendInput(ctx context.Context, data []byte, eof bool) error {
	if len(data) > 0 {
		if err := s.acquireInputCredit(ctx); err != nil {
			return err
		}
	} else if err := s.checkInputOpen(ctx); err != nil {
		return err
	}
	err := s.sendInputFrame(ctx, &pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Stdin{
			Stdin: &pb.ProcessStdinChunk{Data: data, Eof: eof},
		},
	})
	if err != nil && s.InputEnded() {
		return errExecInputClosed
	}
	return err
}

// AckOutput records one consumed stdout or stderr event and sends a batched
// output_credit replenishment whenever the batch threshold is reached.
func (s *execProcessStream) AckOutput(ctx context.Context) error {
	s.mu.Lock()
	s.unackedOutput++
	batch := s.outputCreditBatch
	if s.unackedOutput < batch {
		s.mu.Unlock()
		return nil
	}
	n := s.unackedOutput
	s.unackedOutput = 0
	s.mu.Unlock()
	return s.sendInputFrame(ctx, &pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(n)},
	})
}

func (s *execProcessStream) Cancel() {
	s.cancelOnce.Do(func() {
		wasRemoteClosed := s.closeLocal()
		if s.tr.closeReader != nil {
			s.tr.closeReader()
		}
		if wasRemoteClosed || s.tr.cancelRemote == nil {
			return
		}
		cancelCtx, stop := context.WithTimeout(context.WithoutCancel(s.cancelBaseCtx), execCancelTimeout)
		defer stop()
		s.tr.cancelRemote(cancelCtx)
	})
}
