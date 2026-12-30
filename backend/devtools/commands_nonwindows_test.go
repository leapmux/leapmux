//go:build !windows

package devtools

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testRetiredCLIEntry(_ *testing.T, path string) ManagedCLIEntry {
	return ManagedCLIEntry{Path: path, Retired: true}
}

func TestSharedCLIStartup(t *testing.T) {
	t.Parallel()
	desktop, a := newTestHost(t)
	worker := New(desktop.cfg)
	repo := testCLIRepo(t)
	desktop.cfg.CommandSource = filepath.Join(a.Home, "desktop-cli")
	worker.cfg.CommandSource = filepath.Join(a.Home, "worker-cli")
	buildTestCLI(t, repo, desktop.cfg.CommandSource)
	buildTestCLI(t, repo, worker.cfg.CommandSource)
	on := true
	initial, err := desktop.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, initial.ApplyError)
	bin := userCommandDir(a)
	main := filepath.Join(bin, "leapmux")
	alias := filepath.Join(bin, "lmx")
	for path, target := range map[string]string{main: desktop.cfg.CommandSource, alias: "leapmux"} {
		got, err := os.Readlink(path)
		require.NoError(t, err)
		assert.Equal(t, target, got)
	}
	original, err := os.Lstat(main)
	require.NoError(t, err)
	for _, host := range []*Host{worker, desktop, worker, desktop} {
		status, err := host.Get(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, status.Status.Terminal.Notes)
		preview, err := host.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, DryRun: true})
		require.NoError(t, err)
		assert.Empty(t, preview.Changes)
		require.NoError(t, host.RefreshOnStartup(t.Context()))
		after, err := os.Lstat(main)
		require.NoError(t, err)
		assert.True(t, os.SameFile(original, after))
	}

	cmd := exec.CommandContext(t.Context(), "git", "commit", "--allow-empty", "-m", "Update CLI")
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	buildTestCLI(t, repo, worker.cfg.CommandSource)
	status, err := worker.Get(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, status.Status.Terminal.Notes, 1)
	assert.Equal(t, main, status.Status.Terminal.Notes[0].Path)
	require.NoError(t, worker.RefreshOnStartup(t.Context()))
	resolved, err := filepath.EvalSymlinks(alias)
	require.NoError(t, err)
	assert.Equal(t, worker.cfg.CommandSource, resolved)
}

func TestAliasRequiresLeapMuxSibling(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	h.cfg.CommandSource = filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, h.cfg.CommandSource, "bundled")
	bin := userCommandDir(a)
	require.NoError(t, os.MkdirAll(bin, 0o700))
	main := filepath.Join(bin, "leapmux")
	alias := filepath.Join(bin, "lmx")
	testutil.WriteExecutable(t, main, "another program")
	on := true
	res, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	_, err = os.Lstat(alias)
	assert.ErrorIs(t, err, os.ErrNotExist)

	require.Len(t, res.Status.Terminal.Notes, 2)
	aliasID := res.Status.Terminal.Notes[1].Id
	for _, dryRun := range []bool{true, false} {
		blocked, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{ResolveNoteIds: []string{aliasID}, DryRun: dryRun})
		require.NoError(t, err)
		assert.NotEmpty(t, blocked.ApplyError)
		assert.Empty(t, blocked.Changes)
		_, err = os.Lstat(alias)
		assert.ErrorIs(t, err, os.ErrNotExist)
	}
	res, err = h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on, Force: true})
	require.NoError(t, err)
	require.Empty(t, res.ApplyError)
	target, err := os.Readlink(alias)
	require.NoError(t, err)
	assert.Equal(t, "leapmux", target)
	require.NoError(t, os.Remove(main))
	testutil.WriteExecutable(t, main, "another program")
	status, err := h.Get(t.Context(), nil)
	require.NoError(t, err)
	assert.NotEqual(t, cliCurrent, status.Status.Terminal.CliCommands[1].State)
}

func TestConvertManagedAbsoluteAlias(t *testing.T) {
	t.Parallel()
	h, a := newTestHost(t)
	h.cfg.CommandSource = filepath.Join(a.Home, "source")
	testutil.WriteExecutable(t, h.cfg.CommandSource, "bundled")
	bin := userCommandDir(a)
	require.NoError(t, os.MkdirAll(bin, 0o700))
	state := AccountState{TerminalEnabled: true}
	for _, name := range cliSpellings {
		path := filepath.Join(bin, name)
		require.NoError(t, os.Symlink(h.cfg.CommandSource, path))
		state.ManagedCLIPaths = append(state.ManagedCLIPaths, ManagedCLIEntry{Path: path, LinkTarget: h.cfg.CommandSource})
	}
	require.NoError(t, saveAccountState(a, state))
	require.NoError(t, h.RefreshOnStartup(t.Context()))
	alias := filepath.Join(bin, "lmx")
	got, err := os.Readlink(alias)
	require.NoError(t, err)
	assert.Equal(t, "leapmux", got)
	saved, err := readAccountState(a)
	require.NoError(t, err)
	entry, ok := findManagedCLIEntry(saved.ManagedCLIPaths, alias)
	require.True(t, ok)
	assert.Equal(t, got, entry.LinkTarget)
}

func TestRefreshRepairsOnlyTheBrokenSibling(t *testing.T) {
	t.Parallel()
	for _, problem := range []string{"missing", "not executable", "unrelated executable"} {
		t.Run(problem, func(t *testing.T) {
			t.Parallel()
			h, a := newTestHost(t)
			old := filepath.Join(a.Home, "old")
			testutil.WriteExecutable(t, old, "old")
			h.cfg.CommandSource = old
			on := true
			setup, err := h.Set(t.Context(), &pb.SetDevtoolsRequest{Terminal: &on})
			require.NoError(t, err)
			require.Empty(t, setup.ApplyError)
			alias := filepath.Join(userCommandDir(a), "lmx")
			before, err := os.Lstat(alias)
			require.NoError(t, err)
			switch problem {
			case "missing":
				require.NoError(t, os.Remove(old))
			case "not executable":
				require.NoError(t, os.Chmod(old, 0o600))
			case "unrelated executable":
				testutil.WriteExecutable(t, old, "other program")
			}
			h.cfg.CommandSource = filepath.Join(a.Home, "replacement")
			testutil.WriteExecutable(t, h.cfg.CommandSource, "new")
			require.NoError(t, h.RefreshOnStartup(t.Context()))
			after, err := os.Lstat(alias)
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, after))
			got, err := filepath.EvalSymlinks(alias)
			require.NoError(t, err)
			assert.Equal(t, h.cfg.CommandSource, got)
		})
	}
}
