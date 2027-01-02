package mediarecord

import (
	"slices"
	"sync"
)

// maxQueuedWriteBytes is the limit of a WriteQueue. It holds the pictures of many
// seconds, so only a disk that does not answer fills it.
const maxQueuedWriteBytes = 16 << 20

// WriteQueue runs the writes of one recording in order, on a goroutine of its own. A
// write waits for the disk, and for each other recording that uses the Recorder. The
// goroutine that receives the pictures must wait for neither.
type WriteQueue struct {
	mu      sync.Mutex
	changed *sync.Cond
	writes  []queuedWrite
	bytes   int64
	closed  bool
	last    func()
	// waiting holds the calls of Push that wait for room.
	waiting []func()
	done    chan struct{}
}

type queuedWrite struct {
	size int64
	run  func()
	// kept is true for a write that Discard does not drop.
	kept bool
}

// NewWriteQueue starts a queue. Close or Discard ends it.
func NewWriteQueue() *WriteQueue {
	q := &WriteQueue{done: make(chan struct{})}
	q.changed = sync.NewCond(&q.mu)
	go q.run()
	return q
}

// Push adds a write of size bytes, and never waits. It calls room when the source can
// send more: at once, or after the queue fell below its limit. A queue that ended drops
// the write. room can be nil.
func (q *WriteQueue) Push(size int64, write, room func()) {
	q.push(queuedWrite{size: size, run: write}, room)
}

// PushKept adds a small write that runs also after a Discard, such as the entry of an
// action: the action happened, so a pause after it must not lose its entry. It never waits.
func (q *WriteQueue) PushKept(write func()) {
	q.push(queuedWrite{run: write, kept: true}, nil)
}

func (q *WriteQueue) push(write queuedWrite, room func()) {
	q.mu.Lock()
	if !q.closed {
		size := write.size
		q.writes = append(q.writes, write)
		q.bytes += size
		if room != nil && q.bytes > maxQueuedWriteBytes {
			q.waiting = append(q.waiting, room)
			room = nil
		}
		q.changed.Signal()
	}
	q.mu.Unlock()
	if room != nil {
		room()
	}
}

// Full reports whether the queue is above its limit. A source that cannot slow down
// must then drop its pictures.
func (q *WriteQueue) Full() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.bytes > maxQueuedWriteBytes
}

// Close refuses each later write. The queue still runs the present ones, and then last.
func (q *WriteQueue) Close(last func()) { q.end(last, false) }

// Discard refuses each later write and drops the present ones, except the one that runs and
// the ones of PushKept. Then the queue runs last.
func (q *WriteQueue) Discard(last func()) { q.end(last, true) }

func (q *WriteQueue) end(last func(), discard bool) {
	q.mu.Lock()
	if !q.closed {
		q.closed, q.last = true, last
	}
	var waiting []func()
	if discard {
		q.writes = slices.DeleteFunc(q.writes, func(write queuedWrite) bool { return !write.kept })
		q.bytes = 0
		waiting, q.waiting = q.waiting, nil
	}
	q.changed.Signal()
	q.mu.Unlock()
	for _, room := range waiting {
		room()
	}
}

// Wait returns after the last write of a queue that ended. A write must not call it.
func (q *WriteQueue) Wait() { <-q.done }

func (q *WriteQueue) run() {
	defer close(q.done)
	for {
		write, waiting, ok := q.next()
		if !ok {
			break
		}
		for _, room := range waiting {
			room()
		}
		write()
	}
	if q.last != nil {
		q.last()
	}
}

// next takes the oldest write, and waits for one while the queue is open and empty. The
// caller must call each function of waiting, because the queue has room for them.
func (q *WriteQueue) next() (write func(), waiting []func(), ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.writes) == 0 && !q.closed {
		q.changed.Wait()
	}
	if len(q.writes) == 0 {
		return nil, nil, false
	}
	write = q.writes[0].run
	q.bytes -= q.writes[0].size
	q.writes[0] = queuedWrite{}
	q.writes = q.writes[1:]
	if q.bytes <= maxQueuedWriteBytes {
		waiting, q.waiting = q.waiting, nil
	}
	return write, waiting, true
}
