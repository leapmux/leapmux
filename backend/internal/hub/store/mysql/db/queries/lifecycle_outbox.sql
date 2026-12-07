-- name: InsertLifecycleOutbox :exec
INSERT INTO lifecycle_outbox (user_id, op_type, payload)
VALUES (?, ?, ?);

-- name: ListPendingLifecycleOutbox :many
-- Paged scan so a wedged outbox cannot OOM the dispatcher; callers
-- iterate to drain.
SELECT * FROM lifecycle_outbox
WHERE user_id = ? AND consumed_at IS NULL
ORDER BY id
LIMIT ?;

-- name: MarkLifecycleOutboxConsumed :exec
UPDATE lifecycle_outbox SET consumed_at = ? WHERE id = ?;

-- name: DeleteConsumedLifecycleOutboxBefore :execresult
DELETE FROM lifecycle_outbox WHERE consumed_at IS NOT NULL AND consumed_at < ?;

-- name: ListPendingLifecycleOwners :many
SELECT DISTINCT user_id FROM lifecycle_outbox
WHERE consumed_at IS NULL AND user_id > sqlc.arg(after_user_id)
ORDER BY user_id LIMIT ?;
