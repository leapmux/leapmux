-- name: InsertSealedAutomationEvent :exec
INSERT INTO sealed_automation_events (id, owner_user_id, worker_id, automation_id, event_id, sealed_payload, created_at, expires_at)
VALUES (sqlc.arg(id), sqlc.arg(owner_user_id), sqlc.arg(worker_id), sqlc.arg(automation_id), sqlc.arg(event_id),
        sqlc.arg(sealed_payload), sqlc.arg(created_at), sqlc.arg(expires_at));

-- name: ClaimSealedAutomationEvents :many
SELECT * FROM sealed_automation_events
WHERE owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id)
  AND expires_at > sqlc.arg(now)
ORDER BY created_at, id
LIMIT sqlc.arg(batch_limit);

-- name: DeleteSealedAutomationMailbox :execrows
DELETE FROM sealed_automation_events
WHERE owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id);

-- name: AckSealedAutomationEvents :execrows
DELETE FROM sealed_automation_events
WHERE owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id)
  AND id IN (sqlc.slice('event_ids'));

-- name: SealedAutomationMailboxSize :one
SELECT COUNT(*) AS event_count, CAST(COALESCE(SUM(length(sealed_payload)), 0) AS INTEGER) AS payload_bytes
FROM sealed_automation_events
WHERE owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id);

-- name: DeleteExpiredSealedAutomationEvents :execrows
DELETE FROM sealed_automation_events
WHERE id IN (
    SELECT event.id FROM sealed_automation_events AS event
    WHERE event.expires_at <= sqlc.arg(now)
    ORDER BY event.expires_at, event.id
    LIMIT sqlc.arg(batch_limit)
);
