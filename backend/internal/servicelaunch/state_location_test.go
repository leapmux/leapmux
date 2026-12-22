package servicelaunch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"github.com/leapmux/leapmux/lifecycle"
)

// noVariables is the environment of a native manager that passes on no variable
// of a shell.
func noVariables(string) string { return "" }

// stateLocationSpec returns a specification with the given data directory. An
// environment file is optional.
func stateLocationSpec(t *testing.T, dataDirectory string, file map[string]string) lifecycle.ServiceSpec {
	t.Helper()
	spec := lifecycle.ServiceSpec{DataDirectory: dataDirectory, RuntimeEnvironment: map[string]string{"PATH": "/provider/bin"}}
	if file != nil {
		data, err := yaml.Marshal(file)
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "environment.yaml")
		require.NoError(t, os.WriteFile(path, data, 0o600))
		spec.EnvironmentFile = &path
	}
	return spec
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := lifecycle.CanonicalDir(t.TempDir())
	require.NoError(t, err)
	return dir
}

func TestShareStateLocationCarriesTheVariablesOfTheCommand(t *testing.T) {
	state, data := canonicalTempDir(t), canonicalTempDir(t)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_DATA_HOME", data)
	for _, test := range []struct{ name, dataDirectory, want string }{
		{"a data directory of its own", canonicalTempDir(t), ""},
		// The state directory then mirrors the path below the data root, so it
		// depends on XDG_DATA_HOME also.
		{"the data directory below the data root", filepath.Join(data, "leapmux", "solo"), filepath.Join(state, "leapmux", "solo", "service.yaml")},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := stateLocationSpec(t, test.dataDirectory, nil)
			original := spec.RuntimeEnvironment
			require.NoError(t, ShareStateLocation(&spec))
			assert.Equal(t, map[string]string{"PATH": "/provider/bin", "XDG_STATE_HOME": state, "XDG_DATA_HOME": data}, spec.RuntimeEnvironment)
			assert.Equal(t, map[string]string{"PATH": "/provider/bin"}, original, "the caller can share the map with the saved specification")

			path, err := LaunchSpec(spec).SpecificationPath(noVariables)
			require.NoError(t, err)
			assert.Equal(t, lifecycle.PathsOf(test.dataDirectory).ServiceSpec, path)
			if test.want != "" {
				assert.Equal(t, test.want, path)
			}
		})
	}
}

func TestShareStateLocationAcceptsASpecificationWithoutVariables(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", canonicalTempDir(t))
	spec := stateLocationSpec(t, canonicalTempDir(t), nil)
	spec.RuntimeEnvironment = nil
	require.NoError(t, ShareStateLocation(&spec))
	assert.Equal(t, os.Getenv("XDG_STATE_HOME"), spec.RuntimeEnvironment["XDG_STATE_HOME"])
}

// The service already looks in the right place, so a repeated start keeps the
// saved specification equal and does not configure the service again.
func TestShareStateLocationKeepsASpecificationThatAlreadyAgrees(t *testing.T) {
	state := canonicalTempDir(t)
	t.Setenv("XDG_STATE_HOME", state)
	// The data directory is outside this root, so the variable changes nothing.
	t.Setenv("XDG_DATA_HOME", canonicalTempDir(t))
	spec := stateLocationSpec(t, canonicalTempDir(t), nil)
	spec.RuntimeEnvironment = map[string]string{"XDG_STATE_HOME": state}
	require.NoError(t, ShareStateLocation(&spec))
	assert.Equal(t, map[string]string{"XDG_STATE_HOME": state}, spec.RuntimeEnvironment)
}

// The variables of the command replace the ones that an older configuration
// saved, because the command found the specification with its own variables.
func TestShareStateLocationReplacesSavedVariables(t *testing.T) {
	state := canonicalTempDir(t)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_DATA_HOME", "")
	spec := stateLocationSpec(t, canonicalTempDir(t), nil)
	spec.RuntimeEnvironment = map[string]string{"XDG_STATE_HOME": canonicalTempDir(t), "XDG_DATA_HOME": canonicalTempDir(t)}
	require.NoError(t, ShareStateLocation(&spec))
	assert.Equal(t, map[string]string{"XDG_STATE_HOME": state}, spec.RuntimeEnvironment)
}

// The XDG specification gives a relative value no meaning, so the command itself
// ignores it, and the service must not receive it.
func TestShareStateLocationSavesNoRelativeValue(t *testing.T) {
	state := canonicalTempDir(t)
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_DATA_HOME", filepath.Join("relative", "data"))
	spec := stateLocationSpec(t, canonicalTempDir(t), nil)
	require.NoError(t, ShareStateLocation(&spec))
	assert.Equal(t, map[string]string{"PATH": "/provider/bin", "XDG_STATE_HOME": state}, spec.RuntimeEnvironment)
}

// The service takes its home directory from the account database, so no saved
// variable can lead it to the default state directory of another HOME.
func TestShareStateLocationRefusesTheHomeOfAnotherAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("LOCALAPPDATA gives the default state directory on Windows, and not the home directory")
	}
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	spec := stateLocationSpec(t, canonicalTempDir(t), nil)
	err := ShareStateLocation(&spec)
	require.ErrorContains(t, err, "this command uses "+filepath.Join(home, ".local", "state", "leapmux"))
	require.ErrorContains(t, err, "run the command with the home directory of the account")
	assert.Equal(t, map[string]string{"PATH": "/provider/bin"}, spec.RuntimeEnvironment, "a refusal changes nothing")
}

func TestShareStateLocationAndTheEnvironmentFile(t *testing.T) {
	state, other := canonicalTempDir(t), canonicalTempDir(t)
	t.Setenv("XDG_DATA_HOME", "")

	t.Run("the command overrides another directory of the file", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", state)
		spec := stateLocationSpec(t, canonicalTempDir(t), map[string]string{"XDG_STATE_HOME": other})
		require.NoError(t, ShareStateLocation(&spec))
		assert.Equal(t, state, spec.RuntimeEnvironment["XDG_STATE_HOME"])
	})
	t.Run("the file gives the directory of the command", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", state)
		spec := stateLocationSpec(t, canonicalTempDir(t), map[string]string{"XDG_STATE_HOME": state})
		require.NoError(t, ShareStateLocation(&spec))
		assert.NotContains(t, spec.RuntimeEnvironment, "XDG_STATE_HOME", "the file already leads the service there")
	})
	t.Run("only the file moves the directory", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", state)
		data := canonicalTempDir(t)
		spec := stateLocationSpec(t, filepath.Join(data, "leapmux", "solo"), map[string]string{"XDG_DATA_HOME": data})
		err := ShareStateLocation(&spec)
		require.ErrorContains(t, err, "XDG_DATA_HOME")
		require.ErrorContains(t, err, *spec.EnvironmentFile)
		assert.Equal(t, map[string]string{"PATH": "/provider/bin"}, spec.RuntimeEnvironment, "a refusal changes nothing")
	})
	t.Run("an unreadable file", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", state)
		missing := filepath.Join(t.TempDir(), "missing.yaml")
		spec := stateLocationSpec(t, canonicalTempDir(t), nil)
		spec.EnvironmentFile = &missing
		require.ErrorIs(t, ShareStateLocation(&spec), os.ErrNotExist)
	})
}

// The saved value applies before the environment that the native manager gives
// the service, as applyManagedEnvironment does later in the same process.
func TestSpecificationPathPrefersTheSavedVariables(t *testing.T) {
	saved, inherited := canonicalTempDir(t), canonicalTempDir(t)
	manager := func(name string) string {
		if name == "XDG_STATE_HOME" {
			return inherited
		}
		return ""
	}
	spec := LaunchSpec(stateLocationSpec(t, canonicalTempDir(t), nil))
	path, err := spec.SpecificationPath(manager)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(inherited, "leapmux"), filepath.Dir(filepath.Dir(filepath.Dir(path))))

	spec.RuntimeEnvironment = map[string]string{"XDG_STATE_HOME": saved}
	path, err = spec.SpecificationPath(manager)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(saved, "leapmux"), filepath.Dir(filepath.Dir(filepath.Dir(path))))
}
