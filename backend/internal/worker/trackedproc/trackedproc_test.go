package trackedproc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

const fixtureVariable = "LM_TRACKEDPROC_FIXTURE"

// shortOutput is not valid UTF-8, because a copy must not change any byte.
var shortOutput = []byte{0, 255, 1, 254, 2, 253, 3, 252, 4, 251}

// TestProcessFixture is no test. The other tests start it as their command.
func TestProcessFixture(t *testing.T) {
	if os.Getenv(fixtureVariable) == "" {
		return
	}
	if _, err := os.Stdout.Write(shortOutput); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func fixtureCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessFixture$")
	cmd.Env = append(os.Environ(), fixtureVariable+"=1")
	return cmd
}

// pausedWriter is a destination that takes nothing until resume closes, such as a client without credit.
type pausedWriter struct {
	entered, resume chan struct{}
	enter           sync.Once
	kept            bytes.Buffer
}

func newPausedWriter() *pausedWriter {
	return &pausedWriter{entered: make(chan struct{}), resume: make(chan struct{})}
}

func (w *pausedWriter) Write(data []byte) (int, error) {
	w.enter.Do(func() { close(w.entered) })
	<-w.resume
	return w.kept.Write(data)
}

// closeAtExit returns a channel that closes after the process of c ended.
func closeAtExit(c *Command) <-chan struct{} {
	nativeExit := make(chan struct{})
	stopTracking := c.stopTracking
	c.stopTracking = func() error {
		defer close(nativeExit)
		return stopTracking()
	}
	return nativeExit
}

func waitFor(t *testing.T, ctx context.Context, done <-chan struct{}, problem string) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(problem)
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

func TestProcessOutputBackpressureAfterExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	stdout := newPausedWriter()
	owned, err := Start(fixtureCommand(ctx), testutil.NewQuartzMock(t), stdout, io.Discard)
	require.NoError(t, err)
	nativeExit := closeAtExit(owned)
	result := make(chan *pb.ProcessExited, 1)
	go func() {
		finished, _ := owned.Wait(ctx, nil)
		result <- finished
	}()
	waitFor(t, ctx, nativeExit, "child could not exit with output delivery paused")
	waitFor(t, ctx, stdout.entered, "no output arrived")
	// A reader may catch up after the inherited-pipe deadline while the destination pauses.
	select {
	case <-time.After(processPipeReadTimeout + 250*time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(stdout.resume)
	finished := <-result
	require.Empty(t, finished.Failure)
	require.NotNil(t, finished.ExitCode)
	require.Zero(t, finished.GetExitCode())
	require.Equal(t, shortOutput, stdout.kept.Bytes())
}

func TestProcessDeadlineAfterNativeExit(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	execution, expire := context.WithCancelCause(ctx)
	defer expire(nil)
	// The destination still waits after the child exited.
	stdout := newPausedWriter()
	clock := testutil.NewQuartzMock(t)
	owned, err := Start(fixtureCommand(execution), clock, stdout, io.Discard)
	require.NoError(t, err)
	timeout := clock.AfterFunc(time.Second, func() { expire(context.DeadlineExceeded) })
	nativeExit := closeAtExit(owned)
	result := make(chan *pb.ProcessExited, 1)
	go func() {
		finished, _ := owned.Wait(execution, func() { timeout.Stop() })
		result <- finished
	}()
	waitFor(t, ctx, nativeExit, "child could not exit with output delivery paused")
	for passed := time.Duration(0); passed < time.Second; {
		step := time.Second - passed
		if next, ok := clock.Peek(); ok {
			step = min(step, next)
		}
		clock.Advance(step).MustWait(ctx)
		passed += step
	}
	require.NoError(t, execution.Err(), "the execution deadline fired after the native exit")
	// Cancellation from another source also cannot replace the native result.
	expire(context.Canceled)
	close(stdout.resume)
	select {
	case finished := <-result:
		require.False(t, finished.TimedOut)
		require.Empty(t, finished.Failure)
		require.NotNil(t, finished.ExitCode)
		require.Zero(t, finished.GetExitCode())
	case <-ctx.Done():
		t.Fatal("final exit was unavailable")
	}
	require.Equal(t, shortOutput, stdout.kept.Bytes())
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
	owned, err := Start(fixtureCommand(ctx), quartz.NewReal(), io.Discard, io.Discard)
	require.NoError(t, err)
	require.NoError(t, owned.Owner().Wait())
	cancel(context.DeadlineExceeded)
	result, cause := owned.Wait(ctx, nil)
	require.NoError(t, cause)
	require.False(t, result.TimedOut)
	require.NotNil(t, result.ExitCode)
	require.Zero(t, *result.ExitCode)
	require.False(t, owned.CleanupUnconfirmed())
}

func TestCommandWaitPreservesNaturalNonZeroExitOnLateTimeout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX exit fixture")
	}
	ctx := testutil.WallClockContext(t)
	execCtx, stopExec := context.WithCancelCause(ctx)
	defer stopExec(nil)

	cmd := exec.CommandContext(execCtx, "/bin/sh", "-c", "exit 7")
	owned, err := Start(cmd, testutil.NewQuartzMock(t), io.Discard, io.Discard)
	require.NoError(t, err)

	// Wait until the process exits naturally before firing the late deadline.
	testutil.RequireEventually(t, func() bool {
		live := procutil.InspectLiveProcess(cmd.Process.Pid)
		return !live.Alive
	}, "child process should exit before late timeout")
	stopExec(context.DeadlineExceeded)

	exited, cause := owned.Wait(execCtx, nil)
	assert.NoError(t, cause)
	assert.False(t, exited.GetTimedOut())
	assert.Empty(t, exited.GetFailure())
	require.NotNil(t, exited.ExitCode)
	assert.EqualValues(t, 7, exited.GetExitCode())
}

// The owner tells a caller that the context ended the command, so that the caller closes the input only then.
func TestStartWithHook_TheEndOfTheContext(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	execution, stop := context.WithCancelCause(testutil.WallClockContext(t))
	defer stop(nil)
	cmd := exec.CommandContext(execution, "/bin/sh", "-c", "sleep 60")
	hooked := false
	owned, err := StartWithHook(cmd, testutil.NewQuartzMock(t), io.Discard, io.Discard, func(got *exec.Cmd) {
		assert.Same(t, cmd, got)
		hooked = true
	})
	require.NoError(t, err)
	select {
	case <-owned.OwnerCanceled():
		t.Fatal("nobody canceled the command")
	default:
	}
	stop(context.DeadlineExceeded)
	exited, cause := owned.Wait(execution, nil)
	<-owned.OwnerCanceled()
	assert.True(t, hooked)
	assert.ErrorIs(t, cause, context.DeadlineExceeded)
	assert.True(t, exited.GetTimedOut())
	assert.Nil(t, exited.ExitCode)
}

// A check shows both outputs, and two pipes would lose their order.
func TestStart_OnePipeForBothOutputs(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	ctx := testutil.WallClockContext(t)
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "for i in 1 2 3; do echo out $i; echo err $i >&2; done; exit 7")
	owned, err := Start(cmd, testutil.NewQuartzMock(t), &output, nil)
	require.NoError(t, err)
	exited, cause := owned.Wait(ctx, nil)
	require.NoError(t, cause)
	assert.Empty(t, exited.GetFailure())
	assert.EqualValues(t, 7, exited.GetExitCode())
	assert.Equal(t, "out 1\nerr 1\nout 2\nerr 2\nout 3\nerr 3\n", output.String())
	assert.False(t, owned.CleanupUnconfirmed())
}

func TestStart_AProgramThatDoesNotExist(t *testing.T) {
	t.Parallel()
	_, err := Start(exec.Command("lm-no-such-program"), testutil.NewQuartzMock(t), io.Discard, io.Discard)
	require.ErrorIs(t, err, exec.ErrNotFound)
}
