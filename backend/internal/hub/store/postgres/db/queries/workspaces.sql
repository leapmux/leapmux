-- name: CreateWorkspace :exec
INSERT INTO workspaces (id, owner_user_id, title, root_node_id)
VALUES ($1, $2, $3, $4);

-- name: ClaimWorkspaceCreation :exec
INSERT INTO workspace_creation_keys (owner_user_id, request_id)
VALUES ($1, $2);

-- name: SaveWorkspaceCreation :exec
INSERT INTO workspace_creation_requests (owner_user_id, request_id, workspace_id, section_id, original_title)
VALUES ($1, $2, $3, $4, $5);

-- name: HasWorkspaceCreationKey :one
SELECT EXISTS (SELECT 1 FROM workspace_creation_keys WHERE owner_user_id = $1 AND request_id = $2);

-- name: WorkspaceCreation :one
SELECT workspace_id, section_id, original_title FROM workspace_creation_requests
WHERE owner_user_id = $1 AND request_id = $2;

-- name: ReservePin :exec
INSERT INTO checkout_pin_reservations (owner_user_id, worker_id, pin_id, expires_ms)
VALUES ($1, $2, $3, $4);

-- name: ConsumePin :execresult
DELETE FROM checkout_pin_reservations
WHERE owner_user_id = $1 AND worker_id = $2 AND pin_id = $3 AND expires_ms > $4;

-- name: LivePinReservations :many
SELECT pin_id FROM checkout_pin_reservations
WHERE owner_user_id = $1 AND worker_id = $2 AND expires_ms > $3 AND pin_id = ANY(sqlc.arg(pin_ids)::TEXT[]);

-- name: ExpirePinReservations :execrows
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT r.pin_id FROM checkout_pin_reservations r
    WHERE r.expires_ms <= sqlc.arg(expires_ms)
    LIMIT 1000
)
DELETE FROM checkout_pin_reservations WHERE pin_id IN (SELECT pin_id FROM to_delete);

-- name: ExpirePinReservationsByIDs :execrows
DELETE FROM checkout_pin_reservations
WHERE owner_user_id = $1
  AND worker_id = $2
  AND expires_ms <= $3
  AND pin_id = ANY(sqlc.arg(pin_ids)::TEXT[]);

-- name: GetWorkspaceByID :one
SELECT * FROM workspaces WHERE id = $1 AND deleted_at IS NULL;

-- name: GetWorkspaceByIDIncludeDeleted :one
SELECT * FROM workspaces WHERE id = $1;

-- name: ListWorkspacesByIDs :many
SELECT * FROM workspaces
WHERE id = ANY(sqlc.arg(workspace_ids)::TEXT[])
  AND deleted_at IS NULL;

-- name: ListAccessibleWorkspaces :many
-- Secondary sort on `id` is the deterministic tiebreaker: created_at is
-- only millisecond-precision (see CURRENT_TIMESTAMP3 / strftime), so
-- workspaces created in the same millisecond would otherwise shuffle on
-- every refresh -- most reproducibly for fresh accounts whose seed
-- workspaces land in a batch.
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
ORDER BY w.created_at DESC, w.id DESC;

-- name: RenameWorkspace :execresult
UPDATE workspaces SET title = $1 WHERE id = $2 AND owner_user_id = $3;

-- name: SoftDeleteWorkspace :execresult
-- The deleted_at IS NULL guard makes a concurrent delete racing this one match
-- zero rows, so the service's rows-affected NotFound check fires for the loser
-- instead of reporting success for a workspace the winner already deleted
-- (and queueing a second lifecycle-outbox row / channel-close pass). Matches
-- SoftDeleteAllWorkspacesByUser's guard.
UPDATE workspaces SET deleted_at = sqlc.arg(now) WHERE id = sqlc.arg(id) AND owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

-- name: SoftDeleteAllWorkspacesByUser :exec
UPDATE workspaces SET deleted_at = sqlc.arg(now) WHERE owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

-- name: HardDeleteWorkspacesBefore :execresult
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT w.id FROM workspaces w WHERE w.deleted_at IS NOT NULL AND w.deleted_at < $1 LIMIT 1000
)
DELETE FROM workspaces WHERE id IN (SELECT id FROM to_delete);

-- name: ListAccessibleWorkspacesByIDExact :many
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id = sqlc.arg(id)::text;

-- name: ListAccessibleWorkspacesByIDPrefix :many
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id >= sqlc.arg(id_lo)::text
  AND w.id < sqlc.arg(id_hi)::text
ORDER BY w.id ASC;

-- name: LockWorkspaceForArtifactViewer :one
SELECT * FROM workspaces WHERE id = $1 FOR UPDATE;
