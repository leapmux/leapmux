package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func openCodeInputReplyFixture(t *testing.T, messages func(query url.Values, inputID string) string) (*Agent, *agenttest.ControlSink, agent.NativeInputReceipt) {
	t.Helper()
	var submitted atomic.Value
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submitted.Store(prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			_, _ = fmt.Fprint(w, messages(request.URL.Query(), submitted.Load().(string)))
		case "/api/session/ses_1":
			_, _ = fmt.Fprint(w, `{"data":{"id":"ses_1","agent":"build"}}`)
		case "/api/session/active":
			_, _ = fmt.Fprint(w, `{"data":{}}`)
		case "/api/session/ses_1/permission", "/api/session/ses_1/form":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a, sink := assemblyAgent(t, rpc)
	delivery, err := a.SendInput(agent.Input{Text: "ordinary prompt"})
	require.NoError(t, err)
	require.Equal(t, "ses_1", delivery.Receipt.SessionID)
	require.Equal(t, submitted.Load(), delivery.Receipt.InputID)
	require.NotEmpty(t, delivery.Receipt.InputID)
	return a, sink, delivery.Receipt
}

func TestOpenCodeInputReplyUsesTheExactProjectedExecution(t *testing.T) {
	t.Parallel()
	a, sink, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
		assert.Equal(t, "16", query.Get("limit"))
		if query.Get("cursor") == "" {
			assert.Equal(t, "desc", query.Get("order"))
			return `{"data":[
			{"id":"msg_future","type":"assistant","content":[{"type":"text","text":"a newer reply"}],"time":{"completed":12}},
			{"id":"msg_reply_end","type":"idle","outcome":"succeeded"}
			],"cursor":{"next":"older-messages"}}`
		}
		assert.Equal(t, "older-messages", query.Get("cursor"))
		assert.Empty(t, query.Get("order"))
		return fmt.Sprintf(`{"data":[
			{"id":"msg_answer","type":"assistant","content":[{"type":"text","text":"the exact reply"}],"time":{"completed":8}},
			{"id":%q,"type":"user"},
			{"id":"msg_previous_end","type":"idle","outcome":"succeeded"},
			{"id":"msg_previous","type":"assistant","content":[{"type":"text","text":"an old reply"}],"time":{"completed":2}}
		],"cursor":{}}`, inputID)
	})
	assert.Empty(t, sink.NativeReplyTurns(), "inbox admission alone is not a reply")

	end := []byte(`{"id":"evt_reply_end","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)
	require.NoError(t, a.acceptNativeEvent(t.Context(), end))
	turns := sink.NativeReplyTurns()
	require.Len(t, turns, 1)
	turn := turns[0]
	assert.Equal(t, receipt.SessionID, turn.SessionID)
	assert.Equal(t, "msg_reply_end", turn.TurnID)
	assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED, turn.Outcome)
	require.Len(t, turn.Inputs, 1)
	assert.Equal(t, receipt.InputID, turn.Inputs[0].InputID)
	require.Len(t, turn.Items, 1)
	assert.Equal(t, "opencode:msg_answer:text:0", turn.Items[0].MessageKey)
	assert.Greater(t, turn.Items[0].Ordinal, turn.Inputs[0].AfterOrdinal)
	rows := sink.Messages()
	require.Len(t, rows, 2)
	assert.Equal(t, turn.Items[0].MessageKey, rows[0].IdempotencyKey)
	assert.Contains(t, string(rows[0].Content), "the exact reply")
	assert.True(t, rows[1].TurnEnd)
}

func TestOpenCodeInputReplyRecoversItsNativeEndingAfterReconnect(t *testing.T) {
	t.Parallel()
	a, sink, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
		assert.Equal(t, "asc", query.Get("order"))
		return fmt.Sprintf(`{"data":[
			{"id":%q,"type":"user"},
			{"id":"msg_answer","type":"assistant","content":[{"type":"text","text":"recovered reply"}],"time":{"completed":3}},
			{"id":"msg_done","type":"idle","outcome":"succeeded"},
			{"id":"msg_other_input","type":"user"},
			{"id":"msg_other","type":"assistant","content":[{"type":"text","text":"new answer"}],"time":{"completed":7}},
			{"id":"msg_other_done","type":"idle","outcome":"succeeded"}
		],"cursor":{}}`, inputID)
	})

	require.NoError(t, a.restoreRun(t.Context(), a.root))
	require.NoError(t, a.restoreRun(t.Context(), a.root))
	turns := sink.NativeReplyTurns()
	require.Len(t, turns, 1)
	assert.Equal(t, "msg_done", turns[0].TurnID)
	assert.Equal(t, []agent.NativeReplyBoundary{{InputID: receipt.InputID, AfterOrdinal: 1}}, turns[0].Inputs)
	assert.Equal(t, []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_answer:text:0"}}, turns[0].Items)
	assert.Empty(t, sink.NativeReplyRetirements())
}

func TestOpenCodeInputReplyKeepsEachBoundaryInTheSharedExecution(t *testing.T) {
	t.Parallel()
	for _, restore := range []bool{false, true} {
		mode := "execution end event"
		if restore {
			mode = "projected recovery without steer echo event"
		}
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var leadID, steerID string
			a, sink, lead := openCodeInputReplyFixture(t, func(query url.Values, submittedID string) string {
				steerID = submittedID
				lead := fmt.Sprintf(`{"id":%q,"type":"user"}`, leadID)
				steer := fmt.Sprintf(`{"id":%q,"type":"user"}`, submittedID)
				const first = `{"id":"msg_first","type":"assistant","content":[{"type":"text","text":"first reply"}],"time":{"completed":2}}`
				const second = `{"id":"msg_second","type":"assistant","content":[{"type":"text","text":"second reply"}],"time":{"completed":7}}`
				const ending = `{"id":"msg_done","type":"idle","outcome":"succeeded"}`
				if query.Get("order") == "asc" {
					return fmt.Sprintf(`{"data":[%s,%s,%s,%s,%s],"cursor":{}}`, lead, first, steer, second, ending)
				}
				assert.Equal(t, "desc", query.Get("order"))
				return fmt.Sprintf(`{"data":[%s,%s,%s,%s,%s],"cursor":{}}`, ending, second, steer, first, lead)
			})
			leadID = lead.InputID
			request := openCodeTestSteerRequest("queued-steer", "steer prompt")
			steer, err := a.SteerInput(request)
			require.NoError(t, err)
			assert.Zero(t, steer.Receipt)
			if restore {
				require.NoError(t, a.restoreRun(t.Context(), a.root))
				require.NoError(t, a.restoreRun(t.Context(), a.root))
			} else {
				require.NoError(t, a.acceptNativeEvent(t.Context(), []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)))
			}
			expectedSteerReceipt := agent.NativeInputReceipt{SessionID: lead.SessionID, InputID: steerID}
			assert.Equal(t, []agent.SteerResolution{{InputID: request.InputID, AttemptID: request.AttemptID, Outcome: agent.SteerOutcomeEchoed, Receipt: expectedSteerReceipt}}, sink.SteerResolutions())
			assert.Equal(t, []agent.NativeReplyTurn{{
				SessionID: lead.SessionID, TurnID: "msg_done", Outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
				Inputs: []agent.NativeReplyBoundary{{InputID: lead.InputID, AfterOrdinal: 1}, {InputID: steerID, AfterOrdinal: 2}},
				Items:  []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_first:text:0"}, {Ordinal: 3, MessageKey: "opencode:msg_second:text:0"}},
			}}, sink.NativeReplyTurns())
			assert.Empty(t, sink.NativeReplyRetirements())
		})
	}
}

func TestOpenCodeInputReplyDoesNotUseTheNextInputsExecutionResult(t *testing.T) {
	t.Parallel()
	a, sink, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
		assert.Equal(t, "desc", query.Get("order"))
		return fmt.Sprintf(`{"data":[
			{"id":"msg_done","type":"idle","outcome":"succeeded"},
			{"id":"msg_other_answer","type":"assistant","content":[{"type":"text","text":"other input's reply"}],"time":{"completed":7}},
			{"id":"msg_other_input","type":"user"},
			{"id":%q,"type":"user"}
		],"cursor":{}}`, inputID)
	})
	end := []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)
	require.NoError(t, a.acceptNativeEvent(t.Context(), end))
	assert.Empty(t, sink.NativeReplyTurns())
	assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, sink.NativeReplyRetirements()[receipt])
}

type openCodePublishedControlSink struct {
	agent.ProviderServices
	published []agent.ControlRequest
}

func (sink *openCodePublishedControlSink) PublishControlRequest(request agent.ControlRequest) error {
	sink.published = append(sink.published, request)
	return sink.ProviderServices.PublishControlRequest(request)
}

func TestOpenCodeInputReplyBindsOnlyControlsFromItsOwnAssistant(t *testing.T) {
	t.Parallel()
	a, _, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
		assert.Equal(t, "desc", query.Get("order"))
		return fmt.Sprintf(`{"data":[
			{"id":"msg_owned","type":"assistant"},
			{"id":%q,"type":"user"},
			{"id":"msg_prior","type":"assistant"},
			{"id":"msg_prior_input","type":"user"}
		],"cursor":{}}`, inputID)
	})
	controlSink := &openCodePublishedControlSink{ProviderServices: a.root.sink}
	a.root.sink = controlSink

	for i, messageID := range []string{"msg_prior", "msg_owned"} {
		event := assemblyEvent(t, "permission.asked", map[string]any{
			"sessionID": receipt.SessionID, "id": fmt.Sprintf("per_%d", i), "action": "shell", "resources": []string{},
			"source": map[string]any{"type": "tool", "messageID": messageID, "id": "call"},
		})
		require.NoError(t, a.acceptNativeEvent(t.Context(), event))
	}
	require.Len(t, controlSink.published, 2)
	assert.Empty(t, controlSink.published[0].NativeInputIDs)
	assert.Equal(t, []string{receipt.InputID}, controlSink.published[1].NativeInputIDs)
}

func TestOpenCodeSendAndSteerInputForSessionReturnReceipts(t *testing.T) {
	t.Parallel()
	var submittedIDs []string
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submittedIDs = append(submittedIDs, prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			lead := fmt.Sprintf(`{"id":%q,"type":"user"}`, submittedIDs[0])
			steer := fmt.Sprintf(`{"id":%q,"type":"user"}`, submittedIDs[1])
			const first = `{"id":"msg_first","type":"assistant","content":[{"type":"text","text":"lead reply"}],"time":{"completed":2}}`
			const second = `{"id":"msg_second","type":"assistant","content":[{"type":"text","text":"steer reply"}],"time":{"completed":7}}`
			const ending = `{"id":"msg_done","type":"idle","outcome":"succeeded"}`
			_, _ = fmt.Fprintf(w, `{"data":[%s,%s,%s,%s,%s],"cursor":{}}`, ending, second, steer, first, lead)
		case "/api/session/ses_1":
			_, _ = fmt.Fprint(w, `{"data":{"id":"ses_1","agent":"build"}}`)
		case "/api/session/active":
			_, _ = fmt.Fprint(w, `{"data":{}}`)
		case "/api/session/ses_1/permission", "/api/session/ses_1/form":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a, sink := assemblyAgent(t, rpc)

	badSend, err := a.SendInputForSession("ses_wrong", agent.Input{Text: "rejected"})
	require.ErrorIs(t, err, agent.ErrInputSessionChanged)
	assert.Empty(t, badSend.Receipt)

	lead, err := a.SendInputForSession("ses_1", agent.Input{Text: "session lead"})
	require.NoError(t, err)
	require.Equal(t, "ses_1", lead.Receipt.SessionID)
	require.NotEmpty(t, lead.Receipt.InputID)

	badSteer, err := a.SteerInputForSession("ses_wrong", openCodeTestSteerRequest("queued-bad", "rejected steer"))
	require.ErrorIs(t, err, agent.ErrInputSessionChanged)
	assert.Empty(t, badSteer.Receipt)

	request := openCodeTestSteerRequest("queued-steer", "session steer")
	steer, err := a.SteerInputForSession("ses_1", request)
	require.NoError(t, err)
	assert.Zero(t, steer.Receipt)
	require.Len(t, submittedIDs, 2)
	steerID := submittedIDs[1]
	require.NotEqual(t, lead.Receipt.InputID, steerID)

	require.NoError(t, a.acceptNativeEvent(t.Context(), []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)))
	assert.Equal(t, []agent.SteerResolution{{
		InputID: request.InputID, AttemptID: request.AttemptID, Outcome: agent.SteerOutcomeEchoed,
		Receipt: agent.NativeInputReceipt{SessionID: "ses_1", InputID: steerID},
	}}, sink.SteerResolutions())
	assert.Equal(t, []agent.NativeReplyTurn{{
		SessionID: "ses_1", TurnID: "msg_done", Outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
		Inputs: []agent.NativeReplyBoundary{{InputID: lead.Receipt.InputID, AfterOrdinal: 1}, {InputID: steerID, AfterOrdinal: 2}},
		Items:  []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_first:text:0"}, {Ordinal: 3, MessageKey: "opencode:msg_second:text:0"}},
	}}, sink.NativeReplyTurns())
}

func TestOpenCodeSteerInputReturnsEmptyReceiptAndAllowsEmptyAttemptID(t *testing.T) {
	t.Parallel()
	var submitted []string
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submitted = append(submitted, prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1":
			_, _ = fmt.Fprint(w, `{"data":{"id":"ses_1","agent":"build"}}`)
		default:
			t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	a, _ := assemblyAgent(t, rpc)
	_, err := a.SendInput(agent.Input{Text: "lead"})
	require.NoError(t, err)

	// ordinary steers wait for an echo, so SteerInput and SteerInputForSession must return an empty receipt.
	delivery, err := a.SteerInput(openCodeTestSteerRequest("queued-1", "steer 1"))
	require.NoError(t, err)
	assert.Zero(t, delivery.Receipt, "SteerInput must not return a confirmed receipt when ordinary steers wait for an echo")

	receiptForSession, err := a.SteerInputForSession("ses_1", openCodeTestSteerRequest("queued-2", "steer 2"))
	require.NoError(t, err)
	assert.Zero(t, receiptForSession.Receipt, "SteerInputForSession must not return a confirmed receipt when ordinary steers wait for an echo")

	// Control-reply steers carry an empty AttemptID and must still be accepted without tracking steers or replyInputs.
	beforeReplies := len(a.root.pendingInputReplies())
	controlReplyDelivery, err := a.SteerInput(agent.SteerRequest{InputID: "control-reply-1", Content: "feedback text"})
	require.NoError(t, err)
	assert.Zero(t, controlReplyDelivery.Receipt)
	assert.Len(t, submitted, 4)
	assert.Len(t, a.root.pendingInputReplies(), beforeReplies, "empty-AttemptID steer must not be tracked in replyInputs")
}

func TestOpenCodeInputReplyRetiresOnShutdownIdleRestoreAndMissingEnding(t *testing.T) {
	t.Parallel()
	t.Run("shutdown interruption retires pending reply inputs", func(t *testing.T) {
		t.Parallel()
		a, sink, receipt := openCodeInputReplyFixture(t, func(_ url.Values, _ string) string {
			return `{"data":[],"cursor":{}}`
		})
		shutdown := []byte(`{"id":"evt_shutdown","created":9,"type":"session.execution.interrupted","data":{"sessionID":"ses_1","reason":"shutdown"}}`)
		require.NoError(t, a.acceptNativeEvent(t.Context(), shutdown))
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, sink.NativeReplyRetirements()[receipt])
		assert.False(t, a.root.hasPendingInputReplies())
	})

	t.Run("idle restore without trailing idle record retires pending reply inputs", func(t *testing.T) {
		t.Parallel()
		a, sink, receipt := openCodeInputReplyFixture(t, func(_ url.Values, inputID string) string {
			return fmt.Sprintf(`{"data":[
				{"id":%q,"type":"user"},
				{"id":"msg_partial","type":"assistant","content":[{"type":"text","text":"partial"}],"time":{"completed":3}}
			],"cursor":{}}`, inputID)
		})
		require.NoError(t, a.restoreRun(t.Context(), a.root))
		assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, sink.NativeReplyRetirements()[receipt])
		assert.False(t, a.root.hasPendingInputReplies())
	})

	t.Run("missing ending record returns error instead of stranding reply inputs", func(t *testing.T) {
		t.Parallel()
		a, _, _ := openCodeInputReplyFixture(t, func(_ url.Values, inputID string) string {
			return fmt.Sprintf(`{"data":[{"id":%q,"type":"user"}],"cursor":{}}`, inputID)
		})
		_, err := a.root.readReplyProjection(t.Context(), "msg_missing_ending")
		assert.Error(t, err, "missing ending record must return an error so recovery runs instead of stranding replyInputs")
	})
}

// openCodeFailingPersistSink fails the next `failures` writes.
type openCodeFailingPersistSink struct {
	*agenttest.ControlSink
	failures atomic.Int32
}

func (s *openCodeFailingPersistSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if s.failures.Add(-1) >= 0 {
		return errors.New("transient store failure")
	}
	return s.ControlSink.PersistMessage(source, content, span)
}

func TestOpenCodeInputReplyRetainedOutputForgetsInputAndFinishesExecution(t *testing.T) {
	t.Parallel()
	var submitted atomic.Value
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submitted.Store(prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			_, _ = fmt.Fprintf(w, `{"data":[
				{"id":"msg_done","type":"idle","outcome":"succeeded"},
				{"id":"msg_answer","type":"assistant","content":[{"type":"text","text":"exact"}],"time":{"completed":8}},
				{"id":%q,"type":"user"}
			],"cursor":{}}`, submitted.Load().(string))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	baseSink := &agenttest.ControlSink{}
	failingSink := &openCodeFailingPersistSink{ControlSink: baseSink}
	a, _ := assemblyAgent(t, rpc)
	a.root.sink = agent.NewOrderedProviderServices(&agent.OutputQueue{}, agent.NewProviderServices(failingSink))
	a.root.text.sink = a.root.sink

	_, err := a.SendInput(agent.Input{Text: "prompt"})
	require.NoError(t, err)

	// Force OutputQueue into backed-up state so subsequent writes return *PendingOutputError.
	failingSink.failures.Store(1)
	_ = a.root.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"seed":1}`), AgentSessionID: "ses_1"}, agent.SpanInfo{})

	end := []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)
	_ = a.acceptNativeEvent(t.Context(), end)
	assert.False(t, a.root.hasPendingInputReplies(), "retained PublishNativeReplyTurn must still forget replyInputs")
	require.NoError(t, a.root.sink.OutputQueue().Flush())
	assert.Len(t, baseSink.NativeReplyTurns(), 1)
}

// openCodeHeldWriteSink fails every write of one row until the test lets it through, so
// the output queue holds that row and every retry of it fails again.
type openCodeHeldWriteSink struct {
	*agenttest.ControlSink
	held    string
	failing atomic.Bool
}

func (s *openCodeHeldWriteSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if s.failing.Load() && string(content.Original) == s.held {
		return errors.New("transient store failure")
	}
	return s.ControlSink.PersistMessage(source, content, span)
}

// The output queue holds a row whose write failed, and every retry of it fails again
// while the turn of OpenCode ends. The turn end still ends the turn: it queues its row
// behind the held one and clears the turn state, and a later flush writes both rows.
func TestOpenCodeTurnEndBehindAHeldWriteStillEndsTheTurn(t *testing.T) {
	t.Parallel()
	var submitted atomic.Value
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submitted.Store(prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			_, _ = fmt.Fprintf(w, `{"data":[
				{"id":"msg_done","type":"idle","outcome":"succeeded"},
				{"id":"msg_answer","type":"assistant","content":[{"type":"text","text":"exact"}],"time":{"completed":8}},
				{"id":%q,"type":"user"}
			],"cursor":{}}`, submitted.Load().(string))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	baseSink := &agenttest.ControlSink{}
	heldSink := &openCodeHeldWriteSink{ControlSink: baseSink, held: `{"held":1}`}
	a, _ := assemblyAgent(t, rpc)
	a.root.sink = agent.NewOrderedProviderServices(&agent.OutputQueue{}, agent.NewProviderServices(heldSink))
	a.root.text.sink = a.root.sink
	_, err := a.SendInput(agent.Input{Text: "prompt"})
	require.NoError(t, err)
	heldSink.failing.Store(true)
	err = a.root.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(heldSink.held), AgentSessionID: "ses_1"}, agent.SpanInfo{})
	require.True(t, agent.OutputRetained(err), "the queue holds the failed row: %v", err)

	end := []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)
	err = a.acceptNativeEvent(t.Context(), end)
	assert.False(t, agent.OutputFailed(err), "the queue holds every row of the turn end: %v", err)
	a.root.mu.Lock()
	state, ended := a.root.turnStateLocked(), a.root.ended["msg_done"]
	a.root.mu.Unlock()
	assert.False(t, state.Active, "the turn end clears the turn state behind the held row")
	assert.True(t, ended, "the turn end settles its execution")
	assert.Empty(t, baseSink.Messages(), "the held row blocks every later row")

	heldSink.failing.Store(false)
	require.NoError(t, a.root.sink.OutputQueue().Flush())
	rows := baseSink.Messages()
	require.Len(t, rows, 3)
	assert.JSONEq(t, heldSink.held, string(rows[0].Content))
	assert.Contains(t, string(rows[1].Content), `"text":"exact"`)
	assert.True(t, rows[2].TurnEnd, "the queue writes the turn end after the held row")
	assert.JSONEq(t, string(end), string(rows[2].Content))
	assert.Len(t, baseSink.NativeReplyTurns(), 1)
}

// OpenCode 2.5.1 sets `retry` on a failed attempt only while the retry waits.
// It clears the field when the next attempt starts or the execution ends, so
// the stored attempt keeps only its error.
const (
	openCodeRetriedAttemptForTest = `{"id":"msg_failed","type":"assistant","finish":"error","content":[{"type":"text","text":"partial failed attempt"}],"time":{"completed":4},"error":{"type":"provider.unknown","message":"Service unavailable"}}`
	openCodeRetryAnswerForTest    = `{"id":"msg_good","type":"assistant","finish":"stop","content":[{"type":"text","text":"full answer"}],"time":{"completed":8}}`
)

// assertOpenCodeReplyItemsStored checks the invariant of the Worker: every
// reply item names a stored transcript row.
func assertOpenCodeReplyItemsStored(t *testing.T, sink *agenttest.ControlSink, turn agent.NativeReplyTurn) {
	t.Helper()
	stored := make(map[string]bool)
	for _, row := range sink.Messages() {
		stored[row.IdempotencyKey] = true
	}
	for _, item := range turn.Items {
		assert.True(t, stored[item.MessageKey], "the reply item %q has no stored row", item.MessageKey)
	}
}

func openCodeRowTexts(sink *agenttest.ControlSink) []string {
	var texts []string
	for _, row := range sink.Messages() {
		var content struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(row.Content, &content) == nil && content.Text != "" {
			texts = append(texts, content.Text)
		}
	}
	return texts
}

func TestOpenCodeInputReplyOmitsTheTextOfARetriedAttempt(t *testing.T) {
	t.Parallel()
	failedAttempt := []string{
		`{"id":"evt_text_failed","created":2,"type":"session.text.ended","data":{"sessionID":"ses_1","assistantMessageID":"msg_failed","ordinal":0,"text":"partial failed attempt"}}`,
		`{"id":"evt_step_failed","created":3,"type":"session.step.failed","data":{"sessionID":"ses_1","assistantMessageID":"msg_failed","error":{"type":"provider.unknown","message":"Service unavailable"}}}`,
		`{"id":"evt_retry","created":4,"type":"session.retry.scheduled","data":{"sessionID":"ses_1","assistantMessageID":"msg_failed","attempt":1,"at":0,"error":{"type":"provider.unknown","message":"Service unavailable"}}}`,
	}
	for _, test := range []struct {
		name    string
		events  []string
		stored  string
		outcome leapmuxv1.AgentInputTurnOutcome
		items   []agent.NativeReplyItem
	}{
		{
			name: "the retried attempt answers",
			events: []string{
				`{"id":"evt_step_good","created":5,"type":"session.step.started","data":{"sessionID":"ses_1","assistantMessageID":"msg_good"}}`,
				`{"id":"evt_text_good","created":6,"type":"session.text.ended","data":{"sessionID":"ses_1","assistantMessageID":"msg_good","ordinal":0,"text":"full answer"}}`,
				`{"id":"evt_step_ended","created":7,"type":"session.step.ended","data":{"sessionID":"ses_1","assistantMessageID":"msg_good"}}`,
				`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`,
			},
			stored:  `{"id":"msg_done","type":"idle","outcome":"succeeded"},` + openCodeRetryAnswerForTest + `,` + openCodeRetriedAttemptForTest,
			outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
			items:   []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_good:text:0"}},
		},
		{
			name: "the user interrupts while the retry waits",
			events: []string{
				`{"id":"evt_done","created":9,"type":"session.execution.interrupted","data":{"sessionID":"ses_1","reason":"user"}}`,
			},
			stored:  `{"id":"msg_done","type":"idle","outcome":"interrupted"},` + openCodeRetriedAttemptForTest,
			outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
				assert.Equal(t, "desc", query.Get("order"))
				return fmt.Sprintf(`{"data":[%s,{"id":%q,"type":"user"}],"cursor":{}}`, test.stored, inputID)
			})
			events := slices.Clone(failedAttempt)
			if test.outcome == leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED {
				events = slices.Insert(events, 1, `{"id":"boundary","created":2,"type":"session.tool.input.started","data":{"sessionID":"ses_1","assistantMessageID":"msg_failed","id":"call","name":"read"}}`)
			}
			for _, event := range append(events, test.events...) {
				require.NoError(t, a.acceptNativeEvent(t.Context(), []byte(event)))
			}
			turns := sink.NativeReplyTurns()
			require.Len(t, turns, 1)
			assert.Equal(t, test.outcome, turns[0].Outcome)
			assert.Equal(t, []agent.NativeReplyBoundary{{InputID: receipt.InputID, AfterOrdinal: 1}}, turns[0].Inputs)
			assert.Equal(t, test.items, turns[0].Items)
			assertOpenCodeReplyItemsStored(t, sink, turns[0])
			if test.outcome == leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED {
				assert.Contains(t, openCodeRowTexts(sink), "partial failed attempt", "the tool boundary persisted the partial text")
			} else {
				assert.NotContains(t, openCodeRowTexts(sink), "partial failed attempt")
			}
			assert.False(t, a.root.hasPendingInputReplies())
		})
	}
}

func TestOpenCodeRestoreRecognizesARetriedAttemptWithoutItsRetryState(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		stored  string
		outcome leapmuxv1.AgentInputTurnOutcome
		items   []agent.NativeReplyItem
		texts   []string
	}{
		{
			name:    "the retried attempt answers",
			stored:  openCodeRetriedAttemptForTest + `,` + openCodeRetryAnswerForTest + `,{"id":"msg_done","type":"idle","outcome":"succeeded"}`,
			outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
			items:   []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_good:text:0"}},
			texts:   []string{"full answer"},
		},
		{
			name:    "the user interrupts while the retry waits",
			stored:  openCodeRetriedAttemptForTest + `,{"id":"msg_done","type":"idle","outcome":"interrupted"}`,
			outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED,
		},
		{
			name:    "the failure ends the execution",
			stored:  openCodeRetriedAttemptForTest + `,{"id":"msg_done","type":"idle","outcome":"failed"}`,
			outcome: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
			items:   []agent.NativeReplyItem{{Ordinal: 2, MessageKey: "opencode:msg_failed:text:0"}},
			texts:   []string{"partial failed attempt"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			a, sink, receipt := openCodeInputReplyFixture(t, func(query url.Values, inputID string) string {
				assert.Equal(t, "asc", query.Get("order"))
				return fmt.Sprintf(`{"data":[{"id":%q,"type":"user"},%s],"cursor":{}}`, inputID, test.stored)
			})
			require.NoError(t, a.restoreRun(t.Context(), a.root))
			turns := sink.NativeReplyTurns()
			require.Len(t, turns, 1)
			assert.Equal(t, test.outcome, turns[0].Outcome)
			assert.Equal(t, []agent.NativeReplyBoundary{{InputID: receipt.InputID, AfterOrdinal: 1}}, turns[0].Inputs)
			assert.Equal(t, test.items, turns[0].Items)
			assertOpenCodeReplyItemsStored(t, sink, turns[0])
			assert.Equal(t, test.texts, openCodeRowTexts(sink))
		})
	}
}

func TestOpenCodeRestoreDropsAFailedAttemptThatNoEndingFollows(t *testing.T) {
	t.Parallel()
	// OpenCode clears `retry` and writes no ending when it shuts down while
	// the retry waits. It retries the attempt when it starts again.
	a, sink, receipt := openCodeInputReplyFixture(t, func(_ url.Values, inputID string) string {
		return fmt.Sprintf(`{"data":[{"id":%q,"type":"user"},%s],"cursor":{}}`, inputID, openCodeRetriedAttemptForTest)
	})
	require.NoError(t, a.restoreRun(t.Context(), a.root))
	assert.Empty(t, openCodeRowTexts(sink))
	assert.Empty(t, sink.NativeReplyTurns())
	assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED, sink.NativeReplyRetirements()[receipt])
}

func TestOpenCodeInputReplyListsQueuedTextWhileTheStoreFails(t *testing.T) {
	t.Parallel()
	var submitted atomic.Value
	rpc := openCodeTestRPC(t, func(w http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/session/ses_1/prompt":
			var prompt openCodePrompt
			assert.NoError(t, json.NewDecoder(request.Body).Decode(&prompt))
			submitted.Store(prompt.ID)
			_, _ = fmt.Fprintf(w, `{"data":{"id":%q,"sessionID":"ses_1","type":"user"}}`, prompt.ID)
		case "/api/session/ses_1/message":
			_, _ = fmt.Fprintf(w, `{"data":[
				{"id":"msg_done","type":"idle","outcome":"succeeded"},
				{"id":"msg_answer","type":"assistant","content":[{"type":"text","text":"first part"},{"type":"text","text":"second part"}],"time":{"completed":8}},
				{"id":%q,"type":"user"}
			],"cursor":{}}`, submitted.Load().(string))
		default:
			t.Errorf("unexpected OpenCode request %s %s", request.Method, request.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	baseSink := &agenttest.ControlSink{}
	failingSink := &openCodeFailingPersistSink{ControlSink: baseSink}
	a, _ := assemblyAgent(t, rpc)
	a.root.sink = agent.NewOrderedProviderServices(&agent.OutputQueue{}, agent.NewProviderServices(failingSink))
	a.root.text.sink = a.root.sink
	_, err := a.SendInput(agent.Input{Text: "prompt"})
	require.NoError(t, err)

	// The store fails a write and its first retry. The reply then writes
	// the text of the stored answer, which no live event wrote, behind the
	// write that the queue still holds.
	failingSink.failures.Store(2)
	err = a.root.sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"seed":1}`), AgentSessionID: "ses_1"}, agent.SpanInfo{})
	require.True(t, agent.OutputRetained(err))
	end := []byte(`{"id":"evt_done","created":9,"type":"session.execution.succeeded","data":{"sessionID":"ses_1"}}`)
	require.True(t, agent.OutputRetained(a.acceptNativeEvent(t.Context(), end)))
	require.NoError(t, a.root.sink.OutputQueue().Flush())

	turns := baseSink.NativeReplyTurns()
	require.Len(t, turns, 1)
	assert.Equal(t, []agent.NativeReplyItem{
		{Ordinal: 2, MessageKey: "opencode:msg_answer:text:0"},
		{Ordinal: 3, MessageKey: "opencode:msg_answer:text:1"},
	}, turns[0].Items)
	assertOpenCodeReplyItemsStored(t, baseSink, turns[0])
	assert.Equal(t, []string{"first part", "second part"}, openCodeRowTexts(baseSink))
}
