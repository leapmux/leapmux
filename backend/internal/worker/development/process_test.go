package development

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/quartz"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/stretchr/testify/require"
)

func advanceProcessClock(ctx context.Context, clock *quartz.Mock, duration time.Duration) {
	for duration > 0 {
		next, ok := clock.Peek()
		if !ok || next > duration {
			clock.Advance(duration).MustWait(ctx)
			return
		}
		clock.Advance(next).MustWait(ctx)
		duration -= next
	}
}

func TestProcessFixture(t *testing.T) {
	if os.Getenv("LM_EXEC_FIXTURE") != "child" {
		return
	}
	if os.Getenv("LEAPMUX_CONTROL_SOCK") != "" {
		os.Exit(12)
	}
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		os.Exit(13)
	}
	if _, err := os.Stderr.Write(bytes.Repeat([]byte{255, 0}, 90000)); err != nil {
		os.Exit(14)
	}
	os.Exit(7)
}

func TestExecuteProcess(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	ctx := testutil.WallClockContext(t)
	c := channel.LocalIPCCaller(userid.MustNew("alice"))
	call := func(req *pb.ExecuteProcessRequest) *pb.ExecuteProcessResponse {
		res, err := m.ExecuteProcess(ctx, c, req, 16384)
		require.NoError(t, err)
		return res
	}
	for _, spec := range []*pb.ProcessSpec{{}, {Argv: []string{"no-such-command-xy"}}, {Argv: []string{"git"}, TimeoutMs: -1}, {Argv: []string{"git"}, Env: []string{"LEAPMUX_CONTROL_SOCK=fixture"}}} {
		_, err := m.ExecuteProcess(ctx, c, &pb.ExecuteProcessRequest{Start: spec}, 16384)
		require.Error(t, err)
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	spec := &pb.ProcessSpec{Argv: []string{exe, "-test.run=^TestProcessFixture$"}, Env: []string{"LM_EXEC_FIXTURE=child"}, Stdin: true}
	id := call(&pb.ExecuteProcessRequest{Start: spec}).Id
	data := []byte{0, 255, 'a'}
	call(&pb.ExecuteProcessRequest{Id: id, Input: data, Eof: true})
	var out, diagnostics []byte
	read := &pb.ExecuteProcessRequest{Id: id}
	for {
		res := call(read)
		read.ReadToken = res.NextReadToken
		require.Empty(t, res.Failure)
		out = append(out, res.Stdout...)
		diagnostics = append(diagnostics, res.Stderr...)
		if res.ExitCode != nil {
			require.EqualValues(t, 7, *res.ExitCode)
			break
		}
	}
	require.Equal(t, data, out)
	require.Equal(t, bytes.Repeat([]byte{255, 0}, 90000), diagnostics)
	// Wait for readiness before advancing the clock. An echo fixture can
	// still write output when cancellation closes its stdin.
	id = call(&pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
		Argv: []string{exe, "-test.run=^TestProcessLifetimeFixture$"},
		Env:  []string{"LM_EXEC_LIFETIME=blocked-input"}, TimeoutMs: 1000,
	}}).Id
	ready := call(&pb.ExecuteProcessRequest{Id: id})
	require.NotEmpty(t, ready.Stdout)
	advanceProcessClock(ctx, clock, time.Second)
	result := call(&pb.ExecuteProcessRequest{Id: id, ReadToken: ready.NextReadToken})
	require.True(t, result.TimedOut, "%v", result)
	require.Nil(t, result.ExitCode)
}

func TestProcessReadToken(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	p := &process{output: make(chan *pb.ExecuteProcessResponse, 1)}
	s, err := m.admit(caller, p, func() {})
	require.NoError(t, err)
	read := &pb.ExecuteProcessRequest{Id: s.id}
	timer := clock.Trap().NewTimer()
	var idle *pb.ExecuteProcessResponse
	var idleErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		idle, idleErr = m.ExecuteProcess(ctx, caller, read, 16384)
	}()
	delay := testutil.WaitForTimer(t, ctx, timer)
	timer.Close()
	_, err = m.ExecuteProcess(ctx, caller, read, 16384)
	require.ErrorIs(t, err, ErrRefused)
	require.ErrorContains(t, err, "already in progress")
	clock.Advance(delay).MustWait(ctx)
	<-done
	require.NoError(t, idleErr)
	require.NotEmpty(t, idle.NextReadToken)
	require.Empty(t, idle.Stdout)
	require.Nil(t, idle.ExitCode)

	p.output <- &pb.ExecuteProcessResponse{Stdout: []byte("first")}
	for _, token := range []string{"", "unrelated"} {
		_, err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: s.id, ReadToken: token}, 16384)
		require.ErrorIs(t, err, ErrRefused)
	}
	read.ReadToken = idle.NextReadToken
	frame, err := m.ExecuteProcess(ctx, caller, read, 16384)
	require.NoError(t, err)
	require.Equal(t, "first", string(frame.Stdout))
	require.NotEmpty(t, frame.NextReadToken)
	require.NotEqual(t, idle.NextReadToken, frame.NextReadToken)
	_, err = m.ExecuteProcess(ctx, caller, read, 16384)
	require.ErrorIs(t, err, ErrRefused)
}

func TestProcessReadTokenRequiresRead(t *testing.T) {
	t.Parallel()
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	for _, req := range []*pb.ExecuteProcessRequest{
		{Start: &pb.ProcessSpec{}}, {Cancel: true}, {Eof: true}, {Input: []byte("data")},
	} {
		req.ReadToken = "token"
		_, err := m.ExecuteProcess(t.Context(), caller, req, 16384)
		require.ErrorContains(t, err, "only process output reads accept a read token")
	}
}

func TestCommandEnvironment(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_SOCK", "sensitive")
	t.Setenv("KEEP_THIS", "ordinary")
	cmd, err := command(t.Context(), &pb.ProcessSpec{Argv: []string{"git", "version"}}, t.TempDir())
	require.NoError(t, err)
	require.Contains(t, cmd.Env, "KEEP_THIS=ordinary")
	require.NotContains(t, cmd.Env, "LEAPMUX_CONTROL_SOCK=sensitive")
}

func TestProcessLease(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	caller := channel.LocalAgentCaller(userid.MustNew("alice"))
	caller.Origin = channel.CallerOriginRelay
	caller.RelayWorkerID = "sibling"
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	r, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{Argv: []string{exe, "-test.run=^TestProcessFixture$"}, Env: []string{"LM_EXEC_FIXTURE=child"}, Stdin: true}}, 16384)
	require.NoError(t, err)
	other := caller
	other.RelayWorkerID = "unrelated"
	for _, req := range []*pb.ExecuteProcessRequest{{Id: r.Id, Input: []byte("x")}, {Id: r.Id}, {Id: r.Id, Cancel: true}} {
		_, err = m.ExecuteProcess(ctx, other, req, 16384)
		require.ErrorIs(t, err, fs.ErrNotExist)
	}
	advanceProcessClock(ctx, clock, lease)
	m.jobs.Wait()
	_, err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: r.Id}, 16384)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NoError(t, ctx.Err())
}

func TestProcessLifetimeFixture(t *testing.T) {
	mode := os.Getenv("LM_EXEC_LIFETIME")
	switch mode {
	case "short-output":
		_, _ = os.Stdout.Write([]byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251})
		os.Exit(0)
	case "marker":
		if err := os.WriteFile(os.Getenv("LM_EXEC_MARKER"), nil, 0600); err != nil {
			os.Exit(20)
		}
		os.Exit(0)
	case "interleaved":
		stdout := bytes.Repeat([]byte{0, 255}, 4096)
		stderr := bytes.Repeat([]byte{255, 0}, 4096)
		for range interleavedChunks {
			if _, err := os.Stdout.Write(stdout); err != nil {
				os.Exit(23)
			}
			if _, err := os.Stderr.Write(stderr); err != nil {
				os.Exit(24)
			}
		}
		if err := os.WriteFile(os.Getenv("LM_EXEC_MARKER"), nil, 0600); err != nil {
			os.Exit(25)
		}
		os.Exit(7)
	case "blocked-input":
		_, _ = fmt.Fprintln(os.Stdout, os.Getpid())
		time.Sleep(time.Minute)
		os.Exit(0)
	case "closed-input":
		_ = os.Stdin.Close()
		_, _ = fmt.Fprintln(os.Stdout, "input closed")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "descendant":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "parent", "parent-fast", "parent-with-writer", "parent-detached":
		child := exec.Command(os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
		child.Env = append(os.Environ(), "LM_EXEC_LIFETIME=descendant")
		procutil.DetachFromTerminal(child)
		if mode == "parent-with-writer" {
			child.Stdout = os.Stdout
		}
		if err := child.Start(); err != nil {
			os.Exit(21)
		}
		_, _ = fmt.Fprintln(os.Stdout, child.Process.Pid)
		if mode == "parent-detached" {
			os.Exit(0)
		}
		if mode == "parent-with-writer" {
			os.Exit(7)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			os.Exit(22)
		}
		os.Exit(7)
	}
}

func TestProcessStartRejectsOversizedMetadata(t *testing.T) {
	t.Parallel()
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	marker := filepath.Join(t.TempDir(), "started")
	spec := &pb.ProcessSpec{
		Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
		Env: []string{
			"LM_EXEC_LIFETIME=marker",
			"LM_EXEC_MARKER=" + marker,
			"LM_EXEC_FILL=" + strings.Repeat("x", 16<<10),
		},
	}
	_, err := m.ExecuteProcess(testutil.WallClockContext(t), caller, &pb.ExecuteProcessRequest{Start: spec}, 16<<10)
	m.jobs.Wait()
	require.NoFileExists(t, marker)
	require.ErrorContains(t, err, "metadata exceeds channel budget")
}

func TestProcessFinishesAfterParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows Job Objects contain descendants without process-table observation")
	}
	for _, mode := range []string{"parent", "parent-fast", "parent-with-writer"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			m := New(t.TempDir(), t.TempDir(), clock)
			defer m.Close()
			caller := channel.LocalIPCCaller(userid.MustNew("alice"))
			call := func(req *pb.ExecuteProcessRequest) *pb.ExecuteProcessResponse {
				res, err := m.ExecuteProcess(ctx, caller, req, 16<<10)
				require.NoError(t, err)
				return res
			}
			first := call(&pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
				Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
				Env:  []string{"LM_EXEC_LIFETIME=" + mode}, Stdin: true,
			}})
			output := call(&pb.ExecuteProcessRequest{Id: first.Id})
			pid, err := strconv.Atoi(strings.TrimSpace(string(output.Stdout)))
			require.NoError(t, err)
			child, ok := procutil.IdentifyProcess(pid)
			require.True(t, ok)
			defer func() { _, _ = child.Kill() }()
			live := procutil.InspectLiveProcess(pid)
			require.True(t, live.Alive)
			require.Positive(t, live.StartToken)
			if mode == "parent" {
				// Complete a process-table observation while the root waits on stdin.
				advanceProcessClock(ctx, clock, time.Second)
			}
			if mode != "parent-with-writer" {
				call(&pb.ExecuteProcessRequest{Id: first.Id, Eof: true})
			}
			result := call(&pb.ExecuteProcessRequest{Id: first.Id, ReadToken: output.NextReadToken})
			if mode == "parent-with-writer" {
				require.Contains(t, result.Failure, "process output did not drain")
				require.Nil(t, result.ExitCode)
				return
			}
			require.Empty(t, result.Failure)
			require.EqualValues(t, 7, result.GetExitCode())
			// An exited orphan keeps its PID until the system reaps it.
			require.False(t, procutil.InspectLiveProcess(pid).SameProcess(live.StartToken),
				"the Worker reported completion while the detached descendant still ran")
		})
	}
}

func TestProcessInputClosesIndependently(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	start, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
		Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
		Env:  []string{"LM_EXEC_LIFETIME=closed-input"}, Stdin: true,
	}}, 16<<10)
	require.NoError(t, err)
	frame, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id}, 16<<10)
	require.NoError(t, err)
	require.Equal(t, "input closed\n", string(frame.Stdout))
	ack, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id, Input: []byte("unused")}, 16<<10)
	require.NoError(t, err)
	require.Equal(t, "process input is closed", ack.Failure)
}

const interleavedChunks = 256

func TestProcessInterleavedBackpressure(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	marker := filepath.Join(t.TempDir(), "drained")
	call := func(req *pb.ExecuteProcessRequest) *pb.ExecuteProcessResponse {
		res, err := m.ExecuteProcess(ctx, caller, req, 16<<10)
		require.NoError(t, err)
		return res
	}
	start := call(&pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
		Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
		Env:  []string{"LM_EXEC_LIFETIME=interleaved", "LM_EXEC_MARKER=" + marker},
	}})
	_, active, err := lookup[process](m, caller, start.Id)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(active.output) == cap(active.output) }, 5*time.Second, time.Millisecond)
	require.NoFileExists(t, marker)
	var stdout, stderr []byte
	read := &pb.ExecuteProcessRequest{Id: start.Id}
	for {
		frame := call(read)
		read.ReadToken = frame.NextReadToken
		require.Empty(t, frame.Failure)
		require.LessOrEqual(t, len(frame.Stdout)+len(frame.Stderr), int(start.ChunkLimit))
		stdout = append(stdout, frame.Stdout...)
		stderr = append(stderr, frame.Stderr...)
		if frame.ExitCode != nil {
			require.EqualValues(t, 7, frame.GetExitCode())
			break
		}
	}
	require.FileExists(t, marker)
	require.True(t, bytes.Equal(bytes.Repeat([]byte{0, 255}, 4096*interleavedChunks), stdout))
	require.True(t, bytes.Equal(bytes.Repeat([]byte{255, 0}, 4096*interleavedChunks), stderr))
}

func TestProcessCancellationReleasesBlockedInput(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"direct cancellation", "direct disconnect", "IPC cancellation", "IPC lease"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			m := New(t.TempDir(), t.TempDir(), clock)
			defer m.Close()
			user := userid.MustNew("alice")
			caller := channel.LocalIPCCaller(user)
			lifetime, closeChannel := context.WithCancel(ctx)
			defer closeChannel()
			if strings.HasPrefix(mode, "direct") {
				caller = channel.LocalAgentCaller(user)
				caller.ChannelLifetime = channel.NewChannelLifetime(lifetime)
			}
			start, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
				Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
				Env:  []string{"LM_EXEC_LIFETIME=blocked-input"}, Stdin: true,
			}}, 16<<10)
			require.NoError(t, err)
			ready, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id}, 16<<10)
			require.NoError(t, err)
			pid, err := strconv.Atoi(strings.TrimSpace(string(ready.Stdout)))
			require.NoError(t, err)
			child, ok := procutil.IdentifyProcess(pid)
			require.True(t, ok)
			wrongOrigin := channel.LocalAgentCaller(user)
			if caller.IsDirectAccount() {
				wrongOrigin = channel.LocalIPCCaller(user)
			}
			changedChannel := caller
			changedChannel.ChannelLifetime = channel.NewChannelLifetime(ctx)
			for _, req := range []*pb.ExecuteProcessRequest{
				{Id: start.Id}, {Id: start.Id, Input: []byte("input")}, {Id: start.Id, Cancel: true},
			} {
				_, err := m.ExecuteProcess(ctx, wrongOrigin, req, 16<<10)
				require.ErrorIs(t, err, fs.ErrNotExist)
				if caller.IsDirectAccount() {
					_, err = m.ExecuteProcess(ctx, changedChannel, req, 16<<10)
					require.ErrorIs(t, err, fs.ErrNotExist)
				}
			}

			_, active, err := lookup[process](m, caller, start.Id)
			require.NoError(t, err)
			waiting := make(chan struct{})
			wrote := make(chan error, 1)
			go func() {
				active.input.Lock()
				defer active.input.Unlock()
				close(waiting)
				// The child never reads stdin, so a write of this size waits on the pipe.
				_, err := active.stdin.Write(make([]byte, 4<<20))
				wrote <- err
			}()
			<-waiting
			select {
			case err := <-wrote:
				t.Fatalf("input returned before cancellation: %v", err)
			default:
			}
			switch mode {
			case "direct disconnect":
				closeChannel()
			case "IPC lease":
				advanceProcessClock(ctx, clock, lease)
			default:
				_, err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id, Cancel: true}, 16<<10)
				require.NoError(t, err)
			}
			select {
			case err := <-wrote:
				require.Error(t, err)
			case <-ctx.Done():
				t.Fatal("cancellation left the stdin pipe blocked")
			}
			m.jobs.Wait()
			require.False(t, child.Runs())
			_, err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id}, 16<<10)
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	}
}

func TestProcessTimeoutPreservesCleanupDiagnostic(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(context.DeadlineExceeded)
	result := commandOutcome(nil, context.Cause(ctx), nil, errors.New("could not stop a descendant"), nil)
	require.True(t, result.TimedOut)
	require.Contains(t, result.Failure, "could not stop a descendant")
}

func TestProcessReportsSignal(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix exit status reports signals")
	}
	ctx := testutil.WallClockContext(t)
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	start, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{
		Argv: []string{os.Args[0], "-test.run=^TestProcessLifetimeFixture$"},
		Env:  []string{"LM_EXEC_LIFETIME=blocked-input"}, Stdin: true,
	}}, 16<<10)
	require.NoError(t, err)
	ready, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id}, 16<<10)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(ready.Stdout)))
	require.NoError(t, err)
	child, ok := procutil.IdentifyProcess(pid)
	require.True(t, ok)
	sent, err := child.Signal(syscall.SIGTERM)
	require.NoError(t, err)
	require.True(t, sent)
	result, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: start.Id, ReadToken: ready.NextReadToken}, 16<<10)
	require.NoError(t, err)
	require.Empty(t, result.Failure)
	require.EqualValues(t, syscall.SIGTERM, result.Signal)
	require.EqualValues(t, 128+syscall.SIGTERM, result.GetExitCode())
}

func TestProcessOutputBackpressureAfterExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	output, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &process{output: make(chan *pb.ExecuteProcessResponse, 8), ctx: output}
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
	cmd.Env = append(os.Environ(), "LM_EXEC_LIFETIME=short-output")
	owned, err := startTrackedCommand(cmd, testutil.NewQuartzMock(t), processWriter{p: p, size: 1}, io.Discard)
	require.NoError(t, err)
	nativeExit := make(chan struct{})
	stopTracking := owned.stopTracking
	owned.stopTracking = func() error {
		defer close(nativeExit)
		return stopTracking()
	}
	result := make(chan *pb.ExecuteProcessResponse, 1)
	go func() {
		finished, _ := owned.wait(ctx, nil)
		result <- finished
		close(p.output)
	}()
	select {
	case <-nativeExit:
	case <-ctx.Done():
		t.Fatal("child could not exit with output delivery paused")
	}
	require.Eventually(t, func() bool { return len(p.output) == cap(p.output) }, 5*time.Second, time.Millisecond)
	// A reader may catch up after the inherited-pipe deadline and before the session lease expires.
	select {
	case <-time.After(5250 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var stdout []byte
	for frame := range p.output {
		stdout = append(stdout, frame.Stdout...)
	}
	finished := <-result
	require.Empty(t, finished.Failure)
	require.NotNil(t, finished.ExitCode)
	require.Zero(t, finished.GetExitCode())
	require.Equal(t, []byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251}, stdout)
}

func TestProcessDeadlineAfterNativeExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	execution, expire := context.WithCancelCause(ctx)
	defer expire(nil)
	output := make(chan *pb.ExecuteProcessResponse)
	p := &process{output: output, ctx: ctx}
	cmd := exec.CommandContext(execution, os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
	cmd.Env = append(os.Environ(), "LM_EXEC_LIFETIME=short-output")
	clock := testutil.NewQuartzMock(t)
	owned, err := startTrackedCommand(cmd, clock, processWriter{p: p, size: 64}, io.Discard)
	require.NoError(t, err)
	timeout := clock.AfterFunc(time.Second, func() { expire(context.DeadlineExceeded) })
	nativeExit := make(chan struct{})
	stopTracking := owned.stopTracking
	owned.stopTracking = func() error {
		defer close(nativeExit)
		return stopTracking()
	}
	result := make(chan *pb.ExecuteProcessResponse, 1)
	go func() {
		finished, _ := owned.wait(execution, func() { timeout.Stop() })
		result <- finished
	}()
	select {
	case <-nativeExit:
	case <-ctx.Done():
		t.Fatal("child could not exit with output delivery paused")
	}
	advanceProcessClock(ctx, clock, time.Second)
	require.NoError(t, execution.Err(), "the execution deadline fired after the native exit")
	// Cancellation from another source also cannot replace the native result.
	expire(context.Canceled)
	select {
	case frame := <-output:
		require.Equal(t, []byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251}, frame.Stdout)
	case <-ctx.Done():
		t.Fatal("output was unavailable")
	}
	select {
	case finished := <-result:
		require.False(t, finished.TimedOut)
		require.Empty(t, finished.Failure)
		require.NotNil(t, finished.ExitCode)
		require.Zero(t, finished.GetExitCode())
	case <-ctx.Done():
		t.Fatal("final exit was unavailable")
	}
}

func TestProcessNonpollableDrain(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "tail")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.Write([]byte{0, 255, 10})
	require.NoError(t, err)
	_, err = f.Seek(0, io.SeekStart)
	require.NoError(t, err)
	// Regular file descriptors reproduce ErrNoDeadline on this host.
	p := &commandOutputPipe{file: f}
	require.NoError(t, p.startDrain())
	b, err := io.ReadAll(p)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 255, 10}, b)
}

func TestProcessLateDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
	cmd.Env = append(os.Environ(), "LM_EXEC_LIFETIME=short-output")
	owned, err := startTrackedCommand(cmd, quartz.NewReal(), io.Discard, io.Discard)
	require.NoError(t, err)
	require.NoError(t, owned.owner.Wait())
	cancel(context.DeadlineExceeded)
	result, cause := owned.wait(ctx, nil)
	require.NoError(t, cause)
	require.False(t, result.TimedOut)
	require.NotNil(t, result.ExitCode)
	require.Zero(t, *result.ExitCode)
}

func TestCommandOverridePath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe, err := os.Executable()
	require.NoError(t, err)
	program := filepath.Base(exe)
	cmd, err := command(t.Context(), &pb.ProcessSpec{Argv: []string{program}, Env: []string{"PATH=" + filepath.Dir(exe)}}, dir)
	require.NoError(t, err)
	require.NoError(t, cmd.Err)
	require.Equal(t, exe, cmd.Path)
}
