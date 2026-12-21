package lifecycle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkerSupervisorLock(t *testing.T) {
	t.Parallel()
	root := mustCanonical(t, t.TempDir())
	release, err := AcquireWorkerSupervisor(root)
	require.NoError(t, err)
	alias := root + string(os.PathSeparator) + "."
	_, err = AcquireWorkerSupervisor(alias)
	require.ErrorIs(t, err, ErrInstanceRunning)
	paths := PathsOf(root)
	held, err := ProbeLockAt(paths.WorkerSupervisorLock())
	require.NoError(t, err)
	require.True(t, held)
	data, err := ProbeLockAt(paths.DataLock)
	require.NoError(t, err)
	require.False(t, data)
	require.NoError(t, release())
	release, err = AcquireWorkerSupervisor(alias)
	require.NoError(t, err)
	require.NoError(t, release())
	foreign := filepath.Join(root, "hub")
	lease, err := AcquireDirectory(NewDirectoryOwner(RoleHub, foreign), RoleHub, foreign)
	require.NoError(t, err)
	require.NoError(t, lease.Close())
	_, err = AcquireWorkerSupervisor(foreign)
	require.ErrorAs(t, err, new(*OwnershipConflict))
	require.NoFileExists(t, PathsOf(foreign).WorkerSupervisorLock())
}
