package gitutil

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDirectoryRemovalWatchSharesQueue(t *testing.T) {
	// This test inspects the process-wide queue without parallel guards.
	stable, err := OpenDirectoryGuard(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = stable.Close() })
	queue := directoryRemovals.queue

	// Queue more removals than fit in a single read. Checking an unrelated
	// directory first must preserve every pending removal.
	var removed []*DirectoryGuard
	for range 20 {
		dir := t.TempDir()
		guard, err := OpenDirectoryGuard(dir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = guard.Close() })
		require.Equal(t, queue, directoryRemovals.queue)
		require.NoError(t, os.Remove(dir))
		require.NoError(t, os.Mkdir(dir, 0700))
		removed = append(removed, guard)
	}
	require.NoError(t, stable.Verify())
	for _, guard := range removed {
		require.Error(t, guard.Verify())
		require.NoError(t, guard.Close())
	}
	require.NoError(t, stable.Verify())
	require.NoError(t, stable.Close())
	require.Empty(t, directoryRemovals.watches)
}
