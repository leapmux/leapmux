package kiro

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

func TestBypassApprovesPendingAndLaterToolsWithoutRestartOrQuestionAnswers(t *testing.T) {
	t.Parallel()
	a, sink, requests := newKiroAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)
	tool := func(id int) []byte {
		return frame(t, map[string]any{"id": id, "method": "session/request_permission", "params": map[string]any{
			"sessionId": kiroTestSession,
			"toolCall":  map[string]any{"toolCallId": "shell", "kind": "execute"},
			"options":   []any{map[string]any{"optionId": "accept", "kind": "allow_once"}},
		}})
	}
	a.HandleOutput(tool(10))
	a.HandleOutput(userInputRequest(t, 11, "question"))
	result := a.UpdateSettings(map[string]string{contracts.KiroOptionPolicyPreset: contracts.KiroPolicyPresetAllowAll})
	require.True(t, result.AppliedLive, "Bypass must release the active turn without a restart")
	syncPeer(t, a)
	answers := agenttest.JSONRPCResultsByID(t, rawLines(requests()))
	require.Contains(t, answers, "10")
	assert.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"accept"}}`, answers["10"])
	assert.NotContains(t, answers, "11")
	require.Eventually(t, func() bool { return len(sink.CanceledControls()) == 1 }, 30*time.Second, time.Millisecond)
	a.HandleOutput(tool(12))
	syncPeer(t, a)
	answers = agenttest.JSONRPCResultsByID(t, rawLines(requests()))
	require.Contains(t, answers, "12")
	assert.Equal(t, 2, sink.PublishedControlCount())
	assert.Equal(t, contracts.KiroPolicyPresetAllowAll, result.SurfacedOptions[contracts.KiroOptionPolicyPreset])
	assert.False(t, a.UpdateSettings(map[string]string{contracts.KiroOptionPolicyPreset: kiroPolicyAsk}).AppliedLive,
		"a narrower native policy still requires a session restart")
}

func TestKiroControlRequestsKeepNumericAndStringIdentitiesSeparate(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	// The shared frames state the session "test-session". The agent serves that
	// session, so each dialog passes the session guard and reaches the reader.
	a.SetSessionIDForTest("test-session")
	agenttest.AssertControlIdentitiesStaySeparate(t, sink, a.HandleOutput, contracts.KiroMethodUserInput)
	agenttest.AssertPublishedControlKeys(t, kiroProvider{}, sink)
}

func TestKiroInterruptCancelsBeforeReleasingPendingControls(t *testing.T) {
	t.Parallel()
	for _, control := range []struct {
		name  string
		frame func(*testing.T) []byte
	}{
		{name: "question", frame: func(t *testing.T) []byte { return userInputRequest(t, 77, "waiting-question") }},
		{name: "elicitation", frame: func(t *testing.T) []byte { return elicitationRequest(t, 77, "waiting-form") }},
		{name: "permission", frame: func(t *testing.T) []byte {
			return frame(t, map[string]any{"id": 77, "method": "session/request_permission", "params": map[string]any{
				"sessionId": kiroTestSession,
				"toolCall":  map[string]any{"toolCallId": "waiting-tool", "kind": "execute"},
				"options":   []any{map[string]any{"optionId": "deny", "kind": "reject_once"}},
			}})
		}},
	} {
		t.Run(control.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
			a.SetSessionIDForTest(kiroTestSession)
			a.SetPromptActiveForTest(true)
			original := a.StdinForTest()
			stdin := &agenttest.Stdin{}
			a.SetStdinForTest(stdin)
			defer a.SetStdinForTest(original)
			a.HandleOutput(control.frame(t))
			require.Len(t, sink.PublishedControls(), 1)
			require.NoError(t, a.Interrupt(agent.StopContext{}))
			require.NoError(t, a.SendNotification("test/barrier", nil))
			cancelAt, replyAt := -1, -1
			for index, raw := range strings.Split(strings.TrimSpace(stdin.String()), "\n") {
				var message struct {
					Method string `json:"method"`
					ID     int    `json:"id"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &message))
				if message.Method == acp.MethodSessionCancel {
					cancelAt = index
				}
				if message.Method == "" && message.ID == 77 {
					replyAt = index
				}
			}
			require.NotEqual(t, -1, cancelAt)
			require.NotEqual(t, -1, replyAt)
			assert.Less(t, cancelAt, replyAt, "cancel the native turn before a dismissed control resumes its model loop")
		})
	}
}

// userInputRequest is Kiro's question of the main session, as the probe
// recorded it.
func userInputRequest(t *testing.T, id int, toolCallID string) []byte {
	t.Helper()
	return userInputRequestOf(t, kiroTestSession, id, toolCallID)
}

// userInputRequestOf is Kiro's question of the session sessionID.
func userInputRequestOf(t *testing.T, sessionID string, id int, toolCallID string) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"id": id, "method": contracts.KiroMethodUserInput,
		"params": map[string]any{
			"sessionId": sessionID, "toolCallId": toolCallID, "question": "Which DB?",
			"options": []any{
				map[string]any{"title": "Postgres", "description": "pg", "recommended": true},
				map[string]any{"title": "SQLite", "recommended": false},
			},
		},
	})
}

// elicitationRequest is an MCP server's form in the main session, as the probe
// recorded it.
func elicitationRequest(t *testing.T, id int, toolCallID string) []byte {
	t.Helper()
	return elicitationRequestOf(t, kiroTestSession, id, toolCallID)
}

// elicitationRequestOf is an MCP server's form in the session sessionID.
func elicitationRequestOf(t *testing.T, sessionID string, id int, toolCallID string) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"id": id, "method": contracts.KiroMethodMcpElicitation,
		"params": map[string]any{
			"sessionId": sessionID, "toolCallId": toolCallID,
			"elicitation": map[string]any{
				"mode": "form", "message": "Pick a color",
				"requestedSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"choice": map[string]any{"type": "string", "enum": []any{"red", "blue"}}},
					"required":   []any{"choice"},
				},
			},
		},
	})
}

// interactionResolved is Kiro's report that the interaction of one tool call
// resolved.
func interactionResolved(t *testing.T, toolCallID, outcome string) []byte {
	t.Helper()
	return infoUpdate(t, map[string]any{
		"kind":                kiroKindInteractionResolved,
		"interactionResolved": map[string]any{"toolCallId": toolCallID, "outcome": outcome},
		"toolCallId":          toolCallID,
		"outcome":             outcome,
	})
}

func TestKiroPublishesEachOfItsOwnDialogs(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]func(*testing.T) []byte{
		"question":    func(t *testing.T) []byte { return userInputRequest(t, 3, "t_q") },
		"elicitation": func(t *testing.T) []byte { return elicitationRequest(t, 3, "m_ask") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
			raw := line(t)

			a.HandleOutput(raw)

			require.Equal(t, 1, sink.PublishedControlCount())
			assert.JSONEq(t, string(raw), string(sink.LastPublishedControl().Payload), "the browser reads Kiro's own bytes")
		})
	}
}

// Kiro sends every session of its process down one connection. A dialog of a
// session that the agent does not serve -- a retired session, or a workflow
// step whose route a context clear removed -- never reaches the reader, and
// Kiro takes the cancel answer at once, because its turn waits on the answer.
func TestKiroRefusesADialogOfASessionThatItDoesNotServe(t *testing.T) {
	t.Parallel()
	a, sink, requests := newKiroAgent(t, agent.Options{}, nil)

	a.HandleOutput(userInputRequestOf(t, "session-retired", 41, "t_q"))
	a.HandleOutput(elicitationRequestOf(t, "session-retired", 42, "m_ask"))
	syncPeer(t, a)

	assert.Zero(t, sink.PublishedControlCount(), "no card of another session reaches the reader")
	answers := agenttest.JSONRPCResultsByID(t, rawLines(requests()))
	assert.JSONEq(t, `{"action":"dismissed"}`, answers["41"])
	assert.JSONEq(t, `{"action":"cancel"}`, answers["42"])
	assert.Zero(t, a.OutstandingControlCountForTest(), "a refused request leaves no record for a later stop")
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Empty(t, a.controls.byToolCall, "a refused request records no tool call")
}

// A workflow step runs in a session of its own, which a registry row routes to
// a child transcript. Its dialogs reach the reader.
func TestKiroPublishesADialogOfARoutedStepSession(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.AttachChildSession(acp.ChildSessionTarget{RootSessionID: a.CurrentSessionID(), SessionID: "session-step", RowKey: "session-step"})

	a.HandleOutput(userInputRequestOf(t, "session-step", 43, "t_q"))

	assert.Equal(t, 1, sink.PublishedControlCount())
}

func TestKiroDialogNotificationWithoutAnIDPublishesNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)

	a.HandleOutput(frame(t, map[string]any{
		"method": contracts.KiroMethodUserInput,
		"params": map[string]any{"sessionId": kiroTestSession, "toolCallId": "t_q", "question": "Which DB?"},
	}))

	assert.Zero(t, sink.PublishedControlCount(), "a notification has no id that an answer could reach")
}

func TestKiroResolvedInteractionRetiresAnOpenQuestion(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(userInputRequest(t, 5, "t_q"))
	require.Equal(t, 1, sink.PublishedControlCount())
	requestID := sink.LastPublishedControl().RequestID

	// Kiro dropped the question: the turn that asked it was cancelled.
	a.HandleOutput(interactionResolved(t, "t_q", "cancelled"))

	assert.Equal(t, []string{requestID}, sink.CanceledControls())
}

func TestKiroResolvedInteractionAfterTheAnswerCancelsNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(userInputRequest(t, 6, "t_q"))
	requestID := sink.LastPublishedControl().RequestID
	answer, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 6,
		"result": map[string]any{"action": contracts.KiroUserInputActionAnswered, "answer": "Postgres"},
	})
	require.NoError(t, err)
	require.NoError(t, a.SendRawInput(sink.Answer(requestID, answer)))
	syncPeer(t, a)

	// Kiro reports every resolution, the reader's own answer included.
	a.HandleOutput(interactionResolved(t, "t_q", "answered"))

	assert.NotContains(t, sink.CanceledControls(), requestID, "an answered card never reads as cancelled")
}

func TestKiroResolvedInteractionRetiresAToolPermission(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	// The base publishes the standard permission request, and the observer hook
	// records its tool call for Kiro.
	a.HandleOutput(frame(t, map[string]any{
		"id": 11, "method": "session/request_permission",
		"params": map[string]any{
			"sessionId": kiroTestSession,
			"toolCall":  map[string]any{"toolCallId": "run_command_t_sh", "title": "Running: ls"},
			"options": []any{
				map[string]any{"optionId": "accept", "name": "Yes", "kind": "allow_once"},
				map[string]any{"optionId": "reject", "name": "No", "kind": "reject_once"},
			},
		},
	}))
	require.Equal(t, 1, sink.PublishedControlCount())
	requestID := sink.LastPublishedControl().RequestID

	a.HandleOutput(interactionResolved(t, "run_command_t_sh", "cancelled"))

	assert.Equal(t, []string{requestID}, sink.CanceledControls())
}

func TestKiroResolvedInteractionOfAnUnknownCallChangesNothing(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)

	a.HandleOutput(interactionResolved(t, "never-raised", "cancelled"))
	a.HandleOutput(infoUpdate(t, map[string]any{"kind": kiroKindInteractionResolved}))
	a.HandleOutput(infoUpdate(t, map[string]any{"kind": kiroKindInteractionResolved, "interactionResolved": map[string]any{"toolCallId": 7}}))

	assert.Empty(t, sink.CanceledControls())
}

// A dialog that states no tool call still reaches the reader. It records no
// tool call, so no resolution of another call can retire its card.
func TestKiroDialogWithoutAToolCallIsPublishedAndRecordsNoToolCall(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)

	a.HandleOutput(frame(t, map[string]any{
		"id": 9, "method": contracts.KiroMethodUserInput,
		"params": map[string]any{"sessionId": kiroTestSession, "question": "Which DB?"},
	}))
	assert.Equal(t, 1, sink.PublishedControlCount())
	// Params that are no object state no tool call either. The session guard of
	// the base decides whether such a dialog reaches the reader.
	a.HandleOutput(frame(t, map[string]any{"id": 10, "method": contracts.KiroMethodUserInput, "params": []any{"Which DB?"}}))
	a.HandleOutput(interactionResolved(t, "", "cancelled"))

	assert.Empty(t, sink.CanceledControls())
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Empty(t, a.controls.byToolCall)
}

// A resolution retires its card once. The record goes with the first
// resolution, so a second report of the same call withdraws nothing more.
func TestKiroResolvedInteractionRetiresItsCardOnce(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(userInputRequest(t, 5, "t_q"))

	a.HandleOutput(interactionResolved(t, "t_q", "cancelled"))
	a.HandleOutput(interactionResolved(t, "t_q", "cancelled"))

	assert.Len(t, sink.CanceledControls(), 1)
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	assert.Empty(t, a.controls.byToolCall, "the resolution forgets the call")
}

func TestKiroControlCancelAnswers(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]any{"action": contracts.KiroUserInputActionDismissed}, kiroControlCancelAnswer(contracts.KiroMethodUserInput))
	assert.Equal(t, map[string]any{"action": "cancel"}, kiroControlCancelAnswer(contracts.KiroMethodMcpElicitation))
	assert.Nil(t, kiroControlCancelAnswer("_kiro/unknown"))
}

// rawLines joins the frames that the agent wrote, one per line.
func rawLines(requests []agenttest.RecordedRequest) string {
	lines := make([]string, 0, len(requests))
	for _, request := range requests {
		lines = append(lines, request.Raw)
	}
	return strings.Join(lines, "\n")
}

func TestKiroWithdrawalAnswersEachOpenDialog(t *testing.T) {
	t.Parallel()
	a, sink, requests := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(userInputRequest(t, 21, "t_q"))
	a.HandleOutput(elicitationRequest(t, 22, "m_ask"))
	require.Equal(t, 2, sink.PublishedControlCount())

	a.WithdrawAllControlRequests()
	syncPeer(t, a)

	answers := agenttest.JSONRPCResultsByID(t, rawLines(requests()))
	assert.JSONEq(t, `{"action":"dismissed"}`, answers["21"], "the withdrawal dismisses the open question")
	assert.JSONEq(t, `{"action":"cancel"}`, answers["22"])
	assert.Len(t, sink.CanceledControls(), 2, "every card retires")
}

func TestKiroControlRequestPropagatesSpanID(t *testing.T) {
	t.Parallel()
	a, sink, _ := newKiroAgent(t, agent.Options{}, nil)
	a.HandleOutput(userInputRequest(t, 31, "kiro-1"))
	a.HandleOutput(elicitationRequest(t, 32, "kiro-1"))
	published := sink.PublishedControls()
	require.Len(t, published, 2)
	assert.Equal(t, "kiro-1", published[0].SpanID)
	assert.Equal(t, "kiro-1", published[1].SpanID)
}
