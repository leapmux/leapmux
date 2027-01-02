//go:build unix

package computer

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestStopReturnsWhileAnotherGoroutineWaits(t *testing.T) {
	t.Parallel()
	process, err := startOSCompanionCommand("/bin/sleep", []string{"30"}, nil)
	require.NoError(t, err)
	waited := inBackground(process.Wait)
	stopped := inBackground(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		return process.Stop(ctx)
	})
	require.NoError(t, await(t, stopped))
	require.Error(t, await(t, waited), "the signal ended the process")
	require.Error(t, process.Wait(), "each later caller gets the result also")
}

func TestDisableAndShutdownReturnWithARealProcess(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*testing.T, *Manager){
		"disable": func(t *testing.T, m *Manager) {
			err := setLocalPolicy(t, m, policyOff)
			assert.NoError(t, err)
		},
		"shutdown": func(_ *testing.T, m *Manager) { shutDown(m) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			launched := make(chan CompanionProcess, 1)
			m, err := startManager(ManagerConfig{
				SocketURL:                locallistentest.UniqueListenURL(t, "real-process"),
				CompanionShutdownTimeout: 200 * time.Millisecond,
				CompanionLauncher: func(context.Context, CompanionLaunchSpec) (CompanionProcess, error) {
					process, err := startOSCompanionCommand("/bin/sleep", []string{"30"}, nil)
					launched <- process
					return process, err
				},
			})
			require.NoError(t, err)
			err = setLocalPolicy(t, m, policyControl)
			require.NoError(t, err)
			process := await(t, launched)
			require.Eventually(t, func() bool {
				m.mu.Lock()
				defer m.mu.Unlock()
				return m.managedProc == process
			}, testWait, time.Millisecond)
			await(t, inBackground(func() struct{} { stop(t, m); return struct{}{} }))
			require.True(t, m.policyMu.TryLock())
			m.policyMu.Unlock()
			await(t, inBackground(func() struct{} { shutDown(m); return struct{}{} }))
		})
	}
}

const helperCompanionReadyFile = "LEAPMUX_TEST_COMPANION_READY_FILE"

// TestHelperCompanionIgnoresTermination is the companion of the launcher test. It
// runs only as a child process of that test.
func TestHelperCompanionIgnoresTermination(t *testing.T) {
	ready := os.Getenv(helperCompanionReadyFile)
	if ready == "" {
		t.Skip("runs only as a child process")
	}
	signal.Ignore(syscall.SIGTERM)
	require.NoError(t, os.WriteFile(ready+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600))
	require.NoError(t, os.Rename(ready+".tmp", ready))
	time.Sleep(time.Minute)
}

// startLaunchedTestCompanion starts a launcher that waits for its companion, as
// `/usr/bin/open -W` does. The end of the launcher does not end the companion.
func startLaunchedTestCompanion(t *testing.T) (*osCompanionProcess, procutil.ProcessIdentity) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	ready := filepath.Join(t.TempDir(), "ready")
	launcher, err := startOSCompanionCommand("/bin/sh",
		[]string{"-c", `"$0" -test.run='^TestHelperCompanionIgnoresTermination$' & wait`, executable},
		append(os.Environ(), helperCompanionReadyFile+"="+ready))
	require.NoError(t, err)
	launcher.launchedPath = executable
	t.Cleanup(func() { _ = launcher.cmd.Process.Kill() })
	var pid int
	require.Eventually(t, func() bool {
		content, err := os.ReadFile(ready)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(content))
		return err == nil
	}, testWait, 5*time.Millisecond)
	companion, ok := procutil.IdentifyProcess(pid)
	require.True(t, ok)
	t.Cleanup(func() { _, _ = companion.Kill() })
	return launcher, companion
}

func TestStopEndsTheCompanionThatALauncherStarted(t *testing.T) {
	t.Parallel()
	launcher, companion := startLaunchedTestCompanion(t)
	launcher.Attach(companion.PID)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	require.NoError(t, await(t, inBackground(func() error { return launcher.Stop(ctx) })))
	require.Eventually(t, func() bool { return !companion.Runs() }, testWait, time.Millisecond,
		"the companion still captures and holds inputs after the Worker reported its end")
}

func TestLauncherKeepsOnlyTheProcessThatRunsTheLaunchedCompanion(t *testing.T) {
	t.Parallel()
	process := &osCompanionProcess{launchedPath: "/bin/sleep"}
	process.Attach(os.Getpid())
	assert.True(t, process.launched.IsZero(), "Stop must never end a companion that the Worker did not launch")
	process.Attach(0)
	assert.True(t, process.launched.IsZero())

	direct := &osCompanionProcess{}
	direct.Attach(os.Getpid())
	assert.True(t, direct.launched.IsZero(), "a direct child is the companion itself")
}

func TestCompanionGetsTheSocketAndTheCodecAsArguments(t *testing.T) {
	t.Parallel()
	spec := CompanionLaunchSpec{BinaryPath: "/opt/leapmux-computer-use", SocketEndpoint: "/run/computer.sock"}
	assert.Equal(t, []string{"--socket", "/run/computer.sock"}, spec.args())
	spec.OpenH264Path = "  "
	assert.Equal(t, []string{"--socket", "/run/computer.sock"}, spec.args())
	spec.OpenH264Path = "/cache/libopenh264.so"
	assert.Equal(t, []string{"--socket", "/run/computer.sock", "--openh264", "/cache/libopenh264.so"}, spec.args())
}

// Not parallel: the lookup reads PATH.
func TestVirtualDesktopOfLinuxPrefersSway(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	assert.Empty(t, LinuxVirtualBackend())
	testutil.WriteExecutable(t, filepath.Join(dir, "Xvfb"), "#!/bin/sh\n")
	assert.Equal(t, "xvfb", LinuxVirtualBackend())
	testutil.WriteExecutable(t, filepath.Join(dir, "sway"), "#!/bin/sh\n")
	assert.Equal(t, "sway", LinuxVirtualBackend())
}
