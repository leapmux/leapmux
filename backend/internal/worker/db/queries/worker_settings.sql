-- name: GetWorkerSettings :one
SELECT display_name, icon, color
FROM worker_settings
WHERE singleton = 1;

-- name: GetWorkerDisplayName :one
SELECT display_name
FROM worker_settings
WHERE singleton = 1;

-- name: SetWorkerDisplayName :exec
INSERT INTO worker_settings (singleton, display_name, updated_at)
VALUES (1, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
ON CONFLICT(singleton) DO UPDATE SET
  display_name = excluded.display_name,
  updated_at = excluded.updated_at;

-- name: ClearWorkerDisplayName :exec
UPDATE worker_settings
SET display_name = '',
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE singleton = 1;

-- name: SetWorkerAppearance :exec
INSERT INTO worker_settings (singleton, icon, color, updated_at)
VALUES (1, ?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
ON CONFLICT(singleton) DO UPDATE SET
  icon = excluded.icon,
  color = excluded.color,
  updated_at = excluded.updated_at;

-- name: SetWorkerRegistrationSettings :exec
INSERT INTO worker_settings (singleton, display_name, icon, color, updated_at)
VALUES (1, ?, ?, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
ON CONFLICT(singleton) DO UPDATE SET
  display_name = excluded.display_name,
  icon = excluded.icon,
  color = excluded.color,
  updated_at = excluded.updated_at;
