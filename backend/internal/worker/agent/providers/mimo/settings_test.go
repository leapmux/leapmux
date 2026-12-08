package mimo

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOptionGroups(t *testing.T) {
	t.Parallel()
	a, _ := newTestAgent(t, nil)
	a.effort = "high"

	groups := a.OptionGroups()
	model := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, model)
	assert.Equal(t, "mock/alpha", model.GetCurrentValue())
	effort := optionids.GroupByID(groups, agent.OptionIDEffort)
	require.NotNil(t, effort)
	assert.Equal(t, "high", effort.GetCurrentValue())
	modes := optionids.GroupByID(groups, agent.OptionIDPermissionMode)
	require.NotNil(t, modes)
	assert.Equal(t, contracts.MiMoModeBuild, modes.GetCurrentValue())
	assert.Equal(t, []string{"build", "plan", "max"}, optionIDs(modes), "the server's primary agents are the modes")
	policy := optionids.GroupByID(groups, contracts.MiMoOptionPermissionPolicy)
	require.NotNil(t, policy)
	assert.Equal(t, contracts.MiMoPermissionPolicyAsk, policy.GetCurrentValue())

	a.catalog.modes = nil
	modes = optionids.GroupByID(a.OptionGroups(), agent.OptionIDPermissionMode)
	assert.Equal(t, []string{"build", "plan"}, optionIDs(modes), "a catalog with no agent list keeps the static seed")

	snapshot := a.SettingsSnapshot()
	assert.Equal(t, "mock/alpha", snapshot.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, contracts.MiMoPermissionPolicyAsk, snapshot.ConfirmedOptions()[contracts.MiMoOptionPermissionPolicy])
}

func TestResolveSettings(t *testing.T) {
	t.Parallel()
	catalog := testCatalog(t)
	current := mimoSettings{model: "mock/alpha", effort: "high", mode: "build", permissionPolicy: "ask"}

	for _, tc := range []struct {
		name    string
		options optionmap.Map
		want    mimoSettings
	}{
		{name: "nothing requested keeps everything", want: current},
		{name: "a model the catalog holds",
			options: optionmap.Map{agent.OptionIDModel: "mock/beta"},
			want:    mimoSettings{model: "mock/beta", effort: "", mode: "build", permissionPolicy: "ask"}},
		{name: "a model the catalog lacks keeps the model",
			options: optionmap.Map{agent.OptionIDModel: "mock/gone"}, want: current},
		{name: "an effort the model offers",
			options: optionmap.Map{agent.OptionIDEffort: "low"},
			want:    mimoSettings{model: "mock/alpha", effort: "low", mode: "build", permissionPolicy: "ask"}},
		{name: "an effort the model lacks settles to no effort",
			options: optionmap.Map{agent.OptionIDEffort: "extreme"},
			want:    mimoSettings{model: "mock/alpha", effort: "", mode: "build", permissionPolicy: "ask"}},
		{name: "Auto",
			options: optionmap.Map{agent.OptionIDEffort: agent.EffortAuto},
			want:    mimoSettings{model: "mock/alpha", effort: agent.EffortAuto, mode: "build", permissionPolicy: "ask"}},
		{name: "a mode the server offers",
			options: optionmap.Map{agent.OptionIDPermissionMode: "max"},
			want:    mimoSettings{model: "mock/alpha", effort: "high", mode: "max", permissionPolicy: "ask"}},
		{name: "a subagent is no mode",
			options: optionmap.Map{agent.OptionIDPermissionMode: "general"}, want: current},
		{name: "a known policy",
			options: optionmap.Map{contracts.MiMoOptionPermissionPolicy: contracts.MiMoPermissionPolicyBypass},
			want:    mimoSettings{model: "mock/alpha", effort: "high", mode: "build", permissionPolicy: "bypass"}},
		{name: "an unknown policy keeps the policy",
			options: optionmap.Map{contracts.MiMoOptionPermissionPolicy: "yolo"}, want: current},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, resolveSettings(catalog, current, tc.options))
		})
	}
}

// An effort that nobody chose stays absent on a model with variants, so the
// prompt states none and MiMo's configuration decides. Nothing turns it into
// Auto.
func TestResolveSettingsKeepsAnAbsentEffortAbsent(t *testing.T) {
	t.Parallel()
	catalog := testCatalog(t)
	current := mimoSettings{model: "mock/beta", effort: "", mode: "build", permissionPolicy: "ask"}

	assert.Empty(t, resolveSettings(catalog, current, optionmap.Map{agent.OptionIDModel: "mock/alpha"}).effort)
	current.model = "mock/alpha"
	assert.Empty(t, resolveSettings(catalog, current, optionmap.Map{}).effort)
}

// The model, the effort and the mode are LeapMux's own state: MiMo takes them
// from each prompt, so a change sends no request.
func TestUpdateSettingsAppliesAtTheNextPrompt(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/beta", agent.OptionIDPermissionMode: contracts.MiMoModePlan})
	assert.Equal(t, "mock/beta", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, contracts.MiMoModePlan, result.ConfirmedOptions()[agent.OptionIDPermissionMode])
	assert.Empty(t, server.allRequests())
	assert.Equal(t, "mock/beta", sink.LastSettingsRefresh().Model)
	assert.Equal(t, contracts.MiMoModePlan, sink.LastSettingsRefresh().PermissionMode)

	require.NoError(t, agenttest.SendInput(a, "plan it", nil))
	body := decodeBody(t, server.requestsTo("POST /session/ses_test/prompt_async")[0])
	assert.Equal(t, contracts.MiMoModePlan, body["agent"])
	assert.Equal(t, map[string]any{"providerID": "mock", "modelID": "beta"}, body["model"])
}

// A model switch keeps the effort. The worker sends the model and the kept variant together, because
// the new model offers the variant. The next prompt then states the new model and the kept variant.
func TestUpdateSettingsKeepsTheEffortAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	a.catalog = buildMiMoCatalog(mimoConfigProviders{Providers: []mimoProviderInfo{{
		ID: "mock", Name: "Mock", Models: map[string]mimoModelInfo{
			"alpha": {ID: "alpha", Name: "Alpha", Variants: map[string]json.RawMessage{"high": {}, "low": {}}},
			"gamma": {ID: "gamma", Name: "Gamma", Variants: map[string]json.RawMessage{"high": {}, "max": {}}},
		},
	}}}, mimoConfig{Model: "mock/alpha"}, nil)
	a.effort = "high"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/gamma", agent.OptionIDEffort: "high"})

	assert.Equal(t, "mock/gamma", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "high", result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, "high", sink.LastSettingsRefresh().Effort)
	require.NoError(t, agenttest.SendInput(a, "keep going", nil))
	body := decodeBody(t, server.requestsTo("POST /session/ses_test/prompt_async")[0])
	assert.Equal(t, "high", body["variant"], "the prompt states the kept variant")
	assert.Equal(t, map[string]any{"providerID": "mock", "modelID": "gamma"}, body["model"], "the prompt states the new model")
}

func TestUpdateSettingsSetsThePermissionSwitches(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		policy        string
		skipAll       string
		approveDelete string
	}{
		{policy: contracts.MiMoPermissionPolicySkip, skipAll: `{"enabled":true}`, approveDelete: `{"enabled":false}`},
		{policy: contracts.MiMoPermissionPolicyBypass, skipAll: `{"enabled":true}`, approveDelete: `{"enabled":true}`},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			t.Parallel()
			a, sink, server := newSinkTestAgent(t)
			result := a.UpdateSettings(optionmap.Map{contracts.MiMoOptionPermissionPolicy: tc.policy})
			assert.Equal(t, tc.policy, result.ConfirmedOptions()[contracts.MiMoOptionPermissionPolicy])
			assert.JSONEq(t, tc.skipAll, string(server.requestsTo("POST /permission/skip-all")[0].Body))
			assert.JSONEq(t, tc.approveDelete, string(server.requestsTo("POST /permission/auto-approve-delete")[0].Body))
			assert.Equal(t, tc.policy, sink.LastSettingsRefresh().Options[contracts.MiMoOptionPermissionPolicy])

			a.UpdateSettings(optionmap.Map{contracts.MiMoOptionPermissionPolicy: contracts.MiMoPermissionPolicyAsk})
			assert.JSONEq(t, `{"enabled":false}`, string(server.requestsTo("POST /permission/skip-all")[1].Body))
			assert.JSONEq(t, `{"enabled":false}`, string(server.requestsTo("POST /permission/auto-approve-delete")[1].Body))
		})
	}
}

// The first switch can take effect before the second one fails. The server
// must not run a policy that the agent does not report, so the old policy goes
// back until a restart applies the new one.
func TestUpdateSettingsRestoresThePolicyAfterAFailedSwitch(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	server.respond("POST /permission/auto-approve-delete", http.StatusInternalServerError, `{}`)

	result := a.UpdateSettings(optionmap.Map{contracts.MiMoOptionPermissionPolicy: contracts.MiMoPermissionPolicyBypass})
	assert.False(t, result.AppliedLive, "a restart applies the policy at startup")
	assert.Equal(t, contracts.MiMoPermissionPolicyAsk, a.permissionPolicy)
	skipAll := server.requestsTo("POST /permission/skip-all")
	require.Len(t, skipAll, 2)
	assert.JSONEq(t, `{"enabled":true}`, string(skipAll[0].Body))
	assert.JSONEq(t, `{"enabled":false}`, string(skipAll[1].Body), "the switch that took effect is turned back")
	assert.Zero(t, sink.SettingsRefreshCount())
}

func TestApplyStartupSettings(t *testing.T) {
	t.Parallel()

	t.Run("the requested values the catalog serves", func(t *testing.T) {
		t.Parallel()
		a, server := newTestAgent(t, nil)
		a.applyStartupSettings(a.Context(), agent.Options{Options: optionmap.Map{
			agent.OptionIDModel: "mock/alpha", agent.OptionIDEffort: "low",
			agent.OptionIDPermissionMode: contracts.MiMoModePlan, contracts.MiMoOptionPermissionPolicy: contracts.MiMoPermissionPolicySkip,
		}})
		assert.Equal(t, mimoSettings{model: "mock/alpha", effort: "low", mode: "plan", permissionPolicy: "skip"}, a.settingsLocked())
		assert.JSONEq(t, `{"enabled":true}`, string(server.requestsTo("POST /permission/skip-all")[0].Body))
	})

	t.Run("nothing requested runs the catalog default on Ask", func(t *testing.T) {
		t.Parallel()
		a, server := newTestAgent(t, nil)
		a.applyStartupSettings(a.Context(), agent.Options{})
		assert.Equal(t, mimoSettings{model: "mock/beta", effort: "", mode: "build", permissionPolicy: "ask"}, a.settingsLocked())
		// Ask sets both switches too, so they hold the value LeapMux reports
		// whatever the server started with.
		skipAll := server.requestsTo("POST /permission/skip-all")
		require.Len(t, skipAll, 1)
		assert.JSONEq(t, `{"enabled":false}`, string(skipAll[0].Body))
		approveDelete := server.requestsTo("POST /permission/auto-approve-delete")
		require.Len(t, approveDelete, 1)
		assert.JSONEq(t, `{"enabled":false}`, string(approveDelete[0].Body))
	})

	t.Run("no effort on a model with variants stays absent", func(t *testing.T) {
		t.Parallel()
		a, _ := newTestAgent(t, nil)
		a.applyStartupSettings(a.Context(), agent.Options{Options: optionmap.Map{agent.OptionIDModel: "mock/alpha"}})
		assert.Equal(t, mimoSettings{model: "mock/alpha", effort: "", mode: "build", permissionPolicy: "ask"}, a.settingsLocked(),
			"a new agent states no effort, so MiMo's configuration decides")
	})

	t.Run("no effort observes the configured agent variant and stores none", func(t *testing.T) {
		t.Parallel()
		a, _ := newTestAgent(t, nil)
		a.catalog = variantsCatalog(mimoAgentInfo{Name: contracts.MiMoModeBuild, Mode: agentModePrimary, Model: &mimoModelRef{ProviderID: "mock", ModelID: "alpha"}, Variant: "low"})
		a.applyStartupSettings(a.Context(), agent.Options{Options: optionmap.Map{agent.OptionIDModel: "mock/alpha"}})
		assert.Empty(t, a.effort)
		assertMiMoEffort(t, a, "", "low")
		_, surfaced := a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort]
		assert.False(t, surfaced, "the startup snapshot reports no effort")
	})

	t.Run("a stored Auto", func(t *testing.T) {
		t.Parallel()
		a, server := newTestAgent(t, nil)
		a.applyStartupSettings(a.Context(), agent.Options{Options: optionmap.Map{agent.OptionIDModel: "mock/alpha", agent.OptionIDEffort: agent.EffortAuto}})
		assert.Equal(t, agent.EffortAuto, a.effort)
		assert.Equal(t, agent.EffortAuto, a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
		require.NoError(t, agenttest.SendInput(a, "after the restart", nil))
		body := decodeBody(t, server.requestsTo("POST /session/ses_test/prompt_async")[0])
		assert.Equal(t, mimoDefaultVariant, body["variant"], "the first prompt states Auto")
	})

	t.Run("Ask that the server refuses stays on Ask", func(t *testing.T) {
		t.Parallel()
		a, server := newTestAgent(t, nil)
		server.respond("POST /permission/skip-all", http.StatusInternalServerError, `{}`)
		a.applyStartupSettings(a.Context(), agent.Options{})
		assert.Equal(t, contracts.MiMoPermissionPolicyAsk, a.permissionPolicy,
			"the launch strips the variables that seed the switches, so the server starts on Ask")
		assert.Len(t, server.requestsTo("POST /permission/skip-all"), 1, "a refused Ask is not sent a second time")
	})

	t.Run("a refused policy stays on Ask", func(t *testing.T) {
		t.Parallel()
		a, server := newTestAgent(t, nil)
		server.respond("POST /permission/auto-approve-delete", http.StatusInternalServerError, `{}`)
		a.applyStartupSettings(a.Context(), agent.Options{Options: optionmap.Map{
			contracts.MiMoOptionPermissionPolicy: contracts.MiMoPermissionPolicyBypass,
		}})
		assert.Equal(t, contracts.MiMoPermissionPolicyAsk, a.permissionPolicy)
		skipAll := server.requestsTo("POST /permission/skip-all")
		require.Len(t, skipAll, 2)
		assert.JSONEq(t, `{"enabled":false}`, string(skipAll[1].Body), "a switch that did take effect is turned back")
	})
}

func TestApplyPermissionPolicyRefusesAnUnknownPolicy(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	assert.ErrorContains(t, a.applyPermissionPolicy(a.Context(), "yolo"), "unknown permission policy")
	assert.Empty(t, server.allRequests())
}

// modeRecordingSink is a recording sink that keeps every permission-mode
// report. agenttest.Sink states only the last one, which cannot show that a
// call reported nothing new.
type modeRecordingSink struct {
	*agenttest.Sink
	mu    sync.Mutex
	modes []string
}

func (s *modeRecordingSink) UpdatePermissionMode(mode string) {
	s.mu.Lock()
	s.modes = append(s.modes, mode)
	s.mu.Unlock()
	s.Sink.UpdatePermissionMode(mode)
}

func (s *modeRecordingSink) reportedModes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.modes...)
}

// refreshRecordingSink is a recording sink that keeps each settings refresh as
// the provider sent it. agenttest.Sink reads an absent effort and an empty one
// alike, but the merge keeps an absent key and deletes an empty one.
type refreshRecordingSink struct {
	*agenttest.Sink
	mu        sync.Mutex
	refreshes []optionmap.Map
}

func (s *refreshRecordingSink) PersistSettingsRefresh(refresh optionmap.Map) {
	s.mu.Lock()
	s.refreshes = append(s.refreshes, refresh.Clone())
	s.mu.Unlock()
	s.Sink.PersistSettingsRefresh(refresh)
}

func (s *refreshRecordingSink) lastRefresh(t *testing.T) optionmap.Map {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.NotEmpty(t, s.refreshes, "the agent sent a settings refresh")
	return s.refreshes[len(s.refreshes)-1]
}

// A settings change refreshes only what it states. With no chosen effort, the
// refresh omits the effort, because an empty value would delete an effort that
// the Worker stored meanwhile. The Worker's settlement already deletes an effort
// that the change no longer reports, as after D1. A chosen effort is refreshed.
func TestUpdateSettingsRefreshesNoEmptyEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		held    string
		model   string
		options optionmap.Map
		effort  string
	}{
		{name: "no chosen effort", model: "mock/alpha", options: optionmap.Map{agent.OptionIDPermissionMode: contracts.MiMoModePlan}},
		{name: "a level that the new model lacks", held: "max", model: "mock/gamma", options: optionmap.Map{agent.OptionIDModel: "mock/alpha"}},
		{name: "a chosen level", model: "mock/alpha", options: optionmap.Map{agent.OptionIDEffort: "low"}, effort: "low"},
		{name: "a chosen Auto", model: "mock/alpha", options: optionmap.Map{agent.OptionIDEffort: agent.EffortAuto}, effort: agent.EffortAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &refreshRecordingSink{Sink: &agenttest.Sink{}}
			a, _ := newTestAgent(t, agent.NewProviderServices(sink))
			a.catalog = variantsCatalog()
			a.model, a.effort = tc.model, tc.held

			a.UpdateSettings(tc.options)

			effort, refreshed := sink.lastRefresh(t)[agent.OptionIDEffort]
			assert.Equal(t, tc.effort != "", refreshed, "the refresh states only a chosen effort")
			assert.Equal(t, tc.effort, effort)
		})
	}
}

func TestAdoptMode(t *testing.T) {
	t.Parallel()
	sink := &modeRecordingSink{Sink: &agenttest.Sink{}}
	a, _ := newTestAgent(t, agent.NewProviderServices(sink))
	a.mode = contracts.MiMoModePlan

	a.adoptMode(contracts.MiMoModeBuild)
	assert.Equal(t, contracts.MiMoModeBuild, a.mode)
	assert.Equal(t, []string{contracts.MiMoModeBuild}, sink.reportedModes())

	a.adoptMode(contracts.MiMoModeBuild)
	assert.Equal(t, []string{contracts.MiMoModeBuild}, sink.reportedModes(), "an unchanged mode reports nothing new")
}

// A catalog with no agent list checks a requested mode against the static
// seed, which is what the mode menu then shows.
func TestResolveSettingsWithTheStaticModes(t *testing.T) {
	t.Parallel()
	catalog := testCatalog(t)
	catalog.modes = nil
	current := mimoSettings{model: "mock/alpha", effort: agent.EffortAuto, mode: contracts.MiMoModeBuild, permissionPolicy: contracts.MiMoPermissionPolicyAsk}

	assert.Equal(t, contracts.MiMoModePlan, resolveSettings(catalog, current, optionmap.Map{agent.OptionIDPermissionMode: contracts.MiMoModePlan}).mode)
	assert.Equal(t, contracts.MiMoModeBuild, resolveSettings(catalog, current, optionmap.Map{agent.OptionIDPermissionMode: "max"}).mode,
		"an agent that the seed lacks is not applied")
}

// A plan tool call that failed moved nothing, whatever its metadata states.
func TestPlanExitThatFailedKeepsPlanMode(t *testing.T) {
	t.Parallel()
	sink := &modeRecordingSink{Sink: &agenttest.Sink{}}
	a, _ := newTestAgent(t, agent.NewProviderServices(sink))
	a.mode = contracts.MiMoModePlan

	feed(a,
		messageEvent(t, "msg_1", roleAssistant, mainActorID, false),
		toolPartEvent(t, "prt_p", "msg_1", contracts.MiMoToolPlanExit, "call-plan", toolState{Status: contracts.MiMoToolStatusError,
			Error: "The user dismissed this question", Metadata: map[string]any{"switched": true}}),
		toolPartEvent(t, "prt_q", "msg_1", contracts.MiMoToolPlanExit, "call-plan-2", toolState{Status: contracts.MiMoToolStatusCompleted,
			Output: "The plan stays."}),
	)
	assert.Equal(t, contracts.MiMoModePlan, a.mode)
	assert.Empty(t, sink.reportedModes(), "a call that states no switch moved nothing either")
}

// A plan tool call that completed with metadata.switched moved the session to
// build by itself.
func TestPlanExitThatSwitchedAdoptsBuild(t *testing.T) {
	t.Parallel()
	a, sink, _ := newSinkTestAgent(t)
	a.mode = contracts.MiMoModePlan

	feed(a,
		messageEvent(t, "msg_1", roleAssistant, mainActorID, false),
		toolPartEvent(t, "prt_p", "msg_1", contracts.MiMoToolPlanExit, "call-plan", toolState{Status: contracts.MiMoToolStatusCompleted,
			Output: "User approved switching to build agent.", Metadata: map[string]any{"switched": false}}),
	)
	assert.Equal(t, contracts.MiMoModePlan, a.mode, "a declined plan keeps plan mode")

	feed(a, toolPartEvent(t, "prt_q", "msg_1", contracts.MiMoToolPlanExit, "call-plan-2", toolState{Status: contracts.MiMoToolStatusCompleted,
		Output: "User approved switching to build agent.", Metadata: map[string]any{"switched": true}}))
	assert.Equal(t, contracts.MiMoModeBuild, a.mode)
	assert.Equal(t, contracts.MiMoModeBuild, sink.PermissionMode())
}

// variantsCatalog is a catalog of two models with variants: `mock/alpha` offers
// high and low, and `mock/gamma` offers high and max. agents is GET /agent.
func variantsCatalog(agents ...mimoAgentInfo) mimoCatalog {
	return buildMiMoCatalog(mimoConfigProviders{Providers: []mimoProviderInfo{{
		ID: "mock", Name: "Mock", Models: map[string]mimoModelInfo{
			"alpha": {ID: "alpha", Name: "Alpha", Variants: map[string]json.RawMessage{"high": {}, "low": {}}},
			"gamma": {ID: "gamma", Name: "Gamma", Variants: map[string]json.RawMessage{"high": {}, "max": {}}},
		},
	}}}, mimoConfig{Model: "mock/alpha"}, agents)
}

// promptVariant sends one prompt and returns the variant that it states, or
// nil when it states none.
func promptVariant(t *testing.T, a *Agent, server *fakeServer) any {
	t.Helper()
	before := len(server.requestsTo("POST /session/ses_test/prompt_async"))
	require.NoError(t, agenttest.SendInput(a, "next", nil))
	requests := server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, before+1)
	return decodeBody(t, requests[before])["variant"]
}

// Auto applies at the next prompt, with no request and no restart. The prompt
// states the default variant, so MiMo runs the model's own options and not the
// agent variant of its configuration, and the readback keeps Auto.
func TestUpdateSettingsAppliesAutoAtTheNextPrompt(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	a.effort = "high"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
	assert.Empty(t, server.allRequests(), "the next prompt states the effort")
	assert.Equal(t, mimoDefaultVariant, promptVariant(t, a, server))
}

// A model switch keeps a held Auto, whether or not the request repeats it.
func TestUpdateSettingsKeepsAutoAcrossAModelSwitch(t *testing.T) {
	t.Parallel()
	for name, options := range map[string]optionmap.Map{
		"the model alone":    {agent.OptionIDModel: "mock/gamma"},
		"the model and Auto": {agent.OptionIDModel: "mock/gamma", agent.OptionIDEffort: agent.EffortAuto},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _, server := newSinkTestAgent(t)
			a.catalog = variantsCatalog()
			a.effort = agent.EffortAuto

			result := a.UpdateSettings(options)

			assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, mimoDefaultVariant, promptVariant(t, a, server))
			body := decodeBody(t, server.requestsTo("POST /session/ses_test/prompt_async")[0])
			assert.Equal(t, map[string]any{"providerID": "mock", "modelID": "gamma"}, body["model"])
		})
	}
}

// A level after Auto is stated at the next prompt and reported.
func TestUpdateSettingsALevelAfterAuto(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	a.effort = agent.EffortAuto

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "low"})

	assert.Equal(t, "low", result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, "low", sink.LastSettingsRefresh().Effort)
	assert.Equal(t, "low", promptVariant(t, a, server))
}

// D1: the Worker clears a held level that the new model lacks, so the switch
// carries no effort. The agent stops stating the level, and MiMo's
// configuration decides. The readback states no effort, never Auto.
func TestUpdateSettingsAModelSwitchDropsAnUnofferedLevel(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	a.catalog = variantsCatalog(mimoAgentInfo{Name: contracts.MiMoModeBuild, Mode: agentModePrimary, Model: &mimoModelRef{ProviderID: "mock", ModelID: "alpha"}, Variant: "low"})
	a.model, a.effort = "mock/gamma", "max"

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/alpha"})

	assert.Equal(t, "mock/alpha", result.ConfirmedOptions()[agent.OptionIDModel])
	_, surfaced := result.SurfacedOptions[agent.OptionIDEffort]
	assert.False(t, surfaced, "the readback states no effort")
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
	assert.Empty(t, a.effort)
	assertMiMoEffort(t, a, "", "low")
	assert.Nil(t, promptVariant(t, a, server), "MiMo applies the configured agent variant itself")
}

// An effort that nobody chose has no current value. The group observes the
// agent variant of MiMo's configuration when MiMo applies it: the agent of the
// mode is configured with the current model, and the model offers the variant.
// Otherwise it observes nothing, and the browser shows that the configuration
// decides. The prompt states no variant either way, so MiMo applies its
// configuration itself. A chosen level or Auto is the current value, and
// nothing is observed beside it.
func TestOptionGroupsObserveTheConfiguredAgentVariant(t *testing.T) {
	t.Parallel()
	alpha := &mimoModelRef{ProviderID: "mock", ModelID: "alpha"}
	for _, tc := range []struct {
		name     string
		agent    mimoAgentInfo
		model    string
		effort   string
		observed string
	}{
		{name: "the configured model", agent: mimoAgentInfo{Model: alpha, Variant: "low"}, model: "mock/alpha", observed: "low"},
		{name: "another model", agent: mimoAgentInfo{Model: alpha, Variant: "low"}, model: "mock/gamma"},
		{name: "a variant the model lacks", agent: mimoAgentInfo{Model: alpha, Variant: "max"}, model: "mock/alpha"},
		{name: "the default variant", agent: mimoAgentInfo{Model: alpha, Variant: mimoDefaultVariant}, model: "mock/alpha"},
		{name: "a model group", agent: mimoAgentInfo{Model: alpha, ModelRef: "standard", Variant: "low"}, model: "mock/alpha"},
		{name: "no configured model", agent: mimoAgentInfo{Variant: "low"}, model: "mock/alpha"},
		{name: "no variant", agent: mimoAgentInfo{Model: alpha}, model: "mock/alpha"},
		{name: "a chosen level", agent: mimoAgentInfo{Model: alpha, Variant: "low"}, model: "mock/alpha", effort: "high"},
		{name: "a chosen Auto", agent: mimoAgentInfo{Model: alpha, Variant: "low"}, model: "mock/alpha", effort: agent.EffortAuto},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, server := newTestAgent(t, nil)
			configured := tc.agent
			configured.Name, configured.Mode = contracts.MiMoModeBuild, agentModePrimary
			a.catalog = variantsCatalog(configured, mimoAgentInfo{Name: contracts.MiMoModePlan, Mode: agentModePrimary})
			a.model, a.effort = tc.model, tc.effort

			assertMiMoEffort(t, a, tc.effort, tc.observed)
			_, surfaced := a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort]
			assert.Equal(t, tc.effort != "", surfaced, "the snapshot reports only a chosen effort")
			if tc.effort == "" {
				assert.Nil(t, promptVariant(t, a, server), "the prompt leaves the variant to MiMo")
			}

			a.mode = contracts.MiMoModePlan
			if tc.effort == "" {
				assertMiMoEffort(t, a, "", "")
			}
		})
	}
}

// D7: a model switch with no effort follows the configured agent variant of
// the new model as an observed value. The snapshot and the refresh of the
// change report no effort, so the Worker stores none.
func TestUpdateSettingsObservesTheConfiguredAgentVariant(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	a.catalog = variantsCatalog(mimoAgentInfo{Name: contracts.MiMoModeBuild, Mode: agentModePrimary, Model: &mimoModelRef{ProviderID: "mock", ModelID: "alpha"}, Variant: "low"})
	a.model, a.effort = "mock/gamma", ""
	assertMiMoEffort(t, a, "", "")

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/alpha"})

	_, surfaced := result.SurfacedOptions[agent.OptionIDEffort]
	assert.False(t, surfaced, "the result reports no effort")
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the refresh stores no effort")
	assert.Empty(t, a.effort, "the agent still states no effort")
	assertMiMoEffort(t, a, "", "low")
	assert.Nil(t, promptVariant(t, a, server))
}

// assertMiMoEffort requires the effort group to state current as the effort
// that someone chose, and observed as the level that runs while nobody chose one.
func assertMiMoEffort(t *testing.T, a *Agent, current, observed string) {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group, "the model offers an effort")
	assert.Equal(t, current, group.GetCurrentValue(), "the current effort")
	assert.Equal(t, observed, group.GetObservedValue(), "the observed effort")
}
