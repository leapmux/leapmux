package crossworker

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
)

var errStreamQueueOverflow = errors.New("cross-worker stream input queue overflow")

type streamChannel interface {
	Context() context.Context
	SendStreamRequest(context.Context, uint64, []byte) error
	CancelStream(context.Context, uint64) error
}

// crossWorkerStreamCtrl forwards client frames and cancellation through one
// sender loop. Both callbacks return without waiting for transport writes.
// In coalescing mode (ordered == false), only the latest frame is retained.
// In ordered mode (ordered == true), frames are forwarded in strict FIFO order
// within fixed frame-count and byte-size caps.
type crossWorkerStreamCtrl struct {
	ch      streamChannel
	reqID   uint64
	ordered bool
	onError func(error)
	errOnce sync.Once

	mu          sync.Mutex
	pending     []byte
	pendingSet  bool
	queue       [][]byte
	queuedBytes int
	wake        chan struct{}
	closed      bool
	done        chan struct{}
}

func newCrossWorkerStreamCtrl(ch streamChannel, reqID uint64) *crossWorkerStreamCtrl {
	controller := &crossWorkerStreamCtrl{
		ch: ch, reqID: reqID, wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	go controller.loop()
	return controller
}

func newOrderedCrossWorkerStreamCtrl(ch streamChannel, reqID uint64, onError func(error)) *crossWorkerStreamCtrl {
	controller := &crossWorkerStreamCtrl{
		ch:      ch,
		reqID:   reqID,
		ordered: true,
		onError: onError,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go controller.loop()
	return controller
}

func (controller *crossWorkerStreamCtrl) loop() {
	defer close(controller.done)
	defer func() {
		controller.mu.Lock()
		controller.closed = true
		controller.pending, controller.pendingSet = nil, false
		controller.queue, controller.queuedBytes = nil, 0
		controller.mu.Unlock()
	}()
	if controller.ordered {
		controller.loopOrdered()
		return
	}
	ctx := controller.ch.Context()
	for {
		controller.mu.Lock()
		payload, pending, closed := controller.pending, controller.pendingSet, controller.closed
		controller.pending, controller.pendingSet = nil, false
		controller.mu.Unlock()

		if ctx.Err() != nil {
			return
		}
		if pending {
			if err := controller.ch.SendStreamRequest(ctx, controller.reqID, payload); err != nil && ctx.Err() == nil {
				slog.Warn("cross-worker stream update failed", "correlation_id", controller.reqID, "error", err)
			}
		}
		if closed {
			if ctx.Err() == nil {
				if err := controller.ch.CancelStream(ctx, controller.reqID); err != nil {
					slog.Debug("cross-worker stream cancel failed", "correlation_id", controller.reqID, "error", err)
				}
			}
			return
		}
		select {
		case <-controller.wake:
		case <-ctx.Done():
			return
		}
	}
}

func (controller *crossWorkerStreamCtrl) loopOrdered() {
	ctx := controller.ch.Context()
	for {
		controller.mu.Lock()
		if controller.closed {
			controller.queue, controller.queuedBytes = nil, 0
			controller.mu.Unlock()
			if ctx.Err() == nil {
				if err := controller.ch.CancelStream(ctx, controller.reqID); err != nil {
					slog.Debug("cross-worker stream cancel failed", "correlation_id", controller.reqID, "error", err)
				}
			}
			return
		}
		if len(controller.queue) == 0 {
			controller.mu.Unlock()
			select {
			case <-controller.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		payload := controller.queue[0]
		controller.queue[0] = nil
		controller.queue = controller.queue[1:]
		controller.queuedBytes -= len(payload)
		if len(controller.queue) == 0 {
			controller.queue = nil
		}
		controller.mu.Unlock()

		if ctx.Err() != nil {
			return
		}
		if err := controller.ch.SendStreamRequest(ctx, controller.reqID, payload); err != nil {
			if ctx.Err() == nil {
				controller.mu.Lock()
				controller.closed = true
				controller.queue, controller.queuedBytes = nil, 0
				controller.mu.Unlock()
				controller.reportError(err)
			}
			return
		}
	}
}

// OnClientFrame queues a copy of payload in ordered mode (failing the stream on
// overflow), or replaces the pending snapshot in coalescing mode.
func (controller *crossWorkerStreamCtrl) OnClientFrame(payload []byte) {
	controller.mu.Lock()
	if controller.closed || controller.ch.Context().Err() != nil {
		controller.mu.Unlock()
		return
	}
	if controller.ordered {
		if len(controller.queue) >= channelwire.ExecMaxOrderedRelayFrames ||
			len(payload) > contracts.MaxMessageSize ||
			controller.queuedBytes > contracts.MaxMessageSize-len(payload) {
			controller.closed = true
			controller.queue, controller.queuedBytes = nil, 0
			controller.mu.Unlock()
			controller.notify()
			controller.reportError(errStreamQueueOverflow)
			return
		}
		controller.queue = append(controller.queue, append([]byte(nil), payload...))
		controller.queuedBytes += len(payload)
		controller.mu.Unlock()
		controller.notify()
		return
	}
	controller.pending = append([]byte(nil), payload...)
	controller.pendingSet = true
	controller.mu.Unlock()
	controller.notify()
}

func (controller *crossWorkerStreamCtrl) OnCancel() {
	controller.mu.Lock()
	controller.closed = true
	if controller.ordered {
		controller.queue, controller.queuedBytes = nil, 0
	}
	controller.mu.Unlock()
	controller.notify()
}

func (controller *crossWorkerStreamCtrl) reportError(err error) {
	if controller.onError == nil {
		return
	}
	controller.errOnce.Do(func() {
		controller.onError(err)
	})
}

func (controller *crossWorkerStreamCtrl) notify() {
	select {
	case controller.wake <- struct{}{}:
	default:
	}
}
