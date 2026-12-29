package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/require"
)

func TestCreationRecoveryAndBranchRollbackRejectCaseSiblingRepository(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	output, enableErr := exec.CommandContext(t.Context(), "fsutil", "file", "setCaseSensitiveInfo", parent, "enable").CombinedOutput()
	gitDir := filepath.Join(parent, "metadata")
	otherGitDir := filepath.Join(parent, "Metadata")
	require.NoError(t, os.Mkdir(gitDir, 0700))
	if _, err := os.Stat(otherGitDir); err == nil {
		t.Skipf("the test directory is case-insensitive: %v: %s", enableErr, output)
	} else {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	require.NoError(t, os.Remove(gitDir))

	svc, _, _ := setupTestService(t)
	svc.GitRepos.Stop()
	repo := canonicalRepoDir(t)
	pointer := filepath.Join(repo, ".git")
	require.NoError(t, os.Rename(pointer, gitDir))
	writePointer := func(target string) {
		require.NoError(t, os.WriteFile(pointer, []byte("gitdir: "+filepath.ToSlash(target)+"\n"), 0600))
	}
	writePointer(gitDir)
	ctx := t.Context()
	plan, err := svc.validateCreateBranch(ctx, repo, "topic", "")
	require.NoError(t, err)
	intent, err := svc.prepareCreationStartup(ctx, plan)
	require.NoError(t, err)
	intent.Plan.sourceGuards = &directoryGuards{}
	t.Cleanup(intent.Plan.sourceGuards.close)
	require.NoError(t, intent.Plan.sourceGuards.guardSource(ctx, intent.Plan))

	result, err := svc.executeCreateBranch(ctx, intent.Plan)
	require.NoError(t, err)
	require.NotNil(t, result.Rollback.CreatedBranch)
	op := &creationOperation{coordinator: svc.creations}
	require.NoError(t, op.validateSavedCheckpoint(ctx, &intent, result))
	require.NoError(t, os.CopyFS(otherGitDir, os.DirFS(gitDir)))
	writePointer(otherGitDir)

	require.NoError(t, intent.Plan.sourceGuards.verify())
	info, err := queryGitPathInfo(ctx, repo)
	require.NoError(t, err)
	require.Equal(t, intent.Plan.RepoGitDir, filepath.Join(filepath.Dir(info.CommonDir), "metadata"))
	require.Equal(t, "Metadata", filepath.Base(info.CommonDir))
	require.Equal(t, "topic", info.BranchName)
	require.Equal(t, intent.ExpectedCommit, info.HeadSHA)

	t.Run("interrupted mutation", func(t *testing.T) {
		_, recovered, err := op.recoverCreationGit(ctx, &intent)
		require.ErrorContains(t, err, "the interrupted checkout belongs to a different git repository")
		require.False(t, recovered)
	})
	t.Run("saved checkout", func(t *testing.T) {
		require.ErrorContains(t, op.validateSavedCheckpoint(ctx, &intent, result), "the saved startup directory belongs to a different repository")
	})
	t.Run("saved common directory", func(t *testing.T) {
		changed := result
		changed.RepoGitDir = info.CommonDir
		require.ErrorContains(t, op.validateSavedCheckpoint(ctx, &intent, changed), "the saved result changed its planned repository identity")
	})
	t.Run("rollback", func(t *testing.T) {
		svc.rollbackGitMode(result)
		current, err := queryGitPathInfo(ctx, repo)
		require.NoError(t, err)
		require.Equal(t, "topic", current.BranchName)
		require.Equal(t, intent.ExpectedCommit, current.HeadSHA)
		original := gitutil.Repository{GitDir: intent.Plan.RepoGitDir}
		tip, err := original.Output(ctx, "rev-parse", "--verify", "refs/heads/topic")
		require.NoError(t, err)
		require.Equal(t, intent.ExpectedCommit+"\n", tip)
	})
}
