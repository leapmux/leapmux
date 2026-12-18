package agent

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// An agent can ask the user for a secret, such as a password or an API key. The
// prompt marks the part of the answer that is the secret:
//
//   - a dialog, by its variant DIALOG_VARIANT_SECRET
//   - a field of a form, by ElicitationFieldRule.secret
//
// A question has no secret: no agent marks one. Codex states `isSecret` on its
// questions, but every question that Codex builds sets it to false, and the tool
// schema that its model fills in has no such field.
//
// The Worker sends the answer of the user to the runtime once, from memory. Every
// copy that it keeps or shows holds SecretPlaceholder in place of the secret:
// RedactControlDecision makes that copy.

// SecretPlaceholder stands for a secret in every stored copy of an answer.
const SecretPlaceholder = "[secret not stored]"

// ControlPromptAsksSecret reports whether an answer to prompt can hold a secret.
func ControlPromptAsksSecret(prompt *leapmuxv1.ControlPrompt) bool {
	switch kind := prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Dialog:
		return kind.Dialog.GetVariant() == leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET
	case *leapmuxv1.ControlPrompt_Elicitation:
		return len(secretFields(kind.Elicitation)) > 0
	}
	return false
}

// RedactControlDecision returns a copy of decision with SecretPlaceholder in place
// of each secret that prompt marks. An empty value is no secret: it states that the
// user gave none. The error states a decision that cannot be redacted, which the
// caller must refuse.
func RedactControlDecision(prompt *leapmuxv1.ControlPrompt, decision *leapmuxv1.ControlDecision) (*leapmuxv1.ControlDecision, error) {
	redacted := proto.CloneOf(decision)
	switch kind := prompt.GetKind().(type) {
	case *leapmuxv1.ControlPrompt_Dialog:
		if dialog := redacted.GetDialog(); dialog.GetValue() != "" && kind.Dialog.GetVariant() == leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET {
			dialog.Value = SecretPlaceholder
		}
	case *leapmuxv1.ControlPrompt_Elicitation:
		form := redacted.GetElicitation()
		if form.GetContentJson() == "" {
			return redacted, nil
		}
		content, err := redactForm(form.GetContentJson(), secretFields(kind.Elicitation))
		if err != nil {
			return nil, err
		}
		form.ContentJson = content
	}
	return redacted, nil
}

// redactForm replaces the value of each secret field in the content of a form.
func redactForm(content string, secrets map[string]bool) (string, error) {
	if len(secrets) == 0 {
		return content, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &fields); err != nil || fields == nil {
		return "", InvalidControlDecision("the form content is not a JSON object")
	}
	placeholder, err := json.Marshal(SecretPlaceholder)
	if err != nil {
		return "", fmt.Errorf("encode the placeholder of a secret: %w", err)
	}
	for key, value := range fields {
		if secrets[key] && string(value) != `""` && string(value) != "null" {
			fields[key] = placeholder
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("encode the redacted form: %w", err)
	}
	return string(encoded), nil
}

// secretFields lists the secret fields of a form by their schema properties.
func secretFields(form *leapmuxv1.ElicitationPrompt) map[string]bool {
	secrets := map[string]bool{}
	for _, rule := range form.GetFieldRules() {
		if rule.GetSecret() {
			secrets[rule.GetKey()] = true
		}
	}
	return secrets
}

// withSecretFormFields marks each field of a form whose schema states that it is a
// secret: a text of the format `password`, or a text that is write-only. Both are
// the words of JSON Schema and OpenAPI, so every provider that passes on the form of
// an MCP server gets the mark without code of its own.
func withSecretFormFields(prompt *leapmuxv1.ControlPrompt) *leapmuxv1.ControlPrompt {
	form := prompt.GetElicitation()
	if form.GetSchemaJson() == "" {
		return prompt
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal([]byte(form.GetSchemaJson()), &schema) != nil {
		return prompt
	}
	rules := make(map[string]*leapmuxv1.ElicitationFieldRule, len(form.GetFieldRules()))
	for _, rule := range form.GetFieldRules() {
		rules[rule.GetKey()] = rule
	}
	for _, key := range slices.Sorted(maps.Keys(schema.Properties)) {
		var property struct {
			Type      string `json:"type"`
			Format    string `json:"format"`
			WriteOnly bool   `json:"writeOnly"`
		}
		if json.Unmarshal(schema.Properties[key], &property) != nil || property.Type != "string" || property.Format != "password" && !property.WriteOnly {
			continue
		}
		if rule := rules[key]; rule != nil {
			rule.Secret = true
			continue
		}
		form.FieldRules = append(form.FieldRules, &leapmuxv1.ElicitationFieldRule{Key: key, Secret: true})
	}
	return prompt
}
