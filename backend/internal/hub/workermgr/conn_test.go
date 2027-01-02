package workermgr

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire/channelwiretest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// testHello is the WorkerHello every Conn in this package's tests is built
// with: a Worker presenting the complete post-quantum key set from
// workerkeystest. workermgrtest builds the same set from the same fixture,
// because it imports this package and this package's tests cannot import it
// back.
func testHello() *leapmuxv1.WorkerHello {
	return &leapmuxv1.WorkerHello{
		Keys:           workerkeystest.Keys(workerkeystest.SeededWorkerFill),
		EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
	}
}

func TestConnSendReturnsWhileWriteParked(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	conn, pump := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.Send(channelMsg(1)))
	drainErr := make(chan error, 1)
	go func() { drainErr <- pump.Drain() }()
	<-started

	sendDone := make(chan error, 1)
	go func() { sendDone <- conn.Send(channelMsg(2)) }()
	select {
	case err := <-sendDone:
		require.NoError(t, err, "Send must return while a drain write is parked")
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Send blocked behind a parked drain write")
	}
}

// A backlog that belongs to no channel -- here, channel frames with no channel
// id -- rides the connection lane, which is never shed: no channel is to blame,
// so the Worker connection fences as it always did.
func TestConnOverBudgetWithoutAChannelFencesAndCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {} // never drain — fill the queue
		},
		OnChannelShed: func(channelID string) {
			t.Errorf("a backlog with no channel shed channel %q", channelID)
		},
		Hello: testHello(),
	})
	t.Cleanup(conn.Fence)

	const chunk = 1 << 20
	var err error
	for range int(sendq.DefaultMaxBytes/int64(chunk)) + 4 {
		err = conn.Send(&leapmuxv1.ConnectResponse{
			Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
				ChannelMessage: &leapmuxv1.ChannelMessage{
					Ciphertext: make([]byte, chunk),
				},
			},
		})
		if err != nil {
			break
		}
	}
	require.ErrorIs(t, err, ErrConnectionClosed)
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("over-budget give-up must cancel the conn")
	}
	assert.ErrorIs(t, conn.Send(channelMsg(1)), ErrConnectionClosed)
}

// ignoreChannelShed is the shed handler of a Conn whose test never sheds a
// channel.
func ignoreChannelShed(string) {}

// channelFrame is a data frame of channelID with n bytes of ciphertext.
func channelFrame(channelID string, id uint64, n int) *leapmuxv1.ConnectResponse {
	return &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: channelwiretest.MarkedFrame(channelID, id, n),
		},
	}
}

// shedHandler is a Conn's shed handler that reports each call and then waits
// until the test releases it, so a test can act while the channel is still
// shed and the queue still refuses its frames.
type shedHandler struct {
	shed    chan string
	release chan struct{}
}

func newShedHandler() *shedHandler {
	return &shedHandler{shed: make(chan string, 8), release: make(chan struct{})}
}

func (h *shedHandler) onChannelShed(channelID string) {
	h.shed <- channelID
	<-h.release
}

// next waits for the next shed. The handler runs on a goroutine of its own.
func (h *shedHandler) next(t *testing.T) string {
	t.Helper()
	select {
	case channelID := <-h.shed:
		return channelID
	case <-time.After(30 * time.Second):
		t.Fatal("the shed handler did not run")
		return ""
	}
}

// floodChannel sends 1 MiB frames of channelID until Send refuses one.
func floodChannel(conn *Conn, channelID string) error {
	const chunk = 1 << 20
	for i := range int(sendq.DefaultMaxBytes/int64(chunk)) + 4 {
		if err := conn.Send(channelFrame(channelID, uint64(i), chunk)); err != nil {
			return err
		}
	}
	return nil
}

// One channel that floods the Hub's queue to a Worker closes alone. Fencing the
// connection instead dropped every channel of every client on that Worker.
func TestConnSendShedsTheOverflowingChannelWithoutFencing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := newShedHandler()
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {} // never drain — fill the queue
		},
		OnChannelShed: handler.onChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	err := floodChannel(conn, "ch-1")
	require.ErrorIs(t, err, ErrChannelShed, "the flooding channel is shed, not the connection")
	select {
	case <-conn.Done():
		t.Fatal("one channel's backlog must not fence the Worker connection")
	default:
	}
	assert.False(t, conn.GaveUp())
	assert.NoError(t, conn.Send(channelFrame("ch-2", 1, 16)), "another channel must still be served")
	assert.Equal(t, "ch-1", handler.next(t), "the owner is told to close the shed channel")

	// Until the owner has closed the channel, its frames are refused.
	assert.ErrorIs(t, conn.Send(channelFrame("ch-1", 99, 16)), ErrChannelShed)
	close(handler.release)
	require.Eventually(t, func() bool { return conn.Send(channelFrame("ch-1", 100, 16)) == nil }, 30*time.Second, time.Millisecond,
		"the queue admits the channel again once its owner closed it")
	select {
	case channelID := <-handler.shed:
		t.Fatalf("the flood shed %q a second time", channelID)
	default:
	}
}

// SendWait refuses a frame of a shed channel as Send does. A request that waits
// for room must not queue a frame for a channel that is being closed, and its
// caller must not read the refusal as a lost Worker connection.
func TestConnSendWaitRefusesAFrameOfAShedChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := newShedHandler()
	defer close(handler.release)
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: handler.onChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.ErrorIs(t, floodChannel(conn, "ch-1"), ErrChannelShed)
	require.Equal(t, "ch-1", handler.next(t))

	waitCtx, cancelWait := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelWait()
	err := conn.SendWait(waitCtx, channelFrame("ch-1", 99, 16))
	require.ErrorIs(t, err, ErrChannelShed)
	assert.NotErrorIs(t, err, ErrConnectionClosed)
	assert.NoError(t, conn.SendWait(waitCtx, channelFrame("ch-2", 1, 16)), "another channel is admitted")
	select {
	case <-conn.Done():
		t.Fatal("a refused frame of a shed channel must not fence the connection")
	default:
	}
}

// The close of a shed channel goes through SendControl. It must be admitted
// while the channel is still shed, or the Worker would never hear that the
// channel closed.
func TestConnSendControlForAShedChannelIsAdmitted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	handler := newShedHandler()
	defer close(handler.release)
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: handler.onChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.ErrorIs(t, floodChannel(conn, "ch-1"), ErrChannelShed)
	require.Equal(t, "ch-1", handler.next(t))

	assert.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelClose{ChannelClose: &leapmuxv1.ChannelCloseNotification{ChannelId: "ch-1"}},
	}), "the close of the shed channel")
	assert.NoError(t, conn.SendControl(channelFrame("ch-1", 1, 16)),
		"the control path ignores the shed set, whatever the frame's channel")
	select {
	case <-conn.Done():
		t.Fatal("admitting a control frame must not fence the connection")
	default:
	}
}

func TestConnSendControlSucceedsWhenDataCeilingFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	ceiling := sendq.DefaultMaxBytes - sendq.DefaultControlReserve
	payload := sizedCiphertext(t, ceiling)
	require.NoError(t, conn.Send(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: &leapmuxv1.ChannelMessage{Ciphertext: payload},
		},
	}))
	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}), "control reserve must remain usable when the data ceiling is full")

	// A further data-path enqueue must give up (tear down), not merely refuse.
	assert.ErrorIs(t, conn.Send(channelMsg(99)), ErrConnectionClosed)
	select {
	case <-conn.Done():
	default:
		t.Fatal("over-budget data Send must fence via give-up")
	}
}

func TestConnSendControlFencesWhenFullySaturated(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	// Fill via the control path until TryEnqueueControl refuses. Control
	// saturating the full MaxBytes budget Fences — same recovery policy as
	// the worker's TrySendOrReset.
	controlFrame := &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}
	refused := false
	for range 1 << 20 {
		if err := conn.SendControl(controlFrame); err != nil {
			require.ErrorIs(t, err, ErrControlSaturated)
			refused = true
			break
		}
	}
	require.True(t, refused, "control path must eventually hit MaxBytes")
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("SendControl must fence when the control budget is exhausted")
	}
}

func TestConnFlushReturnsImmediatelyWhenIdle(t *testing.T) {
	conn, _ := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.NoError(t, conn.Flush(ctx))
}

func TestConnDrainWriteErrorFences(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			return errors.New("stream reset")
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	require.Error(t, pump.Drain())
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("write failure must give up and fence")
	}
	assert.ErrorIs(t, conn.Send(channelMsg(1)), ErrConnectionClosed)
}

func TestConnFenceIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var cancels atomic.Int32
	conn, _ := NewConn(ctx, func() {
		cancels.Add(1)
		cancel()
	}, ConnConfig{
		WorkerID:      "w1",
		Owner:         "u1",
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})

	conn.Fence()
	conn.Fence()
	assert.Equal(t, int32(1), cancels.Load(), "cancel runs at most once")
	assert.ErrorIs(t, conn.Send(channelMsg(1)), ErrConnectionClosed)
}

// sizedCiphertext returns a ciphertext whose ConnectResponse charges exactly
// targetBytes against the sendq budget (proto.Size + sendq.DefaultFrameOverhead).
func sizedCiphertext(t *testing.T, targetBytes int64) []byte {
	t.Helper()
	lo, hi := int64(0), targetBytes
	best := int64(-1)
	for lo <= hi {
		mid := (lo + hi) / 2
		msg := &leapmuxv1.ConnectResponse{
			Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
				ChannelMessage: &leapmuxv1.ChannelMessage{Ciphertext: make([]byte, mid)},
			},
		}
		charged := int64(proto.Size(msg)) + sendq.DefaultFrameOverhead
		if charged <= targetBytes {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	require.GreaterOrEqual(t, best, int64(0))
	return make([]byte, best)
}

func TestConnDoneClosesOnFence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID:      "w1",
		Owner:         "u1",
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	conn.Fence()
	select {
	case <-conn.Done():
	default:
		t.Fatal("Fence must close Done")
	}
}

func TestConnDrainAfterFenceWritesNothing(t *testing.T) {
	var wrote int
	conn, pump := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			wrote++
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{}))
	conn.Fence()
	require.NoError(t, pump.Drain())
	assert.Zero(t, wrote, "Drain after Fence must not write discarded frames")
}

func TestConnFlushWaitsForEveryQueuedFrame(t *testing.T) {
	var mu sync.Mutex
	var wrote []int
	gate := make(chan struct{})

	conn, pump := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(_ context.Context, msg *leapmuxv1.ConnectResponse) error {
			<-gate
			mu.Lock()
			wrote = append(wrote, int(channelwiretest.MarkOf(msg.GetChannelMessage())))
			mu.Unlock()
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.Send(channelMsg(1)))
	require.NoError(t, conn.Send(channelMsg(2)))

	flushDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		flushDone <- conn.Flush(ctx)
	}()

	drainDone := make(chan error, 1)
	go func() { drainDone <- pump.Drain() }()

	select {
	case err := <-flushDone:
		t.Fatalf("Flush returned before any frame reached the transport: %v", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(gate)
	require.NoError(t, <-drainDone)
	require.NoError(t, <-flushDone)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []int{1, 2}, wrote)
}

// The handshake a Conn reports is a snapshot of the hello it was built with:
// neither the caller's hello nor a returned response is shared with it, so no
// later write can make two answers for one connection disagree.
func TestConnHandshakeIsAnImmutableSnapshot(t *testing.T) {
	expected := testHello()
	hello := testHello()
	conn, _ := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         hello,
	})
	t.Cleanup(conn.Fence)

	changedKeys := workerkeystest.Keys(0x6b)
	// Mutate both the hello fields and the key bytes that existed at construction.
	hello.EncryptionMode = leapmuxv1.EncryptionMode(98)
	copy(hello.Keys.P521, changedKeys.P521)
	hello.Keys.Mlkem = nil

	first := conn.Handshake()
	require.Equal(t, expected.GetEncryptionMode(), first.GetEncryptionMode())
	require.True(t, proto.Equal(expected.GetKeys(), first.GetKeys()))

	first.EncryptionMode = leapmuxv1.EncryptionMode(99)
	copy(first.Keys.P521, changedKeys.P521)
	first.Keys.Slhdsa = nil

	second := conn.Handshake()
	assert.Equal(t, expected.GetEncryptionMode(), second.GetEncryptionMode())
	assert.True(t, proto.Equal(expected.GetKeys(), second.GetKeys()))
}

func TestNewConnRequiresAHello(t *testing.T) {
	assert.PanicsWithValue(t, "workermgr.NewConn: Hello is required", func() {
		NewConn(context.Background(), func() {}, ConnConfig{
			WorkerID:      "w1",
			Owner:         "u1",
			Pool:          sendq.NewMaxBytesPoolForTest(),
			Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
			OnChannelShed: ignoreChannelShed,
		})
	})
}

// A hello that carries no keys still answers with its mode, and with no keys
// rather than an empty key message, so a caller sees the same absence the
// worker sent.
func TestConnHandshakeKeepsAnAbsentKeyMessageAbsent(t *testing.T) {
	hello := &leapmuxv1.WorkerHello{EncryptionMode: leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM}
	conn, _ := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID:      "w1",
		Owner:         "u1",
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: ignoreChannelShed,
		Hello:         hello,
	})
	t.Cleanup(conn.Fence)

	handshake := conn.Handshake()
	assert.Equal(t, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, handshake.GetEncryptionMode())
	assert.Nil(t, handshake.GetKeys())
}

// Concurrent Handshake calls share nothing they could race on: each answer is
// its own message, built from a hello no one writes after construction.
func TestConnHandshakeIsSafeForConcurrentUse(t *testing.T) {
	conn, _ := NewConn(context.Background(), func() {}, ConnConfig{
		WorkerID:      "w1",
		Owner:         "u1",
		Pool:          sendq.NewMaxBytesPoolForTest(),
		Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			handshake := conn.Handshake()
			// Writing the answer must not reach the Conn or another caller.
			handshake.Keys.P521[0] = 0xff
		})
	}
	wg.Wait()
	assert.Equal(t, testHello().GetKeys().GetP521(), conn.Handshake().GetKeys().GetP521())
}

func TestSendPumpDrain_WritePanicDoesNotEscape(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			panic("worker stream already finished")
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))

	var drainErr error
	assert.NotPanics(t, func() {
		drainErr = pump.Drain()
	}, "a panicking write must not escape SendPump.Drain")
	require.Error(t, drainErr)
	select {
	case <-conn.Done():
	default:
		t.Fatal("panicking write must fence the conn")
	}
	assert.ErrorIs(t, conn.SendControl(&leapmuxv1.ConnectResponse{}), ErrConnectionClosed)
}

func TestConnSendWaitEnqueuesAndHonoursDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wrote atomic.Int32
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			wrote.Add(1)
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)
	go func() {
		for {
			select {
			case <-pump.Ready():
				_ = pump.Drain()
			case <-conn.Done():
				return
			}
		}
	}()

	require.NoError(t, conn.SendWait(context.Background(), channelMsg(1)))
	require.Eventually(t, func() bool { return wrote.Load() == 1 }, time.Second, 5*time.Millisecond)

	// Leave a never-drained conn one frame short of the data ceiling, then
	// park SendWait on a frame that cannot fit until budget frees.
	fillCtx, fillCancel := context.WithCancel(context.Background())
	defer fillCancel()
	fill, _ := NewConn(fillCtx, fillCancel, ConnConfig{
		WorkerID: "w2",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(fill.Fence)
	ceiling := sendq.DefaultMaxBytes - sendq.DefaultControlReserve
	pad := sizedCiphertext(t, ceiling-512)
	require.NoError(t, fill.Send(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: &leapmuxv1.ChannelMessage{Ciphertext: pad},
		},
	}))
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer waitCancel()
	blocked := &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: &leapmuxv1.ChannelMessage{Ciphertext: make([]byte, 1024)},
		},
	}
	require.ErrorIs(t, fill.SendWait(waitCtx, blocked), context.DeadlineExceeded)
}

func TestConnFlushReturnsErrConnectionClosedAfterDiscard(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	conn, _ := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			select {}
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	conn.Fence() // discards the queued frame without writing

	flushCtx, flushCancel := context.WithTimeout(context.Background(), time.Second)
	defer flushCancel()
	assert.ErrorIs(t, conn.Flush(flushCtx), ErrConnectionClosed,
		"Flush must map a discarded queue to ErrConnectionClosed, not success")
}

func TestConnFlushReturnsErrConnectionClosedOnWriteError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	var writeStarted sync.WaitGroup
	writeStarted.Add(1)
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			writeStarted.Done()
			<-release
			return fmt.Errorf("connection reset")
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	go func() {
		for {
			select {
			case <-pump.Ready():
				_ = pump.Drain()
			case <-conn.Done():
				return
			}
		}
	}()

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	writeStarted.Wait()

	flushed := make(chan error, 1)
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer flushCancel()
	go func() { flushed <- conn.Flush(flushCtx) }()
	close(release)

	select {
	case err := <-flushed:
		require.ErrorIs(t, err, ErrConnectionClosed,
			"Flush must map a refused write to ErrConnectionClosed, not success")
	case <-time.After(3 * time.Second):
		t.Fatal("Flush never returned after the write failed")
	}
	assert.True(t, conn.GaveUp())
}

// Caller Flush deadline on a still-open queue must stay a deadline error.
// Mapping every cancel to ErrConnectionClosed would hide a live slow peer.
func TestConnFlushPreservesCallerDeadlineWhenQueueStillOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	release := make(chan struct{})
	defer close(release)
	var writeStarted sync.WaitGroup
	writeStarted.Add(1)
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			writeStarted.Done()
			<-release
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	go func() {
		for {
			select {
			case <-pump.Ready():
				_ = pump.Drain()
			case <-conn.Done():
				return
			}
		}
	}()

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	writeStarted.Wait()

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer flushCancel()
	err := conn.Flush(flushCtx)
	require.ErrorIs(t, err, context.DeadlineExceeded,
		"Flush must not map a caller deadline to ErrConnectionClosed while the queue is open")
	assert.False(t, conn.GaveUp())
	assert.NotErrorIs(t, err, ErrConnectionClosed)
}

func TestSendPumpDrainTurnBoundsBatchAndResignals(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wrote atomic.Int32
	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			wrote.Add(1)
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	// Enqueue more frames than one DrainTurn admits (connDrainMaxFrames=32).
	const n = connDrainMaxFrames + 8
	for range n {
		require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
			Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
		}))
	}
	require.NoError(t, pump.DrainTurn())
	assert.Equal(t, int32(connDrainMaxFrames), wrote.Load(), "DrainTurn must stop at the frame budget")

	// Remaining frames re-signal Ready so the handler's select can turn again.
	select {
	case <-pump.Ready():
	case <-time.After(time.Second):
		t.Fatal("DrainTurn must re-signal Ready when frames remain")
	}
	require.NoError(t, pump.Drain())
	assert.Equal(t, int32(n), wrote.Load())
}

func TestSendPumpRePanicsConcurrentDrain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	conn, pump := NewConn(ctx, cancel, ConnConfig{
		WorkerID: "w1",
		Owner:    "u1",
		Pool:     sendq.NewMaxBytesPoolForTest(),
		Write: func(context.Context, *leapmuxv1.ConnectResponse) error {
			close(started)
			<-release
			return nil
		},
		OnChannelShed: ignoreChannelShed,
		Hello:         testHello(),
	})
	t.Cleanup(conn.Fence)

	require.NoError(t, conn.SendControl(&leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ReconcileNudge{ReconcileNudge: &leapmuxv1.ReconcileNudge{}},
	}))
	go func() { _ = pump.Drain() }()
	<-started

	assert.Panics(t, func() { _ = pump.Drain() },
		"concurrent Drain must re-panic as an ownership bug, not recover into an error")
}

func channelMsg(id uint64) *leapmuxv1.ConnectResponse {
	return &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: channelwiretest.MarkedFrame("", id, 0),
		},
	}
}

// TestNewConnRefusesToBuildWithoutABudget pins that a composition which forgot
// the worker pool fails at wiring time rather than running with an unbounded
// per-connection queue that nothing would flag until the Hub ran out of memory.
func TestNewConnRefusesToBuildWithoutABudget(t *testing.T) {
	t.Parallel()

	assert.PanicsWithValue(t, "workermgr.NewConn: Pool is required", func() {
		NewConn(context.Background(), func() {}, ConnConfig{
			WorkerID:      "w1",
			Owner:         "u1",
			Write:         func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
			OnChannelShed: ignoreChannelShed,
			Hello:         testHello(),
		})
	})
}

// A Conn whose queue sheds a channel that nobody closes would refuse that
// channel's frames forever, while the Hub and the frontend still held it open.
func TestNewConnRequiresAChannelShedHandler(t *testing.T) {
	t.Parallel()

	assert.PanicsWithValue(t, "workermgr.NewConn: OnChannelShed is required", func() {
		NewConn(context.Background(), func() {}, ConnConfig{
			WorkerID: "w1",
			Owner:    "u1",
			Pool:     sendq.NewMaxBytesPoolForTest(),
			Write:    func(context.Context, *leapmuxv1.ConnectResponse) error { return nil },
			Hello:    testHello(),
		})
	})
}

// A ConnConfig that omits its writer fails at wiring time, with the same
// message as each other required field, not at the first drain.
func TestNewConnRequiresAWriter(t *testing.T) {
	t.Parallel()

	assert.PanicsWithValue(t, "workermgr.NewConn: Write is required", func() {
		NewConn(context.Background(), func() {}, ConnConfig{
			WorkerID:      "w1",
			Owner:         "u1",
			Pool:          sendq.NewMaxBytesPoolForTest(),
			OnChannelShed: ignoreChannelShed,
			Hello:         testHello(),
		})
	})
}

func TestConnectionCancellationEndsAWriteWithoutAGiveUp(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Conn, context.CancelFunc)
	}{
		{"fence", func(conn *Conn, _ context.CancelFunc) { conn.Fence() }},
		{"parent cancellation", func(_ *Conn, cancel context.CancelFunc) { cancel() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := testutil.CaptureDefaultLogger(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			conn, pump := NewConn(ctx, cancel, ConnConfig{
				WorkerID: "w1",
				Owner:    "u1",
				Pool:     sendq.NewMaxBytesPoolForTest(),
				Write: func(writeCtx context.Context, _ *leapmuxv1.ConnectResponse) error {
					close(started)
					<-writeCtx.Done()
					return writeCtx.Err()
				},
				OnChannelShed: ignoreChannelShed,
				Hello:         testHello(),
			})
			t.Cleanup(conn.Fence)
			require.NoError(t, conn.Send(channelMsg(1)))
			drained := make(chan error, 1)
			go func() { drained <- pump.Drain() }()
			<-started
			tc.stop(conn, cancel)
			select {
			case err := <-drained:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(30 * time.Second):
				t.Fatal("cancellation did not release the write")
			}
			assert.NotContains(t, logs.String(), "writer gave up; fencing")
			select {
			case <-conn.Done():
			default:
				t.Fatal("connection stayed active")
			}
		})
	}
}

// Each kind of worker connection has its own pool, and only the pool of the control
// connection has a setting. An operator therefore needs the endpoint in each record of
// a full queue.
//
// Not parallel: it captures the default logger.
func TestConnLogsItsEndpointWhenTheQueueIsFull(t *testing.T) {
	write := func(context.Context, *leapmuxv1.ConnectResponse) error { return nil }
	for _, tc := range []struct {
		endpoint string
		newConn  func(ctx context.Context, cancel context.CancelFunc, onShed func(string)) *Conn
	}{
		{endpoint: EndpointWorker, newConn: func(ctx context.Context, cancel context.CancelFunc, onShed func(string)) *Conn {
			conn, _ := NewConn(ctx, cancel, ConnConfig{
				WorkerID: "w1", Owner: "u1", Pool: sendq.NewMaxBytesPoolForTest(), Write: write, OnChannelShed: onShed, Hello: testHello(),
			})
			return conn
		}},
		{endpoint: EndpointWorkerMedia, newConn: func(ctx context.Context, cancel context.CancelFunc, onShed func(string)) *Conn {
			conn, _ := NewMediaConn(ctx, cancel, MediaConnConfig{
				WorkerID: "w1", Owner: "u1", Pool: sendq.NewMaxBytesPoolForTest(), Write: write, OnChannelShed: onShed,
			})
			return conn
		}},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			logged := testutil.CaptureDefaultLogger(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			shed := make(chan string, 1)
			conn := tc.newConn(ctx, cancel, func(channelID string) { shed <- channelID })
			t.Cleanup(conn.Fence)
			fill := func(channelID string) error {
				var err error
				for i := 0; err == nil && i < 40; i++ {
					err = conn.Send(&leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
						ChannelMessage: &leapmuxv1.ChannelMessage{ChannelId: channelID, Ciphertext: make([]byte, 1<<20)},
					}})
				}
				return err
			}

			require.ErrorIs(t, fill("ch-1"), ErrChannelShed)
			require.Equal(t, "ch-1", <-shed)
			// Frames of no channel can only end the whole connection.
			require.ErrorIs(t, fill(""), ErrConnectionClosed)

			attribute := " endpoint=" + tc.endpoint + " "
			for _, message := range []string{"worker connect stream shed a channel", "worker connect stream writer gave up; fencing"} {
				assert.Regexp(t, message+".*"+attribute, logged.String())
			}
		})
	}
}
