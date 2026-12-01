package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	desktoppb "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
)

type fakeRemoteWorkerMgmt struct {
	mu               sync.Mutex
	mintCookies      []string
	deregisterCalls  []string
	deregisterCookie []string
	deregisterErr    error
	workerOnline     map[string]bool
	revokedKeys      []string
}

func (f *fakeRemoteWorkerMgmt) CreateRegistrationKey(ctx context.Context, _ *leapmuxv1.CreateRegistrationKeyRequest) (*leapmuxv1.CreateRegistrationKeyResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if info != nil {
		f.mintCookies = append(f.mintCookies, info.RequestHeader().Get("Cookie"))
	}
	return &leapmuxv1.CreateRegistrationKeyResponse{RegistrationKey: "lmx_reg_test_secret"}, nil
}

func (f *fakeRemoteWorkerMgmt) ExtendRegistrationKey(context.Context, *leapmuxv1.ExtendRegistrationKeyRequest) (*leapmuxv1.ExtendRegistrationKeyResponse, error) {
	return &leapmuxv1.ExtendRegistrationKeyResponse{}, nil
}

func (f *fakeRemoteWorkerMgmt) RevokeRegistrationKey(_ context.Context, req *leapmuxv1.RevokeRegistrationKeyRequest) (*leapmuxv1.RevokeRegistrationKeyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokedKeys = append(f.revokedKeys, req.GetRegistrationKey())
	return &leapmuxv1.RevokeRegistrationKeyResponse{}, nil
}

func (f *fakeRemoteWorkerMgmt) EmailRegistrationInstructions(context.Context, *leapmuxv1.EmailRegistrationInstructionsRequest) (*leapmuxv1.EmailRegistrationInstructionsResponse, error) {
	return &leapmuxv1.EmailRegistrationInstructionsResponse{}, nil
}

func (f *fakeRemoteWorkerMgmt) ListWorkers(context.Context, *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	return &leapmuxv1.ListWorkersResponse{}, nil
}

func (f *fakeRemoteWorkerMgmt) GetWorkerInventory(context.Context, *leapmuxv1.GetWorkerInventoryRequest) (*leapmuxv1.GetWorkerInventoryResponse, error) {
	return &leapmuxv1.GetWorkerInventoryResponse{}, nil
}

func (f *fakeRemoteWorkerMgmt) GetWorker(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	online, ok := f.workerOnline[req.GetWorkerId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "worker not found")
	}
	return &leapmuxv1.GetWorkerResponse{
		Worker: &leapmuxv1.Worker{
			Id:     req.GetWorkerId(),
			Online: online,
		},
	}, nil
}

func (f *fakeRemoteWorkerMgmt) DeregisterWorker(ctx context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deregisterErr != nil {
		return nil, f.deregisterErr
	}
	f.deregisterCalls = append(f.deregisterCalls, req.GetWorkerId())
	if info != nil {
		f.deregisterCookie = append(f.deregisterCookie, info.RequestHeader().Get("Cookie"))
	}
	delete(f.workerOnline, req.GetWorkerId())
	return &leapmuxv1.DeregisterWorkerResponse{}, nil
}

func startFakeDistributedHub(t *testing.T) (*httptest.Server, *fakeRemoteWorkerMgmt, *HubProxy) {
	t.Helper()
	mgmt := &fakeRemoteWorkerMgmt{workerOnline: map[string]bool{}}
	cs := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(cs, mgmt)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, cs)
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"version":"test"}`))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ep, err := hubtransport.New(srv.URL)
	require.NoError(t, err)
	t.Cleanup(ep.CloseIdleConnections)

	proxy := newProxyForEndpoint(ep, mustNewMemoryJar())
	return srv, mgmt, proxy
}

func TestDesktopSshManagerSecurityAndLifecycle(t *testing.T) {
	srv, mgmt, proxy := startFakeDistributedHub(t)

	mgr := NewDesktopSshManager("")
	mgr.storeDir = filepath.Join(t.TempDir(), "ssh-hosts")
	var changedEvents atomic.Int32
	mgr.onChanged = func() { changedEvents.Add(1) }
	t.Cleanup(mgr.CloseAll)

	// Before connecting Distributed mode, operations fail clearly.
	_, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a"},
	})
	require.Error(t, err)

	// Bind Distributed proxy (rotates epoch from 1 -> 2, always >= 1).
	mgr.SetDistributedProxy(proxy)

	// ListSshHosts requires expected_user_id and returns current epoch (>= 1).
	_, err = mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{})
	require.Error(t, err)

	listA, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a"},
	})
	require.NoError(t, err)
	assert.Empty(t, listA.GetHosts())
	epoch := listA.GetResetEpoch()
	require.GreaterOrEqual(t, epoch, uint64(1))

	// Zero reset_epoch is always rejected on fenced mutations and ResetSshHosts.
	_, err = mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth:   &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: 0},
		Config: &leapmuxv1.SshHostConfig{Target: "box-a.example"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reset_epoch")

	_, err = mgr.ResetSshHosts(&desktoppb.ResetSshHostsDesktopRequest{
		ExpectedUserId: "user-a",
		ResetEpoch:     0,
	})
	require.Error(t, err)

	// Cookie origin mismatch is rejected when cookies are supplied.
	_, err = mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{
			ExpectedUserId:  "user-a",
			ResetEpoch:      epoch,
			HubCookieHeader: "leapmux_session=tok",
			HubCookieOrigin: "https://evil.example",
		},
		Config:     &leapmuxv1.SshHostConfig{Target: "box-a.example"},
		ConnectNow: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not match the current connection")

	// Create with connect_now=true without cookie fails.
	_, err = mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{
			ExpectedUserId: "user-a",
			ResetEpoch:     epoch,
		},
		Config:     &leapmuxv1.SshHostConfig{Target: "box-a.example"},
		ConnectNow: true,
	})
	require.Error(t, err)

	// Create with connect_now=false works WITHOUT any cookie and persists with 0600 perms.
	created, err := mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{
			ExpectedUserId: "user-a",
			ResetEpoch:     epoch,
		},
		Config: &leapmuxv1.SshHostConfig{
			Target:      "box-a.example",
			DisplayName: "Box A",
			Port:        2222,
		},
		ConnectNow: false,
	})
	require.NoError(t, err)
	hostID := created.GetHost().GetId()
	assert.NotEmpty(t, hostID)
	assert.GreaterOrEqual(t, changedEvents.Load(), int32(1))

	if runtime.GOOS != "windows" {
		filePath := sshHostsFilePath(mgr.storeDir, srv.URL, "user-a")
		info, statErr := os.Stat(filePath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "persisted desktop SSH host file must have mode 0600")
	}

	// Duplicate canonical target is rejected.
	_, err = mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth:   &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: epoch},
		Config: &leapmuxv1.SshHostConfig{Target: "BOX-A.EXAMPLE:2222"},
	})
	require.Error(t, err)

	// Cross-user isolation: user-b sees zero hosts and cannot update or delete user-a's host.
	listB, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-b"},
	})
	require.NoError(t, err)
	assert.Empty(t, listB.GetHosts())

	_, err = mgr.DeleteSshHost(context.Background(), &desktoppb.DeleteSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-b", ResetEpoch: epoch},
		Id:   hostID,
	})
	require.Error(t, err)

	// Update display name without cookie succeeds.
	updated, err := mgr.UpdateSshHost(context.Background(), &desktoppb.UpdateSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: epoch},
		Id:   hostID,
		Config: &leapmuxv1.SshHostConfig{
			Target:      "box-a.example",
			DisplayName: "Box A Renamed",
			Port:        2222,
			AutoConnect: true,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "Box A Renamed", updated.GetHost().GetConfig().GetDisplayName())

	// Callback cookie isolation: verify MintRegistrationKey sends the trusted
	// cookie while the Supervisor's BridgeProxy endpoint carries zero cookies.
	cb := mgr.newRegistrationCallbacks(proxy, srv.URL, epoch)
	mgr.mu.Lock()
	mgr.ownerCookies["user-a"] = ownerCookieCred{
		header: "leapmux_session=trusted-cookie",
		origin: srv.URL,
		epoch:  epoch,
	}
	mgr.hostOwners[hostID] = "user-a"
	mgr.mu.Unlock()

	keyID, keySecret, err := cb.MintRegistrationKey(context.Background(), "user-a", "Box A")
	require.NoError(t, err)
	assert.Equal(t, "lmx_reg_test_secret", keyID)
	assert.Equal(t, "lmx_reg_test_secret", keySecret)

	// User-b cannot reuse user-a's explicit cookie override.
	_, _, err = cb.MintRegistrationKey(context.Background(), "user-b", "Box B")
	require.Error(t, err)

	// WaitWorkerOnline returns error (not nil) when cookie is unavailable,
	// and fails fast on permanent CodeNotFound.
	require.Error(t, cb.WaitWorkerOnline(context.Background(), "user-b", "wrk-1"))
	waitErr := cb.WaitWorkerOnline(context.Background(), "user-a", "wrk-missing")
	require.Error(t, waitErr)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(waitErr))

	mgmt.mu.Lock()
	require.Equal(t, []string{"leapmux_session=trusted-cookie"}, mgmt.mintCookies)
	mgmt.mu.Unlock()

	// RevokeRegistrationKey sends the revocation to the remote Hub.
	require.NoError(t, cb.RevokeRegistrationKey(context.Background(), "user-a", keyID))
	mgmt.mu.Lock()
	assert.Equal(t, []string{keyID}, mgmt.revokedKeys)
	mgmt.mu.Unlock()

	// SetWorkerID persists the link and CheckWorkerExists validates ownership & link.
	mgmt.mu.Lock()
	mgmt.workerOnline["wrk-1"] = true
	mgmt.mu.Unlock()
	require.NoError(t, cb.SetWorkerID(context.Background(), "user-a", hostID, "wrk-1"))
	exists, err := cb.CheckWorkerExists(context.Background(), "user-a", hostID, "wrk-1")
	require.NoError(t, err)
	assert.True(t, exists)
	existsOtherHost, err := cb.CheckWorkerExists(context.Background(), "user-a", "other-host", "wrk-1")
	require.NoError(t, err)
	assert.False(t, existsOtherHost)

	// Disconnect works without a Hub cookie and clears the transient cookie.
	_, err = mgr.DisconnectSshHost(context.Background(), &desktoppb.DisconnectSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: epoch},
		Id:   hostID,
	})
	require.NoError(t, err)

	// ResetSshHosts works WITHOUT a cookie, rotates the epoch, and rejects stale-epoch mutations.
	resetResp, err := mgr.ResetSshHosts(&desktoppb.ResetSshHostsDesktopRequest{
		ExpectedUserId: "user-a",
		ResetEpoch:     epoch,
	})
	require.NoError(t, err)
	newEpoch := resetResp.GetResetEpoch()
	assert.Equal(t, epoch+1, newEpoch)

	// Replaying the already-retired epoch is a no-op that does NOT bump newEpoch.
	replayResp, err := mgr.ResetSshHosts(&desktoppb.ResetSshHostsDesktopRequest{
		ExpectedUserId: "user-a",
		ResetEpoch:     epoch,
	})
	require.NoError(t, err)
	assert.Equal(t, newEpoch, replayResp.GetResetEpoch())

	// Stale-epoch callback SetWorkerID is ignored and does not mutate persisted state.
	require.NoError(t, cb.SetWorkerID(context.Background(), "user-a", hostID, "wrk-stale"))
	listAfterStale, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a"},
	})
	require.NoError(t, err)
	require.Len(t, listAfterStale.GetHosts(), 1)
	assert.Equal(t, "wrk-1", listAfterStale.GetHosts()[0].GetWorkerId(), "stale-epoch SetWorkerID must not overwrite worker_id")

	// Stale epoch is refused on mutations.
	_, err = mgr.DeleteSshHost(context.Background(), &desktoppb.DeleteSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: epoch},
		Id:   hostID,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stale reset_epoch")

	// Delete with deregister_worker=true fails when neither proxy.jar nor explicit cookie is present.
	_, err = mgr.DeleteSshHost(context.Background(), &desktoppb.DeleteSshHostDesktopRequest{
		Auth:             &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a", ResetEpoch: newEpoch},
		Id:               hostID,
		DeregisterWorker: true,
	})
	require.Error(t, err)

	// Authenticating via proxy.jar (production Distributed Desktop path) works with zero HubCookieHeader.
	proxy.client.Jar.SetCookies(proxy.base, []*http.Cookie{{Name: "leapmux_session", Value: "jar-session-tok", Path: "/"}})

	// DeleteSshHost propagates non-NotFound DeregisterWorker errors and preserves the host record.
	mgmt.mu.Lock()
	mgmt.deregisterErr = connect.NewError(connect.CodeInternal, "boom")
	mgmt.mu.Unlock()
	_, err = mgr.DeleteSshHost(context.Background(), &desktoppb.DeleteSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{
			ExpectedUserId: "user-a",
			ResetEpoch:     newEpoch,
		},
		Id:               hostID,
		DeregisterWorker: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "deregister linked worker")
	mgmt.mu.Lock()
	mgmt.deregisterErr = nil
	mgmt.mu.Unlock()

	_, err = mgr.DeleteSshHost(context.Background(), &desktoppb.DeleteSshHostDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{
			ExpectedUserId: "user-a",
			ResetEpoch:     newEpoch,
		},
		Id:               hostID,
		DeregisterWorker: true,
	})
	require.NoError(t, err)

	mgmt.mu.Lock()
	assert.Equal(t, []string{"wrk-1"}, mgmt.deregisterCalls)
	assert.Equal(t, []string{"leapmux_session=jar-session-tok"}, mgmt.deregisterCookie)
	mgmt.mu.Unlock()

	// ResetConnectionSession advances epoch while keeping the Distributed proxy bound,
	// and ListSshHosts marks autoConnectedUsers when a session cookie is present.
	mgr.ResetConnectionSession()
	afterAuthReset, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a"},
	})
	require.NoError(t, err)
	assert.Equal(t, newEpoch+1, afterAuthReset.GetResetEpoch())
	mgr.mu.Lock()
	_, autoTriggered := mgr.autoConnectedUsers["user-a"]
	mgr.mu.Unlock()
	assert.True(t, autoTriggered, "ListSshHosts must run auto_connect evaluation once per (epoch, user) when authenticated")
}

func TestAppSshHostsRPCDispatchAndShutdownRefusal(t *testing.T) {
	_, _, proxy := startFakeDistributedHub(t)

	app := NewApp("test-hash")
	app.sshHosts.storeDir = filepath.Join(t.TempDir(), "ssh-hosts")
	app.sshHosts.SetDistributedProxy(proxy)
	t.Cleanup(func() { _ = app.Shutdown() })

	var (
		eventsMu sync.Mutex
		events   []*desktoppb.Event
	)
	app.SetEventSink(func(ev *desktoppb.Event) {
		eventsMu.Lock()
		events = append(events, ev)
		eventsMu.Unlock()
	})

	// Drive RPC dispatch via RPCSession handleRequest directly through an in-memory buffer.
	callRPC := func(req *desktoppb.Request) *desktoppb.Response {
		var out bytes.Buffer
		sess := NewRPCSession(app, bytes.NewReader(nil), &out, nil)
		sess.handleRequest(context.Background(), req, nil)
		frame, err := ReadFrame(&out)
		require.NoError(t, err)
		return frame.GetResponse()
	}

	// 1. ListSshHosts
	listResp := callRPC(&desktoppb.Request{
		Id: 1,
		Method: &desktoppb.Request_ListSshHosts{
			ListSshHosts: &desktoppb.ListSshHostsDesktopRequest{
				Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1"},
			},
		},
	})
	require.Empty(t, listResp.GetError())
	epoch := listResp.GetListSshHosts().GetResetEpoch()
	require.GreaterOrEqual(t, epoch, uint64(1))

	// 2. CreateSshHost
	createResp := callRPC(&desktoppb.Request{
		Id: 2,
		Method: &desktoppb.Request_CreateSshHost{
			CreateSshHost: &desktoppb.CreateSshHostDesktopRequest{
				Auth:   &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Config: &leapmuxv1.SshHostConfig{Target: "rpc-box.example"},
			},
		},
	})
	require.Empty(t, createResp.GetError())
	hostID := createResp.GetCreateSshHost().GetHost().GetId()
	require.NotEmpty(t, hostID)

	// 3. UpdateSshHost
	updateResp := callRPC(&desktoppb.Request{
		Id: 3,
		Method: &desktoppb.Request_UpdateSshHost{
			UpdateSshHost: &desktoppb.UpdateSshHostDesktopRequest{
				Auth:   &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Id:     hostID,
				Config: &leapmuxv1.SshHostConfig{Target: "rpc-box.example", DisplayName: "RPC Box"},
			},
		},
	})
	require.Empty(t, updateResp.GetError())
	assert.Equal(t, "RPC Box", updateResp.GetUpdateSshHost().GetHost().GetConfig().GetDisplayName())

	// 4. DiscoverSshConfigHosts (cookie-free)
	discoverResp := callRPC(&desktoppb.Request{
		Id: 4,
		Method: &desktoppb.Request_DiscoverSshConfigHosts{
			DiscoverSshConfigHosts: &desktoppb.DiscoverSshConfigHostsDesktopRequest{
				Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
			},
		},
	})
	require.Empty(t, discoverResp.GetError())

	// 5. DisconnectSshHost (cookie-free)
	discResp := callRPC(&desktoppb.Request{
		Id: 5,
		Method: &desktoppb.Request_DisconnectSshHost{
			DisconnectSshHost: &desktoppb.DisconnectSshHostDesktopRequest{
				Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Id:   hostID,
			},
		},
	})
	require.Empty(t, discResp.GetError())

	// 6. ConnectSshHost rejects missing cookie cleanly via RPC error
	connResp := callRPC(&desktoppb.Request{
		Id: 6,
		Method: &desktoppb.Request_ConnectSshHost{
			ConnectSshHost: &desktoppb.ConnectSshHostDesktopRequest{
				Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Id:   hostID,
			},
		},
	})
	assert.NotEmpty(t, connResp.GetError())

	// 7. TestSshHost rejects invalid config cleanly via RPC error
	testResp := callRPC(&desktoppb.Request{
		Id: 7,
		Method: &desktoppb.Request_TestSshHost{
			TestSshHost: &desktoppb.TestSshHostDesktopRequest{
				Auth:   &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Config: &leapmuxv1.SshHostConfig{Target: "-bad-option"},
			},
		},
	})
	assert.NotEmpty(t, testResp.GetError())

	// 8. DeleteSshHost (cookie-free when deregister_worker=false)
	delResp := callRPC(&desktoppb.Request{
		Id: 8,
		Method: &desktoppb.Request_DeleteSshHost{
			DeleteSshHost: &desktoppb.DeleteSshHostDesktopRequest{
				Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1", ResetEpoch: epoch},
				Id:   hostID,
			},
		},
	})
	require.Empty(t, delResp.GetError())

	// 9. ResetSshHosts (cookie-free)
	resetResp := callRPC(&desktoppb.Request{
		Id: 9,
		Method: &desktoppb.Request_ResetSshHosts{
			ResetSshHosts: &desktoppb.ResetSshHostsDesktopRequest{
				ExpectedUserId: "u1",
				ResetEpoch:     epoch,
			},
		},
	})
	require.Empty(t, resetResp.GetError())
	assert.Equal(t, epoch+1, resetResp.GetResetSshHosts().GetResetEpoch())

	// Verify SshHostsChangedEvent was emitted on the App event sink.
	eventsMu.Lock()
	foundChanged := false
	for _, ev := range events {
		if ev.GetSshHostsChanged() != nil {
			foundChanged = true
			break
		}
	}
	eventsMu.Unlock()
	assert.True(t, foundChanged, "App must emit SshHostsChangedEvent")

	// After Shutdown begins, new SSH RPCs are refused by a.ops.
	require.NoError(t, app.Shutdown())
	_, err := app.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "u1"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shutting down")
}

func TestDesktopSshManagerConfinesIdentityFileToSSHDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sshDir := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(sshDir, 0o700))

	keyInSSH := filepath.Join(sshDir, "id_desktop")
	require.NoError(t, os.WriteFile(keyInSSH, []byte("key"), 0o600))
	outsideKey := filepath.Join(home, "outside.key")
	require.NoError(t, os.WriteFile(outsideKey, []byte("secret"), 0o600))

	_, _, proxy := startFakeDistributedHub(t)
	mgr := NewDesktopSshManager("")
	require.NotNil(t, mgr.runner)
	assert.True(t, mgr.runner.ConfineIdentityFileToSSHDir, "Desktop Distributed runner must enforce execution-time ~/.ssh confinement")
	mgr.storeDir = filepath.Join(t.TempDir(), "ssh-hosts")
	t.Cleanup(mgr.CloseAll)
	mgr.SetDistributedProxy(proxy)

	listResp, err := mgr.ListSshHosts(&desktoppb.ListSshHostsDesktopRequest{
		Auth: &desktoppb.DesktopSshAuthContext{ExpectedUserId: "user-a"},
	})
	require.NoError(t, err)
	authCtx := &desktoppb.DesktopSshAuthContext{
		ExpectedUserId: "user-a",
		ResetEpoch:     listResp.GetResetEpoch(),
	}

	// CreateSshHost rejects identity_file outside ~/.ssh.
	_, err = mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth:   authCtx,
		Config: &leapmuxv1.SshHostConfig{Target: "box.example", IdentityFile: outsideKey},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside inside")

	// CreateSshHost accepts identity_file inside ~/.ssh.
	created, err := mgr.CreateSshHost(context.Background(), &desktoppb.CreateSshHostDesktopRequest{
		Auth:   authCtx,
		Config: &leapmuxv1.SshHostConfig{Target: "box.example", IdentityFile: keyInSSH},
	})
	require.NoError(t, err)

	// UpdateSshHost rejects identity_file outside ~/.ssh.
	_, err = mgr.UpdateSshHost(context.Background(), &desktoppb.UpdateSshHostDesktopRequest{
		Auth:   authCtx,
		Id:     created.GetHost().GetId(),
		Config: &leapmuxv1.SshHostConfig{Target: "box.example", IdentityFile: outsideKey},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside inside")

	// TestSshHost rejects identity_file outside ~/.ssh.
	_, err = mgr.TestSshHost(context.Background(), &desktoppb.TestSshHostDesktopRequest{
		Auth:   authCtx,
		Config: &leapmuxv1.SshHostConfig{Target: "box.example", IdentityFile: outsideKey},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must reside inside")
}
