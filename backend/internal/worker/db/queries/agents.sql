-- CreateAgent records whether anybody CHOSE the title: see the
-- title_auto_generated column. The caller answers it from the request, because
-- only the client knows whether the user kept the suggestion it pre-filled.
-- name: CreateAgent :exec
INSERT INTO agents (id, working_dir, title, title_auto_generated, options, agent_provider, resumed, pending_resume_session_id, selected_file_session_id, forked_from_agent_id, opened_by_agents, opened_by_run, workspace_id, role_id, repository_role_instructions, without_workspace_memory) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: SetAgentDirectories :execrows
UPDATE agents SET scratch_id = ?, additional_dirs = ? WHERE id = ?;

-- HasOpenAgentForNativeSession enforces the picker's open-handle exclusion for
-- manually entered IDs too. It matches across working directories.
-- name: HasOpenAgentForNativeSession :one
SELECT EXISTS (
  SELECT 1 FROM agents AS a
  WHERE a.agent_provider = sqlc.arg(agent_provider)
    AND COALESCE(NULLIF(a.agent_session_id,''), NULLIF(a.selected_file_session_id,''), NULLIF(a.pending_resume_session_id,'')) = sqlc.arg(session_id)
    AND a.id <> sqlc.arg(target_agent_id)
    AND a.closed_at IS NULL
    AND a.parent_agent_id IS NULL
    AND (a.agent_session_id <> '' OR a.pending_resume_session_id <> '')
  UNION ALL
  SELECT 1 FROM agents AS a
  WHERE a.agent_provider = sqlc.arg(agent_provider)
    AND COALESCE(NULLIF(a.resume_handle,''), NULLIF(a.pending_resume_session_id,'')) = sqlc.arg(session_id)
    AND (a.resume_handle <> '' OR a.pending_resume_session_id <> '')
    AND a.id <> sqlc.arg(target_agent_id)
    AND a.closed_at IS NULL
    AND a.parent_agent_id IS NULL
) AS is_open;

-- FindClosedAgentWithTranscriptForNativeSession links a selected native
-- session to the newest closed Worker tree that holds messages or eviction
-- receipts. A descendant can hold the only surviving transcript data.
-- name: FindClosedAgentWithTranscriptForNativeSession :one
WITH RECURSIVE matched(id) AS (
  SELECT a.id FROM agents AS a
  WHERE a.agent_provider = sqlc.arg(agent_provider)
    AND a.working_dir = sqlc.arg(working_dir)
    AND a.agent_session_id = sqlc.arg(agent_session_id)
    AND a.agent_session_id <> ''
    AND a.closed_at IS NOT NULL
    AND a.parent_agent_id IS NULL
  UNION
  SELECT a.id FROM agents AS a
  WHERE a.agent_provider = sqlc.arg(agent_provider)
    AND a.working_dir = sqlc.arg(working_dir)
    AND a.resume_handle = sqlc.arg(agent_session_id)
    AND a.resume_handle <> ''
    AND a.closed_at IS NOT NULL
    AND a.parent_agent_id IS NULL
),
tree(root_id, id) AS (
  SELECT matched.id, matched.id FROM matched
  UNION ALL
  SELECT tree.root_id, child.id FROM agents AS child
  JOIN tree ON child.parent_agent_id = tree.id
)
SELECT a.id FROM matched
JOIN agents AS a ON a.id = matched.id
WHERE (
    EXISTS (SELECT 1 FROM messages AS m JOIN tree ON tree.id = m.agent_id WHERE tree.root_id = a.id)
    OR EXISTS (SELECT 1 FROM agent_message_retractions AS r JOIN tree ON tree.id = r.agent_id WHERE tree.root_id = a.id)
  )
ORDER BY a.closed_at DESC, a.rowid DESC
LIMIT 1;

-- name: GetAgentByID :one
SELECT * FROM agents WHERE id = ?;

-- GetAgentID is the existence probe behind requireAgentID: it answers
-- sql.ErrNoRows for an unknown id while reading two narrow columns, so a
-- handler that needs no agent fields (close, interrupt) does not deserialize
-- the options / option_groups JSON blobs SELECT * would.
--
-- workspace_archived rides along because the registrar refuses every write
-- handler for an archived workspace, and this probe is what a by-id write
-- handler loads. An INTEGER column costs nothing next to the blobs this query
-- exists to skip.
-- name: GetAgentID :one
SELECT id, workspace_archived FROM agents WHERE id = ?;

-- GetAgentLifecycleMeta reads the narrow lifecycle fields needed by close,
-- cleanup, native placement, and input recovery without deserializing the
-- options / option_groups JSON blobs SELECT * would.
-- name: GetAgentLifecycleMeta :one
SELECT id, workspace_archived, parent_agent_id, closed_at, replaces_agent_id, replaced_by_agent_id FROM agents WHERE id = ?;

-- GetAgentTitle reads only the title column, for the RenameAgent reply on the
-- path that stores nothing: a request whose title cleans to empty keeps the
-- stored title, and the response has to report THAT title rather than the
-- empty string it refused to store. GetAgentByID would answer the same
-- question with a SELECT * that deserializes the options / option_groups JSON
-- blobs -- the cost registerAgentGuardedByID exists to avoid on this handler.
-- name: GetAgentTitle :one
SELECT title FROM agents WHERE id = ?;

-- ListAgentTitlesByIDs batches GetAgentTitle for busy-work inspection so
-- quitting or switching mode avoids N+1 title queries while still skipping
-- options and option_groups JSON blobs.
-- name: ListAgentTitlesByIDs :many
SELECT id, title FROM agents WHERE id IN (sqlc.slice('ids'));

-- name: ListAllOpenAgentIDs :many
SELECT id FROM agents WHERE closed_at IS NULL;

-- name: ListAllAgentIDs :many
SELECT id FROM agents;

-- name: ListHostedAgentIDsForTabSync :many
WITH RECURSIVE hosted_agents AS (
    SELECT agents.id AS agent_id, agents.id AS root_id
    FROM agents WHERE parent_agent_id IS NULL AND closed_at IS NULL
    UNION ALL
    SELECT agents.id, hosted_agents.root_id
    FROM agents JOIN hosted_agents ON agents.parent_agent_id = hosted_agents.agent_id
    WHERE agents.closed_at IS NULL
)
SELECT hosted_agents.agent_id, hosted_agents.root_id FROM hosted_agents;

-- name: CloseAgent :execresult
-- closed_at IS NULL makes this idempotent, which the retention sweep depends
-- on. The orphan reconciler re-closes rows it finds absent from the hub's
-- list, and ListAllAgentIDs returns closed rows too -- so without this guard
-- every hourly pass re-stamps closed_at = now on every already-closed row,
-- the `closed_at < cutoff` retention delete never matches again, and the rows
-- (plus their cascaded messages) accumulate for the machine's lifetime.
--
-- :execresult, not :exec, because the affected-row count is the ONLY signal
-- that distinguishes "this close retired a live agent" from "the row was
-- already closed". closeTabCommon needs that to decide whether a
-- WORKTREE_ACTION_REMOVE is a user-confirmed delete or a stale client asking
-- to force-remove a directory that nobody looks at.
UPDATE agents SET closed_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), pending_resume_session_id = '', failed_resume_handle = '', selected_file_session_id = ''
WHERE id = ? AND closed_at IS NULL;

-- RenameAgent is a user typing a title, so it clears title_auto_generated and
-- plan-mode auto-rename stops overwriting the row from then on.
-- name: RenameAgent :execresult
UPDATE agents SET title = ?, title_auto_generated = 0 WHERE id = ?;

-- UpdateAutoGeneratedAgentTitle updates an auto-generated agent title (such as
-- a subagent that first appeared with a fallback title) without ever
-- overwriting a manual user rename (title_auto_generated = 0).
-- name: UpdateAutoGeneratedAgentTitle :execrows
UPDATE agents SET title = sqlc.arg(title) WHERE id = sqlc.arg(id) AND title_auto_generated = 1 AND title != sqlc.arg(title);

-- AdvanceAgentReadPosition raises the stored read position without ever
-- lowering it or exceeding message_seq_hwm, and records the time of the report.
-- name: AdvanceAgentReadPosition :execrows
UPDATE agents
SET read_seq = MAX(read_seq, MIN(CAST(sqlc.arg(seq) AS INTEGER), message_seq_hwm)),
    read_at = sqlc.arg(read_at)
WHERE id = sqlc.arg(id);

-- name: UpdateAgentSessionID :exec
UPDATE agents
SET agent_session_id = sqlc.arg(agent_session_id),
    resume_handle = CASE WHEN agent_session_id = sqlc.arg(agent_session_id) AND sqlc.arg(agent_session_id) <> '' THEN resume_handle ELSE '' END,
    pending_resume_session_id = '',
    failed_resume_handle = '',
    selected_file_session_id = '',
    restart_resume = CASE WHEN agent_session_id = sqlc.arg(agent_session_id) AND sqlc.arg(agent_session_id) <> '' THEN restart_resume ELSE FALSE END,
    pending_fork_handle = '',
    pending_fork_seq = 0,
    resumed = CASE WHEN sqlc.arg(agent_session_id) = '' THEN 0 ELSE resumed END,
    session_start_seq = (SELECT COALESCE(MAX(m.seq), 0) FROM messages m WHERE m.agent_id = agents.id)
WHERE agents.id = sqlc.arg(id);

-- UpdateAgentSessionHandle updates only the mutable resume handle for the
-- current native session, leaving agent_session_id and session_start_seq
-- unchanged so transcript joins and HasUserMessages stay intact across
-- session-file relocations and restarts.
-- name: UpdateAgentSessionHandle :exec
UPDATE agents SET resume_handle = sqlc.arg(resume_handle), pending_resume_session_id = '', failed_resume_handle = '', selected_file_session_id = '' WHERE agents.id = sqlc.arg(id);

-- name: BindChildSessionID :execrows
UPDATE agents SET agent_session_id = sqlc.arg(agent_session_id)
WHERE agents.id = sqlc.arg(id) AND parent_agent_id IS NOT NULL AND agent_session_id = '' AND closed_at IS NULL;

-- MarkAgentResumedForInputRecovery records the durable intent to resume the
-- stored native session before an approved process replacement
-- for input recovery. Conditional on the CURRENT
-- stored session and an open tab, so a session or tab that changed while the
-- worker waited affects zero rows and stops nothing. A later explicit context
-- clear keeps its own authority to remove the session.
-- name: MarkAgentResumedForInputRecovery :execrows
UPDATE agents
SET resumed = 1
WHERE id = sqlc.arg(agent_id)
  AND agent_session_id = sqlc.arg(agent_session_id)
  AND agent_session_id <> ''
  AND workspace_archived = 0
  AND closed_at IS NULL;

-- name: SetAgentOptions :exec
UPDATE agents SET options = ? WHERE id = ?;

-- SetAgentOptionGroups persists only the provider-reported catalog (option_groups),
-- leaving the chosen option values untouched. Used when a running ACP provider discovers
-- its catalog (e.g. a dynamic model list reported only after the session/new handshake)
-- after the startup handoff already persisted a narrower one, so the post-exit offline
-- read surfaces the discovered options instead of a stale static fallback.
-- name: SetAgentOptionGroups :exec
UPDATE agents SET option_groups = ? WHERE id = ?;

-- SetAgentOptionsIfUnchanged is a compare-and-swap: it overwrites options only when
-- the column still equals expected_options -- the snapshot the new value was merged
-- from. Returns the number of rows changed (0 when the row moved on between the read
-- and the write), so a concurrent PersistSettingsRefresh can re-read, re-merge, and
-- retry instead of clobbering the other writer's keys with a stale full-map blob.
-- name: SetAgentOptionsIfUnchanged :execrows
UPDATE agents SET options = sqlc.arg(options)
WHERE id = sqlc.arg(id) AND options = sqlc.arg(expected_options);

-- name: GetAgentPendingPermissionPreset :one
SELECT pending_permission_preset FROM agents WHERE id = ?;

-- name: SetAgentOptionsAndPendingPresetIfUnchanged :execrows
UPDATE agents
SET options = sqlc.arg(options), pending_permission_preset = sqlc.narg(pending_permission_preset)
WHERE id = sqlc.arg(id)
  AND options = sqlc.arg(expected_options)
  AND pending_permission_preset IS sqlc.narg(expected_preset)
  AND workspace_archived = 0 AND closed_at IS NULL;

-- SetAgentOptionGroupsIfUnchanged is the compare-and-swap form of SetAgentOptionGroups: it
-- overwrites the provider-reported catalog only while the column still equals
-- expected_option_groups -- the snapshot that the new catalog replaces. A running ACP provider
-- that discovers a richer catalog (e.g. a dynamic model list reported only after the
-- session/new handshake) and persists it via SetAgentOptionGroups on a separate, unsynchronized
-- path must not be clobbered by a (re)start handoff's narrower catalog: when the column moved on
-- (option_groups != expected_option_groups) this write is a no-op and the newer catalog is kept.
-- It is the standalone mirror of the option_groups CASE in
-- UpdateAgentConfirmedSettingsPreservingStartedSettings, for the synchronous
-- persistConfirmedAgentSettings path that writes the catalog separately from the options CAS.
-- Returns the number of rows changed (0 when the catalog moved on).
-- name: SetAgentOptionGroupsIfUnchanged :execrows
UPDATE agents SET option_groups = sqlc.arg(option_groups)
WHERE id = sqlc.arg(id) AND option_groups = sqlc.arg(expected_option_groups);

-- UpdateAgentConfirmedSettingsPreservingStartedSettings is used by
-- asynchronous startup. It persists the provider-reported catalog and the
-- confirmed option values via a compare-and-swap: the options column is only
-- overwritten when it still equals expected_options -- the row snapshot the
-- confirmed_options blob was derived from. confirmed_options already folds in
-- any setting the user changed during startup, so writing it when the row still
-- matches preserves those edits AND applies the provider's resolutions; a newer
-- change that landed after the snapshot (row != expected_options) is left
-- untouched.
-- The option_groups (catalog) column is CAS-guarded INDEPENDENTLY against
-- expected_option_groups: a running ACP provider that discovers its dynamic model
-- list AFTER this handoff and persists it via SetAgentOptionGroups must not be
-- clobbered by the (now narrower) startup catalog. Both writers touch only the
-- option_groups column with no shared lock, so without this guard a late-landing
-- handoff would overwrite the richer discovered catalog. When the catalog moved on
-- (option_groups != expected_option_groups) we keep the newer one.
-- name: UpdateAgentConfirmedSettingsPreservingStartedSettings :one
UPDATE agents SET
  options = CASE
    WHEN options = sqlc.arg(expected_options) THEN sqlc.arg(confirmed_options)
    ELSE options
  END,
  option_groups = CASE
    WHEN option_groups = sqlc.arg(expected_option_groups) THEN sqlc.arg(option_groups)
    ELSE option_groups
  END
WHERE id = sqlc.arg(id)
RETURNING *;

-- UpdateAgentConfirmedSettings atomically writes the confirmed options blob AND the provider
-- option-group catalog in ONE statement, for the synchronous persistConfirmedAgentSettings path, so
-- a concurrent options writer can't land BETWEEN two separate column writes and leave the row
-- showing this handoff's options beside a foreign catalog. The options column is a compare-and-swap
-- on expected_options (the snapshot the blob was merged from); the caller retries on a miss
-- (the returned options != options). The option_groups column is written ONLY on that SAME
-- successful options CAS (which requires options = expected_options) AND while it still equals
-- expected_option_groups, so the two columns move together-or-neither -- a richer catalog a running
-- provider discovered concurrently (option_groups != expected_option_groups) is preserved, and a
-- lost options CAS writes nothing (the caller re-merges and retries, keeping both atomic). Pass
-- option_groups = '' with expected_option_groups = '' to leave the catalog untouched (a no-op write,
-- e.g. when its marshal failed).
-- name: UpdateAgentConfirmedSettings :one
UPDATE agents SET
  options = CASE
    WHEN options = sqlc.arg(expected_options) THEN sqlc.arg(options)
    ELSE options
  END,
  option_groups = CASE
    WHEN options = sqlc.arg(expected_options) AND option_groups = sqlc.arg(expected_option_groups)
    THEN sqlc.arg(option_groups)
    ELSE option_groups
  END
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetAgentStartupError :exec
UPDATE agents SET startup_error = sqlc.arg(startup_error),
  failed_resume_handle = CASE
    WHEN sqlc.arg(startup_error) = '' THEN ''
    WHEN pending_resume_session_id <> '' AND agent_session_id = '' AND resume_handle = ''
    THEN pending_resume_session_id ELSE failed_resume_handle END,
  pending_resume_session_id = CASE WHEN sqlc.arg(startup_error) <> '' THEN '' ELSE pending_resume_session_id END
WHERE id = sqlc.arg(id);

-- name: ClaimFailedAgentResume :execrows
UPDATE agents
SET pending_resume_session_id = failed_resume_handle, failed_resume_handle = '', resumed = 1
WHERE id = sqlc.arg(id) AND parent_agent_id IS NULL AND closed_at IS NULL
  AND workspace_archived = 0 AND startup_error <> ''
  AND selected_file_session_id = sqlc.arg(selected_file_session_id)
  AND failed_resume_handle = sqlc.arg(handle) AND failed_resume_handle <> ''
  AND pending_resume_session_id = '' AND pending_fork_handle = ''
  AND agent_session_id = '' AND resume_handle = '';

-- name: MarkAgentRestartResume :execrows
UPDATE agents SET restart_resume = TRUE
WHERE id = sqlc.arg(id) AND agent_session_id = sqlc.arg(session_id)
  AND agent_session_id <> '' AND parent_agent_id IS NULL
  AND closed_at IS NULL AND workspace_archived = 0;

-- name: SetAgentRestartError :execrows
UPDATE agents SET startup_error = sqlc.arg(startup_error)
WHERE id = sqlc.arg(id) AND parent_agent_id IS NULL
  AND closed_at IS NULL AND workspace_archived = 0;

-- SetAgentWorkspaceArchived changes only the cached workspace lifecycle state.
-- The row stays open, and all transcript and worktree data stays unchanged.
--
-- closed_at IS NULL matters, because the caller treats a changed row as a tab
-- to stop and broadcast for. A closed row stays in this table for the whole
-- 7-day cleanup retention, so without the predicate an archive that races a
-- close re-runs the full teardown for a tab that the worker already tore down,
-- and the matching unarchive spends a startup permit on it. This is the same
-- reason the orphan reconciler reads ListAllOpenRootAgentIDs.
-- name: SetAgentWorkspaceArchived :execrows
UPDATE agents SET workspace_archived = sqlc.arg(workspace_archived)
WHERE id = sqlc.arg(id) AND closed_at IS NULL
  AND workspace_archived <> sqlc.arg(workspace_archived);

-- SetAgentWorkspace follows a move of the tab to another workspace. A virtual child has no
-- workspace of its own.
-- name: SetAgentWorkspace :execrows
UPDATE agents SET workspace_id = sqlc.arg(workspace_id)
WHERE id = sqlc.arg(id) AND closed_at IS NULL AND parent_agent_id IS NULL
  AND workspace_id <> sqlc.arg(workspace_id);

-- IsWorkspaceArchivedHere answers from the tabs of this Worker, because the Hub tells it the
-- state of a workspace only with a tab.
-- name: IsWorkspaceArchivedHere :one
SELECT EXISTS (
  SELECT 1 FROM agents
  WHERE workspace_id = sqlc.arg(workspace_id) AND workspace_id <> '' AND workspace_archived = 1
    AND closed_at IS NULL AND parent_agent_id IS NULL
);

-- name: SetAgentRole :exec
UPDATE agents SET role_id = ?, repository_role_instructions = ? WHERE id = ?;

-- name: ListOpenAgentsWithRole :many
SELECT id, role_id FROM agents
WHERE role_id <> '' AND closed_at IS NULL AND parent_agent_id IS NULL;

-- GetAgentForInactiveBroadcast reads the narrow columns broadcastAgentInactive
-- needs. GetAgentByID would answer the same question, and it reads the options
-- and option_groups TEXT columns that this caller never looks at.
-- name: GetAgentForInactiveBroadcast :one
SELECT id, agent_session_id, resume_handle, agent_provider FROM agents WHERE id = ?;

-- name: UpdateAgentPlan :exec
UPDATE agents SET plan_file_path = ?, plan_title = ? WHERE id = ?;

-- UpdateAgentPlanAndTitle is the plan-mode auto-rename. The model chose this
-- title, not the user, so the row stays auto-generated and a later plan title
-- may replace it again.
-- name: UpdateAgentPlanAndTitle :exec
UPDATE agents SET plan_file_path = ?, plan_title = ?, title = ?, title_auto_generated = 1 WHERE id = ?;

-- CountOtherAgentsWithPlanFilePath counts the other agents whose row refers to
-- the same plan file. A fork copies the plan_file_path of its source, so the
-- file belongs to both agents until one of them saves a plan of its own.
-- name: CountOtherAgentsWithPlanFilePath :one
SELECT COUNT(*) FROM agents WHERE plan_file_path = sqlc.arg(plan_file_path) AND id != sqlc.arg(id);

-- UpdateAgentGoal writes the durable half of the session goal. The progress
-- counters are deliberately absent: they change after every tool call and ride
-- the ephemeral session-info broadcast, so keeping them here would make this
-- statement run hundreds of times per turn.
-- name: UpdateAgentGoal :exec
UPDATE agents
SET goal_native_id = ?, goal_objective = ?, goal_status = ?, goal_status_detail = ?, goal_created_at = ?, goal_updated_at = ?
WHERE id = ?;

-- ClearAgentGoal removes the goal. It is unconditional on purpose. Codex's
-- thread/resume pushes thread/goal/cleared to mean "this thread has no goal",
-- and a caller that skipped the write because its in-memory copy was already
-- empty would leave a goal from a previous process in the table forever.
-- goal_status returns to 0, AGENT_GOAL_STATUS_UNSPECIFIED. The literal is safe
-- where a status ordinal would not be: proto3 fixes the first enumerator at 0,
-- so no renumber can move it.
-- name: ClearAgentGoal :exec
UPDATE agents
SET goal_native_id = '', goal_objective = '', goal_status = 0, goal_status_detail = '', goal_created_at = NULL, goal_updated_at = ?
WHERE id = ?;

-- GetAgentGoal reads only the goal columns. `SELECT *` would deserialize the
-- options / option_groups JSON blobs on a path a provider drives after every
-- completed tool call, exactly the cost GetAgentID and GetAgentTitle above
-- exist to avoid.
-- name: GetAgentGoal :one
SELECT id, goal_native_id, goal_objective, goal_status, goal_status_detail, goal_created_at, goal_updated_at, parent_agent_id
FROM agents WHERE id = ?;

-- name: ListAgentsByIDs :many
SELECT * FROM agents WHERE id IN (sqlc.slice('ids')) AND closed_at IS NULL;

-- name: ListAgentSelections :many
SELECT * FROM agents WHERE id IN (sqlc.slice('ids')) AND (closed_at IS NULL OR replaced_by_agent_id <> '');

-- name: DeleteClosedAgentsBefore :execresult
-- Raw compare against a SQLiteNullTime cutoff (same canonical layout);
-- see DeleteClosedTerminalsBefore for the rationale.
-- Keep the resource directory available to checkout review until teardown finishes.
DELETE FROM agents WHERE rowid IN (
    SELECT a.rowid FROM agents a
    WHERE a.closed_at < sqlc.arg(cutoff)
      AND NOT EXISTS (
        SELECT 1 FROM tab_creations c
        WHERE c.tab_id = a.id AND c.tab_type = sqlc.arg(tab_type)
          AND (c.teardown_pending OR c.state = sqlc.arg(cancel_requested_state))
      )
    LIMIT 1000
);

-- CreateChildAgent inserts a virtual child agent (a subagent transcript fed by
-- the parent provider's process; it never owns a process). The caller copies
-- working_dir/agent_provider from the parent row.
-- A child's title is the spawn's own description or a pooled name, never a
-- value a user typed, so it is auto-generated by construction.
-- name: CreateChildAgent :exec
INSERT INTO agents (id, parent_agent_id, spawn_span_id, provider_child_key, working_dir, title, title_auto_generated, options, agent_provider, agent_session_id) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?);

-- ListAgentDescendantsForResume reads every virtual child in parent-first
-- order. The resume transaction remaps parent ids before it inserts children.
-- name: ListAgentDescendantsForResume :many
WITH RECURSIVE descendants(id, depth) AS (
    SELECT a.id, 1 FROM agents AS a WHERE a.parent_agent_id = sqlc.arg(root_agent_id)
    UNION ALL
    SELECT a.id, descendants.depth + 1 FROM agents AS a
    JOIN descendants ON a.parent_agent_id = descendants.id
)
SELECT a.id, a.parent_agent_id FROM agents AS a
JOIN descendants ON descendants.id = a.id
ORDER BY descendants.depth, a.id;

-- CloneChildAgentForResume creates an open virtual child under the remapped
-- parent. It keeps the child's identity-independent display and session data.
-- Process startup state and the old closed timestamp do not follow it.
-- name: CloneChildAgentForResume :execrows
INSERT INTO agents (
    id, parent_agent_id, spawn_span_id, provider_child_key, working_dir,
    plan_file_path, plan_title, title, title_auto_generated,
    agent_session_id, resumed, options, option_groups, agent_provider,
    session_start_seq, goal_native_id, goal_objective, goal_status,
    goal_status_detail, goal_created_at, goal_updated_at, created_at
)
SELECT sqlc.arg(new_child_id), sqlc.arg(new_parent_id), source.spawn_span_id, source.provider_child_key,
       source.working_dir, source.plan_file_path, source.plan_title, source.title,
       source.title_auto_generated, source.agent_session_id, source.resumed, source.options, source.option_groups,
       source.agent_provider, source.session_start_seq, source.goal_native_id, source.goal_objective,
       source.goal_status, source.goal_status_detail, source.goal_created_at, source.goal_updated_at, source.created_at
FROM agents AS source WHERE source.id = sqlc.arg(old_child_id) AND source.parent_agent_id IS NOT NULL;

-- GetChildAgentsBySpawnSpan returns every child of one native spawning call.
-- The caller selects an exact native key or refuses an ambiguous origin.
-- A provisional child can restore a spawn interrupted before native key adoption.
--
-- The spawn_span_id <> '' term repeats the index predicate, which is what makes
-- the query eligible for that index. SQLite proves parent_agent_id = ? implies
-- IS NOT NULL, but it cannot prove a bound parameter differs from '', so without
-- the term the plan falls back to idx_agents_parent and reads every child of the
-- parent. See partial_index_test.go.
-- name: GetChildAgentsBySpawnSpan :many
SELECT * FROM agents WHERE parent_agent_id = ? AND spawn_span_id = ? AND spawn_span_id <> '';

-- GetChildAgentSpawnSpan reads one child's exact parent origin. It reads
-- the only DURABLE copy of a spawn span. A provider's own index of them is
-- per-process, while the child row keeps its span for the life of the
-- transcript. Claude reads it back when the CLI restarts a finished subagent.
--
-- Scoped by parent_agent_id, exactly as GetChildAgentsBySpawnSpan is. A span
-- belongs to the transcript that spawned the child, so an unscoped read answers
-- for a child of another root and files a run under a span from a transcript the
-- caller does not own. A root agent matches no parent and correctly misses.
--
-- One narrow column, for the reason GetAgentTitle states: GetAgentByID answers
-- the same question with a SELECT * that deserializes the options and
-- option_groups JSON blobs this caller never reads.
-- name: GetChildAgentSpawnSpan :one
SELECT spawn_span_id FROM agents WHERE id = ? AND parent_agent_id = ?;

-- GetRootAgentID walks parent_agent_id up to the root main agent. A root row
-- has parent_agent_id IS NULL.
-- name: GetRootAgentID :one
WITH RECURSIVE ancestors AS (
    SELECT a.id AS id, a.parent_agent_id AS parent_agent_id FROM agents a WHERE a.id = ?
    UNION ALL
    SELECT a.id AS id, a.parent_agent_id AS parent_agent_id FROM agents a
    JOIN ancestors ON a.id = ancestors.parent_agent_id
)
SELECT ancestors.id FROM ancestors WHERE ancestors.parent_agent_id IS NULL LIMIT 1;

-- ListDescendantAgentIDs walks parent_agent_id DOWN from a root, returning the
-- ids of every virtual child at any depth, in NO particular order (the CTE is
-- evaluated breadth-first, so a parent comes before its own children).
--
-- Used by the CHILD-tab close path, which runs no teardown and so has nothing
-- later to read: CloseTab reports the list to the client as
-- descendant_agent_ids, and the client retires those tabs. A ROOT close does
-- not use this query -- it derives the same set from ListAgentTreeIDs below,
-- AFTER its teardown, so that a subagent spawned during the provider's drain is
-- included. See closeAgentTabCommon.
--
-- Deliberately unfiltered by closed_at: a row exists for every subagent the
-- provider ever spawned, so the client receives ids for subagents that were
-- never opened as tabs and for ones closed long ago. Each client MUST filter to
-- the tabs it actually holds before it tombstones anything.
-- name: ListDescendantAgentIDs :many
WITH RECURSIVE descendants AS (
    SELECT a.id AS id FROM agents a WHERE a.parent_agent_id = ?
    UNION ALL
    SELECT a.id AS id FROM agents a JOIN descendants ON a.parent_agent_id = descendants.id
)
SELECT descendants.id FROM descendants;

-- ListAgentTreeIDs returns the root id AND every descendant id (the whole
-- subtree rooted at the given agent). It is the ONE read a root-tab close
-- makes, and it serves three consumers: stamping closed_at on the root and all
-- its (virtual) children, freeing each child's per-agent maps, and reporting
-- the descendants to the client. The caller iterates this list and runs
-- CloseAgent per id (sqlc cannot parse a recursive CTE inside an UPDATE's
-- IN-subquery, so the close loop lives in Go, one statement per id rather than
-- one transaction). CloseAgent's `closed_at IS NULL` guard keeps each step
-- idempotent.
--
-- Read AFTER the teardown, so it includes a subagent the provider spawned while
-- it drained. Nothing else would ever reach such a row: the orphan reconciler
-- lists roots only.
-- name: ListAgentTreeIDs :many
WITH RECURSIVE tree AS (
    SELECT a.id AS id FROM agents a WHERE a.id = ?
    UNION ALL
    SELECT a.id AS id FROM agents a JOIN tree ON a.parent_agent_id = tree.id
)
SELECT tree.id FROM tree;

-- ListAllOpenRootAgentIDs is the orphan reconciler's view: only root main
-- agents (parent_agent_id IS NULL). Tabless children are their DEFAULT state
-- and must never be reaped, so they are excluded here; they disappear when
-- their root closes. ListAllOpenAgentIDs (above) still returns children so the
-- state sweep keeps seeing them.
-- name: ListAllOpenRootAgentIDs :many
SELECT id FROM agents WHERE closed_at IS NULL AND parent_agent_id IS NULL;

-- ListRootAgentIDsForResume excludes archived rows before the resume scheduler
-- dispatches them. The orphan reconciler uses ListAllOpenRootAgentIDs instead,
-- because it must still reap an archived tab that the Hub deleted.
--
-- It also leaves out the agents of an Automation run whose programs are closed, so that a restart of the
-- Worker does not start their programs again. This is only a filter of the list. The
-- rule is mayStartProgram, which every start asks.
-- name: ListRootAgentIDsForResume :many
SELECT id FROM agents
WHERE closed_at IS NULL AND parent_agent_id IS NULL AND workspace_archived = 0
  AND NOT EXISTS (
    SELECT 1 FROM automation_runs AS r
    WHERE r.released_at IS NOT NULL AND r.agent_id <> ''
      AND r.agent_id IN (
        SELECT agents.id
        UNION ALL
        SELECT json_extract(agents.opened_by_agents, o.fullkey || '.id') FROM json_each(agents.opened_by_agents) AS o
      )
  );

-- ListSessionsForResume lists the resume handles this worker recorded for one
-- provider, newest activity first: every row of the requested working
-- directory, plus every OPEN row of any directory.
--
-- It returns OPEN rows as well as closed ones, although only a closed session
-- can be offered for resume: an open handle identifies a session a live process
-- is already attached to, and the caller needs it as an EXCLUSION set -- the
-- provider's own store lists that session too, and resuming it into a second
-- tab would run two processes against one session store. The caller cannot
-- build that set from a second query without a race between the two reads.
--
-- The open rows are NOT restricted to the requested directory, and that is what
-- makes the exclusion set complete. A handle can be open under one directory
-- while a provider's store files it under another: the store records the
-- directory the session was CREATED in, and a user who resumes it elsewhere
-- leaves an open row that carries the second directory. Restricting both branches
-- to one directory hid exactly that row, and the store then offered the live
-- handle back.
--
-- No LIMIT, deliberately. A cut ordered by last activity would drop an open
-- handle that sits behind newer closed rows, which is the same failure by
-- another route. What limits this read instead is the provider filter, the
-- (agent_provider, working_dir) index, and the retention sweep that deletes
-- closed agents.
--
-- parent_agent_id IS NULL drops the virtual child rows that hold subagent
-- transcripts. They carry no session of their own to resume.
--
-- last_activity is the LATEST message time, not the time of the latest
-- message. The two differ: a message that the durable input queue accepts
-- keeps the time the user COMPOSED it, which is what the transcript labels
-- "Sent:", and an item can wait in a paused queue for an hour before it takes
-- its seq. Reading the highest-seq row's time would then report a session that
-- just ran as an hour stale, and sort it to the bottom of the resume picker.
--
-- MAX scans this agent's rows instead of taking one row through the
-- messages(agent_id, seq) unique index. That cost is deliberate: this query
-- serves the resume dialog, which opens on a click, and correct ordering is
-- worth more there than one index seek.
--
-- The COALESCE is not only a fallback for a session that never received a
-- message: it makes the column NOT NULL, which is what the generated scan
-- needs -- sqlc types a bare correlated subquery as the non-null SQLiteTime,
-- whose Scan has no branch for a NULL and would fail the whole query on the
-- first message-less row.
-- name: ListSessionsForResume :many
SELECT CAST(CASE WHEN a.agent_session_id <> '' THEN a.agent_session_id ELSE a.pending_resume_session_id END AS TEXT) AS agent_session_id,
       a.resume_handle,
       a.title,
       a.closed_at,
       COALESCE(
         (SELECT MAX(m.created_at) FROM messages m WHERE m.agent_id = a.id),
         a.created_at
       ) AS last_activity
FROM agents a
WHERE a.agent_provider = ?
  AND (a.working_dir = ? OR a.closed_at IS NULL)
  AND (a.agent_session_id <> '' OR a.resume_handle <> '' OR (a.closed_at IS NULL AND a.pending_resume_session_id <> ''))
  AND a.parent_agent_id IS NULL
ORDER BY last_activity DESC;

-- GetChildAgentByProviderKey finds the child before its registry row exists.
-- The final predicate permits the partial unique index.
-- name: GetChildAgentByProviderKey :one
SELECT * FROM agents WHERE parent_agent_id = ? AND provider_child_key = ? AND provider_child_key <> '';

-- AttachChildSpawnSpan records the first native span after the child key is known.
-- name: AttachChildSpawnSpan :execrows
UPDATE agents SET spawn_span_id = sqlc.arg(spawn_span_id)
WHERE id = sqlc.arg(id)
  AND parent_agent_id = sqlc.arg(parent_agent_id)
  AND provider_child_key = sqlc.arg(provider_child_key)
  AND provider_child_key <> ''
  AND spawn_span_id = '';

-- AdoptChildProviderKey associates the first native key with a span-owned child.
-- name: AdoptChildProviderKey :execrows
UPDATE agents SET provider_child_key = sqlc.arg(provider_child_key)
WHERE id = sqlc.arg(id) AND parent_agent_id = sqlc.arg(parent_agent_id)
  AND provider_child_key = '';

-- GetRootAgentSessionID validates that id is a root agent and reads its native session ID.
-- name: GetRootAgentSessionID :one
SELECT agent_session_id FROM agents WHERE id = ? AND parent_agent_id IS NULL;

-- GetAgentProvider reads only the provider column so attachment validation on
-- registerAgentGuardedByID handlers skips options and option_groups JSON blobs.
-- name: GetAgentProvider :one
SELECT agent_provider FROM agents WHERE id = ?;

-- ListOpenAgentsForSearch returns the minimal metadata needed by
-- SearchAgentMessages across all open agents.
-- name: ListOpenAgentsForSearch :many
SELECT id, title, agent_provider FROM agents WHERE closed_at IS NULL ORDER BY created_at DESC;

-- ListOpenAgentsForSearchByIDs returns the minimal metadata needed by
-- SearchAgentMessages for an explicit set of open agent IDs.
-- name: ListOpenAgentsForSearchByIDs :many
SELECT id, title, agent_provider FROM agents WHERE id IN (sqlc.slice('ids')) AND closed_at IS NULL ORDER BY created_at DESC;

-- ListDescendantAgentIDsByParentIDs walks parent_agent_id down from a batch of
-- root or intermediate agent IDs in a single recursive query.
-- name: ListDescendantAgentIDsByParentIDs :many
WITH RECURSIVE descendants AS (
    SELECT a.id AS id FROM agents a WHERE a.parent_agent_id IS NOT NULL AND a.parent_agent_id IN (sqlc.slice('parent_ids'))
    UNION
    SELECT a.id AS id FROM agents a JOIN descendants ON a.parent_agent_id = descendants.id
)
SELECT descendants.id FROM descendants;

-- ListAgentsBySpawnedBy returns all open agents opened or forked by the given
-- calling agent tab. Repeating spawned_by_agent_id <> '' lets SQLite use
-- idx_agents_spawned_by.
-- name: ListAgentsBySpawnedBy :many
SELECT * FROM agents
WHERE spawned_by_agent_id = ?
  AND spawned_by_agent_id <> ''
  AND closed_at IS NULL
ORDER BY created_at ASC, id ASC;

-- name: SetPendingFork :exec
UPDATE agents SET pending_fork_handle = ?, pending_fork_seq = ? WHERE id = ?;

-- A later tab can advance the native conversation even after it closes.
-- name: HasNewerSessionOwner :one
SELECT EXISTS (
    SELECT 1 FROM agents a JOIN agents src ON src.id = sqlc.arg(source_id)
    WHERE a.agent_provider = src.agent_provider AND a.parent_agent_id IS NULL
      AND a.id <> src.id
      AND (a.closed_at IS NULL OR a.rowid > src.rowid)
      AND (a.agent_session_id = src.agent_session_id AND src.agent_session_id <> ''
           OR a.resume_handle <> '' AND a.resume_handle = sqlc.arg(handle)
           OR a.pending_resume_session_id <> '' AND (
               a.pending_resume_session_id = sqlc.arg(handle)
               OR a.selected_file_session_id <> '' AND a.selected_file_session_id = sqlc.arg(handle)
               OR src.agent_session_id <> '' AND src.agent_session_id IN (a.selected_file_session_id, a.pending_resume_session_id))
           OR a.agent_session_id <> '' AND a.agent_session_id = sqlc.arg(handle))
) AS newer;

-- name: SetAgentPredecessor :execrows
UPDATE agents SET replaces_agent_id = ?, attempt_number = ?
WHERE id = ? AND closed_at IS NULL;

-- name: SetAgentSuccessor :execrows
UPDATE agents SET replaced_by_agent_id = ?
WHERE id = ? AND replaced_by_agent_id = '';

-- name: SetAgentAttemptOrigin :execrows
UPDATE agents
SET replaces_agent_id = sqlc.arg(source_id), attempt_number = sqlc.arg(attempt_number)
WHERE id = sqlc.arg(successor_id) AND replaces_agent_id = '';

-- name: SetAgentAttemptSuccessor :execrows
UPDATE agents
SET replaced_by_agent_id = sqlc.arg(successor_id)
WHERE id = sqlc.arg(source_id) AND replaced_by_agent_id = '';

-- name: ListFailoverAgentAncestry :many
SELECT agents.id, agents.opened_by_agents
FROM agents
JOIN tab_creations c ON c.tab_id = agents.id AND c.tab_type = sqlc.arg(tab_type)
WHERE c.user_id = sqlc.arg(owner_user_id) AND c.worker_id = sqlc.arg(worker_id)
    AND agents.closed_at IS NULL AND agents.parent_agent_id IS NULL;

-- name: RewriteFailoverAgentAncestry :exec
UPDATE agents SET opened_by_agents = sqlc.arg(opened_by_agents) WHERE id = sqlc.arg(id);

-- name: ListFailoverTerminalAncestry :many
SELECT terminals.id, terminals.opened_by_agents
FROM terminals
JOIN tab_creations c ON c.tab_id = terminals.id AND c.tab_type = sqlc.arg(tab_type)
WHERE c.user_id = sqlc.arg(owner_user_id) AND c.worker_id = sqlc.arg(worker_id)
    AND terminals.closed_at IS NULL;

-- name: RewriteFailoverTerminalAncestry :exec
UPDATE terminals SET opened_by_agents = sqlc.arg(opened_by_agents) WHERE id = sqlc.arg(id);
