package controlipc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tunnelflow"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// The streams of one command share one HTTP/2 connection. Without this
// configuration the HTTP2 field is nil, a connection gets the receive buffer of
// one stream, and one tunnel target that stops reading takes it all.
func TestListen_ConfiguresTheHTTP2Windows(t *testing.T) {
	srv, err := Listen(Options{
		SocketURL: locallistentest.UniqueListenURL(t, "leapmux-controlipc-test"),
		Token:     MintToken(),
		Router:    &Router{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	config := srv.httpSrv.HTTP2
	require.NotNil(t, config, "Listen must configure the HTTP/2 windows of the tab socket")
	require.Positive(t, config.MaxConcurrentStreams)
	require.Positive(t, config.MaxReceiveBufferPerStream)
	assert.Equal(t, config.MaxConcurrentStreams*config.MaxReceiveBufferPerStream, config.MaxReceiveBufferPerConnection,
		"each stream must have its own share of the connection's receive buffer")
	// RFC 9113 §6.9.2 fixes the initial stream window on a new connection to
	// 65,535 bytes; a smaller MaxReceiveBufferPerStream causes Go's HTTP/2
	// server to reset stream 1 with FLOW_CONTROL_ERROR when a client sends a
	// >buffer unary payload before reading the server's SETTINGS frame.
	const rfc9113InitialWindowSize = 65535
	assert.GreaterOrEqual(t, config.MaxReceiveBufferPerStream, rfc9113InitialWindowSize,
		"a stream receive buffer must cover RFC 9113's initial 65,535-byte window so fresh clients never hit FLOW_CONTROL_ERROR")
	assert.GreaterOrEqual(t, config.MaxReceiveBufferPerConnection, rfc9113InitialWindowSize)
	assert.GreaterOrEqual(t, config.MaxReceiveBufferPerStream, tunnelDataFrameWireSize(),
		"a stream must hold one whole data frame of either side with its envelope")
}

// goClientInitialStreams is the number of streams that Go's HTTP/2 client
// opens on a new connection before it reads the server's SETTINGS
// (initialMaxConcurrentStreams in net/http/internal/http2/transport.go).
const goClientInitialStreams = 100

func TestListen_AdmitsTheStreamsOfANewClientConnection(t *testing.T) {
	srv, err := Listen(Options{
		SocketURL: locallistentest.UniqueListenURL(t, "leapmux-controlipc-test"),
		Token:     MintToken(),
		Router:    &Router{},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	config := srv.httpSrv.HTTP2
	require.NotNil(t, config, "Listen must configure the HTTP/2 stream limit of the tab socket")
	assert.GreaterOrEqual(t, config.MaxConcurrentStreams, goClientInitialStreams,
		"Go's client opens up to 100 streams before it reads the server's SETTINGS, the server refuses each stream above its limit, and the client cannot retry a refused tunnel stream")
}

// tunnelDataFrameWireSize is the size of the largest data frame of
// DialTunnelConn on the wire: the 5-byte envelope of Connect's gRPC protocol
// and a request that holds tunnelflow.MaxChunkBytes bytes. The CLI splits its
// writes at that limit, and the Worker reads at it, so this is the largest
// frame of either side.
func tunnelDataFrameWireSize() int {
	const envelopeHeaderSize = 5
	frame := &leapmuxv1.DialTunnelConnRequest{
		Frame: &leapmuxv1.DialTunnelConnRequest_Data{Data: make([]byte, tunnelflow.MaxChunkBytes)},
	}
	return envelopeHeaderSize + proto.Size(frame)
}
