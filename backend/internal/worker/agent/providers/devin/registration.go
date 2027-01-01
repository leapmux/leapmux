package devin

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// devinStaticOptionGroups holds the static modes and the launch option.
var devinStaticOptionGroups = append(
	acp.StaticSecondaryGroup(acp.ModeChannelPermissionMode, devinModes()),
	scriptedToolsGroup,
)

// devinLocator finds the Devin CLI on the user's PATH.
var devinLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN]...)

// Registration states everything the Worker knows about Devin before an agent runs.
func Registration() agent.Registration {
	return agent.Registration{
		Memory: agent.MemorySupport{StartText: agent.MemoryStartWithInput},
		Fork:   agent.ForkSupport{ActiveSource: true, StoredSource: true, DifferentDirectory: true, NewWorktree: true},
		// A fork opens the new session with session/load, which takes the directories.
		Directories: agent.DirectorySupport{Fresh: true, Resume: true, Fork: true, CheckAtStart: true},
		Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
		Plugin:      devinProvider{},
		Start:       Start,
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(base, map[string]string{
				agent.OptionIDPermissionMode: devinModeAsk,
				OptionScriptedTools:          "false",
			}, agent.OptionIDModel, contracts.DevinConfigThoughtLevel, devinConfigSpeed)
		},
		ProbeCatalog: ProbeCatalog,
		Locator:      devinLocator,
		// Devin lists the models of the account, so the session is the only source of them.
		DefaultModels: nil,
		OptionGroups:  devinStaticOptionGroups,
		// The options that the session reports for the selected model.
		AdditionalOptionIDs:    []string{contracts.DevinConfigThoughtLevel, devinConfigSpeed},
		EffortOptionID:         contracts.DevinConfigThoughtLevel,
		ProviderOptionDefaults: map[string]string{OptionScriptedTools: "false"},
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.DevinModeSmart},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.DevinModeBypass},
		},
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.DevinDefaultMode},
			Fallback:   contracts.DevinDefaultMode,
		},
		EnvModelKey:  "LEAPMUX_DEVIN_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_DEVIN_DEFAULT_EFFORT",
	}
}
