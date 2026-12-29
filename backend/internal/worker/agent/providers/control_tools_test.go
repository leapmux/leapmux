package providers

import (
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude"
	"github.com/stretchr/testify/assert"
)

// TestOnlyClaudeSelfDisplaysAControlTool pins that every provider but Claude
// echoes no control answer, and so defers to the synthesized display row. Claude's
// own set is pinned by TestIsSelfDisplayingControlTool in its package.
func TestOnlyClaudeSelfDisplaysAControlTool(t *testing.T) {
	t.Parallel()

	registry := Registry()
	for _, provider := range registry.Providers() {
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE {
			continue
		}
		plugin := registry.Plugin(provider)
		for _, tool := range []string{claude.ToolNameAskUserQuestion, claude.ToolNameExitPlanMode} {
			assert.Falsef(t, plugin.IsSelfDisplayingControlTool(tool), "%s: %s", provider, tool)
		}
	}
	assert.False(t, agent.ProviderDefaults{}.IsSelfDisplayingControlTool(claude.ToolNameAskUserQuestion))
}

// TestOnlyCodexSynthesizesAnInterruptNotice pins that every provider but Codex
// surfaces its interrupt in its own transcript, so it returns no synthetic row
// text. Codex's text is pinned by TestSyntheticInterruptNotice in its package.
func TestOnlyCodexSynthesizesAnInterruptNotice(t *testing.T) {
	t.Parallel()

	registry := Registry()
	for _, provider := range registry.Providers() {
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX {
			continue
		}
		assert.Emptyf(t, registry.Plugin(provider).SyntheticInterruptNotice(), "%s", provider)
	}
	assert.Empty(t, agent.ProviderDefaults{}.SyntheticInterruptNotice())
}

// TestOnlyThePlanModeProvidersReadAPlanModeTool pins provider-owned tool-name
// interpretation: a provider without a plan mode classifies no plan-mode tool name.
// Shared service code consumes only these provider-neutral classifications, so
// provider wire names do not leak back into service-level plan-mode policy.
//
// Claude, Codex, ZCode, Kimi Code, MiMo Code, CodeBuddy Code, Qoder CLI, and
// Antigravity CLI each pin their own reading in their own package. ZCode, Kimi
// Code, CodeBuddy and Qoder are here although their tools are their own: their
// names equal Claude's. MiMo reads its own `plan_exit` approval.
func TestOnlyThePlanModeProvidersReadAPlanModeTool(t *testing.T) {
	t.Parallel()

	planModeProviders := map[leapmuxv1.AgentProvider]bool{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE:     true,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX:           true,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE:           true,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER:           true,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI: true,
	}
	registry := Registry()
	tools := []string{
		claude.ToolNameEnterPlanMode,
		claude.ToolNameExitPlanMode,
		contracts.CodexControlToolPlanModePrompt,
	}
	for _, provider := range registry.Providers() {
		if planModeProviders[provider] {
			continue
		}
		for _, tool := range tools {
			assert.Equalf(t, agent.PlanModeControlNone, registry.Plugin(provider).PlanModeControl(tool), "%s: %s", provider, tool)
		}
	}
	for _, tool := range tools {
		assert.Equal(t, agent.PlanModeControlNone, agent.ProviderDefaults{}.PlanModeControl(tool), tool)
	}
}

// TestProvidersWithLocalPlanApprovalSettings checks the providers that
// supply local settings for a plan approval. Their packages test the settings.
func TestProvidersWithLocalPlanApprovalSettings(t *testing.T) {
	t.Parallel()

	registry := Registry()
	for _, provider := range append(agentlabels.AllProviders(), leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED) {
		if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_ANTIGRAVITY_CLI ||
			provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_QODER || provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS {
			continue
		}
		assert.Empty(t, registry.Plugin(provider).PlanApprovalOptions(""), "provider %v has no local plan approval settings", provider)
	}
}

// TestPlanApprovalOptionsPrecedeExitOnlyOutsideThePermissionModeOfPlan checks each
// provider that takes the options of a plan approval before the approval. Its
// permission mode must not hold plan mode, or the options would end plan mode while
// the exit still waits.
func TestPlanApprovalOptionsPrecedeExitOnlyOutsideThePermissionModeOfPlan(t *testing.T) {
	t.Parallel()

	registry := Registry()
	var precede []leapmuxv1.AgentProvider
	for _, provider := range registry.Providers() {
		plugin := registry.Plugin(provider)
		if !plugin.PlanApprovalOptionsPrecedeExit() {
			continue
		}
		precede = append(precede, provider)
		assert.Empty(t, plugin.PlanModePermissionMode(agent.PlanModeControlEnter), "%v enters plan mode through its permission mode", provider)
		assert.Empty(t, plugin.PlanModePermissionMode(agent.PlanModeControlExit), "%v leaves plan mode through its permission mode", provider)
		assert.NotEmpty(t, plugin.PlanExecutionOptions(""), "a fresh session of %v leaves plan mode through a setting of its own", provider)
	}
	assert.Equal(t, []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_GITHUB_COPILOT,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI,
	}, precede)
	assert.False(t, agent.ProviderDefaults{}.PlanApprovalOptionsPrecedeExit())
}

// The permission mode of the approval ends plan mode in the fresh session of a provider
// whose permission mode holds plan mode. An approval without a mode changes nothing.
func TestPlanExecutionOptionsDefaultToThePermissionMode(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: "acceptEdits"}, agent.ProviderDefaults{}.PlanExecutionOptions("acceptEdits"))
	assert.Empty(t, agent.ProviderDefaults{}.PlanExecutionOptions(""))
}
