//go:build windows

package shellenv

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestPrepareProbeCommandCmdExeSetsRawCmdLine(t *testing.T) {
	t.Parallel()

	probeArgs, err := (envprobe.Request{Variables: []string{"SSH_AUTH_SOCK"}}).Arguments()
	require.NoError(t, err)

	shellPath := `C:\Windows\System32\cmd.exe`
	executable := `C:\Program Files (x86)\A&B\leapmux.exe`

	cmd, cleanup, ok := prepareProbeCommand(t.Context(), shellPath, true, executable, probeArgs)
	require.True(t, ok)
	assert.Nil(t, cleanup)
	require.NotNil(t, cmd.SysProcAttr)

	wantCmdLine, ok := buildCmdExeCommandLine(shellPath, true, executable, probeArgs)
	require.True(t, ok)
	assert.Equal(t, wantCmdLine, cmd.SysProcAttr.CmdLine)
	assert.NotContains(t, cmd.SysProcAttr.CmdLine, `\"`)
	assert.Equal(t, []string{shellPath}, cmd.Args)

	// HideConsoleWindow must preserve SysProcAttr.CmdLine.
	procutil.HideConsoleWindow(cmd)
	assert.Equal(t, wantCmdLine, cmd.SysProcAttr.CmdLine)
	assert.True(t, cmd.SysProcAttr.HideWindow)
}

func TestProbeExecutesThroughWindowsCmdExe(t *testing.T) {
	t.Parallel()

	shell := os.Getenv("COMSPEC")
	if shell == "" {
		shell = "cmd.exe"
	}

	for _, loginShell := range []bool{true, false} {
		name := "non-login"
		if loginShell {
			name = "login"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			snap, ok := Probe(t.Context(), Options{
				Shell:      shell,
				LoginShell: loginShell,
				Variables:  []string{"LEAPMUX_CMD_PROBE_TEST"},
				Env:        append(os.Environ(), "LEAPMUX_CMD_PROBE_TEST=cmd-ok"),
			})
			require.True(t, ok)
			assert.Equal(t, "cmd-ok", snap.Values["LEAPMUX_CMD_PROBE_TEST"])
		})
	}
}

func TestProbeWindowsPathRefreshAndExplicitEnv(t *testing.T) {
	powershell, err := exec.LookPath("powershell")
	require.NoError(t, err)

	oldDir, newDir := t.TempDir(), t.TempDir()
	t.Setenv("PATH", strings.Join([]string{oldDir, os.Getenv("PATH")}, ";"))
	saved := []string{oldDir}
	restore := shellwrap.OverrideWindowsPathReaderForTest(func() ([]string, error) { return saved, nil })
	t.Cleanup(restore)

	saved = []string{newDir}
	refreshed, ok := Probe(t.Context(), Options{
		Shell:     powershell,
		Variables: []string{"PATH"},
	})
	require.True(t, ok)
	assert.Contains(t, refreshed.Values["PATH"], newDir)
	assert.NotContains(t, refreshed.Values["PATH"], oldDir)

	exactEnv := envutil.PinEnv(os.Environ(), "Path="+oldDir)
	pinned, ok := Probe(t.Context(), Options{
		Shell:     "powershell",
		Env:       exactEnv,
		Variables: []string{"PATH"},
	})
	require.True(t, ok)
	assert.Equal(t, oldDir, pinned.Values["PATH"])
}
