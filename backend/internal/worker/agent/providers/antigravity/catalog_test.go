package antigravity

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustBuildCatalogJSON(t *testing.T, raw string) antigravityCatalog {
	t.Helper()
	var reply antigravityCatalogReply
	require.NoError(t, json.Unmarshal([]byte(raw), &reply))
	return buildAntigravityCatalog(reply)
}

func testCatalogSendRPC(t *testing.T, catalogBody string) (antigravityRPC, <-chan map[string]any) {
	t.Helper()
	sent := make(chan map[string]any, 1)
	rpc := testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetCascadeModelConfigData":
			_, _ = w.Write([]byte(catalogBody))
		case languageServerService + "SendUserCascadeMessage":
			var request map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			sent <- request
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{"response":{}}`))
		}
	})
	return rpc, sent
}

func sentPlanModel(t *testing.T, sent <-chan map[string]any) any {
	t.Helper()
	return receiveTestValue(t, sent)["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)["planModel"]
}

func TestAntigravityCatalogEffortSplit(t *testing.T) {
	for _, tc := range []struct{ id, family, effort string }{
		{id: "gemini-3.8-flash-high", family: "gemini-3.8-flash", effort: "high"},
		{id: "claude-opus-4-6-thinking", family: "claude-opus-4-6-thinking"},
		{id: "claude-sonnet-4-6", family: "claude-sonnet-4-6"},
		{id: "gpt-oss-120b-medium", family: "gpt-oss-120b", effort: "medium"},
		{id: "gemini-max", family: "gemini", effort: "max"},
	} {
		family, effort := splitModelEffort(tc.id)
		assert.Equal(t, tc.family, family, tc.id)
		assert.Equal(t, tc.effort, effort, tc.id)
	}
}

func TestAntigravityCatalogDropsDisabledAndResolvesDefault(t *testing.T) {
	catalog := buildAntigravityCatalog(antigravityCatalogReply{ClientModelConfigs: []antigravityModelConfig{
		{ModelID: "first-low", Label: "First", ModelOrAlias: antigravityModelAlias{Model: "FIRST"}},
		{ModelID: "disabled-high", Disabled: true, ModelOrAlias: antigravityModelAlias{Model: "DISABLED"}},
	}})
	assert.Equal(t, "first", catalog.defaultModel)
	assert.NotContains(t, catalog.families, "disabled")
	variant, effort, err := catalog.resolveModel(agent.DefaultModelSentinel, "")
	require.NoError(t, err)
	assert.Equal(t, "FIRST", variant.token)
	assert.Empty(t, effort, "an effort that nobody chose runs a level and stays unchosen")
	_, _, err = catalog.resolveModel("unknown", "")
	assert.ErrorContains(t, err, "unknown is not in the Antigravity catalog")
}

func TestAntigravityStrictConfigIsModeIndependent(t *testing.T) {
	first := cascadeConfigForToken("MODEL", []string{"/workspace"}, nil)
	second := cascadeConfigForToken("MODEL", []string{"/workspace"}, nil)
	assert.Equal(t, first, second)
	planner := first["plannerConfig"].(map[string]any)
	assert.Equal(t, "MODEL", planner["planModel"])
	tools := planner["toolConfig"].(map[string]any)
	permissions := tools["permissionConfig"].(map[string]any)
	assert.Equal(t, map[string]any{"allow": []string{"read_file(/workspace)"}}, permissions["effectiveGrants"])
	assert.Equal(t, false, tools["autoAllowAllInteractions"])
}

func TestAntigravityCatalogPreservesServerOrder(t *testing.T) {
	var reply antigravityCatalogReply
	require.NoError(t, json.Unmarshal([]byte(`{"clientModelConfigs":[{"modelId":"z-low","label":"Z","modelOrAlias":{"model":"ZL"}},{"modelId":"a","modelOrAlias":{"model":"A"}},{"modelId":"z-high","modelOrAlias":{"model":"ZH"}},{"modelId":"m","modelOrAlias":{"model":"M"}}]}`), &reply))
	for range 64 {
		catalog := buildAntigravityCatalog(reply)
		var ids []string
		for _, model := range catalog.models {
			ids = append(ids, model.Id)
		}
		assert.Equal(t, []string{"z", "a", "m"}, ids)
		require.NotEmpty(t, catalog.models)
		assert.True(t, catalog.models[0].IsDefault)
	}
}

func TestAntigravityCatalogSeparatesModelLabelsAndEffortTokens(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-neon-xhigh","label":"Gemini 4 Neon (XHigh)","modelOrAlias":{"model":"NEON_XHIGH"}},
		{"modelId":"claude-opus-5-5-low","label":"Claude Opus 5.5 (Low)","modelOrAlias":{"model":"OPUS_LOW"}},
		{"modelId":"other","label":"Other (High)","modelOrAlias":{"model":"OTHER"}}
	]}`)
	require.Len(t, catalog.models, 3)
	assert.Equal(t, "Gemini 4 Neon", catalog.models[0].DisplayName)
	assert.Equal(t, "Claude Opus 5.5", catalog.models[1].DisplayName)
	assert.Equal(t, "Other (High)", catalog.models[2].DisplayName)
	for _, effort := range []string{"high", "xhigh"} {
		variant, selected, err := catalog.resolveModel("gemini-4-neon", effort)
		require.NoError(t, err)
		assert.Equal(t, effort, selected)
		assert.Equal(t, map[string]string{"high": "NEON_HIGH", "xhigh": "NEON_XHIGH"}[effort], variant.token)
	}
}

func TestAntigravityAccountRefreshCannotDelayInactiveTurn(t *testing.T) {
	for _, method := range []string{"GetCascadeModelConfigData", "RetrieveUserQuotaSummary"} {
		t.Run(method, func(t *testing.T) {
			a, sink := testAgent(t)
			entered := make(chan struct{})
			release, unblock := newTestGate(t)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == languageServerService+method {
					close(entered)
					<-release
				}
				_, _ = w.Write([]byte(`{"response":{}}`))
			})
			defer func() { unblock(); a.accountRefreshWork.CloseAndWait() }()
			a.beginTurn(a.root)
			done := make(chan error, 1)
			go func() { done <- a.endTurn(a.root, agent.MessageCompletionComplete) }()
			receiveTestValue(t, entered)
			states := sink.TurnStates()
			require.NotEmpty(t, states)
			assert.Equal(t, agent.TurnState{}, states[len(states)-1])
			require.NoError(t, receiveTestValue(t, done))
		})
	}
}

// A refresh that removes the agent's model moves it to the default model. Nobody
// chose that model or a level for it, so the selection empties, and the level
// that runs is observed and never stored.
func TestAntigravityCatalogRefreshSettlesUnavailableSelection(t *testing.T) {
	a, sink := testAgent(t)
	a.model, a.effort = "gemini-test", "high"
	rpc, sent := testCatalogSendRPC(t, `{"clientModelConfigs":[{"modelId":"gemini-new-low","modelOrAlias":{"model":"NEW_LOW"}}]}`)
	a.rpc = rpc
	a.refreshAccountCatalog()
	require.NoError(t, agenttest.SendInput(a, "continue the session", nil))
	assert.Equal(t, "NEW_LOW", sentPlanModel(t, sent))
	assert.Equal(t, "gemini-new", a.model)
	assert.Empty(t, a.effort, "nobody chose the replacement, so it runs like a new agent")
	requireEffortReport(t, a, "", "low")
	require.Positive(t, sink.SettingsRefreshCount())
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the refresh clears the held level and stores none")
}

// A settings delta merges into the stored options: an absent key keeps the
// stored value, and an empty one deletes it. A selection that was empty before
// and after the change stays out of the delta, so a choice that the Worker
// stored meanwhile survives.
func TestAntigravitySettingsDeltasLeaveAnEmptySelectionOut(t *testing.T) {
	t.Run("a catalog refresh", func(t *testing.T) {
		a, recorder := testAgentRecordingRefreshes(t)
		a.model = "gemini-test"
		rpc, _ := testCatalogSendRPC(t, `{"clientModelConfigs":[
			{"modelId":"gemini-test-high","modelOrAlias":{"model":"MODEL_TEST"}},
			{"modelId":"gemini-test-low","modelOrAlias":{"model":"MODEL_TEST_LOW"}}
		]}`)
		a.rpc = rpc
		a.refreshAccountCatalog()
		delta := recorder.last(t)
		assert.Equal(t, "gemini-test", delta[agent.OptionIDModel])
		assert.NotContains(t, delta, agent.OptionIDEffort)
	})
	t.Run("a settings update", func(t *testing.T) {
		a, recorder := testAgentRecordingRefreshes(t)
		a.model = "gemini-test"
		a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: contracts.AntigravityModeAcceptEdits})
		delta := recorder.last(t)
		assert.Equal(t, contracts.AntigravityModeAcceptEdits, delta[agent.OptionIDPermissionMode])
		assert.NotContains(t, delta, agent.OptionIDEffort)
	})
}

// A change that drops a held selection sends it as "", which deletes the stored
// effort, and a held selection is sent as it is.
func TestAntigravitySettingsDeltasCarryAHeldOrDroppedSelection(t *testing.T) {
	requireEffortDelta := func(t *testing.T, delta optionmap.Map, want string) {
		t.Helper()
		value, present := delta[agent.OptionIDEffort]
		require.True(t, present, "the delta carries the effort")
		assert.Equal(t, want, value)
	}
	t.Run("a refresh that removes the model", func(t *testing.T) {
		a, recorder := testAgentRecordingRefreshes(t)
		a.model, a.effort = "gemini-test", "high"
		rpc, _ := testCatalogSendRPC(t, `{"clientModelConfigs":[{"modelId":"gemini-new-low","modelOrAlias":{"model":"NEW_LOW"}}]}`)
		a.rpc = rpc
		a.refreshAccountCatalog()
		requireEffortDelta(t, recorder.last(t), "")
	})
	t.Run("a model switch that drops the level", func(t *testing.T) {
		a, recorder := testAgentRecordingRefreshes(t)
		a.catalog = mustBuildCatalogJSON(t, `{"clientModelConfigs":`+neonCarbonConfigs+`}`)
		a.model, a.effort = "gemini-4-neon", "xhigh"
		a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-4-carbon"})
		requireEffortDelta(t, recorder.last(t), "")
	})
	t.Run("a chosen level", func(t *testing.T) {
		a, recorder := testAgentRecordingRefreshes(t)
		a.catalog = mustBuildCatalogJSON(t, `{"clientModelConfigs":`+neonCarbonConfigs+`}`)
		a.model = "gemini-4-neon"
		a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
		requireEffortDelta(t, recorder.last(t), "low")
	})
}

// requireEffortReport requires the effort group of a to report current as its
// current value and observed as its observed value.
func requireEffortReport(t *testing.T, a *Agent, current, observed string) {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	assert.Equal(t, current, group.GetCurrentValue(), "the current effort")
	assert.Equal(t, observed, group.GetObservedValue(), "the observed effort")
}

// neonCarbonConfigs lists Neon, whose first-listed level is High, and Carbon,
// whose first-listed level is Medium, as the live catalog does.
const neonCarbonConfigs = `[
	{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
	{"modelId":"gemini-4-neon-xhigh","label":"Gemini 4 Neon (XHigh)","modelOrAlias":{"model":"NEON_XHIGH"}},
	{"modelId":"gemini-4-neon-medium","label":"Gemini 4 Neon (Medium)","modelOrAlias":{"model":"NEON_MEDIUM"}},
	{"modelId":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)","modelOrAlias":{"model":"NEON_LOW"}},
	{"modelId":"gemini-4-carbon-medium","label":"Gemini 4 Carbon (Medium)","modelOrAlias":{"model":"CARBON_MEDIUM"}},
	{"modelId":"gemini-4-carbon-high","label":"Gemini 4 Carbon (High)","modelOrAlias":{"model":"CARBON_HIGH"}},
	{"modelId":"gemini-4-carbon-low","label":"Gemini 4 Carbon (Low)","modelOrAlias":{"model":"CARBON_LOW"}}
]`

// Auto runs the model's own default and ignores the level that the Antigravity
// settings select. The reply states no server default, so agy's rule gives
// Medium to both families. Neither model declares a default, so neither marks
// one: agy's rule is LeapMux's reading of a client rule, not a declaration.
func TestAntigravityCatalogAutoRunsTheModelDefault(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":`+neonCarbonConfigs+`,"defaultOverrideModelConfig":{"modelOrAlias":{"model":"NEON_LOW"}}}`)

	neon := agent.FindAvailableModel(catalog.models, "gemini-4-neon")
	require.NotNil(t, neon)
	assert.Empty(t, neon.DefaultEffort)
	assert.Equal(t, []string{agent.EffortAuto, "xhigh", "high", "medium", "low"}, agenttest.OptionIDs(neon.SupportedEfforts))

	carbon := agent.FindAvailableModel(catalog.models, "gemini-4-carbon")
	require.NotNil(t, carbon)
	assert.Empty(t, carbon.DefaultEffort)
	assert.Equal(t, []string{agent.EffortAuto, "high", "medium", "low"}, agenttest.OptionIDs(carbon.SupportedEfforts))

	for model, wantToken := range map[string]string{"gemini-4-neon": "NEON_MEDIUM", "gemini-4-carbon": "CARBON_MEDIUM"} {
		variant, settled, err := catalog.resolveModel(model, agent.EffortAuto)
		require.NoError(t, err)
		assert.Equal(t, wantToken, variant.token, model)
		assert.Equal(t, agent.EffortAuto, settled, model)
	}
	variant, selection, err := catalog.resolveModel("gemini-4-neon", "")
	require.NoError(t, err)
	assert.Equal(t, "NEON_LOW", variant.token, "an effort that nobody chose runs the configured level")
	assert.Empty(t, selection)

	a, _ := testAgent(t)
	a.catalog = catalog
	rpc, sent := testCatalogSendRPC(t, `{}`)
	a.rpc = rpc
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-4-neon", agent.OptionIDEffort: agent.EffortAuto})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	requireEffortReport(t, a, agent.EffortAuto, "")
	effortGroup := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, effortGroup)
	assert.Empty(t, effortGroup.GetDefaultValue())
	require.NotEmpty(t, effortGroup.GetOptions())
	assert.Equal(t, agent.EffortAuto, effortGroup.GetOptions()[0].GetId())
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "NEON_MEDIUM", sentPlanModel(t, sent))
}

// agentOnNeonCarbon is an agent on the Neon and Carbon catalog, with the model
// and the effort that it holds, and the channel of the requests that it sends.
func agentOnNeonCarbon(t *testing.T, override, model, effort string) (*Agent, *agenttest.Sink, <-chan map[string]any) {
	t.Helper()
	a, sink := testAgent(t)
	reply := `{"clientModelConfigs":` + neonCarbonConfigs
	if override != "" {
		reply += `,"defaultOverrideModelConfig":{"modelOrAlias":{"model":"` + override + `"}}`
	}
	a.catalog = mustBuildCatalogJSON(t, reply+`}`)
	a.model, a.effort = model, effort
	rpc, sent := testCatalogSendRPC(t, `{}`)
	a.rpc = rpc
	return a, sink, sent
}

// A model switch whose request carries no effort drops a held level that the new
// model lacks, so the selection empties and the new model runs the level that
// nobody chose: the configured one, else its default. That level is observed and
// never stored. A request that states the level keeps the nearest rank, because
// someone chose a level.
func TestAntigravityUpdateSettingsDropsALevelThatTheNewModelLacks(t *testing.T) {
	for _, tc := range []struct {
		name          string
		override      string
		requested     optionmap.Map
		wantSelection string
		wantObserved  string
		wantToken     string
	}{
		{name: "the model default", requested: optionmap.Map{agent.OptionIDModel: "gemini-4-carbon"}, wantObserved: "medium", wantToken: "CARBON_MEDIUM"},
		{name: "the configured level", override: "CARBON_LOW", requested: optionmap.Map{agent.OptionIDModel: "gemini-4-carbon"}, wantObserved: "low", wantToken: "CARBON_LOW"},
		{name: "a stated level", requested: optionmap.Map{agent.OptionIDModel: "gemini-4-carbon", agent.OptionIDEffort: "xhigh"}, wantSelection: "high", wantToken: "CARBON_HIGH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink, sent := agentOnNeonCarbon(t, tc.override, "gemini-4-neon", "xhigh")
			result := a.UpdateSettings(tc.requested)
			assert.Equal(t, "gemini-4-carbon", result.SurfacedOptions[agent.OptionIDModel])
			assert.Equal(t, tc.wantSelection, result.SurfacedOptions[agent.OptionIDEffort])
			assert.Equal(t, tc.wantSelection, sink.LastSettingsRefresh().Effort)
			requireEffortReport(t, a, tc.wantSelection, tc.wantObserved)
			require.NoError(t, agenttest.SendInput(a, "hello", nil))
			assert.Equal(t, tc.wantToken, sentPlanModel(t, sent))
		})
	}
}

// A model switch with an empty selection keeps it empty: the observed level
// follows the new model, and nothing stores it.
func TestAntigravityUpdateSettingsKeepsAnEmptySelectionAcrossAModelSwitch(t *testing.T) {
	a, sink, sent := agentOnNeonCarbon(t, "NEON_HIGH", "gemini-4-neon", "")
	requireEffortReport(t, a, "", "high")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-4-carbon"})
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
	assert.Empty(t, a.effort)
	requireEffortReport(t, a, "", "medium")
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "CARBON_MEDIUM", sentPlanModel(t, sent))
}

// A model switch keeps a held level that the new model offers, although the
// request carries no effort: a plan passes only its own axes.
func TestAntigravityUpdateSettingsKeepsALevelThatTheNewModelOffers(t *testing.T) {
	a, _, sent := agentOnNeonCarbon(t, "", "gemini-4-neon", "high")
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-4-carbon"})
	assert.Equal(t, "high", result.SurfacedOptions[agent.OptionIDEffort])
	requireEffortReport(t, a, "high", "")
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "CARBON_HIGH", sentPlanModel(t, sent))
}

// Auto stays Auto across a model switch, and runs the new model's default.
func TestAntigravityUpdateSettingsKeepsAutoAcrossAModelSwitch(t *testing.T) {
	for name, requested := range map[string]optionmap.Map{
		"restated":  {agent.OptionIDModel: "gemini-4-carbon", agent.OptionIDEffort: agent.EffortAuto},
		"no effort": {agent.OptionIDModel: "gemini-4-carbon"},
	} {
		t.Run(name, func(t *testing.T) {
			a, sink, sent := agentOnNeonCarbon(t, "CARBON_HIGH", "gemini-4-neon", agent.EffortAuto)
			result := a.UpdateSettings(requested)
			assert.Equal(t, agent.EffortAuto, result.SurfacedOptions[agent.OptionIDEffort])
			assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
			requireEffortReport(t, a, agent.EffortAuto, "")
			require.NoError(t, agenttest.SendInput(a, "hello", nil))
			assert.Equal(t, "CARBON_MEDIUM", sentPlanModel(t, sent), "Auto ignores the configured level")
		})
	}
}

// A level after Auto replaces it.
func TestAntigravityUpdateSettingsStatesALevelAfterAuto(t *testing.T) {
	a, _, sent := agentOnNeonCarbon(t, "", "gemini-4-neon", agent.EffortAuto)
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})
	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
	requireEffortReport(t, a, "low", "")
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "NEON_LOW", sentPlanModel(t, sent))
}

// A model without levels has no Auto, so a request for Auto settles on no effort
// and never reports Auto.
func TestAntigravityUpdateSettingsReportsNoAutoForAModelWithoutLevels(t *testing.T) {
	a, _ := testAgent(t)
	a.catalog = mustBuildCatalogJSON(t, `{"clientModelConfigs":[{"modelId":"gemini-pro-orchestrator-neon","label":"Orchestrator (Neon)","modelOrAlias":{"model":"ORCH_NEON"}}]}`)
	a.model = "gemini-pro-orchestrator-neon"
	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})
	assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Empty(t, a.effort)
}

// A new agent states no effort, so its start runs the level that nobody chose,
// here the model's default: Neon offers no Medium, so its lowest level. The menu
// observes that level, and the selection, the snapshot and every persisted map
// stay empty, never Auto.
func TestAntigravityLoadCatalogResolvesInitialDefaultModel(t *testing.T) {
	a, _ := testAgent(t)
	a.model = agent.DefaultModelSentinel
	a.effort = ""
	rpc, sent := testCatalogSendRPC(t, `{"clientModelConfigs":[
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)","modelOrAlias":{"model":"NEON_LOW"}},
		{"modelId":"gemini-3.8-flash-high","label":"Gemini 3.8 Flash (High)","modelOrAlias":{"model":"FLASH_HIGH"}}
	]}`)
	a.rpc = rpc

	require.NoError(t, a.loadCatalog())
	assert.Equal(t, "gemini-4-neon", a.model)
	assert.Empty(t, a.effort)
	assert.Nil(t, agent.FindAvailableModel(a.catalog.models, agent.DefaultModelSentinel))
	neon := agent.FindAvailableModel(a.catalog.models, "gemini-4-neon")
	require.NotNil(t, neon)
	assert.True(t, neon.IsDefault)

	snapshot := a.SettingsSnapshot()
	assert.Equal(t, "gemini-4-neon", snapshot.SurfacedOptions[agent.OptionIDModel])
	assert.NotContains(t, snapshot.SurfacedOptions, agent.OptionIDEffort)
	assert.NotContains(t, snapshot.ConfirmedOptions(), agent.OptionIDEffort)

	groups := a.OptionGroups()
	modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)
	assert.Equal(t, "gemini-4-neon", modelGroup.GetCurrentValue())
	assert.Equal(t, "gemini-4-neon", modelGroup.GetDefaultValue())
	requireEffortReport(t, a, "", "low")
	effortGroup := optionids.GroupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, effortGroup)
	assert.Empty(t, effortGroup.GetDefaultValue(), "Neon declares no default level")

	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "NEON_LOW", sentPlanModel(t, sent))
}

// A start or a resume with no stored effort runs the level that the Antigravity
// settings select, observes it, and keeps the selection empty. A start with Auto
// stored keeps Auto and runs the model's default instead. A stored level stays.
func TestAntigravityLoadCatalogSettlesTheStoredEffort(t *testing.T) {
	const reply = `{"clientModelConfigs":[
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-neon-medium","label":"Gemini 4 Neon (Medium)","modelOrAlias":{"model":"NEON_MEDIUM"}},
		{"modelId":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)","modelOrAlias":{"model":"NEON_LOW"}}
	],"defaultOverrideModelConfig":{"modelOrAlias":{"model":"NEON_HIGH"}}}`
	for _, tc := range []struct {
		stored, wantObserved, wantToken string
	}{
		{stored: "", wantObserved: "high", wantToken: "NEON_HIGH"},
		{stored: agent.EffortAuto, wantToken: "NEON_MEDIUM"},
		{stored: "low", wantToken: "NEON_LOW"},
	} {
		t.Run("stored "+tc.stored, func(t *testing.T) {
			a, _ := testAgent(t)
			a.model, a.effort = "gemini-4-neon", tc.stored
			rpc, sent := testCatalogSendRPC(t, reply)
			a.rpc = rpc

			require.NoError(t, a.loadCatalog())
			assert.Equal(t, tc.stored, a.effort)
			assert.Equal(t, tc.stored, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
			requireEffortReport(t, a, tc.stored, tc.wantObserved)
			require.NoError(t, agenttest.SendInput(a, "hello", nil))
			assert.Equal(t, tc.wantToken, sentPlanModel(t, sent))
		})
	}
}

func TestAntigravityCatalogDeduplicatesRepeatedModelIDs(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH_1"}},
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH_2"}},
		{"modelId":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)","modelOrAlias":{"model":"NEON_LOW"}}
	]}`)
	neon := agent.FindAvailableModel(catalog.models, "gemini-4-neon")
	require.NotNil(t, neon)
	assert.Equal(t, []string{agent.EffortAuto, "high", "low"}, agenttest.OptionIDs(neon.SupportedEfforts))
}

// The override is the variant that the Antigravity settings select. It chooses
// the default family, and an effort that nobody chose runs its level there and
// stays unchosen. Auto runs the model's default instead: Carbon offers no Medium,
// so its lowest level.
func TestAntigravityCatalogDefaultOverrideSelectsFamilyAndConfiguredLevel(t *testing.T) {
	baseConfigs := `[
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-carbon-low","label":"Gemini 4 Carbon (Low)","modelOrAlias":{"model":"CARBON_LOW"}},
		{"modelId":"gemini-4-carbon-high","label":"Gemini 4 Carbon (High)","modelOrAlias":{"model":"CARBON_HIGH"}}
	]`
	for _, tc := range []struct {
		name          string
		override      string
		wantModel     string
		wantToken     string
		wantAutoToken string
	}{
		{
			name:          "matches by token",
			override:      `{"modelOrAlias":{"model":"CARBON_HIGH"}}`,
			wantModel:     "gemini-4-carbon",
			wantToken:     "CARBON_HIGH",
			wantAutoToken: "CARBON_LOW",
		},
		{
			name:          "matches by modelId with empty token",
			override:      `{"modelId":"gemini-4-carbon-high"}`,
			wantModel:     "gemini-4-carbon",
			wantToken:     "CARBON_HIGH",
			wantAutoToken: "CARBON_LOW",
		},
		{
			name:          "ignores disabled override",
			override:      `{"disabled":true,"modelOrAlias":{"model":"CARBON_HIGH"}}`,
			wantModel:     "gemini-4-neon",
			wantToken:     "NEON_HIGH",
			wantAutoToken: "NEON_HIGH",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":`+baseConfigs+`,"defaultOverrideModelConfig":`+tc.override+`}`)

			for _, model := range catalog.models {
				assert.Equal(t, model.Id == tc.wantModel, model.IsDefault, "model %s", model.Id)
			}
			settledModel, settledEffort := catalog.settleSelection(agent.DefaultModelSentinel, "")
			assert.Equal(t, tc.wantModel, settledModel)
			assert.Empty(t, settledEffort, "the configured level runs, and nothing stores it")
			variant, _, err := catalog.resolveModel(tc.wantModel, "")
			require.NoError(t, err)
			assert.Equal(t, tc.wantToken, variant.token)

			settledModel, settledEffort = catalog.settleSelection(agent.DefaultModelSentinel, agent.EffortAuto)
			assert.Equal(t, tc.wantModel, settledModel)
			assert.Equal(t, agent.EffortAuto, settledEffort)
			variant, _, err = catalog.resolveModel(tc.wantModel, agent.EffortAuto)
			require.NoError(t, err)
			assert.Equal(t, tc.wantAutoToken, variant.token)
		})
	}
}

func TestAntigravityCatalogRefreshIgnoresUnusableReply(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "only disabled configs",
			body: `{"clientModelConfigs":[{"modelId":"disabled-low","disabled":true,"modelOrAlias":{"model":"DISABLED"}}]}`,
		},
		{
			name: "empty defaultOverrideModelConfig",
			body: `{"defaultOverrideModelConfig":{}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, sink := testAgent(t)
			a.model, a.effort = "gemini-test", "high"
			beforeModels := a.catalog.models
			rpc, sent := testCatalogSendRPC(t, tc.body)
			a.rpc = rpc

			a.refreshAccountCatalog()
			assert.Equal(t, "gemini-test", a.model)
			assert.Equal(t, "high", a.effort)
			assert.True(t, agent.ModelInfosEqual(beforeModels, a.catalog.models))
			assert.Zero(t, sink.SettingsRefreshCount())
			require.NoError(t, agenttest.SendInput(a, "continue", nil))
			assert.Equal(t, "MODEL_TEST", sentPlanModel(t, sent))
		})
	}
}

func TestAntigravityCatalogEmptyOverrideFallsBackToFirstFamily(t *testing.T) {
	baseConfigs := []antigravityModelConfig{{
		ModelID:      "gemini-4-neon-high",
		Label:        "Gemini 4 Neon (High)",
		ModelOrAlias: antigravityModelAlias{Model: "NEON_HIGH"},
	}}
	for _, tc := range []struct {
		name     string
		override *antigravityModelConfig
	}{
		{name: "empty override", override: &antigravityModelConfig{}},
		{name: "unmatched tokenless modelId", override: &antigravityModelConfig{ModelID: "retired-high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := buildAntigravityCatalog(antigravityCatalogReply{
				ClientModelConfigs:         baseConfigs,
				DefaultOverrideModelConfig: tc.override,
			})
			assert.Equal(t, "gemini-4-neon", catalog.defaultModel)
			assert.Nil(t, agent.FindAvailableModel(catalog.models, agent.DefaultModelSentinel))
			neon := agent.FindAvailableModel(catalog.models, "gemini-4-neon")
			require.NotNil(t, neon)
			assert.True(t, neon.IsDefault)
			variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
			require.NoError(t, err)
			assert.Equal(t, "NEON_HIGH", variant.token)
			assert.Equal(t, agent.EffortAuto, settled)
		})
	}
}

func TestAntigravityCatalogUnlistedOverrideKeepsSentinelFallback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		configs []antigravityModelConfig
	}{
		{name: "empty clientModelConfigs"},
		{
			name: "unrelated clientModelConfigs",
			configs: []antigravityModelConfig{{
				ModelID:      "gemini-3.8-flash-high",
				Label:        "Gemini 3.8 Flash (High)",
				ModelOrAlias: antigravityModelAlias{Model: "FLASH_HIGH"},
			}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			override := &antigravityModelConfig{
				ModelOrAlias:       antigravityModelAlias{Model: "HIDDEN_DEFAULT"},
				SupportedMimeTypes: map[string]bool{"image/png": true},
			}
			catalog := buildAntigravityCatalog(antigravityCatalogReply{
				ClientModelConfigs:         tc.configs,
				DefaultOverrideModelConfig: override,
			})
			require.NotEmpty(t, catalog.models)
			assert.Equal(t, agent.DefaultModelSentinel, catalog.models[0].Id)

			model, effort := catalog.settleSelection(agent.DefaultModelSentinel, agent.EffortAuto)
			assert.Equal(t, agent.DefaultModelSentinel, model)
			assert.Empty(t, effort)

			model, effort = catalog.settleSelection("removed-model", "high")
			assert.Equal(t, agent.DefaultModelSentinel, model)
			assert.Empty(t, effort)

			variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, "")
			require.NoError(t, err)
			assert.Equal(t, "HIDDEN_DEFAULT", variant.token)
			assert.True(t, variant.mimeTypes["image/png"])
			assert.Empty(t, settled)
		})
	}
}

func TestAntigravityCatalogEffortlessModelHasNoEffortAxis(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"gemini-pro-orchestrator-neon","label":"Orchestrator (Neon)","modelOrAlias":{"model":"ORCH_NEON"}},
		{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-neon-low","label":"Gemini 4 Neon (Low)","modelOrAlias":{"model":"NEON_LOW"}}
	]}`)

	orchestrator := agent.FindAvailableModel(catalog.models, "gemini-pro-orchestrator-neon")
	require.NotNil(t, orchestrator)
	assert.Nil(t, orchestrator.SupportedEfforts)
	assert.Empty(t, orchestrator.DefaultEffort)

	fallbackModel, fallbackEffort := catalog.settleSelection("removed-model", "high")
	assert.Equal(t, "gemini-pro-orchestrator-neon", fallbackModel)
	assert.Empty(t, fallbackEffort)

	a, _ := testAgent(t)
	a.catalog = catalog
	a.model, a.effort = "gemini-4-neon", "high"
	rpc, sent := testCatalogSendRPC(t, `{}`)
	a.rpc = rpc

	a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-pro-orchestrator-neon"})
	assert.Equal(t, "gemini-pro-orchestrator-neon", a.model)
	assert.Empty(t, a.effort)
	assert.Nil(t, optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort))

	// Nobody chose a level for Neon after the trip, so Neon runs its default:
	// it offers no Medium, so its lowest level. The level is observed, not stored.
	a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gemini-4-neon"})
	assert.Equal(t, "gemini-4-neon", a.model)
	assert.Empty(t, a.effort)
	requireEffortReport(t, a, "", "low")
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.Equal(t, "NEON_LOW", sentPlanModel(t, sent))
}

// An effort that nobody chose runs the level that the Antigravity settings select
// in the family, else the model's default, and the selection stays empty, so
// nothing stores that level. Auto runs the model's default and stays Auto. A
// ranked level that the family lacks runs and stays as the nearest offered rank,
// because someone chose a level. Any other request that the family cannot place
// runs like an effort that nobody chose, and its selection is empty too.
func TestAntigravityEffortSettlementBoundaries(t *testing.T) {
	lowHigh := `{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f-low","modelOrAlias":{"model":"LOW"}}`
	catalogs := map[string]antigravityCatalog{
		"low/high":                  mustBuildCatalogJSON(t, `{"clientModelConfigs":[`+lowHigh+`]}`),
		"low/high configured high":  mustBuildCatalogJSON(t, `{"clientModelConfigs":[`+lowHigh+`],"defaultOverrideModelConfig":{"modelOrAlias":{"model":"HIGH"}}}`),
		"single medium":             mustBuildCatalogJSON(t, `{"clientModelConfigs":[{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}}]}`),
		"mixed":                     mustBuildCatalogJSON(t, `{"clientModelConfigs":[{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f","modelOrAlias":{"model":"BASE"}}]}`),
		"server default high":       mustBuildCatalogJSON(t, `{"clientModelConfigs":[`+lowHigh+`],"groupedModels":{"f":{"defaultThinkingSuffix":"high"}}}`),
		"server default configured": mustBuildCatalogJSON(t, `{"clientModelConfigs":[`+lowHigh+`],"groupedModels":{"f":{"defaultThinkingSuffix":"high"}},"defaultOverrideModelConfig":{"modelOrAlias":{"model":"LOW"}}}`),
	}
	for _, tc := range []struct {
		catalog       string
		requested     string
		wantToken     string
		wantSelection string
	}{
		{catalog: "low/high", requested: "", wantToken: "LOW", wantSelection: ""},
		{catalog: "low/high", requested: agent.EffortAuto, wantToken: "LOW", wantSelection: agent.EffortAuto},
		{catalog: "low/high", requested: "unknown-tier", wantToken: "LOW", wantSelection: ""},
		{catalog: "low/high", requested: "medium", wantToken: "LOW", wantSelection: "low"},
		{catalog: "low/high", requested: "max", wantToken: "HIGH", wantSelection: "high"},
		{catalog: "low/high configured high", requested: "", wantToken: "HIGH", wantSelection: ""},
		{catalog: "low/high configured high", requested: agent.EffortAuto, wantToken: "LOW", wantSelection: agent.EffortAuto},
		{catalog: "low/high configured high", requested: "unknown-tier", wantToken: "HIGH", wantSelection: ""},
		{catalog: "low/high configured high", requested: "low", wantToken: "LOW", wantSelection: "low"},
		{catalog: "single medium", requested: "", wantToken: "MEDIUM", wantSelection: ""},
		{catalog: "single medium", requested: agent.EffortAuto, wantToken: "MEDIUM", wantSelection: agent.EffortAuto},
		{catalog: "single medium", requested: "unknown-tier", wantToken: "MEDIUM", wantSelection: ""},
		{catalog: "single medium", requested: "high", wantToken: "MEDIUM", wantSelection: "medium"},
		{catalog: "mixed", requested: "", wantToken: "BASE", wantSelection: ""},
		{catalog: "mixed", requested: agent.EffortAuto, wantToken: "BASE", wantSelection: agent.EffortAuto},
		{catalog: "mixed", requested: "unknown-tier", wantToken: "BASE", wantSelection: ""},
		{catalog: "mixed", requested: "max", wantToken: "HIGH", wantSelection: "high"},
		{catalog: "server default high", requested: "", wantToken: "HIGH", wantSelection: ""},
		{catalog: "server default high", requested: agent.EffortAuto, wantToken: "HIGH", wantSelection: agent.EffortAuto},
		{catalog: "server default configured", requested: "", wantToken: "LOW", wantSelection: ""},
		{catalog: "server default configured", requested: agent.EffortAuto, wantToken: "HIGH", wantSelection: agent.EffortAuto},
	} {
		t.Run(tc.catalog+" "+tc.requested, func(t *testing.T) {
			variant, selection, err := catalogs[tc.catalog].resolveModel("f", tc.requested)
			require.NoError(t, err)
			assert.Equal(t, tc.wantToken, variant.token)
			assert.Equal(t, tc.wantSelection, selection)
		})
	}
}

// A family whose levels the ladder does not rank cannot come from a reply,
// because splitModelEffort cuts ranked suffixes only. Its model default is the
// first listed level, and a ranked request runs like an effort that nobody
// chose, with an empty selection.
func TestAntigravityEffortSettlementOnUnrankedLevels(t *testing.T) {
	family := catalogFamily{variants: map[string]catalogVariant{"custom": {token: "CUSTOM"}, "other": {token: "OTHER"}}}
	family.modelDefaultEffort = antigravityModelDefaultEffort(family, []string{"custom", "other"}, "")
	assert.Equal(t, "custom", family.modelDefaultEffort)
	wire, selection := settleAntigravityEffort(family, "high")
	assert.Equal(t, "custom", wire)
	assert.Empty(t, selection)
}

func TestAntigravityCatalogOffersEffort(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"gemini-4-neon-high","modelOrAlias":{"model":"NEON_HIGH"}},
		{"modelId":"gemini-4-neon-low","modelOrAlias":{"model":"NEON_LOW"}},
		{"modelId":"gemini-pro-orchestrator-neon","modelOrAlias":{"model":"ORCH_NEON"}}
	]}`)
	for _, tc := range []struct {
		model, effort string
		want          bool
	}{
		{model: "gemini-4-neon", effort: "high", want: true},
		{model: "gemini-4-neon", effort: agent.EffortAuto, want: true},
		{model: "gemini-4-neon", effort: "xhigh", want: false},
		{model: "gemini-4-neon", effort: "", want: false},
		{model: agent.DefaultModelSentinel, effort: "low", want: true},
		{model: "gemini-pro-orchestrator-neon", effort: agent.EffortAuto, want: false},
		{model: "removed-model", effort: "high", want: false},
	} {
		assert.Equal(t, tc.want, catalog.offersEffort(tc.model, tc.effort), "%s %s", tc.model, tc.effort)
	}
}

// The model's default follows agy's rule for a model that is given no level:
// the server's default for the model, otherwise medium, otherwise the lowest
// level. A variant with no level comes before medium, because it is the model
// run without a level. The configured level never takes part. The model entry
// marks only the default that the server declares: the rest of the rule is
// LeapMux's reading of a client rule, which no model states.
func TestAntigravityCatalogModelDefaultEffort(t *testing.T) {
	for _, tc := range []struct {
		name         string
		reply        string
		wantToken    string
		wantDeclared string
	}{
		{
			name:         "the server default",
			reply:        `{"clientModelConfigs":[{"modelId":"f-low","modelOrAlias":{"model":"LOW"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}},{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}}],"groupedModels":{"f":{"displayName":"F","supportedThinkingLevels":[{"thinkingSuffix":"low"},{"thinkingSuffix":"medium"},{"thinkingSuffix":"high"}],"defaultThinkingSuffix":"high"}}}`,
			wantToken:    "HIGH",
			wantDeclared: "high",
		},
		{
			name:         "a server default in another spelling",
			reply:        `{"clientModelConfigs":[{"modelId":"f-low","modelOrAlias":{"model":"LOW"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}}],"groupedModels":{"f":{"defaultThinkingSuffix":" Low "}}}`,
			wantToken:    "LOW",
			wantDeclared: "low",
		},
		{
			name:      "a server default that the family does not offer",
			reply:     `{"clientModelConfigs":[{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}}],"groupedModels":{"f":{"defaultThinkingSuffix":"xhigh"}}}`,
			wantToken: "MEDIUM",
		},
		{
			name:      "a server default of another family",
			reply:     `{"clientModelConfigs":[{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}}],"groupedModels":{"g":{"defaultThinkingSuffix":"high"}}}`,
			wantToken: "MEDIUM",
		},
		{
			name:      "medium",
			reply:     `{"clientModelConfigs":[{"modelId":"f-xhigh","modelOrAlias":{"model":"XHIGH"}},{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}},{"modelId":"f-low","modelOrAlias":{"model":"LOW"}}]}`,
			wantToken: "MEDIUM",
		},
		{
			name:      "the lowest level",
			reply:     `{"clientModelConfigs":[{"modelId":"f-max","modelOrAlias":{"model":"MAX"}},{"modelId":"f-xhigh","modelOrAlias":{"model":"XHIGH"}},{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}}]}`,
			wantToken: "HIGH",
		},
		{
			name:      "a variant with no level",
			reply:     `{"clientModelConfigs":[{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}},{"modelId":"f","modelOrAlias":{"model":"BASE"}}]}`,
			wantToken: "BASE",
		},
		{
			name:      "not the configured level",
			reply:     `{"clientModelConfigs":[{"modelId":"f-high","modelOrAlias":{"model":"HIGH"}},{"modelId":"f-medium","modelOrAlias":{"model":"MEDIUM"}}],"defaultOverrideModelConfig":{"modelOrAlias":{"model":"HIGH"}}}`,
			wantToken: "MEDIUM",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := mustBuildCatalogJSON(t, tc.reply)
			variant, settled, err := catalog.resolveModel("f", agent.EffortAuto)
			require.NoError(t, err)
			assert.Equal(t, tc.wantToken, variant.token)
			assert.Equal(t, agent.EffortAuto, settled)
			model := agent.FindAvailableModel(catalog.models, "f")
			require.NotNil(t, model)
			assert.Equal(t, tc.wantDeclared, model.DefaultEffort)
			effortGroup := agent.EffortGroupForModel(model, "", agent.EffortGroupLabel)
			require.NotNil(t, effortGroup)
			assert.Equal(t, tc.wantDeclared, effortGroup.GetDefaultValue())
		})
	}
}

func TestAntigravityCatalogEmptyReturnsError(t *testing.T) {
	catalog := buildAntigravityCatalog(antigravityCatalogReply{
		ClientModelConfigs: []antigravityModelConfig{
			{ModelID: "disabled-low", Disabled: true, ModelOrAlias: antigravityModelAlias{Model: "DISABLED"}},
			{ModelID: "", ModelOrAlias: antigravityModelAlias{Model: "NO_ID"}},
			{ModelID: "no-token-high"},
		},
	})
	assert.Empty(t, catalog.models)
	model, effort := catalog.settleSelection("removed-model", "high")
	assert.Equal(t, agent.DefaultModelSentinel, model)
	assert.Empty(t, effort)
	_, _, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
	assert.ErrorContains(t, err, "the Antigravity catalog has no default model")
}

func TestAntigravityLoadCatalogRejectsUnusableReply(t *testing.T) {
	a, _ := testAgent(t)
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"clientModelConfigs":[{"modelId":"disabled-low","disabled":true,"modelOrAlias":{"model":"DISABLED"}}]}`))
	})
	err := a.loadCatalog()
	require.Error(t, err)
}

func TestAntigravityCatalogOverridePreservesUnlistedTokenAndDisambiguatesSharedToken(t *testing.T) {
	t.Run("unlisted override token wins over matching modelId", func(t *testing.T) {
		catalog := mustBuildCatalogJSON(t, `{
			"clientModelConfigs":[
				{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEON_HIGH"}}
			],
			"defaultOverrideModelConfig":{
				"modelId":"gemini-4-neon-high",
				"modelOrAlias":{"model":"CANARY_TOKEN"},
				"supportedMimeTypes":{"image/png":true}
			}
		}`)
		model, effort := catalog.settleSelection(agent.DefaultModelSentinel, agent.EffortAuto)
		assert.Equal(t, agent.DefaultModelSentinel, model)
		assert.Empty(t, effort)
		variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
		require.NoError(t, err)
		assert.Equal(t, "CANARY_TOKEN", variant.token)
		assert.True(t, variant.mimeTypes["image/png"])
		assert.Empty(t, settled)
	})

	t.Run("override modelId disambiguates shared wire token", func(t *testing.T) {
		catalog := mustBuildCatalogJSON(t, `{
			"clientModelConfigs":[
				{"modelId":"first-low","label":"First (Low)","modelOrAlias":{"model":"SHARED"}},
				{"modelId":"second-high","label":"Second (High)","modelOrAlias":{"model":"SHARED"}}
			],
			"defaultOverrideModelConfig":{
				"modelId":"second-high",
				"modelOrAlias":{"model":"SHARED"}
			}
		}`)
		model, effort := catalog.settleSelection(agent.DefaultModelSentinel, agent.EffortAuto)
		assert.Equal(t, "second", model)
		assert.Equal(t, agent.EffortAuto, effort)
		second := agent.FindAvailableModel(catalog.models, "second")
		require.NotNil(t, second)
		assert.True(t, second.IsDefault)
	})

	t.Run("overwritten duplicate token does not falsely match listed variant", func(t *testing.T) {
		catalog := mustBuildCatalogJSON(t, `{
			"clientModelConfigs":[
				{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"OLD_TOKEN"}},
				{"modelId":"gemini-4-neon-high","label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"NEW_TOKEN"}}
			],
			"defaultOverrideModelConfig":{
				"modelOrAlias":{"model":"OLD_TOKEN"}
			}
		}`)
		model, effort := catalog.settleSelection(agent.DefaultModelSentinel, agent.EffortAuto)
		assert.Equal(t, agent.DefaultModelSentinel, model)
		assert.Empty(t, effort)
		variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
		require.NoError(t, err)
		assert.Equal(t, "OLD_TOKEN", variant.token)
		assert.Empty(t, settled)
	})
}

func TestAntigravityCatalogBareEffortSuffixKeepsNonEmptyFamily(t *testing.T) {
	family, effort := splitModelEffort("-high")
	assert.Equal(t, "-high", family)
	assert.Empty(t, effort)

	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"-high","label":"Dash High","modelOrAlias":{"model":"DASH_HIGH"}}
	]}`)
	assert.Equal(t, "-high", catalog.defaultModel)
	variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
	require.NoError(t, err)
	assert.Equal(t, "DASH_HIGH", variant.token)
	assert.Empty(t, settled)
}

// The variant with no level runs the model's default, so Auto and an effort that
// nobody chose both send it. It has no level to report, so only Auto reports one.
func TestAntigravityCatalogMixedFamilyUsesUnsuffixedBaseForAutoRegardlessOfOrder(t *testing.T) {
	catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
		{"modelId":"foo-high","label":"Foo (High)","modelOrAlias":{"model":"FOO_HIGH"}},
		{"modelId":"foo","label":"Foo","modelOrAlias":{"model":"FOO_BASE"}}
	]}`)
	for requested, wantSettled := range map[string]string{"": "", agent.EffortAuto: agent.EffortAuto} {
		variant, settled, err := catalog.resolveModel("foo", requested)
		require.NoError(t, err)
		assert.Equal(t, "FOO_BASE", variant.token)
		assert.Equal(t, wantSettled, settled)
	}
	variant, settled, err := catalog.resolveModel("foo", "high")
	require.NoError(t, err)
	assert.Equal(t, "FOO_HIGH", variant.token)
	assert.Equal(t, "high", settled)
}

func TestAntigravityCatalogSentinelFamilyDoesNotRecurse(t *testing.T) {
	t.Run("listed sentinel family resolves without recursion", func(t *testing.T) {
		catalog := mustBuildCatalogJSON(t, `{"clientModelConfigs":[
			{"modelId":"default-high","label":"Default (High)","modelOrAlias":{"model":"DEFAULT_HIGH"}}
		]}`)
		require.Len(t, catalog.models, 1)
		variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
		require.NoError(t, err)
		assert.Equal(t, "DEFAULT_HIGH", variant.token)
		assert.Equal(t, agent.EffortAuto, settled)
	})

	t.Run("unlisted override replaces sentinel family entry without duplicate model", func(t *testing.T) {
		catalog := mustBuildCatalogJSON(t, `{
			"clientModelConfigs":[
				{"modelId":"default-high","label":"Default (High)","modelOrAlias":{"model":"DEFAULT_HIGH"}}
			],
			"defaultOverrideModelConfig":{"modelOrAlias":{"model":"OVERRIDE_HIDDEN"}}
		}`)
		require.Len(t, catalog.models, 1)
		assert.Equal(t, agent.DefaultModelSentinel, catalog.models[0].Id)
		assert.Nil(t, catalog.models[0].SupportedEfforts)
		variant, settled, err := catalog.resolveModel(agent.DefaultModelSentinel, agent.EffortAuto)
		require.NoError(t, err)
		assert.Equal(t, "OVERRIDE_HIDDEN", variant.token)
		assert.Empty(t, settled)
	})
}
