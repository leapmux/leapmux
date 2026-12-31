package controlprompt

import (
	"errors"
	"fmt"
	"slices"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

var ErrDecisionUnavailable = errors.New("the prompt does not offer this decision")

// Decision wraps a typed decision for a control response.
func Decision(kind any) *v1.ControlDecision {
	switch value := kind.(type) {
	case *v1.PermissionDecision:
		return &v1.ControlDecision{Kind: &v1.ControlDecision_Permission{Permission: value}}
	case *v1.PlanDecision:
		return &v1.ControlDecision{Kind: &v1.ControlDecision_Plan{Plan: value}}
	case *v1.QuestionDecision:
		return &v1.ControlDecision{Kind: &v1.ControlDecision_Question{Question: value}}
	case *v1.ElicitationDecision:
		return &v1.ControlDecision{Kind: &v1.ControlDecision_Elicitation{Elicitation: value}}
	case *v1.DialogDecision:
		return &v1.ControlDecision{Kind: &v1.ControlDecision_Dialog{Dialog: value}}
	default:
		panic(fmt.Sprintf("unrecognized control decision %T", kind))
	}
}

func permissionOfKind(prompt *v1.PermissionPrompt, kind v1.PermissionOptionKind) *v1.PermissionOption {
	options := prompt.GetOptions()
	if index := slices.IndexFunc(options, func(option *v1.PermissionOption) bool { return option.GetKind() == kind }); index >= 0 {
		return options[index]
	}
	return nil
}

// ApproveDecision selects a one-time approval or confirms a plan or dialog.
// An MCP form takes a decision with the content that its caller collected.
func ApproveDecision(prompt *v1.ControlPrompt) (*v1.ControlDecision, error) {
	switch p := prompt.GetKind().(type) {
	case *v1.ControlPrompt_Permission:
		if option := permissionOfKind(p.Permission, v1.PermissionOptionKind_PERMISSION_OPTION_KIND_ALLOW_ONCE); option != nil {
			return Decision(&v1.PermissionDecision{OptionId: option.GetOptionId()}), nil
		}
	case *v1.ControlPrompt_Plan:
		return Decision(&v1.PlanDecision{Approve: true}), nil
	case *v1.ControlPrompt_Dialog:
		if mode := p.Dialog.GetVariant(); mode == v1.DialogVariant_DIALOG_VARIANT_CONFIRM || mode == v1.DialogVariant_DIALOG_VARIANT_UNSPECIFIED {
			return Decision(&v1.DialogDecision{Action: v1.DialogAction_DIALOG_ACTION_CONFIRM}), nil
		}
	case *v1.ControlPrompt_Elicitation:
		if mode := p.Elicitation.GetMode(); mode != "" && mode != "form" {
			return Decision(&v1.ElicitationDecision{Action: v1.ElicitationAction_ELICITATION_ACTION_ACCEPT}), nil
		}
	}
	return nil, ErrDecisionUnavailable
}

// DenyDecision selects the prompt's one-time refusal or decline.
func DenyDecision(prompt *v1.ControlPrompt) (*v1.ControlDecision, error) {
	switch p := prompt.GetKind().(type) {
	case *v1.ControlPrompt_Permission:
		if option := permissionOfKind(p.Permission, v1.PermissionOptionKind_PERMISSION_OPTION_KIND_REJECT_ONCE); option != nil {
			return Decision(&v1.PermissionDecision{OptionId: option.GetOptionId()}), nil
		}
	case *v1.ControlPrompt_Plan:
		return Decision(&v1.PlanDecision{}), nil
	case *v1.ControlPrompt_Question:
		return Decision(&v1.QuestionDecision{Cancelled: true}), nil
	case *v1.ControlPrompt_Elicitation:
		return Decision(&v1.ElicitationDecision{Action: v1.ElicitationAction_ELICITATION_ACTION_DECLINE}), nil
	case *v1.ControlPrompt_Dialog:
		action := v1.DialogAction_DIALOG_ACTION_CANCEL
		if mode := p.Dialog.GetVariant(); mode == v1.DialogVariant_DIALOG_VARIANT_CONFIRM || mode == v1.DialogVariant_DIALOG_VARIANT_UNSPECIFIED {
			action = v1.DialogAction_DIALOG_ACTION_REFUSE
		}
		return Decision(&v1.DialogDecision{Action: action}), nil
	}
	return nil, ErrDecisionUnavailable
}

// AnswerDecision resolves an exact option exposed by the prompt.
func AnswerDecision(prompt *v1.ControlPrompt, option string) (*v1.ControlDecision, error) {
	if option == "" {
		return nil, ErrDecisionUnavailable
	}
	switch p := prompt.GetKind().(type) {
	case *v1.ControlPrompt_Permission:
		if slices.ContainsFunc(p.Permission.GetOptions(), func(item *v1.PermissionOption) bool { return item.GetOptionId() == option }) {
			return Decision(&v1.PermissionDecision{OptionId: option}), nil
		}
	case *v1.ControlPrompt_Plan:
		for _, choice := range p.Plan.GetChoices() {
			if choice.GetId() == option {
				return Decision(&v1.PlanDecision{ChoiceId: option, Approve: choice.GetEffect() == v1.PlanChoiceEffect_PLAN_CHOICE_EFFECT_APPROVE}), nil
			}
		}
	case *v1.ControlPrompt_Question:
		questions := p.Question.GetQuestions()
		if len(questions) == 1 && !questions[0].GetMultiSelect() {
			for _, choice := range questions[0].GetOptions() {
				if QuestionOptionValue(choice) == option {
					return Decision(&v1.QuestionDecision{Answers: []*v1.QuestionAnswer{{Selected: []string{option}}}}), nil
				}
			}
		}
	}
	return nil, ErrDecisionUnavailable
}

func QuestionOptionValue(option *v1.QuestionOption) string {
	if option.GetValue() != "" || option != nil && option.Value != nil {
		return option.GetValue()
	}
	return option.GetLabel()
}
