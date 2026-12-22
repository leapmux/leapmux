//go:build linux

package wakelock

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// useFakeSystemdInhibit puts a stand-in for systemd-inhibit first on the PATH.
// It runs its command and waits for it, as systemd-inhibit does while it holds
// the lock. It writes its arguments to the first returned file before the
// command starts, and creates the second one when the command ended, which is
// when the real program drops the lock.
func useFakeSystemdInhibit(t *testing.T) (started, ended string) {
	t.Helper()
	dir := t.TempDir()
	started, ended = filepath.Join(dir, "started"), filepath.Join(dir, "ended")
	testutil.WriteExecutable(t, filepath.Join(dir, "systemd-inhibit"), `#!/bin/sh
printf '%s\n' "$@" > '`+started+`.tmp'
mv '`+started+`.tmp' '`+started+`'
while [ "${1#--}" != "$1" ]; do shift; done
"$@"
: > '`+ended+`'
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return started, ended
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestPlatformWakeLock_KeepsSystemdInhibitRunning(t *testing.T) {
	started, _ := useFakeSystemdInhibit(t)
	lock := newPlatformWakeLock("LeapMux test").(*helperLock)
	t.Cleanup(func() { _ = lock.Release() })
	require.NoError(t, lock.Acquire())
	helper := lock.helper
	testutil.RequireEventually(t, func() bool { return fileExists(started) }, "systemd-inhibit started")

	arguments, err := os.ReadFile(started)
	require.NoError(t, err)
	assert.Equal(t, []string{"--what=idle", "--who=leapmux", "--why=LeapMux test", "--mode=block", "cat"},
		strings.Split(strings.TrimSpace(string(arguments)), "\n"))

	// The lock lives as long as this process. A command that reads from
	// /dev/null ends within milliseconds. A slow computer can only hide such an
	// end here, and never report a false one.
	select {
	case <-helper.exited:
		t.Fatalf("systemd-inhibit ended by itself, so the computer can sleep: %v", helper.waitErr)
	case <-time.After(500 * time.Millisecond):
	}

	require.NoError(t, lock.Release())
	requireExited(t, helper)
}

func TestPlatformWakeLock_EndsWithAKilledProcess(t *testing.T) {
	started, ended := useFakeSystemdInhibit(t)
	holder, _ := startLockHolder(t)
	testutil.RequireEventually(t, func() bool { return fileExists(started) }, "systemd-inhibit started")
	require.False(t, fileExists(ended))

	require.NoError(t, holder.Process.Kill())
	testutil.RequireEventually(t, func() bool { return fileExists(ended) }, "a killed process keeps nothing awake")
}
