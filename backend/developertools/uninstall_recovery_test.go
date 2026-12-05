package developertools

import (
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

func TestUninstallSkillReviewPreservesTheAdmittedRemoval(t *testing.T) {
	host, account := boundSkillHost(t)
	require.NoError(t, os.Mkdir(filepath.Join(account.Home, ".claude"), 0o700))
	intent := selectOneSkill(account, "leapmux-review", skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: skillTargetKey("claude"), Selected: true},
		&pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, host, intent)
	path := filepath.Join(account.Home, ".agents", "skills", "leapmux-review", "SKILL.md")
	other := filepath.Join(account.Home, ".claude", "skills", "leapmux-review", "SKILL.md")
	require.FileExists(t, path)
	require.FileExists(t, other)
	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS
	intent.Changes = []*pb.SetupChoice{{Key: skillTargetKey("claude"), Selected: false}}
	original, _ := reviewedRequest(t, host, intent)
	receipt := interruptReviewedUninstall(t, host, original)
	index := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.CanSupersede && slices.Contains(item.Paths, path)
	})
	require.NotEqual(t, -1, index)
	unit := receipt.Items[index].UnitId
	userFile := filepath.Join(filepath.Dir(path), "user-notes.txt")
	require.NoError(t, os.WriteFile(userFile, []byte("keep my notes"), 0o600))

	reviewIntent := &pb.SetupIntent{
		DestinationId: intent.DestinationId,
		Mode:          intent.Mode,
		Predecessors: []*pb.SetupPredecessor{{
			OperationId: original.OperationId, UnitId: unit, JournalRevision: receipt.JournalRevision,
		}},
	}
	fresh, review := reviewedRequest(t, host, reviewIntent)
	assert.NotEqual(t, original.ReviewDigest, fresh.ReviewDigest)
	for _, change := range review.Changes {
		assert.Equal(t, unit, change.UnitId)
		assert.NotContains(t, change.Paths, other)
		assert.NotContains(t, change.Paths, userFile)
		if change.Action == pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION {
			assert.Contains(t, change.FilesLeavingUpdates, path)
			assert.Contains(t, change.FilesLeavingUpdates, other)
			assert.Contains(t, change.RetainedFiles, other)
			assert.NotContains(t, change.RetainedFiles, path)
		}
	}
	assert.True(t, slices.ContainsFunc(review.Changes, func(change *pb.SetupChange) bool {
		return change.Actionable && change.Action == pb.SetupAction_SETUP_ACTION_REMOVE_OWNED && slices.Contains(change.Paths, path)
	}))
	wrongMode := proto.CloneOf(reviewIntent)
	wrongMode.Mode = pb.SetupMode_SETUP_MODE_CONFIGURE
	for _, revision := range []string{receipt.JournalRevision, "older-revision"} {
		wrongMode.Predecessors[0].JournalRevision = revision
		_, err := host.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: wrongMode})
		require.ErrorContains(t, err, "review the interrupted operation in its original uninstall mode")
	}

	done, err := host.Apply(t.Context(), fresh)
	require.NoError(t, err)
	for _, item := range done.Receipt.Items {
		assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, item.Outcome, item.Detail)
	}
	assert.NoFileExists(t, path)
	assert.FileExists(t, other)
	content, err := os.ReadFile(userFile)
	require.NoError(t, err)
	assert.Equal(t, "keep my notes", string(content))
	policy, err := skills.LoadWorkerState(host.config.PolicyDirectory)
	require.NoError(t, err)
	assert.False(t, policy.Enrolls(skills.TargetAgents, "leapmux-review"))
	assert.False(t, policy.Enrolls(skills.TargetClaude, "leapmux-review"))
}

func TestCompletionUninstallRecoveryRechecksTheReviewedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX completion generator")
	}
	for _, alreadyAbsent := range []bool{false, true} {
		name := "protects a file edited after approval"
		if alreadyAbsent {
			name = "records a removal already completed"
		}
		t.Run(name, func(t *testing.T) {
			host, account := fileTestHost(t)
			path := filepath.Join(account.Home, ".zsh", "completions", "_leapmux")
			intent := completionIntent(account)
			install, _ := reviewedRequest(t, host, intent)
			_, err := host.Apply(t.Context(), install)
			require.NoError(t, err)
			intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
			original, _ := reviewedRequest(t, host, intent)
			receipt := interruptReviewedUninstall(t, host, original)
			index := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool {
				return item.CanSupersede && slices.Contains(item.Paths, path)
			})
			require.NotEqual(t, -1, index)
			item := receipt.Items[index]
			reviewIntent := &pb.SetupIntent{
				DestinationId: intent.DestinationId,
				Mode:          intent.Mode,
				Predecessors: []*pb.SetupPredecessor{{
					OperationId: original.OperationId, UnitId: item.UnitId, JournalRevision: receipt.JournalRevision,
				}},
			}
			if alreadyAbsent {
				require.NoError(t, os.Remove(path))
			} else {
				require.NoError(t, os.Chmod(path, 0o640))
			}
			fresh, review := reviewedRequest(t, host, reviewIntent)
			require.Len(t, review.Changes, 1)
			require.Equal(t, []string{path}, review.Changes[0].Paths)
			if alreadyAbsent {
				assert.Equal(t, pb.SetupAction_SETUP_ACTION_KEEP_EDIT, review.Changes[0].Action)
				result, err := host.Apply(t.Context(), fresh)
				require.NoError(t, err)
				require.Len(t, result.Receipt.Items, 1)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_KEPT, result.Receipt.Items[0].Outcome)
				assert.NoFileExists(t, path)
			} else {
				assert.Equal(t, pb.SetupAction_SETUP_ACTION_REMOVE_OWNED, review.Changes[0].Action)
				localEdit := []byte("# keep my completion\n")
				require.NoError(t, os.WriteFile(path, localEdit, 0o640))
				result, err := host.Apply(t.Context(), fresh)
				require.NoError(t, err)
				require.Len(t, result.Receipt.Items, 1)
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_NEEDS_REVIEW, result.Receipt.Items[0].Outcome)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, localEdit, data)
				parent, err := host.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: intent.DestinationId, OperationId: original.OperationId})
				require.NoError(t, err)
				assert.True(t, parent.Receipt.Items[index].CanSupersede)
			}
		})
	}
}

func interruptReviewedUninstall(t *testing.T, host *Host, request *pb.ApplySetupRequest) *pb.SetupReceipt {
	t.Helper()
	defer stopSkillCommandAfterAdmission(host)()
	result, err := host.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Equal(t, pb.SetupRunState_SETUP_RUN_STATE_INTERRUPTED, result.Receipt.State)
	return result.Receipt
}

func TestUninstallFreshReviewCanSaveAnInterruptedStartupOptOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX completion generator")
	}
	base, account := fileTestHost(t)
	principal := Principal{Kind: "desktop", AuthorityID: "test-hub", UserID: "test-user", DesktopSession: "original", CanReadFiles: true}
	host := base.ForPrincipal(principal)
	intent := completionIntent(account)
	install, _ := reviewedRequest(t, host, intent)
	_, err := host.Apply(t.Context(), install)
	require.NoError(t, err)
	scan, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, scan.InstalledShells, 1)
	profileID := scan.InstalledShells[0].ProfileId
	startup := scan.InstalledShells[0].InteractiveProfile
	before, err := os.ReadFile(startup)
	require.NoError(t, err)

	intent.Mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
	intent.Changes = []*pb.SetupChoice{{Key: profileKey(profileID), Selected: false}}
	old, _ := reviewedRequest(t, host, intent)
	receipt := interruptReviewedUninstall(t, host, old)
	index := slices.IndexFunc(receipt.Items, func(item *pb.SetupResultItem) bool {
		return item.CanSupersede && item.Key.GetStartupProfileId() == profileID && len(item.Paths) == 0
	})
	require.NotEqual(t, -1, index)
	pending := receipt.Items[index]
	principal.DesktopSession = "replacement"
	fresh := base.ForPrincipal(principal)
	_, err = fresh.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: intent.DestinationId, OperationId: old.OperationId, RecoveryScopeId: receipt.RecoveryScopeId})
	require.ErrorIs(t, err, ErrReviewChanged)
	request, review := reviewedRequest(t, fresh, &pb.SetupIntent{
		DestinationId: intent.DestinationId, Mode: intent.Mode,
		Predecessors: []*pb.SetupPredecessor{{OperationId: old.OperationId, UnitId: pending.UnitId, JournalRevision: receipt.JournalRevision}},
	})
	require.Len(t, review.Changes, 1)
	assert.Empty(t, review.Changes[0].Paths)
	done, err := fresh.Apply(t.Context(), request)
	require.NoError(t, err)
	require.Len(t, done.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, done.Receipt.Items[0].Outcome)
	state, err := readAccountState(account)
	require.NoError(t, err)
	assert.Contains(t, state.DeclinedProfileIds, profileID)
	result, err := fresh.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: intent.DestinationId, OperationId: old.OperationId})
	require.NoError(t, err)
	assert.Equal(t, request.OperationId, result.Receipt.Items[index].SuccessorOperationId)
	after, err := os.ReadFile(startup)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.FileExists(t, filepath.Join(account.Home, ".zsh", "completions", "_leapmux"))
}
