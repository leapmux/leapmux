package grok

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

// grokToolMetaFixture is the `_meta` that states a Grok tool call's identity.
func grokToolMetaFixture(name string) map[string]any {
	return map[string]any{"x.ai/tool": map[string]any{"version": 1, "name": name, "kind": "task", "namespace": "grok_build"}}
}

// spawnCall is the first frame of a spawn, as Grok sends it.
func spawnCall(t *testing.T, toolCallID, description, prompt string, background bool) []byte {
	t.Helper()
	return sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": toolCallID, "title": "spawn_subagent",
		"rawInput": map[string]any{"prompt": prompt, "description": description, "background": background},
		"_meta":    grokToolMetaFixture("spawn_subagent"),
	})
}

// spawned is the notification that a child session started.
func spawned(t *testing.T, subagentID, description string, extra map[string]any) []byte {
	t.Helper()
	update := map[string]any{
		"sessionUpdate": "subagent_spawned", "subagent_id": subagentID, "child_session_id": subagentID,
		"parent_session_id": grokTestSession, "subagent_type": "general-purpose", "description": description,
	}
	for key, value := range extra {
		update[key] = value
	}
	return notification(t, grokTestSession, update)
}

// finished is the notification that a child session ended.
func finished(t *testing.T, subagentID, status, output string) []byte {
	t.Helper()
	return notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "subagent_finished", "subagent_id": subagentID, "child_session_id": subagentID,
		"status": status, "output": output,
	})
}

// childChunk is one message chunk in a child session.
func childChunk(t *testing.T, childSession, text string) []byte {
	t.Helper()
	return sessionUpdate(t, childSession, map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text},
	})
}

// childTurnCompleted is the end of one turn of a child session.
func childTurnCompleted(t *testing.T, childSession string) []byte {
	t.Helper()
	return notification(t, childSession, map[string]any{"sessionUpdate": "turn_completed", "prompt_id": "p", "stop_reason": "end_turn"})
}

// childTexts reads the assembled text rows of one child transcript.
func childTexts(t *testing.T, child *agenttest.Sink) []string {
	t.Helper()
	var texts []string
	for _, message := range child.Messages() {
		var envelope map[string]string
		if json.Unmarshal(message.Content, &envelope) != nil || envelope["type"] != "assembled_message" {
			continue
		}
		texts = append(texts, envelope["text"])
	}
	return texts
}

// reportTexts reads the report notifications of one child transcript.
func reportTexts(child *agenttest.Sink) []string {
	var texts []string
	for _, notification := range child.LeapMuxNotifications() {
		if text, ok := notification["text"].(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}

func TestGrokBlockingSubagentLifecycle(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "FGCHILD: list the working directory.", false))
	task, ok := sink.BackgroundTask("call_2_0")
	require.True(t, ok, "the spawn opens a row at once")
	assert.Equal(t, bgtask.StatusRunning, task.Status)
	assert.Equal(t, "List files", task.Title)
	require.NotEmpty(t, task.ChildAgentID)
	child := sink.Child(task.ChildAgentID)

	a.HandleOutput(spawned(t, "sub-1", "List files", nil))
	a.HandleOutput(childChunk(t, "sub-1", "Listing "))
	a.HandleOutput(childChunk(t, "sub-1", "now."))
	a.HandleOutput(childTurnCompleted(t, "sub-1"))
	assert.Equal(t, []string{"Listing now."}, childTexts(t, child), "the child session's text reaches the child transcript")

	a.HandleOutput(finished(t, "sub-1", "completed", "Done."))
	task, _ = sink.BackgroundTask("call_2_0")
	assert.Equal(t, bgtask.StatusSucceeded, task.Status)

	// The spawn's own result arrives after the finish, with the same report.
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "call_2_0", "status": "completed",
		"content":   []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Done.\n\n<subagent_result>\nsubagent_id: sub-1\n</subagent_result>"}}},
		"rawOutput": map[string]any{"type": "SubagentCompleted", "output": "Done.", "subagent_id": "sub-1"},
	}))
	task, _ = sink.BackgroundTask("call_2_0")
	assert.Equal(t, bgtask.StatusSucceeded, task.Status)
	assert.Equal(t, []string{"Done."}, reportTexts(child), "the two reports of one child are stored once")
	for _, message := range sink.Messages() {
		assert.NotContains(t, string(message.Content), "Listing now.", "the child's text stays out of the parent")
	}
}

func TestGrokBackgroundSubagentLinksByTheIDItsResultStates(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	a.HandleOutput(spawnCall(t, "call_8_0", "Say done", "BGCHILD: say done.", true))
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "call_8_0", "status": "completed",
		"rawOutput": map[string]any{"type": "Text", "text": "Subagent started in background.\nsubagent_id: bg-1\ndescription: Say done\n"},
	}))
	task, _ := sink.BackgroundTask("call_8_0")
	assert.Equal(t, bgtask.StatusRunning, task.Status, "a background child outlives its spawn call")

	a.HandleOutput(spawned(t, "bg-1", "Say done", nil))
	a.HandleOutput(childChunk(t, "bg-1", "BG child done."))
	a.HandleOutput(childTurnCompleted(t, "bg-1"))
	assert.Equal(t, []string{"BG child done."}, childTexts(t, sink.Child(task.ChildAgentID)))

	a.HandleOutput(finished(t, "bg-1", "completed", "BG child done."))
	task, _ = sink.BackgroundTask("call_8_0")
	assert.Equal(t, bgtask.StatusSucceeded, task.Status)
	_, extra := sink.BackgroundTask("bg-1")
	assert.False(t, extra, "the linked child takes no second row")
}

func TestGrokSubagentsWithTheSameDescriptionLinkInOrder(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call-a", "Check", "first", false))
	a.HandleOutput(spawnCall(t, "call-b", "Check", "second", false))

	a.HandleOutput(spawned(t, "sub-a", "Check", nil))
	a.HandleOutput(spawned(t, "sub-b", "Check", nil))
	a.HandleOutput(finished(t, "sub-b", "failed", "boom"))

	first, _ := sink.BackgroundTask("call-a")
	second, _ := sink.BackgroundTask("call-b")
	assert.Equal(t, bgtask.StatusRunning, first.Status)
	assert.Equal(t, bgtask.StatusFailed, second.Status, "the second child belongs to the second spawn")
}

func TestGrokSubagentWithoutASpawnCallTakesItsOwnRow(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	// A goal starts its planner with no tool call of the parent's.
	a.HandleOutput(spawned(t, "planner-1", "goal plan writer", nil))
	task, ok := sink.BackgroundTask("planner-1")
	require.True(t, ok)
	assert.Equal(t, "goal plan writer", task.Title)
	assert.Equal(t, bgtask.StatusRunning, task.Status)
	require.NotEmpty(t, task.ChildAgentID)

	a.HandleOutput(childChunk(t, "planner-1", "Planning."))
	a.HandleOutput(childTurnCompleted(t, "planner-1"))
	a.HandleOutput(finished(t, "planner-1", "cancelled", ""))
	task, _ = sink.BackgroundTask("planner-1")
	assert.Equal(t, bgtask.StatusStopped, task.Status)
	assert.Equal(t, []string{"Planning."}, childTexts(t, sink.Child(task.ChildAgentID)))
}

func TestGrokSubagentStatusMapping(t *testing.T) {
	t.Parallel()
	assert.Equal(t, bgtask.StatusSucceeded, grokSubagentStatus("completed"))
	assert.Equal(t, bgtask.StatusFailed, grokSubagentStatus("failed"))
	assert.Equal(t, bgtask.StatusStopped, grokSubagentStatus("cancelled"))
	assert.Equal(t, bgtask.StatusStopped, grokSubagentStatus("something-new"))
}

func TestGrokInterruptChildCancelsTheSubagent(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "go", false))
	a.HandleOutput(spawned(t, "sub-1", "List files", nil))

	require.NoError(t, a.InterruptChild("call_2_0", agent.StopContext{}))

	sent := requestsFor(requests(), grokSubagentCancelMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, map[string]any{"subagentId": "sub-1"}, sent[0].Params)
}

func TestGrokInterruptChildOfAnUnknownRowIsNotReady(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	// The spawn exists, but no child session belongs to it yet.
	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "go", false))

	assert.ErrorIs(t, a.InterruptChild("call_2_0", agent.StopContext{}), agent.ErrChildRouteNotReady)
	assert.ErrorIs(t, a.InterruptChild("never", agent.StopContext{}), agent.ErrChildRouteNotReady)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), grokSubagentCancelMethod))
}

func TestGrokInterruptChildReportsARefusal(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokSubagentCancelMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"gone"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.HandleOutput(spawned(t, "sub-1", "helper", nil))

	assert.Error(t, a.InterruptChild("sub-1", agent.StopContext{}))
}

func TestGrokChildMessageUsesItsOpaqueOwnedAddress(t *testing.T) {
	t.Parallel()
	const method = "_x.ai/subagent/message"
	a, _, requests := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"message-1"}}`)}
	})
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok, "the native child-message route must implement ChildSteerer")
	a.HandleOutput(spawnCall(t, "spawn-1", "Owned child", "Run the task", true))
	a.HandleOutput(spawned(t, "native-child", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, steerer.ActiveChildTurnState("spawn-1"))
	assert.ErrorIs(t, agenttest.SendChildInput(steerer, "spawn-1", agent.ChildInput{Content: "queued"}), agent.ErrAgentBusy)
	text := "  Exact user text\nUnicode: 한글  "
	require.NoError(t, agenttest.SteerChildInput(steerer, "spawn-1", text, nil))
	sent := requestsFor(requests(), method)
	require.Len(t, sent, 1)
	assert.Equal(t, map[string]any{
		"sessionId": grokTestSession, "agentAddress": "aa1.owned", "queue": false,
		"content": []any{map[string]any{"type": "text", "text": text}},
	}, sent[0].Params)
	a.HandleOutput(finished(t, "native-child", "completed", "The child finished."))
	assert.Equal(t, agent.TurnState{}, steerer.ActiveChildTurnState("spawn-1"))
	assert.ErrorIs(t, agenttest.SteerChildInput(steerer, "spawn-1", "late", nil), agent.ErrChildRouteNotReady)
}

// The child reads a message with the result of its running command, and
// Grok Build 2.0 states no point at which it does, so the message's reply is
// unproved in the child's transcript once Grok accepts it.
func TestGrokChildMessageIsUnprovedOnceGrokAcceptsIt(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"message-1"}}`)}
	})
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok)
	a.HandleOutput(spawnCall(t, "spawn-1", "Owned child", "Run the task", true))
	task, ok := sink.BackgroundTask("spawn-1")
	require.True(t, ok)
	a.HandleOutput(spawned(t, "native-child", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))

	receipt, err := steerer.SteerChildInput("spawn-1", agent.SteerRequest{Content: "Exact user text"})
	require.NoError(t, err)

	assert.Equal(t, agent.NativeInputReceipt{SessionID: "native-child", InputID: "message-1"}, receipt)
	assert.Equal(t, map[agent.NativeInputReceipt]leapmuxv1.AgentInputTurnOutcome{
		receipt: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED,
	}, sink.Child(task.ChildAgentID).NativeReplyRetirements())
	assert.Empty(t, sink.NativeReplyRetirements(), "the parent's transcript holds no reply of the child")
}

func TestGrokChildMessageRejectsMissingRoutesAndInvalidContent(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok)
	assert.ErrorIs(t, agenttest.SendChildInput(steerer, "missing", agent.ChildInput{Content: "text"}), agent.ErrChildRouteNotReady)
	assert.ErrorIs(t, agenttest.SteerChildInput(steerer, "missing", "text", nil), agent.ErrChildRouteNotReady)
	a.HandleOutput(spawned(t, "no-address", "No address", nil))
	assert.ErrorIs(t, agenttest.SteerChildInput(steerer, "no-address", "text", nil), agent.ErrChildRouteNotReady)
	assert.Equal(t, agent.TurnState{}, steerer.ActiveChildTurnState("no-address"))
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
	assert.Error(t, agenttest.SteerChildInput(steerer, "owned", "", nil))
	assert.Error(t, agenttest.SteerChildInput(steerer, "owned", "text", []*leapmuxv1.Attachment{{Filename: "note.txt", Data: []byte("note")}}))
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), "_x.ai/subagent/message"))
}

func TestGrokChildMessageOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		result string
		want   error
		failed bool
	}{
		{name: "accepted", result: `{"result":{"kind":"accepted","messageId":"native-id"}}`},
		{name: "not active", result: `{"result":{"kind":"not_active"}}`, want: agent.ErrNoActiveTurn},
		{name: "rejected address", result: `{"result":{"kind":"rejected"}}`, want: agent.ErrChildIdentityRefused},
		{name: "unsupported content", result: `{"result":{"kind":"unsupported_content"}}`, failed: true},
		{name: "size limit", result: `{"result":{"kind":"limit","maxBytes":2,"observedBytes":3}}`, failed: true},
		{name: "admission uncertain", result: `{"result":{"kind":"admission_uncertain"}}`, want: agent.ErrDeliveryUncertain},
		{name: "not accepted before deadline", result: `{"result":{"kind":"not_accepted_before_deadline"}}`, failed: true},
		{name: "saturated", result: `{"result":{"kind":"saturated","maxInFlight":1}}`, failed: true},
		{name: "channel closed", result: `{"result":{"kind":"channel_closed"}}`, failed: true},
		{name: "extension error", result: `{"result":null,"error":"native refusal"}`, failed: true},
		{name: "missing result", result: `{}`, want: agent.ErrDeliveryUncertain},
		{name: "unknown outcome", result: `{"result":{"kind":"new_outcome"}}`, want: agent.ErrDeliveryUncertain},
		{name: "missing accepted ID", result: `{"result":{"kind":"accepted"}}`, want: agent.ErrDeliveryUncertain},
		{name: "invalid accepted ID", result: `{"result":{"kind":"accepted","messageId":7}}`, want: agent.ErrDeliveryUncertain},
		{name: "nonobject result", result: `[]`, want: agent.ErrDeliveryUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newGrokAgent(t, agent.Options{}, func(agenttest.RecordedRequest) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(tc.result)}
			})
			steerer, ok := any(a).(agent.ChildSteerer)
			require.True(t, ok)
			a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
			err := agenttest.SteerChildInput(steerer, "owned", "literal input", nil)
			switch {
			case tc.want != nil:
				assert.ErrorIs(t, err, tc.want)
			case tc.failed:
				assert.Error(t, err)
				assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
			default:
				assert.NoError(t, err)
			}
		})
	}
}

func TestGrokChildMessageMethodNotFoundIsUnsupported(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, func(agenttest.RecordedRequest) agenttest.RPCReply {
		return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32601,"message":"Method not found"}`)}
	})
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok)
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
	assert.ErrorIs(t, agenttest.SteerChildInput(steerer, "owned", "literal input", nil), agent.ErrChildOperationUnsupported)
}

func TestGrokChildMessageAddressReplacementAndContextClear(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == "_x.ai/subagent/message" {
			return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"accepted"}}`)}
		}
		return openingSession("replacement-root")(req)
	})
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok)
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.before"}))
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.after"}))
	require.NoError(t, agenttest.SteerChildInput(steerer, "owned", "first message", nil))
	sent := requestsFor(requests(), "_x.ai/subagent/message")
	require.Len(t, sent, 1)
	assert.Equal(t, "aa1.after", sent[0].Params["agentAddress"])
	_, err := a.ClearContext()
	require.NoError(t, err)
	assert.Equal(t, agent.TurnState{}, steerer.ActiveChildTurnState("owned"))
	assert.ErrorIs(t, agenttest.SteerChildInput(steerer, "owned", "old address", nil), agent.ErrChildRouteNotReady)
	syncPeer(t, a)
	assert.Len(t, requestsFor(requests(), "_x.ai/subagent/message"), 1, "context clear cannot revive the old child route")
}

func pauseGrokContextClearBeforeCleanup(t *testing.T, a *Agent) (func(), func()) {
	t.Helper()
	// Cleanup runs after t.Context is canceled, so the join keeps its own deadline.
	deadline, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
	t.Cleanup(cancel)
	entered, release := make(chan struct{}), make(chan struct{})
	cleanup := a.HooksForTest().ClearProviderState
	a.HooksForTest().ClearProviderState = func() {
		close(entered)
		<-release
		cleanup()
	}
	done := make(chan struct{})
	var clearErr error
	go func() {
		_, clearErr = a.ClearContext()
		close(done)
	}()
	unblock := sync.OnceFunc(func() { close(release) })
	wait := func() {
		t.Helper()
		unblock()
		select {
		case <-done:
			require.NoError(t, clearErr)
			return
		default:
		}
		select {
		case <-done:
			require.NoError(t, clearErr)
		case <-deadline.Done():
			t.Fatal("context clear did not finish")
		}
	}
	t.Cleanup(wait)
	select {
	case <-entered:
	case <-deadline.Done():
		t.Fatal("context clear did not reach provider cleanup")
	}
	return unblock, wait
}

func TestGrokChildRoutesRefuseTheOutgoingOwnerBeforeProviderCleanup(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == grokSubagentMessageMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"incorrect-owner"}}`)}
		}
		return openingSession("replacement-root")(request)
	})
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.outgoing"}))
	_, finish := pauseGrokContextClearBeforeCleanup(t, a)
	defer finish()
	require.Equal(t, "replacement-root", a.CurrentSessionID())
	assert.Equal(t, agent.TurnState{}, a.ActiveChildTurnState("owned"))
	assert.ErrorIs(t, agenttest.SendChildInput(a, "owned", agent.ChildInput{Content: "queued"}), agent.ErrChildRouteNotReady)
	assert.ErrorIs(t, agenttest.SteerChildInput(a, "owned", "steer", nil), agent.ErrChildRouteNotReady)
	assert.ErrorIs(t, a.InterruptChild("owned", agent.StopContext{}), agent.ErrChildRouteNotReady)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), grokSubagentMessageMethod))
	assert.Empty(t, requestsFor(requests(), grokSubagentCancelMethod))
}

func TestGrokReplacementChildNotificationSurvivesProviderCleanup(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == grokSubagentMessageMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"new-owner"}}`)}
		}
		return openingSession("replacement-root")(request)
	})
	_, finish := pauseGrokContextClearBeforeCleanup(t, a)
	a.HandleOutput(notification(t, "replacement-root", map[string]any{
		"sessionUpdate": grokUpdateSubagentSpawned,
		"subagent_id":   "replacement-child",
		"description":   "Replacement child",
		"agentAddress":  "aa1.replacement",
	}))
	finish()
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, a.ActiveChildTurnState("replacement-child"))
	require.NoError(t, agenttest.SteerChildInput(a, "replacement-child", "new input", nil))
	sent := requestsFor(requests(), grokSubagentMessageMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, "replacement-root", sent[0].Params["sessionId"])
	assert.Equal(t, "aa1.replacement", sent[0].Params["agentAddress"])
}

func TestGrokRepeatedSessionIDRefusesTheClearAndPreservesItsChild(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == grokSubagentMessageMethod {
			return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"retained-child"}}`)}
		}
		return openingSession(grokTestSession)(request)
	})
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.retained"}))
	_, err := a.ClearContext()
	require.ErrorContains(t, err, "current session ID")
	assert.Equal(t, grokTestSession, a.CurrentSessionID())
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, a.ActiveChildTurnState("owned"))
	require.NoError(t, agenttest.SteerChildInput(a, "owned", "still owned", nil))
	sent := requestsFor(requests(), grokSubagentMessageMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, grokTestSession, sent[0].Params["sessionId"])
	assert.Equal(t, "aa1.retained", sent[0].Params["agentAddress"])
}

func TestGrokClearRejectsAnIDAnnouncedByOutgoingBufferedChildMetadata(t *testing.T) {
	t.Parallel()
	var subject atomic.Pointer[Agent]
	childFrame := spawned(t, "announced-child", "Announced child", map[string]any{
		"child_session_id": "collision", "agentAddress": "aa1.announced",
	})
	a, _, _ := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == acp.MethodSessionNew {
			current := subject.Load()
			if current == nil {
				return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"the test provider is unavailable"}`)}
			}
			current.HandleOutput(childFrame)
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"collision"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	subject.Store(a)
	_, err := a.ClearContext()
	require.ErrorContains(t, err, "existing session ID")
	assert.Equal(t, grokTestSession, a.CurrentSessionID())
	assert.True(t, a.ServesSession("collision"), "the accepted outgoing child's native identity remains a child")
	assert.Equal(t, agent.TurnState{Active: true, Steerable: true}, a.ActiveChildTurnState("announced-child"))
}

func TestGrokChildMessageRequiresALiveRootSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		invalidate func(*Agent)
	}{
		{name: "missing root session", invalidate: func(a *Agent) { a.SetSessionIDForTest("") }},
		{name: "stopped process", invalidate: func(a *Agent) { a.SetStoppedForTest(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newGrokAgent(t, agent.Options{}, func(agenttest.RecordedRequest) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"invalid-owner"}}`)}
			})
			steerer, ok := any(a).(agent.ChildSteerer)
			require.True(t, ok)
			a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
			tc.invalidate(a)
			assert.Equal(t, agent.TurnState{}, steerer.ActiveChildTurnState("owned"))
			err := agenttest.SendChildInput(steerer, "owned", agent.ChildInput{Content: "queued input"})
			assert.Error(t, err)
			assert.NotErrorIs(t, err, agent.ErrAgentBusy)
			assert.Error(t, agenttest.SteerChildInput(steerer, "owned", "literal input", nil))
			assert.Empty(t, requestsFor(requests(), "_x.ai/subagent/message"))
		})
	}
}

func TestGrokChildMessageTransportLossStaysUncertainAfterTheWrite(t *testing.T) {
	t.Parallel()
	entered, release := make(chan struct{}), make(chan struct{})
	a, _, requests := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == "_x.ai/subagent/message" {
			close(entered)
			<-release
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"late"}}`)}
	})
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.SetContextForTest(ctx)
	steerer, ok := any(a).(agent.ChildSteerer)
	require.True(t, ok)
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
	done := make(chan error, 1)
	go func() { done <- agenttest.SteerChildInput(steerer, "owned", "literal input", nil) }()
	deadline := testutil.DeadlineContext(t)
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the message returned before reaching the native peer: %v", err)
	case <-deadline.Done():
		t.Fatal("the message did not reach the native peer")
	}
	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	case <-deadline.Done():
		t.Fatal("the message did not settle after transport cancellation")
	}
	assert.Len(t, requestsFor(requests(), "_x.ai/subagent/message"), 1)
}

func TestGrokWorkflowRunKeepsOneGroupedRow(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	workflow := func(status string, extra map[string]any) []byte {
		update := map[string]any{
			"sessionUpdate": "workflow_updated", "run_id": "run-1", "name": "deep-research",
			"objective": "Compare the caches", "status": status, "current_phase": "Gather",
			"active_agents": 2,
		}
		for key, value := range extra {
			update[key] = value
		}
		return notification(t, grokTestSession, update)
	}

	a.HandleOutput(workflow("active", nil))
	row, ok := sink.BackgroundTask("workflow:run-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.KindWorkflow, row.Kind)
	assert.Equal(t, "deep-research: Compare the caches", row.Title)
	assert.Equal(t, "run-1", row.GroupKey)
	assert.Equal(t, "deep-research", row.GroupLabel)
	assert.Equal(t, "Gather · 2 agents running", row.ActiveForm)
	assert.Equal(t, bgtask.StatusRunning, row.Status)

	// An agent of the run joins the run's group.
	a.HandleOutput(spawned(t, "wf-agent-1", "researcher", map[string]any{"workflow_run_id": "run-1"}))
	agentRow, ok := sink.BackgroundTask("wf-agent-1")
	require.True(t, ok)
	assert.Equal(t, "run-1", agentRow.GroupKey)
	assert.Equal(t, "deep-research", agentRow.GroupLabel)

	a.HandleOutput(workflow("infra_paused", map[string]any{"pause_message": "Rate limited"}))
	row, _ = sink.BackgroundTask("workflow:run-1")
	assert.Equal(t, bgtask.StatusPaused, row.Status, "a paused run stays paused until it resumes")
	assert.Equal(t, "infra paused: Rate limited", row.ActiveForm)

	a.HandleOutput(workflow("complete", nil))
	row, _ = sink.BackgroundTask("workflow:run-1")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// subagentReports returns the report notifications of one transcript.
func subagentReports(sink *agenttest.Sink) []map[string]any {
	var reports []map[string]any
	for _, notification := range sink.LeapMuxNotifications() {
		if notification["type"] == "subagent_report" {
			reports = append(reports, notification)
		}
	}
	return reports
}

// A completed run states its result summary, which is the report of the run: a
// `/deep-research` run ends with its findings there. The row of a run has no
// transcript of its own, so the report reaches the transcript of the agent that
// started the run, once however often Grok repeats the final update.
func TestGrokWorkflowRunReportsItsResultSummary(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	workflow := func(status, summary string) []byte {
		update := map[string]any{
			"sessionUpdate": "workflow_updated", "run_id": "run-1", "name": "deep-research",
			"objective": "Compare the caches", "status": status,
		}
		if summary != "" {
			update["result_summary"] = summary
		}
		return notification(t, grokTestSession, update)
	}

	a.HandleOutput(workflow("active", ""))
	assert.Empty(t, subagentReports(&sink.Sink), "a running run reports nothing")
	a.HandleOutput(workflow("complete", "The cache wins.\n\n_Full report: /w/report.md_"))
	a.HandleOutput(workflow("complete", "The cache wins.\n\n_Full report: /w/report.md_"))

	reports := subagentReports(&sink.Sink)
	require.Len(t, reports, 1)
	assert.Equal(t, "The cache wins.\n\n_Full report: /w/report.md_", reports[0]["text"])
	assert.Equal(t, "deep-research: Compare the caches", reports[0]["label"])
	assert.Equal(t, bgtask.StatusWire(bgtask.StatusSucceeded), reports[0]["status"])
	row, _ := sink.BackgroundTask("workflow:run-1")
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// A run that ended without completing states no result, and a completed run
// with an empty summary has nothing to report.
func TestGrokWorkflowRunWithoutASummaryReportsNothing(t *testing.T) {
	t.Parallel()
	for _, update := range []map[string]any{
		{"status": "failed", "result_summary": "partial"},
		{"status": "complete", "result_summary": "  "},
		{"status": "complete"},
	} {
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		update["sessionUpdate"] = "workflow_updated"
		update["run_id"] = "run-1"
		update["name"] = "deep-research"
		a.HandleOutput(notification(t, grokTestSession, update))
		assert.Empty(t, subagentReports(&sink.Sink), "%v", update)
	}
}

// A context clear ends the rows that the outgoing session opened: a subagent
// that runs in the background, a background command and a workflow run. Grok
// reports their ends under the retired session, which the base no longer
// reads, so nothing else would end them.
func TestGrokClearContextEndsTheRowsOfTheOutgoingSession(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, openingSession("session-2"))
	a.HandleOutput(spawned(t, "sub-background", "Watcher", nil))
	a.HandleOutput(frame(t, map[string]any{
		"method": grokTaskBackgroundedMethod,
		"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
			"sessionUpdate": "task_backgrounded", "task_id": "t7", "command": "npm run dev",
		}},
	}))
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "workflow_updated", "run_id": "run-1", "name": "deep-research", "status": "active",
	}))

	_, err := a.ClearContext()
	require.NoError(t, err)

	for _, rowKey := range []string{"sub-background", "task:t7", "workflow:run-1"} {
		row, ok := sink.BackgroundTask(rowKey)
		require.True(t, ok, rowKey)
		assert.Equal(t, bgtask.StatusStopped, row.Status, rowKey)
	}
}

func TestGrokWorkflowStatusMapping(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]bgtask.Status{
		"active": bgtask.StatusRunning, "user_paused": bgtask.StatusPaused,
		"back_off_paused": bgtask.StatusPaused, "no_progress_paused": bgtask.StatusPaused,
		"infra_paused": bgtask.StatusPaused, "blocked": bgtask.StatusPaused,
		"budget_limited": bgtask.StatusPaused, "complete": bgtask.StatusSucceeded,
		"failed": bgtask.StatusFailed, "cancelled": bgtask.StatusStopped, "interrupted": bgtask.StatusStopped,
	} {
		assert.Equal(t, want, grokWorkflowStatus(status), status)
	}
	assert.Equal(t, "", grokWorkflowActivity("active", "", "", 0))
	assert.Equal(t, "blocked", grokWorkflowActivity("blocked", "Gather", "", 1))
	assert.Equal(t, "user paused: Waiting for you", grokWorkflowActivity("user_paused", "Gather", " Waiting for you ", 2),
		"a pause states its reason, not the phase")
	assert.Equal(t, "budget limited", grokWorkflowActivity("budget_limited", "", "  ", 0))
	assert.Equal(t, "Gather", grokWorkflowActivity("active", " Gather ", "", 0))
	assert.Equal(t, "3 agents running", grokWorkflowActivity("active", "", "", 3))
	assert.Equal(t, "", grokWorkflowActivity("active", "", "", -1), "a negative count states no agents")
}

func TestGrokUnknownWorkflowStatusKeepsTheRowOpenWithoutAReport(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"", "finished", "future"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.HandleOutput(notification(t, grokTestSession, map[string]any{
				"sessionUpdate": "workflow_updated", "run_id": "unknown-run", "name": "Native workflow",
				"status": status, "result_summary": "A result does not prove completion", "pause_message": "A message does not prove failure",
			}))
			row, present := sink.BackgroundTask("workflow:unknown-run")
			require.True(t, present)
			assert.Equal(t, bgtask.StatusRunning, row.Status)
			assert.True(t, row.EndedAt.IsZero())
			assert.Empty(t, subagentReports(&sink.Sink))
		})
	}
}

func TestGrokBackgroundCommandRows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		snapshot map[string]any
		want     bgtask.Status
	}{
		{name: "success", snapshot: map[string]any{"task_id": "t1", "exit_code": 0, "completed": true}, want: bgtask.StatusSucceeded},
		{name: "failure", snapshot: map[string]any{"task_id": "t1", "exit_code": 2, "completed": true}, want: bgtask.StatusFailed},
		{name: "killed", snapshot: map[string]any{"task_id": "t1", "explicitly_killed": true}, want: bgtask.StatusStopped},
		{name: "signal", snapshot: map[string]any{"task_id": "t1", "signal": "SIGTERM"}, want: bgtask.StatusStopped},
		{name: "numeric id", snapshot: map[string]any{"task_id": 1, "exit_code": 0}, want: bgtask.StatusSucceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			backgroundID := "t1"
			if tc.name == "numeric id" {
				backgroundID = "1"
			}
			a.HandleOutput(frame(t, map[string]any{
				"method": grokTaskBackgroundedMethod,
				"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
					"sessionUpdate": "task_backgrounded", "tool_call_id": "call_1", "task_id": tc.snapshot["task_id"],
					"command": "npm test", "cwd": "/w", "output_file": "/tmp/out",
				}},
			}))
			row, ok := sink.BackgroundTask("task:" + backgroundID)
			require.True(t, ok)
			assert.Equal(t, bgtask.KindShell, row.Kind)
			assert.Equal(t, "npm test", row.Title)
			assert.True(t, row.TitleIsCommand)
			assert.Equal(t, bgtask.StatusRunning, row.Status)

			a.HandleOutput(frame(t, map[string]any{
				"method": grokTaskCompletedMethod,
				"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
					"sessionUpdate": "task_completed", "task_snapshot": tc.snapshot,
				}},
			}))
			row, _ = sink.BackgroundTask("task:" + backgroundID)
			assert.Equal(t, tc.want, row.Status)
		})
	}
}

func TestGrokBackgroundCommandPrefersItsDescription(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(frame(t, map[string]any{
		"method": grokTaskBackgroundedMethod,
		"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
			"sessionUpdate": "task_backgrounded", "task_id": "t2", "command": "npm run dev", "description": "Dev server",
		}},
	}))
	row, ok := sink.BackgroundTask("task:t2")
	require.True(t, ok)
	assert.Equal(t, "Dev server", row.Title)
	assert.False(t, row.TitleIsCommand)
}

func TestGrokBackgroundCommandWithoutAnIDWritesNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(frame(t, map[string]any{
		"method": grokTaskBackgroundedMethod,
		"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{"sessionUpdate": "task_backgrounded", "command": "x"}},
	}))
	a.HandleOutput(frame(t, map[string]any{
		"method": grokTaskCompletedMethod,
		"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{"sessionUpdate": "task_completed", "task_snapshot": map[string]any{}}},
	}))
	assert.Empty(t, sink.BackgroundTasks())
}

func TestGrokClearDropsTheChildLinks(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{Options: map[string]string{contracts.GrokOptionApprovalMode: contracts.GrokApprovalModeAuto}}, nil)
	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "go", false))
	a.HandleOutput(spawned(t, "sub-1", "List files", nil))
	a.HandleOutput(spawnCall(t, "call_3_0", "Still pending", "go", false))
	a.HandleOutput(frame(t, map[string]any{
		"id": 9, "method": contracts.GrokMethodAskUserQuestion,
		"params": map[string]any{"sessionId": grokTestSession, "toolCallId": "call_q", "questions": []any{}},
	}))
	ownPromptID(t, a)
	a.HandleOutput(queueChanged(t, grokTestSession, "goal-round-1"))
	require.Equal(t, "call_2_0", a.childRowForSession("sub-1"))

	a.clearProviderState()

	assert.Empty(t, a.childRowForSession("sub-1"))
	assert.ErrorIs(t, a.InterruptChild("call_2_0", agent.StopContext{}), agent.ErrChildRouteNotReady)
	a.stateMu.Lock()
	assert.Equal(t, childState{}, a.children, "no link of the old session stays")
	assert.Empty(t, a.controls.byToolCall, "no request of the old session stays")
	assert.Equal(t, turnState{}, a.turns, "no prompt of the old session stays")
	assert.Equal(t, contracts.GrokApprovalModeAuto, a.approval.current, "the approval mode belongs to the process and stays")
	a.stateMu.Unlock()
}

// A subagent whose child session has an id of its own is still one child: its
// updates reach the child's transcript, and the end of a turn in that session
// stores the text that the turn assembled.
func TestGrokSubagentWithASeparateChildSessionEndsItsTurns(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "go", false))
	task, ok := sink.BackgroundTask("call_2_0")
	require.True(t, ok)
	child := sink.Child(task.ChildAgentID)

	a.HandleOutput(spawned(t, "sub-1", "List files", map[string]any{"child_session_id": "child-session-1"}))
	a.HandleOutput(childChunk(t, "child-session-1", "Listing now."))
	a.HandleOutput(childTurnCompleted(t, "child-session-1"))

	assert.Equal(t, []string{"Listing now."}, childTexts(t, child), "the turn end stores the child's text")
	require.NoError(t, a.InterruptChild("call_2_0", agent.StopContext{}), "the row still reaches the subagent under its own id")
}

func TestGrokChildStateLinkReplacesAnEarlierLink(t *testing.T) {
	t.Parallel()
	var children childState
	_, ok := children.unlink("never")
	assert.False(t, ok, "an unknown subagent unlinks nothing")

	children.link("sub-1", linkedSubagent{rowKey: "row-a", childSession: "session-a"})
	children.link("sub-1", linkedSubagent{rowKey: "row-b", childSession: "session-b"})
	assert.Equal(t, map[string]string{"row-b": "sub-1"}, children.subagentByRow, "no reverse entry of the replaced link stays")
	assert.Equal(t, map[string]string{"session-b": "sub-1"}, children.subagentBySession)

	linked, ok := children.unlink("sub-1")
	require.True(t, ok)
	assert.Equal(t, linkedSubagent{rowKey: "row-b", childSession: "session-b"}, linked)
	assert.Empty(t, children.subagents)
	assert.Empty(t, children.subagentByRow)
	assert.Empty(t, children.subagentBySession)
}

func TestGrokSpawnWithNoDescriptionTakesAFallbackTitle(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_1", "  ", "go", false))
	row, ok := sink.BackgroundTask("call_1")
	require.True(t, ok)
	assert.Equal(t, "Grok subagent", row.Title)

	// A tool call of another tool, or with no tool identity, opens no row.
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "call_2", "title": "read_file", "_meta": grokToolMetaFixture("read_file"),
	}))
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "call_3", "title": "spawn_subagent", "_meta": map[string]any{"x.ai/tool": map[string]any{"kind": "task"}},
	}))
	assert.Len(t, sink.BackgroundTasks(), 1)
}

// A blocking spawn whose call failed closes its row, and it waits for no child
// any more: a later child with the same description takes a row of its own.
func TestGrokFailedBlockingSpawnClosesItsRow(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_2_0", "List files", "go", false))
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "call_2_0", "status": "failed",
	}))
	row, ok := sink.BackgroundTask("call_2_0")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, row.Status)

	a.HandleOutput(spawned(t, "sub-late", "List files", nil))
	_, own := sink.BackgroundTask("sub-late")
	assert.True(t, own, "the failed spawn no longer claims a child")
}

// A background spawn can state its subagent id in its content alone.
func TestGrokBackgroundSpawnReadsTheIDFromItsContent(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_8_0", "Say done", "BGCHILD: say done.", true))
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "call_8_0", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Subagent started in background.\nsubagent_id: bg-1\n"}}},
	}))
	task, _ := sink.BackgroundTask("call_8_0")
	assert.Equal(t, bgtask.StatusRunning, task.Status)

	a.HandleOutput(spawned(t, "bg-1", "A description that differs", nil))
	_, extra := sink.BackgroundTask("bg-1")
	assert.False(t, extra, "the id links the child, whatever its description states")
	a.HandleOutput(finished(t, "bg-1", "completed", "Done."))
	task, _ = sink.BackgroundTask("call_8_0")
	assert.Equal(t, bgtask.StatusSucceeded, task.Status)
}

// An agent of a workflow run belongs to the run, never to a blocking spawn of
// the parent with the same description.
func TestGrokWorkflowAgentNeverTakesAPendingSpawn(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawnCall(t, "call_1", "researcher", "go", false))

	a.HandleOutput(spawned(t, "wf-agent-1", "researcher", map[string]any{"workflow_run_id": "run-1"}))
	agentRow, ok := sink.BackgroundTask("wf-agent-1")
	require.True(t, ok, "the workflow agent takes a row of its own")
	assert.Equal(t, "run-1", agentRow.GroupKey)

	a.HandleOutput(spawned(t, "sub-1", "researcher", nil))
	_, extra := sink.BackgroundTask("sub-1")
	assert.False(t, extra, "the spawn still waits for its own child")
	assert.Equal(t, "call_1", a.childRowForSession("sub-1"))
}

func TestGrokSubagentFinishedReportsTheError(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(spawned(t, "sub-1", "helper", nil))
	task, _ := sink.BackgroundTask("sub-1")
	child := sink.Child(task.ChildAgentID)

	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "subagent_finished", "subagent_id": "sub-1", "status": "failed", "error": "rate limited",
	}))

	task, _ = sink.BackgroundTask("sub-1")
	assert.Equal(t, bgtask.StatusFailed, task.Status)
	assert.Equal(t, []string{"rate limited"}, reportTexts(child), "a child with no output reports its error")
}

// A child that states no session of its own runs in the session of its id, and
// a child that states no description takes its type as the title.
func TestGrokSubagentSpawnedWithoutASessionOrADescription(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "subagent_spawned", "subagent_id": "sub-x", "subagent_type": "explore",
	}))
	task, ok := sink.BackgroundTask("sub-x")
	require.True(t, ok)
	assert.Equal(t, "explore", task.Title)

	a.HandleOutput(childChunk(t, "sub-x", "Exploring."))
	a.HandleOutput(childTurnCompleted(t, "sub-x"))
	assert.Equal(t, []string{"Exploring."}, childTexts(t, sink.Child(task.ChildAgentID)))
}

func TestGrokUnreadableSubagentNotificationsChangeNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	for _, update := range []map[string]any{
		{"sessionUpdate": "subagent_spawned", "description": "no id"},
		{"sessionUpdate": "subagent_spawned", "subagent_id": 7},
		{"sessionUpdate": "subagent_finished", "status": "completed"},
		{"sessionUpdate": "workflow_updated", "name": "no run id", "status": "active"},
		{"sessionUpdate": "workflow_updated", "run_id": 7},
		{"sessionUpdate": "task_backgrounded", "task_id": true, "command": "x"},
		{"sessionUpdate": "task_completed", "task_snapshot": "text"},
	} {
		a.HandleOutput(notification(t, grokTestSession, update))
	}
	assert.Empty(t, sink.BackgroundTasks())
}

func TestGrokTaskID(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`"t1"`: "t1", `1`: "1", `1.5`: "1.5", `12345678901234567890`: "12345678901234567890",
		`true`: "", `{}`: "", `null`: "", ``: "",
	} {
		assert.Equal(t, want, grokTaskID(json.RawMessage(raw)), raw)
	}
}

func TestGrokBackgroundCommandTakesTheMonitorDescription(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(frame(t, map[string]any{
		"method": grokTaskBackgroundedMethod,
		"params": map[string]any{"sessionId": grokTestSession, "update": map[string]any{
			"sessionUpdate": "task_backgrounded", "task_id": "t3", "command": "tail -f log", "monitor_description": "Watch the log",
		}},
	}))
	row, ok := sink.BackgroundTask("task:t3")
	require.True(t, ok)
	assert.Equal(t, "Watch the log", row.Title)
	assert.False(t, row.TitleIsCommand)
}

func TestGrokWorkflowRunWithNoNameOrObjective(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.HandleOutput(notification(t, grokTestSession, map[string]any{
		"sessionUpdate": "workflow_updated", "run_id": "run-2", "name": "  ", "objective": " ", "status": "active",
	}))
	row, ok := sink.BackgroundTask("workflow:run-2")
	require.True(t, ok)
	assert.Equal(t, "Workflow", row.Title)
	assert.Equal(t, "Workflow", row.GroupLabel)
	assert.Empty(t, row.ActiveForm)
}

func TestGrokEmptyDescriptionSpawnLinksCorrectly(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)

	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "call-plain", "title": "spawn_subagent",
		"rawInput": map[string]any{"prompt": "first", "description": ""},
		"_meta":    grokToolMetaFixture("spawn_subagent"),
	}))
	a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "call-explore", "title": "spawn_subagent",
		"rawInput": map[string]any{"prompt": "second", "description": "", "subagent_type": "explore"},
		"_meta":    grokToolMetaFixture("spawn_subagent"),
	}))

	// Matching subagent_type claims call-explore before the older plain empty-description spawn.
	a.HandleOutput(spawned(t, "sub-explore", "", map[string]any{"subagent_type": "explore"}))
	assert.Equal(t, "call-explore", a.childRowForSession("sub-explore"))
	_, extra := sink.BackgroundTask("sub-explore")
	assert.False(t, extra)

	// Unmatched subagent_type falls back to the oldest remaining empty-description spawn.
	a.HandleOutput(spawned(t, "sub-plain", "", map[string]any{"subagent_type": "general-purpose"}))
	assert.Equal(t, "call-plain", a.childRowForSession("sub-plain"))
	_, extra = sink.BackgroundTask("sub-plain")
	assert.False(t, extra)

	a.HandleOutput(finished(t, "sub-explore", "completed", "Found it."))
	a.HandleOutput(finished(t, "sub-plain", "completed", "Done."))
	rowExplore, ok := sink.BackgroundTask("call-explore")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, rowExplore.Status)
	rowPlain, ok := sink.BackgroundTask("call-plain")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, rowPlain.Status)
}

func TestGrokBackgroundSpawnFinishedBeforeSpawnedAndEarlyFinish(t *testing.T) {
	t.Parallel()
	t.Run("finished resolves backgroundSpawns without subagent_spawned", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(spawnCall(t, "call-bg-1", "Background job", "work", true))
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call-bg-1", "status": "completed",
			"rawOutput": map[string]any{"type": "Text", "text": "Subagent started in background.\nsubagent_id: bg-1\n"},
		}))
		a.HandleOutput(finished(t, "bg-1", "completed", "All done."))

		row, ok := sink.BackgroundTask("call-bg-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
		_, extra := sink.BackgroundTask("bg-1")
		assert.False(t, extra)

		// A delayed Job 1 subagent_spawned without wake_origin must not revive the settled row.
		a.HandleOutput(spawned(t, "bg-1", "Background job", nil))
		row, _ = sink.BackgroundTask("call-bg-1")
		assert.Equal(t, bgtask.StatusSucceeded, row.Status, "delayed Job 1 subagent_spawned after backgroundSpawns finish must not revive")
		assert.Empty(t, sink.RevivedTasks())
	})

	t.Run("early finish before background tool_call_update settles on arrival", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(spawnCall(t, "call-bg-2", "Fast background job", "work", true))
		a.HandleOutput(finished(t, "bg-2", "failed", "fast boom"))
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call-bg-2", "status": "completed",
			"rawOutput": map[string]any{"type": "Text", "text": "Subagent started in background.\nsubagent_id: bg-2\n"},
		}))

		row, ok := sink.BackgroundTask("call-bg-2")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusFailed, row.Status)
		_, extra := sink.BackgroundTask("bg-2")
		assert.False(t, extra)
		assert.Equal(t, []string{"fast boom"}, reportTexts(sink.Child(row.ChildAgentID)))

		// A delayed Job 1 subagent_spawned without wake_origin must not revive the settled row.
		a.HandleOutput(spawned(t, "bg-2", "Fast background job", nil))
		row, _ = sink.BackgroundTask("call-bg-2")
		assert.Equal(t, bgtask.StatusFailed, row.Status)
		assert.Empty(t, sink.RevivedTasks())
	})

	t.Run("early finish before subagent_spawned settles on arrival", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(finished(t, "early-sub", "completed", "instant"))
		a.HandleOutput(spawned(t, "early-sub", "Instant worker", nil))

		row, ok := sink.BackgroundTask("early-sub")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
		assert.Equal(t, []string{"instant"}, reportTexts(sink.Child(row.ChildAgentID)))
	})
}

func TestGrokInterruptChildInspectsCancelReply(t *testing.T) {
	t.Parallel()
	t.Run("empty reply marks interrupted", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.HandleOutput(spawned(t, "sub-1", "worker", nil))
		require.NoError(t, a.InterruptChild("sub-1", agent.StopContext{}))
		a.HandleOutput(finished(t, "sub-1", "cancelled", ""))

		row, ok := sink.BackgroundTask("sub-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusInterrupted, row.Status)
	})

	t.Run("already_finished skips markInterrupted", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
			if req.Method == grokSubagentCancelMethod {
				return agenttest.RPCReply{Result: json.RawMessage(`{"cancelled":false,"status":"already_finished"}`)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.HandleOutput(spawned(t, "sub-1", "worker", nil))
		require.NoError(t, a.InterruptChild("sub-1", agent.StopContext{}))
		a.HandleOutput(finished(t, "sub-1", "cancelled", ""))

		row, ok := sink.BackgroundTask("sub-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusStopped, row.Status)
	})

	t.Run("not_found closes tracked row as stopped", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
			if req.Method == grokSubagentCancelMethod {
				return agenttest.RPCReply{Result: json.RawMessage(`{"cancelled":false,"reason":"not_found"}`)}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		})
		a.HandleOutput(spawned(t, "sub-1", "worker", nil))
		require.NoError(t, a.InterruptChild("sub-1", agent.StopContext{}))

		row, ok := sink.BackgroundTask("sub-1")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusStopped, row.Status)
		assert.ErrorIs(t, a.InterruptChild("sub-1", agent.StopContext{}), agent.ErrChildRouteNotReady)
	})
}

func TestGrokSpawnToolAliasesOpenRows(t *testing.T) {
	t.Parallel()
	for _, toolName := range []string{"task", "Task", "Agent"} {
		t.Run(toolName, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
			a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": "call-" + toolName, "title": toolName,
				"rawInput": map[string]any{"prompt": "Inspect", "description": "Inspect code"},
				"_meta":    grokToolMetaFixture(toolName),
			}))
			row, ok := sink.BackgroundTask("call-" + toolName)
			require.True(t, ok)
			assert.Equal(t, bgtask.StatusRunning, row.Status)

			a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
				"sessionUpdate": "tool_call_update", "toolCallId": "call-" + toolName, "status": "completed",
				"rawOutput": map[string]any{"type": "SubagentCompleted", "output": "Done.", "subagent_id": "sub-" + toolName},
			}))
			row, _ = sink.BackgroundTask("call-" + toolName)
			assert.Equal(t, bgtask.StatusSucceeded, row.Status)
		})
	}
}

func TestGrokWakeOriginAndWorkflowRevival(t *testing.T) {
	t.Parallel()
	t.Run("wake_origin revives finished subagent and reattaches child session", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(spawnCall(t, "call-wake", "Helper", "Job 1", false))
		a.HandleOutput(spawned(t, "sub-wake", "Helper", map[string]any{"child_session_id": "child-s1"}))
		task, ok := sink.BackgroundTask("call-wake")
		require.True(t, ok)
		child := sink.Child(task.ChildAgentID)

		a.HandleOutput(childChunk(t, "child-s1", "First answer."))
		a.HandleOutput(childTurnCompleted(t, "child-s1"))
		a.HandleOutput(finished(t, "sub-wake", "completed", "Job 1 done."))
		task, _ = sink.BackgroundTask("call-wake")
		assert.Equal(t, bgtask.StatusSucceeded, task.Status)

		// Job 2 wakes the finished subagent under a new child session.
		a.HandleOutput(spawned(t, "sub-wake", "Helper", map[string]any{
			"child_session_id": "child-s2",
			"wake_origin":      "user_message",
		}))
		assert.Equal(t, []string{"call-wake"}, sink.RevivedTasks())
		task, _ = sink.BackgroundTask("call-wake")
		assert.Equal(t, bgtask.StatusRunning, task.Status)
		_, extra := sink.BackgroundTask("sub-wake")
		assert.False(t, extra)

		a.HandleOutput(childChunk(t, "child-s2", "Second answer."))
		a.HandleOutput(childTurnCompleted(t, "child-s2"))
		assert.Equal(t, []string{"First answer.", "Second answer."}, childTexts(t, child))

		a.HandleOutput(finished(t, "sub-wake", "failed", "Job 2 failed."))
		task, _ = sink.BackgroundTask("call-wake")
		assert.Equal(t, bgtask.StatusFailed, task.Status)
		assert.Equal(t, []string{"Job 1 done.", "Job 2 failed."}, reportTexts(child), "Job 2 report must persist under a distinct ReportID")
	})

	t.Run("empty spawned description matches pending spawn whose description equals subagent_type", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call-type-desc", "title": "spawn_subagent",
			"rawInput": map[string]any{"prompt": "inspect", "description": "explore"},
			"_meta":    grokToolMetaFixture("spawn_subagent"),
		}))

		a.HandleOutput(spawned(t, "sub-explore-match", "", map[string]any{"subagent_type": "explore"}))
		assert.Equal(t, "call-type-desc", a.childRowForSession("sub-explore-match"))
		_, extra := sink.BackgroundTask("sub-explore-match")
		assert.False(t, extra, "spawned with empty description must link pending spawn whose description equals subagent_type")
	})

	t.Run("already-final spawn tool_call does not leak pending or spawnTools entries", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call-done", "title": "spawn_subagent",
			"status":   "completed",
			"rawInput": map[string]any{"prompt": "done", "description": "Helper"},
			"_meta":    grokToolMetaFixture("spawn_subagent"),
		}))
		a.stateMu.Lock()
		assert.Empty(t, a.children.spawnTools, "final tool_call must not insert into spawnTools")
		assert.Empty(t, a.children.pending, "final tool_call must not insert into pending")
		a.stateMu.Unlock()

		// A later subagent_spawned with the same description must open its own row rather than linking to call-done.
		a.HandleOutput(spawned(t, "sub-fresh", "Helper", nil))
		assert.Equal(t, "sub-fresh", a.childRowForSession("sub-fresh"))
		row, ok := sink.BackgroundTask("sub-fresh")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)
	})

	t.Run("workflow revival transitions finished workflow back to running", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		workflow := func(status string, extra map[string]any) []byte {
			update := map[string]any{
				"sessionUpdate": "workflow_updated", "run_id": "wf-reuse", "name": "deep-research",
				"objective": "Compare options", "status": status,
			}
			for k, v := range extra {
				update[k] = v
			}
			return notification(t, grokTestSession, update)
		}

		a.HandleOutput(workflow("active", map[string]any{"current_phase": "Start"}))
		a.HandleOutput(workflow("failed", map[string]any{"pause_message": "transient error"}))
		row, ok := sink.BackgroundTask("workflow:wf-reuse")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusFailed, row.Status)

		a.HandleOutput(workflow("active", map[string]any{"current_phase": "Retry"}))
		assert.Equal(t, []string{"workflow:wf-reuse"}, sink.RevivedTasks())
		row, _ = sink.BackgroundTask("workflow:wf-reuse")
		assert.Equal(t, bgtask.StatusRunning, row.Status)

		a.HandleOutput(workflow("complete", map[string]any{"result_summary": "Recovered"}))
		row, _ = sink.BackgroundTask("workflow:wf-reuse")
		assert.Equal(t, bgtask.StatusSucceeded, row.Status)
	})

	t.Run("trailing background launch tool_call_update after early finish and spawn does not break subsequent wake revival", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(spawnCall(t, "call-bg-trail", "Worker", "Job 1.", true))
		// Out-of-order: subagent_finished arrives first, then initial subagent_spawned consumes it.
		a.HandleOutput(finished(t, "sub-trail", "completed", "Job 1 done."))
		a.HandleOutput(spawned(t, "sub-trail", "Worker", nil))
		row, ok := sink.BackgroundTask("call-bg-trail")
		require.True(t, ok)
		require.Equal(t, bgtask.StatusSucceeded, row.Status)

		// Trailing background launch tool_call_update arrives AFTER subagent already finished.
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call-bg-trail", "status": "completed",
			"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Subagent started in background.\nsubagent_id: sub-trail\n"}}},
		}))

		// A later wake must revive call-bg-trail and bump runSeq rather than silently staying finished.
		a.HandleOutput(spawned(t, "sub-trail", "Worker", map[string]any{"wake_origin": "user_message"}))
		assert.Equal(t, []string{"call-bg-trail"}, sink.RevivedTasks(), "wake after trailing launch update must revive the finished row")
		row, _ = sink.BackgroundTask("call-bg-trail")
		assert.Equal(t, bgtask.StatusRunning, row.Status)
	})

	t.Run("background launch update for already-active subagent does not poison backgroundSpawns or wake revival", func(t *testing.T) {
		t.Parallel()
		a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
		a.HandleOutput(spawnCall(t, "call-bg-active", "Worker", "Job 1.", true))
		a.HandleOutput(spawned(t, "sub-active", "Worker", nil))

		// Background launch tool_call_update arrives while sub-active is already active in children.subagents.
		a.HandleOutput(sessionUpdate(t, grokTestSession, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call-bg-active", "status": "completed",
			"rawOutput": map[string]any{
				"type": "Text",
				"text": "Subagent started in background.\nsubagent_id: sub-active\ndescription: Worker\n",
			},
		}))

		a.stateMu.Lock()
		_, recorded := a.children.backgroundSpawns["sub-active"]
		a.stateMu.Unlock()
		assert.False(t, recorded, "already-active subagent must not be recorded in backgroundSpawns")

		a.HandleOutput(finished(t, "sub-active", "completed", "Job 1 done."))
		row, ok := sink.BackgroundTask("call-bg-active")
		require.True(t, ok)
		require.Equal(t, bgtask.StatusSucceeded, row.Status)

		a.HandleOutput(spawned(t, "sub-active", "Worker", map[string]any{"wake_origin": "user_message"}))
		assert.Contains(t, sink.RevivedTasks(), "call-bg-active")
		row, ok = sink.BackgroundTask("call-bg-active")
		require.True(t, ok)
		assert.Equal(t, bgtask.StatusRunning, row.Status)
	})
}

type failOnceBindChildSink struct {
	agent.ProviderServices
	failedOnce *bool
}

func (s *failOnceBindChildSink) BindChildSessionID(sessionID string) error {
	if !*s.failedOnce {
		*s.failedOnce = true
		return assert.AnError
	}
	return s.ProviderServices.BindChildSessionID(sessionID)
}

type failOnceChildSpawnerSink struct {
	*agenttest.ControlSink
	failedOnce bool
}

func (s *failOnceChildSpawnerSink) ChildSink(childAgentID string) agent.ProviderServices {
	return &failOnceBindChildSink{
		ProviderServices: s.ControlSink.ChildSink(childAgentID),
		failedOnce:       &s.failedOnce,
	}
}

func TestGrokSteerChildRetriesTransientBindFailure(t *testing.T) {
	t.Parallel()
	a, baseSink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		return agenttest.RPCReply{Result: json.RawMessage(`{"result":{"kind":"accepted","messageId":"msg-retry"}}`)}
	})
	a.SetSinkForTest(agent.NewProviderServices(&failOnceChildSpawnerSink{ControlSink: baseSink}))

	a.HandleOutput(spawnCall(t, "spawn-retry", "Retry child", "Run task", true))
	// Initial BindAttachedChildSession fails transiently once inside handleSubagentSpawned.
	a.HandleOutput(spawned(t, "child-retry", "Retry child", map[string]any{"agentAddress": "aa1.retry"}))

	receipt, err := a.SteerChildInput("spawn-retry", agent.SteerRequest{InputID: "in-1", Content: "continue"})
	require.NoError(t, err)
	assert.Equal(t, "msg-retry", receipt.InputID)
}

func TestRestartChildRoute(t *testing.T) {
	t.Parallel()

	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	assert.False(t, a.ChildRouteReady("missing"))
	a.HandleOutput(spawned(t, "no-address", "No address", nil))
	assert.False(t, a.ChildRouteReady("no-address"))
	a.HandleOutput(spawned(t, "owned", "Owned child", map[string]any{"agentAddress": "aa1.owned"}))
	assert.True(t, a.ChildRouteReady("owned"))
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), "_x.ai/subagent/message"))

}
