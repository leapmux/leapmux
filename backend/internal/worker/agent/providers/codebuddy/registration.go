package codebuddy

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// OptionOutputStyle selects a native style through the process settings override.
const OptionOutputStyle = "outputStyle"

// OptionSwarmMode selects native teammate event streaming at process launch.
const OptionSwarmMode = "swarmMode"

const codebuddyRestartNotice = "Changing this setting restarts the agent and stops any active turn."

var codebuddySwarmGroup = agent.SelectGroup(OptionSwarmMode, "Swarm Mode", agent.OptionOrderProviderThird, "false", []agent.OptionDef{
	{Id: "false", Name: "Off", Description: codebuddyRestartNotice + " Use standard headless operation.", Default: true},
	{Id: "true", Name: "On", Description: codebuddyRestartNotice + " Enable native Swarm Mode and teammate event streaming."},
})

const (
	OptionThinking        = "thinking"
	codebuddyThinkingAuto = "auto"
	codebuddyThinkingOff  = "false"
	codebuddyThinkingOn   = "true"
)

var codebuddyThinkingModes = []agent.OptionDef{
	{Id: codebuddyThinkingAuto, Name: "Auto", Description: "Use CodeBuddy's configured preference.", Default: true},
	{Id: codebuddyThinkingOff, Name: "Off", Description: "Do not request extended thinking."},
	{Id: codebuddyThinkingOn, Name: "On", Description: "Request extended thinking on supported models."},
}

func codebuddyThinkingGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(OptionThinking, "Extended Thinking", agent.OptionOrderProviderFirst, codebuddyThinkingValue(current), codebuddyThinkingModes)
}

// agentDirSpec states the private directory of a CodeBuddy agent. Only a
// process that starts with settings has one, and it holds the settings file
// (see writeStartupSettings).
func agentDirSpec() agentdir.Spec {
	return agentdir.Spec{Prefix: "codebuddy"}
}

// codebuddyLocator finds the CodeBuddy Code CLI on the user's PATH.
// `cbc` is the short alias and resolves to the same executable.
var codebuddyLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEBUDDY]...)

// codebuddyPermissionModes are the modes LeapMux offers: the four modes
// get_available_modes advertises, plus Auto. The native permission controls
// accept Auto even though get_available_modes omits it.
var codebuddyPermissionModes = []agent.OptionDef{
	{Id: contracts.CodebuddyModeDefault, Name: "Default", Default: true, Description: "Prompts for dangerous operations."},
	{Id: contracts.CodebuddyModeAcceptEdits, Name: "Accept Edits", Description: "Auto-accept file edit operations."},
	// get_available_modes omits Auto, but set_permission_mode and --permission-mode accept it.
	{Id: contracts.CodebuddyModeAuto, Name: "Auto", Description: "A classifier model approves or blocks each call that would prompt."},
	{Id: contracts.CodebuddyModePlan, Name: "Plan", Description: "Plan the work without modifying files."},
	{Id: contracts.CodebuddyModeBypassPermissions, Name: "Bypass Permissions", Description: "Bypass all permission checks."},
}

// codebuddyEffortLevels are the --effort values CodeBuddy owns. They are not
// Claude's low/medium/high/ultra set; map, do not pass through.
//
// No level is the default. An agent with no effort launches without
// `--effort`, so CodeBuddy runs the level of its own settings or of the model,
// and it reports neither. The group then selects no level.
var codebuddyEffortLevels = []agent.OptionDef{
	{Id: contracts.CodebuddyEffortLevelMinimal, Name: "Minimal"},
	{Id: contracts.CodebuddyEffortLevelLow, Name: "Low"},
	{Id: contracts.CodebuddyEffortLevelMedium, Name: "Medium"},
	{Id: contracts.CodebuddyEffortLevelHigh, Name: "High"},
	{Id: contracts.CodebuddyEffortLevelXhigh, Name: "XHigh"},
	{Id: contracts.CodebuddyEffortLevelMax, Name: "Max"},
}

func codebuddyPermissionModeGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Permissions", agent.OptionOrderPermissionMode, current, codebuddyPermissionModes)
}

func codebuddyEffortGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDEffort, "Effort", agent.OptionOrderEffort, current, codebuddyEffortLevels)
}

// Registration states everything the worker knows about CodeBuddy Code before
// any of its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEBUDDY,
		Plugin:       codebuddyProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      codebuddyLocator,
		// CodeBuddy reports no static model catalog: the account and the
		// models.json custom-local tier decide which models exist, so the running
		// session reports them through get_available_models.
		DefaultModels: nil,
		OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			codebuddyEffortGroup(""),
			codebuddyPermissionModeGroup(""),
			codebuddyThinkingGroup(""),
			codebuddySwarmGroup,
		},
		AdditionalOptionIDs: []string{agent.OptionIDEffort, OptionOutputStyle},
		PermissionPresets: agent.PermissionPresets{
			// Smart selects Auto, in which a classifier model approves or blocks each call that
			// would prompt. CodeBuddy accepts Auto during a session although
			// get_available_modes omits it.
			agent.PermissionPresetSmart: {agent.OptionIDPermissionMode: contracts.CodebuddyModeAuto},
			// CodeBuddy advertises bypassPermissions and can select it during a session.
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.CodebuddyModeBypassPermissions},
		},
		PermissionDefaults: agent.PermissionDefaults{
			// A new session asks for Default: prompt for dangerous operations,
			// which is the narrowest mode that still lets work proceed.
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.CodebuddyModeDefault},
			Fallback:   contracts.CodebuddyModeDefault,
		},
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_CODEBUDDY_DEFAULT_MODEL",
		EnvEffortKey:         "LEAPMUX_CODEBUDDY_DEFAULT_EFFORT",
		AgentDir:             ptrconv.Ptr(agentDirSpec()),
	}
}
