package codebuddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				require.NoError(t, agenttest.SendInput(a, "Run the turn.", nil))
				a.HandleOutput([]byte(codebuddyResultFinished))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				require.NoError(t, agenttest.SendInput(a, "Run the turn.", nil))
				require.NoError(t, a.Interrupt(agent.StopContext{}))
				a.HandleOutput([]byte(codebuddyResultAbortedStreaming))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newOfflineAgent(t, sink)
				require.NoError(t, agenttest.SendInput(a, "Run the turn.", nil))
				a.HandleOutput([]byte(codebuddyResultFailed))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
	})
}

func TestTurnEndCompletionOfAChildTurn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		frame string
		want  agent.MessageCompletion
	}{
		{
			name:  "completed",
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"success","is_error":false}`,
			want:  agent.MessageCompletionComplete,
		},
		{
			name:  "interrupted",
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"success","is_error":false,"terminal_reason":"aborted_tools"}`,
			want:  agent.MessageCompletionInterrupted,
		},
		{
			name:  "failed",
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"error_during_execution","is_error":true,"errors":["boom"]}`,
			want:  agent.MessageCompletionError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newOfflineAgent(t, sink)
			a.HandleOutput([]byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"spawn-1","name":"Agent","input":{"description":"Probe child","prompt":"Inspect."}}]}}`))
			row, ok := sink.BackgroundTask("spawn-1")
			require.True(t, ok)

			a.HandleOutput([]byte(tc.frame))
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
