-- name: CreateWorkspaceSection :exec
INSERT INTO workspace_sections (id, user_id, name, position, section_type, sidebar)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListWorkspaceSectionsByUserID :many
SELECT * FROM workspace_sections
WHERE user_id = ?
ORDER BY sidebar, position;

-- name: GetWorkspaceSectionByID :one
SELECT * FROM workspace_sections WHERE id = ?;

-- name: UpdateDefaultWorkspaceSectionName :exec
UPDATE workspace_sections SET name = ?
WHERE id = ? AND user_id = ?;

-- name: UpdateWorkspaceSectionPosition :exec
UPDATE workspace_sections SET position = ?
WHERE id = ? AND user_id = ?;

-- name: UpdateWorkspaceSectionSidebarPosition :exec
UPDATE workspace_sections SET sidebar = ?, position = ?
WHERE id = ? AND user_id = ?;

-- name: ListWorkspaceSectionsByIDExact :many
SELECT * FROM workspace_sections
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
ORDER BY id ASC;

-- name: ListWorkspaceSectionsByIDPrefix :many
SELECT * FROM workspace_sections
WHERE id >= sqlc.arg(id_lo)
  AND id < sqlc.arg(id_hi)
  AND user_id = sqlc.arg(user_id)
ORDER BY id ASC;
