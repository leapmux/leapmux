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
INSERT INTO side_chat_turns (id, chat_id, ordinal, agent_id, agent_title, agent_provider, question, state, asked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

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
    model = sqlc.arg(model), duration_ms = sqlc.arg(duration_ms)
WHERE id = sqlc.arg(id) AND state = sqlc.arg(running);

-- name: FailRunningSideChatTurns :execrows
UPDATE side_chat_turns SET state = sqlc.arg(failed), failure = sqlc.arg(failure)
WHERE state = sqlc.arg(running);

-- name: FailRunningTurnsOfSideChat :exec
UPDATE side_chat_turns SET state = sqlc.arg(failed), failure = sqlc.arg(failure)
WHERE chat_id = sqlc.arg(chat_id) AND state = sqlc.arg(running);
