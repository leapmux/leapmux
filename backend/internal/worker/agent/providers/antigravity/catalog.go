package antigravity

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var effortSuffixes = []string{"xhigh", "medium", "high", "low", "max"}

// antigravityAutoEffort is LeapMux's own Auto. The protocol has no value for it:
// every request names one variant, and Auto names the variant of the model's
// default level (catalogFamily.modelDefaultEffort).
var antigravityAutoEffort = &agent.EffortInfo{
	Id:          agent.EffortAuto,
	Name:        providerkit.EffortLabel(agent.EffortAuto),
	Description: "Use the model's default effort, not the level in your Antigravity settings",
}

func antigravityAccountDefaultModel() *agent.ModelInfo {
	return agent.AccountDefaultModelEntry("Use the model that Antigravity selects")
}

// antigravityCatalogReply is the part of the GetCascadeModelConfigData reply
// that LeapMux reads.
//
//   - DefaultOverrideModelConfig is the variant that the Antigravity settings
//     select, such as the `model` of `settings.json`.
//   - GroupedModels maps a family id, such as "gemini-4-neon", to the levels
//     that the server offers for the family.
type antigravityCatalogReply struct {
	ClientModelConfigs         []antigravityModelConfig         `json:"clientModelConfigs"`
	DefaultOverrideModelConfig *antigravityModelConfig          `json:"defaultOverrideModelConfig"`
	GroupedModels              map[string]antigravityModelGroup `json:"groupedModels"`
}

// antigravityModelGroup is the part of a grouped model that LeapMux reads.
type antigravityModelGroup struct {
	// DefaultThinkingSuffix is the server's default level for the family, such
	// as "high". The replies of agy 1.5.25 leave it empty for every family.
	DefaultThinkingSuffix string `json:"defaultThinkingSuffix"`
}

type antigravityModelAlias struct {
	Model string `json:"model"`
}

type antigravityModelConfig struct {
	QuotaInfo struct {
		Remaining *float64 `json:"remainingFraction"`
	} `json:"quotaInfo"`
	Label              string                `json:"label"`
	ModelID            string                `json:"modelId"`
	ModelOrAlias       antigravityModelAlias `json:"modelOrAlias"`
	Disabled           bool                  `json:"disabled"`
	SupportedMimeTypes map[string]bool       `json:"supportedMimeTypes"`
}

type catalogVariant struct {
	modelID   string
	token     string
	mimeTypes map[string]bool
}

// catalogFamily is one model with its variants, keyed by level. The key ""
// is the variant with no level.
type catalogFamily struct {
	variants map[string]catalogVariant
	// configured reports whether the Antigravity settings select a variant of
	// this family, and configuredEffort is the level of that variant.
	configured       bool
	configuredEffort string
	// modelDefaultEffort is the level of the variant that runs the model's own
	// default (antigravityModelDefaultEffort).
	modelDefaultEffort string
}

// unchosenEffort is the level that runs when nobody chose one: the level that
// the Antigravity settings select, else the model's default.
func (f catalogFamily) unchosenEffort() string {
	if f.configured {
		return f.configuredEffort
	}
	return f.modelDefaultEffort
}

type catalogEntry struct {
	family string
	effort string
}

func (f catalogFamily) hasEfforts() bool {
	for effort := range f.variants {
		if effort != "" {
			return true
		}
	}
	return false
}

type antigravityCatalog struct {
	models       []*agent.ModelInfo
	families     map[string]catalogFamily
	defaultModel string
}

func buildAntigravityCatalog(reply antigravityCatalogReply) antigravityCatalog {
	catalog := antigravityCatalog{
		families: map[string]catalogFamily{},
	}
	familiesInfo := map[string]*agent.ModelInfo{}
	var familyOrder []string
	var entries []catalogEntry
	// listedEfforts holds the levels of each family in the order of the reply.
	listedEfforts := map[string][]string{}
	for _, config := range reply.ClientModelConfigs {
		if config.Disabled || config.ModelID == "" || config.ModelOrAlias.Model == "" {
			continue
		}
		family, effort := splitModelEffort(config.ModelID)
		fam, seenFamily := catalog.families[family]
		if !seenFamily {
			fam = catalogFamily{variants: map[string]catalogVariant{}}
			familiesInfo[family] = &agent.ModelInfo{Id: family, DisplayName: modelFamilyLabel(config.Label, effort), Description: family}
			familyOrder = append(familyOrder, family)
		}
		_, exists := fam.variants[effort]
		fam.variants[effort] = catalogVariant{modelID: config.ModelID, token: config.ModelOrAlias.Model, mimeTypes: config.SupportedMimeTypes}
		catalog.families[family] = fam
		if !exists {
			entries = append(entries, catalogEntry{family: family, effort: effort})
			listedEfforts[family] = append(listedEfforts[family], effort)
			if effort != "" {
				familiesInfo[family].SupportedEfforts = append(familiesInfo[family].SupportedEfforts, providerkit.EffortTier(effort))
			}
		}
	}
	for _, id := range familyOrder {
		fam := catalog.families[id]
		declared := antigravityDeclaredEffort(fam, reply.GroupedModels[id].DefaultThinkingSuffix)
		fam.modelDefaultEffort = antigravityModelDefaultEffort(fam, listedEfforts[id], declared)
		catalog.families[id] = fam
		info := familiesInfo[id]
		if len(info.SupportedEfforts) > 0 {
			providerkit.SortEffortsDescending(info.SupportedEfforts)
			info.SupportedEfforts = append([]*agent.EffortInfo{antigravityAutoEffort}, info.SupportedEfforts...)
			// The entry marks only the level that the server declares. The rest
			// of agy's rule is LeapMux's reading of a client rule, which no model
			// states.
			info.DefaultEffort = declared
		}
	}
	if override := reply.DefaultOverrideModelConfig; override != nil && !override.Disabled {
		if matchedFamily, matchedEffort, ok := matchDefaultOverride(override, entries, catalog.families); ok {
			catalog.defaultModel = matchedFamily
			fam := catalog.families[matchedFamily]
			fam.configured, fam.configuredEffort = true, matchedEffort
			catalog.families[matchedFamily] = fam
			familiesInfo[matchedFamily].IsDefault = true
		} else if override.ModelOrAlias.Model != "" {
			catalog.families[agent.DefaultModelSentinel] = catalogFamily{
				variants: map[string]catalogVariant{
					"": {modelID: override.ModelID, token: override.ModelOrAlias.Model, mimeTypes: override.SupportedMimeTypes},
				},
			}
			catalog.defaultModel = agent.DefaultModelSentinel
			entry := antigravityAccountDefaultModel()
			if familiesInfo[agent.DefaultModelSentinel] != nil {
				familiesInfo[agent.DefaultModelSentinel] = entry
			} else {
				catalog.models = append(catalog.models, entry)
			}
		}
	}
	if catalog.defaultModel == "" && len(familyOrder) > 0 {
		catalog.defaultModel = familyOrder[0]
		familiesInfo[familyOrder[0]].IsDefault = true
	}
	for _, id := range familyOrder {
		catalog.models = append(catalog.models, familiesInfo[id])
	}
	return catalog
}

// antigravityDeclaredEffort is the level that the server declares as the
// family's default (the defaultThinkingSuffix of its grouped model), when the
// family offers it, else "".
func antigravityDeclaredEffort(family catalogFamily, suffix string) string {
	suffix = strings.ToLower(strings.TrimSpace(suffix))
	if _, ok := family.variants[suffix]; !ok || suffix == "" {
		return ""
	}
	return suffix
}

// antigravityModelDefaultEffort is the level that runs the model's own default.
// It follows agy's rule for a model that is given no level: the level that the
// server declares (antigravityDeclaredEffort), otherwise medium, otherwise the
// lowest level. A variant with no level comes before medium, because it is the
// model run without a level. listed holds the family's levels in the order of
// the reply, and its first entry decides only for a family whose levels the
// ladder does not rank.
func antigravityModelDefaultEffort(family catalogFamily, listed []string, declared string) string {
	if declared != "" {
		return declared
	}
	for _, effort := range []string{"", "medium"} {
		if _, ok := family.variants[effort]; ok {
			return effort
		}
	}
	lowest, lowestRank := "", math.MaxInt
	for _, effort := range listed {
		if rank, ranked := providerkit.EffortRankOf(effort); ranked && rank < lowestRank {
			lowest, lowestRank = effort, rank
		}
	}
	if lowestRank == math.MaxInt && len(listed) > 0 {
		return listed[0]
	}
	return lowest
}

func matchDefaultOverride(override *antigravityModelConfig, entries []catalogEntry, families map[string]catalogFamily) (string, string, bool) {
	if override.ModelOrAlias.Model != "" {
		if override.ModelID != "" {
			family, effort := splitModelEffort(override.ModelID)
			if families[family].variants[effort].token == override.ModelOrAlias.Model {
				return family, effort, true
			}
		}
		for _, entry := range entries {
			if families[entry.family].variants[entry.effort].token == override.ModelOrAlias.Model {
				return entry.family, entry.effort, true
			}
		}
		return "", "", false
	}
	if override.ModelID != "" {
		family, effort := splitModelEffort(override.ModelID)
		if families[family].variants[effort].token != "" {
			return family, effort, true
		}
	}
	return "", "", false
}

func splitModelEffort(modelID string) (string, string) {
	for _, suffix := range effortSuffixes {
		if family, ok := strings.CutSuffix(modelID, "-"+suffix); ok && family != "" {
			return family, suffix
		}
	}
	return modelID, ""
}

func modelFamilyLabel(label, effort string) string {
	if start := strings.LastIndex(label, " ("); start > 0 && effort != "" && strings.EqualFold(label[start+2:], effort+")") {
		return label[:start]
	}
	return label
}

// resolveModel returns the variant that a request runs for model and the
// effort selection, and the selection that the agent keeps
// (settleAntigravityEffort).
func (c antigravityCatalog) resolveModel(model, effort string) (catalogVariant, string, error) {
	family, err := c.family(model)
	if err != nil {
		return catalogVariant{}, "", err
	}
	wireEffort, selection := settleAntigravityEffort(family, effort)
	variant := family.variants[wireEffort]
	if variant.token == "" {
		return catalogVariant{}, "", fmt.Errorf("%s is not in the Antigravity catalog", model)
	}
	return variant, selection, nil
}

// family returns the family of model, the default model's for the account
// default.
func (c antigravityCatalog) family(model string) (catalogFamily, error) {
	if agent.UsesAccountDefaultModel(model) {
		if c.defaultModel == "" {
			return catalogFamily{}, fmt.Errorf("the Antigravity catalog has no default model")
		}
		model = c.defaultModel
	}
	family, ok := c.families[model]
	if !ok || len(family.variants) == 0 {
		return catalogFamily{}, fmt.Errorf("%s is not in the Antigravity catalog", model)
	}
	return family, nil
}

// observedEffort is the level that model runs while the effort selection is
// empty, which the agent reports as observed and never stores. It is "" for a
// selection that someone made, and for a model whose variant that runs has no
// level.
func (c antigravityCatalog) observedEffort(model, selection string) string {
	if selection != "" {
		return ""
	}
	family, err := c.family(model)
	if err != nil || !family.hasEfforts() {
		return ""
	}
	return family.unchosenEffort()
}

// settleSelection returns the model and the effort selection that the agent
// keeps for a requested pair. A model that the catalog lacks gives way to the
// default model with an empty selection.
func (c antigravityCatalog) settleSelection(model, effort string) (string, string) {
	if agent.UsesAccountDefaultModel(model) {
		if c.defaultModel != "" {
			model = c.defaultModel
		} else {
			model = agent.DefaultModelSentinel
		}
	}
	if _, selection, err := c.resolveModel(model, effort); err == nil {
		return model, selection
	}
	// Nobody chose the default model, so nobody chose a level for it either.
	if c.defaultModel != "" {
		if _, _, err := c.resolveModel(c.defaultModel, ""); err == nil {
			return c.defaultModel, ""
		}
	}
	return agent.DefaultModelSentinel, ""
}

// offersEffort reports whether model offers effort as a choice: a level that it
// lists, or Auto when it lists any level.
func (c antigravityCatalog) offersEffort(model, effort string) bool {
	if agent.UsesAccountDefaultModel(model) {
		model = c.defaultModel
	}
	family, ok := c.families[model]
	if !ok || !family.hasEfforts() || effort == "" {
		return false
	}
	if effort == agent.EffortAuto {
		return true
	}
	_, ok = family.variants[effort]
	return ok
}

// settleAntigravityEffort returns the level of the variant that a request runs,
// and the effort selection that the agent keeps. Every request names a variant,
// so even an effort that nobody chose runs a concrete level. The selection never
// holds a level that nobody chose: the agent reports that level as observed
// (observedEffort), and nothing stores it.
//
//   - An effort that nobody chose runs unchosenEffort, and the selection stays
//     empty.
//   - Auto runs the model's default, and the selection stays Auto.
//   - An offered level runs as it is. Another ranked level runs, and stays as,
//     the nearest offered rank, because someone chose a level.
//   - Every other request runs unchosenEffort with an empty selection, so a
//     kept Auto or level always means that someone chose it.
//
// A family without levels runs its one variant with an empty selection.
func settleAntigravityEffort(family catalogFamily, requested string) (string, string) {
	if !family.hasEfforts() {
		return family.modelDefaultEffort, ""
	}
	unchosen := family.unchosenEffort()
	switch requested {
	case "":
		return unchosen, ""
	case agent.EffortAuto:
		return family.modelDefaultEffort, agent.EffortAuto
	}
	if _, ok := family.variants[requested]; ok {
		return requested, requested
	}
	requestedRank, ok := providerkit.EffortRankOf(requested)
	if !ok {
		return unchosen, ""
	}
	best := ""
	bestDistance := math.MaxInt
	bestRank := math.MaxInt
	for effort := range family.variants {
		rank, ranked := providerkit.EffortRankOf(effort)
		if !ranked {
			continue
		}
		distance := int(math.Abs(float64(rank - requestedRank)))
		if distance < bestDistance || distance == bestDistance && rank < bestRank || distance == bestDistance && rank == bestRank && effort < best {
			best, bestDistance, bestRank = effort, distance, rank
		}
	}
	if best == "" {
		return unchosen, ""
	}
	return best, best
}

func (a *Agent) loadCatalog() error {
	reply, err := a.rpc.modelConfig(a.Context())
	if err != nil {
		return err
	}
	catalog := buildAntigravityCatalog(reply)
	if catalog.defaultModel == "" {
		return fmt.Errorf("the Antigravity catalog has no usable models")
	}
	a.Mu.Lock()
	a.catalog = catalog
	a.model, a.effort = catalog.settleSelection(a.model, a.effort)
	a.Mu.Unlock()
	return nil
}

func (a *Agent) refreshAccountCatalog() {
	observed := a.clock.Now().UnixMilli()
	ctx, generation, current := a.accountRefreshContext()
	if !current {
		return
	}
	reply, err := a.rpc.modelConfig(ctx)
	if err != nil {
		slog.Debug("antigravity refresh model catalog", "agent_id", a.AgentID(), "error", err)
		return
	}
	catalog := buildAntigravityCatalog(reply)
	if catalog.defaultModel == "" {
		return
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	a.Mu.Lock()
	if !a.accountRefreshCurrentLocked(ctx, generation) {
		a.Mu.Unlock()
		return
	}
	previousEffort := a.effort
	model, effort := catalog.settleSelection(a.model, a.effort)
	changed := model != a.model || effort != a.effort || !agent.ModelInfosEqual(a.catalog.models, catalog.models)
	a.catalog, a.model, a.effort = catalog, model, effort
	a.Mu.Unlock()
	recovered := make(map[string]bool)
	for _, model := range reply.ClientModelConfigs {
		remaining := model.QuotaInfo.Remaining
		if !model.Disabled && model.ModelID != "" && remaining != nil && *remaining > 0 && *remaining <= 1 {
			recovered[model.ModelID] = true
		}
	}
	if len(recovered) > 0 {
		matches := quotaForModels(recovered)
		a.sink.CancelUsageLimitRetry(func(source []byte, updated time.Time) bool {
			return updated.UnixMilli() < observed && matches(source, updated)
		})
	}
	if changed {
		// The delta deletes a stored effort only when this refresh dropped the
		// selection, as when the model that held it left the catalog.
		a.sink.PersistSettingsRefresh(withEffortSelection(optionmap.Map{agent.OptionIDModel: model}, previousEffort, effort))
	}
}
