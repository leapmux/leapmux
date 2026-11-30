package qoder

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newGoalAgent(t)
				a.setTurnActive(true)
				a.HandleOutput([]byte(qoderSuccessResult))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newGoalAgent(t)
				a.setTurnActive(true)
				require.NoError(t, a.Interrupt(agent.StopContext{}))
				a.HandleOutput([]byte(qoderAbortedResult))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newGoalAgent(t)
				a.setTurnActive(true)
				a.HandleOutput([]byte(qoderAbortedResult))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
	})
}
