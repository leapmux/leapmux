package accountpaths

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestRootsFollowTheXDGBaseDirectories(t *testing.T) {
	base := t.TempDir()
	for _, tc := range []struct {
		name                                       string
		vars                                       map[string]string
		wantConfig, wantData, wantState, wantCache string
	}{
		{
			name:       "no variable",
			wantConfig: "~/.config/leapmux",
			wantData:   "~/.local/share/leapmux",
			wantState:  "~/.local/state/leapmux",
			wantCache:  "~/.cache/leapmux",
		},
		{
			name: "empty variables",
			vars: map[string]string{
				"XDG_CONFIG_HOME": "",
				"XDG_DATA_HOME":   "",
				"XDG_STATE_HOME":  "",
				"XDG_CACHE_HOME":  "",
			},
			wantConfig: "~/.config/leapmux",
			wantData:   "~/.local/share/leapmux",
			wantState:  "~/.local/state/leapmux",
			wantCache:  "~/.cache/leapmux",
		},
		{
			// The specification ignores a relative path.
			name: "relative paths",
			vars: map[string]string{
				"XDG_CONFIG_HOME": "config",
				"XDG_DATA_HOME":   "data",
				"XDG_STATE_HOME":  "state",
				"XDG_CACHE_HOME":  "cache",
			},
			wantConfig: "~/.config/leapmux",
			wantData:   "~/.local/share/leapmux",
			wantState:  "~/.local/state/leapmux",
			wantCache:  "~/.cache/leapmux",
		},
		{
			name: "absolute paths",
			vars: map[string]string{
				"XDG_CONFIG_HOME": filepath.Join(base, "config"),
				"XDG_DATA_HOME":   filepath.Join(base, "data"),
				"XDG_STATE_HOME":  filepath.Join(base, "state"),
				"XDG_CACHE_HOME":  filepath.Join(base, "cache"),
			},
			wantConfig: filepath.Join(base, "config", "leapmux"),
			wantData:   filepath.Join(base, "data", "leapmux"),
			wantState:  filepath.Join(base, "state", "leapmux"),
			wantCache:  filepath.Join(base, "cache", "leapmux"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := env(tc.vars)
			assert.Equal(t, tc.wantConfig, ConfigRoot(getenv))
			assert.Equal(t, tc.wantData, DataRoot(getenv))
			assert.Equal(t, tc.wantState, StateRoot(getenv))
			assert.Equal(t, tc.wantCache, CacheRoot(getenv))
		})
	}
}

func TestWindowsFallbacksAndXDGOverrides(t *testing.T) {
	t.Run("falls back to APPDATA and LOCALAPPDATA when XDG variables are unset", func(t *testing.T) {
		getenv := env(map[string]string{
			"APPDATA":      `C:\Users\alice\AppData\Roaming`,
			"LOCALAPPDATA": `C:\Users\alice\AppData\Local`,
		})
		assert.Equal(t, `C:\Users\alice\AppData\Roaming\leapmux`, configRootFor("windows", getenv))
		assert.Equal(t, `C:\Users\alice\AppData\Local\leapmux\data`, dataRootFor("windows", getenv))
		assert.Equal(t, `C:\Users\alice\AppData\Local\leapmux\state`, stateRootFor("windows", getenv))
		assert.Equal(t, `C:\Users\alice\AppData\Local\leapmux\cache`, cacheRootFor("windows", getenv))
	})

	t.Run("explicit absolute XDG variables win over APPDATA and LOCALAPPDATA", func(t *testing.T) {
		getenv := env(map[string]string{
			"APPDATA":         `C:\Users\alice\AppData\Roaming`,
			"LOCALAPPDATA":    `C:\Users\alice\AppData\Local`,
			"XDG_CONFIG_HOME": `D:\xdg\config`,
			"XDG_DATA_HOME":   `D:\xdg\data`,
			"XDG_STATE_HOME":  `D:\xdg\state`,
			"XDG_CACHE_HOME":  `D:\xdg\cache`,
		})
		assert.Equal(t, `D:\xdg\config\leapmux`, configRootFor("windows", getenv))
		assert.Equal(t, `D:\xdg\data\leapmux`, dataRootFor("windows", getenv))
		assert.Equal(t, `D:\xdg\state\leapmux`, stateRootFor("windows", getenv))
		assert.Equal(t, `D:\xdg\cache\leapmux`, cacheRootFor("windows", getenv))
	})

	t.Run("relative XDG variables are ignored on Windows", func(t *testing.T) {
		getenv := env(map[string]string{
			"APPDATA":         `C:\Users\alice\AppData\Roaming`,
			"LOCALAPPDATA":    `C:\Users\alice\AppData\Local`,
			"XDG_CONFIG_HOME": `relative\config`,
			"XDG_STATE_HOME":  `relative\state`,
		})
		assert.Equal(t, `C:\Users\alice\AppData\Roaming\leapmux`, configRootFor("windows", getenv))
		assert.Equal(t, `C:\Users\alice\AppData\Local\leapmux\state`, stateRootFor("windows", getenv))
	})
}

func TestRuntimeRootPrecedence(t *testing.T) {
	base := t.TempDir()
	xdgDir := filepath.Join(base, "xdg-run")
	overrideDir := filepath.Join(base, "override-run")

	assert.Equal(t, defaultRuntimeRoot(), RuntimeRoot(env(nil)))
	assert.Equal(t, defaultRuntimeRoot(), RuntimeRoot(env(map[string]string{"XDG_RUNTIME_DIR": "relative"})))
	assert.Equal(t, filepath.Join(xdgDir, "leapmux"), RuntimeRoot(env(map[string]string{"XDG_RUNTIME_DIR": xdgDir})))
	assert.Equal(t, overrideDir, RuntimeRoot(env(map[string]string{
		"XDG_RUNTIME_DIR": xdgDir,
		RuntimeDirEnv:     overrideDir,
	})))
}

func TestModePathsJoinTheRoots(t *testing.T) {
	assert.Equal(t, "~/.config/leapmux/hub/hub.yaml", ConfigFile(env(nil), "hub"))
	assert.Equal(t, "~/.local/share/leapmux/solo", DataDir(env(nil), "solo"))
	assert.Equal(t, "~/.local/state/leapmux/worker", StateDir(env(nil), "worker"))
	assert.Equal(t, "~/.cache/leapmux/browser/chrome", CacheDir(env(nil), "browser", "chrome"))

	base := t.TempDir()
	getenv := env(map[string]string{
		"XDG_CONFIG_HOME": base,
		"XDG_DATA_HOME":   base,
		"XDG_STATE_HOME":  base,
		"XDG_CACHE_HOME":  base,
	})
	assert.Equal(t, filepath.Join(base, "leapmux", "worker", "worker.yaml"), ConfigFile(getenv, "worker"))
	assert.Equal(t, filepath.Join(base, "leapmux", "dev"), DataDir(getenv, "dev"))
	assert.Equal(t, filepath.Join(base, "leapmux", "dev"), StateDir(getenv, "dev"))
	assert.Equal(t, filepath.Join(base, "leapmux", "ssh-binaries"), CacheDir(getenv, "ssh-binaries"))
}

func TestRootsInAHomeDirectory(t *testing.T) {
	home := t.TempDir()
	assert.Equal(t, filepath.Join(home, ".config", "leapmux"), ConfigRootIn(env(nil), home))
	assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux"), DataRootIn(env(nil), home))
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux"), StateRootIn(env(nil), home))
	assert.Equal(t, filepath.Join(home, ".cache", "leapmux"), CacheRootIn(env(nil), home))

	base := t.TempDir()
	getenv := env(map[string]string{
		"XDG_DATA_HOME":  base,
		"XDG_STATE_HOME": base,
		"XDG_CACHE_HOME": base,
	})
	assert.Equal(t, filepath.Join(base, "leapmux"), DataRootIn(getenv, home), "an XDG root ignores the home directory")
	assert.Equal(t, filepath.Join(base, "leapmux"), StateRootIn(getenv, home))
	assert.Equal(t, filepath.Join(base, "leapmux"), CacheRootIn(getenv, home))
}

func TestStateDirForMirrorsDataRootAndIsolatesCustomPaths(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	getenv := env(nil)

	hubData := filepath.Join(home, ".local", "share", "leapmux", "hub")
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "hub"), StateDirFor(getenv, home, hubData))

	soloWorkerData := filepath.Join(home, ".local", "share", "leapmux", "solo", "worker")
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "solo", "worker"), StateDirFor(getenv, home, soloWorkerData))

	// DataRoot itself does not collapse onto StateRoot.
	dataRoot := filepath.Join(home, ".local", "share", "leapmux")
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "instances", InstanceHash(dataRoot)), StateDirFor(getenv, home, dataRoot))

	// Custom data directory outside DataRoot gets an instance-keyed directory.
	customData := filepath.Join(home, "custom", "my-hub")
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "instances", InstanceHash(customData)), StateDirFor(getenv, home, customData))

	// RuntimeDirFor always hashes canonicalDataDir beneath RuntimeRoot.
	runBase := t.TempDir()
	assert.Equal(t, filepath.Join(runBase, "leapmux", InstanceHash(customData)), RuntimeDirFor(env(map[string]string{"XDG_RUNTIME_DIR": runBase}), customData))

	// Sibling directory sharing DataRoot's string prefix must not be treated as nested inside DataRoot.
	siblingPrefix := dataRoot + "-other"
	assert.Equal(t, filepath.Join(home, ".local", "state", "leapmux", "instances", InstanceHash(siblingPrefix)), StateDirFor(getenv, home, siblingPrefix))
}

func TestRuntimeRootAndDataDirEdgeCases(t *testing.T) {
	base := t.TempDir()
	xdgDir := filepath.Join(base, "xdg-run")

	// Nil getenv and relative overrides fall back cleanly.
	assert.Equal(t, defaultRuntimeRoot(), RuntimeRoot(nil))
	assert.Equal(t, filepath.Join(xdgDir, "leapmux"), RuntimeRoot(env(map[string]string{
		RuntimeDirEnv:     "relative-override",
		"XDG_RUNTIME_DIR": xdgDir,
	})))

	// Empty data directory returns an error for StateDirForDataDir and empty for RuntimeDirForDataDir.
	_, err := StateDirForDataDir("")
	require.Error(t, err)
	assert.Empty(t, RuntimeDirForDataDir(""))
}

// A command passes these variables to a service, so that both use one state
// directory. A variable that StateDirFor reads and the list omits would make the
// service look elsewhere.
func TestStateDirVariablesListsWhatStateDirForReads(t *testing.T) {
	read := make(map[string]bool)
	StateDirFor(func(name string) string {
		read[name] = true
		return ""
	}, t.TempDir(), t.TempDir())
	// Windows gives LOCALAPPDATA to every process of the account, also to a
	// service, so no command needs to pass it on.
	delete(read, "LOCALAPPDATA")
	assert.ElementsMatch(t, StateDirVariables(), slices.Collect(maps.Keys(read)))
}
