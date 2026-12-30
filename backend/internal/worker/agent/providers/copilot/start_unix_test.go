//go:build unix

package copilot

import (
	"path/filepath"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Copilot CLI 1.0.87 starts its updater one second after any start that is not a
// subcommand, `--server --stdio` included. The updater downloads the newest
// package and then replaces the installed executable itself. It stops only for
// COPILOT_AUTO_UPDATE=false (case-insensitive; `0` and `off` do not count), the
// flag `--no-auto-update`, `--prefer-version` or COPILOT_OFFLINE. The variable is
// the one that children inherit, and both the loader and the app read it.
func TestStartPinsTheUpdaterOff(t *testing.T) {
	agenttest.RequireLaunchPins(t, agenttest.LaunchProbe{
		Binary: copilotBinaryName, Start: Start, Pins: []string{"COPILOT_AUTO_UPDATE=false"},
	})
}

func TestCopilotProbeCatalogSignInAndMalformedModels(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       string
		wantSignIn leapmuxv1.AgentSignInState
		wantErr    bool
	}{
		{
			name:       "signed in",
			mode:       "",
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
		},
		{
			name:       "signed out at model.list authentication error",
			mode:       "signed-out",
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
			wantErr:    true,
		},
		{
			name:       "malformed model list returns error and unspecified sign-in",
			mode:       "malformed",
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
			wantErr:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary:    "copilot",
				HelperRun: "TestHelperCopilotNativeConnection",
				WantEnv:   "LEAPMUX_TEST_COPILOT_NATIVE",
				Env:       []string{"LEAPMUX_TEST_COPILOT_MODEL_LIST_MODE=" + tc.mode},
			})
			probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
				AgentID:        "copilot-probe-" + tc.name,
				WorkingDir:     t.TempDir(),
				HomeDir:        t.TempDir(),
				Shell:          testutil.TestShell(),
				StartupTimeout: 30 * time.Second,
				APITimeout:     10 * time.Second,
			}, agent.NewProbeProviderServices())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.NotEmpty(t, probe.OptionGroups)
			}
			assert.Equal(t, tc.wantSignIn, probe.SignIn)
		})
	}
}

// The start hands the decision of a run to the check of the folder. This fake states
// no verdict about the folder, so it stays untrusted.
func TestStartKeepsTheTrustOfARun(t *testing.T) {
	folder := t.TempDir()
	agenttest.WriteFixtureFile(t, filepath.Join(folder, ".mcp.json"), "{}")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "copilot", HelperRun: "TestHelperCopilotNativeConnection", WantEnv: "LEAPMUX_TEST_COPILOT_NATIVE",
	})
	sink := &agenttest.ControlSink{}
	started, err := Start(t.Context(), agent.Options{
		AgentID: "run-trust", WorkingDir: folder, Shell: testutil.TestShell(), APITimeout: 30 * time.Second, RunTrust: &agent.RunTrust{},
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	t.Cleanup(func() { started.Stop(); _ = started.Wait() })
	require.Eventually(t, func() bool { return len(sink.UntrustedFolders()) == 1 }, offReaderWait, time.Millisecond)
	assert.Zero(t, sink.PublishedControlCount())
}
