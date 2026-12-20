-- name: CreateWorkspaceSection :exec
INSERT INTO workspace_sections (id, user_id, name, position, section_type, sidebar)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListWorkspaceSectionsByUserID :many
SELECT * FROM workspace_sections
WHERE user_id = $1
ORDER BY sidebar, position;

-- name: GetWorkspaceSectionByID :one
SELECT * FROM workspace_sections WHERE id = $1;

-- name: UpdateDefaultWorkspaceSectionName :exec
UPDATE workspace_sections SET name = $1
WHERE id = $2 AND user_id = $3;

-- name: UpdateWorkspaceSectionPosition :exec
UPDATE workspace_sections SET position = $1
WHERE id = $2 AND user_id = $3;

-- name: UpdateWorkspaceSectionSidebarPosition :exec
UPDATE workspace_sections SET sidebar = $1, position = $2
WHERE id = $3 AND user_id = $4;

-- name: ListWorkspaceSectionsByIDExact :many
SELECT * FROM workspace_sections
WHERE user_id = sqlc.arg(user_id)
  AND id = sqlc.arg(id)::text
ORDER BY id ASC;

-- name: ListWorkspaceSectionsByIDPrefix :many
SELECT * FROM workspace_sections
WHERE user_id = sqlc.arg(user_id)
  AND id >= sqlc.arg(id_lo)::text
  AND id < sqlc.arg(id_hi)::text
ORDER BY id ASC;
