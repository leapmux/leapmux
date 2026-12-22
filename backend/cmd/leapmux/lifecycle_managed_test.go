package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func managedTestSpec(t *testing.T) lifecycle.ServiceSpec {
	t.Helper()
	root := mustCanonicalDir(t, t.TempDir())
	executable, err := os.Executable()
	require.NoError(t, err)
	configuration := filepath.Join(t.TempDir(), "hub.yaml")
	require.NoError(t, os.WriteFile(configuration, []byte("data_dir: "+filepath.ToSlash(filepath.Join(t.TempDir(), "wrong-root"))+"\n"), 0o600))
	spec := lifecycle.ServiceSpec{
		InstanceID: lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), lifecycle.RoleHub, root).String(),
		Mode:       lifecycle.RoleHub, Startup: lifecycle.StartupBoot,
		AccountID: lifecycle.CurrentAccountID(), AccountName: currentAccountName(),
		Executable: executable, WorkingDirectory: t.TempDir(), ConfigFile: configuration, DataDirectory: root,
		RuntimeArguments: []string{"--listen", locallistentest.UniqueListenURL(t, "lmx-managed")},
	}
	// TestMain moves the state directory, so a command would save its location.
	require.NoError(t, servicelaunch.ShareStateLocation(&spec))
	return spec
}

func saveManagedTestSpec(t *testing.T, spec lifecycle.ServiceSpec) string {
	t.Helper()
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(spec.Mode, spec.DataDirectory), spec.Mode, spec.DataDirectory)
	require.NoError(t, err)
	require.NoError(t, lease.Close())
	path := lifecycle.PathsOf(spec.DataDirectory).ServiceSpec
	require.NoError(t, lifecycle.WriteServiceSpec(path, spec))
	return path
}

func TestManagedRunRejectsInvalidIdentityBeforeRuntime(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"account", "instance", "mode", "path"} {
		t.Run(field, func(t *testing.T) {
			spec := managedTestSpec(t)
			switch field {
			case "account":
				spec.AccountID = "another-account"
			case "instance":
				spec.InstanceID = "another-instance"
			case "mode":
				spec.Mode = lifecycle.RoleWorker
			}
			path := saveManagedTestSpec(t, spec)
			if field == "path" {
				other := filepath.Join(t.TempDir(), "service.yaml")
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				require.NoError(t, atomicfile.WriteFileDurable(other, data, 0o600))
				path = other
			}
			result := invokeLifecycleCLI(t, t.TempDir(), "hub", "run", "--service-spec", path)
			require.Equal(t, 1, result.exitCode)
			require.Contains(t, result.stderr, "managed launch")
			if field == "path" {
				require.Contains(t, result.stderr, "is not the one of its data directory, "+lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
			}
			require.NoFileExists(t, lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
		})
	}
}

func TestManagedRunUsesSavedRootAndReportsService(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	defaultConfig := filepath.Join(home, ".config", "leapmux", "hub", "hub.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(defaultConfig), 0o700))
	require.NoError(t, os.WriteFile(defaultConfig, []byte("listen: [unterminated"), 0o600))
	requireManagedRunServes(t, spec, lifecycleCLIEnvironment(home))
}

// A native manager starts the service without the variables of the shell that
// configured it, so only the specification can lead it to the state directory.
func TestManagedRunFindsTheStateDirectoryOfTheCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "moved-state"))
	spec := managedTestSpec(t)
	path := saveManagedTestSpec(t, spec)
	require.True(t, strings.HasPrefix(path, filepath.Join(home, "moved-state")), path)
	environment := slices.DeleteFunc(lifecycleCLIEnvironment(home), func(entry string) bool {
		return strings.HasPrefix(strings.ToUpper(entry), "XDG_")
	})
	requireManagedRunServes(t, spec, environment)
}

// The variable reaches the service whether the command creates the configuration
// or finds one that an older version saved without it.
func TestNativeStartSavesTheStateDirectoryOfTheCommand(t *testing.T) {
	state := mustCanonicalDir(t, t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	start := func(t *testing.T, dataDirectory string, installed bool) {
		t.Helper()
		manager := &nativeStartRecorder{t: t, installed: installed}
		require.NoError(t, runLifecycleWithController("hub", "start", nativeRecorderController(manager),
			"--data-dir", dataDirectory, "--startup=boot", "--yes"))
		require.Len(t, manager.installs, 1)
		require.Len(t, manager.starts, 1)
		assert.Equal(t, state, manager.starts[0].RuntimeEnvironment["XDG_STATE_HOME"])
		saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(dataDirectory).ServiceSpec)
		require.NoError(t, err)
		assert.Equal(t, state, saved.RuntimeEnvironment["XDG_STATE_HOME"])
	}
	t.Run("new service", func(t *testing.T) {
		start(t, mustCanonicalDir(t, t.TempDir()), false)
	})
	t.Run("saved service without the variable", func(t *testing.T) {
		spec := managedTestSpec(t)
		spec.RuntimeEnvironment = map[string]string{"PATH": "/saved/provider/bin"}
		saveManagedTestSpec(t, spec)
		start(t, spec.DataDirectory, true)
	})
}

// The service could not start with such a file, so the command refuses it before
// it saves, installs, or starts anything.
func TestNativeStartRefusesAnEnvironmentFileThatMovesTheStateDirectory(t *testing.T) {
	data := mustCanonicalDir(t, t.TempDir())
	t.Setenv("XDG_STATE_HOME", mustCanonicalDir(t, t.TempDir()))
	t.Setenv("XDG_DATA_HOME", "")
	file := filepath.Join(t.TempDir(), "environment.yaml")
	content, err := yaml.Marshal(map[string]string{"XDG_DATA_HOME": data})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, content, 0o600))
	// The state directory mirrors a data directory below the data root of the
	// file, and the command does not know this root.
	dataDirectory := filepath.Join(data, "leapmux", "hub")
	manager := &nativeStartRecorder{t: t}
	err = runLifecycleWithController("hub", "start", nativeRecorderController(manager),
		"--data-dir", dataDirectory, "--startup=boot", "--yes", "--environment-file", file)
	require.ErrorContains(t, err, "the environment file "+file+" moves the state directory of the service")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)
	assert.NoFileExists(t, lifecycle.PathsOf(dataDirectory).ServiceSpec)
}

func TestManagedRunStatesAMissingEnvironmentFile(t *testing.T) {
	spec := managedTestSpec(t)
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	spec.EnvironmentFile = &missing
	result := invokeLifecycleCLI(t, t.TempDir(), "hub", "run", "--service-spec", saveManagedTestSpec(t, spec))
	require.Equal(t, cli.ExitFailure, result.exitCode)
	require.Contains(t, result.stderr, "managed launch cannot locate its state directory")
	require.Contains(t, result.stderr, "missing.yaml")
	require.NoFileExists(t, lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
}

// requireManagedRunServes starts the service of spec in environment, as its
// native manager does. It requires a ready service, and then stops it.
func requireManagedRunServes(t *testing.T, spec lifecycle.ServiceSpec, environment []string) {
	t.Helper()
	launch, err := servicelaunch.LaunchSpecFromService(spec)
	require.NoError(t, err)
	ctx := testutil.WallClockContext(t)
	command := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestHelperProcessLifecycleCLI$", "--"}, launch.RunArguments()...)...)
	command.Env = environment
	if rtDir := os.Getenv("LEAPMUX_RUNTIME_DIR"); rtDir != "" {
		command.Env = append(command.Env, "LEAPMUX_RUNTIME_DIR="+rtDir)
	}
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	require.NoError(t, command.Start())
	done := make(chan struct{})
	var commandErr error
	go func() { commandErr = command.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = command.Process.Kill()
		<-done
	})
	ready := func() bool {
		status, err := lifecycle.Observe(ctx, spec.DataDirectory)
		return err == nil && status.Readiness != nil && *status.Readiness == lifecycle.ReadinessReady &&
			status.Execution != nil && *status.Execution == lifecycle.ExecutionService
	}
	deadline := time.After(30 * time.Second)
	for !ready() {
		select {
		case <-done:
			t.Fatalf("the managed run ended before it was ready: %v\n%s", commandErr, output.String())
		case <-deadline:
			t.Fatal("the managed run did not become ready")
		case <-time.After(50 * time.Millisecond):
		}
	}
	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	record, err := lifecycle.ReadRuntimeRecord(lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
	require.NoError(t, err)
	_, err = lifecycle.RequestStop(stopCtx, record)
	require.NoError(t, err)
	select {
	case <-done:
		require.NoError(t, commandErr, output.String())
	case <-ctx.Done():
		t.Fatal("managed run did not join its shutdown")
	}
}

func TestManagedRunRejectsSelectorOverridesBeforeRuntime(t *testing.T) {
	// A refusal of the command line is a usage error. A specification that
	// disagrees with the command line fails as the launch does.
	for _, test := range []struct {
		name    string
		args    func(string) []string
		message string
		code    int
	}{
		{"empty specification", func(string) []string { return []string{"--service-spec="} }, "exactly one nonempty service specification", cli.ExitUsage},
		{"repeated specification", func(path string) []string { return []string{"--service-spec", path, "--service-spec", path} }, "exactly one nonempty service specification", cli.ExitUsage},
		{"listen override", func(path string) []string { return []string{"--service-spec", path, "--listen", "127.0.0.1:0"} }, "cannot override --listen", cli.ExitUsage},
		{"config override", func(path string) []string { return []string{"--service-spec", path, "--config", "unread-config.yaml"} }, "cannot override --config", cli.ExitUsage},
		{"wrong root", func(path string) []string { return []string{"--service-spec", path, "--data-dir", filepath.Dir(path)} }, "data directory differs", cli.ExitFailure},
		{"empty root", func(path string) []string { return []string{"--service-spec", path, "--data-dir="} }, "data directory differs", cli.ExitFailure},
		{"relative specification", func(string) []string { return []string{"--service-spec", "service.yaml"} }, "absolute service specification path", cli.ExitFailure},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
			spec := managedTestSpec(t)
			path := saveManagedTestSpec(t, spec)
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			result := invokeLifecycleCLI(t, home, append([]string{"hub", "run"}, test.args(path)...)...)
			require.Equal(t, test.code, result.exitCode, result.stderr)
			require.Contains(t, result.stderr, test.message)
			require.NoFileExists(t, lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestManagedRunRejectsMalformedSavedConfigurationBeforeRuntime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	spec := managedTestSpec(t)
	path := saveManagedTestSpec(t, spec)
	require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("listen: [unterminated"), 0o600))
	result := invokeLifecycleCLI(t, home, "hub", "run", "--service-spec", path)
	require.Equal(t, 1, result.exitCode)
	require.Contains(t, result.stderr, "config")
	require.Contains(t, result.stderr, "yaml")
	require.NoFileExists(t, lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
}

// applyManagedEnvironment changes the process working directory and
// environment, so this test runs alone.
func TestManagedEnvironmentDiscoversProviderFromFilePath(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "environment.yaml")
	data, err := yaml.Marshal(map[string]string{"PATH": filepath.Dir(executable)})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	spec, err := desiredSpec("hub", lifecycle.StartupBoot, t.TempDir(), []string{"--environment-file", path})
	require.NoError(t, err)
	launch, err := servicelaunch.LaunchSpecFromService(spec)
	require.NoError(t, err)
	values, err := launch.LoadEnvironment()
	require.NoError(t, err)
	restore, err := applyManagedEnvironment(spec, values)
	require.NoError(t, err)
	defer func() { require.NoError(t, restore()) }()
	found, err := exec.LookPath(filepath.Base(executable))
	require.NoError(t, err)
	actual, err := os.Stat(found)
	require.NoError(t, err)
	expected, err := os.Stat(executable)
	require.NoError(t, err)
	require.True(t, os.SameFile(expected, actual))
}
