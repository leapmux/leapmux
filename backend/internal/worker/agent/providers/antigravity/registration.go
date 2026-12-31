package antigravity

import (
	"strconv"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

var antigravityLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI]...)

func swarmGroup(enabled bool) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(contracts.AntigravityOptionSwarmMode, "Swarm", agent.OptionOrderProviderFirst, strconv.FormatBool(enabled), []agent.OptionDef{
		{Id: "false", Name: "Off", Description: "Use the swarm skill only with /swarm.", Default: true},
		{Id: "true", Name: "On", Description: "Use the native swarm skill for new prompts outside Plan mode. Explicit commands take precedence."},
	})
}

func Registration() agent.Registration {
	return agent.Registration{
		Memory:        agent.MemorySupport{StartText: agent.MemoryStartNative},
		OwnMemory:     agent.OwnMemory{Notes: agent.NoteReaderFunc(readNotes)},
		Fork:          agent.ForkSupport{ActiveSource: true, StoredSource: true, RequiresCompletedTurn: true},
		Directories:   agent.DirectorySupport{Fresh: true, Resume: true, Fork: true},
		Provider:      leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI,
		Plugin:        antigravityProvider{},
		Start:         Start,
		ProbeCatalog:  ProbeCatalog,
		Locator:       antigravityLocator,
		DefaultModels: []*agent.ModelInfo{antigravityAccountDefaultModel()},
		OptionGroups:  []*leapmuxv1.AvailableOptionGroup{antigravityModeGroup("", false), swarmGroup(false)},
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
		AgentDir:         new(agentdir.Spec{Prefix: "antigravity"}),
		EnvModelKey:      "LEAPMUX_ANTIGRAVITY_DEFAULT_MODEL", EnvEffortKey: "LEAPMUX_ANTIGRAVITY_DEFAULT_EFFORT",
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(
				base,
				map[string]string{
					agent.OptionIDPermissionMode:         contracts.AntigravityModePlan,
					contracts.AntigravityOptionSwarmMode: "false",
				},
				agent.OptionIDModel,
				agent.OptionIDEffort,
			)
		},
	}
}
