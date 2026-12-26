package development

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/validate"
)

func directLaunch(argv ...string) *pb.ProcessSpec_Direct {
	return &pb.ProcessSpec_Direct{Direct: &pb.DirectProcessCommand{Argv: argv}}
}

func shellLaunch(command, shell string) *pb.ProcessSpec_Shell {
	return &pb.ProcessSpec_Shell{Shell: &pb.ShellProcessCommand{Command: command, Shell: shell}}
}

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

type streamErrorRecord struct {
	code    int32
	message string
}

type execStreamTestWriter struct {
	mu             sync.Mutex
	ctrl           channel.StreamController
	bound          chan channel.StreamController
	refuseBind     bool
	preBoundFrames [][]byte
	failSendAt     int // 1-indexed frame to fail; 0 disables
	failSendErr    error
	heldExit       chan struct{} // when set, reports each final event and holds it until its context ends
	sentCount      int
	frames         chan *pb.InnerStreamMessage
	errors         []streamErrorRecord
}

func newExecStreamTestWriter() *execStreamTestWriter {
	return &execStreamTestWriter{
		bound:  make(chan channel.StreamController, 1),
		frames: make(chan *pb.InnerStreamMessage, 1024),
	}
}

func (w *execStreamTestWriter) SendResponse(*pb.InnerRpcResponse) error { return nil }

func (w *execStreamTestWriter) SendError(code int32, message string) error {
	return w.SendErrorWithDetails(code, message, pb.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, pb.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

func (w *execStreamTestWriter) SendErrorWithDetails(code int32, message string, domain pb.RpcErrorDomain, reason pb.RpcErrorReason) error {
	w.mu.Lock()
	w.errors = append(w.errors, streamErrorRecord{code: code, message: message})
	w.mu.Unlock()
	w.frames <- channelwire.NewStreamErrorWithDetails(code, message, domain, reason)
	return nil
}

func (w *execStreamTestWriter) SendStream(ctx context.Context, msg *pb.InnerStreamMessage) error {
	w.mu.Lock()
	w.sentCount++
	fail := w.failSendAt > 0 && w.sentCount == w.failSendAt
	failErr := w.failSendErr
	w.mu.Unlock()
	if fail {
		if failErr == nil {
			failErr = errors.New("injected stream send error")
		}
		return failErr
	}
	if w.heldExit != nil && msg.GetEnd() && len(msg.GetPayload()) > 0 {
		w.heldExit <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if rpcErr := msg.GetError(); rpcErr != nil {
		select {
		case w.frames <- msg:
			w.mu.Lock()
			w.errors = append(w.errors, streamErrorRecord{code: rpcErr.GetCode(), message: rpcErr.GetMessage()})
			w.mu.Unlock()
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case w.frames <- msg:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (*execStreamTestWriter) ChannelID() string     { return "test-channel" }
func (*execStreamTestWriter) MaxPayloadBudget() int { return 0 }

func (w *execStreamTestWriter) BindStream(ctrl channel.StreamController) (func(), bool) {
	w.mu.Lock()
	if w.refuseBind {
		w.mu.Unlock()
		return nil, false
	}
	w.ctrl = ctrl
	replays := append([][]byte(nil), w.preBoundFrames...)
	w.preBoundFrames = nil
	w.mu.Unlock()
	for _, payload := range replays {
		ctrl.OnClientFrame(payload)
	}
	select {
	case w.bound <- ctrl:
	default:
	}
	return func() {
		w.mu.Lock()
		w.ctrl = nil
		w.mu.Unlock()
	}, true
}

func (w *execStreamTestWriter) waitBound(t *testing.T, ctx context.Context) channel.StreamController {
	t.Helper()
	select {
	case ctrl := <-w.bound:
		return ctrl
	case <-ctx.Done():
		t.Fatal("stream controller was never bound")
		return nil
	}
}

func (w *execStreamTestWriter) nextFrame(t *testing.T, ctx context.Context) (*pb.InnerStreamMessage, *pb.ExecuteProcessEvent) {
	t.Helper()
	select {
	case msg := <-w.frames:
		if msg.GetError() != nil || len(msg.GetPayload()) == 0 {
			return msg, nil
		}
		ev := &pb.ExecuteProcessEvent{}
		require.NoError(t, proto.Unmarshal(msg.GetPayload(), ev))
		return msg, ev
	case <-ctx.Done():
		t.Fatal("timed out waiting for process stream frame")
		return nil, nil
	}
}

func (w *execStreamTestWriter) sendInput(t *testing.T, ctrl channel.StreamController, input *pb.ExecuteProcessInput) {
	t.Helper()
	payload, err := proto.Marshal(input)
	require.NoError(t, err)
	ctrl.OnClientFrame(payload)
}

func (w *execStreamTestWriter) recordedErrors() []streamErrorRecord {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]streamErrorRecord(nil), w.errors...)
}

// remainingEvents drains the frames that the test did not read. Call it after
// ExecuteProcess returns, because it does not wait for a later frame.
func (w *execStreamTestWriter) remainingEvents(t *testing.T) []*pb.ExecuteProcessEvent {
	t.Helper()
	var events []*pb.ExecuteProcessEvent
	for len(w.frames) > 0 {
		msg := <-w.frames
		if len(msg.GetPayload()) == 0 {
			continue
		}
		ev := &pb.ExecuteProcessEvent{}
		require.NoError(t, proto.Unmarshal(msg.GetPayload(), ev))
		events = append(events, ev)
	}
	return events
}

type startedExecStream struct {
	writer *execStreamTestWriter
	ctrl   channel.StreamController
	done   chan error
}

func startExecStream(t *testing.T, ctx context.Context, m *Manager, caller channel.Caller, spec *pb.ProcessSpec, budget int64, writer *execStreamTestWriter) *startedExecStream {
	t.Helper()
	if writer == nil {
		writer = newExecStreamTestWriter()
	}
	done := make(chan error, 1)
	go func() {
		done <- m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: spec}, budget, writer)
	}()
	return &startedExecStream{
		writer: writer,
		ctrl:   writer.waitBound(t, ctx),
		done:   done,
	}
}

func (s *startedExecStream) waitDone(t *testing.T, ctx context.Context) error {
	t.Helper()
	select {
	case err := <-s.done:
		return err
	case <-ctx.Done():
		t.Fatal("ExecuteProcess did not return before deadline")
		return nil
	}
}

func (s *startedExecStream) expectStarted(t *testing.T, ctx context.Context) *pb.ProcessStarted {
	t.Helper()
	msg, ev := s.writer.nextFrame(t, ctx)
	require.False(t, msg.GetEnd())
	require.Nil(t, msg.GetError())
	require.NotNil(t, ev)
	started := ev.GetStarted()
	require.NotNil(t, started, "first event must be ProcessStarted, got %T", ev.Event)
	return started
}

// expectProcess reads the PID that a fixture prints. It returns the process
// identity and a live-state check (an exited orphan keeps its PID until reaped).
func (s *startedExecStream) expectProcess(t *testing.T, ctx context.Context) (identity procutil.ProcessIdentity, runs func() bool) {
	t.Helper()
	_, ev := s.writer.nextFrame(t, ctx)
	pid, err := strconv.Atoi(strings.TrimSpace(string(ev.GetStdout())))
	require.NoError(t, err)
	identity, ok := procutil.IdentifyProcess(pid)
	require.True(t, ok)
	t.Cleanup(func() { _, _ = identity.Kill() })
	live := procutil.InspectLiveProcess(pid)
	require.True(t, live.Alive)
	require.Positive(t, live.StartToken)
	return identity, func() bool { return procutil.InspectLiveProcess(pid).SameProcess(live.StartToken) }
}

// forbidSpawn fails the test when the Worker starts a command. A check of what the
// command leaves behind is too late, because the Worker can stop it first.
func forbidSpawn(t *testing.T, m *Manager) {
	t.Helper()
	m.startCommand = func(*exec.Cmd, quartz.Clock, io.Writer, io.Writer) (*trackedCommand, error) {
		t.Error("the Worker started the command")
		return nil, errors.New("the test forbids a command")
	}
}

// promptRaceExit turns off the sleep of one second with which a test binary that
// was built with -race exits.
const promptRaceExit = "GORACE=atexit_sleep_ms=0"

// delayOwnerCancel delays the cancellation of the owner of each command, wired
// before cmd.Start so os/exec's watchCtx never races on cmd.Cancel and so any
// premature stdin close lets the root exit before cancelOwner runs.
func delayOwnerCancel(t *testing.T, m *Manager) {
	t.Helper()
	m.beforeOwnerCancel = func(cmd *exec.Cmd) {
		if cmd.Process == nil {
			return
		}
		root, ok := procutil.IdentifyProcess(cmd.Process.Pid)
		assert.True(t, ok)
		for deadline := time.Now().Add(500 * time.Millisecond); root.Runs() && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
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

	for _, spec := range []*pb.ProcessSpec{
		{},
		{Launch: directLaunch("no-such-command-xy")},
		{Launch: directLaunch("git"), TimeoutMs: -1},
		{Launch: directLaunch("git"), Env: []string{"LEAPMUX_CONTROL_SOCK=fixture"}},
	} {
		err := m.ExecuteProcess(ctx, c, &pb.ExecuteProcessRequest{Spec: spec}, 16384, newExecStreamTestWriter())
		require.Error(t, err)
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	spec := &pb.ProcessSpec{
		Launch: directLaunch(exe, "-test.run=^TestProcessFixture$"),
		Env:    []string{"LM_EXEC_FIXTURE=child"},
		Stdin:  true,
	}
	stream := startExecStream(t, ctx, m, c, spec, 16384, nil)
	started := stream.expectStarted(t, ctx)
	require.NotEmpty(t, started.Id)
	require.EqualValues(t, 8192, started.ChunkLimit)
	require.EqualValues(t, channelwire.ExecInitialOutputCredit, started.InitialOutputCredit)
	require.EqualValues(t, channelwire.ExecInitialInputCredit, started.InitialInputCredit)

	data := []byte{0, 255, 'a'}
	stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Stdin{
			Stdin: &pb.ProcessStdinChunk{Data: data, Eof: true},
		},
	})

	var out, diagnostics []byte
	var exited *pb.ProcessExited
	dataFrames := 0
	for {
		msg, ev := stream.writer.nextFrame(t, ctx)
		require.Nil(t, msg.GetError())
		require.NotNil(t, ev)
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			out = append(out, kind.Stdout...)
			dataFrames++
		case *pb.ExecuteProcessEvent_Stderr:
			diagnostics = append(diagnostics, kind.Stderr...)
			dataFrames++
		case *pb.ExecuteProcessEvent_Exited:
			require.True(t, msg.GetEnd())
			exited = kind.Exited
		}
		if dataFrames >= channelwire.ExecOutputCreditBatch {
			stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(dataFrames)},
			})
			dataFrames = 0
		}
		if exited != nil {
			break
		}
	}
	require.NoError(t, stream.waitDone(t, ctx))
	require.Empty(t, exited.Failure)
	require.NotNil(t, exited.ExitCode)
	require.EqualValues(t, 7, *exited.ExitCode)
	require.Equal(t, data, out)
	require.Equal(t, bytes.Repeat([]byte{255, 0}, 90000), diagnostics)

	// Wait for the child and for the deadline timer before advancing the clock.
	deadlineTimer := clock.Trap().AfterFunc()
	defer deadlineTimer.Close()
	timeoutStream := startExecStream(t, ctx, m, c, &pb.ProcessSpec{
		Launch:    directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
		Env:       []string{"LM_EXEC_LIFETIME=blocked-input"},
		TimeoutMs: 1000,
	}, 16384, nil)
	require.Equal(t, time.Second, testutil.WaitForTimer(t, ctx, deadlineTimer))
	timeoutStream.expectStarted(t, ctx)
	_, readyEv := timeoutStream.writer.nextFrame(t, ctx)
	require.NotEmpty(t, readyEv.GetStdout())
	advanceProcessClock(ctx, clock, time.Second)
	msg, exitEv := timeoutStream.writer.nextFrame(t, ctx)
	require.True(t, msg.GetEnd())
	require.NotNil(t, exitEv.GetExited())
	require.True(t, exitEv.GetExited().TimedOut, "%v", exitEv.GetExited())
	require.Empty(t, exitEv.GetExited().Failure)
	require.Nil(t, exitEv.GetExited().ExitCode)
	require.NoError(t, timeoutStream.waitDone(t, ctx))
}

func TestCommandEnvironment(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_SOCK", "sensitive")
	t.Setenv("KEEP_THIS", "ordinary")
	cmd, err := command(t.Context(), &pb.ProcessSpec{Launch: directLaunch("git", "version")}, t.TempDir())
	require.NoError(t, err)
	require.Contains(t, cmd.Env, "KEEP_THIS=ordinary")
	require.NotContains(t, cmd.Env, "LEAPMUX_CONTROL_SOCK=sensitive")
}

func TestProcessLifetimeFixture(t *testing.T) {
	mode := os.Getenv("LM_EXEC_LIFETIME")
	if mode == "" && len(flag.Args()) > 0 {
		mode = flag.Args()[0]
	}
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
	case "flood-then-wait":
		chunk := bytes.Repeat([]byte("A"), 2048)
		count, _ := strconv.Atoi(os.Getenv("LM_EXEC_CHUNKS"))
		for range count {
			if _, err := os.Stdout.Write(chunk); err != nil {
				os.Exit(26)
			}
		}
		if marker := os.Getenv("LM_EXEC_MARKER"); marker != "" {
			if err := os.WriteFile(marker, nil, 0600); err != nil {
				os.Exit(28)
			}
		}
		if os.Getenv("LM_EXEC_WAIT_AFTER_FLOOD") == "1" {
			time.Sleep(time.Minute)
		}
		os.Exit(0)
	case "echo-stdin":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(27)
		}
		os.Exit(0)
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
	case "end-of-input-after-signal":
		// The process ignores the signal, so only the end of its input ends it
		// before the Worker kills it.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			os.Exit(32)
		}
		if err := os.WriteFile(os.Getenv("LM_EXEC_MARKER"), nil, 0600); err != nil {
			os.Exit(33)
		}
		os.Exit(0)
	case "signal-group":
		// The root survives the signal and waits for its child. Otherwise the
		// Worker can stop the child before the child handles the signal.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
		child := exec.Command(os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
		child.Env = append(os.Environ(), "LM_EXEC_LIFETIME=signal-group-child")
		child.Stdout = os.Stdout
		if err := child.Run(); err != nil {
			os.Exit(29)
		}
		os.Exit(0)
	case "signal-group-child":
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGTERM)
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		select {
		case <-signals:
		case <-time.After(time.Minute):
			os.Exit(30)
		}
		if err := os.WriteFile(os.Getenv("LM_EXEC_MARKER"), nil, 0600); err != nil {
			os.Exit(31)
		}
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
		Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
		Env: []string{
			"LM_EXEC_LIFETIME=marker",
			"LM_EXEC_MARKER=" + marker,
			"LM_EXEC_FILL=" + strings.Repeat("x", 16<<10),
		},
	}
	err := m.ExecuteProcess(testutil.WallClockContext(t), caller, &pb.ExecuteProcessRequest{Spec: spec}, 16<<10, newExecStreamTestWriter())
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

			stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
				Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
				Env:    []string{"LM_EXEC_LIFETIME=" + mode},
				Stdin:  true,
			}, 16<<10, nil)
			stream.expectStarted(t, ctx)
			_, childRuns := stream.expectProcess(t, ctx)
			if mode == "parent" {
				// Complete a process-table observation while the root waits on stdin.
				advanceProcessClock(ctx, clock, time.Second)
			}
			if mode != "parent-with-writer" {
				stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
					Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Eof: true}},
				})
			}
			msg, exitEv := stream.writer.nextFrame(t, ctx)
			require.True(t, msg.GetEnd())
			result := exitEv.GetExited()
			require.NotNil(t, result)
			require.NoError(t, stream.waitDone(t, ctx))
			if mode == "parent-with-writer" {
				require.Contains(t, result.Failure, "process output did not drain")
				require.Nil(t, result.ExitCode)
				return
			}
			require.Empty(t, result.Failure)
			require.EqualValues(t, 7, result.GetExitCode())
			// An exited orphan keeps its PID until the system reaps it.
			require.False(t, childRuns(),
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

	stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
		Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
		Env:    []string{"LM_EXEC_LIFETIME=closed-input"},
		Stdin:  true,
	}, 16<<10, nil)
	stream.expectStarted(t, ctx)
	_, frame := stream.writer.nextFrame(t, ctx)
	require.Equal(t, "input closed\n", string(frame.GetStdout()))

	stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("unused")}},
	})
	_, closedEv := stream.writer.nextFrame(t, ctx)
	require.NotNil(t, closedEv.GetInputClosed())

	stream.ctrl.OnCancel()
	require.NoError(t, stream.waitDone(t, ctx))
}

const interleavedChunks = 256

func TestProcessInterleavedBackpressure(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	marker := filepath.Join(t.TempDir(), "drained")

	stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
		Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
		Env:    []string{"LM_EXEC_LIFETIME=interleaved", "LM_EXEC_MARKER=" + marker},
	}, 16<<10, nil)
	started := stream.expectStarted(t, ctx)

	// Wait until the initial output credit window is saturated before granting more.
	var stdout, stderr []byte
	received := 0
	for received < channelwire.ExecInitialOutputCredit {
		msg, ev := stream.writer.nextFrame(t, ctx)
		require.Nil(t, msg.GetError())
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			require.LessOrEqual(t, len(kind.Stdout), int(started.ChunkLimit))
			stdout = append(stdout, kind.Stdout...)
			received++
		case *pb.ExecuteProcessEvent_Stderr:
			require.LessOrEqual(t, len(kind.Stderr), int(started.ChunkLimit))
			stderr = append(stderr, kind.Stderr...)
			received++
		default:
			t.Fatalf("unexpected early event before window filled: %T", ev.Event)
		}
	}
	require.NoFileExists(t, marker)

	stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(received)},
	})
	batch := 0
	var exited *pb.ProcessExited
	for exited == nil {
		msg, ev := stream.writer.nextFrame(t, ctx)
		require.Nil(t, msg.GetError())
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			require.LessOrEqual(t, len(kind.Stdout), int(started.ChunkLimit))
			stdout = append(stdout, kind.Stdout...)
			batch++
		case *pb.ExecuteProcessEvent_Stderr:
			require.LessOrEqual(t, len(kind.Stderr), int(started.ChunkLimit))
			stderr = append(stderr, kind.Stderr...)
			batch++
		case *pb.ExecuteProcessEvent_Exited:
			require.True(t, msg.GetEnd())
			exited = kind.Exited
		}
		if batch >= channelwire.ExecOutputCreditBatch {
			stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(batch)},
			})
			batch = 0
		}
	}
	require.NoError(t, stream.waitDone(t, ctx))
	require.Empty(t, exited.Failure)
	require.EqualValues(t, 7, exited.GetExitCode())
	require.FileExists(t, marker)
	require.True(t, bytes.Equal(bytes.Repeat([]byte{0, 255}, 4096*interleavedChunks), stdout))
	require.True(t, bytes.Equal(bytes.Repeat([]byte{255, 0}, 4096*interleavedChunks), stderr))
}

func TestProcessCancellationReleasesBlockedInput(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"direct cancellation", "direct disconnect", "IPC cancellation"} {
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

			var writeEntered, writeFinished sync.Mutex
			inWrite := make(chan struct{}, 64)
			writeDone := make(chan error, 64)
			var activeWrites int
			m.wrapStdin = func(w io.WriteCloser) io.WriteCloser {
				return &observingWriteCloser{
					WriteCloser: w,
					beforeWrite: func() {
						writeEntered.Lock()
						activeWrites++
						writeEntered.Unlock()
						select {
						case inWrite <- struct{}{}:
						default:
						}
					},
					afterWrite: func(err error) {
						writeFinished.Lock()
						if err != nil {
							select {
							case writeDone <- err:
							default:
							}
						}
						writeFinished.Unlock()
					},
				}
			}

			streamCtx, cancelStreamCtx := context.WithCancel(ctx)
			defer cancelStreamCtx()
			stream := startExecStream(t, streamCtx, m, caller, &pb.ProcessSpec{
				Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
				Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
				Stdin:  true,
			}, 64<<10, nil)
			stream.expectStarted(t, ctx)
			_, childRuns := stream.expectProcess(t, ctx)

			// Queue 1 MiB (32 x 32 KiB) so childStdin.Write fills the OS pipe
			// buffer and blocks inside write(2) before we cancel.
			chunk := bytes.Repeat([]byte("x"), 32<<10)
			for range 32 {
				stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
					Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: chunk}},
				})
			}
			// Wait until the stdin helper has entered Write and is blocked on a full pipe.
			testutil.Receive(t, inWrite, "stdin write start")
			testutil.RequireEventually(t, func() bool {
				return stream.ctrl.(*execStreamController).stdinPending() < 32
			}, "stdin helper did not start draining queued chunks")
			// Wait until childStdin.Write is parked in the kernel waiting for space.
			// Windows anonymous pipes default to 4 KiB, so the first 32 KiB write
			// already overflows the buffer and blocks in WriteFile. Unix pipes
			// buffer up to 64 KiB, so the third 32 KiB write blocks in write(2).
			blockingWrite := 3
			if runtime.GOOS == "windows" {
				blockingWrite = 1
			}
			testutil.RequireEventually(t, func() bool {
				writeEntered.Lock()
				n := activeWrites
				writeEntered.Unlock()
				return n >= blockingWrite
			}, "stdin helper did not enter blocking write past OS pipe buffer")

			switch mode {
			case "direct disconnect":
				closeChannel()
			case "IPC cancellation":
				stream.ctrl.OnCancel()
			default:
				cancelStreamCtx()
			}

			require.NoError(t, stream.waitDone(t, ctx))
			m.jobs.Wait()
			require.False(t, childRuns())
			select {
			case err := <-writeDone:
				require.Error(t, err, "blocked stdin write must fail on cancellation")
			default:
				t.Fatal("blocked childStdin.Write did not fail on cancellation")
			}
			m.mu.Lock()
			require.Empty(t, m.sessions)
			m.mu.Unlock()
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

	stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
		Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
		Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
		Stdin:  true,
	}, 16<<10, nil)
	stream.expectStarted(t, ctx)
	child, _ := stream.expectProcess(t, ctx)
	sent, err := child.Signal(syscall.SIGTERM)
	require.NoError(t, err)
	require.True(t, sent)

	msg, exitEv := stream.writer.nextFrame(t, ctx)
	require.True(t, msg.GetEnd())
	result := exitEv.GetExited()
	require.NotNil(t, result)
	require.NoError(t, stream.waitDone(t, ctx))
	require.Empty(t, result.Failure)
	require.EqualValues(t, syscall.SIGTERM, result.Signal)
	require.EqualValues(t, 128+syscall.SIGTERM, result.GetExitCode())
}

func TestProcessOutputBackpressureAfterExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	deliveryCtx, cancelDelivery := context.WithCancel(ctx)
	defer cancelDelivery()
	writer := newExecStreamTestWriter()
	window := tunnelflow.NewWindow(8)
	defer window.Close()
	startedSent := make(chan struct{})
	close(startedSent)
	sender := &execStreamSender{
		sender:         writer,
		deliveryCtx:    deliveryCtx,
		cancelDelivery: cancelDelivery,
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
	cmd.Env = append(os.Environ(), "LM_EXEC_LIFETIME=short-output")
	owned, err := startTrackedCommand(cmd, testutil.NewQuartzMock(t), processWriter{
		sender:       sender,
		outputWindow: window,
		startedSent:  startedSent,
		size:         1,
	}, io.Discard)
	require.NoError(t, err)
	nativeExit := make(chan struct{})
	stopTracking := owned.stopTracking
	owned.stopTracking = func() error {
		defer close(nativeExit)
		return stopTracking()
	}
	result := make(chan *pb.ProcessExited, 1)
	go func() {
		finished, _ := owned.wait(ctx, nil)
		result <- finished
	}()
	select {
	case <-nativeExit:
	case <-ctx.Done():
		t.Fatal("child could not exit with output delivery paused")
	}
	require.Eventually(t, func() bool { return window.Available() == 0 }, 5*time.Second, time.Millisecond)
	// A reader may catch up after the inherited-pipe deadline while credit is paused.
	select {
	case <-time.After(5250 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	window.Grant(10)
	finished := <-result
	require.Empty(t, finished.Failure)
	require.NotNil(t, finished.ExitCode)
	require.Zero(t, finished.GetExitCode())

	var stdout []byte
	for len(stdout) < 10 {
		_, ev := writer.nextFrame(t, ctx)
		stdout = append(stdout, ev.GetStdout()...)
	}
	require.Equal(t, []byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251}, stdout)
}

func TestProcessDeadlineAfterNativeExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	deliveryCtx, cancelDelivery := context.WithCancel(ctx)
	defer cancelDelivery()
	execution, expire := context.WithCancelCause(deliveryCtx)
	defer expire(nil)
	writer := newExecStreamTestWriter()
	window := tunnelflow.NewWindow(1)
	defer window.Close()
	// Hold the sole token, so that the output writer of the Worker still waits
	// after the child exited.
	require.NoError(t, window.Acquire(ctx))
	startedSent := make(chan struct{})
	close(startedSent)
	sender := &execStreamSender{
		sender:         writer,
		deliveryCtx:    deliveryCtx,
		cancelDelivery: cancelDelivery,
	}
	cmd := exec.CommandContext(execution, os.Args[0], "-test.run=^TestProcessLifetimeFixture$")
	cmd.Env = append(os.Environ(), "LM_EXEC_LIFETIME=short-output")
	clock := testutil.NewQuartzMock(t)
	owned, err := startTrackedCommand(cmd, clock, processWriter{
		sender:       sender,
		outputWindow: window,
		startedSent:  startedSent,
		size:         64,
	}, io.Discard)
	require.NoError(t, err)
	timeout := clock.AfterFunc(time.Second, func() { expire(context.DeadlineExceeded) })
	nativeExit := make(chan struct{})
	stopTracking := owned.stopTracking
	owned.stopTracking = func() error {
		defer close(nativeExit)
		return stopTracking()
	}
	result := make(chan *pb.ProcessExited, 1)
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
	window.Grant(1)
	_, ev := writer.nextFrame(t, ctx)
	require.Equal(t, []byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251}, ev.GetStdout())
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
	cmd, err := command(t.Context(), &pb.ProcessSpec{Launch: directLaunch(program), Env: []string{"PATH=" + filepath.Dir(exe)}}, dir)
	require.NoError(t, err)
	require.NoError(t, cmd.Err)
	require.Equal(t, exe, cmd.Path)
}

func runStreamToCompletion(t *testing.T, ctx context.Context, m *Manager, caller channel.Caller, spec *pb.ProcessSpec, budget int64) (stdout, stderr []byte, exited *pb.ProcessExited, err error) {
	t.Helper()
	writer := newExecStreamTestWriter()
	done := make(chan error, 1)
	go func() {
		done <- m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: spec}, budget, writer)
	}()
	var ctrl channel.StreamController
	select {
	case ctrl = <-writer.bound:
	case err = <-done:
		return nil, nil, nil, err
	case <-ctx.Done():
		t.Fatal("timed out waiting for ExecuteProcess")
	}
	batch := 0
	for {
		msg, ev := writer.nextFrame(t, ctx)
		require.Nil(t, msg.GetError())
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			stdout = append(stdout, kind.Stdout...)
			batch++
		case *pb.ExecuteProcessEvent_Stderr:
			stderr = append(stderr, kind.Stderr...)
			batch++
		case *pb.ExecuteProcessEvent_Exited:
			require.True(t, msg.GetEnd())
			exited = kind.Exited
		}
		if batch >= channelwire.ExecOutputCreditBatch {
			writer.sendInput(t, ctrl, &pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(batch)},
			})
			batch = 0
		}
		if exited != nil {
			break
		}
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		t.Fatal("ExecuteProcess did not return")
	}
	return stdout, stderr, exited, err
}

func TestExecuteProcessShellAndTildeDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sub := filepath.Join(home, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	// "~/../escape" exists, so only the traversal check can refuse it.
	require.NoError(t, os.Mkdir(filepath.Join(root, "escape"), 0o755))
	realSub, err := filepath.EvalSymlinks(sub)
	require.NoError(t, err)

	m := New(t.TempDir(), home, testutil.NewQuartzMock(t))
	t.Cleanup(m.Close)
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))

	t.Run("default shell with tilde dir", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		defShell := terminal.ResolveDefaultShell()
		require.NotEmpty(t, defShell)
		cmdStr := "echo hi && pwd"
		switch terminal.ShellBaseName(defShell) {
		case "cmd":
			cmdStr = "echo hi && cd"
		case "pwsh", "powershell":
			cmdStr = "Write-Output hi; (Get-Location).Path"
		case "nu":
			cmdStr = "print hi; pwd"
		}
		stdout, _, exited, err := runStreamToCompletion(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: shellLaunch(cmdStr, ""),
			Dir:    "~/sub",
		}, 65536)
		require.NoError(t, err)
		require.NotNil(t, exited)
		require.Empty(t, exited.Failure)
		require.EqualValues(t, 0, exited.GetExitCode())
		outStr := string(stdout)
		assert.Contains(t, outStr, "hi")
		assert.Contains(t, outStr, filepath.Base(realSub))
	})

	t.Run("explicit shell", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		shellName := "sh"
		cmdStr := "echo hi && pwd"
		if runtime.GOOS == "windows" {
			shellName = "cmd.exe"
			cmdStr = "echo hi && cd"
		}
		stdout, _, exited, err := runStreamToCompletion(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: shellLaunch(cmdStr, shellName),
			Dir:    "~/sub",
		}, 65536)
		require.NoError(t, err)
		require.NotNil(t, exited)
		require.Empty(t, exited.Failure)
		require.EqualValues(t, 0, exited.GetExitCode())
		assert.Contains(t, string(stdout), "hi")
		assert.Contains(t, string(stdout), filepath.Base(realSub))
	})

	t.Run("bare shell resolved via spec.Env PATH", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		if runtime.GOOS == "windows" {
			t.Skip("POSIX wrapper script fixture")
		}
		binDir := t.TempDir()
		scriptPath := filepath.Join(binDir, "custom-sh")
		testutil.WriteExecutable(t, scriptPath, "#!/bin/sh\necho \"custom:$*\"\n")

		stdout, _, exited, err := runStreamToCompletion(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: shellLaunch("hello-from-path", "custom-sh"),
			Env:    []string{"PATH=" + binDir},
		}, 65536)
		require.NoError(t, err)
		require.NotNil(t, exited)
		require.EqualValues(t, 0, exited.GetExitCode())
		assert.Equal(t, "custom:-c hello-from-path\n", string(stdout))
	})

	t.Run("invalid shell and dir combinations", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		cases := []struct {
			name string
			spec *pb.ProcessSpec
		}{
			{"missing shell", &pb.ProcessSpec{Launch: shellLaunch("echo hi", "no-such-shell-xy")}},
			{"empty shell command", &pb.ProcessSpec{Launch: shellLaunch("", "sh")}},
			{"missing launch oneof", &pb.ProcessSpec{}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: tc.spec}, 65536, newExecStreamTestWriter())
				require.Error(t, err)
			})
		}
	})

	t.Run("relative and traversal dirs", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		for dir, want := range map[string]error{
			"../escape":   validate.ErrNotAbsolute,
			"~/../escape": validate.ErrTraversal,
		} {
			err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{
				Spec: &pb.ProcessSpec{Launch: directLaunch("git"), Dir: dir},
			}, 65536, newExecStreamTestWriter())
			require.ErrorIs(t, err, want, dir)
		}
	})
}

func TestExecuteProcessOutputBackpressure(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	require.NoError(t, err)

	t.Run("pauses at initial credit window and resumes on grant", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// budget=4096 -> chunkLimit=2048; emit 130 chunks (> ExecInitialOutputCredit=128)
		// so the extra 2 chunks fit in the OS pipe buffer and the child writes marker
		// while the Worker stays parked on outputWindow.Acquire.
		const totalChunks = channelwire.ExecInitialOutputCredit + 2
		marker := filepath.Join(t.TempDir(), "flooded")
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=flood-then-wait", fmt.Sprintf("LM_EXEC_CHUNKS=%d", totalChunks), "LM_EXEC_MARKER=" + marker},
		}, 4096, nil)
		stream.expectStarted(t, ctx)

		var out []byte
		for range channelwire.ExecInitialOutputCredit {
			_, ev := stream.writer.nextFrame(t, ctx)
			out = append(out, ev.GetStdout()...)
		}
		testutil.RequireEventually(t, func() bool {
			_, err := os.Stat(marker)
			return err == nil
		}, "the child did not finish writing past the initial credit window")
		// With credit exhausted and child output already buffered, no 129th frame may arrive.
		select {
		case msg := <-stream.writer.frames:
			t.Fatalf("received frame %v while output credit was exhausted", msg)
		default:
		}

		// Grant 1 credit and verify exactly 1 chunk arrives before pausing again.
		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: 1},
		})
		_, ev129 := stream.writer.nextFrame(t, ctx)
		out = append(out, ev129.GetStdout()...)
		select {
		case msg := <-stream.writer.frames:
			t.Fatalf("received frame %v after exhausting single granted credit", msg)
		default:
		}

		// Grant remaining credits to drain the final chunk and ProcessExited.
		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: 64},
		})
		var exited *pb.ProcessExited
		for exited == nil {
			msg, ev := stream.writer.nextFrame(t, ctx)
			require.Nil(t, msg.GetError())
			switch kind := ev.Event.(type) {
			case *pb.ExecuteProcessEvent_Stdout:
				out = append(out, kind.Stdout...)
			case *pb.ExecuteProcessEvent_Exited:
				require.True(t, msg.GetEnd())
				exited = kind.Exited
			}
		}
		require.NoError(t, stream.waitDone(t, ctx))
		require.Empty(t, exited.Failure)
		require.EqualValues(t, 0, exited.GetExitCode())
		require.Len(t, out, totalChunks*2048)
		require.Equal(t, bytes.Repeat([]byte("A"), totalChunks*2048), out)
	})

	t.Run("timeout while credit exhausted preserves buffered output", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		clock := testutil.NewQuartzMock(t)
		m := New(t.TempDir(), t.TempDir(), clock)
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// The extra chunks fit in the 4 KiB pipe buffer of Windows, so the child
		// can finish the flood while the Worker does not read.
		const totalChunks = channelwire.ExecInitialOutputCredit + 2
		marker := filepath.Join(t.TempDir(), "flooded")
		deadlineTimer := clock.Trap().AfterFunc()
		defer deadlineTimer.Close()
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch:    directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:       []string{"LM_EXEC_LIFETIME=flood-then-wait", fmt.Sprintf("LM_EXEC_CHUNKS=%d", totalChunks), "LM_EXEC_WAIT_AFTER_FLOOD=1", "LM_EXEC_MARKER=" + marker},
			TimeoutMs: 1000,
		}, 4096, nil)
		require.Equal(t, time.Second, testutil.WaitForTimer(t, ctx, deadlineTimer))
		stream.expectStarted(t, ctx)

		var out []byte
		for range channelwire.ExecInitialOutputCredit {
			_, ev := stream.writer.nextFrame(t, ctx)
			out = append(out, ev.GetStdout()...)
		}
		testutil.RequireEventually(t, func() bool {
			_, err := os.Stat(marker)
			return err == nil
		}, "the child did not finish its output")
		// Fire timeout while output credit is exhausted.
		advanceProcessClock(ctx, clock, time.Second)

		// Now grant credit; deliveryCtx is still live so buffered output drains and Exited{TimedOut: true} arrives cleanly.
		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: 64},
		})
		var exited *pb.ProcessExited
		for exited == nil {
			msg, ev := stream.writer.nextFrame(t, ctx)
			require.Nil(t, msg.GetError())
			switch kind := ev.Event.(type) {
			case *pb.ExecuteProcessEvent_Stdout:
				out = append(out, kind.Stdout...)
			case *pb.ExecuteProcessEvent_Exited:
				require.True(t, msg.GetEnd())
				exited = kind.Exited
			}
		}
		require.NoError(t, stream.waitDone(t, ctx))
		require.True(t, exited.TimedOut)
		require.Empty(t, exited.Failure)
		require.Len(t, out, totalChunks*2048)
	})
}

func TestExecuteProcessInputBackpressureAndOverflow(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	require.NoError(t, err)

	t.Run("valid paced transfer exceeding initial input credit and eof on full queue", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=echo-stdin"},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)

		const totalChunks = channelwire.ExecInitialInputCredit + 24
		var expected bytes.Buffer
		credits := channelwire.ExecInitialInputCredit
		var got bytes.Buffer
		outBatch := 0
		sent := 0

		for sent < totalChunks {
			for credits > 0 && sent < totalChunks {
				chunk := []byte(fmt.Sprintf("chunk-%04d\n", sent))
				expected.Write(chunk)
				eof := sent == totalChunks-1
				stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
					Action: &pb.ExecuteProcessInput_Stdin{
						Stdin: &pb.ProcessStdinChunk{Data: chunk, Eof: eof},
					},
				})
				credits--
				sent++
			}
			if sent == totalChunks {
				break
			}
			// Wait for InputCredit while also draining stdout.
			for credits == 0 {
				msg, ev := stream.writer.nextFrame(t, ctx)
				require.Nil(t, msg.GetError())
				switch kind := ev.Event.(type) {
				case *pb.ExecuteProcessEvent_InputCredit:
					credits += int(kind.InputCredit)
				case *pb.ExecuteProcessEvent_Stdout:
					got.Write(kind.Stdout)
					outBatch++
					if outBatch >= channelwire.ExecOutputCreditBatch {
						stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
							Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(outBatch)},
						})
						outBatch = 0
					}
				}
			}
		}

		var exited *pb.ProcessExited
		for exited == nil {
			msg, ev := stream.writer.nextFrame(t, ctx)
			require.Nil(t, msg.GetError())
			switch kind := ev.Event.(type) {
			case *pb.ExecuteProcessEvent_Stdout:
				got.Write(kind.Stdout)
				outBatch++
				if outBatch >= channelwire.ExecOutputCreditBatch {
					stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
						Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: uint32(outBatch)},
					})
					outBatch = 0
				}
			case *pb.ExecuteProcessEvent_Exited:
				require.True(t, msg.GetEnd())
				exited = kind.Exited
			}
		}
		require.NoError(t, stream.waitDone(t, ctx))
		require.EqualValues(t, 0, exited.GetExitCode())
		require.Equal(t, expected.Bytes(), got.Bytes())
	})

	t.Run("eof arriving when queue is full drains every chunk before closing stdin", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// Queue exactly ExecInitialInputCredit data chunks plus a trailing Eof:true frame via preBoundFrames.
		writer := newExecStreamTestWriter()
		var expected bytes.Buffer
		for i := range channelwire.ExecInitialInputCredit {
			chunk := []byte(fmt.Sprintf("p-%03d;", i))
			expected.Write(chunk)
			raw, err := proto.Marshal(&pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: chunk}},
			})
			require.NoError(t, err)
			writer.preBoundFrames = append(writer.preBoundFrames, raw)
		}
		eofRaw, err := proto.Marshal(&pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Eof: true}},
		})
		require.NoError(t, err)
		writer.preBoundFrames = append(writer.preBoundFrames, eofRaw)

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=echo-stdin"},
			Stdin:  true,
		}, 16384, writer)
		stream.expectStarted(t, ctx)

		var got bytes.Buffer
		var exited *pb.ProcessExited
		for exited == nil {
			msg, ev := stream.writer.nextFrame(t, ctx)
			require.Nil(t, msg.GetError())
			switch kind := ev.Event.(type) {
			case *pb.ExecuteProcessEvent_Stdout:
				got.Write(kind.Stdout)
			case *pb.ExecuteProcessEvent_Exited:
				require.True(t, msg.GetEnd())
				exited = kind.Exited
			}
		}
		require.NoError(t, stream.waitDone(t, ctx))
		require.EqualValues(t, 0, exited.GetExitCode())
		require.Equal(t, expected.Bytes(), got.Bytes())
	})

	t.Run("EPIPE emits InputClosed once and discards trailing in-flight chunks", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=closed-input"},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, readyEv := stream.writer.nextFrame(t, ctx)
		require.Equal(t, "input closed\n", string(readyEv.GetStdout()))

		// First chunk triggers EPIPE -> InputClosed.
		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("first")}},
		})
		_, closedEv := stream.writer.nextFrame(t, ctx)
		require.NotNil(t, closedEv.GetInputClosed())

		// Sending > ExecInitialInputCredit trailing in-flight chunks must be discarded cleanly, not ResourceExhausted.
		for range channelwire.ExecInitialInputCredit + 5 {
			stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("trailing")}},
			})
		}
		require.Empty(t, stream.writer.recordedErrors())
		stream.ctrl.OnCancel()
		require.NoError(t, stream.waitDone(t, ctx))
		require.Empty(t, stream.writer.recordedErrors())
		for _, ev := range stream.writer.remainingEvents(t) {
			require.Nil(t, ev.GetInputClosed(), "InputClosed must arrive only once")
		}
	})

	t.Run("hostile input overflow rejects with ResourceExhausted", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		forbidSpawn(t, m)
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// Deliver ExecInitialInputCredit+1 chunks synchronously in BindStream so the queue overflows deterministically.
		writer := newExecStreamTestWriter()
		for range channelwire.ExecInitialInputCredit + 1 {
			raw, err := proto.Marshal(&pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("x")}},
			})
			require.NoError(t, err)
			writer.preBoundFrames = append(writer.preBoundFrames, raw)
		}

		marker := filepath.Join(t.TempDir(), "never-started")
		err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=marker", "LM_EXEC_MARKER=" + marker},
			Stdin:  true,
		}}, 16384, writer)
		require.NoError(t, err)
		require.NoFileExists(t, marker)
		errs := writer.recordedErrors()
		require.Len(t, errs, 1)
		assert.EqualValues(t, codes.ResourceExhausted, errs[0].code)
		assert.Contains(t, errs[0].message, "credit exceeded")
	})

	t.Run("input overflow stops a running child", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, childRuns := stream.expectProcess(t, ctx)

		// The child never reads stdin. The extra chunks exceed what its stdin pipe
		// holds, so the queue overflows on every run.
		chunk := bytes.Repeat([]byte("x"), 8192)
		for range channelwire.ExecInitialInputCredit + 40 {
			stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
				Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: chunk}},
			})
		}
		require.NoError(t, stream.waitDone(t, ctx))
		errs := stream.writer.recordedErrors()
		require.Len(t, errs, 1)
		assert.EqualValues(t, codes.ResourceExhausted, errs[0].code)
		assert.Contains(t, errs[0].message, "credit exceeded")
		assert.False(t, childRuns(), "the child still ran after the input overflow")
	})
}

func TestExecuteProcessSignalAndDisconnectCleanup(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	require.NoError(t, err)

	t.Run("explicit ProcessSignal terminates process group", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, readyEv := stream.writer.nextFrame(t, ctx)
		require.NotEmpty(t, readyEv.GetStdout())

		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_TERM},
		})
		msg, exitEv := stream.writer.nextFrame(t, ctx)
		require.True(t, msg.GetEnd())
		exited := exitEv.GetExited()
		require.NotNil(t, exited)
		require.NoError(t, stream.waitDone(t, ctx))
		if runtime.GOOS != "windows" {
			assert.EqualValues(t, syscall.SIGTERM, exited.Signal)
			assert.EqualValues(t, 128+syscall.SIGTERM, exited.GetExitCode())
		}
	})

	t.Run("ProcessSignal stops a detached descendant", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		if runtime.GOOS == "windows" {
			t.Skip("Windows Job Objects contain descendants without process-table observation")
		}
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// The clock does not advance, so only the signal can capture the descendant.
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=parent"},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, descendantRuns := stream.expectProcess(t, ctx)

		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_TERM},
		})
		msg, exitEv := stream.writer.nextFrame(t, ctx)
		require.True(t, msg.GetEnd())
		exited := exitEv.GetExited()
		require.NotNil(t, exited)
		require.NoError(t, stream.waitDone(t, ctx))
		assert.Empty(t, exited.Failure)
		assert.EqualValues(t, syscall.SIGTERM, exited.Signal)
		assert.False(t, descendantRuns(), "the detached descendant still ran after ProcessExited")
	})

	t.Run("ProcessSignal reaches every process of the group", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no process-group signals")
		}
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))
		marker := filepath.Join(t.TempDir(), "handled")

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=signal-group", "LM_EXEC_MARKER=" + marker},
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, readyEv := stream.writer.nextFrame(t, ctx)
		require.Equal(t, "ready\n", string(readyEv.GetStdout()))
		require.NoFileExists(t, marker)

		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_TERM},
		})
		msg, exitEv := stream.writer.nextFrame(t, ctx)
		require.True(t, msg.GetEnd())
		exited := exitEv.GetExited()
		require.NotNil(t, exited)
		require.NoError(t, stream.waitDone(t, ctx))
		assert.Empty(t, exited.Failure)
		require.NotNil(t, exited.ExitCode)
		assert.Zero(t, exited.GetExitCode())
		assert.FileExists(t, marker, "the child of the root never handled the signal")
	})

	t.Run("cancel with open stdin stops a detached descendant", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		if runtime.GOOS == "windows" {
			t.Skip("Windows Job Objects contain descendants without process-table observation")
		}
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// The clock does not advance, so no observation captures the descendant.
		delayOwnerCancel(t, m)
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=parent", promptRaceExit},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, descendantRuns := stream.expectProcess(t, ctx)

		stream.ctrl.OnCancel()
		require.NoError(t, stream.waitDone(t, ctx))
		assert.False(t, descendantRuns(), "the detached descendant still ran after the cancellation")
	})

	t.Run("cancel ends the input of a child that ignores the signal", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("Windows ends the Job Object, so no child survives the cancellation")
		}
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))
		marker := filepath.Join(t.TempDir(), "input-ended")

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=end-of-input-after-signal", "LM_EXEC_MARKER=" + marker},
			Stdin:  true,
		}, 16384, nil)
		stream.expectStarted(t, ctx)
		_, readyEv := stream.writer.nextFrame(t, ctx)
		require.Equal(t, "ready\n", string(readyEv.GetStdout()))

		stream.ctrl.OnCancel()
		require.NoError(t, stream.waitDone(t, ctx))
		assert.FileExists(t, marker, "the Worker killed the child and never ended its input")
	})

	t.Run("timeout with open stdin reports the timeout", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		clock := testutil.NewQuartzMock(t)
		m := New(t.TempDir(), t.TempDir(), clock)
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		// The fixture exits with 0 as soon as its stdin closes, so a wrong order
		// makes the timeout look like a normal exit.
		delayOwnerCancel(t, m)
		deadlineTimer := clock.Trap().AfterFunc()
		defer deadlineTimer.Close()
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch:    directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:       []string{"LM_EXEC_LIFETIME=echo-stdin", promptRaceExit},
			Stdin:     true,
			TimeoutMs: 1000,
		}, 16384, nil)
		require.Equal(t, time.Second, testutil.WaitForTimer(t, ctx, deadlineTimer))
		stream.expectStarted(t, ctx)
		stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("ready")}},
		})
		_, readyEv := stream.writer.nextFrame(t, ctx)
		require.Equal(t, "ready", string(readyEv.GetStdout()))

		advanceProcessClock(ctx, clock, time.Second)
		msg, exitEv := stream.writer.nextFrame(t, ctx)
		require.True(t, msg.GetEnd())
		require.NoError(t, stream.waitDone(t, ctx))
		assert.True(t, exitEv.GetExited().GetTimedOut())
		assert.Empty(t, exitEv.GetExited().GetFailure())
	})

	t.Run("pipelined early signal before ownerReady stops child", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		caller := channel.LocalIPCCaller(userid.MustNew("alice"))

		writer := newExecStreamTestWriter()
		rawSig, err := proto.Marshal(&pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_KILL},
		})
		require.NoError(t, err)
		writer.preBoundFrames = [][]byte{rawSig}

		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
		}, 16384, writer)
		stream.expectStarted(t, ctx)

		var exited *pb.ProcessExited
		for exited == nil {
			msg, ev := stream.writer.nextFrame(t, ctx)
			require.Nil(t, msg.GetError())
			if ex := ev.GetExited(); ex != nil {
				require.True(t, msg.GetEnd())
				exited = ex
			}
		}
		require.NoError(t, stream.waitDone(t, ctx))
		if runtime.GOOS != "windows" {
			assert.EqualValues(t, syscall.SIGKILL, exited.Signal)
		}
	})

	// The "descendant" fixture sleeps for longer than the test limit, so only the
	// Worker can end it. The "short-output" fixture also produces output.
	for _, lifetime := range []string{"descendant", "short-output"} {
		t.Run("failed ProcessStarted send reaps "+lifetime+" child without deadlock or ProcessExited", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
			defer m.Close()
			caller := channel.LocalIPCCaller(userid.MustNew("alice"))

			writer := newExecStreamTestWriter()
			writer.failSendAt = 1
			writer.failSendErr = errors.New("transport closed on started")

			err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
				Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
				Env:    []string{"LM_EXEC_LIFETIME=" + lifetime},
				Stdin:  true,
			}}, 16384, writer)
			require.NoError(t, err)
			require.NoError(t, ctx.Err(), "the child ran until the test limit")
			m.jobs.Wait()
			assert.Empty(t, writer.frames, "no ProcessExited or output frame may be emitted after ProcessStarted fails")
			m.mu.Lock()
			assert.Empty(t, m.sessions)
			m.mu.Unlock()
		})
	}
}

func TestExecuteProcessProtocolValidation(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	require.NoError(t, err)
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))

	t.Run("pre-start rejections", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()

		require.ErrorContains(t, m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{}, 16384, newExecStreamTestWriter()),
			"process spec is required")
		require.ErrorContains(t, m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{
			Spec: &pb.ProcessSpec{Launch: directLaunch("echo")},
		}, 512, newExecStreamTestWriter()), "invalid process chunk size")
		require.ErrorContains(t, m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{
			Spec: &pb.ProcessSpec{Launch: shellLaunch("echo", "sh\x00bad")},
		}, 16384, newExecStreamTestWriter()), "cannot contain NUL")
	})

	t.Run("pipelined pre-BindStream violation never spawns child", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()
		forbidSpawn(t, m)
		marker := filepath.Join(t.TempDir(), "should-not-exist")
		writer := newExecStreamTestWriter()
		badStdin, err := proto.Marshal(&pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("hi")}},
		})
		require.NoError(t, err)
		writer.preBoundFrames = [][]byte{badStdin}

		err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=marker", "LM_EXEC_MARKER=" + marker},
			Stdin:  false,
		}}, 16384, writer)
		require.NoError(t, err)
		require.NoFileExists(t, marker)
		errs := writer.recordedErrors()
		require.Len(t, errs, 1)
		assert.EqualValues(t, codes.FailedPrecondition, errs[0].code)
	})

	t.Run("abort between the BindStream check and the spawn keeps its reason", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name       string
			abort      func(m *Manager, ctrl channel.StreamController)
			wantErrors []streamErrorRecord
		}{
			{
				name:       "protocol violation",
				abort:      func(_ *Manager, ctrl channel.StreamController) { ctrl.OnClientFrame([]byte{0xff, 0xff}) },
				wantErrors: []streamErrorRecord{{code: int32(codes.InvalidArgument), message: "malformed process input frame"}},
			},
			{
				name:  "stream cancellation",
				abort: func(_ *Manager, ctrl channel.StreamController) { ctrl.OnCancel() },
			},
			{
				name:  "manager shutdown",
				abort: func(m *Manager, _ channel.StreamController) { m.cancel() },
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.WallClockContext(t)
				m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
				defer m.Close()
				marker := filepath.Join(t.TempDir(), "should-not-exist")
				writer := newExecStreamTestWriter()
				m.startCommand = func(cmd *exec.Cmd, clock quartz.Clock, stdout, stderr io.Writer) (*trackedCommand, error) {
					tc.abort(m, writer.waitBound(t, ctx))
					return startTrackedCommand(cmd, clock, stdout, stderr)
				}

				err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
					Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
					Env:    []string{"LM_EXEC_LIFETIME=marker", "LM_EXEC_MARKER=" + marker},
				}}, 16384, writer)
				require.NoError(t, err)
				require.NoFileExists(t, marker)
				require.Equal(t, tc.wantErrors, writer.recordedErrors())
				require.Len(t, writer.frames, 1)
				msg, ev := writer.nextFrame(t, ctx)
				require.True(t, msg.GetEnd())
				require.Nil(t, ev)
			})
		}
	})

	t.Run("violation during the ProcessExited send reaches the client", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.WallClockContext(t)
		m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
		defer m.Close()

		writer := newExecStreamTestWriter()
		writer.heldExit = make(chan struct{}, 1)
		stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
			Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
			Env:    []string{"LM_EXEC_LIFETIME=short-output"},
		}, 16384, writer)
		stream.expectStarted(t, ctx)
		select {
		case <-writer.heldExit:
		case <-ctx.Done():
			t.Fatal("ExecuteProcess never sent ProcessExited")
		}
		stream.ctrl.OnClientFrame([]byte{0xff, 0xff})

		require.NoError(t, stream.waitDone(t, ctx))
		require.Equal(t, []streamErrorRecord{
			{code: int32(codes.InvalidArgument), message: "malformed process input frame"},
		}, writer.recordedErrors())
		for _, ev := range writer.remainingEvents(t) {
			assert.Nil(t, ev.GetExited(), "protocol violation must not emit ProcessExited")
		}
	})

	midStreamCases := []struct {
		name     string
		stdin    bool
		setup    func(t *testing.T, stream *startedExecStream)
		raw      []byte
		input    *pb.ExecuteProcessInput
		wantCode codes.Code
	}{
		{
			name:     "malformed protobuf",
			raw:      []byte{0xff, 0xff},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "unset action",
			input:    &pb.ExecuteProcessInput{},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "zero output credit",
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_OutputCredit{OutputCredit: 0}},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "unspecified signal",
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_UNSPECIFIED}},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "stdin when disabled",
			stdin:    false,
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("x")}}},
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "empty stdin without eof",
			stdin:    true,
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{}}},
			wantCode: codes.InvalidArgument,
		},
		{
			name:     "oversized stdin chunk",
			stdin:    true,
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: make([]byte, 8193)}}},
			wantCode: codes.InvalidArgument,
		},
		{
			name:  "stdin after eof",
			stdin: true,
			setup: func(t *testing.T, stream *startedExecStream) {
				stream.writer.sendInput(t, stream.ctrl, &pb.ExecuteProcessInput{
					Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Eof: true}},
				})
			},
			input:    &pb.ExecuteProcessInput{Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte("late")}}},
			wantCode: codes.FailedPrecondition,
		},
	}

	for _, tc := range midStreamCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
			defer m.Close()

			stream := startExecStream(t, ctx, m, caller, &pb.ProcessSpec{
				Launch: directLaunch(exe, "-test.run=^TestProcessLifetimeFixture$"),
				Env:    []string{"LM_EXEC_LIFETIME=blocked-input"},
				Stdin:  tc.stdin,
			}, 16384, nil)
			stream.expectStarted(t, ctx)
			_, readyEv := stream.writer.nextFrame(t, ctx)
			require.NotEmpty(t, readyEv.GetStdout())

			if tc.setup != nil {
				tc.setup(t, stream)
			}
			if tc.raw != nil {
				stream.ctrl.OnClientFrame(tc.raw)
			} else {
				stream.writer.sendInput(t, stream.ctrl, tc.input)
			}

			require.NoError(t, stream.waitDone(t, ctx))
			errs := stream.writer.recordedErrors()
			require.Len(t, errs, 1)
			assert.EqualValues(t, tc.wantCode, errs[0].code)
			for _, ev := range stream.writer.remainingEvents(t) {
				assert.Nil(t, ev.GetExited(), "protocol violation must not emit ProcessExited")
			}
		})
	}
}

// violatingContext reports a protocol violation as soon as somebody reads Err.
type violatingContext struct {
	context.Context
	violate func()
}

func (c violatingContext) Err() error {
	c.violate()
	return c.Context.Err()
}

// A client can break the protocol while the Worker chooses the final frame. The
// first read of the delivery context stands for that moment.
func TestExecStreamFinishKeepsALateViolation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	window := tunnelflow.NewWindow(1)
	defer window.Close()
	ctrl := newExecStreamController(false, 64, window, cancel)
	writer := newExecStreamTestWriter()
	sender := &execStreamSender{
		sender:         writer,
		deliveryCtx:    violatingContext{Context: ctx, violate: sync.OnceFunc(func() { ctrl.OnClientFrame([]byte{0xff, 0xff}) })},
		cancelDelivery: cancel,
	}
	sender.finish(ctrl, &pb.ProcessExited{ExitCode: proto.Int32(0)})
	assert.Equal(t, []streamErrorRecord{{code: int32(codes.InvalidArgument), message: "malformed process input frame"}}, writer.recordedErrors())
	assert.Len(t, writer.frames, 1, "the error must be the only final frame")
}

func TestExecuteProcessBindStreamRefusal(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	forbidSpawn(t, m)
	caller := channel.LocalIPCCaller(userid.MustNew("alice"))
	marker := filepath.Join(t.TempDir(), "should-not-start")

	writer := newExecStreamTestWriter()
	writer.refuseBind = true
	err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Spec: &pb.ProcessSpec{
		Launch: directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
		Env:    []string{"LM_EXEC_LIFETIME=marker", "LM_EXEC_MARKER=" + marker},
	}}, 16384, writer)
	require.ErrorIs(t, err, ErrRefused)
	require.NoFileExists(t, marker)
}

func TestResolveExecDirAndSignalQueueBoundaries(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	got, err := resolveExecDir("", home)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(home), got)

	got, err = resolveExecDir("~", home)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(home), got)

	_, err = resolveExecDir("", "")
	require.Error(t, err)
	_, err = resolveExecDir("", "relative/home")
	require.Error(t, err)
	_, err = resolveExecDir("~", "")
	require.Error(t, err)

	// Unknown signal enum value must trigger codes.InvalidArgument.
	win := tunnelflow.NewWindow(1)
	defer win.Close()
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctrl := newExecStreamController(false, 64, win, cancel)
	badSig, err := proto.Marshal(&pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal(99)},
	})
	require.NoError(t, err)
	ctrl.OnClientFrame(badSig)
	pe := ctrl.protocolError()
	require.NotNil(t, pe)
	assert.Equal(t, codes.InvalidArgument, pe.code)

	// Signal queue saturation preserves PROCESS_SIGNAL_KILL at the tail.
	win2 := tunnelflow.NewWindow(1)
	defer win2.Close()
	_, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	ctrl2 := newExecStreamController(false, 64, win2, cancel2)
	termBytes, err := proto.Marshal(&pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_TERM},
	})
	require.NoError(t, err)
	killBytes, err := proto.Marshal(&pb.ExecuteProcessInput{
		Action: &pb.ExecuteProcessInput_Signal{Signal: pb.ProcessSignal_PROCESS_SIGNAL_KILL},
	})
	require.NoError(t, err)
	for range maxQueuedProcessSignals + 4 {
		ctrl2.OnClientFrame(termBytes)
	}
	ctrl2.OnClientFrame(killBytes)
	var drained []pb.ProcessSignal
	for {
		sig, ok := ctrl2.popSignal()
		if !ok {
			break
		}
		drained = append(drained, sig)
	}
	require.Len(t, drained, maxQueuedProcessSignals)
	assert.Equal(t, pb.ProcessSignal_PROCESS_SIGNAL_KILL, drained[len(drained)-1])
}

type observingWriteCloser struct {
	io.WriteCloser
	beforeWrite func()
	afterWrite  func(error)
}

func (w *observingWriteCloser) Write(p []byte) (int, error) {
	if w.beforeWrite != nil {
		w.beforeWrite()
	}
	n, err := w.WriteCloser.Write(p)
	if w.afterWrite != nil {
		w.afterWrite(err)
	}
	return n, err
}

func (c *execStreamController) stdinPending() int {
	c.stdinMu.Lock()
	defer c.stdinMu.Unlock()
	return c.stdinCount
}

func TestBuildCmdExeCommandLine(t *testing.T) {
	t.Parallel()
	line, err := buildCmdExeCommandLine(`C:\Windows\System32\cmd.exe`, `echo "hello world" && exit 0`)
	require.NoError(t, err)
	assert.Equal(t, `C:\Windows\System32\cmd.exe /D /C "echo "hello world" && exit 0"`, line)

	quoted, err := buildCmdExeCommandLine(`C:\Program Files\cmd.exe`, `echo "a b"`)
	require.NoError(t, err)
	assert.Equal(t, `"C:\Program Files\cmd.exe" /D /C "echo "a b""`, quoted)

	_, err = buildCmdExeCommandLine("", "echo ok")
	require.Error(t, err)
	_, err = buildCmdExeCommandLine(`C:\cmd.exe\`, "echo ok")
	require.Error(t, err)
	_, err = buildCmdExeCommandLine(`C:\cmd.exe`, "echo hi\necho bye")
	require.Error(t, err)
}

func TestExecuteProcessRelativeShellUsesSpecDir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	ctx := testutil.WallClockContext(t)
	workDir := t.TempDir()
	binDir := filepath.Join(workDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	shellPath := filepath.Join(binDir, "mysh")
	testutil.WriteExecutable(t, shellPath, "#!/bin/sh\nprintf 'from-rel-shell:%s' \"$2\"\n")

	m := New(t.TempDir(), t.TempDir(), testutil.NewQuartzMock(t))
	defer m.Close()
	stream := startExecStream(t, ctx, m, channel.LocalIPCCaller(userid.MustNew("alice")), &pb.ProcessSpec{
		Launch: shellLaunch("hello-dir", "./bin/mysh"),
		Dir:    workDir,
	}, 16<<10, nil)
	stream.expectStarted(t, ctx)

	var stdout bytes.Buffer
	var exited *pb.ProcessExited
	for exited == nil {
		msg, ev := stream.writer.nextFrame(t, ctx)
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			stdout.Write(kind.Stdout)
		case *pb.ExecuteProcessEvent_Exited:
			require.True(t, msg.GetEnd())
			exited = kind.Exited
		}
	}
	require.NoError(t, stream.waitDone(t, ctx))
	assert.Equal(t, "from-rel-shell:hello-dir", stdout.String())
	require.NotNil(t, exited.ExitCode)
	assert.EqualValues(t, 0, exited.GetExitCode())
}

func TestTrackedCommandWaitPreservesNaturalNonZeroExitOnLateTimeout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX exit fixture")
	}
	ctx := testutil.WallClockContext(t)
	execCtx, stopExec := context.WithCancelCause(ctx)
	defer stopExec(nil)

	cmd := exec.CommandContext(execCtx, "/bin/sh", "-c", "exit 7")
	owned, err := startTrackedCommand(cmd, testutil.NewQuartzMock(t), io.Discard, io.Discard)
	require.NoError(t, err)

	// Wait until the process exits naturally before firing the late deadline.
	testutil.RequireEventually(t, func() bool {
		live := procutil.InspectLiveProcess(cmd.Process.Pid)
		return !live.Alive
	}, "child process should exit before late timeout")
	stopExec(context.DeadlineExceeded)

	exited, cause := owned.wait(execCtx, nil)
	assert.NoError(t, cause)
	assert.False(t, exited.GetTimedOut())
	assert.Empty(t, exited.GetFailure())
	require.NotNil(t, exited.ExitCode)
	assert.EqualValues(t, 7, exited.GetExitCode())
}

type blockingSendWriter struct {
	*execStreamTestWriter
	blockCount int
	blocked    chan struct{}
}

func (w *blockingSendWriter) SendStream(ctx context.Context, msg *pb.InnerStreamMessage) error {
	w.mu.Lock()
	shouldBlock := w.blockCount > 0
	if shouldBlock {
		w.blockCount--
	}
	w.mu.Unlock()
	if shouldBlock {
		select {
		case w.blocked <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	return w.execStreamTestWriter.SendStream(ctx, msg)
}

func TestExecStreamSenderFinalFrameTimeout(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	w := &blockingSendWriter{
		execStreamTestWriter: newExecStreamTestWriter(),
		blockCount:           2,
		blocked:              make(chan struct{}, 2),
	}
	sender := &execStreamSender{
		sender:            w,
		deliveryCtx:       ctx,
		cancelDelivery:    cancel,
		finalFrameTimeout: 25 * time.Millisecond,
	}
	sender.sendError(codes.InvalidArgument, "congested")
	assert.True(t, sender.ended)

	sender2 := &execStreamSender{
		sender:            w,
		deliveryCtx:       ctx,
		cancelDelivery:    cancel,
		finalFrameTimeout: 25 * time.Millisecond,
	}
	sender2.sendBestEffortEnd()
	assert.True(t, sender2.ended)
}

func TestExecStreamSenderManagerCloseDuringOutputEmitsEnd(t *testing.T) {
	t.Parallel()
	deliveryCtx, cancelDelivery := context.WithCancel(t.Context())
	w := &blockingSendWriter{
		execStreamTestWriter: newExecStreamTestWriter(),
		blockCount:           1,
		blocked:              make(chan struct{}, 1),
	}
	win := tunnelflow.NewWindow(1)
	defer win.Close()
	ctrl := newExecStreamController(false, 64, win, cancelDelivery)
	sender := &execStreamSender{
		sender:            w,
		deliveryCtx:       deliveryCtx,
		cancelDelivery:    cancelDelivery,
		finalFrameTimeout: time.Second,
	}

	sendErrCh := make(chan error, 1)
	go func() {
		sendErrCh <- sender.sendEvent(&pb.ExecuteProcessEvent{
			Event: &pb.ExecuteProcessEvent_Stdout{Stdout: []byte("partial")},
		}, false)
	}()
	testutil.Receive(t, w.blocked, "output send blocked")
	cancelDelivery()
	require.ErrorIs(t, testutil.Receive(t, sendErrCh, "withdrawn output send"), context.Canceled)

	sender.finish(ctrl, nil)
	frame := testutil.Receive(t, w.frames, "best-effort End frame")
	assert.True(t, frame.GetEnd())
	assert.Nil(t, frame.GetError())
	assert.Empty(t, w.frames)
}

func TestExecuteProcessTimeoutArmedDuringBlockedProcessStarted(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()

	w := &blockingSendWriter{
		execStreamTestWriter: newExecStreamTestWriter(),
		blockCount:           1,
		blocked:              make(chan struct{}, 1),
	}
	done := make(chan error, 1)
	go func() {
		done <- m.ExecuteProcess(ctx, channel.LocalIPCCaller(userid.MustNew("alice")), &pb.ExecuteProcessRequest{
			Spec: &pb.ProcessSpec{
				Launch:    directLaunch(os.Args[0], "-test.run=^TestProcessLifetimeFixture$"),
				Env:       []string{"LM_EXEC_LIFETIME=blocked-input", promptRaceExit},
				Stdin:     true,
				TimeoutMs: 500,
			},
		}, 16<<10, w)
	}()

	testutil.Receive(t, w.blocked, "ProcessStarted frame blocked")
	// Advance the virtual clock past TimeoutMs while ProcessStarted is still stalled.
	advanceProcessClock(ctx, clock, time.Second)

	// Unblock ProcessStarted by canceling the stream via the bound controller.
	ctrl := testutil.Receive(t, w.bound, "bound controller")
	ctrl.OnCancel()
	require.NoError(t, testutil.Receive(t, done, "ExecuteProcess exit"))
}

func TestExecStreamController_StdinRingWraparound(t *testing.T) {
	t.Parallel()
	win := tunnelflow.NewWindow(1)
	defer win.Close()
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctrl := newExecStreamController(true, 64, win, cancel)

	push := func(s string) {
		b, err := proto.Marshal(&pb.ExecuteProcessInput{
			Action: &pb.ExecuteProcessInput_Stdin{Stdin: &pb.ProcessStdinChunk{Data: []byte(s)}},
		})
		require.NoError(t, err)
		ctrl.OnClientFrame(b)
	}

	// Push and pop across > 2 full ring rotations to verify head/count wraparound.
	const rounds = channelwire.ExecInitialInputCredit*2 + 17
	nextPush := 0
	for popIdx := range rounds {
		for nextPush < rounds && ctrl.stdinPending() < channelwire.ExecInitialInputCredit {
			push(fmt.Sprintf("chunk-%d", nextPush))
			nextPush++
		}
		chunk, eof, closed := ctrl.popStdin()
		require.False(t, closed)
		require.False(t, eof)
		require.Equal(t, fmt.Sprintf("chunk-%d", popIdx), string(chunk))
	}
	assert.Zero(t, ctrl.stdinPending())
	assert.Nil(t, ctrl.protocolError())

	// Exceeding the ring capacity must fail with ResourceExhausted.
	for i := range channelwire.ExecInitialInputCredit + 1 {
		push(fmt.Sprintf("fill-%d", i))
	}
	pe := ctrl.protocolError()
	require.NotNil(t, pe)
	assert.Equal(t, codes.ResourceExhausted, pe.code)
}
