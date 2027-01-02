package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestOpenAgentLaunchWarnings(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	for _, tc := range []struct {
		name, model, effort string
		cached              bool
		warnings            []string
	}{
		{"unknown effort", "sonnet", "persistent", false, []string{`The launch uses effort "high" instead of "persistent" for model "sonnet".`}},
		{"pinned version", "claude-sonnet-4-6", "low", true, nil},
		{"unknown model", "no-such-model", "low", true, []string{`The last model list from Claude Code on this Worker does not include "no-such-model".`}},
		{"no live catalog", "future-model", "low", false, nil},
		{"automatic", "sonnet", "auto", true, nil},
		{"ultracode", "sonnet", "ultracode", false, nil},
		{"no effort option", "haiku", "high", false, []string{`The launch omits effort "high" for model "haiku".`}},
		{"model and effort", "no-such-model", "ultracode", true, []string{
			`The last model list from Claude Code on this Worker does not include "no-such-model".`,
			`The launch uses effort "high" instead of "ultracode" for model "no-such-model".`,
		}},
		{"defaults", "", "", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t, withRegistry(newLaunchDefaultsRegistry(t, provider)))
			defer drainAllInFlight(svc)
			recordLaunchOptions(t, svc)
			if tc.cached {
				groups := svc.Agents.Registry().PreLaunchOptionGroups(provider, nil, "sonnet")
				recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, groups)
			}
			options := map[string]string{}
			if tc.model != "" {
				options[agent.OptionIDModel] = tc.model
			}
			if tc.effort != "" {
				options[agent.OptionIDEffort] = tc.effort
			}
			dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{WorkingDir: t.TempDir(), AgentProvider: provider, Options: options},
			}, w)
			require.Empty(t, w.errors)
			result := decodeResponse(t, w, &leapmuxv1.OpenAgentResponse{})
			require.NotEmpty(t, result.GetAgent().GetId())
			assert.Equal(t, tc.warnings, result.GetWarnings())
			if tc.model == "claude-sonnet-4-6" {
				groups := result.GetAgent().GetOptionGroups()
				assert.Equal(t, tc.model, optionids.CurrentValue(groups, agent.OptionIDModel))
				assert.Equal(t, tc.effort, optionids.CurrentValue(groups, agent.OptionIDEffort))
			}
		})
	}
}

// The last session can know a narrower range of efforts than the built-in list.
func TestOpenAgentLaunchWarningsFromLiveEfforts(t *testing.T) {
	t.Parallel()
	const provider = leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	svc, d, w := setupTestService(t, withRegistry(newLaunchDefaultsRegistry(t, provider)))
	defer drainAllInFlight(svc)
	recordLaunchOptions(t, svc)
	catalog := agent.ModelOptionGroup([]*agent.ModelInfo{{
		Id: "sonnet", SupportedEfforts: []*agent.EffortInfo{{Id: "high"}},
	}}, "sonnet", agent.EffortSubGroups)
	recordProviderOptionCatalog(t.Context(), svc.Queries, svc.Agents.Registry(), provider, []*leapmuxv1.AvailableOptionGroup{catalog})
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: t.TempDir(), AgentProvider: provider,
			Options: map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: "max"},
		},
	}, w)
	require.Empty(t, w.errors)
	response := decodeResponse(t, w, &leapmuxv1.OpenAgentResponse{})
	assert.Equal(t, []string{`The last model list from Claude Code on this Worker does not offer effort "max" for model "sonnet".`}, response.GetWarnings())
}
