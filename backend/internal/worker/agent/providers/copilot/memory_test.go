package copilot

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestCopilotMemoryConformance(t *testing.T) {
	t.Parallel()
	for _, fleet := range []string{"false", "true"} {
		t.Run("fleet "+fleet, func(t *testing.T) {
			t.Parallel()
			raw := func(t *testing.T, h copilotRuntimeHarness) []byte {
				t.Helper()
				params, err := json.Marshal(h.lastParams(t))
				require.NoError(t, err)
				return params
			}
			agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
				Send: func(t *testing.T, input agent.Input) []byte {
					h := newCopilotFleetHarness(t, fleet, `{"started":true}`)
					_, err := h.agent.SendInput(input)
					require.NoError(t, err)
					return raw(t, h)
				},
				Steer: func(t *testing.T, request agent.SteerRequest) []byte {
					h := newCopilotFleetHarness(t, fleet, `{"started":true}`)
					h.agent.active = true
					_, err := h.agent.SteerInput(request)
					require.NoError(t, err)
					return raw(t, h)
				},
			})
		})
	}
}

func TestCopilotSessionConfig_TheMemory(t *testing.T) {
	t.Parallel()
	for _, resume := range []bool{false, true} {
		assert.Nil(t, newCopilotSessionConfig(agent.Options{}, "s", resume).SystemMessage)
		raw, err := json.Marshal(newCopilotSessionConfig(agent.Options{MemoryStartText: "The port is 4327."}, "s", resume))
		require.NoError(t, err)
		var config map[string]any
		require.NoError(t, json.Unmarshal(raw, &config))
		assert.Equal(t, map[string]any{"mode": "append", "content": "The port is 4327."}, config["systemMessage"])
	}
}

// Copilot 1.0.129 offers its tools store_memory and vote_memory with true, and leaves them out with
// false.
func TestCopilotSessionConfig_TheOwnMemory(t *testing.T) {
	t.Parallel()
	for _, resume := range []bool{false, true} {
		raw, err := json.Marshal(newCopilotSessionConfig(agent.Options{SharedMemory: true}, "s", resume).State)
		require.NoError(t, err)
		assert.JSONEq(t, `{"enableCrossSessionStore":true,"memory":{"enabled":false}}`, string(raw))
		raw, err = json.Marshal(newCopilotSessionConfig(agent.Options{}, "s", resume).State)
		require.NoError(t, err)
		assert.JSONEq(t, `{"enableCrossSessionStore":true}`, string(raw))
	}
}

// The contract of session.fleet.start refuses a member that it does not have.
func TestCopilotFleetHasNoDisplayPrompt(t *testing.T) {
	t.Parallel()
	for fleet, shown := range map[string]bool{"true": false, "false": true} {
		h := newCopilotFleetHarness(t, fleet, `{"started":true}`)
		_, err := h.agent.SendInput(agent.Input{Text: "Fix it.", Memory: agenttest.MemoryBlockForTest})
		require.NoError(t, err)
		_, has := h.lastParams(t)[copilotDisplayPrompt]
		assert.Equal(t, shown, has, "fleet "+fleet)
	}
}
