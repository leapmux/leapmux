package regularfile_test

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

// openers are the two ways to open a path. The second one gets the directory of the path
// as its root.
var openers = map[string]func(t *testing.T, path string) (*os.File, fs.FileInfo, error){
	"Open": func(_ *testing.T, path string) (*os.File, fs.FileInfo, error) { return regularfile.Open(path) },
	"OpenIn": func(t *testing.T, path string) (*os.File, fs.FileInfo, error) {
		root, err := os.OpenRoot(filepath.Dir(path))
		require.NoError(t, err)
		defer func() { _ = root.Close() }()
		return regularfile.OpenIn(root, filepath.Base(path))
	},
}

func TestOpenReturnsTheFileAndItsInfo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), []byte("content"), 0o600))
	require.NoError(t, os.Symlink("file", filepath.Join(dir, "link")))
	for name, open := range openers {
		for _, base := range []string{"file", "link"} {
			file, info, err := open(t, filepath.Join(dir, base))
			require.NoError(t, err, "%s of the %s", name, base)
			content, err := io.ReadAll(file)
			require.NoError(t, err)
			require.NoError(t, file.Close())
			assert.Equal(t, "content", string(content))
			assert.EqualValues(t, len("content"), info.Size())
			assert.True(t, info.Mode().IsRegular(), "the info describes the target of a link")
		}
	}
}

// A nil error always comes with a file, so no caller must test for a directory first.
func TestADirectoryIsAnError(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "directory")
	require.NoError(t, os.Mkdir(dir, 0o700))
	check := func(name string, err error) {
		assert.ErrorIs(t, err, regularfile.ErrDirectory, name)
		assert.ErrorIs(t, err, regularfile.ErrNotRegular, name)
		assert.ErrorContains(t, err, "directory", "%s states the path", name)
	}
	for name, open := range openers {
		file, info, err := open(t, dir)
		assert.Nil(t, file, name)
		assert.Nil(t, info, name)
		check(name, err)
	}
	_, err := regularfile.Read(dir, 10)
	check("Read", err)
	check("Write", regularfile.Write(dir, []byte("x"), 0o600))
}

func TestAnAbsentFileIsAbsent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))
	for name, path := range map[string]string{"absent": filepath.Join(dir, "none"), "below an absent directory": filepath.Join(dir, "none", "none")} {
		for opener, open := range openers {
			if opener == "OpenIn" && name != "absent" {
				continue // No root exists for it.
			}
			_, _, err := open(t, path)
			assert.ErrorIs(t, err, fs.ErrNotExist, "%s: %s", opener, name)
			assert.NotErrorIs(t, err, regularfile.ErrNotRegular)
		}
		_, err := regularfile.Read(path, 10)
		assert.ErrorIs(t, err, fs.ErrNotExist, name)
	}
	assert.ErrorIs(t, regularfile.Write(filepath.Join(dir, "none", "none"), nil, 0o600), fs.ErrNotExist)
}

func TestReadRefusesAFileAboveTheLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "file")
	const limit = 8
	for _, size := range []int{0, limit - 1, limit} {
		content := strings.Repeat("a", size)
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		data, err := regularfile.Read(path, limit)
		require.NoError(t, err, size)
		assert.Equal(t, content, string(data))
	}

	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", limit+1)), 0o600))
	data, err := regularfile.Read(path, limit)
	require.ErrorIs(t, err, regularfile.ErrTooLarge)
	assert.Empty(t, data, "a shortened content never passes for the whole file")
	assert.EqualError(t, err, "read "+path+": file exceeds the size limit of 8 bytes")
}

func TestReadAllCountsOnlyTheRest(t *testing.T) {
	t.Parallel()
	reader := strings.NewReader("head and tail")
	_, err := reader.Seek(int64(len("head and ")), io.SeekStart)
	require.NoError(t, err)
	data, err := regularfile.ReadAll(reader, int64(len("tail")))
	require.NoError(t, err)
	assert.Equal(t, "tail", string(data))
	_, err = regularfile.ReadAll(strings.NewReader("tails"), int64(len("tail")))
	assert.ErrorIs(t, err, regularfile.ErrTooLarge)
}

func TestWriteReplacesTheContent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink("file", link))
	for _, write := range []struct{ path, content string }{{path, "a long first content"}, {path, "short"}, {link, "through a link"}, {path, ""}} {
		require.NoError(t, regularfile.Write(write.path, []byte(write.content), 0o600))
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, write.content, string(content))
	}
}
