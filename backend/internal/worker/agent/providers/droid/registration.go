package droid

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// droidLocator finds the `droid` program on the user's PATH. The npm package is
// a shim over a platform binary, so the launcher must resolve `droid` itself.
var droidLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_DROID]...)

// PermissionModeLabel is the label of LeapMux's permission-mode axis for
// Droid. The worker maps this choice onto the native session API's autonomy
// settings at startup and during live changes.
const PermissionModeLabel = "Permissions"

// permissionModeGroup is the static option group of the permission mode.
//
// Droid's autonomy axis is its own (`normal`, `auto-low`, `auto-medium`,
// `auto-high`, `spec`), and LeapMux folds the permission decision onto the
// same axis every provider uses, because the plan toggle and the plan approval
// read one axis for every provider.
var permissionModeGroup = &leapmuxv1.AvailableOptionGroup{
	Id:           agent.OptionIDPermissionMode,
	Label:        PermissionModeLabel,
	DefaultValue: contracts.DroidModeDefault,
	Mutable:      true,
	Order:        agent.OptionOrderPermissionMode,
	Options: []*leapmuxv1.AvailableOption{
		{Id: contracts.DroidModeDefault, Name: "Default", Description: "Ask before any tool that changes something"},
		{Id: contracts.DroidModeSpec, Name: "Spec", Description: "Write a plan and ask for approval before implementation"},
		{Id: contracts.DroidModeAutoLow, Name: "Auto (Low)", Description: "Auto-approve low-risk tools"},
		{Id: contracts.DroidModeAutoMedium, Name: "Auto (Medium)", Description: "Auto-approve medium-risk tools"},
		{Id: contracts.DroidModeAutoHigh, Name: "Auto (High)", Description: "Auto-approve ordinary tools at every risk level; protected decisions still ask"},
	},
}

// droidEffortLevels are Droid's static levels: `none`, `low`, `medium` and
// `high`; a custom (BYOK) model states `none`. A running agent offers the
// ladder of its model instead when the model states one (catalog.go).
var droidEffortLevels = []*leapmuxv1.AvailableOption{
	{Id: contracts.DroidEffortNone, Name: "None", Description: "No reasoning effort"},
	{Id: contracts.DroidEffortLow, Name: "Low", Description: "Light reasoning"},
	{Id: contracts.DroidEffortMedium, Name: "Medium", Description: "Balanced reasoning"},
	{Id: contracts.DroidEffortHigh, Name: "High", Description: "Deep reasoning"},
}

// effortGroup is the static option group of the reasoning effort: Auto, then
// Droid's static levels. It names no default level: Droid chooses the level of
// an agent that states none, from the user's Droid settings.
var effortGroup = &leapmuxv1.AvailableOptionGroup{
	Id:      agent.OptionIDEffort,
	Label:   "Effort",
	Mutable: true,
	Order:   agent.OptionOrderEffort,
	Options: append([]*leapmuxv1.AvailableOption{{
		Id:          agent.EffortAuto,
		Name:        providerkit.EffortLabel(agent.EffortAuto),
		Description: droidAutoEffortDescription,
	}}, droidEffortLevels...),
}

// staticOptionGroups holds the option groups that do not depend on a running
// agent. The model catalog is discovered at startup (catalog.go).
var staticOptionGroups = []*leapmuxv1.AvailableOptionGroup{effortGroup, permissionModeGroup}

// Registration states everything the worker knows about Factory Droid before
// any of its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_DROID,
		Plugin:       droidProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      droidLocator,
		// The running agent reports the models of its BYOK configuration
		// (catalog.go). The static catalog is empty because a model list would
		// be Factory's account catalog, which a mock-backed run never reaches.
		OptionGroups:        staticOptionGroups,
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// Droid's autonomy modes are the permission-mode axis. Auto (High) answers
		// every call at once, which is what Bypass means.
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.DroidModeAutoMedium},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.DroidModeAutoHigh},
		},
		// A new session, and a session that stored no mode, run Default: Droid's
		// own read-only autonomy, which asks before a tool that changes something.
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.DroidModeDefault},
			Fallback:   contracts.DroidModeDefault,
		},
		// LeapMux states the supported modes completely, so the worker refuses an
		// unknown value at launch.
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_DROID_DEFAULT_MODEL",
		EnvEffortKey:         "LEAPMUX_DROID_DEFAULT_EFFORT",
	}
}
