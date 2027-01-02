package grok

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// grokStaticOptionGroups holds Grok's static session-mode group and the
// approval-mode group. The registration and the start both read this one
// value, so the static fallback and a running agent's fallback modes cannot
// drift. Grok Build 2.0 reports the same modes under the same names when a
// session opens, and that list then replaces this one.
var grokStaticOptionGroups = append(
	acp.StaticSecondaryGroup(acp.ModeChannelPermissionMode, grokSessionModes()),
	approvalModeGroup(""),
)

// grokLocator finds the Grok CLI on the user's PATH.
var grokLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD]...)

// Registration states everything the worker knows about Grok Build before any
// of its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Memory:      agent.MemorySupport{StartText: agent.MemoryStartWithInput},
		OwnMemory:   agent.OwnMemory{Notes: agent.NoteReaderFunc(readNotes)},
		Fork:        agent.ForkSupport{ActiveSource: true, StoredSource: true, DifferentDirectory: true, NewWorktree: true},
		Directories: agent.DirectorySupport{Fresh: true, Resume: true, CheckAtStart: true},
		Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD,
		Plugin:      grokProvider{},
		Start:       Start,
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(base, map[string]string{
				agent.OptionIDPermissionMode:     contracts.GrokModeAsk,
				contracts.GrokOptionApprovalMode: contracts.GrokApprovalModeAsk,
			}, agent.OptionIDModel, contracts.GrokConfigReasoningEffort)
		},
		ProbeCatalog: ProbeCatalog,
		Locator:      grokLocator,
		// Grok lists its models in config.toml and in its remote catalog, so the
		// session is the only source of the catalog.
		DefaultModels: nil,
		OptionGroups:  grokStaticOptionGroups,
		// The reasoning effort is a server-driven config option whose menu belongs
		// to the model, so it is known before the session reports it.
		AdditionalOptionIDs: []string{contracts.GrokConfigReasoningEffort},
		EffortOptionID:      contracts.GrokConfigReasoningEffort,
		// The approval mode starts at the safe default for every agent. A stored
		// value that matches no mode falls back to the same default at the start.
		ProviderOptionDefaults: map[string]string{contracts.GrokOptionApprovalMode: grokApprovalModes[0].id},
		// Grok's approval mode is a LeapMux option, because Grok never reports its
		// own, and each preset sets that option.
		PermissionPresets: agent.PermissionPresets{
			agent.PermissionPresetSmart:  {contracts.GrokOptionApprovalMode: contracts.GrokApprovalModeAuto},
			agent.PermissionPresetBypass: {contracts.GrokOptionApprovalMode: contracts.GrokApprovalModeAlwaysApprove},
		},
		PermissionDefaults: agent.PermissionDefaults{
			NewSession: map[string]string{agent.OptionIDPermissionMode: contracts.GrokModeDefault},
			Fallback:   contracts.GrokModeDefault,
		},
		EnvModelKey:  "LEAPMUX_GROK_DEFAULT_MODEL",
		EnvEffortKey: "LEAPMUX_GROK_DEFAULT_EFFORT",
	}
}
