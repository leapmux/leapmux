package sendq

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// laneFrameCiphertext and laneFrameOverhead make every test frame cost
	// exactly laneFrameCharge, so a budget written as a frame count is exact.
	laneFrameCiphertext = 1000
	laneFrameOverhead   = 24
	laneFrameCharge     = laneFrameCiphertext + laneFrameOverhead
	// laneBudgetFrames is the budget of a laneWriter, in frames.
	laneBudgetFrames = 32
	laneBudget       = laneBudgetFrames * laneFrameCharge
)

// laneFrame builds a frame of lane whose charge is laneFrameCharge. The
// correlation id tells frames apart when a test checks the order.
func laneFrame(lane string, id uint64) *leapmuxv1.ChannelMessage {
	return laneFrameOfSize(lane, id, laneFrameCiphertext)
}

func laneFrameOfSize(lane string, id uint64, ciphertext int) *leapmuxv1.ChannelMessage {
	return &leapmuxv1.ChannelMessage{ChannelId: lane, CorrelationId: id, Ciphertext: make([]byte, ciphertext)}
}

// laneShed is one OnLaneShed call.
type laneShed struct {
	lane   string
	frames int
	bytes  int64
}

// laneRecorder records what a lane-aware writer reports: every shed and every
// give-up.
type laneRecorder struct {
	mu      sync.Mutex
	sheds   []laneShed
	giveUps []GiveUpReason
}

func (r *laneRecorder) onLaneShed(lane string, frames int, bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sheds = append(r.sheds, laneShed{lane: lane, frames: frames, bytes: bytes})
}

func (r *laneRecorder) onGiveUp(reason GiveUpReason, _ error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.giveUps = append(r.giveUps, reason)
}

func (r *laneRecorder) shedList() []laneShed {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]laneShed(nil), r.sheds...)
}

func (r *laneRecorder) giveUpList() []GiveUpReason {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]GiveUpReason(nil), r.giveUps...)
}

// laneConfig is the config of a lane-aware writer whose lane is the frame's
// channel id. The write succeeds and does nothing, so a test that drains sees
// the queue empty without a transport.
func laneConfig(rec *laneRecorder) Config[*leapmuxv1.ChannelMessage] {
	return Config[*leapmuxv1.ChannelMessage]{
		Write:         func(context.Context, *leapmuxv1.ChannelMessage) error { return nil },
		Size:          frameSize,
		MaxBytes:      laneBudget,
		FrameOverhead: laneFrameOverhead,
		Lane:          func(msg *leapmuxv1.ChannelMessage) string { return msg.GetChannelId() },
		OnLaneShed:    rec.onLaneShed,
		OnGiveUp:      rec.onGiveUp,
	}
}

// newLaneWriter builds an undrained lane-aware writer with a private budget of
// laneBudgetFrames frames, so a test drives the budget without racing a drain.
func newLaneWriter(t *testing.T, rec *laneRecorder) *Writer[*leapmuxv1.ChannelMessage] {
	t.Helper()
	w := newWriter(context.Background(), laneConfig(rec))
	t.Cleanup(w.Close)
	return w
}

// enqueueN enqueues n frames of lane and requires each to be admitted.
func enqueueN(t *testing.T, w *Writer[*leapmuxv1.ChannelMessage], lane string, n int) {
	t.Helper()
	for i := range n {
		require.NoError(t, w.Enqueue(laneFrame(lane, uint64(i))), "frame %d of lane %q", i, lane)
	}
}

// drainLanes pops every queued frame and returns its lane and correlation id,
// in the order the drain would write them.
func drainLanes(w *Writer[*leapmuxv1.ChannelMessage]) []string {
	var order []string
	for {
		msg, ok := w.PopForTest()
		if !ok {
			return order
		}
		order = append(order, fmt.Sprintf("%s/%d", msg.GetChannelId(), msg.GetCorrelationId()))
	}
}

// laneLedgerSum reads the sum of the per-lane ledger and the member's charge in
// one critical section, so the two are compared at one instant.
func laneLedgerSum(w *Writer[*leapmuxv1.ChannelMessage]) (sum, charged int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, bytes := range w.lanes.bytes {
		sum += bytes
	}
	return sum, w.member.Charged()
}

// The rule the whole lane mechanism exists for: when one channel floods a
// shared queue, that channel closes, and the queue keeps serving the others.
// Giving up on the writer instead closed every channel on the connection for
// one channel's backlog.
func TestWriterLaneShedsTheLargestLaneInsteadOfGivingUp(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", 30)
	enqueueN(t, w, "b", 2)
	require.Equal(t, int64(laneBudget), w.QueuedBytes(), "precondition: the budget is full")

	require.NoError(t, w.Enqueue(laneFrame("b", 99)),
		"the frame of the small lane must be admitted once the large lane is shed")

	assert.Equal(t, []laneShed{{lane: "a", frames: 30, bytes: 30 * laneFrameCharge}}, rec.shedList(),
		"the lane holding the most bytes is shed, once, with what it held")
	assert.Empty(t, rec.giveUpList(), "a shed must not give up on the writer")
	assert.False(t, w.IsClosed())
	assert.Equal(t, int64(3*laneFrameCharge), w.QueuedBytes())
	assert.Equal(t, []string{"b/0", "b/1", "b/99"}, drainLanes(w))
}

// The asker is not exempt: when its own lane holds the most, its own lane is
// the hog, and its frame is dropped with that lane. A tie goes to the asker,
// because the frame that did not fit is the asker's.
func TestWriterLaneShedsTheAskerWhenItHoldsTheMost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		aFrames     int
		bFrames     int
		askerCharge int
	}{
		{name: "the asker holds the most", aFrames: 10, bFrames: 22, askerCharge: laneFrameCharge},
		{
			// b's 14 frames plus the asker's frame of three frames' charge equal
			// a's 17 frames, and the frame is larger than the 1-frame room left.
			name: "a tie counting the frame that did not fit", aFrames: 17, bFrames: 14,
			askerCharge: 3 * laneFrameCharge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := &laneRecorder{}
			w := newLaneWriter(t, rec)
			enqueueN(t, w, "a", tt.aFrames)
			enqueueN(t, w, "b", tt.bFrames)
			require.Greater(t, (tt.aFrames+tt.bFrames)*laneFrameCharge+tt.askerCharge, laneBudget,
				"precondition: the next frame does not fit")
			require.GreaterOrEqual(t, tt.bFrames*laneFrameCharge+tt.askerCharge, tt.aFrames*laneFrameCharge,
				"precondition: the asker's lane, counting its frame, holds at least as much as the other lane")

			require.ErrorIs(t, w.Enqueue(laneFrameOfSize("b", 99, tt.askerCharge-laneFrameOverhead)), ErrLaneShed)

			assert.Equal(t, []laneShed{{lane: "b", frames: tt.bFrames, bytes: int64(tt.bFrames * laneFrameCharge)}},
				rec.shedList())
			assert.Empty(t, rec.giveUpList())
			assert.Equal(t, int64(tt.aFrames*laneFrameCharge), w.QueuedBytes(), "the other lane keeps its frames")
		})
	}
}

// The budget is a ceiling that a frame may reach, not one it must stay under,
// and the per-frame overhead is part of the charge on both sides of it.
func TestWriterLaneAdmitsAFrameExactlyAtTheBudget(t *testing.T) {
	t.Parallel()

	t.Run("exactly at the budget", func(t *testing.T) {
		t.Parallel()
		rec := &laneRecorder{}
		w := newLaneWriter(t, rec)
		enqueueN(t, w, "a", laneBudgetFrames-1)

		require.NoError(t, w.Enqueue(laneFrame("b", 0)))
		assert.Equal(t, int64(laneBudget), w.QueuedBytes())
		assert.Empty(t, rec.shedList(), "a frame that reaches the budget exactly must not shed anything")
	})

	t.Run("one byte over the budget", func(t *testing.T) {
		t.Parallel()
		rec := &laneRecorder{}
		w := newLaneWriter(t, rec)
		enqueueN(t, w, "a", laneBudgetFrames-1)

		require.NoError(t, w.Enqueue(laneFrameOfSize("b", 0, laneFrameCiphertext+1)))
		assert.Equal(t, []laneShed{{lane: "a", frames: laneBudgetFrames - 1, bytes: (laneBudgetFrames - 1) * laneFrameCharge}},
			rec.shedList())
		assert.Equal(t, int64(laneFrameCharge+1), w.QueuedBytes())
	})
}

// A shed lane is a closed channel. A frame that reaches the queue after the
// shed belongs to a channel that no longer exists end to end, so every data
// path refuses it until the owner reports the channel gone.
func TestWriterLaneRefusesAShedLaneUntilForgotten(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", laneBudgetFrames)
	require.NoError(t, w.Enqueue(laneFrame("b", 0)))
	require.Equal(t, []laneShed{{lane: "a", frames: laneBudgetFrames, bytes: laneBudget}}, rec.shedList())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	assert.ErrorIs(t, w.Enqueue(laneFrame("a", 1)), ErrLaneShed)
	assert.False(t, w.TryEnqueue(laneFrame("a", 2)))
	assert.ErrorIs(t, w.EnqueueWait(ctx, laneFrame("a", 3)), ErrLaneShed)
	assert.Equal(t, 1, w.QueuedLen(), "a refused frame must not be queued")

	w.ForgetLane("a")

	assert.NoError(t, w.Enqueue(laneFrame("a", 4)))
	assert.True(t, w.TryEnqueue(laneFrame("a", 5)))
	assert.NoError(t, w.EnqueueWait(ctx, laneFrame("a", 6)))
	assert.Equal(t, []string{"b/0", "a/4", "a/5", "a/6"}, drainLanes(w))
	assert.Len(t, rec.shedList(), 1, "forgetting a lane is not a second shed")
	assert.Empty(t, rec.giveUpList())
}

// Removing a lane walks the queue. The frames of every other lane must come
// out in the order they went in, or the peer decrypts them out of order.
func TestWriterLaneShedKeepsOtherLanesInOrder(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	// b holds the most: two frames in every round of three lanes.
	var want []string
	for i := range 6 {
		id := uint64(i)
		require.NoError(t, w.Enqueue(laneFrame("a", id)))
		require.NoError(t, w.Enqueue(laneFrame("b", id)))
		require.NoError(t, w.Enqueue(laneFrame("b", id+100)))
		require.NoError(t, w.Enqueue(laneFrame("c", id)))
		want = append(want, fmt.Sprintf("a/%d", id), fmt.Sprintf("c/%d", id))
	}
	enqueueN(t, w, "d", laneBudgetFrames-w.QueuedLen())

	// d holds 8 frames, b holds 12: b is the hog, and d's frame is admitted.
	require.NoError(t, w.Enqueue(laneFrame("d", 99)))
	require.Equal(t, []laneShed{{lane: "b", frames: 12, bytes: 12 * laneFrameCharge}}, rec.shedList())

	for i := range laneBudgetFrames - 24 {
		want = append(want, fmt.Sprintf("d/%d", i))
	}
	want = append(want, "d/99")
	assert.Equal(t, want, drainLanes(w))
}

// The pool's total is what an operator sizes from. A shed that refunded less or
// more than the frames it removed would drift that total for the life of the
// process.
func TestWriterLaneShedRefundsThePoolExactly(t *testing.T) {
	t.Parallel()

	pool := NewPool(PoolConfig{Capacity: laneBudget, MinFloor: laneBudget, MaxFloor: laneBudget})
	rec := &laneRecorder{}
	cfg := laneConfig(rec)
	cfg.MaxBytes = 0
	cfg.Pool = pool
	w := newWriter(context.Background(), cfg)
	t.Cleanup(w.Close)

	enqueueN(t, w, "a", 20)
	enqueueN(t, w, "b", 12)
	require.NoError(t, w.Enqueue(laneFrameOfSize("b", 99, 2*laneFrameCiphertext)))

	require.Len(t, rec.shedList(), 1)
	remaining := int64(12*laneFrameCharge + 2*laneFrameCiphertext + laneFrameOverhead)
	assert.Equal(t, remaining, pool.Used(), "the pool holds exactly the frames that remain")
	assert.Equal(t, remaining, w.QueuedBytes())
	sum, charged := laneLedgerSum(w)
	assert.Equal(t, charged, sum, "the lanes' bytes add up to the member's charge")

	w.Close()
	assert.Zero(t, pool.Used())
	sum, _ = laneLedgerSum(w)
	assert.Zero(t, sum, "a closed writer holds nothing in any lane")
}

// A control frame is how the owner closes a channel. A shed that removed it
// would strand the peer on a channel that the queue already closed.
func TestWriterLaneShedNeverRemovesControlFrames(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	var (
		mu      sync.Mutex
		written []string
	)
	cfg := laneConfig(rec)
	cfg.MaxBytes = laneBudget + 4*laneFrameCharge
	cfg.ControlReserve = 4 * laneFrameCharge
	cfg.Write = func(_ context.Context, msg *leapmuxv1.ChannelMessage) error {
		mu.Lock()
		defer mu.Unlock()
		written = append(written, fmt.Sprintf("%s/%d", msg.GetChannelId(), msg.GetCorrelationId()))
		return nil
	}
	w := newWriter(context.Background(), cfg)
	t.Cleanup(w.Close)

	require.True(t, w.TryEnqueueControl(laneFrame("a", 1000)))
	enqueueN(t, w, "a", laneBudgetFrames-1)
	require.NoError(t, w.Enqueue(laneFrame("b", 0)))
	require.Equal(t, []laneShed{{lane: "a", frames: laneBudgetFrames - 1, bytes: (laneBudgetFrames - 1) * laneFrameCharge}},
		rec.shedList(), "the shed counts the data frames it removed, not the control frame it kept")

	require.True(t, w.TryEnqueueControl(laneFrame("a", 1001)),
		"a control frame of a shed lane is how its close reaches the peer")
	require.NoError(t, w.Drain())
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"a/1000", "b/0", "a/1001"}, written)
	sum, charged := laneLedgerSum(w)
	assert.Zero(t, charged)
	assert.Zero(t, sum)
}

// The connection lane carries what belongs to no channel. When it is the
// largest holder, no channel is to blame, and the writer gives up exactly as a
// writer without lanes does.
func TestWriterLanelessBacklogStillGivesUp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		frame *leapmuxv1.ChannelMessage
	}{
		{name: "a frame of a lane", frame: laneFrame("a", 99)},
		{name: "a frame of the connection lane", frame: laneFrame("", 99)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := &laneRecorder{}
			w := newLaneWriter(t, rec)
			enqueueN(t, w, "", 20)
			enqueueN(t, w, "a", 12)

			require.ErrorIs(t, w.Enqueue(tt.frame), ErrClosed)
			assert.Empty(t, rec.shedList(), "no lane is shed when the connection lane holds the most")
			assert.Equal(t, []GiveUpReason{GiveUpOverBudget}, rec.giveUpList())
			assert.True(t, w.IsClosed())
			assert.Zero(t, w.QueuedBytes())
		})
	}
}

// A frame larger than the whole budget is refused at any occupancy, so
// shedding other lanes could never make room for it. Only its own channel
// closes.
func TestWriterLaneShedsOnlyItsOwnLaneForAFrameLargerThanTheBudget(t *testing.T) {
	t.Parallel()

	t.Run("a frame of a lane", func(t *testing.T) {
		t.Parallel()
		rec := &laneRecorder{}
		w := newLaneWriter(t, rec)
		enqueueN(t, w, "a", 4)
		enqueueN(t, w, "c", 2)

		require.ErrorIs(t, w.Enqueue(laneFrameOfSize("c", 99, laneBudget+1)), ErrLaneShed)
		assert.Equal(t, []laneShed{{lane: "c", frames: 2, bytes: 2 * laneFrameCharge}}, rec.shedList())
		assert.Empty(t, rec.giveUpList())
		assert.Equal(t, []string{"a/0", "a/1", "a/2", "a/3"}, drainLanes(w))
	})

	t.Run("a frame of the connection lane", func(t *testing.T) {
		t.Parallel()
		rec := &laneRecorder{}
		w := newLaneWriter(t, rec)
		enqueueN(t, w, "a", 4)

		require.ErrorIs(t, w.Enqueue(laneFrameOfSize("", 99, laneBudget+1)), ErrClosed)
		assert.Empty(t, rec.shedList())
		assert.Equal(t, []GiveUpReason{GiveUpOverBudget}, rec.giveUpList())
	})
}

// OnLaneShed is caller code, and the owner's natural reaction to a shed is to
// look at the queue and send a close through it. Running it under the writer's
// lock would deadlock that owner on its first shed.
func TestWriterLaneShedCallbackRunsWithNoLockHeld(t *testing.T) {
	t.Parallel()

	var (
		w        *Writer[*leapmuxv1.ChannelMessage]
		reentry  = make(chan error, 1)
		queueLen atomic.Int64
	)
	rec := &laneRecorder{}
	cfg := laneConfig(rec)
	cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
		rec.onLaneShed(lane, frames, bytes)
		if !w.mu.TryLock() {
			reentry <- errors.New("OnLaneShed ran with the writer's mutex held")
			return
		}
		w.mu.Unlock()
		queueLen.Store(int64(w.QueuedLen()))
		reentry <- w.Enqueue(laneFrame("c", 7))
	}
	w = newWriter(context.Background(), cfg)
	t.Cleanup(w.Close)
	enqueueN(t, w, "a", laneBudgetFrames)

	done := make(chan error, 1)
	go func() { done <- w.Enqueue(laneFrame("b", 0)) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("OnLaneShed ran with a lock of the writer held")
	}
	select {
	case err := <-reentry:
		require.NoError(t, err, "an enqueue from inside OnLaneShed must be admitted")
	default:
		t.Fatal("Enqueue completed without reporting a lane shed")
	}
	assert.Zero(t, queueLen.Load(), "OnLaneShed sees the queue after the shed")
	assert.Equal(t, []string{"c/7", "b/0"}, drainLanes(w))
}

// Many producers on many lanes against one small budget: every verdict must be
// a shed (no lane is the connection lane), each lane is shed at most once (no
// lane is ever forgotten here), and the per-lane ledger must agree with the
// member's charge whenever the queue is observed.
func TestWriterLaneShedUnderConcurrency(t *testing.T) {
	t.Parallel()

	const (
		producers = 32
		lanes     = 64
		rounds    = 200
	)
	rec := &laneRecorder{}
	firstShed := make(chan struct{})
	signalFirstShed := sync.OnceFunc(func() { close(firstShed) })
	cfg := laneConfig(rec)
	cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
		rec.onLaneShed(lane, frames, bytes)
		signalFirstShed()
	}
	w := newWriter(t.Context(), cfg)
	t.Cleanup(w.Close)
	enqueueN(t, w, "initial-lane", laneBudgetFrames)

	var (
		producersWG sync.WaitGroup
		stop        = make(chan struct{})
		helpersWG   sync.WaitGroup
		mismatches  atomic.Int64
	)
	stopHelpers := sync.OnceFunc(func() { close(stop) })
	defer stopHelpers()
	for p := range producers {
		producersWG.Go(func() {
			for i := range rounds {
				lane := fmt.Sprintf("lane-%d", (p*rounds+i)%lanes)
				err := w.Enqueue(laneFrame(lane, uint64(i)))
				if err != nil && err != ErrLaneShed {
					assert.NoError(t, err, "a lane-aware writer must shed, not give up")
					return
				}
			}
		})
	}
	// A checker, so the ledger is compared while the producers run.
	helpersWG.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if sum, charged := laneLedgerSum(w); sum != charged {
				mismatches.Add(1)
			}
		}
	})
	select {
	case <-firstShed:
	case <-time.After(30 * time.Second):
		t.Fatal("concurrent producers did not shed from the full queue")
	}
	// A drainer, so admissions keep happening after the first sheds.
	helpersWG.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			w.PopForTest()
		}
	})
	producersWG.Wait()
	stopHelpers()
	helpersWG.Wait()

	require.NotEmpty(t, rec.shedList(), "precondition: the budget is small enough that the producers shed")
	assert.Zero(t, mismatches.Load(), "the lanes' bytes must equal the member's charge under the writer's lock")
	sum, charged := laneLedgerSum(w)
	assert.Equal(t, charged, sum)
	assert.Empty(t, rec.giveUpList())
	assert.False(t, w.IsClosed())
	seen := map[string]int{}
	for _, shed := range rec.shedList() {
		seen[shed.lane]++
	}
	for lane, count := range seen {
		assert.Equal(t, 1, count, "lane %q must be shed once", lane)
	}
}

// A control frame that TryEnqueueControl charged against the data budget --
// because the reserve was spent, or because there is none -- is still a
// control frame. A shed that took it for data would drop the close of a
// channel that the queue already ended.
func TestWriterLaneShedKeepsAControlFrameThatSpilledIntoTheDataBudget(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		reserve int64
	}{
		{name: "the reserve is spent", reserve: laneFrameCharge},
		{name: "there is no reserve", reserve: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := &laneRecorder{}
			cfg := laneConfig(rec)
			cfg.MaxBytes = laneBudget + tt.reserve
			cfg.ControlReserve = tt.reserve
			w := newWriter(context.Background(), cfg)
			t.Cleanup(w.Close)

			if tt.reserve > 0 {
				require.True(t, w.TryEnqueueControl(laneFrame("x", 0)), "spend the reserve")
			}
			require.True(t, w.TryEnqueueControl(laneFrame("a", 1000)))
			w.mu.Lock()
			spilled := w.queue[len(w.queue)-1].admission
			w.mu.Unlock()
			require.Equal(t, admittedControl, spilled,
				"precondition: the control frame was charged against the data budget")

			// Fill the data budget, which is MaxBytes less the reserve.
			enqueueN(t, w, "a", int(laneBudget-w.QueuedBytes())/laneFrameCharge)
			require.NoError(t, w.Enqueue(laneFrame("b", 0)))
			sheds := rec.shedList()
			require.Len(t, sheds, 1)
			require.Equal(t, "a", sheds[0].lane)

			order := drainLanes(w)
			assert.Contains(t, order, "a/1000", "no shed removes a control frame")
			assert.NotContains(t, order, "a/0", "the shed removes the lane's data frames")
		})
	}
}

// A caller parked in EnqueueWait for a lane that another caller sheds would
// otherwise sleep until the budget frees, and then queue a frame for a channel
// that no longer exists.
func TestWriterLaneShedWakesAParkedEnqueueWaitOfThatLane(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", laneBudgetFrames)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	parked := make(chan error, 1)
	go func() { parked <- w.EnqueueWait(ctx, laneFrame("a", 99)) }()
	require.Eventually(t, func() bool { return w.waiters.Load() == 1 }, 30*time.Second, time.Millisecond,
		"precondition: the caller is parked")

	require.NoError(t, w.Enqueue(laneFrame("b", 0)))
	select {
	case err := <-parked:
		assert.ErrorIs(t, err, ErrLaneShed)
	case <-ctx.Done():
		t.Fatal("the parked caller slept through the shed of its lane")
	}
	assert.Equal(t, []string{"b/0"}, drainLanes(w))
}

// Flush waits for the queue to empty. A shed removes frames that will never
// reach the transport, and it must wake Flush to see the empty queue, or Flush
// waits out its deadline for frames that are gone.
func TestWriterLaneShedLetsFlushReturn(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", laneBudgetFrames)
	w.mu.Lock()
	generation := w.drained
	w.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	flushed := make(chan error, 1)
	go func() { flushed <- w.Flush(ctx) }()

	// a holds the whole queue, so its own frame sheds it and empties the queue.
	require.ErrorIs(t, w.Enqueue(laneFrame("a", 99)), ErrLaneShed)
	require.Zero(t, w.QueuedLen())

	select {
	case <-generation:
	default:
		t.Fatal("the shed did not wake the Flush callers parked on the queue")
	}
	select {
	case err := <-flushed:
		assert.NoError(t, err, "a queue that a shed emptied is idle, and the writer is open")
	case <-ctx.Done():
		t.Fatal("Flush slept through the shed that emptied the queue")
	}
}

// A writer that sheds a lane its owner never hears about refuses that
// channel's frames forever, so the two are configured together or not at all.
func TestNewWriterRequiresLaneAndOnLaneShedTogether(t *testing.T) {
	t.Parallel()

	const rule = "sendq: Config.Lane and Config.OnLaneShed must be set together"
	assert.PanicsWithValue(t, rule, func() {
		cfg := laneConfig(&laneRecorder{})
		cfg.OnLaneShed = nil
		newWriter(context.Background(), cfg)
	})
	assert.PanicsWithValue(t, rule, func() {
		cfg := laneConfig(&laneRecorder{})
		cfg.Lane = nil
		newWriter(context.Background(), cfg)
	})
}

// laneTieRuns is how many times a ledger test repeats one case. A map has no
// order, so a tie-break that depended on the order of iteration would pick the
// other lane in some of the runs.
const laneTieRuns = 64

// ledgerOf builds a ledger that holds bytes in each lane and has shed the
// lanes in shed.
func ledgerOf(bytes map[string]int64, shed ...string) *laneLedger {
	l := &laneLedger{}
	for lane, held := range bytes {
		l.add(lane, held)
	}
	for _, lane := range shed {
		l.markShed(lane)
	}
	return l
}

// The victim rule, read from the ledger itself:
//   - pick the lane that holds the most, counting the frame that did not fit
//     toward the asker's lane
//   - the asker wins a tie
//   - between two other lanes, a channel beats the connection lane, and the
//     smaller name beats the larger one
//   - a lane already shed is never a candidate
func TestLaneLedgerVictim(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		bytes map[string]int64
		shed  []string
		asker string
		size  int64
		want  string
	}{
		{name: "the lane that holds the most", bytes: map[string]int64{"a": 10, "b": 30, "c": 20}, asker: "a", size: 1, want: "b"},
		{name: "the asker, counting the frame that did not fit", bytes: map[string]int64{"a": 25, "b": 30}, asker: "a", size: 6, want: "a"},
		{name: "the asker on a tie with another lane", bytes: map[string]int64{"a": 20, "b": 30}, asker: "a", size: 10, want: "a"},
		{name: "the asker whose lane holds nothing yet", bytes: map[string]int64{"b": 5}, asker: "a", size: 10, want: "a"},
		{name: "the smaller name on a tie between two other lanes", bytes: map[string]int64{"a": 1, "c": 30, "b": 30}, asker: "a", size: 1, want: "b"},
		{name: "a channel on a tie with the connection lane", bytes: map[string]int64{"a": 1, "": 30, "b": 30}, asker: "a", size: 1, want: "b"},
		{name: "the connection lane when it holds the most", bytes: map[string]int64{"a": 1, "": 31, "b": 30}, asker: "a", size: 1, want: ""},
		{name: "the connection lane as the asker on a tie", bytes: map[string]int64{"": 9, "b": 10}, asker: "", size: 1, want: ""},
		{name: "not a lane already shed", bytes: map[string]int64{"a": 1, "b": 40, "c": 30}, shed: []string{"b"}, asker: "a", size: 1, want: "c"},
		{name: "the asker when every other lane is shed", bytes: map[string]int64{"a": 1, "b": 40}, shed: []string{"b"}, asker: "a", size: 1, want: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for range laneTieRuns {
				require.Equal(t, tt.want, ledgerOf(tt.bytes, tt.shed...).victim(tt.asker, tt.size))
			}
		})
	}
}

// An eviction sheds channels largest first. It never picks the connection lane,
// which no shed removes, nor a lane it already shed; with neither left, it
// reports that no channel remains.
func TestLaneLedgerRankedChannels(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		bytes map[string]int64
		shed  []string
		want  []laneCharge
	}{
		{
			name:  "the channel that holds the most first",
			bytes: map[string]int64{"a": 10, "b": 30},
			want:  []laneCharge{{lane: "b", bytes: 30}, {lane: "a", bytes: 10}},
		},
		{
			name:  "the smaller name on a tie",
			bytes: map[string]int64{"c": 30, "b": 30, "a": 10},
			want:  []laneCharge{{lane: "b", bytes: 30}, {lane: "c", bytes: 30}, {lane: "a", bytes: 10}},
		},
		{
			name:  "never the connection lane",
			bytes: map[string]int64{"": 50, "a": 10},
			want:  []laneCharge{{lane: "a", bytes: 10}},
		},
		{
			name:  "not a lane already shed",
			bytes: map[string]int64{"a": 10, "b": 30},
			shed:  []string{"b"},
			want:  []laneCharge{{lane: "a", bytes: 10}},
		},
		{name: "none when only the connection lane holds bytes", bytes: map[string]int64{"": 50}},
		{name: "none when every channel is shed", bytes: map[string]int64{"": 5, "a": 10}, shed: []string{"a"}},
		{name: "none for an empty ledger"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for range laneTieRuns {
				require.Equal(t, tt.want, ledgerOf(tt.bytes, tt.shed...).rankedChannels())
			}
		})
	}
}

// A shed lane keeps the control frames that close its channel, and those can
// hold more than any other lane. Picking it again would remove nothing and
// report a second shed of the same channel, and Enqueue would retry that shed
// forever. The next lane that holds the most goes instead.
func TestWriterLaneNeverShedsALaneTwice(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", laneBudgetFrames)
	require.NoError(t, w.Enqueue(laneFrame("b", 0)))
	require.Equal(t, []laneShed{{lane: "a", frames: laneBudgetFrames, bytes: laneBudget}}, rec.shedList(),
		"precondition: a is shed")

	// With no reserve, the close frames of a spill into the data budget, and a
	// shed lane is still admitted on the control path.
	const controlFrames = 20
	for i := range controlFrames {
		require.True(t, w.TryEnqueueControl(laneFrame("a", uint64(1000+i))), "control frame %d of the shed lane", i)
	}
	enqueueN(t, w, "c", laneBudgetFrames-1-controlFrames)
	require.Equal(t, int64(laneBudget), w.QueuedBytes(), "precondition: the budget is full")

	// Current lane counts:
	//   - a holds 20 frames, all control (already shed)
	//   - c holds 11 frames, 12 with the frame that does not fit
	//   - b holds 1 frame
	// Because a is shed already, c goes.
	require.ErrorIs(t, enqueueWithDeadline(t, w, laneFrame("c", 99)), ErrLaneShed)
	assert.Equal(t, []laneShed{
		{lane: "a", frames: laneBudgetFrames, bytes: laneBudget},
		{lane: "c", frames: laneBudgetFrames - 1 - controlFrames, bytes: (laneBudgetFrames - 1 - controlFrames) * laneFrameCharge},
	}, rec.shedList())
	assert.Empty(t, rec.giveUpList())
	want := []string{"b/0"}
	for i := range controlFrames {
		want = append(want, fmt.Sprintf("a/%d", 1000+i))
	}
	assert.Equal(t, want, drainLanes(w), "the control frames of the shed lane stay, in order")
}

// Enqueue tests the shed set, releases the lock to reclaim, and only then asks
// for a verdict. Another Enqueue can shed the asker's lane in between, and that
// call already reported the shed: the verdict drops the frame without a second
// report and without removing anything.
func TestWriterLaneVerdictLeavesAnAskerThatAnotherCallShed(t *testing.T) {
	t.Parallel()

	for _, unfittable := range []bool{false, true} {
		t.Run(fmt.Sprintf("unfittable=%t", unfittable), func(t *testing.T) {
			t.Parallel()
			rec := &laneRecorder{}
			w := newLaneWriter(t, rec)
			enqueueN(t, w, "b", 4)
			w.mu.Lock()
			w.lanes.markShed("a")
			w.mu.Unlock()

			assert.Equal(t, laneVerdictShedAsker, w.applyPressureVerdict(laneFrame("a", 0), "a", laneFrameCharge, unfittable))
			assert.Empty(t, rec.shedList(), "the call that shed the lane reported it")
			assert.Empty(t, rec.giveUpList())
			assert.Equal(t, 4, w.QueuedLen(), "the verdict removes nothing")
		})
	}
}

// Only Enqueue sheds. TryEnqueue is best-effort and EnqueueWait parks: neither
// may close a channel, whatever the budget.
func TestWriterLaneTryEnqueueAndEnqueueWaitShedNothing(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", laneBudgetFrames)

	assert.False(t, w.TryEnqueue(laneFrame("b", 0)), "a full budget refuses a best-effort frame")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, w.EnqueueWait(cancelled, laneFrame("b", 1)), context.Canceled,
		"a parked caller waits for room rather than making it")
	assert.ErrorIs(t, w.EnqueueWait(context.Background(), laneFrameOfSize("b", 2, laneBudget+1)), ErrOverBudget,
		"a frame larger than the budget fails at once, and closes no channel either")

	assert.Empty(t, rec.shedList())
	assert.Empty(t, rec.giveUpList())
	assert.False(t, w.IsClosed())
	assert.Equal(t, laneBudgetFrames, w.QueuedLen(), "the backlog of a is untouched")
	assert.Zero(t, w.waiters.Load(), "the cancelled caller is no longer counted as parked")
}

// A lane leaves the ledger when it holds nothing, and a forgotten lane leaves
// the shed set, so neither grows with every channel that the writer ever
// carried.
func TestWriterLaneLedgerForgetsWhatItNoLongerHolds(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	for i := range laneBudgetFrames {
		require.NoError(t, w.Enqueue(laneFrame(fmt.Sprintf("lane-%d", i), 0)))
	}
	require.ErrorIs(t, w.Enqueue(laneFrame("lane-0", 1)), ErrLaneShed,
		"lane-0 holds the most once its frame that did not fit is counted")
	require.Equal(t, []laneShed{{lane: "lane-0", frames: 1, bytes: laneFrameCharge}}, rec.shedList())

	drainLanes(w)
	w.ForgetLane("lane-0")
	w.ForgetLane("never-shed")

	w.mu.Lock()
	defer w.mu.Unlock()
	assert.Empty(t, w.lanes.bytes, "an empty lane leaves the ledger")
	assert.Empty(t, w.lanes.shed, "a forgotten lane leaves the shed set")
}

// An eviction of a writer with lanes closes channels largest first and stops
// at the pool's floor: it never closes more channels than it must, and never
// the connection lane, even when that lane holds the most.
func TestWriterLaneEvictionShedsTheLargestChannelsDownToTheFloor(t *testing.T) {
	t.Parallel()

	const floorFrames = 8
	pool := NewPool(PoolConfig{
		Capacity: 8 * floorFrames * laneFrameCharge,
		MinFloor: floorFrames * laneFrameCharge,
		MaxFloor: floorFrames * laneFrameCharge,
	})
	rec := &laneRecorder{}
	cfg := laneConfig(rec)
	cfg.MaxBytes = 0
	cfg.Pool = pool
	w := newWriter(context.Background(), cfg)
	t.Cleanup(w.Close)
	enqueueN(t, w, "", 7)
	enqueueN(t, w, "a", 4)
	enqueueN(t, w, "b", 3)
	enqueueN(t, w, "c", 1)

	// 15 frames against a floor of 8: shedding a leaves 11, shedding b leaves 8.
	outcome := w.evict(ErrPoolPressure)

	assert.Equal(t, EvictOutcome{Reclaimed: true, Survived: true}, outcome)
	assert.Equal(t, []laneShed{
		{lane: "a", frames: 4, bytes: 4 * laneFrameCharge},
		{lane: "b", frames: 3, bytes: 3 * laneFrameCharge},
	}, rec.shedList())
	assert.Empty(t, rec.giveUpList())
	assert.False(t, w.IsClosed())
	assert.Equal(t, int64(floorFrames*laneFrameCharge), pool.Used())
	assert.Equal(t, []string{"/0", "/1", "/2", "/3", "/4", "/5", "/6", "c/0"}, drainLanes(w))
}

// A writer can drain to its floor between the pool's nomination and its
// eviction. It then keeps its connection and closes nothing, and it reclaimed
// nothing, so the pool counts no eviction for it.
func TestWriterLaneEvictionOfAWriterAtItsFloorClosesNothing(t *testing.T) {
	t.Parallel()

	rec := &laneRecorder{}
	w := newLaneWriter(t, rec)
	enqueueN(t, w, "a", 3)

	assert.Equal(t, EvictOutcome{Survived: true}, w.evict(ErrPoolPressure))
	assert.Empty(t, rec.shedList())
	assert.Empty(t, rec.giveUpList())
	assert.False(t, w.IsClosed())
	assert.Equal(t, 3, w.QueuedLen())
}

// Several writers with lanes share one small pool, and each floods it from
// many goroutines. The pool then reclaims from one writer on the goroutine of
// another, while the first writer's own producers enqueue and its owner
// forgets the lanes that it shed. No frame is on a connection lane, so no
// writer gives up and every victim survives by shedding channels: the pool
// counts no eviction. Each writer's lanes add up to its charge whenever it is
// observed, and every byte returns to the pool once the writers close.
func TestWriterLanePoolReclaimUnderConcurrency(t *testing.T) {
	t.Parallel()

	const (
		writers   = 4
		producers = 4
		lanes     = 8
		rounds    = 300
		floor     = 4 * laneFrameCharge
	)
	pool := NewPool(PoolConfig{Capacity: 16 * floor, MinFloor: floor, MaxFloor: floor})
	var (
		forgets sync.WaitGroup
		all     []*Writer[*leapmuxv1.ChannelMessage]
		recs    []*laneRecorder
	)
	for range writers {
		rec := &laneRecorder{}
		cfg := laneConfig(rec)
		cfg.MaxBytes = 0
		cfg.Pool = pool
		var w *Writer[*leapmuxv1.ChannelMessage]
		cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
			rec.onLaneShed(lane, frames, bytes)
			// The owner closes the channel on a goroutine of its own and then
			// forgets the lane, as the Hub's owners do.
			forgets.Go(func() { w.ForgetLane(lane) })
		}
		w = newWriter(context.Background(), cfg)
		t.Cleanup(w.Close)
		all = append(all, w)
		recs = append(recs, rec)
	}

	// Admit 60 of the pool's 64 frames. The requester's fifth frame
	// exceeds both the four-frame floor and the remaining four frames.
	initialFrames := [...]int{32, 16, 8, 4}
	for i, frames := range initialFrames {
		enqueueN(t, all[i], "initial-lane", frames)
	}
	require.NoError(t, all[3].Enqueue(laneFrame("requester-lane", 0)),
		"reclaim on the largest peer admits the request")
	require.Equal(t, []laneShed{{lane: "initial-lane", frames: 32, bytes: 32 * laneFrameCharge}}, recs[0].shedList())
	assert.Empty(t, recs[3].shedList(), "the requester did not shed its own lane")

	var (
		producersWG sync.WaitGroup
		helpersWG   sync.WaitGroup
		stop        = make(chan struct{})
		mismatches  atomic.Int64
	)
	for _, w := range all {
		for p := range producers {
			producersWG.Go(func() {
				for i := range rounds {
					err := w.Enqueue(laneFrame(fmt.Sprintf("lane-%d", (p+i)%lanes), uint64(i)))
					if err != nil && err != ErrLaneShed {
						assert.NoError(t, err, "a writer with lanes sheds a channel; it does not give up")
						return
					}
				}
			})
		}
		// A drainer, so admissions keep happening after the first sheds.
		helpersWG.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				w.PopForTest()
			}
		})
		// A checker, so the ledger is compared while the producers run.
		helpersWG.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if sum, charged := laneLedgerSum(w); sum != charged {
					mismatches.Add(1)
				}
			}
		})
	}
	produced := make(chan struct{})
	go func() {
		producersWG.Wait()
		close(produced)
	}()
	select {
	case <-produced:
	case <-time.After(30 * time.Second):
		t.Fatal("an Enqueue did not return: the reclaim loop did not end")
	}
	close(stop)
	helpersWG.Wait()
	forgets.Wait()

	for i, rec := range recs {
		assert.Empty(t, rec.giveUpList(), "writer %d gave up", i)
	}
	assert.Zero(t, mismatches.Load(), "the lanes' bytes must equal each member's charge under its writer's lock")
	assert.Zero(t, pool.Evictions(), "a writer that survived by shedding channels is not counted as evicted")
	var queued int64
	for i, w := range all {
		assert.False(t, w.IsClosed(), "writer %d closed", i)
		sum, charged := laneLedgerSum(w)
		assert.Equal(t, charged, sum, "writer %d", i)
		queued += charged
	}
	assert.Equal(t, queued, pool.Used(), "the pool holds exactly what the writers hold")

	for _, w := range all {
		w.Close()
	}
	assert.Zero(t, pool.Used(), "every byte returns to the pool")
	assert.Zero(t, pool.Members(), "every writer leaves the pool")
}

// A lane that holds only control frames has no data frames to shed. Charging
// control frames to the lane ledger let victim() pick that lane repeatedly
// after ForgetLane, livelocking Enqueue and firing unbounded OnLaneShed
// callbacks without freeing any bytes.
func TestWriterLaneControlOnlyLaneDoesNotLivelockOrShed(t *testing.T) {
	t.Parallel()

	t.Run("sheds a lane with data frames instead of a control-only lane", func(t *testing.T) {
		t.Parallel()

		rec := &laneRecorder{}
		var w *Writer[*leapmuxv1.ChannelMessage]
		cfg := laneConfig(rec)
		var shedCalls atomic.Int32
		cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
			rec.onLaneShed(lane, frames, bytes)
			w.ForgetLane(lane)
			// Stop an unfixed livelock promptly instead of timing out the test.
			if shedCalls.Add(1) >= 10 {
				w.Close()
			}
		}
		w = newWriter(context.Background(), cfg)
		t.Cleanup(w.Close)

		const controlFrames = 20
		for i := range controlFrames {
			require.True(t, w.TryEnqueueControl(laneFrame("a", uint64(1000+i))))
		}
		enqueueN(t, w, "b", laneBudgetFrames-controlFrames)
		require.Equal(t, int64(laneBudget), w.QueuedBytes(), "precondition: the budget is full")

		require.NoError(t, enqueueWithDeadline(t, w, laneFrame("c", 99)))
		assert.Equal(t, []laneShed{{lane: "b", frames: laneBudgetFrames - controlFrames, bytes: (laneBudgetFrames - controlFrames) * laneFrameCharge}},
			rec.shedList(), "only the lane with sheddable data frames is shed")
		assert.Empty(t, rec.giveUpList())
		assert.False(t, w.IsClosed())

		want := make([]string, 0, controlFrames+1)
		for i := range controlFrames {
			want = append(want, fmt.Sprintf("a/%d", 1000+i))
		}
		want = append(want, "c/99")
		assert.Equal(t, want, drainLanes(w))
	})

	t.Run("sheds the asker when every queued frame is a control frame", func(t *testing.T) {
		t.Parallel()

		rec := &laneRecorder{}
		var w *Writer[*leapmuxv1.ChannelMessage]
		cfg := laneConfig(rec)
		var shedCalls atomic.Int32
		cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
			rec.onLaneShed(lane, frames, bytes)
			w.ForgetLane(lane)
			if shedCalls.Add(1) >= 10 {
				w.Close()
			}
		}
		w = newWriter(context.Background(), cfg)
		t.Cleanup(w.Close)

		for i := range laneBudgetFrames {
			require.True(t, w.TryEnqueueControl(laneFrame("a", uint64(1000+i))))
		}
		require.Equal(t, int64(laneBudget), w.QueuedBytes(), "precondition: the budget is full of control frames")

		require.ErrorIs(t, enqueueWithDeadline(t, w, laneFrame("c", 99)), ErrLaneShed)
		assert.Equal(t, []laneShed{{lane: "c", frames: 0, bytes: 0}}, rec.shedList(),
			"the asker is shed once without touching the control-only lane")
		assert.Empty(t, rec.giveUpList())
		assert.False(t, w.IsClosed())
	})
}

// When shedding every channel lane still leaves a writer above its pool floor,
// the shed and the give-up transition must commit atomically under w.mu before
// OnLaneShed runs. Otherwise Close() can slip in between, suppressing OnGiveUp
// while the pool still counts an eviction.
func TestWriterLaneEvictionDoesNotRaceCloseBeforeGiveUp(t *testing.T) {
	t.Parallel()

	const (
		floor    = 4 * laneFrameCharge
		capacity = 24 * laneFrameCharge
	)
	pool := NewPool(PoolConfig{Capacity: capacity, MinFloor: floor, MaxFloor: floor})
	rec := &laneRecorder{}
	cfg := laneConfig(rec)
	cfg.MaxBytes = 0
	cfg.Pool = pool

	var (
		victim       *Writer[*leapmuxv1.ChannelMessage]
		closedInShed atomic.Bool
		gaveUpInShed atomic.Bool
	)
	cfg.OnLaneShed = func(lane string, frames int, bytes int64) {
		rec.onLaneShed(lane, frames, bytes)
		closedInShed.Store(victim.IsClosed())
		gaveUpInShed.Store(victim.GaveUp())
		// Simulate a concurrent Close() landing during OnLaneShed.
		victim.Close()
	}
	victim = newWriter(context.Background(), cfg)
	t.Cleanup(victim.Close)

	// Connection lane holds 6 frames (> floor of 4), so shedding channel "a"
	// cannot save the writer from eviction.
	enqueueN(t, victim, "", 6)
	enqueueN(t, victim, "a", 2)

	askerRec := &laneRecorder{}
	askerCfg := laneConfig(askerRec)
	askerCfg.MaxBytes = 0
	askerCfg.Pool = pool
	asker := newWriter(context.Background(), askerCfg)
	t.Cleanup(asker.Close)

	// Enqueue 17 frames on asker (8 + 17 > 24, and 17 <= 24 so it fits after
	// victim is evicted) to force pool reclaim from victim.
	require.NoError(t, enqueueWithDeadline(t, asker, laneFrameOfSize("req", 1, 17*laneFrameCharge-laneFrameOverhead)))

	assert.True(t, closedInShed.Load(), "an un-survivable eviction must close the writer before OnLaneShed runs")
	assert.True(t, gaveUpInShed.Load(), "an un-survivable eviction must record GaveUp before OnLaneShed runs")
	assert.True(t, victim.GaveUp(), "the eviction must not be suppressed by a Close inside OnLaneShed")
	assert.Equal(t, []GiveUpReason{GiveUpPoolPressure}, rec.giveUpList(), "OnGiveUp must fire for the eviction")
	assert.Equal(t, int64(1), pool.Evictions(), "pool eviction count must match the real give-up")
}
