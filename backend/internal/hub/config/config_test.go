package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/internal/cli/clitest"
	internalconfig "github.com/leapmux/leapmux/internal/config"
	"github.com/leapmux/leapmux/internal/util/memlimit"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadWithOptionsAppliesEnvironmentListsByNormalizedLayer(t *testing.T) {
	cfg, err := LoadWithOptions(nil, LoadOptions{Environment: internalconfig.EnvironmentLayers{
		{"LEAPMUX_HUB_LISTEN=:4001"},
		{"LEAPMUX_HUB_listen=:4002,:4003"},
		{"LEAPMUX_HUB_LISTEN=:4004"},
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{":4004"}, cfg.Listen)
}

func unsetAmbientEnvPrefix(t *testing.T, prefix string) {
	t.Helper()
	// testing.T.Setenv cannot represent an absent variable. An empty value still
	// overrides defaults and configuration files.
	for _, entry := range os.Environ() {
		key, value, found := strings.Cut(entry, "=")
		if !found || !strings.HasPrefix(key, prefix) {
			continue
		}
		require.NoError(t, os.Unsetenv(key))
		t.Cleanup(func() {
			require.NoError(t, os.Setenv(key, value))
		})
	}
}

func TestLoad(t *testing.T) {
	// The defaults lie in the home directory only without the XDG base
	// directories of the machine.
	testutil.ClearXDGBaseDirectories(t)
	unsetAmbientEnvPrefix(t, "LEAPMUX_HUB_")
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	wantDataDir := filepath.Join(home, ".local", "share", "leapmux", "hub")
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(localAppData) {
			wantDataDir = filepath.Join(localAppData, "leapmux", "data", "hub")
		}
	}

	t.Run("defaults only", func(t *testing.T) {
		cfg, err := Load(nil)
		require.NoError(t, err)
		assert.Empty(t, cfg.Listen, "the flag default is empty; the platform default is applied at bind time")
		entries, err := cfg.ListenEntries()
		require.NoError(t, err)
		assert.Equal(t, []string{":4327"}, tcpOf(t, entries))
		assert.NotEmpty(t, localOf(t, entries))
		assert.Equal(t, wantDataDir, cfg.DataDir)
		assert.Equal(t, "", cfg.DevFrontend)
		assert.Equal(t, sqlitedb.DefaultMaxConns, cfg.SQLiteDBConfig().MaxConns)
		assert.Equal(t, "info", cfg.LogLevel)
	})

	t.Run("config file overrides defaults", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "hub.yaml")
		yamlContent := `listen: [":9999"]
storage:
  sqlite:
    max_conns: 16
log_level: "debug"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, []string{":9999"}, cfg.Listen)
		assert.Equal(t, 16, cfg.SQLiteDBConfig().MaxConns)
		assert.Equal(t, "debug", cfg.LogLevel)
		// A config file without data_dir keeps the default data directory: the
		// location of the configuration does not move the data.
		assert.Equal(t, wantDataDir, cfg.DataDir)
	})

	t.Run("env vars override config file", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "hub.yaml")
		yamlContent := `listen: [":9999"]
log_level: "debug"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		t.Setenv("LEAPMUX_HUB_LISTEN", ":7777")

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, []string{":7777"}, cfg.Listen)
		assert.Equal(t, "debug", cfg.LogLevel) // from config file
	})

	t.Run("CLI flags override env vars", func(t *testing.T) {
		t.Setenv("LEAPMUX_HUB_LISTEN", ":7777")

		cfg, err := Load([]string{"--listen", ":5555"})
		require.NoError(t, err)
		assert.Equal(t, []string{":5555"}, cfg.Listen)
	})

	// The root command alone prints the version: a loader takes no --version
	// of its own.
	t.Run("version flag is not a flag of the hub", func(t *testing.T) {
		_, err := Load([]string{"--version"})
		require.ErrorContains(t, err, "unknown flag: --version")
	})

	t.Run("missing config file silently ignored", func(t *testing.T) {
		cfg, err := Load([]string{"--config", "/nonexistent/hub.yaml"})
		require.NoError(t, err)
		assert.Empty(t, cfg.Listen, "the flag default is empty; the platform default is applied at bind time")
	})

	t.Run("invalid YAML returns error", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "hub.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte("invalid: [yaml: broken"), 0o644))

		_, err := Load([]string{"--config", configPath})
		assert.Error(t, err)
	})

	t.Run("custom config file with custom data dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		dataDir := filepath.Join(tmpDir, "mydata")
		configPath := filepath.Join(tmpDir, "hub.yaml")
		// YAML single quotes are literal — no backslash escape processing,
		// which matters on Windows where dataDir looks like `C:\Users\...`.
		yamlContent := "data_dir: '" + dataDir + "'\n"
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, dataDir, cfg.DataDir)
	})

	t.Run("relative data dir resolved against config file dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "hub.yaml")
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

// An empty data_dir selects the default data directory, as an absent one does.
// A blank YAML value, or an environment variable that a template leaves empty,
// must not move the database and the encryption key into the configuration
// directory.
func TestLoadTreatsAnEmptyDataDirAsTheDefault(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		// yaml is the content of the config file, if not empty.
		yaml string
		env  internalconfig.EnvironmentInput
		args []string
	}{
		{name: "an empty environment variable", env: internalconfig.EnvironmentInput{"LEAPMUX_HUB_DATA_DIR="}},
		{name: "a YAML null", yaml: "data_dir:\n"},
		{name: "an empty YAML string", yaml: "data_dir: \"\"\n"},
		{name: "an empty flag", args: []string{"--data-dir="}},
	} {
		for _, mode := range []struct {
			name string
			opts LoadOptions
			want string
		}{
			{name: "hub", want: filepath.Join(home, ".local", "share", "leapmux", "hub")},
			{
				name: "solo",
				opts: LoadOptions{DefaultDataDir: "~/.local/share/leapmux/solo"},
				want: filepath.Join(home, ".local", "share", "leapmux", "solo"),
			},
		} {
			t.Run(tc.name+" for "+mode.name, func(t *testing.T) {
				args := tc.args
				opts := mode.opts
				opts.DefaultConfigFile = filepath.Join(t.TempDir(), "absent.yaml")
				if tc.yaml != "" {
					configPath := filepath.Join(t.TempDir(), "hub.yaml")
					require.NoError(t, os.WriteFile(configPath, []byte(tc.yaml), 0o600))
					args = append([]string{"--config", configPath}, args...)
				}
				env := tc.env
				if env == nil {
					env = internalconfig.EnvironmentInput{}
				}
				opts.Environment = internalconfig.EnvironmentLayers{env}
				cfg, err := LoadWithOptions(args, opts)
				require.NoError(t, err)
				assert.Equal(t, mode.want, cfg.DataDir)

				fs := pflag.NewFlagSet("hub", pflag.ContinueOnError)
				flags := NewFlags(opts)
				flags.Register(fs)
				require.NoError(t, fs.Parse(args))
				selected, err := flags.SelectDataDirectory(fs)
				require.NoError(t, err)
				assert.Equal(t, mode.want, selected)
			})
		}
	}
}

func TestLoadWithOptions(t *testing.T) {
	// The defaults lie in the home directory only without the XDG base
	// directories of the machine.
	testutil.ClearXDGBaseDirectories(t)
	home, err := os.UserHomeDir()
	require.NoError(t, err)

	unsetAmbientEnvPrefix(t, "LEAPMUX_HUB_")
	t.Run("custom DefaultListen applied", func(t *testing.T) {
		cfg, err := LoadWithOptions(nil, LoadOptions{
			DefaultListen: "127.0.0.1:4327",
		})
		require.NoError(t, err)
		assert.Empty(t, cfg.Listen, "DefaultListen sets the launcher's TCP default, not the flag value")
		entries, err := cfg.ListenEntries()
		require.NoError(t, err)
		assert.Equal(t, []string{"127.0.0.1:4327"}, tcpOf(t, entries))
	})

	t.Run("SoloMode set on output", func(t *testing.T) {
		cfg, err := LoadWithOptions(nil, LoadOptions{
			SoloMode: true,
		})
		require.NoError(t, err)
		assert.True(t, cfg.SoloMode)
	})

	t.Run("SoloMode false by default", func(t *testing.T) {
		cfg, err := LoadWithOptions(nil, LoadOptions{})
		require.NoError(t, err)
		assert.False(t, cfg.SoloMode)
	})

	t.Run("CLIFlags restriction rejects unlisted flags", func(t *testing.T) {
		_, err := LoadWithOptions([]string{"--dev-frontend"}, LoadOptions{
			CLIFlags: []string{"listen", "data-dir", "log-level"},
		})
		assert.Error(t, err)
	})

	t.Run("CLIFlags restriction allows listed flags", func(t *testing.T) {
		cfg, err := LoadWithOptions([]string{"--listen", ":9999"}, LoadOptions{
			CLIFlags: []string{"listen", "data-dir", "log-level"},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{":9999"}, cfg.Listen)
	})

	t.Run("config file values for all fields work with CLIFlags restriction", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "solo.yaml")
		yamlContent := `dev_frontend: "http://localhost:5173"
encryption_key_path: "/tmp/leapmux-enc.key"
`
		require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o644))

		cfg, err := LoadWithOptions([]string{"--config", configPath}, LoadOptions{
			CLIFlags: []string{"listen", "data-dir", "log-level"},
		})
		require.NoError(t, err)
		// A config-file field that is NOT in CLIFlags is still loaded: the
		// restriction narrows which CLI flags are registered, not which config keys
		// are read.
		assert.Equal(t, "http://localhost:5173", cfg.DevFrontend)
		assert.Equal(t, "/tmp/leapmux-enc.key", cfg.EncryptionKeyPath)
	})

	t.Run("custom DefaultDataDir is the default data dir", func(t *testing.T) {
		cfg, err := LoadWithOptions(nil, LoadOptions{
			DefaultConfigFile: filepath.Join(t.TempDir(), "absent.yaml"),
			DefaultDataDir:    "~/.local/share/leapmux/solo",
		})
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux", "solo"), cfg.DataDir)
	})

	// The directory of the config file is the base whether the file exists or
	// not, so creating the file cannot move the data directory.
	t.Run("a relative data dir resolves against the directory of a missing config file", func(t *testing.T) {
		dir := t.TempDir()
		cfg, err := LoadWithOptions([]string{"--data-dir", "relative"}, LoadOptions{
			DefaultConfigFile: filepath.Join(dir, "absent.yaml"),
		})
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "relative"), cfg.DataDir)
	})

	t.Run("the defaults follow XDG_CONFIG_HOME and XDG_DATA_HOME", func(t *testing.T) {
		xdg := t.TempDir()
		configDir := filepath.Join(xdg, "config", "leapmux", "hub")
		require.NoError(t, os.MkdirAll(configDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(configDir, "hub.yaml"), []byte("log_level: debug\n"), 0o600))
		cfg, err := LoadWithOptions(nil, LoadOptions{Environment: internalconfig.EnvironmentLayers{{
			"XDG_CONFIG_HOME=" + filepath.Join(xdg, "config"),
			"XDG_DATA_HOME=" + filepath.Join(xdg, "data"),
		}}})
		require.NoError(t, err)
		assert.Equal(t, "debug", cfg.LogLevel, "the config file comes from XDG_CONFIG_HOME")
		assert.Equal(t, filepath.Join(xdg, "data", "leapmux", "hub"), cfg.DataDir)
	})

	t.Run("the help of --data-dir states the default with ~", func(t *testing.T) {
		fs := pflag.NewFlagSet("hub", pflag.ContinueOnError)
		NewFlags(LoadOptions{DefaultDataDir: "~/.local/share/leapmux/dev"}).Register(fs)
		assert.Equal(t, "~/.local/share/leapmux/dev", fs.Lookup("data-dir").DefValue)
		fs = pflag.NewFlagSet("hub", pflag.ContinueOnError)
		NewFlags(LoadOptions{}).Register(fs)
		assert.Equal(t, DefaultHubDataDirHelp(), fs.Lookup("data-dir").DefValue)
		if runtime.GOOS == "windows" {
			if localAppData := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(localAppData) {
				wantWin := filepath.Join(localAppData, "leapmux", "data", "hub")
				assert.Equal(t, wantWin, DefaultHubDataDirHelp())
				assert.Equal(t, wantWin, DefaultHubDataDir())
			}
			// Without LOCALAPPDATA, Windows falls back to the home-relative XDG default.
			t.Setenv("LOCALAPPDATA", "")
		}
		assert.Equal(t, "~/.local/share/leapmux/hub", DefaultHubDataDirHelp())
		assert.Equal(t, filepath.Join(home, ".local", "share", "leapmux", "hub"), DefaultHubDataDir())

		xdg := t.TempDir()
		t.Setenv("XDG_DATA_HOME", xdg)
		assert.Equal(t, filepath.Join(xdg, "leapmux", "hub"), DefaultHubDataDirHelp(), "XDG_DATA_HOME moves the default")
	})

	t.Run("ExtraFlags register, default, and group under their Category", func(t *testing.T) {
		extras := []ExtraFlagDef{
			IntExtraFlag("max-incomplete-chunked", "max_incomplete_chunked", "Timeout and limit options", "maximum in-flight chunked sequences", 0),
			StringExtraFlag("encryption-mode", "encryption_mode", "", "encryption mode", "post-quantum"),
			BoolExtraFlag("use-login-shell", "use_login_shell", "", "use the login shell", true),
		}
		cfg, err := LoadWithOptions([]string{"--max-incomplete-chunked", "8"}, LoadOptions{
			CLIFlags:   []string{"listen"},
			ExtraFlags: extras,
		})
		require.NoError(t, err)
		assert.Equal(t, 8, cfg.Extras["max_incomplete_chunked"])
		assert.Equal(t, 8, cfg.ExtraInt("max_incomplete_chunked", 0))
		// An unset extra still lands in Extras at its declared typed default.
		assert.Equal(t, "post-quantum", cfg.Extras["encryption_mode"])
		assert.Equal(t, "post-quantum", cfg.ExtraString("encryption_mode", ""))
		assert.Equal(t, true, cfg.Extras["use_login_shell"])
		assert.True(t, cfg.ExtraBool("use_login_shell", false))

		// CLIFlags lists only "listen", so parsing -max-incomplete-chunked at all
		// is the assertion that extras bypass the allowlist: that list names the
		// subset of the HUB's own flags a launcher exposes, and an extra is by
		// definition not in it.
		//
		// The help output is where the Category actually lands (usageCategories),
		// so the grouping this subtest is named for is asserted rather than
		// assumed -- including the empty-Category default, which is the arm a
		// caller gets by omitting the field.
		output := flagsHelp(t, LoadOptions{
			CLIFlags:   []string{"listen"},
			ExtraFlags: extras,
		})
		server := strings.Index(output, "\nServer options:\n")
		timeouts := strings.Index(output, "\nTimeout and limit options:\n")
		require.Positive(t, server, "an extra's fallback category must open a section")
		require.Positive(t, timeouts, "an extra's declared category must open a section")
		require.Less(t, server, timeouts, "the help lists the groups in the order of their first flag")
		assert.Greater(t, strings.Index(output, "  --max-incomplete-chunked int"), timeouts,
			"an extra must be listed under the Category it declared, with its type")
		encryptionMode := strings.Index(output, "  --encryption-mode string")
		assert.Greater(t, encryptionMode, server)
		assert.Less(t, encryptionMode, timeouts,
			"an extra with no Category falls back to Server options")
		assert.Contains(t, output, "  --use-login-shell ", "a bool extra takes no value name")
		assert.NotContains(t, output, "--use-login-shell string")
	})

	t.Run("ExtraFlags read from the config file too", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "solo.yaml")
		require.NoError(t, os.WriteFile(configPath, []byte("max_incomplete_chunked: 16\n"), 0o644))

		cfg, err := LoadWithOptions([]string{"--config", configPath}, LoadOptions{
			CLIFlags: []string{"listen"},
			ExtraFlags: []ExtraFlagDef{
				IntExtraFlag("max-incomplete-chunked", "max_incomplete_chunked", "Timeout and limit options", "maximum in-flight chunked sequences", 0),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 16, cfg.Extras["max_incomplete_chunked"],
			"solo.yaml is the only config file solo reads; the embedded worker's cap must be settable there")
	})

	t.Run("malformed YAML extra values fail loudly", func(t *testing.T) {
		tmpDir := t.TempDir()
		badInt := filepath.Join(tmpDir, "bad-int.yaml")
		require.NoError(t, os.WriteFile(badInt, []byte("max_incomplete_chunked: lots\n"), 0o644))
		_, err := LoadWithOptions([]string{"--config", badInt}, LoadOptions{
			ExtraFlags: []ExtraFlagDef{
				IntExtraFlag("max-incomplete-chunked", "max_incomplete_chunked", "Timeout and limit options", "cap", 0),
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max_incomplete_chunked")

		badFloat := filepath.Join(tmpDir, "bad-float.yaml")
		require.NoError(t, os.WriteFile(badFloat, []byte("max_incomplete_chunked: 8.5\n"), 0o644))
		_, err = LoadWithOptions([]string{"--config", badFloat}, LoadOptions{
			ExtraFlags: []ExtraFlagDef{
				IntExtraFlag("max-incomplete-chunked", "max_incomplete_chunked", "Timeout and limit options", "cap", 0),
			},
		})
		require.Error(t, err)

		badBool := filepath.Join(tmpDir, "bad-bool.yaml")
		require.NoError(t, os.WriteFile(badBool, []byte("use_login_shell: sometimes\n"), 0o644))
		_, err = LoadWithOptions([]string{"--config", badBool}, LoadOptions{
			ExtraFlags: []ExtraFlagDef{
				BoolExtraFlag("use-login-shell", "use_login_shell", "", "use login shell", true),
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "use_login_shell")
	})

	t.Run("the hub does not define max-incomplete-chunked", func(t *testing.T) {
		// The Hub has no number of chunked messages to limit: it relays each chunk
		// and reassembles nothing, and it cannot see which message a chunk belongs
		// to. The Worker reassembles, so the flag is solo-only (worker-scoped);
		// re-adding it to allFlags would resurrect a dead hub knob.
		_, err := LoadWithOptions([]string{"--max-incomplete-chunked", "8"}, LoadOptions{})
		assert.Error(t, err, "the hub must not accept a flag it cannot act on")
	})

	// A bool extra takes the bare flag, as the same flag of `leapmux worker`
	// does.
	t.Run("a bool extra takes the bare flag", func(t *testing.T) {
		cfg, err := LoadWithOptions([]string{"--use-login-shell=false"}, LoadOptions{
			ExtraFlags: []ExtraFlagDef{BoolExtraFlag("use-login-shell", "use_login_shell", "", "use the login shell", true)},
		})
		require.NoError(t, err)
		assert.Equal(t, false, cfg.Extras["use_login_shell"])
		_, err = LoadWithOptions([]string{"--use-login-shell=sometimes"}, LoadOptions{
			ExtraFlags: []ExtraFlagDef{BoolExtraFlag("use-login-shell", "use_login_shell", "", "use the login shell", true)},
		})
		require.Error(t, err, "a bool extra refuses a value that is not a bool")
	})

	t.Run("DurationExtraFlag parses CLI flags, env vars, and YAML with internalconfig.ParseDuration", func(t *testing.T) {
		extras := []ExtraFlagDef{
			DurationExtraFlag("browser-idle-timeout", "browser_idle_timeout", "Browser options", "idle timeout", 15*time.Minute),
		}

		// Default value.
		cfg, err := LoadWithOptions(nil, LoadOptions{ExtraFlags: extras})
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, cfg.ExtraDuration("browser_idle_timeout", 0))

		// CLI flag with bare seconds and extended day unit.
		cfg, err = LoadWithOptions([]string{"--browser-idle-timeout", "900"}, LoadOptions{ExtraFlags: extras})
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, cfg.ExtraDuration("browser_idle_timeout", 0))

		cfg, err = LoadWithOptions([]string{"--browser-idle-timeout", "1d"}, LoadOptions{ExtraFlags: extras})
		require.NoError(t, err)
		assert.Equal(t, 24*time.Hour, cfg.ExtraDuration("browser_idle_timeout", 0))

		// YAML config file integer seconds and string duration.
		tmpDir := t.TempDir()
		yamlInt := filepath.Join(tmpDir, "int.yaml")
		require.NoError(t, os.WriteFile(yamlInt, []byte("browser_idle_timeout: 120\n"), 0o644))
		cfg, err = LoadWithOptions([]string{"--config", yamlInt}, LoadOptions{ExtraFlags: extras})
		require.NoError(t, err)
		assert.Equal(t, 2*time.Minute, cfg.ExtraDuration("browser_idle_timeout", 0))

		yamlBad := filepath.Join(tmpDir, "bad.yaml")
		require.NoError(t, os.WriteFile(yamlBad, []byte("browser_idle_timeout: soon\n"), 0o644))
		_, err = LoadWithOptions([]string{"--config", yamlBad}, LoadOptions{ExtraFlags: extras})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "browser_idle_timeout")

		// Invalid CLI flag fails at parse time.
		_, err = LoadWithOptions([]string{"--browser-idle-timeout", "soon"}, LoadOptions{ExtraFlags: extras})
		require.Error(t, err)
	})
}

func TestLoadRejectsPositionalArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"bare help word", []string{"help"}},
		{"trailing positional after flag", []string{"--listen", ":4327", "garbage"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(tc.args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unexpected argument")
		})
	}
}

func TestHubHelpGroupsStorageOptions(t *testing.T) {
	output := flagsHelp(t, LoadOptions{})

	sections := []string{
		"\nCommon options:\n",
		"\nServer options:\n",
		"\nStorage common options:\n",
		"\nSQLite storage options:\n",
		"\nPostgreSQL storage options:\n",
		"\nCockroachDB storage options:\n",
		"\nYugabyteDB storage options:\n",
		"\nMySQL storage options:\n",
		"\nTiDB storage options:\n",
	}
	for _, section := range sections {
		require.Contains(t, output, section)
	}
	for i := 1; i < len(sections); i++ {
		assert.Less(t, strings.Index(output, sections[i-1]), strings.Index(output, sections[i]))
	}
	assert.Contains(t, output, "\nStorage common options:\n      --storage-type string")
	assert.Contains(t, output, "\nSQLite storage options:\n      --storage-sqlite-path string")
	// pflag reads a back-quoted word in a usage string as the name of the
	// flag's value, so a quoted command in the text would replace it.
	assert.Contains(t, output, "\n      --listen string ", "the --listen usage must not rename its value")
}

func TestValidate(t *testing.T) {
	t.Run("empty data dir returns error", func(t *testing.T) {
		// MkdirAll("") fails with "no such file or directory"; documents the
		// requirement that DataDir is set before Validate is called.
		cfg := &Config{DataDir: ""}
		assert.Error(t, cfg.Validate())
	})

	t.Run("removed storage backends are unsupported", func(t *testing.T) {
		for _, storageType := range []StorageType{"mongodb", "dynamodb"} {
			cfg := &Config{
				Listen:  []string{":4327"},
				DataDir: t.TempDir(),
				Storage: StorageConfig{Type: storageType},
			}
			err := cfg.Validate()
			require.Error(t, err)
			assert.ErrorContains(t, err, "unsupported storage.type")
			assert.ErrorContains(t, err, validStorageTypes)
		}
	})

	t.Run("valid config creates data dir", func(t *testing.T) {
		tmpDir := t.TempDir()
		dataDir := filepath.Join(tmpDir, "data")

		cfg := &Config{Listen: []string{":4327"}, DataDir: dataDir}
		require.NoError(t, cfg.Validate())

		info, err := os.Stat(dataDir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
	})
}

func TestPaths(t *testing.T) {
	cfg := &Config{DataDir: "/test/dir"}
	assert.Equal(t, filepath.Join("/test/dir", "hub.db"), cfg.SQLiteDBPath(), "defaults to DataDir/hub.db")

	cfg.Storage.SQLite.Path = "/custom/path.db"
	assert.Equal(t, "/custom/path.db", cfg.SQLiteDBPath(), "uses explicit SQLite path")
}

// "Exactly one default, of a kind we can register" used to be a comment over a
// union of four pointers, enforced by nothing: a row that set none simply
// vanished from -help and from the defaults map with no compile or test signal.
// That is how prefixFlags came to drop int64Default silently.
func TestFlagDefRegistersEveryKindAndRefusesTheRest(t *testing.T) {
	t.Parallel()

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	for _, fd := range []flagDef{
		strFlag("s", "s", "c", "u", "x"),
		intFlag("i", "i", "c", "u", 1),
		int64Flag("i64", "i64", "c", "u", 2),
		boolFlag("b", "b", "c", "u", true),
	} {
		require.NotPanics(t, func() { fd.register(fs) }, "flag %q", fd.name)
		require.NotNil(t, fs.Lookup(fd.name), "flag %q must be registered", fd.name)
	}

	// The arm that makes the invariant real: an unregisterable kind is loud at
	// startup rather than a flag that quietly does not exist.
	assert.Panics(t, func() {
		flagDef{name: "bad", value: 1.5}.register(fs)
	}, "a default of an unsupported kind must not be skipped silently")
	assert.Panics(t, func() {
		flagDef{name: "none"}.register(fs)
	}, "a row with no default at all must not be skipped silently")
}

// TestDurationOptionsShareTheParser pins the property that made this one
// change rather than four: every duration key takes the same spellings. A key
// that a later change registers with fs.Int again would read "5m" as a parse
// error and "3600" as 3600 nanoseconds. The storage pool durations are the
// duration keys the hub still owns; the timeout keys moved to hub_settings.
func TestDurationOptionsShareTheParser(t *testing.T) {
	cfg, err := Load([]string{
		"--storage-postgres-conn-max-lifetime", "1d",
		"--storage-mysql-conn-max-idle-time", "30s",
	})
	require.NoError(t, err)
	assert.Equal(t, 24*time.Hour, cfg.Storage.Postgres.ConnMaxLifetime)
	assert.Equal(t, 30*time.Second, cfg.Storage.MySQL.ConnMaxIdleTime)
}

// A flag whose koanf key is nested must reach the config. Every storage flag is
// nested, and each one parsed, reported no error, and was then dropped: the
// provider handed koanf a flat "storage.postgres.dsn", which is a top-level key
// whose name contains dots, and Unmarshal walks the nested map instead.
func TestNestedFlagsReachTheConfig(t *testing.T) {
	cfg, err := Load([]string{
		"--storage-type", "postgres",
		"--storage-postgres-dsn", "postgres://example/db",
		"--storage-postgres-max-conns", "77",
		"--storage-sqlite-path", "/tmp/hub.db",
	})
	require.NoError(t, err)
	assert.Equal(t, StorageTypePostgres, cfg.Storage.Type)
	assert.Equal(t, "postgres://example/db", cfg.Storage.Postgres.DSN)
	assert.Equal(t, 77, cfg.Storage.Postgres.MaxConns)
	assert.Equal(t, "/tmp/hub.db", cfg.Storage.SQLite.Path)

	// A nested flag must still lose to nothing else: the default fills what the
	// command line left alone.
	assert.Equal(t, 5, cfg.Storage.Postgres.MinConns)
}

// The database pool durations keep their own meaning for zero -- leave the
// driver's own default alone -- so the timeout resolver must not touch them.
// The pool code tests for zero (`if cfg.ConnMaxLifetime > 0`), so filling one in
// here would silently start pinning a lifetime the operator never asked for.
func TestPoolDurationsKeepTheirOwnZero(t *testing.T) {
	cfg, err := Load([]string{
		"--storage-postgres-conn-max-lifetime", "0",
		"--storage-mysql-conn-max-idle-time", "0",
	})
	require.NoError(t, err)
	assert.Zero(t, cfg.Storage.Postgres.ConnMaxLifetime,
		"an explicit zero must reach the pool as zero, not as the default")
	assert.Zero(t, cfg.Storage.MySQL.ConnMaxIdleTime)

	// The flag default still applies when the operator sets nothing, so zero
	// only ever arrives because someone asked for it.
	unset, err := Load(nil)
	require.NoError(t, err)
	assert.Equal(t, time.Hour, unset.Storage.Postgres.ConnMaxLifetime)
	assert.Equal(t, 5*time.Minute, unset.Storage.MySQL.ConnMaxIdleTime)
}

// flagsHelp prints the help of a command whose flags NewFlags(opts)
// registers, as the help of a lifecycle command prints them.
func flagsHelp(t *testing.T, opts LoadOptions) string {
	t.Helper()
	return clitest.FlagsHelp(t, NewFlags(opts).Register)
}

func TestFlagsLoadRefusesUnregisteredFlagSet(t *testing.T) {
	t.Parallel()
	flags := NewFlags(LoadOptions{})
	fs := pflag.NewFlagSet("unregistered", pflag.ContinueOnError)
	_, err := flags.Load(fs)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Register")
}

func TestEncryptionKeyPathFlagAndPrecedence(t *testing.T) {
	testutil.ClearXDGBaseDirectories(t)
	unsetAmbientEnvPrefix(t, "LEAPMUX_HUB_")

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	yamlKey := filepath.Join(tmpDir, "yaml.key")
	envKey := filepath.Join(tmpDir, "env.key")
	cliKey := filepath.Join(tmpDir, "cli.key")
	configPath := filepath.Join(tmpDir, "hub.yaml")
	yamlContent := "data_dir: '" + dataDir + "'\nencryption_key_path: '" + yamlKey + "'\n"
	require.NoError(t, os.WriteFile(configPath, []byte(yamlContent), 0o600))

	t.Run("flag appears in default hub help", func(t *testing.T) {
		help := flagsHelp(t, LoadOptions{})
		assert.Contains(t, help, "--encryption-key-path")
	})

	t.Run("defaults to encryption.key inside data dir", func(t *testing.T) {
		cfg, err := Load([]string{"--config", filepath.Join(tmpDir, "missing.yaml"), "--data-dir", dataDir})
		require.NoError(t, err)
		assert.Empty(t, cfg.EncryptionKeyPath)
		assert.Equal(t, filepath.Join(dataDir, "encryption.key"), cfg.EncryptionKeyFilePath())
	})

	t.Run("config file sets encryption key path", func(t *testing.T) {
		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, yamlKey, cfg.EncryptionKeyPath)
		assert.Equal(t, yamlKey, cfg.EncryptionKeyFilePath())
	})

	t.Run("env var overrides config file", func(t *testing.T) {
		t.Setenv("LEAPMUX_HUB_ENCRYPTION_KEY_PATH", envKey)
		cfg, err := Load([]string{"--config", configPath})
		require.NoError(t, err)
		assert.Equal(t, envKey, cfg.EncryptionKeyPath)
		assert.Equal(t, envKey, cfg.EncryptionKeyFilePath())
	})

	t.Run("CLI flag overrides env var and config file", func(t *testing.T) {
		t.Setenv("LEAPMUX_HUB_ENCRYPTION_KEY_PATH", envKey)
		cfg, err := Load([]string{"--config", configPath, "--encryption-key-path", cliKey})
		require.NoError(t, err)
		assert.Equal(t, cliKey, cfg.EncryptionKeyPath)
		assert.Equal(t, cliKey, cfg.EncryptionKeyFilePath())
	})
}

// The comment on the *QueueMemoryShare constants and the documentation ("Memory for
// slow connections" in configuration-reference.md) state these shares and their
// total. A change of a share must update both.
func TestQueueMemoryBudgets_ShareTheBasisAsDocumented(t *testing.T) {
	t.Parallel()
	const gib = int64(1) << 30
	// 32 GiB is far from the maximum of each pool, and from the minimum of each pool
	// that has a share.
	basis := memlimit.Basis{Bytes: 32 * gib}
	total := int64(0)
	for _, tc := range []struct {
		budget QueueMemoryBudget
		name   string
		want   int64
	}{
		{ResolveRelayQueueMemoryBudget(0, basis), QueuePoolRelay, 3 * gib},
		{ResolveWorkerQueueMemoryBudget(0, basis), QueuePoolWorker, 2 * gib},
		{ResolveUserEventsQueueMemoryBudget(0, basis), QueuePoolUserEvents, 2 * gib},
		{ResolveRelayMediaQueueMemoryBudget(0, basis), QueuePoolRelayMedia, gib},
		{ResolveWorkerMediaQueueMemoryBudget(0, basis), QueuePoolWorkerMedia, 4 << 20},
	} {
		assert.Equal(t, tc.name, tc.budget.Name)
		assert.Equal(t, tc.want, tc.budget.Capacity, tc.name)
		total += tc.budget.Capacity
	}
	assert.Equal(t, basis.Bytes/4+4<<20, total, "the shares together are 25% of the basis")
}

// The minimums of the pools take more than 25% of a small basis.
func TestQueueMemoryBudgets_KeepEachPoolUsableOnASmallHub(t *testing.T) {
	t.Parallel()
	const mib = int64(1) << 20
	basis := memlimit.Basis{Bytes: 512 * mib}
	relayMedia := ResolveRelayMediaQueueMemoryBudget(0, basis)
	assert.Equal(t, 48*mib, ResolveRelayQueueMemoryBudget(0, basis).Capacity)
	assert.Equal(t, 32*mib, ResolveWorkerQueueMemoryBudget(0, basis).Capacity)
	assert.Equal(t, 32*mib, ResolveUserEventsQueueMemoryBudget(0, basis).Capacity/mib*mib)
	assert.Equal(t, 32*mib, relayMedia.Capacity)
	assert.Equal(t, 4*mib, ResolveWorkerMediaQueueMemoryBudget(0, basis).Capacity)

	// A lone slow viewer gets about half of its pool. A second picture of the
	// largest size must still fit.
	assert.GreaterOrEqual(t, relayMedia.Capacity/2, int64(2*channelwire.MaxStillPictureBytes))
}
