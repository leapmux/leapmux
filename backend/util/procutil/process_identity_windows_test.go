//go:build windows

package procutil

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// Windows refuses to terminate a process that already ended while a handle keeps
// it. That is no failure of a stop.
func TestKillFoundEndingProcessRecognizesTheRefusalOfWindows(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(testutil.WallClockContext(t), os.Args[0], "-test.run=^TestHelperProcessOwnerExitsBeforeIdentity$")
	cmd.Env = append(os.Environ(), "LEAPMUX_TEST_OWNER_EXIT_CODE=0")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Wait() })
	// Wait on the handle and not with cmd.Wait, which makes Kill return os.ErrProcessDone.
	require.NoError(t, cmd.Process.WithHandle(func(handle uintptr) {
		event, err := windows.WaitForSingleObject(windows.Handle(handle), 30_000)
		assert.NoError(t, err)
		assert.EqualValues(t, windows.WAIT_OBJECT_0, event)
	}))

	err := cmd.Process.Kill()
	require.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	assert.True(t, killFoundEndingProcess(err))
}

func TestKillFoundEndingProcessKeepsOtherFailures(t *testing.T) {
	t.Parallel()
	for name, err := range map[string]error{
		"no error":                       nil,
		"no right to open the process":   os.NewSyscallError("OpenProcess", windows.ERROR_ACCESS_DENIED),
		"no right to end the process":    os.NewSyscallError("DuplicateHandle", windows.ERROR_ACCESS_DENIED),
		"another failure of the request": os.NewSyscallError("TerminateProcess", windows.ERROR_INVALID_HANDLE),
		"an error without its call":      windows.ERROR_ACCESS_DENIED,
	} {
		assert.False(t, killFoundEndingProcess(err), name)
	}
}
