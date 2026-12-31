package agent_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

type stubSearchProvider struct {
	agent.ProviderDefaults
	parts []agent.SearchPart
}

func (s stubSearchProvider) SearchText(agent.MessageContent) []agent.SearchPart {
	return s.parts
}

func TestSearchText_CapsGiantToolOutputAndStripsBase64(t *testing.T) {
	t.Parallel()

	head := "START_MARKER_" + strings.Repeat("가", 15000) // 45,000+ bytes (UTF-8 3-byte runes)
	mid := "data:image/png;base64," + strings.Repeat("AbCd0123", 100) + " " + strings.Repeat("x", 30000)
	tail := strings.Repeat("나", 12000) + "_END_MARKER"
	provider := stubSearchProvider{
		parts: []agent.SearchPart{{
			Field:    agent.SearchFieldToolOutput,
			Text:     head + "\n" + mid + "\n" + tail,
			ToolKind: contracts.ToolKindExecute,
		}},
	}

	got := agent.SearchText(provider, agent.MessageContent{Original: []byte(`{"type":"tool"}`)}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.Len(t, got, 1)
	assert.True(t, got[0].Truncated)
	assert.NotContains(t, got[0].Text, "data:image/png;base64,")
	assert.Contains(t, got[0].Text, "START_MARKER_")
	assert.Contains(t, got[0].Text, "_END_MARKER")
	assert.Contains(t, got[0].Text, "\n…\n")
	assert.LessOrEqual(t, len(got[0].Text), contracts.SearchMaxToolOutputIndexBytes+len("\n…\n"))
}

func TestSearchText_ExtractsSharedEnvelopes(t *testing.T) {
	t.Parallel()

	// Artifact publication on MESSAGE_SOURCE_LEAPMUX.
	artParts := agent.SearchText(agent.ProviderDefaults{}, agent.MessageContent{
		Original: []byte(`{"artifactPublication":{"title":"Design Doc","summary":"Search architecture","fileName":"design.md"}}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX)
	require.Len(t, artParts, 1)
	assert.Equal(t, agent.SearchFieldNotification, artParts[0].Field)
	assert.Contains(t, artParts[0].Text, "Design Doc")
	assert.Contains(t, artParts[0].Text, "Search architecture")

	// Notification thread error entry.
	notifParts := agent.SearchText(agent.ProviderDefaults{}, agent.MessageContent{
		Original: []byte(`{"type":"notification_thread","messages":[{"type":"error","message":"rate limit exceeded"}]}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.Len(t, notifParts, 1)
	assert.Equal(t, agent.SearchFieldError, notifParts[0].Field)
	assert.Equal(t, "rate limit exceeded", notifParts[0].Text)

	// Plan execution user message.
	planParts := agent.SearchText(agent.ProviderDefaults{}, agent.MessageContent{
		Original: []byte(`{"content":"Execute approved plan","planExecution":true}`),
	}, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER)
	require.Len(t, planParts, 1)
	assert.Equal(t, agent.SearchFieldPlan, planParts[0].Field)
	assert.Equal(t, "Execute approved plan", planParts[0].Text)
}
