package droid

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func TestRegistrationDoesNotOfferAnUnknownCustomModel(t *testing.T) {
	t.Parallel()
	// The CLI builds custom model IDs from the user's settings. The worker
	// cannot choose one before it reads the running session's catalog.
	assert.Empty(t, Registration().DefaultModels)
}

func effortOptionIDs(group *leapmuxv1.AvailableOptionGroup) []string {
	ids := make([]string, 0, len(group.GetOptions()))
	for _, option := range group.GetOptions() {
		ids = append(ids, option.GetId())
	}
	return ids
}

// Droid reports no level for a session whose settings hold none. The agent then
// reports no effort, so the startup handoff stores none: a level that nobody
// chose and that Droid did not report must never reach the stored row.
func TestDroidEffortGroupReportsNoLevelThatDroidDidNotReport(t *testing.T) {
	t.Parallel()
	for name, catalog := range map[string]droidCatalog{
		"a model that the catalog omits": {},
		"a model with its own ladder":    {models: []droidModel{{id: "custom:Droid-0", efforts: []string{"off", "low", "medium", "high"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := &Agent{settings: droidSettings{model: "custom:Droid-0", permissionMode: "default"}, catalog: catalog}
			group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, group)
			assert.Empty(t, group.GetCurrentValue())
			assert.Empty(t, group.GetDefaultValue())
			assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort)
		})
	}
}

// Droid has no automatic level, so LeapMux offers Auto only for a model that
// states its own default: Auto states that level. The description names it, so
// the reader sees what Auto runs.
func TestDroidEffortGroupListsAutoFirstForAModelWithADefault(t *testing.T) {
	t.Parallel()
	models := []droidModel{
		{id: "claude-fable-5.1", efforts: []string{"off", "low", "medium", "high", "xhigh", "max"}, defaultEffort: "high"},
		{id: "custom:Droid-0", efforts: []string{"none"}},
	}

	group := droidEffortGroup("low", models, "claude-fable-5.1")
	assert.Equal(t, []string{agent.EffortAuto, "off", "low", "medium", "high", "xhigh", "max"}, effortOptionIDs(group))
	assert.Equal(t, "low", group.GetCurrentValue())
	auto := group.GetOptions()[0]
	assert.Equal(t, "Auto", auto.GetName())
	assert.Equal(t, "Use the model's default effort (High), not the level in your Droid settings", auto.GetDescription())

	assert.Equal(t, []string{"none"}, effortOptionIDs(droidEffortGroup("", models, "custom:Droid-0")), "a model without a default offers no Auto")
	assert.NotContains(t, effortOptionIDs(droidEffortGroup("", models, "custom:missing")), agent.EffortAuto, "a model that the catalog omits offers no Auto")
}

// The static group serves an agent that is not running. It lists Auto, so a
// stored Auto stays visible, and it names no default level.
func TestDroidStaticEffortGroupListsAutoAndNoDefault(t *testing.T) {
	t.Parallel()
	group := optionids.GroupByID(Registration().OptionGroups, agent.OptionIDEffort)
	require.NotNil(t, group)
	assert.Equal(t, []string{agent.EffortAuto, "none", "low", "medium", "high"}, effortOptionIDs(group))
	assert.Empty(t, group.GetDefaultValue())
	assert.Equal(t, "Use the model's default effort, not the level in your Droid settings", group.GetOptions()[0].GetDescription())
}

func TestDroidModelFromNativeReadsTheDefaultEffort(t *testing.T) {
	t.Parallel()
	var native droidCatalogModel
	require.NoError(t, json.Unmarshal([]byte(`{"id":"claude-fable-5.1","displayName":"Fable 5.1","supportedReasoningEfforts":["off","high"],"defaultReasoningEffort":"high"}`), &native))
	model := droidModelFromNative(native)
	assert.Equal(t, "high", model.defaultEffort)
	assert.Equal(t, []string{"off", "high"}, model.efforts)
}
