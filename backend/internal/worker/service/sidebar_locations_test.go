package service

import (
	"crypto/sha256"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func TestResolveSidebarLocations(t *testing.T) {
	t.Parallel()
	const method = rpc.WorkerPrivateServiceResolveSidebarLocationsProcedure
	file := withDatabasePath(filepath.Join(t.TempDir(), "worker.db"))
	svc, d, _ := setupTestService(t, file)
	repo := initRepo(t)
	checkout := &pb.SidebarLocationKey{Path: repo, Checkout: true}
	request := &pb.ResolveSidebarLocationsRequest{WorkspaceId: "workspace", Locations: []*pb.SidebarLocationKey{
		checkout, {Path: repo}, {Path: filepath.Join(repo, "private", "a", "same")}, {Path: filepath.Join(repo, "private", "b", "same")}, checkout,
		{Path: repo + string(filepath.Separator) + ".", Checkout: true},
	}}
	resolve := func(req *pb.ResolveSidebarLocationsRequest) [][]byte {
		t.Helper()
		w := newTestWriter()
		dispatch(d, method, req, w)
		requireNoRejection(t, w)
		var result pb.ResolveSidebarLocationsResponse
		require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &result))
		require.Len(t, result.LocationIds, len(req.Locations))
		for _, key := range result.LocationIds {
			require.Len(t, key, sha256.Size)
		}
		return result.LocationIds
	}
	original := resolve(request)
	require.Equal(t, original[0], original[4])
	require.Equal(t, original[0], original[5])
	for i, key := range original[:4] {
		require.NotContains(t, original[:i], key)
	}
	run(t, repo, "git", "checkout", "-b", "other")
	require.Equal(t, original, resolve(request))
	require.NoError(t, svc.DB.Close())
	svc, d, _ = setupTestService(t, file)
	require.Equal(t, original, resolve(request))
	other := proto.CloneOf(request)
	other.WorkspaceId = "second"
	require.NotEqual(t, original[0], resolve(other)[0])
	svc.WorkerID = "another"
	require.NotEqual(t, original[0], resolve(request)[0])
	batch := &pb.ResolveSidebarLocationsRequest{WorkspaceId: "workspace", Locations: make([]*pb.SidebarLocationKey, contracts.MaxArtifactBatch)}
	for i := range batch.Locations {
		batch.Locations[i] = checkout
	}
	resolve(batch)
	direct := browserUserCaller()
	denied := func(caller channel.Caller, req *pb.ResolveSidebarLocationsRequest, code codes.Code) {
		t.Helper()
		w := newTestWriter()
		dispatchBrowserCaller(d, caller, method, req, w)
		failure := requireRejection(t, w, code)
		require.Empty(t, w.responsesSnapshot())
		require.NotContains(t, failure.message, repo)
		require.NotContains(t, failure.message, "private")
	}
	batch.Locations = append(batch.Locations, checkout)
	denied(direct, batch, codes.InvalidArgument)
	denied(direct, &pb.ResolveSidebarLocationsRequest{WorkspaceId: "workspace"}, codes.InvalidArgument)
	denied(direct, &pb.ResolveSidebarLocationsRequest{Locations: request.Locations}, codes.InvalidArgument)
	for _, path := range []string{"", "private/relative", repo + "\x00private"} {
		denied(direct, &pb.ResolveSidebarLocationsRequest{WorkspaceId: "workspace", Locations: []*pb.SidebarLocationKey{checkout, {Path: path}}}, codes.InvalidArgument)
	}
	invalid := proto.CloneOf(request)
	invalid.Locations[1].Path = repo + string([]byte{255})
	w := newTestWriter()
	svc.resolveSidebarLocations(t.Context(), direct, invalid, w)
	requireRejection(t, w, codes.InvalidArgument)
	require.Empty(t, w.responsesSnapshot())
	grant := authscope.MustNew(pb.Scope_SCOPE_FILE_READ)
	for _, caller := range []channel.Caller{
		channel.NewCaller(userid.UserID{}, grant),
		channel.NewCaller(userid.MustNew("other"), grant),
		channel.NewCaller(direct.UserID, authscope.MustNew(pb.Scope_SCOPE_WORKSPACE_READ)),
		channel.LocalIPCCaller(direct.UserID),
		{UserID: direct.UserID, Scopes: grant, Origin: channel.CallerOriginRelay, RelayWorkerID: "sibling", SourceTabID: "tab"},
	} {
		denied(caller, request, codes.PermissionDenied)
	}
	svc.WorkerID = ""
	denied(direct, request, codes.FailedPrecondition)
	svc.WorkerID = "worker"
	require.NoError(t, svc.DB.Close())
	denied(direct, request, codes.Internal)
}
