package opencode

import (
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/require"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	runOutcome := func(t *testing.T, eventKind string, data map[string]any) *agenttest.Sink {
		t.Helper()
		rpc := openCodeTestRPC(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})
		a, sink := assemblyAgent(t, rpc)
		require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, "session.execution.started", map[string]any{"sessionID": "ses_1"})))
		require.NoError(t, a.acceptNativeEvent(t.Context(), assemblyEvent(t, eventKind, data)))
		return &sink.Sink
	}

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				return runOutcome(t, contracts.OpenCodeNativeEventExecutionSucceeded, map[string]any{"sessionID": "ses_1"})
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				return runOutcome(t, contracts.OpenCodeNativeEventExecutionInterrupted, map[string]any{"sessionID": "ses_1", "reason": "user"})
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				return runOutcome(t, contracts.OpenCodeNativeEventExecutionFailed, map[string]any{"sessionID": "ses_1"})
			},
		},
	})
}
