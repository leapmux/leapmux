//
// This suite needs a Windows bring-up that only a local Windows run can state:
// this file shares the connection fixtures of the gated muse suite.
// The suite keeps its full coverage on macOS and Linux.

package muse

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMuseIdleInterruptDoesNotWriteANativeCommand(t *testing.T) {
	a, sink := testAgent(t)
	calls := 0
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(string, json.RawMessage) agenttest.RPCReply {
		calls++
		return agenttest.RPCReply{}
	}})
	require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
	assert.Zero(t, calls)
	assert.Equal(t, []string{"reset_spans"}, sink.TurnLifecycle())
}

func TestMuseInterruptTargetsTheExactNativeSessionAndTurn(t *testing.T) {
	a, _ := testAgent(t)
	a.sessions["session"].turnID = "native-turn"
	calls := 0
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		calls++
		require.Equal(t, methodTurnInterrupt, method)
		var params struct {
			SessionID string `json:"sessionId"`
			TurnID    string `json:"turnId"`
			CommandID string `json:"commandId"`
		}
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, "session", params.SessionID)
		assert.Equal(t, "native-turn", params.TurnID)
		assert.NotEmpty(t, params.CommandID)
		result, err := json.Marshal(map[string]any{"commandId": params.CommandID, "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
	assert.Equal(t, 1, calls)
	assert.Equal(t, "native-turn", a.sessions["session"].turnID)
}

func TestMuseInterruptRefusalKeepsTheNativeTurn(t *testing.T) {
	a, sink := testAgent(t)
	a.sessions["session"].turnID = "native-turn"
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodTurnInterrupt, method)
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"native interruption refused"}`)}
	}})
	require.ErrorContains(t, a.Interrupt(agent.NewStopContext(nil)), "native interruption refused")
	assert.Equal(t, "native-turn", a.sessions["session"].turnID)
	assert.Empty(t, sink.TurnLifecycle())
}

func TestMuseRawInputRejectsAnUnsupportedMethodBeforeWriting(t *testing.T) {
	a, _ := testAgent(t)
	calls := 0
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(string, json.RawMessage) agenttest.RPCReply {
		calls++
		return agenttest.RPCReply{}
	}})
	require.ErrorContains(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"jsonrpc":"2.0","id":"control","method":"future/method","params":{}}`), Stop: agent.NewStopContext(nil)}), "unsupported")
	assert.Zero(t, calls)
}

func TestMuseLateInterruptAcknowledgementKeepsTheReplacementTurnActive(t *testing.T) {
	a, sink := testAgent(t)
	a.startTurn("session", "old-turn")
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodTurnInterrupt, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, "old-turn", params["turnId"])
		feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "old-turn", "terminal": contracts.MuseTurnOutcomeCompleted})
		a.startTurn("session", "replacement-turn")
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	assert.Equal(t, "replacement-turn", a.sessions["session"].turnID)
	assert.Equal(t, []string{"turn_active:true", "turn_end", "turn_active:false", "turn_active:true"}, sink.TurnLifecycle())
}

func TestMuseInterruptUsesItsOriginalProviderInstance(t *testing.T) {
	original, _ := testAgent(t)
	replacement, _ := testAgent(t)
	original.sessions["session"].turnID = "old-turn"
	replacement.sessions["session"].turnID = "replacement-turn"
	writes := 0
	replacement.SetStdinForTest(&museTestPeer{agent: replacement, reply: func(string, json.RawMessage) agenttest.RPCReply {
		writes++
		return agenttest.RPCReply{}
	}})
	original.SetStdinForTest(&museTestPeer{agent: original, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, "old-turn", params["turnId"])
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, original.Interrupt(agent.StopContext{}))
	assert.Zero(t, writes)
	assert.Equal(t, "replacement-turn", replacement.sessions["session"].turnID)
}

func TestMuseOverlappingInterruptsKeepTheirExactCommandIdentities(t *testing.T) {
	a, _ := testAgent(t)
	a.sessions["session"].turnID = "native-turn"
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var commands []string
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, "native-turn", params["turnId"])
		commands = append(commands, params["commandId"].(string))
		once.Do(func() { close(started); <-release })
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	results := make(chan error, 2)
	go func() { results <- a.Interrupt(agent.StopContext{}) }()
	ctx := museRoleContext(t)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the first native interrupt did not reach its controlled stop point")
	}
	go func() { results <- a.Interrupt(agent.StopContext{}) }()
	close(release)
	for range 2 {
		select {
		case err := <-results:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal("the overlapping native interrupts did not complete")
		}
	}
	require.Len(t, commands, 2)
	assert.NotEqual(t, commands[0], commands[1])
	assert.Equal(t, "native-turn", a.sessions["session"].turnID)
}

type museStopWriteFailure struct {
	count int
	err   error
}

func (w museStopWriteFailure) Write(raw []byte) (int, error) { return min(w.count, len(raw)), w.err }
func (museStopWriteFailure) Close() error                    { return nil }

func TestMuseInterruptPreservesFailedAndUncertainWrites(t *testing.T) {
	for _, count := range []int{0, 1} {
		t.Run(map[int]string{0: "zero bytes", 1: "partial write"}[count], func(t *testing.T) {
			a, sink := testAgent(t)
			a.sessions["session"].turnID = "native-turn"
			writeErr := errors.New("the native input pipe failed")
			a.SetStdinForTest(museStopWriteFailure{count: count, err: writeErr})
			err := a.Interrupt(agent.StopContext{})
			require.ErrorIs(t, err, writeErr)
			assert.Equal(t, "native-turn", a.sessions["session"].turnID)
			assert.Empty(t, sink.TurnLifecycle())
		})
	}
	var _ io.WriteCloser = museStopWriteFailure{}
}

func TestMuseChildInterruptTargetsOnlyTheChildAndKeepsItsParentActive(t *testing.T) {
	a, sink := testAgent(t)
	a.sessions["session"].turnID = "parent-turn"
	a.sessions["child-session"] = &sessionState{childKey: "child-key", childID: "child-agent", parentSessionID: "session", subagentID: "native-child", turnID: "child-turn"}
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodChildInterrupt, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		assert.Equal(t, "session", params["sessionId"])
		assert.Equal(t, "native-child", params["subagentId"])
		assert.NotContains(t, params, "turnId")
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	require.NoError(t, a.InterruptChild("child-key", agent.StopContext{}))
	assert.Equal(t, "parent-turn", a.sessions["session"].turnID)
	assert.Equal(t, "child-turn", a.sessions["child-session"].turnID)
	assert.Empty(t, sink.TurnLifecycle())
	require.ErrorIs(t, a.InterruptChild("absent", agent.StopContext{}), agent.ErrChildRouteNotReady)
}

func TestMuseIdleChildInterruptClosesCrossTurnTools(t *testing.T) {
	a, sink := testAgent(t)
	childSink := sink.Child("child-agent")
	child := &sessionState{
		sink:            a.sink.ChildSink("child-agent"),
		items:           make(map[string]*itemState),
		completed:       make(map[string]turnCompletionState),
		childKey:        "child-key",
		childID:         "child-agent",
		parentSessionID: "session",
		subagentID:      "native-child",
	}
	a.sessions["child-session"] = child
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodChildInterrupt, method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(raw, &params))
		result, err := json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})

	a.startTurn("child-session", "child-turn-1")
	turn1 := "child-turn-1"
	itemRaw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  contracts.MuseMethodItemStarted,
		"params": itemParams{
			SessionID: "child-session",
			Item: nativeItem{
				ID: "child-tool-1", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
				Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
			},
		},
	})
	require.NoError(t, err)
	itemParamsRaw, err := json.Marshal(itemParams{
		SessionID: "child-session",
		Item: nativeItem{
			ID: "child-tool-1", Kind: contracts.MuseItemKindToolCall, Tool: "bash",
			Revision: 1, Status: contracts.MuseItemStatusInProgress, TurnID: &turn1,
		},
	})
	require.NoError(t, err)
	a.dispatcher.mu.Lock()
	a.handleItem(itemRaw, itemParamsRaw, child)
	turnEndRaw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  contracts.MuseMethodTurnCompleted,
		"params":  map[string]any{"sessionId": "child-session", "turnId": "child-turn-1", "terminal": contracts.MuseTurnOutcomeCompleted},
	})
	require.NoError(t, err)
	a.finishTurn(turnEndRaw, "child-session", "child-turn-1")
	a.dispatcher.mu.Unlock()
	require.Empty(t, child.turnID)
	require.Empty(t, childSink.ClosedSpans())

	require.NoError(t, a.InterruptChild("child-key", agent.StopContext{}))
	assert.Contains(t, childSink.ClosedSpans(), "child-tool-1")
	assert.Contains(t, childSink.TurnLifecycle(), "reset_spans")
	assert.Contains(t, childSink.ProgressUpdates(), agent.ResetProgress())

	var foundClosing bool
	for _, m := range childSink.Messages() {
		if m.Closing && m.SpanID == "child-tool-1" {
			foundClosing = true
			assert.Equal(t, agent.MessageCompletionInterrupted, m.Completion)
		}
	}
	assert.True(t, foundClosing, "idle InterruptChild must persist an interrupted closing row for cross-turn open tools")
}

func TestMuseRawInputApprovalDecideValidatesRequirementID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		params string
	}{
		{name: "missing requirementId", params: `{"sessionId":"session","approvalId":"approval","choiceId":"allow"}`},
		{name: "null requirementId", params: `{"sessionId":"session","approvalId":"approval","choiceId":"allow","requirementId":null}`},
		{name: "wrong-case RequirementId", params: `{"sessionId":"session","approvalId":"approval","choiceId":"allow","RequirementId":{"approvalId":"approval","sourceIndex":0}}`},
		{name: "mismatched approvalId in requirementId", params: `{"sessionId":"session","approvalId":"approval","choiceId":"allow","requirementId":{"approvalId":"other","sourceIndex":0}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			writes := 0
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(string, json.RawMessage) agenttest.RPCReply {
				writes++
				return agenttest.RPCReply{}
			}})
			raw := []byte(`{"jsonrpc":"2.0","id":"muse:approval:[\"session\",\"approval\",0]","method":"approval/decide","params":` + tc.params + `}`)
			require.Error(t, a.SendRawInput(agent.RawInput{Data: raw, Stop: agent.NewStopContext(nil)}))
			assert.Zero(t, writes)
		})
	}
}

// interruptAdmittingPeer acknowledges each turn/interrupt the way Muse 1.5.0 does: the reply
// names the interrupted turn.
func interruptAdmittingPeer(t *testing.T, a *Agent, turn string) *museTestPeer {
	t.Helper()
	return &museTestPeer{agent: a, reply: func(method string, raw json.RawMessage) agenttest.RPCReply {
		require.Equal(t, methodTurnInterrupt, method)
		var params struct {
			CommandID string `json:"commandId"`
		}
		require.NoError(t, json.Unmarshal(raw, &params))
		result, err := json.Marshal(map[string]any{"commandId": params.CommandID, "status": "accepted", "turnId": turn})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}}
}

// streamMuseText starts a text item of turn and streams text into it.
func streamMuseText(t *testing.T, a *Agent, turn, id, text string) itemParams {
	t.Helper()
	item := itemParams{SessionID: "session", Item: nativeItem{ID: id, Kind: contracts.MuseItemKindAgentMessage, TurnID: &turn, Revision: 1, Status: contracts.MuseItemStatusInProgress}}
	feed(t, a, contracts.MuseMethodItemStarted, item)
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{"sessionId": "session", "itemId": id, "viewCursor": id + "-1", "delta": text})
	item.Item.Revision = 2
	item.Item.Status = contracts.MuseItemStatusCompleted
	item.Item.Text = text
	return item
}

// textRows returns the persisted rows of the native text item id.
func textRows(t *testing.T, sink *finalizationSink, id string) []agenttest.Message {
	t.Helper()
	var rows []agenttest.Message
	for _, message := range sink.successful {
		var frame struct {
			Params itemParams `json:"params"`
		}
		if json.Unmarshal(message.Content, &frame) == nil && frame.Params.Item.ID == id {
			rows = append(rows, message)
		}
	}
	return rows
}

// Muse 1.5.0 commits the text that an interrupt cuts as a completed item before the turn ends
// cancelled. Only the turn end states the cut, so the row takes the outcome of the turn.
func TestMuseInterruptMarksTheTextThatMuseCommitsAsCompleted(t *testing.T) {
	t.Parallel()
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	cut := streamMuseText(t, a, "turn", "text", "PARTIAL")
	a.SetStdinForTest(interruptAdmittingPeer(t, a, "turn"))
	require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
	feed(t, a, contracts.MuseMethodItemCompleted, cut)
	assert.Empty(t, textRows(t, sink, "text"), "the text waits for the turn end, which states the cut")
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled, "reason": "cancelled during model step"})
	rows := textRows(t, sink, "text")
	require.Len(t, rows, 1, "the native item is the only row of the cut text")
	assert.Equal(t, agent.MessageCompletionInterrupted, rows[0].Completion)
	var frame struct {
		Params itemParams `json:"params"`
	}
	require.NoError(t, json.Unmarshal(rows[0].Content, &frame))
	assert.Equal(t, "PARTIAL", frame.Params.Item.Text)
	for _, message := range sink.successful {
		_, _, _, assembled := agenttest.DecodeAssembledMessage(message.Content)
		assert.False(t, assembled, "the streamed deltas add no second copy of the text")
	}
	require.NotEmpty(t, sink.successful)
	assert.True(t, sink.successful[len(sink.successful)-1].TurnEnd)
}

// An interrupt that Muse admits after the model already finished leaves a turn that completes.
// The text then keeps the native completion.
func TestMuseAdmittedInterruptKeepsTheTextOfATurnThatCompletes(t *testing.T) {
	t.Parallel()
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	text := streamMuseText(t, a, "turn", "text", "WHOLE")
	a.SetStdinForTest(interruptAdmittingPeer(t, a, "turn"))
	require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
	feed(t, a, contracts.MuseMethodItemCompleted, text)
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCompleted})
	rows := textRows(t, sink, "text")
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].Completion)
}

// A text that completes before the interrupt stays whole: the interrupt cuts a later step.
func TestMuseInterruptKeepsATextThatCompletedBeforeIt(t *testing.T) {
	t.Parallel()
	a, sink := testFinalizationAgent(t)
	a.startTurn("session", "turn")
	feed(t, a, contracts.MuseMethodItemCompleted, streamMuseText(t, a, "turn", "text", "BEFORE"))
	require.Len(t, textRows(t, sink, "text"), 1, "a text that completes before any interrupt appears at once")
	a.SetStdinForTest(interruptAdmittingPeer(t, a, "turn"))
	require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
	feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{"sessionId": "session", "turnId": "turn", "terminal": contracts.MuseTurnOutcomeCancelled})
	rows := textRows(t, sink, "text")
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].Completion)
}

// Only the admission of the interrupt of the current turn holds its text. A refused interrupt,
// and an acknowledgement for another turn, change nothing.
func TestMuseUnadmittedInterruptHoldsNoText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		refuse bool
		turnID string
	}{
		{name: "a refusal", refuse: true},
		{name: "another turn", turnID: "other-turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink := testFinalizationAgent(t)
			a.startTurn("session", "turn")
			text := streamMuseText(t, a, "turn", "text", "TEXT")
			if tc.refuse {
				a.SetStdinForTest(&museTestPeer{agent: a, reply: func(method string, _ json.RawMessage) agenttest.RPCReply {
					require.Equal(t, methodTurnInterrupt, method)
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"native interruption refused"}`)}
				}})
				require.ErrorContains(t, a.Interrupt(agent.NewStopContext(nil)), "native interruption refused")
			} else {
				a.SetStdinForTest(interruptAdmittingPeer(t, a, tc.turnID))
				require.NoError(t, a.Interrupt(agent.NewStopContext(nil)))
			}
			feed(t, a, contracts.MuseMethodItemCompleted, text)
			rows := textRows(t, sink, "text")
			require.Len(t, rows, 1, "the text appears at once")
			assert.Empty(t, rows[0].Completion)
		})
	}
}
