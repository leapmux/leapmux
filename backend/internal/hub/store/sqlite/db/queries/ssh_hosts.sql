-- name: CreateSshHost :exec
INSERT INTO ssh_hosts (
    id, owner_user_id, target_hash, config_payload,
    binary_source, transport_mode, auto_connect
)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetSshHostByID :one
SELECT * FROM ssh_hosts WHERE id = ?;

-- name: GetSshHostByOwnerAndTargetHash :one
SELECT * FROM ssh_hosts WHERE owner_user_id = ? AND target_hash = ?;

-- name: GetSshHostByWorkerID :one
SELECT * FROM ssh_hosts WHERE worker_id = ?;

-- name: ListSshHostsByOwner :many
SELECT * FROM ssh_hosts
WHERE owner_user_id = ?
ORDER BY created_at ASC, id ASC;

-- name: ListAutoConnectSshHosts :many
SELECT s.*
FROM ssh_hosts s
INNER JOIN users u ON u.id = s.owner_user_id
WHERE s.auto_connect = 1
  AND u.deleted_at IS NULL
ORDER BY s.created_at ASC, s.id ASC;

-- name: ListAutoConnectAdminSshHosts :many
SELECT s.*
FROM ssh_hosts s
INNER JOIN users u ON u.id = s.owner_user_id
WHERE s.auto_connect = 1
  AND u.deleted_at IS NULL
  AND u.is_admin = 1
ORDER BY s.created_at ASC, s.id ASC;

-- name: UpdateSshHost :execrows
UPDATE ssh_hosts
SET target_hash = ?,
    config_payload = ?,
    binary_source = ?,
    transport_mode = ?,
    auto_connect = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = ?
  AND owner_user_id = ?;

-- name: SetSshHostWorkerID :execrows
UPDATE ssh_hosts
SET worker_id = sqlc.narg(worker_id),
    last_connected_at = COALESCE(sqlc.narg(last_connected_at), last_connected_at),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id);

-- name: ClearSshHostWorkerID :execrows
UPDATE ssh_hosts
SET worker_id = NULL,
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE worker_id = ?;

-- name: DeleteSshHost :execrows
DELETE FROM ssh_hosts WHERE id = ?;

-- name: DeleteSshHostsByOwner :exec
DELETE FROM ssh_hosts WHERE owner_user_id = ?;
