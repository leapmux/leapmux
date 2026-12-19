package hermes

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// Hermes asks the user for a password, a secret or a one-time code through a
// request of the gateway whose answer is one string: the result {value}. The empty
// string skips the request. Hermes neither stores nor logs the value, and the Worker
// stores only agent.SecretPlaceholder in its place.
//
// The prompt of each request marks the secret: a secret dialog, or the password
// field of the form that saves a login.

// valueRequestTimeouts holds how long Hermes waits for each request of one string
// before it skips the request. The values come from the session authority of Hermes
// (gateway/session_sudo_prompt.py, session_secret_prompt.py and
// session_vault_prompt.py).
var valueRequestTimeouts = map[string]time.Duration{
	requestSudo:           120 * time.Second,
	requestSecret:         120 * time.Second,
	requestVaultUnlock:    120 * time.Second,
	requestVaultSaveLogin: 180 * time.Second,
	requestVaultCode:      180 * time.Second,
}

// nativeValueRequest is the frame of a request whose answer is one string. Each
// method reads its own parameters.
type nativeValueRequest struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Params struct {
		// sudo
		Command string `json:"command"`
		// secret
		EnvVar string `json:"env_var"`
		Prompt string `json:"prompt"`
		// vault.unlock_prompt
		Backend     string `json:"backend"`
		DisplayName string `json:"display_name"`
		// vault.save_login and vault.code
		Origin string `json:"origin"`
		Site   string `json:"site"`
		Hint   string `json:"hint"`
	} `json:"params"`
}

// loginFieldIdentifier and loginFieldPassword are the fields of the login that
// vault.save_login asks for, and the keys of the JSON object that its value holds.
const (
	loginFieldIdentifier = "identifier"
	loginFieldPassword   = "password"
)

// loginSchema is the form of vault.save_login. The format `password` makes the
// password a secret field (agent.ReadControlPrompt).
var loginSchema = func() string {
	schema, err := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			loginFieldIdentifier: map[string]any{"type": "string", "title": "Username or email"},
			loginFieldPassword:   map[string]any{"type": "string", "title": "Password", "format": "password"},
		},
		"required": []string{loginFieldIdentifier, loginFieldPassword},
	})
	if err != nil {
		panic(err)
	}
	return string(schema)
}()

// readValueRequest reads a stored request whose answer is one string.
func readValueRequest(payload []byte) (nativeValueRequest, bool) {
	var request nativeValueRequest
	if json.Unmarshal(payload, &request) != nil || request.ID == "" {
		return nativeValueRequest{}, false
	}
	_, ok := valueRequestTimeouts[request.Method]
	return request, ok
}

// valuePrompt is the prompt of a request whose answer is one string.
func valuePrompt(request nativeValueRequest) *leapmuxv1.ControlPrompt {
	params := request.Params
	if request.Method == requestVaultSaveLogin {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
			Mode:       contracts.MCPElicitationModeForm,
			Title:      "Save a login for " + firstText(params.Site, params.Origin),
			Message:    fmt.Sprintf("Hermes saves this login in your password manager and signs in to %s with it.", firstText(params.Origin, params.Site)),
			SchemaJson: loginSchema,
		}}}
	}
	dialog := &leapmuxv1.DialogPrompt{Variant: leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET}
	switch request.Method {
	case requestSudo:
		dialog.Title = "Sudo password"
		dialog.Message = "Hermes runs a command with sudo."
		if params.Command != "" {
			dialog.Message = "Hermes runs this command with sudo: " + params.Command
		}
	case requestSecret:
		dialog.Title = firstText(params.Prompt, "Value of "+params.EnvVar)
		dialog.Message = fmt.Sprintf("Hermes saves the value as %s in the .env file of its profile. The model does not see it.", params.EnvVar)
	case requestVaultUnlock:
		name := firstText(params.DisplayName, params.Backend)
		dialog.Title = "Unlock " + name
		dialog.Message = fmt.Sprintf("Hermes asks for the master password of %s, to use your saved logins in this session.", name)
	case requestVaultCode:
		dialog.Title = "One-time code"
		if params.Site != "" {
			dialog.Title += " for " + params.Site
		}
		dialog.Message = firstText(params.Hint, "Enter the code that the site sent you.")
	}
	timeout := valueRequestTimeouts[request.Method].Milliseconds()
	dialog.TimeoutMs = &timeout
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: dialog}}
}

// firstText returns the first of texts that is not empty.
func firstText(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}
	return ""
}

// answerValueRequest builds the value that answers a request of one string. A
// cancel, a decline and an empty value all skip the request, as Hermes reads "".
func answerValueRequest(input agent.ControlAnswerInput) (agent.ControlAnswer, error) {
	value := ""
	switch input.Prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Dialog:
		decision, _, err := agent.DialogDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		value = decision.GetValue()
	case *leapmuxv1.ControlPrompt_Elicitation:
		decision, err := agent.ElicitationDecisionOf(input)
		if err != nil {
			return agent.ControlAnswer{}, err
		}
		if decision.GetAction() == leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT {
			if value, err = loginValue(decision.GetContentJson()); err != nil {
				return agent.ControlAnswer{}, err
			}
		}
	default:
		return agent.ControlAnswer{}, agent.InvalidControlDecision("Hermes states no %T prompt for a value", input.Prompt.GetKind())
	}
	return agent.ControlAnswer{Content: agent.ControlResponseEnvelope(input.RequestID, controlAnswer{Value: &value})}, nil
}

// loginValue is the value of vault.save_login: the login as a JSON object. Hermes
// skips a login without a password, so an accept must hold one.
func loginValue(content string) (string, error) {
	var login struct {
		Identifier *string `json:"identifier"`
		Password   *string `json:"password"`
	}
	if json.Unmarshal([]byte(content), &login) != nil || login.Identifier == nil || login.Password == nil {
		return "", agent.InvalidControlDecision("a login states its %s and its %s as texts", loginFieldIdentifier, loginFieldPassword)
	}
	if *login.Password == "" {
		return "", agent.InvalidControlDecision("a login needs a password")
	}
	value, err := json.Marshal(map[string]string{loginFieldIdentifier: *login.Identifier, loginFieldPassword: *login.Password})
	if err != nil {
		return "", fmt.Errorf("encode the login for Hermes: %w", err)
	}
	return string(value), nil
}
