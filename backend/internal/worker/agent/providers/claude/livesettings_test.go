package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Unit tests for AvailableOptionGroups ---

func TestAvailableOptionGroups_IncludesOutputStyles(t *testing.T) {
	t.Parallel()

	a := &Agent{
		availableOutputStyles: []string{"default", "Explanatory", "Learning"},
		outputStyle:           "Explanatory",
		alwaysThinking:        "on",
	}
	groups := a.OptionGroups()

	styleGroup := optionids.GroupByID(groups, OptionOutputStyle)
	require.NotNil(t, styleGroup, "output style group should be present")
	assert.Equal(t, "Output Style", styleGroup.Label)
	assert.Len(t, styleGroup.Options, 3)

	// The current selection is "Explanatory"; the factory default is "default".
	assert.Equal(t, "Explanatory", styleGroup.GetCurrentValue())
	assert.Equal(t, "default", styleGroup.GetDefaultValue())
}

func TestAvailableOptionGroups_NoOutputStylesWhenEmpty(t *testing.T) {
	t.Parallel()

	a := &Agent{
		alwaysThinking: "on",
	}
	groups := a.OptionGroups()
	assert.Nil(t, optionids.GroupByID(groups, OptionOutputStyle), "should not have output style group when empty")
}

func TestAvailableOptionGroups_FastModeOn(t *testing.T) {
	t.Parallel()

	a := &Agent{
		fastMode:       "on",
		alwaysThinking: "on",
	}
	groups := a.OptionGroups()

	fastGroup := optionids.GroupByID(groups, OptionFastMode)
	require.NotNil(t, fastGroup, "fast mode group should always be present")
	assert.Len(t, fastGroup.Options, 2)

	// The current selection is "on"; the factory default is always "off".
	assert.Equal(t, "on", fastGroup.GetCurrentValue())
	assert.Equal(t, "off", fastGroup.GetDefaultValue())
}

func TestAvailableOptionGroups_FastModeDefaultsToOff(t *testing.T) {
	t.Parallel()

	a := &Agent{
		alwaysThinking: "on",
	}
	groups := a.OptionGroups()

	fastGroup := optionids.GroupByID(groups, OptionFastMode)
	require.NotNil(t, fastGroup, "fast mode group should always be present")
	assert.Equal(t, "off", fastGroup.GetDefaultValue(), "off should be the default")
}

func TestAvailableOptionGroups_AlwaysIncludesThinking(t *testing.T) {
	t.Parallel()

	a := &Agent{
		alwaysThinking: AlwaysThinkingOff,
	}
	groups := a.OptionGroups()

	thinkingGroup := optionids.GroupByID(groups, OptionAlwaysThinking)
	require.NotNil(t, thinkingGroup, "thinking group should always be present")
	// The current selection is "off"; the factory default is always "on".
	assert.Equal(t, AlwaysThinkingOff, thinkingGroup.GetCurrentValue())
	assert.Equal(t, AlwaysThinkingOn, thinkingGroup.GetDefaultValue())
}

// The enabled label follows the native picker: "On" for Haiku and "Adaptive" otherwise.
// The option ID stays "on" for all models.
func TestAvailableOptionGroups_ThinkingLabelsByModel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		model    string
		wantName string
		current  string // initial a.alwaysThinking
	}{
		{"opus", "Adaptive", AlwaysThinkingOn},
		{"opus[1m]", "Adaptive", AlwaysThinkingOn},
		{"sonnet", "Adaptive", AlwaysThinkingOn},
		{"sonnet[1m]", "Adaptive", AlwaysThinkingOff},
		{"haiku", "On", AlwaysThinkingOn},
		{"haiku", "On", AlwaysThinkingOff},
		{"", "Adaptive", AlwaysThinkingOn},
		{"unknown-future-model", "Adaptive", AlwaysThinkingOn},
	}
	for _, tc := range cases {
		t.Run(tc.model+"/"+tc.current, func(t *testing.T) {
			a := &Agent{model: tc.model, alwaysThinking: tc.current}
			groups := a.OptionGroups()

			g := optionids.GroupByID(groups, OptionAlwaysThinking)
			require.NotNil(t, g)
			require.Len(t, g.Options, 2, "thinking group has exactly two options (enabled + off)")

			enabled := g.Options[0]
			off := g.Options[1]
			assert.Equal(t, AlwaysThinkingOn, enabled.Id, "enabled option ID is always 'on'")
			assert.Equal(t, tc.wantName, enabled.Name, "enabled option name varies by model")
			assert.Equal(t, AlwaysThinkingOff, off.Id)
			assert.Equal(t, "Off", off.Name)
			// The factory default is always the enabled option; the current selection
			// reflects the agent's alwaysThinking state.
			assert.Equal(t, AlwaysThinkingOn, g.GetDefaultValue(), "'on' is always the default")
			assert.Equal(t, tc.current, g.GetCurrentValue(), "current value tracks alwaysThinking")
		})
	}
}

// Each model option carries its model-dependent groups (effort + extended
// thinking) in SubGroups, so the frontend can rebuild them the instant the
// model selection changes -- without waiting for the relaunch a model switch
// triggers. The carried groups are model-specific: the effort-capable models
// offer xhigh/ultracode and an "Adaptive" thinking label, while Haiku has no
// effort group at all and an "On" thinking label.
//
// Sonnet used to be the "drops xhigh" case here. It no longer is: the CLI
// reports xhigh for every effort-capable model, and this catalog is the
// FALLBACK the live report replaces, so declaring otherwise made the effort
// menu grow a tier the first time any settings change swapped one for the
// other. The per-model narrowing itself is still covered -- by Haiku here, and
// against synthetic level sets in agent_test.go's convertClaudeModels cases.
func TestOptionGroups_ModelOptionsCarrySubGroups(t *testing.T) {
	t.Parallel()

	a := &Agent{model: "sonnet", alwaysThinking: AlwaysThinkingOn}
	groups := a.OptionGroups()
	modelGroup := optionids.GroupByID(groups, agent.OptionIDModel)
	require.NotNil(t, modelGroup)

	subGroup := func(modelID, groupID string) *leapmuxv1.AvailableOptionGroup {
		for _, o := range modelGroup.GetOptions() {
			if o.GetId() == modelID {
				return optionids.GroupByID(o.GetSubGroups(), groupID)
			}
		}
		return nil
	}
	effortIDs := func(g *leapmuxv1.AvailableOptionGroup) []string {
		ids := make([]string, 0, len(g.GetOptions()))
		for _, o := range g.GetOptions() {
			ids = append(ids, o.GetId())
		}
		return ids
	}

	// Opus[1m]: effort offers xhigh + ultracode and defaults to xhigh; thinking
	// enabled label is "Adaptive".
	opusEffort := subGroup("opus[1m]", agent.OptionIDEffort)
	require.NotNil(t, opusEffort)
	assert.Contains(t, effortIDs(opusEffort), agent.EffortXHigh)
	assert.Contains(t, effortIDs(opusEffort), EffortUltracode)
	assert.Equal(t, agent.EffortXHigh, opusEffort.GetDefaultValue())
	opusThinking := subGroup("opus[1m]", OptionAlwaysThinking)
	require.NotNil(t, opusThinking)
	assert.Equal(t, "Adaptive", opusThinking.GetOptions()[0].GetName())

	// Sonnet: same tiers as Opus, matching what the CLI reports for it.
	sonnetEffort := subGroup("sonnet", agent.OptionIDEffort)
	require.NotNil(t, sonnetEffort)
	assert.Contains(t, effortIDs(sonnetEffort), agent.EffortXHigh)
	assert.Contains(t, effortIDs(sonnetEffort), "max")
	assert.Equal(t, agent.EffortXHigh, sonnetEffort.GetDefaultValue())

	// Haiku: no effort group at all; thinking enabled label is "On".
	assert.Nil(t, subGroup("haiku", agent.OptionIDEffort), "Haiku has no effort group")
	haikuThinking := subGroup("haiku", OptionAlwaysThinking)
	require.NotNil(t, haikuThinking)
	assert.Equal(t, "On", haikuThinking.GetOptions()[0].GetName())
}

func TestModelUsesAdaptiveThinkingLabel(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		"claude-haiku-4-5-20251001": false,
		"opus":                      true,
		"opus[1m]":                  true,
		"sonnet":                    true,
		"sonnet[1m]":                true,
		"haiku":                     false,
		"":                          true, // unknown → default-on
		"unknown-future-model":      true,
	}
	for model, want := range cases {
		t.Run(model, func(t *testing.T) {
			assert.Equal(t, want, modelUsesAdaptiveThinkingLabel(model))
		})
	}
}

func TestSettledClaudeModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ requested, applied, want string }{
		{"default", "claude-opus-4-8", "opus[1m]"},
		{"sonnet", "claude-sonnet-5-6", "sonnet"},
		{"claude-sonnet-4-6", "sonnet", "claude-sonnet-4-6"},
		{"claude-sonnet-4-6", "claude-sonnet-5-6", "claude-sonnet-5-6"},
		{"claude-opus-4-7[1m]", "claude-opus-4-7[1m]", "claude-opus-4-7[1m]"},
		{"claude-3-5-haiku-20241022", "claude-3-5-haiku-20241022", "claude-3-5-haiku-20241022"},
		{"private-deployment", "private-deployment", "private-deployment"},
	} {
		assert.Equal(t, tc.want, settledClaudeModel(tc.requested, tc.applied), "%s reported as %s", tc.requested, tc.applied)
	}
}

func TestNormalizeClaudeCodeModel(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		// Short aliases pass through.
		"opus[1m]":   "opus[1m]",
		"sonnet":     "sonnet",
		"sonnet[1m]": "sonnet[1m]",
		"haiku":      "haiku",
		// Opus is 1M-only now: every spelling (bare legacy "opus", fully-qualified,
		// already-"[1m]", or a "[1m-beta]"-style decoration) canonicalizes to the
		// single "opus[1m]" catalog alias, so a running Opus never splits into opus
		// vs opus[1m].
		"opus":          "opus[1m]",
		"opus[1m-beta]": "opus[1m]",
		// The Opus collapse is unconditional: it discards ANY bracket suffix (not just
		// a 1M marker) and re-stamps "[1m]", unlike sonnet/haiku which preserve theirs.
		"opus[foo]":           "opus[1m]",
		"claude-opus-4-8":     "opus[1m]",
		"claude-opus-4-8[1m]": "opus[1m]",
		"claude-opus-4-7":     "opus[1m]",
		"claude-opus-4-7[1m]": "opus[1m]",
		"claude-opus-4-6":     "opus[1m]",
		"claude-opus-4-6[1m]": "opus[1m]",
		// Fully-qualified IDs Claude Code returns from get_settings.
		"claude-sonnet-4-6":          "sonnet",
		"claude-sonnet-4-6[1m]":      "sonnet[1m]",
		"claude-haiku-4-5-20251001":  "haiku",
		"claude-haiku-4-5":           "haiku",
		"claude-sonnet-4-5-20240101": "sonnet",
		// Fable is 1M-only: every spelling canonicalizes to "fable[1m]" (the static
		// catalog id and what the live CLI reports), so a bare "fable" or a
		// fully-qualified value never splits from the running model.
		"fable":              "fable[1m]",
		"fable[1m]":          "fable[1m]",
		"claude-fable-5":     "fable[1m]",
		"claude-fable-5[1m]": "fable[1m]",
		"FABLE":              "fable[1m]",
		// Version-first ids (numeric tokens leading the family): the family alias is
		// found by skipping the leading version tokens, where a from-position-0 alpha
		// scan would return "" and leak the raw id.
		"claude-3-5-sonnet":         "sonnet",
		"claude-3-5-haiku-20241022": "haiku",
		"3-7-sonnet":                "sonnet",
		// Mixed-case CLI values collapse to the lowercase alias space (S3), so a
		// running model still matches its own (lowercase) catalog entry.
		"OPUS[1M]":          "opus[1m]",
		"Claude-Sonnet-4-6": "sonnet",
		"Opus":              "opus[1m]",
		// Degenerate input.
		"":              "",
		"unknown-thing": "unknown",
	}
	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			assert.Equal(t, want, normalizeClaudeCodeModel(in))
		})
	}
}

// TestStartClaudeCode_NormalizesLaunchModel verifies the launch path canonicalizes a
// stored/legacy model id into the normalized alias space at construction -- a bare
// legacy "opus" becomes "opus[1m]" before a.model is ever read, not only after the
// first get_settings refresh. The same normalized value also feeds the --model arg
// (both come from launchModel). StartOverCommand mirrors Start's a.model
// initialization, so this also guards that the mock and production stay in sync.
func TestStartClaudeCode_NormalizesLaunchModel(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1"},
		agent.Options{
			AgentID:    "test-launch-model",
			Options:    map[string]string{agent.OptionIDModel: "opus"},
			WorkingDir: t.TempDir(),
			APITimeout: 5 * time.Second,
		},
		agent.NewProviderServices(sink))
	require.NoError(t, err)
	// Join the output-reader goroutine before reading a.model so the read can't race a
	// settings refresh; the control responder pushes nothing unsolicited, so a.model
	// stays at its construction value.
	stopTestAgent(a)

	assert.Equal(t, "opus[1m]", a.model,
		`launch canonicalizes a legacy bare "opus" to "opus[1m]" at construction`)
}

func TestFlagSettingThinking(t *testing.T) {
	t.Parallel()

	assert.Equal(t, false, flagSettingThinking(AlwaysThinkingOff))
	assert.Nil(t, flagSettingThinking(AlwaysThinkingOn), "on → nil (lets Claude Code default-on kick in)")
	assert.Nil(t, flagSettingThinking(""), "empty → nil")
	assert.Nil(t, flagSettingThinking("anything-else"), "unknown → nil")
}

func TestSessionThinkingTokens(t *testing.T) {
	t.Parallel()

	off := sessionThinkingTokens(AlwaysThinkingOff)
	require.NotNil(t, off, "off sends an explicit token budget")
	assert.Equal(t, 0, *off, "a zero budget disables the session's thinking")
	assert.Nil(t, sessionThinkingTokens(AlwaysThinkingOn), "on returns the session to the default")
	assert.Nil(t, sessionThinkingTokens(""), "an empty value returns the session to the default")
	assert.Nil(t, sessionThinkingTokens("anything-else"), "an unknown value returns the session to the default")
}

// TestSendSetMaxThinkingTokens_SendsAnExplicitNull: Claude Code reads an ABSENT
// max_thinking_tokens as "keep the current configuration", so the "on" request
// must carry the field as null. The mock applies exactly that rule, and records
// the result: an absent field would leave the session disabled.
func TestSendSetMaxThinkingTokens_SendsAnExplicitNull(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "thinking.txt")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_THINKING="+recordPath)
	defer stopTestAgent(a)

	disabled := 0
	require.NoError(t, a.sendSetMaxThinkingTokens(a.Context(), &disabled, a.APITimeout()))
	require.Equal(t, "disabled", readRecordedSessionThinking(t, recordPath))
	require.NoError(t, a.sendSetMaxThinkingTokens(a.Context(), nil, a.APITimeout()))
	assert.Equal(t, "adaptive", readRecordedSessionThinking(t, recordPath))
}

// --- Unit tests for CurrentSettings ---

func TestCurrentSettings_IncludesExtraSettings(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process:                 providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test"}),
		model:                   "sonnet",
		chosenEffort:            "low",
		confirmedPermissionMode: "default",
		availableOutputStyles:   []string{"default", "Explanatory"},
		outputStyle:             "Explanatory",
		fastMode:                "on",
		alwaysThinking:          "off",
	}
	opts := agent.CurrentOptions(a.OptionGroups())
	assert.Equal(t, "sonnet", opts[agent.OptionIDModel])
	assert.Equal(t, "low", opts[agent.OptionIDEffort])
	assert.Equal(t, "Explanatory", opts[OptionOutputStyle])
	assert.Equal(t, "on", opts[OptionFastMode])
	assert.Equal(t, "off", opts[OptionAlwaysThinking])
}

func TestRefreshSettingsFromAgent_DoesNotReportPermissionMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1"},
		agent.Options{
			AgentID:    "test-refresh",
			Options:    map[string]string{agent.OptionIDModel: "opus[1m]"},
			WorkingDir: t.TempDir(),
			APITimeout: 5 * time.Second,
		},
		agent.NewProviderServices(sink))
	require.NoError(t, err)
	defer stopTestAgent(a)

	a.confirmedPermissionMode = contracts.ClaudeModeDefault
	a.refreshSettingsFromAgent(5*time.Second, "")

	require.Equal(t, 1, sink.SettingsRefreshCount())
	refresh := sink.LastSettingsRefresh()
	assert.Empty(t, refresh.PermissionMode, "Claude get_settings does not report permission mode")
}

// --- Unit tests for UpdateSettings logic (no-op / validation) ---

func TestUpdateSettings_NothingChanged(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionOutputStyle:    a.outputStyle,
		OptionFastMode:       a.fastMode,
		OptionAlwaysThinking: a.alwaysThinking,
	})
	assert.True(t, result.AppliedLive, "should return true when nothing changed")
}

func TestUpdateSettings_OutputStyleInvalid(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.availableOutputStyles = []string{"default", "Explanatory"}
	a.outputStyle = "default"

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionOutputStyle:    "NonExistent",
	})
	assert.False(t, result.AppliedLive, "should return false for invalid output style")
	assert.Equal(t, "default", a.outputStyle, "output style should not change")
}

func TestUpdateSettings_ModelChange(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "sonnet",
		agent.OptionIDEffort: a.chosenEffort,
	})
	assert.True(t, result.AppliedLive, "should return true for model change via apply_flag_settings")
	assert.Equal(t, "sonnet", a.model, "model should be updated from get_settings response")
}

// modelSwitchFlags runs one UpdateSettings against a mock CLI whose unpinned effort follows the
// model (see GO_HELPER_MODEL_DEFAULT_EFFORT), and returns the agent, the result, and the
// apply_flag_settings payloads that the CLI received. The agent starts on opus[1m] with the chosen
// effort chosen, which the session of the mock does not pin.
func modelSwitchFlags(t *testing.T, chosen string, options map[string]string, mutate func(*Agent)) (*Agent, agent.SettingsApplyResult, []map[string]any) {
	t.Helper()
	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	a := newTestAgentWithControlProtocolEnv(t,
		"GO_HELPER_RECORD_REQUESTS="+recordPath,
		"GO_HELPER_MODEL_DEFAULT_EFFORT=opus[1m]=xhigh,sonnet=low")
	t.Cleanup(func() { stopTestAgent(a) })
	a.chosenEffort = chosen
	if mutate != nil {
		mutate(a)
	}
	result := a.UpdateSettings(options)
	return a, result, readRecordedFlagSettings(t, recordPath)
}

// TestUpdateSettings_ModelSwitchKeepsTheHeldEffort is the regression guard for the Opus-to-Sonnet
// switch of a session that holds a chosen effort that the CLI does not pin, as after a launch on the
// account-default model, which states no --effort. The CLI reports the default effort of its current
// model for such a session, so it keeps no xhigh to carry across. The worker keeps the chosen effort
// because Sonnet offers it, so the request carries xhigh next to the model. A request that carried
// only the model left the CLI on Sonnet's own default, and the readback then replaced the kept xhigh
// with that default.
func TestUpdateSettings_ModelSwitchKeepsTheHeldEffort(t *testing.T) {
	t.Parallel()

	a, result, sent := modelSwitchFlags(t, agent.EffortXHigh,
		map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: agent.EffortXHigh}, nil)

	require.True(t, result.AppliedLive)
	assert.Equal(t, "sonnet", a.model)
	assert.Equal(t, agent.EffortXHigh, a.chosenEffort, "the CLI runs the held effort on the new model")
	require.NotNil(t, result.Settlements[agent.OptionIDEffort].Value)
	assert.Equal(t, agent.EffortXHigh, *result.Settlements[agent.OptionIDEffort].Value, "the confirmed effort is the kept one")
	require.Len(t, sent, 1, "the model and the effort travel in one request")
	assert.Equal(t, "sonnet", sent[0]["model"])
	assert.Equal(t, agent.EffortXHigh, sent[0]["effortLevel"], "the kept effort is pinned for the session")
	assert.NotContains(t, sent[0], "ultracode", "a plain level has no ultracode key")
}

// TestUpdateSettings_ModelSwitchKeepsUltracode pins the same rule for Ultracode, which the CLI
// models as a pinned xhigh plus the ultracode boolean.
func TestUpdateSettings_ModelSwitchKeepsUltracode(t *testing.T) {
	t.Parallel()

	_, result, sent := modelSwitchFlags(t, EffortUltracode,
		map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: EffortUltracode}, nil)

	require.True(t, result.AppliedLive)
	require.Len(t, sent, 1)
	assert.Equal(t, "sonnet", sent[0]["model"])
	assert.Equal(t, agent.EffortXHigh, sent[0]["effortLevel"])
	assert.Equal(t, true, sent[0]["ultracode"])
}

// TestUpdateSettings_ModelSwitchPinsNoEffortWithoutAConcreteHeldEffort covers the cases in which
// there is nothing to pin: an automatic effort leaves the choice to the CLI, a request without an
// effort states none, an unchanged model changes nothing, and a session that hides the model and
// effort controls takes no effort push.
func TestUpdateSettings_ModelSwitchPinsNoEffortWithoutAConcreteHeldEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		held    string
		options map[string]string
		mutate  func(*Agent)
	}{
		{
			name:    "an automatic effort",
			held:    agent.EffortAuto,
			options: map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: agent.EffortAuto},
		},
		{
			name:    "a request without an effort",
			held:    agent.EffortXHigh,
			options: map[string]string{agent.OptionIDModel: "sonnet"},
		},
		{
			name:    "an unchanged model",
			held:    agent.EffortXHigh,
			options: map[string]string{agent.OptionIDModel: "opus[1m]", agent.OptionIDEffort: agent.EffortXHigh, OptionFastMode: FastModeOn},
		},
		{
			name:    "a session that hides the model and effort controls",
			held:    agent.EffortXHigh,
			options: map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: agent.EffortXHigh},
			mutate:  func(a *Agent) { a.thirdPartyFromSettings = true },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, result, sent := modelSwitchFlags(t, tc.held, tc.options, tc.mutate)

			require.True(t, result.AppliedLive)
			for _, settings := range sent {
				assert.NotContains(t, settings, "effortLevel")
				assert.NotContains(t, settings, "ultracode")
			}
		})
	}
}

func TestUpdateSettings_FlagReadbackFailureIsUnresolved(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_INVALID_GET_SETTINGS=1")
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{OptionOutputStyle: "Explanatory"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[OptionOutputStyle].State)
}

func TestUpdateSettings_MissingReadbackFieldIsUnresolved(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_PARTIAL_GET_SETTINGS=1")
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{OptionOutputStyle: "Explanatory"})
	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[OptionOutputStyle].State)
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDModel].State)
}

// TestUpdateSettings_RespelledModelSendsNoModelFlag is the regression guard for C4.1: a model
// re-spelled into the same normalized id (a CLI alias like "OPUS[1M]" vs the running "opus[1m]")
// is recognized as unchanged, so UpdateSettings sends no redundant "model" flag. A fast-mode
// toggle rides along so an apply_flag_settings IS sent -- it must carry fastMode but NOT model.
func TestUpdateSettings_RespelledModelSendsNoModelFlag(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_REQUESTS="+recordPath)
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel: "OPUS[1M]", // normalizes to the running "opus[1m]" -- not a real change
		OptionFastMode:      FastModeOn, // a real change, so an apply_flag_settings is sent
	})
	require.True(t, result.AppliedLive)

	sent := readRecordedFlagSettings(t, recordPath)
	require.NotEmpty(t, sent, "the fast-mode change must trigger an apply_flag_settings")
	for _, settings := range sent {
		assert.NotContains(t, settings, "model",
			"a re-spelled-but-identical model must not send a redundant model flag")
		assert.Contains(t, settings, OptionFastMode, "the real fast-mode change is sent")
	}
}

// readRecordedFlagSettings reads the apply_flag_settings settings maps the mock recorded
// (one JSON object per line), or nil when the file was never written (no apply was sent).
func readRecordedFlagSettings(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m))
		out = append(out, m)
	}
	return out
}

func TestUpdateSettings_EffortChange(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: "low",
	})
	assert.True(t, result.AppliedLive, "should return true for effort change")
	assert.Equal(t, "low", a.chosenEffort, "effort should be updated from get_settings response")
}

func TestUpdateSettings_PermissionModeChange(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.confirmedPermissionMode = contracts.ClaudeModeDefault

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
	})
	assert.True(t, result.AppliedLive, "should return true for permission mode change")
	assert.Equal(t, contracts.ClaudeModePlan, a.confirmedPermissionMode)
}

func TestUpdateSettings_ConfirmedPermissionSupersedesDeferredRequest(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)
	a.confirmedPermissionMode = contracts.ClaudeModeDefault
	a.permissionModeChange = &permissionModeChange{requestID: "older-request", requested: a.confirmedPermissionMode, deferred: true}

	result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan})

	require.True(t, result.AppliedLive)
	assert.Nil(t, a.permissionModeChange)
	assert.Equal(t, agent.OptionSettlementConfirmed, result.Settlements[agent.OptionIDPermissionMode].State)
}

// TestUpdateSettings_AutoSwitchClearsStaleAutoModeAvailable guards the [C8] state-accuracy fix on
// the live path: a successful live switch to "auto" proves the session can enter it, so it clears a
// stale autoModeAvailable=false (left by a transient startup probe failure) -- otherwise OptionGroups
// would keep filtering "auto" out of the picker even though the session is running it.
func TestUpdateSettings_AutoSwitchClearsStaleAutoModeAvailable(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.autoModeAvailable = false // a transient startup probe failure left this stale
	a.confirmedPermissionMode = contracts.ClaudeModeDefault

	result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModeAuto})
	require.True(t, result.AppliedLive, "a live permission-mode switch should not request a restart")
	assert.Equal(t, contracts.ClaudeModeAuto, a.confirmedPermissionMode)
	assert.True(t, a.autoModeAvailable,
		"a successful live switch to auto clears the stale autoModeAvailable=false so the picker offers auto again")
}

// newTestAgentWithDeferredPermissionMode accepts control writes without sending a reply.
func newTestAgentWithDeferredPermissionMode(t *testing.T, clock quartz.Clock) *Agent {
	t.Helper()
	return &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID: "test-ctrl-deferred", Ctx: t.Context(), Clock: clock, Stdin: &agenttest.Stdin{}, APITimeout: time.Minute,
		}),
		sink:                    agenttest.Nop(),
		confirmedPermissionMode: contracts.ClaudeModeDefault,
	}
}

// TestUpdateSettings_PermissionModeDeferredAck verifies the S4 behavior: a
// set_permission_mode whose ack the CLI defers (a turn is in progress) is treated as
// accepted-pending, NOT a failure. UpdateSettings returns true (so the caller persists the
// change and does NOT restart -- which would abort the turn) and records the requested mode
// optimistically; the deferred control_response later reconciles the confirmed value
// (see TestClaudeHandleControlResponse_DeferredModeReconcilesInMemory).
func TestUpdateSettings_PermissionModeDeferredAck(t *testing.T) {
	t.Parallel()

	clock := testutil.NewQuartzMock(t)
	a := newTestAgentWithDeferredPermissionMode(t, clock)
	trap := clock.Trap().NewTimer(providerkit.AwaitResponseTimerTag)
	defer trap.Close()
	results := make(chan agent.SettingsApplyResult, 1)
	go func() {
		results <- a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan})
	}()
	wait := testutil.WaitForTimer(t, testutil.DeadlineContext(t), trap)
	clock.Advance(wait).MustWait(testutil.DeadlineContext(t))
	result := <-results
	assert.True(t, result.AppliedLive, "a deferred set_permission_mode ack must not request a restart")
	assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[agent.OptionIDPermissionMode].State,
		"a deferred acknowledgement must not claim that the provider confirmed the mode")
	assert.Equal(t, contracts.ClaudeModePlan, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDPermissionMode],
		"the pending request supplies the displayed mode")
	assert.Equal(t, contracts.ClaudeModeDefault, a.confirmedPermissionMode,
		"the pending request retains the last native confirmation")
	requestID := a.permissionModeChange.requestID
	a.HandleOutput([]byte(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"mode":"plan"}}}`, requestID)))
	assert.Equal(t, contracts.ClaudeModePlan, a.confirmedPermissionMode)
	assert.Nil(t, a.permissionModeChange)
}

type readyControlClock struct {
	quartz.Clock
	timer   *quartz.Timer
	onTimer func()
}

func (c readyControlClock) NewTimer(time.Duration, ...string) *quartz.Timer {
	c.onTimer()
	return c.timer
}

func TestSendControlAndWait_AReplyAtTheDeadlineCounts(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	timer := clock.NewTimer(time.Minute)
	clock.Advance(time.Minute).MustWait(testutil.DeadlineContext(t))
	var a *Agent
	a = newTestAgentWithDeferredPermissionMode(t, readyControlClock{Clock: clock, timer: timer, onTimer: func() {
		assert.True(t, a.handlePendingControlResponse(providerkit.ParseLine([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"deadline","response":{"mode":"plan"}}}`))))
	}})
	result, err := a.sendControlAndWaitWithID(t.Context(), "deadline", `{"subtype":"set_permission_mode","mode":"plan"}`, time.Nanosecond)
	require.NoError(t, err)
	assert.True(t, result.Success)
	assert.Equal(t, "plan", result.Mode)
}

func TestSendControlAndWait_EndsOnTheCallerContext(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	a := newTestAgentWithDeferredPermissionMode(t, clock)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := a.sendControlAndWait(ctx, `{"subtype":"initialize"}`, time.Minute)
	assert.ErrorIs(t, err, context.Canceled)
	assert.NoError(t, a.Context().Err())
}

// TestClaudeHandleControlResponse_DeferredModeReconcilesInMemory is the regression guard for
// [S5]: when the CLI's deferred set_permission_mode control_response finally arrives, it
// reconciles BOTH the in-memory confirmed mode (which OptionGroups reads) AND the persisted
// row/broadcast to the mode the CLI actually applied -- not the optimistic value. Without the
// in-memory update the catalog would keep reporting the optimistic mode after the CLI settled
// on a different one.
func TestClaudeHandleControlResponse_DeferredModeReconcilesInMemory(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}
	// The live path recorded "plan" optimistically and remembered the deferred toggle's id.
	a.confirmedPermissionMode = contracts.ClaudeModePlan
	a.permissionModeChange = &permissionModeChange{requestID: "req-1", requested: a.confirmedPermissionMode, deferred: true}

	// The deferred control_response for THAT request: the CLI actually settled on acceptEdits.
	a.claudeCodeHandleControlResponse([]byte(
		`{"type":"control_response","response":{"subtype":"success","request_id":"req-1","response":{"mode":"acceptEdits"}}}`))

	assert.Equal(t, contracts.ClaudeModeAcceptEdits, a.confirmedPermissionMode,
		"the in-memory confirmed mode is reconciled to the CLI's applied mode")
	require.Equal(t, []string{contracts.ClaudeModeAcceptEdits}, sink.PermissionModes(),
		"the persisted row + broadcast are reconciled to the applied mode too")
	assert.Nil(t, a.permissionModeChange, "the consumed deferred request is cleared")
}

// TestClaudeHandleControlResponse_IgnoresUncorrelatedMode is the regression guard for the
// request_id correlation [S8]: a mode-bearing control_response whose request_id does NOT match
// the awaited deferred toggle -- a stale/duplicate ack, an earlier (superseded) toggle's ack,
// or any other mode-carrying response -- must NOT clobber the confirmed mode.
func TestClaudeHandleControlResponse_IgnoresUncorrelatedMode(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}
	a.confirmedPermissionMode = contracts.ClaudeModePlan
	a.permissionModeChange = &permissionModeChange{requestID: "req-current", requested: a.confirmedPermissionMode, deferred: true}

	// A stale ack for a different (already-superseded) request.
	a.claudeCodeHandleControlResponse([]byte(
		`{"type":"control_response","response":{"subtype":"success","request_id":"req-stale","response":{"mode":"default"}}}`))

	assert.Equal(t, contracts.ClaudeModePlan, a.confirmedPermissionMode,
		"an uncorrelated ack must not clobber the confirmed mode")
	assert.Empty(t, sink.PermissionModes(), "no broadcast for an uncorrelated ack")
	require.NotNil(t, a.permissionModeChange)
	assert.Equal(t, "req-current", a.permissionModeChange.requestID,
		"the awaited deferred id is left pending")
}

// TestClaudeHandleControlResponse_DeferredAutoClearsStaleAutoModeAvailable guards the [C8] state-
// accuracy fix on the deferred-ack path: when the CLI's deferred set_permission_mode ack confirms
// "auto", it proves the session can enter it, so a stale autoModeAvailable=false (left by a transient
// startup probe failure) is cleared -- mirroring the live path -- so OptionGroups offers auto again.
func TestClaudeHandleControlResponse_DeferredAutoClearsStaleAutoModeAvailable(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink)}
	a.autoModeAvailable = false // a transient startup probe failure left this stale
	a.confirmedPermissionMode = contracts.ClaudeModeAuto
	a.permissionModeChange = &permissionModeChange{requestID: "req-auto", requested: a.confirmedPermissionMode, deferred: true}

	a.claudeCodeHandleControlResponse([]byte(
		`{"type":"control_response","response":{"subtype":"success","request_id":"req-auto","response":{"mode":"auto"}}}`))

	assert.Equal(t, contracts.ClaudeModeAuto, a.confirmedPermissionMode)
	assert.True(t, a.autoModeAvailable,
		"a deferred ack confirming auto clears the stale autoModeAvailable=false")
	assert.Nil(t, a.permissionModeChange, "the consumed deferred request is cleared")
}

// TestUpdateSettings_PermissionModeGenuineError verifies that a genuine (non-timeout)
// set_permission_mode rejection is still treated as a failure: UpdateSettings returns false
// (requesting a restart) and leaves the confirmed mode unchanged -- the deferred-ack path is
// scoped to timeouts only.
func TestUpdateSettings_PermissionModeGenuineError(t *testing.T) {
	t.Parallel()

	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_ERROR_PERMISSION_MODE=1"},
		agent.Options{
			AgentID:    "test-ctrl-err",
			Options:    map[string]string{agent.OptionIDModel: "opus[1m]"},
			WorkingDir: t.TempDir(),
			APITimeout: 2 * time.Second,
		},
		agenttest.Nop())
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.confirmedPermissionMode = contracts.ClaudeModeDefault

	result := a.UpdateSettings(map[string]string{agent.OptionIDPermissionMode: contracts.ClaudeModePlan})
	assert.False(t, result.AppliedLive, "a genuine set_permission_mode error must request a restart")
	assert.Equal(t, contracts.ClaudeModeDefault, a.confirmedPermissionMode,
		"the confirmed mode is unchanged when the change was rejected")
}

// TestUpdateSettings_CombinedChangePermissionFailureDefersBroadcast guards S5: when a combined
// model+permission-mode change applies the model live (apply_flag_settings lands) but the
// permission-mode apply is then rejected, UpdateSettings must signal a restart WITHOUT first
// reading back / broadcasting the half-applied model. refreshSettingsFromAgent is deferred until
// every live apply succeeds, so no settings_changed for the model fires (and a.model is not folded
// to the new value) before the restart applies the full requested settings atomically.
func TestUpdateSettings_CombinedChangePermissionFailureDefersBroadcast(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_ERROR_PERMISSION_MODE=1"},
		agent.Options{
			AgentID:    "test-combined-fail",
			Options:    map[string]string{agent.OptionIDModel: "opus[1m]"},
			WorkingDir: t.TempDir(),
			APITimeout: 2 * time.Second,
		},
		agent.NewProviderServices(sink))
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.model = "opus[1m]"
	a.confirmedPermissionMode = contracts.ClaudeModeDefault

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:          "sonnet",
		agent.OptionIDPermissionMode: contracts.ClaudeModePlan,
	})
	assert.False(t, result.AppliedLive, "a combined change whose permission-mode apply fails must request a restart")
	assert.Equal(t, 0, sink.SettingsRefreshCount(),
		"the half-applied model must NOT be read back/broadcast when a later axis fails")
	assert.Equal(t, "opus[1m]", a.model,
		"a.model stays at its pre-change value (the refresh is deferred) until the restart applies it")
	assert.Equal(t, contracts.ClaudeModeDefault, a.confirmedPermissionMode,
		"the rejected permission mode is unchanged")
}

// The settings files of the mock CLI in the automatic-effort tests below set
// effortLevel to xhigh, and the models default to other levels. A session that
// runs xhigh therefore runs the settings level, not its automatic effort.
const (
	autoEffortSettingsEnv      = "GO_HELPER_SETTINGS_EFFORT=" + agent.EffortXHigh
	autoEffortModelDefaultsEnv = "GO_HELPER_MODEL_DEFAULT_EFFORT=opus[1m]=medium,sonnet=low"
)

// sessionEffort returns the effort that the session of the mock CLI runs, as
// get_settings reports it. The readback of the Agent does not show it for an
// automatic effort, because the Agent then keeps EffortAuto.
func sessionEffort(t *testing.T, a *Agent) string {
	t.Helper()
	resp, err := a.sendControlAndWait(context.Background(), `{"subtype":"get_settings"}`, 5*time.Second)
	require.NoError(t, err)
	var settings struct {
		Applied struct {
			Effort string `json:"effort"`
		} `json:"applied"`
	}
	require.NoError(t, json.Unmarshal(resp.RawResponse, &settings))
	return settings.Applied.Effort
}

// confirmedEffort returns the effort that a settings result confirms, or fails the
// test when the result leaves the effort unconfirmed.
func confirmedEffort(t *testing.T, result agent.SettingsApplyResult) string {
	t.Helper()
	settlement := result.Settlements[agent.OptionIDEffort]
	require.Equal(t, agent.OptionSettlementConfirmed, settlement.State)
	require.NotNil(t, settlement.Value)
	return *settlement.Value
}

// TestUpdateSettings_AutoSelectsTheBuiltInAutomaticEffortLive is the regression
// guard for the switch to Auto. The switch used to restart the agent without
// --effort, and Claude Code then ran the effortLevel of its settings files. The
// startup readback stored that level, so the selector left Auto. An effortLevel
// of null selects the CLI's built-in automatic effort live instead.
func TestUpdateSettings_AutoSelectsTheBuiltInAutomaticEffortLive(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_REQUESTS="+recordPath, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	defer stopTestAgent(a)
	require.Equal(t, agent.EffortHigh, a.chosenEffort, "precondition")

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive, "the CLI enters its automatic effort without a restart")
	assert.Equal(t, agent.EffortAuto, a.chosenEffort, "the readback keeps Auto")
	assert.Equal(t, agent.EffortAuto, confirmedEffort(t, result))
	requireChosenEffortReported(t, a, agent.EffortAuto)
	assert.Equal(t, "medium", sessionEffort(t, a), "the session runs the default of its model, not the settings level")
	sent := readRecordedFlagSettings(t, recordPath)
	require.Len(t, sent, 1)
	assert.Equal(t, map[string]any{"effortLevel": nil, "ultracode": false}, sent[0])
}

// TestUpdateSettings_LevelAfterAutoPinsTheLevel proves that a level chosen after
// Auto leaves the automatic effort: the readback reports the level again.
func TestUpdateSettings_LevelAfterAutoPinsTheLevel(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocolEnv(t, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	defer stopTestAgent(a)
	require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto}).AppliedLive)
	require.Equal(t, agent.EffortAuto, a.chosenEffort, "precondition")

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: "low"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "low", a.chosenEffort)
	assert.Equal(t, "low", confirmedEffort(t, result))
	requireChosenEffortReported(t, a, "low")
	assert.Equal(t, "low", sessionEffort(t, a))
}

// TestUpdateSettings_ModelSwitchKeepsTheAutomaticEffort proves that the automatic
// effort follows the model: the switch pins no level, and the session runs the
// default of the new model while the selector keeps Auto.
func TestUpdateSettings_ModelSwitchKeepsTheAutomaticEffort(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_REQUESTS="+recordPath, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	defer stopTestAgent(a)
	require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto}).AppliedLive)

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "sonnet", agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "sonnet", a.model)
	assert.Equal(t, agent.EffortAuto, a.chosenEffort)
	assert.Equal(t, agent.EffortAuto, confirmedEffort(t, result))
	requireChosenEffortReported(t, a, agent.EffortAuto)
	assert.Equal(t, "low", sessionEffort(t, a), "the session runs the default of the new model")
	sent := readRecordedFlagSettings(t, recordPath)
	require.Len(t, sent, 2)
	assert.Equal(t, "sonnet", sent[1]["model"])
	assert.NotContains(t, sent[1], "effortLevel", "the switch pins no level")
	assert.NotContains(t, sent[1], "ultracode")
}

// TestUpdateSettings_AutoFromUltracodeClearsUltracode proves that the switch from
// Ultracode to Auto clears the ultracode boolean, which the CLI keeps apart from
// the effortLevel.
func TestUpdateSettings_AutoFromUltracodeClearsUltracode(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_REQUESTS="+recordPath, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	defer stopTestAgent(a)
	a.chosenEffort = EffortUltracode

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortAuto, a.chosenEffort)
	sent := readRecordedFlagSettings(t, recordPath)
	require.Len(t, sent, 1)
	assert.Equal(t, map[string]any{"effortLevel": nil, "ultracode": false}, sent[0])
}

// TestUpdateSettings_RefusedAutoRequestsRestart: a CLI that refuses the request
// leaves the session at its old effort, so the caller restarts the agent, as for
// every other refused flag.
func TestUpdateSettings_RefusedAutoRequestsRestart(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_ERROR_APPLY_FLAG_SETTINGS=1")
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})

	assert.False(t, result.AppliedLive)
	assert.Equal(t, agent.EffortHigh, a.chosenEffort, "the effort stays until the restart applies Auto")
}

// startAutoEffortTestAgent runs the startup handshake of a mock CLI whose settings
// files set effortLevel to xhigh. options are the stored options of the agent, and
// env is appended to the environment of the mock. It returns the agent, the sink
// that records the stored readback, and the apply_flag_settings payloads that the
// CLI received.
func startAutoEffortTestAgent(t *testing.T, options map[string]string, env ...string) (*Agent, *refreshRecordingSink, []map[string]any) {
	t.Helper()
	a, sink, recordPath := startMockHandshake(t, options, append([]string{autoEffortSettingsEnv, autoEffortModelDefaultsEnv}, env...)...)
	return a, sink, readRecordedFlagSettings(t, recordPath)
}

// startMockHandshake runs the startup handshake of the mock CLI. options are the
// stored options of the agent, and env is appended to the environment of the mock.
// It returns the agent, the sink, and the file in which the mock records each
// apply_flag_settings payload (see readRecordedFlagSettings).
func startMockHandshake(t *testing.T, options map[string]string, env ...string) (*Agent, *refreshRecordingSink, string) {
	t.Helper()
	recordPath := filepath.Join(t.TempDir(), "flags.jsonl")
	opts := agent.Options{
		AgentID:    "test-startup-auto-effort",
		Options:    options,
		WorkingDir: t.TempDir(),
		APITimeout: 5 * time.Second,
	}
	sink := newRefreshRecordingSink()
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		append([]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_RECORD_REQUESTS=" + recordPath}, env...),
		opts, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { stopTestAgent(a) })
	a.chosenEffort = opts.Effort() // what Start initializes before the handshake
	a.alwaysThinking = AlwaysThinkingOn

	require.NoError(t, a.runStartupHandshake(context.Background(), opts))
	return a, sink, recordPath
}

// refreshRecordingSink records each PersistSettingsRefresh map as the provider
// sent it. agenttest.Sink reads an absent key and an empty value alike, but the
// delta contract treats them apart: an absent key keeps the stored value, and an
// empty value deletes it.
type refreshRecordingSink struct {
	*agenttest.Sink
	mu        sync.Mutex
	refreshes []optionmap.Map
}

func newRefreshRecordingSink() *refreshRecordingSink {
	return &refreshRecordingSink{Sink: &agenttest.Sink{}}
}

func (s *refreshRecordingSink) PersistSettingsRefresh(refresh optionmap.Map) {
	s.mu.Lock()
	s.refreshes = append(s.refreshes, refresh.Clone())
	s.mu.Unlock()
	s.Sink.PersistSettingsRefresh(refresh)
}

// Refreshes returns every map that PersistSettingsRefresh received, oldest first.
func (s *refreshRecordingSink) Refreshes() []optionmap.Map {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.refreshes)
}

// requireUnsetEffortObserved asserts that the agent reports an effort that nobody
// chose: the effort group holds no current value, its observed value is the level
// that runs, and the settings snapshot neither surfaces nor settles an effort.
func requireUnsetEffortObserved(t *testing.T, a *Agent, observed string) {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group, "the model offers an effort group")
	assert.Empty(t, group.GetCurrentValue(), "nobody chose an effort")
	assert.Equal(t, observed, group.GetObservedValue(), "the level that runs is the observed value")
	snapshot := a.SettingsSnapshot()
	assert.NotContains(t, snapshot.SurfacedOptions, agent.OptionIDEffort, "the snapshot surfaces no effort")
	assert.NotContains(t, snapshot.Settlements, agent.OptionIDEffort, "the snapshot settles no effort")
}

// requireChosenEffortReported asserts that the agent reports a chosen effort as the
// current value of the effort group, with no observed value beside it.
func requireChosenEffortReported(t *testing.T, a *Agent, chosen string) {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group, "the model offers an effort group")
	assert.Equal(t, chosen, group.GetCurrentValue())
	assert.Empty(t, group.GetObservedValue(), "a choice has no observed value")
	assert.Equal(t, chosen, a.SettingsSnapshot().SurfacedOptions[agent.OptionIDEffort])
}

// assertNoEffortPersisted asserts that refreshes, which the provider persisted,
// hold no effort key.
func assertNoEffortPersisted(t *testing.T, refreshes []optionmap.Map) {
	t.Helper()
	require.NotEmpty(t, refreshes, "the readback persists the settings")
	for _, refresh := range refreshes {
		assert.NotContains(t, refresh, agent.OptionIDEffort, "a persist map carries no effort that nobody chose")
	}
}

// TestRunStartupHandshake_UnsetEffortIsObservedAndNeverStored is the regression
// guard for an agent that nobody chose an effort for. Its startup readback made the
// effortLevel of the settings files the effort of the agent. The startup handoff
// stored that level, and the next launch stated it with --effort, so the settings
// files never decided the level again. The level is now the observed value only.
func TestRunStartupHandshake_UnsetEffortIsObservedAndNeverStored(t *testing.T) {
	t.Parallel()

	a, sink, sent := startAutoEffortTestAgent(t, map[string]string{agent.OptionIDModel: "opus[1m]"})

	assert.Empty(t, sent, "the handshake states no effort")
	requireUnsetEffortObserved(t, a, agent.EffortXHigh)
	assertNoEffortPersisted(t, sink.Refreshes())
}

// TestUpdateSettings_ModelSwitchOfAnUnsetEffortObservesTheNewModel: a model switch
// of an agent that nobody chose an effort for states no level, so Claude Code
// resolves the level of the new model from its own configuration. The observed value
// follows the new model, and nothing becomes a choice. The switch used to carry the
// stored level of the old model, which pinned it.
func TestUpdateSettings_ModelSwitchOfAnUnsetEffortObservesTheNewModel(t *testing.T) {
	t.Parallel()

	a, sink, recordPath := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, autoEffortModelDefaultsEnv)
	requireUnsetEffortObserved(t, a, "medium")

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "sonnet"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "sonnet", result.SurfacedOptions[agent.OptionIDModel])
	requireUnsetEffortObserved(t, a, "low")
	assert.NotContains(t, result.Settlements, agent.OptionIDEffort)
	sent := readRecordedFlagSettings(t, recordPath)
	require.Len(t, sent, 1)
	assert.Equal(t, "sonnet", sent[0]["model"])
	assert.NotContains(t, sent[0], "effortLevel", "an effort that nobody chose states no level")
	assert.NotContains(t, sent[0], "ultracode")
	assertNoEffortPersisted(t, sink.Refreshes())
}

// TestUpdateSettings_ChoosingTheObservedLevelPinsIt: a level that someone chooses
// is a choice even when the CLI already runs it, so the request pins it, and the
// level becomes the current value that the Worker stores.
func TestUpdateSettings_ChoosingTheObservedLevelPinsIt(t *testing.T) {
	t.Parallel()

	a, sink, recordPath := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	requireUnsetEffortObserved(t, a, agent.EffortXHigh)

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortXHigh})

	require.True(t, result.AppliedLive)
	assert.Equal(t, agent.EffortXHigh, confirmedEffort(t, result))
	requireChosenEffortReported(t, a, agent.EffortXHigh)
	assert.Equal(t, []map[string]any{{"effortLevel": agent.EffortXHigh}}, readRecordedFlagSettings(t, recordPath))
	refreshes := sink.Refreshes()
	assert.Equal(t, agent.EffortXHigh, refreshes[len(refreshes)-1][agent.OptionIDEffort], "the choice is stored")
}

// claudeD1TestModels is the model list of the mock CLI in the D1 tests: Opus offers
// every level, Sonnet offers no level above high, and Haiku offers no effort.
const claudeD1TestModels = `GO_HELPER_MODELS=[` +
	`{"value":"opus[1m]","displayName":"Opus","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
	`{"value":"sonnet","displayName":"Sonnet","supportsEffort":true,"supportedEffortLevels":["low","medium","high"]},` +
	`{"value":"haiku","displayName":"Haiku","supportsEffort":false}]`

// TestUpdateSettings_ModelSwitchDropsAChoiceThatTheNewModelLacks covers D1: the
// Worker clears a chosen effort that the new model does not offer, so the switch
// arrives with no effort. The choice ends, LeapMux states no level of its own, and
// the level that the CLI then runs is the observed value. The readback used to make
// that level the choice again, and the Worker stored it.
func TestUpdateSettings_ModelSwitchDropsAChoiceThatTheNewModelLacks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		chosen string
		model  string
		// effortFlags are the effort keys of the switch. Only the Ultracode
		// boolean, which LeapMux set, is taken back.
		effortFlags map[string]any
		// observed is the level that the CLI runs after the switch, or "" for a
		// model with no effort group.
		observed string
	}{
		{name: "a level", chosen: "max", model: "sonnet", effortFlags: map[string]any{}, observed: agent.EffortHigh},
		{
			name: "ultracode", chosen: EffortUltracode, model: "sonnet",
			effortFlags: map[string]any{"effortLevel": agent.EffortHigh, "ultracode": false},
			observed:    agent.EffortHigh,
		},
		{name: "auto", chosen: agent.EffortAuto, model: "haiku", effortFlags: map[string]any{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, sink, recordPath := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, claudeD1TestModels, autoEffortModelDefaultsEnv)
			require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: tc.chosen}).AppliedLive)
			requireChosenEffortReported(t, a, tc.chosen)
			choiceFlags := len(readRecordedFlagSettings(t, recordPath))

			result := a.UpdateSettings(map[string]string{agent.OptionIDModel: tc.model})

			require.True(t, result.AppliedLive)
			sent := readRecordedFlagSettings(t, recordPath)
			require.Len(t, sent, choiceFlags+1)
			switchFlags := map[string]any{}
			for _, key := range []string{"effortLevel", "ultracode"} {
				if value, ok := sent[choiceFlags][key]; ok {
					switchFlags[key] = value
				}
			}
			assert.Equal(t, tc.effortFlags, switchFlags)
			if tc.observed != "" {
				requireUnsetEffortObserved(t, a, tc.observed)
			}
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			assert.NotContains(t, result.Settlements, agent.OptionIDEffort)
			refreshes := sink.Refreshes()
			assertNoEffortPersisted(t, refreshes[len(refreshes)-1:])
		})
	}
}

// TestUpdateSettings_ModelSwitchToUnconfirmedModelEndsChosenEffort covers D1 when
// the target model is absent from the active catalog (either unknown to both
// catalogs, or dropped from the live catalog). The Worker clears effort when
// ModelEffortKnown is false, so UpdateSettings receives no effort; the provider
// must end chosenEffort too so neither SettingsSnapshot nor refreshSettingsFromAgent
// writes the cleared effort back.
func TestUpdateSettings_ModelSwitchToUnconfirmedModelEndsChosenEffort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		models string
		chosen string
		target string
	}{
		{name: "unknown model with level", models: claudeD1TestModels, chosen: agent.EffortHigh, target: "claude-future-preview"},
		{name: "unknown model with max", models: claudeD1TestModels, chosen: "max", target: "claude-future-preview"},
		{name: "unknown model with ultracode", models: claudeD1TestModels, chosen: EffortUltracode, target: "claude-future-preview"},
		{name: "unknown model with auto", models: claudeD1TestModels, chosen: agent.EffortAuto, target: "claude-future-preview"},
		{
			name: "model omitted from live catalog",
			models: `GO_HELPER_MODELS=[` +
				`{"value":"opus[1m]","displayName":"Opus","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
				`{"value":"haiku","displayName":"Haiku","supportsEffort":false}]`,
			chosen: agent.EffortHigh,
			target: "sonnet",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, sink, _ := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, tc.models, autoEffortModelDefaultsEnv)
			require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: tc.chosen}).AppliedLive)
			requireChosenEffortReported(t, a, tc.chosen)

			result := a.UpdateSettings(map[string]string{agent.OptionIDModel: tc.target})

			require.True(t, result.AppliedLive)
			assert.NotContains(t, result.SurfacedOptions, agent.OptionIDEffort)
			assert.NotContains(t, result.Settlements, agent.OptionIDEffort)
			a.Mu.Lock()
			chosen := a.chosenEffort
			a.Mu.Unlock()
			assert.Empty(t, chosen, "the switch to an unconfirmed model ends the effort choice")
			refreshes := sink.Refreshes()
			assertNoEffortPersisted(t, refreshes[len(refreshes)-1:])
		})
	}

	t.Run("account default model requests restart", func(t *testing.T) {
		t.Parallel()
		a, _, _ := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, claudeD1TestModels, autoEffortModelDefaultsEnv)
		require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortHigh}).AppliedLive)

		result := a.UpdateSettings(map[string]string{agent.OptionIDModel: agent.DefaultModelSentinel})
		assert.False(t, result.AppliedLive, "switching to the account-default model requires a relaunch")
	})
}

// TestUpdateSettings_AnUnsetEffortNeverReportsAuto: after D1 ends a chosen Auto,
// the CLI still runs its automatic effort. A later switch back to a model with an
// effort reports the level that the automatic effort runs as the observed value,
// never Auto, because nobody chose Auto any more.
func TestUpdateSettings_AnUnsetEffortNeverReportsAuto(t *testing.T) {
	t.Parallel()

	a, sink, _ := startMockHandshake(t, map[string]string{agent.OptionIDModel: "opus[1m]"}, claudeD1TestModels, autoEffortSettingsEnv, autoEffortModelDefaultsEnv)
	require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto}).AppliedLive)
	require.True(t, a.UpdateSettings(map[string]string{agent.OptionIDModel: "haiku"}).AppliedLive)

	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "opus[1m]"})

	require.True(t, result.AppliedLive)
	requireUnsetEffortObserved(t, a, "medium")
	refreshes := sink.Refreshes()
	assertNoEffortPersisted(t, refreshes[len(refreshes)-1:])
}

// TestRunStartupHandshake_StoredAutoSelectsTheBuiltInAutomaticEffort is the
// regression guard for a relaunch with Auto stored. A launch without --effort runs
// the effortLevel of the settings files, so the handshake selects the automatic
// effort, and the readback keeps Auto instead of storing the settings level.
func TestRunStartupHandshake_StoredAutoSelectsTheBuiltInAutomaticEffort(t *testing.T) {
	t.Parallel()

	a, sink, sent := startAutoEffortTestAgent(t, map[string]string{agent.OptionIDModel: "opus[1m]", agent.OptionIDEffort: agent.EffortAuto})

	assert.Equal(t, agent.EffortAuto, a.chosenEffort)
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort, "the stored effort stays Auto")
	assert.Equal(t, agent.EffortAuto, confirmedEffort(t, a.SettingsSnapshot()))
	requireChosenEffortReported(t, a, agent.EffortAuto)
	assert.Equal(t, "medium", sessionEffort(t, a), "the session runs the default of its model, not the settings level")
	require.Len(t, sent, 1)
	assert.Equal(t, map[string]any{"effortLevel": nil, "ultracode": false}, sent[0])
}

// TestRunStartupHandshake_RefusedAutoReportsTheRunningLevel: when the CLI refuses
// the automatic effort at startup, the session keeps the settings level, and the
// readback states that level rather than Auto.
func TestRunStartupHandshake_RefusedAutoReportsTheRunningLevel(t *testing.T) {
	t.Parallel()

	a, sink, _ := startAutoEffortTestAgent(t, map[string]string{agent.OptionIDModel: "opus[1m]", agent.OptionIDEffort: agent.EffortAuto},
		"GO_HELPER_ERROR_APPLY_FLAG_SETTINGS=1")

	assert.Equal(t, agent.EffortXHigh, a.chosenEffort)
	assert.Equal(t, agent.EffortXHigh, sink.LastSettingsRefresh().Effort)
	assert.Equal(t, agent.EffortXHigh, sessionEffort(t, a))
}

// TestUpdateSettings_AutoNoOpWhenAlreadyAuto verifies that a redundant
// "auto"→"auto" update doesn't request a restart.
func TestUpdateSettings_AutoNoOpWhenAlreadyAuto(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.chosenEffort = "auto"

	result := a.UpdateSettings(map[string]string{agent.OptionIDEffort: "auto"})
	assert.True(t, result.AppliedLive, "a no-op \"auto\"→\"auto\" should not request a restart")
	assert.Equal(t, "auto", a.chosenEffort)
}

func TestUpdateSettings_OutputStyleChange(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.availableOutputStyles = []string{"default", "Explanatory", "Learning"}

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionOutputStyle:    "Explanatory",
	})
	assert.True(t, result.AppliedLive, "should return true for output style change")
	assert.Equal(t, "Explanatory", a.outputStyle, "output style should be updated")
}

func TestUpdateSettings_FastModeOn(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.fastMode = "off"

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionFastMode:       "on",
	})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "on", a.fastMode)
}

func TestUpdateSettings_AlwaysThinkingOff(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionAlwaysThinking: "off",
	})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "off", a.alwaysThinking)
}

func TestUpdateSettings_FastModeOff(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.fastMode = "on"

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionFastMode:       "off",
	})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, "off", a.fastMode)
}

func TestUpdateSettings_AlwaysThinkingOn(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.alwaysThinking = AlwaysThinkingOff

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  a.model,
		agent.OptionIDEffort: a.chosenEffort,
		OptionAlwaysThinking: AlwaysThinkingOn,
	})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, AlwaysThinkingOn, a.alwaysThinking)
}

// TestUpdateSettings_ToggleRoundTripTracksConfirmedValue is the regression for the
// settings-changed notification baseline desync: each toggle's CONFIRMED value
// (read back from get_settings and persisted) must track the request, even when the
// CLI reports the cleared flag as absent. Before the fix, turning a flag back to its
// default direction (Fast Mode off / Extended Thinking on, both sent as null) left
// the confirmed value stale -- so the persisted baseline diverged from the UI and a
// later toggle silently produced no notification (old==new) or a reversed one.
func TestUpdateSettings_ToggleRoundTripTracksConfirmedValue(t *testing.T) {
	t.Parallel()

	t.Run("extended thinking on->off->on->off", func(t *testing.T) {
		a := newTestAgentWithControlProtocol(t)
		defer stopTestAgent(a)
		a.alwaysThinking = AlwaysThinkingOn // adaptive default

		for _, step := range []struct{ set, want string }{
			{AlwaysThinkingOff, AlwaysThinkingOff}, // explicit false
			{AlwaysThinkingOn, AlwaysThinkingOn},   // null-clear -> default on (was stale "off")
			{AlwaysThinkingOff, AlwaysThinkingOff}, // must register as a real change again
			{AlwaysThinkingOn, AlwaysThinkingOn},
		} {
			require.True(t, a.UpdateSettings(map[string]string{OptionAlwaysThinking: step.set}).AppliedLive)
			assert.Equal(t, step.want, a.alwaysThinking, "after setting thinking=%s", step.set)
		}
	})

	t.Run("fast mode off->on->off->on", func(t *testing.T) {
		a := newTestAgentWithControlProtocol(t)
		defer stopTestAgent(a)
		a.fastMode = FastModeOff // default

		for _, step := range []struct{ set, want string }{
			{FastModeOn, FastModeOn},   // explicit true
			{FastModeOff, FastModeOff}, // null-clear -> default off (was stale "on")
			{FastModeOn, FastModeOn},   // must register as a real change again
			{FastModeOff, FastModeOff},
		} {
			require.True(t, a.UpdateSettings(map[string]string{OptionFastMode: step.set}).AppliedLive)
			assert.Equal(t, step.want, a.fastMode, "after setting fastMode=%s", step.set)
		}
	})
}

// TestUpdateSettings_ThinkingReachesTheRunningSession is the regression for an
// Extended Thinking toggle that changed only the settings layer. Claude Code
// 2.1.289 fixes the running session's thinking at startup, so
// apply_flag_settings alone left every later request on adaptive thinking while
// get_settings, and therefore the UI, reported "Off". The order of the "on"
// step matters too: the CLI resolves set_max_thinking_tokens:null against
// alwaysThinkingEnabled, so the flag must clear first.
func TestUpdateSettings_ThinkingReachesTheRunningSession(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "thinking.txt")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_THINKING="+recordPath)
	defer stopTestAgent(a)

	for _, step := range []struct{ set, want string }{
		{AlwaysThinkingOff, "disabled"},
		{AlwaysThinkingOn, "adaptive"},
		{AlwaysThinkingOff, "disabled"},
	} {
		require.True(t, a.UpdateSettings(map[string]string{OptionAlwaysThinking: step.set}).AppliedLive)
		assert.Equal(t, step.set, a.alwaysThinking, "the confirmed value after setting thinking=%s", step.set)
		assert.Equal(t, step.want, readRecordedSessionThinking(t, recordPath),
			"the running session's thinking after setting thinking=%s", step.set)
	}
}

// TestUpdateSettings_ThinkingRidesAlongOtherFlags covers a combined update: the
// thinking change still reaches the session when it shares one apply with
// another flag, and a change that leaves thinking alone does not touch it.
func TestUpdateSettings_ThinkingRidesAlongOtherFlags(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "thinking.txt")
	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_RECORD_THINKING="+recordPath)
	defer stopTestAgent(a)

	require.True(t, a.UpdateSettings(map[string]string{OptionFastMode: FastModeOn, OptionAlwaysThinking: AlwaysThinkingOff}).AppliedLive)
	assert.Equal(t, FastModeOn, a.fastMode)
	assert.Equal(t, "disabled", readRecordedSessionThinking(t, recordPath))

	require.True(t, a.UpdateSettings(map[string]string{OptionOutputStyle: "Explanatory"}).AppliedLive)
	assert.Equal(t, "disabled", readRecordedSessionThinking(t, recordPath),
		"a change to another flag leaves the session's thinking as it was")
}

// TestUpdateSettings_ThinkingSessionApplyFailureRequiresRestart: when the CLI
// refuses set_max_thinking_tokens, the running session still thinks the old
// way, so the live apply did not land. A restart applies the value from launch.
func TestUpdateSettings_ThinkingSessionApplyFailureRequiresRestart(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocolEnv(t, "GO_HELPER_ERROR_MAX_THINKING_TOKENS=1")
	defer stopTestAgent(a)

	result := a.UpdateSettings(map[string]string{OptionAlwaysThinking: AlwaysThinkingOff})
	assert.False(t, result.AppliedLive, "a refused session thinking change asks for a restart")
}

// TestRunStartupHandshake_PersistedThinkingOffReachesTheRunningSession: a
// session launched (or relaunched) with thinking stored as "off" must run with
// thinking disabled. The CLI computed its startup thinking from the settings at
// launch, before the handshake applied the stored flag.
func TestRunStartupHandshake_PersistedThinkingOffReachesTheRunningSession(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "thinking.txt")
	opts := agent.Options{
		AgentID:    "test-startup-thinking",
		Options:    map[string]string{agent.OptionIDModel: "opus[1m]", OptionAlwaysThinking: AlwaysThinkingOff},
		WorkingDir: t.TempDir(),
		APITimeout: 5 * time.Second,
	}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_RECORD_THINKING=" + recordPath}, opts, agenttest.Nop())
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.alwaysThinking = AlwaysThinkingOn // what Start initializes before the handshake

	require.NoError(t, a.runStartupHandshake(context.Background(), opts))

	assert.Equal(t, AlwaysThinkingOff, a.alwaysThinking)
	assert.Equal(t, "disabled", readRecordedSessionThinking(t, recordPath))
	assert.Equal(t, agent.OptionSettlementConfirmed, a.SettingsSnapshot().Settlements[OptionAlwaysThinking].State)
}

// TestRunStartupHandshake_ThinkingSessionApplyFailureIsUnresolved: the stored
// flag still reads back as "off" from get_settings, so the readback alone would
// confirm a value that the running session does not use. The axis must stay
// unresolved instead.
func TestRunStartupHandshake_ThinkingSessionApplyFailureIsUnresolved(t *testing.T) {
	t.Parallel()

	opts := agent.Options{
		AgentID:    "test-startup-thinking-refused",
		Options:    map[string]string{agent.OptionIDModel: "opus[1m]", OptionAlwaysThinking: AlwaysThinkingOff},
		WorkingDir: t.TempDir(),
		APITimeout: 5 * time.Second,
	}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_ERROR_MAX_THINKING_TOKENS=1"}, opts, agenttest.Nop())
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.alwaysThinking = AlwaysThinkingOn

	require.NoError(t, a.runStartupHandshake(context.Background(), opts), "a refused thinking change does not fail the start")

	assert.Equal(t, agent.OptionSettlementUnresolved, a.SettingsSnapshot().Settlements[OptionAlwaysThinking].State)
}

// TestRunStartupHandshake_RefusedFlagLeavesTheSessionThinking: when the stored
// flag does not land, get_settings reads thinking back as "on". Disabling the
// session's thinking anyway would make the session contradict that readback, so
// the handshake leaves the session alone and the state stays consistent.
func TestRunStartupHandshake_RefusedFlagLeavesTheSessionThinking(t *testing.T) {
	t.Parallel()

	recordPath := filepath.Join(t.TempDir(), "thinking.txt")
	opts := agent.Options{
		AgentID:    "test-startup-thinking-flag-refused",
		Options:    map[string]string{agent.OptionIDModel: "opus[1m]", OptionAlwaysThinking: AlwaysThinkingOff},
		WorkingDir: t.TempDir(),
		APITimeout: 5 * time.Second,
	}
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_ERROR_APPLY_FLAG_SETTINGS=1", "GO_HELPER_RECORD_THINKING=" + recordPath}, opts, agenttest.Nop())
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.alwaysThinking = AlwaysThinkingOn

	require.NoError(t, a.runStartupHandshake(context.Background(), opts))

	assert.Equal(t, AlwaysThinkingOn, a.alwaysThinking, "the readback reports the flag that did not land")
	assert.Equal(t, "adaptive", readRecordedSessionThinking(t, recordPath), "the session keeps thinking, as the readback states")
}

// TestRunStartupHandshake_DefaultThinkingSendsNoSessionChange: the default
// ("on") is what the CLI starts with, so the handshake leaves the session alone.
func TestRunStartupHandshake_DefaultThinkingSendsNoSessionChange(t *testing.T) {
	t.Parallel()

	opts := agent.Options{
		AgentID:    "test-startup-thinking-default",
		Options:    map[string]string{agent.OptionIDModel: "opus[1m]", OptionAlwaysThinking: AlwaysThinkingOn},
		WorkingDir: t.TempDir(),
		APITimeout: 5 * time.Second,
	}
	// The refusal proves the handshake never asks: a request would mark the axis unresolved.
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		[]string{"GO_WANT_HELPER_PROCESS_CONTROL=1", "GO_HELPER_ERROR_MAX_THINKING_TOKENS=1"}, opts, agenttest.Nop())
	require.NoError(t, err)
	defer stopTestAgent(a)
	a.alwaysThinking = AlwaysThinkingOn

	require.NoError(t, a.runStartupHandshake(context.Background(), opts))

	assert.Equal(t, AlwaysThinkingOn, a.alwaysThinking)
	assert.Equal(t, agent.OptionSettlementConfirmed, a.SettingsSnapshot().Settlements[OptionAlwaysThinking].State)
}

func TestUpdateSettings_ApplyFlagSettingsFails(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	// Stop the mock process so apply_flag_settings will fail.
	a.Stop()
	_ = a.Wait()

	// Re-mark as not stopped so UpdateSettings proceeds to sendControlAndWait.
	a.SetStoppedForTest(false)

	originalModel := a.model
	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "sonnet",
		agent.OptionIDEffort: a.chosenEffort,
	})
	assert.False(t, result.AppliedLive, "should return false when apply_flag_settings fails")
	assert.Equal(t, originalModel, a.model, "model should not change on failure")
}

func TestUpdateSettings_MultipleChanges(t *testing.T) {
	t.Parallel()

	a := newTestAgentWithControlProtocol(t)
	defer stopTestAgent(a)

	a.availableOutputStyles = []string{"default", "Learning"}
	a.fastMode = "off"

	result := a.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "sonnet",
		agent.OptionIDEffort: "low",
		OptionOutputStyle:    "Learning",
		OptionFastMode:       "on",
	})
	assert.True(t, result.AppliedLive, "should return true for multiple changes")
	assert.Equal(t, "sonnet", a.model)
	assert.Equal(t, "low", a.chosenEffort)
	assert.Equal(t, "Learning", a.outputStyle)
	assert.Equal(t, "on", a.fastMode)
}

// --- Unit tests for handlePendingControlResponse parsing ---

func TestHandlePendingControlResponse_ParsesInitializeFields(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test"}),
	}

	ch, release, err := a.controlReplies.Register("req-1")
	require.NoError(t, err)
	defer release()

	raw := []byte(`{"type":"control_response","response":{` +
		`"subtype":"success","request_id":"req-1","response":{` +
		`"output_style":"Explanatory",` +
		`"available_output_styles":["default","Explanatory","Learning"],` +
		`"fast_mode_state":"on",` +
		`"mode":"default"` +
		`}}}`)

	line := &providerkit.ParsedLine{Type: "control_response", Raw: raw}
	consumed := a.handlePendingControlResponse(line)
	assert.True(t, consumed)

	result := parseClaudeControlResult(<-ch)
	assert.True(t, result.Success)
	assert.Equal(t, "Explanatory", result.OutputStyle)
	assert.Equal(t, []string{"default", "Explanatory", "Learning"}, result.AvailableOutputStyles)
	assert.Equal(t, "on", result.FastModeState)
	assert.Equal(t, "default", result.Mode)
	assert.NotEmpty(t, result.RawResponse)
}

func TestHandlePendingControlResponse_ParsesModels(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test"}),
	}

	ch, release, err := a.controlReplies.Register("req-models")
	require.NoError(t, err)
	defer release()

	// An initialize response carrying the model catalog: a "default" alias
	// sentinel, a disabled entry, the [1m] variants, an effort-bearing Fable, a
	// no-effort Haiku, plus a separate unavailable_models list.
	raw := []byte(`{"type":"control_response","response":{` +
		`"subtype":"success","request_id":"req-models","response":{` +
		`"models":[` +
		`{"value":"default","displayName":"Default","description":"d"},` +
		`{"value":"fable","displayName":"Fable 5","description":"Most powerful for the hardest problems","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
		`{"value":"fable[1m]","displayName":"Fable 5 (1M context)","description":"Most powerful for the hardest problems","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},` +
		`{"value":"haiku","displayName":"Haiku","description":"Fastest for quick answers","supportsEffort":false},` +
		`{"value":"internal-preview","displayName":"Internal","disabled":true}` +
		`],` +
		`"unavailable_models":[{"value":"zdr-blocked","displayName":"Blocked"}]` +
		`}}}`)

	line := &providerkit.ParsedLine{Type: "control_response", Raw: raw}
	assert.True(t, a.handlePendingControlResponse(line))

	result := parseClaudeControlResult(<-ch)
	assert.True(t, result.Success)
	require.Len(t, result.Models, 5, "all raw entries decode, including default/disabled")
	require.Len(t, result.UnavailableModels, 1)
	assert.Equal(t, "fable", result.Models[1].Value)
	assert.True(t, result.Models[1].SupportsEffort)
	assert.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, result.Models[1].SupportedEffortLevels)
	assert.True(t, result.Models[4].Disabled)
	assert.Equal(t, "zdr-blocked", result.UnavailableModels[0].Value)

	// Conversion drops the disabled entry, surfaces the "default" sentinel as a
	// selectable option, and surfaces Fable with its full effort menu and
	// inferred context windows.
	converted := claudeModelsByID(convertClaudeModels(result.Models, result.UnavailableModels))
	// The raw "fable" and "fable[1m]" entries both canonicalize to "fable[1m]".
	require.Contains(t, converted, "fable[1m]")
	require.NotContains(t, converted, "fable", "bare fable canonicalizes to fable[1m]")
	require.Contains(t, converted, "default")
	require.NotContains(t, converted, "internal-preview")
	assert.Equal(t, "xhigh", converted["fable[1m]"].DefaultEffort)
	assert.Equal(t, int64(1_000_000), converted["fable[1m]"].ContextWindow)
	assert.Empty(t, converted["haiku"].SupportedEfforts)
}

func TestHandlePendingControlResponse_ParsesGetSettingsResponse(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test"}),
	}

	ch, release, err := a.controlReplies.Register("req-2")
	require.NoError(t, err)
	defer release()

	raw := []byte(`{"type":"control_response","response":{` +
		`"subtype":"success","request_id":"req-2","response":{` +
		`"effective":{"outputStyle":"Learning","fastMode":true,"alwaysThinkingEnabled":false},` +
		`"applied":{"model":"sonnet","effort":"low"}` +
		`}}}`)

	line := &providerkit.ParsedLine{Type: "control_response", Raw: raw}
	consumed := a.handlePendingControlResponse(line)
	assert.True(t, consumed)

	result := parseClaudeControlResult(<-ch)
	assert.True(t, result.Success)
	assert.NotEmpty(t, result.RawResponse)

	// Verify the raw response can be parsed for get_settings fields.
	var settings struct {
		Effective struct {
			OutputStyle           string `json:"outputStyle"`
			FastMode              *bool  `json:"fastMode"`
			AlwaysThinkingEnabled *bool  `json:"alwaysThinkingEnabled"`
		} `json:"effective"`
		Applied struct {
			Model  string  `json:"model"`
			Effort *string `json:"effort"`
		} `json:"applied"`
	}
	require.NoError(t, json.Unmarshal(result.RawResponse, &settings))
	assert.Equal(t, "Learning", settings.Effective.OutputStyle)
	assert.NotNil(t, settings.Effective.FastMode)
	assert.True(t, *settings.Effective.FastMode)
	assert.NotNil(t, settings.Effective.AlwaysThinkingEnabled)
	assert.False(t, *settings.Effective.AlwaysThinkingEnabled)
	assert.Equal(t, "sonnet", settings.Applied.Model)
	assert.NotNil(t, settings.Applied.Effort)
	assert.Equal(t, "low", *settings.Applied.Effort)
}

// --- Test helper: mock process with control protocol ---

// TestHelperProcessWithControlProtocol is a test helper that responds to
// control_request messages. It tracks settings state from apply_flag_settings
// and returns it in get_settings responses.
func TestHelperProcessWithControlProtocol(t *testing.T) {
	t.Parallel()

	if os.Getenv("GO_WANT_HELPER_PROCESS_CONTROL") != "1" {
		return
	}

	// Track current settings state.
	state := map[string]any{
		"model":                 "opus[1m]",
		"effort":                "high",
		"mode":                  contracts.ClaudeModeDefault,
		"outputStyle":           "default",
		"fastMode":              nil,
		"alwaysThinkingEnabled": nil,
	}
	// sessionThinking models the thinking configuration of the running session.
	// Claude Code 2.1.289 fixes it at startup from the settings, so
	// apply_flag_settings changes only the settings layer above. Only
	// set_max_thinking_tokens changes this value: 0 disables thinking, null
	// returns to the default that alwaysThinkingEnabled selects, and an absent
	// field keeps the current value.
	sessionThinking := "adaptive"
	// builtInAutoEffort models the CLI's own automatic effort. An apply_flag_settings
	// that carries effortLevel:null selects it, and one that carries a level leaves it.
	// See the get_settings case for the effort that each state reports.
	builtInAutoEffort := false
	// The launch arguments, which a fake CLI forwards after "--" (see
	// agenttest.FakeCLI.ForwardArgs), start the session as the CLI's own flags do:
	// --model selects the model, and --effort pins a level as an apply_flag_settings
	// effortLevel does.
	if separator := slices.Index(os.Args, "--"); separator >= 0 {
		launchArgs := os.Args[separator+1:]
		for i := 0; i+1 < len(launchArgs); i++ {
			switch launchArgs[i] {
			case "--model":
				state["model"] = launchArgs[i+1]
			case "--effort":
				state["effortLevel"] = launchArgs[i+1]
			}
		}
	}
	// modelLevels holds the effort levels of each model that GO_HELPER_MODELS lists
	// with effort support. The CLI runs a level that the model lacks as high (verified
	// against the 2.1.170 binary, see reconcileStartupFlags).
	modelLevels := map[string][]string{}
	if models := os.Getenv("GO_HELPER_MODELS"); models != "" {
		var listed []claudeCodeModelInfo
		if err := json.Unmarshal([]byte(models), &listed); err == nil {
			for _, model := range listed {
				if model.SupportsEffort {
					modelLevels[model.Value] = model.SupportedEffortLevels
				}
			}
		}
	}
	recordThinking := func() {
		recordPath := os.Getenv("GO_HELPER_RECORD_THINKING")
		if recordPath == "" {
			return
		}
		if f, ferr := os.OpenFile(recordPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
			_, _ = fmt.Fprintln(f, sessionThinking)
			_ = f.Close()
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}

		var msg struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype  string         `json:"subtype"`
				Mode     string         `json:"mode"`
				Detail   string         `json:"detail"`
				Settings map[string]any `json:"settings"`
				// RawMessage keeps an explicit null apart from an absent field.
				MaxThinkingTokens json.RawMessage `json:"max_thinking_tokens"`
			} `json:"request"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.Type != "control_request" {
			_, _ = fmt.Fprintln(os.Stdout, line)
			continue
		}

		var responseBody any
		switch msg.Request.Subtype {
		case "initialize":
			if models := os.Getenv("GO_HELPER_MODELS"); models != "" {
				responseBody = map[string]any{"models": json.RawMessage(models)}
			} else {
				responseBody = map[string]any{}
			}
		case "set_permission_mode":
			if os.Getenv("GO_HELPER_NO_ACK_PERMISSION_MODE") == "1" {
				// Simulate the CLI deferring the set_permission_mode ack until the active
				// turn ends: receive the request but write no control_response, so the
				// caller's sendControlAndWait times out.
				continue
			}
			if os.Getenv("GO_HELPER_ERROR_PERMISSION_MODE") == "1" {
				// Simulate the CLI REJECTING the mode (a genuine, non-timeout error).
				errResp, _ := json.Marshal(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "error",
						"request_id": msg.RequestID,
						"error":      "permission mode rejected",
					},
				})
				_, _ = fmt.Fprintln(os.Stdout, string(errResp))
				continue
			}
			mode := msg.Request.Mode
			if mode == "" {
				mode = contracts.ClaudeModeDefault
			}
			state["mode"] = mode
			responseBody = map[string]any{"mode": mode}
		case "apply_flag_settings":
			if os.Getenv("GO_HELPER_ERROR_APPLY_FLAG_SETTINGS") == "1" {
				errResp, _ := json.Marshal(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "error",
						"request_id": msg.RequestID,
						"error":      "apply_flag_settings rejected",
					},
				})
				_, _ = fmt.Fprintln(os.Stdout, string(errResp))
				continue
			}
			// When GO_HELPER_RECORD_REQUESTS names a file, append each apply_flag_settings'
			// settings map (one JSON object per line) so a test can assert WHICH flags were
			// sent -- e.g. that a re-spelled-but-identical model sends no "model" flag.
			if recordPath := os.Getenv("GO_HELPER_RECORD_REQUESTS"); recordPath != "" {
				if f, ferr := os.OpenFile(recordPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
					line, _ := json.Marshal(msg.Request.Settings)
					_, _ = fmt.Fprintln(f, string(line))
					_ = f.Close()
				}
			}
			if level, ok := msg.Request.Settings["effortLevel"]; ok {
				builtInAutoEffort = level == nil
			}
			for k, v := range msg.Request.Settings {
				if v == nil {
					delete(state, k)
				} else {
					state[k] = v
				}
			}
			responseBody = map[string]any{}
		case "set_max_thinking_tokens":
			if os.Getenv("GO_HELPER_ERROR_MAX_THINKING_TOKENS") == "1" {
				errResp, _ := json.Marshal(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "error",
						"request_id": msg.RequestID,
						"error":      "set_max_thinking_tokens rejected",
					},
				})
				_, _ = fmt.Fprintln(os.Stdout, string(errResp))
				continue
			}
			switch tokens := strings.TrimSpace(string(msg.Request.MaxThinkingTokens)); tokens {
			case "":
				// An absent field keeps the session's current thinking.
			case "null":
				if enabled, ok := state["alwaysThinkingEnabled"].(bool); ok && !enabled {
					sessionThinking = "disabled"
				} else {
					sessionThinking = "adaptive"
				}
			case "0":
				sessionThinking = "disabled"
			default:
				sessionThinking = "enabled"
			}
			responseBody = map[string]any{}
		case "get_context_usage":
			// GO_HELPER_CONTEXT_USAGE names the file that holds the reply, so a test can change the reply while the
			// process runs. Without the file, refuse the request as a CLI that does not support it.
			reply, readErr := os.ReadFile(os.Getenv("GO_HELPER_CONTEXT_USAGE"))
			if readErr != nil || msg.Request.Detail != "summary" {
				errResp, _ := json.Marshal(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "error",
						"request_id": msg.RequestID,
						"error":      "Unsupported control request subtype: get_context_usage",
					},
				})
				_, _ = fmt.Fprintln(os.Stdout, string(errResp))
				continue
			}
			responseBody = json.RawMessage(reply)
		case "get_settings":
			if os.Getenv("GO_HELPER_INVALID_GET_SETTINGS") == "1" {
				responseBody = "invalid settings"
				break
			}
			if os.Getenv("GO_HELPER_PARTIAL_GET_SETTINGS") == "1" {
				responseBody = map[string]any{
					"applied": map[string]any{"model": "opus[1m]", "effort": "high"},
				}
				break
			}
			// Mirror the real CLI (verified by disassembling the 2.1.170 binary):
			// `effective` is the merged settings map (getSettings spreads
			// PU().settings), so a flag CLEARED via apply_flag_settings -- sent null,
			// which deletes the key from state above -- is simply ABSENT here. The CLI
			// does NOT re-inject its compiled-in default. Omitting the key reproduces
			// that, so tests that clear a flag exercise the absent-field decode path in
			// refreshSettingsFromAgent (a nil *bool) rather than a fabricated default.
			effective := map[string]any{}
			if v, ok := state["outputStyle"]; ok && v != nil {
				effective["outputStyle"] = v
			}
			if v, ok := state["fastMode"]; ok && v != nil {
				effective["fastMode"] = v
			}
			if v, ok := state["alwaysThinkingEnabled"]; ok && v != nil {
				effective["alwaysThinkingEnabled"] = v
			}

			model := "opus[1m]"
			if v, ok := state["model"].(string); ok {
				model = v
			}
			// The reported effort depends on how the session holds it:
			//   - A pinned effortLevel (an apply_flag_settings key) wins.
			//   - The built-in automatic effort reports the default effort of the
			//     CURRENT model and ignores the settings files.
			//   - Otherwise the session takes the effortLevel of the settings files
			//     (GO_HELPER_SETTINGS_EFFORT), or the default effort of its current
			//     model when no file sets one.
			// GO_HELPER_MODEL_DEFAULT_EFFORT lists the `model=effort` defaults, so the
			// reported value of an unpinned session moves with a model switch. Verified
			// against Claude Code 2.1.289 with an isolated-HOME probe: an unpinned Opus
			// session at xhigh reports Sonnet's own default after apply_flag_settings
			// {model:"sonnet"}, and xhigh after {model:"sonnet", effortLevel:"xhigh"}.
			// Verified against Claude Code 2.1.334 with a user settings.json that sets
			// effortLevel:"xhigh": a launch without --effort reports xhigh, and
			// apply_flag_settings {effortLevel:null} then reports the model's default
			// (medium), also after a model switch.
			effort := "high"
			for pair := range strings.SplitSeq(os.Getenv("GO_HELPER_MODEL_DEFAULT_EFFORT"), ",") {
				if name, level, ok := strings.Cut(pair, "="); ok && name == model {
					effort = level
				}
			}
			if v, ok := state["effortLevel"].(string); ok {
				effort = v
			} else if level := os.Getenv("GO_HELPER_SETTINGS_EFFORT"); level != "" && !builtInAutoEffort {
				effort = level
			}
			if levels, listed := modelLevels[model]; listed && !slices.Contains(levels, effort) {
				effort = agent.EffortHigh
			}

			applied := map[string]any{
				"model":  model,
				"effort": effort,
			}
			// The CLI reports the ultracode boolean beside the level that it layers
			// on (see effortFromApplied).
			if ultracode, ok := state["ultracode"].(bool); ok {
				applied["ultracode"] = ultracode
			}
			responseBody = map[string]any{
				"effective": effective,
				"applied":   applied,
				"sources":   []any{},
			}
		default:
			responseBody = map[string]any{}
		}

		// Record BEFORE the response, so the record is complete by the time the
		// agent that waits for this response returns to the test.
		recordThinking()
		resp := map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": msg.RequestID,
				"response":   responseBody,
			},
		}
		data, _ := json.Marshal(resp)
		_, _ = fmt.Fprintln(os.Stdout, string(data))
		_ = os.Stdout.Sync()
	}

	os.Exit(0)
}

// readRecordedSessionThinking returns the session thinking that the mock
// recorded after its last control request (GO_HELPER_RECORD_THINKING).
func readRecordedSessionThinking(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "the mock records the session thinking after every control request")
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[len(lines)-1]
}

// newTestAgentWithControlProtocol creates an Agent backed by a mock
// process that handles control_request messages. The agent has sensible
// defaults set for testing UpdateSettings.
func newTestAgentWithControlProtocol(t *testing.T) *Agent {
	return newTestAgentWithControlProtocolEnv(t)
}

// newTestAgentWithControlProtocolEnv is newTestAgentWithControlProtocol with extra env vars
// forwarded to the mock process (e.g. GO_HELPER_RECORD_REQUESTS to capture apply_flag_settings).
func newTestAgentWithControlProtocolEnv(t *testing.T, extraEnv ...string) *Agent {
	t.Helper()
	a, err := spawnMockClaudeAgent(context.Background(), "TestHelperProcessWithControlProtocol",
		append([]string{"GO_WANT_HELPER_PROCESS_CONTROL=1"}, extraEnv...),
		agent.Options{
			AgentID:    "test-ctrl",
			Options:    map[string]string{agent.OptionIDModel: "opus[1m]"},
			WorkingDir: t.TempDir(),
			APITimeout: 5 * time.Second,
		},
		agenttest.Nop())
	require.NoError(t, err)
	a.chosenEffort = "high"
	a.outputStyle = "default"
	a.availableOutputStyles = []string{"default", "Explanatory", "Learning"}
	a.fastMode = FastModeOff
	a.alwaysThinking = AlwaysThinkingOn
	return a
}

func stopTestAgent(a *Agent) {
	a.Stop()
	_ = a.Wait()
}
