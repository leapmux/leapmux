package developertools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestReadOnlyVerificationBindsWindowsExecutableSymlinks(t *testing.T) {
	h, account := newTestHost(t)
	shell := filepath.Join(account.Home, "bash.exe")
	first := filepath.Join(account.Home, "first.exe")
	second := filepath.Join(account.Home, "second.exe")
	for _, path := range []string{shell, first, second} {
		testutil.WriteExecutable(t, path, "fixture")
	}
	link := filepath.Join(account.Home, "lmx.exe")
	if err := os.Symlink(first, link); errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
		t.Skip("the runtime cannot create Windows file symlinks")
	} else {
		require.NoError(t, err)
	}
	// Wine may succeed at CreateSymbolicLink without exposing a native
	// reparse entry at the resulting path for Go to inspect.
	wine := windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
	linkInfo, err := os.Lstat(link)
	if err != nil && wine {
		t.Skipf("Wine cannot expose the Windows file symlink: %v", err)
	}
	require.NoError(t, err)
	require.NotZero(t, linkInfo.Mode()&os.ModeSymlink)
	_, err = os.Stat(link)
	require.NoError(t, err, "the symlink must resolve to a usable file")
	h.config.Getenv = func(key string) string {
		if key == "PATH" {
			return account.Home
		}
		return ""
	}
	h.config.Shells = func() shelldiscovery.Inventory { return shelldiscovery.Inventory{Paths: []string{shell}} }
	readRevision := func() string {
		t.Helper()
		scan, err := h.Inspect(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, scan.InstalledShells, 1)
		for _, row := range scan.Resources {
			if row.Id == scan.InstalledShells[0].ProfileId && row.State == pb.SetupState_SETUP_STATE_UNVERIFIED {
				require.NotEmpty(t, row.Revision)
				return row.Revision
			}
		}
		t.Fatal("missing Windows symlink verification resource")
		return ""
	}
	search := h.searchPath(account)
	require.Equal(t, link, search.winningCommand("lmx", search.directories, nil))
	initial := readRevision()
	testutil.WriteExecutable(t, first, "changed target bytes")
	currentLinkInfo, err := os.Lstat(link)
	require.NoError(t, err)
	require.True(t, os.SameFile(linkInfo, currentLinkInfo))
	updated := readRevision()
	assert.NotEqual(t, initial, updated, "the revision binds the resolved target")
	_, err = observeCommand(t.Context(), link)
	assert.Error(t, err, "the mutation observer still rejects a reparse point")

	t.Run("retargeting", func(t *testing.T) {
		// Wine returns file not found when MoveFileEx replaces a Windows
		// file symlink. Native Windows exercises same-path retargeting.
		if wine {
			t.Skip("Wine cannot replace Windows file symlinks")
		}
		replacement := filepath.Join(account.Home, "replacement.exe")
		require.NoError(t, os.Symlink(second, replacement))
		require.NoError(t, os.Rename(replacement, link))
		assert.NotEqual(t, updated, readRevision())
	})
}
