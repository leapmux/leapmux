package cmd

import (
	"context"
	"time"

	"github.com/coder/quartz"
)

// withClockTimeout returns a context canceled after d on clock. Using
// clock.AfterFunc instead of context.WithTimeout lets tests drive replay
// timeouts deterministically with quartz.Mock.
func withClockTimeout(parent context.Context, clock quartz.Clock, d time.Duration, tag string) (context.Context, context.CancelFunc) {
	return withClockTimeoutCause(parent, clock, d, tag, context.DeadlineExceeded)
}

// withClockTimeoutCause cancels the local wait and its pending RPCs without
// shortening the deadline sent to the Worker. Connect truncates wire timeouts
// to milliseconds, so a shared deadline can expire on the Worker first and
// turn a local timeout into a remote failure.
func withClockTimeoutCause(parent context.Context, clock quartz.Clock, d time.Duration, tag string, cause error) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return parent, func() {}
	}
	if clock == nil {
		clock = quartz.NewReal()
	}
	ctx, cancel := context.WithCancelCause(parent)
	timer := clock.AfterFunc(d, func() {
		cancel(cause)
	}, tag)
	return ctx, func() {
		timer.Stop(tag)
		cancel(nil)
	}
}
