package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagProvider(t *testing.T) {
	t.Run("only loads explicitly set flags", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.String("listen", ":4327", "listen address")
		fs.String("data-dir", "/default", "data directory")
		fs.Int("db-max-conns", 4, "max conns")

		// Only set listen explicitly.
		require.NoError(t, fs.Parse([]string{"--listen", ":9999"}))

		fieldMap := map[string]string{
			"listen":       "listen",
			"data-dir":     "data_dir",
			"db-max-conns": "db_max_conns",
		}

		fp := NewFlagProvider(fs, fieldMap)
		m, err := fp.Read()
		require.NoError(t, err)

		// Only listen should be present.
		assert.Equal(t, map[string]interface{}{
			"listen": ":9999",
		}, m)
	})

	t.Run("maps hyphens to underscores", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.String("data-dir", "/default", "data directory")

		require.NoError(t, fs.Parse([]string{"--data-dir", "/custom"}))

		fieldMap := map[string]string{
			"data-dir": "data_dir",
		}

		fp := NewFlagProvider(fs, fieldMap)
		m, err := fp.Read()
		require.NoError(t, err)

		assert.Equal(t, map[string]interface{}{
			"data_dir": "/custom",
		}, m)
	})

	t.Run("ignores flags not in field map", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.String("listen", ":4327", "listen address")
		fs.Bool("version", false, "show version")

		require.NoError(t, fs.Parse([]string{"--listen", ":9999", "--version"}))

		fieldMap := map[string]string{
			"listen": "listen",
			// version not in map
		}

		fp := NewFlagProvider(fs, fieldMap)
		m, err := fp.Read()
		require.NoError(t, err)

		assert.Equal(t, map[string]interface{}{
			"listen": ":9999",
		}, m)
	})

	// A nested key must arrive nested. koanf.Load does not split a key on the
	// delimiter, so a flat "storage.postgres.dsn" lands as a top-level key whose
	// name merely contains dots: Get finds it, because the lookup index is flat
	// either way, and Unmarshal does not, because it walks the nested map. Every
	// storage flag parsed, reported no error, and was then ignored.
	t.Run("nests a dotted key", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.String("storage-type", "", "storage type")
		fs.String("storage-postgres-dsn", "", "postgres dsn")
		fs.Int("storage-postgres-max-conns", 25, "postgres max conns")

		require.NoError(t, fs.Parse([]string{
			"--storage-type", "postgres",
			"--storage-postgres-dsn", "postgres://example/db",
			"--storage-postgres-max-conns", "77",
		}))

		fp := NewFlagProvider(fs, map[string]string{
			"storage-type":               "storage.type",
			"storage-postgres-dsn":       "storage.postgres.dsn",
			"storage-postgres-max-conns": "storage.postgres.max_conns",
		})
		m, err := fp.Read()
		require.NoError(t, err)

		assert.Equal(t, map[string]interface{}{
			"storage": map[string]interface{}{
				"type": "postgres",
				"postgres": map[string]interface{}{
					"dsn":       "postgres://example/db",
					"max_conns": "77",
				},
			},
		}, m)
	})

	// A key with no delimiter must stay exactly where it was, so the nesting
	// above cannot change how a flat key reaches the config.
	t.Run("leaves a flat key at the top level", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.String("log-level", "info", "log level")

		require.NoError(t, fs.Parse([]string{"--log-level", "debug"}))

		m, err := NewFlagProvider(fs, map[string]string{"log-level": "log_level"}).Read()
		require.NoError(t, err)

		assert.Equal(t, map[string]interface{}{"log_level": "debug"}, m)
	})

	t.Run("forwards standard pflag SliceValue flags as slices", func(t *testing.T) {
		fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
		fs.StringArray("listen", nil, "listen addresses")

		require.NoError(t, fs.Parse([]string{"--listen", ":8080", "--listen", "unix:/tmp/a,b.sock"}))

		m, err := NewFlagProvider(fs, map[string]string{"listen": "listen"}).Read()
		require.NoError(t, err)

		assert.Equal(t, map[string]interface{}{
			"listen": []string{":8080", "unix:/tmp/a,b.sock"},
		}, m)
	})
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "tilde only",
			input:    "~",
			expected: home,
		},
		{
			name:     "tilde with path",
			input:    "~/some/path",
			expected: filepath.Join(home, "some/path"),
		},
		{
			name:     "absolute path unchanged",
			input:    "/absolute/path",
			expected: "/absolute/path",
		},
		{
			name:     "relative path unchanged",
			input:    "relative/path",
			expected: "relative/path",
		},
		{
			name:     "empty string unchanged",
			input:    "",
			expected: "",
		},
		{
			name:     "tilde in middle unchanged",
			input:    "/some/~/path",
			expected: "/some/~/path",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ExpandHome(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// A config path that starts with ~ resolves a relative data_dir against its own
// directory, as an absolute config path does. Load reads the file through the
// expanded path.
func TestResolveDataDirExpandsTheConfigPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	assert.Equal(t, filepath.Join(home, "custom", "data"), ResolveDataDir("data", "~/custom/hub.yaml", "~/.local/share/leapmux/hub"))
}

func TestResolveDataDir(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	const defaultDataDir = "~/.local/share/leapmux/hub"

	t.Run("absolute data dir used as-is", func(t *testing.T) {
		// Pick a path that's absolute on whatever OS we're running on so the
		// "return as-is" branch of ResolveDataDir is actually exercised.
		absDir := t.TempDir() // always absolute
		assert.Equal(t, absDir, ResolveDataDir(absDir, "/some/config.yaml", defaultDataDir))
	})

	t.Run("relative data dir resolved against config file directory", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		assert.Equal(t, tmpDir, ResolveDataDir(".", configPath, defaultDataDir))
		assert.Equal(t, filepath.Join(tmpDir, "data/sub"), ResolveDataDir("data/sub", configPath, defaultDataDir))
	})

	// Creating the config file later must not move the data directory, so the
	// rule does not depend on whether the file exists.
	t.Run("relative data dir resolves against the directory of a missing config file", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.yaml")
		before := ResolveDataDir("data", configPath, defaultDataDir)
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))
		after := ResolveDataDir("data", configPath, defaultDataDir)
		assert.Equal(t, filepath.Join(tmpDir, "data"), before)
		assert.Equal(t, before, after)
	})

	t.Run("relative data dir resolves against the working directory without a config path", func(t *testing.T) {
		assert.Equal(t, "data", ResolveDataDir("data", "", defaultDataDir))
	})

	t.Run("empty data dir selects the default data dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux", "hub"), ResolveDataDir("", configPath, defaultDataDir))
		assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux", "hub"), ResolveDataDir("", "", defaultDataDir))
	})

	t.Run("tilde in data dir expanded", func(t *testing.T) {
		assert.Equal(t, filepath.Join(home, "custom/data"), ResolveDataDir("~/custom/data", "/some/config.yaml", defaultDataDir))
	})
}

func TestEnvironmentLayersGetenv(t *testing.T) {
	t.Setenv("LEAPMUX_LAYER_PROBE", "process")
	assert.Equal(t, "process", EnvironmentLayers(nil).Getenv("LEAPMUX_LAYER_PROBE"), "nil layers read the process environment")
	assert.Equal(t, "", EnvironmentLayers{}.Getenv("LEAPMUX_LAYER_PROBE"), "empty layers read no environment")
	assert.Equal(t, "", EnvironmentLayers{{}}.Getenv("LEAPMUX_LAYER_PROBE"))
	assert.Equal(t, "process", EnvironmentLayers{nil}.Getenv("LEAPMUX_LAYER_PROBE"), "a nil layer reads the process environment")
	assert.Equal(t, "second", EnvironmentLayers{
		{"LEAPMUX_LAYER_PROBE=first"},
		{"OTHER=x", "LEAPMUX_LAYER_PROBE=second"},
	}.Getenv("LEAPMUX_LAYER_PROBE"), "the last layer that sets the variable wins")
	assert.Equal(t, "first", EnvironmentLayers{
		{"LEAPMUX_LAYER_PROBE=first"},
		{"OTHER=x"},
	}.Getenv("LEAPMUX_LAYER_PROBE"), "a later layer without the variable keeps it")
	assert.Equal(t, "", EnvironmentLayers{{"LEAPMUX_LAYER_PROBE="}}.Getenv("LEAPMUX_LAYER_PROBE"))
	assert.Equal(t, "a=b", EnvironmentLayers{{"LEAPMUX_LAYER_PROBE=a=b"}}.Getenv("LEAPMUX_LAYER_PROBE"), "the value keeps each later =")
}

func TestHiddenFunc(t *testing.T) {
	newFlags := func(received *[]string) *pflag.FlagSet {
		fs := pflag.NewFlagSet("leapmux probe", pflag.ContinueOnError)
		fs.String("visible", "shown", "a visible flag")
		fs.Int("count", 3, "a visible count")
		HiddenFunc(fs, "secret", "a hidden flag", func(value string) error {
			*received = append(*received, value)
			return nil
		})
		return fs
	}

	t.Run("the flag parses and reaches its function", func(t *testing.T) {
		var received []string
		fs := newFlags(&received)
		require.NoError(t, fs.Parse([]string{"--secret", "one", "--secret=two"}))
		assert.Equal(t, []string{"one", "two"}, received)
		got, err := fs.GetString("secret")
		require.NoError(t, err)
		assert.Equal(t, "two", got, "GetString reflects the last accepted value")
	})

	t.Run("an error from the function fails the parse", func(t *testing.T) {
		fs := pflag.NewFlagSet("leapmux probe", pflag.ContinueOnError)
		fs.SetOutput(&strings.Builder{})
		HiddenFunc(fs, "secret", "", func(string) error { return errors.New("refused") })
		require.ErrorContains(t, fs.Parse([]string{"--secret", "x"}), "refused")
	})

	t.Run("the help omits the flag", func(t *testing.T) {
		var received []string
		fs := newFlags(&received)
		assert.True(t, fs.Lookup("secret").Hidden)
		usage := fs.FlagUsages()
		assert.Contains(t, usage, "--visible")
		assert.NotContains(t, usage, "secret")
		assert.NotContains(t, usage, "a hidden flag")
	})

	t.Run("a value without its function is a string", func(t *testing.T) {
		var received []string
		fs := newFlags(&received)
		assert.Equal(t, "string", fs.Lookup("secret").Value.Type(), "the help and the completion read the type")
	})
}

func TestParseFlags(t *testing.T) {
	t.Run("parses flags and returns FlagSet", func(t *testing.T) {
		var host string
		fs, err := ParseFlags("probe", []string{"--host", "127.0.0.1"}, func(fs *pflag.FlagSet) error {
			fs.StringVar(&host, "host", "", "listen host")
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, "127.0.0.1", host)
		assert.True(t, fs.Changed("host"))
	})

	t.Run("rejects unexpected positional arguments", func(t *testing.T) {
		_, err := ParseFlags("probe", []string{"extra"}, func(*pflag.FlagSet) error { return nil })
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unexpected argument "extra"`)
	})

	t.Run("propagates registration errors", func(t *testing.T) {
		_, err := ParseFlags("probe", nil, func(*pflag.FlagSet) error { return assert.AnError })
		require.ErrorIs(t, err, assert.AnError)
	})
}
