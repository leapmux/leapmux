package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/controltest"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/lifecycle/lifecycletest"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/version"
)

type doctorTestHub struct {
	leapmuxv1connect.UnimplementedAuthServiceHandler
	leapmuxv1connect.UnimplementedAdminNetworkServiceHandler
	leapmuxv1connect.UnimplementedSystemServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler

	isAdmin          bool
	authErr          error
	listenResp       *leapmuxv1.GetListenStatusResponse
	listenErr        error
	listenStatusHits atomic.Int32
	buildInfo        *leapmuxv1.BuildInfo
	workers          []*leapmuxv1.Worker

	onGetCurrentUser  func(ctx context.Context)
	onGetListenStatus func(ctx context.Context)
	onGetSystemInfo   func(ctx context.Context)
	onListWorkers     func(ctx context.Context)
}

func (h *doctorTestHub) GetCurrentUser(ctx context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	if h.onGetCurrentUser != nil {
		h.onGetCurrentUser(ctx)
	}
	if h.authErr != nil {
		return nil, h.authErr
	}
	return &leapmuxv1.GetCurrentUserResponse{
		SessionReport: &leapmuxv1.SessionReport{
			User: &leapmuxv1.User{Id: "u-admin", Username: "admin", IsAdmin: h.isAdmin},
		},
	}, nil
}

func (h *doctorTestHub) GetListenStatus(ctx context.Context, _ *leapmuxv1.GetListenStatusRequest) (*leapmuxv1.GetListenStatusResponse, error) {
	h.listenStatusHits.Add(1)
	if h.onGetListenStatus != nil {
		h.onGetListenStatus(ctx)
	}
	if h.listenErr != nil {
		return nil, h.listenErr
	}
	if h.listenResp != nil {
		return h.listenResp, nil
	}
	return &leapmuxv1.GetListenStatusResponse{}, nil
}

func (h *doctorTestHub) GetSystemInfo(ctx context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	if h.onGetSystemInfo != nil {
		h.onGetSystemInfo(ctx)
	}
	b := h.buildInfo
	if b == nil {
		b = version.BuildInfoProto()
	}
	return &leapmuxv1.GetSystemInfoResponse{Build: b}, nil
}

func (h *doctorTestHub) ListWorkers(ctx context.Context, _ *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	if h.onListWorkers != nil {
		h.onListWorkers(ctx)
	}
	return &leapmuxv1.ListWorkersResponse{Workers: h.workers}, nil
}

func startDoctorHubServer(t *testing.T, h *doctorTestHub) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	cs := connect.NewServer()
	leapmuxv1connect.RegisterAuthServiceHandler(cs, h)
	leapmuxv1connect.RegisterAdminNetworkServiceHandler(cs, h)
	leapmuxv1connect.RegisterSystemServiceHandler(cs, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, h)
	connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
	srv := hubtransporttest.NewServer(t, mux)
	t.Cleanup(srv.Close)
	return srv
}

func hasDoctorCheck(t *testing.T, data map[string]any, name string) bool {
	t.Helper()
	checks, ok := data["checks"].([]any)
	require.True(t, ok, "checks must be an array")
	for _, raw := range checks {
		chk, ok := raw.(map[string]any)
		require.True(t, ok)
		if chk["name"] == name {
			return true
		}
	}
	return false
}

func doctorCheckByName(t *testing.T, data map[string]any, name string) map[string]any {
	t.Helper()
	checks, ok := data["checks"].([]any)
	require.True(t, ok, "checks must be an array")
	for _, raw := range checks {
		chk, ok := raw.(map[string]any)
		require.True(t, ok)
		if chk["name"] == name {
			return chk
		}
	}
	t.Fatalf("doctor report has no %q check: %v", name, checks)
	return nil
}

func TestDoctorDevtoolsAreInformational(t *testing.T) {
	isolateCLIEnv(t)
	hub := startDoctorHubServer(t, &doctorTestHub{})
	liveCredentialFor(t, hub.URL)
	t.Setenv("PATH", t.TempDir())
	out := runControl(t, "doctor", "--hub", hub.URL)
	data := out.Data(t)
	assert.Equal(t, true, data["healthy"])
	for _, n := range []string{"leapmux", "lmx"} {
		chk := doctorCheckByName(t, data, "devtools_"+n)
		assert.Equal(t, "info", chk["status"])
		assert.Contains(t, chk["detail"], "No command")
	}
}
func TestDoctor_AdminNetworkCallsGetListenStatusAndReportsBindErrors(t *testing.T) {
	t.Run("all listeners bound reports ok", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{
			isAdmin: true,
			listenResp: &leapmuxv1.GetListenStatusResponse{
				Bound:             []*leapmuxv1.BoundAddress{{Address: "127.0.0.1:4327"}},
				LocalIpcAddresses: []string{"unix:/tmp/hub.sock"},
			},
		}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		assert.Equal(t, true, data["healthy"])
		assert.Equal(t, int32(1), h.listenStatusHits.Load(), "doctor must call AdminNetworkService.GetListenStatus")
		chk := doctorCheckByName(t, data, "admin-network")
		assert.Equal(t, "ok", chk["status"])
		assert.Contains(t, chk["detail"], "127.0.0.1:4327")
		assert.Contains(t, chk["detail"], "unix:/tmp/hub.sock")
	})

	t.Run("partial listener bind error reports warn", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{
			isAdmin: true,
			listenResp: &leapmuxv1.GetListenStatusResponse{
				Bound: []*leapmuxv1.BoundAddress{
					{Address: "127.0.0.1:4327"},
					{Address: "100.64.0.1:4327", Error: "address already in use"},
				},
			},
		}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "admin-network")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "100.64.0.1:4327")
		assert.Contains(t, chk["detail"], "address already in use")
	})

	t.Run("all listeners failed reports fail and unhealthy exit", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{
			isAdmin: true,
			listenResp: &leapmuxv1.GetListenStatusResponse{
				Bound: []*leapmuxv1.BoundAddress{
					{Address: "127.0.0.1:4327", Error: "permission denied"},
				},
			},
		}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		out := runControl(t, "doctor", "--hub", srv.URL)
		require.Equal(t, cli.ExitFailure, out.Code)
		data := out.envelope(t).Data
		assert.Equal(t, false, data["healthy"])
		chk := doctorCheckByName(t, data, "admin-network")
		assert.Equal(t, "fail", chk["status"])
		assert.Contains(t, chk["detail"], "127.0.0.1:4327")
		assert.Contains(t, chk["detail"], "permission denied")
	})

	t.Run("non-admin skips GetListenStatus and omits admin-network", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{isAdmin: false}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		assert.Equal(t, true, data["healthy"])
		assert.Zero(t, h.listenStatusHits.Load(), "non-admin doctor must not call GetListenStatus")
		assert.False(t, hasDoctorCheck(t, data, "admin-network"))
	})

	t.Run("admin permission denied on GetListenStatus omits admin-network and stays healthy", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{
			isAdmin:   true,
			listenErr: connect.NewError(connect.CodePermissionDenied, "missing admin:read"),
		}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		assert.Equal(t, true, data["healthy"])
		assert.Equal(t, int32(1), h.listenStatusHits.Load())
		assert.False(t, hasDoctorCheck(t, data, "admin-network"))
	})
}

func TestDoctor_OnlineWorkerZeroMetricsEmittedInJSONAndText(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	hub := &recordingHub{
		systemBuild: version.BuildInfoProto(),
		workers: []*leapmuxv1.Worker{
			{Id: "worker-A", Online: true},
			{Id: "worker-off", Online: false},
		},
	}
	worker := &phase2bWorkerDispatcher{
		workerName: "emptybox",
		providers:  nil,
		shells:     nil,
	}
	startSpawnIPC(t, hub, worker)

	data := runControl(t, "doctor").Data(t)
	assert.Equal(t, true, data["healthy"])
	workers, ok := data["workers"].([]any)
	require.True(t, ok)
	require.Len(t, workers, 2)

	online := workers[0].(map[string]any)
	assert.Equal(t, "emptybox", online["name"])
	assert.Contains(t, online, "ping_ms", "online worker must emit ping_ms even when 0")
	assert.Contains(t, online, "providers", "online worker must emit providers even when 0")
	assert.Contains(t, online, "shells", "online worker must emit shells even when 0")
	assert.EqualValues(t, 0, online["providers"])
	assert.EqualValues(t, 0, online["shells"])

	offline := workers[1].(map[string]any)
	assert.NotContains(t, offline, "ping_ms", "offline worker must omit ping_ms")
	assert.NotContains(t, offline, "providers", "offline worker must omit providers")
	assert.NotContains(t, offline, "shells", "offline worker must omit shells")

	textOut := runControlText(t, "doctor")
	require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
	assert.Contains(t, textOut.Stdout, "providers=0")
	assert.Contains(t, textOut.Stdout, "shells=0")
	assert.Contains(t, textOut.Stdout, "offline")
}

type doctorWorkerDispatcher struct {
	workerName   string
	build        *leapmuxv1.BuildInfo
	sysInfoErr   string
	providersErr string
	shellsErr    string
}

func (d *doctorWorkerDispatcher) DispatchWith(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	switch {
	case strings.HasSuffix(req.GetMethod(), "/Ping"):
		writeProtoResponse(rw, &leapmuxv1.PingResponse{})
	case strings.HasSuffix(req.GetMethod(), "/GetWorkerSystemInfo"):
		if d.sysInfoErr != "" {
			_ = rw.SendError(13, d.sysInfoErr)
			return
		}
		b := d.build
		if b == nil {
			b = version.BuildInfoProto()
		}
		writeProtoResponse(rw, &leapmuxv1.GetWorkerSystemInfoResponse{
			Name:  d.workerName,
			Build: b,
		})
	case strings.HasSuffix(req.GetMethod(), "/ListAvailableProviders"):
		if d.providersErr != "" {
			_ = rw.SendError(13, d.providersErr)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListAvailableProvidersResponse{})
	case strings.HasSuffix(req.GetMethod(), "/ListAvailableShells"):
		if d.shellsErr != "" {
			_ = rw.SendError(13, d.shellsErr)
			return
		}
		writeProtoResponse(rw, &leapmuxv1.ListAvailableShellsResponse{})
	default:
		_ = rw.SendError(12, "unimplemented: "+req.GetMethod())
	}
}

func TestDoctor_OnlineWorkerProbeErrorPaths(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Run("provider and shell errors keep worker ok and omit optional metrics", func(t *testing.T) {
		hub := &recordingHub{
			systemBuild: version.BuildInfoProto(),
			workers: []*leapmuxv1.Worker{
				{Id: "worker-A", Online: true},
			},
		}
		worker := &doctorWorkerDispatcher{
			workerName:   "partialbox",
			providersErr: "provider scan failed",
			shellsErr:    "shell scan failed",
		}
		startSpawnIPC(t, hub, worker)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		workers, ok := data["workers"].([]any)
		require.True(t, ok)
		require.Len(t, workers, 1)

		wk := workers[0].(map[string]any)
		assert.Equal(t, "ok", wk["status"])
		assert.Equal(t, "partialbox", wk["name"])
		assert.Contains(t, wk, "ping_ms")
		assert.NotContains(t, wk, "providers")
		assert.NotContains(t, wk, "shells")

		textOut := runControlText(t, "doctor")
		require.Equal(t, cli.ExitOK, textOut.Code, textOut.Stderr)
		assert.Contains(t, textOut.Stdout, "partialbox")
		assert.Contains(t, textOut.Stdout, "ping=")
		assert.NotContains(t, textOut.Stdout, "providers=")
		assert.NotContains(t, textOut.Stdout, "shells=")
	})

	t.Run("system info failure after ping fails worker and doctor exit", func(t *testing.T) {
		hub := &recordingHub{
			systemBuild: version.BuildInfoProto(),
			workers: []*leapmuxv1.Worker{
				{Id: "worker-A", Online: true},
			},
		}
		worker := &doctorWorkerDispatcher{
			workerName: "brokenbox",
			sysInfoErr: "sysinfo broken",
		}
		startSpawnIPC(t, hub, worker)

		out := runControl(t, "doctor")
		require.Equal(t, cli.ExitFailure, out.Code)
		data := out.envelope(t).Data
		assert.Equal(t, false, data["healthy"])

		workersChk := doctorCheckByName(t, data, "workers")
		assert.Equal(t, "fail", workersChk["status"])

		workers, ok := data["workers"].([]any)
		require.True(t, ok)
		require.Len(t, workers, 1)

		wk := workers[0].(map[string]any)
		assert.Equal(t, "fail", wk["status"])
		assert.Contains(t, wk["error"], "system info failed")
		assert.Contains(t, wk["error"], "sysinfo broken")
	})
}

func TestDoctor_LocalSocketAuthHintsIncludeDeviceCode(t *testing.T) {
	t.Run("refused local socket hints --device-code", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{
			authErr: connect.NewError(connect.CodeUnauthenticated, "rejected"),
		}
		mux := http.NewServeMux()
		cs := connect.NewServer()
		leapmuxv1connect.RegisterAuthServiceHandler(cs, h)
		leapmuxv1connect.RegisterSystemServiceHandler(cs, h)
		leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, h)
		connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
		sockURL := hubtransporttest.NewSocketServer(t, "doc-refused", mux)

		out := runControl(t, "doctor", "--hub", sockURL)
		require.Equal(t, cli.ExitFailure, out.Code)
		data := out.envelope(t).Data
		chk := doctorCheckByName(t, data, "auth")
		assert.Equal(t, "fail", chk["status"])
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+sockURL+" --device-code")
	})

	t.Run("expiring refresh token on local socket hints --device-code", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{isAdmin: false}
		mux := http.NewServeMux()
		cs := connect.NewServer()
		leapmuxv1connect.RegisterAuthServiceHandler(cs, h)
		leapmuxv1connect.RegisterSystemServiceHandler(cs, h)
		leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, h)
		connecthttp.Mount(mux, cs, connecthttp.WithReadMaxBytes(0))
		sockURL := hubtransporttest.NewSocketServer(t, "doc-expiring", mux)

		require.NoError(t, control.SaveCredentials(sockURL, control.CredentialFile{
			HubURL:           sockURL,
			AccessToken:      "lmx_a_local",
			RefreshToken:     "lmx_r_local",
			Username:         "alice",
			UserID:           "u-1",
			ExpiresAt:        time.Now().Add(time.Hour),
			RefreshExpiresAt: time.Now().Add(time.Hour),
		}))

		data := runControl(t, "doctor", "--hub", sockURL).Data(t)
		chk := doctorCheckByName(t, data, "auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+sockURL+" --device-code")
	})
}

func TestDoctor_PostAuthChecksGetFreshDeadlinesAndRunConcurrently(t *testing.T) {
	isolateCLIEnv(t)

	var (
		mu              sync.Mutex
		authDeadline    time.Time
		netDeadline     time.Time
		sysDeadline     time.Time
		workersDeadline time.Time
	)
	netArrived := make(chan struct{})
	sysArrived := make(chan struct{})
	workersArrived := make(chan struct{})

	h := &doctorTestHub{
		isAdmin: true,
		listenResp: &leapmuxv1.GetListenStatusResponse{
			Bound: []*leapmuxv1.BoundAddress{{Address: "127.0.0.1:4327"}},
		},
		onGetCurrentUser: func(ctx context.Context) {
			if d, ok := ctx.Deadline(); ok {
				mu.Lock()
				authDeadline = d
				mu.Unlock()
			}
			// Advance past Connect-Timeout-Ms (1ms) truncation and Windows's
			// ~15.6ms clock tick so fresh post-auth deadlines are strictly
			// later than authDeadline; a shared deadline would not advance.
			timer := time.NewTimer(25 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
			}
		},
		onGetListenStatus: func(ctx context.Context) {
			if d, ok := ctx.Deadline(); ok {
				mu.Lock()
				netDeadline = d
				mu.Unlock()
			}
			close(netArrived)
			select {
			case <-sysArrived:
			case <-ctx.Done():
			}
			select {
			case <-workersArrived:
			case <-ctx.Done():
			}
		},
		onGetSystemInfo: func(ctx context.Context) {
			if d, ok := ctx.Deadline(); ok {
				mu.Lock()
				sysDeadline = d
				mu.Unlock()
			}
			close(sysArrived)
			select {
			case <-netArrived:
			case <-ctx.Done():
			}
			select {
			case <-workersArrived:
			case <-ctx.Done():
			}
		},
		onListWorkers: func(ctx context.Context) {
			if d, ok := ctx.Deadline(); ok {
				mu.Lock()
				workersDeadline = d
				mu.Unlock()
			}
			close(workersArrived)
			select {
			case <-netArrived:
			case <-ctx.Done():
			}
			select {
			case <-sysArrived:
			case <-ctx.Done():
			}
		},
	}
	srv := startDoctorHubServer(t, h)
	liveCredentialFor(t, srv.URL)

	data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
	assert.Equal(t, true, data["healthy"])

	// Verify deterministic check ordering in report.Checks.
	checks := data["checks"].([]any)
	names := make([]string, 0, len(checks))
	for _, raw := range checks {
		names = append(names, raw.(map[string]any)["name"].(string))
	}
	assert.Equal(t, []string{"devtools_leapmux", "devtools_lmx", "local-daemons", "openssh", "connection", "auth", "admin-network", "hub", "worker-pins", "workers"}, names)
	assert.Equal(t, "0 pinned Workers", doctorCheckByName(t, data, "worker-pins")["detail"])

	mu.Lock()
	defer mu.Unlock()
	require.False(t, authDeadline.IsZero(), "auth check must carry a deadline")
	require.False(t, netDeadline.IsZero(), "admin-network check must carry a deadline")
	require.False(t, sysDeadline.IsZero(), "hub check must carry a deadline")
	require.False(t, workersDeadline.IsZero(), "workers check must carry a deadline")
	assert.True(t, netDeadline.After(authDeadline), "admin-network must derive a fresh deadline after auth (%v vs %v)", netDeadline, authDeadline)
	assert.True(t, sysDeadline.After(authDeadline), "hub version must derive a fresh deadline after auth (%v vs %v)", sysDeadline, authDeadline)
	assert.True(t, workersDeadline.After(authDeadline), "workers must derive a fresh deadline after auth (%v vs %v)", workersDeadline, authDeadline)
	assert.Contains(t, doctorCheckByName(t, data, "admin-network")["detail"].(string), "127.0.0.1:4327")
}

func TestDoctor_InsideTabReportsDirectHubAuth(t *testing.T) {
	t.Run("no direct hub configured reports info and stays healthy", func(t *testing.T) {
		isolateCLIEnv(t)
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "info", chk["status"])
		assert.Contains(t, chk["detail"], "no direct Hub configured")
	})

	t.Run("stored credential for configured default hub reports ok", func(t *testing.T) {
		isolateCLIEnv(t)
		const hubURL = "https://hub.example.test"
		require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
			HubURL:      hubURL,
			AccessToken: "tok",
			UserID:      "u-1",
			Username:    "alice",
			ExpiresAt:   time.Now().Add(time.Hour),
		}))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "ok", chk["status"])
		assert.Contains(t, chk["detail"], hubURL)
		assert.Contains(t, chk["detail"], "alice")
	})

	t.Run("LEAPMUX_HUB without stored credential warns and explains socket precedence without failing doctor", func(t *testing.T) {
		isolateCLIEnv(t)
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)
		t.Setenv("LEAPMUX_HUB", "https://unauthed.example.test")

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		conn := doctorCheckByName(t, data, "connection")
		assert.Contains(t, conn["detail"], "$LEAPMUX_HUB=https://unauthed.example.test")
		assert.Contains(t, conn["detail"], "$LEAPMUX_CONTROL_SOCK")
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "no stored credential")
		assert.Contains(t, chk["detail"], "$LEAPMUX_CONTROL_SOCK takes precedence")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub https://unauthed.example.test")
	})

	t.Run("multiple stored credentials with no default hub warns and suggests auth use", func(t *testing.T) {
		isolateCLIEnv(t)
		for _, hubURL := range []string{"https://hub-a.example.test", "https://hub-b.example.test"} {
			require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
				HubURL:      hubURL,
				AccessToken: "tok",
				UserID:      "u-1",
				Username:    "alice",
				ExpiresAt:   time.Now().Add(time.Hour),
			}))
		}
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "2 stored credentials")
		assert.Contains(t, chk["fix"], "leapmux auth use <hub>")
	})

	t.Run("expired refresh token warns with login fix", func(t *testing.T) {
		isolateCLIEnv(t)
		const hubURL = "https://expired-refresh.example.test"
		require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
			HubURL:           hubURL,
			AccessToken:      "tok",
			RefreshToken:     "ref",
			UserID:           "u-1",
			Username:         "alice",
			ExpiresAt:        time.Now().Add(-2 * time.Hour),
			RefreshExpiresAt: time.Now().Add(-time.Hour),
		}))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "refresh token expired")
		assert.Contains(t, chk["detail"], "alice")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+hubURL)
	})

	t.Run("expired access token with valid refresh token reports ok and notes refresh", func(t *testing.T) {
		isolateCLIEnv(t)
		const hubURL = "https://expired-access.example.test"
		require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
			HubURL:           hubURL,
			AccessToken:      "tok",
			RefreshToken:     "ref",
			UserID:           "u-1",
			Username:         "alice",
			ExpiresAt:        time.Now().Add(-time.Hour),
			RefreshExpiresAt: time.Now().Add(24 * time.Hour),
		}))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "ok", chk["status"])
		assert.Contains(t, chk["detail"], "access token expired; will refresh")
		assert.Empty(t, chk["fix"])
	})

	t.Run("expired access token without refresh token warns with login fix", func(t *testing.T) {
		isolateCLIEnv(t)
		const hubURL = "https://expired-no-refresh.example.test"
		require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
			HubURL:      hubURL,
			AccessToken: "tok",
			UserID:      "u-1",
			Username:    "alice",
			ExpiresAt:   time.Now().Add(-time.Hour),
		}))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "access token expired")
		assert.NotContains(t, chk["detail"], "will refresh")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+hubURL)
	})

	t.Run("local IPC Hub without stored credentials reports ok", func(t *testing.T) {
		isolateCLIEnv(t)
		const localHub = "unix:/tmp/leapmux-local-hub.sock"
		require.NoError(t, control.SetDefaultHub(localHub))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "ok", chk["status"])
		assert.Contains(t, chk["detail"], "no stored credential required")
		assert.Empty(t, chk["fix"])
	})

	t.Run("corrupt credential file warns with login fix", func(t *testing.T) {
		isolateCLIEnv(t)
		const hubURL = "https://corrupt.example.test"
		require.NoError(t, control.SetDefaultHub(hubURL))
		credPath, err := control.CredentialsPath(hubURL)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(credPath), 0o700))
		require.NoError(t, os.WriteFile(credPath, []byte("{corrupt-json"), 0o600))
		hub := &recordingHub{systemBuild: version.BuildInfoProto()}
		startSpawnIPC(t, hub, nil)

		data := runControl(t, "doctor").Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "direct_hub_auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "stored credential unreadable")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+hubURL)
	})
}

func TestDoctor_DirectAuthUsesCredentialExpiryState(t *testing.T) {
	t.Run("expired access token without refresh token warns without claiming will refresh", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{isAdmin: false}
		srv := startDoctorHubServer(t, h)
		require.NoError(t, control.SaveCredentials(srv.URL, control.CredentialFile{
			HubURL:      srv.URL,
			AccessToken: "lmx_a_expired_no_refresh",
			Username:    "alice",
			UserID:      "u-1",
			ExpiresAt:   time.Now().Add(-time.Hour),
		}))

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		chk := doctorCheckByName(t, data, "auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "access token expired")
		assert.NotContains(t, chk["detail"], "will refresh")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+srv.URL)
	})

	t.Run("expired refresh token warns with login fix", func(t *testing.T) {
		isolateCLIEnv(t)
		h := &doctorTestHub{isAdmin: false}
		srv := startDoctorHubServer(t, h)
		require.NoError(t, control.SaveCredentials(srv.URL, control.CredentialFile{
			HubURL:           srv.URL,
			AccessToken:      "lmx_a_valid",
			RefreshToken:     "lmx_r_expired",
			Username:         "alice",
			UserID:           "u-1",
			ExpiresAt:        time.Now().Add(time.Hour),
			RefreshExpiresAt: time.Now().Add(-time.Hour),
		}))

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		chk := doctorCheckByName(t, data, "auth")
		assert.Equal(t, "warn", chk["status"])
		assert.Contains(t, chk["detail"], "refresh token expired")
		assert.Contains(t, chk["fix"], "leapmux auth login --hub "+srv.URL)
	})
}

func TestDoctor_TabIPCChecksWorkerPinsWhenDirectHubConfigured(t *testing.T) {
	isolateCLIEnv(t)
	const hubURL = "https://pins-check.example.test"
	require.NoError(t, control.SetDefaultHub(hubURL))
	require.NoError(t, control.SaveCredentials(hubURL, control.CredentialFile{
		HubURL:           hubURL,
		AccessToken:      "lmx_a_valid",
		RefreshToken:     "lmx_r_valid",
		Username:         "alice",
		UserID:           "u-1",
		ExpiresAt:        time.Now().Add(time.Hour),
		RefreshExpiresAt: time.Now().Add(24 * time.Hour),
	}))
	hub := &recordingHub{systemBuild: version.BuildInfoProto()}
	startSpawnIPC(t, hub, nil)

	data := runControl(t, "doctor").Data(t)
	assert.Equal(t, true, data["healthy"])
	pinsChk := doctorCheckByName(t, data, "worker-pins")
	assert.Equal(t, "ok", pinsChk["status"])
}

func TestDoctor_OpenSSHAndConfiguredSshHosts(t *testing.T) {
	t.Run("reports openssh availability and configured ssh hosts from gateway workers", func(t *testing.T) {
		gw := newDefaultGateway("gw-doc-1", "Gateway Doctor", true,
			&leapmuxv1.SshHost{
				Id:       "ssh-1",
				WorkerId: "wrk-1",
				Config:   &leapmuxv1.SshHostConfig{Target: "alice@gpu-box", DisplayName: "GPU Box"},
				Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
			},
			&leapmuxv1.SshHost{
				Id:     "ssh-2",
				Config: &leapmuxv1.SshHostConfig{Target: "bob@build-arm"},
				Status: &leapmuxv1.SshHostStatus{
					State:        leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
					ErrorMessage: "host key changed",
				},
			},
		)
		h := startSshGatewayHarness(t, []*fakeGatewayWorker{gw})

		// The race detector can take more than the production check's five
		// seconds for the encrypted handshake alone. Exercise both report
		// formats over the real channel without timing that handshake.
		run := func(args ...string) cliOutcome {
			t.Helper()
			root := leapmuxRoot(newDoctorCommand(30 * time.Second))
			attachControlPersistentFlags(root)
			return runTree(t, root, "", append([]string{"doctor", "--hub", h.url}, args...)...)
		}
		data := run("--json").Data(t)
		assert.Equal(t, true, data["healthy"])
		opensshChk := doctorCheckByName(t, data, "openssh")
		assert.Contains(t, []any{"ok", "info"}, opensshChk["status"])

		sshChk := doctorCheckByName(t, data, "ssh-hosts")
		assert.Equal(t, "warn", sshChk["status"])
		assert.Contains(t, sshChk["detail"], "1/2 connected, 1 error")

		hosts, ok := data["ssh_hosts"].([]any)
		require.True(t, ok)
		require.Len(t, hosts, 2)
		assert.Equal(t, "alice@gpu-box", hosts[0].(map[string]any)["target"])
		assert.Equal(t, "connected", hosts[0].(map[string]any)["state"])
		assert.Equal(t, "host key changed", hosts[1].(map[string]any)["error"])

		text := run()
		require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
		assert.Contains(t, text.Stdout, "SSH hosts:")
		assert.Contains(t, text.Stdout, "GPU Box")
		assert.Contains(t, text.Stdout, "host key changed")
	})

	t.Run("missing ssh binary reports info without failing health", func(t *testing.T) {
		isolateCLIEnv(t)
		emptyDir := t.TempDir()
		t.Setenv("PATH", emptyDir)
		// Windows also looks for OpenSSH under SystemRoot and in the working directory.
		t.Setenv("SystemRoot", emptyDir)
		t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
		h := &doctorTestHub{}
		srv := startDoctorHubServer(t, h)
		liveCredentialFor(t, srv.URL)

		data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
		assert.Equal(t, true, data["healthy"])
		chk := doctorCheckByName(t, data, "openssh")
		assert.Equal(t, "info", chk["status"])
		assert.Contains(t, chk["detail"], "ssh binary not found")
	})
}

func TestProbeDoctorWorkers_ProbesOnlineWorkersInParallel(t *testing.T) {
	h, c := startParallelProbeHarness(t)

	results, gwHosts, gwCount := probeDoctorWorkers(t.Context(), c, h.workers)
	require.Len(t, results, 4)
	for _, r := range results {
		if r.ID == "wrk-offline" {
			assert.Equal(t, "warn", r.Status)
			assert.False(t, r.Online)
			continue
		}
		assert.Equal(t, "ok", r.Status, "worker %s probe failed: %s", r.ID, r.Error)
	}
	assert.Equal(t, 1, gwCount)
	require.Len(t, gwHosts, 1)
	assert.Equal(t, int32(3), h.opens.Load(), "must dial each online worker once and skip offline workers")
}

func TestDoctor_OpenSSHRunsConcurrentlyWithHubChecks(t *testing.T) {
	isolateCLIEnv(t)

	sysInfoReached := make(chan struct{})
	var sysInfoOnce sync.Once
	origDetect := detectDoctorOpenSSH
	detectDoctorOpenSSH = func(ctx context.Context) (string, string, bool) {
		// Blocks until Hub GetSystemInfo starts: proves OpenSSH detection does
		// not block client setup or the parallel post-auth check group.
		select {
		case <-sysInfoReached:
			return "/usr/bin/ssh", "OpenSSH_9.9", true
		case <-ctx.Done():
			return "", "", false
		}
	}
	t.Cleanup(func() { detectDoctorOpenSSH = origDetect })

	h := &doctorTestHub{
		onGetSystemInfo: func(context.Context) {
			sysInfoOnce.Do(func() { close(sysInfoReached) })
		},
	}
	srv := startDoctorHubServer(t, h)
	liveCredentialFor(t, srv.URL)

	data := runControl(t, "doctor", "--hub", srv.URL).Data(t)
	assert.Equal(t, true, data["healthy"])
	chk := doctorCheckByName(t, data, "openssh")
	assert.Equal(t, "ok", chk["status"])
	assert.Equal(t, "OpenSSH_9.9", chk["detail"])
}

// The local daemon check probes the default data directory of each mode, and
// an isolated CLI probes none.
func TestCheckLocalDaemons(t *testing.T) {
	t.Run("reports a daemon in its default data directory", func(t *testing.T) {
		root := controltest.IsolateLocalDataRoot(t)
		assert.Equal(t, doctorCheck{Name: "local-daemons", Status: "info", Detail: "no local daemon running"},
			checkLocalDaemons(t.Context()))

		// The Hub below must not meet the runtime directory of the account.
		lifecycletest.IsolateRuntimeDir(t)
		hubDir := filepath.Join(root, "hub")
		require.NoError(t, os.MkdirAll(hubDir, 0o700))
		hub, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleHub, DataDir: hubDir, Execution: lifecycle.ExecutionForeground})
		require.NoError(t, err)
		t.Cleanup(func() { _ = hub.Shutdown() })
		assert.Equal(t, doctorCheck{Name: "local-daemons", Status: "ok", Detail: "running: hub"},
			checkLocalDaemons(t.Context()))

		// A daemon that does not answer in time is not a stopped one.
		ended, cancel := context.WithCancel(t.Context())
		cancel()
		check := checkLocalDaemons(ended)
		assert.Equal(t, "warn", check.Status)
		assert.True(t, strings.HasPrefix(check.Detail, "Cannot read the state of hub ("), check.Detail)
		assert.NotContains(t, check.Detail, "no local daemon running")
	})
	t.Run("probes nothing for an isolated CLI", func(t *testing.T) {
		t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
		assert.Equal(t, doctorCheck{Name: "local-daemons", Status: "info", Detail: "no local instance to probe: " + control.ErrIsolated.Error()},
			checkLocalDaemons(t.Context()))
	})
	t.Run("warns about a mode whose config file does not parse", func(t *testing.T) {
		_ = controltest.IsolateLocalDataRoot(t)
		home, err := os.UserHomeDir()
		require.NoError(t, err)
		cfgDir := filepath.Join(accountpaths.ConfigRootIn(os.Getenv, home), "worker")
		require.NoError(t, os.MkdirAll(cfgDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "worker.yaml"), []byte("data_dir: [\n"), 0o600))
		check := checkLocalDaemons(t.Context())
		assert.Equal(t, "warn", check.Status)
		assert.Contains(t, check.Detail, "no local daemon running. Cannot select the data directory of worker (")
	})
}

func TestDoctorRenderText_SshWorkerUpdateHint(t *testing.T) {
	t.Parallel()

	report := doctorReport{
		CLIVersion: "0.4.2",
		Healthy:    true,
		Workers: []doctorWorkerCheck{
			{ID: "wrk-ssh", Name: "devbox", Online: true, Version: "0.4.1", Status: "warn"},
			{ID: "wrk-space", Name: "GPU Box", Online: true, Version: "0.4.1", Status: "warn"},
			{ID: "wrk-std", Name: "server", Online: true, Version: "0.4.1", Status: "warn"},
		},
		SshHosts: []doctorSshHostCheck{
			{ID: "ssh-1", Target: "devbox.internal", Name: "devbox", State: "connected", WorkerID: "wrk-ssh"},
			{ID: "ssh-2", Target: "gpu-box.internal", Name: "GPU Box", State: "connected", WorkerID: "wrk-space"},
		},
	}
	var out strings.Builder
	require.NoError(t, report.RenderText(&out))
	assert.Contains(t, out.String(), `run "leapmux ssh update devbox" to update and restart this SSH Worker`)
	assert.Contains(t, out.String(), `run "leapmux ssh update 'GPU Box'" to update and restart this SSH Worker`)
	assert.Contains(t, out.String(), `upgrade Worker or CLI so versions match`)
}

func TestDoctorComputer_MacOSTCCWarningAndTimeoutLimit(t *testing.T) {
	t.Run("reports macOS Worker TCC warning and availability details", func(t *testing.T) {
		w := newFakeComputerWorker()
		w.answers[leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure] = func([]byte) (proto.Message, error) {
			return &leapmuxv1.ComputerAvailability{
				Os:                       "darwin",
				CompanionInstalled:       true,
				CompanionConnected:       true,
				ScreenRecordingGranted:   true,
				AccessibilityGranted:     true,
				WorkerHasMacosTccWarning: true,
				HwEncoders:               []string{"videotoolbox-h264"},
				EffectivePolicy:          leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
				LocalOptInCeiling:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
			}, nil
		}
		w.answers[leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure] = func([]byte) (proto.Message, error) {
			return &leapmuxv1.GetWorkerSystemInfoResponse{Name: "mac-studio"}, nil
		}
		startComputerIPC(t, w)

		data := runControl(t, "doctor", "--computer").Data(t)
		assert.Equal(t, true, data["healthy"])
		workers := data["workers"].([]any)
		require.Len(t, workers, 1)
		wk := workers[0].(map[string]any)
		assert.Equal(t, "warn", wk["status"])
		assert.Equal(t, true, wk["worker_has_macos_tcc_warning"])
		warns := wk["warnings"].([]any)
		require.NotEmpty(t, warns)
		assert.Contains(t, warns[0].(string), "macOS TCC")
	})

	t.Run("ends the probe of a Worker that never answers", func(t *testing.T) {
		w := newFakeComputerWorker()
		release := make(chan struct{})
		w.answers[leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure] = func([]byte) (proto.Message, error) {
			<-release
			return &leapmuxv1.ComputerAvailability{Os: "linux"}, nil
		}
		startComputerIPC(t, w)
		// This runs before the server stops, which waits for the answer.
		t.Cleanup(func() { close(release) })

		root := cli.Group("leapmux", "")
		root.AddCommand(newDoctorCommand(80 * time.Millisecond))
		attachControlPersistentFlags(root)

		var out, errBuf strings.Builder
		ctx := testutil.WallClockContext(t)
		code := cli.Execute(ctx, root, []string{"doctor", "--computer", "--json"}, strings.NewReader(""), &out, &errBuf)
		assert.Equal(t, cli.ExitFailure, code)
		require.NoError(t, ctx.Err(), "doctor --computer must end the probe itself")
		assert.Contains(t, out.String(), `"healthy":false`)
	})
}

func TestDoctorComputerReportsPhysicalWaylandLimit(t *testing.T) {
	const reason = "Physical Wayland sessions are unavailable."
	w := newFakeComputerWorker()
	w.answers[leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure] = func([]byte) (proto.Message, error) {
		return &leapmuxv1.ComputerAvailability{
			Os: "linux", CompanionInstalled: true, CompanionConnected: true,
			EffectivePolicy:      leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
			VirtualModeAvailable: true, VirtualBackend: "sway", PhysicalUnavailableReason: reason,
		}, nil
	}
	startComputerIPC(t, w)
	report := runControl(t, "doctor", "--computer").Data(t)
	wk := report["workers"].([]any)[0].(map[string]any)
	assert.Equal(t, "warn", wk["status"])
	assert.Contains(t, wk["warnings"], reason)
	text := runControlText(t, "doctor", "--computer")
	assert.Contains(t, text.Stdout, reason)
	assert.Contains(t, text.Stdout, "virtual=sway")
	assert.Contains(t, runControlText(t, "computer", "status", "--availability").Stdout, reason)
}

func TestDoctorComputerReportsMissingMacOSPermissions(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	availability := &leapmuxv1.ComputerAvailability{
		Os: "darwin", CompanionInstalled: true, CompanionConnected: true,
		EffectivePolicy:     leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		ScreenRecordingHelp: "synthetic help for the screen", AccessibilityHelp: "synthetic help for the control",
	}
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, func([]byte) (proto.Message, error) {
		return availability, nil
	})
	check := func() map[string]any {
		t.Helper()
		return runControl(t, "doctor", "--computer").Data(t)["workers"].([]any)[0].(map[string]any)
	}
	missing := check()
	assert.Equal(t, "warn", missing["status"])
	warnings := missing["warnings"].([]any)
	assert.Equal(t, []any{"synthetic help for the screen", "synthetic help for the control"}, warnings)
	status := runControlText(t, "computer", "status", "--availability").Stdout
	assert.Contains(t, status, "note: synthetic help for the screen")
	assert.Contains(t, status, "note: synthetic help for the control")

	availability.ScreenRecordingHelp, availability.AccessibilityHelp = "", ""
	assert.Equal(t, "ok", check()["status"])

	// Without a connected companion, nothing states the permissions.
	availability.CompanionConnected = false
	warnings = check()["warnings"].([]any)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "companion not connected")
}

// The Worker writes the command, because only the Worker knows its data directory. The
// tests of the package computer cover the content.
func TestDoctorComputerShowsTheEnableCommandOfTheWorker(t *testing.T) {
	const enable = "leapmux daemon worker computer enable"
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	availability := &leapmuxv1.ComputerAvailability{
		Os: "windows", CompanionInstalled: true, CompanionConnected: true,
		EffectivePolicy: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF,
	}
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure, func([]byte) (proto.Message, error) {
		return availability, nil
	})
	for given, shown := range map[string]string{
		enable + " --data-dir '/srv/my data/worker'": enable + " --data-dir '/srv/my data/worker' --mode control",
		"": enable + " --mode control",
	} {
		availability.EnableCommand = given
		want := `Computer Use is disabled by local opt-in policy; run "` + shown + `" on the host`
		check := runControl(t, "doctor", "--computer").Data(t)["workers"].([]any)[0].(map[string]any)
		assert.Equal(t, []any{want}, check["warnings"])
		assert.Contains(t, runControlText(t, "doctor", "--computer").Stdout, want)
	}

	availability.EnableCommand = enable + " --data-dir '/srv/my data/worker'"
	availability.EffectivePolicy = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE
	assert.NotContains(t, runControlText(t, "doctor", "--computer").Stdout, enable, "a Worker that permits Computer Use needs no command")
}

func TestDoctorComputerReportsAWorkerThatItDidNotCheck(t *testing.T) {
	w := newFakeComputerWorker()
	hub := startComputerIPC(t, w)
	unlisted, offline := fullTestID("unlisted"), fullTestID("offline")
	hub.workers = append(hub.workers, &leapmuxv1.Worker{Id: offline})
	runControl(t, "doctor", "--computer", "--worker", unlisted).requireFailure(t, cli.CodeNotFound)
	runControl(t, "doctor", "--computer", "--worker", offline).requireFailure(t, cli.CodeWorkerOffline)

	workers := runControl(t, "doctor", "--computer").Data(t)["workers"].([]any)
	require.Len(t, workers, 2)
	assert.Contains(t, workers[0], "companion_installed")
	assert.Equal(t, map[string]any{"id": offline, "online": false, "status": "warn"}, workers[1])
	assert.Equal(t, cli.ExitOK, runControlText(t, "doctor", "--computer", "--format", "tsv").Code)
}
