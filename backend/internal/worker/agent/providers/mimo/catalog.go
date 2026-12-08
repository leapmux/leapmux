package mimo

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// mimoConfigProviders is the reply of GET /config/providers: every provider the
// user's configuration enables, with its models.
type mimoConfigProviders struct {
	Providers []mimoProviderInfo `json:"providers"`
	// Default maps a provider id to the model id MiMo ranks first for it.
	Default map[string]string `json:"default"`
}

type mimoProviderInfo struct {
	ID     string                   `json:"id"`
	Name   string                   `json:"name"`
	Models map[string]mimoModelInfo `json:"models"`
}

// mimoModelInfo is one model of GET /config/providers.
type mimoModelInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Capabilities struct {
		Input struct {
			Audio bool `json:"audio"`
		} `json:"input"`
	} `json:"capabilities"`
	Limit struct {
		Context int64 `json:"context"`
	} `json:"limit"`
	// Variants maps a reasoning variant to the request options it sets. The keys
	// are what a prompt's `variant` selects; LeapMux reads nothing else.
	Variants map[string]json.RawMessage `json:"variants"`
}

// mimoModelStatusDeprecated marks a model that MiMo still serves and no longer
// recommends. The catalog keeps it resolvable for a session that runs it, and
// hides it from the picker.
const mimoModelStatusDeprecated = "deprecated"

// mimoConfig is the part of GET /config that the catalog reads: the configured
// default model, as `<provider>/<model>`.
type mimoConfig struct {
	Model string `json:"model"`
}

// mimoAgentInfo is one entry of GET /agent.
type mimoAgentInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Mode is `primary`, `subagent` or `all`. A primary agent is one a prompt
	// can run on.
	Mode   string `json:"mode"`
	Hidden bool   `json:"hidden"`
	// Model is the agent's configured model, from a `provider/model` string in
	// the configuration.
	Model *mimoModelRef `json:"model"`
	// ModelRef is the agent's configured model group, from a configured model
	// without a provider. MiMo resolves it first, before Model.
	ModelRef string `json:"modelRef"`
	// Variant is the agent's configured variant. MiMo applies it to a prompt that
	// states no variant, when the prompt's model is the agent's configured model.
	Variant string `json:"variant"`
}

// Agent modes of GET /agent that can run a prompt.
const (
	agentModePrimary = "primary"
	agentModeAll     = "all"
)

// mimoAutoEffort is the entry that runs the model on its own request options.
// A prompt on Auto states the variant `default` (mimoDefaultVariant): MiMo
// takes a prompt's variant before the variant that its configuration gives the
// agent, so that configured variant does not apply.
var mimoAutoEffort = &agent.EffortInfo{
	Id:          agent.EffortAuto,
	Name:        providerkit.EffortLabel(agent.EffortAuto),
	Description: "Use the model's own options, not the variant that your MiMo agent configuration sets",
}

// mimoCatalog is what the server states about its models and agents. It is
// built once at startup and replaced as a whole, so a reader holds it without
// copying it.
type mimoCatalog struct {
	// models is the picker's catalog. Each id is `<provider>/<model>`.
	models []*agent.ModelInfo
	// defaultModel is the model a session runs when LeapMux asks for none.
	defaultModel string
	// modes are the primary agents a prompt can run on.
	modes []agent.OptionDef
	// agentVariants maps an agent to the variant that MiMo's configuration gives
	// it, for each agent whose configured model the catalog can name.
	agentVariants map[string]mimoAgentVariant
}

// mimoAgentVariant is an agent's configured variant and the model that it
// applies to: the agent's configured model, as `<provider>/<model>`.
type mimoAgentVariant struct {
	model   string
	variant string
}

// buildMiMoCatalog projects the server's answers into the catalog.
//
// The providers keep the server's order. Within one provider the models sort by
// display name and then by id, because the reply carries them in a JSON object,
// whose key order Go does not keep.
func buildMiMoCatalog(providers mimoConfigProviders, config mimoConfig, agents []mimoAgentInfo) mimoCatalog {
	var catalog mimoCatalog
	for _, provider := range providers.Providers {
		if provider.ID == "" {
			continue
		}
		models := make([]*agent.ModelInfo, 0, len(provider.Models))
		for key, model := range provider.Models {
			modelID := model.ID
			if modelID == "" {
				modelID = key
			}
			id := joinModelID(mimoModelRef{ProviderID: provider.ID, ModelID: modelID})
			if id == "" {
				continue
			}
			models = append(models, &agent.ModelInfo{
				Id:                 id,
				DisplayName:        mimoModelDisplayName(provider, model, modelID),
				DefaultEffort:      mimoDefaultEffort(model.Variants),
				SupportedEfforts:   mimoEfforts(model.Variants),
				ContextWindow:      model.Limit.Context,
				Hidden:             model.Status == mimoModelStatusDeprecated,
				SupportsAudioInput: model.Capabilities.Input.Audio,
			})
		}
		slices.SortFunc(models, func(a, b *agent.ModelInfo) int {
			return cmp.Or(
				cmp.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)),
				cmp.Compare(a.Id, b.Id),
			)
		})
		catalog.models = append(catalog.models, models...)
	}
	catalog.defaultModel = mimoDefaultModel(catalog.models, providers, config)
	if model := agent.FindAvailableModel(catalog.models, catalog.defaultModel); model != nil {
		model.IsDefault = true
	}
	catalog.modes = mimoModes(agents)
	catalog.agentVariants = mimoAgentVariants(agents)
	return catalog
}

// mimoAgentVariants lists the configured variant of each agent whose
// configured model is a `provider/model`. MiMo resolves a model group
// (`modelRef`) before the model, with alternates and fallbacks of its own, so
// LeapMux cannot tell which model the variant of such an agent applies to.
func mimoAgentVariants(agents []mimoAgentInfo) map[string]mimoAgentVariant {
	variants := make(map[string]mimoAgentVariant)
	for _, info := range agents {
		if info.Name == "" || info.Variant == "" || info.ModelRef != "" || info.Model == nil {
			continue
		}
		if model := joinModelID(*info.Model); model != "" {
			variants[info.Name] = mimoAgentVariant{model: model, variant: info.Variant}
		}
	}
	return variants
}

// mimoModelDisplayName labels a model with its provider, as MiMo's own picker
// does: two providers can serve models of one name.
func mimoModelDisplayName(provider mimoProviderInfo, model mimoModelInfo, modelID string) string {
	name := agent.NameOrID(model.Name, modelID)
	providerName := agent.NameOrID(provider.Name, provider.ID)
	return providerName + " / " + name
}

// mimoEfforts lists a model's variants for the effort menu: Auto first, then the
// variants strongest first. A model with no variant has no effort axis at all.
func mimoEfforts(variants map[string]json.RawMessage) []*agent.EffortInfo {
	if len(variants) == 0 {
		return nil
	}
	levels := make([]*agent.EffortInfo, 0, len(variants))
	keys := make([]string, 0, len(variants))
	for key := range variants {
		// `default` names the model's own request options, which is the variant
		// that Auto sends, so it would be the same entry twice. MiMo's ACP mode
		// drops it for the same reason.
		if key == "" || key == mimoDefaultVariant {
			continue
		}
		keys = append(keys, key)
	}
	// The map order is random; a stable base order keeps two unranked variants in
	// the same place on every build of the menu.
	slices.Sort(keys)
	for _, key := range keys {
		levels = append(levels, providerkit.EffortTier(key))
	}
	if len(levels) == 0 {
		return nil
	}
	providerkit.SortEffortsDescending(levels)
	return append([]*agent.EffortInfo{mimoAutoEffort}, levels...)
}

// mimoDefaultVariant is the variant that runs a model on its own request
// options. A model can define it, and MiMo then merges its options. MiMo 0.1.18
// adds no options for a model without it, and it accepts the prompt
// (`mimo-code/reasoning-effort.spec.ts` sends Auto to such a model). Auto states
// it in every prompt.
const mimoDefaultVariant = "default"

// mimoDefaultEffort is Auto for a model with variants: the model's own request
// options are its default. A prompt that states no variant can run another
// level, the agent variant of MiMo's configuration, which the agent reports in
// place of an absent effort (mimoCatalog.configuredEffort).
func mimoDefaultEffort(variants map[string]json.RawMessage) string {
	if len(mimoEfforts(variants)) == 0 {
		return ""
	}
	return agent.EffortAuto
}

// mimoDefaultModel resolves the model a prompt runs when LeapMux names none, in
// MiMo's own order: the configured model, then the first provider's top-ranked
// model, then the first model of the catalog.
func mimoDefaultModel(models []*agent.ModelInfo, providers mimoConfigProviders, config mimoConfig) string {
	if model := strings.TrimSpace(config.Model); model != "" && agent.FindAvailableModel(models, model) != nil {
		return model
	}
	for _, provider := range providers.Providers {
		modelID := providers.Default[provider.ID]
		if id := joinModelID(mimoModelRef{ProviderID: provider.ID, ModelID: modelID}); id != "" && agent.FindAvailableModel(models, id) != nil {
			return id
		}
	}
	for _, model := range models {
		if !model.Hidden {
			return model.Id
		}
	}
	return ""
}

// mimoModes lists the primary agents a prompt can run on, in the server's
// order. build is the default. A server that lists none of them, or an answer
// that failed, leaves the static seed in place.
func mimoModes(agents []mimoAgentInfo) []agent.OptionDef {
	modes := make([]agent.OptionDef, 0, len(agents))
	for _, info := range agents {
		if info.Hidden || info.Name == "" || (info.Mode != agentModePrimary && info.Mode != agentModeAll) {
			continue
		}
		modes = append(modes, agent.OptionDef{
			Id:          info.Name,
			Name:        providerkit.TitleCaseID(info.Name, ""),
			Description: strings.TrimSpace(info.Description),
			Default:     info.Name == contracts.MiMoDefaultMode,
		})
	}
	if len(modes) == 0 {
		return mimoStaticModes
	}
	return modes
}

// hasMode reports whether the catalog offers a primary agent.
func (c mimoCatalog) hasMode(mode string) bool {
	for _, def := range c.modes {
		if def.Id == mode {
			return true
		}
	}
	return false
}

// resolveModel returns the catalog id for a requested model, or "" when the
// catalog does not hold it.
func (c mimoCatalog) resolveModel(model string) string {
	if model == "" || agent.UsesAccountDefaultModel(model) {
		return ""
	}
	if agent.FindAvailableModel(c.models, model) != nil {
		return model
	}
	return ""
}

// resolveEffort returns the variant a prompt sends for model at effort: the
// effort itself when the model offers it, and `default` for Auto. No effort, and
// an effort the model does not offer, send no variant, so MiMo's configuration
// decides.
func (c mimoCatalog) resolveEffort(model, effort string) string {
	if !c.offersEffort(model, effort) {
		return ""
	}
	if effort == agent.EffortAuto {
		return mimoDefaultVariant
	}
	return effort
}

// offersEffort reports whether model offers effort. No model offers "".
func (c mimoCatalog) offersEffort(model, effort string) bool {
	if effort == "" {
		return false
	}
	info := agent.FindAvailableModel(c.models, model)
	if info == nil {
		return false
	}
	for _, level := range info.SupportedEfforts {
		if level.GetId() == effort {
			return true
		}
	}
	return false
}

// configuredEffort returns the level that MiMo runs for a prompt on model in
// mode that states no variant: the variant that MiMo's configuration gives the
// agent of mode, when model is that agent's configured model and offers the
// variant as a level. It returns "" otherwise. A `default` variant is no level
// of the menu, and a variant spelled `auto` would read as a chosen Auto.
func (c mimoCatalog) configuredEffort(mode, model string) string {
	configured, found := c.agentVariants[mode]
	if !found || configured.model != model {
		return ""
	}
	switch configured.variant {
	case mimoDefaultVariant, agent.EffortAuto:
		return ""
	}
	if !c.offersEffort(model, configured.variant) {
		return ""
	}
	return configured.variant
}

// contextWindow returns the context window of a model, or 0 when unknown.
func (c mimoCatalog) contextWindow(model string) int64 {
	return agent.FindAvailableModel(c.models, model).GetContextWindow()
}
