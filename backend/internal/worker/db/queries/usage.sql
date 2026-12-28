-- name: GetUsageRetentionDays :one
SELECT retention_days FROM usage_settings WHERE singleton = 1;

-- name: SetUsageRetentionDays :exec
INSERT INTO usage_settings (singleton, retention_days, updated_at)
VALUES (1, sqlc.arg(retention_days), sqlc.arg(updated_at))
ON CONFLICT (singleton) DO UPDATE
SET retention_days = excluded.retention_days,
    updated_at = excluded.updated_at;

-- name: UpsertUsageAccount :one
INSERT INTO usage_accounts (
    id, agent_provider, identity_key, display_label, email_redacted,
    plan_tier, auth_mode, org_name, updated_at
)
VALUES (
    sqlc.arg(id), sqlc.arg(agent_provider), sqlc.arg(identity_key),
    sqlc.arg(display_label), sqlc.arg(email_redacted),
    sqlc.arg(plan_tier), sqlc.arg(auth_mode), sqlc.arg(org_name), sqlc.arg(updated_at)
)
ON CONFLICT (agent_provider, identity_key) DO UPDATE
SET display_label = CASE WHEN excluded.display_label <> '' THEN excluded.display_label ELSE usage_accounts.display_label END,
    email_redacted = CASE WHEN excluded.email_redacted <> '' THEN excluded.email_redacted ELSE usage_accounts.email_redacted END,
    plan_tier = CASE WHEN excluded.plan_tier <> '' THEN excluded.plan_tier ELSE usage_accounts.plan_tier END,
    auth_mode = CASE WHEN excluded.auth_mode <> '' THEN excluded.auth_mode ELSE usage_accounts.auth_mode END,
    org_name = CASE WHEN excluded.org_name <> '' THEN excluded.org_name ELSE usage_accounts.org_name END,
    updated_at = excluded.updated_at
RETURNING *;

-- name: GetUsageAccountByIdentity :one
SELECT * FROM usage_accounts
WHERE agent_provider = sqlc.arg(agent_provider) AND identity_key = sqlc.arg(identity_key);

-- name: ListUsageAccounts :many
SELECT * FROM usage_accounts
ORDER BY agent_provider ASC, display_label ASC, identity_key ASC;

-- name: InsertUsageEvent :execrows
INSERT INTO usage_events (
    id, agent_provider, dedup_key, source_origin, agent_id, agent_session_id,
    parent_session_id, subagent_role, account_id, model_id, serving_model_id,
    working_dir, workspace_hint, occurred_at,
    uncached_input_tokens, cache_read_tokens, cache_write_tokens,
    non_reasoning_output_tokens, reasoning_tokens,
    cost_usd_micros, cost_source, credits_amount_micros, credits_unit,
    latency_ms, ttft_ms, is_overage
)
VALUES (
    sqlc.arg(id), sqlc.arg(agent_provider), sqlc.arg(dedup_key), sqlc.arg(source_origin),
    sqlc.arg(agent_id), sqlc.arg(agent_session_id),
    sqlc.arg(parent_session_id), sqlc.arg(subagent_role), sqlc.arg(account_id),
    sqlc.arg(model_id), sqlc.arg(serving_model_id),
    sqlc.arg(working_dir), sqlc.arg(workspace_hint), sqlc.arg(occurred_at),
    sqlc.arg(uncached_input_tokens), sqlc.arg(cache_read_tokens), sqlc.arg(cache_write_tokens),
    sqlc.arg(non_reasoning_output_tokens), sqlc.arg(reasoning_tokens),
    sqlc.arg(cost_usd_micros), sqlc.arg(cost_source),
    sqlc.arg(credits_amount_micros), sqlc.arg(credits_unit),
    sqlc.arg(latency_ms), sqlc.arg(ttft_ms), sqlc.arg(is_overage)
)
ON CONFLICT (agent_provider, dedup_key) DO NOTHING;

-- name: GetUsageEventByDedupKey :one
SELECT
    id, agent_provider, dedup_key, source_origin, agent_id, agent_session_id,
    parent_session_id, subagent_role, account_id, model_id, serving_model_id,
    working_dir, workspace_hint, occurred_at,
    uncached_input_tokens, cache_read_tokens, cache_write_tokens,
    non_reasoning_output_tokens, reasoning_tokens,
    cost_usd_micros, cost_source, credits_amount_micros, credits_unit, is_overage
FROM usage_events
WHERE agent_provider = sqlc.arg(agent_provider)
  AND dedup_key = sqlc.arg(dedup_key);

-- name: UpdateUsageEventMetrics :exec
UPDATE usage_events
SET uncached_input_tokens = sqlc.arg(uncached_input_tokens),
    cache_read_tokens = sqlc.arg(cache_read_tokens),
    cache_write_tokens = sqlc.arg(cache_write_tokens),
    non_reasoning_output_tokens = sqlc.arg(non_reasoning_output_tokens),
    reasoning_tokens = sqlc.arg(reasoning_tokens),
    cost_usd_micros = sqlc.arg(cost_usd_micros),
    credits_amount_micros = sqlc.arg(credits_amount_micros),
    credits_unit = sqlc.arg(credits_unit),
    is_overage = sqlc.arg(is_overage)
WHERE agent_provider = sqlc.arg(agent_provider)
  AND dedup_key = sqlc.arg(dedup_key);

-- name: ResolveUsageEventModel :one
UPDATE usage_events SET model_id = sqlc.arg(model_id)
WHERE agent_provider = sqlc.arg(agent_provider) AND dedup_key = sqlc.arg(dedup_key)
  AND source_origin = sqlc.arg(source_origin) AND serving_model_id = sqlc.arg(serving_model_id)
  AND (model_id = serving_model_id OR model_id = '') AND model_id <> sqlc.arg(model_id)
RETURNING occurred_at;

-- name: DeleteUsageRollupsForHour :exec
DELETE FROM usage_hourly_rollups
WHERE agent_provider = sqlc.arg(agent_provider) AND utc_hour_bucket = sqlc.arg(utc_hour_bucket)
  AND source_origin = sqlc.arg(source_origin);

-- name: ListUsageEventsForHour :many
SELECT * FROM usage_events
WHERE agent_provider = sqlc.arg(agent_provider) AND source_origin = sqlc.arg(source_origin)
  AND occurred_at >= sqlc.arg(start_at) AND occurred_at < sqlc.arg(end_at)
ORDER BY occurred_at, id;

-- name: UpsertUsageHourlyRollup :exec
INSERT INTO usage_hourly_rollups (
    utc_hour_bucket, agent_provider, account_id, model_id, serving_model_id,
    working_dir, workspace_hint, source_origin, cost_source,
    uncached_input_tokens, cache_read_tokens, cache_write_tokens,
    non_reasoning_output_tokens, reasoning_tokens,
    cost_usd_micros, turn_count, subagent_tokens, overage_tokens, zero_cache_turns,
    credits_amount_micros, credits_unit
)
VALUES (
    sqlc.arg(utc_hour_bucket), sqlc.arg(agent_provider), sqlc.arg(account_id),
    sqlc.arg(model_id), sqlc.arg(serving_model_id),
    sqlc.arg(working_dir), sqlc.arg(workspace_hint),
    sqlc.arg(source_origin), sqlc.arg(cost_source),
    sqlc.arg(uncached_input_tokens), sqlc.arg(cache_read_tokens), sqlc.arg(cache_write_tokens),
    sqlc.arg(non_reasoning_output_tokens), sqlc.arg(reasoning_tokens),
    sqlc.arg(cost_usd_micros), sqlc.arg(turn_count),
    sqlc.arg(subagent_tokens), sqlc.arg(overage_tokens), sqlc.arg(zero_cache_turns),
    sqlc.arg(credits_amount_micros), sqlc.arg(credits_unit)
)
ON CONFLICT (utc_hour_bucket, agent_provider, account_id, model_id, serving_model_id, working_dir, source_origin, cost_source)
DO UPDATE SET
    workspace_hint = CASE WHEN excluded.workspace_hint <> '' THEN excluded.workspace_hint ELSE usage_hourly_rollups.workspace_hint END,
    uncached_input_tokens = usage_hourly_rollups.uncached_input_tokens + excluded.uncached_input_tokens,
    cache_read_tokens = usage_hourly_rollups.cache_read_tokens + excluded.cache_read_tokens,
    cache_write_tokens = usage_hourly_rollups.cache_write_tokens + excluded.cache_write_tokens,
    non_reasoning_output_tokens = usage_hourly_rollups.non_reasoning_output_tokens + excluded.non_reasoning_output_tokens,
    reasoning_tokens = usage_hourly_rollups.reasoning_tokens + excluded.reasoning_tokens,
    cost_usd_micros = usage_hourly_rollups.cost_usd_micros + excluded.cost_usd_micros,
    turn_count = usage_hourly_rollups.turn_count + excluded.turn_count,
    subagent_tokens = usage_hourly_rollups.subagent_tokens + excluded.subagent_tokens,
    overage_tokens = usage_hourly_rollups.overage_tokens + excluded.overage_tokens,
    zero_cache_turns = usage_hourly_rollups.zero_cache_turns + excluded.zero_cache_turns,
    credits_amount_micros = usage_hourly_rollups.credits_amount_micros + excluded.credits_amount_micros,
    credits_unit = CASE WHEN excluded.credits_unit <> '' THEN excluded.credits_unit ELSE usage_hourly_rollups.credits_unit END;

-- name: ListUsageHourlyRollups :many
SELECT * FROM usage_hourly_rollups
WHERE utc_hour_bucket >= sqlc.arg(start_hour)
  AND utc_hour_bucket <= sqlc.arg(end_hour)
  AND (
      CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
      OR agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR account_id IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR source_origin = sqlc.arg(source_origin)
  )
ORDER BY utc_hour_bucket ASC, agent_provider ASC, model_id ASC;

-- name: CountDistinctUsageSessions :one
SELECT
    CAST(COUNT(DISTINCT CASE
        WHEN parent_session_id <> '' THEN CAST(agent_provider AS TEXT) || ':' || parent_session_id
        WHEN agent_session_id <> '' THEN CAST(agent_provider AS TEXT) || ':' || agent_session_id
        ELSE 'evt:' || id
    END) AS INTEGER) AS distinct_sessions,
    CAST(COUNT(DISTINCT CASE
        WHEN parent_session_id <> '' THEN
            CASE
                WHEN agent_session_id <> '' THEN CAST(agent_provider AS TEXT) || ':' || agent_session_id
                ELSE 'sub:' || id
            END
        ELSE NULL
    END) AS INTEGER) AS distinct_subagent_runs
FROM usage_events
WHERE occurred_at >= sqlc.arg(start_at)
  AND occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
      OR agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR source_origin = sqlc.arg(source_origin)
  );

-- name: ListDistinctUsageSessionKeys :many
SELECT DISTINCT agent_provider, agent_session_id
FROM usage_events
WHERE agent_session_id <> ''
  AND occurred_at >= sqlc.arg(start_at)
  AND occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
      OR agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
ORDER BY agent_provider ASC, agent_session_id ASC;

-- name: ListUsageEventsForWindow :many
SELECT
    agent_provider, dedup_key, source_origin, agent_session_id,
    parent_session_id, account_id, model_id, serving_model_id,
    working_dir, workspace_hint, occurred_at,
    uncached_input_tokens, cache_read_tokens, cache_write_tokens,
    non_reasoning_output_tokens, reasoning_tokens,
    cost_usd_micros, cost_source, credits_amount_micros, credits_unit, is_overage
FROM usage_events
WHERE occurred_at >= sqlc.arg(start_at)
  AND occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
      OR agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR source_origin = sqlc.arg(source_origin)
  )
ORDER BY occurred_at ASC, id ASC;

-- name: ListUsageSessionsPage :many
SELECT
    e.agent_provider,
    CAST(CASE WHEN e.parent_session_id <> '' THEN e.parent_session_id ELSE e.agent_session_id END AS TEXT) AS agent_session_id,
    CAST(COALESCE(MAX(CASE WHEN e.parent_session_id = '' AND e.agent_id <> '' THEN e.agent_id END), '') AS TEXT) AS agent_id,
    CAST(MIN(e.source_origin) AS INTEGER) AS source_origin,
    CAST(COALESCE(MAX(a.title), '') AS TEXT) AS live_title,
    CAST(COALESCE(MAX(CASE WHEN a.id IS NOT NULL AND a.closed_at IS NULL THEN 1 ELSE 0 END), 0) AS INTEGER) AS is_live_tab,
    CAST(COALESCE(MAX(CASE WHEN e.account_id IS NOT NULL AND e.account_id <> '' THEN e.account_id END), '') AS TEXT) AS account_id,
    CAST(COALESCE(MAX(CASE WHEN e.working_dir <> '' THEN e.working_dir END), '') AS TEXT) AS working_dir,
    CAST(COALESCE(MAX(CASE WHEN e.workspace_hint <> '' THEN e.workspace_hint END), '') AS TEXT) AS workspace_hint,
    CAST(SUM(CASE WHEN e.parent_session_id = '' THEN 1 ELSE 0 END) AS INTEGER) AS turn_count,
    CAST(MIN(e.occurred_at) AS TEXT) AS first_occurred_at,
    CAST(MAX(e.occurred_at) AS TEXT) AS last_occurred_at
FROM usage_events AS e
LEFT JOIN agents AS a ON a.id = e.agent_id AND a.parent_agent_id IS NULL
WHERE (e.parent_session_id <> '' OR e.agent_session_id <> '')
  AND e.occurred_at >= sqlc.arg(start_at)
  AND e.occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
      OR e.agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(e.agent_provider AS TEXT) || ':' || e.model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(e.account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(e.workspace_hint, ''), e.working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND e.workspace_hint = '' AND e.working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR e.source_origin = sqlc.arg(source_origin)
  )
  AND (
      CAST(sqlc.arg(query_lower) AS TEXT) = ''
      OR instr(LOWER(e.agent_session_id), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
      OR instr(LOWER(e.parent_session_id), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
      OR instr(LOWER(e.model_id), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
      OR instr(LOWER(e.working_dir), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
      OR instr(LOWER(e.workspace_hint), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
      OR instr(LOWER(COALESCE(a.title, '')), CAST(sqlc.arg(query_lower) AS TEXT)) > 0
  )
GROUP BY e.agent_provider, CASE WHEN e.parent_session_id <> '' THEN e.parent_session_id ELSE e.agent_session_id END
HAVING
    CAST(sqlc.arg(has_cursor) AS INTEGER) = 0
    OR MAX(e.occurred_at) < sqlc.arg(cursor_last_occurred_at)
    OR (MAX(e.occurred_at) = sqlc.arg(cursor_last_occurred_at) AND e.agent_provider > sqlc.arg(cursor_provider))
    OR (MAX(e.occurred_at) = sqlc.arg(cursor_last_occurred_at) AND e.agent_provider = sqlc.arg(cursor_provider) AND (CASE WHEN e.parent_session_id <> '' THEN e.parent_session_id ELSE e.agent_session_id END) < CAST(sqlc.arg(cursor_session_id) AS TEXT))
ORDER BY MAX(e.occurred_at) DESC, e.agent_provider ASC, (CASE WHEN e.parent_session_id <> '' THEN e.parent_session_id ELSE e.agent_session_id END) DESC
LIMIT sqlc.arg(page_size);

-- name: ListUsageSessionSubagentCounts :many
SELECT
    agent_provider,
    parent_session_id,
    CAST(COUNT(DISTINCT CASE WHEN agent_session_id <> '' THEN agent_session_id ELSE id END) AS INTEGER) AS subagent_count
FROM usage_events
WHERE parent_session_id <> ''
  AND (CAST(agent_provider AS TEXT) || ':' || parent_session_id) IN (
      SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(session_keys_json) AS TEXT)) AS je
  )
  AND occurred_at >= sqlc.arg(start_at)
  AND occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR source_origin = sqlc.arg(source_origin)
  )
GROUP BY agent_provider, parent_session_id;

-- name: ListUsageSessionsModelBuckets :many
SELECT
    agent_provider,
    CAST(CASE WHEN parent_session_id <> '' THEN parent_session_id ELSE agent_session_id END AS TEXT) AS agent_session_id,
    model_id,
    serving_model_id,
    cost_source,
    CAST(substr(occurred_at, 1, 10) AS TEXT) AS utc_day,
    CAST(SUM(uncached_input_tokens) AS INTEGER) AS uncached_input_tokens,
    CAST(SUM(cache_read_tokens) AS INTEGER) AS cache_read_tokens,
    CAST(SUM(cache_write_tokens) AS INTEGER) AS cache_write_tokens,
    CAST(SUM(non_reasoning_output_tokens) AS INTEGER) AS non_reasoning_output_tokens,
    CAST(SUM(reasoning_tokens) AS INTEGER) AS reasoning_tokens,
    CAST(SUM(cost_usd_micros) AS INTEGER) AS cost_usd_micros,
    CAST(SUM(credits_amount_micros) AS INTEGER) AS credits_amount_micros,
    CAST(COALESCE(MAX(CASE WHEN credits_unit <> '' THEN credits_unit END), '') AS TEXT) AS credits_unit,
    CAST(SUM(CASE WHEN is_overage = 1 THEN uncached_input_tokens + cache_read_tokens + cache_write_tokens + non_reasoning_output_tokens + reasoning_tokens ELSE 0 END) AS INTEGER) AS overage_tokens
FROM usage_events
WHERE (parent_session_id <> '' OR agent_session_id <> '')
  AND (CAST(agent_provider AS TEXT) || ':' || CASE WHEN parent_session_id <> '' THEN parent_session_id ELSE agent_session_id END) IN (
      SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(session_keys_json) AS TEXT)) AS je
  )
  AND occurred_at >= sqlc.arg(start_at)
  AND occurred_at <= sqlc.arg(end_at)
  AND (
      CAST(sqlc.arg(filter_models) AS INTEGER) = 0
      OR (CAST(agent_provider AS TEXT) || ':' || model_id) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(models_json) AS TEXT)) AS je)
  )
  AND (
      CAST(sqlc.arg(filter_accounts) AS INTEGER) = 0
      OR COALESCE(account_id, '') IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(accounts_json) AS TEXT)) AS je)
  )
  AND (
      (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 0 AND CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 0)
      OR (CAST(sqlc.arg(filter_workspaces) AS INTEGER) = 1 AND COALESCE(NULLIF(workspace_hint, ''), working_dir) IN (SELECT CAST(je.value AS TEXT) FROM json_each(CAST(sqlc.arg(workspaces_json) AS TEXT)) AS je))
      OR (CAST(sqlc.arg(include_unassigned_workspace) AS INTEGER) = 1 AND workspace_hint = '' AND working_dir = '')
  )
  AND (
      CAST(sqlc.arg(filter_source_origin) AS INTEGER) = 0
      OR source_origin = sqlc.arg(source_origin)
  )
GROUP BY agent_provider, CASE WHEN parent_session_id <> '' THEN parent_session_id ELSE agent_session_id END, model_id, serving_model_id, cost_source, substr(occurred_at, 1, 10)
ORDER BY agent_provider ASC, (CASE WHEN parent_session_id <> '' THEN parent_session_id ELSE agent_session_id END) ASC, model_id ASC, serving_model_id ASC, cost_source ASC, substr(occurred_at, 1, 10) ASC;

-- name: ListUsageSessionTurns :many
SELECT * FROM usage_events
WHERE agent_provider = sqlc.arg(agent_provider)
  AND agent_session_id = sqlc.arg(agent_session_id)
ORDER BY occurred_at ASC, id ASC;

-- name: ListUsageSessionChildTurns :many
SELECT * FROM usage_events
WHERE agent_provider = sqlc.arg(agent_provider)
  AND parent_session_id <> ''
  AND parent_session_id = sqlc.arg(parent_session_id)
ORDER BY occurred_at ASC, id ASC;

-- name: DeleteExpiredUsageEvents :execrows
DELETE FROM usage_events WHERE occurred_at < sqlc.arg(cutoff);

-- name: DeleteExpiredUsageRollups :execrows
DELETE FROM usage_hourly_rollups WHERE utc_hour_bucket < sqlc.arg(cutoff_hour);

-- name: UpsertUsageQuotaSnapshot :exec
INSERT INTO usage_quota_snapshots (
    agent_provider, account_id, bucket_key, primitive_kind, label,
    rate_limit_type, utilization, amount_used_micros, amount_limit_micros,
    amount_remaining_micros, amount_currency, status, resets_at, resets_on,
    is_using_overage, is_unlimited, source_provenance, window_duration_secs, banked_resets, observed_at
)
VALUES (
    sqlc.arg(agent_provider), sqlc.arg(account_id), sqlc.arg(bucket_key),
    sqlc.arg(primitive_kind), sqlc.arg(label),
    sqlc.arg(rate_limit_type), sqlc.arg(utilization),
    sqlc.arg(amount_used_micros), sqlc.arg(amount_limit_micros),
    sqlc.arg(amount_remaining_micros), sqlc.arg(amount_currency), sqlc.arg(status),
    sqlc.arg(resets_at), sqlc.arg(resets_on), sqlc.arg(is_using_overage),
    sqlc.arg(is_unlimited), sqlc.arg(source_provenance), sqlc.arg(window_duration_secs),
    sqlc.arg(banked_resets), sqlc.arg(observed_at)
)
ON CONFLICT (agent_provider, account_id, bucket_key) DO UPDATE
SET primitive_kind = excluded.primitive_kind,
    label = excluded.label,
    rate_limit_type = excluded.rate_limit_type,
    utilization = excluded.utilization,
    amount_used_micros = excluded.amount_used_micros,
    amount_limit_micros = excluded.amount_limit_micros,
    amount_remaining_micros = excluded.amount_remaining_micros,
    amount_currency = excluded.amount_currency,
    status = excluded.status,
    resets_at = excluded.resets_at,
    resets_on = excluded.resets_on,
    is_using_overage = excluded.is_using_overage,
    is_unlimited = excluded.is_unlimited,
    source_provenance = excluded.source_provenance,
    window_duration_secs = excluded.window_duration_secs,
    banked_resets = excluded.banked_resets,
    observed_at = excluded.observed_at;

-- name: DeletePlaceholderUsageQuotaSnapshot :exec
DELETE FROM usage_quota_snapshots
WHERE agent_provider = sqlc.arg(agent_provider)
  AND account_id = ''
  AND bucket_key = sqlc.arg(bucket_key);

-- name: ListUsageQuotaSnapshots :many
SELECT * FROM usage_quota_snapshots
WHERE (
    CAST(sqlc.arg(filter_providers) AS INTEGER) = 0
    OR agent_provider IN (SELECT CAST(je.value AS INTEGER) FROM json_each(CAST(sqlc.arg(providers_json) AS TEXT)) AS je)
)
ORDER BY agent_provider ASC, account_id ASC, bucket_key ASC;

-- name: ListUsageScanCursorsByProvider :many
SELECT * FROM usage_scan_cursors
WHERE agent_provider = sqlc.arg(agent_provider)
ORDER BY source_path ASC;

-- name: UpsertUsageScanCursor :exec
INSERT INTO usage_scan_cursors (
    agent_provider, source_path, byte_offset, file_mtime_ns, guard_hash, last_rowid, updated_at
)
VALUES (
    sqlc.arg(agent_provider), sqlc.arg(source_path), sqlc.arg(byte_offset),
    sqlc.arg(file_mtime_ns), sqlc.arg(guard_hash), sqlc.arg(last_rowid), sqlc.arg(updated_at)
)
ON CONFLICT (agent_provider, source_path) DO UPDATE
SET byte_offset = excluded.byte_offset,
    file_mtime_ns = excluded.file_mtime_ns,
    guard_hash = excluded.guard_hash,
    last_rowid = excluded.last_rowid,
    updated_at = excluded.updated_at;

-- name: DeleteUsageScanCursor :exec
DELETE FROM usage_scan_cursors
WHERE agent_provider = sqlc.arg(agent_provider) AND source_path = sqlc.arg(source_path);

-- name: ListUsageProviderScanPrefs :many
SELECT * FROM usage_provider_scan_prefs
ORDER BY agent_provider ASC;

-- name: GetUsageProviderScanPref :one
SELECT * FROM usage_provider_scan_prefs
WHERE agent_provider = sqlc.arg(agent_provider);

-- name: UpsertUsageProviderScanConsent :exec
INSERT INTO usage_provider_scan_prefs (agent_provider, consent, updated_at)
VALUES (sqlc.arg(agent_provider), sqlc.arg(consent), sqlc.arg(updated_at))
ON CONFLICT (agent_provider) DO UPDATE
SET consent = excluded.consent,
    updated_at = excluded.updated_at;

-- name: UpdateUsageProviderScanResult :exec
UPDATE usage_provider_scan_prefs
SET last_scanned_at = sqlc.arg(last_scanned_at),
    last_error = sqlc.arg(last_error),
    updated_at = sqlc.arg(updated_at)
WHERE agent_provider = sqlc.arg(agent_provider);

-- name: ListUsagePriceOverrides :many
SELECT * FROM usage_price_overrides
ORDER BY model_pattern ASC;

-- name: UpsertUsagePriceOverride :exec
INSERT INTO usage_price_overrides (
    model_pattern, alias_target,
    input_usd_per_mtok_micros, cache_read_usd_per_mtok_micros,
    cache_write_usd_per_mtok_micros, output_usd_per_mtok_micros,
    reasoning_usd_per_mtok_micros, updated_at
)
VALUES (
    sqlc.arg(model_pattern), sqlc.arg(alias_target),
    sqlc.arg(input_usd_per_mtok_micros), sqlc.arg(cache_read_usd_per_mtok_micros),
    sqlc.arg(cache_write_usd_per_mtok_micros), sqlc.arg(output_usd_per_mtok_micros),
    sqlc.arg(reasoning_usd_per_mtok_micros), sqlc.arg(updated_at)
)
ON CONFLICT (model_pattern) DO UPDATE
SET alias_target = excluded.alias_target,
    input_usd_per_mtok_micros = excluded.input_usd_per_mtok_micros,
    cache_read_usd_per_mtok_micros = excluded.cache_read_usd_per_mtok_micros,
    cache_write_usd_per_mtok_micros = excluded.cache_write_usd_per_mtok_micros,
    output_usd_per_mtok_micros = excluded.output_usd_per_mtok_micros,
    reasoning_usd_per_mtok_micros = excluded.reasoning_usd_per_mtok_micros,
    updated_at = excluded.updated_at;

-- name: DeleteUsagePriceOverride :execrows
DELETE FROM usage_price_overrides WHERE model_pattern = sqlc.arg(model_pattern);

-- name: ListUsageQuotaRefreshStates :many
SELECT * FROM usage_quota_refresh_state
ORDER BY agent_provider ASC;

-- name: UpsertUsageQuotaRefreshState :exec
INSERT INTO usage_quota_refresh_state (
    agent_provider, last_fetched_at, retry_after,
    consecutive_failures, last_error, updated_at
)
VALUES (
    sqlc.arg(agent_provider), sqlc.arg(last_fetched_at), sqlc.arg(retry_after),
    sqlc.arg(consecutive_failures), sqlc.arg(last_error), sqlc.arg(updated_at)
)
ON CONFLICT (agent_provider) DO UPDATE
SET last_fetched_at = excluded.last_fetched_at,
    retry_after = excluded.retry_after,
    consecutive_failures = excluded.consecutive_failures,
    last_error = excluded.last_error,
    updated_at = excluded.updated_at;
