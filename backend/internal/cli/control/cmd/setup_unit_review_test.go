package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestSetupCLIUsesTheSavedWorkerForAFreshReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX command links")
	}
	local := newSetupFixture(t)
	remote := newSetupFixture(t)
	worker := id.Generate()
	const origin = "https://setup-fixture.example"
	const user = "owner"
	remote.config.WorkerID = worker
	var admit atomic.Bool
	var calls atomic.Int32
	remote.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		if calls.Add(1) > 1 && !admit.Load() {
			return nil, developertools.ErrReviewChanged
		}
		return func() {}, nil
	}
	host := developertools.New(remote.config).ForPrincipal(developertools.Principal{
		Kind: "worker", UserID: user, AuthorityID: origin, WorkerID: worker, PolicyOwnerID: user,
	})
	connectSetupWorker(t, host, worker, user, origin)

	first := local.run("setup", "--worker", worker, "--path", "--yes", "--json")
	require.Contains(t, first.Stdout, "SETUP_RUN_STATE_INTERRUPTED")
	records, err := developertools.New(local.config).ListOutgoing(t.Context(), setupAuthority(origin, user))
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Len(t, records[0].Destinations, 1)
	member := records[0].Destinations[0]
	require.Equal(t, worker, member.WorkerID)
	parent := &pb.GetSetupResultRequest{DestinationId: member.DestinationID, OperationId: member.OperationID}
	result, err := host.Result(t.Context(), parent)
	require.NoError(t, err)
	require.Len(t, result.Receipt.Items, 2)
	item := result.Receipt.Items[0]
	require.True(t, item.CanSupersede)
	require.Len(t, item.Paths, 1)
	require.NoError(t, os.WriteFile(item.Paths[0], []byte("keep the remote command"), 0o600))
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	var revision string
	for _, resource := range inventory.Resources {
		if resource.Id == item.ResourceId {
			revision = resource.Revision
		}
	}
	require.NotEmpty(t, revision)

	admit.Store(true)
	savedRoute := local.run("setup", "repair", "--operation", member.OperationID, "--unit", item.UnitId,
		"--resource", item.ResourceId, "--revision", revision, "--keep", "--yes", "--json")
	require.Equal(t, 0, savedRoute.Code, savedRoute.Stdout+savedRoute.Stderr)
	assert.Contains(t, savedRoute.Stdout, "SETUP_OUTCOME_KEPT")
	assert.Contains(t, savedRoute.Stdout, worker)
	fenced, err := host.Result(t.Context(), parent)
	require.NoError(t, err)
	assert.NotEmpty(t, fenced.Receipt.Items[0].SuccessorOperationId)
	assert.Equal(t, item.UnitId, fenced.Receipt.Items[0].SuccessorUnitId)
	assert.True(t, fenced.Receipt.Items[1].CanSupersede)
	data, err := os.ReadFile(item.Paths[0])
	require.NoError(t, err)
	assert.Equal(t, "keep the remote command", string(data))
}

func connectSetupWorker(t *testing.T, host *developertools.Host, worker, user, origin string) {
	t.Helper()
	connectSetupWorkers(t, map[string]*developertools.Host{worker: host}, user, origin)
}

func connectSetupWorkers(t *testing.T, hosts map[string]*developertools.Host, user, origin string) {
	t.Helper()
	var workers []*pb.Worker
	for worker := range hosts {
		workers = append(workers, &pb.Worker{Id: worker, Online: true, RegisteredBy: user})
	}
	slices.SortFunc(workers, func(a, b *pb.Worker) int { return strings.Compare(a.Id, b.Id) })
	peer := startScriptedIPCWithWhoami(t, &scriptedIPC{callInner: func(req *pb.CallInnerRequest) (*pb.InnerRpcResponse, error) {
		method := strings.TrimPrefix(req.Method, "worker.")
		if strings.TrimPrefix(method, "hub.") == rpc.WorkerManagementServiceListWorkersProcedure {
			return marshalReply(t, &pb.ListWorkersResponse{Workers: workers}), nil
		}
		host := hosts[req.TargetWorkerId]
		if host == nil {
			return nil, connect.NewError(connect.CodeNotFound, fmt.Sprintf("unexpected Worker %q", req.TargetWorkerId))
		}
		ctx := t.Context()
		var out proto.Message
		var err error
		switch method {
		case rpc.WorkerSystemServiceInspectSetupProcedure:
			out, err = host.Inspect(ctx, nil)
		case rpc.WorkerSystemServicePreviewSetupProcedure:
			var q pb.PreviewSetupRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = host.Preview(ctx, &q)
			}
		case rpc.WorkerSystemServiceApplySetupProcedure:
			var q pb.ApplySetupRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = host.Apply(ctx, &q)
			}
		case rpc.WorkerSystemServiceListSetupResultsProcedure:
			var q pb.ListSetupResultsRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = host.ListResults(ctx, &q)
			}
		case rpc.WorkerSystemServiceGetSetupResultProcedure:
			var q pb.GetSetupResultRequest
			if err = proto.Unmarshal(req.Payload, &q); err == nil {
				out, err = host.Result(ctx, &q)
			}
		default:
			return nil, connect.NewError(connect.CodeUnimplemented, fmt.Sprintf("unexpected setup request %q", method))
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		return marshalReply(t, out), nil
	}}, &pb.WhoamiResponse{UserId: user, HubUrl: origin})
	t.Setenv("LEAPMUX_CONTROL_SOCK", peer.SocketURL)
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "ipc-token")
}

func TestSetupCLIReviewsAStartupMarkerWithoutAPublicPayloadRepair(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture checks the POSIX account store")
	}
	local := newSetupFixture(t)
	remote := newSetupFixture(t)
	worker := id.Generate()
	const origin = "https://setup-marker-fixture.example"
	const user = "owner"
	const name = "leapmux-review"
	remote.config.WorkerID = worker
	remote.config.PolicyDirectory = filepath.Join(remote.home, "worker")
	require.NoError(t, os.Mkdir(remote.config.PolicyDirectory, 0o700))
	store, err := developertools.PolicyStoreIdentity(remote.config.PolicyDirectory)
	require.NoError(t, err)

	var refuse atomic.Bool
	var interrupted *pb.SetupJournal
	remote.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		if refuse.Load() {
			root := filepath.Join(remote.home, ".local", "state", "leapmux", "developer-tools", "cli-fixture", "operations")
			journals, err := filepath.Glob(filepath.Join(root, "*", "*.pb"))
			require.NoError(t, err)
			for _, path := range journals {
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				journal := new(pb.SetupJournal)
				require.NoError(t, proto.Unmarshal(data, journal))
				if journal.GetStartupRefresh() != nil {
					interrupted = journal
					return nil, developertools.ErrReviewChanged
				}
			}
		}
		return func() {}, nil
	}
	host := developertools.New(remote.config).ForPrincipal(developertools.Principal{
		Kind: "worker", UserID: user, AuthorityID: origin, WorkerID: worker, PolicyOwnerID: user, PolicyStoreID: store,
	})
	inventory, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	intent := &pb.SetupIntent{
		DestinationId: inventory.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS},
		Changes: []*pb.SetupChoice{
			{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillTarget{SkillTarget: "agents"}}, Selected: true},
			{Key: &pb.SetupKey{Option: &pb.SetupKey_StartupUpdates{StartupUpdates: &pb.SetupUnit{}}}, Selected: true},
		},
	}
	for _, skill := range skills.Names() {
		intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: skill}}, Selected: skill == name})
	}
	first, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	install := &pb.ApplySetupRequest{Intent: intent, ReviewDigest: first.ReviewDigest, OperationId: uuid.NewString()}
	for _, change := range first.Changes {
		if change.Actionable {
			install.Approved = append(install.Approved, &pb.SetupApproval{ChangeId: change.Id, UnitId: change.UnitId, Precondition: change.Precondition})
		}
	}
	require.NotEmpty(t, install.Approved)
	installed, err := host.Apply(t.Context(), install)
	require.NoError(t, err)
	for _, item := range installed.Receipt.Items {
		require.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, item.Outcome, item.Detail)
	}
	dir := filepath.Join(remote.home, ".agents", "skills", name)
	path := filepath.Join(dir, skills.MarkerFileName)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	marker, err := skills.DecodeMarker(raw, name)
	require.NoError(t, err)
	marker.Version = "previous-version"
	raw, err = skills.RecordBytes(marker)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
	policyPath := filepath.Join(remote.config.PolicyDirectory, skills.WorkerStateFileName)
	policy, err := os.ReadFile(policyPath)
	require.NoError(t, err)

	refuse.Store(true)
	require.NoError(t, host.RefreshConfiguredSkills(t.Context()))
	refuse.Store(false)
	require.NotNil(t, interrupted)
	require.Len(t, interrupted.Steps, 1)
	assert.Equal(t, path, interrupted.Steps[0].Path)
	op := interrupted.Receipt.OperationId
	parent := &pb.GetSetupResultRequest{DestinationId: inventory.DestinationId, OperationId: op}
	prior, err := host.Result(t.Context(), parent)
	require.NoError(t, err)
	require.Len(t, prior.Receipt.Items, 1)
	item := prior.Receipt.Items[0]
	require.True(t, item.CanSupersede)
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(status.Resources, func(resource *pb.SetupResource) bool {
		return resource.Id == item.ResourceId
	}))
	connectSetupWorker(t, host, worker, user, origin)
	args := []string{"setup", "repair", "--worker", worker, "--operation", op, "--json"}
	preview := local.run(append(slices.Clone(args), "--dry-run")...)
	require.Equal(t, 0, preview.Code, preview.Stdout+preview.Stderr)
	assert.Contains(t, preview.Stdout, skills.MarkerFileName)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, raw, before)
	result := local.run(append(args, "--unit", item.UnitId, "--yes")...)
	require.Equal(t, 0, result.Code, result.Stdout+result.Stderr)
	assert.Contains(t, result.Stdout, "SETUP_OUTCOME_APPLIED")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	updated, err := skills.DecodeMarker(after, name)
	require.NoError(t, err)
	assert.Equal(t, skills.BundledVersion(), updated.Version)
	assert.Equal(t, marker.Files, updated.Files)
	policyAfter, err := os.ReadFile(policyPath)
	require.NoError(t, err)
	assert.Equal(t, policy, policyAfter)
	prior, err = host.Result(t.Context(), parent)
	require.NoError(t, err)
	assert.NotEmpty(t, prior.Receipt.Items[0].SuccessorOperationId)
}

func TestSetupCLIReopensOnlyTheSelectedUninstallUnit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX completion generator")
	}
	isolateCLIEnv(t)
	f := newSetupFixture(t)
	f.useCompletionShell("fish")
	var interrupted atomic.Bool
	var admissionCalls atomic.Int32
	f.config.AdmitUnit = func(context.Context, developertools.Principal) (func(), error) {
		if interrupted.Load() && admissionCalls.Add(1) > 1 {
			return nil, developertools.ErrReviewChanged
		}
		return func() {}, nil
	}
	installed := f.run("completion", "install", "fish", "--yes")
	require.Zero(t, installed.Code, installed.Stdout+installed.Stderr)
	dir := filepath.Join(f.home, ".config", "fish", "completions")
	primary, wrapper := filepath.Join(dir, "leapmux.fish"), filepath.Join(dir, "lmx.fish")
	primaryBytes, err := os.ReadFile(primary)
	require.NoError(t, err)

	interrupted.Store(true)
	uninstall := f.run("completion", "uninstall", "fish", "--yes", "--json")
	require.Contains(t, uninstall.Stdout, "SETUP_RUN_STATE_INTERRUPTED")
	host := developertools.New(f.config)
	batches, err := host.ListOutgoing(t.Context(), "local")
	require.NoError(t, err)
	var parent developertools.OutgoingDestination
	for _, batch := range batches {
		for _, member := range batch.Destinations {
			result, err := host.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: member.DestinationID, OperationId: member.OperationID})
			require.NoError(t, err)
			if result.Receipt.RequestedMode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION {
				parent = member
			}
		}
	}
	require.NotEmpty(t, parent.OperationID)
	resultRequest := &pb.GetSetupResultRequest{DestinationId: parent.DestinationID, OperationId: parent.OperationID}
	parentResult, err := host.Result(t.Context(), resultRequest)
	require.NoError(t, err)
	unitFor := func(path string) *pb.SetupResultItem {
		t.Helper()
		i := slices.IndexFunc(parentResult.Receipt.Items, func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, path) })
		require.NotEqual(t, -1, i)
		item := parentResult.Receipt.Items[i]
		require.True(t, item.CanSupersede)
		return item
	}
	repairFor := func(item *pb.SetupResultItem) []string {
		return []string{"setup", "repair", "--operation", parent.OperationID, "--unit", item.UnitId, "--json"}
	}
	primaryRepair := repairFor(unitFor(primary))
	blocked := f.run(append(slices.Clone(primaryRepair), "--dry-run")...)
	require.Equal(t, cli.ExitFailure, blocked.Code, blocked.Stdout+blocked.Stderr)
	assert.Contains(t, blocked.Stdout, "Remove the fish completion wrapper")
	require.FileExists(t, primary)
	require.FileExists(t, wrapper)

	item := unitFor(wrapper)
	repair := repairFor(item)
	review := f.run(append(slices.Clone(repair), "--dry-run")...)
	require.Zero(t, review.Code, review.Stdout+review.Stderr)
	var reviewed struct {
		Data struct {
			Destinations []struct{ Review json.RawMessage }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(review.Stdout), &reviewed))
	require.Len(t, reviewed.Data.Destinations, 1)
	preview := new(pb.PreviewSetupResponse)
	require.NoError(t, protojson.Unmarshal(reviewed.Data.Destinations[0].Review, preview))
	require.Len(t, preview.Changes, 1)
	change := preview.Changes[0]
	assert.Equal(t, pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, change.Action)
	assert.Equal(t, item.UnitId, change.UnitId)
	assert.Equal(t, []string{wrapper}, change.Paths)
	assert.True(t, change.Actionable)
	require.FileExists(t, wrapper)
	unapproved := f.run(repair...)
	require.NotZero(t, unapproved.Code, unapproved.Stdout+unapproved.Stderr)
	require.FileExists(t, wrapper)

	interrupted.Store(false)
	applied := f.run(append(slices.Clone(repair), "--yes")...)
	require.Zero(t, applied.Code, applied.Stdout+applied.Stderr)
	assert.NoFileExists(t, wrapper)
	content, err := os.ReadFile(primary)
	require.NoError(t, err)
	assert.Equal(t, primaryBytes, content)
	after, err := host.Result(t.Context(), resultRequest)
	require.NoError(t, err)
	for _, remaining := range after.Receipt.Items {
		switch {
		case slices.Contains(remaining.Paths, wrapper):
			assert.NotEmpty(t, remaining.SuccessorOperationId)
		case slices.Contains(remaining.Paths, primary):
			assert.True(t, remaining.CanSupersede)
		}
	}

	primaryApplied := f.run(append(primaryRepair, "--yes")...)
	require.Equal(t, cli.ExitOK, primaryApplied.Code, primaryApplied.Stdout+primaryApplied.Stderr)
	assert.NoFileExists(t, primary)

}

func TestMarkerReviewKeepsOnlyTheTypedPredecessor(t *testing.T) {
	const unit = "held-unit"
	const resource = "visible-payload"
	key := &pb.SetupKey{Option: &pb.SetupKey_SkillName{SkillName: "leapmux-review"}}
	receipt := &pb.SetupReceipt{DestinationId: "destination", OperationId: uuid.NewString(), JournalRevision: "r", RequestedMode: pb.SetupMode_SETUP_MODE_CONFIGURE, Items: []*pb.SetupResultItem{
		{UnitId: unit, Key: key, ResourceId: "marker", CanSupersede: true, NextAction: pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER},
		{UnitId: unit, Key: key, ResourceId: resource, Outcome: pb.SetupOutcome_SETUP_OUTCOME_APPLIED},
	}}
	status := &pb.InspectSetupResponse{DestinationId: receipt.DestinationId, Resources: []*pb.SetupResource{{Id: resource, Key: key, Revision: "visible", State: pb.SetupState_SETUP_STATE_OUTDATED}}}
	intent := &pb.SetupIntent{DestinationId: receipt.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE}
	require.NoError(t, selectReviewedUnit(intent, status, receipt, unit))
	expected := &pb.SetupIntent{DestinationId: receipt.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Predecessors: []*pb.SetupPredecessor{
		{OperationId: receipt.OperationId, UnitId: unit, JournalRevision: receipt.JournalRevision},
	}}
	require.True(t, proto.Equal(expected, intent), "marker review broadened: %s", intent)
	broad := &pb.SetupIntent{DestinationId: receipt.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Repairs: []*pb.SetupRepair{{ResourceId: resource, Revision: "visible", Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}}}
	require.ErrorContains(t, selectReviewedUnit(broad, status, receipt, unit), "marker")
}
