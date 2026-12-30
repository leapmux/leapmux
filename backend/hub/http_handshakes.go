package hub

import (
	"net"
	"net/http"
	"sync"
)

// httpHandshakes tracks connections until net/http first reports StateActive.
// For h2c, Go marks the connection active internally before it registers it
// with HTTP/2. Shutdown can then miss the connection in its HTTP/2 snapshot
// and time out if the client never opens a stream. The StateActive
// hook runs after registration, so the Hub can safely stop tracking it there.
type httpHandshakes struct {
	mu      sync.Mutex
	pending map[net.Conn]struct{} // nil once the HTTP drain starts
}

func (h *httpHandshakes) observe(conn net.Conn, state http.ConnState) {
	switch state {
	case http.StateNew:
		h.mu.Lock()
		if h.pending == nil {
			h.mu.Unlock()
			_ = conn.Close()
			return
		}
		h.pending[conn] = struct{}{}
		h.mu.Unlock()
	case http.StateActive, http.StateClosed:
		h.mu.Lock()
		delete(h.pending, conn)
		h.mu.Unlock()
	case http.StateIdle, http.StateHijacked:
		// StateActive already removed this connection.
		return
	}
}

func (h *httpHandshakes) stop() {
	h.mu.Lock()
	pending := h.pending
	h.pending = nil
	h.mu.Unlock()
	for conn := range pending {
		_ = conn.Close()
	}
}
