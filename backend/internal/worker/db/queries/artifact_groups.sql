-- Artifact groups form a strict single-parent tree. relative_path holds the path
-- below the root group, and the root itself has an empty path. A row lies below
-- group h when h is the root of the tree or when the path of the row starts with
-- the path of h and a slash. The slash keeps "app-v2" out of "app".

-- name: CreateArtifactGroup :exec
INSERT INTO artifact_groups (
    id, owner_user_id, parent_group_id, root_group_id, depth, relative_path, sort_order,
    author_agent_id, author_terminal_id, working_dir, title, summary, retained_in_library,
    updated_at, created_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(owner_user_id), sqlc.narg(parent_group_id), sqlc.arg(root_group_id),
    sqlc.arg(depth), sqlc.arg(relative_path), sqlc.arg(sort_order),
    sqlc.arg(author_agent_id), sqlc.arg(author_terminal_id), sqlc.arg(working_dir),
    sqlc.arg(title), sqlc.arg(summary), sqlc.arg(retained_in_library),
    sqlc.arg(created_at), sqlc.arg(created_at)
);

-- name: GetArtifactGroupByID :one
SELECT * FROM artifact_groups WHERE owner_user_id = ? AND id = ?;

-- CountActiveArtifactGroupContributors counts the groups and the revisions at or
-- below a group whose own origin is not archived.
-- name: CountActiveArtifactGroupContributors :one
SELECT CAST(
    (SELECT COUNT(*) FROM artifact_groups AS d
        WHERE d.root_group_id = g.root_group_id
            AND (d.id = g.id OR g.relative_path = ''
                OR substr(d.relative_path, 1, length(g.relative_path) + 1) = g.relative_path || '/')
            AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = d.author_agent_id AND a.workspace_archived = 1)
            AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = d.author_terminal_id AND t.workspace_archived = 1))
    + (SELECT COUNT(*) FROM artifact_families AS f
        JOIN artifact_revisions AS v ON v.artifact_id = f.id
        WHERE f.root_group_id = g.root_group_id AND f.parent_group_id IS NOT NULL
            AND (g.relative_path = ''
                OR substr(f.group_relative_path, 1, length(g.relative_path) + 1) = g.relative_path || '/')
            AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
            AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1))
    AS INTEGER) AS active_contributors
FROM artifact_groups AS g
WHERE g.owner_user_id = sqlc.arg(owner_user_id) AND g.id = sqlc.arg(group_id);

-- name: UpdateArtifactGroupMetadata :execrows
UPDATE artifact_groups
SET title = sqlc.arg(title), summary = sqlc.arg(summary), updated_at = sqlc.arg(updated_at)
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(id);

-- name: HideArtifactGroup :execrows
UPDATE artifact_groups
SET hidden_from_library_at = ?
WHERE owner_user_id = ? AND id = ?;

-- name: UnhideArtifactGroup :execrows
UPDATE artifact_groups
SET hidden_from_library_at = NULL
WHERE owner_user_id = ? AND id = ?;

-- UnhideArtifactGroupAncestors shows the group at path and every group above it.
-- A path that specifies an artifact shows every group above the artifact.
-- name: UnhideArtifactGroupAncestors :exec
UPDATE artifact_groups
SET hidden_from_library_at = NULL
WHERE owner_user_id = sqlc.arg(owner_user_id) AND root_group_id = sqlc.arg(root_group_id)
    AND hidden_from_library_at IS NOT NULL
    AND (relative_path = '' OR relative_path = CAST(sqlc.arg(path) AS TEXT)
        OR substr(CAST(sqlc.arg(path) AS TEXT), 1, length(relative_path) + 1) = relative_path || '/');

-- BumpArtifactGroupUpdatedAt moves updated_at of the group at path and of every
-- group above it. The trigger on artifact_revisions covers a new revision, and
-- this query covers a change that writes no revision.
-- name: BumpArtifactGroupUpdatedAt :exec
UPDATE artifact_groups
SET updated_at = sqlc.arg(updated_at)
WHERE owner_user_id = sqlc.arg(owner_user_id) AND root_group_id = sqlc.arg(root_group_id)
    AND updated_at < sqlc.arg(updated_at)
    AND (relative_path = '' OR relative_path = CAST(sqlc.arg(path) AS TEXT)
        OR substr(CAST(sqlc.arg(path) AS TEXT), 1, length(relative_path) + 1) = relative_path || '/');

-- MarkArtifactGroupRetainedInLibrary keeps a whole tree in the library. Only a
-- root group owns the retention.
-- name: MarkArtifactGroupRetainedInLibrary :exec
UPDATE artifact_groups
SET retained_in_library = 1, hidden_from_library_at = NULL
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(root_group_id) AND parent_group_id IS NULL;

-- ListArtifactGroupsByRoots returns every group of the given trees in tree order.
-- author_archived tells whether the tab that created the group is archived.
-- name: ListArtifactGroupsByRoots :many
SELECT sqlc.embed(g),
    CAST(EXISTS (SELECT 1 FROM agents AS a WHERE a.id = g.author_agent_id AND a.workspace_archived = 1)
        OR EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = g.author_terminal_id AND t.workspace_archived = 1) AS INTEGER) AS author_archived
FROM artifact_groups AS g
WHERE g.owner_user_id = sqlc.arg(owner_user_id) AND g.root_group_id IN (sqlc.slice('root_group_ids'))
ORDER BY g.root_group_id, g.depth, g.sort_order, g.id;

-- ListGroupedArtifactsByRoots returns every artifact of the given trees with the
-- revision that the caller can see: the head, or the newest revision whose own
-- origin is not archived when exclude_archived is 1.
-- name: ListGroupedArtifactsByRoots :many
SELECT sqlc.embed(f), sqlc.embed(r),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height,
    CAST(CASE
        WHEN CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 THEN f.revision_count
        ELSE (
            SELECT COUNT(*) FROM artifact_revisions AS v
            WHERE v.artifact_id = f.id
                AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
        )
    END AS INTEGER) AS visible_revision_count
FROM artifact_families AS f
JOIN artifact_revisions AS r ON r.id = CASE
    WHEN CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 THEN f.latest_revision_id
    ELSE (
        SELECT v.id FROM artifact_revisions AS v
        WHERE v.artifact_id = f.id
            AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
            AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
        ORDER BY v.ordinal DESC LIMIT 1
    )
END
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = s.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = s.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.parent_group_id IS NOT NULL
    AND f.root_group_id IN (sqlc.slice('root_group_ids'))
ORDER BY f.root_group_id, f.group_sort_order, f.id;

-- ListRootArtifactGroups returns one page of root groups. The two halves of the
-- union read one index each, so neither listing sorts in memory. The cursor sits
-- inside each half, because sqlc cannot type a parameter that a query compares
-- with a column of a derived table. A scope filter matches when a visible group
-- or artifact of the tree matches it.
-- name: ListRootArtifactGroups :many
SELECT g.* FROM (
    SELECT visible.* FROM artifact_groups AS visible
    WHERE visible.owner_user_id = sqlc.arg(owner_user_id) AND visible.parent_group_id IS NULL
        AND visible.hidden_from_library_at IS NULL AND CAST(sqlc.arg(include_hidden) AS INTEGER) = 0
        AND (
            CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
            OR visible.updated_at < sqlc.arg(cursor_updated_at)
            OR (visible.updated_at = sqlc.arg(cursor_updated_at) AND visible.id < sqlc.arg(cursor_group_id))
        )
    UNION ALL
    SELECT every.* FROM artifact_groups AS every
    WHERE every.owner_user_id = sqlc.arg(owner_user_id) AND every.parent_group_id IS NULL
        AND CAST(sqlc.arg(include_hidden) AS INTEGER) = 1
        AND (
            CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
            OR every.updated_at < sqlc.arg(cursor_updated_at)
            OR (every.updated_at = sqlc.arg(cursor_updated_at) AND every.id < sqlc.arg(cursor_group_id))
        )
) AS g
WHERE (
        CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0
        OR EXISTS (
            SELECT 1 FROM artifact_groups AS d
            WHERE d.root_group_id = g.id
                AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = d.author_agent_id AND a.workspace_archived = 1)
                AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = d.author_terminal_id AND t.workspace_archived = 1)
        )
        OR EXISTS (
            SELECT 1 FROM artifact_families AS f
            JOIN artifact_revisions AS v ON v.artifact_id = f.id
            WHERE f.root_group_id = g.id AND f.parent_group_id IS NOT NULL
                AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
        )
    )
    AND (
        (CAST(sqlc.arg(enforce_scope) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_agents) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 0
            AND CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 0)
        OR EXISTS (
            SELECT 1 FROM artifact_groups AS d
            WHERE d.root_group_id = g.id
                AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR NOT EXISTS (
                    SELECT 1 FROM artifact_groups AS h
                    WHERE h.root_group_id = d.root_group_id AND h.hidden_from_library_at IS NOT NULL
                        AND (h.id = d.id OR (h.relative_path = '' OR substr(d.relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/'))
                ))
                AND (
                    (
                        (
                            (CAST(sqlc.arg(filter_agents) AS INTEGER) = 1 AND d.author_agent_id <> ''
                                AND d.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je))
                            OR (CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 1 AND d.working_dir <> ''
                                AND d.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je))
                        )
                        AND (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 OR (
                            NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = d.author_agent_id AND a.workspace_archived = 1)
                            AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = d.author_terminal_id AND t.workspace_archived = 1)
                        ))
                    )
                    OR (
                        CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 1
                        AND d.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                        AND (
                            CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0
                            OR EXISTS (
                                SELECT 1 FROM artifact_groups AS c
                                WHERE c.root_group_id = d.root_group_id
                                    AND (c.id = d.id OR (d.relative_path = '' OR substr(c.relative_path, 1, length(d.relative_path) + 1) = d.relative_path || '/'))
                                    AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = c.author_agent_id AND a.workspace_archived = 1)
                                    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = c.author_terminal_id AND t.workspace_archived = 1)
                            )
                            OR EXISTS (
                                SELECT 1 FROM artifact_families AS f
                                JOIN artifact_revisions AS v ON v.artifact_id = f.id
                                WHERE f.root_group_id = d.root_group_id AND f.parent_group_id IS NOT NULL
                                    AND (d.relative_path = '' OR substr(f.group_relative_path, 1, length(d.relative_path) + 1) = d.relative_path || '/')
                                    AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                                    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
                            )
                        )
                    )
                )
        )
        OR EXISTS (
            SELECT 1 FROM artifact_families AS f
            JOIN artifact_revisions AS v ON v.artifact_id = f.id
            WHERE f.root_group_id = g.id AND f.parent_group_id IS NOT NULL
                AND (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 OR (
                    NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
                ))
                AND (
                    (CAST(sqlc.arg(filter_agents) AS INTEGER) = 1 AND v.author_agent_id <> ''
                        AND v.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je))
                    OR (CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 1 AND v.working_dir <> ''
                        AND v.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je))
                    OR (CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 1
                        AND f.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(artifact_ids_json) AS TEXT)) AS je))
                )
                AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR (
                    f.hidden_from_library_at IS NULL
                    AND NOT EXISTS (
                        SELECT 1 FROM artifact_groups AS h
                        WHERE h.root_group_id = f.root_group_id AND h.hidden_from_library_at IS NOT NULL
                            AND (h.relative_path = '' OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
                    )
                ))
        )
    )
    AND (
        CAST(sqlc.arg(filter_kinds) AS INTEGER) = 0 AND CAST(sqlc.arg(source_path) AS TEXT) = ''
        OR EXISTS (
            SELECT 1 FROM artifact_families AS f
            JOIN artifact_revisions AS r ON r.id = CASE
                WHEN CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 THEN f.latest_revision_id
                ELSE (
                    SELECT v.id FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id
                        AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                        AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
                    ORDER BY v.ordinal DESC LIMIT 1
                )
            END
            JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
            WHERE f.root_group_id = g.id AND f.parent_group_id IS NOT NULL
                AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR (
                    f.hidden_from_library_at IS NULL
                    AND NOT EXISTS (
                        SELECT 1 FROM artifact_groups AS h
                        WHERE h.root_group_id = f.root_group_id AND h.hidden_from_library_at IS NOT NULL
                            AND (h.relative_path = '' OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
                    )
                ))
                AND (CAST(sqlc.arg(filter_kinds) AS INTEGER) = 0
                    OR s.kind IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(kinds_json) AS TEXT)) AS je))
                AND (CAST(sqlc.arg(source_path) AS TEXT) = ''
                    OR (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 AND f.source_path <> '' AND f.source_path = CAST(sqlc.arg(source_path) AS TEXT))
                    OR (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 1 AND r.source_path = CAST(sqlc.arg(source_path) AS TEXT)))
        )
    )
    AND (
        CAST(sqlc.arg(query_lower) AS TEXT) = ''
        OR EXISTS (
            SELECT 1 FROM artifact_groups AS d
            WHERE d.root_group_id = g.id
                AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR NOT EXISTS (
                    SELECT 1 FROM artifact_groups AS h
                    WHERE h.root_group_id = d.root_group_id AND h.hidden_from_library_at IS NOT NULL
                        AND (h.id = d.id OR (h.relative_path = '' OR substr(d.relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/'))
                ))
                AND (
                    instr(LOWER(d.title), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(d.summary), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(d.relative_path), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                )
        )
        OR EXISTS (
            SELECT 1 FROM artifact_families AS f
            JOIN artifact_revisions AS r ON r.id = CASE
                WHEN CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 THEN f.latest_revision_id
                ELSE (
                    SELECT v.id FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id
                        AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                        AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
                    ORDER BY v.ordinal DESC LIMIT 1
                )
            END
            JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
            WHERE f.root_group_id = g.id AND f.parent_group_id IS NOT NULL
                AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR (
                    f.hidden_from_library_at IS NULL
                    AND NOT EXISTS (
                        SELECT 1 FROM artifact_groups AS h
                        WHERE h.root_group_id = f.root_group_id AND h.hidden_from_library_at IS NOT NULL
                            AND (h.relative_path = '' OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
                    )
                ))
                AND (
                    instr(LOWER(r.title), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(r.summary), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(s.file_name), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(CASE WHEN CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 THEN f.source_path ELSE r.source_path END), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                    OR instr(LOWER(f.group_relative_path), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
                )
        )
    )
ORDER BY g.updated_at DESC, g.id DESC
LIMIT sqlc.arg(page_size);

-- GetArtifactGroupTreeUsage reads what the limits of one tree count, with the
-- hidden rows, because a hidden row returns when the owner restores it.
-- name: GetArtifactGroupTreeUsage :one
SELECT
    CAST((SELECT COUNT(*) FROM artifact_groups AS d
        WHERE d.root_group_id = root.id AND d.parent_group_id IS NOT NULL) AS INTEGER) AS subgroup_count,
    CAST((SELECT COUNT(*) FROM artifact_families AS f
        WHERE f.root_group_id = root.id AND f.parent_group_id IS NOT NULL) AS INTEGER) AS item_count,
    CAST((SELECT COALESCE(SUM(s.uncompressed_size), 0) FROM artifact_families AS f
        JOIN artifact_revisions AS r ON r.id = f.latest_revision_id
        JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
        WHERE f.root_group_id = root.id AND f.parent_group_id IS NOT NULL) AS INTEGER) AS total_bytes
FROM artifact_groups AS root
WHERE root.owner_user_id = sqlc.arg(owner_user_id) AND root.id = sqlc.arg(root_group_id) AND root.parent_group_id IS NULL;

-- NextArtifactGroupSortOrder returns the position after the last direct child.
-- name: NextArtifactGroupSortOrder :one
SELECT CAST(MAX(
    COALESCE((SELECT MAX(d.sort_order) + 1 FROM artifact_groups AS d WHERE d.parent_group_id = parent.id), 0),
    COALESCE((SELECT MAX(f.group_sort_order) + 1 FROM artifact_families AS f WHERE f.parent_group_id = parent.id), 0)
) AS INTEGER) AS next_sort_order
FROM artifact_groups AS parent
WHERE parent.owner_user_id = sqlc.arg(owner_user_id) AND parent.id = sqlc.arg(group_id);

-- name: GetArtifactGroupByRelativePath :one
SELECT * FROM artifact_groups
WHERE owner_user_id = sqlc.arg(owner_user_id) AND root_group_id = sqlc.arg(root_group_id) AND relative_path = sqlc.arg(relative_path);

-- name: GetArtifactFamilyByRootGroupPath :one
SELECT * FROM artifact_families
WHERE owner_user_id = sqlc.arg(owner_user_id) AND parent_group_id IS NOT NULL
    AND root_group_id = sqlc.arg(root_group_id) AND group_relative_path = sqlc.arg(relative_path);

-- AttachArtifactFamilyToGroup moves a standalone family into a group. The root
-- group then owns its retention.
-- name: AttachArtifactFamilyToGroup :execrows
UPDATE artifact_families
SET parent_group_id = sqlc.arg(parent_group_id), root_group_id = sqlc.arg(root_group_id),
    group_relative_path = sqlc.arg(group_relative_path), group_sort_order = sqlc.arg(group_sort_order),
    retained_in_library = 0, hidden_from_library_at = NULL
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(id) AND parent_group_id IS NULL;

-- DetachArtifactFamilyFromGroup hides a pruned family instead of deleting it, so
-- an open viewer tab and a saved chat card can still read it. The retention sweep
-- collects it after the last pin closes.
-- name: DetachArtifactFamilyFromGroup :execrows
UPDATE artifact_families
SET parent_group_id = NULL, root_group_id = '', group_relative_path = '', group_sort_order = 0,
    retained_in_library = 0, hidden_from_library_at = sqlc.arg(hidden_at)
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(id) AND parent_group_id IS NOT NULL;

-- DeleteUnpinnedEmptySubgroup deletes a pruned subgroup that holds nothing and
-- that no tab and no message refers to. The receipt of its publication goes with it.
-- name: DeleteUnpinnedEmptySubgroup :execrows
DELETE FROM artifact_groups
WHERE artifact_groups.owner_user_id = sqlc.arg(owner_user_id) AND artifact_groups.id = sqlc.arg(id)
    AND artifact_groups.parent_group_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM artifact_groups AS d WHERE d.parent_group_id = artifact_groups.id)
    AND NOT EXISTS (SELECT 1 FROM artifact_families AS f WHERE f.parent_group_id = artifact_groups.id)
    AND NOT EXISTS (SELECT 1 FROM artifact_group_tab_refs AS t WHERE t.group_id = artifact_groups.id)
    AND NOT EXISTS (SELECT 1 FROM artifact_group_message_refs AS m WHERE m.group_id = artifact_groups.id);

-- DetachArtifactGroupToHiddenRoot hides a pruned empty subgroup that a tab or a
-- message still refers to.
-- name: DetachArtifactGroupToHiddenRoot :execrows
UPDATE artifact_groups
SET parent_group_id = NULL, depth = 0, root_group_id = id, relative_path = '', sort_order = 0,
    retained_in_library = 0, hidden_from_library_at = sqlc.arg(hidden_at)
WHERE artifact_groups.owner_user_id = sqlc.arg(owner_user_id) AND artifact_groups.id = sqlc.arg(id)
    AND artifact_groups.parent_group_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM artifact_groups AS d WHERE d.parent_group_id = artifact_groups.id)
    AND NOT EXISTS (SELECT 1 FROM artifact_families AS f WHERE f.parent_group_id = artifact_groups.id);

-- name: BindArtifactGroupMessage :exec
INSERT INTO artifact_group_message_refs (message_id, block_locator, group_id) VALUES (?, ?, ?);

-- name: CloneArtifactGroupMessageRefs :execrows
INSERT INTO artifact_group_message_refs (message_id, block_locator, group_id)
SELECT target.id, ref.block_locator, ref.group_id
FROM artifact_group_message_refs AS ref
JOIN messages AS source ON source.id = ref.message_id
JOIN messages AS target ON target.agent_id = sqlc.arg(target_agent_id) AND target.seq = source.seq
WHERE source.agent_id = sqlc.arg(source_agent_id);

-- name: BindArtifactGroupTab :exec
INSERT INTO artifact_group_tab_refs (user_id, tab_id, group_id) VALUES (?, ?, ?);

-- GetArtifactGroupTabAccess returns the group that a tab pins. It takes no target,
-- so no row means that the pin is absent, and the caller checks whether the
-- target lies below the group.
-- name: GetArtifactGroupTabAccess :one
SELECT g.* FROM artifact_group_tab_refs AS ref
JOIN artifact_groups AS g ON g.id = ref.group_id
WHERE ref.user_id = sqlc.arg(user_id) AND g.owner_user_id = sqlc.arg(user_id)
    AND ref.tab_id = sqlc.arg(tab_id);

-- GetArtifactGroupMessageAccess returns the groups that a message pins, with the
-- position of the message. It takes no target, as GetArtifactGroupTabAccess does.
-- name: GetArtifactGroupMessageAccess :many
SELECT sqlc.embed(g), m.agent_id AS message_agent_id, m.seq AS message_seq
FROM artifact_group_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_groups AS g ON g.id = ref.group_id
WHERE g.owner_user_id = sqlc.arg(owner_user_id) AND m.id = sqlc.arg(message_id)
ORDER BY ref.block_locator;

-- ListArtifactGroupOrigins returns the messages that show each group, or a group
-- above it. The nearest group comes first, then the oldest message. With
-- exclude_archived = 1, a message of an archived agent is no destination.
-- name: ListArtifactGroupOrigins :many
SELECT g.id AS group_id, m.id AS message_id, m.agent_id, m.seq
FROM artifact_groups AS g
JOIN artifact_groups AS h ON h.root_group_id = g.root_group_id
    AND (h.id = g.id OR (h.relative_path = '' OR substr(g.relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/'))
JOIN artifact_group_message_refs AS ref ON ref.group_id = h.id
JOIN messages AS m ON m.id = ref.message_id
WHERE g.owner_user_id = sqlc.arg(owner_user_id) AND g.id IN (sqlc.slice('group_ids'))
    AND (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0
        OR NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = m.agent_id AND a.workspace_archived = 1))
ORDER BY g.id, h.depth DESC, m.created_at, CASE WHEN m.artifact_original_message_id = '' THEN 0 ELSE 1 END, m.id;

-- ListArtifactRevisionGroups returns the group that directly contains the artifact
-- of each given revision. It leaves out a standalone artifact.
-- name: ListArtifactRevisionGroups :many
SELECT r.id AS revision_id, CAST(f.parent_group_id AS TEXT) AS group_id
FROM artifact_revisions AS r
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.parent_group_id IS NOT NULL
    AND r.id IN (sqlc.slice('revision_ids'));

-- ListArtifactGroupLabels returns what labels the ARTIFACT_GROUP tabs that show
-- the given groups. The counts leave out each hidden row below the group.
-- name: ListArtifactGroupLabels :many
SELECT g.id, g.title,
    CAST((SELECT COUNT(*) FROM artifact_families AS f
        WHERE f.root_group_id = g.root_group_id AND f.parent_group_id IS NOT NULL
            AND f.hidden_from_library_at IS NULL
            AND (g.relative_path = '' OR substr(f.group_relative_path, 1, length(g.relative_path) + 1) = g.relative_path || '/')
            AND NOT EXISTS (
                SELECT 1 FROM artifact_groups AS h
                WHERE h.root_group_id = g.root_group_id AND h.depth > g.depth AND h.hidden_from_library_at IS NOT NULL
                    AND (h.relative_path = '' OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
            )) AS INTEGER) AS item_count,
    CAST((SELECT COUNT(*) FROM artifact_groups AS d
        WHERE d.root_group_id = g.root_group_id AND d.depth > g.depth
            AND (g.relative_path = '' OR substr(d.relative_path, 1, length(g.relative_path) + 1) = g.relative_path || '/')
            AND NOT EXISTS (
                SELECT 1 FROM artifact_groups AS h
                WHERE h.root_group_id = g.root_group_id AND h.depth > g.depth AND h.hidden_from_library_at IS NOT NULL
                    AND (h.id = d.id OR (h.relative_path = '' OR substr(d.relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/'))
            )) AS INTEGER) AS subgroup_count
FROM artifact_groups AS g
WHERE g.owner_user_id = sqlc.arg(owner_user_id) AND g.id IN (sqlc.slice('group_ids'));

-- name: GetArtifactGroupPublicationReceipt :one
SELECT * FROM artifact_group_publication_receipts WHERE caller_scope = ? AND request_id = ?;

-- name: CreateArtifactGroupPublicationReceipt :exec
INSERT INTO artifact_group_publication_receipts (
    caller_scope, request_id, agent_id, request_sha256, group_id, message_id, response_proto
)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- DeleteExpiredArtifactGroups deletes a whole tree at once. One pin on any group
-- or artifact of the tree keeps all of it.
-- name: DeleteExpiredArtifactGroups :execresult
DELETE FROM artifact_groups
WHERE id IN (
    SELECT root.id FROM artifact_groups AS root
    WHERE root.parent_group_id IS NULL
        AND (
            root.retained_in_library = 0
            OR (root.hidden_from_library_at IS NOT NULL AND root.hidden_from_library_at < sqlc.arg(cutoff))
        )
        AND NOT EXISTS (
            SELECT 1 FROM artifact_groups AS g
            WHERE g.root_group_id = root.id AND (
                g.updated_at >= sqlc.arg(cutoff)
                OR EXISTS (SELECT 1 FROM artifact_group_message_refs AS gm WHERE gm.group_id = g.id)
                OR EXISTS (SELECT 1 FROM artifact_group_tab_refs AS gt WHERE gt.group_id = g.id)
            )
        )
        AND NOT EXISTS (
            SELECT 1 FROM artifact_families AS f
            WHERE f.parent_group_id IS NOT NULL
                AND f.root_group_id = root.id
                AND EXISTS (
                    SELECT 1 FROM artifact_revisions AS r
                    WHERE r.artifact_id = f.id AND (
                        r.created_at >= sqlc.arg(cutoff)
                        OR EXISTS (SELECT 1 FROM artifact_message_refs AS m WHERE m.revision_id = r.id)
                        OR EXISTS (SELECT 1 FROM artifact_tab_refs AS t WHERE t.revision_id = r.id)
                    )
                )
        )
    ORDER BY root.created_at, root.id LIMIT sqlc.arg(batch_size)
);
