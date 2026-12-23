package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

const claudeEditRequest = `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Edit","input":{"file_path":"/w/a.go"}}}`

// answerControlFixture is an agent of provider with one pending control
// request, and a seam that records what the Worker delivers to the agent.
func answerControlFixture(t *testing.T, provider leapmuxv1.AgentProvider, requestID, payload string) (*Service, *testServiceDispatcher, *[][]byte) {
	t.Helper()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: provider,
	}))
	createTestControlRequest(t, context.Background(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: requestID, ClaimToken: "claim-1", Payload: []byte(payload),
	})
	delivered := &[][]byte{}
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		*delivered = append(*delivered, append([]byte(nil), answer.Data...))
		return nil
	}
	return svc, d, delivered
}

// answerControl dispatches AnswerControl. It returns the response, or the
// errors that the handler sent instead.
func answerControl(t *testing.T, d *testServiceDispatcher, request *leapmuxv1.AnswerControlRequest) (*leapmuxv1.AnswerControlResponse, []testError) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, request, w)
	if len(w.errors) > 0 {
		return nil, w.errors
	}
	require.Len(t, w.responses, 1)
	var response leapmuxv1.AnswerControlResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	return &response, nil
}

func permissionDecisionOf(optionID, feedback string) *leapmuxv1.ControlDecision {
	return &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Permission{Permission: &leapmuxv1.PermissionDecision{OptionId: optionID, Feedback: feedback}}}
}

// recordedControlPrompt reads the prompt that the persisted response row
// states in its metadata.
func recordedControlPrompt(t *testing.T, svc *Service) *leapmuxv1.ControlPrompt {
	t.Helper()
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Limit: 10})
	require.NoError(t, err)
	rows = controlResponseRows(rows)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	supplement, err := msgcodec.Decompress(rows[0].SupplementalContent, rows[0].SupplementalContentCompression)
	require.NoError(t, err)
	var fields struct {
		Metadata struct {
			Prompt json.RawMessage `json:"control_prompt"`
		} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(supplement, &fields))
	require.NotEmpty(t, fields.Metadata.Prompt, "the row states the prompt that the answer belongs to")
	var prompt leapmuxv1.ControlPrompt
	require.NoError(t, protojson.Unmarshal(fields.Metadata.Prompt, &prompt))
	return &prompt
}

func TestAnswerControl_DeliversTheProvidersAnswerAndRecordsThePrompt(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)

	response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
	})
	require.Empty(t, errs)
	assert.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	require.Len(t, *delivered, 1, "the Worker delivers one answer to the agent")
	_, behavior, _, ok := agent.DecodeControlBehavior((*delivered)[0])
	require.True(t, ok)
	assert.Equal(t, contracts.ControlAnswerBehaviorAllow, behavior)

	prompt := recordedControlPrompt(t, svc)
	require.NotNil(t, prompt.GetPermission())
	assert.Equal(t, "Edit", prompt.GetPermission().GetTitle())
	requireNoControlRequest(t, context.Background(), svc.Output, "agent-1", "req-1")
}

func TestAnswerControlRefusesTheAuthenticatedSourceAgent(t *testing.T) {
	t.Parallel()
	svc, dispatcher, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	request := &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
	}
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	call := &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, Payload: payload}
	own := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), agentTabCaller("agent-1"), call, own)
	require.Len(t, own.rejections(), 1)
	assert.Equal(t, codePermissionDenied, own.rejections()[0].code)
	assert.Empty(t, own.responsesSnapshot())
	assert.Empty(t, *delivered)

	pending := requireLookupControlRequest(t, t.Context(), svc.Output, request.AgentId, request.RequestId)
	assert.Equal(t, request.ClaimToken, pending.ClaimToken)

	another := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), agentTabCaller("another-agent"), call, another)
	require.Empty(t, another.rejections())
	var response leapmuxv1.AnswerControlResponse
	lastResponse(t, another, &response)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	assert.Len(t, *delivered, 1)
}

func TestAnswerControl_RefusesADecisionThatDoesNotAnswerThePrompt(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)

	_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("forever", ""),
	})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)
	assert.Contains(t, errs[0].message, `no option "forever"`)
	assert.Empty(t, *delivered)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "req-1")

	_, errs = answerControl(t, d, &leapmuxv1.AnswerControlRequest{AgentId: "agent-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", "")})
	require.Len(t, errs, 1, "an answer must identify its request")
	assert.Equal(t, codeInvalidArgument, errs[0].code)
}

// The claim token identifies the request instance. An answer from a card of
// a retired instance reports that instance's state and changes nothing, as
// RecordControlResponse does.
func TestAnswerControl_AnswersARetiredInstanceWithItsState(t *testing.T) {
	t.Parallel()
	_, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)

	for _, request := range []*leapmuxv1.AnswerControlRequest{
		{AgentId: "agent-1", RequestId: "req-1", ClaimToken: "old-claim", Decision: permissionDecisionOf("once", "")},
		{AgentId: "agent-1", RequestId: "gone", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", "")},
	} {
		response, errs := answerControl(t, d, request)
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, response.GetState(), request.GetRequestId())
	}
	assert.Empty(t, *delivered)
}

// The Agent Client Protocol selects an option, which carries no text, so the
// reason of a refusal follows the answer as a message: the Worker stores it
// with the answer and queues it when it finalizes the answer.
func TestAnswerControl_StoresTheFollowUpOfARefusal(t *testing.T) {
	t.Parallel()
	payload := `{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"toolCall":{"toolCallId":"call-1","title":"Run"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, "jsonrpc:7", payload)

	response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "jsonrpc:7", ClaimToken: "claim-1", Decision: permissionDecisionOf("no", "Use the other file."),
	})
	require.Empty(t, errs)
	assert.Empty(t, response.GetError())
	require.Len(t, *delivered, 1)
	assert.Contains(t, string((*delivered)[0]), `"optionId":"no"`)

	answer, err := svc.Queries.GetControlResponseAnswer(context.Background(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "jsonrpc:7", ClaimToken: "claim-1"})
	require.NoError(t, err)
	assert.Equal(t, "Use the other file.", answer.FollowUp)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK, answer.FollowUpKind)
}

// answerRecordingAgent is a running provider that records each frame that the
// Worker delivers to it. refuse, when set, gives the error that the provider
// returns for a frame.
type answerRecordingAgent struct {
	agenttest.IdleAgent
	mu     sync.Mutex
	inputs []agent.RawInput
	refuse func(agent.RawInput) error
}

func (a *answerRecordingAgent) SendRawInput(input agent.RawInput) error {
	a.mu.Lock()
	a.inputs = append(a.inputs, agent.RawInput{Data: bytes.Clone(input.Data), Stop: input.Stop, ControlInstanceID: input.ControlInstanceID})
	refuse := a.refuse
	a.mu.Unlock()
	if refuse != nil {
		return refuse(input)
	}
	return nil
}

func (a *answerRecordingAgent) delivered() []agent.RawInput {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.inputs)
}

// answerDeliveryFixture is a Claude Code agent with one pending request
// instance (claim-1). The recorder stands in for the agent's provider, and the
// Worker delivers each answer to it through the Worker's own delivery path.
func answerDeliveryFixture(t *testing.T) (*Service, *testServiceDispatcher, *answerRecordingAgent) {
	t.Helper()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(claudeEditRequest),
	})
	recorder := &answerRecordingAgent{}
	svc.Agents.PutAgentForTest("agent-1", recorder)
	return svc, d, recorder
}

// A provider can replace a request with another instance under the same
// request ID, and the answer must not reach the replacement. So the Worker
// states the instance that it claimed the answer for, and the provider
// compares it with its current instance (agent.RawInput.ControlInstanceID).
func TestAnswerControl_StatesTheAnsweredInstanceToTheProvider(t *testing.T) {
	t.Parallel()
	_, d, recorder := answerDeliveryFixture(t)

	response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
	})
	require.Empty(t, errs)
	assert.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	delivered := recorder.delivered()
	require.Len(t, delivered, 1)
	assert.Equal(t, "claim-1", delivered[0].ControlInstanceID)
	requestID, behavior, _, ok := agent.DecodeControlBehavior(delivered[0].Data)
	require.True(t, ok)
	assert.Equal(t, "req-1", requestID)
	assert.Equal(t, contracts.ControlAnswerBehaviorAllow, behavior)
}

// The provider refuses an answer to an instance that it replaced, as
// Antigravity does when its step waits for another interaction. The Worker
// then releases the answer and reports the answered instance as canceled
// with no error, as it does when it finds a replaced instance itself
// (processControlAnswer): the browser removes the card of that instance
// without a failure toast, and the CLI reads the outcome from the state. The
// new instance stays pending, so the user answers it, and that answer reaches
// the provider with its own instance.
func TestAnswerControl_ReleasesAnAnswerToAnInstanceThatTheProviderReplaced(t *testing.T) {
	t.Parallel()
	svc, d, recorder := answerDeliveryFixture(t)
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	const replacement = `{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"pwd"}}}`
	recorder.refuse = func(input agent.RawInput) error {
		assert.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", InstanceID: "claim-2", Payload: []byte(replacement)}))
		return agent.ErrControlInstanceReplaced
	}

	response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, response.GetState())
	assert.Empty(t, response.GetError(), "nothing failed that the reader can still act on")
	_, err := svc.Queries.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1"})
	require.ErrorIs(t, err, sql.ErrNoRows, "the Worker released the refused answer")
	state, err := controlResponseState(bgCtx(), svc.Output, "agent-1", "req-1", "claim-2")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, state, "the replacement waits for its answer")

	recorder.mu.Lock()
	recorder.refuse = nil
	recorder.mu.Unlock()
	response, errs = answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-2", Decision: permissionDecisionOf("once", ""),
	})
	require.Empty(t, errs)
	assert.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	delivered := recorder.delivered()
	require.Len(t, delivered, 2)
	assert.Equal(t, []string{"claim-1", "claim-2"}, []string{delivered[0].ControlInstanceID, delivered[1].ControlInstanceID})
}

// Only a replaced instance that already reads canceled is a silent refusal.
// While the answered instance still waits, its card stays, and the reader
// reads why the answer did not go. A request that the agent withdrew states
// that it is gone, as the Worker's own refusal of a gone request does.
func TestAnswerControl_KeepsTheTextOfAnotherRefusal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		refusal  error
		withdraw bool
		state    leapmuxv1.ControlResponseState
	}{
		"a replaced instance that still waits": {refusal: agent.ErrControlInstanceReplaced, state: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY},
		"a withdrawn request":                  {refusal: agent.ErrControlRequestNotPending, withdraw: true, state: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, d, recorder := answerDeliveryFixture(t)
			sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
			recorder.refuse = func(agent.RawInput) error {
				if tc.withdraw {
					sink.CancelControlRequestInstance("req-1", "claim-1")
				}
				return tc.refusal
			}

			response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""),
			})
			require.Empty(t, errs)
			assert.Equal(t, tc.state, response.GetState())
			assert.Equal(t, tc.refusal.Error(), response.GetError())
		})
	}
}

func TestListControlRequests_ListsEachPendingRequestWithItsPrompt(t *testing.T) {
	t.Parallel()
	_, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure, &leapmuxv1.ListControlRequestsRequest{AgentId: "agent-1"}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var listed leapmuxv1.ListControlRequestsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listed))
	require.Len(t, listed.GetRequests(), 1)
	request := listed.GetRequests()[0]
	assert.Equal(t, "req-1", request.GetRequestId())
	assert.Equal(t, "claim-1", request.GetClaimToken())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY, request.GetResponseState())
	assert.Equal(t, "Edit", request.GetPrompt().GetPermission().GetTitle(), "the list carries the prompt that the provider read")
}

// A payload that is not a JSON object reaches no provider: the list states
// its fault, and an answer is refused before anything reaches the agent.
func TestAnswerControl_RefusesARequestThatLeapMuxCannotRead(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", `not json`)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure, &leapmuxv1.ListControlRequestsRequest{AgentId: "agent-1"}, w)
	require.Empty(t, w.errors)
	var listed leapmuxv1.ListControlRequestsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listed))
	require.Len(t, listed.GetRequests(), 1)
	assert.Equal(t, leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_MALFORMED, listed.GetRequests()[0].GetPrompt().GetUnreadable())

	_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf(contracts.ControlAnswerOptionAllow, ""),
	})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)
	assert.Contains(t, errs[0].message, "cannot read this request")
	assert.Empty(t, *delivered)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "req-1")
}

// A JSON object that agrees with its key, but that its provider does not
// recognize, reads as unrecognized: the list states the fault, and an answer
// is refused before anything reaches the agent. The ACP base answers only the
// methods that it reads, so its generic answer would reach no runtime.
func TestAnswerControl_RefusesARequestThatItsProviderDoesNotRecognize(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD, "jsonrpc:7",
		`{"jsonrpc":"2.0","id":7,"method":"session/unknown_request","params":{"sessionId":"s1"}}`)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListControlRequestsProcedure, &leapmuxv1.ListControlRequestsRequest{AgentId: "agent-1"}, w)
	require.Empty(t, w.errors)
	var listed leapmuxv1.ListControlRequestsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &listed))
	require.Len(t, listed.GetRequests(), 1)
	prompt := listed.GetRequests()[0].GetPrompt()
	assert.Equal(t, leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNRECOGNIZED, prompt.GetUnreadable())
	assert.Equal(t, leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE, prompt.GetEditorPurpose())

	_, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "jsonrpc:7", ClaimToken: "claim-1", Decision: permissionDecisionOf(contracts.ControlAnswerOptionAllow, ""),
	})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)
	assert.Contains(t, errs[0].message, "cannot read this request")
	assert.Empty(t, *delivered)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "jsonrpc:7")
}

// A provider that returns no prompt still gives a client one to draw.
func TestControlRequestPrompt_FallsBackToTheGenericPrompt(t *testing.T) {
	t.Parallel()
	prompt := controlRequestPrompt(nil, emptyPromptProvider{}, "agent-1", agent.ControlRequest{Payload: []byte(`{}`)})
	assert.True(t, proto.Equal(agent.WithEditorPurpose(agent.GenericPermissionPrompt()), prompt), "the generic prompt, with its editor purpose stated")
	assert.Equal(t, leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK, prompt.GetEditorPurpose())
}

type emptyPromptProvider struct{ agent.ProviderDefaults }

func (emptyPromptProvider) ReadControlRequest(agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{}
}

func answerControlGroup(t *testing.T, d *testServiceDispatcher, request *leapmuxv1.AnswerControlGroupRequest) (*leapmuxv1.AnswerControlGroupResponse, []testError) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure, request, w)
	if len(w.errors) > 0 {
		return nil, w.errors
	}
	require.Len(t, w.responses, 1)
	var response leapmuxv1.AnswerControlGroupResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	return &response, nil
}

func codexAsyncQuestionControlPayload(requestID, itemID string, index int, title string, options ...string) []byte {
	input := contracts.CodexAsyncQuestionInput{
		QuestionItemID: `["request_user_input_async","` + itemID + `",` + strconv.Itoa(index) + `]`,
		Title:          title,
		Options:        options,
	}
	encoded, err := json.Marshal(map[string]any{
		"type":       "control_request",
		"request_id": requestID,
		"request": map[string]any{
			"tool_name": contracts.CodexControlToolAsyncQuestion,
			"input":     input,
		},
	})
	if err != nil {
		panic(err)
	}
	return encoded
}

func TestAnswerControlGroup_QueuesOneCombinedReplyForMultipleAsyncQuestions(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
	q2Payload := codexAsyncQuestionControlPayload("codex-async-question-call_2-0", "call_2", 0, "Which shape?", "Round", "Square")
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
		Payload: q1Payload, NonBlocking: true,
	})
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_2-0", ClaimToken: "claim-2",
		Payload: q2Payload, NonBlocking: true,
	})
	req := &leapmuxv1.AnswerControlGroupRequest{
		AgentId:  "agent-1",
		ClientId: "tab-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{
				RequestId:  "codex-async-question-call_1-0",
				ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
				}}},
			},
			{
				RequestId:  "codex-async-question-call_2-0",
				ClaimToken: "claim-2",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "Triangle"}},
				}}},
			},
		},
	}

	response, errs := answerControlGroup(t, d, req)
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	assert.Empty(t, response.GetError())

	// Both control requests are gone and only ONE input is queued.
	pending, err := svc.Output.ListControlRequests(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, pending)

	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, queue.Items[0].Kind)
	assert.Equal(t, "Red · Triangle", queue.Items[0].TextPreview)

	// Resolving the single queued input yields one combined Codex reply envelope and multi-answer supplement.
	dbAgent, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	resolved, err := svc.resolveControlInput(inputqueue.DispatchItem{StoredItem: inputqueue.StoredItem{
		ItemMetadata: inputqueue.ItemMetadata{
			OrderingMetadata: inputqueue.OrderingMetadata{
				ID:      queue.Items[0].ID,
				AgentID: "agent-1",
				Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER,
			},
		},
		Text: "Red · Triangle",
	}}, dbAgent)
	require.NoError(t, err)
	assert.Equal(t,
		"<send_user_message_question_reply>\n"+
			`[{"answer":"Red","question":"Which color?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"},{"answer":"Triangle","question":"Which shape?","questionItemId":"[\"request_user_input_async\",\"call_2\",0]"}]`+
			"\n</send_user_message_question_reply>",
		resolved.text)
	supplement, err := agent.DecodeMessageSupplement(nil, resolved.supplementalContent)
	require.NoError(t, err)
	assert.JSONEq(t,
		`{"request":{"tool_name":"CodexAsyncQuestion","input":{"answers":[{"title":"Which color?","answer":"Red"},{"title":"Which shape?","answer":"Triangle"}]}}}`,
		string(supplement.Supplemental))

	// An identical retry is idempotent and does not enqueue a second input.
	retryResp, retryErrs := answerControlGroup(t, d, req)
	require.Empty(t, retryErrs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, retryResp.GetState())
	queue, err = svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
}

func TestAnswerControlGroup_RejectsConflictWithoutPartialMutation(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))

	q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
		Payload: q1Payload, NonBlocking: true,
	})
	response, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
		AgentId: "agent-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{
				RequestId:  "codex-async-question-call_1-0",
				ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
				}}},
			},
			{
				RequestId:  "codex-async-question-call_2-0",
				ClaimToken: "missing-claim",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "Round"}},
				}}},
			},
		},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, response.GetState())
	assert.Contains(t, response.GetError(), "no longer pending")

	// The first question must remain pending and nothing may be queued.
	pending, err := svc.Output.ListControlRequests(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, "codex-async-question-call_1-0", pending[0].RequestID)
	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	assert.Empty(t, queue.Items)
}

func TestAnswerControlGroup_ValidatesArguments(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	createClaimTestAgent(t, svc, "agent-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))

	_, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{AgentId: "agent-1"})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)

	decision := &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
		Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "Red"}},
	}}}
	_, errs = answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
		AgentId: "agent-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{RequestId: "q1", ClaimToken: "c1", Decision: decision},
			{RequestId: "q1", ClaimToken: "c1", Decision: decision},
		},
	})
	require.Len(t, errs, 1)
	assert.Equal(t, codeInvalidArgument, errs[0].code)
	assert.Contains(t, errs[0].message, "duplicate")

	for _, tc := range []struct {
		name  string
		items []*leapmuxv1.AnswerControlGroupItem
		want  string
	}{
		{
			name: "missing request ID",
			items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "", ClaimToken: "c1", Decision: decision},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision},
			},
			want: "request ID is missing",
		},
		{
			name: "missing claim token",
			items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "q1", ClaimToken: "", Decision: decision},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision},
			},
			want: "claim token is missing",
		},
		{
			name: "missing decision",
			items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "q1", ClaimToken: "c1", Decision: nil},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision},
			},
			want: "requires a decision",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, itemErrs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
				AgentId: "agent-1",
				Items:   tc.items,
			})
			require.Len(t, itemErrs, 1)
			assert.Equal(t, codeInvalidArgument, itemErrs[0].code)
			assert.Contains(t, itemErrs[0].message, tc.want)
		})
	}
}

func TestAnswerControlGroup_SingleItemDelegatesToAnswerControl(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	_, err := svc.InputQueue.SetPaused(ctx, "agent-1", true)
	require.NoError(t, err)

	q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
		Payload: q1Payload, NonBlocking: true,
	})

	response, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
		AgentId: "agent-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{
				RequestId:  "codex-async-question-call_1-0",
				ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
				}}},
			},
		},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())

	queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, queue.Items, 1)
	assert.Equal(t, "Red", queue.Items[0].TextPreview)
}

func TestAnswerControlGroup_RejectsBlockingAndSessionMismatches(t *testing.T) {
	t.Parallel()
	decision := &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
		Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
	}}}

	t.Run("blocking request", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
		q1 := codexAsyncQuestionControlPayload("q1", "call_1", 0, "Which color?", "Red", "Blue")
		q2 := codexAsyncQuestionControlPayload("q2", "call_2", 0, "Which shape?", "Round", "Square")
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q1", ClaimToken: "c1", Payload: q1, NonBlocking: false,
		})
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q2", ClaimToken: "c2", Payload: q2, NonBlocking: true,
		})

		_, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
			AgentId: "agent-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "q1", ClaimToken: "c1", Decision: decision},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision},
			},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
		assert.Contains(t, errs[0].message, "non-blocking")
	})

	t.Run("mixed sessions in group", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
		q1 := codexAsyncQuestionControlPayload("q1", "call_1", 0, "Which color?", "Red", "Blue")
		q2 := codexAsyncQuestionControlPayload("q2", "call_2", 0, "Which shape?", "Round", "Square")
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q1", ClaimToken: "c1", Payload: q1, NonBlocking: true,
		})
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-2", RequestID: "q2", ClaimToken: "c2", Payload: q2, NonBlocking: true,
		})

		_, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
			AgentId: "agent-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "q1", ClaimToken: "c1", Decision: decision},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision},
			},
		})
		require.Len(t, errs, 1)
		assert.Equal(t, codeInvalidArgument, errs[0].code)
		assert.Contains(t, errs[0].message, "same session")
	})

	decision2 := &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
		Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Round"}}},
	}}}

	t.Run("session changed before commit", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-2"}))
		q1 := codexAsyncQuestionControlPayload("q1", "call_1", 0, "Which color?", "Red", "Blue")
		q2 := codexAsyncQuestionControlPayload("q2", "call_2", 0, "Which shape?", "Round", "Square")
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q1", ClaimToken: "c1", Payload: q1, NonBlocking: true,
		})
		createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
			AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "q2", ClaimToken: "c2", Payload: q2, NonBlocking: true,
		})

		resp, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
			AgentId: "agent-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{RequestId: "q1", ClaimToken: "c1", Decision: decision},
				{RequestId: "q2", ClaimToken: "c2", Decision: decision2},
			},
		})
		require.Empty(t, errs)
		assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_CANCELED, resp.GetState())
		assert.Contains(t, resp.GetError(), "no longer active")

		queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		require.NoError(t, err)
		assert.Empty(t, queue.Items)
	})
}

func TestAnswerControlGroup_DispatchesWhenNoTurnIsActive(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	stub := &recordingQuestionAgent{}
	svc.Agents.PutAgentForTest("agent-1", stub)

	q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
	q2Payload := codexAsyncQuestionControlPayload("codex-async-question-call_2-0", "call_2", 0, "Which shape?", "Round", "Square")
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
		Payload: q1Payload, NonBlocking: true,
	})
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_2-0", ClaimToken: "claim-2",
		Payload: q2Payload, NonBlocking: true,
	})

	response, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
		AgentId: "agent-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{
				RequestId:  "codex-async-question-call_1-0",
				ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
				}}},
			},
			{
				RequestId:  "codex-async-question-call_2-0",
				ClaimToken: "claim-2",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Round"}}},
				}}},
			},
		},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())

	require.Eventually(t, func() bool {
		_, sent := stub.deliveries()
		if len(sent) != 1 {
			return false
		}
		queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		return err == nil && len(queue.Items) == 0
	}, inputQueueWait, 10*time.Millisecond, "the grouped answer dispatches as one turn")

	steered, sent := stub.deliveries()
	assert.Empty(t, steered)
	assert.Equal(t, []string{
		"<send_user_message_question_reply>\n" +
			`[{"answer":"Red","question":"Which color?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"},{"answer":"Round","question":"Which shape?","questionItemId":"[\"request_user_input_async\",\"call_2\",0]"}]` +
			"\n</send_user_message_question_reply>",
	}, sent)
}

func TestAnswerControlGroup_SteersIntoActiveTurn(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
	stub := &recordingQuestionAgent{}
	svc.Agents.PutAgentForTest("agent-1", stub)
	_, err := svc.InputQueue.TurnStarted(ctx, "agent-1", true)
	require.NoError(t, err)

	q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
	q2Payload := codexAsyncQuestionControlPayload("codex-async-question-call_2-0", "call_2", 0, "Which shape?", "Round", "Square")
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_1-0", ClaimToken: "claim-1",
		Payload: q1Payload, NonBlocking: true,
	})
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: "agent-1", AgentSessionID: "session-1", RequestID: "codex-async-question-call_2-0", ClaimToken: "claim-2",
		Payload: q2Payload, NonBlocking: true,
	})

	response, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
		AgentId: "agent-1",
		Items: []*leapmuxv1.AnswerControlGroupItem{
			{
				RequestId:  "codex-async-question-call_1-0",
				ClaimToken: "claim-1",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
				}}},
			},
			{
				RequestId:  "codex-async-question-call_2-0",
				ClaimToken: "claim-2",
				Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
					Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Round"}}},
				}}},
			},
		},
	})
	require.Empty(t, errs)
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())

	require.Eventually(t, func() bool {
		steered, _ := stub.deliveries()
		if len(steered) != 1 {
			return false
		}
		queue, err := svc.InputQueue.Snapshot(ctx, "agent-1")
		return err == nil && len(queue.Items) == 0
	}, inputQueueWait, 10*time.Millisecond, "the grouped answer steers into the active turn")

	steered, sent := stub.deliveries()
	assert.Empty(t, sent)
	assert.Equal(t, []string{
		"<send_user_message_question_reply>\n" +
			`[{"answer":"Red","question":"Which color?","questionItemId":"[\"request_user_input_async\",\"call_1\",0]"},{"answer":"Round","question":"Which shape?","questionItemId":"[\"request_user_input_async\",\"call_2\",0]"}]` +
			"\n</send_user_message_question_reply>",
	}, steered)
}
