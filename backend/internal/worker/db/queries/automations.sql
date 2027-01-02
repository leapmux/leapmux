-- InsertAutomation stores a new Automation, before the Hub has its workspace.
-- name: InsertAutomation :exec
INSERT INTO automations (
    id, owner_user_id, hub_url, workspace_id, workspace_state, spec, created_by,
    ancestors, agents, news, news_by, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(owner_user_id), sqlc.arg(hub_url), sqlc.arg(workspace_id),
    sqlc.arg(workspace_state), sqlc.arg(spec), sqlc.arg(created_by),
    sqlc.arg(ancestors), sqlc.arg(agents), sqlc.narg(news), sqlc.arg(news_by),
    sqlc.arg(created_at), sqlc.arg(created_at)
);

-- KeepReplacedAutomationSpec keeps the version before a change by an agent, and the one after it.
-- name: KeepReplacedAutomationSpec :exec
INSERT INTO automation_replaced_specs (
    automation_id, spec, was_paused, was_deleted, next_spec, next_paused, next_deleted, replaced_by, replaced_at
) VALUES (
    sqlc.arg(automation_id), sqlc.arg(spec), sqlc.arg(was_paused), sqlc.arg(was_deleted),
    sqlc.arg(next_spec), sqlc.arg(next_paused), sqlc.arg(next_deleted), sqlc.arg(replaced_by), sqlc.arg(replaced_at)
);

-- ListReplacedAutomationSpecs lists the newest changes by agents, the newest one first, and always the oldest one: its
-- version is the last one that the user knows. The number of a version counts from the oldest one.
-- name: ListReplacedAutomationSpecs :many
SELECT sqlc.embed(v), (
    SELECT COUNT(*) FROM automation_replaced_specs AS o WHERE o.automation_id = v.automation_id AND o.sequence <= v.sequence
) AS number
FROM automation_replaced_specs AS v
WHERE v.automation_id = sqlc.arg(automation_id) AND (
    v.sequence IN (
        SELECT n.sequence FROM automation_replaced_specs AS n WHERE n.automation_id = sqlc.arg(automation_id)
        ORDER BY n.sequence DESC LIMIT sqlc.arg(newest)
    ) OR v.sequence = (
        SELECT MIN(f.sequence) FROM automation_replaced_specs AS f WHERE f.automation_id = sqlc.arg(automation_id)
    )
)
ORDER BY v.sequence DESC;

-- GetReplacedAutomationSpec gives the version with a number. The caller states how many versions are older.
-- name: GetReplacedAutomationSpec :one
SELECT * FROM automation_replaced_specs
WHERE automation_id = sqlc.arg(automation_id)
ORDER BY sequence LIMIT 1 OFFSET sqlc.arg(older);

-- ListReplacedAutomationSpecsPage lists a page of earlier versions of an Automation, the newest first.
-- name: ListReplacedAutomationSpecsPage :many
SELECT * FROM automation_replaced_specs
WHERE automation_id = sqlc.arg(automation_id)
ORDER BY sequence DESC
LIMIT sqlc.arg(page_size) OFFSET sqlc.arg(skipped);

-- SetAutomationNews sets what Needs Attention says about the change of an agent.
-- name: SetAutomationNews :exec
UPDATE automations SET news = sqlc.arg(news), news_by = sqlc.arg(news_by) WHERE id = sqlc.arg(id);

-- name: SnoozeAutomationEntry :exec
INSERT INTO automation_snoozes (automation_id, entry, snoozed_until)
VALUES (sqlc.arg(automation_id), sqlc.arg(entry), sqlc.arg(snoozed_until))
ON CONFLICT (automation_id, entry) DO UPDATE SET snoozed_until = excluded.snoozed_until;

-- name: UpsertAutomationEvent :exec
INSERT INTO automation_events (
    automation_id, event_id, next_due_at, planned_at, solved_after_run, failures, failing_since, failure
) VALUES (
    sqlc.arg(automation_id), sqlc.arg(event_id), sqlc.arg(next_due_at), sqlc.narg(planned_at),
    sqlc.narg(solved_after_run), sqlc.arg(failures), sqlc.narg(failing_since), sqlc.arg(failure)
)
ON CONFLICT (automation_id, event_id) DO UPDATE SET
    next_due_at = excluded.next_due_at,
    planned_at = excluded.planned_at,
    solved_after_run = excluded.solved_after_run,
    failures = excluded.failures,
    failing_since = excluded.failing_since,
    failure = excluded.failure;

-- InsertAutomationRun stores a run at its start, with its cause and with the IDs of its agent and of its
-- first input. The other columns get their values while the run works and at its end.
-- name: InsertAutomationRun :exec
INSERT INTO automation_runs (
    id, automation_id, event_id, status, title, planned_at, exit_code, cause_text, agent_id, input_id, terminal_id, terminal_command, terminal_shell,
    notify_when_done, tidies_memory, caused_by, started_at
) VALUES (
    sqlc.arg(id), sqlc.arg(automation_id), sqlc.arg(event_id), sqlc.arg(status), sqlc.arg(title),
    sqlc.narg(planned_at), sqlc.narg(exit_code), sqlc.arg(cause_text), sqlc.arg(agent_id), sqlc.arg(input_id),
    sqlc.arg(terminal_id), sqlc.arg(terminal_command), sqlc.arg(terminal_shell),
    sqlc.arg(notify_when_done), sqlc.arg(tidies_memory), sqlc.arg(caused_by), sqlc.arg(started_at)
);

-- SetAutomationRunBranch stores the name of the branch that a run creates, or '' for a run without a new branch.
-- name: SetAutomationRunBranch :exec
UPDATE automation_runs SET branch = sqlc.arg(branch) WHERE id = sqlc.arg(id);

-- InsertAutomationLine stores a line of the list that says why an event started no run. It is over from the start.
-- name: InsertAutomationLine :exec
INSERT INTO automation_runs (
    id, automation_id, event_id, status, title, planned_at, exit_code, cause_text, failure, notice,
    notify_when_done, started_at, ended_at, released_at, cleaned_at
) VALUES (
    sqlc.arg(id), sqlc.arg(automation_id), sqlc.arg(event_id), sqlc.arg(status), sqlc.arg(title),
    sqlc.narg(planned_at), sqlc.narg(exit_code), sqlc.arg(cause_text), sqlc.arg(failure), sqlc.arg(notice),
    FALSE, sqlc.arg(at), sqlc.arg(at), sqlc.arg(at), sqlc.arg(at)
);

-- UpdateConditionLine stores the newest answer of the condition in the line of a problem that is still there.
-- name: UpdateConditionLine :exec
UPDATE automation_runs
SET status = sqlc.arg(status), exit_code = sqlc.narg(exit_code), cause_text = sqlc.arg(cause_text),
    failure = sqlc.arg(failure), ended_at = sqlc.arg(at)
WHERE id = sqlc.arg(id);

-- GetNewestLineOfEvent returns the newest run of an event, or its newest line without a run.
-- name: GetNewestLineOfEvent :one
SELECT * FROM automation_runs
WHERE automation_id = sqlc.arg(automation_id) AND event_id = sqlc.arg(event_id)
ORDER BY sequence DESC LIMIT 1;

-- GetNewestSequence returns the number of the newest line of an Automation, also of a line without a run, or 0. Only
-- later runs count for "3 runs did not solve it" and for "3 failed runs in a row".
-- name: GetNewestSequence :one
SELECT CAST(COALESCE(MAX(sequence), 0) AS INTEGER) FROM automation_runs WHERE automation_id = ?;

-- GetRunOfInput returns the run of an Automation whose own agent got an input with this ID. The input can wait in the
-- queue, somebody can have removed it, or the agent took it.
-- name: GetRunOfInput :one
SELECT r.* FROM automation_runs AS r
WHERE r.automation_id = sqlc.arg(automation_id) AND r.agent_id <> '' AND r.agent_id IN (
    SELECT i.agent_id FROM agent_input_queue_items AS i WHERE i.id = sqlc.arg(input_id)
    UNION ALL
    SELECT d.agent_id FROM agent_input_queue_removed AS d WHERE d.id = sqlc.arg(input_id)
    UNION ALL
    SELECT m.agent_id FROM messages AS m WHERE m.id = sqlc.arg(input_id)
)
LIMIT 1;

-- GetRunOfTab returns the run that owns a tab. A run owns its main terminal or agent tab
-- and each tab that has its agent among its openers. The list of the openers is
-- complete, so one look covers every depth. The own agent of a run has no opener, so a tab belongs to
-- at most one run.
--
-- The path goes through the whole list, because json_extract(o.value, '$.id') fails for an element
-- that is a plain string. A line without a run has no agent, so it owns no tab.
-- name: GetRunOfTab :one
SELECT * FROM automation_runs
WHERE tab_id IN (
    SELECT CAST(sqlc.arg(tab_id) AS TEXT)
    UNION ALL
    SELECT json_extract(a.opened_by_agents, o.fullkey || '.id')
    FROM agents AS a, json_each(a.opened_by_agents) AS o WHERE a.id = sqlc.arg(tab_id)
    UNION ALL
    SELECT json_extract(t.opened_by_agents, o.fullkey || '.id')
    FROM terminals AS t, json_each(t.opened_by_agents) AS o WHERE t.id = sqlc.arg(tab_id)
) AND tab_id <> ''
LIMIT 1;

-- ReplaceOwnAgentOfRun gives a run another own agent.
-- name: ReplaceOwnAgentOfRun :exec
UPDATE automation_runs SET agent_id = sqlc.arg(agent_id), folders = sqlc.arg(folders) WHERE id = sqlc.arg(id);

-- ReplaceOpenerOfAgents puts another agent in the place of a closed one in the openers of each agent. A list has an agent at
-- most once. The path goes through the whole list for the reason of GetRunOfTab.
-- name: ReplaceOpenerOfAgents :exec
UPDATE agents SET opened_by_agents = json_set(opened_by_agents, (
    SELECT o.fullkey || '.id' FROM json_each(agents.opened_by_agents) AS o
    WHERE json_extract(agents.opened_by_agents, o.fullkey || '.id') = CAST(sqlc.arg(closed_agent_id) AS TEXT)
  ), CAST(sqlc.arg(agent_id) AS TEXT))
WHERE EXISTS (
  SELECT 1 FROM json_each(agents.opened_by_agents) AS o
  WHERE json_extract(agents.opened_by_agents, o.fullkey || '.id') = CAST(sqlc.arg(closed_agent_id) AS TEXT)
);

-- ReplaceOpenerOfTerminals is ReplaceOpenerOfAgents for the terminals.
-- name: ReplaceOpenerOfTerminals :exec
UPDATE terminals SET opened_by_agents = json_set(opened_by_agents, (
    SELECT o.fullkey || '.id' FROM json_each(terminals.opened_by_agents) AS o
    WHERE json_extract(terminals.opened_by_agents, o.fullkey || '.id') = CAST(sqlc.arg(closed_agent_id) AS TEXT)
  ), CAST(sqlc.arg(agent_id) AS TEXT))
WHERE EXISTS (
  SELECT 1 FROM json_each(terminals.opened_by_agents) AS o
  WHERE json_extract(terminals.opened_by_agents, o.fullkey || '.id') = CAST(sqlc.arg(closed_agent_id) AS TEXT)
);

-- SetOpenersOfAgent stores the agents that stand behind an agent.
-- name: SetOpenersOfAgent :exec
UPDATE agents SET opened_by_agents = sqlc.arg(opened_by_agents) WHERE id = sqlc.arg(id);

-- ListWorkspacesOfRunTabs gives the workspace of the Automation for each main tab of a run.
-- name: ListWorkspacesOfRunTabs :many
SELECT r.tab_id, a.workspace_id FROM automation_runs AS r
JOIN automations AS a ON a.id = r.automation_id
WHERE r.tab_id <> '' AND r.tab_id IN (sqlc.slice('ids'));

-- Store the command and its authors from the same version as the folder used to open the tab.
-- name: SetAutomationRunLaunch :exec
UPDATE automation_runs SET agents = sqlc.arg(agents), terminal_command = sqlc.arg(terminal_command),
    terminal_shell = sqlc.arg(terminal_shell) WHERE id = sqlc.arg(id);

-- GetStatedRunOfTab returns the run that another Worker stated at the creation of a tab, or the run of a deleted
-- Automation. The tab is an agent or a terminal.
-- name: GetStatedRunOfTab :one
SELECT opened_by_run FROM agents WHERE agents.id = sqlc.arg(tab_id) AND opened_by_run IS NOT NULL
UNION ALL
SELECT opened_by_run FROM terminals WHERE terminals.id = sqlc.arg(tab_id) AND opened_by_run IS NOT NULL
LIMIT 1;

-- KeepRunOfAgent keeps the run of an agent in its row, before the rows of the run go.
-- name: KeepRunOfAgent :exec
UPDATE agents SET opened_by_run = sqlc.arg(run) WHERE id = sqlc.arg(id);

-- KeepRunOfTerminal is KeepRunOfAgent for a terminal.
-- name: KeepRunOfTerminal :exec
UPDATE terminals SET opened_by_run = sqlc.arg(run) WHERE id = sqlc.arg(id);

-- name: GetAutomation :one
SELECT * FROM automations WHERE id = ?;

-- ListAutomationsOfOwner lists the Automations that this Worker runs now: the ones of its present owner at its present
-- Hub. The entry of a deleted Automation is not there.
-- name: ListAutomationsOfOwner :many
SELECT * FROM automations
WHERE owner_user_id = sqlc.arg(owner_user_id) AND hub_url = sqlc.arg(hub_url) AND workspace_state <> sqlc.arg(deleted)
ORDER BY id;

-- ListShownAutomations is ListAutomationsOfOwner with the entry of each deleted Automation.
-- name: ListShownAutomations :many
SELECT * FROM automations
WHERE owner_user_id = sqlc.arg(owner_user_id) AND hub_url = sqlc.arg(hub_url)
ORDER BY id;

-- SetAutomationSpec stores a new version of an Automation. It changes no row when somebody changed the Automation since the
-- caller read it.
-- name: SetAutomationSpec :execrows
UPDATE automations
SET spec = sqlc.arg(spec), agents = sqlc.arg(agents), revision = revision + 1, updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND revision = sqlc.arg(expected_revision);

-- BeginAutomationDeletion begins a deletion, or adds the scratch folders to one that began already. The entry of the
-- Automation is another one from now on, so the revision is another one also.
-- name: BeginAutomationDeletion :exec
UPDATE automations
SET revision = revision + (workspace_state <> sqlc.arg(deleting)),
    deleted_runs = CASE WHEN workspace_state = sqlc.arg(deleting) THEN deleted_runs ELSE (
        SELECT COUNT(*) FROM automation_runs AS r WHERE r.automation_id = automations.id AND r.tab_id <> ''
    ) END,
    workspace_state = sqlc.arg(deleting),
    delete_scratch = delete_scratch OR CAST(sqlc.arg(delete_scratch) AS BOOLEAN), updated_at = sqlc.arg(at)
WHERE automations.id = sqlc.arg(id);

-- ReviveAutomation gives a deleted Automation back, with a new workspace that the Hub does not have yet.
-- name: ReviveAutomation :execrows
UPDATE automations
SET workspace_id = sqlc.arg(workspace_id), workspace_state = sqlc.arg(creating), spec = sqlc.arg(spec), agents = sqlc.arg(agents),
    pause_reason = sqlc.narg(pause_reason), deleted_runs = 0, revision = revision + 1, updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND workspace_state = sqlc.arg(deleted) AND revision = sqlc.arg(expected_revision);

-- LeaveDeletedAutomation leaves only the entry of a deleted Automation: its row and its earlier versions. The caller
-- deletes the rest of it in the same transaction. The pause stays, because it belongs to the version.
-- name: LeaveDeletedAutomation :exec
UPDATE automations
SET workspace_state = sqlc.arg(deleted), condition_failing_since = NULL, condition_failure = '', delete_scratch = FALSE
WHERE id = sqlc.arg(id);

-- name: DeleteAutomationRuns :exec
DELETE FROM automation_runs WHERE automation_id = ?;

-- name: DeleteAutomationEvents :exec
DELETE FROM automation_events WHERE automation_id = ?;

-- name: DeleteAutomationSnoozes :exec
DELETE FROM automation_snoozes WHERE automation_id = ?;

-- DeleteAutomation deletes an Automation with its events, its runs, its snoozes, and its earlier versions.
-- name: DeleteAutomation :exec
DELETE FROM automations WHERE id = ?;

-- name: CountReplacedAutomationSpecs :one
SELECT COUNT(*) FROM automation_replaced_specs WHERE automation_id = ?;

-- name: DeleteReplacedAutomationSpecs :exec
DELETE FROM automation_replaced_specs WHERE automation_id = ?;

-- name: ClearAutomationNews :exec
UPDATE automations SET news = NULL, news_by = NULL WHERE id = ?;

-- ListAutomationSnoozes lists the entries that the user hides now.
-- name: ListAutomationSnoozes :many
SELECT entry, snoozed_until FROM automation_snoozes
WHERE automation_id = sqlc.arg(automation_id) AND snoozed_until > sqlc.arg(now)
ORDER BY entry;

-- ListAutomationRuns lists the runs of an Automation and its lines without a run, the newest first, from the one before a
-- number on.
-- name: ListAutomationRuns :many
SELECT * FROM automation_runs
WHERE automation_id = sqlc.arg(automation_id) AND sequence < sqlc.arg(before)
ORDER BY sequence DESC LIMIT sqlc.arg(runs);

-- ListOpenRunTabIDsAmong returns the open run tabs among these IDs.
-- name: ListOpenRunTabIDsAmong :many
SELECT a.id FROM agents AS a WHERE a.closed_at IS NULL AND a.id IN (sqlc.slice('ids'))
UNION ALL SELECT t.id FROM terminals AS t WHERE t.closed_at IS NULL AND t.id IN (sqlc.slice('terminal_ids'));

-- name: ListTerminalRunStarts :many
SELECT terminal_id, started_at FROM automation_runs
WHERE tab_id <> '' AND tab_id IN (sqlc.slice('ids')) AND terminal_id <> '';

-- name: GetTerminalRunState :one
SELECT closed_at, workspace_archived, startup_error FROM terminals WHERE id = ?;

-- name: StoreRunCommandExit :exec
UPDATE automation_runs SET command_exit_code = sqlc.arg(command_exit_code) WHERE id = sqlc.arg(id);

-- ListOpenAgentIDsOfAutomation is ListOpenAgentIDsOfRun for every run of an Automation. It starts from the open agents,
-- because there are far more old runs. The "+" lets SQLite find the run by its agent, and not through each run of the
-- Automation.
-- name: ListOpenAgentIDsOfAutomation :many
SELECT a.id FROM agents AS a
WHERE a.closed_at IS NULL AND EXISTS (
  SELECT 1 FROM automation_runs AS r
  WHERE +r.automation_id = sqlc.arg(automation_id) AND r.agent_id <> '' AND r.agent_id IN (
    SELECT a.id
    UNION ALL
    SELECT json_extract(a.opened_by_agents, o.fullkey || '.id') FROM json_each(a.opened_by_agents) AS o
  )
)
ORDER BY a.id;

-- ListOpenTerminalIDsOfAutomation is ListOpenTerminalIDsOfRun for every run of an Automation.
-- name: ListOpenTerminalIDsOfAutomation :many
SELECT t.id FROM terminals AS t
WHERE t.closed_at IS NULL AND EXISTS (
  SELECT 1 FROM automation_runs AS r
  WHERE +r.automation_id = sqlc.arg(automation_id) AND r.tab_id <> '' AND r.tab_id IN (
    SELECT t.id UNION ALL
    SELECT json_extract(t.opened_by_agents, o.fullkey || '.id') FROM json_each(t.opened_by_agents) AS o
  )
)
ORDER BY t.id;

-- ListFoldersOfAutomation gives the folders of each run that has one, with the own agent of the run.
-- name: ListFoldersOfAutomation :many
SELECT tab_id, folders FROM automation_runs WHERE automation_id = ? AND folders <> '[]' ORDER BY sequence;

-- CountScratchFoldersOfAutomation counts the scratch folders of the runs of an Automation that still exist.
-- name: CountScratchFoldersOfAutomation :one
SELECT COUNT(*) FROM scratch_folders AS s
JOIN automations AS a ON a.owner_user_id = s.owner_user_id
WHERE a.id = sqlc.arg(automation_id) AND s.scratch_id IN (
  SELECT json_extract(r.folders, f.fullkey || '.scratch')
  FROM automation_runs AS r, json_each(r.folders) AS f
  WHERE r.automation_id = a.id AND r.folders <> '[]'
);

-- ListAutomationEventsOfOwner lists the events of the same Automations.
-- name: ListAutomationEventsOfOwner :many
SELECT e.* FROM automation_events AS e
JOIN automations AS a ON a.id = e.automation_id
WHERE a.owner_user_id = sqlc.arg(owner_user_id) AND a.hub_url = sqlc.arg(hub_url) AND a.workspace_state <> sqlc.arg(deleted)
ORDER BY e.automation_id, e.event_id;

-- name: ListAutomationEvents :many
SELECT * FROM automation_events WHERE automation_id = ? ORDER BY event_id;

-- name: GetAutomationEvent :one
SELECT * FROM automation_events WHERE automation_id = sqlc.arg(automation_id) AND event_id = sqlc.arg(event_id);

-- name: DeleteAutomationEvent :exec
DELETE FROM automation_events WHERE automation_id = sqlc.arg(automation_id) AND event_id = sqlc.arg(event_id);

-- name: GetAutomationRun :one
SELECT * FROM automation_runs WHERE id = ?;

-- name: SetAutomationRunFolders :exec
UPDATE automation_runs SET folders = sqlc.arg(folders) WHERE id = sqlc.arg(id);

-- ListOpenAgentIDsOfRun lists the open agents of a run: its own agent, and each one that has it among its
-- openers. A subagent is not there, because it has no opener.
-- name: ListOpenAgentIDsOfRun :many
SELECT a.id FROM agents AS a
JOIN automation_runs AS r ON r.id = sqlc.arg(run_id)
WHERE a.closed_at IS NULL AND r.agent_id <> ''
  AND (a.id = r.agent_id OR EXISTS (
    SELECT 1 FROM json_each(a.opened_by_agents) AS o
    WHERE json_extract(a.opened_by_agents, o.fullkey || '.id') = r.agent_id
  ))
ORDER BY a.id;

-- ListRunsOfAgents gives, for each agent of the list that belongs to a run, what decides who hears of its end. An agent
-- belongs to a run as in GetRunOfTab.
-- name: ListRunsOfAgents :many
SELECT a.id AS tab_id, r.agent_id AS own_agent_id, r.notify_when_done, r.user_input_at, r.started_at
FROM agents AS a
JOIN automation_runs AS r ON r.agent_id IN (
    SELECT a.id
    UNION ALL
    SELECT json_extract(a.opened_by_agents, o.fullkey || '.id') FROM json_each(a.opened_by_agents) AS o
  ) AND r.agent_id <> ''
WHERE a.id IN (sqlc.slice('ids'));

-- RecordUserInputOfRun stores the first input of the user to an agent of a run.
-- name: RecordUserInputOfRun :exec
UPDATE automation_runs SET user_input_at = COALESCE(user_input_at, sqlc.arg(at)) WHERE id = sqlc.arg(id);

-- ContinueAutomationRun makes a run work again whose programs are closed. It changes no row for a run with
-- an open program, and for one of an Automation that the user deletes.
-- name: ContinueAutomationRun :execrows
UPDATE automation_runs
SET status = sqlc.arg(working), ended_at = NULL, released_at = NULL, alert = NULL, failure = '',
    user_input_at = COALESCE(user_input_at, sqlc.arg(at))
WHERE automation_runs.id = sqlc.arg(id)
  AND released_at IS NOT NULL
  AND NOT EXISTS (
    SELECT 1 FROM automations AS a WHERE a.id = automation_runs.automation_id AND a.workspace_state = sqlc.arg(deleting)
  );

-- ListHeldAgentsOfRun lists the open agents of a run whose queue still has the pause RUN_ENDED.
-- name: ListHeldAgentsOfRun :many
SELECT q.agent_id FROM agent_input_queue_state AS q
JOIN agents AS a ON a.id = q.agent_id
JOIN automation_runs AS r ON r.id = sqlc.arg(run_id)
WHERE q.pause_owner = sqlc.arg(run_ended) AND a.closed_at IS NULL
  AND (a.id = r.agent_id OR EXISTS (
    SELECT 1 FROM json_each(a.opened_by_agents) AS o
    WHERE json_extract(a.opened_by_agents, o.fullkey || '.id') = r.agent_id
  ))
ORDER BY q.agent_id;

-- ListOpenRuns lists every run that did not close its programs, the oldest first: the ones that start or work, and the
-- ended ones with an open program. SQLite cannot know how few there are, and it would read every old run. So the query
-- says which index has them.
-- name: ListOpenRuns :many
SELECT * FROM automation_runs INDEXED BY idx_automation_runs_open WHERE released_at IS NULL AND tab_id <> '' ORDER BY sequence;

-- ListOpenRunsOfAutomation is ListOpenRuns for one Automation.
-- name: ListOpenRunsOfAutomation :many
SELECT * FROM automation_runs INDEXED BY idx_automation_runs_open
WHERE automation_id = sqlc.arg(automation_id) AND released_at IS NULL AND tab_id <> ''
ORDER BY sequence;

-- ListAgentIDsOfRun lists the agents of a run as ListOpenAgentIDsOfRun does, and also the closed ones.
-- name: ListAgentIDsOfRun :many
SELECT a.id FROM agents AS a
JOIN automation_runs AS r ON r.id = sqlc.arg(run_id)
WHERE r.agent_id <> ''
  AND (a.id = r.agent_id OR EXISTS (
    SELECT 1 FROM json_each(a.opened_by_agents) AS o
    WHERE json_extract(a.opened_by_agents, o.fullkey || '.id') = r.agent_id
  ))
ORDER BY a.id;

-- ListOpenTerminalIDsOfRun lists the main terminal of a run or the terminals its agents opened, while open.
-- name: ListOpenTerminalIDsOfRun :many
SELECT t.id FROM terminals AS t
JOIN automation_runs AS r ON r.id = sqlc.arg(run_id)
WHERE t.closed_at IS NULL AND (t.id = r.terminal_id OR (r.agent_id <> ''
  AND EXISTS (
    SELECT 1 FROM json_each(t.opened_by_agents) AS o
    WHERE json_extract(t.opened_by_agents, o.fullkey || '.id') = r.agent_id
  )))
ORDER BY t.id;

-- ListEndedRunsToHold lists the ended runs with closed programs that a stop of the Worker left without their last
-- step: an open agent of the run has a queue without the pause RUN_ENDED, or a queue with an input that only the
-- Automation or a planned retry put there. It starts from the open agents, because there are far more old runs.
-- name: ListEndedRunsToHold :many
WITH loose AS (
  SELECT a.id, a.opened_by_agents FROM agents AS a
  LEFT JOIN agent_input_queue_state AS q ON q.agent_id = a.id
  WHERE a.closed_at IS NULL AND (q.pause_owner IS NOT sqlc.arg(run_ended) OR EXISTS (
    SELECT 1 FROM agent_input_queue_items AS i WHERE i.agent_id = a.id AND i.kind IN (sqlc.slice('kinds'))
  ))
)
SELECT r.* FROM automation_runs AS r
WHERE r.released_at IS NOT NULL AND r.agent_id <> '' AND r.agent_id IN (
  SELECT loose.id FROM loose
  UNION ALL
  SELECT json_extract(loose.opened_by_agents, o.fullkey || '.id') FROM loose, json_each(loose.opened_by_agents) AS o
)
ORDER BY r.sequence;

-- SetAutomationRunWorking makes a run work: one that starts, or an ended one with an open program, which loses its end.
-- It changes no row for a run with closed programs, because only an input of the user continues that one.
-- name: SetAutomationRunWorking :execrows
UPDATE automation_runs SET status = sqlc.arg(working), ended_at = NULL
WHERE id = sqlc.arg(id) AND released_at IS NULL;

-- FinishAutomationRun stores the finish of a run. Its programs stay open while released_at is NULL.
-- name: FinishAutomationRun :execrows
UPDATE automation_runs
SET status = sqlc.arg(finished), ended_at = sqlc.arg(ended_at), released_at = sqlc.narg(released_at),
    last_reply = sqlc.arg(last_reply), added_lines = sqlc.arg(added_lines), deleted_lines = sqlc.arg(deleted_lines)
WHERE id = sqlc.arg(id) AND ended_at IS NULL;

-- EndAutomationRun stores each other end of a run. Its programs close.
-- name: EndAutomationRun :execrows
UPDATE automation_runs
SET status = sqlc.arg(status), ended_at = sqlc.arg(at), released_at = sqlc.arg(at),
    failure = sqlc.arg(failure), alert = sqlc.narg(alert)
WHERE id = sqlc.arg(id) AND ended_at IS NULL;

-- ReleaseAutomationRun closes the programs of a run that ended before. The run keeps its end.
-- name: ReleaseAutomationRun :execrows
UPDATE automation_runs SET released_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND ended_at IS NOT NULL AND released_at IS NULL;

-- SetAutomationRunResult stores what the last turn of a run left. The end of the run is stored before, because its
-- programs stop only afterwards.
-- name: SetAutomationRunResult :exec
UPDATE automation_runs
SET last_reply = sqlc.arg(last_reply), added_lines = sqlc.arg(added_lines), deleted_lines = sqlc.arg(deleted_lines)
WHERE id = sqlc.arg(id);

-- AddAutomationRunNotice adds a sentence to the notice of a run. It changes no row when the notice has the sentence
-- already, because a program can report the same thing again.
-- name: AddAutomationRunNotice :execrows
UPDATE automation_runs
SET notice = CASE WHEN notice = '' THEN CAST(sqlc.arg(sentence) AS TEXT) ELSE notice || ' ' || CAST(sqlc.arg(sentence) AS TEXT) END
WHERE id = sqlc.arg(id) AND instr(notice, CAST(sqlc.arg(sentence) AS TEXT)) = 0;

-- SetNextLookOfCheck stores when a check looks again. It changes nothing for a time and for an event that does not
-- exist any more.
-- name: SetNextLookOfCheck :exec
UPDATE automation_events SET next_due_at = sqlc.arg(next_due_at)
WHERE automation_id = sqlc.arg(automation_id) AND event_id = sqlc.arg(event_id) AND planned_at IS NULL;

-- ListNewestEndedRuns gives the states of the newest ended runs of an Automation since its last Resume. A line without
-- a run is not there.
-- name: ListNewestEndedRuns :many
SELECT r.status FROM automation_runs AS r
JOIN automations AS a ON a.id = r.automation_id
WHERE r.automation_id = sqlc.arg(automation_id) AND r.tab_id <> '' AND r.ended_at IS NOT NULL
  AND r.sequence > a.resumed_after_run
ORDER BY r.sequence DESC LIMIT sqlc.arg(runs);

-- ListUnsolvedEnds gives the ends of the runs that did not solve the problem of a check, the oldest first: its runs
-- after a number that ended. A line without a run is not there.
-- name: ListUnsolvedEnds :many
SELECT ended_at FROM automation_runs
WHERE automation_id = sqlc.arg(automation_id) AND event_id = sqlc.arg(event_id) AND tab_id <> ''
  AND ended_at IS NOT NULL AND sequence > sqlc.arg(solved_after_run)
ORDER BY ended_at, sequence;

-- PauseAutomation pauses an active Automation. It changes no row for a paused one, so the first reason stays, with two
-- exceptions: each other reason takes the place of of_archive, and with replaces_reason, this one takes the place of each.
-- name: PauseAutomation :execrows
UPDATE automations SET pause_reason = sqlc.arg(reason), revision = revision + 1, updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND (pause_reason IS NULL OR
  (pause_reason <> sqlc.arg(reason) AND (pause_reason = sqlc.arg(of_archive) OR CAST(sqlc.arg(replaces_reason) AS BOOLEAN))));

-- ResumeAutomation ends the pause of an Automation. It changes no row for an active one. Only the failed runs after
-- resumed_after_run count for the next pause.
-- name: ResumeAutomation :execrows
UPDATE automations
SET pause_reason = NULL, resumed_after_run = sqlc.arg(resumed_after_run), revision = revision + 1, updated_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND pause_reason IS NOT NULL;

-- SetAutomationWorkspace stores the workspace of an Automation and its state at the Hub. It changes no row when the
-- Automation has another workspace or another state meanwhile.
-- name: SetAutomationWorkspace :execrows
UPDATE automations SET workspace_id = sqlc.arg(workspace_id), workspace_state = sqlc.arg(state)
WHERE id = sqlc.arg(id) AND workspace_id = sqlc.arg(old_workspace_id) AND workspace_state = sqlc.arg(old_state);

-- SetConditionFailure stores that the condition of an Automation fails. With is_new, the entry in Needs Attention comes,
-- and otherwise only the text of an entry that still stands changes.
-- name: SetConditionFailure :exec
UPDATE automations
SET condition_failing_since = COALESCE(condition_failing_since, sqlc.arg(at)), condition_failure = sqlc.arg(failure)
WHERE id = sqlc.arg(id) AND (condition_failing_since IS NOT NULL OR CAST(sqlc.arg(is_new) AS BOOLEAN));

-- name: ClearConditionFailure :exec
UPDATE automations SET condition_failing_since = NULL, condition_failure = '' WHERE id = ? AND condition_failing_since IS NOT NULL;

-- ListRunsWithAlert lists the runs of an Automation that failed or reached their limit, and that the user did not see
-- yet, the newest end first.
-- name: ListRunsWithAlert :many
SELECT * FROM automation_runs
WHERE automation_id = sqlc.arg(automation_id) AND alert IS NOT NULL
ORDER BY ended_at DESC, sequence DESC;

-- name: ClearAutomationRunAlert :execrows
UPDATE automation_runs SET alert = NULL WHERE id = sqlc.arg(id) AND alert IS NOT NULL;

-- GetFirstSkippedLine gives the time of the first line that a time wrote because a run was in the way. Only a line
-- after the run counts. In a shared folder, a run is in the way of each event, and otherwise only of its own one.
-- name: GetFirstSkippedLine :one
SELECT started_at FROM automation_runs
WHERE automation_id = sqlc.arg(automation_id) AND status = sqlc.arg(skipped) AND sequence > sqlc.arg(after_run)
  AND (event_id = sqlc.arg(event_id) OR CAST(sqlc.arg(shared_folder) AS BOOLEAN))
ORDER BY sequence LIMIT 1;

-- GetFirstDueCheck gives the moment since which a check is due, except the one of event_id.
-- name: GetFirstDueCheck :one
SELECT next_due_at FROM automation_events
WHERE automation_id = sqlc.arg(automation_id) AND event_id <> sqlc.arg(event_id) AND planned_at IS NULL
  AND next_due_at <= sqlc.arg(now)
ORDER BY next_due_at LIMIT 1;

-- name: DeleteAutomationSnooze :exec
DELETE FROM automation_snoozes WHERE automation_id = sqlc.arg(automation_id) AND entry = sqlc.arg(entry);

-- name: GetAutomationKeepRuns :one
SELECT keep_runs FROM automation_settings WHERE singleton = 1;

-- name: SetAutomationKeepRuns :exec
INSERT INTO automation_settings (singleton, keep_runs, updated_at)
VALUES (1, sqlc.arg(keep_runs), sqlc.arg(updated_at))
ON CONFLICT (singleton) DO UPDATE SET keep_runs = excluded.keep_runs, updated_at = excluded.updated_at;

-- ListFinishedRuns lists the finished runs that a cleanup can delete at some time, the newest one of each Automation
-- first. A run with an input of the user is not there. One with an open program counts, but it stays for now.
-- name: ListFinishedRuns :many
SELECT r.id, r.automation_id, a.workspace_id, r.released_at, r.folders FROM automation_runs AS r
JOIN automations AS a ON a.id = r.automation_id
WHERE a.owner_user_id = sqlc.arg(owner_user_id) AND a.hub_url = sqlc.arg(hub_url) AND a.workspace_state = sqlc.arg(ready)
  AND r.status = sqlc.arg(finished) AND r.cleaned_at IS NULL AND r.user_input_at IS NULL
ORDER BY r.automation_id, r.sequence DESC;

-- name: SetAutomationRunCleaned :exec
UPDATE automation_runs SET cleaned_at = sqlc.arg(at) WHERE id = sqlc.arg(id) AND cleaned_at IS NULL;

-- SetBranchRepositoryOfRun stores where the own agent of a run creates only a branch. It changes nothing for each other tab.
-- name: SetBranchRepositoryOfRun :exec
UPDATE automation_runs SET branch_repository = sqlc.arg(repository) WHERE tab_id = CAST(sqlc.arg(tab_id) AS TEXT) AND tab_id <> '';

-- GetRunOfFolder gives the run with a folder that this tab created. The row of the tab can be gone.
-- name: GetRunOfFolder :one
SELECT r.* FROM automation_runs AS r
WHERE r.folders <> '[]' AND EXISTS (
  SELECT 1 FROM json_each(r.folders) AS f WHERE json_extract(r.folders, f.fullkey || '.tab') = CAST(sqlc.arg(tab_id) AS TEXT)
)
LIMIT 1;

-- ListRunsWithFolders lists the runs that have a folder.
-- name: ListRunsWithFolders :many
SELECT r.id, r.automation_id, r.released_at, r.folders FROM automation_runs AS r
JOIN automations AS a ON a.id = r.automation_id
WHERE a.owner_user_id = sqlc.arg(owner_user_id) AND a.hub_url = sqlc.arg(hub_url)
  AND r.folders <> '[]'
ORDER BY r.sequence;

-- ListAgentFoldersOfProvider lists the folders in which the agents of a program worked, also the closed agents.
-- name: ListAgentFoldersOfProvider :many
SELECT DISTINCT working_dir FROM agents WHERE agent_provider = sqlc.arg(agent_provider) AND parent_agent_id IS NULL AND working_dir <> '';

-- ListAutomationsWithManyRuns lists the Automations with more runs than their list keeps.
-- name: ListAutomationsWithManyRuns :many
SELECT automation_id FROM automation_runs WHERE tab_id <> ''
GROUP BY automation_id HAVING COUNT(*) > CAST(sqlc.arg(kept) AS INTEGER);

-- DeleteOldAutomationRuns deletes the runs of an Automation beyond the newest ones. A run stays as long as one of its
-- tabs is open, because its row keeps the program of the tab from a new start. It also stays as long as it has a folder,
-- because no other row says that LeapMux created this folder.
-- name: DeleteOldAutomationRuns :exec
DELETE FROM automation_runs
WHERE automation_runs.automation_id = sqlc.arg(automation_id) AND automation_runs.tab_id <> '' AND automation_runs.released_at IS NOT NULL
  AND automation_runs.folders = '[]'
  AND automation_runs.sequence < (
    SELECT n.sequence FROM automation_runs AS n WHERE n.automation_id = sqlc.arg(automation_id) AND n.tab_id <> ''
    ORDER BY n.sequence DESC LIMIT 1 OFFSET CAST(sqlc.arg(kept) AS INTEGER) - 1
  )
  AND automation_runs.tab_id NOT IN (
    SELECT a.id FROM agents AS a WHERE a.closed_at IS NULL
    UNION
    SELECT COALESCE(json_extract(a.opened_by_agents, o.fullkey || '.id'), '') FROM agents AS a, json_each(a.opened_by_agents) AS o WHERE a.closed_at IS NULL
    UNION
    SELECT t.id FROM terminals AS t WHERE t.closed_at IS NULL
    UNION
    SELECT COALESCE(json_extract(t.opened_by_agents, o.fullkey || '.id'), '') FROM terminals AS t, json_each(t.opened_by_agents) AS o WHERE t.closed_at IS NULL
  );

-- DeleteOldAutomationLines deletes the lines without a run whose last question or decision is older than the limit.
-- name: DeleteOldAutomationLines :exec
DELETE FROM automation_runs WHERE tab_id = '' AND ended_at < sqlc.arg(before);
