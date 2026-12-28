package controlipc_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/service"
)

const (
	tunnelWorkerID  = "worker-A"
	tunnelSiblingID = "worker-B"
)

var tunnelUser = userid.MustNew("u-1")

type (
	sessionStream = leapmuxv1connect.ControlIPCServiceOpenTunnelSessionClientStream
	connStream    = leapmuxv1connect.ControlIPCServiceDialTunnelConnClientStream
)

// tunnelFixture is a real tab socket with a real store of tunnel sessions on a
// real bus, and a Router with test doubles for its two tunnel destinations.
type tunnelFixture struct {
	client  leapmuxv1connect.ControlIPCServiceClient
	server  *controlipc.Server
	store   *service.TabTunnelStore
	bus     *service.PrivateEventsBus
	router  *controlipc.Router
	local   *controlipctest.LocalTunnels
	sibling *controlipctest.SiblingTunnels
	// lists receives the session list of each TabTunnelsChanged event.
	lists <-chan []*leapmuxv1.TabTunnelInfo
}

func tunnelTokenInfo() controlipc.TokenInfo {
	return controlipc.TokenInfo{
		UserID: tunnelUser, WorkerID: tunnelWorkerID, TabID: "agent-1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
	}
}

// newTunnelFixture starts the socket. configure changes the Router and the
// options before the socket listens.
func newTunnelFixture(t *testing.T, configure ...func(router *controlipc.Router, opts *controlipc.Options)) *tunnelFixture {
	t.Helper()
	bus := service.NewPrivateEventsBus()
	t.Cleanup(bus.Stop)
	f := &tunnelFixture{
		store:   service.NewTabTunnelStore(bus),
		bus:     bus,
		local:   &controlipctest.LocalTunnels{},
		sibling: controlipctest.NewSiblingTunnels(),
	}
	f.router = &controlipc.Router{
		WorkerID: tunnelWorkerID, UserID: tunnelUser,
		LocalTunnels: f.local, SiblingTunnels: f.sibling,
	}
	opts := controlipc.Options{TokenInfo: tunnelTokenInfo(), Router: f.router, TabTunnels: f.store}
	for _, change := range configure {
		change(f.router, &opts)
	}
	f.lists = controlipctest.TabTunnelLists(t, bus, tunnelUser)
	f.client, f.server = listenTestServer(t, opts, (*hubtransport.Endpoint).StreamClient)
	return f
}

// awaitEmptyList reads the session lists until one is empty.
func (f *tunnelFixture) awaitEmptyList(t *testing.T) {
	t.Helper()
	for len(testutil.Receive(t, f.lists, "a session list")) > 0 {
	}
}

// heldStreamLimit limits the life of a stream that a test holds open through
// its other waits: each session stream, and the stalled connection streams of
// the flow-control test. It is longer than the deadline of every other wait,
// so a test that stalls fails at the wait that stalled, and not at a stream
// that ended under it. A shorter limit lets a held stream end first, which
// hides the stall that the test exists to find.
const heldStreamLimit = 30 * time.Second

// startSession opens a session stream. The caller reads its first message.
func (f *tunnelFixture) startSession(t *testing.T, workerID, addr string, port uint32) (sessionStream, context.CancelFunc, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), heldStreamLimit)
	t.Cleanup(cancel)
	stream, err := f.client.OpenTunnelSession(ctx, &leapmuxv1.OpenTunnelSessionRequest{
		TargetWorkerId: workerID, TargetAddr: addr, TargetPort: port,
	})
	return stream, cancel, err
}

// openSession opens a session, reads `opened`, and returns the stream, the
// session id, and the cancel function of the stream.
func (f *tunnelFixture) openSession(t *testing.T, workerID, addr string, port uint32) (sessionStream, string, context.CancelFunc) {
	t.Helper()
	stream, cancel, err := f.startSession(t, workerID, addr, port)
	require.NoError(t, err)
	msg, err := stream.Receive()
	require.NoError(t, err)
	require.NotNil(t, msg.GetOpened(), "the first message of a session is opened")
	require.NotEmpty(t, msg.GetOpened().GetSessionId())
	return stream, msg.GetOpened().GetSessionId(), cancel
}

// sessionError opens a session that the Worker must refuse, and returns the
// refusal.
func (f *tunnelFixture) sessionError(t *testing.T, workerID, addr string, port uint32) error {
	t.Helper()
	stream, _, err := f.startSession(t, workerID, addr, port)
	if err != nil {
		return err
	}
	_, err = stream.Receive()
	require.Error(t, err, "the Worker must refuse the session")
	return err
}

// openSiblingSession opens a session to the sibling Worker, and returns the
// double of that session too.
func (f *tunnelFixture) openSiblingSession(t *testing.T) (sessionStream, string, *controlipctest.SiblingSession) {
	t.Helper()
	stream, id, _ := f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)
	return stream, id, f.sibling.NextSession(t)
}

func openFrame(sessionID string) *leapmuxv1.DialTunnelConnRequest {
	return &leapmuxv1.DialTunnelConnRequest{
		Frame: &leapmuxv1.DialTunnelConnRequest_Open{Open: &leapmuxv1.DialTunnelConnOpen{SessionId: sessionID}},
	}
}

func dataFrame(data []byte) *leapmuxv1.DialTunnelConnRequest {
	return &leapmuxv1.DialTunnelConnRequest{Frame: &leapmuxv1.DialTunnelConnRequest_Data{Data: data}}
}

// startConn opens a connection stream on client and sends first. The caller
// reads its first message.
func startConn(t *testing.T, client leapmuxv1connect.ControlIPCServiceClient, first *leapmuxv1.DialTunnelConnRequest) (connStream, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	t.Cleanup(cancel)
	return startConnOn(t, ctx, client, first), cancel
}

// startConnOn is startConn for a stream that lives on ctx.
func startConnOn(t *testing.T, ctx context.Context, client leapmuxv1connect.ControlIPCServiceClient, first *leapmuxv1.DialTunnelConnRequest) connStream {
	t.Helper()
	stream, err := client.DialTunnelConn(ctx)
	require.NoError(t, err)
	// The server can refuse the stream before it reads a frame. A write that
	// returns EOF leaves the server's status for the caller to read with Receive.
	if err := stream.Send(first); !errors.Is(err, io.EOF) {
		require.NoError(t, err)
	}
	return stream
}

// requireConnOpened reads the first message of a connection's stream, which
// must be `opened`.
func requireConnOpened(t *testing.T, stream connStream) {
	t.Helper()
	msg, err := stream.Receive()
	require.NoError(t, err)
	require.NotNil(t, msg.GetOpened(), "the first message of a connection is opened, got %v", msg)
}

// dial opens a connection of sessionID and reads `opened`.
func (f *tunnelFixture) dial(t *testing.T, sessionID string) (connStream, context.CancelFunc) {
	t.Helper()
	stream, cancel := startConn(t, f.client, openFrame(sessionID))
	requireConnOpened(t, stream)
	return stream, cancel
}

// dialOn is dial for a stream that lives on ctx. A test uses it for a stream
// that must outlive the deadline of its other waits.
func (f *tunnelFixture) dialOn(t *testing.T, ctx context.Context, sessionID string) connStream {
	t.Helper()
	stream := startConnOn(t, ctx, f.client, openFrame(sessionID))
	requireConnOpened(t, stream)
	return stream
}

// dialError opens a connection that the Worker must refuse, and returns the
// refusal.
func (f *tunnelFixture) dialError(t *testing.T, sessionID string) error {
	t.Helper()
	stream, _ := startConn(t, f.client, openFrame(sessionID))
	_, err := stream.Receive()
	require.Error(t, err, "the Worker must refuse the connection")
	return err
}

// requireConnectError asserts the code of err, and its message when message is
// not empty.
func requireConnectError(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, connect.CodeOf(err), "error: %v", err)
	if message != "" {
		var connectErr *connect.Error
		require.ErrorAs(t, err, &connectErr)
		assert.Equal(t, message, connectErr.Message())
	}
}

// requireStreamEnd asserts that a stream ended with no error.
func requireStreamEnd[M any](t *testing.T, receive func() (M, error)) {
	t.Helper()
	msg, err := receive()
	require.ErrorIs(t, err, io.EOF, "the stream must end with no error, got message %v", msg)
}

// The reasons of the end of a session.
const (
	endTargetLost     = leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST
	endStopped        = leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_STOPPED
	endWorkerStopping = leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_WORKER_STOPPING
)

// requireSessionEnded asserts the reason of a session's end.
func requireSessionEnded(t *testing.T, ended *leapmuxv1.TunnelSessionEnded, want leapmuxv1.TunnelSessionEndReason) {
	t.Helper()
	require.NotNil(t, ended, "the Worker must state the end of the session")
	assert.Equal(t, want, ended.GetReason())
}

// withWorkerLifetime returns a configuration of newTunnelFixture that gives
// the socket a lifetime, and the function that ends it, as a stop of the
// Worker does.
func withWorkerLifetime(t *testing.T) (func(*controlipc.Router, *controlipc.Options), context.CancelFunc) {
	t.Helper()
	lifetime, stopWorker := context.WithCancel(context.Background())
	t.Cleanup(stopWorker)
	return func(_ *controlipc.Router, opts *controlipc.Options) { opts.Lifetime = lifetime }, stopWorker
}

// readUntilSessionEnded reads a connection's stream, skips its data, and
// returns the `session_ended` message. Any other end fails the test.
func readUntilSessionEnded(t *testing.T, stream connStream) *leapmuxv1.TunnelSessionEnded {
	t.Helper()
	for {
		msg, err := stream.Receive()
		require.NoError(t, err, "the stream must state the end of its session, and never fail")
		if ended := msg.GetSessionEnded(); ended != nil {
			return ended
		}
		require.NotNil(t, msg.GetEvent(), "an empty message")
	}
}

// readUntilEOFMessage reads a connection's stream until `eof`, and returns the
// data before it.
func readUntilEOFMessage(t *testing.T, stream connStream) []byte {
	t.Helper()
	var data bytes.Buffer
	for {
		msg, err := stream.Receive()
		require.NoError(t, err)
		if msg.GetEof() != nil {
			return data.Bytes()
		}
		_, isData := msg.GetEvent().(*leapmuxv1.DialTunnelConnResponse_Data)
		require.True(t, isData, "expected data or eof, got %v", msg)
		data.Write(msg.GetData())
	}
}

// readData reads data frames of a connection's stream until it holds n bytes.
func readData(t *testing.T, stream connStream, n int) []byte {
	t.Helper()
	var data bytes.Buffer
	for data.Len() < n {
		msg, err := stream.Receive()
		require.NoError(t, err)
		_, isData := msg.GetEvent().(*leapmuxv1.DialTunnelConnResponse_Data)
		require.True(t, isData, "expected data, got %v", msg)
		data.Write(msg.GetData())
	}
	return data.Bytes()
}

func TestOpenTunnelSession_SelectsThisWorker(t *testing.T) {
	f := newTunnelFixture(t)

	// An empty id and the Router's own id both select this Worker.
	_, first, _ := f.openSession(t, "", "127.0.0.1", 8080)
	_, second, _ := f.openSession(t, tunnelWorkerID, "127.0.0.1", 8081)
	require.NotEqual(t, first, second)

	assert.Empty(t, f.sibling.Opens(), "a session to this Worker must open no channel to a sibling")
	sessions := f.store.Sessions(tunnelUser)
	require.Len(t, sessions, 2)
	for _, session := range sessions {
		assert.Equal(t, tunnelWorkerID, session.GetTargetWorkerId(),
			"the resolved target states this Worker's id, never an empty one")
	}
}

func TestOpenTunnelSession_SelectsTheSibling(t *testing.T) {
	f := newTunnelFixture(t)

	f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)

	assert.Equal(t, []controlipctest.SiblingOpen{
		{WorkerID: tunnelSiblingID, UserID: tunnelUser.String(), Addr: "10.0.0.5", Port: 5432},
	}, f.sibling.Opens())
	assert.Empty(t, f.local.Dials())
	sessions := f.store.Sessions(tunnelUser)
	require.Len(t, sessions, 1)
	assert.Equal(t, tunnelSiblingID, sessions[0].GetTargetWorkerId())
	assert.Equal(t, "10.0.0.5", sessions[0].GetTargetAddr())
	assert.Equal(t, uint32(5432), sessions[0].GetTargetPort())
}

func TestOpenTunnelSession_RefusesAnInvalidTarget(t *testing.T) {
	f := newTunnelFixture(t)

	for _, workerID := range []string{"", tunnelSiblingID} {
		requireConnectError(t, f.sessionError(t, workerID, "", 80), connect.CodeInvalidArgument, "target_addr is required")
		requireConnectError(t, f.sessionError(t, workerID, "127.0.0.1", 0), connect.CodeInvalidArgument, "target_port must be 1-65535")
		requireConnectError(t, f.sessionError(t, workerID, "127.0.0.1", 65536), connect.CodeInvalidArgument, "target_port must be 1-65535")
	}

	assert.Empty(t, f.sibling.Opens(), "a refused target must reach no Worker")
	assert.Empty(t, f.local.Dials())
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

func TestOpenTunnelSession_WithoutASiblingClient(t *testing.T) {
	f := newTunnelFixture(t, func(router *controlipc.Router, _ *controlipc.Options) {
		router.SiblingTunnels = nil
	})

	requireConnectError(t, f.sessionError(t, tunnelSiblingID, "10.0.0.5", 5432), connect.CodeUnimplemented, "")
	assert.Empty(t, f.store.Sessions(tunnelUser))

	// A tunnel to this Worker still works.
	f.openSession(t, "", "127.0.0.1", 8080)
}

func TestOpenTunnelSession_WithoutALocalDialer(t *testing.T) {
	f := newTunnelFixture(t, func(router *controlipc.Router, _ *controlipc.Options) {
		router.LocalTunnels = nil
	})

	requireConnectError(t, f.sessionError(t, "", "127.0.0.1", 8080), connect.CodeUnimplemented, "")
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

func TestOpenTunnelSession_WithoutAStore(t *testing.T) {
	f := newTunnelFixture(t, func(_ *controlipc.Router, opts *controlipc.Options) {
		opts.TabTunnels = nil
	})

	const refusal = "tab tunnels not configured"
	requireConnectError(t, f.sessionError(t, "", "127.0.0.1", 8080), connect.CodeUnimplemented, refusal)
	requireConnectError(t, f.dialError(t, "any-session"), connect.CodeUnimplemented, refusal)

	// A Worker without a store refuses the dial even if it receives only headers.
	stream, err := f.client.DialTunnelConn(testutil.DeadlineContext(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	require.NoError(t, stream.SendHeaders())
	_, err = stream.Receive()
	requireConnectError(t, err, connect.CodeUnimplemented, refusal)

	assert.Empty(t, f.sibling.Opens())
	assert.Empty(t, f.local.Dials())
}

// The store keeps a session under its owner, and a Worker without an owner has
// none. The handler must then close the session that the Router opened, or its
// channel to the sibling stays open until the Worker stops.
func TestOpenTunnelSession_RefusesASessionWithoutAnOwner(t *testing.T) {
	f := newTunnelFixture(t, func(router *controlipc.Router, _ *controlipc.Options) {
		router.UserID = userid.UserID{}
	})

	err := f.sessionError(t, tunnelSiblingID, "10.0.0.5", 5432)

	requireConnectError(t, err, connect.CodeInternal, "the worker has no owner for a tunnel session")
	session := f.sibling.NextSession(t)
	session.AwaitClosed(t)
	assert.Equal(t, 1, session.Closes())
	assert.Empty(t, f.store.Sessions(tunnelUser))
	assert.Empty(t, f.lists, "a refused session must publish no list")
}

func TestOpenTunnelSession_RelaysAnOpenFailure(t *testing.T) {
	f := newTunnelFixture(t)
	f.sibling.OpenErr = connect.NewError(connect.CodeUnavailable, "worker-B is offline")

	requireConnectError(t, f.sessionError(t, tunnelSiblingID, "10.0.0.5", 5432), connect.CodeUnavailable, "worker-B is offline")
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

func TestOpenTunnelSession_RegistersTheSession(t *testing.T) {
	f := newTunnelFixture(t)

	_, id, cancel := f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)

	sessions := f.store.Sessions(tunnelUser)
	require.Len(t, sessions, 1)
	assert.Equal(t, id, sessions[0].GetSessionId())
	assert.Equal(t, "agent-1", sessions[0].GetTabId(), "the tab comes from the token of the socket")
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, sessions[0].GetTabType())
	assert.Equal(t, tunnelSiblingID, sessions[0].GetTargetWorkerId())
	assert.Equal(t, "10.0.0.5", sessions[0].GetTargetAddr())
	assert.Equal(t, uint32(5432), sessions[0].GetTargetPort())
	require.Equal(t, []string{id}, sessionIDsOf(testutil.Receive(t, f.lists, "the list with the session")))

	cancel()
	assert.Empty(t, testutil.Receive(t, f.lists, "the list after the stream ended"))
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

func sessionIDsOf(sessions []*leapmuxv1.TabTunnelInfo) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.GetSessionId())
	}
	return ids
}

func TestOpenTunnelSession_ReportsALostTarget(t *testing.T) {
	f := newTunnelFixture(t)
	stream, _, session := f.openSiblingSession(t)

	session.Lose()

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetEnded(), endTargetLost)
	requireStreamEnd(t, stream.Receive)
	assert.Positive(t, session.Closes(), "the handler closes the session that ended")
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

func TestOpenTunnelSession_ReportsAStop(t *testing.T) {
	f := newTunnelFixture(t)
	stream, id, session := f.openSiblingSession(t)

	require.True(t, f.store.Stop(tunnelUser, id))

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetEnded(), endStopped)
	requireStreamEnd(t, stream.Receive)
	assert.Positive(t, session.Closes())
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

// A stop of the Worker ends its lifetime first, and the channels to the
// sibling Workers close after that. The session must state that this Worker
// stops, and never that the sibling, which can still be online, was lost.
func TestOpenTunnelSession_ReportsAStoppingWorker(t *testing.T) {
	withLifetime, stopWorker := withWorkerLifetime(t)
	f := newTunnelFixture(t, withLifetime)
	stream, _, session := f.openSiblingSession(t)

	stopWorker()
	session.Lose()

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetEnded(), endWorkerStopping)
	requireStreamEnd(t, stream.Receive)
	assert.Positive(t, session.Closes(), "the handler closes the session that ended")
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

// A session to this Worker holds no channel, so a stop of the Worker ends it
// only through its handler. The socket closes later in the shutdown, and a
// session that it ends states no reason.
func TestOpenTunnelSession_EndsWhenTheWorkerStops(t *testing.T) {
	withLifetime, stopWorker := withWorkerLifetime(t)
	f := newTunnelFixture(t, withLifetime)
	stream, id, _ := f.openSession(t, "", "127.0.0.1", 8080)
	require.Equal(t, []string{id}, sessionIDsOf(testutil.Receive(t, f.lists, "the list with the session")))

	stopWorker()

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetEnded(), endWorkerStopping)
	requireStreamEnd(t, stream.Receive)
	assert.Empty(t, testutil.Receive(t, f.lists, "the list after the session ended"))
	assert.Empty(t, f.store.Sessions(tunnelUser))
}

// A session that opens after the Worker started to stop ends at once, with the
// same reason.
// A Worker that stops admits no new session: the session would open a path to
// its target and publish two lists, only to end at once.
func TestOpenTunnelSession_RefusesASessionWhileTheWorkerStops(t *testing.T) {
	for _, tc := range []struct {
		name     string
		workerID string
	}{
		{name: "this worker", workerID: ""},
		{name: "a sibling worker", workerID: tunnelSiblingID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withLifetime, stopWorker := withWorkerLifetime(t)
			f := newTunnelFixture(t, withLifetime)
			stopWorker()

			err := f.sessionError(t, tc.workerID, "127.0.0.1", 8080)

			requireConnectError(t, err, connect.CodeUnavailable, "the worker is stopping")
			assert.Empty(t, f.sibling.Opens(), "a refused session must open no path to a sibling")
			assert.Empty(t, f.store.Sessions(tunnelUser))
			assert.Empty(t, f.lists, "a refused session must publish no list")
		})
	}
}

func TestOpenTunnelSession_ClosesTheSessionWhenTheStreamEnds(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, cancel := f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)
	session := f.sibling.NextSession(t)
	require.Equal(t, []string{id}, sessionIDsOf(testutil.Receive(t, f.lists, "the list with the session")))

	cancel()

	session.AwaitClosed(t)
	assert.Empty(t, testutil.Receive(t, f.lists, "the list after the stream ended"))
}

// When a closing socket cancels the session stream before a connection stream,
// the connection stream must end with CodeCanceled and never report
// target_lost for a healthy sibling Worker.
func TestDialTunnelConn_CancelsWhenSessionStreamEnds(t *testing.T) {
	t.Parallel()
	f := newTunnelFixture(t)
	_, id, cancelSession := f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)
	session := f.sibling.NextSession(t)
	connStream, _ := f.dial(t, id)
	session.NextTarget(t)

	cancelSession()

	msg, err := connStream.Receive()
	require.Nil(t, msg, "a session closed by its own stream must not send SessionEnded")
	requireConnectError(t, err, connect.CodeCanceled, "")
}

// A dial that is in flight when the session stream closes must also cancel
// instead of reporting target_lost for a healthy sibling Worker.
func TestDialTunnelConn_CancelsWhenSessionStreamEndsDuringDial(t *testing.T) {
	t.Parallel()
	f := newTunnelFixture(t)
	dialStarted := make(chan struct{})
	f.sibling.Dial = func(ctx context.Context, s *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
		close(dialStarted)
		select {
		case <-s.Done():
			return nil, errors.New("session closed")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	_, id, cancelSession := f.openSession(t, tunnelSiblingID, "10.0.0.5", 5432)

	connStream, _ := startConn(t, f.client, openFrame(id))
	testutil.Receive(t, dialStarted, "the dial to start")
	cancelSession()

	msg, err := connStream.Receive()
	require.Nil(t, msg, "a dial interrupted by its own session stream must not send SessionEnded")
	requireConnectError(t, err, connect.CodeCanceled, "")
}

func TestDialTunnelConn_RoundTrip(t *testing.T) {
	f := newTunnelFixture(t)
	host, port := testutil.ParseAddr(testutil.StartEchoServer(t))
	_, id, _ := f.openSession(t, "", host, port)

	stream, _ := f.dial(t, id)
	for _, frame := range []string{"one ", "two ", "three"} {
		require.NoError(t, stream.Send(dataFrame([]byte(frame))))
	}
	require.NoError(t, stream.CloseSend())

	// The echo target answers each byte, and closes after the half-close
	// reached it.
	assert.Equal(t, "one two three", string(readUntilEOFMessage(t, stream)))
	requireStreamEnd(t, stream.Receive)

	dials := f.local.Dials()
	require.Len(t, dials, 1)
	assert.Equal(t, host, dials[0].Addr, "the connection dials the target of its session")
	assert.Equal(t, port, dials[0].Port)
	assert.True(t, tunnelUser.Matches(dials[0].Caller.UserID.String()), "the dial runs as the Router's user")
	assert.Equal(t, "agent-1", dials[0].Caller.SourceTabID)
}

func TestDialTunnelConn_LargeTransferKeepsItsBytes(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	const size = 8 << 20
	fromClient, fromTarget := make([]byte, size), make([]byte, size)
	_, err := rand.Read(fromClient)
	require.NoError(t, err)
	_, err = rand.Read(fromTarget)
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Add(3)
	var clientSendErr, targetWriteErr, targetReadErr error
	targetGot := sha256.New()
	go func() {
		defer wg.Done()
		for offset := 0; offset < size; offset += 32 << 10 {
			if clientSendErr = stream.Send(dataFrame(fromClient[offset : offset+32<<10])); clientSendErr != nil {
				return
			}
		}
		clientSendErr = stream.CloseSend()
	}()
	go func() {
		defer wg.Done()
		if _, targetWriteErr = target.Write(fromTarget); targetWriteErr != nil {
			return
		}
		targetWriteErr = target.CloseWrite()
	}()
	go func() {
		defer wg.Done()
		_, targetReadErr = io.Copy(targetGot, target)
	}()

	clientGot := sha256.Sum256(readUntilEOFMessage(t, stream))
	wg.Wait()
	require.NoError(t, clientSendErr)
	require.NoError(t, targetWriteErr)
	require.NoError(t, targetReadErr)
	requireStreamEnd(t, stream.Receive)

	assert.Equal(t, sha256.Sum256(fromTarget), clientGot, "the client must read exactly what the target wrote")
	assert.Equal(t, sha256.Sum256(fromClient), [sha256.Size]byte(targetGot.Sum(nil)),
		"the target must read exactly what the client wrote")
}

// The connections of one command share one HTTP/2 connection. A target that
// stops reading makes the Worker stop reading its stream, and that stream then
// holds the bytes that the client still sent. With Go's default windows, those
// bytes of 40 stalled streams exceed the receive window of the connection, and
// no other stream of the command can send. Each stream has its own share of
// the connection's window here, so the last connection still works.
func TestDialTunnelConn_StalledTargetsDoNotBlockAnotherConnection(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)

	// The stalled streams live on a context that outlives every wait of this
	// test. A stream that ends returns its share of the connection's window.
	// On the deadline of an ordinary dial, the first stalled streams would end
	// just before the wait for the writers does, and the writers would then
	// finish with Go's default windows too: the test could not fail.
	stalledCtx, cancelStalled := context.WithTimeout(context.Background(), heldStreamLimit)
	t.Cleanup(cancelStalled)

	const stalled = 40
	frame := make([]byte, 32<<10)
	streams := make([]connStream, 0, stalled)
	for range stalled {
		stream := f.dialOn(t, stalledCtx, id)
		// The target of this connection never reads. A pipe has no buffer, so
		// the Worker blocks in the Write of the first frame, and the stream
		// then holds the second one.
		session.NextTarget(t)
		streams = append(streams, stream)
	}
	writers := make(chan error, stalled)
	for _, stream := range streams {
		go func() {
			if err := stream.Send(dataFrame(frame)); err != nil {
				writers <- err
				return
			}
			writers <- stream.Send(dataFrame(frame))
		}()
	}
	for range stalled {
		require.NoError(t, testutil.Receive(t, writers, "a writer to a stalled target"))
	}

	echo, _ := f.dial(t, id)
	echoTarget := session.NextTarget(t)
	go func() { _, _ = io.Copy(echoTarget, echoTarget) }()
	payload := make([]byte, 1<<10)
	_, err := rand.Read(payload)
	require.NoError(t, err)
	require.NoError(t, echo.Send(dataFrame(payload)))
	assert.Equal(t, payload, readData(t, echo, len(payload)),
		"a connection must work while 40 targets of the same command do not read")
}

func TestDialTunnelConn_HalfCloseReachesTheTarget(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	require.NoError(t, stream.Send(dataFrame([]byte("request"))))
	require.NoError(t, stream.CloseSend())

	got, err := io.ReadAll(target)
	require.NoError(t, err, "the target must read the end of the client's bytes")
	assert.Equal(t, "request", string(got))

	// The target can still answer after the client's half-close.
	_, err = target.Write([]byte("late answer"))
	require.NoError(t, err)
	assert.Equal(t, "late answer", string(readData(t, stream, len("late answer"))))
	require.NoError(t, target.CloseWrite())
	assert.Empty(t, readUntilEOFMessage(t, stream))
	requireStreamEnd(t, stream.Receive)
}

func TestDialTunnelConn_TargetEOFKeepsTheClientSide(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	_, err := target.Write([]byte("banner"))
	require.NoError(t, err)
	require.NoError(t, target.CloseWrite())
	assert.Equal(t, "banner", string(readUntilEOFMessage(t, stream)))

	// A target that closed its write side still reads, so the stream stays
	// open for the client's bytes.
	require.NoError(t, stream.Send(dataFrame([]byte("after eof"))))
	got := make([]byte, len("after eof"))
	_, err = io.ReadFull(target, got)
	require.NoError(t, err)
	assert.Equal(t, "after eof", string(got))

	require.NoError(t, stream.CloseSend())
	requireStreamEnd(t, stream.Receive)
}

func TestDialTunnelConn_RequiresAnOpenFrameFirst(t *testing.T) {
	f := newTunnelFixture(t)
	_, _, session := f.openSiblingSession(t)

	stream, _ := startConn(t, f.client, dataFrame([]byte("data first")))
	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeInvalidArgument, "the first frame must be open")

	// A stream that the client ends with no frame is refused the same way.
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	t.Cleanup(cancel)
	empty, err := f.client.DialTunnelConn(ctx)
	require.NoError(t, err)
	require.NoError(t, empty.CloseSend())
	_, err = empty.Receive()
	requireConnectError(t, err, connect.CodeInvalidArgument, "the first frame must be open")

	// The handler dials before it answers, so a dial of a refused stream
	// would wait here already.
	assert.Zero(t, session.PendingTargets(), "a refused first frame must dial nothing")
}

func TestDialTunnelConn_RefusesASecondOpenFrame(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	require.NoError(t, stream.Send(openFrame(id)))

	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeInvalidArgument, "every frame after the first must be data")
	target.AwaitClosed(t)
	assert.Equal(t, []string{id}, sessionIDsOf(f.store.Sessions(tunnelUser)), "the session survives a refused frame")
}

func TestDialTunnelConn_RefusesAnUnknownSession(t *testing.T) {
	f := newTunnelFixture(t)
	f.openSiblingSession(t)

	requireConnectError(t, f.dialError(t, "no-such-session"), connect.CodeNotFound, "unknown tunnel session")
}

// The store finds a session by its id and by the socket that opened it. The
// token of another tab must not reach the session, also when it knows the id.
func TestDialTunnelConn_RefusesTheSessionOfAnotherSocket(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)

	otherSocket, _ := listenTestServer(t, controlipc.Options{
		TokenInfo:  controlipc.TokenInfo{UserID: tunnelUser, WorkerID: tunnelWorkerID, TabID: "term-9", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		Router:     f.router,
		TabTunnels: f.store,
	}, (*hubtransport.Endpoint).StreamClient)
	stream, _ := startConn(t, otherSocket, openFrame(id))
	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeNotFound, "unknown tunnel session")

	// The socket that opened the session still reaches it.
	f.dial(t, id)
	session.NextTarget(t)
}

func TestDialTunnelConn_KeepsTheWorkersRefusal(t *testing.T) {
	for _, refusal := range []*channelwire.RPCError{
		{Code: int32(codes.InvalidArgument), Message: "target_port must be 1-65535"},
		{Code: int32(codes.PermissionDenied), Message: "only the worker owner may use this"},
		{Code: int32(codes.Internal), Message: "dial 127.0.0.1:9: connection refused"},
	} {
		t.Run(codes.Code(refusal.Code).String(), func(t *testing.T) {
			f := newTunnelFixture(t)
			f.sibling.Dial = func(context.Context, *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
				return nil, refusal
			}
			_, id, _ := f.openSiblingSession(t)

			requireConnectError(t, f.dialError(t, id), connect.Code(refusal.Code), refusal.Message)
			assert.Equal(t, []string{id}, sessionIDsOf(f.store.Sessions(tunnelUser)), "the session survives a refused dial")
		})
	}
}

func TestDialTunnelConn_RelaysAPlainDialError(t *testing.T) {
	f := newTunnelFixture(t)
	f.sibling.Dial = func(context.Context, *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
		return nil, errors.New("the channel refused the frame")
	}
	_, id, _ := f.openSiblingSession(t)

	requireConnectError(t, f.dialError(t, id), connect.CodeInternal, "the channel refused the frame")
}

func TestDialTunnelConn_ReportsATargetReadFailure(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	target.FailRead()

	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeUnavailable, "")
	target.AwaitClosed(t)
	assert.Equal(t, []string{id}, sessionIDsOf(f.store.Sessions(tunnelUser)), "one failed connection must not end its session")
}

func TestDialTunnelConn_ReportsATargetWriteFailure(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)
	target.FailWrite(errors.New("broken pipe"))

	require.NoError(t, stream.Send(dataFrame([]byte("lost"))))

	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeUnavailable, "write to the tunnel target: broken pipe")
	target.AwaitClosed(t)
}

// A half-close that the target refuses is a failure of the write side: the
// client's last bytes may not have reached the target, so the stream must not
// end as a clean half-close does.
func TestDialTunnelConn_ReportsAFailedCloseWrite(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)
	target.FailCloseWrite(errors.New("transport endpoint is not connected"))

	require.NoError(t, stream.CloseSend())

	_, err := stream.Receive()
	requireConnectError(t, err, connect.CodeUnavailable, "write to the tunnel target: transport endpoint is not connected")
	target.AwaitClosed(t)
	assert.Zero(t, session.Closes(), "one failed connection must leave its session open")
}

// The end of a session makes Read and Write of its connections fail. The
// stream must then state the end of the session, and never a failure of the
// connection.
func TestDialTunnelConn_EndsWithItsSession(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)
	go func() {
		chunk := make([]byte, 4<<10)
		for {
			if _, err := target.Write(chunk); err != nil {
				return
			}
		}
	}()
	readData(t, stream, 16<<10)

	session.Lose()

	requireSessionEnded(t, readUntilSessionEnded(t, stream), endTargetLost)
	requireStreamEnd(t, stream.Receive)
	target.AwaitClosed(t)
}

func TestDialTunnelConn_ReportsAStopOfItsSession(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)
	go func() { _, _ = io.Copy(io.Discard, target) }()
	// The client sends without a pause, so the helper is in Receive or in
	// Write when the session ends.
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		chunk := make([]byte, 4<<10)
		for stream.Send(dataFrame(chunk)) == nil {
		}
	}()

	require.True(t, f.store.Stop(tunnelUser, id))

	requireSessionEnded(t, readUntilSessionEnded(t, stream), endStopped)
	requireStreamEnd(t, stream.Receive)
	testutil.Receive(t, sending, "the client's sender to end")
	target.AwaitClosed(t)
}

// A session to this Worker ends at a stop of the Worker only because the
// handler of the session closes it. That close must end each connection of the
// session with the reason, and not leave it open until the socket closes.
func TestDialTunnelConn_ReportsAStoppingWorker(t *testing.T) {
	withLifetime, stopWorker := withWorkerLifetime(t)
	f := newTunnelFixture(t, withLifetime)
	host, port := testutil.ParseAddr(testutil.StartEchoServer(t))
	_, id, _ := f.openSession(t, "", host, port)
	stream, _ := f.dial(t, id)
	require.NoError(t, stream.Send(dataFrame([]byte("ping"))))
	assert.Equal(t, "ping", string(readData(t, stream, len("ping"))))

	stopWorker()

	requireSessionEnded(t, readUntilSessionEnded(t, stream), endWorkerStopping)
	requireStreamEnd(t, stream.Receive)
}

// The channel to a sibling closes after the lifetime of the Worker ended, and
// a connection of the session must then state that the Worker stops.
func TestDialTunnelConn_ReportsAStoppingWorkerToASibling(t *testing.T) {
	withLifetime, stopWorker := withWorkerLifetime(t)
	f := newTunnelFixture(t, withLifetime)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	stopWorker()
	session.Lose()

	requireSessionEnded(t, readUntilSessionEnded(t, stream), endWorkerStopping)
	requireStreamEnd(t, stream.Receive)
	target.AwaitClosed(t)
}

func TestDialTunnelConn_EndsWithItsSessionAfterTargetEOF(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)

	require.NoError(t, target.CloseWrite())
	assert.Empty(t, readUntilEOFMessage(t, stream))

	// The client keeps its send side open, so the handler waits. The end of
	// the session must still reach the stream.
	session.Lose()

	requireSessionEnded(t, readUntilSessionEnded(t, stream), endTargetLost)
	requireStreamEnd(t, stream.Receive)
}

// A dial that fails because its session ended states that end in place of
// `opened`.
func TestDialTunnelConn_ReportsASessionThatEndsDuringTheDial(t *testing.T) {
	f := newTunnelFixture(t)
	dialing := make(chan struct{})
	f.sibling.Dial = func(_ context.Context, session *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
		close(dialing)
		<-session.Done()
		return nil, errors.New("the channel closed")
	}
	_, id, session := f.openSiblingSession(t)

	stream, _ := startConn(t, f.client, openFrame(id))
	testutil.Receive(t, dialing, "the dial")
	session.Lose()

	msg, err := stream.Receive()
	require.NoError(t, err)
	requireSessionEnded(t, msg.GetSessionEnded(), endTargetLost)
	requireStreamEnd(t, stream.Receive)
}

func TestDialTunnelConn_EndsWhenTheSocketCloses(t *testing.T) {
	f := newTunnelFixture(t)
	sessionStream, id, session := f.openSiblingSession(t)
	stream, _ := f.dial(t, id)
	target := session.NextTarget(t)
	go func() {
		chunk := make([]byte, 4<<10)
		for {
			if _, err := target.Write(chunk); err != nil {
				return
			}
		}
	}()
	readData(t, stream, 16<<10)
	require.Equal(t, []string{id}, sessionIDsOf(testutil.Receive(t, f.lists, "the list with the session")))

	require.NoError(t, f.server.Close())

	session.AwaitClosed(t)
	target.AwaitClosed(t)
	_, err := sessionStream.Receive()
	require.Error(t, err, "the session's stream must end")
	assert.NotErrorIs(t, err, io.EOF, "a closed socket sends no `ended` message and ends the stream with a failure")
	for {
		if _, err := stream.Receive(); err != nil {
			break
		}
	}
	f.awaitEmptyList(t)
}

// A client abandons a connection by cancelling its context and closing its
// stream, as the CLI does. The cancel alone does not reach the Worker: Go's
// HTTP/2 client does not act on a cancelled context while the request body of
// a stream is open and idle, and a bidirectional stream keeps it open.
// After the target's `eof` the handler only waits for the client. A client
// that goes away then must still close the target, which may hold its read
// side open for a request that never comes.
func TestDialTunnelConn_ClientCancelAfterTheTargetsEOFClosesTheTarget(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, cancel := f.dial(t, id)
	target := session.NextTarget(t)
	require.NoError(t, target.CloseWrite())
	assert.Empty(t, readUntilEOFMessage(t, stream))

	cancel()
	_ = stream.Close()

	target.AwaitClosed(t)
	assert.Zero(t, session.Closes(), "one cancelled connection must leave its session open")
}

func TestDialTunnelConn_ClientCancelClosesTheTarget(t *testing.T) {
	f := newTunnelFixture(t)
	_, id, session := f.openSiblingSession(t)
	stream, cancel := f.dial(t, id)
	target := session.NextTarget(t)

	cancel()
	_ = stream.Close()

	target.AwaitClosed(t)

	// One cancelled connection leaves its session usable.
	next, _ := f.dial(t, id)
	nextTarget := session.NextTarget(t)
	_, err := nextTarget.Write([]byte("still open"))
	require.NoError(t, err)
	assert.Equal(t, "still open", string(readData(t, next, len("still open"))))
	assert.Zero(t, session.Closes())
}
