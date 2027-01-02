//go:build unix

package claude

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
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

// The shared memory takes the place of the own memory of Claude Code. A profile that turns the own
// memory on has no effect then. Without the shared memory, the launch leaves the choice of the user.
func TestStart_TheOwnMemory(t *testing.T) {
	start := func(shared bool) agent.StartFunc {
		return func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			opts.SharedMemory = shared
			return Start(ctx, opts, sink)
		}
	}
	t.Run("with the shared memory", func(t *testing.T) {
		agenttest.RequireLaunchPins(t, agenttest.LaunchProbe{Binary: "claude", Start: start(true), Pins: []string{ownMemoryOff}})
	})
	t.Run("without it", func(t *testing.T) {
		name, _, _ := strings.Cut(ownMemoryOff, "=")
		t.Setenv(name, "of-the-user")
		runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "claude", Start: start(false)})
		require.Len(t, runs, 1)
		assert.Equal(t, []string{"of-the-user"}, runs[0].Values(name))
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

// TestStart_UnsetEffortLaunchesWithoutAnEffortEveryTime is the regression guard
// for the relaunch of an agent that nobody chose an effort for. The first launch
// stated no --effort, so Claude Code ran the effortLevel of its settings files.
// The Worker then stored that level, and every later launch pinned it with
// --effort, so a later change of the settings files had no effect. The second
// launch here reads the options that the Worker stores after the first one.
//
// It runs the real Start over a fake CLI that InstallFakeCLI puts on PATH, so it
// cannot call t.Parallel.
func TestStart_UnsetEffortLaunchesWithoutAnEffortEveryTime(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary:      "claude",
		HelperRun:   "TestHelperProcessWithControlProtocol",
		WantEnv:     "GO_WANT_HELPER_PROCESS_CONTROL",
		Env:         []string{autoEffortSettingsEnv},
		ArgsFile:    argsFile,
		ForwardArgs: true,
	})
	home, workDir := t.TempDir(), t.TempDir()
	stored := map[string]string{agent.OptionIDModel: "opus[1m]"}

	for launch := 1; launch <= 2; launch++ {
		sink := newRefreshRecordingSink()
		started, err := Start(t.Context(), agent.Options{
			AgentID:        "claude-unset-effort",
			WorkingDir:     workDir,
			HomeDir:        home,
			Shell:          testutil.TestShell(),
			AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Options:        stored,
			StartupTimeout: 30 * time.Second,
			APITimeout:     30 * time.Second,
		}, agent.NewProviderServices(sink))
		require.NoError(t, err, "launch %d", launch)
		a := started.(*Agent)
		snapshot := a.SettingsSnapshot()
		requireUnsetEffortObserved(t, a, agent.EffortXHigh)
		a.Stop()
		_ = a.Wait()

		args, err := os.ReadFile(argsFile)
		require.NoError(t, err)
		assert.NotContains(t, strings.Fields(string(args)), "--effort", "launch %d states no effort", launch)
		assertNoEffortPersisted(t, sink.Refreshes())

		// The Worker stores the launch options overlaid with each value that the
		// snapshot confirms (persistConfirmedStartupSettings), and the next
		// launch reads them.
		stored = maps.Clone(stored)
		maps.Copy(stored, snapshot.ConfirmedOptions())
	}
}

// InstallFakeCLI changes PATH for the whole process. It forwards the launch
// arguments so get_settings reports the model that Start actually sent.
func TestStartKeepsPinnedModel(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "claude", HelperRun: "TestHelperProcessWithControlProtocol",
		WantEnv: "GO_WANT_HELPER_PROCESS_CONTROL", ArgsFile: argsFile, ForwardArgs: true,
	})
	const model = "claude-sonnet-4-6"
	started, err := Start(t.Context(), agent.Options{
		AgentID: "claude-pinned-model", WorkingDir: t.TempDir(), HomeDir: t.TempDir(),
		Shell: testutil.TestShell(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Options:        map[string]string{agent.OptionIDModel: model, agent.OptionIDEffort: "persistent"},
		StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
	}, agent.NewProviderServices(newRefreshRecordingSink()))
	require.NoError(t, err)
	a := started.(*Agent)
	defer stopTestAgent(a)
	args, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, strings.Fields(string(args)), model)
	assert.NotContains(t, strings.Fields(string(args)), "sonnet")
	confirmed := a.SettingsSnapshot().ConfirmedOptions()
	assert.Equal(t, model, confirmed[agent.OptionIDModel])
	assert.Equal(t, "high", confirmed[agent.OptionIDEffort])
	assert.Equal(t, int64(200_000), a.effortResolver().contextWindow(model))

	const other = "claude-sonnet-5-6"
	switched := a.UpdateSettings(map[string]string{agent.OptionIDModel: other, agent.OptionIDEffort: "low"})
	assert.Equal(t, other, switched.ConfirmedOptions()[agent.OptionIDModel])
	assert.Equal(t, "low", switched.ConfirmedOptions()[agent.OptionIDEffort])
	alias := a.UpdateSettings(map[string]string{agent.OptionIDModel: "sonnet"})
	assert.Equal(t, "sonnet", alias.ConfirmedOptions()[agent.OptionIDModel])
}
