package kimi

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// Kimi Code's model catalog.
//
// The catalog is the user's own: `config.toml` lists the providers and models,
// and a Kimi account adds its managed models. GET /models reports them, each with
// the thinking levels it takes, and GET /config states the configured default.
// Nothing here is static, so the registration carries no model catalog.

// kimiModelItem is one entry of GET /models.
type kimiModelItem struct {
	// Provider is the key of the configured provider that serves the model.
	Provider       string   `json:"provider"`
	Model          string   `json:"model"`
	DisplayName    string   `json:"display_name"`
	MaxContextSize int64    `json:"max_context_size"`
	Capabilities   []string `json:"capabilities"`
	SupportEfforts []string `json:"support_efforts"`
	DefaultEffort  string   `json:"default_effort"`
	// OffEffort is the level that the model sends for `off`. GET /models does not
	// carry it: it comes from the model's record in GET /config.
	OffEffort string `json:"-"`
	// ProviderType and Protocol are the type of the model's provider and the
	// protocol of its record in GET /config, which choose the wire of its requests.
	ProviderType string `json:"-"`
	Protocol     string `json:"-"`
}

// kimiCatalog is the models the server reported and the configured defaults.
type kimiCatalog struct {
	models       []*agent.ModelInfo
	defaultModel string
	// thinking is the configuration's `[thinking]` table: the level that a new
	// session binds to when it states none. The server reads it only at that
	// bind, so a model switch with no chosen level states it (configuredThinking).
	thinking kimiThinkingDefaults
	// imageModels holds the models that take image input.
	imageModels map[string]bool
	// managedModels holds the models of the provider that a Kimi Code
	// account supplies. The account's plan limits only their turns.
	managedModels map[string]bool
}

// kimiThinkingDefaults is the `thinking` object of GET /config.
type kimiThinkingDefaults struct {
	Enabled *bool  `json:"enabled"`
	Effort  string `json:"effort"`
}

// takesImages reports whether model accepts image input. An unknown model reads
// as no: the server would drop an image it cannot send.
func (c kimiCatalog) takesImages(model string) bool {
	return c.imageModels[model]
}

// managed reports whether model belongs to the provider of the Kimi Code
// account. An unknown model reads as no.
func (c kimiCatalog) managed(model string) bool {
	return c.managedModels[model]
}

// has reports whether the catalog lists model.
func (c kimiCatalog) has(model string) bool {
	return slices.ContainsFunc(c.models, func(m *agent.ModelInfo) bool { return m.GetId() == model })
}

// model returns the catalog entry of id, or nil.
func (c kimiCatalog) model(id string) *agent.ModelInfo {
	for _, m := range c.models {
		if m.GetId() == id {
			return m
		}
	}
	return nil
}

// kimiAutoEffort is the entry that sends the thinking word `on`. The server
// resolves `on` to the model's own default level, and ignores the level that
// the user's Kimi configuration states.
var kimiAutoEffort = &agent.EffortInfo{
	Id:          agent.EffortAuto,
	Name:        providerkit.EffortLabel(agent.EffortAuto),
	Description: "Use the model's default thinking, not the level in your Kimi Code configuration",
}

// kimiModelEfforts lists the thinking levels one model takes: Auto first, then
// the model's effort ladder strongest first, or `on` for a model that has none,
// then `off` where Kimi Code accepts it. A model that cannot think takes no level
// at all.
//
// A model that always thinks refuses `off`. A model with a ladder takes it only
// with a declared off effort, or on a wire that turns thinking off natively
// (kimiWireTurnsThinkingOff).
func kimiModelEfforts(item kimiModelItem) []*agent.EffortInfo {
	thinks := slices.Contains(item.Capabilities, kimiCapabilityThinking)
	always := slices.Contains(item.Capabilities, kimiCapabilityAlwaysThinking)
	if !thinks && !always && len(item.SupportEfforts) == 0 {
		return nil
	}
	levels := make([]*agent.EffortInfo, 0, len(item.SupportEfforts))
	for _, effort := range item.SupportEfforts {
		if effort = strings.TrimSpace(effort); effort != "" && effort != kimiThinkingOff && effort != kimiThinkingOn {
			levels = append(levels, providerkit.EffortTier(effort))
		}
	}
	providerkit.SortEffortsDescending(levels)
	out := make([]*agent.EffortInfo, 0, len(levels)+3)
	out = append(out, kimiAutoEffort)
	out = append(out, levels...)
	if len(levels) == 0 {
		out = append(out, providerkit.EffortTier(kimiThinkingOn))
	}
	if !always && (len(levels) == 0 || strings.TrimSpace(item.OffEffort) != "" || kimiWireTurnsThinkingOff(item.ProviderType, item.Protocol)) {
		out = append(out, providerkit.EffortTier(kimiThinkingOff))
	}
	return out
}

// The provider type and the protocols of GET /config that decide whether a wire
// turns thinking off natively.
const (
	kimiProviderTypeKimi  = "kimi"
	kimiProtocolOpenAI    = "openai"
	kimiProtocolAnthropic = "anthropic"
)

// kimiWireTurnsThinkingOff reports whether the wire of a model with providerType
// and the record's protocol turns thinking off natively, so that Kimi Code
// accepts `off` with no declared off effort. It copies the rule of Kimi Code
// 2.8.1 (`dist/main.mjs`); check these lines against each new version:
//   - `resolveModelProtocol` (:179297) takes the record's protocol, else the
//     provider type when the type names a protocol (`anthropic`), else the first
//     definition of the type: `kimi` is registered on `openai` first
//     (:179176-179185).
//   - `routeFor` (:225104) sends the request through the type's requester for that
//     protocol. Kimi's own `kimi` type sends `thinking: {type: "disabled"}` on
//     `openai` (`kimiOpenAIThinkingParams` :177790) and on `anthropic`
//     (`kimiAnthropicProtocol` :177878). Its `openai_responses` wire is the generic
//     Responses encoder (`kimiResponsesProtocol` :177890).
//   - The Anthropic encoder turns thinking off unless the model cannot
//     (`encodeThinkingParams` :168308), and Kimi marks such a model
//     `always_thinking` (`withAnthropicProfile` :179269).
//   - The generic OpenAI chat and Responses encoders refuse `off` for a model with
//     a ladder and no off effort ("off-needs-offeffort", `resolveThinkingEffort`
//     :176084, used by `encodeThinking$2` :176460 and `encodeThinking$1` :177177).
func kimiWireTurnsThinkingOff(providerType, protocol string) bool {
	switch {
	case protocol == kimiProtocolAnthropic:
		return true
	case protocol == "" && providerType == kimiProtocolAnthropic:
		return true
	case providerType == kimiProviderTypeKimi:
		return protocol == "" || protocol == kimiProtocolOpenAI
	default:
		return false
	}
}

// kimiModelRecord is the part of a model record of GET /config that the worker
// reads. GET /config returns each record as Kimi Code stores it, in camelCase,
// keyed by the id that GET /models reports for the model. An override wins over
// the record's own field (`effectiveModelConfig`). Kimi writes the models of a Kimi
// account here too, under the provider `managed:kimi-code` of type `kimi`.
type kimiModelRecord struct {
	Provider  string `json:"provider"`
	Protocol  string `json:"protocol"`
	OffEffort string `json:"offEffort"`
	Overrides struct {
		OffEffort string `json:"offEffort"`
	} `json:"overrides"`
}

// kimiProviderRecord is the part of a provider record of GET /config that the
// worker reads.
type kimiProviderRecord struct {
	Type string `json:"type"`
}

// offEffort returns the off effort that the record declares, or "".
func (m kimiModelRecord) offEffort() string {
	if declared := strings.TrimSpace(m.Overrides.OffEffort); declared != "" {
		return declared
	}
	return strings.TrimSpace(m.OffEffort)
}

// kimiDeclaredDefaultEffort returns the level that a model declares as its default
// (`default_effort`), when the model offers it, else "". Auto is a choice, not the
// default of a model.
func kimiDeclaredDefaultEffort(item kimiModelItem) string {
	declared := strings.TrimSpace(item.DefaultEffort)
	if declared == "" || !slices.ContainsFunc(kimiModelEfforts(item), func(level *agent.EffortInfo) bool {
		return level.GetId() == declared && level.GetId() != agent.EffortAuto
	}) {
		return ""
	}
	return declared
}

// buildKimiCatalog projects the server's model list.
func buildKimiCatalog(items []kimiModelItem, defaultModel string) kimiCatalog {
	catalog := kimiCatalog{imageModels: make(map[string]bool), managedModels: make(map[string]bool)}
	for _, item := range items {
		id := strings.TrimSpace(item.Model)
		if id == "" {
			continue
		}
		catalog.models = append(catalog.models, &agent.ModelInfo{
			Id:               id,
			DisplayName:      agent.NameOrID(strings.TrimSpace(item.DisplayName), id),
			IsDefault:        id == defaultModel,
			DefaultEffort:    kimiDeclaredDefaultEffort(item),
			SupportedEfforts: kimiModelEfforts(item),
			ContextWindow:    item.MaxContextSize,
		})
		if slices.Contains(item.Capabilities, kimiCapabilityImageIn) {
			catalog.imageModels[id] = true
		}
		if strings.TrimSpace(item.Provider) == kimiManagedProvider {
			catalog.managedModels[id] = true
		}
	}
	if catalog.has(defaultModel) {
		catalog.defaultModel = defaultModel
	}
	return catalog
}

// loadKimiCatalog reads the model list, the configured default, and the record
// of each model and provider of the configuration, which decide where the model
// takes `off` (kimiModelEfforts).
func (a *Agent) loadKimiCatalog(ctx context.Context) (kimiCatalog, error) {
	var models struct {
		Items []kimiModelItem `json:"items"`
	}
	if err := a.api.get(ctx, kimiRouteModels, &models); err != nil {
		return kimiCatalog{}, err
	}
	var config struct {
		DefaultModel string                     `json:"default_model"`
		Thinking     json.RawMessage            `json:"thinking"`
		Models       map[string]json.RawMessage `json:"models"`
		Providers    map[string]json.RawMessage `json:"providers"`
	}
	if err := a.api.get(ctx, kimiRouteConfig, &config); err != nil {
		return kimiCatalog{}, err
	}
	for i, item := range models.Items {
		// A record that the worker cannot read declares nothing.
		var record kimiModelRecord
		if json.Unmarshal(config.Models[strings.TrimSpace(item.Model)], &record) != nil {
			record = kimiModelRecord{}
		}
		providerID := strings.TrimSpace(record.Provider)
		if providerID == "" {
			providerID = strings.TrimSpace(item.Provider)
		}
		var provider kimiProviderRecord
		if json.Unmarshal(config.Providers[providerID], &provider) != nil {
			provider = kimiProviderRecord{}
		}
		models.Items[i].OffEffort = record.offEffort()
		models.Items[i].ProviderType = strings.TrimSpace(provider.Type)
		models.Items[i].Protocol = strings.TrimSpace(record.Protocol)
	}
	catalog := buildKimiCatalog(models.Items, strings.TrimSpace(config.DefaultModel))
	if len(config.Thinking) > 0 {
		// The table is free-form in the server's schema. One the worker cannot
		// read leaves the model's own default as the configured level.
		if err := json.Unmarshal(config.Thinking, &catalog.thinking); err != nil {
			catalog.thinking = kimiThinkingDefaults{}
		}
	}
	return catalog, nil
}

// launchModel chooses the model a session runs: the one the launch asked for
// when the catalog lists it, else the configured default, else the first model.
// The server binds no model to a new session, so an empty answer means the
// first prompt fails; the start refuses that case instead.
func (c kimiCatalog) launchModel(requested string) string {
	if requested != "" && c.has(requested) {
		return requested
	}
	if c.defaultModel != "" {
		return c.defaultModel
	}
	if len(c.models) > 0 {
		return c.models[0].Id
	}
	return ""
}
