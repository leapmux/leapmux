package sshworker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

type blockingCloseStdin struct {
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
	closed    atomic.Bool
}

func newBlockingCloseStdin() *blockingCloseStdin {
	return &blockingCloseStdin{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (b *blockingCloseStdin) Write(p []byte) (int, error) { return len(p), nil }

func (b *blockingCloseStdin) Close() error {
	b.enterOnce.Do(func() {
		close(b.entered)
		<-b.release
	})
	b.closed.Store(true)
	return nil
}

func TestCancelDetachWaitsForInFlightCallback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		attach func(ctx context.Context, stdin *blockingCloseStdin) func()
	}{
		{
			name: "SingleSession.AttachContext",
			attach: func(ctx context.Context, stdin *blockingCloseStdin) func() {
				sess := &SingleSession{proc: &BridgeProcess{Stdin: stdin}}
				return sess.AttachContext(ctx)
			},
		},
		{
			name: "attachLiveBridgeAttemptCancel",
			attach: func(ctx context.Context, stdin *blockingCloseStdin) func() {
				live := &liveBridge{proc: &BridgeProcess{Stdin: stdin}}
				return attachLiveBridgeAttemptCancel(ctx, live)
			},
		},
		{
			name: "attachBridgeProcessAttemptCancel",
			attach: func(ctx context.Context, stdin *blockingCloseStdin) func() {
				proc := &BridgeProcess{Stdin: stdin}
				return attachBridgeProcessAttemptCancel(ctx, proc)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			testCtx := testutil.DeadlineContext(t)
			ctx, cancel := context.WithCancel(context.Background())
			stdin := newBlockingCloseStdin()

			detach := tc.attach(ctx, stdin)
			cancel()

			// Wait until the AfterFunc callback is actively inside proc.Close().
			select {
			case <-stdin.entered:
			case <-testCtx.Done():
				t.Fatal("timed out waiting for cancel callback to enter Close")
			}

			detachDone := make(chan struct{})
			go func() {
				defer close(detachDone)
				detach()
			}()

			// Confirm detach blocks while the cancel callback is still running.
			select {
			case <-detachDone:
				close(stdin.release)
				t.Fatal("detach returned while cancel callback was still executing Close")
			case <-time.After(50 * time.Millisecond):
			}

			// Releasing the callback must unblock detach, and Close must have completed.
			close(stdin.release)
			select {
			case <-detachDone:
			case <-testCtx.Done():
				t.Fatal("timed out waiting for detach to finish after releasing callback")
			}
			assert.True(t, stdin.closed.Load())

			// Calling detach a second time must be a safe no-op.
			detach()
		})
	}
}

func TestCancelDetachNeverRunsCallbackAfterDetachReturns(t *testing.T) {
	t.Parallel()

	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		var (
			detached       atomic.Bool
			ranAfterDetach atomic.Bool
			closeCalled    atomic.Bool
			stdin          = &recordingCloseStdin{onClose: func() {
				if detached.Load() {
					ranAfterDetach.Store(true)
				}
				closeCalled.Store(true)
			}}
		)
		proc := &BridgeProcess{Stdin: stdin}
		detach := attachBridgeProcessAttemptCancel(ctx, proc)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			cancel()
		}()
		go func() {
			defer wg.Done()
			<-start
			detach()
			detached.Store(true)
		}()
		close(start)
		wg.Wait()

		require.False(t, ranAfterDetach.Load(), "cancel callback ran after detach returned")
		_ = closeCalled.Load()
	}
}

type recordingCloseStdin struct {
	onClose func()
}

func (*recordingCloseStdin) Write(p []byte) (int, error) { return len(p), nil }

func (r *recordingCloseStdin) Close() error {
	if r.onClose != nil {
		r.onClose()
	}
	return nil
}

func TestAttachDetachableCancelEdgeCases(t *testing.T) {
	t.Parallel()

	// Nil context and nil callback return safe no-op detach functions.
	var nilCtx context.Context
	attachDetachableCancel(nilCtx, func() { t.Fatal("must not run on nil ctx") })()
	ctx, cancel := context.WithCancel(context.Background())
	attachDetachableCancel(ctx, nil)()
	cancel()

	// Detach before cancel prevents callback from running.
	ctx2, cancel2 := context.WithCancel(context.Background())
	var ran atomic.Bool
	detach := attachDetachableCancel(ctx2, func() { ran.Store(true) })
	detach()
	detach()
	cancel2()
	assert.False(t, ran.Load())

	// Already-canceled context invokes callback and detach waits for completion.
	ctx3, cancel3 := context.WithCancel(context.Background())
	cancel3()
	entered := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool
	detach3 := attachDetachableCancel(ctx3, func() {
		close(entered)
		<-release
		finished.Store(true)
	})
	testCtx := testutil.DeadlineContext(t)
	select {
	case <-entered:
	case <-testCtx.Done():
		t.Fatal("timed out waiting for already-canceled callback")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		detach3()
	}()
	select {
	case <-done:
		close(release)
		t.Fatal("detach returned before already-canceled callback finished")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-testCtx.Done():
		t.Fatal("timed out waiting for detach")
	}
	assert.True(t, finished.Load())
}
