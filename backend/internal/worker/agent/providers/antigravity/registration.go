package antigravity

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

var antigravityLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI]...)

func Registration() agent.Registration {
	return agent.Registration{
		Directories:   agent.DirectorySupport{Fresh: true, Resume: true},
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
		Plugin:        antigravityProvider{},
		Start:         Start,
		ProbeCatalog:  ProbeCatalog,
		Locator:       antigravityLocator,
		DefaultModels: []*agent.ModelInfo{antigravityAccountDefaultModel()},
		OptionGroups:  []*leapmuxv1.AvailableOptionGroup{antigravityModeGroup("", false)},
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.AntigravityModeAuto},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.AntigravityModeBypass},
		},
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.AntigravityModeDefault},
			Fallback:   contracts.AntigravityModeDefault,
		},
		AdditionalOptionIDs: []string{agent.OptionIDEffort}, ManagesEffort: true,
		IsPermissionMode: validAntigravityMode,
		AgentDir:         ptrconv.Ptr(agentdir.Spec{Prefix: "antigravity"}),
		EnvModelKey:      "LEAPMUX_ANTIGRAVITY_DEFAULT_MODEL", EnvEffortKey: "LEAPMUX_ANTIGRAVITY_DEFAULT_EFFORT",
	}
}
