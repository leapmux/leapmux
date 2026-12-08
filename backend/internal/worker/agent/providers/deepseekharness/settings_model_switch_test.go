package deepseekharness

import (
	"testing"

	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two models that offer the same tiers, as the models of one native connection do: the native
// adapter states one effort list for the whole connection. The models differ in their default.
const sharedTiersFixture = `{"default":{"provider":"deepseek-official","model":"deepseek-flash"},"groups":[{"id":"deepseek-official","name":"DeepSeek","models":[{"id":"deepseek-flash","name":"Flash","reasoning":{"defaultEffort":"high","efforts":[{"id":"off"},{"id":"low"},{"id":"high"},{"id":"max"}]}},{"id":"deepseek-pro","name":"Pro","reasoning":{"defaultEffort":"max","efforts":[{"id":"off"},{"id":"low"},{"id":"high"},{"id":"max"}]}}]}]}`

// The Worker sends the merged options of a model-only edit: the new model and the inherited effort.
// When the new model offers that tier, the tier survives. The native process accepts the model and
// the effort in one request, and it rejects an effort that the model does not offer without
// clamping it.
func TestUpdateSettingsKeepsTheInheritedEffortOnAModelSwitch(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, sharedTiersFixture))
	require.NoError(t, err)
	a.catalog = catalog
	a.selection = modelSelection{Provider: "deepseek-official", Model: "deepseek-flash", Effort: "low"}
	calls := serveNativeSettings(t, a)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-official/deepseek-pro", agent.OptionIDEffort: "low"})

	assert.Equal(t, "deepseek-official/deepseek-pro", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort], "the new model offers low, so the tier survives instead of its default max")
	selection := calls.first("session/selectModel")
	require.NotNil(t, selection)
	assert.Equal(t, map[string]any{"sessionId": "native-root", "provider": "deepseek-official", "model": "deepseek-pro", "reasoningEffort": "low"}, selection["request"])
	assert.Equal(t, 1, countCalls(calls, "session/selectModel"), "the model and the effort travel in one request")
}

// On a model switch, the Worker clears a held tier that the new model does not offer
// (clearEffortUnsupportedByModel), so the request carries the model alone. The provider then
// states no stale tier: it selects the new model at the default of its route, which is the level
// that dsh runs for a selection without an effort. Nobody chose that level, so the agent observes
// it and confirms and stores no effort.
func TestUpdateSettingsSelectsTheRouteDefaultWhenTheWorkerClearsTheEffortOnAModelSwitch(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, twoReasoningModelsFixture))
	require.NoError(t, err)
	a.catalog = catalog
	a.selection, a.effortChosen = modelSelection{Provider: "deepseek-official", Model: "deepseek-flash", Effort: "max"}, true
	calls := serveNativeSettings(t, a)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-official/deepseek-pro"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "deepseek-official/deepseek-pro", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort, "the cleared max is no choice any more")
	selection := calls.first("session/selectModel")
	require.NotNil(t, selection)
	assert.Equal(t, map[string]any{"sessionId": "native-root", "provider": "deepseek-official", "model": "deepseek-pro", "reasoningEffort": "off"}, selection["request"])
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the stored row learns no level that nobody chose")
	group := deepseekEffortGroup(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "off", group.GetObservedValue(), "the route default of the new model runs")
}

// An update that states the current model again and no effort, such as a permission change of an
// agent whose row holds no effort, changes no model. The live level stays, still observed:
// resetting it to the route default would change a level that nobody asked to change.
func TestUpdateSettingsKeepsTheLiveEffortWhenTheModelDoesNotChange(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newOfflineAgent(t, sink)
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, twoReasoningModelsFixture))
	require.NoError(t, err)
	a.catalog = catalog
	a.selection = modelSelection{Provider: "deepseek-official", Model: "deepseek-flash", Effort: "max"}
	calls := serveNativeSettings(t, a)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-official/deepseek-flash"})

	require.True(t, result.AppliedLive)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Equal(t, "max", deepseekEffortGroup(t, a).GetObservedValue())
	selection := calls.first("session/selectModel")
	require.NotNil(t, selection)
	assert.Equal(t, map[string]any{"sessionId": "native-root", "provider": "deepseek-official", "model": "deepseek-flash", "reasoningEffort": "max"}, selection["request"])
}

func countCalls(calls *nativeCalls, method string) int {
	count := 0
	for _, name := range calls.methods() {
		if name == method {
			count++
		}
	}
	return count
}
