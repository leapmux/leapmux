package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/stretchr/testify/require"
)

func TestScratchWindowsPublication(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"scratch", "folder", ".leapmux"} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			var moved string
			hooks := &markerHooks{Move: func(from, to string) error {
				if err := atomicfile.RenameNoReplace(from, to); err != nil {
					return err
				}
				leaf := filepath.Base(to)
				if level == leaf || level == "folder" && id.IsGenerated(leaf) {
					moved = to
					if err := os.Rename(to, to+"-old"); err != nil {
						return err
					}
					return os.Mkdir(to, 0700)
				}
				return nil
			}}
			_, err := svc.createScratchWithHooks(t.Context(), svc.RegisteredBy(), hooks)
			require.Error(t, err)
			require.NotEmpty(t, moved)
			require.DirExists(t, moved+"-old")
			entries, err := os.ReadDir(moved)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
	svc, _, _ := setupTestService(t)
	hooks := &markerHooks{before: func(op, path string) error {
		if op == "publish" {
			parent := filepath.Dir(path)
			require.Error(t, os.Rename(parent, parent+"-moved"))
			if filepath.Base(path) == "scratch-token" {
				child := filepath.Dir(parent)
				require.Error(t, os.Rename(child, child+"-moved"))
			}
		}
		return nil
	}}
	a, err := svc.createScratchWithHooks(t.Context(), svc.RegisteredBy(), hooks)
	require.NoError(t, err)
	require.Equal(t, a.path, a.childGuard.Path())
	require.Equal(t, filepath.Join(a.path, ".leapmux"), a.metadataGuard.Path())
	a.finish(&creationOperation{})
	require.NoDirExists(t, a.path)
	require.NoError(t, os.Rename(filepath.Dir(a.path), filepath.Dir(a.path)+"-moved"))
}

func TestWorktreeMarkerWindowsPublication(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"swap", "collision", "unsafe", "success"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			_, wt, info, key := nativeRemovalFixture(t)
			admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
			require.NoError(t, err)
			admin.hooks = &markerHooks{Move: func(from, to string) error {
				switch phase {
				case "swap":
					if err := atomicfile.RenameNoReplace(from, to); err != nil {
						return err
					}
					if err := os.Rename(to, to+"-old"); err != nil {
						return err
					}
					return os.Mkdir(to, 0700)
				case "collision":
					require.NoError(t, os.Mkdir(to, 0700))
				case "unsafe":
					require.NoError(t, os.WriteFile(to, nil, 0600))
				}
				return atomicfile.RenameNoReplace(from, to)
			}, before: func(op, path string) error {
				if op == "publish" {
					dir := filepath.Dir(path)
					require.Error(t, os.Rename(dir, dir+"-moved"))
				}
				return nil
			}}
			_, err = publishWorktreeMarker(admin, "worktree-id", id.Generate(), true)
			if phase == "swap" || phase == "unsafe" {
				require.Error(t, err)
				require.NoFileExists(t, filepath.Join(info.GitDir, "leapmux", "worktree-id"))
			} else {
				require.NoError(t, err)
				name := newRemovalMarkerName(wt, key)
				_, err = publishWorktreeMarker(admin, name, id.Generate(), false)
				require.NoError(t, err)
				_, err = publishWorktreeMarker(admin, name, id.Generate(), false)
				require.ErrorIs(t, err, os.ErrExist)
			}
			admin.close()
			run(t, wt.RepoRoot, "git", "worktree", "remove", wt.WorktreePath)
			require.NoDirExists(t, info.GitDir)
		})
	}
}

func TestWorktreeMarkerWindowsJunction(t *testing.T) {
	t.Parallel()
	svc, wt, info, key := nativeRemovalFixture(t)
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), wt, key)
	require.NoError(t, err)
	markerDir := filepath.Join(info.GitDir, "leapmux")
	checkJunction := func(path string) {
		require.NoError(t, os.Rename(path, path+"-keep"))
		if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", path, path+"-keep").CombinedOutput(); err != nil {
			t.Skip(string(out))
		}
	}
	checkJunction(markerDir)
	_, err = readVerifiedRemovalWorktree(t.Context(), wt, identity)
	require.Error(t, err)
	require.Error(t, releaseWorktreeRemovalIdentity(identity))
	require.FileExists(t, filepath.Join(markerDir+"-keep", identity.MarkerName))
	_, err = svc.captureWorktreeRemovalIdentity(t.Context(), wt, key)
	require.Error(t, err)
	a := retainedScratch(t, svc)
	meta := filepath.Join(a.path, ".leapmux")
	checkJunction(meta)
	require.Error(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), a.row.ScratchID, a.path))
	require.FileExists(t, filepath.Join(meta+"-keep", "scratch-token"))
}
