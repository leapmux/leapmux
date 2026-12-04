package developertools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupResourceAt(t *testing.T, h *Host, path string) *pb.SetupResource {
	t.Helper()
	inventory, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	i := slices.IndexFunc(inventory.Resources, func(r *pb.SetupResource) bool { return r.Path == path })
	require.NotEqual(t, -1, i, "no setup resource for %s", path)
	return inventory.Resources[i]
}

func TestApplyAdmitsAnIndependentCommandAfterARepairBecomesStale(t *testing.T) {
	h, account := fileTestHost(t)
	bin := commandDirectories(account, h.config.Getenv, nil)[0].path
	require.NoError(t, os.MkdirAll(bin, 0o700))
	foreign := filepath.Join(bin, commandFilename("leapmux"))
	testutil.WriteExecutable(t, foreign, "reviewed foreign command")
	row := setupResourceAt(t, h, foreign)
	intent := &pb.SetupIntent{
		DestinationId: account.destinationID(),
		Mode:          pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools:         []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS},
		Repairs: []*pb.SetupRepair{{
			ResourceId: row.Id, Revision: row.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP,
		}},
	}
	request, _ := reviewedRequest(t, h, intent)
	testutil.WriteExecutable(t, foreign, "updated foreign command")
	_, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrReviewChanged)

	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	data, err := os.ReadFile(foreign)
	require.NoError(t, err)
	assert.Equal(t, "updated foreign command", string(data))
	assert.FileExists(t, filepath.Join(bin, commandFilename("lmx")))
	require.Len(t, result.Receipt.Items, 2)
	for _, item := range result.Receipt.Items {
		if item.ResourceId == row.Id {
			assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
		} else {
			assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome, item.Detail)
		}
	}
}

func TestApplyKeepsSkillSelectionWhenAReviewedPayloadDisappearsFromThePlan(t *testing.T) {
	h, account := boundSkillHost(t)
	const name = "leapmux-review"
	skill, ok := skills.Lookup(name)
	require.True(t, ok)
	dir := filepath.Join(account.Home, ".agents", "skills", name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	intent := selectOneSkill(account, name, skills.TargetAgents)
	request, preview := reviewedRequest(t, h, intent)
	path := filepath.Join(dir, "SKILL.md")
	require.True(t, slices.ContainsFunc(preview.Changes, func(c *pb.SetupChange) bool {
		return c.Actionable && slices.Contains(c.Paths, path)
	}))
	// A managed file becomes current before Apply. Its change now disappears
	// while the reviewed sibling writes and policy remain in the revised plan.
	require.NoError(t, os.WriteFile(path, []byte(skill.Content()), 0o600))
	main := skill.Files[slices.IndexFunc(skill.Files, func(file skills.SkillFile) bool { return file.RelPath == "SKILL.md" })]
	current, err := observeRegular(t.Context(), path, false)
	require.NoError(t, err)
	baseline := skills.NewMarker(skill, map[string]string{main.RelPath: main.ContentHash})
	baseline.FileIdentities = map[string]string{main.RelPath: current.identity.object}
	marker, err := skills.RecordBytes(baseline)
	require.NoError(t, err)
	markerPath := filepath.Join(dir, skills.MarkerFileName)
	require.NoError(t, os.WriteFile(markerPath, marker, 0o600))

	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
	}))
	after, err := os.ReadFile(markerPath)
	require.NoError(t, err)
	assert.Equal(t, marker, after)
	for _, file := range skill.Files {
		if file.RelPath != main.RelPath {
			assert.NoFileExists(t, filepath.Join(dir, file.RelPath))
		}
	}
	policy, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.Empty(t, policy.Enabled)
}

func TestNativeSessionRetirementRequiresReviewForEveryPendingUnit(t *testing.T) {
	h, account := fileTestHost(t)
	p := Principal{Kind: "desktop", UserID: "user", AuthorityID: "hub", DesktopSession: "first"}
	h = h.ForPrincipal(p)
	calls := 0
	h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		calls++
		if calls > 2 {
			return nil, ErrReviewChanged
		}
		return func() {}, nil
	}
	request, _ := reviewedRequest(t, h, &pb.SetupIntent{
		DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}, SetSuggestions: pb.SetupSuggestion_SETUP_SUGGESTION_MUTED,
	})
	response, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, response.Receipt.Items, 3)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, response.Receipt.State)
	require.NotEmpty(t, response.Receipt.Items[0].Paths)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, response.Receipt.Items[0].Outcome)
	assert.FileExists(t, response.Receipt.Items[0].Paths[0])
	for _, item := range response.Receipt.Items[1:] {
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, item.Outcome)
		assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
		for _, path := range item.Paths {
			assert.NoFileExists(t, path)
		}
	}
}
