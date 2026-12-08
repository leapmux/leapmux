package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

func TestDeleteRemovedWorktreeBranch(t *testing.T) {
	t.Parallel()
	const (
		moved      = "The branch moved to another commit before the Worker could delete it."
		checkedOut = "Another worktree has this branch checked out."
		gitFailed  = "Git could not delete the branch: "
	)
	for _, tc := range []struct {
		name string
		// prepare changes the repository after branch b was created at c1. It
		// returns the branch and the commit to delete.
		prepare func(t *testing.T, repo, c1 string) (branch, commit string)
		// kept is the expected kept reason, or its prefix when prefix is set.
		kept    string
		prefix  bool
		absent  bool
		deleted bool
	}{
		{
			name:    "an empty branch",
			prepare: func(*testing.T, string, string) (string, string) { return "", "c1" },
			absent:  true,
		},
		{
			name:    "an empty commit",
			prepare: func(*testing.T, string, string) (string, string) { return "b", "" },
			absent:  true,
		},
		{
			name:    "the branch at the commit",
			prepare: func(_ *testing.T, _, c1 string) (string, string) { return "b", c1 },
			deleted: true,
		},
		{
			name: "a branch that is already gone",
			prepare: func(t *testing.T, repo, c1 string) (string, string) {
				run(t, repo, "git", "branch", "-D", "b")
				return "b", c1
			},
			deleted: true,
		},
		{
			name: "a branch that moved",
			prepare: func(t *testing.T, repo, c1 string) (string, string) {
				run(t, repo, "git", "commit", "--allow-empty", "-m", "c2")
				c2 := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
				run(t, repo, "git", "update-ref", "refs/heads/b", c2)
				return "b", c1
			},
			kept: moved,
		},
		{
			name: "a branch that a worktree has checked out",
			prepare: func(t *testing.T, repo, c1 string) (string, string) {
				run(t, repo, "git", "worktree", "add", filepath.Join(t.TempDir(), "holder"), "b")
				return "b", c1
			},
			kept: checkedOut,
		},
		{
			name: "a branch whose ref is locked",
			prepare: func(t *testing.T, repo, c1 string) (string, string) {
				require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "b.lock"), nil, 0o600))
				return "b", c1
			},
			kept:   gitFailed,
			prefix: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			c1 := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
			run(t, repo, "git", "branch", "b")
			branch, commit := tc.prepare(t, repo, c1)
			before := ""
			if localBranchExists(t, repo, "b") {
				before = strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/b"))
			}

			cleanup := deleteRemovedWorktreeBranch(t.Context(), gitutil.Repository{GitDir: filepath.Join(repo, ".git")}, branch, commit)

			if tc.absent {
				assert.Nil(t, cleanup)
				return
			}
			require.NotNil(t, cleanup)
			assert.Equal(t, branch, cleanup.GetBranchName())
			if tc.deleted {
				assert.Empty(t, cleanup.GetKeptReason())
				assert.False(t, localBranchExists(t, repo, "b"))
				return
			}
			if tc.prefix {
				assert.True(t, strings.HasPrefix(cleanup.GetKeptReason(), tc.kept), cleanup.GetKeptReason())
			} else {
				assert.Equal(t, tc.kept, cleanup.GetKeptReason())
			}
			require.True(t, localBranchExists(t, repo, "b"), "a kept branch stays")
			assert.Equal(t, before, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/b")), "the Worker never moves a kept branch")
		})
	}
}

func TestRemoveWorktreeFromDiskRecordedRefusesAnUnreadableHead(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "unreadable-head")
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	reviewed := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD"))
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), tracked, newOwnedTabKey(leapmuxv1.TabType_TAB_TYPE_FILE, "unreadable-head", "user-1"))
	require.NoError(t, err)
	t.Cleanup(func() { releaseRemovalIdentityBestEffort(identity) })
	// A .git file that names no Git directory makes HEAD unreadable.
	require.NoError(t, os.WriteFile(filepath.Join(worktree.WorkingDir, ".git"), []byte("garbage\n"), 0o600))

	_, err = svc.removeWorktreeFromDiskRecorded(t.Context(), tracked, &memoryWorktreeRemovalJournal{identity: identity, expectedHeadCommit: &reviewed})

	var changed *checkoutChangedAfterReviewError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, "The Worker could not read HEAD to compare it with the reviewed commit.", changed.Error())
	assert.DirExists(t, worktree.WorkingDir)
	row, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	assert.False(t, row.DeletedAt.Valid, "a refused removal keeps the tracking row")
}

func TestBranchMergeTarget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// prepare returns the branch and its commit to check, in repo.
		prepare func(t *testing.T, repo string) (branch, commit string)
		target  string
		merged  bool
	}{
		{
			name: "a branch at HEAD with no upstream",
			prepare: func(t *testing.T, repo string) (string, string) {
				run(t, repo, "git", "branch", "at-head")
				return "at-head", strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
			},
			target: "HEAD", merged: true,
		},
		{
			name: "a branch ahead of HEAD with no upstream",
			prepare: func(t *testing.T, repo string) (string, string) {
				dir := filepath.Join(t.TempDir(), "ahead")
				run(t, repo, "git", "worktree", "add", "-b", "ahead", dir)
				run(t, dir, "git", "commit", "--allow-empty", "-m", "ahead")
				return "ahead", strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			},
			target: "HEAD", merged: false,
		},
		{
			name: "a branch that its upstream holds",
			prepare: func(t *testing.T, repo string) (string, string) {
				remote := t.TempDir()
				initBareRepo(t, remote)
				run(t, repo, "git", "remote", "add", "origin", remote)
				dir := filepath.Join(t.TempDir(), "pushed")
				run(t, repo, "git", "worktree", "add", "-b", "pushed", dir)
				run(t, dir, "git", "commit", "--allow-empty", "-m", "pushed")
				run(t, dir, "git", "push", "-u", "origin", "pushed")
				return "pushed", strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			},
			target: "origin/pushed", merged: true,
		},
		{
			name: "a branch ahead of its upstream",
			prepare: func(t *testing.T, repo string) (string, string) {
				remote := t.TempDir()
				initBareRepo(t, remote)
				run(t, repo, "git", "remote", "add", "origin", remote)
				dir := filepath.Join(t.TempDir(), "unpushed")
				run(t, repo, "git", "worktree", "add", "-b", "unpushed", dir)
				run(t, dir, "git", "push", "-u", "origin", "unpushed")
				run(t, dir, "git", "commit", "--allow-empty", "-m", "unpushed")
				return "unpushed", strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			},
			target: "origin/unpushed", merged: false,
		},
		{
			name: "a configured upstream without its remote-tracking ref",
			prepare: func(t *testing.T, repo string) (string, string) {
				run(t, repo, "git", "branch", "unfetched")
				run(t, repo, "git", "config", "branch.unfetched.remote", "origin")
				run(t, repo, "git", "config", "branch.unfetched.merge", "refs/heads/unfetched")
				return "unfetched", strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
			},
			target: "HEAD", merged: true,
		},
		{
			name: "an unborn HEAD",
			prepare: func(t *testing.T, repo string) (string, string) {
				run(t, repo, "git", "branch", "kept")
				commit := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
				run(t, repo, "git", "checkout", "--orphan", "empty")
				return "kept", commit
			},
			target: "HEAD", merged: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			branch, commit := tc.prepare(t, repo)

			target, merged, err := branchMergeTarget(t.Context(), gitutil.Repository{GitDir: filepath.Join(repo, ".git")}, branch, commit)

			require.NoError(t, err)
			assert.Equal(t, tc.target, target)
			assert.Equal(t, tc.merged, merged)
		})
	}

	t.Run("an unknown commit is an error", func(t *testing.T) {
		t.Parallel()
		repo := initRepo(t)
		run(t, repo, "git", "branch", "known")

		_, _, err := branchMergeTarget(t.Context(), gitutil.Repository{GitDir: filepath.Join(repo, ".git")}, "known", strings.Repeat("0", 40))

		require.Error(t, err, "merge-base exits 128 for an unknown commit, which is no answer")
	})
}

func TestReviewedHeadChange(t *testing.T) {
	t.Parallel()
	const (
		reviewed = "1111111111111111111111111111111111111111"
		later    = "2222222222222222222222222222222222222222"
	)
	for _, tc := range []struct {
		name     string
		expected string
		info     *gitPathInfo
		detail   string
	}{
		{name: "an unreadable HEAD", expected: reviewed, detail: "The Worker could not read HEAD to compare it with the reviewed commit."},
		{name: "an unborn HEAD that stayed unborn", expected: "", info: &gitPathInfo{}},
		{name: "an unborn HEAD that gained a commit", expected: "", info: &gitPathInfo{HeadSHA: later}, detail: "HEAD gained its first commit 2222222 after the Close last tab dialog read it."},
		{name: "the reviewed commit", expected: reviewed, info: &gitPathInfo{HeadSHA: reviewed}},
		{name: "another commit", expected: reviewed, info: &gitPathInfo{HeadSHA: later}, detail: "HEAD moved from 1111111 to 2222222 after the Close last tab dialog read it."},
		{name: "an unborn HEAD after the review", expected: reviewed, info: &gitPathInfo{}, detail: "HEAD moved from 1111111 to an unborn HEAD after the Close last tab dialog read it."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := reviewedHeadChange(tc.expected, tc.info)
			if tc.detail == "" {
				assert.NoError(t, err)
				return
			}
			var changed *checkoutChangedAfterReviewError
			require.ErrorAs(t, err, &changed)
			assert.Equal(t, tc.detail, changed.Error())
		})
	}

	t.Run("a change with no case still reads as a change", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "HEAD changed after the Close last tab dialog read it.", (&checkoutChangedAfterReviewError{}).Error())
	})
}
