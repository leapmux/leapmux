-- Computer Use singleton policy and redacted audit log queries.
-- Each policy writer updates only the columns it owns so concurrent or
-- cross-surface updates never overwrite sibling columns.

-- name: GetComputerPolicy :one
SELECT * FROM computer_policy WHERE id = 1;

-- A declined offer does not change an existing policy.
-- name: DeclineComputerUse :exec
INSERT INTO computer_policy (id, updated_at) VALUES (1, sqlc.arg(updated_at))
ON CONFLICT(id) DO NOTHING;

-- Local enable/disable writes both local_opt_in_ceiling and policy_mode so a
-- fresh Worker activates immediately on enable and drops to OFF on disable,
-- leaving panic hotkey, OpenH264, and wayland_restore_token intact.
-- name: UpsertComputerLocalOptIn :one
INSERT INTO computer_policy (
    id, local_opt_in_ceiling, policy_mode, updated_at
)
VALUES (
    1, sqlc.arg(local_opt_in_ceiling), sqlc.arg(policy_mode), sqlc.arg(updated_at)
)
ON CONFLICT(id) DO UPDATE SET
    local_opt_in_ceiling = excluded.local_opt_in_ceiling,
    policy_mode = excluded.policy_mode,
    updated_at = excluded.updated_at
RETURNING *;

-- Local CLI update of allow_openh264_download only, preserving all sibling
-- policy columns and wayland_restore_token.
-- name: UpsertComputerAllowOpenH264Download :one
INSERT INTO computer_policy (
    id, allow_openh264_download, updated_at
)
VALUES (
    1, sqlc.arg(allow_openh264_download), sqlc.arg(updated_at)
)
ON CONFLICT(id) DO UPDATE SET
    allow_openh264_download = excluded.allow_openh264_download,
    updated_at = excluded.updated_at
RETURNING *;

-- Remote SetComputerPolicy writes only policy_mode, panic_hotkey, and
-- allow_openh264_download, preserving local_opt_in_ceiling and
-- wayland_restore_token.
-- name: UpsertComputerRemotePolicy :exec
INSERT INTO computer_policy (
    id, policy_mode, panic_hotkey, allow_openh264_download, updated_at
)
VALUES (
    1, sqlc.arg(policy_mode), sqlc.arg(panic_hotkey), sqlc.arg(allow_openh264_download), sqlc.arg(updated_at)
)
ON CONFLICT(id) DO UPDATE SET
    policy_mode = excluded.policy_mode,
    panic_hotkey = excluded.panic_hotkey,
    allow_openh264_download = excluded.allow_openh264_download,
    updated_at = excluded.updated_at;

-- PersistWaylandRestoreToken writes only wayland_restore_token, preserving all
-- policy columns.
-- name: UpsertComputerWaylandRestoreToken :exec
INSERT INTO computer_policy (
    id, wayland_restore_token, updated_at
)
VALUES (
    1, sqlc.arg(wayland_restore_token), sqlc.arg(updated_at)
)
ON CONFLICT(id) DO UPDATE SET
    wayland_restore_token = excluded.wayland_restore_token,
    updated_at = excluded.updated_at;

-- name: InsertComputerAuditLog :one
INSERT INTO computer_audit_log (
    occurred_unix_ms, tab_id, actor_kind, actor_id, event_kind, surface_app, detail, session_generation
)
VALUES (
    sqlc.arg(occurred_unix_ms), sqlc.arg(tab_id), sqlc.arg(actor_kind), sqlc.arg(actor_id),
    sqlc.arg(event_kind), sqlc.arg(surface_app), sqlc.arg(detail), sqlc.arg(session_generation)
)
RETURNING seq;

-- A NULL tab lists every entry. Another value lists the entries of that tab, and those
-- that concern no tab.
-- name: ListComputerAuditLog :many
SELECT * FROM computer_audit_log
WHERE (CAST(sqlc.arg(before_seq) AS INTEGER) = 0 OR seq < sqlc.arg(before_seq))
  AND (CAST(sqlc.narg(tab_id) AS TEXT) IS NULL OR tab_id IN ('', CAST(sqlc.narg(tab_id) AS TEXT)))
ORDER BY seq DESC
LIMIT sqlc.arg(page_size);

-- name: DeleteComputerAuditLogBefore :execresult
DELETE FROM computer_audit_log WHERE occurred_unix_ms < sqlc.arg(cutoff_unix_ms);
