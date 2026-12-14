package goose

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// ConfigProvider is the server-driven option id of the LLM provider behind a
// Goose model. Goose exposes it before the daemon starts, as it exposes its
// reasoning axis, contracts.GooseConfigThinkingEffort.
const ConfigProvider = "provider"

// fallbackGooseCLIModes lists Goose's modes in Goose's own order, then applies the same
// preferred-first rule the live catalog applies. Ordering here rather than hand-writing
// the result keeps the static fallback and every rebuilt list in agreement.
func fallbackGooseCLIModes() []*leapmuxv1.AvailableOption {
	modes := []*leapmuxv1.AvailableOption{
		{Id: contracts.GooseModeAuto, Name: "Auto"},
		{Id: contracts.GooseModeApprove, Name: "Approve"},
		{Id: contracts.GooseModeSmartApprove, Name: "Smart Approve"},
	}
	acp.OrderModesPreferredFirst(modes, contracts.GooseModeSmartApprove)
	return modes
}

// gooseStaticOptionGroups supplies the static permission modes.
var gooseStaticOptionGroups = acp.StaticSecondaryGroup(acp.ModeChannelPermissionMode, fallbackGooseCLIModes())

// gooseLocator finds the Goose CLI on the user's PATH.
var gooseLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_GOOSE]...)

// Registration states everything the worker knows about Goose before any of
// its agents runs: a permission-mode ACP provider whose reasoning axis is a
// server-driven config option rather than the well-known "effort" id.
func Registration() agent.Registration {
	return agent.Registration{
		Directories:  agent.DirectorySupport{Fresh: true, Resume: true, CheckAtStart: true},
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_GOOSE,
		Plugin:       gooseProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      gooseLocator,
		// Models are discovered dynamically from session/new.
		DefaultModels: nil,
		// model + permissionMode (static group) + Goose's server-driven config options.
		OptionGroups:        gooseStaticOptionGroups,
		AdditionalOptionIDs: []string{contracts.GooseConfigThinkingEffort, ConfigProvider},
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.GooseModeSmartApprove},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.GooseModeAuto},
		},
		PermissionDefaults: agent.PermissionDefaults{
			// Both halves are Smart Approve. The fallback must NOT be Goose's own `auto`,
			// which is the mode its bypass shortcut selects: a resumed session with no stored
			// mode would then open with every permission prompt disabled.
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.GooseDefaultMode},
			Fallback:   contracts.GooseDefaultMode,
		},
		EnvModelKey: "LEAPMUX_GOOSE_DEFAULT_MODEL",
		// No well-known effort axis: reasoning is the server-driven thinking_effort
		// config option, so no default-effort variable maps onto it.
		EnvEffortKey: "",
	}
}
