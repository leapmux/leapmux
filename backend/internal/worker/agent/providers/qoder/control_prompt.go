package qoder

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The permission options that LeapMux offers for Qoder CLI. Qoder's answer
// accepts a scope on an allow: `permissionScope: "session"` keeps the rule
// for the session, and `"persist"` saves it to the project. LeapMux offers the
// session tier alone, so nothing outlives the session that granted it. The
// chosen id rides the neutral envelope as its choice, and
// ResolveControlResponse turns `session` into Qoder's `permissionScope`
// (scopeChoiceOf).
const (
	qoderOptionOnce    = "once"
	qoderOptionSession = "session"
	qoderOptionDeny    = "deny"
)

// qoderPermissionOptions returns the options of a Qoder permission prompt, in
// the order that the decision row lays them out.
func qoderPermissionOptions() []*leapmuxv1.PermissionOption {
	return []*leapmuxv1.PermissionOption{
		{OptionId: qoderOptionOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow once"},
		{OptionId: qoderOptionSession, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS, Name: "Allow for this session"},
		{OptionId: qoderOptionDeny, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Deny"},
	}
}

// ReadControlRequest reads Qoder CLI's control requests, in this order:
//
//   - An AskUserQuestion request is a question.
//   - An `elicitation` request is a form that an MCP server asks for.
//   - ExitPlanMode is a plan, and any other tool is a permission with Qoder's
//     scope options.
func (qoderProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	if question, ok := providerkit.ClaudeShapedQuestionPrompt(input.Payload); ok {
		return question
	}
	if elicitation, ok := qoderElicitation(input.Payload); ok {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: elicitation}}
	}
	prompt := providerkit.ClaudeShapedToolPrompt(input.Payload, qoderPermissionOptions())
	if permission := prompt.GetPermission(); permission != nil {
		rawRequest := providerkit.RawFields(input.Payload)["request"]
		request := providerkit.RawFields(rawRequest)
		permission.Reason = providerkit.ObjectString(request, "decision_reason")
		permission.FileChanges = qoderFileChanges(permission, input.Payload)
		qoderApplyRequestMetadata(permission, rawRequest)
	}
	return prompt
}

// qoderDetailsEdit and qoderDetailsExec are the known details types of a Qoder permission request.
const (
	qoderDetailsEdit = "edit"
	qoderDetailsExec = "exec"
)

// qoderPermissionKnownFields are the routine envelope members of a Qoder can_use_tool request.
var qoderPermissionKnownFields = []string{
	"subtype", "tool_name", "input", "tool_use_id", "decision_reason",
	"permission_suggestions", "permission_kind", "title", "description", "display_name",
}

// qoderExecDetailsFields are the routine members of a details.type == "exec" object that repeat
// the parsed shell command summary.
var qoderExecDetailsFields = []string{
	"type", "title", "rootCommand", "rootCommands", "commands", "description", "systemMessage",
}

// qoderApplyRequestMetadata projects Qoder's exec details and any unknown request-level fields
// into the permission prompt so security metadata and command mismatches stay visible.
func qoderApplyRequestMetadata(permission *leapmuxv1.PermissionPrompt, rawRequest json.RawMessage) {
	request := providerkit.RawFields(rawRequest)
	rawDetails := request["details"]
	details := providerkit.RawFields(rawDetails)
	detailsType := providerkit.ObjectString(details, "type")

	known := qoderPermissionKnownFields
	var execExtra *providerkit.OrderedObject
	switch detailsType {
	case qoderDetailsEdit:
		if providerkit.ObjectString(details, "filePath") != "" && providerkit.ObjectString(details, "fileDiff") != "" {
			known = append(slices.Clip(known), "details")
		}
	case qoderDetailsExec:
		known = append(slices.Clip(known), "details")
		if msg := strings.TrimSpace(providerkit.ObjectString(details, "systemMessage")); msg != "" {
			if permission.Reason == "" {
				permission.Reason = msg
			} else if permission.Reason != msg {
				permission.Reason += " " + msg
			}
		}
		rest := providerkit.ReadOrderedObject(rawDetails)
		if cmd, isText := providerkit.RawString(rest.Get("command")); isText && (cmd == "" || cmd == permission.GetCommand()) {
			rest.Delete("command")
		}
		rest.Delete(qoderExecDetailsFields...)
		rest.DeleteEmpty()
		if len(rest.Keys()) > 0 {
			execExtra = rest
		}
	}

	other := providerkit.OtherMembers(rawRequest, known...)
	if execExtra != nil {
		other.SetBeside("details", execExtra.Encode())
	}
	if len(other.Keys()) == 0 {
		return
	}
	if permission.FileChanges != nil {
		providerkit.AddToFileChanges(permission.FileChanges, nil, other)
	} else {
		permission.Call = &leapmuxv1.PermissionCall{InputJson: string(providerkit.PermissionInput(nil, json.RawMessage(permission.GetInputJson()), other))}
	}
}

// qoderDetailsFields are the members of such details that the prompt shows, or that say nothing more than the difference:
// other forms of the path, the two whole texts, and the numbers of the changed lines.
var qoderDetailsFields = []string{"type", "title", "fileName", "filePath", "displayPath", "fileDiff", "originalContent", "newContent", "diffStat"}

// qoderFileChanges puts the difference that Qoder made from the file on the disk in place of the texts of the arguments.
// It also has the text that a write replaces, and the old text of a notebook cell. A request with such a difference
// changes a file, whatever its tool is.
func qoderFileChanges(permission *leapmuxv1.PermissionPrompt, payload []byte) *leapmuxv1.RequestedFileChanges {
	requested := permission.GetFileChanges()
	raw := providerkit.RawFields(providerkit.RawFields(payload)["request"])["details"]
	details := providerkit.RawFields(raw)
	path, hunks := providerkit.ObjectString(details, "filePath"), providerkit.ObjectString(details, "fileDiff")
	if providerkit.ObjectString(details, "type") != qoderDetailsEdit || path == "" || hunks == "" {
		return requested
	}
	shown := &leapmuxv1.RequestedFileChange_Hunks{Hunks: hunks}
	difference := &leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT, Text: shown}
	// A file that does not exist has null here, and an empty file has an empty text.
	if providerkit.RawKindOf(details["originalContent"]) == providerkit.RawNull {
		difference.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_ADD
	}
	// The arguments can be compared with the whole texts, and not with the hunks. The user sees the hunks.
	if after, stated := providerkit.RawString(details["newContent"]); stated {
		difference.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: &leapmuxv1.TextReplacement{Before: providerkit.ObjectString(details, "originalContent"), After: after}}
	}
	requested = providerkit.FileChangesWithDifferences(requested, []*leapmuxv1.RequestedFileChange{difference}, json.RawMessage(permission.GetInputJson()))
	difference.Text = shown
	rest := providerkit.ReadOrderedObject(raw)
	rest.Delete(qoderDetailsFields...)
	rest.DeleteEmpty()
	if text := rest.Text(); text != "" {
		providerkit.AddOtherArgument(requested, "details", json.RawMessage(text))
	}
	return requested
}

// ShellCommandOf returns the command of the Bash tool.
func (qoderProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	return providerkit.ClaudeShapedShellCommand(input.Payload)
}

// qoderElicitation reads an MCP elicitation that Qoder relays on its control
// channel. It reports false for a request of another subtype.
//
// Each field reads as absent when it is not text. A mode that is text, even
// an empty one, stays as Qoder sent it; an absent mode is a form. The server
// is the display name when Qoder states one as text, even an empty one, and
// the server's own name otherwise.
func qoderElicitation(payload []byte) (*leapmuxv1.ElicitationPrompt, bool) {
	request := providerkit.RawFields(providerkit.RawFields(payload)["request"])
	if providerkit.ObjectString(request, "subtype") != contracts.QoderControlRequestSubtypeElicitation {
		return nil, false
	}
	mode, ok := providerkit.RawString(request["mode"])
	if !ok {
		mode = contracts.MCPElicitationModeForm
	}
	server, ok := providerkit.RawString(request["display_name"])
	if !ok {
		server = providerkit.ObjectString(request, "mcp_server_name")
	}
	prompt := &leapmuxv1.ElicitationPrompt{
		Mode:        mode,
		Message:     providerkit.ObjectString(request, "message"),
		Server:      server,
		Url:         providerkit.ObjectString(request, "url"),
		Title:       providerkit.ObjectString(request, "title"),
		Description: providerkit.ObjectString(request, "description"),
	}
	if schema := request["requested_schema"]; providerkit.RawPresent(schema) {
		prompt.SchemaJson = string(schema)
	}
	return prompt, true
}

// AnswerControlRequest builds Qoder CLI's answer in the neutral envelope,
// which ResolveControlResponse turns into Qoder's own decision object:
//
//   - An elicitation answers with its action and the filled form.
//   - A question allows with the tool input and the answers beside it.
//   - A plan approval allows with the tool input, and a refusal denies with
//     the user's feedback.
//   - A permission answers with the chosen option (qoderPermissionAnswer).
func (qoderProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Elicitation:
		return agent.AnswerElicitation(input, nil)
	case *leapmuxv1.ControlPrompt_Question:
		return providerkit.AskUserQuestionAnswers(input, agent.ControlToolInput(input.Request.Payload))
	case *leapmuxv1.ControlPrompt_Plan:
		return agent.AnswerNeutralPlan(input)
	case *leapmuxv1.ControlPrompt_Permission:
		return qoderPermissionAnswer(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Qoder CLI states no %T prompt", input.Prompt.GetKind())
	}
}

// qoderPermissionAnswer answers a permission prompt:
//
//   - A refusal with the user's feedback denies with it, and states no
//     choice.
//   - Any other decision states its behavior and rides its option id as the
//     choice: once and session allow, and deny denies with no message.
//     ResolveControlResponse turns the session choice into Qoder's
//     `permissionScope`.
//
// Feedback beside an allowing option is refused, because an allow has no
// field for it.
func qoderPermissionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if feedback := decision.GetFeedback(); feedback != "" {
		return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, feedback)}, nil
	}
	behavior := contracts.ControlAnswerBehaviorDeny
	if agent.IsAllowOption(option) {
		behavior = contracts.ControlAnswerBehaviorAllow
	}
	return agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, agent.ControlBehaviorResponse{
		Behavior: behavior,
		Choice:   option.GetOptionId(),
	})}, nil
}
