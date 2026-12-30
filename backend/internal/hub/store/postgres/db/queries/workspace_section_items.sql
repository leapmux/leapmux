-- name: SetArchivedLayoutRev :execrows
UPDATE workspace_section_items
SET archived_layout_rev = sqlc.arg(archived_layout_rev)
WHERE user_id = sqlc.arg(user_id) AND workspace_id = sqlc.arg(workspace_id);

-- name: SetWorkspaceSectionItem :exec
-- One placement per workspace, so the conflict target is workspace_id alone.
-- The update branch takes user_id from the incoming row, not the stored one:
-- with the stored user_id kept, user B's call would rewrite user A's
-- placement, because both composite keys would then check A's row. With the
-- incoming user_id, the workspace key refuses B's write.
INSERT INTO workspace_section_items (user_id, workspace_id, section_id, position)
VALUES ($1, $2, $3, $4)
ON CONFLICT (workspace_id) DO UPDATE SET
  user_id = EXCLUDED.user_id,
  section_id = EXCLUDED.section_id,
  position = EXCLUDED.position;

-- name: GetWorkspaceSectionItem :one
SELECT * FROM workspace_section_items
WHERE user_id = $1 AND workspace_id = $2;

-- name: ListWorkspaceSectionItemsByUser :many
-- A section item PLACES a workspace, so it must not outlive the workspace.
-- The workspace delete is a SOFT delete (workspaces.deleted_at), so the
-- ON DELETE CASCADE on workspace_id never fires and the row survives. The
-- join to workspaces drops it here instead. Without this the sidebar counts
-- an archived workspace nobody can see: the rows come from the workspace
-- list, but the Archived section menu counts ITEMS, so it offers
-- "Unarchive all" and "Empty archive..." for an empty archive, and
-- "Unarchive all" cannot clear them because the workspace is gone.
--
-- The sidebar ranks workspaces across sections, including those with
-- no section. Workspace ID breaks ties between concurrent moves.
SELECT wsi.* FROM workspace_section_items wsi
JOIN workspaces w ON wsi.workspace_id = w.id AND w.deleted_at IS NULL
WHERE wsi.user_id = $1
ORDER BY wsi.position, wsi.workspace_id;

-- name: DeleteWorkspaceSectionItem :exec
DELETE FROM workspace_section_items
WHERE user_id = $1 AND workspace_id = $2;

-- name: IsWorkspaceInArchivedSection :one
SELECT COUNT(*) > 0 AS is_archived FROM workspace_section_items wsi
JOIN workspace_sections ws ON wsi.section_id = ws.id
WHERE wsi.user_id = $1 AND wsi.workspace_id = $2 AND ws.section_type = $3;
