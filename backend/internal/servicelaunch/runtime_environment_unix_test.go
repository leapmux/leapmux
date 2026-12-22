//go:build darwin || linux

package servicelaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/lifecycle"
)

func TestUnixRuntimeValidationPrecedesNativeActions(t *testing.T) {
	for kind, path := range invalidEnvironmentFiles(t) {
		for _, operation := range []string{"install", "start", "authorize"} {
			t.Run(kind+"/"+operation, func(t *testing.T) {
				spec := LaunchSpec(testSpec())
				spec.Startup = lifecycle.StartupBoot
				spec.EnvironmentFile = &path
				manager, calls := runtimeValidationManager(t, spec)
				var err error
				switch operation {
				case "install":
					err = manager.Install(t.Context(), spec)
				case "start":
					err = manager.Start(t.Context(), spec)
				case "authorize":
					err = authorizeNativeStartWith(t.Context(), spec, func(context.Context) error { *calls = append(*calls, "authorize"); return nil })
				}
				require.ErrorContains(t, err, "environment file")
				assert.Empty(t, *calls, "invalid runtime data must precede native calls, writes, and authorization")
			})
		}
	}
}

func TestUnixInstallValidatesNativeFieldsBeforeMutation(t *testing.T) {
	for kind, mutate := range map[string]func(*LaunchSpec){
		"relative executable": func(spec *LaunchSpec) { spec.Executable = "leapmux" },
		"invalid identity":    func(spec *LaunchSpec) { spec.InstanceID = "../other" },
		"missing account":     func(spec *LaunchSpec) { spec.AccountID = "" },
		"registration argument": func(spec *LaunchSpec) {
			spec.RuntimeArguments = []string{"--registration-key", "private-fixture-value"}
		},
	} {
		t.Run(kind, func(t *testing.T) {
			spec := LaunchSpec(testSpec())
			spec.Startup = lifecycle.StartupBoot
			mutate(&spec)
			manager, calls := runtimeValidationManager(t, spec)
			err := manager.Install(t.Context(), spec)
			require.Error(t, err)
			assert.Empty(t, *calls)
			assert.NotContains(t, err.Error(), "private-fixture-value")
		})
	}
}

func TestUnixAuthorizationChecksRuntimeBeforeRequestingCredentials(t *testing.T) {
	spec := LaunchSpec(testSpec())
	spec.Startup = lifecycle.StartupBoot
	calls := 0
	failure := errors.New("authorization refused")
	err := authorizeNativeStartWith(t.Context(), spec, func(ctx context.Context) error {
		calls++
		assert.Equal(t, t.Context(), ctx)
		return failure
	})
	require.ErrorIs(t, err, failure)
	assert.Equal(t, 1, calls)
	spec.Startup = lifecycle.StartupLogin
	require.NoError(t, authorizeNativeStartWith(t.Context(), spec, func(context.Context) error { t.Fatal("login startup needs no system authorization"); return nil }))
	spec.Startup = lifecycle.StartupBoot
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, authorizeNativeStartWith(ctx, spec, func(context.Context) error {
		t.Fatal("canceled authorization must not request credentials")
		return nil
	}), context.Canceled)
}

func localUnixLaunchPaths(t *testing.T, spec LaunchSpec) LaunchSpec {
	t.Helper()
	spec.Executable = "/bin/sh"
	spec.WorkingDirectory = t.TempDir()
	return spec
}

func TestPreparedUnixAuthorization(t *testing.T) {
	t.Parallel()
	spec := localUnixLaunchPaths(t, LaunchSpec(testSpec()))
	spec.Startup = lifecycle.StartupBoot
	commands := [][]string{{"/bin/tool", "first"}, {"/bin/tool", "second"}}
	probe := []string{"-n", "--", "/usr/bin/true"}
	// The password of the account is the second call, and an account that
	// needs none skips it. fail counts the calls after the probe.
	for _, scenario := range []struct {
		password bool
		fail     int
	}{
		{true, 1},
		{true, 2},
		{true, 3},
		{true, 4},
		{true, 5},
		{true, 6},
		{true, 7},
		{true, 0},
		{false, 1},
		{false, 6},
		{false, 0},
	} {
		t.Run(fmt.Sprintf("password-%t-failure-%d", scenario.password, scenario.fail), func(t *testing.T) {
			t.Parallel()
			fail := scenario.fail
			var calls [][]string
			probed := false
			sudo := func(_ context.Context, args []string) ([]byte, error) {
				if !probed {
					probed = true
					assert.Equal(t, probe, args, "look for a password-free sudo first")
					if scenario.password {
						return []byte("sudo: a password is required"), errors.New("exit status 1")
					}
					return nil, nil
				}
				calls = append(calls, args)
				if len(calls) == fail {
					return nil, assert.AnError
				}
				return nil, nil
			}
			u, err := prepareUnixStart(t.Context(), StartPreparation{Desired: spec}, &recordingManager{}, commands, sudo)
			if err == nil {
				err = u.Recheck(t.Context())
			}
			for _, cmd := range commands {
				if err != nil {
					break
				}
				_, err = u.execute(t.Context(), cmd)
			}
			var expected [][]string
			if scenario.password {
				expected = append(expected, []string{"-v"})
			}
			for range 2 {
				for _, cmd := range commands {
					expected = append(expected, append([]string{"-n", "-l", "--"}, cmd...))
				}
			}
			for _, cmd := range commands {
				expected = append(expected, append([]string{"-n", "--"}, cmd...))
			}
			if fail > 0 {
				require.ErrorIs(t, err, assert.AnError)
				assert.NotContains(t, err.Error(), "a password is required", "the failed probe is no message for the person")
				expected = expected[:fail]
			} else {
				require.NoError(t, err)
				_, err = u.execute(t.Context(), commands[0])
				require.ErrorIs(t, err, errUnprepared)
			}
			assert.Equal(t, expected, calls)
		})
	}
}

func TestPreparedUnixStartValidatesLaunchPaths(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"missing executable", "non-executable file", "missing working directory", "working directory is a file", "executable removed during authorization", "working directory removed during authorization"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			spec := localUnixLaunchPaths(t, LaunchSpec(testSpec()))
			spec.Startup = lifecycle.StartupBoot
			work := spec.WorkingDirectory
			switch scenario {
			case "missing executable":
				spec.Executable = filepath.Join(work, "missing")
			case "non-executable file":
				spec.Executable = filepath.Join(work, "file")
				require.NoError(t, os.WriteFile(spec.Executable, nil, 0o600))
			case "missing working directory":
				spec.WorkingDirectory = filepath.Join(work, "missing")
			case "working directory is a file":
				spec.WorkingDirectory = spec.Executable
			case "executable removed during authorization":
				spec.Executable = filepath.Join(work, "leapmux")
				require.NoError(t, os.Symlink("/bin/sh", spec.Executable))
			}
			var calls [][]string
			sudo := func(_ context.Context, args []string) ([]byte, error) {
				calls = append(calls, args)
				if len(calls) == 1 {
					return nil, errors.New("a password is required")
				}
				if len(calls) == 2 {
					switch scenario {
					case "executable removed during authorization":
						require.NoError(t, os.Remove(spec.Executable))
					case "working directory removed during authorization":
						require.NoError(t, os.Remove(work))
					}
				}
				return nil, nil
			}
			_, err := prepareUnixStart(t.Context(), StartPreparation{Desired: spec}, &recordingManager{}, [][]string{{"/bin/tool"}}, sudo)
			require.ErrorContains(t, err, "launch")
			switch scenario {
			case "executable removed during authorization", "working directory removed during authorization":
				assert.Equal(t, [][]string{{"-n", "--", "/usr/bin/true"}, {"-v"}, {"-n", "-l", "--", "/bin/tool"}}, calls)
			default:
				assert.Empty(t, calls)
			}
		})
	}
}

// sudo prints its own view of a refusal, and its exit status says nothing. The
// error must say what needs sudo, for which account, and what the person can do.
func TestRefusedSudoExplainsBootStartup(t *testing.T) {
	t.Parallel()
	spec := localUnixLaunchPaths(t, LaunchSpec(testSpec()))
	spec.Startup = lifecycle.StartupBoot
	refused := errors.New("exit status 1")
	for _, test := range []struct {
		name     string
		previous *LaunchSpec
		cause    error
		want     []string
		hints    []string
	}{
		{name: "new service", cause: refused, want: []string{"boot startup needs sudo", spec.AccountName}, hints: []string{"sudo -v", "--startup=login"}},
		{name: "saved boot service", previous: &spec, cause: refused, want: []string{"boot startup needs sudo", spec.AccountName}, hints: []string{"sudo -v"}},
		{name: "no sudo", cause: &os.PathError{Op: "fork/exec", Path: "/usr/bin/sudo", Err: os.ErrNotExist}, want: []string{"boot startup needs sudo", "this computer has none"}, hints: []string{"install sudo"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls [][]string
			sudo := func(_ context.Context, args []string) ([]byte, error) {
				calls = append(calls, args)
				return []byte("private output of sudo"), test.cause
			}
			_, err := prepareUnixStart(t.Context(), StartPreparation{Previous: test.previous, Desired: spec}, &recordingManager{}, [][]string{{"/bin/tool"}}, sudo)
			require.ErrorIs(t, err, test.cause)
			for _, want := range test.want {
				assert.ErrorContains(t, err, want)
			}
			assert.NotContains(t, err.Error(), "private output")
			hints := cliHints(err)
			require.Len(t, hints, len(test.hints))
			for index, want := range test.hints {
				assert.Contains(t, hints[index], want)
			}
			assert.Equal(t, [][]string{{"-n", "--", "/usr/bin/true"}, {"-v"}}, calls, "a refusal must reach no command")
		})
	}
}

// An interrupt at the password question ends the command. It is no refusal.
func TestInterruptedSudoIsNoRefusal(t *testing.T) {
	t.Parallel()
	spec := localUnixLaunchPaths(t, LaunchSpec(testSpec()))
	spec.Startup = lifecycle.StartupBoot
	for _, at := range []int{1, 2} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		sudo := func(context.Context, []string) ([]byte, error) {
			calls++
			if calls == at {
				cancel()
			}
			return nil, errors.New("signal: interrupt")
		}
		_, err := prepareUnixStart(ctx, StartPreparation{Desired: spec}, &recordingManager{}, [][]string{{"/bin/tool"}}, sudo)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, cliHints(err))
		assert.Equal(t, at, calls)
	}
}

// cliHints returns the hints that the command line prints for err.
func cliHints(err error) []string {
	var provider interface{ CLIHints() []string }
	if errors.As(err, &provider) {
		return provider.CLIHints()
	}
	return nil
}
