package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/lifecycle"
	"github.com/leapmux/leapmux/util/accountpaths"
)

func TestComputerCheckFindsTheBootWorkerOutsideTheLoginSession(t *testing.T) {
	worker, _, _ := computerHome(t)
	t.Setenv(accountpaths.RuntimeDirEnv, t.TempDir())
	startComputerWorker(t, worker)
	dir, err := lifecycle.CanonicalDir(worker)
	require.NoError(t, err)
	id := lifecycle.NewInstanceID(lifecycle.CurrentAccountID(), lifecycle.RoleWorker, dir)
	rec := lifecycle.RuntimeRecord{DataDir: dir, Mode: lifecycle.RoleWorker, InstanceID: id.String(), ControlURL: lifecycle.ControlURL(id)}
	require.NoError(t, lifecycle.WriteRuntimeRecord(lifecycle.PathsOf(dir).RuntimeRecord, rec))
	t.Setenv(accountpaths.RuntimeDirEnv, t.TempDir())
	result := computerData(t, "check")
	require.Equal(t, true, result["answered_by_worker"], result["diagnostics"])
	result = computerData(t, "enable", "--mode", "control")
	require.Equal(t, true, result["reloaded"])
	computerData(t, "disable")
}
