-- name: CreateRegistrationKey :exec
INSERT INTO worker_registration_keys (id, key_hash, created_by, expires_at) VALUES (?, ?, ?, ?);

-- name: GetRegistrationKeyByID :one
SELECT * FROM worker_registration_keys WHERE id = ?;

-- name: GetRegistrationKeyByHash :one
SELECT * FROM worker_registration_keys WHERE key_hash = ?;

-- name: GetOwnedRegistrationKey :one
SELECT * FROM worker_registration_keys WHERE key_hash = ? AND created_by = ?;

-- ExtendRegistrationKey atomically rewrites expires_at iff the row is
-- owned by created_by AND still live (current expires_at > now). The
-- liveness guard closes the resurrection race against a concurrent
-- Consume: an Extend that started before Consume but lands after must
-- not revive the dead row.
-- name: ExtendRegistrationKey :execresult
UPDATE worker_registration_keys
SET expires_at = sqlc.arg(new_expires_at)
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(created_by)
  AND expires_at > sqlc.arg(now);

-- SoftDeleteRegistrationKey is the user-initiated path; ownership lives
-- in the WHERE clause so a single roundtrip both authorizes and acts.
-- The liveness guard (current expires_at > now) refuses a dead row --
-- expired, consumed or already revoked -- as ExtendRegistrationKey does.
-- Without it, a repeated revoke moves an old expires_at forward to now,
-- and the purge, which deletes by age, keeps the row longer. The service
-- layer maps 0 rows to NotFound.
-- name: SoftDeleteRegistrationKey :execresult
UPDATE worker_registration_keys
SET expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id)
  AND created_by = sqlc.arg(created_by)
  AND expires_at > sqlc.arg(now);

-- MySQL has no UPDATE ... RETURNING. The Go store wraps these two
-- statements in a transaction with the SELECT taking a row lock.
-- name: GetActiveRegistrationKeyForUpdate :one
SELECT * FROM worker_registration_keys WHERE id = ? AND expires_at > ? FOR UPDATE;

-- ConsumeSoftDeleteRegistrationKey runs inside the Consume transaction,
-- after GetActiveRegistrationKeyForUpdate has authorized the row via the
-- row lock. No ownership check here -- Consume is invoked by the worker
-- presenting the bearer key, not by the key's owner.
-- name: ConsumeSoftDeleteRegistrationKey :exec
UPDATE worker_registration_keys SET expires_at = ? WHERE id = ?;

-- name: HardDeleteExpiredRegistrationKeysBefore :execresult
DELETE FROM worker_registration_keys WHERE id IN (
    SELECT id FROM (
        SELECT worker_registration_keys.id
        FROM worker_registration_keys
        WHERE worker_registration_keys.expires_at < ?
        ORDER BY worker_registration_keys.expires_at ASC, worker_registration_keys.id ASC
        LIMIT 1000
    ) inner_q
);

-- Both opt-in filters (active-only via `now`, cursor via cursor_time/cursor_id)
-- use sqlc.narg so a NULL bind selects the "no filter" branch. A repeated narg
-- reference still compiles to one `?` per occurrence, but sqlc collapses them
-- onto a single typed Go param field (bound once per placeholder by the
-- generated code) -- unlike the old hand-doubled `?` pairs, which surfaced as
-- opaque ColumnN fields the caller had to fill twice.
-- name: ListRegistrationKeysAdmin :many
SELECT k.id, k.created_by, k.created_at, k.expires_at,
       COALESCE(u.username, '') AS creator_username, (u.id IS NULL) AS creator_deleted
FROM worker_registration_keys k
LEFT JOIN users u ON k.created_by = u.id AND u.deleted_at IS NULL
WHERE (sqlc.narg(now) IS NULL OR k.expires_at > sqlc.narg(now))
  AND (sqlc.narg(cursor_time) IS NULL OR k.created_at < sqlc.narg(cursor_time) OR (k.created_at = sqlc.narg(cursor_time) AND k.id < sqlc.narg(cursor_id)))
ORDER BY k.created_at DESC, k.id DESC
LIMIT ?;

-- AdminSoftDeleteRegistrationKey is the operator path: no ownership
-- check, and the same liveness guard as SoftDeleteRegistrationKey.
-- name: AdminSoftDeleteRegistrationKey :execresult
UPDATE worker_registration_keys
SET expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id) AND expires_at > sqlc.arg(now);

-- name: ListRegistrationKeysAdminByExactID :many
SELECT k.id, k.created_by, k.created_at, k.expires_at,
       COALESCE(u.username, '') AS creator_username, (u.id IS NULL) AS creator_deleted
FROM worker_registration_keys k
LEFT JOIN users u ON k.created_by = u.id AND u.deleted_at IS NULL
WHERE k.id = sqlc.arg(id)
  AND (CAST(sqlc.arg(include_expired) AS SIGNED) != 0 OR k.expires_at > sqlc.arg(now));

-- name: ListRegistrationKeysAdminByIDPrefix :many
SELECT k.id, k.created_by, k.created_at, k.expires_at,
       COALESCE(u.username, '') AS creator_username, (u.id IS NULL) AS creator_deleted
FROM worker_registration_keys k
LEFT JOIN users u ON k.created_by = u.id AND u.deleted_at IS NULL
WHERE k.id >= sqlc.arg(id_lo)
  AND k.id < sqlc.arg(id_hi)
  AND k.id > sqlc.arg(id_gt)
  AND (CAST(sqlc.arg(include_expired) AS SIGNED) != 0 OR k.expires_at > sqlc.arg(now))
ORDER BY k.id ASC
LIMIT ?;
