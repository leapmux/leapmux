-- name: CreateSshHost :exec
INSERT INTO ssh_hosts (
    id, owner_user_id, target_hash, config_payload,
    binary_source, transport_mode, auto_connect
)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetSshHostByID :one
SELECT * FROM ssh_hosts WHERE id = $1;

-- name: GetSshHostByOwnerAndTargetHash :one
SELECT * FROM ssh_hosts WHERE owner_user_id = $1 AND target_hash = $2;

-- name: GetSshHostByWorkerID :one
SELECT * FROM ssh_hosts WHERE worker_id = $1;

-- name: ListSshHostsByOwner :many
SELECT * FROM ssh_hosts
WHERE owner_user_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListAutoConnectSshHosts :many
SELECT s.*
FROM ssh_hosts s
INNER JOIN users u ON u.id = s.owner_user_id
WHERE s.auto_connect = TRUE
  AND u.deleted_at IS NULL
ORDER BY s.created_at ASC, s.id ASC;

-- name: ListAutoConnectAdminSshHosts :many
SELECT s.*
FROM ssh_hosts s
INNER JOIN users u ON u.id = s.owner_user_id
WHERE s.auto_connect = TRUE
  AND u.deleted_at IS NULL
  AND u.is_admin = TRUE
ORDER BY s.created_at ASC, s.id ASC;

-- name: UpdateSshHost :execrows
UPDATE ssh_hosts
SET target_hash = $1,
    config_payload = $2,
    binary_source = $3,
    transport_mode = $4,
    auto_connect = $5,
    updated_at = NOW()
WHERE id = $6
  AND owner_user_id = $7;

-- name: SetSshHostWorkerID :execrows
UPDATE ssh_hosts
SET worker_id = sqlc.narg(worker_id),
    last_connected_at = COALESCE(sqlc.narg(last_connected_at)::timestamptz, last_connected_at),
    updated_at = NOW()
WHERE id = sqlc.arg(id);

-- name: ClearSshHostWorkerID :execrows
UPDATE ssh_hosts
SET worker_id = NULL,
    updated_at = NOW()
WHERE worker_id = $1;

-- name: DeleteSshHost :execrows
DELETE FROM ssh_hosts WHERE id = $1;

-- name: DeleteSshHostsByOwner :exec
DELETE FROM ssh_hosts WHERE owner_user_id = $1;
