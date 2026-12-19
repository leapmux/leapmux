package service

import (
	"database/sql"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOptionGroupsViewDoesNotInventUnknownChildSettings(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)
	child := &db.Agent{
		ID: "unknown-child", ParentAgentID: sql.NullString{String: "parent", Valid: true},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		Options:       "{}", OptionGroups: "[]",
	}
	groups := optionGroupsView(m, child, nil)
	require.NotEmpty(t, groups)
	for _, group := range groups {
		assert.Empty(t, group.GetCurrentValue(), "the native child did not report %s", group.GetId())
	}
}

func TestOptionGroupsViewKeepsOnlyTheReportedChildSelections(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)
	child := &db.Agent{
		ID: "reported-child", ParentAgentID: sql.NullString{String: "parent", Valid: true},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		Options:       marshalOptions(map[string]string{agent.OptionIDModel: "custom-native-model"}),
		OptionGroups:  "[]",
	}
	groups := optionGroupsView(m, child, nil)
	require.NotEmpty(t, groups)
	var modelFound bool
	for _, group := range groups {
		if group.GetId() == agent.OptionIDModel {
			modelFound = true
			assert.Equal(t, "custom-native-model", group.GetCurrentValue())
			var choices []string
			for _, option := range group.GetOptions() {
				choices = append(choices, option.GetId())
			}
			assert.Contains(t, choices, "custom-native-model", "the chip can display the reported model")
		} else {
			assert.Empty(t, group.GetCurrentValue(), "the native child did not report %s", group.GetId())
		}
	}
	assert.True(t, modelFound)
}

func TestOptionGroupsViewUsesTheNativeChildCatalogAndExplicitOverrides(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(testRegistry, nil)
	nativeGroups := []*leapmuxv1.AvailableOptionGroup{
		{Id: agent.OptionIDModel, CurrentValue: "native-model", Options: []*leapmuxv1.AvailableOption{{Id: "native-model", Name: "Native Model"}}},
		{Id: agent.OptionIDEffort, CurrentValue: "low", Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}}},
	}
	child := &db.Agent{
		ID: "catalog-child", ParentAgentID: sql.NullString{String: "parent", Valid: true},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_COMMAND_CODE,
		Options:       "{}", OptionGroups: mustMarshalOptionGroups(t, nativeGroups),
	}
	groups := optionGroupsView(manager, child, map[string]string{agent.OptionIDEffort: "high"})
	for _, group := range groups {
		switch group.GetId() {
		case agent.OptionIDModel:
			assert.Equal(t, "native-model", group.GetCurrentValue())
		case agent.OptionIDEffort:
			assert.Equal(t, "high", group.GetCurrentValue())
		default:
			assert.Empty(t, group.GetCurrentValue())
		}
	}
	assert.Equal(t, "low", nativeGroups[1].GetCurrentValue())
	assert.Equal(t, mustMarshalOptionGroups(t, nativeGroups), child.OptionGroups)
}

// TestOverlayOptionGroupCurrents_SkipsOutOfListValue verifies the read model never
// forces a persisted current that isn't one of the group's options (which would
// render an invalid selection when a stale catalog built for another model is
// served); the catalog's own current is kept instead.
// A stored choice replaces the level that ran while nobody chose one, so the view never
// shows an observed value beside a current value. A group whose stored value is absent
// keeps its observed value.
func TestOverlayOptionGroupCurrents_ClearsTheObservedValueOfAChoice(t *testing.T) {
	t.Parallel()

	effort := &leapmuxv1.AvailableOptionGroup{
		Id: agent.OptionIDEffort, ObservedValue: "low",
		Options: []*leapmuxv1.AvailableOption{{Id: "low"}, {Id: "high"}},
	}
	chosen := overlayOptionGroupCurrents([]*leapmuxv1.AvailableOptionGroup{effort}, map[string]string{agent.OptionIDEffort: "high"})
	assert.Equal(t, "high", chosen[0].GetCurrentValue())
	assert.Empty(t, chosen[0].GetObservedValue(), "a choice carries no observed value")
	assert.Equal(t, "low", effort.GetObservedValue(), "the input group is not changed")

	unset := overlayOptionGroupCurrents([]*leapmuxv1.AvailableOptionGroup{effort}, map[string]string{})
	assert.Same(t, effort, unset[0], "an absent stored value keeps the group as it is")
}

func TestOverlayOptionGroupCurrents_SkipsOutOfListValue(t *testing.T) {
	groups := []*leapmuxv1.AvailableOptionGroup{{
		Id:           agent.OptionIDEffort,
		CurrentValue: "high",
		Options:      []*leapmuxv1.AvailableOption{{Id: "high"}, {Id: "low"}},
	}}

	// "ultracode" is not an option for this (stale) effort group -> keep "high".
	out := overlayOptionGroupCurrents(groups, map[string]string{agent.OptionIDEffort: "ultracode"})
	assert.Equal(t, "high", out[0].GetCurrentValue())
	assert.Same(t, groups[0], out[0], "an unchanged group passes through by reference")

	// An in-list value overlays normally.
	out = overlayOptionGroupCurrents(groups, map[string]string{agent.OptionIDEffort: "low"})
	assert.Equal(t, "low", out[0].GetCurrentValue())

	// A group that enumerates no options accepts any value (free-form / not yet populated).
	free := []*leapmuxv1.AvailableOptionGroup{{Id: "x"}}
	out = overlayOptionGroupCurrents(free, map[string]string{"x": "anything"})
	assert.Equal(t, "anything", out[0].GetCurrentValue())
}

// TestResolveProviderDefaults_DoesNotMutateInput guards the clone-on-write contract:
// filling defaults must not mutate the caller's map (which may alias launch / DB
// options still in use elsewhere).
func TestResolveProviderDefaults_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	input := map[string]string{}
	out := resolveProviderDefaults(testRegistry, input, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)

	assert.Empty(t, input, "the input map must not be mutated")
	assert.NotEmpty(t, out[agent.OptionIDModel], "the returned copy carries the model default")
}

// TestResolveProviderDefaults_StampsNoEffort verifies that no provider gets an effort
// that nobody chose: neither one that manages a model-dependent effort catalog (Codex,
// Claude Code), nor an ACP provider whose server owns its effort (Devin). The agent's
// CLI then runs the level of its own configuration. The operator's default effort does
// not apply here either, because it belongs to a new agent only (resolveLaunchOptions).
// An explicit Auto stays, because it is a choice.
func TestResolveProviderDefaults_StampsNoEffort(t *testing.T) {
	t.Setenv("LEAPMUX_CODEX_DEFAULT_EFFORT", "high")
	t.Setenv("LEAPMUX_CLAUDE_DEFAULT_EFFORT", "high")
	for _, provider := range []leapmuxv1.AgentProvider{
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
	} {
		out := resolveProviderDefaults(testRegistry, map[string]string{}, provider)
		assert.Emptyf(t, out[agent.OptionIDEffort], "%v gets no effort that nobody chose", provider)
		assert.Equalf(t, testRegistry.DefaultModel(provider), out[agent.OptionIDModel], "%v still gets the model default", provider)
	}

	explicit := resolveProviderDefaults(testRegistry, map[string]string{agent.OptionIDEffort: agent.EffortAuto}, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	assert.Equal(t, agent.EffortAuto, explicit[agent.OptionIDEffort], "an explicit Auto stays")
}

// TestResolveLaunchOptions_FillsTheOperatorEffortDefault verifies that a new agent takes the
// operator's default effort (LEAPMUX_*_DEFAULT_EFFORT) for any provider that registers one:
// one that manages its effort (Codex), and an ACP provider (Grok Build), for which
// applyStartupOptions writes it to the server's "effort" config option. A resumed session
// takes it too, and an explicit effort, Auto included, wins over it. Without the variable, a
// new agent gets no effort.
func TestResolveLaunchOptions_FillsTheOperatorEffortDefault(t *testing.T) {
	grok := leapmuxv1.AgentProvider_AGENT_PROVIDER_GROK_BUILD
	codex := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	t.Setenv("LEAPMUX_GROK_DEFAULT_EFFORT", "")
	assert.Empty(t, resolveLaunchOptions(testRegistry, OptionMap{}, grok, false).Options[agent.OptionIDEffort],
		"no override -> no effort (the server picks its own)")

	t.Setenv("LEAPMUX_GROK_DEFAULT_EFFORT", "high")
	t.Setenv("LEAPMUX_CODEX_DEFAULT_EFFORT", "low")
	for _, test := range []struct {
		provider leapmuxv1.AgentProvider
		want     string
	}{{grok, "high"}, {codex, "low"}} {
		for _, resumed := range []bool{false, true} {
			got := resolveLaunchOptions(testRegistry, OptionMap{}, test.provider, resumed).Options
			assert.Equalf(t, test.want, got[agent.OptionIDEffort], "%v (resumed=%v) takes the operator default", test.provider, resumed)
		}
		explicit := resolveLaunchOptions(testRegistry, OptionMap{agent.OptionIDEffort: agent.EffortAuto}, test.provider, false).Options
		assert.Equalf(t, agent.EffortAuto, explicit[agent.OptionIDEffort], "%v keeps an explicit Auto", test.provider)
	}
}

// TestOptionGroupsView_ServesPersistedCatalogWhileNotRunning verifies that, for an
// agent that is not running, the view serves the persisted last-live catalog (which
// carries provider groups the static registry reconstruction omits -- here Fast
// Mode) rather than the narrower static fallback.
func TestOptionGroupsView_ServesPersistedCatalogWhileNotRunning(t *testing.T) {
	t.Parallel()
	m := agent.NewManager(testRegistry, nil)

	persisted := []*leapmuxv1.AvailableOptionGroup{
		{
			Id:           agent.OptionIDModel,
			Label:        "Model",
			Order:        10,
			CurrentValue: "claude-x",
			Options:      []*leapmuxv1.AvailableOption{{Id: "claude-x", Name: "Claude X"}},
		},
		{
			Id:           "fastMode",
			Label:        "Fast Mode",
			Order:        70,
			CurrentValue: "off",
			Mutable:      true,
			Options:      []*leapmuxv1.AvailableOption{{Id: "off", Name: "Off"}, {Id: "on", Name: "On"}},
		},
	}

	a := &db.Agent{
		ID:            "a1",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options:       marshalOptions(map[string]string{agent.OptionIDModel: "claude-x"}),
		OptionGroups:  mustMarshalOptionGroups(t, persisted),
	}

	groups := optionGroupsView(m, a, nil)
	ids := map[string]bool{}
	for _, g := range groups {
		ids[g.GetId()] = true
	}
	require.NotEmpty(t, groups)
	assert.True(t, ids["fastMode"],
		"the persisted Fast Mode group (which the Claude static fallback omits) must be served while the agent is not running")
}
