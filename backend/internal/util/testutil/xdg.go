package testutil

import "testing"

// ClearXDGBaseDirectories clears XDG_CONFIG_HOME and XDG_DATA_HOME for the
// test. The default paths of LeapMux follow these variables when they hold an
// absolute path, as many Linux machines and CI runners set them, so a test that
// expects the defaults in the home directory must clear them. An empty value is
// what LeapMux reads as unset (see util/accountpaths).
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func ClearXDGBaseDirectories(t testing.TB) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
}
