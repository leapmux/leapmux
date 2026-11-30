package letta

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := &Agent{sink: agent.NewProviderServices(sink)}
				a.HandleOutput([]byte(lettaLiveTurnFinished))
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := &Agent{sink: agent.NewProviderServices(sink)}
				a.HandleOutput([]byte(lettaLiveTurnFinishedCancelled))
				return sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := &Agent{sink: agent.NewProviderServices(sink)}
				a.HandleOutput([]byte(lettaLiveTurnFinishedError))
				return sink
			},
		},
	})
}
