package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/channelwire/channelwiretest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/memlimit"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func relayTestFrame(id uint64) *leapmuxv1.ChannelMessage {
	return relayFrameOfSize(id, 0)
}

func relayFrameOfSize(id uint64, n int) *leapmuxv1.ChannelMessage {
	return channelwiretest.MarkedFrame("ch-1", id, n)
}

// ignoreShedChannel is the shed handler of a test that never sheds a channel.
func ignoreShedChannel(string) {}

// shedRecorder records the channels that a relay writer asks its owner to
// close. The writer runs the handler on a goroutine of its own, so a test
// waits for a call rather than reading the record at once.
type shedRecorder struct {
	mu   sync.Mutex
	shed []string
}

func (r *shedRecorder) closeShedChannel(channelID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shed = append(r.shed, channelID)
}

func (r *shedRecorder) channels() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.shed...)
}

// waitFor waits until the handler has run n times and returns the channels.
func (r *shedRecorder) waitFor(t *testing.T, n int) []string {
	t.Helper()
	require.Eventually(t, func() bool { return len(r.channels()) >= n }, 30*time.Second, time.Millisecond,
		"the shed handler did not run")
	return r.channels()
}

// parkTheDrain hands the writer one frame and waits until the drain goroutine
// has taken it into a parkForeverWrite, so no later frame leaves the queue.
func parkTheDrain(t *testing.T, w *relayWriter) {
	t.Helper()
	require.NoError(t, w.enqueue(relayFrameOfSize(0, 0)))
	require.Eventually(t, func() bool { return w.inner.QueuedLen() == 0 }, 30*time.Second, time.Millisecond,
		"precondition: the drain is parked in its write")
}

// fillRelayDataBudget fills the writer's data budget exactly. Every charge
// below is a power of two of at least the per-frame overhead, and so is every
// budget these tests use, so filling largest first leaves no remainder.
func fillRelayDataBudget(t *testing.T, w *relayWriter) {
	t.Helper()
	for charge := 1 << 20; charge >= int(sendq.DefaultFrameOverhead); charge /= 2 {
		for w.inner.TryEnqueue(relayFrameOfSize(1, charge-int(sendq.DefaultFrameOverhead))) {
		}
	}
	require.False(t, w.inner.TryEnqueue(relayFrameOfSize(2, 0)),
		"precondition: the data budget is exactly full")
}

// TestRelayWriter_ConfigMatchesSendqContract pins the hub-specific
// constants the thin wrapper hands to sendq. Generic queue behaviour
// lives in sendq_test.go; this is the wiring that must not drift.
func TestRelayWriter_ConfigMatchesSendqContract(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(256), sendq.DefaultFrameOverhead)
	assert.Equal(t, 10*time.Second, relayWriteTimeout)
	assert.Equal(t, 30*time.Second, relayMaxStall)

	// The control reserve, measured as what the data path may not use.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	parkTheDrain(t, w)
	fillRelayDataBudget(t, w)
	assert.Equal(t, sendq.DefaultMaxBytes-sendq.DefaultControlReserve, w.inner.QueuedBytes(),
		"the relay holds sendq's control reserve back from data, for the close of a shed channel")

	// The relay pool's largest frame carries that reserve, because sendq refuses
	// a frame larger than the capacity less the reserve at any occupancy: a
	// budget at the class minimum must still admit one full-size frame.
	budget := config.ResolveRelayQueueMemoryBudget(0, memlimit.Basis{Bytes: 1 << 30})
	assert.GreaterOrEqual(t, budget.MaxFrame,
		int64(channelwire.WSReadLimit)+sendq.DefaultFrameOverhead+sendq.DefaultControlReserve)
}

// TestRelayWriter_DrawsItsByteBudgetFromThePool pins that the relay has no
// per-connection byte constant left to drift from the pool: a writer given a
// small pool must be bounded by THAT number, which is the whole point of
// replacing the old 32 MiB constant with a shared budget.
func TestRelayWriter_DrawsItsByteBudgetFromThePool(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const capacity = 4 << 20 // 4 MiB -- far below the retired 32 MiB constant
	pool := sendq.NewPool(sendq.PoolConfig{Capacity: capacity})
	sheds := &shedRecorder{}
	w := newRelayWriter(ctx, pool, parkForeverWrite, cancel, sheds.closeShedChannel, endpointChannel, "user-1", "conn-1")

	const chunk = 256 << 10
	var (
		err  error
		peak int64
	)
	for i := 0; err == nil && i < (capacity/chunk)+4; i++ {
		if err = w.enqueue(relayFrameOfSize(uint64(i), chunk)); err == nil {
			// Read WHILE the frames are still queued. Sampling after the loop
			// measures nothing: the enqueue that fails sheds the channel, which
			// removes its queue and refunds every byte -- so pool.Used() is exactly
			// 0 by then and the ceiling assertion below could not fail however
			// badly admission had overshot.
			peak = max(peak, pool.Used())
		}
	}

	require.ErrorIs(t, err, errRelayChannelShed,
		"the pool's capacity, not a per-connection constant, must bound the queue")
	assert.Positive(t, peak, "the writer must actually have charged the pool")
	assert.LessOrEqual(t, peak, int64(capacity),
		"a lone writer must never charge the pool past its capacity")
	assert.Equal(t, []string{"ch-1"}, sheds.waitFor(t, 1))
}

// TestRelayWriter_LeavesThePoolCleanOnClose pins that a connection returns its
// charge and its membership. A leak here shrinks every surviving connection's
// guaranteed floor for the life of the process, and would only be visible as
// unexplained disconnects days later.
func TestRelayWriter_LeavesThePoolCleanOnClose(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool := sendq.NewMaxBytesPoolForTest()
	w := newRelayWriter(ctx, pool, parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	// TWO frames, not one. The charge is released at pop, before the write, so
	// with a single frame the drain goroutine can take it and drop the total
	// back to zero before the precondition below reads it -- which made this
	// test's "there was something to return" fail intermittently, reporting a
	// leak-free writer as broken. parkForeverWrite blocks inside the first
	// write, so exactly one frame can ever be popped and the second is still
	// charged whenever this runs.
	require.NoError(t, w.enqueue(relayFrameOfSize(1, 64<<10)))
	require.NoError(t, w.enqueue(relayFrameOfSize(2, 64<<10)))
	require.Positive(t, pool.Used())

	// Closed twice on purpose: production does exactly this -- the drain
	// goroutine's deferred Close plus the handler's own -- and a
	// non-idempotent detach would double-count both ledgers.
	w.close()
	w.close()

	assert.Zero(t, pool.Used(), "a closed connection must return every charged byte")
	assert.Zero(t, pool.Members(), "a closed connection must return its pool slot")
}

// TestRelayWriter_EnqueueDoesNotBlockOnTheSocket is the property the
// whole type exists for: the hub's per-worker read loop calls this
// inline, so it must return without touching the network. A peer that
// never reads makes the drain goroutine park on Write; enqueue must
// still return promptly.
func TestRelayWriter_EnqueueDoesNotBlockOnTheSocket(t *testing.T) {
	t.Parallel()

	received := make(chan *leapmuxv1.ChannelMessage)
	// received is unbuffered and nobody reads it -- but the client's
	// read loop is what matters for backpressure. Use a pair and stop
	// the client from draining by closing received and not consuming.
	// Leave the client open but stop its reader from freeing the receive
	// window: nothing consumes received, so the reader goroutine blocks on
	// send and the socket eventually fills. Enqueue itself must not wait.
	writer := newRelayWriterPair(t, received)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 1000 {
			if err := writer.enqueue(relayTestFrame(uint64(i))); err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("enqueue blocked on the socket")
	}
}

// parkForeverWrite is the test Write stub for budget/teardown tests that
// do not need a live socket: the drain parks until cancelled so enqueue
// accounting can be exercised without freeing budget via a successful write.
func parkForeverWrite(ctx context.Context, _ *leapmuxv1.ChannelMessage) error {
	<-ctx.Done()
	return ctx.Err()
}

// TestRelayWriter_ShedsTheOverflowingChannelAndKeepsTheConnection pins that one
// channel that floods a tab's relay closes alone. Cancelling the connection
// instead closed every channel of the tab -- on every Worker -- for one
// channel's backlog.
func TestRelayWriter_ShedsTheOverflowingChannelAndKeepsTheConnection(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sheds := &shedRecorder{}
	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, sheds.closeShedChannel, endpointChannel, "user-1", "conn-1")

	const chunk = 1 << 20 // 1 MiB
	frames := int(sendq.DefaultMaxBytes / int64(chunk))
	var (
		err      error
		admitted int
	)
	for i := 0; i < frames+2; i++ {
		if err = w.enqueue(relayFrameOfSize(uint64(i), chunk)); err != nil {
			break
		}
		admitted++
	}

	require.ErrorIs(t, err, errRelayChannelShed, "the flooding channel is shed, not the connection")
	// It has to reject at the budget this test NAMES, not at some fraction of
	// it. A lone member used to settle at about half its pool, so this tripped
	// at 16 of the 32 frames the loop bound is written for and read as
	// exercising a saturated budget while only ever reaching the dynamic
	// branch. The floors NewMaxBytesPoolForTest pins are what make the bound
	// real; one frame of slack for the control reserve and one for the drain
	// goroutine's pop, which frees its charge before the write it then parks in.
	assert.GreaterOrEqual(t, admitted, frames-2,
		"a lone writer must be granted the whole DefaultMaxBytes, not a share of it")
	assert.False(t, w.inner.IsClosed())
	assert.Zero(t, w.inner.QueuedLen(), "the flooding channel's backlog is released")
	assert.Zero(t, w.inner.QueuedBytes())
	select {
	case <-ctx.Done():
		t.Fatal("one channel's backlog must not tear the connection down")
	default:
	}

	require.NoError(t, w.enqueue(&leapmuxv1.ChannelMessage{ChannelId: "ch-2", Ciphertext: []byte("reply")}),
		"another channel of the connection must still be served")
	assert.Equal(t, []string{"ch-1"}, sheds.waitFor(t, 1), "the owner is told to close the shed channel")

	// The handler forgets the lane once it returns, so a channel with that id
	// is admitted again -- and that is the only shed this flood caused.
	require.Eventually(t, func() bool { return w.inner.TryEnqueue(relayTestFrame(99)) }, 30*time.Second, time.Millisecond,
		"the writer must admit the channel again once its owner closed it")
	assert.Equal(t, []string{"ch-1"}, sheds.channels(), "the shed handler runs once")
}

// A frame with no channel id belongs to no channel, so its backlog has no
// channel to blame: the connection lane is never shed, and the writer gives up
// on the whole connection as it always did.
// The configuration reference tells an operator to search the log for these reasons, and to
// raise relay_bytes for the first one only.
//
// Not parallel, because the test captures the default logger.
func TestRelayWriter_LogsWhyItShedAChannel(t *testing.T) {
	budget := config.ResolveRelayQueueMemoryBudget(4<<20, memlimit.Basis{Bytes: 1 << 30})
	for _, tt := range []struct {
		name    string
		clients int
		reason  sendq.GiveUpReason
	}{
		{"too many connections for the memory", 16, sendq.GiveUpPoolPressure},
		{"one slow client", 1, sendq.GiveUpOverBudget},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := testutil.CaptureDefaultLogger(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			pool := sendq.NewPool(budget.PoolConfig())
			sheds := &shedRecorder{}
			writers := make([]*relayWriter, tt.clients)
			for i := range writers {
				writers[i] = newRelayWriter(ctx, pool, parkForeverWrite, cancel, sheds.closeShedChannel, endpointChannel, "user-1", fmt.Sprintf("conn-%d", i))
				parkTheDrain(t, writers[i])
			}
			// Every client falls behind at the same rate, until one channel is shed.
			for i := 0; !strings.Contains(logs.String(), "channel relay shed a channel"); i++ {
				_ = writers[i%len(writers)].enqueue(relayFrameOfSize(uint64(i), 64<<10))
				require.Less(t, i, 1<<12, "no channel was shed")
			}
			sheds.waitFor(t, 1)
			assert.Contains(t, logs.String(), "reason="+tt.reason.Label())
		})
	}
}

func TestRelayWriter_DisconnectsAClientWhoseBacklogHasNoChannel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sheds := &shedRecorder{}
	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, sheds.closeShedChannel, endpointChannel, "user-1", "conn-1")
	var err error
	for i := 0; err == nil && i < 64; i++ {
		err = w.enqueue(&leapmuxv1.ChannelMessage{Ciphertext: make([]byte, 1<<20)})
	}

	require.ErrorIs(t, err, errRelayWriterClosed)
	assert.True(t, w.inner.IsClosed())
	assert.Zero(t, w.inner.QueuedBytes(), "the backlog is released once the budget blows")
	select {
	case <-ctx.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("a backlog with no channel must tear the connection down")
	}
	assert.Empty(t, sheds.channels())
}

// TestRelayWriter_ACloseSentinelAtTheBudgetIsAdmitted pins that a close
// sentinel spends the control reserve. On the data path with no reserve, a
// close at the ceiling gave up on the writer, so closing one channel could
// itself close every channel of the connection.
func TestRelayWriter_ACloseSentinelAtTheBudgetIsAdmitted(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	parkTheDrain(t, w)
	fillRelayDataBudget(t, w)
	queuedBytes, queuedLen := w.inner.QueuedBytes(), w.inner.QueuedLen()

	require.NoError(t, w.enqueue(channelwire.CloseNotification("ch-2")),
		"a close at the ceiling must be admitted")
	select {
	case <-ctx.Done():
		t.Fatal("a close at the ceiling must not tear the connection down")
	default:
	}
	assert.Equal(t, queuedLen+1, w.inner.QueuedLen())
	assert.Equal(t, queuedBytes+sendq.DefaultFrameOverhead, w.inner.QueuedBytes(),
		"the close is charged on its own, and no channel was shed to make room for it")
}

func TestRelayWriter_ClosesTheConnectionWhenBothBudgetsRefuseAClose(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	parkTheDrain(t, w)
	fillRelayDataBudget(t, w)
	closes := int(sendq.DefaultControlReserve / sendq.DefaultFrameOverhead)
	for i := range closes {
		require.NoError(t, w.enqueue(channelwire.CloseNotification("ch-2")), "close %d fits the reserve", i)
	}

	assert.ErrorIs(t, w.enqueue(channelwire.CloseNotification("ch-3")), errRelayControlRefused)
	assert.True(t, w.inner.IsClosed())
	assert.ErrorIs(t, ctx.Err(), context.Canceled, "a dropped close requires connection teardown")
	assert.Zero(t, w.inner.QueuedBytes())
	assert.ErrorIs(t, w.enqueue(relayTestFrame(1)), errRelayWriterClosed)
}

// A close sentinel refused by both budgets tears the relay down as a give-up,
// so the relay's OnGiveUp callback runs and marks GaveUp.
func TestRelayWriter_ControlRefusalFiresOnGiveUp(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	parkTheDrain(t, w)
	fillRelayDataBudget(t, w)
	closes := int(sendq.DefaultControlReserve / sendq.DefaultFrameOverhead)
	for i := range closes {
		require.NoError(t, w.enqueue(channelwire.CloseNotification("ch-2")), "close %d fits the reserve", i)
	}

	require.ErrorIs(t, w.enqueue(channelwire.CloseNotification("ch-3")), errRelayControlRefused)
	assert.True(t, w.inner.GaveUp(), "a refused close sentinel must record a give-up")
	assert.True(t, w.inner.IsClosed())
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}

func TestRelayWriter_AdmitsACloseInTheSharedBudgetAfterSpendingTheReserve(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	parkTheDrain(t, w)
	closes := int(sendq.DefaultControlReserve / sendq.DefaultFrameOverhead)
	for i := range closes {
		require.NoError(t, w.enqueue(channelwire.CloseNotification("ch-2")), "close %d fits the reserve", i)
	}

	require.NoError(t, w.enqueue(channelwire.CloseNotification("ch-3")))
	assert.Equal(t, closes+1, w.inner.QueuedLen())
	assert.Equal(t, sendq.DefaultControlReserve+sendq.DefaultFrameOverhead, w.inner.QueuedBytes())
	assert.NoError(t, ctx.Err())
}

// TestRelayWriter_EnqueueAfterCloseReports pins that a caller handing
// frames to a torn-down connection learns about it via the hub's closed
// sentinel, so channelmgr stops routing to a dead sender.
func TestRelayWriter_EnqueueAfterCloseReports(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	require.NoError(t, w.enqueue(relayTestFrame(1)))
	w.close()

	assert.ErrorIs(t, w.enqueue(relayTestFrame(2)), errRelayWriterClosed)
	assert.ErrorIs(t, w.enqueue(channelwire.CloseNotification("ch-1")), errRelayWriterClosed,
		"a close on a torn-down connection reports the connection, not a full reserve")
	assert.Zero(t, w.inner.QueuedLen(), "close discards the backlog rather than pinning it")
}

// TestRelayWriter_MapsSendqClosedToHubSentinel pins that callers see the
// hub-local sentinel, not sendq.ErrClosed -- channelmgr and BindUser
// match on errRelayWriterClosed.
func TestRelayWriter_MapsSendqClosedToHubSentinel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	w.close()
	err := w.enqueue(relayTestFrame(1))
	require.ErrorIs(t, err, errRelayWriterClosed)
	assert.NotErrorIs(t, err, sendq.ErrClosed,
		"enqueue must map sendq.ErrClosed to errRelayWriterClosed, not wrap it")
}

// TestRelayWriter_PreservesFrameOrder pins that the hub wrapper still
// delivers an ordered stream through a live websocket -- the end-to-end
// wiring sendq alone cannot assert.
func TestRelayWriter_PreservesFrameOrder(t *testing.T) {
	t.Parallel()

	received := make(chan *leapmuxv1.ChannelMessage, 64)
	writer := newRelayWriterPair(t, received)

	const frames = 32
	for i := range frames {
		require.NoError(t, writer.enqueue(relayTestFrame(uint64(i))))
	}

	for i := range frames {
		select {
		case got := <-received:
			require.Equal(t, uint64(i), channelwiretest.MarkOf(got), "frames must arrive in enqueue order")
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d frames arrived", i, frames)
		}
	}
}

// relayPairOptions tunes newRelayWriterPairWith. A zero value gives the
// writer of newRelayWriterPair.
type relayPairOptions struct {
	// pool is the writer's budget; nil means NewMaxBytesPoolForTest.
	pool *sendq.Pool
	// closeShedChannel is the writer's shed handler; nil means
	// ignoreShedChannel.
	closeShedChannel func(channelID string)
	// gate, when not nil, holds every socket write until it is closed, so a
	// test can fill the queue deterministically behind a live socket.
	gate <-chan struct{}
}

// newRelayWriterPair stands up a real websocket pair and returns a
// relayWriter bound to the server side. Every message the server writes
// is decoded onto received.
func newRelayWriterPair(t *testing.T, received chan *leapmuxv1.ChannelMessage) *relayWriter {
	t.Helper()
	return newRelayWriterPairWith(t, received, relayPairOptions{})
}

// newRelayWriterPairWith is newRelayWriterPair with options.
//
// Teardown is owned here, in one t.Cleanup with an explicit order, and the
// order matters. The server handler parks on <-ctx.Done(), so closing the
// CLIENT first writes a close frame to a peer that will never reply, and
// coder/websocket then blocks the full 5s closing-handshake timeout: a flat
// 5s of dead wall time per test. Cancelling first releases the handler, so
// the client's handshake completes immediately.
func newRelayWriterPairWith(t *testing.T, received chan *leapmuxv1.ChannelMessage, opts relayPairOptions) *relayWriter {
	t.Helper()

	pool := opts.pool
	if pool == nil {
		pool = sendq.NewMaxBytesPoolForTest()
	}
	closeShedChannel := opts.closeShedChannel
	if closeShedChannel == nil {
		closeShedChannel = ignoreShedChannel
	}

	ctx, cancel := context.WithCancel(context.Background())

	var (
		mu       sync.Mutex
		srvConn  *websocket.Conn
		accepted = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		srvConn = c
		mu.Unlock()
		close(accepted)
		<-ctx.Done()
		_ = c.Close(websocket.StatusNormalClosure, "")
	}))

	client, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):], nil)
	require.NoError(t, err)
	client.SetReadLimit(channelwire.WSReadLimit)

	t.Cleanup(func() {
		cancel()
		_ = client.Close(websocket.StatusNormalClosure, "")
		srv.Close()
	})

	select {
	case <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("server did not accept the websocket")
	}

	go func() {
		for {
			msg, err := channelwire.ReadChannelMessage(ctx, client)
			if err != nil {
				return
			}
			select {
			case received <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()

	mu.Lock()
	conn := srvConn
	mu.Unlock()
	write := func(writeCtx context.Context, msg *leapmuxv1.ChannelMessage) error {
		if opts.gate != nil {
			select {
			case <-opts.gate:
			case <-writeCtx.Done():
				return writeCtx.Err()
			}
		}
		return channelwire.WriteChannelMessage(writeCtx, conn, msg)
	}
	return newRelayWriter(ctx, pool, write, cancel, closeShedChannel, endpointChannel, "user-1", "conn-1")
}

// The close of a shed channel travels the same queue as the frames of the
// channels that survive. It must reach the frontend after the frames that were
// queued before it, and no data frame of the shed channel may follow it: the
// frontend would read a frame for a channel it already retired.
func TestRelayWriter_CloseSentinelOfAShedChannelIsDelivered(t *testing.T) {
	t.Parallel()

	received := make(chan *leapmuxv1.ChannelMessage, 1024)
	gate := make(chan struct{})
	var (
		writer *relayWriter
		sheds  = make(chan string, 1)
	)
	// The owner's answer to a shed, as ServeHTTP gives it: removing the channel
	// sends its close sentinel through this same writer.
	closeShedChannel := func(channelID string) {
		assert.NoError(t, writer.enqueue(channelwire.CloseNotification(channelID)))
		sheds <- channelID
	}
	const budget = 4 << 20
	writer = newRelayWriterPairWith(t, received, relayPairOptions{
		pool:             sendq.NewPool(sendq.PoolConfig{Capacity: budget, MinFloor: budget, MaxFloor: budget}),
		closeShedChannel: closeShedChannel,
		gate:             gate,
	})
	reply := func(id uint64) *leapmuxv1.ChannelMessage {
		return channelwiretest.MarkedFrame("ch-2", id, 0)
	}

	// The drain takes the first frame and waits at the gate, so every later
	// frame stays queued until the test opens it.
	require.NoError(t, writer.enqueue(reply(0)))
	require.Eventually(t, func() bool { return writer.inner.QueuedLen() == 0 }, 30*time.Second, time.Millisecond,
		"precondition: the drain waits at the gate")

	// ch-1 floods, with a reply of ch-2 between its frames, until it is shed.
	var (
		err  error
		last uint64
	)
	for i := uint64(1); err == nil && i < 1000; i++ {
		require.NoError(t, writer.enqueue(reply(i)))
		last = i
		err = writer.enqueue(&leapmuxv1.ChannelMessage{ChannelId: "ch-1", Ciphertext: make([]byte, 60<<10)})
	}
	require.ErrorIs(t, err, errRelayChannelShed)
	select {
	case shed := <-sheds:
		require.Equal(t, "ch-1", shed)
	case <-time.After(30 * time.Second):
		t.Fatal("the shed handler did not run")
	}
	after := last + 1
	require.NoError(t, writer.enqueue(reply(after)))
	close(gate)

	var (
		replies []uint64
		closes  int
	)
	for done := false; !done; {
		select {
		case msg := <-received:
			switch msg.GetChannelId() {
			case "ch-2":
				replies = append(replies, channelwiretest.MarkOf(msg))
				done = channelwiretest.MarkOf(msg) == after
			case "ch-1":
				require.True(t, channelwire.IsCloseNotification(msg),
					"no data frame of the shed channel may reach the frontend")
				// Replies 0 to last-1 were queued before the enqueue that shed
				// ch-1 began. Reply `last` may be on either side of the close:
				// when its own enqueue sheds ch-1, the handler's close races its
				// retry.
				require.GreaterOrEqual(t, len(replies), int(last),
					"the close arrives after every reply that was queued before the shed")
				closes++
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("only %d replies arrived", len(replies))
		}
	}
	want := make([]uint64, 0, after+1)
	for id := uint64(0); id <= after; id++ {
		want = append(want, id)
	}
	assert.Equal(t, want, replies, "the surviving channel's frames keep their order")
	assert.Equal(t, 1, closes, "the shed channel's close arrives once")
}

// A stall means the socket itself is dead, and every channel shares it. Lanes
// must not soften that: the stall limit still ends the whole connection.
func TestRelayWriter_StallStillDropsTheConnection(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sheds := &shedRecorder{}
	w := newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), func(context.Context, *leapmuxv1.ChannelMessage) error {
		return nil
	}, cancel, sheds.closeShedChannel, endpointChannel, "user-1", "conn-1")
	// One frame through the drain first. Flush returns once its write has
	// finished, so the drain goroutine is idle before the test replaces its
	// clock.
	require.NoError(t, w.enqueue(relayTestFrame(0)))
	flushCtx, cancelFlush := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFlush()
	require.NoError(t, w.inner.Flush(flushCtx))

	// Every read of this clock is relayMaxStall and a second after the read
	// before it, so the next drain finds its frame unwritten past the limit.
	// SetLastProgressForTest cannot stage this: a drain restarts the stall
	// clock when it wakes.
	var reads atomic.Int64
	base := time.Now()
	w.inner.SetNowForTest(func() time.Time {
		return base.Add(time.Duration(reads.Add(1)) * (relayMaxStall + time.Second))
	})
	require.NoError(t, w.enqueue(relayTestFrame(1)))

	select {
	case <-ctx.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("a stalled socket must tear the connection down")
	}
	assert.True(t, w.inner.GaveUp())
	assert.Empty(t, sheds.channels(), "a stall closes the connection, not one channel")
}

// TestRelayWriter_AWedgedTabDoesNotDropAHealthyOne is the property an operator
// cares about: two browser tabs sharing the Hub's budget, one of them wedged.
//
// The naive shared-pool rule -- refuse whoever asks once the budget is full --
// drops whichever connection sends NEXT. Terminal output is one frame per PTY
// read, so that is every active tab at once, each of which reconnects and
// replays from the DB and refills the pool. The healthy tab must survive, and
// the memory must come from the connection that is actually holding it.
func TestRelayWriter_AWedgedTabDoesNotDropAHealthyOne(t *testing.T) {
	t.Parallel()

	pool := sendq.NewPool(sendq.PoolConfig{Capacity: 8 << 20})

	wedgedCtx, wedgedCancel := context.WithCancel(context.Background())
	defer wedgedCancel()
	wedgedSheds := &shedRecorder{}
	wedged := newRelayWriter(wedgedCtx, pool, parkForeverWrite, wedgedCancel, wedgedSheds.closeShedChannel, endpointChannel, "user-1", "wedged")

	healthyCtx, healthyCancel := context.WithCancel(context.Background())
	defer healthyCancel()
	healthySheds := &shedRecorder{}
	healthy := newRelayWriter(healthyCtx, pool, parkForeverWrite, healthyCancel, healthySheds.closeShedChannel, endpointChannel, "user-2", "healthy")

	// Fill the wedged tab right up to what the pool will grant it. enqueue is
	// the production path, so it stops by shedding the hoarding channel --
	// which is the correct outcome for the channel that is hoarding, and
	// exactly what must NOT happen to the other tab.
	var err error
	for i := 0; err == nil; i++ {
		err = wedged.enqueue(relayFrameOfSize(uint64(i), 256<<10))
	}
	require.ErrorIs(t, err, errRelayChannelShed, "the hoarding channel is the one that goes")
	assert.Equal(t, []string{"ch-1"}, wedgedSheds.waitFor(t, 1))

	// Refill the pool from OTHER connections, because the shed above refunded
	// everything the wedged tab held. Without this the healthy tab meets an
	// EMPTY pool and is admitted by any rule at all -- including the naive
	// "refuse whoever asks next" this test exists to rule out, which is why it
	// used to pass against both.
	var ballast []*sendq.SharedMember
	t.Cleanup(func() {
		for _, m := range ballast {
			held := m.Charged()
			m.Release(held, held)
			m.Detach()
		}
	})
	for pool.Used() < int64(8<<20) {
		m := pool.AttachShared(func(error) {})
		ballast = append(ballast, m)
		if m.Admit(1<<20, 1<<20) != sendq.Admitted {
			break
		}
	}
	require.GreaterOrEqual(t, pool.Used(), int64(8<<20),
		"the healthy tab must be asking a pool with nothing left")

	// The healthy tab keeps delivering anyway: its guaranteed working set is
	// what a full pool may not take from it.
	for i := range 32 {
		require.NoError(t, healthy.enqueue(relayFrameOfSize(uint64(i), 8<<10)),
			"a tab with a near-empty queue must never be dropped for another tab's backlog")
	}
	assert.False(t, healthy.inner.IsClosed())
	assert.Empty(t, healthySheds.channels(), "no channel of the healthy tab may be shed")
	select {
	case <-healthyCtx.Done():
		t.Fatal("the healthy tab's connection was cancelled")
	default:
	}
}

// TestRelayWriter_RefusesToBuildWithoutABudget pins that a composition which
// forgot the pool fails at wiring time.
//
// The failure it prevents is silent: a nil pool would mean an unbounded
// per-connection queue -- precisely the defect the pool exists to close -- and
// nothing about a running Hub would look wrong until it ran out of memory.
// A nil shed handler would leave a shed channel open on the Hub and the Worker
// while the writer refused its frames forever.
func TestRelayWriter_RefusesToBuildWithoutABudget(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	assert.PanicsWithValue(t, "newRelayWriter: pool is required", func() {
		newRelayWriter(ctx, nil, parkForeverWrite, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	})
	assert.PanicsWithValue(t, "newRelayWriter: write is required", func() {
		newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), nil, cancel, ignoreShedChannel, endpointChannel, "user-1", "conn-1")
	})
	assert.PanicsWithValue(t, "newRelayWriter: closeShedChannel is required", func() {
		newRelayWriter(ctx, sendq.NewMaxBytesPoolForTest(), parkForeverWrite, cancel, nil, endpointChannel, "user-1", "conn-1")
	})
}

// Each class of relay has its own pool, and only the pool of the control relay has a
// setting. An operator therefore needs the endpoint in each record of a full queue.
//
// Not parallel: it captures the default logger.
func TestRelayWriter_LogsItsEndpointWhenTheQueueIsFull(t *testing.T) {
	for _, endpoint := range []string{endpointChannel, endpointChannelMedia} {
		t.Run(endpoint, func(t *testing.T) {
			logged := testutil.CaptureDefaultLogger(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sheds := &shedRecorder{}
			w := newRelayWriter(ctx, sendq.NewPool(sendq.PoolConfig{Capacity: 4 << 20}), parkForeverWrite, cancel,
				sheds.closeShedChannel, endpoint, "user-1", "conn-"+t.Name())
			t.Cleanup(w.close)

			var err error
			for i := 0; err == nil && i < 20; i++ {
				err = w.enqueue(relayFrameOfSize(uint64(i), 256<<10))
			}
			require.ErrorIs(t, err, errRelayChannelShed)
			sheds.waitFor(t, 1)
			w.inner.GiveUp(sendq.GiveUpOverBudget, errRelayControlRefused)

			for _, message := range []string{"channel relay shed a channel", "channel relay dropping connection"} {
				line := logLineWith(t, logged.String(), message, "conn_id=conn-"+t.Name()+" ")
				assert.Contains(t, line, "endpoint="+endpoint+" ")
			}
		})
	}
}

// logLineWith returns the one record of logged whose text contains message and connection.
// The logger belongs to the process, so a writer of an earlier test can still log its end.
func logLineWith(t *testing.T, logged, message, connection string) string {
	t.Helper()
	var found []string
	for line := range strings.SplitSeq(logged, "\n") {
		if strings.Contains(line, message) && strings.Contains(line, connection) {
			found = append(found, line)
		}
	}
	require.Len(t, found, 1, message)
	return found[0]
}
