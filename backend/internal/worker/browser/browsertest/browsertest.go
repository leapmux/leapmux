// Package browsertest finds the real browser that the integration tests of
// the browser package run against.
package browsertest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/browser"
)

const (
	// ExecutableVariable specifies the browser executable. CI sets it to
	// the Chrome for Testing that it installed.
	ExecutableVariable = "LEAPMUX_TEST_BROWSER_EXECUTABLE"
	// RequireVariable, set to 1, makes a test that finds no browser install
	// the pinned one instead of skipping.
	RequireVariable = "LEAPMUX_TEST_REQUIRE_BROWSER"
)

var (
	installOnce sync.Once
	installed   string
	installErr  error
)

// Executable returns the browser for an integration test:
//   - the path in LEAPMUX_TEST_BROWSER_EXECUTABLE, when it is set
//   - otherwise, with LEAPMUX_TEST_REQUIRE_BROWSER=1, the pinned Chrome for
//     Testing, which it installs once into <user cache>/leapmux/test-browser/
//     and reuses across runs and worktrees
//   - otherwise it skips the test
//
// It calls browser.Install on every run, which writes the version's
// last-used under the install's lock before it prunes or returns, so a
// concurrent run of another pin never loses its browser, and a version unused
// for 7 days is removed.
func Executable(t testing.TB) string {
	t.Helper()
	if testing.Short() && os.Getenv(RequireVariable) != "1" {
		t.Skip("skipping real-browser integration test in -short mode")
	}
	if path := os.Getenv(ExecutableVariable); path != "" {
		return path
	}
	if os.Getenv(RequireVariable) != "1" {
		t.Skipf("no browser: set %s to a browser executable, or %s=1 to install the pinned Chrome for Testing", ExecutableVariable, RequireVariable)
	}
	installOnce.Do(func() {
		cache, err := os.UserCacheDir()
		if err != nil {
			installErr = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		exe, err := browser.Install(ctx, browser.InstallOptions{Dir: filepath.Join(cache, "leapmux", "test-browser"), Prune: browser.PruneStale})
		installed, installErr = exe.Path, err
	})
	if installErr != nil {
		t.Fatalf("install the pinned Chrome for Testing: %v", installErr)
	}
	return installed
}
