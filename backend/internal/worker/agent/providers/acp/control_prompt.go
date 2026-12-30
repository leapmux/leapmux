package acp

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// CancelOptionID is the option that LeapMux adds to a permission whose
// runtime offers no reject option, or no option at all. The protocol still
// accepts a refusal there, as the `cancelled` outcome, and the option is how a
// client chooses it. That outcome cancels the prompt turn, so the option ends
// the turn. The id carries a prefix that no runtime's option id uses.
const CancelOptionID = "leapmux:cancel"

// ReadControlRequestEnvelope decodes the JSON-RPC method and params object of
// a stored control request payload.
func ReadControlRequestEnvelope(payload []byte) (string, map[string]json.RawMessage) {
	fields := providerkit.RawFields(payload)
	method, _ := providerkit.RawString(fields["method"])
	return method, providerkit.RawFields(fields["params"])
}

// permissionParams reads the params of a session/request_permission. Each
// field is decoded on its own, so a malformed option list leaves the tool
// call readable.
func permissionParams(payload []byte) map[string]json.RawMessage {
	_, params := ReadControlRequestEnvelope(payload)
	return params
}

// PermissionToolCall returns the tool call that a permission request states,
// in its compact form, or nil for a request that states none.
func PermissionToolCall(payload []byte) map[string]json.RawMessage {
	toolCall, ok := providerkit.RawObject(permissionParams(payload)["toolCall"])
	if !ok {
		return nil
	}
	return toolCall
}

// permissionToolSpanID is the id of the tool call that a permission request
// is about, or "".
func permissionToolSpanID(payload []byte) string {
	id, _ := providerkit.RawString(PermissionToolCall(payload)["toolCallId"])
	return id
}

// optionKind maps an option kind of the protocol onto the neutral kinds.
// Any other kind is OTHER.
func optionKind(kind string) leapmuxv1.PermissionOptionKind {
	switch kind {
	case contracts.ACPPermissionKindAllowOnce:
		return leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE
	case contracts.ACPPermissionKindAllowAlways:
		return leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS
	case contracts.ACPPermissionKindRejectOnce:
		return leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE
	case contracts.ACPPermissionKindRejectAlways:
		return leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ALWAYS
	default:
		return leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER
	}
}

// PermissionOptions reads the options that a permission request offers, in
// its order. An element that is no object, or that states no `optionId` as
// non-empty text, is no answer that the runtime accepts, so it is dropped. An
// option of an unknown kind keeps its runtime label, or its kind as the label
// when it states none.
func PermissionOptions(payload []byte) []*leapmuxv1.PermissionOption {
	elements, ok := providerkit.RawArray(permissionParams(payload)["options"])
	if !ok {
		return nil
	}
	var options []*leapmuxv1.PermissionOption
	for _, raw := range elements {
		fields, ok := providerkit.RawObject(raw)
		if !ok {
			continue
		}
		// The runtime accepts only the id of an option that it offered, so an
		// option that states no id as text is no answer.
		id, ok := providerkit.RawString(fields["optionId"])
		if !ok || id == "" {
			continue
		}
		kind, _ := providerkit.RawString(fields["kind"])
		name, _ := providerkit.RawString(fields["name"])
		option := &leapmuxv1.PermissionOption{OptionId: id, Kind: optionKind(kind), Name: name}
		if option.Kind == leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_OTHER && name == "" {
			option.Name = kind
		}
		options = append(options, option)
	}
	return options
}

// resolveToolCall merges a permission's compact tool call with the request
// row of the same call: the row's fields, overlaid by every field that the
// compact call states, with the two rawInput objects merged. A row of
// another call leaves the compact call alone.
func resolveToolCall(toolCall map[string]json.RawMessage, request map[string]json.RawMessage) map[string]json.RawMessage {
	id, _ := providerkit.RawString(toolCall["toolCallId"])
	requestID, _ := providerkit.RawString(request["toolCallId"])
	if request == nil || id == "" || requestID != id {
		return toolCall
	}
	resolved := maps.Clone(request)
	for key, value := range toolCall {
		if providerkit.RawPresent(value) {
			resolved[key] = value
		}
	}
	previous, prevOK := providerkit.RawObject(request[contracts.ACPSupplementRequestRawInput])
	current, currOK := providerkit.RawObject(toolCall[contracts.ACPSupplementRequestRawInput])
	if prevOK && currOK {
		merged := maps.Clone(previous)
		maps.Copy(merged, current)
		encoded, err := json.Marshal(merged)
		if err == nil {
			resolved[contracts.ACPSupplementRequestRawInput] = encoded
		}
	}
	return resolved
}

// ReadPermissionPrompt reads one permission request, with its tool call
// merged from the call's own request row, where the arguments live. It
// returns nil for a request that states neither a tool call nor an option.
//
// The options are the runtime's own, and a list with no reject option, an
// empty list included, gains CancelOptionID (WithRefusal).
func ReadPermissionPrompt(input agent.ControlRequestInput) *leapmuxv1.PermissionPrompt {
	compact := PermissionToolCall(input.Payload)
	options := PermissionOptions(input.Payload)
	if compact == nil && len(options) == 0 {
		return nil
	}
	toolCall := compact
	if compact != nil {
		toolCall = permissionToolCall(input, compact)
	}
	kind, _ := providerkit.RawString(toolCall["kind"])
	title, _ := providerkit.RawString(toolCall["title"])
	if title == "" {
		title = kind
	}
	permission := &leapmuxv1.PermissionPrompt{Title: title, Options: WithRefusal(options)}
	if raw := toolCall[contracts.ACPSupplementRequestRawInput]; providerkit.RawPresent(raw) {
		permission.InputJson = string(raw)
	}
	if kind == contracts.ACPToolKindExecute {
		if rawInput, ok := providerkit.RawObject(toolCall[contracts.ACPSupplementRequestRawInput]); ok {
			permission.Command, _ = providerkit.RawString(rawInput["command"])
		}
	}
	if permission.GetInputJson() == "" {
		permission.Call = &leapmuxv1.PermissionCall{Incomplete: true}
	}
	permission.FileChanges = requestedFileChanges(kind, toolCall)
	return permission
}

// requestedFileChanges returns what a tool call asks to change in files, or nil for a call that changes none. The kind
// of the call says what it does. The protocol has a content block for a difference, and the arguments belong to the
// runtime.
//
// A difference block counts for every kind. The locations of a call that reads, or that runs a command, are no changes.
func requestedFileChanges(kind string, toolCall map[string]json.RawMessage) *leapmuxv1.RequestedFileChanges {
	arguments := toolCall[contracts.ACPSupplementRequestRawInput]
	requested := fileChangesOfKind(kind, arguments)
	if blocks := differenceBlocks(toolCall["content"]); len(blocks) > 0 {
		requested = withDifferenceBlocks(requested, blocks, arguments)
	}
	if changesNoFile(kind) {
		return requested
	}
	return providerkit.FileChangesWithFiles(requested, locationsOf(toolCall["locations"]), arguments)
}

// changesNoFile reports whether the calls of a kind only read something, or run a command.
func changesNoFile(kind string) bool {
	switch kind {
	case contracts.ACPToolKindRead, contracts.ACPToolKindSearch, contracts.ACPToolKindFetch, contracts.ACPToolKindThink, contracts.ACPToolKindExecute:
		return true
	default:
		return false
	}
}

// fileChangesOfKind returns the changes that the arguments of a call state, or nil for none.
func fileChangesOfKind(kind string, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	switch {
	case changesNoFile(kind):
		return nil
	case kind == contracts.ACPToolKindEdit || kind == contracts.ACPToolKindWrite:
		return providerkit.FileChangesOfArguments(arguments)
	case kind == toolKindDelete:
		return providerkit.FileDeletionOfArguments(arguments)
	case kind == toolKindMove:
		return providerkit.FileMoveOfArguments(arguments)
	default:
		return providerkit.FileChangesOfUnknownTool(arguments)
	}
}

// locationsOf reads the files that a call is about: `[{path, line}]`.
func locationsOf(locations json.RawMessage) []string {
	elements, _ := providerkit.RawArray(locations)
	files := make([]string, 0, len(elements))
	for _, element := range elements {
		files = append(files, providerkit.StringField(element, "path"))
	}
	return files
}

// The kinds of the protocol that no other reader needs.
const (
	toolKindDelete = "delete"
	toolKindMove   = "move"
)

// differenceBlocks returns the difference blocks of a tool call: `{type: "diff", path, oldText, newText}`.
func differenceBlocks(content json.RawMessage) []json.RawMessage {
	blocks, _ := providerkit.RawArray(content)
	return slices.DeleteFunc(blocks, func(block json.RawMessage) bool {
		return providerkit.StringField(block, contracts.ACPContentBlockType) != "diff"
	})
}

// withDifferenceBlocks returns the changes of a call with its difference blocks. requested has the changes that the
// arguments state, or it is nil. A block that says more than its change stays visible as it is.
func withDifferenceBlocks(requested *leapmuxv1.RequestedFileChanges, blocks []json.RawMessage, arguments json.RawMessage) *leapmuxv1.RequestedFileChanges {
	content := providerkit.JSONText(blocks)
	differences, isComplete := providerkit.ListedChanges(content, differenceOf)
	if slices.ContainsFunc(differences, func(difference *leapmuxv1.RequestedFileChange) bool { return difference.GetPath() == "" }) {
		// The other blocks alone would look complete.
		differences, isComplete = nil, false
	}
	switch {
	case requested.GetPatch() != "":
		// A patch states every file. The blocks can leave out a deletion and the target of a move, as the ones of Devin do.
		isComplete = isComplete && !slices.ContainsFunc(differences, func(difference *leapmuxv1.RequestedFileChange) bool {
			return !providerkit.ShowsFile(requested, difference.GetPath())
		})
	case slices.ContainsFunc(requested.GetChanges(), isDeletionOrMove):
		// No block says that a file goes away or that it moves, so the change of the arguments stays.
		isComplete = false
	case len(differences) > 0 || requested == nil:
		requested = providerkit.FileChangesWithDifferences(requested, differences, arguments)
	}
	if !isComplete {
		providerkit.AddOtherArgument(requested, "content", content)
	}
	return requested
}

func isDeletionOrMove(change *leapmuxv1.RequestedFileChange) bool {
	switch change.GetOperation() {
	case leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_DELETE, leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_MOVE:
		return true
	default:
		return false
	}
}

// differenceOf reads one difference block. The old text is absent for a new file, and nothing proves that each runtime
// leaves it out only then, so such a block counts as a write.
func differenceOf(block *providerkit.OrderedObject) *leapmuxv1.RequestedFileChange {
	// The protocol keeps _meta for the data of a program, and no other program may rely on it. Devin counts the lines there.
	block.Delete(contracts.ACPContentBlockType, "_meta")
	path, _ := block.TakeString("path")
	change := &leapmuxv1.RequestedFileChange{Path: path, Operation: leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_EDIT}
	after, hasAfter := block.TakeString("newText")
	if !hasAfter {
		// An absent text is not an empty one, so the change then states none, and the old text stays in the block.
		return change
	}
	if before, exists := block.TakeString("oldText"); exists {
		change.Text = &leapmuxv1.RequestedFileChange_Replacement{Replacement: &leapmuxv1.TextReplacement{Before: before, After: after}}
	} else {
		change.Operation = leapmuxv1.RequestedFileOperation_REQUESTED_FILE_OPERATION_WRITE
		change.Text = &leapmuxv1.RequestedFileChange_Whole{Whole: after}
	}
	return change
}

// PermissionShellCommand returns the command of a permission to run a shell command, for a provider
// that implements agent.Provider.ShellCommandOf with it. The base answers false for every request,
// because the protocol does not say what else a runtime puts into its arguments.
func PermissionShellCommand(input agent.ControlRequestInput) (string, bool) {
	method, _ := ReadControlRequestEnvelope(input.Payload)
	compact := PermissionToolCall(input.Payload)
	if method != MethodSessionRequestPermission || compact == nil {
		return "", false
	}
	toolCall := permissionToolCall(input, compact)
	if kind, _ := providerkit.RawString(toolCall["kind"]); kind != contracts.ACPToolKindExecute {
		return "", false
	}
	return providerkit.ShellCommandOfCall(toolCall[contracts.ACPSupplementRequestRawInput])
}

// permissionToolCall merges the compact tool call of a permission with the row of that call.
func permissionToolCall(input agent.ControlRequestInput, compact map[string]json.RawMessage) map[string]json.RawMessage {
	if row, ok := input.SpanRequest(permissionToolSpanID(input.Payload)); ok {
		if request, ok := providerkit.RawObject(row.Original); ok {
			return resolveToolCall(compact, request)
		}
	}
	return compact
}

// WithRefusal completes a runtime's option list so that a client can always
// refuse: a list with no reject option, an empty list included, gains
// CancelOptionID.
//
// LeapMux adds no approval. The protocol's reply selects an option that the
// runtime offered, or states the `cancelled` outcome, and nothing else. So the
// only answer to a request that offers no option is CancelOptionID.
// agent.WithRefusal cannot serve this protocol: for an empty list it offers
// LeapMux's own allow and deny, which answer in the neutral envelope, and no
// resolution of the base turns that envelope into the protocol's reply.
func WithRefusal(options []*leapmuxv1.PermissionOption) []*leapmuxv1.PermissionOption {
	if slices.ContainsFunc(options, agent.IsRefusalOption) {
		return options
	}
	return append(slices.Clip(options), &leapmuxv1.PermissionOption{
		OptionId: CancelOptionID,
		Kind:     leapmuxv1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE,
		Name:     "Cancel",
		EndsTurn: true,
	})
}

// ReadElicitation reads an MCP elicitation that the runtime relays as
// elicitation/create.
func ReadElicitation(payload []byte) (*leapmuxv1.ElicitationPrompt, bool) {
	var request struct {
		Method string                     `json:"method"`
		Params map[string]json.RawMessage `json:"params"`
	}
	if json.Unmarshal(payload, &request) != nil || request.Method != contracts.MCPElicitationMethodACP {
		return nil, false
	}
	return ElicitationFromParams(request.Params), true
}

// ElicitationFromParams reads the MCP form fields of an elicitation's
// params, for a runtime that relays one under another method.
func ElicitationFromParams(params map[string]json.RawMessage) *leapmuxv1.ElicitationPrompt {
	text := func(key string) string {
		return providerkit.ObjectString(params, key)
	}
	mode, ok := providerkit.RawString(params["mode"])
	if !ok {
		mode = contracts.MCPElicitationModeForm
	}
	prompt := &leapmuxv1.ElicitationPrompt{
		Mode:        mode,
		Message:     text("message"),
		Server:      text("server"),
		Url:         text("url"),
		Title:       text("title"),
		Description: text("description"),
	}
	if schema := params["requestedSchema"]; providerkit.RawPresent(schema) {
		prompt.SchemaJson = string(schema)
	}
	return prompt
}

// ReadControlRequest reads the base protocol's requests: an MCP elicitation,
// or a permission. A provider with prompts of its own reads those first and
// falls back to this.
func (Provider) ReadControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	return ReadBaseControlRequest(input)
}

// ReadBaseControlRequest is the base reader, for a provider that overrides
// ReadControlRequest and falls back to it.
//
// Any other request reads as unrecognized. A runtime of the protocol reads
// only a JSON-RPC result for its request, and the answer to LeapMux's own
// Allow and Deny is the neutral envelope, which no resolution of the base
// rewrites into one: the runtime would receive bytes that it cannot read and
// go on waiting.
func ReadBaseControlRequest(input agent.ControlRequestInput) *leapmuxv1.ControlPrompt {
	if elicitation, ok := ReadElicitation(input.Payload); ok {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: elicitation}}
	}
	if permission := ReadPermissionPrompt(input); permission != nil {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: permission}}
	}
	return agent.UnrecognizedControlPrompt()
}

// RejectReason adds the user's reason for a refusal to the result of a
// permission answer, in a provider's own field, and returns the result. A
// provider without such a field passes nil, and the reason then follows the
// answer as a message of its own.
type RejectReason func(result map[string]any, reason string) map[string]any

// AnswerControlRequest answers the base protocol's requests.
func (Provider) AnswerControlRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	return AnswerBaseControlRequest(input, nil)
}

// AnswerBaseControlRequest is the base answer, for a provider that overrides
// AnswerControlRequest and falls back to it.
func AnswerBaseControlRequest(input agent.ControlAnswerInput, rejectReason RejectReason) (agent.ControlAnswer, error) {
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Elicitation:
		return agent.AnswerElicitation(input, nil)
	case *leapmuxv1.ControlPrompt_Permission:
		return answerPermission(input, rejectReason)
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("the Agent Client Protocol states no %T prompt", input.Prompt.GetKind())
	}
}

// answerPermission answers a permission prompt in the protocol's own reply:
//
//   - An option of the prompt is selected as it is: the protocol reads
//     nothing else. A provider that offers an option of its own rewrites the
//     selection in its resolution.
//   - CancelOptionID answers with the `cancelled` outcome.
//   - A refusal's feedback rides in the provider's own field through
//     rejectReason, or else follows the answer as a message.
func answerPermission(input agent.ControlAnswerInput, rejectReason RejectReason) (agent.ControlAnswer, error) {
	decision, option, err := agent.PermissionDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	feedback := decision.GetFeedback()
	var result map[string]any
	if option.GetOptionId() == CancelOptionID {
		result = map[string]any{"outcome": map[string]any{"outcome": contracts.ACPPermissionOutcomeCancelled}}
	} else {
		result = map[string]any{"outcome": map[string]any{"outcome": contracts.ACPPermissionOutcomeSelected, "optionId": option.GetOptionId()}}
	}
	answer := agent.ControlAnswer{}
	if feedback != "" {
		if rejectReason != nil {
			result = rejectReason(result, feedback)
		} else {
			answer.FollowUp = feedback
		}
	}
	answer.Content = agent.JSONRPCResult(input.RequestID, result)
	return answer, nil
}

// IsJSONRPCReply reports whether content is a JSON-RPC result or error
// envelope rather than a neutral control decision envelope.
func IsJSONRPCReply(content []byte) bool {
	reply, ok := providerkit.RawObject(content)
	if !ok {
		return false
	}
	_, hasResult := reply["result"]
	_, hasError := reply["error"]
	return hasResult || hasError
}

// PlanPermissionResolver configures neutral plan allow/deny translation onto
// an ACP permission selection reply.
type PlanPermissionResolver struct {
	AllowOption func(ctx agent.ControlResponseContext) string
	DenyOption  string
	// ValidateOption checks whether optionID is valid for the request and
	// refuses result if not, returning false.
	ValidateOption func(ctx agent.ControlResponseContext, optionID string, result *agent.ControlResponseResolution) bool
}

// ResolvePlanPermission translates a neutral plan approval/rejection decision
// into a JSON-RPC selected-option reply for ACP runtimes whose plan gate is a
// session/request_permission prompt.
func ResolvePlanPermission(ctx agent.ControlResponseContext, resolver PlanPermissionResolver) agent.ControlResponseResolution {
	result := agent.DefaultControlResponseResolution(ctx)
	_, behavior, feedback, ok := agent.DecodeControlBehavior(ctx.ResponseContent)
	id, _, found := agent.ExtractJSONRPCID(ctx.RequestPayload)
	switch {
	case !ok:
		result.Refuse(agent.RefusalNoDecision)
		return result
	case !found:
		result.Refuse(agent.RefusalUnreadableRequest)
		return result
	}
	var option string
	switch behavior {
	case contracts.ControlAnswerBehaviorAllow:
		option = resolver.AllowOption(ctx)
		result.PlanModeControl = agent.PlanModeControlExit
	case contracts.ControlAnswerBehaviorDeny:
		option = resolver.DenyOption
		result.FollowUp = agent.FeedbackFollowUp(feedback)
	default:
		result.Refuse(agent.RefusalNoDecision)
		return result
	}
	if resolver.ValidateOption != nil && !resolver.ValidateOption(ctx, option, &result) {
		return result
	}
	content, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: map[string]any{
		"outcome": map[string]string{"outcome": contracts.ACPPermissionOutcomeSelected, "optionId": option},
	}})
	if err != nil {
		result.Refuse(agent.RefusalUnencodableReply)
		return result
	}
	result.Content = content
	return result
}
