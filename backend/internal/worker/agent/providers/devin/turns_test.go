package devin

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

func TestDevinPromptEndsWithItsReplyAndNotWithTheStopNotification(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")

	p.text("All done.", map[string]any{devinMetaStreamingMessageID: "m1"})
	p.stopped("complete", "")
	assert.True(t, p.agent.PromptActive(), "the reply, and not the notification, ends a prompt of LeapMux's")
	assert.Empty(t, turnEnds(&p.sink.Sink))
	p.finish(prompt, "end_turn")

	assert.Equal(t, []string{"All done."}, p.texts())
	ends := turnEnds(&p.sink.Sink)
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionComplete, ends[0].Completion)
	assert.JSONEq(t, `{"stopReason":"end_turn"}`, string(ends[0].Content))
}

func TestDevinStartsATurnByItself(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)

	p.working()
	assert.True(t, p.agent.AgentTurnActive(), "the working state opens the turn")
	p.working()
	p.text("The subagent finished.", map[string]any{devinMetaStreamingMessageID: "m1"})
	p.stopped("complete", "")

	assert.False(t, p.agent.AgentTurnActive())
	assert.Equal(t, []string{"The subagent finished."}, p.texts())
	ends := turnEnds(&p.sink.Sink)
	require.Len(t, ends, 1)
	assert.Contains(t, string(ends[0].Content), contracts.DevinMethodAgentStopped, "the native line is the divider")
}

func TestDevinModelOutputOpensATurnWithoutAWorkingState(t *testing.T) {
	t.Parallel()
	for name, update := range map[string]map[string]any{
		"text":      {"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "x"}},
		"thought":   {"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "x"}},
		"tool call": toolCall("call_1", "read", map[string]any{"file_path": "/a"}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			p.update(update)
			assert.True(t, p.agent.AgentTurnActive())
		})
	}
}

// The state `working` also opens each turn of LeapMux's. It must open no second turn behind the prompt.
func TestDevinWorkingStateOfAPromptOpensNoAgentTurn(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")

	p.working()
	p.text("Hi.", nil)
	p.stopped("complete", "")
	p.finish(prompt, "end_turn")

	assert.False(t, p.agent.AgentTurnActive())
	assert.Len(t, turnEnds(&p.sink.Sink), 1)
}

func TestDevinStopOfAnIdleSessionWritesNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.stopped("cancelled", "")
	assert.Empty(t, p.sink.Messages())
	assert.Empty(t, p.sink.Notifications())
}

func TestDevinUnreadableStopKeepsTheTurn(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.working()
	p.notify(contracts.DevinMethodAgentStopped, map[string]any{"sessionId": devinTestSession, "cause": 7})
	assert.True(t, p.agent.AgentTurnActive())
	assert.Empty(t, turnEnds(&p.sink.Sink))
}

// A failed prompt shows the native cause in its divider, under the error of the reply.
func TestDevinFailedPromptEndsWithTheNativeLine(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")

	p.stopped("error", "")
	p.refuse(prompt, -32010, "the model is not available")
	p.idle()

	p.eventually(func() bool { return len(turnEnds(&p.sink.Sink)) == 1 }, "the turn end is stored")
	end := turnEnds(&p.sink.Sink)[0]
	assert.Equal(t, agent.MessageCompletionError, end.Completion)
	assert.Contains(t, string(end.Content), `"cause":"error"`)
	assert.NotEmpty(t, agenttest.AgentErrorTexts(p.sink.Notifications()), "the error of the reply stands above the divider")
}

// The native line of a failed prompt belongs to that prompt only.
func TestDevinFailedStopServesOnePrompt(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("hello")
	p.stopped("error", "")

	assert.NotEmpty(t, p.agent.handlePromptEnded(acp.PromptOutcome{Err: errors.New("failed")}).EndFrame)
	assert.Empty(t, p.agent.handlePromptEnded(acp.PromptOutcome{Err: errors.New("failed")}).EndFrame)

	p.stopped("error", "")
	assert.Empty(t, p.agent.handlePromptEnded(acp.PromptOutcome{}).EndFrame, "a successful reply needs no native line")
	p.stopped("error", "")
	assert.Empty(t, p.agent.handlePromptEnded(acp.PromptOutcome{Err: errors.New("failed"), Stopped: true}).EndFrame, "a stopped prompt ends as interrupted")
}

func TestDevinTurnOutcomes(t *testing.T) {
	t.Parallel()
	for cause, want := range map[string]leapmuxv1.AgentInputTurnOutcome{
		"complete":          leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
		"cancelled":         leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_INTERRUPTED,
		"error":             leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
		"permission_denied": leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
		"auth_required":     leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
		"output_truncated":  leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
		"empty_response":    leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
		"":                  leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_FAILED,
	} {
		assert.Equal(t, want, devinTurnOutcome(cause), cause)
	}
}

func TestDevinTurnEndCompletionReadsOnlyItsOwnLine(t *testing.T) {
	t.Parallel()
	assert.Empty(t, devinTurnEndCompletion([]byte(`{"stopReason":"end_turn"}`)), "the base reads the reply of a prompt")
	assert.Empty(t, devinTurnEndCompletion([]byte(`not JSON`)))
	assert.Empty(t, devinTurnEndCompletion(nil))
}

func TestDevinTurnEndCompletion(t *testing.T) {
	t.Parallel()
	outcome := func(run func(p *devinPeer)) func(t *testing.T) *agenttest.Sink {
		return func(t *testing.T) *agenttest.Sink {
			p, sink := newDevinPeer(t, nil), &agenttest.Sink{}
			p.recordTo(sink)
			run(p)
			p.eventually(func() bool { return len(turnEnds(sink)) == 1 }, "the turn end is stored")
			return sink
		}
	}
	prompt := func(stopReason string) func(t *testing.T) *agenttest.Sink {
		return outcome(func(p *devinPeer) { p.finish(p.prompt("hello"), stopReason) })
	}
	agentTurn := func(cause, message string) func(t *testing.T) *agenttest.Sink {
		return outcome(func(p *devinPeer) {
			p.working()
			p.text("partial", nil)
			p.stopped(cause, message)
		})
	}
	agenttest.AssertTurnEndCompletion(t, []agenttest.TurnEndOutcome{
		{Name: "completed", Run: prompt("end_turn"), Want: agent.MessageCompletionComplete},
		{Name: "interrupted", Run: prompt("cancelled"), Want: agent.MessageCompletionInterrupted},
		{Name: "failed", Run: outcome(func(p *devinPeer) {
			request := p.prompt("hello")
			p.stopped("error", "")
			p.refuse(request, -32010, "unavailable")
		}), Want: agent.MessageCompletionError, WantAgentError: true},
		{Name: "agent turn completed", Run: agentTurn("complete", ""), Want: agent.MessageCompletionComplete},
		{Name: "agent turn interrupted", Run: agentTurn("cancelled", ""), Want: agent.MessageCompletionInterrupted},
		{Name: "agent turn failed", Run: agentTurn("error", "the model is not available"), Want: agent.MessageCompletionError, WantAgentError: true},
	})
}
