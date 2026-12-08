package gemini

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
	"github.com/stretchr/testify/require"
)

func newTurnEndGeminiAgent(t *testing.T) (*Agent, *agenttest.Sink, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	a := &Agent{}
	var exitOnce func()
	stdin := agenttest.OnCloseStdin(io.Discard, func() { exitOnce() })
	a.AttachPeerForTest(ctx, cancel, stdin, "test-agent", "session-1")
	exitOnce = sync.OnceFunc(a.SimulateExitForTest)

	sink := &agenttest.Sink{}
	sink.UpdateSessionID("session-1")
	services := agent.NewProviderServices(sink)
	opts := agent.Options{HomeDir: t.TempDir(), WorkingDir: t.TempDir()}
	hooks := a.configure(ctx, opts, services)
	if hooks.Sink != nil {
		a.SetSinkForTest(hooks.Sink)
		hooks.Sink = nil
	} else {
		a.SetSinkForTest(services)
	}
	a.WireTurnActiveForTest()
	*a.HooksForTest() = hooks
	return a, sink, exitOnce
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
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
				a, sink, _ := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Partial."))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"cancelled"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				return sink
			},
		},
		{
			Name:           "failed",
			Want:           "",
			WantAgentError: true,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"prompt failed"}`)}),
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
				a, sink, exit := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.SessionUpdate(t, "session-1", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"tool-exit","title":"Run","kind":"execute","status":"in_progress"}`)))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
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
				a, sink, _ := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.SessionUpdate(t, "session-1", json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"tool-stop","title":"Run","kind":"execute","status":"in_progress"}`)))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "partial answer"))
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
					t.Fatal("Gemini Stop did not finish")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-ctx.Done():
					t.Fatal("Gemini Wait did not finish")
				}
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndGeminiAgent(t)
				require.NoError(t, agenttest.SendInput(a, "hello", nil))
				a.HandleOutput(acptest.Chunk("session-1", "agent_message_chunk", "Done."))
				a.HandleJSONRPCResponseForTest(providerkit.ParseLine(
					agenttest.JSONRPCResponse(1, agenttest.RPCReply{Result: json.RawMessage(`{"stopReason":"end_turn"}`)}),
				))
				acptest.WaitPromptIdle(t, a)
				exit()
				require.NoError(t, a.Wait())
				return sink
			},
		},
	})
}
