package controltest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/sections"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// AccountHub serves the workspaces, the sections, and the account keys of a real Hub over
// an in-memory store. No Worker connects to it. So a test registers each Worker with its
// public keys, and states whether the Hub reports it as online.
type AccountHub struct {
	leapmuxv1connect.UnimplementedWorkerManagementServiceHandler

	URL   string
	Store store.Store

	mu        sync.Mutex
	online    map[string]bool
	calls     []string
	intercept map[string]Interceptor
}

// Interceptor answers a call instead of the Hub. next is the Hub.
type Interceptor func(w http.ResponseWriter, r *http.Request, next http.Handler)

// NewAccountHub starts the Hub. It stops with the test.
func NewAccountHub(t *testing.T) *AccountHub {
	t.Helper()
	h := &AccountHub{Store: hubtestutil.OpenTestStore(t), online: map[string]bool{}, intercept: map[string]Interceptor{}}
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	server := connect.NewServer(authenticateTestUser)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(server, service.NewWorkspaceService(h.Store, noNudges{}).WithBroadcaster(broadcaster))
	leapmuxv1connect.RegisterSectionServiceHandler(server, service.NewSectionService(h.Store).WithBroadcaster(broadcaster))
	leapmuxv1connect.RegisterAccountKeyServiceHandler(server, service.NewAccountKeyService(h.Store, noNudges{}, broadcaster))
	leapmuxv1connect.RegisterWorkerManagementServiceHandler(server, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	h.URL = hubtransporttest.NewServer(t, h.record(mux)).URL
	return h
}

type noNudges struct{}

func (noNudges) NudgeAccountKey(string) {}

func (noNudges) NudgeReconcile(string) {}

const testTokenPrefix = "lmx_test_"

// Token returns the access token of an account that AddUser created.
func Token(userID string) string { return testTokenPrefix + userID }

func authenticateTestUser(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		info, _ := connect.CallInfoForServerContext(ctx)
		raw, _ := strings.CutPrefix(info.RequestHeader().Get("Authorization"), "Bearer "+testTokenPrefix)
		userID, ok := userid.New(raw)
		if !ok {
			return connect.Errorf(connect.CodeUnauthenticated, "no test token")
		}
		return next(auth.WithUser(ctx, &auth.UserInfo{ID: userID}), spec, stream)
	}
}

func (h *AccountHub) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.calls = append(h.calls, r.URL.Path)
		intercept := h.intercept[r.URL.Path]
		h.mu.Unlock()
		if intercept != nil {
			intercept(w, r, next)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Calls returns how many calls of procedure the Hub received.
func (h *AccountHub) Calls(procedure string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(h.calls), func(call string) bool { return call != procedure }))
}

// Intercept makes interceptor answer each later call of procedure. The returned function
// removes it.
func (h *AccountHub) Intercept(procedure string, interceptor Interceptor) (restore func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.intercept[procedure] = interceptor
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.intercept, procedure)
	}
}

// LoseAnswer makes every call of procedure fail for its caller. The Hub still applies each
// one when commit is true. The returned function ends the fault.
func (h *AccountHub) LoseAnswer(procedure string, commit bool) (restore func()) {
	return h.Intercept(procedure, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
		if commit {
			next.ServeHTTP(httptest.NewRecorder(), r)
		}
		http.Error(w, "the answer is lost", http.StatusServiceUnavailable)
	})
}

// AddUser creates an account with its sidebar sections, and returns its ID.
func (h *AccountHub) AddUser(t *testing.T, username string) string {
	t.Helper()
	user := storetest.SeedUser(t, h.Store, username)
	require.NoError(t, sections.InitDefaults(t.Context(), h.Store, ownerOf(t, user.ID)))
	return user.ID
}

func ownerOf(t *testing.T, userID string) userid.UserID {
	t.Helper()
	owner, ok := userid.New(userID)
	require.True(t, ok, "the ID of a user must not be empty")
	return owner
}

// StoreAccountKey gives this computer the key of sealtest for the account userID, as an
// earlier command would. hubDir is <StateDir>/account-keys/<hub>.
func StoreAccountKey(t *testing.T, hubDir, userID string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(hubDir, 0o700))
	key := sealtest.Key()
	data, err := json.Marshal(map[string]any{"keys": []map[string]any{{"epoch": key.GetEpoch(), "material": key.GetKeyMaterial()}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(hubDir, userID+".json"), data, 0o600))
}

// AddWorker registers a Worker of ownerID with keys, and returns its ID.
func (h *AccountHub) AddWorker(t *testing.T, ownerID string, keys *leapmuxv1.WorkerPublicKeys, online bool) string {
	t.Helper()
	workerID := id.Generate()
	require.NoError(t, h.Store.Workers().Create(t.Context(), store.CreateWorkerParams{
		ID: workerID, AuthTokenHash: storetest.FixtureSecretHash(workerID), RegisteredBy: ownerOf(t, ownerID),
		PublicKeys: store.WorkerPublicKeysFromProto(keys),
	}))
	h.mu.Lock()
	defer h.mu.Unlock()
	h.online[workerID] = online
	return workerID
}

func (h *AccountHub) ListWorkers(ctx context.Context, _ *leapmuxv1.ListWorkersRequest) (*leapmuxv1.ListWorkersResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	page, err := h.Store.Workers().ListByUserID(ctx, store.ListWorkersByUserIDParams{RegisteredBy: user.ID, Limit: 100})
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	resp := &leapmuxv1.ListWorkersResponse{Page: &leapmuxv1.PageResponse{}}
	for _, worker := range page.Rows {
		resp.Workers = append(resp.Workers, &leapmuxv1.Worker{Id: worker.ID, Online: h.online[worker.ID]})
	}
	return resp, nil
}

// DeregisterWorker removes a Worker as the Hub does, so the account needs another key.
func (h *AccountHub) DeregisterWorker(ctx context.Context, req *leapmuxv1.DeregisterWorkerRequest) (*leapmuxv1.DeregisterWorkerResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := h.Store.Workers().Deregister(ctx, store.DeregisterWorkerParams{ID: req.GetWorkerId(), RegisteredBy: user.ID})
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
	}
	return &leapmuxv1.DeregisterWorkerResponse{}, nil
}

func (h *AccountHub) GetWorkerPublicKeys(ctx context.Context, req *leapmuxv1.GetWorkerPublicKeysRequest) (*leapmuxv1.GetWorkerPublicKeysResponse, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	worker, err := h.Store.Workers().GetOwned(ctx, store.GetOwnedWorkerParams{UserID: user.ID, WorkerID: req.GetWorkerId()})
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.Errorf(connect.CodeNotFound, "worker not found")
	}
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.GetWorkerPublicKeysResponse{PublicKeys: worker.PublicKeys.Proto()}, nil
}
