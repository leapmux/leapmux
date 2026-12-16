-- Clock rule: expires_at columns are written by the hub process, so every
-- comparison of them binds the hub's clock (sqlc.arg(now)), never the
-- database clock. Timestamps that record when something happened keep the
-- database clock.

-- name: CreateDelegationToken :exec
INSERT INTO delegation_tokens (
    id, user_id, worker_id, granted_scopes, secret_hash,
    expires_at, auth_generation
) VALUES (
    sqlc.arg(id),
    sqlc.arg(user_id),
    sqlc.arg(worker_id),
    sqlc.arg(granted_scopes),
    sqlc.arg(secret_hash),
    sqlc.arg(expires_at),
    (SELECT auth_generation FROM users WHERE users.id = sqlc.arg(user_id))
);

-- name: GetDelegationTokenByID :one
SELECT * FROM delegation_tokens WHERE id = ?;

-- name: ListAllDelegationTokens :many
-- Admin listing across all users (LEFT JOIN users for the owner username).
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND (sqlc.narg(cursor_time) IS NULL OR t.created_at < sqlc.narg(cursor_time) OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT ?;

-- name: ListAllDelegationTokensIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokens: includes revoked rows
-- (--include-revoked). No matching partial index serves this shape -- an
-- occasional admin forensics page may top-N sort, which is deliberate; the
-- live listings keep their partial-index seeks.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.narg(cursor_time) IS NULL OR t.created_at < sqlc.narg(cursor_time) OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT ?;

-- name: ListAllDelegationTokensByUser :many
-- Per-user variant of ListAllDelegationTokens (the admin --user path): required
-- user_id equality on top of the same keyset + owner join.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time) IS NULL OR t.created_at < sqlc.narg(cursor_time) OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT ?;

-- name: ListAllDelegationTokensByUserIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokensByUser: includes revoked rows
-- (--include-revoked); see ListAllDelegationTokensIncludingRevoked for the
-- no-matching-index note.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time) IS NULL OR t.created_at < sqlc.narg(cursor_time) OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT ?;

-- name: ListActiveDelegationTokensByUser :many
SELECT * FROM delegation_tokens
WHERE user_id = ?
  AND revoked_at IS NULL
  AND expires_at > sqlc.arg(now)
ORDER BY created_at DESC;

-- name: RevokeDelegationTokensByUserFast :execresult
UPDATE delegation_tokens
SET revoked_at = sqlc.arg(now)
WHERE user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- name: TouchDelegationToken :exec
UPDATE delegation_tokens
SET last_used_at = NOW(3)
WHERE id = ?;

-- name: RenewDelegationToken :execresult
-- Moves the expiry of a live token and keeps its secret. A live token passes
-- each liveness test that the bearer validator applies to the row:
--   - It is not revoked.
--   - It is not expired. The test binds the hub's clock (see the clock rule
--     above), and it is expires_at > now because the recorded instant itself
--     counts as expired.
--   - Its user is not deleted, and the token is not behind the user's
--     auth_generation. A privilege reduction bumps that generation and revokes
--     no row, so without this test a fenced token would renew.
UPDATE delegation_tokens
SET expires_at = sqlc.arg(expires_at)
WHERE delegation_tokens.id = sqlc.arg(id)
  AND delegation_tokens.revoked_at IS NULL
  AND delegation_tokens.expires_at > sqlc.arg(now)
  AND delegation_tokens.auth_generation >= (
      SELECT u.auth_generation FROM users u
      WHERE u.id = delegation_tokens.user_id AND u.deleted_at IS NULL
  );

-- name: GetLiveDelegationTokenForUpdate :one
SELECT id, user_id FROM delegation_tokens
WHERE id = ? AND revoked_at IS NULL
FOR UPDATE;

-- name: RevokeDelegationTokenAt :execresult
UPDATE delegation_tokens
SET revoked_at = sqlc.arg(revoked_at)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: DeleteRevokedDelegationTokensBefore :execresult
DELETE FROM delegation_tokens
WHERE revoked_at IS NOT NULL AND revoked_at < ?
ORDER BY revoked_at ASC, id ASC
LIMIT 1000;

-- name: DeleteExpiredDelegationTokensBefore :execresult
DELETE FROM delegation_tokens
WHERE expires_at < ? AND revoked_at IS NULL
ORDER BY expires_at ASC, id ASC
LIMIT 1000;

-- name: ListAllDelegationTokensByExactID :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.id = sqlc.arg(id)
  AND (sqlc.arg(user_id) = '' OR t.user_id = sqlc.arg(user_id))
  AND (CAST(sqlc.arg(include_revoked) AS SIGNED) != 0 OR t.revoked_at IS NULL);

-- name: ListAllDelegationTokensByIDPrefix :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.id >= sqlc.arg(id_lo)
  AND t.id < sqlc.arg(id_hi)
  AND t.id > sqlc.arg(id_gt)
  AND (sqlc.arg(user_id) = '' OR t.user_id = sqlc.arg(user_id))
  AND (CAST(sqlc.arg(include_revoked) AS SIGNED) != 0 OR t.revoked_at IS NULL)
ORDER BY t.id ASC
LIMIT ?;
