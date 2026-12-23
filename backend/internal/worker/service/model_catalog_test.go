package service

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog/modelcatalogtest"
)

func TestModelCatalogRPCs(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupUsageTestService(t)
	// Newer than every catalog that a build embeds.
	published := modelcatalogtest.File(t, "2100-01-01T00:00:00Z", `{"a/b":{}}`, `{}`)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) > 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write(published)
	}))
	t.Cleanup(server.Close)
	svc.ModelCatalog = modelcatalog.NewService(modelcatalog.Config{
		Settings: modelcatalog.Settings{Refresh: true, URL: server.URL},
		Dir:      filepath.Join(t.TempDir(), "model-catalog"),
		Clock:    svc.Clock,
	})
	reader := directOwnerCaller(t, "agent:read")
	writer := directOwnerCaller(t, "agent:read agent:write")
	call := func(caller channel.Caller, procedure string, req, resp proto.Message) {
		t.Helper()
		w := newTestWriter()
		dispatchWithCaller(dispatcher, caller, procedure, req, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), resp))
	}
	get := func(knownVersion string) *leapmuxv1.GetModelCatalogResponse {
		var resp leapmuxv1.GetModelCatalogResponse
		call(reader, leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, &leapmuxv1.GetModelCatalogRequest{KnownVersion: knownVersion}, &resp)
		return &resp
	}

	embedded := get("")
	catalog, err := modelcatalog.Parse(embedded.CatalogJsonGzip)
	require.NoError(t, err)
	assert.Equal(t, catalog.Version(), embedded.Status.Version)
	assert.NotEmpty(t, embedded.Status.UpdatedAt)
	assert.Empty(t, embedded.Status.CheckedAt)
	assert.Empty(t, embedded.Status.RetryAt)
	assert.True(t, embedded.Status.RefreshEnabled)
	assert.Zero(t, requests.Load(), "a read never contacts the server")

	known := get(embedded.Status.Version)
	assert.Empty(t, known.CatalogJsonGzip)
	assert.True(t, proto.Equal(embedded.Status, known.Status))

	// The first check gets the published catalog.
	var refreshed leapmuxv1.RefreshModelCatalogResponse
	call(writer, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, &leapmuxv1.RefreshModelCatalogRequest{}, &refreshed)
	assert.Equal(t, modelcatalogtest.Version, refreshed.Status.Version)
	assert.Equal(t, "2100-01-01T00:00:00.000Z", refreshed.Status.UpdatedAt)
	assert.NotEmpty(t, refreshed.Status.CheckedAt)
	assert.NotEmpty(t, refreshed.Status.RetryAt)
	assert.Equal(t, published, get(embedded.Status.Version).CatalogJsonGzip)

	// A second one is too early, so it returns the same status without a request.
	call(writer, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, &leapmuxv1.RefreshModelCatalogRequest{}, &refreshed)
	assert.Equal(t, int32(1), requests.Load())
	assert.Empty(t, refreshed.Status.LastError)
}

// A process in a tab acts on prompts that it does not control, so it reads the prices and cannot make the Worker contact
// a server. A sign-in without agent:write cannot either.
func TestModelCatalogRefreshNeedsTheSignInOfTheUser(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupUsageTestService(t)
	inTab := channel.LocalIPCCaller(svc.RegisteredBy())
	for name, caller := range map[string]channel.Caller{"a tab": inTab, "agent:read alone": directOwnerCaller(t, "agent:read")} {
		w := newTestWriter()
		dispatchWithCaller(dispatcher, caller, leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, &leapmuxv1.RefreshModelCatalogRequest{}, w)
		require.Len(t, w.errors, 1, name)
		assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code, name)
	}
	w := newTestWriter()
	dispatchWithCaller(dispatcher, inTab, leapmuxv1connect.WorkerPrivateServiceGetModelCatalogProcedure, &leapmuxv1.GetModelCatalogRequest{}, w)
	require.Empty(t, w.errors)
	assert.Len(t, w.responses, 1)
}

func TestModelCatalogRefreshReportsAFailedCheckInItsStatus(t *testing.T) {
	t.Parallel()

	svc, dispatcher := setupUsageTestService(t)
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	svc.ModelCatalog = modelcatalog.NewService(modelcatalog.Config{
		Settings: modelcatalog.Settings{Refresh: true, URL: server.URL},
		Dir:      filepath.Join(t.TempDir(), "model-catalog"),
		Clock:    svc.Clock,
	})
	w := newTestWriter()
	dispatchWithCaller(dispatcher, directOwnerCaller(t, "agent:read agent:write"), leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure, &leapmuxv1.RefreshModelCatalogRequest{}, w)
	require.Empty(t, w.errors)
	var resp leapmuxv1.RefreshModelCatalogResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Contains(t, resp.Status.LastError, "404 Not Found")
	assert.NotEmpty(t, resp.Status.Version)
}
