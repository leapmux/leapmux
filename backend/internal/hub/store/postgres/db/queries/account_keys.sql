-- name: GetAccountKeyHead :one
SELECT * FROM account_key_heads WHERE user_id = $1;

-- name: CreateAccountKeyHead :exec
INSERT INTO account_key_heads (user_id, current_epoch, key_fingerprint, first_epoch)
VALUES ($1, $2, $3, $4);

-- name: AdvanceAccountKeyHead :execresult
UPDATE account_key_heads SET
  current_epoch = sqlc.arg(current_epoch),
  key_fingerprint = sqlc.arg(key_fingerprint),
  first_epoch = sqlc.arg(first_epoch),
  rotation_required = FALSE
WHERE user_id = sqlc.arg(user_id)
  AND current_epoch = sqlc.arg(expected_epoch)
  AND key_fingerprint = sqlc.arg(expected_key_fingerprint);

-- name: RequireAccountKeyRotationForWorker :exec
-- A removed Worker can hold the current key, so the next key must differ from it.
UPDATE account_key_heads SET rotation_required = TRUE
WHERE user_id = (SELECT w.registered_by FROM workers w WHERE w.id = sqlc.arg(worker_id));

-- name: PutWorkerSealedAccountKey :exec
INSERT INTO worker_sealed_account_keys (user_id, worker_id, epoch, sealed_keyring)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, worker_id, epoch) DO UPDATE SET sealed_keyring = excluded.sealed_keyring;

-- name: DeleteWorkerSealedAccountKeysFromEpoch :exec
DELETE FROM worker_sealed_account_keys
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id) AND epoch >= sqlc.arg(first_epoch);

-- name: DeleteWorkerSealedAccountKeys :exec
-- Only the registrant of a Worker has envelopes for it.
DELETE FROM worker_sealed_account_keys
WHERE worker_id = sqlc.arg(worker_id)
  AND user_id = (SELECT w.registered_by FROM workers w WHERE w.id = sqlc.arg(worker_id));

-- name: ListWorkerSealedAccountKeys :many
SELECT * FROM worker_sealed_account_keys
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
ORDER BY epoch;

-- name: ListWorkerIDsWithoutAccountKey :many
SELECT w.id FROM workers w
WHERE w.registered_by = sqlc.arg(user_id)
  AND w.deleted_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM worker_sealed_account_keys k
    WHERE k.user_id = w.registered_by AND k.worker_id = w.id AND k.epoch = sqlc.arg(epoch)
  )
ORDER BY w.id;
