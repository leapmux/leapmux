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
-- Admin listing across all users (LEFT JOIN users for the owner username so the
-- CLI does not fan out per user). Keyset on (created_at DESC, id DESC).
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND (sqlc.narg(cursor_time) IS NULL
       OR t.created_at < sqlc.narg(cursor_time)
       OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit);

-- name: ListAllDelegationTokensIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokens: includes revoked rows
-- (--include-revoked). No matching partial index serves this shape -- an
-- occasional admin forensics page may top-N sort, which is deliberate; the
-- live listings keep their partial-index seeks.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.narg(cursor_time) IS NULL
       OR t.created_at < sqlc.narg(cursor_time)
       OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit);

-- name: ListAllDelegationTokensByUser :many
-- Per-user variant of ListAllDelegationTokens (the admin --user path): required
-- user_id equality on top of the same keyset + owner join.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time) IS NULL
       OR t.created_at < sqlc.narg(cursor_time)
       OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit);

-- name: ListAllDelegationTokensByUserIncludingRevoked :many
-- Forensics variant of ListAllDelegationTokensByUser: includes revoked rows
-- (--include-revoked); see ListAllDelegationTokensIncludingRevoked for the
-- no-matching-index note.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.narg(cursor_time) IS NULL
       OR t.created_at < sqlc.narg(cursor_time)
       OR (t.created_at = sqlc.narg(cursor_time) AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit);

-- name: ListActiveDelegationTokensByUser :many
-- Returns rows that are still usable: not revoked AND not yet expired.
-- Used by lifecycle hooks (logout, password change, account deactivation)
-- that want to enumerate live tokens before bulk-revoking them.
-- Raw compare: expires_at is stored canonical (CreateDelegationToken binds a
-- SQLiteTime, which serializes the canonical strftime layout), so the liveness
-- filter is millisecond-exact against the same canonical RHS layout.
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
SET last_used_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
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

-- name: RevokeDelegationToken :one
UPDATE delegation_tokens
SET revoked_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL
RETURNING id, user_id;

-- name: DeleteRevokedDelegationTokensBefore :execresult
-- Raw compare: every revoked_at write path binds a SQLiteNullTime in the
-- canonical strftime layout on the hub clock, and the Go side binds a
-- SQLiteTime cutoff (same canonical layout), so the lexicographic < is
-- byte-exact. This is sargable: the partial idx_delegation_tokens_revoked_at
-- serves a capped SEARCH of just the cutoff-eligible rows instead of reading
-- every revoked row on each hourly sweep of this high-churn table.
DELETE FROM delegation_tokens WHERE rowid IN (
    SELECT t.rowid FROM delegation_tokens t
    WHERE t.revoked_at IS NOT NULL AND t.revoked_at < sqlc.arg(cutoff)
    LIMIT 1000
);

-- name: DeleteExpiredDelegationTokensBefore :execresult
-- Raw compare: expires_at is stored canonical (CreateDelegationToken binds a
-- SQLiteTime), and the Go side binds a SQLiteTime cutoff (same canonical
-- layout), so the lexicographic < is byte-exact and sargable for the partial
-- idx_delegation_tokens_expires_at -- the hourly sweep of this high-churn table
-- seeks just the expired live rows.
DELETE FROM delegation_tokens WHERE rowid IN (
    SELECT t.rowid FROM delegation_tokens t
    WHERE t.expires_at < sqlc.arg(now) AND t.revoked_at IS NULL
    LIMIT 1000
);

-- name: ListAllDelegationTokensByIDExact :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.id = sqlc.arg(id)
  AND (t.user_id = sqlc.arg(user_id) OR CAST(sqlc.arg(user_id) AS TEXT) = '')
  AND (CAST(sqlc.arg(include_revoked) AS INTEGER) = 1 OR t.revoked_at IS NULL);

-- name: ListAllDelegationTokensByIDPrefix :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, CAST(u.id IS NULL AS BOOLEAN) AS owner_deleted
FROM delegation_tokens t
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.id >= sqlc.arg(id_lo)
  AND t.id < sqlc.arg(id_hi)
  AND t.id > sqlc.arg(id_gt)
  AND (t.user_id = sqlc.arg(user_id) OR CAST(sqlc.arg(user_id) AS TEXT) = '')
  AND (CAST(sqlc.arg(include_revoked) AS INTEGER) = 1 OR t.revoked_at IS NULL)
ORDER BY t.id ASC
LIMIT sqlc.arg(limit);
