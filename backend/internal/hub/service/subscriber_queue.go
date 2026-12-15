package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/metrics"
	"github.com/leapmux/leapmux/internal/sendq"
)

// liveQueueDepth is the steady-state bounded channel depth per subscriber.
const liveQueueDepth = 64

var (
	errSubscriberSlow = errors.New("service: user-events subscriber too slow")
	errQueueClosed    = errors.New("service: user-events queue closed")
)

// marshaledUserEvent memoizes proto marshaling and reference-counted pool
// residency for a WatchUserEvent frame.
type marshaledUserEvent struct {
	event *leapmuxv1.WatchUserEvent

	once    sync.Once
	bytes   []byte
	err     error
	size    int64
	holders atomic.Int32
}

func newMarshaledUserEvent(evt *leapmuxv1.WatchUserEvent) *marshaledUserEvent {
	return &marshaledUserEvent{event: evt}
}

func (m *marshaledUserEvent) marshal() {
	m.once.Do(func() {
		if m.event == nil {
			m.size = 1
			return
		}
		m.bytes, m.err = proto.Marshal(m.event)
		n := max(int64(len(m.bytes)), 1)
		m.size = n * config.UserEventsResidentFactor
	})
}

func (m *marshaledUserEvent) Bytes() ([]byte, error) {
	m.marshal()
	return m.bytes, m.err
}

func (m *marshaledUserEvent) WireSize() int64 {
	m.marshal()
	return int64(len(m.bytes))
}

func (m *marshaledUserEvent) Size() int64 {
	m.marshal()
	return m.size
}

func (m *marshaledUserEvent) Retain() int64 {
	if m.holders.Add(1) == 1 {
		return m.Size()
	}
	return 0
}

func (m *marshaledUserEvent) Release() int64 {
	if m.holders.Add(-1) == 0 {
		return m.Size()
	}
	return 0
}

type dropPhase int

const (
	dropPhaseBootstrap dropPhase = iota
	dropPhaseLive
)

func (p dropPhase) Label() string {
	switch p {
	case dropPhaseBootstrap:
		return "bootstrap"
	case dropPhaseLive:
		return "live"
	}
	return "unknown"
}

type dropBound int

const (
	dropBoundFrames dropBound = iota
	dropBoundBytes
	dropBoundCapacity
)

func (b dropBound) Label() string {
	switch b {
	case dropBoundFrames:
		return "frames"
	case dropBoundBytes:
		return "bytes"
	case dropBoundCapacity:
		return "capacity"
	}
	return "unknown"
}

type queueRefusal struct {
	phase dropPhase
	bound dropBound
}

func (r queueRefusal) Error() string {
	return fmt.Sprintf("%s (phase=%s, bound=%s)", errSubscriberSlow, r.phase.Label(), r.bound.Label())
}

func (r queueRefusal) Unwrap() error { return errSubscriberSlow }

func refuseFrame(phase dropPhase, bound dropBound) queueRefusal {
	metrics.UserEventsFramesDroppedTotal.WithLabelValues(phase.Label(), bound.Label()).Inc()
	return queueRefusal{phase: phase, bound: bound}
}

func refuseLiveFrame(ctx context.Context, bound dropBound) error {
	refusal := refuseFrame(dropPhaseLive, bound)
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return refusal
	}
}

func dropBoundFor(outcome sendq.AdmitOutcome) dropBound {
	if outcome == sendq.Unfittable {
		return dropBoundCapacity
	}
	return dropBoundBytes
}

type bootstrapAdmission int

const (
	bootstrapAdmitted bootstrapAdmission = iota
	bootstrapPoolFull
	bootstrapUnfittable
	bootstrapNotAdmissible
)

// subscriberQueue bounds one /ws/userevents subscriber's memory against the
// Hub's shared sendq.Pool for both opening bootstrap frames and steady-state
// live deltas.
type subscriberQueue struct {
	mu        sync.Mutex
	closed    bool
	live      chan *marshaledUserEvent
	bootstrap *marshaledUserEvent
	member    *sendq.SharedMember
}

func newSubscriberQueue(pool *sendq.Pool, evict func(error) bool) *subscriberQueue {
	return &subscriberQueue{
		live:   make(chan *marshaledUserEvent, liveQueueDepth),
		member: pool.AttachShared(evict),
	}
}

func (q *subscriberQueue) admitLocked(evt *marshaledUserEvent, size int64) sendq.AdmitOutcome {
	outcome := q.member.Admit(size, evt.Retain())
	if outcome != sendq.Admitted {
		q.forgo(evt)
	}
	return outcome
}

func (q *subscriberQueue) forgo(evt *marshaledUserEvent) {
	if freed := evt.Release(); freed != 0 {
		q.member.Release(0, freed)
	}
}

func (q *subscriberQueue) dropLocked(evt *marshaledUserEvent) {
	q.member.Release(evt.Size(), evt.Release())
}

func (q *subscriberQueue) AdmitBootstrap(evt *marshaledUserEvent) bootstrapAdmission {
	size := evt.Size()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.bootstrap != nil {
		return bootstrapNotAdmissible
	}
	switch outcome := q.admitLocked(evt, size); outcome {
	case sendq.Admitted:
		q.bootstrap = evt
		return bootstrapAdmitted
	case sendq.Unfittable:
		_ = refuseFrame(dropPhaseBootstrap, dropBoundFor(outcome))
		return bootstrapUnfittable
	default:
		_ = refuseFrame(dropPhaseBootstrap, dropBoundFor(outcome))
		return bootstrapPoolFull
	}
}

func (q *subscriberQueue) BootstrapSent() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.releaseBootstrapLocked()
}

func (q *subscriberQueue) releaseBootstrapLocked() {
	if q.bootstrap == nil {
		return
	}
	evt := q.bootstrap
	q.bootstrap = nil
	q.dropLocked(evt)
}

func (q *subscriberQueue) Send(ctx context.Context, evt *marshaledUserEvent) error {
	size := evt.Size()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return errQueueClosed
	}
	if outcome := q.admitLocked(evt, size); outcome != sendq.Admitted {
		q.mu.Unlock()
		return refuseLiveFrame(ctx, dropBoundFor(outcome))
	}
	select {
	case q.live <- evt:
		q.mu.Unlock()
		return nil
	default:
	}
	q.dropLocked(evt)
	q.mu.Unlock()
	return refuseLiveFrame(ctx, dropBoundFrames)
}

func (q *subscriberQueue) Next(ctx context.Context) (*marshaledUserEvent, bool) {
	select {
	case <-ctx.Done():
		return nil, false
	case evt := <-q.live:
		q.mu.Lock()
		q.dropLocked(evt)
		q.mu.Unlock()
		return evt, true
	}
}

func (q *subscriberQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.releaseBootstrapLocked()
	for {
		select {
		case evt := <-q.live:
			q.dropLocked(evt)
		default:
			q.member.Detach()
			return
		}
	}
}
