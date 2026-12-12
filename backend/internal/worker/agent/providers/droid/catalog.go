package droid

import (
	"fmt"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// droidCatalogModel is one model record from the native session catalog.
type droidCatalogModel struct {
	ID                        string   `json:"id"`
	DisplayName               string   `json:"displayName"`
	SupportedReasoningEfforts []string `json:"supportedReasoningEfforts"`
	// DefaultReasoningEffort is the model's own default level: a built-in
	// model's default, or for a custom model the level of its own settings
	// entry when its ladder holds that level, else a level of the ladder.
	DefaultReasoningEffort string `json:"defaultReasoningEffort"`
	SupportsPDFs           *bool  `json:"supportsPDFs"`
	ModelProvider          string `json:"modelProvider"`
	IsCustom               bool   `json:"isCustom"`
}

func droidModelFromNative(native droidCatalogModel) droidModel {
	model := droidModel{
		id: native.ID, displayName: native.DisplayName,
		efforts: native.SupportedReasoningEfforts, defaultEffort: native.DefaultReasoningEffort,
	}
	if native.SupportsPDFs != nil {
		model.supportsPDF = *native.SupportsPDFs
	} else if native.IsCustom {
		// Droid omits the PDF flag on custom models. Its Anthropic and Responses
		// converters retain documents; generic Chat and Bedrock Converse do not.
		model.supportsPDF = native.ModelProvider == "anthropic" || native.ModelProvider == "openai"
	}
	return model
}

// droidModelGroup builds the model option group from the session's catalog.
func droidModelGroup(models []droidModel, current string) *leapmuxv1.AvailableOptionGroup {
	group := &leapmuxv1.AvailableOptionGroup{
		Id:           agent.OptionIDModel,
		Label:        "Model",
		CurrentValue: current,
		Mutable:      true,
		Order:        agent.OptionOrderModel,
	}
	for _, m := range models {
		description := ""
		if m.supportsPDF {
			description = fmt.Sprintf("Supports PDF attachments up to %d MiB", droidMaxPDFBytes/(1024*1024))
		}
		group.Options = append(group.Options, &leapmuxv1.AvailableOption{
			Id:          m.id,
			Name:        m.displayName,
			Description: description,
		})
	}
	if group.CurrentValue == "" && len(group.Options) > 0 {
		group.CurrentValue = group.Options[0].GetId()
	}
	return group
}

// droidEffortGroup builds the effort group. A model that states its own ladder
// narrows the choices; a model that states none takes Droid's static levels. A
// model that states its default effort also offers Auto, first. current is ""
// when Droid reports no level, and the group then selects none.
func droidEffortGroup(current string, models []droidModel, modelID string) *leapmuxv1.AvailableOptionGroup {
	model := droidFindModel(models, modelID)
	options := droidEffortLevels
	if model != nil && len(model.efforts) > 0 {
		options = droidEffortOptions(model.efforts)
	}
	if model != nil && model.defaultEffort != "" {
		options = append([]*leapmuxv1.AvailableOption{droidAutoEffortOption(model.defaultEffort)}, options...)
	}
	// A fresh group, never a copy of the static one: a proto message holds a lock.
	return &leapmuxv1.AvailableOptionGroup{
		Id:           agent.OptionIDEffort,
		Label:        "Effort",
		CurrentValue: current,
		Mutable:      true,
		Order:        agent.OptionOrderEffort,
		Options:      options,
	}
}

// droidEffortOptions builds the option list for a ladder.
func droidEffortOptions(ladder []string) []*leapmuxv1.AvailableOption {
	options := make([]*leapmuxv1.AvailableOption, 0, len(ladder))
	for _, e := range ladder {
		options = append(options, &leapmuxv1.AvailableOption{Id: e, Name: droidEffortName(e)})
	}
	return options
}

// droidEffortName is the label of one of Droid's levels.
func droidEffortName(effort string) string {
	switch effort {
	case contracts.DroidEffortNone:
		return "None"
	case contracts.DroidEffortLow:
		return "Low"
	case contracts.DroidEffortMedium:
		return "Medium"
	case contracts.DroidEffortHigh:
		return "High"
	default:
		return effort
	}
}

// droidAutoEffortDescription states what Auto runs for a model whose default
// level LeapMux does not know yet.
const droidAutoEffortDescription = "Use the model's default effort, not the level in your Droid settings"

// droidAutoEffortOption is the Auto option of a model whose default is level.
// Droid has no automatic level, so Auto states that level (see
// Agent.UpdateSettings).
func droidAutoEffortOption(level string) *leapmuxv1.AvailableOption {
	return &leapmuxv1.AvailableOption{
		Id:          agent.EffortAuto,
		Name:        providerkit.EffortLabel(agent.EffortAuto),
		Description: fmt.Sprintf("Use the model's default effort (%s), not the level in your Droid settings", droidEffortName(level)),
	}
}

// droidFindModel returns the catalog entry of a model, or nil when the catalog
// omits it.
func droidFindModel(models []droidModel, modelID string) *droidModel {
	for i := range models {
		if models[i].id == modelID {
			return &models[i]
		}
	}
	return nil
}

// droidModelDefaultEffort returns the default level of a model, or "" when the
// catalog omits the model or the model states none.
func droidModelDefaultEffort(models []droidModel, modelID string) string {
	if model := droidFindModel(models, modelID); model != nil {
		return model.defaultEffort
	}
	return ""
}

// droidModelOffersEffort reports whether modelID's effort ladder offers level,
// matching the options that droidEffortGroup builds.
func droidModelOffersEffort(models []droidModel, modelID, level string) bool {
	if model := droidFindModel(models, modelID); model != nil && len(model.efforts) > 0 {
		return slices.Contains(model.efforts, level)
	}
	return slices.ContainsFunc(droidEffortLevels, func(o *leapmuxv1.AvailableOption) bool {
		return o.GetId() == level
	})
}
