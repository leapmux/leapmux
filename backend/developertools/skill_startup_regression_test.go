package developertools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrdinaryMarkerWriteRechecksARetainedPayload(t *testing.T) {
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	applySkillSelection(t, h, intent)
	dir := filepath.Join(a.Home, ".agents", "skills", recoverySkill)
	path := filepath.Join(dir, "SKILL.md")
	marker := filepath.Join(dir, skills.MarkerFileName)
	markerBefore, err := testutil.StatByHandle(marker)
	require.NoError(t, err)
	markerBytes, err := os.ReadFile(marker)
	require.NoError(t, err)
	missing := filepath.Join(dir, "references", "review-schemas.md")
	require.NoError(t, os.Remove(missing))
	var replacement os.FileInfo
	h.beforePublication = func(current string) {
		if current != marker {
			return
		}
		replaceWithSameBytes(t, path)
		var err error
		replacement, err = os.Stat(path)
		require.NoError(t, err)
	}
	intent.Changes = []*pb.SetupChoice{{Key: updatesKey(), Selected: true}}
	request, _ := reviewedRequest(t, h, intent)
	result, err := h.Apply(t.Context(), request)
	require.NoError(t, err)
	require.NotNil(t, replacement)
	assert.FileExists(t, missing)
	markerAfter, err := testutil.StatByHandle(marker)
	require.NoError(t, err)
	assert.True(t, os.SameFile(markerBefore, markerAfter))
	assertFileBytes(t, marker, string(markerBytes))
	actual, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(replacement, actual))
	state, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	assert.False(t, state.AutoSync)
	index := slices.IndexFunc(result.GetReceipt().GetItems(), func(item *pb.SetupResultItem) bool { return slices.Contains(item.Paths, marker) })
	require.NotEqual(t, -1, index)
	assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, result.GetReceipt().GetItems()[index].NextAction)
}

func TestStartupRefreshSkipsTheEntireModifiedCopy(t *testing.T) {
	h, a := boundSkillHost(t)
	agents, claude := selectOutdatedSkillCopies(t, h, a)
	require.NoError(t, os.WriteFile(filepath.Join(agents, "SKILL.md"), []byte("local edit"), 0o600))
	checkKept := preserveSkillFiles(t, []string{
		filepath.Join(agents, "SKILL.md"),
		filepath.Join(agents, "references", "review-schemas.md"),
		filepath.Join(agents, skills.MarkerFileName),
	})
	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	checkKept()
	skill, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(claude), skill).State)
}

func TestStartupReplayRechecksTheRootItPreviouslyAdmitted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises Unix directory write permissions")
	}
	const env = "LEAPMUX_TEST_SKILL_REPLAY_ROOT_HOME"
	if home := os.Getenv(env); home != "" {
		h, _ := startupFixtureHost(t, home, "worker-a")
		agents := filepath.Join(home, ".agents", "skills")
		h.afterPrepared = func(path string) {
			rel, err := filepath.Rel(agents, path)
			if err == nil && filepath.IsLocal(rel) {
				os.Exit(73)
			}
		}
		err := h.RefreshConfiguredSkills(t.Context())
		t.Fatalf("startup returned before preparing the first Agents payload: %v", err)
	}
	_, fixture := newTestHost(t)
	h, a := startupFixtureHost(t, fixture.Home, "worker-a")
	agents, claude := selectOutdatedSkillCopies(t, h, a)
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestStartupReplayRechecksTheRootItPreviouslyAdmitted$")
	cmd.Env = append(os.Environ(), env+"="+a.Home)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 73, exit.ExitCode(), "%s", output)
	prior := newestStartupJournal(t, h, a)
	root := filepath.Dir(agents)
	fi, err := os.Stat(root)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(root, 0o770))
	t.Cleanup(func() { _ = os.Chmod(root, fi.Mode().Perm()) })
	changed, err := os.Stat(root)
	require.NoError(t, err)
	require.True(t, os.SameFile(fi, changed))
	checkKept := preserveSkillFiles(t, []string{filepath.Join(agents, "SKILL.md"), filepath.Join(agents, skills.MarkerFileName)})

	require.NoError(t, h.RefreshConfiguredSkills(t.Context()))
	checkKept()
	skill, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	assert.Equal(t, skills.StateUpToDate, skills.InspectOne(filepath.Dir(claude), skill).State)
	receipt, err := h.Result(t.Context(), &pb.GetSetupResultRequest{DestinationId: a.destinationID(), OperationId: prior.Receipt.OperationId})
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(receipt.GetReceipt().GetItems(), func(item *pb.SetupResultItem) bool {
		return item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN && slices.Contains(item.Paths, filepath.Join(agents, "SKILL.md"))
	}))
}

func selectOutdatedSkillCopies(t *testing.T, h *Host, a Account) (string, string) {
	t.Helper()
	require.NoError(t, os.Mkdir(filepath.Join(a.Home, ".claude"), 0o700))
	intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true}, &pb.SetupChoice{Key: skillTargetKey("claude"), Selected: true})
	applySkillSelection(t, h, intent)
	skill, ok := skills.Lookup(recoverySkill)
	require.True(t, ok)
	location := func(root string) string {
		t.Helper()
		dir := filepath.Join(a.Home, root, "skills", recoverySkill)
		marker := skills.NewMarker(skill, nil)
		marker.Files = map[string]string{}
		marker.FileIdentities = map[string]string{}
		for _, file := range skill.Files {
			path := filepath.Join(dir, filepath.FromSlash(file.RelPath))
			require.NoError(t, os.WriteFile(path, []byte("older "+file.RelPath+"\n"), 0o600))
			fileOnDisk, err := observeRegular(t.Context(), path, false)
			require.NoError(t, err)
			marker.Files[file.RelPath], marker.FileIdentities[file.RelPath] = fileOnDisk.digest, fileOnDisk.identity.object
		}
		data, err := skills.RecordBytes(marker)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, skills.MarkerFileName), data, 0o600))
		return dir
	}
	return location(".agents"), location(".claude")
}

func TestWorkerSkillPolicySnapshotRefusesInterruptedPublication(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises the captured replacement between directory entries")
	}
	h, a := boundSkillHost(t)
	intent := selectOneSkill(a, recoverySkill, skills.TargetAgents)
	intent.Changes = append(intent.Changes, &pb.SetupChoice{Key: updatesKey(), Selected: true})
	applySkillSelection(t, h, intent)
	policy, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	path := filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)
	const interrupted = "interrupted policy publication"
	h.beforePublication = func(current string) {
		if current != path {
			return
		}
		require.NoFileExists(t, path)
		err := h.ReadWorkerSkillPolicy(t.Context(), policy.PolicyBinding, nil, func(WorkerSkillPolicy) error {
			return errors.New("read a snapshot while publication held the lock")
		})
		assert.ErrorIs(t, err, ErrSkillPolicyBusy)
		panic(interrupted)
	}
	intent.Changes = []*pb.SetupChoice{{Key: skillKey("leapmux"), Selected: true}}
	request, _ := reviewedRequest(t, h, intent)
	require.PanicsWithValue(t, interrupted, func() { _, _ = h.Apply(t.Context(), request) })
	require.NoFileExists(t, path)
	err = h.ReadWorkerSkillPolicy(t.Context(), policy.PolicyBinding, nil, func(WorkerSkillPolicy) error {
		return errors.New("read defaults while the old policy remained captured")
	})
	assert.ErrorIs(t, err, ErrReviewChanged)

	h.beforePublication = nil
	_, err = h.Resume(t.Context(), &pb.ResumeSetupRequest{DestinationId: a.destinationID(), OperationId: request.OperationId, RecoveryScopeId: request.RecoveryScopeId})
	require.NoError(t, err)
	require.NoError(t, h.ReadWorkerSkillPolicy(t.Context(), policy.PolicyBinding, nil, func(view WorkerSkillPolicy) error {
		assert.True(t, view.StartupActive)
		assert.ElementsMatch(t, []string{"leapmux", recoverySkill}, view.State.Enabled)
		return nil
	}))
}
