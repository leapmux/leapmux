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
	for _, fail := range []int{1, 2, 3, 4, 5, 6, 7, 0} {
		t.Run(fmt.Sprintf("failure-%d", fail), func(t *testing.T) {
			t.Parallel()
			var calls [][]string
			sudo := func(_ context.Context, args []string) ([]byte, error) {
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
			expected := [][]string{{"-v"}}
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
				assert.Equal(t, [][]string{{"-v"}, {"-n", "-l", "--", "/bin/tool"}}, calls)
			default:
				assert.Empty(t, calls)
			}
		})
	}
}
