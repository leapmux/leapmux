package lifecycle

import (
	"errors"
	"path/filepath"

	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
)

func (p Paths) WorkerSupervisorLock() string {
	return filepath.Join(p.Dir, "worker-supervisor.lock")
}

// AcquireWorkerSupervisor excludes a second supervisor between child attempts.
// Only the running child takes the data lease.
func AcquireWorkerSupervisor(dataDir string) (func() error, error) {
	paths, err := PathsFor(dataDir)
	if err != nil {
		return nil, err
	}
	if err := ValidateDirectorySelection(RoleWorker, paths.DataDir); err != nil {
		return nil, err
	}
	if err := atomicfile.MkdirAllDurable(paths.DataDir); err != nil {
		return nil, err
	}
	if err := atomicfile.MkdirAllPrivate(paths.Dir); err != nil {
		return nil, err
	}
	f, err := filelock.Open(paths.WorkerSupervisorLock(), false)
	if err != nil {
		return nil, err
	}
	held, err := tryLockExclusive(f)
	if err == nil && !held {
		err = ErrInstanceRunning
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return func() error { return errors.Join(filelock.Unlock(f), f.Close()) }, nil
}
