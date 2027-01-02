package permissions

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/worker/config"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	"github.com/leapmux/leapmux/lifecycle"
	"github.com/stretchr/testify/require"
)

func TestLocalDecision(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := (&config.Config{DataDir: dir}).DBPath()
	check := func(want Policy) {
		t.Helper()
		got, err := PolicyAt(t.Context(), dir)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	check(Policy{})
	require.NoFileExists(t, path)
	require.NoError(t, workerdb.DeclineComputerUse(t.Context(), path, time.Unix(1, 0)))
	check(Policy{Chosen: true})
	require.NoError(t, SetLocal(t.Context(), dir, true))
	require.NoError(t, workerdb.DeclineComputerUse(t.Context(), path, time.Unix(2, 0)))
	check(Policy{Chosen: true, Enabled: true})
	require.NoError(t, SetLocal(t.Context(), dir, false))
	check(Policy{Chosen: true})
}
func TestPanes(t *testing.T) {
	t.Parallel()
	for _, pane := range []Pane{Files, Recording, Control} {
		url, err := pane.URL()
		require.NoError(t, err)
		require.Contains(t, url, "Privacy_")
		require.NotEmpty(t, pane.Steps(false))
	}
	_, err := Pane("invalid").URL()
	require.Error(t, err)
	root := t.TempDir()
	require.Equal(t, root, WorkerDir(lifecycle.RoleWorker, root))
	for _, mode := range []lifecycle.Role{lifecycle.RoleSolo, lifecycle.RoleDev} {
		require.Equal(t, filepath.Join(root, "worker"), WorkerDir(mode, root))
	}
	require.Contains(t, Files.Steps(false)[1], "LeapMux Desktop")
	require.Contains(t, Files.Steps(true)[1], "⇧⌘G")
}
