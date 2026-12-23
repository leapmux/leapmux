//go:build unix

package zcode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
)

// The Worker reads the configuration of a repository before it starts ZCode there. Git stores
// a symbolic link with any target, so a clone can point the file at a device that never ends.
// The Worker skips such a file, and it still reads the other configuration files.
func TestTheConfigurationOfARepositoryCannotHoldTheWorker(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"zcode.json", filepath.Join(".zcode", "config.json")} {
		for _, kind := range []string{"a FIFO", "a link to a FIFO", "a link to a device"} {
			t.Run(name+" is "+kind, func(t *testing.T) {
				t.Parallel()
				home, workingDir, storage := t.TempDir(), t.TempDir(), t.TempDir()
				agenttest.WriteFixtureFile(t, filepath.Join(append([]string{home}, zcodeCLIConfigRelPath...)...), `{"storage":{"dir":"`+storage+`"}}`)
				config := filepath.Join(workingDir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(config), 0o700))
				fifo := filepath.Join(t.TempDir(), "fifo")
				switch kind {
				case "a FIFO":
					fifo = config
				case "a link to a FIFO":
					require.NoError(t, os.Symlink(fifo, config))
				case "a link to a device":
					require.NoError(t, os.Symlink("/dev/null", config))
				}
				var root string
				var err error
				testutil.RequireNoFIFOWait(t, fifo, func() {
					root, err = zcodeImageOutputFileRoot(agent.StoredSessionQuery{HomeDir: home, WorkingDir: workingDir, Getenv: agenttest.FixtureEnv(nil)})
				})
				require.NoError(t, err)
				assert.Equal(t, filepath.Join(storage, "cli", "artifacts"), root, "the configuration of the user still counts")
			})
		}
	}
}

func TestNoFileOfZCodeHoldsTheWorker(t *testing.T) {
	t.Parallel()
	agentDirs := agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "zcode"}})
	for name, read := range map[string]struct {
		rel  []string
		call func(home, path string) error
	}{
		"the catalog":           {zcodeConfigRelPath, func(home, _ string) error { _, err := loadZCodeCatalog(home); return err }},
		"the providers":         {zcodeConfigRelPath, func(home, _ string) error { _, err := loadZCodeRegistryProviders(home); return err }},
		"the account selection": {zcodeDesktopSettingsRelPath, func(home, _ string) error { _, err := loadZCodeAccountSelection(home); return err }},
		"the coding plans":      {zcodeCodingPlanCacheRelPath, func(home, _ string) error { _, err := loadZCodeCodingPlanEntitlements(home); return err }},
		"the built-in providers": {[]string{"builtin.json"}, func(_, path string) error {
			_, _, err := loadZCodeBuiltinProviderFile(path)
			return err
		}},
		"the bundled providers": {[]string{"bundle.json"}, func(_, path string) error {
			_, _, err := privateBuiltinConfig(t.Context(), agentDirs, path)
			return err
		}},
		"the credential source": {[]string{zcodeCredentialSourceFile}, func(_, path string) error {
			_, err := zcodeReadOSSourceMarker(filepath.Join(filepath.Dir(path), "credentials.json"))
			return err
		}},
		"the credential secret": {[]string{"secret"}, func(_, path string) error { _, _, err := zcodeReadSecretFile(path, true); return err }},
		"the archive":           {[]string{"app.asar"}, func(_, path string) error { _, err := readZCodeAsarPackageVersion(path, 100); return err }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(append([]string{home}, read.rel...)...)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			var err error
			testutil.RequireNoFIFOWait(t, path, func() { err = read.call(home, path) })
			assert.ErrorIs(t, err, regularfile.ErrNotRegular)
		})
	}

	t.Run("the revision of the built-in providers", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "builtin.json")
		ok := true
		testutil.RequireNoFIFOWait(t, path, func() { _, _, ok = readZCodeBuiltinRevisionAndModTime(path) })
		assert.False(t, ok)
	})
}
