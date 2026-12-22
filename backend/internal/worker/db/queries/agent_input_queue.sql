-- The queue snapshot reads live in inputqueue/store.go. They truncate text
-- previews in SQL and read attachment metadata without loading its content.

-- name: EnsureAgentInputQueueState :exec
INSERT INTO agent_input_queue_state (agent_id) VALUES (?)
ON CONFLICT(agent_id) DO NOTHING;

-- name: ReserveAgentMessageSeq :one
UPDATE agents
SET message_seq_hwm = message_seq_hwm + 1
WHERE id = ?
RETURNING message_seq_hwm;

-- name: HasQueuedAgentInput :one
SELECT EXISTS(
    SELECT 1 FROM agent_input_queue_items
    WHERE agent_id = ? AND state = ?
);

-- name: ListAllQueuedUsageLimitRetries :many
-- Literals match idx_agent_input_queue_one_auto_retry_kind (1 = QUEUED, 5 = AUTO_RETRY_USAGE_LIMIT).
SELECT
    q.id,
    q.agent_id,
    q.scheduled_at,
    q.text,
    a.title AS agent_title,
    a.agent_provider
FROM agent_input_queue_items q
JOIN agents a ON a.id = q.agent_id
WHERE q.state = 1
  AND q.kind = 5
  AND a.closed_at IS NULL
  AND a.workspace_archived = 0
ORDER BY q.scheduled_at ASC, q.agent_id ASC;
