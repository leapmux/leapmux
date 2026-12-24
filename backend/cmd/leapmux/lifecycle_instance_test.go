package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/servicelaunch"
	"github.com/leapmux/leapmux/lifecycle"
)

// seedStoppedInstance makes root the data directory of a role instance that
// ran and stopped: taking the directory writes its ownership record, and the
// close releases the data lock.
func seedStoppedInstance(t *testing.T, role lifecycle.Role, root string) {
	t.Helper()
	lease, err := lifecycle.AcquireDirectory(lifecycle.NewDirectoryOwner(role, root), role, root)
	require.NoError(t, err)
	require.NoError(t, lease.Close())
}

// listTree returns every path under root, relative to root.
func listTree(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	require.NoError(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root {
			relative, relErr := filepath.Rel(root, path)
			require.NoError(t, relErr)
			paths = append(paths, relative)
		}
		return nil
	}))
	return paths
}

func requireNotFound(t *testing.T, err error) {
	t.Helper()
	var cliErr *cli.Error
	require.ErrorAs(t, err, &cliErr)
	assert.Equal(t, cli.CodeNotFound, cliErr.Code)
	assert.Contains(t, cliErr.Message, "holds no LeapMux instance")
}

// A stop or a disable of a directory that holds no instance would report
// success for a mistyped path, and its operation lock would create lifecycle
// files there. Both verbs refuse such a directory and leave it as it was.
func TestStopAndDisableRefuseADirectoryThatHoldsNoInstance(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"stop", "disable"} {
		t.Run(verb, func(t *testing.T) {
			t.Parallel()
			t.Run("a directory that does not exist", func(t *testing.T) {
				t.Parallel()
				root := filepath.Join(t.TempDir(), "never-created")
				requireNotFound(t, runMode(t, "worker", verb, "--data-dir", root))
				assert.NoDirExists(t, root)
			})
			t.Run("an empty directory", func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				requireNotFound(t, runMode(t, "hub", verb, "--data-dir", root))
				assert.Empty(t, listTree(t, root))
			})
			t.Run("the lifecycle directory of an instance", func(t *testing.T) {
				t.Parallel()
				root := mustCanonicalDir(t, t.TempDir())
				seedStoppedInstance(t, lifecycle.RoleWorker, root)
				lifecycleDir := lifecycle.PathsOf(root).Dir
				before := listTree(t, lifecycleDir)
				requireNotFound(t, runMode(t, "worker", verb, "--data-dir", lifecycleDir))
				assert.Equal(t, before, listTree(t, lifecycleDir), "the command must create nothing inside the lifecycle directory")
			})
		})
	}
}

func TestStopServesEveryEvidenceOfAnInstance(t *testing.T) {
	t.Parallel()
	t.Run("a stopped instance still reports not running", func(t *testing.T) {
		t.Parallel()
		root := mustCanonicalDir(t, t.TempDir())
		seedStoppedInstance(t, lifecycle.RoleWorker, root)
		require.NoError(t, runMode(t, "worker", "stop", "--data-dir", root))
	})
	t.Run("a held runtime lock counts as an instance without an ownership record", func(t *testing.T) {
		t.Parallel()
		root := mustCanonicalDir(t, t.TempDir())
		paths := lifecycle.PathsOf(root)
		require.NoError(t, os.MkdirAll(paths.Dir, 0o700))
		stopHolder := startLockHolder(t, paths.RuntimeLock)
		defer stopHolder()
		// The holder answers no stop request, so the stop fails, but not because the directory holds nothing.
		err := runMode(t, "worker", "stop", "--timeout", "300ms", "--data-dir", root)
		require.Error(t, err)
		if cliErr, ok := errors.AsType[*cli.Error](err); ok {
			assert.NotEqual(t, cli.CodeNotFound, cliErr.Code, err.Error())
		}
	})
}

// A user who deleted a data directory before its service keeps the saved
// service specification. Stop and disable must still reach that service, and
// neither may create the deleted directory again: no data directory, no
// lifecycle files, and no publication record in its parent.
func TestStopAndDisableServeAServiceWhoseDataDirectoryIsGone(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"stop", "disable"} {
		t.Run(verb, func(t *testing.T) {
			t.Parallel()
			spec := managedTestSpec(t)
			specPath := lifecycle.PathsOf(spec.DataDirectory).ServiceSpec
			require.NoError(t, lifecycle.WriteServiceSpec(specPath, spec))
			require.NoError(t, os.RemoveAll(spec.DataDirectory))
			parent := filepath.Dir(spec.DataDirectory)
			before := listTree(t, parent)
			manager := &nativeStartRecorder{t: t, installed: true}
			inspections := 0
			manager.inspect = func(context.Context, servicelaunch.LaunchSpec) (servicelaunch.NativeStatus, error) {
				inspections++
				return servicelaunch.NativeStatus{Installed: true, DefinitionMatches: true}, nil
			}

			err := runLifecycleWithController("hub", verb, nativeRecorderController(manager), "--data-dir", spec.DataDirectory)
			require.NoError(t, err)
			assert.NoDirExists(t, spec.DataDirectory, "the command must not create the deleted data directory again")
			assert.Equal(t, before, listTree(t, parent), "the command must create nothing beside the deleted data directory")
			if verb == "stop" {
				assert.Positive(t, inspections, "stop confirms that the saved service runs no process")
			} else {
				assert.NoFileExists(t, specPath, "disable removes the saved service")
			}
		})
	}
}
