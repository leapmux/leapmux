package sendq

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A give-up that a call reaches after Close closed the writer is not one: the
// sender never abandoned the connection, so OnGiveUp must not fire, GaveUp
// must stay false, and the give-up metric that an owner counts in OnGiveUp
// must not count it.
//
// Each case is one caller of giveUp that reaches it with the writer already
// closed:
//   - Enqueue reads the writer open, then releases its lock to reclaim pool
//     bytes or to shed a lane. A Close in that window leaves the byte-budget
//     verdict to a closed writer: shedForVerdict answers laneVerdictGiveUp
//     for it.
//   - The pool nominates a victim and evicts it with no lock held, so a Close
//     can come between the two.
//   - A Write that a Close interrupts fails, and so does a watchdog that fires
//     after a Close.
//
// No callback runs inside those windows, so each case closes the writer and
// then makes the call that the racing caller makes.
func TestWriterGivesUpNothingThatCloseClosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		lanes  bool
		giveUp func(w *Writer[*leapmuxv1.ChannelMessage]) bool
	}{
		{
			name:  "the byte-budget verdict of Enqueue",
			lanes: true,
			giveUp: func(w *Writer[*leapmuxv1.ChannelMessage]) bool {
				require.Equal(t, laneVerdictGiveUp, w.shedForVerdict("ch-1", 1, false))
				return w.giveUp(GiveUpOverBudget, ErrOverBudget)
			},
		},
		{
			name: "a pool eviction of a writer without lanes",
			giveUp: func(w *Writer[*leapmuxv1.ChannelMessage]) bool {
				return w.evict(ErrPoolPressure).Reclaimed
			},
		},
		{
			name:  "a pool eviction of a writer with lanes",
			lanes: true,
			giveUp: func(w *Writer[*leapmuxv1.ChannelMessage]) bool {
				return w.evict(ErrPoolPressure).Reclaimed
			},
		},
		{
			name: "a write that failed",
			giveUp: func(w *Writer[*leapmuxv1.ChannelMessage]) bool {
				return w.giveUp(GiveUpWriteError, errors.New("write: use of closed network connection"))
			},
		},
		{
			name: "the write watchdog",
			giveUp: func(w *Writer[*leapmuxv1.ChannelMessage]) bool {
				return w.giveUp(GiveUpWriteTimeout, errors.New("write timed out"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &laneRecorder{}
			cfg := laneConfig(rec)
			if !tc.lanes {
				cfg.Lane, cfg.OnLaneShed = nil, nil
			}
			w := newWriter(context.Background(), cfg)
			require.NoError(t, w.Enqueue(laneFrame("ch-1", 1)))
			w.Close()

			assert.False(t, tc.giveUp(w), "a closed writer reclaims no bytes")
			assert.Empty(t, rec.giveUpList(), "OnGiveUp must not fire for a writer that Close closed")
			assert.False(t, w.GaveUp(), "the writer closed in the ordinary way")
			assert.ErrorIs(t, w.Enqueue(laneFrame("ch-1", 2)), ErrClosed)
		})
	}
}

// The writer whose Write panicked is closed by the latch, not by Close, and
// the goroutine drain still reports the panic through OnGiveUp (see
// TestWriterGoroutineDrainSurvivesAPanickingTransport). Only that report gives
// up a latched writer: a byte-budget verdict that races the latch does not,
// and neither does any give-up once a Close followed the latch, as Fence does
// on the handler-drained path.
func TestWriterGivesUpALatchedWriterOnlyToReportItsPanic(t *testing.T) {
	t.Parallel()
	newLatched := func(t *testing.T) (*Writer[*leapmuxv1.ChannelMessage], *laneRecorder) {
		t.Helper()
		rec := &laneRecorder{}
		w := newWriter(context.Background(), laneConfig(rec))
		t.Cleanup(w.Close)
		w.latchClosedAfterTransportFailure()
		return w, rec
	}

	t.Run("the report of the panic", func(t *testing.T) {
		t.Parallel()
		w, rec := newLatched(t)
		w.giveUpAfterPanic(errors.New("sendq: transport write panicked: boom"))
		assert.Equal(t, []GiveUpReason{GiveUpWriteError}, rec.giveUpList())
		assert.True(t, w.GaveUp())
	})
	t.Run("a byte-budget verdict", func(t *testing.T) {
		t.Parallel()
		w, rec := newLatched(t)
		assert.False(t, w.giveUp(GiveUpOverBudget, ErrOverBudget))
		assert.Empty(t, rec.giveUpList())
		assert.False(t, w.GaveUp())
	})
	t.Run("the report of the panic after a Close", func(t *testing.T) {
		t.Parallel()
		w, rec := newLatched(t)
		w.Close()
		w.giveUpAfterPanic(errors.New("sendq: transport write panicked: boom"))
		assert.Empty(t, rec.giveUpList())
		assert.False(t, w.GaveUp())
	})
}

// When the write watchdog fires during a Write, the watchdog gives the writer
// up as write_timeout. The drain must leave that give-up to the watchdog: a
// give-up of its own could take the lock first and report the timeout as
// write_error.
func TestWriterLeavesTheGiveUpOfAWatchdogToTheWatchdog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		writeErr error
	}{
		{name: "a write that returned"},
		{name: "a write that failed in the same instant", writeErr: errors.New("connection reset by peer")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &laneRecorder{}
			cfg := laneConfig(rec)
			cfg.Lane, cfg.OnLaneShed = nil, nil
			// Long enough that the timer never fires by itself: the Write below
			// plays the watchdog that won the disarm and has not given the
			// writer up yet.
			cfg.WriteTimeout = time.Hour
			var w *Writer[*leapmuxv1.ChannelMessage]
			cfg.Write = func(context.Context, *leapmuxv1.ChannelMessage) error {
				require.True(t, w.watchdogArmed.CompareAndSwap(true, false), "the write runs with the watchdog armed")
				return tc.writeErr
			}
			w = newWriter(context.Background(), cfg)
			t.Cleanup(w.Close)
			require.NoError(t, w.Enqueue(laneFrame("ch-1", 1)))

			err := w.Drain()
			require.ErrorIs(t, err, ErrClosed, "the drain stops: the watchdog owns the writer now")
			if tc.writeErr != nil {
				assert.ErrorIs(t, err, tc.writeErr, "the drain still returns what the write said")
			}
			assert.Empty(t, rec.giveUpList(), "the drain reports no give-up of its own")

			// The watchdog's give-up then reports the timeout.
			assert.False(t, w.giveUp(GiveUpWriteTimeout, errors.New("write timed out after 1h0m0s")), "the popped frame already left the budget")
			assert.Equal(t, []GiveUpReason{GiveUpWriteTimeout}, rec.giveUpList())
		})
	}
}

// A give-up of an open writer still tears it down and reports once, also when
// a second caller reaches giveUp after the first.
func TestWriterGivesUpAnOpenWriterOnce(t *testing.T) {
	t.Parallel()
	rec := &laneRecorder{}
	w := newWriter(context.Background(), laneConfig(rec))
	t.Cleanup(w.Close)
	require.NoError(t, w.Enqueue(laneFrame("ch-1", 1)))

	assert.True(t, w.giveUp(GiveUpOverBudget, ErrOverBudget), "the give-up reclaims the queued bytes")
	assert.False(t, w.giveUp(GiveUpWriteError, errors.New("late")), "a second give-up reclaims nothing")
	assert.Equal(t, []GiveUpReason{GiveUpOverBudget}, rec.giveUpList())
	assert.True(t, w.GaveUp())
	assert.True(t, w.IsClosed())
}
