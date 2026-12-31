package ohmypi

import (
	"context"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOhMyPiCommandsConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunCommandsConformance(t, ompProvider{})
}

func TestOhMyPiAvailableCommandsUpdateAndMemoryOrdering(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{
		sink:        agent.NewProviderServices(sink),
		steerBridge: ompSteerBridge{Capability: "leapmux-omp-steer"},
	}

	a.observeAvailableCommands([]byte(`{
		"type": "available_commands_update",
		"commands": [
			{"name": "leapmux-omp-steer", "source": "extension"},
			{"name": "review", "description": "Review code", "source": "skill", "location": "project"},
			{"name": "plan", "description": "Toggle plan mode", "source": "builtin"}
		]
	}`))

	live, ready, rev := a.LiveCommands(context.Background())
	require.True(t, ready)
	assert.Equal(t, uint64(1), rev)
	require.Len(t, live, 2)
	assert.Equal(t, "review", live[0].Name)
	assert.Equal(t, "/skill:review ", live[0].LeadingText)
	assert.Equal(t, "plan", live[1].Name)
	assert.Len(t, sink.CommandUpdates(), 1)

	// Leading slash command keeps command at byte 0 and appends inert memory.
	formatted := a.formatInputContent(agent.Input{
		Text:   "/skill:review src/",
		Memory: agenttest.MemoryBlockForTest,
	})
	assert.True(t, strings.HasPrefix(formatted, "/skill:review src/\n\n"), "got %q", formatted)
	assert.Contains(t, formatted, "leapmux-memory")

	// Plain prose prepends inert memory as before.
	prose := a.formatInputContent(agent.Input{
		Text:   "fix the bug",
		Memory: agenttest.MemoryBlockForTest,
	})
	assert.True(t, strings.HasSuffix(prose, "\n\nfix the bug"), "got %q", prose)
}
