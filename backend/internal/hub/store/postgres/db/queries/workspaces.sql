-- name: CreateWorkspace :exec
INSERT INTO workspaces (id, owner_user_id, pinned, for_automation, root_node_id)
VALUES ($1, $2, $3, $4, $5);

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

-- name: ListActiveWorkspaces :many
-- Every live workspace that no archived section holds. An empty id_hi sets no upper
-- limit, so one query serves the whole list and an ID prefix.
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id >= sqlc.arg(id_lo)::text
  AND (sqlc.arg(id_hi)::text = '' OR w.id < sqlc.arg(id_hi)::text)
  AND NOT EXISTS (
    SELECT 1 FROM workspace_section_items wsi
    JOIN workspace_sections ws ON ws.id = wsi.section_id
    WHERE wsi.workspace_id = w.id AND ws.section_type = sqlc.arg(archived_section_type)
  )
ORDER BY w.created_at DESC, w.id DESC;

-- name: ListArchivedWorkspaces :many
-- One page of the archived workspaces, in the order of the sidebar. The cursor is the
-- position and the ID of the last row of the previous page, and both are empty for
-- the first page.
SELECT sqlc.embed(w), wsi.position AS section_position
FROM workspace_section_items wsi
JOIN workspace_sections ws ON ws.id = wsi.section_id
JOIN workspaces w ON w.id = wsi.workspace_id
WHERE wsi.user_id = sqlc.arg(user_id)
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.deleted_at IS NULL
  AND ws.section_type = sqlc.arg(archived_section_type)
  AND w.id >= sqlc.arg(id_lo)::text
  AND (sqlc.arg(id_hi)::text = '' OR w.id < sqlc.arg(id_hi)::text)
  AND (wsi.position > sqlc.arg(cursor_position)::text
       OR (wsi.position = sqlc.arg(cursor_position)::text AND wsi.workspace_id > sqlc.arg(cursor_id)::text))
ORDER BY wsi.position, wsi.workspace_id
LIMIT sqlc.arg('limit');

-- name: SetWorkspacePinned :execresult
UPDATE workspaces SET pinned = sqlc.arg(pinned)
WHERE id = sqlc.arg(id) AND owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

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
-- The row of a deleted workspace stays while its title in the account store is not deleted,
-- because SyncAccountStore reads from it which titles the Workers must delete.
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT w.id FROM workspaces w WHERE w.deleted_at IS NOT NULL AND w.deleted_at < $1
      AND NOT EXISTS (SELECT 1 FROM account_store_revisions r WHERE r.user_id = w.owner_user_id AND r.object_id = 'workspace/' || w.id AND NOT r.deleted) LIMIT 1000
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
