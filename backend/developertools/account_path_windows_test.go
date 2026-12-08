package developertools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandLookupUsesAccountExtensionOrder(t *testing.T) {
	t.Setenv("PATHEXT", ".EXE;.CMD")
	h, account := newTestHost(t)
	dir := userCommandDir(account)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	executable := filepath.Join(dir, "leapmux.exe")
	command := filepath.Join(dir, "leapmux.cmd")
	testutil.WriteExecutable(t, command, "batch command")
	testutil.WriteExecutable(t, executable, "native command")
	testutil.WriteExecutable(t, filepath.Join(dir, "lmx.cmd"), "batch alias")

	h.cfg.CommandSource = executable
	h.cfg.Getenv = func(key string) string {
		return map[string]string{"PATH": dir, "PATHEXT": ".CMD;.EXE"}[key]
	}

	sp := h.searchPath(account)
	assert.Equal(t, command, sp.winningCommand("leapmux", sp.directories, nil))
	assert.True(t, sp.commandShadowsDestination(command, executable, "leapmux", true))
	assert.Equal(t, filepath.Join(dir, "lmx.cmd"), sp.winningCommand("lmx", sp.directories, nil))
	assert.True(t, sp.commandShadowsDestination(filepath.Join(dir, "lmx.cmd"), filepath.Join(dir, "lmx.exe"), "lmx", true))
}

func TestWindowsAccountSearchPathUsesTheEffectiveEnvironment(t *testing.T) {
	t.Setenv("PATHEXT", ".EXE;.CMD")
	configured, launcher := t.TempDir(), t.TempDir()
	result := windowsAccountSearchPath([]string{"Path=" + configured, "Pathext=.CMD;.EXE"}, []string{launcher}, "")
	assert.True(t, result.precedenceKnown)
	assert.Equal(t, []string{configured}, result.directories)
	assert.Equal(t, []string{configured, launcher}, result.discovery)
	assert.Equal(t, []string{".cmd", ".exe"}, result.extensions)
}
