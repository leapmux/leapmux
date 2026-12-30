-- name: UpsertTabAttention :one
INSERT INTO tab_attention (
    tab_id,
    tab_type,
    attention_seq,
    ack_seq,
    attention_kind,
    exit_code,
    occurred_at,
    updated_at
) VALUES (
    sqlc.arg(tab_id),
    sqlc.arg(tab_type),
    1,
    0,
    sqlc.arg(attention_kind),
    sqlc.arg(exit_code),
    sqlc.arg(occurred_at),
    sqlc.arg(updated_at)
)
ON CONFLICT(tab_id) DO UPDATE SET
    tab_type = excluded.tab_type,
    attention_seq = tab_attention.attention_seq + 1,
    attention_kind = CASE
        WHEN tab_attention.attention_seq > tab_attention.ack_seq
            AND tab_attention.attention_kind IS NOT NULL
            AND tab_attention.attention_kind < excluded.attention_kind
        THEN tab_attention.attention_kind
        ELSE excluded.attention_kind
    END,
    exit_code = CASE
        WHEN tab_attention.attention_seq > tab_attention.ack_seq
            AND tab_attention.attention_kind IS NOT NULL
            AND tab_attention.attention_kind < excluded.attention_kind
        THEN tab_attention.exit_code
        ELSE excluded.exit_code
    END,
    occurred_at = CASE
        WHEN tab_attention.attention_seq > tab_attention.ack_seq
            AND tab_attention.attention_kind IS NOT NULL
            AND tab_attention.attention_kind < excluded.attention_kind
        THEN tab_attention.occurred_at
        ELSE excluded.occurred_at
    END,
    snoozed_until = NULL,
    snoozed_by_agent = FALSE,
    updated_at = excluded.updated_at
RETURNING tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at;

-- name: AckTabAttention :one
UPDATE tab_attention
SET ack_seq = MAX(ack_seq, MIN(CAST(sqlc.arg(through_seq) AS INTEGER), attention_seq)),
    snoozed_until = NULL,
    snoozed_by_agent = FALSE,
    updated_at = sqlc.arg(updated_at)
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type)
RETURNING tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at;

-- name: SnoozeTabAttention :one
-- No row changes when an event arrived that the user did not see.
UPDATE tab_attention
SET snoozed_until = sqlc.arg(snoozed_until),
    snoozed_by_agent = sqlc.arg(snoozed_by_agent),
    updated_at = sqlc.arg(updated_at)
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type)
  AND attention_seq > 0 AND attention_seq <= CAST(sqlc.arg(through_seq) AS INTEGER)
RETURNING tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at;

-- name: ListDueTabAttentionSnoozes :many
SELECT tab_id, tab_type
FROM tab_attention
WHERE snoozed_until IS NOT NULL AND snoozed_until <= sqlc.arg(now)
ORDER BY snoozed_until, tab_id;

-- name: ClearDueTabAttentionSnooze :one
-- The deadline is checked again, because the user can snooze the entry anew after the list was read.
UPDATE tab_attention
SET snoozed_until = NULL,
    snoozed_by_agent = FALSE,
    updated_at = sqlc.arg(updated_at)
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type)
  AND snoozed_until IS NOT NULL AND snoozed_until <= sqlc.arg(now)
RETURNING tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at;

-- name: NextTabAttentionSnoozeDeadline :one
SELECT snoozed_until
FROM tab_attention
WHERE snoozed_until IS NOT NULL
ORDER BY snoozed_until
LIMIT 1;

-- name: GetTabAttention :one
SELECT tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at
FROM tab_attention
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type);

-- name: ListUnackedTabAttention :many
SELECT tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at
FROM tab_attention
WHERE attention_seq > ack_seq
ORDER BY tab_type, tab_id;

-- name: ListTabAttentionByIDs :many
SELECT tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at
FROM tab_attention
WHERE tab_id IN (sqlc.slice('tab_ids'))
ORDER BY tab_type, tab_id;

-- name: DeleteTabAttention :exec
DELETE FROM tab_attention
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type);

-- name: DeleteTabAttentionReturning :one
DELETE FROM tab_attention
WHERE tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type)
RETURNING tab_id, tab_type, attention_seq, ack_seq, attention_kind, exit_code, occurred_at, snoozed_until, snoozed_by_agent, updated_at;

-- name: DeleteClosedTabAttention :execresult
DELETE FROM tab_attention
WHERE (tab_type = sqlc.arg(agent_tab_type)
        AND tab_id NOT IN (SELECT id FROM agents WHERE closed_at IS NULL))
   OR (tab_type = sqlc.arg(terminal_tab_type)
        AND tab_id NOT IN (SELECT id FROM terminals WHERE closed_at IS NULL));
