package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/lifecycle"
)

// runWithRecorder runs a command line with manager as the native service
// manager of an interactive terminal.
func runWithRecorder(t *testing.T, manager *nativeStartRecorder, answers string, args ...string) cliOutcome {
	t.Helper()
	cli.ClearNonInteractiveEnv(t)
	runners := testCLIRunners(t)
	runners.modes.controller = nativeRecorderController(manager)
	runners.modes.isInteractive = func() bool { return true }
	var stdout, stderr bytes.Buffer
	code := runCLI(t.Context(), args, strings.NewReader(answers), &stdout, &stderr, runners)
	return cliOutcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// An upgrade can delete the program that the service runs, as Homebrew does
// with the directory of the old version. The service cannot start then, so
// start and restart save the program that the person ran.
func TestStartReplacesAMissingServiceProgram(t *testing.T) {
	current, err := currentExecutable()
	require.NoError(t, err)
	missingSpec := func(t *testing.T) lifecycle.ServiceSpec {
		t.Helper()
		spec := managedTestSpec(t)
		spec.Executable = filepath.Join(t.TempDir(), "leapmux", "1.0", "leapmux")
		spec.RuntimeArguments = append(spec.RuntimeArguments, "--log-level", "debug")
		saveManagedTestSpec(t, spec)
		return spec
	}
	savedSpec := func(t *testing.T, spec lifecycle.ServiceSpec) lifecycle.ServiceSpec {
		t.Helper()
		saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
		require.NoError(t, err)
		return saved
	}
	for _, verb := range []string{"start", "restart"} {
		for name, run := range map[string]struct {
			answers string
			args    []string
		}{
			"--yes":           {args: []string{"--yes"}},
			"--yes and JSON":  {args: []string{"--yes", "--json"}},
			"after a consent": {answers: "y\n"},
		} {
			t.Run(verb+" "+name, func(t *testing.T) {
				spec := missingSpec(t)
				manager := &nativeStartRecorder{t: t, installed: true}
				got := runWithRecorder(t, manager, run.answers, append([]string{"daemon", "hub", verb, "--data-dir", spec.DataDirectory}, run.args...)...)
				require.Equal(t, 0, got.code, got.stderr)
				notice := "The program of the service, " + spec.Executable + ", does not exist any more. The service will run " + current + ".\n"
				assert.Equal(t, 1, strings.Count(got.stderr, notice), got.stderr)
				if name != "--yes and JSON" {
					assert.Contains(t, got.stderr, "Executable: "+current, "the preview must show the new program")
				}
				want := spec
				want.Executable = current
				assert.True(t, want.Equal(savedSpec(t, spec)), "only the program changes")
				require.Len(t, manager.installs, 1)
				assert.Equal(t, current, manager.installs[0].Executable)
				require.Len(t, manager.starts, 1)
				assert.Equal(t, current, manager.starts[0].Executable)
			})
		}
	}
	t.Run("a declined change keeps the saved program", func(t *testing.T) {
		spec := missingSpec(t)
		manager := &nativeStartRecorder{t: t, installed: true}
		got := runWithRecorder(t, manager, "n\n", "daemon", "hub", "start", "--data-dir", spec.DataDirectory)
		require.Equal(t, 0, got.code, got.stderr)
		assert.True(t, spec.Equal(savedSpec(t, spec)))
		assert.Empty(t, manager.installs)
		assert.Empty(t, manager.starts)
	})
	t.Run("restart of a running service", func(t *testing.T) {
		spec := missingSpec(t)
		manager := &nativeStartRecorder{t: t, installed: true}
		manager.serve(spec, lifecycle.ExecutionService)
		require.NoError(t, runLifecycleWithController("hub", "restart", nativeRecorderController(manager), "--data-dir", spec.DataDirectory, "--yes"))
		assert.Equal(t, []string{"authorize", "stop", "join", "save", "install", "start", "ready"}, manager.trace())
		assert.Equal(t, current, savedSpec(t, spec).Executable)
	})
	t.Run("the commands after stop", func(t *testing.T) {
		spec := missingSpec(t)
		got := runWithRecorder(t, &nativeStartRecorder{t: t, installed: true}, "", "daemon", "hub", "stop", "--data-dir", spec.DataDirectory)
		require.Equal(t, 0, got.code, got.stderr)
		assert.NotContains(t, got.stdout, spec.Executable, "a printed command must not use a program that is gone")
		assert.Contains(t, got.stdout, current)
	})
}

// A test build that somebody runs once must never take over the service. The
// saved program stays, and one line says how to switch.
func TestStartKeepsAnotherServiceProgram(t *testing.T) {
	current, err := currentExecutable()
	require.NoError(t, err)
	for _, verb := range []string{"start", "restart"} {
		t.Run(verb, func(t *testing.T) {
			spec := managedTestSpec(t)
			spec.Executable = filepath.Join(t.TempDir(), "leapmux")
			testutil.WriteExecutable(t, spec.Executable, "#!/bin/sh\n")
			saveManagedTestSpec(t, spec)
			manager := &nativeStartRecorder{t: t, installed: true}
			got := runWithRecorder(t, manager, "", "daemon", "hub", verb, "--data-dir", spec.DataDirectory)
			require.Equal(t, 0, got.code, got.stderr)
			command := shellquote.ForOS(runtime.GOOS).Command(current, "daemon", "hub", "enable", "--config", spec.ConfigFile, "--data-dir", spec.DataDirectory)
			notice := "The service runs " + spec.Executable + ", not " + current + ". To switch, stop the service and run: " + command + "\n"
			assert.Equal(t, 1, strings.Count(got.stderr, notice), got.stderr)
			assert.Empty(t, manager.installs, "a start must not change the definition")
			require.Len(t, manager.starts, 1)
			assert.Equal(t, spec.Executable, manager.starts[0].Executable)
			saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
			require.NoError(t, err)
			assert.True(t, spec.Equal(saved))
		})
	}
	t.Run("the printed command switches", func(t *testing.T) {
		spec := managedTestSpec(t)
		spec.Executable = filepath.Join(t.TempDir(), "leapmux")
		testutil.WriteExecutable(t, spec.Executable, "#!/bin/sh\n")
		saveManagedTestSpec(t, spec)
		manager := &nativeStartRecorder{t: t, installed: true}
		require.NoError(t, runLifecycleWithController("hub", "enable", nativeRecorderController(manager), "--config", spec.ConfigFile, "--data-dir", spec.DataDirectory, "--yes"))
		saved, err := lifecycle.ReadServiceSpec(lifecycle.PathsOf(spec.DataDirectory).ServiceSpec)
		require.NoError(t, err)
		assert.Equal(t, current, saved.Executable)
	})
}

// A link to the running program is the same program: `lmx` and the link that
// Homebrew writes into its bin directory.
func TestStartIsSilentForALinkToTheSameProgram(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "leapmux")
	if err := os.Symlink(executable, link); err != nil {
		t.Skipf("this system creates no symlink: %v", err)
	}
	spec := managedTestSpec(t)
	spec.Executable = link
	saveManagedTestSpec(t, spec)
	manager := &nativeStartRecorder{t: t, installed: true}
	got := runWithRecorder(t, manager, "", "daemon", "hub", "start", "--data-dir", spec.DataDirectory)
	require.Equal(t, 0, got.code, got.stderr)
	assert.NotContains(t, got.stderr, "The service runs")
	assert.NotContains(t, got.stderr, "does not exist")
	assert.Empty(t, manager.installs, "the saved link stays")
	require.Len(t, manager.starts, 1)
	assert.Equal(t, link, manager.starts[0].Executable)
}

// The service records the path that survives an upgrade: the link that the
// person ran, not the directory of one version behind it.
func TestServiceProgramPathPrefersAStableLink(t *testing.T) {
	t.Parallel()
	root := mustCanonicalDir(t, t.TempDir())
	program := filepath.Join(root, "Caskroom", "leapmux", "1.0", "leapmux")
	require.NoError(t, os.MkdirAll(filepath.Dir(program), 0o755))
	testutil.WriteExecutable(t, program, "#!/bin/sh\n")
	other := filepath.Join(root, "other", "leapmux")
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o755))
	testutil.WriteExecutable(t, other, "#!/bin/sh\n")
	bin := filepath.Join(root, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	link := func(directory, name string) string {
		path := filepath.Join(directory, name)
		if err := os.Symlink(program, path); err != nil {
			t.Skipf("this system creates no symlink: %v", err)
		}
		return path
	}
	stable, short := link(bin, "leapmux"), link(bin, "lmx")
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.MkdirAll(alias, 0o755))
	alone := link(alias, "lmx")
	onPath := func(paths map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if path, ok := paths[name]; ok {
				return path, nil
			}
			if filepath.IsAbs(name) {
				return name, nil
			}
			return "", exec.ErrNotFound
		}
	}
	for _, test := range []struct {
		name, executable, invoked string
		paths                     map[string]string
		want                      string
	}{
		{name: "a link on PATH", executable: program, invoked: "leapmux", paths: map[string]string{"leapmux": stable}, want: stable},
		{name: "the short name", executable: program, invoked: "lmx", paths: map[string]string{"lmx": short}, want: stable},
		{name: "the short name on macOS, where the system reports the link", executable: short, invoked: "lmx", paths: map[string]string{"lmx": short}, want: stable},
		{name: "a short name without its long name", executable: program, invoked: "lmx", paths: map[string]string{"lmx": alone}, want: alone},
		{name: "a typed path of a link", executable: program, invoked: stable, want: stable},
		{name: "a typed path of the program", executable: program, invoked: program, want: program},
		{name: "another program on PATH", executable: program, invoked: "leapmux", paths: map[string]string{"leapmux": other}, want: program},
		{name: "a name that PATH does not have", executable: program, invoked: "leapmux", want: program},
		{name: "a wrapper that gives its own name", executable: program, invoked: "service-wrapper", want: program},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, serviceProgramPath(test.executable, test.invoked, onPath(test.paths)))
		})
	}
}

func TestReviewServiceProgram(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	first, second := filepath.Join(directory, "first"), filepath.Join(directory, "second")
	testutil.WriteExecutable(t, first, "#!/bin/sh\n")
	testutil.WriteExecutable(t, second, "#!/bin/sh\n")
	missing := filepath.Join(directory, "gone", "leapmux")
	assert.Equal(t, serviceProgram{path: first, state: serviceProgramCurrent}, reviewServiceProgram(first, first))
	assert.Equal(t, serviceProgram{path: first, state: serviceProgramDiffers}, reviewServiceProgram(first, second))
	assert.Equal(t, serviceProgram{path: second, state: serviceProgramMissing}, reviewServiceProgram(missing, second))
	assert.Equal(t, serviceProgram{path: first, state: serviceProgramCurrent}, reviewServiceProgram(first, missing),
		"an upgrade can delete the running program itself; the saved one still exists")
	if dangling := filepath.Join(directory, "dangling"); os.Symlink(missing, dangling) == nil {
		assert.Equal(t, serviceProgram{path: second, state: serviceProgramMissing}, reviewServiceProgram(dangling, second),
			"a link without its target is no program")
	}
}

func TestServiceProgramNoticeIsOneLine(t *testing.T) {
	t.Parallel()
	spec := managedTestSpec(t)
	assert.Empty(t, serviceProgramNotice(serviceProgram{path: spec.Executable}, spec, spec.Executable))
	for _, state := range []serviceProgramState{serviceProgramMissing, serviceProgramDiffers} {
		notice := serviceProgramNotice(serviceProgram{path: spec.Executable, state: state}, spec, spec.Executable)
		assert.Equal(t, 1, strings.Count(notice, "\n"))
		assert.True(t, strings.HasSuffix(notice, "\n"))
	}
}
