package agent_test

import (
	"context"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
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

type exitingGatewayViewer struct {
	registrationViewer
	exit <-chan struct{}
}

func (v exitingGatewayViewer) Wait() error {
	<-v.exit
	return nil
}

func TestGatewayViewerRegistrationExitsDuringRead(t *testing.T) {
	t.Parallel()
	registry, err := agent.NewRegistry()
	require.NoError(t, err)
	exited, releaseExit := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseExit) })
	defer release()
	manager := agent.NewManager(registry, func(agent.ProcessExit) {
		close(exited)
		<-releaseExit
	})
	exit := make(chan struct{})
	signal := sync.OnceFunc(func() { close(exit) })
	defer signal()
	viewer := exitingGatewayViewer{exit: exit, registrationViewer: registrationViewer{replace: func() {
		signal()
		testutil.Receive(t, exited, "registration entered the exiting state")
	}}}
	_, err = manager.StartAgentWith(t.Context(), agent.Options{AgentID: "viewer"}, agent.NewProviderServices(&agenttest.Sink{}),
		func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) { return viewer, nil })
	require.NoError(t, err)
	pair, registration, ok := manager.GatewayViewerBinding("viewer")
	assert.False(t, ok)
	assert.Empty(t, pair)
	assert.Empty(t, registration)
	_, _, ok = manager.GatewayViewerBinding("viewer")
	assert.False(t, ok, "an exiting process never confers membership")
	release()
	require.NoError(t, manager.WaitForAgentExit(testutil.DeadlineContext(t), "viewer"))
}
