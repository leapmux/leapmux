package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteRemovedWorktreeBranch(t *testing.T) {
	t.Parallel()
	for _, content := range []string{"broken\n", "ref: refs/heads/missing\n"} {
		t.Run(strings.TrimSpace(content), func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			tip := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
			ref := filepath.Join(repo, ".git", "refs", "heads", "topic")
			require.NoError(t, os.WriteFile(ref, []byte(content), 0600))
			require.NoError(t, os.WriteFile(ref+".lock", nil, 0600))
			common, err := gitutil.OpenDirectoryGuard(filepath.Join(repo, ".git"))
			require.NoError(t, err)
			defer func() { _ = common.Close() }()
			cleanup := deleteRemovedWorktreeBranch(t.Context(), common, "topic", tip, func(commitLoss) bool { return false })
			require.NotNil(t, cleanup)
			assert.Equal(t, "topic", cleanup.GetBranchName())
			assert.Empty(t, cleanup.GetDeletedCommit())
			assert.Contains(t, cleanup.GetKeptReason(), "could not confirm")
			got, err := os.ReadFile(ref)
			require.NoError(t, err)
			require.Equal(t, content, string(got))
		})
	}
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

			common, err := gitutil.OpenDirectoryGuard(filepath.Join(repo, ".git"))
			require.NoError(t, err)
			defer func() { _ = common.Close() }()
			cleanup := deleteRemovedWorktreeBranch(t.Context(), common, branch, commit, func(commitLoss) bool { return false })

			if tc.absent {
				assert.Nil(t, cleanup)
				return
			}
			require.NotNil(t, cleanup)
			assert.Equal(t, branch, cleanup.GetBranchName())
			if tc.deleted {
				if tc.name == "a branch that is already gone" && !canConfirmMissingBranch(t, repo) {
					require.Empty(t, cleanup.GetDeletedCommit())
					require.Contains(t, cleanup.GetKeptReason(), "could not confirm")
					return
				}
				assert.Empty(t, cleanup.GetKeptReason())
				assert.Equal(t, c1, cleanup.GetDeletedCommit(), "the commit restores the branch")
				assert.False(t, localBranchExists(t, repo, "b"))
				return
			}
			assert.Empty(t, cleanup.GetDeletedCommit(), "a kept branch needs no commit to restore it")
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

	_, err = svc.removeWorktreeFromDiskRecorded(t.Context(), tracked, &memoryWorktreeRemovalJournal{identity: identity, expectedHeadCommit: &reviewed}, ownedTabKey{})

	var changed *checkoutChangedAfterReviewError
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, "The Worker could not read HEAD to compare it with the reviewed commit.", changed.Error())
	assert.DirExists(t, worktree.WorkingDir)
	row, err := svc.Queries.GetWorktreeByID(t.Context(), worktree.WorktreeID)
	require.NoError(t, err)
	assert.False(t, row.DeletedAt.Valid, "a refused removal keeps the tracking row")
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
		{name: "an unborn HEAD that gained a commit", expected: "", info: &gitPathInfo{HeadSHA: later}, detail: "HEAD gained its first commit 2222222 after the Close Last Tab dialog read it."},
		{name: "the reviewed commit", expected: reviewed, info: &gitPathInfo{HeadSHA: reviewed}},
		{name: "another commit", expected: reviewed, info: &gitPathInfo{HeadSHA: later}, detail: "HEAD moved from 1111111 to 2222222 after the Close Last Tab dialog read it."},
		{name: "an unborn HEAD after the review", expected: reviewed, info: &gitPathInfo{}, detail: "HEAD moved from 1111111 to an unborn HEAD after the Close Last Tab dialog read it."},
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
		assert.Equal(t, "HEAD changed after the Close Last Tab dialog read it.", (&checkoutChangedAfterReviewError{}).Error())
	})
}

func substituteCommonRepository(t *testing.T, repo string, checkedOut bool) {
	t.Helper()
	original := filepath.Join(t.TempDir(), "original")
	require.NoError(t, moveGuardedTestDirectory(repo, original, ".git"))
	run(t, filepath.Dir(repo), "git", "clone", "--no-local", original, repo)
	testutil.PinGitTestConfig(t, repo)
	run(t, repo, "git", "branch", "topic", "HEAD")
	run(t, repo, "git", "config", "branch.topic.description", "independent")
	if checkedOut {
		run(t, repo, "git", "switch", "topic")
	}
}

func assertReplacementBranch(t *testing.T, repo, tip string, outcome *leapmuxv1.WorktreeBranchCleanup) {
	t.Helper()
	require.NotNil(t, outcome)
	assert.Equal(t, "topic", outcome.GetBranchName())
	assert.NotEmpty(t, outcome.GetKeptReason())
	assert.Empty(t, outcome.GetDeletedCommit())
	require.True(t, localBranchExists(t, repo, "topic"))
	assert.Equal(t, tip, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/topic")))
	assert.Equal(t, "independent", strings.TrimSpace(run(t, repo, "git", "config", "branch.topic.description")))
}

type swapAfterRemoval struct {
	memoryWorktreeRemovalJournal
	swap func()
}

func (j *swapAfterRemoval) SaveRemoved(ctx context.Context, checkpoint worktreeRemovalCheckpoint) error {
	j.swap()
	return j.memoryWorktreeRemovalJournal.SaveRemoved(ctx, checkpoint)
}

func TestWorktreeBranchGuard(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"recorded", "direct", "reviewed"} {
		for _, checkedOut := range []bool{true, false} {
			name := route + "/unused"
			if checkedOut {
				name = route + "/checked out"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				svc, d, _ := setupTestService(t)
				repo := initRepo(t)
				wt := createWorktreeForTest(t, svc, repo, "topic")
				ctx := t.Context()
				info, err := queryGitPathInfo(ctx, wt.WorkingDir)
				require.NoError(t, err)
				swap := func() { substituteCommonRepository(t, repo, checkedOut) }
				var cleanup *leapmuxv1.WorktreeBranchCleanup
				switch route {
				case "direct":
					svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "GetWorktreeByPath", swap: swap})
					cleanup = removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: wt.WorkingDir})).GetBranchCleanup()
				case "reviewed":
					owner := svc.RegisteredBy()
					token := storeWorktreeRemovalTestSelection(t, svc, owner, info)
					svc.reviewedWorktreeRemoveRun = reviewedRemovalAfterRemove(t, swap)
					response := svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{Path: wt.WorkingDir, RemovalSelectionId: token}, wt.WorkingDir)
					require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, response.GetOutcome(), response)
					cleanup = response.GetBranchCleanup()
				case "recorded":
					tracked, err := svc.Queries.GetWorktreeByID(ctx, wt.WorktreeID)
					require.NoError(t, err)
					identity, err := svc.captureWorktreeRemovalIdentity(ctx, tracked, ownedTabKey{})
					require.NoError(t, err)
					journal := &swapAfterRemoval{identity: identity, swap: swap}
					cleanup, err = svc.removeWorktreeFromDiskRecorded(ctx, tracked, journal, ownedTabKey{})
					require.NoError(t, err)
				}
				require.NoDirExists(t, wt.WorkingDir)
				assert.Contains(t, cleanup.GetKeptReason(), "repository changed")
				assertReplacementBranch(t, repo, info.HeadSHA, cleanup)
			})
		}
	}
}

func TestWorktreeBranchGuardAfterRefWrite(t *testing.T) {
	t.Parallel()
	repo := canonicalRepoDir(t)
	run(t, repo, "git", "branch", "topic")
	tip := headCommitOf(t, repo)
	common, err := openRemovalCommon(filepath.Join(repo, ".git"))
	require.NoError(t, err)
	defer func() { _ = common.Close() }()
	deleted, err := deleteUnusedBranchAtCommit(t.Context(), gitutil.Repository{GitDir: common.Path()}, "topic", tip, func() error {
		if !localBranchExists(t, repo, "topic") {
			substituteCommonRepository(t, repo, false)
		}
		return common.Verify()
	})
	require.Error(t, err)
	require.True(t, deleted)
	require.Equal(t, "independent", strings.TrimSpace(run(t, repo, "git", "config", "branch.topic.description")))
}

func canConfirmMissingBranch(t *testing.T, repo string) bool {
	t.Helper()
	_, err := gitutil.Output(t.Context(), repo, "show-ref", "--exists", "--", "refs/heads/absent-probe")
	exit := nativeGitExit(err)
	return exit != nil && exit.ExitCode() == 2
}

func TestAutomaticRollbackLateIgnored(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := canonicalRepoDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("ignored.txt\n"), 0600))
	wt := createWorktreeForTest(t, svc, repo, "topic")
	file := filepath.Join(wt.WorkingDir, "ignored.txt")
	written := false
	svc.worktreeLifecycle.mounts = func(top string) (checkoutMounts, error) {
		m, err := readCheckoutMounts(top)
		if err == nil && !written && top == wt.WorkingDir {
			info, probeErr := queryGitPathInfo(t.Context(), top)
			require.NoError(t, probeErr)
			pending, err := filepath.Glob(filepath.Join(info.GitDir, worktreeMarkerDirName, removalMarkerPrefix+"*"))
			require.NoError(t, err)
			if len(pending) > 0 {
				require.NoError(t, os.WriteFile(file, []byte("keep"), 0600))
				written = true
			}
		}
		return m, err
	}
	svc.rollbackGitMode(wt)
	require.True(t, written)
	require.FileExists(t, file)
	require.True(t, localBranchExists(t, repo, "topic"))
}

func TestBranchCleanupRecountsAfterRemoval(t *testing.T) {
	t.Parallel()
	svc, wt, _, key := nativeRemovalFixture(t)
	run(t, wt.WorktreePath, "git", "commit", "--allow-empty", "-m", "unique")
	run(t, wt.WorktreePath, "git", "branch", "backup")
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), wt, key)
	require.NoError(t, err)
	journal := &swapAfterRemoval{swap: func() { run(t, wt.RepoRoot, "git", "branch", "-D", "backup") }}
	journal.identity = identity
	result, err := svc.removeWorktreeFromDiskRecorded(t.Context(), wt, journal, ownedTabKey{})
	require.NoError(t, err)
	require.NoDirExists(t, wt.WorktreePath)
	require.True(t, localBranchExists(t, wt.RepoRoot, "topic"))
	require.NotEmpty(t, result.GetKeptReason())
	require.Empty(t, result.GetDeletedCommit())
}

func TestRemoveGitWorktreeKeepsForeignRow(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := canonicalRepoDir(t)
	dir := addLinkedWorktree(t, repo, "topic")
	other := canonicalRepoDir(t)
	prior, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{ID: "prior", WorktreePath: dir, RepoRoot: other, RepoGitDir: filepath.Join(other, ".git"), BranchName: "topic"})
	require.NoError(t, err)
	removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))
	require.NoDirExists(t, dir)
	current, err := svc.Queries.GetWorktreeByID(t.Context(), prior.ID)
	require.NoError(t, err)
	require.False(t, current.DeletedAt.Valid)
}

func TestTrackingRejectsEnclosing(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := canonicalRepoDir(t)
	nested := filepath.Join(repo, "nested")
	require.NoError(t, os.Mkdir(nested, 0700))
	common := filepath.Join(repo, ".git")
	stale, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{ID: "stale", WorktreePath: nested, RepoRoot: repo, RepoGitDir: common, BranchName: "old"})
	require.NoError(t, err)
	_, err = verifyTrackedWorktree(t.Context(), svc.Queries, stale, nested, common, currentBranchName(t, repo))
	require.Error(t, err)
	current, err := svc.Queries.GetWorktreeByID(t.Context(), stale.ID)
	require.NoError(t, err)
	require.Equal(t, "old", current.BranchName)
}
