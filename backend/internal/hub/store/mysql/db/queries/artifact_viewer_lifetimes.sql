-- name: GetArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = ? AND tab_id = ?;

-- name: LockArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = ? AND tab_id = ? FOR UPDATE;

-- name: CreateArtifactViewerLifetime :exec
INSERT INTO artifact_viewer_lifetimes (user_id, tab_id, worker_id, workspace_id)
VALUES (?, ?, ?, ?);

-- name: MoveArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET workspace_id = ?
WHERE user_id = ? AND tab_id = ? AND revoked = FALSE;

-- name: RevokeArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET revoked = TRUE
WHERE user_id = ? AND tab_id = ? AND revoked = FALSE;

-- name: LockActiveArtifactViewersInWorkspace :many
SELECT * FROM artifact_viewer_lifetimes
WHERE user_id = ? AND workspace_id = ? AND revoked = FALSE
ORDER BY tab_id FOR UPDATE;

-- name: RevokeArtifactViewersInWorkspace :exec
UPDATE artifact_viewer_lifetimes SET revoked = TRUE
WHERE user_id = ? AND workspace_id = ? AND revoked = FALSE;

-- name: ListRevokedArtifactViewers :many
SELECT tab_id FROM artifact_viewer_lifetimes
WHERE user_id = ? AND worker_id = ? AND revoked = TRUE AND tab_id IN (sqlc.slice('tab_ids'))
ORDER BY tab_id;
