package lifecycle

import (
	"os"
	"runtime"
	"time"

	"github.com/leapmux/leapmux/internal/util/filelock"
)

// probeExclusiveLock reports whether an exclusive lock on path is held by
// any process, creating nothing. An absent file is a free lock reported
// with no error.
//
// Probing with a shared lock keeps concurrent probes from reporting each
// other as an active holder and lets tryLockExclusive distinguish a
// transient probe from a real exclusive owner.
func probeExclusiveLock(path string) (bool, error) {
	f, err := filelock.OpenExisting(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		// An open failure leaves liveness unknown. Preserve it so callers
		// cannot mistake failure for a released lock.
		return false, err
	}
	defer func() { _ = f.Close() }()
	held, err := filelock.TryLockShared(f)
	if err != nil {
		return false, err
	}
	if held {
		// No exclusive holder owns the file; release the probe lock.
		if unlockErr := filelock.Unlock(f); unlockErr != nil {
			return false, unlockErr
		}
		return false, nil
	}
	return true, nil
}

// tryLockExclusive takes an exclusive lock on file without blocking on
// another exclusive owner, while riding out transient shared locks taken
// by probeExclusiveLock.
//
// When TryLock reports contention, a non-blocking TryLockShared separates
// the two causes: another exclusive owner blocks TryLockShared too and
// returns (false, nil) immediately, whereas a succeeding TryLockShared
// proves only transient shared probes held the file.
func tryLockExclusive(file *os.File) (bool, error) {
	return tryLockExclusiveWith(file, nil)
}

func tryLockExclusiveWith(file *os.File, onProbeRetry func()) (bool, error) {
	const (
		maxWait    = 2 * time.Second
		spinTries  = 4
		retryPause = time.Millisecond
	)
	deadline := time.Now().Add(maxWait)
	for attempt := 0; ; attempt++ {
		held, err := filelock.TryLock(file)
		if err != nil || held {
			return held, err
		}
		shared, err := filelock.TryLockShared(file)
		if err != nil {
			return false, err
		}
		if !shared {
			return false, nil
		}
		if unlockErr := filelock.Unlock(file); unlockErr != nil {
			return false, unlockErr
		}
		if onProbeRetry != nil {
			onProbeRetry()
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		if attempt < spinTries {
			runtime.Gosched()
		} else {
			time.Sleep(retryPause)
		}
	}
}
