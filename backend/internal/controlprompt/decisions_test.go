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
	_, err = AnswerDecision(prompt, "")
	require.ErrorIs(t, err, ErrDecisionUnavailable)
}

func TestDecisionWrapsAllKindsAndPanicsOnUnknown(t *testing.T) {
	t.Parallel()
	assert.NotNil(t, Decision(&v1.PermissionDecision{OptionId: "ok"}).GetPermission())
	assert.NotNil(t, Decision(&v1.PlanDecision{Approve: true}).GetPlan())
	assert.NotNil(t, Decision(&v1.QuestionDecision{Cancelled: true}).GetQuestion())
	assert.NotNil(t, Decision(&v1.ElicitationDecision{Action: v1.ElicitationAction_ELICITATION_ACTION_ACCEPT}).GetElicitation())
	assert.NotNil(t, Decision(&v1.DialogDecision{Action: v1.DialogAction_DIALOG_ACTION_CONFIRM}).GetDialog())
	assert.Panics(t, func() { Decision("unsupported") })
}

func TestPlanPromptDecisions(t *testing.T) {
	t.Parallel()
	prompt := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Plan{Plan: &v1.PlanPrompt{
		Choices: []*v1.PlanChoice{
			{Id: "approve-auto", Effect: v1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_APPROVE},
			{Id: "revise", Effect: v1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_REFUSE},
		},
	}}}
	approve, err := ApproveDecision(prompt)
	require.NoError(t, err)
	assert.True(t, approve.GetPlan().GetApprove())

	deny, err := DenyDecision(prompt)
	require.NoError(t, err)
	assert.False(t, deny.GetPlan().GetApprove())

	ansApprove, err := AnswerDecision(prompt, "approve-auto")
	require.NoError(t, err)
	assert.Equal(t, "approve-auto", ansApprove.GetPlan().GetChoiceId())
	assert.True(t, ansApprove.GetPlan().GetApprove())

	ansRevise, err := AnswerDecision(prompt, "revise")
	require.NoError(t, err)
	assert.Equal(t, "revise", ansRevise.GetPlan().GetChoiceId())
	assert.False(t, ansRevise.GetPlan().GetApprove())

	_, err = AnswerDecision(prompt, "missing")
	require.ErrorIs(t, err, ErrDecisionUnavailable)
}

func TestQuestionPromptAndOptionValue(t *testing.T) {
	t.Parallel()
	explicitEmpty := ""
	explicitVal := "opt-v"
	assert.Equal(t, "Label Only", QuestionOptionValue(&v1.QuestionOption{Label: "Label Only"}))
	assert.Equal(t, "opt-v", QuestionOptionValue(&v1.QuestionOption{Label: "Visible", Value: &explicitVal}))
	assert.Equal(t, "", QuestionOptionValue(&v1.QuestionOption{Label: "Explicit Empty", Value: &explicitEmpty}))
	assert.Equal(t, "", QuestionOptionValue(nil))

	single := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Question{Question: &v1.QuestionPrompt{
		Questions: []*v1.ControlQuestion{{
			Options: []*v1.QuestionOption{
				{Label: "Alpha"},
				{Label: "Beta", Value: &explicitVal},
			},
		}},
	}}}
	_, err := ApproveDecision(single)
	require.ErrorIs(t, err, ErrDecisionUnavailable)
	deny, err := DenyDecision(single)
	require.NoError(t, err)
	assert.True(t, deny.GetQuestion().GetCancelled())

	ans, err := AnswerDecision(single, "opt-v")
	require.NoError(t, err)
	require.Len(t, ans.GetQuestion().GetAnswers(), 1)
	assert.Equal(t, []string{"opt-v"}, ans.GetQuestion().GetAnswers()[0].GetSelected())

	multi := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Question{Question: &v1.QuestionPrompt{
		Questions: []*v1.ControlQuestion{{MultiSelect: true, Options: []*v1.QuestionOption{{Label: "Alpha"}}}},
	}}}
	_, err = AnswerDecision(multi, "Alpha")
	require.ErrorIs(t, err, ErrDecisionUnavailable)
}

func TestElicitationAndDialogPromptDecisions(t *testing.T) {
	t.Parallel()
	urlPrompt := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Elicitation{Elicitation: &v1.ElicitationPrompt{Mode: "url"}}}
	approve, err := ApproveDecision(urlPrompt)
	require.NoError(t, err)
	assert.Equal(t, v1.ElicitationAction_ELICITATION_ACTION_ACCEPT, approve.GetElicitation().GetAction())

	formPrompt := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Elicitation{Elicitation: &v1.ElicitationPrompt{Mode: "form"}}}
	_, err = ApproveDecision(formPrompt)
	require.ErrorIs(t, err, ErrDecisionUnavailable)
	deny, err := DenyDecision(formPrompt)
	require.NoError(t, err)
	assert.Equal(t, v1.ElicitationAction_ELICITATION_ACTION_DECLINE, deny.GetElicitation().GetAction())

	confirmDialog := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Dialog{Dialog: &v1.DialogPrompt{Variant: v1.DialogVariant_DIALOG_VARIANT_CONFIRM}}}
	confirmApprove, err := ApproveDecision(confirmDialog)
	require.NoError(t, err)
	assert.Equal(t, v1.DialogAction_DIALOG_ACTION_CONFIRM, confirmApprove.GetDialog().GetAction())
	confirmDeny, err := DenyDecision(confirmDialog)
	require.NoError(t, err)
	assert.Equal(t, v1.DialogAction_DIALOG_ACTION_REFUSE, confirmDeny.GetDialog().GetAction())

	textDialog := &v1.ControlPrompt{Kind: &v1.ControlPrompt_Dialog{Dialog: &v1.DialogPrompt{Variant: v1.DialogVariant_DIALOG_VARIANT_INPUT}}}
	_, err = ApproveDecision(textDialog)
	require.ErrorIs(t, err, ErrDecisionUnavailable)
	textDeny, err := DenyDecision(textDialog)
	require.NoError(t, err)
	assert.Equal(t, v1.DialogAction_DIALOG_ACTION_CANCEL, textDeny.GetDialog().GetAction())
}
