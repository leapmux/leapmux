package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/sshworker"
)

type stubWorkerMgmtHandler struct {
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	onlineWorkers map[string]bool
	deregistered  []string
}

func (h *stubWorkerMgmtHandler) GetWorker(_ context.Context, req *leapmuxv1.GetWorkerRequest) (*leapmuxv1.GetWorkerResponse, error) {
	online, ok := h.onlineWorkers[req.GetWorkerId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "worker not found")
	}
	return &leapmuxv1.GetWorkerResponse{
		Worker: &leapmuxv1.Worker{Id: req.GetWorkerId(), Online: online},
	}, nil
}

func (h *stubWorkerMgmtHandler) DeregisterWorker(_ context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
	h.deregistered = append(h.deregistered, req.GetWorkerId())
	delete(h.onlineWorkers, req.GetWorkerId())
	return &leapmuxv1.DeregisterWorkerResponse{}, nil
}

func TestLocalSshManagerDistributedMode(t *testing.T) {
	t.Parallel()

	workerMgmt := &stubWorkerMgmtHandler{
		onlineWorkers: map[string]bool{"wrk-online": true},
	}

	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, workerMgmt)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{
		AccessToken: "tok-1",
		UserID:      "usr-1",
	})
	require.NoError(t, err)

	storePath := filepath.Join(t.TempDir(), "ssh-hosts.json")
	store := NewLocalSshHostStore(storePath)

	// Upsert creates with 0600 permissions and deduplicates canonical targets.
	created, err := store.Upsert(srv.URL, "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box.example",
		DisplayName: "GPU Box",
		Port:        2222,
	})
	require.NoError(t, err)
	require.NotEmpty(t, created.GetId())

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(storePath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	// Case-insensitive host canonical target updates the same row instead of duplicating.
	updated, err := store.Upsert(srv.URL, "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "GPU-BOX.EXAMPLE:2222",
		DisplayName: "GPU Box 2",
	})
	require.NoError(t, err)
	assert.Equal(t, created.GetId(), updated.GetId())
	assert.Equal(t, "GPU Box 2", updated.GetConfig().GetDisplayName())

	// Cross-user isolation.
	otherUserHosts, err := store.List(srv.URL, "usr-2")
	require.NoError(t, err)
	assert.Empty(t, otherUserHosts)

	// Link an already-online Worker and verify StartBridge reuses it without opening SSH.
	require.NoError(t, store.SetWorkerID(srv.URL, "usr-1", created.GetId(), "wrk-online"))
	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)

	listed, err := mgr.List(context.Background())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, listed[0].GetStatus().GetState())

	// ResolveSshHostInSlice resolves by ID, prefix, display name, and target.
	found, amb := ResolveSshHostInSlice(listed, "GPU Box 2")
	require.Nil(t, amb)
	require.NotNil(t, found)
	assert.Equal(t, created.GetId(), found.GetId())

	reused, cleanup, err := mgr.StartBridge(context.Background(), LocalConnectOptions{
		Config: listed[0].GetConfig(),
	}, false)
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	require.NoError(t, cleanup())
	assert.Equal(t, "wrk-online", reused.GetWorkerId())
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, reused.GetStatus().GetState())

	// Remove with deregisterWorker=true deregisters on Hub and deletes local entry.
	err = mgr.Remove(context.Background(), reused, true, false, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"wrk-online"}, workerMgmt.deregistered)
	afterRemove, err := mgr.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, afterRemove)
}

func TestLocalSshManager_DialPipeSkipsHubTransportNewAndResolveAmbiguous(t *testing.T) {
	t.Parallel()

	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	// Deliberately use an invalid HubURL so hubtransport.New would fail if called.
	client := &HubClient{HubURL: "not-a-valid-scheme://invalid", UserID: "usr-1"}
	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)
	mgr.DialPipe = func(context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}

	sup, ownerID, closeEndpoint, err := mgr.newSupervisor(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, "usr-1", ownerID)
	require.NoError(t, sup.Shutdown(t.Context()))
	closeEndpoint()

	// Duplicate exact ID and duplicate canonical target across gateways return ambiguity.
	dupHosts := []*leapmuxv1.SshHost{
		{Id: "h-1", Config: &leapmuxv1.SshHostConfig{Target: "alice@gpu-box"}},
		{Id: "h-2", Config: &leapmuxv1.SshHostConfig{Target: "ssh://alice@GPU-BOX"}},
	}
	found, amb := ResolveSshHostInSlice(dupHosts, "alice@gpu-box")
	assert.Nil(t, found)
	assert.Len(t, amb, 2)

	dupIDs := []*leapmuxv1.SshHost{
		{Id: "same-id", Config: &leapmuxv1.SshHostConfig{Target: "box-a"}},
		{Id: "same-id", Config: &leapmuxv1.SshHostConfig{Target: "box-b"}},
	}
	found, amb = ResolveSshHostInSlice(dupIDs, "same-id")
	assert.Nil(t, found)
	assert.Len(t, amb, 2)
}

func TestLocalSshHostStore_ScopeValidationTrimAndConcurrency(t *testing.T) {
	t.Parallel()

	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))

	// Empty hubOrigin or userID is rejected on mutations and fails closed (empty slice) on List.
	_, err := store.Upsert("", "usr-1", &leapmuxv1.SshHostConfig{Target: "gpu-box"})
	require.Error(t, err)
	_, err = store.Upsert("http://hub.local", "", &leapmuxv1.SshHostConfig{Target: "gpu-box"})
	require.Error(t, err)
	require.Error(t, store.SetWorkerID("http://hub.local", "", "id-1", "wrk-1"))
	_, err = store.Delete("", "usr-1", "id-1")
	require.Error(t, err)

	// Leading/trailing whitespace is trimmed before ValidateConfig runs.
	trimmed, err := store.Upsert("http://hub.local", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "  gpu-trim.example  ",
		DisplayName: "  GPU Trim  ",
		User:        "  alice  ",
	})
	require.NoError(t, err)
	assert.Equal(t, "gpu-trim.example", trimmed.GetConfig().GetTarget())
	assert.Equal(t, "GPU Trim", trimmed.GetConfig().GetDisplayName())
	assert.Equal(t, "alice", trimmed.GetConfig().GetUser())

	// List with empty hubOrigin or empty userID never leaks saved entries.
	emptyHubList, err := store.List("", "usr-1")
	require.NoError(t, err)
	assert.Empty(t, emptyHubList)
	emptyUserList, err := store.List("http://hub.local", "")
	require.NoError(t, err)
	assert.Empty(t, emptyUserList)

	// Concurrent Upserts across multiple users lose zero records.
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			user := "usr-a"
			if idx%2 == 1 {
				user = "usr-b"
			}
			_, upErr := store.Upsert("http://hub.local", user, &leapmuxv1.SshHostConfig{
				Target: "box-" + string(rune('a'+idx)) + ".example",
			})
			assert.NoError(t, upErr)
		}(i)
	}
	wg.Wait()

	listA, err := store.List("http://hub.local", "usr-a")
	require.NoError(t, err)
	listB, err := store.List("http://hub.local", "usr-b")
	require.NoError(t, err)
	assert.Len(t, listA, 3)
	assert.Len(t, listB, 3)
}

func TestLocalSshManager_RemoveDeregistersBeforeStopRemoteAndWaitFailsFast(t *testing.T) {
	t.Parallel()

	workerMgmt := &stubWorkerMgmtHandler{
		onlineWorkers: map[string]bool{"wrk-1": true},
	}
	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, workerMgmt)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok", UserID: "usr-1"})
	require.NoError(t, err)

	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	host, err := store.Upsert(srv.URL, "usr-1", &leapmuxv1.SshHostConfig{Target: "unreachable.invalid"})
	require.NoError(t, err)
	require.NoError(t, store.SetWorkerID(srv.URL, "usr-1", host.GetId(), "wrk-1"))
	host.WorkerId = "wrk-1"

	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)
	mgr.Runner = &sshworker.Runner{SSHBinary: "/nonexistent/leapmux-test-ssh-bin"}

	// Even when stopRemoteWorker fails (missing ssh binary), DeregisterWorker
	// MUST already have executed first so the Hub Worker is deregistered first.
	err = mgr.Remove(t.Context(), host, true, true, false)
	require.Error(t, err)
	assert.Equal(t, []string{"wrk-1"}, workerMgmt.deregistered)

	// LocalSshManager callbacks fail fast on permanent CodeNotFound instead of
	// spinning until context timeout.
	cb := mgr.newRegistrationCallbacks("usr-1")
	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	waitErr := cb.WaitWorkerOnline(waitCtx, "wrk-does-not-exist")
	require.Error(t, waitErr)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(waitErr))
	assert.Less(t, time.Since(start), 2*time.Second, "permanent ConnectRPC error must fail fast")
}

func TestLocalSshManager_StartBridgeRejectsLocalIPCHubWithoutDialPipe(t *testing.T) {
	t.Parallel()

	localURL := "unix:" + filepath.Join(t.TempDir(), "solo.sock")
	client := &HubClient{HubURL: localURL, UserID: "usr-1"}
	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)
	mgr.Runner = &sshworker.Runner{SSHBinary: "/nonexistent/leapmux-test-ssh-bin"}

	_, _, err = mgr.StartBridge(t.Context(), LocalConnectOptions{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "gpu-box",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		},
	}, true)
	require.Error(t, err)
	cliErr := cli.FromError(err)
	assert.Equal(t, cli.CodeUsage, cliErr.Code, "must fail fast with CodeUsage for local-IPC Hub without DialPipe; got %v", err)
	assert.Contains(t, cliErr.Message, "local-IPC Hub")
}

func TestLocalSshManager_ListWithOnlineMapSkipsListWorkers(t *testing.T) {
	t.Parallel()

	listCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok", UserID: "usr-1"})
	require.NoError(t, err)
	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	host, err := store.Upsert(srv.URL, "usr-1", &leapmuxv1.SshHostConfig{Target: "gpu-box"})
	require.NoError(t, err)
	require.NoError(t, store.SetWorkerID(srv.URL, "usr-1", host.GetId(), "wrk-online"))

	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)

	listed, err := mgr.ListWithOnlineMap(t.Context(), map[string]bool{"wrk-online": true})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_CONNECTED, listed[0].GetStatus().GetState())
	assert.Zero(t, listCalls, "pre-fetched online map must skip ListWorkers and GetWorker RPCs")

	offlineListed, err := mgr.ListWithOnlineMap(t.Context(), map[string]bool{})
	require.NoError(t, err)
	require.Len(t, offlineListed, 1)
	assert.Equal(t, leapmuxv1.SshHostState_SSH_HOST_STATE_DISCONNECTED, offlineListed[0].GetStatus().GetState())
	assert.Zero(t, listCalls, "empty non-nil pre-fetched map must still skip ListWorkers RPCs")
}

func TestLocalSshManager_StartBridgeTrustHostKeyRefusesChangedWithoutBypass(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script runs on Unix")
	}
	t.Parallel()

	binDir := t.TempDir()
	sshBin := filepath.Join(binDir, "ssh")
	script := "#!/bin/sh\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$arg\" = \"-G\" ]; then\n" +
		"    printf 'hostname changed.example\\nport 22\\n'\n" +
		"    exit 0\n" +
		"  fi\n" +
		"done\n" +
		"echo '@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@' >&2\n" +
		"echo '@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @' >&2\n" +
		"echo '@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@' >&2\n" +
		"echo 'Host key verification failed.' >&2\n" +
		"exit 255\n"
	testutil.WriteExecutable(t, sshBin, script)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok", UserID: "usr-1"})
	require.NoError(t, err)
	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	mgr, err := NewLocalSshManager(client, store)
	require.NoError(t, err)
	mgr.Runner = &sshworker.Runner{SSHBinary: sshBin}

	host, cleanup, err := mgr.StartBridge(t.Context(), LocalConnectOptions{
		Config: &leapmuxv1.SshHostConfig{
			Target:        "changed.example",
			TransportMode: leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT,
		},
		TrustHostKey: true,
	}, false)
	if cleanup != nil {
		_ = cleanup()
	}
	require.Error(t, err)
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, sshworker.ErrorCodeOf(err))
	assert.Equal(t, leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED, host.GetStatus().GetErrorCode())
}

func TestLocalSshHostStore_PreservesUnixAndHTTPSubpathCase(t *testing.T) {
	t.Parallel()

	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))

	// Local unix: socket paths are case-sensitive and must stay isolated.
	upperSock, err := store.Upsert("unix:/tmp/Hub.sock", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box",
		DisplayName: "Upper Sock",
	})
	require.NoError(t, err)
	lowerSock, err := store.Upsert("unix:/tmp/hub.sock", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box",
		DisplayName: "Lower Sock",
	})
	require.NoError(t, err)
	assert.NotEqual(t, upperSock.GetId(), lowerSock.GetId(), "case-distinct unix socket hubs must not collide")

	upperList, err := store.List("unix:/tmp/Hub.sock", "usr-1")
	require.NoError(t, err)
	require.Len(t, upperList, 1)
	assert.Equal(t, "Upper Sock", upperList[0].GetConfig().GetDisplayName())

	lowerList, err := store.List("unix:/tmp/hub.sock", "usr-1")
	require.NoError(t, err)
	require.Len(t, lowerList, 1)
	assert.Equal(t, "Lower Sock", lowerList[0].GetConfig().GetDisplayName())

	require.NoError(t, store.SetWorkerID("unix:/tmp/Hub.sock", "usr-1", upperSock.GetId(), "wrk-upper"))
	lowerAfterSet, err := store.List("unix:/tmp/hub.sock", "usr-1")
	require.NoError(t, err)
	require.Len(t, lowerAfterSet, 1)
	assert.Empty(t, lowerAfterSet[0].GetWorkerId())

	// HTTP(S) subpaths are case-sensitive and must stay isolated.
	upperPath, err := store.Upsert("https://hub.example/App", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box",
		DisplayName: "Upper App",
	})
	require.NoError(t, err)
	lowerPath, err := store.Upsert("https://hub.example/app", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box",
		DisplayName: "Lower App",
	})
	require.NoError(t, err)
	assert.NotEqual(t, upperPath.GetId(), lowerPath.GetId(), "case-distinct HTTP subpaths must not collide")

	upperPathList, err := store.List("https://hub.example/App", "usr-1")
	require.NoError(t, err)
	require.Len(t, upperPathList, 1)
	assert.Equal(t, "Upper App", upperPathList[0].GetConfig().GetDisplayName())

	lowerPathList, err := store.List("https://hub.example/app", "usr-1")
	require.NoError(t, err)
	require.Len(t, lowerPathList, 1)
	assert.Equal(t, "Lower App", lowerPathList[0].GetConfig().GetDisplayName())

	// Scheme and host remain case-insensitive, and trailing slashes still match.
	matched, err := store.Upsert("HTTPS://HUB.EXAMPLE/App/", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box",
		DisplayName: "Upper App Updated",
	})
	require.NoError(t, err)
	assert.Equal(t, upperPath.GetId(), matched.GetId())

	canonicalList, err := store.List("https://hub.example/App", "usr-1")
	require.NoError(t, err)
	require.Len(t, canonicalList, 1)
	assert.Equal(t, "Upper App Updated", canonicalList[0].GetConfig().GetDisplayName())

	// Deleting one case-distinct socket hub leaves the other intact.
	_, err = store.Delete("unix:/tmp/Hub.sock", "usr-1", upperSock.GetId())
	require.NoError(t, err)
	lowerAfterDelete, err := store.List("unix:/tmp/hub.sock", "usr-1")
	require.NoError(t, err)
	require.Len(t, lowerAfterDelete, 1)
}

type pagedListWorkersStub struct {
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler
	onList func(req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error)
}

func (s *pagedListWorkersStub) ListWorkers(_ context.Context, req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	return s.onList(req)
}

func newListWorkersTestClient(t *testing.T, onList func(req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error)) *HubClient {
	t.Helper()
	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, &pagedListWorkersStub{onList: onList})
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok-1", UserID: "usr-1"})
	require.NoError(t, err)
	return client
}

func TestListWorkersOnlineMap_UsesMaxPageLimitAndGuardsPagination(t *testing.T) {
	t.Parallel()

	t.Run("requests contracts.MaxPageLimit", func(t *testing.T) {
		t.Parallel()
		var gotLimit int32
		client := newListWorkersTestClient(t, func(req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
			gotLimit = req.GetPage().GetLimit()
			return &leapmuxv1.ListWorkersResponse{
				Workers: []*leapmuxv1.Worker{{Id: "wrk-1", Online: true}},
			}, nil
		})

		online, err := listWorkersOnlineMap(t.Context(), client)
		require.NoError(t, err)
		assert.Equal(t, int32(contracts.MaxPageLimit), gotLimit)
		assert.Equal(t, map[string]bool{"wrk-1": true}, online)
	})

	t.Run("stalled cursor returns error at call 2", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		client := newListWorkersTestClient(t, func(req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
			n := calls.Add(1)
			if n > 5 {
				return nil, errors.New("test safety cap exceeded")
			}
			return &leapmuxv1.ListWorkersResponse{
				Workers: []*leapmuxv1.Worker{{Id: fmt.Sprintf("wrk-%d", n), Online: true}},
				Page:    &leapmuxv1.PageResponse{NextCursor: "stuck-cursor"},
			}, nil
		})

		online, err := listWorkersOnlineMap(t.Context(), client)
		require.Error(t, err)
		assert.Nil(t, online)
		assert.Equal(t, int32(2), calls.Load(), "must stop immediately when cursor repeats on call 2")
	})

	t.Run("runaway pagination stops at localSshMaxListPages", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		client := newListWorkersTestClient(t, func(req *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
			n := calls.Add(1)
			if int(n) > localSshMaxListPages+5 {
				return nil, errors.New("test safety cap exceeded")
			}
			return &leapmuxv1.ListWorkersResponse{
				Workers: []*leapmuxv1.Worker{{Id: fmt.Sprintf("wrk-%d", n), Online: true}},
				Page:    &leapmuxv1.PageResponse{NextCursor: fmt.Sprintf("cur-%d", n)},
			}, nil
		})

		online, err := listWorkersOnlineMap(t.Context(), client)
		require.Error(t, err)
		assert.Nil(t, online)
		assert.Equal(t, int32(localSshMaxListPages), calls.Load())
	})
}

func TestLocalSshHostStore_SetDisplayName(t *testing.T) {
	t.Parallel()

	store := NewLocalSshHostStore(filepath.Join(t.TempDir(), "ssh-hosts.json"))
	created, err := store.Upsert("http://hub.local", "usr-1", &leapmuxv1.SshHostConfig{
		Target:      "gpu-box.example",
		DisplayName: "Old Name",
	})
	require.NoError(t, err)

	updated, err := store.SetDisplayName("http://hub.local", "usr-1", created.GetId(), "  New   GPU  ")
	require.NoError(t, err)
	assert.Equal(t, "New GPU", updated.GetConfig().GetDisplayName())

	listed, err := store.List("http://hub.local", "usr-1")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, "New GPU", listed[0].GetConfig().GetDisplayName())

	_, err = store.SetDisplayName("http://hub.local", "usr-1", "unknown-id", "Renamed")
	require.Error(t, err)
	assert.Equal(t, cli.CodeNotFound, cli.FromError(err).Code)

	_, err = store.SetDisplayName("", "usr-1", created.GetId(), "Renamed")
	require.Error(t, err)
	_, err = store.SetDisplayName("http://hub.local", "", created.GetId(), "Renamed")
	require.Error(t, err)
}
