-- name: InsertRevocationEvent :exec
INSERT INTO revocation_events (
    id, kind, subject_id, user_id, user_auth_generation, policy_generation
) VALUES (
    sqlc.arg(id),
    sqlc.arg(kind),
    sqlc.arg(subject_id),
    sqlc.arg(user_id),
    sqlc.arg(user_auth_generation),
    sqlc.arg(policy_generation)
);

-- name: SessionRevokedEventExists :one
-- Was this session taken away by an administrator, rather than signed out?
-- The two paths delete the same row and leave the account's auth generation
-- alone, so this event row is the only durable fact that separates them.
-- Pending and published rows both count: the insert IS the fact.
--
-- Served by idx_revocation_events_session_revoked, which is PARTIAL on
-- kind = 2 (SESSION_REVOKED). An insert of any OTHER kind writes no index entry
-- at all -- which is every kind but the rarest -- so the write cost this was
-- once left unindexed to avoid is close to zero. Without it this is a full
-- scan of the retention window's events, and it runs while the caller holds
-- the user-auth row lock.
--
-- `kind = 2` is REVOCATION_EVENT_KIND_SESSION_REVOKED, spelled as a literal
-- rather than bound. SQLite matches a partial index SYNTACTICALLY: a bound `?`
-- never matches the index's own `WHERE kind = 2` term, so the probe would fall
-- back to scanning the whole retention window. TestRevocationEventKindNumbering
-- pins the number, and TestRetentionAndBootstrapScansAreSargable pins the plan.
SELECT EXISTS(
    SELECT 1 FROM revocation_events
    WHERE subject_id = ? AND kind = 2
);

-- name: LockRevocationEventSequence :one
UPDATE revocation_event_sequence
SET last_seq = last_seq
WHERE id = 1
RETURNING last_seq;

-- name: SetRevocationEventSequence :exec
UPDATE revocation_event_sequence
SET last_seq = ?
WHERE id = 1;

-- name: ListPublishedRevocationEventsAfter :many
SELECT
    seq, id, kind, subject_id, user_id,
    user_auth_generation, policy_generation, created_at, published_at
FROM revocation_events
WHERE seq > ?
ORDER BY seq ASC
LIMIT ?;

-- name: MaxPublishedRevocationEventSeq :one
SELECT last_seq FROM revocation_event_sequence WHERE id = 1;

-- name: HasPendingRevocationEvents :one
-- Cheap unpublished-events probe. The watcher reads this before opening a
-- publish write transaction so an idle Hub takes no writer lock. Served by
-- idx_revocation_events_pending (partial index on seq IS NULL).
SELECT EXISTS(SELECT 1 FROM revocation_events WHERE seq IS NULL);

-- name: InsertHubRuntimeLease :exec
INSERT INTO hub_runtime_lease (singleton_id, holder_id, cursor_seq, lease_expires_at)
VALUES (
    1,
    sqlc.arg(holder_id),
    sqlc.arg(cursor_seq),
    strftime('%Y-%m-%dT%H:%M:%fZ', 'now', printf('+%f seconds', CAST(sqlc.arg(lease_millis) AS REAL) / 1000.0))
);

-- name: RenewHubRuntimeLease :execresult
UPDATE hub_runtime_lease
SET cursor_seq = sqlc.arg(cursor_seq),
    lease_expires_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', printf('+%f seconds', CAST(sqlc.arg(lease_millis) AS REAL) / 1000.0))
WHERE singleton_id = 1
  AND holder_id = sqlc.arg(holder_id)
  -- Raw compare: lease_expires_at is written canonical on both write paths
  -- (Insert/Renew both SET strftime('%Y-%m-%dT%H:%M:%fZ', ...)), so the
  -- liveness guard is millisecond-exact against the same canonical layout.
  AND lease_expires_at > strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
  AND cursor_seq <= sqlc.arg(cursor_seq)
  AND sqlc.arg(cursor_seq) <= (SELECT last_seq FROM revocation_event_sequence WHERE id = 1)
  AND CAST(sqlc.arg(lease_millis) AS INTEGER) > 0;

-- name: DeleteHubRuntimeLease :execresult
DELETE FROM hub_runtime_lease WHERE singleton_id = 1 AND holder_id = sqlc.arg(holder_id);

-- name: DeleteExpiredHubRuntimeLease :execresult
DELETE FROM hub_runtime_lease WHERE singleton_id = 1 AND lease_expires_at <= strftime('%Y-%m-%dT%H:%M:%fZ', 'now');

-- name: DeleteCompactablePublishedRevocationEvents :execresult
-- Raw compare: published_at is written canonical on its only write path (the
-- publish UPDATE binds a Hub-clock SQLiteTime), and the Go side
-- binds a SQLiteTime cutoff (same canonical layout), so the lexicographic < is
-- byte-exact at full millisecond precision --
-- matching what postgres/mysql compact, with no strftime re-normalization per
-- row. Unlike a function wrap on the column, this is sargable: the partial
-- idx_revocation_events_published(published_at, seq) serves a SEARCH with an
-- upper limit (the `ev.seq <= ...` term implies seq IS NOT NULL, satisfying
-- the partial predicate).
DELETE FROM revocation_events
WHERE id IN (
    SELECT ev.id
    FROM revocation_events AS ev
    WHERE ev.published_at < sqlc.arg(cutoff)
      AND ev.seq <= COALESCE(
          (SELECT cursor_seq FROM hub_runtime_lease WHERE singleton_id = 1),
          (SELECT last_seq FROM revocation_event_sequence WHERE id = 1)
      )
    ORDER BY ev.seq ASC
    LIMIT 1000
);
