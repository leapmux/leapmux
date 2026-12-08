package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// pausedCapturedBatch holds the actual reservation callback after it observes
// an unready batch, before OutputQueue can process that callback's error.
type pausedCapturedBatch struct {
	batch    *CapturedTranscriptBatch
	attempts atomic.Int32
	observed chan error
	release  chan struct{}
	resumed  sync.Once
	done     chan struct{}
	err      error
	ctx      context.Context
}

func pauseCapturedBatchBeforeUnreadyReturn(t *testing.T, queue *OutputQueue) *pausedCapturedBatch {
	t.Helper()
	batch, err := reserveCapturedTranscriptBatch(queueReservationTranscript{}, queue)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	paused := &pausedCapturedBatch{
		batch: batch, observed: make(chan error, 1), release: make(chan struct{}),
		done: make(chan struct{}), ctx: ctx,
	}
	original := batch.ticket.write.Run
	batch.ticket.write.Run = func() error {
		attempt := paused.attempts.Add(1)
		// Stop an incorrect retry loop deterministically, rather than waiting
		// for a test timeout to detect repeated callback execution.
		if attempt > 2 {
			return errors.New("the queue repeated a callback without another readiness transition")
		}
		err := original()
		if attempt == 1 {
			paused.observed <- err
			<-paused.release
		}
		return err
	}
	go func() {
		paused.err = queue.Flush()
		close(paused.done)
	}()
	t.Cleanup(func() {
		paused.resume()
		select {
		case <-paused.done:
		case <-ctx.Done():
			t.Error("the output drainer did not finish after its callback was released")
		}
		cancel()
	})
	select {
	case err := <-paused.observed:
		require.ErrorIs(t, err, ErrOutputInFlight, "the real reserved batch must observe its unready state")
	case <-ctx.Done():
		t.Fatal("the reserved batch callback did not observe its unready state")
	}
	return paused
}

func (paused *pausedCapturedBatch) resume() {
	paused.resumed.Do(func() { close(paused.release) })
}

func (paused *pausedCapturedBatch) result(t *testing.T) error {
	t.Helper()
	select {
	case <-paused.done:
		return paused.err
	case <-paused.ctx.Done():
		t.Fatal("the output drainer did not finish after readiness changed")
		return nil
	}
}

func TestCapturedTranscriptBatchReadinessResumesTheCurrentDrainer(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		name := "eager"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var queue OutputQueue
			paused := pauseCapturedBatchBeforeUnreadyReturn(t, &queue)
			var order []string
			later := queue.Append(OutputWrite{Label: "record the following row", Run: func() error {
				assert.True(t, paused.batch.ticket.Done(), "the following row cannot overtake the reserved batch")
				order = append(order, "row")
				return nil
			}})[0]
			services := orderedTranscript{queue: &queue}
			require.ErrorIs(t, services.submit("release the following effect", func() error {
				order = append(order, "effect")
				return nil
			}), ErrOutputInFlight)
			var prepareErr error
			if stream {
				prepareErr = paused.batch.PrepareStream(func() (CapturedTranscriptOperation, bool, error) {
					return CapturedTranscriptOperation{}, true, nil
				})
			} else {
				prepareErr = paused.batch.Prepare(func() []CapturedTranscriptOperation { return nil })
			}
			require.ErrorIs(t, prepareErr, ErrOutputInFlight)
			assert.False(t, paused.batch.ticket.Done())
			assert.False(t, later.Done())
			assert.Nil(t, queue.retry, "the readiness handoff must not depend on configured retries")
			paused.resume()
			require.NoError(t, paused.result(t))
			assert.EqualValues(t, 2, paused.attempts.Load())
			assert.True(t, paused.batch.ticket.Done())
			assert.True(t, later.Done())
			assert.Equal(t, []string{"row", "effect"}, order)
			assert.False(t, queue.HasPending())
		})
	}
}

func TestCapturedTranscriptBatchDiscardResumesTheNextReadyBatch(t *testing.T) {
	t.Parallel()
	var queue OutputQueue
	paused := pauseCapturedBatchBeforeUnreadyReturn(t, &queue)
	next, err := reserveCapturedTranscriptBatch(queueReservationTranscript{}, &queue)
	require.NoError(t, err)
	var order []string
	require.ErrorIs(t, next.PrepareStream(func() (CapturedTranscriptOperation, bool, error) {
		order = append(order, "next batch")
		return CapturedTranscriptOperation{}, true, nil
	}), ErrOutputInFlight)
	later := queue.Append(OutputWrite{Label: "record the following row", Run: func() error {
		assert.True(t, next.ticket.Done(), "the next batch must complete before its following row")
		order = append(order, "row")
		return nil
	}})[0]
	require.True(t, paused.batch.Discard())
	assert.Nil(t, queue.retry)
	paused.resume()
	require.NoError(t, paused.result(t))
	assert.EqualValues(t, 1, paused.attempts.Load(), "the discarded batch must never run again")
	assert.False(t, paused.batch.ticket.Done(), "discarding a batch does not persist it")
	assert.True(t, next.ticket.Done())
	assert.True(t, later.Done())
	assert.Equal(t, []string{"next batch", "row"}, order)
	assert.False(t, queue.HasPending())
}

func TestCapturedTranscriptBatchReadinessDoesNotRepeatARealCallbackFailure(t *testing.T) {
	t.Parallel()
	for _, failure := range []struct {
		name string
		err  error
	}{
		{name: "storage failure", err: assert.AnError},
		{name: "callback remains in flight", err: ErrOutputInFlight},
	} {
		t.Run(failure.name, func(t *testing.T) {
			t.Parallel()
			var queue OutputQueue
			paused := pauseCapturedBatchBeforeUnreadyReturn(t, &queue)
			var iteratorCalls atomic.Int32
			require.ErrorIs(t, paused.batch.PrepareStream(func() (CapturedTranscriptOperation, bool, error) {
				iteratorCalls.Add(1)
				return CapturedTranscriptOperation{}, false, failure.err
			}), ErrOutputInFlight)
			later := queue.Append(OutputWrite{Label: "record the following row", Run: func() error {
				t.Error("a following row ran after a failed batch")
				return nil
			}})[0]
			paused.resume()
			require.ErrorIs(t, paused.result(t), failure.err)
			assert.EqualValues(t, 2, paused.attempts.Load(), "one readiness transition permits one new attempt")
			assert.EqualValues(t, 1, iteratorCalls.Load())
			assert.False(t, paused.batch.ticket.Done())
			assert.False(t, later.Done())
			assert.True(t, queue.HasPending())
			assert.Nil(t, queue.retry)
		})
	}
}

func TestOutputQueueConcurrentFlushDoesNotInventReadiness(t *testing.T) {
	t.Parallel()
	var queue OutputQueue
	paused := pauseCapturedBatchBeforeUnreadyReturn(t, &queue)
	for range 3 {
		require.ErrorIs(t, queue.Flush(), ErrOutputInFlight)
	}
	paused.resume()
	require.ErrorIs(t, paused.result(t), ErrOutputInFlight)
	assert.EqualValues(t, 1, paused.attempts.Load())
	assert.False(t, paused.batch.ticket.Done())
	assert.True(t, queue.HasPending())
	assert.Nil(t, queue.retry)
}

func TestCapturedTranscriptBatchReadinessDoesNotWakeAnotherReservation(t *testing.T) {
	t.Parallel()
	var queue OutputQueue
	paused := pauseCapturedBatchBeforeUnreadyReturn(t, &queue)
	next, err := reserveCapturedTranscriptBatch(queueReservationTranscript{}, &queue)
	require.NoError(t, err)
	require.ErrorIs(t, next.Prepare(func() []CapturedTranscriptOperation { return nil }), ErrOutputInFlight)
	paused.resume()
	require.ErrorIs(t, paused.result(t), ErrOutputInFlight)
	assert.EqualValues(t, 1, paused.attempts.Load(), "preparing another reservation cannot make the head ready")
	assert.False(t, paused.batch.ticket.Done())
	assert.False(t, next.ticket.Done())
	assert.True(t, queue.HasPending())
	assert.Nil(t, queue.retry)
}

func TestOutputQueueReportsARealFailureAfterTheHeadWasRemoved(t *testing.T) {
	t.Parallel()
	var queue OutputQueue
	owner := NewOutputOwner()
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	first := queue.Append(OutputWrite{Owner: owner, Label: "write the removed row", Run: func() error {
		close(entered)
		<-release
		return assert.AnError
	}})[0]
	later := queue.Append(OutputWrite{Label: "record the following row", Run: func() error {
		t.Error("the queue ignored a genuine error from its removed head")
		return nil
	}})[0]
	done := make(chan error, 1)
	go func() { done <- queue.Flush() }()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the output callback did not start")
	}
	queue.ClearOwner(owner)
	resume()
	select {
	case err := <-done:
		require.ErrorIs(t, err, assert.AnError)
	case <-ctx.Done():
		t.Fatal("the output drainer did not report its callback failure")
	}
	assert.False(t, first.Done())
	assert.False(t, later.Done())
	assert.True(t, queue.HasPending())
	assert.Nil(t, queue.retry)
}

type queueReservationTranscript struct{ TranscriptServices }

func (queueReservationTranscript) ReserveTranscriptOutput(queue *OutputQueue, writes ...OutputWrite) ([]*OutputTicket, error) {
	return queue.Append(writes...), nil
}

func (queueReservationTranscript) ValidateTranscriptOutput(ticket *OutputTicket) error {
	return ValidateTranscriptOutputTicket(ticket)
}

func TestOutputQueueDeferredWakeResumesTheCurrentDrainer(t *testing.T) {
	t.Parallel()
	t.Run("deferred write retries once when owner signals readiness", func(t *testing.T) {
		t.Parallel()
		var queue OutputQueue
		owner := NewOutputOwner()
		lockHeld := atomic.Bool{}
		lockHeld.Store(true)
		entered, release := make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		t.Cleanup(resume)
		var attempts atomic.Int32
		ticket := queue.Append(OutputWrite{
			Owner: owner,
			Label: "write deferred behind provider lock",
			Run: func() error {
				n := attempts.Add(1)
				if n > 2 {
					return errors.New("the queue repeated a deferred write without another wake")
				}
				if lockHeld.Load() {
					if n == 1 {
						close(entered)
						<-release
					}
					return ErrOutputDeferred
				}
				return nil
			},
		})[0]
		done := make(chan error, 1)
		go func() { done <- queue.Flush() }()
		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("the deferred write callback did not start")
		}
		// Release the provider lock and wake the owner while the drainer is still returning its lock error.
		lockHeld.Store(false)
		require.ErrorIs(t, queue.FlushOwnerAfterReady(owner), ErrOutputInFlight)
		resume()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("the output drainer did not finish after release")
		}
		assert.EqualValues(t, 2, attempts.Load())
		assert.True(t, ticket.Done())
		assert.False(t, queue.HasPending())
	})

	t.Run("non-deferred storage error does not retry on owner wake", func(t *testing.T) {
		t.Parallel()
		var queue OutputQueue
		owner := NewOutputOwner()
		entered, release := make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		t.Cleanup(resume)
		var attempts atomic.Int32
		ticket := queue.Append(OutputWrite{
			Owner: owner,
			Label: "storage write fails",
			Run: func() error {
				if attempts.Add(1) == 1 {
					close(entered)
					<-release
				}
				return assert.AnError
			},
		})[0]
		done := make(chan error, 1)
		go func() { done <- queue.Flush() }()
		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("the failing write callback did not start")
		}
		require.ErrorIs(t, queue.FlushOwnerAfterReady(owner), ErrOutputInFlight)
		resume()
		select {
		case err := <-done:
			require.ErrorIs(t, err, assert.AnError)
		case <-ctx.Done():
			t.Fatal("the output drainer did not finish after release")
		}
		assert.EqualValues(t, 1, attempts.Load())
		assert.False(t, ticket.Done())
		assert.True(t, queue.HasPending())
	})

	t.Run("uncontested deferred write schedules the retry timer", func(t *testing.T) {
		t.Parallel()
		var queue OutputQueue
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		trap := clock.Trap().NewTimer(OutputRetryTimerTag)
		t.Cleanup(trap.Close)
		t.Cleanup(queue.StopRetries)
		queue.ConfigureRetry(ctx, clock, nil)

		var attempts atomic.Int32
		ticket := queue.Append(OutputWrite{
			Owner: NewOutputOwner(),
			Label: "deferred write retries on timer",
			Run: func() error {
				if attempts.Add(1) == 1 {
					return ErrOutputDeferred
				}
				return nil
			},
		})[0]

		require.ErrorIs(t, queue.Flush(), ErrOutputDeferred)
		assert.False(t, ticket.Done())
		assert.True(t, queue.HasPending())
		assert.Equal(t, outputRetryDelay, testutil.WaitForTimer(t, ctx, trap))
		clock.Advance(outputRetryDelay).MustWait(ctx)
		require.NoError(t, queue.WaitForAdmittedWrites(ctx))
		assert.EqualValues(t, 2, attempts.Load())
		assert.True(t, ticket.Done())
		assert.False(t, queue.HasPending())
	})

	t.Run("RunOrAppendDeferred ignores nil callback", func(t *testing.T) {
		t.Parallel()
		var queue OutputQueue
		queue.RunOrAppendDeferred(NewOutputOwner(), "noop", nil)
		assert.False(t, queue.HasPending())
		var ran bool
		queue.RunOrAppendDeferred(NewOutputOwner(), "follow-up", func() { ran = true })
		assert.True(t, ran)
		assert.False(t, queue.HasPending())
	})
}
