//go:build unix

package qoder

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestStartUsesTheSDKControlTransport(t *testing.T) {
	runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "qodercli", Start: startWithPrivateDirs(t)})
	require.Len(t, runs, 1)
	args := runs[0].Args
	assert.Contains(t, args, "--sdk")
	assert.NotContains(t, args, "-p")
	assert.NotContains(t, args, "--input-format")
	// Qoder 1.1.86's ordinary headless stream ignores control requests.
	// Its SDK daemon supplies session controls and permission requests.
	assert.NotContains(t, args, "--permission-prompt-tool")
}

func TestStartPinsTheSDKEnvironmentAfterTheLoginProfile(t *testing.T) {
	agenttest.RequireLaunchPins(t, agenttest.LaunchProbe{
		Binary: "qodercli", Start: startWithPrivateDirs(t),
		Pins: []string{
			"QODER_SDK_CUSTOM_BASE_URL_BYOK=1", "QODER_SITE=GLOBAL", "QODER_NO_RC=1",
			"QODER_FORCE_FILE_STORAGE=1", "QODER_HTTPDNS=0", "QODER_EXPOSE_TOKEN_USAGE=1",
		},
	})
}

// Qoder never uses its own memory in the mode of LeapMux, so the switch of the shared memory changes
// nothing in its start except the start text. The text at the switch does not name Qoder for this reason.
func TestStart_TheSharedMemoryAddsOnlyTheStartText(t *testing.T) {
	const startText = "The shared memory of the user."
	type session struct {
		workerArgs []string
		settings   string
	}
	sessions := map[bool]session{}
	dirs := agentdirtest.NewDirs(t, []agentdir.Spec{agentDirSpec()}, t.TempDir())
	// One launch with both starts, so they share the home folder, the working folder, and the profile.
	runs := agenttest.RunLaunch(t, agenttest.LaunchProbe{Binary: "qodercli", Runs: 2, Start: func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		opts.AgentDirs = dirs
		opts.Session = agent.ResumeSession("the-session") // Each new session has another ID.
		for shared, text := range map[bool]string{false: "", true: startText} {
			opts.SharedMemory, opts.MemoryStartText = shared, text
			a, workerArgs, err := spawnQoder(ctx, opts, sink)
			require.NoError(t, err)
			t.Cleanup(func() {
				a.Process.Stop()
				_ = a.Wait()
			})
			require.Equal(t, "--settings", workerArgs[0])
			settings, err := os.ReadFile(workerArgs[1])
			require.NoError(t, err)
			sessions[shared] = session{workerArgs: workerArgs[2:], settings: string(settings)}
		}
		return nil, errors.New("the test needs no session")
	}})
	assert.Equal(t, runs[0].Args, runs[1].Args)
	assert.Equal(t, runs[0].Env(), runs[1].Env())
	on := sessions[true]
	at := slices.Index(on.workerArgs, "--append-system-prompt")
	require.GreaterOrEqual(t, at, 0)
	require.Equal(t, startText, on.workerArgs[at+1])
	on.workerArgs = slices.Delete(on.workerArgs, at, at+2)
	assert.Equal(t, sessions[false], on)
}

func startWithPrivateDirs(t *testing.T) agent.StartFunc {
	t.Helper()
	dirs := agentdirtest.NewDirs(t, []agentdir.Spec{agentDirSpec()}, t.TempDir())
	return func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
		opts.AgentDirs = dirs
		return Start(ctx, opts, sink)
	}
}
