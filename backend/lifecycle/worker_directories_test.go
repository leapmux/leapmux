package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// workerRecords gives the test a state directory of its own, and returns the directory
// of the Worker records below it.
func workerRecords(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", mustCanonical(t, t.TempDir()))
	dir, err := WorkerRecordsDir()
	require.NoError(t, err)
	return dir
}

// startInstance starts an instance of mode in dataDir, as far as its lease. The
// instance runs until the test closes the lease or ends.
func startInstance(t *testing.T, mode Role, dataDir string) *DirectoryLease {
	t.Helper()
	lease, err := AcquireDirectory(NewDirectoryOwner(mode, dataDir), mode, dataDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = lease.Close() })
	return lease
}

func runAndStop(t *testing.T, mode Role, dataDir string) {
	t.Helper()
	require.NoError(t, startInstance(t, mode, dataDir).Close())
}

func workerDirectories(t *testing.T) []string {
	t.Helper()
	directories, err := WorkerDirectories()
	require.NoError(t, err)
	return directories
}

func TestEachStartOfAWorkerWritesOneRecord(t *testing.T) {
	records := workerRecords(t)
	assert.Empty(t, workerDirectories(t), "no Worker started yet")
	assert.NoDirExists(t, records, "a command that only reads creates nothing")

	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, dataDir)
	runAndStop(t, RoleWorker, dataDir)
	assert.Equal(t, []string{dataDir}, workerDirectories(t))

	startInstance(t, RoleWorker, dataDir)
	_, err := AcquireDirectory(NewDirectoryOwner(RoleWorker, dataDir), RoleWorker, dataDir)
	require.ErrorIs(t, err, ErrDirectoryInUse)
	assert.Equal(t, []string{dataDir}, workerDirectories(t))
	entries, err := os.ReadDir(records)
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	other := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, other)
	assert.ElementsMatch(t, []string{dataDir, other}, workerDirectories(t))
}

func TestOnlyAWorkerDirectoryGetsARecord(t *testing.T) {
	workerRecords(t)
	runAndStop(t, RoleHub, mustCanonical(t, filepath.Join(t.TempDir(), "hub")))
	assert.Empty(t, workerDirectories(t))

	root := mustCanonical(t, filepath.Join(t.TempDir(), "solo"))
	runAndStop(t, RoleSolo, root)
	assert.Equal(t, []string{filepath.Join(root, "worker")}, workerDirectories(t))
}

func TestWorkerDirectoriesDeletesTheRecordOfADirectoryThatIsGone(t *testing.T) {
	records := workerRecords(t)
	parent := mustCanonical(t, t.TempDir())
	kept, deleted, replaced := filepath.Join(parent, "kept"), filepath.Join(parent, "deleted"), filepath.Join(parent, "replaced")
	for _, dataDir := range []string{kept, deleted, replaced} {
		runAndStop(t, RoleWorker, dataDir)
	}
	require.NoError(t, os.RemoveAll(deleted))
	require.NoError(t, os.RemoveAll(replaced))
	require.NoError(t, os.WriteFile(replaced, nil, 0o600))

	assert.Equal(t, []string{kept}, workerDirectories(t))
	entries, err := os.ReadDir(records)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, accountpaths.InstanceHash(kept), entries[0].Name())

	runAndStop(t, RoleWorker, deleted)
	assert.ElementsMatch(t, []string{kept, deleted}, workerDirectories(t), "a Worker that starts there again writes its record again")
}

func TestWorkerDirectoriesReportsARecordThatItCannotRead(t *testing.T) {
	for name, content := range map[string]string{
		"empty":             "",
		"cut":               "/da",
		"another directory": "/data/another",
	} {
		t.Run(name, func(t *testing.T) {
			records := workerRecords(t)
			parent := mustCanonical(t, t.TempDir())
			readable, damaged := filepath.Join(parent, "readable"), filepath.Join(parent, "damaged")
			runAndStop(t, RoleWorker, readable)
			runAndStop(t, RoleWorker, damaged)
			path := filepath.Join(records, accountpaths.InstanceHash(damaged))
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

			directories, err := WorkerDirectories()
			require.ErrorContains(t, err, path)
			assert.Equal(t, []string{readable}, directories)
			assert.FileExists(t, path, "a Worker can run in the directory that the record does not state")

			runAndStop(t, RoleWorker, damaged)
			assert.ElementsMatch(t, []string{readable, damaged}, workerDirectories(t), "the next start must repair the record")
		})
	}
}

func TestWorkerDirectoriesIgnoresAnInterruptedWrite(t *testing.T) {
	records := workerRecords(t)
	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, dataDir)
	require.NoError(t, os.WriteFile(filepath.Join(records, accountpaths.InstanceHash("/data/other")+".tmp123"), []byte("/da"), 0o600))
	assert.Equal(t, []string{dataDir}, workerDirectories(t))
}

func TestAWorkerStartsAlsoWhenItCannotWriteItsRecord(t *testing.T) {
	records := workerRecords(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(records), 0o700))
	require.NoError(t, os.WriteFile(records, nil, 0o600))
	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	logs := testutil.CaptureDefaultLogger(t)

	startInstance(t, RoleWorker, dataDir)
	held, err := ProbeLockAt(PathsOf(dataDir).DataLock)
	require.NoError(t, err)
	assert.True(t, held)
	assert.Contains(t, logs.String(), "level=WARN")
	assert.Contains(t, logs.String(), dataDir)
	assert.Contains(t, logs.String(), "--data-dir")

	_, err = WorkerDirectories()
	require.ErrorContains(t, err, records, "an unreadable directory of records is not an empty one")
}

func TestAWorkerWithAnotherStateDirectoryStaysUnknown(t *testing.T) {
	workerRecords(t)
	dataDir := mustCanonical(t, filepath.Join(t.TempDir(), "worker"))
	runAndStop(t, RoleWorker, dataDir)
	workerRecords(t)
	assert.Empty(t, workerDirectories(t))
}

// The record holds the exact bytes of a path, so a path of each system survives.
func TestAWorkerRecordKeepsEachPath(t *testing.T) {
	records := workerRecords(t)
	for _, dataDir := range []string{
		`C:\Users\Jane Doe\AppData\Local\leapmux\data\worker`,
		`D:\`,
		`\\server\share\leapmux\worker`,
		`\\?\C:\a very long path\worker`,
		"/data/with space/worker",
		"/data/with\nnewline/worker",
		"/data/\xff-not-UTF-8/작업자",
	} {
		t.Run(dataDir, func(t *testing.T) {
			require.NoError(t, recordWorkerDirectory(dataDir))
			got, err := readWorkerRecord(filepath.Join(records, accountpaths.InstanceHash(dataDir)))
			require.NoError(t, err)
			assert.Equal(t, dataDir, got)
		})
	}
}
