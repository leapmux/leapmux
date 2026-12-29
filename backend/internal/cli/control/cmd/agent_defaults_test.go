package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

func TestAgentDefaults_ReadAndFilter(t *testing.T) {
	machine := newFakeMemory()
	machine.launchDefaults = &leapmuxv1.LaunchDefaults{
		NewTabs: &leapmuxv1.LaunchDefault{
			Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Model:      "gpt-5.5",
			Effort:     "high",
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
		},
		OpenedByAgents: &leapmuxv1.LaunchDefault{
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_AGENT_DEFAULT,
		},
		NewAutomations: &leapmuxv1.LaunchDefault{
			Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Model:      "sonnet",
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
		},
	}
	machine.launchDefaultsChangeID = "chg-1"
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// Read all contexts (JSON and text).
	data := runControl(t, "agent", "defaults").Data(t)
	assert.Equal(t, map[string]any{"provider": "codex", "model": "gpt-5.5", "effort": "high", "permissions": "smart"}, data["new_tabs"])
	assert.Equal(t, map[string]any{"permissions": "default"}, data["opened_by_agents"])
	assert.Equal(t, map[string]any{"provider": "claude-code", "model": "sonnet", "permissions": "bypass"}, data["new_automations"])

	text := runControlText(t, "agent", "defaults").Stdout
	assert.Contains(t, text, "new tabs: codex, model=gpt-5.5, effort=high, permissions=smart")
	assert.Contains(t, text, "opened by agents: permissions=default")
	assert.Contains(t, text, "new automations: claude-code, model=sonnet, permissions=bypass")

	// Read filtered contexts.
	filtered := runControl(t, "agent", "defaults", "--context", "new-tabs", "--context", "new-automations").Data(t)
	assert.Contains(t, filtered, "new_tabs")
	assert.NotContains(t, filtered, "opened_by_agents")
	assert.Contains(t, filtered, "new_automations")

	// No SetLaunchDefaults calls on read.
	assert.Empty(t, called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure))
}

func TestAgentDefaults_PartialEditRefreshesAndPassesExpectedChangeID(t *testing.T) {
	machine := newFakeMemory()
	machine.launchDefaults = &leapmuxv1.LaunchDefaults{
		NewTabs: &leapmuxv1.LaunchDefault{
			Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Model:      "gpt-5.5",
			Effort:     "high",
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
		},
		OpenedByAgents: &leapmuxv1.LaunchDefault{
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
		},
		NewAutomations: &leapmuxv1.LaunchDefault{
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART,
		},
	}
	machine.launchDefaultsChangeID = "chg-42"
	startMemoryTab(t, machine)

	// Partial edit inside a tab (inTab == true): must refresh explicitly and send ExpectedChangeId.
	data := runControl(t, "agent", "defaults", "--context", "new-tabs", "--effort", "xhigh").Data(t)
	assert.Equal(t, map[string]any{"provider": "codex", "model": "gpt-5.5", "effort": "xhigh", "permissions": "smart"}, data["new_tabs"])

	storeCalls := called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure)
	require.NotEmpty(t, storeCalls)
	assert.True(t, storeCalls[len(storeCalls)-1].GetRefresh(), "non-reset write must explicitly refresh account store")

	setCalls := called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure)
	require.Len(t, setCalls, 1)
	assert.Equal(t, "chg-42", setCalls[0].GetExpectedChangeId())
	require.NotNil(t, setCalls[0].GetDefaults().GetNewTabs())
	assert.Nil(t, setCalls[0].GetDefaults().GetOpenedByAgents())
	assert.Nil(t, setCalls[0].GetDefaults().GetNewAutomations())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, setCalls[0].GetDefaults().GetNewTabs().GetProvider())
	assert.Equal(t, "gpt-5.5", setCalls[0].GetDefaults().GetNewTabs().GetModel())
	assert.Equal(t, "xhigh", setCalls[0].GetDefaults().GetNewTabs().GetEffort())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART, setCalls[0].GetDefaults().GetNewTabs().GetPermission())
}

func TestAgentDefaults_SwitchProviderClearAndReset(t *testing.T) {
	machine := newFakeMemory()
	machine.launchDefaults = &leapmuxv1.LaunchDefaults{
		NewTabs: &leapmuxv1.LaunchDefault{
			Provider:   leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
			Model:      "gpt-5.5",
			Effort:     "high",
			Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS,
		},
		OpenedByAgents: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
		NewAutomations: &leapmuxv1.LaunchDefault{Permission: leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART},
	}
	machine.launchDefaultsChangeID = "chg-10"
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	// Switching provider clears stale model and effort while keeping permissions.
	switched := runControl(t, "agent", "defaults", "--context", "new-tabs", "--provider", "claude").Data(t)
	assert.Equal(t, map[string]any{"provider": "claude-code", "permissions": "bypass"}, switched["new_tabs"])

	// Set model and effort, then clear only model with "none", then clear only effort with "".
	runControl(t, "agent", "defaults", "--context", "new-tabs", "--model", "opus", "--effort", "max").Data(t)
	clearedModel := runControl(t, "agent", "defaults", "--context", "new-tabs", "--model", "none").Data(t)
	assert.Equal(t, map[string]any{"provider": "claude-code", "effort": "max", "permissions": "bypass"}, clearedModel["new_tabs"])

	clearedEffort := runControl(t, "agent", "defaults", "--context", "new-tabs", "--effort", "").Data(t)
	assert.Equal(t, map[string]any{"provider": "claude-code", "permissions": "bypass"}, clearedEffort["new_tabs"])

	// --provider none clears provider, model, and effort while keeping permission.
	runControl(t, "agent", "defaults", "--context", "new-tabs", "--model", "sonnet", "--effort", "high").Data(t)
	clearedProv := runControl(t, "agent", "defaults", "--context", "new-tabs", "--provider", "none").Data(t)
	assert.Equal(t, map[string]any{"permissions": "bypass"}, clearedProv["new_tabs"])

	// --reset resets targeted context(s) to unset provider/model/effort and smart permissions without ExpectedChangeId.
	resetOut := runControl(t, "agent", "defaults", "--context", "new-tabs,new-automations", "--reset").Data(t)
	assert.Equal(t, map[string]any{"permissions": "smart"}, resetOut["new_tabs"])
	assert.Equal(t, map[string]any{"permissions": "smart"}, resetOut["new_automations"])

	setCalls := called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure)
	last := setCalls[len(setCalls)-1]
	assert.Nil(t, last.ExpectedChangeId, "--reset must omit ExpectedChangeId")
	require.NotNil(t, last.GetDefaults().GetNewTabs())
	assert.Nil(t, last.GetDefaults().GetOpenedByAgents())
	require.NotNil(t, last.GetDefaults().GetNewAutomations())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_SMART, last.GetDefaults().GetNewTabs().GetPermission())
}

func TestAgentDefaults_AgentAppliesImmediately(t *testing.T) {
	machine := newFakeMemory()
	machine.byAgent = true
	machine.launchDefaultsChangeID = "chg-7"
	startMemoryTab(t, machine)

	out := runControl(t, "agent", "defaults", "--context", "new-automations", "--provider", "codex", "--model", "gpt-5.5", "--permissions", "bypass").Data(t)
	assert.Equal(t, map[string]any{"provider": "codex", "model": "gpt-5.5", "permissions": "bypass"}, out["new_automations"])

	setCalls := called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure)
	require.Len(t, setCalls, 1)
	assert.Equal(t, "chg-7", setCalls[0].GetExpectedChangeId())
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, setCalls[0].GetDefaults().GetNewAutomations().GetProvider())
	assert.Equal(t, "gpt-5.5", setCalls[0].GetDefaults().GetNewAutomations().GetModel())
	assert.Equal(t, leapmuxv1.DefaultPermission_DEFAULT_PERMISSION_BYPASS, setCalls[0].GetDefaults().GetNewAutomations().GetPermission())
}

func TestAgentDefaults_FlagValidationErrors(t *testing.T) {
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	cases := [][]string{
		{"--context", "unknown"},
		{"--permissions", "allow-all"},
		{"--permissions", "smart"},                                          // missing --context
		{"--context", "new-tabs", "--reset", "--permissions", "bypass"},     // --reset + mutation flag
		{"--context", "new-tabs", "--provider", "none", "--model", "opus"},  // clearing provider + setting model
		{"--context", "new-tabs", "--provider", "none", "--effort", "high"}, // clearing provider + setting effort
		{"--context", "new-tabs", "--provider", "not-a-provider"},           // unknown provider
		{"--context", "new-tabs", "--model", "opus"},                        // model without provider
		{"--context", "new-tabs", "--effort", "high"},                       // effort without provider
	}
	for _, args := range cases {
		runControl(t, append([]string{"agent", "defaults"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Empty(t, called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure))
}

func TestAgentDefaults_NilDefaultsAgentReadErrorSanitizeAndNoDuplicateRefresh(t *testing.T) {
	// 1. Nil stored defaults normalize to smart across all three contexts, and initial write sends
	// a non-nil empty ExpectedChangeId ("") without repeating GetAccountStore outside a tab.
	machine := newFakeMemory()
	startMemory(t, map[string]*fakeMemory{"worker-A": machine}, onlineWorkers("worker-A")...)

	readData := runControl(t, "agent", "defaults").Data(t)
	assert.Equal(t, map[string]any{"permissions": "smart"}, readData["new_tabs"])
	assert.Equal(t, map[string]any{"permissions": "smart"}, readData["opened_by_agents"])
	assert.Equal(t, map[string]any{"permissions": "smart"}, readData["new_automations"])

	beforeStoreCalls := len(called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure))
	runControl(t, "agent", "defaults", "--context", "new-tabs", "--permissions", "bypass").Data(t)
	afterStoreCalls := len(called[*leapmuxv1.GetAccountStoreRequest](machine, leapmuxv1connect.WorkerPrivateServiceGetAccountStoreProcedure))
	assert.Equal(t, beforeStoreCalls+1, afterStoreCalls, "outside a tab, withMemory's refreshed store is reused without a second GetAccountStore")
	setCalls := called[*leapmuxv1.SetLaunchDefaultsRequest](machine, leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure)
	require.Len(t, setCalls, 1)
	require.NotNil(t, setCalls[0].ExpectedChangeId, "initial non-reset write must send non-nil empty ExpectedChangeId")
	assert.Equal(t, "", *setCalls[0].ExpectedChangeId)

	// 2. Agent tab can read launch defaults cleanly, and Worker RPC failures on write propagate.
	agentMachine := newFakeMemory()
	agentMachine.byAgent = true
	agentMachine.failure = map[string]*titleFailure{
		leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure: {code: 10, message: "Somebody changed this meanwhile."},
	}
	startMemoryTab(t, agentMachine)
	agentRead := runControl(t, "agent", "defaults").Data(t)
	assert.Equal(t, map[string]any{"permissions": "smart"}, agentRead["new_tabs"])
	runControl(t, "agent", "defaults", "--context", "new-tabs", "--permissions", "bypass").requireFailure(t, cli.CodeConflict)

	// 3. RenderText sanitizes ANSI escape sequences in model/effort.
	var rendered strings.Builder
	res := agentDefaultsResult{
		NewTabs: &launchDefaultRow{Provider: "codex", Model: "gpt\x1b[31m-evil", Effort: "hi\x1b]0;title\agh", Permissions: "smart"},
	}
	require.NoError(t, res.RenderText(&rendered))
	assert.NotContains(t, rendered.String(), "\x1b")

	// 4. Removed --prefer-permissions flag on `agent open` stays rejected.
	runControl(t, "agent", "open", "--prefer-permissions", "smart").requireFailure(t, cli.CodeUsage)
}
