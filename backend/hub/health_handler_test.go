package hub

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
)

type pingStubStore struct {
	store.Store
	err    error
	calls  atomic.Int32
	onPing func(context.Context) error
}

func (s *pingStubStore) Ping(ctx context.Context) error {
	s.calls.Add(1)
	if s.onPing != nil {
		return s.onPing(ctx)
	}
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

type readyzProbeOpts struct {
	ready    bool
	shutdown bool
	method   string
	store    store.Store
}

func probeReadyz(t *testing.T, opts readyzProbeOpts) *httptest.ResponseRecorder {
	t.Helper()
	ready := make(chan struct{})
	if opts.ready {
		close(ready)
	}
	shutdownCh := make(chan struct{})
	if opts.shutdown {
		close(shutdownCh)
	}
	method := opts.method
	if method == "" {
		method = http.MethodGet
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/readyz", nil)
	readyzHandler(ready, shutdownCh, opts.store)(rr, req)
	return rr
}

func TestReadyzHandler(t *testing.T) {
	t.Parallel()

	t.Run("returns 503 before ready without pinging store", func(t *testing.T) {
		t.Parallel()
		st := &pingStubStore{}
		rr := probeReadyz(t, readyzProbeOpts{store: st})

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "not ready\n", rr.Body.String())
		assert.Zero(t, st.calls.Load())
	})

	t.Run("returns 200 when ready and store ping succeeds", func(t *testing.T) {
		t.Parallel()
		st := &pingStubStore{}
		rr := probeReadyz(t, readyzProbeOpts{ready: true, store: st})

		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "text/plain; charset=utf-8", rr.Header().Get("Content-Type"))
		assert.Equal(t, "ok\n", rr.Body.String())
		assert.Equal(t, int32(1), st.calls.Load())

		headRec := probeReadyz(t, readyzProbeOpts{ready: true, method: http.MethodHead, store: st})
		assert.Equal(t, http.StatusOK, headRec.Code)
		assert.Empty(t, headRec.Body.String())
	})

	t.Run("returns 503 during shutdown without pinging store", func(t *testing.T) {
		t.Parallel()
		st := &pingStubStore{}
		rr := probeReadyz(t, readyzProbeOpts{ready: true, shutdown: true, store: st})

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "shutting down\n", rr.Body.String())
		assert.Zero(t, st.calls.Load())
	})

	t.Run("returns 503 when store ping fails without leaking raw error", func(t *testing.T) {
		t.Parallel()
		st := &pingStubStore{err: errors.New("postgres://admin:secret-pass@db.internal:5432/leapmux connection refused")}
		rr := probeReadyz(t, readyzProbeOpts{ready: true, store: st})

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "database unavailable\n", rr.Body.String())
		assert.NotContains(t, rr.Body.String(), "secret-pass")
		assert.NotContains(t, rr.Body.String(), "postgres://")
		assert.Equal(t, int32(1), st.calls.Load())
	})

	t.Run("rejects POST with 405", func(t *testing.T) {
		t.Parallel()
		st := &pingStubStore{}
		rr := probeReadyz(t, readyzProbeOpts{ready: true, method: http.MethodPost, store: st})

		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
		assert.Equal(t, "GET, HEAD", rr.Header().Get("Allow"))
		assert.Zero(t, st.calls.Load())
	})

	t.Run("returns 503 when store is nil", func(t *testing.T) {
		t.Parallel()
		rr := probeReadyz(t, readyzProbeOpts{ready: true, store: nil})

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
		assert.Equal(t, "database unavailable\n", rr.Body.String())
	})

	t.Run("returns 503 shutting down if shutdown starts while ping is in flight", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ready := make(chan struct{})
			close(ready)
			shutdownCh := make(chan struct{})
			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			st := &pingStubStore{
				onPing: func(ctx context.Context) error {
					entered <- struct{}{}
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}
			handler := readyzHandler(ready, shutdownCh, st)

			rr := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				handler(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			}()
			<-entered
			close(shutdownCh)
			<-done
			close(release)

			assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
			assert.Equal(t, "shutting down\n", rr.Body.String())
		})
	})

	t.Run("coalesces concurrent pings and isolates caller cancellation", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ready := make(chan struct{})
			close(ready)
			shutdownCh := make(chan struct{})

			entered := make(chan struct{}, 1)
			release := make(chan struct{})
			st := &pingStubStore{
				onPing: func(ctx context.Context) error {
					select {
					case entered <- struct{}{}:
					default:
					}
					select {
					case <-release:
						return ctx.Err()
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}
			handler := readyzHandler(ready, shutdownCh, st)

			// First caller cancels mid-ping; it must NOT cancel the shared DB ping
			// for concurrent followers.
			cancelCtx, cancel := context.WithCancel(context.Background())
			var wg sync.WaitGroup
			leaderCode := 0
			wg.Add(1)
			go func() {
				defer wg.Done()
				rr := httptest.NewRecorder()
				handler(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(cancelCtx))
				leaderCode = rr.Code
			}()
			<-entered

			const followers = 8
			codes := make([]int, followers)
			for i := range followers {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					rr := httptest.NewRecorder()
					handler(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
					codes[idx] = rr.Code
				}(i)
			}
			// Wait until every follower goroutine is durably blocked awaiting the
			// single in-flight ping before canceling the leader and releasing Ping.
			synctest.Wait()
			cancel()
			synctest.Wait()
			close(release)
			wg.Wait()

			assert.Equal(t, int32(1), st.calls.Load(), "concurrent /readyz probes must coalesce into one store.Ping call")
			assert.Equal(t, http.StatusServiceUnavailable, leaderCode, "canceled caller should return 503 promptly")
			for i, code := range codes {
				assert.Equalf(t, http.StatusOK, code, "follower %d must succeed despite leader cancellation", i)
			}
		})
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
