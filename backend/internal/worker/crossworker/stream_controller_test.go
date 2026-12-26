package crossworker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
)

func TestStreamControllerCancellationDoesNotWaitForTheSender(t *testing.T) {
	controller := &crossWorkerStreamCtrl{
		wake: make(chan struct{}, 1), done: make(chan struct{}), closed: true,
	}
	// The sender observed closure but still holds its final transport operation.
	finishSend := sync.OnceFunc(func() { close(controller.done) })
	t.Cleanup(finishSend)
	returned := make(chan struct{})
	go func() { controller.OnCancel(); close(returned) }()
	select {
	case <-returned:
	case <-time.After(time.Second):
		finishSend()
		<-returned
		t.Fatal("cancellation waited for the sender and prevented its caller from closing the channel")
	}
}

type heldStreamChannel struct {
	ctx      context.Context
	started  chan struct{}
	proceed  chan struct{}
	start    sync.Once
	mu       sync.Mutex
	frames   []string
	ids      []uint64
	writeErr error
}

func (transport *heldStreamChannel) Context() context.Context { return transport.ctx }

func (transport *heldStreamChannel) SendStreamRequest(ctx context.Context, id uint64, payload []byte) error {
	transport.start.Do(func() { close(transport.started) })
	select {
	case <-transport.proceed:
	case <-ctx.Done():
		return ctx.Err()
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	transport.frames = append(transport.frames, "update:"+string(payload))
	transport.ids = append(transport.ids, id)
	return transport.writeErr
}

func (transport *heldStreamChannel) CancelStream(_ context.Context, id uint64) error {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	transport.frames = append(transport.frames, "cancel")
	transport.ids = append(transport.ids, id)
	return transport.writeErr
}

func TestStreamControllerSendsTheLastRevisionBeforeCancel(t *testing.T) {
	for _, failWrites := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "write failure"}[failWrites], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
			if failWrites {
				transport.writeErr = errors.New("send failed")
			}
			controller := newCrossWorkerStreamCtrl(transport, 7)
			controller.OnClientFrame([]byte("first"))
			<-transport.started
			controller.OnClientFrame([]byte("superseded"))
			last := []byte("last")
			controller.OnClientFrame(last)
			last[0] = 'x'
			var callers sync.WaitGroup
			for range 8 {
				callers.Go(controller.OnCancel)
			}
			returned := make(chan struct{})
			go func() { callers.Wait(); close(returned) }()
			select {
			case <-returned:
			case <-time.After(time.Second):
				cancel()
				<-returned
				t.Fatal("cancellation waited for a transport write")
			}
			controller.OnClientFrame([]byte("too late"))
			close(transport.proceed)
			select {
			case <-controller.done:
			case <-time.After(time.Second):
				t.Fatal("the stream sender did not stop after cancellation")
			}
			require.Equal(t, []string{"update:first", "update:last", "cancel"}, transport.frames)
			require.Equal(t, []uint64{7, 7, 7}, transport.ids)
		})
	}
}

func TestStreamControllerPreservesEmptyRevisionsAndStopsWithTheChannel(t *testing.T) {
	for _, closeChannel := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty revision", true: "channel closes during send"}[closeChannel], func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
			controller := newCrossWorkerStreamCtrl(transport, 0)
			controller.OnClientFrame(nil)
			select {
			case <-transport.started:
			case <-time.After(time.Second):
				t.Fatal("the stream sender discarded an empty revision")
			}
			if closeChannel {
				cancel()
			} else {
				close(transport.proceed)
				controller.OnCancel()
			}
			select {
			case <-controller.done:
			case <-time.After(time.Second):
				t.Fatal("the stream sender did not stop")
			}
			controller.OnClientFrame([]byte("after completion"))
			controller.OnCancel()
			if closeChannel {
				require.Empty(t, transport.frames)
			} else {
				require.Equal(t, []string{"update:", "cancel"}, transport.frames)
				require.Equal(t, []uint64{0, 0}, transport.ids)
			}
		})
	}
}

func TestStreamControllerOrderedFIFOAndCaps(t *testing.T) {
	t.Parallel()

	t.Run("strict FIFO order", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
		errCh := make(chan error, 1)
		controller := newOrderedCrossWorkerStreamCtrl(transport, 11, func(err error) {
			errCh <- err
		})

		first := []byte("a")
		second := []byte("b")
		third := []byte("c")
		controller.OnClientFrame(first)
		<-transport.started
		controller.OnClientFrame(second)
		controller.OnClientFrame(third)
		// Mutate caller slices after enqueue to confirm copies were retained.
		second[0] = 'X'
		third[0] = 'Y'

		close(transport.proceed)
		require.Eventually(t, func() bool {
			transport.mu.Lock()
			defer transport.mu.Unlock()
			return len(transport.frames) == 3
		}, time.Second, 5*time.Millisecond)
		controller.OnCancel()
		select {
		case <-controller.done:
		case <-time.After(time.Second):
			t.Fatal("ordered controller did not stop after OnCancel")
		}
		transport.mu.Lock()
		assert.Equal(t, []string{"update:a", "update:b", "update:c", "cancel"}, transport.frames)
		assert.Equal(t, []uint64{11, 11, 11, 11}, transport.ids)
		transport.mu.Unlock()
		assert.Empty(t, errCh)
	})

	t.Run("frame count cap overflows without blocking", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
		errCh := make(chan error, 1)
		controller := newOrderedCrossWorkerStreamCtrl(transport, 12, func(err error) {
			errCh <- err
		})

		controller.OnClientFrame([]byte("inflight"))
		<-transport.started
		for range channelwire.ExecMaxOrderedRelayFrames {
			controller.OnClientFrame([]byte("q"))
		}
		assert.Empty(t, errCh)

		controller.OnClientFrame([]byte("overflow"))
		select {
		case err := <-errCh:
			require.ErrorIs(t, err, errStreamQueueOverflow)
		case <-time.After(time.Second):
			t.Fatal("overflow did not invoke onError")
		}

		close(transport.proceed)
		select {
		case <-controller.done:
		case <-time.After(time.Second):
			t.Fatal("ordered controller did not stop after overflow")
		}
		transport.mu.Lock()
		assert.Equal(t, []string{"update:inflight", "cancel"}, transport.frames)
		transport.mu.Unlock()
	})

	t.Run("byte size cap overflows without blocking", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
		errCh := make(chan error, 1)
		controller := newOrderedCrossWorkerStreamCtrl(transport, 13, func(err error) {
			errCh <- err
		})

		controller.OnClientFrame([]byte("inflight"))
		<-transport.started
		half := make([]byte, contracts.MaxMessageSize/2+1)
		controller.OnClientFrame(half)
		assert.Empty(t, errCh)
		controller.OnClientFrame(half)

		select {
		case err := <-errCh:
			require.ErrorIs(t, err, errStreamQueueOverflow)
		case <-time.After(time.Second):
			t.Fatal("byte overflow did not invoke onError")
		}

		close(transport.proceed)
		select {
		case <-controller.done:
		case <-time.After(time.Second):
			t.Fatal("ordered controller did not stop after byte overflow")
		}
		transport.mu.Lock()
		assert.Equal(t, []string{"update:inflight", "cancel"}, transport.frames)
		transport.mu.Unlock()
	})
}

func TestStreamControllerOrderedSendErrorInvokesOnError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sendErr := errors.New("transport write failed")
	transport := &heldStreamChannel{
		ctx:      ctx,
		started:  make(chan struct{}),
		proceed:  make(chan struct{}),
		writeErr: sendErr,
	}
	errCh := make(chan error, 1)
	var controller *crossWorkerStreamCtrl
	controller = newOrderedCrossWorkerStreamCtrl(transport, 14, func(err error) {
		// Calling OnCancel from inside onError verifies controller.mu is not held.
		controller.OnCancel()
		errCh <- err
	})

	controller.OnClientFrame([]byte("first"))
	<-transport.started
	controller.OnClientFrame([]byte("second"))
	close(transport.proceed)

	select {
	case err := <-errCh:
		require.ErrorIs(t, err, sendErr)
	case <-time.After(time.Second):
		t.Fatal("SendStreamRequest error did not invoke onError")
	}
	select {
	case <-controller.done:
	case <-time.After(time.Second):
		t.Fatal("ordered controller did not exit after send error")
	}
	transport.mu.Lock()
	assert.Equal(t, []string{"update:first"}, transport.frames)
	transport.mu.Unlock()
}

func TestStreamControllerOrderedCancelDiscardsQueue(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	transport := &heldStreamChannel{ctx: ctx, started: make(chan struct{}), proceed: make(chan struct{})}
	controller := newOrderedCrossWorkerStreamCtrl(transport, 15, nil)

	controller.OnClientFrame([]byte("first"))
	<-transport.started
	controller.OnClientFrame([]byte("stale-1"))
	controller.OnClientFrame([]byte("stale-2"))

	returned := make(chan struct{})
	go func() {
		controller.OnCancel()
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("OnCancel blocked waiting on transport write")
	}

	close(transport.proceed)
	select {
	case <-controller.done:
	case <-time.After(time.Second):
		t.Fatal("ordered controller did not stop after cancel")
	}
	transport.mu.Lock()
	assert.Equal(t, []string{"update:first", "cancel"}, transport.frames)
	assert.Equal(t, []uint64{15, 15}, transport.ids)
	transport.mu.Unlock()
}
