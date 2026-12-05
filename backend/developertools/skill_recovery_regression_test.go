package developertools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func staleSkillCommandReceipt(t *testing.T, h *Host, account Account, operation string) *pb.SetupReceipt {
	t.Helper()
	_, principal, err := h.destination(t.Context())
	require.NoError(t, err)
	store := journalStore{account, principal}
	prior, err := store.load(operation)
	require.NoError(t, err)
	prior.BundleIdentity = "previous test build"
	require.NoError(t, withAccountLock(t.Context(), account, func() error { return store.save(prior, false) }))
	_, err = h.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: account.destinationID(), OperationId: operation, RecoveryScopeId: prior.Receipt.RecoveryScopeId})
	require.ErrorIs(t, err, ErrReviewChanged)
	result, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: account.destinationID(), OperationId: operation})
	require.NoError(t, err)
	return result.Receipt
}

func TestJournalSkillRecoveryUsesTheOriginalCustomRoot(t *testing.T) {
	h, a := newTestHost(t)
	dir := filepath.Join(a.Home, "local-skills")
	stop := stopSkillCommandAfterAdmission(h)
	result, err := h.LocalSkills(t.Context(), []string{dir}, []string{"custom"}, []string{recoverySkill}, false, false, false)
	stop()
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.GetState())

	prior := staleSkillCommandReceipt(t, h, a, result.OperationId)
	path := filepath.Join(dir, recoverySkill, "SKILL.md")
	item := findHeldSkillItem(t, prior, path)
	assert.Equal(t, pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT, item.GetRecoveryMode())
	intent := skillCommandRecoveryIntent(prior, item)
	intent.Mode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
	mixed := proto.CloneOf(intent)
	mixed.Tools = []pb.SetupTool{pb.SetupTool_SETUP_TOOL_SKILLS}
	_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: mixed})
	require.ErrorContains(t, err, "without additional setup choices")
	req, view := reviewedRequest(t, h, intent)
	for _, change := range view.Changes {
		assert.Equal(t, item.UnitId, change.UnitId)
		for _, filename := range change.Paths {
			rel, err := filepath.Rel(dir, filename)
			require.NoError(t, err)
			assert.True(t, filepath.IsLocal(rel))
		}
	}
	reviewed, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_COMPLETE, reviewed.GetReceipt().GetState())
	assert.FileExists(t, path)
	assert.FileExists(t, filepath.Join(dir, recoverySkill, skills.MarkerFileName))
	current, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: prior.OperationId})
	require.NoError(t, err)
	assert.Equal(t, req.OperationId, current.GetReceipt().GetItems()[0].GetSuccessorOperationId())
}

func TestJournalSkillRecoveryKeepsBothDirectionsOfAMixedUnit(t *testing.T) {
	h, a := boundSkillHost(t)
	_, _, err := h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{AddSkills: []string{recoverySkill}}, false)
	require.NoError(t, err)
	stop := stopSkillCommandAfterAdmission(h)
	_, _, err = h.WorkerSkillsUpdate(t.Context(), skills.WorkerStateUpdate{
		AddSkills: []string{"leapmux"}, RemoveSkills: []string{recoverySkill},
	}, false)
	stop()
	require.Error(t, err)
	interrupted := findInterruptedSkillCommand(t, h, a)
	prior := staleSkillCommandReceipt(t, h, a, interrupted.OperationId)
	path := filepath.Join(a.Home, ".agents", "skills", recoverySkill, "SKILL.md")
	install := filepath.Join(a.Home, ".agents", "skills", "leapmux", "SKILL.md")
	item := findHeldSkillItem(t, prior, path)
	assert.Equal(t, pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT, item.GetRecoveryMode())
	intent := skillCommandRecoveryIntent(prior, item)
	intent.Mode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
	req, preview := reviewedRequest(t, h, intent)
	for filename, action := range map[string]pb.SetupAction{path: pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, install: pb.SetupAction_SETUP_ACTION_INSTALL_SKILL} {
		assert.True(t, slices.ContainsFunc(preview.Changes, func(c *pb.SetupChange) bool {
			return c.Actionable && c.Action == action && slices.Contains(c.Paths, filename)
		}), filename)
	}
	_, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	assert.NoFileExists(t, path)
	assert.FileExists(t, install)
	policy, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.Equal(t, []string{recoverySkill}, policy.Enabled)
}

func TestJournalSkillRecoveryCanKeepAnEditedRemoval(t *testing.T) {
	h, a := boundSkillHost(t)
	install := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	install.Changes = append(install.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, install)
	install.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	remove, _ := reviewedRequest(t, h, install)
	interrupted := interruptReviewedUninstall(t, h, remove)
	path := filepath.Join(a.Home, ".agents", "skills", recoverySkill, "SKILL.md")
	item := findHeldSkillItem(t, interrupted, path)
	require.NoError(t, os.WriteFile(path, []byte("keep the new instructions"), 0o600))
	intent := skillCommandRecoveryIntent(interrupted, item)
	intent.Mode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
	preview, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	assert.Empty(t, preview.GetReviewDigest())
	index := slices.IndexFunc(preview.Changes, func(c *pb.SetupChange) bool { return slices.Contains(c.Paths, path) })
	require.NotEqual(t, -1, index)
	file := preview.Changes[index]
	require.NotEmpty(t, file.GetResourceRevision())
	intent.Repairs = []*pb.SetupRepair{{ResourceId: file.ResourceId, Revision: "older", Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}}
	_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrReviewChanged)

	intent.Repairs[0].Revision = file.GetResourceRevision()
	intent.Repairs[0].Decision = pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE
	_, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorIs(t, err, ErrFileReadRequired)
	intent.Repairs[0].Decision = pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP
	request, view := reviewedRequest(t, h, intent)
	assert.Contains(t, findSkillPolicyChange(t, view).RetainedFiles, path)
	_, err = h.Apply(t.Context(), request)
	require.NoError(t, err)
	edited, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "keep the new instructions", string(edited))
	policy, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.Empty(t, policy.Enabled)
	marker, err := os.ReadFile(filepath.Join(filepath.Dir(path), skills.MarkerFileName))
	require.NoError(t, err)
	ownership, err := skills.DecodeMarker(marker, recoverySkill)
	require.NoError(t, err)
	assert.Len(t, ownership.Files, 1)
	assert.Contains(t, ownership.Files, "SKILL.md")
}

func TestJournalContinuationPublishesACapturedProfileReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX completion generator")
	}
	for _, interveningFile := range []bool{false, true} {
		name := "publishes the reviewed text"
		if interveningFile {
			name = "keeps a file placed after preview"
		}
		t.Run(name, func(t *testing.T) {
			h, a := fileTestHost(t)
			path := filepath.Join(a.Home, ".zshrc")
			const original = "export KEEP=hello\n"
			require.NoError(t, os.WriteFile(path, []byte(original), 0o640))
			intent := completionIntent(a)
			request, _ := reviewedRequest(t, h, intent)
			_, err := h.Apply(t.Context(), request)
			require.NoError(t, err)
			installed, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NotEqual(t, original, string(installed))

			intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			remove, _ := reviewedRequest(t, h, intent)
			const stop = "interrupt after capturing the profile"
			h.beforePublication = func(current string) {
				if current == path {
					panic(stop)
				}
			}
			require.PanicsWithValue(t, stop, func() {
				_, _ = h.Apply(context.Background(), remove)
			})
			require.NoFileExists(t, path)
			h = New(h.config)
			prior := staleSkillCommandReceipt(t, h, a, remove.OperationId)
			item := findHeldSkillItem(t, prior, path)
			next, _ := reviewedRequest(t, h, skillCommandRecoveryIntent(prior, item))
			if interveningFile {
				require.NoError(t, os.WriteFile(path, []byte("a later file\n"), 0o600))
			}
			applied, err := h.Apply(t.Context(), next)
			require.NoError(t, err)
			content, err := os.ReadFile(path)
			require.NoError(t, err)
			if interveningFile {
				assert.Equal(t, "a later file\n", string(content))
				return
			}
			assert.Equal(t, original, string(content))
			fi, err := os.Stat(path)
			require.NoError(t, err)
			assert.EqualValues(t, 0o640, fi.Mode().Perm())
			index := slices.IndexFunc(applied.GetReceipt().GetItems(), func(it *pb.SetupResultItem) bool { return slices.Contains(it.GetPaths(), path) })
			require.NotEqual(t, -1, index)
			backup, err := os.ReadFile(applied.GetReceipt().GetItems()[index].GetBackupPath())
			require.NoError(t, err)
			assert.Equal(t, installed, backup)
		})
	}
}

func TestJournalReviewWaitsForTheWindowsCheckpointToSettle(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resolution pb.SetupWindowsRecoveryResolution
	}{
		{name: "offers the original edit after restoration", resolution: pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_RESTORED},
		{name: "keeps the conflicting file after exact review", resolution: pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_CONFLICT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, a := boundSkillHost(t)
			dir, _ := outdatedSkillFixture(t, h, a)
			path := filepath.Join(dir, "SKILL.md")
			original, err := os.ReadFile(path)
			require.NoError(t, err)
			configure := selectOneSkill(a, recoverySkill, skills.TargetAgents)
			configure.Changes = append(configure.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
			request, _ := reviewedRequest(t, h, configure)
			receipt := interruptReviewedUninstall(t, h, request)
			item := findHeldSkillItem(t, receipt, path)
			store := journalStore{a, *h.principal}
			entry, err := store.load(receipt.OperationId)
			require.NoError(t, err)
			index := slices.IndexFunc(entry.Steps, func(step *pb.SetupJournalStep) bool { return step.Path == path })
			require.NotEqual(t, -1, index)
			step := entry.Steps[index]
			// Model a durable checkpoint without writing partial file bytes on this OS.
			step.WindowsInPlace = &pb.SetupWindowsInPlace{Current: &pb.SetupWindowsWriteCheckpoint{}}
			require.NoError(t, withAccountLock(t.Context(), a, func() error { return store.save(entry, false) }))
			intent := skillCommandRecoveryIntent(entry.GetReceipt(), item)
			intent.Mode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
			view, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
			require.NoError(t, err)
			assert.Empty(t, view.ReviewDigest)
			assert.True(t, slices.ContainsFunc(view.Changes, func(change *pb.SetupChange) bool {
				return slices.Contains(change.Paths, path) && !change.Actionable && change.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN
			}))
			kept, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, original, kept)

			// Recovery records the restored original while the desired edit still
			// needs approval. The recorded checkpoint does not complete that edit.
			step.WindowsInPlace.Resolution = tc.resolution
			step.Progress = pb.SetupFileProgress_SETUP_FILE_PROGRESS_RECORDED
			itemIndex := slices.IndexFunc(entry.Receipt.Items, func(saved *pb.SetupResultItem) bool { return saved.ChangeId == step.ChangeId })
			require.NotEqual(t, -1, itemIndex)
			staleItem(entry.Receipt.Items[itemIndex])
			require.NoError(t, withAccountLock(t.Context(), a, func() error { return store.save(entry, false) }))
			intent.Predecessors[0].JournalRevision = entry.Receipt.JournalRevision
			conflict := tc.resolution == pb.SetupWindowsRecoveryResolution_SETUP_WINDOWS_RECOVERY_RESOLUTION_CONFLICT
			const local = "keep the conflicting local contents"
			expectedAction := pb.SetupAction_SETUP_ACTION_INSTALL_SKILL
			expectedOutcome := pb.SetupOutcome_SETUP_OUTCOME_APPLIED
			if conflict {
				require.NoError(t, os.WriteFile(path, []byte(local), 0o600))
				view, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
				require.NoError(t, err)
				assert.Empty(t, view.ReviewDigest)
				index := slices.IndexFunc(view.Changes, func(change *pb.SetupChange) bool { return slices.Contains(change.Paths, path) })
				require.NotEqual(t, -1, index)
				decision := view.Changes[index]
				require.NotEmpty(t, decision.ResourceRevision)
				intent.Repairs = []*pb.SetupRepair{{ResourceId: decision.ResourceId, Revision: decision.ResourceRevision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}}
				expectedAction = pb.SetupAction_SETUP_ACTION_KEEP_EDIT
				expectedOutcome = pb.SetupOutcome_SETUP_OUTCOME_KEPT
			}
			fresh, view := reviewedRequest(t, h, intent)
			require.True(t, slices.ContainsFunc(view.Changes, func(change *pb.SetupChange) bool {
				return change.Actionable && slices.Contains(change.Paths, path) && change.Action == expectedAction
			}))
			result, err := h.Apply(t.Context(), fresh)
			require.NoError(t, err)
			itemIndex = slices.IndexFunc(result.GetReceipt().GetItems(), func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, path) })
			require.NotEqual(t, -1, itemIndex)
			assert.Equal(t, expectedOutcome, result.GetReceipt().GetItems()[itemIndex].Outcome)
			bundled, ok := skills.Lookup(recoverySkill)
			require.True(t, ok)
			installed, err := os.ReadFile(path)
			require.NoError(t, err)
			if conflict {
				assert.Equal(t, local, string(installed))
			} else {
				assert.Equal(t, bundled.Content(), string(installed))
			}
		})
	}
}
