package kiro

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTurnEndKiroAgent(t *testing.T) (*Agent, *agenttest.Sink, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	a := &Agent{}
	var exitOnce func()
	stdin := agenttest.OnCloseStdin(io.Discard, func() { exitOnce() })
	a.AttachPeerForTest(ctx, cancel, stdin, "test-agent", kiroTestSession)
	exitOnce = sync.OnceFunc(a.SimulateExitForTest)

	sink := &agenttest.Sink{}
	a.SetSinkForTest(agent.NewProviderServices(sink))
	a.WireTurnActiveForTest()
	*a.HooksForTest() = a.configure(agent.Options{})
	return a, sink, exitOnce
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(turnStart(t))
				a.HandleOutput(messageChunk(t, "Done.", replay("answer-1")))
				a.HandleOutput(turnEnd(t, "end_turn"))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(turnStart(t))
				a.HandleOutput(messageChunk(t, "Partial.", replay("answer-1")))
				a.HandleOutput(turnEnd(t, "cancelled"))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"cancelled"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				return sink
			},
		},
		{
			Name:           "failed",
			Want:           agent.MessageCompletionError,
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(turnStart(t))
				a.HandleOutput(turnEnd(t, kiroStopError))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"model failed"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				return sink
			},
		},
		{
			Name:           "process-exit",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(sessionUpdate(t, kiroTestSession, map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "tool-exit",
					"title":         "Run",
					"kind":          "execute",
					"status":        "in_progress",
				}))
				a.HandleOutput(messageChunk(t, "partial answer", replay("answer-1")))
				exit()
				require.NoError(t, a.Wait())
				require.NoError(t, a.Wait())
				return sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(sessionUpdate(t, kiroTestSession, map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "tool-stop",
					"title":         "Run",
					"kind":          "execute",
					"status":        "in_progress",
				}))
				a.HandleOutput(messageChunk(t, "partial answer", replay("answer-1")))
				stopDone := make(chan struct{})
				waitDone := make(chan error, 1)
				go func() {
					a.Stop()
					close(stopDone)
				}()
				go func() {
					waitDone <- a.Wait()
				}()
				ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
				defer cancel()
				select {
				case <-stopDone:
				case <-ctx.Done():
					t.Fatal("Kiro Stop did not finish")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal("Kiro Wait did not finish")
				}
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(turnStart(t))
				a.HandleOutput(messageChunk(t, "Done.", replay("answer-1")))
				a.HandleOutput(turnEnd(t, "end_turn"))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				exit()
				require.NoError(t, a.Wait())
				return sink
			},
		},
		{
			Name: "agent-turn-interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				// Omit messageId so startExecutionID stays empty and handleTurnEnd calls EndAgentTurn.
				a.HandleOutput(infoUpdate(t, map[string]any{"turnStart": true, "kind": kiroKindTurnStart}))
				require.True(t, a.AgentTurnActive())
				a.HandleOutput(sessionUpdate(t, kiroTestSession, map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "tool-agent-interrupt",
					"title":         "Run",
					"kind":          "execute",
					"status":        "in_progress",
					"_meta":         map[string]any{"kiro": agentInitiated},
				}))
				a.HandleOutput(infoUpdate(t, map[string]any{
					"turnEnd":    map[string]any{"stopReason": "cancelled"},
					"kind":       contracts.KiroKindTurnEnd,
					"stopReason": "cancelled",
				}))
				return sink
			},
			Check: func(t *testing.T, sink *agenttest.Sink) {
				var closed *agenttest.Message
				for i := range sink.Messages() {
					msg := sink.Messages()[i]
					if msg.SpanID == "tool-agent-interrupt" && msg.Closing {
						closed = &msg
						break
					}
				}
				require.NotNil(t, closed, "open tool must close when an agent-started turn ends with cancelled")
				assert.Equal(t, agent.MessageCompletionInterrupted, closed.Completion)
			},
		},
		{
			Name: "agent-turn-failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				a.HandleOutput(turnStart(t))
				require.True(t, a.AgentTurnActive())
				a.HandleOutput(messageChunk(t, "Partial.", agentInitiated))
				a.HandleOutput(turnEnd(t, kiroStopError))
				return sink
			},
		},
		{
			Name: "error-result",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndKiroAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"error"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				return sink
			},
		},
	})
}
