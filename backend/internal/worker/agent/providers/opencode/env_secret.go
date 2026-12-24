package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// OpenCode asks the user for a secret, such as an API key, through its
// experimental `request_secret` tool, which its `env_secrets` flag turns on.
// LeapMux turns the flag on for each OpenCode server that it starts
// (withOpenCodeEnvSecrets).
//
// The tool asks through a `form.created` event of the kind `env-secret`. The
// form holds no field for the value: it asks whether the user added the secret
// to OpenCode's store, and in which scope. A client stores the value through the
// write-only `PUT /api/experimental/secret`, and then answers the form with the
// status `saved`. The tool then reads the store again, and tells the model that
// the secret is set, without its value.
//
// LeapMux shows the request as a form of two fields: the value, which the form
// marks as a secret, and the scope. The Worker sends the value to OpenCode from
// memory, and stores agent.SecretPlaceholder in its place, as for every answer
// that holds a secret. The Worker then answers the form with `saved`
// (sendEnvSecret). A store that fails cancels the form with the reason, so the
// tool fails and the model reads why.
//
// With the flag on, OpenCode also changes three things once a secret is stored:
//
//   - It sets each stored secret in the environment of each shell command.
//   - It replaces a value of six characters or more in tool output, and its
//     common encodings, with `[REDACTED:<name>]`. While a command runs, it holds
//     back the end of the output that could start a secret (readNativeShellOutput).
//   - It tells the model the name and the scope of each secret, never the value.

const (
	// openCodeFlagsEnv lists OpenCode's flags by key, separated by commas. A
	// leading `-` turns a flag off. It wins over the flags of the configuration.
	openCodeFlagsEnv = "OPENCODE_FLAGS"
	// openCodeEnvSecretsFlag turns on the secret store, its tool, its shell
	// environment, and its scrubbing of tool output.
	openCodeEnvSecretsFlag = "env_secrets"
	// openCodeEnvSecretKind is the kind of the form of a secret request, in its
	// metadata. The answer of such a form is of the same kind
	// (readOpenCodeControlAnswer).
	openCodeEnvSecretKind = "env-secret"
	// openCodeEnvSecretAnswerField holds the secret in a stored control answer.
	openCodeEnvSecretAnswerField = "secret"
	// openCodeEnvSecretValueField and openCodeEnvSecretScopeField are the fields
	// of the form that LeapMux shows for a secret request. The native form
	// states the scope in a field of the same key.
	openCodeEnvSecretValueField = "value"
	openCodeEnvSecretScopeField = "scope"
	// openCodeEnvSecretScopeProject keeps a secret for the project of the
	// session. openCodeEnvSecretScopeGlobal offers it in every project.
	openCodeEnvSecretScopeProject = "project"
	openCodeEnvSecretScopeGlobal  = "global"
	// openCodeEnvSecretStatusField is the field of the native form that states
	// whether the user added the secret. openCodeEnvSecretSaved is its status
	// after the store holds the secret.
	openCodeEnvSecretStatusField = "status"
	openCodeEnvSecretSaved       = "saved"
)

// withOpenCodeEnvSecrets returns env with the env_secrets flag added to
// OPENCODE_FLAGS, after the flags that env already lists. A list that already
// states the flag, on or off, stays as it is, so the user can turn it off.
//
// The variable reaches the user's login shell before OpenCode, so a profile
// that sets its own list replaces this one.
func withOpenCodeEnvSecrets(env []string) []string {
	values := envutil.ValuesFor(env, openCodeFlagsEnv)
	var flags string
	if len(values) > 0 {
		flags = values[len(values)-1]
	}
	for flag := range strings.SplitSeq(flags, ",") {
		if strings.TrimPrefix(strings.TrimSpace(flag), "-") == openCodeEnvSecretsFlag {
			return env
		}
	}
	if strings.TrimSpace(flags) != "" {
		flags += ","
	}
	return envutil.PinEnv(env, openCodeFlagsEnv+"="+flags+openCodeEnvSecretsFlag)
}

// openCodeEnvSecretRequest is a secret request of the `request_secret` tool: the
// title of its form, and the metadata that the form states.
type openCodeEnvSecretRequest struct {
	title string
	// name is the environment variable that the secret sets.
	name string
	// reason is why the model asks for the secret, or "".
	reason string
	// suggestedScope is the scope that the model suggests.
	suggestedScope string
	// savedScope is present only on an acknowledgement after a successful store.
	savedScope string
	// projectID is the project of the session, or "" for none.
	projectID string
}

// readOpenCodeEnvSecretRequest reads the secret request of a form, and reports
// false for a form of another kind. It also reports false for a form of the kind
// `env-secret` that states no variable name or no valid scope. LeapMux then shows
// the native form, which offers the choices of a client that cannot store a
// secret.
func readOpenCodeEnvSecretRequest(form openCodeForm) (openCodeEnvSecretRequest, bool) {
	var metadata struct {
		Kind         string `json:"kind"`
		Name         string `json:"name"`
		Reason       string `json:"reason"`
		DefaultScope string `json:"defaultScope"`
		ProjectID    string `json:"projectID"`
	}
	if !providerkit.RawPresent(form.Metadata) || json.Unmarshal(form.Metadata, &metadata) != nil || metadata.Kind != openCodeEnvSecretKind {
		return openCodeEnvSecretRequest{}, false
	}
	if metadata.Name == "" || !isOpenCodeEnvSecretScope(metadata.DefaultScope) {
		return openCodeEnvSecretRequest{}, false
	}
	return openCodeEnvSecretRequest{
		title:          form.Title,
		name:           metadata.Name,
		reason:         metadata.Reason,
		suggestedScope: metadata.DefaultScope,
		projectID:      metadata.ProjectID,
	}, true
}

// readOpenCodeEnvSecretPayload reads the secret request of a stored control
// request (readOpenCodeStoredControl).
func readOpenCodeEnvSecretPayload(payload []byte) (openCodeEnvSecretRequest, bool) {
	control, err := readOpenCodeStoredControl(payload)
	if err != nil || control.envSecret == nil {
		return openCodeEnvSecretRequest{}, false
	}
	return *control.envSecret, true
}

// openCodeEnvSecretScopeLabels are the labels of the scopes, as OpenCode's own
// form states them.
var openCodeEnvSecretScopeLabels = map[string]string{
	openCodeEnvSecretScopeProject: "Project",
	openCodeEnvSecretScopeGlobal:  "Global",
}

func isOpenCodeEnvSecretScope(scope string) bool {
	return scope == openCodeEnvSecretScopeProject || scope == openCodeEnvSecretScopeGlobal
}

// scopes lists the scopes that the request offers. A request without a project
// offers only the global scope, because OpenCode keeps a project secret by its
// project.
func (request openCodeEnvSecretRequest) scopes() []string {
	if request.projectID == "" {
		return []string{openCodeEnvSecretScopeGlobal}
	}
	return []string{openCodeEnvSecretScopeProject, openCodeEnvSecretScopeGlobal}
}

func (request openCodeEnvSecretRequest) offers(scope string) bool {
	return scope == openCodeEnvSecretScopeGlobal || scope == openCodeEnvSecretScopeProject && request.projectID != ""
}

// defaultScope is the scope that the model suggests, when the request offers it.
// Otherwise it is the global scope.
func (request openCodeEnvSecretRequest) defaultScope() string {
	if request.offers(request.suggestedScope) {
		return request.suggestedScope
	}
	return openCodeEnvSecretScopeGlobal
}

// openCodeEnvSecretPrompt is the form that LeapMux shows for a secret request:
//
//   - The value of the variable, as a field that the form marks as a secret.
//     The browser masks it, and the Worker stores a placeholder in its place.
//   - The scope in which OpenCode keeps the secret, with the scope that the
//     model suggests as its default.
//
// The message states the model's reason, and what OpenCode does with the value.
func openCodeEnvSecretPrompt(request openCodeEnvSecretRequest) *leapmuxv1.ControlPrompt {
	if request.savedScope != "" {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
			Mode:       contracts.MCPElicitationModeForm,
			Title:      "Confirm saved secret",
			Message:    fmt.Sprintf("OpenCode saved %s in the %s scope. Approve to retry only the acknowledgement. Rejecting or cancelling leaves the secret stored.", request.name, request.savedScope),
			SchemaJson: `{"type":"object","properties":{},"additionalProperties":false}`,
		}}}
	}
	value := &providerkit.OrderedObject{}
	value.Set("type", providerkit.JSONText("string"))
	value.Set("title", providerkit.JSONText(request.name))
	value.Set("format", providerkit.JSONText("password"))
	value.Set("minLength", providerkit.JSONText(1))
	scopes := request.scopes()
	labels := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		labels = append(labels, openCodeEnvSecretScopeLabels[scope])
	}
	scope := &providerkit.OrderedObject{}
	scope.Set("type", providerkit.JSONText("string"))
	scope.Set("title", providerkit.JSONText("Scope"))
	scope.Set("description", providerkit.JSONText("Project keeps the secret for the project of this session. Global offers it in every project."))
	scope.Set("enum", providerkit.JSONText(scopes))
	scope.Set("enumNames", providerkit.JSONText(labels))
	scope.Set("default", providerkit.JSONText(request.defaultScope()))
	properties := &providerkit.OrderedObject{}
	properties.Set(openCodeEnvSecretValueField, value.Encode())
	properties.Set(openCodeEnvSecretScopeField, scope.Encode())
	schema := &providerkit.OrderedObject{}
	schema.Set("type", providerkit.JSONText("object"))
	schema.Set("properties", properties.Encode())
	schema.Set("required", providerkit.JSONText([]string{openCodeEnvSecretValueField, openCodeEnvSecretScopeField}))

	title := request.title
	if title == "" {
		title = "Provide " + request.name
	}
	var message []string
	if request.reason != "" {
		message = append(message, request.reason)
	}
	message = append(message, fmt.Sprintf("OpenCode stores the value as %s and sets it in the environment of each shell command. It hides the value from tool output on a best-effort basis.", request.name))
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
		Mode:       contracts.MCPElicitationModeForm,
		Title:      title,
		Message:    strings.Join(message, "\n\n"),
		SchemaJson: string(schema.Encode()),
		FieldRules: []*leapmuxv1.ElicitationFieldRule{{Key: openCodeEnvSecretValueField, Secret: true}},
	}}}
}

// openCodeEnvSecretAnswer is the answer of the user to a secret request, in a
// stored control answer: the value and the scope.
type openCodeEnvSecretAnswer struct {
	Value string `json:"value"`
	Scope string `json:"scope"`
}

// answerOf reads the filled form of a secret request (openCodeEnvSecretPrompt).
// The value must not be empty, because OpenCode refuses an empty secret, and the
// scope must be one that the request offers. A form without a scope takes the
// default scope. No error states the value.
func (request openCodeEnvSecretRequest) answerOf(content map[string]json.RawMessage) (openCodeEnvSecretAnswer, error) {
	for key := range content {
		if key != openCodeEnvSecretValueField && key != openCodeEnvSecretScopeField {
			return openCodeEnvSecretAnswer{}, agent.InvalidControlDecision("the secret request has no field %q", key)
		}
	}
	value, ok := providerkit.RawString(content[openCodeEnvSecretValueField])
	if !ok {
		return openCodeEnvSecretAnswer{}, agent.InvalidControlDecision("the secret request takes the value of %s as text", request.name)
	}
	if value == "" {
		return openCodeEnvSecretAnswer{}, agent.InvalidControlDecision("OpenCode cannot store an empty value for %s", request.name)
	}
	scope := request.defaultScope()
	if raw, present := content[openCodeEnvSecretScopeField]; present {
		if scope, ok = providerkit.RawString(raw); !ok || !request.offers(scope) {
			return openCodeEnvSecretAnswer{}, agent.InvalidControlDecision("the secret request offers the scopes %s", strings.Join(request.scopes(), " and "))
		}
	}
	return openCodeEnvSecretAnswer{Value: value, Scope: scope}, nil
}

// answerOpenCodeEnvSecret answers a secret request with the form's content
// (answerOf) for an accept, and with the cancel of the form for a decline or a
// cancel. The resolver reads the answer back (readOpenCodeBrowserEnvSecretAnswer).
func answerOpenCodeEnvSecret(input agent.ControlAnswerInput, request openCodeEnvSecretRequest) (agent.ControlAnswer, error) {
	decision, err := agent.ElicitationDecisionOf(input)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	if request.savedScope != "" {
		if raw := decision.GetContentJson(); raw != "" && !agent.JSONCanonicalEqual([]byte(raw), []byte("{}")) {
			return agent.ControlAnswer{}, agent.InvalidControlDecision("the saved secret needs only confirmation")
		}
		return agent.AnswerElicitation(input, nil)
	}
	if decision.GetAction() != leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT {
		return agent.AnswerElicitation(input, nil)
	}
	var content map[string]json.RawMessage
	if json.Unmarshal([]byte(decision.GetContentJson()), &content) != nil || content == nil {
		return agent.ControlAnswer{}, agent.InvalidControlDecision("the secret request takes the value of %s", request.name)
	}
	secret, err := request.answerOf(content)
	if err != nil {
		return agent.ControlAnswer{}, err
	}
	return agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, map[string]any{
		"action":  contracts.MCPElicitationActionAccept,
		"content": secret,
	})}, nil
}

// readOpenCodeBrowserEnvSecretAnswer reads the answer of the browser to a secret
// request: the secret of an accept (answerOf), or nil for a decline or a cancel,
// which cancel the native form.
func readOpenCodeBrowserEnvSecretAnswer(raw json.RawMessage, request openCodeEnvSecretRequest) (*openCodeEnvSecretAnswer, error) {
	var response struct {
		Action  string                     `json:"action"`
		Content map[string]json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, errors.New(agent.RefusalUnreadableAnswer)
	}
	switch response.Action {
	case contracts.MCPElicitationActionAccept:
		secret, err := request.answerOf(response.Content)
		if err != nil {
			return nil, err
		}
		return &secret, nil
	case contracts.MCPElicitationActionDecline, contracts.MCPElicitationActionCancel:
		if response.Content != nil {
			return nil, errors.New("only an accept carries the secret")
		}
		return nil, nil
	default:
		return nil, errors.New("the secret request takes an accept, a decline or a cancel")
	}
}

// openCodeEnvSecretSet is the body of `PUT /api/experimental/secret`. A project
// secret states its project, and a global secret states none.
type openCodeEnvSecretSet struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Scope     string `json:"scope"`
	ProjectID string `json:"projectID,omitempty"`
}

// setInput is the store of the secret of answer, in the scope that it chose.
func (request openCodeEnvSecretRequest) setInput(answer openCodeEnvSecretAnswer) (openCodeEnvSecretSet, error) {
	if answer.Value == "" || !request.offers(answer.Scope) {
		return openCodeEnvSecretSet{}, errors.New("the answer states no secret that the request can store")
	}
	set := openCodeEnvSecretSet{Name: request.name, Value: answer.Value, Scope: answer.Scope}
	if answer.Scope == openCodeEnvSecretScopeProject {
		set.ProjectID = request.projectID
	}
	return set, nil
}

// readAnswer reads the answer to record (readOpenCodeControlAnswer). The answer
// to a secret request is of the kind openCodeEnvSecretKind. For a secret, it
// also returns the store that sends the secret to OpenCode.
func (record *openCodePendingControl) readAnswer(raw []byte, savedScope string) (openCodeControlAnswer, *openCodeEnvSecretSet, error) {
	request, secretRequest := openCodeEnvSecretRequest{}, false
	kind := record.kind
	if kind == "form" && savedScope == "" {
		if request, secretRequest = readOpenCodeEnvSecretPayload(record.payload); secretRequest {
			kind = openCodeEnvSecretKind
		}
	}
	answer, err := readOpenCodeControlAnswer(raw, record.requestID, kind)
	if savedScope != "" && len(answer.Answer) > 0 {
		return answer, nil, errors.New("the saved secret needs only confirmation")
	}
	if err != nil || answer.Secret == nil {
		return answer, nil, err
	}
	set, err := request.setInput(*answer.Secret)
	if err != nil {
		return answer, nil, err
	}
	return answer, &set, nil
}

// setEnvSecret stores a secret through `PUT /api/experimental/secret`. The reply
// states the secret without its value, which LeapMux does not need.
func (r openCodeRPC) setEnvSecret(ctx context.Context, set openCodeEnvSecretSet) error {
	return r.call(ctx, http.MethodPut, "/api/experimental/secret", set, nil)
}

// sendEnvSecret stores the secret of the user, then answers the native form
// with `saved` and the scope. The tool then finds the secret in the store.
//
// A store that fails cancels the form with the reason, so the tool fails, and
// the model reads the reason. The form never reads `saved` then. sendEnvSecret
// also returns the reason, so the Worker records no answer, and the browser
// shows why. Neither states the value: the error of the store can repeat the
// request in OpenCode's reply, so only the reason of openCodeEnvSecretFailure
// leaves this function.
func (r *openCodeControls) sendEnvSecret(record *openCodePendingControl, set openCodeEnvSecretSet) error {
	if err := r.rpc.setEnvSecret(r.ctx, set); err != nil {
		failure := openCodeEnvSecretFailure(set.Name, err)
		return errors.Join(failure, r.settle(record, r.rpc.cancelForm(r.ctx, record.owner.nativeSessionID, record.nativeID, failure.Error())))
	}
	r.mu.Lock()
	record.savedScope = set.Scope
	r.mu.Unlock()
	return r.acknowledgeEnvSecret(record, set.Scope)
}

// The reply contains only the scope confirmed by the store. Never copy a
// server error body into a prompt or an error about a secret.
func (r *openCodeControls) acknowledgeEnvSecret(record *openCodePendingControl, scope string) error {
	err := r.settle(record, r.rpc.replyForm(r.ctx, record.owner.nativeSessionID, record.nativeID, map[string]any{
		openCodeEnvSecretStatusField: openCodeEnvSecretSaved,
		openCodeEnvSecretScopeField:  scope,
	}))
	if err == nil {
		return nil
	}
	request, _ := readOpenCodeEnvSecretPayload(record.payload)
	failure := fmt.Errorf("OpenCode saved %s in the %s scope but did not confirm the form reply", request.name, scope)
	if errors.Is(err, agent.ErrDeliveryUncertain) {
		return fmt.Errorf("%w: %w", agent.ErrDeliveryUncertain, failure)
	}
	return failure
}

// openCodeEnvSecretFailure is the reason that a store of the secret name failed:
// OpenCode refused it, or OpenCode did not confirm it (openCodeDeliveryUncertain).
// It states the status code of OpenCode's reply, but neither the value nor the
// text of the reply.
func openCodeEnvSecretFailure(name string, err error) error {
	var status string
	if reply, ok := errors.AsType[*providerkit.HTTPStatusError](err); ok {
		status = fmt.Sprintf(" (HTTP %d)", reply.StatusCode)
	}
	if openCodeDeliveryUncertain(err) {
		return fmt.Errorf("OpenCode did not confirm that it stored %s%s", name, status)
	}
	return fmt.Errorf("OpenCode refused to store %s%s", name, status)
}
