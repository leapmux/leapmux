package commandcode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestCommandCodeMemoryConformance(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, turnID, reply string, deliver func(*Agent) error) []byte {
		var sent json.RawMessage
		a := agentWithPeer(t, func(_ string, params json.RawMessage) agenttest.RPCReply {
			sent = params
			return agenttest.RPCReply{Result: json.RawMessage(reply)}
		})
		a.turnID = turnID
		require.NoError(t, deliver(a))
		return sent
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			return send(t, "", `{"turnId":"turn_1"}`, func(a *Agent) error { _, err := a.SendInput(input); return err })
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, "turn_1", `{"turnId":"turn_1","queued":1}`, func(a *Agent) error { _, err := a.SteerInput(request); return err })
		},
	})
	assert.Equal(t, agent.MemoryStartNative, Registration().Memory.StartText)
}
