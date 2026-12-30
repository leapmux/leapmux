package controlprompt

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestPermissionDecisionUsesOneTimeChoices(t *testing.T) {
	t.Parallel()
	prompt := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Permission{Permission: &v1.PermissionPrompt{
		Options: []*v1.PermissionOption{
			{OptionId: "allow-always", Kind: v1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ALWAYS},
			{OptionId: "allow-once", Kind: v1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE},
			{OptionId: "reject-once", Kind: v1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE},
		},
	}}}
	approval, err := ApproveDecision(prompt)
	require.NoError(t, err)
	assert.Equal(t, "allow-once", approval.GetPermission().GetOptionId())
	denial, err := DenyDecision(prompt)
	require.NoError(t, err)
	assert.Equal(t, "reject-once", denial.GetPermission().GetOptionId())
	_, err = AnswerDecision(prompt, "unavailable")
	require.ErrorIs(t, err, ErrDecisionUnavailable)
}
