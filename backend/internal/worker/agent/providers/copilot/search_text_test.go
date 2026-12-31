package copilot

import (
	"testing"

	"github.com/stretchr/testify/assert"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestSearchTextConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunSearchTextConformance(t, Registration())
}

func TestSearchText_ToolCompletedPrecedenceEdges(t *testing.T) {
	t.Parallel()

	// Message fallback when detailedContent and content are absent.
	msgFallback := agent.SearchText(copilotProvider{}, agent.MessageContent{
		Original: []byte(`{"method":"session.event","params":{"event":{"type":"tool.execution_complete","data":{"toolCallId":"cp-3","success":true,"result":{"message":"fallback message"}}}}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID: "tool_output:0",
		Field:  agent.SearchFieldToolOutput,
		Text:   "fallback message",
		SpanID: "cp-3",
	}}, msgFallback)

	// Interrupted completion prefers result as tool_output rather than error.
	interrupted := agent.SearchText(copilotProvider{}, agent.MessageContent{
		Original: []byte(`{"method":"session.event","params":{"event":{"type":"tool.execution_complete","data":{"toolCallId":"cp-4","success":false,"result":{"content":"partial before stop"},"error":{"code":"interrupted","message":"aborted"}}}}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID: "tool_output:0",
		Field:  agent.SearchFieldToolOutput,
		Text:   "partial before stop",
		SpanID: "cp-4",
	}}, interrupted)
}
