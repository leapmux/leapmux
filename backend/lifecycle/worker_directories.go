package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/useronly"
)

// A Worker can run from a directory that no other command knows: a person gave it
// --data-dir, or LeapMux started it over SSH with a remote data directory of its own.
// So each Worker records its directory in the state directory of the account.
//
// A record only states where to look. It stays after the Worker stops, and the data
// lock of the directory states whether a Worker runs there.

// workerRecordsDirName is the directory of the records below the state root.
const workerRecordsDirName = "worker-directories"

// WorkerRecordsDir returns the directory in which each Worker of this account records
// its data directory. A Worker that runs with another XDG_STATE_HOME uses another one.
func WorkerRecordsDir() (string, error) {
	stateRoot, err := CanonicalDir(accountpaths.StateRoot(os.Getenv))
	if err != nil {
		return "", fmt.Errorf("find the state directory of this account: %w", err)
	}
	return filepath.Join(stateRoot, workerRecordsDirName), nil
}

// recordWorkerDirectory writes the record of the data directory of a Worker. The record
// holds the path alone, and its name is the hash of the path, so each start of the
// Worker replaces the same record.
func recordWorkerDirectory(canonical string) error {
	dir, err := WorkerRecordsDir()
	if err != nil {
		return err
	}
	if err := atomicfile.MkdirAllPrivate(dir); err != nil {
		return err
	}
	return atomicfile.WriteFile(filepath.Join(dir, accountpaths.InstanceHash(canonical)), []byte(canonical), 0o600)
}

// WorkerDirectories returns the recorded data directories, also those of Workers that
// do not run. It deletes each record whose directory is gone.
//
// An error states why directories can be missing from the result. The result still
// holds each directory whose record is readable.
func WorkerDirectories() ([]string, error) {
	dir, err := WorkerRecordsDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// On Windows, ReadDir on an existing regular file returns ERROR_PATH_NOT_FOUND
			// (os.ErrNotExist). Treat the directory as absent only when Stat confirms it.
			if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
				return nil, nil
			}
		}
		return nil, fmt.Errorf("list the records of the Workers in %s: %w", dir, err)
	}
	var directories []string
	var failures []error
	for _, entry := range entries {
		// An interrupted write leaves a temporary file, whose name has an extension.
		if entry.IsDir() || filepath.Ext(entry.Name()) != "" {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		dataDir, err := readWorkerRecord(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			// Another command deleted the record after the listing.
		case err != nil:
			failures = append(failures, fmt.Errorf("read the record %s of a Worker: %w", path, err))
		case directoryIsGone(dataDir):
			// A record that stays does no harm, and the next call tries again.
			_ = os.Remove(path)
		default:
			directories = append(directories, dataDir)
		}
	}
	return directories, errors.Join(failures...)
}

// readWorkerRecord returns the data directory in the record at path.
func readWorkerRecord(path string) (string, error) {
	content, err := useronly.ReadFile(path)
	if err != nil {
		return "", err
	}
	dataDir := string(content)
	if accountpaths.InstanceHash(dataDir) != filepath.Base(path) {
		return "", errors.New("its content does not match its name")
	}
	return dataDir, nil
}

// directoryIsGone reports whether no directory exists at path. A failed check leaves
// that unknown, so it reports false.
func directoryIsGone(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return !info.IsDir()
}
