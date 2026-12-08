package browser

const (
	// ringCursorPruneThreshold is the cursor count at which add prunes expired
	// cursors whose sequence numbers have already left the ring.
	ringCursorPruneThreshold = 32
	// maxRingCursors caps retained per-caller read cursors on a long-lived ring.
	maxRingCursors = 256
)

// ring keeps the newest entries up to its capacity in a circular buffer. Each
// caller has its own read cursor, so an agent's reads never hide entries from
// the user's.
type ring[T any] struct {
	capacity int
	entries  []ringItem[T]
	head     int
	next     uint64
	cursors  map[string]uint64
	// evict, when set, receives each entry that leaves the ring to make room.
	evict func(T)
}

type ringItem[T any] struct {
	seq   uint64
	value T
}

func newRing[T any](capacity int) *ring[T] {
	return &ring[T]{capacity: capacity, cursors: map[string]uint64{}}
}

// add appends value and returns its sequence number, from 1.
func (r *ring[T]) add(value T) uint64 {
	r.next++
	if r.capacity <= 0 {
		return r.next
	}
	item := ringItem[T]{seq: r.next, value: value}
	if len(r.entries) < r.capacity {
		r.entries = append(r.entries, item)
		return r.next
	}
	if r.evict != nil {
		r.evict(r.entries[r.head].value)
	}
	r.entries[r.head] = item
	r.head = (r.head + 1) % r.capacity
	if len(r.cursors) > ringCursorPruneThreshold {
		r.pruneExpiredCursors()
	}
	return r.next
}

// each visits every retained entry from oldest to newest while fn returns true.
func (r *ring[T]) each(fn func(ringItem[T]) bool) {
	if len(r.entries) == 0 {
		return
	}
	for i := r.head; i < len(r.entries); i++ {
		if !fn(r.entries[i]) {
			return
		}
	}
	for i := 0; i < r.head; i++ {
		if !fn(r.entries[i]) {
			return
		}
	}
}

func (r *ring[T]) pruneExpiredCursors() {
	if len(r.entries) == 0 {
		return
	}
	oldestSeq := r.entries[r.head].seq
	for caller, seq := range r.cursors {
		if seq < oldestSeq {
			delete(r.cursors, caller)
		}
	}
}

func (r *ring[T]) setCursor(caller string, seq uint64) {
	r.cursors[caller] = seq
	if len(r.cursors) <= maxRingCursors {
		return
	}
	r.pruneExpiredCursors()
	for len(r.cursors) > maxRingCursors {
		var oldestCaller string
		var oldestSeq uint64
		for k, v := range r.cursors {
			if k == caller || k == UserCaller {
				continue
			}
			if oldestCaller == "" || v < oldestSeq {
				oldestCaller, oldestSeq = k, v
			}
		}
		if oldestCaller == "" {
			break
		}
		delete(r.cursors, oldestCaller)
	}
}

// lastSeq is the sequence number of the newest entry, or 0.
func (r *ring[T]) lastSeq() uint64 { return r.next }

// newest returns the last n entries of the ring, oldest first.
func (r *ring[T]) newest(n int) []T {
	total := len(r.entries)
	if n <= 0 || total == 0 {
		return nil
	}
	if n > total {
		n = total
	}
	out := make([]T, 0, n)
	start := (r.head + total - n) % total
	for i := range n {
		out = append(out, r.entries[(start+i)%total].value)
	}
	return out
}

// findLast returns the newest retained entry for which match returns true.
func (r *ring[T]) findLast(match func(T) bool) (T, bool) {
	total := len(r.entries)
	for offset := 1; offset <= total; offset++ {
		idx := (r.head + total - offset) % total
		if match(r.entries[idx].value) {
			return r.entries[idx].value, true
		}
	}
	var zero T
	return zero, false
}

// read returns the entries that keep accepts: every entry when includeRead,
// else only those after the caller's cursor. It returns at most limit of them,
// oldest first, and moves the caller's cursor past what it returned.
func (r *ring[T]) read(caller string, includeRead bool, limit int, keep func(T) bool) (out []T, truncated bool) {
	cursor := r.cursors[caller]
	var last uint64
	r.each(func(item ringItem[T]) bool {
		if !includeRead && item.seq <= cursor {
			return true
		}
		if keep != nil && !keep(item.value) {
			last = item.seq
			return true
		}
		if limit > 0 && len(out) >= limit {
			truncated = true
			return false
		}
		out = append(out, item.value)
		last = item.seq
		return true
	})
	if last > cursor {
		r.setCursor(caller, last)
	}
	return out, truncated
}

// readWhile returns the entries after the caller's cursor (every entry when
// includeRead), oldest first, while accept takes them. It stops at the first
// entry that accept refuses, reports that more remain, and moves the caller's
// cursor past what it returned.
func (r *ring[T]) readWhile(caller string, includeRead bool, accept func(T) bool) (out []T, truncated bool) {
	cursor := r.cursors[caller]
	var last uint64
	r.each(func(item ringItem[T]) bool {
		if !includeRead && item.seq <= cursor {
			return true
		}
		if !accept(item.value) {
			truncated = true
			return false
		}
		out = append(out, item.value)
		last = item.seq
		return true
	})
	if last > cursor {
		r.setCursor(caller, last)
	}
	return out, truncated
}

// since returns the entries after seq, oldest first.
func (r *ring[T]) since(seq uint64) []T {
	var out []T
	r.each(func(item ringItem[T]) bool {
		if item.seq > seq {
			out = append(out, item.value)
		}
		return true
	})
	return out
}

// snapshot returns up to limit matching entries (newest entries when capped,
// returned oldest first) without mutating any caller cursor.
func (r *ring[T]) snapshot(limit int, keep func(T) bool) (out []T, truncated bool) {
	var matched []T
	r.each(func(item ringItem[T]) bool {
		if keep != nil && !keep(item.value) {
			return true
		}
		matched = append(matched, item.value)
		return true
	})
	if limit > 0 && len(matched) > limit {
		return matched[len(matched)-limit:], true
	}
	return matched, false
}
