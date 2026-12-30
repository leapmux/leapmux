-- name: InsertBrowserProfile :one
INSERT INTO browser_profiles (id, owner_user_id, name) VALUES (?, ?, ?)
RETURNING *;

-- name: GetBrowserProfile :one
SELECT * FROM browser_profiles WHERE owner_user_id = ? AND id = ?;

-- name: ListBrowserProfiles :many
SELECT sqlc.embed(p), CAST(COALESCE(r.tab_id, '') AS TEXT) AS active_tab_id
FROM browser_profiles p
LEFT JOIN browser_profile_reservations r ON r.profile_id = p.id
WHERE p.owner_user_id = ? AND p.deleting = FALSE
ORDER BY p.name, p.id;

-- name: RenameBrowserProfile :one
UPDATE browser_profiles
SET name = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE owner_user_id = ? AND id = ? AND deleting = FALSE
RETURNING *;

-- name: MarkBrowserProfileDeleting :execrows
UPDATE browser_profiles SET deleting = TRUE
WHERE owner_user_id = ? AND id = ?
  AND NOT EXISTS (SELECT 1 FROM browser_profile_reservations r WHERE r.profile_id = browser_profiles.id);

-- name: DeleteBrowserProfile :execrows
DELETE FROM browser_profiles WHERE owner_user_id = ? AND id = ? AND deleting = TRUE;

-- name: ListDeletingBrowserProfiles :many
SELECT * FROM browser_profiles WHERE deleting = TRUE ORDER BY id;

-- name: ReserveBrowserProfile :execrows
INSERT INTO browser_profile_reservations (profile_id, tab_id)
SELECT id, sqlc.arg(tab_id) FROM browser_profiles
WHERE owner_user_id = sqlc.arg(owner_user_id) AND id = sqlc.arg(profile_id) AND deleting = FALSE
ON CONFLICT DO NOTHING;

-- name: GetBrowserProfileReservation :one
SELECT r.* FROM browser_profile_reservations r
JOIN browser_profiles p ON p.id = r.profile_id
WHERE p.owner_user_id = ? AND r.profile_id = ?;

-- name: MarkBrowserProfileReleasing :execrows
UPDATE browser_profile_reservations SET releasing = TRUE
WHERE tab_id = ?
  AND profile_id IN (SELECT id FROM browser_profiles WHERE owner_user_id = ?);

-- name: ReleaseBrowserProfile :execrows
DELETE FROM browser_profile_reservations
WHERE releasing = TRUE AND tab_id = ? AND profile_id = ?
  AND profile_id IN (SELECT id FROM browser_profiles WHERE owner_user_id = ?);

-- name: ListReleasingBrowserProfiles :many
SELECT r.profile_id, r.tab_id, p.owner_user_id
FROM browser_profile_reservations r
JOIN browser_profiles p ON p.id = r.profile_id
WHERE r.releasing = TRUE
ORDER BY r.profile_id;

-- name: GetReleasingBrowserProfileForTab :one
SELECT r.profile_id FROM browser_profile_reservations r
JOIN browser_profiles p ON p.id = r.profile_id
WHERE p.owner_user_id = ? AND r.tab_id = ? AND r.releasing = TRUE;
