package grok

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// queueChanged is Grok's report of the prompt that runs in one session.
func queueChanged(t *testing.T, sessionID, running string) []byte {
	t.Helper()
	params := map[string]any{"sessionId": sessionID, "entries": []any{}}
	if running != "" {
		params["runningPromptId"] = running
	}
	return frame(t, map[string]any{"method": grokQueueChangedMethod, "params": params})
}

// turnCompleted is the end of one turn of the main session.
func turnCompleted(t *testing.T, promptID string) []byte {
	t.Helper()
	return notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "turn_completed", "prompt_id": promptID, "stop_reason": "end_turn",
	})
}

// turnEnds counts the turn-end rows of one transcript.
func turnEnds(messages []agenttest.Message) []agenttest.Message {
	var out []agenttest.Message
	for _, message := range messages {
		if message.TurnEnd {
			out = append(out, message)
		}
	}
	return out
}

func TestGrokAgentStartedTurnOpensAndEnds(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	// A finished background child wakes the parent with no prompt of LeapMux's.
	a.HandleOutput(queueChanged(t, grokTestSession, "subagent-completed-bg-1"))
	assert.True(t, a.PromptActive(), "the agent's own turn refuses a second prompt")
	assert.True(t, a.AgentTurnActive())

	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "The helper finished."},
	}))
	end := turnCompleted(t, "subagent-completed-bg-1")
	a.HandleOutput(end)

	assert.False(t, a.PromptActive(), "turn_completed is the only end of such a turn")
	ends := turnEnds(sink.Messages())
	require.Len(t, ends, 1)
	assert.JSONEq(t, string(end), string(ends[0].Content), "Grok's own frame is the turn-end row")
}

func TestGrokAgentTurnCancelledFrameClosesOpenTools(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	a.HandleOutput(queueChanged(t, grokTestSession, "subagent-completed-bg-1"))
	a.HandleToolCallForTest(json.RawMessage(`{"toolCallId":"call-grok-bg","kind":"execute","title":"Sleep"}`))
	require.True(t, a.HasOpenRootTool("call-grok-bg"))

	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "turn_completed", "prompt_id": "subagent-completed-bg-1", "stop_reason": "cancelled",
	}))

	assert.False(t, a.HasOpenRootTool("call-grok-bg"), "cancelled native agent turn must close open tools")
	var closing []agent.MessageCompletion
	for _, msg := range sink.Messages() {
		if msg.SpanID == "call-grok-bg" && msg.Closing {
			closing = append(closing, msg.Completion)
		}
	}
	assert.Equal(t, []agent.MessageCompletion{agent.MessageCompletionInterrupted}, closing)
}

// ownPromptID registers a prompt of LeapMux's, as sending one does, and returns
// the id that it states.
func ownPromptID(t *testing.T, a *Agent) string {
	t.Helper()
	params := map[string]any{"sessionId": grokTestSession}
	a.adjustPromptParams(params)
	meta, ok := params["_meta"].(map[string]any)
	require.True(t, ok)
	id, ok := meta[grokPromptIDKey].(string)
	require.True(t, ok)
	return id
}

func TestGrokQueueChangeOfALeapMuxPromptOpensNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	id := ownPromptID(t, a)
	a.SetPromptActiveForTest(true)

	a.HandleOutput(queueChanged(t, grokTestSession, id))
	assert.False(t, a.AgentTurnActive(), "the running prompt is LeapMux's own")

	// Its turn_completed precedes the prompt response, which ends the turn.
	a.HandleOutput(turnCompleted(t, id))
	assert.True(t, a.PromptActive(), "the prompt response, not turn_completed, ends a LeapMux turn")
	assert.Empty(t, turnEnds(sink.Messages()))
}

func TestGrokAgentTurnAfterALeapMuxPromptWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	id := ownPromptID(t, a)
	a.SetPromptActiveForTest(true)
	a.HandleOutput(queueChanged(t, grokTestSession, id))
	a.HandleOutput(turnCompleted(t, id))

	// The background child's completion wakes the parent before the base
	// processed the response of LeapMux's prompt.
	a.HandleOutput(queueChanged(t, grokTestSession, "subagent-completed-bg-1"))
	assert.False(t, a.AgentTurnActive(), "the agent turn waits for the prompt's end")
	promptID, agentInitiated := a.grokActivePrompt(grokTestSession)
	assert.Equal(t, "subagent-completed-bg-1", promptID)
	assert.True(t, agentInitiated, "a control of the waiting turn belongs to it")
	foreignPrompt, _ := a.grokActivePrompt("other-session")
	assert.Empty(t, foreignPrompt)

	a.FinishPromptRequestForTest(grokTestSession, json.RawMessage(`{"stopReason":"end_turn"}`), nil)
	assert.True(t, a.AgentTurnActive(), "the prompt's end hands the busy state over")
	assert.True(t, a.PromptActive())

	a.HandleOutput(turnCompleted(t, "subagent-completed-bg-1"))
	assert.False(t, a.PromptActive())
	assert.Len(t, turnEnds(sink.Messages()), 2)
	_, agentInitiated = a.grokActivePrompt(grokTestSession)
	assert.False(t, agentInitiated, "an ended agent turn cannot own another control")
}

func TestGrokAdjustPromptParamsStatesAFreshID(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)
	params := map[string]any{"_meta": map[string]any{"mode": "plan"}}
	a.adjustPromptParams(params)
	meta := params["_meta"].(map[string]any)
	assert.Equal(t, "plan", meta["mode"], "the prompt keeps the metadata that it carried")
	first := meta[grokPromptIDKey].(string)
	second := ownPromptID(t, a)
	assert.NotEqual(t, first, second)
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.True(t, a.turns.own[first])
	assert.True(t, a.turns.own[second])
}

func TestGrokOwnPromptIDsAreForgottenWhenTheyEnd(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)
	completed := ownPromptID(t, a)
	superseded := ownPromptID(t, a)
	a.HandleOutput(queueChanged(t, grokTestSession, superseded))
	a.HandleOutput(turnCompleted(t, completed))
	// The next running prompt proves the one before it ended.
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-round-1"))

	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Empty(t, a.turns.own)
}

func TestGrokQueueChangeRepeatsNoTurn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-1"))
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-1"))
	a.HandleOutput(turnCompleted(t, "goal-1"))

	assert.Len(t, turnEnds(sink.Messages()), 1, "one running prompt is one turn")
	assert.False(t, a.PromptActive())
}

func TestGrokQueueChangeOfAnotherSessionOrNoPromptOpensNothing(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, "child-session", "child-prompt"))
	a.HandleOutput(queueChanged(t, grokTestSession, ""))
	a.HandleOutput(frame(t, map[string]any{"method": grokQueueChangedMethod, "params": "not an object"}))

	assert.False(t, a.PromptActive())
}

// promptUpdate encodes one session update whose notification metadata states
// the prompt that produced it, as Grok Build 2.0 states it.
func promptUpdate(t *testing.T, promptID string, update map[string]any) []byte {
	t.Helper()
	return frame(t, map[string]any{"method": "session/update", "params": map[string]any{
		"sessionId": grokTestSession,
		"update":    update,
		"_meta":     map[string]any{grokPromptIDKey: promptID, "turnStartMs": 1797494461648},
	}})
}

// Grok Build 2.0 reports the turn that a finished background task starts as
// `remote-turn-<id>` in the queue, and as `task-completed-<call>#<id>` on the
// turn's content and its turn_completed.
func TestGrokAgentTurnEndsUnderThePromptIDOfItsContent(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-a7eb4f20"))
	require.True(t, a.AgentTurnActive())

	a.HandleOutput(promptUpdate(t, "task-completed-call-bg#a7eb4f20", map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Background finished."},
	}))
	end := turnCompleted(t, "task-completed-call-bg#a7eb4f20")
	a.HandleOutput(end)

	assert.False(t, a.PromptActive(), "the turn_completed of the turn's own content ends it")
	ends := turnEnds(sink.Messages())
	require.Len(t, ends, 1)
	assert.JSONEq(t, string(end), string(ends[0].Content))
}

// The content of the agent turn names the turn. A turn_completed of any other
// prompt leaves it open, and the next agent turn learns its own name.
func TestGrokAgentTurnNameDoesNotOutliveItsTurn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-1"))
	a.HandleOutput(promptUpdate(t, "task-completed-call-1#1", map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "First."},
	}))
	a.HandleOutput(promptUpdate(t, "task-completed-call-9#9", map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Late."},
	}))
	a.HandleOutput(turnCompleted(t, "task-completed-call-9#9"))
	assert.True(t, a.PromptActive(), "only the first prompt id of the turn's content names it")

	a.HandleOutput(turnCompleted(t, "task-completed-call-1#1"))
	require.False(t, a.PromptActive())

	a.HandleOutput(queueChanged(t, grokTestSession, "remote-turn-2"))
	a.HandleOutput(turnCompleted(t, "task-completed-call-1#1"))
	assert.True(t, a.PromptActive(), "the name of the earlier turn does not end the next one")
	a.HandleOutput(promptUpdate(t, "task-completed-call-2#2", map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Second."},
	}))
	a.HandleOutput(turnCompleted(t, "task-completed-call-2#2"))
	assert.False(t, a.PromptActive())
	assert.Len(t, turnEnds(sink.Messages()), 2)
}

func TestGrokTurnCompletedOfAnotherPromptLeavesTheAgentTurnOpen(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-1"))

	a.HandleOutput(turnCompleted(t, "some-other-prompt"))
	assert.True(t, a.PromptActive())
	assert.Empty(t, turnEnds(sink.Messages()))

	a.HandleOutput(turnCompleted(t, "goal-1"))
	assert.False(t, a.PromptActive())
}

// commandsUpdate encodes the available-commands update that Grok Build 2.0
// sends after each model request, with the context in use in the metadata of
// the notification. A negative tokens leaves the metadata out.
func commandsUpdate(t *testing.T, sessionID string, tokens int64) []byte {
	t.Helper()
	params := map[string]any{
		"sessionId": sessionID,
		"update":    map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}},
	}
	if tokens >= 0 {
		params["_meta"] = map[string]any{"totalTokens": tokens}
	}
	return frame(t, map[string]any{"method": "session/update", "params": params})
}

// inputOnlyUsage is the context usage of one total that states no breakdown.
func inputOnlyUsage(tokens int64) map[string]any {
	return map[string]any{
		contracts.ContextUsageFieldInputTokens:              tokens,
		contracts.ContextUsageFieldOutputTokens:             int64(0),
		contracts.ContextUsageFieldCacheReadInputTokens:     int64(0),
		contracts.ContextUsageFieldCacheCreationInputTokens: int64(0),
	}
}

func TestGrokReportsTheContextInUseFromTheNotificationMetadata(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(commandsUpdate(t, grokTestSession, 5020))
	a.HandleOutput(commandsUpdate(t, grokTestSession, 12040))

	usage, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	assert.Equal(t, inputOnlyUsage(12040), usage, "the latest request states the context in use")
}

func TestGrokReportsAnEmptyContext(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(commandsUpdate(t, grokTestSession, 0))

	usage, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok, "a zero total is a reading, not an absent one")
	assert.Equal(t, inputOnlyUsage(0), usage)
}

func TestGrokIgnoresAnUpdateWithoutAContextReading(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(commandsUpdate(t, grokTestSession, -1))
	a.HandleOutput(frame(t, map[string]any{"method": "session/update", "params": map[string]any{
		"sessionId": grokTestSession,
		"update":    map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}},
		"_meta":     map[string]any{"totalTokens": "many"},
	}}))

	assert.Zero(t, sink.SessionInfoCount())
}

// Grok Build 2.0 sends `response_completed` with every count at zero. The
// counts state no request, so they must not replace the context in use.
func TestGrokResponseCompletedLeavesTheContextInUse(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(commandsUpdate(t, grokTestSession, 12040))
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "response_completed",
		"usage": map[string]any{
			"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0,
		},
	}))

	assert.Equal(t, 1, sink.SessionInfoCount())
	usage, ok := sink.LastSessionInfoValue(contracts.SessionInfoKeyContextUsage)
	require.True(t, ok)
	assert.Equal(t, inputOnlyUsage(12040), usage)
}

func TestGrokContextInUseOfAChildSessionIsNotTheParents(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	// A row routes the child session, so the agent serves it, and only the
	// main-session rule keeps its context off the parent.
	a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_spawn"})
	a.HandleOutput(commandsUpdate(t, "child-session", 999))

	assert.Zero(t, sink.SessionInfoCount())
}

func TestGrokReportsCompactionInTheTranscript(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	// A child session that a row routes compacts its own context, which is not
	// the parent's.
	a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_spawn"})
	a.HandleOutput(notification(t, "child-session", map[string]any{"sessionUpdate": "auto_compact_started", "percentage": 90}))
	for _, update := range []map[string]any{
		{"sessionUpdate": "auto_compact_started", "percentage": 86},
		{"sessionUpdate": "auto_compact_completed", "tokens_before": 120, "tokens_after": 40},
		{"sessionUpdate": "auto_compact_completed", "tokens_after": 40},
		{"sessionUpdate": "auto_compact_failed", "error": "degenerate summary"},
		{"sessionUpdate": "auto_compact_failed"},
	} {
		a.HandleOutput(notification(t, grokTestSession, update))
	}

	// The starts stay live state and the ends store their native frames; the
	// child session's own compaction reaches neither.
	rows := sink.PersistedNotifications()
	require.Len(t, rows, 4)
	words := []string{"auto_compact_completed", "auto_compact_completed", "auto_compact_failed", "auto_compact_failed"}
	for i, row := range rows {
		assert.Contains(t, string(row.Content), words[i])
		want := agent.IncompleteCompactionBoundaryNotification()
		if words[i] == "auto_compact_completed" {
			want = agent.CompactionBoundaryNotification()
		}
		assert.Equal(t, want, grokProvider{}.Classify(row.Content))
	}
	values := sink.SessionInfoValues(contracts.SessionInfoKeyCompaction)
	require.Len(t, values, 5)
	assert.Equal(t, map[string]interface{}{contracts.CompactionFieldTrigger: "auto"}, values[0])
	for _, value := range values[1:] {
		assert.Nil(t, value)
	}
	assert.Empty(t, sink.Notifications(), "no worker status row states the compaction")
}

func TestGrokReportsARetryInProgressOnly(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	for _, update := range []map[string]any{
		{"sessionUpdate": "retry_state", "type": "retrying", "attempt": 2, "max_retries": 5, "reason": "rate limited"},
		{"sessionUpdate": "retry_state", "type": "retrying", "attempt": 3, "max_retries": 5},
		{"sessionUpdate": "retry_state", "type": "exhausted"},
		{"sessionUpdate": "retry_state", "type": "failed"},
	} {
		a.HandleOutput(notification(t, grokTestSession, update))
	}
	// A child session's retry is the child's own. A row routes the session, so
	// the agent serves it, and only the main-session rule keeps it out.
	a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_spawn"})
	a.HandleOutput(notification(t, "child-session", map[string]any{"sessionUpdate": "retry_state", "type": "retrying", "attempt": 1, "max_retries": 5}))

	// Each retry in progress stores its native frame as a retry row; the
	// browser folds the rounds into one entry. An exhausted or failed retry,
	// and a child session's own retry, store nothing.
	rows := sink.PersistedNotifications()
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Contains(t, string(row.Content), `"attempt":2`, "the recorded frame keeps its native fields")
		break
	}
	assert.Equal(t, agent.APIRetryNotification(), grokProvider{}.Classify(rows[0].Content))
	assert.Empty(t, sink.Notifications(), "no worker status row states the retry")
}

// A turn_completed that states no prompt id ends the agent's own turn.
func TestGrokTurnCompletedWithNoPromptIDEndsTheAgentTurn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-1"))
	require.True(t, a.AgentTurnActive())

	a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "turn_completed", "stop_reason": "end_turn"}))

	assert.False(t, a.PromptActive())
	assert.Len(t, turnEnds(sink.Messages()), 1)
}

// A turn_completed with no agent turn open writes no turn-end row.
func TestGrokTurnCompletedWithNoAgentTurnWritesNoRow(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(turnCompleted(t, ""))
	a.HandleOutput(notification(t, grokTestSession, map[string]any{"sessionUpdate": "turn_completed", "prompt_id": 7}))
	assert.Empty(t, turnEnds(sink.Messages()))
	assert.False(t, a.PromptActive())
}

// The worker sends prompts on its own goroutines while the reader reads Grok's
// queue. Each prompt that LeapMux sent stays its own, so none of them opens an
// agent turn, and the agent forgets each prompt that a newer one replaced.
func TestGrokConcurrentPromptsStayLeapMuxsOwn(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)
	const senders, perSender = 4, 25
	ids := make(chan string, senders*perSender)
	var wg sync.WaitGroup
	for range senders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perSender {
				params := map[string]any{"sessionId": grokTestSession}
				a.adjustPromptParams(params)
				meta, _ := params["_meta"].(map[string]any)
				id, _ := meta[grokPromptIDKey].(string)
				ids <- id
			}
		}()
	}
	go func() {
		wg.Wait()
		close(ids)
	}()
	seen := map[string]bool{}
	var last string
	for id := range ids {
		require.NotEmpty(t, id)
		require.False(t, seen[id], "each prompt states an id of its own")
		seen[id] = true
		a.HandleOutput(queueChanged(t, grokTestSession, id))
		last = id
	}

	assert.Len(t, seen, senders*perSender)
	assert.False(t, a.AgentTurnActive(), "no prompt of LeapMux's opens an agent turn")
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Equal(t, map[string]bool{last: true}, a.turns.own, "each replaced prompt is forgotten")
	assert.Equal(t, last, a.turns.running)
}

func TestGrokCancelledAgentTurnEndIsInterrupted(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "agent-turn-1"))
	require.True(t, a.AgentTurnActive())
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "turn_completed",
		"prompt_id":     "agent-turn-1",
		"stop_reason":   "cancelled",
	}))
	assert.False(t, a.AgentTurnActive())
	var turnEnds []agenttest.Message
	for _, msg := range sink.Messages() {
		if msg.TurnEnd {
			turnEnds = append(turnEnds, msg)
		}
	}
	require.Len(t, turnEnds, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, turnEnds[0].Completion)
}

func TestGrokFailedAgentTurnEndIsAnError(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(queueChanged(t, grokTestSession, "agent-turn-2"))
	require.True(t, a.AgentTurnActive())
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "turn_completed",
		"prompt_id":     "agent-turn-2",
		"stop_reason":   "error",
	}))
	assert.False(t, a.AgentTurnActive())
	var turnEnds []agenttest.Message
	for _, msg := range sink.Messages() {
		if msg.TurnEnd {
			turnEnds = append(turnEnds, msg)
		}
	}
	require.Len(t, turnEnds, 1)
	assert.Equal(t, agent.MessageCompletionError, turnEnds[0].Completion)
}
