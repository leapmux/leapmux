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
	"github.com/leapmux/leapmux/internal/cli/control/innerstream"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/tunnel"
)

const execCancelTimeout = 3 * time.Second

// errExecInputClosed reports that the remote process or stream stopped
// accepting standard input before the caller finished sending it.
var errExecInputClosed = errors.New("process input closed")

type execChannelTransport interface {
	innerstream.Channel
	ClosedErr() error
}

type execProcessStream struct {
	stdinEnabled    bool
	classifySendErr func(error) error

	mu                sync.Mutex
	raw               *innerstream.Stream
	inputWindow       *tunnelflow.Window
	chunkLimit        int
	outputCreditBatch int
	unackedOutput     int
	startedSeen       bool
	closed            bool
	err               error

	events          chan *pb.ExecuteProcessEvent
	done            chan struct{}
	doneOnce        sync.Once
	inputClosed     chan struct{}
	inputClosedOnce sync.Once
	cancelOnce      sync.Once
}

func newExecProcessStream(stdinEnabled bool, classifySendErr func(error) error) *execProcessStream {
	return &execProcessStream{
		stdinEnabled:      stdinEnabled,
		classifySendErr:   classifySendErr,
		outputCreditBatch: channelwire.ExecOutputCreditBatch,
		events:            make(chan *pb.ExecuteProcessEvent, channelwire.ExecClientEventBuf),
		done:              make(chan struct{}),
		inputClosed:       make(chan struct{}),
	}
}

func (s *execProcessStream) attach(raw *innerstream.Stream) {
	s.mu.Lock()
	s.raw = raw
	alreadyClosed := s.closed
	s.mu.Unlock()
	if alreadyClosed {
		raw.Cancel()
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
	stream := newExecProcessStream(stdinEnabled, func(err error) error {
		return channelStreamError(ch, err)
	})
	raw, err := innerstream.OpenChannel(ctx, ch, method, payload, innerstream.Callbacks{
		OnFrame: stream.handleFrame,
		OnRejected: func(rejErr error) {
			stream.fail(&codedRPCError{Code: stageRPCFailed, Cause: inBandError(rejErr)})
		},
		OnClosed: func(closeErr error) {
			stream.fail(channelStreamError(ch, closeErr))
		},
		OnCancel:      stream.fail,
		CancelTimeout: execCancelTimeout,
	})
	if err != nil {
		return nil, channelRPCError(err)
	}
	stream.attach(raw)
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
	stream := newExecProcessStream(stdinEnabled, func(err error) error {
		return classifyLocalIPCExecErr(err, true)
	})
	raw, err := innerstream.OpenLocalIPC(ctx, ipcClient, workerID, method, payload, innerstream.Callbacks{
		OnFrame: stream.handleFrame,
		OnClosed: func(recvErr error) {
			if recvErr == nil {
				stream.closeStream()
				return
			}
			stream.mu.Lock()
			alreadyClosed := stream.closed
			started := stream.startedSeen
			stream.mu.Unlock()
			if alreadyClosed {
				return
			}
			stream.fail(classifyLocalIPCExecErr(recvErr, started))
		},
		OnCancel:      stream.fail,
		CancelTimeout: execCancelTimeout,
	})
	if err != nil {
		return nil, classifyLocalIPCExecErr(err, false)
	}
	stream.attach(raw)
	return stream, nil
}

func classifyLocalIPCExecErr(err error, startedSeen bool) error {
	if !startedSeen {
		if classifyConnectCode(err) {
			return &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
		}
		return &codedRPCError{Code: stageRPCFailed, Cause: err}
	}
	// After ProcessStarted, a dropped local IPC socket surfaces as CodeUnavailable
	// or as a Connect error wrapping io.ErrUnexpectedEOF. Classify abrupt EOF and
	// any uncoded client error as CodeUnavailable so outcome_unknown and
	// ExitUnavailable hold, while preserving explicit server CodeInternal errors.
	if errors.Is(err, io.ErrUnexpectedEOF) || !errors.As(err, new(*connect.Error)) {
		return &codedRPCError{
			Code:  stageRPCFailed,
			Cause: connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err),
		}
	}
	return &codedRPCError{Code: stageRPCFailed, Cause: err}
}

func (s *execProcessStream) handleFrame(msg *pb.InnerStreamMessage) bool {
	if msg == nil {
		return false
	}
	if rpcErr := inBandRPCError(msg.GetError()); rpcErr != nil {
		s.fail(rpcErr)
		return true
	}

	var ev pb.ExecuteProcessEvent
	hasPayload := len(msg.GetPayload()) > 0
	if hasPayload {
		if err := proto.Unmarshal(msg.GetPayload(), &ev); err != nil {
			s.fail(errors.New("malformed process event"))
			return msg.GetEnd()
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return msg.GetEnd()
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
		win := s.failLocked(protoErr)
		s.mu.Unlock()
		s.finishShutdown(win)
		return msg.GetEnd()
	}
	var shutdownWin *tunnelflow.Window
	end := msg.GetEnd()
	if end {
		s.closed = true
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
	return end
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
		if !s.stdinEnabled || s.inputWindow == nil || kind.InputClosed == nil {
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

func (s *execProcessStream) failLocked(err error) *tunnelflow.Window {
	if !s.closed {
		s.err = err
	}
	s.closed = true
	return s.inputWindow
}

func (s *execProcessStream) fail(err error) {
	s.mu.Lock()
	win := s.failLocked(err)
	s.mu.Unlock()
	s.finishShutdown(win)
}

func (s *execProcessStream) closeStream() {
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
	s.mu.Lock()
	raw := s.raw
	s.mu.Unlock()
	if raw == nil {
		return nil
	}
	if err := raw.Send(ctx, payload); err != nil {
		if errors.Is(err, innerstream.ErrClosed) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.classifySendErr != nil {
			return s.classifySendErr(err)
		}
		return err
	}
	return nil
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
		s.closeStream()
		s.mu.Lock()
		raw := s.raw
		s.mu.Unlock()
		if raw != nil {
			raw.Cancel()
		}
	})
}
