package procutil

import (
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedSubscription is one call of the subscribe function of a test.
type recordedSubscription struct {
	channel chan<- os.Signal
	signals []os.Signal
}

// exitHoldRecorder stands in for the signal functions of an exitHolds, and
// records each call.
type exitHoldRecorder struct {
	subscriptions []recordedSubscription
	unsubscribed  []chan<- os.Signal
	raises        int
	// unsubscribedAtRaise is how many channels were unsubscribed when the
	// raise function ran.
	unsubscribedAtRaise int
	// notices counts the notices of a hang-up. A notice runs on a goroutine
	// of its own, so the count is atomic.
	notices atomic.Int32
}

// newRecordedExitHolds returns an exitHolds on a recorder. hangUp is the
// hang-up signals of the process: SIGHUP, or nothing when it is ignored.
func newRecordedExitHolds(hangUp ...os.Signal) (*exitHolds, *exitHoldRecorder) {
	r := &exitHoldRecorder{}
	holds := newExitHolds(hangUp,
		func(c chan<- os.Signal, signals ...os.Signal) {
			r.subscriptions = append(r.subscriptions, recordedSubscription{channel: c, signals: signals})
		},
		func(c chan<- os.Signal) { r.unsubscribed = append(r.unsubscribed, c) },
		func() { r.notices.Add(1) },
		func() {
			r.raises++
			r.unsubscribedAtRaise = len(r.unsubscribed)
		},
	)
	return holds, r
}

// channelFor returns the channel that the recorder subscribed to sig, counted
// from the end, so that a test reads the channels of the latest period.
func (r *exitHoldRecorder) channelFor(t *testing.T, sig os.Signal) chan<- os.Signal {
	t.Helper()
	for i := len(r.subscriptions) - 1; i >= 0; i-- {
		if len(r.subscriptions[i].signals) == 1 && r.subscriptions[i].signals[0] == sig {
			return r.subscriptions[i].channel
		}
	}
	require.FailNow(t, "no subscription holds exactly "+sig.String())
	return nil
}

func mustHold(t *testing.T, holds *exitHolds) func() {
	t.Helper()
	release, ok := holds.hold()
	require.True(t, ok, "an unsealed value must grant a hold")
	return release
}

func TestExitHolds_SubscribesOnceForOverlappingHolds(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)

	releaseFirst := mustHold(t, holds)
	require.Len(t, r.subscriptions, 2)
	assert.Equal(t, []os.Signal{syscall.SIGHUP}, r.subscriptions[0].signals,
		"one channel takes the hang-up alone, and never SIGINT or SIGTERM")
	assert.Equal(t, []os.Signal{syscall.SIGPIPE}, r.subscriptions[1].signals)
	assert.NotEqual(t, r.subscriptions[0].channel, r.subscriptions[1].channel)

	releaseSecond := mustHold(t, holds)
	assert.Len(t, r.subscriptions, 2, "a further hold subscribes nothing")

	releaseFirst()
	assert.Empty(t, r.unsubscribed, "the subscription stays while one hold is active")

	releaseSecond()
	assert.ElementsMatch(t, []chan<- os.Signal{r.subscriptions[0].channel, r.subscriptions[1].channel}, r.unsubscribed)
	assert.Zero(t, r.raises)
}

func TestExitHolds_RaisesOneHangUpAfterItUnsubscribed(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	release := mustHold(t, holds)

	r.channelFor(t, syscall.SIGHUP) <- syscall.SIGHUP
	release()

	assert.Equal(t, 1, r.raises)
	assert.Equal(t, 2, r.unsubscribedAtRaise,
		"the raise comes after both unsubscriptions, so the raised hang-up finds no subscriber and ends the process")
}

func TestExitHolds_RaisesNothingWithoutAHangUp(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	release := mustHold(t, holds)

	r.channelFor(t, syscall.SIGPIPE) <- syscall.SIGPIPE
	release()

	assert.Zero(t, r.raises, "a closed pipe needs no second delivery: the next write fails by itself")
	assert.Len(t, r.unsubscribed, 2)
}

// A process that started with SIGHUP ignored, as under nohup, must keep
// ignoring it. A subscription would replace that.
func TestExitHolds_SubscribesNoHangUpWhenItIsIgnored(t *testing.T) {
	holds, r := newRecordedExitHolds()

	release := mustHold(t, holds)
	require.Len(t, r.subscriptions, 1)
	assert.Equal(t, []os.Signal{syscall.SIGPIPE}, r.subscriptions[0].signals)

	release()
	assert.Equal(t, []chan<- os.Signal{r.subscriptions[0].channel}, r.unsubscribed)
	assert.Zero(t, r.raises)
}

func TestExitHolds_ReleaseIsIdempotent(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	releaseFirst := mustHold(t, holds)
	releaseSecond := mustHold(t, holds)

	releaseFirst()
	releaseFirst()
	assert.Empty(t, r.unsubscribed, "a second release of one hold must not end the hold of another caller")

	releaseSecond()
	assert.Len(t, r.unsubscribed, 2)
}

func TestExitHolds_ANewPeriodUsesNewChannels(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	release := mustHold(t, holds)
	firstHangUps, firstPipes := r.channelFor(t, syscall.SIGHUP), r.channelFor(t, syscall.SIGPIPE)
	firstHangUps <- syscall.SIGHUP
	release()
	require.Equal(t, 1, r.raises)

	release = mustHold(t, holds)
	require.Len(t, r.subscriptions, 4, "a new period subscribes again")
	assert.NotEqual(t, firstHangUps, r.channelFor(t, syscall.SIGHUP))
	assert.NotEqual(t, firstPipes, r.channelFor(t, syscall.SIGPIPE))
	release()

	assert.Equal(t, 1, r.raises, "the hang-up of the first period must not count in the second")
	assert.Len(t, r.unsubscribed, 4)
}

// synctest.Wait returns only when every other goroutine of the bubble is
// blocked, so the flag proves that seal waits, with no sleep.
func TestExitHolds_SealWaitsForTheLastRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		holds, _ := newRecordedExitHolds(syscall.SIGHUP)
		release := mustHold(t, holds)
		var sealed atomic.Bool
		go func() {
			holds.seal()
			sealed.Store(true)
		}()

		synctest.Wait()
		require.False(t, sealed.Load(), "seal must wait while a hold is active")

		release()
		synctest.Wait()
		assert.True(t, sealed.Load(), "seal returns after the last release")

		_, ok := holds.hold()
		assert.False(t, ok, "the seal holds after its wait")
	})
}

// The last release raises the hang-up while it holds the lock that seal takes,
// and the production raise never returns. So seal, and the exit of main after
// it, cannot run before the hang-up ends the process.
func TestExitHolds_RaisesWhileItHoldsTheLockOfSeal(t *testing.T) {
	var holds *exitHolds
	var hangUps chan<- os.Signal
	raises, lockedDuringRaise := 0, false
	holds = newExitHolds([]os.Signal{syscall.SIGHUP},
		func(c chan<- os.Signal, signals ...os.Signal) {
			if signals[0] == syscall.SIGHUP {
				hangUps = c
			}
		},
		func(chan<- os.Signal) {},
		func() {},
		func() {
			raises++
			lockedDuringRaise = !holds.mu.TryLock()
			if !lockedDuringRaise {
				holds.mu.Unlock()
			}
		},
	)
	release := mustHold(t, holds)
	hangUps <- syscall.SIGHUP
	release()

	require.Equal(t, 1, raises)
	assert.True(t, lockedDuringRaise, "seal must find the lock taken while the last release raises the hang-up")
}

// The first hang-up of a hold prints the notice, and a closing terminal that
// sends more prints no second one. synctest.Wait lets every notice goroutine
// finish, with no sleep.
func TestExitHolds_NoticesTheFirstHangUpOfAPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		holds, r := newRecordedExitHolds(syscall.SIGHUP)
		release := mustHold(t, holds)
		hangUps := r.channelFor(t, syscall.SIGHUP)

		hangUps <- syscall.SIGHUP
		synctest.Wait()
		assert.Equal(t, int32(1), r.notices.Load(), "the notice comes during the hold, before the work ends")
		hangUps <- syscall.SIGHUP
		release()
		synctest.Wait()

		assert.Equal(t, int32(1), r.notices.Load())
		assert.Equal(t, 1, r.raises)
	})
}

func TestExitHolds_NoticesNothingWithoutAHangUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		holds, r := newRecordedExitHolds(syscall.SIGHUP)
		release := mustHold(t, holds)
		r.channelFor(t, syscall.SIGPIPE) <- syscall.SIGPIPE
		release()
		synctest.Wait()

		assert.Zero(t, r.notices.Load())
		assert.Zero(t, r.raises)
	})
}

// A notice that blocks, as a write to a full pipe does, delays neither the
// release nor the raise.
func TestExitHolds_AReleaseWaitsForNoNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hangUps chan<- os.Signal
		blocked := make(chan struct{})
		raises := 0
		holds := newExitHolds([]os.Signal{syscall.SIGHUP},
			func(c chan<- os.Signal, signals ...os.Signal) {
				if signals[0] == syscall.SIGHUP {
					hangUps = c
				}
			},
			func(chan<- os.Signal) {},
			func() { <-blocked },
			func() { raises++ },
		)
		release := mustHold(t, holds)
		hangUps <- syscall.SIGHUP
		release()

		assert.Equal(t, 1, raises)
		close(blocked)
	})
}

// A hang-up during overlapping holds waits for the last of them: the work of
// the other caller still runs after the first release.
func TestExitHolds_RaisesOnlyAtTheLastReleaseOfOverlappingHolds(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	releaseFirst := mustHold(t, holds)
	releaseSecond := mustHold(t, holds)

	r.channelFor(t, syscall.SIGHUP) <- syscall.SIGHUP
	releaseFirst()
	assert.Zero(t, r.raises, "another hold is still active")
	assert.Empty(t, r.unsubscribed)

	releaseSecond()
	assert.Equal(t, 1, r.raises)
	assert.Equal(t, 2, r.unsubscribedAtRaise)
}

// The notice comes once a period, not once a process: a hang-up in each of two
// periods prints two notices and raises two hang-ups.
func TestExitHolds_NoticesTheFirstHangUpOfEachPeriod(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		holds, r := newRecordedExitHolds(syscall.SIGHUP)
		for period := 1; period <= 2; period++ {
			release := mustHold(t, holds)
			r.channelFor(t, syscall.SIGHUP) <- syscall.SIGHUP
			release()
			synctest.Wait()

			assert.Equal(t, int32(period), r.notices.Load(), "period %d", period)
			assert.Equal(t, period, r.raises, "period %d", period)
		}
	})
}

// Holds and releases from many goroutines at once keep the count right: each
// period unsubscribes what it subscribed, and seal returns once every hold
// ended. The race detector checks the locking.
func TestExitHolds_ConcurrentHoldsAndReleases(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	const goroutines, rounds = 16, 20
	var wg sync.WaitGroup
	for range goroutines {
		wg.Go(func() {
			for range rounds {
				release, ok := holds.hold()
				if !ok {
					return
				}
				release()
				release()
			}
		})
	}
	wg.Wait()
	holds.seal()

	subscribed := make([]chan<- os.Signal, 0, len(r.subscriptions))
	for _, s := range r.subscriptions {
		subscribed = append(subscribed, s.channel)
	}
	require.NotEmpty(t, subscribed)
	assert.Zero(t, len(subscribed)%2, "each period subscribes a hang-up and a pipe channel")
	assert.ElementsMatch(t, subscribed, r.unsubscribed, "each channel is unsubscribed once, at the end of its period")
	assert.Zero(t, r.raises)
	_, ok := holds.hold()
	assert.False(t, ok)
}

func TestExitHolds_RefusesAHoldAfterTheSeal(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)
	holds.seal()

	release, ok := holds.hold()

	assert.False(t, ok, "a sealed value grants no hold: the process is ending")
	assert.Empty(t, r.subscriptions)
	release()
	assert.Empty(t, r.unsubscribed, "the release of a refused hold does nothing")
	assert.Zero(t, r.raises)
}

// A seal with no active hold returns at once, and a second seal changes
// nothing. main calls SealExit on every exit, also when no work was held.
func TestExitHolds_SealReturnsAtOnceWithoutAHold(t *testing.T) {
	holds, r := newRecordedExitHolds(syscall.SIGHUP)

	holds.seal()
	holds.seal()

	assert.Empty(t, r.subscriptions)
	assert.Empty(t, r.unsubscribed)
}
