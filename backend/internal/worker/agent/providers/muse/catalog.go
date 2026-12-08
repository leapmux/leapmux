package muse

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func decodeCatalog(raw []byte) ([]*agent.ModelInfo, error) {
	var result struct {
		Models *[]struct {
			ID          string          `json:"modelId"`
			Label       string          `json:"displayLabel"`
			Description string          `json:"description"`
			IsDefault   bool            `json:"isDefault"`
			Context     *int64          `json:"contextLimit"`
			Variants    json.RawMessage `json:"variants"`
			Described   []struct {
				Tier        string `json:"tier"`
				Description string `json:"description"`
			} `json:"reasoningEffortVariants"`
			DefaultEffort string `json:"defaultReasoningEffort"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.Models == nil {
		return nil, fmt.Errorf("the Muse catalog contains no model list")
	}
	models := make([]*agent.ModelInfo, 0, len(*result.Models))
	ids := make(map[string]bool)
	for _, row := range *result.Models {
		if strings.TrimSpace(row.ID) == "" || ids[row.ID] || (row.Context != nil && *row.Context < 0) {
			return nil, fmt.Errorf("the Muse catalog contains an invalid or repeated model")
		}
		ids[row.ID] = true
		label := row.Label
		if label == "" {
			label = row.ID
		}
		model := &agent.ModelInfo{Id: row.ID, DisplayName: label, Description: row.Description, IsDefault: row.IsDefault, DefaultEffort: row.DefaultEffort}
		if row.Context != nil {
			model.ContextWindow = *row.Context
		}
		var variants []string
		if len(row.Variants) != 0 && string(row.Variants) != `"unknown"` {
			if err := json.Unmarshal(row.Variants, &variants); err != nil {
				return nil, fmt.Errorf("decode the Muse effort catalog: %w", err)
			}
		}
		seen := make(map[string]bool)
		for _, tier := range variants {
			if !validEffort(tier) || seen[tier] {
				return nil, fmt.Errorf("the Muse catalog contains an invalid or repeated effort")
			}
			seen[tier] = true
			effort := &agent.EffortInfo{Id: tier, Name: strings.ToUpper(tier[:1]) + tier[1:]}
			for _, described := range row.Described {
				if described.Tier == tier {
					effort.Description = described.Description
				}
			}
			model.SupportedEfforts = append(model.SupportedEfforts, effort)
		}
		if model.DefaultEffort != "" && !seen[model.DefaultEffort] {
			return nil, fmt.Errorf("the Muse default effort is outside its catalog")
		}
		if model.DefaultEffort != "" {
			// Auto sends this default (applyEffort). A row without one has no level that Auto could send.
			model.SupportedEfforts = append([]*agent.EffortInfo{museAutoEffort()}, model.SupportedEfforts...)
		}
		models = append(models, model)
	}
	return models, nil
}

// museAutoEffort is LeapMux's Auto: run the model's own default effort. Muse has no request that
// asks for that default, so Auto sends the catalog default of the model (defaultReasoningEffort) as
// the standing default of the session, which overrides the level of the Muse configuration.
func museAutoEffort() *agent.EffortInfo {
	return &agent.EffortInfo{
		Id:          agent.EffortAuto,
		Name:        providerkit.EffortLabel(agent.EffortAuto),
		Description: "Use the model's default effort, not the level in your Muse configuration",
	}
}

// validEffort reports whether Muse admits value as a tier. Auto is no tier: applyEffort turns it into
// the catalog default of the model first.
func validEffort(value string) bool {
	switch value {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return true
	default:
		return false
	}
}
