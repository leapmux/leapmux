package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realShellWindow limits each wait of these tests on a real shell process: its
// start, its profile, its output, and its exit. The process runs on the host,
// so a loaded host slows it, and the ten seconds of testutil.DeadlineContext
// and testutil.RequireEventually are too short for it: an Elvish start failed
// at ten seconds under a load average of 45. The window is the generous
// deadline that CONTRIBUTING.md asks of an unasserted wait. A wait on the mock clock
// keeps testutil.DeadlineContext, which guards a wait that the test itself
// ends.
const realShellWindow = 30 * time.Second

// realShellContext is the context of a wait on a real shell process.
func realShellContext(t *testing.T) context.Context {
	t.Helper()
	return shellTestContext(t, realShellWindow)
}

// realShellStartContext allows one initial-command wait for readiness and
// another for acknowledgement. The extra time covers process start and exit.
func realShellStartContext(t *testing.T) context.Context {
	t.Helper()
	return shellTestContext(t, 2*initialCommandWait+15*time.Second)
}

func shellTestContext(t *testing.T, timeout time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(cancel)
	return ctx
}

// requireShellEventually is require.Eventually over realShellWindow.
func requireShellEventually(t *testing.T, condition func() bool, msgAndArgs ...any) {
	t.Helper()
	require.Eventually(t, condition, realShellWindow, 10*time.Millisecond, msgAndArgs...)
}

// assertShellEventually is assert.Eventually over realShellWindow.
func assertShellEventually(t *testing.T, condition func() bool, msgAndArgs ...any) bool {
	t.Helper()
	return assert.Eventually(t, condition, realShellWindow, 10*time.Millisecond, msgAndArgs...)
}
