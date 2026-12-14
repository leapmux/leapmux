package cline

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// clineLocator finds the `cline` program on the user's PATH.
var clineLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE]...)

const (
	OptionThinking = "thinking"
	thinkingAuto   = "auto"
	thinkingOff    = "false"
	thinkingOn     = "true"
)

var thinkingModes = []agent.OptionDef{
	{Id: thinkingAuto, Name: "Auto", Description: "Use native defaults and the selected effort.", Default: true},
	{Id: thinkingOff, Name: "Off", Description: "Do not request extended thinking."},
	{Id: thinkingOn, Name: "On", Description: "Request extended thinking on supported models."},
}

const (
	OptionAgentTeams = "agentTeams"
	agentTeamsOff    = "false"
	agentTeamsOn     = "true"
)

var agentTeamsModes = []agent.OptionDef{
	{Id: agentTeamsOff, Name: "Off", Description: "Offer no team coordination tools on future turns. Existing teammate work continues."},
	{Id: agentTeamsOn, Name: "On", Description: "Offer native team coordination tools on future turns.", Default: true},
}

// Registration states everything the worker knows about Cline before any of
// its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CLINE,
		Plugin:       clineProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      clineLocator,
		// The user's Cline settings decide the provider, so the static catalog
		// is the one entry that runs their selection. A running agent reports
		// the models of its provider (catalog.go).
		DefaultModels:       defaultModels,
		OptionGroups:        []*leapmuxv1.AvailableOptionGroup{permissionGroup(""), thinkingGroup(""), agentTeamsGroup("")},
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// Each model states its own reasoning efforts, and the static catalog
		// holds none, because it holds no concrete model.
		ManagesEffort: true,
		PermissionPresets: agent.PermissionPresets{
			// Auto-approve answers every call at once, which is what Bypass means. No mode of
			// Cline's asks for the risky calls alone, so Cline offers no Smart preset.
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.ClinePermissionModeAutoApprove},
		},
		// A new session, and a session that stored no mode, run Act: Cline's own
		// default, which asks before each tool that changes something.
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: defaultPermissionMode},
			Fallback:   defaultPermissionMode,
		},
		// LeapMux states the three modes completely, so the worker refuses an
		// unknown value at launch.
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_CLINE_DEFAULT_MODEL",
		EnvEffortKey:         "LEAPMUX_CLINE_DEFAULT_EFFORT",
		// The worker sweeps the directories that ended workers left, and ends
		// the daemon that each one records (see agentDirSpec).
		AgentDir: ptrconv.Ptr(agentDirSpec()),
	}
}
