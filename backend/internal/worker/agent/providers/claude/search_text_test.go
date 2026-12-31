package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestSearchTextConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunSearchTextConformance(t, Registration())
}

func TestSearchText_ExitPlanModeWithoutPlanKeepsToolCallPath(t *testing.T) {
	t.Parallel()

	got := agent.SearchText(claudeProvider{}, agent.MessageContent{
		Original: []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_empty_plan","name":"ExitPlanMode","input":{"plan":"   "}}]}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID:   "tool_call:0",
		Field:    agent.SearchFieldToolCall,
		Text:     "ExitPlanMode",
		ToolKind: contracts.ToolKindOther,
		SpanID:   "toolu_empty_plan",
	}}, got)
}
