package muse

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func newTurnEndExitAgent(t *testing.T) (*Agent, *agenttest.Sink, func()) {
	t.Helper()
	sink := &agenttest.Sink{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var exitOnce sync.Once
	exit := func() {
		exitOnce.Do(func() { close(done) })
	}
	a := &Agent{
		dispatcher: &outputDispatcher{},
		connection: &connection{
			JSONRPCProcess: providerkit.JSONRPCProcess{
				Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
					AgentID:      "muse-turn-end",
					ProviderName: "Muse Code",
					Ctx:          ctx,
					Cancel:       cancel,
					Stdin:        agenttest.OnCloseStdin(io.Discard, exit),
					ProcessDone:  done,
				}),
			},
		},
		sink:      agent.NewProviderServices(sink),
		sessionID: "session",
		settings:  optionmap.Map{agent.OptionIDModel: "native"},
		sessions:  make(map[string]*sessionState),
	}
	a.sessions["session"] = &sessionState{
		sink:      a.sink,
		items:     make(map[string]*itemState),
		completed: make(map[string]turnCompletionState),
		log:       newNativeLog("session"),
	}
	t.Cleanup(func() {
		exit()
		a.Process.Stop()
		cancel()
	})
	return a, sink, exit
}

func feedOpenToolAndUnflushedText(t *testing.T, a *Agent, turnID string) {
	t.Helper()
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{
		SessionID: "session",
		Item: nativeItem{
			ID:       "tool-1",
			Kind:     contracts.MuseItemKindToolCall,
			Tool:     "bash",
			Revision: 1,
			Status:   contracts.MuseItemStatusInProgress,
			TurnID:   &turnID,
		},
	})
	feed(t, a, contracts.MuseMethodItemStarted, itemParams{
		SessionID: "session",
		Item: nativeItem{
			ID:       "msg-1",
			Kind:     contracts.MuseItemKindAgentMessage,
			Revision: 1,
			Status:   contracts.MuseItemStatusInProgress,
			TurnID:   &turnID,
		},
	})
	feed(t, a, contracts.MuseMethodItemDelta, map[string]any{
		"sessionId":  "session",
		"itemId":     "msg-1",
		"field":      "text",
		"delta":      "partial answer",
		"viewCursor": "cursor-1",
	})
}

func assertTurnEndWithoutFrameContent(t *testing.T, sink *agenttest.Sink) {
	t.Helper()
	var turnEnds []agenttest.Message
	for _, msg := range sink.Messages() {
		if msg.TurnEnd {
			turnEnds = append(turnEnds, msg)
		}
	}
	require.Len(t, turnEnds, 1)
	assert.JSONEq(t, string(agent.TurnEndWithoutFrame(agent.MessageCompletionFinished).Original), string(turnEnds[0].Content))
}

func TestTurnEndCompletion(t *testing.T) {
	t.Parallel()

	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{
			Name: "completed",
			Want: agent.MessageCompletionComplete,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("session", "turn-1")
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session",
					"turnId":    "turn-1",
					"terminal":  contracts.MuseTurnOutcomeCompleted,
				})
				return sink
			},
		},
		{
			Name: "interrupted",
			Want: agent.MessageCompletionInterrupted,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("session", "turn-1")
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session",
					"turnId":    "turn-1",
					"terminal":  contracts.MuseTurnOutcomeCancelled,
				})
				return sink
			},
		},
		{
			Name: "failed",
			Want: agent.MessageCompletionError,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("session", "turn-1")
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session",
					"turnId":    "turn-1",
					"terminal":  contracts.MuseTurnOutcomeFailed,
				})
				return sink
			},
		},
		{
			Name: "unknown-outcome",
			Want: agent.MessageCompletionFinished,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink := testAgent(t)
				a.startTurn("session", "turn-1")
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session",
					"turnId":    "turn-1",
					"terminal":  "future_outcome",
				})
				return sink
			},
		},
		{
			Name:  "process-exit",
			Want:  agent.MessageCompletionError,
			Check: assertTurnEndWithoutFrameContent,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, exit := newTurnEndExitAgent(t)
				a.startTurn("session", "turn-1")
				feedOpenToolAndUnflushedText(t, a, "turn-1")
				exit()
				_ = a.Wait()
				_ = a.Wait()
				return sink
			},
		},
		{
			Name:  "process-stop",
			Want:  agent.MessageCompletionInterrupted,
			Check: assertTurnEndWithoutFrameContent,
			Run: func(t *testing.T) *agenttest.Sink {
				a, sink, _ := newTurnEndExitAgent(t)
				a.startTurn("session", "turn-1")
				feedOpenToolAndUnflushedText(t, a, "turn-1")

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
				a.startTurn("session", "turn-1")
				feed(t, a, contracts.MuseMethodTurnCompleted, map[string]any{
					"sessionId": "session",
					"turnId":    "turn-1",
					"terminal":  contracts.MuseTurnOutcomeCompleted,
				})
				exit()
				_ = a.Wait()
				return sink
			},
		},
	})
}
