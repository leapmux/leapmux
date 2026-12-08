package devtools

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLinuxInstallationIdentityUsesAValidFallback(t *testing.T) {
	dir := t.TempDir()
	primary := filepath.Join(dir, "machine-id")
	fallback := filepath.Join(dir, "dbus-machine-id")
	want := "bd928058-8de9-481d-8a43-23dce66f28c3"
	require.NoError(t, os.WriteFile(fallback, []byte(want+"\n"), 0o600))
	for _, initial := range []string{"missing", "blank", "malformed"} {
		t.Run(initial, func(t *testing.T) {
			switch initial {
			case "blank":
				require.NoError(t, os.WriteFile(primary, []byte(" \n"), 0o600))
			case "malformed":
				require.NoError(t, os.WriteFile(primary, []byte("uninitialized\n"), 0o600))
			}
			id, err := readLinuxInstallationIdentity(primary, fallback)
			assert.NoError(t, err)
			assert.Equal(t, want, id)
		})
	}
	require.NoError(t, os.WriteFile(fallback, nil, 0o600))
	_, err := readLinuxInstallationIdentity(primary, fallback)
	assert.Error(t, err)
}

func TestContainerInstallationIdentityReadsTheDataRootOfTheAccount(t *testing.T) {
	want := "bd928058-8de9-481d-8a43-23dce66f28c3"
	noEnv := func(string) string { return "" }
	write := func(t *testing.T, root, content string, mode os.FileMode) {
		t.Helper()
		require.NoError(t, os.MkdirAll(root, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, ".setup-installation-id"), []byte(content), mode))
	}
	dataRoot := func(home string) string { return filepath.Join(home, ".local", "share", "leapmux") }

	t.Run("a valid identifier", func(t *testing.T) {
		home := t.TempDir()
		write(t, dataRoot(home), want+"\n", 0o600)
		id, err := readContainerInstallationIdentity(home, noEnv)
		require.NoError(t, err)
		assert.Equal(t, want, id)
	})
	t.Run("an identifier in the data root of XDG_DATA_HOME", func(t *testing.T) {
		xdg := t.TempDir()
		write(t, filepath.Join(xdg, "leapmux"), want+"\n", 0o600)
		id, err := readContainerInstallationIdentity(t.TempDir(), func(name string) string {
			if name == "XDG_DATA_HOME" {
				return xdg
			}
			return ""
		})
		require.NoError(t, err)
		assert.Equal(t, want, id)
	})
	t.Run("an invalid identifier", func(t *testing.T) {
		home := t.TempDir()
		write(t, dataRoot(home), "00000000-0000-0000-0000-000000000000\n", 0o600)
		_, err := readContainerInstallationIdentity(home, noEnv)
		assert.ErrorContains(t, err, "the private container installation identifier is invalid")
	})
	t.Run("a file that other accounts can read", func(t *testing.T) {
		home := t.TempDir()
		write(t, dataRoot(home), want+"\n", 0o644)
		_, err := readContainerInstallationIdentity(home, noEnv)
		assert.ErrorContains(t, err, "is wider than this account")
	})
	// A container that runs a command other than leapmux-start, such as a
	// Worker after the image name, gets an identifier too.
	t.Run("creates a missing identifier at the first read and keeps it", func(t *testing.T) {
		home := t.TempDir()
		first, err := readContainerInstallationIdentity(home, noEnv)
		require.NoError(t, err)
		_, ok := validLinuxInstallationIdentity([]byte(first))
		assert.True(t, ok, first)
		second, err := readContainerInstallationIdentity(home, noEnv)
		require.NoError(t, err)
		assert.Equal(t, first, second)
		info, err := os.Stat(filepath.Join(dataRoot(home), ".setup-installation-id"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	})
	t.Run("concurrent first reads agree on one identifier", func(t *testing.T) {
		home := t.TempDir()
		const readers = 8
		ids := make([]string, readers)
		errs := make([]error, readers)
		var wg sync.WaitGroup
		for i := range readers {
			wg.Go(func() { ids[i], errs[i] = readContainerInstallationIdentity(home, noEnv) })
		}
		wg.Wait()
		for i := range readers {
			require.NoError(t, errs[i])
			assert.Equal(t, ids[0], ids[i])
		}
	})
	for _, home := range []string{"", "relative/home"} {
		t.Run("the home directory "+strconv.Quote(home), func(t *testing.T) {
			_, err := readContainerInstallationIdentity(home, noEnv)
			assert.ErrorContains(t, err, "the container account has no absolute home directory")
		})
	}
}
