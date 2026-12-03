package developertools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func selectOneSkill(a Account, name string, target skills.Target) *pb.SetupIntent {
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}}
	for _, n := range skills.Names() {
		intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: skillKey(n), Selected: n == name})
	}
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: skillTargetKey("agents"), Selected: target == skills.TargetAgents})
	if target != skills.TargetAgents {
		intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: skillTargetKey(string(target)), Selected: true})
	}
	return intent
}
func applySkillSelection(t *testing.T, h *Host, intent *pb.SetupIntent) *pb.ApplySetupResponse {
	t.Helper()
	req, review := reviewedRequest(t, h, intent)
	r, err := h.Apply(t.Context(), req)
	require.NoError(t, err, "%v", review.Notes)
	for _, it := range r.Receipt.Items {
		require.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_FAILED, it.Outcome, "%s: %s", it.Paths, it.Detail)
		require.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, it.Outcome, "%s: %s", it.Paths, it.Detail)
	}
	return r
}
func TestStandaloneSkillSelectionWritesOnlyTheChosenRoot(t *testing.T) {
	h, a := newTestHost(t)
	require.NoError(t, os.Mkdir(filepath.Join(a.Home, ".claude"), 0o700))
	intent := selectOneSkill(a, "leapmux-review", skills.TargetClaude)
	applySkillSelection(t, h, intent)
	path := filepath.Join(a.Home, ".claude", "skills", "leapmux-review", "SKILL.md")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	skill, ok := skills.Lookup("leapmux-review")
	require.True(t, ok)
	assert.Equal(t, skill.Content(), string(data))
	assert.NoDirExists(t, filepath.Join(a.Home, ".agents"))
	state, err := readAccountState(a)
	require.NoError(t, err)
	assert.Equal(t, []string{"claude"}, state.StandaloneSkills.SelectedTargets)
	assert.Empty(t, state.ManagedFiles, "skill markers own their per-file hashes")
	intent.Changes = []*pb.SetupChoice{{Key: skillTargetKey("claude"), Selected: false}, {Key: skillKey("leapmux-review"), Selected: false}}
	applySkillSelection(t, h, intent)
	state, err = readAccountState(a)
	require.NoError(t, err)
	assert.Empty(t, state.StandaloneSkills.SelectedTargets)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, data, after)
}

func boundSkillHost(t *testing.T) (*Host, Account) {
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, "worker")
	require.NoError(t, os.Mkdir(dir, 0o700))
	h.config.PolicyDirectory = dir
	h.config.WorkerID = "worker"
	storeID, err := PolicyStoreIdentity(dir)
	require.NoError(t, err)
	return h.ForPrincipal(Principal{Kind: "worker", UserID: "owner", AuthorityID: "hub", WorkerID: "worker", PolicyOwnerID: "owner", PolicyStoreID: storeID}), a
}

func TestWorkerSkillSelectionPinsRootAndRetainsDeselectedFiles(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, "leapmux-review", skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.True(t, state.AutoSync)
	assert.NotEmpty(t, state.ResolvedRoots[skills.TargetAgents].DirectoryID)
	require.NotNil(t, state.PolicyBinding)
	assert.Equal(t, h.principal.PolicyStoreID, state.PolicyBinding.StoreId)
	intent.Changes = []*pb.SetupChoice{{Key: skillTargetKey("agents"), Selected: false}}
	applySkillSelection(t, h, intent)
	state, err = skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	require.NotNil(t, state.Targets)
	assert.Empty(t, state.Targets)
	assert.Empty(t, state.ResolvedRoots)
	assert.FileExists(t, filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "SKILL.md"))
}

func TestSkillRepairRequiresFileReadBeforeProtectedContent(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, "leapmux-review", skills.TargetAgents)
	applySkillSelection(t, h, intent)
	path := filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte("private edit"), 0o600))
	current, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	i := slices.IndexFunc(current.Resources, func(r *pb.SetupResource) bool { return r.Path == path })
	require.NotEqual(t, -1, i)
	row := current.Resources[i]
	intent = &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Repairs: []*pb.SetupRepair{{ResourceId: row.Id, Revision: row.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE}}}
	_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrFileReadRequired)
	principal := *h.principal
	principal.CanReadFiles = true
	authorized := h.ForPrincipal(principal)
	req, _ := reviewedRequest(t, authorized, intent)
	_, err = h.Apply(t.Context(), req)
	require.ErrorIs(t, err, ErrFileReadRequired)
	result, err := authorized.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, result.Receipt.Items[0].Outcome)
	backup, err := os.ReadFile(result.Receipt.Items[0].BackupPath)
	require.NoError(t, err)
	assert.Equal(t, "private edit", string(backup))
}

func TestWorkerStopsBeforeASecondUnitAfterInvalidation(t *testing.T) {
	h, a := fileTestHost(t)
	admissions := 0
	h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		admissions++
		if admissions > 2 {
			return nil, ErrReviewChanged
		}
		return func() {}, nil
	}
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	req, _ := reviewedRequest(t, h, intent)
	req.OperationId = uuid.NewString()
	r, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, r.Receipt.State)
	require.Len(t, r.Receipt.Items, 2)
	assert.FileExists(t, r.Receipt.Items[0].Paths[0])
	assert.NoFileExists(t, r.Receipt.Items[1].Paths[0])
}

func TestRevokedRegistrationCannotAdmitOrRetireARequest(t *testing.T) {
	for _, op := range []string{"apply", "retire"} {
		t.Run(op, func(t *testing.T) {
			h, a := fileTestHost(t)
			intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
			req, _ := reviewedRequest(t, h, intent)
			h.config.AdmitUnit = func(context.Context, Principal) (func(), error) { return nil, ErrReviewChanged }
			var err error
			if op == "apply" {
				_, err = h.Apply(t.Context(), req)
			} else {
				_, err = h.Retire(t.Context(), &pb.RetireSetupRequest{DestinationId: a.destinationID(), OperationId: req.OperationId})
			}
			assert.ErrorIs(t, err, ErrReviewChanged)
			assert.NoDirExists(t, a.stateRoot())
		})
	}
}

func TestCurrentStatusOffersThePreviouslyEnabledSkillGroup(t *testing.T) {
	h, a := newTestHost(t)
	applySkillSelection(t, h, selectOneSkill(a, "leapmux-review", skills.TargetAgents))
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for _, opt := range inventory.Options {
		if opt.Key.GetTool() == pb.SetupTool_SETUP_TOOL_SKILLS {
			require.NotNil(t, opt.SavedChoice)
			assert.True(t, opt.GetSavedChoice())
			return
		}
	}
	t.Fatal("skill group missing from inventory")
}

func TestUnreadableWorkerPolicyLeavesIndependentCommandSetupAvailable(t *testing.T) {
	h, a := boundSkillHost(t)
	source := filepath.Join(a.Home, commandFilename("fixture-cli"))
	testutil.WriteExecutable(t, source, "fixture CLI")
	h.config.CommandSource = source
	path := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
	require.NoError(t, os.WriteFile(path, []byte("incomplete worker policy"), 0o600))
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	visible := false
	for _, o := range status.Options {
		if o.Key.GetTool() == pb.SetupTool_SETUP_TOOL_SKILLS {
			visible = true
			assert.False(t, o.Applicable)
			assert.NotEmpty(t, o.Reason)
		}
	}
	require.True(t, visible)
	req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS, pb.SetupTool_SETUP_TOOL_SKILLS}})
	out, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(out.Receipt.Items, func(it *pb.SetupResultItem) bool {
		return it.Action == pb.SetupAction_SETUP_ACTION_INSTALL_COMMAND && it.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED
	}))
	assert.True(t, slices.ContainsFunc(out.Receipt.Items, func(it *pb.SetupResultItem) bool {
		return it.Key.GetTool() == pb.SetupTool_SETUP_TOOL_SKILLS && it.Outcome == pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW
	}))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "incomplete worker policy", string(data))
}
