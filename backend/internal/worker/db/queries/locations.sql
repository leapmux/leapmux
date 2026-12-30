-- name: SidebarLocationKey :one
SELECT key_bytes FROM sidebar_location_key WHERE singleton = 1;

-- name: InsertCheckoutPin :exec
INSERT INTO checkout_pin_payloads (owner_user_id, pin_id, path, identity_json)
VALUES (?, ?, ?, ?);

-- name: ListCheckoutPins :many
SELECT * FROM checkout_pin_payloads
WHERE owner_user_id = ? AND pin_id IN (sqlc.slice('pin_ids'));

-- name: ListPinCandidates :many
SELECT pin_id FROM checkout_pin_payloads
WHERE owner_user_id = ? AND pin_id > sqlc.arg(after_id)
ORDER BY pin_id LIMIT sqlc.arg(page_size);

-- name: ListPinnedPaths :many
SELECT DISTINCT path FROM checkout_pin_payloads WHERE owner_user_id = ?;

-- name: DeleteCheckoutPin :exec
DELETE FROM checkout_pin_payloads WHERE owner_user_id = ? AND pin_id = ?;

-- name: DeleteCheckoutPins :exec
DELETE FROM checkout_pin_payloads
WHERE owner_user_id = ? AND pin_id IN (sqlc.slice('pin_ids'));

-- name: InsertScratchFolder :exec
INSERT INTO scratch_folders (owner_user_id, scratch_id, identity_json) VALUES (?, ?, ?);

-- name: DeleteScratchFolder :exec
DELETE FROM scratch_folders WHERE owner_user_id = ? AND scratch_id = ?;

-- name: GetScratchFolder :one
SELECT * FROM scratch_folders WHERE owner_user_id = ? AND scratch_id = ?;

-- name: ListScratchFolders :many
SELECT * FROM scratch_folders
WHERE owner_user_id = ? AND scratch_id > sqlc.arg(after_id)
ORDER BY scratch_id LIMIT sqlc.arg(page_size);
