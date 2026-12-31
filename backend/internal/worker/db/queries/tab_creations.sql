-- name: GetTabCreation :one
SELECT * FROM tab_creations WHERE user_id = ? AND worker_id = ? AND tab_id = ?;

-- name: GetTabCreationSelectedWorktree :one
SELECT selected_worktree_identity FROM tab_creations WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND tab_type = ?;

-- name: InsertTabCreation :exec
INSERT INTO tab_creations(user_id, worker_id, tab_id, tab_type, request_hash, request_payload,
    publication_payload, runtime_payload, selected_worktree_identity, created_scratch_id, publication_result, state)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListPendingTabCreations :many
-- A rejected creation is pending until its tab is gone and its scratch folder is decided.
SELECT * FROM tab_creations
WHERE tab_creations.user_id = sqlc.arg(user_id) AND tab_creations.worker_id = sqlc.arg(worker_id)
    AND tab_creations.state IN (
        sqlc.arg(pending_state),
        sqlc.arg(cancel_requested_state),
        sqlc.arg(published_state),
        sqlc.arg(canceled_state),
        sqlc.arg(rejected_state)
    )
    AND NOT EXISTS (SELECT 1 FROM agent_failovers f WHERE f.new_agent_id = tab_creations.tab_id)
    AND (tab_creations.state <> sqlc.arg(canceled_state) OR cancel_progress_payload IS NOT NULL)
    AND (tab_creations.state <> sqlc.arg(rejected_state) OR teardown_pending OR created_scratch_id <> '')
ORDER BY created_at, tab_id;

-- name: CommitTabCreation :execrows
UPDATE tab_creations SET state = ?, publication_result = ?, request_payload = X'',
    runtime_payload = X'', failure_message = ''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: RejectTabCreation :execrows
UPDATE tab_creations SET state = ?, failure_message = ?, request_payload = X'', runtime_payload = X''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: SaveTabCreationRejection :execrows
UPDATE tab_creations SET state = ?, failure_message = ?, publication_result = ?,
    request_payload = X'', runtime_payload = X'', teardown_pending = TRUE,
    teardown_payload = (SELECT p.payload FROM worker_tab_payloads p
        WHERE p.user_id = tab_creations.user_id AND p.tab_id = tab_creations.tab_id AND p.tab_type = tab_creations.tab_type)
WHERE tab_creations.user_id = ? AND tab_creations.worker_id = ? AND tab_creations.tab_id = ? AND tab_creations.state = ? AND NOT tab_creations.teardown_pending;

-- name: ForgetCreatedScratch :exec
-- The Worker decided about the scratch folder of a rejected creation, so no later pass looks at it.
UPDATE tab_creations SET created_scratch_id = ''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: RequestTabCreationCancel :execrows
UPDATE tab_creations SET state = ?, cancel_action = ?, cancel_mode = ?, cancel_admitted = ?,
    cancel_expected_head_commit = ?, cancel_force_worktree_removal = ?, cancel_reviewed_force_reasons = ?,
    teardown_payload = (SELECT p.payload FROM worker_tab_payloads p
        WHERE p.user_id = tab_creations.user_id AND p.tab_id = tab_creations.tab_id AND p.tab_type = tab_creations.tab_type)
WHERE tab_creations.user_id = ? AND tab_creations.worker_id = ? AND tab_creations.tab_id = ? AND tab_creations.state = ? AND NOT tab_creations.teardown_pending;

-- name: ConfirmTabCreationCancel :execrows
UPDATE tab_creations SET cancel_admitted = TRUE
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: ListLifecycleTerminalOwners :many
SELECT c.tab_id, c.user_id, c.worker_id, c.state, c.teardown_pending
FROM tab_creations c JOIN terminals t ON t.id = c.tab_id
WHERE c.tab_type = sqlc.arg(tab_type) AND t.closed_at IS NULL;

-- name: ListLifecycleAgentCreations :many
SELECT tab_id, publication_payload, state, teardown_pending
FROM tab_creations
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
  AND tab_type = sqlc.arg(tab_type) AND tab_id IN (sqlc.slice('ids'));

-- name: ListUnfinishedTabCloses :many
-- admitted is FALSE for a cancellation that the Hub did not confirm yet.
SELECT tab_type, tab_id, CAST(teardown_pending OR cancel_admitted AS BOOLEAN) AS admitted
FROM tab_creations
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
  AND (teardown_pending OR state = sqlc.arg(cancel_requested_state));

-- name: ListPendingTabTeardowns :many
SELECT * FROM tab_creations
WHERE user_id = ? AND worker_id = ? AND teardown_pending = 1
ORDER BY created_at, tab_id;

-- name: SetTabTeardownPending :execrows
UPDATE tab_creations SET teardown_pending = TRUE,
    teardown_payload = (SELECT p.payload FROM worker_tab_payloads p
        WHERE p.user_id = tab_creations.user_id AND p.tab_id = tab_creations.tab_id AND p.tab_type = tab_creations.tab_type)
WHERE tab_creations.user_id = ? AND tab_creations.worker_id = ? AND tab_creations.tab_id = ? AND tab_creations.tab_type = ?
    AND NOT tab_creations.teardown_pending;

-- name: FinishTabTeardown :execrows
UPDATE tab_creations SET teardown_pending = FALSE, teardown_payload = NULL
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND tab_type = ?
    AND teardown_pending;

-- name: FinishTabCreationCancel :execrows
UPDATE tab_creations SET state = ?, close_response_payload = ?,
    request_payload = X'', runtime_payload = X'', teardown_payload = NULL
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: ClearTabCreationCancelProgress :exec
UPDATE tab_creations SET cancel_progress_payload = NULL
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: HasPendingTabCreation :one
SELECT EXISTS(SELECT 1 FROM tab_creations WHERE user_id = ? AND worker_id = ? AND tab_type = ? AND tab_id = ? AND state IN (?, ?));

-- name: PublishTabCreation :execrows
UPDATE tab_creations SET state = ?, publication_result = ?, failure_message = ''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: CompletePublishedTabCreation :execrows
UPDATE tab_creations SET state = ?, request_payload = X'', runtime_payload = X''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: SaveTabCreationRuntime :execrows
UPDATE tab_creations SET runtime_payload = sqlc.arg(runtime_payload),
    selected_worktree_identity = COALESCE(sqlc.narg(created_worktree_identity), selected_worktree_identity)
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
    AND tab_id = sqlc.arg(tab_id) AND state = sqlc.arg(state);

-- name: ClaimTerminalInitialCommand :execrows
UPDATE tab_creations SET initial_command_claimed = TRUE
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
    AND tab_id = sqlc.arg(tab_id) AND tab_type = sqlc.arg(tab_type)
    AND state = sqlc.arg(published_state) AND NOT initial_command_claimed
    AND EXISTS (
        SELECT 1 FROM terminals
        WHERE terminals.id = tab_creations.tab_id AND closed_at IS NULL AND NOT workspace_archived
    );

-- name: SaveTabCreationCancelProgress :execrows
UPDATE tab_creations SET cancel_progress_payload = ?
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;
