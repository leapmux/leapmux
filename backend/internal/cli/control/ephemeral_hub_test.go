package control

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/logging"
)

func TestStartEphemeralSshHub_LifecycleBridgeDialAndLogLevelRestoration(t *testing.T) {
	t.Setenv("LEAPMUX_LOG_LEVEL", "")
	prevLevel := logging.GetLevel()
	logging.SetLevel(slog.LevelInfo)
	t.Cleanup(func() { logging.SetLevel(prevLevel) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ephem, err := StartEphemeralSshHub(ctx)
	require.NoError(t, err)
	require.NotNil(t, ephem)
	require.NotNil(t, ephem.Client)
	require.NotEmpty(t, ephem.WorkspaceID)
	require.NotEmpty(t, ephem.TmpDir)
	require.NotNil(t, ephem.BridgeDial)

	// Log level is suppressed while the ephemeral Hub is active.
	assert.Equal(t, slog.LevelError, logging.GetLevel())

	// Zero TCP listeners: URL must be local IPC only.
	if runtime.GOOS == "windows" {
		assert.True(t, strings.HasPrefix(ephem.Client.HubURL, "npipe:"), "expected npipe URL, got %q", ephem.Client.HubURL)
	} else {
		assert.True(t, strings.HasPrefix(ephem.Client.HubURL, "unix:"), "expected unix URL, got %q", ephem.Client.HubURL)
	}

	// Hub reports credential-free local IPC solo access and serves the created default workspace.
	sysInfo, err := ephem.Client.SystemService().GetSystemInfo(ctx, &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.SoloAccess_SOLO_ACCESS_CREDENTIAL_FREE, sysInfo.GetSoloAccess())

	wsList, err := ephem.Client.WorkspaceService().ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	foundWS := false
	for _, ws := range wsList.GetWorkspaces() {
		if ws.GetId() == ephem.WorkspaceID {
			foundWS = true
			break
		}
	}
	assert.True(t, foundWS, "expected default ephemeral workspace %q to exist", ephem.WorkspaceID)

	// Dialing BridgeDial reaches the ephemeral Solo Hub with peer.IsLocalIPC == false,
	// so an unauthenticated RPC is rejected instead of auto-authenticating as Solo.
	bridgeHTTP := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return ephem.BridgeDial(dialCtx)
			},
		},
	}
	defer bridgeHTTP.CloseIdleConnections()
	bridgeWSClient := leapmuxv1connect.NewWorkspaceServiceClient(
		connect.NewClient(connecthttp.NewTransport(bridgeHTTP, "http://bridge.local")),
	)
	_, bridgeErr := bridgeWSClient.ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.Error(t, bridgeErr, "unauthenticated request over BridgeDial must be refused")
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(bridgeErr), "BridgeDial must not carry peer.IsLocalIPC")

	var sockDir string
	if strings.HasPrefix(ephem.Client.HubURL, "unix:") {
		sockDir = filepath.Dir(strings.TrimPrefix(ephem.Client.HubURL, "unix:"))
	}

	// CloseWithBridge enforces strict order: Hub stops -> bridgeCleanup runs -> TmpDir removed.
	var steps []string
	require.NoError(t, ephem.CloseWithBridge(func() error {
		// Hub log level is restored and TmpDir still exists during bridgeCleanup.
		assert.Equal(t, slog.LevelInfo, logging.GetLevel())
		_, statErr := os.Stat(ephem.TmpDir)
		assert.NoError(t, statErr, "TmpDir must stay intact until bridgeCleanup finishes")
		steps = append(steps, "bridge-cleanup")
		return nil
	}))
	assert.Equal(t, []string{"bridge-cleanup"}, steps)
	assert.Equal(t, slog.LevelInfo, logging.GetLevel())
	if sockDir != "" {
		_, statErr := os.Stat(sockDir)
		assert.True(t, os.IsNotExist(statErr), "expected ephemeral Hub temp dir %q to be removed", sockDir)
	}
	// Closing again is idempotent.
	require.NoError(t, ephem.Close())
}
