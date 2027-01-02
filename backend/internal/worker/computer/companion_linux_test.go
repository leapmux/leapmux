//go:build linux

package computer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// t.Setenv refuses t.Parallel.
func TestLinuxCompanionGetsTheEnvironmentOfTheUser(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "environment")
	t.Setenv("APPIMAGE", "/opt/leapmux.AppImage")
	t.Setenv("APPDIR", "/tmp/.mount_leapmux")
	t.Setenv("PYTHONHOME", "/tmp/.mount_leapmux/usr")
	t.Setenv("LD_LIBRARY_PATH", "/tmp/.mount_leapmux/usr/lib:/opt/user/lib")
	t.Setenv("LEAPMUX_CONTROL_TAB_ID", "tab-of-the-worker")
	t.Setenv("DISPLAY", ":7")
	t.Setenv("REPORT", report)
	companion := filepath.Join(dir, "companion")
	testutil.WriteExecutable(t, companion, "#!/bin/sh\nenv > \"$REPORT\"\n")

	process, err := defaultPlatformCompanionLauncher(context.Background(), CompanionLaunchSpec{
		BinaryPath:     companion,
		SocketEndpoint: filepath.Join(dir, "unused.sock"),
	})
	require.NoError(t, err)
	require.NoError(t, process.Wait())

	content, err := os.ReadFile(report)
	require.NoError(t, err)
	environment := strings.Split(string(content), "\n")
	assert.Contains(t, environment, "DISPLAY=:7")
	assert.Contains(t, environment, "LD_LIBRARY_PATH=/opt/user/lib")
	for _, entry := range environment {
		assert.NotContains(t, entry, ".mount_leapmux")
		assert.False(t, strings.HasPrefix(entry, "LEAPMUX_CONTROL_"), entry)
	}
}
