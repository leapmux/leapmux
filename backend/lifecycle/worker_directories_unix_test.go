//go:build unix

package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/accountpaths"
)

func TestOnlyTheAccountCanReadAWorkerRecord(t *testing.T) {
	records := workerRecords(t)
	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, dataDir)
	path := filepath.Join(records, accountpaths.InstanceHash(dataDir))
	mode := func(path string) os.FileMode {
		t.Helper()
		info, err := os.Lstat(path)
		require.NoError(t, err)
		return info.Mode()
	}
	assert.Equal(t, os.ModeDir|0o700, mode(records))
	assert.Equal(t, os.FileMode(0o600), mode(path))

	// Another account could have written such a record.
	require.NoError(t, os.Chmod(path, 0o644))
	_, err := WorkerDirectories()
	require.ErrorContains(t, err, "wider than this account")
	runAndStop(t, RoleWorker, dataDir)
	assert.Equal(t, os.FileMode(0o600), mode(path), "the next start must repair the record")
	assert.Equal(t, []string{dataDir}, workerDirectories(t))
}

func TestAWorkerRecordIsNeverASymbolicLink(t *testing.T) {
	records := workerRecords(t)
	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, dataDir)
	path := filepath.Join(records, accountpaths.InstanceHash(dataDir))
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.Rename(path, target))
	require.NoError(t, os.Symlink(target, path))

	_, err := WorkerDirectories()
	require.ErrorContains(t, err, path)
	require.NoError(t, os.WriteFile(target, []byte("untouched"), 0o600))
	runAndStop(t, RoleWorker, dataDir)
	assert.Equal(t, []string{dataDir}, workerDirectories(t))
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "untouched", string(content), "the write must replace the link and not follow it")
}
