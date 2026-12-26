package providers

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShellCommandOf(t *testing.T) {
	t.Parallel()
	require.True(t, memory.PlainCommand(agenttest.PlainMemoryCommand))
	registry := Registry()
	accepted := map[leapmuxv1.AgentProvider]bool{}
	for _, c := range agenttest.ShellCommandCases() {
		command, ok := registry.Plugin(c.Provider).ShellCommandOf(c.Input())
		assert.Equal(t, c.Command, command, "%s: %s", c.Provider, c.Name)
		assert.Equal(t, c.Command != "", ok, "%s: %s", c.Provider, c.Name)
		accepted[c.Provider] = accepted[c.Provider] || ok
	}
	for _, provider := range registry.Providers() {
		switch provider {
		case leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE:
			// Neither program asks before it runs a shell command.
			assert.False(t, accepted[provider], "%s", provider)
		default:
			assert.True(t, accepted[provider], "%s has no accepted case", provider)
		}
	}
	_, ok := agent.ProviderDefaults{}.ShellCommandOf(agent.NewControlRequestInput([]byte(`{"request":{"tool_name":"Bash","input":{"command":"ls"}}}`)))
	assert.False(t, ok)
}

// A request that a provider cannot read has no command.
func TestShellCommandOf_Unreadable(t *testing.T) {
	t.Parallel()
	registry := Registry()
	for _, provider := range registry.Providers() {
		for _, payload := range []string{``, `null`, `[]`, `{}`, `{"params":7,"request":7,"data":7}`, `not JSON`} {
			command, ok := registry.Plugin(provider).ShellCommandOf(agent.NewControlRequestInput([]byte(payload)))
			assert.False(t, ok, "%s: %s", provider, payload)
			assert.Empty(t, command, "%s: %s", provider, payload)
		}
	}
}
