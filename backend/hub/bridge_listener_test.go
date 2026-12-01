package hub

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/peer"
)

func TestPipeListenerRoundTripCloseAcceptedAndNonIPC(t *testing.T) {
	t.Parallel()

	ln := newPipeListener()
	assert.Equal(t, "ssh-bridge-pipe", ln.Addr().Network())

	// Serve a WebSocket + HTTP handler over pipeListener and verify hijacked
	// connections are closed by CloseAccepted().
	wsAccepted := make(chan struct{})
	wsClosed := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		assert.False(t, peer.IsLocalIPC(r.Context()), "pipeListener must never be classified as local IPC")
		_, _ = w.Write([]byte("pong"))
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		close(wsAccepted)
		defer close(wsClosed)
		_, _, _ = conn.Read(r.Context())
		_ = conn.CloseNow()
	})

	srv := &http.Server{Handler: mux}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ln) }()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return ln.Dial(ctx)
			},
		},
	}

	resp, err := client.Get("http://localhost/ping")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, "pong", string(body))

	wsConn, _, err := websocket.Dial(context.Background(), "ws://localhost/ws", &websocket.DialOptions{
		HTTPClient: client,
	})
	require.NoError(t, err)
	<-wsAccepted

	require.NoError(t, srv.Close())
	assert.ErrorIs(t, <-serveDone, http.ErrServerClosed)

	// Dial after close fails immediately with net.ErrClosed.
	_, dialErr := ln.Dial(context.Background())
	assert.ErrorIs(t, dialErr, net.ErrClosed)

	// Hijacked WebSocket tears down when CloseAccepted runs.
	ln.CloseAccepted()
	<-wsClosed
	_ = wsConn.CloseNow()
}
