package antigravity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestAntigravityMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, deliver func(*Agent) error) []byte {
		a, _, requests := rpcTestAgent(t)
		require.NoError(t, deliver(a))
		messages := requests("SendUserCascadeMessage")
		require.Len(t, messages, 1)
		raw, err := json.Marshal(messages[0])
		require.NoError(t, err)
		return raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, func(a *Agent) error {
				feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
				_, err := a.SteerInput(request)
				return err
			})
		},
	})
}

// The language server stores no section, so every message of a session has the same one.
func TestAntigravityEveryMessageHasTheStartText(t *testing.T) {
	t.Parallel()
	a, _, requests := rpcTestAgent(t)
	sections := func() any {
		messages := requests("SendUserCascadeMessage")
		planner := messages[len(messages)-1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
		return planner["promptSectionCustomizationConfig"]
	}
	require.NoError(t, agenttest.SendInput(a, "first", nil))
	assert.Nil(t, sections())
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})

	a.memoryStartText = "The port is 4327."
	want := map[string]any{"appendPromptSections": []any{map[string]any{"title": "leapmux-memory", "content": "The port is 4327."}}}
	for range 2 {
		require.NoError(t, agenttest.SendInput(a, "next", nil))
		assert.Equal(t, want, sections())
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
		feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	}
}
