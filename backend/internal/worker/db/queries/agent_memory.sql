-- GetPresentMemorySession returns the session that an agent is in, with its start text.
-- name: GetPresentMemorySession :one
SELECT p.agent_session_id, CAST(COALESCE(s.start_text, '') AS TEXT) AS start_text
FROM agent_memory_present AS p
LEFT JOIN agent_memory_sessions AS s ON s.agent_id = p.agent_id AND s.agent_session_id = p.agent_session_id
WHERE p.agent_id = sqlc.arg(agent_id);

-- name: ListPresentMemoryObjects :many
SELECT o.* FROM agent_memory_objects AS o
JOIN agent_memory_present AS p ON p.agent_id = o.agent_id AND p.agent_session_id = o.agent_session_id
WHERE o.agent_id = sqlc.arg(agent_id)
ORDER BY o.object_id;

-- ListMemoryReaders returns each open agent with each object that its session has. The caller
-- counts only the agents whose process runs.
-- name: ListMemoryReaders :many
SELECT o.agent_id, o.object_id FROM agent_memory_objects AS o
JOIN agent_memory_present AS p ON p.agent_id = o.agent_id AND p.agent_session_id = o.agent_session_id
JOIN agents AS a ON a.id = o.agent_id
WHERE a.closed_at IS NULL AND COALESCE(o.block_state, 1) = 1;

-- name: DeleteStartingMemoryObjects :exec
DELETE FROM agent_memory_objects WHERE agent_id = sqlc.arg(agent_id) AND agent_session_id = '';

-- name: DeleteStartingMemorySession :exec
DELETE FROM agent_memory_sessions WHERE agent_id = sqlc.arg(agent_id) AND agent_session_id = '';

-- name: PutStartingMemorySession :exec
INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text)
VALUES (sqlc.arg(agent_id), '', sqlc.arg(start_text));

-- name: PutStartingMemoryObject :exec
INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, start_change_id)
VALUES (sqlc.arg(agent_id), '', sqlc.arg(object_id), sqlc.arg(start_change_id));

-- EnsurePresentMemorySession gives the present session a row, so that the change of its ID moves
-- its objects also.
-- name: EnsurePresentMemorySession :exec
INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text)
SELECT p.agent_id, p.agent_session_id, '' FROM agent_memory_present AS p WHERE p.agent_id = sqlc.arg(agent_id)
ON CONFLICT (agent_id, agent_session_id) DO NOTHING;

-- PutMemoryBlockObject records what a block said about an object.
-- name: PutMemoryBlockObject :exec
INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, block_state, block_change_id, block_input_id)
SELECT p.agent_id, p.agent_session_id, sqlc.arg(object_id), sqlc.arg(block_state), sqlc.narg(block_change_id), sqlc.arg(block_input_id)
FROM agent_memory_present AS p WHERE p.agent_id = sqlc.arg(agent_id)
ON CONFLICT (agent_id, agent_session_id, object_id) DO UPDATE
SET block_state = excluded.block_state, block_change_id = excluded.block_change_id, block_input_id = excluded.block_input_id;

-- PutMemoryQuestion notes that the present session asked the user. A repeated call changes nothing,
-- because the session can know the decision already.
-- name: PutMemoryQuestion :exec
INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, block_state)
SELECT p.agent_id, p.agent_session_id, sqlc.arg(object_id), 3
FROM agent_memory_present AS p WHERE p.agent_id = sqlc.arg(agent_id)
ON CONFLICT (agent_id, agent_session_id, object_id) DO NOTHING;

-- ForgetMemoryBlock says that nobody knows whether the session read the block of an input.
-- name: ForgetMemoryBlock :exec
UPDATE agent_memory_objects SET block_state = 3, block_change_id = NULL
WHERE agent_id = sqlc.arg(agent_id) AND block_input_id = sqlc.arg(block_input_id) AND block_input_id <> '';

-- DoubtMemoryBlocks says that nobody knows which blocks a session still has. The session that starts
-- now has no ID yet, so its rows count for every ID.
-- name: DoubtMemoryBlocks :exec
UPDATE agent_memory_objects SET block_state = 3, block_change_id = NULL, block_input_id = ''
WHERE agent_id = sqlc.arg(agent_id) AND agent_session_id IN (sqlc.arg(agent_session_id), '') AND block_state IS NOT NULL;

-- A compaction removes the blocks from the conversation, and it keeps the start text. A question
-- of the session stays, because the session still waits for the decision or knows it. The session
-- that starts now has no ID yet, so its rows count for every ID.
-- name: ForgetMemoryBlocksOfSession :exec
UPDATE agent_memory_objects SET block_state = NULL, block_change_id = NULL, block_input_id = ''
WHERE agent_id = sqlc.arg(agent_id) AND agent_session_id IN (sqlc.arg(agent_session_id), '')
  AND start_change_id IS NOT NULL AND block_state IS NOT NULL;

-- name: DeleteMemoryObjectsOfBlocks :exec
DELETE FROM agent_memory_objects
WHERE agent_id = sqlc.arg(agent_id) AND agent_session_id IN (sqlc.arg(agent_session_id), '')
  AND start_change_id IS NULL AND object_id NOT LIKE 'question/%';

-- A reopened tab continues the sessions of the closed one, so it keeps what each one knows.
-- name: CloneMemorySessionsForResume :exec
INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text)
SELECT sqlc.arg(target_agent_id), source.agent_session_id, source.start_text
FROM agent_memory_sessions AS source
WHERE source.agent_id = sqlc.arg(source_agent_id) AND source.agent_session_id <> '';

-- name: CloneMemoryObjectsForResume :exec
INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, start_change_id, block_state, block_change_id, block_input_id)
SELECT sqlc.arg(target_agent_id), source.agent_session_id, source.object_id, source.start_change_id, source.block_state, source.block_change_id, source.block_input_id
FROM agent_memory_objects AS source
WHERE source.agent_id = sqlc.arg(source_agent_id) AND source.agent_session_id <> '';

-- A fork gets an ID of its own later, so the copy of the forked session waits for it. A question
-- belongs to the session that asked.
-- name: CloneMemorySessionForFork :exec
INSERT INTO agent_memory_sessions (agent_id, agent_session_id, start_text)
SELECT sqlc.arg(target_agent_id), '', COALESCE(s.start_text, '')
FROM agent_memory_present AS p
LEFT JOIN agent_memory_sessions AS s ON s.agent_id = p.agent_id AND s.agent_session_id = p.agent_session_id
WHERE p.agent_id = sqlc.arg(source_agent_id);

-- name: CloneMemoryObjectsForFork :exec
INSERT INTO agent_memory_objects (agent_id, agent_session_id, object_id, start_change_id, block_state, block_change_id, block_input_id)
SELECT sqlc.arg(target_agent_id), '', o.object_id, o.start_change_id, o.block_state, o.block_change_id, ''
FROM agent_memory_objects AS o
JOIN agent_memory_present AS p ON p.agent_id = o.agent_id AND p.agent_session_id = o.agent_session_id
WHERE o.agent_id = sqlc.arg(source_agent_id) AND o.object_id NOT LIKE 'question/%';
