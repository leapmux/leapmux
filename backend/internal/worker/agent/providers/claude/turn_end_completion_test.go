package claude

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
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput([]byte(`{"type":"result","subtype":"success"}`))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.noteInterruptRequested()
				a.HandleOutput([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"api_error","result":"boom"}`))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
		{
			Name: "cancelled-subtype",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput([]byte(`{"type":"result","subtype":"cancelled"}`))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "aborted-terminal-reason",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"system","subtype":"session_state_changed","state":"running"}`))
				a.HandleOutput([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "result-not-current",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				sink.UpdateSessionID("s-1")
				services := agent.NewProviderServices(sink)
				a := newTestAgent(services)
				release := holdClaudeTranscript(t, services)
				a.HandleOutput([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"boom","session_id":"s-1"}`))
				a.HandleOutput([]byte(`{"type":"system","subtype":"init","session_id":"s-2"}`))
				require.Equal(t, "s-2", services.MessageSessionID())
				release()
				return sink
			},
			Want: agent.MessageCompletionError,
		},
		{
			Name: "child-result-after-stop",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
				a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","prompt":"Inspect."}`))
				a.SimulateExitForTest()
				a.Stop()
				a.HandleOutput([]byte(`{"type":"result","parent_tool_use_id":"spawn-1","subtype":"error_during_execution","is_error":true,"result":"boom"}`))
				return sink
			},
			Want: "",
			Check: func(t *testing.T, sink *agenttest.Sink) {
				child := sink.Child("child-of-spawn-1")
				require.NotNil(t, child, "expected child transcript for spawn-1")
				var turnEnds []agenttest.Message
				for _, msg := range child.Messages() {
					if msg.TurnEnd {
						turnEnds = append(turnEnds, msg)
					}
				}
				require.Len(t, turnEnds, 1, "expected 1 turn-end message in the child transcript")
				assert.Equal(t, agent.MessageCompletionError, turnEnds[0].Completion)
			},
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
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"success"}`,
			want:  agent.MessageCompletionComplete,
		},
		{
			name:  "interrupted",
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_tools"}`,
			want:  agent.MessageCompletionInterrupted,
		},
		{
			name:  "failed",
			frame: `{"type":"result","parent_tool_use_id":"spawn-1","subtype":"error_during_execution","is_error":true,"result":"boom"}`,
			want:  agent.MessageCompletionError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a, _ := newClaudeAgentWithStdin(agent.NewProviderServices(sink))
			a.HandleOutput([]byte(`{"type":"system","subtype":"task_started","task_id":"task-1","tool_use_id":"spawn-1","task_type":"local_agent","prompt":"Inspect."}`))
			a.HandleOutput([]byte(tc.frame))

			child := sink.Child("child-of-spawn-1")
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
