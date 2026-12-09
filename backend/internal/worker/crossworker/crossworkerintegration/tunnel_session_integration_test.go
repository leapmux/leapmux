package crossworkerintegration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/tofupins"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/crossworker"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/tunnel"
)

// noBearer is a delegation provider for a solo Hub, which authenticates a
// caller on its local socket as the solo user with no bearer.
type noBearer struct{}

func (noBearer) GetBearer(context.Context, userid.UserID) (string, error) { return "", nil }

func (noBearer) DropBearer(context.Context, userid.UserID, string) error { return nil }

// soloTunnelFixture is a cross-worker Client on the local socket of a solo
// instance, with the user and the Worker of that instance.
type soloTunnelFixture struct {
	client        *crossworker.Client
	user          userid.UserID
	workerID      string
	workerDataDir string
	pinPath       string
}

// startSoloTunnelFixture starts a solo Hub and Worker. The test skips in short
// mode, as the tests of backend/tunnel/channel_integration_test.go do.
func startSoloTunnelFixture(t testing.TB) soloTunnelFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}
	instance := solotest.Start(t)
	endpoint, err := hubtransport.New(instance.LocalListenURL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)
	pinPath := filepath.Join(t.TempDir(), "pins.json")
	pins, err := tofupins.Open(tofupins.Options{
		Path:     pinPath,
		FileMode: 0o600,
	})
	require.NoError(t, err)
	client := crossworker.New(context.Background(), endpoint, pins, noBearer{})
	t.Cleanup(client.Close)
	return soloTunnelFixture{client: client, user: userid.MustNew(instance.UserID), workerID: instance.WorkerID, workerDataDir: instance.WorkerDataDirectory, pinPath: pinPath}
}

// openSession opens a tunnel session to the solo Worker and closes it with the
// test.
func (f soloTunnelFixture) openSession(t *testing.T) *crossworker.TunnelSession {
	t.Helper()
	session, err := f.client.OpenTunnelSession(testutil.DeadlineContext(t), f.workerID, f.user)
	require.NoError(t, err)
	t.Cleanup(session.Close)
	return session
}

// dialEcho dials a new echo server through session.
func dialEcho(t *testing.T, session *crossworker.TunnelSession) *tunnel.Conn {
	t.Helper()
	host, port := testutil.ParseAddr(testutil.StartEchoServer(t))
	conn, err := session.Dial(testutil.DeadlineContext(t), host, port)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// requireEcho writes payload to conn and reads the same bytes back.
func requireEcho(t *testing.T, conn io.ReadWriter, payload []byte) {
	t.Helper()
	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		writeErr <- err
	}()
	got := make([]byte, len(payload))
	_, err := io.ReadFull(conn, got)
	require.NoError(t, err)
	require.NoError(t, <-writeErr)
	assert.True(t, bytes.Equal(payload, got), "the echo must return the bytes that the test wrote")
}

func TestTunnelSession_DialCarriesBytes(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	conn := dialEcho(t, fixture.openSession(t))

	payload := make([]byte, 64<<10)
	_, err := rand.Read(payload)
	require.NoError(t, err)
	requireEcho(t, conn, payload)
}

func TestTunnelSession_TwoSessionsUseTwoChannels(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	first, second := fixture.openSession(t), fixture.openSession(t)
	firstConn, secondConn := dialEcho(t, first), dialEcho(t, second)
	requireEcho(t, firstConn, []byte("first"))
	requireEcho(t, secondConn, []byte("second"))

	// Closing the first session closes its own channel only. On one shared
	// channel, the connection of the second session would end with it.
	first.Close()
	testutil.Receive(t, first.Done(), "the first session to end")
	select {
	case <-second.Done():
		require.FailNow(t, "closing the first session ended the second one")
	default:
	}
	requireEcho(t, secondConn, []byte("still open"))
}

func TestTunnelSession_CloseEndsDoneAndItsConnections(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	session := fixture.openSession(t)
	conn := dialEcho(t, session)
	requireEcho(t, conn, []byte("open"))

	session.Close()
	testutil.Receive(t, session.Done(), "the session to end")
	_, err := conn.Read(make([]byte, 1))
	require.Error(t, err, "a connection must not outlive the channel of its session")

	// A second Close does nothing.
	session.Close()
	_, err = session.Dial(testutil.DeadlineContext(t), "127.0.0.1", 1)
	assert.Error(t, err, "a closed session dials nothing")
}

func TestTunnelSession_DoneEndsWhenTheClientCloses(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	session := fixture.openSession(t)

	fixture.client.Close()
	testutil.Receive(t, session.Done(), "the session to end")
}

func TestTunnelSession_DialReportsARefusedTarget(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	session := fixture.openSession(t)
	// A port that listened a moment ago and is closed now refuses a connection.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, port := testutil.ParseAddr(ln.Addr().String())
	require.NoError(t, ln.Close())

	conn, err := session.Dial(testutil.DeadlineContext(t), host, port)
	require.Error(t, err)
	assert.Nil(t, conn)
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr, "the refusal of the Worker must keep its code")
	assert.Equal(t, int32(codes.Internal), rpcErr.Code)
	assert.True(t, strings.HasPrefix(rpcErr.Message, "dial "), "the refusal must state the dial: %q", rpcErr.Message)

	// The session survives a refused dial.
	requireEcho(t, dialEcho(t, session), []byte("next"))
}
func BenchmarkPooledSiblingChannelAcquisition(b *testing.B) {
	f := startSoloTunnelFixture(b)
	first, err := f.client.AcquireChannelForTest(b.Context(), f.workerID, f.user)
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		next, err := f.client.AcquireChannelForTest(b.Context(), f.workerID, f.user)
		require.NoError(b, err)
		require.Same(b, first, next)
	}
}

func BenchmarkColdSignedSiblingOpen(b *testing.B) {
	f := startSoloTunnelFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		channel, err := f.client.AcquireChannelForTest(b.Context(), f.workerID, f.user)
		require.NoError(b, err)
		channel.Close()
	}
}

func BenchmarkConcurrentSignedSiblingOpen(b *testing.B) {
	f := startSoloTunnelFixture(b)
	type result struct {
		channel *tunnel.Channel
		err     error
	}
	const callers = 4
	b.ReportAllocs()
	for b.Loop() {
		results := make(chan result, callers)
		for range callers {
			go func() {
				channel, err := f.client.AcquireChannelForTest(b.Context(), f.workerID, f.user)
				results <- result{channel: channel, err: err}
			}()
		}
		first := <-results
		require.NoError(b, first.err)
		for range callers - 1 {
			sibling := <-results
			require.NoError(b, sibling.err)
			require.Same(b, first.channel, sibling.channel)
		}
		first.channel.Close()
	}
}

// A browser egress dial goes through the Worker's browser egress dialer, which
// bootstrap installs: a loopback target opens with the class LOCAL, and the
// cloud metadata address is refused with the policy's message. A plain dial
// states no class.
func TestTunnelSession_DialWithBrowserEgressAppliesThePolicy(t *testing.T) {
	fixture := startSoloTunnelFixture(t)
	session := fixture.openSession(t)
	host, port := testutil.ParseAddr(testutil.StartEchoServer(t))

	conn, err := session.DialWithOptions(testutil.DeadlineContext(t), host, port, tunnel.DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{
		RequiredClass: leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL, RequiredLoopbackAddress: host,
	}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	assert.Equal(t, leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_LOCAL, conn.AddressClass())
	assert.Equal(t, host, conn.LoopbackAddress().String())
	requireEcho(t, conn, []byte("routed"))

	refused, err := session.DialWithOptions(testutil.DeadlineContext(t), "169.254.169.254", 80, tunnel.DialOptions{BrowserEgress: &leapmuxv1.BrowserTunnelEgress{}})
	require.Error(t, err)
	assert.Nil(t, refused)
	var rpcErr *channelwire.RPCError
	require.ErrorAs(t, err, &rpcErr, "the refusal of the Worker must keep its code")
	assert.Equal(t, int32(codes.PermissionDenied), rpcErr.Code)
	assert.Equal(t, "the browser may not reach 169.254.169.254 (a link-local address)", rpcErr.Message)

	plain := dialEcho(t, session)
	assert.Equal(t, leapmuxv1.TunnelAddressClass_TUNNEL_ADDRESS_CLASS_UNSPECIFIED, plain.AddressClass())
}
