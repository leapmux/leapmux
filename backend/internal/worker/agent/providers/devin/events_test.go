package devin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestDevinUnknownNotificationPersists(t *testing.T) {
	t.Parallel()
	unknown := func(sessionID string) []byte {
		return devinNotification(t, "_cognition.ai/future", map[string]any{"sessionId": sessionID, "value": 1})
	}
	agenttest.AssertUnknownFramePersists(t, []agenttest.UnknownFrameCase{
		{Name: "current session", Frame: unknown(devinTestSession)},
		{Name: "other session", Frame: unknown("session-other"), OtherSession: true},
	}, func(t *testing.T, tc agenttest.UnknownFrameCase) *agenttest.Sink {
		p := newDevinPeer(t, nil)
		p.agent.HandleOutput(tc.Frame)
		return &p.sink.Sink
	})
}

func TestDevinBookkeepingNotificationsStateNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	for method := range devinKnownNotifications {
		p.notify(method, map[string]any{"sessionId": devinTestSession})
	}
	assert.Empty(t, p.sink.Messages())
	assert.Empty(t, p.sink.PersistedNotifications())
	assert.Empty(t, p.sink.Notifications())
}

func TestDevinLeavesARequestToTheBase(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	for _, method := range []string{contracts.DevinMethodAgentStopped, "_cognition.ai/turn_stats"} {
		line := providerkit.ParseLine(agenttest.MustJSON(t, map[string]any{"jsonrpc": "2.0", "id": 3, "method": method, "params": map[string]any{}}))
		assert.False(t, a.handleExtraMethod(line), "a request needs a reply, which the base sends")
	}
}

func TestDevinNotificationOfAnotherSessionChangesNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.notify(contracts.DevinMethodAgentNotification, map[string]any{"sessionId": "session-other", "title": "x"})
	p.notify(contracts.DevinMethodCompaction, map[string]any{"sessionId": "session-other", "status": "completed"})
	p.agent.HandleOutput([]byte(`{"jsonrpc":"2.0","method":"_cognition.ai/compaction","params":"text"}`))
	assert.Empty(t, p.sink.PersistedNotifications())
}

// A notice of the account states no session, and it belongs to the session that LeapMux serves.
func TestDevinAccountNoticeReachesTheTranscript(t *testing.T) {
	t.Parallel()
	for name, sessionID := range map[string]string{"with a session": devinTestSession, "with an empty session": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDevinPeer(t, nil)
			p.notify(contracts.DevinMethodAgentNotification, map[string]any{
				"sessionId": sessionID, "uid": "n1", "category": "billing", "severity": "warning", "title": "Low balance", "body": "Add credits.",
			})
			rows := p.sink.PersistedNotifications()
			require.Len(t, rows, 1)
			assert.Contains(t, string(rows[0].Content), "Low balance")
		})
	}
}

func TestDevinRetryIsCountedOnce(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("hello")
	p.text("PARTIAL", map[string]any{devinMetaStreamingMessageID: "m1"})
	p.retry(true, 1)
	p.retry(false, 1)
	p.text("FULL", map[string]any{devinMetaStreamingMessageID: "m2"})
	p.finish(prompt, "end_turn")

	assert.Equal(t, []string{"FULL"}, p.texts(), "the text of the failed attempt never joins the context of the model")
	rows := p.sink.PersistedNotifications()
	require.Len(t, rows, 1, "the notice without a count is no row")
	assert.Equal(t, agent.APIRetryNotification(), devinProvider{}.Classify(rows[0].Content))
	require.NotEmpty(t, p.sink.Notifications())
	assert.Equal(t, contracts.NotificationTypeApiRetryResolved, p.sink.Notifications()[0][contracts.NotificationFieldType])
}

// The notice states no agent. While a subagent runs, the failed request can be one of the subagent.
func TestDevinRetryBesideASubagentKeepsTheText(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.prompt("hello")
	p.startSubagent("11", "T", "do")
	p.text("Main text", nil)
	p.retry(false, 1)
	assert.Equal(t, []string{"Main text"}, p.texts())
}

func TestDevinUnreadableRetryStatesNothing(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.notify(contracts.DevinMethodConnectionRetry, map[string]any{"sessionId": devinTestSession, "isStreamRetry": "yes"})
	assert.Empty(t, p.sink.PersistedNotifications())
}

func (p *devinPeer) retry(isStreamRetry bool, attempt int) {
	p.t.Helper()
	p.notify(contracts.DevinMethodConnectionRetry, map[string]any{
		"sessionId": devinTestSession, "attempt": attempt, "maxAttempts": 3, "isStreamRetry": isStreamRetry,
	})
}

func TestDevinContextUsageIsTheOneOfTheMainAgent(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.update(map[string]any{"sessionUpdate": "usage_update", "used": 2134, "size": 200000})
	count := p.sink.SessionInfoCount()
	require.Positive(t, count)
	p.update(withMeta(map[string]any{"sessionUpdate": "usage_update", "used": 2134, "size": 200000}, ownedBy(devinRootAgentID)))
	p.update(withMeta(map[string]any{"sessionUpdate": "usage_update", "used": 9, "size": 10}, ownedBy("11")))
	assert.Equal(t, count, p.sink.SessionInfoCount(), "the repeated report and the report of a subagent state nothing new")
}

func displayMeta() map[string]any { return map[string]any{devinMetaDisplayMessage: true} }

// The output of a slash command arrives as text of the CLI. It is the answer while a prompt runs.
func TestDevinCommandOutputIsTheAnswerOfItsPrompt(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("/status")
	p.text("Logged in.", displayMeta())
	assert.False(t, p.agent.AgentTurnActive())
	p.finish(prompt, "end_turn")
	assert.Equal(t, []string{"Logged in."}, p.texts())
}

// Two texts of the CLI are two messages. Devin states no message id for either.
func TestDevinDisplayTextsStaySeparate(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	prompt := p.prompt("/status")
	p.text("First notice.", displayMeta())
	p.text("Second notice.", map[string]any{devinMetaInstant: true})
	p.text("Answer", map[string]any{devinMetaStreamingMessageID: "m1"})
	p.finish(prompt, "end_turn")
	assert.Equal(t, []string{"First notice.", "Second notice.", "Answer"}, p.texts())
}

// With no turn, nothing would end a text of the CLI, so it is stored at once and opens no turn.
func TestDevinDisplayTextWithoutATurnIsStoredAtOnce(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.text("The organization changed a policy.", displayMeta())
	assert.Equal(t, []string{"The organization changed a policy."}, p.texts())
	assert.False(t, p.agent.AgentTurnActive())
}

func TestDevinHidesTheNoticeOfAGoalRound(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	p.text("Continuing goal (turn 2 of 50): write a file", displayMeta())
	assert.Empty(t, p.texts(), "the goal card states the count of the rounds")
}

func TestDevinUpdateMessageID(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	info := func(updateType string, metadata map[string]any) acp.UpdateMessageInfo {
		return acp.UpdateMessageInfo{UpdateType: updateType, UpdateMeta: providerkit.RawFields(agenttest.MustJSON(t, metadata))}
	}
	assert.Equal(t, "m1", a.updateMessageID(info("agent_message_chunk", map[string]any{devinMetaStreamingMessageID: "m1"})))
	assert.Equal(t, "m1", a.updateMessageID(info("agent_thought_chunk", map[string]any{devinMetaStreamingMessageID: "m1"})))
	assert.Empty(t, a.updateMessageID(info("tool_call", map[string]any{devinMetaStreamingMessageID: "m1"})))
	assert.Empty(t, a.updateMessageID(info("agent_message_chunk", map[string]any{})))
	first := a.updateMessageID(info("agent_message_chunk", displayMeta()))
	second := a.updateMessageID(info("agent_message_chunk", displayMeta()))
	assert.NotEmpty(t, first)
	assert.NotEqual(t, first, second)
}
