package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/util/agentenv"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestNonInteractiveReason(t *testing.T) {
	t.Run("clean environment is interactive", func(t *testing.T) {
		ClearNonInteractiveEnv(t)
		assert.Empty(t, NonInteractiveReason())
		assert.Equal(t, "stdin is not a terminal", NoPromptReason())
	})

	t.Run("LEAPMUX_CONTROL_NO_PROMPT is presence-only", func(t *testing.T) {
		for _, val := range []string{"1", "true", "0", "false"} {
			t.Run("value="+val, func(t *testing.T) {
				ClearNonInteractiveEnv(t)
				t.Setenv(NoPromptEnv, val)
				assert.Equal(t, NoPromptEnv+" is set", NonInteractiveReason())
				assert.Equal(t, NoPromptEnv+" is set", NoPromptReason())
			})
		}
	})

	t.Run("LEAPMUX_CONTROL_TAB_TYPE blocks agent tabs but allows human terminal tabs", func(t *testing.T) {
		ClearNonInteractiveEnv(t)
		t.Setenv(controlenv.TabTypeVariable, "agent")
		assert.Equal(t, controlenv.TabTypeVariable+"=agent", NonInteractiveReason())

		t.Setenv(controlenv.TabTypeVariable, " AGENT ")
		assert.Equal(t, controlenv.TabTypeVariable+"=agent", NonInteractiveReason())

		t.Setenv(controlenv.TabTypeVariable, "terminal")
		assert.Empty(t, NonInteractiveReason(), "human LeapMux terminal tabs must stay interactive")
	})

	t.Run("CI honors truthy values and ignores explicit false/0/blank", func(t *testing.T) {
		for _, val := range []string{"1", "true", "TRUE", "yes", "github"} {
			t.Run("active="+val, func(t *testing.T) {
				ClearNonInteractiveEnv(t)
				t.Setenv("CI", val)
				assert.Equal(t, "CI is set", NonInteractiveReason())
			})
		}
		for _, val := range []string{"", "   ", "0", "false", "FALSE", " False "} {
			t.Run("inactive="+val, func(t *testing.T) {
				ClearNonInteractiveEnv(t)
				t.Setenv("CI", val)
				assert.Empty(t, NonInteractiveReason())
			})
		}
	})

	t.Run("every HarnessDetectionMarker triggers detection when truthy and is ignored when 0 or false", func(t *testing.T) {
		ClearNonInteractiveEnv(t)
		for _, key := range agentenv.HarnessDetectionMarkers {
			t.Setenv(key, "1")
			assert.Equal(t, key+" is set", NonInteractiveReason(), "marker %s must disable interactivity", key)

			t.Setenv(key, "0")
			assert.Empty(t, NonInteractiveReason(), "marker %s=0 must be treated as disabled", key)

			t.Setenv(key, "false")
			assert.Empty(t, NonInteractiveReason(), "marker %s=false must be treated as disabled", key)

			t.Setenv(key, "")
		}
	})

	t.Run("precedence orders explicit opt-out before tab type, CI, and harness markers", func(t *testing.T) {
		ClearNonInteractiveEnv(t)
		t.Setenv("CLAUDECODE", "1")
		assert.Equal(t, "CLAUDECODE is set", NonInteractiveReason())

		t.Setenv("CI", "true")
		assert.Equal(t, "CI is set", NonInteractiveReason())

		t.Setenv(controlenv.TabTypeVariable, "agent")
		assert.Equal(t, controlenv.TabTypeVariable+"=agent", NonInteractiveReason())

		t.Setenv(NoPromptEnv, "1")
		assert.Equal(t, NoPromptEnv+" is set", NonInteractiveReason())
	})

	t.Run("generic config and ambient variables do not disable interactivity", func(t *testing.T) {
		ClearNonInteractiveEnv(t)
		for _, key := range []string{
			"LEAPMUX_CONTROL_SOCK",
			"LEAPMUX_HUB",
			"CLAUDE_CONFIG_DIR",
			"GEMINI_API_KEY",
			"OPENAI_API_KEY",
			"TRACEPARENT",
			"AGENT",
		} {
			t.Setenv(key, "value")
			assert.Emptyf(t, NonInteractiveReason(), "%s must not disable interactive prompts", key)
			t.Setenv(key, "")
		}
	})
}
