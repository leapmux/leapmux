package acp

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTurnEndACPBase(t *testing.T) (*Base, *agenttest.Sink, func()) {
	t.Helper()
	var exitOnce func()
	stdin := agenttest.OnCloseStdin(io.Discard, func() { exitOnce() })
	b, sink := newACPTurnBase(t, stdin)
	exitOnce = sync.OnceFunc(b.SimulateExitForTest)
	return b, sink, exitOnce
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, _ := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
				b.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				acptest.WaitPromptIdle(t, b)
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, _ := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Partial."))
				b.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"cancelled"}`)}),
				))
				acptest.WaitPromptIdle(t, b)
				return sink
			},
		},
		{
			Name:           "failed",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, _ := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"prompt failed"}`)}),
				))
				acptest.WaitPromptIdle(t, b)
				return sink
			},
		},
		{
			Name:           "process-exit",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, exit := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleOutput(toolCallFrame(`{"sessionUpdate":"tool_call","toolCallId":"tool-exit","title":"Run","kind":"execute","status":"in_progress"}`))
				b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
				exit()
				require.NoError(t, b.Wait())
				require.NoError(t, b.Wait())
				return sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, _ := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleOutput(toolCallFrame(`{"sessionUpdate":"tool_call","toolCallId":"tool-stop","title":"Run","kind":"execute","status":"in_progress"}`))
				b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
				stopDone := make(chan struct{})
				waitDone := make(chan error, 1)
				go func() {
					b.Stop()
					close(stopDone)
				}()
				go func() {
					waitDone <- b.Wait()
				}()
				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				select {
				case <-stopDone:
				case <-ctx.Done():
					t.Fatal("ACP Stop did not finish")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal("ACP Wait did not finish")
				}
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				b, sink, exit := newTurnEndACPBase(t)
				require.NoError(t, agenttest.SendInput(b, "hello", nil))
				b.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
				b.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				acptest.WaitPromptIdle(t, b)
				exit()
				require.NoError(t, b.Wait())
				return sink
			},
		},
	})
}

func TestTurnEndCompletionUsesTheHookFirst(t *testing.T) {
	t.Parallel()
	b, sink, _ := newTurnEndACPBase(t)
	b.hooks.TurnEndCompletion = func(frame json.RawMessage) agent.MessageCompletion {
		var body struct {
			Custom string `json:"custom"`
		}
		if json.Unmarshal(frame, &body) == nil && body.Custom == "boom" {
			return agent.MessageCompletionError
		}
		return ""
	}

	b.persistPromptResponseTo(b.sink, agent.MessageContent{Original: []byte(`{"custom":"boom"}`)}, 0, "session-1", false)
	b.persistPromptResponseTo(b.sink, agent.MessageContent{Original: []byte(`{"stopReason":"cancelled"}`)}, 0, "session-1", false)
	b.persistPromptResponseTo(b.sink, agent.MessageContent{Original: []byte(`{"stopReason":"end_turn"}`)}, 0, "session-1", false)

	rows := sink.Messages()
	require.Len(t, rows, 3)
	assert.Equal(t, agent.MessageCompletionError, rows[0].Completion)
	assert.Equal(t, agent.MessageCompletionInterrupted, rows[1].Completion)
	assert.Equal(t, agent.MessageCompletionComplete, rows[2].Completion)
}

func TestInterruptAnsweredWithANormalStopReasonIsInterrupted(t *testing.T) {
	t.Parallel()
	b, sink, _ := newTurnEndACPBase(t)
	require.NoError(t, agenttest.SendInput(b, "hello", nil))
	b.noteACPInterruptRequested()
	b.HandleJSONRPCResponseForTest(providerkit.ParseLine(
		agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
	))
	acptest.WaitPromptIdle(t, b)

	var turnEnds []agenttest.Message
	for _, msg := range sink.Messages() {
		if msg.TurnEnd {
			turnEnds = append(turnEnds, msg)
		}
	}
	require.Len(t, turnEnds, 1)
	assert.Equal(t, agent.MessageCompletionInterrupted, turnEnds[0].Completion)
}
