package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// TestWriteFailure_DeadlineRemap pins writeFailure's contract, including the nil
// deadline the goroutine-free no-deadline send path now passes (replacing the old
// shared always-false neverExceeded sentinel). A nil deadline must be treated as
// "never exceeded" -- surfacing the error unremapped -- rather than dereferenced.
func TestWriteFailure_DeadlineRemap(t *testing.T) {
	base := errors.New("send failed")

	// The no-deadline fast path passes nil: the error surfaces as-is.
	assert.Equal(t, base, writeFailure(base, nil), "a nil deadline must pass the error through, not panic")

	// A deadline that has not fired also passes through.
	var d atomic.Bool
	assert.Equal(t, base, writeFailure(base, &d), "an un-exceeded deadline passes the error through")

	// A fired deadline remaps to os.ErrDeadlineExceeded so callers can test it via
	// os.IsTimeout / net.Error.Timeout.
	d.Store(true)
	assert.ErrorIs(t, writeFailure(base, &d), os.ErrDeadlineExceeded, "an exceeded deadline remaps to a timeout error")
}

// errTargetWriteFailed stands in for the error runAckLoop latches when the
// worker NAKs a frame because its write to the target failed.
var errTargetWriteFailed = errors.New("tunnel write rejected: broken pipe")

// fillSendWindow writes tunnelflow.WriteWindowFrames single-byte frames, leaving the send
// window full and every frame outstanding, so the next Write must park.
func fillSendWindow(t *testing.T, tc *Conn, ch *windowTestChannel) {
	t.Helper()
	for range tunnelflow.WriteWindowFrames {
		n, err := tc.Write([]byte("x"))
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	require.Equal(t, tunnelflow.WriteWindowFrames, ch.pendingAcks(), "the full window is outstanding")
}

func (c *recordingChannel) frameCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

func (c *seqRecordingChannel) frameCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

// A Write parked on a full send window must abort when a worker NAK latches
// writeErr while it waits. The send path polls writeErr exactly once on entry
// and the park is unbounded, so without watching the latch the parked chunk was
// marshalled and sent to a target the worker had already given up on -- and
// Write counted its bytes as written, reporting success for bytes that never
// reach the target, which is precisely what the entry poll exists to prevent.
func TestConnWriteParkedOnFullWindowAbortsOnLatchedNAK(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)
	fillSendWindow(t, tc, ch)

	type writeResult struct {
		n   int
		err error
	}
	done := make(chan writeResult, 1)
	go func() {
		n, err := tc.Write([]byte("blocked"))
		done <- writeResult{n, err}
	}()
	select {
	case <-done:
		t.Fatal("Write returned even though the send window was full")
	case <-time.After(50 * time.Millisecond):
	}

	// The worker NAKs an outstanding frame: its target write failed. That both
	// latches writeErr and frees a window slot, so the parked Write may well win
	// the slot -- it must still refuse to send.
	framesOutstanding := ch.pendingAcks()
	require.True(t, ch.nakOne(13, "write: broken pipe"), "the worker NAKs an outstanding frame")

	select {
	case res := <-done:
		require.Error(t, res.err, "the parked Write must abort once the NAK latches")
		assert.ErrorContains(t, res.err, "broken pipe",
			"the parked Write must surface the worker's terminal error")
		assert.Zero(t, res.n,
			"no byte of the parked chunk reached the target, so none may be reported written")
	case <-time.After(2 * time.Second):
		t.Fatal("a Write parked on a full send window ignored the latched write error")
	}

	assert.Equal(t, framesOutstanding-1, ch.pendingAcks(),
		"the aborted Write must put no further frame on the wire; only the NAKed one left the window")
}

// A NAK already latched when Write is called must stop the frame outright, even
// with the window wide open: the acquire's slot arm is always ready then, so the
// re-check AFTER winning a slot -- not the park's writeErr arm -- is what covers
// this.
func TestConnWriteWithLatchedNAKEmitsNoFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	tc.writeErr.Set(errTargetWriteFailed)
	n, err := tc.Write([]byte("doomed"))
	assert.ErrorIs(t, err, errTargetWriteFailed)
	assert.Zero(t, n)
	assert.Zero(t, ch.pendingAcks(), "no frame may reach the wire once writeErr is latched")
	assert.Zero(t, tc.sendWindow.InUse(), "the refused write must hold no window slot")
}

// A nil Set must be a no-op rather than latching a terminal state with no
// cause: closing Done while Err()==nil would make every reader selecting on Done
// observe "completed successfully" and return (0, nil), which io.Copy treats as
// "retry" -- a 100%-CPU busy-spin that never yields, EOFs, or errors. Latching
// only real errors keeps that footgun mechanically impossible at the type.
func TestLatchedErrSetNilIsNoOp(t *testing.T) {
	var l latchedErr

	l.Set(nil)
	select {
	case <-l.Done():
		t.Fatal("Done must not close on a nil Set: a reader would observe a bogus nil error and busy-spin")
	default:
	}
	assert.NoError(t, l.Err(), "Err stays nil before any real error is latched")

	// A subsequent real error latches normally -- the nil Set did not consume the
	// setOnce.
	want := errors.New("real failure")
	l.Set(want)
	select {
	case <-l.Done():
	default:
		t.Fatal("Done must close once a real error is latched")
	}
	assert.ErrorIs(t, l.Err(), want)

	// A nil Set after a real latch is a no-op: the first real error is retained.
	l.Set(nil)
	assert.ErrorIs(t, l.Err(), want, "a nil Set after a real latch must not clear it")
}

// CloseWrite must honor SetWriteDeadline when writeMu is contended: a Write
// parked on a full send window holds writeMu against a worker that stopped
// acking, and CloseWrite -- whose deadline handling lives in sendFrameLocked
// AFTER the acquire -- would otherwise block on the acquire forever with no
// escape short of Close. With a write deadline set, the deadline-bounded acquire
// returns os.ErrDeadlineExceeded instead of hanging the caller (a
// port-forward/SOCKS5 copy loop's half-close).
func TestConnCloseWriteHonorsWriteDeadlineWhenWriteMuHeld(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	// Hold writeMu the way a Write parked on a full send window does. The test
	// releases it in cleanup so the conn can tear down.
	require.NoError(t, tc.writeMu.Lock(context.Background()))
	t.Cleanup(tc.writeMu.Unlock)

	// A short future deadline: CloseWrite blocks on the contended acquire, the
	// deadline watcher fires, and the bounded acquire returns the deadline error.
	require.NoError(t, tc.SetWriteDeadline(time.Now().Add(50*time.Millisecond)))

	done := make(chan error, 1)
	go func() { done <- tc.CloseWrite() }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, os.ErrDeadlineExceeded,
			"CloseWrite on a contended writeMu must surface the write deadline rather than block indefinitely")
	case <-time.After(2 * time.Second):
		t.Fatal("CloseWrite blocked indefinitely on a contended writeMu instead of honoring the write deadline")
	}
}

// A data Write after CloseWrite must fail: the worker already ran CloseWrite()
// on the target, so it can deliver no further bytes. Framing the data anyway and
// returning (len(b), nil) reports success for bytes the target can never see.
// *net.TCPConn answers the same Write with net.ErrClosed.
func TestConnWriteAfterCloseWriteReturnsErrClosed(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	require.NoError(t, tc.CloseWrite())
	require.Equal(t, 1, ch.frameCount(), "the half-close is on the wire")

	n, err := tc.Write([]byte("after the FIN"))
	assert.ErrorIs(t, err, net.ErrClosed, "a data write after the half-close must be refused")
	assert.Zero(t, n, "no bytes may be reported written")
	assert.Equal(t, 1, ch.frameCount(), "the refused Write must emit no data frame")
}

// CloseWrite itself stays exempt from the write-after-half-close gate -- it is
// made send-once by its own closeWriteSent check -- so a repeat call is still a
// silent no-op rather than an error, matching *net.TCPConn.CloseWrite.
func TestConnRepeatedCloseWriteStaysNoOp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &recordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	require.NoError(t, tc.CloseWrite())
	require.NoError(t, tc.CloseWrite(), "a repeat CloseWrite is a no-op")
	assert.Equal(t, 1, ch.frameCount(), "only one half-close frame reaches the wire")
}

// Every failure exit of the send path must return the window slot it acquired.
// A leaked slot permanently shrinks the window (cap tunnelflow.WriteWindowFrames) until
// every write on the conn wedges -- so drive far more failures than the window
// has slots and assert the window is still empty and still usable.
func TestConnSendFailuresDoNotLeakWindowSlots(t *testing.T) {
	const failures = tunnelflow.WriteWindowFrames * 3
	ch := &seqRecordingChannel{failSends: failures}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	for range failures {
		_, err := tc.Write([]byte("dropped"))
		require.Error(t, err, "the simulated send failure must surface to the caller")
	}
	assert.Zero(t, tc.sendWindow.InUse(),
		"every failed send must return its window slot; a leak shrinks the window until the conn wedges")

	// The window must still be fully usable: a full window's worth of writes must
	// all proceed without parking. (seqRecordingChannel acks each frame, so slots
	// are also released asynchronously; the point here is that nothing wedges.)
	done := make(chan error, 1)
	go func() {
		for range tunnelflow.WriteWindowFrames {
			if _, err := tc.Write([]byte("x")); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("leaked window slots wedged the conn: a full window's worth of writes could not proceed")
	}
	assert.Equal(t, tunnelflow.WriteWindowFrames, ch.frameCount(), "every post-failure write reached the wire")
}

// The closed-race exit -- win a free slot, then observe tc.closed on the
// re-check -- takes a slot before failing, so it too must return it.
func TestConnWriteLosingCloseRaceReleasesWindowSlot(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-1", "example.test", 443)

	close(tc.closed)
	_, err := tc.Write([]byte("x"))
	require.ErrorIs(t, err, net.ErrClosed)
	assert.Zero(t, tc.sendWindow.InUse(), "the closed-race exit must return the slot it won")
	assert.Zero(t, ch.pendingAcks(), "a closed conn emits no frame")
}

// stopTimer must tolerate the nil timer armTimer returns when no deadline is
// set -- (*time.Timer).Stop panics on nil, and every deadline wait-loop exit
// calls it.
func TestStopTimerAcceptsNilTimer(t *testing.T) {
	d := newDeadlineState()
	timer, timerCh, _, expired := d.armTimer()
	require.Nil(t, timer, "no deadline set means no timer")
	require.Nil(t, timerCh)
	require.False(t, expired)
	assert.NotPanics(t, func() { stopTimer(timer) })

	d.set(time.Now().Add(time.Hour))
	timer, _, _, expired = d.armTimer()
	require.NotNil(t, timer, "a future deadline arms a timer")
	require.False(t, expired)
	stopTimer(timer)
	assert.False(t, timer.Stop(), "stopTimer must actually stop the timer it is handed")
}

// closeTunnelConnRecorder is a tunnelRPCChannel fake that records the seq of
// every CloseTunnelConn send, so the two sendRemoteClose paths are testable
// without a real worker.
type closeTunnelConnRecorder struct {
	ctx    context.Context
	mu     sync.Mutex
	closes []uint64
}

func (c *closeTunnelConnRecorder) Context() context.Context { return c.ctx }
func (*closeTunnelConnRecorder) UnregisterStream(uint64)    {}
func (c *closeTunnelConnRecorder) SendRPCNoWait(_ context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	if method == leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure {
		var r leapmuxv1.CloseTunnelConnRequest
		if err := proto.Unmarshal(payload, &r); err == nil {
			c.mu.Lock()
			c.closes = append(c.closes, r.GetSeq())
			c.mu.Unlock()
		}
	}
	return 1, nil
}

func (c *closeTunnelConnRecorder) recorded() []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]uint64, len(c.closes))
	copy(out, c.closes)
	return out
}

// When writeMu is free, sendRemoteClose orders the close after every prior write
// by reading writeSeq under the lock, so the worker can flush pending frames
// before tearing the conn down (graceful close).
func TestSendRemoteCloseGracefulOrdersAfterPriorWrites(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &closeTunnelConnRecorder{ctx: ctx}
	tc := newOpenedConn(ch, "conn-graceful", "example.test", 443)
	tc.writeSeq = 5 // stand in for five prior writes

	tc.sendRemoteClose()

	closes := ch.recorded()
	require.Equal(t, []uint64{5}, closes,
		"a graceful close carries the write sequence so the worker flushes lower-seq frames first")
}

// When writeMu cannot be acquired in budget -- a Write is parked on a full send
// window against a target that stopped draining -- sendRemoteClose must still send
// a CloseTunnelConn (seq 0) so the worker force-closes the conn instead of leaking
// it for the channel's lifetime. Abandoning the close silently is the leak.
func TestSendRemoteCloseForcefulWhenWriteMuHeld(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &closeTunnelConnRecorder{ctx: ctx}
	tc := newOpenedConn(ch, "conn-wedge", "example.test", 443)
	tc.writeSeq = 5 // prior writes exist, but the close cannot wait them out

	// Hold writeMu the way a Write parked on a full send window does.
	require.NoError(t, tc.writeMu.Lock(context.Background()))
	defer tc.writeMu.Unlock()

	// Shorten the lock budget so the test does not wait the production 5s. Restore
	// it on cleanup so it cannot leak into other tests in this package.
	prev := remoteCloseLockBudget
	remoteCloseLockBudget = 20 * time.Millisecond
	t.Cleanup(func() { remoteCloseLockBudget = prev })

	tc.sendRemoteClose()

	closes := ch.recorded()
	require.Len(t, closes, 1, "a wedged conn must still send a forceful close, not abandon it")
	assert.Equal(t, uint64(0), closes[0],
		"the forceful close carries seq 0 so the worker force-closes without waiting on a flush")
}

// failNTimesThenSucceedRecorder is a tunnelRPCChannel fake whose SendRPCNoWait
// fails the first failN CloseTunnelConn sends then succeeds, recording every
// attempt's seq. It models a transient send failure (a briefly-full send window)
// on a channel that is still live -- the case a bounded close retry recovers.
type failNTimesThenSucceedRecorder struct {
	ctx     context.Context
	mu      sync.Mutex
	closes  []uint64
	failN   int
	failedN int
}

func (f *failNTimesThenSucceedRecorder) Context() context.Context { return f.ctx }
func (*failNTimesThenSucceedRecorder) UnregisterStream(uint64)    {}
func (f *failNTimesThenSucceedRecorder) SendRPCNoWait(_ context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	if method != leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure {
		return 1, nil
	}
	var r leapmuxv1.CloseTunnelConnRequest
	if err := proto.Unmarshal(payload, &r); err == nil {
		f.mu.Lock()
		f.closes = append(f.closes, r.GetSeq())
		f.mu.Unlock()
	}
	f.mu.Lock()
	f.failedN++
	failed := f.failedN <= f.failN
	f.mu.Unlock()
	if failed {
		return 0, errors.New("transient send failure (full send window)")
	}
	return 1, nil
}

func (f *failNTimesThenSucceedRecorder) recorded() []uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]uint64, len(f.closes))
	copy(out, f.closes)
	return out
}

// sendCloseTunnelConn retries transient send failures on a live channel, so a
// briefly-full send window that used to permanently drop the close (leaking the
// worker-side conn) now recovers once the window drains. This test pins that the
// second attempt succeeds and the close is delivered -- the regression a
// no-retry implementation would fail.
func TestSendCloseTunnelConnRetriesTransientFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &failNTimesThenSucceedRecorder{ctx: ctx, failN: 1} // first send fails, second succeeds
	tc := newOpenedConn(ch, "conn-retry", "example.test", 443)
	// Shorten the backoff so the retry is immediate; restore on cleanup.
	prevBackoff := remoteCloseSendBackoff
	remoteCloseSendBackoff = time.Millisecond
	t.Cleanup(func() { remoteCloseSendBackoff = prevBackoff })

	tc.sendCloseTunnelConn(7, false)

	closes := ch.recorded()
	require.Len(t, closes, 2, "a transient failure on a live channel must be retried until it succeeds")
	assert.Equal(t, []uint64{7, 7}, closes, "both attempts carry the same close seq")
}

// A closed channel makes every send fail permanently, so sendCloseTunnelConn
// must NOT retry against one -- it makes ONE attempt (the worker side of a
// canceled open may still need tearing down, and SendRPCNoWait drains where it
// can) and then stops rather than spinning to the attempt limit. This test pins
// that exactly one attempt runs against a dead channel, not remoteCloseSendAttempts.
func TestSendCloseTunnelConnDoesNotRetryDeadChannel(t *testing.T) {
	deadCtx, cancel := context.WithCancel(context.Background())
	cancel() // channel is dead before the close is sent
	ch := &failNTimesThenSucceedRecorder{ctx: deadCtx, failN: remoteCloseSendAttempts + 1}
	tc := newOpenedConn(ch, "conn-dead", "example.test", 443)

	tc.sendCloseTunnelConn(9, false)

	closes := ch.recorded()
	require.Len(t, closes, 1, "a dead channel gets exactly one close attempt, not a retry storm")
	assert.Equal(t, uint64(9), closes[0])
}

// A LIVE channel whose sends keep failing must run exactly remoteCloseSendAttempts
// attempts and then stop (not spin forever, not over-retry). This pins the
// attempt-limit cap -- a regression that drops the cap check, off-by-ones it, or
// lets the budget alone bound a much larger attempt count would fail here. Uses a
// short backoff so the test does not wait the production 50ms x attempts.
func TestSendCloseTunnelConnCapsAttemptsOnPersistentlyFailingLiveChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// failN well beyond the cap so the cap, not recovery, ends the loop.
	ch := &failNTimesThenSucceedRecorder{ctx: ctx, failN: remoteCloseSendAttempts + 5}
	tc := newOpenedConn(ch, "conn-cap", "example.test", 443)
	prevBackoff := remoteCloseSendBackoff
	remoteCloseSendBackoff = time.Millisecond
	t.Cleanup(func() { remoteCloseSendBackoff = prevBackoff })

	tc.sendCloseTunnelConn(11, false)

	closes := ch.recorded()
	require.Len(t, closes, remoteCloseSendAttempts,
		"a persistently-failing live channel must run exactly remoteCloseSendAttempts attempts")
	for _, seq := range closes {
		assert.Equal(t, uint64(11), seq, "every attempt carries the same close seq")
	}
}

// The ack loop must grant exactly one send-window slot per ack. Under-granting
// permanently shrinks the window; over-granting would admit more outstanding
// frames than WriteWindowFrames.
func TestConnAckLoopGrantsOneSlotPerAck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &windowTestChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-ack-one", "example.test", 443)

	_, err := tc.Write([]byte("x"))
	require.NoError(t, err)
	assert.Equal(t, 1, tc.sendWindow.InUse())
	require.True(t, ch.ackOne())
	require.Eventually(t, func() bool { return tc.sendWindow.InUse() == 0 },
		2*time.Second, 5*time.Millisecond, "one ack must free exactly one slot")

	for range 5 {
		_, err := tc.Write([]byte("y"))
		require.NoError(t, err)
	}
	assert.Equal(t, 5, tc.sendWindow.InUse())
	for range 5 {
		require.True(t, ch.ackOne())
	}
	require.Eventually(t, func() bool { return tc.sendWindow.InUse() == 0 },
		2*time.Second, 5*time.Millisecond, "N acks must free exactly N slots")
	assert.Equal(t, tunnelflow.WriteWindowFrames, tc.sendWindow.Available(),
		"the window must be fully restored, never over-granted")
}

// Saturated write+ack cycles must not grow goroutines: runAckLoop is one
// long-lived consumer for every frame's ack.
func TestConnWriteAckCyclesDoNotGrowGoroutines(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &seqRecordingChannel{ctx: ctx}
	tc := newOpenedConn(ch, "conn-ack-goroutines", "example.test", 443)

	settled := func() int {
		runtime.GC()
		return runtime.NumGoroutine()
	}
	time.Sleep(50 * time.Millisecond)
	baseline := settled()

	const cycles = tunnelflow.WriteWindowFrames * 4
	for range cycles {
		_, err := tc.Write([]byte("x"))
		require.NoError(t, err)
	}
	// seqRecordingChannel acks each frame inline, so slots release asynchronously
	// through runAckLoop; wait for the window to drain before sampling.
	require.Eventually(t, func() bool { return tc.sendWindow.InUse() == 0 },
		2*time.Second, 5*time.Millisecond)

	require.Eventually(t, func() bool { return settled() <= baseline+2 },
		2*time.Second, 10*time.Millisecond,
		"write+ack cycles must not spawn a goroutine per frame (baseline=%d now=%d)",
		baseline, settled())
}

// scriptedOpenChannel answers OpenTunnelConn by delivering frames to the
// request's stream handler, as the worker's stream would, and records every
// other request. It is what the dial tests drive.
type scriptedOpenChannel struct {
	ctx    context.Context
	frames []*leapmuxv1.InnerStreamMessage
	// rejection, when set, reaches the stream's StreamRejected after the
	// frames, as a frame that the channel rejected would.
	rejection error

	mu           sync.Mutex
	unregistered bool
	other        []string
	// openPayload is the OpenTunnelConn request that the dial sent.
	openPayload []byte
	// sent receives each other request's method too, so a test can wait for a
	// request that the conn sends from a goroutine of its own.
	sent chan string
}

func (c *scriptedOpenChannel) Context() context.Context { return c.ctx }
func (c *scriptedOpenChannel) UnregisterStream(uint64) {
	c.mu.Lock()
	c.unregistered = true
	c.mu.Unlock()
}

func (c *scriptedOpenChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, handlers RPCHandlers) (uint64, error) {
	if method != leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure {
		c.mu.Lock()
		c.other = append(c.other, method)
		c.mu.Unlock()
		select {
		case c.sent <- method:
		default:
		}
		return 2, nil
	}
	if handlers.Response != nil {
		return 0, errors.New("OpenTunnelConn is server-streaming; the dial must not wait for a unary response")
	}
	c.mu.Lock()
	c.openPayload = payload
	c.mu.Unlock()
	for _, frame := range c.frames {
		handlers.Stream(frame)
	}
	if c.rejection != nil {
		handlers.StreamRejected(c.rejection)
	}
	return 1, nil
}

func tunnelEventFrame(t *testing.T, event *leapmuxv1.TunnelConnEvent) *leapmuxv1.InnerStreamMessage {
	t.Helper()
	payload, err := proto.Marshal(event)
	require.NoError(t, err)
	return &leapmuxv1.InnerStreamMessage{Payload: payload}
}

func openedFrame(t *testing.T) *leapmuxv1.InnerStreamMessage {
	return tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{}},
	})
}

func dataFrame(t *testing.T, data string) *leapmuxv1.InnerStreamMessage {
	return tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Data{Data: []byte(data)},
	})
}

func dialScripted(t *testing.T, frames ...*leapmuxv1.InnerStreamMessage) (*Conn, *scriptedOpenChannel, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &scriptedOpenChannel{ctx: ctx, frames: frames, sent: make(chan string, 8)}
	conn, err := dialTunnelContext(ctx, ch, "example.test", 443, DialOptions{})
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, ch, err
}

// openRequest decodes the OpenTunnelConn request that the dial sent.
func (c *scriptedOpenChannel) openRequest(t *testing.T) *leapmuxv1.OpenTunnelConnRequest {
	t.Helper()
	c.mu.Lock()
	payload := c.openPayload
	c.mu.Unlock()
	require.NotNil(t, payload, "the dial sent no OpenTunnelConn request")
	var req leapmuxv1.OpenTunnelConnRequest
	require.NoError(t, proto.Unmarshal(payload, &req))
	return &req
}

// A browser egress dial states browser_egress in its request; a plain dial,
// which DialTunnelContext makes with the zero options, does not.
func TestDialTunnelStatesBrowserEgressOnlyWhenAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		opts DialOptions
		want bool
	}{
		"browser egress":   {opts: DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{}}, want: true},
		"the zero options": {opts: DialOptions{}, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			frame := openedFrame(t)
			if tc.opts.BrowserEgress != nil {
				frame = tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
					Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{
						AddressClass: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PUBLIC,
					}},
				})
			}
			ch := &scriptedOpenChannel{ctx: ctx, frames: []*leapmuxv1.InnerStreamMessage{frame}, sent: make(chan string, 8)}
			conn, err := dialTunnelContext(ctx, ch, "example.test", 443, tc.opts)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })
			req := ch.openRequest(t)
			assert.Equal(t, tc.want, req.GetBrowserEgress() != nil)
			assert.Equal(t, "example.test", req.GetTargetAddr())
			assert.Equal(t, uint32(443), req.GetTargetPort())
		})
	}
}

func TestBrowserEgressDialRejectsAnUnknownAddressClass(t *testing.T) {
	for _, class := range []leapmuxv1.TunnelAddressClass{
		leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED,
		99,
	} {
		t.Run(class.String(), func(t *testing.T) {
			frame := tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
				Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{AddressClass: class}},
			})
			ch := &scriptedOpenChannel{ctx: t.Context(), frames: []*leapmuxv1.InnerStreamMessage{frame}, sent: make(chan string, 8)}

			conn, err := dialTunnelContext(t.Context(), ch, "example.test", 443, DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{}})
			if conn != nil {
				t.Cleanup(func() { _ = conn.Close() })
			}
			require.ErrorContains(t, err, "unknown address class")
			require.Nil(t, conn)
			select {
			case sent := <-ch.sent:
				assert.Equal(t, leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure, sent)
			case <-time.After(30 * time.Second):
				t.Fatal("the rejected open left the remote socket open")
			}
		})
	}
}

func TestOpenedLoopbackAddressRejectsZonedIPv6(t *testing.T) {
	for name, tc := range map[string]struct {
		addr  string
		class leapmuxv1.TunnelAddressClass
	}{
		"zoned IPv6 loopback":        {addr: "::1%eth0", class: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL},
		"zoned IPv4-mapped loopback": {addr: "::ffff:127.0.0.1%eth0", class: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL},
		"non-loopback address":       {addr: "192.0.2.1", class: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL},
		"loopback with public class": {addr: "127.0.0.1", class: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PUBLIC},
	} {
		t.Run(name, func(t *testing.T) {
			frame := tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
				Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{
					AddressClass:    tc.class,
					LoopbackAddress: tc.addr,
				}},
			})
			ch := &scriptedOpenChannel{ctx: t.Context(), frames: []*leapmuxv1.InnerStreamMessage{frame}, sent: make(chan string, 8)}

			conn, err := dialTunnelContext(t.Context(), ch, "localhost", 8080, DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{}})
			if conn != nil {
				t.Cleanup(func() { _ = conn.Close() })
			}
			require.ErrorContains(t, err, "invalid loopback address")
			assert.Nil(t, conn)
		})
	}
}

// Conn.AddressClass returns the class that the `opened` event carried, and
// UNSPECIFIED when the event carried none, as a plain dial's does.
func TestConnAddressClassIsTheClassOfTheOpenedEvent(t *testing.T) {
	for name, class := range map[string]leapmuxv1.TunnelAddressClass{
		"local":   leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL,
		"private": leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PRIVATE,
		"public":  leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_PUBLIC,
		"none":    leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED,
	} {
		t.Run(name, func(t *testing.T) {
			conn, _, err := dialScripted(t, tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{
				Event: &leapmuxv1.TunnelConnEvent_Opened{Opened: &leapmuxv1.TunnelConnOpened{AddressClass: class}},
			}))
			require.NoError(t, err)
			assert.Equal(t, class, conn.AddressClass())
		})
	}
}

func TestDialTunnelCompletesOnTheOpenedEvent(t *testing.T) {
	conn, _, err := dialScripted(t, openedFrame(t))
	require.NoError(t, err)
	require.NotNil(t, conn)
}

func TestDialTunnelDeliversDataAfterTheOpenedEvent(t *testing.T) {
	conn, _, err := dialScripted(t, openedFrame(t), dataFrame(t, "hello"))
	require.NoError(t, err)

	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(buf[:n]))
}

// The bubble lets the test wait until every goroutine that the failed dial
// started is durably blocked or gone: a close is sent from a goroutine of its
// own, so checking right after the dial returns would miss one.
func TestDialTunnelFailsOnAStreamErrorBeforeTheOpenedEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, ch, err := dialScripted(t, channelwire.NewStreamError(13, "dial example.test:443: connection refused"))
		require.Error(t, err)
		assert.Nil(t, conn)
		assert.Contains(t, err.Error(), "connection refused")
		assert.Contains(t, err.Error(), "code 13")
		synctest.Wait()
		ch.mu.Lock()
		defer ch.mu.Unlock()
		assert.True(t, ch.unregistered, "a failed dial releases its stream registration")
		assert.Empty(t, ch.other, "the worker holds no conn after a refusal, so the dial sends no close")
	})
}

// Each frame that cannot precede `opened` fails the dial with an error that
// states the reason. The worker stores its conn before it sends `opened`, so a
// worker that broke the protocol may hold one: the failed dial releases its
// stream and tells the worker to close the conn.
func TestDialTunnelFailsOnAProtocolViolationBeforeTheOpenedEvent(t *testing.T) {
	cases := map[string]struct {
		frame   *leapmuxv1.InnerStreamMessage
		wantErr string
	}{
		"data before opened": {frame: dataFrame(t, "early"), wantErr: "tunnel protocol error: data before opened"},
		"eof before opened": {
			frame:   tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{Event: &leapmuxv1.TunnelConnEvent_Eof{Eof: &leapmuxv1.TunnelConnEof{}}}),
			wantErr: "tunnel protocol error: eof before opened",
		},
		"an event with no case selected": {
			frame:   tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{}),
			wantErr: "tunnel protocol error: an event that selects no case",
		},
		"an undecodable frame": {frame: &leapmuxv1.InnerStreamMessage{Payload: []byte{0xff}}, wantErr: "decode tunnel event"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			conn, ch, err := dialScripted(t, tc.frame)
			require.Error(t, err)
			assert.Nil(t, conn)
			assert.Contains(t, err.Error(), tc.wantErr)
			ch.mu.Lock()
			assert.True(t, ch.unregistered, "a failed dial releases its stream registration")
			ch.mu.Unlock()
			select {
			case method := <-ch.sent:
				assert.Equal(t, leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure, method,
					"the failed dial tells the worker to close the conn it may hold")
			case <-testutil.DeadlineContext(t).Done():
				t.Fatal("the failed dial sent no CloseTunnelConn, so the worker would keep its conn until the channel dies")
			}
		})
	}
}

// After the open, the frame that ends the stream decides what Read returns.
// Data that arrived before it is still read first, in order.
func TestConnReadReportsWhyTheStreamEndedAfterTheOpen(t *testing.T) {
	cases := map[string]struct {
		end     *leapmuxv1.InnerStreamMessage
		wantEOF bool
		wantErr string
	}{
		"the target's eof": {
			end:     tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{Event: &leapmuxv1.TunnelConnEvent_Eof{Eof: &leapmuxv1.TunnelConnEof{}}}),
			wantEOF: true,
		},
		"a stream error frame": {
			end:     channelwire.NewStreamError(13, "denied"),
			wantErr: "tunnel stream: rpc error (code 13): denied",
		},
		// The worker ends a failed target read with a stream error frame
		// (Unavailable, 14), because a failure is not a TunnelConnEvent.
		"a failed target read": {
			end:     channelwire.NewStreamError(14, "read tunnel target: connection reset"),
			wantErr: "tunnel stream: rpc error (code 14): read tunnel target: connection reset",
		},
		"an undecodable frame": {
			end:     &leapmuxv1.InnerStreamMessage{Payload: []byte{0xff}},
			wantErr: "decode tunnel event",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			conn, _, err := dialScripted(t, openedFrame(t), dataFrame(t, "before"), tc.end)
			require.NoError(t, err, "the stream ended after the open, so the dial succeeds")

			buf := make([]byte, 16)
			n, err := conn.Read(buf)
			require.NoError(t, err)
			assert.Equal(t, "before", string(buf[:n]))

			for range 2 {
				n, err = conn.Read(buf)
				assert.Zero(t, n)
				if tc.wantEOF {
					assert.ErrorIs(t, err, io.EOF)
				} else {
					require.Error(t, err)
					assert.Contains(t, err.Error(), tc.wantErr, "the reason persists across reads")
				}
			}
		})
	}
}

// A frame that the channel rejects after the open ends the conn: data that
// arrived before it is still read first, and then Read reports the rejection
// with its code.
func TestConnReadReportsAFrameThatTheChannelRejectedAfterTheOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &scriptedOpenChannel{
		ctx:       ctx,
		frames:    []*leapmuxv1.InnerStreamMessage{openedFrame(t), dataFrame(t, "before")},
		rejection: &channelwire.RPCError{Code: errCodeResourceExhausted, Message: "message too large"},
		sent:      make(chan string, 8),
	}
	conn, err := dialTunnelContext(ctx, ch, "example.test", 443, DialOptions{})
	require.NoError(t, err, "the rejection came after the open, so the dial succeeds")
	t.Cleanup(func() { _ = conn.Close() })

	buf := make([]byte, 16)
	n, err := conn.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "before", string(buf[:n]))

	n, err = conn.Read(buf)
	assert.Zero(t, n)
	require.ErrorContains(t, err, "tunnel stream: rpc error (code 8): message too large")
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr, "Read keeps the code of the rejection")
	assert.Equal(t, errCodeResourceExhausted, rpcErr.Code)
}

// Once the stream has ended, a peer that keeps sending changes nothing: its
// data is not read and its error does not replace the end that came first.
func TestConnIgnoresFramesAfterTheStreamEnded(t *testing.T) {
	conn, _, err := dialScripted(t,
		openedFrame(t),
		tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{Event: &leapmuxv1.TunnelConnEvent_Eof{Eof: &leapmuxv1.TunnelConnEof{}}}),
		dataFrame(t, "late"),
		channelwire.NewStreamError(13, "late failure"),
	)
	require.NoError(t, err)

	n, err := conn.Read(make([]byte, 16))
	assert.Zero(t, n, "data after the end is not read")
	assert.ErrorIs(t, err, io.EOF, "the first end stands")
}

// silentOpenChannel accepts OpenTunnelConn and never answers it, as a worker
// does while it still dials the target. It records the conn id that the open
// asks for, and reports the conn id of each CloseTunnelConn that the conn sends.
type silentOpenChannel struct {
	ctx           context.Context
	closeRequests chan string
	unregistered  atomic.Bool
	openConnID    atomic.Pointer[string]
}

func (c *silentOpenChannel) Context() context.Context { return c.ctx }
func (c *silentOpenChannel) UnregisterStream(uint64)  { c.unregistered.Store(true) }

func (c *silentOpenChannel) SendRPCNoWait(_ context.Context, method string, payload []byte, _ RPCHandlers) (uint64, error) {
	switch method {
	case leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure:
		var request leapmuxv1.OpenTunnelConnRequest
		if err := proto.Unmarshal(payload, &request); err != nil {
			return 0, err
		}
		connID := request.GetConnId()
		c.openConnID.Store(&connID)
		return 1, nil
	case leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure:
		var request leapmuxv1.CloseTunnelConnRequest
		if err := proto.Unmarshal(payload, &request); err != nil {
			return 0, err
		}
		c.closeRequests <- request.GetConnId()
		return 2, nil
	default:
		return 0, errors.New("unexpected request " + method)
	}
}

// A dial whose own context ends before `opened` gives up, and it sends a close:
// the worker may already hold a conn to the target, and only the close
// releases it.
func TestDialTunnelClosesTheRemoteConnWhenItsContextEndsBeforeTheOpenedEvent(t *testing.T) {
	channelCtx, cancelChannel := context.WithCancel(context.Background())
	t.Cleanup(cancelChannel)
	ch := &silentOpenChannel{ctx: channelCtx, closeRequests: make(chan string, 1)}
	operationCtx, cancelOperation := context.WithCancel(context.Background())
	cancelOperation()

	conn, err := dialTunnelContext(operationCtx, ch, "example.test", 443, DialOptions{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, conn)
	assert.True(t, ch.unregistered.Load(), "the abandoned dial releases its stream registration")

	require.NotNil(t, ch.openConnID.Load(), "the dial sent its open")
	select {
	case connID := <-ch.closeRequests:
		assert.Equal(t, *ch.openConnID.Load(), connID, "the close identifies the conn the open asked for")
	case <-time.After(30 * time.Second):
		t.Fatal("the abandoned dial never sent a close")
	}
}

// A dial whose channel ends before `opened` fails with the channel's error. The
// channel took the worker's state with it, so the dial sends no close. The
// bubble lets the test wait until every goroutine that the failed dial started
// is durably blocked or gone: a close is sent from a goroutine of its own, so
// checking right after the dial returns would miss one.
func TestDialTunnelFailsWhenTheChannelEndsBeforeTheOpenedEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		channelCtx, cancelChannel := context.WithCancel(context.Background())
		cancelChannel()
		ch := &silentOpenChannel{ctx: channelCtx, closeRequests: make(chan string, 1)}

		conn, err := dialTunnelContext(context.Background(), ch, "example.test", 443, DialOptions{})
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, conn)
		assert.True(t, ch.unregistered.Load(), "the failed dial releases its stream registration")
		synctest.Wait()
		select {
		case connID := <-ch.closeRequests:
			t.Fatalf("a dial on a dead channel sent a close for %q", connID)
		default:
		}
	})
}

// After the open, an event that selects no case is a broken peer, not empty
// data: Read must fail rather than return zero bytes and wait for more.
func TestConnEndsOnAnEventWithNoCaseSelected(t *testing.T) {
	conn, _, err := dialScripted(t, openedFrame(t), tunnelEventFrame(t, &leapmuxv1.TunnelConnEvent{}))
	require.NoError(t, err)

	_, err = conn.Read(make([]byte, 8))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "selects no case")
}

// A second `opened` event is a protocol violation and ends the conn.
func TestConnEndsOnASecondOpenedEvent(t *testing.T) {
	conn, _, err := dialScripted(t, openedFrame(t), openedFrame(t))
	require.NoError(t, err)

	_, err = conn.Read(make([]byte, 8))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "second opened")
}

// readPeerRequest reads the next inner RPC request off the peer socket of a
// pairedRekeyChannel and returns its correlation id.
func readPeerRequest(t *testing.T, peer *noiseutil.Session, peerWS *websocket.Conn) (uint64, *leapmuxv1.InnerRpcRequest) {
	t.Helper()
	message, err := channelwire.ReadChannelMessage(testutil.DeadlineContext(t), peerWS)
	require.NoError(t, err)
	correlationID, plaintext, err := channelwire.OpenChannelMessage(peer, message)
	require.NoError(t, err)
	var envelope leapmuxv1.InnerMessage
	require.NoError(t, proto.Unmarshal(plaintext, &envelope))
	request := envelope.GetRequest()
	require.NotNil(t, request, "expected an inner RPC request, got %T", envelope.GetKind())
	return correlationID, request
}

// writePeerMessage sends one inner message from the peer of a
// pairedRekeyChannel, on correlationID.
func writePeerMessage(t *testing.T, peer *noiseutil.Session, peerWS *websocket.Conn, correlationID uint64, envelope *leapmuxv1.InnerMessage) {
	t.Helper()
	plaintext, err := proto.Marshal(envelope)
	require.NoError(t, err)
	frame, err := channelwire.SealChannelMessage(peer, "rekey-test", correlationID, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, plaintext)
	require.NoError(t, err)
	require.NoError(t, channelwire.WriteChannelMessage(testutil.DeadlineContext(t), peerWS, frame))
}

// A worker can refuse OpenTunnelConn with a unary error, as it does for a
// method that it cannot dispatch, on the correlation id that the dial holds as a
// stream. The channel routes that error to the stream handler, so the dial
// reports the refusal at once instead of waiting until its context ends.
func TestDialTunnelReportsAUnaryRefusalOfTheOpen(t *testing.T) {
	ch, peer, peerWS, _ := pairedRekeyChannel(t)
	ctx := testutil.DeadlineContext(t)
	type dialResult struct {
		conn *Conn
		err  error
	}
	dialed := make(chan dialResult, 1)
	go func() {
		conn, err := DialTunnelContext(ctx, ch, "example.test", 443)
		dialed <- dialResult{conn: conn, err: err}
	}()

	correlationID, request := readPeerRequest(t, peer, peerWS)
	require.Equal(t, leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure, request.GetMethod())
	writePeerMessage(t, peer, peerWS, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Response{
			Response: channelwire.NewErrorResponse(12, "unknown method: "+request.GetMethod()),
		},
	})

	select {
	case got := <-dialed:
		require.Error(t, got.err)
		assert.Nil(t, got.conn)
		var refused *openRefusedError
		require.ErrorAs(t, got.err, &refused, "the dial must report the worker's refusal, not its own timeout")
		assert.Contains(t, got.err.Error(), "unknown method")
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, got.err, &rpcErr, "a caller reads the worker's code through channelwire.RPCError")
		assert.Equal(t, int32(12), rpcErr.Code)
	case <-ctx.Done():
		t.Fatal("the dial never reported the worker's refusal")
	}
}

// A frame that the channel itself rejects before `opened`, such as one over the
// negotiated message size, is not a refusal from the worker: the worker sent a
// frame and believes the open succeeded. The worker stores its conn before it
// sends `opened`, so it may hold one, and the failed dial must tell it to close
// that conn. Without the close, the conn stays on the worker until the channel
// dies.
func TestDialTunnelClosesTheConnAfterTheChannelRejectsTheFirstFrame(t *testing.T) {
	const limit = 512
	ch, peer, peerWS, _ := pairedRekeyChannel(t, rekeyChannelOption{apply: func(ch *Channel) { ch.maxReassembled = limit }})
	ctx := testutil.DeadlineContext(t)
	dialed := make(chan error, 1)
	go func() {
		conn, err := DialTunnelContext(ctx, ch, "example.test", 443)
		if conn != nil {
			_ = conn.Close()
		}
		dialed <- err
	}()

	correlationID, request := readPeerRequest(t, peer, peerWS)
	require.Equal(t, leapmuxv1connect.WorkerTunnelServiceOpenTunnelConnProcedure, request.GetMethod())
	var open leapmuxv1.OpenTunnelConnRequest
	require.NoError(t, proto.Unmarshal(request.GetPayload(), &open))
	oversized, err := proto.Marshal(&leapmuxv1.TunnelConnEvent{
		Event: &leapmuxv1.TunnelConnEvent_Data{Data: make([]byte, 2*limit)},
	})
	require.NoError(t, err)
	writePeerMessage(t, peer, peerWS, correlationID, &leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Stream{Stream: &leapmuxv1.InnerStreamMessage{Payload: oversized}},
	})

	select {
	case err := <-dialed:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "message too large")
		assert.NotErrorAs(t, err, new(*openRefusedError), "a frame that the channel rejected is not a refusal from the worker")
	case <-ctx.Done():
		t.Fatal("the dial never failed")
	}

	_, closeRequest := readPeerRequest(t, peer, peerWS)
	require.Equal(t, leapmuxv1connect.WorkerTunnelServiceCloseTunnelConnProcedure, closeRequest.GetMethod(),
		"the failed dial must tell the worker to close the conn that it may hold")
	var closeConn leapmuxv1.CloseTunnelConnRequest
	require.NoError(t, proto.Unmarshal(closeRequest.GetPayload(), &closeConn))
	assert.Equal(t, open.GetConnId(), closeConn.GetConnId(), "the close addresses the conn that the dial opened")
}
