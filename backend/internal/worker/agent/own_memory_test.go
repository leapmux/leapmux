package agent_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
)

// The app says how many agents change at their next start: the ones whose program has a switch, and
// which started before the user changed the shared memory.
func TestManager_OwnMemoryChanges(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(providers.Registry(), nil)
	dir, exit := t.TempDir(), make(chan struct{})
	for id, opts := range map[string]agent.Options{
		"claude, started without the shared memory": {AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE},
		"codex, started without the shared memory":  {AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
		"copilot, started with it":                  {AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT, SharedMemory: true},
		"pi has no switch":                          {AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI},
	} {
		opts.AgentID, opts.WorkingDir = id, dir
		_, err := manager.StartAgentWith(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}),
			func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
				return exitingGatewayViewer{exit: exit, replace: func() {}}, nil
			})
		require.NoError(t, err)
	}
	assert.Equal(t, 2, manager.OwnMemoryChanges(true))
	assert.Equal(t, 1, manager.OwnMemoryChanges(false))
	close(exit)
	manager.StopAll(10 * time.Second)
	assert.Zero(t, manager.OwnMemoryChanges(true))
}
