package development

import (
	"context"
	"crypto/rand"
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
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
	"google.golang.org/protobuf/proto"
)

type process struct {
	owner     *procutil.ProcessOwner
	input     sync.Mutex
	read      sync.Mutex
	readToken string
	stdin     io.WriteCloser
	output    chan *pb.ExecuteProcessResponse
	ctx       context.Context
}

type processWriter struct {
	p      *process
	stderr bool
	size   int
}

func (w processWriter) Write(data []byte) (int, error) {
	total := 0
	for len(data) > 0 {
		n := min(len(data), w.size)
		b := append([]byte(nil), data[:n]...)
		msg := &pb.ExecuteProcessResponse{}
		if w.stderr {
			msg.Stderr = b
		} else {
			msg.Stdout = b
		}
		select {
		case w.p.output <- msg:
		case <-w.p.ctx.Done():
			return total, w.p.ctx.Err()
		}
		total += n
		data = data[n:]
	}
	return total, nil
}

func command(ctx context.Context, spec *pb.ProcessSpec, dir string) (*exec.Cmd, error) {
	if len(spec.GetArgv()) == 0 || spec.Argv[0] == "" || !filepath.IsAbs(dir) || spec.TimeoutMs < 0 || spec.TimeoutMs > int64((24*time.Hour)/time.Millisecond) {
		return nil, errors.New("invalid command, directory or timeout")
	}
	for _, arg := range spec.Argv {
		if strings.ContainsRune(arg, 0) {
			return nil, errors.New("command arguments cannot contain NUL")
		}
	}
	for _, v := range spec.Env {
		key, _, ok := strings.Cut(v, "=")
		if !ok || key == "" || strings.ContainsRune(v, 0) || strings.HasPrefix(strings.ToUpper(key), "LEAPMUX_CONTROL_") {
			return nil, errors.New("invalid environment assignment")
		}
	}
	program := spec.Argv[0]
	if filepath.Base(program) == program {
		for _, v := range slices.Backward(spec.Env) {
			key, path, _ := strings.Cut(v, "=")
			if key != "PATH" && (runtime.GOOS != "windows" || !strings.EqualFold(key, "PATH")) {
				continue
			}
			program = ""
			for _, base := range filepath.SplitList(path) {
				if !filepath.IsAbs(base) {
					continue
				}
				if resolved, err := exec.LookPath(filepath.Join(base, spec.Argv[0])); err == nil {
					program = resolved
					break
				}
			}
			if program == "" {
				return nil, fmt.Errorf("cannot find %q in the supplied PATH", spec.Argv[0])
			}
			break
		}
	}
	cmd := exec.CommandContext(ctx, program, spec.Argv[1:]...)
	cmd.Args[0] = spec.Argv[0]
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
	owner              *procutil.ProcessOwner
	readEnds           [2]*commandOutputPipe
	copyErrors         chan error
	stopTracking       func() error
	cleanupUnconfirmed bool
}

func startTrackedCommand(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer) (*trackedCommand, error) {
	c := &trackedCommand{owner: procutil.PrepareProcess(cmd), copyErrors: make(chan error, 2)}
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

func (c *trackedCommand) wait(ctx context.Context, stopDeadline context.CancelFunc) (*pb.ExecuteProcessResponse, error) {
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

func commandOutcome(owner *procutil.ProcessOwner, cause, waitErr, cleanupErr, drainErr error) *pb.ExecuteProcessResponse {
	res := &pb.ExecuteProcessResponse{}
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

func (m *Manager) startProcess(c channel.Caller, spec *pb.ProcessSpec, limit int32) (*pb.ExecuteProcessResponse, error) {
	dir := spec.Dir
	if dir == "" {
		dir = m.home
	}
	delivery, cancel := context.WithCancel(m.ctx)
	ctx, stop := context.WithCancelCause(delivery)
	p := &process{output: make(chan *pb.ExecuteProcessResponse, 8), ctx: delivery}
	started := false
	defer func() {
		if !started {
			stop(nil)
			cancel()
			if p.stdin != nil {
				_ = p.stdin.Close()
			}
		}
	}()
	cmd, err := command(ctx, spec, dir)
	if err != nil {
		return nil, err
	}
	if spec.Stdin {
		p.stdin, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	m.jobs.Add(1)
	m.mu.Unlock()
	defer func() {
		if !started {
			m.jobs.Done()
		}
	}()
	s, err := m.admit(c, p, cancel)
	if err != nil {
		return nil, err
	}
	stdout := processWriter{p: p, size: int(limit)}
	stderr := processWriter{p: p, stderr: true, size: int(limit)}
	owned, err := startTrackedCommand(cmd, m.clock, stdout, stderr)
	if err != nil {
		m.retire(s, 0)
		return nil, err
	}
	p.owner = owned.owner
	started = true
	stopInput := func() bool { return false }
	if stdin := p.stdin; stdin != nil {
		// Closing the pipe does not need the mutex held by a blocked write.
		stopInput = context.AfterFunc(ctx, func() { _ = stdin.Close() })
	}
	var stopTimeout context.CancelFunc
	if spec.TimeoutMs > 0 {
		stopTimeout = m.processDeadline(time.Duration(spec.TimeoutMs)*time.Millisecond, stop)
	}
	go func() {
		defer m.jobs.Done()
		defer stop(nil)
		defer stopInput()
		result, _ := owned.wait(ctx, stopTimeout)
		select {
		case p.output <- result:
		case <-delivery.Done():
		}
		close(p.output)
	}()
	return &pb.ExecuteProcessResponse{Id: s.id, ChunkLimit: limit}, nil
}

// ExecuteProcess lets input proceed while a read waits for output.
func (m *Manager) ExecuteProcess(ctx context.Context, c channel.Caller, r *pb.ExecuteProcessRequest, budget int64) (*pb.ExecuteProcessResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 || len(r.Input) > int(limit) {
		return nil, errors.New("invalid process chunk size")
	}
	if r.ReadToken != "" && (r.Start != nil || r.Cancel || r.Eof || len(r.Input) > 0) {
		return nil, errors.New("only process output reads accept a read token")
	}
	if r.Start != nil {
		if r.Id != "" || r.Cancel || r.Eof || len(r.Input) > 0 {
			return nil, errors.New("invalid process start")
		}
		if int64(proto.Size(r)) > budget {
			return nil, errors.New("process metadata exceeds channel budget")
		}
		return m.startProcess(c, r.Start, limit)
	}
	s, p, err := lookup[process](m, c, r.Id)
	if err != nil {
		return nil, err
	}
	if r.Cancel {
		m.retire(s, 0)
		return &pb.ExecuteProcessResponse{}, nil
	}
	if r.Eof || len(r.Input) > 0 {
		return p.writeInput(r)
	}
	if !p.read.TryLock() {
		return nil, fmt.Errorf("%w: a process output read is already in progress", ErrRefused)
	}
	defer p.read.Unlock()
	if r.ReadToken != p.readToken {
		return nil, fmt.Errorf("%w: invalid process output token", ErrRefused)
	}
	timer := m.clock.NewTimer(10 * time.Second)
	defer timer.Stop()
	var result *pb.ExecuteProcessResponse
	select {
	case msg, ok := <-p.output:
		if !ok {
			return nil, errors.New("process output is closed")
		}
		if msg.ExitCode != nil || msg.Failure != "" || msg.TimedOut {
			m.retire(s, 0)
			return msg, nil
		}
		result = msg
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		result = &pb.ExecuteProcessResponse{}
	}
	// The client can receive a reply before the transport returns from
	// sending it. Only that reply gives the client the next read token.
	p.readToken = rand.Text()
	result.NextReadToken = p.readToken
	return result, nil
}

func (p *process) writeInput(r *pb.ExecuteProcessRequest) (*pb.ExecuteProcessResponse, error) {
	p.input.Lock()
	defer p.input.Unlock()
	if p.stdin == nil {
		return &pb.ExecuteProcessResponse{Failure: "process input is closed"}, nil
	}
	var err error
	if len(r.Input) > 0 {
		_, err = p.stdin.Write(r.Input)
	}
	closed := errors.Is(err, os.ErrClosed) || processInputPipeClosed(err)
	if closed || r.Eof {
		// A child may leave its parent as soon as stdin reaches EOF.
		// CaptureBeforeStop retains any capture error for the final result.
		if r.Eof && !closed && runtime.GOOS != "windows" {
			_ = p.owner.CaptureBeforeStop()
		}
		closeErr := p.stdin.Close()
		p.stdin = nil
		if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			return nil, errors.Join(err, closeErr)
		}
	}
	if closed {
		// This acknowledgement ends only the input stream. The final
		// process outcome still arrives through a read request.
		return &pb.ExecuteProcessResponse{Failure: "process input is closed"}, nil
	}
	return &pb.ExecuteProcessResponse{}, err
}
