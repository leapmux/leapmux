package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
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

func TestOrdinaryMarkerWriteRechecksThePublishedPayload(t *testing.T) {
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, ".agents", "skills", "leapmux-review")
	path := filepath.Join(dir, "SKILL.md")
	marker := filepath.Join(dir, skills.MarkerFileName)
	var replacement os.FileInfo
	h.beforePublication = func(current string) {
		if current == marker {
			replaceWithSameBytes(t, path)
			var err error
			replacement, err = testutil.StatByHandle(path)
			require.NoError(t, err)
		}
	}
	request, _ := reviewedRequest(t, h, selectOneSkill(a, "leapmux-review", skills.TargetAgents))
	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, replacement)
	i := slices.IndexFunc(result.Receipt.Items, func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, marker) })
	require.NotEqual(t, -1, i)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, result.Receipt.Items[i].NextAction)
	assert.NoFileExists(t, marker)
	retained, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(replacement, retained))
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
				_, err = h.Retire(t.Context(), &pb.RetireSetupRequest{DestinationId: a.destinationID(), OperationId: req.OperationId, RecoveryScopeId: req.RecoveryScopeId})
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

func TestSkillSelectionWritesASharedPhysicalRootOnce(t *testing.T) {
	h, a := boundSkillHost(t)
	dir := filepath.Join(a.Home, ".gemini")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o700))
	h.config.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return dir
		}
		return ""
	}
	intent := selectOneSkill(a, "leapmux-review", skills.TargetClaude)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: skillTargetKey("gemini"), Selected: true})
	req, review := reviewedRequest(t, h, intent)
	path := filepath.Join(dir, "skills", "leapmux-review", "SKILL.md")
	var writes []*pb.SetupChange
	for _, change := range review.Changes {
		if slices.Contains(change.Paths, path) && change.Actionable {
			writes = append(writes, change)
		}
	}
	require.Len(t, writes, 1)
	result, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	for _, item := range result.Receipt.Items {
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome, item.Detail)
	}
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.ElementsMatch(t, []skills.Target{skills.TargetClaude, skills.TargetGemini}, state.Targets)
}

func TestSkillInstallationFollowsSafeSymlinkedTargetRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX relative directory symlinks")
	}
	t.Run("local CLI installs through symlinked target root and rejects inner and dangling symlinks", func(t *testing.T) {
		h, a := newTestHost(t)
		agentsSkills := filepath.Join(a.Home, ".agents", "skills")
		require.NoError(t, os.MkdirAll(agentsSkills, 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o700))
		claudeSkills := filepath.Join(a.Home, ".claude", "skills")
		require.NoError(t, os.Symlink(filepath.Join("..", ".agents", "skills"), claudeSkills))

		res, err := h.LocalSkillOutcomes(t.Context(), []string{claudeSkills}, []string{"claude"}, []string{"leapmux-review"}, false, false, false)
		require.NoError(t, err)
		require.Len(t, res.Outcomes, 1)
		assert.Equal(t, skills.ActionInstalled, res.Outcomes[0].Action)
		assert.FileExists(t, filepath.Join(agentsSkills, "leapmux-review", "SKILL.md"))

		// A symlinked parent directory whose skills subdir does not exist yet also resolves cleanly.
		dotfiles := filepath.Join(a.Home, "dotfiles", "cursor")
		require.NoError(t, os.MkdirAll(dotfiles, 0o700))
		cursorDir := filepath.Join(a.Home, ".cursor")
		require.NoError(t, os.Symlink(dotfiles, cursorDir))
		cursorSkills := filepath.Join(cursorDir, "skills")
		res, err = h.LocalSkillOutcomes(t.Context(), []string{cursorSkills}, []string{"cursor"}, []string{"leapmux-review"}, false, false, false)
		require.NoError(t, err)
		require.Len(t, res.Outcomes, 1)
		assert.Equal(t, skills.ActionInstalled, res.Outcomes[0].Action)
		assert.FileExists(t, filepath.Join(dotfiles, "skills", "leapmux-review", "SKILL.md"))

		// Dangling symlink at the target root must still be refused even with Force.
		dangling := filepath.Join(a.Home, ".gemini", "skills")
		require.NoError(t, os.MkdirAll(filepath.Dir(dangling), 0o700))
		require.NoError(t, os.Symlink(filepath.Join(a.Home, "does-not-exist"), dangling))
		_, err = h.LocalSkillOutcomes(t.Context(), []string{dangling}, []string{"gemini"}, []string{"leapmux-review"}, false, true, false)
		require.ErrorIs(t, err, skills.ErrUnsafeSymlink)

		// Symlink INSIDE the resolved target root must still be refused even with Force.
		outside := filepath.Join(a.Home, "outside")
		require.NoError(t, os.MkdirAll(outside, 0o700))
		require.NoError(t, os.Symlink(outside, filepath.Join(agentsSkills, "leapmux-help")))
		_, err = h.LocalSkillOutcomes(t.Context(), []string{claudeSkills}, []string{"claude"}, []string{"leapmux-help"}, false, true, false)
		require.ErrorIs(t, err, skills.ErrUnsafeSymlink)
	})

	t.Run("worker policy and startup refresh handle symlinked roots and detect retargeting", func(t *testing.T) {
		h, a := boundSkillHost(t)
		agentsSkills := filepath.Join(a.Home, ".agents", "skills")
		require.NoError(t, os.MkdirAll(agentsSkills, 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".claude"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(a.Home, ".codex"), 0o700))
		claudeSkills := filepath.Join(a.Home, ".claude", "skills")
		codexSkills := filepath.Join(a.Home, ".codex", "skills")
		require.NoError(t, os.Symlink(filepath.Join("..", ".agents", "skills"), claudeSkills))
		require.NoError(t, os.Symlink(filepath.Join("..", ".agents", "skills"), codexSkills))

		state, res, err := h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{
			AutoSync:   proto.Bool(true),
			AddSkills:  []string{"leapmux-review"},
			AddTargets: []skills.Target{skills.TargetAgents, skills.TargetClaude, skills.TargetCodex},
		}, false)
		require.NoError(t, err)
		assert.ElementsMatch(t, []skills.Target{skills.TargetAgents, skills.TargetClaude, skills.TargetCodex}, state.Targets)
		assert.Equal(t, agentsSkills, state.ResolvedRoots[skills.TargetClaude].Path)
		assert.Equal(t, agentsSkills, state.ResolvedRoots[skills.TargetCodex].Path)
		for _, o := range res.Outcomes {
			assert.NotEqual(t, skills.ActionFailed, o.Action)
		}
		assert.FileExists(t, filepath.Join(agentsSkills, "leapmux-review", "SKILL.md"))

		// InspectSkillRoot and DiffSkillRoot succeed against the symlinked path with its saved pin.
		pin := state.ResolvedRoots[skills.TargetClaude]
		statuses, err := InspectSkillRoot(t.Context(), claudeSkills, &pin)
		require.NoError(t, err)
		assert.NotEmpty(t, statuses)

		// Retargeting the symlink after pinning must fail pin verification.
		otherSkills := filepath.Join(a.Home, "other-skills")
		require.NoError(t, os.MkdirAll(otherSkills, 0o700))
		require.NoError(t, os.Remove(claudeSkills))
		require.NoError(t, os.Symlink(otherSkills, claudeSkills))
		_, err = InspectSkillRoot(t.Context(), claudeSkills, &pin)
		require.ErrorIs(t, err, ErrReviewChanged)
	})
}

func TestSkillUninstallRequiresReviewForAReplacedFile(t *testing.T) {
	h, a := newTestHost(t)
	intent := selectOneSkill(a, "leapmux-review", skills.TargetAgents)
	applySkillSelection(t, h, intent)
	path := filepath.Join(a.Home, ".agents", "skills", "leapmux-review", "SKILL.md")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	replacement := path + ".replacement"
	require.NoError(t, os.WriteFile(replacement, data, 0o600))
	require.NoError(t, os.Rename(path, path+".original"))
	require.NoError(t, os.Rename(replacement, path))
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(review.Changes, func(change *pb.SetupChange) bool {
		return slices.Contains(change.Paths, path) && !change.Actionable
	}), "%v", review.Changes)
	assert.FileExists(t, path)
}

func TestScopedSkillUninstallKeepsOtherCopiesAndDisablesTheSkillForTheWorker(t *testing.T) {
	h, a := boundSkillHost(t)
	require.NoError(t, os.Mkdir(filepath.Join(a.Home, ".claude"), 0o700))
	const removedName = "leapmux-review"
	const keptName = "leapmux"
	const addedName = "leapmux-handoff"
	install := selectOneSkill(a, removedName, skills.TargetAgents)
	for _, choice := range install.Changes {
		if choice.Key.GetSkillName() == keptName {
			choice.Selected = true
		}
	}
	install.Changes = append(install.Changes, &pb.SetupChoice{Key: skillTargetKey("claude"), Selected: true}, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, install)
	old, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{removedName, keptName}, old.Enabled)

	agents := old.ResolvedRoots[skills.TargetAgents].Path
	claude := old.ResolvedRoots[skills.TargetClaude].Path
	agentsRemoved := installedBundlePaths(t, agents, removedName)
	claudeRetained := installedBundlePaths(t, claude, removedName)
	departing := append(slices.Clone(agentsRemoved), claudeRetained...)
	preserved := append(slices.Clone(claudeRetained), installedBundlePaths(t, agents, keptName)...)
	preserved = append(preserved, installedBundlePaths(t, claude, keptName)...)
	preserved = append(preserved, filepath.Join(claude, removedName, skills.MarkerFileName), filepath.Join(agents, keptName, skills.MarkerFileName), filepath.Join(claude, keptName, skills.MarkerFileName))
	checkRetained := preserveSkillFiles(t, preserved)

	intent := &pb.SetupIntent{
		DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, Tools: install.Tools,
		Changes: []*pb.SetupChoice{
			{Key: skillTargetKey("claude"), Selected: false},
			{Key: skillKey(keptName), Selected: false},
		},
	}
	req, review := reviewedRequest(t, h, intent)
	policyChange := findSkillPolicyChange(t, review)
	assert.ElementsMatch(t, departing, policyChange.FilesLeavingUpdates)
	assert.ElementsMatch(t, claudeRetained, policyChange.RetainedFiles)
	for _, change := range review.Changes {
		if change != policyChange {
			for _, path := range change.Paths {
				assert.True(t, strings.HasPrefix(path, filepath.Join(agents, removedName)+string(filepath.Separator)), path)
			}
		}
	}
	checkRetained()
	for _, path := range agentsRemoved {
		require.FileExists(t, path)
	}

	displaced := claudeRetained[0] + ".displaced"
	require.NoError(t, os.Rename(claudeRetained[0], displaced))
	stale, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.NotEmpty(t, stale.GetReceipt().GetItems())
	for _, item := range stale.GetReceipt().GetItems() {
		assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.GetNextAction())
	}
	for _, path := range agentsRemoved {
		require.FileExists(t, path)
	}
	require.NoError(t, os.Rename(displaced, claudeRetained[0]))
	req, _ = reviewedRequest(t, h, intent)
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	next, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.Equal(t, old.ResolvedRoots, next.ResolvedRoots)
	assert.Equal(t, old.Targets, next.Targets)
	assert.True(t, next.AutoSync)
	assert.Equal(t, []string{keptName}, next.Enabled)
	assert.True(t, orphanPolicyMatchesFiles(t.Context(), next))
	checkRetained()
	for _, path := range agentsRemoved {
		assert.NoFileExists(t, path)
	}

	restarted := New(h.config).ForPrincipal(*h.principal)
	status, err := restarted.Inspect(t.Context(), nil)
	require.NoError(t, err)
	for name, enabled := range map[string]bool{removedName: false, keptName: true} {
		index := slices.IndexFunc(status.GetOptions(), func(option *pb.SetupOption) bool {
			return option.GetKey().GetSkillName() == name
		})
		require.NotEqual(t, -1, index)
		assert.Equal(t, enabled, status.GetOptions()[index].GetSavedChoice())
	}
	require.NoError(t, restarted.RefreshConfiguredSkills(t.Context()))
	for _, path := range agentsRemoved {
		assert.NoFileExists(t, path)
	}
	checkRetained()

	configure := &pb.SetupIntent{
		DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: install.Tools,
		Changes: []*pb.SetupChoice{{Key: skillKey(addedName), Selected: true}},
	}
	unrelated, review := reviewedRequest(t, restarted, configure)
	assert.ElementsMatch(t, append(installedBundlePaths(t, agents, addedName), installedBundlePaths(t, claude, addedName)...), findSkillPolicyChange(t, review).FilesJoiningUpdates)
	_, err = restarted.Apply(t.Context(), unrelated)
	require.NoError(t, err)
	for _, path := range agentsRemoved {
		assert.NoFileExists(t, path)
	}
	checkRetained()

	configure.Changes = []*pb.SetupChoice{{Key: skillKey(removedName), Selected: true}}
	reenable, review := reviewedRequest(t, restarted, configure)
	assert.ElementsMatch(t, departing, findSkillPolicyChange(t, review).FilesJoiningUpdates)
	_, err = restarted.Apply(t.Context(), reenable)
	require.NoError(t, err)
	for _, path := range agentsRemoved {
		require.FileExists(t, path)
	}
	checkRetained()
}

func TestScopedSkillUninstallOutsideWorkerSelectionKeepsThePolicy(t *testing.T) {
	h, a := boundSkillHost(t)
	require.NoError(t, os.Mkdir(filepath.Join(a.Home, ".claude"), 0o700))
	const name = "leapmux-review"
	selection := selectOneSkill(a, name, skills.TargetAgents)
	selection.Changes = append(selection.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, selection)
	policy := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
	agents := filepath.Join(a.Home, ".agents", "skills")
	claude := filepath.Join(a.Home, ".claude", "skills")
	agentsPath := filepath.Join(agents, name, "SKILL.md")
	claudePath := filepath.Join(claude, name, "SKILL.md")
	checkRetained := preserveSkillFiles(t, []string{policy, agentsPath})
	checkPolicy := preserveSkillFiles(t, []string{policy})

	config := h.config
	config.PolicyDirectory = ""
	config.WorkerID = ""
	local := New(config)
	_, err := local.LocalSkills(t.Context(), []string{claude}, []string{"claude"}, []string{name}, false, false, false)
	require.NoError(t, err)
	uninstall := &pb.SetupIntent{
		DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS, Tools: selection.Tools,
		Changes: []*pb.SetupChoice{{Key: skillTargetKey("agents"), Selected: false}},
	}
	empty, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: uninstall})
	require.NoError(t, err)
	assert.Empty(t, empty.Changes)
	assert.Empty(t, empty.ReviewDigest)
	checkRetained()
	require.FileExists(t, claudePath)

	uninstall.Changes = append(uninstall.Changes, &pb.SetupChoice{Key: skillTargetKey("claude"), Selected: true})
	req, review := reviewedRequest(t, h, uninstall)
	for _, change := range review.Changes {
		assert.NotEqual(t, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, change.Action)
	}
	checkRetained()
	require.FileExists(t, claudePath)
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.NoFileExists(t, claudePath)
	checkRetained()

	_, err = local.LocalSkills(t.Context(), []string{agents}, []string{"agents"}, []string{name}, true, false, true)
	require.NoError(t, err)
	checkRetained()
	_, err = local.LocalSkills(t.Context(), []string{agents}, []string{"agents"}, []string{name}, true, false, false)
	require.NoError(t, err)
	require.NoFileExists(t, agentsPath)
	checkPolicy()
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	require.FileExists(t, agentsPath)
	checkPolicy()
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.Equal(t, []string{name}, state.Enabled)
	assert.True(t, state.AutoSync)
}

func TestScopedSkillUninstallKeepsAStartupSuspension(t *testing.T) {
	h, a := boundSkillHost(t)
	const name = "leapmux-review"
	intent := selectOneSkill(a, name, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)

	before, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	require.True(t, before.AutoSync)
	require.NoError(t, withAccountLock(t.Context(), a, func() error {
		return suspendPolicy(a, before.PolicyBinding)
	}))

	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	intent.Changes = nil
	request, review := reviewedRequest(t, h, intent)
	assert.Empty(t, findSkillPolicyChange(t, review).FilesLeavingUpdates)
	_, err = h.Apply(t.Context(), request)
	require.NoError(t, err)
	after, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.True(t, after.AutoSync)
	assert.Empty(t, after.Enabled)
	assert.Equal(t, before.ResolvedRoots, after.ResolvedRoots)
	accountState, err := readAccountState(a)
	require.NoError(t, err)
	assert.True(t, policyIsSuspended(accountState, before.PolicyBinding))
}

func installedBundlePaths(t *testing.T, root, name string) []string {
	t.Helper()
	skill, ok := skills.Lookup(name)
	require.True(t, ok)
	paths := make([]string, 0, len(skill.Files))
	for _, file := range skill.Files {
		paths = append(paths, filepath.Join(root, name, filepath.FromSlash(file.RelPath)))
	}
	return paths
}

func preserveSkillFiles(t *testing.T, paths []string) func() {
	t.Helper()
	type savedFile struct {
		path     string
		identity os.FileInfo
		content  []byte
	}
	saved := make([]savedFile, 0, len(paths))
	for _, path := range paths {
		identity, err := testutil.StatByHandle(path)
		require.NoError(t, err)
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		saved = append(saved, savedFile{path, identity, content})
	}
	return func() {
		t.Helper()
		for _, file := range saved {
			actual, err := os.Stat(file.path)
			require.NoError(t, err)
			assert.True(t, os.SameFile(file.identity, actual), file.path)
			content, err := os.ReadFile(file.path)
			require.NoError(t, err)
			assert.Equal(t, file.content, content, file.path)
		}
	}
}

func findSkillPolicyChange(t *testing.T, review *pb.PreviewSetupResponse) *pb.SetupChange {
	t.Helper()
	index := slices.IndexFunc(review.Changes, func(change *pb.SetupChange) bool {
		return change.Key.GetStartupUpdates() != nil
	})
	require.NotEqual(t, -1, index)
	return review.Changes[index]
}

func TestStartupSkillRefreshCannotEnrollAChangedRoot(t *testing.T) {
	h, a := boundSkillHost(t)
	original := filepath.Join(a.Home, ".claude")
	replacement := filepath.Join(a.Home, "next-claude")
	require.NoError(t, os.Mkdir(original, 0o700))
	require.NoError(t, os.Mkdir(replacement, 0o700))
	config := original
	h.config.Getenv = func(key string) string {
		if key == "CLAUDE_CONFIG_DIR" {
			return config
		}
		return ""
	}
	intent := selectOneSkill(a, "leapmux-review", skills.TargetClaude)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	dir := filepath.Join(original, "skills", "leapmux-review")
	path := filepath.Join(dir, "SKILL.md")
	markerPath := filepath.Join(dir, skills.MarkerFileName)
	raw, err := os.ReadFile(markerPath)
	require.NoError(t, err)
	marker, err := skills.DecodeMarker(raw, "leapmux-review")
	require.NoError(t, err)
	const old = "older reviewed instructions\n"
	require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
	marker.Files["SKILL.md"] = blockDigest(old)
	raw, err = skills.RecordBytes(marker)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(markerPath, raw, 0o600))

	config = replacement
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	assert.NoFileExists(t, filepath.Join(replacement, "skills", "leapmux-review", "SKILL.md"))
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, old, string(raw))
	status, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	index := slices.IndexFunc(status.Options, func(opt *pb.SetupOption) bool { return opt.Key.GetStartupUpdates() != nil })
	require.NotEqual(t, -1, index)
	assert.Contains(t, status.Options[index].Reason, replacement)
	assert.Contains(t, status.Options[index].Reason, "paused")

	config = original
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	bundle, ok := skills.Lookup("leapmux-review")
	require.True(t, ok)
	assert.Equal(t, bundle.Content(), string(raw))
}

func TestWorkerSkillDeltaDoesNotReplaceAnInterveningPolicy(t *testing.T) {
	h, a := boundSkillHost(t)
	applySkillSelection(t, h, selectOneSkill(a, "leapmux", skills.TargetAgents))
	previous, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	previous.AutoSync = true
	data, err := skills.RecordBytes(previous)
	require.NoError(t, err)
	account := h.config.Account
	calls := 0
	h.config.Account = func(ctx context.Context) (Account, error) {
		calls++
		if calls == 2 {
			require.NoError(t, os.WriteFile(filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName), data, 0o600))
		}
		return account(ctx)
	}
	_, _, err = h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{"leapmux-review"}}, false)
	require.ErrorIs(t, err, ErrReviewChanged)
	actual, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.True(t, actual.AutoSync)
	assert.Equal(t, []string{"leapmux"}, actual.Enabled)
}

func TestInvalidatedStartupLeavesNoNewReservation(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, "leapmux-review", skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	require.NoError(t, os.RemoveAll(filepath.Join(a.Home, ".agents", "skills", "leapmux-review")))
	before, err := allAccountJournals(t.Context(), a)
	require.NoError(t, err)
	h.config.AdmitUnit = func(context.Context, Principal) (func(), error) { return nil, ErrReviewChanged }
	require.ErrorIs(t, h.RefreshConfiguredSkills(t.Context()), ErrReviewChanged)
	after, err := allAccountJournals(t.Context(), a)
	require.NoError(t, err)
	assert.Len(t, after, len(before))
}

func TestLocalSkillOutcomeReportsSuccessfulAndFailedRoots(t *testing.T) {
	h, a := newTestHost(t)
	first, second := filepath.Join(a.Home, "first"), filepath.Join(a.Home, "second")
	name := "leapmux-review"
	success := filepath.Join(first, name, "SKILL.md")
	blocked := filepath.Join(second, name, "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(success), 0o700))
	require.NoError(t, os.WriteFile(success, []byte("previous bytes"), 0o600))
	h.beforePublication = func(path string) {
		if path == blocked {
			require.NoError(t, os.WriteFile(blocked, []byte("concurrent local file"), 0o600))
		}
	}
	mutation, err := h.LocalSkillOutcomes(t.Context(), []string{first, second}, []string{"first", "second"}, []string{name}, false, true, false)
	outcomes := mutation.Outcomes
	require.Error(t, err)
	require.Len(t, outcomes, 2)
	assert.Equal(t, skills.ActionUpdated, outcomes[0].Action)
	assert.FileExists(t, outcomes[0].BackupPath)
	assert.Equal(t, "failed", string(outcomes[1].Action))
	assert.Equal(t, blocked, outcomes[1].Path)
	data, err := os.ReadFile(blocked)
	require.NoError(t, err)
	assert.Equal(t, "concurrent local file", string(data))
}

func TestLocalSkillOutcomeSurvivesJournalSaveFailureAfterPublication(t *testing.T) {
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, "explicit-root")
	path := filepath.Join(dir, "leapmux-review", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("local edit"), 0o600))
	blockJournalSave := func(current string) {
		if current != path {
			return
		}
		matches, err := filepath.Glob(filepath.Join(a.stateRoot(), "operations", "*", "*.pb"))
		require.NoError(t, err)
		require.Len(t, matches, 1)
		require.NoError(t, os.Rename(matches[0], matches[0]+".saved"))
		require.NoError(t, os.Mkdir(matches[0], 0o700))
	}
	if runtime.GOOS == "windows" {
		h.afterPublication = blockJournalSave
	} else {
		h.beforePublication = blockJournalSave
	}
	mutation, err := h.LocalSkillOutcomes(t.Context(), []string{dir}, []string{"explicit-root"}, []string{"leapmux-review"}, false, true, false)
	outcomes := mutation.Outcomes
	require.Error(t, err)
	require.Len(t, outcomes, 1)
	assert.Equal(t, skills.ActionFailed, outcomes[0].Action)
	require.NotEmpty(t, outcomes[0].BackupPath)
	old, err := os.ReadFile(outcomes[0].BackupPath)
	require.NoError(t, err)
	assert.Equal(t, "local edit", string(old))
	actual, err := os.ReadFile(path)
	require.NoError(t, err)
	bundled, ok := skills.Lookup("leapmux-review")
	require.True(t, ok)
	assert.Equal(t, bundled.Content(), string(actual))
}

func TestSkillComparisonRejectsAChangedInventoryFile(t *testing.T) {
	for _, replacement := range []string{"leaf", "parent", "content"} {
		t.Run(replacement, func(t *testing.T) {
			_, fixture := newTestHost(t)
			h, account := startupFixtureHost(t, fixture.Home, "worker-a")
			h.principal.CanReadFiles = true
			applySkillSelection(t, h, selectOneSkill(account, recoverySkill, skills.TargetAgents))
			path := filepath.Join(account.Home, ".agents", "skills", recoverySkill, "SKILL.md")
			const reviewed = "reviewed local content\n"
			require.NoError(t, os.WriteFile(path, []byte(reviewed), 0o600))
			original, err := testutil.StatByHandle(path)
			require.NoError(t, err)
			resource := setupResourceAt(t, h, path)
			request := &pb.PreviewSetupRequest{Intent: &pb.SetupIntent{
				DestinationId: account.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, CompareResourceIds: []string{resource.Id},
			}}
			unchanged, err := h.Preview(t.Context(), request)
			require.NoError(t, err)
			require.Len(t, unchanged.Changes, 1)
			assert.Contains(t, unchanged.Changes[0].Diff, reviewed)

			h.beforeSkillComparison = func(observedPath string) {
				require.Equal(t, path, observedPath)
				switch replacement {
				case "leaf":
					require.NoError(t, os.Rename(path, path+".original"))
					require.NoError(t, os.WriteFile(path, []byte(reviewed), original.Mode().Perm()))
					current, err := os.Stat(path)
					require.NoError(t, err)
					require.False(t, os.SameFile(original, current))
				case "parent":
					parent := filepath.Dir(path)
					require.NoError(t, os.Rename(parent, parent+".original"))
					require.NoError(t, os.Mkdir(parent, 0o700))
					require.NoError(t, os.Rename(filepath.Join(parent+".original", filepath.Base(path)), path))
					current, err := os.Stat(path)
					require.NoError(t, err)
					require.True(t, os.SameFile(original, current))
				case "content":
					require.NoError(t, os.WriteFile(path, []byte("replacement local content\n"), 0o600))
				}
			}
			changed, err := h.Preview(t.Context(), request)
			require.ErrorIs(t, err, ErrReviewChanged)
			assert.Nil(t, changed)
		})
	}
}
