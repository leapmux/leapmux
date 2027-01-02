-- name: CreateArtifactFamily :exec
INSERT INTO artifact_families (
    id, owner_user_id, author_agent_id, author_terminal_id,
    source_path, working_dir, retained_in_library, derived_from_revision_id,
    parent_group_id, root_group_id, group_relative_path, group_sort_order,
    created_at, latest_revision_created_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(owner_user_id), sqlc.arg(author_agent_id), sqlc.arg(author_terminal_id),
    sqlc.arg(source_path), sqlc.arg(working_dir), sqlc.arg(retained_in_library), sqlc.arg(derived_from_revision_id),
    sqlc.narg(parent_group_id), sqlc.arg(root_group_id), sqlc.arg(group_relative_path), sqlc.arg(group_sort_order),
    sqlc.arg(created_at), sqlc.arg(created_at)
);

-- name: GetArtifactFamilyOwner :one
SELECT * FROM artifact_families WHERE owner_user_id = ? AND id = ?;

-- ListUngroupedArtifactsOfTab finds what one tab published outside a group since a
-- time. An artifact that the Worker found inside a reply is no publication of the
-- tab. The latest version is never older than the artifact, so the first time
-- comparison only lets the query use the index. The newest artifact comes first, so
-- the limit drops the oldest ones.
-- name: ListUngroupedArtifactsOfTab :many
SELECT f.id FROM artifact_families AS f
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND f.parent_group_id IS NULL
    AND f.hidden_from_library_at IS NULL
    AND f.latest_revision_created_at >= sqlc.arg(since)
    AND f.created_at >= sqlc.arg(since)
    AND f.id <> sqlc.arg(except_id)
    AND ((f.author_agent_id <> '' AND f.author_agent_id = sqlc.arg(agent_id))
        OR (f.author_terminal_id <> '' AND f.author_terminal_id = sqlc.arg(terminal_id)))
    AND NOT EXISTS (
        SELECT 1 FROM artifact_discovery_identities AS d
        JOIN artifact_revisions AS r ON r.id = d.revision_id
        WHERE r.artifact_id = f.id)
ORDER BY f.created_at DESC, f.id DESC
LIMIT sqlc.arg(row_limit);

-- name: HideArtifactFamily :execrows
UPDATE artifact_families
SET hidden_from_library_at = ?
WHERE owner_user_id = ? AND id = ?;

-- name: UnhideArtifactFamily :execrows
UPDATE artifact_families
SET hidden_from_library_at = NULL
WHERE owner_user_id = ? AND id = ?;

-- MarkArtifactFamilyRetainedInLibrary keeps a family in the library. The root
-- group owns the retention of a grouped family, so a grouped row stays at 0. The
-- first known working directory stays, because each revision stores its own.
-- name: MarkArtifactFamilyRetainedInLibrary :exec
UPDATE artifact_families
SET retained_in_library = CASE WHEN parent_group_id IS NULL THEN 1 ELSE 0 END,
    source_path = CASE WHEN CAST(sqlc.arg(source_path) AS TEXT) <> '' THEN CAST(sqlc.arg(source_path) AS TEXT) ELSE source_path END,
    working_dir = CASE WHEN working_dir = '' THEN CAST(sqlc.arg(working_dir) AS TEXT) ELSE working_dir END
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(id);

-- name: FindArtifactFamilyBySourcePath :one
SELECT f.* FROM artifact_families AS f
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND f.source_path <> ''
    AND f.source_path = sqlc.arg(source_path)
    AND (CAST(sqlc.arg(include_hidden) AS INTEGER) = 1 OR f.hidden_from_library_at IS NULL)
ORDER BY f.created_at DESC, f.id DESC
LIMIT 1;

-- ListArtifactFamilies joins the head revision of each family for direct callers.
-- Direct callers see archived revisions, so the query scans the denormalized
-- latest_revision_created_at index with no temp sort.
-- name: ListArtifactFamilies :many
SELECT sqlc.embed(f), sqlc.embed(r),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height,
    CAST(f.revision_count AS INTEGER) AS visible_revision_count
FROM artifact_families AS f
JOIN artifact_revisions AS r ON r.id = f.latest_revision_id
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = s.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = s.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND (
        CAST(sqlc.arg(include_hidden) AS INTEGER) = 1
        OR (
            f.hidden_from_library_at IS NULL
            AND (f.parent_group_id IS NULL OR NOT EXISTS (
                SELECT 1 FROM artifact_groups AS h
                WHERE h.root_group_id = f.root_group_id AND h.hidden_from_library_at IS NOT NULL
                    AND (h.relative_path = ''
                        OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
            ))
        )
    )
    AND (
        CAST(sqlc.arg(source_path) AS TEXT) = ''
        OR (f.source_path <> '' AND f.source_path = CAST(sqlc.arg(source_path) AS TEXT))
    )
    AND (
        CAST(sqlc.arg(filter_kinds) AS INTEGER) = 0
        OR s.kind IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(kinds_json) AS TEXT)) AS je)
    )
    AND (
        CAST(sqlc.arg(query_lower) AS TEXT) = ''
        OR instr(LOWER(r.title), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(r.summary), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(s.file_name), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(f.source_path), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
    )
    AND (
        (CAST(sqlc.arg(enforce_scope) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_agents) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 0
            AND CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 0)
        OR (
            CAST(sqlc.arg(filter_agents) AS INTEGER) = 1
            AND (
                (f.author_agent_id <> ''
                    AND f.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je))
                OR EXISTS (
                    SELECT 1 FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id AND v.author_agent_id <> ''
                        AND v.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je)
                )
            )
        )
        OR (
            CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 1
            AND (
                (f.working_dir <> ''
                    AND f.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je))
                OR EXISTS (
                    SELECT 1 FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id AND v.working_dir <> ''
                        AND v.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je)
                )
            )
        )
        OR (
            CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 1
            AND f.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(artifact_ids_json) AS TEXT)) AS je)
        )
        OR (
            CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 1
            AND f.parent_group_id IS NOT NULL
            AND (
                f.root_group_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                OR f.parent_group_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                OR EXISTS (
                    SELECT 1 FROM artifact_groups AS sg
                    WHERE sg.root_group_id = f.root_group_id
                        AND sg.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                        AND (sg.relative_path = '' OR substr(f.group_relative_path, 1, length(sg.relative_path) + 1) = sg.relative_path || '/')
                )
            )
        )
    )
    AND (
        CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
        OR f.latest_revision_created_at < sqlc.arg(cursor_created_at)
        OR (f.latest_revision_created_at = sqlc.arg(cursor_created_at) AND f.id < sqlc.arg(cursor_artifact_id))
    )
ORDER BY f.latest_revision_created_at DESC, f.id DESC
LIMIT sqlc.arg(page_size);

-- ListTopLevelArtifactFamilies scans only standalone families (parent_group_id IS NULL)
-- for direct callers, using idx_artifact_families_owner_top_latest with no temp sort.
-- name: ListTopLevelArtifactFamilies :many
SELECT sqlc.embed(f), sqlc.embed(r),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height,
    CAST(f.revision_count AS INTEGER) AS visible_revision_count
FROM artifact_families AS f
JOIN artifact_revisions AS r ON r.id = f.latest_revision_id
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = s.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = s.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND f.parent_group_id IS NULL
    AND (
        CAST(sqlc.arg(include_hidden) AS INTEGER) = 1
        OR f.hidden_from_library_at IS NULL
    )
    AND (
        CAST(sqlc.arg(source_path) AS TEXT) = ''
        OR (f.source_path <> '' AND f.source_path = CAST(sqlc.arg(source_path) AS TEXT))
    )
    AND (
        CAST(sqlc.arg(filter_kinds) AS INTEGER) = 0
        OR s.kind IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(kinds_json) AS TEXT)) AS je)
    )
    AND (
        CAST(sqlc.arg(query_lower) AS TEXT) = ''
        OR instr(LOWER(r.title), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(r.summary), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(s.file_name), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(f.source_path), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
    )
    AND (
        (CAST(sqlc.arg(enforce_scope) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_agents) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 0
            AND CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 0)
        OR (
            CAST(sqlc.arg(filter_agents) AS INTEGER) = 1
            AND (
                (f.author_agent_id <> ''
                    AND f.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je))
                OR EXISTS (
                    SELECT 1 FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id AND v.author_agent_id <> ''
                        AND v.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je)
                )
            )
        )
        OR (
            CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 1
            AND (
                (f.working_dir <> ''
                    AND f.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je))
                OR EXISTS (
                    SELECT 1 FROM artifact_revisions AS v
                    WHERE v.artifact_id = f.id AND v.working_dir <> ''
                        AND v.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je)
                )
            )
        )
        OR (
            CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 1
            AND f.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(artifact_ids_json) AS TEXT)) AS je)
        )
    )
    AND (
        CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
        OR f.latest_revision_created_at < sqlc.arg(cursor_created_at)
        OR (f.latest_revision_created_at = sqlc.arg(cursor_created_at) AND f.id < sqlc.arg(cursor_artifact_id))
    )
ORDER BY f.latest_revision_created_at DESC, f.id DESC
LIMIT sqlc.arg(page_size);

-- ListActiveArtifactFamilies joins the newest non-archived revision of each
-- family for callers that must not see archived work. Each filter, revision
-- count, ordering, and cursor timestamp reads only non-archived revisions.
-- name: ListActiveArtifactFamilies :many
SELECT sqlc.embed(f), sqlc.embed(r),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height,
    CAST((
        SELECT COUNT(*) FROM artifact_revisions AS v
        WHERE v.artifact_id = f.id
            AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
            AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
    ) AS INTEGER) AS visible_revision_count
FROM artifact_families AS f
JOIN artifact_revisions AS r ON r.id = (
    SELECT v.id FROM artifact_revisions AS v
    WHERE v.artifact_id = f.id
        AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
        AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
    ORDER BY v.ordinal DESC LIMIT 1
)
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = s.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = s.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND (CAST(sqlc.arg(top_level_only) AS INTEGER) = 0 OR f.parent_group_id IS NULL)
    AND (
        CAST(sqlc.arg(include_hidden) AS INTEGER) = 1
        OR (
            f.hidden_from_library_at IS NULL
            AND (f.parent_group_id IS NULL OR NOT EXISTS (
                SELECT 1 FROM artifact_groups AS h
                WHERE h.root_group_id = f.root_group_id AND h.hidden_from_library_at IS NOT NULL
                    AND (h.relative_path = ''
                        OR substr(f.group_relative_path, 1, length(h.relative_path) + 1) = h.relative_path || '/')
            ))
        )
    )
    AND (
        CAST(sqlc.arg(source_path) AS TEXT) = ''
        OR r.source_path = CAST(sqlc.arg(source_path) AS TEXT)
    )
    AND (
        CAST(sqlc.arg(filter_kinds) AS INTEGER) = 0
        OR s.kind IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(kinds_json) AS TEXT)) AS je)
    )
    AND (
        CAST(sqlc.arg(query_lower) AS TEXT) = ''
        OR instr(LOWER(r.title), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(r.summary), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(s.file_name), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
        OR instr(LOWER(r.source_path), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
    )
    AND (
        (CAST(sqlc.arg(enforce_scope) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_agents) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 0
            AND CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 0 AND CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 0)
        OR (
            CAST(sqlc.arg(filter_agents) AS INTEGER) = 1
            AND EXISTS (
                SELECT 1 FROM artifact_revisions AS v
                WHERE v.artifact_id = f.id AND v.author_agent_id <> ''
                    AND v.author_agent_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(agent_ids_json) AS TEXT)) AS je)
                    AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
            )
        )
        OR (
            CAST(sqlc.arg(filter_working_dirs) AS INTEGER) = 1
            AND EXISTS (
                SELECT 1 FROM artifact_revisions AS v
                WHERE v.artifact_id = f.id AND v.working_dir <> ''
                    AND v.working_dir IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(working_dirs_json) AS TEXT)) AS je)
                    AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
                    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1)
            )
        )
        OR (
            CAST(sqlc.arg(filter_artifact_ids) AS INTEGER) = 1
            AND f.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(artifact_ids_json) AS TEXT)) AS je)
        )
        OR (
            CAST(sqlc.arg(filter_group_ids) AS INTEGER) = 1
            AND f.parent_group_id IS NOT NULL
            AND (
                f.root_group_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                OR f.parent_group_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                OR EXISTS (
                    SELECT 1 FROM artifact_groups AS sg
                    WHERE sg.root_group_id = f.root_group_id
                        AND sg.id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(group_ids_json) AS TEXT)) AS je)
                        AND (sg.relative_path = '' OR substr(f.group_relative_path, 1, length(sg.relative_path) + 1) = sg.relative_path || '/')
                )
            )
        )
    )
    AND (
        CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
        OR r.created_at < sqlc.arg(cursor_created_at)
        OR (r.created_at = sqlc.arg(cursor_created_at) AND f.id < sqlc.arg(cursor_artifact_id))
    )
ORDER BY r.created_at DESC, f.id DESC
LIMIT sqlc.arg(page_size);

-- CountActiveArtifactContributors counts the revisions of a family whose own
-- origin is not archived. A revision without an author came from the owner
-- directly, so it always counts.
-- name: CountActiveArtifactContributors :one
SELECT COUNT(*) FROM artifact_revisions AS v
JOIN artifact_families AS f ON f.id = v.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.id = sqlc.arg(artifact_id)
    AND NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = v.author_agent_id AND a.workspace_archived = 1)
    AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = v.author_terminal_id AND t.workspace_archived = 1);

-- name: CreateArtifactSnapshot :exec
INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source,
    content_compression, uncompressed_size, markdown_preview, markdown_preview_compression, markdown_preview_size)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetArtifactSnapshotSource :one
SELECT id, source, content_compression, uncompressed_size
FROM artifact_snapshots
WHERE id = ?;

-- name: CreateArtifactSnapshotProvenance :exec
INSERT INTO artifact_snapshot_provenance (
    snapshot_id, capture_kind, browser_tab_id, page_id, sanitized_url, page_title,
    viewport_width, viewport_height, element_label, captured_at_unix_ms,
    image_width, image_height
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CreateArtifactSnapshotComputerProvenance :exec
INSERT INTO artifact_snapshot_computer_provenance (
    snapshot_id, capture_kind, computer_tab_id, display_id, app_name, window_title,
    element_label, captured_at_unix_ms, image_width, image_height
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AppendArtifactRevision :one
INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary,
    author_agent_id, author_terminal_id, working_dir, source_path, created_at)
VALUES (sqlc.arg(id), sqlc.arg(artifact_id),
    COALESCE((SELECT MAX(ordinal) FROM artifact_revisions WHERE artifact_id = sqlc.arg(artifact_id)), 0) + 1,
    sqlc.arg(snapshot_id), sqlc.arg(title), sqlc.arg(summary),
    sqlc.arg(author_agent_id), sqlc.arg(author_terminal_id), sqlc.arg(working_dir), sqlc.arg(source_path),
    sqlc.arg(created_at))
RETURNING *;

-- name: GetArtifactRevision :one
SELECT sqlc.embed(artifact_revisions), sqlc.embed(artifact_snapshots), sqlc.embed(artifact_families),
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families ON artifact_families.id = artifact_revisions.artifact_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = artifact_snapshots.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = artifact_snapshots.id
WHERE artifact_families.owner_user_id = ? AND artifact_revisions.id = ?;

-- name: GetArtifactRevisionMetadata :one
SELECT sqlc.embed(artifact_revisions), sqlc.embed(artifact_families), artifact_snapshots.kind,
    artifact_snapshots.schema_version, artifact_snapshots.media_type, artifact_snapshots.file_name,
    artifact_snapshots.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families ON artifact_families.id = artifact_revisions.artifact_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = artifact_snapshots.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = artifact_snapshots.id
WHERE artifact_families.owner_user_id = ? AND artifact_revisions.id = ?;

-- ListArtifactRevisionLabels returns what labels the ARTIFACT tabs that show
-- the given revisions. The title and the ordinal of a revision never change.
-- name: ListArtifactRevisionLabels :many
SELECT r.id, r.title, r.ordinal
FROM artifact_revisions AS r
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND r.id IN (sqlc.slice('revision_ids'));

-- name: GetArtifactHead :one
SELECT * FROM artifact_revisions WHERE artifact_id = ? ORDER BY ordinal DESC LIMIT 1;

-- name: GetArtifactRevisionLink :one
SELECT * FROM artifact_revision_links WHERE base_revision_id = ?;

-- name: CreateArtifactRevisionLink :exec
INSERT INTO artifact_revision_links (base_revision_id, candidate_revision_id, candidate_message_id, promoted_revision_id)
VALUES (?, ?, ?, ?);

-- name: GetArtifactMessageAccess :one
SELECT messages.id, messages.agent_id, messages.seq, artifact_message_refs.observed_message_sha256
FROM artifact_message_refs
JOIN messages ON messages.id = artifact_message_refs.message_id
JOIN artifact_revisions AS r ON r.id = artifact_message_refs.revision_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND f.id = sqlc.arg(artifact_id) AND messages.id = sqlc.arg(message_id)
    AND (messages.agent_id = sqlc.arg(agent_id) OR sqlc.arg(agent_id) = '')
    AND (r.id = sqlc.arg(revision_id) OR sqlc.arg(revision_id) = '')
ORDER BY artifact_message_refs.block_locator LIMIT 1;

-- name: GetArtifactTabAccess :one
SELECT artifact_tab_refs.* FROM artifact_tab_refs
JOIN artifact_revisions AS r ON r.id = artifact_tab_refs.revision_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE artifact_tab_refs.user_id = sqlc.arg(user_id) AND f.owner_user_id = sqlc.arg(user_id)
    AND artifact_tab_refs.tab_id = sqlc.arg(tab_id) AND f.id = sqlc.arg(artifact_id);

-- name: ListAccessibleArtifactRevisions :many
SELECT sqlc.embed(artifact_revisions), artifact_snapshots.kind, artifact_snapshots.schema_version,
    artifact_snapshots.media_type, artifact_snapshots.file_name, artifact_snapshots.uncompressed_size,
    f.derived_from_revision_id, f.working_dir AS family_working_dir,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families AS f ON f.id = artifact_revisions.artifact_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = artifact_snapshots.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = artifact_snapshots.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.id = sqlc.arg(artifact_id)
    AND (artifact_revisions.ordinal < sqlc.arg(before_ordinal) OR sqlc.arg(before_ordinal) = 0)
    AND (artifact_revisions.id = sqlc.arg(revision_id) OR sqlc.arg(revision_id) = '')
    AND (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0 OR (
        NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = artifact_revisions.author_agent_id AND a.workspace_archived = 1)
        AND NOT EXISTS (SELECT 1 FROM terminals AS t WHERE t.id = artifact_revisions.author_terminal_id AND t.workspace_archived = 1)
    ))
ORDER BY artifact_revisions.ordinal DESC LIMIT sqlc.arg(page_size);

-- name: BindArtifactMessage :exec
INSERT INTO artifact_message_refs (message_id, block_locator, revision_id, observed_message_sha256)
VALUES (?, ?, ?, ?)
ON CONFLICT (message_id, block_locator) DO UPDATE
SET observed_message_sha256 = excluded.observed_message_sha256
WHERE artifact_message_refs.revision_id = excluded.revision_id;

-- name: BindArtifactTab :exec
INSERT INTO artifact_tab_refs (user_id, tab_id, revision_id) VALUES (?, ?, ?);

-- name: UpdateArtifactTabRef :execrows
UPDATE artifact_tab_refs
SET revision_id = sqlc.arg(revision_id)
WHERE user_id = sqlc.arg(user_id) AND tab_id = sqlc.arg(tab_id);

-- name: GetArtifactPublicationReceipt :one
SELECT * FROM artifact_publication_receipts WHERE caller_scope = ? AND request_id = ?;

-- name: CreateArtifactPublicationReceipt :exec
INSERT INTO artifact_publication_receipts (caller_scope, request_id, agent_id, request_sha256, revision_id, message_id)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetArtifactDiscoveryIdentity :one
SELECT * FROM artifact_discovery_identities WHERE original_message_id = ? AND block_locator = ?;

-- name: CreateArtifactDiscoveryIdentity :exec
INSERT INTO artifact_discovery_identities (original_message_id, block_locator, revision_id)
VALUES (?, ?, ?);

-- name: ListOwnedArtifactOccurrences :many
-- The database belongs to one Worker owner. Match both origin fields so that
-- associations stay attached to the first originating agent and message.
SELECT * FROM messages
WHERE (id = sqlc.arg(original_message_id) AND agent_id = sqlc.arg(original_agent_id))
   OR (artifact_original_message_id = sqlc.arg(original_message_id)
       AND artifact_original_message_id <> ''
       AND artifact_original_agent_id = sqlc.arg(original_agent_id));

-- name: CloneArtifactMessageRefs :execrows
INSERT INTO artifact_message_refs (message_id, block_locator, revision_id, observed_message_sha256)
SELECT target.id, ref.block_locator, ref.revision_id, ref.observed_message_sha256
FROM artifact_message_refs AS ref
JOIN messages AS source ON source.id = ref.message_id
JOIN messages AS target ON target.agent_id = sqlc.arg(target_agent_id) AND target.seq = source.seq
WHERE source.agent_id = sqlc.arg(source_agent_id);

-- DeleteExpiredArtifactGroups collects a grouped family with its whole tree.
-- name: DeleteExpiredArtifactFamilies :execresult
DELETE FROM artifact_families
WHERE id IN (
    SELECT f.id FROM artifact_families AS f
    WHERE f.parent_group_id IS NULL
        AND EXISTS (SELECT 1 FROM artifact_revisions AS r WHERE r.artifact_id = f.id)
        AND NOT EXISTS (
            SELECT 1 FROM artifact_revisions AS r
            WHERE r.artifact_id = f.id AND (
                r.created_at >= sqlc.arg(cutoff)
                OR EXISTS (SELECT 1 FROM artifact_message_refs AS m WHERE m.revision_id = r.id)
                OR EXISTS (SELECT 1 FROM artifact_tab_refs AS t WHERE t.revision_id = r.id)
            )
        )
        AND (
            f.retained_in_library = 0
            OR (f.hidden_from_library_at IS NOT NULL AND f.hidden_from_library_at < sqlc.arg(cutoff))
        )
    ORDER BY f.created_at, f.id LIMIT sqlc.arg(batch_size)
);

-- name: DeleteUnreferencedArtifactSnapshots :execrows
DELETE FROM artifact_snapshots
WHERE NOT EXISTS (SELECT 1 FROM artifact_revisions AS r WHERE r.snapshot_id = artifact_snapshots.id);

-- name: GetArtifactDiscoveryMessage :one
SELECT * FROM messages WHERE id = ?;

-- name: ListArtifactRevisionOrigins :many
SELECT r.id AS revision_id, m.id AS message_id, m.agent_id, m.seq
FROM artifact_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_revisions AS r ON r.id = ref.revision_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND r.id IN (sqlc.slice('revision_ids'))
    AND (CAST(sqlc.arg(exclude_archived) AS INTEGER) = 0
        OR NOT EXISTS (SELECT 1 FROM agents AS a WHERE a.id = m.agent_id AND a.workspace_archived = 1))
ORDER BY r.id ASC, m.created_at ASC, CASE WHEN m.artifact_original_message_id = '' THEN 0 ELSE 1 END ASC, m.id ASC;

-- name: ListSavedMessageArtifacts :many
SELECT ref.message_id, ref.block_locator, ref.observed_message_sha256,
    sqlc.embed(m), sqlc.embed(r), sqlc.embed(f),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size,
    p.capture_kind, p.browser_tab_id, p.page_id, p.sanitized_url, p.page_title,
    p.viewport_width, p.viewport_height, p.element_label, p.captured_at_unix_ms, p.image_width, p.image_height,
    cp.capture_kind AS computer_capture_kind, cp.computer_tab_id, cp.display_id, cp.app_name, cp.window_title,
    cp.element_label AS computer_element_label, cp.captured_at_unix_ms AS computer_captured_at_unix_ms,
    cp.image_width AS computer_image_width, cp.image_height AS computer_image_height
FROM artifact_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_revisions AS r ON r.id = ref.revision_id
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
JOIN artifact_families AS f ON f.id = r.artifact_id
LEFT JOIN artifact_snapshot_provenance AS p ON p.snapshot_id = s.id
LEFT JOIN artifact_snapshot_computer_provenance AS cp ON cp.snapshot_id = s.id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND ref.message_id IN (sqlc.slice('message_ids'))
ORDER BY ref.message_id, ref.block_locator;
