package testutil

import "testing"

// ClearXDGBaseDirectories clears XDG_CONFIG_HOME, XDG_DATA_HOME,
// XDG_STATE_HOME, XDG_CACHE_HOME, XDG_RUNTIME_DIR, and LEAPMUX_RUNTIME_DIR for
// the test. The default paths of LeapMux follow these variables when they hold
// an absolute path, as many Linux machines and CI runners set them, so a test
// that expects the platform defaults must clear them (on Unix these sit in the
// home directory; on Windows they still fall back to APPDATA and LOCALAPPDATA
// unless those are also redirected or cleared). An empty value is what LeapMux
// reads as unset (see util/accountpaths).
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func ClearXDGBaseDirectories(t testing.TB) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("LEAPMUX_RUNTIME_DIR", "")
}
