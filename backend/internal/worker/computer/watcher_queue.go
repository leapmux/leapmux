package computer

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// watcherQueueSize is how many events can wait for a viewer. A viewer whose queue is
	// full gets no more events, because a later event depends on each one of them: its
	// stream ends, and it connects again.
	watcherQueueSize = 32
	// watcherQueueForStateless is the part of the queue that sound, keycaps and pointer
	// positions can fill. No later event depends on them, so a burst of them must not end
	// the stream.
	watcherQueueForStateless = 24
)

// waitingPointers holds the newest position of each pointer that found no place in the
// queue. The pointer of the host and the pointer of the agent are independent.
type waitingPointers struct {
	host, agent *leapmuxv1.ComputerEvent
}

func (p *waitingPointers) slot(cursor *leapmuxv1.MediaCursorUpdate) **leapmuxv1.ComputerEvent {
	if cursor.GetAgentCursor() {
		return &p.agent
	}
	return &p.host
}

// tryEnqueue runs under m.mu.
func (w *Watcher) tryEnqueue(event *leapmuxv1.ComputerEvent) {
	if w.disconnected {
		return
	}
	media := event.GetMedia()
	if cursor := media.GetCursor(); cursor != nil {
		slot := w.waiting.slot(cursor)
		*slot = nil // The new position replaces the one that waits.
		// The companion sends the image of a shape once, so an update with an image waits
		// for nobody.
		if len(cursor.GetRgba()) == 0 && !w.hasPlaceForStateless() {
			*slot = event
			return
		}
	} else {
		w.sendWaitingPointers()
		if (media.GetAudio() != nil || event.GetKeycap() != nil) && !w.hasPlaceForStateless() {
			return
		}
	}
	select {
	case w.events <- event:
	default:
		// Dropping one encoded packet can invalidate later frames. End the
		// subscription so the viewer reconnects and requests a new keyframe.
		w.manager.noteSlowViewerLocked(w)
		w.disconnectLocked()
		if !w.manager.shutdown {
			w.manager.wg.Go(w.Close)
		}
	}
}

func (w *Watcher) hasPlaceForStateless() bool { return len(w.events) < watcherQueueForStateless }

// sendWaitingPointers runs under m.mu, for each event and each tick of the Manager,
// because nothing tells when the viewer reads an event.
func (w *Watcher) sendWaitingPointers() {
	if w.disconnected {
		return
	}
	for _, waiting := range []**leapmuxv1.ComputerEvent{&w.waiting.host, &w.waiting.agent} {
		if *waiting != nil && w.hasPlaceForStateless() {
			w.events <- *waiting
			*waiting = nil
		}
	}
}

func (m *Manager) sendWaitingPointers() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		for _, w := range s.watchers {
			w.sendWaitingPointers()
		}
	}
}

// discardPendingEvents runs under the manager lock. The boundary state is sent next.
func (w *Watcher) discardPendingEvents() {
	if w.disconnected {
		return
	}
	w.waiting = waitingPointers{}
	w.shapes = nil // An image of a pointer can be among the events.
	for {
		select {
		case <-w.events:
		default:
			return
		}
	}
}
