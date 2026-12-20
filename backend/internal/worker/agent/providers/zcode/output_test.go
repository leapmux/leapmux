package zcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZCodeToolInvocations_KeepNativeLookupInClosingMetadata(t *testing.T) {
	t.Parallel()
	for _, closing := range []struct {
		name           string
		eventType      string
		payload        string
		withoutOpening bool
	}{
		{name: "result", eventType: contracts.ZCodeEventToolUpdated, payload: `{"kind":"result","toolCallId":"call","result":{"content":"computed42"}}`},
		{name: "error", eventType: contracts.ZCodeEventToolUpdated, payload: `{"kind":"error","toolCallId":"call","error":{"message":"failed"}}`},
		{name: "batch", eventType: contracts.ZCodeEventToolUpdated, payload: `{"kind":"batch","toolCallIds":["call"],"successCount":1}`},
		{name: "result without opening", withoutOpening: true, eventType: contracts.ZCodeEventToolUpdated, payload: `{"kind":"result","toolCallId":"call","assistantMessageId":"message","toolName":"GetWorkflowRun","result":{"content":"computed42"}}`},
		{name: "error without opening", withoutOpening: true, eventType: contracts.ZCodeEventToolUpdated, payload: `{"kind":"error","toolCallId":"call","assistantMessageId":"message","toolName":"GetWorkflowRun","error":{"message":"failed"}}`},
		{name: "incomplete", eventType: contracts.ZCodeEventTurnCompleted, payload: `{"resultType":"cancelled"}`},
	} {
		t.Run(closing.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			a.HandleOutput(zcodeTurnEventLine(t, 1, "turn", contracts.ZCodeEventTurnStarted, `{}`))
			seq := int64(2)
			toolRows := 1
			if !closing.withoutOpening {
				a.HandleOutput(zcodeTurnEventLine(t, seq, "turn", contracts.ZCodeEventToolUpdated,
					`{"kind":"scheduled","toolCallId":"call","assistantMessageId":"message","toolName":"GetWorkflowRun","input":{"run_id":"native-run"}}`))
				seq++
				toolRows++
			}
			a.HandleOutput(zcodeTurnEventLine(t, seq, "turn", closing.eventType, closing.payload))
			rows := sink.Messages()
			require.GreaterOrEqual(t, len(rows), toolRows)
			assert.True(t, rows[toolRows-1].Closing)
			assert.Equal(t, "GetWorkflowRun", rows[toolRows-1].SpanType)
			for _, row := range rows[:toolRows] {
				var metadata map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(row.Metadata, &metadata))
				var invocation contracts.ZCodeInvocationMetadata
				require.NoError(t, json.Unmarshal(metadata[contracts.ZCodeWorkerMetadataInvocation], &invocation))
				assert.Equal(t, rows[0].SpanID, invocation.SpanID)
				assert.Equal(t, "call", invocation.CallID)
				assert.Equal(t, "message", invocation.MessageID)
				assert.Equal(t, "sess-1", invocation.SessionID)
				assert.Equal(t, "GetWorkflowRun", invocation.ToolName)
			}
		})
	}
}

func TestZCodeToolInvocations_SeparateRepeatedNativeIDsAcrossOwners(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "foreground", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))
	for index, owner := range []string{"foreground", "background"} {
		tool := []string{"Bash", "Read"}[index]
		messageID := []string{"message-a", "message-b"}[index]
		input := []string{`{"command":"pwd"}`, `{"path":"README.md"}`}[index]
		a.HandleOutput(zcodeTurnEventLine(t, int64(3+index*2), owner, contracts.ZCodeEventModelStreaming,
			fmt.Sprintf(`{"kind":"tool_call","assistantMessageId":%q,"toolCallId":"same","toolName":%q,"input":%s}`, messageID, tool, input)))
		a.HandleOutput(zcodeTurnEventLine(t, int64(4+index*2), owner, contracts.ZCodeEventToolUpdated,
			fmt.Sprintf(`{"kind":"scheduled","assistantMessageId":%q,"toolCallId":"same","toolName":%q,"inputOmitted":true}`, messageID, tool)))
	}
	openings := sink.Messages()
	require.Len(t, openings, 2)
	assert.NotEqual(t, openings[0].SpanID, openings[1].SpanID, "native call IDs do not identify LeapMux invocations")
	for index, owner := range []string{"foreground", "background"} {
		a.HandleOutput(zcodeTurnEventLine(t, int64(7+index), owner, contracts.ZCodeEventToolUpdated,
			fmt.Sprintf(`{"kind":"progress","toolCallId":"same","outputBytes":%d}`, 3+index*3)))
	}
	var counter agent.ProgressCounter
	var before agent.ProgressSnapshot
	for _, update := range sink.ProgressUpdates() {
		before, _ = counter.Apply(update)
	}
	assert.Equal(t, int64(9), before.OutputBytes)
	a.HandleOutput(zcodeTurnEventLine(t, 9, "foreground", contracts.ZCodeEventToolUpdated,
		`{"kind":"result","toolCallId":"same","result":{"content":"a"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 10, "foreground", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	assert.True(t, a.PublishTurnActive().Active)
	var after agent.ProgressSnapshot
	var current agent.ProgressCounter
	for _, update := range sink.ProgressUpdates() {
		after, _ = current.Apply(update)
	}
	assert.Equal(t, int64(6), after.OutputBytes, "one close must preserve the other invocation's progress")
	closings := 0
	for _, row := range sink.Messages() {
		if row.Closing {
			closings++
			assert.Equal(t, openings[0].SpanID, row.SpanID)
			assert.Equal(t, "Bash", row.SpanType)
		}
	}
	assert.Equal(t, 1, closings, "foreground settlement must not close the background invocation")
	a.HandleOutput(zcodeTurnEventLine(t, 11, "background", contracts.ZCodeEventToolUpdated,
		`{"kind":"result","toolCallId":"same","result":{"content":"b"}}`))
	last := sink.Messages()[sink.MessageCount()-1]
	assert.Equal(t, openings[1].SpanID, last.SpanID)
	assert.Equal(t, "Read", last.SpanType)
	var native zcodeEventEnvelope
	require.NoError(t, json.Unmarshal(last.Content, &native))
	assert.JSONEq(t, `{"kind":"result","toolCallId":"same","result":{"content":"b"}}`, string(native.Payload))
	dividers := zcodeNativeTurnEndRows(t, sink.Messages())
	require.Len(t, dividers, 1)
	assert.Equal(t, 1, agenttest.MessageToolUseCount(t, dividers[0]))
	assert.False(t, dividers[0].TurnEnd, "overlapping work keeps its activity state")
}

func TestZCodeToolInvocations_SeparateRepeatedIDsWithinOneTurn(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	for index, messageID := range []string{"message-a", "message-b"} {
		a.HandleOutput(zcodeTurnEventLine(t, int64(2+index*2), "turn", contracts.ZCodeEventToolUpdated,
			fmt.Sprintf(`{"kind":"scheduled","assistantMessageId":%q,"toolCallId":"same","toolName":"Bash","input":{"command":"pwd"}}`, messageID)))
		a.HandleOutput(zcodeTurnEventLine(t, int64(3+index*2), "turn", contracts.ZCodeEventToolUpdated,
			`{"kind":"result","toolCallId":"same","result":{"content":"done"}}`))
	}
	rows := sink.Messages()
	require.Len(t, rows, 4)
	assert.NotEqual(t, rows[0].SpanID, rows[2].SpanID)
	assert.Equal(t, rows[0].SpanID, rows[1].SpanID)
	assert.Equal(t, rows[2].SpanID, rows[3].SpanID)
	first, err := a.sink.ReadToolRequest(rows[0].SpanID)
	require.NoError(t, err)
	second, err := a.sink.ReadToolRequest(rows[2].SpanID)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NotNil(t, second)
	assert.NotEqual(t, first.Seq, second.Seq, "each invocation must resolve its own opener")
}

func TestZCodeTurnOwnership_BackgroundPersistencePreservesForegroundModelProgress(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "foreground", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "foreground", contracts.ZCodeEventModelStreaming,
		`{"kind":"text_delta","assistantMessageId":"foreground-message","delta":"foreground text"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "background", contracts.ZCodeEventModelStreaming,
		`{"kind":"text_delta","assistantMessageId":"background-message","delta":"background text"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "background", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	var expectedCounter agent.ProgressCounter
	expected, _ := expectedCounter.Apply(agent.ModelTextProgress(zcodeTextScope("foreground-message"), "foreground text"))
	var actualCounter agent.ProgressCounter
	var actual agent.ProgressSnapshot
	for _, update := range sink.ProgressUpdates() {
		actual, _ = actualCounter.Apply(update)
	}
	assert.Positive(t, expected.ThinkingTokens)
	assert.Equal(t, expected.ThinkingTokens, actual.ThinkingTokens)
}

// A flush of one kind keeps the other kind's scopes buffered: the completed
// model response owns the text, and only the reasoning is persisted early.
func TestZCodeGenerationDiscardKeepsUnselectedScopes(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-1","kind":"reasoning_delta","delta":"thought"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-1","kind":"text_delta","delta":"answer"}`))
	a.DiscardOutput()
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-1","kind":"tool_input_start","toolCallId":"t-1","toolName":"Bash"}`))
	assert.Equal(t, []string{zcodeTextScope("m-1")}, a.generationBuffer.ScopeIDs())
	assert.Contains(t, sink.ProgressUpdates(), agent.ResetModelScopeProgress(zcodeReasoningScope("m-1")))
	assert.Empty(t, sink.Messages())
}

// --- turn lifecycle ---

// A running turn takes a steer through the command inbox, unless the
// app-server refused the inbox. A compaction alone is no turn to steer.
func TestZCodeTurnSteerability(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		turnActive, compaction bool
		want                   agent.TurnState
	}{
		"a running turn":     {turnActive: true, want: agent.TurnState{Active: true, Steerable: true}},
		"a compaction alone": {compaction: true, want: agent.TurnState{Active: true}},
		"no turn":            {want: agent.TurnState{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
			a.Mu.Lock()
			a.turnActive = tc.turnActive
			if tc.compaction {
				a.compactionSessionID = a.sessionID
			}
			a.Mu.Unlock()
			assert.Equal(t, tc.want, a.PublishTurnActive())
			assert.True(t, a.SupportsSteering())
		})
	}
}

func TestHandleZCodeOutput_TurnStarted_ArmsTheUsersTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.TurnToolUses = 4

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"input":"hi"}`))

	a.Mu.Lock()
	turnActive, foreground, toolUses, seq := a.turnActive, a.turns[a.foregroundTurnID], a.TurnToolUses, a.lastSeq
	a.Mu.Unlock()
	assert.True(t, turnActive)
	require.NotNil(t, foreground, "a user start opens the user foreground owner")
	assert.False(t, foreground.background)
	assert.Equal(t, 0, toolUses, "a fresh user turn resets the tool-use count")
	assert.Equal(t, int64(1), seq, "the sequence must advance so a re-subscribe resumes from it")
	assert.Equal(t, 0, sink.MessageCount(), "turn.started persists nothing")
}

// A turn the RUNTIME started (a background task reporting back, a subagent's reply)
// must not reset or end the user's turn.
func TestHandleZCodeOutput_TurnStarted_WithAnInputSourceIsABackgroundTurn(t *testing.T) {
	t.Parallel()

	for _, source := range []string{
		InputSourceBackgroundTask,
		InputSourceSubagent,
		InputSourceTodoReminder,
		InputSourceGoalContinuation,
		InputSourceWorkflowLaunch,
		InputSourceSharedContext,
	} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
			a.TurnToolUses = 3

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnStarted, `{"inputSource":"`+source+`"}`))

			a.Mu.Lock()
			var owner *zcodeTurnState
			for _, turn := range a.turns {
				owner = turn
			}
			toolUses, foreground := a.TurnToolUses, a.foregroundTurnID
			a.Mu.Unlock()
			require.NotNil(t, owner)
			assert.True(t, owner.background)
			assert.Empty(t, foreground, "a background start never replaces the user foreground owner")
			assert.Equal(t, 3, toolUses, "a background turn must not clear the user turn's count")
		})
	}
}

func TestHandleZCodeOutput_TurnCompleted_PersistsTheDividerAndResetsSpans(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.turnActive = true
	a.toolInvocations["call-1"] = &zcodeToolInvocation{spanID: "call-1", nativeCallID: "call-1", final: true}
	zcodeOwnTestTool(t, a, "call-1")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted,
		`{"response":"done","toolCallCount":3,"resultType":"success","duration":1200,
		  "usage":{"inputTokens":100,"outputTokens":20,"totalTokens":120}}`))

	a.Mu.Lock()
	turnActive, toolUses, final := a.turnActive, a.TurnToolUses, len(a.toolInvocations)
	a.Mu.Unlock()
	assert.False(t, turnActive)
	assert.Equal(t, 3, toolUses, "the count comes from the turn's own toolCallCount")
	assert.Equal(t, 0, final, "the per-call side table is cleared with the turn")

	require.Equal(t, 1, sink.MessageCount())
	msg := sink.Messages()[0]
	assert.True(t, msg.TurnEnd, "turn.completed must route through PersistTurnEnd")
	assert.Equal(t, 0, sink.ResetSpanCount(), "normal turn.completed keeps open spans alive")

	var env map[string]any
	require.NoError(t, json.Unmarshal(msg.Content, &env))
	assert.Equal(t, contracts.ZCodeEventTurnCompleted, env["type"])
	assert.NotContains(t, env, "context_usage", "the original provider event stays unchanged")
	var supplemental map[string]any
	require.NoError(t, json.Unmarshal(msg.Metadata, &supplemental))
	assert.Contains(t, supplemental, "context_usage", "the supplement retains usage for a reconnect")
}

// The divider of every user turn states the turn's tool count, so the reader sees how
// many calls the turn made. The count is ZCode's own toolCallCount.
func TestHandleZCodeOutput_TurnCompleted_StatesTheToolCountOnTheDivider(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.turnActive = true

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted, `{"response":"done","toolCallCount":3,"resultType":"success"}`))

	assert.Equal(t, []int{3}, agenttest.TurnToolUseCounts(t, sink.Messages()))
}

// ZCode 2.x reports a stopped turn as turn.completed with resultType "cancelled", and
// that report carries toolCallCount 0. The text that the stop cut keeps its marker.
func TestHandleZCodeOutput_CancelledTurnKeepsItsPartialTextAsInterrupted(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.turnActive = true
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"text_delta","delta":"partial answer"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnCompleted,
		`{"response":"","toolCallCount":0,"resultType":"cancelled","duration":1883}`))

	require.Equal(t, 2, sink.MessageCount())
	assert.JSONEq(t, `{
		"type":"assembled_message","kind":"text","text":"partial answer","completion":"interrupted"
	}`, string(sink.Messages()[0].Content))
	assert.True(t, sink.Messages()[1].TurnEnd)
	assert.Equal(t, []int{0}, agenttest.TurnToolUseCounts(t, sink.Messages()))
}

// A call that still runs when a stop cancels its turn closes as interrupted, not as
// failed, and the divider counts it: the turn made the call.
func TestHandleZCodeOutput_CancelledTurnClosesARunningCallAsInterruptedAndCountsIt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.turnActive = true
	a.toolInvocations["running"] = &zcodeToolInvocation{spanID: "running", nativeCallID: "running", name: "Bash", lastFrame: []byte(`{"type":"tool.updated","payload":{"kind":"started","toolCallId":"running","toolName":"Bash"}}`)}
	zcodeOwnTestTool(t, a, "running")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted,
		`{"response":"","toolCallCount":0,"resultType":"cancelled","duration":316}`))

	require.Equal(t, 2, sink.MessageCount())
	closing := sink.Messages()[0]
	assert.Equal(t, zcodeTestSpanID(t, sink, "running"), closing.SpanID)
	assert.True(t, closing.Closing)
	assert.Equal(t, agent.MessageCompletionInterrupted, closing.Completion)
	assert.Equal(t, []int{1}, agenttest.TurnToolUseCounts(t, sink.Messages()))
}

// A completed turn leaves an unfinished call open across the turn boundary,
// and the divider states the native count alone.
func TestHandleZCodeOutput_CompletedTurnClosesALostCallAsFailedAndKeepsTheNativeCount(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.turnActive = true
	a.toolInvocations["lost"] = &zcodeToolInvocation{spanID: "lost", nativeCallID: "lost", name: "Read", lastFrame: []byte(`{"type":"tool.updated","payload":{"kind":"scheduled","toolCallId":"lost","toolName":"Read"}}`)}
	zcodeOwnTestTool(t, a, "lost")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnCompleted, `{"response":"done","toolCallCount":2,"resultType":"success"}`))

	require.Equal(t, 1, sink.MessageCount())
	assert.True(t, sink.Messages()[0].TurnEnd)
	assert.Empty(t, sink.ClosedSpans())
	assert.Equal(t, []int{2}, agenttest.TurnToolUseCounts(t, sink.Messages()))
}

// A background turn's completion must leave the user's turn and its open spans
// alone, and record its own outcome as a notification instead.
func TestHandleZCodeOutput_TurnCompleted_OfABackgroundTurnDoesNotEndTheUsersTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 0, "u-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "bg-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))

	a.HandleOutput(zcodeTurnEventLine(t, 2, "bg-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"success","toolCallCount":1}`))

	a.Mu.Lock()
	turnActive, ownerCount := a.turnActive, len(a.turns)
	a.Mu.Unlock()
	// The TRANSCRIPT is what a background turn must not touch: no divider, no span
	// reset, no closing of the user's open tool cards.
	assert.Equal(t, 0, sink.MessageCount(), "no turn-end divider for a background turn")
	assert.Equal(t, 0, sink.ResetSpanCount(), "the user's open tool cards must survive")
	assert.Equal(t, 1, sink.NotificationCount(), "the background outcome is recorded as a notification")
	assert.Equal(t, 1, ownerCount, "the background owner is consumed; the user owner stays")
	assert.True(t, turnActive, "the user turn is still running")
}

// The app-server refuses two turns on one session, so a background turn runs alone --
// and it must leave the agent idle when it ends, not permanently mid-turn.
func TestHandleZCodeOutput_TurnCompleted_OfABackgroundTurnLeavesTheAgentIdle(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnStarted, `{"inputSource":"background_task"}`))
	a.Mu.Lock()
	startedActive := a.turnActive
	var startedBackground bool
	for _, turn := range a.turns {
		startedBackground = turn.background
	}
	a.Mu.Unlock()
	assert.True(t, startedActive)
	assert.True(t, startedBackground)

	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	a.Mu.Lock()
	turnActive := a.turnActive
	a.Mu.Unlock()
	assert.False(t, turnActive, "nothing is running, so Interrupt must not send a session/stop")
}

func TestHandleZCodeOutput_TurnFailed_SchedulesAutoRetryOnlyWhenRetryable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		payload       string
		wantScheduled bool
	}{
		{"retryable true", `{"error":{"type":"api_error","message":"503","retryable":true}}`, true},
		{"retryable false", `{"error":{"type":"api_error","message":"400","retryable":false}}`, false},
		{"retryable absent", `{"error":{"type":"api_error","message":"?"}}`, false},
		{
			"provider not configured is never retryable",
			`{"error":{"type":"provider_not_configured","message":"no key","retryable":true}}`,
			false,
		},
		{
			"provider not configured by code is never retryable",
			`{"error":{"type":"api_error","code":"provider_not_configured","retryable":true}}`,
			false,
		},
		{"no error object", `{}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
			a.turnActive = true

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventTurnFailed, tc.payload))

			a.Mu.Lock()
			turnActive := a.turnActive
			a.Mu.Unlock()
			assert.False(t, turnActive, "a failed turn always ends the turn")
			require.Equal(t, 1, sink.MessageCount())
			assert.True(t, sink.Messages()[0].TurnEnd)

			if tc.wantScheduled {
				assert.Positive(t, sink.AutoScheduleCount(), "a retryable failure must schedule an automatic retry")
			} else {
				assert.Equal(t, 0, sink.AutoScheduleCount())
			}
		})
	}
}

// --- streaming ---

func TestHandleZCodeOutput_ModelStreaming_TextAndReasoningDeltas(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","assistantMessageId":"message","delta":"Hello "}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming, `{"kind":"reasoning_delta","assistantMessageId":"message","delta":"thinking"}`))

	updates := sink.ProgressUpdates()
	require.Len(t, updates, 2)
	assert.Equal(t, agent.ProgressModelText, updates[0].Operation)
	assert.Equal(t, int64(6), updates[0].Value)
	assert.Equal(t, agent.ProgressModelText, updates[1].Operation)
	assert.Equal(t, int64(8), updates[1].Value)
	assert.Equal(t, 0, sink.MessageCount(), "a delta persists nothing")
}

func TestHandleZCodeOutput_TextDeltaPersistsWhenTurnFails(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"text_delta","delta":"partial answer"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnFailed,
		`{"error":{"type":"provider_error","code":"bad_gateway","message":"failed"}}`))

	require.GreaterOrEqual(t, sink.MessageCount(), 2)
	assert.JSONEq(t, `{
		"type":"assembled_message","kind":"text","text":"partial answer","completion":"error"
	}`, string(sink.Messages()[0].Content))
}

func TestHandleZCodeOutput_KeepsReasoningDeltasVerbatim(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"reasoning_delta","delta":"**Verifying terminal release synchronization"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"reasoning_delta","delta":"Analyzing lock acquisition order and concurrency**"}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventTurnFailed,
		`{"error":{"type":"provider_error","code":"bad_gateway","message":"failed"}}`))

	require.NotEmpty(t, sink.Messages())
	assert.Contains(t, string(sink.Messages()[0].Content),
		`"text":"**Verifying terminal release synchronizationAnalyzing lock acquisition order and concurrency**"`)
}

func TestHandleZCodeOutput_TurnFailurePersistsIncompleteToolOutput(t *testing.T) {
	t.Parallel()

	t.Run("interrupted Turn 2 closes Turn 1 and Turn 2 tools and resets progress when idle", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"input":"hi"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-1","toolName":"Bash","input":{"command":"printf partial"}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-1","outputBytes":14,"stdoutTail":"partial output"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventTurnFailed,
			`{"error":{"type":"provider_error","code":"bad_gateway","message":"failed"}}`))

		// Non-interrupted error turn keeps the open tool and its live output progress alive.
		require.Equal(t, 2, sink.MessageCount())
		assert.False(t, sink.Messages()[0].Closing)
		assert.True(t, sink.Messages()[1].TurnEnd)
		assert.Empty(t, sink.ClosedSpans())
		assert.Equal(t, int64(14), sink.ProgressSnapshot().OutputBytes)
		for _, p := range sink.ProgressUpdates() {
			assert.NotEqual(t, agent.ProgressOutputReset, p.Operation, "still-open tool output progress must survive non-interrupted turn end")
		}

		// An interrupted Turn 2 closes both Turn 1's and Turn 2's open non-background tools with their last frames.
		a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-2", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"input":"next"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 6, "turn-2", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-2","toolName":"Bash","input":{"command":"sleep 30"}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 7, "turn-2", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-2","outputBytes":9,"stdoutTail":"turn2 out"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 8, "turn-2", contracts.ZCodeEventTurnCompleted, `{"resultType":"cancelled"}`))

		tool1Span := zcodeTestSpanID(t, sink, "tool-1")
		tool2Span := zcodeTestSpanID(t, sink, "tool-2")
		assert.Contains(t, sink.ClosedSpans(), tool1Span)
		assert.Contains(t, sink.ClosedSpans(), tool2Span)

		closings := make(map[string]agenttest.Message)
		for _, row := range sink.Messages() {
			if row.Closing {
				closings[row.SpanID] = row
			}
		}
		require.Contains(t, closings, tool1Span)
		assert.JSONEq(t,
			`{"kind":"progress","toolCallId":"tool-1","outputBytes":14,"stdoutTail":"partial output"}`,
			zcodeEventPayload(t, closings[tool1Span].Content))
		assert.Equal(t, agent.MessageCompletionInterrupted, closings[tool1Span].Completion)
		require.Contains(t, closings, tool2Span)
		assert.JSONEq(t,
			`{"kind":"progress","toolCallId":"tool-2","outputBytes":9,"stdoutTail":"turn2 out"}`,
			zcodeEventPayload(t, closings[tool2Span].Content))
		assert.Equal(t, agent.MessageCompletionInterrupted, closings[tool2Span].Completion)

		last := sink.Messages()[sink.MessageCount()-1]
		assert.True(t, last.TurnEnd)
		assert.Contains(t, sink.TurnLifecycle(), "reset_spans")
		assert.Contains(t, sink.ProgressUpdates(), agent.ResetProgress())
	})

	t.Run("interrupted Turn 2 closes Turn 1 and Turn 2 tools while preserving background child and unsettled overlapping turn", func(t *testing.T) {
		t.Parallel()

		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"input":"hi"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-1","toolName":"Bash","input":{"command":"printf partial"}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-1","outputBytes":14,"stdoutTail":"partial output"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-bg","toolName":"Agent","input":{"prompt":"bg","run_in_background":true}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-1", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-bg","outputBytes":18,"stdoutTail":"bg progress output"}`))
		bgSpan := zcodeTestSpanID(t, sink, "tool-bg")
		seedZCodeLiveBackgroundChild(a, bgSpan, "child-bg")
		a.HandleOutput(zcodeTurnEventLine(t, 6, "turn-1", contracts.ZCodeEventTurnFailed,
			`{"error":{"type":"provider_error","code":"bad_gateway","message":"failed"}}`))
		require.Empty(t, sink.ClosedSpans())

		// Start an overlapping background turn that stays unsettled while Turn 2 is interrupted.
		a.HandleOutput(zcodeTurnEventLine(t, 7, "turn-overlap", contracts.ZCodeEventTurnStarted,
			`{"turnNumber":2,"inputSource":"background_task"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 8, "turn-overlap", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-overlap","toolName":"Bash","input":{"command":"sleep 60"}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 9, "turn-overlap", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-overlap","outputBytes":11,"stdoutTail":"overlap out"}`))

		// Open a tool in Turn 2 and interrupt Turn 2.
		a.HandleOutput(zcodeTurnEventLine(t, 10, "turn-2", contracts.ZCodeEventTurnStarted, `{"turnNumber":3,"input":"next"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 11, "turn-2", contracts.ZCodeEventToolUpdated,
			`{"kind":"scheduled","toolCallId":"tool-2","toolName":"Bash","input":{"command":"sleep 30"}}`))
		a.HandleOutput(zcodeTurnEventLine(t, 12, "turn-2", contracts.ZCodeEventToolUpdated,
			`{"kind":"progress","toolCallId":"tool-2","outputBytes":9,"stdoutTail":"turn2 out"}`))
		a.HandleOutput(zcodeTurnEventLine(t, 13, "turn-2", contracts.ZCodeEventTurnCompleted, `{"resultType":"cancelled"}`))

		tool1Span := zcodeTestSpanID(t, sink, "tool-1")
		tool2Span := zcodeTestSpanID(t, sink, "tool-2")
		overlapSpan := zcodeTestSpanID(t, sink, "tool-overlap")

		assert.Contains(t, sink.ClosedSpans(), tool1Span)
		assert.Contains(t, sink.ClosedSpans(), tool2Span)
		assert.NotContains(t, sink.ClosedSpans(), bgSpan, "live background child must stay open on Turn 2 interrupt")
		assert.NotContains(t, sink.ClosedSpans(), overlapSpan, "unsettled overlapping turn tool must stay open on Turn 2 interrupt")
		assert.NotContains(t, sink.TurnLifecycle(), "reset_spans")
		assert.NotContains(t, sink.ProgressUpdates(), agent.ResetProgress())

		closings := make(map[string]agenttest.Message)
		for _, row := range sink.Messages() {
			if row.Closing {
				closings[row.SpanID] = row
			}
		}
		require.Contains(t, closings, tool1Span)
		assert.JSONEq(t,
			`{"kind":"progress","toolCallId":"tool-1","outputBytes":14,"stdoutTail":"partial output"}`,
			zcodeEventPayload(t, closings[tool1Span].Content))
		assert.Equal(t, agent.MessageCompletionInterrupted, closings[tool1Span].Completion)
		require.Contains(t, closings, tool2Span)
		assert.JSONEq(t,
			`{"kind":"progress","toolCallId":"tool-2","outputBytes":9,"stdoutTail":"turn2 out"}`,
			zcodeEventPayload(t, closings[tool2Span].Content))
		assert.Equal(t, agent.MessageCompletionInterrupted, closings[tool2Span].Completion)
		assert.NotContains(t, closings, bgSpan)
		assert.NotContains(t, closings, overlapSpan)

		assertZCodeToolOutputProgressLive(t, sink, bgSpan, "bg progress output")
		assertZCodeToolOutputProgressLive(t, sink, overlapSpan, "overlap out")

		// Confirm the unsettled overlapping turn's tool is still live and accepts its native result later.
		a.HandleOutput(zcodeTurnEventLine(t, 14, "turn-overlap", contracts.ZCodeEventToolUpdated,
			`{"kind":"result","toolCallId":"tool-overlap","result":{"content":"overlap done"}}`))
		assert.Contains(t, sink.ClosedSpans(), overlapSpan)
		last := sink.Messages()[sink.MessageCount()-1]
		assert.True(t, last.Closing)
		assert.Equal(t, overlapSpan, last.SpanID)
		assert.JSONEq(t, `{"kind":"result","toolCallId":"tool-overlap","result":{"content":"overlap done"}}`, zcodeEventPayload(t, last.Content))
	})
}

func seedZCodeLiveBackgroundChild(a *Agent, spanID, childAgentID string) {
	a.children.mu.Lock()
	if a.children.toolSpawns == nil {
		a.children.toolSpawns = make(map[string]string)
	}
	if a.children.spawns == nil {
		a.children.spawns = make(map[string]*zcodeSpawnRecord)
	}
	a.children.toolSpawns[spanID] = spanID
	a.children.spawns[spanID] = &zcodeSpawnRecord{background: true, childAgentID: childAgentID}
	a.children.mu.Unlock()
}

func assertZCodeToolOutputProgressLive(t *testing.T, sink *agenttest.ControlSink, spanID, wantTail string) {
	t.Helper()
	updates := sink.ProgressUpdates()
	assert.Contains(t, updates, agent.OutputTailProgress(spanID, wantTail, false))
	for _, update := range updates {
		assert.NotEqual(t, agent.ProgressReset, update.Operation, "global progress reset must not wipe preserved tool progress")
		if update.ScopeID == spanID {
			assert.NotEqual(t, agent.ProgressOutputReset, update.Operation, "preserved tool output progress must not be reset")
			assert.NotEqual(t, agent.ProgressOutputComplete, update.Operation, "preserved tool output progress must not be completed")
		}
	}
}

func TestHandleZCodeOutput_TurnEndPublishesWhenEarlierSettledTurnKeepsOpenTool(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"input":"first"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"tool-1","toolName":"Bash","input":{"command":"sleep 30"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))

	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-2", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"input":"second"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-2", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))

	require.Equal(t, 3, sink.MessageCount())
	assert.True(t, sink.Messages()[1].TurnEnd, "Turn 1 divider must route through PersistTurnEnd")
	assert.True(t, sink.Messages()[2].TurnEnd, "Turn 2 divider must route through PersistTurnEnd even while settled Turn 1 holds an open tool")
	assert.Empty(t, sink.ClosedSpans(), "normal Turn 2 end keeps Turn 1's tool open")
}

// A tool call LeapMux knows of but the agent never announced has no opening row and
// no span, so the turn end has nothing to close for it.
func TestHandleZCodeOutput_TurnFailureClosesOnlyAnAnnouncedTool(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"tool_input_start","toolCallId":"tool-1","toolName":"Bash"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnFailed,
		`{"error":{"type":"provider_error","code":"bad_gateway","message":"failed"}}`))

	for _, message := range sink.Messages() {
		assert.NotEqual(t, "tool-1", message.SpanID, "no row closes a span that never opened")
	}
}

// zcodeEventPayload returns the payload object of one persisted ZCode event row.
func zcodeEventPayload(t *testing.T, content []byte) string {
	t.Helper()
	var event struct {
		Payload json.RawMessage `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(content, &event))
	return string(event.Payload)
}

func TestHandleZCodeOutput_ReasoningPersistsWhenTheMessageCompletes(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"reasoning_delta","delta":"reasoning"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"text_delta","delta":"answer"}`))

	require.Zero(t, sink.MessageCount())
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"content":"answer","querySource":"main_turn","stopReason":"stop"}`))
	require.Equal(t, 2, sink.MessageCount())
	assert.JSONEq(t, `{
		"type":"assembled_message","kind":"reasoning","text":"reasoning","completion":"complete"
	}`, string(sink.Messages()[0].Content))
}

func TestZCodeRetryAttemptCase(t *testing.T) {
	t.Parallel()
	// Trimmed frames from .tmp/probe/zcode/logs/run8-frames.log, scenario G.
	// Session and message IDs differ. Sequences are contiguous after unrelated frames are removed.
	agenttest.RunRetryAttemptCase(t, agenttest.RetryAttemptCase{
		Name:       "a stream recovery discards the failed reasoning and text",
		FramesPath: "testdata/retry_attempt.jsonl",
		NewAgent: func(t *testing.T, sink *agenttest.Sink) func([]byte) {
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			// The captured frames start mid-turn: seed the owner their
			// model.streaming events resolve to.
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
			return a.HandleOutput
		},
		TextOf: func(row agenttest.Message) (agenttest.RetryAttemptText, bool) {
			if _, text, completion, ok := agenttest.DecodeAssembledMessage(row.Content); ok {
				return agenttest.RetryAttemptText{Text: text, Completion: completion}, true
			}
			var event struct {
				Payload struct {
					Content string `json:"content"`
				} `json:"payload"`
			}
			if json.Unmarshal(row.Content, &event) != nil || event.Payload.Content == "" {
				return agenttest.RetryAttemptText{}, false
			}
			return agenttest.RetryAttemptText{Text: event.Payload.Content, Completion: agent.MessageCompletionComplete}, true
		},
		Want: []agenttest.RetryAttemptText{
			{Text: "FRESH-REASONING ", Completion: agent.MessageCompletionComplete},
			{Text: "FRESH-TEXT OK", Completion: agent.MessageCompletionComplete},
		},
		Discarded: []string{"DISCARDED-REASONING", "DISCARDED-TEXT"},
	})
}

func TestHandleZCodeOutput_RequestCompletedResolvesTheRetryRow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	feedZCodeRetry(t, a)
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q1","querySource":"main_turn"}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q1","querySource":"main_turn"}`))
	require.Len(t, sink.LeapMuxNotifications(), 1)
	assert.Equal(t, contracts.NotificationTypeApiRetryResolved, sink.LeapMuxNotifications()[0][contracts.NotificationFieldType])
}

func TestHandleZCodeOutput_ASideQueryCompletionResolvesNothing(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	feedZCodeRetry(t, a)
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q2","querySource":"compact"}`))
	assert.Empty(t, sink.LeapMuxNotifications())
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q1","querySource":"main_turn"}`))
	assert.Len(t, sink.LeapMuxNotifications(), 1)
}

func TestHandleZCodeOutput_ATurnEndResetsTheRetry(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	feedZCodeRetry(t, a)
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q1","querySource":"main_turn"}`))
	assert.Empty(t, sink.LeapMuxNotifications())
}

func TestZCodeRetryResolutionRequiresAPersistedNotice(t *testing.T) {
	t.Parallel()
	sink := &failingZCodeNotificationSink{Sink: &agenttest.Sink{}}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	feedZCodeRetry(t, a)
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"q1","querySource":"main_turn"}`))
	assert.Empty(t, sink.LeapMuxNotifications())
}

func feedZCodeRetry(t *testing.T, a *Agent) {
	t.Helper()
	// Trimmed from run6, scenario D. The main request retries before it completes.
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"q1","querySource":"main_turn","_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":1,"maxRetries":5}}}}`))
}

func TestHandleZCodeOutput_ToolInputKeepsTextForTheCompletedResponse(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"text_delta","delta":"answer before tool"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"message-1","kind":"tool_input_start","toolCallId":"tool-1","toolName":"Bash"}`))

	assert.Empty(t, sink.Messages(), "the completed response remains the source of assistant text")

	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"content":"answer before tool","stopReason":"tool_calls"}`))
	require.Len(t, sink.Messages(), 1)
	assert.Contains(t, string(sink.Messages()[0].Content), `"content":"answer before tool"`)
}

func TestHandleZCodeOutput_ModelStreaming_EmptyDeltasAndUnknownKindsAreDropped(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	for _, payload := range []string{
		`{"kind":"text_delta","delta":""}`,
		`{"kind":"reasoning_delta","delta":""}`,
		`{"kind":"start"}`,
		`{"kind":"finish"}`,
		`{"kind":"error"}`,
		`{"kind":"text_start"}`,
		`{"kind":"text_end"}`,
		`{"kind":"reasoning_start"}`,
		`{"kind":"reasoning_end"}`,
		`{"kind":"a_kind_this_build_invented"}`,
	} {
		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming, payload))
	}

	assert.Equal(t, 0, sink.MessageCount())
}

// The scheduled tool.updated reports `inputOmitted` and carries no input, so the
// model stream is the ONLY copy of it that ever exists.
func TestHandleZCodeOutput_SupplementsStreamedInputWithoutChangingOriginal(t *testing.T) {
	t.Parallel()
	for _, inputField := range []string{"", `,"input":null`, `,"input":{}`, ",\"input\":{ \n }"} {
		t.Run(inputField, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming, `{"kind":"tool_call","toolCallId":"call","toolName":"Bash","input":{"command":"printf recovered"}}`))
			original := []byte(`{"sessionId":"sess-1","seq":2,"type":"tool.updated","futureMetadata":{"x":1},"payload": {"kind":"scheduled","toolCallId":"call","toolName":"Bash","inputOmitted":true,"inputRef":"model_stream"` + inputField + `}}`)
			event, ok := parseZCodeEvent(original)
			require.True(t, ok)
			a.dispatchZCodeEventOrdered(event)
			messages := sink.Messages()
			require.Len(t, messages, 1)
			assert.Equal(t, original, messages[0].Content)
			assert.JSONEq(t, `{"type":"tool.updated","payload":{"kind":"scheduled","toolCallId":"call","input":{"command":"printf recovered"}}}`, string(messages[0].SupplementalContent))
		})
	}
}

func TestHandleZCodeOutput_ToolInputIsCachedFromTheStreamAndConsumedByScheduled(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_start","toolCallId":"call-1","toolName":"Bash"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_delta","toolCallId":"call-1","delta":"{\"command\":\"ls"}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_delta","toolCallId":"call-1","delta":" -1\"}"}`))
	a.HandleOutput(zcodeEventLine(t, 4, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_end","toolCallId":"call-1"}`))
	a.HandleOutput(zcodeEventLine(t, 5, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"call-1","toolName":"Bash","inputOmitted":true,"inputRef":"model_stream"}`))

	require.Equal(t, 1, sink.MessageCount())
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			Input        json.RawMessage `json:"input"`
			InputOmitted *bool           `json:"inputOmitted"`
			InputRef     *string         `json:"inputRef"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(sink.Messages()[0].Content, &env))
	assert.Equal(t, contracts.ZCodeEventToolUpdated, env.Type)
	assert.Empty(t, env.Payload.Input)
	require.NotNil(t, env.Payload.InputOmitted)
	assert.True(t, *env.Payload.InputOmitted)
	require.NotNil(t, env.Payload.InputRef)
	assert.Equal(t, "model_stream", *env.Payload.InputRef)
	assert.JSONEq(t, `{"type":"tool.updated","payload":{"kind":"scheduled","toolCallId":"call-1","input":{"command":"ls -1"}}}`, string(sink.Messages()[0].SupplementalContent))

	assert.Equal(t, 1, len(sink.OpenSpans()))
	assert.Equal(t, "Bash", sink.GetSpanType(zcodeTestSpanID(t, sink, "call-1")))
}

// The parsed `tool_call` supersedes the concatenated fragments, which can be
// truncated when the model's stream was cut.
func TestHandleZCodeOutput_ToolCallInputSupersedesTheFragments(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_delta","toolCallId":"c1","delta":"{\"command\":\"tru"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_call","toolCallId":"c1","toolName":"Bash","input":{"command":"echo ok"}}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"c1","inputOmitted":true}`))

	require.Equal(t, 1, sink.MessageCount())
	var env struct {
		Payload struct {
			Input    json.RawMessage `json:"input"`
			ToolName string          `json:"toolName"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(sink.Messages()[0].Content, &env))
	assert.Empty(t, env.Payload.Input)
	assert.JSONEq(t, `{"type":"tool.updated","payload":{"kind":"scheduled","toolCallId":"c1","input":{"command":"echo ok"}}}`, string(sink.Messages()[0].SupplementalContent))
	assert.Equal(t, "Bash", sink.GetSpanType(zcodeTestSpanID(t, sink, "c1")), "the tool name is recovered from the stream too")
}

// A restarted tool call must not inherit the abandoned attempt's fragment.
func TestHandleZCodeOutput_ToolInputStartDropsAPartialFragment(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_delta","toolCallId":"c1","delta":"{\"partial\":"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"kind":"tool_input_start","toolCallId":"c1","toolName":"Read"}`))

	a.Mu.Lock()
	cached := zcodeTestInvocationLocked(a, "c1").input
	name := zcodeTestInvocationLocked(a, "c1").name
	a.Mu.Unlock()
	assert.Empty(t, cached)
	assert.Equal(t, "Read", name)
}

// --- tool progress ---

func TestHandleZCodeOutput_ToolProgress_UsesNativeTotal(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"progress","toolCallId":"c1","outputBytes":5,"stdoutTail":"line1"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"progress","toolCallId":"c1","outputBytes":11,"stdoutTail":"line1\nline2"}`))

	// Each frame reports TWO things: the byte total the meter counts, and the text
	// the running row draws. The tail is NOT truncated here: the app server's own
	// byte count equals the tail it sent, so nothing was dropped before it.
	updates := sink.ProgressUpdates()
	require.Len(t, updates, 4)
	assert.Equal(t, agent.OutputTailProgress(a.zcodeSpanForNativeCall("c1"), "line1", false), updates[0])
	assert.Equal(t, agent.ProgressOutputTotal, updates[1].Operation)
	assert.Equal(t, int64(5), updates[1].Value)
	assert.Equal(t, agent.OutputTailProgress(a.zcodeSpanForNativeCall("c1"), "line1\nline2", false), updates[2])
	assert.Equal(t, int64(11), updates[3].Value)
	assert.False(t, updates[3].Minimum)
}

func TestHandleZCodeOutput_ToolProgress_MarksTailOnlyCountAsMinimum(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"progress","toolCallId":"c1","stdoutTail":"tail"}`))

	updates := sink.ProgressUpdates()
	require.Len(t, updates, 2)
	assert.Equal(t, agent.OutputTailProgress(a.zcodeSpanForNativeCall("c1"), "tail", true), updates[0])
	assert.Equal(t, int64(4), updates[1].Value)
	assert.True(t, updates[1].Minimum)
}

func TestHandleZCodeOutput_ToolProgress_RoutesToChild(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"sub-1","toolName":"Bash","source":"subagent",
		  "parentToolCallId":"spawn-1","input":{"command":"ls"}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"progress","toolCallId":"sub-1","source":"subagent",
		  "parentToolCallId":"spawn-1","outputBytes":3,"stdoutTail":"one"}`))

	assert.Empty(t, sink.ProgressUpdates())
	childIDs := sink.ChildAgentIDs()
	require.Len(t, childIDs, 1)
	child := sink.Child(childIDs[0])
	updates := child.ProgressUpdates()
	require.Len(t, updates, 3)
	assert.Equal(t, agent.ProgressModelReset, updates[0].Operation)
	// The tail follows the counter into the CHILD's own sink, so the subagent's
	// row draws its live output where the subagent's transcript is.
	assert.Equal(t, agent.OutputTailProgress(zcodeTestSpanID(t, sink, "sub-1"), "one", false), updates[1])
	assert.Equal(t, int64(3), updates[2].Value)
}

// --- tool completion ---

func TestHandleZCodeOutput_ToolResult_PersistsClosesAndCountsTheCall(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.toolInvocations["c1"] = &zcodeToolInvocation{spanID: "c1", nativeCallID: "c1", name: "Bash", input: json.RawMessage(`{"command":"ls"}`)}
	zcodeOwnTestTool(t, a, "c1")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"result","toolCallId":"c1","result":{"content":"a\nb","truncated":false}}`))

	require.Equal(t, 1, sink.MessageCount())
	msg := sink.Messages()[0]
	assert.Equal(t, zcodeTestSpanID(t, sink, "c1"), msg.SpanID)
	assert.Equal(t, "Bash", msg.SpanType, "the span carries the tool name a result payload omits")
	assert.True(t, msg.Closing)
	updates := sink.ProgressUpdates()
	require.NotEmpty(t, updates)
	assert.Contains(t, updates, agent.CompleteOutputProgress(zcodeTestSpanID(t, sink, "c1")))
	assert.Equal(t, 1, sink.ClosedSpanCount())

	a.Mu.Lock()
	tc := a.toolInvocations["c1"]
	toolUses, final, names, inputs := a.TurnToolUses, tc.final, len(tc.name), len(tc.input)
	a.Mu.Unlock()
	assert.Equal(t, 1, toolUses)
	assert.True(t, final)
	assert.Equal(t, 0, names, "the side tables are released with the call")
	assert.Equal(t, 0, inputs)

	// The close broadcasts no running-tool clear -- no session info at all. The
	// frontend drops a span's running_tool entry when the result row above lands,
	// so a provider never sends an end message; see closeZCodeToolCall. Asserted
	// as a nil payload for the reason the `started` test above gives: NotContains
	// passes vacuously against a nil map, so it would state nothing here.
	assert.Nil(t, sink.LastSessionInfo())
}

func TestHandleZCodeOutput_ToolError_ClosesTheCallToo(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.toolInvocations["c1"] = &zcodeToolInvocation{spanID: "c1", nativeCallID: "c1", name: "Edit"}
	zcodeOwnTestTool(t, a, "c1")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"error","toolCallId":"c1","error":{"message":"file not found"}}`))

	require.Equal(t, 1, sink.MessageCount())
	assert.True(t, sink.Messages()[0].Closing)
	assert.Equal(t, 1, sink.ClosedSpanCount())
}

// A background turn's tool call must not be counted against the user's turn.
func TestHandleZCodeOutput_ToolResult_DuringABackgroundTurnDoesNotCount(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"inputSource":"background_task"}`)
	a.toolInvocations["c1"] = &zcodeToolInvocation{spanID: "c1", nativeCallID: "c1", name: "Bash"}
	zcodeOwnTestTool(t, a, "c1")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, `{"kind":"result","toolCallId":"c1","result":{}}`))

	require.Equal(t, 1, sink.MessageCount(), "the call still closes")
	assert.True(t, sink.Messages()[0].Closing)
	a.Mu.Lock()
	toolUses := a.TurnToolUses
	a.Mu.Unlock()
	assert.Equal(t, 0, toolUses)
}

// The batch summary arrives AFTER the per-call results and only summarizes them, so
// it must close only a call that was opened and never reached a final state.
func TestHandleZCodeOutput_ToolBatch_BackfillsOnlyTheLostCalls(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.toolInvocations["finished"] = &zcodeToolInvocation{spanID: "finished", nativeCallID: "finished", name: "Bash", final: true, lastFrame: []byte(`{"type":"tool.updated"}`)}
	zcodeOwnTestTool(t, a, "finished")
	a.toolInvocations["lost"] = &zcodeToolInvocation{spanID: "lost", nativeCallID: "lost", name: "Read", lastFrame: []byte(`{"type":"tool.updated","payload":{"kind":"scheduled","toolCallId":"lost","toolName":"Read"}}`)}
	zcodeOwnTestTool(t, a, "lost")
	// A call that the model stream identified but the agent never announced opened
	// no span, so the batch has nothing to close for it.
	a.toolInvocations["stream-only"] = &zcodeToolInvocation{spanID: "stream-only", nativeCallID: "stream-only", name: "Grep"}
	zcodeOwnTestTool(t, a, "stream-only")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"batch","toolCallIds":["finished","lost","stream-only","never-seen",""],"successCount":2}`))

	require.Equal(t, 1, sink.MessageCount(), "only the lost call is backfilled")
	msg := sink.Messages()[0]
	assert.Equal(t, zcodeTestSpanID(t, sink, "lost"), msg.SpanID)
	assert.Equal(t, "Read", msg.SpanType)
	assert.True(t, msg.Closing)
}

func TestHandleZCodeOutput_ToolUpdated_IgnoresAnIdlessOrUnknownKind(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, `{"kind":"scheduled"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated, `{"kind":"result"}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventToolUpdated, `{"kind":"a_kind_this_build_invented","toolCallId":"c1"}`))
	a.HandleOutput(zcodeEventLine(t, 4, contracts.ZCodeEventToolUpdated, `{"toolCallId":"c1"}`))

	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, len(sink.OpenSpans()))
}

// --- subagents ---

// The two questions are opposites and the wire fields that answer them are
// different: the Agent tool STARTS a subagent, while `source`/`agentId`/
// `childSessionId` mark an update a subagent PRODUCED.
func TestZCodeToolSpawnsSubagent(t *testing.T) {
	t.Parallel()

	assert.True(t, zcodeToolSpawnsSubagent(zcodeToolUpdated{ToolName: contracts.ZCodeToolNameAgent}),
		"the Agent tool spawns one even before a child session exists")
	assert.False(t, zcodeToolSpawnsSubagent(zcodeToolUpdated{ToolName: contracts.ZCodeToolNameBash}))
	assert.False(t, zcodeToolSpawnsSubagent(zcodeToolUpdated{
		ToolName: contracts.ZCodeToolNameBash, Source: ToolSourceSubagent, ChildSessionID: "child-1",
	}), "a subagent's OWN Bash call does not spawn anything")
}

func TestZCodeToolFromSubagent(t *testing.T) {
	t.Parallel()

	assert.True(t, zcodeToolFromSubagent(zcodeToolUpdated{Source: ToolSourceSubagent}))
	assert.True(t, zcodeToolFromSubagent(zcodeToolUpdated{ParentToolCallID: "spawn-1"}))
	assert.False(t, zcodeToolFromSubagent(zcodeToolUpdated{ToolName: contracts.ZCodeToolNameAgent}),
		"the spawn itself belongs to the main conversation")
	assert.False(t, zcodeToolFromSubagent(zcodeToolUpdated{ToolName: contracts.ZCodeToolNameBash}))
}

func TestHandleZCodeOutput_SubagentSpawnOpensNoSpanAndRemembersThePrompt(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"spawn-1","toolName":"Agent",
		  "input":{"prompt":"investigate the flake","description":"flake hunt"}}`))

	require.Equal(t, 1, sink.MessageCount())
	assert.Equal(t, 0, len(sink.OpenSpans()),
		"a subagent spawn holds no rail: its output lands in a child transcript")
	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1)
	child := sink.Child(rows[0].ChildAgentID)
	require.Len(t, child.Messages(), 1)
	assert.JSONEq(t, `{"content":"investigate the flake"}`, string(child.Messages()[0].Content))
}

// The background-task path creates the row (and the child transcript). The tool
// result closes THAT row -- both paths key by the tool-call id, so one subagent has
// exactly one row.
func TestHandleZCodeOutput_SubagentEndClosesTheRowTheBackgroundPathCreated(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.toolInvocations["spawn-1"] = &zcodeToolInvocation{spanID: "spawn-1", nativeCallID: "spawn-1", name: contracts.ZCodeToolNameAgent}
	zcodeOwnTestTool(t, a, "spawn-1")

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"task-1","toolCallId":"spawn-1","toolName":"Agent","taskKind":"subagent",
		  "childSessionId":"child-1","status":"running"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"result","toolCallId":"spawn-1","toolName":"Agent","childSessionId":"child-1",
		  "description":"flake hunt","result":{"content":"done"}}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1, "one subagent must produce exactly one registry row")
	assert.Equal(t, "child-1", tasks[0].RowKey)
	assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
	assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
	assert.NotEmpty(t, tasks[0].ChildAgentID, "the row the lifecycle closed is the one that carries the child linkage")
}

func TestHandleZCodeOutput_SubagentEndWithAnErrorFailsTheRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"task-1","toolCallId":"spawn-1","toolName":"Agent","taskKind":"subagent","status":"running"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"error","toolCallId":"spawn-1","toolName":"Agent","agentType":"reviewer"}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.StatusFailed, tasks[0].Status)
}

// An Agent tool call the app-server never reported as a background task has no child
// transcript, so a registry row for it would open nothing. Its result is persisted in
// this transcript either way.
func TestHandleZCodeOutput_SubagentEndWithNoRegistryRowCreatesNone(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"result","toolCallId":"spawn-1","toolName":"Agent","result":{"content":"done"}}`))

	assert.Empty(t, sink.BackgroundTasks())
	assert.Equal(t, 1, sink.MessageCount(), "the result still lands in the parent transcript")
}

// --- session.updated, the overloaded event ---

func TestHandleZCodeOutput_SessionUpdated_ModelResponsePersistsTheAssistantText(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"content":"Here is the answer.","stopReason":"end_turn","contextWindow":200000,
		  "usage":{"inputTokens":50,"outputTokens":10,"totalTokens":60,"cacheReadTokens":5}}`))

	require.Equal(t, 1, sink.MessageCount())
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			Content string `json:"content"`
		} `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(sink.Messages()[0].Content, &env))
	assert.Equal(t, contracts.ZCodeEventSessionUpdated, env.Type)
	assert.Equal(t, "Here is the answer.", env.Payload.Content)

	usage, ok := sink.LastSessionInfo()["context_usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(45), usage["input_tokens"],
		"the projection subtracts the cache bucket out of the cache-inclusive input")
	assert.Equal(t, int64(5), usage["cache_read_input_tokens"])
	assert.Equal(t, int64(200000), usage["context_window"])
}

// A tool-only step reports an EMPTY content with a stop reason. Persisting it would
// put a blank assistant bubble between the tool cards.
func TestHandleZCodeOutput_SessionUpdated_EmptyContentPersistsNothingButKeepsTheUsage(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"content":"","stopReason":"tool_calls","usage":{"inputTokens":7,"totalTokens":7}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"content":"   ","stopReason":"tool_calls"}`))

	assert.Equal(t, 0, sink.MessageCount())
	usage, ok := sink.LastSessionInfo()["context_usage"].(map[string]any)
	require.True(t, ok, "the usage of a tool-only step still counts")
	assert.Equal(t, int64(7), usage["input_tokens"])
}

// `main_turn` is the running turn's reply. It persists like every model response
// did before the predicate existed.
func TestHandleZCodeOutput_SessionUpdated_MainTurnPersistsTheAssistantText(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"content":"The answer.","querySource":"main_turn","stopReason":"end_turn","usage":{"inputTokens":3,"outputTokens":1,"totalTokens":4}}`))

	require.Equal(t, 1, sink.MessageCount())
	usage, ok := sink.LastSessionInfo()["context_usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(3), usage["input_tokens"])
}

// Every generation the app-server makes for itself -- the completion verifier, the
// goal summary title, the compaction summary -- rides the same event. Persisting one
// puts raw verifier JSON into the chat, and recording its usage moves the context
// meter for a request the user never made. The running turn's own deltas stay
// buffered through it: the side query is a DIFFERENT model call, and its response
// must not close the main turn's stream.
func TestHandleZCodeOutput_SessionUpdated_SideQueryPersistsNothingAndKeepsTheMainTurnBuffered(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"kind":"text_delta","assistantMessageId":"main-1","delta":"answer"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"kind":"reasoning_delta","assistantMessageId":"main-1","delta":"think"}`))

	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
		`{"content":"{\"passed\": true}","querySource":"target_completion_verification","stopReason":"stop","usage":{"inputTokens":99,"outputTokens":9,"totalTokens":108}}`))

	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
	_, usage := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	assert.False(t, usage, "a side query's usage must not reach the context meter")
	assert.Equal(t, len("think"), a.generationBuffer.RetainedTextLenForTest(zcodeReasoningScope("main-1")),
		"the running turn's reasoning stays buffered")
	assert.Equal(t, len("answer"), a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("main-1")),
		"the running turn's text stays buffered")
}

func TestHandleZCodeOutput_SessionUpdated_TelemetryVariantsAreIgnored(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	for seq, payload := range []string{
		`{"messageCount":12,"modelRef":{"providerId":"p","modelId":"m"},"iteration":3}`,
		`{"baseURL":"https://api.example","requestId":"r-1","maxAttempts":3}`,
		`{}`,
		`{"stopReason":"end_turn"}`,
	} {
		a.HandleOutput(zcodeEventLine(t, int64(seq+1), contracts.ZCodeEventSessionUpdated, payload))
	}

	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
	assert.Equal(t, 0, len(sink.BackgroundTasks()))
}

// --- goal lifecycle (session.updated) ---

// A `target_changed` announcement is the app-server's own statement of a goal
// transition. It reports the goal LIVE, so the neutral sink writes the
// `goal_updated` row when the status or objective really changed.
func TestHandleZCodeOutput_GoalChangedSetReportsALiveGoal(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"action":"set","source":"command","target":{"targetID":"g1","sessionID":"sess-1",`+
			`"objective":"Ship the parity matrix","summaryTitle":"Parity","status":"active",`+
			`"tokenBudget":null,"tokensUsed":0,"timeUsedSeconds":0,"time":{"created":1,"updated":2}}}`))

	goals := sink.Goals()
	require.Len(t, goals, 1)
	assert.Equal(t, "Ship the parity matrix", goals[0].Objective)
	assert.Equal(t, "g1", goals[0].NativeID)
	assert.Equal(t, agent.GoalStatusActive, goals[0].Status)
	assert.False(t, goals[0].Snapshot, "a target change announces; it does not restate")
	assert.Equal(t, 0, sink.MessageCount())
}

// The completion transition is the one the card has been wrong about: the
// protocol word `complete` maps to DONE.
func TestHandleZCodeOutput_GoalChangedStatusUpdatedToCompleteReportsDone(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"action":"status_updated","source":"runtime","target":{"targetID":"g1","sessionID":"sess-1",`+
			`"objective":"Ship the parity matrix","summaryTitle":"Parity","status":"complete",`+
			`"tokenBudget":null,"tokensUsed":1200,"timeUsedSeconds":90,"time":{"created":1,"updated":2}}}`))

	got, ok := sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, agent.GoalStatusDone, got.Status)
	assert.Empty(t, got.StatusDetail,
		"DONE states the whole word; a detail would read \"Goal achieved: X (complete)\"")
}

// `cleared` and a null target both state the removal. The action word wins even
// beside a full target object: a stale object must not resurrect a cleared goal.
func TestHandleZCodeOutput_GoalChangedClearedCallsClearGoal(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]string{
		"the cleared action": `{"action":"cleared","source":"command","target":null}`,
		"a null target":      `{"action":"status_updated","source":"runtime","target":null}`,
		"the cleared action beside a target object": `{"action":"cleared","source":"command","target":{` +
			`"targetID":"g1","objective":"Ship it","status":"active"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, payload))

			assert.Equal(t, 1, sink.GoalClears())
			assert.Empty(t, sink.Goals(), "the cleared action wins alone; the stale object writes nothing")
			assert.Equal(t, []bool{false}, sink.GoalClearSnapshots(),
				"a target change announces the removal; it does not restate it")
		})
	}
}

// The goal check's `started` marks the goal "verifying" in its detail and writes
// no row of its own. The three finals persist their frame and drop the detail.
func TestHandleZCodeOutput_GoalVerificationStartedReportsTheVerifyingDetail(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"action":"set","source":"command","target":{"targetID":"g1","sessionID":"sess-1",`+
			`"objective":"Ship the parity matrix","summaryTitle":"Parity","status":"active",`+
			`"tokenBudget":null,"tokensUsed":0,"timeUsedSeconds":0,"time":{"created":1,"updated":2}}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"verificationId":"v1","targetId":"g1","goalIteration":1,"status":"started"}`))

	got, ok := sink.LastGoal()
	require.True(t, ok)
	assert.Equal(t, "Ship the parity matrix", got.Objective)
	assert.Equal(t, agent.GoalStatusActive, got.Status, "the goal keeps its status while the check runs")
	assert.Equal(t, "verifying", got.StatusDetail)
	assert.Equal(t, 0, sink.NotificationCount(), "the start of a check is no row")
}

func TestHandleZCodeOutput_GoalVerificationFinalsPersistAndDropTheDetail(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"completed", "failed_closed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
				`{"action":"set","source":"command","target":{"targetID":"g1","sessionID":"sess-1",`+
					`"objective":"Ship the parity matrix","summaryTitle":"Parity","status":"active",`+
					`"tokenBudget":null,"tokensUsed":0,"timeUsedSeconds":0,"time":{"created":1,"updated":2}}}`))
			a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
				`{"verificationId":"v1","targetId":"g1","goalIteration":1,"status":"started"}`))
			a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated,
				`{"verificationId":"v1","targetId":"g1","goalIteration":2,"status":"`+status+`",`+
					`"verification":{"passed":false,"reason":"not yet","nextAction":"Run the tests"}}`))

			require.Equal(t, 1, sink.NotificationCount(), "the final state of a check is a row")
			got, ok := sink.LastGoal()
			require.True(t, ok)
			assert.Empty(t, got.StatusDetail, "the check is over and the report drops the phrase")
		})
	}
}

// --- compaction lifecycle and microcompact (session.updated) ---

func TestHandleZCodeOutput_ACompactionStartIsLiveStateOnly(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"operationId":"c1","status":"started","trigger":"auto"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"operationId":"c1","status":"retrying","trigger":"auto"}`))
	assert.Empty(t, sink.PersistedNotifications())
	assert.Empty(t, sink.Messages())
	assert.Equal(t, []any{map[string]any{"trigger": "auto"}}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
}

func TestHandleZCodeOutput_ACompactionEndStoresOneRowAndEndsTheLiveState(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"completed", "skipped", "failed", "interrupted"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
				`{"operationId":"c1","status":"started","trigger":"auto"}`))
			a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
				`{"operationId":"c1","status":"`+status+`","trigger":"auto"}`))
			require.Len(t, sink.PersistedNotifications(), 1)
			assert.Contains(t, string(sink.PersistedNotifications()[0].Content), `"status":"`+status+`"`)
			assert.Equal(t, []any{map[string]any{"trigger": "auto"}, nil}, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
		})
	}
}

func TestHandleZCodeOutput_AnUnknownCompactionStatusPersists(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"operationId":"c1","status":"future-status","trigger":"auto"}`))
	assert.Len(t, sink.PersistedNotifications(), 1)
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyCompaction))
}

// A microcompact rewrites a fraction of the context and carries no metadata. It
// is its own boundary.
func TestHandleZCodeOutput_MicrocompactBoundaryPersists(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"strategy":"local_tool_result_clear","tokensSaved":4000,"clearedToolCallIds":["t1"],"trigger":"token_pressure"}`))

	require.Equal(t, 1, sink.NotificationCount())
	assert.Equal(t, 0, sink.MessageCount())
}

// --- the other session.updated shapes ---

// Only the scheduled retry is worth a row: it is the one network status a user
// must see, and the others hold headers and base URLs.
func TestHandleZCodeOutput_NetworkRetryPersistsAndOtherStatusesDrop(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		payload string
		rows    int
	}{
		"a scheduled retry with its api-retry record": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","attempt":2,"maxAttempts":5,"delayMs":4000,` +
				`"statusCode":529,"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5,` +
				`"retryDelayMs":4000,"errorStatus":529,"error":"overloaded"}}}}`,
			rows: 1,
		},
		"a scheduled retry with no api-retry record": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","attempt":2}`,
			rows:    0,
		},
		"a started request": {
			payload: `{"type":"model_request_started","requestId":"q1","baseURL":"https://api.example","querySource":"main_turn"}`,
			rows:    0,
		},
		"a scheduled retry of the main turn": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","querySource":"main_turn",` +
				`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5}}}}`,
			rows: 1,
		},
		// A side query is a model call the app-server makes for itself. Its retry
		// is no more the user's than its reply, so the main-reply rule drops it.
		"a scheduled retry of the completion verifier": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","querySource":"target_completion_verification",` +
				`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5}}}}`,
			rows: 0,
		},
		"a scheduled retry of the goal summary title": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","querySource":"goal_summary_title",` +
				`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5}}}}`,
			rows: 0,
		},
		"a scheduled retry of the compaction summary": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","querySource":"compact",` +
				`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5}}}}`,
			rows: 0,
		},
		"a scheduled retry with a query source that is not a string": {
			payload: `{"type":"model_retry_scheduled","requestId":"q1","querySource":5,` +
				`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":2,"maxRetries":5}}}}`,
			rows: 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, tc.payload))

			assert.Equal(t, tc.rows, sink.NotificationCount())
			assert.Equal(t, 0, sink.MessageCount())
		})
	}
}

// The live model API retry follows the foreground owner's physical requests.
// An established call carries no indicator, the schedule publishes Waiting 2/5,
// the handoff to the retry's new request ID publishes Running 2/5, and the
// completion publishes an explicit null. A side query, a background owner, an
// archive event and the late completion of the handed-off predecessor interleave
// without a single extra update. The schedule's own retry notice is the one
// persisted history row.
func TestHandleZCodeOutput_PublishesTheLiveModelAPIRetry(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	const backgroundID = "background"
	a.HandleOutput(zcodeTurnEventLine(t, 0, backgroundID, contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"background_task"}`))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"A","attempt":1,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`))
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry),
		"an established call carries no active retry")

	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,`+
			`"delayMs":4000,"statusCode":529,"message":"Overloaded","modelCall":{"logicalCallId":"L1"},`+
			`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":1,"maxRetries":4,"retryDelayMs":4000,"errorStatus":529,"error":"overloaded"}}}}`))

	// This side-query schedule would otherwise renew the current retry.
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,`+
			`"delayMs":99,"querySource":"compact","modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 0, backgroundID, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"BG","attempt":1,"modelCall":{"logicalCallId":"L3"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 0, backgroundID, contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"BG","attempt":1,"nextAttempt":2,"maxAttempts":5,`+
			`"modelCall":{"logicalCallId":"L3"}}`))
	a.Mu.Lock()
	backgroundRetry := a.turns[backgroundID].modelAPIRetry
	a.Mu.Unlock()
	assert.Nil(t, backgroundRetry, "the live retry state belongs only to the foreground")
	a.dispatchZCodeEventOrdered(zcodeEventEnvelope{
		SessionID: "sess-1", TurnID: "turn-1", Type: contracts.ZCodeEventSessionUpdated, archive: true,
		Payload: json.RawMessage(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,` +
			`"maxAttempts":5,"delayMs":88,"modelCall":{"logicalCallId":"L1"}}`),
	})
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 1,
		"the noise interleaves no live update")

	// Request B of the same logical call takes ownership; a delayed completion
	// of A then leaves the indicator on B until B completes.
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"B","attempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"A","modelCall":{"logicalCallId":"L1"}}`))
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 2,
		"a delayed completion of the predecessor clears nothing")
	assert.Empty(t, sink.LeapMuxNotifications(), "the predecessor cannot resolve the successor's retry notice")
	a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"B","modelCall":{"logicalCallId":"L1"}}`))

	values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
	require.Len(t, values, 3)
	assert.Equal(t, map[string]interface{}{
		"phase":          contracts.ModelAPIRetryPhaseWaiting,
		"attempt":        int64(2),
		"max_attempts":   int64(5),
		"retry_delay_ms": int64(4000),
		"error_status":   529,
		"error":          "Overloaded",
	}, values[0])
	assert.Equal(t, map[string]interface{}{
		"phase":        contracts.ModelAPIRetryPhaseRunning,
		"attempt":      int64(2),
		"max_attempts": int64(5),
		"error_status": 529,
		"error":        "Overloaded",
	}, values[1])
	assert.Nil(t, values[2], "the completion clears the indicator with an explicit null")
	assert.Len(t, sink.PersistedNotifications(), 1, "the schedule keeps its one retry history notice")
	require.Len(t, sink.LeapMuxNotifications(), 1)
	assert.Equal(t, contracts.NotificationTypeApiRetryResolved, sink.LeapMuxNotifications()[0][contracts.NotificationFieldType])
}

func TestZCodeArchivedRetryResolutionKeepsTurnOwnership(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := func(turnID, payload string) {
		a.dispatchZCodeEventOrdered(zcodeEventEnvelope{
			SessionID: "sess-1", TurnID: turnID, Type: contracts.ZCodeEventSessionUpdated,
			archive: true, Payload: json.RawMessage(payload),
		})
	}
	update("archived-turn", `{"type":"model_retry_scheduled","requestId":"A","querySource":"main_turn",`+
		`"modelCall":{"logicalCallId":"archived-call"},"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":1,"maxRetries":4}}}}`)
	require.Len(t, sink.PersistedNotifications(), 1)
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
	const complete = `{"type":"model_request_completed","requestId":"A","modelCall":{"logicalCallId":"archived-call"}}`
	update("different-turn", complete)
	assert.Empty(t, sink.LeapMuxNotifications(), "another turn cannot resolve the archived retry")
	update("archived-turn", complete)
	update("archived-turn", complete)
	require.Len(t, sink.LeapMuxNotifications(), 1)
	assert.Equal(t, contracts.NotificationTypeApiRetryResolved, sink.LeapMuxNotifications()[0][contracts.NotificationFieldType])
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

func TestZCodeLiveModelAPIRetryKeepsExactCompletionIdentity(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		call string
	}{
		{name: "absent optional call"},
		{name: "malformed call", call: `,"modelCall":[]`},
		{name: "malformed logical ID", call: `,"modelCall":{"logicalCallId":7}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L"}}`)
			update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"modelCall":{"logicalCallId":"L"}}`)
			update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L"}}`)
			const complete = `{"type":"model_request_completed","requestId":`
			update(complete + `"A"` + tc.call + `}`)
			require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 2, "the previous request cannot clear the current retry")
			update(complete + `"B"` + tc.call + `}`)
			values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.Len(t, values, 3, "the exact current request can complete without usable optional call metadata")
			assert.Nil(t, values[2])
		})
	}
}

func TestZCodeLiveModelAPIRetryRejectsConflictingSettlement(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"model_request_completed", "model_request_failed"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L"}}`)
			update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"modelCall":{"logicalCallId":"L"}}`)
			const conflict = `","requestId":"A","retryable":false,"modelCall":{"logicalCallId":"other-call"}}`
			update(`{"type":"` + status + conflict)
			assert.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 1, "a matching request ID cannot settle a conflicting logical call")
			update(`{"type":"` + status + `","requestId":"A","retryable":false,"modelCall":{"logicalCallId":"L"}}`)
			values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.Len(t, values, 2)
			assert.Nil(t, values[1])
		})
	}
}

func TestZCodeLiveModelAPIRetryRejectsReusedRequestForANextAttempt(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		wait bool
	}{
		{name: "with a schedule", wait: true},
		{name: "without a schedule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L"}}`)
			if tc.wait {
				update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"modelCall":{"logicalCallId":"L"}}`)
			}
			previous := len(sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
			update(`{"type":"model_request_started","requestId":"A","attempt":2,"modelCall":{"logicalCallId":"L"}}`)
			assert.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), previous, "a later attempt requires a new request ID")
			update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L"}}`)
			update(`{"type":"model_request_completed","requestId":"B"}`)
			values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.Len(t, values, previous+2)
			assert.Equal(t, map[string]any{"phase": contracts.ModelAPIRetryPhaseRunning, "attempt": int64(2)}, values[previous])
			assert.Nil(t, values[previous+1])
		})
	}
}

func TestZCodeLiveModelAPIRetryPreservesAndLearnsTheAttemptLimit(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		firstLimit string
		wantLimit  int64
	}{
		{name: "retain the known limit during the wait", firstLimit: `,"maxAttempts":5`, wantLimit: 5},
		{name: "learn the limit at the successor start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L"}` + tc.firstLimit + `}`)
			update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"delayMs":0,"modelCall":{"logicalCallId":"L"}}`)
			update(`{"type":"model_request_started","requestId":"B","attempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L"}}`)
			values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.Len(t, values, 2)
			waiting := map[string]any{"phase": contracts.ModelAPIRetryPhaseWaiting, "attempt": int64(2), "retry_delay_ms": int64(0)}
			if tc.wantLimit > 0 {
				waiting["max_attempts"] = tc.wantLimit
			}
			assert.Equal(t, waiting, values[0])
			assert.Equal(t, map[string]any{"phase": contracts.ModelAPIRetryPhaseRunning, "attempt": int64(2), "max_attempts": int64(5)}, values[1])
		})
	}
}

// A later attempt cannot hand ownership to a request of a different logical
// call, and a schedule of another call cannot renew the live state.
func TestHandleZCodeOutput_LiveModelAPIRetryRefusesAnotherLogicalCall(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"B","attempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L2"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"B","attempt":2,"nextAttempt":3,"maxAttempts":5,"modelCall":{"logicalCallId":"L2"}}`))

	values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
	require.Len(t, values, 1, "a different logical call in the same turn cannot take over")
	assert.Equal(t, int64(2), values[0].(map[string]interface{})[contracts.ModelAPIRetryFieldAttempt])
}

// A permanent failure clears the indicator and retains the failed request ID.
// An unlinked recovery start is refused; a linked successor of the retained
// request runs from its typed retry record even with a new logical call and no
// ordinary schedule. Its predecessor's delayed completion clears nothing, and
// the successor's own completion clears the indicator.
func TestHandleZCodeOutput_LiveModelAPIRetryFollowsALinkedStreamRecovery(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,"delayMs":4000,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_failed","requestId":"A","attempt":1,"retryable":false,"statusCode":500,"modelCall":{"logicalCallId":"L1"}}`))

	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"R1","modelCall":{"logicalCallId":"L9"},`+
			`"streamRecovery":{"attemptId":"x","retryNumber":1,"maxRetries":4,"recoveredFromRequestId":"OTHER"}}`))
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 2,
		"an unlinked recovery start is refused")

	a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"B","modelCall":{"logicalCallId":"L2"},`+
			`"streamRecovery":{"attemptId":"x","retryNumber":2,"maxRetries":4,"recoveredFromRequestId":"A"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 6, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"A","modelCall":{"logicalCallId":"L1"}}`))
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 3,
		"a delayed completion of the failed predecessor clears nothing")
	a.HandleOutput(zcodeTurnEventLine(t, 7, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_completed","requestId":"B","modelCall":{"logicalCallId":"L2"}}`))

	values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
	require.Len(t, values, 4)
	assert.Nil(t, values[1], "a permanent failure clears the indicator")
	assert.Equal(t, map[string]interface{}{
		"phase":        contracts.ModelAPIRetryPhaseRunning,
		"attempt":      int64(2),
		"max_attempts": int64(5),
	}, values[2])
	assert.Nil(t, values[3])
}

// A retryable failure keeps current ownership, and the next schedule updates
// the next attempt and delay. A schedule with no outer nextAttempt and
// maxAttempts derives them from the nested failed attempt plus one and its
// retry budget plus one; a malformed but present history record keeps its own
// classification and never corrupts the live facts.
func TestHandleZCodeOutput_LiveModelAPIRetryRenewsAndDerives(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"},`+
			`"_meta":{"zcode":{"apiRetry":{"kind":"api_retry","attempt":1,"maxRetries":4}}}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_request_failed","requestId":"A","attempt":1,"retryable":true,"modelCall":{"logicalCallId":"L1"}}`))
	require.Len(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), 1,
		"a retryable failure keeps current ownership")
	a.HandleOutput(zcodeTurnEventLine(t, 4, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":3,"maxAttempts":5,"delayMs":500,"modelCall":{"logicalCallId":"L1"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":4,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"},`+
			`"_meta":{"zcode":{"apiRetry":5}}}`))

	values := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
	require.Len(t, values, 3)
	assert.Equal(t, map[string]interface{}{
		"phase":        contracts.ModelAPIRetryPhaseWaiting,
		"attempt":      int64(2),
		"max_attempts": int64(5),
	}, values[0], "the nested failed attempt and retry budget derive 2/5")
	assert.Equal(t, map[string]interface{}{
		"phase":          contracts.ModelAPIRetryPhaseWaiting,
		"attempt":        int64(3),
		"max_attempts":   int64(5),
		"retry_delay_ms": int64(500),
	}, values[1], "the next schedule updates the next attempt and delay")
	assert.Equal(t, map[string]interface{}{
		"phase":        contracts.ModelAPIRetryPhaseWaiting,
		"attempt":      int64(4),
		"max_attempts": int64(5),
	}, values[2], "malformed history metadata keeps the live facts of the outer fields")
	assert.Len(t, sink.PersistedNotifications(), 2,
		"malformed but present history metadata keeps the base classification")
}

func TestZCodeLiveModelAPIRetryRejectsFirstAttemptsWhileActive(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name    string
		attempt string
		phase   string
	}{
		{name: "unrelated first attempt while waiting", attempt: `,"attempt":1`, phase: "waiting"},
		{name: "unrelated first attempt while running", attempt: `,"attempt":1`, phase: "running"},
		{name: "absent attempt", phase: "waiting"},
		{name: "null attempt", attempt: `,"attempt":null`, phase: "waiting"},
		{name: "zero attempt", attempt: `,"attempt":0`, phase: "waiting"},
		{name: "fractional attempt", attempt: `,"attempt":1.5`, phase: "waiting"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
			update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5}`)
			requestID := "A"
			if test.phase == "running" {
				update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L1"}}`)
				requestID = "B"
			}
			before := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.NotEmpty(t, before)
			assert.Equal(t, test.phase, before[len(before)-1].(map[string]any)["phase"])

			update(`{"type":"model_request_started","requestId":"OTHER","modelCall":{"logicalCallId":"L2"}` + test.attempt + `}`)
			assert.Equal(t, before, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
			update(fmt.Sprintf(`{"type":"model_request_completed","requestId":%q}`, requestID))
			assert.Equal(t, append(before, nil), sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
		})
	}
}

func TestZCodeLiveModelAPIRetryHandsOffRepeatedStreamRecoveryMetadata(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_request_failed","requestId":"A","retryable":false}`)
	const recovery = `,"modelCall":{"logicalCallId":"L2"},"streamRecovery":{"attemptId":"recovery","retryNumber":2,"maxRetries":4,"recoveredFromRequestId":"A"}}`
	update(`{"type":"model_request_started","requestId":"B","attempt":1,"maxAttempts":5` + recovery)
	update(`{"type":"model_retry_scheduled","requestId":"B","attempt":1,"nextAttempt":2,"maxAttempts":5` + recovery)
	update(`{"type":"model_request_started","requestId":"C","attempt":2,"maxAttempts":5` + recovery)
	update(`{"type":"model_request_completed","requestId":"B"}`)
	values := []any{
		map[string]any{"phase": "running", "attempt": int64(2), "max_attempts": int64(5)},
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)},
		map[string]any{"phase": "running", "attempt": int64(2), "max_attempts": int64(5)},
	}
	assert.Equal(t, values, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
	update(`{"type":"model_request_completed","requestId":"C"}`)
	assert.Equal(t, append(values, nil), sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

func TestZCodeLiveModelAPIRetryHandoffsOffPeakQueueAttempts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		initial     bool
		wantWaiting int64
	}{
		{name: "first attempt reuses the request ID", initial: true, wantWaiting: 2},
		{name: "later attempt receives a new request ID", wantWaiting: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
			if tc.initial {
				update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,"reason":"offpeak_queued","modelCall":{"logicalCallId":"L1"}}`)
				update(`{"type":"model_request_started","requestId":"X","attempt":1,"modelCall":{"logicalCallId":"unrelated"}}`)
				update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
			} else {
				update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L1"}}`)
				update(`{"type":"model_retry_scheduled","requestId":"B","attempt":2,"nextAttempt":3,"maxAttempts":5,"reason":"offpeak_queued","modelCall":{"logicalCallId":"L1"}}`)
				update(`{"type":"model_request_started","requestId":"C","attempt":2,"modelCall":{"logicalCallId":"L1"}}`)
				update(`{"type":"model_request_completed","requestId":"B"}`)
			}

			got := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.GreaterOrEqual(t, len(got), 2)
			assert.Equal(t, contracts.ModelAPIRetryPhaseWaiting, got[len(got)-2].(map[string]any)["phase"])
			assert.Equal(t, map[string]any{
				"phase":   contracts.ModelAPIRetryPhaseRunning,
				"attempt": tc.wantWaiting, "max_attempts": int64(5),
				"error": "offpeak_queued",
			}, got[len(got)-1])
			if tc.initial {
				update(`{"type":"model_request_completed","requestId":"A"}`)
			} else {
				update(`{"type":"model_request_completed","requestId":"C"}`)
			}
			assert.Equal(t, append(got, nil), sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
		})
	}
}

func TestZCodeLiveModelAPIRetryOffPeakRestartAtTheAttemptLimit(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1,"maxAttempts":1,"modelCall":{"logicalCallId":"L"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"reason":"offpeak_queued","modelCall":{"logicalCallId":"L"}}`)
	update(`{"type":"model_request_started","requestId":"A","attempt":1,"maxAttempts":1,"modelCall":{"logicalCallId":"L"}}`)
	assert.Equal(t, []any{
		map[string]any{"phase": contracts.ModelAPIRetryPhaseWaiting, "attempt": int64(2), "error": "offpeak_queued"},
		map[string]any{"phase": contracts.ModelAPIRetryPhaseRunning, "attempt": int64(2), "error": "offpeak_queued"},
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

func TestZCodeLiveModelAPIRetryStartsFromScheduleWhenPreflightFails(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_failed","requestId":"A","attempt":1,"retryable":true,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"invalid","attempt":1,"nextAttempt":2,"maxAttempts":5}`)
	assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
	update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_request_started","requestId":"X","attempt":2,"modelCall":{"logicalCallId":"unrelated"}}`)
	update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_request_completed","requestId":"A"}`)
	update(`{"type":"model_request_completed","requestId":"B"}`)
	update(`{"type":"model_request_failed","requestId":"A","attempt":1,"retryable":true,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","attempt":1,"nextAttempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`)
	assert.Equal(t, []any{
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)},
		map[string]any{"phase": "running", "attempt": int64(2), "max_attempts": int64(5)},
		nil,
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))

	update(`{"type":"model_request_failed","requestId":"new","attempt":1,"retryable":true,"modelCall":{"logicalCallId":"L2"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"new","attempt":1,"nextAttempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L2"}}`)
	updates := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
	require.Len(t, updates, 4)
	assert.Equal(t, "waiting", updates[3].(map[string]any)["phase"])
}

func TestZCodeLiveModelAPIRetryRejectsInvalidBudgetFacts(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		wire string
	}{
		{name: "outer total without a matching outer attempt does not borrow the nested attempt", wire: `"maxAttempts":5,"_meta":{"zcode":{"apiRetry":{"attempt":2,"maxRetries":4}}}`},
		{name: "null outer attempt is invalid rather than absent", wire: `"nextAttempt":null,"maxAttempts":5,"_meta":{"zcode":{"apiRetry":{"attempt":2,"maxRetries":4}}}`},
		{name: "fractional outer attempt is invalid rather than absent", wire: `"nextAttempt":2.5,"maxAttempts":5,"_meta":{"zcode":{"apiRetry":{"attempt":2,"maxRetries":4}}}`},
		{name: "missing nested budget is invalid", wire: `"_meta":{"zcode":{"apiRetry":{"attempt":2}}}`},
		{name: "negative nested budget is invalid", wire: `"_meta":{"zcode":{"apiRetry":{"attempt":2,"maxRetries":-5}}}`},
		{name: "null outer total is invalid", wire: `"nextAttempt":2,"maxAttempts":null`},
		{name: "unsafe outer attempt is invalid", wire: `"nextAttempt":9007199254740992,"maxAttempts":9007199254740992`},
		{name: "unsafe outer total is invalid", wire: `"nextAttempt":2,"maxAttempts":9007199254740992`},
		{name: "nested attempt cannot grow beyond the safe integer limit", wire: `"_meta":{"zcode":{"apiRetry":{"attempt":9007199254740991,"maxRetries":9007199254740991}}}`},
		{name: "nested total cannot grow beyond the safe integer limit", wire: `"_meta":{"zcode":{"apiRetry":{"attempt":1,"maxRetries":9007199254740991}}}`},
		{name: "outer total cannot be smaller than the attempt", wire: `"nextAttempt":3,"maxAttempts":2`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1}`)
			// Keep a valid waiting state so each malformed schedule must leave it intact.
			update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5,"delayMs":7}`)
			before := sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry)
			require.Len(t, before, 1)
			update(`{"type":"model_retry_scheduled","requestId":"A","delayMs":8,` + test.wire + `}`)
			assert.Equal(t, before, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
		})
	}
}

func TestZCodeLiveModelAPIRetryNeverBorrowsPartOfANestedBudget(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":3,` +
		`"_meta":{"zcode":{"apiRetry":{"attempt":1,"maxRetries":4}}}}`)
	assert.Equal(t, []any{
		map[string]any{"phase": "waiting", "attempt": int64(3)},
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

func TestZCodeLiveModelAPIRetryRequiresAValidRecoveryRecord(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name   string
		record string
	}{
		{name: "absent budget", record: `{"attemptId":"recovery","retryNumber":2,"recoveredFromRequestId":"A"}`},
		{name: "null budget", record: `{"attemptId":"recovery","retryNumber":2,"maxRetries":null,"recoveredFromRequestId":"A"}`},
		{name: "fractional budget", record: `{"attemptId":"recovery","retryNumber":2,"maxRetries":3.5,"recoveredFromRequestId":"A"}`},
		{name: "impossible budget", record: `{"attemptId":"recovery","retryNumber":2,"maxRetries":1,"recoveredFromRequestId":"A"}`},
		{name: "overflowing total", record: `{"attemptId":"recovery","retryNumber":2,"maxRetries":9007199254740991,"recoveredFromRequestId":"A"}`},
		{name: "missing recovery attempt ID", record: `{"retryNumber":2,"maxRetries":4,"recoveredFromRequestId":"A"}`},
		{name: "wrong recovery record type", record: `true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			update := startZCodeModelRetryTestTurn(t, a)
			update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
			update(`{"type":"model_request_failed","requestId":"A","retryable":false}`)
			const start = `{"type":"model_request_started","requestId":"B","attempt":1,"modelCall":{"logicalCallId":"L2"},"streamRecovery":`
			update(start + test.record + `}`)
			assert.Empty(t, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
			update(start + `{"attemptId":"recovery","retryNumber":2,"maxRetries":4,"recoveredFromRequestId":"A"}}`)
			assert.Equal(t, []any{
				map[string]any{"phase": "running", "attempt": int64(2), "max_attempts": int64(5)},
			}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry), "the invalid record must leave the predecessor available")
		})
	}
}

func TestZCodeLiveModelAPIRetryRenewsOptionalDetails(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5,"delayMs":4000,"statusCode":529,"message":"old"}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5,"delayMs":null,"statusCode":null}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5,"delayMs":0,"statusCode":600,"reason":"new"}`)
	update(`{"type":"model_request_started","requestId":"B","attempt":2,"maxAttempts":5,"modelCall":{"logicalCallId":"L1"}}`)

	assert.Equal(t, []any{
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5), "retry_delay_ms": int64(4000), "error_status": 529, "error": "old"},
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)},
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5), "retry_delay_ms": int64(0), "error": "new"},
		map[string]any{"phase": "running", "attempt": int64(2), "max_attempts": int64(5), "error": "new"},
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

func TestZCodeLiveModelAPIRetryNeverReturnsToARetainedForegroundTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1,"modelCall":{"logicalCallId":"L1"}}`)
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5}`)
	a.Mu.Lock()
	previous := a.foregroundZCodeTurnLocked()
	// A pending native end keeps the old owner until canonical reconciliation.
	previous.pendingNative = &zcodePendingNativeSettlement{}
	a.stopZCodeTurnWatcherLocked(previous)
	a.Mu.Unlock()

	a.HandleOutput(zcodeTurnEventLine(t, 0, "new-turn", contracts.ZCodeEventTurnStarted, `{"turnNumber":2}`))
	a.Mu.Lock()
	retained := a.turns[previous.id]
	retainedRetry := previous.modelAPIRetry
	a.Mu.Unlock()
	require.Same(t, previous, retained)
	assert.Nil(t, retainedRetry, "foreground retirement drops retry state and predecessor proof")
	update(`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5,"delayMs":50}`)
	a.HandleOutput(zcodeTurnEventLine(t, 0, "new-turn", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	update(`{"type":"model_request_started","requestId":"B","attempt":2,"modelCall":{"logicalCallId":"L1"}}`)

	assert.Equal(t, []any{
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)}, nil,
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
}

type zcodeRetryCallbackSink struct {
	*agenttest.Sink
	beforeRetry func(any)
}

func (s *zcodeRetryCallbackSink) BroadcastSessionInfo(info map[string]any) {
	if value, ok := info[contracts.SessionInfoKeyModelAPIRetry]; ok {
		s.beforeRetry(value)
	}
	s.Sink.BroadcastSessionInfo(info)
}

func TestZCodeLiveModelAPIRetryOrdersCallbacksWithProcessExit(t *testing.T) {
	t.Parallel()

	sink := &zcodeRetryCallbackSink{Sink: &agenttest.Sink{}}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	update := startZCodeModelRetryTestTurn(t, a)
	update(`{"type":"model_request_started","requestId":"A","attempt":1}`)
	waiting := make(chan struct{})
	release := make(chan struct{})
	type callbackLocks struct {
		dispatchHeld bool
		stateFree    bool
	}
	observed := make(chan callbackLocks, 2)
	sink.beforeRetry = func(value any) {
		dispatchFree := a.dispatchMu.TryLock()
		if dispatchFree {
			a.dispatchMu.Unlock()
		}
		// Lock instead of TryLock: when SimulateExitForTest closes ProcessDone,
		// the per-turn recovery watcher exits concurrently through
		// finishZCodeTurnWatcher and briefly takes a.Mu. A blocking Lock waits
		// out that unrelated goroutine while still deadlocking (and failing on
		// ctx.Done) if the callback caller itself holds a.Mu.
		a.Mu.Lock()
		stateFree := true
		a.Mu.Unlock()
		observed <- callbackLocks{dispatchHeld: !dispatchFree, stateFree: stateFree}
		if state, active := value.(map[string]any); active && state != nil {
			close(waiting)
			<-release
		}
	}
	frame := zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventSessionUpdated,
		`{"type":"model_retry_scheduled","requestId":"A","nextAttempt":2,"maxAttempts":5}`)
	ctx := testutil.DeadlineContext(t)
	waitStarted := make(chan struct{})
	done := make(chan error, 1)
	go a.HandleOutput(frame)
	select {
	case <-waiting:
	case <-ctx.Done():
		close(release)
		t.Fatal("the waiting callback did not start")
	}
	a.SimulateExitForTest()
	go func() {
		close(waitStarted)
		done <- a.Wait()
	}()
	select {
	case <-waitStarted:
		close(release)
	case <-ctx.Done():
		close(release)
		t.Fatal("the process exit did not start")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the process exit did not finish")
	}
	assert.Equal(t, []any{
		map[string]any{"phase": "waiting", "attempt": int64(2), "max_attempts": int64(5)}, nil,
	}, sink.SessionInfoValues(contracts.SessionInfoKeyModelAPIRetry))
	require.Len(t, observed, 2)
	assert.Equal(t, callbackLocks{dispatchHeld: true, stateFree: true}, <-observed)
	assert.Equal(t, callbackLocks{dispatchHeld: true, stateFree: true}, <-observed)
}

func startZCodeModelRetryTestTurn(t *testing.T, a *Agent) func(string) {
	t.Helper()
	a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	return func(payload string) {
		t.Helper()
		a.HandleOutput(zcodeTurnEventLine(t, 0, "turn-1", contracts.ZCodeEventSessionUpdated, payload))
	}
}

// The registry fallback is the one model selection that states a switch. A
// selection with no origin is the session's own, and the post-turn session/read
// refreshes it.
func TestHandleZCodeOutput_ModelSelectedFallbackPersists(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"modelSelection":{"providerId":"p","modelId":"glm-5.3","options":{}},"previousModelSelection":{`+
			`"providerId":"p","modelId":"glm-6","options":{}},"origin":"registryFallback","contextWindow":200000}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"modelSelection":{"providerId":"p","modelId":"glm-5.3","options":{}},"previousModelSelection":{`+
			`"providerId":"p","modelId":"glm-6","options":{}},"contextWindow":200000}`))

	require.Equal(t, 1, sink.NotificationCount(), "only the registry fallback is a row")
	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, "p/glm-5.3", a.model)
	assert.Equal(t, int64(200000), a.contextWindow)
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, "p/glm-5.3", sink.LastSettingsRefresh().Model)
}

func TestHandleZCodeOutput_ModelFallbackRejectsInvalidSettings(t *testing.T) {
	t.Parallel()
	for _, selection := range []string{`null`, `{}`, `"model"`, `{"modelId":false}`} {
		sink := &agenttest.Sink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		a.model, a.contextWindow = "p/current", 100000
		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
			`{"modelSelection":`+selection+`,"origin":"registryFallback","contextWindow":200000}`))
		assert.Equal(t, "p/current", a.model)
		assert.Equal(t, int64(100000), a.contextWindow)
		assert.Zero(t, sink.SettingsRefreshCount())
	}
	for _, window := range []string{`null`, `0`, `-1`, `1.5`, `9223372036854775808`} {
		sink := &agenttest.Sink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		a.contextWindow = 100000
		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
			`{"modelSelection":{"providerId":"p","modelId":"next"},"origin":"registryFallback","contextWindow":`+window+`}`))
		assert.Equal(t, "p/next", a.model)
		assert.Equal(t, int64(100000), a.contextWindow)
		assert.Equal(t, 1, sink.SettingsRefreshCount())
	}
}

// A hook the user must see is a client-visible failure. An internal hook runs
// out of the user's sight and its failure is not theirs to read.
func TestHandleZCodeOutput_HookFailurePersistsOnlyWhenClientVisible(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		payload string
		rows    int
	}{
		"a visible failure": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"failed",` +
				`"descriptor":{"clientVisible":true,"sourceKind":"user"},"errorMessage":"boom"}`,
			rows: 1,
		},
		"a visible block": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"blocked",` +
				`"descriptor":{"clientVisible":true,"sourceKind":"user"},"blockReason":"policy"}`,
			rows: 1,
		},
		"an internal failure": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"failed",` +
				`"descriptor":{"clientVisible":false,"sourceKind":"internal"},"errorMessage":"boom"}`,
			rows: 0,
		},
		"a successful run": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"success",` +
				`"descriptor":{"clientVisible":true,"sourceKind":"user"}}`,
			rows: 0,
		},
		// ZCode reports a hook that ran past its time limit as a failed run whose
		// outcome is `timed_out`. The hook did not do its work, so the user must
		// see it.
		"a visible timeout": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"timed_out",` +
				`"descriptor":{"clientVisible":true,"sourceKind":"user"},"errorMessage":"Hook timed out"}`,
			rows: 1,
		},
		// A cancelled hook stopped because its turn stopped. That is not a failure.
		"a visible cancellation": {
			payload: `{"hookRunId":"h1","hookInvocationId":"i1","hookEventName":"PreToolUse","outcome":"cancelled",` +
				`"descriptor":{"clientVisible":true,"sourceKind":"user"},"errorMessage":"aborted"}`,
			rows: 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, tc.payload))

			assert.Equal(t, tc.rows, sink.NotificationCount())
			assert.Equal(t, 0, sink.MessageCount())
		})
	}
}

// The discard notice replaces the queued notice the same key already holds, so
// the reader sees the input is gone rather than still waiting.
func TestHandleZCodeOutput_SteerDiscardedPersists(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"user_removed", "session_resumed", "a_reason_from_a_later_release"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
				`{"pendingInputIds":["p1"],"reason":"`+reason+`","targetTurnId":"turn_1"}`))

			require.Equal(t, 1, sink.NotificationCount())
			assert.Equal(t, 0, sink.MessageCount())
		})
	}
}

// A promotion moves a queued input into a turn of its own. ZCode reports that as
// a discard from the steering queue, but the input runs: ZCode's own client
// skips the discard for this reason. A row would tell the user that the input is
// lost.
func TestHandleZCodeOutput_SteerPromotedPersistsNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"pendingInputIds":["p1"],"reason":"promoted","targetTurnId":"turn_1"}`))

	assert.Equal(t, 0, sink.NotificationCount())
	assert.Equal(t, 0, sink.MessageCount())
}

// The payload decode reads every discriminator raw. A key that one shape carries
// with an unexpected JSON type must not fail the decode, or the shape loses its
// row. The usage and the context window of a model response are such keys: a
// wrong type in either drops that value only, and the reply text still lands.
func TestHandleZCodeOutput_SessionUpdated_AWrongUsageTypeKeepsTheRow(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		payload  string
		messages int
		rows     int
	}{
		"a reply with a usage string": {
			payload:  `{"content":"The answer.","querySource":"main_turn","stopReason":"end_turn","usage":"n/a"}`,
			messages: 1,
		},
		"a reply with a context window string": {
			payload:  `{"content":"The answer.","querySource":"main_turn","stopReason":"end_turn","contextWindow":"200k"}`,
			messages: 1,
		},
		"a compaction with a usage array": {
			payload: `{"operationId":"c1","status":"completed","trigger":"auto","usage":[1,2]}`,
			rows:    1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, tc.payload))

			assert.Equal(t, tc.messages, sink.MessageCount())
			assert.Equal(t, tc.rows, sink.NotificationCount())
			_, usage := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
			assert.False(t, usage, "a usage of the wrong type states no usage")
		})
	}
}

// A context window of the wrong type drops the window only. The usage beside it
// still reaches the context meter.
func TestHandleZCodeOutput_SessionUpdated_AWrongContextWindowTypeKeepsTheUsage(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"content":"The answer.","querySource":"main_turn","stopReason":"end_turn","contextWindow":"200k",`+
			`"usage":{"inputTokens":50,"outputTokens":10,"totalTokens":60}}`))

	require.Equal(t, 1, sink.MessageCount())
	usage, ok := sink.LastSessionInfo()["context_usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, int64(50), usage["input_tokens"])
	a.Mu.Lock()
	window := a.contextWindow
	a.Mu.Unlock()
	assert.Zero(t, window, "a context window that is not a number states no window")
}

// The shapes LeapMux does not read stay unread: the compaction boundary record,
// the model anomaly warning, the model request, the queue and steer bookkeeping,
// the feedback record, the hook review, the auto-resolution and the session fork.
// Each carries no conversation, and the raw bubble would say nothing.
func TestHandleZCodeOutput_SessionUpdatedDropShapesPersistNothing(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]string{
		"a compact boundary":       `{"boundaryId":"b1","trigger":"auto","phase":"pre_request","preCompactTokenCount":180000,"postCompactTokenCount":12000}`,
		"a model anomaly warning":  `{"type":"model_anomaly_warning","reason":"strange"}`,
		"a model request":          `{"operationId":"op-1","querySource":"main_turn","messages":[]}`,
		"queue bookkeeping":        `{"queueLength":2,"autoDrain":true}`,
		"steer bookkeeping":        `{"pendingInputIds":["p1"],"targetTurnId":"turn_1"}`,
		"feedback":                 `{"feedback":"meh"}`,
		"a network request":        `{"requestId":"q1","baseURL":"https://api.example","headers":{"a":"b"}}`,
		"hook review":              `{"reviewFlowId":"r1","bundleDigest":"abc"}`,
		"auto-resolution":          `{"autoResolved":true,"requestId":"q1"}`,
		"a session fork":           `{"parentSessionId":"sess-old"}`,
		"an empty payload":         `{}`,
		"a payload of mixed types": `{"content":5,"stopReason":true,"target":3}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, payload))

			assert.Equal(t, 0, sink.MessageCount())
			assert.Equal(t, 0, sink.NotificationCount())
		})
	}
}

// --- background tasks ---

func TestHandleZCodeOutput_BackgroundShellTaskReusesItsLaunchCard(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"task-1","toolCallId":"c1","toolName":"Bash","taskKind":"bash",
		  "command":"npm run dev\n# second line","status":"running"}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, "c1", tasks[0].RowKey,
		"the row is keyed by the tool call, which is the span the launch card already shows")
	assert.Equal(t, bgtask.KindShell, tasks[0].Kind)
	assert.Equal(t, "npm run dev", tasks[0].Title, "the command's first line labels the row")
	assert.True(t, tasks[0].TitleIsCommand, "a verbatim command renders as code, prose does not")
	assert.Equal(t, bgtask.StatusRunning, tasks[0].Status)
	assert.Empty(t, sink.ChildAgentIDs(), "a shell task mints no child transcript")
}

func TestHandleZCodeOutput_BackgroundSubagentTaskMintsAChildTranscript(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1}`)
	a.HandleOutput(zcodeEventLine(t, 0, contracts.ZCodeEventToolUpdated, `{"kind":"scheduled","toolCallId":"c1","toolName":"Agent","input":{"prompt":"review the diff"}}`))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"task-1","toolCallId":"c1","toolName":"Agent","taskKind":"subagent",
		  "childSessionId":"child-1","status":"running"}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindSubagent, tasks[0].Kind)
	assert.Equal(t, "Agent", tasks[0].Title)
	assert.False(t, tasks[0].TitleIsCommand)
	require.NotEmpty(t, tasks[0].ChildAgentID)

	child := sink.Child(tasks[0].ChildAgentID)
	messages := child.Messages()
	require.Len(t, messages, 1, "the spawn instruction opens the child transcript")
	var opening struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal(messages[0].Content, &opening))
	assert.Equal(t, "review the diff", opening.Content)
}

func TestHandleZCodeOutput_DynamicWorkflowUsesAWorkflowRow(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"dwfrun-1","toolCallId":"call-1","toolName":"CreateWorkflow","taskKind":"workflow",
		  "description":"Review pipeline","status":"running"}`))

	tasks := sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindWorkflow, tasks[0].Kind)
	assert.Equal(t, "call-1", tasks[0].RowKey, "the workflow reuses its CreateWorkflow card")
	assert.Equal(t, "Review pipeline", tasks[0].Title)
	assert.Equal(t, "Review pipeline", tasks[0].Description)
	assert.False(t, tasks[0].TitleIsCommand)
	assert.Empty(t, tasks[0].ChildAgentID, "the legacy stream exposes no workflow actor transcript")

	// The final update can omit the descriptive fields. It must close the same
	// workflow row and preserve the label from the opening update.
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"dwfrun-1","toolCallId":"call-1","taskKind":"workflow","status":"completed"}`))
	tasks = sink.BackgroundTasks()
	require.Len(t, tasks, 1)
	assert.Equal(t, bgtask.KindWorkflow, tasks[0].Kind)
	assert.Equal(t, bgtask.StatusSucceeded, tasks[0].Status)
	assert.Equal(t, "Review pipeline", tasks[0].Title)
	assert.Equal(t, "Review pipeline", tasks[0].Description)
}

func TestZCodeBackgroundStatus(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		want  bgtask.Status
		final bool
	}{
		"completed":   {bgtask.StatusSucceeded, true},
		"failed":      {bgtask.StatusFailed, true},
		"spawn_error": {bgtask.StatusFailed, true},
		"timed_out":   {bgtask.StatusFailed, true},
		"cancelled":   {bgtask.StatusStopped, true},
		"lost":        {bgtask.StatusFailed, true},
		"running":     {bgtask.StatusRunning, false},
		"":            {bgtask.StatusRunning, false},
		"queued":      {bgtask.StatusRunning, false},
	}
	for status, want := range cases {
		got, final := zcodeBackgroundStatus(status)
		assert.Equalf(t, want.want, got, "status %q", status)
		assert.Equalf(t, want.final, final, "status %q finality", status)
	}
}

// A blocked task reports WHY it is idle, but only while it is still running: an
// active form on a finished row would leave a stale explanation on screen.
func TestHandleZCodeOutput_BackgroundTaskBlockedReasonOnlyWhileRunning(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"t1","taskKind":"bash","command":"sleep 5","status":"running",
		  "blocked":true,"blockedReason":"waiting for the port"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"t2","taskKind":"bash","command":"sleep 5","status":"completed",
		  "blocked":true,"blockedReason":"waiting for the port"}`))

	byKey := map[string]bgtask.Item{}
	for _, task := range sink.BackgroundTasks() {
		byKey[task.RowKey] = task
	}
	assert.Equal(t, "waiting for the port", byKey["t1"].ActiveForm)
	assert.Equal(t, "", byKey["t2"].ActiveForm)
}

func TestHandleZCodeOutput_BackgroundTaskWithoutAnIDIsIgnored(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	// No taskId, so the shape reads as telemetry rather than as a task.
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, `{"taskKind":"bash","status":"running"}`))

	assert.Equal(t, 0, len(sink.BackgroundTasks()))
}

// --- permission.resolved ---

func TestHandleZCodeOutput_PermissionResolved_RecordsOnlyDecisionsLeapMuxDidNotMake(t *testing.T) {
	t.Parallel()

	t.Run("an automatic denial is worth reporting", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventPermissionResolved,
			`{"requestId":"r-1","toolName":"Bash","decision":"deny","reason":"plan mode forbids commands"}`))

		assert.Equal(t, 1, sink.NotificationCount())
	})

	t.Run("an automatic allow is not", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventPermissionResolved,
			`{"requestId":"r-1","toolName":"Read","decision":"allow"}`))

		assert.Equal(t, 0, sink.NotificationCount(),
			"an allow in build mode is the normal case; a row per call would bury the transcript")
	})

	t.Run("the echo of the user's own answer is not", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		zcodeRememberControlForTest(t, a, "r-1")

		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventPermissionResolved,
			`{"requestId":"r-1","toolName":"Bash","decision":"deny","reason":"the user refused"}`))

		assert.Equal(t, 0, sink.NotificationCount(), "the structured answer row already records it")

		// The id is consumed, so a SECOND resolution for it is an automatic one.
		a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventPermissionResolved,
			`{"requestId":"r-1","toolName":"Bash","decision":"deny"}`))
		assert.Equal(t, 1, sink.NotificationCount())
	})
}

func TestForgetZCodePermissionRequest(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))
	assert.False(t, a.forgetZCodeControlRequest(""), "an empty id was never remembered")
	assert.False(t, a.forgetZCodeControlRequest("unknown"))

	zcodeRememberControlForTest(t, a, "r-1")
	assert.True(t, a.forgetZCodeControlRequest("r-1"))
	assert.False(t, a.forgetZCodeControlRequest("r-1"), "the id is consumed")
}

// --- notifications and ignored events ---

func TestHandleZCodeOutput_SteeringAndCloseArePersistedAsNotifications(t *testing.T) {
	t.Parallel()

	for _, eventType := range []string{contracts.ZCodeEventTurnSteerQueued, contracts.ZCodeEventTurnSteerDrained, contracts.ZCodeEventSessionClosed} {
		t.Run(eventType, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

			a.HandleOutput(zcodeEventLine(t, 1, eventType, `{}`))

			require.Equal(t, 1, sink.NotificationCount())
			var env map[string]any
			require.NoError(t, json.Unmarshal(sink.LastNotification().Content, &env))
			assert.Equal(t, eventType, env["type"])
		})
	}
}

// Every event the provider deliberately ignores must produce NOTHING, and must not
// panic on an absent or malformed payload.
func TestHandleZCodeOutput_IgnoredEventTypesProduceNothing(t *testing.T) {
	t.Parallel()

	ignored := []string{
		contracts.ZCodeEventSessionCreated,
		contracts.ZCodeEventSessionResumed,
		contracts.ZCodeEventSessionTitleUpdated,
		contracts.ZCodeEventMessageUpserted,
		contracts.ZCodeEventMessageRemoved,
		contracts.ZCodeEventPartStarted,
		contracts.ZCodeEventPartDelta,
		contracts.ZCodeEventPartUpserted,
		contracts.ZCodeEventPartRemoved,
		contracts.ZCodeEventPermissionRequested,
		contracts.ZCodeEventUserInputRequested,
		contracts.ZCodeEventUserInputResolved,
		contracts.ZCodeEventCheckpointCreated,
		contracts.ZCodeEventRewindTriggered,
	}
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	for _, eventType := range ignored {
		a.HandleOutput(zcodeEventLine(t, 1, eventType, `{"anything":true}`))
		a.HandleOutput(zcodeEventLine(t, 1, eventType, ""))
	}

	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
	assert.Equal(t, 0, len(sink.BackgroundTasks()))
}

// An unknown event remains available in the current session's transcript.
func TestHandleZCodeOutput_AnUnknownEventOfTheCurrentSessionPersists(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, "a.type.a.later.build.invented", `{"x":1}`))

	assert.Equal(t, 1, sink.MessageCount())
	a.Mu.Lock()
	seq := a.lastSeq
	a.Mu.Unlock()
	assert.Equal(t, int64(1), seq, "an unknown event still advances the sequence, so a replay does not repeat it")
}

func TestZCodeUnknownFramesPersist(t *testing.T) {
	t.Parallel()
	cases := []agenttest.UnknownFrameCase{
		{
			Name:   "current session",
			Frame:  []byte(`{"method":"session/event","params":{"sessionId":"sess-1","seq":1,"type":"future.event","payload":{"x":1},"extra":true}}`),
			Stored: []byte(`{"sessionId":"sess-1","seq":1,"type":"future.event","payload":{"x":1},"extra":true}`),
		},
		{
			Name: "another session", OtherSession: true,
			Frame: []byte(`{"method":"session/event","params":{"sessionId":"other","seq":1,"type":"future.event","payload":{"x":1}}}`),
		},
	}
	agenttest.AssertUnknownFramePersists(t, cases, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		sink := &agenttest.Sink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
		a.HandleOutput(tc.Frame)
		return sink
	})
}

func TestHandleZCodeOutput_MalformedAndUnrelatedLinesAreSurvivable(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	for _, line := range []string{
		`{"method":"session/event"}`,
		`{"method":"session/event","params":{}}`,
		`{"method":"session/event","params":{"type":"tool.updated","payload":"not an object"}}`,
		`{"method":"process/resourceSample","params":{"rss":1}}`,
		`{"method":"v4/telemetry/event","params":{}}`,
		`{"id":99,"result":{}}`,
		`{"nonsense":true}`,
		`not json at all`,
	} {
		a.HandleOutput([]byte(line))
	}

	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
}

// The sequence must never move BACKWARDS: a replay that re-delivers an older event
// would otherwise make the next re-subscribe ask for events already persisted.
func TestDispatchZCodeEvent_SequenceOnlyAdvances(t *testing.T) {
	t.Parallel()

	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.ControlSink{}))

	// Earlier native history is already represented by this cursor.
	a.lastSeq = 9

	a.HandleOutput(zcodeEventLine(t, 10, contracts.ZCodeEventSessionTitleUpdated, `{}`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionTitleUpdated, `{}`))
	a.HandleOutput(zcodeEventLine(t, 0, contracts.ZCodeEventSessionTitleUpdated, `{}`))

	a.Mu.Lock()
	seq := a.lastSeq
	a.Mu.Unlock()
	assert.Equal(t, int64(10), seq)
}

func TestZCodeEventEnvelope_PersistBytesNormalizesBothArrivalPaths(t *testing.T) {
	t.Parallel()

	// A replayed event (from the subscribe reply) and a notification event must
	// persist as the SAME envelope, so the frontend has one shape to classify.
	native := []byte(`{"seq":4,"type":"turn.completed","payload":{"toolCallCount":1}}`)
	var replayed zcodeEventEnvelope
	require.NoError(t, json.Unmarshal(native, &replayed))
	notified, ok := parseZCodeEvent([]byte(`{"seq":4,"type":"turn.completed","payload":{"toolCallCount":1}}`))
	require.True(t, ok)

	assert.Equal(t, native, replayed.persistBytes())
	assert.Equal(t, native, notified.persistBytes())

	var env struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(replayed.persistBytes(), &env))
	assert.Equal(t, contracts.ZCodeEventTurnCompleted, env.Type)
	assert.JSONEq(t, `{"toolCallCount":1}`, string(env.Payload))
}

func TestZCodeEventEnvelope_WithPayloadDoesNotMutateTheOriginal(t *testing.T) {
	t.Parallel()

	original := zcodeEventEnvelope{Type: contracts.ZCodeEventToolUpdated, Payload: json.RawMessage(`{"a":1}`)}
	copied := original.withPayload(json.RawMessage(`{"b":2}`))

	assert.JSONEq(t, `{"a":1}`, string(original.Payload))
	assert.JSONEq(t, `{"b":2}`, string(copied.Payload))
	assert.Equal(t, original.Type, copied.Type)
}

func TestZCodeBackgroundTitle(t *testing.T) {
	t.Parallel()

	title, isCommand := zcodeBackgroundTitle(zcodeBackgroundTask{Command: "  ls -1\nrm -rf /  "})
	assert.Equal(t, "ls -1", title)
	assert.True(t, isCommand)

	title, isCommand = zcodeBackgroundTitle(zcodeBackgroundTask{ToolName: " Agent "})
	assert.Equal(t, "Agent", title)
	assert.False(t, isCommand, "prose must not render as code")

	title, isCommand = zcodeBackgroundTitle(zcodeBackgroundTask{Description: " Protocol probe ", ToolName: "CreateWorkflow"})
	assert.Equal(t, "Protocol probe", title)
	assert.False(t, isCommand)

	title, isCommand = zcodeBackgroundTitle(zcodeBackgroundTask{})
	assert.Equal(t, "", title)
	assert.False(t, isCommand)
}

// userInput.resolved is bookkeeping only: it re-arms the re-announcement guard and
// renders nothing. A payload it cannot read must not panic and must not persist a
// row of raw JSON.
func TestHandleZCodeOutput_UserInputResolvedRendersNothing(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventUserInputResolved, ""))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventUserInputResolved, `"not an object"`))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventUserInputResolved, `{}`))
	a.HandleOutput(zcodeEventLine(t, 4, contracts.ZCodeEventUserInputResolved, `{"requestId":"never-forwarded"}`))

	assert.Equal(t, 0, sink.MessageCount())
	assert.Empty(t, sink.PersistedNotifications())
	assert.Empty(t, sink.PublishedControls())
}

// --- event dispatch ---

// Two subscriptions can ask from the same sequence, and the app-server replays the gap
// in full to each. Without a watermark check every row in that gap is persisted twice:
// each tool card, each assistant bubble and each turn divider appears twice.
func TestDispatchZCodeEvent_ADuplicateSequenceIsDropped(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	// Earlier native history is already represented by this cursor.
	a.lastSeq = 6

	line := zcodeEventLine(t, 7, contracts.ZCodeEventSessionUpdated, `{"content":"the answer","stopReason":"stop"}`)
	a.HandleOutput(line)
	a.HandleOutput(line)
	// An event BELOW the watermark is a replay too.
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated, `{"content":"older","stopReason":"stop"}`))

	assert.Equal(t, 1, sink.MessageCount(), "a replayed event must not persist a second row")
	a.Mu.Lock()
	seq := a.lastSeq
	a.Mu.Unlock()
	assert.Equal(t, int64(7), seq, "an older replay must not lower the watermark")
}

// An event with no sequence at all still dispatches: the watermark only suppresses a
// replay of something already seen.
func TestDispatchZCodeEvent_AnUnsequencedEventStillDispatches(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventSessionUpdated, `{"content":"one","stopReason":"stop"}`))
	a.HandleOutput(zcodeEventLine(t, 0, contracts.ZCodeEventSessionUpdated, `{"content":"two","stopReason":"stop"}`))

	assert.Equal(t, 2, sink.MessageCount())
}

// The BATCH payload is addressed to a LIST, so it carries no `toolCallId` and every
// frontend extractor refuses it: the recovered row closed the span and rendered an
// empty bubble. A per-call result is synthesized instead.
func TestHandleZCodeOutput_ToolBatch_PersistsAPerCallResultNotTheBatchEnvelope(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"lost","toolName":"Bash","input":{"command":"ls"}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"batch","toolCallIds":["lost"],"successCount":1,"errorCount":0}`))

	messages := sink.Messages()
	require.Len(t, messages, 2)
	closing := messages[1]
	assert.True(t, closing.Closing)
	assert.Equal(t, zcodeTestSpanID(t, sink, "lost"), closing.SpanID)

	// The row is the call's OWN last frame. An earlier build wrote a `result` event
	// ZCode never sent, holding a result object and an English sentence LeapMux
	// invented. What LeapMux calculated now rides in its own metadata column.
	assert.JSONEq(t,
		`{"kind":"scheduled","toolCallId":"lost","toolName":"Bash","input":{"command":"ls"}}`,
		zcodeEventPayload(t, closing.Content))
	assert.Equal(t, contracts.ZCodeToolNameBash, closing.SpanType)
	var metadata map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(closing.Metadata, &metadata))
	assert.JSONEq(t, `{"source":"batch_summary","outcome":"succeeded"}`, string(metadata["tool_outcome"]))
	var invocation contracts.ZCodeInvocationMetadata
	require.NoError(t, json.Unmarshal(metadata[contracts.ZCodeWorkerMetadataInvocation], &invocation))
	assert.Equal(t, closing.SpanID, invocation.SpanID)
	assert.Equal(t, "lost", invocation.CallID)
}

// The batch states aggregate counts only, so it cannot say WHICH call failed. Reporting
// the outcome as unknown-but-not-success is honest; claiming success is not.
func TestHandleZCodeOutput_ToolBatch_AnErrorInTheBatchIsNotReportedAsSuccess(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"lost","toolName":"Bash","input":{"command":"ls"}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"batch","toolCallIds":["lost"],"successCount":0,"errorCount":1}`))

	messages := sink.Messages()
	require.Len(t, messages, 2)
	var metadata map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(messages[1].Metadata, &metadata))
	assert.JSONEq(t, `{"source":"batch_summary","outcome":"unknown"}`, string(metadata["tool_outcome"]))
	var invocation contracts.ZCodeInvocationMetadata
	require.NoError(t, json.Unmarshal(metadata[contracts.ZCodeWorkerMetadataInvocation], &invocation))
	assert.Equal(t, messages[1].SpanID, invocation.SpanID)
	assert.Equal(t, "lost", invocation.CallID)
}

// --- stream recovery ---

// A stream recovery reports a retry of the MODEL PROVIDER's SSE stream, not a lapse in
// LeapMux's event subscription -- so it takes no action at all. It used to fire a
// re-subscribe, which would spend an RPC on every model retry to replay nothing, and
// whose three trigger literals the shipped app-server never sends anyway.
func TestHandleZCodeOutput_StreamRecoveryTakesNoAction(t *testing.T) {
	t.Parallel()

	for name, payload := range map[string]string{
		"an anchor":                       `{"kind":"tool_result","anchorId":"a-1"}`,
		"a retry with no kind":            `{"attemptId":"x","retryNumber":1,"maxRetries":3,"streamMode":"sse"}`,
		"discarded output for no message": `{"discardedTextBytes":420,"streamMode":"sse"}`,
		"one of the old triggers":         `{"kind":"retry_started"}`,
		"an empty payload":                `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), &zcodeRecordedStdin{})
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
				`{"kind":"text_delta","assistantMessageId":"m1","delta":"answer"}`))
			a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventStreamRecoveryUpdated, payload))

			assert.Empty(t, a.StdinForTest().(*zcodeRecordedStdin).Frames(),
				"no RPC: a re-subscribe would replay nothing, because the subscription never lapsed")
			assert.Equal(t, 0, sink.MessageCount(), "the retry's own outcome arrives on turn.failed or turn.completed")
			assert.Equal(t, 0, sink.NotificationCount())
			assert.Equal(t, len("answer"), a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("m1")),
				"a recovery that discarded nothing keeps the stream")
		})
	}
}

// A discarded tail is text the app-server threw away before its retry. Keeping it
// buffered lets a later failure persist the discarded text as if it were the
// reply, so the discard drops both buffered scopes of that message.
func TestHandleZCodeOutput_StreamRecoveryTailDiscardedEmptiesTheBufferScopes(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), &zcodeRecordedStdin{})
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
		`{"kind":"text_delta","assistantMessageId":"m1","delta":"answer"}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventModelStreaming,
		`{"kind":"reasoning_delta","assistantMessageId":"m1","delta":"think"}`))

	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventStreamRecoveryUpdated,
		`{"attemptId":"a1","anchorId":"x","assistantMessageId":"m1","discardedReasoningBytes":10,"discardedTextBytes":20,"discardedToolCallIds":[]}`))

	assert.Equal(t, 0, a.generationBuffer.RetainedTextLenForTest(zcodeReasoningScope("m1")))
	assert.Equal(t, 0, a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("m1")))
	assert.Contains(t, sink.ProgressUpdates(), agent.ResetModelScopeProgress(zcodeReasoningScope("m1")))
	assert.Contains(t, sink.ProgressUpdates(), agent.ResetModelScopeProgress(zcodeTextScope("m1")))
	assert.Empty(t, a.StdinForTest().(*zcodeRecordedStdin).Frames(), "the discard is consumed, never re-subscribed")
	assert.Equal(t, 0, sink.MessageCount())
	assert.Equal(t, 0, sink.NotificationCount())
}

// A `raw` frame carries an opaque payload rather than the fields a row reads. It
// must not become the call's last frame: a turn that ends while the call runs
// stores that frame as the row, and the reader would get an unrecognized card
// where the call's real state belongs.
func TestHandleZCodeOutput_RawToolFrameIsNotRetained(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)

	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"c1","toolName":"Bash","input":{"command":"ls"}}`))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventToolUpdated,
		`{"kind":"raw","toolCallId":"c1","payload":{"anything":true}}`))

	a.Mu.Lock()
	frame := string(zcodeTestInvocationLocked(a, "c1").lastFrame)
	a.Mu.Unlock()
	assert.NotContains(t, frame, `"raw"`)
	assert.Contains(t, frame, `"scheduled"`, "the last frame a reader can draw stays")
}

// --- turn ownership ---

// A goal or compact background turn starts and ends while the user's turn runs.
// Its completion must write no user divider and must leave the user turn active.
func TestHandleZCodeOutput_TurnOwnership_ABackgroundTurnEndsMidUserTurn(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi","foregroundExecutionId":"exec-u"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "bg-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"goal_state_change","foregroundExecutionId":"exec-u"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "bg-1", contracts.ZCodeEventTurnCompleted,
		`{"resultType":"success"}`))

	assert.Equal(t, 0, sink.MessageCount(), "a background turn end writes no user divider")
	assert.Equal(t, 1, sink.NotificationCount(), "the background outcome is recorded as a notification")
	assert.True(t, a.PublishTurnActive().Active,
		"the background turn ended mid-user-turn, so the user turn must remain active")
}

// Two overlapping background turns keep independent output, tool ownership and
// turn-end handling: one turn's end flushes only that turn's scopes and tools.
func TestHandleZCodeOutput_TurnOwnership_TwoBackgroundTurnsKeepSeparateState(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "bg-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "bg-2", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"subagent"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "bg-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-1","kind":"text_delta","delta":"one"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "bg-1", contracts.ZCodeEventToolUpdated,
		`{"kind":"scheduled","toolCallId":"t-1","toolName":"Bash","input":{"command":"ls"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "bg-2", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-2","kind":"text_delta","delta":"two"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 6, "bg-2", contracts.ZCodeEventTurnCompleted,
		`{"resultType":"success"}`))

	texts, closings := zcodePersistedTextsAndClosings(t, sink)
	assert.Equal(t, []string{"two"}, texts, "the second turn's end flushes only the second turn's text")
	assert.Empty(t, closings, "the first turn's tool call is not the second turn's to close")
	assert.Equal(t, 1, sink.NotificationCount())

	a.HandleOutput(zcodeTurnEventLine(t, 7, "bg-1", contracts.ZCodeEventTurnCompleted,
		`{"resultType":"cancelled"}`))

	texts, closings = zcodePersistedTextsAndClosings(t, sink)
	assert.Equal(t, []string{"two", "one"}, texts, "the first turn's text flushes once, at its own end")
	assert.Equal(t, []string{zcodeTestSpanID(t, sink, "t-1")}, closings, "the first turn's tool call closes at its own end")
	assert.Equal(t, 2, sink.NotificationCount())
}

// zcodePersistedTextsAndClosings returns the assembled texts and the closing span
// ids one sink persisted so far, in order.
func zcodePersistedTextsAndClosings(t *testing.T, sink *agenttest.ControlSink) (texts, closings []string) {
	t.Helper()
	for _, row := range sink.Messages() {
		if _, text, _, ok := agenttest.DecodeAssembledMessage(row.Content); ok {
			texts = append(texts, text)
		}
		if row.Closing {
			closings = append(closings, row.SpanID)
		}
	}
	return texts, closings
}

// A turn-end event that identifies no known turn has no side effects: no divider, no
// notification, no usage, and no flush of another turn's stream.
func TestHandleZCodeOutput_TurnOwnership_ATurnEndForAnUnknownTurnHasNoSideEffects(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "u-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-1","kind":"text_delta","delta":"answer"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "mystery", contracts.ZCodeEventTurnCompleted,
		`{"response":"done","resultType":"success","usage":{"inputTokens":5,"totalTokens":5}}`))

	assert.Equal(t, 0, sink.MessageCount(), "a turn-end event without an owner writes no divider and no text")
	assert.Equal(t, 0, sink.NotificationCount())
	_, usage := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	assert.False(t, usage, "a turn-end event without an owner records no usage")
	assert.True(t, a.PublishTurnActive().Active, "the user turn keeps running")
	assert.Equal(t, len("answer"), a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("m-1")),
		"the user turn's text stays buffered")
}

// The user's turn-end event while a background turn remains active closes only the user
// turn: the divider lands, and the background turn keeps the agent busy.
func TestHandleZCodeOutput_TurnOwnership_TheUserTurnEndLeavesABackgroundTurnActive(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "bg-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "u-1", contracts.ZCodeEventTurnCompleted,
		`{"response":"done","toolCallCount":1,"resultType":"success"}`))

	require.Equal(t, 1, sink.MessageCount(), "the user turn writes its divider")
	assert.False(t, sink.Messages()[0].TurnEnd, "a divider cannot settle concurrent background activity")
	assert.Equal(t, 1, agenttest.MessageToolUseCount(t, sink.Messages()[0]))
	assert.True(t, a.PublishTurnActive().Active, "the background turn is still running")
	assert.Equal(t, 0, sink.NotificationCount(), "the background outcome is not written yet")
}

// A background model response must not discard the foreground turn's buffered
// text or flush its reasoning: the flush and discard belong to the owner only.
func TestHandleZCodeOutput_TurnOwnership_ABackgroundModelResponseKeepsTheForegroundStream(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "u-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-fg","kind":"text_delta","delta":"answer"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "u-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-fg","kind":"reasoning_delta","delta":"think"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "bg-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "bg-1", contracts.ZCodeEventSessionUpdated,
		`{"content":"bg answer","stopReason":"end_turn"}`))

	assert.Equal(t, len("answer"), a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("m-fg")),
		"the background response must not discard the foreground text")
	assert.Equal(t, len("think"), a.generationBuffer.RetainedTextLenForTest(zcodeReasoningScope("m-fg")),
		"the background response must not flush the foreground reasoning")
}

// A tool-input start flushes the reasoning of its own owner only: the other
// turn's reasoning stays buffered for its own response.
func TestHandleZCodeOutput_TurnOwnership_ToolInputStartFlushesOnlyItsOwnersReasoning(t *testing.T) {
	t.Parallel()

	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

	a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":1,"input":"hi"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "u-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-u","kind":"reasoning_delta","delta":"u-think"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "bg-1", contracts.ZCodeEventTurnStarted,
		`{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "bg-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-b","kind":"reasoning_delta","delta":"b-think"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 5, "bg-1", contracts.ZCodeEventModelStreaming,
		`{"assistantMessageId":"m-b","kind":"tool_input_start","toolCallId":"t-1","toolName":"Bash"}`))

	require.Len(t, sink.Messages(), 1)
	assert.Contains(t, string(sink.Messages()[0].Content), `"text":"b-think"`,
		"the owner's own reasoning flushes")
	assert.Equal(t, len("u-think"), a.generationBuffer.RetainedTextLenForTest(zcodeReasoningScope("m-u")),
		"the foreground reasoning belongs to another owner and stays buffered")
}

// ID-less events follow the existing behavior when one owner is unsettled, and
// turn-end and streaming events are ignored as ambiguous when owners overlap.
func TestHandleZCodeOutput_TurnOwnership_IDlessEventsResolveTheSoleUnsettledOwner(t *testing.T) {
	t.Parallel()

	t.Run("one owner keeps the existing behavior", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

		zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
			`{"assistantMessageId":"m-1","kind":"text_delta","delta":"answer"}`))
		a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnCompleted,
			`{"response":"done","resultType":"success"}`))

		require.Equal(t, 2, sink.MessageCount(), "the buffered text and the divider both land")
		assert.True(t, sink.Messages()[1].TurnEnd)
		assert.False(t, a.PublishTurnActive().Active)
	})

	t.Run("overlapping owners are ambiguous", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.ControlSink{}
		a := newZCodeTestAgent(t, agent.NewProviderServices(sink))

		zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
		zcodeStartTestTurn(t, a, `{"turnNumber":2,"inputSource":"background_task"}`)
		a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventModelStreaming,
			`{"assistantMessageId":"m-1","kind":"text_delta","delta":"answer"}`))
		a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventTurnCompleted,
			`{"response":"done","resultType":"success"}`))

		assert.Equal(t, 0, sink.MessageCount(), "an ambiguous streaming or turn-end event writes nothing")
		assert.Equal(t, 0, sink.NotificationCount())
		assert.True(t, a.PublishTurnActive().Active, "an ambiguous turn-end event settles no owner")
		assert.Equal(t, 0, a.generationBuffer.RetainedTextLenForTest(zcodeTextScope("m-1")),
			"an ambiguous streaming event records no content")
	})
}

// Session replacement and teardown clear every turn owner, so a turn-end event for a
// turn of the replaced session settles nothing and writes nothing.
func TestHandleZCodeOutput_TurnOwnership_SessionReplacementAndTeardownClearTheOwners(t *testing.T) {
	t.Parallel()

	for name, close := range map[string]func(t *testing.T, a *Agent, stdin *zcodeRecordedStdin){
		"session replacement": func(t *testing.T, a *Agent, stdin *zcodeRecordedStdin) {
			go func() {
				create := waitZCodeRequest(t, stdin, MethodSessionCreate)
				a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, create), json.RawMessage(
					`{"session":{"sessionId":"sess-fresh"},"runtime":{"eventSeq":0},`+
						`"settings":{"mode":{"current":"build"}}}`)))
				sub := waitZCodeRequest(t, stdin, MethodSessionSubscribe)
				a.HandleOutput(zcodeReplyLine(t, zcodeSentRequestID(t, sub), json.RawMessage(`{"sessionId":"sess-fresh","eventSeq":0,"events":[]}`)))
			}()
			_, err := a.ClearContext()
			require.NoError(t, err)
		},
		"teardown": func(t *testing.T, a *Agent, stdin *zcodeRecordedStdin) {
			answerZCodeRequest(t, a, stdin, MethodSessionStop, `{}`)
			a.SimulateExitForTest()
			a.Stop()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stdin := &zcodeRecordedStdin{}
			sink := &agenttest.ControlSink{}
			a := newZCodeTestAgentWithStdin(t, agent.NewProviderServices(sink), stdin)

			a.HandleOutput(zcodeTurnEventLine(t, 1, "u-1", contracts.ZCodeEventTurnStarted,
				`{"turnNumber":1,"input":"hi"}`))
			a.HandleOutput(zcodeTurnEventLine(t, 2, "bg-1", contracts.ZCodeEventTurnStarted,
				`{"turnNumber":2,"inputSource":"background_task"}`))
			close(t, a, stdin)

			a.HandleOutput(zcodeTurnEventLine(t, 3, "u-1", contracts.ZCodeEventTurnCompleted,
				`{"response":"done","resultType":"success"}`))
			a.HandleOutput(zcodeEventLine(t, 4, contracts.ZCodeEventTurnCompleted,
				`{"response":"done","resultType":"success"}`))

			assert.Equal(t, 0, sink.MessageCount(), "a cleared owner settles nothing and writes no divider")
			assert.Equal(t, 0, sink.NotificationCount())
			assert.False(t, a.PublishTurnActive().Active, "the replacement or teardown left no owner")
		})
	}
}

func TestZCodeToolInvocations_ReleaseFinishedBackgroundOwners(t *testing.T) {
	t.Parallel()
	a := newZCodeTestAgent(t, agent.NewProviderServices(&agenttest.Sink{}))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "background", contracts.ZCodeEventToolUpdated, `{"kind":"scheduled","toolCallId":"call","toolName":"Bash","input":{"command":"pwd"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "background", contracts.ZCodeEventToolUpdated, `{"kind":"result","toolCallId":"call","result":{"content":"done"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "background", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Empty(t, a.turns)
	assert.Empty(t, a.toolInvocations, "finished background calls must release their owners and retained content")
}

func TestZCodeTurnProgress_CapturedWritesPreserveLaterUnrelatedScopes(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "owner", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "owner", contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","assistantMessageId":"old","delta":"old output"}`))
	a.Mu.Lock()
	owner := a.turns["owner"]
	a.Mu.Unlock()
	captured := agent.CaptureTranscript(a.zcodeProgressSinkForTurn(owner), agent.MessageContent{Original: []byte(`{"type":"session.updated","payload":{"content":"old output"}}`)}, agent.SpanInfo{})
	a.HandleOutput(zcodeTurnEventLine(t, 3, "other", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "other", contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","assistantMessageId":"new","delta":"new output survives"}`))
	require.NoError(t, captured.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
	var expectedCounter, actualCounter agent.ProgressCounter
	expected, _ := expectedCounter.Apply(agent.ModelTextProgress(zcodeTextScope("new"), "new output survives"))
	var actual agent.ProgressSnapshot
	for _, update := range sink.ProgressUpdates() {
		actual, _ = actualCounter.Apply(update)
	}
	assert.Equal(t, expected.ThinkingTokens, actual.ThinkingTokens)
}

func TestZCodeBackgroundTurn_CancellationKeepsInterruptedOutcomes(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "background", contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","assistantMessageId":"message","delta":"partial"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "background", contracts.ZCodeEventToolUpdated, `{"kind":"scheduled","toolCallId":"call","toolName":"Bash","input":{"command":"pwd"}}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "background", contracts.ZCodeEventTurnCompleted, `{"resultType":"cancelled"}`))
	rows := sink.Messages()
	require.Len(t, rows, 3)
	var assembled map[string]any
	require.NoError(t, json.Unmarshal(rows[1].Content, &assembled))
	assert.Equal(t, string(agent.MessageCompletionInterrupted), assembled[contracts.AssembledMessageFieldCompletion])
	assert.Equal(t, agent.MessageCompletionInterrupted, rows[2].Completion)
	assert.True(t, rows[2].Closing)
	assert.Len(t, sink.PersistedNotifications(), 1)
}

func TestZCodeModelStreaming_MissingMessageIDsCannotCombineConcurrentOwners(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "foreground", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "foreground", contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","delta":"foreground"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "background", contracts.ZCodeEventModelStreaming, `{"kind":"reasoning_delta","delta":"background"}`))
	assert.Empty(t, a.generationBuffer.ScopeIDs(), "legacy live deltas without their native message identity are incomplete")
	assert.Empty(t, sink.ProgressUpdates())
}

// zcodeNativeTurnEndRows identifies dividers independently of service activity effects.
func zcodeNativeTurnEndRows(t *testing.T, messages []agenttest.Message) []agenttest.Message {
	t.Helper()
	var rows []agenttest.Message
	for _, message := range messages {
		var envelope struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal(message.Content, &envelope))
		if envelope.Type == contracts.ZCodeEventTurnCompleted || envelope.Type == contracts.ZCodeEventTurnFailed {
			rows = append(rows, message)
		}
	}
	return rows
}

func TestZCodeGoalTurns_KeepControlOnlyForegroundAndContinuationBackground(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "goal-control", contracts.ZCodeEventTurnStarted, `{"executionKind":"controlOnly"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "goal-control", contracts.ZCodeEventTurnCompleted, `{"response":"","tokenCount":0,"toolCallCount":0,"duration":0,"resultType":"success"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "goal-continuation", contracts.ZCodeEventTurnStarted, `{"inputSource":"goal-continuation"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 4, "goal-continuation", contracts.ZCodeEventTurnCompleted, `{"resultType":"success"}`))
	dividers := zcodeNativeTurnEndRows(t, sink.Messages())
	require.Len(t, dividers, 1)
	assert.True(t, dividers[0].TurnEnd)
	var original zcodeEventEnvelope
	require.NoError(t, json.Unmarshal(dividers[0].Content, &original))
	assert.Equal(t, "goal-control", original.TurnID)
	notifications := sink.PersistedNotifications()
	require.Len(t, notifications, 1)
	var background struct {
		Type    string                           `json:"type"`
		Payload contracts.ZCodeBackgroundTurnEnd `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(notifications[0].Content, &background))
	assert.Equal(t, contracts.ZCodeRecordBackgroundTurnEnd, background.Type)
	require.NoError(t, json.Unmarshal([]byte(background.Payload.Original), &original))
	assert.Equal(t, "goal-continuation", original.TurnID)
}

func TestZCodeBackgroundStatusExpandedVocabulary(t *testing.T) {
	t.Parallel()
	cases := map[string]bgtask.Status{
		"completed":   bgtask.StatusSucceeded,
		"complete":    bgtask.StatusSucceeded,
		"success":     bgtask.StatusSucceeded,
		"succeeded":   bgtask.StatusSucceeded,
		"done":        bgtask.StatusSucceeded,
		"failed":      bgtask.StatusFailed,
		"failure":     bgtask.StatusFailed,
		"error":       bgtask.StatusFailed,
		"spawn_error": bgtask.StatusFailed,
		"timeout":     bgtask.StatusFailed,
		"timed_out":   bgtask.StatusFailed,
		"lost":        bgtask.StatusFailed,
		"cancelled":   bgtask.StatusStopped,
		"canceled":    bgtask.StatusStopped,
		"killed":      bgtask.StatusStopped,
		"stopped":     bgtask.StatusStopped,
		"terminated":  bgtask.StatusStopped,
		"aborted":     bgtask.StatusStopped,
		"interrupted": bgtask.StatusStopped,
	}
	for word, want := range cases {
		got, final := zcodeBackgroundStatus(word)
		assert.True(t, final, "zcodeBackgroundStatus(%q) must be final", word)
		assert.Equal(t, want, got, "zcodeBackgroundStatus(%q)", word)

		tr, ok := decodeZCodeSubagentLifecycleTransition(zcodeEventEnvelope{
			Payload: json.RawMessage(fmt.Sprintf(`{"parentToolCallId":"spawn-1","status":%q}`, word)),
		})
		require.True(t, ok, "decodeZCodeSubagentLifecycleTransition(%q)", word)
		assert.True(t, tr.final, "lifecycle status %q must be final", word)
		assert.Equal(t, want, tr.status, "lifecycle status %q", word)
	}
}

func TestZCodeBackgroundTaskEmptyToolCallIDResolvesExistingChild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		payload string
	}{
		{
			name:    "by childSessionId",
			payload: `{"taskId":"other-task","taskKind":"subagent","childSessionId":"sess_subagent_agent_1","status":"completed"}`,
		},
		{
			name:    "by taskId",
			payload: `{"taskId":"agent_1","taskKind":"subagent","status":"killed"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			calls := &zcodeChildLifecycleCalls{ProviderServices: agent.NewProviderServices(sink)}
			a := newZCodeTestAgentWithStdin(t, calls, &zcodeRecordedStdin{})
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, zcodeSpawnScheduled))
			a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("running")))

			a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated, tc.payload))

			row, ok := sink.BackgroundTask("sess_subagent_agent_1")
			require.True(t, ok)
			assert.True(t, row.Status.IsFinished(), "existing child row must close even when ToolCallID is empty")
			assert.Contains(t, calls.snapshot(), "cleanup", "existing child must be cleaned up")
		})
	}
}

type zcodeFailingChildSink struct {
	agent.ProviderServices
	failEnsure bool
	failRename bool
	cleanups   []string
}

func (s *zcodeFailingChildSink) EnsureChildAgent(spec agent.ChildAgentSpec) (string, error) {
	if s.failEnsure {
		return "", errors.New("ensure child failed")
	}
	return s.ProviderServices.EnsureChildAgent(spec)
}

func (s *zcodeFailingChildSink) RenameBackgroundTask(oldKey, newKey string) error {
	if s.failRename {
		return errors.New("rename failed")
	}
	return s.ProviderServices.RenameBackgroundTask(oldKey, newKey)
}

func (s *zcodeFailingChildSink) CleanupChildAgent(childID string) {
	s.cleanups = append(s.cleanups, childID)
	s.ProviderServices.CleanupChildAgent(childID)
}

func TestZCodeBackgroundTaskFinalCleansUpWhenEnsureTranscriptFails(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"ensure error", "rename error"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.ControlSink{}
			failing := &zcodeFailingChildSink{ProviderServices: agent.NewProviderServices(sink)}
			a := newZCodeTestAgent(t, failing)
			zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
			a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, zcodeSpawnScheduled))
			spanID := zcodeTestSpanID(t, &sink.Sink, "spawn-1")
			require.Len(t, sink.ChildAgentIDs(), 1)
			childID := sink.ChildAgentIDs()[0]

			if mode == "ensure error" {
				failing.failEnsure = true
			} else {
				failing.failRename = true
			}
			a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("failed")))

			assert.Equal(t, []string{childID}, failing.cleanups, "child cleanup must still run when ensureZCodeSubagentTranscript returns false")
			assert.True(t, a.children.hasEnded(spanID))
			for _, row := range sink.BackgroundTasks() {
				assert.True(t, row.Status.IsFinished(), "row %q must not stay running after final event", row.RowKey)
			}
		})
	}
}

func TestZCodeBackgroundTaskLateNonFinalForEndedRunCreatesNoOrphan(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, zcodeSpawnScheduled))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("running")))
	a.HandleOutput(zcodeEventLine(t, 3, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("completed")))

	spanID := zcodeTestSpanID(t, &sink.Sink, "spawn-1")
	require.Len(t, sink.BackgroundTasks(), 1)
	row, ok := sink.BackgroundTask("sess_subagent_agent_1")
	require.True(t, ok)
	require.Equal(t, bgtask.StatusSucceeded, row.Status)

	// Late non-final update without childSessionId must not create an orphan running row under spanID.
	a.HandleOutput(zcodeEventLine(t, 4, contracts.ZCodeEventSessionUpdated,
		`{"taskId":"agent_1","toolCallId":"spawn-1","toolName":"Agent","taskKind":"subagent","status":"running"}`))
	rows := sink.BackgroundTasks()
	require.Len(t, rows, 1, "late non-final update must not create an orphan running row")
	assert.Equal(t, "sess_subagent_agent_1", rows[0].RowKey)
	assert.Equal(t, bgtask.StatusSucceeded, rows[0].Status)

	// Late non-final update with childSessionId must not repopulate a.children.
	a.HandleOutput(zcodeEventLine(t, 5, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("running")))
	_, reopened := a.children.task(spanID)
	assert.False(t, reopened, "late non-final update must not repopulate ended spawn state")
}

func TestZCodeBackgroundTaskNonFinalUpsertsRowWhenEnsureTranscriptFails(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	failing := &zcodeFailingChildSink{
		ProviderServices: agent.NewProviderServices(sink),
		failEnsure:       true,
	}
	a := newZCodeTestAgent(t, failing)
	zcodeStartTestTurn(t, a, `{"turnNumber":1,"input":"hi"}`)
	a.HandleOutput(zcodeEventLine(t, 1, contracts.ZCodeEventToolUpdated, zcodeSpawnScheduled))
	a.HandleOutput(zcodeEventLine(t, 2, contracts.ZCodeEventSessionUpdated, zcodeBackgroundSubagentTask("running")))

	row, ok := sink.BackgroundTask("sess_subagent_agent_1")
	require.True(t, ok, "non-final subagent task must still upsert its running row when EnsureChildAgent fails")
	assert.Equal(t, bgtask.KindSubagent, row.Kind)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Empty(t, row.ChildAgentID)
}

func TestBackgroundTurnWithAFailedResultRecordsError(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "background", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "background", contracts.ZCodeEventModelStreaming, `{"kind":"text_delta","assistantMessageId":"message","delta":"partial"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "background", contracts.ZCodeEventTurnCompleted, `{"resultType":"error_max_turns"}`))

	rows := sink.Messages()
	require.Len(t, rows, 1)
	var assembled map[string]any
	require.NoError(t, json.Unmarshal(rows[0].Content, &assembled))
	assert.Equal(t, string(agent.MessageCompletionComplete), assembled[contracts.AssembledMessageFieldCompletion])

	notifications := sink.PersistedNotifications()
	require.Len(t, notifications, 1)
	var background struct {
		Type    string                           `json:"type"`
		Payload contracts.ZCodeBackgroundTurnEnd `json:"payload"`
	}
	require.NoError(t, json.Unmarshal(notifications[0].Content, &background))
	assert.Equal(t, contracts.ZCodeRecordBackgroundTurnEnd, background.Type)
	assert.Equal(t, int(leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR), background.Payload.Completion)
}

func TestForegroundTurnEndWhileBackgroundRunsStoresTurnEndLandmark(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	a.HandleOutput(zcodeTurnEventLine(t, 1, "fg", contracts.ZCodeEventTurnStarted, `{"turnNumber":1}`))
	a.HandleOutput(zcodeTurnEventLine(t, 2, "bg", contracts.ZCodeEventTurnStarted, `{"turnNumber":2,"inputSource":"background_task"}`))
	a.HandleOutput(zcodeTurnEventLine(t, 3, "fg", contracts.ZCodeEventTurnCompleted, `{"resultType":"error_max_turns"}`))

	dividers := zcodeNativeTurnEndRows(t, sink.Messages())
	require.Len(t, dividers, 1)
	assert.False(t, dividers[0].TurnEnd, "must persist through PersistTurnEndUnpublished without a turn-end event while background turn runs")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, dividers[0].LandmarkKind)
	assert.Equal(t, agent.MessageCompletionError, dividers[0].Completion)
}
