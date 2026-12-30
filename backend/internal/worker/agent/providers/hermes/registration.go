package hermes

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

var hermesLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES]...)

// permissionModes is the axis of Hermes's per-session YOLO setting. "Ask" is the
// approval mode of the profile, which can be Hermes's own smart mode.
var permissionModes = []agent.OptionDef{
	{Id: contracts.HermesPermissionModeAsk, Name: "Ask", Description: "Use the approval mode of your Hermes profile, which asks before a risky command.", Default: true},
	{Id: contracts.HermesPermissionModeYolo, Name: "YOLO", Description: "Run every command of this session without a question."},
}

func permissionModeGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Mode", agent.OptionOrderPermissionMode, current, permissionModes)
}

// The values of the fast mode option.
const (
	fastModeOn  = "on"
	fastModeOff = "off"
)

var fastModes = []agent.OptionDef{
	{Id: fastModeOn, Name: "On", Description: "Ask the model service for its fast serving tier, which can cost more."},
	{Id: fastModeOff, Name: "Off", Default: true},
}

func fastModeGroup(current string) *leapmuxv1.AvailableOptionGroup {
	return agent.SelectGroup(contracts.HermesOptionFastMode, "Fast Mode", agent.OptionOrderProviderFirst, current, fastModes)
}

// Registration states how the Worker finds Hermes and which options it offers.
func Registration() agent.Registration {
	return viewerRegistration(agent.Registration{
		SharedGateway:       newGatewayOperator(),
		Memory:              agent.MemorySupport{StartText: agent.MemoryStartWithInput},
		OwnMemory:           agent.OwnMemory{Notes: agent.NoteReaderFunc(readNotes)},
		Fork:                agent.ForkSupport{ActiveSource: true, StoredSource: true},
		Provider:            leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES,
		Plugin:              hermesProvider{},
		Start:               Start,
		ProbeCatalog:        ProbeCatalog,
		UntrustFolder:       untrustFolder,
		Locator:             hermesLocator,
		OptionGroups:        []*leapmuxv1.AvailableOptionGroup{permissionModeGroup("")},
		AdditionalOptionIDs: []string{agent.OptionIDEffort, contracts.HermesOptionFastMode},
		ManagesEffort:       true,
		PermissionPresets: agent.PermissionPresets{
			// Hermes's smart approval is a setting of the whole profile, so LeapMux
			// offers no shortcut for it. See the package comment.
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: contracts.HermesPermissionModeYolo},
		},
		PermissionDefaults: agent.PermissionDefaults{
			Fallback:   contracts.HermesPermissionModeAsk,
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.HermesPermissionModeAsk},
		},
		EnvModelKey:  "LEAPMUX_HERMES_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_HERMES_DEFAULT_EFFORT",
		AgentDir:     new(agentDirSpec()),
	})
}
