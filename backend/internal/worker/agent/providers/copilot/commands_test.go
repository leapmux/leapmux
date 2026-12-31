package copilot

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopilotCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, copilotProvider{})
}

func TestCopilotCommandsParsingAndDisappearedCommandRule(t *testing.T) {
	t.Parallel()

	entries := parseCopilotCommandsList(json.RawMessage(`{
		"commands": [
			{"name": "status", "description": "Show status", "allowDuringAgentExecution": true},
			{"name": "review", "description": "Review code", "allowDuringAgentExecution": false}
		]
	}`))
	require.Len(t, entries, 2)
	assert.True(t, entries[0].Steerable)
	assert.False(t, entries[1].Steerable)

	sink := &agenttest.Sink{}
	a := &Agent{
		sink: agent.NewProviderServices(sink),
	}
	invocable := map[string]agent.CommandEntry{
		"status": entries[0],
		"review": entries[1],
	}
	a.replaceLiveCommands(entries, invocable)

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 2)
	assert.Len(t, sink.CommandUpdates(), 1)

	// Non-steerable live command refuses steering.
	handled, _, err := a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/review src"}, true, 0)
	assert.True(t, handled)
	assert.ErrorIs(t, err, agent.ErrSteeringUnsupported)

	// Disappeared command fails cleanly under Option A instead of falling through as plain text.
	a.replaceLiveCommands([]agent.CommandEntry{entries[0]}, map[string]agent.CommandEntry{"status": entries[0]})
	handled, _, err = a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/review src"}, false, 1)
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer available")

	// Unrecognized prose/path passes through as plain text.
	handled, _, err = a.tryInvokeNativeCommand("sess-1", agent.Input{Text: "/etc/hosts"}, false, 1)
	assert.False(t, handled)
	assert.NoError(t, err)
}
