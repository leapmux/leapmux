package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadWithOptionsNormalizesBeforeEnvironmentLayerPrecedence(t *testing.T) {
	cfg, err := LoadWithOptions(nil, LoadOptions{Environment: internalconfig.EnvironmentLayers{
		{"LEAPMUX_WORKER_MAX_MESSAGE_SIZE=5", "LEAPMUX_WORKER_max_message_size=1000000000"},
		{"LEAPMUX_WORKER_MAX_MESSAGE_SIZE=7"},
		{"LEAPMUX_WORKER_max_message_size=9"},
	}})
	require.NoError(t, err)
	assert.Equal(t, 9, cfg.MaxMessageSize)
}

// An empty data_dir selects the default data directory, as an absent one does.
// A blank YAML value, or an environment variable that a template leaves empty,
// must not move the data into the configuration directory.
func TestLoadTreatsAnEmptyDataDirAsTheDefault(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	want := filepath.Join(home, ".local", "share", "leapmux", "worker")
	for _, tc := range []struct {
		name string
		// yaml is the content of the config file, if not empty.
		yaml string
		env  internalconfig.EnvironmentInput
		args []string
	}{
		{name: "an empty environment variable", env: internalconfig.EnvironmentInput{"LEAPMUX_WORKER_DATA_DIR="}},
		{name: "a YAML null", yaml: "data_dir:\n"},
		{name: "an empty YAML string", yaml: "data_dir: \"\"\n"},
		{name: "an empty flag", args: []string{"--data-dir="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.yaml != "" {
				configPath := filepath.Join(t.TempDir(), "worker.yaml")
				require.NoError(t, os.WriteFile(configPath, []byte(tc.yaml), 0o600))
				args = append([]string{"--config", configPath}, args...)
			}
			env := tc.env
			if env == nil {
				env = internalconfig.EnvironmentInput{}
			}
			opts := LoadOptions{Environment: internalconfig.EnvironmentLayers{env}}
			cfg, err := LoadWithOptions(args, opts)
			require.NoError(t, err)
			assert.Equal(t, want, cfg.DataDir)

			fs := pflag.NewFlagSet("worker", pflag.ContinueOnError)
			flags := NewFlags(opts)
			flags.Register(fs)
			require.NoError(t, fs.Parse(args))
			selected, err := flags.SelectDataDirectory(fs)
			require.NoError(t, err)
			assert.Equal(t, want, selected)
		})
	}
}

func TestLoad(t *testing.T) {
	// The defaults lie in the home directory only without the XDG base
	// directories of the machine.
	testutil.ClearXDGBaseDirectories(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	wantDataDir := filepath.Join(home, ".local", "share", "leapmux", "worker")
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(localAppData) {
			wantDataDir = filepath.Join(localAppData, "leapmux", "data", "worker")
		}
	}

	t.Run("defaults only", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, wantDataDir, cfg.DataDir)
		assert.Equal(t, sqlitedb.DefaultMaxConns, cfg.DBMaxConns)
		assert.Equal(t, "info", cfg.LogLevel)
		assert.True(t, cfg.SshEnabled)
	})

	t.Run("config file overrides defaults", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "worker.yaml")
		yamlContent := `name: "from-file"
db_max_conns: 8
log_level: "warn"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, "from-file", cfg.Name)
		assert.Equal(t, 8, cfg.DBMaxConns)
		assert.Equal(t, "warn", cfg.LogLevel)
		// A config file without data_dir keeps the default data directory: the
		// location of the configuration does not move the data.
		assert.Equal(t, wantDataDir, cfg.DataDir)
	})

	t.Run("env vars override config file", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "worker.yaml")
		yamlContent := `name: "from-file"
log_level: "warn"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		t.Setenv("LEAPMUX_WORKER_NAME", "from-env")

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, "from-env", cfg.Name)
		assert.Equal(t, "warn", cfg.LogLevel) // from config file
	})

	t.Run("CLI flags override env vars", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_NAME", "from-env")

		cfg, err := Load([]string{"--name", "from-flag"})
		require.NoError(t, err)
		assert.Equal(t, "from-flag", cfg.Name)
	})

	// The Hub URL belongs to `leapmux worker register`, which takes it as its own
	// flag, and no command takes the registration key as a flag.
	for _, name := range []string{"hub", "registration-key"} {
		t.Run("rejects the registration flag "+name, func(t *testing.T) {
			_, err := Load([]string{"--" + name, "value"})
			require.ErrorContains(t, err, "unknown flag: --"+name)
		})
	}

	// The root command alone prints the version: a loader takes no --version
	// of its own.
	t.Run("version flag is not a flag of the worker", func(t *testing.T) {
		_, err := Load([]string{"--version"})
		require.ErrorContains(t, err, "unknown flag: --version")
	})

	t.Run("missing config file silently ignored", func(t *testing.T) {
		cfg, err := Load([]string{"--config", "/nonexistent/worker.yaml"})
		require.NoError(t, err)
		assert.Equal(t, "info", cfg.LogLevel)
	})

	t.Run("invalid YAML returns error", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "worker.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte("invalid: [yaml: broken"), 0o644))

		_, err := Load([]string{"--config", configPath})
		assert.Error(t, err)
	})

	t.Run("custom config file with custom data dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		dataDir := filepath.Join(tmpDir, "mydata")
		configPath := filepath.Join(tmpDir, "worker.yaml")
		// Use YAML single quotes: they're literal and don't interpret
		// backslash escapes, which matters on Windows where dataDir is
		// something like `C:\Users\...` and `\U` triggers a YAML error in
		// double-quoted strings.
		yamlContent := "data_dir: '" + dataDir + "'\n"
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, dataDir, cfg.DataDir)
	})

	t.Run("relative data dir resolved against config file dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "worker.yaml")
		yamlContent := `data_dir: "subdir"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(tmpDir, "subdir"), cfg.DataDir)
	})

	t.Run("data dir from CLI flag", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfg, err := Load([]string{"--data-dir", tmpDir})
		require.NoError(t, err)
		assert.Equal(t, tmpDir, cfg.DataDir)
	})
}

func TestBooleanOptions(t *testing.T) {
	for _, option := range []struct {
		flag, env, key string
		value          func(*Config) bool
	}{
		{"ssh-enabled", "LEAPMUX_WORKER_SSH_ENABLED", "ssh_enabled", func(cfg *Config) bool { return cfg.SshEnabled }},
		{"accept-worker-calls", "LEAPMUX_WORKER_ACCEPT_WORKER_CALLS", "accept_worker_calls", func(cfg *Config) bool { return cfg.AcceptWorkerCalls }},
	} {
		t.Run(option.flag, func(t *testing.T) {
			load := func(t *testing.T, args ...string) bool {
				t.Helper()
				cfg, err := Load(args)
				require.NoError(t, err)
				return option.value(cfg)
			}

			t.Run("defaults to true", func(t *testing.T) {
				assert.True(t, load(t))
			})

			t.Run("config file sets false", func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "worker.yaml")
				require.NoError(t, os.WriteFile(path, []byte(option.key+": false\n"), 0o644))
				assert.False(t, load(t, "--config", path))
			})

			t.Run("env var sets false", func(t *testing.T) {
				t.Setenv(option.env, "false")
				assert.False(t, load(t))
			})

			t.Run("CLI flag sets false", func(t *testing.T) {
				assert.False(t, load(t, "--"+option.flag+"=false"))
			})

			t.Run("CLI flag overrides env var", func(t *testing.T) {
				t.Setenv(option.env, "false")
				assert.True(t, load(t, "--"+option.flag+"=true"))
			})
		})
	}
}

func TestModelCatalogConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, modelcatalog.DefaultSettings(), cfg.ModelCatalogSettings())
	})

	t.Run("each environment variable", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_MODEL_CATALOG_REFRESH", "false")
		t.Setenv("LEAPMUX_WORKER_MODEL_CATALOG_URL", "https://mirror.example/catalog.json.gz")
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, modelcatalog.Settings{URL: "https://mirror.example/catalog.json.gz"}, cfg.ModelCatalogSettings())
	})

	t.Run("an address that is no web address", func(t *testing.T) {
		cfg, err := Load([]string{"--model-catalog-url=catalog.json.gz"})
		require.NoError(t, err)
		require.ErrorContains(t, cfg.ValidateRuntime(), "--model-catalog-url")
		cfg.ModelCatalogRefresh = false
		assert.NoError(t, cfg.ValidateRuntime(), "a Worker that never downloads needs no address")
	})
}

func TestBrowserConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.True(t, cfg.BrowserEnabled)
		assert.Empty(t, cfg.BrowserExecutable)
		assert.True(t, cfg.BrowserDownload)
		assert.Equal(t, DefaultBrowserIdleTimeout, cfg.BrowserIdleTimeout)
		assert.Equal(t, 15*time.Minute, cfg.BrowserIdleTimeout)
		assert.Equal(t, DefaultBrowserMaxSessions, cfg.BrowserMaxSessions)
		assert.Equal(t, 16, cfg.BrowserMaxSessions)
		assert.False(t, cfg.BrowserNoSandbox)
		assert.Equal(t, "auto", cfg.BrowserWindow)
		window, err := cfg.BrowserWindowEnabled()
		require.NoError(t, err)
		assert.False(t, window, "auto is off for a standalone Worker")
	})

	t.Run("browser window", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_BROWSER_WINDOW", "on")
		cfg, err := Load(nil)
		require.NoError(t, err)
		window, err := cfg.BrowserWindowEnabled()
		require.NoError(t, err)
		assert.True(t, window)

		cfg, err = Load([]string{"--browser-window", "off"})
		require.NoError(t, err)
		window, err = cfg.BrowserWindowEnabled()
		require.NoError(t, err)
		assert.False(t, window, "the flag overrides the environment")

		cfg, err = Load([]string{"--browser-window", "sometimes"})
		require.NoError(t, err, "the load keeps the value; the validation refuses it")
		_, err = cfg.BrowserWindowEnabled()
		require.ErrorContains(t, err, `browser_window must be auto, on, or off, got "sometimes"`)
		require.ErrorContains(t, cfg.ValidateRuntime(), "LEAPMUX_WORKER_BROWSER_WINDOW, --browser-window")
		cfg.DataDir = t.TempDir()
		require.ErrorContains(t, cfg.Validate(), "browser_window must be auto, on, or off")
	})

	t.Run("each environment variable", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_BROWSER_ENABLED", "false")
		t.Setenv("LEAPMUX_WORKER_BROWSER_EXECUTABLE", "/usr/bin/chromium")
		t.Setenv("LEAPMUX_WORKER_BROWSER_DOWNLOAD", "false")
		t.Setenv("LEAPMUX_WORKER_BROWSER_IDLE_TIMEOUT", "3m")
		t.Setenv("LEAPMUX_WORKER_BROWSER_MAX_SESSIONS", "4")
		t.Setenv("LEAPMUX_WORKER_BROWSER_NO_SANDBOX", "true")
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.False(t, cfg.BrowserEnabled)
		assert.Equal(t, "/usr/bin/chromium", cfg.BrowserExecutable)
		assert.False(t, cfg.BrowserDownload)
		assert.Equal(t, 3*time.Minute, cfg.BrowserIdleTimeout)
		assert.Equal(t, 4, cfg.BrowserMaxSessions)
		assert.True(t, cfg.BrowserNoSandbox)
	})

	t.Run("a zero idle timeout selects the default", func(t *testing.T) {
		cfg, err := Load([]string{"--browser-idle-timeout", "0s"})
		require.NoError(t, err)
		assert.Equal(t, DefaultBrowserIdleTimeout, cfg.BrowserIdleTimeout)

		t.Setenv("LEAPMUX_WORKER_BROWSER_IDLE_TIMEOUT", "0")
		cfg, err = Load(nil)
		require.NoError(t, err)
		assert.Equal(t, DefaultBrowserIdleTimeout, cfg.BrowserIdleTimeout)
	})

	t.Run("each browser window value of the environment", func(t *testing.T) {
		for value, want := range map[string]bool{"": false, "auto": false, "AUTO": false, "on": true, " on ": true, "off": false} {
			t.Setenv("LEAPMUX_WORKER_BROWSER_WINDOW", value)
			cfg, err := Load(nil)
			require.NoError(t, err, "%q", value)
			require.NoError(t, cfg.ValidateRuntime(), "%q", value)
			window, err := cfg.BrowserWindowEnabled()
			require.NoError(t, err, "%q", value)
			assert.Equal(t, want, window, "%q", value)
		}
	})

	t.Run("flags override the environment", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_BROWSER_EXECUTABLE", "/usr/bin/chromium")
		cfg, err := Load([]string{"--browser-executable", "/opt/chrome", "--browser-no-sandbox", "--browser-idle-timeout", "90s"})
		require.NoError(t, err)
		assert.Equal(t, "/opt/chrome", cfg.BrowserExecutable)
		assert.True(t, cfg.BrowserNoSandbox)
		assert.Equal(t, 90*time.Second, cfg.BrowserIdleTimeout)
	})
}

func TestBrowserWindowSetting(t *testing.T) {
	for raw, want := range map[string]BrowserWindow{"": BrowserWindowAuto, "auto": BrowserWindowAuto, " On ": BrowserWindowOn, "off": BrowserWindowOff} {
		got, err := ParseBrowserWindow(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"yes", "true", "1", "headless"} {
		_, err := ParseBrowserWindow(raw)
		require.Error(t, err, raw)
	}
	assert.True(t, BrowserWindowAuto.Enabled(true), "auto gives windows on the user's machine")
	assert.False(t, BrowserWindowAuto.Enabled(false), "auto is off for a standalone Worker")
	for _, onUsersMachine := range []bool{false, true} {
		assert.True(t, BrowserWindowOn.Enabled(onUsersMachine))
		assert.False(t, BrowserWindowOff.Enabled(onUsersMachine))
	}
}

// The Worker's two timeouts take the same spellings as the Hub's, from every
// source. They are registered separately from the Hub's, so nothing but a test
// keeps the two flag sets speaking the same language.
func TestTimeoutDurations(t *testing.T) {
	t.Run("default when unset", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, DefaultAgentStartupTimeout, cfg.AgentStartupTimeout)
		assert.Equal(t, DefaultAPITimeout, cfg.APITimeout)
	})

	t.Run("an explicit zero means the default", func(t *testing.T) {
		cfg, err := Load([]string{"--agent-startup-timeout", "0", "--api-timeout", "0"})
		require.NoError(t, err)
		assert.Equal(t, DefaultAgentStartupTimeout, cfg.AgentStartupTimeout,
			"a zero timeout would make every agent handshake fail at once")
		assert.Equal(t, DefaultAPITimeout, cfg.APITimeout)
	})

	for _, c := range []struct {
		text string
		want time.Duration
	}{
		// A bare number is the seconds count this key took before it had units.
		{"600", 10 * time.Minute},
		{"90s", 90 * time.Second},
		{"10m", 10 * time.Minute},
		{"2h", 2 * time.Hour},
		{"1d", 24 * time.Hour},
	} {
		t.Run("flag "+c.text, func(t *testing.T) {
			cfg, err := Load([]string{"--agent-startup-timeout", c.text})
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.AgentStartupTimeout)
		})

		t.Run("config file "+c.text, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.yaml")
			require.NoError(t, os.WriteFile(path, []byte("agent_startup_timeout: "+c.text+"\n"), 0o644))
			cfg, err := Load([]string{"--config", path})
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.AgentStartupTimeout)
		})

		t.Run("env "+c.text, func(t *testing.T) {
			t.Setenv("LEAPMUX_WORKER_AGENT_STARTUP_TIMEOUT", c.text)
			cfg, err := Load(nil)
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.AgentStartupTimeout)
		})
	}

	t.Run("rejects a value that is not a duration", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "worker.yaml")
		require.NoError(t, os.WriteFile(path, []byte("api_timeout: 30x\n"), 0o644))
		_, err := Load([]string{"--config", path})
		require.Error(t, err, "a typed unit must fail at startup, not read as zero")
	})

	t.Run("rejects a value past the representable range", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "worker.yaml")
		require.NoError(t, os.WriteFile(path, []byte("api_timeout: 18446744075\n"), 0o644))
		_, err := Load([]string{"--config", path})
		require.Error(t, err, "an out-of-range value must fail rather than wrap")
	})
}

func TestLoadRejectsPositionalArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"bare help word", []string{"help"}},
		{"trailing positional after flag", []string{"--name", "w1", "garbage"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(tc.args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unexpected argument")
		})
	}
}

func TestWorkerHelpGroupsOptions(t *testing.T) {
	output := flagsHelp(t, LoadOptions{})

	sections := []string{
		"\nCommon options:\n",
		"\nWorker options:\n",
		"\nTimeout and limit options:\n",
		"\nSQLite database options:\n",
	}
	for _, section := range sections {
		require.Contains(t, output, section)
	}
	for i := 1; i < len(sections); i++ {
		assert.Less(t, strings.Index(output, sections[i-1]), strings.Index(output, sections[i]))
	}
	assert.Contains(t, output, "\nCommon options:\n      --config string")
	// Pinning a specific lead flag would make adding a new option in front of
	// it a noisy churn. Assert that the section header is followed by *some*
	// flag instead.
	assert.Contains(t, output, "\nWorker options:\n      --")
	assert.Contains(t, output, "\nTimeout and limit options:\n      --")
	assert.Contains(t, output, "\nSQLite database options:\n      --")

	// Then pin each flag to its SECTION, which "the output contains this flag
	// somewhere" does not. A flag whose workerFlagGroups entry is dropped or
	// mistyped still prints -- the help lists a flag of no group first, under
	// no header -- so a bare Contains passes while `leapmux worker run --help`
	// groups the flag under the wrong header. Reading the section back is
	// lead-flag independent, so it survives a new option ahead of any of
	// these.
	for flagLine, section := range map[string]string{
		"--config string":                  "Common options",
		"--data-dir string":                "Worker options",
		"--name string":                    "Worker options",
		"--agent-startup-timeout duration": "Timeout and limit options",
		"--agent-startup-concurrency int":  "Timeout and limit options",
		"--api-timeout duration":           "Timeout and limit options",
		"--db-cache-size int":              "SQLite database options",
	} {
		assert.Equal(t, section, helpSectionOf(t, output, flagLine), "flag %q is in the wrong help section", flagLine)
	}
	assert.NotContains(t, output, "--hub ", "the Hub URL belongs to `leapmux worker register`")
	assert.NotContains(t, output, "--registration-key", "the key belongs to `leapmux worker register`")
}

// A command that selects only the data directory shows and accepts only that
// flag, while the config file and the environment still reach every key.
func TestLoadWithCLIFlagSubset(t *testing.T) {
	opts := LoadOptions{CLIFlags: []string{"data-dir"}}

	t.Run("help shows only the selected flags", func(t *testing.T) {
		output := flagsHelp(t, opts)
		assert.Contains(t, output, "--config string")
		assert.Contains(t, output, "--data-dir string")
		for _, absent := range []string{"--name ", "--log-level ", "--db-max-conns ", "--agent-startup-timeout ", "--version"} {
			assert.NotContains(t, output, absent)
		}
		assert.NotContains(t, output, "Timeout and limit options", "an empty section prints no header")
	})

	t.Run("a flag outside the subset is rejected", func(t *testing.T) {
		_, err := LoadWithOptions([]string{"--log-level", "debug"}, opts)
		require.ErrorContains(t, err, "unknown flag: --log-level")
	})

	t.Run("the selected flag still sets its key", func(t *testing.T) {
		dataDir := t.TempDir()
		cfg, err := LoadWithOptions([]string{"--data-dir", dataDir}, opts)
		require.NoError(t, err)
		assert.Equal(t, dataDir, cfg.DataDir)
	})

	t.Run("the config file and the environment still reach every key", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "worker.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte("log_level: warn\n"), 0o644))
		t.Setenv("LEAPMUX_WORKER_DB_MAX_CONNS", "7")
		cfg, err := LoadWithOptions([]string{"--config", configPath}, opts)
		require.NoError(t, err)
		assert.Equal(t, "warn", cfg.LogLevel)
		assert.Equal(t, 7, cfg.DBMaxConns)
	})

	t.Run("an empty subset keeps config", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "worker.yaml")
		_, err := LoadWithOptions([]string{"--config", configPath}, LoadOptions{CLIFlags: []string{}})
		require.NoError(t, err)
		_, err = LoadWithOptions([]string{"--data-dir", t.TempDir()}, LoadOptions{CLIFlags: []string{}})
		require.ErrorContains(t, err, "unknown flag: --data-dir")
	})

	t.Run("no subset selects every worker flag", func(t *testing.T) {
		output := flagsHelp(t, LoadOptions{})
		assert.Contains(t, output, "--log-level string")
	})
}

// helpSectionOf reports the section header a flag line appears under: the last
// header above it. A header is a line that starts at column 0 and ends in a
// colon, which in this output is only the section headings -- the usage line
// carries no trailing colon, the description ends in a period, and every flag
// and usage line is indented.
func helpSectionOf(t *testing.T, output, flagLine string) string {
	t.Helper()
	idx := strings.Index(output, flagLine)
	require.GreaterOrEqual(t, idx, 0, "flag %q is missing from the help output entirely", flagLine)
	section := ""
	for _, line := range strings.Split(output[:idx], "\n") {
		if line != "" && !strings.HasPrefix(line, " ") && strings.HasSuffix(line, ":") {
			section = strings.TrimSuffix(line, ":")
		}
	}
	return section
}

func TestValidate(t *testing.T) {
	t.Run("invalid encryption mode leaves no data directory", func(t *testing.T) {
		for _, mode := range []string{"classic", "post-quantm", " "} {
			dataDir := filepath.Join(t.TempDir(), "not-created")
			cfg := &Config{DataDir: dataDir, EncryptionMode: mode}
			assert.ErrorContains(t, cfg.Validate(), "encryption mode")
			assert.NoDirExists(t, dataDir)
		}
	})

	t.Run("valid config creates data dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		dataDir := filepath.Join(tmpDir, "data")

		cfg := &Config{DataDir: dataDir}
		require.NoError(t, cfg.Validate())

		info, err := os.Stat(dataDir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
	})

	t.Run("an empty name defaults to the hostname", func(t *testing.T) {
		hostname, err := os.Hostname()
		require.NoError(t, err)
		cfg := &Config{DataDir: t.TempDir()}
		require.NoError(t, cfg.Validate())
		assert.Equal(t, hostname, cfg.Name)
	})

	t.Run("max_message_size zero is allowed", func(t *testing.T) {
		cfg := &Config{DataDir: t.TempDir(), MaxMessageSize: 0}
		require.NoError(t, cfg.Validate())
	})

	t.Run("max_message_size below floor is rejected", func(t *testing.T) {
		cfg := &Config{DataDir: t.TempDir(), MaxMessageSize: 1}
		assert.Error(t, cfg.Validate())
	})

	t.Run("max_message_size above ceiling is rejected", func(t *testing.T) {
		cfg := &Config{DataDir: t.TempDir(), MaxMessageSize: contracts.MaxConfigurableMessageSize + 1}
		assert.Error(t, cfg.Validate())
	})
}

func TestPaths(t *testing.T) {
	cfg := &Config{DataDir: "/test/dir"}
	assert.Equal(t, filepath.Join("/test/dir", "worker.db"), cfg.DBPath())
	assert.Equal(t, filepath.Join("/test/dir", "credentials.json"), cfg.StatePath())
}

// TestAgentStartupConcurrency covers the knob that caps concurrent agent
// startups, from every source the loader supports.
//
// Zero is load-bearing and is asserted here rather than resolved: the default
// follows this machine's core count, so it is resolved by
// agent.ResolveStartupConcurrency at the point of use. A Load that "helpfully"
// substituted a number would freeze that decision into the config and break the
// entry points that pass the value straight through.
func TestAgentStartupConcurrency(t *testing.T) {
	t.Run("unset stays zero so the consumer resolves the default", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, 0, cfg.AgentStartupConcurrency)
	})

	t.Run("flag", func(t *testing.T) {
		cfg, err := Load([]string{"--agent-startup-concurrency", "7"})
		require.NoError(t, err)
		assert.Equal(t, 7, cfg.AgentStartupConcurrency)
	})

	t.Run("config file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "worker.yaml")
		require.NoError(t, os.WriteFile(path, []byte("agent_startup_concurrency: 3\n"), 0o644))
		cfg, err := Load([]string{"--config", path})
		require.NoError(t, err)
		assert.Equal(t, 3, cfg.AgentStartupConcurrency)
	})

	t.Run("env", func(t *testing.T) {
		t.Setenv("LEAPMUX_WORKER_AGENT_STARTUP_CONCURRENCY", "5")
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Equal(t, 5, cfg.AgentStartupConcurrency)
	})

	t.Run("flag beats config file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "worker.yaml")
		require.NoError(t, os.WriteFile(path, []byte("agent_startup_concurrency: 3\n"), 0o644))
		cfg, err := Load([]string{"--config", path, "--agent-startup-concurrency", "9"})
		require.NoError(t, err)
		assert.Equal(t, 9, cfg.AgentStartupConcurrency)
	})

	t.Run("a negative value loads and is resolved downstream", func(t *testing.T) {
		cfg, err := Load([]string{"--agent-startup-concurrency", "-2"})
		require.NoError(t, err)
		assert.Equal(t, -2, cfg.AgentStartupConcurrency,
			"Load does not clamp; agent.ResolveStartupConcurrency turns any non-positive value into the default")
	})
}

// TestAgentStartupConcurrencyHelpDerivesTheDefault pins that the flag's help
// text reads the constant rather than restating it.
//
// The number appears in the help output a user reads, so a hand-written literal
// makes `leapmux worker --help` lie the day the default changes -- silently, and
// with nothing that fails.
func TestAgentStartupConcurrencyHelpDerivesTheDefault(t *testing.T) {
	output := flagsHelp(t, LoadOptions{})
	assert.Contains(t, output, "0 = "+strconv.Itoa(DefaultMaxStartupConcurrency),
		"the flag help must derive the default from DefaultMaxStartupConcurrency")
	assert.Contains(t, output, "per channel (0 = "+strconv.Itoa(contracts.DefaultMaxIncompleteChunked)+")",
		"the flag help must derive the chunk cap from contracts.DefaultMaxIncompleteChunked")
}

// TestResolveStartupConcurrency covers the rule the two help strings describe.
func TestResolveStartupConcurrency(t *testing.T) {
	t.Run("a positive value is honored", func(t *testing.T) {
		assert.Equal(t, 1, ResolveStartupConcurrency(1))
		assert.Equal(t, 3, ResolveStartupConcurrency(3))
		assert.Equal(t, 64, ResolveStartupConcurrency(64), "a value above the default cap is still honored")
	})

	t.Run("a non-positive value selects the default", func(t *testing.T) {
		want := min(runtime.GOMAXPROCS(0), DefaultMaxStartupConcurrency)
		assert.Equal(t, want, ResolveStartupConcurrency(0))
		assert.Equal(t, want, ResolveStartupConcurrency(-3))
		assert.GreaterOrEqual(t, want, 1, "the default must always admit at least one startup")
		assert.LessOrEqual(t, want, DefaultMaxStartupConcurrency, "the default never exceeds the cap")
	})

	t.Run("the default follows the CPU budget, not the core count", func(t *testing.T) {
		// Not parallel: GOMAXPROCS is process-global state. NumCPU reports the
		// affinity mask and a cgroup CPU quota does not change it, so a container
		// limited to half a core on a 32-core host still reports 32 -- and the
		// "a two-core container must not run four handshakes" promise would never
		// apply there. Both answers agree on a normal laptop, so only lowering
		// GOMAXPROCS tells them apart.
		prev := runtime.GOMAXPROCS(1)
		t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
		assert.Equal(t, 1, ResolveStartupConcurrency(0))
	})
}

// flagsHelp prints the help of a command whose flags NewFlags(opts)
// registers, as the help of a Worker command prints them.
func flagsHelp(t *testing.T, opts LoadOptions) string {
	t.Helper()
	return clitest.FlagsHelp(t, NewFlags(opts).Register)
}

// The defaults follow XDG_CONFIG_HOME and XDG_DATA_HOME when they hold an
// absolute path, as the hub's defaults do, and ignore a relative one.
func TestLoadDefaultsFollowTheXDGBaseDirectories(t *testing.T) {
	t.Run("absolute paths move the config file and the data directory", func(t *testing.T) {
		xdg := t.TempDir()
		configDir := filepath.Join(xdg, "config", "leapmux", "worker")
		require.NoError(t, os.MkdirAll(configDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "worker.yaml"), []byte("log_level: debug\n"), 0o600))
		environment := internalconfig.EnvironmentLayers{{
			"XDG_CONFIG_HOME=" + filepath.Join(xdg, "config"),
			"XDG_DATA_HOME=" + filepath.Join(xdg, "data"),
		}}
		cfg, err := LoadWithOptions(nil, LoadOptions{Environment: environment})
		require.NoError(t, err)
		assert.Equal(t, "debug", cfg.LogLevel, "the config file comes from XDG_CONFIG_HOME")
		assert.Equal(t, filepath.Join(xdg, "data", "leapmux", "worker"), cfg.DataDir)

		fs := pflag.NewFlagSet("worker", pflag.ContinueOnError)
		NewFlags(LoadOptions{Environment: environment}).Register(fs)
		assert.Equal(t, filepath.Join(xdg, "config", "leapmux", "worker", "worker.yaml"), fs.Lookup("config").DefValue)
		assert.Equal(t, filepath.Join(xdg, "data", "leapmux", "worker"), fs.Lookup("data-dir").DefValue)
	})
	t.Run("relative paths are ignored", func(t *testing.T) {
		fs := pflag.NewFlagSet("worker", pflag.ContinueOnError)
		NewFlags(LoadOptions{Environment: internalconfig.EnvironmentLayers{{"XDG_CONFIG_HOME=config", "XDG_DATA_HOME=data"}}}).Register(fs)
		assert.Equal(t, "~/.config/leapmux/worker/worker.yaml", fs.Lookup("config").DefValue)
		assert.Equal(t, "~/.local/share/leapmux/worker", fs.Lookup("data-dir").DefValue)
	})
}
