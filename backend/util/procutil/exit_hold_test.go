package procutil

import (
	"os"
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
