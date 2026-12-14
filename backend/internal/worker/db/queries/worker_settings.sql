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

-- name: DeleteWorkerDisplayName :exec
DELETE FROM worker_settings
WHERE singleton = 1;
