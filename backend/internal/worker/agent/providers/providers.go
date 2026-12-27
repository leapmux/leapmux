// Package providers explicitly registers every provider that the Worker supports.
// It constructs the single agent.Registry from those registrations.
// A missing registration fails before the Worker starts.
package providers

import (
	"fmt"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/antigravity"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/commandcode"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/copilot"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/deepseekharness"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/devin"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/grok"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/hermes"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/muse"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/ohmypi"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/opencode"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/pi"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/qoder"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/zcode"
)

// Registrations returns the Registration of every provider this worker
// supports, in enum order. A caller that needs a variant registry -- a test that
// wraps one provider's plugin -- starts from this list.
func Registrations() []agent.Registration {
	regs := []agent.Registration{
		claude.Registration(),
		codex.Registration(),
		copilot.Registration(),
		opencode.Registration(),
		pi.Registration(),
		zcode.Registration(),
		devin.Registration(),
		hermes.Registration(),
		ohmypi.Registration(),
		grok.Registration(),
		qoder.Registration(),
		commandcode.Registration(),
		deepseekharness.Registration(),
		muse.Registration(),
		antigravity.Registration(),
	}
	for i := range regs {
		if regs[i].InspectInstallation == nil && len(regs[i].Locator.Candidates()) > 0 {
			regs[i].InspectInstallation = providerkit.InspectCLI(regs[i].Locator, agentlabels.DisplayName(regs[i].Provider))
		}
	}
	return regs
}

// Registry builds the registry of every provider this worker supports.
//
// It panics when the list cannot build a registry, or when an AgentProvider
// value has no registration. Both are wiring mistakes in this package that no
// input can cause, and the worker must not start without a provider it claims
// to support.
func Registry() *agent.Registry {
	r, err := agent.NewRegistry(Registrations()...)
	if err != nil {
		panic(fmt.Sprintf("providers: invalid registration: %v", err))
	}
	if missing := unregistered(r); len(missing) > 0 {
		panic(fmt.Sprintf("providers: no registration for %v", missing))
	}
	for _, p := range r.Providers() {
		reg, _ := r.Registration(p)
		if reg.ProbeCatalog == nil {
			panic(fmt.Sprintf("providers: %v must set ProbeCatalog", p))
		}
	}
	return r
}

// unregistered returns every AgentProvider value, UNSPECIFIED excepted, that r
// has no registration for, in enum order.
func unregistered(r *agent.Registry) []leapmuxv1.AgentProvider {
	registered := r.Providers()
	var missing []leapmuxv1.AgentProvider
	for value := range leapmuxv1.AgentProvider_name {
		p := leapmuxv1.AgentProvider(value)
		if p == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED || slices.Contains(registered, p) {
			continue
		}
		missing = append(missing, p)
	}
	slices.Sort(missing)
	return missing
}
