package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestRequestedPlanReadsThePlanOfTheRequestAlone(t *testing.T) {
	t.Parallel()
	planPrompt := func(text string) *leapmuxv1.ControlPrompt {
		return &leapmuxv1.ControlPrompt{Kind: &leapmuxv1.ControlPrompt_Plan{Plan: &leapmuxv1.PlanPrompt{Text: text}}}
	}
	for name, tc := range map[string]struct {
		prompt *leapmuxv1.ControlPrompt
		stated string
		want   string
		asks   bool
	}{
		"the payload states the plan":           {planPrompt("# Payload"), "", "# Payload", true},
		"the plan that the prompt shows wins":   {planPrompt("# Payload"), "# Beside", "# Payload", true},
		"the provider states it beside":         {planPrompt(""), "# Beside", "# Beside", true},
		"nobody could get the plan":             {planPrompt(""), "", "", true},
		"a request that asks for no plan":       {GenericPermissionPrompt(), "# Beside", "", false},
		"a request that no provider could read": {nil, "# Beside", "", false},
	} {
		plan, asks := RequestedPlan(tc.prompt, ControlRequest{Plan: tc.stated})
		assert.Equal(t, tc.want, plan, name)
		assert.Equal(t, tc.asks, asks, name)
	}
}
