//go:build setup_e2e

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/leapmux/leapmux/devtools"
	desktop "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/solo"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newNativeSetupFixtureAccount(t *testing.T) (home, source string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home = filepath.Join(root, "fixture-home")
	require.NoError(t, os.Mkdir(home, 0o700))
	for k, v := range map[string]string{
		"HOME": home, "USERPROFILE": home, "LEAPMUX_SETUP_TEST_ROOT": root,
		"LEAPMUX_SETUP_TEST_HOME": home, "LEAPMUX_SETUP_TEST_ACCOUNT": "native-lifecycle",
		"LEAPMUX_CONTROL_CLI": "", "LEAPMUX_CONTROL_CONFIG_DIR": filepath.Join(home, "config", "leapmux", "control"), "ZDOTDIR": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_DATA_HOME": filepath.Join(home, "data"), "XDG_STATE_HOME": filepath.Join(home, "state"),
		"BASH_COMPLETION_USER_DIR": "", "CLAUDE_CONFIG_DIR": "", "LOCALAPPDATA": "", "APPDATA": "",
	} {
		t.Setenv(k, v)
	}
	source = filepath.Join(root, "fixture-cli")
	require.NoError(t, os.WriteFile(source, []byte("#!/bin/sh\nexit 0\n"), 0o700))
	return home, source
}

// TestLiveDesktopSetupSurvivesWorkerLifecycle verifies that Desktop developer
// tools operations succeed across Solo and Distributed local-Worker stop and
// restart and share a single <stateRoot>/state.json with the local Worker.
func TestLiveDesktopSetupSurvivesWorkerLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises Unix CLI symlinks")
	}
	for _, mode := range []string{"solo", "distributed"} {
		t.Run(mode, func(t *testing.T) {
			home, source := newNativeSetupFixtureAccount(t)
			setUniqueSoloLocalListen(t)
			app := NewApp("")
			t.Cleanup(func() { require.NoError(t, app.Shutdown()) })
			app.setup = devtools.New(devtools.Config{CommandSource: source})

			var stopWorker func() error
			var restartWorker func() error
			if mode == "solo" {
				app.startSolo = func(ctx context.Context) (*soloRuntime, error) {
					inst, err := solo.Start(ctx, desktopSoloConfig("", source))
					if err != nil {
						return nil, err
					}
					return &soloRuntime{instance: inst}, nil
				}
				require.NoError(t, app.ConnectSolo(t.Context()))
				info := app.SidecarInfo()
				require.NotEmpty(t, info.GetLocalWorkerId())
				require.True(t, info.GetLocalWorkerRunning())
			} else {
				hub := solotest.Start(t)
				p := mustNewProxy(t, hub.HubURL)
				p.jar.SetCookies(p.base, hub.HTTPClient.Jar.Cookies(p.base))
				ctx, stop := context.WithCancel(app.ctx)
				app.connection = &desktopConnection{proxy: p, ctx: ctx, stop: stop}
				app.localWorker.controlCLI = source
				app.localWorker.workersDir = func() (string, error) { return filepath.Join(home, "workers"), nil }
				app.localWorker.SetDistributedProxy(p)
				req := &desktop.SetLocalWorkerEnabledRequest{ExpectedUserId: hub.UserID, ResetEpoch: app.localWorker.currentEpoch.id, Enabled: true}
				_, err := app.SetLocalWorkerEnabled(t.Context(), req)
				require.NoError(t, err)
				stopWorker = func() error {
					req.Enabled = false
					_, err := app.SetLocalWorkerEnabled(t.Context(), req)
					return err
				}
				restartWorker = func() error {
					req.Enabled = true
					_, err := app.SetLocalWorkerEnabled(t.Context(), req)
					return err
				}
			}

			binding := nativeBinding(app.connection.proxy.jar)
			status, err := app.GetDevtools(t.Context(), binding, &pb.GetDevtoolsRequest{})
			require.NoError(t, err)
			require.NotEmpty(t, status.GetStatus().GetWorkerId())

			on := true
			applied, err := app.SetDevtools(t.Context(), binding, &pb.SetDevtoolsRequest{Terminal: &on, Agents: &on})
			require.NoError(t, err)
			assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, applied.GetStatus().GetTerminal().GetState())
			assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, applied.GetStatus().GetAgents().GetState())
			assert.FileExists(t, filepath.Join(home, ".agents", "skills", "leapmux", "SKILL.md"))
			var stateFiles []string
			require.Eventually(t, func() bool {
				found, err := filepath.Glob(filepath.Join(nativeDevtoolsState(t, home), "*", "state.json"))
				if err != nil {
					return false
				}
				stateFiles = found
				return len(found) == 1
			}, 30*time.Second, 20*time.Millisecond, "the desktop setup writes one devtools state.json")
			assert.Len(t, stateFiles, 1)

			if stopWorker != nil {
				// Stopping the local Worker must NOT break Desktop developer tools.
				require.NoError(t, stopWorker())
				statusWhileStopped, err := app.GetDevtools(t.Context(), binding, &pb.GetDevtoolsRequest{})
				require.NoError(t, err)
				assert.Empty(t, statusWhileStopped.GetStatus().GetWorkerId())
				assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_ON, statusWhileStopped.GetStatus().GetAgents().GetState())

				off := false
				turnedOff, err := app.SetDevtools(t.Context(), binding, &pb.SetDevtoolsRequest{Agents: &off})
				require.NoError(t, err)
				assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, turnedOff.GetStatus().GetAgents().GetState())

				// Restarting the local Worker picks up the updated state.json without resurrecting skills.
				require.NoError(t, restartWorker())
				statusAfterRestart, err := app.GetDevtools(t.Context(), binding, &pb.GetDevtoolsRequest{})
				require.NoError(t, err)
				assert.NotEmpty(t, statusAfterRestart.GetStatus().GetWorkerId())
				assert.Equal(t, pb.SetupCapabilityState_SETUP_CAPABILITY_STATE_OFF, statusAfterRestart.GetStatus().GetAgents().GetState())
				assert.NoFileExists(t, filepath.Join(home, ".agents", "skills", "leapmux", "SKILL.md"))
			}
		})
	}
}
