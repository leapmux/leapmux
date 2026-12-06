package tunnel

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// recordedFrame is one decrypted ChannelMessage observed by the peer recorder.
type recordedFrame struct {
	correlationID uint64
	flags         leapmuxv1.ChannelMessageFlags
	plaintext     []byte
}

// pairedSendChannel stands up a real classical Noise pair over a websocket,
// with a recorder that decrypts every frame in arrival order. Wire-order ==
// nonce-order is asserted by construction: one reorder makes Decrypt fail.
func pairedSendChannel(t *testing.T) (ch *Channel, frames <-chan recordedFrame) {
	t.Helper()
	return pairedSendChannelWithClient(t, nil)
}

func pairedSendChannelWithClient(t *testing.T, httpClient *http.Client) (ch *Channel, frames <-chan recordedFrame) {
	t.Helper()

	key, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)

	slhdsaPub, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	hs, msg1, err := noiseutil.InitiatorHandshake1("worker-test", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, key.P521PublicKeyBytes(), key.MlkemPublicKeyBytes(), slhdsaPub)
	require.NoError(t, err)
	msg2, peerSession, err := noiseutil.ResponderHandshake(key, "worker-test", leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, msg1)
	require.NoError(t, err)
	initiatorSession, err := hs.Finish(msg2)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	frameCh := make(chan recordedFrame, 256)
	var (
		mu      sync.Mutex
		srvConn *websocket.Conn
		ready   = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, acceptErr := websocket.Accept(w, r, nil)
		if acceptErr != nil {
			return
		}
		mu.Lock()
		srvConn = c
		mu.Unlock()
		close(ready)
		<-ctx.Done()
	}))
	t.Cleanup(srv.Close)

	client, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):], &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	require.NoError(t, err)
	client.SetReadLimit(channelwire.WSReadLimit)
	t.Cleanup(func() { _ = client.CloseNow() })

	select {
	case <-ready:
	case <-time.After(eventWaitLimit):
		t.Fatal("server did not accept the websocket")
	}

	mu.Lock()
	peer := srvConn
	mu.Unlock()
	require.NotNil(t, peer)
	peer.SetReadLimit(channelwire.WSReadLimit)

	go func() {
		for {
			msg, readErr := channelwire.ReadChannelMessage(ctx, peer)
			if readErr != nil {
				return
			}
			pt, decErr := channelwire.OpenChannelMessage(peerSession, msg)
			if decErr != nil {
				// A reorder or encrypt-bug surfaces as a decrypt failure; surface
				// it as a zero-plaintext frame with the correlation id so the
				// test can fail loudly rather than hang.
				select {
				case frameCh <- recordedFrame{
					correlationID: msg.GetCorrelationId(),
					flags:         msg.GetFlags(),
				}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case frameCh <- recordedFrame{
				correlationID: msg.GetCorrelationId(),
				flags:         msg.GetFlags(),
				plaintext:     pt,
			}:
			case <-ctx.Done():
				return
			}
		}
	}()

	ch = &Channel{
		channelID:      "send-test",
		userID:         "user-1",
		session:        initiatorSession,
		ws:             client,
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	return ch, frameCh
}

// Concurrent mixed-size senders must all decrypt, and a small frame must be
// able to land between a multi-chunk message's chunks (SendGate's reason to
// exist). Wire-order decryptability is the nonce-order assertion.
//
// The two sends run in a synctest bubble, so the test releases the big send
// only after synctest.Wait sees the small send parked on the frame permit. A
// wait on FrameWaiters alone races: acquire counts a waiter BEFORE it parks,
// and a permit released inside that window goes back to the big send. The
// paired channel and its recorder stay outside the bubble, because they block
// on network reads that synctest.Wait cannot see past. For the same reason the
// sends take no lifetime: ch.ctx comes from outside the bubble, and a send
// parked on its Done channel is not durably blocked.
func TestChannelSendConcurrentMixedSizeInterleavesAndDecrypts(t *testing.T) {
	ch, frames := pairedSendChannel(t)

	bigPayload := make([]byte, contracts.MaxPlaintextPerChunk+2048)
	for i := range bigPayload {
		bigPayload[i] = byte(i)
	}
	bigPlain := mustMarshalInner(t, "Big", bigPayload)
	smallPlain := mustMarshalInner(t, "Small", []byte("small"))

	type frameRec struct {
		id    uint64
		flags leapmuxv1.ChannelMessageFlags
	}
	var (
		mu   sync.Mutex
		recs []frameRec
	)
	synctest.Test(t, func(t *testing.T) {
		holdFirst := make(chan struct{})
		started := make(chan struct{})
		var chunkN atomic.Int32
		writeChunk := func(id uint64) func([]byte, leapmuxv1.ChannelMessageFlags) error {
			return func(chunk []byte, flags leapmuxv1.ChannelMessageFlags) error {
				if id == 1 && chunkN.Add(1) == 1 {
					close(started)
					<-holdFirst
				}
				frame, err := channelwire.SealChannelMessage(ch.session, ch.channelID, id, flags, chunk)
				if err != nil {
					return err
				}
				mu.Lock()
				recs = append(recs, frameRec{id: id, flags: flags})
				mu.Unlock()
				return channelwire.WriteChannelMessage(ch.ctx, ch.ws, frame)
			}
		}

		bigDone := make(chan error, 1)
		go func() {
			bigDone <- ch.sendGate.Send(context.Background(), nil, 1, bigPlain, writeChunk(1))
		}()
		// A big send that never starts deadlocks the bubble, which fails the test.
		<-started

		// Park small on the frame permit while big holds it; releasing holdFirst
		// lets small win the between-chunk acquire (synchronous Send would deadlock).
		smallDone := make(chan error, 1)
		go func() {
			smallDone <- ch.sendGate.Send(context.Background(), nil, 2, smallPlain, writeChunk(2))
		}()
		synctest.Wait()
		require.Equal(t, 1, ch.sendGate.FrameWaiters(), "the small send must wait before the first frame returns")
		close(holdFirst)

		require.NoError(t, <-smallDone)
		require.NoError(t, <-bigDone)
	})

	mu.Lock()
	got := append([]frameRec(nil), recs...)
	mu.Unlock()
	require.GreaterOrEqual(t, len(got), 3)
	assert.Equal(t, uint64(1), got[0].id)
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE, got[0].flags)
	assert.Equal(t, uint64(2), got[1].id, "small frame must land between big chunks")
	assert.Equal(t, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, got[1].flags)
	assert.Equal(t, uint64(1), got[2].id)

	for range got {
		select {
		case fr := <-frames:
			require.NotNil(t, fr.plaintext, "decrypt failed: wire order diverged from nonce order")
		case <-time.After(30 * time.Second):
			t.Fatal("recorder did not observe all frames")
		}
	}
}

func mustMarshalInner(t *testing.T, method string, payload []byte) []byte {
	t.Helper()
	pt, err := proto.Marshal(&leapmuxv1.InnerMessage{
		Kind: &leapmuxv1.InnerMessage_Request{
			Request: &leapmuxv1.InnerRpcRequest{Method: method, Payload: payload},
		},
	})
	require.NoError(t, err)
	return pt
}

// A caller context cancelled at entry must emit no frame and must NOT cancel
// the channel (ErrSendAborted is not a transport failure).
func TestChannelSendCancelledCtxEmitsNothingAndLeavesChannelOpen(t *testing.T) {
	ch, frames := pairedSendChannel(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := ch.SendRPCNoWait(ctx, "Nope", []byte("x"), RPCHandlers{})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, ch.Closed(), "an entry-ctx abort must not cancel the shared channel")

	select {
	case fr := <-frames:
		t.Fatalf("cancelled entry must emit no frame, got correlation=%d flags=%v", fr.correlationID, fr.flags)
	case <-time.After(100 * time.Millisecond):
	}
}

// An encrypt/write failure must cancel the channel so pooled callers re-open.
func TestChannelSendWriteFailureCancelsChannel(t *testing.T) {
	ch, _ := pairedSendChannel(t)

	// Tear down the peer socket so the next Write fails.
	require.NoError(t, ch.ws.CloseNow())

	_, err := ch.SendRPCNoWait(context.Background(), "Doomed", []byte("x"), RPCHandlers{})
	require.Error(t, err)
	assert.True(t, ch.Closed(), "a write failure must cancel the channel")
}

type stalledFrameSocket struct {
	io.ReadWriteCloser
	writing chan struct{}
	closed  chan struct{}
}

func (s *stalledFrameSocket) Write([]byte) (int, error) {
	close(s.writing)
	<-s.closed
	return 0, io.ErrClosedPipe
}

func (s *stalledFrameSocket) Close() error {
	close(s.closed)
	return s.ReadWriteCloser.Close()
}

type stalledFrameTransport struct {
	writing chan struct{}
	closed  chan struct{}
}

func (transport stalledFrameTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	socket, ok := response.Body.(io.ReadWriteCloser)
	if !ok {
		return nil, errors.Join(errors.New("the test relay did not upgrade the WebSocket"), response.Body.Close())
	}
	response.Body = &stalledFrameSocket{
		ReadWriteCloser: socket,
		writing:         transport.writing,
		closed:          transport.closed,
	}
	return response, nil
}

func TestTunnelDialReleasesAStalledFrame(t *testing.T) {
	writing := make(chan struct{})
	socketClosed := make(chan struct{})
	ch, _ := pairedSendChannelWithClient(t, &http.Client{
		Transport: stalledFrameTransport{writing: writing, closed: socketClosed},
	})
	dialCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		conn, err := DialTunnelContext(dialCtx, ch, "example.test", 443)
		if conn != nil {
			_ = conn.Close()
		}
		result <- err
	}()

	deadline, cancelDeadline := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelDeadline()
	select {
	case <-writing:
	case <-deadline.Done():
		t.Fatal("the tunnel dial did not reach the frame write")
	}
	cancel()
	select {
	case err := <-result:
		require.ErrorContains(t, err, "send")
		assert.True(t, ch.Closed(), "a stalled frame must retire the shared channel")
		ch.mu.Lock()
		assert.Empty(t, ch.streamCbs, "the failed dial must unregister its stream")
		ch.mu.Unlock()
	case <-deadline.Done():
		t.Fatal("the stalled frame kept the canceled tunnel dial from returning")
	}
}

// deliverResponse must drop an orphaned partial reassembly when it retires the
// last handler for that correlation id.
func TestDeliverResponseDropsOrphanedPartial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch := &Channel{
		ctx:            ctx,
		cancel:         cancel,
		maxReassembled: contracts.DefaultMaxReassembledMessageSize,
		pending:        make(map[uint64]chan<- *leapmuxv1.InnerRpcResponse),
		streamCbs:      make(map[uint64]*streamCallback),
		reassembly:     make(map[uint64]*channelwire.ChunkBuffer),
	}
	const reqID = 9
	respCh := make(chan *leapmuxv1.InnerRpcResponse, 1)
	ch.pending[reqID] = respCh
	ch.reassembly[reqID] = &channelwire.ChunkBuffer{Parts: [][]byte{[]byte("partial")}, Total: 7}

	require.True(t, ch.deliverResponse(reqID, channelwire.NewPayloadResponse([]byte("ok"))))

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.NotContains(t, ch.pending, uint64(reqID))
	assert.NotContains(t, ch.reassembly, uint64(reqID),
		"retiring the last handler must drop its orphaned partial")
	assert.Equal(t, []byte("ok"), (<-respCh).GetPayload())
}

// After N tunnel writes and N acks, Channel.pending must be empty: deliverResponse
// is one-shot and runAckLoop must not leave registrations behind.
func TestChannelPendingEmptyAfterWritesAndAcks(t *testing.T) {
	ch, _ := pairedSendChannel(t)
	tc := newOpenedConn(ch, "conn-pending", "example.test", 443)

	const n = 8
	for range n {
		_, err := tc.Write([]byte("x"))
		require.NoError(t, err)
	}
	ch.mu.Lock()
	require.Equal(t, n, len(ch.pending), "each Write registers one pending ack handler")
	ids := make([]uint64, 0, n)
	for id := range ch.pending {
		ids = append(ids, id)
	}
	ch.mu.Unlock()

	for _, id := range ids {
		require.True(t, ch.deliverResponse(id, &leapmuxv1.InnerRpcResponse{}))
	}

	require.Eventually(t, func() bool {
		return tc.sendWindow.InUse() == 0
	}, 2*time.Second, 5*time.Millisecond, "ack loop must grant every slot back")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	assert.Empty(t, ch.pending, "every one-shot pending registration must be consumed")
}

// The worker fails a live stream whose frame selects no action, so each sender
// must select its action on the wire. A revision with an empty payload must
// stay a revision: a WatchEventsRequest that watches nothing encodes to zero
// bytes, and it leaves the stream open.
func TestStreamFramesSelectTheirActionOnTheWire(t *testing.T) {
	decodeAction := func(t *testing.T, frame recordedFrame) *leapmuxv1.InnerStreamRequest {
		t.Helper()
		var envelope leapmuxv1.InnerMessage
		require.NoError(t, proto.Unmarshal(frame.plaintext, &envelope))
		request := envelope.GetStreamRequest()
		require.NotNil(t, request, "expected a stream request, got %T", envelope.GetKind())
		return request
	}
	nextFrame := func(t *testing.T, frames <-chan recordedFrame) recordedFrame {
		t.Helper()
		select {
		case frame := <-frames:
			return frame
		case <-testutil.DeadlineContext(t).Done():
			t.Fatal("the channel sent no frame")
			return recordedFrame{}
		}
	}

	for name, payload := range map[string][]byte{"a revision": []byte("update"), "an empty revision": nil} {
		t.Run(name, func(t *testing.T) {
			ch, frames := pairedSendChannel(t)
			require.NoError(t, ch.SendStreamRequest(t.Context(), 7, payload))

			frame := nextFrame(t, frames)
			assert.Equal(t, uint64(7), frame.correlationID, "the frame addresses the open stream")
			request := decodeAction(t, frame)
			require.IsType(t, &leapmuxv1.InnerStreamRequest_Payload{}, request.GetAction())
			assert.Equal(t, len(payload), len(request.GetPayload()))
		})
	}

	t.Run("a cancel", func(t *testing.T) {
		ch, frames := pairedSendChannel(t)
		require.NoError(t, ch.CancelStream(t.Context(), 7))

		frame := nextFrame(t, frames)
		assert.Equal(t, uint64(7), frame.correlationID, "the frame addresses the open stream")
		require.IsType(t, &leapmuxv1.InnerStreamRequest_Cancel{}, decodeAction(t, frame).GetAction())
	})
}
