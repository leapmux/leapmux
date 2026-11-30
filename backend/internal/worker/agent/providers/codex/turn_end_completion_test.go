package codex

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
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
				a := newCodexAgentWithSink(agent.NewProviderServices(sink))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-1"}}}`)))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-1","status":"completed"}}}`)))
				return sink
			},
			Want: agent.MessageCompletionComplete,
		},
		{
			Name: "interrupted",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newCodexAgentWithSink(agent.NewProviderServices(sink))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-2"}}}`)))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-2","status":"interrupted"}}}`)))
				return sink
			},
			Want: agent.MessageCompletionInterrupted,
		},
		{
			Name: "failed",
			Run: func(t *testing.T) *agenttest.Sink {
				sink := &agenttest.Sink{}
				a := newCodexAgentWithSink(agent.NewProviderServices(sink))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"main-thread","turn":{"id":"turn-3"}}}`)))
				handleCodexOutput(a, providerkit.ParseLine([]byte(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"main-thread","turn":{"id":"turn-3","status":"failed","error":{"message":"boom"}}}}`)))
				return sink
			},
			Want: agent.MessageCompletionError,
		},
	})
}

func TestTurnEndCompletionOfAChildTurn(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		status string
		want   agent.MessageCompletion
	}{
		{name: "completed", status: "completed", want: agent.MessageCompletionComplete},
		{name: "interrupted", status: "interrupted", want: agent.MessageCompletionInterrupted},
		{name: "failed", status: "failed", want: agent.MessageCompletionError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			a := newCodexAgentWithSink(agent.NewProviderServices(sink))
			handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"item/started","params":{"threadId":"main-thread","turnId":"root-turn","item":{"type":"subAgentActivity","id":"call-spawn","kind":"started","agentThreadId":"child-thread","agentPath":"/root/probe_child"}}}`)))
			handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/started","params":{"threadId":"child-thread","turn":{"id":"child-turn"}}}`)))
			handleCodexOutput(a, providerkit.ParseLine([]byte(`{"method":"turn/completed","params":{"threadId":"child-thread","turn":{"id":"child-turn","status":"`+tc.status+`"}}}`)))

			child := sink.Child("child-of-call-spawn")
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
