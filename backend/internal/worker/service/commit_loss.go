package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// commitLoss is what the deletion of a local branch, or of a worktree with a
// detached HEAD, loses: the commits that no other local branch, no tag, and no
// remote-tracking ref holds. Such a deletion needs an explicit force.
type commitLoss struct {
	// branch is the deleted branch, or "" for a detached HEAD.
	branch string
	// commits is the number of lost commits, or 0 when countFailed is set.
	commits int32
	// countFailed means that Git could not count the commits. The deletion then
	// needs the same force as a known loss.
	countFailed bool
}

// readCommitLoss reports what the deletion of branch at tip loses, or nil when
// it loses nothing. An empty branch selects a detached HEAD, and an empty tip
// selects an unborn HEAD. It is the only check of that rule.
//
// Another ref can stop holding the commits at any time, so a deletion calls
// this under the index lock of repository. The error is always the end of ctx.
func readCommitLoss(ctx context.Context, repository gitutil.Repository, branch, tip string) (*commitLoss, error) {
	commits, err := repository.CountLostCommits(ctx, branch, tip)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, errors.Join(ctxErr, err)
		}
		slog.Warn("could not count the commits that a deletion loses; it needs the force", "branch", branch, "tip", tip, "error", err)
		return &commitLoss{branch: branch, countFailed: true}, nil
	}
	if commits == 0 {
		return nil, nil
	}
	return &commitLoss{branch: branch, commits: commits}, nil
}

// String is the reason that the user reads, without a final period.
func (l commitLoss) String() string {
	if l.countFailed {
		if l.branch == "" {
			return "The Worker could not check whether a branch, a tag, or a remote holds the commits of the detached HEAD"
		}
		return fmt.Sprintf("The Worker could not check whether another branch, a tag, or a remote holds the commits of branch %q", l.branch)
	}
	noun := "commits"
	if l.commits == 1 {
		noun = "commit"
	}
	if l.branch == "" {
		return fmt.Sprintf("The detached HEAD has %d %s that no branch, tag, or remote holds", l.commits, noun)
	}
	return fmt.Sprintf("Branch %q has %d %s that no other branch, tag, or remote holds", l.branch, l.commits, noun)
}

func (l *commitLoss) toProto() *leapmuxv1.CommitLoss {
	if l == nil {
		return nil
	}
	return &leapmuxv1.CommitLoss{Reason: l.String(), CommitCount: l.commits}
}

// commitLossError refuses a deletion that loses commits without the force that
// covers them.
type commitLossError struct{ loss commitLoss }

func (e *commitLossError) Error() string {
	return "force deletion is required: " + e.loss.String()
}
