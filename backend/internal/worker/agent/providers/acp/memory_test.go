package acp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// Each program on this base gets the memory in the text of its prompt, unless it states a block of
// its own (Hooks.MemoryBlock).
func TestACPMemoryConformance(t *testing.T) {
	t.Parallel()
	for name, block := range map[string]func(string) map[string]any{
		"in the text": nil,
		"in a block of its own": func(memory string) map[string]any {
			return map[string]any{"type": "resource", "resource": map[string]any{"text": memory}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			agenttest.RunMemoryConformance(t, agenttest.MemoryWire{Send: func(t *testing.T, input agent.Input) []byte {
				b, _ := newACPTurnBase(t, agenttest.NopStdin(nil))
				b.hooks.MemoryBlock = block
				_, blocks, err := b.preparePromptBlocks("session", input)
				require.NoError(t, err)
				raw, err := json.Marshal(blocks)
				require.NoError(t, err)
				return raw
			}})
		})
	}
}
