//go:build windows

package shelldiscovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveShellEnv_Windows_AbsolutePath(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", `C:\Windows\System32\cmd.exe`)
	assert.Equal(t, `C:\Windows\System32\cmd.exe`, resolveShellEnv("TEST_SHELL_ENV"))
}

func TestResolveShellEnv_Windows_BareNameResolved(t *testing.T) {
	t.Setenv("TEST_SHELL_ENV", "cmd")
	result := resolveShellEnv("TEST_SHELL_ENV")
	assert.NotEmpty(t, result)
	assert.True(t, filepath.IsAbs(result), "expected absolute path, got %q", result)
	assert.True(t, strings.HasSuffix(strings.ToLower(result), `\cmd.exe`), "expected to end with \\cmd.exe, got %q", result)
}

func TestWindowsPowerShellFallbackUsesTheSystemDirectory(t *testing.T) {
	empty := t.TempDir()
	t.Chdir(empty)
	t.Setenv("PATH", empty)
	t.Setenv("LEAPMUX_DEFAULT_SHELL", "")
	t.Setenv("SHELL", "")
	system := filepath.Join(t.TempDir(), "Nonstandard Installation", "System32")
	edition := filepath.Join(system, "WindowsPowerShell", "v1.0")
	require.NoError(t, os.MkdirAll(edition, 0o700))
	shell := filepath.Join(edition, "powershell.exe")
	testutil.WriteExecutable(t, shell, "shell fixture")
	before := windowsSystemDirectory
	windowsSystemDirectory = func() (string, error) { return system, nil }
	t.Cleanup(func() { windowsSystemDirectory = before })

	inventory := Discover()
	assert.Equal(t, shell, inventory.Default)
	assert.Contains(t, inventory.Paths, shell)
	choices, preferred := TerminalChoices()
	assert.Equal(t, shell, preferred)
	require.NotEmpty(t, choices)
	assert.Equal(t, shell, choices[0])
}
