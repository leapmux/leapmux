package antigravity

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// The options of an Antigravity permission. The language server's answer
// states `allow` for this one step, so the prompt offers a once pair.
const (
	antigravityOptionAllow  = "allow"
	antigravityOptionReject = "reject"
)

// antigravityPermissionScopeOnce is the language server's scope of an answer
// that decides this one step.
const antigravityPermissionScopeOnce = "PERMISSION_SCOPE_ONCE"

// antigravityRequestIDPrefix starts the id of a request that the language
// server raised: `antigravity:<cascade>:<trajectory>:<step>`
// (antigravityAddress.requestID).
const antigravityRequestIDPrefix = "antigravity"

// The titles of a permission that states no description of its own, by its
// resource's action. Any other action reads as antigravityPermissionTitle.
var antigravityPermissionTitles = map[string]string{
	contracts.AntigravityPermissionActionCommand:   "Run command",
	contracts.AntigravityPermissionActionReadFile:  "Read file",
	contracts.AntigravityPermissionActionWriteFile: "Write file",
	contracts.AntigravityPermissionActionMcp:       "MCP tool",
}

// The titles of a permission whose action has no title of its own, and of
// an interaction that is neither a question nor a permission.
const (
	antigravityPermissionTitle  = "Permission"
	antigravityInteractionTitle = "Antigravity interaction"
)

// antigravityPermissionOptions are the answers of every Antigravity
// permission: allow once and reject.
func antigravityPermissionOptions() []*leapmuxv1.PermissionOption {
	return []*leapmuxv1.PermissionOption{
		{OptionId: antigravityOptionAllow, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow once"},
		{OptionId: antigravityOptionReject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Reject"},
	}
}

// ReadControlRequest reads the control requests that the Worker publishes
// for Antigravity CLI:
//
//   - An interaction that asks questions is a question.
//   - The plan review that the Worker raises itself is a plan, with the plan.
//   - An interaction that asks a permission is a permission for its
//     resource. A command states its command line.
//   - Any other interaction is a permission to answer the interaction as a
//     whole.
//
// Each permission offers the language server's allow and reject. Any other
// payload reads as unrecognized: the Worker publishes no interaction without
// the interaction that its step requests, so LeapMux cannot know what such a
// step asks, and an answer would guess.
func (antigravityProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	fields, ok := providerkit.RawObject(input.Payload)
	if !ok {
		return agent.UnrecognizedControlPrompt()
	}
	raw := fields["requestedInteraction"]
	interaction, interacts := providerkit.RawObject(raw)
	if ask, ok := providerkit.RawObject(interaction["askQuestion"]); ok {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{Questions: antigravityQuestions(ask)}}}
	}
	if request, ok := providerkit.RawObject(fields["request"]); ok && providerkit.ObjectString(request, "tool_name") == contracts.AntigravityControlToolPlanReview {
		review, _ := providerkit.RawObject(request["input"])
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{
			Text: providerkit.ObjectString(review, contracts.AntigravityControlPayloadPlanContent),
		}}}
	}
	if !interacts {
		return agent.UnrecognizedControlPrompt()
	}
	if _, ok := providerkit.RawObject(interaction["permission"]); ok {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: antigravityPermissionPrompt(interaction["permission"], fields["toolCall"])}}
	}
	// raw is a JSON object, so the arguments are valid JSON as they stand.
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{
		Title:     antigravityInteractionTitle,
		InputJson: `{"interaction":` + string(raw) + `}`,
		Options:   antigravityPermissionOptions(),
	}}}
}

// ShellCommandOf returns the target of a permission to run a command. The one approval of such a
// permission has the scope of this step (antigravityPermissionScopeOnce).
func (antigravityProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	_, interaction, ok := antigravityInteraction(input.Payload)
	if !ok || providerkit.RawPresent(interaction["askQuestion"]) {
		return "", false
	}
	permission := providerkit.RawFields(interaction["permission"])
	if providerkit.StatesValue(permission["onceCoversTask"]) {
		return "", false
	}
	resource := providerkit.RawFields(permission["resource"])
	if providerkit.ObjectString(resource, "action") != contracts.AntigravityPermissionActionCommand {
		return "", false
	}
	command := providerkit.ObjectString(resource, "target")
	return command, command != ""
}

// antigravityInteraction reads the `requestedInteraction` object of a stored
// payload, as its JSON text and as its fields. It reports false when the
// payload states none.
func antigravityInteraction(payload []byte) (json.RawMessage, map[string]json.RawMessage, bool) {
	fields, _ := providerkit.RawObject(payload)
	raw := fields["requestedInteraction"]
	interaction, ok := providerkit.RawObject(raw)
	if !ok {
		return nil, nil, false
	}
	return raw, interaction, true
}

// antigravityPermissionPrompt reads a permission interaction: its own
// description as the title, else the title of its resource's action, and the
// action and the target as the arguments. toolCall is the call that needs the
// permission.
func antigravityPermissionPrompt(raw, toolCall json.RawMessage) *leapmuxv1.PermissionPrompt {
	permission := providerkit.RawFields(raw)
	resource := providerkit.RawFields(permission["resource"])
	action := providerkit.ObjectString(resource, "action")
	target := providerkit.ObjectString(resource, "target")
	title := providerkit.ObjectString(permission, "actionDescription")
	if title == "" {
		title = antigravityPermissionTitles[action]
	}
	if title == "" {
		title = antigravityPermissionTitle
	}
	prompt := &leapmuxv1.PermissionPrompt{Title: title, Options: antigravityPermissionOptions()}
	if arguments, err := json.Marshal(map[string]string{"action": action, "target": target}); err == nil {
		prompt.InputJson = string(arguments)
	}
	if action == contracts.AntigravityPermissionActionCommand {
		prompt.Command = target
	}
	call := providerkit.RawFields(toolCall)
	tool := providerkit.ObjectString(call, "name")
	arguments := json.RawMessage(providerkit.ObjectString(call, "argumentsJson"))
	other := antigravityOtherMembers(raw)
	prompt.FileChanges = antigravityFileChanges(action, target, tool, arguments)
	unseen := antigravitySubject(action, target)
	if action == contracts.AntigravityPermissionActionWriteFile {
		// The change itself shows the action and the target.
		unseen = &providerkit.OrderedObject{}
	}
	providerkit.AddToFileChanges(prompt.FileChanges, unseen, other)
	prompt.Call = antigravityCall(action, target, tool, arguments, other)
	return prompt
}

// antigravityKnownMembers are the members of a permission that its prompt does not repeat.
var antigravityKnownMembers = []string{
	// The title of the prompt.
	"actionDescription",
	// How far a wider answer would reach. LeapMux allows this one step only (antigravityPermissionScopeOnce).
	"persistSuggestionType", "suggestedPersistPattern", "persistMatchesConversation", "approvalScopeFilter", "reviewBypassDuration", "reviewBypassLabel",
}

// antigravityUsualTriggers are the types of the trigger source of a usual request: a default of Antigravity asks. Any
// other one says something about the call, such as that it reaches another project.
var antigravityUsualTriggers = []string{"TYPE_DEFAULT_GRANT", "TYPE_DEFAULT_FALLBACK"}

// The members of a permission that a reader takes apart.
const (
	antigravityMemberResource      = "resource"
	antigravityMemberTriggerSource = "triggerSource"
)

// antigravityOtherMembers returns what a permission says beside its action, its target, and its description, as one
// member "permission". An example is that the answer covers the whole task.
func antigravityOtherMembers(permission json.RawMessage) *providerkit.OrderedObject {
	members := providerkit.OtherMembers(permission, antigravityKnownMembers...)
	if trigger := providerkit.RawFields(members.Get(antigravityMemberTriggerSource)); slices.Contains(antigravityUsualTriggers, providerkit.ObjectString(trigger, "type")) {
		members.Delete(antigravityMemberTriggerSource)
	}
	if _, isObject := providerkit.RawObject(members.Get(antigravityMemberResource)); isObject {
		rest := providerkit.OtherMembers(members.Get(antigravityMemberResource), "action", "target")
		members.Delete(antigravityMemberResource)
		if len(rest.Keys()) > 0 {
			members.Set(antigravityMemberResource, rest.Encode())
		}
	}
	other := &providerkit.OrderedObject{}
	if len(members.Keys()) > 0 {
		other.Set("permission", members.Encode())
	}
	return other
}

// antigravityArgumentDescription is the argument in which the other programs state what a command does, in the words of
// the model. A client shows it as the words of the agent.
const antigravityArgumentDescription = "description"

// antigravityWords are the arguments in which the model says in its own words what it does. Antigravity asks for them in
// each call of its tools, and they change nothing. Keep the list short, and give a reason for each entry.
var antigravityWords = []string{
	// What the tool does, such as "Reading".
	"toolAction",
	// What the tool works on, such as "Entry point".
	"toolSummary",
}

// antigravityReadTools are Antigravity's own tools that read files or look for them. A tool of a server can need the same
// permission, and its arguments can have any meaning.
var antigravityReadTools = []string{contracts.AntigravityToolReadFile, contracts.AntigravityToolViewFile, "list_dir", "grep_search", "find_by_name"}

// antigravityUsualNumbers are the arguments of a command that Antigravity always sends, and that change nothing of what
// runs, whatever number they have. The user approves the arguments, and a line that stands below every command teaches to
// skip it. So a view without the chat leaves out exactly these numbers, and it shows any other value. Keep the list
// short, and give a reason for each entry.
var antigravityUsualNumbers = []string{
	// How many milliseconds the agent waits before the command continues in the background.
	"WaitMsBeforeAsync",
}

// tidyAntigravityArguments leaves out of the arguments of a call what Antigravity adds to every call of its own tools:
//
//   - The words of the model. A read has none, because the action and the path of its permission say the same. A command
//     gets them as its description, one text on each line.
//   - The numbers that change nothing of what a command runs.
//
// A value of another type stays, and so does each argument of another tool.
func tidyAntigravityArguments(stated *providerkit.OrderedObject, action, target, tool string) {
	if action == contracts.AntigravityPermissionActionReadFile && slices.Contains(antigravityReadTools, tool) {
		for _, name := range antigravityWords {
			stated.TakeString(name)
		}
	}
	if tool != contracts.AntigravityToolRunCommand {
		return
	}
	for _, name := range antigravityUsualNumbers {
		if _, isNumber := providerkit.RawFloat64(stated.Get(name)); isNumber {
			stated.Delete(name)
		}
	}
	if action != contracts.AntigravityPermissionActionCommand {
		return
	}
	if _, isText := providerkit.RawString(stated.Get(antigravityArgumentDescription)); !isText && stated.Get(antigravityArgumentDescription) != nil {
		// A description that is no text says something else, and the words of the model must not replace it.
		return
	}
	var words []string
	for _, name := range append(slices.Clone(antigravityWords), antigravityArgumentDescription) {
		text, _ := stated.TakeString(name)
		if text = strings.TrimSpace(text); text != "" && text != target && !slices.Contains(words, text) {
			words = append(words, text)
		}
	}
	if len(words) > 0 {
		stated.Set(antigravityArgumentDescription, providerkit.JSONText(strings.Join(words, "\n")))
	}
}

// antigravitySubject returns what a permission is about. The model writes the arguments of the call, so they never
// replace it (providerkit.PermissionInput). It is empty for a command, which the prompt states itself.
func antigravitySubject(action, target string) *providerkit.OrderedObject {
	subject := &providerkit.OrderedObject{}
	switch action {
	case contracts.AntigravityPermissionActionCommand:
	case contracts.AntigravityPermissionActionReadFile:
		subject.Set("path", providerkit.JSONText(target))
	default:
		subject.Set("action", providerkit.JSONText(action))
		subject.Set("target", providerkit.JSONText(target))
	}
	return subject
}

// antigravityCall states the arguments of the call that needs a permission, and other, which is what else the
// permission says. The permission itself states only what the call does and to which target. The target of a command is
// the command itself. tool is the tool of the call.
func antigravityCall(action, target, tool string, arguments json.RawMessage, other *providerkit.OrderedObject) *leapmuxv1.PermissionCall {
	isCommand, isRead := action == contracts.AntigravityPermissionActionCommand, action == contracts.AntigravityPermissionActionReadFile
	_, isObject := providerkit.RawObject(arguments)
	if len(arguments) == 0 && isCommand && len(other.Keys()) == 0 {
		return nil
	}
	shown := providerkit.ReadOrderedObject(arguments)
	tidyAntigravityArguments(shown, action, target, tool)
	for _, name := range shown.Keys() {
		if text, isText := providerkit.RawString(shown.Get(name)); isText && text == target && (isCommand || isRead) {
			shown.Delete(name)
		}
	}
	return &leapmuxv1.PermissionCall{
		InputJson: string(providerkit.PermissionInput(antigravitySubject(action, target), shown.Encode(), other)),
		// The permission of a command or of a read says everything that counts itself, so it can stand without arguments.
		Incomplete: !isObject && (len(arguments) > 0 || !isCommand && !isRead),
	}
}

// The actions of a permission that are about no path. The target of the first two is a site, such as "github.com", and
// the one of the last is a script or a command.
const (
	antigravityActionReadURL     = "read_url"
	antigravityActionExecuteURL  = "execute_url"
	antigravityActionUnsandboxed = "unsandboxed"
)

// antigravityArgumentNames gives the arguments of the file tools the names that the shared reader knows.
var antigravityArgumentNames = map[string]string{"Path": "path", "Target": "old_string", "Replacement": "new_string", "Content": "content"}

// antigravityFileChanges returns what a permission allows to change in files, or nil for a permission that changes none.
// The permission itself states only the path. The call has the texts.
func antigravityFileChanges(action, target, tool string, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	switch action {
	case contracts.AntigravityPermissionActionCommand, contracts.AntigravityPermissionActionReadFile:
		return nil
	case contracts.AntigravityPermissionActionWriteFile:
		var requested *leapmuxv1.RequestedFileChanges
		// Another tool can need the same permission, such as one that saves its result.
		if tool == contracts.AntigravityToolWriteFile || tool == contracts.AntigravityToolEditFile {
			stated := providerkit.ReadOrderedObject(arguments)
			var known providerkit.OrderedObject
			for _, name := range stated.Keys() {
				known.Set(cmp.Or(antigravityArgumentNames[name], name), stated.Get(name))
			}
			// Two arguments for one name are nothing that this reader knows.
			if len(known.Keys()) == len(stated.Keys()) {
				requested = providerkit.FileChangesOfArguments(known.Encode())
			}
		}
		return providerkit.FileChangesAt(target, requested, arguments)
	case contracts.AntigravityPermissionActionMcp, antigravityActionReadURL, antigravityActionExecuteURL, antigravityActionUnsandboxed:
		// The target is the name of a tool, a site, or a script, and it can look like a path.
		if tool == contracts.AntigravityToolRunCommand {
			// A path in a command, such as its folder, is no path of a change.
			return nil
		}
		return providerkit.FileChangesOfUnknownTool(arguments)
	default:
		if providerkit.IsPossiblePath(target) {
			return providerkit.FileChangesAt(target, nil, arguments)
		}
		return providerkit.FileChangesOfUnknownTool(arguments)
	}
}

type antigravityQuestionRecord struct {
	wire   map[string]json.RawMessage
	prompt *leapmuxv1.ControlQuestion
}

// antigravityQuestionRecords preserves every native position. Records with no
// displayable question receive a skipped response and stay out of the prompt.
func antigravityQuestionRecords(ask map[string]json.RawMessage) []antigravityQuestionRecord {
	elements, _ := providerkit.RawArray(ask["questions"])
	records := make([]antigravityQuestionRecord, 0, len(elements))
	for _, element := range elements {
		wire := providerkit.RawFields(element)
		record := antigravityQuestionRecord{wire: wire}
		if question := providerkit.ObjectString(wire, "question"); agent.TrimJavaScriptSpace(question) != "" {
			record.prompt = &leapmuxv1.ControlQuestion{
				Id:          providerkit.ObjectString(wire, "id"),
				Question:    question,
				MultiSelect: providerkit.RawBool(wire["isMultiSelect"]),
			}
			options, _ := providerkit.RawArray(wire["options"])
			for _, raw := range options {
				option := providerkit.RawFields(raw)
				label := providerkit.ObjectString(option, "text")
				if agent.TrimJavaScriptSpace(label) == "" {
					continue
				}
				choice := &leapmuxv1.QuestionOption{Label: label}
				if id, ok := providerkit.RawString(option["id"]); ok {
					choice.Value = &id
				}
				record.prompt.Options = append(record.prompt.Options, choice)
			}
		}
		records = append(records, record)
	}
	return records
}

func antigravityQuestions(ask map[string]json.RawMessage) []*leapmuxv1.ControlQuestion {
	var questions []*leapmuxv1.ControlQuestion
	for _, record := range antigravityQuestionRecords(ask) {
		if record.prompt != nil {
			questions = append(questions, record.prompt)
		}
	}
	return questions
}

// antigravityAddress is the step of a cascade that one interaction belongs
// to, which the language server's answer states.
type antigravityAddress struct {
	cascadeID    string
	trajectoryID string
	stepIndex    int
}

// antigravityAddressOf reads the address out of the id of a request that the
// language server raised. It reads only an id that a valid address writes
// (antigravityAddress.requestID). Any other id fails, because an answer
// echoes the address, and ControlResponseRequestID reads from the answer an
// id that would not find the request.
func antigravityAddressOf(requestID string) (antigravityAddress, error) {
	parts := strings.Split(requestID, ":")
	if len(parts) == 4 && parts[0] == antigravityRequestIDPrefix {
		if step, err := strconv.Atoi(parts[3]); err == nil {
			address := antigravityAddress{cascadeID: parts[1], trajectoryID: parts[2], stepIndex: step}
			if address.valid() && address.requestID() == requestID {
				return address, nil
			}
		}
	}
	return antigravityAddress{}, fmt.Errorf("the Antigravity request ID %q is malformed", requestID)
}

// valid reports whether the address states each field that an answer needs:
// a cascade, a trajectory, and a step index that is not negative. A colon in
// the cascade or the trajectory is invalid too, because the request ID joins
// the fields with colons, and antigravityAddressOf could not read such an ID
// back: every answer to the request would fail.
func (a antigravityAddress) valid() bool {
	return a.cascadeID != "" && a.trajectoryID != "" && a.stepIndex >= 0 &&
		!strings.Contains(a.cascadeID, ":") && !strings.Contains(a.trajectoryID, ":")
}

// requestID is the id of the request that the language server raised at the
// address: `antigravity:<cascade>:<trajectory>:<step>`.
func (a antigravityAddress) requestID() string {
	return fmt.Sprintf("%s:%s:%s:%d", antigravityRequestIDPrefix, a.cascadeID, a.trajectoryID, a.stepIndex)
}

// answer is the language server's answer to the step: the interaction field
// key holding value. ControlResponseRequestID reads the address back out of
// it.
func (a antigravityAddress) answer(key string, value any) ([]byte, error) {
	encoded, err := json.Marshal(map[string]any{
		"cascadeId": a.cascadeID,
		"interaction": map[string]any{
			"trajectoryId": a.trajectoryID,
			"stepIndex":    a.stepIndex,
			key:            value,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode the Antigravity answer: %w", err)
	}
	return encoded, nil
}

// antigravityPermissionAnswer is the language server's answer to a
// permission: allow or refuse this one step, with the user's instruction for
// a refusal.
func antigravityPermissionAnswer(requestID string, allow bool, instruction string) ([]byte, error) {
	address, err := antigravityAddressOf(requestID)
	if err != nil {
		return nil, err
	}
	permission := map[string]any{"allow": allow, "scope": antigravityPermissionScopeOnce}
	if instruction != "" {
		permission["userDenyInstruction"] = instruction
	}
	return address.answer("permission", permission)
}

// AnswerControlRequest builds Antigravity's answer:
//
//   - A permission answers the language server natively: allow or refuse
//     this step, and a refusal's feedback as the instruction that the agent
//     reads. The language server reads no other answer, and
//     ResolveControlResponse refuses the shared envelope.
//   - A question answers natively with each question's selected option ids
//     and typed text. A cancel dismisses the questions; the language server
//     reads no reason for it.
//   - The plan review takes the shared plan answer, which the Worker reads
//     itself.
func (antigravityProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		return antigravityQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Plan:
		return agent.AnswerNeutralPlan(input)
	case *leapmuxv1.ControlPrompt_Permission:
		return antigravityPermissionDecisionAnswer(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Antigravity CLI states no %T prompt", input.Prompt.GetKind())
	}
}

// antigravityPermissionDecisionAnswer answers a permission prompt with the
// language server's own permission answer.
func antigravityPermissionDecisionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	content, err := antigravityPermissionAnswer(input.RequestID, !agent.IsRefusalOption(option), decision.GetFeedback())
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	return agent.ControlAnswer{Content: content}, nil
}

// antigravityQuestionAnswer returns a response for each native question slot.
// QuestionDecisionOf validates the answers in prompt order. Skipped native
// slots leave the prompt index unchanged.
func antigravityQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	address, err := antigravityAddressOf(input.RequestID)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		content, err := address.answer("askQuestion", map[string]any{"cancelled": true})
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		return agent.ControlAnswer{Content: content}, nil
	}
	_, interaction, _ := antigravityInteraction(input.Request.Payload)
	ask, _ := providerkit.RawObject(interaction["askQuestion"])
	records := antigravityQuestionRecords(ask)
	responses := make([]map[string]any, 0, len(records))
	questionIndex := 0
	for _, record := range records {
		response := make(map[string]any, len(record.wire)+2)
		for key, value := range record.wire {
			response[key] = value
		}
		responses = append(responses, response)
		if record.prompt == nil {
			response["skipped"] = true
			continue
		}
		if questionIndex >= len(questions) {
			return agent.ControlAnswer{}, agent.InvalidControlDecision("the Antigravity question prompt differs from the native request")
		}
		answer := agent.QuestionAnswerAt(decision, questionIndex)
		values := agent.QuestionAnswerValues(questions[questionIndex], answer)
		questionIndex++
		// QuestionAnswerValues lists selected option values before typed text.
		selected, typed := values[:len(answer.GetSelected())], values[len(answer.GetSelected()):]
		if len(selected) > 0 {
			response["selectedOptionIds"] = selected
		}
		if len(typed) > 0 {
			response["writeInResponse"] = typed[0]
		}
	}
	if questionIndex != len(questions) {
		return agent.ControlAnswer{}, agent.InvalidControlDecision("the Antigravity question prompt differs from the native request")
	}
	content, err := address.answer("askQuestion", map[string]any{"responses": responses})
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	return agent.ControlAnswer{Content: content}, nil
}
