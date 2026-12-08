package acp

import (
	"encoding/json"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEffortSelectionKeepsBooleanThinkingIndependent(t *testing.T) {
	t.Parallel()
	thinking := ConfigOption{ID: "thinking", Category: acpConfigOptionCategoryThoughtLevel, CurrentValue: "false", Options: []ConfigOptionValue{{Value: "false"}, {Value: "true"}}}
	effort := ConfigOption{ID: agent.OptionIDEffort, Category: acpConfigOptionCategoryThoughtLevel, CurrentValue: "low", Options: []ConfigOptionValue{{Value: "low"}, {Value: "high"}}}
	assert.False(t, isEffortConfigOption(thinking, ""))
	selected, ok := acpEffortConfigOption([]ConfigOption{thinking, effort}, "")
	require.True(t, ok)
	assert.Equal(t, effort.ID, selected.ID)
	g := &optionState{templates: map[string]ConfigOption{thinking.ID: thinking, effort.ID: effort}}
	assert.Empty(t, g.thoughtLevelConfigOptionID(), "canonical effort does not map into the boolean switch")
	delete(g.templates, effort.ID)
	assert.Empty(t, g.thoughtLevelConfigOptionID(), "a boolean switch cannot receive an effort override")
}

func TestEffortSelectionPrefersDeclaredAndCanonicalAxes(t *testing.T) {
	t.Parallel()
	other := ConfigOption{ID: "other", Category: acpConfigOptionCategoryThoughtLevel, Options: []ConfigOptionValue{{Value: "low"}, {Value: "high"}}}
	canonical := other
	canonical.ID = agent.OptionIDEffort
	declared := other
	declared.ID = "declared"
	options := []ConfigOption{other, canonical, declared}
	selected, ok := acpEffortConfigOption(options, declared.ID)
	require.True(t, ok)
	assert.Equal(t, declared.ID, selected.ID)
	selected, ok = acpEffortConfigOption(options, "")
	require.True(t, ok)
	assert.Equal(t, canonical.ID, selected.ID)
}

func TestBooleanConfigOption(t *testing.T) {
	t.Parallel()
	assert.True(t, isBooleanConfigOption(ConfigOption{Type: "boolean"}))
	assert.False(t, isEffortConfigOption(ConfigOption{Type: "boolean", Category: acpConfigOptionCategoryThoughtLevel}, ""))
	for _, tc := range []struct {
		name   string
		values []string
		want   bool
	}{
		{"absent options", nil, false},
		{"false only", []string{"false"}, true},
		{"true only", []string{"true"}, true},
		{"both boolean values", []string{"false", "true"}, true},
		{"duplicate boolean values", []string{"false", "false"}, true},
		{"ranked enable level", []string{"off", "enabled"}, false},
		{"mixed levels", []string{"false", "high"}, false},
		{"empty value", []string{""}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var options []ConfigOptionValue
			for _, value := range tc.values {
				options = append(options, ConfigOptionValue{Value: value})
			}
			assert.Equal(t, tc.want, isBooleanConfigOption(ConfigOption{Options: options}))
		})
	}
}

// `enabled` is ZCode's on/off toggle for a model that offers no ladder, and its
// rank carries two obligations that are easy to break independently.
func TestEffortRank_RanksTheOnOffToggleAboveOff(t *testing.T) {
	t.Parallel()

	enabled, ok := providerkit.EffortRankOf("enabled")
	require.True(t, ok)
	assert.Positivef(t, enabled,
		"rank 0 means THINKING OFF: chooseDefaultEffort skips it and raiseEffortOffNone replaces it, "+
			"so a model already thinking would read as one that is not")
	assert.Less(t, providerkit.EffortRank["off"], enabled, "thinking on must not sort under thinking off")
	assert.Less(t, enabled, providerkit.EffortRank[agent.EffortHigh],
		"it must stay under a real level, so chooseDefaultEffort prefers one whenever a ladder offers it")

	// The pick a real ladder makes must not change because `enabled` joined the
	// table: it is only ever offered beside `off`.
	assert.Equal(t, agent.EffortHigh, chooseDefaultEffort(ConfigOption{Options: []ConfigOptionValue{
		{Value: "low"}, {Value: agent.EffortHigh}, {Value: "max"},
	}}))
	assert.Equal(t, "enabled", chooseDefaultEffort(ConfigOption{Options: []ConfigOptionValue{
		{Value: "off"}, {Value: "enabled"},
	}}), "a toggle axis stuck at off must be raised to on, not left there")
}

// The tests below pin the effort selection (D7): the effort that someone chose.
// An effort that nobody chose is reported as the observed value of its group,
// with no current value, and no settings snapshot or refresh map carries a level
// for it. A choice comes from a stored effort that a launch states, or from a
// settings request. Each test seeds the agent through switchServer, whose seed is
// a config_option_update with no choice in it, as the first report of a new
// session is.

// effortGroup returns the effort group that the agent reports.
func effortGroup(t *testing.T, ag *testAgent) *leapmuxv1.AvailableOptionGroup {
	t.Helper()
	group := optionids.GroupByID(ag.OptionGroups(), testThinkingEffort)
	require.NotNil(t, group, "the agent reports the effort group")
	return group
}

// assertObservedEffort requires an effort that nobody chose: the group reports
// level as its observed value and no current or default value, and the settings
// snapshot carries no effort.
func assertObservedEffort(t *testing.T, ag *testAgent, level string) {
	t.Helper()
	group := effortGroup(t, ag)
	assert.Empty(t, group.GetCurrentValue(), "an effort that nobody chose has no current value")
	assert.Empty(t, group.GetDefaultValue(), "a default would make the observed level look chosen")
	assert.Equal(t, level, group.GetObservedValue(), "the group reports the level that the server runs")
	snapshot := ag.SettingsSnapshot()
	assert.NotContains(t, snapshot.SurfacedOptions, testThinkingEffort)
	assert.NotContains(t, snapshot.ConfirmedOptions(), testThinkingEffort)
}

// assertChosenEffort requires level as the chosen effort: the current value of
// the group and of the settings snapshot, with no observed value beside it.
func assertChosenEffort(t *testing.T, ag *testAgent, level string) {
	t.Helper()
	group := effortGroup(t, ag)
	assert.Equal(t, level, group.GetCurrentValue())
	assert.Empty(t, group.GetObservedValue(), "a chosen effort has no observed value")
	assert.Equal(t, level, ag.SettingsSnapshot().ConfirmedOptions()[testThinkingEffort])
}

// assertStoresNoEffort requires that the last settings refresh carries no effort
// key: an observed level must neither store a level nor delete a choice that the
// Worker wrote concurrently.
func assertStoresNoEffort(t *testing.T, sink *agenttest.Sink) {
	t.Helper()
	assert.NotContains(t, sink.LastSettingsRefresh().Options, testThinkingEffort,
		"the refresh carries no effort that nobody chose")
}

// assertDeletesEffort requires that the last settings refresh deletes the stored
// effort: the base ended a choice on purpose, so the level of that choice must
// leave the row.
func assertDeletesEffort(t *testing.T, sink *agenttest.Sink) {
	t.Helper()
	value, present := sink.LastSettingsRefresh().Options[testThinkingEffort]
	assert.True(t, present, "the refresh deletes the stored effort of the ended choice")
	assert.Empty(t, value, "the refresh stores no level that nobody chose")
}

// chooseThinkingEffort makes level the chosen effort, as the launch of an agent
// whose row stores level does. The server already runs level, so no write follows.
func chooseThinkingEffort(t *testing.T, ag *testAgent, requests func() []agenttest.RecordedRequest, level string) {
	t.Helper()
	before := len(acptest.ConfigWrites(requests()))
	ag.applyStartupOptions(agent.Options{Options: map[string]string{testThinkingEffort: level}})
	require.Len(t, acptest.ConfigWrites(requests()), before, "the server already runs the stored level")
	assertChosenEffort(t, ag, level)
}

func TestACPEffortThatNobodyChoseIsObservedAndNeverStored(t *testing.T) {
	t.Parallel()
	ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)

	assertObservedEffort(t, ag, "high")
	assertStoresNoEffort(t, sink)

	// A launch whose row stores no effort states none.
	ag.applyStartupOptions(agent.Options{Options: map[string]string{agent.OptionIDModel: "model-a"}})
	assert.Empty(t, acptest.ConfigWrites(requests()))
	assertObservedEffort(t, ag, "high")
	ag.BroadcastSettingsRefresh()
	assertStoresNoEffort(t, sink)
}

func TestACPEffortThatALaunchStatesIsTheSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		stored map[string]string
		writes []string
		level  string
	}{
		{name: "a stored level that differs from the server's", stored: map[string]string{testThinkingEffort: "low"}, writes: []string{"thinking_effort=low"}, level: "low"},
		{name: "a stored level that the server runs already", stored: map[string]string{testThinkingEffort: "high"}, level: "high"},
		{name: "the well-known effort of the operator default", stored: map[string]string{agent.OptionIDEffort: "medium"}, writes: []string{"thinking_effort=medium"}, level: "medium"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)
			ag.hooks.EffortConfigID = testThinkingEffort

			ag.applyStartupOptions(agent.Options{Options: tc.stored})

			assert.Equal(t, tc.writes, acptest.ConfigWrites(requests()))
			assertChosenEffort(t, ag, tc.level)
			ag.BroadcastSettingsRefresh()
			assert.Equal(t, tc.level, sink.LastSettingsRefresh().Options[testThinkingEffort])
		})
	}
}

// A launch that cannot state the stored level, because the session does not offer
// it, keeps the choice: the session's own level stays as the clamped choice, as for
// a chosen level that a server clamps. The startup handoff keeps every launch value,
// so ending the choice here would leave the level that the session refused stored.
func TestACPEffortThatALaunchCannotStateKeepsTheSessionLevelAsTheChoice(t *testing.T) {
	t.Parallel()
	ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)

	ag.applyStartupOptions(agent.Options{Options: map[string]string{testThinkingEffort: "xhigh"}})

	assert.Empty(t, acptest.ConfigWrites(requests()), "the session does not offer xhigh")
	assertChosenEffort(t, ag, "high")
	ag.BroadcastSettingsRefresh()
	assert.Equal(t, "high", sink.LastSettingsRefresh().Options[testThinkingEffort])
}

func TestACPEffortThatASettingsRequestWritesIsTheSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		level  string
		writes []string
	}{
		{name: "a level that differs from the observed level", level: "low", writes: []string{"thinking_effort=low"}},
		{name: "the observed level itself", level: "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)

			result := ag.UpdateSettings(map[string]string{testThinkingEffort: tc.level})

			require.True(t, result.AppliedLive)
			assert.Equal(t, tc.writes, acptest.ConfigWrites(requests()))
			assertChosenEffort(t, ag, tc.level)
			require.NotNil(t, result.Settlements[testThinkingEffort].Value)
			assert.Equal(t, tc.level, *result.Settlements[testThinkingEffort].Value)
			assert.Equal(t, tc.level, sink.LastSettingsRefresh().Options[testThinkingEffort])
		})
	}
}

// D1: a model switch drops a held level that the new model does not offer. The
// Worker merges the stored effort into a settings edit, and the plan path sends
// the model alone, so both requests must drop it.
func TestACPEffortModelSwitchDropsAHeldLevelThatTheNewModelLacks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		request map[string]string
	}{
		{name: "a request with no effort", request: map[string]string{agent.OptionIDModel: "model-b"}},
		{name: "a request that carries the held level", request: map[string]string{agent.OptionIDModel: "model-b", testThinkingEffort: "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)
			chooseThinkingEffort(t, ag, requests, "high")

			result := ag.UpdateSettings(tc.request)

			require.True(t, result.AppliedLive)
			assert.Equal(t, []string{"model=model-b"}, acptest.ConfigWrites(requests()))
			assertObservedEffort(t, ag, "low")
			assert.NotContains(t, result.SurfacedOptions, testThinkingEffort, "the settlement removes the held level")
			assertDeletesEffort(t, sink)

			// A later refresh reports the observed level and deletes nothing more.
			ag.BroadcastSettingsRefresh()
			assertStoresNoEffort(t, sink)
		})
	}
}

// A held level that the new model offers stays the selection. A server that
// resets the level on a model write gets the held level again, also from a
// request that carries no effort.
func TestACPEffortModelSwitchStatesTheHeldLevelAgainAfterAReset(t *testing.T) {
	t.Parallel()
	server := switchServer("low", "medium", "high")
	server.Reset = func(string, string) string { return "high" }
	ag, sink, requests := newSwitchAgent(t, server, false)
	chooseThinkingEffort(t, ag, requests, "high")
	require.True(t, ag.UpdateSettings(map[string]string{testThinkingEffort: "low"}).AppliedLive)

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, []string{"thinking_effort=low", "model=model-b", "thinking_effort=low"}, acptest.ConfigWrites(requests()))
	assertChosenEffort(t, ag, "low")
	assert.Equal(t, "low", sink.LastSettingsRefresh().Options[testThinkingEffort])
}

// A model switch of an effort that nobody chose states no level, and the
// observed value follows the level that the new model runs.
func TestACPEffortModelSwitchWithNoSelectionObservesTheNewLevel(t *testing.T) {
	t.Parallel()
	ag, sink, requests := newSwitchAgent(t, switchServer("low", "medium"), false)

	result := ag.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, []string{"model=model-b"}, acptest.ConfigWrites(requests()))
	assertObservedEffort(t, ag, "low")
	assertStoresNoEffort(t, sink)
}

// raiseEffortOffNone writes a level when a model write shows none. That level is
// LeapMux's, not a choice, so it stays observed and never reaches the row.
func TestACPEffortRaisedLevelStaysObserved(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		held    string
		request map[string]string
		// assertStored checks the refresh: nothing for an effort that nobody chose, and a
		// delete for the held level whose choice the switch ended.
		assertStored func(t *testing.T, sink *agenttest.Sink)
	}{
		{name: "an effort that nobody chose", request: map[string]string{agent.OptionIDModel: "model-b"}, assertStored: assertStoresNoEffort},
		{name: "a held level that the new model lacks", held: "xhigh", request: map[string]string{agent.OptionIDModel: "model-b", testThinkingEffort: "xhigh"}, assertStored: assertDeletesEffort},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := &acptest.ModelSwitchServer{
				EffortID: testThinkingEffort,
				Models:   []string{"model-a", "model-b"},
				Levels: map[string][]string{
					"model-a": {"low", "medium", "high", "xhigh"},
					"model-b": {"none", "low", "medium", "high"},
				},
				Reset: func(string, string) string { return "none" },
			}
			server.Start("model-a", "xhigh")
			ag, sink, requests := newSwitchAgent(t, server, false)
			if tc.held != "" {
				chooseThinkingEffort(t, ag, requests, tc.held)
			}

			result := ag.UpdateSettings(tc.request)

			require.True(t, result.AppliedLive)
			assert.Equal(t, []string{"model=model-b", "thinking_effort=high"}, acptest.ConfigWrites(requests()),
				"the raise writes the level closest to high")
			assertObservedEffort(t, ag, "high")
			assert.NotContains(t, result.SurfacedOptions, testThinkingEffort)
			tc.assertStored(t, sink)
		})
	}
}

// A server's own automatic value is a choice when LeapMux writes it, from a
// settings request or from the stored value of a launch.
func TestACPEffortNativeAutomaticValueThatLeapMuxWritesIsTheSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		choose func(ag *testAgent)
	}{
		{name: "a settings request", choose: func(ag *testAgent) {
			require.True(t, ag.UpdateSettings(map[string]string{testThinkingEffort: "auto"}).AppliedLive)
		}},
		{name: "a launch with the stored value", choose: func(ag *testAgent) {
			ag.applyStartupOptions(agent.Options{Options: map[string]string{testThinkingEffort: "auto"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := &acptest.ModelSwitchServer{
				EffortID: testThinkingEffort,
				Models:   []string{"model-a"},
				Levels:   map[string][]string{"model-a": {"auto", "low", "medium", "high"}},
			}
			server.Start("model-a", "high")
			ag, sink, requests := newSwitchAgent(t, server, false)
			ag.hooks.EffortAutoValue = "auto"
			assertObservedEffort(t, ag, "high")

			tc.choose(ag)

			assert.Equal(t, []string{"thinking_effort=auto"}, acptest.ConfigWrites(requests()))
			assertChosenEffort(t, ag, "auto")
			ag.BroadcastSettingsRefresh()
			assert.Equal(t, "auto", sink.LastSettingsRefresh().Options[testThinkingEffort])
		})
	}
}

// A model without the effort axis drops the choice, as its refresh deletes the
// stored level. When the axis returns, nobody has chosen its level.
func TestACPEffortThatReturnsAfterTheAxisVanishedIsObserved(t *testing.T) {
	t.Parallel()
	ag, sink, requests := newSwitchAgent(t, switchServer(), false)
	chooseThinkingEffort(t, ag, requests, "high")

	require.True(t, ag.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b", testThinkingEffort: "high"}).AppliedLive)
	assert.Nil(t, optionids.GroupByID(ag.OptionGroups(), testThinkingEffort))
	assertDeletesEffort(t, sink)

	require.True(t, ag.UpdateSettings(map[string]string{agent.OptionIDModel: "model-a"}).AppliedLive)

	assert.Equal(t, []string{"model=model-b", "model=model-a"}, acptest.ConfigWrites(requests()))
	assertObservedEffort(t, ag, "low")
	assertStoresNoEffort(t, sink)
}

// A context clear states no effort that nobody chose. The new session runs its
// own level, which the refresh reports as observed, not the level of the
// session before the clear.
func TestACPEffortClearContextStatesNoEffortThatNobodyChose(t *testing.T) {
	t.Parallel()
	effortOption := func(current string) string {
		return `{"id":"thinking_effort","category":"thought_level","currentValue":"` + current + `","options":[{"value":"low"},{"value":"medium"},{"value":"high"}]}`
	}
	ag, requests := newTestAgentForRPCWithResponder(t, func(method string) agenttest.RPCReply {
		if method == MethodSessionNew {
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"session-2","models":{"currentModelId":"gpt-5.4"},"modes":{"currentModeId":"agent"},"configOptions":[` + effortOption("medium") + `]}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	ag.model = "gpt-5.4"
	ag.permissionMode = "agent"
	sink := &agenttest.Sink{}
	ag.sink = agent.NewProviderServices(sink)
	ag.reapplySettings = ag.reapplyModelAndSecondary
	ag.refreshFromSession = ag.applySessionRefresh
	seedThinkingEffort(ag, "high")

	_, err := ag.ClearContext()
	require.NoError(t, err)

	for _, r := range requests() {
		assert.NotEqual(t, testThinkingEffort, r.Params["configId"], "a context clear states no effort that nobody chose")
	}
	assertObservedEffort(t, ag, "medium")
	assertStoresNoEffort(t, sink)
}
