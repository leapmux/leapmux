package devin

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

func TestSearchText_AgentNotificationEdges(t *testing.T) {
	t.Parallel()

	titleOnly := agent.SearchText(devinProvider{}, agent.MessageContent{
		Original: []byte(`{"jsonrpc":"2.0","method":"_cognition.ai/agentNotification","params":{"title":"Quota warning","body":"  "}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID: "notification:0",
		Field:  agent.SearchFieldNotification,
		Text:   "Quota warning",
	}}, titleOnly)

	empty := agent.SearchText(devinProvider{}, agent.MessageContent{
		Original: []byte(`{"jsonrpc":"2.0","method":"_cognition.ai/agentNotification","params":{"title":" ","body":""}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Empty(t, empty)
}
