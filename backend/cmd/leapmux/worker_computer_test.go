package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	workerdbqueries "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/accountpaths"
)

func TestApplyLocalComputerPolicy_NoRunningWorkerPersistsAndSucceeds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	cfg := &config.Config{DataDir: dataDir}

	res, err := applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, nil)
	require.NoError(t, err)
	assert.Equal(t, "control", res.LocalOptInCeiling)
	assert.Equal(t, "control", res.PolicyMode)
	assert.Equal(t, "control", res.EffectivePolicy)
	assert.True(t, res.AllowOpenH264Download, "allow_openh264_download defaults to true")
	assert.False(t, res.WorkerRunning)
	assert.False(t, res.Reloaded)

	// Verify DB row persisted cleanly and survives disable.
	row, err := workerdb.ReadComputerPolicy(ctx, cfg.DBPath())
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, row.LocalOptInCeiling)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, row.PolicyMode)
	assert.True(t, row.AllowOpenh264Download)
	assert.Positive(t, row.UpdatedAt.UnixMilli())

	// Explicit --allow-openh264-download=false persists false and subsequent enable without the flag preserves it.
	allowFalse := false
	res, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, &allowFalse)
	require.NoError(t, err)
	assert.False(t, res.AllowOpenH264Download)

	res, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, nil)
	require.NoError(t, err)
	assert.Equal(t, "observe", res.EffectivePolicy)
	assert.False(t, res.AllowOpenH264Download, "omitting --allow-openh264-download must preserve previous choice")

	// Explicit --allow-openh264-download=true re-enables it.
	allowTrue := true
	res, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, &allowTrue)
	require.NoError(t, err)
	assert.True(t, res.AllowOpenH264Download)

	res, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, nil)
	require.NoError(t, err)
	assert.Equal(t, "off", res.EffectivePolicy)
	assert.False(t, res.Reloaded)
}

func TestApplyLocalComputerPolicy_RunningWorkerLiveReloadAndUnreachableError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	cfg := &config.Config{DataDir: dataDir}

	// Open and migrate worker.db, then start a real computer.Manager on the
	// canonical SocketURLForDataDir(dataDir).
	sqlDB, err := workerdb.Open(cfg.DBPath(), sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(ctx, sqlDB))

	paths, err := lifecycle.PathsFor(dataDir)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(paths.DataLock), 0o700))
	lockFile, err := filelock.Open(paths.DataLock, false)
	require.NoError(t, err)
	require.NoError(t, filelock.Lock(ctx, lockFile))
	t.Cleanup(func() {
		_ = filelock.Unlock(lockFile)
		_ = lockFile.Close()
	})

	// 1. Worker holds DataLock, but computer IPC socket is NOT listening -> MUST fail non-zero with actionable hint!
	_, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE, nil)
	require.Error(t, err)
	cliErr := cli.FromError(err)
	assert.Equal(t, cli.CodeUnavailable, cliErr.Code)
	assert.Contains(t, cliErr.Message, "reloading the running Worker")

	// 2. The Worker can report a session problem before it launches a companion.
	const reason = "The Worker runs in Session 0."

	mgr, err := computer.NewManager(computer.ManagerConfig{
		BaseAvailability: &leapmuxv1.ComputerAvailability{Os: "windows", PhysicalUnavailableReason: reason},
		DataDir:          dataDir,
		Queries:          workerdbqueries.New(sqlDB),
		Recorder:         mediarecord.NewRecorder(mediarecord.Config{}),
	})
	require.NoError(t, err)
	t.Cleanup(func() { mgr.ShutdownWithin(9 * time.Second) })

	// Enable -> live reload succeeds and Manager reflects CONTROL immediately.
	res, err := applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, nil)
	require.NoError(t, err)
	assert.True(t, res.WorkerRunning)
	assert.True(t, res.Reloaded)
	assert.Equal(t, "control", res.EffectivePolicy)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, mgr.EffectivePolicy())

	if runtime.GOOS == "windows" {
		assert.Contains(t, res.Diagnostics, reason)
	}

	// Disable -> live reload drops Manager back to OFF immediately.
	res, err = applyLocalComputerPolicy(ctx, cfg, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, nil)
	require.NoError(t, err)
	assert.True(t, res.WorkerRunning)
	assert.True(t, res.Reloaded)
	assert.Equal(t, "off", res.EffectivePolicy)
	assert.Empty(t, res.Diagnostics)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, mgr.EffectivePolicy())
}

func TestLinuxSessionDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Linux busctl fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	env := map[string]string{}
	getenv := func(key string) string { return env[key] }
	notes := func() []string { return linuxSessionDiagnostics(t.Context(), getenv) }
	require.Len(t, notes(), 1)
	assert.Contains(t, notes()[0], "This shell has no graphical session")
	env["DISPLAY"] = ":1"
	assert.Empty(t, notes())
	env["XDG_SESSION_TYPE"] = "wayland"
	assert.Contains(t, notes(), "The desktop session has no D-Bus address.")
	env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=/fixture"
	assert.Contains(t, notes(), "Cannot check the desktop portal with busctl.")
	helper := filepath.Join(dir, "busctl")
	testutil.WriteExecutable(t, helper, "#!/bin/sh\necho 'b false'\n")
	assert.Contains(t, notes(), "The desktop portal is not running in this session.")
	testutil.WriteExecutable(t, helper, "#!/bin/sh\necho 'b true'\n")
	require.Len(t, notes(), 1)
	assert.Contains(t, notes()[0], "This shell runs in a Wayland session")
}

// computerHome gives the test a home of its own without a companion, and returns
// the default data directory of the Worker of each mode.
func computerHome(t *testing.T) (worker, soloWorker, devWorker string) {
	t.Helper()
	home := recoverHome(t)
	data := filepath.Join(home, "data", "leapmux")
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, name := range []string{"LEAPMUX_COMPUTER_BIN", "LEAPMUX_WORKER_DATA_DIR", "LEAPMUX_HUB_DATA_DIR"} {
		unsetEnv(t, name)
	}
	return filepath.Join(data, "worker"), filepath.Join(data, "solo", "worker"), filepath.Join(data, "dev", "worker")
}

// unsetEnv removes a variable for the test. An empty variable replaces a config file.
func unsetEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

// holdWorkerLock holds the lock of dataDir, as the Worker that runs from it does.
func holdWorkerLock(t *testing.T, dataDir string) *lifecycle.DirectoryLease {
	t.Helper()
	canonical, err := lifecycle.CanonicalDir(dataDir)
	require.NoError(t, err)
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(lifecycle.RoleWorker, canonical), lifecycle.RoleWorker, canonical)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lease.Close() })
	return lease
}

// startComputerWorker runs the policy part of a Worker in dataDir.
func startComputerWorker(t *testing.T, dataDir string) *computer.Manager {
	t.Helper()
	return startComputerWorkerWith(t, dataDir, nil)
}

// startComputerWorkerWith also gives the Worker a launcher of its companion.
func startComputerWorkerWith(t *testing.T, dataDir string, launcher computer.CompanionLauncher) *computer.Manager {
	t.Helper()
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	sqlDB, err := workerdb.Open(filepath.Join(dataDir, "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, workerdb.Migrate(t.Context(), sqlDB))
	holdWorkerLock(t, dataDir)
	manager, err := computer.NewManager(computer.ManagerConfig{
		BaseAvailability: &leapmuxv1.ComputerAvailability{Os: runtime.GOOS},
		DataDir:          dataDir, Queries: workerdbqueries.New(sqlDB), Recorder: mediarecord.NewRecorder(mediarecord.Config{}),
		CompanionLauncher: launcher, CompanionRestartDelay: time.Hour,
	})
	require.NoError(t, err)
	t.Cleanup(func() { manager.ShutdownWithin(9 * time.Second) })
	return manager
}

// computerData runs `daemon worker computer <args>` and returns its result.
func computerData(t *testing.T, args ...string) map[string]any {
	t.Helper()
	out := runTestCLI(t, append(append([]string{"daemon", "worker", "computer"}, args...), "--json")...)
	require.Equal(t, cli.ExitOK, out.code, out.stderr)
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.stdout), &envelope), out.stdout)
	return envelope.Data
}

// disableAnswer is the JSON of `daemon worker computer disable`.
type disableAnswer struct {
	Off     bool `json:"off"`
	Workers []struct {
		DataDir          string `json:"data_dir"`
		Off              bool   `json:"off"`
		WorkerRunning    bool   `json:"worker_running"`
		TornDownSessions int    `json:"torn_down_sessions"`
		Error            string `json:"error"`
		Hint             string `json:"hint"`
	} `json:"workers"`
	Unknown       []string `json:"unknown"`
	OtherDataDirs []string `json:"other_data_dirs"`
	Diagnostics   []string `json:"diagnostics"`
}

// disableComputerUse runs `daemon worker computer disable <args>` two times, and returns
// its JSON and its text. A second run gives the same answer.
func disableComputerUse(t *testing.T, code int, args ...string) (disableAnswer, string) {
	t.Helper()
	command := append([]string{"daemon", "worker", "computer", "disable"}, args...)
	out := runTestCLI(t, append(command, "--json")...)
	require.Equal(t, code, out.code, out.stdout+out.stderr)
	var envelope struct {
		Data disableAnswer `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.stdout), &envelope), out.stdout)
	require.Equal(t, code == cli.ExitOK, envelope.Data.Off)
	text := runTestCLI(t, command...)
	require.Equal(t, code, text.code, text.stdout+text.stderr)
	assert.Equal(t, code != cli.ExitOK, strings.Contains(text.stdout, "This machine can still permit Computer Use"), text.stdout)
	return envelope.Data, text.stdout
}

// requireDisabled checks that the command turned Computer Use off in these Workers, and in
// no other one.
func requireDisabled(t *testing.T, answer disableAnswer, dataDirs ...string) {
	t.Helper()
	var off []string
	for _, worker := range answer.Workers {
		if worker.Off {
			off = append(off, worker.DataDir)
		}
	}
	require.ElementsMatch(t, dataDirs, off)
}

func TestComputerPolicyCommandsActOnTheWorkerThatRuns(t *testing.T) {
	const control, off = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	for _, mode := range []string{"solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			worker, dataDir, devWorker := computerHome(t)
			if mode == "dev" {
				dataDir = devWorker
			}
			manager := startComputerWorker(t, dataDir)

			enabled := computerData(t, "enable", "--mode", "control")
			assert.Equal(t, dataDir, enabled["data_dir"])
			assert.Equal(t, true, enabled["reloaded"])
			assert.Equal(t, control, manager.EffectivePolicy())
			checked := computerData(t, "check")
			assert.Equal(t, dataDir, checked["data_dir"])
			assert.Equal(t, "control", checked["effective_policy"])
			assert.Equal(t, true, checked["worker_running"])
			assert.Equal(t, true, checked["answered_by_worker"])

			disabled, text := disableComputerUse(t, cli.ExitOK)
			requireDisabled(t, disabled, dataDir)
			assert.True(t, disabled.Workers[0].WorkerRunning)
			assert.Contains(t, text, dataDir)
			assert.Equal(t, off, manager.EffectivePolicy())
			assert.NoFileExists(t, filepath.Join(worker, "worker.db"), "the command used the directory of another Worker")
		})
	}
}

func TestComputerDisableTurnsItOffInEachWorker(t *testing.T) {
	const control, off = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	enableEach := func(t *testing.T, dataDirs ...string) {
		t.Helper()
		for _, dataDir := range dataDirs {
			computerData(t, "enable", "--mode", "control", "--data-dir", dataDir)
		}
	}
	saved := func(t *testing.T, dataDir string) any {
		t.Helper()
		return computerData(t, "check", "--data-dir", dataDir)["effective_policy"]
	}

	t.Run("two Workers run", func(t *testing.T) {
		worker, soloWorker, _ := computerHome(t)
		managers := []*computer.Manager{startComputerWorker(t, worker), startComputerWorker(t, soloWorker)}
		enableEach(t, worker, soloWorker)
		disabled, text := disableComputerUse(t, cli.ExitOK, "--data-dir", worker)
		requireDisabled(t, disabled, worker)
		assert.Equal(t, []string{soloWorker}, disabled.OtherDataDirs)
		assert.Contains(t, text, soloWorker, "the output must state the Worker that keeps its policy")
		assert.Equal(t, off, managers[0].EffectivePolicy())
		assert.Equal(t, control, managers[1].EffectivePolicy())

		enableEach(t, worker)
		disabled, _ = disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, worker, soloWorker)
		assert.Empty(t, disabled.OtherDataDirs)
		for _, manager := range managers {
			assert.Equal(t, off, manager.EffectivePolicy())
		}
	})

	t.Run("two stopped Workers", func(t *testing.T) {
		worker, soloWorker, _ := computerHome(t)
		enableEach(t, worker, soloWorker)
		disabled, _ := disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, worker, soloWorker)
		for _, dataDir := range []string{worker, soloWorker} {
			assert.Equal(t, "off", saved(t, dataDir))
		}
	})

	t.Run("one stopped Worker", func(t *testing.T) {
		worker, soloWorker, _ := computerHome(t)
		enableEach(t, soloWorker)
		disabled, _ := disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, soloWorker)
		assert.False(t, disabled.Workers[0].WorkerRunning)
		assert.Equal(t, "off", saved(t, soloWorker))
		assert.NoDirExists(t, worker)
	})

	t.Run("no Worker", func(t *testing.T) {
		worker, _, _ := computerHome(t)
		for _, args := range [][]string{nil, {"--data-dir", t.TempDir()}} {
			out := runTestCLI(t, append([]string{"daemon", "worker", "computer", "disable"}, args...)...)
			require.Equal(t, cli.ExitNotFound, out.code, out.stdout+out.stderr)
			assert.Contains(t, out.stderr, "--data-dir")
		}
		assert.NoDirExists(t, worker)
	})

	t.Run("a Worker that does not take the change", func(t *testing.T) {
		worker, soloWorker, devWorker := computerHome(t)
		managers := []*computer.Manager{startComputerWorker(t, worker), startComputerWorker(t, devWorker)}
		enableEach(t, worker, devWorker)
		holdWorkerLock(t, soloWorker) // It runs, and nobody answers for it.
		disabled, text := disableComputerUse(t, cli.ExitFailure)
		requireDisabled(t, disabled, worker, devWorker)
		require.Len(t, disabled.Workers, 3)
		for _, answered := range disabled.Workers {
			assert.Equal(t, answered.DataDir != soloWorker, answered.Off)
			if answered.DataDir == soloWorker {
				assert.True(t, answered.WorkerRunning)
				assert.Contains(t, answered.Error, "the policy was saved")
				assert.Contains(t, answered.Hint, "restart this Worker")
				assert.Contains(t, text, answered.Error)
				assert.Contains(t, text, answered.Hint)
			}
		}
		for _, manager := range managers {
			assert.Equal(t, off, manager.EffectivePolicy())
		}
		// The person can also select the failed one.
		disabled, _ = disableComputerUse(t, cli.ExitFailure, "--data-dir", soloWorker)
		requireDisabled(t, disabled)
	})

	t.Run("a Worker whose database does not open", func(t *testing.T) {
		worker, soloWorker, _ := computerHome(t)
		enableEach(t, worker)
		require.NoError(t, os.MkdirAll(filepath.Join(soloWorker, "worker.db"), 0o700))
		disabled, text := disableComputerUse(t, cli.ExitFailure)
		requireDisabled(t, disabled, worker)
		assert.Contains(t, text, "run the command again with "+dataDirOption(soloWorker))
	})
}

// With more than one Worker, a person must say which one may permit control.
func TestComputerEnableAndCheckStopWithTwoWorkers(t *testing.T) {
	worker, soloWorker, _ := computerHome(t)
	managers := []*computer.Manager{startComputerWorker(t, worker), startComputerWorker(t, soloWorker)}
	for _, args := range [][]string{{"enable", "--mode", "control"}, {"check"}} {
		out := runTestCLI(t, append([]string{"daemon", "worker", "computer"}, args...)...)
		assert.Equal(t, cli.ExitUsage, out.code, out.stdout+out.stderr)
		assert.Contains(t, out.stderr, dataDirOption(worker))
		assert.Contains(t, out.stderr, dataDirOption(soloWorker))
	}
	for _, manager := range managers {
		assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, manager.EffectivePolicy())
	}
}

func TestComputerEnableOnAFreshHostUsesTheStandaloneWorker(t *testing.T) {
	worker, _, _ := computerHome(t)
	enabled := computerData(t, "enable")
	assert.Equal(t, worker, enabled["data_dir"])
	assert.Equal(t, "control", enabled["effective_policy"])
	assert.Equal(t, false, enabled["worker_running"])
}

// The owner permits this on the machine, so the command says it there also.
func TestComputerEnableStatesWhatAnAgentWithControlCanDo(t *testing.T) {
	computerHome(t)
	run := func(args ...string) string {
		t.Helper()
		out := runTestCLI(t, append([]string{"daemon", "worker", "computer"}, args...)...)
		require.Equal(t, cli.ExitOK, out.code, out.stderr)
		return strings.Join(strings.Fields(out.stdout), " ")
	}
	const prompts, unlock = "can answer password and administrator prompts", "can unlock the screen when it knows the password"
	for _, text := range []string{run("enable", "--help"), run("enable", "--mode", "control"), run("enable")} {
		assert.Contains(t, text, prompts)
		assert.Contains(t, text, unlock)
	}
	assert.NotContains(t, run("enable", "--mode", "observe"), prompts)
	assert.NotContains(t, run("disable"), prompts)
}

func TestComputerEnableWithoutAModeKeepsTheSavedMode(t *testing.T) {
	computerHome(t)
	computerData(t, "enable", "--mode", "observe")
	enabled := computerData(t, "enable", "--allow-openh264-download=false")
	assert.Equal(t, "observe", enabled["local_opt_in_ceiling"])
	assert.Equal(t, "observe", enabled["policy_mode"])
	assert.Equal(t, false, enabled["allow_openh264_download"])
	assert.Equal(t, "control", computerData(t, "enable", "--mode", "control")["effective_policy"])
	assert.Equal(t, "control", computerData(t, "enable")["effective_policy"])
	computerData(t, "disable")
	assert.Equal(t, "control", computerData(t, "enable")["effective_policy"])
}

func TestComputerEnableWithoutAModeKeepsARemoteReduction(t *testing.T) {
	worker, _, _ := computerHome(t)
	computerData(t, "enable", "--mode", "control")
	sqlDB, err := workerdb.Open(filepath.Join(worker, "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.ExecContext(t.Context(), "UPDATE computer_policy SET policy_mode = 2")
	require.NoError(t, err)
	enabled := computerData(t, "enable")
	assert.Equal(t, "control", enabled["local_opt_in_ceiling"])
	assert.Equal(t, "observe", enabled["effective_policy"])
}

func TestComputerPolicyChangeIsAtomic(t *testing.T) {
	worker, _, _ := computerHome(t)
	computerData(t, "enable", "--mode", "observe")
	sqlDB, err := workerdb.Open(filepath.Join(worker, "worker.db"), sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.ExecContext(t.Context(), `CREATE TRIGGER refuse_download BEFORE UPDATE OF allow_openh264_download ON computer_policy
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	require.NoError(t, err)
	out := runTestCLI(t, "daemon", "worker", "computer", "enable", "--mode", "control", "--allow-openh264-download=false")
	require.NotEqual(t, cli.ExitOK, out.code)
	assert.Equal(t, "observe", computerData(t, "check")["effective_policy"])
}

// The first start of a Worker and a command can create one database at the same moment.
// Real processes show that the lock also works between them.
func TestComputerEnableSharesANewDatabaseWithOtherProcesses(t *testing.T) {
	const rounds, processes = 3, 4
	for round := range rounds {
		computerHome(t)
		outputs := make([]string, processes)
		var wg sync.WaitGroup
		for i := range processes {
			wg.Go(func() {
				code, stdout, stderr := runMain(t, []string{"daemon", "worker", "computer", "enable", "--mode", "control"})
				if code != cli.ExitOK {
					outputs[i] = stdout + stderr
				}
			})
		}
		wg.Wait()
		for _, output := range outputs {
			require.Empty(t, output, "round %d", round)
		}
		assert.Equal(t, "control", computerData(t, "check")["effective_policy"])
	}
}

func TestComputerCheckReportsAnUnknownState(t *testing.T) {
	worker, _, _ := computerHome(t)
	paths, err := lifecycle.PathsFor(worker)
	require.NoError(t, err)
	// A directory is neither a lock file nor a database.
	require.NoError(t, os.MkdirAll(paths.DataLock, 0o700))
	require.NoError(t, os.MkdirAll(filepath.Join(worker, "worker.db"), 0o700))
	checked := computerData(t, "check", "--data-dir", worker)
	assert.Nil(t, checked["worker_running"])
	assert.Equal(t, "unknown", checked["effective_policy"])
	notes := fmt.Sprint(checked["diagnostics"])
	assert.Contains(t, notes, paths.DataLock)
	assert.Contains(t, notes, "worker.db")
	assert.NotContains(t, notes, "currently OFF")
	assert.Contains(t, runTestCLI(t, "daemon", "worker", "computer", "check", "--data-dir", worker).stdout, "worker_running=unknown")
	assert.NotEqual(t, cli.ExitOK, runTestCLI(t, "daemon", "worker", "computer", "disable").code)
}

// answerAsWorker holds the lock of dataDir and answers each local command with available,
// as the Worker that runs there does.
func answerAsWorker(t *testing.T, dataDir string, available *leapmuxv1.ComputerAvailability) {
	t.Helper()
	holdWorkerLock(t, dataDir)
	socketURL, err := computer.SocketURLForDataDir(dataDir)
	require.NoError(t, err)
	listener, err := locallisten.Listen(socketURL)
	require.NoError(t, err)
	answered := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		<-answered
	})
	answer := func(conn net.Conn) error {
		defer func() { _ = conn.Close() }()
		if err := conn.SetDeadline(time.Now().Add(computerAnswerTimeout)); err != nil {
			return err
		}
		// The size of a message in 4 bytes stands before each message.
		var size [4]byte
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return err
		}
		body := make([]byte, binary.BigEndian.Uint32(size[:]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return err
		}
		var request computeripcv1.IpcEnvelope
		if err := proto.Unmarshal(body, &request); err != nil {
			return err
		}
		if request.GetGetAvailability() == nil {
			return fmt.Errorf("the command sent %T", request.GetBody())
		}
		reply, err := proto.Marshal(&computeripcv1.IpcEnvelope{RequestId: request.GetRequestId(), Body: &computeripcv1.IpcEnvelope_GetAvailabilityResp{
			GetAvailabilityResp: &computeripcv1.GetAvailabilityResponse{Availability: available},
		}})
		if err != nil {
			return err
		}
		_, err = conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(reply))), reply...))
		return err
	}
	go func() {
		defer close(answered)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			assert.NoError(t, answer(conn))
		}
	}()
}

// computerShellWithoutSession removes the graphical session from the environment of the
// command, as a shell over SSH has none.
func computerShellWithoutSession(t *testing.T) {
	t.Helper()
	for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY", "XDG_SESSION_TYPE", "DBUS_SESSION_BUS_ADDRESS"} {
		unsetEnv(t, name)
	}
}

// The Worker has a session, an environment and a program of its own, so only the Worker
// knows its companion and its modes.
func TestComputerCheckReportsWhatTheRunningWorkerKnows(t *testing.T) {
	const control, off = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	const install = "https://leapmux.dev/download/"
	check := func(t *testing.T, available *leapmuxv1.ComputerAvailability) (checked map[string]any, notes, text string) {
		t.Helper()
		worker, _, _ := computerHome(t)
		computerShellWithoutSession(t)
		answerAsWorker(t, worker, available)
		checked = computerData(t, "check")
		assert.Equal(t, worker, checked["data_dir"])
		assert.Equal(t, true, checked["worker_running"])
		assert.Equal(t, true, checked["answered_by_worker"])
		out := runTestCLI(t, "daemon", "worker", "computer", "check")
		require.Equal(t, cli.ExitOK, out.code, out.stderr)
		return checked, fmt.Sprint(checked["diagnostics"]), out.stdout
	}

	t.Run("a physical desktop, and a shell without one", func(t *testing.T) {
		checked, notes, text := check(t, &leapmuxv1.ComputerAvailability{
			Os: "linux", CompanionInstalled: true, CompanionConnected: true,
			ScreenRecordingGranted: true, AccessibilityGranted: true, VirtualModeAvailable: true, VirtualBackend: "sway",
			EffectivePolicy: control, LocalOptInCeiling: control, Openh264DownloadAllowed: true,
		})
		assert.Equal(t, "available", checked["physical_mode"])
		assert.Equal(t, "sway", checked["virtual_backend"])
		assert.Equal(t, true, checked["companion_found"])
		assert.Equal(t, true, checked["companion_connected"])
		assert.Equal(t, "control", checked["effective_policy"])
		assert.NotContains(t, notes, "irtual", "the command advised the virtual mode")
		assert.NotContains(t, notes, "session")
		assert.NotContains(t, notes, "currently OFF", "the policy of the Worker applies")
		assert.Contains(t, text, "Physical mode: available")
		assert.Contains(t, text, "Companion: found=true connected=true")
	})

	t.Run("a background Worker knows why it cannot reach the desktop", func(t *testing.T) {
		const reason = "The Worker runs in Session 0."
		checked, notes, text := check(t, &leapmuxv1.ComputerAvailability{
			Os: "windows", CompanionInstalled: true, PhysicalUnavailableReason: reason,
			EffectivePolicy: control, LocalOptInCeiling: control,
		})
		assert.Equal(t, "unavailable", checked["physical_mode"])
		assert.NotContains(t, notes, "cannot tell")
		assert.Contains(t, text, "Physical mode: unavailable ("+reason+")")
	})

	t.Run("no physical mode, with its reason", func(t *testing.T) {
		const reason = "synthetic reason of the companion"
		checked, notes, text := check(t, &leapmuxv1.ComputerAvailability{
			Os: "linux", CompanionInstalled: true, CompanionConnected: true, PhysicalUnavailableReason: reason,
			EffectivePolicy: control, LocalOptInCeiling: control, Diagnostics: []string{"synthetic note of the companion"},
		})
		assert.Equal(t, "unavailable", checked["physical_mode"])
		assert.Equal(t, reason, checked["physical_unavailable_reason"])
		assert.Equal(t, "none", checked["virtual_backend"])
		assert.Contains(t, notes, "synthetic note of the companion")
		assert.Contains(t, text, "Physical mode: unavailable ("+reason+")")
	})

	for name, available := range map[string]*leapmuxv1.ComputerAvailability{
		"no permission to capture the screen":   {AccessibilityGranted: true, ScreenRecordingHelp: "synthetic help"},
		"no permission to control applications": {ScreenRecordingGranted: true, AccessibilityHelp: "synthetic help"},
	} {
		t.Run(name, func(t *testing.T) {
			available.Os, available.CompanionInstalled, available.CompanionConnected = "darwin", true, true
			available.EffectivePolicy, available.LocalOptInCeiling = control, control
			checked, notes, _ := check(t, available)
			assert.Equal(t, "unavailable", checked["physical_mode"])
			assert.Contains(t, notes, "synthetic help")
			assert.NotContains(t, checked, "virtual_backend", "only Linux has a virtual mode")
		})
	}

	t.Run("no companion runs, because Computer Use is off", func(t *testing.T) {
		checked, notes, _ := check(t, &leapmuxv1.ComputerAvailability{
			Os: "linux", CompanionInstalled: true, VirtualModeAvailable: true, VirtualBackend: "xvfb", EffectivePolicy: off, LocalOptInCeiling: off,
		})
		assert.Equal(t, "unknown", checked["physical_mode"])
		assert.Equal(t, false, checked["companion_connected"])
		assert.Contains(t, notes, "only while Computer Use is on")
		assert.Contains(t, notes, "currently OFF")
		assert.NotContains(t, notes, install)
	})

	t.Run("no companion is installed", func(t *testing.T) {
		checked, notes, _ := check(t, &leapmuxv1.ComputerAvailability{Os: "linux", EffectivePolicy: control, LocalOptInCeiling: control})
		assert.Equal(t, false, checked["companion_found"])
		assert.Contains(t, notes, install)
	})
}

// The command cannot answer for a Worker that runs and does not answer.
func TestComputerCheckStatesThatTheRunningWorkerDidNotAnswer(t *testing.T) {
	worker, _, _ := computerHome(t)
	computerShellWithoutSession(t)
	holdWorkerLock(t, worker)
	checked := computerData(t, "check")
	assert.Equal(t, true, checked["worker_running"])
	assert.Equal(t, false, checked["answered_by_worker"])
	assert.Nil(t, checked["companion_connected"])
	assert.Equal(t, "unknown", checked["physical_mode"])
	assert.NotContains(t, checked, "virtual_backend")
	notes := fmt.Sprint(checked["diagnostics"])
	assert.Contains(t, notes, "did not answer")
	assert.Contains(t, notes, "leapmux doctor --computer")
	assert.NotContains(t, notes, "only the virtual mode")
}

func TestComputerCheckWithoutARunningWorkerStatesThatItInspectsThisShell(t *testing.T) {
	computerHome(t)
	computerShellWithoutSession(t)
	checked := computerData(t, "check")
	assert.Equal(t, false, checked["worker_running"])
	assert.Equal(t, false, checked["answered_by_worker"])
	assert.Equal(t, "unknown", checked["physical_mode"])
	notes := fmt.Sprint(checked["diagnostics"])
	assert.Contains(t, notes, computer.MissingCompanionHelp(runtime.GOOS))
	assert.Contains(t, notes, "LEAPMUX_COMPUTER_BIN")
	assert.NotContains(t, notes, "leapmux doctor --computer", "no Worker can answer")
	if runtime.GOOS == "linux" {
		assert.Contains(t, notes, "This shell has no graphical session")
		assert.Contains(t, notes, "this shell finds neither sway nor Xvfb")
		assert.Equal(t, "none", checked["virtual_backend"])
	}
}

func TestComputerCheckGivesTheEnableCommandOfTheChosenWorker(t *testing.T) {
	_, soloWorker, _ := computerHome(t)
	const enable = "leapmux daemon worker computer enable --mode control"
	assert.Contains(t, computerData(t, "check")["diagnostics"], "Computer Use is currently OFF; run `"+enable+"` to opt in")
	assert.Contains(t, computerData(t, "check", "--data-dir", soloWorker)["diagnostics"],
		"Computer Use is currently OFF; run `"+enable+" "+dataDirOption(soloWorker)+"` to opt in",
		"without --data-dir, the command changes the default Worker")
}

func TestComputerInstallRefusesFlagsThatItWouldIgnore(t *testing.T) {
	computerHome(t)
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")
	cases := [][]string{
		{"--source", source, "--url", "https://example.invalid/companion", "--sha256", "00"},
		{"--source", source, "--sha256", "00"},
		{"--source", source, "--bzip2"},
		{"--source", source, "--launch-agent-dir", t.TempDir()},
		{"--source", ""},
		{"--url", "https://example.invalid/companion"},
		{"--source", source, "--launch-agent", "--systemd-user-unit"},
	}
	if runtime.GOOS != "darwin" {
		cases = append(cases, []string{"--source", source, "--launch-agent"})
	}
	if runtime.GOOS != "linux" {
		cases = append(cases, []string{"--source", source, "--systemd-user-unit"})
	}
	dir := filepath.Join(t.TempDir(), "target")
	for _, args := range cases {
		out := runTestCLI(t, append([]string{"daemon", "worker", "computer", "install", "--dir", dir}, args...)...)
		assert.Equal(t, cli.ExitUsage, out.code, "%v: %s", args, out.stdout+out.stderr)
	}
	assert.NoDirExists(t, dir)
}

// installedCompanion returns the path at which an install into dir puts the companion.
func installedCompanion(dir string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(dir, "LeapMux Computer Use.app", "Contents", "MacOS", "leapmux-computer-use")
	}
	return filepath.Join(dir, computer.DefaultCompanionBinaryName())
}

func TestComputerInstallStatesHowTheWorkerFindsTheCompanion(t *testing.T) {
	computerHome(t)
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")
	want, err := os.ReadFile(source)
	require.NoError(t, err)

	installed := computerData(t, "install", "--source", source)
	assert.Equal(t, installedCompanion(computer.DefaultCompanionInstallDir()), installed["executable"])
	assert.NotContains(t, installed, "worker_environment")
	assert.Equal(t, installed["executable"], computerData(t, "check")["companion_path"])

	// The companion of the default directory does not answer for another directory.
	dir := t.TempDir()
	missing := runTestCLI(t, "daemon", "worker", "computer", "install", "--dir", dir)
	assert.Equal(t, cli.ExitNotFound, missing.code)
	installed = computerData(t, "install", "--source", source, "--dir", dir)
	executable := installedCompanion(dir)
	assert.Equal(t, executable, installed["executable"])
	assert.Equal(t, "LEAPMUX_COMPUTER_BIN="+executable, installed["worker_environment"])
	got, err := os.ReadFile(executable)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	found := runTestCLI(t, "daemon", "worker", "computer", "install", "--dir", dir)
	require.Equal(t, cli.ExitOK, found.code, found.stderr)
	assert.Contains(t, found.stdout, "LEAPMUX_COMPUTER_BIN="+executable)
}

// awaitCompanionLaunch returns the next value that a launcher sent to launches.
func awaitCompanionLaunch(t *testing.T, launches <-chan string) string {
	t.Helper()
	select {
	case dataDir := <-launches:
		return dataDir
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("no Worker started the companion")
		return ""
	}
}

// runningCompanion is a companion process that runs until the Worker stops it.
type runningCompanion struct {
	ended chan struct{}
	end   func()
}

func newRunningCompanion() *runningCompanion {
	ended := make(chan struct{})
	return &runningCompanion{ended: ended, end: sync.OnceFunc(func() { close(ended) })}
}

func (c *runningCompanion) Wait() error {
	<-c.ended
	return nil
}

func (c *runningCompanion) Attach(int) {}

func (c *runningCompanion) Stop(context.Context) error {
	c.end()
	return nil
}

func TestComputerInstallStatesThatARunningCompanionKeepsItsVersion(t *testing.T) {
	worker, _, _ := computerHome(t)
	launches := make(chan string, 8)
	startComputerWorkerWith(t, worker, func(context.Context, computer.CompanionLaunchSpec) (computer.CompanionProcess, error) {
		launches <- worker
		return newRunningCompanion(), nil
	})
	computerData(t, "enable", "--mode", "control")
	awaitCompanionLaunch(t, launches)
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")

	out := runTestCLI(t, "daemon", "worker", "computer", "install", "--source", source)
	require.Equal(t, cli.ExitOK, out.code, out.stderr)
	assert.Contains(t, out.stdout, worker)
	assert.Contains(t, out.stdout, "until you restart the Worker")

	// Only the stop of the first companion permits a second start, so one more start
	// here is one that the install caused.
	computerData(t, "disable")
	computerData(t, "enable")
	awaitCompanionLaunch(t, launches)
	assert.Empty(t, launches, "the install started a companion beside the one that runs")
}

func TestComputerInstallMakesEachRunningWorkerStartTheCompanion(t *testing.T) {
	worker, soloWorker, devWorker := computerHome(t)
	launches := make(chan string, 8)
	for _, dataDir := range []string{worker, soloWorker} {
		startComputerWorkerWith(t, dataDir, func(context.Context, computer.CompanionLaunchSpec) (computer.CompanionProcess, error) {
			launches <- dataDir
			return nil, errors.New("no companion in this test")
		})
		computerData(t, "enable", "--mode", "control", "--data-dir", dataDir)
	}
	awaitLaunch := func() string {
		t.Helper()
		return awaitCompanionLaunch(t, launches)
	}
	assert.ElementsMatch(t, []string{worker, soloWorker}, []string{awaitLaunch(), awaitLaunch()}, "each Worker fails, and it waits an hour")
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")

	installed := computerData(t, "install", "--source", source)
	assert.ElementsMatch(t, []any{worker, soloWorker}, installed["notified_data_dirs"], "a Worker that does not run needs no message")
	assert.NotContains(t, installed, "diagnostics")
	assert.ElementsMatch(t, []string{worker, soloWorker}, []string{awaitLaunch(), awaitLaunch()})

	installed = computerData(t, "install", "--data-dir", soloWorker)
	assert.Equal(t, []any{soloWorker}, installed["notified_data_dirs"])
	assert.Equal(t, soloWorker, awaitLaunch())
	assert.Contains(t, runTestCLI(t, "daemon", "worker", "computer", "install").stdout, soloWorker)

	elsewhere := filepath.Join(os.Getenv("HOME"), "elsewhere")
	startComputerWorker(t, elsewhere)
	installed = computerData(t, "install")
	assert.ElementsMatch(t, []any{worker, soloWorker, elsewhere}, installed["notified_data_dirs"])
	awaitLaunch()
	awaitLaunch()

	// The companion is installed, although this Worker does not answer.
	holdWorkerLock(t, devWorker)
	installed = computerData(t, "install", "--data-dir", devWorker)
	assert.NotContains(t, installed, "notified_data_dirs")
	assert.Contains(t, fmt.Sprint(installed["diagnostics"]), devWorker)
}

func TestComputerInstallNeedsADirectoryForAnAccountWithoutAHome(t *testing.T) {
	computerHome(t)
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")
	for _, name := range []string{"XDG_CACHE_HOME", "LOCALAPPDATA", "HOME", "USERPROFILE"} {
		t.Setenv(name, "")
	}
	_, err := installWorkerComputerCompanion(t.Context(), &workerComputerInstallFlags{source: source}, nil)
	require.ErrorContains(t, err, "--dir")
	dir := t.TempDir()
	result, err := installWorkerComputerCompanion(t.Context(), &workerComputerInstallFlags{source: source, dir: dir}, nil)
	require.NoError(t, err)
	assert.Equal(t, installedCompanion(dir), result.Executable)
}

func TestComputerInstallWritesTheLaunchAgentOfTheWorkerThatRuns(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has LaunchAgents")
	}
	_, soloWorker, _ := computerHome(t)
	holdWorkerLock(t, soloWorker)
	source := filepath.Join(t.TempDir(), "companion")
	testutil.WriteExecutable(t, source, "#!/bin/sh\n")
	agents := t.TempDir()
	out := runTestCLI(t, "daemon", "worker", "computer", "install", "--source", source, "--launch-agent", "--launch-agent-dir", agents)
	require.Equal(t, cli.ExitOK, out.code, out.stderr)
	plist := filepath.Join(agents, "dev.leapmux.computer.plist")
	assert.Contains(t, out.stdout, plist)
	assert.Contains(t, out.stdout, "launchctl bootstrap")
	content, err := os.ReadFile(plist)
	require.NoError(t, err)
	socketURL, err := computer.SocketURLForDataDir(soloWorker)
	require.NoError(t, err)
	endpoint, err := computer.CompanionSocketEndpoint(socketURL)
	require.NoError(t, err)
	assert.Contains(t, string(content), endpoint)
}

// The Worker starts only the app bundle on macOS, so a bare executable is no companion.
func TestComputerCheckAndInstallIgnoreABareExecutableOnMacOS(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS needs an app bundle")
	}
	computerHome(t)
	bare := filepath.Join(t.TempDir(), "leapmux-computer-use")
	testutil.WriteExecutable(t, bare, "#!/bin/sh\n")
	t.Setenv("LEAPMUX_COMPUTER_BIN", bare)
	quoted := shellquote.ForOS(runtime.GOOS).Quote(bare)
	checked := computerData(t, "check")
	assert.Equal(t, false, checked["companion_found"])
	assert.NotContains(t, checked, "companion_path")
	assert.Contains(t, fmt.Sprint(checked["diagnostics"]), "install --source "+quoted)
	out := runTestCLI(t, "daemon", "worker", "computer", "install")
	assert.Equal(t, cli.ExitNotFound, out.code)
	assert.Contains(t, out.stderr, "install --source "+quoted)
}

func TestSelectLocalWorkerKnowsEachPlaceOfAWorker(t *testing.T) {
	for _, sshDirectory := range []string{"hubs/0123456789abcdef", "ephemeral/run1"} {
		t.Run(sshDirectory, func(t *testing.T) {
			worker, _, _ := computerHome(t)
			sshWorker := sshWorkerDirectory(t, sshDirectory)
			holdWorkerLock(t, sshWorker)
			selected, err := selectLocalWorker(workerDirectory{path: worker})
			require.NoError(t, err)
			assert.Equal(t, sshWorker, selected.dataDir)
			assert.True(t, selected.running)
			assert.Empty(t, selected.others)
		})
	}

	t.Run("the config file of the mode solo moves its data directory", func(t *testing.T) {
		worker, soloWorker, _ := computerHome(t)
		home := os.Getenv("HOME")
		moved := filepath.Join(home, "srv", "solo")
		writeDefaultConfig(t, home, "solo", "data_dir: "+filepath.ToSlash(moved)+"\n")
		directories, err := localWorkerDirectories(worker)
		require.NoError(t, err)
		assert.Contains(t, directories, filepath.Join(moved, "worker"))
		assert.NotContains(t, directories, soloWorker)
	})
}

// sshWorkerDirectory creates the data directory of an SSH Worker in the home of the test.
func sshWorkerDirectory(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), ".local", "share", "leapmux", "ssh-worker", filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	return dir
}

func TestComputerDisableReachesATemporarySSHWorkerThatRuns(t *testing.T) {
	worker, _, _ := computerHome(t)
	computerData(t, "enable", "--mode", "control")
	temporary := sshWorkerDirectory(t, "ephemeral/run1")
	manager := startComputerWorker(t, temporary)
	computerData(t, "enable", "--mode", "control", "--data-dir", temporary)

	disabled, _ := disableComputerUse(t, cli.ExitOK)
	requireDisabled(t, disabled, temporary, worker)
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, manager.EffectivePolicy())
}

// A Worker can run from a directory that is in no usual place. LeapMux started it over
// SSH with a remote data directory of its own, or a person gave it --data-dir.
func TestComputerDisableFindsAWorkerWithADirectoryOfItsOwn(t *testing.T) {
	const control, off = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	start := func(t *testing.T) (ordinary, elsewhere string, manager *computer.Manager) {
		t.Helper()
		ordinary, _, _ = computerHome(t)
		elsewhere = filepath.Join(os.Getenv("HOME"), "fast", "leapmux", "hubs", "0123456789abcdef")
		manager = startComputerWorker(t, elsewhere)
		computerData(t, "enable", "--mode", "control", "--data-dir", elsewhere)
		require.Equal(t, control, manager.EffectivePolicy())
		return ordinary, elsewhere, manager
	}

	t.Run("the ordinary Worker does not exist", func(t *testing.T) {
		ordinary, elsewhere, manager := start(t)
		disabled, _ := disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, elsewhere)
		assert.Equal(t, off, manager.EffectivePolicy())
		assert.NoDirExists(t, ordinary)
	})

	t.Run("the ordinary Worker is stopped", func(t *testing.T) {
		ordinary, elsewhere, manager := start(t)
		computerData(t, "enable", "--mode", "control", "--data-dir", ordinary)
		disabled, _ := disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, elsewhere, ordinary)
		assert.Equal(t, off, manager.EffectivePolicy())
	})

	t.Run("the ordinary Worker runs", func(t *testing.T) {
		ordinary, elsewhere, manager := start(t)
		ordinaryManager := startComputerWorker(t, ordinary)
		computerData(t, "enable", "--mode", "control", "--data-dir", ordinary)
		disabled, _ := disableComputerUse(t, cli.ExitOK, "--data-dir", ordinary)
		requireDisabled(t, disabled, ordinary)
		assert.Equal(t, []string{elsewhere}, disabled.OtherDataDirs)
		assert.Equal(t, control, manager.EffectivePolicy())
		disabled, _ = disableComputerUse(t, cli.ExitOK)
		requireDisabled(t, disabled, ordinary, elsewhere)
		assert.Equal(t, off, manager.EffectivePolicy())
		assert.Equal(t, off, ordinaryManager.EffectivePolicy())
	})
}

// The records of such a Worker are elsewhere, so the command cannot know it. The output
// states where the command looked.
func TestComputerDisableStatesWhereItLooked(t *testing.T) {
	ordinary, _, _ := computerHome(t)
	manager := startComputerWorker(t, filepath.Join(os.Getenv("HOME"), "elsewhere"))
	otherState := filepath.Join(os.Getenv("HOME"), "other-state")
	t.Setenv("XDG_STATE_HOME", otherState)
	records := filepath.Join(otherState, "leapmux", "worker-directories")

	missed := runTestCLI(t, "daemon", "worker", "computer", "disable")
	assert.Equal(t, cli.ExitNotFound, missed.code)
	for _, want := range []string{ordinary, records, "XDG_STATE_HOME", "--data-dir"} {
		assert.Contains(t, missed.stderr, want)
	}

	computerData(t, "enable", "--mode", "control")
	require.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, manager.EffectivePolicy(), "the command found a Worker that it cannot know")
	changed := runTestCLI(t, "daemon", "worker", "computer", "disable")
	require.Equal(t, cli.ExitOK, changed.code, changed.stderr)
	assert.Contains(t, changed.stdout, records)
	assert.Contains(t, changed.stdout, "XDG_STATE_HOME")
	chosen := runTestCLI(t, "daemon", "worker", "computer", "disable", "--data-dir", ordinary)
	assert.NotContains(t, chosen.stdout, "XDG_STATE_HOME", "the person selected the Worker, so the command did not search")
}

// A person who wants to stop an agent now must not wait for the repair of a record. The
// command turns off what it finds, and never says that Computer Use is off everywhere.
func TestComputerDisableTellsWhichWorkerItCannotFind(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T) (path string){
		"a record that it cannot read": breakWorkerRecord,
		"a place that it cannot list": func(t *testing.T) string {
			hubs := sshWorkerDirectory(t, "hubs")
			require.NoError(t, os.Remove(hubs))
			require.NoError(t, os.WriteFile(hubs, nil, 0o600))
			return hubs
		},
	} {
		t.Run(name, func(t *testing.T) {
			ordinary, _, _ := computerHome(t)
			computerData(t, "enable", "--mode", "control")
			path := damage(t)

			for _, args := range [][]string{{"enable", "--mode", "observe"}, {"check"}} {
				out := runTestCLI(t, append([]string{"daemon", "worker", "computer"}, args...)...)
				assert.Equal(t, cli.ExitUnavailable, out.code, out.stdout+out.stderr)
				assert.Contains(t, out.stderr, path)
				assert.Contains(t, out.stderr, "--data-dir")
			}
			checked := computerData(t, "check", "--data-dir", ordinary)
			assert.Equal(t, "control", checked["effective_policy"])
			assert.Contains(t, fmt.Sprint(checked["diagnostics"]), path)

			disabled, _ := disableComputerUse(t, cli.ExitOK, "--data-dir", ordinary)
			requireDisabled(t, disabled, ordinary)
			assert.Contains(t, fmt.Sprint(disabled.Diagnostics), path)
			computerData(t, "enable", "--mode", "control", "--data-dir", ordinary)

			soloWorker := filepath.Join(filepath.Dir(ordinary), "solo", "worker")
			manager := startComputerWorker(t, soloWorker)
			computerData(t, "enable", "--mode", "control", "--data-dir", soloWorker)
			disabled, text := disableComputerUse(t, cli.ExitFailure)
			requireDisabled(t, disabled, ordinary, soloWorker)
			assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF, manager.EffectivePolicy())
			require.Len(t, disabled.Unknown, 1)
			assert.Contains(t, disabled.Unknown[0], path)
			assert.Contains(t, text, disabled.Unknown[0])
			assert.Contains(t, text, "--data-dir")

			source := filepath.Join(t.TempDir(), "companion")
			testutil.WriteExecutable(t, source, "#!/bin/sh\n")
			installed := computerData(t, "install", "--source", source)
			assert.Contains(t, fmt.Sprint(installed["diagnostics"]), path)
		})
	}
}

// breakWorkerRecord writes an empty record for a Worker that ran once.
func breakWorkerRecord(t *testing.T) (path string) {
	t.Helper()
	records, err := lifecycle.WorkerRecordsDir()
	require.NoError(t, err)
	elsewhere := filepath.Join(os.Getenv("HOME"), "elsewhere")
	require.NoError(t, holdWorkerLock(t, elsewhere).Close())
	path = filepath.Join(records, accountpaths.InstanceHash(elsewhere))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	return path
}

func TestComputerDisableWithOnlyABrokenRecordDoesNotSucceed(t *testing.T) {
	worker, _, _ := computerHome(t)
	path := breakWorkerRecord(t)
	disabled, text := disableComputerUse(t, cli.ExitFailure)
	requireDisabled(t, disabled)
	assert.Empty(t, disabled.Workers)
	require.Len(t, disabled.Unknown, 1)
	assert.Contains(t, disabled.Unknown[0], path)
	assert.Contains(t, text, path)
	assert.Contains(t, text, "run the command again with its data directory in --data-dir")
	assert.NoDirExists(t, worker)
}

func TestComputerDisableFailsWhenItCannotTellWhetherAWorkerRuns(t *testing.T) {
	worker, _, _ := computerHome(t)
	computerData(t, "enable", "--mode", "control")
	elsewhere := filepath.Join(os.Getenv("HOME"), "elsewhere")
	require.NoError(t, holdWorkerLock(t, elsewhere).Close())
	lock := lifecycle.PathsOf(elsewhere).DataLock
	require.NoError(t, os.Remove(lock))
	require.NoError(t, os.Mkdir(lock, 0o700))

	disabled, text := disableComputerUse(t, cli.ExitFailure)
	requireDisabled(t, disabled, worker)
	require.Len(t, disabled.Workers, 2)
	assert.Equal(t, elsewhere, disabled.Workers[1].DataDir)
	assert.Contains(t, disabled.Workers[1].Error, lock)
	assert.Contains(t, text, lock)
}

func TestSelectLocalWorkerIgnoresAStoppedWorkerWithADirectoryOfItsOwn(t *testing.T) {
	worker, _, _ := computerHome(t)
	elsewhere := filepath.Join(os.Getenv("HOME"), "elsewhere")
	require.NoError(t, holdWorkerLock(t, elsewhere).Close())
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, "worker.db"), nil, 0o600))
	enabled := computerData(t, "enable", "--mode", "control")
	assert.Equal(t, worker, enabled["data_dir"])
	assert.NotContains(t, enabled, "other_data_dirs")
}

// A lost connection or a restart of the machine can leave the directory of a
// temporary Worker, and no Worker starts from it again.
func TestSelectLocalWorkerIgnoresTheDirectoryOfAnEndedTemporaryWorker(t *testing.T) {
	worker, _, _ := computerHome(t)
	ended := sshWorkerDirectory(t, "ephemeral/run1")
	require.NoError(t, os.WriteFile(filepath.Join(ended, "worker.db"), nil, 0o600))
	enabled := computerData(t, "enable", "--mode", "control")
	assert.Equal(t, worker, enabled["data_dir"], "a policy for the ended Worker has no effect")
	disabled, _ := disableComputerUse(t, cli.ExitOK)
	requireDisabled(t, disabled, worker)
}

func TestWorkerDirectoryOfTellsAChoiceFromTheDefault(t *testing.T) {
	computerHome(t)
	elsewhere := t.TempDir()
	read := func(args ...string) workerDirectory {
		t.Helper()
		var got workerDirectory
		root := cli.Group("leapmux", "", newWorkerComputerLeaf(cli.Leaf{Use: "probe", Short: "Probe"}, nil, func(_ *cli.Invocation, directory workerDirectory) (any, error) {
			got = directory
			return nil, nil
		}))
		require.Equal(t, cli.ExitOK, cli.Execute(t.Context(), root, append([]string{"probe"}, args...), strings.NewReader(""), io.Discard, os.Stderr))
		return got
	}
	assert.False(t, read().chosen)
	assert.Equal(t, workerDirectory{path: elsewhere, chosen: true}, read("--data-dir", elsewhere))
	assert.True(t, read("--data-dir", read().path).chosen, "the default directory can be a choice also")
	t.Setenv("LEAPMUX_WORKER_DATA_DIR", elsewhere)
	assert.Equal(t, workerDirectory{path: elsewhere, chosen: true}, read())
	unsetEnv(t, "LEAPMUX_WORKER_DATA_DIR")
	writeDefaultConfig(t, os.Getenv("HOME"), "worker", "data_dir: "+filepath.ToSlash(elsewhere)+"\n")
	assert.Equal(t, workerDirectory{path: elsewhere, chosen: true}, read())
}
