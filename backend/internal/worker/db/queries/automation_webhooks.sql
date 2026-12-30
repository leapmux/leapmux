-- name: GetAutomationWebhookSecret :one
SELECT secret_bytes FROM automation_webhook_secrets WHERE automation_id = ? AND event_id = ?;

-- name: UpsertAutomationWebhookSecret :exec
INSERT INTO automation_webhook_secrets (automation_id, event_id, secret_bytes) VALUES (?, ?, ?)
ON CONFLICT (automation_id, event_id) DO UPDATE
SET secret_bytes = excluded.secret_bytes, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now');

-- name: DeleteAutomationWebhookSecret :exec
DELETE FROM automation_webhook_secrets WHERE automation_id = ? AND event_id = ?;

-- name: ListAutomationWebhookSecretEventIDs :many
SELECT event_id FROM automation_webhook_secrets WHERE automation_id = ? ORDER BY event_id;

-- name: InsertAutomationWebhookDelivery :exec
INSERT INTO automation_webhook_deliveries (id, automation_id, event_id, delivery_key, mode, status, detail, run_id, received_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListAutomationWebhookDeliveries :many
SELECT * FROM automation_webhook_deliveries WHERE automation_id = ?
ORDER BY received_at DESC, id DESC LIMIT ?;

-- name: LatestAutomationWebhookDelivery :one
SELECT received_at FROM automation_webhook_deliveries WHERE automation_id = ? AND event_id = ?
ORDER BY received_at DESC LIMIT 1;

-- name: CountAutomationWebhookDeliveriesByStatus :one
SELECT COUNT(*) FROM automation_webhook_deliveries WHERE automation_id = ? AND event_id = ? AND status = ?
  AND received_at >= sqlc.arg(since);

-- name: CountRejectedAutomationWebhookDeliveries :one
SELECT COUNT(*) FROM automation_webhook_deliveries WHERE automation_id = ? AND event_id = ?
  AND status IN (sqlc.arg(bad_signature), sqlc.arg(invalid_payload))
  AND received_at >= sqlc.arg(since);

-- name: HasAutomationWebhookDeliveryKey :one
-- Seek by delivery key. The time index can include every delivery in the event window.
SELECT EXISTS (
    SELECT 1 FROM automation_webhook_deliveries INDEXED BY idx_automation_webhook_deliveries_dedup
    WHERE automation_id = ? AND event_id = ? AND delivery_key = ? AND delivery_key <> ''
      AND received_at >= sqlc.arg(since) AND status = sqlc.arg(started)
) AS seen;

-- name: InsertAutomationMailboxReceipt :execrows
INSERT INTO automation_mailbox_receipts (mailbox_id, expires_at) VALUES (?, ?)
ON CONFLICT (mailbox_id) DO NOTHING;

-- name: DeleteExpiredAutomationMailboxReceipts :execrows
DELETE FROM automation_mailbox_receipts WHERE expires_at <= ?;
