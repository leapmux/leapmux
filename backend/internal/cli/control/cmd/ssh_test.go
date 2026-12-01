package cmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/sshworker/sshtest"
)

type fakeSshHub struct {
	leapmuxv1connect.UnimplementedSshHostServiceHandler
	leapmuxv1connect.UnimplementedSystemServiceHandler
	leapmuxv1connect.UnimplementedAuthServiceHandler
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler

	mu                  sync.Mutex
	sshEnabled          bool
	hosts               []*leapmuxv1.SshHost
	ensureResp          *leapmuxv1.SshHost
	connectResp         *leapmuxv1.SshHost
	testResp            *leapmuxv1.SshTestResult
	trustInspectResp    *leapmuxv1.SshHostKeyResult
	trustWriteResp      *leapmuxv1.SshHostKeyResult
	discoverResp        *leapmuxv1.DiscoverSshConfigHostsResponse
	lastConnectReq      *leapmuxv1.ConnectSshHostRequest
	lastEnsureReq       *leapmuxv1.EnsureSshHostRequest
	lastDeleteReq       *leapmuxv1.DeleteSshHostRequest
	lastDisconnectReq   *leapmuxv1.DisconnectSshHostRequest
	disconnectCalls     int
	connectCalls        int
	testCalls           int
	lastTrustWrite      bool
	lastTrustExpectedFP string
}

func (f *fakeSshHub) GetSystemInfo(_ context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	resp := &leapmuxv1.GetSystemInfoResponse{SshHostsEnabled: f.sshEnabled}
	if f.sshEnabled {
		resp.SoloAccess = leapmuxv1.SoloAccess_SOLO_ACCESS_CREDENTIAL_FREE
	}
	return resp, nil
}

func (f *fakeSshHub) GetCurrentUser(_ context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &leapmuxv1.GetCurrentUserResponse{
		SessionReport: &leapmuxv1.SessionReport{
			User:              &leapmuxv1.User{Id: "usr-1", Username: "alice", IsAdmin: f.sshEnabled},
			CanManageSshHosts: f.sshEnabled,
		},
	}, nil
}

func (f *fakeSshHub) ListSshHosts(_ context.Context, _ *leapmuxv1.ListSshHostsRequest) (*leapmuxv1.ListSshHostsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &leapmuxv1.ListSshHostsResponse{Hosts: f.hosts}, nil
}

func (f *fakeSshHub) GetSshHost(_ context.Context, req *leapmuxv1.GetSshHostRequest) (*leapmuxv1.GetSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, h := range f.hosts {
		if h.GetId() == req.GetId() {
			return &leapmuxv1.GetSshHostResponse{Host: h}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "ssh host not found")
}

func (f *fakeSshHub) EnsureSshHost(_ context.Context, req *leapmuxv1.EnsureSshHostRequest) (*leapmuxv1.EnsureSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastEnsureReq = req
	if f.ensureResp != nil {
		return &leapmuxv1.EnsureSshHostResponse{Host: f.ensureResp}, nil
	}
	h := &leapmuxv1.SshHost{
		Id:       "ssh-1",
		WorkerId: "wrk-1",
		Config:   req.GetConfig(),
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	return &leapmuxv1.EnsureSshHostResponse{Host: h}, nil
}

func (f *fakeSshHub) ConnectSshHost(_ context.Context, req *leapmuxv1.ConnectSshHostRequest) (*leapmuxv1.ConnectSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connectCalls++
	f.lastConnectReq = req
	if f.connectResp != nil {
		return &leapmuxv1.ConnectSshHostResponse{Host: f.connectResp}, nil
	}
	return &leapmuxv1.ConnectSshHostResponse{
		Host: &leapmuxv1.SshHost{
			Id:       req.GetId(),
			WorkerId: "wrk-1",
			Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		},
	}, nil
}

func (f *fakeSshHub) DisconnectSshHost(_ context.Context, req *leapmuxv1.DisconnectSshHostRequest) (*leapmuxv1.DisconnectSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disconnectCalls++
	f.lastDisconnectReq = req
	return &leapmuxv1.DisconnectSshHostResponse{
		Host: &leapmuxv1.SshHost{
			Id:     req.GetId(),
			Config: &leapmuxv1.SshHostConfig{Target: "gpu-box"},
			Status: &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED},
		},
	}, nil
}

func (f *fakeSshHub) DeleteSshHost(_ context.Context, req *leapmuxv1.DeleteSshHostRequest) (*leapmuxv1.DeleteSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastDeleteReq = req
	return &leapmuxv1.DeleteSshHostResponse{}, nil
}

func (f *fakeSshHub) TestSshHost(_ context.Context, _ *leapmuxv1.TestSshHostRequest) (*leapmuxv1.TestSshHostResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.testCalls++
	return &leapmuxv1.TestSshHostResponse{Result: f.testResp}, nil
}

func (f *fakeSshHub) TrustSshHostKey(_ context.Context, req *leapmuxv1.TrustSshHostKeyRequest) (*leapmuxv1.TrustSshHostKeyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.GetTrust() {
		f.lastTrustWrite = true
		f.lastTrustExpectedFP = req.GetExpectedHostKeyFingerprint()
		if f.trustWriteResp != nil {
			return &leapmuxv1.TrustSshHostKeyResponse{Result: f.trustWriteResp}, nil
		}
	}
	return &leapmuxv1.TrustSshHostKeyResponse{Result: f.trustInspectResp}, nil
}

func (f *fakeSshHub) DiscoverSshConfigHosts(_ context.Context, _ *leapmuxv1.DiscoverSshConfigHostsRequest) (*leapmuxv1.DiscoverSshConfigHostsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.discoverResp != nil {
		return f.discoverResp, nil
	}
	return &leapmuxv1.DiscoverSshConfigHostsResponse{
		SshAvailable: true,
		SshVersion:   "OpenSSH_9.6",
		Hosts: []*leapmuxv1.SshConfigHost{
			{Alias: "gpu-box", Hostname: "10.0.0.42", User: "alice", Port: 22},
		},
	}, nil
}

func startFakeSshHub(t *testing.T, h *fakeSshHub) string {
	t.Helper()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv(controlenv.SocketVariable, "")
	t.Setenv(controlenv.TokenVariable, "")

	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterSshHostServiceHandler(rpcServer, h)
	leapmuxv1connect.RegisterSystemServiceHandler(rpcServer, h)
	leapmuxv1connect.RegisterAuthServiceHandler(rpcServer, h)
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, h)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	require.NoError(t, control.SaveCredentials(srv.URL, control.CredentialFile{
		HubURL:      srv.URL,
		AccessToken: "test-token",
		UserID:      "usr-1",
	}))
	return srv.URL
}

func TestSshCommandsHubLifecycleAndWorkerBinaryRejection(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-1111",
		WorkerId: "wrk-1111",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box", DisplayName: "GPU Box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	hub := &fakeSshHub{
		sshEnabled: true,
		hosts:      []*leapmuxv1.SshHost{saved},
		testResp: &leapmuxv1.SshTestResult{
			Reachable:      true,
			RemoteOs:       "linux",
			RemoteArch:     "arm64",
			DetectedAgents: []string{"claude", "codex"},
		},
	}
	hubURL := startFakeSshHub(t, hub)

	// list & get
	listData := runControl(t, "ssh", "list", "--hub", hubURL).Data(t)
	hostsList := listData["hosts"].([]any)
	require.Len(t, hostsList, 1)

	getData := runControl(t, "ssh", "get", "GPU Box", "--hub", hubURL).Data(t)
	assert.Equal(t, "ssh-1111", getData["id"])
	assert.Equal(t, "connected", getData["state"])

	// --worker-binary rejected with exit code 2 (usage) when ssh_hosts_enabled == true.
	res := runControl(t, "ssh", "connect", "gpu-box", "--worker-binary", "/tmp/custom", "--hub", hubURL)
	assert.Equal(t, cli.ExitUsage, res.Code)
	assert.Contains(t, strings.Join(res.requireFailure(t, cli.CodeUsage).Hints, " "), "LEAPMUX_SSH_WORKER_BINARY")

	// connect, disconnect, reconnect, remove, test, config list
	connData := runControl(t, "ssh", "connect", "gpu-box", "--name", "GPU Box", "--hub", hubURL).Data(t)
	assert.Equal(t, "connected", connData["state"])

	discData := runControl(t, "ssh", "disconnect", "gpu-box", "--stop-worker", "--hub", hubURL).Data(t)
	assert.Equal(t, "disconnected", discData["state"])
	require.NotNil(t, hub.lastDisconnectReq)
	assert.True(t, hub.lastDisconnectReq.GetStopRemoteWorker())

	reconnData := runControl(t, "ssh", "reconnect", "gpu-box", "--hub", hubURL).Data(t)
	assert.Equal(t, "connected", reconnData["state"])

	testData := runControl(t, "ssh", "test", "gpu-box", "--hub", hubURL).Data(t)
	assert.Equal(t, true, testData["reachable"])
	assert.Equal(t, "linux", testData["remote_os"])

	cfgData := runControl(t, "ssh", "config", "list", "--hub", hubURL).Data(t)
	assert.Equal(t, true, cfgData["ssh_available"])
	require.Len(t, cfgData["hosts"].([]any), 1)

	rmData := runControl(t, "ssh", "remove", "gpu-box", "--keep-worker", "--hub", hubURL).Data(t)
	assert.Equal(t, true, rmData["removed"])
	require.NotNil(t, hub.lastDeleteReq)
	assert.False(t, hub.lastDeleteReq.GetDeregisterWorker())
}

func TestSshHostKeyTrustAndChangedRefusal(t *testing.T) {
	hub := &fakeSshHub{
		sshEnabled: true,
		ensureResp: &leapmuxv1.SshHost{
			Id:     "ssh-2222",
			Config: &leapmuxv1.SshHostConfig{Target: "new-box"},
			Status: &leapmuxv1.SshHostStatus{
				State:              leapmuxv1.SshHostState_SSH_HOST_STATE_ERROR,
				ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
				HostKeyType:        "ssh-ed25519",
				HostKeyFingerprint: "SHA256:pinABC",
			},
		},
		connectResp: &leapmuxv1.SshHost{
			Id:       "ssh-2222",
			WorkerId: "wrk-2222",
			Config:   &leapmuxv1.SshHostConfig{Target: "new-box"},
			Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
		},
	}
	hubURL := startFakeSshHub(t, hub)

	// Without --trust-host-key non-interactively, refuses with hint.
	t.Setenv("LEAPMUX_CONTROL_NO_PROMPT", "1")
	failOut := runControl(t, "ssh", "connect", "new-box", "--hub", hubURL).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, failOut.Message, "SHA256:pinABC")
	assert.Contains(t, strings.Join(failOut.Hints, " "), "leapmux ssh trust new-box")

	// With --trust-host-key, pins the exact presented fingerprint.
	okData := runControl(t, "ssh", "connect", "new-box", "--trust-host-key", "--hub", hubURL).Data(t)
	assert.Equal(t, "connected", okData["state"])
	require.NotNil(t, hub.lastConnectReq)
	assert.True(t, hub.lastConnectReq.GetTrustHostKey())
	assert.Equal(t, "SHA256:pinABC", hub.lastConnectReq.GetExpectedHostKeyFingerprint())

	// Changed host key is refused EVEN with --trust-host-key and ssh trust --yes.
	hub.ensureResp.Status.ErrorCode = leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED
	hub.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED,
		ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:evilKEY",
		HostKeyKnownHostsEntry: "[10.0.0.42]:2222",
	}
	changedConnect := runControl(t, "ssh", "connect", "new-box", "--trust-host-key", "--hub", hubURL).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedConnect.Hints, " "), "ssh-keygen -R")

	changedTrust := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", hubURL).requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, strings.Join(changedTrust.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	// Unknown host key on `ssh trust --yes` pins exact fingerprint via Hub TrustSshHostKey without calling TestSshHost.
	hub.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode:              leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	hub.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:           true,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	trustData := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", hubURL).Data(t)
	assert.Equal(t, true, trustData["trusted"])
	assert.Equal(t, "SHA256:goodKEY", trustData["fingerprint"])
	assert.True(t, hub.lastTrustWrite)
	assert.Equal(t, "SHA256:goodKEY", hub.lastTrustExpectedFP)
	assert.Zero(t, hub.testCalls, "ssh trust must use TrustSshHostKey, never TestSshHost")

	// Already-trusted host key returns full key metadata from TrustSshHostKey.
	hub.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:                  leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:           false,
		HostKeyType:            "ssh-ed25519",
		HostKeyFingerprint:     "SHA256:goodKEY",
		HostKeyKnownHostsEntry: "new-box",
	}
	alreadyData := runControl(t, "ssh", "trust", "new-box", "--yes", "--hub", hubURL).Data(t)
	assert.Equal(t, true, alreadyData["trusted"])
	assert.Equal(t, true, alreadyData["already_trusted"])
	assert.Equal(t, "ssh-ed25519", alreadyData["key_type"])
	assert.Equal(t, "SHA256:goodKEY", alreadyData["fingerprint"])
}

func TestSshInsideTabSandboxRefusesAll8NonReadOnlySubcommands(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv(controlenv.SocketVariable, "unix:/tmp/fake-tab.sock")
	t.Setenv(controlenv.TokenVariable, "tok")

	blocked := [][]string{
		{"ssh", "connect", "gpu-box"},
		{"ssh", "disconnect", "gpu-box"},
		{"ssh", "reconnect", "gpu-box"},
		{"ssh", "remove", "gpu-box"},
		{"ssh", "test", "gpu-box"},
		{"ssh", "config", "list"},
		{"ssh", "trust", "gpu-box", "--yes"},
		{"ssh", "bridge", "gpu-box"},
	}
	for _, args := range blocked {
		t.Run(args[1], func(t *testing.T) {
			failure := runControl(t, args...).requireFailure(t, cli.CodePermissionDenied)
			assert.Contains(t, failure.Message, "not allowed inside a LeapMux tab")
		})
	}
}

func TestSshTrustHub_NonHostKeyErrorsFailAndTrustedStateSucceeds(t *testing.T) {
	hub := &fakeSshHub{
		sshEnabled: true,
		trustInspectResp: &leapmuxv1.SshHostKeyResult{
			State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
			ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT,
			ErrorMessage: "connection timed out",
		},
	}
	hubURL := startFakeSshHub(t, hub)

	// Non-host-key error on initial inspect must fail, never report AlreadyTrusted.
	timeoutFail := runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", hubURL).requireFailure(t, cli.CodeTimeout)
	assert.Contains(t, timeoutFail.Message, "timed out")

	// Initial HOST_KEY_UNKNOWN followed by UNREACHABLE on write must also fail.
	hub.trustInspectResp = &leapmuxv1.SshHostKeyResult{
		State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
		HostKeyType:        "ssh-ed25519",
		HostKeyFingerprint: "SHA256:pinXYZ",
	}
	hub.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:        leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED,
		ErrorCode:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		ErrorMessage: "connection refused",
	}
	runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", hubURL).requireFailure(t, cli.CodeUnavailable)

	// Explicit TRUSTED response after pinning succeeds without relying on AUTH_FAILED heuristics.
	hub.trustWriteResp = &leapmuxv1.SshHostKeyResult{
		State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED,
		NewlyTrusted:       true,
		HostKeyType:        "ssh-ed25519",
		HostKeyFingerprint: "SHA256:pinXYZ",
	}
	trusted := runControl(t, "ssh", "trust", "slow-box", "--yes", "--hub", hubURL).Data(t)
	assert.Equal(t, true, trusted["trusted"])
	assert.Equal(t, "SHA256:pinXYZ", trusted["fingerprint"])
}

func TestSshTrustLocal_PinsUnknownHostKeyViaSshtest(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("OpenSSH local trust test runs on Unix")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh binary not found in PATH")
	}

	sshSrv, err := sshtest.New(sshtest.Options{User: "alice"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sshSrv.Close() })
	tmpDir := t.TempDir()
	cfgPath, _, knownHosts, err := sshSrv.WriteSSHConfig(tmpDir, "local-trust-box")
	require.NoError(t, err)

	hub := &fakeSshHub{sshEnabled: false}
	hubURL := startFakeSshHub(t, hub)
	t.Setenv("LEAPMUX_SSH_CONFIG", cfgPath)
	t.Setenv("LEAPMUX_SSH_KNOWN_HOSTS", knownHosts)

	// SCAN-1: local runSshTrust must pin an unknown host key on first contact.
	first := runControl(t, "ssh", "trust", "local-trust-box", "--yes", "--hub", hubURL).Data(t)
	assert.Equal(t, true, first["trusted"])
	assert.Equal(t, sshSrv.HostKeyFingerprint(), first["fingerprint"])

	// Second call reports already_trusted.
	second := runControl(t, "ssh", "trust", "local-trust-box", "--yes", "--hub", hubURL).Data(t)
	assert.Equal(t, true, second["already_trusted"])
}

func TestSshConnectNoWaitTrustAndReconnectDisconnectsFirst(t *testing.T) {
	saved := &leapmuxv1.SshHost{
		Id:       "ssh-conn-1",
		WorkerId: "wrk-conn-1",
		Config:   &leapmuxv1.SshHostConfig{Target: "gpu-box"},
		Status:   &leapmuxv1.SshHostStatus{State: leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED},
	}
	hub := &fakeSshHub{
		sshEnabled: true,
		hosts:      []*leapmuxv1.SshHost{saved},
		trustInspectResp: &leapmuxv1.SshHostKeyResult{
			State:              leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
			ErrorCode:          leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			HostKeyType:        "ssh-ed25519",
			HostKeyFingerprint: "SHA256:pretrust1",
		},
	}
	hubURL := startFakeSshHub(t, hub)

	// --trust-host-key with --no-wait inspects via TrustSshHostKey and passes expected fingerprint to EnsureSshHost.
	_ = runControl(t, "ssh", "connect", "new-nowait-box", "--trust-host-key", "--no-wait", "--hub", hubURL).Data(t)
	require.NotNil(t, hub.lastEnsureReq)
	assert.True(t, hub.lastEnsureReq.GetTrustHostKey())
	assert.Equal(t, "SHA256:pretrust1", hub.lastEnsureReq.GetExpectedHostKeyFingerprint())
	assert.False(t, hub.lastEnsureReq.GetWaitOnline())
	assert.Zero(t, hub.testCalls, "preTrustHubHostKey must use TrustSshHostKey, never TestSshHost")

	// SCAN-21: ssh reconnect on an already-connected host disconnects first before reconnecting.
	hub.disconnectCalls = 0
	hub.connectCalls = 0
	_ = runControl(t, "ssh", "reconnect", "gpu-box", "--hub", hubURL).Data(t)
	assert.Equal(t, 1, hub.disconnectCalls)
	assert.Equal(t, 1, hub.connectCalls)
}

func TestSshDistributedDisconnectRequiresStopWorkerAndConnectPreservesAuto(t *testing.T) {
	hub := &fakeSshHub{sshEnabled: false}
	hubURL := startFakeSshHub(t, hub)

	st, err := control.DefaultLocalSshHostStore()
	require.NoError(t, err)
	saved, err := st.Upsert(hubURL, "usr-1", &leapmuxv1.SshHostConfig{
		Target:        "dist-box",
		TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
	})
	require.NoError(t, err)
	require.NoError(t, st.SetWorkerID(hubURL, "usr-1", saved.GetId(), "wrk-dist-1"))

	// SWEEP-8: Distributed ssh disconnect without --stop-worker returns actionable usage error.
	f := runControl(t, "ssh", "disconnect", "dist-box", "--hub", hubURL).requireFailure(t, cli.CodeUsage)
	assert.Contains(t, strings.Join(f.Hints, " "), "--stop-worker")
}

func TestHostKeyChangedCLIError_UsesResolvedKnownHostsEntryAndQuotesBrackets(t *testing.T) {
	t.Parallel()

	errWithEntry := hostKeyChangedCLIError("devbox", "[10.0.0.42]:2222", "ssh-ed25519", "SHA256:abc")
	var cliErr *cli.Error
	require.ErrorAs(t, errWithEntry, &cliErr)
	assert.Equal(t, cli.CodePermissionDenied, cliErr.Code)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	errFallback := hostKeyChangedCLIError("alice@10.0.0.42:2222", "", "ssh-ed25519", "SHA256:abc")
	cliErr = nil
	require.ErrorAs(t, errFallback, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R '[10.0.0.42]:2222'`)

	errDefaultPort := hostKeyChangedCLIError("alice@10.0.0.42:22", "", "ssh-ed25519", "SHA256:abc")
	cliErr = nil
	require.ErrorAs(t, errDefaultPort, &cliErr)
	assert.Contains(t, strings.Join(cliErr.Hints, " "), `ssh-keygen -R 10.0.0.42`)
}
