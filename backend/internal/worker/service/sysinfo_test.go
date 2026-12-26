package service

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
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

func TestGetWorkerSystemInfoReportsSshManaged(t *testing.T) {
	t.Parallel()
	for _, managed := range []bool{false, true} {
		svc, d, w := setupTestService(t)
		svc.WorkerControl.SshManaged = managed

		dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)

		var resp leapmuxv1.GetWorkerSystemInfoResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, managed, resp.GetSshManaged())
	}
}

func TestGetBrowserAvailabilityReportsTheBrowser(t *testing.T) {
	t.Parallel()
	for _, enabled := range []bool{true, false} {
		svc, d, w := setupTestService(t)
		svc.BrowserEnabled = enabled
		svc.Browsers = newFakeBrowserManager(svc)

		dispatch(d, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, &leapmuxv1.GetBrowserAvailabilityRequest{}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.GetBrowserAvailabilityResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, enabled, resp.GetEnabled())
		assert.True(t, resp.GetAvailable())
		assert.Equal(t, "/fake/chrome", resp.GetExecutable())
		assert.Equal(t, "158.0.8127.107", resp.GetVersion())
	}
}

func TestGetBrowserAvailabilityWithoutABrowserManager(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	svc.Browsers = nil
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, &leapmuxv1.GetBrowserAvailabilityRequest{}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetBrowserAvailabilityResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.False(t, resp.GetAvailable())
	assert.NotEmpty(t, resp.GetReason())
}

// A Worker that cannot run a browser reports each field of the manager's
// probe: why no browser runs, and the command that installs one.
func TestGetBrowserAvailabilityReportsAnUnavailableBrowser(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	fake.availability = &browser.Availability{
		Reason:         "No Chromium was found on this Worker.",
		InstallCommand: "leapmux worker browser install",
	}
	svc.Browsers = fake

	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, &leapmuxv1.GetBrowserAvailabilityRequest{}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetBrowserAvailabilityResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.True(t, proto.Equal(&leapmuxv1.GetBrowserAvailabilityResponse{
		Enabled:        true,
		Reason:         "No Chromium was found on this Worker.",
		InstallCommand: "leapmux worker browser install",
	}, &resp), "got %v", &resp)
}

func TestGetBrowserAvailabilityReportsWhyTheBrowserIsDisabled(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	svc.BrowserEnabled = false
	fake := newFakeBrowserManager(svc)
	fake.availability = &browser.Availability{Available: true}
	svc.Browsers = fake

	dispatch(dispatcher, leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure, &leapmuxv1.GetBrowserAvailabilityRequest{}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	var response leapmuxv1.GetBrowserAvailabilityResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	assert.False(t, response.GetEnabled())
	assert.True(t, response.GetAvailable())
	assert.Contains(t, response.GetReason(), "--browser-enabled=false")
}

type trackedAvailabilityManager struct {
	*fakeBrowserManager
	probe func(context.Context) browser.Availability
}

func (m trackedAvailabilityManager) Availability(ctx context.Context) browser.Availability {
	return m.probe(ctx)
}

func TestGetWorkerSystemInfoSkipsTheBrowserProbe(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	calls := 0
	svc.Browsers = trackedAvailabilityManager{fakeBrowserManager: fake, probe: func(context.Context) browser.Availability {
		calls++
		return browser.Availability{Available: true}
	}}
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{})
	requireNoRejection(t, w)
	assert.Zero(t, calls)
}

func TestBrowserAvailabilityPassesOneDeadlineAndCancellationToTheProbe(t *testing.T) {
	t.Parallel()
	svc, dispatcher, fake := setupBrowserService(t)
	started := make(chan context.Context, 1)
	svc.Browsers = trackedAvailabilityManager{fakeBrowserManager: fake, probe: func(ctx context.Context) browser.Availability {
		started <- ctx
		<-ctx.Done()
		return browser.Availability{}
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writer := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchTestRequest(dispatcher, ctx, browserUserCaller(), &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerSystemServiceGetBrowserAvailabilityProcedure,
		}, writer)
	}()
	probeCtx := testutil.Receive(t, started, "availability probe")
	deadline, ok := probeCtx.Deadline()
	require.True(t, ok)
	assert.LessOrEqual(t, time.Until(deadline), browserAvailabilityTimeout)
	cancel()
	testutil.Receive(t, done, "canceled availability request")
	assert.ErrorIs(t, probeCtx.Err(), context.Canceled)
	requireRejection(t, writer, codes.Canceled)
}

func TestRenameWorkerPersistsUpdatesSysInfoAndBroadcasts(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	owner := svc.RegisteredBy()

	// Subscribe to WatchWorkerPrivateEvents before renaming.
	subCtx, cancelSub := context.WithCancel(t.Context())
	defer cancelSub()
	events := make(chan *leapmuxv1.WorkerPrivateEvent, 4)
	subDone := make(chan error, 1)
	go func() {
		subDone <- svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, PrivateSubscribeOptions{}, nil, func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
			events <- evt
			return nil
		})
	}()
	bootEvt := testutil.Receive(t, events, "BootstrapComplete private event")
	require.NotNil(t, bootEvt.GetStateUpdate().GetBootstrapComplete())

	renameWriter := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
		Name: "  GPU   Box\n",
	}, renameWriter)
	require.Empty(t, renameWriter.errors)
	require.Len(t, renameWriter.responses, 1)

	var renameResp leapmuxv1.RenameWorkerResponse
	require.NoError(t, proto.Unmarshal(renameWriter.responses[0].GetPayload(), &renameResp))
	assert.Equal(t, "GPU Box", renameResp.GetName())

	persisted, err := svc.Queries.GetWorkerDisplayName(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "GPU Box", persisted)

	infoWriter := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, infoWriter)
	require.Empty(t, infoWriter.errors)
	require.Len(t, infoWriter.responses, 1)

	var infoResp leapmuxv1.GetWorkerSystemInfoResponse
	require.NoError(t, proto.Unmarshal(infoWriter.responses[0].GetPayload(), &infoResp))
	assert.Equal(t, "GPU Box", infoResp.GetName())

	evt := testutil.Receive(t, events, "WorkerIdentity private event")
	require.NotNil(t, evt.GetStateUpdate().GetWorkerIdentity())
	assert.Equal(t, "GPU Box", evt.GetStateUpdate().GetWorkerIdentity().GetName())

	cancelSub()
	require.NoError(t, testutil.Receive(t, subDone, "private event subscription exit"))
}

func TestRenameWorkerRejectsEmptyOrControlOnlyName(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		label string
		name  string
	}{
		{"empty", ""},
		{"whitespace", "   \t\n  "},
		{"control only", "\x00\x01\u200B"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			initial := svc.DisplayName()

			dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
				Name: tc.name,
			}, w)
			requireRejection(t, w, codes.InvalidArgument)
			assert.Equal(t, initial, svc.DisplayName())
		})
	}
}

func TestRenameWorkerReturnsFailedPreconditionWithoutDB(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t)
	svc.Queries = nil

	dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
		Name: "New Box",
	}, w)
	requireRejection(t, w, codes.FailedPrecondition)
}

func TestRenameWorkerConcurrentCallsStayConsistent(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			w := newTestWriter()
			dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
				Name: fmt.Sprintf("Box %d", idx),
			}, w)
			assert.Empty(t, w.errors)
		}(i)
	}
	wg.Wait()

	persisted, err := svc.Queries.GetWorkerDisplayName(t.Context())
	require.NoError(t, err)
	assert.Equal(t, persisted, svc.DisplayName())
}

func TestRenameWorkerReturnsCanceledWhenContextCanceled(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	dispatchWithContext(d, ctx, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
		Name: "Canceled Box",
	}, w)
	requireRejection(t, w, codes.Canceled)
}

func TestUpdateWorkerAppearance(t *testing.T) {
	t.Parallel()

	t.Run("persists updates sysinfo and broadcasts with ack", func(t *testing.T) {
		t.Parallel()

		svc, d, _ := setupTestService(t)
		owner := svc.RegisteredBy()

		subCtx, cancelSub := context.WithCancel(t.Context())
		defer cancelSub()
		events := make(chan *leapmuxv1.WorkerPrivateEvent, 8)
		subDone := make(chan error, 1)
		go func() {
			subDone <- svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner, PrivateSubscribeOptions{ClientID: "client-a"}, nil, func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				events <- evt
				return nil
			})
		}()
		bootEvt := testutil.Receive(t, events, "BootstrapComplete private event")
		require.NotNil(t, bootEvt.GetStateUpdate().GetBootstrapComplete())

		updateWriter := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
			Icon:      "lucide:rocket",
			Color:     leapmuxv1.WorkerColor_WORKER_COLOR_TEAL,
			ClientId:  "client-a",
			ClientSeq: 7,
		}, updateWriter)
		require.Empty(t, updateWriter.errors)
		require.Len(t, updateWriter.responses, 1)

		var updateResp leapmuxv1.UpdateWorkerAppearanceResponse
		require.NoError(t, proto.Unmarshal(updateWriter.responses[0].GetPayload(), &updateResp))
		assert.Equal(t, "lucide:rocket", updateResp.GetIcon())
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, updateResp.GetColor())

		row, err := svc.Queries.GetWorkerSettings(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "lucide:rocket", row.Icon)
		require.NotNil(t, row.Color)
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, *row.Color)

		infoWriter := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, &leapmuxv1.GetWorkerSystemInfoRequest{}, infoWriter)
		require.Empty(t, infoWriter.errors)
		var infoResp leapmuxv1.GetWorkerSystemInfoResponse
		require.NoError(t, proto.Unmarshal(infoWriter.responses[0].GetPayload(), &infoResp))
		assert.Equal(t, "lucide:rocket", infoResp.GetIcon())
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, infoResp.GetColor())

		evt := testutil.Receive(t, events, "WorkerIdentity private event")
		assert.Equal(t, uint64(7), evt.GetAckedClientSeq())
		idState := evt.GetStateUpdate().GetWorkerIdentity()
		require.NotNil(t, idState)
		assert.Equal(t, svc.DisplayName(), idState.GetName())
		assert.Equal(t, "lucide:rocket", idState.GetIcon())
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, idState.GetColor())

		// A subsequent RenameWorker must carry the updated icon and color too.
		renameWriter := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
			Name:      "Rocket Box",
			ClientId:  "client-a",
			ClientSeq: 8,
		}, renameWriter)
		require.Empty(t, renameWriter.errors)
		evt2 := testutil.Receive(t, events, "WorkerIdentity rename event")
		assert.Equal(t, "Rocket Box", evt2.GetStateUpdate().GetWorkerIdentity().GetName())
		assert.Equal(t, "lucide:rocket", evt2.GetStateUpdate().GetWorkerIdentity().GetIcon())
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_TEAL, evt2.GetStateUpdate().GetWorkerIdentity().GetColor())

		cancelSub()
		require.NoError(t, testutil.Receive(t, subDone, "private event subscription exit"))
	})

	t.Run("accepts built-in OS icon", func(t *testing.T) {
		t.Parallel()
		_, d, w := setupTestService(t)
		dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
			Icon:  "os:macos",
			Color: leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL,
		}, w)
		require.Empty(t, w.errors)
		var resp leapmuxv1.UpdateWorkerAppearanceResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		assert.Equal(t, "os:macos", resp.GetIcon())
		assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_NEUTRAL, resp.GetColor())
	})

	t.Run("rejects invalid icon and color without mutating state", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			label string
			icon  string
			color leapmuxv1.WorkerColor
		}{
			{"empty icon", "", leapmuxv1.WorkerColor_WORKER_COLOR_RED},
			{"unprefixed icon", "rocket", leapmuxv1.WorkerColor_WORKER_COLOR_RED},
			{"unknown OS icon", "os:plan9", leapmuxv1.WorkerColor_WORKER_COLOR_RED},
			{"uppercase lucide", "lucide:Rocket", leapmuxv1.WorkerColor_WORKER_COLOR_RED},
			{"unspecified color", "lucide:rocket", leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED},
			{"out of range color", "lucide:rocket", leapmuxv1.WorkerColor(99)},
		} {
			t.Run(tc.label, func(t *testing.T) {
				t.Parallel()
				svc, d, w := setupTestService(t)
				dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
					Icon:  tc.icon,
					Color: tc.color,
				}, w)
				requireRejection(t, w, codes.InvalidArgument)
				_, icon, color := svc.Identity()
				assert.Empty(t, icon)
				assert.Equal(t, leapmuxv1.WorkerColor_WORKER_COLOR_UNSPECIFIED, color)
			})
		}
	})

	t.Run("returns failed precondition without DB", func(t *testing.T) {
		t.Parallel()
		svc, d, w := setupTestService(t)
		svc.Queries = nil
		dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
			Icon:  "os:linux",
			Color: leapmuxv1.WorkerColor_WORKER_COLOR_RED,
		}, w)
		requireRejection(t, w, codes.FailedPrecondition)
	})

	t.Run("concurrent rename and appearance updates stay consistent", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		var wg sync.WaitGroup
		colors := []leapmuxv1.WorkerColor{
			leapmuxv1.WorkerColor_WORKER_COLOR_RED,
			leapmuxv1.WorkerColor_WORKER_COLOR_BLUE,
			leapmuxv1.WorkerColor_WORKER_COLOR_GREEN,
			leapmuxv1.WorkerColor_WORKER_COLOR_ORANGE,
		}
		for i := range 8 {
			wg.Add(2)
			go func(idx int) {
				defer wg.Done()
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure, &leapmuxv1.RenameWorkerRequest{
					Name: fmt.Sprintf("Box %d", idx),
				}, w)
				assert.Empty(t, w.errors)
			}(i)
			go func(idx int) {
				defer wg.Done()
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure, &leapmuxv1.UpdateWorkerAppearanceRequest{
					Icon:  fmt.Sprintf("lucide:box-%d", idx),
					Color: colors[idx%len(colors)],
				}, w)
				assert.Empty(t, w.errors)
			}(i)
		}
		wg.Wait()

		row, err := svc.Queries.GetWorkerSettings(t.Context())
		require.NoError(t, err)
		name, icon, color := svc.Identity()
		assert.Equal(t, row.DisplayName, name)
		assert.Equal(t, row.Icon, icon)
		require.NotNil(t, row.Color)
		assert.Equal(t, *row.Color, color)
	})
}
