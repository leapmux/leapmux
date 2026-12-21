//go:build native_lifecycle_fixture

package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestNativeLifecycleReadinessFixture(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(testutil.WallClockContext(t))
	defer stop()
	root := t.TempDir()
	gate := filepath.Join(root, "native-lifecycle-readiness")
	require.NoError(t, waitForNativeLifecycleFixture(ctx, root, "replacement"))
	require.NoError(t, os.WriteFile(gate, []byte("replacement"), 0o600))
	require.NoError(t, waitForNativeLifecycleFixture(ctx, root, ""))
	require.NoError(t, waitForNativeLifecycleFixture(ctx, root, "different"))
	require.NoFileExists(t, gate+".entered")
	done := make(chan error, 1)
	go func() { done <- waitForNativeLifecycleFixture(ctx, root, "replacement") }()
	require.Eventually(t, func() bool {
		actual, err := os.ReadFile(gate + ".entered")
		return err == nil && string(actual) == strconv.Itoa(os.Getpid())
	}, 5*time.Second, 10*time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("fixture returned before cancellation: %v", err)
	default:
	}
	stop()
	require.ErrorIs(t, <-done, context.Canceled)
}
