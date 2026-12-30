package muse

import (
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// museMethodParams reads the method and the params object of a stored Muse
// frame. It reports false for a frame that states no method, or whose params
// are no object.
func museMethodParams(payload []byte) (string, map[string]json.RawMessage, bool) {
	fields, _ := providerkit.RawObject(payload)
	method := providerkit.ObjectString(fields, "method")
	params, ok := providerkit.RawObject(fields["params"])
	if method == "" || !ok {
		return "", nil, false
	}
	return method, params, true
}

// museParamProtectedWrite is the member of an approval that marks a write to a protected file.
const museParamProtectedWrite = "protectedWrite"

// museSubjectShell is the kind of the subject of an approval to run a shell command.
const museSubjectShell = "shell"

// isMuseApprovalMethod reports whether method asks for an approval.
func isMuseApprovalMethod(method string) bool {
	switch method {
	case contracts.MuseMethodApprovalRequest, contracts.MuseMethodApprovalRequested, contracts.MuseMethodApprovalUpdated:
		return true
	default:
		return false
	}
}

// isMuseUserInputMethod reports whether method asks the user questions.
func isMuseUserInputMethod(method string) bool {
	return method == contracts.MuseMethodUserInputRequest || method == contracts.MuseMethodUserInputRequested
}

// ReadControlRequest reads the two requests that Muse asks the user:
//
//   - A user-input request whose questions are all valid is a question.
//   - An approval request whose choices are all valid and of a known decision
//     and scope is a permission, with Muse's choices as its options.
//
// Any other frame, and a request that one invalid or unknown element spoils,
// reads as unrecognized: LeapMux invents no choice and no question that Muse
// did not state, and the resolution refuses LeapMux's own Deny to every such
// request (nativeReplyFields, approvalReplyChoice), and its Allow to all but a
// few.
func (museProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	method, params, ok := museMethodParams(input.Payload)
	if !ok {
		return agent.UnrecognizedControlPrompt()
	}
	if isMuseUserInputMethod(method) {
		if questions := museQuestionPrompts(params); len(questions) > 0 {
			return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{
				Questions: questions,
			}}}
		}
	}
	if permission, _, ok := museApprovalPrompt(input.Payload); ok {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}}
	}
	return agent.UnrecognizedControlPrompt()
}

// ShellCommandOf returns the command of an approval of the shell. Muse asks about each stage of a
// command, so an approval with several stages does not cover the whole command. It also marks the
// approvals that its reviewer left to a person, and those that write a protected file.
func (museProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	method, params, ok := museMethodParams(input.Payload)
	if !ok || !isMuseApprovalMethod(method) || providerkit.StatesValue(params["judgeEscalated"]) || providerkit.StatesValue(params[museParamProtectedWrite]) {
		return "", false
	}
	subject := providerkit.RawFields(params["subject"])
	if providerkit.ObjectString(subject, "kind") != museSubjectShell {
		return "", false
	}
	stages, _ := providerkit.RawArray(subject["stages"])
	if len(stages) > 1 {
		return "", false
	}
	for _, stage := range stages {
		if total, ok := providerkit.RawInt64(providerkit.RawFields(stage)["totalStages"]); !ok || total != 1 {
			return "", false
		}
	}
	for name, value := range subject {
		if providerkit.StatesValue(value) && name != "kind" && name != "command" && name != "stages" {
			return "", false
		}
	}
	command, ok := providerkit.RawString(subject["command"])
	if !ok || command == "" {
		return "", false
	}
	// The arguments of the call can state more than the subject.
	if providerkit.StatesValue(params["rawArgs"]) {
		if own, ok := providerkit.ShellCommandOfCall(museArguments(params)); !ok || own != command {
			return "", false
		}
	}
	return command, true
}

// museArguments returns the arguments of the call of an approval, or nil for none. Muse sends them as JSON text.
func museArguments(params map[string]json.RawMessage) json.RawMessage {
	if text, isText := providerkit.RawString(params["rawArgs"]); isText {
		return json.RawMessage(text)
	}
	if !providerkit.RawPresent(params["rawArgs"]) {
		return nil
	}
	return params["rawArgs"]
}

// museQuestionPrompts reads the questions of a user-input request, or nil
// when one question or one option is invalid: the whole form is refused, so
// no answer reaches Muse for a form that it did not state.
//
// A question needs a nonblank id that no other question uses, nonblank text,
// a header that is text (empty is allowed), an option list, and a single or
// multiple selection mode. An option needs a nonblank label that no other
// option of its question uses. A count must be a whole number from zero to
// the number of options, with the maximum not below the minimum, on every
// question; only a multiple selection states its counts in the prompt. An
// absent count stays absent.
func museQuestionPrompts(params map[string]json.RawMessage) []*leapmuxv1.ControlQuestion {
	// readNativeQuestions is the one validator of Muse's questions: the
	// resolver checks an answer against it, so a prompt states only questions
	// that an answer can reach.
	native, ok := readNativeQuestions(params["questions"])
	if !ok {
		return nil
	}
	questions := make([]*leapmuxv1.ControlQuestion, 0, len(native))
	for _, read := range native {
		question := &leapmuxv1.ControlQuestion{
			Id:          read.ID,
			Header:      read.Header,
			Question:    read.Question,
			Options:     museQuestionOptions(read.Options),
			MultiSelect: read.Selection.Mode == contracts.MuseQuestionSelectionModeMultiple,
		}
		if question.MultiSelect {
			question.MinimumSelections = int32Of(read.Selection.Min)
			question.MaximumSelections = int32Of(read.Selection.Max)
		}
		questions = append(questions, question)
	}
	return questions
}

// int32Of narrows a count that readNativeQuestions checked against the
// option count, or nil for none.
func int32Of(count *int) *int32 {
	if count == nil {
		return nil
	}
	narrowed := int32(*count)
	return &narrowed
}

// museQuestionOptions converts validated native options into prompt options.
// Each option's value is its label, which Muse matches.
func museQuestionOptions(nativeOptions []nativeQuestionOption) []*leapmuxv1.QuestionOption {
	options := make([]*leapmuxv1.QuestionOption, 0, len(nativeOptions))
	for _, option := range nativeOptions {
		label := option.Label
		options = append(options, &leapmuxv1.QuestionOption{
			Value:       &label,
			Label:       label,
			Description: option.Description,
			Preview:     option.Preview,
		})
	}
	return options
}

// isMuseAllowDecision reports whether a Muse approval decision allows the
// call, and isMuseRejectDecision whether it refuses the call. A decision of
// neither set is unknown.
func isMuseAllowDecision(decision string) bool {
	switch decision {
	case contracts.MuseApprovalDecisionApproved, contracts.MuseApprovalDecisionApprovedForSession, contracts.MuseApprovalDecisionApprovedPolicyAmendment:
		return true
	default:
		return false
	}
}

func isMuseRejectDecision(decision string) bool {
	switch decision {
	case contracts.MuseApprovalDecisionDenied, contracts.MuseApprovalDecisionDeniedPolicyAmendment,
		contracts.MuseApprovalDecisionTimedOut, contracts.MuseApprovalDecisionAbort:
		return true
	default:
		return false
	}
}

// museChoiceScope maps a Muse choice scope onto the neutral scope. The once
// scope, and an unknown one, map to none; known reports whether Muse defines
// the scope.
func museChoiceScope(scope string) (mapped leapmuxv1.PermissionScope, known bool) {
	switch scope {
	case contracts.MuseChoiceScopeOnce:
		return leapmuxv1.PermissionScope_PERMISSION_SCOPE_UNSPECIFIED, true
	case contracts.MuseChoiceScopeSession:
		return leapmuxv1.PermissionScope_PERMISSION_SCOPE_SESSION, true
	case contracts.MuseChoiceScopeLocalPersistent:
		return leapmuxv1.PermissionScope_PERMISSION_SCOPE_WORKSPACE, true
	default:
		return leapmuxv1.PermissionScope_PERMISSION_SCOPE_UNSPECIFIED, false
	}
}

// museApprovalPrompt reads an approval request: the tool, the command of its
// subject, and Muse's choices as the options. A choice that remembers the
// decision, for the session or in the workspace, is an always option with
// that scope. It reports false for another method, and for a choice list
// that is invalid or that holds a choice of an unknown decision or scope.
func museApprovalPrompt(payload []byte) (*leapmuxv1.PermissionPrompt, []nativeApprovalChoice, bool) {
	method, params, ok := museMethodParams(payload)
	if !ok || !isMuseApprovalMethod(method) {
		return nil, nil, false
	}
	choices, ok := readApprovalChoices(params["availableChoices"])
	if !ok {
		return nil, nil, false
	}
	options := make([]*leapmuxv1.PermissionOption, 0, len(choices))
	for _, choice := range choices {
		scope, knownScope := museChoiceScope(choice.Scope)
		allow := isMuseAllowDecision(choice.Decision)
		if !knownScope || !allow && !isMuseRejectDecision(choice.Decision) {
			return nil, nil, false
		}
		remembered := scope != leapmuxv1.PermissionScope_PERMISSION_SCOPE_UNSPECIFIED
		var kind leapmuxv1.PermissionOptionKind
		switch {
		case allow && remembered:
			kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS
		case allow:
			kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE
		case remembered:
			kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS
		default:
			kind = leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE
		}
		options = append(options, &leapmuxv1.PermissionOption{OptionId: choice.ID, Kind: kind, Name: choice.Label, Scope: scope})
	}
	subject, _ := providerkit.RawObject(params["subject"])
	title := providerkit.ObjectString(params, "toolName")
	if title == "" {
		title = providerkit.ObjectString(subject, "toolName")
	}
	prompt := &leapmuxv1.PermissionPrompt{
		// reviewerReason states why the model of the :auto-review profile escalated the approval.
		Title: title, Reason: providerkit.ObjectString(params, "reviewerReason"), Command: providerkit.ObjectString(subject, "command"), Options: options,
	}
	prompt.FileChanges, prompt.Call = museApprovedCall(title, providerkit.RawFields(payload)["params"])
	return prompt, choices, true
}

// museApprovedCall returns what an approval lets the call of tool do: the changes of files, and the call for a view
// without the chat. raw holds the params of the approval. The model writes the arguments of the call, so they never
// replace what the approval itself says (providerkit.PermissionInput).
func museApprovedCall(tool string, raw json.RawMessage) (*leapmuxv1.RequestedFileChanges, *leapmuxv1.PermissionCall) {
	params := providerkit.RawFields(raw)
	subject, arguments := providerkit.RawFields(params["subject"]), museArguments(params)
	changes := museFileChanges(tool, arguments, subject)
	// The changes show their file themselves. A read shows only its file. The file of another tool, such as of a command,
	// stands in the subject beside the arguments.
	var shownAccess string
	file := &providerkit.OrderedObject{}
	if changes != nil {
		shownAccess = museAccessWrite
	} else if path := providerkit.ObjectString(subject, "path"); path != "" && slices.Contains(museFileTools.Reads, tool) && providerkit.ObjectString(subject, "kind") == museSubjectFile {
		shownAccess = museAccessRead
		file.Set("path", providerkit.JSONText(path))
	}
	other := museOtherMembers(tool, raw, shownAccess)
	providerkit.AddToFileChanges(changes, &providerkit.OrderedObject{}, other)
	input := providerkit.ArgumentsJSON(providerkit.PermissionInput(file, arguments, other))
	isIncomplete := providerkit.ObjectString(subject, "command") == "" && len(arguments) == 0 && len(file.Keys()) == 0
	return changes, providerkit.PermissionCall("", input, isIncomplete)
}

// The kinds of the subject of an approval, beside museSubjectShell.
const (
	// museSubjectFile is one file.
	museSubjectFile = "fileAccess"
	// museSubjectTool is a tool of no other kind, such as one of a server. The subject says only its name.
	museSubjectTool = "tool"
)

// The access to a file that an approval allows.
const (
	museAccessRead  = "read"
	museAccessWrite = "write"
)

// museKnownParams are the members of an approval that its prompt does not repeat.
var museKnownParams = []string{
	// The title, the arguments, and the options of the prompt.
	"toolName", "rawArgs", "availableChoices",
	// The reason of the prompt. The review model gives it when it leaves the approval to a person.
	"reviewerReason", "judgeEscalated",
	// What the approval belongs to. An approval of a subagent shows in the tab of the subagent.
	"sessionId", "approvalId", "turnId", "taskId", "itemId", "toolCallId", "viewCursor", "sourceRange", "currentRequirementId", "subagentOrigin",
}

// museOtherMembers returns what an approval says beside its tool, its command, its file, and its options: what else its
// subject says, such as the host that the call may reach, and the other members of the approval. shownAccess is the
// access to its file that the prompt shows, or "" when the prompt does not show the file.
func museOtherMembers(tool string, params json.RawMessage, shownAccess string) *providerkit.OrderedObject {
	members := providerkit.OtherMembers(params, museKnownParams...)
	subject := providerkit.OtherMembers(members.Get("subject"))
	text := func(name string) string {
		value, _ := providerkit.RawString(subject.Get(name))
		return value
	}
	kind := text("kind")
	if text("toolName") == tool {
		subject.Delete("toolName")
	}
	// The command of the prompt, and the folder of the agent.
	subject.Delete("command", "workspaceRoot")
	if !providerkit.StatesValue(members.Get(museParamProtectedWrite)) {
		members.Delete(museParamProtectedWrite)
	}
	switch kind {
	case museSubjectShell:
		// The stages repeat the parts of the command.
		subject.Delete("kind", "stages")
	case museSubjectTool:
		subject.Delete("kind")
	case museSubjectFile:
		if shownAccess == "" {
			break
		}
		if text("access") == shownAccess {
			subject.Delete("access")
		}
		// Muse asks because it protects this file.
		subject.Delete("kind", "path")
		members.Delete(museParamProtectedWrite)
	}
	if _, isObject := providerkit.RawObject(members.Get("subject")); isObject {
		members.Delete("subject")
	}
	other := &providerkit.OrderedObject{}
	if len(subject.Keys()) > 0 {
		other.Set("subject", subject.Encode())
	}
	if len(members.Keys()) > 0 {
		other.Set("approval", members.Encode())
	}
	return other
}

// museFileTools are the tools that work with files.
var museFileTools = providerkit.FileTools{Reads: []string{"read_file", "search"}, Changes: []string{"write_file", "edit_file"}}

// museFileChanges returns what an approval allows to change in files, or nil for an approval that changes none. The
// subject states only the path. The arguments of the call have the texts, as JSON text. A tool that changes files does so
// with each access that the subject states.
func museFileChanges(tool string, arguments json.RawMessage, subject map[string]json.RawMessage) *leapmuxv1.RequestedFileChanges {
	kind := providerkit.ObjectString(subject, "kind")
	isRead := kind == museSubjectFile && providerkit.ObjectString(subject, "access") == museAccessRead && !slices.Contains(museFileTools.Changes, tool)
	if kind == museSubjectShell || providerkit.ObjectString(subject, "command") != "" || isRead {
		return nil
	}
	requested := museFileTools.ChangesOf(tool, arguments)
	if path := providerkit.ObjectString(subject, "path"); kind == museSubjectFile && path != "" {
		return providerkit.FileChangesAt(path, requested, arguments)
	}
	return requested
}

// AnswerControlRequest builds Muse's answer as a JSON-RPC result, which
// ResolveControlResponse turns into Muse's own reply:
//
//   - A permission option answers with its choice id.
//   - A refusal with feedback answers with the native choice that the user
//     chose, when it accepts feedback (museRefusalWithFeedback).
//   - A question answers each question with its selected labels, its typed
//     note beside a selection, or its typed text alone. A cancel states the
//     reason.
//
// No other request has a prompt that takes an answer (ReadControlRequest).
func (museProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		return museQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Permission:
		return musePermissionAnswer(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Muse states no %T prompt", input.Prompt.GetKind())
	}
}

// musePermissionAnswer answers the permission prompt of an approval with one
// of Muse's own choices. Only such an approval reads as a permission
// (ReadControlRequest), so the answer refuses a permission decision about
// any other request.
func musePermissionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	_, choices, native := museApprovalPrompt(input.Request.Payload)
	if !native {
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Muse states no approval that this answers")
	}
	if feedback := decision.GetFeedback(); feedback != "" {
		return museRefusalWithFeedback(choices, option.GetOptionId(), feedback, input.RequestID)
	}
	return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, map[string]any{"choiceId": option.GetOptionId()})}, nil
}

// museRefusalWithFeedback is the answer of a refusal with feedback: the
// native choice that the user chose, when it accepts feedback. A refusal that
// is remembered keeps its scope. The feedback goes as the user typed it.
//
// A refusal that Muse cannot take fails: the chosen choice takes no feedback,
// or Muse offers no such choice. A prompt offers Muse's own choices alone
// (museApprovalPrompt), so LeapMux's own deny is no choice here.
func museRefusalWithFeedback(choices []nativeApprovalChoice, optionID, feedback, requestID string) (agent.ControlAnswer, error) {
	for _, choice := range choices {
		if choice.ID != optionID {
			continue
		}
		if !choice.Feedback {
			return agent.ControlAnswer{}, agent.InvalidControlDecision("the Muse choice %q takes no feedback", optionID)
		}
		return agent.ControlAnswer{Content: agent.JSONRPCResult(requestID, map[string]any{"choiceId": choice.ID, "feedback": feedback})}, nil
	}
	return agent.ControlAnswer{}, agent.InvalidControlDecision("Muse offers no choice %q", optionID)
}

// museQuestionAnswer answers a question with one Muse answer for each
// question, in the order of the prompt:
//
//   - A selection states its labels (a multiple selection) or its one label,
//     and any non-whitespace typed text beside it as the note.
//   - A question with no selection states its typed text as the free text.
//
// Both free text and notes stay within Muse's 500-rune limit, and text goes
// as the user typed it. A cancel states the reason, an empty one included.
func museQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, map[string]any{"cancelled": true, "reason": decision.GetFeedback()})}, nil
	}
	answers := make([]map[string]any, 0, len(questions))
	for i, question := range questions {
		answer := agent.QuestionAnswerAt(decision, i)
		typed := answer.GetCustomText()
		entry := map[string]any{"questionId": question.GetId()}
		switch selected := answer.GetSelected(); {
		case len(selected) == 0:
			if utf8.RuneCountInString(typed) > maxMuseQuestionTextRunes {
				return agent.ControlAnswer{}, agent.InvalidControlDecision("question %d free text exceeds %d characters, including the paths of any attached files", i+1, maxMuseQuestionTextRunes)
			}
			entry["freeText"] = typed
		case question.GetMultiSelect():
			entry["selectedLabels"] = selected
		default:
			entry["selectedLabel"] = selected[0]
		}
		if len(answer.GetSelected()) > 0 && agent.TrimJavaScriptSpace(typed) != "" {
			if utf8.RuneCountInString(typed) > maxMuseQuestionTextRunes {
				return agent.ControlAnswer{}, agent.InvalidControlDecision("question %d note exceeds %d characters, including the paths of any attached files", i+1, maxMuseQuestionTextRunes)
			}
			entry["note"] = typed
		}
		answers = append(answers, entry)
	}
	return agent.ControlAnswer{Content: agent.JSONRPCResult(input.RequestID, map[string]any{"answers": answers})}, nil
}
