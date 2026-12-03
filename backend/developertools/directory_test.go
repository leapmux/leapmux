package developertools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdmittedDirectoryWriteStopsOnRelocation(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	original := filepath.Join(base, "config")
	moved := filepath.Join(base, "moved")
	require.NoError(t, os.Mkdir(original, 0o700))
	path := filepath.Join(original, "completion")
	p, err := inspectParent(path)
	require.NoError(t, err)
	defer p.close()
	dst, err := openReviewedDirectory(path, p.ancestry)
	require.NoError(t, err)
	defer dst.parent.close()
	err = dst.write(func(dir *os.File, leaf string) error {
		if err := os.Rename(original, moved); err != nil {
			return err
		}
		if err := os.Mkdir(original, 0o700); err != nil {
			return err
		}
		f, err := createRegularEntry(dir, leaf, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteString("approved")
		return errors.Join(err, f.Close())
	})
	require.ErrorIs(t, err, ErrReviewChanged)
	data, err := os.ReadFile(filepath.Join(moved, "completion"))
	require.NoError(t, err)
	assert.Equal(t, "approved", string(data))
	assert.NoFileExists(t, path)
	called := false
	err = dst.write(func(*os.File, string) error { called = true; return nil })
	require.ErrorIs(t, err, ErrReviewChanged)
	assert.False(t, called)
}
