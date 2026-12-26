package grok

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

func TestGrokMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, active bool, method string, deliver func(*Agent) error) []byte {
		a, _, requests := newGrokAgent(t, agent.Options{}, nil)
		a.SetPromptActiveForTest(active)
		require.NoError(t, deliver(a))
		syncPeer(t, a)
		sent := requestsFor(requests(), method)
		require.Len(t, sent, 1)
		raw, err := json.Marshal(sent[0].Params)
		require.NoError(t, err)
		return raw
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		ReadsReferences: true,
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, false, acp.MethodSessionPrompt, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, true, grokInterjectMethod, func(a *Agent) error { _, err := a.SteerInput(request); return err })
		},
	})
}
