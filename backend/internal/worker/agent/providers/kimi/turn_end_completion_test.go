package kimi

import (
	"fmt"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	runTurn := func(outcome string) func(t *testing.T) *agenttest.Sink {
		return func(t *testing.T) *agenttest.Sink {
			sink := &agenttest.Sink{}
			a := newOfflineKimiAgent(t, sink)
			a.Mu.Lock()
			sessionID := a.sessionID
			a.Mu.Unlock()
			sink.UpdateSessionID(sessionID)

			a.HandleOutput(kimiConversationTestFrame(t, sessionID, kimiMainAgentID, kimiCompletionFixtureStart))
			a.HandleOutput(kimiConversationTestFrame(t, sessionID, kimiMainAgentID, fmt.Sprintf(
				`{"type":"turn.ended","turn":{"turn_id":"t0","ordinal":0,"kind":"agent","status":"ended","outcome":%q,"started_at":"2026-11-18T00:00:00Z","steps":[]}}`,
				outcome,
			)))
			awaitKimiTestOutput(t, a.sink)
			return sink
		}
	}

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run:  runTurn("completed"),
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run:  runTurn("interrupted"),
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run:  runTurn("failed"),
			Want: agent.MessageCompletionError,
		},
	})
}
