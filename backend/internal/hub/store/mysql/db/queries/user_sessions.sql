-- Clock rule: expires_at and last_active_at are written and compared on the
-- hub's clock (sqlc.arg(now)), never the database clock. Audit-only created_at
-- keeps the database clock.

-- name: CreateUserSession :exec
INSERT INTO user_sessions (
    id, secret_hash, user_id, last_active_at, expires_at, user_agent, ip_address, issued_to_client, auth_generation, elevation_proven_at, elevation_expires_at
) VALUES (
    sqlc.arg(id),
    sqlc.arg(secret_hash),
    sqlc.arg(user_id),
    sqlc.arg(last_active_at),
    sqlc.arg(expires_at),
    sqlc.arg(user_agent),
    sqlc.arg(ip_address),
    sqlc.narg(issued_to_client),
    (SELECT auth_generation FROM users WHERE users.id = sqlc.arg(user_id)),
    sqlc.narg(elevation_proven_at),
    sqlc.narg(elevation_expires_at)
);

-- name: GetUserSessionByID :one
SELECT * FROM user_sessions WHERE id = ? AND expires_at > sqlc.arg(now);

-- name: TouchUserSession :execrows
-- The expires_at predicate is what keeps an expired session dead. The Hub
-- serves a validated session from an in-memory cache for a short window, so a
-- request can reach this UPDATE after the row expired; without the predicate
-- that request would slide a dead session forward and revive it.
-- last_active_at and expires_at both bind the hub clock so the debounce
-- threshold comparison stays on one clock.
UPDATE user_sessions
SET last_active_at = sqlc.arg(now),
    expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id)
  AND last_active_at < sqlc.arg(last_active_at)
  AND expires_at > sqlc.arg(now);

-- name: GetUserSessionForUpdate :one
SELECT id, user_id FROM user_sessions
WHERE id = ?
FOR UPDATE;

-- name: DeleteUserSession :execresult
DELETE FROM user_sessions WHERE id = ?;

-- name: ValidateSessionWithUser :one
SELECT u.id, u.username, u.is_admin, u.email_verified, u.email, s.secret_hash, s.created_at, s.expires_at, s.auth_generation, s.elevation_proven_at, s.elevation_expires_at
FROM user_sessions s
JOIN users u ON s.user_id = u.id
WHERE s.id = ?
  AND s.expires_at > sqlc.arg(now)
  AND u.deleted_at IS NULL
  AND s.auth_generation >= u.auth_generation;

-- Elevation ("sudo mode"). CreateUserSession and the three update statements
-- below own every write to elevation_proven_at / elevation_expires_at.
--
-- elevation_proven_at is the instant a factor was proven. CreateUserSession
-- can set it for a factor sign-in; ElevateUserSession replaces it on step-up.
-- elevation_expires_at slides forward on each
-- successful sensitive action.
--
-- TWO writers hold the absolute cap, and both bind store.ElevationMaxTotal.
-- ElevateUserSession writes the anchor and the first deadline in one statement,
-- so the store clamps that deadline in Go before it binds it (see
-- ElevateSessionParams.ClampedExpiresAt). SlideUserSessionElevation measures
-- the ceiling from the STORED anchor, which Go never reads, so it clamps in
-- SQL. The slide alone is not sufficient: GREATEST keeps the deadline
-- monotone, so it can never SHORTEN an over-long deadline that the grant
-- wrote. Neither parameter struct carries a ceiling field, so no caller can
-- widen the cap, and none can pass 0 and make every slide a silent no-op.

-- name: ElevateUserSession :execresult
-- Proves a fresh factor: it restarts BOTH the anchor and the deadline, so a
-- new ceremony grants a whole new maximum window rather than adding to an
-- old one.
--
-- elevation_expires_at arrives ALREADY CLAMPED to elevation_proven_at +
-- store.ElevationMaxTotal; ElevateSessionParams.ClampedExpiresAt applies the
-- cap, because both instants are Go values here. See the block comment above.
UPDATE user_sessions
SET elevation_proven_at = sqlc.arg(elevation_proven_at),
    elevation_expires_at = sqlc.arg(elevation_expires_at)
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND expires_at > sqlc.arg(now);

-- name: SlideUserSessionElevation :execresult
-- GREATEST keeps the deadline monotone (a late request cannot shorten it),
-- and LEAST(..., elevation_proven_at + cap) enforces the absolute ceiling. Both run
-- in SQL so a slide cannot over-extend whatever the caller passes.
-- max_total_micros is NOT a caller parameter: sessions.go binds
-- store.ElevationMaxTotal into it. The statement adds the cap in microseconds so
-- DATETIME(3) keeps its millisecond precision.
--
-- There is no expires_at guard, unlike ElevateUserSession. A slide runs only
-- after a request that this session just authenticated, so
-- ValidateSessionWithUser already required a live session; and a lapsed
-- elevation cannot be resurrected here, because elevation_expires_at > now must
-- hold.
--
-- The window_deadline parameter is ALSO compared against elevation_expires_at
-- in the WHERE, which is what gives sqlc a column type for it: inside
-- min()/LEAST() it has none, and an untyped parameter escapes the
-- compile-time guarantee that only a canonical-layout valuer can be bound
-- (see TestGeneratedInterfaceParamsAreAllowlisted). The comparison is not
-- decoration: it also skips the write entirely when the caller's deadline is
-- not ahead of the stored one.
UPDATE user_sessions
SET elevation_expires_at = GREATEST(
        elevation_expires_at,
        LEAST(
            sqlc.arg(window_deadline),
            DATE_ADD(elevation_proven_at, INTERVAL CAST(sqlc.arg(max_total_micros) AS SIGNED) MICROSECOND)
        )
    )
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND elevation_proven_at IS NOT NULL
  AND elevation_expires_at IS NOT NULL
  AND elevation_expires_at > sqlc.arg(now)
  AND sqlc.arg(window_deadline) > elevation_expires_at;

-- name: DropUserSessionElevation :execresult
UPDATE user_sessions
SET elevation_proven_at = NULL,
    elevation_expires_at = NULL
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id)
  AND elevation_expires_at IS NOT NULL;

-- name: RefreshUserSessionAuthGeneration :execresult
UPDATE user_sessions s
JOIN users u ON u.id = s.user_id AND u.deleted_at IS NULL
SET s.auth_generation = u.auth_generation
WHERE s.id = sqlc.arg(session_id) AND s.user_id = sqlc.arg(user_id);

-- name: DeleteExpiredUserSessions :execresult
DELETE FROM user_sessions WHERE expires_at < sqlc.arg(now) ORDER BY expires_at ASC, last_active_at ASC, id ASC LIMIT 1000;

-- name: DeleteUserSessionsByUser :exec
DELETE FROM user_sessions WHERE user_id = ?;

-- name: DeleteOtherUserSessions :exec
DELETE FROM user_sessions WHERE user_id = ? AND id != ?;

-- name: ListUserSessionsByUserID :many
SELECT * FROM user_sessions
WHERE user_id = sqlc.arg(user_id) AND expires_at > sqlc.arg(now)
  AND (sqlc.narg(cursor_time) IS NULL OR last_active_at < sqlc.narg(cursor_time) OR (last_active_at = sqlc.narg(cursor_time) AND id < sqlc.narg(cursor_id)))
ORDER BY last_active_at DESC, id DESC
LIMIT ?;

-- name: ListAllActiveSessions :many
SELECT s.id, s.user_id, COALESCE(u.username, '') AS username, (u.id IS NULL) AS user_deleted, s.created_at, s.last_active_at, s.expires_at, s.ip_address, s.user_agent
FROM user_sessions s
LEFT JOIN users u ON s.user_id = u.id AND u.deleted_at IS NULL
WHERE s.expires_at > sqlc.arg(now)
  AND (sqlc.narg(cursor_time) IS NULL OR s.last_active_at < sqlc.narg(cursor_time) OR (s.last_active_at = sqlc.narg(cursor_time) AND s.id < sqlc.narg(cursor_id)))
ORDER BY s.last_active_at DESC, s.id DESC
LIMIT ?;

-- name: ListUserSessionsByUserIDAndExactID :many
SELECT * FROM user_sessions
WHERE user_id = sqlc.arg(user_id)
  AND expires_at > sqlc.arg(now)
  AND id = sqlc.arg(id);

-- name: ListUserSessionsByUserIDAndIDPrefix :many
SELECT * FROM user_sessions
WHERE user_id = sqlc.arg(user_id)
  AND expires_at > sqlc.arg(now)
  AND id >= sqlc.arg(id_lo)
  AND id < sqlc.arg(id_hi)
  AND id > sqlc.arg(id_gt)
ORDER BY id ASC
LIMIT ?;

-- name: ListAllActiveSessionsByExactID :many
SELECT s.id, s.user_id, COALESCE(u.username, '') AS username, (u.id IS NULL) AS user_deleted, s.created_at, s.last_active_at, s.expires_at, s.ip_address, s.user_agent
FROM user_sessions s
LEFT JOIN users u ON s.user_id = u.id AND u.deleted_at IS NULL
WHERE s.expires_at > sqlc.arg(now)
  AND s.id = sqlc.arg(id);

-- name: ListAllActiveSessionsByIDPrefix :many
SELECT s.id, s.user_id, COALESCE(u.username, '') AS username, (u.id IS NULL) AS user_deleted, s.created_at, s.last_active_at, s.expires_at, s.ip_address, s.user_agent
FROM user_sessions s
LEFT JOIN users u ON s.user_id = u.id AND u.deleted_at IS NULL
WHERE s.expires_at > sqlc.arg(now)
  AND s.id >= sqlc.arg(id_lo)
  AND s.id < sqlc.arg(id_hi)
  AND s.id > sqlc.arg(id_gt)
ORDER BY s.id ASC
LIMIT ?;
