package opencode

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	PrimaryAgentBuild     = "build"
	PrimaryAgentPlan      = "plan"
	HiddenCompaction      = "compaction"
	openCodeHiddenTitle   = "title"
	openCodeHiddenSummary = "summary"
)

func fallbackOpenCodePrimaryAgents() []*leapmuxv1.AvailableOption {
	return []*leapmuxv1.AvailableOption{
		{Id: PrimaryAgentBuild, Name: providerkit.TitleCaseID(PrimaryAgentBuild, "")},
		{Id: PrimaryAgentPlan, Name: providerkit.TitleCaseID(PrimaryAgentPlan, "")},
	}
}

// FamilyRegistrationSpec supplies the values that differ between OpenCode and Kilo.
type FamilyRegistrationSpec struct {
	Provider     leapmuxv1.AgentProvider
	Plugin       agent.Provider
	Start        agent.StartFunc
	ProbeCatalog agent.CatalogProbeFunc
	Locator      launch.Locator
	OptionGroups []*leapmuxv1.AvailableOptionGroup
	EnvModelKey  string
	EnvEffortKey string
}

// FamilyRegistration builds one registration for an OpenCode family provider.
func FamilyRegistration(spec FamilyRegistrationSpec) agent.Registration {
	return agent.Registration{
		Provider:     spec.Provider,
		Plugin:       spec.Plugin,
		Start:        spec.Start,
		ProbeCatalog: spec.ProbeCatalog,
		Locator:      spec.Locator,
		// The runtime discovers models during startup.
		DefaultModels:       nil,
		OptionGroups:        spec.OptionGroups,
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// Bypass selects the family's Auto-approve option. The Worker then answers each
		// permission request once, as the --auto option of OpenCode and Kilo does in
		// their own clients. The family has no safety-assisted preset.
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetBypass: {contracts.OpenCodeOptionAutoApprove: "true"},
		},
		EnvModelKey:  spec.EnvModelKey,
		EnvEffortKey: spec.EnvEffortKey,
	}
}

// opencodeStaticOptionGroups holds OpenCode's static primary-agent group and
// the family's Auto-approve group. The factory registration and Start both
// read this one value.
var opencodeStaticOptionGroups = append(acp.StaticSecondaryGroup(acp.ModeChannelPrimaryAgent, fallbackOpenCodePrimaryAgents()), AutoApproveGroup)

// opencodeLocator finds the OpenCode CLI on the user's PATH.
var opencodeLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE]...)

// Registration states everything the worker knows about OpenCode before
// any of its agents runs.
func Registration() agent.Registration {
	return FamilyRegistration(FamilyRegistrationSpec{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		Plugin:       opencodeProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      opencodeLocator,
		OptionGroups: opencodeStaticOptionGroups,
		EnvModelKey:  "LEAPMUX_OPENCODE_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_OPENCODE_DEFAULT_EFFORT",
	})
}
