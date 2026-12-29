package ohmypi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The Worker publishes each extension_ui_request dialog as omp sent it:
//
//   - A tool approval is a `select` titled "Allow tool: <name>", whose
//     further lines state the call's details, and whose options hold Approve
//     and Deny. It offers no "always" answer.
//   - A plan approval is a `select` whose options hold "Approve and execute"
//     and "Refine plan", with a `planFilePath` or plan-approval title.
//   - Any other `select` is a question, answered with one of its options.
//   - A `form` holds the HTML form of an `ask` call. A form of choice fields
//     is a list of questions, and any other form is the form of an
//     elicitation (ask.go). Each is answered with the form's data.
//   - A `confirm`, an `input` and an `editor` are dialogs.
//
// omp reads one extension_ui_response for each dialog: a value, a
// confirmation, the form data, or a cancellation.

// The detail line of an approval title that states the command of a `bash`
// call, and the section that omp's extension wrapper appends below the
// details.
const (
	approvalCommandLabel = "Command: "
	approvalSafetyChecks = "\nProvider safety checks:"
)

// The two choices of omp's native plan-approval select (`rpc-plan.ts`), and
// the custom message type of the internal plan-mode instructions that omp
// injects without `display: false`.
const (
	planDialogApprove         = "Approve and execute"
	planDialogRefine          = "Refine plan"
	customTypePlanModeContext = "plan-mode-context"
)

// selectDefaultTitle heads a select that states no title.
const selectDefaultTitle = "Choose an option"

// dialogShape is the control and the heading of a dialog method that draws
// as a dialog.
type dialogShape struct {
	variant      leapmuxv1.DialogVariant
	defaultTitle string
}

var dialogShapes = map[string]dialogShape{
	contracts.OhMyPiDialogMethodConfirm: {leapmuxv1.DialogVariant_DIALOG_VARIANT_CONFIRM, "Confirm"},
	contracts.OhMyPiDialogMethodInput:   {leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT, "Enter a value"},
	contracts.OhMyPiDialogMethodEditor:  {leapmuxv1.DialogVariant_DIALOG_VARIANT_EDITOR, "Enter your response"},
}

// ompControlPayload holds the fields of one omp control request. Each field
// is read on its own, so a field of the wrong type reads as absent and
// leaves the other fields readable.
type ompControlPayload map[string]json.RawMessage

func readOmpControlPayload(payload []byte) ompControlPayload {
	return providerkit.RawFields(payload)
}

// text returns the string field key, or "" when it is absent or no string.
func (p ompControlPayload) text(key string) string {
	return providerkit.ObjectString(p, key)
}

func (p ompControlPayload) method() string { return p.text("method") }

func (p ompControlPayload) isExtensionUIRequest() bool {
	return p.text("type") == contracts.OhMyPiEventExtensionUIRequest
}

// isFormRequest reports whether the request is a `form` dialog: the whole
// HTML form of an `ask` call.
func (p ompControlPayload) isFormRequest() bool {
	return p.isExtensionUIRequest() && p.method() == contracts.OhMyPiDialogMethodForm
}

// isApprovalWithOptions reports whether the select request is omp's tool
// approval given already-decoded string options.
func (p ompControlPayload) isApprovalWithOptions(options []string) bool {
	return strings.HasPrefix(p.text("title"), contracts.OhMyPiApprovalDialogTitlePrefix) &&
		slices.Contains(options, contracts.OhMyPiApprovalDialogApprove) &&
		slices.Contains(options, contracts.OhMyPiApprovalDialogDeny)
}

func isPlanApprovalTitle(title string) bool {
	first, _, _ := strings.Cut(title, "\n")
	return strings.HasPrefix(first, "Approve plan ") && strings.HasSuffix(first, " and start implementation?")
}

func isPlanApprovalDialog(method, title, planFilePath string, options []string) bool {
	if method != contracts.OhMyPiDialogMethodSelect {
		return false
	}
	if !slices.Contains(options, planDialogApprove) || !slices.Contains(options, planDialogRefine) {
		return false
	}
	return strings.TrimSpace(planFilePath) != "" || isPlanApprovalTitle(title)
}

func planBodyFromTitle(title string) string {
	_, body, ok := strings.Cut(title, "\n\n")
	if !ok {
		return ""
	}
	return strings.TrimSpace(body)
}

func (p ompControlPayload) isPlanApprovalWithOptions(options []string) bool {
	return isPlanApprovalDialog(p.method(), p.text("title"), p.text("planFilePath"), options)
}

func (p ompControlPayload) isPlanApproval() bool {
	if !p.isExtensionUIRequest() || p.method() != contracts.OhMyPiDialogMethodSelect {
		return false
	}
	return p.isPlanApprovalWithOptions(p.stringOptions())
}

// isApproval reports whether the request is omp's tool approval: a `select`
// whose title starts with the approval prefix and whose options hold both
// Approve and Deny. The title may state no tool name, and the options may
// hold more answers, which the approval does not offer.
func (p ompControlPayload) isApproval() bool {
	if !p.isExtensionUIRequest() || p.method() != contracts.OhMyPiDialogMethodSelect {
		return false
	}
	return p.isApprovalWithOptions(p.stringOptions())
}

// stringOptions returns the string options of a select. An option of another
// type is dropped.
func (p ompControlPayload) stringOptions() []string {
	return providerkit.RawStrings(p["options"])
}

// rawText reads a JSON string, or "" for any other value.
func rawText(raw json.RawMessage) string {
	value, _ := providerkit.RawString(raw)
	return value
}

// ReadControlRequest reads omp's control requests:
//
//   - A form of choice fields reads as questions, and any other form as the
//     form of an elicitation. Either states the instruction of its `ask` call
//     as its message.
//   - A select reads as a question, and a tool approval as a permission.
//   - A confirm, an input or an editor reads as a dialog.
//
// A form that the Worker cannot read as omp reads it, and a form that asks
// nothing, read as an unrecognized request. Any other request reads as the
// generic permission.
func (ompProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	payload := readOmpControlPayload(input.Payload)
	if payload.isFormRequest() {
		form, err := readAskForm(askFormRequestOf(payload, len(input.Payload)))
		if err != nil || form.empty() {
			return agent.UnrecognizedControlPrompt()
		}
		instruction := askInstruction(input, payload.text("html"))
		if questions, ok := form.choiceQuestions(); ok {
			prompt := questionPrompt(controlQuestions(questions))
			prompt.GetQuestion().Message = instruction
			return prompt
		}
		return &leapmuxv1.ControlPrompt{
			Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: askElicitationPrompt(form, instruction)},
			// The form takes every answer through its own fields.
			EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE,
		}
	}
	if payload.isExtensionUIRequest() && payload.method() == contracts.OhMyPiDialogMethodSelect {
		options := payload.stringOptions()
		if payload.isPlanApprovalWithOptions(options) {
			return &leapmuxv1.ControlPrompt{
				Kind: &leapmuxv1.ControlPrompt_Plan{Plan: planPrompt(options)},
				// The composer's text revises the plan: it refuses the plan, and
				// the Worker sends the text after the refusal.
				EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK,
			}
		}
		if payload.isApprovalWithOptions(options) {
			return &leapmuxv1.ControlPrompt{
				Kind: &leapmuxv1.ControlPrompt_Permission{Permission: approvalPrompt(payload, input)},
				// The composer's text explains a Deny, and the Worker sends it
				// after the answer.
				EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_FEEDBACK,
			}
		}
		return questionPrompt([]*leapmuxv1.ControlQuestion{{
			Question: cmp.Or(payload.text("title"), selectDefaultTitle),
			Options:  selectQuestionOptions(payload, options),
			// omp takes one of the select's own options as its value.
			AllowCustomText: new(false),
		}})
	}
	if dialog := dialogPrompt(payload); dialog != nil {
		return &leapmuxv1.ControlPrompt{
			Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: dialog},
			// A dialog takes its answer through its own controls.
			EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE,
		}
	}
	prompt := agent.GenericPermissionPrompt()
	// omp reads no text beside the answer of a request that it did not
	// state.
	prompt.EditorPurpose = leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_NONE
	return prompt
}

// ShellCommandOf returns the command of an approval of the bash tool, from the start frame of its call.
// The title of the approval can hold a shortened command, so it does not count.
//
// The approval itself must state its call. An older omp states none, and LeapMux then takes the one
// call that runs (approvalCall), which can be another one than the call of the approval.
func (ompProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	payload := readOmpControlPayload(input.Payload)
	if !payload.isApproval() || approvalToolName(payload) != contracts.OhMyPiToolBash || strings.Contains(payload.text("title"), approvalSafetyChecks) {
		return "", false
	}
	callID := payload.text(contracts.OhMyPiFrameFieldToolCallID)
	frame := approvedCall(payload, input)
	arguments, _, ok := approvalArgs(frame, contracts.OhMyPiToolBash)
	if !ok || callID == "" || callID != rawText(frame[contracts.OhMyPiFrameFieldToolCallID]) {
		return "", false
	}
	return providerkit.ShellCommandOfCall(arguments)
}

// approvalToolName is the tool of a tool approval, from the first line of its title.
func approvalToolName(payload ompControlPayload) string {
	first, _, _ := strings.Cut(payload.text("title"), "\n")
	return strings.TrimSpace(strings.TrimPrefix(first, contracts.OhMyPiApprovalDialogTitlePrefix))
}

// askInstruction is the instruction of the `ask` call that asks the form of
// markup: the `i` argument of the call's start frame, which is the request's
// source (dialogSource). It is "" when the source is no start frame of an `ask`
// call that asks this form, or when the call states no instruction.
func askInstruction(input agent.ControlRequestInput, markup string) string {
	frame := providerkit.ReadSourceObject(input)
	if frame == nil || rawText(frame["type"]) != contracts.OhMyPiEventToolExecutionStart ||
		rawText(frame[contracts.OhMyPiFrameFieldToolName]) != contracts.OhMyPiToolAsk {
		return ""
	}
	args := providerkit.RawFields(frame[contracts.OhMyPiFrameFieldArgs])
	if rawText(args[contracts.OhMyPiAskArgumentHTML]) != markup {
		return ""
	}
	return strings.TrimFunc(rawText(args[contracts.OhMyPiAskArgumentInstruction]), askHTMLSpace)
}

// questionPrompt is the prompt of questions whose typed answer the
// composer's text gives. A question whose allow_custom_text is false takes
// its options alone, and a client offers no text for it
// (agent.WithEditorPurpose).
func questionPrompt(questions []*leapmuxv1.ControlQuestion) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{
		Kind:          &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: questions}},
		EditorPurpose: leapmuxv1.ControlEditorPurpose_CONTROL_EDITOR_PURPOSE_ANSWER,
	}
}

// controlQuestions states the questions of a form as neutral questions.
//
// Each option answers by its Value, which differs from the label that it
// shows, and shows its DisplayLabel when the form states one. A preview that
// is all white space states none.
//
// A field that the form checks no option of states no selection, so the
// question stays unanswered until the reader answers it. Otherwise the
// question starts from the options that the form checks, and from the first
// one alone when it is not multiple-choice. A disabled option is not one the
// reader can choose, so a form that checks only disabled options starts from
// an empty selection, which answers a question that permits an empty answer.
func controlQuestions(questions []askQuestion) []*leapmuxv1.ControlQuestion {
	out := make([]*leapmuxv1.ControlQuestion, 0, len(questions))
	for _, question := range questions {
		options := make([]*leapmuxv1.QuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			neutral := &leapmuxv1.QuestionOption{
				Value:       new(option.Value),
				Label:       cmp.Or(option.DisplayLabel, option.Label),
				Description: option.Description,
			}
			if agent.TrimJavaScriptSpace(option.Preview) != "" {
				neutral.Preview = option.Preview
			}
			options = append(options, neutral)
		}
		var initial *leapmuxv1.QuestionSelections
		if len(question.InitialSelections) > 0 {
			initial = &leapmuxv1.QuestionSelections{Values: question.initialValues()}
		}
		out = append(out, &leapmuxv1.ControlQuestion{
			Id:                question.ID,
			Header:            question.Header,
			Question:          question.Question,
			Context:           question.Context.markdown(),
			Options:           options,
			MultiSelect:       question.Multi,
			AllowEmpty:        question.AllowEmpty,
			AllowCustomText:   new(question.AllowCustomText),
			InitialSelections: initial,
		})
	}
	return out
}

// selectQuestionOptions reads the options of a select, with the description
// that omp sends beside each one in `optionDetails`, matched by position.
func selectQuestionOptions(payload ompControlPayload, labels []string) []*leapmuxv1.QuestionOption {
	var details []json.RawMessage
	_ = json.Unmarshal(payload["optionDetails"], &details)
	options := make([]*leapmuxv1.QuestionOption, 0, len(labels))
	for i, label := range labels {
		option := &leapmuxv1.QuestionOption{Label: label}
		if i < len(details) {
			option.Description = rawText(providerkit.RawFields(details[i])["description"])
		}
		options = append(options, option)
	}
	return options
}

// approvalOptions are the two answers of omp's tool approval.
func approvalOptions() []*leapmuxv1.PermissionOption {
	return []*leapmuxv1.PermissionOption{
		{
			OptionId: contracts.OhMyPiApprovalDialogApprove,
			Kind:     leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE,
			Name:     contracts.OhMyPiApprovalDialogApprove,
		},
		{
			OptionId: contracts.OhMyPiApprovalDialogDeny,
			Kind:     leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE,
			Name:     contracts.OhMyPiApprovalDialogDeny,
		},
	}
}

// approvalPrompt reads a tool approval. The first line of its title identifies
// the tool. The further lines state the call's details, the command of a
// `bash` call last, and omp's extension wrapper can append a section of
// safety checks below them.
//
// The Worker points the request at the start frame of the call when exactly
// one call of the tool runs (approvalCall). The frame's arguments are
// then the call's input, and its command wins over the title's, which omp
// shortens. Only `bash` runs a command: another tool can have an argument
// `command`, or a text with such a line, and it can change a file.
func approvalPrompt(payload ompControlPayload, input agent.ControlRequestInput) *leapmuxv1.PermissionPrompt {
	_, body, _ := strings.Cut(payload.text("title"), "\n")
	toolName := approvalToolName(payload)
	isCommand := toolName == contracts.OhMyPiToolBash
	command, rest := "", body
	if isCommand {
		command, rest = splitApprovalCommand(body)
	}
	permission := &leapmuxv1.PermissionPrompt{
		Title:   toolName,
		Reason:  strings.TrimSpace(rest),
		Command: command,
		Options: approvalOptions(),
	}
	args, fields, ok := approvalArgs(approvedCall(payload, input), toolName)
	if ok {
		permission.InputJson = string(args)
		if argCommand := rawText(fields["command"]); isCommand && argCommand != "" {
			permission.Command = argCommand
		}
	} else {
		// omp shortens the command in the title, and it leaves arguments out.
		permission.Call = &leapmuxv1.PermissionCall{Incomplete: true}
	}
	if permission.GetCommand() == "" {
		permission.FileChanges = approvalFileTools.ChangesOf(toolName, args)
		// Without the arguments, the title is the only place with the path.
		if path := approvalPath(body); path != "" && permission.GetFileChanges() != nil && !ok {
			permission.FileChanges.Changes = []*leapmuxv1.RequestedFileChange{{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT}}
		}
	}
	return permission
}

// approvalFileTools are omp's tools that work with files.
var approvalFileTools = providerkit.FileTools{
	Reads: []string{
		contracts.OhMyPiToolRead, contracts.OhMyPiToolGlob, contracts.OhMyPiToolGrep, contracts.OhMyPiToolFind, contracts.OhMyPiToolAstGrep,
	},
	Changes: []string{contracts.OhMyPiToolEdit, contracts.OhMyPiToolApplyPatch, contracts.OhMyPiToolWrite},
}

// approvalPath returns the path that the first detail of an approval title states, as `File: <path>` for an edit and
// as `Path: <path>` for a write.
func approvalPath(body string) string {
	first, _, _ := strings.Cut(body, "\n")
	for _, label := range []string{"File: ", "Path: "} {
		if path, found := strings.CutPrefix(first, label); found {
			return path
		}
	}
	return ""
}

// approvedCall returns the start frame of the call that an approval asks about, or nil when nobody knows it. The source
// of the request is the one call of the tool that runs, which can be another one, so the call that the approval states
// wins. The Worker returns the row of that call only when the request is certainly about it (agent.ControlRequestInput).
func approvedCall(payload ompControlPayload, input agent.ControlRequestInput) map[string]json.RawMessage {
	source := providerkit.ReadSourceObject(input)
	callID := payload.text(contracts.OhMyPiFrameFieldToolCallID)
	if callID == "" || callID == rawText(source[contracts.OhMyPiFrameFieldToolCallID]) {
		return source
	}
	row, found := input.SpanRequest(callID)
	if !found {
		return nil
	}
	return providerkit.RawFields(row.Original)
}

// approvalArgs returns the arguments of the call that an approval asks
// about, from the call's own start frame, and false when the frame is no
// start frame of the tool or states no arguments object.
func approvalArgs(frame map[string]json.RawMessage, toolName string) (json.RawMessage, map[string]json.RawMessage, bool) {
	if rawText(frame["type"]) != contracts.OhMyPiEventToolExecutionStart ||
		rawText(frame[contracts.OhMyPiFrameFieldToolName]) != toolName {
		return nil, nil, false
	}
	args := frame[contracts.OhMyPiFrameFieldArgs]
	fields := providerkit.RawFields(args)
	if fields == nil {
		return nil, nil, false
	}
	return args, fields, true
}

// splitApprovalCommand splits the details of an approval title into the
// command and the lines around it. The command is the last detail and can
// hold newlines of its own, so it runs to the end of the title, or to the
// safety-check section. A title with no command line returns body as the
// rest.
func splitApprovalCommand(body string) (command, rest string) {
	start := -1
	if strings.HasPrefix(body, approvalCommandLabel) {
		start = 0
	} else if i := strings.Index(body, "\n"+approvalCommandLabel); i >= 0 {
		start = i + 1
	}
	if start < 0 {
		return "", body
	}
	after := body[start+len(approvalCommandLabel):]
	command, tail := after, ""
	if end := strings.Index(after, approvalSafetyChecks); end >= 0 {
		command, tail = after[:end], after[end:]
	}
	return command, strings.TrimSpace(body[:start] + tail)
}

// dialogPrompt reads a `confirm`, an `input` or an `editor`, or returns nil
// for any other request. omp states each field that a dialog carries: a
// confirm's message, an input's hint, an editor's draft, and the deadline
// after which omp answers the dialog itself.
func dialogPrompt(payload ompControlPayload) *leapmuxv1.DialogPrompt {
	if !payload.isExtensionUIRequest() {
		return nil
	}
	shape, ok := dialogShapes[payload.method()]
	if !ok {
		return nil
	}
	variant := shape.variant
	// An extension masks an input that asks for a secret, such as a password.
	if variant == leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT && providerkit.RawBool(payload["secret"]) {
		variant = leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET
	}
	return &leapmuxv1.DialogPrompt{
		Title:       cmp.Or(payload.text("title"), shape.defaultTitle),
		Message:     payload.text("message"),
		Placeholder: payload.text("placeholder"),
		Prefill:     payload.text("prefill"),
		Variant:     variant,
		TimeoutMs:   providerkit.DialogTimeoutMillis(payload["timeout"]),
	}
}

// AnswerControlRequest builds omp's answer for one decision: the
// extension_ui_response that carries a value, a confirmation, the data of a
// form, or a cancellation.
func (ompProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	payload := readOmpControlPayload(input.Request.Payload)
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		if payload.isFormRequest() {
			return formAnswer(input, askFormRequestOf(payload, len(input.Request.Payload)))
		}
		return selectQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Permission:
		if payload.isApproval() {
			return approvalAnswer(input)
		}
		// A request that omp did not state takes LeapMux's neutral allow or deny.
		return agent.AnswerAllowDeny(input)
	case *leapmuxv1.ControlPrompt_Plan:
		if !payload.isPlanApproval() {
			return agent.ControlAnswer{}, agent.InvalidControlDecision("the Oh My Pi request is not a plan approval")
		}
		return agent.AnswerNeutralPlan(input)
	case *leapmuxv1.ControlPrompt_Dialog:
		return dialogAnswer(input)
	case *leapmuxv1.ControlPrompt_Elicitation:
		if payload.isFormRequest() {
			return elicitationFormAnswer(input, askFormRequestOf(payload, len(input.Request.Payload)))
		}
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Oh My Pi states an elicitation for a form alone")
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Oh My Pi states no %T prompt", input.Prompt.GetKind())
	}
}

// dialogResponse is omp's answer to one dialog: an extension_ui_response
// whose field states a value, a confirmation or a cancellation.
func dialogResponse(requestID, field string, value any) (agent.ControlAnswer, error) {
	content, err := json.Marshal(map[string]any{
		contracts.OhMyPiDialogResponseType: contracts.OhMyPiEventExtensionUIResponse,
		contracts.OhMyPiDialogResponseID:   requestID,
		field:                              value,
	})
	if err != nil {
		return agent.ControlAnswer{}, fmt.Errorf("encode the Oh My Pi dialog answer: %w", err)
	}
	return agent.ControlAnswer{Content: content}, nil
}

func valueResponse(requestID, value string) (agent.ControlAnswer, error) {
	return dialogResponse(requestID, contracts.OhMyPiDialogResponseValue, value)
}

func cancelResponse(requestID string) (agent.ControlAnswer, error) {
	return dialogResponse(requestID, contracts.OhMyPiDialogResponseCancelled, true)
}

// formAnswer answers a form with its data, which askFormData builds from the
// decision. A refusal cancels the form. The `ask` tool then ends omp's run,
// and the cancellation carries no reason, so the decision's feedback goes
// nowhere.
func formAnswer(input agent.ControlAnswerInput, request askFormRequest) (agent.ControlAnswer, error) {
	decision, _, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		return cancelResponse(input.RequestID)
	}
	// ReadControlRequest read the prompt from the same form, so this succeeds
	// for a form of choice fields.
	questions, err := readAskChoiceQuestions(request)
	if err != nil {
		return agent.ControlAnswer{}, fmt.Errorf("read the Oh My Pi form: %w", err)
	}
	data, err := askFormData(questions, decision)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	return dialogResponse(input.RequestID, contracts.OhMyPiDialogResponseData, data)
}

// selectQuestionAnswer answers a select with its one value: the chosen
// option. The prompt states the select's options alone, so
// QuestionDecisionOf refuses typed text, and refuses an answer with no
// option. An option whose label is blank cancels the select, because omp
// refuses a blank value for one. A refusal cancels it too, with no reason.
func selectQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		return cancelResponse(input.RequestID)
	}
	// ReadControlRequest states exactly one question for a select; a nil
	// question reads as a question that is not multiple-choice.
	var question *leapmuxv1.ControlQuestion
	if len(questions) > 0 {
		question = questions[0]
	}
	values := agent.QuestionAnswerValues(question, agent.QuestionAnswerAt(decision, 0))
	if len(values) == 0 || agent.TrimJavaScriptSpace(values[0]) == "" {
		return cancelResponse(input.RequestID)
	}
	return valueResponse(input.RequestID, values[0])
}

// approvalAnswer answers a tool approval with the chosen option's word as the
// dialog's value. omp's Deny carries no reason, so the feedback of a refusal
// follows the answer as the user's next message.
func approvalAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	feedback := decision.GetFeedback()
	answer, err := valueResponse(input.RequestID, option.GetOptionId())
	if err == nil && agent.TrimJavaScriptSpace(feedback) != "" {
		answer.FollowUp = feedback
	}
	return answer, err
}

// dialogAnswer answers a dialog: a confirm takes a confirmation, an input or
// an editor takes its value, the empty text included, and a cancellation
// dismisses any dialog.
func dialogAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, _, err := agent.DialogDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	switch decision.GetAction() {
	case leapmuxv1.DialogAction_DIALOG_ACTION_CONFIRM:
		return dialogResponse(input.RequestID, contracts.OhMyPiDialogResponseConfirmed, true)
	case leapmuxv1.DialogAction_DIALOG_ACTION_REFUSE:
		return dialogResponse(input.RequestID, contracts.OhMyPiDialogResponseConfirmed, false)
	case leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT:
		return valueResponse(input.RequestID, decision.GetValue())
	default:
		return cancelResponse(input.RequestID)
	}
}

// planPrompt reads omp's plan-approval select. The full plan is persisted to
// the transcript when the dialog arrives (recordPlanApproval), because omp's
// dialog title truncates plans longer than 12 lines. Any option beyond Approve
// and Refine becomes a choice.
func planPrompt(options []string) *leapmuxv1.PlanPrompt {
	plan := &leapmuxv1.PlanPrompt{}
	for _, option := range options {
		if option != planDialogApprove && option != planDialogRefine {
			plan.Choices = append(plan.Choices, &leapmuxv1.PlanChoice{
				Id: option, Label: option, Effect: leapmuxv1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_OTHER,
			})
		}
	}
	return plan
}

// resolvePlanApproval translates the neutral plan decision built by
// AnswerNeutralPlan into omp's extension_ui_response, and queues refusal
// feedback as a follow-up message because omp's select carries no reason.
func resolvePlanApproval(ctx agent.ControlResponseContext, payload ompControlPayload) agent.ControlResponseResolution {
	result := agent.DefaultControlResponseResolution(ctx)
	_, behavior, message, decoded := agent.DecodeControlBehavior(ctx.ResponseContent)
	if !decoded || (behavior != contracts.ControlAnswerBehaviorAllow && behavior != contracts.ControlAnswerBehaviorDeny) {
		result.Refuse(agent.RefusalNoDecision)
		return result
	}
	choice := agent.DecodeControlChoice(ctx.ResponseContent)
	var value string
	switch {
	case choice != "":
		if !slices.Contains(payload.stringOptions(), choice) {
			result.Refuse(agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI, choice))
			return result
		}
		value = choice
	case behavior == contracts.ControlAnswerBehaviorAllow:
		value = planDialogApprove
	default:
		value = planDialogRefine
	}
	answer, err := valueResponse(ctx.RequestID, value)
	if err != nil {
		result.Refuse(agent.RefusalUnencodableReply)
		return result
	}
	result.Content = answer.Content
	result.PlanModeControl = agent.PlanModeControlExit
	if behavior == contracts.ControlAnswerBehaviorDeny && choice == "" && agent.TrimJavaScriptSpace(message) != "" {
		result.FollowUp = agent.ControlFollowUp{
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_CONTROL_FEEDBACK,
			Text: message,
		}
	}
	return result
}
