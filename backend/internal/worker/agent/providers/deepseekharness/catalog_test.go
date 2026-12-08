package deepseekharness

import (
	"encoding/json"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeNativeCatalog(t *testing.T, text string) nativeModelCatalog {
	t.Helper()
	var native nativeModelCatalog
	require.NoError(t, json.Unmarshal([]byte(text), &native))
	return native
}

const catalogFixture = `{"default":{"provider":"deepseek-official","model":"deepseek-flash"},"groups":[{"id":"deepseek-official","name":"DeepSeek","models":[{"id":"deepseek-flash","name":"Flash","reasoning":{"defaultEffort":"high","efforts":[{"id":"off","name":"Off"},{"id":"high","name":"High"}]}},{"id":"model/no-reasoning","name":""}]}]}`

func TestConvertModelCatalog(t *testing.T) {
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, catalogFixture))
	require.NoError(t, err)
	require.Len(t, catalog.models, 2)
	assert.Equal(t, "deepseek-official/deepseek-flash", catalog.models[0].Id)
	assert.Equal(t, "Flash", catalog.models[0].DisplayName)
	assert.True(t, catalog.models[0].IsDefault)
	assert.Equal(t, "high", catalog.models[0].DefaultEffort)
	require.Len(t, catalog.models[0].SupportedEfforts, 2)
	assert.Equal(t, "off", catalog.models[0].SupportedEfforts[0].Id)
	assert.Equal(t, "model/no-reasoning", catalog.models[1].DisplayName)
	assert.False(t, catalog.models[1].IsDefault)
	assert.Empty(t, catalog.models[1].SupportedEfforts)
}

func TestConvertModelCatalogRejectsInvalidNativeCatalog(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"default":{"provider":"p","model":"m"},"groups":[]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"","models":[{"id":"m"}]}]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"p","models":[{"id":""}]}]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"p","models":[{"id":"m"},{"id":"m"}]}]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"p","models":[{"id":"m","reasoning":{"defaultEffort":"absent","efforts":[{"id":"high"}]}}]}]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"p","models":[{"id":"m","reasoning":{"efforts":[{"id":""}]}}]}]}`,
		`{"default":{"provider":"p","model":"m"},"groups":[{"id":"p","models":[{"id":"m","reasoning":{"efforts":[{"id":"high"},{"id":"high"}]}}]}]}`,
	} {
		t.Run(raw, func(t *testing.T) { _, err := convertModelCatalog(decodeNativeCatalog(t, raw)); require.Error(t, err) })
	}
}

func TestModelSelectionUsesNativeDefaultsAndExactEffort(t *testing.T) {
	c, err := convertModelCatalog(decodeNativeCatalog(t, catalogFixture))
	require.NoError(t, err)
	selection, err := c.resolve(c.defaultSelection, "", "")
	require.NoError(t, err)
	assert.Equal(t, "high", selection.Effort)
	selection, err = c.resolve(selection, "", "off")
	require.NoError(t, err)
	assert.Equal(t, "off", selection.Effort)
	selection, err = c.resolve(selection, "deepseek-official/model/no-reasoning", "")
	require.NoError(t, err)
	assert.Empty(t, selection.Effort)
	for _, tc := range []struct{ model, effort string }{{"missing", ""}, {"deepseek-official/missing", ""}, {"", "unknown"}, {"deepseek-official/model/no-reasoning", "high"}} {
		_, err := c.resolve(c.defaultSelection, tc.model, tc.effort)
		require.Error(t, err)
	}
}

// Two reasoning models with different defaults, and a model without reasoning. A request can
// carry agent.EffortAuto, for example `leapmux agent set --effort auto`, although the menu does
// not offer it. The provider reads Auto as "the effort that the selected model declares as its
// default", which is the level that dsh runs for a selection without an effort.
const twoReasoningModelsFixture = `{"default":{"provider":"deepseek-official","model":"deepseek-flash"},"groups":[{"id":"deepseek-official","name":"DeepSeek","models":[{"id":"deepseek-flash","name":"Flash","reasoning":{"defaultEffort":"high","efforts":[{"id":"off"},{"id":"high"},{"id":"max"}]}},{"id":"deepseek-pro","name":"Pro","reasoning":{"defaultEffort":"off","efforts":[{"id":"off"},{"id":"low"}]}},{"id":"plain","name":"Plain"}]}]}`

// profileDefaultFixture is twoReasoningModelsFixture with a native default selection that states
// its own effort: the profile's `agent-default-model` selects Flash at max, while the route of
// Flash defaults to high.
const profileDefaultFixture = `{"default":{"provider":"deepseek-official","model":"deepseek-flash","reasoningEffort":"max"},"groups":[{"id":"deepseek-official","name":"DeepSeek","models":[{"id":"deepseek-flash","name":"Flash","reasoning":{"defaultEffort":"high","efforts":[{"id":"off"},{"id":"high"},{"id":"max"}]}},{"id":"deepseek-pro","name":"Pro","reasoning":{"defaultEffort":"off","efforts":[{"id":"off"},{"id":"low"}]}},{"id":"plain","name":"Plain"}]}]}`

// A new agent states no effort, so the profile's own configuration decides: Start begins from the
// native default selection, which carries the level of the profile's `agent-default-model`. A
// stated model that is the same model keeps that level. Another model has no configured level,
// so it runs the default of its route, as dsh does for a selection without an effort.
func TestModelSelectionOfANewAgentKeepsTheEffortOfTheNativeDefault(t *testing.T) {
	c, err := convertModelCatalog(decodeNativeCatalog(t, profileDefaultFixture))
	require.NoError(t, err)
	require.Equal(t, "max", c.defaultSelection.Effort)
	for _, tc := range []struct {
		name, model, want string
	}{
		{"no stored model", "", "max"},
		{"the model of the native default", "deepseek-official/deepseek-flash", "max"},
		{"another model", "deepseek-official/deepseek-pro", "off"},
		{"a model without reasoning", "deepseek-official/plain", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection, err := c.resolve(c.defaultSelection, tc.model, "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, selection.Effort)
		})
	}
}

func TestModelSelectionReadsEffortAutoAsTheDefaultOfTheSelectedModel(t *testing.T) {
	c, err := convertModelCatalog(decodeNativeCatalog(t, twoReasoningModelsFixture))
	require.NoError(t, err)
	flash := modelSelection{Provider: "deepseek-official", Model: "deepseek-flash", Effort: "max"}
	for _, tc := range []struct {
		name, model, effort, want string
	}{
		{"a switch to a model that has another default effort", "deepseek-official/deepseek-pro", agent.EffortAuto, "off"},
		{"the same model", "", agent.EffortAuto, "high"},
		{"a switch to a model without reasoning", "deepseek-official/plain", agent.EffortAuto, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection, err := c.resolve(flash, tc.model, tc.effort)
			require.NoError(t, err)
			assert.Equal(t, tc.want, selection.Effort)
		})
	}
}

func TestModelSelectionStillRefusesAnEffortThatTheModelDoesNotOffer(t *testing.T) {
	c, err := convertModelCatalog(decodeNativeCatalog(t, twoReasoningModelsFixture))
	require.NoError(t, err)
	flash := modelSelection{Provider: "deepseek-official", Model: "deepseek-flash", Effort: "high"}
	for _, tc := range []struct{ model, effort string }{
		{"deepseek-official/deepseek-pro", "max"},
		{"deepseek-official/plain", "high"},
		{"", "automatic"},
	} {
		_, err := c.resolve(flash, tc.model, tc.effort)
		require.Error(t, err, tc.model+" "+tc.effort)
	}
}
