package semanticevents

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestAgentFactKeepsZeroToolCallsAndRejectsEmptyInput(t *testing.T) {
	t.Parallel()
	var calls int32
	input := AgentFactInput{
		Activity: &AgentActivityFact{
			State:     leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE,
			ToolCalls: &calls,
		},
	}
	activity := AgentFact(input, nil).GetAgentActivity()
	require.NotNil(t, activity)
	require.NotNil(t, activity.ToolCalls)
	assert.Zero(t, activity.GetToolCalls())
	calls = 5
	assert.Zero(t, activity.GetToolCalls())
	assert.Nil(t, AgentFact(AgentFactInput{}, nil))
	assert.Nil(t, AgentFact(AgentFactInput{Activity: &AgentActivityFact{}}, nil))
}

func TestAgentFactProjectsRequestDetailsWithoutStoringTheClaimOrPayload(t *testing.T) {
	t.Parallel()
	request := &leapmuxv1.AgentControlRequest{
		RequestId: "provider request", ClaimToken: "secret live claim", Payload: []byte("raw provider request"),
		ResponseState: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_READY,
		Prompt: &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{
			Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_MALFORMED,
		}},
	}
	input := AgentFactInput{ControlRequest: request}
	derive := func(claim string) []byte {
		assert.Equal(t, request.ClaimToken, claim)
		return []byte("derived identity")
	}
	fact := AgentFact(input, derive)
	record := fact.GetAgentRequest()
	require.NotNil(t, record)
	assert.Equal(t, request.RequestId, record.GetRequestId())
	assert.Equal(t, leapmuxv1.SemanticControlPromptKind_SEMANTIC_CONTROL_PROMPT_KIND_UNREADABLE, record.GetPromptKind())
	assert.Equal(t, "LeapMux cannot read it (malformed)", record.GetDetail())
	assert.True(t, record.GetBlocking())
	raw, err := proto.Marshal(fact)
	require.NoError(t, err)
	assert.False(t, bytes.Contains(raw, request.GetPayload()))
	assert.False(t, bytes.Contains(raw, []byte(request.GetClaimToken())))
	assert.Contains(t, string(raw), "derived identity")

	request.ResponseState = leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_PENDING
	assert.Nil(t, AgentFact(input, derive))
	ended := AgentFact(AgentFactInput{
		ControlCancel: &AgentControlCancelFact{
			RequestID:     request.RequestId,
			ClaimToken:    request.ClaimToken,
			ResponseState: leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED,
		},
	}, derive).GetAgentRequestEnded()
	require.NotNil(t, ended)
	assert.Equal(t, record.GetRequestInstance(), ended.GetRequestInstance())
	assert.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, ended.GetState())
}

func TestPromptDetailOmitsEmptyFaultAndTruncatesNormalizedRunes(t *testing.T) {
	t.Parallel()
	unreadableUnspecified := &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{
		Unreadable: leapmuxv1.ControlPayloadFault_CONTROL_PAYLOAD_FAULT_UNSPECIFIED,
	}}
	assert.Equal(t, "LeapMux cannot read it", PromptDetail(unreadableUnspecified))

	unreadableUnknown := &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Unreadable{
		Unreadable: leapmuxv1.ControlPayloadFault(999),
	}}
	assert.Equal(t, "LeapMux cannot read it", PromptDetail(unreadableUnknown))

	exact := strings.Repeat("가", promptDetailLength)
	assert.Equal(t, exact, PromptDetail(&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{
		Permission: &leapmuxv1.PermissionPrompt{Title: "  " + exact + "   "},
	}}))

	over := strings.Repeat("가", promptDetailLength-1) + "  나  다"
	want := strings.Repeat("가", promptDetailLength-1) + "…"
	assert.Equal(t, want, PromptDetail(&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{
		Permission: &leapmuxv1.PermissionPrompt{Title: over},
	}}))

	words := "  first\t\n  second   third  "
	assert.Equal(t, "first second third", PromptDetail(&leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{
		Permission: &leapmuxv1.PermissionPrompt{Title: words},
	}}))
}

func TestFactTabTypeCoversEverySemanticTabFactEventVariant(t *testing.T) {
	t.Parallel()
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, FactTabType(nil))
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, FactTabType(&leapmuxv1.SemanticTabFact{}))

	oneof := (&leapmuxv1.SemanticTabFact{}).ProtoReflect().Descriptor().Oneofs().ByName("event")
	require.NotNil(t, oneof)
	fields := oneof.Fields()
	require.Positive(t, fields.Len())
	for i := range fields.Len() {
		field := fields.Get(i)
		fact := &leapmuxv1.SemanticTabFact{}
		ref := fact.ProtoReflect()
		ref.Set(field, ref.NewField(field))
		got := FactTabType(fact)
		assert.NotEqual(t, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, got,
			"FactTabType must classify SemanticTabFact.event field %q", field.Name())
	}
}

func TestSummarizeTodos_CountsFailedAndExcludesSkippedAndDeleted(t *testing.T) {
	t.Parallel()
	summary := SummarizeTodos([]*leapmuxv1.TodoItem{
		{Content: "Done step", Status: leapmuxv1.TodoStatus_TODO_STATUS_COMPLETED},
		{Content: "Active step", ActiveForm: "Working on active step", Status: leapmuxv1.TodoStatus_TODO_STATUS_IN_PROGRESS},
		{Content: "Pending step", Status: leapmuxv1.TodoStatus_TODO_STATUS_PENDING},
		{Content: "Blocked step", Status: leapmuxv1.TodoStatus_TODO_STATUS_BLOCKED},
		{Content: "Failed step", Status: leapmuxv1.TodoStatus_TODO_STATUS_FAILED},
		{Content: "Skipped step", Status: leapmuxv1.TodoStatus_TODO_STATUS_SKIPPED},
		{Content: "Deleted step", Status: leapmuxv1.TodoStatus_TODO_STATUS_DELETED},
	})
	assert.Equal(t, int32(5), summary.GetTotal())
	assert.Equal(t, int32(1), summary.GetCompleted())
	assert.Equal(t, int32(1), summary.GetInProgress())
	assert.Equal(t, "Working on active step", summary.GetCurrent())
}
