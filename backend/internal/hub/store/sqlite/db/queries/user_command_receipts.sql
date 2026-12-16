-- name: GetCommandReceipt :one
SELECT user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at
FROM user_command_receipts
WHERE user_id = sqlc.arg(user_id)
  AND idempotency_key = sqlc.arg(idempotency_key);

-- name: ListCommandReceiptsByKeys :many
SELECT user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at
FROM user_command_receipts
WHERE user_id = sqlc.arg(user_id)
  AND idempotency_key IN (sqlc.slice('idempotency_keys'));

-- name: InsertCommandReceipt :exec
INSERT INTO user_command_receipts (
    user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at
) VALUES (
    sqlc.arg(user_id),
    sqlc.arg(idempotency_key),
    sqlc.arg(principal_id),
    sqlc.arg(request_hash),
    sqlc.arg(response_payload),
    sqlc.arg(expires_at)
);

-- name: DeleteExpiredCommandReceipts :execresult
DELETE FROM user_command_receipts
WHERE rowid IN (
    SELECT r.rowid
    FROM user_command_receipts r
    WHERE r.expires_at < sqlc.arg(before)
    LIMIT 1000
);
