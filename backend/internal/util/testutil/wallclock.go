package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// wallClockWindow limits a wait on real work: a process start, a shell run,
// a network round trip, a database transaction or a file system operation. A
// loaded CI runner can slow such work far past its usual duration, so the
// window is generous, and a passing test does not depend on its length.
const wallClockWindow = 30 * time.Second

// WallClockContext returns the context of a wait on real work. The context
// ends wallClockWindow after the call, or when the test ends. A wait that
// ends on a trap or a gate that the test releases takes DeadlineContext
// instead, whose shorter window is a deadlock guard. A caller that must end
// the wait earlier derives a context with its own cancel function.
func WallClockContext(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wallClockWindow)
	t.Cleanup(cancel)
	return ctx
}

// RequireEventuallyWallClock is RequireEventually for a condition that real work
// must meet, such as the end of a Git command. It has the window of
// WallClockContext.
func RequireEventuallyWallClock(t testing.TB, condition func() bool, msgAndArgs ...any) {
	t.Helper()
	require.Eventually(t, condition, wallClockWindow, 10*time.Millisecond, msgAndArgs...)
}
