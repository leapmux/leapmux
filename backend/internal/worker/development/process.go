package development

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
)

type process struct {
	input  sync.Mutex
	stdin  io.WriteCloser
	output chan *pb.ExecuteProcessResponse
	ctx    context.Context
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
	cmd := exec.CommandContext(ctx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = dir
	cmd.Env = envutil.PinEnv(envutil.StripByPrefix(cmd.Environ(), "LEAPMUX_CONTROL_"), spec.Env...)
	procutil.DetachFromTerminal(cmd)
	procutil.HideConsoleWindow(cmd)
	return cmd, nil
}

func waitCommand(ctx context.Context, owner *procutil.ProcessOwner) *pb.ExecuteProcessResponse {
	waitErr := owner.Wait()
	closeErr := owner.Close()
	res := &pb.ExecuteProcessResponse{}
	var exit *exec.ExitError
	switch {
	case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		res.TimedOut = true
	case ctx.Err() != nil:
		res.Failure = ctx.Err().Error()
	case closeErr != nil:
		res.Failure = fmt.Sprintf("process cleanup unconfirmed: %v", closeErr)
	case waitErr != nil && !errors.As(waitErr, &exit):
		res.Failure = fmt.Sprintf("process output or cleanup incomplete: %v", waitErr)
	default:
		state := owner.ProcessState()
		code := int32(state.ExitCode())
		if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			res.Signal = int32(status.Signal())
			code = 128 + res.Signal
		}
		res.ExitCode = &code
	}
	return res
}

func (m *Manager) startProcess(c channel.Caller, spec *pb.ProcessSpec, limit int32) (*pb.ExecuteProcessResponse, error) {
	dir := spec.Dir
	if dir == "" {
		dir = m.home
	}
	delivery, cancel := context.WithCancel(m.ctx)
	ctx, stop := context.WithCancelCause(delivery)
	p := &process{output: make(chan *pb.ExecuteProcessResponse, 8), ctx: ctx}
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
	cmd.Stdout = processWriter{p, false, int(limit)}
	cmd.Stderr = processWriter{p, true, int(limit)}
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
	owner := procutil.PrepareProcess(cmd)
	if err = owner.Start(); err != nil {
		m.retire(s, 0)
		return nil, err
	}
	started = true
	stopTimeout := func() {}
	if spec.TimeoutMs > 0 {
		timer := m.clock.AfterFunc(time.Duration(spec.TimeoutMs)*time.Millisecond, func() { stop(context.DeadlineExceeded) })
		stopTimeout = func() { timer.Stop() }
	}
	go func() {
		defer m.jobs.Done()
		defer stop(nil)
		defer stopTimeout()
		result := waitCommand(ctx, owner)
		select {
		case p.output <- result:
		case <-delivery.Done():
		}
		close(p.output)
	}()
	return &pb.ExecuteProcessResponse{Id: s.id, ChunkLimit: limit}, nil
}

func (m *Manager) ExecuteProcess(ctx context.Context, c channel.Caller, r *pb.ExecuteProcessRequest, budget int64) (*pb.ExecuteProcessResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 || len(r.Input) > int(limit) {
		return nil, errors.New("invalid process chunk size")
	}
	if r.Start != nil {
		if r.Id != "" || r.Cancel || r.Eof || len(r.Input) > 0 {
			return nil, errors.New("invalid process start")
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
		p.input.Lock()
		defer p.input.Unlock()
		if p.stdin == nil {
			return nil, errors.New("process input is closed")
		}
		if len(r.Input) > 0 {
			_, err = p.stdin.Write(r.Input)
		}
		if r.Eof {
			err = errors.Join(err, p.stdin.Close())
			p.stdin = nil
		}
		return &pb.ExecuteProcessResponse{}, err
	}
	timer := m.clock.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case msg, ok := <-p.output:
		if !ok {
			return nil, errors.New("process output is closed")
		}
		if msg.ExitCode != nil || msg.Failure != "" || msg.TimedOut {
			m.retire(s, 0)
		}
		return msg, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return &pb.ExecuteProcessResponse{}, nil
	}
}
