package service_test

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/channelwire/channelwiretest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/channelmgr"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/hub/workermgr"
	"github.com/leapmux/leapmux/internal/sendq"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

// mountMediaStream serves /ws/worker-media beside the routes of env.
func mountMediaStream(env *regKeyEnv) {
	mountMediaStreamWithPool(env, sendq.NewMaxBytesPoolForTest())
}

// mountMediaStreamWithPool also sets the memory for the frames that wait for a Worker.
func mountMediaStreamWithPool(env *regKeyEnv, pool *sendq.Pool) {
	env.mux.Handle(channelwire.WSRouteWorkerMedia, service.NewWorkerMediaStreamHandler(env.connector, pool))
}

func dialWorkerMedia(t *testing.T, ctx context.Context, env *regKeyEnv, token string) *workerhub.WorkerMediaStream {
	t.Helper()
	stream, err := workerhub.DialWorkerMediaStream(ctx, env.server.Client(), env.server.URL, token)
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.CloseNow() })
	return stream
}

// connectStreamWorker opens the control stream of worker and returns it with the ID
// that the Hub assigned to that connection.
func connectStreamWorker(t *testing.T, ctx context.Context, env *regKeyEnv, worker streamWorkerFixture) (*workerTestPeer, uint64) {
	t.Helper()
	control := dialWorker(t, ctx, env.server, worker.token)
	require.NoError(t, control.Send(helloRequest(postQuantumHello(0x31))))
	greeting, err := control.Receive()
	require.NoError(t, err)
	connID := greeting.GetWorkerIdentity().GetWorkerConnId()
	require.NotZero(t, connID)
	return control, connID
}

// attachMedia opens a media stream for the control connection connID and waits until
// the Hub attached it in place of previous.
func attachMedia(t *testing.T, ctx context.Context, env *regKeyEnv, worker streamWorkerFixture, connID uint64, previous *workermgr.Conn) (*workerhub.WorkerMediaStream, *workermgr.Conn) {
	t.Helper()
	stream := dialWorkerMedia(t, ctx, env, worker.token)
	require.NoError(t, stream.SendHello(ctx, &leapmuxv1.WorkerMediaHello{WorkerConnId: connID}))
	attached := func() *workermgr.Conn { return env.wMgr.ConnForTrustedPath(worker.ID).MediaConn() }
	require.True(t, testutil.AssertEventually(t, func() bool { return attached() != nil && attached() != previous }))
	return stream, attached()
}

// registerWorkerChannel registers a channel of the control connection connID. A media
// channel also belongs to the media connection mediaConnID.
func registerWorkerChannel(t *testing.T, env *regKeyEnv, worker streamWorkerFixture, connID, mediaConnID uint64, channelID string) {
	t.Helper()
	class := leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL
	if mediaConnID != 0 {
		class = leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA
	}
	require.True(t, env.channelMgr.RegisterForWorkerConnWithClass(
		channelID, worker.ID, connID, mediaConnID, class, env.adminID(t), channelmgr.AuthInfo{}, nil))
}

// bindMediaViewer binds channelID to a viewer that gets each frame through send.
func bindMediaViewer(t *testing.T, env *regKeyEnv, channelID, viewerID string, send channelmgr.SendFunc) {
	t.Helper()
	env.channelMgr.BindUserForClass(env.adminID(t), viewerID, leapmuxv1.ChannelClass_CHANNEL_CLASS_MEDIA, send, nil)
	_, bound, err := env.channelMgr.UseAuthorizedChannel(channelID, viewerID, nil, nil)
	require.NoError(t, err)
	require.True(t, bound)
}

// requireCloseNotice waits until the Worker learns on its control stream that a
// channel closed, and requires that it is channelID.
func requireCloseNotice(t *testing.T, control *workerTestPeer, channelID string) {
	t.Helper()
	for {
		msg, err := control.Receive()
		require.NoError(t, err)
		if notice := msg.GetChannelClose(); notice != nil {
			require.Equal(t, channelID, notice.GetChannelId())
			return
		}
	}
}

func TestWorkerMediaStream_RefusesTheUpgradeForABadCredential(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	for _, token := range []string{"", "unknown-token"} {
		_, err := workerhub.DialWorkerMediaStream(t.Context(), env.server.Client(), env.server.URL, token)
		requireUpgradeRefused(t, err, http.StatusUnauthorized)
	}
}

func TestWorkerMediaStream_AnswersAStoreFaultInTheTokenReadWith500(t *testing.T) {
	t.Parallel()
	env := newRegKeyEnv(t, testConfig(), seedSMTP, regKeyEnvOptions{connectorStore: func(st store.Store) store.Store { return workerFaultStore{Store: st} }})
	mountMediaStream(env)
	_, err := workerhub.DialWorkerMediaStream(t.Context(), env.server.Client(), env.server.URL, "anything")
	requireUpgradeRefused(t, err, http.StatusInternalServerError)
	assert.ErrorContains(t, err, "internal server error")
}

func TestWorkerMediaStream_ClosesADeletedWorkerWithItsReason(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	require.NoError(t, env.store.Workers().MarkDeleted(t.Context(), worker.ID))
	ctx := testutil.DeadlineContext(t)
	_, err := dialWorkerMedia(t, ctx, env, worker.token).Receive(ctx)
	requireWorkerClose(t, err, websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonDeleted)
}

func TestWorkerMediaStream_EndsAStreamWhoseHelloNeverArrives(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	env := regKeyEnvFromStore(t, hubtestutil.OpenTestStore(t), testConfig(), seedSMTP, regKeyEnvOptions{}, clock)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	newTimer, stopTimer := testutil.NewTimerTraps(t, clock, "worker-hello")

	stream := dialWorkerMedia(t, ctx, env, worker.token)
	delay := testutil.WaitForTimer(t, ctx, newTimer)
	testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stopTimer)

	_, err := stream.Receive(ctx)
	requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonHelloTimeout)
}

func TestWorkerMediaStream_RefusesAHelloThatIdentifiesNoLiveControlConnection(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	_, connID := connectStreamWorker(t, ctx, env, worker)
	for _, tc := range []struct {
		name   string
		connID uint64
		status websocket.StatusCode
		reason string
	}{
		{"a stale control connection", connID + 1, websocket.StatusPolicyViolation, channelwire.WorkerCloseReasonMediaConnMismatch},
		{"no control connection", 0, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := dialWorkerMedia(t, ctx, env, worker.token)
			require.NoError(t, stream.SendHello(ctx, &leapmuxv1.WorkerMediaHello{WorkerConnId: tc.connID}))
			_, err := stream.Receive(ctx)
			requireWorkerClose(t, err, tc.status, tc.reason)
			assert.Nil(t, env.wMgr.ConnForTrustedPath(worker.ID).MediaConn())
		})
	}
}

func TestWorkerMediaStream_RefusesAControlMessage(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	_, connID := connectStreamWorker(t, ctx, env, worker)
	stream, _ := attachMedia(t, ctx, env, worker, connID, nil)

	require.NoError(t, stream.Send(ctx, helloRequest(postQuantumHello(0x31))))

	_, err := stream.Receive(ctx)
	requireWorkerClose(t, err, websocket.StatusProtocolError, channelwire.WorkerCloseReasonInvalidMessage)
	assert.True(t, env.wMgr.OnlineForTrustedPath(worker.ID), "a fault on the media stream must not end the control stream")
}

func TestWorkerMediaStream_AnEndedStreamClosesOnlyItsOwnChannels(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	control, connID := connectStreamWorker(t, ctx, env, worker)

	first, firstConn := attachMedia(t, ctx, env, worker, connID, nil)
	registerWorkerChannel(t, env, worker, connID, 0, "control")
	registerWorkerChannel(t, env, worker, connID, firstConn.ConnID(), "media-1")

	// A second media stream replaces the first one.
	second, secondConn := attachMedia(t, ctx, env, worker, connID, firstConn)
	registerWorkerChannel(t, env, worker, connID, secondConn.ConnID(), "media-2")
	requireCloseNotice(t, control, "media-1")
	// The Hub closes the socket after the teardown of the first stream, so a wrong
	// effect of that teardown on the second one is visible now.
	_, err := first.Receive(ctx)
	require.Error(t, err)
	assert.False(t, env.channelMgr.Exists("media-1"))
	assert.True(t, env.channelMgr.Exists("media-2"))
	assert.True(t, env.channelMgr.Exists("control"))
	assert.Same(t, secondConn, env.wMgr.ConnForTrustedPath(worker.ID).MediaConn(),
		"the teardown of a replaced stream must not detach its replacement")

	require.NoError(t, second.Close())
	requireCloseNotice(t, control, "media-2")
	assert.False(t, env.channelMgr.Exists("media-2"))
	assert.True(t, env.channelMgr.Exists("control"))
	assert.Nil(t, env.wMgr.ConnForTrustedPath(worker.ID).MediaConn())
	assert.True(t, env.wMgr.OnlineForTrustedPath(worker.ID))
}

func TestWorkerMediaStream_AFrameWithoutAViewerClosesOnlyItsChannel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// bind connects the channel to its viewer, or it is nil for a channel without one.
		bind func(t *testing.T, env *regKeyEnv, channelID string)
	}{
		{"no viewer", nil},
		{"a viewer that is gone", func(t *testing.T, env *regKeyEnv, channelID string) {
			bindMediaViewer(t, env, channelID, "gone", func(*leapmuxv1.ChannelMessage) error { return net.ErrClosed })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := setupRegKeyEnv(t)
			mountMediaStream(env)
			worker := registerStreamWorker(t, env)
			ctx := testutil.DeadlineContext(t)
			control, connID := connectStreamWorker(t, ctx, env, worker)
			stream, mediaConn := attachMedia(t, ctx, env, worker, connID, nil)
			registerWorkerChannel(t, env, worker, connID, 0, "control")
			registerWorkerChannel(t, env, worker, connID, mediaConn.ConnID(), "media-1")
			registerWorkerChannel(t, env, worker, connID, mediaConn.ConnID(), "media-2")
			if tc.bind != nil {
				tc.bind(t, env, "media-1")
			}
			received := make(chan *leapmuxv1.ChannelMessage, 1)
			bindMediaViewer(t, env, "media-2", "viewer", func(msg *leapmuxv1.ChannelMessage) error {
				received <- msg
				return nil
			})
			sendFrame := func(channelID string) {
				t.Helper()
				require.NoError(t, stream.Send(ctx, &leapmuxv1.ConnectRequest{Payload: &leapmuxv1.ConnectRequest_ChannelMessageResp{
					ChannelMessageResp: channelwiretest.MarkedFrame(channelID, 1, 16),
				}}))
			}

			sendFrame("media-1")
			requireCloseNotice(t, control, "media-1")
			assert.False(t, env.channelMgr.Exists("media-1"))

			sendFrame("media-2")
			select {
			case msg := <-received:
				assert.Equal(t, "media-2", msg.GetChannelId())
			case <-ctx.Done():
				t.Fatal("the other channel of the stream no longer reaches its viewer")
			}
			assert.True(t, env.channelMgr.Exists("media-2"))
			assert.True(t, env.channelMgr.Exists("control"))
		})
	}
}

func TestWorkerMediaStream_AWorkerThatDoesNotReadLosesOnlyTheChannelThatFillsItsQueue(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStreamWithPool(env, sendq.NewPool(sendq.PoolConfig{Capacity: 1 << 20}))
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	control, connID := connectStreamWorker(t, ctx, env, worker)
	// The test never reads this stream, so the socket fills first and then the queue.
	_, mediaConn := attachMedia(t, ctx, env, worker, connID, nil)
	registerWorkerChannel(t, env, worker, connID, 0, "control")
	registerWorkerChannel(t, env, worker, connID, mediaConn.ConnID(), "media-1")
	registerWorkerChannel(t, env, worker, connID, mediaConn.ConnID(), "media-2")
	send := func(channelID string, size int) error {
		return mediaConn.Send(&leapmuxv1.ConnectResponse{Payload: &leapmuxv1.ConnectResponse_ChannelMessage{
			ChannelMessage: channelwiretest.MarkedFrame(channelID, 1, size),
		}})
	}

	var err error
	for err == nil {
		require.NoError(t, ctx.Err(), "the queue never filled")
		err = send("media-1", 64<<10)
	}
	require.ErrorIs(t, err, workermgr.ErrChannelShed)

	requireCloseNotice(t, control, "media-1")
	assert.False(t, env.channelMgr.Exists("media-1"))
	assert.True(t, env.channelMgr.Exists("media-2"))
	assert.True(t, env.channelMgr.Exists("control"))
	assert.NoError(t, send("media-2", 16), "the stream still serves the other channel")
	assert.Same(t, mediaConn, env.wMgr.ConnForTrustedPath(worker.ID).MediaConn())
}

func TestWorkerMediaStream_TellsAWorkerThatTheHubShutsDown(t *testing.T) {
	t.Parallel()
	env := setupRegKeyEnv(t)
	mountMediaStream(env)
	worker := registerStreamWorker(t, env)
	ctx := testutil.DeadlineContext(t)
	_, connID := connectStreamWorker(t, ctx, env, worker)
	stream := dialWorkerMedia(t, ctx, env, worker.token)

	env.wMgr.FenceAll()
	require.NoError(t, stream.SendHello(ctx, &leapmuxv1.WorkerMediaHello{WorkerConnId: connID}))

	_, err := stream.Receive(ctx)
	requireWorkerClose(t, err, websocket.StatusServiceRestart, channelwire.WorkerCloseReasonHubShuttingDown)
}
