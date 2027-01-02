package service

import (
	"context"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The response precedes startup, so describe the launch and the last live
// catalog. Only the running program can confirm its final settings.
func (svc *Service) agentLaunchWarnings(ctx context.Context, provider leapmuxv1.AgentProvider, requested, resolved OptionMap) []string {
	registry := svc.Agents.Registry()
	effortID := registry.EffortOptionID(provider)
	effort := requested[effortID]
	if requested[agent.OptionIDModel] == "" && effort == "" {
		return nil
	}

	model := resolved[agent.OptionIDModel]
	var warnings []string
	var groups []*leapmuxv1.AvailableOptionGroup
	if !agent.UsesAccountDefaultModel(model) {
		groups = loadCachedProviderOptionCatalog(ctx, svc.Queries, provider).groups
		models := optionids.GroupByID(groups, agent.OptionIDModel)
		if requested[agent.OptionIDModel] != "" && len(models.GetOptions()) > 0 && !registry.ModelGroupContains(models, provider, model) {
			warnings = append(warnings, fmt.Sprintf("The last model list from %s on this Worker does not include %q.", agentlabels.DisplayName(provider), model))
		}
	}
	if effort == "" {
		return warnings
	}

	level := resolved[effortID]
	if reg, ok := registry.Registration(provider); ok && reg.LaunchEffort != nil {
		level = reg.LaunchEffort(model, level)
	}
	switch {
	case level == "":
		warnings = append(warnings, fmt.Sprintf("The launch omits effort %q for model %q.", effort, model))
	case level != effort:
		warnings = append(warnings, fmt.Sprintf("The launch uses effort %q instead of %q for model %q.", level, effort, model))
	default:
		if known, offered := registry.EffortOffered(groups, provider, model, effort); known && !offered {
			warnings = append(warnings, fmt.Sprintf("The last model list from %s on this Worker does not offer effort %q for model %q.", agentlabels.DisplayName(provider), effort, model))
		}
	}
	return warnings
}
