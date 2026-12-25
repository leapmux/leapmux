-- name: PutAccountMetadataKey :exec
-- A stored key never changes, because the fingerprint covers the epoch and the key.
INSERT INTO account_metadata_keys (owner_user_id, epoch, key_fingerprint, key_material)
VALUES (?, ?, ?, ?)
ON CONFLICT (owner_user_id, epoch, key_fingerprint) DO NOTHING;

-- name: ListAccountMetadataKeys :many
SELECT epoch, key_fingerprint, key_material FROM account_metadata_keys
WHERE owner_user_id = ?
ORDER BY epoch, key_fingerprint;
