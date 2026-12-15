package service_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// httptest.Server.Close closes the idle connections of http.DefaultTransport,
// which every parallel test in this package shares. net/http returns a
// connection to the idle pool BEFORE it delivers a response without a body, so
// the Close of one test can fail the request of another with "http:
// CloseIdleConnections called". The struct embeds only the RoundTripper
// interface, so Close finds no CloseIdleConnections to call. Each server still
// closes its own idle connections, so the pool keeps none to a closed server.
func TestMain(m *testing.M) {
	http.DefaultTransport = struct{ http.RoundTripper }{http.DefaultTransport}
	os.Exit(m.Run())
}

// No t.Parallel: a parallel test could evict the idle connection from the
// shared pool, and the two addresses would then differ for an unrelated reason.
func TestServerCloseKeepsTheSharedIdleConnections(t *testing.T) {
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

	assert.Equal(t, before, clientAddr(),
		"closing an unrelated server must not close a connection that another test shares")
}
