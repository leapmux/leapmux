package hermes

import (
	"errors"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// modelRef identifies one model: the provider route and the model of that route.
type modelRef struct {
	provider string
	model    string
}

// id is the option value of the model. A provider slug holds no slash, and a
// model id can hold several.
func (r modelRef) id() string {
	if r.provider == "" || r.model == "" {
		return ""
	}
	return r.provider + "/" + r.model
}

func parseModelRef(id string) (modelRef, error) {
	provider, model, ok := strings.Cut(id, "/")
	if !ok || provider == "" || model == "" {
		return modelRef{}, errors.New("a Hermes model needs its provider and its model, such as anthropic/claude-opus-5")
	}
	return modelRef{provider: provider, model: model}, nil
}

// modelOptions is the result of model.options.
type modelOptions struct {
	Model     string          `json:"model"`
	Provider  string          `json:"provider"`
	Providers []modelProvider `json:"providers"`
}

type modelProvider struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	// Models holds the ids of the provider's models.
	Models []string `json:"models"`
	// Authenticated is false for a provider that the user did not sign in to.
	Authenticated     *bool                        `json:"authenticated"`
	UnavailableModels []string                     `json:"unavailable_models"`
	Capabilities      map[string]modelCapabilities `json:"capabilities"`
}

type modelCapabilities struct {
	Fast             bool     `json:"fast"`
	ContextWindow    *int64   `json:"context_window"`
	Reasoning        bool     `json:"reasoning"`
	CanDisable       *bool    `json:"can_disable_reasoning"`
	ReasoningEfforts []string `json:"reasoning_efforts"`
}

// effortNone is Hermes's word for a turn without reasoning.
const effortNone = "none"

// effortAutoTier is the choice of the default that Hermes picks, from the
// profile or from the model.
var effortAutoTier = &agent.EffortInfo{
	Id: agent.EffortAuto, Name: providerkit.EffortLabel(agent.EffortAuto), Description: "Run the default level of Hermes",
}

// hermesEfforts lists the levels that Hermes accepts for a model whose catalog
// entry lists none, strongest first (hermes_constants.py).
var hermesEfforts = []string{"ultra", "max", "xhigh", "high", "medium", "low", "minimal", effortNone}

// modelCatalog is the list of models that the profile can use.
type modelCatalog struct {
	models []*agent.ModelInfo
	fast   map[string]bool
}

// convertModelOptions keeps the providers that the user signed in to. current is
// the model of the session, which stays in the list although no provider lists it.
func convertModelOptions(options modelOptions, current modelRef) modelCatalog {
	catalog := modelCatalog{fast: map[string]bool{}}
	seen := map[string]bool{}
	for _, provider := range options.Providers {
		if provider.Slug == "" || strings.Contains(provider.Slug, "/") || provider.Authenticated != nil && !*provider.Authenticated {
			continue
		}
		for _, model := range provider.Models {
			ref := modelRef{provider: provider.Slug, model: model}
			id := ref.id()
			if id == "" || seen[id] || slices.Contains(provider.UnavailableModels, model) {
				continue
			}
			seen[id] = true
			capabilities, known := provider.Capabilities[model]
			catalog.models = append(catalog.models, modelInfo(ref, provider.Name, capabilities, known))
			catalog.fast[id] = capabilities.Fast
		}
	}
	if id := current.id(); id != "" && !seen[id] {
		catalog.models = append([]*agent.ModelInfo{modelInfo(current, "", modelCapabilities{}, false)}, catalog.models...)
	}
	return catalog
}

func modelInfo(ref modelRef, providerName string, capabilities modelCapabilities, known bool) *agent.ModelInfo {
	info := &agent.ModelInfo{Id: ref.id(), DisplayName: ref.model, Description: agent.NameOrID(providerName, ref.provider)}
	if capabilities.ContextWindow != nil && *capabilities.ContextWindow > 0 {
		info.ContextWindow = *capabilities.ContextWindow
	}
	if known && !capabilities.Reasoning {
		return info
	}
	levels := capabilities.ReasoningEfforts
	if len(levels) == 0 {
		levels = hermesEfforts
	} else if capabilities.CanDisable != nil && *capabilities.CanDisable && !slices.Contains(levels, effortNone) {
		levels = append(slices.Clone(levels), effortNone)
	}
	info.SupportedEfforts = []*agent.EffortInfo{effortAutoTier}
	for _, level := range levels {
		if level != "" && level != agent.EffortAuto {
			info.SupportedEfforts = append(info.SupportedEfforts, providerkit.EffortTier(level))
		}
	}
	return info
}

// find returns the catalog entry of a model, or nil.
func (c modelCatalog) find(ref modelRef) *agent.ModelInfo {
	return agent.FindAvailableModel(c.models, ref.id())
}

// offersEffort reports whether the model takes the effort.
func (c modelCatalog) offersEffort(ref modelRef, effort string) bool {
	info := c.find(ref)
	return info != nil && slices.ContainsFunc(info.SupportedEfforts, func(level *agent.EffortInfo) bool { return level.Id == effort })
}
