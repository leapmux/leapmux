package acp

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
)

func TestACPClearContextEndsLiveCompaction(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	providerkit.PublishCompaction(a.sink, "auto")
	_, err := a.ClearContext("")
	require.NoError(t, err)
	value, found := sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
	require.True(t, found)
	assert.Nil(t, value, "a replay must not restore the previous context's compaction")
}

func TestACPChildIdentityRefusalPreservesIncompleteParentCompletion(t *testing.T) {
	t.Parallel()
	b, sink, child, services := newChildRefusalBase(t, "native-old")
	b.hooks.SubagentFromToolCall = func(tc ToolCallEnvelope) *SubagentObservation {
		return &SubagentObservation{
			RowKey: tc.ToolCallID, ChildAgentKey: tc.ToolCallID, ChildAgentSessionID: "native-new",
			Status: bgtask.StatusRunning, Spawns: true,
		}
	}
	before := child.Messages()
	b.HandleSessionUpdateForTest(sessionUpdate(t, "session-1", `{"sessionUpdate":"tool_call","toolCallId":"call-spawn","title":"spawn","status":"pending"}`))
	services.resetWrites()
	b.finishAllTurnOutput(agent.MessageCompletionInterrupted)
	assert.Equal(t, []agent.MessageCompletion{agent.MessageCompletionInterrupted}, closingRows(sink, "call-spawn"))
	assert.Empty(t, services.recordedWrites())
	assert.Equal(t, before, child.Messages())
	row, found := sink.BackgroundTask("call-spawn")
	require.True(t, found)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
}

func TestACPSessionRetirementPreservesAnIdentityRefusedChild(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	child := seedRefusalChild(t, &sink.Sink, "call-spawn", "native-old")
	services := &childRefusalServices{ProviderServices: agent.NewProviderServices(sink)}
	a.sink = services
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call-spawn", ChildAgentKey: "call-spawn", ChildAgentSessionID: "native-old", Status: bgtask.StatusRunning,
	})
	validateRefusalChild(&a.Base, "call-spawn", "native-new")
	before := child.Messages()
	row, found := sink.BackgroundTask("call-spawn")
	require.True(t, found)
	services.resetWrites()
	sessionID, err := a.ClearContext("")
	require.NoError(t, err)
	assert.Equal(t, "session-2", sessionID)
	assert.Empty(t, services.recordedWrites())
	after, found := sink.BackgroundTask("call-spawn")
	require.True(t, found)
	assert.Equal(t, row, after)
	assert.Equal(t, before, child.Messages())
	assert.False(t, a.FeedChildUpdate("call-spawn", childRefusalPlan(t, "Refused after replacement.")))
	validateRefusalChild(&a.Base, "call-spawn", "native-old")
	require.True(t, a.FeedChildUpdate("call-spawn", childRefusalPlan(t, "Validated after replacement.")))
	assert.Len(t, child.Messages(), len(before)+1)
}

func TestACPUnchangedOrFailedSessionReplacementKeepsChildIdentityRefusal(t *testing.T) {
	t.Parallel()
	for _, outcome := range []string{"same session", "failed replacement"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			a, _ := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
				if method == MethodSessionNew {
					if outcome == "failed replacement" {
						return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"Session creation refused."}`)}
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-1"}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			sink := &agenttest.ControlSink{}
			child := seedRefusalChild(t, &sink.Sink, "call-spawn", "native-old")
			services := &childRefusalServices{ProviderServices: agent.NewProviderServices(sink)}
			a.sink = services
			validateRefusalChild(&a.Base, "call-spawn", "native-new")
			before := child.Messages()
			_, err := a.ClearContext("")
			message := "current session ID"
			if outcome == "failed replacement" {
				message = "Session creation refused."
			}
			require.ErrorContains(t, err, message)
			assert.Equal(t, "session-1", a.CurrentSessionID())
			assert.False(t, a.FeedChildUpdate("call-spawn", childRefusalPlan(t, "Still refused.")))
			assert.Equal(t, before, child.Messages())
			validateRefusalChild(&a.Base, "call-spawn", "native-old")
			require.True(t, a.FeedChildUpdate("call-spawn", childRefusalPlan(t, "Restored unchanged session.")))
			assert.Len(t, child.Messages(), len(before)+1)
		})
	}
}

// newRetiringTestAgent returns the test agent over a peer whose session/new
// opens "session-2", with a sink that records control requests and rows.
func newRetiringTestAgent(t *testing.T) (*testAgent, *agenttest.ControlSink, func() []agenttest.RecordedRequest) {
	t.Helper()
	a, requests := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionNew {
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-2"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	return a, sink, requests
}

// syncTestPeer returns after the peer records every line that the agent writes before this call.
// The peer reads lines in order and answers this request only after recording each preceding line.
// A test for an absent line therefore cannot pass merely because the peer did not read that line yet.
func syncTestPeer(t *testing.T, a *testAgent) {
	t.Helper()
	_, err := a.SendRequest("test/sync", nil, 30*time.Second)
	require.NoError(t, err)
}

func TestACPCancelPrecedesControlWithdrawalWhenTheProviderRequiresIt(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"interrupt", "clear"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			a, sink, requests := newRetiringTestAgent(t)
			a.hooks.CancelBeforeControlWithdrawal = true
			a.promptActive = true
			a.HandleOutput(permissionRequest(t, 40, "session-1"))
			a.HandleOutput(elicitationRequest(t, 41, "session-1"))
			require.Len(t, sink.PublishedControls(), 2)
			if operation == "interrupt" {
				require.NoError(t, a.Interrupt(agent.StopContext{}))
			} else {
				_, err := a.ClearContext("")
				require.NoError(t, err)
			}
			syncTestPeer(t, a)
			lines := requests()
			cancel := indexOfMethod(lines, MethodSessionCancel)
			require.NotEqual(t, -1, cancel)
			for _, id := range []int{40, 41} {
				answer := indexOfAnswer(t, lines, id)
				require.NotEqual(t, -1, answer)
				assert.Less(t, cancel, answer, "cancel stops the model before the answer releases its control")
			}
			assert.ElementsMatch(t, []string{"jsonrpc:40", "jsonrpc:41"}, sink.CanceledControls())
			assert.Zero(t, a.OutstandingControlCountForTest())
		})
	}
}

// permissionRequest is a session/request_permission that sessionID raises. An
// empty sessionID leaves the field out.
func permissionRequest(t *testing.T, id int, sessionID string) []byte {
	t.Helper()
	params := map[string]any{"toolCall": map[string]any{"toolCallId": "call_permission"}}
	if sessionID != "" {
		params["sessionId"] = sessionID
	}
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": acpMethodSessionRequestPermission, "params": params})
	require.NoError(t, err)
	return frame
}

// elicitationRequest is an MCP elicitation that sessionID raises.
func elicitationRequest(t *testing.T, id int, sessionID string) []byte {
	t.Helper()
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "elicitation/create", "params": map[string]any{"sessionId": sessionID}})
	require.NoError(t, err)
	return frame
}

// indexOfMethod returns the position of the first recorded frame of method,
// or -1.
func indexOfMethod(requests []agenttest.RecordedRequest, method string) int {
	for i, request := range requests {
		if request.Method == method {
			return i
		}
	}
	return -1
}

// indexOfAnswer returns the position of the first response that the agent
// wrote for the request id, or -1.
func indexOfAnswer(t *testing.T, requests []agenttest.RecordedRequest, id int) int {
	t.Helper()
	for i, request := range requests {
		if request.Method != "" {
			continue
		}
		var frame struct {
			ID json.RawMessage `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(request.Raw), &frame))
		if string(frame.ID) == jsonNumber(id) {
			return i
		}
	}
	return -1
}

// jsonNumber spells an integer id as the wire carries it.
func jsonNumber(id int) string {
	encoded, err := json.Marshal(id)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// sessionIDsOf returns the sessionId of each recorded frame of method.
func sessionIDsOf(requests []agenttest.RecordedRequest, method string) []string {
	var out []string
	for _, request := range requests {
		if request.Method == method {
			sessionID, _ := request.Params["sessionId"].(string)
			out = append(out, sessionID)
		}
	}
	return out
}

// A context clear abandons the outgoing session, whose turn can wait on a control request that no reader can answer.
// Complete these operations before opening the new session:
//   - Answer each such request.
//   - Retire its card.
//   - Cancel the turn.
//
// Otherwise the old turn remains blocked until a later stop of the new session answers its request.
// That answer would let the old turn continue without a visible transcript.
func TestACPClearContextReleasesTheOutgoingTurnBeforeTheNewSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	a.promptActive = true
	a.HandleOutput(permissionRequest(t, 30, "session-1"))
	a.HandleOutput(elicitationRequest(t, 31, "session-1"))
	require.Len(t, sink.PublishedControls(), 2)

	sessionID, err := a.ClearContext("")
	require.NoError(t, err)
	require.Equal(t, "session-2", sessionID)
	syncTestPeer(t, a)

	lines := requests()
	answers := agenttest.JSONRPCResultsByID(t, rawLinesOf(lines))
	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, answers["30"])
	assert.JSONEq(t, `{"action":"cancel"}`, answers["31"])
	assert.ElementsMatch(t, []string{"jsonrpc:30", "jsonrpc:31"}, sink.CanceledControls(), "each card retires with its request")
	assert.Equal(t, []string{"session-1"}, sessionIDsOf(lines, MethodSessionCancel), "the clear cancels the outgoing turn")

	cancel := indexOfMethod(lines, MethodSessionCancel)
	newSession := indexOfMethod(lines, MethodSessionNew)
	require.NotEqual(t, -1, cancel)
	require.NotEqual(t, -1, newSession)
	assert.Less(t, indexOfAnswer(t, lines, 30), cancel, "the answers go first, because the agent blocks on them")
	assert.Less(t, cancel, newSession, "the outgoing turn ends before the new session opens")
	assert.Zero(t, a.OutstandingControlCountForTest())

	// A later stop belongs to the new session alone.
	a.promptActive = true
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	syncTestPeer(t, a)
	assert.Equal(t, []string{"session-1", "session-2"}, sessionIDsOf(requests(), MethodSessionCancel))
	assert.Equal(t, indexOfAnswer(t, requests(), 30), indexOfAnswer(t, lines, 30), "no second answer reaches the old request")
}

// An idle session has no turn to cancel, so clearing it cancels none.
// Still answer each open control request.
// A subagent can wait on that request while the main turn is idle, and nothing can answer it after the clear.
func TestACPClearContextOfAnIdleSessionAnswersItsRequestsAndCancelsNothing(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_child"})
	a.HandleOutput(permissionRequest(t, 35, "child-session"))
	require.Len(t, sink.PublishedControls(), 1)

	_, err := a.ClearContext("")
	require.NoError(t, err)
	syncTestPeer(t, a)

	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, agenttest.JSONRPCResultsByID(t, rawLinesOf(requests()))["35"])
	assert.Equal(t, []string{"jsonrpc:35"}, sink.CanceledControls())
	assert.Empty(t, sessionIDsOf(requests(), MethodSessionCancel))
}

// A retired session's new control request never reaches the reader.
// The base immediately sends the request's cancel answer because the turn waits for it and no card can provide an answer.
func TestACPRefusesAControlRequestOfARetiredSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	_, err := a.ClearContext("")
	require.NoError(t, err)

	a.HandleOutput(permissionRequest(t, 40, "session-1"))
	a.HandleOutput(elicitationRequest(t, 41, "session-1"))
	syncTestPeer(t, a)

	assert.Empty(t, sink.PublishedControls(), "no card of the retired session reaches the reader")
	answers := agenttest.JSONRPCResultsByID(t, rawLinesOf(requests()))
	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, answers["40"])
	assert.JSONEq(t, `{"action":"cancel"}`, answers["41"])
	assert.Zero(t, a.OutstandingControlCountForTest(), "a refused request leaves no record for a later stop")
}

// Refuse requests only for a session that the agent does not serve.
// These requests still reach the reader:
//   - A request for the current session.
//   - A request for a subagent session routed by a row.
//   - A request with no session.
func TestACPPublishesTheControlRequestsOfTheSessionsThatItServes(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_child"})

	a.HandleOutput(permissionRequest(t, 50, "session-1"))
	a.HandleOutput(permissionRequest(t, 51, "child-session"))
	a.HandleOutput(permissionRequest(t, 52, ""))
	syncTestPeer(t, a)

	assert.Len(t, sink.PublishedControls(), 3)
	assert.Empty(t, agenttest.JSONRPCResultsByID(t, rawLinesOf(requests())), "the agent answers nothing on the reader's behalf")
}

// The worker accepts an answer only while the agent's session matches the session stored with the request.
// The sink learns a new main session after the base:
//   - At startup, after the session/new response.
//   - At a context clear, after the swap.
//
// A main-session request in that interval formerly used the sink's old session, which caused every answer to be refused.
// The base therefore stores a main-session request under its actual main session.
// A subagent-session request or request without a session keeps the sink's session because neither identifies its owning main session.
func TestACPStoresAControlRequestOfTheMainSessionUnderThatSession(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	sink.UpdateSessionID("session-0")
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_child"})

	a.HandleOutput(permissionRequest(t, 70, "session-1"))
	a.HandleOutput(permissionRequest(t, 71, "child-session"))
	a.HandleOutput(permissionRequest(t, 72, ""))
	syncTestPeer(t, a)

	sessions := map[string]string{}
	for _, record := range sink.PublishedControls() {
		sessions[record.RequestID] = record.AgentSessionID
	}
	assert.Equal(t, map[string]string{
		"jsonrpc:70": "session-1",
		"jsonrpc:71": "session-0",
		"jsonrpc:72": "session-0",
	}, sessions)
}

// A context clear closes every registry row that the outgoing session opens because no later update reaches the base.
// Without that close, a background subagent's old row would remain running until process exit.
func TestACPClearContextClosesTheRowsOfTheOutgoingSession(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_background", ChildAgentKey: "call_background", Title: "Background helper", Status: bgtask.StatusRunning,
	})
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "shell:1", Kind: bgtask.KindShell, Title: "sleep 60", Status: bgtask.StatusRunning,
	})
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_done", ChildAgentKey: "call_done", Title: "Finished helper", Status: bgtask.StatusRunning,
	})
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_done", Status: bgtask.StatusSucceeded, CloseRow: true, Mode: ModeCloseOnly,
	})

	_, err := a.ClearContext("")
	require.NoError(t, err)

	for _, rowKey := range []string{"call_background", "shell:1"} {
		row, ok := sink.BackgroundTask(rowKey)
		require.True(t, ok, rowKey)
		assert.Equal(t, bgtask.StatusStopped, row.Status, "%s ends with the session that ran it", rowKey)
	}
	done, ok := sink.BackgroundTask("call_done")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, done.Status, "a row that already ended keeps its own status")
}

// The subagent sessions of the outgoing session go with it: a late update of
// one reaches no transcript, and a late control request of one is refused.
func TestACPClearContextForgetsTheChildSessionsOfTheOutgoingSession(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_child", ChildAgentKey: "call_child", Title: "Child", Status: bgtask.StatusRunning,
	})
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_child"})
	childIDs := sink.ChildAgentIDs()
	require.Len(t, childIDs, 1)

	_, err := a.ClearContext("")
	require.NoError(t, err)

	a.HandleSessionUpdateForTest(json.RawMessage(`{"sessionId":"child-session","update":{"sessionUpdate":"tool_call","toolCallId":"late_call","title":"Late","status":"pending"}}`))
	assert.Zero(t, sink.Child(childIDs[0]).MessageCount(), "a late update of the old subagent reaches no transcript")

	a.HandleOutput(permissionRequest(t, 60, "child-session"))
	syncTestPeer(t, a)
	assert.Empty(t, sink.PublishedControls())
	answers := agenttest.JSONRPCResultsByID(t, rawLinesOf(requests()))
	assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, answers["60"])
}

// An agent that advertises session/close receives it for the outgoing session after the new session opens.
// These providers end the outgoing session's subagents and background work there:
//   - Grok Build.
//   - Goose.
//   - OpenCode.
//   - Kilo.
//
// session/cancel leaves that work running.
func TestACPClearContextClosesTheOutgoingSessionWhenTheAgentAdvertisesIt(t *testing.T) {
	t.Parallel()
	a, _, requests := newRetiringTestAgent(t)
	a.SetClosesSessionsForTest(true)

	_, err := a.ClearContext("")
	require.NoError(t, err)
	syncTestPeer(t, a)

	lines := requests()
	assert.Equal(t, []string{"session-1"}, sessionIDsOf(lines, MethodSessionClose))
	assert.Less(t, indexOfMethod(lines, MethodSessionNew), indexOfMethod(lines, MethodSessionClose),
		"the old session closes only once its replacement exists")
}

// Devin keeps the lock of a closed session until the close request asks for its
// release in the request's `_meta`.
func TestACPClearContextStatesTheProviderMetadataOfTheClose(t *testing.T) {
	t.Parallel()
	a, _, requests := newRetiringTestAgent(t)
	a.SetClosesSessionsForTest(true)
	a.hooks.CloseSessionMeta = map[string]any{"vendor/force": true}

	_, err := a.ClearContext("")
	require.NoError(t, err)
	syncTestPeer(t, a)

	lines := requests()
	closing := lines[indexOfMethod(lines, MethodSessionClose)]
	assert.Equal(t, "session-1", closing.Params["sessionId"])
	assert.Equal(t, map[string]any{"vendor/force": true}, closing.Params["_meta"])
}

func TestACPClearContextSendsNoCloseToAnAgentThatAdvertisesNone(t *testing.T) {
	t.Parallel()
	a, _, requests := newRetiringTestAgent(t)

	_, err := a.ClearContext("")
	require.NoError(t, err)
	syncTestPeer(t, a)

	assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
}

// A provider whose agent offers another route to the work of a session takes
// the id of the outgoing session, once.
func TestACPClearContextHandsTheOutgoingSessionToTheProvider(t *testing.T) {
	t.Parallel()
	a, _, _ := newRetiringTestAgent(t)
	var retired []string
	a.hooks.RetireSession = func(sessionID string) { retired = append(retired, sessionID) }

	_, err := a.ClearContext("")
	require.NoError(t, err)

	assert.Equal(t, []string{"session-1"}, retired)
}

// A session/new that fails leaves the old session current, so the old session
// is not retired: its rows stay open and the agent receives no close.
func TestACPFailedClearContextRetiresNothing(t *testing.T) {
	t.Parallel()
	a, requests := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionNew {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"no session for you"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.SetClosesSessionsForTest(true)
	var retired []string
	a.hooks.RetireSession = func(sessionID string) { retired = append(retired, sessionID) }
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "call_background", Title: "Background helper", Status: bgtask.StatusRunning})

	_, err := a.ClearContext("")
	require.Error(t, err)
	syncTestPeer(t, a)

	assert.Equal(t, "session-1", a.CurrentSessionID())
	row, ok := sink.BackgroundTask("call_background")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
	assert.Empty(t, retired)
}

// An agent that answers session/new with the id of the session that it already
// runs still serves that session, so the clear retires nothing of it.
func TestACPClearContextRejectsARepeatedSessionIDBeforeCleanup(t *testing.T) {
	t.Parallel()
	a, requests := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionNew {
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-1"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.SetClosesSessionsForTest(true)
	var retired []string
	a.hooks.RetireSession = func(sessionID string) { retired = append(retired, sessionID) }
	providerCleared := false
	a.hooks.ClearProviderState = func() { providerCleared = true }
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_child", ChildAgentKey: "call_child", Title: "Child", Status: bgtask.StatusRunning,
	})
	a.subagentPrompts.Remember("pending-spawn", "Keep this assignment.")
	sink.UpsertGoal(agent.GoalUpdate{Status: agent.GoalStatusActive, Objective: "Keep the current objective."})
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call_child"})

	sessionID, err := a.ClearContext("")
	require.ErrorContains(t, err, "current session ID")
	require.Empty(t, sessionID)
	assert.Equal(t, "session-1", a.CurrentSessionID())
	syncTestPeer(t, a)

	assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose), "no close reaches the session that the agent serves")
	assert.Empty(t, retired)
	assert.False(t, providerCleared)
	assert.True(t, a.ServesSession("child-session"))
	assert.Equal(t, "Keep this assignment.", a.subagentPrompts.PeekForTest("pending-spawn"))
	row, found := sink.BackgroundTask("call_child")
	require.True(t, found)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Zero(t, sink.GoalClears())
	assert.Empty(t, sink.SessionIDs(), "rejected session creation publishes no replacement")
}

func TestACPClearContextRejectsAnotherObservedSessionID(t *testing.T) {
	t.Parallel()
	for _, previous := range []string{"retired root", "attached child"} {
		t.Run(previous, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			a, _ := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
				if method == MethodSessionNew {
					id := "child-session"
					if previous == "retired root" {
						id = "session-1"
						if calls.Add(1) == 1 {
							id = "session-2"
						}
					}
					return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"` + id + `"}`)}
				}
				return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
			})
			a.sink = agent.NewProviderServices(&agenttest.ControlSink{})
			if previous == "retired root" {
				_, err := a.ClearContext("")
				require.NoError(t, err)
			} else {
				require.True(t, a.AttachChildSession(ChildSessionTarget{RootSessionID: "session-1", SessionID: "child-session", RowKey: "child-row"}))
			}
			before := a.CurrentSessionID()
			_, err := a.ClearContext("")
			require.ErrorContains(t, err, "existing session ID")
			assert.Equal(t, before, a.CurrentSessionID())
		})
	}
}

func TestACPAdvertisesSessionClose(t *testing.T) {
	t.Parallel()
	for response, want := range map[string]bool{
		`{"agentCapabilities":{"sessionCapabilities":{"list":{},"resume":{},"close":{}}}}`: true,
		`{"agentCapabilities":{"sessionCapabilities":{"close":true}}}`:                     true,
		`{"agentCapabilities":{"sessionCapabilities":{"list":{},"resume":{}}}}`:            false,
		`{"agentCapabilities":{"sessionCapabilities":{"close":null}}}`:                     false,
		`{"agentCapabilities":{"sessionCapabilities":{"close":false}}}`:                    false,
		`{"agentCapabilities":{}}`: false,
		`{}`:                       false,
		`not json`:                 false,
	} {
		gotClose, _, dirs := readSessionCapabilities([]byte(response))
		assert.False(t, dirs)
		assert.Equal(t, want, gotClose, response)
	}
}

// answerlessRequest publishes a control request of the current session that
// carries no cancel answer, as a provider's own dialog does.
func answerlessRequest(t *testing.T, a *testAgent, id int) {
	t.Helper()
	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "provider/question", "params": map[string]any{"sessionId": "session-1"}})
	require.NoError(t, err)
	a.PublishSessionControlRequest(providerkit.ParseLine(frame), nil)
}

// A stop retires every open request by default, including a request with no cancel answer.
// A question can belong to its turn and define no withdrawal outcome.
// Its card therefore retires without an answer.
func TestACPInterruptRetiresAnAnswerlessRequestByDefault(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	answerlessRequest(t, a, 70)
	a.promptActive = true

	require.NoError(t, a.Interrupt(agent.StopContext{}))
	syncTestPeer(t, a)

	assert.Equal(t, []string{"jsonrpc:70"}, sink.CanceledControls())
	assert.Equal(t, -1, indexOfAnswer(t, requests(), 70), "the request takes no answer")
	assert.Zero(t, a.OutstandingControlCountForTest())
}

// A provider can keep requests without cancel answers open beyond the turn.
// Preserve those requests across a stop or context clear, and still answer every other request.
func TestACPKeepsAnAnswerlessRequestThatOutlivesTheTurn(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*testAgent) error{
		"interrupt":     func(a *testAgent) error { return a.Interrupt(agent.StopContext{}) },
		"context clear": func(a *testAgent) error { _, err := a.ClearContext(""); return err },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, requests := newRetiringTestAgent(t)
			a.hooks.AnswerlessControlsOutliveTurns = true
			answerlessRequest(t, a, 71)
			a.HandleOutput(permissionRequest(t, 72, "session-1"))
			a.promptActive = true

			require.NoError(t, stop(a))
			syncTestPeer(t, a)

			assert.Equal(t, []string{"jsonrpc:72"}, sink.CanceledControls())
			assert.JSONEq(t, `{"outcome":{"outcome":"cancelled"}}`, agenttest.JSONRPCResultsByID(t, rawLinesOf(requests()))["72"])
			assert.Equal(t, -1, indexOfAnswer(t, requests(), 71))
			assert.True(t, a.OutstandingControlForTest("jsonrpc:71"), "the reader can still answer it")
		})
	}
}

// A retired session's request that carries no cancel answer takes a JSON-RPC
// error. The protocol defines no outcome for it, and the error releases the
// agent without a decision that the reader never made.
func TestACPRefusesAnAnswerlessRequestOfARetiredSessionWithAnError(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	_, err := a.ClearContext("")
	require.NoError(t, err)

	frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 73, "method": "provider/question", "params": map[string]any{"sessionId": "session-1"}})
	require.NoError(t, err)
	a.PublishSessionControlRequest(providerkit.ParseLine(frame), nil)
	syncTestPeer(t, a)

	assert.Empty(t, sink.PublishedControls())
	answer := indexOfAnswer(t, requests(), 73)
	require.NotEqual(t, -1, answer)
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(requests()[answer].Raw), &response))
	assert.Empty(t, response.Result)
	assert.Equal(t, acpStaleSessionRequestError, response.Error.Code)
}

// The open-row copy applies these rules:
//   - Ignore a row with no key.
//   - Move a renamed row only when both keys are nonempty.
//   - Remove the entries returned by takeAll.
func TestACPOpenRows(t *testing.T) {
	t.Parallel()
	var rows acpOpenRows
	rows.closed("never-opened")
	assert.Empty(t, rows.takeAll(), "an empty copy holds nothing")

	rows.opened("")
	rows.opened("a")
	rows.opened("b")
	rows.opened("a")
	rows.renamed("missing", "c")
	rows.renamed("b", "")
	rows.renamed("a", "a2")
	rows.closed("never-opened")

	assert.ElementsMatch(t, []string{"a2", "b"}, rows.takeAll())
	assert.Empty(t, rows.takeAll(), "takeAll forgets what it returns")
}

// A context clear ends each outgoing session row and its child transcript, then releases the child agent.
// An agent-reported close performs the same operations.
// The row routes no later update.
func TestACPClearContextReleasesTheChildAgentsOfTheOutgoingRows(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	probe := &registryProbeSink{ProviderServices: a.sink}
	a.sink = probe
	a.ApplySubagentObservation(&SubagentObservation{
		RowKey: "call_background", ChildAgentKey: "call_background", Title: "Background helper", Status: bgtask.StatusRunning,
	})
	require.True(t, a.FeedChildUpdate("call_background", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Half done."}}`)))

	_, err := a.ClearContext("")
	require.NoError(t, err)

	assert.Equal(t, []string{"child-of-call_background"}, probe.releasedChildren())
	messages := sink.Child("child-of-call_background").Messages()
	require.Len(t, messages, 1)
	_, text, completion, ok := agenttest.DecodeAssembledMessage(messages[0].Content)
	require.True(t, ok)
	assert.Equal(t, "Half done.", text)
	assert.Equal(t, agent.MessageCompletionInterrupted, completion, "the clear stopped the child")
	assert.False(t, a.FeedChildUpdate("call_background", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"late"}}`)),
		"the row of the retired session routes nothing")
}

// A registry-resolved child can belong to a process before a worker restart and appear in none of this agent's open rows.
// Its conversation still ends as interrupted when its supplying session ends.
func TestACPClearContextEndsAChildThatTheRegistryResolved(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "call_old", ProviderChildKey: "call_old", Title: "Old helper"})
	require.NoError(t, err)
	require.True(t, a.FeedChildUpdate("call_old", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Cut off."}}`)))
	require.Empty(t, sink.Child("child-of-call_old").Messages(), "the text waits for the end of its segment")

	_, err = a.ClearContext("")
	require.NoError(t, err)

	messages := sink.Child("child-of-call_old").Messages()
	require.Len(t, messages, 1)
	_, text, completion, ok := agenttest.DecodeAssembledMessage(messages[0].Content)
	require.True(t, ok)
	assert.Equal(t, "Cut off.", text)
	assert.Equal(t, agent.MessageCompletionInterrupted, completion)
}

// A context clear preserves the native outcome already retained by the queue.
func TestACPClearContextPreservesTheNativeOutcomeOfARetainedClose(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	probe := &registryProbeSink{ProviderServices: a.sink}
	a.sink = probe
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "call_flaky", Title: "Flaky helper", Status: bgtask.StatusRunning})
	probe.setFailClose(true)
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "call_flaky", Status: bgtask.StatusSucceeded, CloseRow: true, Mode: ModeCloseOnly})
	row, ok := sink.BackgroundTask("call_flaky")
	require.True(t, ok)
	require.Equal(t, bgtask.StatusRunning, row.Status, "the registry refused the close")
	probe.setFailClose(false)

	_, err := a.ClearContext("")
	require.NoError(t, err)

	row, ok = sink.BackgroundTask("call_flaky")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusSucceeded, row.Status)
}

// A context clear closes a renamed row through its new key.
// The preceding key identifies no row, so closing through it would leave the actual row running.
func TestACPClearContextClosesARenamedRowUnderItsNewKey(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "call-1", Title: "helper", Status: bgtask.StatusRunning})
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "ses-1", RenameFrom: "call-1", Status: bgtask.StatusRunning})

	_, err := a.ClearContext("")
	require.NoError(t, err)

	assert.Equal(t, []string{"ses-1"}, agenttest.RowKeys(&sink.Sink))
	row, ok := sink.BackgroundTask("ses-1")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusStopped, row.Status)
}

// The provider reads each accepted control request before the reader receives its card.
// A withdrawal after publication therefore finds the recorded request.
// A request refused by the base reaches neither the provider observer nor the reader.
func TestACPControlRequestObserverReadsEachPublishedRequestFirst(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	var observed []string
	var publishedBefore []int
	a.hooks.ControlRequestObserver = func(_ string, line *providerkit.ParsedLine) string {
		observed = append(observed, line.Method)
		publishedBefore = append(publishedBefore, len(sink.PublishedControls()))
		return "plan of " + line.Method
	}

	a.HandleOutput(permissionRequest(t, 80, "session-1"))
	a.HandleOutput(elicitationRequest(t, 81, "session-1"))
	answerlessRequest(t, a, 82)

	assert.Equal(t, []string{acpMethodSessionRequestPermission, "elicitation/create", "provider/question"}, observed)
	assert.Equal(t, []int{0, 1, 2}, publishedBefore, "the observer runs before each publication")
	require.Len(t, sink.PublishedControls(), 3)
	for index, request := range sink.PublishedControls() {
		assert.Equal(t, "plan of "+observed[index], request.Plan, "the request states the plan of its observer")
	}

	_, err := a.ClearContext("")
	require.NoError(t, err)
	a.HandleOutput(permissionRequest(t, 83, "session-1"))
	syncTestPeer(t, a)

	assert.Len(t, observed, 3, "a refused request reaches no observer")
	assert.Len(t, sink.PublishedControls(), 3)
}

// A control request establishes transcript order, as a tool call does.
// The agent waits for its answer, so persist all preceding session text before publishing the request card.
// The observer runs before publication and must already find that text in the session's transcript.
// A request from an unserved session persists nothing and leaves the existing text segment open.
func TestACPStoresTheTextBeforeAControlRequest(t *testing.T) {
	t.Parallel()
	a, sink, _ := newRetiringTestAgent(t)
	a.ApplySubagentObservation(&SubagentObservation{RowKey: "call-spawn", ChildAgentKey: "call-spawn", Title: "helper", Status: bgtask.StatusRunning, Spawns: true})
	a.AttachChildSession(ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "child-session", RowKey: "call-spawn"})
	var mainAtObserve, childAtObserve [][]string
	a.hooks.ControlRequestObserver = func(string, *providerkit.ParsedLine) string {
		mainAtObserve = append(mainAtObserve, assembledTexts(t, sink.Messages()))
		childAtObserve = append(childAtObserve, assembledTexts(t, sink.Child("child-of-call-spawn").Messages()))
		return ""
	}
	chunk := func(sessionID, updateType, text string) {
		a.HandleSessionUpdateForTest(sessionUpdate(t, sessionID, string(chunkUpdate(updateType, text, ""))))
	}

	chunk("session-1", "agent_thought_chunk", "Think first.")
	chunk("session-1", "agent_message_chunk", "Ask the main question.")
	a.HandleOutput(permissionRequest(t, 90, "session-1"))
	chunk("session-1", "agent_message_chunk", "Ask with no session.")
	a.HandleOutput(elicitationRequest(t, 91, ""))
	chunk("child-session", "agent_message_chunk", "Ask the child question.")
	a.HandleOutput(permissionRequest(t, 92, "child-session"))
	chunk("session-1", "agent_message_chunk", "Keep streaming.")
	a.HandleOutput(permissionRequest(t, 93, "unknown-session"))
	syncTestPeer(t, a)

	stored := []string{"thought:Think first.", "text:Ask the main question.", "text:Ask with no session."}
	assert.Equal(t, [][]string{stored[:2], stored, stored}, mainAtObserve)
	assert.Equal(t, [][]string{nil, nil, {"text:Ask the child question."}}, childAtObserve)
	assert.Len(t, sink.PublishedControls(), 3, "the request of a session that the agent does not serve reaches no reader")
	assert.Equal(t, stored, assembledTexts(t, sink.Messages()), "the refused request stores no text")
	a.main().flushAssistantBuffer()
	assert.Equal(t, append(stored, "text:Keep streaming."), assembledTexts(t, sink.Messages()))
}

// A retired session's frame without a request ID requires no answer.
// Refusing it writes nothing and displays no card.
func TestACPRefusesANotificationOfARetiredSessionWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	a, sink, requests := newRetiringTestAgent(t)
	_, err := a.ClearContext("")
	require.NoError(t, err)
	syncTestPeer(t, a)
	before := len(requests())

	a.HandleOutput([]byte(`{"jsonrpc":"2.0","method":"session/request_permission","params":{"sessionId":"session-1","toolCall":{"toolCallId":"call_permission"}}}`))
	syncTestPeer(t, a)

	assert.Empty(t, sink.PublishedControls())
	written := requests()[before:]
	require.Len(t, written, 1, "the agent wrote nothing but the sync request")
	assert.Equal(t, "test/sync", written[0].Method)
}

// An agent whose handshake opens no session has no outgoing session.
// A context clear then performs none of these operations:
//   - Cancel a turn.
//   - Close a session.
//   - Give the provider a session to retire.
func TestACPClearContextOfNoSessionRetiresNothing(t *testing.T) {
	t.Parallel()
	a, _, requests := newRetiringTestAgent(t)
	a.SetSessionIDForTest("")
	a.SetClosesSessionsForTest(true)
	a.promptActive = true
	var retired []string
	a.hooks.RetireSession = func(sessionID string) { retired = append(retired, sessionID) }

	sessionID, err := a.ClearContext("")
	require.NoError(t, err)
	require.Equal(t, "session-2", sessionID)
	syncTestPeer(t, a)

	assert.Empty(t, sessionIDsOf(requests(), MethodSessionCancel))
	assert.Empty(t, sessionIDsOf(requests(), MethodSessionClose))
	assert.Empty(t, retired)
}

// rawLinesOf joins the frames that the agent wrote, one per line.
func rawLinesOf(requests []agenttest.RecordedRequest) string {
	var out string
	for _, request := range requests {
		out += request.Raw + "\n"
	}
	return out
}

// The base reports the end of the agent's background work when its last open
// row closes. The close of one row of several and a repeated close report
// nothing. A context clear closes every row itself, so it reports nothing
// either.
func TestACPReportsTheEndOfBackgroundTasksAtTheLastClose(t *testing.T) {
	t.Parallel()
	b, _, queue := newRegistryPublicationBase(t)
	var ended atomic.Int32
	b.hooks.BackgroundTasksEnded = func() { ended.Add(1) }
	observe := func(rowKey string, status bgtask.Status) {
		t.Helper()
		require.NoError(t, b.ApplyRegistryObservation(&SubagentObservation{
			RegistryOnly: true, RowKey: rowKey, Kind: bgtask.KindWorkflow, Title: rowKey,
			Status: status, CloseRow: status.IsFinished(),
		}))
		require.NoError(t, queue.Flush())
	}

	observe("a", bgtask.StatusRunning)
	observe("b", bgtask.StatusRunning)
	observe("a", bgtask.StatusSucceeded)
	assert.Zero(t, ended.Load(), "b still runs")
	observe("b", bgtask.StatusFailed)
	assert.EqualValues(t, 1, ended.Load())
	observe("b", bgtask.StatusFailed)
	assert.EqualValues(t, 1, ended.Load(), "a repeated close ends nothing")

	// retireSession closes the rows of the outgoing session this way.
	observe("c", bgtask.StatusRunning)
	for _, rowKey := range b.openRows.takeAll() {
		require.NoError(t, b.main().closeRegistryRow(rowKey, bgtask.StatusStopped))
	}
	require.NoError(t, queue.Flush())
	assert.EqualValues(t, 1, ended.Load(), "a context clear ends the work itself")
}
