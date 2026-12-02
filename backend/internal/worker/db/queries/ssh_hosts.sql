-- name: CreateSshHost :one
INSERT INTO ssh_hosts (
    id, owner_user_id, hub_url, target_hash, config_payload,
    binary_source, transport_mode, auto_connect
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetSshHostByID :one
SELECT * FROM ssh_hosts
WHERE id = ?
  AND owner_user_id = ?
  AND hub_url = ?;

-- name: GetSshHostByTargetHash :one
SELECT * FROM ssh_hosts
WHERE owner_user_id = ?
  AND hub_url = ?
  AND target_hash = ?;

-- name: GetSshHostByWorkerID :one
-- Repeats worker_id <> '' so SQLite seeks idx_ssh_hosts_worker.
SELECT * FROM ssh_hosts
WHERE owner_user_id = ?
  AND hub_url = ?
  AND worker_id = ?
  AND worker_id <> '';

-- name: ListSshHostsByOwnerHub :many
SELECT * FROM ssh_hosts
WHERE owner_user_id = ?
  AND hub_url = ?
ORDER BY created_at ASC, id ASC;

-- name: ListAutoConnectSshHostsByOwnerHub :many
SELECT * FROM ssh_hosts
WHERE owner_user_id = ?
  AND hub_url = ?
  AND auto_connect = 1
ORDER BY created_at ASC, id ASC;

-- name: UpdateSshHostConfig :one
UPDATE ssh_hosts
SET target_hash = ?,
    config_payload = ?,
    binary_source = ?,
    transport_mode = ?,
    auto_connect = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = ?
  AND owner_user_id = ?
  AND hub_url = ?
RETURNING *;

-- name: UpdateSshHostWorkerLink :execrows
UPDATE ssh_hosts
SET worker_id = sqlc.arg(worker_id),
    last_connected_at = COALESCE(sqlc.narg(last_connected_at), last_connected_at),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id)
  AND owner_user_id = sqlc.arg(owner_user_id)
  AND hub_url = sqlc.arg(hub_url);

-- name: ClearSshHostWorkerLink :execrows
UPDATE ssh_hosts
SET worker_id = '',
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = ?
  AND owner_user_id = ?
  AND hub_url = ?;

-- name: DeleteSshHost :execrows
DELETE FROM ssh_hosts
WHERE id = ?
  AND owner_user_id = ?
  AND hub_url = ?;
