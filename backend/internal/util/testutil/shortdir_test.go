package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShortTempDir(t *testing.T) {
	var dir string
	t.Run("creates a private directory in the short parent", func(t *testing.T) {
		dir = ShortTempDir(t, "sd-")
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		assert.True(t, strings.HasPrefix(filepath.Base(dir), "sd-"), "the name starts with the pattern: %s", dir)
		if runtime.GOOS == "windows" {
			assert.Equal(t, filepath.Clean(os.TempDir()), filepath.Dir(dir))
			return
		}
		assert.Equal(t, "/tmp", filepath.Dir(dir), "the directory lies in /tmp, not in $TMPDIR")
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	})
	require.NotEmpty(t, dir)
	assert.NoDirExists(t, dir, "the directory is removed when its test ends")
}

func TestShortTempDirGivesEachCallItsOwnDirectory(t *testing.T) {
	first := ShortTempDir(t, "sd-")
	second := ShortTempDir(t, "sd-")
	assert.NotEqual(t, first, second)
}
