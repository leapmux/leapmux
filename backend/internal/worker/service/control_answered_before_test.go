package service

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	controlCompleted = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED
	controlDelivered = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED
	controlPending   = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
)

// A click on "Allow and Use Bypass Permissions" must not change the permissions after somebody else
// denied the request. So each call learns whether the answer that counts is its own.
func TestAnswerControl_SaysThatSomebodyElseAnsweredBefore(t *testing.T) {
	t.Parallel()
	devinRequest := `{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"toolCall":{"toolCallId":"call-1","title":"Run"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`
	decide := func(client, option, feedback string) *leapmuxv1.AnswerControlRequest {
		return &leapmuxv1.AnswerControlRequest{Decision: permissionDecisionOf(option, feedback), ClientId: client}
	}
	secret := func(client string) *leapmuxv1.AnswerControlRequest {
		request := secretAnswer(testSecret)
		request.ClientId = client
		return request
	}
	native := func(client string) *leapmuxv1.AnswerControlRequest {
		return &leapmuxv1.AnswerControlRequest{NativeResponse: &leapmuxv1.NativeControlAnswer{Content: []byte(rawClaudeAllow)}, ClientId: client}
	}
	type request struct {
		provider    leapmuxv1.AgentProvider
		id, payload string
	}
	claude := request{leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest}
	devin := request{leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, "jsonrpc:7", devinRequest}
	hermes := request{leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, hermesSudoRequestID, hermesSudoRequest}
	for name, c := range map[string]struct {
		request       request
		first, second *leapmuxv1.AnswerControlRequest
		want          bool
	}{
		"another device after a denial":     {claude, decide("phone", "deny", ""), decide("desktop", "once", ""), true},
		"another device, the same decision": {claude, decide("phone", "once", ""), decide("desktop", "once", ""), true},
		"the same call again":               {claude, decide("phone", "deny", ""), decide("phone", "deny", ""), false},
		"another decision of one device":    {claude, decide("phone", "deny", ""), decide("phone", "once", ""), true},
		// The command line states no ID, so nobody can say that both calls come from one client.
		"a client without an ID":             {claude, decide("", "deny", ""), decide("", "deny", ""), true},
		"the same reason again":              {devin, decide("phone", "no", "Use the other file."), decide("phone", "no", "Use the other file."), false},
		"another reason":                     {devin, decide("phone", "no", "Use the other file."), decide("phone", "no", "Stop."), true},
		"the same native answer again":       {claude, native("phone"), native("phone"), false},
		"a native answer after a denial":     {claude, decide("phone", "deny", ""), native("phone"), true},
		"a native answer of another device":  {claude, native("phone"), native("desktop"), true},
		"the same secret again":              {hermes, secret("phone"), secret("phone"), false},
		"a secret of another device":         {hermes, secret("phone"), secret("desktop"), true},
		"a decision that the prompt refuses": {claude, decide("phone", "deny", ""), decide("phone", "forever", ""), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, closed := range []bool{false, true} {
				svc, d, delivered := answerControlFixture(t, c.request.provider, c.request.id, c.request.payload)
				call := func(request *leapmuxv1.AnswerControlRequest) *leapmuxv1.AnswerControlResponse {
					t.Helper()
					request = proto.CloneOf(request)
					request.AgentId, request.RequestId, request.ClaimToken = "agent-1", c.request.id, "claim-1"
					response, errs := answerControl(t, d, request)
					require.Empty(t, errs)
					require.Empty(t, response.GetError())
					assert.Equal(t, controlCompleted, response.GetState())
					return response
				}
				assert.False(t, call(c.first).GetAnsweredBefore(), "the first answer")
				if closed {
					_, err := svc.Queries.CloseAgent(t.Context(), "agent-1")
					require.NoError(t, err)
				}
				assert.Equal(t, c.want, call(c.second).GetAnsweredBefore(), "closed: %v", closed)
				assert.Len(t, *delivered, 1, "the agent gets one answer")
				requireNoTextInWorkerDatabase(t, svc, testSecret)
			}
		})
	}
}

// LeapMux answers the prompt of a plain memory command itself (automatic_answer.go).
func TestAnswerControl_AnAnswerOfLeapMuxIsOneOfSomebodyElse(t *testing.T) {
	t.Parallel()
	svc, d, _ := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	request := &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""), ClientId: "phone",
	}
	first, err := svc.answerControlBy(row, request, true)
	require.NoError(t, err)
	assert.False(t, first.GetAnsweredBefore())
	second, errs := answerControl(t, d, request)
	require.Empty(t, errs)
	assert.Equal(t, controlCompleted, second.GetState())
	assert.True(t, second.GetAnsweredBefore())
}

// answerReads lets a test act at a read of the stored answer.
type answerReads struct {
	db.DBTX
	// at gets the number of the read, from 1 on. It returns the context and the agent for the read.
	at    func(read int) (context.Context, string)
	reads int
}

func (r *answerReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.HasPrefix(query, "-- name: GetControlResponseAnswer :one") {
		r.reads++
		ctx, args[0] = r.at(r.reads)
	}
	return r.DBTX.QueryRowContext(ctx, query, args...)
}

// The Worker delivered the answer, and then it cannot read whose answer counts. The caller must not
// take the answer for its own, because it can change the permissions after it.
func TestAnswerControl_WhenNobodyKnowsWhoseAnswerCounts(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	failed, cancel := context.WithCancel(t.Context())
	cancel()
	stored := svc.Queries
	svc.Queries = db.New(&answerReads{DBTX: svc.DB, at: func(int) (context.Context, string) {
		answer, err := stored.GetControlResponseAnswer(t.Context(), db.GetControlResponseAnswerParams{AgentID: "agent-1", RequestID: "req-1", ClaimToken: "claim-1"})
		if err == nil && answer.State == storedStateCompleted {
			return failed, "agent-1"
		}
		return t.Context(), "agent-1"
	}})
	response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
		AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""), ClientId: "phone",
	})
	require.Empty(t, errs)
	assert.Len(t, *delivered, 1)
	assert.Equal(t, controlCompleted, response.GetState())
	assert.True(t, response.GetAnsweredBefore())
	assert.Equal(t, "read whose answer counts: context canceled", response.GetError())
}

// Another device answers after this call looked for an answer, and before it looks for the request. The
// request is gone then, and the state describes the other answer.
func TestAnswerControl_AnAnswerBetweenTheTwoReads(t *testing.T) {
	t.Parallel()
	svc, d, delivered := answerControlFixture(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, "req-1", claudeEditRequest)
	answer := func(client, option string) *leapmuxv1.AnswerControlResponse {
		response, errs := answerControl(t, d, &leapmuxv1.AnswerControlRequest{
			AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf(option, ""), ClientId: client,
		})
		require.Empty(t, errs)
		return response
	}
	svc.Queries = db.New(&answerReads{DBTX: svc.DB, at: func(read int) (context.Context, string) {
		if read == 1 {
			assert.False(t, answer("phone", "deny").GetAnsweredBefore())
			return t.Context(), "no answer at the time of this read"
		}
		return t.Context(), "agent-1"
	}})
	response := answer("desktop", "once")
	assert.Equal(t, controlCompleted, response.GetState())
	assert.True(t, response.GetAnsweredBefore())
	assert.Empty(t, response.GetError())
	assert.Len(t, *delivered, 1)
}

// Several devices can pass the first check together. Only the one whose answer the Worker stored has
// answered the request.
func TestAnswerControl_AtTheSameMoment(t *testing.T) {
	t.Parallel()
	_, d, recorder := answerDeliveryFixture(t)
	responses := make([]*leapmuxv1.AnswerControlResponse, 8)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range responses {
		wg.Go(func() {
			<-start
			responses[i], _ = answerControl(t, d, &leapmuxv1.AnswerControlRequest{
				AgentId: "agent-1", RequestId: "req-1", ClaimToken: "claim-1", Decision: permissionDecisionOf("once", ""), ClientId: "tab-" + string(rune('a'+i)),
			})
		})
	}
	close(start)
	wg.Wait()
	own := 0
	for _, response := range responses {
		require.NotNil(t, response)
		assert.Empty(t, response.GetError())
		if response.GetAnsweredBefore() {
			// The Worker can still send or record the answer of the other device at this moment.
			assert.Contains(t, []leapmuxv1.ControlResponseState{controlPending, controlDelivered, controlCompleted}, response.GetState())
			continue
		}
		own++
		assert.Equal(t, controlCompleted, response.GetState())
	}
	assert.Equal(t, 1, own)
	assert.Len(t, recorder.delivered(), 1)
}

func TestAnswerControlGroup_SaysThatSomebodyElseAnsweredBefore(t *testing.T) {
	t.Parallel()
	question := func(text string) *leapmuxv1.ControlDecision {
		return &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
			Answers: []*leapmuxv1.QuestionAnswer{{CustomText: text}},
		}}}
	}
	group := func(client string, texts ...string) *leapmuxv1.AnswerControlGroupRequest {
		request := &leapmuxv1.AnswerControlGroupRequest{AgentId: "agent-1", ClientId: client}
		for i, text := range texts {
			name := string(rune('1' + i))
			request.Items = append(request.Items, &leapmuxv1.AnswerControlGroupItem{
				RequestId: "codex-async-question-call_" + name + "-0", ClaimToken: "claim-" + name, Decision: question(text),
			})
		}
		return request
	}
	for name, c := range map[string]struct {
		first, second *leapmuxv1.AnswerControlGroupRequest
		want          bool
	}{
		"another device":                   {group("phone", "Red", "Round"), group("desktop", "Red", "Round"), true},
		"the same call again":              {group("phone", "Red", "Round"), group("phone", "Red", "Round"), false},
		"another answer of one device":     {group("phone", "Red", "Round"), group("phone", "Red", "Square"), true},
		"one question, another device":     {group("phone", "Red"), group("desktop", "Blue"), true},
		"one question, the same again":     {group("phone", "Red"), group("phone", "Red"), false},
		"a client without an ID, twice":    {group("", "Red", "Round"), group("", "Red", "Round"), true},
		"the group, then one of its items": {group("phone", "Red", "Round"), group("desktop", "Red"), true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, closed := range []bool{false, true} {
				svc, d, _ := setupTestService(t)
				require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
					ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				}))
				require.NoError(t, svc.Queries.UpdateAgentSessionID(t.Context(), db.UpdateAgentSessionIDParams{ID: "agent-1", AgentSessionID: "session-1"}))
				pauseQueue(t, svc)
				for i, item := range c.first.GetItems() {
					createTestControlRequest(t, t.Context(), svc.Output, testControlRequestParams{
						AgentID: "agent-1", AgentSessionID: "session-1", RequestID: item.GetRequestId(), ClaimToken: item.GetClaimToken(), NonBlocking: true,
						Payload: codexAsyncQuestionControlPayload(item.GetRequestId(), "call_"+string(rune('1'+i)), 0, "Which one?", "Red", "Blue"),
					})
				}
				call := func(request *leapmuxv1.AnswerControlGroupRequest) *leapmuxv1.AnswerControlGroupResponse {
					t.Helper()
					response, errs := answerControlGroup(t, d, request)
					require.Empty(t, errs)
					require.Empty(t, response.GetError())
					assert.Equal(t, controlCompleted, response.GetState())
					return response
				}
				assert.False(t, call(c.first).GetAnsweredBefore(), "the first answer")
				if closed {
					_, err := svc.Queries.CloseAgent(t.Context(), "agent-1")
					require.NoError(t, err)
				}
				assert.Equal(t, c.want, call(c.second).GetAnsweredBefore(), "closed: %v", closed)
			}
		})
	}
}
