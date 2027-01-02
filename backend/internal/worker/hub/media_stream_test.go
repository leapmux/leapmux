package hub

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type fakeMediaStream struct {
	mu        sync.Mutex
	helloCh   chan *leapmuxv1.WorkerMediaHello
	recvCh    chan *leapmuxv1.ConnectResponse
	sentCh    chan *leapmuxv1.ConnectRequest
	pings     chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	recvErr   error
	helloErr  error
	sendErr   error

	// handshake, when non-nil, holds Close until it closes, as a close
	// handshake does while the Hub does not answer.
	handshake       chan struct{}
	gracefulCloses  atomic.Int32
	immediateCloses atomic.Int32
}

func newFakeMediaStream() *fakeMediaStream {
	return &fakeMediaStream{
		helloCh: make(chan *leapmuxv1.WorkerMediaHello, 1),
		recvCh:  make(chan *leapmuxv1.ConnectResponse, 8),
		sentCh:  make(chan *leapmuxv1.ConnectRequest, 8),
		pings:   make(chan struct{}, 1),
		closed:  make(chan struct{}),
	}
}

func (f *fakeMediaStream) SendHello(_ context.Context, msg *leapmuxv1.WorkerMediaHello) error {
	if f.helloErr != nil {
		return f.helloErr
	}
	f.helloCh <- msg
	return nil
}

func (f *fakeMediaStream) Send(_ context.Context, msg *leapmuxv1.ConnectRequest) error {
	if f.sendErr != nil {
		return f.sendErr
	}
	select {
	case f.sentCh <- msg:
		return nil
	case <-f.closed:
		return errors.New("stream closed")
	}
}

func (f *fakeMediaStream) Receive(ctx context.Context) (*leapmuxv1.ConnectResponse, error) {
	select {
	case msg := <-f.recvCh:
		return msg, nil
	case <-f.closed:
		f.mu.Lock()
		err := f.recvErr
		f.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("media stream closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeMediaStream) Close() error {
	f.gracefulCloses.Add(1)
	if f.handshake != nil {
		<-f.handshake
	}
	f.end()
	return nil
}

func (f *fakeMediaStream) CloseNow() error {
	f.immediateCloses.Add(1)
	f.end()
	return nil
}

func (f *fakeMediaStream) end() { f.closeOnce.Do(func() { close(f.closed) }) }

func (f *fakeMediaStream) PingReceived() <-chan struct{} { return f.pings }

func (f *fakeMediaStream) fail(err error) {
	f.mu.Lock()
	f.recvErr = err
	f.mu.Unlock()
	_ = f.CloseNow()
}

type fakeControlStream struct {
	recvCh    chan *leapmuxv1.ConnectResponse
	sentCh    chan *leapmuxv1.ConnectRequest
	pings     chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func newFakeControlStream() *fakeControlStream {
	return &fakeControlStream{
		recvCh: make(chan *leapmuxv1.ConnectResponse, 16),
		sentCh: make(chan *leapmuxv1.ConnectRequest, 16),
		pings:  make(chan struct{}, 1),
		closed: make(chan struct{}),
	}
}

func (f *fakeControlStream) Send(_ context.Context, msg *leapmuxv1.ConnectRequest) error {
	select {
	case f.sentCh <- msg:
		return nil
	case <-f.closed:
		return errors.New("control stream closed")
	}
}

func (f *fakeControlStream) Receive(ctx context.Context) (*leapmuxv1.ConnectResponse, error) {
	select {
	case msg := <-f.recvCh:
		return msg, nil
	case <-f.closed:
		return nil, errors.New("control stream closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeControlStream) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeControlStream) CloseNow() error               { return f.Close() }
func (f *fakeControlStream) PingReceived() <-chan struct{} { return f.pings }

func TestClient_MediaStreamDeduplicatesIdentityAndIsolatesMediaDisconnect(t *testing.T) {
	t.Parallel()

	clock := quartz.NewMock(t)
	ep, err := hubtransport.New("http://127.0.0.1:1")
	require.NoError(t, err)

	client := New(ep, WithClock(clock))
	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)

	var closedIDsMu sync.Mutex
	var closedIDs []string
	chMgr := channel.NewManager("worker-1", key, leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, client.Send, client.TrySendOrReset, 0, 0)
	chMgr.SetOnChannelClose(func(id string) {
		closedIDsMu.Lock()
		closedIDs = append(closedIDs, id)
		closedIDsMu.Unlock()
	})
	client.SetChannelMgr(chMgr)

	ctrlStream := newFakeControlStream()
	client.dialStream = func(context.Context, string) (hubStream, error) {
		return ctrlStream, nil
	}

	media1 := newFakeMediaStream()
	media2 := newFakeMediaStream()
	var dialCount atomic.Int32
	media2Connected := make(chan struct{})
	client.dialMediaStream = func(context.Context, string) (hubMediaStream, error) {
		n := dialCount.Add(1)
		if n == 1 {
			return media1, nil
		}
		close(media2Connected)
		return media2, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	connectDone := make(chan error, 1)
	go func() {
		connectDone <- client.Connect(ctx, "worker-token")
	}()

	// Wait for WorkerHello on control stream.
	select {
	case msg := <-ctrlStream.sentCh:
		require.NotNil(t, msg.GetHello())
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WorkerHello")
	}

	// Send WorkerIdentity twice (simulating account rename RedeliverWorkerIdentity).
	ctrlStream.recvCh <- &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{
				RegisteredBy:         "user-1",
				RegisteredByUsername: "alice",
				WorkerConnId:         42,
			},
		},
	}
	ctrlStream.recvCh <- &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{
				RegisteredBy:         "user-1",
				RegisteredByUsername: "alice-renamed",
				WorkerConnId:         42,
			},
		},
	}

	// Verify /ws/worker-media was dialed ONCE with worker_conn_id=42.
	select {
	case hello := <-media1.helloCh:
		assert.Equal(t, uint64(42), hello.GetWorkerConnId())
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WorkerMediaHello")
	}
	require.Eventually(t, client.MediaConnected, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, int32(1), dialCount.Load(), "RedeliverWorkerIdentity must not start a duplicate media dialer")

	// Open both a CONTROL channel and a MEDIA channel.
	slhdsaPub, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	_, msg1Ctrl, err := noiseutil.InitiatorHandshake1("worker-1", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, key.P521PublicKeyBytes(), key.MlkemPublicKeyBytes(), slhdsaPub)
	require.NoError(t, err)
	respCtrl := chMgr.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        "ch-ctrl",
		UserId:           "user-1",
		HandshakePayload: msg1Ctrl,
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
		GrantedScopes:    []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_ALL},
		ChannelClass:     leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
	})
	require.Empty(t, respCtrl.GetError())

	_, msg1Media, err := noiseutil.InitiatorHandshake1("worker-1", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, key.P521PublicKeyBytes(), key.MlkemPublicKeyBytes(), slhdsaPub)
	require.NoError(t, err)
	respMedia := chMgr.HandleOpen(&leapmuxv1.ChannelOpenRequest{
		ChannelId:        "ch-media",
		UserId:           "user-1",
		HandshakePayload: msg1Media,
		MaxMessageSize:   uint64(contracts.MaxMessageSize),
		GrantedScopes:    []leapmuxv1.Scope{leapmuxv1.Scope_SCOPE_ALL},
		ChannelClass:     leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA,
	})
	require.Empty(t, respMedia.GetError())

	// Drop ONLY the media stream.
	media1.fail(errors.New("transient media drop"))

	// Wait until ch-media closes; ch-ctrl must stay open.
	require.Eventually(t, func() bool {
		closedIDsMu.Lock()
		defer closedIDsMu.Unlock()
		return len(closedIDs) == 1 && closedIDs[0] == "ch-media"
	}, 2*time.Second, 10*time.Millisecond)
	assert.True(t, client.Connected(), "control stream must stay connected on media-only disconnect")

	// Advance mock clock to trigger independent media reconnect.
	require.Eventually(t, func() bool {
		_, w := clock.AdvanceNext()
		w.MustWait(t.Context())
		select {
		case <-media2Connected:
			return true
		default:
			return false
		}
	}, 2*time.Second, 10*time.Millisecond, "media stream did not reconnect independently after backoff")
	select {
	case hello := <-media2.helloCh:
		assert.Equal(t, uint64(42), hello.GetWorkerConnId())
	case <-time.After(2 * time.Second):
		t.Fatal("reconnected media stream did not send WorkerMediaHello")
	}

	// Cancel control context and verify Connect exits cleanly (tearing down media loop too).
	cancel()
	select {
	case err := <-connectDone:
		_ = err
	case <-time.After(2 * time.Second):
		t.Fatal("Connect did not exit after cancel")
	}
	assert.False(t, client.MediaConnected())
}

// connectWithMedia runs Connect with both streams open and returns the result of
// Connect.
func connectWithMedia(t *testing.T, ctx context.Context, media *fakeMediaStream) (*Client, <-chan error) {
	t.Helper()
	client := newTestClient(t, "http://127.0.0.1:1")
	control := newFakeControlStream()
	client.dialStream = func(context.Context, string) (hubStream, error) { return control, nil }
	client.dialMediaStream = func(context.Context, string) (hubMediaStream, error) { return media, nil }
	result := make(chan error, 1)
	go func() { result <- client.Connect(ctx, "worker-token") }()
	control.recvCh <- &leapmuxv1.ConnectResponse{
		Payload: &leapmuxv1.ConnectResponse_WorkerIdentity{
			WorkerIdentity: &leapmuxv1.WorkerIdentity{RegisteredBy: "user-1", RegisteredByUsername: "alice", WorkerConnId: 42},
		},
	}
	requireReceive(t, media.helloCh, "the Worker opened no media stream")
	require.Eventually(t, client.MediaConnected, receiveBudget, time.Millisecond)
	return client, result
}

// A close handshake waits for an answer of the Hub. After the Hub stopped
// answering, that wait would delay the reconnect.
func TestConnect_LosingTheHubClosesTheMediaStreamWithoutAHandshake(t *testing.T) {
	t.Parallel()
	media := newFakeMediaStream()
	media.handshake = make(chan struct{})
	t.Cleanup(func() { close(media.handshake) })
	client, result := connectWithMedia(t, t.Context(), media)

	client.cancelConn(errHubStoppedPinging)

	select {
	case err := <-result:
		require.ErrorIs(t, err, errHubStoppedPinging)
	case <-time.After(3 * time.Second):
		t.Fatal("Connect waited for the close handshake of the media stream")
	}
	assert.Zero(t, media.gracefulCloses.Load())
	assert.Positive(t, media.immediateCloses.Load())
}

func TestConnect_StoppingTheWorkerClosesTheMediaStreamWithAHandshake(t *testing.T) {
	t.Parallel()
	media := newFakeMediaStream()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, result := connectWithMedia(t, ctx, media)

	cancel()

	require.ErrorIs(t, requireReceive(t, result, "Connect did not stop"), context.Canceled)
	assert.Equal(t, int32(1), media.gracefulCloses.Load())
}

func TestClient_MediaStreamEndsAfterTheHubStopsPinging(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	client := newTestClient(t, "http://127.0.0.1:1", WithClock(clock))
	media := newFakeMediaStream()
	client.dialMediaStream = func(context.Context, string) (hubMediaStream, error) { return media, nil }
	silence := clock.Trap().NewTimer(hubMediaSilenceTimerTag)
	defer silence.Close()
	reset := clock.Trap().TimerReset(hubMediaSilenceTimerTag)
	defer reset.Close()
	ctx := testutil.DeadlineContext(t)
	result := make(chan error, 1)
	go func() { result <- client.connectMediaOnce(ctx, func() bool { return false }, "token", 42) }()
	assert.Equal(t, hubSilenceTimeout, testutil.WaitForTimer(t, ctx, silence))

	clock.Advance(hubSilenceTimeout - time.Second).MustWait(ctx)
	media.pings <- struct{}{}
	assert.Equal(t, hubSilenceTimeout, testutil.WaitForTimer(t, ctx, reset))
	clock.Advance(hubSilenceTimeout - time.Second).MustWait(ctx)
	require.Empty(t, result, "the stream ended although the Hub pinged it")

	clock.Advance(time.Second).MustWait(ctx)
	require.ErrorIs(t, requireReceive(t, result, "the silent media stream did not end"), errHubStoppedPinging)
	assert.Zero(t, media.gracefulCloses.Load())
}

// This test changes the process-global logger, so it cannot run in parallel.
func TestHubStreamLogsIdentifyTheStream(t *testing.T) {
	logged := testutil.CaptureDefaultLogger(t)

	client := newBareClient()
	// A writer that a test never drains and whose budget holds no frame.
	full := func() *sendq.Writer[*leapmuxv1.ConnectRequest] {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		return sendq.NewUnstarted(ctx, sendq.Config[*leapmuxv1.ConnectRequest]{
			Write:    func(context.Context, *leapmuxv1.ConnectRequest) error { return nil },
			Size:     func(*leapmuxv1.ConnectRequest) int { return 2 },
			MaxBytes: 1,
		})
	}
	client.writer = full()
	client.mediaWriter = full()

	assert.False(t, client.TrySendMediaOrReset(inventoryMsg()))
	assert.Contains(t, logged.String(), "hub media stream control queue saturated")
	assert.NotContains(t, logged.String(), "hub connect stream")

	logged.Reset()
	assert.False(t, client.TrySendOrReset(inventoryMsg()))
	assert.Contains(t, logged.String(), "hub connect stream control queue saturated")
	assert.NotContains(t, logged.String(), "hub media stream")
}
