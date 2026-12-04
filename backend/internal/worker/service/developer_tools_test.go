package service

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func setupDispatch(t *testing.T, d *testServiceDispatcher, who string, scope authscope.ScopeSet, method string, req proto.Message) *testResponseWriter {
	t.Helper()
	raw, err := proto.Marshal(req)
	require.NoError(t, err)
	w := newTestWriter()
	d.DispatchWith(t.Context(), channel.NewCaller(userid.MustNew(who), scope), &pb.InnerRpcRequest{Method: method, Payload: raw}, w)
	return w
}

// Both authorization checks use the same set of populated setup requests.
type setupProcedureRequest struct {
	method  string
	request proto.Message
}

func setupProcedureRequests() []setupProcedureRequest {
	const destination = "destination-1"
	const operation = "efc35ce8-41f4-4dbc-a949-fc945a965276"
	intent := &pb.SetupIntent{DestinationId: destination, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	return []setupProcedureRequest{
		{rpc.WorkerSystemServiceInspectSetupProcedure, &pb.InspectSetupRequest{}},
		{rpc.WorkerSystemServicePreviewSetupProcedure, &pb.PreviewSetupRequest{Intent: intent}},
		{rpc.WorkerSystemServiceApplySetupProcedure, &pb.ApplySetupRequest{Intent: intent, OperationId: operation, ReviewDigest: "review"}},
		{rpc.WorkerSystemServiceGetSetupResultProcedure, &pb.GetSetupResultRequest{DestinationId: destination, OperationId: operation}},
		{rpc.WorkerSystemServiceListSetupResultsProcedure, &pb.ListSetupResultsRequest{DestinationId: destination, Limit: 1}},
		{rpc.WorkerSystemServiceResumeSetupProcedure, &pb.ResumeSetupRequest{DestinationId: destination, OperationId: operation}},
		{rpc.WorkerSystemServiceRetireSetupProcedure, &pb.RetireSetupRequest{DestinationId: destination, OperationId: operation}},
		{rpc.WorkerSystemServiceVerifySetupProcedure, &pb.VerifySetupRequest{DestinationId: destination, OperationId: operation, ResourceId: "shell", ResourceRevision: "revision"}},
	}
}

func TestSetupProceduresRequireTheOwnerAndExplicitPermission(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	full := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP).Close()
	ordinary := authscope.MustNew(pb.Scope_SCOPE_WORKER_READ)
	for _, tc := range setupProcedureRequests() {
		for _, who := range []struct {
			id    string
			grant authscope.ScopeSet
		}{{"user-2", full}, {"user-1", ordinary}} {
			w := setupDispatch(t, d, who.id, who.grant, tc.method, tc.request)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code, tc.method)
		}
	}
	w := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceInspectSetupProcedure, &pb.InspectSetupRequest{})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var inventory pb.InspectSetupResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &inventory))
	assert.Equal(t, svc.HomeDir, inventory.Home)
	denied := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{})
	require.Len(t, denied.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), denied.errors[0].code)
}

func TestSetupHandlersKeepRequestAndResponseContentsOutOfDebugLogs(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	var output testutil.LogBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	skillDir := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")
	require.NoError(t, os.MkdirAll(skillDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("response-sentinel-705"), 0o600))
	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP, pb.Scope_SCOPE_FILE_READ).Close()
	w := setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux"}, Targets: []string{"agents"}})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	require.Contains(t, string(w.responses[0].GetPayload()), "response-sentinel-705")
	w = setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceGetSetupResultProcedure, &pb.GetSetupResultRequest{DestinationId: "request-sentinel-705"})
	require.Len(t, w.errors, 1)
	assert.NotContains(t, output.String(), "request-sentinel-705")
	assert.NotContains(t, output.String(), "response-sentinel-705")
}

func TestVerifiedGreetingRefreshesTheSavedWorkersPolicyOnce(t *testing.T) {
	first, d, _ := setupTestService(t)
	configureSkillFixture(t, first)
	updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{"leapmux-review"}, AutoSync: proto.Bool(true), SyncNow: true})
	dir := filepath.Join(first.HomeDir, ".agents", "skills", "leapmux-review")
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.RemoveAll(dir))
	second, secondDispatcher, _ := setupTestService(t)
	second.HomeDir, second.DataDir, second.WorkerID = first.HomeDir, first.DataDir, first.WorkerID
	second.SetupAccount, second.SetupAuthority = first.SetupAccount, first.SetupAuthority
	second.SyncConfiguredSkills()
	assert.NoFileExists(t, path)
	second.AcceptSetupIdentity(context.Background(), "")
	assert.NoFileExists(t, path)
	second.AcceptSetupIdentity(t.Context(), "user-1")
	<-second.setupRefresh.DoneChan()
	require.FileExists(t, path)
	require.NoError(t, os.RemoveAll(dir))
	second.AcceptSetupIdentity(t.Context(), "user-1")
	<-second.setupRefresh.DoneChan()
	assert.NoFileExists(t, path)
	second.DisconnectSetup()
	second.AcceptSetupIdentity(t.Context(), "user-2")
	<-second.setupRefresh.DoneChan()
	assert.NoFileExists(t, path)
	second.DisconnectSetup()
	second.AcceptSetupIdentity(t.Context(), "user-1")
	<-second.setupRefresh.DoneChan()
	assert.NoFileExists(t, path, "returning to an earlier owner must not silently reactivate its old policy")
	status := getWorkerSkills(t, secondDispatcher)
	assert.True(t, status.GetAutoSync())
	assert.False(t, status.GetStartupUpdatesActive())
	assert.Contains(t, status.GetStartupUpdatesReason(), "suspended")
}

func TestFailedSetupIdentityEvidenceKeepsReplacementOffline(t *testing.T) {
	svc, _, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	previous, ok := svc.SetupAssociation().Current()
	require.True(t, ok)
	require.NoError(t, os.WriteFile(filepath.Join(svc.DataDir, skills.WorkerStateFileName), []byte("{"), 0o600))
	svc.AcceptSetupIdentity(t.Context(), "new-owner")
	_, online := svc.SetupAssociation().Current()
	assert.False(t, online)
	require.NoError(t, os.Remove(filepath.Join(svc.DataDir, skills.WorkerStateFileName)))
	svc.AcceptSetupIdentity(t.Context(), "new-owner")
	current, online := svc.SetupAssociation().Current()
	require.True(t, online)
	assert.Equal(t, "new-owner", current.OwnerID)
	assert.Greater(t, current.Generation, previous.Generation)
}
