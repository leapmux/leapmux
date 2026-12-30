package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/stretchr/testify/require"
)

func TestScratchWindowsPublication(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"scratch", "folder", scratchMetadataDir} {
		for _, failure := range []string{"swap", "collision"} {
			t.Run(level+"/"+failure, func(t *testing.T) {
				t.Parallel()
				testScratchWindowsHandoffFailure(t, level, failure)
			})
		}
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

func testScratchWindowsHandoffFailure(t *testing.T, level, failure string) {
	t.Helper()
	svc, dispatcher, writer := setupTestService(t)
	svc.PublishTab = func(context.Context, *pb.TabPublication) (*pb.PublishTabResponse, error) {
		panic("a failed Scratch handoff must not publish")
	}
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		panic("a failed Scratch handoff must not launch")
	}

	var staging, destination string
	var expected []string
	var collision error
	svc.scratchMarkerHooks = &markerHooks{Move: func(from, to string) error {
		leaf := filepath.Base(to)
		if level != leaf && (level != "folder" || !id.IsGenerated(leaf)) {
			return atomicfile.RenameNoReplace(from, to)
		}
		staging, destination = from, to
		names, err := readWindowsTestEntries(filepath.Dir(staging))
		if err != nil {
			return err
		}
		expected = slices.DeleteFunc(names, func(name string) bool { return name == filepath.Base(staging) })
		expected = append(expected, leaf)
		if failure == "collision" {
			if err := os.Mkdir(to, 0700); err != nil {
				return err
			}
			collision = atomicfile.RenameNoReplace(from, to)
			return collision
		}
		if err := atomicfile.RenameNoReplace(from, to); err != nil {
			return err
		}
		if err := os.Rename(to, to+"-original"); err != nil {
			return err
		}
		expected = append(expected, leaf+"-original")
		return os.Mkdir(to, 0700)
	}}

	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Launch: &pb.AgentLaunch{Scratch: true}, Creation: creationIntent("windows-scratch-failure")}, writer)
	require.Len(t, writer.rejections(), 1)
	require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, writer.rejections()[0].reason)
	require.Zero(t, countAgentRows(t, svc))
	rows, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: svc.RegisteredBy().String(), PageSize: 1})
	require.NoError(t, err)
	require.Empty(t, rows)

	require.NotEmpty(t, destination)
	if failure == "collision" {
		require.ErrorIs(t, collision, os.ErrExist)
	}
	parent := filepath.Dir(destination)
	entries, err := readWindowsTestEntries(parent)
	require.NoError(t, err)
	require.ElementsMatch(t, expected, entries)
	require.NoDirExists(t, staging)
	entries, err = readWindowsTestEntries(destination)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.NoError(t, os.Rename(destination, destination+"-released"))
	if failure == "swap" {
		require.NoError(t, os.Rename(destination+"-original", destination))
	}
	if level != "scratch" {
		require.NoError(t, os.Rename(parent, parent+"-released"))
	}
	if level == scratchMetadataDir {
		base := filepath.Dir(parent)
		require.NoError(t, os.Rename(base, base+"-released"))
	}
}

func readWindowsTestEntries(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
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

func TestWorktreeMarkerWindowsPointerPaths(t *testing.T) {
	t.Parallel()
	for _, long := range []bool{false, true} {
		name := "extended"
		if long {
			name = "long"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			parent := t.TempDir()
			dir := filepath.Join(parent, "topic")
			// Git for Windows limits GIT_DIR during worktree add and
			// processes -C before reading core.longpaths. After moving
			// the checkout, query Git through the common directory.
			run(t, repo, "git", "worktree", "add", "-b", "topic", dir)
			info, err := queryGitPathInfo(t.Context(), dir)
			require.NoError(t, err)
			if long {
				parent = filepath.Join(parent, strings.Repeat("p", 140), strings.Repeat("q", 140))
				require.NoError(t, os.MkdirAll(parent, 0700))
				moved := filepath.Join(parent, "topic")
				require.NoError(t, os.Rename(dir, moved))
				dir, err = nativeDirectory(moved)
				require.NoError(t, err)
				require.Greater(t, len(dir), 260)
				backlink := filepath.ToSlash(filepath.Join(dir, ".git")) + "\n"
				require.NoError(t, os.WriteFile(filepath.Join(info.GitDir, "gitdir"), []byte(backlink), 0600))
				entries, err := (gitutil.Repository{GitDir: info.CommonDir}).Worktrees(t.Context())
				require.NoError(t, err)
				require.Len(t, entries, 2)
				require.Equal(t, info.BranchName, entries[1].Branch)
				info.TopLevel, err = nativeDirectory(filepath.FromSlash(entries[1].Path))
				require.NoError(t, err)
				require.Equal(t, dir, info.TopLevel)
			} else {
				writeWindowsWorktreePointers(t, info, gitutil.ExtendedDirectoryPath(info.GitDir), gitutil.ExtendedDirectoryPath(filepath.Join(info.TopLevel, ".git")))
			}
			sel, err := captureSelectedWorktree(info)
			require.NoError(t, err)
			require.NoError(t, sel.verify(info, false))
			writeWindowsWorktreePointers(t, info, gitutil.ExtendedDirectoryPath(info.GitDir), gitutil.ExtendedDirectoryPath(filepath.Join(info.TopLevel, ".git")))
			require.NoError(t, sel.verify(info, false))
		})
	}
}

func writeWindowsWorktreePointers(t *testing.T, info *gitPathInfo, forward, back string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(info.TopLevel, ".git"), []byte("gitdir: "+forward+"\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(info.GitDir, "gitdir"), []byte(back+"\n"), 0600))
}
