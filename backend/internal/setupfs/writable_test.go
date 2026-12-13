//go:build unix || windows

package setupfs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirWritableAndNearestExisting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writable, err := DirWritable(dir)
	require.NoError(t, err)
	assert.True(t, writable)

	nested := filepath.Join(dir, "missing", "child")
	nearest, writable, err := NearestExistingDirWritable(nested)
	require.NoError(t, err)
	assert.Equal(t, dir, nearest)
	assert.True(t, writable)

	regular := filepath.Join(dir, "file.txt")
	require.NoError(t, os.WriteFile(regular, []byte("data"), 0o600))
	writable, err = DirWritable(regular)
	require.NoError(t, err)
	assert.False(t, writable)

	nearest, writable, err = NearestExistingDirWritable(regular)
	require.NoError(t, err)
	assert.Equal(t, regular, nearest)
	assert.False(t, writable)

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := filepath.Join(dir, "readonly")
		require.NoError(t, os.Mkdir(roDir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })

		writable, err = DirWritable(roDir)
		require.NoError(t, err)
		assert.False(t, writable)

		nearest, writable, err = NearestExistingDirWritable(filepath.Join(roDir, "a", "b"))
		require.NoError(t, err)
		assert.Equal(t, roDir, nearest)
		assert.False(t, writable)
	}
}

func TestSupportedAndRestoreSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	regular := filepath.Join(dir, "plain.txt")
	require.NoError(t, os.WriteFile(regular, []byte("ok"), 0o600))
	regInfo, err := os.Lstat(regular)
	require.NoError(t, err)
	assert.False(t, SupportedSymlink(regular, regInfo))

	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "dangling")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("creating a symbolic link requires permission: %v", err)
		}
		require.NoError(t, err)
	}
	linkInfo, err := os.Lstat(link)
	require.NoError(t, err)
	require.True(t, SupportedSymlink(link, linkInfo))

	require.NoError(t, os.Remove(link))
	require.NoError(t, RestoreSymlink(target, link, linkInfo))
	got, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, target, got)
}
