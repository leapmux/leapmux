package hermes

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func storedCall(id, name, arguments string) object {
	return object{"id": id, "function": object{"name": name, "arguments": arguments}}
}

// One stored message can hold reasoning, text and several calls. Each is a row.
func TestTheTranscriptOfAChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages(
		object{"row_id": 1, "role": "system", "content": "You are a child."},
		object{"row_id": 2, "role": "user", "content": "Look around the house."},
		object{"row_id": 3, "role": "assistant", "content": "Two steps.", "reasoning": "First I look.", "tool_calls": []any{
			storedCall("c1", "terminal", `{"command":"ls"}`), storedCall("c2", "tool_call", `{"calls":[{"name":"read_file","arguments":{"path":"a"}}]}`), storedCall("", "terminal", `{}`),
		}},
		object{"row_id": 4, "role": "tool", "tool_call_id": "c1", "tool_name": "terminal", "content": `{"exit_code":1}`},
		object{"row_id": 5, "role": "tool", "tool_call_id": "c2", "tool_name": "tool_call", "content": `{"content":"text"}`},
		object{"row_id": 6, "role": "tool", "tool_call_id": "lost", "tool_name": "terminal", "content": "plain"},
		object{"row_id": 7, "role": "assistant", "content": "", "tool_calls": []any{storedCall("c3", "terminal", `{"command":"sleep 60"}`)}},
	)
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	sink := r.childSink("child-1")
	rows := sink.Messages()
	keys := agenttestKeys(rows)
	assert.Equal(t, []string{"row:2", "row:3:reasoning", "row:3:text", "row:3:call:0", "row:3:call:1", "row:4", "row:5", "row:6", "row:7:call:0"}, keys)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, rows[0].LandmarkKind)
	assert.JSONEq(t, `{"toolCallIndex":1}`, string(rows[4].SupplementalContent))
	assert.EqualValues(t, 3, jsonOf(t, rows[4].Content)["row_id"], "the row keeps the whole native message")
	assert.Equal(t, "read_file", rows[4].SpanType, "the row shows the tool that the wrapper calls")
	assert.Equal(t, agent.MessageCompletionError, rows[5].Completion)
	assert.Equal(t, "read_file", rows[6].SpanType)
	assert.Equal(t, agent.MessageCompletionComplete, rows[6].Completion)
	assert.True(t, rows[7].NoSpan)
	for _, row := range rows {
		assert.Equal(t, "child-1", row.AgentSessionID)
	}

	r.emit("subagent.complete", "", child("child-1", "Look around the house.", object{"status": "timeout"}))
	r.settle()
	rows = sink.Messages()[len(keys):]
	require.Len(t, rows, 2)
	assert.Equal(t, "row:7:call:0:unfinished", rows[0].IdempotencyKey, "the child left a call without a result")
	assert.Equal(t, agent.MessageCompletionError, rows[0].Completion)
	assert.JSONEq(t, `{"toolCallIndex":0}`, string(rows[0].SupplementalContent))
	assert.Equal(t, 3, agenttest.MessageToolUseCount(t, rows[1]))
}

func agenttestKeys(rows []agenttest.Message) []string {
	var keys []string
	for _, row := range rows {
		keys = append(keys, row.IdempotencyKey)
	}
	return keys
}

// A compaction of the child stores the recent messages again, and a summary for
// the model.
func TestACompactionOfAChild(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	prompt := object{"row_id": 2, "message_uid": "u1", "role": "user", "content": "Look around the house."}
	step := object{"row_id": 3, "message_uid": "u2", "role": "assistant", "content": "Step one."}
	r.childMessages(prompt, step)
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	r.childMessages(
		object{"row_id": 10, "message_uid": "u1", "role": "user", "content": "Look around the house."},
		object{"row_id": 11, "message_uid": "u9", "role": "assistant", "content": "[CONTEXT COMPACTION — REFERENCE ONLY] Earlier turns were compacted."},
		object{"row_id": 12, "message_uid": "u2", "role": "assistant", "content": "Step one."},
		object{"row_id": 13, "message_uid": "u3", "role": "assistant", "content": "Step two."},
	)
	r.advance(childPollInterval)
	r.settle()
	sink := r.childSink("child-1")
	assert.Equal(t, []string{"row:2", "row:3:text", "row:13:text"}, agenttestKeys(sink.Messages()))
	notices := sink.LeapMuxNotifications()
	require.Len(t, notices, 1)
	assert.Equal(t, contracts.NotificationTypeCompactionEnded, notices[0][contracts.NotificationFieldType])
	assert.Empty(t, compactionEnds(r), "the parent was not compacted")
}

// The model of the parent can also write to its child.
func TestAMessageOfTheParentToAChildIsARow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.childMessages(
		object{"row_id": 1, "role": "user", "content": " "},
		object{"row_id": 2, "role": "user", "display_kind": "steer", "content": "[OUT-OF-BAND USER MESSAGE]\nHurry.\n[/OUT-OF-BAND USER MESSAGE]"},
	)
	r.emit("subagent.start", "a1", child("child-1", "Look around the house.", nil))
	r.settle()
	rows := r.childSink("child-1").Messages()
	require.Len(t, rows, 1)
	assert.JSONEq(t, `{"content":"Hurry."}`, string(rows[0].Content))
}

func TestSteerText(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"Plain.": "Plain.",
		"[OUT-OF-BAND USER MESSAGE - from the user]\nOne.\nTwo.\n[/OUT-OF-BAND USER MESSAGE]": "One.\nTwo.",
		"[OUT-OF-BAND USER MESSAGE]\nWithout an end":                                          "Without an end",
		"[OUT-OF-BAND USER MESSAGE] on one line":                                              "[OUT-OF-BAND USER MESSAGE] on one line",
		"  ":                                                                                  "",
	} {
		assert.Equal(t, want, steerText(raw), raw)
	}
}

func TestHistoryMessageText(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`{"content":"Text."}`: "Text.",
		`{"content":[{"type":"text","text":"One "},{"type":"image_url","image_url":{}},{"type":"text","text":"two."}]}`: "One two.",
		`{"content":null}`: "", `{}`: "", `{"content":7}`: "",
	} {
		var message historyMessage
		require.NoError(t, json.Unmarshal([]byte(raw), &message))
		assert.Equal(t, want, message.text(), raw)
		assert.Equal(t, raw, string(message.Raw))
	}
	assert.Equal(t, "a", historyMessage{Reasoning: "a", ReasoningContent: "b"}.reasoningText())
	assert.Equal(t, "b", historyMessage{ReasoningContent: "b"}.reasoningText())
	var message historyMessage
	assert.Error(t, json.Unmarshal([]byte(`{"row_id":"x"}`), &message))
}

func TestWrappedCallNames(t *testing.T) {
	t.Parallel()
	name := func(tool, arguments string) string {
		var call historyToolCall
		call.Function.Name, call.Function.Arguments = tool, arguments
		return call.name()
	}
	assert.Equal(t, "terminal", name("terminal", `{"calls":[{"name":"x"}]}`))
	assert.Equal(t, "read_file", name("tool_call", `{"calls":[{"name":"read_file"}]}`))
	for _, arguments := range []string{`{"calls":[{"name":"a"},{"name":"b"}]}`, `{"calls":[]}`, `{"calls":[{"name":""}]}`, "not json"} {
		assert.Equal(t, "tool_call", name("tool_call", arguments), arguments)
	}
}

func TestToolResultFailed(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		`{"error":"no such file"}`: true, `{"exit_code":2}`: true, `{"success":false}`: true, `{"status":"error"}`: true, `{"status":"blocked"}`: true,
		`{"error":null,"exit_code":0}`: false, `{"error":""}`: false, `{"success":true}`: false, `{"output":"error"}`: false, "Error: text": false, "": false, `["error"]`: false,
	} {
		assert.Equal(t, want, toolResultFailed(raw), raw)
	}
}
