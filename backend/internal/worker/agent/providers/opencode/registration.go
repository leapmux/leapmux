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
	PrimaryAgentBuild = "build"
	PrimaryAgentPlan  = "plan"
)

func fallbackOpenCodePrimaryAgents() []*leapmuxv1.AvailableOption {
	return []*leapmuxv1.AvailableOption{
		{Id: PrimaryAgentBuild, Name: providerkit.TitleCaseID(PrimaryAgentBuild, "")},
		{Id: PrimaryAgentPlan, Name: providerkit.TitleCaseID(PrimaryAgentPlan, "")},
	}
}

var opencodeStaticOptionGroups = append(acp.StaticSecondaryGroup(acp.ModeChannelPrimaryAgent, fallbackOpenCodePrimaryAgents()), permissionsGroup)

// opencodeLocator finds the OpenCode CLI on the user's PATH.
var opencodeLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE]...)

// Registration states everything the worker knows about OpenCode before
// any of its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Memory:              agent.MemorySupport{StartText: agent.MemoryStartWithInput},
		Fork:                agent.ForkSupport{ActiveSource: true, StoredSource: true, DifferentDirectory: true, NewWorktree: true},
		Directories:         agent.DirectorySupport{Fresh: true, Resume: true, Fork: true},
		Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE,
		Plugin:              opencodeProvider{},
		Start:               Start,
		ProbeCatalog:        ProbeCatalog,
		CheckSignIn:         CheckSignIn,
		CredentialVariables: []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY"},
		Locator:             opencodeLocator,
		OptionGroups:        opencodeStaticOptionGroups,
		EnvModelKey:         "LEAPMUX_OPENCODE_DEFAULT_MODEL",
		EnvEffortKey:        "LEAPMUX_OPENCODE_DEFAULT_EFFORT",
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetBypass: {contracts.OpenCodeNativeOptionPermissions: contracts.OpenCodeNativePermissionModeAutoApprove},
		},
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(
				base,
				map[string]string{
					contracts.OpenCodeNativeOptionPermissions: contracts.OpenCodeNativePermissionModeAskBeforeChanges,
				},
				agent.OptionIDModel,
				agent.OptionIDEffort,
			)
		},
	}
}
