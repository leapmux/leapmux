package ohmypi

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.emit(`{"type":"agent_start"}`)
				r.emit(`{"type":"agent_end","messages":[{"role":"assistant","stopReason":"stop"}]}`)
				return &r.sink.Sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.emit(`{"type":"agent_start"}`)
				r.emit(`{"type":"agent_end","messages":[{"role":"assistant","stopReason":"aborted"}]}`)
				return &r.sink.Sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.emit(`{"type":"agent_start"}`)
				r.emit(`{"type":"agent_end","messages":[{"role":"assistant","stopReason":"error","errorMessage":"boom"}]}`)
				return &r.sink.Sink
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
			frame: `{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"stop"}]}`,
			want:  agent.MessageCompletionComplete,
		},
		{
			name:  "interrupted",
			frame: `{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"aborted"}]}`,
			want:  agent.MessageCompletionInterrupted,
		},
		{
			name:  "failed",
			frame: `{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"error","errorMessage":"boom"}]}`,
			want:  agent.MessageCompletionError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.emit(frameTaskStart, frameStarted)
			child := r.sink.Child(subagentRow(t, r, "Probe").ChildAgentID)
			require.NotNil(t, child)
			r.emit(
				subagentEvent("Probe", `{"type":"agent_start"}`),
				subagentEvent("Probe", tc.frame),
			)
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
