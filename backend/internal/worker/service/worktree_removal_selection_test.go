package service

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/require"
)

func TestReviewedWorktreeRemovalKeepsObservedNewFilesAndKeepsTheBranch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "reviewed-removal")
	ctx := t.Context()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.NoError(t, svc.reviewRemovalEligibility(ctx, info))
	owner := svc.RegisteredBy()
	caller := channel.LocalAgentCaller(owner)
	selection, err := svc.prepareWorktreeRemoval(ctx, owner, info)
	require.NoError(t, err)

	sentinel := filepath.Join(worktree.WorkingDir, "my-untracked-file")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep me"), 0o600))
	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	contents, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(contents))
	require.NoError(t, os.Remove(sentinel))

	selection, err = svc.prepareWorktreeRemoval(ctx, owner, info)
	require.NoError(t, err)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
	require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/reviewed-removal"))
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
}

func TestReviewedWorktreeRemovalWaitsForRetiringTerminal(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "retiring-terminal")
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	selection, err := svc.prepareWorktreeRemoval(ctx, owner, info)
	require.NoError(t, err)
	const terminalID = "retiring-terminal"
	createTerminalForPath(t, svc, terminalID, worktree.WorkingDir)
	params := db.SetTabTeardownPendingParams{
		UserID: owner.String(), WorkerID: svc.WorkerID, TabID: terminalID,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
	}
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: params.UserID, WorkerID: params.WorkerID, TabID: params.TabID, TabType: params.TabType,
		RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
	}))
	_, err = svc.Queries.SetTabTeardownPending(ctx, params)
	require.NoError(t, err)
	_, err = svc.Queries.CloseTerminal(ctx, terminalID)
	require.NoError(t, err)
	live, err := svc.countLiveTabsInWorktree(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.Zero(t, live, "the terminal remains a reference after it leaves the live directory view")

	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	caller := channel.LocalAgentCaller(owner)
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	require.Contains(t, result.GetReviewedErrorHint(), "still stopping")
	require.DirExists(t, worktree.WorkingDir)

	_, err = svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(params))
	require.NoError(t, err)
	selection, err = svc.prepareWorktreeRemoval(ctx, owner, info)
	require.NoError(t, err)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
}

func TestReviewedWorktreeDeletionReportsDirtyCheckoutWithoutPreparingRemoval(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "dirty-for-review")
	file := filepath.Join(worktree.WorkingDir, "untracked.txt")
	require.NoError(t, os.WriteFile(file, []byte("keep me\n"), 0o600))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	response, err := svc.inspectReviewedBranchDeletion(t.Context(), caller, worktree.WorkingDir)
	require.NoError(t, err)
	require.Equal(t, "dirty-for-review", response.GetBranchName())
	require.True(t, response.GetGitState().GetHasUncommittedChanges())
	require.Equal(t, int32(1), response.GetGitState().GetDiffUntracked())
	require.Contains(t, response.GetWorktreeRemovalBlockedReason(), "uncommitted changes")
	require.Empty(t, response.GetRemovalSelectionId())
	require.FileExists(t, file)
}

func TestReviewedWorktreeRemovalRefusesExecutableFiltersBeforeReadingStatus(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("tracked.txt filter=reviewed\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
	require.NoError(t, gitutil.Run(ctx, repo, "add", ".gitattributes", "tracked.txt"))
	require.NoError(t, gitutil.Run(ctx, repo, "commit", "-m", "Set tracked file attributes"))
	worktree := createWorktreeForTest(t, svc, repo, "with-filter")
	owner := svc.RegisteredBy()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	selection, err := svc.prepareWorktreeRemoval(ctx, owner, info)
	require.NoError(t, err)

	filter, marker := gitProgramMarker(t, "clean", "cat")
	require.NoError(t, gitutil.Run(ctx, repo, "config", "filter.reviewed.clean", filter))
	file := filepath.Join(worktree.WorkingDir, "tracked.txt")
	require.NoError(t, os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)))

	caller := channel.LocalAgentCaller(owner)
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir)
	require.NoError(t, err)
	require.Empty(t, review.GetRemovalSelectionId())
	require.Contains(t, review.GetWorktreeRemovalBlockedReason(), "executable Git filters")
	result := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveGitWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	require.Contains(t, result.GetReviewedErrorHint(), "executable Git filters")
	require.NoFileExists(t, marker)
	require.FileExists(t, file)
}
