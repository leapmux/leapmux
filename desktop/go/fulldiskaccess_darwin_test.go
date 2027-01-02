package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/permissions"
)

func TestLauncherPermissionsLocalOnly(t *testing.T) {
	setTestHome(t)
	app := NewApp("")
	t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
	state, err := app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{})
	require.NoError(t, err)
	require.False(t, state.Enabled)
	require.Equal(t, permissions.Files.Steps(false), state.FileSteps)
	_, err = app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{Enabled: new(true), VerifyScreen: true})
	require.Error(t, err)
	state, err = app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{Enabled: new(true)})
	require.NoError(t, err)
	require.True(t, state.Enabled)
	require.Equal(t, permissionCheckProblem, state.Problem)
	state, err = app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{Enabled: new(false)})
	require.NoError(t, err)
	require.False(t, state.Enabled)
	require.Empty(t, state.Problem)
	_, err = app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{ConnectAfterRestart: true})
	require.NoError(t, err)
	require.Equal(t, "solo", app.GetConfig().Mode)
	require.Nil(t, app.connection)
	installTestConnection(app, mustNewProxy(t, "https://original.example"), nil, "https://original.example")
	_, err = app.launcherPermissions(t.Context(), &pb.LauncherPermissionsRequest{Enabled: new(true)})
	require.ErrorContains(t, err, "already connected")
}
