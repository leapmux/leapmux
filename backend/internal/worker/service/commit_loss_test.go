package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

const uncommittedChangesReason = "The worktree has uncommitted or untracked changes"

// commitWork adds count empty commits to HEAD of dir and returns the new HEAD.
func commitWork(t *testing.T, dir string, count int) string {
	t.Helper()
	for range count {
		run(t, dir, "git", "commit", "--allow-empty", "-m", "work")
	}
	return headCommitOf(t, dir)
}

// addDetachedWorktree adds a linked worktree of repo with a detached HEAD.
func addDetachedWorktree(t *testing.T, repo string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "detached")
	run(t, repo, "git", "worktree", "add", "--detach", dir)
	return dir
}

// makeCountUnreadable gives repo a tag whose commit is missing, so that Git
// cannot read every ref that could hold a commit.
func makeCountUnreadable(t *testing.T, repo string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "refs", "tags", "broken"), []byte(strings.Repeat("1", 40)+"\n"), 0o600))
}

// assertForceRequired asserts one refusal that a caller can repeat with force.
func assertForceRequired(t *testing.T, w *testResponseWriter, message string) {
	t.Helper()
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_FORCE_REQUIRED, w.errors[0].reason)
	assert.Equal(t, message, w.errors[0].message)
}

func dispatchDeleteBranch(d testRPCDispatcher, request *leapmuxv1.DeleteBranchRequest) *testResponseWriter {
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, request, w)
	return w
}

func inspectBranchDeletionViaRPC(t *testing.T, d testRPCDispatcher, request *leapmuxv1.InspectBranchDeletionRequest) *leapmuxv1.InspectBranchDeletionResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, request, w)
	return decodeResponse(t, w, &leapmuxv1.InspectBranchDeletionResponse{})
}

func TestCommitLossReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		loss   commitLoss
		reason string
	}{
		{commitLoss{branch: "feat", commits: 1}, `Branch "feat" has 1 commit that no other branch, tag, or remote holds`},
		{commitLoss{branch: "feature/login", commits: 2}, `Branch "feature/login" has 2 commits that no other branch, tag, or remote holds`},
		{commitLoss{commits: 1}, "The detached HEAD has 1 commit that no branch, tag, or remote holds"},
		{commitLoss{commits: 12}, "The detached HEAD has 12 commits that no branch, tag, or remote holds"},
		{commitLoss{branch: "feat", countFailed: true}, `The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "feat"`},
		{commitLoss{countFailed: true}, "The Worker could not check whether a branch, a tag, or a remote holds the commits of the detached HEAD"},
	} {
		assert.Equal(t, tc.reason, tc.loss.String())
	}
}

func TestDeleteBranchNeedsForceToLoseCommits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// prepare changes repo, whose HEAD is main, and returns the branch to
		// delete.
		prepare  func(t *testing.T, repo string) string
		switchTo string
		// reason is the refusal without force, or "" when the deletion loses
		// nothing.
		reason string
	}{
		{
			name: "unique commits of a branch that is not checked out",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "switch", "-c", "feat")
				commitWork(t, repo, 2)
				run(t, repo, "git", "switch", "main")
				return "feat"
			},
			reason: `Branch "feat" has 2 commits that no other branch, tag, or remote holds`,
		},
		{
			name: "a unique commit of the current branch",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "switch", "-c", "feature/login")
				commitWork(t, repo, 1)
				return "feature/login"
			},
			reason: `Branch "feature/login" has 1 commit that no other branch, tag, or remote holds`,
		},
		{
			name: "a unique commit of the current branch with a selected target",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "branch", "stable")
				run(t, repo, "git", "switch", "-c", "feat")
				commitWork(t, repo, 1)
				return "feat"
			},
			switchTo: "stable",
			reason:   `Branch "feat" has 1 commit that no other branch, tag, or remote holds`,
		},
		{
			name: "an unreadable count",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "branch", "feat")
				makeCountUnreadable(t, repo)
				return "feat"
			},
			reason: `The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "feat"`,
		},
		{
			name: "commits that only a symbolic ref to the branch also shows",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "switch", "-c", "feat")
				commitWork(t, repo, 1)
				run(t, repo, "git", "symbolic-ref", "refs/heads/alias", "refs/heads/feat")
				run(t, repo, "git", "switch", "main")
				return "feat"
			},
			reason: `Branch "feat" has 1 commit that no other branch, tag, or remote holds`,
		},
		{
			name: "commits that another local branch holds",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "switch", "-c", "feat")
				commitWork(t, repo, 2)
				run(t, repo, "git", "branch", "holder")
				run(t, repo, "git", "switch", "main")
				return "feat"
			},
		},
		{
			name: "commits that a remote-tracking ref holds",
			prepare: func(t *testing.T, repo string) string {
				run(t, repo, "git", "switch", "-c", "feat")
				run(t, repo, "git", "update-ref", "refs/remotes/origin/feat", commitWork(t, repo, 2))
				return "feat"
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, d, _ := setupTestService(t)
			repo := initRepo(t)
			branch := tc.prepare(t, repo)
			tip := strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/"+branch))
			head, refs := run(t, repo, "git", "symbolic-ref", "HEAD"), run(t, repo, "git", "for-each-ref", "refs/heads")
			request := &leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: branch, SwitchToBranch: tc.switchTo}

			w := dispatchDeleteBranch(d, request)
			if tc.reason != "" {
				assertForceRequired(t, w, "force deletion is required: "+tc.reason)
				assert.Equal(t, head, run(t, repo, "git", "symbolic-ref", "HEAD"), "the refusal comes before the checkout")
				assert.Equal(t, refs, run(t, repo, "git", "for-each-ref", "refs/heads"))
				request.Force = true
				w = dispatchDeleteBranch(d, request)
			}

			result := decodeResponse(t, w, &leapmuxv1.DeleteBranchResponse{})
			assert.Empty(t, result.GetDeletionError())
			assert.Equal(t, tip, result.GetDeletedCommit())
			assert.False(t, localBranchExists(t, repo, branch))
			// The reported commit restores the branch.
			run(t, repo, "git", "branch", branch, result.GetDeletedCommit())
			assert.Equal(t, refs, run(t, repo, "git", "for-each-ref", "refs/heads"))
		})
	}
}

func TestDeleteBranchComparesTheReviewedTipAlsoWithForce(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := initRepo(t)
	run(t, repo, "git", "switch", "-c", "feat")
	reviewed := commitWork(t, repo, 1)
	later := commitWork(t, repo, 1)

	w := dispatchDeleteBranch(d, &leapmuxv1.DeleteBranchRequest{
		Path: repo, BranchToDelete: "feat", SwitchToBranch: "main", ReviewedTip: &reviewed, Force: true,
	})

	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Equal(t, errBranchReviewChanged.Error(), w.errors[0].message)
	assert.Equal(t, "refs/heads/feat\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
	assert.Equal(t, later, headCommitOf(t, repo))
}

// A hook that moves the branch during the checkout adds commits that no check
// covered, so the deletion stops also without a reviewed tip.
func TestDeleteBranchKeepsABranchThatMovesDuringTheCheckout(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		repo := initRepo(t)
		run(t, repo, "git", "branch", "holder")
		run(t, repo, "git", "switch", "-c", "feat")
		commitWork(t, repo, 1)
		moved := headCommitOf(t, repo)
		run(t, repo, "git", "reset", "--hard", "main")
		hooks := t.TempDir()
		run(t, repo, "git", "config", "core.hooksPath", hooks)
		testutil.WriteExecutable(t, filepath.Join(hooks, "post-checkout"), "#!/bin/sh\ngit update-ref refs/heads/feat "+moved+"\n")
		_, d, _ := setupTestService(t)

		result := decodeResponse(t, dispatchDeleteBranch(d, &leapmuxv1.DeleteBranchRequest{
			Path: repo, BranchToDelete: "feat", SwitchToBranch: "main", Force: force,
		}), &leapmuxv1.DeleteBranchResponse{})

		assert.Contains(t, result.GetDeletionError(), "checkout succeeded, but the deletion stopped because the branch moved to another commit")
		assert.Empty(t, result.GetDeletedCommit())
		assert.Equal(t, "main", result.GetCheckedOutBranch())
		assert.Equal(t, moved, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/feat")))
	}
}

func TestInspectBranchDeletionReportsLostCommits(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 2 commits that no other branch, tag, or remote holds`
	want := &leapmuxv1.CommitLoss{Reason: reason, CommitCount: 2}
	for _, prepare := range []bool{false, true} {
		name := "plain"
		if prepare {
			name = "with a prepared removal"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, d, _ := setupTestService(t)
			primary := initRepo(t)
			clean := inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: primary, PrepareWorktreeRemoval: prepare})
			assert.Equal(t, int32(1), clean.GetCommitLoss().GetCommitCount(), "the only branch holds the only commit")
			run(t, primary, "git", "switch", "-c", "feat")
			assert.Nil(t, inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: primary, PrepareWorktreeRemoval: prepare}).GetCommitLoss())
			commitWork(t, primary, 2)

			response := inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: primary, PrepareWorktreeRemoval: prepare})

			assert.False(t, response.GetIsWorktree())
			assert.True(t, proto.Equal(want, response.GetCommitLoss()), "%v", response.GetCommitLoss())
			assert.Nil(t, response.GetWorktreeRemovalVerdict())

			repo := initRepo(t)
			worktree := addLinkedWorktree(t, repo, "feat")
			commitWork(t, worktree, 2)

			response = inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: worktree, PrepareWorktreeRemoval: prepare})

			assert.True(t, response.GetIsWorktree())
			assert.True(t, proto.Equal(want, response.GetCommitLoss()), "%v", response.GetCommitLoss())
			force := response.GetWorktreeRemovalVerdict().GetForceRequired()
			assert.Equal(t, []string{reason}, force.GetReasons())
			assert.True(t, proto.Equal(want, force.GetCommitLoss()), "%v", force.GetCommitLoss())
		})
	}
}

func TestInspectBranchDeletionReportsAnUnreadableCount(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := initRepo(t)
	run(t, repo, "git", "switch", "-c", "feat")
	makeCountUnreadable(t, repo)

	loss := inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: repo}).GetCommitLoss()

	require.NotNil(t, loss)
	assert.Equal(t, `The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "feat"`, loss.GetReason())
	assert.Zero(t, loss.GetCommitCount())
}

func TestReviewedRemovalNeedsForceToLoseCommits(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := addLinkedWorktree(t, repo, "feat")
	tip := commitWork(t, worktree, 2)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	remove := func(selection string, force bool) *leapmuxv1.RemoveReviewedWorktreeResponse {
		return svc.removeReviewedWorktree(t.Context(), caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: worktree, RemovalSelectionId: selection, Force: force,
		}, worktree)
	}
	review := inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: worktree, PrepareWorktreeRemoval: true})
	require.NotEmpty(t, review.GetRemovalSelectionId())

	refused := remove(review.GetRemovalSelectionId(), false)
	assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refused.GetOutcome())
	assert.Equal(t, `force deletion is required: Branch "feat" has 2 commits that no other branch, tag, or remote holds`, refused.GetErrorHint())
	assert.DirExists(t, worktree)
	assert.True(t, localBranchExists(t, repo, "feat"))

	confirmed := remove(review.GetRemovalSelectionId(), true)
	assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
	assert.True(t, proto.Equal(&leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: tip}, confirmed.GetBranchCleanup()), "%v", confirmed.GetBranchCleanup())
	assert.NoDirExists(t, worktree)
	assert.False(t, localBranchExists(t, repo, "feat"))
}

// Two branches can hold the commits of each other. Each deletion alone loses
// nothing, so the second one must count again.
func TestReviewedRemovalCountsAgainAfterAnotherHolderIsGone(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := initRepo(t)
	first := addLinkedWorktree(t, repo, "first")
	tip := commitWork(t, first, 1)
	second := filepath.Join(t.TempDir(), "second")
	run(t, repo, "git", "worktree", "add", "-b", "second", second, tip)
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	selections := map[string]string{}
	for _, dir := range []string{first, second} {
		review := inspectBranchDeletionViaRPC(t, d, &leapmuxv1.InspectBranchDeletionRequest{Path: dir, PrepareWorktreeRemoval: true})
		require.Nil(t, review.GetWorktreeRemovalVerdict())
		selections[dir] = review.GetRemovalSelectionId()
	}
	remove := func(dir string, force bool) *leapmuxv1.RemoveReviewedWorktreeResponse {
		return svc.removeReviewedWorktree(t.Context(), caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: dir, RemovalSelectionId: selections[dir], Force: force,
		}, dir)
	}
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, remove(first, false).GetOutcome())

	unforced := remove(second, false)
	assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, unforced.GetOutcome())
	assert.Equal(t, `force deletion is required: Branch "second" has 1 commit that no other branch, tag, or remote holds`, unforced.GetErrorHint())
	// The user reviewed no lost commit, so the force does not cover it.
	forced := remove(second, true)
	assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, forced.GetOutcome())
	assert.Equal(t, "the checkout state changed after review. Review it again before deleting it", forced.GetErrorHint())
	assert.DirExists(t, second)
	assert.True(t, localBranchExists(t, repo, "second"))
}

func TestInspectTabsCloseReportsLostCommitsWithoutAPrompt(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "feat")
	commitWork(t, fx.wtDir, 1)
	const reason = `Branch "feat" has 1 commit that no other branch, tag, or remote holds`
	inspect := func(prepare bool) *leapmuxv1.InspectTabsCloseResponse {
		w := newTestWriter()
		dispatch(fx.d, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
			Tabs: []*leapmuxv1.TabIdent{agentTabIdent(fx.tabID)}, PrepareCheckoutActions: prepare,
		}, w)
		response := decodeResponse(t, w, &leapmuxv1.InspectTabsCloseResponse{})
		require.Len(t, response.GetCheckouts(), 1)
		require.Len(t, response.GetItems(), 1)
		return response
	}

	// The app compares a prepared review with a plain one, so both report the
	// same verdict.
	for _, prepare := range []bool{true, false} {
		response := inspect(prepare)
		force := response.GetCheckouts()[0].GetWorktreeRemovalVerdict().GetForceRequired()
		assert.Equal(t, []string{reason}, force.GetReasons())
		assert.True(t, proto.Equal(&leapmuxv1.CommitLoss{Reason: reason, CommitCount: 1}, force.GetCommitLoss()), "%v", force.GetCommitLoss())
		assert.False(t, response.GetItems()[0].GetShouldPrompt(), "a close that keeps the worktree loses no commit")
	}

	require.NoError(t, os.WriteFile(filepath.Join(fx.wtDir, "untracked.txt"), []byte("work\n"), 0o600))
	response := inspect(true)
	assert.Equal(t, []string{uncommittedChangesReason, reason}, response.GetCheckouts()[0].GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
	assert.True(t, response.GetItems()[0].GetShouldPrompt(), "uncommitted changes still prompt")
}

func TestCloseTabNeedsForceToLoseCommits(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 2 commits that no other branch, tag, or remote holds`
	for _, tc := range []struct {
		name     string
		force    bool
		reviewed []string
		message  string
	}{
		{name: "without force", message: "Worktree kept: force delete is required"},
		{name: "with force and other reviewed reasons", force: true, reviewed: []string{uncommittedChangesReason}, message: "Worktree kept: it changed after the review"},
		{name: "with force and a smaller reviewed loss", force: true, reviewed: []string{`Branch "feat" has 1 commit that no other branch, tag, or remote holds`}, message: "Worktree kept: it changed after the review"},
		{name: "with force and the reviewed loss", force: true, reviewed: []string{reason}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "feat")
			tip := commitWork(t, fx.wtDir, 2)
			row, err := fx.svc.Queries.GetWorktreeByID(t.Context(), fx.wtID)
			require.NoError(t, err)

			outcome := closeTabAndWait(t, fx.svc, fx.d, &leapmuxv1.CloseTabRequest{
				Tab:                  agentTabIdent(fx.tabID),
				WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
				ExpectedHeadCommit:   &tip,
				ForceWorktreeRemoval: tc.force,
				ReviewedForceReasons: tc.reviewed,
			})

			if tc.message == "" {
				assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), outcome)
				assert.True(t, proto.Equal(&leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: tip}, outcome.GetBranchCleanup()), "%v", outcome.GetBranchCleanup())
				assert.Empty(t, outcome.GetDetachedHeadCommit())
				assert.NoDirExists(t, fx.wtDir)
				assert.False(t, localBranchExists(t, row.RepoRoot, "feat"))
				return
			}
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval())
			assert.Equal(t, tc.message, outcome.GetFailureMessage())
			assert.Equal(t, reason, outcome.GetFailureDetail())
			assert.Nil(t, outcome.GetBranchCleanup())
			assert.DirExists(t, fx.wtDir)
			assert.True(t, localBranchExists(t, row.RepoRoot, "feat"))
		})
	}
}

func TestCloseTabKeepsTheCommitsOfADetachedHeadWithoutForce(t *testing.T) {
	t.Parallel()
	const reason = "The detached HEAD has 1 commit that no branch, tag, or remote holds"
	for _, force := range []bool{false, true} {
		fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "feat")
		run(t, fx.wtDir, "git", "switch", "--detach")
		tip := commitWork(t, fx.wtDir, 1)
		review, err := fx.svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, fx.tabID, "")
		require.NoError(t, err)
		require.Equal(t, []string{reason}, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
		request := &leapmuxv1.CloseTabRequest{
			Tab:                agentTabIdent(fx.tabID),
			WorktreeAction:     leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			ExpectedHeadCommit: new(review.GetHeadCommit()),
		}
		if force {
			request.ForceWorktreeRemoval, request.ReviewedForceReasons = true, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons()
		}

		outcome := closeTabAndWait(t, fx.svc, fx.d, request)

		if force {
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), outcome)
			assert.Equal(t, tip, outcome.GetDetachedHeadCommit())
			assert.Nil(t, outcome.GetBranchCleanup())
			assert.NoDirExists(t, fx.wtDir)
			continue
		}
		assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval())
		assert.Equal(t, reason, outcome.GetFailureDetail())
		assert.Empty(t, outcome.GetDetachedHeadCommit())
		assert.DirExists(t, fx.wtDir)
	}
}

// The checks before the index lock can pass while another deletion removes the
// last other holder. The count under the lock decides.
func TestCloseTabCountsLostCommitsUnderTheIndexLock(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 1 commit that no other branch, tag, or remote holds`
	for _, tc := range []struct {
		name    string
		force   bool
		message string
	}{
		{name: "without force", message: "Worktree kept: force delete is required"},
		{name: "with force that reviewed no loss", force: true, message: "Worktree kept: it changed after the review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "feat")
			tip := commitWork(t, fx.wtDir, 1)
			run(t, fx.wtDir, "git", "branch", "holder")
			fx.svc.beforeWorktreeRemovalFn = func() { run(t, fx.wtDir, "git", "branch", "-D", "holder") }

			outcome := closeTabAndWait(t, fx.svc, fx.d, &leapmuxv1.CloseTabRequest{
				Tab:                  agentTabIdent(fx.tabID),
				WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
				ExpectedHeadCommit:   &tip,
				ForceWorktreeRemoval: tc.force,
			})

			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval())
			assert.Equal(t, tc.message, outcome.GetFailureMessage())
			assert.Equal(t, reason, outcome.GetFailureDetail())
			assert.DirExists(t, fx.wtDir)
			assert.Equal(t, tip, headCommitOf(t, fx.wtDir))
		})
	}
}

func TestCloseTabCountsLostCommitsAfterFinalInventory(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 1 commit that no other branch, tag, or remote holds`
	for _, tc := range []struct {
		name    string
		force   bool
		review  []string
		message string
	}{
		{name: "without force", message: worktreeNeedsForce},
		{name: "with force and no reviewed loss", force: true, message: worktreeChangedAfterReview},
		{name: "with force and the reviewed loss", force: true, review: []string{reason}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "feat")
			fx.svc.GitRepos.Stop()
			row, err := fx.svc.Queries.GetWorktreeByID(t.Context(), fx.wtID)
			require.NoError(t, err)
			tip := commitWork(t, fx.wtDir, 1)
			run(t, fx.wtDir, "git", "branch", "holder")
			fx.svc.afterWorktreeBranchProbeFn = func() {
				fx.svc.Queries = db.New(&copyBeforeTracking{DBTX: fx.svc.DB, query: "ListTrackedWorktreePaths", swap: func() {
					run(t, row.RepoRoot, "git", "branch", "-D", "holder")
				}})
			}

			outcome := closeTabAndWait(t, fx.svc, fx.d, &leapmuxv1.CloseTabRequest{
				Tab:                  agentTabIdent(fx.tabID),
				WorktreeAction:       leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
				ExpectedHeadCommit:   &tip,
				ForceWorktreeRemoval: tc.force,
				ReviewedForceReasons: tc.review,
			})

			require.False(t, localBranchExists(t, row.RepoRoot, "holder"), "the final inventory must have run")
			if tc.message == "" {
				require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), outcome)
				assert.Equal(t, tip, outcome.GetBranchCleanup().GetDeletedCommit())
				assert.NoDirExists(t, fx.wtDir)
				assert.False(t, localBranchExists(t, row.RepoRoot, "feat"))
				return
			}
			require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval(), outcome)
			assert.Equal(t, tc.message, outcome.GetFailureMessage())
			assert.Equal(t, reason, outcome.GetFailureDetail())
			assert.Nil(t, outcome.GetBranchCleanup())
			require.DirExists(t, fx.wtDir)
			assert.Equal(t, tip, headCommitOf(t, fx.wtDir))
			assert.True(t, localBranchExists(t, row.RepoRoot, "feat"))
		})
	}
}

func TestRemoveGitWorktreeNeedsForceToLoseDetachedCommits(t *testing.T) {
	t.Parallel()
	const refusal = "force deletion is required: The detached HEAD has 2 commits that no branch, tag, or remote holds. Pass --force to remove it anyway"
	for _, keepBranch := range []bool{false, true} {
		_, d, _ := setupTestService(t)
		repo := initRepo(t)
		dir := addDetachedWorktree(t, repo)
		tip := commitWork(t, dir, 2)
		request := &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, KeepBranch: keepBranch}

		assertForceRequired(t, dispatchRemoveGitWorktree(d, request), refusal)
		assert.DirExists(t, dir)

		request.Force = true
		response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, request))
		assert.NoDirExists(t, dir)
		assert.Nil(t, response.GetBranchCleanup())
		assert.Equal(t, tip, response.GetDetachedHeadCommit())
		run(t, repo, "git", "branch", "rescued", response.GetDetachedHeadCommit())
	}
}

func TestRemoveGitWorktreeReportsEveryForceReasonAtOnce(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "feat")
	commitWork(t, dir, 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("work\n"), 0o600))

	assertForceRequired(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}),
		"force deletion is required: "+uncommittedChangesReason+`; Branch "feat" has 1 commit that no other branch, tag, or remote holds. Pass --force to remove it anyway. Add --keep-branch to keep the branch`)
	assertForceRequired(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, KeepBranch: true}),
		"force deletion is required: "+uncommittedChangesReason+". Pass --force to remove it anyway")
}

func TestRemoveGitWorktreeRefusesAnUnreadableCount(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "feat")
	tip := headCommitOf(t, dir)
	makeCountUnreadable(t, repo)

	assertForceRequired(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}),
		`force deletion is required: The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "feat". Pass --force to remove it anyway, or --keep-branch to keep the branch`)
	assert.DirExists(t, dir)

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true}))
	assert.Equal(t, tip, response.GetBranchCleanup().GetDeletedCommit())
	assert.False(t, localBranchExists(t, repo, "feat"))
}

// The count under the index lock refuses a branch that lost its last other
// holder after the first check.
func TestRemoveGitWorktreeCountsLostCommitsUnderTheIndexLock(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "feat")
	commitWork(t, dir, 1)
	run(t, dir, "git", "branch", "holder")
	svc.beforeGitIndexLockFn = func(string) {
		if localBranchExists(t, repo, "holder") {
			run(t, repo, "git", "branch", "-D", "holder")
		}
	}

	assertForceRequired(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}),
		`force deletion is required: Branch "feat" has 1 commit that no other branch, tag, or remote holds. Pass --force to remove it anyway, or --keep-branch to keep the branch`)
	assert.DirExists(t, dir)
	assert.True(t, localBranchExists(t, repo, "feat"))
}

func TestRemoveGitWorktreeRechecksAfterFinalInventory(t *testing.T) {
	t.Parallel()
	t.Run("detached tip", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		repo := initRepo(t)
		dir := addLinkedWorktree(t, repo, "topic")
		svc.GitRepos.Stop()
		var detached string
		svc.beforeGitIndexLockFn = func(string) {
			svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "ListTrackedWorktreePaths", swap: func() {
				run(t, dir, "git", "checkout", "--detach")
				detached = commitWork(t, dir, 1)
			}})
		}

		w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir})
		require.NotEmpty(t, detached, "the final inventory must have run")
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Equal(t, errSelectedWorktreeChanged.Error(), w.errors[0].message)
		require.Empty(t, w.responses)
		require.DirExists(t, dir)
		assert.Equal(t, detached, headCommitOf(t, dir))
		assert.Empty(t, strings.TrimSpace(run(t, repo, "git", "for-each-ref", "--contains", detached, "--format=%(refname)")))
		assert.True(t, localBranchExists(t, repo, "topic"))
	})
	t.Run("lost alternate ref", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		repo := initRepo(t)
		dir := addUnmergedWorktree(t, repo, "topic")
		run(t, dir, "git", "branch", "holder")
		svc.GitRepos.Stop()
		svc.beforeGitIndexLockFn = func(string) {
			svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "ListTrackedWorktreePaths", swap: func() {
				run(t, repo, "git", "branch", "-D", "holder")
			}})
		}

		w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir})
		assert.False(t, localBranchExists(t, repo, "holder"))
		assertUnmergedRefusal(t, w, repo, dir, "topic")
	})
}

// A close that interrupts the startup removes the created worktree itself.
func TestRollbackGitModeAfterCloseNeedsForceToLoseCommits(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		svc, _, _ := setupTestService(t)
		repo := initRepo(t)
		created := createWorktreeForTest(t, svc, repo, "feat")
		commitWork(t, created.WorkingDir, 1)
		disposition := removeWorktreeOnClose
		if force {
			disposition = forceRemoveWorktreeOnClose
		}

		svc.rollbackGitModeAfterClose(created, disposition)

		assert.Equal(t, !force, localBranchExists(t, repo, "feat"))
		if force {
			assert.NoDirExists(t, created.WorkingDir)
		} else {
			assert.DirExists(t, created.WorkingDir)
		}
	}
}

// The automatic rollback deletes a branch that still points at the commit it
// was created from. That restores the refs, so it needs no force, also when no
// other ref holds the commit.
func TestAutomaticRollbackRestoresTheRefsOfADetachedBase(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	run(t, repo, "git", "switch", "--detach")
	base := commitWork(t, repo, 1)
	refs := run(t, repo, "git", "for-each-ref")
	created := createWorktreeForTest(t, svc, repo, "feat")
	require.Equal(t, base, headCommitOf(t, created.WorkingDir))

	svc.rollbackGitMode(created)

	assert.NoDirExists(t, created.WorkingDir)
	assert.Equal(t, refs, run(t, repo, "git", "for-each-ref"))
	assert.Equal(t, base, headCommitOf(t, repo))
}

// The cancellation of a pending creation stores the force and the reviewed
// reasons, and runs the same removal.
func TestCreationCancellationNeedsForceToLoseCommits(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 1 commit that no other branch, tag, or remote holds`
	for _, tc := range []struct {
		name     string
		force    bool
		reviewed []string
		message  string
	}{
		{name: "without force", message: "Worktree kept: force delete is required"},
		{name: "with force that reviewed no loss", force: true, message: "Worktree kept: it changed after the review"},
		{name: "with force and the reviewed loss", force: true, reviewed: []string{reason}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := createWorktreeForTest(t, svc, repo, "feat")
			tip := commitWork(t, worktree.WorkingDir, 1)
			row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
			reviewed, err := encodeReviewedForceReasons(tc.reviewed)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET cancel_force_worktree_removal = ?, cancel_reviewed_force_reasons = ? WHERE tab_id = ?`, tc.force, reviewed, row.TabID)
			require.NoError(t, err)

			outcome, err := svc.runCreationCancellation(t.Context(), row)

			require.NoError(t, err, "a refusal finishes the cancellation")
			if tc.message != "" {
				assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, outcome.GetWorktreeRemoval())
				assert.Equal(t, tc.message, outcome.GetFailureMessage())
				assert.Equal(t, reason, outcome.GetFailureDetail())
				assert.DirExists(t, worktree.WorkingDir)
				assert.True(t, localBranchExists(t, repo, "feat"))
				return
			}
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), outcome)
			assert.Equal(t, tip, outcome.GetBranchCleanup().GetDeletedCommit())
			assert.NoDirExists(t, worktree.WorkingDir)
		})
	}
}

// A resumed cancellation can report a surviving branch, but it cannot
// delete the branch once the registration has gone.
func TestResumedCancellationKeepsAnExistingBranch(t *testing.T) {
	t.Parallel()
	const reason = `Branch "feat" has 1 commit that no other branch, tag, or remote holds`
	const failRemoved = `CREATE TRIGGER fail_removed BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_extract(CAST(NEW.cancel_progress_payload AS TEXT), '$.Removal.DirectoryRemoved') = 1 BEGIN SELECT RAISE(ABORT, 'interrupted'); END`
	const failTracking = `CREATE TRIGGER fail_removed BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'interrupted'); END`
	for _, tc := range []struct {
		name string
		// trigger interrupts the first attempt after the directory is gone.
		trigger string
		// recreate gives the branch back that the first attempt deleted.
		recreate   bool
		keepHolder bool
		reviewed   []string
		kept       string
	}{
		{name: "before the Worker recorded the removal", trigger: failRemoved, kept: branchKeptResumed},
		{name: "after the Worker recorded the removal", trigger: failTracking, recreate: true, kept: branchKeptResumed},
		{name: "with the holder", trigger: failRemoved, keepHolder: true, kept: branchKeptResumed},
		{name: "with the reviewed loss", trigger: failRemoved, reviewed: []string{reason}, kept: branchKeptResumed},
		{name: "after the first attempt deleted the branch", trigger: failTracking},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := createWorktreeForTest(t, svc, repo, "feat")
			tip := commitWork(t, worktree.WorkingDir, 1)
			run(t, worktree.WorkingDir, "git", "branch", "holder")
			row := savedPayloadCancellation(t, svc, worktree.WorkingDir)
			reviewed, err := encodeReviewedForceReasons(tc.reviewed)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), `UPDATE tab_creations SET cancel_force_worktree_removal = ?, cancel_reviewed_force_reasons = ? WHERE tab_id = ?`, len(tc.reviewed) > 0, reviewed, row.TabID)
			require.NoError(t, err)
			_, err = svc.DB.ExecContext(t.Context(), tc.trigger)
			require.NoError(t, err)
			_, err = svc.runCreationCancellation(t.Context(), row)
			require.ErrorContains(t, err, "interrupted")
			require.NoDirExists(t, worktree.WorkingDir)
			if tc.recreate {
				run(t, repo, "git", "branch", "feat", tip)
			}
			if !tc.keepHolder {
				run(t, repo, "git", "branch", "-D", "holder")
			}
			_, err = svc.DB.ExecContext(t.Context(), `DROP TRIGGER fail_removed`)
			require.NoError(t, err)

			outcome, err := svc.runCreationCancellation(t.Context(), row)

			require.NoError(t, err)
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval(), outcome)
			want := &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", KeptReason: tc.kept}
			if tc.kept == "" {
				if !canConfirmMissingBranch(t, repo) {
					require.Empty(t, outcome.GetBranchCleanup().GetDeletedCommit())
					require.Contains(t, outcome.GetBranchCleanup().GetKeptReason(), "could not confirm")
					require.False(t, localBranchExists(t, repo, "feat"))
					return
				}
				want.DeletedCommit = tip
			}
			assert.True(t, proto.Equal(want, outcome.GetBranchCleanup()), "%v", outcome.GetBranchCleanup())
			assert.Equal(t, tc.kept != "", localBranchExists(t, repo, "feat"))
		})
	}
}

func TestDeleteBranchRefusesAMissingBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := initRepo(t)
	run(t, repo, "git", "branch", "feat")
	// Feat is another name than feat, also when the file system ignores the case.
	for _, branch := range []string{"missing", "Feat"} {
		for _, force := range []bool{false, true} {
			w := dispatchDeleteBranch(d, &leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: branch, Force: force})

			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
			assert.Contains(t, w.errors[0].message, `local branch "`+branch+`" does not exist`)
		}
	}
	assert.True(t, localBranchExists(t, repo, "feat"))
}

func TestReadCommitLossReturnsACancellation(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	info, err := queryGitPathInfo(t.Context(), repo)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	loss, err := readCommitLoss(ctx, gitutil.Repository{GitDir: info.CommonDir}, "main", info.HeadSHA)

	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, loss, "a canceled count is no force reason")
}

func TestResumedCancellationKeepsReplacementBranch(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"record removal", "tracking"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			wt := createWorktreeForTest(t, svc, repo, "topic")
			tip := headCommitOf(t, repo)
			row := savedPayloadCancellation(t, svc, wt.WorkingDir)
			trigger := `CREATE TRIGGER interrupt BEFORE UPDATE OF cancel_progress_payload ON tab_creations WHEN json_extract(CAST(NEW.cancel_progress_payload AS TEXT), '$.Removal.DirectoryRemoved') = 1 BEGIN SELECT RAISE(ABORT, 'interrupted'); END`
			if boundary == "tracking" {
				trigger = `CREATE TRIGGER interrupt BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'interrupted'); END`
			}
			ctx := t.Context()
			_, err := svc.DB.ExecContext(ctx, trigger)
			require.NoError(t, err)
			_, err = svc.runCreationCancellation(ctx, row)
			require.ErrorContains(t, err, "interrupted")
			require.NoDirExists(t, wt.WorkingDir)
			_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER interrupt")
			require.NoError(t, err)
			substituteCommonRepository(t, repo, false)
			result, err := svc.runCreationCancellation(ctx, row)
			require.NoError(t, err)
			require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
			again, err := svc.runCreationCancellation(ctx, row)
			require.NoError(t, err)
			require.True(t, proto.Equal(result, again))
			require.NoDirExists(t, filepath.Join(repo, ".git", "worktrees"))
			assertReplacementBranch(t, repo, tip, result.GetBranchCleanup())
		})
	}
}
