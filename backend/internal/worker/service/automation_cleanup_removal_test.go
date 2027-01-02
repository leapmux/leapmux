package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// The Worker or the machine stops after a step of the deletion of a worktree. The trash says that a cleanup began, and the
// next one does the rest.
func TestAutomationCleanup_AStopDuringTheDeletionOfAWorktree(t *testing.T) {
	t.Parallel()
	forget := func(t *testing.T, repo string) { git(t, repo, "worktree", "prune") }
	for name, tc := range map[string]struct {
		stop func(t *testing.T, repo string, folder db.AutomationRun)
		// branches must exist afterwards, except the one of the repository.
		branches []string
		// stands is a new worktree at the path.
		stands bool
	}{
		"after the move":      {stop: func(*testing.T, string, db.AutomationRun) {}},
		"after Git forgot it": {stop: func(t *testing.T, repo string, _ db.AutomationRun) { forget(t, repo) }},
		"after a part of the files": {stop: func(t *testing.T, repo string, run db.AutomationRun) {
			forget(t, repo)
			require.NoError(t, os.Remove(filepath.Join(trashOf(run.Folders[0]), ".git")))
		}},
		"after all files": {stop: func(t *testing.T, repo string, run db.AutomationRun) {
			forget(t, repo)
			require.NoError(t, os.RemoveAll(trashOf(run.Folders[0])))
			require.NoError(t, os.Mkdir(trashOf(run.Folders[0]), 0o755))
		}},
		"after the branch": {stop: func(t *testing.T, repo string, run db.AutomationRun) {
			forget(t, repo)
			git(t, repo, "branch", "-D", run.Branch)
		}},
		"after the move, and the user made a new worktree there": {stands: true, branches: []string{"of-the-user"}, stop: func(t *testing.T, repo string, run db.AutomationRun) {
			git(t, repo, "worktree", "add", "--force", "-b", "of-the-user", run.Folders[0].Worktree)
		}},
		"after the move, and the user deleted the repository": {stop: func(t *testing.T, repo string, _ db.AutomationRun) {
			require.NoError(t, os.Rename(repo, repo+"-deleted"))
		}, branches: []string{"the own one"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			main := git(t, repo, "branch", "--show-current")
			f, run := oldRunInWorktree(t, repo, func(worktree string) {
				writeIn(t, worktree, "sub/new.txt", "deleted already, as far as the cleanup knows")
			})
			trash := trashOf(run.Folders[0])
			require.NoError(t, os.Rename(run.Folders[0].Worktree, trash))
			tc.stop(t, repo, run)
			f.cleansUp(t)
			assert.NoDirExists(t, trash)
			after := f.byID(t, run.ID)
			assert.Empty(t, after.Folders)
			assert.True(t, after.CleanedAt.Valid)
			assert.Equal(t, tc.stands, isThere(run.Folders[0].Worktree))
			if _, err := os.Stat(repo); err != nil {
				repo += "-deleted"
			}
			for i := range tc.branches {
				if tc.branches[i] == "the own one" {
					tc.branches[i] = run.Branch
				}
			}
			assert.ElementsMatch(t, append(tc.branches, main), strings.Fields(git(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")))
		})
	}
}

// Something else is at the path of the trash. The cleanup deletes nothing of it, and it says so.
func TestAutomationCleanup_ATrashOfSomebodyElse(t *testing.T) {
	t.Parallel()
	link := func(relative bool, target func(t *testing.T, repo, parent string) string) func(*testing.T, string, string) string {
		return func(t *testing.T, repo, trash string) string {
			if runtime.GOOS == "windows" {
				t.Skip("a symbolic link needs a right on Windows")
			}
			dir := target(t, repo, filepath.Dir(trash))
			to := dir
			if relative {
				var err error
				to, err = filepath.Rel(filepath.Dir(trash), dir)
				require.NoError(t, err)
			}
			require.NoError(t, os.Symlink(to, trash))
			return dir
		}
	}
	worktreeOfUser := func(t *testing.T, repo, parent string) string {
		git(t, repo, "worktree", "add", "-b", "of-the-user", filepath.Join(parent, "of-the-user"))
		return filepath.Join(parent, "of-the-user")
	}
	elsewhere := func(t *testing.T, _, _ string) string { return t.TempDir() }
	for name, tc := range map[string]struct {
		// put puts something there, and returns a folder that must keep its files.
		put func(t *testing.T, repo, trash string) string
		// gone: the worktree of the run is gone already.
		gone bool
	}{
		"a relative link to a worktree of the user": {put: link(true, worktreeOfUser)},
		"a link to a worktree of the user":          {put: link(false, worktreeOfUser)},
		"a link to a folder elsewhere":              {put: link(false, elsewhere)},
		"a link, and the worktree is gone":          {put: link(true, worktreeOfUser), gone: true},
		"a file": {put: func(t *testing.T, _, trash string) string {
			writeIn(t, filepath.Dir(trash), filepath.Base(trash), "of somebody")
			return t.TempDir()
		}},
		"a folder, while the worktree stands": {put: func(t *testing.T, _, trash string) string {
			writeIn(t, trash, "notes.md", "of somebody")
			return trash
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			folder := run.Folders[0]
			kept := tc.put(t, repo, trashOf(folder))
			writeIn(t, kept, "work.txt", "only here")
			if tc.gone {
				git(t, repo, "worktree", "remove", folder.Worktree)
			}
			for range 2 {
				f.cleansUp(t)
				assert.FileExists(t, filepath.Join(kept, "work.txt"))
				assert.True(t, isThere(trashOf(folder)))
				assert.Equal(t, !tc.gone, isThere(folder.Worktree))
				after := f.byID(t, run.ID)
				require.Len(t, after.Folders, 1)
				assert.Equal(t, "something else is at "+trashOf(folder), after.Folders[0].Kept)
				assert.False(t, after.Folders[0].StaysForGood || after.CleanedAt.Valid)
			}
		})
	}
}

// The machine stops after the move, and then the run is no old one any more. The move decided about the worktree, so a
// cleanup finishes it.
func TestAutomationCleanup_ATrashOfARunThatStays(t *testing.T) {
	t.Parallel()
	for name, decide := range map[string]func(t *testing.T, f *cleanupFixture, run db.AutomationRun){
		"a larger number": func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) { f.keeps(t, 100) },
		"0":               func(t *testing.T, f *cleanupFixture, _ db.AutomationRun) { f.keeps(t, 0) },
		"the user goes on with the run": func(t *testing.T, f *cleanupFixture, run db.AutomationRun) {
			f.exec(t, `UPDATE automation_runs SET user_input_at = started_at, released_at = NULL WHERE id = ?`, run.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			folder := run.Folders[0]
			require.NoError(t, os.Rename(folder.Worktree, trashOf(folder)))
			lock := ".git/refs/heads/" + folder.Branch + ".lock"
			writeIn(t, repo, lock, "") // The first try fails.
			decide(t, f, run)
			for range 2 {
				f.cleansUp(t)
				after := f.byID(t, run.ID)
				require.Len(t, after.Folders, 1)
				assert.Contains(t, after.Folders[0].Kept, "LeapMux could not delete its branch: ")
			}
			require.NoError(t, os.Remove(filepath.Join(repo, lock)))
			f.cleansUp(t)
			assert.NoDirExists(t, trashOf(folder))
			assert.Empty(t, f.byID(t, run.ID).Folders)
			assert.False(t, f.byID(t, run.ID).CleanedAt.Valid, "the run itself stays")
			assert.True(t, f.agentIsOpen(t, run.AgentID))
		})
	}
}

// A clone in a folder that Git ignores is only one more ignored file, so it goes with the worktree, also with its commits.
// Every other repository keeps the worktree, and so does an ignored one that something outside of the worktree needs.
func TestAutomationCleanup_ARepositoryInAWorktree(t *testing.T) {
	t.Parallel()
	clone := func(t *testing.T, dir string) string {
		git(t, initRepo(t), "clone", ".", dir)
		testutil.PinGitTestConfig(t, dir)
		commitIn(t, dir, "only-here.txt")
		return dir
	}
	const notInspected = " (its contents were not inspected)"
	for name, tc := range map[string]struct {
		repo   func(t *testing.T, repo string)
		act    func(t *testing.T, repo, worktree string)
		reason string // Empty: it goes.
	}{
		"in an ignored folder": {act: func(t *testing.T, _, worktree string) { clone(t, filepath.Join(worktree, "build/_deps/lib-src")) }},
		"in a folder that the user ignores everywhere": {
			repo: func(t *testing.T, repo string) {
				ignore := filepath.Join(t.TempDir(), "ignore")
				require.NoError(t, os.WriteFile(ignore, []byte("vendor-cache/\n"), 0o600))
				git(t, repo, "config", "core.excludesFile", ignore)
			},
			act: func(t *testing.T, _, worktree string) { clone(t, filepath.Join(worktree, "vendor-cache/lib")) },
		},
		"a bare one in an ignored folder": {act: func(t *testing.T, _, worktree string) {
			git(t, initRepo(t), "clone", "--bare", ".", filepath.Join(worktree, "build/lib.git"))
		}},
		"in an ignored folder, with a submodule and a worktree of its own": {act: func(t *testing.T, _, worktree string) {
			lib := clone(t, filepath.Join(worktree, "build/lib"))
			addLocalSubmoduleForTest(t, lib, "third_party/zlib")
			git(t, lib, "worktree", "add", "--detach", filepath.Join(worktree, "build/lib-worktree"))
		}},
		"in a folder that Git does not ignore": {
			reason: `1 changed file, Nested Git checkout "third_party/lib"` + notInspected,
			act:    func(t *testing.T, _, worktree string) { clone(t, filepath.Join(worktree, "third_party/lib")) },
		},
		"a submodule in an ignored folder": {
			reason: `Initialized submodule "build/lib"` + notInspected,
			repo: func(t *testing.T, repo string) {
				git(t, repo, "rm", "--cached", ".gitignore")
				require.NoError(t, os.Remove(filepath.Join(repo, ".gitignore")))
				addLocalSubmoduleForTest(t, repo, "build/lib")
				writeIn(t, repo, ".gitignore", "build/\n")
				git(t, repo, "add", ".gitignore")
				git(t, repo, "commit", "-m", "ignore the folder of the submodule")
			},
			act: func(t *testing.T, _, worktree string) { testutil.CheckoutLocalSubmodule(t, worktree, "build/lib") },
		},
		"a worktree of another repository in an ignored folder": {
			reason: `Nested Git checkout "build/theirs"` + notInspected,
			act: func(t *testing.T, _, worktree string) {
				git(t, initRepo(t), "worktree", "add", "--detach", filepath.Join(worktree, "build/theirs"))
				commitIn(t, filepath.Join(worktree, "build/theirs"), "only-here.txt")
			},
		},
		"in an ignored folder, with a worktree outside": {
			reason: `Nested Git checkout "build/lib"` + notInspected,
			act: func(t *testing.T, _, worktree string) {
				lib := clone(t, filepath.Join(worktree, "build/lib"))
				git(t, lib, "worktree", "add", "-b", "elsewhere", filepath.Join(t.TempDir(), "elsewhere"))
			},
		},
		"in an ignored folder, with its Git directory outside": {
			reason: `Nested Git checkout "build/lib"` + notInspected,
			act: func(t *testing.T, _, worktree string) {
				store, lib := filepath.Join(t.TempDir(), "store.git"), filepath.Join(worktree, "build/lib")
				git(t, initRepo(t), "clone", "--separate-git-dir", store, ".", lib)
				git(t, lib, "config", "core.worktree", lib)
			},
		},
		"a broken one in an ignored folder": {
			reason: `Nested Git checkout "build/broken"` + notInspected,
			act: func(t *testing.T, _, worktree string) {
				writeIn(t, worktree, "build/broken/.git", "gitdir: /nowhere\n")
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			writeIn(t, repo, ".gitignore", "build/\n")
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-m", "files")
			if tc.repo != nil {
				tc.repo(t, repo)
			}
			f, run := oldRunInWorktree(t, repo, func(worktree string) { tc.act(t, repo, worktree) })
			worktree := run.Folders[0].Worktree
			info, err := queryGitPathInfo(t.Context(), worktree)
			require.NoError(t, err)
			needsForce := &worktreeForceRequiredError{}
			require.ErrorAs(t, f.svc.checkWorktreeRemovable(t.Context(), info, worktreeRemoval{path: worktree, keepBranch: true}), &needsForce, "the user must still force such a removal")
			f.cleansUp(t)
			after := f.byID(t, run.ID)
			assert.True(t, after.CleanedAt.Valid)
			if tc.reason == "" {
				assert.NoDirExists(t, worktree, "%+v", after.Folders)
				assert.False(t, hasBranch(t, repo, run.Branch))
				return
			}
			assert.DirExists(t, worktree)
			require.Len(t, after.Folders, 1)
			assert.Equal(t, tc.reason, after.Folders[0].Kept)
			assert.True(t, after.Folders[0].StaysForGood)
		})
	}
}

// When Git gives no answer about a repository, the cleanup must try again, and not keep the worktree for good.
func TestCheckoutsWithOwnWork_AFaultOfGit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := checkoutsWithOwnWork(ctx, initRepo(t), []string{"build/lib"})
	require.ErrorIs(t, err, context.Canceled)
}

// Each run of an Automation with Create New Branch creates a branch in the folder of the user. It goes with the old run,
// when something else has each of its commits. While it is checked out, the run waits, and the list says nothing.
func TestAutomationCleanup_TheBranchesInASharedFolder(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	spec := worktreeSpec(repo, "")
	spec.Launch.GitSetup = createBranchSetup("automation/deps", "")
	f := newCleanupFixture(t, spec)
	f.keeps(t, 1)
	main := git(t, repo, "branch", "--show-current")
	branches := map[string]string{}
	for _, id := range []string{"r001", "r002", "r003", "r004", "r005"} {
		run := f.starts(t, id)
		assert.Empty(t, run.Folders)
		assert.Equal(t, filepath.Join(repo, ".git"), run.BranchRepository)
		branches[id] = run.Branch
		switch id {
		case "r002":
			commitIn(t, repo, "work.txt")
		case "r003":
			git(t, repo, "commit", "--allow-empty", "-m", "merged")
			git(t, repo, "tag", "merged")
		}
		// The own agent of the run opens a helper, which also creates a branch.
		if id == "r001" {
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", repo, createBranchSetup("of-the-helper", ""))
		}
		f.ends(t, id)
		git(t, repo, "switch", main)
	}
	other := filepath.Join(t.TempDir(), "other")
	git(t, repo, "worktree", "add", other, branches["r004"])
	for range 2 {
		f.cleansUp(t)
		assert.ElementsMatch(t, []string{main, branches["r002"], branches["r004"], branches["r005"], "of-the-helper"},
			strings.Fields(git(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")))
		assert.Equal(t, []string{"r001", "r002", "r003"}, f.cleaned(t), "r004 waits, because its branch is checked out")
		assert.Empty(t, f.byID(t, "r004").Folders)
	}

	git(t, repo, "worktree", "remove", other)
	lock := ".git/refs/heads/" + branches["r004"] + ".lock"
	writeIn(t, repo, lock, "")
	f.cleansUp(t)
	assert.True(t, hasBranch(t, repo, branches["r004"]))
	assert.False(t, f.byID(t, "r004").CleanedAt.Valid)
	require.NoError(t, os.Remove(filepath.Join(repo, lock)))
	f.cleansUp(t)
	assert.False(t, hasBranch(t, repo, branches["r004"]))
	assert.Equal(t, []string{"r001", "r002", "r003", "r004"}, f.cleaned(t))

	// The user deletes the repository. Nothing is left to decide then.
	f.finished(t, "newer")
	require.NoError(t, os.RemoveAll(filepath.Join(repo, ".git")))
	f.cleansUp(t)
	assert.True(t, f.byID(t, "r005").CleanedAt.Valid)
}

// A file that LeapMux cannot delete stays in the trash with its reason, and each cleanup tries again.
func TestAutomationCleanup_AFileThatNobodyCanDelete(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("needs a file that its owner cannot delete")
	}
	repo := pathutil.Canonicalize(initRepo(t))
	writeIn(t, repo, ".gitignore", "cache/\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "files")
	f, run := oldRunInWorktree(t, repo, func(worktree string) { writeIn(t, worktree, "cache/of-root.log", "log") })
	protect := func(flag, path string) { require.NoError(t, exec.Command("chflags", flag, path).Run()) }
	protect("uchg", filepath.Join(run.Folders[0].Worktree, "cache/of-root.log"))
	rest := filepath.Join(trashOf(run.Folders[0]), "cache", "of-root.log")
	t.Cleanup(func() { _ = exec.Command("chflags", "nouchg", rest).Run() })
	for range 2 {
		f.cleansUp(t)
		after := f.byID(t, run.ID)
		require.Len(t, after.Folders, 1)
		assert.Equal(t, "LeapMux could not delete all of its files: "+filepath.Dir(rest)+": operation not permitted", after.Folders[0].Kept)
		assert.False(t, after.Folders[0].StaysForGood || after.CleanedAt.Valid)
		assert.FileExists(t, rest)
		assert.NoDirExists(t, run.Folders[0].Worktree)
		assert.NotContains(t, git(t, repo, "worktree", "list"), run.Branch)
	}
	protect("nouchg", rest)
	f.cleansUp(t)
	assert.NoDirExists(t, trashOf(run.Folders[0]))
	assert.False(t, hasBranch(t, repo, run.Branch))
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
}

// Go makes the folders of its module cache read-only. The cache goes with a worktree and with a scratch folder, and also
// when the user deletes the scratch folder.
func TestAutomationCleanup_ReadOnlyFolders(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"worktree", "scratch", "the user deletes the scratch"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			scratch := kind != "worktree"
			f, run, folder := oldRunWithFolder(t, scratch)
			cache := filepath.Join(folder, ".leapmux/tmp/gomod")
			writeIn(t, cache, "example.com/module@v1/sub/file.go", "package module")
			locked := []string{}
			for _, dir := range []string{"example.com/module@v1/sub", "example.com/module@v1", ""} {
				locked = append(locked, filepath.Join(cache, dir))
				require.NoError(t, os.Chmod(filepath.Join(cache, dir), 0o555))
			}
			if scratch {
				require.NoError(t, os.Chmod(locked[0], 0o000)) // Nobody can look into it either.
			}
			t.Cleanup(func() {
				for i := range locked {
					_ = os.Chmod(locked[len(locked)-1-i], 0o755)
				}
			})
			if kind == "the user deletes the scratch" {
				f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = ?`, run.AgentID)
				require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure,
					&leapmuxv1.DeleteScratchFolderRequest{ScratchId: run.Folders[0].ScratchID}))
				assert.NoDirExists(t, folder)
				return
			}
			f.cleansUp(t)
			assert.NoDirExists(t, folder)
			assert.Empty(t, f.byID(t, run.ID).Folders)
		})
	}
}

// Something is mounted in a scratch folder, such as the files of a server. Nothing of it goes, and nothing beside it either.
func TestAutomationCleanup_AMountInAScratchFolder(t *testing.T) {
	image := filepath.Join(t.TempDir(), "server.dmg")
	other := t.TempDir()
	do := func(name string, args ...string) {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	var mount, unmount func(at string)
	switch {
	case runtime.GOOS == "darwin":
		do("hdiutil", "create", "-size", "5m", "-fs", "HFS+", "-volname", "server", image)
		mount = func(at string) { do("hdiutil", "attach", "-nobrowse", "-mountpoint", at, image) }
		unmount = func(at string) {
			t.Helper()
			var out []byte
			var err error
			for range 15 {
				out, err = exec.Command("hdiutil", "detach", "-force", at).CombinedOutput()
				if err == nil {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
			require.NoError(t, err, "%s", out)
		}
	case runtime.GOOS == "linux" && os.Getuid() == 0 && exec.Command("mount", "--bind", other, other).Run() == nil:
		do("umount", other)
		mount = func(at string) { do("mount", "--bind", other, at) } // It has the same device, so only its number tells.
		unmount = func(at string) { do("umount", at) }
	default:
		t.Skip("needs the right to mount")
	}
	f, run, folder := oldRunWithFolder(t, true)
	at := filepath.Join(folder, "sub", "data")
	writeIn(t, folder, "a-first-file.txt", "beside the mount")
	require.NoError(t, os.MkdirAll(at, 0o755))
	mount(at)
	mounted := true
	t.Cleanup(func() {
		if mounted {
			unmount(at)
		}
	})
	writeIn(t, at, "of-the-server/customers.db", "only on the server")
	for range 2 {
		f.cleansUp(t)
		assert.FileExists(t, filepath.Join(at, "of-the-server/customers.db"))
		assert.FileExists(t, filepath.Join(folder, "a-first-file.txt"))
		after := f.byID(t, run.ID)
		require.Len(t, after.Folders, 1)
		assert.Equal(t, "LeapMux could not delete it: something is mounted at "+at+"; unmount it first", after.Folders[0].Kept)
		assert.False(t, after.Folders[0].StaysForGood)
	}
	refusals := callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure,
		&leapmuxv1.DeleteScratchFolderRequest{ScratchId: run.Folders[0].ScratchID})
	require.Len(t, refusals, 1)
	assert.Contains(t, refusals[0].message, "unmount it first")
	assert.FileExists(t, filepath.Join(at, "of-the-server/customers.db"))

	unmount(at)
	mounted = false
	f.cleansUp(t)
	assert.NoDirExists(t, folder)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
}

// A side chat continues after the tab of its agent closed. Windows moves no folder that a program works in.
func TestAutomationCleanup_ASideChatInTheWorktree(t *testing.T) {
	t.Parallel()
	f, run := oldRunInWorktree(t, pathutil.Canonicalize(initRepo(t)), nil)
	worktree := run.Folders[0].Worktree
	var causes []error
	answering := &sideChatRun{chatID: "chat", turnID: "turn", dir: worktree, cancel: func(cause error) { causes = append(causes, cause) }}
	require.NoError(t, f.svc.sideChats.admit(answering))

	trap := f.clock.Trap().AfterFunc(sideChatExitTag)
	defer trap.Close()
	done := make(chan struct{})
	go func() { defer close(done); f.engine().cleanUp(t.Context()) }()
	ctx := testutil.WallClockContext(t)
	trap.MustWait(ctx).MustRelease(ctx)
	trap.Close()
	f.clock.advanceInSteps(t, sideChatExitWait)
	awaitDeletion(t, done, "the cleanup waits for ever")
	after := f.byID(t, run.ID)
	require.Len(t, after.Folders, 1)
	assert.Equal(t, "a side chat in this folder is still stopping", after.Folders[0].Kept)
	assert.False(t, after.Folders[0].StaysForGood || after.Folders[0].DeletionFailed, "the next cleanup tries again")
	assert.DirExists(t, worktree)
	assert.NoDirExists(t, trashOf(run.Folders[0]))

	f.svc.sideChats.helperExited(answering)
	f.cleansUp(t)
	assert.NoDirExists(t, worktree)
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
	assert.Equal(t, []error{errSideChatFolderDeleted}, causes)
}

// Git left a lock file of the branch behind when it crashed. The worktree is gone, and the list says why the branch is not.
func TestAutomationCleanup_ALockOfTheBranchThatStays(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f, run := oldRunInWorktree(t, repo, nil)
	lock := ".git/refs/heads/" + run.Folders[0].Branch + ".lock"
	writeIn(t, repo, lock, "")
	for range 2 {
		f.cleansUp(t)
		after := f.byID(t, run.ID)
		require.Len(t, after.Folders, 1)
		assert.Contains(t, after.Folders[0].Kept, "LeapMux could not delete its branch: ")
		assert.Contains(t, after.Folders[0].Kept, "cannot lock ref")
		assert.False(t, after.Folders[0].StaysForGood || after.CleanedAt.Valid)
		assert.NoDirExists(t, run.Folders[0].Worktree)
		assert.True(t, hasBranch(t, repo, run.Branch))
	}
	require.NoError(t, os.Remove(filepath.Join(repo, lock)))
	f.cleansUp(t)
	assert.False(t, hasBranch(t, repo, run.Branch))
	assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
	assert.NoDirExists(t, trashOf(run.Folders[0]))
}

// The user copies the repository with its worktrees to another disk, or gets both back from a backup. Every file is new
// then, and the worktree is still the one of the run.
func TestAutomationCleanup_AWorktreeFromABackup(t *testing.T) {
	t.Parallel()
	for name, command := range map[string][]string{
		"rsync": {"rsync", "-a"},
		"tar":   {"sh", "-c", `mkdir "$2" && tar -C "$1" -cf - . | tar -C "$2" -xpf -`, "sh"},
		"cp":    {"cp", "-pR"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := exec.LookPath(command[0]); err != nil || runtime.GOOS == "windows" {
				t.Skip("needs " + command[0])
			}
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			for _, dir := range []string{repo, repo + "-worktrees"} {
				require.NoError(t, os.Rename(dir, dir+".old"))
				from := dir + ".old"
				if name == "rsync" {
					from += "/"
				}
				out, err := exec.Command(command[0], append(command[1:len(command):len(command)], from, dir)...).CombinedOutput()
				require.NoError(t, err, "%s", out)
			}
			require.Contains(t, git(t, repo, "worktree", "list"), run.Folders[0].Worktree)
			f.cleansUp(t)
			assert.NoDirExists(t, run.Folders[0].Worktree)
			assert.False(t, hasBranch(t, repo, run.Branch))
			assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
		})
	}
}

// The list of an Automation keeps each run with a folder that is still there, because nothing else knows that LeapMux
// created it. The line goes after the folder.
func TestAutomationCleanup_ALineStaysWithItsFolder(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		scratch bool
		// keeps lets the folder stay.
		keeps func(t *testing.T, f *cleanupFixture, run db.AutomationRun, folder string)
		// ends lets the folder go.
		ends func(t *testing.T, f *cleanupFixture, run db.AutomationRun, folder string)
	}{
		"for now": {
			keeps: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun, folder string) {
				createTerminalForPath(t, f.svc, "of-the-user", folder)
			},
			ends: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun, _ string) {
				f.exec(t, `UPDATE terminals SET closed_at = created_at WHERE id = 'of-the-user'`)
			},
		},
		"for good": {
			keeps: func(t *testing.T, _ *cleanupFixture, _ db.AutomationRun, folder string) {
				writeIn(t, folder, "result.txt", "only here")
			},
			ends: func(t *testing.T, f *cleanupFixture, _ db.AutomationRun, folder string) {
				git(t, f.spec(t).GetLaunch().GetWorkingDir(), "worktree", "remove", "--force", folder)
			},
		},
		"a failed run, and the user deletes the scratch folder": {
			scratch: true,
			keeps: func(t *testing.T, f *cleanupFixture, run db.AutomationRun, _ string) {
				f.exec(t, `UPDATE automation_runs SET `+runFailedAndEnded+` WHERE id = ?`, run.ID)
				f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = ?`, run.AgentID)
			},
			ends: func(t *testing.T, f *cleanupFixture, run db.AutomationRun, _ string) {
				require.Empty(t, callAs(t, f.d, userCaller(), leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure,
					&leapmuxv1.DeleteScratchFolderRequest{ScratchId: run.Folders[0].ScratchID}))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, run, folder := oldRunWithFolder(t, tc.scratch)
			tc.keeps(t, f, run, folder)
			f.exec(t, `INSERT INTO automation_runs (id, automation_id, event_id, status, title, agent_id, input_id, notify_when_done, started_at, ended_at, released_at, cleaned_at)
				WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
				SELECT printf('run-%04d', i), 'automation', 'event', 3, 'run', printf('agent-%04d', i), 'input', 0, '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z' FROM n`)
			f.finished(t, "newest")
			for range 2 {
				f.cleansUp(t)
				assert.Equal(t, run.Folders[0].TabID, f.byID(t, run.ID).Folders[0].TabID, "the line still knows the folder")
				assert.DirExists(t, folder)
			}
			changes := f.changes.Load()
			tc.ends(t, f, run, folder)
			f.cleansUp(t)
			assert.NoDirExists(t, folder)
			_, err := f.svc.Queries.GetAutomationRun(t.Context(), run.ID)
			require.Error(t, err, "the line goes with its folder")
			assert.Greater(t, f.changes.Load(), changes)
		})
	}
}

// The element of a folder that is gone leaves the list, also when the list is short. One that can come back stays.
func TestAutomationCleanup_ForgetsAFolderThatIsGone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act   func(t *testing.T, repo, worktree string)
		stays bool
	}{
		"nothing happened":    {act: func(*testing.T, string, string) {}, stays: true},
		"the user deleted it": {act: func(t *testing.T, _, worktree string) { require.NoError(t, os.RemoveAll(worktree)) }},
		"its disk is away": {act: func(t *testing.T, _, worktree string) {
			require.NoError(t, os.Rename(filepath.Dir(worktree), filepath.Dir(worktree)+"-away"))
		}, stays: true},
		"the user deleted it with others": {act: func(t *testing.T, repo, worktree string) {
			require.NoError(t, os.RemoveAll(filepath.Dir(worktree)))
			git(t, repo, "worktree", "prune")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, func(worktree string) { writeIn(t, worktree, "result.txt", "only here") })
			f.cleansUp(t)
			before := f.byID(t, run.ID)
			require.True(t, before.CleanedAt.Valid && before.Folders[0].StaysForGood)
			tc.act(t, repo, run.Folders[0].Worktree)
			f.cleansUp(t)
			if tc.stays {
				assert.Equal(t, before, f.byID(t, run.ID))
			} else {
				assert.Empty(t, f.byID(t, run.ID).Folders)
			}
		})
	}
}

// The name of a branch can be as long as the name of a folder can be. The trash has a name of its own.
func TestAutomationCleanup_ALongBranchName(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, sharedSpec(t))
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	nameLen := 240
	if runtime.GOOS == "windows" {
		// Windows caps the full path rather than only the final path component,
		// and Git plus atomicfile temp writes need headroom inside .git/worktrees/<name>/.
		nameLen = max(40, 180-len(repo)-len("-worktrees/fix/"))
	}
	branch := "fix/" + strings.Repeat("x", nameLen)
	f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", repo, createWorktreeSetup(branch, ""))
	run = f.ends(t, "r001")
	require.Len(t, run.Folders, 1)
	assert.Equal(t, ".leapmux-removing-helper", filepath.Base(trashOf(run.Folders[0])))
	require.DirExists(t, run.Folders[0].Worktree)
	f.finished(t, "newer")
	f.cleansUp(t)
	assert.NoDirExists(t, run.Folders[0].Worktree)
	assert.Empty(t, f.byID(t, run.ID).Folders)
	assert.False(t, hasBranch(t, repo, branch))
}

// The move of a worktree to its trash is one step. Whatever stands in the way before it, the worktree stays complete, and
// Git still knows it.
func TestRemoveLinkedWorktree_MovesTheWorktreeAway(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		// atCheck runs in the look at the worktree with this number.
		atCheck map[int]func(t *testing.T, cancel func(), worktree, trash string) error
		want    string // Empty: it moves.
	}{
		"nothing is in the way": {},
		"its caller ends before the removal": {want: "context canceled", atCheck: map[int]func(*testing.T, func(), string, string) error{
			1: func(_ *testing.T, cancel func(), _, _ string) error { cancel(); return nil },
		}},
		"another worktree stands there directly before it": {want: errAnotherWorktree.Error(), atCheck: map[int]func(*testing.T, func(), string, string) error{
			2: func(*testing.T, func(), string, string) error { return errAnotherWorktree },
		}},
		"somebody writes a file after the first look": {want: "uncommitted or untracked changes", atCheck: map[int]func(*testing.T, func(), string, string) error{
			2: func(t *testing.T, _ func(), worktree, _ string) error {
				writeIn(t, worktree, "late.txt", "only here")
				return nil
			},
		}},
		"the trash has files already": {want: "rename ", atCheck: map[int]func(*testing.T, func(), string, string) error{
			2: func(t *testing.T, _ func(), _, trash string) error {
				writeIn(t, trash, "of-somebody.txt", "only here")
				return nil
			},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := pathutil.Canonicalize(createWorktreeForTest(t, svc, repo, "old").WorkingDir)
			writeIn(t, worktree, ".leapmux/plans/plan.md", "Git ignores it")
			trash := worktree + "-trash"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			looks := 0
			_, err := svc.removeLinkedWorktree(ctx, worktreeRemoval{path: worktree, keepBranch: true, trash: trash, checkTarget: func(info *gitPathInfo) error {
				looks++
				assert.Equal(t, worktree, info.TopLevel)
				if act := tc.atCheck[looks]; act != nil {
					return act(t, cancel, worktree, trash)
				}
				return nil
			}})
			_, rowErr := svc.Queries.GetWorktreeByPath(t.Context(), worktree)
			assert.True(t, hasBranch(t, repo, "old"))
			if tc.want == "" {
				require.NoError(t, err)
				assert.NoDirExists(t, worktree)
				assert.FileExists(t, filepath.Join(trash, ".leapmux/plans/plan.md"), "the caller deletes the files")
				assert.NotContains(t, git(t, repo, "worktree", "list"), worktree)
				require.Error(t, rowErr, "its row is gone also")
				return
			}
			require.ErrorContains(t, err, tc.want)
			assert.FileExists(t, filepath.Join(worktree, ".leapmux/plans/plan.md"))
			assert.Equal(t, "old", git(t, worktree, "branch", "--show-current"), "the worktree still works")
			require.NoError(t, rowErr)
			if name == "the trash has files already" {
				assert.FileExists(t, filepath.Join(trash, "of-somebody.txt"))
			} else {
				assert.NoDirExists(t, trash)
			}
		})
	}
}
