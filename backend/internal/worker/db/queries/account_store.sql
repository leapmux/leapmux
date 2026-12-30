-- The account store of the owner (see account_store.proto). Only the package accountstore
-- writes these rows, and one goroutine makes every write.

-- name: GetAccountStore :one
SELECT * FROM account_store WHERE owner_user_id = ?;

-- name: PutAccountStore :exec
INSERT INTO account_store (
  owner_user_id, change_position, history_hash, needs_copy, proposed_position, proposed_hash, hub_ms, workspace_position, memory_position
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner_user_id) DO UPDATE SET
  change_position = excluded.change_position,
  history_hash = excluded.history_hash,
  needs_copy = excluded.needs_copy,
  proposed_position = excluded.proposed_position,
  proposed_hash = excluded.proposed_hash,
  hub_ms = excluded.hub_ms,
  workspace_position = excluded.workspace_position,
  memory_position = excluded.memory_position;

-- name: ListAccountObjects :many
SELECT * FROM account_objects WHERE owner_user_id = ? ORDER BY object_id;

-- name: PutAccountObject :exec
INSERT INTO account_objects (owner_user_id, object_id, revision, deleted, change_id, changed_ms, object)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner_user_id, object_id) DO UPDATE SET
  revision = excluded.revision,
  deleted = excluded.deleted,
  change_id = excluded.change_id,
  changed_ms = excluded.changed_ms,
  object = excluded.object;

-- name: DeleteAccountObjectVersion :exec
DELETE FROM account_object_versions WHERE owner_user_id = ? AND object_id = ? AND change_id = ?;

-- name: DeleteAccountObjects :exec
DELETE FROM account_objects WHERE owner_user_id = ?;

-- name: ListAccountObjectVersionKeys :many
SELECT object_id, change_id, superseded_ms FROM account_object_versions WHERE owner_user_id = ?;

-- name: ListAccountObjectVersions :many
SELECT * FROM account_object_versions
WHERE owner_user_id = ? AND object_id = ?
ORDER BY superseded_ms DESC, changed_ms DESC, change_id DESC;

-- name: ListAccountObjectVersionsOfChange :many
SELECT * FROM account_object_versions
WHERE owner_user_id = ? AND change_id = ?
ORDER BY object_id;

-- name: ListAllAccountObjectVersions :many
SELECT * FROM account_object_versions WHERE owner_user_id = ? ORDER BY object_id, change_id;

-- name: PutAccountObjectVersion :exec
INSERT INTO account_object_versions (owner_user_id, object_id, change_id, revision, changed_ms, superseded_ms, object)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (owner_user_id, object_id, change_id) DO UPDATE SET
  revision = excluded.revision,
  changed_ms = excluded.changed_ms,
  superseded_ms = excluded.superseded_ms,
  object = excluded.object;

-- name: DeleteAccountObjectVersionsBefore :exec
DELETE FROM account_object_versions WHERE owner_user_id = ? AND superseded_ms < ?;

-- name: DeleteAccountObjectVersionsOf :exec
DELETE FROM account_object_versions WHERE owner_user_id = ? AND object_id = ?;

-- name: DeleteAccountObjectVersions :exec
DELETE FROM account_object_versions WHERE owner_user_id = ?;

-- name: ListAccountOutbox :many
SELECT * FROM account_outbox WHERE owner_user_id = ? ORDER BY sequence;

-- name: CountUnsentAccountChanges :one
-- The changes that the Hub did not confirm, of every owner. The command that removes a stopped
-- Worker asks this, and it does not know the owner.
SELECT COUNT(*) FROM account_outbox WHERE committed_ms IS NULL;

-- name: AppendAccountOutbox :one
INSERT INTO account_outbox (owner_user_id, change_id, change) VALUES (?, ?, ?) RETURNING sequence;

-- name: GetFirstAccountOutboxSequence :one
-- The sequence is unique for all owners, so this reads the rows of every one.
SELECT CAST(COALESCE(MIN(sequence), 1) AS INTEGER) FROM account_outbox;

-- name: InsertAccountOutboxAt :exec
INSERT INTO account_outbox (sequence, owner_user_id, change_id, change) VALUES (?, ?, ?, ?);

-- name: UpdateAccountOutbox :exec
UPDATE account_outbox SET change = ?, committed_ms = ? WHERE sequence = ?;

-- name: DeleteAccountOutbox :exec
DELETE FROM account_outbox WHERE sequence = ?;

-- name: GetRepositoryIdentity :one
SELECT repository_key FROM repository_identities
WHERE owner_user_id = sqlc.arg(owner_user_id) AND git_dir = sqlc.arg(git_dir);

-- name: ListRepositoryClones :many
SELECT git_dir, repository_key FROM repository_identities
WHERE owner_user_id = sqlc.arg(owner_user_id)
ORDER BY git_dir;

-- name: AddRepositoryIdentity :exec
INSERT INTO repository_identities (owner_user_id, git_dir, repository_key)
VALUES (sqlc.arg(owner_user_id), sqlc.arg(git_dir), sqlc.arg(repository_key))
ON CONFLICT (owner_user_id, git_dir) DO NOTHING;

-- name: DeleteRepositoryIdentity :exec
DELETE FROM repository_identities
WHERE owner_user_id = sqlc.arg(owner_user_id) AND git_dir = sqlc.arg(git_dir);

-- name: PutRepositoryIdentity :exec
INSERT INTO repository_identities (owner_user_id, git_dir, repository_key)
VALUES (sqlc.arg(owner_user_id), sqlc.arg(git_dir), sqlc.arg(repository_key))
ON CONFLICT (owner_user_id, git_dir) DO UPDATE SET repository_key = excluded.repository_key;
