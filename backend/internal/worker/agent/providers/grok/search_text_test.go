package grok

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

func TestSearchText_RetryAndCompactionEdges(t *testing.T) {
	t.Parallel()

	// Rate-limited prefix normalizes to "Rate limited" and null/negative counters are ignored.
	rateLimited := agent.SearchText(grokProvider{}, agent.MessageContent{
		Original: []byte(`{"jsonrpc":"2.0","method":"_x.ai/session_notification","params":{"update":{"sessionUpdate":"retry_state","type":"retrying","attempt":null,"max_retries":-1,"reason":"API error (status 429 Too Many Requests): usage_pricing_required: buy credits"}}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID: "notification:0",
		Field:  agent.SearchFieldNotification,
		Text:   "API retry (Rate limited)",
	}}, rateLimited)

	// auto_compact_failed without an error detail still formats as "Compaction failed".
	compactNoErr := agent.SearchText(grokProvider{}, agent.MessageContent{
		Original: []byte(`{"jsonrpc":"2.0","method":"_x.ai/session_notification","params":{"update":{"sessionUpdate":"auto_compact_failed"}}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	assert.Equal(t, []agent.SearchPart{{
		PartID: "notification:0",
		Field:  agent.SearchFieldNotification,
		Text:   "Compaction failed",
	}}, compactNoErr)
}
