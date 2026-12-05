-- name: GetTabCreation :one
SELECT * FROM tab_creations WHERE user_id = ? AND worker_id = ? AND tab_id = ?;

-- name: GetTabCreationSelectedWorktree :one
SELECT selected_worktree_identity FROM tab_creations WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND tab_type = ?;

-- name: InsertTabCreation :exec
INSERT INTO tab_creations(user_id, worker_id, tab_id, tab_type, request_hash, request_payload,
    publication_payload, runtime_payload, selected_worktree_identity, publication_result, state)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListPendingTabCreations :many
SELECT * FROM tab_creations
WHERE user_id = sqlc.arg(user_id) AND worker_id = sqlc.arg(worker_id)
    AND state IN (
        sqlc.arg(pending_state),
        sqlc.arg(cancel_requested_state),
        sqlc.arg(published_state),
        sqlc.arg(canceled_state)
    )
    AND (state <> sqlc.arg(canceled_state) OR cancel_progress_payload IS NOT NULL)
ORDER BY created_at, tab_id;

-- name: CommitTabCreation :execrows
UPDATE tab_creations SET state = ?, publication_result = ?, request_payload = X'',
    runtime_payload = X'', failure_message = ''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: RejectTabCreation :execrows
UPDATE tab_creations SET state = ?, failure_message = ?, request_payload = X'', runtime_payload = X''
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: RequestTabCreationCancel :execrows
UPDATE tab_creations SET state = ?, cancel_action = ?, cancel_mode = ?
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

-- name: ListPendingTabTeardowns :many
SELECT * FROM tab_creations
WHERE user_id = ? AND worker_id = ? AND teardown_pending
ORDER BY created_at, tab_id;

-- name: SetTabTeardownPending :execrows
UPDATE tab_creations SET teardown_pending = TRUE
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND tab_type = ?
    AND NOT teardown_pending;

-- name: FinishTabTeardown :execrows
UPDATE tab_creations SET teardown_pending = FALSE
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND tab_type = ?
    AND teardown_pending;

-- name: FinishTabCreationCancel :execrows
UPDATE tab_creations SET state = ?, close_response_payload = ?,
    request_payload = X'', runtime_payload = X''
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
UPDATE tab_creations SET runtime_payload = ?
WHERE user_id = ? AND worker_id = ? AND tab_id = ? AND state = ?;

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
