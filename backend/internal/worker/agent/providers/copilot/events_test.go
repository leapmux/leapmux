package copilot

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newNativeCopilotForEvents builds an agent that reads the event stream without a
// process. The connection is present but unstarted, so every field the dispatch reads
// resolves and no request can leave.
func newNativeCopilotForEvents(t *testing.T) (*Agent, *agenttest.Sink) {
	t.Helper()
	sink := &agenttest.Sink{}
	a := &Agent{
		copilotConnection: &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "copilot-events", Ctx: t.Context(), Stdin: agenttest.FailingStdin{}}),
		}},
		sink:      agent.NewProviderServices(sink),
		sessionID: "session-1",
		options:   optionmap.Map{},
	}
	return a, sink
}

// nativeCopilotEvent frames one session event exactly as the runtime sends it, for the
// session newNativeCopilotForEvents opens.
func nativeCopilotEvent(t *testing.T, agentID, eventType string, data any) []byte {
	t.Helper()
	return nativeCopilotSessionEvent(t, "session-1", agentID, eventType, data)
}

// nativeCopilotSessionEvent frames one session event for a named session, which is what
// a test against a LIVE agent needs: that agent's identity is a generated one.
func nativeCopilotSessionEvent(t *testing.T, sessionID, agentID, eventType string, data any) []byte {
	t.Helper()
	event := map[string]any{"id": eventType + "-id", "type": eventType, "data": data}
	if agentID != "" {
		event["agentId"] = agentID
	}
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session.event",
		"params": map[string]any{"sessionId": sessionID, "event": event},
	})
	require.NoError(t, err)
	return raw
}

// copilotBackgroundRow reads one registry row by key.
func copilotBackgroundRow(t *testing.T, sink *agenttest.Sink, rowKey string) (bgtask.Item, bool) {
	t.Helper()
	for _, row := range sink.BackgroundTasks() {
		if row.RowKey == rowKey {
			return row, true
		}
	}
	return bgtask.Item{}, false
}

func TestNativeCopilotToolCallOpensAndClosesItsSpan(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolView,
		"arguments": map[string]any{"path": "/project/main.go"},
	}))
	require.Equal(t, []string{"tool-1"}, sink.ReservedColorSpans())
	require.Equal(t, contracts.CopilotToolView, sink.GetSpanType("tool-1"))

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-1", "success": true,
		"result": map[string]any{"content": "package main"},
	}))
	messages := sink.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, "tool-1", messages[0].SpanID)
	assert.False(t, messages[0].Closing)
	assert.Equal(t, "tool-1", messages[1].SpanID)
	assert.True(t, messages[1].Closing)
	assert.Equal(t, contracts.CopilotToolView, messages[1].SpanType)
	assert.Empty(t, messages[1].Completion, "a successful tool result is not an error")
	assert.Contains(t, sink.ClosedSpans(), "tool-1")
}

func TestNativeCopilotFailedToolResultCarriesTheErrorCompletion(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolBash, "arguments": map[string]any{"command": "false"},
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-1", "success": false,
		"error": map[string]any{"message": "the command failed"},
	}))
	messages := sink.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, agent.MessageCompletionError, messages[1].Completion)
}

// A REFUSED call never ran, and the runtime states that with a structured error code:
// `rejected` for the user's own refusal, and `denied` for a refusal of the permission
// service, which is also how a Deny answer with feedback arrives. Each error object
// below is copied from a native `tool.execution_complete` event.
//
// The completion column is LeapMux's own statement about the row, and the browser
// draws an `Error` header from it in place of the row's own outcome. An error
// completion on a refused call therefore heads the declined row as an error.
func TestNativeCopilotRefusedToolResultCarriesNoErrorCompletion(t *testing.T) {
	t.Parallel()
	for _, refusal := range []struct{ code, message string }{
		{code: "rejected", message: "The user rejected this tool call."},
		{code: "denied", message: "The user rejected this tool call. User feedback: Keep the file."},
		{code: "denied", message: "Permission denied and could not request permission from user"},
	} {
		t.Run(refusal.message, func(t *testing.T) {
			t.Parallel()
			a, sink := newNativeCopilotForEvents(t)
			a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
				"toolCallId": "tool-1", "toolName": contracts.CopilotToolBash, "arguments": map[string]any{"command": "rm -f doomed.txt"},
			}))
			a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
				"toolCallId": "tool-1", "success": false,
				"error": map[string]any{"code": refusal.code, "message": refusal.message},
			}))
			messages := sink.Messages()
			require.Len(t, messages, 2)
			assert.True(t, messages[1].Closing, "the refusal still closes the call")
			assert.Empty(t, messages[1].Completion, "a refused call is not an error")
			assert.Contains(t, sink.ClosedSpans(), "tool-1")
		})
	}
}

// The runtime reports a tool that an aborted turn cut short as a failure with the
// `interrupted` code. The row reads as interrupted, so its completion says so.
func TestNativeCopilotInterruptedToolResultCarriesTheInterruptedCompletion(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolBash, "arguments": map[string]any{"command": "sleep 60"},
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-1", "success": false,
		"error": map[string]any{"code": "interrupted", "message": "The execution of this tool, or a previous tool was interrupted."},
	}))
	messages := sink.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, agent.MessageCompletionInterrupted, messages[1].Completion)
}

// The runtime's generic `failure` code is a failure, whatever words it carries.
func TestNativeCopilotFailureCodeCarriesTheErrorCompletion(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolView, "arguments": map[string]any{"path": "/missing.txt"},
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-1", "success": false,
		"error": map[string]any{"code": "failure", "message": "Path does not exist"},
	}))
	messages := sink.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, agent.MessageCompletionError, messages[1].Completion)
}

// A completion whose start this process never saw still reaches the transcript. A
// resumed session replays no earlier event, so the result is all there is.
func TestNativeCopilotUnmatchedToolResultStillReachesTheTranscript(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-orphan", "success": true, "result": map[string]any{"content": "output"},
	}))
	messages := sink.Messages()
	require.Len(t, messages, 1)
	assert.Equal(t, "tool-orphan", messages[0].SpanID)
	assert.True(t, messages[0].Closing)
	assert.Empty(t, messages[0].SpanType, "an unmatched result states no tool name it did not read")
}

// A streaming delta is transient by the runtime's own mark, and the finished message
// arrives separately. Persisting one would repeat that text in the transcript.
func TestNativeCopilotEphemeralDeltasReportProgressWithoutPersisting(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session.event",
		"params": map[string]any{"sessionId": "session-1", "event": map[string]any{
			"id": "event-1", "type": contracts.CopilotEventAssistantMessageDelta, "ephemeral": true,
			"data": map[string]any{"messageId": "message-1", "delta": "partial "},
		}},
	})
	require.NoError(t, err)
	a.HandleOutput(raw)
	assert.Empty(t, sink.Messages(), "an ephemeral event is never stored")
	require.NotEmpty(t, sink.ProgressUpdates())
	assert.Equal(t, "message-1", sink.ProgressUpdates()[0].ScopeID)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "partial and final",
	}))
	require.Len(t, sink.Messages(), 1, "the finished message is the one that is stored")
}

func TestNativeCopilotUsageInfoBroadcastsTheContextCounter(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionUsageInfo, map[string]any{
		"currentTokens": 1200, "tokenLimit": 128000, "messagesLength": 4,
	}))
	usage, ok := sink.LastSessionInfo()[contracts.SessionInfoKeyContextUsage].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, int64(1200), usage[contracts.ContextUsageFieldContextTokens])
	assert.Equal(t, int64(128000), usage[contracts.ContextUsageFieldContextWindow])
}

// A foreign session's event changes nothing, including the turn flag.
func TestNativeCopilotIgnoresAnotherSession(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	raw := fmt.Appendf(nil, `{"method":"session.event","params":{"sessionId":%q,"event":{"type":%q,"data":{}}}}`,
		"other-session", contracts.CopilotEventAssistantTurnStart)
	a.HandleOutput(raw)
	assert.Empty(t, sink.Messages())
	assert.False(t, a.PublishTurnActive().Active)
}

// An interrupted turn that ends while a tool call runs must close that call's span.
func TestNativeCopilotTurnEndClosesAToolThatNeverCompleted(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	start := nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolBash,
		"arguments": map[string]any{"command": "bun test"},
	})
	a.HandleOutput(start)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{"aborted": true}))

	messages := sink.Messages()
	require.GreaterOrEqual(t, len(messages), 3)
	// The call closes BEFORE the turn-end divider, so the transcript reads in the
	// order the work happened.
	assert.True(t, messages[len(messages)-1].TurnEnd)
	closing := messages[len(messages)-2]
	assert.True(t, closing.Closing, "the turn end closes the call it interrupted")
	assert.Equal(t, "tool-1", closing.SpanID)
	assert.Equal(t, contracts.CopilotToolBash, closing.SpanType)
	assert.Equal(t, agent.MessageCompletionInterrupted, closing.Completion)
	// The row is the agent's own start frame, byte for byte. Copilot sent no result,
	// so LeapMux states the outcome in its completion column and invents nothing.
	assert.JSONEq(t, string(start), string(closing.Content))
	assert.Contains(t, sink.ClosedSpans(), "tool-1")
	assert.Equal(t, []string{"turn_active:true", "turn_end", "reset_spans", "turn_active:false"}, sink.TurnLifecycle())
}

// copilotTurnEndToolUses reads the tool count that the Worker stores beside the
// turn-end row. The completion sound reads the same number: a turn that states no
// count plays the sound although it used no tool.
func copilotTurnEndToolUses(t *testing.T, sink *agenttest.Sink) (int, bool) {
	t.Helper()
	var ends []agenttest.Message
	for _, message := range sink.Messages() {
		if message.TurnEnd {
			ends = append(ends, message)
		}
	}
	require.NotEmpty(t, ends, "the turn must end")
	var fields map[string]json.RawMessage
	if len(ends[len(ends)-1].Metadata) == 0 || json.Unmarshal(ends[len(ends)-1].Metadata, &fields) != nil {
		return 0, false
	}
	raw, ok := fields[contracts.MessageMetadataFieldToolUses]
	if !ok {
		return 0, false
	}
	var count int
	require.NoError(t, json.Unmarshal(raw, &count))
	return count, true
}

func nativeCopilotToolStart(t *testing.T, agentID, id, name string) []byte {
	t.Helper()
	return nativeCopilotEvent(t, agentID, contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": id, "toolName": name, "arguments": map[string]any{"command": "true"},
	})
}

func TestNativeCopilotTurnEndStatesZeroToolUsesForATextOnlyTurn(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	count, ok := copilotTurnEndToolUses(t, sink)
	require.True(t, ok, "a turn without tools must state an explicit zero")
	assert.Zero(t, count)
}

func TestNativeCopilotTurnEndCountsTheToolCallsOfTheTurnItself(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotToolStart(t, "", "bash-1", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "task-1", "toolName": contracts.CopilotToolTask,
		"arguments": map[string]any{"name": "Reviewer", "prompt": "Review."},
	}))
	a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventSubagentStarted, map[string]any{
		"toolCallId": "task-1", "agentName": "reviewer", "agentDisplayName": "Reviewer",
	}))
	// The subagent's own calls belong to its transcript and never to the parent turn.
	a.HandleOutput(nativeCopilotToolStart(t, "agent-1", "child-bash-1", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotToolStart(t, "agent-1", "child-bash-2", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	count, ok := copilotTurnEndToolUses(t, sink)
	require.True(t, ok)
	assert.Equal(t, 2, count, "the parent turn ran the shell call and the Task call")
}

func TestNativeCopilotToolCountRestartsForTheNextTurn(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotToolStart(t, "", "bash-1", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	count, ok := copilotTurnEndToolUses(t, sink)
	require.True(t, ok)
	require.Equal(t, 1, count)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	count, ok = copilotTurnEndToolUses(t, sink)
	require.True(t, ok)
	assert.Zero(t, count, "the second turn used no tool")
}

// A context clear or a goal clear replaces the session while a run is in flight. The calls
// that the outgoing session counted belong to it, so the first turn of the replacement
// starts from zero. Otherwise a text-only turn would state the old count and ring the
// completion sound.
func TestNativeCopilotToolCountDoesNotSurviveAReplacedSession(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotToolStart(t, "", "bash-1", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotToolStart(t, "", "bash-2", contracts.CopilotToolBash))

	a.forgetNativeSessionState("")

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	count, ok := copilotTurnEndToolUses(t, sink)
	require.True(t, ok, "a turn without tools states an explicit zero")
	assert.Zero(t, count, "the new session used no tool")
}

// A stop reaches the same sweep, so a card does not survive the process that drew it.
func TestNativeCopilotStopClosesAToolThatNeverCompleted(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "tool-1", "toolName": contracts.CopilotToolBash,
		"arguments": map[string]any{"command": "bun test"},
	}))
	a.clearNativeChildren(agent.MessageCompletionInterrupted, bgtask.StatusStopped)

	closing := sink.Messages()[len(sink.Messages())-1]
	assert.True(t, closing.Closing)
	assert.Equal(t, "tool-1", closing.SpanID)
	assert.Equal(t, agent.MessageCompletionInterrupted, closing.Completion)
	assert.Contains(t, sink.ClosedSpans(), "tool-1")
}

// The runtime reports its own session metadata and its feature flags on separate
// methods. Neither carries conversation, and a single trivial turn sends ten of the
// first, so persisting them fills the transcript with rows a reader cannot use.
func TestNativeCopilotDropsFramesThatCarryNoConversation(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput([]byte(`{"jsonrpc":"2.0","method":"session.lifecycle","params":{"type":"session.updated","sessionId":"session-1","metadata":{"modifiedTime":"2026-09-14T02:22:55.613Z"}}}`))
	a.HandleOutput([]byte(`{"jsonrpc":"2.0","method":"host.event","params":{"scope":{"type":"session","sessionId":"session-1"},"kind":"feature_flag_changed","payload":{"revision":1,"flags":{"SANDBOX":true}}}}`))
	a.HandleOutput(nativeCopilotEvent(t, "", "session.usage_checkpoint", map[string]any{
		"totalNanoAiu": 12199400000, "totalPremiumRequests": 1,
	}))
	// Copilot CLI 1.0.103 records the prompt state behind a mode change. The
	// record is bookkeeping, and its content repeats the mode notice.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventInstructionUpdate, map[string]any{
		"content":   "<mode_changed_notice>\nPlan mode is no longer active.\n</mode_changed_notice>",
		"authority": "runtime", "lifetime": "persistent", "name": "mode-state",
	}))

	assert.Empty(t, sink.Messages(), "none of the four belongs in the transcript")
}

// The runtime's model-call trace and its hook plumbing describe the runtime rather
// than the work. One ordinary turn sends ten of these frames, and each one reached the
// reader as a raw-JSON row.
func TestNativeCopilotDropsItsOwnModelTraceAndHooks(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	for _, eventType := range []string{
		"model.turn_started",
		"model.model_call_started",
		"model.captured_assignment_context",
		"model.model_call_success",
		"model.message",
		"model.response",
		"model.turn_ended",
		"model.messages_snapshot",
		"hook.start",
		"hook.end",
	} {
		a.HandleOutput(nativeCopilotEvent(t, "", eventType, map[string]any{"kind": eventType}))
	}

	assert.Empty(t, sink.Messages(), "the runtime's own trace belongs in no transcript row")
}

// EVERY family the contract lists, not the two the worker used to test. The browser
// hides all six, so a stored row for any of them is a row nobody ever sees -- and it
// still spends a message seq and a slot in the chat-history page budget.
//
// The families come from the contract rather than from a list here, so a seventh one
// added later fails this test until the worker drops it too.
func TestNativeCopilotDropsEveryRuntimeTraceFamily(t *testing.T) {
	t.Parallel()
	// An empty table would pass every case below without running one.
	require.NotEmpty(t, contracts.CopilotEventPrefixKeys)

	for _, prefix := range contracts.CopilotEventPrefixKeys {
		// A synthetic member, because the four experimental families state no member
		// LeapMux draws a row for. The worker answers on the prefix alone, which is
		// the whole point of a family.
		eventType := prefix + "probe"
		t.Run(eventType, func(t *testing.T) {
			t.Parallel()
			a, sink := newNativeCopilotForEvents(t)

			a.HandleOutput(nativeCopilotEvent(t, "", eventType, map[string]any{"kind": eventType}))

			assert.True(t, copilotEventIsRuntimeTrace(eventType), "the family is runtime trace")
			assert.Empty(t, sink.Messages(), "a member of this family belongs in no transcript row")
		})
	}
}

// The retry notice carries the model failure, so the failure frame needs no separate row.
func TestNativeCopilotKeepsTheModelCallFailureInTheRetry(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	raw := copilotVerdictFrame(t, "", contracts.CopilotEventModelCallFailure, true, map[string]any{
		"errorMessage": "the model refused the request",
	})
	a.HandleOutput(raw)

	require.Empty(t, sink.Messages())
	a.HandleOutput(nativeCopilotEvent(t, "", "model.turn_retry", map[string]any{}))
	require.Len(t, sink.LeapMuxNotifications(), 1)
	assert.Equal(t, "the model refused the request", sink.LeapMuxNotifications()[0][contracts.NotificationFieldError])
}

func TestNativeCopilotKeepsReasoningInsideTheFinishedMessage(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "The final answer.",
		"reasoningOpaque": "reasoning-1", "reasoningText": "I checked the answer.",
		"reasoningBlocks": map[string]any{
			"provider": "openai-responses",
			"blocks": []any{map[string]any{
				"type": "reasoning", "id": "reasoning-1",
				"summary": []any{map[string]any{"type": "summary_text", "text": "I checked the answer."}},
			}},
		},
	}))

	messages := sink.Messages()
	require.Len(t, messages, 2, "the native message contains a thought and an answer")
	reasoning, ok := copilotEventOfType(messages[0].Content, contracts.CopilotEventAssistantReasoning)
	require.True(t, ok, "the thought precedes the answer")
	assert.JSONEq(t, `{"reasoningId":"reasoning-1","content":"I checked the answer."}`, string(reasoning))
	answer, ok := copilotEventOfType(messages[1].Content, contracts.CopilotEventAssistantMessage)
	require.True(t, ok)
	assert.Contains(t, string(answer), `"content":"The final answer."`)
}

func TestNativeCopilotReadsTheEmbeddedReasoningSummary(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "The final answer.",
		"reasoningBlocks": map[string]any{
			"provider": "openai-responses",
			"blocks": []any{map[string]any{
				"type": "reasoning", "id": "reasoning-1",
				"summary": []any{map[string]any{"type": "summary_text", "text": "I checked the answer."}},
			}},
		},
	}))

	messages := sink.Messages()
	require.Len(t, messages, 2)
	reasoning, ok := copilotEventOfType(messages[0].Content, contracts.CopilotEventAssistantReasoning)
	require.True(t, ok)
	assert.JSONEq(t, `{"reasoningId":"reasoning-1","content":"I checked the answer."}`, string(reasoning))
}

func TestNativeCopilotDoesNotRepeatStandaloneReasoning(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantReasoning, map[string]any{
		"reasoningId": "reasoning-1", "content": "I checked the answer.",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "The final answer.",
		"reasoningOpaque": "reasoning-1", "reasoningText": "I checked the answer.",
	}))

	messages := sink.Messages()
	require.Len(t, messages, 2, "a finished reasoning event already owns the thought row")
	_, ok := copilotEventOfType(messages[0].Content, contracts.CopilotEventAssistantReasoning)
	require.True(t, ok)
	_, ok = copilotEventOfType(messages[1].Content, contracts.CopilotEventAssistantMessage)
	require.True(t, ok)
}

func TestNativeCopilotSkipsAnEmptyStandaloneReasoningEvent(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantReasoning, map[string]any{
		"reasoningId": "reasoning-1", "content": "",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "The final answer.",
		"reasoningOpaque": "reasoning-1", "reasoningText": "I checked the answer.",
	}))

	messages := sink.Messages()
	require.Len(t, messages, 2)
	_, ok := copilotEventOfType(messages[0].Content, contracts.CopilotEventAssistantReasoning)
	require.True(t, ok)
}

func TestNativeCopilotReasoningIDsHaveALimitAndSessionScope(t *testing.T) {
	t.Parallel()
	a, _ := newNativeCopilotForEvents(t)

	for index := range maxCopilotReasoningIDs + 1 {
		a.rememberReasoning(fmt.Sprintf("reasoning-%d", index))
	}
	require.Len(t, a.reasoningSeen, maxCopilotReasoningIDs)
	assert.False(t, a.sawReasoning("reasoning-0"))
	assert.True(t, a.sawReasoning(fmt.Sprintf("reasoning-%d", maxCopilotReasoningIDs)))
	a.sessionID = "session-2"
	assert.False(t, a.sawReasoning(fmt.Sprintf("reasoning-%d", maxCopilotReasoningIDs)))
}

// The runtime marks every streaming delta ephemeral and emits the assistant message
// only once that message is COMPLETE, so an interrupted turn stored nothing and the
// answer the reader had been watching vanished. Every other provider keeps what the
// model produced, through the same shared buffer.
func TestNativeCopilotKeepsTheAnswerAnInterruptedTurnStreamed(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "0"}))
	// The installed runtime spells BOTH streams' text `deltaContent`. A build that
	// fills `delta` instead is read the same way.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantReasoningDelta, map[string]any{
		"reasoningId": "reasoning-1", "deltaContent": "Weighing ",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantReasoningDelta, map[string]any{
		"reasoningId": "reasoning-1", "deltaContent": "the options.",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "message-1", "delta": "Chapter 1: ",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "message-1", "deltaContent": "the abacus.",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{"aborted": true}))

	var assembled []string
	for _, message := range sink.Messages() {
		if kind, completion := agent.MessageMetadata(agent.MessageContent{Original: message.Content, Completion: message.Completion}); kind != leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED {
			assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, completion,
				"the turn ended before the message did")
			assembled = append(assembled, string(message.Content))
		}
	}
	require.Len(t, assembled, 2, "one reasoning segment and one answer segment")
	assert.Contains(t, assembled[0], "Weighing the options.")
	assert.Contains(t, assembled[1], "Chapter 1: the abacus.")
}

// A turn that ends BY ITSELF with a segment still open produced all the text it was
// going to, so that segment reads as complete rather than as an interruption.
func TestNativeCopilotCompletesASegmentTheTurnEndFindsOpen(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "0"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "message-1", "deltaContent": "All of it.",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	found := false
	for _, message := range sink.Messages() {
		kind, completion := agent.MessageMetadata(agent.MessageContent{Original: message.Content, Completion: message.Completion})
		if kind == leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED {
			continue
		}
		found = true
		assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE, completion)
	}
	assert.True(t, found, "the text the turn streamed is stored")
}

// The runtime's own complete message is the authoritative row, so the deltas it
// replaces must not become a second copy of the same text.
func TestNativeCopilotDropsTheDeltasItsFinishedMessageReplaces(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "0"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "message-1", "deltaContent": "Chapter 1",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "message-1", "content": "Chapter 1, complete.",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	for _, message := range sink.Messages() {
		kind, _ := agent.MessageMetadata(agent.MessageContent{Original: message.Content, Completion: message.Completion})
		assert.Equal(t, leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED, kind,
			"the finished message is the row; its deltas are not a second one")
	}
}

// Copilot 1.0.24 reports the answer's running SIZE on a stream of its own, which
// identifies no message and carries no text. Every report is a running total for the whole
// response, so they all land on one scope: a scope for each event would add the
// totals, and a three-byte answer would count as six.
func TestNativeCopilotCountsTheAnswerSizeOnOneScope(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "0"}))
	for _, size := range []int{1, 2, 3} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantStreamingDelta, map[string]any{
			"totalResponseSizeBytes": size,
		}))
	}

	var scopes []string
	var values []int64
	for _, update := range sink.ProgressUpdates() {
		if update.Operation == agent.ProgressOutputTotal {
			scopes = append(scopes, update.ScopeID)
			values = append(values, update.Value)
			assert.True(t, update.Exact, "the runtime states a byte count, not an estimate")
		}
	}
	assert.Equal(t, []int64{1, 2, 3}, values)
	require.NotEmpty(t, scopes)
	for _, scope := range scopes {
		assert.Equal(t, scopes[0], scope, "one response, one counter")
	}
	for _, message := range sink.Messages() {
		kind, _ := agent.MessageMetadata(agent.MessageContent{Original: message.Content, Completion: message.Completion})
		assert.Equal(t, leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED, kind,
			"a stream that carried no text stores no text")
	}
}

// A method this build does not recognize still reaches the transcript: a frame that
// carries conversation is worse lost than shown as raw JSON.
func TestNativeCopilotKeepsAnUnrecognizedMethod(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	raw := []byte(`{"jsonrpc":"2.0","method":"session.aMethodALaterRuntimeAdds","params":{"sessionId":"session-1"}}`)
	a.HandleOutput(raw)

	require.Len(t, sink.Messages(), 1)
	assert.JSONEq(t, string(raw), string(sink.Messages()[0].Content))
}

// The scope of an accumulating segment is the runtime's own message or reasoning
// identity. The FRAME id is not a substitute: it changes for every delta, so a build
// that omitted both identities would open one segment per delta and store each of them
// as its own assembled message.
func TestNativeCopilotDeltaWithNoMessageIdentityOpensNoSegment(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "0"}))
	for index, text := range []string{"Chapter ", "1."} {
		raw, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "method": "session.event",
			"params": map[string]any{"sessionId": "session-1", "event": map[string]any{
				"id": fmt.Sprintf("frame-%d", index), "type": contracts.CopilotEventAssistantMessageDelta,
				"ephemeral": true, "data": map[string]any{"deltaContent": text},
			}},
		})
		require.NoError(t, err)
		a.HandleOutput(raw)
	}
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	for _, message := range sink.Messages() {
		kind, _ := agent.MessageMetadata(agent.MessageContent{Original: message.Content, Completion: message.Completion})
		assert.Equal(t, leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED, kind,
			"a delta that states no message identity stores no assembled row")
	}
	for _, update := range sink.ProgressUpdates() {
		assert.NotEqual(t, agent.ProgressModelText, update.Operation,
			"a delta with no message identity moves no text counter either")
	}
}

// The runtime sends a separate change event for each settings axis, and one move can
// raise all three. Each event needs a read, and three reads in flight publish a mixed
// snapshot: whichever one finishes last decides, and its view of the other two axes can
// be older than theirs. One read runs, and one more follows it.
func TestNativeCopilotSettingsChangeEventsShareOneRead(t *testing.T) {
	t.Parallel()
	a, _ := newNativeCopilotForEvents(t)
	// Hold every background run at its first step, so the table states what the dispatch
	// registered rather than what a race let through.
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	for _, eventType := range []string{
		contracts.CopilotEventSessionModeChanged,
		contracts.CopilotEventSessionPermissionsChanged,
		contracts.CopilotEventSessionModelChange,
	} {
		a.HandleOutput(nativeCopilotEvent(t, "", eventType, map[string]any{}))
	}

	assert.Equal(t, map[string]bool{copilotReadSettings: true}, a.backgroundWork.InFlight(),
		"three change events start one read, with one more queued behind it")
}

// The objective read takes the same route, and its key keeps it apart from the settings
// read.
func TestNativeCopilotObjectiveChangeEventsShareOneRead(t *testing.T) {
	t.Parallel()
	a, _ := newNativeCopilotForEvents(t)
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	for range 2 {
		a.HandleOutput(nativeCopilotEvent(t, "",
			contracts.CopilotEventSessionAutopilotObjectiveChanged, map[string]any{}))
	}

	assert.Equal(t, map[string]bool{copilotReadGoal: true}, a.backgroundWork.InFlight())
}

// The runtime marks both progress frames "do not store", and they carry the only
// text a running call reports. Dropping them unread left the row blank for the
// whole call.
func TestCopilotNativeEvents_ProgressFramesFeedTheRunningRow(t *testing.T) {
	t.Parallel()

	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress,
		map[string]any{"toolCallId": "call-1", "progressMessage": "Searching the index"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolPartialResult,
		map[string]any{"toolCallId": "call-1", "partialOutput": "match one\nmatch two"}))

	updates := sink.ProgressUpdates()
	// A progress MESSAGE is a whole sentence the runtime wrote, so it states no
	// loss; a partial output is a window on more by definition.
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "Searching the index", false))
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "match one\nmatch two", true))
	// Both frames are ephemeral: neither reaches the transcript.
	assert.Equal(t, 0, sink.MessageCount())
}

// Copilot CLI 1.0.103 streams a running shell call as `tool.shell_output` chunks,
// one per stream and sequence. The live tail joins those chunks. No chunk reaches
// the transcript, because the finished row states the whole output.
func TestCopilotNativeEvents_ShellOutputChunksFeedTheRunningRow(t *testing.T) {
	t.Parallel()

	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted,
		map[string]any{"toolCallId": "call-1", "toolName": "bash"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
		map[string]any{"toolCallId": "call-1", "stream": "stderr", "text": "compiling\n", "sequence": 0}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
		map[string]any{"toolCallId": "call-1", "stream": "stdout", "text": "ok\n", "sequence": 1}))

	updates := sink.ProgressUpdates()
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "compiling\n", false))
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "compiling\nok\n", false))
	assert.Equal(t, 1, sink.MessageCount(), "only the tool start belongs in the transcript")
}

func TestCopilotNativeEvents_JoinsShellOutputWithoutLosingTextBeforeANewline(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted,
		map[string]any{"toolCallId": "call-1", "toolName": "bash"}))
	for i, text := range []string{"compiling main.go", "\n", "", "ok"} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
			map[string]any{"toolCallId": "call-1", "stream": "stdout", "text": text, "sequence": i}))
	}
	beforeStatus := len(sink.ProgressUpdates())
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress,
		map[string]any{"toolCallId": "call-1", "progressMessage": "Still running"}))
	assert.Len(t, sink.ProgressUpdates(), beforeStatus, "a status sentence must not replace shell output")
	updates := sink.ProgressUpdates()
	assert.Equal(t, agent.OutputTailProgress("call-1", "compiling main.go\nok", false), updates[len(updates)-1])
}

func TestCopilotNativeEvents_ShellChunksAndSnapshotsDoNotDuplicateOutput(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotToolStart(t, "", "call-1", contracts.CopilotToolBash))
	for _, text := range []string{"h", "hel"} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolPartialResult,
			map[string]any{"toolCallId": "call-1", "partialOutput": text}))
	}
	updates := sink.ProgressUpdates()
	assert.Equal(t, agent.OutputTailProgress("call-1", "hel", true), updates[len(updates)-1], "snapshots replace rather than append")
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
		map[string]any{"toolCallId": "call-1", "text": "hel", "sequence": 0}))
	beforeSnapshot := len(sink.ProgressUpdates())
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolPartialResult,
		map[string]any{"toolCallId": "call-1", "partialOutput": "hello"}))
	assert.Len(t, sink.ProgressUpdates(), beforeSnapshot, "snapshots do not overwrite the shell stream")
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
		map[string]any{"toolCallId": "call-1", "text": "lo", "sequence": 1}))
	updates = sink.ProgressUpdates()
	assert.Equal(t, agent.OutputTailProgress("call-1", "hello", false), updates[len(updates)-1])
}

func TestCopilotNativeEvents_ShellSequencesRejectRepeatedChunksAndReportMissingOutput(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotToolStart(t, "", "call-1", contracts.CopilotToolBash))
	for _, chunk := range []struct {
		sequence int64
		text     string
	}{
		{0, "first"}, {0, "duplicate"}, {2, "third"}, {1, "late"}, {3, ""}, {4, "last"},
	} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
			map[string]any{"toolCallId": "call-1", "text": chunk.text, "sequence": chunk.sequence}))
	}
	assert.Equal(t, []agent.ProgressUpdate{
		agent.OutputTailProgress("call-1", "first", false),
		agent.OutputTailProgress("call-1", "firstthird", true),
		agent.OutputTailProgress("call-1", "firstthirdlast", true),
	}, sink.ProgressUpdates())
}

func TestCopilotNativeEvents_ShellOutputClipsAtRuneBoundariesAndKeepsTheLossFlag(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotToolStart(t, "", "call-1", contracts.CopilotToolBash))
	for sequence, text := range []string{strings.Repeat("가", copilotLiveOutputLimit), "end"} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
			map[string]any{"toolCallId": "call-1", "text": text, "sequence": sequence}))
	}
	updates := sink.ProgressUpdates()
	require.Len(t, updates, 2)
	for _, update := range updates {
		assert.LessOrEqual(t, len(update.Text), copilotLiveOutputLimit)
		assert.True(t, utf8.ValidString(update.Text))
		assert.True(t, update.Truncated)
	}
	assert.True(t, strings.HasSuffix(updates[1].Text, "가end"))
}

func TestCopilotNativeEvents_ShellOutputKeepsEachCallAndItsChildOwner(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
	a.HandleOutput(nativeCopilotToolStart(t, "", "root-call", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotToolStart(t, "child", "child-call", contracts.CopilotToolBash))
	for sequence, text := range []string{"first", "second"} {
		for _, id := range []string{"root-call", "child-call"} {
			// The start fixes ownership even when a chunk omits agentId.
			a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
				map[string]any{"toolCallId": id, "text": id + text, "sequence": sequence}))
		}
	}
	assert.Equal(t, []agent.ProgressUpdate{
		agent.OutputTailProgress("root-call", "root-callfirst", false),
		agent.OutputTailProgress("root-call", "root-callfirstroot-callsecond", false),
	}, root.ProgressUpdates())
	assert.Equal(t, []agent.ProgressUpdate{
		agent.OutputTailProgress("child-call", "child-callfirst", false),
		agent.OutputTailProgress("child-call", "child-callfirstchild-callsecond", false),
	}, child.ProgressUpdates())
}

func TestCopilotNativeEvents_ShellOutputKeepsConcurrentCallsSeparate(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	const calls = 32
	for i := range calls {
		a.HandleOutput(nativeCopilotToolStart(t, "", fmt.Sprintf("call-%d", i), contracts.CopilotToolBash))
	}
	var writers sync.WaitGroup
	for i := range calls {
		writers.Go(func() {
			id := fmt.Sprintf("call-%d", i)
			for sequence, text := range []string{id + ":", "done"} {
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
					map[string]any{"toolCallId": id, "text": text, "sequence": sequence}))
			}
		})
	}
	writers.Wait()
	latest := make(map[string]agent.ProgressUpdate, calls)
	updates := sink.ProgressUpdates()
	require.Len(t, updates, calls*2)
	for _, update := range updates {
		latest[update.ScopeID] = update
	}
	require.Len(t, latest, calls)
	for i := range calls {
		id := fmt.Sprintf("call-%d", i)
		assert.Equal(t, agent.OutputTailProgress(id, id+":done", false), latest[id])
	}
}

func TestCopilotNativeEvents_ShellOutputEndsWithItsToolCall(t *testing.T) {
	t.Parallel()
	for _, finish := range []string{"completion", "turn-end"} {
		t.Run(finish, func(t *testing.T) {
			t.Parallel()
			a, sink := newNativeCopilotForEvents(t)
			a.HandleOutput(nativeCopilotToolStart(t, "", "call-1", contracts.CopilotToolBash))
			a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
				map[string]any{"toolCallId": "call-1", "text": "old", "sequence": 8}))
			assert.True(t, sink.ProgressUpdates()[0].Truncated, "a late subscription missed the beginning")
			if finish == "completion" {
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted,
					map[string]any{"toolCallId": "call-1", "success": true}))
			} else {
				a.outputMu.Lock()
				a.closeOpenNativeTools(nil, agent.MessageCompletionInterrupted)
				a.outputMu.Unlock()
			}
			assert.Empty(t, a.openTools)
			a.HandleOutput(nativeCopilotToolStart(t, "", "call-1", contracts.CopilotToolBash))
			a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
				map[string]any{"toolCallId": "call-1", "text": "new", "sequence": 0}))
			updates := sink.ProgressUpdates()
			assert.Equal(t, agent.OutputTailProgress("call-1", "new", false), updates[len(updates)-1])
		})
	}
}

func TestCopilotNativeEvents_RootTurnEndPreservesBackgroundChildToolsAndText(t *testing.T) {
	t.Parallel()

	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "root-1"}))
	_, child := startCopilotSubagent(t, a, sink, copilotExecutionBackground)

	// Open a tool and streamed text on both root and running background child.
	a.HandleOutput(nativeCopilotToolStart(t, "", "root-tool", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotToolStart(t, "agent-1", "child-tool", contracts.CopilotToolView))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "root-msg", "deltaContent": "Root partial",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventAssistantMessageDelta, map[string]any{
		"messageId": "child-msg", "deltaContent": "Child partial",
	}))

	childMsgsBeforeRootIdle := len(child.Messages())

	// Aborted root turn ends: only root tool and root streamed text close.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{"aborted": true}))

	assert.NotContains(t, a.openTools, "root-tool")
	assert.Contains(t, a.openTools, "child-tool", "root turn end must preserve background child open tools")
	assert.Len(t, child.Messages(), childMsgsBeforeRootIdle, "root turn end must not flush child streamed text or tools")

	// Child's streamed text survives until markNativeChildIdle flushes it;
	// open child tools stay alive across the background pause.
	a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventSubagentCompleted, map[string]any{"toolCallId": "task-1"}))
	assert.Contains(t, a.openTools, "child-tool", "pausing a background child must keep its open tools alive")
	var sawChildStreamed bool
	for _, msg := range child.Messages()[childMsgsBeforeRootIdle:] {
		if strings.Contains(string(msg.Content), "Child partial") {
			sawChildStreamed = true
			break
		}
	}
	assert.True(t, sawChildStreamed, "child streamed text must flush when child goes idle")

	// Final child failure closes its remaining open tool.
	a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventSubagentFailed, map[string]any{"toolCallId": "task-1"}))
	assert.NotContains(t, a.openTools, "child-tool")
}

func TestCopilotNativeEvents_ShellOutputRejectsInvalidFramesWithoutRetainingUnknownCalls(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	for _, data := range []string{
		`null`, `{"toolCallId":"call-1","text":"bad"}`, `{"toolCallId":"call-1","text":"bad","sequence":-1}`,
		`{"toolCallId":"call-1","text":"bad","sequence":1.5}`, `{"text":"bad","sequence":0}`,
		`{"toolCallId":"call-1","text":"","sequence":0}`,
	} {
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput, json.RawMessage(data)))
	}
	assert.Empty(t, sink.ProgressUpdates())
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput,
		map[string]any{"toolCallId": "unknown", "text": "one chunk", "sequence": 0}))
	assert.Equal(t, []agent.ProgressUpdate{agent.OutputTailProgress("unknown", "one chunk", true)}, sink.ProgressUpdates())
	assert.Empty(t, a.openTools)
}

// The runtime interleaves the two frames, and they say different things. Once a call
// produced output, a sentence about what it DOES must not replace it -- the
// reader watched the lines disappear and a status line take their place.
func TestCopilotNativeEvents_AProgressSentenceDoesNotReplaceOutput(t *testing.T) {
	t.Parallel()

	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted,
		map[string]any{"toolCallId": "call-1", "toolName": "bash"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress,
		map[string]any{"toolCallId": "call-1", "progressMessage": "Starting the build"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolPartialResult,
		map[string]any{"toolCallId": "call-1", "partialOutput": "compiling main.go"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress,
		map[string]any{"toolCallId": "call-1", "progressMessage": "Still building"}))

	updates := sink.ProgressUpdates()
	// The FIRST sentence shows: the call had produced nothing, so it is all there is.
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "Starting the build", false))
	assert.Contains(t, updates, agent.OutputTailProgress("call-1", "compiling main.go", true))
	assert.NotContains(t, updates, agent.OutputTailProgress("call-1", "Still building", false))
}

// A call whose start this process never saw keeps its sentence: there is no record
// that says output arrived, and a blank row states less than the sentence does.
func TestCopilotNativeEvents_AnUnopenedCallKeepsItsProgressSentence(t *testing.T) {
	t.Parallel()

	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress,
		map[string]any{"toolCallId": "call-9", "progressMessage": "Searching"}))

	assert.Contains(t, sink.ProgressUpdates(), agent.OutputTailProgress("call-9", "Searching", false))
}

func TestNewInboxMessageStoresNoRow(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSystemNotification, map[string]any{
		"kind": map[string]any{"type": "new_inbox_message"}, "content": "inbox changed",
	}))
	assert.Empty(t, sink.Messages())
	assert.Empty(t, sink.PersistedNotifications())
}

// copilotEchoAttachment is one attachment of a `user.message` echo, as Copilot
// states it.
func copilotEchoAttachment(name, mimeType string) map[string]any {
	return map[string]any{"type": "blob", "displayName": name, "mimeType": mimeType, "data": "JVBERg=="}
}

// copilotUserMessageEcho frames the echo of a root message. A nil supported list
// leaves the field out.
func copilotUserMessageEcho(t *testing.T, attachments []map[string]any, supported []string) []byte {
	t.Helper()
	data := map[string]any{"content": "Read the attachments.", "attachments": attachments, "messageId": "native-steer", "interactionId": "steer-interaction"}
	if supported != nil {
		data["supportedNativeDocumentMimeTypes"] = supported
	}
	return nativeCopilotEvent(t, "", contracts.CopilotEventUserMessage, data)
}

// Copilot sends a PDF to a model on Chat Completions as its file name alone, and
// the echo of the message states that no document type went to the model as a
// file. The reader learns it from one notice that names each such PDF.
func TestUserMessageEchoReportsAPDFThatTheModelReadsAsAName(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		attachments []map[string]any
		supported   []string
		want        string
	}{
		{name: "one PDF", attachments: []map[string]any{copilotEchoAttachment("report.pdf", "application/pdf")}, supported: []string{},
			want: "Copilot sent only the file name of report.pdf to the model, because the selected model does not read PDF files. Choose another model to send the file itself."},
		{name: "two PDFs beside an image", supported: []string{}, attachments: []map[string]any{
			copilotEchoAttachment("first.pdf", "application/pdf"),
			copilotEchoAttachment("diagram.png", "image/png"),
			copilotEchoAttachment("second.pdf", "Application/PDF"),
		}, want: "Copilot sent only the file names of first.pdf, second.pdf to the model, because the selected model does not read PDF files. Choose another model to send the files themselves."},
		{name: "an unnamed PDF", attachments: []map[string]any{copilotEchoAttachment("", "application/pdf")}, supported: []string{"image/png"},
			want: "Copilot sent only the file name of a PDF file to the model, because the selected model does not read PDF files. Choose another model to send the file itself."},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink := newNativeCopilotForEvents(t)
			a.HandleOutput(copilotUserMessageEcho(t, test.attachments, test.supported))
			assert.Equal(t, []map[string]interface{}{{
				contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
				contracts.NotificationFieldText: test.want,
			}}, sink.LeapMuxNotifications())
			assert.Empty(t, sink.Messages(), "the queue owns the user transcript row")
		})
	}
}

// No notice follows a message whose PDFs reached the model as files, a message
// without a PDF, an echo that does not state the native document types, a
// subagent's echo, or an echo that does not decode.
func TestUserMessageEchoWithoutAnUnreadPDFStatesNothing(t *testing.T) {
	t.Parallel()
	pdf := copilotEchoAttachment("report.pdf", "application/pdf")
	for _, test := range []struct {
		name string
		raw  func(t *testing.T) []byte
	}{
		{"a PDF that the model reads", func(t *testing.T) []byte {
			return copilotUserMessageEcho(t, []map[string]any{pdf}, []string{"application/pdf"})
		}},
		{"an image and a text file", func(t *testing.T) []byte {
			return copilotUserMessageEcho(t, []map[string]any{copilotEchoAttachment("a.png", "image/png"), copilotEchoAttachment("a.txt", "text/plain")}, []string{})
		}},
		{"no attachment", func(t *testing.T) []byte { return copilotUserMessageEcho(t, nil, []string{}) }},
		{"no native document types", func(t *testing.T) []byte { return copilotUserMessageEcho(t, []map[string]any{pdf}, nil) }},
		{"a PDF as a file path", func(t *testing.T) []byte {
			return copilotUserMessageEcho(t, []map[string]any{{"type": "file", "path": "/tmp/report.pdf", "displayName": "report.pdf", "mimeType": "application/pdf"}}, []string{})
		}},
		{"a subagent's echo", func(t *testing.T) []byte {
			return nativeCopilotEvent(t, "agent-1", contracts.CopilotEventUserMessage, map[string]any{
				"content": "Work.", "attachments": []map[string]any{pdf}, "supportedNativeDocumentMimeTypes": []string{},
			})
		}},
		{"attachments that do not decode", func(t *testing.T) []byte {
			return nativeCopilotEvent(t, "", contracts.CopilotEventUserMessage, map[string]any{"content": "Hi.", "attachments": "report.pdf", "supportedNativeDocumentMimeTypes": []string{}})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink := newNativeCopilotForEvents(t)
			a.HandleOutput(test.raw(t))
			assert.Empty(t, sink.LeapMuxNotifications())
		})
	}
}

// The steer echo still settles when the echo also states its attachments.
func TestUserMessageEchoWithAttachmentsStillSettlesTheSteer(t *testing.T) {
	a, sink, _ := newCopilotSteeringAgent(t, copilotSteerScript{})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("Read the attachments.")))
	a.HandleOutput(copilotUserMessageEcho(t, []map[string]any{copilotEchoAttachment("report.pdf", "application/pdf")}, []string{"application/pdf"}))
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
	assert.Empty(t, sink.LeapMuxNotifications())
}

func TestRetryAttemptDiscardsTheFailedText(t *testing.T) {
	t.Parallel()
	// The fixture trims .tmp/verify-c29/copilot/round2/mid/frames.jsonl.
	agenttest.RunRetryAttemptCase(t, agenttest.RetryAttemptCase{
		Name: "native stream retry", FramesPath: "testdata/turn_retry.jsonl",
		NewAgent: func(t *testing.T, sink *agenttest.Sink) func([]byte) {
			t.Helper()
			a, _ := newNativeCopilotForEvents(t)
			a.sink = agent.NewProviderServices(sink)
			return a.HandleOutput
		},
		TextOf: func(row agenttest.Message) (agenttest.RetryAttemptText, bool) {
			if kind, text, completion, ok := agenttest.DecodeAssembledMessage(row.Content); ok && kind == agent.AssembledMessageKindText {
				return agenttest.RetryAttemptText{Text: text, Completion: completion}, true
			}
			data, ok := copilotEventOfType(row.Content, contracts.CopilotEventAssistantMessage)
			if !ok {
				return agenttest.RetryAttemptText{}, false
			}
			return agenttest.RetryAttemptText{Text: providerkit.StringField(data, "content"), Completion: agent.MessageCompletionComplete}, true
		},
		Want:      []agenttest.RetryAttemptText{{Text: "OK", Completion: agent.MessageCompletionComplete}},
		Discarded: []string{"partial "},
	})
}

func TestTurnRetryWritesAFoldedRetryAndResolvesIt(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventModelCallFailure, map[string]any{"errorMessage": `{"message":"The stream broke."}`}))
	a.HandleOutput(nativeCopilotEvent(t, "", "model.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{"messageId": "m2", "deltaContent": "OK"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{"messageId": "m2", "content": "OK"}))
	assert.Equal(t, []map[string]any{
		{"type": "api_retry", "count": 1, "error": "The stream broke."},
		{"type": "api_retry_resolved"},
	}, sink.LeapMuxNotifications())
}

func TestTurnRetryDiscardsOnlyItsAgentsOpenScopes(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{"messageId": "root-text", "deltaContent": "root partial"}))
	a.HandleOutput(nativeCopilotEvent(t, "child", contracts.CopilotEventAssistantMessageDelta, map[string]any{"messageId": "child-text", "deltaContent": "child text"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantStreamingDelta, map[string]any{"totalResponseSizeBytes": 42}))
	a.HandleOutput(nativeCopilotEvent(t, "", "model.turn_retry", map[string]any{}))
	assert.Equal(t, []string{"child-text"}, a.nativeText.ScopeIDs())
	assert.Contains(t, root.ProgressUpdates(), agent.ResetModelScopeProgress("root-text"))
	assert.Contains(t, root.ProgressUpdates(), agent.ResetModelScopeProgress(copilotResponseSizeScope))
	assert.Empty(t, child.LeapMuxNotifications())
	assert.NotContains(t, child.ProgressUpdates(), agent.ResetModelScopeProgress("child-text"))
}

func TestTurnRetryChildEndByToolIDKeepsTheRootRetry(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {
		nativeAgentID: "child", workerAgentID: "worker-child", spawnToolCallID: "spawn", owner: a.sink, sink: agent.NewProviderServices(child),
	}}
	a.HandleOutput(nativeCopilotEvent(t, "", "model.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "child", "assistant.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSubagentCompleted, map[string]any{"toolCallId": "spawn"}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{"messageId": "root", "deltaContent": "OK"}))
	require.Len(t, root.LeapMuxNotifications(), 2)
	assert.Equal(t, "api_retry_resolved", root.LeapMuxNotifications()[1][contracts.NotificationFieldType])
	assert.NotContains(t, a.retries, "child")
}

func TestTurnRetryCountsResetAtEachAgentsEnd(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
	a.HandleOutput(nativeCopilotEvent(t, "", "model.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "child", "assistant.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "child", "assistant.turn_retry", map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessageDelta, map[string]any{"messageId": "next", "deltaContent": "OK"}))
	assert.Len(t, root.LeapMuxNotifications(), 1, "an ended retry must not resolve in the next turn")
	a.HandleOutput(nativeCopilotEvent(t, "child", contracts.CopilotEventSessionIdle, map[string]any{}))
	a.HandleOutput(nativeCopilotEvent(t, "child", "assistant.turn_retry", map[string]any{}))
	notices := child.LeapMuxNotifications()
	require.Len(t, notices, 3)
	assert.Equal(t, 1, notices[0][contracts.NotificationFieldCount])
	assert.Equal(t, 2, notices[1][contracts.NotificationFieldCount])
	assert.Equal(t, 1, notices[2][contracts.NotificationFieldCount])
}

func copilotVerdictFrame(t *testing.T, nativeAgentID, eventType string, ephemeral bool, data any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"method": "session.event", "params": map[string]any{
			"sessionId": "session-1", "event": map[string]any{"type": eventType, "agentId": nativeAgentID, "ephemeral": ephemeral, "data": data},
		},
	})
	require.NoError(t, err)
	return raw
}

func TestEventVerdicts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		event     string
		ephemeral bool
		stored    bool
	}{
		{"agent.interrupted", true, false}, {"prompt_cache_break", true, false}, {"sandbox.decision", true, false},
		{"session.indexed_search", true, false}, {"session.memory_changed", true, false},
		{"permission.assentDetected", false, false}, {"permission.contextualAuthorization", false, false},
		{"permission.messageAuthorization", false, false}, {"permission.messageAuthorizationDegraded", false, false},
		{"permission.messageAuthorizationRead", false, false}, {"session.permission_recovery", false, false},
		{"skill.context_delivered", false, false}, {"skill.context_delivered_ref", false, false},
		{"skill.invoked_ref", false, true}, {"audio", false, true}, {"blob", true, true}, {"image", false, true},
		{"model.turn_failed", false, false}, {"hook.future_trace", false, false}, {"factory.future_trace", false, false},
		{"command.execute", true, false}, {"session_limits_exhausted.requested", true, false},
		{"session.custom_notification", true, true}, {"session.auto_tier_recommendation", true, true},
		{"session.auto_tier_switch_failed", true, true}, {"mcp.oauth_required", true, true}, {"mcp.oauth_completed", true, true},
		{"mcp.headers_refresh_required", true, true}, {"mcp.headers_refresh_completed", true, true},
		{"user_input.completed", false, false}, {"exit_plan_mode.completed", false, false}, {"elicitation.completed", false, false},
		{"sampling.completed", true, false}, {"auto_mode_switch.completed", true, false}, {"permission.completed", true, true},
	} {
		t.Run(tc.event, func(t *testing.T) {
			a, sink := newNativeCopilotForEvents(t)
			raw := copilotVerdictFrame(t, "", tc.event, tc.ephemeral, map[string]any{"requestId": "request", "message": "notice"})
			a.HandleOutput(raw)
			if tc.stored {
				rows := sink.Messages()
				require.Len(t, rows, 1)
				assert.JSONEq(t, string(raw), string(rows[0].Content))
			} else {
				assert.Empty(t, sink.Messages())
			}
		})
	}
}

func TestSystemMessageStoresNoRowForRootOrSubagent(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
	for _, id := range []string{"", "child"} {
		a.HandleOutput(copilotVerdictFrame(t, id, contracts.CopilotEventSystemMessage, false, map[string]any{"content": "system instructions"}))
	}
	assert.Empty(t, root.Messages())
	assert.Empty(t, child.Messages())
}

func TestUnknownEphemeralEventPersists(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	raw := copilotVerdictFrame(t, "", "future_native_notice", true, map[string]any{"value": 7})
	a.HandleOutput(raw)
	require.Len(t, sink.Messages(), 1)
	assert.JSONEq(t, string(raw), string(sink.Messages()[0].Content))
}

func TestNativeShellOutputIsNotAStoredRow(t *testing.T) {
	t.Parallel()
	for _, nativeAgentID := range []string{"", "child"} {
		for _, stream := range []string{"stdout", "stderr", "terminal", ""} {
			t.Run(fmt.Sprintf("agent=%q/stream=%q", nativeAgentID, stream), func(t *testing.T) {
				a, root := newNativeCopilotForEvents(t)
				child := &agenttest.Sink{}
				a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
				data := map[string]any{"toolCallId": "shell", "sequence": 0, "text": strings.Repeat("live 출력\n", 1024)}
				if stream != "" {
					data["stream"] = stream
				} else {
					data["text"] = ""
				}
				a.HandleOutput(copilotVerdictFrame(t, nativeAgentID, "tool.shell_output", true, data))
				assert.Zero(t, len(root.Messages()))
				assert.Zero(t, len(child.Messages()))
				future := copilotVerdictFrame(t, nativeAgentID, "tool.shell_output.future", true, data)
				a.HandleOutput(future)
				target, other := root, child
				if nativeAgentID != "" {
					target, other = child, root
				}
				require.Equal(t, 1, len(target.Messages()), "the known stream type must not suppress an unknown event")
				assert.JSONEq(t, string(future), string(target.Messages()[0].Content))
				assert.Empty(t, other.Messages())
			})
		}
	}
}

func TestLateShellOutputPreservesCanonicalToolRows(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)
	start := nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
		"toolCallId": "shell", "toolName": contracts.CopilotToolBash, "arguments": map[string]any{"command": "run"},
	})
	completed := nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "shell", "success": true, "result": map[string]any{"content": "The command is running."},
	})
	a.HandleOutput(start)
	a.HandleOutput(completed)
	a.HandleOutput(copilotVerdictFrame(t, "", "tool.shell_output", true, map[string]any{
		"toolCallId": "shell", "stream": "stdout", "text": "late output\n", "sequence": 1,
	}))
	rows := sink.Messages()
	require.Equal(t, 2, len(rows))
	assert.JSONEq(t, string(start), string(rows[0].Content))
	assert.JSONEq(t, string(completed), string(rows[1].Content))
	assert.Equal(t, "shell", rows[1].SpanID)
	assert.True(t, rows[1].Closing)
	assert.Empty(t, rows[1].Completion)
}

func TestChildControlFramePersistsInTheChildTranscript(t *testing.T) {
	t.Parallel()
	a, root := newNativeCopilotForEvents(t)
	child := &agenttest.Sink{}
	a.children = map[string]*copilotNativeChild{"child": {nativeAgentID: "child", sink: agent.NewProviderServices(child)}}
	raw := copilotVerdictFrame(t, "child", contracts.CopilotEventUserInputRequested, true, map[string]any{"requestId": "request", "question": "Choose"})
	a.HandleOutput(raw)
	assert.Empty(t, root.Messages())
	require.Len(t, child.Messages(), 1)
	assert.JSONEq(t, string(raw), string(child.Messages()[0].Content))
}

func TestUnknownFramesPersist(t *testing.T) {
	t.Parallel()
	agenttest.AssertUnknownFramePersists(t, []agenttest.UnknownFrameCase{
		{Name: "durable", Frame: copilotVerdictFrame(t, "", "future_event", false, map[string]any{"value": 7})},
		{Name: "ephemeral", Frame: copilotVerdictFrame(t, "", "future_event", true, map[string]any{"value": 7})},
		{Name: "another session", Frame: nativeCopilotSessionEvent(t, "another-session", "", "future_event", map[string]any{"value": 7}), OtherSession: true},
	}, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		t.Helper()
		a, sink := newNativeCopilotForEvents(t)
		a.HandleOutput(tc.Frame)
		return sink
	})
}

func TestNativeCopilotNormalIdlePreservesOpenToolsAndSuppressesDuplicateIdle(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	// Startup idle before any turn emits no divider.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	assert.Empty(t, sink.Messages())

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
	a.HandleOutput(nativeCopilotToolStart(t, "", "tool-bg", contracts.CopilotToolBash))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput, map[string]any{
		"toolCallId": "tool-bg", "text": "running\n", "sequence": 0,
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
	// Duplicate idle produces no second divider.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

	var turnEnds int
	for _, m := range sink.Messages() {
		if m.TurnEnd {
			turnEnds++
		}
		assert.False(t, m.Closing, "normal idle must keep open tools alive")
	}
	assert.Equal(t, 1, turnEnds)
	assert.Empty(t, sink.ClosedSpans())
	assert.Equal(t, []string{"turn_active:false", "turn_active:true", "turn_end", "turn_active:false", "turn_active:false"}, sink.TurnLifecycle())
	assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())

	// Native completion later closes the tool once.
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
		"toolCallId": "tool-bg", "success": true,
	}))
	assert.Equal(t, []string{"tool-bg"}, sink.ClosedSpans())
}

func TestNativeCopilotInterruptedTurnAndIdleInterruptSuppressLateOutputAndCompletion(t *testing.T) {
	t.Parallel()

	t.Run("aborted idle closes tool and suppresses late output and completion", func(t *testing.T) {
		t.Parallel()
		a, sink := newNativeCopilotForEvents(t)
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
		a.HandleOutput(nativeCopilotToolStart(t, "", "tool-1", contracts.CopilotToolBash))
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{"aborted": true}))

		msgsBefore := sink.MessageCount()
		progressBefore := len(sink.ProgressUpdates())

		// Late progress, partial result, shell output, and completion must all be dropped.
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolProgress, map[string]any{
			"toolCallId": "tool-1", "progressMessage": "late status",
		}))
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolPartialResult, map[string]any{
			"toolCallId": "tool-1", "partialOutput": "late partial",
		}))
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput, map[string]any{
			"toolCallId": "tool-1", "text": "late shell\n", "sequence": 1,
		}))
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
			"toolCallId": "tool-1", "success": true,
		}))

		assert.Equal(t, msgsBefore, sink.MessageCount(), "late completion must not duplicate closing row")
		assert.Equal(t, progressBefore, len(sink.ProgressUpdates()), "late output deltas must not revive progress")
	})

	t.Run("idle interrupt closes root tool and suppresses late completion", func(t *testing.T) {
		t.Parallel()
		h := newCopilotRuntimeHarness(t, nil, nil)
		h.agent.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
		h.agent.HandleOutput(nativeCopilotToolStart(t, "", "tool-idle", contracts.CopilotToolBash))
		h.agent.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
		require.Empty(t, h.sink.ClosedSpans())

		require.NoError(t, h.agent.Interrupt(agent.StopContext{}))

		assert.Equal(t, []string{"session.abort"}, h.methods())
		assert.Equal(t, []string{"tool-idle"}, h.sink.ClosedSpans())
		assert.Contains(t, h.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, h.sink.ProgressUpdates(), agent.ResetProgress())
		var foundClosing bool
		for _, m := range h.sink.Messages() {
			if m.Closing && m.SpanID == "tool-idle" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
			}
		}
		assert.True(t, foundClosing, "idle Interrupt must persist an interrupted closing row for the open tool")

		msgsBefore := h.sink.MessageCount()
		progressBefore := len(h.sink.ProgressUpdates())
		h.agent.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolShellOutput, map[string]any{
			"toolCallId": "tool-idle", "text": "late shell\n", "sequence": 1,
		}))
		h.agent.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolCompleted, map[string]any{
			"toolCallId": "tool-idle", "success": true,
		}))
		assert.Equal(t, msgsBefore, h.sink.MessageCount())
		assert.Equal(t, progressBefore, len(h.sink.ProgressUpdates()))
	})
}

func TestNativeCopilotNormalTurnEndClearsResponseSizeScopeAndPreservesOpenToolOutput(t *testing.T) {
	t.Parallel()

	t.Run("root normal turn end clears copilot:response while preserving open tool OutputBytes", func(t *testing.T) {
		t.Parallel()
		a, sink := newNativeCopilotForEvents(t)
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{}))
		a.HandleOutput(nativeCopilotToolStart(t, "", "tool-1", contracts.CopilotToolBash))
		a.sink.ReportProgress(agent.OutputExactTotalProgress("tool-1", 50))
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantStreamingDelta, map[string]any{"totalResponseSizeBytes": 120}))
		require.Equal(t, int64(170), sink.LastSessionInfo()[contracts.SessionInfoKeyOutputBytes])

		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))

		assert.Contains(t, sink.ProgressUpdates(), agent.ResetOutputProgress(copilotResponseSizeScope))
		assert.Equal(t, int64(50), sink.LastSessionInfo()[contracts.SessionInfoKeyOutputBytes],
			"normal turn end must clear copilot:response while keeping open tool OutputBytes alive")
	})

	t.Run("background child pause clears copilot:response while preserving open child tool OutputBytes", func(t *testing.T) {
		t.Parallel()
		a, sink := newNativeCopilotForEvents(t)
		a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventToolStarted, map[string]any{
			"toolCallId": "task-1", "toolName": contracts.CopilotToolTask,
			"arguments": map[string]any{"name": "Worker", "prompt": "Work."},
		}))
		a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventSubagentStarted, map[string]any{
			"toolCallId": "task-1", "agentName": "worker", "agentDisplayName": "Worker", "executionMode": copilotExecutionBackground,
		}))
		child := a.children["agent-1"]
		require.NotNil(t, child)
		childSink := sink.Child(child.workerAgentID)

		a.HandleOutput(nativeCopilotToolStart(t, "agent-1", "child-tool-1", contracts.CopilotToolBash))
		child.sink.ReportProgress(agent.OutputExactTotalProgress("child-tool-1", 40))
		a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventAssistantStreamingDelta, map[string]any{"totalResponseSizeBytes": 80}))
		require.Equal(t, int64(120), childSink.LastSessionInfo()[contracts.SessionInfoKeyOutputBytes])

		a.HandleOutput(nativeCopilotEvent(t, "agent-1", contracts.CopilotEventSubagentCompleted, map[string]any{"toolCallId": "task-1"}))

		assert.Contains(t, childSink.ProgressUpdates(), agent.ResetOutputProgress(copilotResponseSizeScope))
		assert.Equal(t, int64(40), childSink.LastSessionInfo()[contracts.SessionInfoKeyOutputBytes],
			"pausing a background child must clear copilot:response while keeping open child tool OutputBytes alive")
	})
}

func TestNativeCopilotSessionErrorAndAssistantMessageLandmarkKinds(t *testing.T) {
	t.Parallel()
	a, sink := newNativeCopilotForEvents(t)

	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionError, map[string]any{
		"message": "rate limit exceeded",
	}))
	a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantMessage, map[string]any{
		"messageId": "msg-1", "content": "Hello",
	}))

	rows := sink.Messages()
	require.Len(t, rows, 2)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, rows[0].LandmarkKind)
	assert.Empty(t, rows[0].Completion)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, rows[1].LandmarkKind)
}
