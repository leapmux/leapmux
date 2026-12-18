// Package controlprompt interprets the shared prompt contract for the CLI and Worker.
package controlprompt

import (
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// AsksSecret reports whether an answer to prompt can hold a secret: a secret
// dialog, or a form with a secret field.
func AsksSecret(prompt *leapmuxv1.ControlPrompt) bool {
	if prompt.GetDialog().GetVariant() == leapmuxv1.DialogVariant_DIALOG_VARIANT_SECRET {
		return true
	}
	return slices.ContainsFunc(prompt.GetElicitation().GetFieldRules(), (*leapmuxv1.ElicitationFieldRule).GetSecret)
}
