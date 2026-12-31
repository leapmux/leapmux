-- name: CreateMessage :one
-- When seq is 0, seq is allocated from the agent's monotonic high-water
-- (message_seq_hwm + 1), NOT MAX(live seq) + 1, so a deleted tail seq is never
-- reused. When seq is non-zero, the row is inserted at that caller-reserved
-- sequence (from ReserveAgentMessageSeq); negative values fail CHECK (seq >= 1).
-- The agent row is guaranteed to exist (messages.agent_id REFERENCES agents);
-- the COALESCE is a defensive fallback. A trigger advances message_seq_hwm
-- after the insert.
--
-- The WHERE NOT EXISTS skips a key that a retraction receipt retains: the row
-- was evicted and a replayed frame must never reinsert it at a fresh sequence.
-- The check is part of the INSERT statement so the skip and the insert cannot
-- race a retraction recorded between them. A skipped insert returns no row,
-- which the callers read as the immutable duplicate path. The receipt lookup is
-- one row-value equality on its primary key, which spans all three columns.
INSERT INTO messages (id, agent_id, seq, agent_session_id, native_input_id, native_turn_id, input_turn_outcome, source, content, content_compression, supplemental_content, supplemental_content_compression, idempotency_key, depth, span_id, parent_span_id, span_type, span_lines, span_color, landmark_kind, assembled_kind, completion, transcript_only, created_at)
SELECT
  sqlc.arg(id),
  sqlc.arg(agent_id),
  CASE
    WHEN CAST(sqlc.arg(seq) AS INTEGER) <> 0 THEN CAST(sqlc.arg(seq) AS INTEGER)
    ELSE (COALESCE((SELECT a.message_seq_hwm FROM agents a WHERE a.id = sqlc.arg(agent_id)), 0) + 1)
  END,
  sqlc.arg(agent_session_id),
  sqlc.arg(native_input_id),
  sqlc.arg(native_turn_id),
  sqlc.narg(input_turn_outcome),
  sqlc.arg(source),
  sqlc.arg(content),
  sqlc.arg(content_compression),
  COALESCE(CAST(sqlc.arg(supplemental_content) AS BLOB), X''),
  sqlc.arg(supplemental_content_compression),
  sqlc.arg(idempotency_key),
  sqlc.arg(depth),
  sqlc.arg(span_id),
  sqlc.arg(parent_span_id),
  sqlc.arg(span_type),
  sqlc.arg(span_lines),
  sqlc.arg(span_color),
  sqlc.arg(landmark_kind),
  sqlc.arg(assembled_kind),
  sqlc.arg(completion),
  sqlc.arg(transcript_only),
  sqlc.arg(created_at)
WHERE NOT EXISTS (
  SELECT 1 FROM agent_message_retractions r
  WHERE (r.agent_id, r.agent_session_id, r.idempotency_key) =
        (sqlc.arg(agent_id), sqlc.arg(agent_session_id), sqlc.arg(idempotency_key))
    AND r.idempotency_key <> ''
)
ON CONFLICT(agent_id, agent_session_id, idempotency_key) WHERE idempotency_key <> '' DO NOTHING
RETURNING seq;

-- HasMessageByIdempotencyKey recognizes a stored immutable native record.
-- Repeat the partial index predicate to exclude empty keys and use the index.
-- name: HasMessageByIdempotencyKey :one
SELECT EXISTS (
  SELECT 1 FROM messages
  WHERE agent_id = sqlc.arg(agent_id)
    AND agent_session_id = sqlc.arg(agent_session_id)
    AND idempotency_key = sqlc.arg(idempotency_key)
    AND idempotency_key <> ''
) AS present;

-- name: GetMessageByIdempotencyKey :one
SELECT * FROM messages
WHERE agent_id = sqlc.arg(agent_id)
  AND agent_session_id = sqlc.arg(agent_session_id)
  AND idempotency_key = sqlc.arg(idempotency_key)
  AND idempotency_key <> '';

-- CloneAgentMessagesForResume copies one closed Worker's transcript into the
-- new agent before startup. A target id plus the source seq keeps the global
-- primary key unique without making IDs grow on repeated resumes. The insert
-- trigger raises the target's message sequence high-water.
-- name: CloneAgentMessagesForResume :execrows
INSERT INTO messages (
  id, agent_id, seq, agent_session_id, source, content,
  artifact_original_message_id, artifact_original_agent_id,
  content_compression, supplemental_content,
  supplemental_content_compression, supplemental_revision, idempotency_key,
  depth, span_id, parent_span_id, span_type, span_lines, span_color,
  landmark_kind, assembled_kind, completion, transcript_only, from_input_queue, created_at
)
SELECT
  CAST(sqlc.arg(target_agent_id) AS TEXT) || ':' || CAST(m.seq AS TEXT),
  CAST(sqlc.arg(target_agent_id) AS TEXT),
  m.seq, m.agent_session_id, m.source, m.content,
  COALESCE(NULLIF(m.artifact_original_message_id, ''), m.id),
  COALESCE(NULLIF(m.artifact_original_agent_id, ''), m.agent_id),
  m.content_compression, m.supplemental_content,
  m.supplemental_content_compression, m.supplemental_revision,
  m.idempotency_key, m.depth, m.span_id, m.parent_span_id,
  m.span_type, m.span_lines, m.span_color,
  m.landmark_kind, m.assembled_kind, m.completion, m.transcript_only, m.from_input_queue, m.created_at
FROM messages AS m
WHERE m.agent_id = sqlc.arg(source_agent_id)
ORDER BY m.seq ASC;

-- RecordMessageRetraction claims one native message eviction receipt. A repeat
-- of an already retained key claims nothing (0 rows), so the first signal owns
-- the deletion and a duplicate emits no event.
-- name: RecordMessageRetraction :execrows
INSERT INTO agent_message_retractions (agent_id, agent_session_id, idempotency_key)
VALUES (sqlc.arg(agent_id), sqlc.arg(agent_session_id), sqlc.arg(idempotency_key))
ON CONFLICT (agent_id, agent_session_id, idempotency_key) DO NOTHING;

-- HasMessageRetraction reports a retained eviction receipt for one exact key.
-- CreateMessage skips a retained key atomically; this lookup serves the early
-- paths that mutate state before the row insert would run.
-- name: HasMessageRetraction :one
SELECT EXISTS (
  SELECT 1 FROM agent_message_retractions
  WHERE agent_id = sqlc.arg(agent_id)
    AND agent_session_id = sqlc.arg(agent_session_id)
    AND idempotency_key = sqlc.arg(idempotency_key)
) AS present;

-- DeleteMessageByAgentSessionAndKey removes the exact stored row of one native
-- message and returns its sequence. The partial index predicate excludes empty
-- keys so the delete uses idx_messages_idempotency_key. A retained receipt with
-- no row (a held frame that never landed) deletes nothing.
-- name: DeleteMessageByAgentSessionAndKey :many
DELETE FROM messages
WHERE agent_id = sqlc.arg(agent_id)
  AND agent_session_id = sqlc.arg(agent_session_id)
  AND idempotency_key = sqlc.arg(idempotency_key)
  AND idempotency_key <> ''
RETURNING seq;

-- CloneAgentMessageRetractionsForResume copies one closed Worker's eviction
-- receipts into the new agent beside its cloned transcript, so a redelivered
-- native key stays suppressed after a reopen.
-- name: CloneAgentMessageRetractionsForResume :exec
INSERT INTO agent_message_retractions (agent_id, agent_session_id, idempotency_key)
SELECT sqlc.arg(target_agent_id), source.agent_session_id, source.idempotency_key
FROM agent_message_retractions AS source WHERE source.agent_id = sqlc.arg(source_agent_id);

-- name: ListMessagesByAgentID :many
SELECT * FROM messages
WHERE agent_id = ? AND seq > ?
ORDER BY seq ASC
LIMIT ?;

-- name: ListMessageRevisions :many
SELECT seq, supplemental_revision FROM messages INDEXED BY idx_messages_revisions
WHERE agent_id = ? AND seq IN (sqlc.slice('seqs'));

-- name: ListAllMessagesByAgentID :many
SELECT * FROM messages
WHERE agent_id = ? AND seq > ?
ORDER BY seq ASC;

-- name: ListMessagesByAgentIDReverse :many
SELECT * FROM messages
WHERE agent_id = ? AND seq < ?
ORDER BY seq DESC
LIMIT ?;

-- name: ListLatestMessagesByAgentID :many
SELECT * FROM messages
WHERE agent_id = ?
ORDER BY seq DESC
LIMIT ?;

-- GetLastAcceptedInput gives the ID of the last input that an agent took from its queue.
-- name: GetLastAcceptedInput :one
SELECT id FROM messages WHERE agent_id = ? AND from_input_queue = 1 ORDER BY seq DESC LIMIT 1;

-- name: GetMessageByAgentAndID :one
SELECT * FROM messages WHERE id = ? AND agent_id = ?;

-- GetMessageByAgentIDAndSeq fetches a single message by its per-agent seq. Used by
-- the GetAgentMessages RPC. Scoped to agent_id so it can never read across agents
-- even for an authorized caller.
-- name: GetMessageByAgentIDAndSeq :one
SELECT * FROM messages WHERE agent_id = ? AND seq = ?;

-- GetAgentMessageBySpanIDAndSource finds the first message that opened the
-- given span (the tool_use / item-started side). readToolRequest is the one
-- caller, and it serves both the provider controls and the to-do extractor,
-- which need the paired request's input fields (subject/description/activeForm
-- for Claude TaskCreate).
--
-- `span_id <> ''` repeats the predicate of the PARTIAL idx_messages_span_id.
-- SQLite matches a partial index syntactically, so without that term the
-- planner falls back to the (agent_id, seq) unique index, and ORDER BY seq ASC
-- then reads the agent's transcript from seq 1. Both siblings in
-- message_enrichment.sql carry the same term.
-- name: GetAgentMessageBySpanIDAndSource :one
SELECT * FROM messages
WHERE agent_id = ? AND agent_session_id = ? AND span_id = ? AND source = ?
  AND span_id <> ''
ORDER BY seq ASC
LIMIT 1;

-- CountAgentMessagesBySpanIDAndSource counts the messages of one span. It
-- repeats the predicate of the partial index, as the query above does.
-- name: CountAgentMessagesBySpanIDAndSource :one
SELECT COUNT(*) FROM messages
WHERE agent_id = ? AND agent_session_id = ? AND span_id = ? AND source = ?
  AND span_id <> '';

-- name: UpdateNotificationThread :one
-- Reseq moves a consolidated notification row to the tail. Like CreateMessage it
-- allocates from the monotonic high-water (message_seq_hwm + 1), so the row's new
-- seq is strictly above every prior seq and the freed old seq is never reused. A
-- trigger advances message_seq_hwm after the update.
UPDATE messages
SET content = sqlc.arg(content),
    content_compression = sqlc.arg(content_compression),
    span_lines = sqlc.arg(span_lines),
    transcript_only = sqlc.arg(transcript_only),
    supplemental_content = COALESCE(CAST(sqlc.arg(supplemental_content) AS BLOB), X''),
    supplemental_content_compression = sqlc.arg(supplemental_content_compression),
    completion = sqlc.arg(completion),
    landmark_kind = sqlc.narg(landmark_kind),
    seq = (COALESCE((SELECT a.message_seq_hwm FROM agents a WHERE a.id = sqlc.arg(agent_id)), 0) + 1)
WHERE messages.id = sqlc.arg(id) AND messages.agent_id = sqlc.arg(agent_id)
RETURNING seq;

-- name: UpdateNotificationJournal :execrows
UPDATE messages
SET supplemental_content = COALESCE(CAST(sqlc.arg(supplemental_content) AS BLOB), X''),
    supplemental_content_compression = sqlc.arg(supplemental_content_compression),
    supplemental_revision = supplemental_revision + (transcript_only <> sqlc.arg(transcript_only)),
    transcript_only = sqlc.arg(transcript_only)
WHERE id = sqlc.arg(id) AND agent_id = sqlc.arg(agent_id);

-- name: ListMessageSupplementsByAgentAndSession :many
-- Serves only the notification duplicate lookup. The notification_entry_count
-- <> 0 term repeats the predicate of the PARTIAL idx_messages_notification_entries
-- (SQLite matches a partial index syntactically), so the read touches only
-- messages whose stored supplement holds a journal or corrupt private storage
-- (count -1), and its cost does not depend on the session's ordinary message
-- count. The caller decompresses and decodes each row, so a -1 row surfaces
-- its corruption there instead of passing as journal-free.
SELECT source, supplemental_content, supplemental_content_compression
FROM messages
WHERE agent_id = ? AND agent_session_id = ? AND notification_entry_count <> 0
ORDER BY seq ASC;

-- name: GetLatestMessageByAgentID :one
SELECT * FROM messages WHERE agent_id = ? ORDER BY seq DESC LIMIT 1;

-- name: GetLatestVisibleMessageByAgentID :one
SELECT * FROM messages
WHERE agent_id = ? AND transcript_only = 0
ORDER BY seq DESC LIMIT 1;

-- name: GetLatestMessageByAgentAndSession :one
SELECT * FROM messages
WHERE agent_id = ? AND agent_session_id = ?
ORDER BY seq DESC LIMIT 1;

-- A queued or recorded user message alone is not a native fork point.
-- name: ListAgentsWithSessionTurnEnd :many
SELECT a.id FROM agents a WHERE a.id IN (sqlc.slice('ids')) AND EXISTS (
    SELECT 1 FROM messages m
    WHERE m.agent_id = a.id AND m.landmark_kind = sqlc.arg(landmark_kind)
      AND m.agent_session_id = a.agent_session_id AND m.transcript_only = 0
      AND m.seq > a.session_start_seq
);

-- name: HasUserMessages :one
SELECT EXISTS(SELECT 1 FROM messages m JOIN agents a ON m.agent_id = a.id WHERE m.agent_id = ? AND m.source = 1 AND m.seq > a.session_start_seq) AS has_messages;

-- name: DeleteMessageByAgentAndID :one
DELETE FROM messages WHERE id = ? AND agent_id = ?
RETURNING seq;

-- name: GetMaxSeqByAgentID :one
-- The agent's highest message seq, or 0 when it has none. Used after a delete to
-- report the authoritative new live-tail seq to windowed watchers. The CAST pins
-- the result to int64 so sqlc doesn't infer interface{} for COALESCE(MAX(...)).
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) AS max_seq FROM messages WHERE agent_id = ?;

-- name: GetSeqRangeByAgentID :one
-- The agent's lowest and highest message seq (each 0 when it has none), using two endpoint
-- seeks instead of a combined MIN/MAX aggregate scan. Seqs start at 1, but deleting the
-- leading rows frees those seqs permanently, drifting the true min above 1. The CASTs pin
-- the results to int64 so sqlc doesn't infer interface{} for COALESCE.
SELECT
  CAST(COALESCE((SELECT m.seq FROM messages m WHERE m.agent_id = sqlc.arg(agent_id) ORDER BY m.seq ASC LIMIT 1), 0) AS INTEGER) AS min_seq,
  CAST(COALESCE((SELECT m.seq FROM messages m WHERE m.agent_id = sqlc.arg(agent_id) ORDER BY m.seq DESC LIMIT 1), 0) AS INTEGER) AS max_seq;

-- name: ListLandmarksByAgentID :many
-- Navigation landmarks for one agent, ascending. Served from the partial
-- covering index idx_messages_landmark without touching the table. The literal
-- 3 is MESSAGE_COMPLETION_ERROR and repeats the index predicate so SQLite uses
-- the index.
SELECT seq, landmark_kind, completion, created_at FROM messages
WHERE agent_id = ? AND (landmark_kind IS NOT NULL OR completion = 3)
ORDER BY seq ASC;

-- name: GetLatestAgentTurnSignal :one
SELECT seq, landmark_kind, completion
FROM messages
WHERE agent_id = sqlc.arg(agent_id)
    AND (landmark_kind IN (sqlc.arg(agent_error), sqlc.arg(turn_end))
        OR completion = sqlc.arg(failed) OR (source = sqlc.arg(user_source) AND from_input_queue))
ORDER BY seq DESC
LIMIT 1;
