package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type captureSlogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureSlogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureSlogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Clone())
	h.mu.Unlock()
	return nil
}

func (h *captureSlogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureSlogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureSlogHandler) hasLevel(level slog.Level) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.records {
		if r.Level == level {
			return true
		}
	}
	return false
}

func TestSaveConfigAtomicAndPrivateDirPerms(t *testing.T) {
	setTestHome(t)

	cfg := &DesktopConfig{
		Mode:                       "distributed",
		HubURL:                     "https://hub.example.test",
		SshInteractiveAuthMode:     SshInteractiveAuthModeDisabled,
		SshKeyIdleTimeout:          SshKeyIdleTimeout1h,
		SshKeyMaxLifetime:          SshKeyMaxLifetime8h,
		SshLockOnSleepOrScreenLock: true,
	}
	require.NoError(t, SaveConfig(cfg))

	p, err := configPath()
	require.NoError(t, err)
	dir := filepath.Dir(p)

	if runtime.GOOS != "windows" {
		dirInfo, statErr := os.Stat(dir)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm(),
			"desktop config parent directory must be created with private 0700 permissions")

		fileInfo, fStatErr := os.Stat(p)
		require.NoError(t, fStatErr)
		assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm(),
			"desktop.json must be written with 0600 permissions")
	}

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.False(t, strings.Contains(entry.Name(), ".tmp"),
			"atomic SaveConfig must leave zero temporary files behind: found %q", entry.Name())
	}

	loaded, err := LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, *cfg, *loaded)

	// App.updateConfig skips rewriting desktop.json when comparable value fields match.
	app := &App{config: loaded}
	statBefore, err := os.Stat(p)
	require.NoError(t, err)
	require.NoError(t, app.updateConfig(func(c *DesktopConfig) {
		c.SshInteractiveAuthMode = SshInteractiveAuthModeDisabled
		c.SshKeyIdleTimeout = SshKeyIdleTimeout1h
		c.SshKeyMaxLifetime = SshKeyMaxLifetime8h
		c.SshLockOnSleepOrScreenLock = true
	}))
	statAfter, err := os.Stat(p)
	require.NoError(t, err)
	assert.True(t, statBefore.ModTime().Equal(statAfter.ModTime()),
		"no-op updateConfig must skip rewriting desktop.json")
}

func TestLoadConfigLogsWarningOnCorruptJSON(t *testing.T) {
	setTestHome(t)

	p, err := configPath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte("{not valid json"), 0o600))

	capture := &captureSlogHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })

	cfg, err := LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, DesktopConfig{}, *cfg)
	assert.True(t, capture.hasLevel(slog.LevelWarn),
		"LoadConfig must emit a slog.Warn record when desktop.json cannot be parsed")
}

func TestDesktopConfigAndStateFollowSeparateXDGRoots(t *testing.T) {
	home := setTestHome(t)
	xdgConfig := filepath.Join(t.TempDir(), "xdg-config")
	xdgState := filepath.Join(t.TempDir(), "xdg-state")
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)
	t.Setenv("XDG_STATE_HOME", xdgState)

	cfgPath, err := configPath()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(xdgConfig, "leapmux", "desktop", "desktop.json"), cfgPath)

	stateDir, err := desktopStateDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(xdgState, "leapmux", "desktop"), stateDir)
	assert.Equal(t, filepath.Join(xdgState, "leapmux", "desktop", "sessions"), sessionsDir())
	assert.Equal(t, filepath.Join(xdgState, "leapmux", "desktop", "ssh-keyring-index.json"), sshKeyringIndexPath())

	// A relative XDG_STATE_HOME is ignored per the XDG Base Directory spec.
	t.Setenv("XDG_STATE_HOME", "relative/state")
	fallbackStateDir, err := desktopStateDir()
	require.NoError(t, err)
	if runtime.GOOS == "windows" {
		assert.Equal(t, filepath.Join(home, "AppData", "Local", "leapmux", "state", "desktop"), fallbackStateDir)
	} else {
		assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "desktop"), fallbackStateDir)
	}
}
