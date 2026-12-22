package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/pathutil"
)

// recoverHome gives the test a home directory of its own and returns its
// canonical path, so that the default config files and data directories of the
// three modes lie in it.
func recoverHome(t *testing.T) string {
	t.Helper()
	home := mustCanonicalDir(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	return home
}

// writeDefaultConfig writes the default config file of mode below home.
func writeDefaultConfig(t *testing.T, home, mode, content string) string {
	t.Helper()
	path := filepath.Join(home, "config", "leapmux", mode, mode+".yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// The default config file of the Hub selects the database that the Hub opens.
// Without --config, a recover command would open another one, and
// `create-admin` would report an account that the Hub does not know. The
// command refuses this and gives the exact command to run.
func TestRecoverRefusesWhenTheDefaultHubConfigSelectsAnotherDatabase(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         []string
	}{
		{"another server", "storage:\n  type: postgres\n  postgres:\n    dsn: postgres://leapmux:s3cret@db.example.com:5432/hubdata\n", []string{"PostgreSQL database hubdata on db.example.com:5432"}},
		{"another file", "storage:\n  sqlite:\n    path: <home>/elsewhere.db\n", []string{"SQLite database", "elsewhere.db"}},
		{"another data directory", "data_dir: <home>/srv/hub\n", []string{"SQLite database", filepath.Join("srv", "hub", "hub.db")}},
		{"another key file", "encryption_key_path: <home>/secrets/ring.key\n", []string{"key file", "ring.key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := recoverHome(t)
			configFile := writeDefaultConfig(t, home, "hub", strings.ReplaceAll(tc.config, "<home>", filepath.ToSlash(home)))

			for _, args := range [][]string{
				{"create-admin", "alice", "--password", "AdminPassword1!"},
				{"reset-password", "alice", "--password", "AdminPassword1!"},
				{"db", "path"},
				{"db", "version"},
				{"db", "migrate"},
				{"encryption-key", "rotate"},
				{"encryption-key", "reencrypt"},
			} {
				err := runRecover(t, args...)
				require.Error(t, err, args)
				failure := cli.FromError(err)
				assert.Equal(t, cli.CodeUsage, failure.Code, args)
				assert.Contains(t, failure.Message, configFile)
				for _, want := range tc.want {
					assert.Contains(t, failure.Message, want)
				}
				hints := strings.Join(failure.Hints, "\n")
				assert.Contains(t, hints, "--config")
				assert.Contains(t, hints, configFile)
				assert.NotContains(t, failure.Message+hints, "s3cret", "the message must not print the password of the DSN")
				assert.NotContains(t, failure.Message+hints, "AdminPassword1!", "the message must not print the password of the account")
			}
			assert.NoDirExists(t, filepath.Join(home, "data", "leapmux", "hub"), "a refusal must create nothing")
		})
	}
}

// The hint holds the command that the person typed, so that a copy of it does
// the same work on the correct database. It leaves the password out.
func TestRecoverHintRepeatsTheCommand(t *testing.T) {
	home := recoverHome(t)
	configFile := writeDefaultConfig(t, home, "hub", "data_dir: "+filepath.ToSlash(filepath.Join(home, "srv"))+"\n")

	err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--display-name", "Alice A")
	require.Error(t, err)
	assert.Contains(t, strings.Join(cli.FromError(err).Hints, "\n"),
		"leapmux recover create-admin alice --config "+configFile+" --display-name 'Alice A'")

	err = runRecover(t, "db", "migrate", "--to", "0", "--yes")
	require.Error(t, err)
	assert.Contains(t, strings.Join(cli.FromError(err).Hints, "\n"),
		"leapmux recover db migrate --config "+configFile+" --to 0 --yes")
}

// A config file that changes only other options selects the database that the
// command opens without --config, so it stops no command.
func TestRecoverAcceptsADefaultHubConfigWithTheSameDatabase(t *testing.T) {
	for name, content := range map[string]string{
		"listen":                   "listen:\n  - \"127.0.0.1:4327\"\n",
		"a listen that is invalid": "listen:\n  - \"not an address\"\n",
		"the type SQLite":          "storage:\n  type: sqlite\n  sqlite:\n    max_conns: 8\n",
		"the default directory":    "data_dir: <home>/data/leapmux/hub\n",
		"an empty file":            "",
	} {
		t.Run(name, func(t *testing.T) {
			home := recoverHome(t)
			writeDefaultConfig(t, home, "hub", strings.ReplaceAll(content, "<home>", filepath.ToSlash(home)))
			out, err := runRecoverOutput(t, "db", "path")
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(home, "data", "leapmux", "hub", "hub.db"), strings.TrimSpace(out))
			require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!"))
		})
	}
}

// Without a config file, the LEAPMUX_HUB_ variables of the shell alone can move
// the database of the Hub.
func TestRecoverRefusesWhenTheEnvironmentSelectsAnotherDatabase(t *testing.T) {
	t.Run("data directory", func(t *testing.T) {
		home := recoverHome(t)
		other := filepath.Join(home, "other")
		t.Setenv("LEAPMUX_HUB_DATA_DIR", other)
		err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!")
		require.Error(t, err)
		failure := cli.FromError(err)
		assert.Contains(t, failure.Message, "LEAPMUX_HUB_")
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "leapmux recover create-admin alice --data-dir "+other)
		require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", other),
			"the command of the hint must work")
	})
	t.Run("key file", func(t *testing.T) {
		home := recoverHome(t)
		t.Setenv("LEAPMUX_HUB_ENCRYPTION_KEY_PATH", filepath.Join(home, "ring.key"))
		err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!")
		require.Error(t, err)
		failure := cli.FromError(err)
		assert.Contains(t, failure.Message, "ring.key")
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "encryption_key_path")
	})
}

// --data-dir selects the instance. When it selects the default instance of a
// mode, the default config file of that mode decides which database the
// instance opens. A solo or dev instance keeps its Hub in hub/.
func TestRecoverRefusesWhenTheModeOfTheDataDirectorySelectsAnotherDatabase(t *testing.T) {
	for _, mode := range []string{"hub", "solo", "dev"} {
		t.Run(mode, func(t *testing.T) {
			home := recoverHome(t)
			dataDir := filepath.Join(home, "data", "leapmux", mode)
			if mode != "hub" {
				dataDir = filepath.Join(dataDir, "hub")
			}
			other := filepath.Join(home, "other.db")
			configFile := writeDefaultConfig(t, home, mode, "storage:\n  sqlite:\n    path: "+filepath.ToSlash(other)+"\n")

			err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dataDir)
			require.Error(t, err)
			failure := cli.FromError(err)
			assert.Contains(t, failure.Message, configFile)
			assert.Contains(t, strings.Join(failure.Hints, "\n"),
				"leapmux recover create-admin alice --config "+configFile+" --data-dir "+dataDir)
			assert.NoDirExists(t, dataDir)

			out, err := runRecoverOutput(t, "db", "path", "--config", configFile, "--data-dir", dataDir)
			require.NoError(t, err, "the options of the hint must select the database of the instance")
			assert.Equal(t, filepath.ToSlash(other), filepath.ToSlash(strings.TrimSpace(out)))
		})
	}
	t.Run("a moved solo instance", func(t *testing.T) {
		home := recoverHome(t)
		root := filepath.Join(home, "srv", "solo")
		writeDefaultConfig(t, home, "solo", "data_dir: "+filepath.ToSlash(root)+"\nencryption_key_path: "+filepath.ToSlash(filepath.Join(home, "ring.key"))+"\n")
		err := runRecover(t, "db", "path", "--data-dir", filepath.Join(root, "hub"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ring.key")
	})
	t.Run("the config file of another mode", func(t *testing.T) {
		home := recoverHome(t)
		writeDefaultConfig(t, home, "hub", "storage:\n  sqlite:\n    path: /srv/elsewhere.db\n")
		writeDefaultConfig(t, home, "dev", "storage: [broken\n")
		dataDir := filepath.Join(home, "data", "leapmux", "solo", "hub")
		require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dataDir))
	})
}

// The data directory of a solo or dev instance is not the one of its Hub, which
// keeps its files in hub/. The command would create a second database beside
// hub/ that no instance reads. So it refuses the directory, whatever option
// selects it, and gives the exact command.
func TestRecoverRefusesTheRootOfACombinedInstance(t *testing.T) {
	for _, mode := range []lifecycle.Role{lifecycle.RoleSolo, lifecycle.RoleDev} {
		t.Run(mode.String(), func(t *testing.T) {
			refuses := func(t *testing.T, root string, options, hint []string) {
				t.Helper()
				for _, args := range [][]string{
					{"create-admin", "alice", "--password", "AdminPassword1!"},
					{"reset-password", "alice", "--password", "AdminPassword1!"},
					{"db", "path"},
					{"db", "migrate"},
					{"encryption-key", "rotate"},
				} {
					err := runRecover(t, append(args, options...)...)
					require.Error(t, err, args)
					failure := cli.FromError(err)
					assert.Equal(t, cli.CodeUsage, failure.Code, args)
					assert.Contains(t, failure.Message, root)
					assert.Contains(t, failure.Message, mode.String()+" instance")
					hints := strings.Join(failure.Hints, "\n")
					assert.Contains(t, hints, strings.Join(hint, " "))
					assert.NotContains(t, failure.Message+hints, "AdminPassword1!", "the message must not print the password of the account")
				}
				assert.NoFileExists(t, filepath.Join(root, "hub.db"))
				assert.NoFileExists(t, filepath.Join(root, "encryption.key"))
			}

			t.Run("an instance that ran", func(t *testing.T) {
				root := filepath.Join(recoverHome(t), "srv", "instance")
				acquireInstanceDirectory(t, mode, root)
				hub := filepath.Join(root, "hub")
				refuses(t, root, []string{"--data-dir", root}, []string{"--data-dir", hub})
				require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", hub),
					"the command of the hint must work")
				assert.FileExists(t, filepath.Join(hub, "hub.db"))
			})
			t.Run("an instance that ran, selected by a config file", func(t *testing.T) {
				home := recoverHome(t)
				root := filepath.Join(home, "srv", "instance")
				acquireInstanceDirectory(t, mode, root)
				configFile := filepath.Join(home, "instance.yaml")
				require.NoError(t, os.WriteFile(configFile, []byte("data_dir: "+filepath.ToSlash(root)+"\n"), 0o600))
				hub := filepath.Join(root, "hub")
				// The message shows the directory as the config file spells it.
				refuses(t, filepath.ToSlash(root), []string{"--config", configFile}, []string{"--config", configFile, "--data-dir", hub})
				out, err := runRecoverOutput(t, "db", "path", "--config", configFile, "--data-dir", hub)
				require.NoError(t, err, "the options of the hint must select the database of the instance")
				assert.Equal(t, filepath.Join(hub, "hub.db"), strings.TrimSpace(out))
			})
			t.Run("the default directory of an instance that never ran", func(t *testing.T) {
				root := filepath.Join(recoverHome(t), "data", "leapmux", mode.String())
				refuses(t, root, []string{"--data-dir", root}, []string{"--data-dir", filepath.Join(root, "hub")})
				assert.NoDirExists(t, root, "a refusal must create nothing")
			})
			t.Run("the directory in the default config file", func(t *testing.T) {
				home := recoverHome(t)
				root := filepath.Join(home, "srv", "moved")
				writeDefaultConfig(t, home, mode.String(), "data_dir: "+filepath.ToSlash(root)+"\n")
				refuses(t, root, []string{"--data-dir", root}, []string{"--data-dir", filepath.Join(root, "hub")})
			})
		})
	}
}

// The data directory of a Worker holds no database of a Hub, so a command that
// creates one there would help no instance.
func TestRecoverRefusesTheDirectoryOfAWorker(t *testing.T) {
	home := recoverHome(t)
	direct := filepath.Join(home, "srv", "worker")
	acquireInstanceDirectory(t, lifecycle.RoleWorker, direct)
	root := filepath.Join(home, "srv", "solo")
	acquireInstanceDirectory(t, lifecycle.RoleSolo, root)

	for _, dir := range []string{direct, filepath.Join(root, "worker")} {
		err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dir)
		require.Error(t, err)
		failure := cli.FromError(err)
		assert.Equal(t, cli.CodeUsage, failure.Code)
		assert.Contains(t, failure.Message, dir)
		assert.Contains(t, failure.Message, "Worker")
		assert.Contains(t, strings.Join(failure.Hints, "\n"), "--data-dir")
		assert.NoFileExists(t, filepath.Join(dir, "hub.db"))
	}
}

// The directory of a Hub that ran, and a directory whose record says nothing,
// stay usable: a recover command must also work on a damaged instance.
func TestRecoverAcceptsTheDirectoryOfAHub(t *testing.T) {
	t.Run("a Hub that ran", func(t *testing.T) {
		dir := filepath.Join(recoverHome(t), "srv", "hub")
		acquireInstanceDirectory(t, lifecycle.RoleHub, dir)
		require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dir))
	})
	t.Run("a damaged ownership record", func(t *testing.T) {
		dir := filepath.Join(recoverHome(t), "srv", "hub")
		acquireInstanceDirectory(t, lifecycle.RoleHub, dir)
		require.NoError(t, os.WriteFile(lifecycle.PathsOf(mustCanonicalDir(t, dir)).OwnershipRecord, []byte("mode: [broken"), 0o600))
		require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dir))
	})
}

// acquireInstanceDirectory leaves dir as an instance of role leaves it when it
// stops: with the ownership records of the directory and of its components.
func acquireInstanceDirectory(t *testing.T, role lifecycle.Role, dir string) {
	t.Helper()
	canonical := mustCanonicalDir(t, dir)
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(role, canonical), role, canonical)
	require.NoError(t, err)
	require.NoError(t, lease.Close())
}

// A config file that LeapMux cannot read can select any database, so the
// command stops for the instance of that file.
func TestRecoverRefusesAnUnreadableDefaultConfig(t *testing.T) {
	home := recoverHome(t)
	configFile := writeDefaultConfig(t, home, "hub", "storage: [broken\n")
	err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!")
	require.Error(t, err)
	assert.Contains(t, err.Error(), configFile)
	assert.NoDirExists(t, filepath.Join(home, "data"))

	writeDefaultConfig(t, home, "solo", "storage: [broken\n")
	err = runRecover(t, "db", "path", "--data-dir", filepath.Join(home, "data", "leapmux", "solo", "hub"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "solo.yaml")
}

// create-admin says which database holds the account.
func TestCreateAdminReportsTheDatabase(t *testing.T) {
	home := recoverHome(t)
	database := filepath.Join(home, "data", "leapmux", "hub", "hub.db")
	out, err := runRecoverOutput(t, "create-admin", "alice", "--password", "AdminPassword1!")
	require.NoError(t, err)
	assert.Contains(t, out, `Created administrator "alice" (id: `)
	assert.Contains(t, out, "SQLite database "+database)

	other := filepath.Join(home, "other")
	out, err = runRecoverOutput(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", other, "--json")
	require.NoError(t, err)
	var envelope struct {
		Data struct {
			Database map[string]string `json:"database"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &envelope), out)
	assert.Equal(t, map[string]string{"type": "sqlite", "path": filepath.Join(other, "hub.db")}, envelope.Data.Database)
}

// A database with encrypted data needs its own key file. create-admin must
// not write a new one beside it, because the Hub would then refuse to start
// with a key that decrypts nothing.
func TestCreateAdminNeverReplacesAMissingKeyFile(t *testing.T) {
	t.Parallel()
	dir := setupTestDataDir(t)
	require.NoError(t, openTestStore(t, dir).Close())
	before := readBuiltInClientCiphertext(t, dir)
	keyPath := filepath.Join(dir, "encryption.key")
	require.NoError(t, os.Remove(keyPath))

	err := runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already contains encrypted data")
	assert.Contains(t, err.Error(), keyPath)
	assert.NoFileExists(t, keyPath)
	assert.Equal(t, before, readBuiltInClientCiphertext(t, dir))
	_, q := openTestDB(t, dir)
	_, err = q.GetUserByUsername(context.Background(), "alice")
	require.Error(t, err, "the refusal must create no account")

	fresh := filepath.Join(t.TempDir(), "hub")
	require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!", "--data-dir", fresh))
	_, err = keystore.LoadFromFile(filepath.Join(fresh, "encryption.key"))
	require.NoError(t, err, "a new Hub still gets its key file")
}

func TestRecoverComparesPathsNotSpellings(t *testing.T) {
	home := recoverHome(t)
	real := filepath.Join(home, "data", "leapmux", "hub")
	require.NoError(t, os.MkdirAll(real, 0o700))
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Skipf("this system creates no symlink: %v", err)
	}
	writeDefaultConfig(t, home, "hub", "data_dir: ~/alias\nencryption_key_path: "+filepath.ToSlash(filepath.Join(alias, "encryption.key"))+"\n")
	require.Equal(t, alias, pathutil.ExpandHome("~/alias", home))
	require.NoError(t, runRecover(t, "create-admin", "alice", "--password", "AdminPassword1!"))
}
