package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/sendq"
)

// liveQueueDepth is the steady-state per-subscriber queue frame limit.
const liveQueueDepth = 64

var (
	errSubscriberSlow = errors.New("service: user-events subscriber too slow")
	errQueueClosed    = errors.New("service: user-events queue closed")
)

// marshaledUserEvent memoizes proto marshaling and reference-counted pool
// residency for a WatchUserEvent frame.
type marshaledUserEvent struct {
	event        *leapmuxv1.WatchUserEvent
	deltaDomains syncbus.DomainMask

	once    sync.Once
	bytes   []byte
	err     error
	size    int64
	holders atomic.Int32
}

func deltaDomainsOf(evt *leapmuxv1.WatchUserEvent) syncbus.DomainMask {
	d := evt.GetDelta()
	// Every compact frame establishes the base of a later patch, even in a mixed delta.
	if d == nil || d.LayoutSync != nil {
		return 0
	}
	var mask syncbus.DomainMask
	if d.GetWorkspaces() != nil {
		mask |= syncbus.DomainWorkspaces
	}
	if d.GetSections() != nil {
		mask |= syncbus.DomainSections
	}
	if d.GetLayout() != nil {
		mask |= syncbus.DomainLayout
	}
	if d.GetUserSettings() != nil {
		mask |= syncbus.DomainUserSettings
	}
	if d.GetWorkers() != nil {
		mask |= syncbus.DomainWorkers
	}
	return mask
}

func newMarshaledUserEvent(evt *leapmuxv1.WatchUserEvent) *marshaledUserEvent {
	return &marshaledUserEvent{
		event:        evt,
		deltaDomains: deltaDomainsOf(evt),
	}
}

func (m *marshaledUserEvent) marshal() {
	m.once.Do(func() {
		if m.event == nil {
			m.size = 1
			return
		}
		m.bytes, m.err = proto.Marshal(m.event)
		// Drop the Go protobuf graph once serialized so queued frames hold only
		// their wire bytes instead of retaining both representations in RAM.
		m.event = nil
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
	return int64(contracts.LengthPrefixBytes + len(m.bytes))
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

// queueRefusal is the error of a refused live frame. It states the limit that
// refused it.
type queueRefusal struct {
	bound dropBound
}

func (r queueRefusal) Error() string {
	return fmt.Sprintf("%s (limit=%s)", errSubscriberSlow, r.bound.Label())
}

func (r queueRefusal) Unwrap() error { return errSubscriberSlow }

func refuseLiveFrame(ctx context.Context, bound dropBound) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return queueRefusal{bound: bound}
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

// subscriberQueue limits one /ws/userevents subscriber's memory against the
// Hub's shared sendq.Pool for both opening bootstrap frames and steady-state
// live deltas, coalescing superseded full-domain UserSyncDelta frames in place.
type subscriberQueue struct {
	mu        sync.Mutex
	closed    bool
	pending   []*marshaledUserEvent
	notify    chan struct{}
	bootstrap *marshaledUserEvent
	member    *sendq.SharedMember
}

func newSubscriberQueue(pool *sendq.Pool, evict func(error)) *subscriberQueue {
	return &subscriberQueue{
		notify: make(chan struct{}, 1),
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
	switch q.admitLocked(evt, size) {
	case sendq.Admitted:
		q.bootstrap = evt
		return bootstrapAdmitted
	case sendq.Unfittable:
		return bootstrapUnfittable
	default:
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

func (q *subscriberQueue) signalLocked() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *subscriberQueue) Send(ctx context.Context, evt *marshaledUserEvent) error {
	size := evt.Size()
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return errQueueClosed
	}
	// Drop any queued full-state UserSyncDelta whose domains are completely
	// superseded by evt BEFORE admitting evt so a burst of rapid mutations does
	// not accumulate stale full-account snapshots in RAM or evict slow readers.
	if evt.deltaDomains != 0 && len(q.pending) > 0 {
		kept := q.pending[:0]
		for _, old := range q.pending {
			if old.deltaDomains != 0 && (old.deltaDomains&^evt.deltaDomains) == 0 {
				q.dropLocked(old)
				continue
			}
			kept = append(kept, old)
		}
		for i := len(kept); i < len(q.pending); i++ {
			q.pending[i] = nil
		}
		q.pending = kept
	}
	if len(q.pending) >= liveQueueDepth {
		q.mu.Unlock()
		return refuseLiveFrame(ctx, dropBoundFrames)
	}
	if outcome := q.admitLocked(evt, size); outcome != sendq.Admitted {
		q.mu.Unlock()
		return refuseLiveFrame(ctx, dropBoundFor(outcome))
	}
	q.pending = append(q.pending, evt)
	q.signalLocked()
	q.mu.Unlock()
	return nil
}

func (q *subscriberQueue) Next(ctx context.Context) (*marshaledUserEvent, bool) {
	for {
		q.mu.Lock()
		if len(q.pending) > 0 {
			evt := q.pending[0]
			copy(q.pending, q.pending[1:])
			q.pending[len(q.pending)-1] = nil
			q.pending = q.pending[:len(q.pending)-1]
			q.dropLocked(evt)
			if len(q.pending) > 0 {
				q.signalLocked()
			}
			q.mu.Unlock()
			return evt, true
		}
		if q.closed {
			q.mu.Unlock()
			return nil, false
		}
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, false
		case <-q.notify:
		}
	}
}

func (q *subscriberQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.releaseBootstrapLocked()
	for i, evt := range q.pending {
		q.dropLocked(evt)
		q.pending[i] = nil
	}
	q.pending = nil
	q.signalLocked()
	q.member.Detach()
}
