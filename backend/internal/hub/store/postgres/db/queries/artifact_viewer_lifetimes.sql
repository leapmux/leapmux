-- name: GetArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = $1 AND tab_id = $2;

-- name: LockArtifactViewerLifetime :one
SELECT * FROM artifact_viewer_lifetimes WHERE user_id = $1 AND tab_id = $2 FOR UPDATE;

-- name: CreateArtifactViewerLifetime :exec
INSERT INTO artifact_viewer_lifetimes (user_id, tab_id, worker_id, workspace_id)
VALUES ($1, $2, $3, $4);

-- name: MoveArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET workspace_id = $1
WHERE user_id = $2 AND tab_id = $3 AND revoked = FALSE;

-- name: RevokeArtifactViewerLifetime :exec
UPDATE artifact_viewer_lifetimes SET revoked = TRUE
WHERE user_id = $1 AND tab_id = $2 AND revoked = FALSE;

-- name: LockActiveArtifactViewersInWorkspace :many
SELECT * FROM artifact_viewer_lifetimes
WHERE user_id = $1 AND workspace_id = $2 AND revoked = FALSE
ORDER BY tab_id FOR UPDATE;

-- name: RevokeArtifactViewersInWorkspace :exec
UPDATE artifact_viewer_lifetimes SET revoked = TRUE
WHERE user_id = $1 AND workspace_id = $2 AND revoked = FALSE;

-- name: ListRevokedArtifactViewers :many
SELECT tab_id FROM artifact_viewer_lifetimes
WHERE user_id = $1 AND worker_id = $2 AND revoked = TRUE AND tab_id = ANY(sqlc.arg(tab_ids)::text[])
ORDER BY tab_id;
