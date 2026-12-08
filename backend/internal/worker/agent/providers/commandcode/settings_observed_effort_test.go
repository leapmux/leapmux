package commandcode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// observedEffortModels are two models whose levels the effort tests use.
var observedEffortModels = []*agent.ModelInfo{
	{Id: "model-a", SupportedEfforts: []*agent.EffortInfo{{Id: "low"}, {Id: "medium"}, {Id: "high"}, {Id: "max"}}},
	{Id: "model-b", SupportedEfforts: []*agent.EffortInfo{{Id: "low"}, {Id: "high"}}},
}

func commandCodeEffortGroup(t *testing.T, a *Agent) *leapmuxv1.AvailableOptionGroup {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	return group
}

// The host reports the level that it runs for an agent that nobody chose an
// effort for. That level comes from the host's configuration, so the agent
// shows it as observed and never reports it as the effort: a stored level
// would be stated at every later launch, and the configuration would stop
// deciding.
func TestStateOfAnUnchosenEffortIsObservedOnly(t *testing.T) {
	a, sink := testAgent(t)
	a.Mu.Lock()
	a.model, a.models = "model-a", observedEffortModels
	a.Mu.Unlock()

	require.NoError(t, a.applyState(json.RawMessage(`{"protocolVersion":1,"session":{"id":"native-session","model":"model-a","effort":"medium","permissionMode":"default"}}`)))
	a.sink.PersistSettingsRefresh(a.SettingsSnapshot().SurfacedOptions)

	group := commandCodeEffortGroup(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "medium", group.GetObservedValue())
	assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort)
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the startup persist carries no effort")
}

// D1: the Worker clears a chosen level that the new model lacks, so the
// request carries the model alone. The selection then becomes empty, and the
// level that the host runs for the new model is observed, never confirmed: the
// level of its configuration or of the session, or none.
func TestSettingsModelSwitchWithoutEffortObservesTheHostLevel(t *testing.T) {
	for name, tc := range map[string]struct {
		held     map[string]string
		observed string
	}{
		"the host holds a level for the new model":  {held: map[string]string{"model-a": "max", "model-b": "high"}, observed: "high"},
		"the host holds no level for the new model": {held: map[string]string{"model-a": "max"}},
	} {
		t.Run(name, func(t *testing.T) {
			host := &nativeEffortHost{model: "model-a", efforts: tc.held}
			a, sink := agentWithPeerSink(t, host.handle)
			a.Mu.Lock()
			a.model, a.effort, a.models = "model-a", "max", observedEffortModels
			a.Mu.Unlock()
			chosen := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "model-a", agent.OptionIDEffort: "max"})
			require.True(t, chosen.AppliedLive)
			require.Equal(t, "max", chosen.ConfirmedOptions()[agent.OptionIDEffort], "a chosen level is the effort")
			require.Equal(t, "max", sink.LastSettingsRefresh().Effort)
			host.calls = nil

			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "model-b"})

			assert.Equal(t, []string{methodSetModel, methodSessionState}, host.calls, "no stale tier follows the model")
			require.True(t, result.AppliedLive)
			assert.Equal(t, "model-b", result.ConfirmedOptions()[agent.OptionIDModel])
			assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
			assert.Equal(t, "model-b", sink.LastSettingsRefresh().Model, "the refresh publishes the catalog of the new model")
			assert.Empty(t, sink.LastSettingsRefresh().Effort, "the refresh stores no level that nobody chose")
			group := commandCodeEffortGroup(t, a)
			assert.Empty(t, group.GetCurrentValue())
			assert.Equal(t, tc.observed, group.GetObservedValue())
		})
	}
}

// `auto` has no native meaning here, so a request for it sends no setter and
// leaves the effort unchosen, also with a model switch: the host's
// configuration decides, and its level is observed. A relaunch would only
// resume the session's last level, so no restart follows.
func TestSettingsAutoEffortLeavesTheEffortUnchosen(t *testing.T) {
	for name, tc := range map[string]struct {
		options optionmap.Map
		calls   []string
	}{
		"Auto for the same model":  {options: optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}, calls: []string{methodSessionState}},
		"Auto with a model switch": {options: optionmap.Map{agent.OptionIDModel: "model-b", agent.OptionIDEffort: agent.EffortAuto}, calls: []string{methodSetModel, methodSessionState}},
	} {
		t.Run(name, func(t *testing.T) {
			host := &nativeEffortHost{model: "model-a", efforts: map[string]string{"model-a": "high", "model-b": "high"}}
			a := agentWithPeer(t, host.handle)
			a.Mu.Lock()
			a.model, a.effort, a.effortChosen, a.models = "model-a", "high", true, observedEffortModels
			a.Mu.Unlock()

			result := a.UpdateSettings(tc.options)

			assert.Equal(t, tc.calls, host.calls, "no setter for auto, and no restart")
			require.True(t, result.AppliedLive)
			assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
			group := commandCodeEffortGroup(t, a)
			assert.Empty(t, group.GetCurrentValue())
			assert.Equal(t, "high", group.GetObservedValue())
		})
	}
}

// A chosen level stays the effort, with no observed value, also over an update
// that states another axis.
func TestSettingsChosenLevelIsTheEffortWithoutAnObservedValue(t *testing.T) {
	host := &nativeEffortHost{model: "model-a", efforts: map[string]string{"model-a": "medium"}}
	a := agentWithPeer(t, host.handle)
	a.Mu.Lock()
	a.model, a.effort, a.models = "model-a", "medium", observedEffortModels
	a.Mu.Unlock()

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "model-a", agent.OptionIDEffort: "low"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
	again := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "model-a"})
	require.True(t, again.AppliedLive)
	assert.Equal(t, "low", again.ConfirmedOptions()[agent.OptionIDEffort], "an update without an effort keeps the choice")

	group := commandCodeEffortGroup(t, a)
	assert.Equal(t, "low", group.GetCurrentValue())
	assert.Empty(t, group.GetObservedValue())
}
