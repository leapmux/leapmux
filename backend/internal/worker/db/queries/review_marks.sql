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
    id, user_id, repo_root, branch_name, file_path, start_line, end_line, side, quoted_hunk, body, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateReviewDraftComment :one
-- The branch is a condition, so a comment never moves to the branch of another checkout.
UPDATE review_draft_comments
SET file_path = sqlc.arg(file_path),
    start_line = sqlc.arg(start_line),
    end_line = sqlc.arg(end_line),
    side = sqlc.arg(side),
    quoted_hunk = sqlc.arg(quoted_hunk),
    body = sqlc.arg(body),
    revision = revision + 1
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id)
  AND repo_root = sqlc.arg(repo_root) AND branch_name = sqlc.arg(branch_name)
RETURNING *;

-- name: ListReviewDraftComments :many
SELECT * FROM review_draft_comments
WHERE user_id = ? AND repo_root = ? AND branch_name = ?
ORDER BY created_at, id;

-- name: DeleteReviewDraftComments :many
-- It returns the branch of each deleted comment, so the Worker can tell the open apps.
DELETE FROM review_draft_comments
WHERE user_id = sqlc.arg(user_id) AND id IN (sqlc.slice('ids'))
RETURNING repo_root, branch_name;

-- name: DeleteReviewDraftCommentAtRevision :many
-- Deletes one claimed comment only when its revision has not changed since the claim.
DELETE FROM review_draft_comments
WHERE user_id = sqlc.arg(user_id) AND id = sqlc.arg(id) AND revision = sqlc.arg(revision)
RETURNING repo_root, branch_name;
