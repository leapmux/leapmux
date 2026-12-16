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
SELECT * FROM delegation_tokens WHERE id = $1;

-- name: ListAllDelegationTokens :many
-- Admin listing across all users (LEFT JOIN users for the owner username).
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllDelegationTokensIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokens: includes revoked rows
-- (--include-revoked). No matching partial index serves this shape -- an
-- occasional admin forensics page may top-N sort, which is deliberate; the
-- live listings keep their partial-index seeks.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllDelegationTokensByUser :many
-- Per-user variant of ListAllDelegationTokens (the admin --user path): required
-- user_id equality on top of the same keyset + owner join.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllDelegationTokensByUserIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokensByUser: includes revoked rows
-- (--include-revoked); see ListAllDelegationTokensIncludingRevoked for the
-- no-matching-index note.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListActiveDelegationTokensByUser :many
SELECT * FROM delegation_tokens
WHERE user_id = $1
  AND revoked_at IS NULL
  AND expires_at > sqlc.arg(now)
ORDER BY created_at DESC;

-- name: RevokeDelegationTokensByUserFast :execrows
UPDATE delegation_tokens
SET revoked_at = sqlc.arg(now)
WHERE user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- name: TouchDelegationToken :exec
UPDATE delegation_tokens
SET last_used_at = NOW()
WHERE id = $1;

-- name: RenewDelegationToken :execrows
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

-- name: RevokeDelegationToken :one
UPDATE delegation_tokens
SET revoked_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL
RETURNING id, user_id;

-- name: DeleteRevokedDelegationTokensBefore :execrows
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT t.id FROM delegation_tokens t
    WHERE t.revoked_at IS NOT NULL AND t.revoked_at < sqlc.arg(cutoff)
    LIMIT 1000
)
DELETE FROM delegation_tokens WHERE id IN (SELECT id FROM to_delete);

-- name: DeleteExpiredDelegationTokensBefore :execrows
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility,
-- and repeat mutable predicates on the outer DELETE for PostgreSQL EvalPlanQual.
WITH to_delete AS (
    SELECT t.id FROM delegation_tokens t
    WHERE t.expires_at < sqlc.arg(now) AND t.revoked_at IS NULL
    LIMIT 1000
)
DELETE FROM delegation_tokens t
USING to_delete d
WHERE t.id = d.id
  AND t.expires_at < sqlc.arg(now)
  AND t.revoked_at IS NULL;

-- name: ListAllDelegationTokensByIDExact :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.arg(user_id)::text = '' OR t.user_id = sqlc.arg(user_id)::text)
  AND (sqlc.arg(include_revoked)::boolean OR t.revoked_at IS NULL)
  AND t.id = sqlc.arg(id)::text;

-- name: ListAllDelegationTokensByIDPrefix :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.arg(user_id)::text = '' OR t.user_id = sqlc.arg(user_id)::text)
  AND (sqlc.arg(include_revoked)::boolean OR t.revoked_at IS NULL)
  AND t.id >= sqlc.arg(id_lo)::text
  AND t.id < sqlc.arg(id_hi)::text
  AND t.id > sqlc.arg(id_gt)::text
ORDER BY t.id ASC
LIMIT sqlc.arg('limit');
