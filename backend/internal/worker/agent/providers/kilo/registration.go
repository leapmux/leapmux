package kilo

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/opencode"
)

const PrimaryAgentCode = "code"

func fallbackKiloPrimaryAgents() []*leapmuxv1.AvailableOption {
	return []*leapmuxv1.AvailableOption{
		{Id: PrimaryAgentCode, Name: providerkit.TitleCaseID(PrimaryAgentCode, "")},
		{Id: opencode.PrimaryAgentPlan, Name: providerkit.TitleCaseID(opencode.PrimaryAgentPlan, "")},
	}
}

// kiloStaticOptionGroups holds Kilo's static primary-agent group, the family's
// Auto-approve group and Kilo Swarm. Registration gives these groups to both
// the registry and the ACP start.
var kiloStaticOptionGroups = append(acp.StaticSecondaryGroup(acp.ModeChannelPrimaryAgent, fallbackKiloPrimaryAgents()), opencode.AutoApproveGroup, kiloSwarmGroup)

// kiloLocator finds the Kilo CLI on the user's PATH.
var kiloLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_KILO]...)

// Registration states everything the worker knows about Kilo before any of
// its agents runs. Kilo shares OpenCode's registration shape.
func Registration() agent.Registration {
	reg := opencode.FamilyRegistration(opencode.FamilyRegistrationSpec{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_KILO,
		Plugin:       kiloProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      kiloLocator,
		OptionGroups: kiloStaticOptionGroups,
		EnvModelKey:  "LEAPMUX_KILO_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_KILO_DEFAULT_EFFORT",
	})
	reg.Directories = agent.DirectorySupport{Fresh: true, Resume: true, CheckAtStart: true}
	return reg
}
