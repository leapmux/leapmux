package developertools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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

func TestFileWriterDoesNotAdoptAReplacementForItsNewDirectory(t *testing.T) {
	store, journal, step := newFileWriterFixture(t)
	dir := filepath.Join(store.account.Home, "new directory")
	step.Path = filepath.Join(dir, "startup")
	absent, err := observeRegular(t.Context(), step.Path, false)
	require.NoError(t, err)
	step.BeforeIdentity, step.BeforeObjectId, step.BeforeDigest = absent.revision(), "", ""
	step.ParentIdentity = absent.ancestor
	step.MissingParentComponents = []string{filepath.Base(dir)}
	writer := fileWriter{
		store: store, journal: journal, persist: func() error { return store.save(journal, false) },
		afterDirectoryCreated: func(path string) {
			require.Equal(t, dir, path)
			require.NoError(t, os.Rename(dir, dir+".original"))
			require.NoError(t, os.Mkdir(dir, 0o700))
		},
	}
	require.ErrorIs(t, writer.write(t.Context(), step), ErrReviewChanged)
	assert.NoFileExists(t, step.Path)
	assert.NoFileExists(t, filepath.Join(dir+".original", filepath.Base(step.Path)))
	require.Len(t, journal.CreatedDirectories, 1)
	original, err := inspectParent(filepath.Join(dir+".original", "child"))
	require.NoError(t, err)
	defer original.close()
	assert.Equal(t, original.objectID, journal.CreatedDirectories[0].ObjectId)
	assert.NotEmpty(t, journal.CreatedDirectories[0].StagingName)
	assert.Equal(t, pb.SetupFileProgress_SETUP_FILE_PROGRESS_UNSPECIFIED, step.Progress)
}

func TestPrivateStoreParentKeepsTheIdentityItRecorded(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dir := filepath.Join(home, "private")
	path := filepath.Join(dir, "journal")
	var recorded *pb.SetupCreatedDirectory
	dst, err := preparePrivateParent(path, true, func(created *pb.SetupCreatedDirectory) {
		require.Nil(t, recorded)
		require.Equal(t, dir, created.Path)
		recorded = created
		require.NoError(t, os.Rename(dir, dir+".original"))
		require.NoError(t, os.Mkdir(dir, 0o700))
	})
	if dst != nil {
		dst.parent.close()
	}
	require.ErrorIs(t, err, ErrReviewChanged)
	require.NotNil(t, recorded)
	original, err := inspectParent(filepath.Join(dir+".original", "journal"))
	require.NoError(t, err)
	defer original.close()
	id, err := inspectIdentity(original.dir)
	require.NoError(t, err)
	assert.Equal(t, id.object, recorded.ObjectId)
	assert.NoFileExists(t, path)
}
