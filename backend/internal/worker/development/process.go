package development

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/validate"
)

const maxQueuedProcessSignals = 16

type execProtocolError struct {
	code    codes.Code
	message string
}

type execStreamSender struct {
	sender         channel.ResponseWriter
	deliveryCtx    context.Context
	cancelDelivery context.CancelFunc
	outputWindow   *tunnelflow.Window

	mu     sync.Mutex
	failed bool
	ended  bool
}

func (s *execStreamSender) sendRaw(msg *pb.InnerStreamMessage) error {
	if err := s.deliveryCtx.Err(); err != nil {
		return err
	}
	return channel.SendStreamContext(s.deliveryCtx, s.sender, msg)
}

func (s *execStreamSender) sendEvent(event *pb.ExecuteProcessEvent, end bool) error {
	payload, err := proto.Marshal(event)
	if err != nil {
		s.markFailed()
		return err
	}
	msg := &pb.InnerStreamMessage{Payload: payload, End: end}
	s.mu.Lock()
	if s.ended || s.failed {
		s.mu.Unlock()
		return context.Canceled
	}
	err = s.sendRaw(msg)
	if err != nil {
		s.failed = true
		s.mu.Unlock()
		s.cancelDelivery()
		s.outputWindow.Close()
		return err
	}
	if end {
		s.ended = true
	}
	s.mu.Unlock()
	return nil
}

func (s *execStreamSender) markFailed() {
	s.mu.Lock()
	s.failed = true
	s.mu.Unlock()
	s.cancelDelivery()
	s.outputWindow.Close()
}

func (s *execStreamSender) sendError(code codes.Code, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.ended = true
	_ = s.sender.SendError(int32(code), message)
}

// finish sends the final frame of the stream. exited is nil when the client never
// received ProcessStarted.
func (s *execStreamSender) finish(ctrl *execStreamController, exited *pb.ProcessExited) {
	if exited != nil && ctrl.protocolError() == nil && !ctrl.isCanceled() && s.deliveryCtx.Err() == nil {
		event := &pb.ExecuteProcessEvent{Event: &pb.ExecuteProcessEvent_Exited{Exited: exited}}
		if s.sendEvent(event, true) == nil {
			return
		}
	}
	// A protocol violation can arrive at any point above, also while the frame
	// waits for the transport. failProtocol records the error before it cancels
	// deliveryCtx, so this read finds each violation that withheld ProcessExited.
	if pe := ctrl.protocolError(); pe != nil {
		s.sendError(pe.code, pe.message)
		return
	}
	s.sendBestEffortEnd()
}

func (s *execStreamSender) sendBestEffortEnd() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || s.failed {
		return
	}
	s.ended = true
	_ = s.sender.SendStream(&pb.InnerStreamMessage{End: true})
}

func notifyChan(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func validProcessSignal(sig pb.ProcessSignal) bool {
	switch sig {
	case pb.ProcessSignal_PROCESS_SIGNAL_INT,
		pb.ProcessSignal_PROCESS_SIGNAL_TERM,
		pb.ProcessSignal_PROCESS_SIGNAL_KILL,
		pb.ProcessSignal_PROCESS_SIGNAL_HUP:
		return true
	default:
		return false
	}
}

// execStreamController receives follow-up ExecuteProcessInput frames and stream
// cancellation without blocking the Hub-to-Worker receive loop.
type execStreamController struct {
	stdinEnabled   bool
	chunkLimit     int
	outputWindow   *tunnelflow.Window
	cancelDelivery context.CancelFunc

	stateMu  sync.Mutex
	canceled bool
	protoErr *execProtocolError

	stdinMu     sync.Mutex
	stdinChunks [][]byte
	stdinEOF    bool
	inputClosed bool
	stdinWake   chan struct{}

	sigMu      sync.Mutex
	sigPending []pb.ProcessSignal
	sigWake    chan struct{}
}

func newExecStreamController(stdinEnabled bool, chunkLimit int, outputWindow *tunnelflow.Window, cancelDelivery context.CancelFunc) *execStreamController {
	return &execStreamController{
		stdinEnabled:   stdinEnabled,
		chunkLimit:     chunkLimit,
		outputWindow:   outputWindow,
		cancelDelivery: cancelDelivery,
		stdinWake:      make(chan struct{}, 1),
		sigWake:        make(chan struct{}, 1),
	}
}

func (c *execStreamController) OnClientFrame(payload []byte) {
	c.stateMu.Lock()
	stopped := c.canceled || c.protoErr != nil
	c.stateMu.Unlock()
	if stopped {
		return
	}
	var input pb.ExecuteProcessInput
	if err := proto.Unmarshal(payload, &input); err != nil {
		c.failProtocol(codes.InvalidArgument, "malformed process input frame")
		return
	}
	switch action := input.Action.(type) {
	case *pb.ExecuteProcessInput_OutputCredit:
		if action.OutputCredit == 0 {
			c.failProtocol(codes.InvalidArgument, "output credit must be positive")
			return
		}
		c.outputWindow.Grant(uint64(action.OutputCredit))
	case *pb.ExecuteProcessInput_Signal:
		if !validProcessSignal(action.Signal) {
			c.failProtocol(codes.InvalidArgument, "invalid process signal")
			return
		}
		c.sigMu.Lock()
		if len(c.sigPending) < maxQueuedProcessSignals {
			c.sigPending = append(c.sigPending, action.Signal)
		} else if action.Signal == pb.ProcessSignal_PROCESS_SIGNAL_KILL {
			c.sigPending[len(c.sigPending)-1] = pb.ProcessSignal_PROCESS_SIGNAL_KILL
		}
		c.sigMu.Unlock()
		notifyChan(c.sigWake)
	case *pb.ExecuteProcessInput_Stdin:
		if !c.stdinEnabled {
			c.failProtocol(codes.FailedPrecondition, "process input is not enabled")
			return
		}
		data := action.Stdin.GetData()
		eof := action.Stdin.GetEof()
		if len(data) == 0 && !eof {
			c.failProtocol(codes.InvalidArgument, "process input chunk is empty")
			return
		}
		if len(data) > c.chunkLimit {
			c.failProtocol(codes.InvalidArgument, "process input chunk exceeds limit")
			return
		}
		c.stdinMu.Lock()
		if c.stdinEOF {
			c.stdinMu.Unlock()
			c.failProtocol(codes.FailedPrecondition, "process input already closed")
			return
		}
		if c.inputClosed {
			if eof {
				c.stdinEOF = true
			}
			c.stdinMu.Unlock()
			return
		}
		if len(data) > 0 {
			if len(c.stdinChunks) >= channelwire.ExecInitialInputCredit {
				c.stdinMu.Unlock()
				c.failProtocol(codes.ResourceExhausted, "process input credit exceeded")
				return
			}
			c.stdinChunks = append(c.stdinChunks, append([]byte(nil), data...))
		}
		if eof {
			c.stdinEOF = true
		}
		c.stdinMu.Unlock()
		notifyChan(c.stdinWake)
	default:
		c.failProtocol(codes.InvalidArgument, "process input action is required")
	}
}

func (c *execStreamController) OnCancel() {
	c.cancel()
}

func (c *execStreamController) cancel() {
	c.stateMu.Lock()
	c.canceled = true
	c.stateMu.Unlock()
	c.cancelDelivery()
	c.outputWindow.Close()
	notifyChan(c.stdinWake)
	notifyChan(c.sigWake)
}

func (c *execStreamController) failProtocol(code codes.Code, message string) {
	c.stateMu.Lock()
	if c.protoErr == nil {
		c.protoErr = &execProtocolError{code: code, message: message}
	}
	c.stateMu.Unlock()
	c.cancelDelivery()
	c.outputWindow.Close()
	notifyChan(c.stdinWake)
	notifyChan(c.sigWake)
}

func (c *execStreamController) protocolError() *execProtocolError {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.protoErr
}

func (c *execStreamController) isCanceled() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.canceled
}

func (c *execStreamController) markInputClosed() {
	c.stdinMu.Lock()
	c.inputClosed = true
	c.stdinChunks = nil
	c.stdinMu.Unlock()
}

func (c *execStreamController) popStdin() (chunk []byte, eof bool, closed bool) {
	c.stdinMu.Lock()
	defer c.stdinMu.Unlock()
	if c.inputClosed {
		return nil, false, true
	}
	if len(c.stdinChunks) > 0 {
		chunk = c.stdinChunks[0]
		c.stdinChunks[0] = nil
		c.stdinChunks = c.stdinChunks[1:]
		if len(c.stdinChunks) == 0 {
			c.stdinChunks = nil
		}
		return chunk, false, false
	}
	if c.stdinEOF {
		return nil, true, false
	}
	return nil, false, false
}

func (c *execStreamController) popSignal() (pb.ProcessSignal, bool) {
	c.sigMu.Lock()
	defer c.sigMu.Unlock()
	if len(c.sigPending) == 0 {
		return pb.ProcessSignal_PROCESS_SIGNAL_UNSPECIFIED, false
	}
	sig := c.sigPending[0]
	c.sigPending = c.sigPending[1:]
	if len(c.sigPending) == 0 {
		c.sigPending = nil
	}
	return sig, true
}

type processWriter struct {
	sender       *execStreamSender
	outputWindow *tunnelflow.Window
	deliveryCtx  context.Context
	startedSent  <-chan struct{}
	stderr       bool
	size         int
}

func (w processWriter) Write(data []byte) (int, error) {
	select {
	case <-w.startedSent:
	case <-w.deliveryCtx.Done():
		return 0, w.deliveryCtx.Err()
	}
	total := 0
	for len(data) > 0 {
		if err := w.deliveryCtx.Err(); err != nil {
			return total, err
		}
		if err := w.outputWindow.Acquire(w.deliveryCtx); err != nil {
			return total, err
		}
		if err := w.deliveryCtx.Err(); err != nil {
			return total, err
		}
		n := min(len(data), w.size)
		b := append([]byte(nil), data[:n]...)
		event := &pb.ExecuteProcessEvent{}
		if w.stderr {
			event.Event = &pb.ExecuteProcessEvent_Stderr{Stderr: b}
		} else {
			event.Event = &pb.ExecuteProcessEvent_Stdout{Stdout: b}
		}
		if err := w.sender.sendEvent(event, false); err != nil {
			return total, err
		}
		total += n
		data = data[n:]
	}
	return total, nil
}

func execChunkLimit(budget int64) int32 {
	if budget < 1024 {
		return 0
	}
	return int32(min(int64(channelwire.ExecMaxChunkBytes), budget/2))
}

func resolveExecDir(rawDir, homeDir string) (string, error) {
	if rawDir == "" {
		if homeDir == "" || !filepath.IsAbs(homeDir) {
			return "", errors.New("invalid working directory")
		}
		return filepath.Clean(homeDir), nil
	}
	return validate.ResolveLiteralPath(rawDir, homeDir)
}

func resolveProgramInEnvPath(name string, env []string) (resolved string, fromEnvPath bool, err error) {
	if filepath.Base(name) != name {
		return name, false, nil
	}
	for _, v := range slices.Backward(env) {
		key, path, _ := strings.Cut(v, "=")
		if key != "PATH" && (runtime.GOOS != "windows" || !strings.EqualFold(key, "PATH")) {
			continue
		}
		for _, base := range filepath.SplitList(path) {
			if !filepath.IsAbs(base) {
				continue
			}
			if found, lookErr := exec.LookPath(filepath.Join(base, name)); lookErr == nil {
				return found, true, nil
			}
		}
		return "", true, fmt.Errorf("cannot find %q in the supplied PATH", name)
	}
	return name, false, nil
}

func command(ctx context.Context, spec *pb.ProcessSpec, dir string) (*exec.Cmd, error) {
	if spec == nil || !filepath.IsAbs(dir) || spec.TimeoutMs < 0 || spec.TimeoutMs > int64((24*time.Hour)/time.Millisecond) {
		return nil, errors.New("invalid command, directory or timeout")
	}
	if !spec.UseShell && spec.Shell != "" {
		return nil, errors.New("shell requires use_shell")
	}
	for _, v := range spec.Env {
		key, _, ok := strings.Cut(v, "=")
		if !ok || key == "" || strings.ContainsRune(v, 0) || strings.HasPrefix(strings.ToUpper(key), "LEAPMUX_CONTROL_") {
			return nil, errors.New("invalid environment assignment")
		}
	}
	var cmd *exec.Cmd
	if spec.UseShell {
		if len(spec.Argv) != 1 || spec.Argv[0] == "" {
			return nil, errors.New("shell execution requires a single non-empty command string")
		}
		if strings.ContainsRune(spec.Argv[0], 0) || strings.ContainsRune(spec.Shell, 0) {
			return nil, errors.New("command arguments cannot contain NUL")
		}
		shellPath := spec.Shell
		if shellPath == "" {
			shellPath = terminal.ResolveDefaultShell()
			if shellPath == "" {
				return nil, errors.New("no default shell is available on this Worker")
			}
		} else {
			resolved, fromEnvPath, err := resolveProgramInEnvPath(shellPath, spec.Env)
			if err != nil {
				return nil, err
			}
			if fromEnvPath {
				shellPath = resolved
			} else {
				lookedUp, err := exec.LookPath(shellPath)
				if err != nil {
					return nil, fmt.Errorf("cannot find shell %q: %w", shellPath, err)
				}
				shellPath = lookedUp
			}
		}
		cmd = exec.CommandContext(ctx, shellPath, terminal.CommandArgs(shellPath, false, spec.Argv[0])...)
	} else {
		if len(spec.Argv) == 0 || spec.Argv[0] == "" {
			return nil, errors.New("invalid command, directory or timeout")
		}
		for _, arg := range spec.Argv {
			if strings.ContainsRune(arg, 0) {
				return nil, errors.New("command arguments cannot contain NUL")
			}
		}
		program, _, err := resolveProgramInEnvPath(spec.Argv[0], spec.Env)
		if err != nil {
			return nil, err
		}
		cmd = exec.CommandContext(ctx, program, spec.Argv[1:]...)
		cmd.Args[0] = spec.Argv[0]
	}
	cmd.Dir = dir
	cmd.Env = envutil.PinEnv(envutil.StripByPrefix(cmd.Environ(), "LEAPMUX_CONTROL_"), spec.Env...)
	procutil.DetachFromTerminal(cmd)
	procutil.HideConsoleWindow(cmd)
	return cmd, nil
}

const processPipeReadTimeout = 5 * time.Second

type commandOutputPipe struct {
	file   *os.File
	mu     sync.Mutex
	exited bool
}

func (p *commandOutputPipe) startDrain() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Apply the deadline to a read already in progress when the child exits.
	if err := p.file.SetReadDeadline(time.Now().Add(processPipeReadTimeout)); err != nil {
		// Windows anonymous pipes are not pollable. Closing the owned Job
		// Object above already closed the child writers. Drain through EOF.
		if errors.Is(err, os.ErrNoDeadline) {
			return nil
		}
		return errors.Join(err, p.file.Close())
	}
	p.exited = true
	return nil
}

func (p *commandOutputPipe) Read(buf []byte) (int, error) {
	p.mu.Lock()
	if p.exited {
		// A write to the destination may have blocked since the previous read.
		if err := p.file.SetReadDeadline(time.Now().Add(processPipeReadTimeout)); err != nil {
			p.mu.Unlock()
			return 0, err
		}
	}
	p.mu.Unlock()
	n, err := p.file.Read(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return n, fmt.Errorf("process output did not drain before the pipe deadline: %w", err)
	}
	return n, err
}

// trackedCommand keeps the pipe and process results independent. os/exec
// suppresses its copy error when the native wait also returns an ExitError.
type trackedCommand struct {
	owner *procutil.ProcessOwner
	// ownerCanceled closes after the owner canceled the command, because the
	// context of the command ended. It stays open when the root exits first.
	ownerCanceled      chan struct{}
	readEnds           [2]*commandOutputPipe
	copyErrors         chan error
	stopTracking       func() error
	cleanupUnconfirmed bool
}

func startTrackedCommand(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer) (*trackedCommand, error) {
	c := &trackedCommand{owner: procutil.PrepareProcess(cmd), ownerCanceled: make(chan struct{}), copyErrors: make(chan error, 2)}
	if cancelOwner := cmd.Cancel; cancelOwner != nil {
		// os/exec calls Cancel at most once.
		cmd.Cancel = func() error {
			defer close(c.ownerCanceled)
			return cancelOwner()
		}
	}
	for i, childEnd := range []*io.Writer{&cmd.Stdout, &cmd.Stderr} {
		readEnd, writeEnd, err := os.Pipe()
		if err != nil {
			c.closeOutput()
			return nil, err
		}
		c.readEnds[i] = &commandOutputPipe{file: readEnd}
		*childEnd = writeEnd
		defer func() { _ = writeEnd.Close() }()
	}
	if err := c.owner.Start(); err != nil {
		c.closeOutput()
		return nil, err
	}
	c.stopTracking = observeCommand(clock, c.owner)
	for i, dst := range []io.Writer{stdout, stderr} {
		go func() {
			_, err := io.Copy(dst, c.readEnds[i])
			c.copyErrors <- err
		}()
	}
	return c, nil
}

func observeCommand(clock quartz.Clock, owner *procutil.ProcessOwner) func() error {
	if runtime.GOOS == "windows" {
		// The Job Object retains descendants after the root exits.
		return func() error { return nil }
	}
	ctx, stop := context.WithCancel(context.Background())
	var observationErr error
	observation := clock.TickerFunc(ctx, 250*time.Millisecond, func() error {
		// Capture creation identities while the original process can establish ownership.
		if _, err := owner.ObserveTree(ctx); err != nil && ctx.Err() == nil {
			observationErr = err
		}
		return nil
	})
	return func() error {
		stop()
		_ = observation.Wait()
		return observationErr
	}
}

func (c *trackedCommand) closeOutput() {
	for _, readEnd := range c.readEnds {
		if readEnd != nil {
			_ = readEnd.file.Close()
		}
	}
}

func (c *trackedCommand) wait(ctx context.Context, stopDeadline context.CancelFunc) (*pb.ProcessExited, error) {
	waitErr := c.owner.Wait()
	cause := context.Cause(ctx)
	if cause != nil && !c.owner.CanceledWhileRunning() && c.owner.ProcessState() != nil && c.owner.ProcessState().Success() {
		cause = nil
	}
	if stopDeadline != nil {
		stopDeadline()
	}
	cleanupErr := errors.Join(c.stopTracking(), c.owner.Close())
	defer c.closeOutput()
	var drainErr error
	for _, pipe := range c.readEnds {
		drainErr = errors.Join(drainErr, pipe.startDrain())
	}
	for range c.readEnds {
		drainErr = errors.Join(drainErr, <-c.copyErrors)
	}
	c.cleanupUnconfirmed = cleanupErr != nil || errors.Is(drainErr, os.ErrDeadlineExceeded)
	return commandOutcome(c.owner, cause, waitErr, cleanupErr, drainErr), cause
}

func commandOutcome(owner *procutil.ProcessOwner, cause, waitErr, cleanupErr, drainErr error) *pb.ProcessExited {
	res := &pb.ProcessExited{}
	var problems []error
	if cleanupErr != nil {
		problems = append(problems, fmt.Errorf("process cleanup unconfirmed: %w", cleanupErr))
	}
	if drainErr != nil {
		problems = append(problems, fmt.Errorf("process output or cleanup incomplete: %w", drainErr))
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		res.TimedOut = true
	case cause != nil:
		problems = append(problems, cause)
	case waitErr != nil && !errors.As(waitErr, &exit):
		problems = append(problems, fmt.Errorf("process output or cleanup incomplete: %w", waitErr))
	case len(problems) == 0:
		state := owner.ProcessState()
		code := int32(state.ExitCode())
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			res.Signal = int32(status.Signal())
			code = 128 + res.Signal
		}
		res.ExitCode = &code
	}
	if err := errors.Join(problems...); err != nil {
		res.Failure = err.Error()
	}
	return res
}

func (m *Manager) processDeadline(duration time.Duration, stop context.CancelCauseFunc) context.CancelFunc {
	timer := m.clock.AfterFunc(duration, func() { stop(context.DeadlineExceeded) })
	return func() { timer.Stop() }
}

// ExecuteProcess runs a non-PTY command and streams ExecuteProcessEvent frames
// while accepting ExecuteProcessInput frames (stdin, output credit, signals).
func (m *Manager) ExecuteProcess(ctx context.Context, c channel.Caller, req *pb.ExecuteProcessRequest, budget int64, sender channel.ResponseWriter) error {
	spec := req.GetSpec()
	if spec == nil {
		return errors.New("process spec is required")
	}
	limit := execChunkLimit(budget)
	if limit == 0 {
		return errors.New("invalid process chunk size")
	}
	if int64(proto.Size(req)) > budget {
		return errors.New("process metadata exceeds channel budget")
	}
	dir, err := resolveExecDir(spec.Dir, m.home)
	if err != nil {
		return err
	}

	deliveryCtx, cancelDelivery := context.WithCancel(m.ctx)
	execCtx, stopExec := context.WithCancelCause(deliveryCtx)
	defer func() {
		stopExec(nil)
		cancelDelivery()
	}()

	cmd, err := command(execCtx, spec, dir)
	if err != nil {
		return err
	}

	outputWindow := tunnelflow.NewWindow(channelwire.ExecInitialOutputCredit)
	defer outputWindow.Close()
	ctrl := newExecStreamController(spec.Stdin, int(limit), outputWindow, cancelDelivery)
	streamSender := &execStreamSender{
		sender:         sender,
		deliveryCtx:    deliveryCtx,
		cancelDelivery: cancelDelivery,
		outputWindow:   outputWindow,
	}
	cancelAll := ctrl.cancel

	stopLink := context.AfterFunc(ctx, cancelAll)
	defer stopLink()

	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return context.Canceled
	}
	m.jobs.Add(1)
	m.mu.Unlock()
	defer m.jobs.Done()

	s, err := m.admitSession(c, nil, cancelAll, false)
	if err != nil {
		return err
	}
	defer m.retire(s, 0)

	release, bound := sender.BindStream(ctrl)
	if !bound {
		return fmt.Errorf("%w: stream binding unavailable", ErrRefused)
	}
	defer release()

	if deliveryCtx.Err() != nil {
		streamSender.finish(ctrl, nil)
		return nil
	}

	var childStdin io.WriteCloser
	var stdinCloseOnce sync.Once
	closeStdin := func() {
		if childStdin != nil {
			stdinCloseOnce.Do(func() { _ = childStdin.Close() })
		}
	}
	if spec.Stdin {
		childStdin, err = cmd.StdinPipe()
		if err != nil {
			return err
		}
		defer closeStdin()
	}

	startedSent := make(chan struct{})
	stdout := processWriter{
		sender:       streamSender,
		outputWindow: outputWindow,
		deliveryCtx:  deliveryCtx,
		startedSent:  startedSent,
		size:         int(limit),
	}
	stderr := processWriter{
		sender:       streamSender,
		outputWindow: outputWindow,
		deliveryCtx:  deliveryCtx,
		startedSent:  startedSent,
		stderr:       true,
		size:         int(limit),
	}
	owned, err := m.startCommand(cmd, m.clock, stdout, stderr)
	if err != nil {
		// exec.Cmd.Start refuses a context that ended after the check above.
		if deliveryCtx.Err() != nil {
			streamSender.finish(ctrl, nil)
			return nil
		}
		return err
	}

	workerDone := make(chan struct{})
	if spec.Stdin {
		// The root can exit as soon as stdin reaches EOF. The owner must first
		// capture the descendants, because a dead root does not lead to them, and
		// record that the root still ran, because a timeout otherwise looks like
		// a normal exit. Its cancellation does both.
		stopStdinCancel := context.AfterFunc(execCtx, func() {
			select {
			case <-owned.ownerCanceled:
				closeStdin()
			case <-workerDone:
			}
		})
		defer stopStdinCancel()
	}
	ownerReady := make(chan struct{})
	close(ownerReady)

	var helpers sync.WaitGroup
	helpers.Go(func() {
		select {
		case <-ownerReady:
		case <-workerDone:
			return
		case <-deliveryCtx.Done():
			return
		}
		for {
			if sig, ok := ctrl.popSignal(); ok {
				signalProcess(owned.owner, sig)
				continue
			}
			select {
			case <-ctrl.sigWake:
			case <-workerDone:
				return
			case <-deliveryCtx.Done():
				return
			}
		}
	})

	var initialInputCredit uint32
	if spec.Stdin {
		initialInputCredit = channelwire.ExecInitialInputCredit
	}
	if err := streamSender.sendEvent(&pb.ExecuteProcessEvent{
		Event: &pb.ExecuteProcessEvent_Started{
			Started: &pb.ProcessStarted{
				Id:                  s.id,
				ChunkLimit:          limit,
				InitialOutputCredit: channelwire.ExecInitialOutputCredit,
				InitialInputCredit:  initialInputCredit,
			},
		},
	}, false); err != nil {
		cancelDelivery()
		outputWindow.Close()
		_, _ = owned.wait(execCtx, nil)
		close(workerDone)
		closeStdin()
		helpers.Wait()
		streamSender.finish(ctrl, nil)
		return nil
	}
	close(startedSent)

	if spec.Stdin {
		helpers.Go(func() {
			writtenSinceGrant := 0
			sendInputClosedOnce := sync.OnceFunc(func() {
				_ = streamSender.sendEvent(&pb.ExecuteProcessEvent{
					Event: &pb.ExecuteProcessEvent_InputClosed{InputClosed: true},
				}, false)
			})
			for {
				chunk, eof, closed := ctrl.popStdin()
				if closed {
					closeStdin()
					return
				}
				if chunk != nil {
					if _, writeErr := childStdin.Write(chunk); writeErr != nil {
						ctrl.markInputClosed()
						closeStdin()
						select {
						case <-workerDone:
							return
						default:
						}
						if errors.Is(writeErr, os.ErrClosed) || processInputPipeClosed(writeErr) {
							sendInputClosedOnce()
						} else {
							ctrl.failProtocol(codes.Internal, fmt.Sprintf("write process input: %v", writeErr))
						}
						return
					}
					writtenSinceGrant++
					if writtenSinceGrant >= channelwire.ExecInputCreditBatch {
						batch := uint32(writtenSinceGrant)
						writtenSinceGrant = 0
						if err := streamSender.sendEvent(&pb.ExecuteProcessEvent{
							Event: &pb.ExecuteProcessEvent_InputCredit{InputCredit: batch},
						}, false); err != nil {
							return
						}
					}
					continue
				}
				if eof {
					// A child may leave its parent as soon as stdin reaches EOF.
					// CaptureBeforeStop retains any capture error for the final result.
					if runtime.GOOS != "windows" {
						_ = owned.owner.CaptureBeforeStop()
					}
					closeStdin()
					return
				}
				select {
				case <-ctrl.stdinWake:
				case <-workerDone:
					return
				case <-deliveryCtx.Done():
					return
				}
			}
		})
	}

	var stopTimeout context.CancelFunc
	if spec.TimeoutMs > 0 {
		stopTimeout = m.processDeadline(time.Duration(spec.TimeoutMs)*time.Millisecond, stopExec)
	}

	exited, _ := owned.wait(execCtx, stopTimeout)
	close(workerDone)
	closeStdin()
	helpers.Wait()

	streamSender.finish(ctrl, exited)
	return nil
}
