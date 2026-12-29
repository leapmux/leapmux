package gitutil

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestDirectoryEventInterrupted(t *testing.T) {
	t.Parallel()
	for _, result := range []error{nil, unix.EBADF} {
		calls := 0
		count, err := directoryEventCall(func() (int, error) {
			calls++
			require.LessOrEqual(t, calls, 2, "only an interrupted call may repeat")
			if calls == 1 {
				return -1, unix.EINTR
			}
			if result != nil {
				return -1, result
			}
			return 1, nil
		})
		require.Equal(t, 2, calls)
		require.ErrorIs(t, err, result)
		if result == nil {
			require.Equal(t, 1, count)
		}
	}
}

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
