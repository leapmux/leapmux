package letta

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func permissionFrame(requestID, tool, callID string) []byte {
	return []byte(fmt.Sprintf(`{"type":"control_request","request_id":%q,"request":{"subtype":"can_use_tool","tool_name":%q,"tool_call_id":%q,"input":{}},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"}}`, requestID, tool, callID))
}

func TestBypassApprovesPendingAndLaterToolsButKeepsPostedQuestions(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.settings.permissionMode = contracts.LettaModeStandard
	a.setTurnActive(true)
	a.HandleOutput(permissionFrame("first", contracts.LettaToolBash, "shell-1"))
	a.HandleOutput(permissionFrame("second", contracts.LettaToolAskUserQuestion, "ask-1"))
	for _, frame := range receiptFrames() {
		a.HandleOutput([]byte(frame))
	}
	result := applyNativeMode(t, fake, a, contracts.LettaModeUnrestricted)
	require.True(t, result.AppliedLive, "Bypass releases the active turn without restarting the runtime")
	var answered []string
	for range 2 {
		payload := inputPayload(t, fake)
		assert.Equal(t, contracts.LettaReplyKindApprovalResponse, payload["kind"])
		answered = append(answered, payload["request_id"].(string))
		// Letta Code refuses a decision whose message is not a string, so the
		// automatic allow states an empty one.
		assert.Equal(t, map[string]any{"behavior": "allow", "message": ""}, payload["decision"])
		assert.NotContains(t, payload, "error")
	}
	assert.ElementsMatch(t, []string{"first", "second"}, answered)
	require.Eventually(t, func() bool { return len(sink.CanceledControls()) == 2 }, 30*time.Second, time.Millisecond)
	assert.ElementsMatch(t, []string{"first", "second"}, sink.CanceledControls())
	a.HandleOutput(permissionFrame("later", contracts.LettaToolBash, "shell-2"))
	assert.Equal(t, "later", inputPayload(t, fake)["request_id"])
	assert.Equal(t, 3, sink.PublishedControlCount(), "only the first permissions and the posted question have cards")
	assert.Equal(t, contracts.LettaModeUnrestricted, result.ConfirmedOptions()[agent.OptionIDPermissionMode])
	assert.True(t, applyNativeMode(t, fake, a, contracts.LettaModeStandard).AppliedLive)
}

// A permission that the worker could not publish reaches no reader, so the
// worker answers Letta Code at once with the publication error in place of a
// decision.
func TestUnpublishedPermissionAnswersWithThePublicationError(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	sink := &agenttest.ControlSink{PublicationError: errors.New("the store refused the request")}
	a.sink = agent.NewProviderServices(sink)
	a.settings.permissionMode = contracts.LettaModeStandard
	a.setTurnActive(true)
	a.HandleOutput(permissionFrame("unpublished", contracts.LettaToolBash, "shell-1"))
	assert.Equal(t, map[string]any{
		"kind":       contracts.LettaReplyKindApprovalResponse,
		"request_id": "unpublished",
		"error":      providerkit.ControlPublicationFailure,
	}, inputPayload(t, fake))
	assert.Zero(t, sink.PublishedControlCount())
}

func TestPermissionAnswerKeepsUnknownNumbersAndEmptyValues(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
	answer := []byte(`{"kind":"approval_response","request_id":"permission","decision":{"behavior":"allow","counter":9007199254740993,"zero":0,"enabled":false,"text":""}}`)
	require.NoError(t, a.SendRawInput(agent.RawInput{Data: answer}))
	decision := inputPayload(t, fake)["decision"].(map[string]any)
	assert.Equal(t, json.Number("9007199254740993"), decision["counter"])
	assert.Equal(t, json.Number("0"), decision["zero"])
	assert.Equal(t, false, decision["enabled"])
	assert.Equal(t, "", decision["text"])
}

func TestPermissionAnswerNeedsNativeAcceptance(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	fake.holdPermissionReplies.Store(true)
	a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
	result := make(chan error, 1)
	go func() {
		result <- a.SendRawInput(agent.RawInput{Data: []byte(`{"kind":"approval_response","request_id":"permission","decision":{"behavior":"allow"}}`)})
	}()
	command := fake.nextCommand(t)
	ack, err := json.Marshal(map[string]any{"type": "input_accepted", "request_id": command["request_id"], "runtime": command["runtime"], "accepted": false, "error": "Approval request is no longer pending"})
	require.NoError(t, err)
	fake.replies <- ack
	ctx := testutil.DeadlineContext(t)
	select {
	case err := <-result:
		require.Error(t, err, "a socket write cannot prove native acceptance")
	case <-ctx.Done():
		t.Fatal("the native refusal did not reach the answer")
	}
}

func TestPermissionAnswerRefusesUnknownAndRepeatedRequests(t *testing.T) {
	t.Parallel()
	_, a := openedAgent(t)
	answer := []byte(`{"kind":"approval_response","request_id":"permission","decision":{"behavior":"allow"}}`)
	require.Error(t, a.SendRawInput(agent.RawInput{Data: answer}))
	a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
	require.NoError(t, a.SendRawInput(agent.RawInput{Data: answer}))
	require.Error(t, a.SendRawInput(agent.RawInput{Data: answer}))
}

func TestStoppedProcessCannotSendInputOverAnOpenSocket(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	a.SetStoppedForTest(true)
	result := make(chan error, 1)
	go func() { result <- agenttest.SendInput(a, "This must not reach the stopped runtime.", nil) }()
	ctx := testutil.DeadlineContext(t)
	select {
	case err := <-result:
		require.ErrorIs(t, err, errAgentStopped)
	case <-fake.commands:
		t.Fatal("the stopped process sent a command over its socket")
	case <-ctx.Done():
		t.Fatal("the stopped process did not refuse input")
	}
}

func TestFailedPermissionPublicationRefusesTheNativeRequest(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)
	sink := &agenttest.ControlSink{PublicationError: errors.New("the control store is unavailable")}
	a.sink = agent.NewProviderServices(sink)
	a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
	payload := inputPayload(t, fake)
	assert.Equal(t, contracts.LettaReplyKindApprovalResponse, payload["kind"])
	assert.Equal(t, "permission", payload["request_id"])
	assert.NotEmpty(t, payload["error"], "an invisible permission must not leave the native tool waiting")
	assert.Zero(t, sink.PublishedControlCount())
}

func TestMalformedPermissionAnswersKeepTheRequestOpen(t *testing.T) {
	t.Parallel()
	for _, decision := range []string{
		`{"behavior":"allow","updated_input":true}`,
		`{"behavior":"allow","selected_permission_suggestion_ids":null}`,
		`{"behavior":"allow","selected_permission_suggestion_ids":[null]}`,
		`{"behavior":"allow","message":null}`,
		`{"behavior":"deny"}`,
	} {
		t.Run(decision, func(t *testing.T) {
			t.Parallel()
			fake, a := openedAgent(t)
			a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
			invalid := []byte(`{"kind":"approval_response","request_id":"permission","decision":` + decision + `}`)
			require.Error(t, a.SendRawInput(agent.RawInput{Data: invalid}))
			require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"kind":"approval_response","request_id":"permission","decision":{"behavior":"allow"}}`)}))
			assert.Equal(t, map[string]any{"behavior": "allow"}, inputPayload(t, fake)["decision"], "only the valid decision reaches the native runtime")
		})
	}
}

// Letta Code reads each field of an approval_response by its exact name, and the
// worker forwards the bytes of the answer unchanged. Go's decoder matches a
// struct tag in any letter case, so a check that decodes the answer into a
// struct accepts a field whose name differs from Letta's only in case, and Letta
// Code then reads that field as missing. A deny without its message is the
// protocol violation that leaves the tool call waiting.
func TestPermissionAnswerReadsEachFieldByItsExactName(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"kind":       `{"Kind":"approval_response","request_id":"permission","decision":{"behavior":"allow"}}`,
		"request ID": `{"kind":"approval_response","Request_ID":"permission","decision":{"behavior":"allow"}}`,
		"decision":   `{"kind":"approval_response","request_id":"permission","Decision":{"behavior":"allow"}}`,
		"error":      `{"kind":"approval_response","request_id":"permission","Error":"The reader is gone."}`,
		"behavior":   `{"kind":"approval_response","request_id":"permission","decision":{"Behavior":"allow"}}`,
		"message":    `{"kind":"approval_response","request_id":"permission","decision":{"behavior":"deny","Message":"Not now."}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake, a := openedAgent(t)
			a.HandleOutput(permissionFrame("permission", contracts.LettaToolBash, "shell"))
			require.Error(t, a.SendRawInput(agent.RawInput{Data: []byte(answer)}))
			require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"kind":"approval_response","request_id":"permission","decision":{"behavior":"allow"}}`)}))
			assert.Equal(t, map[string]any{"behavior": "allow"}, inputPayload(t, fake)["decision"], "only the answer that Letta Code can read reaches it")
		})
	}
}

// Each refusal states the part of the answer that Letta Code would reject, and
// an answer that Letta Code accepts returns its request ID.
func TestValidatePermissionAnswerStatesWhatLettaWouldReject(t *testing.T) {
	t.Parallel()
	const head = `{"kind":"approval_response","request_id":"permission",`
	for answer, want := range map[string]string{
		`{"kind":"approval_response","decision":{"behavior":"allow"}}`:                 "the Letta permission answer has no valid request ID",
		`{"kind":"approval_response","request_id":"","decision":{"behavior":"allow"}}`: "the Letta permission answer has no valid request ID",
		`{"kind":"approval_response","request_id":7,"decision":{"behavior":"allow"}}`:  "the Letta permission answer has no valid request ID",
		head + `"error":7}`:    "the Letta permission error is not text",
		head + `"error":null}`: "the Letta permission error is not text",
		`{"kind":"approval_response","request_id":"permission"}`:                              "the Letta permission answer states neither allow nor deny",
		head + `"decision":"allow"}`:                                                          "the Letta permission answer states neither allow nor deny",
		head + `"decision":{"behavior":"ask"}}`:                                               "the Letta permission answer states neither allow nor deny",
		head + `"decision":{"behavior":7}}`:                                                   "the Letta permission answer states neither allow nor deny",
		head + `"decision":{"behavior":"deny"}}`:                                              "the Letta permission answer has no valid message",
		head + `"decision":{"behavior":"allow","message":7}}`:                                 "the Letta permission answer has no valid message",
		head + `"decision":{"behavior":"allow","updated_input":"text"}}`:                      "the Letta updated input is not an object or an array",
		head + `"decision":{"behavior":"allow","selected_permission_suggestion_ids":"a"}}`:    "the Letta permission suggestions are not a list of strings",
		head + `"decision":{"behavior":"allow","selected_permission_suggestion_ids":[7]}}`:    "the Letta permission suggestions are not a list of strings",
		head + `"decision":{"behavior":"allow","selected_permission_suggestion_ids":[null]}}`: "the Letta permission suggestion is not text",
	} {
		_, err := validatePermissionAnswer([]byte(answer))
		assert.EqualError(t, err, want, answer)
	}
	for _, answer := range []string{
		head + `"error":"The reader is gone."}`,
		head + `"decision":{"behavior":"allow"}}`,
		head + `"decision":{"behavior":"deny","message":""}}`,
		head + `"decision":{"behavior":"deny","message":"Not now."}}`,
		head + `"decision":{"behavior":"allow","updated_input":{"command":"ls"}}}`,
		head + `"decision":{"behavior":"allow","updated_input":["ls"]}}`,
		head + `"decision":{"behavior":"allow","updated_input":null}}`,
		head + `"decision":{"behavior":"allow","selected_permission_suggestion_ids":[]}}`,
		head + `"decision":{"behavior":"allow","selected_permission_suggestion_ids":["always"]}}`,
	} {
		id, err := validatePermissionAnswer([]byte(answer))
		require.NoError(t, err, answer)
		assert.Equal(t, "permission", id, answer)
	}
}

// SendRawInput states why it refuses an answer, so the reader of the error can
// tell a malformed answer from an answer of another kind.
func TestSendRawInputStatesWhyItRefusesAnAnswer(t *testing.T) {
	t.Parallel()
	_, a := openedAgent(t)
	for answer, want := range map[string]string{
		`not json`:                     "the Letta control answer is not a JSON object",
		`["approval_response"]`:        "the Letta control answer is not a JSON object",
		`{"kind":7}`:                   "the Letta control answer is neither an approval_response nor a question response",
		`{"kind":"create_message"}`:    "the Letta control answer is neither an approval_response nor a question response",
		`{"type":"ask_user_question"}`: "the Letta control answer is neither an approval_response nor a question response",
	} {
		assert.EqualError(t, a.SendRawInput(agent.RawInput{Data: []byte(answer)}), want, answer)
	}
}

// The worker writes each of these fields of a published request as text. A
// request whose field holds another value is not one that the worker wrote, so
// the answer to it is withheld instead of being addressed from a guess. A
// `requestId` that is no text gives no key, so the Worker refuses that request
// first (agent.StoredControlRequestAgrees), and the case pins the provider's
// own guard past that check.
func TestResolveControlResponseWithholdsARequestWhoseFieldIsNotText(t *testing.T) {
	t.Parallel()
	content, err := json.Marshal(map[string]any{"response": map[string]any{"request_id": "perm-1", "response": map[string]any{"behavior": "allow"}}})
	require.NoError(t, err)
	for _, field := range []string{"type", "requestId", "tool_name", "tool_call_id"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			request := map[string]any{"type": "permission", "requestId": "perm-1", "tool_name": "Bash", "tool_call_id": "call-1", "tool_input": map[string]any{}}
			request[field] = 7
			payload, err := json.Marshal(request)
			require.NoError(t, err)

			resolution := agenttest.ResolveAnswerPastTheKeyCheck(lettaProvider{}, payload, "perm-1", agent.ControlAnswer{Content: content})

			assert.True(t, resolution.Withhold)
			assert.EqualError(t, resolution.Refusal(), agent.RefusalUnreadableRequest)
			assert.Equal(t, content, resolution.Content, "a recovery reads the response bytes")
		})
	}
}

// The Worker publishes a question and a permission alone, so Letta Code waits
// for no answer to a request of another type, and the answer is withheld
// rather than sent as an approval of a request that Letta Code never raised.
func TestResolveControlResponseWithholdsARequestOfAnotherType(t *testing.T) {
	t.Parallel()
	content, err := json.Marshal(map[string]any{"response": map[string]any{"request_id": "perm-1", "response": map[string]any{"behavior": "allow"}}})
	require.NoError(t, err)
	for _, kind := range []string{"", "control_request", "approval"} {
		payload, err := json.Marshal(map[string]any{"type": kind, "requestId": "perm-1", "tool_name": "Bash", "tool_call_id": "call-1", "tool_input": map[string]any{}})
		require.NoError(t, err)
		resolution := agenttest.ResolveAnswer(lettaProvider{}, payload, "perm-1", agent.ControlAnswer{Content: content})
		assert.True(t, resolution.Withhold, kind)
		assert.EqualError(t, resolution.Refusal(), agent.RefusalUnreadableRequest, kind)
		assert.Equal(t, content, resolution.Content, kind)
	}
}

// The key of a stored request is the requestId that the agent writes into the
// payload of each request that it publishes.
func TestControlRequestKeyIsTheKeyOfEachPublication(t *testing.T) {
	t.Parallel()
	_, a := openedAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.HandleOutput(permissionFrame("perm-1", contracts.LettaToolBash, "shell"))
	a.HandleOutput(permissionFrame("", contracts.LettaToolBash, "other"))
	require.Equal(t, 2, sink.PublishedControlCount())
	agenttest.AssertPublishedControlKeys(t, lettaProvider{}, sink)
	for _, payload := range []string{
		`{"type":"permission"}`,
		`{"type":"permission","requestId":""}`,
		`{"type":"permission","requestId":7}`,
		`{"type":"permission","RequestId":"perm-1"}`,
		`null`,
		`[]`,
		`not json`,
	} {
		key, ok := lettaProvider{}.ControlRequestKey([]byte(payload), "")
		assert.False(t, ok, payload)
		assert.Empty(t, key, payload)
	}
}

func TestMissingPermissionIDUsesTheNativeToolCallIdentity(t *testing.T) {
	t.Parallel()
	_, a := openedAgent(t)
	sink := &agenttest.ControlSink{}
	a.sink = agent.NewProviderServices(sink)
	a.HandleOutput(permissionFrame("", contracts.LettaToolBash, "shell"))
	require.Equal(t, "perm-shell", sink.LastPublishedControl().RequestID)
	a.HandleOutput(permissionFrame("", contracts.LettaToolBash, ""))
	assert.Equal(t, 1, sink.PublishedControlCount(), "an absent native identity must not create an unanswerable card")
}

// Letta Code 0.34 made AskUserQuestion asynchronous. The tool belongs to no
// built-in toolset any more: a client that wants it lists it in
// `client_toolset.include` on each `create_message` input, and the server
// answers "Tool not found: AskUserQuestion" otherwise. The tool posts its
// questions and returns a receipt at once. No `control_request` frame carries
// the question, and no tool call waits for the answer. The answer arrives
// later, as an ordinary user message that holds a `<task-notification>`.

// The three frames below are verbatim from a live `letta server --listen` run of
// Letta Code 0.34.2 in Standard mode: the tool start, the empty tool end, and
// the receipt.
const (
	lettaLiveQuestionStart  = `{"type":"stream_delta","delta":{"id":"letta-msg-1","date":"2026-10-04T21:28:36.123Z","message_type":"client_tool_start","run_id":"local-run-1","tool_call_id":"ask-1","tool_name":"AskUserQuestion","tool_args":"{\"questions\":[{\"question\":\"Which color do you prefer?\",\"header\":\"Color\",\"options\":[{\"label\":\"Blue\",\"description\":\"The color blue\"},{\"label\":\"Red\",\"description\":\"The color red\"}]}]}"},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"},"event_seq":18,"emitted_at":"2026-10-04T21:28:36.123Z","idempotency_key":"stream_delta:18:6497e878-f08a-4384-98d0-8a241a3bf654"}`
	lettaLiveQuestionEnd    = `{"type":"stream_delta","delta":{"id":"letta-msg-1","date":"2026-10-04T21:28:36.125Z","message_type":"client_tool_end","run_id":"local-run-1","tool_call_id":"ask-1","status":"success"},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"},"event_seq":19,"emitted_at":"2026-10-04T21:28:36.125Z","idempotency_key":"stream_delta:19:6873b077-fc09-4445-90b4-98aa80e29c2e"}`
	lettaLiveQuestionReturn = `{"type":"stream_delta","delta":{"type":"message","message_type":"tool_return_message","id":"synthetic-tool-return-106c4f93-c4ce-40b8-a64d-c7acf4988a83","date":"2026-10-04T21:28:36.125Z","run_id":"local-run-1","status":"success","tool_call_id":"ask-1","tool_return":"{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[{\"question\":\"Which color do you prefer?\",\"header\":\"Color\",\"options\":[{\"label\":\"Blue\",\"description\":\"The color blue\"},{\"label\":\"Red\",\"description\":\"The color red\"}]}],\"message\":\"Questions posted. Answers or dismissal will arrive later in a task notification. You may continue working; do not assume an answer.\"}","tool_returns":[{"tool_call_id":"ask-1","status":"success","tool_return":"{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[{\"question\":\"Which color do you prefer?\",\"header\":\"Color\",\"options\":[{\"label\":\"Blue\",\"description\":\"The color blue\"},{\"label\":\"Red\",\"description\":\"The color red\"}]}],\"message\":\"Questions posted. Answers or dismissal will arrive later in a task notification. You may continue working; do not assume an answer.\"}"}]},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"},"event_seq":20,"emitted_at":"2026-10-04T21:28:36.125Z","idempotency_key":"stream_delta:20:64e4c395-0e70-4499-ae63-04b096756fc9"}`
)

// lettaColorQuestions is the question list of the frames above.
const lettaColorQuestions = `[{"question":"Which color do you prefer?","header":"Color","options":[{"label":"Blue","description":"The color blue"},{"label":"Red","description":"The color red"}]}]`

// lettaEscapedColorQuestions is lettaColorQuestions inside a JSON string.
const lettaEscapedColorQuestions = `[{\"question\":\"Which color do you prefer?\",\"header\":\"Color\",\"options\":[{\"label\":\"Blue\",\"description\":\"The color blue\"},{\"label\":\"Red\",\"description\":\"The color red\"}]}]`

// questionAgent returns an agent of the conversation of the frames above, with a
// sink that records each published control request.
func questionAgent(t *testing.T) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	sink := &agenttest.ControlSink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}
	a.Mu.Lock()
	a.agentID = "agent-local-1"
	a.conversationID = "local-conv-1"
	a.Mu.Unlock()
	return a, sink
}

// receiptFrames is the frame sequence of one accepted question call.
func receiptFrames() []string {
	return []string{lettaLiveQuestionStart, lettaLiveQuestionEnd, lettaLiveQuestionReturn}
}

// questionRequest runs the receipt frames and returns the one control request
// that they publish.
func questionRequest(t *testing.T) agenttest.ControlRequestRecord {
	t.Helper()
	a, sink := questionAgent(t)
	for _, frame := range receiptFrames() {
		a.HandleOutput([]byte(frame))
	}
	published := sink.PublishedControls()
	require.Len(t, published, 1, "the receipt posts one question request")
	return published[0]
}

// questionAnswer is the neutral envelope that AnswerControlRequest builds for a
// question. An answer folds the answers into the input of the question call, as
// providerkit.AskUserQuestionAnswers does.
func questionAnswer(t *testing.T, requestID, behavior string, answers map[string]string) []byte {
	t.Helper()
	inner := map[string]any{"behavior": behavior}
	if answers != nil {
		var questions any
		require.NoError(t, json.Unmarshal([]byte(lettaColorQuestions), &questions))
		inner["updatedInput"] = map[string]any{"questions": questions, "answers": answers}
	}
	raw, err := json.Marshal(map[string]any{"response": map[string]any{"request_id": requestID, "response": inner}})
	require.NoError(t, err)
	return raw
}

// resolveQuestion resolves one neutral answer against the request that the
// receipt published.
func resolveQuestion(t *testing.T, request agenttest.ControlRequestRecord, behavior string, answers map[string]string) agent.ControlResponseResolution {
	t.Helper()
	return agenttest.ResolveAnswer(lettaProvider{}, request.Payload, request.RequestID,
		agent.ControlAnswer{Content: questionAnswer(t, request.RequestID, behavior, answers)})
}

// openedAgent returns an agent that is connected to a fake server, with the
// runtime identity of the frames above.
func openedAgent(t *testing.T) (*fakeAppServer, *Agent) {
	t.Helper()
	return openedAgentWithSink(t, &agenttest.Sink{})
}

// openedAgentWithSink is openedAgent for a test that reads the rows that the
// agent stores.
func openedAgentWithSink(t *testing.T, sink *agenttest.Sink) (*fakeAppServer, *Agent) {
	t.Helper()
	fake, a := newFakeAppServerWithSink(t, sink)
	a.Mu.Lock()
	a.agentID = "agent-local-1"
	a.conversationID = "local-conv-1"
	a.Mu.Unlock()
	return fake, a
}

// inputPayload returns the payload of the next input command.
func inputPayload(t *testing.T, fake *fakeAppServer) map[string]any {
	t.Helper()
	command := fake.nextCommand(t)
	require.Equal(t, "input", command["type"])
	payload, ok := command["payload"].(map[string]any)
	require.True(t, ok, "the input carries a payload")
	return payload
}

func TestEveryUserMessageOptsIntoTheQuestionTool(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)

	require.NoError(t, agenttest.SendInput(a, "Ask me a question.", nil))

	payload := inputPayload(t, fake)
	assert.Equal(t, "create_message", payload["kind"])
	assert.Equal(t, map[string]any{"include": []any{"AskUserQuestion"}}, payload["client_toolset"],
		"no built-in toolset holds AskUserQuestion since Letta Code 0.34, so each message asks for it")
}

// sentClientMessageID returns the `client_message_id` of the one message that an
// input payload carries, or "" when the message states none.
func sentClientMessageID(t *testing.T, payload map[string]any) string {
	t.Helper()
	messages, ok := payload["messages"].([]any)
	require.True(t, ok)
	require.Len(t, messages, 1)
	message, ok := messages[0].(map[string]any)
	require.True(t, ok)
	id, _ := message["client_message_id"].(string)
	return id
}

// The App Server gives the echo of a queued message the `client_message_id` of
// that message as its `otid` (see TestEchoOfAQueuedMessageTheReaderSentIsNotARow).
// The echo therefore identifies the message that it repeats only when the worker
// stated an id on the way in, and each message needs an id of its own: the App
// Server drops an input whose id it accepted already.
func TestEveryUserMessageStatesItsOwnClientMessageID(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)

	require.NoError(t, agenttest.SendInput(a, "First message.", nil))
	first := sentClientMessageID(t, inputPayload(t, fake))
	// The turn ends, so the agent takes the next message.
	a.HandleOutput([]byte(`{"type":"update_loop_status","loop_status":{"status":"WAITING_ON_INPUT","active_run_ids":[],"executing_tool_call_ids":[]},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"}}`))
	a.HandleOutput([]byte(`{"type":"turn_finished","turn_id":"first-input-turn","stop_reason":"end_turn"}`))
	require.NoError(t, agenttest.SendInput(a, "Second message.", nil))
	second := sentClientMessageID(t, inputPayload(t, fake))

	assert.NotEmpty(t, first, "the first message states no client_message_id")
	assert.NotEmpty(t, second, "the second message states no client_message_id")
	assert.NotEqual(t, first, second, "two messages share one client_message_id, and the App Server drops the second as a repeat")
}

func TestQuestionReceiptPostsAQuestionRequest(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)

	var published struct {
		Type       string `json:"type"`
		RequestID  string `json:"requestId"`
		ToolName   string `json:"tool_name"`
		ToolCallID string `json:"tool_call_id"`
		ToolInput  struct {
			Questions json.RawMessage `json:"questions"`
		} `json:"tool_input"`
	}
	require.NoError(t, json.Unmarshal(request.Payload, &published))
	assert.Equal(t, "ask_user", published.Type)
	assert.NotEmpty(t, published.RequestID)
	assert.Equal(t, request.RequestID, published.RequestID)
	assert.Equal(t, "AskUserQuestion", published.ToolName)
	assert.Equal(t, "ask-1", published.ToolCallID)
	assert.JSONEq(t, lettaColorQuestions, string(published.ToolInput.Questions), "the request asks the questions that the receipt posted")
	assert.Equal(t, "local-conv-1", request.AgentSessionID)
	key, ok := lettaProvider{}.ControlRequestKey(request.Payload, request.AgentSessionID)
	assert.True(t, ok)
	assert.Equal(t, request.RequestID, key, "the Worker answers the question under the key that it was published under")
}

func TestQuestionReceiptPostsOneRequestForRepeatedFrames(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)
	for _, frame := range receiptFrames() {
		a.HandleOutput([]byte(frame))
	}
	// The server can send the composite result twice. The call closed on the first.
	a.HandleOutput([]byte(lettaLiveQuestionReturn))

	assert.Len(t, sink.PublishedControls(), 1)
}

func TestQuestionReceiptOfAnotherToolPostsNothing(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)
	// The same receipt bytes that a Bash call returns are command output, not a question.
	a.HandleOutput([]byte(`{"type":"stream_delta","delta":{"message_type":"client_tool_start","run_id":"local-run-1","tool_call_id":"ask-1","tool_name":"Bash","tool_args":"{\"command\":\"cat receipt.json\"}"}}`))
	a.HandleOutput([]byte(lettaLiveQuestionReturn))

	assert.Empty(t, sink.PublishedControls())
}

func TestQuestionReceiptOfAChildPostsNothing(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)
	// A subagent runs headless: no client answers its questions.
	a.HandleOutput(lettaChildStateFrame(t, "running"))
	a.HandleOutput(lettaChildDeltaFrame(t, map[string]any{"message_type": "client_tool_start", "run_id": "local-run-9", "tool_call_id": "ask-1", "tool_name": "AskUserQuestion", "tool_args": "{}"}))
	a.HandleOutput(lettaChildDeltaFrame(t, map[string]any{
		"message_type": "tool_return_message", "run_id": "local-run-9", "status": "success", "tool_call_id": "ask-1",
		"tool_return": `{"type":"ask_user_question","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `}`,
	}))

	assert.Empty(t, sink.PublishedControls())
}

func TestQuestionReturnThatIsNotAReceiptPostsNothing(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"another call":      `{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-2\",\"questions\":` + lettaEscapedColorQuestions + `}`,
		"another version":   `{\"type\":\"ask_user_question\",\"version\":1,\"toolCallId\":\"ask-1\",\"questions\":` + lettaEscapedColorQuestions + `}`,
		"another type":      `{\"type\":\"ask_user_question_response\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":` + lettaEscapedColorQuestions + `}`,
		"no questions":      `{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[]}`,
		"a blank question":  `{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[{\"question\":\" \",\"header\":\"H\",\"options\":[]}]}`,
		"a repeated prompt": `{\"type\":\"ask_user_question\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[{\"question\":\"Same?\"},{\"question\":\"Same?\"}]}`,
		"plain text":        `Questions posted.`,
	}
	for name, toolReturn := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, sink := questionAgent(t)
			a.HandleOutput([]byte(lettaLiveQuestionStart))
			a.HandleOutput([]byte(`{"type":"stream_delta","delta":{"message_type":"tool_return_message","run_id":"local-run-1","status":"success","tool_call_id":"ask-1","tool_return":"` + toolReturn + `"}}`))

			assert.Empty(t, sink.PublishedControls())
		})
	}
}

func TestFailedQuestionCallPostsNothing(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)
	a.HandleOutput([]byte(lettaLiveQuestionStart))
	// The native text of a call that Letta Code 0.34.2 refused.
	a.HandleOutput([]byte(`{"type":"stream_delta","delta":{"message_type":"tool_return_message","run_id":"local-run-1","status":"error","tool_call_id":"ask-1","tool_return":"Tool not found: AskUserQuestion. Available tools: Bash, Read"}}`))

	assert.Empty(t, sink.PublishedControls())
}

func TestQuestionAnswerBecomesTheNativeResponse(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)

	resolution := resolveQuestion(t, request, "allow", map[string]string{"Which color do you prefer?": "Red"})

	require.NoError(t, resolution.Refusal())
	assert.JSONEq(t, `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":`+lettaColorQuestions+`,"status":"answered","answers":{"Which color do you prefer?":"Red"}}`, string(resolution.Content))
}

func TestQuestionRejectionBecomesTheNativeDismissal(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)

	resolution := resolveQuestion(t, request, "deny", nil)

	require.NoError(t, resolution.Refusal())
	assert.JSONEq(t, `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":`+lettaColorQuestions+`,"status":"dismissed"}`, string(resolution.Content))
}

func TestQuestionAnswerThatLettaWouldRefuseIsWithheld(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)
	// Letta Code accepts an answered response only when it answers every
	// question, by the exact text of the question, with nonempty text.
	for name, answers := range map[string]map[string]string{
		"no answer":       nil,
		"a blank answer":  {"Which color do you prefer?": "  "},
		"another prompt":  {"Which shape?": "Round"},
		"an extra prompt": {"Which color do you prefer?": "Red", "Which shape?": "Round"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resolution := resolveQuestion(t, request, "allow", answers)

			assert.True(t, resolution.Withhold)
			assert.Error(t, resolution.Refusal())
		})
	}
}

func TestQuestionResponseTravelsAsATaskNotification(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)

	// The text holds the three characters that Letta Code escapes in XML, and quotes that it keeps.
	response := `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":[{"question":"Use <b> & \"x\"?","header":"Tag","options":[{"label":"Yes","description":"Use it"},{"label":"No","description":"Skip it"}]}],"status":"answered","answers":{"Use <b> & \"x\"?":"Yes"}}`
	require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(response)}))

	command := fake.nextCommand(t)
	require.Equal(t, "input", command["type"])
	assert.Equal(t, map[string]any{"agent_id": "agent-local-1", "conversation_id": "local-conv-1"}, command["runtime"])
	payload, ok := command["payload"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "create_message", payload["kind"])
	assert.Equal(t, map[string]any{"include": []any{"AskUserQuestion"}}, payload["client_toolset"])
	// This is exactly what `prepareAskUserQuestionNotif` of Letta Code 0.34.2 writes.
	want := "<task-notification>\n<task-id>ask-1</task-id>\n<summary>User answered your questions.</summary>\n" +
		`<ask-user-question-response>{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":[{"question":"Use &lt;b&gt; &amp; \"x\"?","header":"Tag","options":[{"label":"Yes","description":"Use it"},{"label":"No","description":"Skip it"}]}],"status":"answered","answers":{"Use &lt;b&gt; &amp; \"x\"?":"Yes"}}</ask-user-question-response>` +
		"\n</task-notification>"
	// The answer is a message too, so it states the id that the worker knows its echo by.
	id := sentClientMessageID(t, payload)
	assert.True(t, isLeapMuxClientMessageID(id), "the answer states a LeapMux id: %q", id)
	assert.Equal(t, []any{map[string]any{"role": "user", "client_message_id": id, "content": []any{map[string]any{"type": "text", "text": want}}}}, payload["messages"])
}

func TestQuestionDismissalTravelsAsATaskNotification(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)

	require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"dismissed"}`)}))

	payload := inputPayload(t, fake)
	messages, ok := payload["messages"].([]any)
	require.True(t, ok)
	require.Len(t, messages, 1)
	content, ok := messages[0].(map[string]any)["content"].([]any)
	require.True(t, ok)
	text := content[0].(map[string]any)["text"]
	assert.Equal(t, "<task-notification>\n<task-id>ask-1</task-id>\n<summary>User dismissed your questions.</summary>\n"+
		`<ask-user-question-response>{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":`+lettaColorQuestions+`,"status":"dismissed"}</ask-user-question-response>`+
		"\n</task-notification>", text)
}

func TestQuestionResponseThatLettaWouldRefuseIsNotSent(t *testing.T) {
	t.Parallel()
	fake, a := openedAgent(t)

	for name, response := range map[string]string{
		"answered with no answers": `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"answered"}`,
		"dismissed with answers":   `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"dismissed","answers":{"Which color do you prefer?":"Red"}}`,
		"another status":           `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"postponed"}`,
		"another version":          `{"type":"ask_user_question_response","version":1,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"dismissed"}`,
		"no call":                  `{"type":"ask_user_question_response","version":2,"questions":` + lettaColorQuestions + `,"status":"dismissed"}`,
	} {
		assert.Error(t, a.SendRawInput(agent.RawInput{Data: []byte(response)}), name)
	}
	select {
	case command := <-fake.commands:
		t.Fatalf("a refused response still wrote a command: %v", command)
	default:
	}
}

// A `can_use_tool` request asks whether the tool may RUN. In Strict mode Letta
// Code 0.34.2 still sends one for AskUserQuestion, and the questions follow as
// a receipt only after the reader allows the call. The request is an ordinary
// permission: it carries no answer.
func TestQuestionToolPermissionIsAPermission(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)

	a.HandleOutput([]byte(lettaLiveControlRequest))

	published := sink.PublishedControls()
	require.Len(t, published, 1)
	var payload struct {
		Type     string `json:"type"`
		ToolName string `json:"tool_name"`
	}
	require.NoError(t, json.Unmarshal(published[0].Payload, &payload))
	assert.Equal(t, "permission", payload.Type)
	assert.Equal(t, "AskUserQuestion", payload.ToolName)
}

// A running turn queues the answer, and Letta Code echoes the queued message as a
// `user_message` when it starts. This is a verbatim frame of Letta Code 0.34.2 from
// before the worker stated a message id, so its `otid` is random: it stands for
// an answer that another sender wrote. TestQueuedQuestionAnswerEchoIsNotARow sets
// the `otid` to the id of an answer that LeapMux sent.
const lettaLiveQueuedAnswerEcho = `{"type":"stream_delta","delta":{"type":"message","id":"user-msg-672d25e1-1deb-4e8e-808d-962d54007e3f","date":"2026-10-04T21:59:12.431Z","message_type":"user_message","content":[{"type":"text","text":"<task-notification>\n<task-id>ask-1</task-id>\n<summary>User answered your questions.</summary>\n<ask-user-question-response>{\"type\":\"ask_user_question_response\",\"version\":2,\"toolCallId\":\"ask-1\",\"questions\":[{\"question\":\"Which color do you prefer?\",\"header\":\"Color\",\"options\":[{\"label\":\"Blue\",\"description\":\"The color blue\"},{\"label\":\"Red\",\"description\":\"The color red\"}]}],\"status\":\"answered\",\"answers\":{\"Which color do you prefer?\":\"Red\"}}</ask-user-question-response>\n</task-notification>"}],"otid":"aa72b91d-0de8-4bde-bada-4d070e2a13f1"},"runtime":{"agent_id":"agent-local-1","conversation_id":"local-conv-1"},"event_seq":35,"emitted_at":"2026-10-04T21:59:12.431Z","idempotency_key":"stream_delta:35:308b7153-f5ea-4bb8-b211-4e7f61cf96c4"}`

// lettaLiveQueuedAnswerEchoOtid is the random `otid` of lettaLiveQueuedAnswerEcho.
const lettaLiveQueuedAnswerEchoOtid = "aa72b91d-0de8-4bde-bada-4d070e2a13f1"

// sentMessageText returns the text of the one message that an input payload carries.
func sentMessageText(t *testing.T, payload map[string]any) string {
	t.Helper()
	messages, ok := payload["messages"].([]any)
	require.True(t, ok)
	require.Len(t, messages, 1)
	content, ok := messages[0].(map[string]any)["content"].([]any)
	require.True(t, ok)
	require.Len(t, content, 1)
	text, _ := content[0].(map[string]any)["text"].(string)
	return text
}

// queuedEchoFrame returns the `user_message` echo that Letta Code writes when it
// dequeues a message of this text and this client message id.
func queuedEchoFrame(t *testing.T, text, otid string) []byte {
	t.Helper()
	frame, err := json.Marshal(map[string]any{
		"type": "stream_delta",
		"delta": map[string]any{
			"type": "message", "id": "user-msg-1", "message_type": "user_message",
			"content": []any{map[string]any{"type": "text", "text": text}},
			"otid":    otid,
		},
		"runtime": map[string]any{"agent_id": "agent-local-1", "conversation_id": "local-conv-1"},
	})
	require.NoError(t, err)
	return frame
}

// The echo of the answer that LeapMux sent is no row: the answer is already a
// control response row. The echo states the id of the answer, so the echo of the
// verbatim frame is skipped by that id and by nothing else.
func TestQueuedQuestionAnswerEchoIsNotARow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	fake, a := openedAgentWithSink(t, sink)

	require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"answered","answers":{"Which color do you prefer?":"Red"}}`)}))
	payload := inputPayload(t, fake)
	id := sentClientMessageID(t, payload)
	require.True(t, isLeapMuxClientMessageID(id), "the answer states a LeapMux id: %q", id)

	// The verbatim frame holds the very text that LeapMux sent, with the id of the answer.
	echo := strings.Replace(lettaLiveQueuedAnswerEcho, lettaLiveQueuedAnswerEchoOtid, id, 1)
	require.Contains(t, echo, id)
	var frame struct {
		Delta struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"delta"`
	}
	require.NoError(t, json.Unmarshal([]byte(echo), &frame))
	require.Equal(t, sentMessageText(t, payload), frame.Delta.Content[0].Text, "the verbatim echo repeats the text that LeapMux sent")

	a.HandleOutput([]byte(echo))
	assert.Empty(t, sink.Messages(), "the echo of a question answer is not a transcript row")

	a.HandleOutput([]byte(`{"type":"stream_delta","delta":{"message_type":"user_message","content":[{"type":"text","text":"Please continue."}]}}`))
	assert.Len(t, sink.Messages(), 1, "a user message of any other text stays a row")
}

// Letta Code echoes each message of a queued batch with the `otid` of that message
// (emitDequeuedUserMessage runs for each message of the merged turn), so the id
// of the message is the only thing that the worker needs. This test sends each
// kind of answer that LeapMux writes and echoes it with the text that was sent.
func TestEchoOfEveryAnswerLeapMuxSendsIsNoRow(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"answered":  `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"answered","answers":{"Which color do you prefer?":"Red"}}`,
		"dismissed": `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-2","questions":` + lettaColorQuestions + `,"status":"dismissed"}`,
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			fake, a := openedAgentWithSink(t, sink)

			require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(response)}))
			payload := inputPayload(t, fake)
			id := sentClientMessageID(t, payload)
			text := sentMessageText(t, payload)
			require.True(t, strings.HasPrefix(text, lettaNotificationOpen), "the answer travels as a task notification")

			a.HandleOutput(queuedEchoFrame(t, text, id))

			assert.Empty(t, sink.Messages(), "the echo of the answer is no row")
		})
	}
}

// An answer that another sender wrote is not an answer that LeapMux stored. Its
// echo states an id of Letta Code's own, so the reader sees it as a message.
func TestEchoOfAnAnswerFromAnotherSenderStaysARow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	_, a := openedAgentWithSink(t, sink)

	a.HandleOutput([]byte(lettaLiveQueuedAnswerEcho))

	assert.Len(t, sink.Messages(), 1, "an answer that LeapMux did not send is a row")
}

// The answer to a question is a message too. Its echo gives the ID of the
// answer, so the identity skips it whatever its text is.
func TestEchoOfAQuestionAnswerStatesTheIDOfTheAnswer(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	fake, a := openedAgentWithSink(t, sink)

	require.NoError(t, a.SendRawInput(agent.RawInput{Data: []byte(`{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"dismissed"}`)}))
	id := sentClientMessageID(t, inputPayload(t, fake))
	require.True(t, isLeapMuxClientMessageID(id), "the answer states a LeapMux id: %q", id)

	a.HandleOutput([]byte(fmt.Sprintf(lettaLiveQueuedMessageEcho, id)))

	assert.Empty(t, sink.Messages(), "the echo of the answer is no row, although its text is no task notification")
}

func TestQuestionDismissalCarriesTheTypedReasonAsFeedback(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)
	cases := []struct {
		name         string
		behavior     string
		answers      map[string]string
		message      string
		wantFeedback string
	}{
		{"a dismissal with a reason", "deny", nil, "Ask me again tomorrow.", "Ask me again tomorrow."},
		{"a dismissal with the placeholder reason", "deny", nil, contracts.ControlAnswerMessageRejectedByUser, ""},
		{"a dismissal with no reason", "deny", nil, "", ""},
		{"an answer", "allow", map[string]string{"Which color do you prefer?": "Red"}, "Thanks.", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inner := map[string]any{"behavior": tc.behavior, "message": tc.message}
			if tc.answers != nil {
				inner["updatedInput"] = map[string]any{"answers": tc.answers}
			}
			content, err := json.Marshal(map[string]any{"response": map[string]any{"request_id": request.RequestID, "response": inner}})
			require.NoError(t, err)

			resolution := agenttest.ResolveAnswer(lettaProvider{}, request.Payload, request.RequestID, agent.ControlAnswer{Content: content})

			require.NoError(t, resolution.Refusal())
			assert.Equal(t, agent.FeedbackFollowUp(tc.wantFeedback), resolution.FollowUp, "Letta Code reads a dismissal without a reason, so the reason follows as a message")
		})
	}
}

func TestQuestionRequestThatLacksAQuestionIsWithheld(t *testing.T) {
	t.Parallel()
	for name, payload := range map[string]string{
		"no call":      `{"type":"ask_user","requestId":"letta-question-ask-1","tool_input":{"questions":` + lettaColorQuestions + `}}`,
		"no question":  `{"type":"ask_user","requestId":"letta-question-ask-1","tool_call_id":"ask-1","tool_input":{}}`,
		"an empty set": `{"type":"ask_user","requestId":"letta-question-ask-1","tool_call_id":"ask-1","tool_input":{"questions":[]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resolution := agenttest.ResolveAnswer(lettaProvider{}, []byte(payload), "letta-question-ask-1",
				agent.ControlAnswer{Content: questionAnswer(t, "letta-question-ask-1", "deny", nil)})

			assert.True(t, resolution.Withhold)
			assert.Equal(t, agent.RefusalUnreadableRequest, resolution.Refusal().Error())
		})
	}
}

// A permission answer reads no tool input, so a request whose input is no object
// stays answerable. Only a question request reads its input.
func TestPermissionWithAnInputThatIsNoObjectStaysAnswerable(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{"text": `"just text"`, "a list": `["a","b"]`, "null": `null`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			payload := `{"type":"permission","requestId":"perm-1","tool_name":"Custom","tool_call_id":"call-1","tool_input":` + input + `}`
			content, err := json.Marshal(map[string]any{"response": map[string]any{"request_id": "perm-1", "response": map[string]any{"behavior": "allow"}}})
			require.NoError(t, err)

			resolution := agenttest.ResolveAnswer(lettaProvider{}, []byte(payload), "perm-1", agent.ControlAnswer{Content: content})

			require.NoError(t, resolution.Refusal())
			assert.JSONEq(t, `{"kind":"approval_response","request_id":"perm-1","decision":{"behavior":"allow","message":""}}`, string(resolution.Content))
		})
	}
}

// Each input builds its own toolset, so a change to one input leaves the next one whole.
func TestEachInputBuildsItsOwnClientToolset(t *testing.T) {
	t.Parallel()
	first := lettaClientToolset()
	first["include"] = []string{"Bash"}
	first["base"] = "codex"

	assert.Equal(t, map[string]any{"include": []string{"AskUserQuestion"}}, lettaClientToolset())
}

// Valid JSON without an explicit allow or deny behavior must be refused with
// RefusalNoDecision instead of falling through to deny or dismissed.
func TestResolveControlResponseRefusesMissingOrUnknownBehavior(t *testing.T) {
	t.Parallel()
	permissionPayload := []byte(`{"type":"permission","requestId":"perm-1","tool_name":"Bash","tool_call_id":"call-1","tool_input":{}}`)
	qReq := questionRequest(t)

	for _, target := range []struct {
		kind      string
		requestID string
		payload   []byte
	}{
		{kind: "permission", requestID: "perm-1", payload: permissionPayload},
		{kind: "question", requestID: qReq.RequestID, payload: qReq.Payload},
	} {
		// Responses that carry a matching request_id go through ResolveAnswer.
		for name, inner := range map[string]string{
			"missing behavior": `{}`,
			"empty behavior":   `{"behavior":""}`,
			"unknown behavior": `{"behavior":"ask"}`,
			"uppercase allow":  `{"behavior":"ALLOW"}`,
		} {
			t.Run(target.kind+"/"+name, func(t *testing.T) {
				t.Parallel()
				resp := fmt.Sprintf(`{"response":{"request_id":%q,"response":%s}}`, target.requestID, inner)
				resolution := agenttest.ResolveAnswer(lettaProvider{}, target.payload, target.requestID, agent.ControlAnswer{Content: []byte(resp)})
				assert.True(t, resolution.Withhold)
				assert.EqualError(t, resolution.Refusal(), agent.RefusalNoDecision)
			})
		}
		// Responses without any request_id pin the provider's own guard directly.
		for name, resp := range map[string]string{
			"empty object":   `{}`,
			"malformed json": `not json`,
		} {
			t.Run(target.kind+"/"+name, func(t *testing.T) {
				t.Parallel()
				ctx := agenttest.ControlResponseContextOf(target.payload, target.requestID, agent.ControlAnswer{Content: []byte(resp)})
				resolution := lettaProvider{}.ResolveControlResponse(ctx)
				assert.True(t, resolution.Withhold)
				assert.EqualError(t, resolution.Refusal(), agent.RefusalNoDecision)
			})
		}
	}
}

// Answer blankness uses JavaScript whitespace rules (agent.TrimJavaScriptSpace),
// matching agent.QuestionDecisionOf: U+0085 (NEXT LINE) is non-blank, while
// U+FEFF (BOM) is blank.
func TestQuestionAnswerMatchesJavaScriptWhitespace(t *testing.T) {
	t.Parallel()
	request := questionRequest(t)

	// U+0085 is non-blank in JavaScript and accepted by QuestionDecisionOf.
	nelResolution := resolveQuestion(t, request, contracts.ControlAnswerBehaviorAllow, map[string]string{"Which color do you prefer?": "\u0085"})
	require.False(t, nelResolution.Withhold, "U+0085 must be accepted as a nonempty answer: %v", nelResolution.Refusal())
	notification, err := lettaQuestionNotification(nelResolution.Content)
	require.NoError(t, err)
	assert.Contains(t, notification, "\u0085")

	// U+FEFF is blank in JavaScript and rejected by QuestionDecisionOf.
	bomResolution := resolveQuestion(t, request, contracts.ControlAnswerBehaviorAllow, map[string]string{"Which color do you prefer?": "\uFEFF"})
	assert.True(t, bomResolution.Withhold, "U+FEFF must be rejected as a blank answer")
	assert.EqualError(t, bomResolution.Refusal(), lettaRefusalIncompleteAnswers)

	bomDirect := `{"type":"ask_user_question_response","version":2,"toolCallId":"ask-1","questions":` + lettaColorQuestions + `,"status":"answered","answers":{"Which color do you prefer?":"\uFEFF"}}`
	_, err = lettaQuestionNotification([]byte(bomDirect))
	assert.Error(t, err, "lettaQuestionNotification must reject a U+FEFF-only answer")
}

func TestLettaControlRequestPropagatesSpanID(t *testing.T) {
	t.Parallel()
	a, sink := questionAgent(t)
	a.HandleOutput(permissionFrame("perm-lt-1", contracts.LettaToolBash, "lt-1"))
	for _, frame := range receiptFrames() {
		a.HandleOutput([]byte(strings.ReplaceAll(frame, "ask-1", "lt-2")))
	}
	published := sink.PublishedControls()
	require.Len(t, published, 2)
	assert.Equal(t, "letta-tool-lt-1", published[0].SpanID)
	assert.Equal(t, "letta-tool-lt-2", published[1].SpanID)
}
