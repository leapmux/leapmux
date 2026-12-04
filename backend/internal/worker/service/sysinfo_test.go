package service

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/util/version"
)

// GetWorkerSystemInfo reports the worker's build in the BuildInfo message that
// the hub's system information carries, so both read through one builder.
func TestGetWorkerSystemInfoReportsTheBuild(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Equal(t, svc.Name, resp.GetName())
	require.NotNil(t, resp.GetBuild(), "the reply carries the build message")
	assert.True(t, proto.Equal(version.BuildInfoProto(), resp.GetBuild()),
		"the build is the running binary's: got %v", resp.GetBuild())
}

// GetWorkerSystemInfo reports the home directory the worker was configured
// with, which is the one every path handler sanitizes against. The browser
// learns the worker's home only from this reply: it shortens paths to `~/...`
// with it and seeds the directory dialogs from it.
func TestGetWorkerSystemInfoReportsTheConfiguredHomeDir(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	require.NotEmpty(t, svc.HomeDir, "fixture check: the test service has a home directory")
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)

	var resp leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Equal(t, svc.HomeDir, resp.GetHomeDir())
}

// GetWorkerSystemInfo reports SshHostsEnabled from service config and
// SshAvailable from PATH lookup. Not parallel because it mutates PATH.
func TestGetWorkerSystemInfoReportsSshCapabilities(t *testing.T) {
	emptyBinDir := t.TempDir()
	withSSHBinDir := t.TempDir()
	sshName := "ssh"
	sshContent := "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		sshName = "ssh.exe"
		sshContent = "dummy"
	}
	testutil.WriteExecutable(t, filepath.Join(withSSHBinDir, sshName), sshContent)

	for _, tc := range []struct {
		name           string
		sshEnabled     bool
		pathDir        string
		wantSshEnabled bool
		wantSshAvail   bool
	}{
		{
			name:           "enabled with ssh on PATH",
			sshEnabled:     true,
			pathDir:        withSSHBinDir,
			wantSshEnabled: true,
			wantSshAvail:   true,
		},
		{
			name:           "enabled without ssh on PATH",
			sshEnabled:     true,
			pathDir:        emptyBinDir,
			wantSshEnabled: true,
			wantSshAvail:   false,
		},
		{
			name:           "disabled with ssh on PATH",
			sshEnabled:     false,
			pathDir:        withSSHBinDir,
			wantSshEnabled: false,
			wantSshAvail:   true,
		},
		{
			name:           "disabled without ssh on PATH",
			sshEnabled:     false,
			pathDir:        emptyBinDir,
			wantSshEnabled: false,
			wantSshAvail:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.pathDir)
			svc, d, w := setupTestService(t)
			svc.SshEnabled = tc.sshEnabled

			dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)

			var resp leapmuxv1.GetWorkerSystemInfoResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
			assert.Equal(t, tc.wantSshEnabled, resp.GetSshHostsEnabled())
			assert.Equal(t, tc.wantSshAvail, resp.GetSshAvailable())
		})
	}
}

func TestGetWorkerSystemInfoReportsTheBrowser(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{true, false} {
		svc, d, w := setupTestService(t)
		svc.BrowserEnabled = enabled
		svc.Browsers = newFakeBrowserManager(svc)

		dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.GetWorkerSystemInfoResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, enabled, resp.GetBrowser().GetEnabled())
		assert.True(t, resp.GetBrowser().GetAvailable())
		assert.Equal(t, "/fake/chrome", resp.GetBrowser().GetExecutable())
		assert.Equal(t, "158.0.8127.107", resp.GetBrowser().GetVersion())
	}
}

func TestGetWorkerSystemInfoWithoutABrowserManager(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	svc.Browsers = nil
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.False(t, resp.GetBrowser().GetAvailable())
	assert.NotEmpty(t, resp.GetBrowser().GetReason())
}

// A Worker that cannot run a browser reports each field of the manager's
// probe: why no browser runs, and the command that installs one.
func TestGetWorkerSystemInfoReportsAnUnavailableBrowser(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	fake.availability = &browser.Availability{
		Reason:         "No Chromium was found on this Worker.",
		InstallCommand: "leapmux worker browser install",
	}
	svc.Browsers = fake

	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.True(t, proto.Equal(&leapmuxv1.BrowserAvailability{
		Enabled:        true,
		Reason:         "No Chromium was found on this Worker.",
		InstallCommand: "leapmux worker browser install",
	}, resp.GetBrowser()), "got %v", resp.GetBrowser())
}

func TestGetWorkerSystemInfoReportsWhyTheBrowserIsDisabled(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	svc.BrowserEnabled = false
	fake := newFakeBrowserManager(svc)
	fake.availability = &browser.Availability{Available: true}
	svc.Browsers = fake

	dispatch(dispatcher, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	var response leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	assert.False(t, response.GetBrowser().GetEnabled())
	assert.True(t, response.GetBrowser().GetAvailable())
	assert.Contains(t, response.GetBrowser().GetReason(), "--browser-enabled=false")
}
