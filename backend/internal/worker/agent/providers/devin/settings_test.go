package devin

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestDevinStaticOptions(t *testing.T) {
	t.Parallel()
	registration := Registration()
	var mode, scripted bool
	for _, group := range registration.OptionGroups {
		switch group.GetId() {
		case agent.OptionIDPermissionMode:
			mode = true
			assert.Equal(t, []string{"accept-edits", "smart", "ask", "plan", "bypass"}, agenttest.OptionIDs(group.GetOptions()))
		case OptionScriptedTools:
			scripted = true
			assert.Equal(t, "false", group.GetDefaultValue())
		}
	}
	assert.True(t, mode)
	assert.True(t, scripted)
	assert.Equal(t, contracts.DevinModeAcceptEdits, registration.PermissionDefaults.Fallback)
	assert.Equal(t, contracts.DevinModeSmart, registration.PermissionPresets[agent.PermissionPresetSmart][agent.OptionIDPermissionMode])
	assert.Equal(t, contracts.DevinModeBypass, registration.PermissionPresets[agent.PermissionPresetBypass][agent.OptionIDPermissionMode])
}

func TestScriptedToolsRequested(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{"": false, "false": false, "true": true, "alongside": false} {
		assert.Equal(t, want, scriptedToolsRequested(optionmap.Map{OptionScriptedTools: value}), value)
	}
	assert.False(t, scriptedToolsRequested(nil))
}

// unsetenv removes one variable for the test.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

func TestDevinPinnedEnv(t *testing.T) {
	t.Run("a user who set the variable keeps the value", func(t *testing.T) {
		for _, value := range []string{"only", "off", ""} {
			t.Setenv(devinScriptedToolsEnv, value)
			assert.Empty(t, devinPinnedEnv(true))
		}
	})
	t.Run("without the variable", func(t *testing.T) {
		unsetenv(t, devinScriptedToolsEnv)
		assert.Equal(t, []string{"DEVIN_SCRIPTED_TOOLS=alongside"}, devinPinnedEnv(true))
		assert.Empty(t, devinPinnedEnv(false))
	})
}

func TestDevinScriptedToolsRestartTheAgent(t *testing.T) {
	t.Parallel()
	p := newDevinPeer(t, nil)
	require.Len(t, p.agent.localOptionGroups(), 1)
	assert.Equal(t, "false", p.agent.localOptionGroups()[0].GetCurrentValue())

	assert.False(t, p.agent.UpdateSettings(optionmap.Map{OptionScriptedTools: "true"}).AppliedLive)
	assert.True(t, p.agent.UpdateSettings(optionmap.Map{OptionScriptedTools: "false"}).AppliedLive)
	assert.True(t, p.agent.UpdateSettings(optionmap.Map{OptionScriptedTools: "no boolean"}).AppliedLive)
	assert.True(t, p.agent.UpdateSettings(nil).AppliedLive)

	p.agent.scriptedTools = true
	assert.Equal(t, "true", p.agent.localOptionGroups()[0].GetCurrentValue())
	assert.True(t, p.agent.UpdateSettings(optionmap.Map{OptionScriptedTools: "true"}).AppliedLive)
	assert.False(t, p.agent.UpdateSettings(optionmap.Map{OptionScriptedTools: "false"}).AppliedLive)
}
