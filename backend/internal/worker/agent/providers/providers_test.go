package providers

import (
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegistryCoversEveryProvider pins the composition root's one job: every
// AgentProvider value but UNSPECIFIED has exactly one registration, so no
// provider the proto declares can be missing from the worker.
func TestRegistryCoversEveryProvider(t *testing.T) {
	t.Parallel()

	r := Registry()
	var want []leapmuxv1.AgentProvider
	for value := range leapmuxv1.AgentProvider_name {
		if p := leapmuxv1.AgentProvider(value); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			want = append(want, p)
		}
	}
	assert.ElementsMatch(t, want, r.Providers())
	assert.Empty(t, unregistered(r))
}

// TestRegistrationsAreInEnumOrder pins the order of the explicit list, so a
// reader finds each provider where the enum puts it and a duplicate stands out.
func TestRegistrationsAreInEnumOrder(t *testing.T) {
	t.Parallel()

	regs := Registrations()
	for i := 1; i < len(regs); i++ {
		assert.Less(t, regs[i-1].Provider, regs[i].Provider, "entry %d", i)
	}
}

// TestUnregisteredReportsAMissingProvider pins the check Registry panics on: a
// registry without one provider reports exactly that provider.
func TestUnregisteredReportsAMissingProvider(t *testing.T) {
	t.Parallel()

	var regs []agent.Registration
	for _, reg := range Registrations() {
		if reg.Provider != leapmuxv1.AgentProvider_AGENT_PROVIDER_PI {
			regs = append(regs, reg)
		}
	}
	r, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	assert.Equal(t, []leapmuxv1.AgentProvider{leapmuxv1.AgentProvider_AGENT_PROVIDER_PI}, unregistered(r))
}

// TestProvidersRegisterSafeCatalogProbes ensures every provider that would
// leak persistent resources, spawn unnecessary processes for local files, or
// create empty sessions supplies an explicit ProbeCatalog override (or marks
// itself StaticCatalogOnly).
func TestProvidersRegisterSafeCatalogProbes(t *testing.T) {
	t.Parallel()

	r := Registry()
	staticOnly := []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_AMP,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_FAST_AGENT,
	}
	for _, provider := range staticOnly {
		reg, ok := r.Registration(provider)
		require.True(t, ok, "missing registration for %v", provider)
		assert.True(t, reg.StaticCatalogOnly, "provider %v must set StaticCatalogOnly", provider)
	}
	required := []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_LETTA,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_MIMO_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_KIMI_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI,
	}
	for _, provider := range required {
		reg, ok := r.Registration(provider)
		require.True(t, ok, "missing registration for %v", provider)
		assert.NotNil(t, reg.ProbeCatalog, "provider %v must register a safe ProbeCatalog override", provider)
	}
}
