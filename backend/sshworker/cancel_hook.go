package sshworker

import (
	"context"
	"sync"
)

// attachDetachableCancel runs onCancel when ctx ends unless the returned detach
// function stops it first. Once detach returns, onCancel is neither running nor
// able to run later. Calling detach multiple times is safe and idempotent.
func attachDetachableCancel(ctx context.Context, onCancel func()) (detach func()) {
	if ctx == nil || onCancel == nil {
		return func() {}
	}
	var (
		mu         sync.Mutex
		detached   bool
		started    bool
		done       = make(chan struct{})
		detachOnce sync.Once
	)
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		if detached {
			mu.Unlock()
			return
		}
		started = true
		mu.Unlock()
		defer close(done)
		onCancel()
	})
	return func() {
		detachOnce.Do(func() {
			if stop() {
				return
			}
			mu.Lock()
			detached = true
			waitForCallback := started
			mu.Unlock()
			if waitForCallback {
				<-done
			}
		})
	}
}
