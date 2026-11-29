package controlipc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	// http.HTTP2Config documents a valid value as at least 64 KiB and less
	// than 4 MiB, and says that an invalid value gives the default.
	assert.GreaterOrEqual(t, config.MaxReceiveBufferPerConnection, 64<<10)
	assert.Less(t, config.MaxReceiveBufferPerConnection, 4<<20)
	assert.GreaterOrEqual(t, config.MaxReceiveBufferPerStream, tunnelConnReadSize,
		"a stream must hold one whole data frame of the CLI")
}
