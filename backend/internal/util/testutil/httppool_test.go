package testutil_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// useFreshDefaultTransport gives one test its own http.DefaultTransport, because
// ProtectDefaultHTTPPool changes the transport for good. The caller must not run
// in parallel: the variable is process-wide.
func useFreshDefaultTransport(t *testing.T) {
	t.Helper()
	original := http.DefaultTransport
	http.DefaultTransport = original.(*http.Transport).Clone()
	t.Cleanup(func() { http.DefaultTransport = original })
}

// reusesConnectionAfterUnrelatedClose reports whether two requests of the default
// client share one connection when another test server closes between them.
func reusesConnectionAfterUnrelatedClose(t *testing.T) bool {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.RemoteAddr)
	}))
	defer server.Close()
	clientAddr := func() string {
		resp, err := http.Get(server.URL)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(body)
	}

	before := clientAddr()
	httptest.NewServer(http.NotFoundHandler()).Close()
	return clientAddr() == before
}

func TestProtectDefaultHTTPPool(t *testing.T) {
	t.Run("keeps the connections of the default client when an unrelated server closes", func(t *testing.T) {
		useFreshDefaultTransport(t)
		require.False(t, reusesConnectionAfterUnrelatedClose(t),
			"httptest no longer closes the default pool, so nothing needs ProtectDefaultHTTPPool")

		testutil.ProtectDefaultHTTPPool()

		assert.True(t, reusesConnectionAfterUnrelatedClose(t))
	})

	// Production code clones http.DefaultTransport and then sets its own dialer.
	// A clone that kept the protected pool would ignore that dialer.
	t.Run("leaves a clone of the default transport with its own dialer", func(t *testing.T) {
		useFreshDefaultTransport(t)
		testutil.ProtectDefaultHTTPPool()
		errDialed := errors.New("the clone dialed")

		clone := http.DefaultTransport.(*http.Transport).Clone()
		clone.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, errDialed }
		_, err := (&http.Client{Transport: clone}).Get("http://127.0.0.1:1/")

		assert.ErrorIs(t, err, errDialed)
	})
}
