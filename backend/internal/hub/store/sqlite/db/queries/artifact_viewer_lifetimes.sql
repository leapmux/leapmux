-- name: GetArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = ? AND tab_id = ?;

-- name: LockArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = ? AND tab_id = ?;

-- name: CreateArtifactViewerLifetime :exec
INSERT INTO artifact_viewer_lifetimes (user_id, tab_id, worker_id, workspace_id)
VALUES (?, ?, ?, ?);

-- name: MoveArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET workspace_id = ?
WHERE user_id = ? AND tab_id = ? AND revoked = 0;

-- name: RevokeArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET revoked = 1
WHERE user_id = ? AND tab_id = ? AND revoked = 0;

-- name: LockActiveArtifactViewersInWorkspace :many
SELECT * FROM artifact_viewer_lifetimes
WHERE user_id = ? AND workspace_id = ? AND revoked = 0
ORDER BY tab_id;

-- name: RevokeArtifactViewersInWorkspace :exec
UPDATE artifact_viewer_lifetimes SET revoked = 1
WHERE user_id = ? AND workspace_id = ? AND revoked = 0;

-- name: ListRevokedArtifactViewers :many
SELECT tab_id FROM artifact_viewer_lifetimes
WHERE user_id = ? AND worker_id = ? AND revoked = 1 AND tab_id IN (sqlc.slice('tab_ids'))
ORDER BY tab_id;
