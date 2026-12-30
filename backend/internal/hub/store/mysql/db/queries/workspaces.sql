-- name: CreateWorkspace :exec
INSERT INTO workspaces (id, owner_user_id, pinned, for_automation, root_node_id)
VALUES (?, ?, ?, ?, ?);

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

-- name: ListActiveWorkspaces :many
-- Every live workspace that no archived section holds. An empty id_hi sets no upper
-- limit, so one query serves the whole list and an ID prefix.
SELECT w.* FROM workspaces w
WHERE w.deleted_at IS NULL
  AND w.owner_user_id = sqlc.arg(user_id)
  AND w.id >= sqlc.arg(id_lo)
  AND (sqlc.arg(id_hi) = '' OR w.id < sqlc.arg(id_hi))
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
  AND w.id >= sqlc.arg(id_lo)
  AND (sqlc.arg(id_hi) = '' OR w.id < sqlc.arg(id_hi))
  AND (wsi.position > sqlc.arg(cursor_position)
       OR (wsi.position = sqlc.arg(cursor_position) AND wsi.workspace_id > sqlc.arg(cursor_id)))
ORDER BY wsi.position, wsi.workspace_id
LIMIT ?;

-- name: SetWorkspacePinned :execresult
UPDATE workspaces SET pinned = sqlc.arg(pinned)
WHERE id = sqlc.arg(id) AND owner_user_id = sqlc.arg(owner_user_id) AND deleted_at IS NULL;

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
-- The row of a deleted workspace stays while its title in the account store is not deleted,
-- because SyncAccountStore reads from it which titles the Workers must delete.
-- The condition stands inside the query with the LIMIT. Outside of it, 1,000 rows that must
-- stay would stop the cleanup of every later one.
DELETE FROM workspaces WHERE id IN (SELECT w.id FROM (SELECT workspaces.id FROM workspaces WHERE workspaces.deleted_at IS NOT NULL AND workspaces.deleted_at < ?
  AND NOT EXISTS (SELECT 1 FROM account_store_revisions r WHERE r.user_id = workspaces.owner_user_id AND r.object_id = CONCAT('workspace/', workspaces.id) AND NOT r.deleted) ORDER BY workspaces.deleted_at ASC, workspaces.id ASC LIMIT 1000) w);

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
