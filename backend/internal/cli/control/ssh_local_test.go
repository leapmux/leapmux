package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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

type stubSystemHandler struct {
	leapmuxv1connect.UnimplementedSystemServiceHandler
	sshEnabled bool
	soloAccess leapmuxv1.SoloAccess
}

func (h *stubSystemHandler) GetSystemInfo(_ context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	return &leapmuxv1.GetSystemInfoResponse{
		SshHostsEnabled: h.sshEnabled,
		SoloAccess:      h.soloAccess,
	}, nil
}

type stubAuthHandler struct {
	leapmuxv1connect.UnimplementedAuthServiceHandler
	isAdmin bool
	calls   int
}

func (h *stubAuthHandler) GetCurrentUser(_ context.Context, _ *leapmuxv1.GetCurrentUserRequest) (*leapmuxv1.GetCurrentUserResponse, error) {
	h.calls++
	return &leapmuxv1.GetCurrentUserResponse{
		SessionReport: &leapmuxv1.SessionReport{
			User: &leapmuxv1.User{Id: "usr-1", Username: "alice", IsAdmin: h.isAdmin},
		},
	}, nil
}

func TestLocalSshManagerDistributedMode(t *testing.T) {
	t.Parallel()

	workerMgmt := &stubWorkerMgmtHandler{
		onlineWorkers: map[string]bool{"wrk-online": true},
	}
	sysHandler := &stubSystemHandler{sshEnabled: false}

	rpcServer := connect.NewServer()
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(rpcServer, workerMgmt)
	leapmuxv1connect.RegisterSystemServiceHandler(rpcServer, sysHandler)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := newHubClient(srv.URL, &CredentialFile{
		AccessToken: "tok-1",
		UserID:      "usr-1",
	})
	require.NoError(t, err)
	require.NotNil(t, client.StreamHTTPClient)
	require.NotNil(t, client.SshHostServiceLong())

	enabled, err := HubSshEnabled(context.Background(), client)
	require.NoError(t, err)
	assert.False(t, enabled)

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
	require.NoError(t, mgr.Remove(context.Background(), reused, true, false))
	assert.Equal(t, []string{"wrk-online"}, workerMgmt.deregistered)
	afterRemove, err := mgr.List(context.Background())
	require.NoError(t, err)
	assert.Empty(t, afterRemove)
}

func TestHubSshEnabled_MultiUserChecksAdminRole(t *testing.T) {
	t.Parallel()

	t.Run("solo hub enables SSH without calling AuthService", func(t *testing.T) {
		t.Parallel()
		sysHandler := &stubSystemHandler{
			sshEnabled: true,
			soloAccess: leapmuxv1.SoloAccess_SOLO_ACCESS_CREDENTIAL_FREE,
		}
		authHandler := &stubAuthHandler{isAdmin: false}
		rpcServer := connect.NewServer()
		leapmuxv1connect.RegisterSystemServiceHandler(rpcServer, sysHandler)
		leapmuxv1connect.RegisterAuthServiceHandler(rpcServer, authHandler)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, rpcServer)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok", UserID: "usr-1"})
		require.NoError(t, err)

		enabled, err := HubSshEnabled(t.Context(), client)
		require.NoError(t, err)
		assert.True(t, enabled)
		assert.Zero(t, authHandler.calls)
	})

	t.Run("multi-user hub enables Hub SSH only for admins", func(t *testing.T) {
		t.Parallel()
		sysHandler := &stubSystemHandler{
			sshEnabled: true,
			soloAccess: leapmuxv1.SoloAccess_SOLO_ACCESS_UNSPECIFIED,
		}
		authHandler := &stubAuthHandler{isAdmin: false}
		rpcServer := connect.NewServer()
		leapmuxv1connect.RegisterSystemServiceHandler(rpcServer, sysHandler)
		leapmuxv1connect.RegisterAuthServiceHandler(rpcServer, authHandler)
		mux := http.NewServeMux()
		connecthttp.Mount(mux, rpcServer)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		client, err := newHubClient(srv.URL, &CredentialFile{AccessToken: "tok", UserID: "usr-1"})
		require.NoError(t, err)

		enabled, err := HubSshEnabled(t.Context(), client)
		require.NoError(t, err)
		assert.False(t, enabled, "non-admin on multi-user Hub must use local Distributed SSH path")

		authHandler.isAdmin = true
		enabled, err = HubSshEnabled(t.Context(), client)
		require.NoError(t, err)
		assert.True(t, enabled, "admin on multi-user Hub with --ssh-enabled uses Hub SSH")
	})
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
	err = mgr.Remove(t.Context(), host, true, true)
	require.Error(t, err)
	assert.Equal(t, []string{"wrk-1"}, workerMgmt.deregistered)

	// LocalSshManager callbacks fail fast on permanent CodeNotFound instead of
	// spinning until context timeout.
	cb := mgr.newRegistrationCallbacks("usr-1")
	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	waitErr := cb.WaitWorkerOnline(waitCtx, "usr-1", "wrk-does-not-exist")
	require.Error(t, waitErr)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(waitErr))
	assert.Less(t, time.Since(start), 2*time.Second, "permanent ConnectRPC error must fail fast")
}
