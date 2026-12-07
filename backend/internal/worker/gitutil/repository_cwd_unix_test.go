//go:build unix

package gitutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chdirIntoDeletedDir moves the test process into a freshly removed directory
// and restores the original working directory on cleanup.
func chdirIntoDeletedDir(t *testing.T) {
	t.Helper()
	deadDir := filepath.Join(t.TempDir(), "deleted-cwd")
	require.NoError(t, os.Mkdir(deadDir, 0o700))
	t.Chdir(deadDir)
	require.NoError(t, os.Remove(deadDir))
	_, err := os.Stat(deadDir)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRepositoryCommandsSucceedFromDeletedWorkingDirectory(t *testing.T) {
	repoDir := initRepo(t)
	require.NoError(t, Run(t.Context(), repoDir, "branch", "deletable"))
	gitDir := filepath.Join(repoDir, ".git")
	repository := Repository{GitDir: gitDir}
	linkedDir := filepath.Join(t.TempDir(), "linked-wt")

	bareDir := filepath.Join(t.TempDir(), "bare.git")
	initBare := exec.Command("git", "-c", "core.fsmonitor=false", "init", "--bare", bareDir)
	out, err := initBare.CombinedOutput()
	require.NoError(t, err, "%s", out)
	bareRepository := Repository{GitDir: bareDir}

	configHome := t.TempDir()

	chdirIntoDeletedDir(t)

	entries, err := repository.Worktrees(t.Context())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(repoDir), pathutil.Canonicalize(entries[0].Path)))

	inUse, err := repository.IsBranchInUse(t.Context(), "main")
	require.NoError(t, err)
	assert.True(t, inUse)

	refs, err := repository.Output(t.Context(), "for-each-ref", "--format=%(refname:short)")
	require.NoError(t, err)
	assert.Contains(t, ParseLines(refs), "deletable")

	require.NoError(t, repository.Run(t.Context(), "worktree", "add", "-b", "temp-wt", linkedDir, "HEAD"))
	require.NoError(t, repository.Run(t.Context(), "worktree", "remove", linkedDir))
	require.NoError(t, repository.Run(t.Context(), "worktree", "prune"))

	require.NoError(t, repository.DeleteBranch(t.Context(), "deletable"))
	require.NoError(t, repository.DeleteBranch(t.Context(), "temp-wt"))

	// Bare repositories must also succeed under safe.bareRepository=explicit
	// when the process CWD has been removed.
	bareEntries, err := bareRepository.Worktrees(t.Context())
	require.NoError(t, err)
	require.Len(t, bareEntries, 1)
	assert.True(t, bareEntries[0].Bare)
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(bareDir), pathutil.Canonicalize(bareEntries[0].Path)))

	bareOut, err := bareRepository.Output(t.Context(), "rev-parse", "--is-bare-repository", "--path-format=absolute", "--git-common-dir")
	require.NoError(t, err)
	assert.Contains(t, ParseLines(bareOut), "true")

	// Reviewed push commands run with --git-dir (and optionally -C) must not
	// inherit the deleted process CWD.
	verify := NewReviewedGitCmd(t.Context(), configHome, "--git-dir="+gitDir, "cat-file", "-e", "HEAD")
	_, stderr, err := CaptureReviewed(verify)
	require.NoError(t, err, "stderr: %s", stderr)

	withC := NewReviewedGitCmd(t.Context(), configHome, "-C", repoDir, "rev-parse", "HEAD")
	stdout, stderr, err := CaptureReviewed(withC)
	require.NoError(t, err, "stderr: %s", stderr)
	assert.NotEmpty(t, stdout)
}
