-- The rows of the account store. store/account_store.go has the rules, and it takes the
-- lock of the user before each write.

-- name: GetAccountStoreHead :one
SELECT * FROM account_store_heads WHERE user_id = sqlc.arg(user_id);

-- name: PutAccountStoreHead :exec
INSERT INTO account_store_heads (user_id, change_position, history_hash, dropped_position, dropped_hash)
VALUES (sqlc.arg(user_id), sqlc.arg(change_position), sqlc.arg(history_hash), sqlc.arg(dropped_position), sqlc.arg(dropped_hash))
ON DUPLICATE KEY UPDATE change_position = VALUES(change_position), history_hash = VALUES(history_hash), dropped_position = VALUES(dropped_position), dropped_hash = VALUES(dropped_hash);

-- name: DeleteAccountStoreHead :exec
DELETE FROM account_store_heads WHERE user_id = sqlc.arg(user_id);

-- name: ListAccountStoreRevisions :many
SELECT object_id, revision, deleted FROM account_store_revisions
WHERE user_id = sqlc.arg(user_id) AND object_id IN (sqlc.slice('object_ids'));

-- name: HasPresentAccountStoreObject :one
SELECT EXISTS (SELECT 1 FROM account_store_revisions r WHERE r.user_id = sqlc.arg(user_id) AND r.deleted = FALSE);

-- name: PutAccountStoreRevision :exec
INSERT INTO account_store_revisions (user_id, object_id, revision, deleted)
VALUES (sqlc.arg(user_id), sqlc.arg(object_id), sqlc.arg(revision), sqlc.arg(deleted))
ON DUPLICATE KEY UPDATE revision = VALUES(revision), deleted = VALUES(deleted);

-- name: DeleteAccountStoreRevisions :exec
DELETE FROM account_store_revisions WHERE user_id = sqlc.arg(user_id);

-- name: CreateAccountStoreChange :exec
INSERT INTO account_store_changes (user_id, change_position, change_id, history_hash, committed_ms, sealed)
VALUES (sqlc.arg(user_id), sqlc.arg(change_position), sqlc.arg(change_id), sqlc.arg(history_hash), sqlc.arg(committed_ms), sqlc.arg(sealed));

-- name: GetAccountStoreChangeByID :one
SELECT change_position, committed_ms FROM account_store_changes
WHERE user_id = sqlc.arg(user_id) AND change_id = sqlc.arg(change_id);

-- name: GetAccountStoreChangeHash :one
SELECT history_hash FROM account_store_changes
WHERE user_id = sqlc.arg(user_id) AND change_position = sqlc.arg(change_position);

-- name: ListAccountStoreChangeSizes :many
SELECT change_position, CAST(octet_length(sealed) AS SIGNED) AS size FROM account_store_changes
WHERE user_id = sqlc.arg(user_id) AND change_position > sqlc.arg(after_position)
ORDER BY change_position LIMIT ?;

-- name: SumAccountStoreChangeSizes :one
SELECT CAST(COALESCE(SUM(octet_length(sealed)), 0) AS SIGNED) AS size FROM account_store_changes WHERE user_id = sqlc.arg(user_id);

-- name: ListAccountStoreChanges :many
-- The key is absent when the writer sealed nothing for this Worker.
SELECT c.change_position, c.change_id, c.committed_ms, c.sealed, k.wrapped_key
FROM account_store_changes c
LEFT JOIN account_store_change_keys k
  ON k.user_id = c.user_id AND k.change_position = c.change_position AND k.worker_id = sqlc.arg(worker_id)
WHERE c.user_id = sqlc.arg(user_id) AND c.change_position > sqlc.arg(after_position) AND c.change_position <= sqlc.arg(last_position)
ORDER BY c.change_position;

-- name: FirstAccountStoreChangeSince :one
-- 0 means that every change is older.
SELECT CAST(COALESCE(MIN(change_position), 0) AS SIGNED) AS change_position FROM account_store_changes
WHERE user_id = sqlc.arg(user_id) AND committed_ms >= sqlc.arg(since_ms);

-- name: CountAccountStoreChangesWithoutKey :one
SELECT COUNT(*) FROM account_store_changes c
WHERE c.user_id = sqlc.arg(user_id) AND c.change_position > sqlc.arg(after_position)
  AND NOT EXISTS (
    SELECT 1 FROM account_store_change_keys k
    WHERE k.user_id = c.user_id AND k.change_position = c.change_position AND k.worker_id = sqlc.arg(worker_id)
  );

-- name: HasAccountStoreChangeOnlyFor :one
SELECT EXISTS (
  SELECT 1 FROM account_store_change_keys k
  WHERE k.user_id = sqlc.arg(user_id) AND k.worker_id = sqlc.arg(worker_id) AND k.change_position > sqlc.arg(after_position)
    AND NOT EXISTS (
      SELECT 1 FROM account_store_change_keys o
      WHERE o.user_id = k.user_id AND o.change_position = k.change_position AND o.worker_id = sqlc.arg(other_worker_id)
    )
);

-- name: CreateAccountStoreChangeKey :exec
INSERT INTO account_store_change_keys (user_id, change_position, worker_id, wrapped_key)
VALUES (sqlc.arg(user_id), sqlc.arg(change_position), sqlc.arg(worker_id), sqlc.arg(wrapped_key));

-- name: DeleteAccountStoreChangeKeysTo :exec
DELETE FROM account_store_change_keys WHERE user_id = sqlc.arg(user_id) AND change_position <= sqlc.arg(change_position);

-- name: DeleteAccountStoreChangesTo :exec
DELETE FROM account_store_changes WHERE user_id = sqlc.arg(user_id) AND change_position <= sqlc.arg(change_position);

-- name: DeleteAccountStoreChangeKeysOfWorker :exec
DELETE FROM account_store_change_keys WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id);

-- name: ListAccountStoreWorkers :many
SELECT * FROM account_store_workers WHERE user_id = sqlc.arg(user_id);

-- name: PutAccountStoreWorker :exec
INSERT INTO account_store_workers (worker_id, user_id, confirmed_position, stated_position, needs_copy, contact_ms)
VALUES (sqlc.arg(worker_id), sqlc.arg(user_id), sqlc.arg(confirmed_position), sqlc.arg(stated_position), sqlc.arg(needs_copy), sqlc.arg(contact_ms))
ON DUPLICATE KEY UPDATE user_id = VALUES(user_id), confirmed_position = VALUES(confirmed_position), stated_position = VALUES(stated_position), needs_copy = VALUES(needs_copy), contact_ms = VALUES(contact_ms);

-- name: DeleteAccountStoreWorker :exec
DELETE FROM account_store_workers WHERE worker_id = sqlc.arg(worker_id);

-- name: ListAccountStoreCopies :many
SELECT c.* FROM account_store_copies c
JOIN workers w ON w.id = c.for_worker_id
WHERE w.registered_by = sqlc.arg(user_id);

-- name: CreateAccountStoreCopy :exec
INSERT INTO account_store_copies (for_worker_id, source_worker_id, copy_id, change_position, history_hash, pages, complete, started_ms, wrapped_key)
VALUES (sqlc.arg(for_worker_id), sqlc.arg(source_worker_id), sqlc.arg(copy_id), sqlc.arg(change_position), sqlc.arg(history_hash), sqlc.arg(pages), FALSE, sqlc.arg(started_ms), sqlc.arg(wrapped_key));

-- name: CompleteAccountStoreCopy :exec
UPDATE account_store_copies SET complete = TRUE WHERE for_worker_id = sqlc.arg(for_worker_id);

-- name: DeleteAccountStoreCopyPages :exec
DELETE FROM account_store_copy_pages WHERE for_worker_id = sqlc.arg(for_worker_id);

-- name: DeleteAccountStoreCopy :exec
DELETE FROM account_store_copies WHERE for_worker_id = sqlc.arg(for_worker_id);

-- name: PutAccountStoreCopyPage :exec
INSERT INTO account_store_copy_pages (for_worker_id, page, sealed)
VALUES (sqlc.arg(for_worker_id), sqlc.arg(page), sqlc.arg(sealed))
ON DUPLICATE KEY UPDATE sealed = VALUES(sealed);

-- name: CountAccountStoreCopyPages :one
SELECT COUNT(*) FROM account_store_copy_pages WHERE for_worker_id = sqlc.arg(for_worker_id);

-- name: GetAccountStoreCopyPage :one
SELECT sealed FROM account_store_copy_pages WHERE for_worker_id = sqlc.arg(for_worker_id) AND page = sqlc.arg(page);

-- name: ListDeletedWorkspacesWithTitle :many
SELECT w.id FROM workspaces w
JOIN account_store_revisions r ON r.user_id = w.owner_user_id AND r.object_id = CONCAT('workspace/', w.id) AND r.deleted = FALSE
WHERE w.owner_user_id = sqlc.arg(user_id) AND r.user_id = sqlc.arg(user_id) AND w.deleted_at IS NOT NULL
ORDER BY w.id;

-- name: ListWorkspaceStates :many
-- Of any owner, because a title must not belong to a workspace of another user.
SELECT w.id, w.owner_user_id, w.deleted_at FROM workspaces w WHERE w.id IN (sqlc.slice('workspace_ids'));

-- name: ListAccountStoresToClean :many
-- The users with a change or a copy that is older than its limit. A change and a complete copy
-- stay while no machine that has everything confirmed them (see covered and expiredCopies in
-- store/account_store.go), so they must not take a place here.
SELECT c.user_id FROM account_store_changes c WHERE c.committed_ms < sqlc.arg(changes_before_ms)
AND EXISTS (
  SELECT 1 FROM account_store_workers m
  WHERE m.user_id = c.user_id AND m.needs_copy = FALSE AND m.confirmed_position >= c.change_position
  AND NOT EXISTS (
    SELECT 1 FROM account_store_changes n
    WHERE n.user_id = m.user_id AND n.change_position > m.confirmed_position AND NOT EXISTS (
      SELECT 1 FROM account_store_change_keys k
      WHERE k.user_id = n.user_id AND k.change_position = n.change_position AND k.worker_id = m.worker_id
    )
  )
)
UNION
SELECT w.registered_by FROM account_store_copies p JOIN workers w ON w.id = p.for_worker_id
WHERE (p.complete = FALSE AND p.started_ms < sqlc.arg(claims_before_ms))
OR (p.started_ms < sqlc.arg(copies_before_ms) AND (
  p.change_position < (SELECT h.dropped_position FROM account_store_heads h WHERE h.user_id = w.registered_by)
  OR EXISTS (
    SELECT 1 FROM account_store_workers m
    WHERE m.user_id = w.registered_by AND m.needs_copy = FALSE AND m.confirmed_position >= p.change_position
    AND NOT EXISTS (
      SELECT 1 FROM account_store_changes n
      WHERE n.user_id = m.user_id AND n.change_position > m.confirmed_position AND NOT EXISTS (
        SELECT 1 FROM account_store_change_keys k
        WHERE k.user_id = n.user_id AND k.change_position = n.change_position AND k.worker_id = m.worker_id
      )
    )
  )
))
LIMIT ?;
