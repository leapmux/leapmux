package devin

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// steer sends one tracked steer and returns its request.
func (p *devinPeer) steer(content, attempt string, attachments ...*leapmuxv1.Attachment) peerRequest {
	p.t.Helper()
	require.NoError(p.t, agenttest.SteerInput(p.agent, agent.SteerRequest{
		InputID: "input-" + attempt, AttemptID: attempt, Content: content, Attachments: attachments,
	}))
	return p.await(acp.MethodSessionPrompt)
}

// steerID returns the message id that LeapMux gave a steer.
func (r peerRequest) steerID() string {
	messageID, _ := r.meta(devinMetaClientMessageID).(string)
	return messageID
}

// lastTextCompletion returns how the newest assistant text of the root transcript ended.
func (p *devinPeer) lastTextCompletion() (last agent.MessageCompletion) {
	for _, message := range p.sink.Messages() {
		if kind, _, completion, ok := agenttest.DecodeAssembledMessage(message.Content); ok && kind == agent.AssembledMessageKindText {
			last = completion
		}
	}
	return last
}

func (p *devinPeer) awaitSteerOutcome(attempt string, outcome agent.SteerOutcome) {
	p.t.Helper()
	p.eventually(func() bool {
		for _, resolution := range p.sink.SteerResolutions() {
			if resolution.AttemptID == attempt {
				return resolution.Outcome == outcome
			}
		}
		return false
	}, "the steer resolves")
}

func TestDevinSteerIsASecondPromptWithAnIDOfItsOwn(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("count to ten")

	image := &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}}
	first := p.steer("also mention bananas", "a1")
	second := p.steer("and this", "a2", image)

	assert.Equal(t, devinTestSession, first.Params["sessionId"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "also mention bananas"}}, first.Params["prompt"])
	require.Len(t, second.Params["prompt"], 2)
	assert.Equal(t, "image", second.Params["prompt"].([]any)[1].(map[string]any)["type"])
	// Devin replaces an id that is no UUID with one of its own, and the echo would then match no steer.
	for _, request := range []peerRequest{first, second} {
		_, err := uuid.Parse(request.steerID())
		assert.NoError(t, err)
	}
	assert.NotEqual(t, first.steerID(), second.steerID())
	p.finish(prompt, "end_turn")
}

// Devin echoes a message when the model reads it, so the echo is the position of the message in the transcript.
func TestDevinSteerResolvesAtItsEcho(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("count to ten")
	p.text("one, two", map[string]any{devinMetaStreamingMessageID: "m1"})
	// The input queue prepares the agent before each steer.
	p.agent.PrepareSteer()
	assert.Empty(t, p.texts(), "the text stays open until the echo")
	steer := p.steer("also mention bananas", "a1")
	assert.Empty(t, p.sink.SteerResolutions(), "the write proves no delivery")

	p.echo(steer.steerID(), "also mention bananas")

	p.awaitSteerOutcome("a1", agent.SteerOutcomeEchoed)
	assert.Equal(t, []string{"one, two"}, p.texts(), "the text before the echo is stored above the message")
	assert.Equal(t, agent.MessageCompletionInterrupted, p.lastTextCompletion(), "the steer cut the answer off")
	p.reply(steer, `{"stopReason":"end_turn"}`)
	p.finish(prompt, "end_turn")
	assert.Len(t, p.sink.SteerResolutions(), 1, "the reply that follows the echo states nothing new")
	assert.Len(t, turnEnds(&p.sink.Sink), 1, "a steer joins the turn and ends none")
}

// Devin states the tokens of an answer at its end. A steer that Devin reads after them cut nothing off.
func TestDevinSteerAfterACompleteAnswerLeavesItComplete(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("count to two")
	p.text("one, two", nil)
	p.update(map[string]any{"sessionUpdate": "usage_update", "used": 10, "size": 100})
	p.echo(p.steer("more", "a1").steerID(), "more")
	assert.Equal(t, []string{"one, two"}, p.texts())
	assert.Equal(t, agent.MessageCompletionComplete, p.lastTextCompletion())
}

// A stop before the model reads the message cancels the steer, and Devin echoes nothing.
func TestDevinSteerWithoutAnEchoIsDropped(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]func(p *devinPeer, steer peerRequest){
		"cancelled": func(p *devinPeer, steer peerRequest) { p.reply(steer, `{"stopReason":"cancelled"}`) },
		"refused":   func(p *devinPeer, steer peerRequest) { p.refuse(steer, -32603, "internal error") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			p.prompt("count to ten")
			steer := p.steer("also mention bananas", "a1")
			answer(p, steer)
			p.awaitSteerOutcome("a1", agent.SteerOutcomeDropped)
		})
	}
}

func TestDevinSteerWithoutAnAttemptTracksNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("count to ten")
	require.NoError(t, agenttest.SteerInput(p.agent, agent.SteerRequest{Content: "also mention bananas"}))
	steer := p.await(acp.MethodSessionPrompt)
	p.echo(steer.steerID(), "also mention bananas")
	assert.Empty(t, p.sink.SteerResolutions())
}

func TestDevinSteerRefusesAnIdleSession(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	err := agenttest.SteerInput(p.agent, agent.SteerRequest{Content: "hello", AttemptID: "a1"})
	assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
	assert.Empty(t, p.sent(acp.MethodSessionPrompt))
}

// A prompt replaces a compaction that runs, so a steer must wait for its end.
func TestDevinSteerRefusesACompaction(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	p.agent.stateMu.Lock()
	p.agent.compaction.id = 1
	p.agent.stateMu.Unlock()

	err := agenttest.SteerInput(p.agent, agent.SteerRequest{Content: "hello", AttemptID: "a1"})

	assert.ErrorIs(t, err, agent.ErrAgentBusy)
	assert.Len(t, p.sent(acp.MethodSessionPrompt), 1)
	p.finish(prompt, "end_turn")
}

func TestDevinSteerRefusesAnAttachmentThatDevinCannotRead(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("hello")
	err := agenttest.SteerInput(p.agent, agent.SteerRequest{
		Content: "listen", AttemptID: "a1",
		Attachments: []*leapmuxv1.Attachment{{Filename: "a.wav", MimeType: "audio/wav", Data: []byte("RIFF\x00\x00\x00\x00WAVE")}},
	})
	require.Error(t, err)
	assert.Len(t, p.sent(acp.MethodSessionPrompt), 1)
	require.NoError(t, agenttest.SteerInput(p.agent, agent.SteerRequest{Content: "again", AttemptID: "a1"}),
		"the refused steer leaves no pending record behind")
}

// The echo of a message that LeapMux sent as a prompt states what the Worker already stored.
func TestDevinEchoOfAPromptWritesNoRow(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	before := len(p.sink.Messages())
	p.echo(uuid.NewString(), "hello")
	p.update(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "hello"}})
	assert.Len(t, p.sink.Messages(), before)
	p.finish(prompt, "end_turn")
}

func TestDevinClearContextDropsTheStateOfTheOutgoingSession(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("hello")
	p.steer("more", "a1")
	p.update(toolCall("call_1", "run_subagent", map[string]any{"title": "T", "task": "do"}, nil))
	p.startSubagent("11", "T", "do")
	p.update(toolUpdate("call_2", "in_progress", map[string]any{devinMetaTerminalExit: map[string]any{"exit_code": 0}}))
	p.agent.stateMu.Lock()
	p.agent.compaction.lastID = 4
	p.agent.stateMu.Unlock()

	p.agent.clearProviderState()

	p.awaitSteerOutcome("a1", agent.SteerOutcomeDropped)
	p.agent.stateMu.Lock()
	defer p.agent.stateMu.Unlock()
	assert.Equal(t, childState{}, p.agent.children)
	assert.Equal(t, shellState{}, p.agent.shells)
	assert.Equal(t, callState{}, p.agent.calls)
	assert.Equal(t, goalState{}, p.agent.goal)
	assert.Equal(t, uint64(4), p.agent.compaction.lastID, "ids of compactions never repeat")
	_, found := p.agent.exits.read("call_2")
	assert.False(t, found)
}

func TestDevinSteersEveryTurn(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	assert.Equal(t, agent.InputPendingEcho, a.SteerDisposition())
	assert.True(t, a.SteerSurvivesTurnEnd())
}
