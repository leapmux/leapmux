package copilot

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Copilot's control requests as neutral prompts, and its answers.
//
// Copilot states each request as a native session event, and its permission
// request carries no option list of its own. The reader states the decisions
// that the runtime accepts for the request, and each option ID is the approval
// scope that the answer carries. ResolveControlResponse (control_response.go)
// turns the answer into the runtime's own value.

// The IDs of the permission options that LeapMux offers for Copilot. The three
// allow options are the approval scopes that the answer carries, and the
// reject option refuses.
const (
	copilotControlOptionOnce    = contracts.CopilotApprovalScopeOnce
	copilotControlOptionSession = contracts.CopilotApprovalScopeSession
	copilotControlOptionProject = contracts.CopilotApprovalScopeProject
	copilotControlOptionReject  = "reject"
)

// copilotJudgeRequiresApproval is the recommendation of the judge of the Assisted mode that wants the
// answer of a person.
const copilotJudgeRequiresApproval = "requireApproval"

// copilotAutoSwitchRateLimitCode is the error code of an automatic model
// switch that the current model's rate limit caused.
const copilotAutoSwitchRateLimitCode = "user_model_rate_limited"

// ReadControlRequest reads Copilot's control requests:
//
//   - user_input.requested is a question.
//   - elicitation.requested is an MCP form.
//   - LeapMux's workspace-trust question is a permission.
//   - exit_plan_mode.requested is a plan, which carries its own text.
//   - auto_mode_switch.requested, sampling.requested and
//     permission.requested are permissions with LeapMux's options.
//
// Any other payload reads as unrecognized: the runtime raises no other
// request, and SendRawInput reaches no request of the runtime with an answer
// to one.
func (copilotProvider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	eventType, data, _ := copilotControlEvent(input.Payload)
	if eventType == "" {
		if prompt, ok := providerkit.ReadWorkspaceTrustPrompt(input.Payload, leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT); ok {
			return prompt
		}
		return agent.UnrecognizedControlPrompt()
	}
	fields := providerkit.RawFields(data)
	switch eventType {
	case contracts.CopilotEventUserInputRequested:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Question{Question: &leapmuxv1.QuestionPrompt{
			Questions: []*leapmuxv1.ControlQuestion{copilotQuestion(fields)},
		}}}
	case contracts.CopilotEventElicitationRequested:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: copilotElicitationPrompt(fields)}}
	case contracts.CopilotEventExitPlanModeRequested:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{Text: copilotPlanText(fields)}}}
	default:
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: copilotPermissionPrompt(eventType, fields)}}
	}
}

// ShellCommandOf returns the command of a shell permission. A question about a path outside the
// working folder asks for more than the command. A managed policy and the judge of the Assisted mode
// can each require a person.
func (copilotProvider) ShellCommandOf(input agent.ControlRequestInput) (string, bool) {
	eventType, data, _ := copilotControlEvent(input.Payload)
	if eventType != contracts.CopilotEventPermissionRequested {
		return "", false
	}
	fields := providerkit.RawFields(data)
	request, prompt := providerkit.RawFields(fields["permissionRequest"]), providerkit.RawFields(fields["promptRequest"])
	if providerkit.ObjectString(request, "kind") != "shell" || providerkit.ObjectString(prompt, "kind") == copilotPromptKindPath {
		return "", false
	}
	for _, stated := range []map[string]json.RawMessage{request, prompt} {
		judge := providerkit.RawFields(stated["assistedApproval"])
		if providerkit.RawBool(stated["managedApprovalRequired"]) || providerkit.ObjectString(judge, "recommendation") == copilotJudgeRequiresApproval {
			return "", false
		}
	}
	command := providerkit.ObjectString(request, "fullCommandText")
	return command, command != ""
}

// copilotPlanText reads the plan of an exit_plan_mode.requested. Copilot sends
// the whole plan in its approval request, where other providers identify a plan
// that the transcript already holds. A request that states no plan states a
// summary of it.
func copilotPlanText(fields map[string]json.RawMessage) string {
	if text := providerkit.ObjectString(fields, "planContent"); text != "" {
		return text
	}
	return providerkit.ObjectString(fields, "summary")
}

// copilotQuestion reads the one question of a user_input.requested. The
// runtime states its choices as plain strings, so each choice is a label and
// sends itself. `allowFreeform` states whether the runtime takes an answer
// that is none of them:
//
//   - The empty answer is the shortest such answer, so the question permits
//     it exactly where the runtime takes one.
//   - `allowFreeform: false` beside choices takes a choice alone, so the
//     question refuses typed text. With no choice, typed text stays the only
//     way to answer, and the runtime decides.
func copilotQuestion(fields map[string]json.RawMessage) *leapmuxv1.ControlQuestion {
	choices := providerkit.RawStrings(fields["choices"])
	options := make([]*leapmuxv1.QuestionOption, 0, len(choices))
	for _, label := range choices {
		options = append(options, &leapmuxv1.QuestionOption{Label: label})
	}
	question := &leapmuxv1.ControlQuestion{
		Question:   providerkit.ObjectString(fields, "question"),
		Options:    options,
		AllowEmpty: providerkit.RawBool(fields["allowFreeform"]),
	}
	if freeform := providerkit.RawOptionalBool(fields["allowFreeform"]); freeform != nil && !*freeform && len(options) > 0 {
		question.AllowCustomText = freeform
	}
	return question
}

// copilotElicitationPrompt reads the MCP form of an elicitation.requested.
// The mode defaults to a form, and the server is the elicitation's source.
func copilotElicitationPrompt(fields map[string]json.RawMessage) *leapmuxv1.ElicitationPrompt {
	prompt := &leapmuxv1.ElicitationPrompt{
		Mode:    copilotElicitationMode(fields),
		Message: providerkit.ObjectString(fields, "message"),
		Server:  providerkit.ObjectString(fields, "elicitationSource"),
		Url:     providerkit.ObjectString(fields, "url"),
	}
	if schema := fields["requestedSchema"]; providerkit.RawPresent(schema) {
		prompt.SchemaJson = string(schema)
	}
	return prompt
}

// copilotPermissionPrompt reads a request that a permission answers: the
// automatic model switch, an MCP server's sampling request, or a tool's
// permission request.
func copilotPermissionPrompt(eventType string, fields map[string]json.RawMessage) *leapmuxv1.PermissionPrompt {
	switch eventType {
	case contracts.CopilotEventAutoModeSwitchRequested:
		permission := &leapmuxv1.PermissionPrompt{
			Title: "Copilot asks to switch to Auto",
			Options: []*leapmuxv1.PermissionOption{
				{OptionId: copilotControlOptionOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Switch this turn", ScopeLabel: "this turn"},
				{OptionId: copilotControlOptionSession, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS, Name: "Always switch"},
				{OptionId: copilotControlOptionReject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Decline"},
			},
			// Each answer is its own decision, and no permission preset applies.
			IndependentOptions: true,
		}
		if providerkit.ObjectString(fields, "errorCode") == copilotAutoSwitchRateLimitCode {
			permission.Reason = "The current model reached its rate limit."
		}
		return permission
	case contracts.CopilotEventSamplingRequested:
		title := "The MCP server asks the model to answer"
		if server := providerkit.ObjectString(fields, "serverName"); server != "" {
			title = "The MCP server " + server + " asks the model to answer"
		}
		return &leapmuxv1.PermissionPrompt{
			Title:     title,
			InputJson: string(providerkit.RawObjectOrEmpty(fields["request"])),
			Options: []*leapmuxv1.PermissionOption{
				{OptionId: copilotControlOptionOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow"},
				{OptionId: copilotControlOptionReject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Deny"},
			},
		}
	}
	var request map[string]json.RawMessage
	if eventType == contracts.CopilotEventPermissionRequested {
		request, _ = providerkit.RawObject(fields["permissionRequest"])
	}
	kind := providerkit.ObjectString(request, "kind")
	permission := &leapmuxv1.PermissionPrompt{
		Title:  copilotKindTitle(kind),
		Reason: copilotApprovalReason(fields),
	}
	for _, key := range []string{"toolTitle", "toolName"} {
		if title := providerkit.ObjectString(request, key); title != "" {
			permission.Title = title
			break
		}
	}
	if request != nil {
		permission.InputJson = string(fields["permissionRequest"])
	}
	if kind == "shell" {
		permission.Command = providerkit.ObjectString(request, "fullCommandText")
		permission.Call = copilotShellCall(fields["permissionRequest"])
	} else {
		permission.FileChanges = copilotFileChanges(kind, fields["permissionRequest"])
	}
	if kind == copilotRequestKindRead {
		permission.Call = copilotReadCall(fields["permissionRequest"])
	}
	options := []*leapmuxv1.PermissionOption{
		{OptionId: copilotControlOptionOnce, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE, Name: "Allow once"},
	}
	// The two wider scopes need the same approval rule, so a request that can
	// express one can express the other. The project scope outlives the
	// session: the runtime stores it against the working directory's own
	// location key.
	session := &leapmuxv1.PermissionOption{OptionId: copilotControlOptionSession, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS, Name: "Allow for this session"}
	read := readCopilotPermissionRequest(fields)
	switch {
	case read.Paths != nil:
		permission.Title = copilotPathQuestionTitle(read.Paths)
		permission.InputJson = string(fields["promptRequest"])
		// The question about the change itself follows.
		permission.FileChanges = nil
		permission.Call = copilotPathCall(fields["promptRequest"], read.Paths)
		options = append(options, session)
	case copilotSessionApproval(read) != nil:
		options = append(options, session,
			&leapmuxv1.PermissionOption{OptionId: copilotControlOptionProject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS, Name: "Allow for this project"},
		)
	}
	options = append(options, &leapmuxv1.PermissionOption{
		OptionId: copilotControlOptionReject, Kind: leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE, Name: "Reject",
		EndsTurnWithoutFeedback: true,
	})
	permission.Options = options
	return permission
}

// copilotShellFields are the members of a shell request that the prompt shows, or that Copilot reads out of the command.
var copilotShellFields = []string{
	"kind", "toolCallId", "intention", "fullCommandText", "commands", "commandSegments", "possiblePaths", "possibleUrls", "hasWriteFileRedirection", "canOfferSessionApproval",
}

// copilotHarmlessDefaults are the members that Copilot always sends with a command, each with the one value that changes
// nothing. A line that stands below every command teaches the user to skip it. Any other value stays visible. Keep the
// list short, and give a reason for each entry.
var copilotHarmlessDefaults = map[string]string{
	// The shell of every command on macOS and Linux.
	"shellType": `"bash"`,
	// Copilot understood the command.
	"hasParseErrors": "false",
}

// copilotKindTitle returns a runtime-controlled title for known Copilot permission kinds so
// model-written `intention` text cannot spoof the prompt heading.
func copilotKindTitle(kind string) string {
	switch kind {
	case "shell":
		return "Run a command"
	case "write":
		return "Write a file"
	case copilotRequestKindRead:
		return "Read a file"
	case "url":
		return "Open a URL"
	case "memory":
		return "Use memory"
	case "hook":
		return "Run a hook"
	default:
		return kind
	}
}

// copilotApprovalReason surfaces why Copilot required a human decision: an assisted-approval judge
// warning (`recommendation: "requireApproval"`) or a managed policy (`managedApprovalRequired: true`).
// Benign `recommendation: "approve"` metadata stays out of the prompt.
func copilotApprovalReason(fields map[string]json.RawMessage) string {
	var parts []string
	managed := false
	for _, key := range []string{"promptRequest", "permissionRequest"} {
		stated := providerkit.RawFields(fields[key])
		if providerkit.RawBool(stated["managedApprovalRequired"]) {
			managed = true
		}
		judge := providerkit.RawFields(stated["assistedApproval"])
		if providerkit.ObjectString(judge, "recommendation") == copilotJudgeRequiresApproval {
			if reason := strings.TrimSpace(providerkit.ObjectString(judge, "reason")); reason != "" && !slices.Contains(parts, reason) {
				parts = append(parts, reason)
			}
		}
	}
	if managed {
		parts = append(parts, "Managed policy requires your approval.")
	}
	return strings.Join(parts, " ")
}

// copilotShellCall states what a shell request says beside its command, routing the model's
// `intention` to `"description"` so the review dialog labels it as what the agent says.
func copilotShellCall(request json.RawMessage) *leapmuxv1.PermissionCall {
	rest := providerkit.ReadOrderedObject(request)
	intention, _ := rest.TakeString("intention")
	rest.Delete(copilotShellFields...)
	rest.DeletePairs(copilotHarmlessDefaults)
	if intention != "" {
		rest.SetBeside("description", providerkit.JSONText(intention))
	}
	return &leapmuxv1.PermissionCall{InputJson: string(rest.Encode())}
}

// copilotRequestKindRead is the kind of a request to read a file or a folder.
const copilotRequestKindRead = "read"

// copilotReadCall states what a read request says beside its title. It leaves out the members that Copilot always sends
// with a read, each with exactly the value that says nothing more. A line that stands below every read teaches the user
// to skip it. Any other value stays visible. Keep the list short, and give a reason for each entry.
func copilotReadCall(request json.RawMessage) *leapmuxv1.PermissionCall {
	rest := providerkit.ReadOrderedObject(request)
	// The request only reads. The title says this also.
	rest.Delete("kind")
	// The ID of the call.
	rest.TakeString("toolCallId")
	// Model-authored summary; non-string values stay visible.
	rest.TakeString("intention")
	return &leapmuxv1.PermissionCall{InputJson: string(rest.Encode())}
}

// copilotPathCall states the paths of a path question. The command of the operation alone would hide them, and the
// question about the operation itself follows.
func copilotPathCall(prompt json.RawMessage, paths []string) *leapmuxv1.PermissionCall {
	rest := providerkit.ReadOrderedObject(prompt)
	rest.Delete("kind", "toolCallId")
	if len(paths) == 1 {
		rest.Delete("paths")
		rest.Set("path", providerkit.JSONText(paths[0]))
	}
	return &leapmuxv1.PermissionCall{InputJson: string(rest.Encode())}
}

// copilotFileChanges returns what a permission request asks to change in files, or nil for a request that changes none.
// The tools that are not Copilot's own belong to MCP servers and to extensions.
func copilotFileChanges(kind string, request json.RawMessage) *leapmuxv1.RequestedFileChanges {
	switch kind {
	case copilotRequestKindRead, "url", "memory":
		return nil
	case "write":
		return copilotWriteChanges(request)
	case "hook":
		return copilotHookChanges(request)
	default:
		return providerkit.FileChangesOfUnknownTool(request)
	}
}

// copilotWriteChanges returns the changes of a write request. It states each file with its text before and after the
// change. A file without a text before is new, and one without a text after goes away.
//
// An older Copilot, and one that cannot read a file, leaves these texts out. The request then has only the path, the
// difference, and the new text.
func copilotWriteChanges(request json.RawMessage) *leapmuxv1.RequestedFileChanges {
	rest := providerkit.ReadOrderedObject(request)
	// The kind and the ID say nothing about the change, and the options of the prompt follow from the last one.
	rest.Delete("kind", "toolCallId", "canOfferSessionApproval")
	// The title of the prompt.
	rest.TakeString("intention")
	path, _ := providerkit.RawString(rest.Get("fileName"))
	requested := &leapmuxv1.RequestedFileChanges{}
	edits, isComplete := providerkit.ListedChanges(rest.Get("fileEdits"), func(edit *providerkit.OrderedObject) *leapmuxv1.RequestedFileChange {
		return copilotFileEdit(edit, path)
	})
	if isComplete {
		rest.Delete("fileEdits")
	}
	if len(edits) > 0 {
		requested.Changes = edits
		first := &leapmuxv1.RequestedFileChange{Path: path}
		if text, stated := providerkit.RawString(rest.Get("newFileContents")); stated {
			first.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: text}
		}
		if providerkit.AgreesWithDifferences([]*leapmuxv1.RequestedFileChange{first}, edits) {
			// They repeat one of the edits.
			rest.Delete("fileName", "diff", "newFileContents")
		}
	} else if path != "" {
		rest.Delete("fileName")
		change := &leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT}
		requested.Changes = []*leapmuxv1.RequestedFileChange{change}
		text, hasText := providerkit.RawString(rest.Get("newFileContents"))
		if hunks, _ := rest.TakeString("diff"); hunks != "" {
			change.Text = &leapmuxv1.RequestedFileChange_Hunks{Hunks: hunks}
			if hasText && copilotDiffShows(hunks, text) {
				rest.Delete("newFileContents")
			}
		} else if hasText {
			change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE
			change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: text}
			rest.Delete("newFileContents")
		}
	}
	rest.DeleteEmpty()
	requested.OtherArgumentsJson = rest.Text()
	return requested
}

// copilotFileEdit reads one file of a write request: `{before: {path, content}, after: {path, content}}`. file is the
// path of the request.
func copilotFileEdit(edit *providerkit.OrderedObject, file string) *leapmuxv1.RequestedFileChange {
	before, exists := edit.TakeObject("before")
	after, stays := edit.TakeObject("after")
	from, _ := before.TakeString("path")
	to, _ := after.TakeString("path")
	change := &leapmuxv1.RequestedFileChange{Path: cmp.Or(to, from, file)}
	// An absent text is not an empty one, so the change then states none, and the other text stays in the edit.
	oldText, hasOldText := providerkit.RawString(before.Get("content"))
	newText, hasNewText := providerkit.RawString(after.Get("content"))
	if hasOldText == exists && hasNewText == stays {
		before.Delete("content")
		after.Delete("content")
	}
	switch {
	case exists && stays:
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT
		if from != to {
			change.Operation, change.PreviousPath = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_MOVE, from
		}
		if hasOldText && hasNewText {
			change.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: &leapmuxv1.TextReplacement{Before: oldText, After: newText, WholeFile: true}}
		}
	case stays:
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_ADD
		if hasNewText {
			change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: newText}
		}
	case exists:
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE
		if hasOldText {
			change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: oldText}
		}
	}
	edit.KeepRest("before", before)
	edit.KeepRest("after", after)
	return change
}

// copilotDiffShows reports whether the lines that stand in a file after a difference are the whole text. The empty lines
// at the end do not count, because Copilot adds one to the difference.
func copilotDiffShows(hunks, text string) bool {
	var lines []string
	isHunk := false
	for line := range strings.SplitSeq(hunks, "\n") {
		if strings.HasPrefix(line, "@@") {
			isHunk = true
		} else if isHunk && (strings.HasPrefix(line, "+") || strings.HasPrefix(line, " ")) {
			lines = append(lines, line[1:])
		}
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n") == strings.TrimRight(text, "\n")
}

// copilotFileTools are Copilot's own tools that work with files. A hook can ask about each one of them.
var copilotFileTools = providerkit.FileTools{
	// Copilot also calls its search "rg".
	Reads:   []string{contracts.CopilotToolView, contracts.CopilotToolGlob, contracts.CopilotToolGrep, "rg"},
	Changes: []string{contracts.CopilotToolCreate, contracts.CopilotToolEdit, contracts.CopilotToolStrReplace, contracts.CopilotToolStrReplaceEditor, contracts.CopilotToolApplyPatch},
}

// copilotShellTools are the tools that run a command. A path in a command is no path of a change.
var copilotShellTools = []string{contracts.CopilotToolBash, contracts.CopilotToolLocalShell, "powershell"}

// copilotEditorCommandView is the command of the tool str_replace_editor that only reads.
const copilotEditorCommandView = "view"

// copilotHookChanges returns the changes of a call that a hook of the user asks about, or nil for a call that changes no
// file: `{toolName, toolArgs, hookMessage}`. The title of the prompt states the tool.
func copilotHookChanges(request json.RawMessage) *leapmuxv1.RequestedFileChanges {
	rest := providerkit.ReadOrderedObject(request)
	tool, _ := rest.TakeString("toolName")
	arguments := rest.Get("toolArgs")
	rest.Delete("kind", "toolCallId", "toolArgs")
	var requested *leapmuxv1.RequestedFileChanges
	switch {
	case slices.Contains(copilotShellTools, tool):
	case tool == contracts.CopilotToolStrReplaceEditor && providerkit.StringField(arguments, "command") == copilotEditorCommandView:
	case tool == contracts.CopilotToolDelete:
		requested = providerkit.FileDeletionOfArguments(arguments)
	case tool == contracts.CopilotToolMove:
		requested = providerkit.FileMoveOfArguments(arguments)
	default:
		requested = copilotFileTools.ChangesOf(tool, arguments)
	}
	if requested == nil {
		return nil
	}
	// The hook can say why it asks. An argument of the call must not look like its words.
	rest.DeleteEmpty()
	rest.AddArguments(json.RawMessage(requested.GetOtherArgumentsJson()))
	requested.OtherArgumentsJson = rest.Text()
	return requested
}

// copilotPathQuestionTitle states which access a path question asks for. The question about the
// operation follows it, so the title must not look like that one.
func copilotPathQuestionTitle(paths []string) string {
	switch len(paths) {
	case 0:
		return "Allow access outside the working folder"
	case 1:
		return "Allow access to " + paths[0]
	default:
		return "Allow access to these paths: " + strings.Join(paths, ", ")
	}
}

// AnswerControlRequest builds Copilot's answer in the neutral envelope, which
// ResolveControlResponse turns into the runtime's own value.
func (copilotProvider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Question:
		return copilotQuestionAnswer(input)
	case *leapmuxv1.ControlPrompt_Elicitation:
		return agent.AnswerElicitation(input, nil)
	case *leapmuxv1.ControlPrompt_Plan:
		return agent.AnswerNeutralPlan(input)
	case *leapmuxv1.ControlPrompt_Permission:
		if providerkit.IsWorkspaceTrustQuestion(input.Request.Payload) {
			return providerkit.AnswerWorkspaceTrust(input)
		}
		return copilotPermissionAnswer(input)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Copilot states no %T prompt", input.Prompt.GetKind())
	}
}

// copilotPermissionAnswer answers a permission. An approval carries its
// option ID as the approval scope. A refusal denies with the user's feedback,
// which the runtime receives beside its reject decision, or with the
// placeholder message when the user typed none (agent.DenyResponse).
func copilotPermissionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if !agent.IsAllowOption(option) {
		return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, decision.GetFeedback())}, nil
	}
	return agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, map[string]any{
		"behavior": contracts.ControlAnswerBehaviorAllow,
		"scope":    option.GetOptionId(),
	})}, nil
}

// copilotQuestionAnswer answers the one question of a user_input.requested.
// The runtime takes one answer string, and `wasFreeform` tells it whether
// the user typed any of it. The string is the answer values
// (agent.QuestionAnswerValues) joined with ", ": the selected choice, or
// else the trimmed typed text, which may be the explicit empty answer. A
// multiple-choice answer would list its typed text after its choices and
// count as typed, but no Copilot question is multiple-choice. A cancelled
// decision denies with its feedback, which the runtime receives as the
// answer that the user typed in place of one.
func copilotQuestionAnswer(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	decision, questions, err := agent.QuestionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if decision.GetCancelled() {
		return agent.ControlAnswer{Content: agent.DenyResponse(input.RequestID, decision.GetFeedback())}, nil
	}
	if len(questions) == 0 {
		return agent.ControlAnswer{}, agent.InvalidControlDecision("the request carries no question to answer")
	}
	answer := agent.QuestionAnswerAt(decision, 0)
	values := agent.QuestionAnswerValues(questions[0], answer)
	return agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, map[string]any{
		"behavior":    contracts.ControlAnswerBehaviorAllow,
		"answer":      strings.Join(values, ", "),
		"wasFreeform": len(values) > len(answer.GetSelected()) || len(values) == 0,
	})}, nil
}
