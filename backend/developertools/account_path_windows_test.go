package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandLookupUsesAccountExtensionOrder(t *testing.T) {
	t.Setenv("PATHEXT", ".EXE;.CMD")
	h, account := newTestHost(t)
	dir := commandDirectories(account, h.config.Getenv, nil)[0].path
	require.NoError(t, os.MkdirAll(dir, 0o700))
	executable := filepath.Join(dir, "leapmux.exe")
	command := filepath.Join(dir, "leapmux.cmd")
	testutil.WriteExecutable(t, command, "batch command")
	testutil.WriteExecutable(t, executable, "native command")
	testutil.WriteExecutable(t, filepath.Join(dir, "lmx.cmd"), "batch alias")
	shell := filepath.Join(account.Home, "elvish.exe")
	testutil.WriteExecutable(t, shell, "shell")
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{shell}} }
	h.config.CommandSource = executable
	h.config.Getenv = func(key string) string {
		return map[string]string{"PATH": dir, "PATHEXT": ".CMD;.EXE"}[key]
	}
	scan, err := h.newInventory(t.Context(), account, nil)
	require.NoError(t, err)
	assert.Equal(t, command, scan.reply.Resources[0].ResolvedPath)
	assert.Equal(t, pb.SetupState_SETUP_STATE_SHADOWED, scan.reply.Resources[1].State)
	assert.False(t, scan.reply.Options[0].Applicable)

	alias := filepath.Join(dir, "lmx.exe")
	target, err := h.verificationTarget(t.Context(), scan, scan.profiles[0].installation.ProfileId, map[string]*pb.SetupJournalStep{
		alias: {Path: alias, StableSource: executable},
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "lmx.cmd"), target.winners["lmx"])
	assert.Contains(t, target.probeEnv(h, account, "lmx", "test"), "PATHEXT=.CMD;.EXE")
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
