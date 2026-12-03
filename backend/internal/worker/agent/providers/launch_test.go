package providers

import (
	"context"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
)

// TestEveryRegisteredProviderResolvesALaunch pins that a launch reads each
// provider's registered locator. Controlled resolution never runs an installed CLI.
func TestEveryRegisteredProviderResolvesALaunch(t *testing.T) {
	registry := Registry()
	assert.Len(t, registry.Providers(), len(agentlabels.AllProviders()))
	t.Run("every registered provider resolves", func(t *testing.T) {
		for _, provider := range registry.Providers() {
			reg, _ := registry.Registration(provider)
			require.True(t, reg.Locator.Valid(), "provider %v needs a valid registered locator", provider)
			reg.Locator = agenttest.AnsweringLocator(shellwrap.Spec{Program: "/controlled/provider"}, launch.Found)
			spec, err := providerkit.ResolveLaunch(context.Background(), agent.Options{}, reg)
			require.NoError(t, err)
			assert.Equal(t, "/controlled/provider", spec.Program)
		}
	})
	t.Run("an unregistered provider has no locator to launch", func(t *testing.T) {
		_, ok := registry.Registration(leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED)
		assert.False(t, ok)
	})
}

// Every locator probes the names that contracts/providers.json states for its
// provider, in that order. The site's agent pages and the E2E scenarios read the
// same list, so a name that a locator spells by hand drifts from both, and no
// other check fails.
func TestEveryLocatorProbesTheContractExecutables(t *testing.T) {
	// A provider whose program is not a bare name that a shell resolves finds it
	// through a resolver of its own. Each such resolver reads the contract list
	// for its PATH probe, as zcodeBinaryCandidates does.
	resolvers := []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE}
	registry := Registry()
	for _, provider := range registry.Providers() {
		reg, _ := registry.Registration(provider)
		want := contracts.ProviderExecutables[provider]
		require.NotEmpty(t, want, "contracts/providers.json states no executable for %v", provider)
		if slices.Contains(resolvers, provider) {
			assert.Nil(t, reg.Locator.Candidates(), "%v finds its program through its own resolver", provider)
			continue
		}
		assert.Equal(t, want, reg.Locator.Candidates(), "the locator of %v", provider)
	}
}
