package qoder

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestQoderEffortsUseSharedLabels(t *testing.T) {
	t.Parallel()

	for _, tier := range qoderEffortLevels {
		assert.Equal(t, providerkit.EffortLabel(tier.Id), tier.Name, "effort %q must use the shared label", tier.Id)
	}
}

// The menu states the levels that the CLI admits, except `none`, which the
// Extended Thinking Off choice replaces, and nothing else. Auto is not one of
// them: it asks for the model's own default, so it sits ahead of the wire
// vocabulary rather than inside it.
func TestQoderEffortLevelsAreTheWireVocabulary(t *testing.T) {
	t.Parallel()

	wire := []string{
		contracts.QoderEffortLevelMax,
		contracts.QoderEffortLevelXhigh,
		contracts.QoderEffortLevelHigh,
		contracts.QoderEffortLevelMedium,
		contracts.QoderEffortLevelLow,
	}
	var offered []string
	for _, tier := range qoderEffortLevels {
		if tier.Id != agent.EffortAuto {
			offered = append(offered, tier.Id)
		}
		assert.False(t, tier.Default, "a new agent runs the effort of the Qoder configuration, not %q", tier.Id)
	}
	assert.Equal(t, wire, offered, "the menu lists the levels strongest first")
	assert.Equal(t, agent.EffortAuto, qoderEffortLevels[0].Id)
}

// Auto sends Qoder's own `auto`, which drops the effort of the launch model,
// also the user's preference for it. A level is its own word. An agent with no
// effort sends none on a new session, so the Qoder configuration decides, and
// `auto` on `--resume`, because Qoder otherwise restores the stored reasoning
// of the session (TestQoderReasoningArgs covers the thinking flags).
func TestQoderEffortArgs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		effort   string
		thinking string
		resume   bool
		want     []string
	}{
		{name: "no effort", want: nil},
		{name: "no effort on resume", resume: true, want: []string{"--reasoning-effort", "auto"}},
		{name: "Auto", effort: agent.EffortAuto, want: []string{"--reasoning-effort", "auto"}},
		{name: "Auto on resume", effort: agent.EffortAuto, resume: true, want: []string{"--reasoning-effort", "auto"}},
		{name: "a level", effort: contracts.QoderEffortLevelHigh, want: []string{"--reasoning-effort", "high"}},
		{name: "a level on resume", effort: contracts.QoderEffortLevelHigh, resume: true, want: []string{"--reasoning-effort", "high"}},
	} {
		assert.Equal(t, tc.want, qoderReasoningArgs(tc.effort, tc.thinking, tc.resume), tc.name)
	}
}

func TestQoderRegistrationOffersTheEffortAxis(t *testing.T) {
	t.Parallel()

	registration := Registration()
	assert.Contains(t, registration.AdditionalOptionIDs, agent.OptionIDEffort,
		"the settings allowlist must accept the effort axis")

	var ids []string
	for _, group := range registration.OptionGroups {
		if group.Id == agent.OptionIDEffort {
			assert.Empty(t, group.DefaultValue, "no level is the default: the Qoder configuration decides")
			for _, option := range group.Options {
				ids = append(ids, option.Id)
			}
		}
	}
	assert.Equal(t, []string{
		agent.EffortAuto,
		contracts.QoderEffortLevelMax,
		contracts.QoderEffortLevelXhigh,
		contracts.QoderEffortLevelHigh,
		contracts.QoderEffortLevelMedium,
		contracts.QoderEffortLevelLow,
	}, ids, "Extended Thinking Off replaces the native none level")
}

func TestQoderSettingsSnapshotCarriesTheEffort(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)

	a.effort = contracts.QoderEffortLevelXhigh
	a.observedEffort = contracts.QoderEffortLevelHigh
	snapshot := a.SettingsSnapshot()

	assert.Equal(t, contracts.QoderEffortLevelXhigh, snapshot.SurfacedOptions[agent.OptionIDEffort])
	group := qoderOptionGroup(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	assert.Equal(t, contracts.QoderEffortLevelXhigh, group.CurrentValue)
	assert.Empty(t, group.ObservedValue, "a choice has no observed value")
	assert.Len(t, a.OptionGroups(), 4, "effort, Extended Thinking, Output Style and permissions")
}

// An agent that nobody chose an effort for, and whose Qoder configuration
// states none, reports no effort: the browser then shows that the Qoder
// configuration decides. It never reports Auto for it.
func TestQoderEffortGroupReportsNoEffortWhenUnset(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)

	var effortGroup *leapmuxv1.AvailableOptionGroup
	for _, group := range a.OptionGroups() {
		if group.Id == agent.OptionIDEffort {
			effortGroup = group
		}
	}
	require.NotNil(t, effortGroup)
	assert.Empty(t, effortGroup.CurrentValue)
	assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort)
}

// An effort change applies live: set_model on the running model states the
// new effort, and Qoder writes it into the configuration of that model.
func TestQoderUpdateSettingsAppliesTheEffortLive(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		held   string
		effort string
		stated any
	}{
		{name: "a level", held: "", effort: contracts.QoderEffortLevelHigh, stated: contracts.QoderEffortLevelHigh},
		{name: "Auto after a level", held: contracts.QoderEffortLevelLow, effort: agent.EffortAuto, stated: nil},
		{name: "a level after Auto", held: agent.EffortAuto, effort: contracts.QoderEffortLevelLow, stated: contracts.QoderEffortLevelLow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newModelSwitchAgent(t)
			a.effort = tc.held

			result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: tc.effort})

			setModel := stdin.logged(contracts.QoderControlRequestSubtypeSetModel)
			require.Len(t, setModel, 1)
			assert.Equal(t, "model-a", setModel[0]["model"], "the request selects the running model")
			stated, present := setModel[0]["reasoning_effort"]
			assert.True(t, present)
			assert.Equal(t, tc.stated, stated)
			assert.NotContains(t, setModel[0], "reasoningEffort", "Qoder 1.1.111 reads a null camelCase effort as an absent one")
			assert.True(t, result.AppliedLive, "an effort change needs no restart")
			assert.Equal(t, tc.effort, result.SurfacedOptions[agent.OptionIDEffort])
			assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDEffort].State)
			assert.Empty(t, stdin.logged(contracts.QoderControlRequestSubtypeGetSettings), "a chosen effort needs no readback")
		})
	}
}

// A refused set_model leaves the running effort, and the Worker restarts the
// agent, so the launch states the new effort.
func TestQoderRefusedEffortChangeRestarts(t *testing.T) {
	t.Parallel()
	a, _, stdin := newModelSwitchAgent(t)
	a.effort = contracts.QoderEffortLevelLow
	stdin.refusals = map[string]string{contracts.QoderControlRequestSubtypeSetModel: "set_model failed"}

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: agent.EffortAuto})

	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDEffort].State)
	assert.Equal(t, contracts.QoderEffortLevelLow, result.SurfacedOptions[agent.OptionIDEffort], "the running effort stays")
}

// An effort change needs set_model, which needs a model. Before the agent
// knows its model, the change waits for the launch.
func TestQoderEffortChangeWithoutAKnownModelRestarts(t *testing.T) {
	t.Parallel()
	a, _, _ := newGoalAgent(t)

	options := optionmap.Map{agent.OptionIDEffort: contracts.QoderEffortLevelHigh}
	assert.Equal(t, agent.RestartRequiredSettings(options), a.UpdateSettings(options))
}

// Extended Thinking and Output Style still take a launch flag.
func TestQoderThinkingAndOutputStyleChangesRestart(t *testing.T) {
	t.Parallel()
	for _, options := range []optionmap.Map{
		{OptionThinking: qoderThinkingOff, agent.OptionIDEffort: contracts.QoderEffortLevelLow},
		{OptionOutputStyle: qoderOutputStyleExplanatory},
	} {
		a, _, stdin := newModelSwitchAgent(t)
		assert.Equal(t, agent.RestartRequiredSettings(options), a.UpdateSettings(options))
		assert.Empty(t, stdin.logged(contracts.QoderControlRequestSubtypeSetModel), "a restart request changes nothing live first")
	}
}

// An agent with no effort reads the level that the Qoder configuration gives
// the running model, as get_settings reports it, and reports it as the
// observed value. Nobody chose it, so it never becomes the effort and no
// refresh persists it (D7). A null effort is the model's own default, which
// the configuration does not state.
func TestQoderObservesTheConfiguredEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		reply    string
		refused  bool
		observed string
	}{
		{name: "a configured level", reply: `{"applied":{"effort":"high","ultracode":false}}`, observed: contracts.QoderEffortLevelHigh},
		{name: "the model default", reply: `{"applied":{"effort":null,"ultracode":false}}`, observed: ""},
		{name: "the thinking off level", reply: `{"applied":{"effort":"none"}}`, observed: ""},
		{name: "an unreadable reply", reply: `{"applied":"high"}`, observed: ""},
		{name: "a refused read", refused: true, observed: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, stdin := newModelSwitchAgent(t)
			stdin.replies = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: tc.reply}
			if tc.refused {
				stdin.refusals = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: "get_settings not supported"}
			}
			refreshes := sink.SettingsRefreshCount()

			a.readConfiguredEffort()

			require.Len(t, stdin.logged(contracts.QoderControlRequestSubtypeGetSettings), 1)
			assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort, "the configured level is no choice")
			group := qoderOptionGroup(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, group)
			assert.Empty(t, group.CurrentValue)
			assert.Equal(t, tc.observed, group.ObservedValue)
			assert.Equal(t, refreshes, sink.SettingsRefreshCount(), "nothing persists the configured level")
		})
	}
}

// A resume of an unset effort states `auto` (qoderReasoningArgs), so the launch model runs Qoder's
// Auto, its own default, and get_settings reports null. The chip says what runs: the observed value
// is Auto while that launch holds. The effort stays unset, and nothing persists it. A level that
// get_settings reports replaces the observed Auto.
func TestQoderObservesAutoAfterAResumeOfAnUnsetEffort(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		reply    string
		refused  bool
		observed string
	}{
		{name: "the model default", reply: `{"applied":{"effort":null,"ultracode":false}}`, observed: agent.EffortAuto},
		{name: "a refused read", refused: true, observed: agent.EffortAuto},
		{name: "a reported level", reply: `{"applied":{"effort":"high","ultracode":false}}`, observed: contracts.QoderEffortLevelHigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, sink, stdin := newModelSwitchAgent(t)
			a.launchAutoEffort = qoderLaunchStatesAuto("", "", true)
			stdin.replies = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: tc.reply}
			if tc.refused {
				stdin.refusals = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: "get_settings not supported"}
			}
			refreshes := sink.SettingsRefreshCount()

			a.readConfiguredEffort()

			assert.NotContains(t, a.SettingsSnapshot().SurfacedOptions, agent.OptionIDEffort, "the launch Auto is no choice")
			group := qoderOptionGroup(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, group)
			assert.Empty(t, group.CurrentValue)
			assert.Equal(t, tc.observed, group.ObservedValue)
			assert.Equal(t, refreshes, sink.SettingsRefreshCount(), "nothing persists the observed value")
		})
	}
}

// A model switch ends the launch Auto: `--reasoning-effort auto` applies to the launch model only,
// so the new model runs its own configuration, which the readback reports as usual.
func TestQoderModelSwitchEndsTheObservedLaunchAuto(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		reply    string
		observed string
	}{
		{name: "the model default", reply: `{"applied":{"effort":null,"ultracode":false}}`, observed: ""},
		{name: "a configured level", reply: `{"applied":{"effort":"high","ultracode":false}}`, observed: contracts.QoderEffortLevelHigh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, stdin := newModelSwitchAgent(t)
			a.launchAutoEffort = true
			a.observedEffort = agent.EffortAuto
			stdin.replies = map[string]string{contracts.QoderControlRequestSubtypeGetSettings: tc.reply}

			result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "model-b"})

			require.True(t, result.AppliedLive)
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			group := qoderOptionGroup(a.OptionGroups(), agent.OptionIDEffort)
			require.NotNil(t, group)
			assert.Equal(t, tc.observed, group.ObservedValue)
		})
	}
}

// Only a resume of an unset effort states the launch Auto. Thinking Off states `none`, and a new
// session states nothing.
func TestQoderLaunchStatesAuto(t *testing.T) {
	t.Parallel()
	assert.True(t, qoderLaunchStatesAuto("", qoderThinkingAuto, true))
	assert.True(t, qoderLaunchStatesAuto("", qoderThinkingOn, true))
	assert.False(t, qoderLaunchStatesAuto("", qoderThinkingOff, true))
	assert.False(t, qoderLaunchStatesAuto("", qoderThinkingAuto, false))
	assert.False(t, qoderLaunchStatesAuto(agent.EffortAuto, qoderThinkingAuto, true), "a chosen Auto is a choice")
	assert.False(t, qoderLaunchStatesAuto(contracts.QoderEffortLevelLow, qoderThinkingAuto, true))
}

// A chosen effort, and thinking Off, need no readback, and keep no observed value of an earlier one.
func TestQoderReadsNoConfiguredEffortForAChoiceOrWhileThinkingIsOff(t *testing.T) {
	t.Parallel()
	for _, setup := range []func(*Agent){
		func(a *Agent) { a.effort = agent.EffortAuto },
		func(a *Agent) { a.thinking = qoderThinkingOff },
	} {
		a, _, stdin := newModelSwitchAgent(t)
		setup(a)
		a.observedEffort = contracts.QoderEffortLevelHigh
		a.readConfiguredEffort()
		assert.Empty(t, stdin.logged(contracts.QoderControlRequestSubtypeGetSettings))
		assert.Empty(t, a.observedEffort)
	}
}
