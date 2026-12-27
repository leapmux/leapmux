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

// coalescingStreamCtrl forwards snapshot-replacement client frames (such as
// WatchEvents interest revisions) and cancellation through one sender loop.
// Only the latest frame is retained when the sender is busy.
type coalescingStreamCtrl struct {
	ch    streamChannel
	reqID uint64

	mu         sync.Mutex
	pending    []byte
	pendingSet bool
	wake       chan struct{}
	closed     bool
	done       chan struct{}
}

func newCoalescingStreamCtrl(ch streamChannel, reqID uint64) *coalescingStreamCtrl {
	controller := &coalescingStreamCtrl{
		ch:    ch,
		reqID: reqID,
		wake:  make(chan struct{}, 1),
		done:  make(chan struct{}),
	}
	go controller.loop()
	return controller
}

func (controller *coalescingStreamCtrl) loop() {
	defer close(controller.done)
	defer func() {
		controller.mu.Lock()
		controller.closed = true
		controller.pending, controller.pendingSet = nil, false
		controller.mu.Unlock()
	}()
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
			cancelRemoteStream(ctx, controller.ch, controller.reqID)
			return
		}
		select {
		case <-controller.wake:
		case <-ctx.Done():
			return
		}
	}
}

// OnClientFrame replaces the pending snapshot without waiting for transport writes.
func (controller *coalescingStreamCtrl) OnClientFrame(payload []byte) {
	controller.mu.Lock()
	if controller.closed || controller.ch.Context().Err() != nil {
		controller.mu.Unlock()
		return
	}
	controller.pending = append([]byte(nil), payload...)
	controller.pendingSet = true
	controller.mu.Unlock()
	notifyWake(controller.wake)
}

func (controller *coalescingStreamCtrl) OnCancel() {
	controller.mu.Lock()
	controller.closed = true
	controller.mu.Unlock()
	notifyWake(controller.wake)
}

// orderedStreamCtrl forwards incremental client frames in strict FIFO order
// within fixed frame-count and byte-size caps, backed by a fixed ring buffer so
// sustained streaming never reallocates the queue slice.
//
// Callers (channel.StreamInbox) transfer ownership of payload to OnClientFrame.
type orderedStreamCtrl struct {
	ch      streamChannel
	reqID   uint64
	onError func(error)
	errOnce sync.Once

	mu          sync.Mutex
	ring        [channelwire.ExecMaxOrderedRelayFrames][]byte
	head        int
	count       int
	queuedBytes int
	wake        chan struct{}
	closed      bool
	done        chan struct{}
}

func newOrderedStreamCtrl(ch streamChannel, reqID uint64, onError func(error)) *orderedStreamCtrl {
	controller := &orderedStreamCtrl{
		ch:      ch,
		reqID:   reqID,
		onError: onError,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go controller.loop()
	return controller
}

func (controller *orderedStreamCtrl) clearRingLocked() {
	for i := range controller.count {
		controller.ring[(controller.head+i)%len(controller.ring)] = nil
	}
	controller.head = 0
	controller.count = 0
	controller.queuedBytes = 0
}

func (controller *orderedStreamCtrl) loop() {
	defer close(controller.done)
	defer func() {
		controller.mu.Lock()
		controller.closed = true
		controller.clearRingLocked()
		controller.mu.Unlock()
	}()
	ctx := controller.ch.Context()
	for {
		controller.mu.Lock()
		if controller.closed {
			controller.clearRingLocked()
			controller.mu.Unlock()
			cancelRemoteStream(ctx, controller.ch, controller.reqID)
			return
		}
		if controller.count == 0 {
			controller.mu.Unlock()
			select {
			case <-controller.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		payload := controller.ring[controller.head]
		controller.ring[controller.head] = nil
		controller.head = (controller.head + 1) % len(controller.ring)
		controller.count--
		controller.queuedBytes -= len(payload)
		controller.mu.Unlock()

		if ctx.Err() != nil {
			return
		}
		if err := controller.ch.SendStreamRequest(ctx, controller.reqID, payload); err != nil {
			if ctx.Err() == nil {
				controller.mu.Lock()
				controller.closed = true
				controller.clearRingLocked()
				controller.mu.Unlock()
				controller.reportError(err)
			}
			return
		}
	}
}

// OnClientFrame enqueues payload in strict FIFO order without copying (StreamInbox
// already cloned payload) and fails the stream via onError on overflow.
func (controller *orderedStreamCtrl) OnClientFrame(payload []byte) {
	controller.mu.Lock()
	if controller.closed || controller.ch.Context().Err() != nil {
		controller.mu.Unlock()
		return
	}
	if controller.count >= len(controller.ring) ||
		len(payload) > contracts.MaxMessageSize ||
		controller.queuedBytes > contracts.MaxMessageSize-len(payload) {
		controller.closed = true
		controller.clearRingLocked()
		controller.mu.Unlock()
		notifyWake(controller.wake)
		controller.reportError(errStreamQueueOverflow)
		return
	}
	tail := (controller.head + controller.count) % len(controller.ring)
	controller.ring[tail] = payload
	controller.count++
	controller.queuedBytes += len(payload)
	controller.mu.Unlock()
	notifyWake(controller.wake)
}

func (controller *orderedStreamCtrl) OnCancel() {
	controller.mu.Lock()
	controller.closed = true
	controller.clearRingLocked()
	controller.mu.Unlock()
	notifyWake(controller.wake)
}

func (controller *orderedStreamCtrl) reportError(err error) {
	if controller.onError == nil {
		return
	}
	controller.errOnce.Do(func() {
		controller.onError(err)
	})
}

func cancelRemoteStream(ctx context.Context, ch streamChannel, reqID uint64) {
	if ctx.Err() != nil {
		return
	}
	if err := ch.CancelStream(ctx, reqID); err != nil {
		slog.Debug("cross-worker stream cancel failed", "correlation_id", reqID, "error", err)
	}
}

func notifyWake(wake chan struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}
