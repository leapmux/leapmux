//go:build unix

package claude

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/util/repopaths"
)

// Claude Code updates its own install from the auto-updater components of its
// interactive UI unless a truthy DISABLE_AUTOUPDATER says otherwise (gEe in the
// 2.1.289 binary). The stream-json mode that the worker starts renders no UI,
// but a `claude` that the agent's own tool starts inherits the environment, so
// the launch pins the switch off after the user's profile.
func TestStartPinsTheUpdaterOff(t *testing.T) {
	agenttest.RequireLaunchPins(t, agenttest.LaunchProbe{
		Binary: "claude", Start: Start, Pins: []string{"DISABLE_AUTOUPDATER=1"},
	})
}

// The program gets the LeapMux directory of its own working directory, through
// the shell wrapper. A Worker that runs inside a LeapMux tab inherits the
// directory of that tab, and the launch never passes it on.
func TestStartGivesTheLeapMuxDirectoryOfTheWorkingDirectory(t *testing.T) {
	t.Setenv(repopaths.DirVariable, "/parent/.leapmux")
	var workingDir string
	runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{
		Binary: "claude",
		Start: func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			workingDir = opts.WorkingDir
			return Start(ctx, opts, sink)
		},
	})
	require.Len(t, runs, 1)
	require.NotEmpty(t, workingDir)
	assert.Equal(t, []string{filepath.Join(workingDir, ".leapmux")}, runs[0].Values(repopaths.DirVariable))
}
