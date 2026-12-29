package service

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// jumpingClock is a mock clock whose time jumps in both directions, as the clock of a machine does after a sleep and
// after a correction. quartz.Mock refuses to go back, and to pass a timer. So the timers stay with the mock, and the
// time that the code reads gets an offset. A timer therefore never fires because of a jump: Advance does that.
type jumpingClock struct {
	*quartz.Mock
	offset atomic.Int64
}

func newJumpingClock(t *testing.T) *jumpingClock {
	t.Helper()
	return &jumpingClock{Mock: testutil.NewQuartzMock(t)}
}

func (c *jumpingClock) jump(d time.Duration) { c.offset.Add(int64(d)) }

// advanceInSteps is Advance over any number of timers.
func (c *jumpingClock) advanceInSteps(t *testing.T, d time.Duration) {
	t.Helper()
	for d > 0 {
		step := d
		if next, armed := c.Peek(); armed {
			step = min(d, next)
		}
		c.Advance(step).MustWait(testutil.DeadlineContext(t))
		d -= step
	}
}

func (c *jumpingClock) Now(tags ...string) time.Time {
	return c.Mock.Now(tags...).Add(time.Duration(c.offset.Load()))
}

func (c *jumpingClock) Since(t time.Time, tags ...string) time.Duration {
	return c.Now(tags...).Sub(t)
}

func (c *jumpingClock) Until(t time.Time, tags ...string) time.Duration {
	return t.Sub(c.Now(tags...))
}

func TestJumpingClock(t *testing.T) {
	t.Parallel()
	clock := newJumpingClock(t)
	start := clock.Now()
	timer := clock.NewTimer(time.Minute)
	clock.jump(3 * 24 * time.Hour)
	assert.Equal(t, 72*time.Hour, clock.Since(start))
	clock.jump(-4 * 24 * time.Hour)
	assert.Equal(t, 24*time.Hour, clock.Until(start))
	select {
	case <-timer.C:
		assert.Fail(t, "a jump fires no timer")
	default:
	}
	clock.Advance(time.Minute).MustWait(testutil.DeadlineContext(t))
	assert.NotZero(t, testutil.Receive(t, timer.C, "the timer"))
}
