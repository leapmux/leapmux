package devin

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

func TestDevinMemoryConformance(t *testing.T) {
	t.Parallel()
	raw := func(t *testing.T, request peerRequest) []byte {
		t.Helper()
		params, err := json.Marshal(request.Params)
		require.NoError(t, err)
		return params
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			p := newDevinPeer(t, nil)
			_, err := p.agent.SendInput(input)
			require.NoError(t, err)
			return raw(t, p.await(acp.MethodSessionPrompt))
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			p := newDevinPeer(t, nil)
			p.prompt("Work.")
			_, err := p.agent.SteerInput(request)
			require.NoError(t, err)
			return raw(t, p.await(acp.MethodSessionPrompt))
		},
	})
}

// Devin takes the title of a session from the text of the first prompt.
func TestDevinMemoryIsAResource(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	_, err := p.agent.SendInput(agent.Input{Text: "Hi", Memory: "<leapmux-memory>x</leapmux-memory>"})
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"type": "resource", "resource": map[string]any{"uri": "leapmux:shared-memory", "mimeType": "text/markdown", "text": "<leapmux-memory>x</leapmux-memory>"}},
		map[string]any{"type": "text", "text": "Hi"},
	}, p.await(acp.MethodSessionPrompt).Params["prompt"])
}
