-- ListAgentTodosNewestFirst loads the cold-start seed for one agent's to-do registry.
-- DESC for the same reason as ListAgentBackgroundTasksNewestFirst: the registry is capped
-- and evicts the oldest final row, so the seed must take the NEWEST rows. The
-- caller reverses the result to restore ascending seq order.
-- name: ListAgentTodosNewestFirst :many
SELECT * FROM agent_todos WHERE agent_id = ? ORDER BY seq DESC LIMIT ?;

-- name: ListTodoCountsByAgentIDs :many
SELECT
    t1.agent_id,
    CAST(COALESCE(SUM(CASE WHEN t1.status NOT IN (sqlc.arg(deleted_status), sqlc.arg(skipped_status)) THEN 1 ELSE 0 END), 0) AS INTEGER) AS total,
    CAST(COALESCE(SUM(CASE WHEN t1.status = sqlc.arg(completed_status) THEN 1 ELSE 0 END), 0) AS INTEGER) AS completed,
    CAST(COALESCE(SUM(CASE WHEN t1.status = sqlc.arg(in_progress_status) THEN 1 ELSE 0 END), 0) AS INTEGER) AS in_progress,
    CAST(COALESCE((
        SELECT CASE WHEN TRIM(t2.active_form, char(9, 10, 11, 12, 13, 32)) != '' THEN t2.active_form ELSE t2.content END
        FROM agent_todos AS t2
        WHERE t2.agent_id = t1.agent_id
          AND t2.status = sqlc.arg(in_progress_status)
          AND (TRIM(t2.active_form, char(9, 10, 11, 12, 13, 32)) != '' OR TRIM(t2.content, char(9, 10, 11, 12, 13, 32)) != '')
        ORDER BY t2.seq ASC
        LIMIT 1
    ), '') AS TEXT) AS current_todo
FROM agent_todos AS t1
WHERE t1.agent_id IN (sqlc.slice('agent_ids'))
GROUP BY t1.agent_id;

-- InsertAgentTodo adds one row at the seq the registry cache allocates. A plain
-- INSERT, not an upsert: the cache mirrors the table, so a row that already
-- holds the seq or the task id is a divergence, and the primary key or
-- idx_agent_todos_task_id makes it fail instead of absorbing it.
-- name: InsertAgentTodo :exec
INSERT INTO agent_todos (agent_id, seq, task_id, content, active_form, description, status)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- UpdateAgentTodo overwrites every column with the caller-merged value.
-- The handler reads the row first and applies the Patch's nil-or-set
-- semantics in app code, so the caller is responsible for passing the
-- existing value when a field should stay unchanged. It reports the rows it
-- changed, so the caller can refuse an update of a row that is gone.
-- name: UpdateAgentTodo :execrows
UPDATE agent_todos SET content = ?, active_form = ?, description = ?, status = ?,
    updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')
WHERE agent_id = ? AND seq = ?;

-- DeleteAgentTodoBySeq deletes one row, the one a cap eviction chose.
-- name: DeleteAgentTodoBySeq :exec
DELETE FROM agent_todos WHERE agent_id = ? AND seq = ?;

-- name: DeleteAllAgentTodos :exec
DELETE FROM agent_todos WHERE agent_id = ?;

-- CloneAgentTodosForFork copies one agent's to-do rows into a forked agent in
-- seq order so the forked tab inherits the source's current task list.
-- name: CloneAgentTodosForFork :execrows
INSERT INTO agent_todos (agent_id, seq, task_id, content, active_form, description, status, updated_at)
SELECT sqlc.arg(target_agent_id), source.seq, source.task_id, source.content,
       source.active_form, source.description, source.status, source.updated_at
FROM agent_todos AS source
WHERE source.agent_id = sqlc.arg(source_agent_id)
ORDER BY source.seq ASC;
