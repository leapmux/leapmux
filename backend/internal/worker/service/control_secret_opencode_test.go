package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// openCodeSecretRequest is the form of OpenCode's `request_secret` tool, as the
// OpenCode provider stores it. The form holds no field for the value: LeapMux
// shows a secret field of its own, and the provider stores the value in
// OpenCode.
const (
	openCodeSecretRequestID = "opencode:form:ses_1:frm_1"
	openCodeSecretRequest   = `{"type":"form.created","data":{"form":{"id":"frm_1","sessionID":"ses_1","title":"Provide PROBE_API_KEY",
		"metadata":{"kind":"env-secret","name":"PROBE_API_KEY","reason":"The probe needs a key.","defaultScope":"project","projectID":"prj_1"},
		"fields":[{"key":"status","type":"string","required":true,"options":[{"value":"saved","label":"Done, it is added"},{"value":"skipped","label":"Not now"}]},
			{"key":"scope","type":"string","default":"project","options":[{"value":"project","label":"Project"},{"value":"global","label":"Global"}]}]}},
		"request":{"tool_name":"env-secret"}}`
)

func openCodeSecretAnswer(content string) *leapmuxv1.AnswerControlRequest {
	return &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: openCodeSecretRequestID, ClaimToken: "claim-1",
		Decision: agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, content),
	}
}

func TestAnswerControl_ConfirmsAnOpenCodeSaveWithoutAnotherSecret(t *testing.T) {
	t.Parallel()
	payload := `{"savedScope":"global",` + openCodeSecretRequest[1:]
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, openCodeSecretRequestID, payload)

	_, errs := answerControl(t, d, openCodeSecretAnswer(`{"value":"`+testSecret+`","scope":"project"}`))
	require.NotEmpty(t, errs)
	assert.Empty(t, *delivered)
	requireNoTextInWorkerDatabase(t, svc, testSecret)

	response, errs := answerControl(t, d, openCodeSecretAnswer("{}"))
	require.Empty(t, errs)
	require.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	require.Len(t, *delivered, 1)
	assert.JSONEq(t, `{"request_id":"`+openCodeSecretRequestID+`","answer":{}}`, string((*delivered)[0]))
	requireNoControlRequest(t, context.Background(), svc.Output, "agent-1", openCodeSecretRequestID)
}

func TestAnswerControl_SendsAnOpenCodeSecretAndStoresOnlyItsPlaceholder(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, openCodeSecretRequestID, openCodeSecretRequest)

	response, errs := answerControl(t, d, openCodeSecretAnswer(`{"value":"`+testSecret+`","scope":"global"}`))
	require.Empty(t, errs)
	require.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	require.Len(t, *delivered, 1, "the Worker delivers the answer once")
	assert.JSONEq(t, `{"request_id":"`+openCodeSecretRequestID+`","secret":{"value":"`+testSecret+`","scope":"global"}}`, string((*delivered)[0]), "OpenCode's registry receives the secret")

	assert.JSONEq(t, `{"value":"`+agent.SecretPlaceholder+`","scope":"global"}`, storedAnswerDecision(t, svc, openCodeSecretRequestID).GetElicitation().GetContentJson())
	assert.True(t, transcriptHolds(t, svc, agent.SecretPlaceholder), "the transcript row states that the user gave a secret")
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	requireNoControlRequest(t, context.Background(), svc.Output, "agent-1", openCodeSecretRequestID)
}

// The provider returns the reason of a store that fails, after it cancels the
// native form with it. The Worker then records no answer, and the browser shows
// the reason, without the value.
func TestAnswerControl_ShowsTheFailedStoreOfAnOpenCodeSecretWithoutTheSecret(t *testing.T) {
	t.Parallel()
	svc, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, openCodeSecretRequestID, openCodeSecretRequest)
	var delivered [][]byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		delivered = append(delivered, append([]byte(nil), answer.Data...))
		return errors.New("OpenCode refused to store PROBE_API_KEY (HTTP 400)")
	}

	response, errs := answerControl(t, d, openCodeSecretAnswer(`{"value":"`+testSecret+`","scope":"project"}`))
	failure := response.GetError()
	for _, err := range errs {
		failure += err.message
	}
	assert.Contains(t, failure, "OpenCode refused to store PROBE_API_KEY (HTTP 400)")
	assert.NotContains(t, failure, testSecret)
	require.Len(t, delivered, 1)
	assert.Contains(t, string(delivered[0]), testSecret, "the provider received the secret from memory")
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	assert.False(t, transcriptHolds(t, svc, agent.SecretPlaceholder), "no transcript row says that the secret reached OpenCode")
}

// An empty value is no secret that OpenCode can store, so the Worker refuses the
// answer before it delivers anything, and the request stays open.
func TestAnswerControl_RefusesAnEmptyOpenCodeSecret(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE, openCodeSecretRequestID, openCodeSecretRequest)

	response, errs := answerControl(t, d, openCodeSecretAnswer(`{"value":"","scope":"project"}`))
	failure := response.GetError()
	for _, err := range errs {
		failure += err.message
	}
	assert.Contains(t, failure, "OpenCode cannot store an empty value for PROBE_API_KEY")
	assert.Empty(t, *delivered)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", openCodeSecretRequestID)
}
