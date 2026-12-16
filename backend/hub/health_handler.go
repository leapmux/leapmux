package hub

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/leapmux/leapmux/internal/hub/store"
)

const readyzPingTimeout = 2 * time.Second

// livezHandler serves the unauthenticated /livez liveness probe.
//
// It reports 200 OK while the HTTP server process is responsive, including
// before startup initialization completes and during graceful shutdown.
func livezHandler(w http.ResponseWriter, r *http.Request) {
	if !allowHealthMethod(w, r) {
		return
	}
	writeHealthResponse(w, r, http.StatusOK, "ok\n")
}

// readyzHandler serves the unauthenticated /readyz readiness probe.
//
// It reports 200 OK only after required Hub initialization closes ready,
// before shutdown closes shutdownCh, and while the backing store answers Ping.
// Concurrent probes coalesce onto a single in-flight Ping with a detached
// timeout so bursts cannot exhaust the DB pool and one canceled caller cannot
// abort the shared ping for concurrent callers.
// Raw store error strings are logged server-side and never written to the HTTP
// response body so connection strings and internal details stay private.
func readyzHandler(ready, shutdownCh <-chan struct{}, st store.Store) http.HandlerFunc {
	var pingFlight singleflight.Group
	return func(w http.ResponseWriter, r *http.Request) {
		if !allowHealthMethod(w, r) {
			return
		}
		select {
		case <-ready:
		default:
			writeHealthResponse(w, r, http.StatusServiceUnavailable, "not ready\n")
			return
		}
		select {
		case <-shutdownCh:
			writeHealthResponse(w, r, http.StatusServiceUnavailable, "shutting down\n")
			return
		default:
		}
		if st == nil {
			writeHealthResponse(w, r, http.StatusServiceUnavailable, "database unavailable\n")
			return
		}
		resCh := pingFlight.DoChan("ping", func() (any, error) {
			pingCtx, cancel := context.WithTimeout(context.Background(), readyzPingTimeout)
			defer cancel()
			return nil, st.Ping(pingCtx)
		})
		select {
		case res := <-resCh:
			if res.Err != nil {
				slog.WarnContext(r.Context(), "readiness probe database ping failed", "error", res.Err)
				writeHealthResponse(w, r, http.StatusServiceUnavailable, "database unavailable\n")
				return
			}
			writeHealthResponse(w, r, http.StatusOK, "ok\n")
		case <-shutdownCh:
			writeHealthResponse(w, r, http.StatusServiceUnavailable, "shutting down\n")
		case <-r.Context().Done():
			writeHealthResponse(w, r, http.StatusServiceUnavailable, "database unavailable\n")
		}
	}
}

func allowHealthMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	writeHealthResponse(w, r, http.StatusMethodNotAllowed, "method not allowed\n")
	return false
}

func writeHealthResponse(w http.ResponseWriter, r *http.Request, status int, body string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body))
	}
}
