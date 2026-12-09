// Package controltest holds test helpers for the control CLI.
package controltest

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// IsolateLocalDataRoot gives the test a new home directory, without the XDG
// base directories (see locallistentest.SandboxHome), and clears the
// variables that isolate or redirect the control CLI or move the data
// directory of a mode, so that local Hub discovery probes only that home and
// the CLI keeps its credentials there. The home directory is short (see
// locallistentest.SandboxHome), so that a socket path in it stays within the
// limit of macOS. It returns the data root that discovery probes, without
// creating it.
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func IsolateLocalDataRoot(t *testing.T) string {
	t.Helper()
	home := locallistentest.SandboxHome(t)
	for _, name := range []string{
		"LEAPMUX_CONTROL_CONFIG_DIR",
		"LEAPMUX_CONTROL_STATE_DIR",
		"LEAPMUX_HUB",
		"LEAPMUX_CONTROL_SOCK",
		"LEAPMUX_HUB_DATA_DIR",
		"LEAPMUX_WORKER_DATA_DIR",
	} {
		// t.Setenv restores the variable after the test. The variable must be
		// unset, not empty: an empty data directory variable overrides the
		// config file and selects the default.
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
	return accountpaths.DataRootIn(os.Getenv, home)
}

// ListenLocalHubSocket creates hubDir and the Hub's runtime socket directory,
// and listens on the Hub socket until the test ends. The listener accepts each
// connection and closes it, so that a probe of the socket finds a live Hub.
func ListenLocalHubSocket(t testing.TB, hubDir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(hubDir, 0o700))
	sockPath := locallisten.DefaultHubSocketPath(hubDir)
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(sockPath)))
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
}
