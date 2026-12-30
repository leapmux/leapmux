package providers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/codex"
)

// TestPermissionPresets pins the standard permission presets of every provider:
// the settings change that Smart and Bypass select. The browser's permission
// shortcuts and `leapmux agent open|fork|set --permissions` read this one
// table through AgentInfo and the Worker, so a wrong value here selects the
// wrong mode in both.
//
// The table lists every provider, including one that offers no preset, so a
// new provider fails here until somebody decides its presets.
func TestPermissionPresets(t *testing.T) {
	t.Parallel()

	registry := Registry()
	mode := func(value string) map[string]string { return map[string]string{agent.OptionIDPermissionMode: value} }
	option := func(id, value string) map[string]string { return map[string]string{id: value} }
	openCodeBypass := agent.PermissionPresets{agent.PermissionPresetBypass: option(contracts.OpenCodeNativeOptionPermissions, contracts.OpenCodeNativePermissionModeAutoApprove)}

	want := map[leapmuxv1.AgentProvider]agent.PermissionPresets{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE: {
			agent.PermissionPresetSmart:  mode(contracts.ClaudeModeAuto),
			agent.PermissionPresetBypass: mode(contracts.ClaudeModeBypassPermissions),
		},
		// Codex sets the approval policy and the permission profile together.
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX: {
			agent.PermissionPresetSmart:  {agent.OptionIDPermissionMode: codex.ModeApproveForMe, contracts.CodexOptionPermissionProfile: codex.ProfileWorkspace},
			agent.PermissionPresetBypass: {agent.OptionIDPermissionMode: codex.ModeNever, contracts.CodexOptionPermissionProfile: codex.ProfileDangerFullAccess},
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT: {
			agent.PermissionPresetSmart:  mode(contracts.CopilotPermissionModeAssisted),
			agent.PermissionPresetBypass: mode(contracts.CopilotPermissionModeAllowAll),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE: openCodeBypass,
		// Pi has no permission-mode axis, so no preset has anything to set.
		leapmuxv1.AgentProvider_AGENT_PROVIDER_PI: nil,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE: {
			agent.PermissionPresetBypass: mode(contracts.ZCodeModeYolo),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI: {
			agent.PermissionPresetBypass: mode(contracts.OhMyPiApprovalModeYolo),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD: {
			agent.PermissionPresetSmart:  option(contracts.GrokOptionApprovalMode, contracts.GrokApprovalModeAuto),
			agent.PermissionPresetBypass: option(contracts.GrokOptionApprovalMode, contracts.GrokApprovalModeAlwaysApprove),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER: {
			agent.PermissionPresetSmart:  mode(contracts.QoderModeAuto),
			agent.PermissionPresetBypass: mode(contracts.QoderModeBypassPermissions),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS: {
			agent.PermissionPresetSmart:  option(contracts.DeepseekHarnessOptionPermissions, contracts.DeepseekHarnessPermissionPresetAuto),
			agent.PermissionPresetBypass: option(contracts.DeepseekHarnessOptionPermissions, contracts.DeepseekHarnessPermissionPresetDangerFullAccess),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE: {
			agent.PermissionPresetBypass: mode(contracts.CommandCodePermissionModeBypass),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_MUSE_CODE: {
			// Auto-review is LeapMux's mode for Muse's onRequest approval mode on its :auto-review profile.
			agent.PermissionPresetSmart:  mode("autoReview"),
			agent.PermissionPresetBypass: mode(contracts.MuseApprovalModeAllowAll),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI: {
			agent.PermissionPresetSmart:  mode(contracts.AntigravityModeAuto),
			agent.PermissionPresetBypass: mode(contracts.AntigravityModeBypass),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN: {
			agent.PermissionPresetSmart:  mode(contracts.DevinModeSmart),
			agent.PermissionPresetBypass: mode(contracts.DevinModeBypass),
		},
		leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES: {
			agent.PermissionPresetBypass: mode(contracts.HermesPermissionModeYolo),
		},
	}

	for _, provider := range agentlabels.AllProviders() {
		t.Run(agentlabels.DisplayName(provider), func(t *testing.T) {
			t.Parallel()
			expected, stated := want[provider]
			require.Truef(t, stated, "state the permission presets of %v in this table", provider)
			got := agent.PermissionPresets{}
			for _, preset := range registry.PermissionPresets(provider) {
				got[preset.GetKind()] = preset.GetOptions()
			}
			assert.Equal(t, len(got[agent.PermissionPresetSmart]) > 0, contracts.ProviderHasSmartPermissions[provider],
				"contracts/providers.json hasSmartPermissions must match the provider's Smart preset registration")
			assert.Equal(t, len(got) == 0, contracts.ProviderNeverAsksForPermission[provider],
				"contracts/providers.json neverAsksForPermission must match providers with no permission presets")
			if len(expected) == 0 {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, expected, got)
		})
	}
}
