package service

import (
	"context"
	"time"

	"github.com/leapmux/leapmux/util/drain"
)

const (
	// BackgroundMailTimeout limits one background mail task, an SMTP exchange included.
	BackgroundMailTimeout = 30 * time.Second
	// BackgroundMailJoinTimeout is how long a shutdown waits for the tasks that run. It
	// is one complete task and a margin for scheduling.
	BackgroundMailJoinTimeout = BackgroundMailTimeout + 2*time.Second
)

// backgroundMail runs mail work whose result the caller of the request never sees. The
// zero value is ready to use.
//
// A task has its own deadline and ignores the end of the request, so a client that
// disconnects does not lose the email. The owner counts the tasks, and the Hub joins
// them at shutdown: an exit during a task would lose its email.
type backgroundMail struct{ running drain.Counter }

func (m *backgroundMail) start(ctx context.Context, task func(ctx context.Context)) {
	taskCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), BackgroundMailTimeout)
	m.running.Add()
	go func() {
		defer m.running.Done()
		defer cancel()
		task(taskCtx)
	}()
}

// Wait joins the tasks that run, within the caller's shutdown budget.
func (m *backgroundMail) Wait(timeout time.Duration, warnMsg string) bool {
	return m.running.Wait(timeout, warnMsg)
}
