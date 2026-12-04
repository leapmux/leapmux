package developertools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestWorkerCommandPreservesStartupSuspensionWithoutAnUpdateChoice(t *testing.T) {
	h, a := boundSkillHost(t)
	const removed = "leapmux"
	const retained = "leapmux-review"
	state, _, err := h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{
		AutoSync: proto.Bool(true), AddSkills: []string{removed, retained},
	}, false)
	require.NoError(t, err)
	require.NoError(t, withAccountLock(t.Context(), a, func() error { return suspendPolicy(a, state.PolicyBinding) }))
	dir, _ := writeOutdatedSkill(t, a, retained)
	path := filepath.Join(dir, "SKILL.md")
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	state, _, err = h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{RemoveSkills: []string{removed}}, false)
	require.NoError(t, err)
	assert.True(t, state.AutoSync)
	account, err := readAccountState(a)
	require.NoError(t, err)
	assert.True(t, policyIsSuspended(account, state.PolicyBinding))
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)

	_, _, err = h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AutoSync: proto.Bool(true)}, false)
	require.NoError(t, err)
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	refreshed, err := os.ReadFile(path)
	require.NoError(t, err)
	bundle, ok := skills.Lookup(retained)
	require.True(t, ok)
	assert.Equal(t, bundle.Content(), string(refreshed))
}

func TestStartupPolicyReauthorizationRejectsAnInterveningEdit(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	require.NoError(t, withAccountLock(t.Context(), a, func() error { return suspendPolicy(a, state.PolicyBinding) }))
	request, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE,
		Changes: []*pb.SetupChoice{{Key: updatesKey(), Selected: true}},
	})
	path := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
	before, err := os.Stat(path)
	require.NoError(t, err)
	state.Enabled = append(state.Enabled, "leapmux")
	edited, err := skills.RecordBytes(state)
	require.NoError(t, err)
	calls := 0
	h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
		calls++
		if calls == 2 {
			require.NoError(t, os.WriteFile(path, edited, 0o600))
		}
		return func() {}, nil
	}
	response, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, response.GetReceipt().GetItems(), 1)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, response.GetReceipt().GetItems()[0].NextAction)
	account, err := readAccountState(a)
	require.NoError(t, err)
	assert.True(t, policyIsSuspended(account, state.PolicyBinding))
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
}

func TestDuplicateSkillDoesNotEnrollAnUninstalledCopy(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	codex := filepath.Join(a.Home, ".codex", "skills")
	require.NoError(t, os.MkdirAll(codex, 0o700))
	intent = selectOneSkill(a, recoverySkill, skills.TargetCodex)
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	assert.Empty(t, review.GetReviewDigest())
	assert.Contains(t, strings.Join(review.GetNotes(), "\n"), codex)
	for _, change := range review.GetChanges() {
		assert.Empty(t, change.FilesJoiningUpdates)
	}
	assert.NoDirExists(t, filepath.Join(codex, recoverySkill))
}

func TestScopedSkillUninstallUsesEnrolledObjectIdentity(t *testing.T) {
	h, a := boundSkillHost(t)
	configured := filepath.Join(a.Home, "configured-claude")
	changed := filepath.Join(a.Home, "changed-claude")
	require.NoError(t, os.Mkdir(configured, 0o700))
	require.NoError(t, os.Mkdir(changed, 0o700))
	configuration := configured
	h.config.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return configuration
		}
		return ""
	}
	intent := selectOneSkill(a, recoverySkill, skills.TargetClaude)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	policy := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
	old := filepath.Join(configured, "skills", recoverySkill, "SKILL.md")
	retain := preserveSkillFiles(t, []string{policy, old})

	localConfig := h.config
	localConfig.PolicyDirectory, localConfig.WorkerID = "", ""
	local := New(localConfig)
	dir := filepath.Join(changed, "skills")
	_, err := local.LocalSkills(t.Context(), []string{dir}, []string{"claude"}, []string{recoverySkill}, false, false, false)
	require.NoError(t, err)
	configuration = changed
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	req, review := reviewedRequest(t, h, intent)
	for _, change := range review.Changes {
		assert.NotEqual(t, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, change.Action)
	}
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	retain()
	assert.NoFileExists(t, filepath.Join(dir, recoverySkill, "SKILL.md"))
}

func TestStrictSkillUninstallRejectsAnUnmanagedCopy(t *testing.T) {
	h, a := newTestHost(t)
	root := filepath.Join(a.Home, "custom")
	dir := filepath.Join(root, recoverySkill)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte("local skill"), 0o600))
	_, err := h.LocalSkillOutcomes(t.Context(), []string{root}, []string{"custom"}, []string{recoverySkill}, true, false, false)
	assert.ErrorIs(t, err, skills.ErrSkillUnmanaged)
	assert.FileExists(t, path)
}

func TestForcedSkillUninstallReviewsAndBacksUpAnExtraNestedFile(t *testing.T) {
	h, a := newTestHost(t)
	root := filepath.Join(a.Home, "custom")
	other := filepath.Join(a.Home, "other")
	names := []string{recoverySkill}
	_, err := h.LocalSkills(t.Context(), []string{root, other}, []string{"custom", "other"}, names, false, false, false)
	require.NoError(t, err)
	extra := filepath.Join(root, recoverySkill, "notes", "mine.txt")
	require.NoError(t, os.Mkdir(filepath.Dir(extra), 0o700))
	require.NoError(t, os.WriteFile(extra, []byte("keep the original notes"), 0o600))
	findExtra := func(receipt *pb.SetupReceipt) *pb.SetupResultItem {
		t.Helper()
		index := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, extra) })
		require.NotEqual(t, -1, index)
		return receipt.Items[index]
	}
	dry, err := h.LocalSkills(t.Context(), []string{root}, []string{"custom"}, names, true, true, true)
	require.NoError(t, err)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NOT_STARTED, findExtra(dry).Outcome)
	require.FileExists(t, extra)
	result, err := h.LocalSkills(t.Context(), []string{root}, []string{"custom"}, names, true, true, false)
	require.NoError(t, err)
	backup, err := os.ReadFile(findExtra(result).BackupPath)
	require.NoError(t, err)
	assert.Equal(t, "keep the original notes", string(backup))
	assert.NoFileExists(t, extra)
	assert.FileExists(t, filepath.Join(other, recoverySkill, "SKILL.md"))
}

func TestSkillStatusPrefersAnEditToTheCurrentBundleBytes(t *testing.T) {
	h, a := boundSkillHost(t)
	dir, _ := outdatedSkillFixture(t, h, a)
	skill, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	require.Equal(t, skills.StateOutdated, skills.InspectOne(filepath.Dir(dir), skill).State)
	for _, file := range skill.Files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.FromSlash(file.RelPath)), []byte(file.Content), 0o600))
	}
	assert.Equal(t, skills.StateModified, skills.InspectOne(filepath.Dir(dir), skill).State)
	resource := setupResourceAt(t, h, filepath.Join(dir, "SKILL.md"))
	assert.Equal(t, pb.SetupState_SETUP_STATE_MODIFIED, resource.State)
}
