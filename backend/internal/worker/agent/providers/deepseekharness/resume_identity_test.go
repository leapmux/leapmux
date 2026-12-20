package deepseekharness

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualResumeIdentity(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	a.resumeOutput = agent.NewResumeOutput("stored", "stored", nil, nil)
	calls := serveNativeReplies(t, a, map[string]map[string]any{
		"session/projections": {"ok": true, "value": nil},
		"session/create":      {"ok": true, "value": map[string]any{"sessionId": "stored"}},
	})
	_, err := a.createSession(t.Context(), "stored")
	assert.Error(t, err)
	require.Equal(t, []string{"session/projections"}, calls.methods())
}
