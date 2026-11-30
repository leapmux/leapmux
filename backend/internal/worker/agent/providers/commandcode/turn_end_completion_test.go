package commandcode

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func newTurnEndExitAgent(t *testing.T) (*Agent, *agenttest.Sink, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	processDone := make(chan struct{})
	outputDone := make(chan struct{})
	var exitOnce sync.Once
	exit := func() {
		exitOnce.Do(func() {
			close(processDone)
		})
	}
	sink := &agenttest.Sink{}
	a := &Agent{
		JSONRPCProcess: providerkit.JSONRPCProcess{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
				AgentID:      "command-code-turn-end",
				ProviderName: "Command Code",
				Ctx:          ctx,
				Cancel:       cancel,
				Stdin:        agenttest.OnCloseStdin(io.Discard, exit),
				ProcessDone:  processDone,
			}),
		},
		sink:           agent.NewModelProgressResetSink(agent.NewProviderServices(sink)),
		clock:          quartz.NewReal(),
		outputDone:     outputDone,
		sessionID:      "native-session",
		model:          "native-model",
		permissionMode: "default",
		children:       make(map[string]*childState),
		replyProcessID: id.Generate(),
	}
	a.replies = providerkit.NativeReplyLedger{
		RequireStart:  true,
		DurableTurnID: a.commandCodeDurableTurnID,
		Provider:      "Command Code",
		AgentID:       a.AgentID(),
	}
	go func() {
		defer close(a.outputDone)
		<-processDone
		a.finishStream()
	}()
	t.Cleanup(func() {
		a.Stop()
		cancel()
	})
	return a, sink, exit
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("turn_1")
				feedEvent(t, a, map[string]any{"type": "message_end", "content": []map[string]string{{"type": "text", "text": "done"}}})
				feedMethod(t, a, contracts.CommandCodeMethodTurnCompleted, map[string]any{"turnId": "turn_1", "stopReason": "end_turn"})
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("turn_1")
				feedMethod(t, a, contracts.CommandCodeMethodTurnCompleted, map[string]any{"turnId": "turn_1", "stopReason": "interrupted"})
				return sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("turn_1")
				feedMethod(t, a, contracts.CommandCodeMethodTurnCompleted, map[string]any{
					"turnId":     "turn_1",
					"stopReason": "run_error",
					"error":      map[string]any{"message": "provider error"},
				})
				return sink
			},
		},
		{
			Name: "process-exit",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndExitAgent(t)
				a.startTurn("turn_1")
				feedEvent(t, a, map[string]any{
					"type":       "tool_queued",
					"toolCallId": "call-1",
					"toolName":   "shell_command",
					"input":      map[string]string{"command": "sleep 30"},
				})
				feedEvent(t, a, map[string]any{"type": "text_delta", "delta": "partial answer"})
				exit()
				_ = a.Wait()
				_ = a.Wait()
				return sink
			},
		},
		{
			Name: "process-stop",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndExitAgent(t)
				a.startTurn("turn_1")
				feedEvent(t, a, map[string]any{
					"type":       "tool_queued",
					"toolCallId": "call-1",
					"toolName":   "shell_command",
					"input":      map[string]string{"command": "sleep 30"},
				})
				feedEvent(t, a, map[string]any{"type": "text_delta", "delta": "partial answer"})

				stopDone := make(chan struct{})
				waitDone := make(chan struct{})
				go func() {
					defer close(stopDone)
					a.Stop()
				}()
				go func() {
					defer close(waitDone)
					_ = a.Wait()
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
				return sink
			},
		},
		{
			Name: "process-exit-after-completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndExitAgent(t)
				a.startTurn("turn_1")
				feedEvent(t, a, map[string]any{"type": "message_end", "content": []map[string]string{{"type": "text", "text": "done"}}})
				feedMethod(t, a, contracts.CommandCodeMethodTurnCompleted, map[string]any{"turnId": "turn_1", "stopReason": "end_turn"})
				exit()
				_ = a.Wait()
				return sink
			},
		},
	})
}

func TestErrorNotificationsStampAgentErrorLandmark(t *testing.T) {
	t.Parallel()
	a, sink := testAgent(t)
	a.startTurn("turn_1")
	feedEvent(t, a, map[string]any{"type": contracts.CommandCodeEventRunError, "message": "model failed"})
	feedMethod(t, a, methodProtocolError, map[string]any{"message": "bad frame"})

	agentErrors := 0
	for _, note := range sink.PersistedNotifications() {
		if note.LandmarkKind == leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR {
			agentErrors++
		}
	}
	require.Equal(t, 2, agentErrors, "expected both run_error and protocol_error notifications to carry LANDMARK_KIND_AGENT_ERROR")
}
