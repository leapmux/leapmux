package hub

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/peer"
)

func TestBridgeListenerIsNeverMarkedLocalIPC(t *testing.T) {
	srv := startTestServer(t, &config.Config{SoloMode: true})

	require.NotNil(t, srv.bridgeListener)
	require.NotNil(t, srv.sshSupervisor, "solo hub enables sshSupervisor by default")
	require.NotNil(t, srv.sshHostSvc)

	// BaseContext on bridgeListener must NEVER attach peer.WithLocalIPC.
	bridgeBaseCtx := srv.server.BaseContext(srv.bridgeListener)
	assert.False(t, peer.IsLocalIPC(bridgeBaseCtx),
		"bridgeListener must never carry peer.WithLocalIPC")

	// Control: real local IPC listener DOES carry peer.WithLocalIPC.
	require.NotEmpty(t, srv.localLns)
	localBaseCtx := srv.server.BaseContext(srv.localLns[0])
	assert.True(t, peer.IsLocalIPC(localBaseCtx),
		"control: local IPC listener must carry peer.WithLocalIPC")

	// Dialing bridgeListener reaches the Hub's HTTP server cleanly.
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return srv.bridgeListener.Dial(ctx)
			},
		},
		Timeout: 5 * time.Second,
	}
	defer client.CloseIdleConnections()

	resp, err := client.Get("http://bridge.local/version")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestStandaloneHubDisablesSshSupervisorByDefault(t *testing.T) {
	srv := startTestServer(t, &config.Config{})
	assert.Nil(t, srv.sshSupervisor, "standalone hub disables sshSupervisor by default")
	assert.NotNil(t, srv.sshHostSvc, "SshHostService is always mounted even when SSH is disabled")
	assert.NotNil(t, srv.bridgeListener)
}
