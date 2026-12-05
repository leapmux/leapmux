package service

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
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
	output := testutil.CaptureDefaultLogger(t)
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

func TestWorkerSetupChannelLogsMetadataAndDiagnosticErrors(t *testing.T) {
	svc, _, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	<-svc.SetupRefreshDone()
	const missingPolicyDirectory = "fixture-private-skill-policy"
	svc.DataDir = filepath.Join(svc.DataDir, missingPolicyDirectory)
	const diffContent = "fixture-private-skill-diff"
	skillDir := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")
	require.NoError(t, os.MkdirAll(skillDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(diffContent), 0o600))

	logs := testutil.CaptureDefaultLogger(t)
	dispatcher := channel.NewDispatcher()
	RegisterAll(dispatcher, svc)
	const ordinaryMethod = "OrdinaryErrorProbe"
	const ordinaryDetail = "fixture-ordinary-error"
	dispatcher.Handle(ordinaryMethod, channel.Registration{}, func(_ context.Context, _ channel.Caller, _ *pb.InnerRpcRequest, sender channel.ResponseWriter) {
		_ = sender.SendError(int32(codes.Internal), ordinaryDetail)
	})

	const workerID = "worker-test"
	const channelID = "setup-log-privacy"
	keys := serviceTestKeys(t)
	frames := make(chan *pb.ChannelMessage, 1)
	send := func(request *pb.ConnectRequest) error {
		if frame := request.GetChannelMessageResp(); frame != nil {
			select {
			case frames <- frame:
			case <-t.Context().Done():
				return t.Context().Err()
			}
		}
		return nil
	}
	manager := channel.NewManager(workerID, keys, pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM, send, nil, 0, 0)
	t.Cleanup(manager.CloseAll)
	manager.SetDispatcher(dispatcher)
	publicKey, err := keys.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	handshake, first, err := noiseutil.InitiatorHandshake1(
		workerID,
		pb.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM,
		keys.P521PublicKeyBytes(),
		keys.MlkemPublicKeyBytes(),
		publicKey,
	)
	require.NoError(t, err)
	opened := manager.HandleOpen(&pb.ChannelOpenRequest{
		ChannelId: channelID, UserId: "user-1", HandshakePayload: first,
		MaxMessageSize: uint64(contracts.MaxMessageSize), GrantedScopes: testChannelGrant,
	})
	require.Empty(t, opened.GetError())
	initiator, err := handshake.Finish(opened.GetHandshakePayload())
	require.NoError(t, err)

	call := func(method string, id uint64, message proto.Message) *pb.InnerRpcResponse {
		t.Helper()
		payload, err := proto.Marshal(message)
		require.NoError(t, err)
		encoded, err := proto.Marshal(&pb.InnerMessage{Kind: &pb.InnerMessage_Request{Request: &pb.InnerRpcRequest{Method: method, Payload: payload}}})
		require.NoError(t, err)
		request, err := channelwire.SealChannelMessage(initiator, channelID, id, pb.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, encoded)
		require.NoError(t, err)
		manager.HandleMessage(request)
		select {
		case frame := <-frames:
			require.Equal(t, id, frame.GetCorrelationId())
			plain, err := channelwire.OpenChannelMessage(initiator, frame)
			require.NoError(t, err)
			var envelope pb.InnerMessage
			require.NoError(t, proto.Unmarshal(plain, &envelope))
			require.NotNil(t, envelope.GetResponse())
			return envelope.GetResponse()
		case <-time.After(30 * time.Second):
			t.Fatal("the Worker did not answer the encrypted request")
			return nil
		}
	}

	// The Worker normalizes this spelling before reading the policy, so it
	// distinguishes request logging from an error that contains the path.
	const targetSpelling = "  AGENTS  "
	const getSkillsMethod = rpc.WorkerSystemServiceGetWorkerSkillsProcedure
	setupError := call(getSkillsMethod, 1, &pb.GetWorkerSkillsRequest{Targets: []string{targetSpelling}}).GetError()
	require.Equal(t, int32(codes.Internal), setupError.GetCode())
	require.Contains(t, setupError.GetMessage(), missingPolicyDirectory)
	const diffTargetSpelling = " AgEnTs "
	diffResponse := call(rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, 2, &pb.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux"}, Targets: []string{diffTargetSpelling}})
	require.Nil(t, diffResponse.GetError())
	require.Contains(t, string(diffResponse.GetPayload()), diffContent)
	ordinaryError := call(ordinaryMethod, 3, &pb.PingRequest{}).GetError()
	require.Equal(t, int32(codes.Internal), ordinaryError.GetCode())
	require.Equal(t, ordinaryDetail, ordinaryError.GetMessage())

	logged := logs.String()
	assert.Contains(t, logged, "method="+getSkillsMethod+" code=13")
	assert.Contains(t, logged, missingPolicyDirectory)
	assert.Contains(t, logged, ordinaryDetail)
	assert.NotContains(t, logged, targetSpelling)
	assert.NotContains(t, logged, diffTargetSpelling)
	assert.NotContains(t, logged, diffContent)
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
	// Hold the failed publication before its goroutine finishes. The next
	// greeting must recheck the repaired evidence during that interval.
	failed, release := make(chan struct{}, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	logger := slog.Default()
	slog.SetDefault(slog.New(controlFailureLogObserver{Handler: logger.Handler(), observe: func(record slog.Record) {
		if record.Message == "developer tools registration unavailable" {
			failed <- struct{}{}
			<-release
		}
	}}))
	defer func() {
		unblock()
		<-svc.SetupRefreshDone()
		slog.SetDefault(logger)
	}()
	ctx := t.Context()
	path := filepath.Join(svc.DataDir, skills.WorkerStateFileName)
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	svc.QueueSetupIdentity(ctx, svc.SetupAuthority, "new-owner")
	testutil.Receive(t, failed, "the failed registration")
	_, online := svc.SetupAssociation().Current()
	assert.False(t, online)
	require.NoError(t, os.Remove(path))
	verified := svc.QueueSetupIdentity(ctx, svc.SetupAuthority, "new-owner")
	unblock()
	testutil.Receive(t, verified, "verification of the second greeting")
	current, online := svc.SetupAssociation().Current()
	require.True(t, online)
	assert.Equal(t, "new-owner", current.OwnerID)
	assert.Greater(t, current.Generation, previous.Generation)
}
