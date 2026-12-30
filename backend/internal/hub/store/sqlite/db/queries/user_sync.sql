-- name: GetLastLayoutRev :one
SELECT last_layout_rev FROM user_sync_heads WHERE user_id = sqlc.arg(user_id);

-- name: MarkLayoutRev :execrows
UPDATE user_sync_heads SET last_layout_rev = rev WHERE user_id = sqlc.arg(user_id);

-- name: EnsureAndBumpUserSyncRev :one
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 1)
ON CONFLICT(user_id) DO UPDATE SET rev = user_sync_heads.rev + 1
RETURNING rev;

-- name: EnsureUserSyncHead :exec
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 0)
ON CONFLICT(user_id) DO NOTHING;

-- name: GetUserSyncRev :one
SELECT rev FROM user_sync_heads
WHERE user_id = sqlc.arg(user_id);

-- name: UpsertUserClientAck :exec
INSERT INTO user_client_acks (user_id, client_id, last_client_seq, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(client_id), sqlc.arg(last_client_seq), sqlc.arg(updated_at))
ON CONFLICT(user_id, client_id) DO UPDATE SET
    last_client_seq = MAX(user_client_acks.last_client_seq, excluded.last_client_seq),
    updated_at = excluded.updated_at;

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
DELETE FROM user_client_acks
WHERE rowid IN (
    SELECT a.rowid
    FROM user_client_acks a
    WHERE a.updated_at < sqlc.arg(before)
    LIMIT 1000
);
