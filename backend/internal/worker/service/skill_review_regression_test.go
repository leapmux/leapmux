package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestWorkerSkillReviewDisplaysMalformedTextAndBacksUpOriginalBytes(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const name = "leapmux-review"
	updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}})
	path := filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md")
	original := []byte("edited \xff instructions\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))

	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP, pb.Scope_SCOPE_FILE_READ).Close()
	w := setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceInspectSetupProcedure, &pb.InspectSetupRequest{})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var scan pb.InspectSetupResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &scan))
	index := slices.IndexFunc(scan.Resources, func(r *pb.SetupResource) bool { return r.Path == path })
	require.NotEqual(t, -1, index)
	resource := scan.Resources[index]
	intent := &pb.SetupIntent{DestinationId: scan.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, CompareResourceIds: []string{resource.Id}}
	preview := func() *pb.PreviewSetupResponse {
		t.Helper()
		w := setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServicePreviewSetupProcedure, &pb.PreviewSetupRequest{Intent: intent})
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var plan pb.PreviewSetupResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &plan))
		index := slices.IndexFunc(plan.Changes, func(c *pb.SetupChange) bool { return c.ResourceId == resource.Id })
		require.NotEqual(t, -1, index)
		assert.Contains(t, plan.Changes[index].Diff, "-edited � instructions")
		assert.False(t, plan.Changes[index].DiffTruncated)
		return &plan
	}
	preview()

	intent.CompareResourceIds = nil
	intent.Repairs = []*pb.SetupRepair{{ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}}
	plan := preview()
	apply := &pb.ApplySetupRequest{OperationId: uuid.NewString(), Intent: intent, ReviewDigest: plan.ReviewDigest, RecoveryScopeId: plan.GetRecoveryScopeId()}
	for _, change := range plan.Changes {
		if change.Actionable {
			apply.Approved = append(apply.Approved, &pb.SetupApproval{ChangeId: change.Id, UnitId: change.UnitId, Precondition: change.Precondition})
		}
	}
	w = setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceApplySetupProcedure, apply)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var applied pb.ApplySetupResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &applied))
	index = slices.IndexFunc(applied.GetReceipt().GetItems(), func(item *pb.SetupResultItem) bool { return item.ResourceId == resource.Id })
	require.NotEqual(t, -1, index)
	backup, err := os.ReadFile(applied.GetReceipt().GetItems()[index].GetBackupPath())
	require.NoError(t, err)
	assert.Equal(t, original, backup)
}

func TestWorkerSkillDefaultDiffRequiresTheConfiguredRoot(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const name = "leapmux-review"
	installed := updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}})
	root := installed.GetState().GetPrimarySkillsDir()
	dir := filepath.Join(root, name)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("configured edit\n"), 0o600))

	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP, pb.Scope_SCOPE_FILE_READ).Close()
	diff := func(targets ...string) *testResponseWriter {
		t.Helper()
		return setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{
			Targets: targets, SkillNames: []string{name},
		})
	}
	w := diff()
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	assert.Contains(t, string(w.responses[0].GetPayload()), "configured edit")

	require.NoError(t, os.Rename(root, root+".old"))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("replacement edit\n"), 0o600))
	row := findSkillStatus(t, getWorkerSkills(t, d), name)
	require.Equal(t, string(skills.StateNeedsReview), row.GetState())

	w = diff()
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Aborted), w.errors[0].code)
	assert.Empty(t, w.responses)
	w = diff("agents")
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	assert.Contains(t, string(w.responses[0].GetPayload()), "replacement edit")
}

func TestWorkerSkillStatusDescribesTheInspectedTargets(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	t.Setenv("CLAUDE_CONFIG_DIR", "relative-config")
	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP, pb.Scope_SCOPE_FILE_READ).Close()
	w := setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceGetWorkerSkillsProcedure, &pb.GetWorkerSkillsRequest{Targets: []string{"claude"}})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var status pb.GetWorkerSkillsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &status))
	assert.Equal(t, []string{"claude"}, status.Targets)
	assert.Equal(t, []string{"agents"}, status.ConfiguredTargets)
	row := findSkillStatus(t, &status, "leapmux-review")
	assert.Equal(t, string(skills.StateNeedsReview), row.GetState())
	require.Len(t, row.GetTargets(), 1)
	assert.Equal(t, "claude", row.GetTargets()[0].GetTarget())
	assert.Contains(t, row.GetTargets()[0].GetReason(), "CLAUDE_CONFIG_DIR must specify an absolute")
	w = setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{Targets: []string{"claude"}})
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestWorkerSkillDiffKeepsValidTextAfterMalformedBytes(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const name = "leapmux-review"
	dir := filepath.Join(svc.HomeDir, ".agents", "skills", name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	content := "damaged byte \xff\nkeep this later line\n" + strings.Repeat(strings.Repeat("x", 150)+"\n", 500)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600))
	grant := authscope.MustNew(pb.Scope_SCOPE_WORKER_SETUP, pb.Scope_SCOPE_FILE_READ).Close()
	w := setupDispatch(t, d, "user-1", grant, rpc.WorkerSystemServiceDiffWorkerSkillsProcedure, &pb.DiffWorkerSkillsRequest{Targets: []string{"agents"}, SkillNames: []string{name}})
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var result pb.DiffWorkerSkillsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &result))
	require.Len(t, result.GetResults(), 1)
	files := result.GetResults()[0].GetFiles()
	index := slices.IndexFunc(files, func(f *pb.SetupSkillFileDiff) bool { return f.GetRelativeFile() == "SKILL.md" })
	require.NotEqual(t, -1, index)
	file := files[index]
	assert.True(t, file.Truncated)
	assert.True(t, utf8.ValidString(file.UnifiedDiff))
	assert.LessOrEqual(t, len(file.UnifiedDiff), 64<<10)
	assert.Contains(t, file.UnifiedDiff, "keep this later line")
}

func TestWorkerSkillFixtureUsesItsOwnClaudeDirectory(t *testing.T) {
	configured, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("CLAUDE_CONFIG_DIR", configured)
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	result := updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{Targets: []string{"claude"}, AddSkills: []string{"leapmux-review"}})
	require.Empty(t, result.GetFailure())
	require.Len(t, result.GetOutcomes(), 1)
	path := filepath.Join(svc.HomeDir, ".claude", "skills", "leapmux-review", "SKILL.md")
	assert.Equal(t, path, result.GetOutcomes()[0].GetPath())
	assert.FileExists(t, path)
	assert.NoDirExists(t, filepath.Join(configured, "skills"))
}

func TestWorkerSkillCommandCanRemoveTheLastConfiguredRoot(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const name = "leapmux-review"
	updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{AddSkills: []string{name}, AutoSync: proto.Bool(true)})
	other := filepath.Join(svc.HomeDir, ".claude", "skills", name)
	require.NoError(t, os.MkdirAll(other, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(other, "SKILL.md"), []byte("other copy"), 0o600))

	removed := updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{RemoveTargets: []string{"agents"}})
	require.Empty(t, removed.GetFailure())
	assert.Empty(t, removed.GetState().GetTargets())
	assert.True(t, findSkillStatus(t, removed.GetState(), name).GetEnabled())
	assert.NoFileExists(t, filepath.Join(svc.HomeDir, ".agents", "skills", name, "SKILL.md"))
	data, err := os.ReadFile(filepath.Join(other, "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, "other copy", string(data))

	restarted, dispatcher, _ := setupTestService(t)
	restarted.HomeDir, restarted.DataDir, restarted.WorkerID = svc.HomeDir, svc.DataDir, svc.WorkerID
	restarted.SetupAccount, restarted.SetupAuthority = svc.SetupAccount, svc.SetupAuthority
	restarted.AcceptSetupIdentity(t.Context(), restarted.RegisteredBy().String())
	<-restarted.SetupRefreshDone()
	status := getWorkerSkills(t, dispatcher)
	assert.Empty(t, status.GetConfiguredTargets())
	assert.True(t, findSkillStatus(t, status, name).GetEnabled())
	assert.False(t, status.GetStartupUpdatesActive())
}

func TestWorkerStatusDistinguishesAnUnmanagedSkip(t *testing.T) {
	svc, d, _ := setupTestService(t)
	configureSkillFixture(t, svc)
	const name = "leapmux-review"
	dir := filepath.Join(svc.HomeDir, ".agents", "skills", name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte("unmanaged"), 0o600))
	status := updateWorkerSkillsOK(t, d, &pb.UpdateWorkerSkillsRequest{RemoveSkills: []string{name}})
	require.Len(t, status.GetOutcomes(), 1)
	assert.Equal(t, string(skills.ActionSkippedUnmanaged), status.GetOutcomes()[0].GetAction())
	kept, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "unmanaged", string(kept))
}
