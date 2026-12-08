// Package lifecycletest holds test helpers for packages that start a
// lifecycle runtime. It does not import lifecycle, so that the tests inside
// lifecycle can use it too.
package lifecycletest

import (
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// RuntimeDirEnv is the variable that moves the runtime directory of
// lifecycle, where the control sockets of the local instances lie.
// TestIsolateRuntimeDirMovesTheRuntimeDirectory in lifecycle fails when
// lifecycle reads another variable.
const RuntimeDirEnv = "LEAPMUX_RUNTIME_DIR"

// IsolateRuntimeDir moves the runtime directory of lifecycle to a new private
// directory for the test, and returns that directory. A runtime that the test
// starts then never meets the runtime directory of the account or of another
// test. The directory is short (see testutil.ShortTempDir), so that a socket
// path in it stays within the limit of the platform.
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func IsolateRuntimeDir(t testing.TB) string {
	t.Helper()
	dir := testutil.ShortTempDir(t, "lmrt-")
	t.Setenv(RuntimeDirEnv, dir)
	return dir
}
