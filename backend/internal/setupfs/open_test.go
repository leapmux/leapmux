//go:build unix || windows

package setupfs

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenRegularFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "profile")
	file, err := OpenRegularFile(path)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Nil(t, file)

	file, err = OpenRegularFile(dir)
	require.Error(t, err)
	assert.Nil(t, file)

	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "sub"), []byte("nested"), 0o600))
	file, err = OpenRegularFile(sub + string(os.PathSeparator))
	require.Error(t, err)
	assert.Nil(t, file)

	require.NoError(t, os.WriteFile(path, []byte("profile contents"), 0o600))
	file, err = OpenRegularFile(path)
	require.NoError(t, err)
	raw, err := io.ReadAll(file)
	require.NoError(t, file.Close())
	require.NoError(t, err)
	assert.Equal(t, "profile contents", string(raw))

	t.Run("rejects a link to the regular file", func(t *testing.T) {
		t.Parallel()
		link := filepath.Join(dir, "link")
		if err := os.Symlink(path, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("creating a symbolic link requires permission: %v", err)
			}
			require.NoError(t, err)
		}
		file, err := OpenRegularFile(link)
		require.Error(t, err)
		assert.Nil(t, file)
	})
}
