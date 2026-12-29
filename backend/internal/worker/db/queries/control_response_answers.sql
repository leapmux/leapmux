-- name: StoreControlResponseAnswer :execrows
-- Retain the exact data needed to finalize a reserved request instance.
--
-- The WHERE EXISTS term is NOT redundant with the Go guard in
-- worker/service/control_response.go, which refuses an answer whose
-- control_requests row is gone. That guard is the fast path, and it gives the
-- caller a clear error. This predicate closes the race between that guard's
-- read and this INSERT: an agent restart, a context clear, or a provider-side
-- cancel deletes the request row in between. A provider can also update the
-- bytes under one claim token. Reserve only the snapshot that the Worker read.
INSERT INTO control_response_payloads (delivery_id, request_payload, response_content, resolved_content, plan_approval_settings, source_seq, reserved_seq, span_lines, follow_up, follow_up_kind, follow_up_order, non_blocking, agent_session_id, input_id, decision, by_leapmux, client_id, prompt)
SELECT sqlc.arg(delivery_id), COALESCE(CAST(sqlc.arg(request_payload) AS BLOB), X''), COALESCE(CAST(sqlc.arg(response_content) AS BLOB), X''), COALESCE(CAST(sqlc.arg(resolved_content) AS BLOB), X''), COALESCE(CAST(sqlc.arg(plan_approval_settings) AS BLOB), X''), sqlc.arg(source_seq), sqlc.arg(reserved_seq), sqlc.arg(span_lines), sqlc.arg(follow_up), sqlc.arg(follow_up_kind), sqlc.arg(follow_up_order), sqlc.arg(non_blocking), sqlc.arg(agent_session_id), sqlc.arg(input_id), COALESCE(CAST(sqlc.arg(decision) AS BLOB), X''), sqlc.arg(by_leapmux), sqlc.arg(client_id), COALESCE(CAST(sqlc.arg(prompt) AS BLOB), X'')
WHERE EXISTS (SELECT 1 FROM control_requests
WHERE agent_id = sqlc.arg(agent_id) AND request_id = sqlc.arg(request_id) AND claim_token = sqlc.arg(claim_token)
AND payload = COALESCE(CAST(sqlc.arg(request_payload) AS BLOB), X'')
AND agent_session_id = sqlc.arg(agent_session_id));

-- name: StoreBlockingControlResponseAnswer :execrows
-- Retain the answer for an in-memory blocking control request. The caller
-- verifies (agent_id, request_id, claim_token, request_payload, agent_session_id)
-- against controls while holding lockControlMutation.
INSERT INTO control_response_payloads (delivery_id, request_payload, response_content, resolved_content, plan_approval_settings, source_seq, reserved_seq, span_lines, follow_up, follow_up_kind, non_blocking, agent_session_id, input_id, decision, by_leapmux, client_id, prompt)
VALUES (sqlc.arg(delivery_id), COALESCE(CAST(sqlc.arg(request_payload) AS BLOB), X''), COALESCE(CAST(sqlc.arg(response_content) AS BLOB), X''), COALESCE(CAST(sqlc.arg(resolved_content) AS BLOB), X''), COALESCE(CAST(sqlc.arg(plan_approval_settings) AS BLOB), X''), sqlc.arg(source_seq), sqlc.arg(reserved_seq), sqlc.arg(span_lines), sqlc.arg(follow_up), sqlc.arg(follow_up_kind), sqlc.arg(non_blocking), sqlc.arg(agent_session_id), sqlc.arg(input_id), COALESCE(CAST(sqlc.arg(decision) AS BLOB), X''), sqlc.arg(by_leapmux), sqlc.arg(client_id), COALESCE(CAST(sqlc.arg(prompt) AS BLOB), X''));

-- name: GetControlResponseAnswer :one
SELECT * FROM control_response_answers
WHERE agent_id = ? AND request_id = ? AND claim_token = ?;

-- name: ListControlResponsesAwaitingRecording :many
-- A delivered response still needs recording after its original request disappears.
SELECT * FROM control_response_answers
WHERE agent_id = sqlc.arg(agent_id) AND state = sqlc.arg(state)
ORDER BY source_seq, request_id, claim_token;

-- name: ListAutomaticAnswersAwaitingRecording :many
-- The delivered answers of LeapMux itself. No client sees their requests, so no
-- client asks the Worker to record them.
SELECT * FROM control_response_answers
WHERE by_leapmux = 1 AND state = sqlc.arg(state)
ORDER BY agent_id, source_seq, request_id, claim_token;

-- name: ListControlResponsesAwaitingRecordingByAgentIDs :many
SELECT * FROM control_response_answers
WHERE agent_id IN (sqlc.slice('agent_ids')) AND state = sqlc.arg(state)
ORDER BY source_seq, request_id, claim_token;

-- name: ListControlResponseAnswersByAgentIDs :many
SELECT * FROM control_response_answers
WHERE agent_id IN (sqlc.slice('agent_ids'));

-- name: GetControlResponseQuestionAnswersForInput :many
-- The request payloads and answers that queued one question-answer input, in
-- group order. Resolution builds the single provider reply from all of them.
SELECT p.request_payload, p.follow_up
FROM control_response_payloads p CROSS JOIN control_deliveries d
WHERE p.delivery_id = d.id AND d.agent_id = ? AND p.input_id = ? AND p.input_id <> ''
ORDER BY p.follow_up_order ASC, p.delivery_id ASC;

-- name: GetControlResponseSourcesForInput :many
-- Returns every control delivery linked to one queued input, ordered by
-- group position. Non-question inputs reject more than one row in Go.
-- CROSS JOIN starts from matching input payloads. An agent-first join scans its delivery history.
SELECT p.agent_session_id, d.state, p.execution_session_id
FROM control_response_payloads p CROSS JOIN control_deliveries d
WHERE p.delivery_id = d.id AND d.agent_id = ? AND p.input_id = ? AND p.input_id <> ''
ORDER BY p.follow_up_order ASC, p.delivery_id ASC;

-- name: RecordControlResponseExecutionSession :execrows
-- Record the session created by an approved context replacement once.
-- The nonempty input predicate selects the partial index and excludes unrelated empty input IDs.
UPDATE control_response_payloads SET execution_session_id = sqlc.arg(execution_session_id)
WHERE input_id = sqlc.arg(input_id) AND input_id <> ''
AND agent_session_id = sqlc.arg(agent_session_id)
AND execution_session_id = '' AND EXISTS (
    SELECT 1 FROM control_deliveries d WHERE d.id = control_response_payloads.delivery_id
    AND d.agent_id = sqlc.arg(agent_id) AND d.state = sqlc.arg(state)
);
