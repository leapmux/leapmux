-- Registered apps. Every statement here is owner-aware: an app with a
-- non-NULL owner_user_id is visible and authorizable ONLY to that user, and a
-- NULL one is hub-wide. The rule lives in the WHERE clause rather than in a
-- Go check the caller must remember.

-- name: CreateOAuthClient :one
-- The stored row, so RegisterApp answers from what the database wrote -- the
-- DB-defaulted created_at/updated_at and the projected icon presence -- rather
-- than a Go-side projection of the INSERT parameters (see GetOAuthClient for
-- GetOAuthClient's shape). The icon comes back as the BYTES themselves: sqlc
-- does not honor a RETURNING alias on either dialect, and Create runs once per
-- registration, so the blob's 64 KiB ceiling is not a hot-path cost the way
-- Get's projection avoids.
INSERT INTO oauth_clients (
    client_id, owner_user_id, secret_hash, client_name,
    icon_blob, icon_media_type, client_uri, redirect_uris, scopes, grant_types,
    elevation_allowed, registration_source, verified_at, verified_by_user_id
) VALUES (
    sqlc.arg(client_id),
    sqlc.narg(owner_user_id),
    sqlc.narg(secret_hash),
    sqlc.arg(client_name),
    sqlc.narg(icon_blob),
    sqlc.narg(icon_media_type),
    sqlc.arg(client_uri),
    sqlc.arg(redirect_uris),
    sqlc.arg(scopes),
    sqlc.arg(grant_types),
    sqlc.arg(elevation_allowed),
    sqlc.arg(registration_source),
    sqlc.narg(verified_at),
    sqlc.narg(verified_by_user_id)
)
RETURNING client_id, owner_user_id, secret_hash, client_name,
       icon_blob, client_uri, redirect_uris,
       scopes, grant_types, elevation_allowed, registration_source,
       verified_at, verified_by_user_id, created_at, updated_at, revoked_at;

-- name: GetOAuthClient :one
-- The row WHATEVER its state, revoked included. A revoked app must still be
-- readable: loadBearer joins it to refuse a live credential on a retired app,
-- and the disconnect surface has to state what it revoked.
--
-- The icon BYTES are absent on purpose: every reader of the full row needs at
-- most whether an icon exists, and the column holds up to 64 KiB that the
-- token endpoint, every consent page and every device poll would otherwise
-- drag per request. GetOAuthClientIcon serves the one reader that wants bytes.
SELECT client_id, owner_user_id, secret_hash, client_name,
       COALESCE(LENGTH(icon_blob), 0) AS icon_bytes, client_uri, redirect_uris,
       scopes, grant_types, elevation_allowed, registration_source,
       verified_at, verified_by_user_id, created_at, updated_at, revoked_at
FROM oauth_clients WHERE client_id = sqlc.arg(client_id);

-- name: LockOAuthClientForElevation :one
-- SQLite transactions acquire the write lock at BEGIN IMMEDIATE.
SELECT client_id FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND elevation_allowed;

-- name: LockActiveOAuthClient :one
-- SQLite transactions acquire the write lock at BEGIN IMMEDIATE.
SELECT client_id FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL;

-- name: GetOAuthClientPolicyForUpdate :one
-- Reads the live registration's policy columns inside a write transaction so
-- Update and SetElevationAllowed can compare before/after policy and emit
-- durable revocation_events atomically. SQLite holds the write lock from
-- BEGIN IMMEDIATE.
SELECT scopes, elevation_allowed FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL;

-- name: GetOAuthClientIcon :one
-- The icon bytes, their media type, and the three facts that gate serving
-- them, for the /oauth/apps/<id>/icon asset
-- endpoint alone. Serving the bytes from the full-row Get would put a 64 KiB
-- blob on every token exchange and consent page that only needs the row's
-- other columns.
SELECT icon_blob, icon_media_type, verified_at, registration_source, revoked_at
FROM oauth_clients WHERE client_id = sqlc.arg(client_id);

-- name: ListOAuthClients :many
-- The one app listing, answering both questions a reader can ask: their own
-- private registrations, plus the hub-wide catalogue when include_hub_wide
-- says the reader is an administrator. An administrator edits the catalogue
-- AND their own apps; everybody else sees what they registered. Keyset on
-- (created_at DESC, client_id DESC), riding idx_oauth_clients_owner.
--
-- hub_wide_only narrows the same statement to the catalogue alone: the
-- administration panel's listing, which must not carry the administrator's
-- own private rows only for the caller to discard them.
--
-- include_revoked widens the page to retired rows, which the "include retired"
-- listing asks for; the default keeps the live-only shape every authorize
-- surface reads. The explicit column list drops the icon bytes for the same
-- reason GetOAuthClient does.
SELECT client_id, owner_user_id, secret_hash, client_name,
       COALESCE(LENGTH(icon_blob), 0) AS icon_bytes, client_uri, redirect_uris,
       scopes, grant_types, elevation_allowed, registration_source,
       verified_at, verified_by_user_id, created_at, updated_at, revoked_at
FROM oauth_clients
WHERE (revoked_at IS NULL OR sqlc.arg(include_revoked))
  AND (CASE WHEN sqlc.arg(hub_wide_only)
       THEN owner_user_id IS NULL
       ELSE (owner_user_id = sqlc.arg(user_id)
             OR (owner_user_id IS NULL AND sqlc.arg(include_hub_wide)))
       END)
  AND (sqlc.narg(cursor_time) IS NULL
       OR created_at < sqlc.narg(cursor_time)
       OR (created_at = sqlc.narg(cursor_time) AND client_id < sqlc.narg(cursor_id)))
ORDER BY created_at DESC, client_id DESC
LIMIT sqlc.arg(limit);

-- name: UpdateOAuthClient :execresult
-- The owner guard is IN the statement, and it is the whole authorization: a
-- NULL owner_user_id row is editable by an administrator (caller_is_admin,
-- bound by the calling service), and an owned one only by its owner. A
-- read-then-write pair would leave a window in which the row changes hands
-- between the two.
--
-- Editing a redirect URI is the single most dangerous write on this surface --
-- it diverts an in-flight authorization code to an address the editor chose --
-- which is why the calling service demands an elevated credential for it.
--
-- A BUILTIN registration is excluded: its fields are constants of the build,
-- so an edit would put the row and internal/hub/oauthapp into disagreement.
UPDATE oauth_clients
SET client_name = sqlc.arg(client_name),
    client_uri = sqlc.arg(client_uri),
    redirect_uris = sqlc.arg(redirect_uris),
    scopes = sqlc.arg(scopes),
    grant_types = sqlc.arg(grant_types),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND registration_source <> sqlc.arg(builtin_source)
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: SetOAuthClientElevationAllowed :execresult
-- The elevation flag alone, because it is the one field the app list toggles
-- inline -- and because it is the ONE field a built-in registration may still
-- change. An operator who does not want `leapmux control admin ...` to elevate
-- must be able to say so.
UPDATE oauth_clients
SET elevation_allowed = sqlc.arg(elevation_allowed),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: SetOAuthClientIcon :execresult
UPDATE oauth_clients
SET icon_blob = sqlc.narg(icon_blob),
    icon_media_type = sqlc.narg(icon_media_type),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND registration_source <> sqlc.arg(builtin_source)
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: SetOAuthClientVerified :execresult
-- Only an administrator vouches, and the two columns move together so the
-- half-vouch CHECK can never be violated. The admin requirement lives in the
-- WHERE clause beside every other write's authorization on this table: a
-- caller that forgot the Go-side check must not reach the row.
UPDATE oauth_clients
SET verified_at = sqlc.narg(verified_at),
    verified_by_user_id = sqlc.narg(verified_by_user_id),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND sqlc.arg(caller_is_admin);

-- name: RevokeOAuthClient :execresult
-- Revoke, not delete. It is the verb the surface offers, because a hard delete
-- of an app with live credentials is refused by the RESTRICT foreign key --
-- and because revocation is what the caller can cascade with each credential's
-- lifecycle effects.
UPDATE oauth_clients
SET revoked_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
  AND registration_source <> sqlc.arg(builtin_source)
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: RevokeAPITokensForOAuthClient :many
-- The cascade of an APP RETIREMENT: every credential the app holds, across
-- every user. The per-user cascade of a disconnect lives in its own statement
-- (RevokeUserAPITokensForOAuthClient) rather than in an EMPTY-string sentinel
-- here, so a caller that forgets the user cannot widen one account's
-- disconnect into everybody's. Returns the revoked rows so the store adapter
-- emits one durable revocation_events row per revoked credential atomically.
UPDATE api_tokens
SET revoked_at = sqlc.arg(now)
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL
RETURNING id, user_id;

-- name: RevokeUserAPITokensForOAuthClient :many
-- The cascade of a DISCONNECT: this one account's credentials for the app.
-- The user bind is NOT optional here, which is the point of the split -- see
-- RevokeAPITokensForOAuthClient. Returns the revoked rows so the store adapter
-- emits one durable revocation_events row per revoked credential atomically.
UPDATE api_tokens
SET revoked_at = sqlc.arg(now)
WHERE client_id = sqlc.arg(client_id)
  AND user_id = sqlc.arg(user_id)
  AND revoked_at IS NULL
RETURNING id, user_id;

-- name: ListLiveAPITokenOwnersForOAuthClient :many
-- Plaintext id and user_id of every live credential for an app, without
-- reading granted_scopes ciphertext. Used by SetElevationAllowed so one
-- token's undecryptable scope ciphertext cannot block disabling elevation.
SELECT id, user_id FROM api_tokens
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL;

-- name: ListAPITokenIDsForOAuthClient :many
-- The ids the cascade above will revoke, read BEFORE it runs so the caller can
-- apply each row's lifecycle effects (cache eviction, lease drain, channel
-- close) after the transaction commits. Lifecycle effects ACCUMULATE, so they
-- must not run inside a transaction the store may retry.
--
-- granted_scopes rides along, because a caller that is NARROWING the app's
-- registered ceiling rather than retiring it needs to know which of these
-- credentials actually loses something: a scope removed from the registration
-- costs a channel teardown only for the credentials that held it, and closing
-- every one of a hub-wide app's channels would be an outage for accounts whose
-- grant never reached the removed permission.
SELECT id, user_id, granted_scopes FROM api_tokens
WHERE client_id = sqlc.arg(client_id)
  AND revoked_at IS NULL;

-- name: ListUserAPITokenIDsForOAuthClient :many
-- The per-user form of the listing above, paired with
-- RevokeUserAPITokensForOAuthClient: the refs a DISCONNECT will revoke.
SELECT id, user_id, granted_scopes FROM api_tokens
WHERE client_id = sqlc.arg(client_id)
  AND user_id = sqlc.arg(user_id)
  AND revoked_at IS NULL;

-- name: CountLiveAPITokensForOAuthClient :one
SELECT COUNT(*) FROM api_tokens
WHERE client_id = sqlc.arg(client_id) AND revoked_at IS NULL;

-- name: CountLiveAPITokensForOAuthClients :many
-- The batched form of CountLiveAPITokensForOAuthClient, for a listing page:
-- one GROUP BY round trip answers every row's live count, where the
-- per-client form cost one query per row on a page that grows with the
-- number of registered apps.
SELECT client_id, COUNT(*) AS live_credentials FROM api_tokens
WHERE revoked_at IS NULL AND client_id IN (sqlc.slice(client_ids))
GROUP BY client_id;

-- name: CountAPITokensForOAuthClient :one
-- EVERY credential row, revoked ones included, because that is what the
-- RESTRICT foreign key counts. CountLiveAPITokensForOAuthClient answers a
-- different question -- what the app can still do -- and using it as the
-- delete precondition told an operator to revoke and then refused the delete
-- anyway, with a raw constraint error.
SELECT COUNT(*) FROM api_tokens
WHERE client_id = sqlc.arg(client_id);

-- name: DeleteAuthorizationCodesForOAuthClient :execresult
-- One-shot authorization codes cleared so the app delete below can proceed.
-- api_tokens is deliberately NOT here: a revoked credential is history, and
-- the delete refuses while one exists.
DELETE FROM oauth_authorization_codes WHERE client_id = sqlc.arg(client_id);

-- name: LockDeletableOAuthClient :one
-- Authorize and lock the app before deleting its one-shot flow rows.
SELECT client_id FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND registration_source <> sqlc.arg(builtin_source)
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: DeleteOAuthClient :execresult
-- The HARD delete, for an app that never held a credential. The RESTRICT
-- foreign key refuses it otherwise, which is the point: a delete that silently
-- orphaned credentials would be worse than a refusal.
DELETE FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND registration_source <> sqlc.arg(builtin_source)
  AND (
      (owner_user_id IS NULL AND sqlc.arg(caller_is_admin))
      OR owner_user_id = sqlc.arg(caller_user_id)
  );

-- name: UpsertBuiltInOAuthClient :exec
-- Seeds one built-in registration on a fresh database, and reconciles it on
-- every boot: the SET list below names ONLY the columns that are constants of
-- the build (see internal/hub/oauthapp). Everything else is deliberately
-- absent from it, which is what preserves the operator's decisions across
-- restarts:
--
--   * elevation_allowed -- the ONE field an operator may change on a built-in
--     (SetAppElevationAllowed), so `control admin` keeps working after every
--     restart. The INSERT branch states TRUE for the same reason the
--     migration's seed rows did: the CLI needs it, and seeding it off would
--     take a working capability away.
--   * verified_at / verified_by_user_id -- ClientIsVerified answers true for
--     a builtin by construction, so these stay NULL; a hand-set value is
--     still an operator's row state and is not the seed's to clear.
--   * revoked_at -- fail-safe: a row some path retired stays retired.
--   * updated_at -- the row's own clock. A boot that changed no constant
--     writes nothing observable, so "when did this app last change" keeps
--     answering the operator's last edit rather than the last restart.
--   * owner_user_id, created_at -- the row's own history
--     from its first boot. A reconciliation that rewrote created_at would
--     make the registration look brand new on every upgrade.
INSERT INTO oauth_clients (
    client_id, client_name, client_uri, redirect_uris, scopes, grant_types,
    elevation_allowed, registration_source, created_at, updated_at
) VALUES (
    sqlc.arg(client_id),
    sqlc.arg(client_name),
    sqlc.arg(client_uri),
    sqlc.arg(redirect_uris),
    sqlc.arg(scopes),
    sqlc.arg(grant_types),
    sqlc.arg(elevation_allowed),
    sqlc.arg(registration_source),
    sqlc.arg(created_at),
    sqlc.arg(updated_at)
)
ON CONFLICT (client_id) DO UPDATE SET
    client_name = EXCLUDED.client_name,
    client_uri = EXCLUDED.client_uri,
    redirect_uris = EXCLUDED.redirect_uris,
    scopes = EXCLUDED.scopes,
    grant_types = EXCLUDED.grant_types,
    registration_source = EXCLUDED.registration_source;

-- name: ListOAuthClientsByIDExact :many
SELECT client_id, owner_user_id, secret_hash, client_name,
       COALESCE(LENGTH(icon_blob), 0) AS icon_bytes, client_uri, redirect_uris,
       scopes, grant_types, elevation_allowed, registration_source,
       verified_at, verified_by_user_id, created_at, updated_at, revoked_at
FROM oauth_clients
WHERE client_id = sqlc.arg(client_id)
  AND (revoked_at IS NULL OR CAST(sqlc.arg(include_revoked) AS INTEGER) = 1)
  AND (CASE WHEN CAST(sqlc.arg(hub_wide_only) AS INTEGER) = 1
       THEN owner_user_id IS NULL
       ELSE (owner_user_id = sqlc.arg(user_id)
             OR (owner_user_id IS NULL AND CAST(sqlc.arg(include_hub_wide) AS INTEGER) = 1))
       END);

-- name: ListOAuthClientsByIDPrefix :many
SELECT client_id, owner_user_id, secret_hash, client_name,
       COALESCE(LENGTH(icon_blob), 0) AS icon_bytes, client_uri, redirect_uris,
       scopes, grant_types, elevation_allowed, registration_source,
       verified_at, verified_by_user_id, created_at, updated_at, revoked_at
FROM oauth_clients
WHERE client_id >= sqlc.arg(id_lo)
  AND client_id < sqlc.arg(id_hi)
  AND client_id > sqlc.arg(id_gt)
  AND (revoked_at IS NULL OR CAST(sqlc.arg(include_revoked) AS INTEGER) = 1)
  AND (CASE WHEN CAST(sqlc.arg(hub_wide_only) AS INTEGER) = 1
       THEN owner_user_id IS NULL
       ELSE (owner_user_id = sqlc.arg(user_id)
             OR (owner_user_id IS NULL AND CAST(sqlc.arg(include_hub_wide) AS INTEGER) = 1))
       END)
ORDER BY client_id ASC
LIMIT sqlc.arg(limit);
