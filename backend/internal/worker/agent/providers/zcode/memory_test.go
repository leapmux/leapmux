package zcode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestZCodeMemoryConformance(t *testing.T) {
	t.Parallel()
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		BlockBehind: true,
		Send: func(t *testing.T, input agent.Input) []byte {
			a := newZCodeTestAgentWithStdin(t, agenttest.Nop(), &zcodeRecordedStdin{})
			var sent json.RawMessage
			zcodeRespondToRequestsForTest(t, a, func(request zcodeSentRequest) json.RawMessage {
				if request.Method == MethodSessionSend {
					sent = request.Params
				}
				return json.RawMessage(`{"sessionId":"sess-1","accepted":true,"stateRevision":0}`)
			})
			_, err := a.SendInput(input)
			require.NoError(t, err)
			return sent
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			a, _, stdin := newZCodeSteerAgent(t)
			answerZCodeCommand(t, a, stdin, zcodeCommandSendText, 1, zcodeAcceptedSteer("queue"))
			_, err := a.SteerInput(request)
			require.NoError(t, err)
			return zcodeSentCommandsOf(t, stdin, zcodeCommandSendText)[0].Payload
		},
	})
}
