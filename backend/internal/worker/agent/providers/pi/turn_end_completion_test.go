package pi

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
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newPiAgentWithSink(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"agent_start"}`))
				a.HandleOutput([]byte(`{"type":"agent_end","willRetry":false,"messages":[{"role":"assistant","stopReason":"stop"}]}`))
				a.HandleOutput([]byte(`{"type":"agent_settled"}`))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newPiAgentWithSink(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"agent_start"}`))
				a.HandleOutput([]byte(`{"type":"agent_end","willRetry":false,"messages":[{"role":"assistant","stopReason":"aborted"}]}`))
				a.HandleOutput([]byte(`{"type":"agent_settled"}`))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newPiAgentWithSink(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"agent_start"}`))
				a.HandleOutput([]byte(`{"type":"agent_end","willRetry":false,"messages":[{"role":"assistant","stopReason":"error","errorMessage":"rate limited"}]}`))
				a.HandleOutput([]byte(`{"type":"agent_settled"}`))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
		{
			Name: "process-exit-after-agent-end",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newPiAgentWithSink(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"agent_start"}`))
				a.HandleOutput([]byte(`{"type":"agent_end","willRetry":false,"messages":[{"role":"assistant","stopReason":"stop"}]}`))
				a.SimulateExitForTest()
				_ = a.Wait()
				_ = a.Wait()
				return sink
			},
			Want: agent.MessageCompletionError,
		},
	})
}
