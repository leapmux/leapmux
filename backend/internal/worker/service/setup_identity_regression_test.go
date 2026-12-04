package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestOrdinarySkillScopeCannotForceAProtectedFileWithoutFileRead(t *testing.T) {
	svc, dispatcher, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	agentGrant := authscope.MustNew(pb.Scope_SCOPE_AGENT_WRITE).Close()
	const name = "leapmux-review"
	install := &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}, SyncNow: true, AutoSync: proto.Bool(true)}
	w := setupDispatch(t, dispatcher, "user-1", agentGrant, rpc.WorkerSystemServiceUpdateWorkerSkillsProcedure, install)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	path := filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md")
	edited := []byte("the owner's local edit\n")
	require.NoError(t, os.WriteFile(path, edited, 0o600))
	overwrite := &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}, SyncNow: true, Force: true}
	w = setupDispatch(t, dispatcher, "user-1", agentGrant, rpc.WorkerSystemServiceUpdateWorkerSkillsProcedure, overwrite)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)
	require.Empty(t, w.responses)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, edited, after)

	withRead := authscope.MustNew(pb.Scope_SCOPE_AGENT_WRITE, pb.Scope_SCOPE_FILE_READ).Close()
	w = setupDispatch(t, dispatcher, "user-1", withRead, rpc.WorkerSystemServiceUpdateWorkerSkillsProcedure, overwrite)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var result pb.UpdateWorkerSkillsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &result))
	require.Empty(t, result.GetFailure())
	require.Len(t, result.GetOutcomes(), 1)
	backup, err := os.ReadFile(result.GetOutcomes()[0].GetBackupPath())
	require.NoError(t, err)
	assert.Equal(t, edited, backup)
}

func TestMalformedSkillPolicyDoesNotHideIndependentSetupAfterRestart(t *testing.T) {
	first, _, _ := setupTestService(t)
	configureSkillFixture(t, first)
	host, err := first.setupForCaller(channel.NewCaller(first.RegisteredBy(), authscope.UnscopedGrant()))
	require.NoError(t, err)
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	intent := &pb.SetupIntent{DestinationId: inventory.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED}
	preview, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	require.Len(t, preview.Changes, 1)
	choice := preview.Changes[0]
	op := uuid.NewString()
	_, err = host.Apply(t.Context(), &pb.ApplySetupRequest{OperationId: op, Intent: intent, ReviewDigest: preview.ReviewDigest, RecoveryScopeId: preview.GetRecoveryScopeId(),
		Approved: []*pb.SetupApproval{{ChangeId: choice.Id, UnitId: choice.UnitId, Precondition: choice.Precondition}},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(first.DataDir, skills.WorkerStateFileName), []byte("{"), 0o600))

	next, dispatcher, _ := setupTestService(t)
	next.HomeDir, next.DataDir, next.WorkerID = first.HomeDir, first.DataDir, first.WorkerID
	next.SetupAccount, next.SetupAuthority = first.SetupAccount, first.SetupAuthority
	next.AcceptSetupIdentity(t.Context(), "user-1")
	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP).Close()
	w := setupDispatch(t, dispatcher, "user-1", grant, rpc.WorkerSystemServiceInspectSetupProcedure, &pb.InspectSetupRequest{})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var current pb.InspectSetupResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &current))
	for _, option := range current.Options {
		if option.Key.GetTool() == pb.SetupTool_SETUP_TOOL_SKILLS {
			assert.False(t, option.Applicable)
			assert.NotEmpty(t, option.Reason)
		}
	}
	w = setupDispatch(t, dispatcher, "user-1", grant, rpc.WorkerSystemServiceGetSetupResultProcedure, &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: op})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
}

func TestSameOwnerReconnectFinishesTheOriginalStartupRefresh(t *testing.T) {
	first, dispatcher, _ := setupTestService(t)
	configureSkillFixture(t, first)
	names := []string{"leapmux", "leapmux-review", "leapmux-handoff"}
	updateWorkerSkillsOK(t, dispatcher, &pb.UpdateWorkerSkillsRequest{AddSkills: names, AutoSync: proto.Bool(true)})
	root := filepath.Join(first.HomeDir, ".agents", "skills")
	for _, name := range names {
		require.NoError(t, os.RemoveAll(filepath.Join(root, name)))
	}

	next, _, _ := setupTestService(t)
	next.HomeDir, next.DataDir, next.WorkerID = first.HomeDir, first.DataDir, first.WorkerID
	next.SetupAccount, next.SetupAuthority = first.SetupAccount, first.SetupAuthority
	parked := make(chan struct{})
	release := make(chan struct{})
	runs := 0
	next.refreshSetupSkills = func(ctx context.Context, host *developertools.Host) error {
		runs++
		if runs != 1 {
			return host.RefreshConfiguredSkills(ctx)
		}
		admissions := 0
		return host.WithAdmission(func(context.Context) (func(), error) {
			admissions++
			if admissions == 3 {
				close(parked)
				<-release
			}
			return func() {}, nil
		}).RefreshConfiguredSkills(ctx)
	}
	next.AcceptSetupIdentity(t.Context(), "user-1")
	ctx := testutil.DeadlineContext(t)
	select {
	case <-parked:
	case <-ctx.Done():
		t.Fatal("the first refresh did not reach its second unit")
	}
	host, err := next.setupForCaller(channel.NewCaller(next.RegisteredBy(), authscope.UnscopedGrant()))
	require.NoError(t, err)
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	next.DisconnectSetup()
	close(release)
	<-next.SetupRefreshDone()
	history, err := host.ListResults(t.Context(), &pb.ListSetupResultsRequest{DestinationId: inventory.DestinationId})
	require.NoError(t, err)
	var operation string
	for _, entry := range history.Results {
		if entry.State == pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED {
			operation = entry.OperationId
		}
	}
	require.NotEmpty(t, operation)
	next.AcceptSetupIdentity(t.Context(), "user-1")
	<-next.SetupRefreshDone()
	for _, name := range names {
		assert.FileExists(t, filepath.Join(root, name, "SKILL.md"))
	}
	result, err := host.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: operation})
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, result.GetReceipt().GetState())
}

func TestAgentResumptionWaitsForInitialSkillPublication(t *testing.T) {
	first, dispatcher, _ := setupTestService(t)
	configureSkillFixture(t, first)
	const name = "leapmux-review"
	updateWorkerSkillsOK(t, dispatcher, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}, AutoSync: proto.Bool(true)})
	dir := filepath.Join(first.HomeDir, ".agents", "skills", name)
	require.NoError(t, os.RemoveAll(dir))

	next, _, _ := setupTestService(t)
	next.HomeDir, next.DataDir, next.WorkerID = first.HomeDir, first.DataDir, first.WorkerID
	next.SetupAccount, next.SetupAuthority = first.SetupAccount, first.SetupAuthority
	started, release := make(chan struct{}), make(chan struct{})
	next.refreshSetupSkills = func(ctx context.Context, host *developertools.Host) error {
		close(started)
		select {
		case <-release:
			return host.RefreshConfiguredSkills(ctx)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	next.AcceptSetupIdentity(t.Context(), "user-1")
	select {
	case <-started:
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the startup refresh did not begin")
	}
	seedOpenAgent(t, next, "restored-after-refresh", true)
	providerBytes := make(chan []byte, 1)
	next.startBackgroundAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		providerBytes <- data
		return map[string]string{}, err
	}
	resume := next.AgentResumer()
	resume.Schedule(t.Context(), []string{"restored-after-refresh"})
	resume.Start(t.Context())
	resume.mu.Lock()
	startedBeforeRefresh := resume.started
	resume.mu.Unlock()
	assert.False(t, startedBeforeRefresh)
	assert.NoFileExists(t, filepath.Join(dir, "SKILL.md"))
	assert.Empty(t, providerBytes)

	close(release)
	<-next.SetupStartupDone()
	require.FileExists(t, filepath.Join(dir, "SKILL.md"))
	resume.Start(t.Context())
	resume.mu.Lock()
	startedAfterRefresh := resume.started
	resume.mu.Unlock()
	assert.True(t, startedAfterRefresh)
	resume.WaitForSweepForTest()
	bundled, ok := skills.Lookup(name)
	require.True(t, ok)
	select {
	case observed := <-providerBytes:
		assert.Equal(t, bundled.Content(), string(observed))
	default:
		t.Fatal("the saved agent was not restored")
	}
}

func TestHubReceiptContinuityRequiresTheSameAuthority(t *testing.T) {
	first, dispatcher, _ := setupTestService(t)
	configureSkillFixture(t, first)
	const name = "leapmux-review"
	updateWorkerSkillsOK(t, dispatcher, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}, AutoSync: proto.Bool(true)})
	originalHost, err := first.setupForCaller(channel.NewCaller(first.RegisteredBy(), authscope.UnscopedGrant()))
	require.NoError(t, err)
	inventory, err := originalHost.Inspect(t.Context(), nil)
	require.NoError(t, err)
	history, err := originalHost.ListResults(t.Context(), &pb.ListSetupResultsRequest{DestinationId: inventory.DestinationId})
	require.NoError(t, err)
	require.NotEmpty(t, history.GetResults())
	id := history.GetResults()[0].GetOperationId()

	dir := filepath.Join(first.HomeDir, ".agents", "skills", name)
	require.NoError(t, os.RemoveAll(dir))
	open := func(authority, url string) *Service {
		t.Helper()
		svc, _, _ := setupTestService(t)
		svc.HomeDir, svc.DataDir, svc.WorkerID = first.HomeDir, first.DataDir, first.WorkerID
		svc.SetupAccount, svc.SetupAuthority = first.SetupAccount, authority
		endpoint, err := hubtransport.New(url)
		require.NoError(t, err)
		svc.HubEndpoint = endpoint
		svc.AcceptSetupIdentity(t.Context(), "user-1")
		<-svc.SetupRefreshDone()
		return svc
	}
	request := &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: id}
	same := open(first.SetupAuthority, "http://127.0.0.1:9011")
	descriptor, online := same.SetupAssociation().Current()
	require.True(t, online)
	assert.Equal(t, "http://127.0.0.1:9011", descriptor.HubURL)
	host, err := same.setupForCaller(channel.NewCaller(same.RegisteredBy(), authscope.UnscopedGrant()))
	require.NoError(t, err)
	_, err = host.Result(t.Context(), request)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dir, "SKILL.md"))

	require.NoError(t, os.RemoveAll(dir))
	distinct := open("separate-authenticated-hub", "http://127.0.0.1:9012")
	host, err = distinct.setupForCaller(channel.NewCaller(distinct.RegisteredBy(), authscope.UnscopedGrant()))
	require.NoError(t, err)
	_, err = host.Result(t.Context(), request)
	require.ErrorIs(t, err, developertools.ErrResultUnavailable)
	assert.NoFileExists(t, filepath.Join(dir, "SKILL.md"))
}
