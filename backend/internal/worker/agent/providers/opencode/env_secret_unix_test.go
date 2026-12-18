//go:build unix

package opencode

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The launch adds the env_secrets flag after the flags that the Worker
// inherits, so OpenCode offers its `request_secret` tool, and keeps each other
// flag of the user.
func TestStartTurnsOnTheEnvSecretsFlag(t *testing.T) {
	t.Setenv(openCodeFlagsEnv, "artifacts")
	runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "opencode", Start: Start})
	require.NotEmpty(t, runs)
	for _, run := range runs {
		assert.Equal(t, []string{"artifacts,env_secrets"}, run.Values(openCodeFlagsEnv))
	}
}

// A user who turns the flag off keeps it off.
func TestStartKeepsTheEnvSecretsFlagThatTheUserTurnsOff(t *testing.T) {
	t.Setenv(openCodeFlagsEnv, "-env_secrets")
	runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "opencode", Start: Start})
	require.NotEmpty(t, runs)
	for _, run := range runs {
		assert.Equal(t, []string{"-env_secrets"}, run.Values(openCodeFlagsEnv))
	}
}
