package droid

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func droidEffortGroupOf(t *testing.T, a *Agent) *leapmuxv1.AvailableOptionGroup {
	t.Helper()
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort)
	require.NotNil(t, group)
	return group
}

// Droid reports the level of its own settings for an agent that nobody chose an
// effort for. The agent shows that level as observed and never reports it as
// the effort, so no readback stores it: a stored level would be stated at every
// later launch, and the Droid settings would stop deciding.
func TestDroidObservesTheLevelOfAnUnchosenEffort(t *testing.T) {
	t.Parallel()
	a, sink, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "low"})

	group := droidEffortGroupOf(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "low", group.GetObservedValue())
	assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort)

	peer.notifySettings("", map[string]any{"modelId": "claude-fable-5.1", "reasoningEffort": "low", "interactionMode": "spec", "autonomyLevel": "off"})
	assert.Equal(t, "spec", sink.LastSettingsRefresh().PermissionMode)
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "a readback stores no level that nobody chose")
}

// A startup with no stored effort states no level, and the level that the
// handshake reply reports stays observed.
func TestDroidStartupKeepsTheReportedLevelOutOfTheEffort(t *testing.T) {
	t.Parallel()
	a, _, peer := newAutoEffortAgent(t, droidSettings{})
	a.Mu.Lock()
	a.sessionID = ""
	a.Mu.Unlock()
	handshake := make(chan error, 1)
	go func() {
		handshake <- a.handshake(agent.Options{WorkingDir: "/work", Options: optionmap.Map{agent.OptionIDModel: "claude-fable-5.1"}})
	}()
	select {
	case <-peer.stdin.written:
	case <-t.Context().Done():
		t.Fatal("the handshake wrote no request")
	}
	a.HandleOutput([]byte(`{"type":"response","id":"leapmux-init","result":{"sessionId":"fresh-session","settings":{"modelId":"claude-fable-5.1","reasoningEffort":"low","interactionMode":"auto","autonomyLevel":"off"},"availableModels":[{"id":"claude-fable-5.1","supportedReasoningEfforts":["off","low","high"],"defaultReasoningEffort":"high"}]}}`))
	select {
	case err := <-handshake:
		require.NoError(t, err)
	case <-t.Context().Done():
		t.Fatal("the native initialize response did not settle the handshake")
	}

	group := droidEffortGroupOf(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "low", group.GetObservedValue())
	assert.NotContains(t, a.SettingsSnapshot().ConfirmedOptions(), agent.OptionIDEffort)
}

// A model switch of an agent that nobody chose an effort for states no level.
// Droid takes the default of the new model when the new model lacks the level
// that runs, and that level is observed, never stored.
func TestDroidModelSwitchOfAnUnchosenEffortObservesTheNewLevel(t *testing.T) {
	t.Parallel()
	a, sink, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "max"})
	peer.clamped = map[string]string{"gpt-5.5": "medium"}

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gpt-5.5"})

	assert.Equal(t, []map[string]any{{"modelId": "gpt-5.5"}}, peer.sent())
	require.True(t, result.AppliedLive)
	assert.Equal(t, "gpt-5.5", result.ConfirmedOptions()[agent.OptionIDModel])
	assert.NotContains(t, result.ConfirmedOptions(), agent.OptionIDEffort)
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
	group := droidEffortGroupOf(t, a)
	assert.Empty(t, group.GetCurrentValue())
	assert.Equal(t, "medium", group.GetObservedValue())
}

// A chosen level is the effort, also after Droid clamps it on a model switch,
// and it has no observed value.
func TestDroidChosenLevelIsTheEffortWithoutAnObservedValue(t *testing.T) {
	t.Parallel()
	a, _, peer := newAutoEffortAgent(t, droidSettings{model: "claude-fable-5.1", reasoningEffort: "low"})
	peer.clamped = map[string]string{"gpt-5.5": "medium"}

	chosen := a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: "max"})
	require.True(t, chosen.AppliedLive)
	require.Equal(t, "max", chosen.ConfirmedOptions()[agent.OptionIDEffort])

	result := a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: "max"})

	require.True(t, result.AppliedLive)
	assert.Equal(t, "medium", result.ConfirmedOptions()[agent.OptionIDEffort], "a choice existed, so the clamped level stays the effort")
	group := droidEffortGroupOf(t, a)
	assert.Equal(t, "medium", group.GetCurrentValue())
	assert.Empty(t, group.GetObservedValue())
}
