-- name: CreateWorkspace :exec
INSERT INTO workspaces (id, owner_user_id, title, root_node_id)
VALUES (?, ?, ?, ?);

-- name: ClaimWorkspaceCreation :exec
INSERT INTO workspace_creation_keys (owner_user_id, request_id)
VALUES (?, ?);

-- name: SaveWorkspaceCreation :exec
INSERT INTO workspace_creation_requests (owner_user_id, request_id, workspace_id, section_id, original_title)
VALUES (?, ?, ?, ?, ?);

-- name: HasWorkspaceCreationKey :one
SELECT EXISTS (SELECT 1 FROM workspace_creation_keys WHERE owner_user_id = ? AND request_id = ?);

-- name: WorkspaceCreation :one
SELECT workspace_id, section_id, original_title FROM workspace_creation_requests
WHERE owner_user_id = ? AND request_id = ?;

-- name: ReservePin :exec
INSERT INTO checkout_pin_reservations (owner_user_id, worker_id, pin_id, expires_ms)
VALUES (?, ?, ?, ?);

-- name: ConsumePin :execresult
DELETE FROM checkout_pin_reservations
WHERE owner_user_id = ? AND worker_id = ? AND pin_id = ? AND expires_ms > ?;

-- name: LivePinReservations :many
SELECT pin_id FROM checkout_pin_reservations
WHERE owner_user_id = ? AND worker_id = ? AND expires_ms > ? AND pin_id IN (sqlc.slice('pin_ids'));

-- name: ExpirePinReservations :execresult
DELETE FROM checkout_pin_reservations
WHERE expires_ms <= ?
ORDER BY expires_ms ASC, pin_id ASC
LIMIT 1000;

-- name: ExpirePinReservationsByIDs :execresult
DELETE FROM checkout_pin_reservations
WHERE owner_user_id = sqlc.arg(owner_user_id)
  AND worker_id = sqlc.arg(worker_id)
  AND expires_ms <= sqlc.arg(expires_ms)
  AND pin_id IN (sqlc.slice('pin_ids'));

-- name: GetWorkspaceByID :one
SELECT * FROM workspaces WHERE id = ? AND deleted_at IS NULL;

-- name: GetWorkspaceByIDIncludeDeleted :one
SELECT * FROM workspaces WHERE id = ?;

-- name: ListWorkspacesByIDs :many
SELECT * FROM workspaces
WHERE id IN (sqlc.slice('workspace_ids'))
  AND deleted_at IS NULL;

-- name: ListAccessibleWorkspaces :many
-- Secondary sort on `id` is the deterministic tiebreaker: created_at is
-- only millisecond-precision (DATETIME(3) / NOW(3)), so workspaces
-- created in the same millisecond would otherwise shuffle on every
-- refresh -- most reproducibly for fresh accounts whose seed
-- workspaces land in a batch.
--
-- The id tiebreaker is byte-wise (case-sensitive) because every table is
-- created COLLATE=utf8mb4_bin, so no explicit cast is needed. MySQL's
-- session default `utf8mb4_general_ci` is case-INsensitive; the
-- table-level binary collation ensures two ids differing only in case
-- (e.g. "Foo..." vs "foo...") still sort deterministically. SQLite and
-- PostgreSQL already collate case-sensitively by default.
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
ORDER BY w.created_at DESC, w.id DESC;

-- name: RenameWorkspace :execresult
UPDATE workspaces SET title = ? WHERE id = ? AND owner_user_id = ?;

-- name: SoftDeleteWorkspace :execresult
-- The deleted_at IS NULL guard makes a concurrent delete racing this one match zero
-- rows, so the service's rows-affected NotFound check fires for the loser
-- instead of reporting success for a workspace the winner already deleted
-- (and queueing a second lifecycle-outbox row / channel-close pass). Matches
-- SoftDeleteAllWorkspacesByUser's guard.
UPDATE workspaces SET deleted_at = sqlc.arg(now) WHERE id = sqlc.arg(id) AND owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

-- name: SoftDeleteAllWorkspacesByUser :exec
UPDATE workspaces SET deleted_at = sqlc.arg(now) WHERE owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

-- name: HardDeleteWorkspacesBefore :execresult
DELETE FROM workspaces WHERE id IN (SELECT w.id FROM (SELECT workspaces.id FROM workspaces WHERE workspaces.deleted_at IS NOT NULL AND workspaces.deleted_at < ? ORDER BY workspaces.deleted_at ASC, workspaces.id ASC LIMIT 1000) w);

-- name: ListAccessibleWorkspacesByExactID :many
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id = sqlc.arg(id);

-- name: ListAccessibleWorkspacesByIDPrefix :many
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id >= sqlc.arg(id_lo)
  AND w.id < sqlc.arg(id_hi)
ORDER BY w.id ASC;

-- name: LockWorkspaceForArtifactViewer :one
SELECT * FROM workspaces WHERE id = ? FOR UPDATE;
