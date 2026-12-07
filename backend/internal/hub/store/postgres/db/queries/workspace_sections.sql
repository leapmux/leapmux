-- name: CreateWorkspaceSection :exec
INSERT INTO workspace_sections (id, user_id, name, position, section_type, sidebar)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListWorkspaceSectionsByUserID :many
SELECT * FROM workspace_sections
WHERE user_id = $1
ORDER BY sidebar, position;

-- name: GetWorkspaceSectionByID :one
SELECT * FROM workspace_sections WHERE id = $1;

-- name: RenameWorkspaceSection :execresult
-- The section type is a PARAMETER, not the literal 1 this used to carry.
-- SectionType is a proto enum, and a renumber there would silently change
-- which sections this matches -- if 1 came to mean a built-in type, the
-- sibling delete below would start matching the sections it exists to
-- protect. Binding the enum makes a renumber propagate instead.
UPDATE workspace_sections SET name = $1
WHERE id = $2 AND user_id = $3 AND section_type = $4;

-- name: UpdateDefaultWorkspaceSectionName :exec
-- Built-in sections only (section_type != custom), bound from the enum so a
-- renumber propagates. Used by EnsureDefaults to keep built-in labels aligned
-- with sections.defaults without touching custom user-named sections.
UPDATE workspace_sections SET name = $1
WHERE id = $2 AND user_id = $3 AND section_type != $4;

-- name: UpdateWorkspaceSectionPosition :exec
UPDATE workspace_sections SET position = $1
WHERE id = $2 AND user_id = $3;

-- name: UpdateWorkspaceSectionSidebarPosition :exec
UPDATE workspace_sections SET sidebar = $1, position = $2
WHERE id = $3 AND user_id = $4;

-- name: DeleteWorkspaceSection :execresult
-- Section type is a parameter; see RenameWorkspaceSection above.
DELETE FROM workspace_sections
WHERE id = $1 AND user_id = $2 AND section_type = $3;

-- name: HasDefaultSectionsForUser :one
-- Section type is a parameter; see RenameWorkspaceSection above.
SELECT EXISTS(
  SELECT 1 FROM workspace_sections
  WHERE user_id = $1 AND section_type != $2
);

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
