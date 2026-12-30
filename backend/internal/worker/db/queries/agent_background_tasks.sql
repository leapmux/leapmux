-- ListAgentBackgroundTasksNewestFirst loads the cold-start seed for one owner's registry.
-- DESC is load-bearing: the registry is capped, and eviction drops the OLDEST
-- final row, so the rows worth holding are the NEWEST ones. An ASC LIMIT hands
-- back the oldest N instead, which for an owner past the cap means a restart
-- resurrects finished rows and hides the running subagents -- and derives
-- nextSeq from a truncated maximum, so the next insert collides with a
-- surviving seq under UNIQUE (owner_agent_id, seq). The caller reverses the
-- result to restore ascending seq order.
-- name: ListAgentBackgroundTasksNewestFirst :many
SELECT * FROM agent_background_tasks WHERE owner_agent_id = ? ORDER BY seq DESC LIMIT ?;

-- ListAllAgentBackgroundTasksForResume includes rows past the display cap.
-- A linked old child must survive even when the sidebar no longer shows it.
-- name: ListAllAgentBackgroundTasksForResume :many
SELECT * FROM agent_background_tasks WHERE owner_agent_id = ? ORDER BY seq ASC;

-- CloneAgentBackgroundTaskForResume keeps the archived row under a new root.
-- The caller remaps its child and immediate parent before this insert. A source
-- row left active by an interrupted close becomes INTERRUPTED with an end time:
-- the old process cannot still own work in the new root.
-- name: CloneAgentBackgroundTaskForResume :execrows
INSERT INTO agent_background_tasks (
    owner_agent_id, row_key, seq, kind, role, child_agent_id, parent_agent_id,
    group_key, group_label, title, title_is_command, description,
    status, revive_count, created_at, updated_at, ended_at
)
SELECT sqlc.arg(new_root_id), source.row_key, source.seq, source.kind, source.role,
       sqlc.arg(new_child_id), sqlc.arg(new_parent_id),
       source.group_key, source.group_label, source.title, source.title_is_command, source.description,
       CASE WHEN source.status < sqlc.arg(min_final_status)
            THEN sqlc.arg(interrupted_status) ELSE source.status END AS status,
       source.revive_count,
       source.created_at,
       CASE WHEN source.status < sqlc.arg(min_final_status)
            THEN sqlc.arg(copy_time) ELSE source.updated_at END AS updated_at,
       CASE WHEN source.status < sqlc.arg(min_final_status)
            THEN sqlc.arg(copy_time) ELSE source.ended_at END AS ended_at
FROM agent_background_tasks AS source
WHERE source.owner_agent_id = sqlc.arg(old_root_id)
  AND source.row_key = sqlc.arg(row_key);

-- ListActiveAgentBackgroundTasksByKind loads every active row in one kind pool
-- for cold-start seeding. Active rows are never evicted from the display cache,
-- so seeding always admits all of them regardless of bgtask.MaxTasks.
-- name: ListActiveAgentBackgroundTasksByKind :many
SELECT * FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id)
  AND kind = sqlc.arg(kind)
  AND status < sqlc.arg(min_final_status)
ORDER BY seq DESC;

-- ListFinishedAgentBackgroundTasksByKindNewestFirst loads the newest finished
-- rows that fit into the remaining cap slots of one kind pool after all active
-- rows are loaded.
-- name: ListFinishedAgentBackgroundTasksByKindNewestFirst :many
SELECT * FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id)
  AND kind = sqlc.arg(kind)
  AND status >= sqlc.arg(min_final_status)
ORDER BY seq DESC LIMIT sqlc.arg(finished_limit);

-- DeleteFinishedAgentBackgroundTasksBelowSeq reclaims the rows a pool's seed
-- window left behind.
--
-- The cap limits the DISPLAY list, not the table: a row that carries a child
-- transcript survives eviction, so a pool holds more rows than its window
-- admits. Eviction only ever touches a row the CACHE holds, so without this pass
-- an unlinked surplus row is never loaded and never deleted -- invisible in the
-- sidebar and growing without limit in the DB.
--
-- Two filters keep this pass off the rows that are still worth something. Only
-- FINISHED rows are reclaimed: an active row still identifies a live child. And only
-- UNLINKED rows: the row of a subagent is the one index from that child agent id
-- back to (owner, row_key), the child agents row outlives the registry delete,
-- and deleting the row leaves that subagent permanently unmessageable and
-- uninterruptible. A linked row is retained for the life of its root agent,
-- which is what ON DELETE CASCADE from agents(id) already gives the transcript
-- it points at.
-- min_final_status is BACKGROUND_TASK_STATUS_SUCCEEDED, the lowest FINAL
-- ordinal. Every query below splits the pool on it rather than listing the four
-- final words, so a renumbered enum propagates through the binding instead of
-- leaving a stale literal behind. bgtask.MinFinalStatus is the one Go spelling,
-- and TestBackgroundTaskFinalStatusesAreTheTopOfTheRange proves the split
-- matches Status.IsFinished for every value of the enum.
-- name: DeleteFinishedAgentBackgroundTasksBelowSeq :execrows
DELETE FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND kind = sqlc.arg(kind) AND seq < sqlc.arg(seq)
  AND child_agent_id = ''
  AND status >= sqlc.arg(min_final_status);

-- UpsertAgentBackgroundTask inserts a new row or updates an existing one keyed
-- by (owner_agent_id, row_key). seq is set only on insert (never overwritten on
-- update); the CASE on child_agent_id means a later upsert that omits the id
-- can never blank one recorded earlier. created_at is bound by the caller
-- (sqltime floors to ms) only on insert via the excluded alias; updated_at is
-- always the caller's stamp. Binding both from one Go instant keeps the
-- in-memory cache and the persisted row byte-identical (no strftime-vs-time.Now
-- drift across a reconnect).
-- name: UpsertAgentBackgroundTask :execrows
INSERT INTO agent_background_tasks (
    owner_agent_id, row_key, seq, kind, role, child_agent_id, parent_agent_id,
    group_key, group_label, title, title_is_command, description,
    status, created_at, updated_at, ended_at
)
VALUES (
    sqlc.arg(owner_agent_id), sqlc.arg(row_key),
    sqlc.arg(seq), sqlc.arg(kind), sqlc.arg(role), sqlc.arg(child_agent_id), sqlc.arg(parent_agent_id),
    sqlc.arg(group_key), sqlc.arg(group_label), sqlc.arg(title), sqlc.arg(title_is_command),
    sqlc.arg(description), sqlc.arg(status),
    sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(ended_at)
)
ON CONFLICT(owner_agent_id, row_key) DO UPDATE SET
    kind = excluded.kind,
    role = excluded.role,
    child_agent_id = CASE WHEN excluded.child_agent_id <> '' THEN excluded.child_agent_id ELSE agent_background_tasks.child_agent_id END,
    parent_agent_id = excluded.parent_agent_id,
    group_key = excluded.group_key,
    group_label = excluded.group_label,
    title = excluded.title,
    title_is_command = excluded.title_is_command,
    description = excluded.description,
    status = excluded.status,
    updated_at = excluded.updated_at,
    ended_at = excluded.ended_at;

-- name: UpdateAgentBackgroundTaskStatus :execrows
UPDATE agent_background_tasks SET
    status = sqlc.arg(status),
    updated_at = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(row_key);

-- StampAgentBackgroundTaskEndedAt sets ended_at on a row that is already
-- final but still has a NULL ended_at. This covers the status-update path:
-- providers call UpdateBackgroundTaskStatus(a final status) then CloseBackgroundTask,
-- but the close early-returns on IsFinished(), so ended_at was never stamped.
-- The status filter makes this idempotent (only finished rows qualify), so a
-- transient failure here self-corrects on the next final-status write (or the boot
-- sweep): the status is already final in both DB and cache, and a NULL
-- ended_at reads back as the zero time, matching the cache's untouched value.
-- Kept as a separate query because it answers a different question from the
-- close path: CloseAgentBackgroundTask moves an ACTIVE row to a final status,
-- while this one repairs a row that is ALREADY final and never got its stamp.
-- The two guards are disjoint by construction, so no single statement covers
-- both.
-- name: StampAgentBackgroundTaskEndedAt :execrows
UPDATE agent_background_tasks SET
    ended_at   = sqlc.arg(ended_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(row_key)
  AND ended_at IS NULL
  AND status >= sqlc.arg(min_final_status);

-- CloseAgentBackgroundTask stamps the final status and ended_at. The
-- `status < min_final_status` filter means a finished row can never be
-- resurrected or re-closed by a late/duplicate event.
-- name: CloseAgentBackgroundTask :execrows
UPDATE agent_background_tasks SET
    status     = sqlc.arg(status),
    ended_at   = sqlc.arg(ended_at),
    updated_at = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(row_key)
  AND status < sqlc.arg(min_final_status);

-- RefineAgentBackgroundTaskOutcome replaces StatusEndedWithUnknownOutcome with
-- a concrete finished outcome while keeping the original ended_at timestamp.
-- name: RefineAgentBackgroundTaskOutcome :execrows
UPDATE agent_background_tasks SET
    status     = sqlc.arg(status),
    updated_at = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(row_key)
  AND status = sqlc.arg(unknown_outcome_status);

-- ReviveAgentBackgroundTask returns a FINISHED row to running and clears its
-- ended_at, for a subagent that its parent restarted by sending it a message.
--
-- This is the one write that undoes a final status, and it is deliberately its
-- own statement rather than a relaxation of the guards on the upsert and the
-- status update. Those guards drop a NON-final status against a final row, and
-- they must keep doing so: a replayed running upsert (a duplicate task_started,
-- a worker restart, a resumed session that re-announces every task it once ran)
-- would otherwise leave a row running that nothing ever closes, which pins the
-- parent's thinking indicator for good. A caller reaches this query only with
-- positive evidence that the provider restarted the task.
--
-- description is cleared with the status (and in-memory active_form is cleared
-- beside it). Both describe the run that ENDED -- the last activity text, and
-- the output file its task_notification identified -- and the restarted run
-- reported neither yet. The row's activity slot shows whichever is present, so
-- leaving them pins the previous run's output path under a subagent that runs
-- again.
--
-- The `status >= min_final_status` filter makes the call idempotent -- an
-- absent or still-active row matches nothing -- and :execrows lets the caller
-- tell a real revive from a no-op, because only a real one owes the
-- transcript-close release.
-- name: ReviveAgentBackgroundTask :execrows
UPDATE agent_background_tasks SET
    status       = sqlc.arg(status),
    description  = '',
    ended_at     = NULL,
    revive_count = revive_count + 1,
    updated_at   = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(row_key)
  AND status >= sqlc.arg(min_final_status);

-- name: DeleteAgentBackgroundTaskByRowKey :execresult
DELETE FROM agent_background_tasks WHERE owner_agent_id = ? AND row_key = ?;

-- name: DeleteAgentBackgroundTask :exec
DELETE FROM agent_background_tasks WHERE owner_agent_id = ? AND row_key = ?;

-- UpdateAgentBackgroundTaskDescription preserves lifecycle and linkage.
-- name: UpdateAgentBackgroundTaskDescription :execrows
UPDATE agent_background_tasks
SET description = sqlc.arg(description),
    updated_at = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id)
  AND row_key = sqlc.arg(row_key);

-- GetNewestAgentBackgroundTaskGroupLabel reads the label of the newest row
-- (highest seq) of a registry group that states a label. A row with no label
-- does not know the group's heading, so it never hides the label of an older
-- row. It reads the table, not the capped display cache, so a group whose rows
-- all left the cache still has its label.
-- name: GetNewestAgentBackgroundTaskGroupLabel :one
SELECT group_label FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND group_key = sqlc.arg(group_key)
  AND group_label <> ''
ORDER BY seq DESC
LIMIT 1;

-- RelabelAgentBackgroundTaskGroup gives every row of a registry group a new
-- label. It changes only the label and updated_at, so no row's lifecycle or
-- linkage changes. A row that already holds the label is left alone, and the
-- keys of the changed rows come back so the caller updates its cache.
-- name: RelabelAgentBackgroundTaskGroup :many
UPDATE agent_background_tasks
SET group_label = sqlc.arg(group_label),
    updated_at = sqlc.arg(updated_at)
WHERE owner_agent_id = sqlc.arg(owner_agent_id)
  AND group_key = sqlc.arg(group_key)
  AND group_label <> sqlc.arg(group_label)
RETURNING row_key;

-- ListAgentBackgroundTaskRowKeysByGroup lists the row keys of a registry group,
-- oldest first. It reads the table, so a row past the display cap counts.
-- name: ListAgentBackgroundTaskRowKeysByGroup :many
SELECT row_key FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND group_key = sqlc.arg(group_key)
ORDER BY seq;

-- ResequenceAgentBackgroundTask gives a row a new seq, for one the display cache
-- re-admitted after the cap evicted it.
--
-- The seq is the display list's one ordering key: the cache holds its rows in
-- ascending seq, and the cold-start seed reads the newest rows by seq. A
-- re-admission that changed the in-memory order alone left the two disagreeing
-- -- so a subagent a revive had just reopened sat at the end of the sidebar for
-- the life of the process, then fell outside the seed window and vanished on the
-- next worker restart, while 64 older finished rows stayed on screen.
--
-- UNIQUE (owner_agent_id, seq) makes the caller's monotonic nextSeq the only
-- safe value, which is the same value an INSERT would bind.
-- name: ResequenceAgentBackgroundTask :exec
UPDATE agent_background_tasks SET seq = ? WHERE owner_agent_id = ? AND row_key = ?;

-- RenameAgentBackgroundTask re-keys a row (owner_agent_id, old_row_key) to
-- new_row_key. The row_key is the provider linkage key; a provider that learns
-- the stable child id only on the final update (OpenCode: the row opens under
-- the toolCallId and the session id surfaces late) renames so a single row
-- tracks the whole lifecycle instead of a spawn row + a separately-keyed row.
-- No status-IN guard: a rename is key-only and applies to any row state.
-- name: RenameAgentBackgroundTask :execrows
UPDATE agent_background_tasks
SET row_key = sqlc.arg(new_row_key)
WHERE owner_agent_id = sqlc.arg(owner_agent_id) AND row_key = sqlc.arg(old_row_key);

-- GetAgentBackgroundTaskByRowKey reads one row by its PRIMARY KEY, so a lookup
-- that misses the capped display cache still resolves. The cap limits what the
-- sidebar shows; a row that carries a child transcript outlives it, and this
-- point lookup is how the linkage stays reachable after the row leaves the
-- cache.
-- name: GetAgentBackgroundTaskByRowKey :one
SELECT * FROM agent_background_tasks WHERE owner_agent_id = ? AND row_key = ?;

-- GetAgentBackgroundTaskByChildAgentID selects the unique canonical activity row.
-- Outcome rows can link the same child without becoming its input/interrupt route.
-- The role predicate matches the partial unique index. The enum numbering test
-- checks ChildTask=2 and ChildActivity=3 in both this query and the index.
-- name: GetAgentBackgroundTaskByChildAgentID :one
SELECT * FROM agent_background_tasks
WHERE child_agent_id = ? AND child_agent_id <> '' AND role IN (2, 3);

-- name: ListPrivateTaskCountsByRoots :many
SELECT owner_agent_id, kind, role, status, count(*) AS total
FROM agent_background_tasks
WHERE owner_agent_id IN (sqlc.slice('roots'))
GROUP BY owner_agent_id, kind, role, status;

-- name: ListPrivateCanonicalActivitiesByChildIDs :many
SELECT child_agent_id, role, status FROM agent_background_tasks
WHERE child_agent_id IN (sqlc.slice('children'))
  AND child_agent_id <> '' AND role IN (2, 3);

-- ListActiveAgentBackgroundTasksByOwner reads every active row for an owner so
-- process exit can filter by in-memory output generation and compute the end timestamp.
-- name: ListActiveAgentBackgroundTasksByOwner :many
SELECT row_key, created_at FROM agent_background_tasks
WHERE owner_agent_id = ? AND status < ?;

-- ListAgentsWithWorkingBackgroundTasks lists the root agents with a task in the background that works. At Worker boot,
-- these are the agents that a stop of the Worker interrupted, until the next query marks their tasks.
-- name: ListAgentsWithWorkingBackgroundTasks :many
SELECT DISTINCT owner_agent_id FROM agent_background_tasks
WHERE status IN (sqlc.arg(pending_status), sqlc.arg(running_status))
ORDER BY owner_agent_id;

-- At Worker boot, mark every stored active task interrupted.
-- Return the number of changed tasks for the startup log.
-- name: MarkAllActiveAgentBackgroundTasksInterrupted :execrows
UPDATE agent_background_tasks SET
    status     = sqlc.arg(status),
    ended_at   = sqlc.arg(ended_at),
    updated_at = sqlc.arg(updated_at)
WHERE status < sqlc.arg(min_final_status);

-- ListWorkingAgentBackgroundTaskActivity includes the role of retained work outside the display cap.
-- Paused rows stay open but do not contribute working activity.
-- name: ListWorkingAgentBackgroundTaskActivity :many
SELECT row_key, role FROM agent_background_tasks
WHERE owner_agent_id = sqlc.arg(owner_agent_id)
  AND status IN (sqlc.arg(pending_status), sqlc.arg(running_status))
ORDER BY seq;

-- Sample each root's active tasks, including rows outside the display.
-- name: ListLifecycleAgentActivity :many
SELECT owner_agent_id, row_key, seq, role, child_agent_id, parent_agent_id, status, revive_count
FROM agent_background_tasks
WHERE owner_agent_id IN (sqlc.slice('roots')) AND status < sqlc.arg(min_final_status);
