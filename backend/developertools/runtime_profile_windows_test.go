package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsRuntimeProfileUsesTheStandardConsoleLocation(t *testing.T) {
	h, account := newTestHost(t)
	account.ProgramFiles = filepath.Join(account.Home, "Program Files")
	account.Documents = filepath.Join(account.Home, "Redirected Personal")
	require.NoError(t, os.Mkdir(account.Documents, 0o700))
	standard := filepath.Join(account.ProgramFiles, "PowerShell", "7", "pwsh.exe")
	preview := filepath.Join(account.ProgramFiles, "PowerShell", "7-preview", "pwsh.exe")
	custom := filepath.Join(account.Home, "custom tools", "pwsh.exe")
	for _, exe := range []string{standard, preview, custom} {
		require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0o700))
		testutil.WriteExecutable(t, exe, "console fixture")
	}

	require.False(t, systemSourceTrusted(standard), "the disposable installation is in the account's home")
	want := filepath.Join(account.Documents, "PowerShell", "profile.ps1")
	for _, exe := range []string{standard, preview} {
		profile := resolveShellProfile(account, h.config.Getenv, exe, exe)
		h.discoverRuntimeProfile(t.Context(), account, &profile)
		require.Equal(t, pb.SetupShell_SETUP_SHELL_POWERSHELL, profile.installation.Shell)
		assert.True(t, profile.installation.ProfileResolved)
		assert.Equal(t, want, profile.installation.InteractiveProfile)
	}
	profile := resolveShellProfile(account, h.config.Getenv, custom, custom)
	h.discoverRuntimeProfile(t.Context(), account, &profile)
	assert.False(t, profile.installation.ProfileResolved)
	assert.Empty(t, profile.installation.InteractiveProfile)

	// A usable runtime result has priority over the standard path.
	probeResult := filepath.Join(account.Documents, "Explicit Console Profile.ps1")
	h.probeProfile = func(context.Context, Account, *shelldiscoveryProfileProbe) string {
		return probeResult
	}
	profile = resolveShellProfile(account, h.config.Getenv, standard, standard)
	h.discoverRuntimeProfile(t.Context(), account, &profile)
	assert.True(t, profile.installation.ProfileResolved)
	assert.Equal(t, probeResult, profile.installation.InteractiveProfile)

	// The runtime's default Known Folder query verifies that it exists.
	probeResult = ""
	account.Documents = filepath.Join(account.Home, "Missing Documents")
	profile = resolveShellProfile(account, h.config.Getenv, standard, standard)
	h.discoverRuntimeProfile(t.Context(), account, &profile)
	assert.False(t, profile.installation.ProfileResolved)
}

func TestStandardWindowsPowerShellProfileDirectories(t *testing.T) {
	const programFiles = `D:\Program Files`
	const systemDirectory = `E:\Windows\System32`
	for _, test := range []struct {
		executable string
		want       string
	}{
		{`D:\Program Files\PowerShell\7\pwsh.exe`, "PowerShell"},
		{`d:\program files\POWERSHELL\7-PREVIEW\pwsh.EXE`, "PowerShell"},
		{`E:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "WindowsPowerShell"},
		{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, ""},
		{`D:\Program Files\WindowsApps\Microsoft.PowerShell\pwsh.exe`, ""},
		{`D:\Program Files\Custom\pwsh.exe`, ""},
		{`pwsh.exe`, ""},
	} {
		assert.Equal(t, test.want, standardPowerShellProfileDirectory(test.executable, programFiles, systemDirectory), test.executable)
	}
}
