//go:build unix

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachWorktreeIfPresentSucceedsFromDeletedWorkingDirectory(t *testing.T) {
	repoDir := initRepo(t)
	svc, _, _ := setupTestService(t)

	deadDir := filepath.Join(t.TempDir(), "deleted-cwd")
	require.NoError(t, os.Mkdir(deadDir, 0o700))
	t.Chdir(deadDir)
	require.NoError(t, os.Remove(deadDir))

	var result gitModeResult
	require.NoError(t, svc.attachWorktreeIfPresent(t.Context(), &result, repoDir))
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(repoDir), pathutil.Canonicalize(result.RepoRoot)))
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(filepath.Join(repoDir, ".git")), pathutil.Canonicalize(result.RepoGitDir)))
	assert.Empty(t, result.WorktreeID)
}
