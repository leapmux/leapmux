package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// sideChatSettings is what a helper starts with.
type sideChatSettings struct {
	provider leapmuxv1.AgentProvider
	options  OptionMap
}

// sideChatChoice reports whether the user can choose the option for a helper. An option that the provider
// drops or sets for a read-only helper is no choice, so a request can never change a permission.
func sideChatChoice(registry *agent.Registry, provider leapmuxv1.AgentProvider, id string) bool {
	const probe = "side-chat-choice"
	_, fixed := registry.SideQuestionOptions(provider, nil)[id]
	return !fixed && registry.SideQuestionOptions(provider, map[string]string{id: probe})[id] == probe
}

// sideChatChoices keeps the options that the user can choose, such as the model and the effort.
func sideChatChoices(registry *agent.Registry, provider leapmuxv1.AgentProvider, options OptionMap) OptionMap {
	chosen := OptionMap{}
	for id, value := range options {
		if value != "" && sideChatChoice(registry, provider, id) {
			chosen[id] = value
		}
	}
	return chosen
}

// startedSideChatOptions returns the choice that the helper reports. It drops an option that the helper does not report,
// as a restart of an agent does, because the helper runs without it. A helper without a report keeps the planned options.
func startedSideChatOptions(registry *agent.Registry, planned sideChatSettings, groups []*leapmuxv1.AvailableOptionGroup) OptionMap {
	options := planned.options
	if reported := OptionMap(agent.CurrentOptions(groups)); len(reported) > 0 {
		options = reconcileOrphanedOptions(registry, planned.provider, mergeOptions(options, reported), surfacedOptions(reported))
	}
	return sideChatChoices(registry, planned.provider, options)
}

// withEffortOptionOf moves the well-known "effort" to the effort option of the provider. A client that knows no
// provider sends the well-known ID, and the launch of an agent stores it until the session reports its own option.
func withEffortOptionOf(registry *agent.Registry, provider leapmuxv1.AgentProvider, options OptionMap) OptionMap {
	id := registry.EffortOptionID(provider)
	effort, present := options[agent.OptionIDEffort]
	if id == agent.OptionIDEffort || !present {
		return options
	}
	out := options.Clone()
	delete(out, agent.OptionIDEffort)
	if out[id] == "" {
		out[id] = effort
	}
	return out
}

// resolveSideChatSettings applies the choice of the user to the options of sideChatBaseOptions. The options of one
// provider never reach another one.
func (svc *Service) resolveSideChatSettings(ctx context.Context, caller channel.Caller, agentRow db.Agent, req *leapmuxv1.AskSideChatRequest) (sideChatSettings, error) {
	registry := svc.Agents.Registry()
	provider := req.GetProvider()
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		provider = agentRow.AgentProvider
	}
	if !registry.SupportsSideQuestion(provider) {
		return sideChatSettings{}, &rpcStatusError{code: codes.FailedPrecondition, message: "this agent provider cannot answer in a side chat, so choose another one"}
	}
	requested := withEffortOptionOf(registry, provider, req.GetOptions())
	for id, value := range requested {
		if value == "" || containsNull(value) || !sideChatChoice(registry, provider, id) {
			return sideChatSettings{}, invalidArgument(fmt.Sprintf("a side chat cannot set the option %q", id))
		}
	}

	base, err := svc.sideChatBaseOptions(ctx, caller, agentRow, req, provider)
	if err != nil {
		return sideChatSettings{}, err
	}
	base = withEffortOptionOf(registry, provider, base)
	settings := sideChatSettings{provider: provider, options: mergeOptions(base, requested)}
	effortID := registry.EffortOptionID(provider)
	model, effort := settings.options[agent.OptionIDModel], settings.options[effortID]
	sameModel := registry.NormalizeModelID(provider, model) == registry.NormalizeModelID(provider, base[agent.OptionIDModel])
	// The last turn or the agent runs this pair already, also when no catalog lists its model.
	if sameModel && effort == base[effortID] {
		return settings, nil
	}

	// Only a catalog that the CLI of the provider reported on this Worker can refuse a model. Without one, only the
	// helper knows whether the model exists.
	catalogs := [][]*leapmuxv1.AvailableOptionGroup{loadCachedProviderOptionCatalog(ctx, svc.Queries, provider).groups}
	if provider == agentRow.AgentProvider {
		catalogs = append(catalogs, parseOptionGroups(agentRow.OptionGroups))
	}
	modelsKnown, modelListed := false, false
	for _, groups := range catalogs {
		models := optionids.GroupByID(groups, agent.OptionIDModel)
		modelsKnown = modelsKnown || len(models.GetOptions()) > 0
		modelListed = modelListed || registry.ModelGroupContains(models, provider, model)
	}
	if !sameModel && modelsKnown && !modelListed {
		return sideChatSettings{}, invalidArgument(fmt.Sprintf("this Worker does not offer the model %q", model))
	}
	if effort == "" {
		return settings, nil
	}
	if !modelsKnown {
		catalogs = append(catalogs, registry.PreLaunchOptionGroups(provider, nil, model))
	}
	effortKnown, effortOffered := false, false
	for _, groups := range catalogs {
		known, offered := registry.EffortOffered(groups, provider, model, effort)
		effortKnown, effortOffered = effortKnown || known, effortOffered || offered
	}
	switch {
	case effortOffered:
	case requested[effortID] == "":
		// The effort belongs to the earlier model, and a level that the new one lacks can stop the helper at its start.
		delete(settings.options, effortID)
	case effortKnown:
		return sideChatSettings{}, invalidArgument(fmt.Sprintf("the model %q does not offer the effort %q", model, effort))
	}
	return settings, nil
}

// sideChatBaseOptions returns the options that the request changes. A follow-up with options changes those of the last
// turn when the same agent and provider answered it: the app sends back what that helper reported, and a catalog can
// list this model under another ID. Every other request changes the options of the agent, or the launch defaults of
// another provider.
func (svc *Service) sideChatBaseOptions(ctx context.Context, caller channel.Caller, agentRow db.Agent, req *leapmuxv1.AskSideChatRequest, provider leapmuxv1.AgentProvider) (OptionMap, error) {
	if req.GetCreate() == nil && len(req.GetOptions()) > 0 {
		last, err := svc.Queries.GetLastSideChatTurnSettings(ctx, req.GetChatId())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read the settings of the last side chat turn: %w", err)
		}
		if err == nil && last.AgentID == agentRow.ID && last.AgentProvider == provider {
			return parseOptions(last.Options), nil
		}
	}
	registry := svc.Agents.Registry()
	if provider == agentRow.AgentProvider {
		return loadOptions(registry, agentRow.Options, provider), nil
	}
	defaults, _ := svc.applyDefaultModelAndEffort(ctx, svc.launchDefault(ctx, caller, launchDefaultNewAgent), provider, nil, nil, nil, nil)
	return resolveLaunchOptions(registry, defaults, provider, false).Options, nil
}
