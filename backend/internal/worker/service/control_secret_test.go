package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// hermesSudoRequest is a request of Hermes for the sudo password, as the provider
// stores it.
const (
	hermesSudoRequest   = `{"id":"srq-1","method":"sudo","params":{"session_id":"s1","command":"sudo ls"}}`
	hermesSudoRequestID = "hermes:request:srq-1"
	testSecret          = "hunter2-must-not-be-stored"
)

func secretAnswer(value string) *leapmuxv1.AnswerControlRequest {
	return &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: hermesSudoRequestID, ClaimToken: "claim-1",
		Decision: agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, value),
	}
}

func TestAnswerControl_SendsASecretAndStoresOnlyItsPlaceholder(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, hermesSudoRequestID, hermesSudoRequest)

	response, errs := answerControl(t, d, secretAnswer(testSecret))
	require.Empty(t, errs)
	require.Empty(t, response.GetError())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, response.GetState())
	require.Len(t, *delivered, 1, "the Worker delivers the answer once")
	assert.JSONEq(t, `{"value":"`+testSecret+`"}`, string(agent.DecodeControlInnerResponse((*delivered)[0])), "the agent receives the secret")

	assert.Equal(t, agent.SecretPlaceholder, storedAnswerDecision(t, svc, hermesSudoRequestID).GetDialog().GetValue())
	assert.True(t, transcriptHolds(t, svc, agent.SecretPlaceholder), "the transcript row states that the user gave a secret")
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	requireNoControlRequest(t, context.Background(), svc.Output, "agent-1", hermesSudoRequestID)
}

func TestAnswerControl_StoresAnEmptySecretAsTheSkipThatItIs(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, hermesSudoRequestID, hermesSudoRequest)

	response, errs := answerControl(t, d, secretAnswer(""))
	require.Empty(t, errs)
	require.Empty(t, response.GetError())
	require.Len(t, *delivered, 1)
	assert.JSONEq(t, `{"value":""}`, string(agent.DecodeControlInnerResponse((*delivered)[0])))
	assert.Empty(t, storedAnswerDecision(t, svc, hermesSudoRequestID).GetDialog().GetValue(), "an empty value is no secret")
}

func TestAnswerControl_RefusesASecretOfTwoLines(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, hermesSudoRequestID, hermesSudoRequest)

	_, errs := answerControl(t, d, secretAnswer(testSecret+"\nsecond"))
	require.Len(t, errs, 1)
	assert.NotContains(t, errs[0].message, testSecret, "the error must not repeat the secret")
	assert.Empty(t, *delivered)
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", hermesSudoRequestID)
}

// A delivery that fails records no answer, and the browser shows the reason of the
// failure, without the secret.
func TestAnswerControl_ShowsAFailedDeliveryOfASecretWithoutTheSecret(t *testing.T) {
	t.Parallel()
	svc, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, hermesSudoRequestID, hermesSudoRequest)
	var delivered [][]byte
	svc.sendControlResponseFn = func(_ string, answer agent.RawInput) error {
		delivered = append(delivered, append([]byte(nil), answer.Data...))
		return errors.New("Hermes refused the answer")
	}

	response, errs := answerControl(t, d, secretAnswer(testSecret))
	failure := response.GetError()
	for _, err := range errs {
		failure += err.message
	}
	assert.Contains(t, failure, "Hermes refused the answer")
	assert.NotContains(t, failure, testSecret)
	require.Len(t, delivered, 1)
	assert.Contains(t, string(delivered[0]), testSecret, "the agent received the secret from memory")
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	assert.False(t, transcriptHolds(t, svc, agent.SecretPlaceholder), "no transcript row says that the secret reached the agent")
}

// secretFollowUpProvider delivers a secret dialog's value in a message to the agent,
// beside the answer or as the resolution's follow-up, as no real provider does. The
// input queue stores each message, so the Worker must refuse such an answer.
type secretFollowUpProvider struct {
	agent.ProviderDefaults
	inResolution bool
	omitRedacted bool
}

func (secretFollowUpProvider) ReadControlRequest(agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
		Title: "Password", Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET,
	}}}
}

func (p secretFollowUpProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	value := input.Decision.GetDialog().GetValue()
	if p.omitRedacted && value == agent.SecretPlaceholder {
		return agent.ControlAnswer{}, nil
	}
	answer := agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, map[string]string{"value": value})}
	if !p.inResolution && !p.omitRedacted {
		answer.FollowUp = value
	}
	return answer, nil
}

func (p secretFollowUpProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	resolution := agent.ControlResponseResolution{Content: ctx.ResponseContent}
	if p.inResolution {
		resolution.LeapMuxOwned = true
		resolution.FollowUp = agent.ControlFollowUp{Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_QUESTION_ANSWER, Text: string(ctx.ResponseContent)}
	}
	return resolution
}

func TestRedactWorkerAnswer_RefusesASecretInAFollowUp(t *testing.T) {
	t.Parallel()
	plugin := secretFollowUpProvider{}
	input := agent.ControlAnswerInput{
		Prompt:   plugin.ReadControlRequest(agent.ControlRequestInput{}),
		Decision: agenttest.DialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, testSecret),
	}
	answer, err := plugin.AnswerControlRequest(input)
	require.NoError(t, err)
	chosen := workerAnswer{}
	err = redactWorkerAnswer(plugin, controlResponseRequestMetadata{}, input, answer, &chosen)
	require.ErrorIs(t, err, errSecretOutsideTheAnswer)
	assert.NotContains(t, err.Error(), testSecret)
}

func TestAnswerControl_RefusesASecretThatTheResolutionQueues(t *testing.T) {
	t.Parallel()
	checkRefusedSecret(t, secretFollowUpProvider{inResolution: true})
}

func TestAnswerControl_RefusesAnEmptyRedactedAnswer(t *testing.T) {
	t.Parallel()
	checkRefusedSecret(t, secretFollowUpProvider{omitRedacted: true})
}

func checkRefusedSecret(t *testing.T, plugin secretFollowUpProvider) {
	t.Helper()
	registry := registryWithPlugin(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, plugin)
	svc, d, _ := setupTestService(t, withRegistry(registry))
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES,
	}))
	createTestControlRequest(t, context.Background(), svc.Output, testControlRequestParams{
		AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1", Payload: []byte(`{"request_id":"req-1"}`),
	})
	var delivered int
	svc.sendControlResponseFn = func(string, agent.RawInput) error {
		delivered++
		return nil
	}

	request := secretAnswer(testSecret)
	request.RequestId = "req-1"
	response, errs := answerControl(t, d, request)
	refusal := response.GetError()
	for _, err := range errs {
		refusal += err.message
	}
	assert.Contains(t, refusal, errSecretOutsideTheAnswer.Error())
	assert.NotContains(t, refusal, testSecret)
	assert.Zero(t, delivered)
	requireNoTextInWorkerDatabase(t, svc, testSecret)
	requireLookupControlRequest(t, context.Background(), svc.Output, "agent-1", "req-1")
}

// transcriptHolds reports whether a transcript row of agent-1 holds text.
func transcriptHolds(t *testing.T, svc *Service, text string) bool {
	t.Helper()
	for _, plain := range transcriptTexts(t, svc) {
		if strings.Contains(plain, text) {
			return true
		}
	}
	return false
}

// transcriptTexts returns the decompressed content and supplemental content of each
// transcript row of agent-1.
func transcriptTexts(t *testing.T, svc *Service) []string {
	t.Helper()
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: "agent-1", Limit: 1000})
	require.NoError(t, err)
	var texts []string
	for _, row := range rows {
		content, err := msgcodec.Decompress(row.Content, row.ContentCompression)
		require.NoError(t, err)
		supplement, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
		require.NoError(t, err)
		texts = append(texts, string(content), string(supplement))
	}
	return texts
}

// requireNoTextInWorkerDatabase fails when any column of any table holds text,
// and when a compressed transcript row holds it.
func requireNoTextInWorkerDatabase(t *testing.T, svc *Service, text string) {
	t.Helper()
	ctx := context.Background()
	tableRows, err := svc.DB.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	require.NoError(t, err)
	var tables []string
	for tableRows.Next() {
		var name string
		require.NoError(t, tableRows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, tableRows.Err())
	require.NoError(t, tableRows.Close())
	require.NotEmpty(t, tables)
	for _, table := range tables {
		requireNoTextInTable(t, svc.DB, table, text)
	}
	for _, plain := range transcriptTexts(t, svc) {
		assert.NotContains(t, plain, text, "a transcript row holds the text")
	}
}

func requireNoTextInTable(t *testing.T, sdb *sql.DB, table, text string) {
	t.Helper()
	rows, err := sdb.QueryContext(context.Background(), `SELECT * FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	columns, err := rows.Columns()
	require.NoError(t, err)
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		require.NoError(t, rows.Scan(targets...))
		for i, value := range values {
			switch value := value.(type) {
			case []byte:
				assert.NotContains(t, string(value), text, "%s.%s holds the text", table, columns[i])
			case string:
				assert.NotContains(t, value, text, "%s.%s holds the text", table, columns[i])
			}
		}
	}
	require.NoError(t, rows.Err())
}
