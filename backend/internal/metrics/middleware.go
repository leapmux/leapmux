package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/leapmux/leapmux/internal/rpcaccess"
)

// HTTPMiddleware returns an http.Handler that records HTTP request
// count and duration metrics.
func HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)

		duration := time.Since(start).Seconds()
		method, path := methodLabel(r.Method), pathLabel(r.URL.Path)
		status := strconv.Itoa(rw.status)

		HTTPRequestsTotal.WithLabelValues(method, path, status).Inc()
		HTTPRequestDuration.WithLabelValues(method, path).Observe(duration)
	})
}

type metricsResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *metricsResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *metricsResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *metricsResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *metricsResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// methodLabel and pathLabel map a request to label values from a fixed set.
//
// The client chooses both the method and the path, and it needs no sign-in for
// that. A label value that repeats the request would create a new series each
// time, and the registry keeps every series until the Hub stops. So anybody
// could fill the memory of the Hub.
func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	default:
		return "other"
	}
}

// pathLabel keeps the path of a declared RPC method and of a probe, and groups
// every other path, such as a file of the web app, under "/static".
func pathLabel(path string) string {
	switch path {
	case "/metrics", "/livez", "/readyz":
		return path
	}
	if rpcaccess.Declared(path) {
		return path
	}
	return "/static"
}
