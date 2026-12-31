package muse

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestMuseMemoryConformance(t *testing.T) {
	t.Parallel()
	const activeTurn = "active-turn"
	send := func(t *testing.T, deliver func(*Agent) error) []byte {
		a, _ := testAgent(t)
		var sent json.RawMessage
		a.SetStdinForTest(&museTestPeer{agent: a, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
			sent = raw
			var params struct {
				CommandID string `json:"commandId"`
			}
			require.NoError(t, json.Unmarshal(raw, &params))
			result, err := json.Marshal(turnResult{CommandID: params.CommandID, Status: "accepted", Disposition: museDispositionStarted, TurnID: activeTurn})
			require.NoError(t, err)
			return agenttest.RPCReply{Result: result}
		}})
		require.NoError(t, deliver(a))
		return sent
	}
	agenttest.RunMemoryConformance(t, agenttest.MemoryWire{
		Send: func(t *testing.T, input agent.Input) []byte {
			raw := send(t, func(a *Agent) error { _, err := a.SendInput(input); return err })
			var params map[string]any
			require.NoError(t, json.Unmarshal(raw, &params))
			if input.Memory == "" {
				assert.NotContains(t, params, "displayText")
			} else {
				assert.Equal(t, input.Text, params["displayText"], "Muse shows the words of the user only")
			}
			return raw
		},
		Steer: func(t *testing.T, request agent.SteerRequest) []byte {
			return send(t, func(a *Agent) error {
				a.startTurn("session", activeTurn)
				_, err := a.SteerInput(request)
				return err
			})
		},
	})
}

// A retry can have another block, and it is still the same input of the user.
func TestMuseInputIdentityIgnoresTheMemory(t *testing.T) {
	t.Parallel()
	a, _ := testAgent(t)
	var commands []string
	a.SetStdinForTest(&museTestPeer{agent: a, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
		var params struct {
			CommandID string `json:"commandId"`
		}
		require.NoError(t, json.Unmarshal(raw, &params))
		commands = append(commands, params.CommandID)
		if len(commands) == 1 {
			return agenttest.RPCReply{Result: json.RawMessage(`{"commandId":"another"}`)}
		}
		result, err := json.Marshal(turnResult{CommandID: params.CommandID, Status: "accepted", Disposition: museDispositionStarted, TurnID: "turn"})
		require.NoError(t, err)
		return agenttest.RPCReply{Result: result}
	}})
	_, err := a.SendInput(agent.Input{Text: "Fix it.", Memory: "<leapmux-memory>one</leapmux-memory>"})
	require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	_, err = a.SendInput(agent.Input{Text: "Fix it.", Memory: "<leapmux-memory>two</leapmux-memory>"})
	require.NoError(t, err)
	require.Len(t, commands, 2)
	assert.Equal(t, commands[0], commands[1])
}

// Muse answers a command ID that it knows with the first result, and it refuses another payload under
// this ID. The Worker gives a retry the present block. So the retry repeats the bytes of the first
// delivery, and it says that the program did not get the present block.
func TestMuseRetryRepeatsTheFirstBlock(t *testing.T) {
	t.Parallel()
	const one, two = "<leapmux-memory>one</leapmux-memory>", "<leapmux-memory>two</leapmux-memory>"
	for second, without := range map[string]bool{one: false, two: true, "": true} {
		t.Run("then "+second, func(t *testing.T) {
			t.Parallel()
			a, _ := testAgent(t)
			known := map[string]string{}
			calls := 0
			a.SetStdinForTest(&museTestPeer{agent: a, reply: func(_ string, raw json.RawMessage) agenttest.RPCReply {
				var params map[string]any
				if err := json.Unmarshal(raw, &params); err != nil {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32700,"message":"parse"}`)}
				}
				id := params["commandId"].(string)
				delete(params, "commandId")
				payload, _ := json.Marshal(params)
				if before, ok := known[id]; ok && before != string(payload) {
					return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32030,"message":"commandIdConflict"}`)}
				}
				known[id] = string(payload)
				if calls++; calls == 1 {
					return agenttest.RPCReply{Result: json.RawMessage(`{}`)} // The answer got lost.
				}
				result, _ := json.Marshal(turnResult{CommandID: id, Status: "accepted", Disposition: museDispositionQueued, TurnID: "turn"})
				return agenttest.RPCReply{Result: result}
			}})
			_, err := a.SendInput(agent.Input{Text: "Pay the invoice.", Memory: one})
			require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
			delivery, err := a.SendInput(agent.Input{Text: "Pay the invoice.", Memory: second})
			require.NoError(t, err)
			assert.Equal(t, without, delivery.Receipt.WithoutMemory)
			assert.Len(t, known, 1, "Muse reads the input once")
		})
	}
}
