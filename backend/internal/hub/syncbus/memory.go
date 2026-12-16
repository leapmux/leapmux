package syncbus

import (
	"context"
	"sync"

	"github.com/leapmux/leapmux/internal/util/userid"
)

type memorySub struct {
	userID        string
	isAdmin       bool
	mu            sync.Mutex
	ch            chan Notification
	closed        bool
	stopAfterFunc func() bool
}

func (s *memorySub) deliver(note Notification) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case existing := <-s.ch:
		existing.Merge(note)
		s.ch <- existing
	default:
		s.ch <- note.Clone()
	}
}

// MemoryBroadcaster is the in-process coalescing SyncBroadcaster implementation.
// Each subscriber owns a 1-slot coalescing channel so slow readers merge bursts
// in place without dropping state domains or overflowing buffers.
type MemoryBroadcaster struct {
	mu     sync.RWMutex
	closed bool
	users  map[string]map[*memorySub]struct{}
	admins map[*memorySub]struct{}
	all    map[*memorySub]struct{}
}

var _ SyncBroadcaster = (*MemoryBroadcaster)(nil)

// NewMemoryBroadcaster constructs an empty in-process coalescing broadcaster.
func NewMemoryBroadcaster() *MemoryBroadcaster {
	return &MemoryBroadcaster{
		users:  make(map[string]map[*memorySub]struct{}),
		admins: make(map[*memorySub]struct{}),
		all:    make(map[*memorySub]struct{}),
	}
}

// Subscribe registers a coalescing subscriber for userID. When ctx is canceled,
// the returned channel is closed and the subscription is cleaned up automatically.
// Calling unsubscribe is idempotent.
func (b *MemoryBroadcaster) Subscribe(ctx context.Context, userID userid.UserID, isAdmin bool) (<-chan Notification, func()) {
	ch := make(chan Notification, 1)
	if userID.IsZero() {
		close(ch)
		return ch, func() {}
	}

	b.mu.Lock()
	if b.closed || ctx.Err() != nil {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}

	uid := userID.String()
	sub := &memorySub{
		userID:  uid,
		isAdmin: isAdmin,
		ch:      ch,
	}
	if b.users[uid] == nil {
		b.users[uid] = make(map[*memorySub]struct{})
	}
	b.users[uid][sub] = struct{}{}
	if isAdmin {
		b.admins[sub] = struct{}{}
	}
	b.all[sub] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.removeSub(sub)
		})
	}

	stop := context.AfterFunc(ctx, unsubscribe)
	sub.mu.Lock()
	if sub.closed {
		sub.mu.Unlock()
		stop()
	} else {
		sub.stopAfterFunc = stop
		sub.mu.Unlock()
	}

	return ch, unsubscribe
}

func (b *MemoryBroadcaster) removeSub(sub *memorySub) {
	var stop func() bool
	b.mu.Lock()
	if subs := b.users[sub.userID]; subs != nil {
		delete(subs, sub)
		if len(subs) == 0 {
			delete(b.users, sub.userID)
		}
	}
	if sub.isAdmin {
		delete(b.admins, sub)
	}
	delete(b.all, sub)
	sub.mu.Lock()
	if !sub.closed {
		sub.closed = true
		close(sub.ch)
	}
	stop = sub.stopAfterFunc
	sub.stopAfterFunc = nil
	sub.mu.Unlock()
	b.mu.Unlock()

	if stop != nil {
		stop()
	}
}

// Publish delivers note to every active subscriber of userID without blocking.
func (b *MemoryBroadcaster) Publish(userID userid.UserID, note Notification) {
	if userID.IsZero() {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for sub := range b.users[userID.String()] {
		sub.deliver(note)
	}
}

// PublishPresence delivers a latest-per-workspace presence update to userID.
func (b *MemoryBroadcaster) PublishPresence(userID userid.UserID, update PresenceNotification) {
	if userID.IsZero() || update.WorkspaceID == "" {
		return
	}
	b.Publish(userID, Notification{
		PresenceUpdates: map[string]PresenceNotification{
			update.WorkspaceID: update,
		},
	})
}

// PublishAdmins delivers note to every active admin subscriber without blocking.
func (b *MemoryBroadcaster) PublishAdmins(note Notification) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for sub := range b.admins {
		sub.deliver(note)
	}
}

// PublishAll delivers note to every active subscriber without blocking.
func (b *MemoryBroadcaster) PublishAll(note Notification) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for sub := range b.all {
		sub.deliver(note)
	}
}

// Close idempotently closes every active subscriber channel without emitting
// any spurious notification. Subsequent Subscribe calls return a closed channel.
func (b *MemoryBroadcaster) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	stops := make([]func() bool, 0, len(b.all))
	for sub := range b.all {
		sub.mu.Lock()
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		if sub.stopAfterFunc != nil {
			stops = append(stops, sub.stopAfterFunc)
			sub.stopAfterFunc = nil
		}
		sub.mu.Unlock()
	}
	clear(b.users)
	clear(b.admins)
	clear(b.all)
	b.mu.Unlock()

	for _, stop := range stops {
		stop()
	}
}
