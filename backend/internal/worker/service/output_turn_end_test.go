package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func newTurnEndFixture(t *testing.T) (*agentOutputSink, *privateEventRecorder) {
	t.Helper()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-turn-end",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	newTestRootOutputSink(t, svc.Output, "agent-turn-end", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	sink := requireRootOutputSink(t, svc.Output, "agent-turn-end")
	return sink, rec
}

func requireTurnEndEvent(t *testing.T, rec *privateEventRecorder, agentID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, evt := range rec.snapshot() {
			if te := evt.GetCommand().GetAgentTurnEnd(); te != nil && te.GetAgentId() == agentID {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "AgentTurnEnd command must be delivered on PrivateEvents")
}

// The turn end publishes its live command on PrivateEvents, and the turn's tool count
// waits for the activity settle, which carries it to the client on AgentStateLevel.
func TestPersistTurnEnd_BroadcastsTurnEndAndRecordsToolUses(t *testing.T) {
	t.Parallel()

	sink, rec := newTurnEndFixture(t)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","num_tool_uses":4}`)}, agent.SpanInfo{}))

	requireTurnEndEvent(t, rec, "agent-turn-end")
	count := unspentToolCount(sink.h, "agent-turn-end")
	require.NotNil(t, count, "the settle that follows spends the count the turn end recorded")
	assert.Equal(t, int32(4), *count)
}

func TestPersistTurnEnd_BroadcastsTurnEndWithoutToolUsesWhenAbsent(t *testing.T) {
	t.Parallel()

	sink, rec := newTurnEndFixture(t)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success"}`)}, agent.SpanInfo{}))

	requireTurnEndEvent(t, rec, "agent-turn-end")
	assert.Nil(t, unspentToolCount(sink.h, "agent-turn-end"),
		"a missing num_tool_uses leaves the count unknown, not 0")
}
