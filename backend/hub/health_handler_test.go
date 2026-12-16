package hub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
)

type pingStubStore struct {
	store.Store
	err   error
	calls atomic.Int32
}

func (s *pingStubStore) Ping(context.Context) error {
	s.calls.Add(1)
	return s.err
}

func TestLivezHandler(t *testing.T) {
	t.Parallel()

	t.Run("GET returns 200 ok", func(t *testing.T) {
		t.Parallel()
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/livez", nil)
		livezHandler(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "text/plain; charset=utf-8", rr.Header().Get("Content-Type"))
		assert.Equal(t, "ok\n", rr.Body.String())
	})

	t.Run("HEAD returns 200 without body", func(t *testing.T) {
		t.Parallel()
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodHead, "/livez", nil)
		livezHandler(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Empty(t, rr.Body.String())
	})

	t.Run("POST returns 405 with Allow header", func(t *testing.T) {
		t.Parallel()
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/livez", nil)
		livezHandler(rr, req)

		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
		assert.Equal(t, "GET, HEAD", rr.Header().Get("Allow"))
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
	})
}

func TestReadyzHandler(t *testing.T) {
	t.Parallel()

	t.Run("returns 503 before ready without pinging store", func(t *testing.T) {
		t.Parallel()
		ready := make(chan struct{})
		shutdownCh := make(chan struct{})
		st := &pingStubStore{}

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(rr, req)

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "not ready\n", rr.Body.String())
		assert.Zero(t, st.calls.Load())
	})

	t.Run("returns 200 when ready and store ping succeeds", func(t *testing.T) {
		t.Parallel()
		ready := make(chan struct{})
		close(ready)
		shutdownCh := make(chan struct{})
		st := &pingStubStore{}

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "text/plain; charset=utf-8", rr.Header().Get("Content-Type"))
		assert.Equal(t, "ok\n", rr.Body.String())
		assert.Equal(t, int32(1), st.calls.Load())

		headRec := httptest.NewRecorder()
		headReq := httptest.NewRequest(http.MethodHead, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(headRec, headReq)
		assert.Equal(t, http.StatusOK, headRec.Code)
		assert.Empty(t, headRec.Body.String())
	})

	t.Run("returns 503 during shutdown without pinging store", func(t *testing.T) {
		t.Parallel()
		ready := make(chan struct{})
		close(ready)
		shutdownCh := make(chan struct{})
		close(shutdownCh)
		st := &pingStubStore{}

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(rr, req)

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "shutting down\n", rr.Body.String())
		assert.Zero(t, st.calls.Load())
	})

	t.Run("returns 503 when store ping fails without leaking raw error", func(t *testing.T) {
		t.Parallel()
		ready := make(chan struct{})
		close(ready)
		shutdownCh := make(chan struct{})
		st := &pingStubStore{err: errors.New("postgres://admin:secret-pass@db.internal:5432/leapmux connection refused")}

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(rr, req)

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "database unavailable\n", rr.Body.String())
		assert.NotContains(t, rr.Body.String(), "secret-pass")
		assert.NotContains(t, rr.Body.String(), "postgres://")
		assert.Equal(t, int32(1), st.calls.Load())
	})

	t.Run("rejects POST with 405", func(t *testing.T) {
		t.Parallel()
		ready := make(chan struct{})
		close(ready)
		shutdownCh := make(chan struct{})
		st := &pingStubStore{}

		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/readyz", nil)
		readyzHandler(ready, shutdownCh, st)(rr, req)

		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
		assert.Equal(t, "GET, HEAD", rr.Header().Get("Allow"))
		assert.Zero(t, st.calls.Load())
	})
}

func TestServerHealthEndpointsFollowServerLifecycle(t *testing.T) {
	srv := newLeasedTestServer(t)

	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.server.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	// Before Serve completes initialization: /livez is 200, /readyz is 503.
	assert.Equal(t, http.StatusOK, get("/livez").Code)
	preReady := get("/readyz")
	assert.Equal(t, http.StatusServiceUnavailable, preReady.Code)
	assert.Equal(t, "not ready\n", preReady.Body.String())

	serveCtx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- srv.Serve(serveCtx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-served)
	})

	<-srv.Ready()

	// After Serve signals readiness: both probes answer 200 OK.
	assert.Equal(t, http.StatusOK, get("/livez").Code)
	readyResp := get("/readyz")
	assert.Equal(t, http.StatusOK, readyResp.Code)
	assert.Equal(t, "ok\n", readyResp.Body.String())
}
