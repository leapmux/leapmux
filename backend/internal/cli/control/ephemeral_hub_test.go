package control

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/logging"
)

func TestStartEphemeralSshHub_LifecycleAndLogLevelRestoration(t *testing.T) {
	t.Setenv("LEAPMUX_LOG_LEVEL", "")
	prevLevel := logging.GetLevel()
	logging.SetLevel(slog.LevelInfo)
	t.Cleanup(func() { logging.SetLevel(prevLevel) })

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, wsID, closeFn, err := StartEphemeralSshHub(ctx)
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NotEmpty(t, wsID)
	require.NotNil(t, closeFn)

	// Log level is suppressed while the ephemeral Hub is active.
	assert.Equal(t, slog.LevelError, logging.GetLevel())

	// Zero TCP listeners: URL must be local IPC only.
	if runtime.GOOS == "windows" {
		assert.True(t, strings.HasPrefix(client.HubURL, "npipe:"), "expected npipe URL, got %q", client.HubURL)
	} else {
		assert.True(t, strings.HasPrefix(client.HubURL, "unix:"), "expected unix URL, got %q", client.HubURL)
	}

	// Hub reports credential-free local IPC solo access with SSH enabled and serves the created default workspace.
	sysInfo, err := client.SystemService().GetSystemInfo(ctx, &leapmuxv1.GetSystemInfoRequest{})
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.SoloAccess_SOLO_ACCESS_CREDENTIAL_FREE, sysInfo.GetSoloAccess())
	assert.True(t, sysInfo.GetSshHostsEnabled())

	wsList, err := client.WorkspaceService().ListWorkspaces(ctx, &leapmuxv1.ListWorkspacesRequest{})
	require.NoError(t, err)
	foundWS := false
	for _, ws := range wsList.GetWorkspaces() {
		if ws.GetId() == wsID {
			foundWS = true
			break
		}
	}
	assert.True(t, foundWS, "expected default ephemeral workspace %q to exist", wsID)

	var sockDir string
	if strings.HasPrefix(client.HubURL, "unix:") {
		sockDir = filepath.Dir(strings.TrimPrefix(client.HubURL, "unix:"))
	}

	// Closing restores the prior log level, cleans up the temp directory, and is idempotent.
	require.NoError(t, closeFn())
	assert.Equal(t, slog.LevelInfo, logging.GetLevel())
	if sockDir != "" {
		_, statErr := os.Stat(sockDir)
		assert.True(t, os.IsNotExist(statErr), "expected ephemeral Hub temp dir %q to be removed", sockDir)
	}
	require.NoError(t, closeFn())
}
