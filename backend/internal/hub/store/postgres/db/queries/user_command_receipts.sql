-- name: GetCommandReceipt :one
SELECT user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at
FROM user_command_receipts
WHERE user_id = sqlc.arg(user_id)
  AND idempotency_key = sqlc.arg(idempotency_key);

-- name: ListCommandReceiptsByKeys :many
SELECT user_id, idempotency_key, principal_id, request_hash, response_payload, expires_at
FROM user_command_receipts
WHERE user_id = sqlc.arg(user_id)
  AND idempotency_key = ANY(sqlc.arg(idempotency_keys)::TEXT[]);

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
-- NOTE: Use CTE form (not LIMIT in subquery) for CockroachDB compatibility.
WITH to_delete AS (
    SELECT r.user_id, r.idempotency_key
    FROM user_command_receipts r
    WHERE r.expires_at < sqlc.arg(before)
    LIMIT 1000
)
DELETE FROM user_command_receipts t
USING to_delete d
WHERE t.user_id = d.user_id
  AND t.idempotency_key = d.idempotency_key
  AND t.expires_at < sqlc.arg(before);
