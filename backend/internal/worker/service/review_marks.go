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

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/reviewmessage"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/validate"
)

// The review state of a branch or workspace: the files that the user viewed, and the universal
// draft comments that the user did not send yet. Branch marks stay tied to a repository branch,
// while draft comments can belong to a branch, a workspace, or both.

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

// reviewScope identifies the branch and/or workspace scope for a ReviewChanged event.
type reviewScope struct {
	repoRoot    string
	branch      string
	workspaceID string
}

type reviewStatusError struct {
	code    codes.Code
	message string
}

func (e *reviewStatusError) Error() string { return e.message }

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

// publishReviewChanged tells the open apps of the user that the review of a branch or workspace changed.
func (svc *Service) publishReviewChanged(caller channel.Caller, scope reviewScope) {
	if svc.PrivateEvents != nil {
		svc.PrivateEvents.PublishReviewChanged(caller.UserID, scope.repoRoot, scope.branch, scope.workspaceID)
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
		svc.publishReviewChanged(caller, reviewScope{repoRoot: at.repoRoot, branch: at.branch})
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
	svc.publishReviewChanged(caller, reviewScope{repoRoot: at.repoRoot, branch: at.branch})
	sendProtoResponse(sender, &leapmuxv1.MarkFileReviewedResponse{Mark: reviewMarkProto(row)})
}

// reviewedBlobSpec returns the object that the user marked as viewed, or "" when the file has
// no mark, or when the user marked its deletion.
func (svc *Service) reviewedBlobSpec(ctx context.Context, userID userid.UserID, root, relative string) (string, error) {
	owner, ok := userid.OwnerFilter(userID)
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

type reviewAnchorColumns struct {
	anchorKind           leapmuxv1.ReviewCommentAnchorKind
	filePath             string
	workingDir           string
	diffBase             string
	side                 *leapmuxv1.ReviewCommentSide
	oldStartLine         int64
	oldEndLine           int64
	newStartLine         int64
	newEndLine           int64
	quoteExact           string
	quotePrefix          string
	quoteSuffix          string
	artifactID           string
	artifactRevisionID   string
	artifactOrdinal      int64
	artifactTitle        string
	artifactElementID    string
	artifactElementLabel string
	chatAgentID          string
	chatAgentTitle       string
	chatMessageSeq       int64
	chatMessageID        string
	terminalID           string
	terminalTitle        string
	terminalLineCount    int64
}

func reviewAnchorColumnsOf(anchor *leapmuxv1.ReviewCommentAnchor) reviewAnchorColumns {
	switch target := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		side := a.GetSide()
		return reviewAnchorColumns{
			anchorKind:   leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF,
			filePath:     a.GetFilePath(),
			workingDir:   a.GetWorkingDir(),
			diffBase:     a.GetDiffBase(),
			side:         &side,
			oldStartLine: int64(a.GetOldStartLine()),
			oldEndLine:   int64(a.GetOldEndLine()),
			newStartLine: int64(a.GetNewStartLine()),
			newEndLine:   int64(a.GetNewEndLine()),
		}
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		a := target.FileLines
		return reviewAnchorColumns{
			anchorKind:   leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_LINES,
			filePath:     a.GetFilePath(),
			workingDir:   a.GetWorkingDir(),
			diffBase:     a.GetDiffBase(),
			newStartLine: int64(a.GetStartLine()),
			newEndLine:   int64(a.GetEndLine()),
		}
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		a := target.FileQuote
		return reviewAnchorColumns{
			anchorKind:   leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_QUOTE,
			filePath:     a.GetFilePath(),
			workingDir:   a.GetWorkingDir(),
			newStartLine: int64(a.GetStartLine()),
			newEndLine:   int64(a.GetEndLine()),
			quoteExact:   a.GetQuoteExact(),
			quotePrefix:  a.GetQuotePrefix(),
			quoteSuffix:  a.GetQuoteSuffix(),
		}
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		a := target.Artifact
		return reviewAnchorColumns{
			anchorKind:           leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_ARTIFACT,
			artifactID:           a.GetArtifactId(),
			artifactRevisionID:   a.GetArtifactRevisionId(),
			artifactOrdinal:      int64(a.GetArtifactOrdinal()),
			artifactTitle:        a.GetArtifactTitle(),
			artifactElementID:    a.GetElementId(),
			artifactElementLabel: a.GetElementLabel(),
			quoteExact:           a.GetQuoteExact(),
			quotePrefix:          a.GetQuotePrefix(),
			quoteSuffix:          a.GetQuoteSuffix(),
		}
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		a := target.ChatMessage
		return reviewAnchorColumns{
			anchorKind:     leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_CHAT_MESSAGE,
			chatAgentID:    a.GetAgentId(),
			chatAgentTitle: a.GetAgentTitle(),
			chatMessageSeq: int64(a.GetMessageSeq()),
			chatMessageID:  a.GetMessageId(),
			quoteExact:     a.GetQuoteExact(),
			quotePrefix:    a.GetQuotePrefix(),
			quoteSuffix:    a.GetQuoteSuffix(),
		}
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		a := target.Terminal
		return reviewAnchorColumns{
			anchorKind:        leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_TERMINAL,
			workingDir:        a.GetWorkingDir(),
			terminalID:        a.GetTerminalId(),
			terminalTitle:     a.GetTerminalTitle(),
			terminalLineCount: int64(a.GetLineCount()),
		}
	default:
		return reviewAnchorColumns{}
	}
}

func reviewAnchorProto(row db.ReviewDraftComment) *leapmuxv1.ReviewCommentAnchor {
	switch row.AnchorKind {
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF:
		var side leapmuxv1.ReviewCommentSide
		if row.Side != nil {
			side = *row.Side
		}
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
				FileDiff: &leapmuxv1.FileDiffAnchor{
					FilePath:     row.FilePath,
					WorkingDir:   row.WorkingDir,
					DiffBase:     row.DiffBase,
					Side:         side,
					OldStartLine: int32(row.OldStartLine),
					OldEndLine:   int32(row.OldEndLine),
					NewStartLine: int32(row.NewStartLine),
					NewEndLine:   int32(row.NewEndLine),
				},
			},
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_LINES:
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_FileLines{
				FileLines: &leapmuxv1.FileLinesAnchor{
					FilePath:   row.FilePath,
					WorkingDir: row.WorkingDir,
					DiffBase:   row.DiffBase,
					StartLine:  int32(row.NewStartLine),
					EndLine:    int32(row.NewEndLine),
				},
			},
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_QUOTE:
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_FileQuote{
				FileQuote: &leapmuxv1.FileQuoteAnchor{
					FilePath:    row.FilePath,
					WorkingDir:  row.WorkingDir,
					StartLine:   int32(row.NewStartLine),
					EndLine:     int32(row.NewEndLine),
					QuoteExact:  row.QuoteExact,
					QuotePrefix: row.QuotePrefix,
					QuoteSuffix: row.QuoteSuffix,
				},
			},
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_ARTIFACT:
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_Artifact{
				Artifact: &leapmuxv1.ArtifactAnchor{
					ArtifactId:         row.ArtifactID,
					ArtifactRevisionId: row.ArtifactRevisionID,
					ArtifactOrdinal:    row.ArtifactOrdinal,
					ArtifactTitle:      row.ArtifactTitle,
					ElementId:          row.ArtifactElementID,
					ElementLabel:       row.ArtifactElementLabel,
					QuoteExact:         row.QuoteExact,
					QuotePrefix:        row.QuotePrefix,
					QuoteSuffix:        row.QuoteSuffix,
				},
			},
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_CHAT_MESSAGE:
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_ChatMessage{
				ChatMessage: &leapmuxv1.ChatMessageAnchor{
					AgentId:     row.ChatAgentID,
					AgentTitle:  row.ChatAgentTitle,
					MessageSeq:  row.ChatMessageSeq,
					MessageId:   row.ChatMessageID,
					QuoteExact:  row.QuoteExact,
					QuotePrefix: row.QuotePrefix,
					QuoteSuffix: row.QuoteSuffix,
				},
			},
		}
	case leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_TERMINAL:
		return &leapmuxv1.ReviewCommentAnchor{
			Target: &leapmuxv1.ReviewCommentAnchor_Terminal{
				Terminal: &leapmuxv1.TerminalAnchor{
					TerminalId:    row.TerminalID,
					TerminalTitle: row.TerminalTitle,
					WorkingDir:    row.WorkingDir,
					LineCount:     int32(row.TerminalLineCount),
				},
			},
		}
	default:
		return nil
	}
}

func reviewDraftAttachmentProto(row db.ReviewDraftCommentAttachment, includeData bool) *leapmuxv1.ReviewDraftAttachment {
	out := &leapmuxv1.ReviewDraftAttachment{
		Id:        row.ID,
		Filename:  row.Filename,
		MimeType:  row.MimeType,
		SizeBytes: row.SizeBytes,
	}
	if includeData {
		out.Data = row.Data
	}
	return out
}

func reviewDraftAttachmentMetaProto(row db.ListReviewDraftCommentAttachmentMetaByCommentIDsRow) *leapmuxv1.ReviewDraftAttachment {
	return &leapmuxv1.ReviewDraftAttachment{
		Id:        row.ID,
		Filename:  row.Filename,
		MimeType:  row.MimeType,
		SizeBytes: row.SizeBytes,
	}
}

func reviewDraftProto(row db.ReviewDraftComment, attachments []*leapmuxv1.ReviewDraftAttachment) *leapmuxv1.ReviewDraftComment {
	return &leapmuxv1.ReviewDraftComment{
		Id:          row.ID,
		WorkspaceId: row.WorkspaceID,
		RepoRoot:    row.RepoRoot,
		BranchName:  row.BranchName,
		Anchor:      reviewAnchorProto(row),
		QuotedHunk:  row.QuotedHunk,
		Body:        row.Body,
		Attachments: attachments,
		CreatedAtMs: row.CreatedAt.UnixMilli(),
		Revision:    row.Revision,
	}
}

func isFileAnchor(anchor *leapmuxv1.ReviewCommentAnchor) bool {
	switch anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff,
		*leapmuxv1.ReviewCommentAnchor_FileLines,
		*leapmuxv1.ReviewCommentAnchor_FileQuote:
		return true
	default:
		return false
	}
}

func containsNull(values ...string) bool {
	for _, value := range values {
		if strings.ContainsRune(value, '\x00') {
			return true
		}
	}
	return false
}

func validateFileAnchorPaths(filePath, workingDir, repoRoot, homeDir string) *reviewStatusError {
	var resolvedDir string
	if workingDir != "" {
		var err error
		resolvedDir, err = validate.ResolveLiteralPath(workingDir, homeDir)
		if err != nil {
			return &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
		}
	}
	if repoRoot != "" {
		if !filepath.IsLocal(filepath.FromSlash(filePath)) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment file_path must be a path inside the checkout"}
		}
		return nil
	}
	if workingDir == "" {
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment working_dir is required for non-Git file comments"}
	}
	nativeFile := filepath.FromSlash(filePath)
	if filepath.IsAbs(nativeFile) {
		if _, err := validate.ResolveLiteralPath(nativeFile, homeDir); err != nil {
			return &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
		}
		return nil
	}
	if !filepath.IsLocal(nativeFile) {
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment file_path must stay inside working_dir"}
	}
	if _, err := validate.ResolveLiteralPath(filepath.Join(resolvedDir, nativeFile), homeDir); err != nil {
		return &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
	}
	return nil
}

func validateIncomingAttachments(attachments []*leapmuxv1.ReviewDraftAttachment) *reviewStatusError {
	for _, att := range attachments {
		if att == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "attachment is required"}
		}
		if att.GetId() != "" {
			return &reviewStatusError{code: codes.InvalidArgument, message: "new attachments must not set id"}
		}
		fn, mt := att.GetFilename(), att.GetMimeType()
		if fn == "" || len(fn) > inputqueue.MaxAttachmentFilenameBytes || containsNull(fn) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "attachment filename is invalid"}
		}
		if mt == "" || len(mt) > inputqueue.MaxAttachmentMIMETypeBytes || containsNull(mt) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "attachment mime_type is invalid"}
		}
		if len(att.GetData()) == 0 && att.GetSizeBytes() > 0 {
			return &reviewStatusError{code: codes.InvalidArgument, message: "attachment data is required"}
		}
	}
	return nil
}

// invalidReviewComment says why a comment cannot be stored, or nil when it can.
func invalidReviewComment(comment *leapmuxv1.ReviewDraftComment, repoRoot, homeDir string) *reviewStatusError {
	if comment == nil {
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment is required"}
	}
	if strings.TrimSpace(comment.GetBody()) == "" {
		return &reviewStatusError{code: codes.InvalidArgument, message: "a comment needs a text"}
	}
	if containsNull(comment.GetBody(), comment.GetQuotedHunk()) {
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment text contains a null character"}
	}
	if err := validateIncomingAttachments(comment.GetAttachments()); err != nil {
		return err
	}

	if err := invalidAnchorStructure(comment.GetAnchor(), comment.GetQuotedHunk()); err != nil {
		return err
	}
	return invalidAnchorPaths(comment.GetAnchor(), repoRoot, homeDir)
}

// invalidAnchorPaths refuses a file anchor whose path leaves its checkout or its working
// directory. Only the Worker that holds the file can check it, because another Worker can have
// another path syntax.
func invalidAnchorPaths(anchor *leapmuxv1.ReviewCommentAnchor, repoRoot, homeDir string) *reviewStatusError {
	filePath, workingDir, ok := fileAnchorPaths(anchor)
	if !ok {
		return nil
	}
	return validateFileAnchorPaths(filePath, workingDir, repoRoot, homeDir)
}

// fileAnchorPaths gives the paths of a file anchor. ok is false for every other anchor.
func fileAnchorPaths(anchor *leapmuxv1.ReviewCommentAnchor) (filePath, workingDir string, ok bool) {
	switch target := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		return target.FileDiff.GetFilePath(), target.FileDiff.GetWorkingDir(), true
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		return target.FileLines.GetFilePath(), target.FileLines.GetWorkingDir(), true
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		return target.FileQuote.GetFilePath(), target.FileQuote.GetWorkingDir(), true
	default:
		return "", "", false
	}
}

// invalidAnchorStructure checks the required fields, the line ranges, and the text of an anchor.
// It reads no path. excerpt is the quoted text beside the anchor, which a terminal anchor requires.
func invalidAnchorStructure(anchor *leapmuxv1.ReviewCommentAnchor, excerpt string) *reviewStatusError {
	if filePath, _, ok := fileAnchorPaths(anchor); ok && filePath == "" {
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment file_path is required"}
	}
	switch target := anchor.GetTarget().(type) {
	case *leapmuxv1.ReviewCommentAnchor_FileDiff:
		a := target.FileDiff
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.file_diff is required"}
		}
		if containsNull(a.GetFilePath(), a.GetWorkingDir(), a.GetDiffBase()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		switch a.GetSide() {
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_OLD:
			if a.GetOldStartLine() < 1 || a.GetOldEndLine() < a.GetOldStartLine() || a.GetNewStartLine() != 0 || a.GetNewEndLine() != 0 {
				return &reviewStatusError{code: codes.InvalidArgument, message: "OLD diff comments require old lines starting at 1 and zero new lines"}
			}
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW:
			if a.GetNewStartLine() < 1 || a.GetNewEndLine() < a.GetNewStartLine() || a.GetOldStartLine() != 0 || a.GetOldEndLine() != 0 {
				return &reviewStatusError{code: codes.InvalidArgument, message: "NEW diff comments require new lines starting at 1 and zero old lines"}
			}
		case leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_BOTH:
			if a.GetOldStartLine() < 1 || a.GetOldEndLine() < a.GetOldStartLine() || a.GetNewStartLine() < 1 || a.GetNewEndLine() < a.GetNewStartLine() {
				return &reviewStatusError{code: codes.InvalidArgument, message: "BOTH diff comments require valid old and new line ranges"}
			}
		default:
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.file_diff.side must be OLD, NEW, or BOTH"}
		}
	case *leapmuxv1.ReviewCommentAnchor_FileLines:
		a := target.FileLines
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.file_lines is required"}
		}
		if containsNull(a.GetFilePath(), a.GetWorkingDir(), a.GetDiffBase()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		if a.GetStartLine() < 1 || a.GetEndLine() < a.GetStartLine() {
			return &reviewStatusError{code: codes.InvalidArgument, message: "the lines of a comment start at 1, and the last one is not before the first one"}
		}
	case *leapmuxv1.ReviewCommentAnchor_FileQuote:
		a := target.FileQuote
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.file_quote is required"}
		}
		if containsNull(a.GetFilePath(), a.GetWorkingDir(), a.GetQuoteExact(), a.GetQuotePrefix(), a.GetQuoteSuffix()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		if a.GetQuoteExact() == "" {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.file_quote.quote_exact is required"}
		}
		validLines := (a.GetStartLine() == 0 && a.GetEndLine() == 0) || (a.GetStartLine() >= 1 && a.GetEndLine() >= a.GetStartLine())
		if !validLines {
			return &reviewStatusError{code: codes.InvalidArgument, message: "optional file_quote lines must both be 0 or form a valid 1-based range"}
		}
	case *leapmuxv1.ReviewCommentAnchor_Artifact:
		a := target.Artifact
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.artifact is required"}
		}
		if containsNull(a.GetArtifactId(), a.GetArtifactRevisionId(), a.GetArtifactTitle(), a.GetElementId(), a.GetElementLabel(), a.GetQuoteExact(), a.GetQuotePrefix(), a.GetQuoteSuffix()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		if a.GetArtifactId() == "" || a.GetArtifactRevisionId() == "" || a.GetArtifactTitle() == "" || a.GetArtifactOrdinal() < 1 {
			return &reviewStatusError{code: codes.InvalidArgument, message: "artifact anchor requires artifact_id, artifact_revision_id, artifact_title, and artifact_ordinal >= 1"}
		}
	case *leapmuxv1.ReviewCommentAnchor_ChatMessage:
		a := target.ChatMessage
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.chat_message is required"}
		}
		if containsNull(a.GetAgentId(), a.GetAgentTitle(), a.GetMessageId(), a.GetQuoteExact(), a.GetQuotePrefix(), a.GetQuoteSuffix()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		if a.GetAgentId() == "" || a.GetAgentTitle() == "" || a.GetMessageSeq() < 1 {
			return &reviewStatusError{code: codes.InvalidArgument, message: "chat_message anchor requires agent_id, agent_title, and message_seq >= 1"}
		}
	case *leapmuxv1.ReviewCommentAnchor_Terminal:
		a := target.Terminal
		if a == nil {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor.terminal is required"}
		}
		if containsNull(a.GetTerminalId(), a.GetTerminalTitle(), a.GetWorkingDir()) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "comment anchor contains a null character"}
		}
		if a.GetTerminalId() == "" || a.GetTerminalTitle() == "" || a.GetLineCount() < 1 {
			return &reviewStatusError{code: codes.InvalidArgument, message: "terminal anchor requires terminal_id, terminal_title, and line_count >= 1"}
		}
		// The output scrolls away, so the anchor alone cannot show what the user selected.
		if excerpt == "" {
			return &reviewStatusError{code: codes.InvalidArgument, message: "a terminal anchor requires the selected text"}
		}
	default:
		return &reviewStatusError{code: codes.InvalidArgument, message: "comment.anchor is required"}
	}
	return nil
}

func (svc *Service) resolveCheckoutBranchesBestEffort(ctx context.Context, paths []string) ([]reviewBranch, *reviewStatusError) {
	if len(paths) > contracts.MaxCheckoutRootPaths {
		return nil, &reviewStatusError{
			code:    codes.InvalidArgument,
			message: fmt.Sprintf("checkout_paths accepts at most %d entries", contracts.MaxCheckoutRootPaths),
		}
	}
	seenDirs := make(map[string]struct{}, len(paths))
	uniqueDirs := make([]string, 0, len(paths))
	for _, rawPath := range paths {
		if rawPath == "" {
			continue
		}
		dir, err := validate.ResolveLiteralPath(rawPath, svc.HomeDir)
		if err != nil {
			return nil, &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
		}
		if _, dup := seenDirs[dir]; dup {
			continue
		}
		seenDirs[dir] = struct{}{}
		uniqueDirs = append(uniqueDirs, dir)
	}
	if len(uniqueDirs) == 0 {
		return nil, nil
	}

	resolved := make([]reviewBranch, len(uniqueDirs))
	if len(uniqueDirs) == 1 {
		if at, err := reviewBranchOf(ctx, uniqueDirs[0]); err == nil && at.branch != "" {
			resolved[0] = at
		}
	} else {
		var g errgroup.Group
		g.SetLimit(4)
		for i, dir := range uniqueDirs {
			g.Go(func() error {
				if at, err := reviewBranchOf(ctx, dir); err == nil && at.branch != "" {
					resolved[i] = at
				}
				return nil
			})
		}
		_ = g.Wait()
	}

	seenBranches := make(map[reviewBranch]struct{}, len(resolved))
	var branches []reviewBranch
	for _, at := range resolved {
		if at.branch == "" {
			continue
		}
		if _, dup := seenBranches[at]; dup {
			continue
		}
		seenBranches[at] = struct{}{}
		branches = append(branches, at)
	}
	return branches, nil
}

func (svc *Service) loadAttachmentMetaByCommentIDs(ctx context.Context, rows []db.ReviewDraftComment) (map[string][]*leapmuxv1.ReviewDraftAttachment, error) {
	out := make(map[string][]*leapmuxv1.ReviewDraftAttachment)
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	metaRows, err := svc.Queries.ListReviewDraftCommentAttachmentMetaByCommentIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, meta := range metaRows {
		out[meta.CommentID] = append(out[meta.CommentID], reviewDraftAttachmentMetaProto(meta))
	}
	return out, nil
}

func (svc *Service) handleListReviewDraftComments(ctx context.Context, caller channel.Caller, r *leapmuxv1.ListReviewDraftCommentsRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	if len(caller.Agents) > 0 && (r.GetWorkspaceId() != "" || len(r.GetCheckoutPaths()) > 0) {
		sendPermissionDenied(sender, msgReviewWorkspaceByAgent)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	var rows []db.ReviewDraftComment
	if r.GetWorkspaceId() != "" {
		branches, statusErr := svc.resolveCheckoutBranchesBestEffort(ctx, r.GetCheckoutPaths())
		if statusErr != nil {
			_ = sender.SendError(int32(statusErr.code), statusErr.message)
			return
		}
		wsRows, err := svc.Queries.ListReviewDraftCommentsByWorkspace(ctx, db.ListReviewDraftCommentsByWorkspaceParams{
			UserID:      owner,
			WorkspaceID: r.GetWorkspaceId(),
		})
		if err != nil {
			slog.Error("failed to list workspace draft comments", "error", err)
			sendInternalError(sender, "failed to list the draft comments")
			return
		}
		seen := make(map[string]struct{}, len(wsRows))
		for _, row := range wsRows {
			seen[row.ID] = struct{}{}
			rows = append(rows, row)
		}
		for _, at := range branches {
			branchRows, err := svc.Queries.ListReviewDraftComments(ctx, db.ListReviewDraftCommentsParams{
				UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch,
			})
			if err != nil {
				slog.Error("failed to list branch draft comments for workspace", "error", err)
				sendInternalError(sender, "failed to list the draft comments")
				return
			}
			for _, row := range branchRows {
				if row.WorkspaceID != "" {
					continue
				}
				if _, dup := seen[row.ID]; dup {
					continue
				}
				seen[row.ID] = struct{}{}
				rows = append(rows, row)
			}
		}
	} else {
		at, ok := svc.reviewBranchAt(ctx, r.GetPath(), sender)
		if !ok {
			return
		}
		var err error
		rows, err = svc.Queries.ListReviewDraftComments(ctx, db.ListReviewDraftCommentsParams{
			UserID: owner, RepoRoot: at.repoRoot, BranchName: at.branch,
		})
		if err != nil {
			slog.Error("failed to list the draft comments", "error", err)
			sendInternalError(sender, "failed to list the draft comments")
			return
		}
	}

	attMeta, err := svc.loadAttachmentMetaByCommentIDs(ctx, rows)
	if err != nil {
		slog.Error("failed to load draft comment attachment metadata", "error", err)
		sendInternalError(sender, "failed to list the draft comments")
		return
	}
	response := &leapmuxv1.ListReviewDraftCommentsResponse{Comments: make([]*leapmuxv1.ReviewDraftComment, len(rows))}
	for i, row := range rows {
		response.Comments[i] = reviewDraftProto(row, attMeta[row.ID])
	}
	sendProtoResponse(sender, response)
}

func (svc *Service) handleGetReviewDraftAttachment(ctx context.Context, caller channel.Caller, r *leapmuxv1.GetReviewDraftAttachmentRequest, sender channel.ResponseWriter) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		sendPermissionDenied(sender, "access denied")
		return
	}
	if r.GetCommentId() == "" || r.GetAttachmentId() == "" {
		sendInvalidArgument(sender, "comment_id and attachment_id are required")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	if _, err := svc.Queries.GetReviewDraftCommentByID(ctx, db.GetReviewDraftCommentByIDParams{
		ID:     r.GetCommentId(),
		UserID: owner,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "The comment does not exist.")
			return
		}
		slog.Error("failed to verify draft comment ownership", "error", err)
		sendInternalError(sender, "failed to read the attachment")
		return
	}
	att, err := svc.Queries.GetReviewDraftCommentAttachment(ctx, db.GetReviewDraftCommentAttachmentParams{
		CommentID: r.GetCommentId(),
		ID:        r.GetAttachmentId(),
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			sendNotFoundError(sender, "The attachment does not exist.")
			return
		}
		slog.Error("failed to load draft comment attachment", "error", err)
		sendInternalError(sender, "failed to read the attachment")
		return
	}
	sendProtoResponse(sender, &leapmuxv1.GetReviewDraftAttachmentResponse{
		Attachment: reviewDraftAttachmentProto(att, true),
	})
}

func validateSingleCommentBudget(candidate *leapmuxv1.ReviewDraftComment, totalAttachments int, totalAttachmentBytes, payloadBudget int64) *reviewStatusError {
	if totalAttachments > contracts.MaxAgentInputAttachmentsPerItem {
		return &reviewStatusError{
			code:    codes.InvalidArgument,
			message: fmt.Sprintf("a draft comment accepts at most %d attachments", contracts.MaxAgentInputAttachmentsPerItem),
		}
	}
	compiledBytes := int64(len(reviewmessage.FormatMessage([]*leapmuxv1.ReviewDraftComment{candidate}, reviewmessage.WorstCasePart)))
	if compiledBytes+totalAttachmentBytes > contracts.MaxAgentInputItemBytes {
		return &reviewStatusError{
			code:    codes.InvalidArgument,
			message: fmt.Sprintf("the draft comment and its attachments exceed the %d-byte input limit", contracts.MaxAgentInputItemBytes),
		}
	}
	if payloadBudget > 0 {
		// Estimate the serialized ClaimReviewDraftCommentsResponse size for this single comment
		// without duplicating up to 10 MiB of attachment bytes in memory. Each attachment's `data`
		// field adds tag + length varint (at most 8 bytes) plus its raw byte count.
		placeholderInputID := strings.Repeat("x", 64)
		prospective := &leapmuxv1.ClaimReviewDraftCommentsResponse{
			ClaimId:  strings.Repeat("x", id.GeneratedLength),
			Comments: []*leapmuxv1.ReviewDraftComment{candidate},
			InputIds: []string{placeholderInputID, placeholderInputID, placeholderInputID},
		}
		estimatedSize := int64(proto.Size(prospective)) + totalAttachmentBytes + int64(totalAttachments)*8
		if estimatedSize > payloadBudget {
			return &reviewStatusError{
				code:    codes.InvalidArgument,
				message: "the draft comment and its attachments exceed the channel response payload budget",
			}
		}
	}
	return nil
}

func appendIncomingAttachmentPreview(meta []*leapmuxv1.ReviewDraftAttachment, incoming []*leapmuxv1.ReviewDraftAttachment) ([]*leapmuxv1.ReviewDraftAttachment, int64) {
	var addedBytes int64
	for _, att := range incoming {
		sz := int64(len(att.GetData()))
		addedBytes += sz
		meta = append(meta, &leapmuxv1.ReviewDraftAttachment{
			Filename:  att.GetFilename(),
			MimeType:  att.GetMimeType(),
			SizeBytes: sz,
		})
	}
	return meta, addedBytes
}

func insertReviewDraftAttachments(ctx context.Context, qtx *db.Queries, commentID string, startOrdinal int64, incoming []*leapmuxv1.ReviewDraftAttachment) ([]*leapmuxv1.ReviewDraftAttachment, error) {
	result := make([]*leapmuxv1.ReviewDraftAttachment, 0, len(incoming))
	for i, att := range incoming {
		data := att.GetData()
		if data == nil {
			data = []byte{}
		}
		inserted, err := qtx.InsertReviewDraftCommentAttachment(ctx, db.InsertReviewDraftCommentAttachmentParams{
			ID:        id.Generate(),
			CommentID: commentID,
			Ordinal:   startOrdinal + int64(i),
			Filename:  att.GetFilename(),
			MimeType:  att.GetMimeType(),
			Data:      data,
			SizeBytes: int64(len(data)),
		})
		if err != nil {
			return nil, err
		}
		result = append(result, &leapmuxv1.ReviewDraftAttachment{
			Id:        inserted.ID,
			Filename:  inserted.Filename,
			MimeType:  inserted.MimeType,
			SizeBytes: inserted.SizeBytes,
		})
	}
	return result, nil
}

func isFileAnchorKind(anchorKind leapmuxv1.ReviewCommentAnchorKind) bool {
	return anchorKind == leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_DIFF ||
		anchorKind == leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_LINES ||
		anchorKind == leapmuxv1.ReviewCommentAnchorKind_REVIEW_COMMENT_ANCHOR_KIND_FILE_QUOTE
}

func (svc *Service) saveNewReviewDraftComment(ctx context.Context, owner userid.UserID, workspaceID string, r *leapmuxv1.SaveReviewDraftCommentRequest, payloadBudget int64) (db.ReviewDraftComment, []*leapmuxv1.ReviewDraftAttachment, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
	}
	comment := r.GetComment()
	var repoRoot, branchName string
	if isFileAnchor(comment.GetAnchor()) {
		if r.GetPath() != "" {
			dir, err := validate.ResolveLiteralPath(r.GetPath(), svc.HomeDir)
			if err != nil {
				return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
			}
			at, err := reviewBranchOf(ctx, dir)
			if err == nil && at.branch != "" {
				repoRoot, branchName = at.repoRoot, at.branch
			} else if workspaceID == "" {
				if err == nil {
					return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.FailedPrecondition, message: msgReviewDetachedHead}
				}
				return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.Internal, message: err.Error()}
			}
		} else if workspaceID == "" {
			return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.InvalidArgument, message: "path or workspace_id is required"}
		}
	} else if workspaceID == "" {
		return db.ReviewDraftComment{}, nil, &reviewStatusError{code: codes.InvalidArgument, message: "workspace_id is required for non-file draft comments"}
	}

	if statusErr := invalidReviewComment(comment, repoRoot, svc.HomeDir); statusErr != nil {
		return db.ReviewDraftComment{}, nil, statusErr
	}

	incoming := comment.GetAttachments()
	metaPreview, incomingBytes := appendIncomingAttachmentPreview(make([]*leapmuxv1.ReviewDraftAttachment, 0, len(incoming)), incoming)
	candidate := &leapmuxv1.ReviewDraftComment{
		Id:          "candidate",
		WorkspaceId: workspaceID,
		RepoRoot:    repoRoot,
		BranchName:  branchName,
		Anchor:      comment.GetAnchor(),
		QuotedHunk:  comment.GetQuotedHunk(),
		Body:        comment.GetBody(),
		Attachments: metaPreview,
	}
	if statusErr := validateSingleCommentBudget(candidate, len(incoming), incomingBytes, payloadBudget); statusErr != nil {
		return db.ReviewDraftComment{}, nil, statusErr
	}

	cols := reviewAnchorColumnsOf(comment.GetAnchor())
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return db.ReviewDraftComment{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := svc.Queries.WithTx(tx)

	row, err := qtx.CreateReviewDraftComment(ctx, db.CreateReviewDraftCommentParams{
		ID:                   id.Generate(),
		UserID:               ownerID,
		WorkspaceID:          workspaceID,
		RepoRoot:             repoRoot,
		BranchName:           branchName,
		AnchorKind:           cols.anchorKind,
		FilePath:             cols.filePath,
		WorkingDir:           cols.workingDir,
		DiffBase:             cols.diffBase,
		Side:                 cols.side,
		OldStartLine:         cols.oldStartLine,
		OldEndLine:           cols.oldEndLine,
		NewStartLine:         cols.newStartLine,
		NewEndLine:           cols.newEndLine,
		QuoteExact:           cols.quoteExact,
		QuotePrefix:          cols.quotePrefix,
		QuoteSuffix:          cols.quoteSuffix,
		ArtifactID:           cols.artifactID,
		ArtifactRevisionID:   cols.artifactRevisionID,
		ArtifactOrdinal:      cols.artifactOrdinal,
		ArtifactTitle:        cols.artifactTitle,
		ArtifactElementID:    cols.artifactElementID,
		ArtifactElementLabel: cols.artifactElementLabel,
		ChatAgentID:          cols.chatAgentID,
		ChatAgentTitle:       cols.chatAgentTitle,
		ChatMessageSeq:       cols.chatMessageSeq,
		ChatMessageID:        cols.chatMessageID,
		TerminalID:           cols.terminalID,
		TerminalTitle:        cols.terminalTitle,
		TerminalLineCount:    cols.terminalLineCount,
		QuotedHunk:           comment.GetQuotedHunk(),
		Body:                 comment.GetBody(),
		CreatedAt:            sqltime.NewSQLiteTime(svc.Clock.Now()),
	})
	if err != nil {
		return db.ReviewDraftComment{}, nil, err
	}
	resultMeta, err := insertReviewDraftAttachments(ctx, qtx, row.ID, 0, incoming)
	if err != nil {
		return db.ReviewDraftComment{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return db.ReviewDraftComment{}, nil, err
	}
	return row, resultMeta, nil
}

func (svc *Service) updateExistingReviewDraftComment(ctx context.Context, owner userid.UserID, workspaceID string, r *leapmuxv1.SaveReviewDraftCommentRequest, payloadBudget int64, sender channel.ResponseWriter) (db.ReviewDraftComment, []*leapmuxv1.ReviewDraftAttachment, bool, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.ReviewDraftComment{}, nil, false, &reviewStatusError{code: codes.PermissionDenied, message: "access denied"}
	}
	comment := r.GetComment()
	var cliBranch reviewBranch
	var cliBranchScoped bool
	if workspaceID == "" {
		if r.GetPath() == "" {
			return db.ReviewDraftComment{}, nil, false, &reviewStatusError{code: codes.InvalidArgument, message: "path or workspace_id is required"}
		}
		var ok bool
		cliBranch, ok = svc.reviewBranchAt(ctx, r.GetPath(), sender)
		if !ok {
			return db.ReviewDraftComment{}, nil, true, nil
		}
		if cliBranch.branch == "" {
			return db.ReviewDraftComment{}, nil, false, &reviewStatusError{code: codes.FailedPrecondition, message: msgReviewDetachedHead}
		}
		cliBranchScoped = true
	}

	var row db.ReviewDraftComment
	var resultMeta []*leapmuxv1.ReviewDraftAttachment

	// A change during a send would be lost, because the sender then deletes the comment.
	err := svc.reviewClaims.change(svc.Clock.Now(), "", []string{comment.GetId()}, func() error {
		tx, err := svc.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		qtx := svc.Queries.WithTx(tx)

		existing, err := qtx.GetReviewDraftCommentByID(ctx, db.GetReviewDraftCommentByIDParams{
			ID:     comment.GetId(),
			UserID: ownerID,
		})
		if err != nil {
			return err
		}
		if cliBranchScoped {
			if existing.RepoRoot != cliBranch.repoRoot || existing.BranchName != cliBranch.branch {
				return sql.ErrNoRows
			}
		} else if existing.WorkspaceID != workspaceID {
			return sql.ErrNoRows
		}
		if isFileAnchor(comment.GetAnchor()) != isFileAnchorKind(existing.AnchorKind) {
			return &reviewStatusError{code: codes.InvalidArgument, message: "cannot change a draft comment between file and non-file anchors"}
		}
		if !isFileAnchor(comment.GetAnchor()) && existing.WorkspaceID == "" {
			return &reviewStatusError{code: codes.InvalidArgument, message: "workspace_id is required for non-file draft comments"}
		}
		if statusErr := invalidReviewComment(comment, existing.RepoRoot, svc.HomeDir); statusErr != nil {
			return statusErr
		}

		existingAtts, err := qtx.ListReviewDraftCommentAttachmentMetaByCommentIDs(ctx, []string{existing.ID})
		if err != nil {
			return err
		}
		existingByID := make(map[string]db.ListReviewDraftCommentAttachmentMetaByCommentIDsRow, len(existingAtts))
		for _, att := range existingAtts {
			existingByID[att.ID] = att
		}

		keepSet := make(map[string]struct{}, len(r.GetKeepAttachmentIds()))
		for _, keepID := range r.GetKeepAttachmentIds() {
			if _, exists := existingByID[keepID]; !exists {
				return &reviewStatusError{code: codes.InvalidArgument, message: "keep_attachment_ids contains an unknown attachment id"}
			}
			keepSet[keepID] = struct{}{}
		}

		var kept []db.ListReviewDraftCommentAttachmentMetaByCommentIDsRow
		var removedIDs []string
		var maxKeptOrdinal int64 = -1
		var totalAttBytes int64
		for _, att := range existingAtts {
			if _, ok := keepSet[att.ID]; ok {
				kept = append(kept, att)
				if att.Ordinal > maxKeptOrdinal {
					maxKeptOrdinal = att.Ordinal
				}
				totalAttBytes += att.SizeBytes
			} else {
				removedIDs = append(removedIDs, att.ID)
			}
		}

		incoming := comment.GetAttachments()
		metaPreview := make([]*leapmuxv1.ReviewDraftAttachment, 0, len(kept)+len(incoming))
		for _, att := range kept {
			metaPreview = append(metaPreview, reviewDraftAttachmentMetaProto(att))
		}
		metaPreview, addedBytes := appendIncomingAttachmentPreview(metaPreview, incoming)
		totalAttBytes += addedBytes

		candidate := &leapmuxv1.ReviewDraftComment{
			Id:          existing.ID,
			WorkspaceId: existing.WorkspaceID,
			RepoRoot:    existing.RepoRoot,
			BranchName:  existing.BranchName,
			Anchor:      comment.GetAnchor(),
			QuotedHunk:  comment.GetQuotedHunk(),
			Body:        comment.GetBody(),
			Attachments: metaPreview,
		}
		if statusErr := validateSingleCommentBudget(candidate, len(kept)+len(incoming), totalAttBytes, payloadBudget); statusErr != nil {
			return statusErr
		}

		if len(removedIDs) > 0 {
			if err := qtx.DeleteReviewDraftCommentAttachmentsByIDs(ctx, db.DeleteReviewDraftCommentAttachmentsByIDsParams{
				CommentID: existing.ID,
				Ids:       removedIDs,
			}); err != nil {
				return err
			}
		}

		nextOrdinal := int64(0)
		if len(kept) > 0 {
			nextOrdinal = maxKeptOrdinal + 1
		}
		insertedMeta, err := insertReviewDraftAttachments(ctx, qtx, existing.ID, nextOrdinal, incoming)
		if err != nil {
			return err
		}
		resultMeta = make([]*leapmuxv1.ReviewDraftAttachment, 0, len(kept)+len(insertedMeta))
		for _, att := range kept {
			resultMeta = append(resultMeta, reviewDraftAttachmentMetaProto(att))
		}
		resultMeta = append(resultMeta, insertedMeta...)

		cols := reviewAnchorColumnsOf(comment.GetAnchor())
		row, err = qtx.UpdateReviewDraftCommentByID(ctx, db.UpdateReviewDraftCommentByIDParams{
			AnchorKind:           cols.anchorKind,
			FilePath:             cols.filePath,
			WorkingDir:           cols.workingDir,
			DiffBase:             cols.diffBase,
			Side:                 cols.side,
			OldStartLine:         cols.oldStartLine,
			OldEndLine:           cols.oldEndLine,
			NewStartLine:         cols.newStartLine,
			NewEndLine:           cols.newEndLine,
			QuoteExact:           cols.quoteExact,
			QuotePrefix:          cols.quotePrefix,
			QuoteSuffix:          cols.quoteSuffix,
			ArtifactID:           cols.artifactID,
			ArtifactRevisionID:   cols.artifactRevisionID,
			ArtifactOrdinal:      cols.artifactOrdinal,
			ArtifactTitle:        cols.artifactTitle,
			ArtifactElementID:    cols.artifactElementID,
			ArtifactElementLabel: cols.artifactElementLabel,
			ChatAgentID:          cols.chatAgentID,
			ChatAgentTitle:       cols.chatAgentTitle,
			ChatMessageSeq:       cols.chatMessageSeq,
			ChatMessageID:        cols.chatMessageID,
			TerminalID:           cols.terminalID,
			TerminalTitle:        cols.terminalTitle,
			TerminalLineCount:    cols.terminalLineCount,
			QuotedHunk:           comment.GetQuotedHunk(),
			Body:                 comment.GetBody(),
			ID:                   existing.ID,
			UserID:               ownerID,
		})
		if err != nil {
			return err
		}
		return tx.Commit()
	})
	return row, resultMeta, false, err
}

func (svc *Service) handleSaveReviewDraftComment(ctx context.Context, caller channel.Caller, r *leapmuxv1.SaveReviewDraftCommentRequest, sender channel.ResponseWriter) {
	if caller.UserID.IsZero() {
		sendPermissionDenied(sender, "access denied")
		return
	}
	comment := r.GetComment()
	if comment == nil {
		sendInvalidArgument(sender, "comment is required")
		return
	}
	workspaceID := comment.GetWorkspaceId()
	if containsNull(workspaceID, comment.GetId()) {
		sendInvalidArgument(sender, "request contains a null character")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	payloadBudget := svc.payloadBudget(sender)
	var row db.ReviewDraftComment
	var resultMeta []*leapmuxv1.ReviewDraftAttachment
	var err error
	if comment.GetId() == "" {
		row, resultMeta, err = svc.saveNewReviewDraftComment(ctx, caller.UserID, workspaceID, r, payloadBudget)
	} else {
		var alreadySent bool
		row, resultMeta, alreadySent, err = svc.updateExistingReviewDraftComment(ctx, caller.UserID, workspaceID, r, payloadBudget, sender)
		if alreadySent {
			return
		}
	}
	if errors.Is(err, errReviewClaimed) {
		_ = sender.SendError(int32(codes.Aborted), msgReviewClaimed)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		sendNotFoundError(sender, "The comment does not exist.")
		return
	}
	if statusErr, ok := errors.AsType[*reviewStatusError](err); ok {
		_ = sender.SendError(int32(statusErr.code), statusErr.message)
		return
	}
	if err != nil {
		slog.Error("failed to store a draft comment", "error", err)
		sendInternalError(sender, "failed to store the comment")
		return
	}

	svc.publishReviewChanged(caller, reviewScope{
		repoRoot:    row.RepoRoot,
		branch:      row.BranchName,
		workspaceID: row.WorkspaceID,
	})
	sendProtoResponse(sender, &leapmuxv1.SaveReviewDraftCommentResponse{Comment: reviewDraftProto(row, resultMeta)})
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
	partIndex, partCount := int(r.GetPartIndex()), int(r.GetPartCount())
	validPart := (partIndex == 0 && partCount == 0) || (partCount >= 2 && partIndex >= 1 && partIndex <= partCount)
	if !validPart {
		sendInvalidArgument(sender, "part_index and part_count must both be 0 or satisfy 1 <= part_index <= part_count with part_count >= 2")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()

	workspaceID := r.GetWorkspaceId()
	var cliBranch reviewBranch
	allowedBranches := map[reviewBranch]struct{}{}
	if workspaceID != "" {
		branches, statusErr := svc.resolveCheckoutBranchesBestEffort(ctx, r.GetCheckoutPaths())
		if statusErr != nil {
			_ = sender.SendError(int32(statusErr.code), statusErr.message)
			return
		}
		for _, at := range branches {
			allowedBranches[at] = struct{}{}
		}
	} else {
		var ok bool
		cliBranch, ok = svc.reviewBranchAt(ctx, r.GetPath(), sender)
		if !ok {
			return
		}
		if cliBranch.branch == "" {
			sendFailedPrecondition(sender, msgReviewDetachedHead)
			return
		}
	}

	var claimedRows []db.ReviewDraftComment
	var claimedAttRows []db.ReviewDraftCommentAttachment
	var totalAttBytes int64
	claimID, err := svc.reviewClaims.take(svc.Clock.Now(), ids, func() error {
		rows, err := svc.Queries.ListReviewDraftCommentsByIDs(ctx, db.ListReviewDraftCommentsByIDsParams{
			UserID: owner,
			Ids:    ids,
		})
		if err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return errReviewDraftsChanged
		}
		for _, row := range rows {
			if workspaceID != "" {
				if row.WorkspaceID == workspaceID {
					continue
				}
				if row.WorkspaceID == "" {
					if _, ok := allowedBranches[reviewBranch{repoRoot: row.RepoRoot, branch: row.BranchName}]; ok {
						continue
					}
				}
				return errReviewDraftsChanged
			}
			if row.RepoRoot != cliBranch.repoRoot || row.BranchName != cliBranch.branch {
				return errReviewDraftsChanged
			}
		}

		attRows, err := svc.Queries.ListReviewDraftCommentAttachmentsByCommentIDs(ctx, ids)
		if err != nil {
			return err
		}
		if len(attRows) > contracts.MaxAgentInputAttachmentsPerItem {
			return &reviewStatusError{
				code:    codes.InvalidArgument,
				message: fmt.Sprintf("claimed comments exceed the %d attachment limit; split into smaller chunks", contracts.MaxAgentInputAttachmentsPerItem),
			}
		}
		var attBytes int64
		for _, att := range attRows {
			attBytes += int64(len(att.Data))
		}
		if attBytes > contracts.MaxAgentInputItemBytes {
			return &reviewStatusError{
				code:    codes.InvalidArgument,
				message: fmt.Sprintf("claimed comments exceed the %d-byte input limit; split into smaller chunks", contracts.MaxAgentInputItemBytes),
			}
		}

		claimedRows = rows
		claimedAttRows = attRows
		totalAttBytes = attBytes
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
		if statusErr, ok := errors.AsType[*reviewStatusError](err); ok {
			_ = sender.SendError(int32(statusErr.code), statusErr.message)
			return
		}
		slog.Error("failed to claim the draft comments", "error", err)
		sendInternalError(sender, "failed to read the draft comments")
		return
	}

	// Build the response and run pure-CPU formatting, SHA-256 hashing, and size checks outside
	// reviewClaims.mu while the acquired claimID protects these rows from concurrent edits.
	attsByComment := make(map[string][]*leapmuxv1.ReviewDraftAttachment, len(claimedRows))
	for _, att := range claimedAttRows {
		attsByComment[att.CommentID] = append(attsByComment[att.CommentID], reviewDraftAttachmentProto(att, true))
	}
	protoComments := make([]*leapmuxv1.ReviewDraftComment, len(claimedRows))
	for i, row := range claimedRows {
		protoComments[i] = reviewDraftProto(row, attsByComment[row.ID])
	}
	part := reviewmessage.Part{
		Index: partIndex,
		Count: partCount,
	}
	compiledBytes := int64(len(reviewmessage.FormatMessage(protoComments, part)))
	if compiledBytes+totalAttBytes > contracts.MaxAgentInputItemBytes {
		svc.reviewClaims.release(claimID)
		_ = sender.SendError(int32(codes.InvalidArgument), fmt.Sprintf("claimed comments exceed the %d-byte input limit; split into smaller chunks", contracts.MaxAgentInputItemBytes))
		return
	}

	inputIDs := reviewmessage.DeriveInputIDs(r.GetAgentId(), part, protoComments)
	response := &leapmuxv1.ClaimReviewDraftCommentsResponse{
		ClaimId:  claimID,
		Comments: protoComments,
		InputIds: inputIDs,
	}
	if int64(proto.Size(response)) > svc.payloadBudget(sender) {
		svc.reviewClaims.release(claimID)
		_ = sender.SendError(int32(codes.InvalidArgument), "claimed comments exceed the channel response payload budget; split into smaller chunks")
		return
	}
	if err := sendProtoResponseErr(sender, response); err != nil {
		svc.reviewClaims.release(claimID)
	}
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
				tx, err := svc.DB.BeginTx(ctx, nil)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				qtx := svc.Queries.WithTx(tx)

				var unguarded []string
				var txDeleted []db.DeleteReviewDraftCommentsRow
				for _, commentID := range r.GetIds() {
					rev, hasRev := expectedRevisions[commentID]
					if !hasRev {
						unguarded = append(unguarded, commentID)
						continue
					}
					rows, err := qtx.DeleteReviewDraftCommentAtRevision(ctx, db.DeleteReviewDraftCommentAtRevisionParams{
						UserID: owner, ID: commentID, Revision: rev,
					})
					if err != nil {
						return err
					}
					for _, row := range rows {
						txDeleted = append(txDeleted, db.DeleteReviewDraftCommentsRow(row))
					}
				}
				if len(unguarded) > 0 {
					rows, err := qtx.DeleteReviewDraftComments(ctx, db.DeleteReviewDraftCommentsParams{UserID: owner, Ids: unguarded})
					if err != nil {
						return err
					}
					txDeleted = append(txDeleted, rows...)
				}
				if err := tx.Commit(); err != nil {
					return err
				}
				deleted = txDeleted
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
	scopes := map[reviewScope]bool{}
	for _, row := range deleted {
		scopes[reviewScope{
			repoRoot:    row.RepoRoot,
			branch:      row.BranchName,
			workspaceID: row.WorkspaceID,
		}] = true
	}
	for scope := range scopes {
		svc.publishReviewChanged(caller, scope)
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteReviewDraftCommentsResponse{})
}
