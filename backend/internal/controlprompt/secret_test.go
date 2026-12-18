package controlprompt

import (
	"testing"

	"github.com/stretchr/testify/assert"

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

func TestAsksSecret(t *testing.T) {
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
		{"a permission", &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Permission{Permission: &leapmuxv1.PermissionPrompt{}}}, false},
		{"no prompt", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, AsksSecret(tc.prompt))
		})
	}
}
