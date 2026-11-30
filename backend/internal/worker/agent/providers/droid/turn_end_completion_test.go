package droid

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()
	runTurn := func(endPayload string) func(t *testing.T) *agenttest.Sink {
		return func(t *testing.T) *agenttest.Sink {
			a, sink, _ := newSteerAgent(t)
			a.HandleOutput(droidAuditNotification(t, "main-session", []byte(`{"type":"droid_working_state_changed","newState":"thinking"}`)))
			a.HandleOutput(droidAuditNotification(t, "main-session", []byte(endPayload)))
			return sink
		}
	}

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run:  runTurn(`{"type":"agent_turn_completed","reason":"completed"}`),
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run:  runTurn(`{"type":"agent_turn_completed","reason":"cancelled"}`),
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run:  runTurn(`{"type":"agent_turn_completed","reason":"error"}`),
			Want: agent.MessageCompletionError,
		},
		{
			Name:           "cli-error",
			Run:            runTurn(`{"type":"error","message":"model connection failed"}`),
			Want:           "",
			WantAgentError: true,
		},
	})
}

func TestTurnEndCompletionOfAChildTurn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		reason string
		want   agent.MessageCompletion
	}{
		{name: "completed", reason: "completed", want: agent.MessageCompletionComplete},
		{name: "interrupted", reason: "cancelled", want: agent.MessageCompletionInterrupted},
		{name: "failed", reason: "error", want: agent.MessageCompletionError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, _ := newSteerAgent(t)
			a.HandleOutput([]byte(droidTaskCall))
			a.HandleOutput([]byte(droidChildAvailable))
			row, ok := sink.BackgroundTask("child-1")
			require.True(t, ok)

			a.HandleOutput(droidAuditNotification(t, "child-1", []byte(`{"type":"agent_turn_completed","reason":"`+tc.reason+`"}`)))
			child := sink.Child(row.ChildAgentID)
			require.NotNil(t, child)
			var turnEnds []agenttest.Message
			for _, msg := range child.Messages() {
				if msg.TurnEnd {
					turnEnds = append(turnEnds, msg)
				}
			}
			require.Len(t, turnEnds, 1)
			assert.Equal(t, tc.want, turnEnds[0].Completion)
		})
	}
}
