// Package controltest holds test helpers for the control CLI.
package controltest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// IsolateLocalDataRoot gives the test a new home directory, and clears the
// variables that isolate or redirect the control CLI, so that local Hub
// discovery probes only that home and the CLI keeps its credentials there. On
// Unix the home sits in /tmp, so that a socket path in it stays under the
// 104-byte limit of macOS, which a temporary directory under /var/folders can
// exceed. It returns the data root that discovery probes, without creating it.
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func IsolateLocalDataRoot(t testing.TB, pattern string) string {
	t.Helper()
	parent := "/tmp"
	if runtime.GOOS == "windows" {
		parent = ""
	}
	home, err := os.MkdirTemp(parent, pattern)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("LEAPMUX_HUB", "")
	return filepath.Join(home, ".local", "share", "leapmux")
}
