package zcode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The plan's source row that the output queue holds lands later, so the plan
// approval goes on: the Worker publishes it, and tells ZCode of no failure.
func TestZCodePlanApprovalGoesOnPastAHeldSourceRow(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	stdin := &zcodeRecordedStdin{}
	a := newZCodeTestAgentWithStdin(t, agenttest.HoldWrites(agent.NewProviderServices(sink), "PersistMessage"), stdin)
	a.HandleOutput([]byte(`{"id":"server-1","method":"interaction/requestUserInput","params":{"requestId":"plan","toolCallId":"missing-call","toolName":"ExitPlanMode","input":{"plan":"# Held plan"},"schema":{"interaction":"plan_approval"}}}`))
	require.Len(t, sink.Messages(), 1)
	assert.Equal(t, 1, sink.PublishedControlCount(), "the plan approval is published past a held source row")
	for _, frame := range stdin.Frames() {
		assert.NotContains(t, string(frame), "could not store the plan")
	}
}

// A notice that the output queue holds lands later, so it counts as
// persisted.
func TestZCodeNotificationCountsAsPersistedWhenHeld(t *testing.T) {
	t.Parallel()
	sink := &agenttest.ControlSink{}
	a := newZCodeTestAgent(t, agent.NewProviderServices(sink))
	event := zcodeEventEnvelope{Type: contracts.ZCodeMethodStateUpdated, raw: []byte(`{"type":"state_updated"}`)}
	assert.True(t, a.persistZCodeNotificationTo(agenttest.HoldWrites(agent.NewProviderServices(sink), "PersistNotification"), event))
	assert.Equal(t, 1, sink.NotificationCount())
}
