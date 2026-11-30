package cline

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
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
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
				return &r.sink.Sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
				_, ok := r.hub.waitCommand(commandRunAbort)
				require.True(t, ok)
				r.endRun(t, requestID, contracts.ClineRunReasonAborted)
				return &r.sink.Sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				r.endRun(t, requestID, contracts.ClineRunReasonError)
				return &r.sink.Sink
			},
		},
		{
			Name: "aborted-run",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				r.emit(contracts.ClineEventRunAborted, map[string]any{
					"reason": contracts.ClineRunReasonError,
					"result": map[string]any{"text": "done", "messages": []any{map[string]any{"role": "user"}}},
				})
				r.hub.reply(requestID, fakeReply{Payload: map[string]any{"result": map[string]any{"text": "done"}}})
				waitFor(t, func() bool { return !r.turnActive() }, "the run's end ends the turn")
				return &r.sink.Sink
			},
		},
		{
			Name: "failed-run-with-a-success-reason",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				r.emit(contracts.ClineEventRunFailed, map[string]any{
					"reason": contracts.ClineRunReasonMaxIterations,
					"result": map[string]any{"text": "done", "messages": []any{map[string]any{"role": "user"}}},
				})
				r.hub.reply(requestID, fakeReply{Payload: map[string]any{"result": map[string]any{"text": "done"}}})
				waitFor(t, func() bool { return !r.turnActive() }, "the run's end ends the turn")
				return &r.sink.Sink
			},
		},
		{
			Name: "process-exit",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.startTurn(t, "Hello.")
				r.feed(t, contracts.ClineEventToolStarted, map[string]any{
					"toolCallId": "tool-1",
					"toolName":   "read_file",
					"input":      map[string]any{"path": "a.go"},
				})
				r.feed(t, eventAssistantDelta, map[string]any{"text": "partial answer"})
				r.exit()
				_ = r.agent.Wait()
				_ = r.agent.Wait()
				return &r.sink.Sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				r.startTurn(t, "Hello.")
				r.feed(t, contracts.ClineEventToolStarted, map[string]any{
					"toolCallId": "tool-1",
					"toolName":   "read_file",
					"input":      map[string]any{"path": "a.go"},
				})
				r.feed(t, eventAssistantDelta, map[string]any{"text": "partial answer"})

				stopDone := make(chan struct{})
				waitDone := make(chan struct{})
				go func() {
					defer close(stopDone)
					r.agent.Stop()
				}()
				go func() {
					defer close(waitDone)
					_ = r.agent.Wait()
				}()

				deadline := time.After(30 * time.Second)
				select {
				case <-stopDone:
				case <-deadline:
					t.Fatal("Stop did not return within 30s")
				}
				select {
				case <-waitDone:
				case <-deadline:
					t.Fatal("Wait did not return within 30s")
				}
				return &r.sink.Sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				r := newRig(t)
				requestID := r.startTurn(t, "Hello.")
				r.endRun(t, requestID, contracts.ClineRunReasonCompleted)
				r.exit()
				_ = r.agent.Wait()
				return &r.sink.Sink
			},
		},
	})
}
