-- name: PutReviewMark :exec
INSERT INTO review_marks (user_id, repo_root, branch_name, file_path, reviewed_blob_oid, reviewed_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (user_id, repo_root, branch_name, file_path) DO UPDATE SET
    reviewed_blob_oid = excluded.reviewed_blob_oid,
    reviewed_at = excluded.reviewed_at;

-- name: GetReviewMark :one
SELECT * FROM review_marks
WHERE user_id = ? AND repo_root = ? AND branch_name = ? AND file_path = ?;

-- name: ListReviewMarks :many
SELECT * FROM review_marks
WHERE user_id = ? AND repo_root = ? AND branch_name = ?
ORDER BY file_path;

-- name: DeleteReviewMark :exec
DELETE FROM review_marks
WHERE user_id = ? AND repo_root = ? AND branch_name = ? AND file_path = ?;

-- name: CreateReviewDraftComment :one
INSERT INTO review_draft_comments (
    id, user_id, workspace_id, repo_root, branch_name,
    anchor_kind, file_path, working_dir, diff_base, side,
    old_start_line, old_end_line, new_start_line, new_end_line,
    quote_exact, quote_prefix, quote_suffix,
    artifact_id, artifact_revision_id, artifact_ordinal, artifact_title,
    artifact_element_id, artifact_element_label,
    chat_agent_id, chat_agent_title, chat_message_seq, chat_message_id,
    quoted_hunk, body, created_at
) VALUES (
    ?, ?, ?, ?, ?,
    ?, ?, ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?
)
RETURNING *;

-- name: GetReviewDraftCommentByID :one
SELECT * FROM review_draft_comments
WHERE id = ? AND user_id = ?;

-- name: UpdateReviewDraftComment :one
-- The branch is a condition, so a CLI branch edit never moves a comment across checkouts.
UPDATE review_draft_comments
SET anchor_kind = sqlc.arg(anchor_kind),
    file_path = sqlc.arg(file_path),
    working_dir = sqlc.arg(working_dir),
    diff_base = sqlc.arg(diff_base),
    side = sqlc.arg(side),
    old_start_line = sqlc.arg(old_start_line),
    old_end_line = sqlc.arg(old_end_line),
    new_start_line = sqlc.arg(new_start_line),
    new_end_line = sqlc.arg(new_end_line),
    quote_exact = sqlc.arg(quote_exact),
    quote_prefix = sqlc.arg(quote_prefix),
    quote_suffix = sqlc.arg(quote_suffix),
    artifact_id = sqlc.arg(artifact_id),
    artifact_revision_id = sqlc.arg(artifact_revision_id),
    artifact_ordinal = sqlc.arg(artifact_ordinal),
    artifact_title = sqlc.arg(artifact_title),
    artifact_element_id = sqlc.arg(artifact_element_id),
    artifact_element_label = sqlc.arg(artifact_element_label),
    chat_agent_id = sqlc.arg(chat_agent_id),
    chat_agent_title = sqlc.arg(chat_agent_title),
    chat_message_seq = sqlc.arg(chat_message_seq),
    chat_message_id = sqlc.arg(chat_message_id),
    quoted_hunk = sqlc.arg(quoted_hunk),
    body = sqlc.arg(body),
    revision = revision + 1
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id)
  AND repo_root = sqlc.arg(repo_root) AND branch_name = sqlc.arg(branch_name)
RETURNING *;

-- name: UpdateReviewDraftCommentByID :one
-- Updates a user's comment in place while preserving its stored workspace/repo/branch scope.
UPDATE review_draft_comments
SET anchor_kind = sqlc.arg(anchor_kind),
    file_path = sqlc.arg(file_path),
    working_dir = sqlc.arg(working_dir),
    diff_base = sqlc.arg(diff_base),
    side = sqlc.arg(side),
    old_start_line = sqlc.arg(old_start_line),
    old_end_line = sqlc.arg(old_end_line),
    new_start_line = sqlc.arg(new_start_line),
    new_end_line = sqlc.arg(new_end_line),
    quote_exact = sqlc.arg(quote_exact),
    quote_prefix = sqlc.arg(quote_prefix),
    quote_suffix = sqlc.arg(quote_suffix),
    artifact_id = sqlc.arg(artifact_id),
    artifact_revision_id = sqlc.arg(artifact_revision_id),
    artifact_ordinal = sqlc.arg(artifact_ordinal),
    artifact_title = sqlc.arg(artifact_title),
    artifact_element_id = sqlc.arg(artifact_element_id),
    artifact_element_label = sqlc.arg(artifact_element_label),
    chat_agent_id = sqlc.arg(chat_agent_id),
    chat_agent_title = sqlc.arg(chat_agent_title),
    chat_message_seq = sqlc.arg(chat_message_seq),
    chat_message_id = sqlc.arg(chat_message_id),
    quoted_hunk = sqlc.arg(quoted_hunk),
    body = sqlc.arg(body),
    revision = revision + 1
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id)
RETURNING *;

-- name: ListReviewDraftComments :many
SELECT * FROM review_draft_comments
WHERE user_id = ? AND repo_root = ? AND branch_name = ?
ORDER BY created_at, id;

-- name: ListReviewDraftCommentsByWorkspace :many
SELECT * FROM review_draft_comments
WHERE user_id = ? AND workspace_id = ?
ORDER BY created_at, id;

-- name: ListReviewDraftCommentsByIDs :many
SELECT * FROM review_draft_comments
WHERE user_id = sqlc.arg(user_id) AND id IN (sqlc.slice('ids'))
ORDER BY created_at, id;

-- name: DeleteReviewDraftComments :many
-- Returns the affected scopes of each deleted comment so the Worker can notify open apps.
DELETE FROM review_draft_comments
WHERE user_id = sqlc.arg(user_id) AND id IN (sqlc.slice('ids'))
RETURNING repo_root, branch_name, workspace_id;

-- name: DeleteReviewDraftCommentAtRevision :many
-- Deletes one claimed comment only when its revision has not changed since the claim.
DELETE FROM review_draft_comments
WHERE user_id = sqlc.arg(user_id) AND id = sqlc.arg(id) AND revision = sqlc.arg(revision)
RETURNING repo_root, branch_name, workspace_id;

-- name: ListReviewDraftCommentAttachments :many
SELECT * FROM review_draft_comment_attachments
WHERE comment_id = ?
ORDER BY ordinal, id;

-- name: ListReviewDraftCommentAttachmentMetaByCommentIDs :many
SELECT id, comment_id, ordinal, filename, mime_type, size_bytes
FROM review_draft_comment_attachments
WHERE comment_id IN (sqlc.slice('comment_ids'))
ORDER BY comment_id, ordinal, id;

-- name: ListReviewDraftCommentAttachmentsByCommentIDs :many
SELECT * FROM review_draft_comment_attachments
WHERE comment_id IN (sqlc.slice('comment_ids'))
ORDER BY comment_id, ordinal, id;

-- name: GetReviewDraftCommentAttachment :one
SELECT * FROM review_draft_comment_attachments
WHERE comment_id = ? AND id = ?;

-- name: InsertReviewDraftCommentAttachment :one
INSERT INTO review_draft_comment_attachments (
    id, comment_id, ordinal, filename, mime_type, data, size_bytes
) VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: DeleteReviewDraftCommentAttachmentsByIDs :exec
DELETE FROM review_draft_comment_attachments
WHERE comment_id = sqlc.arg(comment_id) AND id IN (sqlc.slice('ids'));
