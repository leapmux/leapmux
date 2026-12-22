package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// gitForTest runs Git in dir and returns its trimmed output.
func gitForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Output(t.Context(), dir, args...)
	require.NoError(t, err)
	return strings.TrimSpace(out)
}

// commitsForTest adds count empty commits to HEAD of dir and returns the new HEAD.
func commitsForTest(t *testing.T, dir string, count int) string {
	t.Helper()
	for range count {
		gitForTest(t, dir, "commit", "--allow-empty", "-m", "work")
	}
	return gitForTest(t, dir, "rev-parse", "HEAD")
}

func TestCountLostCommits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// prepare changes repo, whose HEAD is main, and returns the branch and
		// the tip to delete. An empty branch selects a detached HEAD.
		prepare func(t *testing.T, repo string) (branch, tip string)
		lost    int32
	}{
		{
			name: "a branch without commits of its own",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "branch", "feat")
				return "feat", gitForTest(t, repo, "rev-parse", "HEAD")
			},
		},
		{
			name: "a branch with unique commits",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				return "feat", commitsForTest(t, repo, 2)
			},
			lost: 2,
		},
		{
			name: "a branch name with a slash",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feature/login")
				return "feature/login", commitsForTest(t, repo, 1)
			},
			lost: 1,
		},
		{
			name: "a branch whose name ends like the deleted one",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 1)
				gitForTest(t, repo, "branch", "other/feat")
				return "feat", tip
			},
		},
		{
			name: "every commit is on another branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "branch", "holder")
				return "feat", tip
			},
		},
		{
			name: "one of two commits is on another branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				commitsForTest(t, repo, 1)
				gitForTest(t, repo, "branch", "holder")
				return "feat", commitsForTest(t, repo, 1)
			},
			lost: 1,
		},
		{
			name: "a tag with the name of the branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "tag", "-a", "-m", "release", "feat")
				return "feat", tip
			},
		},
		{
			name: "a remote-tracking ref",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "update-ref", "refs/remotes/origin/feat", tip)
				return "feat", tip
			},
		},
		{
			// Every symbolic ref here dangles after the deletion.
			name: "symbolic refs that follow the branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "symbolic-ref", "refs/heads/alias", "refs/heads/feat")
				gitForTest(t, repo, "symbolic-ref", "refs/heads/alias-of-alias", "refs/heads/alias")
				gitForTest(t, repo, "symbolic-ref", "refs/tags/alias", "refs/heads/feat")
				gitForTest(t, repo, "symbolic-ref", "refs/remotes/local/HEAD", "refs/heads/feat")
				return "feat", tip
			},
			lost: 2,
		},
		{
			name: "a symbolic branch that follows another holder",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "update-ref", "refs/remotes/origin/feat", tip)
				gitForTest(t, repo, "symbolic-ref", "refs/heads/alias", "refs/remotes/origin/feat")
				return "feat", tip
			},
		},
		{
			// The deletion removes the symbolic ref alone.
			name: "a branch that is a symbolic ref to the holder",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "holder")
				tip := commitsForTest(t, repo, 2)
				gitForTest(t, repo, "symbolic-ref", "refs/heads/feat", "refs/heads/holder")
				return "feat", tip
			},
		},
		{
			name: "a remote branch that was never fetched",
			prepare: func(t *testing.T, repo string) (string, string) {
				remote := filepath.Join(t.TempDir(), "remote.git")
				testutil.InitBareGitRepo(t, remote)
				gitForTest(t, repo, "switch", "-c", "feat")
				tip := commitsForTest(t, repo, 2)
				// A push to a path updates no remote-tracking ref.
				gitForTest(t, repo, "push", remote, "feat")
				return "feat", tip
			},
			lost: 2,
		},
		{
			name: "a squash merge",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "-c", "feat")
				require.NoError(t, os.WriteFile(filepath.Join(repo, "feat.txt"), []byte("feat\n"), 0o600))
				gitForTest(t, repo, "add", "feat.txt")
				gitForTest(t, repo, "commit", "-m", "feat")
				tip := gitForTest(t, repo, "rev-parse", "HEAD")
				gitForTest(t, repo, "switch", "main")
				gitForTest(t, repo, "merge", "--squash", "feat")
				gitForTest(t, repo, "commit", "-m", "squashed feat")
				return "feat", tip
			},
			lost: 1,
		},
		{
			name: "a detached HEAD with unique commits",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "--detach")
				return "", commitsForTest(t, repo, 2)
			},
			lost: 2,
		},
		{
			name: "a detached HEAD at a branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "--detach")
				return "", gitForTest(t, repo, "rev-parse", "HEAD")
			},
		},
		{
			name: "an unborn HEAD",
			prepare: func(t *testing.T, repo string) (string, string) {
				gitForTest(t, repo, "switch", "--orphan", "unborn")
				return "unborn", ""
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			branch, tip := tc.prepare(t, repo)

			lost, err := (Repository{GitDir: filepath.Join(repo, ".git")}).CountLostCommits(t.Context(), branch, tip)

			require.NoError(t, err)
			assert.Equal(t, tc.lost, lost)
		})
	}
}

func TestCountLostCommitsReportsAFailedCount(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	gitForTest(t, repo, "switch", "-c", "feat")
	tip := commitsForTest(t, repo, 1)
	repository := Repository{GitDir: filepath.Join(repo, ".git")}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name       string
		ctx        context.Context
		repository Repository
		branch     string
		tip        string
		message    string
	}{
		{name: "an unknown commit", ctx: t.Context(), repository: repository, branch: "feat", tip: strings.Repeat("1", 40), message: "count the lost commits"},
		{name: "a tip that is no commit ID", ctx: t.Context(), repository: repository, branch: "feat", tip: "--all", message: `"--all" is not a commit ID`},
		{name: "a missing repository", ctx: t.Context(), repository: Repository{GitDir: filepath.Join(t.TempDir(), "missing.git")}, branch: "feat", tip: tip, message: "count the lost commits"},
		{name: "a canceled context", ctx: canceled, repository: repository, branch: "feat", tip: tip, message: "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.repository.CountLostCommits(tc.ctx, tc.branch, tc.tip)

			require.ErrorContains(t, err, tc.message)
		})
	}
}

// A zero proves nothing when the branch itself can be the ref that holds the
// commits. On a case-insensitive file system, HEAD can be refs/heads/Feat while
// Git lists the ref as refs/heads/feat, and --exclude compares the exact bytes.
func TestCountLostCommitsRefusesAZeroForAnUnlistedBranch(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	gitForTest(t, repo, "switch", "-c", "feat")
	tip := commitsForTest(t, repo, 1)
	repository := Repository{GitDir: filepath.Join(repo, ".git")}

	lost, err := repository.CountLostCommits(t.Context(), "feat", tip)
	require.NoError(t, err)
	require.Equal(t, int32(1), lost)

	_, err = repository.CountLostCommits(t.Context(), "Feat", tip)
	require.ErrorContains(t, err, `git does not list a local branch "Feat"`)
}
