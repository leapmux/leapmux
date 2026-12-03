//go:build windows

package launch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellenv"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsScanAndLaunchUseUpdatedSavedPath(t *testing.T) {
	powershell, err := exec.LookPath("powershell")
	require.NoError(t, err)
	oldDir, newDir, launcher := t.TempDir(), t.TempDir(), t.TempDir()
	const oldProvider = "leapmux-old-provider.cmd"
	const newProvider = "leapmux-new-provider.cmd"
	testutil.WriteExecutable(t, filepath.Join(oldDir, oldProvider), "@echo off\r\necho old-provider\r\n")
	testutil.WriteExecutable(t, filepath.Join(newDir, newProvider), "@echo off\r\necho new-provider\r\n")
	t.Setenv("PATH", strings.Join([]string{launcher, oldDir, os.Getenv("PATH")}, ";"))

	saved := []string{oldDir}
	var readErr error
	restore := shellwrap.OverrideWindowsPathReaderForTest(func() ([]string, error) { return saved, readErr })
	t.Cleanup(restore)
	list := []Locator{Binaries(oldProvider), Binaries(newProvider)}
	assert.Equal(t, []Resolution{Found, Missing}, ScanAvailability(t.Context(), powershell, false, list))

	saved = []string{newDir}
	assert.Equal(t, []Resolution{Missing, Found}, ScanAvailability(t.Context(), powershell, false, list))
	// Keep the Windows shell's environment and replace only the snapshot PATH.
	exactEnvironment := envutil.PinEnv(os.Environ(), "Path="+oldDir)
	snapshot, result := ShellEnv(t.Context(), shellenv.Options{
		Shell: "powershell", Env: exactEnvironment, Variables: []string{"PATH"},
	})
	require.Equal(t, ProbeYes, result)
	assert.Equal(t, oldDir, snapshot.Values["PATH"])

	readErr = errors.New("Windows environment block unavailable")
	assert.Equal(t, []Resolution{Unknown, Unknown}, ScanAvailability(t.Context(), powershell, false, list))
	spec, err := Binaries(oldProvider, newProvider).Resolve(t.Context(), powershell, false, "Test provider")
	require.NoError(t, err)
	custom := Custom(func(ctx context.Context, shell string, login bool) (shellwrap.Spec, Resolution) {
		if CheckBinary(ctx, shell, login, newProvider) == ProbeYes {
			return shellwrap.Spec{Program: newProvider}, Found
		}
		return shellwrap.Spec{}, Unknown
	})
	assert.Equal(t, []Resolution{Unknown}, ScanAvailability(t.Context(), powershell, false, []Locator{custom}))
	customSpec, err := custom.Resolve(t.Context(), powershell, false, "Custom test provider")
	require.NoError(t, err)
	assert.Equal(t, newProvider, customSpec.Program)

	cmd, _, _ := wrapTestCommand(t, t.Context(), shellwrap.WrapSpec{Shell: powershell, Launch: spec})
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	assert.Contains(t, string(output), "new-provider")
}

func TestProgramPathDoesNotStopAtAShellOnlyWindowsShim(t *testing.T) {
	for _, name := range []string{"powershell", "git-bash", "nu", "xonsh"} {
		t.Run(name, func(t *testing.T) {
			var shell string
			switch name {
			case "powershell":
				shell = requireProfileShell(t, name, name)
			case "git-bash":
				shell = requireWindowsGitBash(t)
				t.Setenv("BASH_ENV", "")
			default:
				var err error
				shell, err = exec.LookPath(name)
				if err != nil {
					t.Skipf("%s is unavailable: %v", name, err)
				}
			}

			shims, programs := t.TempDir(), t.TempDir()
			const candidate = "leapmux-probe-native-interpreter"
			testutil.WriteExecutable(t, filepath.Join(shims, candidate+".cmd"), "@echo off\r\necho batch shim\r\n")
			testutil.WriteExecutable(t, filepath.Join(shims, candidate+".ps1"), "exit 0\r\n")
			if name != "powershell" {
				testutil.WriteExecutable(t, filepath.Join(shims, candidate), "#!/bin/sh\nprintf 'shell shim\\n'\n")
			}
			executable := installWindowsProfilePeer(t, programs, candidate+".exe")
			saved := []string{shims, programs}
			restore := shellwrap.OverrideWindowsPathReaderForTest(func() ([]string, error) { return saved, nil })
			t.Cleanup(restore)
			t.Setenv("PATH", strings.Join(append(saved, os.Getenv("PATH")), ";"))
			t.Setenv("PATHEXT", ".CMD;.BAT;.EXE;.COM")

			path, result := ProgramPath(t.Context(), shell, false, candidate)
			require.Equal(t, ProbeYes, result)
			assert.True(t, strings.EqualFold(executable, filepath.Clean(path)), "expected %q, got %q", executable, path)
			require.NoError(t, os.Remove(executable))
			path, result = ProgramPath(t.Context(), shell, false, candidate)
			require.Equal(t, ProbeNo, result)
			assert.Empty(t, path)

			if name == "powershell" || name == "git-bash" {
				command, message := candidate, "shell shim"
				if name == "powershell" {
					command, message = candidate+".cmd", "batch shim"
				}
				require.Equal(t, ProbeYes, CheckBinary(t.Context(), shell, false, command))
				cmd, _, _ := wrapTestCommand(t, t.Context(), shellwrap.WrapSpec{Shell: shell, Launch: shellwrap.ShellCommands(command)})
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", output)
				assert.Contains(t, string(output), message)
			}
		})
	}
}
