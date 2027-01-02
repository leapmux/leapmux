//go:build windows

package computer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestCompanionOpensNoConsoleWindow(t *testing.T) {
	t.Parallel()
	process, err := startOSCompanionCommand("cmd.exe", []string{"/c", "exit"}, nil)
	require.NoError(t, err)
	require.NoError(t, await(t, inBackground(process.Wait)))
	require.NotNil(t, process.cmd.SysProcAttr)
	assert.True(t, process.cmd.SysProcAttr.HideWindow)
	assert.NotZero(t, process.cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW)
}

func TestWindowsAvailabilityBeforeLaunch(t *testing.T) {
	t.Parallel()

	var sessionID uint32
	require.NoError(t, windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID))
	reason := hostAvailabilityBase().GetPhysicalUnavailableReason()
	if sessionID != 0 {
		assert.Empty(t, reason)
		return
	}
	assert.Contains(t, reason, "Session 0")
	assert.Contains(t, reason, "LeapMux Desktop")
	assert.Contains(t, reason, "leapmux daemon worker run")
	_, err := defaultPlatformCompanionLauncher(t.Context(), CompanionLaunchSpec{})
	require.Error(t, err)
	assert.Equal(t, reason, err.Error())
}
