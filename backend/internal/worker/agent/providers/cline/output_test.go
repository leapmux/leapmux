package cline

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// feedTurn starts a turn by hand, with no hub command, so a test drives every
// event through HandleOutput.
func (r *rig) feedTurn(t *testing.T) {
	t.Helper()
	r.agent.beginInputTurn()
}

func TestReasoningReachesTheTranscriptBeforeTheText(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "Think ", "redacted": false})
	r.feed(t, eventReasoningDelta, map[string]any{"text": "first.", "redacted": false})
	r.feed(t, eventAssistantDelta, map[string]any{"text": "Hel"})
	r.feed(t, eventAssistantDelta, map[string]any{"text": "lo."})
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "Hello."})
	// Cline sends the reasoning's end after the text's.
	r.feed(t, contracts.ClineEventReasoningFinished, map[string]any{"reasoning": "Think first."})

	messages := r.sink.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, []string{contracts.ClineEventReasoningFinished, contracts.ClineEventAssistantFinished}, rowEvents(t, &r.sink.Sink))
	assert.Equal(t, "Think first.", payloadOf(t, messages[0])["reasoning"])
	assert.Equal(t, "Hello.", payloadOf(t, messages[1])["text"])
}

func TestReasoningWithNoTextKeepsClinesOwnRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "Only thinking."})
	r.feed(t, contracts.ClineEventReasoningFinished, map[string]any{"reasoning": "Only thinking."})
	require.Len(t, r.sink.Messages(), 1)
	assert.Equal(t, []string{contracts.ClineEventReasoningFinished}, rowEvents(t, &r.sink.Sink))
}

func TestReasoningThatNoDeltaStreamedStillReachesTheTranscript(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "Answer."})
	r.feed(t, contracts.ClineEventReasoningFinished, map[string]any{"reasoning": "Reasoning with no stream."})
	assert.Equal(t, []string{contracts.ClineEventAssistantFinished, contracts.ClineEventReasoningFinished}, rowEvents(t, &r.sink.Sink))
}

func TestARedactedReasoningStaysOut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "", "redacted": true})
	r.feed(t, contracts.ClineEventReasoningFinished, map[string]any{"reasoning": ""})
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "  "})
	assert.Zero(t, r.sink.MessageCount())
}

func TestTheNextMessagesReasoningStartsFresh(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "One."})
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "First."})
	// The reasoning's end of the first message never arrives.
	r.feed(t, eventReasoningDelta, map[string]any{"text": "Two."})
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "Second."})
	messages := r.sink.Messages()
	require.Len(t, messages, 4)
	assert.Equal(t, "Two.", payloadOf(t, messages[2])["reasoning"])
}

func TestAToolCallOpensAndClosesItsSpan(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "Run it."})
	r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": contracts.ClineToolRunCommands, "input": map[string]any{"commands": []string{"echo hi"}}})
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_1", "toolName": contracts.ClineToolRunCommands, "update": map[string]any{"stream": "stdout", "chunk": "hi\n"}})
	r.feed(t, contracts.ClineEventToolFinished, map[string]any{"toolCallId": "call_1", "toolName": contracts.ClineToolRunCommands, "output": []any{map[string]any{"query": "echo hi", "result": "hi\n", "success": true}}})

	messages := r.sink.Messages()
	require.Len(t, messages, 3)
	assert.Equal(t, []string{contracts.ClineEventReasoningFinished, contracts.ClineEventToolStarted, contracts.ClineEventToolFinished}, rowEvents(t, &r.sink.Sink))
	assert.Equal(t, "call_1", messages[1].SpanID)
	assert.Equal(t, contracts.ClineToolRunCommands, messages[1].SpanType)
	assert.Equal(t, "call_1", messages[2].SpanID)
	assert.True(t, messages[2].Closing)
	assert.Contains(t, r.sink.ClosedSpans(), "call_1")
	progress := r.sink.ProgressSnapshot()
	assert.Zero(t, progress.OutputBytes, "the call's end completes its output counter")
}

func TestAHooksCopyOfAToolCallIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolName": "read_files"})
	r.feed(t, contracts.ClineEventToolFinished, map[string]any{"toolName": "read_files"})
	assert.Zero(t, r.sink.MessageCount())
}

func TestARepeatedToolStartOpensNoSecondRow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	start := map[string]any{"toolCallId": "call_1", "toolName": "read_files", "input": map[string]any{}}
	r.feed(t, contracts.ClineEventToolStarted, start)
	r.feed(t, contracts.ClineEventToolStarted, start)
	assert.Equal(t, 1, r.sink.MessageCount())
}

func TestTheRunsEndWritesATrimmedTurnEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requestID := r.startTurn(t, "Hello.")
	r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "read_files", "input": map[string]any{}})
	r.emit(contracts.ClineEventToolFinished, map[string]any{"toolCallId": "call_1", "toolName": "read_files", "output": []any{}})
	r.emit(contracts.ClineEventRunCompleted, map[string]any{
		"reason": "completed",
		"result": map[string]any{
			"text": "Done.", "iterations": 2, "finishReason": "completed", "durationMs": 12,
			"usage":     map[string]any{"inputTokens": 10, "outputTokens": 2},
			"messages":  []any{map[string]any{"role": "user"}},
			"toolCalls": []any{map[string]any{"name": "read_files"}},
			"model":     map[string]any{"id": "gpt-5.6", "provider": "openai-native", "info": map[string]any{"contextWindow": 1}},
		},
		"snapshot": map[string]any{"status": "idle"},
	})
	r.hub.reply(requestID, fakeReply{})
	waitFor(t, func() bool { return !r.turnActive() }, "the run's end ends the turn")

	messages := r.sink.Messages()
	last := messages[len(messages)-1]
	require.True(t, last.TurnEnd)
	assert.Equal(t, agent.MessageCompletionComplete, last.Completion)
	payload := payloadOf(t, last)
	assert.NotContains(t, payload, "snapshot")
	result := payload["result"].(map[string]any)
	assert.NotContains(t, result, "messages")
	assert.NotContains(t, result, "toolCalls")
	assert.Equal(t, "Done.", result["text"])
	assert.Equal(t, map[string]any{"id": "gpt-5.6", "provider": "openai-native"}, result["model"])
	metadata := decode(t, last.Metadata)
	assert.EqualValues(t, 1, metadata[contracts.MessageMetadataFieldToolUses], "the turn made one tool call")
	assert.Contains(t, metadata, contracts.MessageMetadataFieldDurationMs)
}

func TestTheRunsEndClosesWhatTheTurnLeftOpen(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requestID := r.startTurn(t, "Hello.")
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
	abort, ok := r.hub.waitCommand(commandRunAbort)
	require.True(t, ok)
	assert.Equal(t, r.sessionID(), abort.str("sessionId"))
	r.emit(eventAssistantDelta, map[string]any{"text": "Partial"})
	r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "run_commands", "input": map[string]any{"commands": []string{"sleep 9"}}})
	r.endRun(t, requestID, contracts.ClineRunReasonAborted)

	messages := r.sink.Messages()
	events := rowEvents(t, &r.sink.Sink)
	assert.Equal(t, []string{
		contracts.ClineEventToolStarted,
		contracts.ClineEventAssistantFinished,
		contracts.ClineEventToolStarted,
		contracts.ClineEventRunAborted,
	}, events, "the cut text, the open call's close and the end")
	assert.Equal(t, agent.MessageCompletionInterrupted, messages[1].Completion)
	assert.Equal(t, "Partial", payloadOf(t, messages[1])["text"])
	assert.True(t, messages[2].Closing)
	assert.Equal(t, agent.MessageCompletionInterrupted, messages[2].Completion)
	assert.Equal(t, agent.MessageCompletionInterrupted, messages[3].Completion)
}

func TestAFailedRunEndsAsAnError(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requestID := r.startTurn(t, "Hello.")
	r.endRun(t, requestID, contracts.ClineRunReasonError)
	messages := r.sink.Messages()
	assert.Equal(t, agent.MessageCompletionError, messages[len(messages)-1].Completion)
}

func TestCompletionOf(t *testing.T) {
	t.Parallel()
	cases := []struct {
		reason      string
		interrupted bool
		want        agent.MessageCompletion
	}{
		{contracts.ClineRunReasonCompleted, false, agent.MessageCompletionComplete},
		{contracts.ClineRunReasonMaxIterations, false, agent.MessageCompletionComplete},
		{contracts.ClineRunReasonAborted, false, agent.MessageCompletionInterrupted},
		{contracts.ClineRunReasonError, false, agent.MessageCompletionError},
		{contracts.ClineRunReasonMistakeLimit, false, agent.MessageCompletionError},
		{"", false, agent.MessageCompletionError},
		{contracts.ClineRunReasonError, true, agent.MessageCompletionInterrupted},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, completionOf(tc.reason, tc.interrupted), "%q interrupted=%v", tc.reason, tc.interrupted)
	}
}

func TestTrimRunEndKeepsAnUnreadableRow(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []byte(`not json`), trimRunEnd([]byte(`not json`)))
	assert.Equal(t, []byte(`{"payload":"text"}`), trimRunEnd([]byte(`{"payload":"text"}`)))
}

func TestRunEndRow(t *testing.T) {
	t.Parallel()
	failed := decode(t, runEndRow("s", runReasonError, "boom"))
	assert.Equal(t, contracts.ClineEventRunFailed, failed["event"])
	assert.Equal(t, map[string]any{"reason": runReasonError, "error": "boom"}, failed["payload"])
	aborted := decode(t, runEndRow("s", runReasonAborted, ""))
	assert.Equal(t, contracts.ClineEventRunAborted, aborted["event"])
	assert.Equal(t, map[string]any{"reason": runReasonAborted}, aborted["payload"])
}

func TestUsageOfTheLeadReachesTheContextReadout(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feed(t, eventUsageUpdated, map[string]any{
		"delta": map[string]any{"inputTokens": 1000, "outputTokens": 50, "cacheReadTokens": 600, "cacheWriteTokens": 100},
		"agent": map[string]any{"kind": "lead"},
	})
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	usage := value.(map[string]any)
	assert.EqualValues(t, 1000, usage[contracts.ContextUsageFieldContextTokens])
	assert.EqualValues(t, 1050000, usage[contracts.ContextUsageFieldContextWindow], "the catalog states the model's window")

	count := r.sink.SessionInfoCount()
	r.feed(t, eventUsageUpdated, map[string]any{"delta": map[string]any{"inputTokens": 5}, "agent": map[string]any{"kind": "teammate"}})
	assert.Equal(t, count, r.sink.SessionInfoCount(), "a teammate's usage is not the lead's context")
	r.feed(t, eventUsageUpdated, map[string]any{
		"delta": map[string]any{"inputTokens": 1000, "outputTokens": 50, "cacheReadTokens": 600, "cacheWriteTokens": 100},
		"agent": map[string]any{"kind": "lead"},
	})
	assert.Equal(t, count, r.sink.SessionInfoCount(), "an unchanged readout broadcasts nothing")
}

func TestUsageWhileASubagentRunsIsTheSubagents(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolCallId": "spawn_1", "toolName": contracts.ClineToolSpawnAgent, "input": map[string]any{"task": "Look."}})
	r.feed(t, eventUsageUpdated, map[string]any{"delta": map[string]any{"inputTokens": 7}, "agent": map[string]any{"kind": "lead"}})
	assert.Zero(t, r.sink.SessionInfoCount())
}

func TestANoticeOfTheLeadIsPersisted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feed(t, contracts.ClineEventSessionNotice, map[string]any{
		"message": "The context exceeded the window.", "noticeType": "status", "reason": "context_overflow_recovery",
		"metadata": map[string]any{"kind": "context_overflow_recovery", "phase": "started"}, "agent": map[string]any{"kind": "lead"},
	})
	r.feed(t, contracts.ClineEventSessionNotice, map[string]any{
		"message": "sub status", "noticeType": "status", "agent": map[string]any{"kind": "subagent"},
	})
	notifications := r.sink.PersistedNotifications()
	require.Len(t, notifications, 1)
	assert.Contains(t, string(notifications[0].Content), "The context exceeded the window.")
}

func TestAMediaRowFollowsItsReasoning(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, eventReasoningDelta, map[string]any{"text": "Draw."})
	r.feed(t, contracts.ClineEventAssistantMedia, map[string]any{"media": map[string]any{"type": "image", "mediaType": "image/png", "data": "AAAA"}})
	assert.Equal(t, []string{contracts.ClineEventReasoningFinished, contracts.ClineEventAssistantMedia}, rowEvents(t, &r.sink.Sink))
}

func TestLiveOutputKeepsTheTail(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "run_commands", "input": map[string]any{}})
	big := strings.Repeat("x", liveOutputLimit)
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_1", "update": map[string]any{"chunk": big}})
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_1", "update": map[string]any{"chunk": "END"}})
	r.agent.Mu.Lock()
	tool := r.agent.out.lead.open["call_1"]
	r.agent.Mu.Unlock()
	require.NotNil(t, tool)
	assert.EqualValues(t, liveOutputLimit+3, tool.total)
	assert.True(t, strings.HasSuffix(tool.tail, "END"))
	assert.LessOrEqual(t, len(tool.tail), liveOutputLimit)
	assert.True(t, tool.tailLost)
}

func TestLastPlanTextIsTheLeadsLastAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "  Plan:\n1. Do it.  "})
	assert.Equal(t, "Plan:\n1. Do it.", r.agent.lastPlanText())
}

func TestEventRowIsClinesEnvelope(t *testing.T) {
	t.Parallel()
	row := decode(t, eventRow("s-1", contracts.ClineEventAssistantFinished, map[string]any{"text": "x"}))
	assert.Equal(t, hubProtocolVersion, row["version"])
	assert.Equal(t, "s-1", row["sessionId"])
	assert.Equal(t, contracts.ClineEventAssistantFinished, row[contracts.ClineEventFieldEvent])
	raw, err := json.Marshal(row[contracts.ClineEventFieldPayload])
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"x"}`, string(raw))
}

// Cline's input count includes the cached tokens. A reading whose cached counts
// exceed it states no negative input, and a model that the catalog does not
// know states no window.
func TestUsageStatesNoNegativeInputAndNoUnknownWindow(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.selection = providerSelection{Provider: "openrouter", Model: "vendor/private-model"}
	})
	r.feed(t, eventUsageUpdated, map[string]any{
		"delta": map[string]any{"inputTokens": 100, "outputTokens": 5, "cacheReadTokens": 150, "cacheWriteTokens": 20},
		"agent": map[string]any{"kind": "lead"},
	})
	value, ok := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	usage := value.(map[string]any)
	assert.EqualValues(t, 100, usage[contracts.ContextUsageFieldContextTokens])
	assert.NotContains(t, usage, contracts.ContextUsageFieldContextWindow, "the catalog states no window for the model")
	assert.EqualValues(t, 0, usage[contracts.ContextUsageFieldInputTokens], "no negative uncached input")
	assert.EqualValues(t, 150, usage[contracts.ContextUsageFieldCacheReadInputTokens])
	assert.EqualValues(t, 20, usage[contracts.ContextUsageFieldCacheCreationInputTokens])
	assert.EqualValues(t, 5, usage[contracts.ContextUsageFieldOutputTokens])
}

func TestRowMetadata(t *testing.T) {
	t.Parallel()
	assert.Nil(t, rowMetadata(nil, nil), "nothing to state")
	ms := int64(12)
	assert.JSONEq(t, `{"`+contracts.MessageMetadataFieldDurationMs+`":12}`, string(rowMetadata(map[string]any{}, &ms)))
	assert.JSONEq(t, `{"`+contracts.SessionInfoKeyContextUsage+`":{"a":1}}`, string(rowMetadata(map[string]any{"a": 1}, nil)))
}

// A result that is not an object, and a model with no catalog details, stay as
// Cline sent them.
func TestTrimRunEndKeepsWhatItCannotTrim(t *testing.T) {
	t.Parallel()
	row := decode(t, trimRunEnd([]byte(`{"event":"run.completed","payload":{"reason":"completed","result":"plain","snapshot":{"status":"idle"}}}`)))
	assert.Equal(t, map[string]any{"reason": "completed", "result": "plain"}, row["payload"], "the snapshot goes; a result that is not an object stays")
	row = decode(t, trimRunEnd([]byte(`{"event":"run.completed","payload":{"result":{"text":"t","model":"gpt-5.6"}}}`)))
	assert.Equal(t, map[string]any{"text": "t", "model": "gpt-5.6"}, row["payload"].(map[string]any)["result"])
}

// A notice with no text shows nothing, and a notice that states no agent is the
// lead's.
func TestANoticeNeedsItsText(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feed(t, contracts.ClineEventSessionNotice, map[string]any{"message": "", "agent": map[string]any{"kind": "lead"}})
	r.feed(t, contracts.ClineEventSessionNotice, map[string]any{"message": "Retrying."})
	notifications := r.sink.PersistedNotifications()
	require.Len(t, notifications, 1)
	assert.Contains(t, string(notifications[0].Content), "Retrying.")
}

// Completed and non-interrupted error runs keep an open tool span and its live
// output progress alive across the turn boundary.
func TestACompletedRunClosesAnOpenCallAsAnError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		reason         string
		wantCompletion agent.MessageCompletion
	}{
		{name: "completed run", reason: contracts.ClineRunReasonCompleted, wantCompletion: agent.MessageCompletionComplete},
		{name: "non-interrupted error run", reason: contracts.ClineRunReasonError, wantCompletion: agent.MessageCompletionError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			requestID := r.startTurn(t, "Hello.")
			r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "run_commands", "input": map[string]any{}})
			r.emit(eventToolUpdated, map[string]any{"toolCallId": "call_1", "update": map[string]any{"chunk": "still running\n"}})
			r.endRun(t, requestID, tc.reason)
			messages := r.sink.Messages()
			require.Len(t, messages, 2)
			assert.False(t, messages[0].Closing)
			assert.True(t, messages[1].TurnEnd)
			assert.Equal(t, tc.wantCompletion, messages[1].Completion)
			assert.Empty(t, r.sink.ClosedSpans())
			assert.NotContains(t, r.sink.TurnLifecycle(), "reset_spans")
			assert.NotContains(t, r.sink.ProgressUpdates(), agent.ResetProgress())
			assert.Positive(t, r.sink.ProgressSnapshot().OutputBytes, "non-interrupted run end must preserve open tool output progress")
			assert.EqualValues(t, 0, decode(t, messages[1].Metadata)[contracts.MessageMetadataFieldToolUses], "an open call is no finished tool use")
		})
	}
}

func TestClineIdleInterruptAndIdleFinishOutputCloseOpenToolsAndResetSpans(t *testing.T) {
	t.Parallel()

	t.Run("idle interrupt closes open lead tool and resets spans and progress", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		requestID := r.startTurn(t, "Hello.")
		r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_idle", "toolName": "run_commands", "input": map[string]any{}})
		r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
		require.Empty(t, r.sink.ClosedSpans())

		require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
		assert.Contains(t, r.sink.ClosedSpans(), "call_idle")
		assert.Contains(t, r.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, r.sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("idle finishOutput closes open lead tool and resets spans and progress", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		requestID := r.startTurn(t, "Hello.")
		r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_exit", "toolName": "run_commands", "input": map[string]any{}})
		r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
		require.Empty(t, r.sink.ClosedSpans())

		r.agent.finishOutput(agent.MessageCompletionInterrupted, "")
		assert.Contains(t, r.sink.ClosedSpans(), "call_exit")
		assert.Contains(t, r.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, r.sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("discarding idle finishOutput resets spans and progress without persisting closing rows", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		requestID := r.startTurn(t, "Hello.")
		r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_discard", "toolName": "run_commands", "input": map[string]any{}})
		r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
		require.Empty(t, r.sink.ClosedSpans())

		msgsBefore := r.sink.MessageCount()
		r.agent.DiscardOutput()
		r.agent.finishOutput(agent.MessageCompletionInterrupted, "")

		assert.Equal(t, msgsBefore, r.sink.MessageCount(), "discarding finishOutput must not persist closing rows")
		assert.Contains(t, r.sink.ClosedSpans(), "call_discard")
		assert.Contains(t, r.sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, r.sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("finishSpawn closes child open tool and resets child spans and progress", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.feedTurn(t)
		r.feed(t, contracts.ClineEventToolStarted, spawnStart("spawn_1", "Run child tool."))
		r.feed(t, eventIterationStarted, map[string]any{"iteration": 1})
		r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_sub_open", "toolName": "run_commands", "input": map[string]any{}})
		r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_sub_open", "update": map[string]any{"chunk": "working\n"}})
		child := r.childSink(t, "spawn_1")
		require.Empty(t, child.ClosedSpans())

		r.feed(t, contracts.ClineEventToolFinished, spawnFinish("spawn_1", "Done.", contracts.ClineRunReasonCompleted))

		assert.Contains(t, child.ClosedSpans(), "call_sub_open")
		assert.Contains(t, child.TurnLifecycle(), "reset_spans")
		assert.Contains(t, child.ProgressUpdates(), agent.ResetProgress())
		var foundClosing bool
		for _, m := range child.Messages() {
			if m.Closing && m.SpanID == "call_sub_open" {
				foundClosing = true
				assert.Equal(t, agent.MessageCompletionError, m.Completion)
			}
		}
		assert.True(t, foundClosing, "finishSpawn must persist a closing row for the child's open tool")
	})
}

// Output of a call that is not open, and output with no text, report nothing.
func TestToolOutputNeedsAnOpenCall(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	before := r.sink.ProgressSnapshot()
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "unknown", "update": map[string]any{"chunk": "x"}})
	r.feed(t, contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "run_commands", "input": map[string]any{}})
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_1", "update": map[string]any{"chunk": ""}})
	r.feed(t, eventToolUpdated, map[string]any{"toolCallId": "call_1", "update": "not an update"})
	assert.Equal(t, before.OutputBytes, r.sink.ProgressSnapshot().OutputBytes)
	r.agent.Mu.Lock()
	tool := r.agent.out.lead.open["call_1"]
	r.agent.Mu.Unlock()
	require.NotNil(t, tool)
	assert.Zero(t, tool.total)
	assert.Empty(t, tool.tail)
}

func TestClineSteerCutAnswerIsInterrupted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	// Trimmed from .tmp/probe/cline/round2/logs/hub-frames.jsonl, frames 16-26.
	r.feed(t, eventAssistantDelta, map[string]any{"text": "CUT-1 CUT-2 CUT-3 CUT-4 "})
	pending := map[string]any{"prompts": []any{map[string]any{"id": "steer-1", "delivery": "steer", "prompt": "Say hi instead."}}}
	r.feed(t, "session.pending_prompts", pending)
	r.feed(t, "session.pending_prompts", pending)
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "CUT-1 CUT-2 CUT-3 CUT-4 "})
	r.feed(t, eventIterationFinished, map[string]any{})
	r.feed(t, "session.pending_prompts", map[string]any{"prompts": []any{}})
	r.feed(t, eventPendingPromptSubmitted, map[string]any{"prompt": map[string]any{"id": "steer-1", "delivery": "steer"}})
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "AFTER-STEER-ANSWER"})
	rows := r.sink.Messages()
	require.Len(t, rows, 2)
	assert.Equal(t, agent.MessageCompletionInterrupted, rows[0].Completion)
	assert.Equal(t, noCompletion, rows[1].Completion)
}

func TestClineSteerReplyRecordsAnUnlistedSteer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	require.NoError(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "Use the second answer."}))
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "The cut answer."})
	rows := r.sink.Messages()
	require.Len(t, rows, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, rows[0].Completion)
}

func TestClineSteerReplyAfterSubmissionDoesNotInterruptTheNextAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.hub.handle(commandSessionSendInput, func(command fakeCommand) fakeReply {
		r.feed(t, "session.pending_prompts", map[string]any{"prompts": []any{map[string]any{"delivery": "steer"}}})
		r.feed(t, eventPendingPromptSubmitted, map[string]any{"prompt": map[string]any{"delivery": "steer"}})
		return fakeReply{Payload: map[string]any{"queued": true}}
	})
	require.NoError(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "Use the second answer."}))
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "The next answer."})
	rows := r.sink.Messages()
	require.Len(t, rows, 1)
	assert.Equal(t, noCompletion, rows[0].Completion)
}

func TestClineReasoningDiscardAtIterationOrCompaction(t *testing.T) {
	t.Parallel()
	for _, compaction := range []bool{false, true} {
		name := "iteration"
		if compaction {
			name = "compaction"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			// Trimmed from .tmp/probe/cline/round2/logs/hub-frames.jsonl, frames 43-56.
			r.feed(t, eventReasoningDelta, map[string]any{"text": "THINK-1 "})
			if compaction {
				r.feed(t, contracts.ClineEventSessionNotice, map[string]any{"message": "Recover from the output limit.", "metadata": map[string]any{"kind": "max_tokens_compaction", "phase": "started"}})
			} else {
				r.feed(t, eventIterationFinished, map[string]any{})
			}
			r.feed(t, eventReasoningDelta, map[string]any{"text": "NEW-THOUGHT"})
			r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "NEW-ANSWER"})
			rows := r.sink.Messages()
			require.Len(t, rows, 2)
			assert.Equal(t, "NEW-THOUGHT", payloadOf(t, rows[0])["reasoning"])
			assert.Contains(t, r.sink.ProgressUpdates(), agent.ResetModelScopeProgress(r.agent.out.lead.progressScope("reasoning")))
		})
	}
}

func TestClineSteerQueueReportsKeepTheNativeCount(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		submitted int
		want      agent.MessageCompletion
	}{
		{"one remains", 1, agent.MessageCompletionInterrupted},
		{"all submitted", 2, noCompletion},
		{"extra submission", 3, noCompletion},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			prompts := map[string]any{"prompts": []any{map[string]any{"delivery": "steer"}, map[string]any{"delivery": "queued"}, map[string]any{"delivery": "steer"}}}
			r.feed(t, eventPendingPrompts, prompts)
			r.feed(t, eventPendingPrompts, prompts)
			r.feed(t, eventPendingPrompts, map[string]any{"prompts": "malformed"})
			r.feed(t, eventPendingPromptSubmitted, map[string]any{"prompt": map[string]any{"delivery": "queued"}})
			for i := 0; i < test.submitted; i++ {
				r.feed(t, eventPendingPromptSubmitted, map[string]any{"prompt": map[string]any{"delivery": "steer"}})
			}
			r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "The answer."})
			rows := r.sink.Messages()
			require.Len(t, rows, 1)
			assert.Equal(t, test.want, rows[0].Completion)
		})
	}
}

func TestClineSteerReplyCannotChangeTheReplacementTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.hub.handle(commandSessionSendInput, func(command fakeCommand) fakeReply {
		r.agent.releaseInputTurn()
		r.agent.beginInputTurn()
		return fakeReply{Payload: map[string]any{"queued": true}}
	})
	require.NoError(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "The old steer."}))
	r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "The replacement answer."})
	rows := r.sink.Messages()
	require.Len(t, rows, 1)
	assert.Equal(t, noCompletion, rows[0].Completion)
}

func TestClineIterationEndStartsNoTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feed(t, eventIterationFinished, map[string]any{})
	assert.False(t, r.turnActive())
	assert.Empty(t, r.sink.Messages())
}

func compactionNotice(phase string) map[string]any {
	return map[string]any{"message": "The native compaction notice.", "metadata": map[string]any{"kind": contracts.ClineNoticeKindAutoCompaction, "phase": phase}}
}

func TestClineCompactionStartIsLiveThenOnlyTheEndPersists(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{contracts.ClineNoticePhaseCompleted, contracts.ClineNoticePhaseSkipped, contracts.ClineNoticePhaseFailed} {
		t.Run(phase, func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			r.feed(t, contracts.ClineEventSessionNotice, compactionNotice(contracts.ClineNoticePhaseStarted))
			assert.Zero(t, r.sink.NotificationCount())
			value, exists := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
			require.True(t, exists)
			assert.Equal(t, map[string]any{}, value)
			r.feed(t, contracts.ClineEventSessionNotice, compactionNotice(phase))
			value, exists = r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
			require.True(t, exists)
			assert.Nil(t, value)
			require.Len(t, r.sink.PersistedNotifications(), 1)
			want := agent.IncompleteCompactionBoundaryNotification()
			if phase == contracts.ClineNoticePhaseCompleted {
				want = agent.CompactionBoundaryNotification()
			}
			assert.Equal(t, want, (clineProvider{}).Classify(r.sink.LastNotification().Content))
		})
	}
}

func TestClineRunEndWithALiveCompactionWritesAFailedEnd(t *testing.T) {
	t.Parallel()
	for _, completion := range []agent.MessageCompletion{agent.MessageCompletionComplete, agent.MessageCompletionError, agent.MessageCompletionInterrupted} {
		t.Run(string(completion), func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			r.feed(t, contracts.ClineEventSessionNotice, compactionNotice(contracts.ClineNoticePhaseStarted))
			r.agent.dispatchMu.Lock()
			r.agent.endTurn(completion, runEndRow(r.sessionID(), runReasonError, "The turn ended."), endTurnOptions{})
			r.agent.dispatchMu.Unlock()
			value, exists := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
			require.True(t, exists)
			assert.Nil(t, value)
			notices := r.sink.Notifications()
			require.Len(t, notices, 1)
			assert.Equal(t, contracts.NotificationTypeCompactionEnded, notices[0][contracts.NotificationFieldType])
			outcome := contracts.CompactionEndOutcomeFailed
			if completion == agent.MessageCompletionInterrupted {
				outcome = contracts.CompactionEndOutcomeAborted
			}
			assert.Equal(t, outcome, notices[0][contracts.NotificationFieldOutcome])
			assert.NotContains(t, notices[0], contracts.NotificationFieldError)
		})
	}
}

func TestClineCompactionDiscardClearsLiveStateWithoutARow(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventSessionNotice, compactionNotice(contracts.ClineNoticePhaseStarted))
	r.agent.DiscardOutput()
	r.agent.dispatchMu.Lock()
	r.agent.endTurn(agent.MessageCompletionInterrupted, runEndRow(r.sessionID(), runReasonAborted, ""), endTurnOptions{})
	r.agent.dispatchMu.Unlock()
	assert.Empty(t, r.sink.Notifications())
	assert.Empty(t, r.sink.Messages())
	value, exists := r.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
	require.True(t, exists)
	assert.Nil(t, value)
}

func TestClineKnownHubEventsStoreNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, event := range []string{eventRunHeartbeat, eventAgentDone, eventUINotify, eventSessionAttached, eventSessionDetached, eventIterationFinished, eventPendingPrompts, eventPendingPromptSubmitted} {
		r.feed(t, event, map[string]any{})
	}
	assert.Empty(t, r.sink.Messages())
	assert.Empty(t, r.sink.PersistedNotifications())
	assert.False(t, r.turnActive())
}

func TestClineRetryResolvesAtTheFirstModelOutput(t *testing.T) {
	t.Parallel()
	for _, event := range []string{eventAssistantDelta, eventReasoningDelta, contracts.ClineEventToolStarted, contracts.ClineEventAssistantFinished, contracts.ClineEventReasoningFinished} {
		t.Run(event, func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			r.feed(t, contracts.ClineEventSessionNotice, map[string]any{"message": "Retry the model.", "metadata": map[string]any{"kind": contracts.ClineNoticeKindProviderErrorRetry, "phase": contracts.ClineNoticePhaseStarted}})
			assert.Empty(t, r.sink.Notifications())
			payload := map[string]any{"text": "A fresh attempt."}
			if event == contracts.ClineEventToolStarted {
				payload = map[string]any{"toolCallId": "retry-tool", "toolName": "read_files", "input": map[string]any{"paths": []string{"file.go"}}}
			}
			if event == contracts.ClineEventReasoningFinished {
				payload = map[string]any{"reasoning": "A fresh thought."}
			}
			r.feed(t, event, payload)
			require.Len(t, r.sink.Notifications(), 1, "the first output resolves before another frame")
			r.feed(t, eventAssistantDelta, map[string]any{"text": " More text."})
			notices := r.sink.Notifications()
			require.Len(t, notices, 1)
			assert.Equal(t, contracts.NotificationTypeApiRetryResolved, notices[0][contracts.NotificationFieldType])
		})
	}
}

func TestClineRetryEndsWithoutResolvingOnTheNextTurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feedTurn(t)
	r.feed(t, contracts.ClineEventSessionNotice, map[string]any{"message": "Retry the model.", "metadata": map[string]any{"kind": contracts.ClineNoticeKindProviderErrorRetry, "phase": contracts.ClineNoticePhaseStarted}})
	r.agent.dispatchMu.Lock()
	r.agent.endTurn(agent.MessageCompletionError, runEndRow(r.sessionID(), runReasonError, "The model failed."), endTurnOptions{})
	r.agent.dispatchMu.Unlock()
	r.feedTurn(t)
	r.feed(t, eventAssistantDelta, map[string]any{"text": "The next turn."})
	assert.Empty(t, r.sink.Notifications())
}

func TestClineMalformedFinalFrameKeepsItsBufferedOutput(t *testing.T) {
	t.Parallel()
	for _, event := range []string{contracts.ClineEventAssistantFinished, contracts.ClineEventReasoningFinished} {
		for _, invalid := range []struct {
			name    string
			payload any
		}{{"string", "malformed"}, {"null", nil}, {"array", []any{}}} {
			t.Run(event+"/"+invalid.name, func(t *testing.T) {
				r := newRig(t)
				r.feedTurn(t)
				delta, key := eventAssistantDelta, "text"
				if event == contracts.ClineEventReasoningFinished {
					delta, key = eventReasoningDelta, "reasoning"
				}
				r.feed(t, delta, map[string]any{"text": "The buffered output."})
				r.feed(t, event, invalid.payload)
				r.agent.dispatchMu.Lock()
				r.agent.endTurn(agent.MessageCompletionInterrupted, runEndRow(r.sessionID(), runReasonAborted, ""), endTurnOptions{})
				r.agent.dispatchMu.Unlock()
				rows := r.sink.Messages()
				require.Len(t, rows, 2)
				assert.Equal(t, "The buffered output.", payloadOf(t, rows[0])[key])
				assert.Equal(t, agent.MessageCompletionInterrupted, rows[0].Completion)
				assert.True(t, rows[1].TurnEnd)
			})
		}
	}
}

func TestClineRetryIgnoresAbsentOutputAndAStoppedRetry(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		name := "retry failed"
		if stopped {
			name = "discarded output"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.feedTurn(t)
			retry := map[string]any{"message": "Retry the model.", "metadata": map[string]any{"kind": contracts.ClineNoticeKindProviderErrorRetry, "phase": contracts.ClineNoticePhaseStarted}}
			r.feed(t, contracts.ClineEventSessionNotice, retry)
			for _, event := range []string{eventAssistantDelta, eventReasoningDelta, contracts.ClineEventAssistantFinished, contracts.ClineEventReasoningFinished} {
				r.feed(t, event, map[string]any{})
			}
			assert.Empty(t, r.sink.Notifications())
			if stopped {
				r.agent.DiscardOutput()
			} else {
				retry["metadata"] = map[string]any{"kind": contracts.ClineNoticeKindProviderErrorRetry, "phase": contracts.ClineNoticePhaseFailed}
				r.feed(t, contracts.ClineEventSessionNotice, retry)
			}
			r.feed(t, eventAssistantDelta, map[string]any{"text": "A later output."})
			assert.Empty(t, r.sink.Notifications())
		})
	}
}

func TestClineMalformedRunStartDoesNotStartATurn(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.feed(t, eventRunStarted, "malformed")
	assert.False(t, r.turnActive())
	r.feed(t, eventRunStarted, nil)
	assert.False(t, r.turnActive())
	assert.Empty(t, r.sink.Messages())
}

func TestClineAssistantFinishedRetryUsesJavaScriptWhitespace(t *testing.T) {
	t.Parallel()
	retryNotice := map[string]any{
		"message":  "Retry the model.",
		"metadata": map[string]any{"kind": contracts.ClineNoticeKindProviderErrorRetry, "phase": contracts.ClineNoticePhaseStarted},
	}

	t.Run("BOM is blank and does not resolve retry or persist row", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.feedTurn(t)
		r.feed(t, contracts.ClineEventSessionNotice, retryNotice)
		r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "\uFEFF"})
		assert.Empty(t, r.sink.Notifications(), "BOM-only text is blank in JS trim and must not resolve retry")
		assert.Empty(t, r.sink.Messages())
	})

	t.Run("NEL is visible and resolves retry and persists row", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.feedTurn(t)
		r.feed(t, contracts.ClineEventSessionNotice, retryNotice)
		r.feed(t, contracts.ClineEventAssistantFinished, map[string]any{"text": "\u0085"})
		notices := r.sink.Notifications()
		require.Len(t, notices, 1, "NEL is non-blank in JS trim and must resolve retry")
		assert.Equal(t, contracts.NotificationTypeApiRetryResolved, notices[0][contracts.NotificationFieldType])
		require.Len(t, r.sink.Messages(), 1)
		assert.Equal(t, "\u0085", payloadOf(t, r.sink.Messages()[0])["text"])
	})
}

func TestClineFlushPendingUsesJavaScriptWhitespace(t *testing.T) {
	t.Parallel()
	t.Run("BOM-only buffered text is skipped", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.feedTurn(t)
		r.feed(t, eventAssistantDelta, map[string]any{"text": "\uFEFF"})
		r.agent.dispatchMu.Lock()
		r.agent.flushPending(r.agent.out.lead, r.sessionID(), agent.MessageCompletionInterrupted)
		r.agent.dispatchMu.Unlock()
		assert.Empty(t, r.sink.Messages())
	})

	t.Run("NEL buffered text is persisted", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.feedTurn(t)
		r.feed(t, eventAssistantDelta, map[string]any{"text": "\u0085"})
		r.agent.dispatchMu.Lock()
		r.agent.flushPending(r.agent.out.lead, r.sessionID(), agent.MessageCompletionInterrupted)
		r.agent.dispatchMu.Unlock()
		rows := r.sink.Messages()
		require.Len(t, rows, 1)
		assert.Equal(t, "\u0085", payloadOf(t, rows[0])["text"])
		assert.Equal(t, agent.MessageCompletionInterrupted, rows[0].Completion)
	})
}

func TestClineEndTurnEdgeCases(t *testing.T) {
	t.Parallel()
	t.Run("teardown closes open tools with error on Complete and interrupted on Interrupted", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name           string
			completion     agent.MessageCompletion
			wantToolStatus agent.MessageCompletion
		}{
			{name: "Complete becomes Error for open tools", completion: agent.MessageCompletionComplete, wantToolStatus: agent.MessageCompletionError},
			{name: "Interrupted stays Interrupted for open tools", completion: agent.MessageCompletionInterrupted, wantToolStatus: agent.MessageCompletionInterrupted},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r := newRig(t)
				r.feedTurn(t)
				r.feed(t, contracts.ClineEventToolStarted, map[string]any{
					"toolCallId": "tool-open-1", "toolName": "run_commands", "input": map[string]any{"command": "sleep 10"},
				})
				r.agent.dispatchMu.Lock()
				r.agent.endTurn(tc.completion, runEndRow(r.sessionID(), runReasonCompleted, ""), endTurnOptions{teardown: true})
				r.agent.dispatchMu.Unlock()

				assert.Equal(t, []string{"tool-open-1"}, r.sink.ClosedSpans())
				assert.Contains(t, r.sink.TurnLifecycle(), "reset_spans")
				rows := r.sink.Messages()
				require.Len(t, rows, 3)
				assert.True(t, rows[1].Closing)
				assert.Equal(t, tc.wantToolStatus, rows[1].Completion)
				assert.True(t, rows[2].TurnEnd)
			})
		}
	})

	t.Run("successor while stopping retires both previous and successor", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		sessionID := r.sessionID()
		prevReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "prev-1", TurnID: "prev-1"}
		succReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "succ-1", TurnID: "succ-1"}
		prev := &inputReply{receipt: prevReceipt, started: true}
		succ := &inputReply{receipt: succReceipt, autonomous: true}
		r.agent.Mu.Lock()
		r.agent.turn = turnState{active: true, steerable: true, startedAt: r.agent.clock.Now(), inputReply: prev}
		r.agent.Mu.Unlock()
		r.agent.cancel()

		r.agent.dispatchMu.Lock()
		r.agent.endTurn(agent.MessageCompletionComplete, runEndRow(sessionID, runReasonCompleted, ""), endTurnOptions{successor: succ})
		r.agent.dispatchMu.Unlock()

		assert.False(t, r.turnActive())
		retirements := r.sink.NativeReplyRetirements()
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, retirements[prevReceipt])
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, retirements[succReceipt])
	})

	t.Run("successor with ambiguous previous reply does not retain detachedReply", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		sessionID := r.sessionID()
		prevReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "prev-amb", TurnID: "prev-amb"}
		succReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "succ-2", TurnID: "succ-2"}
		prev := &inputReply{receipt: prevReceipt, started: true, ambiguous: true}
		succ := &inputReply{receipt: succReceipt, autonomous: true}
		r.agent.Mu.Lock()
		r.agent.turn = turnState{active: true, steerable: true, startedAt: r.agent.clock.Now(), inputReply: prev}
		r.agent.Mu.Unlock()

		r.agent.dispatchMu.Lock()
		r.agent.endTurn(agent.MessageCompletionComplete, runEndRow(sessionID, runReasonCompleted, ""), endTurnOptions{successor: succ})
		r.agent.dispatchMu.Unlock()

		require.True(t, r.turnActive())
		r.agent.Mu.Lock()
		assert.Nil(t, r.agent.detachedReply, "ambiguous previous reply must not become detachedReply")
		assert.Same(t, succ, r.agent.turn.inputReply)
		r.agent.Mu.Unlock()
		rows := r.sink.Messages()
		require.Len(t, rows, 1)
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, rows[0].InputTurnOutcome)
	})

	t.Run("non-retained PersistTurnEnd error retires reply and drops detached previous", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		sessionID := r.sessionID()
		prevReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "prev-err", TurnID: "prev-err"}
		succReceipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "succ-err", TurnID: "succ-err"}
		prev := &inputReply{receipt: prevReceipt, started: true}
		succ := &inputReply{receipt: succReceipt, autonomous: true}
		r.agent.Mu.Lock()
		r.agent.turn = turnState{active: true, steerable: true, startedAt: r.agent.clock.Now(), inputReply: prev}
		r.agent.Mu.Unlock()
		r.agent.sink = &failingClinePersistSink{
			ProviderServices:  r.agent.sink,
			persistTurnEndErr: errors.New("non-retained turn end error"),
		}

		r.agent.dispatchMu.Lock()
		r.agent.endTurn(agent.MessageCompletionComplete, runEndRow(sessionID, runReasonCompleted, ""), endTurnOptions{successor: succ})
		r.agent.dispatchMu.Unlock()

		r.agent.Mu.Lock()
		assert.Nil(t, r.agent.detachedReply)
		r.agent.Mu.Unlock()
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED,
			r.sink.NativeReplyRetirements()[prevReceipt])
	})

	t.Run("IsDiscardingOutput skips PersistTurnEnd and retires input reply", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		sessionID := r.sessionID()
		receipt := agent.NativeInputReceipt{SessionID: sessionID, InputID: "disc-1", TurnID: "disc-1"}
		r.agent.Mu.Lock()
		r.agent.turn = turnState{active: true, steerable: true, startedAt: r.agent.clock.Now(), inputReply: &inputReply{receipt: receipt, started: true}}
		r.agent.Mu.Unlock()
		r.agent.DiscardOutput()

		r.agent.dispatchMu.Lock()
		r.agent.endTurn(agent.MessageCompletionInterrupted, runEndRow(sessionID, runReasonAborted, ""), endTurnOptions{})
		r.agent.dispatchMu.Unlock()

		assert.Empty(t, r.sink.Messages())
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED,
			r.sink.NativeReplyRetirements()[receipt])
	})
}

func TestNativeRunEndCompletion(t *testing.T) {
	t.Parallel()
	abortedReasons := []string{
		"",
		contracts.ClineRunReasonCompleted,
		contracts.ClineRunReasonAborted,
		contracts.ClineRunReasonError,
		contracts.ClineRunReasonMaxIterations,
		contracts.ClineRunReasonMistakeLimit,
	}
	for _, reason := range abortedReasons {
		assert.Equal(t, agent.MessageCompletionInterrupted,
			nativeRunEnd{eventName: contracts.ClineEventRunAborted, reason: reason}.completion(false),
			"run.aborted with reason %q", reason)
	}
	for _, reason := range []string{
		contracts.ClineRunReasonError,
		contracts.ClineRunReasonCompleted,
		contracts.ClineRunReasonMaxIterations,
		contracts.ClineRunReasonMistakeLimit,
	} {
		assert.Equal(t, agent.MessageCompletionError,
			nativeRunEnd{eventName: contracts.ClineEventRunFailed, reason: reason}.completion(false),
			"run.failed with reason %q", reason)
	}
	assert.Equal(t, agent.MessageCompletionInterrupted,
		nativeRunEnd{eventName: contracts.ClineEventRunFailed, reason: contracts.ClineRunReasonAborted}.completion(false))

	assert.Equal(t, agent.MessageCompletionComplete,
		nativeRunEnd{eventName: contracts.ClineEventRunCompleted, reason: contracts.ClineRunReasonCompleted}.completion(false))
	assert.Equal(t, agent.MessageCompletionComplete,
		nativeRunEnd{eventName: contracts.ClineEventRunCompleted, reason: contracts.ClineRunReasonMaxIterations}.completion(false))
	assert.Equal(t, agent.MessageCompletionError,
		nativeRunEnd{eventName: contracts.ClineEventRunCompleted, reason: contracts.ClineRunReasonMistakeLimit}.completion(false))

	for _, eventName := range []string{
		contracts.ClineEventRunCompleted,
		contracts.ClineEventRunFailed,
		contracts.ClineEventRunAborted,
	} {
		assert.Equal(t, agent.MessageCompletionInterrupted,
			nativeRunEnd{eventName: eventName, reason: contracts.ClineRunReasonCompleted}.completion(true),
			"interrupted %q", eventName)
	}
}

func TestAbortedRunWithAnotherReasonClosesItsToolsAsInterrupted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	requestID := r.startTurn(t, "Run a command.")
	r.emit(contracts.ClineEventToolStarted, map[string]any{"toolCallId": "call_1", "toolName": "run_commands", "input": map[string]any{}})
	r.emit(contracts.ClineEventRunAborted, map[string]any{"reason": contracts.ClineRunReasonError})
	r.hub.reply(requestID, fakeReply{})
	waitFor(t, func() bool { return !r.turnActive() }, "the aborted run ends")

	var closing *agenttest.Message
	for i := range r.sink.Messages() {
		msg := r.sink.Messages()[i]
		if msg.Closing && msg.SpanID == "call_1" {
			closing = &msg
			break
		}
	}
	require.NotNil(t, closing, "expected open tool call_1 to be closed")
	assert.Equal(t, agent.MessageCompletionInterrupted, closing.Completion)
}

func TestFailedRunWithASuccessReasonDoesNotContinueThePlan(t *testing.T) {
	t.Parallel()
	r := newRig(t, func(c *rigConfig) {
		c.opts.Options = options(agent.OptionIDPermissionMode, contracts.ClinePermissionModePlan)
	})
	r.hub.store(r.sessionID(), []any{})
	requestID := r.startTurn(t, "Go ahead.")
	r.emit(contracts.ClineEventAssistantFinished, map[string]any{"text": "Plan: edit it."})
	r.emit(contracts.ClineEventApprovalRequested, approval("p1", contracts.ClineToolSwitchToActMode))
	waitFor(t, func() bool { return r.sink.PublishedControlCount() == 1 }, "the plan approval is published")
	require.NoError(t, r.agent.SendRawInput(r.sink.Answer("p1", mustJSON(t, contracts.ClineApprovalReply{ApprovalId: "p1", Approved: true}))))
	tool := question(r, "tool-1")
	tool["capabilityName"] = capabilitySwitchToActMode
	tool["payload"] = map[string]any{"toolName": contracts.ClineToolSwitchToActMode, "input": map[string]any{}}
	r.emit(contracts.ClineEventCapabilityRequested, tool)
	waitFor(t, func() bool { return len(r.hub.commandsNamed(commandCapabilityRespond)) == 1 }, "the plan tool runs")
	r.emit(contracts.ClineEventRunFailed, map[string]any{"reason": contracts.ClineRunReasonMaxIterations})
	r.hub.reply(requestID, fakeReply{})

	waitFor(t, func() bool { return len(r.hub.commandsNamed(commandSessionCreate)) == 2 }, "the approved mode applies")
	waitFor(t, func() bool { return !r.turnActive() }, "the settle releases the input queue")
	assert.Len(t, r.hub.commandsNamed(commandSessionSendInput), 1, "a failed run with max_iterations must not continue the plan")
}
