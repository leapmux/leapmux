package service

import (
	"context"
	"log/slog"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// tabCloseSnapshot retains the evidence captured before a resource disappears.
type tabCloseSnapshot struct {
	TabType leapmuxv1.TabType
	TabID   string
	UserID  string
	// AdmittedAction is the action that the close asked for. Action is the
	// action that the close runs, which is KEEP when the Worker refuses the
	// selected checkout.
	AdmittedAction  leapmuxv1.WorktreeAction
	Action          leapmuxv1.WorktreeAction
	WorkingDir      string
	RootEligible    bool
	RemovalInfo     *gitPathInfo
	Worktree        *db.Worktree
	RemovalIdentity *worktreeRemovalIdentity
	LookupFailed    bool
	Result          *leapmuxv1.TabCloseOutcome
}

// worktreeRemovalCheckpoint records the live branch selected before removal.
type worktreeRemovalCheckpoint struct {
	WorktreeID       string
	WorktreePath     string
	RepoRoot         string
	RepoGitDir       string
	Branch           string
	Commit           string
	DirectoryRemoved bool
}

// worktreeRemovalJournal makes destructive boundaries explicit for every close.
// Ordinary closes retain checkpoints in memory; cancellation persists them.
type worktreeRemovalJournal interface {
	TargetIdentity() *worktreeRemovalIdentity
	// ExpectedHeadCommit returns the commit that the user reviewed before a
	// REMOVE close, and whether the close carries such a pin. The removal
	// refuses a worktree whose HEAD no longer points at a pinned commit.
	ExpectedHeadCommit() (commit string, pinned bool)
	// ForceRemoval reports whether the REMOVE close authorized forced deletion.
	ForceRemoval() bool
	// ReviewedForceReasons returns the force-removal reasons pinned by the user
	// when authorizing ForceRemoval.
	ReviewedForceReasons() []string
	// AcceptsCommitLoss reports whether the force of this removal covers loss.
	// The removal asks under the index lock, immediately before it deletes.
	AcceptsCommitLoss(loss commitLoss) bool
	Checkpoint() *worktreeRemovalCheckpoint
	SaveIntent(context.Context, worktreeRemovalCheckpoint) error
	SaveRemoved(context.Context, worktreeRemovalCheckpoint) error
	TrackingCleanupFailed(error) error
}
type memoryWorktreeRemovalJournal struct {
	checkpoint *worktreeRemovalCheckpoint
	identity   *worktreeRemovalIdentity
	// expectedHeadCommit is the commit that the user reviewed before a REMOVE
	// close, or nil when the close carries no pin. "" pins an unborn HEAD.
	expectedHeadCommit   *string
	forceRemoval         bool
	reviewedForceReasons []string
	// acceptsAnyCommitLoss is for a removal that decides about lost commits
	// without a review.
	acceptsAnyCommitLoss bool
}

func (j *memoryWorktreeRemovalJournal) TargetIdentity() *worktreeRemovalIdentity { return j.identity }

func (j *memoryWorktreeRemovalJournal) ExpectedHeadCommit() (string, bool) {
	if j.expectedHeadCommit == nil {
		return "", false
	}
	return *j.expectedHeadCommit, true
}

func (j *memoryWorktreeRemovalJournal) ForceRemoval() bool { return j.forceRemoval }

func (j *memoryWorktreeRemovalJournal) ReviewedForceReasons() []string { return j.reviewedForceReasons }

func (j *memoryWorktreeRemovalJournal) AcceptsCommitLoss(loss commitLoss) bool {
	return j.acceptsAnyCommitLoss || reviewedForceCovers(j, loss)
}

// reviewedForceCovers reports whether the user authorized the force of journal
// after a review that listed loss.
func reviewedForceCovers(journal worktreeRemovalJournal, loss commitLoss) bool {
	return journal.ForceRemoval() && slices.Contains(journal.ReviewedForceReasons(), loss.String())
}

func (j *memoryWorktreeRemovalJournal) Checkpoint() *worktreeRemovalCheckpoint { return j.checkpoint }
func (j *memoryWorktreeRemovalJournal) SaveIntent(_ context.Context, checkpoint worktreeRemovalCheckpoint) error {
	j.checkpoint = &checkpoint
	return nil
}
func (j *memoryWorktreeRemovalJournal) SaveRemoved(_ context.Context, checkpoint worktreeRemovalCheckpoint) error {
	checkpoint.DirectoryRemoved = true
	j.checkpoint = &checkpoint
	return nil
}

func (*memoryWorktreeRemovalJournal) TrackingCleanupFailed(err error) error {
	slog.Warn("worktree removal succeeded but tracking cleanup failed", "error", err)
	return nil
}

// closeProgressWriteError keeps persistence failure retryable after an external step.
type closeProgressWriteError struct{ cause error }

func (e *closeProgressWriteError) Error() string {
	return "persist worktree-removal progress: " + e.cause.Error()
}
func (e *closeProgressWriteError) Unwrap() error { return e.cause }
