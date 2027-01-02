package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/generated/contracts"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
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
	on := true
	return []setupProcedureRequest{
		{rpc.WorkerSystemServiceGetDevtoolsProcedure, &pb.GetDevtoolsRequest{}},
		{rpc.WorkerSystemServiceSetDevtoolsProcedure, &pb.SetDevtoolsRequest{Terminal: &on, DryRun: true}},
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

	// Owner with SCOPE_WORKER_SETUP can inspect developer tools.
	w := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceGetDevtoolsProcedure, &pb.GetDevtoolsRequest{})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp pb.GetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Equal(t, svc.HomeDir, resp.GetStatus().GetHome())

	// Invalid protobuf payload returns InvalidArgument.
	bad := newTestWriter()
	d.DispatchWith(t.Context(), channel.NewCaller(userid.MustNew("user-1"), full), &pb.InnerRpcRequest{
		Method:  rpc.WorkerSystemServiceSetDevtoolsProcedure,
		Payload: []byte{0xff},
	}, bad)
	require.Len(t, bad.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), bad.errors[0].code)

	// DiffWorkerSkills requires SCOPE_FILE_READ, not just SCOPE_WORKER_SETUP.
	denied := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{})
	require.Len(t, denied.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), denied.errors[0].code)

	enabled := true
	set := func(scope authscope.ScopeSet, req *pb.SetDevtoolsRequest) *testResponseWriter {
		return setupDispatch(t, d, "user-1", scope, rpc.WorkerSystemServiceSetDevtoolsProcedure, req)
	}
	stale := set(full, &pb.SetDevtoolsRequest{Agents: &enabled, ExpectedDestinationId: "wrong"})
	require.Len(t, stale.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), stale.errors[0].code)
	created := set(full, &pb.SetDevtoolsRequest{Agents: &enabled, ExpectedDestinationId: resp.Status.DestinationId})
	require.Empty(t, created.errors)
	for _, name := range []string{"leapmux", "leapmux-help"} {
		require.NoError(t, os.WriteFile(filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md"), []byte("user"), 0o600))
	}
	inspected := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceGetDevtoolsProcedure, &pb.GetDevtoolsRequest{})
	require.NoError(t, proto.Unmarshal(inspected.responses[0].GetPayload(), &resp))
	batch := &pb.SetDevtoolsRequest{}
	for _, note := range resp.Status.Agents.Notes {
		batch.ResolveNoteIds = append(batch.ResolveNoteIds, note.Id)
	}
	require.Len(t, batch.ResolveNoteIds, 2)
	refused := set(ordinary, batch)
	require.Len(t, refused.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), refused.errors[0].code)
	applied := set(full, batch)
	require.Empty(t, applied.errors)
	var result pb.SetDevtoolsResponse
	require.NoError(t, proto.Unmarshal(applied.responses[0].GetPayload(), &result))
	assert.Len(t, result.Changes, 2)
	block := filepath.Join(svc.HomeDir, ".claude", "skills")
	require.NoError(t, os.MkdirAll(filepath.Dir(block), 0o700))
	require.NoError(t, os.WriteFile(block, nil, 0o600))
	partial := set(full, &pb.SetDevtoolsRequest{Agents: &enabled})
	require.Empty(t, partial.errors)
	require.NoError(t, proto.Unmarshal(partial.responses[0].GetPayload(), &result))
	assert.NotEmpty(t, result.ApplyError)
	supplied := &pb.SetDevtoolsResponse{Status: resp.Status, ApplyError: "partial", RestoreFailures: []*pb.SetupRestoreFailure{{SourcePath: "/saved", DestinationPath: "/original"}}}
	writer := newTestWriter()
	setupRPC(svc, func(*devtools.Host, context.Context, *pb.SetDevtoolsRequest) (*pb.SetDevtoolsResponse, error) {
		return supplied, nil
	})(t.Context(), channel.Caller{}, batch, writer)
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &result))
	assert.True(t, proto.Equal(supplied, &result))

	// Ephemeral Worker returns InvalidArgument on SetDevtools.
	svc.WorkerControl.EphemeralSetup = true
	on := true
	eph := setupDispatch(t, d, "user-1", full, rpc.WorkerSystemServiceSetDevtoolsProcedure, &pb.SetDevtoolsRequest{Agents: &on})
	require.Len(t, eph.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), eph.errors[0].code)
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

	w = setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceSetDevtoolsProcedure, &pb.SetDevtoolsRequest{ResolveNoteIds: []string{"request-sentinel-705"}})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	assert.NotContains(t, output.String(), "request-sentinel-705")
	assert.NotContains(t, output.String(), "response-sentinel-705")
}

func TestWorkerSetupChannelLogsMetadataAndDiagnosticErrors(t *testing.T) {
	svc, _, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const diffContent = "fixture-private-skill-diff"
	skillDir := filepath.Join(svc.HomeDir, ".agents", "skills", "leapmux")
	require.NoError(t, os.MkdirAll(skillDir, 0o700))
	// Keep the response larger than one frame even if the bundled skill shrinks.
	localSkill := diffContent + "\n" + strings.Repeat("x", contracts.MaxPlaintextPerChunk)
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(localSkill), 0o600))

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
		ChannelClass: pb.ChannelClass_CHANNEL_CLASS_CONTROL,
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

		ctx := testutil.WallClockContext(t)
		var reply channelwire.ChunkBuffer
		for {
			var frame *pb.ChannelMessage
			select {
			case frame = <-frames:
			case <-ctx.Done():
				t.Fatalf("the Worker did not finish the response to %s", method)
			}
			replyID, chunk, err := channelwire.OpenChannelMessage(initiator, frame)
			require.NoError(t, err)
			require.Equal(t, id, replyID)
			more, valid := channelwire.ChunkContinuation(frame.GetFlags())
			require.True(t, valid, "unexpected frame flags %v", frame.GetFlags())
			_, breached := reply.AppendChunk(chunk, contracts.DefaultMaxReassembledMessageSize)
			require.False(t, breached, "response exceeds the channel message limit")
			if !more {
				break
			}
		}
		var envelope pb.InnerMessage
		require.NoError(t, proto.Unmarshal(reply.Join(), &envelope))
		require.NotNil(t, envelope.GetResponse())
		return envelope.GetResponse()
	}

	const diffTargetSpelling = " AgEnTs "
	diffResponse := call(rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, 1, &pb.DiffWorkerSkillsRequest{SkillNames: []string{"leapmux"}, Targets: []string{diffTargetSpelling}})
	require.Nil(t, diffResponse.GetError())
	require.Greater(t, len(diffResponse.GetPayload()), contracts.MaxPlaintextPerChunk)
	require.Contains(t, string(diffResponse.GetPayload()), diffContent)
	ordinaryError := call(ordinaryMethod, 2, &pb.PingRequest{}).GetError()
	require.Equal(t, int32(codes.Internal), ordinaryError.GetCode())
	require.Equal(t, ordinaryDetail, ordinaryError.GetMessage())

	logged := logs.String()
	assert.Contains(t, logged, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure)
	assert.Contains(t, logged, ordinaryDetail)
	assert.NotContains(t, logged, diffTargetSpelling)
	assert.NotContains(t, logged, diffContent)
}

func TestDevtoolsReadWaitsForStartupRefresh(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		svc := &Service{setupStartupDone: make(chan struct{})}
		svc.setupStartupArmed.Store(true)
		read := setupRPC(svc, func(*devtools.Host, context.Context, *pb.GetDevtoolsRequest) (*pb.GetDevtoolsResponse, error) {
			return &pb.GetDevtoolsResponse{}, nil
		})
		start := func(ctx context.Context) *testResponseWriter {
			w := newTestWriter()
			go read(ctx, channel.Caller{}, &pb.GetDevtoolsRequest{}, w)
			synctest.Wait()
			return w
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		canceled := start(ctx)
		active := start(t.Context())
		assert.Empty(t, active.responses)
		cancel()
		synctest.Wait()
		assert.Empty(t, canceled.responses)
		if assert.Len(t, canceled.errors, 1) {
			assert.Equal(t, int32(codes.Canceled), canceled.errors[0].code)
		}
		close(svc.setupStartupDone)
		synctest.Wait()
		assert.Len(t, active.responses, 1)
	})
}

func TestStartSetupRefresh_ClosesStartupDoneAndRespectsShutdown(t *testing.T) {
	t.Parallel()
	t.Run("unarmed service reports setupStartupReady true immediately", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		assert.True(t, svc.setupStartupReady())
	})

	t.Run("StartSetupRefresh after shuttingDown closes SetupStartupDone immediately", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		svc.Shutdown()
		svc.StartSetupRefresh(t.Context())
		select {
		case <-svc.SetupStartupDone():
		default:
			t.Fatal("SetupStartupDone must close immediately when shuttingDown is already set")
		}
		assert.True(t, svc.setupStartupReady())
	})

	t.Run("startup refresh error still closes SetupStartupDone", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		svc.refreshSetupSkills = func(context.Context, *devtools.Host) error {
			return errors.New("boom")
		}
		svc.StartSetupRefresh(t.Context())
		select {
		case <-svc.SetupStartupDone():
		case <-time.After(30 * time.Second):
			t.Fatal("SetupStartupDone did not close after refresh error")
		}
		assert.True(t, svc.setupStartupReady())
	})

	t.Run("Shutdown cancels startup refresh context", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		entered := make(chan struct{})
		canceled := make(chan struct{})
		svc.refreshSetupSkills = func(ctx context.Context, _ *devtools.Host) error {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		}
		svc.StartSetupRefresh(t.Context())
		<-entered
		svc.Shutdown()
		<-canceled
		<-svc.SetupStartupDone()
	})
}

func TestStartupDevtoolsLogPrivacy(t *testing.T) {
	svc, _, _ := setupTestService(t)
	output := testutil.CaptureDefaultLogger(t)
	svc.refreshSetupSkills = func(context.Context, *devtools.Host) error { return errors.New("/private/sentinel") }
	svc.StartSetupRefresh(t.Context())
	<-svc.SetupStartupDone()
	assert.Contains(t, output.String(), "could not refresh developer tools")
	assert.NotContains(t, output.String(), "/private/sentinel")
}
