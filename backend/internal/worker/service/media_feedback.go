package service

import (
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// mergeMediaFeedback returns the report that replaces unread, which no goroutine
// applied yet. A viewer sends a request for a keyframe once, so newest takes it over from
// unread. The acknowledgement never goes back. Each other field of newest is a new
// measurement, and it replaces the old one.
func mergeMediaFeedback(unread, newest *leapmuxv1.MediaFeedback) *leapmuxv1.MediaFeedback {
	if unread == nil {
		return newest
	}
	if newest == nil {
		return unread
	}
	newest.RequestKeyframe = newest.GetRequestKeyframe() || unread.GetRequestKeyframe()
	newest.LastDecodedSeq = max(newest.GetLastDecodedSeq(), unread.GetLastDecodedSeq())
	return newest
}

// unreadUpdate holds what a client sent on its stream and the goroutine of the stream
// did not read yet. put never blocks, because it runs on the receive loop that all
// streams of the channel share.
type unreadUpdate[T any] struct {
	merge  func(unread, newest *T) *T
	ready  chan struct{}
	mu     sync.Mutex
	unread *T
}

func newUnreadUpdate[T any](merge func(unread, newest *T) *T) *unreadUpdate[T] {
	return &unreadUpdate[T]{merge: merge, ready: make(chan struct{}, 1)}
}

func (u *unreadUpdate[T]) put(newest *T) {
	u.mu.Lock()
	u.unread = u.merge(u.unread, newest)
	u.mu.Unlock()
	select {
	case u.ready <- struct{}{}:
	default:
	}
}

// take returns the merged update, or nil when the goroutine read it already.
func (u *unreadUpdate[T]) take() *T {
	u.mu.Lock()
	defer u.mu.Unlock()
	unread := u.unread
	u.unread = nil
	return unread
}
