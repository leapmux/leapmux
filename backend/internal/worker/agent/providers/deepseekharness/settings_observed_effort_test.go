package deepseekharness

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func deepseekEffortGroup(t *testing.T, a *Agent) *leapmuxv1.AvailableOptionGroup {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	return group
}

// A new agent keeps the native default selection, whose effort comes from the
// profile's `agent-default-model`. Nobody chose that effort in LeapMux, so the
// agent shows it as observed and never reports it as the effort: a stored level
// would be stated at every later launch, and the profile would stop deciding.
func TestOptionGroupsObserveTheEffortThatNobodyChose(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, profileDefaultFixture))
	require.NoError(t, err)
	a.catalog, a.selection = catalog, catalog.defaultSelection

	group := deepseekEffortGroup(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "max", group.GetObservedValue())
	assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort)
	assert.NotContains(t, agent.CurrentOptions(a.OptionGroups()), agent.OptionIDEffort, "the persist map carries no effort")
}

// A chosen level stays the effort over an update that states no effort for the
// same model, and it has no observed value.
func TestUpdateSettingsKeepsAChosenLevelAsTheEffort(t *testing.T) {
	t.Parallel()
	a := newOfflineAgent(t, &agenttest.Sink{})
	catalog, err := convertModelCatalog(decodeNativeCatalog(t, twoReasoningModelsFixture))
	require.NoError(t, err)
	a.catalog, a.selection = catalog, catalog.defaultSelection
	serveNativeSettings(t, a)
	require.Equal(t, "off", a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "off"}).ConfirmedOptions()[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-official/deepseek-flash"})

	assert.Equal(t, "off", result.ConfirmedOptions()[agent.OptionIDEffort])
	group := deepseekEffortGroup(t, a)
	assert.Equal(t, "off", group.GetCurrentValue())
	assert.Empty(t, group.GetObservedValue())
}

// A startup or a resume with no stored effort keeps the native default selection, so the
// profile's level runs. Nobody chose it in LeapMux, so it stays observed, and the startup persist
// (the current options) carries no effort. A stored level, or a stored Auto that resolve maps to
// the model's default, is a choice.
func TestStartupSettingsObserveTheEffortThatNobodyStored(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		model, effort, sent, current, observed string
	}{
		"a new agent":              {sent: "max", observed: "max"},
		"the model of the profile": {model: "deepseek-official/deepseek-flash", sent: "max", observed: "max"},
		"another model":            {model: "deepseek-official/deepseek-pro", sent: "off", observed: "off"},
		"a stored level":           {model: "deepseek-official/deepseek-flash", effort: "off", sent: "off", current: "off"},
		"a stored Auto":            {model: "deepseek-official/deepseek-flash", effort: agent.EffortAuto, sent: "high", current: "high"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newOfflineAgent(t, &agenttest.Sink{})
			catalog, err := convertModelCatalog(decodeNativeCatalog(t, profileDefaultFixture))
			require.NoError(t, err)
			a.catalog, a.selection = catalog, catalog.defaultSelection
			calls := serveNativeSettings(t, a)
			options := optionmap.Map{
				agent.OptionIDPermissionMode:               contracts.DeepseekHarnessModeAct,
				contracts.DeepseekHarnessOptionPermissions: contracts.DeepseekHarnessPermissionPresetWorkspaceWrite,
			}
			if tc.model != "" {
				options[agent.OptionIDModel] = tc.model
			}
			if tc.effort != "" {
				options[agent.OptionIDEffort] = tc.effort
			}

			require.NoError(t, a.applyStartupSettings("native-root", agent.Options{Options: options}, false))

			selection := calls.first("session/selectModel")
			require.NotNil(t, selection)
			request, _ := selection["request"].(map[string]any)
			assert.Equal(t, tc.sent, request["reasoningEffort"], "the level that the profile or the choice decides")
			group := deepseekEffortGroup(t, a)
			assert.Equal(t, tc.current, group.GetCurrentValue())
			assert.Equal(t, tc.observed, group.GetObservedValue())
			assert.Equal(t, tc.current, agent.CurrentOptions(a.OptionGroups())[agent.OptionIDEffort], "the startup persist carries only a choice")
		})
	}
}
