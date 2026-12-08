package accountpaths

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestRootsFollowTheXDGBaseDirectories(t *testing.T) {
	base := t.TempDir()
	for _, tc := range []struct {
		name                 string
		vars                 map[string]string
		wantConfig, wantData string
	}{
		{name: "no variable", wantConfig: "~/.config/leapmux", wantData: "~/.local/share/leapmux"},
		{name: "empty variables", vars: map[string]string{"XDG_CONFIG_HOME": "", "XDG_DATA_HOME": ""}, wantConfig: "~/.config/leapmux", wantData: "~/.local/share/leapmux"},
		{
			// The specification ignores a relative path.
			name:       "relative paths",
			vars:       map[string]string{"XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data"},
			wantConfig: "~/.config/leapmux",
			wantData:   "~/.local/share/leapmux",
		},
		{
			name:       "absolute paths",
			vars:       map[string]string{"XDG_CONFIG_HOME": filepath.Join(base, "config"), "XDG_DATA_HOME": filepath.Join(base, "data")},
			wantConfig: filepath.Join(base, "config", "leapmux"),
			wantData:   filepath.Join(base, "data", "leapmux"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := env(tc.vars)
			assert.Equal(t, tc.wantConfig, ConfigRoot(getenv))
			assert.Equal(t, tc.wantData, DataRoot(getenv))
		})
	}
}

func TestModePathsJoinTheRoots(t *testing.T) {
	assert.Equal(t, "~/.config/leapmux/hub/hub.yaml", ConfigFile(env(nil), "hub"))
	assert.Equal(t, "~/.local/share/leapmux/solo", DataDir(env(nil), "solo"))

	base := t.TempDir()
	getenv := env(map[string]string{"XDG_CONFIG_HOME": base, "XDG_DATA_HOME": base})
	assert.Equal(t, filepath.Join(base, "leapmux", "worker", "worker.yaml"), ConfigFile(getenv, "worker"))
	assert.Equal(t, filepath.Join(base, "leapmux", "dev"), DataDir(getenv, "dev"))
}

func TestRootsInAHomeDirectory(t *testing.T) {
	home := t.TempDir()
	assert.Equal(t, filepath.Join(home, ".config", "leapmux"), ConfigRootIn(env(nil), home))
	assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux"), DataRootIn(env(nil), home))

	base := t.TempDir()
	assert.Equal(t, filepath.Join(base, "leapmux"), DataRootIn(env(map[string]string{"XDG_DATA_HOME": base}), home), "an XDG root ignores the home directory")
}
