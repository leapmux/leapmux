package grok

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The fields of Grok's reply to a question dialog, beside its outcome.
const (
	grokReplyFieldAnswers     = "answers"
	grokReplyFieldAnnotations = "annotations"
	grokAnnotationPreview     = "preview"
	grokAnnotationNotes       = "notes"
)

// grokFolderTrustOptions are the two answers to Grok's folder-trust question.
//
// Grok sends no option list for this request, so LeapMux states one. The option
// ids are Grok's own two reply words, which resolveGrokFolderTrust reads back
// without a table of its own. Grok keeps the answer for the whole workspace, so
// the names say that.
func grokFolderTrustOptions() []*leapmuxv1.PermissionOption {
	return []*leapmuxv1.PermissionOption{
		{OptionId: contracts.GrokTrustOutcomeTrust, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Trust this working folder"},
		{OptionId: contracts.GrokTrustOutcomeReject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Do not trust"},
	}
}

// ReadControlRequest reads Grok's own dialogs, and every other request through
// the base reader:
//
//   - `_x.ai/ask_user_question` is a question.
//   - `_x.ai/mcp/elicit` is an MCP form, with the server under `serverName`.
//   - `_x.ai/exit_plan_mode` is a plan approval, with the plan that Grok sent.
//   - `_x.ai/folder_trust/request` is a permission with LeapMux's two answers.
//
// Every tool permission is the standard Agent Client Protocol request, and the
// standard `elicitation/create` still reads as a form.
func (grokProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	method, params := acp.ReadControlRequestEnvelope(input.Payload)
	switch method {
	case contracts.GrokMethodAskUserQuestion:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{
			Questions: providerkit.QuestionsFromWire(params["questions"]),
		}}}
	case contracts.GrokMethodMcpElicit:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: grokElicitation(params)}}
	case contracts.GrokMethodExitPlanMode:
		// Grok sends the plan file, or null for an empty plan. The prompt then
		// states no plan text, as the plan file holds none either.
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{
			Text: grokPlanBody(providerkit.ObjectString(params, "planContent")),
		}}}
	case contracts.GrokMethodFolderTrust:
		// resolveGrokFolderTrust sends Grok the decision alone, so a typed
		// reason would reach nobody: the editor takes none.
		return &leapmuxv1.ControlPrompt{
			Kind:          &leapmuxv1.ControlPrompt_Permission{Permission: grokFolderTrustPermission(params)},
			EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE,
		}
	default:
		prompt := acp.ReadBaseControlRequest(input)
		if permission := prompt.GetPermission(); permission != nil {
			if isGrokOwnTool(acp.PermissionToolCall(input.Payload)) {
				dropGrokArguments(permission)
			}
			markGrokRefusals(permission.GetOptions())
		}
		return prompt
	}
}

// markGrokRefusals states what Grok does after a refusal: a bare one ends the turn. With a reason, the turn goes on
// (grokRejectReason).
func markGrokRefusals(options []*leapmuxv1.PermissionOption) {
	for _, option := range options {
		if option.GetKind() == leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE && !option.GetEndsTurn() {
			option.EndsTurnWithoutFeedback = true
		}
	}
}

// grokArgumentVariant is the argument that Grok adds to the ones of the model. It repeats the name of the tool, which
// the title states.
const grokArgumentVariant = "variant"

// grokHarmlessDefaults are the arguments that Grok always sends, each with the one value that changes nothing. The user
// approves the arguments, and a line that stands below every command teaches to skip it. So a view without the chat
// leaves out exactly these pairs, and it shows any other value. Keep the list short, and give a reason for each entry.
var grokHarmlessDefaults = map[string]string{
	// The command runs in the foreground, as a command does without this argument.
	"is_background": "false",
}

// grokOwnNamespace is the namespace of the tools of Grok Build itself. A tool of an MCP server has another one, and its
// arguments can have any meaning.
const grokOwnNamespace = "grok_build"

func isGrokOwnTool(toolCall map[string]json.RawMessage) bool {
	tool, _ := grokToolOf(toolCall["_meta"])
	return tool.Namespace == grokOwnNamespace
}

// dropGrokArguments leaves the arguments that say nothing out of the ones that a view without the chat shows.
func dropGrokArguments(permission *leapmuxv1.PermissionPrompt) {
	stated := func(text string) (string, bool) {
		arguments := providerkit.ReadOrderedObject(json.RawMessage(text))
		dropped := arguments.DeletePairs(grokHarmlessDefaults) || arguments.Get(grokArgumentVariant) != nil
		arguments.Delete(grokArgumentVariant)
		return string(arguments.Encode()), dropped
	}
	if text, dropped := stated(permission.GetInputJson()); dropped {
		permission.Call = &leapmuxv1.PermissionCall{InputJson: text}
	}
	if changes := permission.GetFileChanges(); changes != nil {
		if text, dropped := stated(changes.GetOtherArgumentsJson()); dropped {
			changes.OtherArgumentsJson = strings.TrimSuffix(text, "{}")
		}
	}
}

// ShellCommandOf returns the command of a tool permission. Grok states the arguments in the request.
func (grokProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	return acp.PermissionShellCommand(input)
}

// grokPlanBody returns the plan of the plan file that Grok sends for approval.
//
// Grok Build 2.0 saves the plan of `CreatePlan` as a file that opens with a
// YAML front matter of plan metadata (its name, overview and to-dos), and it
// sends the whole file. The reader reviews the plan, so the front matter goes:
// the lines from a first line of `---` through the next line of `---`, and the
// blank lines after them. A file whose first `---` closes no front matter is
// kept whole.
func grokPlanBody(content string) string {
	rest, found := strings.CutPrefix(content, "---\n")
	if !found {
		rest, found = strings.CutPrefix(content, "---\r\n")
	}
	if !found {
		return content
	}
	for line := range strings.SplitAfterSeq(rest, "\n") {
		rest = rest[len(line):]
		if strings.TrimRight(line, "\r\n") == "---" {
			return strings.TrimLeft(rest, "\r\n")
		}
	}
	return content
}

// grokElicitation reads the MCP form or URL that `_x.ai/mcp/elicit` asks for.
// Grok states no title or description for it.
func grokElicitation(params map[string]json.RawMessage) *leapmuxv1.ElicitationPrompt {
	mode, ok := providerkit.RawString(params["mode"])
	if !ok {
		mode = contracts.MCPElicitationModeForm
	}
	prompt := &leapmuxv1.ElicitationPrompt{
		Mode:    mode,
		Message: providerkit.ObjectString(params, "message"),
		Server:  providerkit.ObjectString(params, "serverName"),
		Url:     providerkit.ObjectString(params, "url"),
	}
	if schema := params["requestedSchema"]; providerkit.RawPresent(schema) {
		prompt.SchemaJson = string(schema)
	}
	return prompt
}

// grokTrustFolder returns the folder that a folder trust request asks about: the
// workspace, else the working directory, else "".
func grokTrustFolder(params map[string]json.RawMessage) string {
	return cmp.Or(providerkit.ObjectString(params, "workspace"), providerkit.ObjectString(params, "cwd"))
}

// grokFolderTrustPermission reads the question whether the repository's own
// configuration may load. The title states the workspace, else the working
// directory. The reason lists each kind of configuration that the repository
// holds; an element that is no string, or an empty one, is no kind.
func grokFolderTrustPermission(params map[string]json.RawMessage) *leapmuxv1.PermissionPrompt {
	workspace := grokTrustFolder(params)
	title := "Trust this working folder"
	if workspace != "" {
		title = "Trust the working folder " + workspace
	}
	kinds := slices.DeleteFunc(providerkit.RawStrings(params["configKinds"]), func(s string) bool { return s == "" })
	found := ""
	if len(kinds) > 0 {
		found = fmt.Sprintf(" (%s)", strings.Join(kinds, ", "))
	}
	return &leapmuxv1.PermissionPrompt{
		Title:   title,
		Reason:  "The repository holds its own Grok Build configuration" + found + ". Grok Build loads it only from a working folder that you trust, and it keeps your answer for that folder.",
		Options: grokFolderTrustOptions(),
	}
}

// AnswerControlRequest builds Grok's answer to one decision:
//
//   - A question takes Grok's own reply, which ResolveControlResponse passes
//     on unchanged.
//   - A plan takes the neutral allow or deny, which resolveGrokPlanApproval
//     turns into Grok's reply.
//   - An MCP form and a permission take the base answer. A refusal's reason
//     rides in Grok's own `_meta.followup_message`, so it never follows as a
//     message.
func (grokProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		return grokQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Plan:
		return agent.AnswerNeutralPlan(input)
	}
	return acp.AnswerBaseControlRequest(input, grokRejectReason)
}

var _ acp.RejectReason = grokRejectReason

// grokRejectReason adds the reason of a refused permission to Grok's reply.
// Grok reads it from `_meta.followup_message`: it gives the text to the model
// and the turn goes on, where a bare refusal ends the turn.
func grokRejectReason(result map[string]any, reason string) map[string]any {
	return acp.WithMeta(result, reason, contracts.GrokReplyFieldFollowupMessage)
}

// grokQuestionAnswer answers a question dialog. A cancellation takes Grok's
// `cancelled`, which carries no reason: Grok tells the model that the reader
// declined to answer, so a reason that the decision states is not sent.
func grokQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, map[string]any{
			contracts.GrokReplyFieldOutcome: contracts.GrokQuestionOutcomeCancelled,
		})}, nil
	}
	return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, grokQuestionReply(questions, decision))}, nil
}

// grokQuestionReply is the reply to one question dialog, in Grok's own shape.
//
// Grok keys each answer by the question's text and states it as the list of
// values that the reader chose. A question that the reader left empty is
// omitted. The reader's typed words go in the notes, beside the chosen
// options; with no option chosen, the answer is the free-text label alone. A
// single choice whose option carries a preview sends the preview back, which
// Grok shows the model beside the choice.
//
// Two questions with the same text share one key, and the later answer wins.
// An annotation stays from the earlier question when the later one states
// none.
func grokQuestionReply(questions []*leapmuxv1.ControlQuestion, decision *leapmuxv1.QuestionDecision) map[string]any {
	answers := map[string][]string{}
	annotations := map[string]map[string]string{}
	for i, question := range questions {
		answer := agent.QuestionAnswerAt(decision, i)
		selected := answer.GetSelected()
		notes := strings.TrimSpace(answer.GetCustomText())
		if len(selected) == 0 && notes == "" {
			continue
		}
		key := question.GetQuestion()
		if len(selected) > 0 {
			answers[key] = selected
		} else {
			answers[key] = []string{contracts.GrokAnswerLabelFreeText}
		}
		annotation := map[string]string{}
		if !question.GetMultiSelect() && len(selected) == 1 {
			if preview := chosenPreview(question, selected[0]); preview != "" {
				annotation[grokAnnotationPreview] = preview
			}
		}
		if notes != "" {
			annotation[grokAnnotationNotes] = notes
		}
		if len(annotation) > 0 {
			annotations[key] = annotation
		}
	}
	reply := map[string]any{
		contracts.GrokReplyFieldOutcome: contracts.GrokQuestionOutcomeAccepted,
		grokReplyFieldAnswers:           answers,
	}
	if len(annotations) > 0 {
		reply[grokReplyFieldAnnotations] = annotations
	}
	return reply
}

// chosenPreview is the preview of the first option of question whose value is
// value, or "".
func chosenPreview(question *leapmuxv1.ControlQuestion, value string) string {
	for _, option := range question.GetOptions() {
		if agent.QuestionOptionValue(option) == value {
			return option.GetPreview()
		}
	}
	return ""
}
