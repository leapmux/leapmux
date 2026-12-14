package codewhale

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// OptionOutputStyle selects Codewhale's native response verbosity for this process.
const OptionOutputStyle = "outputStyle"

var codewhaleOutputStyleGroup = agent.SelectGroup(OptionOutputStyle, "Output Style", agent.OptionOrderProviderSecond, "auto", []agent.OptionDef{
	{Id: "auto", Name: "Auto", Description: "Use Codewhale's configured response style", Default: true},
	{Id: "normal", Name: "Normal", Description: "Use the standard response style"},
	{Id: "concise", Name: "Concise", Description: "Keep responses brief and direct"},
})

// Registration states everything the worker knows about Codewhale before any of
// its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Provider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE,
		Plugin:       codewhaleProvider{},
		Start:        Start,
		ProbeCatalog: ProbeCatalog,
		Locator:      launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEWHALE]...),
		// The catalog belongs to the provider the user configured Codewhale for,
		// so no static entry could be right for everyone. A running agent reads
		// it from the runtime.
		DefaultModels: nil,
		OptionGroups:  codewhaleStaticOptionGroups,
		// The effort axis. It depends on the model, and the catalog that states
		// each model's levels is read at runtime.
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		ManagesEffort:       true,
		// LeapMux states the whole posture enum; the runtime refuses any other.
		FixedPermissionModes: true,
		// A fresh agent starts in agent mode. The thread would default to the
		// user's configured mode otherwise, which a plan-mode default would make a
		// session that refuses every edit with nothing on screen to say why.
		ProviderOptionDefaults: map[string]string{contracts.CodewhaleOptionMode: contracts.CodewhaleDefaultMode},
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: contracts.CodewhalePostureAutoReview},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.CodewhalePostureFullAccess},
		},
		// Ask already asks before a restricted command or edit, so a new session needs
		// no safe default of its own beyond the fallback.
		PermissionDefaults: agent.PermissionDefaults{
			Fallback: contracts.CodewhalePostureAsk,
		},
		EnvModelKey:  "LEAPMUX_CODEWHALE_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_CODEWHALE_DEFAULT_EFFORT",
	}
}
