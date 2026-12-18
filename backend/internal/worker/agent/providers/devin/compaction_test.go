package devin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// compact asks for a compaction and returns the request, which Devin answers before it starts the work.
func (p *devinPeer) compact() peerRequest {
	p.t.Helper()
	require.NoError(p.t, p.agent.CompactContext())
	return p.await(acp.MethodSessionPrompt)
}

// compactionLive reports whether the browser shows a running compaction.
func (p *devinPeer) compactionLive() bool {
	value, found := p.sink.LastSessionInfoValue(contracts.SessionInfoKeyCompaction)
	return found && value != nil
}

func (p *devinPeer) statusTexts() []string {
	var texts []string
	for _, notification := range p.sink.Notifications() {
		if notification[contracts.NotificationFieldType] == contracts.NotificationTypeAgentStatus {
			text, _ := notification[contracts.NotificationFieldText].(string)
			texts = append(texts, text)
		}
	}
	return texts
}

// Devin answers the prompt before it compacts, and the next prompt would replace the compaction. So the turn stays open
// until the end, and the Worker sends no input.
func TestDevinCompactionHoldsTheTurnUntilItsEnd(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)

	request := p.compact()
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "/compact"}}, request.Params["prompt"])
	assert.True(t, p.agent.PromptActive())
	assert.True(t, p.compactionLive())
	p.reply(request, `{"stopReason":"end_turn"}`)
	p.compaction("started")
	assert.True(t, p.agent.PromptActive(), "the reply ends nothing")
	p.compaction("completed")

	assert.False(t, p.agent.PromptActive())
	assert.False(t, p.compactionLive())
	rows := p.sink.PersistedNotifications()
	require.Len(t, rows, 1, "the start is live state, and the end is one row")
	assert.Equal(t, agent.CompactionBoundaryNotification(), devinProvider{}.Classify(rows[0].Content))
	assert.Empty(t, turnEnds(&p.sink.Sink), "a compaction has no divider")
}

func TestDevinCompactionSkipsTheTextThatRepeatsItsEnd(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.reply(p.compact(), `{"stopReason":"end_turn"}`)
	p.compaction("started")
	p.compaction("completed")
	p.text("Context compacted.", displayMeta())
	assert.Empty(t, p.texts())
	p.text("A later notice.", displayMeta())
	assert.Equal(t, []string{"A later notice."}, p.texts(), "only the text right after the end repeats it")
}

func TestDevinCompactionWithNothingToDoEnds(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.reply(p.compact(), `{"stopReason":"end_turn"}`)
	p.text("Nothing to compact.", displayMeta())
	assert.False(t, p.agent.PromptActive())
	assert.False(t, p.compactionLive())
	assert.Equal(t, []string{"Nothing to compact."}, p.statusTexts())
	assert.Empty(t, p.texts())
}

func TestDevinFailedCompactionIsAnIncompleteBoundary(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.reply(p.compact(), `{"stopReason":"end_turn"}`)
	p.compaction("started")
	p.compaction("failed")
	assert.False(t, p.agent.PromptActive())
	rows := p.sink.PersistedNotifications()
	require.Len(t, rows, 1)
	assert.Equal(t, agent.IncompleteCompactionBoundaryNotification(), devinProvider{}.Classify(rows[0].Content))
}

// Devin reports a compaction that the reader stopped as a failed one.
func TestDevinStoppedCompactionIsNoFailure(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.reply(p.compact(), `{"stopReason":"end_turn"}`)
	p.compaction("started")
	require.NoError(t, p.agent.Interrupt(agent.StopContext{}))
	assert.Equal(t, devinTestSession, p.await(acp.MethodSessionCancel).Params["sessionId"])
	p.compaction("failed")
	p.text("Compaction canceled.", displayMeta())

	assert.False(t, p.agent.PromptActive())
	for _, row := range p.sink.PersistedNotifications() {
		assert.NotContains(t, string(row.Content), contracts.DevinMethodCompaction)
	}
	assert.Empty(t, p.texts())
	assert.Empty(t, agenttest.AgentErrorTexts(p.sink.Notifications()))
}

func TestDevinRefusedCompactionStatesTheError(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.refuse(p.compact(), -32603, "no account")
	p.idle()
	p.eventually(func() bool { return len(agenttest.AgentErrorTexts(p.sink.Notifications())) == 1 }, "the error is stored")
	assert.Contains(t, agenttest.AgentErrorTexts(p.sink.Notifications())[0], "no account")
	assert.False(t, p.compactionLive())
}

func TestDevinCompactionNeedsAnIdleSession(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	require.ErrorIs(t, p.agent.CompactContext(), agent.ErrAgentBusy)
	p.finish(prompt, "end_turn")
	p.compact()
	require.ErrorIs(t, p.agent.CompactContext(), agent.ErrAgentBusy)
}

// Devin also compacts by itself, inside a turn. The turn goes on after it.
func TestDevinAutomaticCompactionKeepsItsTurn(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	p.text("Before.", nil)
	p.compaction("started")
	assert.True(t, p.compactionLive())
	p.compaction("completed")
	assert.False(t, p.compactionLive())
	assert.True(t, p.agent.PromptActive())
	assert.Equal(t, []string{"Before."}, p.texts())
	p.text("After.", nil)
	p.finish(prompt, "end_turn")
	assert.Equal(t, []string{"Before.", "After."}, p.texts(), "the model output after a compaction stays")
	assert.Len(t, turnEnds(&p.sink.Sink), 1)
}

// A typed `/compact` reaches Devin as an ordinary prompt, and its reply ends before the work starts.
func TestDevinTypedCompactionHoldsTheQueue(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.finish(p.prompt("/compact"), "end_turn")
	p.compaction("started")
	assert.True(t, p.agent.PromptActive())
	p.compaction("completed")
	assert.False(t, p.agent.PromptActive())
}

func TestDevinIgnoresAnUnknownCompactionState(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.compaction("paused")
	p.notify(contracts.DevinMethodCompaction, map[string]any{"sessionId": devinTestSession, "status": 3})
	assert.Empty(t, p.sink.PersistedNotifications())
	assert.False(t, p.agent.PromptActive())
}

func TestDevinLateReplyOfACompactionChangesNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	first := p.compact()
	p.compaction("started")
	p.compaction("completed")
	second := p.compact()
	p.refuse(first, -32603, "late")
	p.sent("test/none")
	assert.True(t, p.agent.PromptActive(), "the second compaction still holds its turn")
	p.reply(second, `{"stopReason":"end_turn"}`)
	p.compaction("completed")
	assert.False(t, p.agent.PromptActive())
}
