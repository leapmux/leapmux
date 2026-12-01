package hub

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

func TestPipeListenerRoundTripCloseAcceptedAndNonIPC(t *testing.T) {
	t.Parallel()

	ln := newPipeListener()
	assert.Equal(t, "ssh-bridge-pipe", ln.Addr().Network())

	// Serve a WebSocket + HTTP handler over BOTH a local IPC listener and
	// pipeListener with the same BaseContext rule used by hub.Server so the
	// positive control proves local IPC receives peer.WithLocalIPC while
	// pipeListener never does.
	localLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = localLn.Close() }()

	wsAccepted := make(chan struct{})
	wsClosed := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if peer.IsLocalIPC(r.Context()) {
			_, _ = w.Write([]byte("local-ipc"))
			return
		}
		_, _ = w.Write([]byte("non-ipc"))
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

	srv := &http.Server{
		Handler: mux,
		BaseContext: func(acceptLn net.Listener) context.Context {
			if acceptLn == localLn {
				return peer.WithLocalIPC(context.Background())
			}
			return context.Background()
		},
	}
	serveDone := make(chan error, 1)
	localServeDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ln) }()
	go func() { localServeDone <- srv.Serve(localLn) }()

	// Positive control: local IPC listener IS classified as local IPC.
	localResp, err := http.Get("http://" + localLn.Addr().String() + "/ping")
	require.NoError(t, err)
	localBody, err := io.ReadAll(localResp.Body)
	require.NoError(t, err)
	_ = localResp.Body.Close()
	assert.Equal(t, "local-ipc", string(localBody))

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
	assert.Equal(t, "non-ipc", string(body), "pipeListener must never be classified as local IPC")

	wsConn, _, err := websocket.Dial(context.Background(), "ws://localhost/ws", &websocket.DialOptions{
		HTTPClient: client,
	})
	require.NoError(t, err)
	<-wsAccepted

	require.NoError(t, srv.Close())
	assert.ErrorIs(t, <-serveDone, http.ErrServerClosed)
	assert.ErrorIs(t, <-localServeDone, http.ErrServerClosed)

	// Dial after close fails immediately with net.ErrClosed.
	_, dialErr := ln.Dial(context.Background())
	assert.ErrorIs(t, dialErr, net.ErrClosed)

	// Hijacked WebSocket tears down when CloseAccepted runs.
	ln.CloseAccepted()
	<-wsClosed
	_ = wsConn.CloseNow()
}

func TestServerBridgeDialIsNonIPCAndAdvertisedNetworkURL(t *testing.T) {
	t.Parallel()

	t.Run("Solo Hub with no TCP listener returns empty AdvertisedNetworkURL and rejects unauthenticated BridgeDial", func(t *testing.T) {
		t.Parallel()

		localURL := locallistentest.UniqueListenURL(t, "solo-bridge")
		srv, stop := startTestServerIn(t, &config.Config{SoloMode: true}, t.TempDir(), localURL)
		t.Cleanup(stop)

		// Without public_url and without a TCP listener, AdvertisedNetworkURL must be "" (never "http://").
		assert.Equal(t, "", srv.AdvertisedNetworkURL())

		// Positive control: local IPC receives auto-auth in Solo mode (password unset).
		localEP, err := hubtransport.New(localURL)
		require.NoError(t, err)
		t.Cleanup(localEP.CloseIdleConnections)
		localReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			localEP.BaseURL()+leapmuxv1connect.WorkerManagementServiceListWorkersProcedure, bytes.NewReader([]byte("{}")))
		require.NoError(t, err)
		localReq.Header.Set("Content-Type", "application/json")
		localResp, err := localEP.StreamClient().Do(localReq)
		require.NoError(t, err)
		_ = localResp.Body.Close()
		assert.Equal(t, http.StatusOK, localResp.StatusCode, "local IPC must auto-authenticate in Solo mode")

		// BridgeDial must NOT set peer.IsLocalIPC, so an unauthenticated request is rejected.
		bridgeClient := &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return srv.BridgeDial(ctx)
				},
			},
		}
		bridgeReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			"http://leapmux-bridge"+leapmuxv1connect.WorkerManagementServiceListWorkersProcedure, bytes.NewReader([]byte("{}")))
		require.NoError(t, err)
		bridgeReq.Header.Set("Content-Type", "application/json")
		bridgeResp, err := bridgeClient.Do(bridgeReq)
		require.NoError(t, err)
		_ = bridgeResp.Body.Close()
		assert.Equal(t, http.StatusUnauthorized, bridgeResp.StatusCode,
			"BridgeDial must never receive peer.IsLocalIPC auto-authentication")
	})

	t.Run("AdvertisedNetworkURL returns TCP URL and prefers public_url when set", func(t *testing.T) {
		t.Parallel()

		localURL := locallistentest.UniqueListenURL(t, "tcp-adv")
		srv, stop := startTestServerIn(t, &config.Config{
			SoloMode: true,
			Listen:   []string{"127.0.0.1:0"},
		}, t.TempDir(), localURL)
		t.Cleanup(stop)

		tcpURL := srv.AdvertisedNetworkURL()
		assert.Contains(t, tcpURL, "http://127.0.0.1:")

		require.NoError(t, settings.KeyPublicURL.Set(context.Background(), srv.SettingsManager(), "https://hub.example.test"))
		assert.Equal(t, "https://hub.example.test", srv.AdvertisedNetworkURL())
	})
}
