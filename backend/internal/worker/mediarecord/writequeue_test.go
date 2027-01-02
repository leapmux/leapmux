package mediarecord

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// heldQueue is a queue whose first write runs until release.
func heldQueue(t *testing.T) (q *WriteQueue, release func()) {
	t.Helper()
	q = NewWriteQueue()
	started, held := make(chan struct{}), make(chan struct{})
	q.Push(0, func() { close(started); <-held }, nil)
	testutil.Receive(t, started, "the first write")
	return q, func() { close(held) }
}

func TestWriteQueueRunsEachWriteInOrderBeforeItsEnd(t *testing.T) {
	t.Parallel()
	q, release := heldQueue(t)
	var order []int
	for i := range 3 {
		q.Push(1, func() { order = append(order, i) }, nil)
	}
	q.Close(func() { order = append(order, 99) })
	q.Push(1, func() { order = append(order, -1) }, nil)
	q.Close(func() { order = append(order, -2) })
	release()
	q.Wait()
	assert.Equal(t, []int{0, 1, 2, 99}, order)
}

func TestWriteQueueThatIsDiscardedRunsItsKeptWritesInOrder(t *testing.T) {
	t.Parallel()
	q, release := heldQueue(t)
	var order []string
	add := func(write string) func() { return func() { order = append(order, write) } }
	q.PushKept(add("first entry"))
	q.Push(1, add("picture"), nil)
	q.PushKept(add("second entry"))
	q.Discard(add("end"))
	q.PushKept(add("late entry"))
	release()
	q.Wait()
	assert.Equal(t, []string{"first entry", "second entry", "end"}, order)
}

func TestWriteQueueTellsItsSourceWhenItHasRoom(t *testing.T) {
	t.Parallel()
	q, release := heldQueue(t)
	rooms := 0
	room := func() { rooms++ }
	q.Push(maxQueuedWriteBytes, func() {}, room)
	assert.Equal(t, 1, rooms, "a queue at its limit has room")
	assert.False(t, q.Full())
	q.Push(1, func() {}, room)
	assert.Equal(t, 1, rooms)
	assert.True(t, q.Full())
	release()
	q.Close(nil)
	q.Wait()
	assert.Equal(t, 2, rooms)
}

func TestWriteQueueThatIsDiscardedFreesItsSource(t *testing.T) {
	t.Parallel()
	q, release := heldQueue(t)
	rooms, ran := 0, false
	q.Push(2*maxQueuedWriteBytes, func() { ran = true }, func() { rooms++ })
	assert.Zero(t, rooms)
	last := false
	q.Discard(func() { last = true })
	assert.Equal(t, 1, rooms, "the source continues at once")
	assert.False(t, last, "the present write ends first")
	q.Push(1, func() { ran = true }, func() { rooms++ })
	assert.Equal(t, 2, rooms, "a late write waits for nobody")
	release()
	q.Wait()
	assert.True(t, last)
	assert.False(t, ran)
}
