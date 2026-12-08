package codewhale

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// threadRoute is the test thread's own route.
var threadRoute = threadPath(testThreadID, "")

// settledAgent is an agent whose thread runs deepseek-flash in agent mode with
// the ask posture, and whose catalog holds two models.
func settledAgent(t *testing.T, rt *fakeRuntime) (*Agent, *agenttest.ControlSink) {
	t.Helper()
	a, sink := newTestAgent(t, rt)
	a.applyThreadRecordLocked(threadRecord{ID: testThreadID, Model: "deepseek-flash", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask"})
	a.applyModelCatalog([]providerModel{
		{ID: "deepseek-flash", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low", "high"}},
		{ID: "deepseek-pro", ReasoningEffort: capabilityUnsupported},
	})
	return a, sink
}

// An agent that nobody chose an effort for reports none: the runtime reports no
// level, and Auto is a choice of its own.
func TestOptionGroupsStateEveryAxis(t *testing.T) {
	t.Parallel()
	a, _ := settledAgent(t, nil)
	options := agent.CurrentOptions(a.OptionGroups())
	want := map[string]string{
		agent.OptionIDModel:           "deepseek-flash",
		contracts.CodewhaleOptionMode: contracts.CodewhaleModeAgent,
		agent.OptionIDPermissionMode:  contracts.CodewhalePostureAsk,
		"outputStyle":                 "auto",
	}
	assert.Equal(t, want, map[string]string(options))
	assert.Equal(t, want, map[string]string(a.SettingsSnapshot().SurfacedOptions))
	effort := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, effort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Empty(t, effort.GetObservedValue(), "the runtime reports no level that runs")
	assert.Empty(t, effort.GetDefaultValue(), "Auto is not what runs when nobody chose an effort")
	assert.Equal(t, agent.EffortAuto, effort.GetOptions()[0].GetId(), "Auto stays the first choice")
}

// nextTurnEffort sends one turn and returns the reasoning_effort of its request,
// or nil when the request states none.
func nextTurnEffort(t *testing.T, rt *fakeRuntime, a *Agent) any {
	t.Helper()
	acceptTurns(rt, testTurnID)
	require.NoError(t, agenttest.SendInput(a, "Go.", nil))
	return rt.lastBody(t, http.MethodPost, turnsRoute)["reasoning_effort"]
}

// requireConfirmedEffort requires a confirmed effort settlement of want.
func requireConfirmedEffort(t *testing.T, result agent.SettingsApplyResult, want string) {
	t.Helper()
	settlement := result.Settlements[agent.OptionIDEffort]
	assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	assert.Equal(t, want, *settlement.Value)
	assert.Equal(t, want, result.SurfacedOptions[agent.OptionIDEffort])
}

// Auto applies live: no thread update and no restart, and the next turn states
// Codewhale's own `auto` tier, which overrides the configuration.
func TestUpdateSettingsAppliesAutoLive(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, sink := settledAgent(t, rt)
	a.settings.effort = "low"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	assert.True(t, result.AppliedLive)
	assert.Empty(t, rt.requestsTo(http.MethodPatch, threadRoute))
	requireConfirmedEffort(t, result, agent.EffortAuto)
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
	assert.Equal(t, agent.EffortAuto, agent.CurrentOptions(a.OptionGroups())[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, nextTurnEffort(t, rt, a))
}

// A level after Auto replaces it, and the next turn states the level.
func TestUpdateSettingsStatesALevelAfterAuto(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, _ := settledAgent(t, rt)
	a.settings.effort = agent.EffortAuto

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
	requireConfirmedEffort(t, result, "low")
	assert.Equal(t, "low", nextTurnEffort(t, rt, a))
}

// Every model with an effort axis offers Auto, so a model switch keeps it,
// whether the request restates it or carries no effort, and the next turn on
// the new model states it again.
func TestUpdateSettingsKeepsAutoAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	for name, requested := range map[string]optionmap.Map{
		"restated":  {agent.OptionIDModel: "deepseek-lite", agent.OptionIDEffort: agent.EffortAuto},
		"no effort": {agent.OptionIDModel: "deepseek-lite"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rt := newFakeRuntime(t)
			rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
				ID: testThreadID, Model: "deepseek-lite", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask",
			})
			a, _ := settledAgent(t, rt)
			a.applyModelCatalog([]providerModel{
				{ID: "deepseek-flash", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low", "high"}},
				{ID: "deepseek-lite", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"high"}},
			})
			a.settings.effort = agent.EffortAuto

			result := a.UpdateSettings(requested)
			assert.Equal(t, map[string]any{"model": "deepseek-lite"}, rt.lastBody(t, http.MethodPatch, threadRoute))
			assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
			assert.Equal(t, agent.EffortAuto, nextTurnEffort(t, rt, a))
		})
	}
}

// A model switch whose request carries no effort stops stating a held effort that
// the new model does not offer, so the configuration decides again. A model whose
// effort capability is `unsupported` offers none, Auto included. The worker
// clears the stored effort for the same switch (clearEffortUnsupportedByModel).
func TestUpdateSettingsDropsAHeldEffortThatTheNewModelLacks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, held, model string
	}{
		{name: "a level that the new model does not list", held: "high", model: "deepseek-lite"},
		{name: "a level on a model without effort", held: "high", model: "deepseek-pro"},
		{name: "Auto on a model without effort", held: agent.EffortAuto, model: "deepseek-pro"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt := newFakeRuntime(t)
			rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
				ID: testThreadID, Model: tc.model, ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask",
			})
			a, _ := settledAgent(t, rt)
			a.applyModelCatalog([]providerModel{
				{ID: "deepseek-flash", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low", "high"}},
				{ID: "deepseek-lite", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low"}},
				{ID: "deepseek-pro", ReasoningEffort: capabilityUnsupported},
			})
			a.settings.effort = tc.held

			result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: tc.model})
			assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			assert.Empty(t, a.settings.effort)
			assert.Nil(t, nextTurnEffort(t, rt, a), "the turn states no effort")
		})
	}
}

// A model switch keeps a held level that the new model offers, although the
// request carries no effort: a plan passes only its own axes.
func TestUpdateSettingsKeepsAHeldEffortThatTheNewModelOffers(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
		ID: testThreadID, Model: "deepseek-lite", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask",
	})
	a, _ := settledAgent(t, rt)
	a.applyModelCatalog([]providerModel{
		{ID: "deepseek-flash", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low", "high"}},
		{ID: "deepseek-lite", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"high"}},
	})
	a.settings.effort = "high"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-lite"})
	assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, "high", nextTurnEffort(t, rt, a))
}

// A model switch that the runtime refuses leaves the thread on its model, which
// still offers the held level.
func TestUpdateSettingsKeepsAHeldEffortWhenTheModelSwitchFails(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondStatus(http.MethodPatch, threadRoute, http.StatusBadRequest, "unknown model")
	a, _ := settledAgent(t, rt)
	a.settings.effort = "high"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-pro"})
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, "high", a.settings.effort)
}

func TestOperateModeIsOffered(t *testing.T) {
	t.Parallel()
	a, _ := settledAgent(t, nil)
	for _, groups := range [][]*leapmuxv1.AvailableOptionGroup{Registration().OptionGroups, a.OptionGroups()} {
		group := optionids.GroupByID(groups, contracts.CodewhaleOptionMode)
		require.NotNil(t, group)
		var ids []string
		for _, choice := range group.Options {
			ids = append(ids, choice.Id)
		}
		assert.Equal(t, []string{"agent", "plan", "operate"}, ids)
		assert.Equal(t, "agent", group.DefaultValue)
	}
}

func TestOperateModeIsAppliedAndRestored(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, _ := settledAgent(t, rt)
	for index, mode := range []string{"operate", "plan", "agent"} {
		rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{ID: testThreadID, Model: "deepseek-flash", Mode: mode, PermissionPosture: "ask"})
		result := a.UpdateSettings(optionmap.Map{contracts.CodewhaleOptionMode: mode})
		require.Len(t, rt.requestsTo(http.MethodPatch, threadRoute), index+1)
		assert.Equal(t, map[string]any{"mode": mode}, rt.lastBody(t, http.MethodPatch, threadRoute))
		assert.Equal(t, mode, result.ConfirmedOptions()[contracts.CodewhaleOptionMode])
		assert.Equal(t, mode, agent.CurrentOptions(a.OptionGroups())[contracts.CodewhaleOptionMode])
	}
}

func TestOperateModeNativeRefusalKeepsTheCurrentMode(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondStatus(http.MethodPatch, threadRoute, http.StatusBadRequest, "mode refused")
	a, _ := settledAgent(t, rt)
	result := a.UpdateSettings(optionmap.Map{contracts.CodewhaleOptionMode: "operate"})
	require.Len(t, rt.requestsTo(http.MethodPatch, threadRoute), 1)
	assert.Equal(t, "agent", result.SurfacedOptions[contracts.CodewhaleOptionMode])
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[contracts.CodewhaleOptionMode].State)
}

func TestOutputStyleSettingsRequireRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		current, wanted string
	}{
		{"auto", "concise"}, {"concise", "normal"}, {"normal", "auto"},
	} {
		t.Run(tc.current+" to "+tc.wanted, func(t *testing.T) {
			t.Parallel()
			rt := newFakeRuntime(t)
			a, sink := newTestAgentWith(t, rt, testAgentOptions{launchOptions: optionmap.Map{"outputStyle": tc.current}})
			a.applyThreadRecordLocked(threadRecord{ID: testThreadID, Model: "deepseek-flash", Mode: "agent", PermissionPosture: "ask"})
			before := a.SettingsSnapshot().SurfacedOptions
			beforeState := a.settings
			refreshes := sink.SettingsRefreshCount()
			result := a.UpdateSettings(optionmap.Map{"outputStyle": tc.wanted, agent.OptionIDModel: "deepseek-pro", agent.OptionIDEffort: "high", agent.OptionIDPermissionMode: "full_access"})
			assert.False(t, result.AppliedLive)
			assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements["outputStyle"].State)
			assert.Empty(t, rt.requestsTo(http.MethodPatch, threadRoute))
			assert.Equal(t, before, a.SettingsSnapshot().SurfacedOptions)
			assert.Equal(t, beforeState, a.settings)
			assert.Equal(t, tc.current, a.SettingsSnapshot().SurfacedOptions["outputStyle"])
			assert.Equal(t, refreshes, sink.SettingsRefreshCount())
		})
	}
}

func TestOutputStyleSettingsPreserveUnchangedAndInvalidChoices(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"concise", "", "unknown", "CONCISE", "concise\nCODEWHALE_OTHER=1"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			rt := newFakeRuntime(t)
			a, _ := newTestAgentWith(t, rt, testAgentOptions{launchOptions: optionmap.Map{"outputStyle": "concise"}})
			before := a.SettingsSnapshot().SurfacedOptions
			beforeState := a.settings
			requested := optionmap.Map{"outputStyle": value}
			if value != "" && value != "concise" {
				requested[agent.OptionIDModel] = "deepseek-pro"
				requested[agent.OptionIDEffort] = "high"
			}
			result := a.UpdateSettings(requested)
			assert.True(t, result.AppliedLive)
			assert.Empty(t, rt.requestsTo(http.MethodPatch, threadRoute))
			assert.Equal(t, before, a.SettingsSnapshot().SurfacedOptions)
			assert.Equal(t, beforeState, a.settings)
			assert.Equal(t, "concise", result.SurfacedOptions["outputStyle"])
			if value == "concise" {
				assert.Equal(t, map[string]string{"outputStyle": "concise"}, map[string]string(result.ConfirmedOptions()))
			} else if value != "" {
				assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements["outputStyle"].State)
				assert.Empty(t, result.ConfirmedOptions())
			}
		})
	}
}

func TestUpdateSettingsPatchesTheThreadOnce(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
		ID: testThreadID, Model: "deepseek-pro", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "plan", PermissionPosture: "full_access",
	})
	a, _ := settledAgent(t, rt)

	result := a.UpdateSettings(optionmap.Map{
		agent.OptionIDModel:           "deepseek-pro",
		contracts.CodewhaleOptionMode: "plan",
		agent.OptionIDPermissionMode:  "full_access",
		agent.OptionIDEffort:          "high",
	})

	require.Len(t, rt.requestsTo(http.MethodPatch, threadRoute), 1, "the three thread axes ride one update")
	assert.Equal(t, map[string]any{"model": "deepseek-pro", "mode": "plan", "permission_posture": "full_access"}, rt.lastBody(t, http.MethodPatch, threadRoute))
	assert.True(t, result.AppliedLive)
	for key, value := range map[string]string{agent.OptionIDModel: "deepseek-pro", contracts.CodewhaleOptionMode: "plan", agent.OptionIDPermissionMode: "full_access", agent.OptionIDEffort: "high"} {
		settlement := result.Settlements[key]
		assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, value, *settlement.Value, key)
	}
	assert.Equal(t, "high", a.settings.effort, "the effort is LeapMux's own and rides the next turn")
}

func TestUpdateSettingsLeavesWhatTheRuntimeRefused(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondStatus(http.MethodPatch, threadRoute, http.StatusBadRequest, "unknown model")
	a, _ := settledAgent(t, rt)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "a-model-nobody-has"})
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDModel].State)
	assert.Equal(t, "deepseek-flash", result.SurfacedOptions[agent.OptionIDModel])
}

func TestUpdateSettingsIgnoresAValueNoAxisOffers(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, _ := settledAgent(t, rt)
	result := a.UpdateSettings(optionmap.Map{
		contracts.CodewhaleOptionMode: "unknown-mode",
		agent.OptionIDPermissionMode:  "yolo",
		"an_unknown_axis":             "x",
		agent.OptionIDModel:           "",
	})
	assert.Empty(t, rt.requestsTo(http.MethodPatch, threadRoute), "nothing reached the runtime")
	assert.Empty(t, result.Settlements)
}

func TestAThreadUpdateFromAnywhereReachesTheSettings(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, sink := settledAgent(t, rt)
	before := sink.SettingsRefreshCount()

	// A remembered approval raised the posture.
	a.HandleOutput(runtimeEvent(1, "thread.updated", "", "", map[string]any{"thread": map[string]any{"id": testThreadID, "permission_posture": "full_access"}, "changes": map[string]any{"permission_posture": "full_access"}}))
	assert.Equal(t, "full_access", agent.CurrentOptions(a.OptionGroups())[agent.OptionIDPermissionMode])
	assert.Equal(t, before+1, sink.SettingsRefreshCount())

	// The same record again changes nothing, so it persists nothing.
	a.HandleOutput(runtimeEvent(2, "thread.updated", "", "", map[string]any{"thread": map[string]any{"id": testThreadID, "permission_posture": "full_access"}}))
	assert.Equal(t, before+1, sink.SettingsRefreshCount())

	// A record with no thread is ignored.
	a.HandleOutput(runtimeEvent(3, "thread.updated", "", "", map[string]any{}))
	assert.Equal(t, before+1, sink.SettingsRefreshCount())
}

func TestAProviderChangeReadsTheNewCatalog(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodGet, routeProviders+"/openai"+providerRouteModels, http.StatusOK, map[string]any{"models": []map[string]any{{"id": "gpt-x"}}})
	a, _ := settledAgent(t, rt)
	a.settings.defaultModel = "deepseek-flash"

	a.HandleOutput(runtimeEvent(1, "thread.updated", "", "", map[string]any{"thread": map[string]any{"id": testThreadID, "model": "gpt-x", "model_provider": "openai", "model_provider_id": "openai"}}))
	require.Eventually(t, func() bool {
		a.Mu.Lock()
		defer a.Mu.Unlock()
		return len(a.models) == 1 && a.models[0].Id == "gpt-x"
	}, 30*time.Second, 5*time.Millisecond)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Empty(t, a.settings.defaultModel, "the default belonged to the old provider")
	assert.False(t, a.models[0].IsDefault)
}

func TestPostureIsKnown(t *testing.T) {
	t.Parallel()
	for _, posture := range []string{contracts.CodewhalePostureAsk, contracts.CodewhalePostureAutoReview, contracts.CodewhalePostureFullAccess} {
		assert.True(t, postureIsKnown(posture), posture)
	}
	assert.False(t, postureIsKnown(""))
	assert.False(t, postureIsKnown("auto_approve"))
}

func TestOptionsEqual(t *testing.T) {
	t.Parallel()
	assert.True(t, optionsEqual(optionmap.Map{"a": "1"}, optionmap.Map{"a": "1"}))
	assert.False(t, optionsEqual(optionmap.Map{"a": "1"}, optionmap.Map{"a": "2"}))
	assert.False(t, optionsEqual(optionmap.Map{"a": "1"}, optionmap.Map{"a": "1", "b": "2"}))
	assert.True(t, optionsEqual(nil, optionmap.Map{}))
}

// The reply states what the runtime settled on. A value that differs from the
// request stays unresolved, and the surfaced options state the runtime's.
func TestUpdateSettingsLeavesAValueTheRuntimeSettledDifferently(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
		ID: testThreadID, Model: "deepseek-flash", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask",
	})
	a, sink := settledAgent(t, rt)

	result := a.UpdateSettings(optionmap.Map{contracts.CodewhaleOptionMode: "plan"})
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[contracts.CodewhaleOptionMode].State)
	assert.Equal(t, "agent", result.SurfacedOptions[contracts.CodewhaleOptionMode])
	refresh := sink.LastSettingsRefresh()
	assert.Equal(t, "agent", refresh.Options[contracts.CodewhaleOptionMode], "the refresh states the runtime's value")
	assert.Equal(t, "deepseek-flash", refresh.Model)
	assert.Equal(t, contracts.CodewhalePostureAsk, refresh.PermissionMode)
}

// A model on another provider moves the thread to that provider, so the update
// reads the new provider's catalog before it answers.
func TestUpdateSettingsReadsTheCatalogOfANewProvider(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
		ID: testThreadID, Model: "gpt-x", ModelProvider: "openai", ModelProviderID: "openai", Mode: "agent", PermissionPosture: "ask",
	})
	catalog := routeProviders + "/openai" + providerRouteModels
	rt.respondJSON(http.MethodGet, catalog, http.StatusOK, map[string]any{"models": []map[string]any{{"id": "gpt-x"}, {"id": "gpt-y"}}})
	a, _ := settledAgent(t, rt)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gpt-x"})
	require.Len(t, rt.requestsTo(http.MethodGet, catalog), 1, "the update reads the catalog before it answers")
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	require.Len(t, a.models, 2)
	assert.Equal(t, "gpt-x", a.models[0].Id)
	assert.Equal(t, "openai", a.settings.provider)
}

// The effort is LeapMux's own, so a change of the effort alone reaches no route.
func TestUpdateSettingsOfTheEffortAloneSendsNoUpdate(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	a, sink := settledAgent(t, rt)
	before := sink.SettingsRefreshCount()

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
	assert.Empty(t, rt.requestsTo(http.MethodPatch, threadRoute))
	settlement := result.Settlements[agent.OptionIDEffort]
	assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	assert.Equal(t, "low", *settlement.Value)
	assert.Equal(t, "low", result.SurfacedOptions[agent.OptionIDEffort])
	assert.Equal(t, before+1, sink.SettingsRefreshCount())
}

// A model switch keeps the effort. The worker sends the model and the kept tier together, because the
// new model offers the tier. The effort is LeapMux's own, so the update patches the model alone, and
// the tier rides the next turn on the new model.
func TestUpdateSettingsKeepsTheEffortAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime(t)
	rt.respondJSON(http.MethodPatch, threadRoute, http.StatusOK, threadRecord{
		ID: testThreadID, Model: "deepseek-lite", ModelProvider: "deepseek", ModelProviderID: "deepseek", Mode: "agent", PermissionPosture: "ask",
	})
	a, _ := settledAgent(t, rt)
	a.applyModelCatalog([]providerModel{
		{ID: "deepseek-flash", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"low", "high"}},
		{ID: "deepseek-lite", ReasoningEffort: capabilitySupported, ReasoningEffortLevels: []string{"high"}},
	})
	a.settings.effort = "high"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "deepseek-lite", agent.OptionIDEffort: "high"})

	require.Len(t, rt.requestsTo(http.MethodPatch, threadRoute), 1)
	assert.Equal(t, map[string]any{"model": "deepseek-lite"}, rt.lastBody(t, http.MethodPatch, threadRoute),
		"the effort is not a thread field")
	for key, want := range map[string]string{agent.OptionIDModel: "deepseek-lite", agent.OptionIDEffort: "high"} {
		settlement := result.Settlements[key]
		assert.Equal(t, agent.OptionSettlementConfirmed, settlement.State, key)
		require.NotNil(t, settlement.Value, key)
		assert.Equal(t, want, *settlement.Value, key)
		assert.Equal(t, want, result.SurfacedOptions[key], key)
	}
	assert.Equal(t, "high", a.settings.effort, "the next turn sends the kept tier")
}
