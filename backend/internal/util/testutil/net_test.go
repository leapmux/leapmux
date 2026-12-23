package testutil_test

import (
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestParseAddr(t *testing.T) {
	t.Run("splits host and port", func(t *testing.T) {
		host, port := testutil.ParseAddr("127.0.0.1:8080")
		assert.Equal(t, "127.0.0.1", host)
		assert.Equal(t, uint32(8080), port)
	})

	t.Run("keeps a bracketed IPv6 host unbracketed", func(t *testing.T) {
		host, port := testutil.ParseAddr("[::1]:4328")
		assert.Equal(t, "::1", host)
		assert.Equal(t, uint32(4328), port)
	})

	t.Run("handles an address with no host", func(t *testing.T) {
		// An empty host is a legitimate result here, not a failure -- which is
		// why the zero PORT, not the empty host, is what signals malformed
		// input in the cases below.
		host, port := testutil.ParseAddr(":9999")
		assert.Empty(t, host)
		assert.Equal(t, uint32(9999), port)
	})

	t.Run("handles the wildcard host a :0 listener actually reports", func(t *testing.T) {
		// `net.Listen("tcp", ":0")` reports its address as "[::]:54321" --
		// bracketed, never a bare leading colon, because a bound listener
		// always has a non-nil IP.
		host, port := testutil.ParseAddr("[::]:9999")
		assert.Equal(t, "::", host)
		assert.Equal(t, uint32(9999), port)
	})

	// A malformed port is deliberately swallowed by ParseAddr, so the contract
	// is "zero port, no panic" -- callers are tests that pass an address they
	// just got from a listener. The host is best-effort: it survives a port
	// failure, as the non-numeric case below shows.
	t.Run("returns zero values for input with no port", func(t *testing.T) {
		host, port := testutil.ParseAddr("localhost")
		assert.Empty(t, host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("returns a zero port for a non-numeric port", func(t *testing.T) {
		host, port := testutil.ParseAddr("localhost:http")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("returns a zero port for an empty port", func(t *testing.T) {
		// net.SplitHostPort accepts "host:" without error, so this shape
		// reaches ParseUint rather than the split's failure path. It is what
		// net.JoinHostPort produces from an unset port variable.
		host, port := testutil.ParseAddr("localhost:")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port)
	})

	// The cases a lenient scanner gets WRONG rather than merely failing on: it
	// stops at the first non-digit and reports success, so each of these would
	// come back as a plausible port that dials the wrong thing.
	t.Run("rejects a port with a trailing suffix instead of parsing its prefix", func(t *testing.T) {
		host, port := testutil.ParseAddr("localhost:80abc")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port, "a partial parse must not pass for a port")
	})

	t.Run("rejects the protocol-suffixed form a container mapped port carries", func(t *testing.T) {
		// testcontainers' network.Port stringifies as "<num>/<proto>". Reading
		// that as 5432 would hide the very mistake the store tests avoid by
		// calling port.Port().
		host, port := testutil.ParseAddr("localhost:5432/tcp")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("rejects a port above the 16-bit range", func(t *testing.T) {
		// strconv reports 65535 alongside its range error; returning that
		// instead of zero would silently rewrite the caller's port.
		host, port := testutil.ParseAddr("localhost:65536")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("accepts the largest valid port", func(t *testing.T) {
		host, port := testutil.ParseAddr("localhost:65535")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(65535), port)
	})

	t.Run("rejects a negative port", func(t *testing.T) {
		host, port := testutil.ParseAddr("localhost:-1")
		assert.Equal(t, "localhost", host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("returns zero values for the empty string", func(t *testing.T) {
		host, port := testutil.ParseAddr("")
		assert.Empty(t, host)
		assert.Equal(t, uint32(0), port)
	})

	t.Run("round-trips the address of a real listener", func(t *testing.T) {
		addr := testutil.StartEchoServer(t)
		host, port := testutil.ParseAddr(addr)
		assert.Equal(t, "127.0.0.1", host)
		assert.NotZero(t, port, "an ephemeral listener must report a bound port")

		// Dial the PARSED pair, not a re-slice of the original string: that is
		// what makes this a round-trip. A ParseAddr returning a wrong non-zero
		// port fails here instead of passing on NotZero alone.
		conn, err := net.Dial("tcp", net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10)))
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	})
}

func TestRefusedAddr(t *testing.T) {
	t.Parallel()
	conn, err := net.DialTimeout("tcp", testutil.RefusedAddr, 10*time.Second)
	if err == nil {
		_ = conn.Close()
	}
	require.Error(t, err, "nothing may listen on %s", testutil.RefusedAddr)
	var netErr net.Error
	require.ErrorAs(t, err, &netErr)
	assert.False(t, netErr.Timeout(), "the address must refuse, and not stay silent: %v", err)
}
