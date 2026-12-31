package codex

import (
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
)

// The permission modes of Codex. Each is the native approval policy that Codex
// receives, except Approve for Me, which maps to the on-request policy with the
// auto-review reviewer. codexApprovalWire defines that mapping.
const (
	ModeAskForApproval = "on-request"
	ModeUnlessTrusted  = "untrusted"
	ModeApproveForMe   = "auto-review"
	ModeNever          = "never"
)

// DefaultPermissionMode applies to a new Codex agent. LeapMux owns this default.
// The browser reads the other option defaults from contracts/codex-protocol.json.
const DefaultPermissionMode = ModeAskForApproval

// The built-in permission profiles. permissionProfile/list reports them beside the
// user-defined profiles of config.toml. No preset selects ProfileReadOnly.
const (
	ProfileWorkspace        = ":workspace"
	ProfileReadOnly         = ":read-only"
	ProfileDangerFullAccess = ":danger-full-access"
)

// codexBuiltinProfiles holds the display name and the description of each built-in
// profile. The static option group offers these three, and a live catalog gives
// them the same names, so a profile reads the same before and after discovery.
var codexBuiltinProfiles = []*leapmuxv1.AvailableOption{
	{Id: ProfileWorkspace, Name: "Workspace", Description: "Read and edit files in the working folder, and run commands. Network access and edits outside the working folder need approval."},
	{Id: ProfileReadOnly, Name: "Read Only", Description: "Read files in the working folder. Edits and network access need approval."},
	{Id: ProfileDangerFullAccess, Name: "Full Access", Description: "Edit any file and use the network, with no sandbox."},
}

// codexStaticOptionGroups holds the option groups that do not depend on the model catalog.
// Registration and Agent.OptionGroups read this value and offer the same template.
// A live agent offers only the approval policies that its requirements allow.
// It replaces the permission profiles with the list that Codex reports.
var codexStaticOptionGroups = []*leapmuxv1.AvailableOptionGroup{
	{
		Id:           contracts.CodexOptionServiceTier,
		Label:        "Fast Mode",
		DefaultValue: contracts.CodexOptionDefaultServiceTier,
		Mutable:      true,
		Order:        agent.OptionOrderProviderFirst,
		Options: []*leapmuxv1.AvailableOption{
			{Id: ServiceTierFast, Name: "On", Description: "Use Codex fast mode for future turns"},
			{Id: contracts.CodexOptionDefaultServiceTier, Name: "Off", Description: "Use the normal/default service tier"},
		},
	},
	{
		Id:           contracts.CodexOptionCollaborationMode,
		Label:        "Workflow",
		DefaultValue: contracts.CodexOptionDefaultCollaborationMode,
		Mutable:      true,
		Order:        agent.OptionOrderProviderSecond,
		Options: []*leapmuxv1.AvailableOption{
			{Id: CollaborationDefault, Name: "Default"},
			{Id: CollaborationPlan, Name: "Plan Mode"},
		},
	},
	{
		Id:           agent.OptionIDPermissionMode,
		Label:        "Approval Policy",
		DefaultValue: DefaultPermissionMode,
		Mutable:      true,
		Order:        agent.OptionOrderPermissionMode,
		Options: []*leapmuxv1.AvailableOption{
			{Id: ModeAskForApproval, Name: "Ask for Approval", Description: "Codex asks you before an action that its permissions do not allow."},
			{Id: ModeApproveForMe, Name: "Approve for Me", Description: "A reviewer agent approves or denies each request that would ask you. Each review uses model tokens."},
			{Id: ModeUnlessTrusted, Name: "Ask Unless Trusted", Description: "Codex asks you before each command that no trusted rule allows."},
			{Id: ModeNever, Name: "Never Ask", Description: "Codex never asks. An action that its permissions do not allow fails."},
		},
	},
	{
		Id:           contracts.CodexOptionPermissionProfile,
		Label:        "Permissions",
		DefaultValue: contracts.CodexOptionDefaultPermissionProfile,
		Mutable:      true,
		Order:        agent.OptionOrderProviderThird,
		Options:      codexBuiltinProfiles,
	},
}

// codexLocator finds the Codex CLI on the user's PATH, the preferred name first.
// contracts/codex-protocol.json lists the names and states why each one exists.
// The E2E suite reads the same list to decide whether the worker can start Codex.
var codexLocator = launch.Binaries(contracts.ProviderExecutables[leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX]...)

// codexPermissionPresets returns Codex's two presets, in new maps. Each one sets the
// approval policy and the permission profile together:
//   - Smart selects Approve for Me with the workspace profile. Upstream Codex calls
//     this mode Approve for me.
//   - Bypass selects Never Ask with full access. Upstream Codex calls this mode Full
//     access. The standing approval answers permission requests while it holds.
//
// A plan approval carries only a permission mode, and PlanApprovalOptions finds the
// complete preset through it, so each preset sets a permission mode of its own.
func codexPermissionPresets() agent.PermissionPresets {
	return agent.PermissionPresets{
		agent.PermissionPresetSmart: {
			agent.OptionIDPermissionMode:           ModeApproveForMe,
			contracts.CodexOptionPermissionProfile: ProfileWorkspace,
		},
		agent.PermissionPresetBypass: {
			agent.OptionIDPermissionMode:           ModeNever,
			contracts.CodexOptionPermissionProfile: ProfileDangerFullAccess,
		},
	}
}

// Registration states everything the worker knows about Codex before any of
// its agents runs.
func Registration() agent.Registration {
	return agent.Registration{
		Memory:      agent.MemorySupport{StartText: agent.MemoryStartNative, KeepsBlocks: true},
		OwnMemory:   agent.OwnMemory{StartsWithout: true, Notes: agent.NoteReaderFunc(readNotes)},
		Fork:        agent.ForkSupport{ActiveSource: true, StoredSource: true, DifferentDirectory: true, NewWorktree: true},
		Directories: agent.DirectorySupport{Fresh: true, Resume: true, CheckAtStart: true, Fork: true},
		Provider:    leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		Plugin:      codexProvider{},
		Start:       Start,
		SideQuestionOptions: func(base map[string]string) map[string]string {
			return agent.CopySideQuestionOptions(base, map[string]string{
				agent.OptionIDPermissionMode:           ModeNever,
				contracts.CodexOptionPermissionProfile: ProfileReadOnly,
				contracts.CodexOptionCollaborationMode: CollaborationDefault,
			}, agent.OptionIDModel, agent.OptionIDEffort, contracts.CodexOptionServiceTier)
		},
		ProbeCatalog:        ProbeCatalog,
		CredentialVariables: []string{"OPENAI_API_KEY", "CODEX_API_KEY"},
		Locator:             codexLocator,
		DefaultModels:       codexDefaultModels,
		OptionGroups:        codexStaticOptionGroups,
		// The static option groups declare the provider axes except effort.
		// The model catalog supplies effort, so declare that axis here.
		AdditionalOptionIDs: []string{agent.OptionIDEffort},
		// Set the provider defaults in a new agent's launch options.
		// resolveProviderDefaults applies them for every provider.
		ProviderOptionDefaults: codexOptionDefaults(),
		// PlanApprovalOptions and the standing approval of the bypass preset read the
		// same presets.
		PermissionPresets: codexPermissionPresets(),
		// Codex has no new-session safe default: Ask for Approval already asks.
		PermissionDefaults: agent.PermissionDefaults{
			Fallback: DefaultPermissionMode,
		},
		FixedPermissionModes: true,
		EnvModelKey:          "LEAPMUX_CODEX_DEFAULT_MODEL",
		EnvEffortKey:         "LEAPMUX_CODEX_DEFAULT_EFFORT",
	}
}
