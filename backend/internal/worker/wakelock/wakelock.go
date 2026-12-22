// Package wakelock keeps the computer awake while an agent works or a terminal
// is active. An ActivityTracker takes the sleep lock of the operating system at
// the first activity, and releases it when nothing needs it any more.
package wakelock

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/quartz"
)

// WakeLock is the sleep lock of one operating system.
//
// The ActivityTracker never calls two methods at the same time, but it calls
// them from different goroutines, and so from different OS threads. A lock that
// belongs to the calling thread is therefore wrong here: the thread can end
// while the lock is held, and a release on another thread releases nothing.
type WakeLock interface {
	// Acquire takes the lock. When the lock is held, Acquire keeps it. When the
	// operating system dropped the lock since the last call, Acquire takes it
	// again. The ActivityTracker calls Acquire at every renewal for that reason.
	Acquire() error
	// Release drops the lock. It does nothing when the lock is not held.
	Release() error
}

const (
	// idleTimeout is how long the lock outlives the last activity, and how often
	// the tracker reviews whether an agent still works.
	idleTimeout = time.Minute

	// maxSilence is how long work keeps the computer awake while it writes
	// nothing. A turn can hang, and a background command, such as a development
	// server, can run for days. Neither may keep a laptop awake for ever. Two
	// hours are longer than almost every build, test run, or model request that
	// writes nothing.
	maxSilence = 2 * time.Hour
)

// lockReason is the text that the operating system shows for the lock.
const lockReason = "LeapMux agent or terminal active"

// ActivityTracker holds a WakeLock while there is recent activity or while an
// agent works, and releases it afterwards.
//
// The tracker keeps no copy of the state of an agent. It asks the work check of
// SetWorkCheck each time the last activity is idleTimeout old. A missed event
// can therefore not leave the lock held: the next review reads the real state.
//
// All methods are safe on a nil tracker, which keeps nothing awake.
type ActivityTracker struct {
	wl    WakeLock
	clock quartz.Clock

	// checkCtx ends the running work check when Close runs, and checks joins it.
	checkCtx    context.Context
	cancelCheck context.CancelFunc
	checks      sync.WaitGroup

	mu sync.Mutex
	// agentWorks reports whether an agent works. Nil means that only activity
	// counts.
	agentWorks   func(context.Context) bool
	lastActivity time.Time
	// timer runs the next review. It is non-nil from the first activity until
	// the release, also while a review runs.
	timer *quartz.Timer
	// acquireFailed limits the warnings of a computer that has no usable lock to
	// one, because every renewal tries again.
	acquireFailed bool
	closed        bool
}

// NewActivityTracker creates a tracker with the lock of this operating system.
func NewActivityTracker(clock quartz.Clock) *ActivityTracker {
	return NewActivityTrackerWithLock(newPlatformWakeLock(lockReason), clock)
}

// NewActivityTrackerWithLock creates a tracker that holds wl. A test passes a
// lock that records the calls.
func NewActivityTrackerWithLock(wl WakeLock, clock quartz.Clock) *ActivityTracker {
	ctx, cancel := context.WithCancel(context.Background())
	return &ActivityTracker{wl: wl, clock: clock, checkCtx: ctx, cancelCheck: cancel}
}

// SetWorkCheck installs the function that reports whether an agent works at this
// moment. The tracker calls it on a goroutine of its own, without any lock of the
// tracker, and at most once per idleTimeout. Its context ends when Close runs.
func (t *ActivityTracker) SetWorkCheck(agentWorks func(context.Context) bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.agentWorks = agentWorks
}

// RecordActivity takes the lock if it is not held, and restarts the idle period.
//
// It runs for every chunk of terminal output, so it only stores the time while
// the lock is held. The review reads that time.
func (t *ActivityTracker) RecordActivity() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.lastActivity = t.clock.Now()
	if t.timer == nil {
		t.renewLocked(idleTimeout)
	}
}

// review runs when the idle period can be over. It renews the lock while there
// was recent activity or while an agent works, and releases it otherwise.
func (t *ActivityTracker) review() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	reviewed := t.lastActivity
	silence := t.clock.Since(reviewed)
	if silence < idleTimeout {
		t.renewLocked(idleTimeout - silence)
		t.mu.Unlock()
		return
	}
	agentWorks := t.agentWorks
	t.checks.Add(1)
	t.mu.Unlock()
	defer t.checks.Done()

	// Without t.mu: the check takes the locks of the agents, and a caller of
	// RecordActivity can hold one of them.
	works := silence < maxSilence && agentWorks != nil && agentWorks(t.checkCtx)

	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.closed:
	case !t.lastActivity.Equal(reviewed):
		// Activity arrived during the check, so the answer of the check is old.
		t.renewLocked(max(idleTimeout-t.clock.Since(t.lastActivity), 0))
	case works:
		t.renewLocked(idleTimeout)
	default:
		t.releaseLocked()
	}
}

// renewLocked takes the lock, or takes it again if the operating system dropped
// it, and schedules the next review. A failure does not end the period: the next
// review tries again. The caller must hold t.mu.
func (t *ActivityTracker) renewLocked(delay time.Duration) {
	if err := t.wl.Acquire(); err == nil {
		t.acquireFailed = false
	} else if !t.acquireFailed {
		t.acquireFailed = true
		slog.Warn("cannot keep the computer awake", "error", err)
	}
	t.timer = t.clock.AfterFunc(delay, t.review, "wakelock")
}

// releaseLocked drops the lock and ends the period. The caller must hold t.mu.
func (t *ActivityTracker) releaseLocked() {
	if t.timer == nil {
		return
	}
	t.timer.Stop()
	t.timer = nil
	if err := t.wl.Release(); err != nil {
		slog.Warn("cannot release the sleep lock of the computer", "error", err)
	}
}

// Close releases the lock for good, and waits for a running work check. Later
// activity does not take the lock again. Close is safe to call more than once.
func (t *ActivityTracker) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closed = true
	t.cancelCheck()
	t.releaseLocked()
	t.mu.Unlock()
	t.checks.Wait()
}
