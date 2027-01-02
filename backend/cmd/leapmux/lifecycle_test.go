package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func TestStartupFailureKeepsReasonWhenLogCannotBeRead(t *testing.T) {
	t.Parallel()
	reason := "worker database initialization failed"
	status := lifecycle.Status{
		Process: lifecycle.ProcessStatus{State: lifecycle.ProcessFailed},
		Attempt: lifecycle.AttemptStatus{Error: &reason, LogPath: new(t.TempDir())},
	}
	err := reportStartupFailure(io.Discard, "worker", status)
	require.ErrorContains(t, err, reason)
}

func TestForegroundResultPreservesIndependentFailures(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	deadline, cancelDeadline := context.WithDeadline(context.Background(), time.Time{})
	defer cancelDeadline()
	storageFailure := errors.New("database close failed")
	for _, test := range []struct {
		name string
		ctx  context.Context
		err  error
		want error
	}{
		{name: "clean stop", ctx: canceled},
		{name: "requested cancellation", ctx: canceled, err: context.Canceled},
		{name: "wrapped requested cancellation", ctx: canceled, err: fmt.Errorf("migration: %w", context.Canceled)},
		{name: "joined cancellations", ctx: canceled, err: errors.Join(context.Canceled, fmt.Errorf("startup: %w", context.Canceled))},
		{name: "automatic transaction rollback", ctx: canceled, err: errors.Join(context.Canceled, sql.ErrTxDone)},
		{name: "transaction error without cancellation", ctx: canceled, err: sql.ErrTxDone, want: sql.ErrTxDone},
		{name: "rollback and independent failure", ctx: canceled, err: errors.Join(context.Canceled, sql.ErrTxDone, storageFailure), want: storageFailure},
		{name: "independent failure", ctx: canceled, err: storageFailure, want: storageFailure},
		{name: "joined cleanup failure", ctx: canceled, err: errors.Join(context.Canceled, storageFailure), want: storageFailure},
		{name: "wrapped joined cleanup failure", ctx: canceled, err: fmt.Errorf("shutdown: %w", errors.Join(context.Canceled, storageFailure)), want: storageFailure},
		{name: "unrequested cancellation", ctx: context.Background(), err: context.Canceled, want: context.Canceled},
		{name: "deadline is not a stop", ctx: deadline, err: context.DeadlineExceeded, want: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := foregroundResult(test.ctx, test.err)
			if test.want == nil {
				require.NoError(t, got)
			} else {
				require.ErrorIs(t, got, test.want)
				assert.Equal(t, test.err, got, "keep the complete original cause")
			}
		})
	}
}

func TestForegroundWorkerCancellationBeforeReadiness(t *testing.T) {
	cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{
		Mode: lifecycle.RoleWorker, DataDir: cfg.DataDir, Execution: lifecycle.ExecutionForeground,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runWorkerForeground(ctx, runtime, preparedWorkerConfig(t, cfg.DataDir))
	require.ErrorIs(t, err, context.Canceled, "startup must return its actual cancellation cause")
	require.NoError(t, foregroundResult(ctx, err))
	require.NoError(t, runtime.Finish(foregroundResult(ctx, err)))
	record, err := lifecycle.ReadRuntimeRecord(runtime.Paths().RuntimeRecord)
	require.NoError(t, err)
	assert.Equal(t, lifecycle.ProcessStopped, record.Status.Process.State)
	assert.False(t, lockHeld(runtime.Paths()))
}

func TestWorkerForegroundRefusesDifferentConfigurationDirectory(t *testing.T) {
	t.Parallel()
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: t.TempDir(), Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	other := t.TempDir()
	state := []byte("invalid credentials that must not be read")
	require.NoError(t, os.WriteFile(filepath.Join(other, "credentials.json"), state, 0o600))
	err = runWorkerForeground(t.Context(), runtime, preparedWorkerConfig(t, other))
	require.ErrorContains(t, err, "held data directory")
	unchanged, err := os.ReadFile(filepath.Join(other, "credentials.json"))
	require.NoError(t, err)
	assert.Equal(t, state, unchanged)
}

// A browser_window other than auto, on, or off stops the foreground Worker
// before it reads its credentials, with the message that states the setting.
// The credentials do not parse, so a check that ran after their read would
// fail with "load state" instead.
func TestWorkerForegroundRefusesAnInvalidBrowserWindow(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleWorker, DataDir: dataDir, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "credentials.json"), []byte("invalid credentials"), 0o600))
	cfg := preparedWorkerConfig(t, dataDir)
	cfg.BrowserWindow = "sometimes"

	err = runWorkerForeground(t.Context(), runtime, cfg)
	require.ErrorContains(t, err, "validate runtime configuration")
	require.ErrorContains(t, err, `browser_window must be auto, on, or off, got "sometimes"`)
	assert.NotContains(t, err.Error(), "load state")
}

func TestForegroundFlagValuesAreNotLifecycleSelectors(t *testing.T) {
	for _, name := range []string{"--data-dir", "--service-spec", "--config"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			}
			cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := false
			err := runForeground("worker", runInvocation{Context: ctx, OnReady: func() { ready = true; cancel() }}, []string{"--name", name, "--data-dir", cfg.DataDir}...)
			require.NoError(t, err)
			assert.True(t, ready)
		})
	}
}

func TestForegroundRejectsSelectorsAfterFlagTerminatorBeforePublication(t *testing.T) {
	cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := runForeground("worker", runInvocation{Context: ctx}, []string{"--", "--data-dir", cfg.DataDir}...)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected argument")
	assert.NoFileExists(t, lifecycle.PathsOf(mustCanonicalDir(t, cfg.DataDir)).RuntimeRecord)
}

func TestForegroundAllowsAnEmptyFlagTerminator(t *testing.T) {
	cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := false
	err := runForeground("worker", runInvocation{Context: ctx, OnReady: func() { ready = true; cancel() }}, []string{"--data-dir", cfg.DataDir, "--"}...)
	require.NoError(t, err)
	assert.True(t, ready)
}

// `run --service-spec` takes every setting from the saved specification, so
// it selects the managed launch before it reads any configuration file: a
// malformed default file fails a plain run and never a managed one.
func TestManagedRunSelectionPrecedesConfigurationIO(t *testing.T) {
	// The default config file lies in HOME only without the XDG base
	// directories of the machine.
	testutil.ClearXDGBaseDirectories(t)
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			}
			probe := pflag.NewFlagSet("probe", pflag.ContinueOnError)
			_, err := registerLifecycleFlags(mode, "run", probe)
			require.NoError(t, err)
			defaultFile := internalconfig.ExpandHome(probe.Lookup("config").DefValue)
			require.True(t, strings.HasPrefix(defaultFile, home), "the default file %s must be under the test home", defaultFile)
			require.NoError(t, os.MkdirAll(filepath.Dir(defaultFile), 0o700))
			require.NoError(t, os.WriteFile(defaultFile, []byte("[invalid YAML"), 0o600))

			_, _, err = loadLifecycleCommand(mode, "run", nil)
			require.Error(t, err, "a plain run reads the malformed default file")
			assert.NotErrorIs(t, err, errManagedRunSelected)

			_, _, err = loadLifecycleCommand(mode, "run", []string{"--service-spec", filepath.Join(home, "service.yaml")})
			require.ErrorIs(t, err, errManagedRunSelected, "a managed run reads no configuration file")
		})
	}
}

// The parse precedes the managed-run selection: an unknown flag or a
// positional argument fails a managed run as it fails a plain one.
func TestManagedRunSelectionFollowsArgumentValidation(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		for _, args := range [][]string{{"--unknown-flag"}, {"--", "--data-dir", "ignored"}} {
			t.Run(mode+" "+strings.Join(args, " "), func(t *testing.T) {
				_, _, err := loadLifecycleCommand(mode, "run", append([]string{"--service-spec", filepath.Join(t.TempDir(), "service.yaml")}, args...))
				require.Error(t, err)
				assert.NotErrorIs(t, err, errManagedRunSelected)
			})
		}
	}
}

// The last --config of a command line selects the configuration file, as the
// last value of every other flag wins.
func TestTheLastConfigFlagWins(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "last.yaml")
			configuration, _, err := loadLifecycleCommand(mode, "status", []string{"--config", "first.yaml", "--config", file, "--data-dir", t.TempDir()})
			require.NoError(t, err)
			assert.Equal(t, file, configuration.configurationFile)
		})
	}
}
func TestRunInvocationReportsReadinessAndJoinsParentCancellation(t *testing.T) {
	for _, mode := range []string{"hub", "dev"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			}
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			root := t.TempDir()
			notified := false
			invocation := runInvocation{Context: ctx, OnReady: func() { notified = true; cancel() }}
			err := runForeground(mode, invocation, []string{"--data-dir", root, "--listen", locallistentest.UniqueListenURL(t, "lmx-native-ready")}...)
			require.NoError(t, err)
			assert.True(t, notified)
			record, err := lifecycle.ReadRuntimeRecord(lifecycle.PathsOf(mustCanonicalDir(t, root)).RuntimeRecord)
			require.NoError(t, err)
			assert.Equal(t, lifecycle.ProcessStopped, record.Status.Process.State)
			held, err := lifecycle.ProbeRuntimeLock(lifecycle.PathsOf(record.DataDir))
			require.NoError(t, err)
			assert.False(t, held)
		})
	}
}

func TestDesiredSpecResolvesDefaultConfiguration(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			spec, err := desiredSpec(mode, lifecycle.StartupLogin, t.TempDir(), nil)
			require.NoError(t, err)
			assert.True(t, filepath.IsAbs(spec.ConfigFile), "the default config path must be absolute")
			assert.NotContains(t, spec.ConfigFile, "~")
		})
	}
}

func TestDesiredSpecPreservesRuntimeOverrides(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	configFile := filepath.Join(dataDir, "hub.yaml")
	spec, err := desiredSpec("hub", lifecycle.StartupLogin, dataDir,
		[]string{"--config", configFile, "--log-level", "debug"})
	require.NoError(t, err)
	assert.Equal(t, []string{"--log-level", "debug"}, spec.RuntimeArguments)
}

func TestEnvironmentFilePathOverridesCapturedShellPath(t *testing.T) {
	t.Setenv("PATH", "captured-shell-path")
	path := filepath.Join(t.TempDir(), "environment.yaml")
	providerPath := filepath.ToSlash(filepath.Join(t.TempDir(), "provider-bin"))
	require.NoError(t, os.WriteFile(path, []byte("PATH: '"+providerPath+"'\n"), 0o600))
	spec, err := desiredSpec("hub", lifecycle.StartupBoot, t.TempDir(), []string{"--environment-file", path})
	require.NoError(t, err)
	launch, err := servicelaunch.LaunchSpecFromService(spec)
	require.NoError(t, err)
	environment, err := launch.LoadEnvironment()
	require.NoError(t, err)
	assert.Equal(t, providerPath, environment["PATH"])
}

func TestDesiredSpecResolvesRelativeConfiguration(t *testing.T) {
	workingDirectory, err := os.Getwd()
	require.NoError(t, err)
	spec, err := desiredSpec("hub", lifecycle.StartupLogin, t.TempDir(),
		[]string{"--config", "relative-hub.yaml"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(workingDirectory, "relative-hub.yaml"), spec.ConfigFile)
}

// runMode invokes a mode's lifecycle leaf in-process.
func runMode(t *testing.T, mode, verb string, args ...string) error {
	t.Helper()
	return runModeCommand(mode, append([]string{verb}, args...))
}

// TestForegroundNeverConfiguresOrElevates: every foreground mode,
// including its error paths, writes no service specification and no
// native definition. The run verb's collaborators are the leases and
// the runtime lock alone.
func TestForegroundNeverConfiguresOrElevates(t *testing.T) {
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			}
			root := t.TempDir()
			args := []string{"--data-dir", root}
			if mode == "worker" {
				cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
				root = cfg.DataDir
				args = []string{"--data-dir", root}
			} else {
				args = append(args, "--listen", locallistentest.UniqueListenURL(t, "lmx-foreground"))
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready := false
			invocation := runInvocation{Context: ctx, OnReady: func() { ready = true; cancel() }}
			runners := defaultCLIRunners()
			runners.modes.foreground = invocation
			runners.modes.controller = func(string, string) (*servicelaunch.Controller, error) {
				t.Fatal("foreground execution accessed the native controller or elevation path")
				return nil, errors.New("forbidden native access")
			}
			run := func(args ...string) error {
				return runLeapmux(ctx, runners, append([]string{"daemon", mode, "run"}, args...)...)
			}
			require.NoError(t, run(args...))
			require.True(t, ready, "exercise successful foreground execution")
			specPath := lifecycle.PathsOf(mustCanonicalDir(t, root)).ServiceSpec
			assert.NoFileExists(t, specPath, "foreground startup never configures native startup")
			require.Error(t, run(append(args, "--unknown-foreground-option")...))
			assert.NoFileExists(t, specPath, "foreground failure never configures native startup")
		})
	}
}

// TestInvalidTimeoutsAndMissingRegistration: zero, negative, and
// overflowing durations fail the waiting verbs' validation; a very
// large representable duration succeeds; an unregistered worker's
// execution fails before any setup prompt or native call.
func TestInvalidTimeoutsAndMissingRegistration(t *testing.T) {
	t.Run("zero and negative durations fail", func(t *testing.T) {
		for _, value := range []string{"0", "0s", "-1s", "-"} {
			_, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", t.TempDir(), "--timeout", value})
			require.Error(t, err, "timeout %q must fail validation", value)
		}
	})

	t.Run("an overflowing duration fails", func(t *testing.T) {
		_, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", t.TempDir(), "--timeout", "999999999999999999999s"})
		require.Error(t, err)
	})

	t.Run("a very large representable duration succeeds", func(t *testing.T) {
		_, options, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", t.TempDir(), "--timeout", "87600h"})
		require.NoError(t, err)
		assert.Equal(t, 87600*time.Hour, options.timeout)
	})

	t.Run("an unregistered worker's stop fails because its directory holds no instance", func(t *testing.T) {
		// Nothing registered and nothing ever ran: the directory holds no
		// instance, so stop refuses it before any native call or prompt.
		err := runMode(t, "worker", "stop", "--data-dir", t.TempDir())
		var cliErr *cli.Error
		require.ErrorAs(t, err, &cliErr)
		assert.Equal(t, cli.CodeNotFound, cliErr.Code)
	})

	t.Run("an unregistered worker's status reports stopped with exit 8", func(t *testing.T) {
		err := runMode(t, "worker", "status", "--data-dir", t.TempDir())
		require.ErrorIs(t, err, errStoppedExit)
	})
}

// TestWaitTimeoutDoesNotChangeRuntimeOutcome: a startup wait that
// expires reports that startup continues and does not launch a
// replacement; a shutdown wait that expires while the lock is held
// reports the same and leaves the instance alone.
func TestWaitTimeoutDoesNotChangeRuntimeOutcome(t *testing.T) {
	t.Run("a readiness wait past its budget reports and returns", func(t *testing.T) {
		// A directory nothing serves: the wait expires, the verdict
		// identifies status, and no replacement launched.
		dataDir := t.TempDir()
		err := waitForReadiness(t.Context(), "worker", mustCanonicalDir(t, dataDir), 150*time.Millisecond)
		require.ErrorIs(t, err, context.DeadlineExceeded, "the command must fail when its readiness wait expires")
	})

	t.Run("a lock held past the shutdown budget reports continuation", func(t *testing.T) {
		dataDir := t.TempDir()
		canonical := mustCanonicalDir(t, dataDir)
		paths := lifecycle.PathsOf(canonical)
		require.NoError(t, atomicfile.MkdirAllDurable(paths.Dir))
		// Write a record and hold the runtime lock in this process.
		require.NoError(t, lifecycle.WriteControlToken(paths.ControlToken, "token-material"))
		require.NoError(t, lifecycle.WriteRuntimeRecord(paths.RuntimeRecord, lifecycle.RuntimeRecord{
			InstanceID: lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), lifecycle.RoleWorker, canonical).String(),
			AttemptID:  "d9a0425886d148f68a8f94716ed47a78",
			Mode:       lifecycle.RoleWorker,
			DataDir:    canonical,
			ControlURL: "unix:/nonexistent.sock",
		}))

		// The stop verb's own budget path: the endpoint never answers
		// and the runtime lock stays held by this test's subprocess,
		// so the verdict reports an unresponsive instance.
		stopHolder := startLockHolder(t, paths.RuntimeLock)
		defer stopHolder()

		err := runMode(t, "worker", "stop", "--timeout", "200ms", "--data-dir", dataDir)
		require.Error(t, err, "an unresponsive instance is an error, never a silent success")
		assert.True(t, strings.Contains(err.Error(), "did not accept") || strings.Contains(err.Error(), "unresponsive") || strings.Contains(err.Error(), "operation lock"),
			"the refusal identifies what happened: %v", err)
	})
}

func TestReadinessWaitAcceptsTinyPositiveTimeout(t *testing.T) {
	t.Parallel()
	assert.NotPanics(t, func() {
		err := waitForReadiness(t.Context(), "worker", mustCanonicalDir(t, t.TempDir()), time.Nanosecond)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestReadinessAndShutdownContinueAfterWaitTimeout(t *testing.T) {
	t.Parallel()
	root := mustCanonicalDir(t, t.TempDir())
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleHub, DataDir: root, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	require.ErrorIs(t, waitForReadiness(t.Context(), "hub", root, time.Nanosecond), context.DeadlineExceeded)
	runtime.SetReadiness(lifecycle.ReadinessReady)
	require.NoError(t, waitForReadiness(t.Context(), "hub", root, time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := lifecycle.Stop(ctx, lifecycle.RoleHub, root)
		done <- err
	}()
	<-runtime.StopSignal()
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	held, err := lifecycle.ProbeRuntimeLock(runtime.Paths())
	require.NoError(t, err)
	require.True(t, held, "an accepted stop timeout must retain the running instance")
	require.NoError(t, runtime.Finish(nil))
	held, err = lifecycle.ProbeRuntimeLock(runtime.Paths())
	require.NoError(t, err)
	require.False(t, held)
}

// mustCanonicalDir canonicalizes for assertions.
func mustCanonicalDir(t *testing.T, dir string) string {
	t.Helper()
	canonical, err := lifecycle.CanonicalDir(dir)
	require.NoError(t, err)
	return canonical
}

func TestLifecycleStartupOptions(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"enable", "start", "restart"} {
		for _, args := range [][]string{{"--startup=boot"}, {"--startup", "boot"}, {"--startup", "login"}, {}} {
			configuration, options, err := loadLifecycleCommand("hub", verb, append([]string{"--data-dir", t.TempDir(), "--log-level", "debug", "--yes"}, args...))
			require.NoError(t, err)
			want := lifecycle.StartupBoot
			if len(args) == 0 {
				want = ""
			} else if args[len(args)-1] == "login" {
				want = lifecycle.StartupLogin
			}
			assert.Equal(t, want, options.startup)
			assert.True(t, options.yes)
			assert.Contains(t, configuration.runtimeArguments, "debug")
			assert.NotContains(t, configuration.runtimeArguments, "--startup")
			assert.NotContains(t, configuration.runtimeArguments, "--yes")
		}
		for _, args := range [][]string{{"--startup=whenever"}, {"--startup="}, {"--startup"}} {
			_, _, err := loadLifecycleCommand("hub", verb, append([]string{"--data-dir", t.TempDir()}, args...))
			require.Error(t, err)
		}
	}
}

// Every worker lifecycle command refuses the --hub flag of `leapmux worker
// register` and states the command that it belongs to, before it reads any
// configuration or saves any argument.
func TestWorkerLifecycleCommandsRefuseTheRegistrationHub(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"start", "restart", "stop", "status", "enable", "disable"} {
		for _, args := range [][]string{{"--hub", "https://hub.example"}, {"--hub=https://hub.example"}} {
			t.Run(verb+" "+args[0], func(t *testing.T) {
				_, _, err := loadLifecycleCommand("worker", verb, append([]string{"--data-dir", t.TempDir()}, args...))
				require.ErrorContains(t, err, "belongs to `leapmux daemon worker register`")
			})
		}
	}
	t.Run("the hub and the other modes do not know the worker flags", func(t *testing.T) {
		_, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", t.TempDir(), "--hub", "https://hub.example"})
		require.ErrorContains(t, err, "unknown flag: --hub")
	})
}

// Each lifecycle command's help names the command and states its summary, and
// it omits every hidden flag: the service definition's --service-spec, and the
// worker's registration flags.
func TestLifecycleCommandHelpIdentifiesTheCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode, verb string
		absent     []string
	}{
		{"worker", "run", []string{"service-spec", "--hub "}},
		{"worker", "start", []string{"service-spec", "--hub "}},
		{"hub", "run", []string{"service-spec"}},
		{"solo", "status", []string{"service-spec"}},
		{"dev", "enable", []string{"service-spec"}},
	} {
		t.Run(tc.mode+" "+tc.verb, func(t *testing.T) {
			result := invokeLifecycleCLI(t, t.TempDir(), tc.mode, tc.verb, "--help")
			require.Equal(t, 0, result.exitCode, result.stderr)
			intro := lifecycleSummary(tc.mode, tc.verb)
			if tc.mode != "hub" && (tc.verb == "start" || tc.verb == "enable") {
				intro += ".\n\nOn macOS,"
				assert.Contains(t, result.stdout, "Full Disk Access")
			}
			assert.True(t, strings.HasPrefix(result.stdout, intro), result.stdout)
			assert.Contains(t, result.stdout, "\n\nUsage:\n  leapmux daemon "+tc.mode+" "+tc.verb+" [flags]\n")
			assert.Contains(t, result.stdout, "  --data-dir string")
			for _, text := range tc.absent {
				assert.NotContains(t, result.stdout, text)
			}
		})
	}
}

// stop, status, and disable act on an instance without running it, so they
// accept and show only the flags that select the instance. A runtime flag
// would be accepted and ignored.
func TestSelectionCommandsAcceptOnlyTheSelectionFlags(t *testing.T) {
	t.Parallel()
	runtimeFlags := map[string][]string{
		"hub":    {"--listen", ":4400"},
		"worker": {"--name", "box"},
		"solo":   {"--encryption-mode", "classic"},
		"dev":    {"--log-level", "debug"},
	}
	for mode, runtimeFlag := range runtimeFlags {
		for _, verb := range []string{"stop", "status", "disable"} {
			t.Run(mode+" "+verb, func(t *testing.T) {
				dataDir := t.TempDir()
				_, _, err := loadLifecycleCommand(mode, verb, append([]string{"--data-dir", dataDir}, runtimeFlag...))
				require.ErrorContains(t, err, "unknown flag: "+runtimeFlag[0])

				configuration, _, err := loadLifecycleCommand(mode, verb, []string{"--data-dir", dataDir})
				require.NoError(t, err)
				assert.Equal(t, mustCanonicalDir(t, dataDir), configuration.dataDirectory)
			})
		}
		t.Run(mode+" start keeps its runtime flags", func(t *testing.T) {
			_, _, err := loadLifecycleCommand(mode, "start", append([]string{"--data-dir", t.TempDir()}, runtimeFlag...))
			require.NoError(t, err)
		})
	}
	t.Run("the config file still selects the data directory", func(t *testing.T) {
		dataDir := t.TempDir()
		configFile := filepath.Join(t.TempDir(), "hub.yaml")
		require.NoError(t, os.WriteFile(configFile, []byte("data_dir: '"+dataDir+"'\n"), 0o600))
		configuration, _, err := loadLifecycleCommand("hub", "status", []string{"--config", configFile})
		require.NoError(t, err)
		assert.Equal(t, mustCanonicalDir(t, dataDir), configuration.dataDirectory)
	})
	t.Run("help shows only the selection and command flags", func(t *testing.T) {
		result := invokeLifecycleCLI(t, t.TempDir(), "solo", "status", "--help")
		require.Equal(t, 0, result.exitCode, result.stderr)
		for _, present := range []string{"  --data-dir string", "  --config string", "  --json", "  --timeout "} {
			assert.Contains(t, result.stdout, present)
		}
		for _, absent := range []string{"--listen ", "--encryption-mode ", "--log-level ", "--storage-sqlite-max-conns "} {
			assert.NotContains(t, result.stdout, absent)
		}
	})
}

// The mode's command list and the parse read one tree, so the list shows
// exactly the commands that run, in the order of the help, each with its one
// summary.
func TestModeCommandListsEachCommandOnce(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"solo", "hub", "worker", "dev"} {
		group := newModeCommand(mode, defaultModeDependencies())
		names := make([]string, 0, len(group.Commands()))
		for _, command := range group.Commands() {
			names = append(names, command.Name())
			require.NotEmpty(t, command.Short, "%s %s has no summary", mode, command.Name())
		}
		want := slices.Clone(lifecycleVerbs)
		if mode == "worker" {
			want = append(want, "register", "deregister", "cross-worker-pins", "browser", "computer")
		}
		assert.Equal(t, want, names)
		for _, command := range group.Commands()[:len(lifecycleVerbs)] {
			require.True(t, command.Runnable(), "%s %s does not run", mode, command.Name())
			assert.Equal(t, lifecycleSummary(mode, command.Name()), command.Short)
		}
	}
	assert.Panics(t, func() { lifecycleSummary("hub", "register") },
		"a verb without a summary must not borrow another command's text")
}

func TestLifecycleTimeoutDefaults(t *testing.T) {
	t.Parallel()
	for verb, expected := range map[string]time.Duration{
		"start": time.Minute,
		// A restart spends one budget on the stop and the start together.
		"restart": 4 * time.Minute,
		// stop waits as long as launchd and systemd give a shutdown before
		// they send SIGKILL.
		"stop":   3 * time.Minute,
		"status": 3 * time.Second,
	} {
		t.Run(verb, func(t *testing.T) {
			_, options, err := loadLifecycleCommand("hub", verb, []string{"--data-dir", t.TempDir()})
			require.NoError(t, err)
			assert.Equal(t, expected, options.timeout)
		})
	}
	assert.Equal(t, lifecycle.ShutdownTimeout, defaultStopTimeout)
}

func TestLifecycleTimeoutOptions(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"start", "restart", "stop", "status"} {
		for _, args := range [][]string{{"--timeout=2"}, {"--timeout", "2"}, {"--timeout=2s"}, {"--timeout", "2s"}} {
			_, options, err := loadLifecycleCommand("hub", verb, append([]string{"--data-dir", t.TempDir()}, args...))
			require.NoError(t, err)
			assert.Equal(t, 2*time.Second, options.timeout)
		}
		for _, args := range [][]string{{"--timeout"}, {"--timeout="}} {
			_, _, err := loadLifecycleCommand("hub", verb, append([]string{"--data-dir", t.TempDir()}, args...))
			require.Error(t, err)
		}
	}
}

// An unresponsive instance -- the runtime lock held, the endpoint
// silent -- is a status FAILURE (exit 1), never a stopped instance
// (exit 8): the evidence says the process still exists.
func TestStatusReportsUnresponsiveAsFailureNotStopped(t *testing.T) {
	dataDir := t.TempDir()
	canonical := mustCanonicalDir(t, dataDir)
	paths := lifecycle.PathsOf(canonical)
	require.NoError(t, atomicfile.MkdirAllDurable(paths.Dir))
	require.NoError(t, lifecycle.WriteControlToken(paths.ControlToken, "token-material"))
	require.NoError(t, lifecycle.WriteRuntimeRecord(paths.RuntimeRecord, lifecycle.RuntimeRecord{
		InstanceID: "unre0000000000001",
		AttemptID:  "f9a0425886d148f68a8f94716ed47a78",
		Mode:       lifecycle.RoleWorker,
		DataDir:    canonical,
		ControlURL: "unix:/nonexistent.sock",
	}))
	stopHolder := startLockHolder(t, paths.RuntimeLock)
	defer stopHolder()

	err := runMode(t, "worker", "status", "--data-dir", dataDir)
	require.ErrorIs(t, err, errUnresponsiveExit, "an unresponsive instance is a failure, never stopped")
}

// `run` prints the banner of its mode inside the captured attempt, so the
// console and the attempt log both carry it, the log of a service launch
// included. A mode with a TCP address also prints the URL to open there.
func TestForegroundRunPrintsTheBannerToTheAttemptLog(t *testing.T) {
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			if runtime.GOOS == "windows" {
				t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
				t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
			}
			root := t.TempDir()
			args := []string{"--data-dir", root}
			if mode == "worker" {
				cfg := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
				root = cfg.DataDir
				args = []string{"--data-dir", root}
			} else {
				args = append(args, "--listen", locallistentest.UniqueListenURL(t, "lmx-banner"), "--listen", "127.0.0.1:0")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			require.NoError(t, runForeground(mode, runInvocation{Context: ctx, OnReady: cancel}, args...))
			paths := lifecycle.PathsOf(mustCanonicalDir(t, root))
			record, err := lifecycle.ReadRuntimeRecord(paths.RuntimeRecord)
			require.NoError(t, err)
			data, err := os.ReadFile(paths.AttemptLogPath(record.AttemptID))
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(string(data), "Copyright ©"), "the banner prints once:\n%s", data)
			if mode == "worker" {
				assert.NotContains(t, string(data), "➜", "a Worker has no URL to open")
			} else {
				assert.Regexp(t, `➜ +http://localhost:[1-9][0-9]*`, string(data))
			}
		})
	}
}

func TestModeDependenciesFallbacks(t *testing.T) {
	t.Parallel()

	t.Run("stray traffic window falls back on zero and negative durations", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, browser.StrayTrafficWindow, (modeDependencies{}).checkStrayTrafficWindow())
		assert.Equal(t, browser.StrayTrafficWindow, (modeDependencies{strayTrafficWindow: -time.Second}).checkStrayTrafficWindow())
		assert.Equal(t, 250*time.Millisecond, (modeDependencies{strayTrafficWindow: 250 * time.Millisecond}).checkStrayTrafficWindow())
	})

	t.Run("banner and interactive hooks invoke injected callbacks", func(t *testing.T) {
		t.Parallel()
		var gotMode string
		deps := modeDependencies{
			printBanner:   func(mode string) { gotMode = mode },
			isInteractive: func() bool { return true },
		}
		deps.banner("worker")
		assert.Equal(t, "worker", gotMode)
		assert.True(t, deps.interactive())
	})
}

func TestStartupHelpExplainsWindowsLoginInTheSharedCommandReference(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"enable", "start", "restart"} {
		flags := pflag.NewFlagSet(verb, pflag.ContinueOnError)
		_, err := registerLifecycleFlags("worker", verb, flags)
		require.NoError(t, err)
		help := flags.Lookup("startup").Usage
		assert.Contains(t, help, "Windows")
		assert.Contains(t, help, "without a password")
		assert.Contains(t, help, "without a desktop")
	}
}
