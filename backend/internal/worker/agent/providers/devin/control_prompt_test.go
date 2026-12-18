package devin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// devinOptionFixture holds each permission option as Devin states it.
var devinOptionFixture = map[string]map[string]any{
	"allow_once":           {"optionId": "allow_once", "name": "Allow", "kind": "allow_once"},
	"allow_session":        {"optionId": "allow_session", "name": "Yes, allow `exit` commands (this session)", "kind": "allow_always"},
	"allow_always":         {"optionId": "allow_always", "name": "Yes, always allow `exit` commands in `proj`", "kind": "allow_always"},
	"allow_always_global":  {"optionId": "allow_always_global", "name": "Yes, always allow `exit` commands in all projects", "kind": "allow_always"},
	"allow_all_fetches":    {"optionId": "allow_all_fetches", "name": "Yes, allow all web fetches", "kind": "allow_always"},
	"allow_server_session": {"optionId": "allow_server_session", "name": "Yes, allow all tools of `docs` (this session)", "kind": "allow_always"},
	"allow_server_always":  {"optionId": "allow_server_always", "name": "Yes, always allow all tools of `docs`", "kind": "allow_always"},
	"switch_bypass":        {"optionId": "switch_bypass", "name": "Yes, switch to bypass mode", "kind": "allow_always"},
	"reject_once":          {"optionId": "reject_once", "name": "Reject", "kind": "reject_once"},
	"plan_accept_edits":    {"optionId": "plan_accept_edits", "name": "Yes, implement plan and accept edits", "kind": "allow_once"},
	"plan_bypass":          {"optionId": "plan_bypass", "name": "Yes, implement plan and bypass permissions", "kind": "allow_once"},
}

// permissionRequest builds one permission request with the options of the given ids.
func permissionRequest(t *testing.T, id any, toolCallID string, metadata map[string]any, optionIDs ...string) []byte {
	t.Helper()
	options := make([]any, 0, len(optionIDs))
	for _, optionID := range optionIDs {
		require.Contains(t, devinOptionFixture, optionID)
		options = append(options, devinOptionFixture[optionID])
	}
	return agenttest.MustJSON(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission", "params": map[string]any{
		"sessionId": devinTestSession, "toolCall": withMeta(map[string]any{"toolCallId": toolCallID}, metadata), "options": options,
	}})
}

// spanInput returns a control request input whose tool call has one stored row.
func spanInput(t *testing.T, payload []byte, toolCallID string, row map[string]any) agent.ControlRequestInput {
	t.Helper()
	input := agent.NewControlRequestInput(payload)
	original := agenttest.MustJSON(t, row)
	input.SpanRequest = func(spanID string) (agent.MessageContent, bool) {
		return agent.MessageContent{Original: original}, spanID == toolCallID
	}
	return input
}

func permissionOf(t *testing.T, prompt *leapmuxv1.ControlPrompt) *leapmuxv1.PermissionPrompt {
	t.Helper()
	permission := prompt.GetPermission()
	require.NotNil(t, permission, "%v", prompt)
	return permission
}

// Devin gives one kind to every lasting approval, so the id decides the reach of each one.
func TestReadControlRequest_DevinPermissionOptionsStateTheirReach(t *testing.T) {
	t.Parallel()
	payload := permissionRequest(t, "u1", "call_7", map[string]any{devinMetaPermissionReason: "only in smart mode"},
		"allow_once", "allow_session", "allow_always", "allow_always_global", "switch_bypass", "reject_once")

	permission := permissionOf(t, agenttest.ControlPromptOf(devinProvider{}, payload))

	assert.Equal(t, "only in smart mode", permission.GetReason())
	options := permission.GetOptions()
	require.Equal(t, []string{"allow_once", "allow_session", "allow_always", "allow_always_global", "switch_bypass", "reject_once"}, agenttest.PermissionOptionIDs(options))
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_SESSION, options[1].GetScope())
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_PROJECT, options[2].GetScope())
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_USER, options[3].GetScope())
	assert.Equal(t, "Always allow `exit` commands in `proj`", options[2].GetName())
	for _, option := range options[1:4] {
		assert.Equal(t, leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS, option.GetKind())
	}
	bypass := options[4]
	assert.Equal(t, leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER, bypass.GetKind(), "the switch is no scope of this one command")
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_UNSPECIFIED, bypass.GetScope())
	assert.Equal(t, "Allow and switch to Bypass Permissions", bypass.GetName())
	assert.Equal(t, leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, options[5].GetKind())
}

func TestReadControlRequest_DevinPermissionOptionsOfOtherTools(t *testing.T) {
	t.Parallel()
	payload := permissionRequest(t, 3, "call_7", nil, "allow_once", "allow_session", "allow_always", "allow_server_session", "allow_server_always", "allow_all_fetches")

	options := permissionOf(t, agenttest.ControlPromptOf(devinProvider{}, payload)).GetOptions()

	require.Len(t, options, 7, "a request without a refusal gets a cancel of LeapMux's")
	assert.Equal(t, leapmuxv1.PermissionScope_PERMISSION_SCOPE_UNSPECIFIED, options[2].GetScope(), "without a rule for every project, Devin states no reach")
	assert.Equal(t, "Always", options[2].GetScopeLabel())
	for _, server := range options[3:5] {
		assert.Equal(t, leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER, server.GetKind(), "an approval of a whole server is no scope of one tool")
	}
	assert.Equal(t, "All fetches", options[5].GetScopeLabel())
}

func TestReadControlRequest_DevinPermissionTitleStatesTheRequest(t *testing.T) {
	t.Parallel()
	payload := permissionRequest(t, 3, "call_7", nil, "allow_once", "reject_once")
	for name, tc := range map[string]struct {
		tool  string
		input any
		want  string
	}{
		"command":                        {"exec", map[string]any{"command": "touch x"}, "Run a command"},
		"write":                          {"write", map[string]any{"file_path": "/a"}, "Write a file"},
		"first frame of an MCP call":     {"mcp_call_tool", map[string]any{"server_name": "docs", "tool_name": "search"}, "Call search of the MCP server docs"},
		"validated frame of an MCP call": {"mcp__docs__search_all", map[string]any{"q": 1}, "Call search_all of the MCP server docs"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			row := toolCall("call_7", tc.tool, tc.input, nil)
			row["title"] = "Ran touch"
			permission := permissionOf(t, devinProvider{}.ReadControlRequest(spanInput(t, payload, "call_7", row)))
			assert.Equal(t, tc.want, permission.GetTitle(), "the title of Devin describes the finished call")
		})
	}
	t.Run("another tool keeps the title of Devin", func(t *testing.T) {
		t.Parallel()
		row := toolCall("call_7", "skill", map[string]any{}, nil)
		row["title"] = "Use a skill"
		assert.Equal(t, "Use a skill", permissionOf(t, devinProvider{}.ReadControlRequest(spanInput(t, payload, "call_7", row))).GetTitle())
	})
}

func TestDevinMCPTool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, input, server, name string
		found                     bool
	}{
		{"mcp__docs__search__deep", `{}`, "docs", "search__deep", true},
		{"mcp__docs", `{}`, "", "", false},
		{"mcp____x", `{}`, "", "", false},
		{"mcp__docs__", `{}`, "", "", false},
		{"mcp_call_tool", `{"server_name":"docs","tool_name":"x"}`, "docs", "x", true},
		{"mcp_call_tool", `{"server_name":"docs"}`, "", "", false},
		{"mcp_call_tool", `not JSON`, "", "", false},
		{"exec", `{"server_name":"docs","tool_name":"x"}`, "", "", false},
	} {
		server, name, found := devinMCPTool(tc.tool, tc.input)
		assert.Equal(t, tc.found, found, tc.tool)
		if found {
			assert.Equal(t, tc.server, server)
			assert.Equal(t, tc.name, name)
		}
	}
}

func TestDevinOptionName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"Yes, allow it": "Allow it", "Yes, ": "Yes, ", "Yes": "Yes", "Allow": "Allow", "": "", "Yes, é": "É",
	} {
		assert.Equal(t, want, devinOptionName(name))
	}
}

func TestReadControlRequest_DevinUnknownRequestIsUnrecognized(t *testing.T) {
	t.Parallel()
	prompt := agenttest.ControlPromptOf(devinProvider{}, []byte(`{"jsonrpc":"2.0","id":1,"method":"_cognition.ai/ask","params":{}}`))
	agenttest.RequireProto(t, agent.UnrecognizedControlPrompt(), prompt)
}

// questionRequest builds the form of the agent's own question. Question q1 takes several choices.
func questionRequest(t *testing.T, allowOther bool) []byte {
	t.Helper()
	choice := func(value, title, description string) map[string]any {
		option := map[string]any{"const": value}
		if title != "" {
			option["title"] = title
		}
		return withMeta(option, map[string]any{devinMetaDescription: description})
	}
	return agenttest.MustJSON(t, map[string]any{"jsonrpc": "2.0", "id": "u-1", "method": contracts.MCPElicitationMethodACP, "params": map[string]any{
		"mode": "form", "sessionId": devinTestSession, "message": "Which colour?",
		"requestedSchema": map[string]any{"type": "object", "required": []string{"q0", "q1", "q10"}, "properties": map[string]any{
			"q10":  map[string]any{"type": "string", "title": "Last", "oneOf": []any{choice("", "", ""), choice("x", "", "")}},
			"q1":   map[string]any{"type": "array", "title": "Sizes", "description": "Which sizes?", "items": map[string]any{"anyOf": []any{choice("S", "Small", "tiny"), choice("L", "Large", "")}}},
			"q0":   map[string]any{"type": "string", "title": "Colour", "description": "Which colour?", "oneOf": []any{choice("Red", "Red", "Warm"), choice("Blue", "Blue", "Cold")}},
			"note": map[string]any{"type": "string"},
		}},
		"_meta": map[string]any{devinMetaToolCallID: "call_1", devinMetaAllowOther: allowOther},
	}})
}

func TestReadControlRequest_DevinQuestion(t *testing.T) {
	t.Parallel()
	questions := agenttest.ControlPromptOf(devinProvider{}, questionRequest(t, true)).GetQuestion().GetQuestions()
	require.Len(t, questions, 3, "a property that is no question is left out")
	assert.Equal(t, []string{"q0", "q1", "q10"}, []string{questions[0].GetId(), questions[1].GetId(), questions[2].GetId()}, "in the order of their numbers")
	assert.Equal(t, "Colour", questions[0].GetHeader())
	assert.Equal(t, "Which colour?", questions[0].GetQuestion())
	assert.True(t, questions[0].GetAllowCustomText())
	assert.False(t, questions[0].GetMultiSelect())
	require.Len(t, questions[0].GetOptions(), 2)
	assert.Equal(t, "Warm", questions[0].GetOptions()[0].GetDescription())
	assert.True(t, questions[1].GetMultiSelect())
	assert.Equal(t, "S", questions[1].GetOptions()[0].GetValue())
	assert.Equal(t, "Small", questions[1].GetOptions()[0].GetLabel())
	assert.Equal(t, "Last", questions[2].GetQuestion(), "the title stands in for a missing description")
	require.Len(t, questions[2].GetOptions(), 1, "a choice without a value is no choice")
	assert.Equal(t, "x", questions[2].GetOptions()[0].GetLabel())
	assert.False(t, agenttest.ControlPromptOf(devinProvider{}, questionRequest(t, false)).GetQuestion().GetQuestions()[0].GetAllowCustomText())
}

// mcpForm is the form of an MCP server. It uses the method of a question and states no tool call.
const mcpForm = `{"jsonrpc":"2.0","id":4,"method":"elicitation/create","params":{"mode":"form","sessionId":"session-1","message":"Who are you?","requestedSchema":{"type":"object","properties":{"name":{"type":"string","title":"Name"}},"required":["name"]}}}`

func TestReadControlRequest_DevinMCPFormIsNoQuestion(t *testing.T) {
	t.Parallel()
	prompt := agenttest.ControlPromptOf(devinProvider{}, []byte(mcpForm))
	require.NotNil(t, prompt.GetElicitation())
	assert.Equal(t, "Who are you?", prompt.GetElicitation().GetMessage())
}

func resultOf(t *testing.T, content []byte) map[string]any {
	t.Helper()
	var reply struct {
		ID     json.RawMessage `json:"id"`
		Result map[string]any  `json:"result"`
	}
	require.NoError(t, json.Unmarshal(content, &reply))
	return reply.Result
}

func TestAnswerControlRequest_DevinQuestion(t *testing.T) {
	t.Parallel()
	payload := questionRequest(t, true)
	for name, tc := range map[string]struct {
		decision *leapmuxv1.ControlDecision
		want     map[string]any
		followUp string
	}{
		"every question": {
			agenttest.QuestionDecision(agenttest.QuestionAnswer("", "Red"), agenttest.QuestionAnswer("", "S", "L"), agenttest.QuestionAnswer("", "x")),
			map[string]any{"action": "accept", "content": map[string]any{"q0": "Red", "q1": []any{"S", "L"}, "q10": "x"}}, "",
		},
		"a typed answer takes the place of a choice": {
			agenttest.QuestionDecision(agenttest.QuestionAnswer("Green"), agenttest.QuestionAnswer("XL", "S"), agenttest.QuestionAnswer("", "x")),
			map[string]any{"action": "accept", "content": map[string]any{"q0": "Green", "q1": []any{"S", "XL"}, "q10": "x"}}, "",
		},
		"an open question": {
			agenttest.QuestionDecision(agenttest.QuestionAnswer("", "Red"), agenttest.QuestionAnswer(""), agenttest.QuestionAnswer("")),
			map[string]any{"action": "decline", "_meta": map[string]any{devinMetaPartialContent: map[string]any{"q0": "Red"}}}, "",
		},
		"a cancel":                {agenttest.CancelQuestions(""), map[string]any{"action": "cancel"}, ""},
		"a cancel with a message": {agenttest.CancelQuestions("use blue"), map[string]any{"action": "decline"}, "use blue"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answer, err := agenttest.AnswerControl(devinProvider{}, payload, `jsonrpc:"u-1"`, tc.decision)
			require.NoError(t, err)
			assert.Equal(t, tc.want, resultOf(t, answer.Content))
			assert.Equal(t, tc.followUp, answer.FollowUp)
			resolved := agenttest.ResolveAnswer(devinProvider{}, payload, `jsonrpc:"u-1"`, answer)
			assert.Equal(t, tc.want, resultOf(t, resolved.Content), "the shared resolution of a form must not read the answer again")
			assert.Contains(t, string(resolved.Content), `"id":"u-1"`, "Devin gets the id of its own request")
		})
	}
}

// Devin reads an answer of one question only as a whole.
func TestReadControlRequest_DevinSingleQuestionNeedsAnAnswer(t *testing.T) {
	t.Parallel()
	payload := []byte(`{"jsonrpc":"2.0","id":1,"method":"elicitation/create","params":{"mode":"form","sessionId":"session-1","requestedSchema":{"type":"object","properties":{"q0":{"type":"string","title":"Colour","oneOf":[{"const":"Red"}]}}},"_meta":{"cognition.ai/toolCallId":"call_1"}}}`)
	questions := agenttest.ControlPromptOf(devinProvider{}, payload).GetQuestion().GetQuestions()
	require.Len(t, questions, 1)
	assert.False(t, questions[0].GetAllowEmpty())
	_, err := agenttest.AnswerControl(devinProvider{}, payload, "jsonrpc:1", agenttest.QuestionDecision(agenttest.QuestionAnswer("")))
	assert.Error(t, err)
}

func TestAnswerControlRequest_DevinMCPFormTakesTheSharedReply(t *testing.T) {
	t.Parallel()
	answer, err := agenttest.AnswerControl(devinProvider{}, []byte(mcpForm), "jsonrpc:4", agenttest.ElicitationDecision(leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, `{"name":"Ada"}`))
	require.NoError(t, err)
	resolved := agenttest.ResolveAnswer(devinProvider{}, []byte(mcpForm), "jsonrpc:4", answer)
	assert.Equal(t, map[string]any{"action": "accept", "content": map[string]any{"name": "Ada"}}, resultOf(t, resolved.Content))
}

func TestAnswerControlRequest_DevinPermissionSelectsTheOptionByItsID(t *testing.T) {
	t.Parallel()
	payload := permissionRequest(t, "u1", "call_7", nil, "allow_once", "allow_always", "switch_bypass", "reject_once")
	for _, optionID := range []string{"allow_once", "allow_always", "switch_bypass"} {
		answer, err := agenttest.AnswerControl(devinProvider{}, payload, `jsonrpc:"u1"`, agenttest.PermissionDecision(optionID, ""))
		require.NoError(t, err)
		resolved := agenttest.ResolveAnswer(devinProvider{}, payload, `jsonrpc:"u1"`, answer)
		assert.Equal(t, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": optionID}}, resultOf(t, resolved.Content))
	}
	answer, err := agenttest.AnswerControl(devinProvider{}, payload, `jsonrpc:"u1"`, agenttest.PermissionDecision("reject_once", "use another file"))
	require.NoError(t, err)
	assert.Equal(t, "use another file", answer.FollowUp, "a refusal has no field for a reason, so the reason follows as a message")
}

func planRequest(t *testing.T) []byte {
	return permissionRequest(t, "p1", "call_2", nil, "plan_accept_edits", "plan_bypass", "reject_once")
}

func TestDevinPlanApproval(t *testing.T) {
	t.Parallel()
	payload := planRequest(t)
	require.NotNil(t, agenttest.ControlPromptOf(devinProvider{}, payload).GetPlan())
	for name, tc := range map[string]struct {
		plan *leapmuxv1.PlanDecision
		want string
	}{
		"approved":                     {&leapmuxv1.PlanDecision{Approve: true}, "plan_accept_edits"},
		"approved for the bypass mode": {&leapmuxv1.PlanDecision{Approve: true, PermissionMode: contracts.DevinModeBypass}, "plan_bypass"},
		"approved for the Smart mode":  {&leapmuxv1.PlanDecision{Approve: true, PermissionMode: contracts.DevinModeSmart}, "plan_accept_edits"},
		"rejected":                     {&leapmuxv1.PlanDecision{}, "reject_once"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answer, err := agenttest.AnswerControl(devinProvider{}, payload, `jsonrpc:"p1"`, agenttest.PlanDecision(tc.plan))
			require.NoError(t, err)
			resolved := agenttest.ResolveAnswer(devinProvider{}, payload, `jsonrpc:"p1"`, answer)
			assert.Equal(t, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": tc.want}}, resultOf(t, resolved.Content))
		})
	}
}

// An organization can forbid the Bypass mode. Devin then offers no option for it.
func TestDevinPlanApprovalRefusesAnOptionThatDevinDoesNotOffer(t *testing.T) {
	t.Parallel()
	payload := permissionRequest(t, "p1", "call_2", nil, "plan_accept_edits", "reject_once")
	answer, err := agenttest.AnswerControl(devinProvider{}, payload, `jsonrpc:"p1"`, agenttest.PlanDecision(&leapmuxv1.PlanDecision{Approve: true, PermissionMode: contracts.DevinModeBypass}))
	require.NoError(t, err)
	resolved := agenttest.ResolveAnswer(devinProvider{}, payload, `jsonrpc:"p1"`, answer)
	assert.True(t, resolved.Withhold)
	assert.ErrorContains(t, resolved.Refusal(), "plan_bypass")
}

func TestDevinPlanModePermissionModes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, contracts.DevinModePlan, devinProvider{}.PlanModePermissionMode(agent.PlanModeControlEnter))
	assert.Equal(t, contracts.DevinModeAcceptEdits, devinProvider{}.PlanModePermissionMode(agent.PlanModeControlExit))
	assert.Empty(t, devinProvider{}.PlanModePermissionMode(agent.PlanModeControlKind(99)))
}
