package permissions

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProtectedFileRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err   error
		allow bool
	}{
		{nil, true}, {os.ErrNotExist, true}, {errors.New("unavailable"), true},
		{syscall.EPERM, false}, {syscall.EACCES, false}, {&os.PathError{Op: "open", Path: "fixture", Err: syscall.EPERM}, false},
	} {
		require.Equal(t, tc.allow, accessAllowed(tc.err), tc.err)
	}
}

func TestAppReport_EmptyOutputReturnsRunError(t *testing.T) {
	t.Parallel()
	// Simulate open --stdout creating an empty file and timing out before the helper writes anything.
	_, err := appReportWith(t.Context(), "/Applications/LeapMux Computer Use.app", time.Second, func(_ context.Context, _, output, _ string, _ []string) error {
		require.NoError(t, os.WriteFile(output, nil, 0600))
		return context.DeadlineExceeded
	}, "--permissions")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestAppReport_EmptyOutputWithoutRunErrorFails(t *testing.T) {
	t.Parallel()
	_, err := appReportWith(t.Context(), "/Applications/LeapMux Computer Use.app", time.Second, func(_ context.Context, _, output, _ string, _ []string) error {
		return os.WriteFile(output, nil, 0600)
	}, "--permissions")
	require.ErrorContains(t, err, "empty permission report")
}

func TestAppReport_PartialJSONFails(t *testing.T) {
	t.Parallel()
	_, err := inspectGrantsWith(t.Context(), "/Applications/LeapMux Computer Use.app", time.Second, func(_ context.Context, _, output, _ string, _ []string) error {
		return os.WriteFile(output, []byte(`{"screen_recording_granted":true`), 0600)
	}, "--permissions")
	require.Error(t, err)
	require.ErrorContains(t, err, "incomplete")
}

func TestAppReport_LateHelperIsKilledAndTimedOut(t *testing.T) {
	t.Parallel()
	var childPID atomic.Int64
	t.Cleanup(func() {
		if pid := int(childPID.Load()); pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	_, err := appReportWith(t.Context(), "/Applications/LeapMux Computer Use.app", 150*time.Millisecond, func(ctx context.Context, _, output, pidFile string, _ []string) error {
		require.NoError(t, os.WriteFile(output, nil, 0600))
		// Spawn a detached helper like LaunchServices (`open -n -g -W`): killing `open` does not kill the child.
		// Keep pidFile in argv just like `leapmux-computer-use --pid-file <pidFile>`.
		cmd := exec.Command("/bin/sh", "-c", `trap 'exit 0' TERM; echo $$ > "$1"; while true; do sleep 0.05; done`, "fake-helper", pidFile)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		require.NoError(t, cmd.Start())
		childPID.Store(int64(cmd.Process.Pid))
		go func() { _ = cmd.Wait() }()
		// Wait until the helper writes its PID file.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if raw, readErr := os.ReadFile(pidFile); readErr == nil && strings.TrimSpace(string(raw)) != "" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		<-ctx.Done()
		return ctx.Err()
	}, "--permissions")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	pid := int(childPID.Load())
	require.Positive(t, pid)
	// The orphaned helper process must no longer be alive.
	require.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, time.Second, 10*time.Millisecond, "helper pid %d still alive after timeout", pid)
}

func TestAppReport_OnlyOneCheckRunsAtATime(t *testing.T) {
	t.Parallel()
	var active atomic.Int32
	var maxActive atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32

	launch := func(_ context.Context, _, output, _ string, _ []string) error {
		n := active.Add(1)
		for {
			prev := maxActive.Load()
			if n <= prev || maxActive.CompareAndSwap(prev, n) {
				break
			}
		}
		defer active.Add(-1)
		if calls.Add(1) == 1 {
			close(firstEntered)
			<-releaseFirst
		}
		return os.WriteFile(output, []byte(`{"screen_recording_granted":true,"accessibility_granted":true}`), 0600)
	}

	done1 := make(chan error, 1)
	go func() {
		_, err := appReportWith(t.Context(), "/Applications/LeapMux Computer Use.app", 2*time.Second, launch, "--permissions")
		done1 <- err
	}()
	<-firstEntered

	done2 := make(chan error, 1)
	go func() {
		_, err := appReportWith(t.Context(), "/Applications/LeapMux Computer Use.app", 2*time.Second, launch, "--permissions")
		done2 <- err
	}()
	// Give the second check time to attempt concurrent entry.
	time.Sleep(50 * time.Millisecond)
	close(releaseFirst)

	require.NoError(t, <-done1)
	require.NoError(t, <-done2)
	require.Equal(t, int32(1), maxActive.Load(), "at most one helper check may run at a time")
}
