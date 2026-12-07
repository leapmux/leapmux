//go:build !windows

package cli

import (
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestPromptsAllowedAndSpinnerHonorNonInteractiveEnvOnPTY(t *testing.T) {
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
	})

	ClearNonInteractiveEnv(t)
	assert.True(t, PromptsAllowed(slave), "clean PTY must allow interactive prompts")

	t.Setenv(controlenv.TabTypeVariable, "terminal")
	assert.True(t, PromptsAllowed(slave), "human LeapMux terminal tab PTY must allow interactive prompts")
	t.Setenv(controlenv.TabTypeVariable, "")

	for _, tc := range []struct {
		name  string
		key   string
		value string
	}{
		{name: "LEAPMUX_CONTROL_NO_PROMPT", key: NoPromptEnv, value: "1"},
		{name: "agent tab", key: controlenv.TabTypeVariable, value: "agent"},
		{name: "CI", key: "CI", value: "true"},
		{name: "Claude Code", key: "CLAUDECODE", value: "1"},
		{name: "Antigravity", key: "ANTIGRAVITY_AGENT", value: "1"},
		{name: "DeepSeek Harness", key: "DSH_SHELL", value: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ClearNonInteractiveEnv(t)
			t.Setenv(tc.key, tc.value)
			assert.False(t, PromptsAllowed(slave), "%s=%s must refuse prompts even on a PTY", tc.key, tc.value)

			p := &Printer{Out: slave, Err: slave, Format: FormatText, Color: ColorAlways}
			s := StartSpinner(p, "working")
			assert.False(t, s.active, "%s=%s must suppress animated spinner even on a PTY", tc.key, tc.value)
			s.Stop()
		})
	}
}
