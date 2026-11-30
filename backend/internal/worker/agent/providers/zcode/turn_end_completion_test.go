package zcode

import (
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
				a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputId":"input-1"}`))
				a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"success","toolCallCount":1}`))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
				a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputId":"input-1"}`))
				a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"cancelled","toolCallCount":1}`))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
				a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputId":"input-1"}`))
				a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventTurnFailed, `{"error":{"type":"api_error","message":"boom"}}`))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
		{
			Name: "failed-result",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
				a.HandleOutput(zcodeTurnEventLine(t, 1, "turn-1", contracts.ZCodeEventTurnStarted, `{"turnNumber":1,"inputId":"input-1"}`))
				a.HandleOutput(zcodeTurnEventLine(t, 2, "turn-1", contracts.ZCodeEventTurnCompleted, `{"resultType":"error_max_turns"}`))
				return sink
			},
			Want: agent.MessageCompletionError,
			Check: func(t *testing.T, sink *agenttest.Sink) {
				var turnEnds []agenttest.Message
				for _, msg := range sink.Messages() {
					if msg.TurnEnd {
						turnEnds = append(turnEnds, msg)
					}
				}
				require.Len(t, turnEnds, 1, "expected 1 turn-end message")
				assert.Equal(t, leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED, turnEnds[0].InputTurnOutcome)
			},
		},
	})
}
