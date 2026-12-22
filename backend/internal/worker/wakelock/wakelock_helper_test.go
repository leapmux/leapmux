//go:build darwin || linux

package wakelock

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// newCatLock holds a lock through a plain cat, which waits on the pipe as the
// child of systemd-inhibit does.
func newCatLock(t *testing.T) *helperLock {
	t.Helper()
	lock := &helperLock{name: "cat"}
	t.Cleanup(func() { assert.NoError(t, lock.Release()) })
	return lock
}

func requireExited(t *testing.T, helper *lockHelper) {
	t.Helper()
	select {
	case <-helper.exited:
	case <-testutil.WallClockContext(t).Done():
		t.Fatal("the helper process still runs")
	}
}

func TestHelperLock_HoldsOneHelperUntilTheRelease(t *testing.T) {
	t.Parallel()
	lock := newCatLock(t)
	require.NoError(t, lock.Release(), "a release without a lock does nothing")

	require.NoError(t, lock.Acquire())
	helper := lock.helper
	require.NotNil(t, helper)
	require.NoError(t, lock.Acquire())
	assert.Same(t, helper, lock.helper, "a renewal keeps the helper that runs")

	require.NoError(t, lock.Release())
	requireExited(t, helper)
	require.NoError(t, lock.Release())

	require.NoError(t, lock.Acquire())
	assert.NotSame(t, helper, lock.helper, "the lock can be taken again")
}

func TestHelperLock_ReplacesAHelperThatEndedByItself(t *testing.T) {
	t.Parallel()
	lock := newCatLock(t)
	require.NoError(t, lock.Acquire())
	lost := lock.helper
	require.NoError(t, lost.cmd.Process.Kill())
	requireExited(t, lost)

	require.NoError(t, lock.Acquire())
	require.NotNil(t, lock.helper)
	assert.NotSame(t, lost, lock.helper, "a dead helper holds no lock")
	assert.True(t, lock.lossReported)

	// The release of a helper that is already gone is no failure.
	require.NoError(t, lock.helper.cmd.Process.Kill())
	requireExited(t, lock.helper)
	assert.NoError(t, lock.Release())
}

func TestHelperLock_ReportsAMissingProgram(t *testing.T) {
	t.Parallel()
	lock := &helperLock{name: "leapmux-no-such-program"}
	require.ErrorIs(t, lock.Acquire(), exec.ErrNotFound)
	assert.Nil(t, lock.helper)
	assert.NoError(t, lock.Release())
}

const lockHolderEnv = "LEAPMUX_WAKELOCK_TEST_HOLDER"

// TestLockHolderProcess is no test. It is the process that startLockHolder runs.
func TestLockHolderProcess(t *testing.T) {
	if os.Getenv(lockHolderEnv) == "" {
		t.Skip("this case runs only as a child process")
	}
	lock := newPlatformWakeLock("LeapMux test of a killed process").(*helperLock)
	require.NoError(t, lock.Acquire())
	fmt.Printf("helper=%d\n", lock.helper.cmd.Process.Pid)
	// The parent kills this process. The end of the input only ends it when the
	// parent is gone.
	_, _ = os.Stdin.Read(make([]byte, 1))
	os.Exit(0)
}

// startLockHolder runs a process that holds the platform lock. It returns the
// process and the PID of its helper.
func startLockHolder(t *testing.T) (*exec.Cmd, int) {
	t.Helper()
	holder := exec.Command(os.Args[0], "-test.run=^TestLockHolderProcess$")
	holder.Env = append(os.Environ(), lockHolderEnv+"=1")
	holder.Stderr = os.Stderr
	_, err := holder.StdinPipe()
	require.NoError(t, err)
	output, err := holder.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, holder.Start())
	t.Cleanup(func() {
		_ = holder.Process.Kill()
		_ = holder.Wait()
	})
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		if value, found := strings.CutPrefix(lines.Text(), "helper="); found {
			pid, err := strconv.Atoi(value)
			require.NoError(t, err)
			return holder, pid
		}
	}
	t.Fatalf("the holder reported no helper: %v", lines.Err())
	return nil, 0
}
