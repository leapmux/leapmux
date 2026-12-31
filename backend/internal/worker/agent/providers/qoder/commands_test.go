package qoder

import (
	"context"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQoderCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, qoderProvider{})
}

func TestQoderInitAndCommandsChangedFilterDialogBuiltins(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}

	a.handleSystem([]byte(`{
		"type": "system",
		"subtype": "init",
		"session_id": "sess-1",
		"slash_commands": ["review", "login", "vim", "compact"]
	}`))

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 2)
	assert.Equal(t, "review", live[0].Name)
	assert.Equal(t, "compact", live[1].Name)
	assert.Len(t, sink.CommandUpdates(), 1)

	assert.False(t, qoderDropsFrame("system", qoderSubtypeCommandsChanged))
	a.handleSystem([]byte(`{
		"type": "system",
		"subtype": "commands_changed",
		"commands": [
			{"name": "deploy", "description": "Deploy service", "source": "project"},
			{"name": "theme", "description": "Pick theme", "source": "builtin"}
		]
	}`))
	live, ready, rev = a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(2), rev)
	require.Len(t, live, 1)
	assert.Equal(t, "deploy", live[0].Name)
	assert.Len(t, sink.CommandUpdates(), 2)
}
