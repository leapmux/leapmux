package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
	"github.com/leapmux/leapmux/internal/worker/service"
)

const ipcTunnelSibling = "worker-B"

// tabIPCClient returns the client of the tab socket that startSpawnIPC
// started, as a command inside the tab builds it.
func tabIPCClient(t *testing.T) *control.WorkerIPCClient {
	t.Helper()
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	client, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok, "inside a tab the CLI talks to the tab socket, got %T", peer)
	return client
}

// openSiblingSession opens a session to the sibling Worker through client. The
// session closes when the test ends.
func openSiblingSession(t *testing.T, client *control.WorkerIPCClient) tunnelSession {
	t.Helper()
	session, err := openIPCTunnelSession(testutil.DeadlineContext(t), context.Background(), client, ipcTunnelSibling, "10.0.0.5", 5432)
	require.NoError(t, err)
	t.Cleanup(session.Close)
	return session
}

// openTestIPCSession opens a session to the sibling Worker through the tab
// socket, and returns it with the double of that session.
func openTestIPCSession(t *testing.T, h *tabTunnels) (tunnelSession, *controlipctest.SiblingSession) {
	t.Helper()
	session := openSiblingSession(t, tabIPCClient(t))
	return session, h.sibling.NextSession(t)
}

// dialTestIPCStream dials one connection of session, and returns it with the
// target's end.
func dialTestIPCStream(t *testing.T, session tunnelSession, double *controlipctest.SiblingSession) (io.ReadWriteCloser, *controlipctest.PipeTarget) {
	t.Helper()
	conn, err := session.Dial(testutil.DeadlineContext(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn, double.NextTarget(t)
}

// readResult is the result of one Read on another goroutine.
type readResult struct {
	n   int
	err error
}

// readAsync starts one Read of conn, so that the test can act while it waits.
func readAsync(conn io.Reader) <-chan readResult {
	done := make(chan readResult, 1)
	go func() {
		n, err := conn.Read(make([]byte, 1<<10))
		done <- readResult{n: n, err: err}
	}()
	return done
}

// requireCLIFailure asserts the code of err and that its message holds text.
func requireCLIFailure(t *testing.T, err error, code cli.Code, text string) {
	t.Helper()
	require.Error(t, err)
	failure := cli.FromError(err)
	assert.Equal(t, code, failure.Code, "error: %v", err)
	assert.Contains(t, failure.Message, text)
}

// The parser of the two commands refuses an empty host and port 0, so only a
// direct call reaches the Worker with them. The Worker's refusal of a target
// must keep its code, and must not read as a Worker that is offline.
func TestOpenIPCTunnelSession_KeepsARefusedTarget(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	client := tabIPCClient(t)

	for _, target := range []struct {
		host    string
		port    uint16
		message string
	}{
		{host: "", port: 80, message: "target_addr is required"},
		{host: "127.0.0.1", port: 0, message: "target_port must be 1-65535"},
	} {
		session, err := openIPCTunnelSession(testutil.DeadlineContext(t), context.Background(), client, ipcTunnelSibling, target.host, target.port)
		require.Nil(t, session)
		var rpcErr *channelwire.RPCError
		require.ErrorAs(t, err, &rpcErr, "the refusal of %q:%d", target.host, target.port)
		assert.Equal(t, int32(codes.InvalidArgument), rpcErr.Code)
		assert.Equal(t, target.message, rpcErr.Message)
		assert.NotEqual(t, cli.CodeWorkerOffline, cli.FromError(err).Code)
	}
	assert.Empty(t, h.sibling.Opens())
}

func TestOpenIPCTunnelSession_EndsWithItsOpenContext(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	opening, released := make(chan struct{}), make(chan struct{})
	h.sibling.OnOpen = func(ctx context.Context) error {
		close(opening)
		<-ctx.Done()
		close(released)
		return ctx.Err()
	}
	openCtx, cancelOpen := context.WithCancel(context.Background())
	t.Cleanup(cancelOpen)
	// tabIPCClient calls require, which must run on the test goroutine.
	client := tabIPCClient(t)
	result := make(chan error, 1)
	go func() {
		_, err := openIPCTunnelSession(openCtx, context.Background(), client, ipcTunnelSibling, "10.0.0.5", 5432)
		result <- err
	}()
	testutil.Receive(t, opening, "the open to reach the Worker")

	cancelOpen()

	require.ErrorIs(t, testutil.Receive(t, result, "the open to return"), context.Canceled)
	testutil.Receive(t, released, "the Worker to see the end of the open")
	assert.Empty(t, h.ipc.TabTunnels.Sessions(tabTunnelUser))
}

func TestIPCTunnelStream_SplitsALargeWrite(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, target := dialTestIPCStream(t, session, double)
	payload := make([]byte, 70<<10)
	_, err := rand.Read(payload)
	require.NoError(t, err)
	received := make(chan []byte, 1)
	go func() {
		got := make([]byte, len(payload))
		_, _ = io.ReadFull(target, got)
		received <- got
	}()

	n, err := conn.Write(payload)

	require.NoError(t, err)
	assert.Equal(t, len(payload), n)
	assert.True(t, bytes.Equal(payload, testutil.Receive(t, received, "the target to read the write")),
		"the frames must carry the bytes of the write in order")
	// The Worker makes one Write for each data frame.
	assert.Equal(t, []int{32 << 10, 32 << 10, 6 << 10}, target.Conn().WriteSizes())
}

// A connection learns the end of its session on its own stream. The test never
// reads the session's Done.
func TestIPCTunnelStream_ReadReportsTheSessionEnd(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, _ := dialTestIPCStream(t, session, double)
	reading := readAsync(conn)

	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))

	result := testutil.Receive(t, reading, "the Read to return")
	requireCLIFailure(t, result.err, cli.CodeUnavailable, "stopped from the LeapMux UI")
	_, again := conn.Read(make([]byte, 1))
	assert.Equal(t, result.err, again, "a result that ends the stream is final")
}

func TestIPCTunnelStream_ReadReportsAClosedSocket(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, _ := dialTestIPCStream(t, session, double)
	reading := readAsync(conn)

	require.NoError(t, h.ipc.Server.Close())

	result := testutil.Receive(t, reading, "the Read to return")
	requireCLIFailure(t, result.err, cli.CodeUnavailable, "the control socket of this tab closed")
	testutil.Receive(t, session.Done(), "the session to end")
	requireCLIFailure(t, session.EndError(), cli.CodeUnavailable, "the control socket of this tab closed")
}

func TestIPCTunnelStream_KeepsATargetFailure(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, target := dialTestIPCStream(t, session, double)

	target.FailRead()

	_, err := conn.Read(make([]byte, 1))
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr, "a failure of the connection keeps the Worker's code")
	assert.Equal(t, int32(codes.Unavailable), rpcErr.Code)
	select {
	case <-session.Done():
		require.FailNow(t, "one failed connection ended its session")
	default:
	}
	// The session still dials.
	dialTestIPCStream(t, session, double)
}

// After the Worker ended a stream, Connect's Send reports only io.EOF. Write
// must return it as io.EOF, which bridgeStdioToConn reads as no error, so that
// the reason comes from the read side.
func TestIPCTunnelStream_WriteAfterTheEndReturnsEOF(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, _ := dialTestIPCStream(t, session, double)
	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))
	_, err := conn.Read(make([]byte, 1))
	requireCLIFailure(t, err, cli.CodeUnavailable, "stopped from the LeapMux UI")

	// The first frames can still fit the stream's send window, so write until
	// the write fails.
	frame := make([]byte, 32<<10)
	ctx := testutil.DeadlineContext(t)
	for err = nil; err == nil; {
		require.NoError(t, ctx.Err(), "Write never failed on a stream that the Worker ended")
		_, err = conn.Write(frame)
	}

	assert.ErrorIs(t, err, io.EOF)
}

func TestIPCTunnelSession_DialReportsASessionThatEndsDuringTheDial(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	dialing := make(chan struct{})
	h.sibling.Dial = func(_ context.Context, double *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
		close(dialing)
		<-double.Done()
		return nil, errors.New("the channel closed")
	}
	session, double := openTestIPCSession(t, h)
	result := make(chan error, 1)
	go func() {
		_, err := session.Dial(testutil.DeadlineContext(t))
		result <- err
	}()
	testutil.Receive(t, dialing, "the dial to reach the Worker")

	double.Lose()

	requireCLIFailure(t, testutil.Receive(t, result, "the dial to return"), cli.CodeWorkerOffline, "the tunnel session to Worker")
}

// A dial that reaches the Worker after the session left its store gets
// NotFound. The session's own stream then states why the session ended, and
// the dial reports that reason.
func TestIPCTunnelSession_DialReportsTheEndOfARemovedSession(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, _ := openTestIPCSession(t, h)
	require.True(t, h.ipc.TabTunnels.Stop(tabTunnelUser, h.awaitSession(t)))
	h.awaitNoSession(t)

	conn, err := session.Dial(testutil.DeadlineContext(t))

	require.Nil(t, conn)
	requireCLIFailure(t, err, cli.CodeUnavailable, "stopped from the LeapMux UI")
	assert.NotContains(t, err.Error(), "unknown tunnel session")
}

func TestIPCTunnelSession_DialEndsWithItsContext(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	dialing, released := make(chan struct{}), make(chan struct{})
	h.sibling.Dial = func(ctx context.Context, _ *controlipctest.SiblingSession) (service.TabTunnelConn, error) {
		close(dialing)
		<-ctx.Done()
		close(released)
		return nil, ctx.Err()
	}
	session, _ := openTestIPCSession(t, h)
	dialCtx, cancelDial := context.WithCancel(context.Background())
	t.Cleanup(cancelDial)
	result := make(chan error, 1)
	go func() {
		_, err := session.Dial(dialCtx)
		result <- err
	}()
	testutil.Receive(t, dialing, "the dial to reach the Worker")

	cancelDial()

	require.ErrorIs(t, testutil.Receive(t, result, "the dial to return"), context.Canceled)
	// The cancel alone does not reach the Worker on a bidirectional stream.
	// The stream's close does.
	testutil.Receive(t, released, "the Worker to see the end of the dial")
	select {
	case <-session.Done():
		require.FailNow(t, "a cancelled dial ended its session")
	default:
	}
}

func TestIPCTunnelStream_DrainsAFrameAcrossReads(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, target := dialTestIPCStream(t, session, double)
	payload := make([]byte, 32<<10)
	_, err := rand.Read(payload)
	require.NoError(t, err)
	go func() { _, _ = target.Write(payload) }()

	var got bytes.Buffer
	small := make([]byte, 10)
	for got.Len() < len(payload) {
		n, err := conn.Read(small)
		require.NoError(t, err)
		require.Positive(t, n)
		got.Write(small[:n])
	}

	assert.True(t, bytes.Equal(payload, got.Bytes()), "small reads must give the frame in order, with no byte lost")
}

func TestIPCTunnelStream_CloseIsIdempotent(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, double := openTestIPCSession(t, h)
	conn, target := dialTestIPCStream(t, session, double)

	require.NoError(t, conn.Close())
	require.NoError(t, conn.Close())

	_, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, net.ErrClosed)
	_, err = conn.Write([]byte("late"))
	assert.ErrorIs(t, err, net.ErrClosed)
	// The close reaches the Worker, which closes the target.
	target.AwaitClosed(t)
	select {
	case <-session.Done():
		require.FailNow(t, "closing one connection ended its session")
	default:
	}
}

// The Router's Worker id of the fixture must differ from the sibling that
// these tests target, or the Router would dial locally.
func TestIPCTunnelSiblingIsNotTheTabsWorker(t *testing.T) {
	var router controlipc.Router
	startTabTunnels(t, &recordingHub{}, func(r *controlipc.Router) { router.WorkerID = r.WorkerID })
	assert.NotEqual(t, ipcTunnelSibling, router.WorkerID)
}

// stubTabSocket is a ControlIPCService whose two tunnel methods a test writes.
// It stands in for a Worker that breaks the protocol, which the handlers of
// package controlipc never do.
type stubTabSocket struct {
	leapmuxv1connect.UnimplementedControlIPCServiceHandler
	openSession func(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceOpenTunnelSessionServerStream) error
	dialConn    func(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error
}

func (s *stubTabSocket) OpenTunnelSession(ctx context.Context, _ *leapmuxv1.OpenTunnelSessionRequest, stream leapmuxv1connect.ControlIPCServiceOpenTunnelSessionServerStream) error {
	return s.openSession(ctx, stream)
}

func (s *stubTabSocket) DialTunnelConn(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
	return s.dialConn(ctx, stream)
}

// startStubTabSocket serves stub on a new tab socket, points the environment
// of the test at it as startSpawnIPC does for the real server, and returns the
// client that a command inside the tab builds.
func startStubTabSocket(t *testing.T, stub *stubTabSocket) *control.WorkerIPCClient {
	t.Helper()
	clearRemoteEnv(t)

	connectServer := connect.NewServer()
	leapmuxv1connect.RegisterControlIPCServiceHandler(connectServer, stub)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	sockURL := hubtransporttest.NewSocketServer(t, "stub-tab", mux)

	t.Setenv("LEAPMUX_CONTROL_SOCK", sockURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", controlipc.MintToken())
	return tabIPCClient(t)
}

const stubSessionID = "stub-session"

func stubSessionOpened(sessionID string) *leapmuxv1.OpenTunnelSessionResponse {
	return &leapmuxv1.OpenTunnelSessionResponse{
		Event: &leapmuxv1.OpenTunnelSessionResponse_Opened{Opened: &leapmuxv1.TunnelSessionOpened{SessionId: sessionID}},
	}
}

// holdStubSession answers a session with `opened` and holds it until the
// client ends the stream, as the Worker does for a session that nothing ends.
func holdStubSession(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceOpenTunnelSessionServerStream) error {
	if err := stream.Send(stubSessionOpened(stubSessionID)); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestOpenIPCTunnelSession_RefusesAClientWithoutAStreamClient(t *testing.T) {
	session, err := openIPCTunnelSession(testutil.DeadlineContext(t), context.Background(),
		&control.WorkerIPCClient{SocketURL: "unix:/tmp/tab.sock"}, ipcTunnelSibling, "10.0.0.5", 5432)

	require.Nil(t, session)
	require.ErrorContains(t, err, "carries no HTTP client")
}

// A Worker that answers a session with anything but `opened` and an id gave the
// CLI no session. The CLI must refuse it, and must end the stream, so that the
// Worker does not hold a session that no command uses.
func TestOpenIPCTunnelSession_RefusesASessionThatDoesNotOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first *leapmuxv1.OpenTunnelSessionResponse
		want  string
	}{
		{name: "the stream ends with no message", want: "the Worker ended the tunnel session before it opened"},
		{name: "opened states no id", first: stubSessionOpened(""), want: "the Worker opened a tunnel session with no id"},
		{
			name: "the first message is ended",
			first: &leapmuxv1.OpenTunnelSessionResponse{Event: &leapmuxv1.OpenTunnelSessionResponse_Ended{
				Ended: &leapmuxv1.TunnelSessionEnded{Reason: leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST},
			}},
			want: "the Worker answered a tunnel session with *leapmuxv1.OpenTunnelSessionResponse_Ended before it opened the session",
		},
		{
			name:  "the first message states no event",
			first: &leapmuxv1.OpenTunnelSessionResponse{},
			want:  "the Worker answered a tunnel session with <nil> before it opened the session",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			released := make(chan struct{})
			client := startStubTabSocket(t, &stubTabSocket{
				openSession: func(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceOpenTunnelSessionServerStream) error {
					defer close(released)
					if tc.first == nil {
						return nil
					}
					if err := stream.Send(tc.first); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				},
			})

			session, err := openIPCTunnelSession(testutil.DeadlineContext(t), context.Background(), client, ipcTunnelSibling, "10.0.0.5", 5432)

			require.Nil(t, session)
			var coded *codedRPCError
			require.ErrorAs(t, err, &coded)
			assert.Equal(t, stageChannelOpenFailed, coded.Code)
			require.ErrorContains(t, coded.Cause, tc.want)
			testutil.Receive(t, released, "the Worker to see the end of the refused session")
		})
	}
}

// The Worker states why it ended a session. A reason that this CLI does not
// know, and the reason that the Worker never sends, read as a lost target.
func TestTunnelSessionEndOf(t *testing.T) {
	for _, tc := range []struct {
		reason leapmuxv1.TunnelSessionEndReason
		want   tunnelSessionEnd
	}{
		{reason: leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_STOPPED, want: tunnelEndStopped},
		{reason: leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_TARGET_LOST, want: tunnelEndTargetLost},
		{reason: leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_WORKER_STOPPING, want: tunnelEndWorkerStopping},
		{reason: leapmuxv1.TunnelSessionEndReason_TUNNEL_SESSION_END_REASON_UNSPECIFIED, want: tunnelEndTargetLost},
		{reason: leapmuxv1.TunnelSessionEndReason(99), want: tunnelEndTargetLost},
	} {
		t.Run(tc.reason.String(), func(t *testing.T) {
			assert.Equal(t, tc.want, tunnelSessionEndOf(&leapmuxv1.TunnelSessionEnded{Reason: tc.reason}))
		})
	}
}

// Only the Worker refuses a target. A Connect error that this side made, such
// as a response that does not decode, is a session that did not open.
func TestIPCTunnelOpenError_KeepsOnlyARefusalOfTheWorker(t *testing.T) {
	refused := ipcTunnelOpenError(connect.NewError(connect.CodeInvalidArgument, "target_addr is required").WithRemote())
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, refused, &rpcErr)
	assert.Equal(t, int32(connect.CodeInvalidArgument), rpcErr.Code)
	assert.Equal(t, "target_addr is required", rpcErr.Message)

	local := ipcTunnelOpenError(connect.NewError(connect.CodeInvalidArgument, "unmarshal message: bad"))
	var localRefusal *channelwire.RPCError
	assert.False(t, errors.As(local, &localRefusal), "a failure on this side is no refusal of the Worker")
	var coded *codedRPCError
	require.ErrorAs(t, local, &coded)
	assert.Equal(t, stageChannelOpenFailed, coded.Code)
}

// connect-go reports a dropped connection as a remote Unavailable whose cause
// is the transport error. The stream reports that as the closed control socket.
func TestWorkerRefusal_IgnoresALostConnection(t *testing.T) {
	lost := connect.NewError(connect.CodeUnavailable, io.ErrUnexpectedEOF.Error()).
		WithCause(io.ErrUnexpectedEOF).
		WithRemote()
	_, ok := workerRefusal(lost)
	assert.False(t, ok, "a lost connection is not a refusal of the Worker")

	sent := connect.NewError(connect.CodeUnavailable, "worker-B is offline").WithRemote()
	refusal, ok := workerRefusal(sent)
	require.True(t, ok, "a verdict the Worker sent has no local cause")
	assert.Equal(t, int32(connect.CodeUnavailable), refusal.Code)
	assert.Equal(t, "worker-B is offline", refusal.Message)

	err := ipcTunnelStreamError(context.Background(), lost, ipcTunnelSibling)
	requireCLIFailure(t, err, cli.CodeUnavailable, "the control socket of this tab closed")
}

// The first message of a connection is `opened` or `session_ended`. After any
// other one the CLI has no connection, and it must end the stream.
func TestIPCTunnelSession_DialRefusesAnUnexpectedFirstMessage(t *testing.T) {
	released := make(chan struct{})
	client := startStubTabSocket(t, &stubTabSocket{
		openSession: holdStubSession,
		dialConn: func(ctx context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
			defer close(released)
			if _, err := stream.Receive(); err != nil {
				return err
			}
			if err := stream.Send(&leapmuxv1.DialTunnelConnResponse{Event: &leapmuxv1.DialTunnelConnResponse_Data{Data: []byte("early")}}); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		},
	})
	session := openSiblingSession(t, client)

	conn, err := session.Dial(testutil.DeadlineContext(t))

	require.Nil(t, conn)
	require.ErrorContains(t, err, "before it opened the connection")
	testutil.Receive(t, released, "the Worker to see the end of the refused connection")
}

// A connection that ends with no message and no error reads as a closed
// socket, as every failure of a stream that the Worker did not explain does.
func TestIPCTunnelSession_DialReportsAStreamThatEndsBeforeItOpens(t *testing.T) {
	client := startStubTabSocket(t, &stubTabSocket{
		openSession: holdStubSession,
		dialConn: func(_ context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
			_, err := stream.Receive()
			return err
		},
	})
	session := openSiblingSession(t, client)

	conn, err := session.Dial(testutil.DeadlineContext(t))

	require.Nil(t, conn)
	requireCLIFailure(t, err, cli.CodeUnavailable, "the control socket of this tab closed")
}

// The Worker answers NotFound for a session that its handler removed, and that
// handler then ends the session's stream. The context of the Dial call limits
// the wait for that end, so a session stream that never ends cannot hold a
// dial forever.
//
// The cancel can reach the dial before or after the Worker's answer does, and
// the test cannot choose which. Both orders must give the context's error.
// TestIPCTunnelSession_EndOfRemovedSession covers the wait itself.
func TestIPCTunnelSession_DialAfterNotFoundEndsWithItsContext(t *testing.T) {
	answered := make(chan struct{})
	var answerOnce sync.Once
	client := startStubTabSocket(t, &stubTabSocket{
		openSession: holdStubSession,
		dialConn: func(_ context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
			if _, err := stream.Receive(); err != nil {
				return err
			}
			answerOnce.Do(func() { close(answered) })
			return connect.NewError(connect.CodeNotFound, "unknown tunnel session")
		},
	})
	session := openSiblingSession(t, client)
	dialCtx, cancelDial := context.WithCancel(testutil.DeadlineContext(t))
	t.Cleanup(cancelDial)
	result := make(chan error, 1)
	go func() {
		_, err := session.Dial(dialCtx)
		result <- err
	}()
	testutil.Receive(t, answered, "the Worker to answer the dial")

	cancelDial()

	require.ErrorIs(t, testutil.Receive(t, result, "the dial to return"), context.Canceled)
}

func TestIPCTunnelSession_EndOfRemovedSession(t *testing.T) {
	t.Run("returns the end of the session", func(t *testing.T) {
		session := &ipcTunnelSession{workerID: ipcTunnelSibling, done: make(chan struct{}), end: tunnelEndStopped}
		close(session.done)

		err := session.endOfRemovedSession(context.Background())

		requireCLIFailure(t, err, cli.CodeUnavailable, "stopped from the LeapMux UI")
	})

	// The session's stream has not ended, so only the context can end the wait.
	t.Run("ends with its context while the session's stream is open", func(t *testing.T) {
		session := &ipcTunnelSession{workerID: ipcTunnelSibling, done: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result := make(chan error, 1)
		go func() { result <- session.endOfRemovedSession(ctx) }()

		require.ErrorIs(t, testutil.Receive(t, result, "the wait to end"), context.Canceled)
	})
}

// The Worker always sends `eof` before it ends a connection. A stream that ends
// with no error and without it still gave every byte, so it reads as the end.
func TestIPCTunnelStream_ReadsACleanEndAsEOF(t *testing.T) {
	client := startStubTabSocket(t, &stubTabSocket{
		openSession: holdStubSession,
		dialConn: func(_ context.Context, stream leapmuxv1connect.ControlIPCServiceDialTunnelConnServerStream) error {
			if _, err := stream.Receive(); err != nil {
				return err
			}
			if err := stream.Send(&leapmuxv1.DialTunnelConnResponse{Event: &leapmuxv1.DialTunnelConnResponse_Opened{Opened: &leapmuxv1.TunnelConnOpened{}}}); err != nil {
				return err
			}
			return stream.Send(&leapmuxv1.DialTunnelConnResponse{Event: &leapmuxv1.DialTunnelConnResponse_Data{Data: []byte("last words")}})
		},
	})
	session := openSiblingSession(t, client)
	conn, err := session.Dial(testutil.DeadlineContext(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	got, err := io.ReadAll(conn)

	require.NoError(t, err)
	assert.Equal(t, "last words", string(got))
	// The end is final: a later Read gives it again.
	n, err := conn.Read(make([]byte, 16))
	assert.Zero(t, n)
	require.ErrorIs(t, err, io.EOF)
}

// A session that the command closed has no stream to dial on. The dial must
// fail as a closed connection does, and must not wait for a Worker.
func TestIPCTunnelSession_DialOnAClosedSessionFails(t *testing.T) {
	h := startTabTunnels(t, &recordingHub{})
	session, _ := openTestIPCSession(t, h)
	session.Close()

	conn, err := session.Dial(testutil.DeadlineContext(t))

	require.Nil(t, conn)
	require.ErrorIs(t, err, net.ErrClosed)
}
