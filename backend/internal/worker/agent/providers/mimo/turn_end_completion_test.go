package mimo

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newSinkTestAgent(t)
				feed(a,
					statusEvent(t, contracts.MiMoStatusTypeBusy),
					statusEvent(t, contracts.MiMoStatusTypeIdle),
				)
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newSinkTestAgent(t)
				feed(a, statusEvent(t, contracts.MiMoStatusTypeBusy))
				require.NoError(t, a.Interrupt(agent.StopContext{}))
				feed(a,
					nativeAbortMarker(t, "session", ""),
					statusEvent(t, contracts.MiMoStatusTypeIdle),
				)
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newSinkTestAgent(t)
				feed(a,
					statusEvent(t, contracts.MiMoStatusTypeBusy),
					eventJSON(t, contracts.MiMoEventSessionError, map[string]any{
						"sessionID": testSessionID,
						"error":     map[string]any{"name": "APIError", "data": map[string]any{"message": "model request failed"}},
					}),
					statusEvent(t, contracts.MiMoStatusTypeIdle),
				)
				return sink
			},
			Want: agent.MessageCompletionError,
		},
	})
}
