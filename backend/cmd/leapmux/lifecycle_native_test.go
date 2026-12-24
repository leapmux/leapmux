package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	hubconfig "github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerconfig "github.com/leapmux/leapmux/internal/worker/config"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
)

type nativeStartRecorder struct {
	mu         sync.Mutex
	events     []string
	installErr error
	t          *testing.T
	accessURL  string
	installed  bool
	installs   []servicelaunch.LaunchSpec
	starts     []servicelaunch.LaunchSpec
	onInstall  func(servicelaunch.LaunchSpec)
	inspection *servicelaunch.NativeStatus
	inspectErr error
	authorize  func(context.Context, servicelaunch.LaunchSpec) error
	inspect    func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error)
	// loginStartupErr is why the machine of the test cannot run login startup.
	loginStartupErr error
}

type callbackReader struct {
	once   sync.Once
	read   *strings.Reader
	before func()
}

func (r *callbackReader) Read(p []byte) (int, error) {
	r.once.Do(r.before)
	return r.read.Read(p)
}

func (m *nativeStartRecorder) PrepareStart(ctx context.Context, plan servicelaunch.StartPreparation) (servicelaunch.PreparedStart, error) {
	m.record("authorize")
	if m.authorize != nil {
		if err := m.authorize(ctx, plan.Desired); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (*nativeStartRecorder) Close() error { return nil }

func (m *nativeStartRecorder) CheckLoginStartup(context.Context) error { return m.loginStartupErr }

func (m *nativeStartRecorder) record(event string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, event)
}

func (m *nativeStartRecorder) trace() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.events...)
}

func (m *nativeStartRecorder) serve(spec lifecycle.ServiceSpec, execution lifecycle.ExecutionKind) *lifecycle.Runtime {
	m.t.Helper()
	instance, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: execution})
	require.NoError(m.t, err)
	if spec.Mode == lifecycle.RoleWorker {
		instance.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationRegistered, WorkerID: new("worker-1"), HubURL: new("http://127.0.0.1:1")})
	}
	instance.SetReadiness(lifecycle.ReadinessReady)
	done := make(chan error, 1)
	cleanup := make(chan struct{})
	go func() {
		select {
		case <-instance.StopSignal():
			m.record("stop")
		case <-cleanup:
		}
		err := instance.Finish(nil)
		m.record("join")
		done <- err
	}()
	m.t.Cleanup(func() {
		close(cleanup)
		require.NoError(m.t, <-done)
	})
	return instance
}

func TestNativeRestartAuthorizationOrder(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	for _, role := range []lifecycle.Role{lifecycle.RoleHub, lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		for _, refusal := range []error{errors.New("authorization denied"), context.Canceled} {
			t.Run(role.String()+"/"+refusal.Error(), func(t *testing.T) {
				spec := managedModeTestSpec(t, role)
				saveManagedTestSpec(t, spec)
				m := &nativeStartRecorder{t: t, installed: true}
				live := m.serve(spec, lifecycle.ExecutionService)
				m.authorize = func(context.Context, servicelaunch.LaunchSpec) error { return refusal }
				runners := testCLIRunners(t)
				runners.modes.controller = nativeRecorderController(m)
				var out, diagnostics bytes.Buffer
				code := runCLI(t.Context(), []string{"daemon", role.String(), "restart", "--data-dir", spec.DataDirectory, "--yes"}, nil, &out, &diagnostics, runners)
				require.NotZero(t, code)
				assert.Equal(t, []string{"authorize"}, m.trace(), diagnostics.String())
				assert.NotContains(t, diagnostics.String(), "Stopped.")
				assert.False(t, live.StopRequested())
				status, err := lifecycle.Observe(t.Context(), spec.DataDirectory)
				require.NoError(t, err)
				assert.Equal(t, lifecycle.ProcessRunning, status.Process.State)
				assert.Equal(t, new(live.Record().AttemptID), status.Attempt.ID)
			})
		}
	}
	for _, scenario := range []string{"changed YAML", "invalid log level", "foreground", "stopped", "install credentials", "decline", "missing selection", "busy", "invalid environment", "changed spec", "changed environment", "changed registration", "changed saved credentials", "unusable saved registration", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			role := lifecycle.RoleHub
			if scenario == "changed YAML" || scenario == "invalid log level" || scenario == "changed registration" || scenario == "changed saved credentials" || scenario == "unusable saved registration" {
				role = lifecycle.RoleWorker
			}
			spec := managedModeTestSpec(t, role)
			if scenario == "invalid log level" {
				require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("log_level: verbose\n"), 0600))
			}
			env := filepath.Join(t.TempDir(), "environment.yaml")
			if scenario == "invalid environment" || scenario == "changed environment" {
				spec.EnvironmentFile = &env
				if scenario == "changed environment" {
					require.NoError(t, os.WriteFile(env, []byte("KEY: before\n"), 0600))
				}
			}
			saved := scenario != "foreground" && scenario != "missing selection"
			if saved {
				saveManagedTestSpec(t, spec)
			}
			m := &nativeStartRecorder{t: t, installed: saved && scenario != "install credentials" && scenario != "decline"}
			var live *lifecycle.Runtime
			if scenario != "stopped" {
				live = m.serve(spec, lifecycle.ExecutionForeground)
			}
			if scenario == "busy" {
				release, err := lifecycle.OperationLock(spec.DataDirectory)
				require.NoError(t, err)
				defer release()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied := errors.New("credentials refused")
			m.authorize = func(context.Context, servicelaunch.LaunchSpec) error {
				switch scenario {
				case "cancel":
					cancel()
				case "changed spec":
					changed := spec
					changed.Startup = lifecycle.StartupLogin
					require.NoError(t, lifecycle.WriteServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec, changed))
				case "changed environment":
					require.NoError(t, os.WriteFile(env, []byte("KEY: after\n"), 0600))
				case "changed YAML":
					require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("ssh_enabled: false\nlog_level: debug\n"), 0600))
				case "changed registration":
					live.SetRegistration(lifecycle.RegistrationStatus{State: lifecycle.RegistrationUnregistered})
				case "changed saved credentials", "unusable saved registration":
					cfg := &workerconfig.Config{DataDir: spec.DataDirectory}
					state, err := cfg.UsableRegistration()
					require.NoError(t, err)
					state.AuthToken = "replacement"
					if scenario == "unusable saved registration" {
						state.AuthToken = ""
					}
					require.NoError(t, cfg.SaveState(state))
				default:
					return denied
				}
				return nil
			}
			if scenario == "install credentials" {
				m.installErr = denied
			}
			args := []string{"daemon", role.String(), "restart", "--data-dir", spec.DataDirectory}
			if scenario == "foreground" {
				args = append(args, "--startup=boot")
			}
			if scenario != "decline" {
				args = append(args, "--yes")
			}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(m)
			runners.modes.isInteractive = func() bool { return scenario == "decline" }
			var out, diagnostics bytes.Buffer
			code := runCLI(ctx, args, strings.NewReader("n\n"), &out, &diagnostics, runners)
			if scenario == "decline" {
				require.Zero(t, code)
				require.Contains(t, diagnostics.String(), "unchanged")
			} else {
				require.NotZero(t, code)
			}
			switch scenario {
			case "invalid log level":
				assert.Empty(t, m.trace())
				assert.Contains(t, diagnostics.String(), "invalid log level")
			case "decline", "busy", "missing selection", "invalid environment":
				assert.Empty(t, m.trace())
			default:
				assert.Equal(t, []string{"authorize"}, m.trace(), diagnostics.String())
			}
			if live != nil {
				assert.False(t, live.StopRequested())
			}
			assert.NotContains(t, diagnostics.String(), "Stopped.")
		})
	}
}

func TestNativeStartAuthorizesBeforeRuntimeBudget(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	manager := &nativeStartRecorder{t: t, installed: true}
	authorized := false
	manager.authorize = func(ctx context.Context, actual servicelaunch.LaunchSpec) error {
		_, hasDeadline := ctx.Deadline()
		require.False(t, hasDeadline, "interactive authorization must not consume the runtime wait budget")
		require.Empty(t, manager.starts)
		held, err := lifecycle.ProbeLockAt(lifecycle.PathsOf(actual.DataDirectory).DataLock)
		require.NoError(t, err)
		require.True(t, held, "retain preflight ownership through authorization")
		authorized = true
		return nil
	}
	require.NoError(t, runLifecycleWithController("hub", "start", nativeRecorderController(manager), []string{"--data-dir", spec.DataDirectory, "--yes"}...))
	require.True(t, authorized)
	require.Len(t, manager.starts, 1)
}

type readinessExecutionManager struct {
	*nativeStartRecorder
	execution lifecycle.ExecutionKind
	readiness string
	runtime   *lifecycle.Runtime
}

func (m *readinessExecutionManager) PrepareStart(ctx context.Context, plan servicelaunch.StartPreparation) (servicelaunch.PreparedStart, error) {
	if _, err := m.nativeStartRecorder.PrepareStart(ctx, plan); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *readinessExecutionManager) Start(_ context.Context, spec servicelaunch.LaunchSpec) error {
	m.record("start")
	m.starts = append(m.starts, spec)
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{
		Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: m.execution,
	})
	if err != nil {
		return err
	}
	m.runtime = runtime
	m.t.Cleanup(func() { require.NoError(m.t, runtime.Finish(nil)) })
	runtime.SetAccessURL(m.accessURL)
	runtime.SetReadiness(m.readiness)
	m.inspection = &servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Running: true}
	if m.execution == lifecycle.ExecutionForeground {
		// A foreground invocation won after preflight released ownership.
		// The native launch was accepted, but its child could not acquire it.
		m.inspection.Running = false
		m.inspection.Failure = "the native child could not acquire the data directory"
	}
	return nil
}

func TestNativeStartupRequiresServiceExecutionForReadiness(t *testing.T) {
	for _, verb := range []string{"start", "restart"} {
		for _, readiness := range []string{lifecycle.ReadinessReady, lifecycle.ReadinessReadyForSetup} {
			for _, execution := range []lifecycle.ExecutionKind{lifecycle.ExecutionForeground, lifecycle.ExecutionService} {
				t.Run(verb+"/"+readiness+"/"+string(execution), func(t *testing.T) {
					spec := managedTestSpec(t)
					if readiness == lifecycle.ReadinessReadyForSetup {
						spec.Mode = lifecycle.RoleDev
						spec.InstanceID = lifecycle.NewInstanceID(spec.AccountID, spec.Mode, spec.DataDirectory).String()
					}
					saveManagedTestSpec(t, spec)
					manager := &readinessExecutionManager{
						nativeStartRecorder: &nativeStartRecorder{t: t, installed: true},
						execution:           execution, readiness: readiness,
					}
					err := runLifecycleWithController(spec.Mode.String(), verb, nativeRecorderController(manager), []string{"--data-dir", spec.DataDirectory, "--yes"}...)
					if execution == lifecycle.ExecutionService {
						assert.NoError(t, err)
					} else {
						assert.ErrorContains(t, err, "foreground", "native startup must not accept the competing foreground attempt")
					}
					require.Len(t, manager.starts, 1)
					require.NotNil(t, manager.runtime)
					status, observeErr := lifecycle.Observe(t.Context(), spec.DataDirectory)
					require.NoError(t, observeErr)
					assert.Equal(t, new(execution), status.Execution)
					assert.Equal(t, lifecycle.ProcessRunning, status.Process.State)
					assert.Equal(t, new(readiness), status.Readiness)
					assert.False(t, manager.runtime.StopRequested(), "the command must preserve the process that owns the directory")
				})
			}
		}
	}
}

func TestReadinessRejectsMissingOrInvalidExecution(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		execution *lifecycle.ExecutionKind
	}{
		{name: "missing"},
		{name: "empty", execution: new(lifecycle.ExecutionKind(""))},
		{name: "unknown", execution: new(lifecycle.ExecutionKind("unexpected"))},
	} {
		t.Run(test.name, func(t *testing.T) {
			observations := 0
			err := waitForReadinessObserved(t.Context(), "hub", mustCanonicalDir(t, t.TempDir()), 30*time.Second, "", lifecycle.ExecutionService, func(context.Context) (lifecycle.Status, error) {
				observations++
				return lifecycle.Status{
					Process:   lifecycle.ProcessStatus{State: lifecycle.ProcessRunning},
					Readiness: new(lifecycle.ReadinessReady), Execution: test.execution,
				}, nil
			})
			require.ErrorContains(t, err, "execution")
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			assert.Equal(t, 1, observations, "unverified execution must refuse immediately")
		})
	}
}

func TestSavedRuntimeOverridesReplaceOnlyExplicitFlags(t *testing.T) {
	t.Parallel()
	spec := managedTestSpec(t)
	spec.RuntimeArguments = []string{"--listen", "127.0.0.1:4100", "--listen", "127.0.0.1:4200", "--log-level", "debug"}
	file := filepath.Join(t.TempDir(), "environment.yaml")
	require.NoError(t, os.WriteFile(file, []byte("TOKEN: private\n"), 0o600))
	spec.EnvironmentFile = &file
	configuration, options, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", spec.DataDirectory, "--listen", "127.0.0.1:4300", "--environment-file="})
	require.NoError(t, err)
	updated, err := commandServiceSpec(configuration, options, spec.Startup, &spec, spec.Executable)
	require.NoError(t, err)
	require.Nil(t, updated.EnvironmentFile)
	assert.Equal(t, []string{"--listen", "127.0.0.1:4300", "--log-level", "debug"}, updated.RuntimeArguments)
	assert.Equal(t, []string{"--listen", "127.0.0.1:4100", "--listen", "127.0.0.1:4200", "--log-level", "debug"}, spec.RuntimeArguments, "do not mutate the previous snapshot")
	require.NotNil(t, spec.EnvironmentFile)
}

func TestEveryLifecycleLeafResolvesTheSameConfiguredInstance(t *testing.T) {
	for _, mode := range []string{"hub", "worker", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			configuration := filepath.Join(directory, "instance.yaml")
			require.NoError(t, os.WriteFile(configuration, []byte("data_dir: selected-data\n"), 0o600))
			environment := "LEAPMUX_HUB_DATA_DIR"
			if mode == "worker" {
				environment = "LEAPMUX_WORKER_DATA_DIR"
			}
			for _, source := range []string{"configuration", "environment", "explicit"} {
				t.Run(source, func(t *testing.T) {
					selected := filepath.Join(directory, "selected-data")
					t.Setenv(environment, "")
					require.NoError(t, os.Unsetenv(environment))
					args := []string{"--config", configuration}
					if source != "configuration" {
						selected = filepath.Join(directory, "environment-data")
						t.Setenv(environment, selected)
					}
					if source == "explicit" {
						selected = filepath.Join(directory, "explicit-data")
						args = append(args, "--data-dir", selected)
					}
					canonical := mustCanonicalDir(t, selected)
					for _, verb := range []string{"run", "start", "stop", "restart", "status", "enable", "disable"} {
						resolved, _, err := loadLifecycleCommand(mode, verb, args)
						require.NoError(t, err, verb)
						assert.Equal(t, canonical, resolved.dataDirectory, verb)
					}
					assert.NoDirExists(t, selected, "selection itself must remain read-only")
				})
			}
		})
	}
}

func TestConcurrentLifecycleCommandsSerializeNativeMutation(t *testing.T) {
	root := mustCanonicalDir(t, t.TempDir())
	entered, release := make(chan struct{}), make(chan struct{})
	manager := &nativeStartRecorder{t: t, onInstall: func(servicelaunch.LaunchSpec) { close(entered); <-release }}
	controller := nativeRecorderController(manager)
	done := make(chan error, 1)
	go func() {
		done <- runLifecycleWithController("hub", "start", controller, []string{"--data-dir", root, "--startup=boot", "--yes"}...)
	}()
	<-entered
	for _, verb := range []string{"start", "restart", "stop", "disable"} {
		var err error
		if verb == "start" || verb == "restart" {
			err = runLifecycleWithController("hub", verb, controller, []string{"--data-dir", root, "--yes"}...)
		} else {
			err = runMode(t, "hub", verb, "--data-dir", root)
		}
		assert.ErrorContains(t, err, "operation", verb)
	}
	assert.Len(t, manager.installs, 1)
	assert.Empty(t, manager.starts)
	close(release)
	require.NoError(t, <-done)
	assert.Len(t, manager.starts, 1)
}

func TestReadinessWaitReportsCleanExitBeforeReady(t *testing.T) {
	t.Parallel()
	root := mustCanonicalDir(t, t.TempDir())
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: lifecycle.RoleHub, DataDir: root, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	require.NoError(t, runtime.Finish(nil))
	require.ErrorContains(t, waitForReadiness(t.Context(), "hub", root, time.Second), "exited before it became ready")
}

func (m *nativeStartRecorder) Inspect(ctx context.Context, spec servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
	if m.inspect != nil {
		return m.inspect(ctx, spec)
	}
	if m.inspection != nil || m.inspectErr != nil {
		if m.inspection == nil {
			return servicelaunch.NativeStatus{}, m.inspectErr
		}
		return *m.inspection, m.inspectErr
	}
	return servicelaunch.NativeStatus{Installed: m.installed, DefinitionMatches: m.installed}, nil
}

func TestRestartWaitsForNativeExitAfterApplicationJoin(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	manager := &nativeStartRecorder{t: t, installed: true}
	live := manager.serve(spec, lifecycle.ExecutionService)
	inspectionsAfterStop := 0
	manager.inspect = func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
		if live.StopRequested() {
			inspectionsAfterStop++
		}
		return servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Running: inspectionsAfterStop < 2}, nil
	}
	manager.authorize = func(context.Context, servicelaunch.LaunchSpec) error {
		assert.False(t, live.StopRequested())
		return nil
	}
	require.NoError(t, runLifecycleWithController("hub", "restart", nativeRecorderController(manager), "--data-dir", spec.DataDirectory, "--yes"))
	assert.GreaterOrEqual(t, inspectionsAfterStop, 2)
	assert.Equal(t, []string{"authorize", "stop", "join", "start", "ready"}, manager.trace())
}

func TestStatusReconcilesNativeDefinitionWithoutMutation(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name       string
		native     servicelaunch.NativeStatus
		inspectErr error
		process    string
		configured bool
		diagnostic string
	}{
		{name: "missing", process: lifecycle.ProcessStopped, diagnostic: "missing"},
		{name: "drift", native: servicelaunch.NativeStatus{Installed: true}, process: lifecycle.ProcessStopped, diagnostic: "differs"},
		{name: "failed before application", native: servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Failure: "executable missing"}, process: lifecycle.ProcessFailed, configured: true, diagnostic: "executable missing"},
		{name: "native query refusal", inspectErr: assert.AnError, process: lifecycle.ProcessStopped, diagnostic: assert.AnError.Error()},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			spec := managedTestSpec(t)
			saveManagedTestSpec(t, spec)
			configuration, _, err := loadLifecycleCommand("hub", "status", []string{"--data-dir", spec.DataDirectory})
			require.NoError(t, err)
			manager := &nativeStartRecorder{t: t, inspection: &scenario.native, inspectErr: scenario.inspectErr}
			status, _ := observeLifecycleModeWithController(context.Background(), configuration, nativeRecorderController(manager))
			assert.Equal(t, scenario.process, status.Process.State)
			assert.Equal(t, scenario.configured, status.Configured)
			assert.Contains(t, fmt.Sprint(status.Diagnostics), scenario.diagnostic)
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
			saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
			require.NoError(t, err)
			assert.True(t, saved.Equal(spec))
		})
	}
}

func TestStatusJSONPreservesRuntimeObservationFailure(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	runtimeRecordPath := lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(runtimeRecordPath)))
	require.NoError(t, os.WriteFile(runtimeRecordPath, []byte("[invalid YAML"), 0o600))
	manager := &nativeStartRecorder{t: t, installed: true}
	output := testutil.CaptureStdout(t, func() {
		err := runLifecycleWithController("hub", "status", nativeRecorderController(manager), []string{"--data-dir", spec.DataDirectory, "--json"}...)
		require.ErrorIs(t, err, errUnresponsiveExit)
	})
	status := statusFromJSON[lifecycle.Status](t, output)
	assert.Contains(t, fmt.Sprint(status.Diagnostics), "runtime record")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)
}
func (m *nativeStartRecorder) Install(_ context.Context, spec servicelaunch.LaunchSpec) error {
	m.record("install")
	if m.installErr != nil {
		return m.installErr
	}
	m.installs = append(m.installs, spec)
	if m.onInstall != nil {
		m.onInstall(spec)
	}
	m.installed = true
	return nil
}
func (m *nativeStartRecorder) Start(_ context.Context, spec servicelaunch.LaunchSpec) error {
	m.record("start")
	m.starts = append(m.starts, spec)
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionService})
	if err != nil {
		return err
	}
	m.t.Cleanup(func() { require.NoError(m.t, runtime.Finish(nil)) })
	runtime.SetAccessURL(m.accessURL)
	runtime.SetReadiness(lifecycle.ReadinessReady)
	m.record("ready")
	return nil
}
func (*nativeStartRecorder) Stop(context.Context, servicelaunch.LaunchSpec) error { return nil }
func (m *nativeStartRecorder) Remove(context.Context, servicelaunch.LaunchSpec) error {
	m.record("remove")
	return nil
}
func (*nativeStartRecorder) Diagnose(context.Context, servicelaunch.LaunchSpec) ([]string, error) {
	return nil, nil
}

func nativeRecorderController(manager servicelaunch.Manager) nativeControllerFactory {
	return func(mode, root string) (*servicelaunch.Controller, error) {
		controller, err := nativeController(mode, root)
		if err != nil {
			return nil, err
		}
		controller.Manager = manager
		if recorder, ok := manager.(*nativeStartRecorder); ok {
			save := controller.SaveSpec
			controller.SaveSpec = func(spec lifecycle.ServiceSpec) error { recorder.record("save"); return save(spec) }
		}
		return controller, nil
	}
}

func TestPlainNativeStartPreservesSavedConfiguration(t *testing.T) {
	for _, verb := range []string{"start", "restart"} {
		t.Run(verb, func(t *testing.T) {
			spec := managedTestSpec(t)
			spec.RuntimeArguments = []string{"--log-level", "debug"}
			spec.RuntimeEnvironment = map[string]string{"PATH": "/saved/provider/bin"}
			require.NoError(t, servicelaunch.ShareStateLocation(&spec))
			environment := filepath.Join(t.TempDir(), "environment.yaml")
			require.NoError(t, os.WriteFile(environment, []byte("API_KEY: private\n"), 0o600))
			spec.EnvironmentFile = &environment
			saveManagedTestSpec(t, spec)
			manager := &nativeStartRecorder{t: t, installed: true}
			err := runLifecycleWithController("hub", verb, nativeRecorderController(manager), []string{"--data-dir", spec.DataDirectory, "--yes"}...)
			require.NoError(t, err)
			assert.Empty(t, manager.installs, "plain execution must not rewrite the saved configuration")
			require.Len(t, manager.starts, 1)
			launch, err := servicelaunch.LaunchSpecFromService(spec)
			require.NoError(t, err)
			assert.Equal(t, launch, manager.starts[0])
			saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
			require.NoError(t, err)
			assert.Equal(t, spec, saved)
		})
	}
}

func TestEnableRefusesActiveMaterialChangesBeforeNativeAccess(t *testing.T) {
	for _, field := range []string{"startup", "configuration", "arguments", "environment", "executable"} {
		t.Run(field, func(t *testing.T) {
			spec := managedTestSpec(t)
			if field == "executable" {
				spec.Executable = filepath.Join(spec.DataDirectory, "old-leapmux")
			}
			saveManagedTestSpec(t, spec)
			runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionForeground})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, runtime.Finish(nil)) })
			args := []string{"--data-dir", spec.DataDirectory, "--yes"}
			switch field {
			case "startup":
				args = append(args, "--startup=login")
			case "configuration":
				args = append(args, "--config", filepath.Join(t.TempDir(), "different.yaml"))
			case "arguments":
				args = append(args, "--log-level", "debug")
			case "environment":
				file := filepath.Join(t.TempDir(), "environment.yaml")
				require.NoError(t, os.WriteFile(file, []byte("TOKEN: private\n"), 0o600))
				args = append(args, "--environment-file", file)
			}
			manager := &nativeStartRecorder{t: t, inspect: func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
				t.Fatal("a refused material change inspected native state")
				return servicelaunch.NativeStatus{}, nil
			}}
			err = runLifecycleWithController("hub", "enable", nativeRecorderController(manager), args...)
			require.ErrorContains(t, err, "stop")
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
			saved, err := lifecycle.ReadServiceSpec(runtime.Paths().ServiceSpec)
			require.NoError(t, err)
			assert.True(t, saved.Equal(spec))
		})
	}
}

func TestNativeConfigurationRetainsPreflightLeases(t *testing.T) {
	for _, mode := range []lifecycle.Role{lifecycle.RoleHub, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(mode.String(), func(t *testing.T) {
			root := mustCanonicalDir(t, t.TempDir())
			owner := lifecycle.NewDirectoryOwner(mode, root)
			manager := &nativeStartRecorder{t: t}
			manager.onInstall = func(spec servicelaunch.LaunchSpec) {
				lease, err := lifecycle.AcquireDirectory(owner, mode, root)
				if lease != nil {
					_ = lease.Close()
				}
				assert.Error(t, err, "configuration must retain the root lease")
				if mode.Combined() {
					for _, component := range []lifecycle.Role{lifecycle.RoleHub, lifecycle.RoleWorker} {
						lease, err := lifecycle.AcquireDirectory(owner, component, filepath.Join(root, component.String()))
						if lease != nil {
							_ = lease.Close()
						}
						assert.Error(t, err, "configuration must retain the component lease")
					}
				}
			}
			err := runLifecycleWithController(mode.String(), "start", nativeRecorderController(manager), []string{"--data-dir", root, "--startup=boot", "--yes"}...)
			require.NoError(t, err, "the native child must acquire the released preflight leases")
			require.Len(t, manager.starts, 1)
		})
	}
}

func TestNativeReadinessObservationUsesLiveApplicationEvidence(t *testing.T) {
	t.Parallel()
	spec := managedTestSpec(t)
	spec.Mode = lifecycle.RoleWorker
	spec.InstanceID = lifecycle.NewInstanceID(spec.AccountID, spec.Mode, spec.DataDirectory).String()
	saveManagedTestSpec(t, spec)
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionService})
	require.NoError(t, err)
	defer func() { require.NoError(t, runtime.Finish(nil)) }()
	configuration, _, err := loadLifecycleCommand(spec.Mode.String(), "start", []string{"--data-dir", spec.DataDirectory})
	require.NoError(t, err)
	configuration.readRegistration = func() (lifecycle.RegistrationStatus, error) {
		t.Fatal("live readiness must not reload or restore saved credentials")
		return lifecycle.RegistrationStatus{}, nil
	}
	inspections := 0
	manager := &nativeStartRecorder{t: t, installed: true, inspect: func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
		inspections++
		return servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Running: true}, nil
	}}
	for _, readiness := range []string{lifecycle.ReadinessStarting, lifecycle.ReadinessReady} {
		runtime.SetReadiness(readiness)
		for range 3 {
			status, err := observeNativeStartupWithController(t.Context(), configuration, nativeRecorderController(manager))
			require.NoError(t, err)
			require.NotNil(t, status.Readiness)
			assert.Equal(t, readiness, *status.Readiness)
		}
	}
	assert.Zero(t, inspections, "live authenticated readiness does not require native inspection")
}

func TestNativeStartupSelectionPreservesPrecedenceAndReadErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		requested, saved lifecycle.StartupKind
		readErr          error
		want             lifecycle.StartupKind
		failure          bool
	}{
		{lifecycle.StartupBoot, lifecycle.StartupLogin, nil, lifecycle.StartupBoot, false},
		{"", lifecycle.StartupLogin, nil, lifecycle.StartupLogin, false},
		{lifecycle.StartupBoot, "", os.ErrNotExist, lifecycle.StartupBoot, false},
		{"", "", os.ErrNotExist, "", true},
		{lifecycle.StartupBoot, "", assert.AnError, "", true},
	} {
		calls := 0
		controller := &servicelaunch.Controller{ReadSpec: func() (lifecycle.ServiceSpec, error) {
			calls++
			return lifecycle.ServiceSpec{Startup: test.saved}, test.readErr
		}}
		selection, err := selectNativeStartup(t.Context(), &bytes.Buffer{}, strings.NewReader(""), controller, test.requested, true, nil)
		assert.Equal(t, 1, calls)
		if test.failure {
			require.Error(t, err)
			if errors.Is(test.readErr, assert.AnError) {
				assert.ErrorIs(t, err, assert.AnError)
			} else {
				assert.ErrorContains(t, err, "--startup is required")
				assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
			}
		} else {
			require.NoError(t, err)
			assert.Equal(t, test.want, selection.startup)
			assert.Equal(t, test.readErr == nil, selection.saved != nil)
		}
	}
}

func TestNativeStartupObservationPreservesPrepublicationEvidence(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		spec := managedTestSpec(t)
		saveManagedTestSpec(t, spec)
		configuration, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", spec.DataDirectory})
		require.NoError(t, err)
		manager := &nativeStartRecorder{t: t, inspection: &servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Running: !failed}}
		if failed {
			manager.inspection.Failure = "native child failed before publication"
		}
		status, err := observeNativeStartupWithController(t.Context(), configuration, nativeRecorderController(manager))
		if failed {
			require.ErrorIs(t, err, errNativeStartupFailed)
			assert.Equal(t, lifecycle.ProcessFailed, status.Process.State)
			status.Diagnostics = nil
			calls := 0
			result := waitForReadinessObserved(t.Context(), "hub", spec.DataDirectory, 30*time.Second, "previous", lifecycle.ExecutionService, func(context.Context) (lifecycle.Status, error) { calls++; return status, err })
			require.ErrorContains(t, result, "failed to start")
			assert.Equal(t, 1, calls, "the failure cause must not depend on a diagnostic title or the old attempt")
		} else {
			require.NoError(t, err)
			assert.Equal(t, lifecycle.ProcessStarting, status.Process.State)
		}
	}
}

func TestReadinessWaitRejectsPreviousReadyAndFailedAttempts(t *testing.T) {
	t.Parallel()
	for _, oldState := range []string{lifecycle.ProcessRunning, lifecycle.ProcessFailed} {
		calls := 0
		err := waitForReadinessObserved(t.Context(), "hub", t.TempDir(), 30*time.Second, "previous", lifecycle.ExecutionService, func(context.Context) (lifecycle.Status, error) {
			calls++
			status := lifecycle.Status{Process: lifecycle.ProcessStatus{State: lifecycle.ProcessRunning}, Readiness: new(lifecycle.ReadinessReady), Execution: new(lifecycle.ExecutionService), Attempt: lifecycle.AttemptStatus{ID: new("new")}}
			if calls == 1 {
				status.Process.State = oldState
				status.Attempt.ID = new("previous")
			}
			return status, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 2, calls)
	}
}

func TestNativeStartupFailureDoesNotReportPreviousAttempt(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	previous := completedServiceAttempt(t, spec, "distinctive historical attempt failure", "distinctive historical attempt output")
	before, err := os.ReadFile(previous.Paths().RuntimeRecord)
	require.NoError(t, err)
	configuration, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", spec.DataDirectory})
	require.NoError(t, err)
	manager := &nativeStartRecorder{t: t, inspection: &servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Failure: "the new native child failed"}}
	calls := 0
	var result error
	output := testutil.CaptureStdout(t, func() {
		result = waitForReadinessObserved(t.Context(), "hub", spec.DataDirectory, 30*time.Second, previous.Record().AttemptID, lifecycle.ExecutionService, func(ctx context.Context) (lifecycle.Status, error) {
			calls++
			return observeNativeStartupWithController(ctx, configuration, nativeRecorderController(manager))
		})
	})
	require.ErrorIs(t, result, errNativeStartupFailed)
	assert.ErrorContains(t, result, "the new native child failed")
	assert.NotContains(t, result.Error(), "historical attempt failure")
	assert.NotContains(t, output, "historical attempt")
	assert.NotContains(t, output, previous.Paths().AttemptLogPath(previous.Record().AttemptID))
	assert.Equal(t, 1, calls)
	after, err := os.ReadFile(previous.Paths().RuntimeRecord)
	require.NoError(t, err)
	assert.Equal(t, before, after, "readiness reporting must preserve valid attempt history")
}

func completedServiceAttempt(t *testing.T, spec lifecycle.ServiceSpec, failure, output string) *lifecycle.Runtime {
	t.Helper()
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionService})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	log, err := lifecycle.AttemptLog(runtime.Paths(), runtime.Record().AttemptID)
	require.NoError(t, err)
	_, err = log.WriteString(output + "\n")
	require.NoError(t, err)
	require.NoError(t, log.Close())
	require.NoError(t, runtime.Finish(errors.New(failure)))
	return runtime
}

func TestNativeStartupTimeoutDoesNotReportPreviousAttempt(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	previous := completedServiceAttempt(t, spec, "historical failure", "historical output")
	status := previous.Status()
	status.Process.State = lifecycle.ProcessStarting
	status.Readiness = new(lifecycle.ReadinessStarting)
	var result error
	output := testutil.CaptureStdout(t, func() {
		result = waitForReadinessObserved(t.Context(), "hub", spec.DataDirectory, time.Millisecond, previous.Record().AttemptID, lifecycle.ExecutionService, func(ctx context.Context) (lifecycle.Status, error) {
			<-ctx.Done()
			return status, ctx.Err()
		})
	})
	require.ErrorIs(t, result, context.DeadlineExceeded)
	assert.Contains(t, output, "Startup wait expired")
	assert.NotContains(t, output, "historical output")
	assert.NotContains(t, output, previous.Paths().AttemptLogPath(previous.Record().AttemptID))
}

func TestNativeFailureRetainsFreshApplicationDiagnostics(t *testing.T) {
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	previous := completedServiceAttempt(t, spec, "historical failure", "historical output")
	current := completedServiceAttempt(t, spec, "fresh application failure", "fresh application output")
	configuration, _, err := loadLifecycleCommand("hub", "start", []string{"--data-dir", spec.DataDirectory})
	require.NoError(t, err)
	manager := &nativeStartRecorder{t: t, inspection: &servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true, Failure: "native manager reported exit"}}
	var result error
	output := testutil.CaptureStdout(t, func() {
		result = waitForReadinessObserved(t.Context(), "hub", spec.DataDirectory, 30*time.Second, previous.Record().AttemptID, lifecycle.ExecutionService, func(ctx context.Context) (lifecycle.Status, error) {
			return observeNativeStartupWithController(ctx, configuration, nativeRecorderController(manager))
		})
	})
	require.ErrorIs(t, result, errNativeStartupFailed)
	assert.ErrorContains(t, result, "fresh application failure")
	assert.ErrorContains(t, result, "native manager reported exit")
	assert.Contains(t, output, "fresh application output")
	assert.Contains(t, output, current.Paths().AttemptLogPath(current.Record().AttemptID))
	assert.NotContains(t, output, "historical output")
}

func TestNativeRestartRejectsBrokenEnvironmentBeforeStopping(t *testing.T) {
	spec := managedTestSpec(t)
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	spec.EnvironmentFile = &missing
	saveManagedTestSpec(t, spec)
	runtime, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionService})
	require.NoError(t, err)
	defer func() { require.NoError(t, runtime.Finish(nil)) }()
	runtime.SetReadiness(lifecycle.ReadinessReady)
	manager := &nativeStartRecorder{t: t, installed: true}
	err = runLifecycleWithController("hub", "restart", nativeRecorderController(manager), []string{"--data-dir", spec.DataDirectory, "--yes", "--timeout=1s"}...)
	require.ErrorContains(t, err, "environment file")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)
	select {
	case <-runtime.StopSignal():
		t.Fatal("invalid desired runtime data stopped the current instance")
	default:
	}
}

func TestNativeWorkerSelectionUsesSavedLaunchDespiteMalformedInvokingMode(t *testing.T) {
	// The default config file lies in HOME only without the XDG base
	// directories of the machine.
	testutil.ClearXDGBaseDirectories(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
		t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	}
	// A service takes its home directory from the account and not from HOME, so
	// only this variable leads it to the state directory of the test.
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	spec.RuntimeArguments = []string{"--encryption-mode", "pq"}
	saveManagedTestSpec(t, spec)
	defaultConfig := filepath.Join(accountpaths.ConfigRootIn(os.Getenv, home), "worker", "worker.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(defaultConfig), 0o700))
	yaml := fmt.Sprintf("data_dir: %q\nencryption_mode: [classic]\n", filepath.ToSlash(spec.DataDirectory))
	require.NoError(t, os.WriteFile(defaultConfig, []byte(yaml), 0o600))

	manager := &nativeStartRecorder{t: t, installed: true}
	controller := nativeRecorderController(manager)
	t.Run("status", func(t *testing.T) {
		output := testutil.CaptureStdout(t, func() {
			require.ErrorIs(t, runLifecycleWithController("worker", "status", controller, "--json"), errStoppedExit)
		})
		status := statusFromJSON[lifecycle.Status](t, output)
		assert.Equal(t, lifecycle.RegistrationRegistered, status.Registration.State)
		require.NotNil(t, status.Registration.WorkerID)
		assert.Equal(t, "worker-1", *status.Registration.WorkerID)
	})
	t.Run("stop", func(t *testing.T) {
		require.NoError(t, runLifecycleWithController("worker", "stop", controller))
	})
	t.Run("restart", func(t *testing.T) {
		require.NoError(t, runLifecycleWithController("worker", "restart", controller, "--yes"))
		require.Len(t, manager.starts, 1)
		assert.Equal(t, spec.ConfigFile, manager.starts[0].ConfigFile)
		assert.Equal(t, spec.RuntimeArguments, manager.starts[0].RuntimeArguments)
	})

	_, _, err := loadLifecycleCommand("worker", "run", nil)
	require.ErrorContains(t, err, "encryption_mode")
}

func TestNativeWorkerPreflightUsesSelectedEnvironmentLayers(t *testing.T) {
	const maxMessageSize = "LEAPMUX_WORKER_MAX_MESSAGE_SIZE"
	for _, tc := range []struct {
		name             string
		inherited        string
		fileName         string
		fileValue        string
		savedName        string
		savedValue       string
		preflightMessage string
	}{
		{"saved alias overrides file alias", "invalid", "LEAPMUX_WORKER_max_message_size", "1000000000", maxMessageSize, "0", ""},
		{"invalid saved override", "0", maxMessageSize, "0", maxMessageSize, "1000000000", "max_message_size"},
		{"caller-only invalid value", "1000000000", maxMessageSize, "0", maxMessageSize, "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(maxMessageSize, tc.inherited)
			spec := managedModeTestSpec(t, lifecycle.RoleWorker)
			file := filepath.Join(t.TempDir(), "environment.yaml")
			require.NoError(t, os.WriteFile(file, fmt.Appendf(nil, "%s: %q\n", tc.fileName, tc.fileValue), 0o600))
			spec.EnvironmentFile = &file
			spec.RuntimeEnvironment = map[string]string{tc.savedName: tc.savedValue}
			path := saveManagedTestSpec(t, spec)

			manager := &nativeStartRecorder{t: t, installed: true}
			err := runLifecycleWithController("worker", "enable", nativeRecorderController(manager),
				"--data-dir", spec.DataDirectory, "--yes")
			if tc.preflightMessage != "" {
				require.ErrorContains(t, err, tc.preflightMessage)
				assert.Empty(t, manager.installs)
				assert.Empty(t, manager.starts)
				return
			}
			require.NoError(t, err)
			require.Len(t, manager.installs, 1)
			assert.Empty(t, manager.starts, "enable does not start the service")
			assert.Equal(t, tc.inherited, os.Getenv(maxMessageSize))

			directory, err := os.Getwd()
			require.NoError(t, err)
			ready, err := runManagedLifecycleForTest(t, spec.Mode, path)
			require.NoError(t, err)
			assert.True(t, ready)
			restoredDirectory, err := os.Getwd()
			require.NoError(t, err)
			assert.Equal(t, directory, restoredDirectory)
			assert.Equal(t, tc.inherited, os.Getenv(maxMessageSize))
		})
	}
}

func TestNativeRestartRejectsUnsupportedSavedEncryptionMode(t *testing.T) {
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	spec.RuntimeArguments = []string{"--encryption-mode", "classic"}
	saveManagedTestSpec(t, spec)
	manager := &nativeStartRecorder{t: t, installed: true}
	controller := nativeRecorderController(manager)

	err := runLifecycleWithController("worker", "restart", controller,
		"--data-dir", spec.DataDirectory, "--yes")
	require.ErrorContains(t, err, "encryption mode")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)

	err = runLifecycleWithController("worker", "restart", controller,
		"--data-dir", spec.DataDirectory, "--yes", "--encryption-mode", "pq")
	require.NoError(t, err)
	require.Len(t, manager.starts, 1)
	assert.Equal(t, []string{"--encryption-mode", "pq"}, manager.starts[0].RuntimeArguments)
}

func TestNativeRestartRejectsSavedWorkerRegistrationFlags(t *testing.T) {
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	spec.RuntimeArguments = []string{"--hub", "http://127.0.0.1:1"}
	saveManagedTestSpec(t, spec)
	manager := &nativeStartRecorder{t: t, installed: true}

	err := runLifecycleWithController("worker", "restart", nativeRecorderController(manager),
		"--data-dir", spec.DataDirectory, "--yes")
	require.ErrorContains(t, err, "belongs to `leapmux daemon worker register`")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)
}

// desiredSpec derives the specification an enable or start proposes:
// this executable, this configuration, this account, and the chosen
// startup kind.
func desiredSpec(mode string, startup lifecycle.StartupKind, dataDir string, configArgs []string) (lifecycle.ServiceSpec, error) {
	args := append([]string{"--data-dir", dataDir}, configArgs...)
	configuration, options, err := loadLifecycleCommand(mode, "start", args)
	if err != nil {
		return lifecycle.ServiceSpec{}, err
	}
	executable, err := currentExecutable()
	if err != nil {
		return lifecycle.ServiceSpec{}, err
	}
	return serviceSpecFromConfiguration(configuration, options, startup, executable)
}

func waitForReadiness(ctx context.Context, mode, canonical string, timeout time.Duration) error {
	return waitForReadinessObserved(ctx, mode, canonical, timeout, "", lifecycle.ExecutionForeground, func(ctx context.Context) (lifecycle.Status, error) {
		return lifecycle.Observe(ctx, canonical)
	})
}

func waitForReadinessObserved(parent context.Context, mode, _ string, timeout time.Duration, previousAttempt string, expectedExecution lifecycle.ExecutionKind, observe func(context.Context) (lifecycle.Status, error)) error {
	_, err := waitForReadinessWithOutput(parent, readinessWaitOptions{
		out:               os.Stdout,
		mode:              mode,
		timeout:           timeout,
		previousAttempt:   previousAttempt,
		expectedExecution: expectedExecution,
		observe:           observe,
	})
	return err
}

func TestPersistentRootFlagsDoNotLeakIntoRuntimeArguments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{
			name: "up with format json and color never",
			args: []string{"up", "--startup", "login", "--yes", "--format", "json", "--color", "never", "--wide", "--no-header"},
		},
		{
			name: "daemon solo start with json and fields",
			args: []string{"daemon", "solo", "start", "--startup", "login", "--yes", "--json", "--fields", "status"},
		},
		{
			name: "daemon hub enable with format tsv and color never",
			args: []string{"daemon", "hub", "enable", "--startup", "login", "--yes", "--format", "tsv", "--color", "never"},
		},
		{
			name: "daemon worker enable with format ndjson and wide",
			args: []string{"daemon", "worker", "enable", "--startup", "boot", "--yes", "--format", "ndjson", "--wide", "--no-header", "--fields", "status"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := mustCanonicalDir(t, t.TempDir())
			manager := &nativeStartRecorder{t: t}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(manager)
			var stdout, stderr bytes.Buffer
			args := append(append([]string(nil), tc.args...), "--data-dir", root, "--log-level", "debug")
			code := runCLI(t.Context(), args, strings.NewReader(""), &stdout, &stderr, runners)
			require.Equal(t, cli.ExitOK, code, "stderr: %s stdout: %s", stderr.String(), stdout.String())

			saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(root).ServiceSpec)
			require.NoError(t, err)
			assert.Equal(t, []string{"--log-level", "debug"}, saved.RuntimeArguments)
		})
	}

	t.Run("repeatable slice and boolean runtime flags survive while root flags are excluded", func(t *testing.T) {
		workerRoot := mustCanonicalDir(t, t.TempDir())
		workerMgr := &nativeStartRecorder{t: t}
		workerRunners := testCLIRunners(t)
		workerRunners.modes.controller = nativeRecorderController(workerMgr)
		var stdout, stderr bytes.Buffer
		workerArgs := []string{
			"daemon", "worker", "enable",
			"--data-dir", workerRoot,
			"--startup", "login",
			"--yes",
			"--format", "json",
			"--color", "never",
			"--wide",
			"--no-header",
			"--fields", "status",
			"--use-login-shell=false",
			"--log-level", "warn",
		}
		code := runCLI(t.Context(), workerArgs, strings.NewReader(""), &stdout, &stderr, workerRunners)
		require.Equal(t, cli.ExitOK, code, "stderr: %s stdout: %s", stderr.String(), stdout.String())

		savedWorker, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(workerRoot).ServiceSpec)
		require.NoError(t, err)
		assert.Equal(t, []string{"--use-login-shell=false", "--log-level", "warn"}, savedWorker.RuntimeArguments)

		hubRoot := mustCanonicalDir(t, t.TempDir())
		hubMgr := &nativeStartRecorder{t: t}
		hubRunners := testCLIRunners(t)
		hubRunners.modes.controller = nativeRecorderController(hubMgr)
		stdout.Reset()
		stderr.Reset()
		hubArgs := []string{
			"daemon", "hub", "enable",
			"--data-dir", hubRoot,
			"--startup", "login",
			"--yes",
			"--format", "tsv",
			"--color", "never",
			"--listen", "127.0.0.1:4401",
			"--listen", "127.0.0.1:4402",
		}
		code = runCLI(t.Context(), hubArgs, strings.NewReader(""), &stdout, &stderr, hubRunners)
		require.Equal(t, cli.ExitOK, code, "stderr: %s stdout: %s", stderr.String(), stdout.String())

		savedHub, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(hubRoot).ServiceSpec)
		require.NoError(t, err)
		assert.Equal(t, []string{"--listen", "127.0.0.1:4401", "--listen", "127.0.0.1:4402"}, savedHub.RuntimeArguments)
	})
}

func TestFormatTSVSuppressesModeBanner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		args        []string
		wantCode    int
		wantBanners []string
	}{
		{
			name:        "status with format tsv suppresses banner",
			args:        []string{"daemon", "hub", "status", "--format", "tsv"},
			wantCode:    cli.ExitStopped,
			wantBanners: nil,
		},
		{
			name:        "status with format ndjson suppresses banner",
			args:        []string{"daemon", "hub", "status", "--format", "ndjson"},
			wantCode:    cli.ExitStopped,
			wantBanners: nil,
		},
		{
			name:        "stop with format tsv suppresses banner",
			args:        []string{"daemon", "hub", "stop", "--format", "tsv"},
			wantCode:    cli.ExitOK,
			wantBanners: nil,
		},
		{
			name:        "disable with format json suppresses banner",
			args:        []string{"daemon", "hub", "disable", "--format", "json"},
			wantCode:    cli.ExitOK,
			wantBanners: nil,
		},
		{
			name:        "status with text format emits banner",
			args:        []string{"daemon", "hub", "status"},
			wantCode:    cli.ExitStopped,
			wantBanners: []string{"hub"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var banners []string
			root := mustCanonicalDir(t, t.TempDir())
			// A stopped instance: stop refuses a directory that holds none.
			seedStoppedInstance(t, lifecycle.RoleHub, root)
			manager := &nativeStartRecorder{t: t}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(manager)
			runners.modes.printBanner = func(mode string) { banners = append(banners, mode) }
			var stdout, stderr bytes.Buffer
			code := runCLI(t.Context(), append(append([]string(nil), tc.args...), "--data-dir", root), strings.NewReader(""), &stdout, &stderr, runners)
			assert.Equal(t, tc.wantCode, code, stderr.String())
			assert.Equal(t, tc.wantBanners, banners)
		})
	}
}

func TestWaitForReadinessRoutesTimeoutAndFailureToProvidedWriter(t *testing.T) {
	t.Run("timeout stops spinner and writes to out", func(t *testing.T) {
		var buf bytes.Buffer
		beforeCalled := false
		outStdout := testutil.CaptureStdout(t, func() {
			_, err := waitForReadinessWithOutput(t.Context(), readinessWaitOptions{
				out: &buf,
				beforePrint: func() {
					assert.Empty(t, buf.String(), "beforePrint must run before timeout prose is written")
					beforeCalled = true
				},
				mode:              "hub",
				timeout:           time.Millisecond,
				expectedExecution: lifecycle.ExecutionService,
				observe: func(ctx context.Context) (lifecycle.Status, error) {
					<-ctx.Done()
					return lifecycle.Status{}, ctx.Err()
				},
			})
			require.ErrorIs(t, err, context.DeadlineExceeded)
		})
		assert.True(t, beforeCalled)
		assert.Empty(t, outStdout, "timeout prose must not write to os.Stdout")
		assert.Contains(t, buf.String(), "Startup wait expired")
	})

	t.Run("failure writes to out instead of os.Stdout", func(t *testing.T) {
		var buf bytes.Buffer
		reason := "bind failed"
		outStdout := testutil.CaptureStdout(t, func() {
			_, err := waitForReadinessWithOutput(t.Context(), readinessWaitOptions{
				out:               &buf,
				mode:              "hub",
				timeout:           30 * time.Second,
				expectedExecution: lifecycle.ExecutionService,
				observe: func(context.Context) (lifecycle.Status, error) {
					return lifecycle.Status{
						Process: lifecycle.ProcessStatus{State: lifecycle.ProcessFailed},
						Attempt: lifecycle.AttemptStatus{Error: &reason},
					}, nil
				},
			})
			require.ErrorContains(t, err, reason)
		})
		assert.Empty(t, outStdout, "failure report must not write to os.Stdout")
		assert.Contains(t, buf.String(), "Hub failed to start.")
	})
}

func TestDecliningPromptApplyReportsUnchangedInJSON(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	interactive := func() bool { return true }

	for _, verb := range []string{"enable", "start"} {
		t.Run(verb, func(t *testing.T) {
			root := mustCanonicalDir(t, t.TempDir())
			manager := &nativeStartRecorder{t: t}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(manager)
			runners.modes.isInteractive = interactive
			var stdout, stderr bytes.Buffer
			code := runCLI(
				t.Context(),
				[]string{"daemon", "hub", verb, "--data-dir", root, "--startup", "login", "--json"},
				strings.NewReader("n\n"),
				&stdout,
				&stderr,
				runners,
			)
			require.Equal(t, cli.ExitOK, code, stderr.String())
			var env struct {
				Data lifecycleActionResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), stdout.String())
			assert.Equal(t, "hub", env.Data.Mode)
			assert.Equal(t, verb, env.Data.Verb)
			assert.Equal(t, "unchanged", env.Data.Status)
			assert.Equal(t, lifecycle.StartupLogin, env.Data.Startup)
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
			assert.Contains(t, stderr.String(), "Configuration unchanged")
		})

		t.Run(verb+" text mode writes decline to stderr and keeps stdout empty", func(t *testing.T) {
			root := mustCanonicalDir(t, t.TempDir())
			manager := &nativeStartRecorder{t: t}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(manager)
			runners.modes.isInteractive = interactive
			var stdout, stderr bytes.Buffer
			code := runCLI(
				t.Context(),
				[]string{"daemon", "hub", verb, "--data-dir", root, "--startup", "login"},
				strings.NewReader("n\n"),
				&stdout,
				&stderr,
				runners,
			)
			require.Equal(t, cli.ExitOK, code, stderr.String())
			assert.Empty(t, stdout.String())
			assert.Contains(t, stderr.String(), "Configuration unchanged")
			assert.Empty(t, manager.installs)
			assert.Empty(t, manager.starts)
		})
	}
}

func TestLifecycleActionResultRenderText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		result lifecycleActionResult
		want   string
	}{
		{
			name:   "unchanged renders nothing",
			result: lifecycleActionResult{Mode: "hub", Verb: "enable", Status: "unchanged", Startup: lifecycle.StartupLogin},
			want:   "",
		},
		{
			name:   "started ready with url",
			result: lifecycleActionResult{Mode: "solo", Verb: "start", Status: "started", URL: "http://127.0.0.1:4327", readiness: lifecycle.ReadinessReady},
			want:   "Solo started.\nOpen http://127.0.0.1:4327 in your browser.\n",
		},
		{
			name:   "started ready for setup with url",
			result: lifecycleActionResult{Mode: "dev", Verb: "start", Status: "started", URL: "http://127.0.0.1:4327", readiness: lifecycle.ReadinessReadyForSetup},
			want:   "Dev started.\nOpen http://127.0.0.1:4327 in your browser to create the first administrator.\n",
		},
		{
			name:   "restarted without url",
			result: lifecycleActionResult{Mode: "worker", Verb: "restart", Status: "restarted"},
			want:   "Worker restarted.\n",
		},
		{
			name:   "stopped",
			result: lifecycleActionResult{Mode: "solo", Verb: "stop", Status: "stopped"},
			want:   "Stopped.\n",
		},
		{
			name:   "not_running",
			result: lifecycleActionResult{Mode: "solo", Verb: "stop", Status: "not_running"},
			want:   "Not running.\n",
		},
		{
			name:   "configured",
			result: lifecycleActionResult{Mode: "hub", Verb: "enable", Status: "configured", Startup: lifecycle.StartupBoot},
			want:   "Configured. Hub starts automatically at boot.\n",
		},
		{
			name:   "disabled",
			result: lifecycleActionResult{Mode: "hub", Verb: "disable", Status: "disabled"},
			want:   "Startup configuration removed. Application data, Worker credentials, and logs are preserved.\n",
		},
		{
			name:   "not_configured",
			result: lifecycleActionResult{Mode: "hub", Verb: "disable", Status: "not_configured"},
			want:   "No startup configuration.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			require.NoError(t, tc.result.RenderText(&buf))
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

func TestUpAndDownExecutionTextJSONAndQuietRejection(t *testing.T) {
	t.Run("up starts solo in text and json modes", func(t *testing.T) {
		root := mustCanonicalDir(t, t.TempDir())
		manager := &nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4330"}
		runners := testCLIRunners(t)
		runners.modes.controller = nativeRecorderController(manager)

		var stdout, stderr bytes.Buffer
		code := runCLI(t.Context(), []string{"up", "--data-dir", root, "--startup", "login", "--yes"}, strings.NewReader(""), &stdout, &stderr, runners)
		require.Equal(t, cli.ExitOK, code, stderr.String())
		assert.Contains(t, stdout.String(), "Solo started.\nOpen http://127.0.0.1:4330 in your browser.\n")

		rootJSON := mustCanonicalDir(t, t.TempDir())
		managerJSON := &nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4331"}
		runnersJSON := testCLIRunners(t)
		runnersJSON.modes.controller = nativeRecorderController(managerJSON)
		var jsonOut, jsonErr bytes.Buffer
		code = runCLI(t.Context(), []string{"up", "--data-dir", rootJSON, "--startup", "login", "--yes", "--json"}, strings.NewReader(""), &jsonOut, &jsonErr, runnersJSON)
		require.Equal(t, cli.ExitOK, code, jsonErr.String())
		var env struct {
			Data lifecycleActionResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(jsonOut.Bytes(), &env), jsonOut.String())
		assert.Equal(t, "solo", env.Data.Mode)
		assert.Equal(t, "start", env.Data.Verb)
		assert.Equal(t, "started", env.Data.Status)
		assert.Equal(t, "http://127.0.0.1:4331", env.Data.URL)
	})

	t.Run("down stops a running solo instance in text and json modes", func(t *testing.T) {
		for _, asJSON := range []bool{false, true} {
			name := "text"
			if asJSON {
				name = "json"
			}
			t.Run(name, func(t *testing.T) {
				root := mustCanonicalDir(t, t.TempDir())
				rt, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{
					Mode:      lifecycle.RoleSolo,
					DataDir:   root,
					Execution: lifecycle.ExecutionForeground,
				})
				require.NoError(t, err)
				rt.SetReadiness(lifecycle.ReadinessReady)

				stopDone := make(chan error, 1)
				stopCtx, cancelStop := context.WithCancel(t.Context())
				defer cancelStop()
				go func() {
					select {
					case <-rt.StopSignal():
						stopDone <- rt.Finish(nil)
					case <-stopCtx.Done():
						stopDone <- rt.Finish(nil)
					}
				}()

				manager := &nativeStartRecorder{t: t}
				runners := testCLIRunners(t)
				runners.modes.controller = nativeRecorderController(manager)
				args := []string{"down", "--data-dir", root}
				if asJSON {
					args = append(args, "--json")
				}
				var stdout, stderr bytes.Buffer
				code := runCLI(t.Context(), args, strings.NewReader(""), &stdout, &stderr, runners)
				require.Equal(t, cli.ExitOK, code, stderr.String())
				require.NoError(t, <-stopDone)

				if asJSON {
					var env struct {
						Data lifecycleActionResult `json:"data"`
					}
					require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), stdout.String())
					assert.Equal(t, "solo", env.Data.Mode)
					assert.Equal(t, "stop", env.Data.Verb)
					assert.Equal(t, "stopped", env.Data.Status)
					require.NotNil(t, env.Data.Stopped)
					assert.True(t, *env.Data.Stopped)
				} else {
					assert.True(t, strings.HasPrefix(stdout.String(), "Stopped.\n"), stdout.String())
				}
			})
		}
	})

	t.Run("quiet flag is rejected on up, down, and lifecycle status", func(t *testing.T) {
		for _, args := range [][]string{
			{"up", "-q"},
			{"down", "-q"},
			{"daemon", "hub", "status", "-q"},
		} {
			o := runTestCLI(t, args...)
			assert.Equal(t, cli.ExitUsage, o.code, "args=%v", args)
			assert.Contains(t, o.stderr, "--quiet")
		}
	})
}

func TestLifecycleVerbsReturnTypedJSONAndKeepStdoutClean(t *testing.T) {
	t.Parallel()
	t.Run("enable start restart stop disable JSON envelopes", func(t *testing.T) {
		root := mustCanonicalDir(t, t.TempDir())
		manager := &nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4327"}
		runners := testCLIRunners(t)
		runners.modes.controller = nativeRecorderController(manager)

		runJSON := func(args ...string) (lifecycleActionResult, string) {
			t.Helper()
			var stdout, stderr bytes.Buffer
			code := runCLI(t.Context(), args, strings.NewReader(""), &stdout, &stderr, runners)
			require.Equal(t, cli.ExitOK, code, "args=%v stderr=%s stdout=%s", args, stderr.String(), stdout.String())
			var env struct {
				Data lifecycleActionResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), "stdout must be pure JSON: %s", stdout.String())
			return env.Data, stderr.String()
		}

		// enable
		en, enErr := runJSON("daemon", "hub", "enable", "--data-dir", root, "--startup", "login", "--yes", "--json")
		assert.Equal(t, "hub", en.Mode)
		assert.Equal(t, "enable", en.Verb)
		assert.Equal(t, "configured", en.Status)
		assert.Equal(t, lifecycle.StartupLogin, en.Startup)
		assert.Empty(t, enErr)

		// start
		st, stErr := runJSON("daemon", "hub", "start", "--data-dir", root, "--yes", "--json")
		assert.Equal(t, "hub", st.Mode)
		assert.Equal(t, "start", st.Verb)
		assert.Equal(t, "started", st.Status)
		assert.Equal(t, lifecycle.StartupLogin, st.Startup)
		assert.Equal(t, "http://127.0.0.1:4327", st.URL)
		assert.Nil(t, st.Stopped)
		assert.Empty(t, stErr)

		// stop: a stopped instance reports not_running.
		stopRoot := mustCanonicalDir(t, t.TempDir())
		seedStoppedInstance(t, lifecycle.RoleHub, stopRoot)
		stopRes, _ := runJSON("daemon", "hub", "stop", "--data-dir", stopRoot, "--json")
		assert.Equal(t, "hub", stopRes.Mode)
		assert.Equal(t, "stop", stopRes.Verb)
		assert.Equal(t, "not_running", stopRes.Status)
		require.NotNil(t, stopRes.Stopped)
		assert.False(t, *stopRes.Stopped)

		// restart on a fresh configured directory (not running -> starts cleanly, no mid-restart prose on stdout)
		restartRoot := mustCanonicalDir(t, t.TempDir())
		restartMgr := &nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4328"}
		restartRunners := testCLIRunners(t)
		restartRunners.modes.controller = nativeRecorderController(restartMgr)
		var restartOut, restartErr bytes.Buffer
		code := runCLI(
			t.Context(),
			[]string{"daemon", "hub", "restart", "--data-dir", restartRoot, "--startup", "boot", "--yes", "--json"},
			strings.NewReader(""),
			&restartOut,
			&restartErr,
			restartRunners,
		)
		require.Equal(t, cli.ExitOK, code, restartErr.String())
		var restartEnv struct {
			Data lifecycleActionResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(restartOut.Bytes(), &restartEnv), restartOut.String())
		assert.Equal(t, "hub", restartEnv.Data.Mode)
		assert.Equal(t, "restart", restartEnv.Data.Verb)
		assert.Equal(t, "restarted", restartEnv.Data.Status)
		if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
			assert.Contains(t, restartErr.String(), "Starting the boot service requires sudo authorization.")
		}
		assert.NotContains(t, restartOut.String(), "Password")
		assert.NotContains(t, restartOut.String(), "Stopped.")
		assert.Equal(t, lifecycle.StartupBoot, restartEnv.Data.Startup)
		assert.Equal(t, "http://127.0.0.1:4328", restartEnv.Data.URL)
		require.NotNil(t, restartEnv.Data.Stopped)
		assert.False(t, *restartEnv.Data.Stopped)

		// disable (no startup configuration)
		disNone, _ := runJSON("daemon", "hub", "disable", "--data-dir", stopRoot, "--json")
		assert.Equal(t, "hub", disNone.Mode)
		assert.Equal(t, "disable", disNone.Verb)
		assert.Equal(t, "not_configured", disNone.Status)

		// disable (configured service removed)
		disRoot := mustCanonicalDir(t, t.TempDir())
		_, _ = runJSON("daemon", "hub", "enable", "--data-dir", disRoot, "--startup", "boot", "--yes", "--json")
		disRemoved, _ := runJSON("daemon", "hub", "disable", "--data-dir", disRoot, "--json")
		assert.Equal(t, "hub", disRemoved.Mode)
		assert.Equal(t, "disable", disRemoved.Verb)
		assert.Equal(t, "disabled", disRemoved.Status)
		assert.Equal(t, lifecycle.StartupBoot, disRemoved.Startup)
	})

	t.Run("restart text mode routes mid-restart stop progress to stderr", func(t *testing.T) {
		root := mustCanonicalDir(t, t.TempDir())
		manager := &nativeStartRecorder{t: t, accessURL: "http://127.0.0.1:4329"}
		runners := testCLIRunners(t)
		runners.modes.controller = nativeRecorderController(manager)
		var stdout, stderr bytes.Buffer
		code := runCLI(
			t.Context(),
			[]string{"daemon", "hub", "restart", "--data-dir", root, "--startup", "login", "--yes"},
			strings.NewReader(""),
			&stdout,
			&stderr,
			runners,
		)
		require.Equal(t, cli.ExitOK, code, stderr.String())
		assert.Contains(t, stderr.String(), "Not running.")
		assert.NotContains(t, stdout.String(), "Not running.")
		assert.Contains(t, stdout.String(), "Hub restarted.\nOpen http://127.0.0.1:4329 in your browser.\n")
	})
}

func TestStatusReportWritesToProvidedStdoutWriter(t *testing.T) {
	root := mustCanonicalDir(t, t.TempDir())
	manager := &nativeStartRecorder{t: t}
	runners := testCLIRunners(t)
	runners.modes.controller = nativeRecorderController(manager)
	var stdout, stderr bytes.Buffer
	rawStdout := testutil.CaptureStdout(t, func() {
		code := runCLI(t.Context(), []string{"daemon", "hub", "status", "--data-dir", root}, strings.NewReader(""), &stdout, &stderr, runners)
		assert.Equal(t, cli.ExitStopped, code, stderr.String())
	})
	assert.Empty(t, rawStdout, "status report must not write directly to os.Stdout")
	assert.Contains(t, stdout.String(), "Hub: Stopped")
	assert.Contains(t, stdout.String(), "Commands for this instance:")
}

func TestNativeModePreflightUsesTheCandidateEnvironment(t *testing.T) {
	for _, role := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			prefix := encryptionTestEnvironmentPrefix(role)
			inheritedMode := prefix + "encryption_mode"
			t.Setenv(inheritedMode, "classic")
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: post-quantum\n"), 0o600))
			validate := func() error {
				launch, err := servicelaunch.LaunchSpecFromService(spec)
				if err != nil {
					return err
				}
				return validateNativeConfiguration(launch)
			}

			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			err := runForeground(role.String(), runInvocation{Context: ctx, OnReady: cancel},
				"--config", spec.ConfigFile, "--data-dir", spec.DataDirectory)
			require.ErrorContains(t, err, "encryption mode")
			require.NoFileExists(t, lifecycle.PathsOf(spec.DataDirectory).RuntimeRecord)
			require.NoError(t, validate(), "the managed config ignores inherited mode aliases")

			if role == lifecycle.RoleWorker {
				path := saveManagedTestSpec(t, spec)
				ready, err := runManagedLifecycleForTest(t, role, path)
				require.NoError(t, err)
				assert.True(t, ready)
			}
			envFile := filepath.Join(t.TempDir(), "runtime.yaml")
			fileMode := prefix + "encryption_MODE"
			savedMode := prefix + "ENCRYPTION_MODE"
			require.NoError(t, os.WriteFile(envFile, fmt.Appendf(nil, "%s: classic\n", fileMode), 0o600))
			spec.EnvironmentFile = &envFile
			require.ErrorContains(t, validate(), "encryption mode")

			spec.RuntimeEnvironment = map[string]string{savedMode: "post_quantum"}
			require.NoError(t, validate(), "the saved override wins across aliases")
			spec.RuntimeEnvironment[savedMode] = "classic"
			require.ErrorContains(t, validate(), "encryption mode")
			spec.RuntimeArguments = []string{"--encryption-mode", "pq"}
			require.NoError(t, validate(), "explicit flags win over the resolved managed environment")

			require.NoError(t, os.WriteFile(envFile, fmt.Appendf(nil, "%s: classic\n%s: post-quantum\n", fileMode, savedMode), 0o600))
			if runtime.GOOS == "windows" {
				require.ErrorContains(t, validate(), "duplicate key")
			} else {
				require.ErrorContains(t, validate(), "environment file: conflicting")
			}
			require.NoError(t, os.WriteFile(envFile, fmt.Appendf(nil, "%s: classic\n", fileMode), 0o600))
			spec.RuntimeEnvironment[fileMode] = "post-quantum"
			if runtime.GOOS == "windows" {
				require.ErrorContains(t, validate(), "duplicate variable names")
			} else {
				require.ErrorContains(t, validate(), "saved environment: conflicting")
			}
			assert.Equal(t, "classic", os.Getenv(inheritedMode))
		})
	}
}

func TestNativePreflightRejectsInvalidLogLevel(t *testing.T) {
	t.Parallel()
	for _, role := range []lifecycle.Role{lifecycle.RoleHub, lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			t.Parallel()
			spec := managedModeTestSpec(t, role)
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("log_level: verbose\n"), 0o600))
			require.ErrorContains(t, validateNativeConfiguration(servicelaunch.LaunchSpec(spec)), "invalid log level")
		})
	}
}

func TestNativeConfigurationPreflightValidatesEverySelectedSetting(t *testing.T) {
	t.Parallel()
	for _, role := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: post_quantum\nlog_level: [warn]\n"), 0o600))
			launch, err := servicelaunch.LaunchSpecFromService(spec)
			require.NoError(t, err)
			require.Error(t, validateNativeConfiguration(launch))
		})
	}
}

func TestNativeEnableRevalidatesAfterInteractiveConsent(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: post_quantum\nlog_level: info\n"), 0o600))
	manager := &nativeStartRecorder{t: t}
	runners := testCLIRunners(t)
	runners.modes.controller = nativeRecorderController(manager)
	runners.modes.isInteractive = func() bool { return true }
	input := &callbackReader{
		read: strings.NewReader("y\n"),
		before: func() {
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: post_quantum\nlog_level: [warn]\n"), 0o600))
		},
	}
	var stdout, stderr bytes.Buffer
	code := runCLI(t.Context(), []string{
		"daemon", "worker", "enable",
		"--config", spec.ConfigFile,
		"--data-dir", spec.DataDirectory,
		"--startup", "boot",
	}, input, &stdout, &stderr, runners)

	assert.NotEqual(t, cli.ExitOK, code)
	assert.Contains(t, stderr.String(), "log_level")
	assert.Empty(t, manager.installs)
	assert.Empty(t, manager.starts)
}

func TestManagedChildExcludesInheritedEncryptionModeDescendants(t *testing.T) {
	for _, role := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			prefix := encryptionTestEnvironmentPrefix(role)
			t.Setenv(prefix+"ENCRYPTION_MODE.unexpected", "child")
			spec.RuntimeEnvironment = map[string]string{prefix + "ENCRYPTION_MODE": "pq"}
			if role == lifecycle.RoleSolo || role == lifecycle.RoleDev {
				spec.RuntimeEnvironment[hubconfig.EnvironmentPrefix+"LISTEN"] = "127.0.0.1:0," + locallistentest.UniqueListenURL(t, "managed-descendant")
			}
			launch, err := servicelaunch.LaunchSpecFromService(spec)
			require.NoError(t, err)
			require.NoError(t, validateNativeConfiguration(launch))

			path := saveManagedTestSpec(t, spec)
			ready, err := runManagedLifecycleForTest(t, role, path)
			require.NoError(t, err)
			assert.True(t, ready)
		})
	}
}

func TestFirstNativeEnableValidatesSelectedEncryptionMode(t *testing.T) {
	for _, role := range []lifecycle.Role{lifecycle.RoleWorker, lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			prefix := encryptionTestEnvironmentPrefix(role)
			t.Setenv(prefix+"encryption_mode", "classic")
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: post-quantum\n"), 0o600))
			envFile := filepath.Join(t.TempDir(), "runtime.yaml")
			require.NoError(t, os.WriteFile(envFile, fmt.Appendf(nil, "%sencryption_MODE: classic\n", prefix), 0o600))
			path := lifecycle.PathsOf(spec.DataDirectory).ServiceSpec
			manager := &nativeStartRecorder{t: t}
			controller := nativeRecorderController(manager)
			args := []string{"--config", spec.ConfigFile, "--data-dir", spec.DataDirectory, "--environment-file", envFile, "--startup=boot", "--yes"}

			require.NoFileExists(t, path)
			require.ErrorContains(t, runLifecycleWithController(role.String(), "enable", controller, args...), "encryption mode")
			assert.Empty(t, manager.installs)
			require.NoFileExists(t, path)

			args = append(args, "--encryption-mode", "pq")
			require.NoError(t, runLifecycleWithController(role.String(), "enable", controller, args...))
			require.Len(t, manager.installs, 1)
			assert.Empty(t, manager.starts)
			saved, err := lifecycle.ReadServiceSpec(path)
			require.NoError(t, err)
			assert.Equal(t, []string{"--encryption-mode", "pq"}, saved.RuntimeArguments)
		})
	}
}

func TestNativeSoloAndDevUseSavedEnvironmentAfterInstanceSelection(t *testing.T) {
	for _, role := range []lifecycle.Role{lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(role.String(), func(t *testing.T) {
			spec := managedModeTestSpec(t, role)
			const inheritedListen = hubconfig.EnvironmentPrefix + "LISTEN"
			const inheritedMode = hubconfig.EnvironmentPrefix + "encryption_mode"
			t.Setenv(inheritedListen, "unix:")
			t.Setenv(inheritedMode, "classic")
			require.NoError(t, os.WriteFile(spec.ConfigFile, []byte("encryption_mode: [classic]\n"), 0o600))
			spec.RuntimeEnvironment = map[string]string{
				inheritedListen: "127.0.0.1:0," + locallistentest.UniqueListenURL(t, "managed-mode"),
				hubconfig.EnvironmentPrefix + "ENCRYPTION_MODE": "post-quantum",
			}
			path := saveManagedTestSpec(t, spec)
			manager := &nativeStartRecorder{t: t, installed: true}
			require.NoError(t, runLifecycleWithController(role.String(), "enable", nativeRecorderController(manager),
				"--config", spec.ConfigFile, "--data-dir", spec.DataDirectory, "--yes"))
			assert.Empty(t, manager.starts)
			assert.Equal(t, "unix:", os.Getenv(inheritedListen))
			assert.Equal(t, "classic", os.Getenv(inheritedMode))

			ready, err := runManagedLifecycleForTest(t, role, path)
			require.NoError(t, err)
			assert.True(t, ready)
			assert.Equal(t, "unix:", os.Getenv(inheritedListen))
			assert.Equal(t, "classic", os.Getenv(inheritedMode))
		})
	}
}

func encryptionTestEnvironmentPrefix(role lifecycle.Role) string {
	if role == lifecycle.RoleWorker {
		return workerconfig.EnvironmentPrefix
	}
	return hubconfig.EnvironmentPrefix
}

func managedModeTestSpec(t *testing.T, role lifecycle.Role) lifecycle.ServiceSpec {
	t.Helper()
	spec := managedTestSpec(t)
	if role == lifecycle.RoleWorker {
		registered := writeRegisteredStateAgainst(t, "http://127.0.0.1:1")
		spec.DataDirectory = mustCanonicalDir(t, registered.DataDir)
	}
	spec.Mode = role
	spec.InstanceID = lifecycle.NewInstanceID(spec.AccountID, role, spec.DataDirectory).String()
	spec.RuntimeArguments = nil
	return spec
}

func runManagedLifecycleForTest(t *testing.T, role lifecycle.Role, path string) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	ready := make(chan struct{})
	err := runForeground(role.String(), runInvocation{Context: ctx, OnReady: func() {
		close(ready)
		cancel()
	}}, "--service-spec", path)
	select {
	case <-ready:
		return true, err
	default:
		return false, err
	}
}

type preparationRecorder struct {
	*nativeStartRecorder
	prepare  func(servicelaunch.StartPreparation) error
	startErr error
	start    func(context.Context, servicelaunch.LaunchSpec) error
}

func (m *preparationRecorder) PrepareStart(_ context.Context, p servicelaunch.StartPreparation) (servicelaunch.PreparedStart, error) {
	m.record("prepare")
	if err := m.prepare(p); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *preparationRecorder) Close() error { m.record("close"); return nil }
func (m *preparationRecorder) Start(ctx context.Context, spec servicelaunch.LaunchSpec) error {
	if m.start != nil {
		m.record("start")
		return m.start(ctx, spec)
	}
	if m.startErr != nil {
		m.record("start")
		return m.startErr
	}
	return m.nativeStartRecorder.Start(ctx, spec)
}

func TestPreparedRestartFailures(t *testing.T) {
	cli.ClearNonInteractiveEnv(t)
	for _, scenario := range []string{"drift", "missing", "changed executable", "environment", "remove boot", "remove login", "refuse install", "apply failed", "start failed", "success", "native startup", "changed attempt", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			spec := managedTestSpec(t)
			installedExecutable := spec.Executable
			args := []string{"daemon", "hub", "restart", "--data-dir", spec.DataDirectory}
			if scenario == "apply failed" || scenario == "start failed" {
				args = append(args, "--json")
			}
			m := &preparationRecorder{nativeStartRecorder: &nativeStartRecorder{t: t, installed: true}}
			switch scenario {
			case "drift":
				m.inspection = &servicelaunch.NativeStatus{Installed: true}
			case "missing":
				m.installed = false
			case "changed executable":
				// A saved program that exists stays, so only the definition differs.
				spec.Executable = filepath.Join(t.TempDir(), "other")
				testutil.WriteExecutable(t, spec.Executable, "#!/bin/sh\n")
				m.inspect = func(_ context.Context, launch servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
					return servicelaunch.NativeStatus{Installed: true, DefinitionMatches: launch.Executable == installedExecutable}, nil
				}
			case "environment":
				file := filepath.Join(t.TempDir(), "service.yaml")
				require.NoError(t, os.WriteFile(file, []byte("KEY: value\n"), 0o600))
				args = append(args, "--environment-file", file)
			case "remove login":
				spec.Startup = lifecycle.StartupLogin
				args = append(args, "--startup=boot")
			case "native startup":
				m.inspection = &servicelaunch.NativeStatus{Installed: true, Running: true, DefinitionMatches: true}
			case "changed attempt", "canceled":
				args = append(args, "--yes")
			default:
				args = append(args, "--startup=login")
			}
			saveManagedTestSpec(t, spec)
			var live *lifecycle.Runtime
			if scenario != "native startup" {
				live = m.serve(spec, lifecycle.ExecutionService)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m.prepare = func(plan servicelaunch.StartPreparation) error {
				require.True(t, plan.Running)
				require.NotNil(t, plan.Previous)
				require.Equal(t, spec.Startup, plan.Previous.Startup)
				require.False(t, live.StopRequested())
				switch scenario {
				case "success":
					return nil
				case "changed executable":
					assert.True(t, plan.Configure)
					assert.Equal(t, spec.Executable, plan.Desired.Executable)
					assert.NotEqual(t, installedExecutable, plan.Desired.Executable)
					return assert.AnError
				case "apply failed":
					m.installErr = assert.AnError
					return nil
				case "start failed":
					m.startErr = assert.AnError
					return nil
				case "changed attempt":
					require.NoError(t, live.Finish(nil))
					live = m.serve(spec, lifecycle.ExecutionService)
					return nil
				case "canceled":
					cancel()
					return nil
				default:
					require.True(t, plan.Configure)
					return assert.AnError
				}
			}
			runners := testCLIRunners(t)
			runners.modes.isInteractive = func() bool { return true }
			runners.modes.controller = func(mode, root string) (*servicelaunch.Controller, error) {
				c, err := nativeRecorderController(m.nativeStartRecorder)(mode, root)
				if err == nil {
					c.Manager = m
				}
				return c, err
			}
			var stdout, stderr bytes.Buffer
			reader := &callbackReader{read: strings.NewReader("y\n"), before: func() {
				assert.Contains(t, stderr.String(), "LeapMux will configure")
				m.record("preview")
				m.record("consent")
			}}
			code := runCLI(ctx, args, reader, &stdout, &stderr, runners)
			if scenario == "success" {
				require.Zero(t, code, stderr.String())
			} else {
				require.NotZero(t, code, stderr.String())
			}
			switch scenario {
			case "native startup":
				assert.Empty(t, m.trace())
			case "changed attempt", "canceled":
				assert.False(t, live.StopRequested())
				assert.NotContains(t, m.trace(), "start")
				assert.Contains(t, m.trace(), "close")
			case "success", "apply failed", "start failed":
				wanted := []string{"preview", "consent", "prepare", "stop", "join", "remove", "save", "install"}
				if scenario != "apply failed" {
					wanted = append(wanted, "start")
				}
				if scenario == "success" {
					wanted = append(wanted, "ready")
				} else {
					stage := "the instance stopped but startup preparation did not finish"
					if scenario == "start failed" {
						stage = "the instance stopped and native startup failed"
					}
					assertRestartFailureJSON(t, &stdout, &stderr, spec, cli.CodeInternal, stage, assert.AnError.Error())
				}
				assert.Equal(t, append(wanted, "close"), m.trace(), stderr.String())
			default:
				assert.False(t, live.StopRequested())
				assert.Equal(t, []string{"preview", "consent", "prepare"}, m.trace(), stderr.String())
			}
		})
	}
}

func assertRestartFailureJSON(t *testing.T, stdout, stderr *bytes.Buffer, spec lifecycle.ServiceSpec, code cli.Code, stage, cause string) {
	t.Helper()
	var envelope struct {
		Error struct {
			Code    cli.Code `json:"code"`
			Message string   `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &envelope), stdout.String())
	assert.Equal(t, code, envelope.Error.Code)
	assert.Contains(t, envelope.Error.Message, stage)
	assert.Contains(t, envelope.Error.Message, cause)
	assert.Contains(t, stderr.String(), stage)
	var commands strings.Builder
	printNextCommandsTo(&commands, serviceSelection(spec), "status", "start")
	tips := commands.String()
	require.Contains(t, tips, "--config")
	require.Contains(t, tips, spec.ConfigFile)
	require.Contains(t, tips, "--data-dir")
	require.Contains(t, tips, spec.DataDirectory)
	assert.Contains(t, envelope.Error.Message, tips)
}

func TestPreparedRestartWaitFailures(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"shutdown exhausts wait", "shutdown cancellation", "stale readiness", "readiness cancellation"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			spec := managedTestSpec(t)
			saveManagedTestSpec(t, spec)
			m := &preparationRecorder{nativeStartRecorder: &nativeStartRecorder{t: t, installed: true}}
			live := m.serve(spec, lifecycle.ExecutionService)
			m.prepare = func(_ servicelaunch.StartPreparation) error {
				require.False(t, live.StopRequested())
				return nil
			}
			var started bool
			m.inspect = func(ctx context.Context, _ servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
				state := servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true}
				if !live.StopRequested() {
					return state, nil
				}
				switch {
				case !started && scenario == "shutdown exhausts wait":
					<-ctx.Done()
				case !started && scenario == "shutdown cancellation", started && scenario == "readiness cancellation":
					cancel()
					return state, ctx.Err()
				}
				return state, nil
			}
			m.start = func(_ context.Context, _ servicelaunch.LaunchSpec) error {
				started = true
				return nil
			}
			runners := testCLIRunners(t)
			runners.modes.controller = nativeRecorderController(m)
			var stdout, stderr bytes.Buffer
			code := runCLI(ctx, []string{"daemon", "hub", "restart", "--data-dir", spec.DataDirectory, "--yes", "--timeout", "1s", "--json"}, nil, &stdout, &stderr, runners)
			var stage, cause string
			want := []string{"prepare", "stop", "join"}
			errorCode := cli.CodeUnavailable
			switch scenario {
			case "shutdown exhausts wait":
				stage, cause = "the instance stopped but startup preparation did not finish", context.DeadlineExceeded.Error()
			case "shutdown cancellation":
				stage, cause = "shutdown could not be confirmed", context.Canceled.Error()
				errorCode = cli.CodeInternal
			case "stale readiness":
				stage, cause = "startup readiness timed out", context.DeadlineExceeded.Error()
				want = append(want, "start")
			case "readiness cancellation":
				stage, cause = "the instance stopped and native startup failed", context.Canceled.Error()
				errorCode = cli.CodeInternal
				want = append(want, "start")
			}
			require.Equal(t, cli.ExitCode(errorCode), code, stderr.String())
			assertRestartFailureJSON(t, &stdout, &stderr, spec, errorCode, stage, cause)
			assert.Equal(t, append(want, "close"), m.trace())
		})
	}
}

func TestUnchangedBootRestartAuthorizationNotice(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("only Unix boot services use sudo")
	}
	spec := managedTestSpec(t)
	saveManagedTestSpec(t, spec)
	m := &nativeStartRecorder{t: t, installed: true}
	live := m.serve(spec, lifecycle.ExecutionService)
	runners := testCLIRunners(t)
	runners.modes.controller = nativeRecorderController(m)
	var stdout, stderr bytes.Buffer
	const fixturePassword = "do-not-emit-fixture-password"
	m.authorize = func(context.Context, servicelaunch.LaunchSpec) error {
		require.False(t, live.StopRequested())
		require.Contains(t, stderr.String(), "Starting the boot service requires sudo authorization.\n")
		require.Empty(t, stdout.String())
		m.record("prompt")
		_, err := fmt.Fprintln(&stderr, "Password:")
		return err
	}
	code := runCLI(t.Context(), []string{"daemon", "hub", "restart", "--data-dir", spec.DataDirectory, "--yes", "--json"}, strings.NewReader(fixturePassword+"\n"), &stdout, &stderr, runners)
	require.Zero(t, code, stderr.String())
	result := statusFromJSON[lifecycleActionResult](t, stdout.String())
	require.NotNil(t, result.Stopped)
	assert.True(t, *result.Stopped)
	assert.Equal(t, lifecycle.StartupBoot, result.Startup)
	assert.Equal(t, "restarted", result.Status)
	assert.NotContains(t, stdout.String()+stderr.String(), fixturePassword)
	assert.Equal(t, []string{"authorize", "prompt", "stop", "join", "start", "ready"}, m.trace())
}

type supervisorGapContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *supervisorGapContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestWorkerSupervisorGap(t *testing.T) {
	t.Parallel()
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	configuration, _, err := loadLifecycleCommand("worker", "status", []string{"--data-dir", spec.DataDirectory})
	require.NoError(t, err)
	manager := nativeRecorderController(&nativeStartRecorder{t: t})
	old, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	old.SetReadiness(lifecycle.ReadinessReady)
	require.NoError(t, old.Finish(nil))
	release, err := lifecycle.AcquireWorkerSupervisor(spec.DataDirectory)
	require.NoError(t, err)
	released := false
	defer func() {
		if !released {
			require.NoError(t, release())
		}
	}()
	status, err := observeLifecycleModeWithController(t.Context(), configuration, manager)
	require.NoError(t, err)
	assert.Equal(t, lifecycle.ProcessStarting, status.Process.State)
	assert.Nil(t, status.Process.PID)
	assert.Nil(t, status.Attempt.ID)
	assert.NotContains(t, fmt.Sprint(status.Diagnostics), "Previous Worker attempt failed")
	assert.Equal(t, new(lifecycle.ReadinessStarting), status.Readiness)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = stopLifecycleEvidence(ctx, configuration, manager, nil)
	require.ErrorIs(t, err, context.Canceled)

	gap := &supervisorGapContext{Context: testutil.WallClockContext(t), waiting: make(chan struct{})}
	type stopResult struct {
		active bool
		err    error
	}
	stopped := make(chan stopResult, 1)
	go func() {
		active, err := stopLifecycleEvidence(gap, configuration, manager, nil)
		stopped <- stopResult{active, err}
	}()
	select {
	case result := <-stopped:
		t.Fatalf("stop returned in the replacement gap: %+v", result)
	case <-gap.waiting:
	case <-gap.Context.Done():
		t.Fatal("stop did not enter the replacement gap")
	}
	child, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, child.Finish(nil)) })
	select {
	case <-child.StopSignal():
	case <-gap.Context.Done():
		t.Fatal("stop did not reach the new Worker")
	}
	require.NoError(t, child.Finish(nil))
	select {
	case result := <-stopped:
		t.Fatalf("stop returned before the supervisor released its lock: %+v", result)
	default:
	}
	require.NoError(t, release())
	released = true
	select {
	case result := <-stopped:
		require.NoError(t, result.err)
		require.True(t, result.active)
	case <-gap.Context.Done():
		t.Fatal("stop did not return after supervisor release")
	}
}

func TestWorkerSupervisorReportsPreviousFailure(t *testing.T) {
	t.Parallel()
	spec := managedModeTestSpec(t, lifecycle.RoleWorker)
	release, err := lifecycle.AcquireWorkerSupervisor(spec.DataDirectory)
	require.NoError(t, err)
	defer func() { require.NoError(t, release()) }()
	old, err := lifecycle.StartRuntime(lifecycle.RuntimeConfig{Mode: spec.Mode, DataDir: spec.DataDirectory, Execution: lifecycle.ExecutionForeground})
	require.NoError(t, err)
	logPath := *old.Status().Attempt.LogPath
	require.NoError(t, old.Finish(errors.New("failed to open the Worker database")))
	require.NoError(t, atomicfile.MkdirAllPrivate(filepath.Dir(logPath)))
	require.NoError(t, os.WriteFile(logPath, []byte("database busy\n"), 0600))
	runners := testCLIRunners(t)
	runners.modes.controller = nativeRecorderController(&nativeStartRecorder{t: t})
	var out, diagnostics bytes.Buffer
	code := runCLI(t.Context(), []string{"daemon", "worker", "status", "--data-dir", spec.DataDirectory, "--json"}, nil, &out, &diagnostics, runners)
	require.Zero(t, code, diagnostics.String())
	status := statusFromJSON[lifecycle.Status](t, out.String())
	require.Equal(t, lifecycle.ProcessStarting, status.Process.State)
	require.Nil(t, status.Process.PID)
	require.Nil(t, status.Attempt.ID)
	require.Contains(t, fmt.Sprint(status.Diagnostics), "Previous Worker attempt failed")
	require.Contains(t, fmt.Sprint(status.Diagnostics), "failed to open the Worker database")
	require.Contains(t, fmt.Sprint(status.Diagnostics), "database busy")
	require.Contains(t, out.String(), "Previous Worker attempt log")
}
