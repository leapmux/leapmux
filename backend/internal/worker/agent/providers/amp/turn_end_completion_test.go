package amp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, textLine("done", stopReasonEndTurn))
				return &h.sink.Sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				require.NoError(t, h.agent.Interrupt(agent.StopContext{}))
				h.feed(fp, errorResult(interruptedMessage))
				fp.exit()
				fp.awaitHandled(t)
				return &h.sink.Sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, errorResult("provider error"))
				return &h.sink.Sink
			},
		},
		{
			Name: "error-during-execution",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, `{"type":"result","subtype":"error_during_execution","duration_ms":5,"is_error":false,"num_turns":0,"error":"execution failed","session_id":"T-1"}`)
				return &h.sink.Sink
			},
		},
		{
			Name: "process-exit",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, assistantLine(`[`+toolUseBlock("TU-1", "shell_command", `{"command":"sleep 40"}`)+`]`, "tool_use"))
				fp.exit()
				fp.awaitHandled(t)
				h.agent.Stop()
				require.NoError(t, h.agent.Wait())
				require.NoError(t, h.agent.Wait())
				return &h.sink.Sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, assistantLine(`[`+toolUseBlock("TU-1", "shell_command", `{"command":"sleep 40"}`)+`]`, "tool_use"))

				stopDone := make(chan struct{})
				waitDone := make(chan error, 1)
				go func() {
					defer close(stopDone)
					h.agent.Stop()
				}()
				go func() {
					waitDone <- h.agent.Wait()
				}()

				deadline := time.After(30 * time.Second)
				select {
				case <-stopDone:
				case <-deadline:
					t.Fatal("Stop did not return within 30s")
				}
				select {
				case err := <-waitDone:
					require.NoError(t, err)
				case <-deadline:
					t.Fatal("Wait did not return within 30s")
				}
				return &h.sink.Sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				h := newHarness(t)
				fp := h.send("go")
				h.feed(fp, initLine(testCreatedThreadID))
				h.feed(fp, textLine("done", stopReasonEndTurn))
				h.feed(fp, `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"done","session_id":"T-1"}`)
				fp.exit()
				fp.awaitHandled(t)
				h.agent.Stop()
				require.NoError(t, h.agent.Wait())
				return &h.sink.Sink
			},
		},
	})
}
