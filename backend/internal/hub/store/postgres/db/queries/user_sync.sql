-- name: GetLastLayoutRev :one
SELECT last_layout_rev FROM user_sync_heads WHERE user_id = sqlc.arg(user_id);

-- name: MarkLayoutRev :execrows
UPDATE user_sync_heads SET last_layout_rev = rev WHERE user_id = sqlc.arg(user_id);

-- name: EnsureAndBumpUserSyncRev :one
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 1)
ON CONFLICT (user_id) DO UPDATE SET rev = user_sync_heads.rev + 1
RETURNING rev;

-- name: EnsureAndLockUserSyncRev :one
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 0)
ON CONFLICT (user_id) DO UPDATE SET rev = user_sync_heads.rev
RETURNING rev;

-- name: GetUserSyncRev :one
SELECT rev FROM user_sync_heads
WHERE user_id = sqlc.arg(user_id);

-- name: UpsertUserClientAck :exec
INSERT INTO user_client_acks (user_id, client_id, last_client_seq, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(client_id), sqlc.arg(last_client_seq), sqlc.arg(updated_at))
ON CONFLICT (user_id, client_id) DO UPDATE SET
    last_client_seq = GREATEST(user_client_acks.last_client_seq, EXCLUDED.last_client_seq),
    updated_at = EXCLUDED.updated_at;

-- name: GetUserClientAck :one
SELECT last_client_seq FROM user_client_acks
WHERE user_id = sqlc.arg(user_id) AND client_id = sqlc.arg(client_id);

-- name: ListClientAcksByPrefix :many
SELECT user_id, client_id, last_client_seq, updated_at
FROM user_client_acks
WHERE user_id = sqlc.arg(user_id)
  AND client_id >= sqlc.arg(client_id_lo)
  AND client_id < sqlc.arg(client_id_hi)
ORDER BY client_id ASC;

-- name: PruneClientAcksBefore :execresult
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility,
-- and repeat the mutable updated_at predicate for PostgreSQL EvalPlanQual.
WITH to_delete AS (
    SELECT a.user_id, a.client_id
    FROM user_client_acks a
    WHERE a.updated_at < sqlc.arg(before)
    LIMIT 1000
)
DELETE FROM user_client_acks t
USING to_delete d
WHERE t.user_id = d.user_id
  AND t.client_id = d.client_id
  AND t.updated_at < sqlc.arg(before);
