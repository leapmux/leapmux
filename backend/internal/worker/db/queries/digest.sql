-- name: ListDigestLandmarks :many
-- The time-first index seeks directly to the cutoff. SQLite may prefer the
-- agent-first landmark index and scan it. The completion literal matches
-- MESSAGE_COMPLETION_ERROR and the time-first index predicate.
WITH RECURSIVE owned_agents(id, workspace_id) AS (
    SELECT a.id, a.workspace_id
    FROM agents AS a
    JOIN tab_creations AS c ON c.tab_id = a.id AND c.tab_type = sqlc.arg(agent_tab_type)
    WHERE c.user_id = sqlc.arg(owner_user_id) AND c.worker_id = sqlc.arg(worker_id)
    UNION
    SELECT a.id, COALESCE(NULLIF(a.workspace_id, ''), owned_agents.workspace_id)
    FROM owned_agents
    JOIN agents AS a ON a.parent_agent_id = owned_agents.id
)
SELECT m.agent_id, a.workspace_id, m.landmark_kind, m.completion,
    COUNT(*) AS landmark_count, CAST(MAX(m.created_at) AS TEXT) AS last_activity_at
FROM messages AS m INDEXED BY idx_messages_landmark_time
JOIN owned_agents AS a ON a.id = m.agent_id
WHERE m.created_at >= sqlc.arg(since)
  AND (m.landmark_kind IS NOT NULL OR m.completion = 3)
  AND (sqlc.arg(workspace_id) = '' OR a.workspace_id = sqlc.arg(workspace_id))
GROUP BY m.agent_id, a.workspace_id, m.landmark_kind, m.completion;

-- name: SumDigestUsage :one
WITH RECURSIVE owned_agents(id, workspace_id) AS (
    SELECT a.id, a.workspace_id
    FROM agents AS a
    JOIN tab_creations AS c ON c.tab_id = a.id AND c.tab_type = sqlc.arg(agent_tab_type)
    WHERE c.user_id = sqlc.arg(owner_user_id) AND c.worker_id = sqlc.arg(worker_id)
    UNION
    SELECT a.id, COALESCE(NULLIF(a.workspace_id, ''), owned_agents.workspace_id)
    FROM owned_agents
    JOIN agents AS a ON a.parent_agent_id = owned_agents.id
)
SELECT
    CAST(COALESCE(SUM(u.uncached_input_tokens + u.cache_read_tokens + u.cache_write_tokens), 0) AS INTEGER) AS input_tokens,
    CAST(COALESCE(SUM(u.non_reasoning_output_tokens + u.reasoning_tokens), 0) AS INTEGER) AS output_tokens,
    CAST(COALESCE(SUM(u.cost_usd_micros), 0) AS INTEGER) AS cost_usd_micros
FROM usage_events AS u
LEFT JOIN agents AS stored ON stored.id = u.agent_id
LEFT JOIN owned_agents AS a ON a.id = u.agent_id
WHERE u.occurred_at >= sqlc.arg(since)
  AND (a.id IS NOT NULL OR (stored.id IS NULL AND NOT EXISTS (
      SELECT 1 FROM tab_creations AS c
      WHERE c.tab_id = u.agent_id AND c.tab_type = sqlc.arg(agent_tab_type)
        AND (c.user_id <> sqlc.arg(owner_user_id) OR c.worker_id <> sqlc.arg(worker_id))
  )))
  AND (sqlc.arg(workspace_id) = '' OR a.workspace_id = sqlc.arg(workspace_id));

-- name: ListDigestAutomationRuns :many
-- The registration may change while rows from an earlier owner or Hub remain.
SELECT r.*, automation.spec
FROM automation_runs AS r
JOIN automations AS automation ON automation.id = r.automation_id
LEFT JOIN agents AS a ON a.id = r.agent_id
WHERE automation.owner_user_id = sqlc.arg(owner_user_id)
  AND automation.hub_url = sqlc.arg(hub_url)
  AND (r.ended_at >= sqlc.arg(since) OR r.started_at >= sqlc.arg(since))
  AND (sqlc.arg(workspace_id) = '' OR automation.workspace_id = sqlc.arg(workspace_id)
       OR a.workspace_id = sqlc.arg(workspace_id))
ORDER BY COALESCE(r.ended_at, r.started_at) DESC, r.id ASC;

-- name: ListDigestAgents :many
WITH RECURSIVE owned_agents(id, workspace_id) AS (
    SELECT a.id, a.workspace_id
    FROM agents AS a
    JOIN tab_creations AS c ON c.tab_id = a.id AND c.tab_type = sqlc.arg(agent_tab_type)
    WHERE c.user_id = sqlc.arg(owner_user_id) AND c.worker_id = sqlc.arg(worker_id)
    UNION
    SELECT a.id, COALESCE(NULLIF(a.workspace_id, ''), owned_agents.workspace_id)
    FROM owned_agents
    JOIN agents AS a ON a.parent_agent_id = owned_agents.id
)
SELECT sqlc.embed(a), CAST(o.workspace_id AS TEXT) AS effective_workspace
FROM owned_agents AS o JOIN agents AS a ON a.id = o.id
WHERE (sqlc.arg(workspace_id) = '' OR o.workspace_id = sqlc.arg(workspace_id))
ORDER BY a.id;
