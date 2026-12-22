package wakelock

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// fakeLock records the calls of the tracker. It fails each Acquire while
// acquireErr is set.
type fakeLock struct {
	mu         sync.Mutex
	held       bool
	acquires   int
	releases   int
	acquireErr error
}

func (l *fakeLock) Acquire() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.acquires++
	if l.acquireErr != nil {
		return l.acquireErr
	}
	l.held = true
	return nil
}

func (l *fakeLock) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.releases++
	l.held = false
	return nil
}

func (l *fakeLock) isHeld() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held
}

func (l *fakeLock) acquireCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.acquires
}

func (l *fakeLock) failAcquires(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.acquireErr = err
}

func newTestTracker(t *testing.T) (*ActivityTracker, *fakeLock, *quartz.Mock) {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	lock := &fakeLock{}
	tracker := NewActivityTrackerWithLock(lock, clock)
	t.Cleanup(tracker.Close)
	return tracker, lock, clock
}

// advance moves the clock by d and runs each review on the way.
func advance(t *testing.T, clock *quartz.Mock, d time.Duration) {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	for {
		next, pending := clock.Peek()
		if !pending || next > d {
			clock.Advance(d).MustWait(ctx)
			return
		}
		clock.Advance(next).MustWait(ctx)
		d -= next
	}
}

func TestActivityTracker_ActivityHoldsTheLockForOneIdlePeriod(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	require.False(t, lock.isHeld(), "a new tracker holds nothing")

	tracker.RecordActivity()
	require.True(t, lock.isHeld())

	advance(t, clock, idleTimeout-time.Second)
	tracker.RecordActivity()
	advance(t, clock, idleTimeout-time.Second)
	assert.True(t, lock.isHeld(), "the period starts again at the last activity")

	advance(t, clock, time.Second)
	assert.False(t, lock.isHeld(), "the period ended")

	tracker.RecordActivity()
	assert.True(t, lock.isHeld(), "new activity takes the lock again")
}

func TestActivityTracker_WorkHoldsTheLockWithoutActivity(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	var working atomic.Bool
	tracker.SetWorkCheck(func(context.Context) bool { return working.Load() })

	working.Store(true)
	tracker.RecordActivity()
	advance(t, clock, time.Hour)
	require.True(t, lock.isHeld(), "the agent works for an hour and writes nothing")

	// The end of the work is reported as activity, so a full period follows.
	working.Store(false)
	tracker.RecordActivity()
	advance(t, clock, idleTimeout-time.Second)
	assert.True(t, lock.isHeld())
	advance(t, clock, time.Second)
	assert.False(t, lock.isHeld())
}

func TestActivityTracker_EndOfWorkNeedsNoReport(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	var working atomic.Bool
	working.Store(true)
	tracker.SetWorkCheck(func(context.Context) bool { return working.Load() })
	tracker.RecordActivity()
	advance(t, clock, 10*time.Minute)
	require.True(t, lock.isHeld())

	// Nobody tells the tracker that the work ended, as after a lost event.
	working.Store(false)
	advance(t, clock, idleTimeout)
	assert.False(t, lock.isHeld(), "the next review reads the real state")
}

func TestActivityTracker_SilentWorkCannotHoldTheLockForEver(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	var checks atomic.Int32
	tracker.SetWorkCheck(func(context.Context) bool {
		checks.Add(1)
		return true
	})
	tracker.RecordActivity()

	advance(t, clock, maxSilence-time.Second)
	require.True(t, lock.isHeld())
	advance(t, clock, time.Second)
	require.False(t, lock.isHeld(), "work that writes nothing for so long is a hang or a server")
	before := checks.Load()
	advance(t, clock, 24*time.Hour)
	assert.False(t, lock.isHeld())
	assert.Equal(t, before, checks.Load(), "a released tracker runs no more reviews")

	// Work that writes again counts again, from the start.
	tracker.RecordActivity()
	advance(t, clock, maxSilence-time.Second)
	assert.True(t, lock.isHeld())
}

func TestActivityTracker_ActivityDuringTheCheckWinsOverItsAnswer(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	var once sync.Once
	tracker.SetWorkCheck(func(context.Context) bool {
		// A turn starts right after the check read the state. The call proves too
		// that the check runs without the lock of the tracker.
		once.Do(tracker.RecordActivity)
		return false
	})
	tracker.RecordActivity()

	advance(t, clock, idleTimeout)
	require.True(t, lock.isHeld(), "the answer is older than the activity")
	advance(t, clock, idleTimeout)
	assert.False(t, lock.isHeld())
}

func TestActivityTracker_RenewsTheLockAtEachReview(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	tracker.SetWorkCheck(func(context.Context) bool { return true })
	for range 100 {
		tracker.RecordActivity()
	}
	require.Equal(t, 1, lock.acquireCount(), "a burst of output takes the lock once")

	advance(t, clock, 3*idleTimeout)
	assert.Equal(t, 4, lock.acquireCount(), "each review takes a lock that the system dropped again")
}

func TestActivityTracker_FailedAcquireIsTriedAgain(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	tracker.SetWorkCheck(func(context.Context) bool { return true })
	lock.failAcquires(errors.New("no such program"))
	for range 100 {
		tracker.RecordActivity()
	}
	require.Equal(t, 1, lock.acquireCount(), "a computer without a lock pays one attempt for each period")

	lock.failAcquires(nil)
	advance(t, clock, idleTimeout)
	assert.True(t, lock.isHeld())
}

func TestActivityTracker_CloseReleasesForGood(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	tracker.SetWorkCheck(func(context.Context) bool { return true })
	tracker.RecordActivity()
	require.True(t, lock.isHeld())

	tracker.Close()
	assert.False(t, lock.isHeld())
	tracker.RecordActivity()
	assert.False(t, lock.isHeld(), "late output of a shutdown takes no lock")
	_, pending := clock.Peek()
	assert.False(t, pending, "no review remains")
	tracker.Close()
}

func TestActivityTracker_CloseEndsAndJoinsARunningCheck(t *testing.T) {
	t.Parallel()
	tracker, lock, clock := newTestTracker(t)
	started := make(chan struct{})
	var returned atomic.Bool
	tracker.SetWorkCheck(func(ctx context.Context) bool {
		close(started)
		<-ctx.Done()
		returned.Store(true)
		return true
	})
	tracker.RecordActivity()
	ctx := testutil.DeadlineContext(t)
	review := clock.Advance(idleTimeout)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the review did not start")
	}

	tracker.Close()
	assert.True(t, returned.Load(), "Close waits, so the check reads no closed database")
	review.MustWait(ctx)
	assert.False(t, lock.isHeld(), "the late answer takes no lock")
}

func TestActivityTracker_NilTrackerDoesNothing(t *testing.T) {
	t.Parallel()
	var tracker *ActivityTracker
	assert.NotPanics(t, func() {
		tracker.SetWorkCheck(func(context.Context) bool { return true })
		tracker.RecordActivity()
		tracker.Close()
	})
}

func TestActivityTracker_ConcurrentUse(t *testing.T) {
	t.Parallel()
	lock := &fakeLock{}
	tracker := NewActivityTrackerWithLock(lock, quartz.NewReal())
	tracker.SetWorkCheck(func(context.Context) bool { return true })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				tracker.RecordActivity()
			}
		})
	}
	wg.Go(tracker.Close)
	wg.Wait()
	assert.False(t, lock.isHeld())
}
