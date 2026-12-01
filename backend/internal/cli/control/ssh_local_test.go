package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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
}

func (h *stubSystemHandler) GetSystemInfo(_ context.Context, _ *leapmuxv1.GetSystemInfoRequest) (*leapmuxv1.GetSystemInfoResponse, error) {
	return &leapmuxv1.GetSystemInfoResponse{SshHostsEnabled: h.sshEnabled}, nil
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
