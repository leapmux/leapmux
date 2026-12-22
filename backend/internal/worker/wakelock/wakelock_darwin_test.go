//go:build darwin

package wakelock

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// preventsIdleSleep reports whether macOS lists a sleep assertion of this
// caffeinate process.
func preventsIdleSleep(t *testing.T, pid int) bool {
	t.Helper()
	output, err := exec.Command("pmset", "-g", "assertions").Output()
	require.NoError(t, err)
	owner := fmt.Sprintf("pid %d(caffeinate)", pid)
	for line := range strings.Lines(string(output)) {
		if strings.Contains(line, owner) && strings.Contains(line, "PreventUserIdleSystemSleep") {
			return true
		}
	}
	return false
}

func TestPlatformWakeLock_PreventsTheIdleSleepOfMacOS(t *testing.T) {
	t.Parallel()
	lock := newPlatformWakeLock("LeapMux test").(*helperLock)
	t.Cleanup(func() { _ = lock.Release() })
	require.NoError(t, lock.Acquire())
	pid := lock.helper.cmd.Process.Pid
	testutil.RequireEventually(t, func() bool { return preventsIdleSleep(t, pid) }, "caffeinate holds the assertion")

	require.NoError(t, lock.Release())
	testutil.RequireEventually(t, func() bool { return !preventsIdleSleep(t, pid) }, "the release drops the assertion")
}

func TestPlatformWakeLock_EndsWithAKilledProcess(t *testing.T) {
	t.Parallel()
	holder, pid := startLockHolder(t)
	testutil.RequireEventually(t, func() bool { return preventsIdleSleep(t, pid) }, "the holder keeps the computer awake")

	require.NoError(t, holder.Process.Kill())
	testutil.RequireEventually(t, func() bool { return !preventsIdleSleep(t, pid) }, "a killed process keeps nothing awake")
}
