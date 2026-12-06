-- name: CreateArtifactFamily :exec
INSERT INTO artifact_families (id, owner_user_id, author_agent_id, derived_from_revision_id, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: CreateArtifactSnapshot :exec
INSERT INTO artifact_snapshots (id, kind, schema_version, media_type, file_name, source,
    content_compression, uncompressed_size, markdown_preview, markdown_preview_compression, markdown_preview_size)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AppendArtifactRevision :one
INSERT INTO artifact_revisions (id, artifact_id, ordinal, snapshot_id, title, summary, created_at)
VALUES (sqlc.arg(id), sqlc.arg(artifact_id),
    COALESCE((SELECT MAX(ordinal) FROM artifact_revisions WHERE artifact_id = sqlc.arg(artifact_id)), 0) + 1,
    sqlc.arg(snapshot_id), sqlc.arg(title), sqlc.arg(summary), sqlc.arg(created_at))
RETURNING *;

-- name: GetArtifactRevision :one
SELECT sqlc.embed(artifact_revisions), sqlc.embed(artifact_snapshots), sqlc.embed(artifact_families)
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families ON artifact_families.id = artifact_revisions.artifact_id
WHERE artifact_families.owner_user_id = ? AND artifact_revisions.id = ?;

-- name: GetArtifactRevisionMetadata :one
SELECT sqlc.embed(artifact_revisions), sqlc.embed(artifact_families), artifact_snapshots.kind,
    artifact_snapshots.schema_version, artifact_snapshots.media_type, artifact_snapshots.file_name,
    artifact_snapshots.uncompressed_size
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families ON artifact_families.id = artifact_revisions.artifact_id
WHERE artifact_families.owner_user_id = ? AND artifact_revisions.id = ?;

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
    f.derived_from_revision_id
FROM artifact_revisions
JOIN artifact_snapshots ON artifact_snapshots.id = artifact_revisions.snapshot_id
JOIN artifact_families AS f ON f.id = artifact_revisions.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.id = sqlc.arg(artifact_id)
    AND (artifact_revisions.ordinal < sqlc.arg(before_ordinal) OR sqlc.arg(before_ordinal) = 0)
    AND (artifact_revisions.id = sqlc.arg(revision_id) OR sqlc.arg(revision_id) = '')
ORDER BY artifact_revisions.ordinal DESC LIMIT sqlc.arg(page_size);

-- name: BindArtifactMessage :exec
INSERT INTO artifact_message_refs (message_id, block_locator, revision_id, observed_message_sha256)
VALUES (?, ?, ?, ?)
ON CONFLICT (message_id, block_locator) DO UPDATE
SET observed_message_sha256 = excluded.observed_message_sha256
WHERE artifact_message_refs.revision_id = excluded.revision_id;

-- name: BindArtifactTab :exec
INSERT INTO artifact_tab_refs (user_id, tab_id, revision_id) VALUES (?, ?, ?);

-- name: GetArtifactPublicationReceipt :one
SELECT * FROM artifact_publication_receipts WHERE agent_id = ? AND request_id = ?;

-- name: CreateArtifactPublicationReceipt :exec
INSERT INTO artifact_publication_receipts (agent_id, request_id, request_sha256, revision_id, message_id)
VALUES (?, ?, ?, ?, ?);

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

-- name: DeleteExpiredArtifactFamilies :execresult
DELETE FROM artifact_families
WHERE id IN (
    SELECT f.id FROM artifact_families AS f
    WHERE EXISTS (SELECT 1 FROM artifact_revisions AS r WHERE r.artifact_id = f.id)
        AND NOT EXISTS (
            SELECT 1 FROM artifact_revisions AS r
            WHERE r.artifact_id = f.id AND (
                r.created_at >= sqlc.arg(cutoff)
                OR EXISTS (SELECT 1 FROM artifact_message_refs AS m WHERE m.revision_id = r.id)
                OR EXISTS (SELECT 1 FROM artifact_tab_refs AS t WHERE t.revision_id = r.id)
            )
        )
    ORDER BY f.created_at, f.id LIMIT sqlc.arg(batch_size)
);

-- name: DeleteUnreferencedArtifactSnapshots :execrows
DELETE FROM artifact_snapshots
WHERE NOT EXISTS (SELECT 1 FROM artifact_revisions AS r WHERE r.snapshot_id = artifact_snapshots.id);

-- name: GetArtifactDiscoveryMessage :one
SELECT * FROM messages WHERE id = ?;

-- name: FindArtifactRevisionOrigin :one
SELECT m.id, m.agent_id, m.seq
FROM artifact_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_revisions AS r ON r.id = ref.revision_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND r.id = sqlc.arg(revision_id)
ORDER BY m.created_at ASC, m.id ASC
LIMIT 1;

-- name: FindOwnArtifactRevisionOrigin :one
SELECT m.id, m.agent_id, m.seq
FROM artifact_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_revisions AS r ON r.id = ref.revision_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id) AND f.id = sqlc.arg(artifact_id)
    AND r.id = sqlc.arg(revision_id) AND m.agent_id = sqlc.arg(agent_id)
    AND (m.id = sqlc.arg(message_id) OR sqlc.arg(message_id) = '')
ORDER BY m.created_at ASC, m.id ASC
LIMIT 1;

-- name: ListSavedMessageArtifacts :many
SELECT ref.message_id, ref.block_locator, ref.observed_message_sha256,
    sqlc.embed(m), sqlc.embed(r), sqlc.embed(f),
    s.kind, s.schema_version, s.media_type, s.file_name, s.uncompressed_size
FROM artifact_message_refs AS ref
JOIN messages AS m ON m.id = ref.message_id
JOIN artifact_revisions AS r ON r.id = ref.revision_id
JOIN artifact_snapshots AS s ON s.id = r.snapshot_id
JOIN artifact_families AS f ON f.id = r.artifact_id
WHERE f.owner_user_id = sqlc.arg(owner_user_id)
    AND ref.message_id IN (sqlc.slice('message_ids'))
ORDER BY ref.message_id, ref.block_locator;
