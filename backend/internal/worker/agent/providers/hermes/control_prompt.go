package hermes

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// recommendedSuffix marks the choice that the model recommends. Hermes adds it to
// the text, and accepts the answer without it.
const recommendedSuffix = " (Recommended)"

// approvalOptions gives the prompt option of each native choice, in the order
// that the prompt shows.
//
// "Always" is wider than in other agents: Hermes writes the rule to the
// configuration of the profile, so it holds in every chat of every client, and
// after a restart. The label states that.
var approvalOptions = []*leapmuxv1.PermissionOption{
	{OptionId: contracts.HermesApprovalChoiceOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow once"},
	{
		OptionId: contracts.HermesApprovalChoiceSession, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
		Name: "Allow in this session", Scope: leapmuxv1.PermissionScope_PERMISSION_SCOPE_SESSION,
	},
	{
		OptionId: contracts.HermesApprovalChoiceAlways, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS,
		Name: "Always allow, in every Hermes chat", Scope: leapmuxv1.PermissionScope_PERMISSION_SCOPE_USER,
		ScopeLabel: "every Hermes chat",
	},
	{OptionId: contracts.HermesApprovalChoiceDeny, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Deny"},
}

// offeredApprovals returns the options that Hermes offers for one approval. A
// request can leave out the two wider choices.
func offeredApprovals(choices []string) []*leapmuxv1.PermissionOption {
	var offered []*leapmuxv1.PermissionOption
	for _, option := range approvalOptions {
		if slices.Contains(choices, option.GetOptionId()) {
			offered = append(offered, option)
		}
	}
	return offered
}

// ReadControlRequest reads the requests that the agent publishes: an approval, a
// single question, a set of questions, a request of one string, and LeapMux's own
// question about the trust of the project. An MCP form arrives as a set of
// questions.
func (hermesProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	if prompt, ok := providerkit.ReadWorkspaceTrustPrompt(input.Payload, leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES); ok {
		return prompt
	}
	if prompt, ok := readPrompt(input.Payload); ok {
		switch prompt.Kind {
		case promptKindApproval:
			if options := offeredApprovals(prompt.Choices); len(options) > 0 {
				return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: approvalPrompt(prompt, input.Payload, options)}}
			}
		case promptKindClarify:
			if prompt.Question != "" {
				return questionPrompt([]nativeQuestion{{ID: "answer", Question: prompt.Question, Choices: prompt.Choices, MultiSelect: prompt.MultiSelect}})
			}
		}
		return agent.UnrecognizedControlPrompt()
	}
	if questions, ok := readQuestions(input.Payload); ok {
		return questionPrompt(questions)
	}
	if request, ok := readValueRequest(input.Payload); ok {
		return valuePrompt(request)
	}
	return agent.UnrecognizedControlPrompt()
}

// localMachine is the RunsOn of a command that runs on the machine of Hermes itself.
const localMachine = "local"

// reasonMember is the member of an approval in which Hermes says which of its rules asks. It decides nothing.
const reasonMember = "why"

// approvalKindCommand is the ApprovalKind of a command. Hermes leaves it out.
const approvalKindCommand = "command"

// approvalTitles are the titles of the approvals that ask about no command, by their kind. A kind that is not here is a
// title itself.
var approvalTitles = map[string]string{
	"schedule":      "New schedule",
	"schedule_edit": "Change of a schedule",
	"access":        "Access to a folder",
	"network":       "Access to a host",
}

// shownApprovalMembers are the members of an approval that need no place of their own.
var shownApprovalMembers = []string{
	// What the prompt shows. editChanges shows the edit.
	"command", "description", "choices", "edit",
	// What identifies the approval.
	"kind", "prompt_id", "execution_generation",
	// How long Hermes waits for the answer.
	"timeout_s", "created_at", "deadline_at", "remaining_s",
}

// approvalPrompt reads an approval. Its prompt in the chat shows the command and the description. All other members say
// what the answer allows, such as the machine of the command, the jobs of a schedule, or the receivers of a mail. They
// stand in the call, also a member that a later version of Hermes adds. raw is the approval as Hermes sent it.
func approvalPrompt(prompt nativePrompt, raw json.RawMessage, options []*leapmuxv1.PermissionOption) *leapmuxv1.PermissionPrompt {
	permission := &leapmuxv1.PermissionPrompt{
		Title: contracts.HermesToolTerminal, Reason: prompt.Description, Command: prompt.Command, FileChanges: editChanges(prompt.Edit), Options: options,
	}
	if permission.GetFileChanges() == nil {
		permission.FileChanges = protectedWriteChanges(prompt)
	}
	// Hermes does not send the arguments of a tool that a rule of a plugin stops.
	isIncomplete := prompt.RunsOn == "" && pluginRuleLabel.MatchString(prompt.Command)
	var command string
	var arguments json.RawMessage
	if tool, stated, ok := stoppedCall(prompt); ok {
		permission.FileChanges = stoppedCallChanges(tool, stated)
		isIncomplete = !json.Valid(stated)
		if tool == contracts.HermesToolTerminal {
			command, arguments = stoppedCommand(stated)
		}
	}
	other := providerkit.OtherMembers(raw, shownApprovalMembers...)
	if prompt.RunsOn == localMachine {
		other.Delete("runs_on")
		if isLocalBoundary(other.Get("boundary")) {
			other.Delete("boundary")
		}
	}
	if prompt.ApprovalKind == approvalKindCommand {
		other.Delete("approval_kind")
	} else if prompt.ApprovalKind != "" {
		permission.Title = cmp.Or(approvalTitles[prompt.ApprovalKind], prompt.ApprovalKind)
		// The command is only a label that Hermes makes, and the description says what the answer allows. A client shows a
		// member "description" beside a command as the words of the agent, so it needs another name here.
		card := &providerkit.OrderedObject{}
		card.Set("details", providerkit.JSONText(prompt.Description))
		card.Merge(other)
		other = card
	}
	subject := &providerkit.OrderedObject{}
	providerkit.AddToFileChanges(permission.GetFileChanges(), subject, other)
	permission.Call = providerkit.PermissionCall(command, string(providerkit.PermissionInput(subject, arguments, other)), isIncomplete)
	// It must come from the approval. The arguments of the model can have the same name.
	if reason, _ := providerkit.RawString(other.Get(reasonMember)); strings.TrimSpace(reason) != "" {
		permission.Call.ReasonArgument = reasonMember
		permission.Call.IsStandardReason = isStandardReason(reason)
	}
	return permission
}

// isLocalBoundary reports whether the facts about the place of a command say no more than localMachine does: it runs on
// the machine of Hermes, outside of each sandbox. Hermes sends them with every such command.
func isLocalBoundary(raw json.RawMessage) bool {
	type fact struct {
		Scope  string `json:"scope"`
		Policy string `json:"policy"`
		Source string `json:"source"`
	}
	type boundary struct {
		Host         string `json:"host"`
		Availability string `json:"availability"`
		Mounts       fact   `json:"mounts"`
		Network      fact   `json:"network"`
	}
	facts := json.NewDecoder(bytes.NewReader(raw))
	// A fact that a later version of Hermes adds stays visible.
	facts.DisallowUnknownFields()
	var stated boundary
	return facts.Decode(&stated) == nil && stated == boundary{
		Host: "tool_host", Availability: "verified",
		Mounts: fact{Scope: "host", Source: "configured"}, Network: fact{Policy: "unrestricted", Source: "configured"},
	}
}

// Hermes writes a label in place of the command when an approval asks about something else. Such an approval states no
// machine, and each command does. A shell can run several lines that start and end as a label does.
const (
	writeLabelStart       = "<write to "
	writeLabelEnd         = ">"
	writeDescriptionStart = "Write to "
	ruleDescriptionStart  = "approvals.tools rule "
)

var pluginRuleLabel = regexp.MustCompile(`^<[^<>\n]+> \(plugin approval rule\)$`)

// fileTools are the tools of Hermes that work with files.
var fileTools = providerkit.FileTools{
	Reads:   []string{contracts.HermesToolReadFile, contracts.HermesToolSearchFiles, contracts.HermesToolSkillView, contracts.HermesToolVisionAnalyze},
	Changes: []string{contracts.HermesToolWriteFile, contracts.HermesToolPatch},
}

// stoppedCall returns the call that a rule of the user about tools stops, and false for another approval. Its label is
// the name of the tool with the arguments as JSON. Hermes cuts long arguments, and they are no JSON then.
func stoppedCall(prompt nativePrompt) (tool string, arguments json.RawMessage, ok bool) {
	if prompt.RunsOn != "" || !strings.HasPrefix(prompt.Description, ruleDescriptionStart) {
		return "", nil, false
	}
	tool, text, ok := strings.Cut(prompt.Command, " ")
	return tool, json.RawMessage(text), ok
}

// stoppedCommand returns the command that a call of the shell runs, and its other arguments. A call that states no command
// returns neither, and its label stays the command of the prompt.
func stoppedCommand(call json.RawMessage) (command string, arguments json.RawMessage) {
	rest := providerkit.ReadOrderedObject(call)
	command, _ = rest.TakeString("command")
	if strings.TrimSpace(command) == "" {
		return "", nil
	}
	return command, json.RawMessage(rest.Text())
}

// stoppedCallChanges returns what a call asks to change in files, or nil for a call that changes none.
func stoppedCallChanges(tool string, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	if tool == contracts.HermesToolTerminal {
		// A path in a command, such as its folder, is no path of a change.
		return nil
	}
	requested := fileTools.ChangesOf(tool, arguments)
	if requested == nil && tool == contracts.HermesToolSkillManage {
		// It changes the files of a skill, and it can state the name of the skill alone.
		return &leapmuxv1.RequestedFileChanges{OtherArgumentsJson: providerkit.ArgumentsJSON(arguments)}
	}
	return requested
}

// protectedWriteChanges returns the files of an approval of a write to protected files, or nil for another approval.
// Hermes sends the paths alone, so a change has no operation and no text. It joins several paths with a comma, which a
// path can also have, so its label stays visible then.
func protectedWriteChanges(prompt nativePrompt) *leapmuxv1.RequestedFileChanges {
	targets, isStart := strings.CutPrefix(prompt.Command, writeLabelStart)
	targets, isEnd := strings.CutSuffix(targets, writeLabelEnd)
	if !isStart || !isEnd || prompt.RunsOn != "" || !strings.HasPrefix(prompt.Description, writeDescriptionStart) {
		return nil
	}
	requested := &leapmuxv1.RequestedFileChanges{}
	for path := range strings.SplitSeq(targets, ", ") {
		if path != "" {
			requested.Changes = append(requested.Changes, &leapmuxv1.RequestedFileChange{Path: path})
		}
	}
	if len(requested.GetChanges()) != 1 {
		label := &providerkit.OrderedObject{}
		label.Set("command", providerkit.JSONText(prompt.Command))
		requested.OtherArgumentsJson = string(label.Encode())
	}
	return requested
}

// editChanges returns the change of a file that an approval asks about, or nil for none. Hermes asks this only in the
// session of an editor. It sends the text of the file before the edit and after it, or the two passages. A patch has the
// member "paths", and its text stands in place of the text of the file. So all of its members stay as they are.
func editChanges(edit json.RawMessage) *leapmuxv1.RequestedFileChanges {
	if !providerkit.StatesValue(edit) {
		return nil
	}
	stated := providerkit.RawFields(edit)
	path := providerkit.ObjectString(stated, "path")
	if path == "" {
		return &leapmuxv1.RequestedFileChanges{OtherArgumentsJson: string(edit)}
	}
	after, hasAfter := providerkit.RawString(stated["new_text"])
	if !hasAfter || providerkit.StatesValue(stated["paths"]) {
		return providerkit.FileChangesAt(path, nil, edit)
	}
	change := &leapmuxv1.RequestedFileChange{Path: path}
	if before, hasBefore := providerkit.RawString(stated["old_text"]); hasBefore {
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT
		change.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: &leapmuxv1.TextReplacement{Before: before, After: after}}
	} else {
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE
		change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: after}
	}
	requested := &leapmuxv1.RequestedFileChanges{Changes: []*leapmuxv1.RequestedFileChange{change}}
	providerkit.AddToFileChanges(requested, &providerkit.OrderedObject{}, providerkit.OtherMembers(edit, "path", "old_text", "new_text"))
	return requested
}

// redactionMarks are the texts that Hermes puts in place of a secret in the command of an approval
// (`agent/redact.py`). It hides everything that looks like the value of a secret, so a mark can also
// stand for a part that the shell expands.
var redactionMarks = []string{"***", "...", "…", "«", "[REDACTED"}

// ShellCommandOf returns the command of an approval of the command gate for this machine. Hermes uses
// an approval also for other questions, and a part that is not Hermes can write their text. It offers
// no approval for the session when its reviewer denied the command, because only a person can overrule
// the reviewer.
func (hermesProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	prompt, ok := readPrompt(input.Payload)
	if !ok || prompt.Kind != promptKindApproval || prompt.RunsOn != localMachine || prompt.ApprovalKind != "" || providerkit.StatesValue(prompt.Edit) {
		return "", false
	}
	for _, choice := range []string{contracts.HermesApprovalChoiceOnce, contracts.HermesApprovalChoiceSession} {
		if !slices.Contains(prompt.Choices, choice) {
			return "", false
		}
	}
	for _, mark := range redactionMarks {
		if strings.Contains(prompt.Command, mark) {
			return "", false
		}
	}
	return prompt.Command, prompt.Command != ""
}

func readPrompt(payload []byte) (nativePrompt, bool) {
	var prompt nativePrompt
	if json.Unmarshal(payload, &prompt) != nil || prompt.PromptID == "" {
		return nativePrompt{}, false
	}
	return prompt, true
}

// readQuestions reads a clarify request. A question without an id or a text, or
// a repeated id, makes the request unreadable: its answer could not be addressed.
func readQuestions(payload []byte) ([]nativeQuestion, bool) {
	var request nativeQuestionRequest
	if json.Unmarshal(payload, &request) != nil || request.ID == "" || request.Method != requestClarify || len(request.Params.Questions) == 0 {
		return nil, false
	}
	seen := map[string]bool{}
	for _, question := range request.Params.Questions {
		if question.ID == "" || strings.TrimSpace(question.Question) == "" || seen[question.ID] {
			return nil, false
		}
		seen[question.ID] = true
	}
	return request.Params.Questions, true
}

func questionPrompt(natives []nativeQuestion) *leapmuxv1.ControlPrompt {
	questions := make([]*leapmuxv1.ControlQuestion, 0, len(natives))
	for _, native := range natives {
		question := &leapmuxv1.ControlQuestion{
			Id: native.ID, Question: native.Question, MultiSelect: native.MultiSelect,
			// Hermes lets the user skip a question of a set. A form of an MCP server
			// can hold optional fields.
			AllowEmpty: len(natives) > 1,
		}
		for _, choice := range native.Choices {
			value, recommended := strings.CutSuffix(choice, recommendedSuffix)
			option := &leapmuxv1.QuestionOption{Value: &value, Label: value}
			if recommended {
				option.Description = "Recommended"
			}
			question.Options = append(question.Options, option)
		}
		questions = append(questions, question)
	}
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: questions}}}
}

// AnswerControlRequest builds the answer that answerControl sends.
//
// Hermes takes no reason for a refused command, so the reason also follows as
// the user's next message.
func (hermesProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	if providerkit.IsWorkspaceTrustQuestion(input.Request.Payload) {
		return providerkit.AnswerWorkspaceTrust(input)
	}
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Permission:
		decision, option, err := agent.PermissionDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		choice := option.GetOptionId()
		return agent.ControlAnswer{
			Content:  agent.ControlResponseEnvelope(input.RequestID, controlAnswer{Choice: &choice}),
			FollowUp: followUp(decision.GetFeedback()),
		}, nil
	case *leapmuxv1.ControlPrompt_Question:
		return answerQuestions(input)
	case *leapmuxv1.ControlPrompt_Dialog, *leapmuxv1.ControlPrompt_Elicitation:
		return answerValueRequest(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Hermes states no %T prompt", input.Prompt.GetKind())
	}
}

func followUp(feedback string) string {
	if agent.TrimJavaScriptSpace(feedback) == "" {
		return ""
	}
	return feedback
}

// answerQuestions builds the answers of one question or of a set. Hermes takes
// one string for each question: the choice, the typed text, or a JSON array of
// the choices. A question without an answer is null, which skips it, and an
// empty set cancels every question.
func answerQuestions(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	_, single := readPrompt(input.Request.Payload)
	reply := controlAnswer{}
	answers := map[string]*string{}
	for i, question := range questions {
		if decision.GetCancelled() {
			break
		}
		answer, err := nativeAnswer(question, agent.QuestionAnswerAt(decision, i))
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		answers[question.GetId()] = answer
	}
	if single {
		text := ""
		for _, answer := range answers {
			if answer != nil {
				text = *answer
			}
		}
		reply.Answer = &text
	} else {
		reply.Answers = &answers
	}
	return agent.ControlAnswer{
		Content:  agent.ControlResponseEnvelope(input.RequestID, reply),
		FollowUp: followUp(decision.GetFeedback()),
	}, nil
}

func nativeAnswer(question *leapmuxv1.ControlQuestion, answer *leapmuxv1.QuestionAnswer) (*string, error) {
	values := agent.QuestionAnswerValues(question, answer)
	if len(values) == 0 {
		return nil, nil
	}
	text := values[0]
	if question.GetMultiSelect() {
		raw, err := json.Marshal(values)
		if err != nil {
			return nil, err
		}
		text = string(raw)
	}
	return &text, nil
}

// ResolveControlResponse refuses an answer that the stored request does not
// offer, so nothing but an offered choice reaches Hermes.
func (hermesProvider) ResolveControlResponse(ctx agent.ControlResponseContext) agent.ControlResponseResolution {
	if resolution, handled := providerkit.ResolveWorkspaceTrustResponse(ctx); handled {
		return resolution
	}
	resolution := agent.DefaultControlResponseResolution(ctx)
	if len(ctx.RequestPayload) == 0 {
		return resolution
	}
	var answer controlAnswer
	if json.Unmarshal(agent.DecodeControlInnerResponse(ctx.ResponseContent), &answer) != nil {
		resolution.Refuse(agent.RefusalNoDecision)
		return resolution
	}
	if prompt, ok := readPrompt(ctx.RequestPayload); ok {
		switch {
		case prompt.Kind == promptKindApproval && answer.Choice != nil:
			if !slices.Contains(prompt.Choices, *answer.Choice) {
				resolution.Refuse(agent.RefusalUnofferedOption(leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES, *answer.Choice))
			}
		case prompt.Kind == promptKindClarify && answer.Answer != nil:
		case prompt.Kind != promptKindApproval && prompt.Kind != promptKindClarify:
			resolution.Refuse(agent.RefusalUnreadableRequest)
		default:
			resolution.Refuse(agent.RefusalNoDecision)
		}
		return resolution
	}
	if _, ok := readValueRequest(ctx.RequestPayload); ok {
		if answer.Value == nil {
			resolution.Refuse(agent.RefusalNoDecision)
		}
		return resolution
	}
	questions, ok := readQuestions(ctx.RequestPayload)
	if !ok {
		resolution.Refuse(agent.RefusalUnreadableRequest)
		return resolution
	}
	if answer.Answers == nil {
		resolution.Refuse(agent.RefusalNoDecision)
		return resolution
	}
	for questionID := range *answer.Answers {
		if !slices.ContainsFunc(questions, func(question nativeQuestion) bool { return question.ID == questionID }) {
			resolution.Refuse(agent.RefusalAnswersDoNotFit)
			return resolution
		}
	}
	return resolution
}
