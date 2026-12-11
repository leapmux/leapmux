package lifecycle

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/filelock"
)

// Hammering ProbeLockAt concurrently must never make AcquireDirectory fail with
// ErrDirectoryInUse when no real owner holds the directory.
func TestAcquireDirectorySurvivesConcurrentProbes(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "data")
	owner := NewDirectoryOwner(RoleHub, root)

	// Seed the directory and data lock file so probes open it immediately.
	initial, err := AcquireDirectory(owner, RoleHub, root)
	require.NoError(t, err)
	dataLockPath := initial.paths.DataLock
	require.NoError(t, initial.Close())

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = ProbeLockAt(dataLockPath)
				}
			}
		}()
	}
	defer func() {
		close(stop)
		wg.Wait()
	}()

	for i := range 200 {
		lease, err := AcquireDirectory(owner, RoleHub, root)
		require.NoErrorf(t, err, "iteration %d: concurrent ProbeLockAt must not block AcquireDirectory", i)
		require.NoError(t, lease.Close())
	}
}

// Concurrent probes take shared locks, so one probe cannot make another
// report a stopped instance as holding an exclusive lock.
func TestProbeExclusiveLockIgnoresConcurrentSharedProbe(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "runtime.lock")

	probe, err := filelock.Open(path, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = probe.Close() })
	held, err := filelock.TryLockShared(probe)
	require.NoError(t, err)
	require.True(t, held)
	t.Cleanup(func() { _ = filelock.Unlock(probe) })

	exclusiveHeld, err := probeExclusiveLock(path)
	require.NoError(t, err)
	assert.False(t, exclusiveHeld, "a shared probe lock must not look like an exclusive holder")
}

// tryLockExclusive waits out a transient shared probe and takes the exclusive
// lock as soon as the probe releases it.
func TestTryLockExclusiveRidesOutTransientSharedProbe(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "runtime.lock")

	probe, err := filelock.Open(path, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = probe.Close() })
	held, err := filelock.TryLockShared(probe)
	require.NoError(t, err)
	require.True(t, held)

	acquirer, err := filelock.Open(path, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = acquirer.Close() })

	type result struct {
		held bool
		err  error
	}
	retrying := make(chan struct{})
	var notifyOnce sync.Once
	done := make(chan result, 1)
	go func() {
		ok, lockErr := tryLockExclusiveWith(acquirer, func() {
			notifyOnce.Do(func() { close(retrying) })
		})
		done <- result{held: ok, err: lockErr}
	}()

	// Wait until tryLockExclusive observes the shared lock and retries, then release the probe.
	<-retrying
	require.NoError(t, filelock.Unlock(probe))

	got := <-done
	require.NoError(t, got.err)
	assert.True(t, got.held, "tryLockExclusive must acquire once the shared probe releases")

	// Confirm the exclusive lock is actually held.
	exclusiveHeld, err := probeExclusiveLock(path)
	require.NoError(t, err)
	assert.True(t, exclusiveHeld)
	require.NoError(t, filelock.Unlock(acquirer))
}

// tryLockExclusive returns (false, nil) immediately when a real exclusive
// owner holds the file rather than waiting for the shared-probe retry window.
func TestTryLockExclusiveReturnsImmediatelyOnExclusiveHolder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "runtime.lock")

	owner, err := filelock.Open(path, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = owner.Close() })
	held, err := filelock.TryLock(owner)
	require.NoError(t, err)
	require.True(t, held)
	t.Cleanup(func() { _ = filelock.Unlock(owner) })

	acquirer, err := filelock.Open(path, false)
	require.NoError(t, err)
	t.Cleanup(func() { _ = acquirer.Close() })

	retries := 0
	got, err := tryLockExclusiveWith(acquirer, func() { retries++ })
	require.NoError(t, err)
	assert.False(t, got, "a real exclusive holder must be reported as held")
	assert.Zero(t, retries, "exclusive contention must return without entering the shared-probe retry loop")
}
