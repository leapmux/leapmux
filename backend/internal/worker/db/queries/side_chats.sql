-- name: CreateSideChat :exec
INSERT INTO side_chats (id, user_id, workspace_id, source, created_at, last_asked_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetSideChat :one
SELECT * FROM side_chats WHERE id = ? AND user_id = ?;

-- name: ListSideChats :many
-- One page, the newest question first. An empty before_id starts at the first row.
SELECT * FROM side_chats
WHERE user_id = sqlc.arg(user_id)
  AND (CAST(sqlc.arg(before_id) AS TEXT) = '' OR (last_asked_at, id) < (sqlc.arg(before_at), sqlc.arg(before_id)))
ORDER BY last_asked_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- name: ListSideChatsByWorkspace :many
SELECT * FROM side_chats
WHERE user_id = sqlc.arg(user_id) AND workspace_id = sqlc.arg(workspace_id)
  AND (CAST(sqlc.arg(before_id) AS TEXT) = '' OR (last_asked_at, id) < (sqlc.arg(before_at), sqlc.arg(before_id)))
ORDER BY last_asked_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- name: SetSideChatLastAskedAt :exec
UPDATE side_chats SET last_asked_at = ? WHERE id = ?;

-- name: DeleteSideChat :one
DELETE FROM side_chats WHERE id = ? AND user_id = ?
RETURNING workspace_id;

-- name: DeleteSideChatsBefore :many
DELETE FROM side_chats WHERE last_asked_at < sqlc.arg(cutoff)
RETURNING id, user_id, workspace_id;

-- name: CreateSideChatTurn :exec
INSERT INTO side_chat_turns (id, chat_id, ordinal, agent_id, agent_title, agent_provider, working_dir, options, requested_options, question, state, asked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetSideChatTurn :one
SELECT t.* FROM side_chat_turns AS t
JOIN side_chats AS c ON c.id = t.chat_id
WHERE t.id = ? AND c.user_id = ?;

-- name: ListSideChatTurns :many
SELECT * FROM side_chat_turns WHERE chat_id = ? ORDER BY ordinal;

-- ListSideChatTurnHeads reads no answer, because a page of the list needs none
-- and an answer can have 256 KiB.
-- name: ListSideChatTurnHeads :many
SELECT chat_id, ordinal, question, state FROM side_chat_turns
WHERE chat_id IN (sqlc.slice('chat_ids'))
ORDER BY chat_id, ordinal;

-- name: GetLastSideChatTurnOrdinal :one
SELECT CAST(COALESCE(MAX(ordinal), 0) AS INTEGER) AS ordinal FROM side_chat_turns WHERE chat_id = ?;

-- name: SettleSideChatTurn :execrows
-- A turn ends once. The WHERE keeps the first result.
UPDATE side_chat_turns
SET state = sqlc.arg(state), answer = sqlc.arg(answer), failure = sqlc.arg(failure),
    options = sqlc.arg(options), steps_truncated = sqlc.arg(steps_truncated), duration_ms = sqlc.arg(duration_ms)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(running);

-- name: FailRunningSideChatTurns :execrows
UPDATE side_chat_turns SET state = sqlc.arg(failed), failure = sqlc.arg(failure)
WHERE state = sqlc.arg(running);

-- name: FailRunningTurnsOfSideChat :exec
UPDATE side_chat_turns SET state = sqlc.arg(failed), failure = sqlc.arg(failure)
WHERE chat_id = sqlc.arg(chat_id) AND state = sqlc.arg(running);

-- SaveSideChatStep stores a step, or the newer form of a stored one. It stores
-- nothing for a turn that ended or that the user deleted.
-- name: SaveSideChatStep :execrows
INSERT INTO side_chat_steps (turn_id, ordinal, span_id, message)
SELECT t.id, CAST(sqlc.arg(ordinal) AS INTEGER), CAST(sqlc.arg(span_id) AS TEXT), CAST(sqlc.arg(message) AS BLOB)
FROM side_chat_turns AS t
WHERE t.id = sqlc.arg(turn_id) AND t.state = sqlc.arg(running)
ON CONFLICT (turn_id, ordinal) DO UPDATE SET message = excluded.message;

-- name: DeleteSideChatStep :exec
DELETE FROM side_chat_steps WHERE turn_id = ? AND ordinal = ?;

-- name: ListSideChatSteps :many
SELECT ordinal, message FROM side_chat_steps
WHERE turn_id = sqlc.arg(turn_id) AND ordinal > sqlc.arg(after_ordinal)
ORDER BY ordinal
LIMIT sqlc.arg(page_size);

-- CountSideChatSteps counts the request and the result of one tool call once.
-- name: CountSideChatSteps :many
SELECT s.turn_id, COUNT(DISTINCT CASE WHEN s.span_id = '' THEN '#' || s.ordinal ELSE s.span_id END) AS steps
FROM side_chat_steps AS s
JOIN side_chat_turns AS t ON t.id = s.turn_id
WHERE t.chat_id = ?
GROUP BY s.turn_id;

-- name: GetLastSideChatTurnSettings :one
SELECT agent_id, agent_provider, options FROM side_chat_turns WHERE chat_id = ? ORDER BY ordinal DESC LIMIT 1;
