package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func secretDialogPrompt(variant leapmuxv1.DialogVariant) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Dialog{Dialog: &leapmuxv1.DialogPrompt{
		Title: "Password", Variant: variant,
	}}}
}

func formPrompt(schema string, rules ...*leapmuxv1.ElicitationFieldRule) *leapmuxv1.ControlPrompt {
	return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Elicitation{Elicitation: &leapmuxv1.ElicitationPrompt{
		SchemaJson: schema, FieldRules: rules,
	}}}
}

func formDecision(content string) *leapmuxv1.ControlDecision {
	return &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Elicitation{Elicitation: &leapmuxv1.ElicitationDecision{
		Action: leapmuxv1.ElicitationAction_ELICITATION_ACTION_ACCEPT, ContentJson: content,
	}}}
}

func TestControlPromptAsksSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		prompt *leapmuxv1.ControlPrompt
		want   bool
	}{
		{"a secret dialog", secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET), true},
		{"an input dialog", secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT), false},
		{"a form with a secret field", formPrompt(`{}`, &leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true}), true},
		{"a form whose rule only hides a field", formPrompt(`{}`, &leapmuxv1.ElicitationFieldRule{Key: "password", Hidden: true}), false},
		{"a permission", GenericPermissionPrompt(), false},
		{"no prompt", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ControlPromptAsksSecret(tc.prompt))
		})
	}
}

func TestRedactControlDecision_ReplacesTheValueOfASecretDialog(t *testing.T) {
	t.Parallel()
	decision := dialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "hunter2")
	redacted, err := RedactControlDecision(secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET), decision)
	require.NoError(t, err)
	assert.Equal(t, SecretPlaceholder, redacted.GetDialog().GetValue())
	assert.Equal(t, leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, redacted.GetDialog().GetAction())
	assert.Equal(t, "hunter2", decision.GetDialog().GetValue(), "the caller's decision still holds the secret that the Worker sends")
}

func TestRedactControlDecision_KeepsWhatHoldsNoSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		prompt   *leapmuxv1.ControlPrompt
		decision *leapmuxv1.ControlDecision
	}{
		{
			"an empty secret, which states that the user gave none",
			secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET),
			dialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, ""),
		},
		{
			"a canceled secret dialog",
			secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET),
			dialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_CANCEL, ""),
		},
		{
			"the value of an input dialog",
			secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT),
			dialogDecision(leapmuxv1.DialogAction_DIALOG_ACTION_SUBMIT, "notes.txt"),
		},
		{
			"a declined form",
			formPrompt(`{}`, &leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true}),
			&leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Elicitation{Elicitation: &leapmuxv1.ElicitationDecision{
				Action: leapmuxv1.ElicitationAction_ELICITATION_ACTION_DECLINE,
			}}},
		},
		{
			"a form without a secret field",
			formPrompt(`{}`),
			formDecision(`{"name": "Ada"}`),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			redacted, err := RedactControlDecision(tc.prompt, tc.decision)
			require.NoError(t, err)
			assert.True(t, proto.Equal(tc.decision, redacted), "redacted: %v", redacted)
		})
	}
}

func TestRedactControlDecision_ReplacesTheSecretFieldsOfAForm(t *testing.T) {
	t.Parallel()
	prompt := formPrompt(`{}`,
		&leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true},
		&leapmuxv1.ElicitationFieldRule{Key: "pin", Secret: true},
		&leapmuxv1.ElicitationFieldRule{Key: "skipped", Secret: true},
		&leapmuxv1.ElicitationFieldRule{Key: "hidden", Hidden: true},
	)
	redacted, err := RedactControlDecision(prompt, formDecision(`{"user":"ada","password":"hunter2","pin":1234,"skipped":"","hidden":"x","absent":null}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"user":"ada","password":"[secret not stored]","pin":"[secret not stored]","skipped":"","hidden":"x","absent":null}`,
		redacted.GetElicitation().GetContentJson())
}

func TestRedactControlDecision_RefusesAFormThatIsNoObject(t *testing.T) {
	t.Parallel()
	prompt := formPrompt(`{}`, &leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true})
	for _, content := range []string{`"hunter2"`, `null`, `[1]`, `{`} {
		_, err := RedactControlDecision(prompt, formDecision(content))
		assert.ErrorIs(t, err, ErrInvalidControlDecision, content)
	}
}

func TestWithSecretFormFields_MarksPasswordAndWriteOnlyTexts(t *testing.T) {
	t.Parallel()
	prompt := formPrompt(`{"type":"object","properties":{
		"user":{"type":"string"},
		"password":{"type":"string","format":"password"},
		"token":{"type":"string","writeOnly":true},
		"count":{"type":"integer","writeOnly":true},
		"email":{"type":"string","format":"email"}
	}}`, &leapmuxv1.ElicitationFieldRule{Key: "token", Hidden: true})
	got := withSecretFormFields(prompt).GetElicitation().GetFieldRules()
	require.Len(t, got, 2)
	assert.True(t, proto.Equal(&leapmuxv1.ElicitationFieldRule{Key: "token", Hidden: true, Secret: true}, got[0]), "the existing rule gains the mark: %v", got[0])
	assert.True(t, proto.Equal(&leapmuxv1.ElicitationFieldRule{Key: "password", Secret: true}, got[1]), "a new rule marks the field: %v", got[1])
	assert.Len(t, withSecretFormFields(prompt).GetElicitation().GetFieldRules(), 2, "a second read adds no rule")
}

func TestWithSecretFormFields_LeavesOtherPromptsAlone(t *testing.T) {
	t.Parallel()
	for name, prompt := range map[string]*leapmuxv1.ControlPrompt{
		"a form without a schema":   formPrompt(""),
		"a schema that is no JSON":  formPrompt(`{"properties":`),
		"a schema without a secret": formPrompt(`{"properties":{"user":{"type":"string"}}}`),
		"a dialog":                  secretDialogPrompt(leapmuxv1.DialogVariant_DIALOG_VARIANT_INPUT),
	} {
		before := proto.Clone(prompt)
		assert.True(t, proto.Equal(before, withSecretFormFields(prompt)), name)
	}
}

func TestReadControlPrompt_MarksTheSecretFieldsOfAForm(t *testing.T) {
	t.Parallel()
	reader := &promptReader{prompt: formPrompt(`{"properties":{"password":{"type":"string","format":"password"}}}`)}
	prompt := ReadControlPrompt(reader, NewControlRequestInput([]byte(`{"a":1}`)))
	assert.True(t, ControlPromptAsksSecret(prompt))
}
