package copilot

import (
	"testing"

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
				a, sink := newNativeCopilotForEvents(t)
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "turn-1"}))
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := newNativeCopilotForEvents(t)
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "turn-1"}))
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{"aborted": true}))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := newNativeCopilotForEvents(t)
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventAssistantTurnStart, map[string]any{"turnId": "turn-1"}))
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionError, map[string]any{"message": "rate limit exceeded"}))
				a.HandleOutput(nativeCopilotEvent(t, "", contracts.CopilotEventSessionIdle, map[string]any{}))
				return sink
			},
			Want:           agent.MessageCompletionComplete,
			WantAgentError: true,
		},
	})
}
