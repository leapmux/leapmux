-- name: UpsertWorkerTabPayload :exec
INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload, working_dir)
SELECT CAST(sqlc.arg(user_id) AS TEXT), CAST(sqlc.arg(tab_id) AS TEXT),
    CAST(sqlc.arg(tab_type) AS INTEGER), CAST(sqlc.arg(payload) AS BLOB), CAST(sqlc.arg(working_dir) AS TEXT)
WHERE NOT EXISTS (
    SELECT 1 FROM worker_tab_payloads AS existing
    WHERE existing.user_id = sqlc.arg(user_id) AND existing.tab_id = sqlc.arg(tab_id)
      AND existing.tab_type = sqlc.arg(artifact_tab_type)
)
ON CONFLICT (user_id, tab_id) DO UPDATE SET
    tab_type = excluded.tab_type,
    payload = excluded.payload,
    working_dir = excluded.working_dir;

-- name: GetWorkerTabPayload :one
SELECT * FROM worker_tab_payloads WHERE user_id = ? AND tab_id = ?;

-- name: ListAllWorkerTabPayloads :many
SELECT * FROM worker_tab_payloads ORDER BY user_id, tab_id;

-- name: ListArtifactViewerTabIDs :many
SELECT tab_id FROM worker_tab_payloads WHERE user_id = ? AND tab_type = ? ORDER BY tab_id;

-- name: ListWorkerTabPayloadsByUser :many
-- Owner-scoped read backing the private-events bootstrap replay. The stream is
-- keyed by worker, not workspace, so the owner is the whole predicate -- and it
-- seeks the (user_id, tab_id) primary key rather than scanning the table.
SELECT * FROM worker_tab_payloads WHERE user_id = ? ORDER BY tab_id;

-- name: DeleteWorkerTabPayload :execresult
-- :execresult, not :exec, so RevokeRow can distinguish "deleted" from "no such
-- row" without a preceding SELECT. The probe it replaces was pure overhead once
-- the revoke event stopped needing the row's columns, and it left a TOCTOU window:
-- a concurrent revoke could make the probe succeed and this delete a no-op that
-- still reported success and published a duplicate TabPayloadRevoked.
DELETE FROM worker_tab_payloads WHERE user_id = ? AND tab_id = ?;

-- name: DeleteWorkerTabPayloadForClose :one
DELETE FROM worker_tab_payloads
WHERE user_id = sqlc.arg(user_id) AND tab_id = sqlc.arg(tab_id)
  AND ((tab_type = sqlc.arg(artifact_tab_type) AND CAST(sqlc.arg(allow_artifact) AS INTEGER) = 1)
       OR (tab_type <> sqlc.arg(artifact_tab_type) AND CAST(sqlc.arg(allow_artifact) AS INTEGER) = 0))
RETURNING tab_type;

-- name: SetPayloadTabWorkspaceArchived :execrows
-- Mirrors SetAgentWorkspaceArchived / SetTerminalWorkspaceArchived.
--
-- BINDS user_id, which those two do not need: a payload-backed tab id is minted
-- client-side and unique only within one account, so tab_id alone can match
-- ANOTHER account's row. TabRef.user_id is what carries the owner here.
--
-- The no-op guard is what makes the caller's "changed" set honest, so an
-- archive pass that flips nothing schedules no work. There is no closed_at to
-- test: the row exists only while the tab is open.
UPDATE worker_tab_payloads SET workspace_archived = sqlc.arg(workspace_archived)
WHERE user_id = sqlc.arg(user_id) AND tab_id = sqlc.arg(tab_id)
  AND workspace_archived <> sqlc.arg(workspace_archived);

-- name: InsertWorkerTabPayload :exec
INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload, working_dir)
VALUES (?, ?, ?, ?, ?)
;
