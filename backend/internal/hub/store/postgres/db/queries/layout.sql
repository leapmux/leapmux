-- Normalized layout queries for layout_nodes, layout_floating_windows,
-- layout_tabs, native_agent_tab_lineages, and workspace_checkout_pins.

-- Nodes

-- name: ListLayoutNodesByWorkspaces :many
SELECT * FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
ORDER BY workspace_id, parent_id, position, node_id;

-- name: ListLayoutNodesByWorkspace :many
SELECT * FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id)
ORDER BY parent_id, position, node_id;

-- name: GetLayoutNode :one
SELECT * FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND node_id = sqlc.arg(node_id);

-- name: ListLayoutNodesByIDs :many
SELECT * FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND node_id = ANY(sqlc.arg(node_ids)::TEXT[])
ORDER BY node_id ASC;

-- name: LocateLayoutTile :one
SELECT n.*
FROM layout_nodes n
JOIN workspaces w ON w.id = n.workspace_id AND w.owner_user_id = n.user_id
WHERE n.user_id = sqlc.arg(user_id)
  AND n.node_id = sqlc.arg(node_id)
  AND w.deleted_at IS NULL;

-- name: UpsertLayoutNode :exec
INSERT INTO layout_nodes (
    user_id, node_id, workspace_id, kind, leaf_rev, parent_id, position,
    direction, ratios_json, grid_rows, grid_cols, row_ratios_json, col_ratios_json
) VALUES (
    sqlc.arg(user_id),
    sqlc.arg(node_id),
    sqlc.arg(workspace_id),
    sqlc.arg(kind),
    sqlc.arg(leaf_rev),
    sqlc.arg(parent_id),
    sqlc.arg(position),
    sqlc.arg(direction),
    sqlc.arg(ratios_json),
    sqlc.arg(grid_rows),
    sqlc.arg(grid_cols),
    sqlc.arg(row_ratios_json),
    sqlc.arg(col_ratios_json)
)
ON CONFLICT (user_id, node_id) DO UPDATE SET
    workspace_id    = EXCLUDED.workspace_id,
    kind            = EXCLUDED.kind,
    leaf_rev        = EXCLUDED.leaf_rev,
    parent_id       = EXCLUDED.parent_id,
    position        = EXCLUDED.position,
    direction       = EXCLUDED.direction,
    ratios_json     = EXCLUDED.ratios_json,
    grid_rows       = EXCLUDED.grid_rows,
    grid_cols       = EXCLUDED.grid_cols,
    row_ratios_json = EXCLUDED.row_ratios_json,
    col_ratios_json = EXCLUDED.col_ratios_json;

-- name: UpdateLayoutNodesWorkspace :exec
UPDATE layout_nodes
SET workspace_id = sqlc.arg(workspace_id)
WHERE user_id = sqlc.arg(user_id)
  AND node_id = ANY(sqlc.arg(node_ids)::TEXT[]);

-- name: DeleteLayoutNodesByIDs :exec
DELETE FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND node_id = ANY(sqlc.arg(node_ids)::TEXT[]);

-- name: DeleteLayoutNodesByWorkspace :exec
DELETE FROM layout_nodes
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id);

-- Floating windows

-- name: ListLayoutFloatingWindowsByWorkspaces :many
SELECT * FROM layout_floating_windows
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
ORDER BY workspace_id, window_id;

-- name: ListLayoutFloatingWindowsByWorkspace :many
SELECT * FROM layout_floating_windows
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id)
ORDER BY window_id;

-- name: GetLayoutFloatingWindow :one
SELECT * FROM layout_floating_windows
WHERE user_id = sqlc.arg(user_id)
  AND window_id = sqlc.arg(window_id);

-- name: UpsertLayoutFloatingWindow :exec
INSERT INTO layout_floating_windows (
    user_id, window_id, workspace_id, root_node_id, x, y, width, height, opacity
) VALUES (
    sqlc.arg(user_id),
    sqlc.arg(window_id),
    sqlc.arg(workspace_id),
    sqlc.arg(root_node_id),
    sqlc.arg(x),
    sqlc.arg(y),
    sqlc.arg(width),
    sqlc.arg(height),
    sqlc.arg(opacity)
)
ON CONFLICT (user_id, window_id) DO UPDATE SET
    workspace_id = EXCLUDED.workspace_id,
    root_node_id = EXCLUDED.root_node_id,
    x            = EXCLUDED.x,
    y            = EXCLUDED.y,
    width        = EXCLUDED.width,
    height       = EXCLUDED.height,
    opacity      = EXCLUDED.opacity;

-- name: DeleteLayoutFloatingWindow :exec
DELETE FROM layout_floating_windows
WHERE user_id = sqlc.arg(user_id)
  AND window_id = sqlc.arg(window_id);

-- name: DeleteLayoutFloatingWindowsByWorkspace :exec
DELETE FROM layout_floating_windows
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id);

-- Tabs

-- name: ListLayoutTabsByWorkspaces :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
ORDER BY t.workspace_id, t.tile_id, t.pinned DESC, t.position, t.tab_id;

-- name: ListLayoutTabsByWorkspace :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.workspace_id = sqlc.arg(workspace_id)
ORDER BY t.tile_id, t.pinned DESC, t.position, t.tab_id;

-- name: ListLayoutTabsByIDs :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = ANY(sqlc.arg(tab_ids)::TEXT[])
ORDER BY t.tab_id ASC;

-- name: ListLayoutTabsByParentIDs :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.parent_tab_id = ANY(sqlc.arg(parent_tab_ids)::TEXT[])
ORDER BY t.tab_id ASC;

-- name: ListTabsByIDExact :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = sqlc.arg(tab_id)::text
  AND w.deleted_at IS NULL
ORDER BY t.tab_id ASC;

-- name: ListTabsByIDPrefix :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id >= sqlc.arg(id_lo)::text
  AND t.tab_id < sqlc.arg(id_hi)::text
  AND w.deleted_at IS NULL
ORDER BY t.tab_id ASC;

-- name: ListTabsByIDExactInWorkspaces :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = sqlc.arg(tab_id)::text
  AND t.workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
  AND w.deleted_at IS NULL
ORDER BY t.tab_id ASC;

-- name: ListTabsByIDPrefixInWorkspaces :many
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id >= sqlc.arg(id_lo)::text
  AND t.tab_id < sqlc.arg(id_hi)::text
  AND t.workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
  AND w.deleted_at IS NULL
ORDER BY t.tab_id ASC;

-- name: GetLayoutTab :one
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = sqlc.arg(tab_id);

-- name: LocateLayoutTabAnyType :one
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = sqlc.arg(tab_id)
  AND w.deleted_at IS NULL
LIMIT 1;

-- name: LocateLayoutTabByType :one
SELECT sqlc.embed(t), COALESCE(l.root_agent_id, '') AS native_root_agent_id
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.tab_id = sqlc.arg(tab_id)
  AND t.tab_type = sqlc.arg(tab_type)
  AND w.deleted_at IS NULL
LIMIT 1;

-- name: ListOwnedTabsByWorker :many
SELECT sqlc.embed(t),
       COALESCE(l.root_agent_id, '') AS native_root_agent_id,
       CASE WHEN w.deleted_at IS NOT NULL OR ws.section_type = sqlc.arg(archived_section_type)
            THEN sqlc.arg(archived_archive_state)::INTEGER
            ELSE sqlc.arg(active_archive_state)::INTEGER END AS archive_state
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
LEFT JOIN workspace_section_items wsi
  ON wsi.user_id = t.user_id AND wsi.workspace_id = t.workspace_id
LEFT JOIN workspace_sections ws
  ON ws.id = wsi.section_id AND ws.user_id = t.user_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.worker_id = sqlc.arg(worker_id)
ORDER BY t.workspace_id, t.position, t.tab_id;

-- name: GetOwnedTabState :one
SELECT sqlc.embed(t),
       COALESCE(l.root_agent_id, '') AS native_root_agent_id,
       CASE WHEN w.deleted_at IS NOT NULL OR ws.section_type = sqlc.arg(archived_section_type)
            THEN sqlc.arg(archived_archive_state)::INTEGER
            ELSE sqlc.arg(active_archive_state)::INTEGER END AS archive_state
FROM layout_tabs t
JOIN workspaces w ON w.id = t.workspace_id
LEFT JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id
LEFT JOIN workspace_section_items wsi
  ON wsi.user_id = t.user_id AND wsi.workspace_id = t.workspace_id
LEFT JOIN workspace_sections ws
  ON ws.id = wsi.section_id AND ws.user_id = t.user_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.worker_id = sqlc.arg(worker_id)
  AND t.tab_id = sqlc.arg(tab_id);

-- name: UpsertLayoutTab :exec
INSERT INTO layout_tabs (
    user_id, tab_id, workspace_id, tile_id, tab_type, worker_id, position,
    parent_tab_id, parent_rev, created_rev, updated_rev,
    display_mode, file_view_mode, file_diff_base, artifact_view_mode, attention_mode, pinned
) VALUES (
    sqlc.arg(user_id),
    sqlc.arg(tab_id),
    sqlc.arg(workspace_id),
    sqlc.arg(tile_id),
    sqlc.arg(tab_type),
    sqlc.arg(worker_id),
    sqlc.arg(position),
    sqlc.arg(parent_tab_id),
    sqlc.arg(parent_rev),
    sqlc.arg(created_rev),
    sqlc.arg(updated_rev),
    sqlc.arg(display_mode),
    sqlc.arg(file_view_mode),
    sqlc.arg(file_diff_base),
    sqlc.arg(artifact_view_mode),
    sqlc.arg(attention_mode),
    sqlc.arg(pinned)
)
ON CONFLICT (user_id, tab_id) DO UPDATE SET
    workspace_id       = EXCLUDED.workspace_id,
    tile_id            = EXCLUDED.tile_id,
    tab_type           = EXCLUDED.tab_type,
    worker_id          = EXCLUDED.worker_id,
    position           = EXCLUDED.position,
    parent_tab_id      = EXCLUDED.parent_tab_id,
    parent_rev         = EXCLUDED.parent_rev,
    updated_rev        = EXCLUDED.updated_rev,
    display_mode       = EXCLUDED.display_mode,
    file_view_mode     = EXCLUDED.file_view_mode,
    file_diff_base     = EXCLUDED.file_diff_base,
    artifact_view_mode = EXCLUDED.artifact_view_mode,
    attention_mode     = EXCLUDED.attention_mode,
    pinned             = EXCLUDED.pinned;

-- name: UpdateLayoutTabRank :execrows
UPDATE layout_tabs SET position = sqlc.arg(position), updated_rev = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id) AND workspace_id = sqlc.arg(workspace_id) AND tab_id = sqlc.arg(tab_id);

-- name: ListLocationRanksByWorkspaces :many
SELECT * FROM workspace_location_order
WHERE user_id = sqlc.arg(user_id) AND workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
ORDER BY workspace_id, ordinal;

-- name: MarkLocationsArranged :exec
UPDATE workspaces SET locations_arranged = TRUE
WHERE owner_user_id = sqlc.arg(user_id) AND id = sqlc.arg(workspace_id);

-- name: DeleteLocationRanksByWorkspace :exec
DELETE FROM workspace_location_order WHERE user_id = sqlc.arg(user_id) AND workspace_id = sqlc.arg(workspace_id);

-- name: InsertLocationRank :exec
INSERT INTO workspace_location_order (user_id, workspace_id, worker_id, location_id, ordinal)
VALUES (sqlc.arg(user_id), sqlc.arg(workspace_id), sqlc.arg(worker_id), sqlc.arg(location_id), sqlc.arg(ordinal));

-- name: BulkInsertLocationRanks :exec
INSERT INTO workspace_location_order (user_id, workspace_id, worker_id, location_id, ordinal)
SELECT unnest(sqlc.arg(user_ids)::TEXT[]),
       unnest(sqlc.arg(workspace_ids)::TEXT[]),
       unnest(sqlc.arg(worker_ids)::TEXT[]),
       unnest(sqlc.arg(location_ids)::BYTEA[]),
       unnest(sqlc.arg(ordinals)::INT[]);

-- name: RepointLayoutTabTile :exec
UPDATE layout_tabs
SET workspace_id = sqlc.arg(workspace_id),
    tile_id      = sqlc.arg(tile_id),
    position     = sqlc.arg(position),
    updated_rev  = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: RepointLayoutTabsTileBulk :exec
UPDATE layout_tabs
SET workspace_id = sqlc.arg(to_workspace_id),
    tile_id      = sqlc.arg(to_tile_id),
    updated_rev  = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id)
  AND tile_id = ANY(sqlc.arg(from_tile_ids)::TEXT[]);

-- name: UpdateLayoutTabParent :exec
UPDATE layout_tabs
SET parent_tab_id  = sqlc.arg(parent_tab_id),
    parent_rev     = parent_rev + 1,
    updated_rev    = sqlc.arg(updated_rev),
    attention_mode = CASE
        WHEN sqlc.arg(parent_tab_id)::text = '' AND attention_mode = sqlc.arg(delegated_mode) THEN sqlc.arg(normal_mode)
        ELSE attention_mode
    END
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: DetachLayoutTabsByParentIDs :execresult
UPDATE layout_tabs
SET parent_tab_id  = '',
    parent_rev     = parent_rev + 1,
    updated_rev    = sqlc.arg(updated_rev),
    attention_mode = CASE
        WHEN attention_mode = sqlc.arg(delegated_mode) THEN sqlc.arg(normal_mode)
        ELSE attention_mode
    END
WHERE user_id = sqlc.arg(user_id)
  AND parent_tab_id = ANY(sqlc.arg(parent_tab_ids)::TEXT[]);

-- name: UpdateLayoutTabAttentionMode :exec
UPDATE layout_tabs
SET attention_mode = sqlc.arg(attention_mode),
    updated_rev    = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: UpdateLayoutTabPresentation :exec
UPDATE layout_tabs
SET display_mode       = sqlc.arg(display_mode),
    file_view_mode     = sqlc.arg(file_view_mode),
    file_diff_base     = sqlc.arg(file_diff_base),
    artifact_view_mode = sqlc.arg(artifact_view_mode),
    updated_rev        = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: UpdateLayoutTabPinned :exec
UPDATE layout_tabs
SET pinned      = sqlc.arg(pinned),
    position    = sqlc.arg(position),
    updated_rev = sqlc.arg(updated_rev)
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: DeleteLayoutTabsByIDs :exec
DELETE FROM layout_tabs
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = ANY(sqlc.arg(tab_ids)::TEXT[]);

-- name: DeleteLayoutTabsByWorkspace :exec
DELETE FROM layout_tabs
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id);

-- Native agent tab lineages

-- name: GetNativeAgentLineage :one
SELECT * FROM native_agent_tab_lineages
WHERE user_id = sqlc.arg(user_id)
  AND tab_id = sqlc.arg(tab_id);

-- name: ListNativeViewsByRoots :many
SELECT sqlc.embed(t), l.root_agent_id AS native_root_agent_id
FROM layout_tabs t
JOIN native_agent_tab_lineages l
  ON l.user_id = t.user_id AND l.tab_id = t.tab_id AND l.worker_id = t.worker_id
WHERE t.user_id = sqlc.arg(user_id)
  AND t.worker_id = sqlc.arg(worker_id)
  AND l.root_agent_id = ANY(sqlc.arg(root_agent_ids)::TEXT[])
ORDER BY t.tab_id ASC;

-- name: UpsertNativeAgentLineage :exec
INSERT INTO native_agent_tab_lineages (user_id, tab_id, worker_id, root_agent_id)
VALUES (sqlc.arg(user_id), sqlc.arg(tab_id), sqlc.arg(worker_id), sqlc.arg(root_agent_id))
ON CONFLICT (user_id, tab_id) DO UPDATE SET
    worker_id     = EXCLUDED.worker_id,
    root_agent_id = EXCLUDED.root_agent_id;

-- Workspace checkout pins

-- name: ListCheckoutPinsByWorkspaces :many
SELECT * FROM workspace_checkout_pins
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = ANY(sqlc.arg(workspace_ids)::TEXT[])
ORDER BY workspace_id, pin_id;

-- name: ListCheckoutPinsByWorkspace :many
SELECT * FROM workspace_checkout_pins
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id)
ORDER BY pin_id;

-- name: ListCheckoutPinsByWorkerAndIDs :many
SELECT * FROM workspace_checkout_pins
WHERE user_id = sqlc.arg(user_id)
  AND worker_id = sqlc.arg(worker_id)
  AND pin_id = ANY(sqlc.arg(pin_ids)::TEXT[])
ORDER BY workspace_id, pin_id;

-- name: UpsertCheckoutPin :exec
INSERT INTO workspace_checkout_pins (user_id, workspace_id, pin_id, worker_id, created_at)
VALUES (
    sqlc.arg(user_id),
    sqlc.arg(workspace_id),
    sqlc.arg(pin_id),
    sqlc.arg(worker_id),
    sqlc.arg(created_at)
)
ON CONFLICT (user_id, workspace_id, pin_id) DO UPDATE SET
    worker_id  = EXCLUDED.worker_id,
    created_at = EXCLUDED.created_at;

-- name: DeleteWorkspaceCheckoutPin :execresult
DELETE FROM workspace_checkout_pins
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id)
  AND pin_id = sqlc.arg(pin_id);

-- name: DeleteCheckoutPinsByWorkspace :exec
DELETE FROM workspace_checkout_pins
WHERE user_id = sqlc.arg(user_id)
  AND workspace_id = sqlc.arg(workspace_id);
