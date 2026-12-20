package agent_test

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type registrationViewer struct {
	agenttest.IdleAgent
	replace func()
}

func (v registrationViewer) GatewayBinding() (agent.GatewayBinding, bool) {
	if v.replace != nil {
		v.replace()
	}
	return agent.GatewayBinding{InstanceID: "instance", ProfileID: "profile"}, true
}

func TestGatewayViewerRegistration(t *testing.T) {
	t.Parallel()
	registry, err := agent.NewRegistry()
	require.NoError(t, err)
	m := agent.NewManager(registry, nil)
	m.PutAgentForTest("viewer", agenttest.IdleAgent{})
	_, _, ok := m.GatewayViewerBinding("viewer")
	assert.False(t, ok)
	m.PutAgentForTest("viewer", registrationViewer{replace: func() { m.PutAgentForTest("viewer", registrationViewer{}) }})
	_, _, ok = m.GatewayViewerBinding("viewer")
	assert.False(t, ok)
	binding, id, ok := m.GatewayViewerBinding("viewer")
	assert.True(t, ok)
	assert.Equal(t, "instance", binding.InstanceID)
	assert.NotEmpty(t, id)
}
