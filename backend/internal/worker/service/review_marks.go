package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/validate"
)

// The review state of a branch: the files that the user viewed, and the comments that the user
// did not send yet. It belongs to a branch of a repository and not to a checkout, so it stays
// when the user moves the worktree or checks the branch out again.

const (
	msgReviewDetachedHead = "Check out a branch to review it."
	msgReviewFileChanged  = "The file changed after you opened it. Look at it again before you mark it."
	msgReviewClaimed      = "Another device or command sends these comments now. Look at them again in a minute."
	msgReviewDraftsGone   = "Another device or command changed these comments. Look at them again, and then send them."
)

// reviewBranch identifies the review state of one branch.
type reviewBranch struct {
	repoRoot string
	// branch is empty while HEAD is detached.
	branch string
}

func reviewBranchOf(ctx context.Context, dir string) (reviewBranch, error) {
	info, err := queryGitPathInfo(ctx, dir)
	if err != nil {
		return reviewBranch{}, err
	}
	return reviewBranch{repoRoot: info.RepoRoot, branch: info.BranchName}, nil
}

// reviewBranchAt answers the branch of the checkout that holds the requested directory. It
// answers the request itself, and returns false, when no branch can hold a review there.
func (svc *Service) reviewBranchAt(ctx context.Context, path string, sender channel.ResponseWriter) (reviewBranch, bool) {
	dir, err := validate.ResolveLiteralPath(path, svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return reviewBranch{}, false
	}
	at, err := reviewBranchOf(ctx, dir)
	if err != nil {
		sendInternalError(sender, err.Error())
		return reviewBranch{}, false
	}
	return at, true
}

// publishReviewChanged tells the open apps of the user that the review of a branch changed.
func (svc *Service) publishReviewChanged(caller channel.Caller, at reviewBranch) {
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishReviewChanged(caller.UserID, at.repoRoot, at.branch)
	}
}

func reviewMarkProto(row db.ReviewMark) *leapmuxv1.ReviewMark {
	return &leapmuxv1.ReviewMark{
		FilePath:        row.FilePath,
		ReviewedBlobOid: row.ReviewedBlobOid,
		ReviewedAtMs:    row.ReviewedAt.UnixMilli(),
	}
}

func (svc *Service) handleListReviewMarks(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListReviewMarksRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	at, ok := svc.reviewBranchAt(ctx, r.GetPath(), sender)
	if !ok {
		return
	}
	// No row has an empty branch, so a detached HEAD has no marks.
	rows, err := svc.Queries.ListReviewMarks(ctx, db.ListReviewMarksParams{
		UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch,
	})
	if err != nil {
		slog.Error("failed to list the review marks", "error", err)
		sendInternalError(sender, "failed to list the review marks")
		return
	}
	response := &leapmuxv1.ListReviewMarksResponse{Marks: make([]*leapmuxv1.ReviewMark, len(rows))}
	for i, row := range rows {
		response.Marks[i] = reviewMarkProto(row)
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleMarkFileReviewed(ctx context.Context, caller channel.Caller, r *leapmuxv1.MarkFileReviewedRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	path, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
	if err != nil {
		sendPermissionDenied(sender, "access denied")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	root, relative, err := gitFileLocation(ctx, path)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	at, err := reviewBranchOf(ctx, root)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	if at.branch == "" {
		sendFailedPrecondition(sender, msgReviewDetachedHead)
		return
	}
	if !r.GetReviewed() {
		if err := svc.Queries.DeleteReviewMark(ctx, db.DeleteReviewMarkParams{
			UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch, FilePath: relative,
		}); err != nil {
			slog.Error("failed to delete a review mark", "error", err)
			sendInternalError(sender, "failed to remove the mark")
			return
		}
		svc.publishReviewChanged(caller, at)
		sendProtoResponse(sender, &leapmuxv1.MarkFileReviewedResponse{})
		return
	}
	// Git keeps the content, so the app can compare a later version with the one that the user saw.
	oid, err := gitutil.HashWorkingFile(ctx, root, relative, true)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	if oid != r.GetExpectedBlobOid() {
		_ = sender.SendError(int32(codes.Aborted), msgReviewFileChanged)
		return
	}
	row := db.ReviewMark{
		UserID:          owner,
		RepoRoot:        at.repoRoot,
		BranchName:      at.branch,
		FilePath:        relative,
		ReviewedBlobOid: oid,
		ReviewedAt:      sqltime.NewSQLiteTime(svc.Clock.Now()),
	}
	if err := svc.Queries.PutReviewMark(ctx, db.PutReviewMarkParams(row)); err != nil {
		slog.Error("failed to store a review mark", "error", err)
		sendInternalError(sender, "failed to store the mark")
		return
	}
	svc.publishReviewChanged(caller, at)
	sendProtoResponse(sender, &leapmuxv1.MarkFileReviewedResponse{Mark: reviewMarkProto(row)})
}

// reviewedBlobSpec returns the object that the user marked as viewed, or "" when the file has
// no mark, or when the user marked its deletion.
func (svc *Service) reviewedBlobSpec(ctx context.Context, caller channel.Caller, root, relative string) (string, error) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return "", nil
	}
	at, err := reviewBranchOf(ctx, root)
	if err != nil || at.branch == "" {
		return "", err
	}
	mark, err := svc.Queries.GetReviewMark(ctx, db.GetReviewMarkParams{
		UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch, FilePath: relative,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the review mark: %w", err)
	}
	return mark.ReviewedBlobOid, nil
}

func reviewDraftProto(row db.ReviewDraftComment) *leapmuxv1.ReviewDraftComment {
	return &leapmuxv1.ReviewDraftComment{
		Id:          row.ID,
		FilePath:    row.FilePath,
		StartLine:   int32(row.StartLine),
		EndLine:     int32(row.EndLine),
		Side:        row.Side,
		QuotedHunk:  row.QuotedHunk,
		Body:        row.Body,
		CreatedAtMs: row.CreatedAt.UnixMilli(),
		Revision:    row.Revision,
	}
}

func (svc *Service) handleListReviewDraftComments(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListReviewDraftCommentsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	at, ok := svc.reviewBranchAt(ctx, r.GetPath(), sender)
	if !ok {
		return
	}
	rows, err := svc.Queries.ListReviewDraftComments(ctx, db.ListReviewDraftCommentsParams{
		UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch,
	})
	if err != nil {
		slog.Error("failed to list the draft comments", "error", err)
		sendInternalError(sender, "failed to list the draft comments")
		return
	}
	response := &leapmuxv1.ListReviewDraftCommentsResponse{Comments: make([]*leapmuxv1.ReviewDraftComment, len(rows))}
	for i, row := range rows {
		response.Comments[i] = reviewDraftProto(row)
	}
	sendProtoResponse(sender, response)
}

// invalidReviewComment says why a comment cannot be stored, or "" when it can.
func invalidReviewComment(comment *leapmuxv1.ReviewDraftComment) string {
	switch {
	case comment == nil:
		return "comment is required"
	case !filepath.IsLocal(filepath.FromSlash(comment.GetFilePath())):
		return "comment.file_path must be a path inside the checkout"
	case comment.GetStartLine() < 1 || comment.GetEndLine() < comment.GetStartLine():
		return "the lines of a comment start at 1, and the last one is not before the first one"
	case comment.GetSide() != leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD && comment.GetSide() != leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW:
		return "comment.side must be OLD or NEW"
	case strings.TrimSpace(comment.GetBody()) == "":
		return "a comment needs a text"
	}
	return ""
}

func (svc *Service) handleSaveReviewDraftComment(ctx context.Context, caller channel.Caller, r *leapmuxv1.SaveReviewDraftCommentRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	comment := r.GetComment()
	if reason := invalidReviewComment(comment); reason != "" {
		sendInvalidArgument(sender, reason)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	at, ok := svc.reviewBranchAt(ctx, r.GetPath(), sender)
	if !ok {
		return
	}
	if at.branch == "" {
		sendFailedPrecondition(sender, msgReviewDetachedHead)
		return
	}
	var row db.ReviewDraftComment
	var err error
	if comment.GetId() == "" {
		row, err = svc.Queries.CreateReviewDraftComment(ctx, db.CreateReviewDraftCommentParams{
			ID:         id.Generate(),
			UserID:     owner,
			RepoRoot:   at.repoRoot,
			BranchName: at.branch,
			FilePath:   comment.GetFilePath(),
			StartLine:  int64(comment.GetStartLine()),
			EndLine:    int64(comment.GetEndLine()),
			Side:       comment.GetSide(),
			QuotedHunk: comment.GetQuotedHunk(),
			Body:       comment.GetBody(),
			CreatedAt:  sqltime.NewSQLiteTime(svc.Clock.Now()),
		})
	} else {
		// A change during a send would be lost, because the sender then deletes the comment.
		err = svc.reviewClaims.change(svc.Clock.Now(), "", []string{comment.GetId()}, func() (err error) {
			row, err = svc.Queries.UpdateReviewDraftComment(ctx, db.UpdateReviewDraftCommentParams{
				ID:         comment.GetId(),
				UserID:     owner,
				RepoRoot:   at.repoRoot,
				BranchName: at.branch,
				FilePath:   comment.GetFilePath(),
				StartLine:  int64(comment.GetStartLine()),
				EndLine:    int64(comment.GetEndLine()),
				Side:       comment.GetSide(),
				QuotedHunk: comment.GetQuotedHunk(),
				Body:       comment.GetBody(),
			})
			return err
		})
	}
	if errors.Is(err, errReviewClaimed) {
		_ = sender.SendError(int32(codes.Aborted), msgReviewClaimed)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		sendNotFoundError(sender, "The comment does not exist on this branch.")
		return
	}
	if err != nil {
		slog.Error("failed to store a draft comment", "error", err)
		sendInternalError(sender, "failed to store the comment")
		return
	}
	svc.publishReviewChanged(caller, at)
	sendProtoResponse(sender, &leapmuxv1.SaveReviewDraftCommentResponse{Comment: reviewDraftProto(row)})
}

// handleClaimReviewDraftComments reserves the comments that the caller sends. Two devices can show
// the same comments, and only one of them gets the claim.
func (svc *Service) handleClaimReviewDraftComments(ctx context.Context, caller channel.Caller, r *leapmuxv1.ClaimReviewDraftCommentsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	ids := slices.Compact(slices.Sorted(slices.Values(r.GetIds())))
	if len(ids) == 0 || r.GetAgentId() == "" {
		sendInvalidArgument(sender, "ids and agent_id are required")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	at, ok := svc.reviewBranchAt(ctx, r.GetPath(), sender)
	if !ok {
		return
	}
	if at.branch == "" {
		sendFailedPrecondition(sender, msgReviewDetachedHead)
		return
	}
	var comments []db.ReviewDraftComment
	claimID, err := svc.reviewClaims.take(svc.Clock.Now(), ids, func() error {
		rows, err := svc.Queries.ListReviewDraftComments(ctx, db.ListReviewDraftCommentsParams{
			UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch,
		})
		if err != nil {
			return err
		}
		comments = slices.DeleteFunc(rows, func(row db.ReviewDraftComment) bool {
			_, claimed := slices.BinarySearch(ids, row.ID)
			return !claimed
		})
		if len(comments) != len(ids) {
			return errReviewDraftsChanged
		}
		return nil
	})
	switch {
	case errors.Is(err, errReviewClaimed):
		_ = sender.SendError(int32(codes.Aborted), msgReviewClaimed)
		return
	case errors.Is(err, errReviewDraftsChanged):
		_ = sender.SendError(int32(codes.Aborted), msgReviewDraftsGone)
		return
	case err != nil:
		slog.Error("failed to claim the draft comments", "error", err)
		sendInternalError(sender, "failed to read the draft comments")
		return
	}
	response := &leapmuxv1.ClaimReviewDraftCommentsResponse{
		ClaimId:  claimID,
		Branch:   at.branch,
		Comments: make([]*leapmuxv1.ReviewDraftComment, len(comments)),
		InputIds: reviewMessageInputIDs(r.GetAgentId(), at.branch, comments),
	}
	for i, row := range comments {
		response.Comments[i] = reviewDraftProto(row)
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleReleaseReviewDraftComments(_ context.Context, _ channel.Caller, r *leapmuxv1.ReleaseReviewDraftCommentsRequest, sender channel.ResponseWriter) {
	svc.reviewClaims.release(r.GetClaimId())
	sendProtoResponse(sender, &leapmuxv1.ReleaseReviewDraftCommentsResponse{})
}

func (svc *Service) handleDeleteReviewDraftComments(ctx context.Context, caller channel.Caller, r *leapmuxv1.DeleteReviewDraftCommentsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	// The deletion holds the lock of every claim, so it must end.
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	var deleted []db.DeleteReviewDraftCommentsRow
	if len(r.GetIds()) > 0 {
		expectedRevisions := r.GetExpectedRevisions()
		err := svc.reviewClaims.change(svc.Clock.Now(), r.GetClaimId(), r.GetIds(), func() error {
			if r.GetClaimId() != "" && len(expectedRevisions) > 0 {
				var unguarded []string
				for _, commentID := range r.GetIds() {
					rev, hasRev := expectedRevisions[commentID]
					if !hasRev {
						unguarded = append(unguarded, commentID)
						continue
					}
					rows, err := svc.Queries.DeleteReviewDraftCommentAtRevision(ctx, db.DeleteReviewDraftCommentAtRevisionParams{
						UserID: owner, ID: commentID, Revision: rev,
					})
					if err != nil {
						return err
					}
					for _, row := range rows {
						deleted = append(deleted, db.DeleteReviewDraftCommentsRow(row))
					}
				}
				if len(unguarded) > 0 {
					rows, err := svc.Queries.DeleteReviewDraftComments(ctx, db.DeleteReviewDraftCommentsParams{UserID: owner, Ids: unguarded})
					if err != nil {
						return err
					}
					deleted = append(deleted, rows...)
				}
				return nil
			}
			var err error
			deleted, err = svc.Queries.DeleteReviewDraftComments(ctx, db.DeleteReviewDraftCommentsParams{UserID: owner, Ids: r.GetIds()})
			return err
		})
		if errors.Is(err, errReviewClaimed) {
			_ = sender.SendError(int32(codes.Aborted), msgReviewClaimed)
			return
		}
		if err != nil {
			slog.Error("failed to delete the draft comments", "error", err)
			sendInternalError(sender, "failed to delete the draft comments")
			return
		}
	}
	if r.GetClaimId() != "" {
		svc.reviewClaims.release(r.GetClaimId())
	}
	branches := map[reviewBranch]bool{}
	for _, row := range deleted {
		branches[reviewBranch{repoRoot: row.RepoRoot, branch: row.BranchName}] = true
	}
	for at := range branches {
		svc.publishReviewChanged(caller, at)
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteReviewDraftCommentsResponse{})
}
