// Package locallistentest supplies test helpers for packages that exercise
// the locallisten transport. Kept in its own package so production code
// doesn't pull in testing.T dependencies.
package locallistentest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// SandboxHome redirects home-directory lookups to a fresh short temp directory
// (see testutil.ShortTempDir) for the duration of the test, so that a socket
// path under the home directory stays within the limit of the platform. Sets
// both HOME and USERPROFILE so os.UserHomeDir returns the sandbox on every
// platform, and clears the XDG base directories, so that the default paths of
// LeapMux lie in the sandbox too. Returns the sandbox path.
func SandboxHome(t *testing.T) string {
	t.Helper()
	home := filepath.Clean(testutil.ShortTempDir(t, "lm"))
	testutil.ClearXDGBaseDirectories(t)
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
		t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	} else {
		// Isolate runtime sockets and ephemeral files inside the short sandbox
		// so tests never touch /tmp/leapmux-<uid> or the developer's live
		// $XDG_RUNTIME_DIR, and cleanup removes everything automatically.
		t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "r"))
	}
	return home
}

var counter atomic.Uint64

// UniqueListenURL returns a per-test local-listen URL that won't collide
// with concurrent tests in the same process.
//
// On Unix it returns unix:<short-temp-dir>/s.sock. On Windows it returns
// npipe:<prefix>-<pid>-<nanos>-<counter>; named pipe names have no length
// constraint, so the caller-supplied prefix is preserved to make failures
// easier to attribute.
func UniqueListenURL(t testing.TB, prefix string) string {
	t.Helper()
	n := counter.Add(1)
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("npipe:%s-%d-%d-%d", prefix, os.Getpid(), time.Now().UnixNano(), n)
	}
	return "unix:" + filepath.Join(testutil.ShortTempDir(t, "lm"), "s.sock")
}
