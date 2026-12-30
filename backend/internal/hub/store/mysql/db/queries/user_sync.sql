-- name: GetLastLayoutRev :one
SELECT last_layout_rev FROM user_sync_heads WHERE user_id = sqlc.arg(user_id) FOR UPDATE;

-- name: MarkLayoutRev :execrows
UPDATE user_sync_heads SET last_layout_rev = rev WHERE user_id = sqlc.arg(user_id);

-- name: EnsureAndBumpUserSyncRev :exec
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 1)
ON DUPLICATE KEY UPDATE rev = rev + 1;

-- name: EnsureUserSyncHead :exec
INSERT INTO user_sync_heads (user_id, rev)
VALUES (sqlc.arg(user_id), 0)
ON DUPLICATE KEY UPDATE rev = rev;

-- name: GetUserSyncRevForUpdate :one
SELECT rev FROM user_sync_heads
WHERE user_id = sqlc.arg(user_id)
FOR UPDATE;

-- name: GetUserSyncRev :one
SELECT rev FROM user_sync_heads
WHERE user_id = sqlc.arg(user_id);

-- name: UpsertUserClientAck :exec
INSERT INTO user_client_acks (user_id, client_id, last_client_seq, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(client_id), sqlc.arg(last_client_seq), sqlc.arg(updated_at))
ON DUPLICATE KEY UPDATE
    last_client_seq = GREATEST(last_client_seq, VALUES(last_client_seq)),
    updated_at = VALUES(updated_at);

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
WHERE updated_at < sqlc.arg(before)
ORDER BY updated_at ASC, user_id ASC, client_id ASC
LIMIT 1000;
