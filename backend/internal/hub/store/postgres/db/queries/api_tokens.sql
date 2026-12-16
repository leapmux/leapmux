-- name: CreateAPIToken :exec
INSERT INTO api_tokens (
    id, user_id, client_id, installation_name, granted_scopes, issuance, secret_hash,
    refresh_hash, expires_at, refresh_expires_at, auth_generation
) VALUES (
    sqlc.arg(id),
    sqlc.arg(user_id),
    sqlc.arg(client_id),
    sqlc.arg(installation_name),
    sqlc.arg(granted_scopes),
    sqlc.arg(issuance),
    sqlc.arg(secret_hash),
    sqlc.arg(refresh_hash),
    sqlc.arg(expires_at),
    sqlc.arg(refresh_expires_at),
    (SELECT auth_generation FROM users WHERE users.id = sqlc.arg(user_id))
);

-- name: GetAPITokenByID :one
-- The oauth_clients join is INNER and total: api_tokens.client_id is NOT NULL
-- with a foreign key, so every credential names a registered app.
--
-- It carries five facts validation needs and the row cannot hold:
--
--   * client_name, so a listing can group by app rather than by installation;
--   * scopes, the app's registered permission CEILING, so loadBearer can
--     narrow a stored grant the moment an owner removes a permission from the
--     registration -- see elevation_allowed below for the same argument;
--   * elevation_allowed, so loadBearer can ZERO a live elevation window the
--     moment an owner turns the flag off -- at the next request, rather than
--     at the next write;
--   * policy_generation, so durable narrowing replays evict only pre-narrowing
--     credentials and spare post-narrowing reconnects;
--   * the app's own revoked_at, so a hub that died part-way through a
--     disconnect cannot leave a live credential on a retired app.
--
-- The two ceilings read here are the same rule applied to two columns: the
-- registration is authoritative at every VALIDATION rather than only at the
-- mint, so an owner's edit takes effect on the next request instead of on the
-- next mint.
SELECT sqlc.embed(t),
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.policy_generation AS client_policy_generation,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
WHERE id = $1;

-- name: ListAPITokensByUser :many
-- The user's OWN device listing (Preferences -> CLI tokens). Keyset on
-- (created_at DESC, id DESC) like every other listing in the hub, and it
-- rides idx_api_tokens_user_created.
--
-- client_verified_at and client_registration_source ride along so the mapper
-- can state whether an administrator vouched for the app -- a fact the
-- connected-app list labels every row with, exactly as the consent screen
-- does. See store.ClientIsVerified for why the source is part of the answer.
SELECT sqlc.embed(t),
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at,
       c.verified_at AS client_verified_at,
       c.registration_source AS client_registration_source
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND t.revoked_at IS NULL
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllAPITokens :many
-- Admin listing across all users (LEFT JOIN users for the owner username).
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllAPITokensIncludingRevoked :many
-- Forensics variant of ListAllAPITokens: includes revoked rows
-- (--include-revoked). No matching partial index serves this shape -- an
-- occasional admin forensics page may top-N sort, which is deliberate; the
-- live listings keep their partial-index seeks.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllAPITokensByUser :many
-- Per-user variant of ListAllAPITokens (the admin --user path): required
-- user_id equality on top of the same keyset + owner join.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE t.revoked_at IS NULL
  AND user_id = sqlc.arg(user_id)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: ListAllAPITokensByUserIncludingRevoked :many
-- Forensics variant of ListAllAPITokensByUser: includes revoked rows
-- (--include-revoked); see ListAllAPITokensIncludingRevoked for the
-- no-matching-index note.
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE user_id = sqlc.arg(user_id)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.narg(cursor_time)::timestamptz IS NULL
       OR t.created_at < sqlc.narg(cursor_time)::timestamptz
       OR (t.created_at = sqlc.narg(cursor_time)::timestamptz AND t.id < sqlc.narg(cursor_id)))
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit');

-- name: TouchAPIToken :exec
UPDATE api_tokens
SET last_used_at = NOW()
WHERE id = $1;

-- name: RotateAPITokenRefresh :execrows
-- Rotation rewrites BOTH secrets in place on the existing row: the
-- access secret_hash + access expires_at (so freshly-issued access
-- bearers validate against this row and use the new access TTL),
-- and the refresh_hash + refresh_expires_at (so the new refresh
-- replaces the rotated-out one). The previous refresh hash and its
-- grace window are preserved so any Hub can recognize a racing retry
-- and deterministically derive the same replacement pair.
--
-- granted_scopes rides the same statement. RFC 6749 section 6 lets a refresh
-- NARROW its grant, and a narrowing must land atomically with the rotation:
-- written separately, a hub that died between the two would leave the old
-- grant on a credential whose owner had just given part of it up.
UPDATE api_tokens
SET granted_scopes = sqlc.arg(new_granted_scopes),
    secret_hash = sqlc.arg(new_secret_hash),
    expires_at = sqlc.arg(new_expires_at),
    refresh_hash = sqlc.arg(new_refresh_hash),
    refresh_expires_at = sqlc.arg(new_refresh_expires_at),
    previous_refresh_hash = sqlc.arg(prev_refresh_hash),
    previous_refresh_expires_at = sqlc.arg(prev_refresh_expires_at)
WHERE id = sqlc.arg(id)
  AND revoked_at IS NULL
  AND refresh_hash = sqlc.arg(prev_refresh_hash);

-- name: RevokeAPIToken :one
UPDATE api_tokens
SET revoked_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND revoked_at IS NULL
RETURNING id, user_id;

-- name: RevokeOwnedAPIToken :one
-- Self-service revocation. The owner check is IN the statement, so no Go
-- path can revoke a row it read but does not own: a read-then-revoke pair
-- would leave a window where the row changes hands between the two.
UPDATE api_tokens
SET revoked_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id) AND revoked_at IS NULL
RETURNING id, user_id;

-- name: RevokeOtherUserAPITokens :execrows
-- Bulk revocation with ONE exclusion, the twin of DeleteOtherUserSessions.
--
-- keep_id is the acting command-line credential, and it survives. A password
-- change made FROM that credential must revoke every other credential the
-- account holds and keep the one that asked, exactly as the same change made
-- from a browser keeps the acting session. Without the exclusion the
-- credential destroyed itself as a side effect of its own success.
--
-- An EMPTY keep_id excludes nothing, because api_tokens.id is a primary key
-- and is never empty, so id != '' matches every row. That is the shape every
-- administrator path binds -- a reset or an account delete revokes the whole
-- set -- and it is the same convention DeleteOtherUserSessions uses.
UPDATE api_tokens
SET revoked_at = sqlc.arg(now)
WHERE user_id = sqlc.arg(user_id)
  AND id != sqlc.arg(keep_id)
  AND revoked_at IS NULL;

-- name: RefreshUserAPITokenAuthGeneration :execrows
-- Moves the kept command-line credential onto the account's new
-- auth_generation, the twin of RefreshUserSessionAuthGeneration.
--
-- The exclusion above is only half of "keep this credential alive". Bearer
-- validation refuses a row whose auth_generation is behind users.auth_generation
-- (auth.TokenValidator.validateRow), and the same transaction bumps that
-- column, so an unrevoked row that keeps the old generation still answers
-- "token revoked" on its next request.
--
-- A REVOKED row is excluded. The restamp exists to keep a live credential
-- live, and moving a revoked row onto the new epoch would say that the hub
-- still trusts it.
UPDATE api_tokens AS t
SET auth_generation = u.auth_generation
FROM users AS u
WHERE t.id = sqlc.arg(token_id)
  AND t.user_id = sqlc.arg(user_id)
  AND t.revoked_at IS NULL
  AND u.id = t.user_id
  AND u.deleted_at IS NULL;

-- name: DeleteExpiredAPITokensBefore :execrows
-- Hard-deletes a live row that can no longer authenticate AND can no longer
-- renew. The caller passes a cutoff behind "now" by a retention margin, so a
-- user who asks why the CLI stopped working can still be shown the row.
--
-- BOTH deadlines must be closed, and the access expiry is the one that decides
-- whether the row still works: bearer validation reads expires_at alone
-- (auth.validateRow), so a row whose access token is live must survive
-- whatever its refresh window says. An administrator issues a token with a
-- TTL of up to a year and a refresh window of ninety days, and a sweep on
-- the refresh column alone deleted that credential on day ninety-seven
-- while it still authenticated.
--
-- expires_at IS NULL means a token that never expires, so it is never swept
-- here. refresh_expires_at IS NULL means a row with no refresh deadline,
-- which is a closed deadline rather than an open one.
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT t.id FROM api_tokens t
    WHERE t.revoked_at IS NULL
      AND t.expires_at IS NOT NULL
      AND t.expires_at < sqlc.arg(cutoff)
      AND (t.refresh_expires_at IS NULL OR t.refresh_expires_at < sqlc.arg(cutoff))
    LIMIT 1000
)
DELETE FROM api_tokens t
USING to_delete d
WHERE t.id = d.id
  AND t.revoked_at IS NULL
  AND t.expires_at IS NOT NULL
  AND t.expires_at < sqlc.arg(cutoff)
  AND (t.refresh_expires_at IS NULL OR t.refresh_expires_at < sqlc.arg(cutoff));

-- name: DeleteRevokedAPITokensBefore :execrows
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT t.id FROM api_tokens t
    WHERE t.revoked_at IS NOT NULL AND t.revoked_at < sqlc.arg(cutoff)
    LIMIT 1000
)
DELETE FROM api_tokens WHERE id IN (SELECT id FROM to_delete);

-- Elevation ("sudo mode") for a command-line credential. Three statements own
-- every write to elevation_proven_at / elevation_expires_at, exactly as the
-- three on user_sessions do, and no other query touches those columns.
--
-- The rule is the SAME rule, deliberately. A bearer that could not elevate was
-- admitted unconditionally by the gate that protects hub settings, the user
-- surface and the mint, so possession of the credential file was the whole of
-- the check. It proves a factor through the browser step-up leg now, and one
-- proof admits restricted actions for the same sliding window a session gets.
--
-- The expires_at guard on the grant is NULL-tolerant: an api_tokens row with
-- no expires_at never expires on its own account, where a session row always
-- carries one.

-- name: ElevateAPIToken :execrows
-- Proves a fresh factor: it restarts BOTH the anchor and the deadline, so a
-- new ceremony grants a whole new maximum window rather than adding to an
-- old one.
--
-- elevation_expires_at arrives ALREADY CLAMPED to elevation_proven_at +
-- store.ElevationMaxTotal; ElevateAPITokenParams.ClampedExpiresAt applies the
-- cap. The slide clamps in SQL instead, because it measures the ceiling from
-- the stored anchor. Same rule, two writers.
UPDATE api_tokens
SET elevation_proven_at = sqlc.arg(elevation_proven_at),
    elevation_expires_at = sqlc.arg(elevation_expires_at)
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > sqlc.arg(now))
  -- The app must be ALLOWED to elevate. Enforced HERE, in the write, as well
  -- as at the endpoint: a bypass at either point still meets the other, so an
  -- app without oauth_clients.elevation_allowed has no window to write or to
  -- slide.
  AND api_tokens.client_id IN (
      -- Both sides are qualified: without it a reader has to know that the
      -- inner client_id binds to oauth_clients and the outer one to
      -- api_tokens, which is exactly the kind of scope question a name should
      -- not raise.
      SELECT oauth_clients.client_id FROM oauth_clients
      WHERE oauth_clients.elevation_allowed AND oauth_clients.revoked_at IS NULL
  );

-- name: SlideAPITokenElevation :execrows
-- The clamping, the monotonicity and the untyped-parameter note are the same
-- as SlideUserSessionElevation's in user_sessions.sql; read that one first.
UPDATE api_tokens
SET elevation_expires_at = GREATEST(
        elevation_expires_at,
        LEAST(
            sqlc.arg(window_deadline),
            elevation_proven_at + CAST(sqlc.arg(max_total_micros) AS BIGINT) * INTERVAL '1 microsecond'
        )
    )
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND elevation_proven_at IS NOT NULL
  AND elevation_expires_at IS NOT NULL
  AND elevation_expires_at > sqlc.arg(now)
  AND sqlc.arg(window_deadline) > elevation_expires_at
  -- The app must be ALLOWED to elevate. Enforced HERE, in the write, as well
  -- as at the endpoint: a bypass at either point still meets the other, so an
  -- app without oauth_clients.elevation_allowed has no window to write or to
  -- slide.
  AND api_tokens.client_id IN (
      -- Both sides are qualified: without it a reader has to know that the
      -- inner client_id binds to oauth_clients and the outer one to
      -- api_tokens, which is exactly the kind of scope question a name should
      -- not raise.
      SELECT oauth_clients.client_id FROM oauth_clients
      WHERE oauth_clients.elevation_allowed AND oauth_clients.revoked_at IS NULL
  );

-- name: DropAPITokenElevation :execrows
UPDATE api_tokens
SET elevation_proven_at = NULL,
    elevation_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND elevation_expires_at IS NOT NULL;

-- name: ListAPITokensByUserIDExact :many
SELECT sqlc.embed(t),
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at,
       c.verified_at AS client_verified_at,
       c.registration_source AS client_registration_source
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND t.revoked_at IS NULL
  AND t.id = sqlc.arg(id)::text;

-- name: ListAPITokensByUserIDPrefix :many
SELECT sqlc.embed(t),
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at,
       c.verified_at AS client_verified_at,
       c.registration_source AS client_registration_source
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
WHERE t.user_id = sqlc.arg(user_id)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND t.revoked_at IS NULL
  AND t.id >= sqlc.arg(id_lo)::text
  AND t.id < sqlc.arg(id_hi)::text
  AND t.id > sqlc.arg(id_gt)::text
ORDER BY t.id ASC
LIMIT sqlc.arg('limit');

-- name: ListAllAPITokensByIDExact :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.arg(user_id)::text = '' OR t.user_id = sqlc.arg(user_id)::text)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.arg(include_revoked)::boolean OR t.revoked_at IS NULL)
  AND t.id = sqlc.arg(id)::text;

-- name: ListAllAPITokensByIDPrefix :many
SELECT sqlc.embed(t), COALESCE(u.username, '') AS owner_username, (u.id IS NULL)::boolean AS owner_deleted,
       c.client_name AS client_name,
       c.scopes AS client_scopes,
       c.elevation_allowed AS client_elevation_allowed,
       c.revoked_at AS client_revoked_at
FROM api_tokens t
JOIN oauth_clients c ON c.client_id = t.client_id
LEFT JOIN users u ON t.user_id = u.id AND u.deleted_at IS NULL
WHERE (sqlc.arg(user_id)::text = '' OR t.user_id = sqlc.arg(user_id)::text)
  AND (sqlc.arg(client_id)::text = '' OR t.client_id = sqlc.arg(client_id)::text)
  AND (sqlc.arg(include_revoked)::boolean OR t.revoked_at IS NULL)
  AND t.id >= sqlc.arg(id_lo)::text
  AND t.id < sqlc.arg(id_hi)::text
  AND t.id > sqlc.arg(id_gt)::text
ORDER BY t.id ASC
LIMIT sqlc.arg('limit');
