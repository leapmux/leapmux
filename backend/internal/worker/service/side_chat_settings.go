package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// sideChatSettings is what a helper starts with.
type sideChatSettings struct {
	provider leapmuxv1.AgentProvider
	options  OptionMap
}

// sideChatRunSettings is the choice behind an answer, as the card shows it.
type sideChatRunSettings struct {
	model string
	// options holds only what the user can choose, such as the model and the effort.
	options OptionMap
}

// sideChatChoice reports whether the user can choose the option for a helper. An option that the provider
// drops or sets for a read-only helper is no choice, so a request can never change a permission.
func sideChatChoice(registry *agent.Registry, provider leapmuxv1.AgentProvider, id string) bool {
	const probe = "side-chat-choice"
	_, fixed := registry.SideQuestionOptions(provider, nil)[id]
	return !fixed && registry.SideQuestionOptions(provider, map[string]string{id: probe})[id] == probe
}

func sideChatRunSettingsOf(registry *agent.Registry, provider leapmuxv1.AgentProvider, options OptionMap) sideChatRunSettings {
	chosen := OptionMap{}
	for id, value := range options {
		if value != "" && sideChatChoice(registry, provider, id) {
			chosen[id] = value
		}
	}
	return sideChatRunSettings{model: chosen[agent.OptionIDModel], options: chosen}
}

// startedSideChatSettings reads what the helper reports. An option that it does not report keeps its planned value.
func startedSideChatSettings(registry *agent.Registry, planned sideChatSettings, groups []*leapmuxv1.AvailableOptionGroup) *sideChatRunSettings {
	started := sideChatRunSettingsOf(registry, planned.provider, mergeOptions(planned.options, agent.CurrentOptions(groups)))
	return &started
}

// resolveSideChatSettings applies the choice of the user. The model and the effort of one provider never reach
// another one: with another provider, the choice stands on the launch defaults of that provider.
func (svc *Service) resolveSideChatSettings(ctx context.Context, agentRow db.Agent, req *leapmuxv1.AskSideChatRequest) (sideChatSettings, error) {
	registry := svc.Agents.Registry()
	provider := req.GetProvider()
	if provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		provider = agentRow.AgentProvider
	}
	if !registry.SupportsSideQuestion(provider) {
		return sideChatSettings{}, &rpcStatusError{code: codes.FailedPrecondition, message: "this agent provider cannot answer in a side chat, so choose another one"}
	}
	requested := OptionMap(req.GetOptions())
	for id, value := range requested {
		if value == "" || containsNull(value) || !sideChatChoice(registry, provider, id) {
			return sideChatSettings{}, sideChatInvalid(fmt.Sprintf("a side chat cannot set the option %q", id))
		}
	}

	var options OptionMap
	if provider == agentRow.AgentProvider {
		options = loadOptions(registry, agentRow.Options, provider)
	} else {
		options = resolveLaunchOptions(registry, nil, provider, false).Options
	}
	previousModel := options[agent.OptionIDModel]
	options = mergeOptions(options, requested)
	model, effort := options[agent.OptionIDModel], options[agent.OptionIDEffort]

	// The catalogs that the CLI of the provider reported on this Worker. Without one, only the helper knows
	// whether the model exists.
	var catalogs [][]*leapmuxv1.AvailableOptionGroup
	if cached := loadCachedProviderOptionCatalogs(ctx, svc.Queries)[provider].groups; len(cached) > 0 {
		catalogs = append(catalogs, registry.PreLaunchOptionGroups(provider, cached, model))
	}
	if provider == agentRow.AgentProvider {
		if groups := parseOptionGroups(agentRow.OptionGroups); len(groups) > 0 {
			catalogs = append(catalogs, groups)
		}
	}
	modelListed, modelKnown, effortKnown, effortListed := false, false, false, false
	for _, groups := range catalogs {
		if models := optionids.GroupByID(groups, agent.OptionIDModel); len(models.GetOptions()) > 0 {
			modelKnown = true
			modelListed = modelListed || registry.ModelGroupContains(models, provider, model)
		}
		if registry.ModelEffortKnown(groups, provider, model) {
			effortKnown = true
			effortListed = effortListed || registry.EffortSupportedByModel(groups, provider, model, effort)
		}
	}
	// A follow-up repeats what an earlier helper reported, which a catalog can list under another ID.
	repeated, err := svc.repeatsSideChatChoice(ctx, req, provider)
	if err != nil {
		return sideChatSettings{}, err
	}
	if repeated {
		return sideChatSettings{provider: provider, options: options}, nil
	}
	if requested[agent.OptionIDModel] != "" && model != previousModel && modelKnown && !modelListed {
		return sideChatSettings{}, sideChatInvalid(fmt.Sprintf("this Worker does not offer the model %q", model))
	}
	if effort != "" && effortKnown && !effortListed {
		if requested[agent.OptionIDEffort] != "" {
			return sideChatSettings{}, sideChatInvalid(fmt.Sprintf("the model %q does not offer the effort %q", model, effort))
		}
		// The effort of the agent belongs to its own model.
		delete(options, agent.OptionIDEffort)
	}
	return sideChatSettings{provider: provider, options: options}, nil
}

// repeatsSideChatChoice reports whether the request has the provider and the options of the last turn.
func (svc *Service) repeatsSideChatChoice(ctx context.Context, req *leapmuxv1.AskSideChatRequest, provider leapmuxv1.AgentProvider) (bool, error) {
	if req.GetCreate() != nil || len(req.GetOptions()) == 0 {
		return false, nil
	}
	settings, err := svc.Queries.GetLastSideChatTurnSettings(ctx, req.GetChatId())
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the settings of the last side chat turn: %w", err)
	}
	return settings.AgentProvider == provider && maps.Equal(parseOptions(settings.Options), OptionMap(req.GetOptions())), nil
}
