package muse

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCatalogRetainsNativeEffortsAndZeroContext(t *testing.T) {
	t.Parallel()
	models, err := decodeCatalog([]byte(`{"models":[{"modelId":"native","displayLabel":"Native","isDefault":true,"contextLimit":0,"variants":["low","high"],"reasoningEffortVariants":[{"tier":"low"},{"tier":"high"}],"defaultReasoningEffort":"high"}]}`))
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.Equal(t, "native", models[0].Id)
	assert.Equal(t, int64(0), models[0].ContextWindow)
	assert.Equal(t, "low", models[0].SupportedEfforts[1].Id)
	assert.Equal(t, "high", models[0].DefaultEffort)
}

// Auto sends the catalog default of a model, so a row that states a default offers Auto ahead of its
// tiers, and a row without one offers none.
func TestCatalogListsAutoOnlyForAModelWithADefault(t *testing.T) {
	t.Parallel()
	models, err := decodeCatalog([]byte(`{"models":[{"modelId":"native","variants":["low","high"],"defaultReasoningEffort":"high"},{"modelId":"plain","variants":["low"]},{"modelId":"unknown","variants":"unknown"}]}`))
	require.NoError(t, err)
	require.Len(t, models, 3)
	tiers := func(model *agent.ModelInfo) []string {
		var ids []string
		for _, effort := range model.SupportedEfforts {
			ids = append(ids, effort.Id)
		}
		return ids
	}
	assert.Equal(t, []string{agent.EffortAuto, "low", "high"}, tiers(models[0]))
	assert.Equal(t, "Auto", models[0].SupportedEfforts[0].Name)
	assert.Contains(t, models[0].SupportedEfforts[0].Description, "not the level in your Muse configuration")
	assert.Equal(t, "high", models[0].DefaultEffort, "the catalog default stays the default of the menu")
	assert.Equal(t, []string{"low"}, tiers(models[1]))
	assert.Empty(t, tiers(models[2]))
}

func TestCatalogRejectsMalformedAndDuplicateModels(t *testing.T) {
	t.Parallel()
	for _, source := range []string{`null`, `{}`, `{"models":[{"modelId":""}]}`, `{"models":[{"modelId":"a"},{"modelId":"a"}]}`, `{"models":[{"modelId":"a","contextLimit":-1}]}`} {
		_, err := decodeCatalog([]byte(source))
		require.Error(t, err, source)
	}
}
