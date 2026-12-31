package commandcode

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

var commandcodeLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE]...)

var permissionModeGroup = &leapmuxv1.AvailableOptionGroup{
	Id: agent.OptionIDPermissionMode, Label: "Permissions", DefaultValue: contracts.CommandCodePermissionModeDefault,
	Mutable: true, Order: agent.OptionOrderPermissionMode,
	Options: []*leapmuxv1.AvailableOption{
		{Id: contracts.CommandCodePermissionModeDefault, Name: "Default", Description: "Run headless tools with native restrictions"},
		{Id: contracts.CommandCodePermissionModePlan, Name: "Plan", Description: "Plan with the native read-only tool set"},
		{Id: contracts.CommandCodePermissionModeBypass, Name: "Bypass", Description: "Run tools without permission prompts"},
	},
}

// Registration states the native launch metadata and safe default permission mode.
func Registration() agent.Registration {
	return agent.Registration{
		Memory:              agent.MemorySupport{StartText: agent.MemoryStartNative},
		OwnMemory:           agent.OwnMemory{Notes: agent.NoteReaderFunc(readNotes)},
		AgentDir:            new(agentDirSpec()),
		Fork:                agent.ForkSupport{ActiveSource: true, StoredSource: true, RequiresCompletedTurn: true},
		Directories:         agent.DirectorySupport{Fresh: true, Resume: true, Fork: true},
		Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		Plugin:              commandcodeProvider{},
		Start:               Start,
		ProbeCatalog:        ProbeCatalog,
		CheckSignIn:         CheckSignIn,
		CredentialVariables: []string{"COMMAND_CODE_API_KEY"},
		Locator:             commandcodeLocator,
		DefaultModels:       registrationModels(),
		OptionGroups:        []*leapmuxv1.AvailableOptionGroup{permissionModeGroup},
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// The effort tiers belong to the model, and CMD_LOCAL_ONLY empties the
		// static gateway catalog, so DefaultModels cannot carry this answer.
		ManagesEffort:        true,
		ModelCatalogProvider: "commandcode",
		PermissionPresets: agent.PermissionPresets{
			// The native bypass mode applies when the same session resumes in a new process.
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.CommandCodePermissionModeBypass},
		},
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.CommandCodePermissionModeDefault},
			Fallback:   contracts.CommandCodePermissionModeDefault,
		},
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_COMMANDCODE_DEFAULT_MODEL", EnvEffortKey: "LEAPMUX_COMMANDCODE_DEFAULT_EFFORT",
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(
				base,
				map[string]string{
					agent.OptionIDPermissionMode: contracts.CommandCodePermissionModePlan,
				},
				agent.OptionIDModel,
				agent.OptionIDEffort,
			)
		},
	}
}
