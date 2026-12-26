package devin

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The ids of Devin's permission options. Devin gives the kind `allow_always` to every
// option from devinAllowSession to devinSwitchBypass, so the id alone tells them apart.
const (
	devinAllowSession       = "allow_session"
	devinAllowAlways        = "allow_always"
	devinAllowAlwaysGlobal  = "allow_always_global"
	devinAllowAllFetches    = "allow_all_fetches"
	devinAllowServerSession = "allow_server_session"
	devinAllowServerAlways  = "allow_server_always"
	devinSwitchBypass       = "switch_bypass"
	devinRejectOnce         = "reject_once"

	devinPlanAcceptEdits = "plan_accept_edits"
	devinPlanBypass      = "plan_bypass"
)

// devinMCPToolPrefix starts the tool name of one Model Context Protocol tool:
// `mcp__<server>__<tool>`.
const devinMCPToolPrefix = "mcp__"

// devinPermissionTitles states what a call asks for. The title of Devin describes the call in
// the past tense, as if it already ran ("Ran touch"), because it describes the finished call.
var devinPermissionTitles = map[string]string{
	devinExecTool:      "Run a command",
	"write_to_process": "Write to a running command",
	"write":            "Write a file",
	"edit":             "Edit a file",
	"apply_patch":      "Apply a patch",
	"notebook_edit":    "Edit a notebook",
	"read":             "Read a file",
	"webfetch":         "Fetch a web page",
	"web_search":       "Search the web",
}

// ReadControlRequest reads Devin's three prompts:
//
//   - A form with a tool call in its `_meta` is the agent's own question.
//   - A permission with a plan option is the approval of a plan.
//   - A permission states only the id of its call, so the row of that call supplies the rest.
//
// Any other form is the request of a Model Context Protocol server, which the base reads.
func (devinProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	method, params := acp.ReadControlRequestEnvelope(input.Payload)
	if method == contracts.MCPElicitationMethodACP {
		if !isDevinQuestion(input.Payload) {
			return acp.ReadBaseControlRequest(input)
		}
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: devinQuestions(params)}}}
	}
	if isDevinPlanApproval(input.Payload) {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{}}}
	}
	permission := acp.ReadPermissionPrompt(input)
	if permission == nil {
		return agent.UnrecognizedControlPrompt()
	}
	completeDevinPermission(permission, input, providerkit.RawFields(params["toolCall"]))
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}}
}

// ShellCommandOf returns the command of a permission of the exec tool. The permission states only the
// ID of its call, so the command comes from the row of that call.
func (devinProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	if isDevinPlanApproval(input.Payload) {
		return "", false
	}
	callID := providerkit.ObjectString(acp.PermissionToolCall(input.Payload), contracts.ACPSupplementIdentityToolCallID)
	row, found := input.SpanRequest(callID)
	if !found || devinInferenceTool(row) != devinExecTool {
		return "", false
	}
	return acp.PermissionShellCommand(input)
}

// devinInferenceTool is the tool of the model that the row of a call states.
func devinInferenceTool(row agent.MessageContent) string {
	return providerkit.ObjectString(providerkit.RawFields(providerkit.RawFields(row.Original)["_meta"]), contracts.DevinMetaInferenceToolName)
}

// completeDevinPermission adds what only Devin states to a permission that the base read.
func completeDevinPermission(permission *leapmuxv1.PermissionPrompt, input agent.ControlRequestInput, toolCall map[string]json.RawMessage) {
	permission.Options = devinPermissionOptions(permission.GetOptions())
	permission.Reason = providerkit.ObjectString(providerkit.RawFields(toolCall["_meta"]), devinMetaPermissionReason)
	row, found := input.SpanRequest(providerkit.ObjectString(toolCall, contracts.ACPSupplementIdentityToolCallID))
	if !found {
		return
	}
	tool := devinInferenceTool(row)
	if title, known := devinPermissionTitles[tool]; known {
		permission.Title = title
		return
	}
	server, name, found := devinMCPTool(tool, permission.GetInputJson())
	if found {
		permission.Title = fmt.Sprintf("Call %s of the MCP server %s", name, server)
	}
}

// devinMCPTool reads the server and the tool of one Model Context Protocol call. The first
// frame of the call runs `mcp_call_tool` and states both in its arguments. The later frames
// state them in the tool name.
func devinMCPTool(tool, inputJSON string) (server, name string, found bool) {
	if pair, ok := strings.CutPrefix(tool, devinMCPToolPrefix); ok {
		server, name, found = strings.Cut(pair, "__")
		return server, name, found && server != "" && name != ""
	}
	if tool != "mcp_call_tool" {
		return "", "", false
	}
	input := providerkit.RawFields(json.RawMessage(inputJSON))
	server, name = providerkit.ObjectString(input, "server_name"), providerkit.ObjectString(input, "tool_name")
	return server, name, server != "" && name != ""
}

// devinPermissionOptions gives each option the reach that its id states.
//
//   - The scopes of the one call or command become the scope pills of the dialog.
//   - An option that approves more than the call keeps a button of its own: every tool of
//     a server, and the switch to the Bypass mode. A pill would show them as a scope of
//     this one call.
func devinPermissionOptions(options []*leapmuxv1.PermissionOption) []*leapmuxv1.PermissionOption {
	offersGlobal := slices.ContainsFunc(options, func(option *leapmuxv1.PermissionOption) bool { return option.GetOptionId() == devinAllowAlwaysGlobal })
	described := make([]*leapmuxv1.PermissionOption, 0, len(options))
	for _, native := range options {
		option := proto.Clone(native).(*leapmuxv1.PermissionOption)
		option.Name = devinOptionName(native.GetName())
		switch option.GetOptionId() {
		case devinAllowSession:
			option.Scope = leapmuxv1.PermissionScope_PERMISSION_SCOPE_SESSION
		case devinAllowAlways:
			if offersGlobal {
				// Devin offers a rule for the project and one for every project.
				option.Scope = leapmuxv1.PermissionScope_PERMISSION_SCOPE_PROJECT
			} else {
				option.ScopeLabel = "Always"
			}
		case devinAllowAlwaysGlobal:
			option.Scope = leapmuxv1.PermissionScope_PERMISSION_SCOPE_USER
		case devinAllowAllFetches:
			option.ScopeLabel = "All fetches"
		case devinAllowServerSession, devinAllowServerAlways:
			option.Kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER
		case devinSwitchBypass:
			option.Kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER
			option.Name = "Allow and switch to Bypass Permissions"
		}
		described = append(described, option)
	}
	return described
}

// devinOptionName drops the "Yes, " that Devin puts before each approval, because its own
// dialog asks a question.
func devinOptionName(name string) string {
	trimmed, found := strings.CutPrefix(name, "Yes, ")
	if !found || trimmed == "" {
		return name
	}
	first, size := utf8.DecodeRuneInString(trimmed)
	return string(unicode.ToUpper(first)) + trimmed[size:]
}

// isDevinPlanApproval reports whether a stored request asks to approve a plan. Its options
// alone tell it from the permission of a tool call.
func isDevinPlanApproval(payload []byte) bool {
	return slices.ContainsFunc(acp.PermissionOptions(payload), func(option *leapmuxv1.PermissionOption) bool {
		return option.GetOptionId() == devinPlanAcceptEdits || option.GetOptionId() == devinPlanBypass
	})
}

// isDevinQuestion reports whether a stored request is a question of the agent. The form of a Model Context
// Protocol server uses the same method and states no tool call.
func isDevinQuestion(payload []byte) bool {
	method, params := acp.ReadControlRequestEnvelope(payload)
	return method == contracts.MCPElicitationMethodACP &&
		providerkit.ObjectString(providerkit.RawFields(params["_meta"]), devinMetaToolCallID) != ""
}

// devinQuestions reads the questions of the agent from its form, in their order. The form holds question n under the property `q<n>`: a string with `oneOf` for one choice,
// and an array with `items.anyOf` for several.
func devinQuestions(params map[string]json.RawMessage) []*leapmuxv1.ControlQuestion {
	properties := providerkit.RawFields(providerkit.RawFields(params["requestedSchema"])["properties"])
	keys := make([]string, 0, len(properties))
	for key := range properties {
		if _, ok := devinQuestionIndex(key); ok {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(left, right string) int {
		leftIndex, _ := devinQuestionIndex(left)
		rightIndex, _ := devinQuestionIndex(right)
		return leftIndex - rightIndex
	})
	allowOther := providerkit.RawOptionalBool(providerkit.RawFields(params["_meta"])[devinMetaAllowOther])
	questions := make([]*leapmuxv1.ControlQuestion, 0, len(keys))
	for _, key := range keys {
		property := providerkit.RawFields(properties[key])
		question := &leapmuxv1.ControlQuestion{
			Id: key, Header: providerkit.ObjectString(property, "title"), Question: providerkit.ObjectString(property, "description"),
			AllowCustomText: allowOther,
			// Devin takes an answer that leaves some questions open (see devinQuestionReply).
			AllowEmpty: len(keys) > 1,
		}
		if question.Question == "" {
			question.Question = question.Header
		}
		choices := property["oneOf"]
		if providerkit.ObjectString(property, "type") == "array" {
			question.MultiSelect = true
			choices = providerkit.RawFields(property["items"])["anyOf"]
		}
		question.Options = devinQuestionOptions(choices)
		questions = append(questions, question)
	}
	return questions
}

func devinQuestionIndex(key string) (int, bool) {
	digits, found := strings.CutPrefix(key, "q")
	if !found {
		return 0, false
	}
	index, err := strconv.Atoi(digits)
	return index, err == nil && index >= 0
}

func devinQuestionOptions(raw json.RawMessage) []*leapmuxv1.QuestionOption {
	choices, _ := providerkit.RawArray(raw)
	options := make([]*leapmuxv1.QuestionOption, 0, len(choices))
	for _, choice := range choices {
		fields := providerkit.RawFields(choice)
		value := providerkit.ObjectString(fields, "const")
		if value == "" {
			continue
		}
		label := providerkit.ObjectString(fields, "title")
		if label == "" {
			label = value
		}
		options = append(options, &leapmuxv1.QuestionOption{
			Value: &value, Label: label,
			Description: providerkit.ObjectString(providerkit.RawFields(fields["_meta"]), devinMetaDescription),
		})
	}
	return options
}

// AnswerControlRequest builds the answer to one decision:
//
//   - A question takes Devin's own reply.
//   - A plan takes the neutral allow or deny, which ResolveControlResponse turns into an option.
//   - A permission and a form take the base answer. A refusal has no field for a reason, so
//     the reason follows as a message.
func (devinProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		return devinQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Plan:
		return agent.AnswerNeutralPlan(input)
	default:
		return acp.AnswerBaseControlRequest(input, nil)
	}
}

func devinQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		// Devin tells the model to read the next message after a decline, and to stop asking
		// after a cancel.
		action := contracts.MCPElicitationActionCancel
		if decision.GetFeedback() != "" {
			action = contracts.MCPElicitationActionDecline
		}
		return agent.ControlAnswer{
			Content:  agent.JSONRPCResult(input.RequestID, map[string]any{"action": action}),
			FollowUp: decision.GetFeedback(),
		}, nil
	}
	return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, devinQuestionReply(questions, decision))}, nil
}

// devinQuestionReply states the answers under the keys of the form. A typed answer goes where a
// choice goes, and Devin reports it to the model as text of the user.
//
// Every question of the form is required, so Devin refuses an accepted form that leaves one open.
// It takes the answers of such a form from the `_meta` of a decline.
func devinQuestionReply(questions []*leapmuxv1.ControlQuestion, decision *leapmuxv1.QuestionDecision) map[string]any {
	answers := make(map[string]any, len(questions))
	for i, question := range questions {
		values := agent.QuestionAnswerValues(question, agent.QuestionAnswerAt(decision, i))
		switch {
		case len(values) == 0:
		case question.GetMultiSelect():
			answers[question.GetId()] = values
		default:
			answers[question.GetId()] = values[0]
		}
	}
	if len(answers) < len(questions) {
		return map[string]any{
			"action": contracts.MCPElicitationActionDecline,
			"_meta":  map[string]any{devinMetaPartialContent: answers},
		}
	}
	return map[string]any{"action": contracts.MCPElicitationActionAccept, "content": answers}
}
