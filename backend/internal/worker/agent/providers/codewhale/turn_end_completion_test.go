package codewhale

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	runTurn := func(end []byte) func(t *testing.T) *agenttest.Sink {
		return func(t *testing.T) *agenttest.Sink {
			sink := &agenttest.Sink{}
			a, _ := newTestAgentWith(t, nil, testAgentOptions{
				services: func(agent.ProviderServices) agent.ProviderServices {
					return agent.NewProviderServices(sink)
				},
			})
			a.HandleOutput(turnStartedEvent(1, testTurnID))
			a.HandleOutput(end)
			return sink
		}
	}

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run:  runTurn(turnCompletedEvent(2, testTurnID, contracts.CodewhaleTurnStatusCompleted)),
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run:  runTurn(turnCompletedEvent(2, testTurnID, contracts.CodewhaleTurnStatusInterrupted)),
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run:  runTurn(errorTurnEnd(2, testTurnID, "provider returned 500")),
			Want: agent.MessageCompletionError,
		},
	})
}

func TestErrorItemNotificationStampsAgentErrorLandmark(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{Plugin: Registration().Plugin}
	a, _ := newTestAgentWith(t, nil, testAgentOptions{
		services: func(agent.ProviderServices) agent.ProviderServices {
			return agent.NewProviderServices(sink)
		},
	})
	// An error item without a turn ID cannot be merged into a turn divider, so it persists directly
	// as a notification carrying LANDMARK_KIND_AGENT_ERROR.
	a.HandleOutput([]byte(`{"event":"item.completed","seq":1,"payload":{"item":{"id":"err-1","kind":"error","summary":"upstream error"}}}`))
	found := false
	for _, note := range sink.PersistedNotifications() {
		if note.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR {
			found = true
			break
		}
	}
	require.True(t, found, "expected native error notification to carry LANDMARK_KIND_AGENT_ERROR")
}
