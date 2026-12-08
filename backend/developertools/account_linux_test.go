package developertools

import (
	"os"
	"path/filepath"
	"strconv"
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
	write := func(t *testing.T, home, content string, mode os.FileMode) {
		t.Helper()
		root := filepath.Join(home, ".local", "share", "leapmux")
		require.NoError(t, os.MkdirAll(root, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, ".setup-installation-id"), []byte(content), mode))
	}

	t.Run("a valid identifier", func(t *testing.T) {
		home := t.TempDir()
		write(t, home, want+"\n", 0o600)
		id, err := readContainerInstallationIdentity(home)
		require.NoError(t, err)
		assert.Equal(t, want, id)
	})
	t.Run("an invalid identifier", func(t *testing.T) {
		home := t.TempDir()
		write(t, home, "00000000-0000-0000-0000-000000000000\n", 0o600)
		_, err := readContainerInstallationIdentity(home)
		assert.ErrorContains(t, err, "the private container installation identifier is invalid")
	})
	t.Run("a file that other accounts can read", func(t *testing.T) {
		home := t.TempDir()
		write(t, home, want+"\n", 0o644)
		_, err := readContainerInstallationIdentity(home)
		assert.ErrorContains(t, err, "is wider than this account")
	})
	t.Run("a missing file", func(t *testing.T) {
		_, err := readContainerInstallationIdentity(t.TempDir())
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
	for _, home := range []string{"", "relative/home"} {
		t.Run("the home directory "+strconv.Quote(home), func(t *testing.T) {
			_, err := readContainerInstallationIdentity(home)
			assert.ErrorContains(t, err, "the container account has no absolute home directory")
		})
	}
}
