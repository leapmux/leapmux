-- name: CreateAgentFailover :exec
INSERT INTO agent_failovers (
    id, request_id, owner_user_id, worker_id, hub_authority_id,
    old_agent_id, new_agent_id, target_provider, state, request_payload
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetAgentFailoverByRequestID :one
SELECT * FROM agent_failovers
WHERE owner_user_id = ? AND worker_id = ? AND hub_authority_id = ? AND request_id = ?;

-- name: ListActiveAgentFailovers :many
-- Use the active range of idx_agent_failovers_open_source.
SELECT * FROM agent_failovers
WHERE owner_user_id = ? AND worker_id = ? AND hub_authority_id = ? AND state BETWEEN 1 AND 4
ORDER BY old_agent_id;

-- name: FindActiveAgentFailoverForAttempt :one
SELECT * FROM agent_failovers
WHERE owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id)
  AND hub_authority_id = sqlc.arg(hub_authority_id) AND state BETWEEN 1 AND 4
  AND (old_agent_id = sqlc.arg(agent_id) OR new_agent_id = sqlc.arg(agent_id));

-- name: UpdateAgentFailoverState :execrows
UPDATE agent_failovers
SET state = sqlc.arg(next_state), error_text = sqlc.arg(error_text),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id) AND state = sqlc.arg(previous_state);

-- name: SetAgentFailoverPublication :execrows
UPDATE agent_failovers
SET state = sqlc.arg(next_state), publication_request = sqlc.arg(publication_request),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id) AND state = sqlc.arg(previous_state);

-- name: FinishAgentFailover :execrows
UPDATE agent_failovers
SET state = sqlc.arg(completed_state), response_payload = sqlc.arg(response_payload),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id) AND state = sqlc.arg(previous_state);

-- name: RecordAgentFailoverTransfer :execrows
UPDATE agent_failovers
SET response_payload = sqlc.arg(response_payload),
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
WHERE id = sqlc.arg(id) AND state = sqlc.arg(expected_state) AND response_payload IS NULL;

-- name: IsFailoverSuccessorCreation :one
SELECT EXISTS (
    SELECT 1 FROM agent_failovers
    WHERE new_agent_id = sqlc.arg(new_agent_id)
      AND owner_user_id = sqlc.arg(owner_user_id) AND worker_id = sqlc.arg(worker_id)
);
