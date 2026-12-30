package service

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

func writeIn(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func commitIn(t *testing.T, dir, name string) (commit string) {
	t.Helper()
	writeIn(t, dir, name, "the content of "+name+"\n")
	git(t, dir, "add", "--force", name)
	git(t, dir, "commit", "-m", "add "+name)
	return git(t, dir, "rev-parse", "HEAD")
}

// oldRunInWorktree returns a finished run whose agent worked in a new worktree. act does what the agent did there.
// Without another act, the next cleanup deletes the run.
func oldRunInWorktree(t *testing.T, repo string, act func(worktree string), opts ...setupOption) (*cleanupFixture, db.AutomationRun) {
	t.Helper()
	f := newCleanupFixture(t, worktreeSpec(repo, ""), opts...)
	f.keeps(t, 1)
	run := f.starts(t, "r001")
	if act != nil {
		act(run.Folders[0].Worktree)
	}
	run = f.ends(t, "r001")
	f.finished(t, "newer")
	return f, run
}

// The cleanup keeps each worktree with work that exists nowhere else, and it never looks at the worktree again: the user
// can work there from now on.
func TestAutomationCleanup_AWorktreeWithWorkStays(t *testing.T) {
	t.Parallel()
	const readme = "README.md"
	for name, tc := range map[string]struct {
		repo   func(t *testing.T, repo string)
		act    func(t *testing.T, repo, worktree string)
		reason string
		// has is a file that exists only in this worktree.
		has string
	}{
		"a changed file": {reason: "1 changed file", has: readme, act: func(t *testing.T, _, worktree string) {
			writeIn(t, worktree, readme, "changed")
		}},
		"new files": {reason: "3 changed files", has: "a/new.txt", act: func(t *testing.T, _, worktree string) {
			writeIn(t, worktree, "a/new.txt", "new")
			writeIn(t, worktree, "a/other.txt", "new")
			writeIn(t, worktree, "b.txt", "new")
		}},
		"a new file while the user hides new files": {reason: "1 changed file", has: "new.txt", act: func(t *testing.T, repo, worktree string) {
			git(t, repo, "config", "status.showUntrackedFiles", "no")
			writeIn(t, worktree, "new.txt", "new")
		}},
		"a squash that waits for its commit": {reason: "1 changed file", has: "feature.txt", act: func(t *testing.T, repo, worktree string) {
			own := git(t, worktree, "branch", "--show-current")
			git(t, worktree, "switch", "-c", "feature")
			commitIn(t, worktree, "feature.txt")
			git(t, worktree, "switch", own)
			git(t, worktree, "merge", "--squash", "feature")
			git(t, repo, "branch", "-D", "feature")
		}},
		"a commit on a detached HEAD": {reason: "1 commit that no branch has", has: "detached.txt", act: func(t *testing.T, _, worktree string) {
			git(t, worktree, "switch", "--detach")
			commitIn(t, worktree, "detached.txt")
		}},
		"both": {reason: "1 changed file, 2 commits that no branch has", has: "detached.txt", act: func(t *testing.T, _, worktree string) {
			git(t, worktree, "switch", "--detach")
			commitIn(t, worktree, "detached.txt")
			commitIn(t, worktree, "second.txt")
			writeIn(t, worktree, "new.txt", "new")
		}},
		"a submodule": {reason: `Initialized submodule "vendor/lib" (its contents were not inspected)`, has: "vendor/lib/.git",
			repo: func(t *testing.T, repo string) { addLocalSubmoduleForTest(t, repo, "vendor/lib") },
			act:  func(t *testing.T, _, worktree string) { testutil.CheckoutLocalSubmodule(t, worktree, "vendor/lib") },
		},
		"a file that Git does not compare": {reason: "The Git index hides tracked files (skip-worktree or assume-unchanged)", has: readme, act: func(t *testing.T, _, worktree string) {
			git(t, worktree, "update-index", "--assume-unchanged", readme)
			writeIn(t, worktree, readme, "changed")
		}},
		"a rebase that stopped with a stash of its own": {reason: "a rebase in it did not finish", has: readme, act: func(t *testing.T, _, worktree string) {
			commitIn(t, worktree, "one.txt")
			writeIn(t, worktree, readme, "only in the stash of the rebase")
			_, _ = gitutil.Output(t.Context(), worktree, "rebase", "--autostash", "--exec", "false", "HEAD~1")
			require.Empty(t, git(t, worktree, "status", "--porcelain"), "the changes are only in the stash of the rebase")
		}},
		"a lock": {reason: "This worktree is locked (the user needs it). Unlock it with `git worktree unlock` first", has: readme, act: func(t *testing.T, repo, worktree string) {
			git(t, repo, "worktree", "lock", "--reason", "the user needs it", worktree)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			writeIn(t, repo, readme, "the first version\n")
			writeIn(t, repo, ".gitignore", "ignored/\n")
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-m", "files")
			if tc.repo != nil {
				tc.repo(t, repo)
			}
			f, run := oldRunInWorktree(t, repo, func(worktree string) { tc.act(t, repo, worktree) })
			folder := run.Folders[0]
			head := git(t, folder.Worktree, "rev-parse", "HEAD")
			f.cleansUp(t)

			after := f.byID(t, run.ID)
			require.Len(t, after.Folders, 1)
			assert.Equal(t, tc.reason, after.Folders[0].Kept)
			assert.True(t, after.Folders[0].StaysForGood)
			assert.True(t, after.CleanedAt.Valid, "the cleanup is done with this run")
			assert.False(t, f.agentIsOpen(t, run.AgentID))
			assert.FileExists(t, filepath.Join(folder.Worktree, tc.has))
			assert.Equal(t, head, git(t, folder.Worktree, "rev-parse", "HEAD"))
			assert.True(t, hasBranch(t, repo, folder.Branch), "the branch stays with its worktree")

			// The user puts everything away and works on in this folder, without a tab of LeapMux.
			makesClean(t, repo, folder.Worktree)
			f.cleansUp(t)
			assert.DirExists(t, folder.Worktree)
			assert.Equal(t, after, f.byID(t, run.ID))
		})
	}
}

// makesClean makes a worktree clean, so the cleanup could delete it.
func makesClean(t *testing.T, repo, worktree string) {
	t.Helper()
	for _, args := range [][]string{
		{"rebase", "--quit"}, {"update-index", "--no-assume-unchanged", "README.md"}, {"reset", "--hard"}, {"clean", "-fdx"},
		{"submodule", "deinit", "--all", "--force"}, {"worktree", "unlock", worktree}, {"switch", "--detach", "HEAD"}, {"reset", "--hard", git(t, repo, "rev-parse", "HEAD")},
	} {
		_, _ = gitutil.Output(t.Context(), worktree, args...) // Most of them have nothing to do.
	}
}

// Nothing is lost with these worktrees, so they go. Each branch with commits that exist nowhere else stays.
func TestAutomationCleanup_AWorktreeWithoutItsOwnWorkGoes(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act func(t *testing.T, repo, worktree string)
		// branches has each branch that must exist afterwards, except the one of the repository.
		branches []string
		// own: the branch that LeapMux created stays also.
		own   bool
		check func(t *testing.T, repo string)
	}{
		"nothing happened": {},
		"files that Git ignores, also a plan": {act: func(t *testing.T, _, worktree string) {
			writeIn(t, worktree, "ignored/build.log", "only here")
			writeIn(t, worktree, ".leapmux/plans/plan.md", "only here")
		}},
		"a commit on its branch": {own: true, act: func(t *testing.T, _, worktree string) { commitIn(t, worktree, "work.txt") }},
		"a commit that main has also": {act: func(t *testing.T, repo, worktree string) {
			commit := commitIn(t, worktree, "work.txt")
			git(t, repo, "merge", "--ff-only", commit)
		}},
		"a commit that a tag has": {act: func(t *testing.T, repo, worktree string) {
			commitIn(t, worktree, "work.txt")
			git(t, worktree, "tag", "release")
		}},
		"a commit that a remote branch has": {act: func(t *testing.T, repo, worktree string) {
			commit := commitIn(t, worktree, "work.txt")
			git(t, repo, "update-ref", "refs/remotes/origin/work", commit)
		}},
		"a squash that somebody merged": {own: true, act: func(t *testing.T, repo, worktree string) {
			branch := git(t, worktree, "branch", "--show-current")
			commitIn(t, worktree, "work.txt")
			git(t, repo, "merge", "--squash", branch)
			git(t, repo, "commit", "-m", "squashed")
		}},
		"the agent went to a branch of its own": {branches: []string{"of-the-agent"}, act: func(t *testing.T, _, worktree string) {
			git(t, worktree, "switch", "-c", "of-the-agent")
			commitIn(t, worktree, "work.txt")
		}},
		"the agent went to a branch of its own without a commit": {branches: []string{"of-the-agent"}, act: func(t *testing.T, _, worktree string) {
			git(t, worktree, "switch", "-c", "of-the-agent")
		}},
		"another worktree has the branch": {own: true, act: func(t *testing.T, repo, worktree string) {
			branch := git(t, worktree, "branch", "--show-current")
			git(t, worktree, "switch", "--detach")
			git(t, repo, "worktree", "add", filepath.Join(t.TempDir(), "other"), branch)
		}},
		"a detached HEAD at a commit of main": {act: func(t *testing.T, _, worktree string) { git(t, worktree, "switch", "--detach") }},
		"the agent deleted the branch": {act: func(t *testing.T, repo, worktree string) {
			branch := git(t, worktree, "branch", "--show-current")
			git(t, worktree, "switch", "--detach")
			git(t, repo, "branch", "-D", branch)
		}},
		"a stash, which the repository keeps": {act: func(t *testing.T, _, worktree string) {
			writeIn(t, worktree, "new.txt", "in the stash")
			git(t, worktree, "stash", "push", "--include-untracked")
		}, check: func(t *testing.T, repo string) {
			assert.Equal(t, "in the stash", git(t, repo, "show", "stash@{0}^3:new.txt"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			writeIn(t, repo, ".gitignore", "ignored/\n")
			git(t, repo, "add", ".")
			git(t, repo, "commit", "-m", "files")
			f, run := oldRunInWorktree(t, repo, func(worktree string) {
				if tc.act != nil {
					tc.act(t, repo, worktree)
				}
			})
			f.cleansUp(t)
			after := f.byID(t, run.ID)
			assert.Empty(t, after.Folders)
			assert.True(t, after.CleanedAt.Valid)
			assert.NoDirExists(t, run.Folders[0].Worktree)
			assert.NotContains(t, git(t, repo, "worktree", "list"), run.Folders[0].Worktree, "Git knows it no more")
			want := append([]string{git(t, repo, "branch", "--show-current")}, tc.branches...)
			if tc.own {
				want = append(want, run.Branch)
			}
			assert.ElementsMatch(t, want, strings.Fields(git(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")))
			if tc.check != nil {
				tc.check(t, repo)
			}
		})
	}
}

// The path of a worktree can belong to somebody else now. Then the cleanup deletes nothing there, and also no branch.
func TestAutomationCleanup_ThePathOfAnotherWorktree(t *testing.T) {
	t.Parallel()
	removeWithGit := func(t *testing.T, repo, worktree string) { git(t, repo, "worktree", "remove", "--force", worktree) }
	for name, tc := range map[string]struct {
		act func(t *testing.T, f *cleanupFixture, repo, worktree string)
		// stands is a folder that must still be there with its files.
		stands func(worktree string) string
	}{
		"the user made one with Git": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			removeWithGit(t, repo, worktree)
			git(t, repo, "worktree", "add", "-b", "of-the-user", worktree)
		}},
		"the user made one with LeapMux": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			tab := agentTabIdent(f.byID(t, "r001").AgentID)
			f.hub.closes(tab)
			result := closeTabAndWait(t, f.svc, f.d, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
			require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval())
			git(t, repo, "worktree", "add", "-b", "of-the-user", worktree)
			_, err := f.svc.ensureTrackedWorktree(t.Context(), worktree)
			require.NoError(t, err)
		}},
		"a repository of its own": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			removeWithGit(t, repo, worktree)
			git(t, repo, "clone", repo, worktree)
		}},
		"a worktree of another repository": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			removeWithGit(t, repo, worktree)
			git(t, initRepo(t), "worktree", "add", "-b", "of-the-user", worktree)
		}},
		"an ordinary folder": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			removeWithGit(t, repo, worktree)
			require.NoError(t, os.Mkdir(worktree, 0o755))
		}},
		"an ordinary folder in another worktree": {act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
			removeWithGit(t, repo, worktree)
			parent := filepath.Dir(worktree)
			require.NoError(t, os.RemoveAll(parent))
			git(t, repo, "worktree", "add", "-b", "of-the-user", parent)
			require.NoError(t, os.Mkdir(worktree, 0o755))
		}},
		"the user moved it and left a link": {
			stands: func(worktree string) string { return worktree + "-moved" },
			act: func(t *testing.T, f *cleanupFixture, repo, worktree string) {
				if runtime.GOOS == "windows" {
					t.Skip("a symbolic link needs a right on Windows")
				}
				require.NoError(t, os.Rename(worktree, worktree+"-moved"))
				require.NoError(t, os.Symlink(worktree+"-moved", worktree))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			worktree := run.Folders[0].Worktree
			tc.act(t, f, repo, worktree)
			stands := worktree
			if tc.stands != nil {
				stands = tc.stands(worktree)
			}
			// Git ignores this file, so nothing else would keep the folder.
			writeIn(t, stands, ".leapmux/plans/plan.md", "of the user")
			branches := git(t, repo, "for-each-ref", "refs/heads/")
			for range 2 {
				f.cleansUp(t)
			}
			assert.FileExists(t, filepath.Join(stands, ".leapmux/plans/plan.md"))
			after := f.byID(t, run.ID)
			assert.Empty(t, after.Folders, "the worktree of the run is gone")
			assert.True(t, after.CleanedAt.Valid)
			assert.Equal(t, branches, git(t, repo, "for-each-ref", "refs/heads/"), "whoever deleted the worktree can have kept its branch")
		})
	}
}

// An agent deletes the worktree of its helper with Git, and a helper of a later run gets one with the same name. Each run
// has its own worktree, and each cleanup deletes only the one of its run.
func TestAutomationCleanup_TwoRunsWithTheSamePath(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, sharedSpec(t))
	f.keeps(t, 1)
	paths := []string{}
	for _, id := range []string{"r001", "r002"} {
		run := f.starts(t, id)
		f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper-"+id, repo, createWorktreeSetup("fix-login", ""))
		run = f.ends(t, id)
		require.Len(t, run.Folders, 1)
		paths = append(paths, run.Folders[0].Worktree)
		if id == "r001" {
			git(t, repo, "worktree", "remove", "--force", paths[0])
			git(t, repo, "branch", "-D", "fix-login")
		}
	}
	require.Equal(t, paths[0], paths[1])
	f.cleansUp(t)
	assert.True(t, f.byID(t, "r001").CleanedAt.Valid)
	assert.DirExists(t, paths[1])
	assert.True(t, hasBranch(t, repo, "fix-login"))
	require.False(t, f.byID(t, "r002").CleanedAt.Valid)

	f.finished(t, "newer")
	f.cleansUp(t)
	assert.True(t, f.byID(t, "r002").CleanedAt.Valid)
	assert.NoDirExists(t, paths[1])
	assert.False(t, hasBranch(t, repo, "fix-login"))
}

// The folder of the worktree or its repository can be away for a time, such as with an external disk. The cleanup tries
// again, and it deletes neither a file nor what Git knows about the worktree.
func TestAutomationCleanup_ADiskThatIsAway(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		away   func(repo, worktree string) string
		reason string
	}{
		"the disk of the worktrees":  {func(_, worktree string) string { return filepath.Dir(filepath.Dir(worktree)) }, keptDiskGone},
		"the disk of the repository": {func(repo, _ string) string { return repo }, "LeapMux could not delete it: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := pathutil.Canonicalize(initRepo(t))
			f, run := oldRunInWorktree(t, repo, nil)
			worktree := run.Folders[0].Worktree
			away := tc.away(repo, worktree)
			require.NoError(t, os.Rename(away, away+"-away"))
			f.cleansUp(t)
			after := f.byID(t, run.ID)
			require.Len(t, after.Folders, 1)
			assert.True(t, strings.HasPrefix(after.Folders[0].Kept, tc.reason), after.Folders[0].Kept)
			assert.False(t, after.Folders[0].StaysForGood)
			assert.False(t, after.CleanedAt.Valid)
			changes := f.changes.Load()
			f.cleansUp(t)
			assert.Equal(t, after, f.byID(t, run.ID))
			assert.Equal(t, changes, f.changes.Load(), "nothing changed, so the app reads nothing again")

			require.NoError(t, os.Rename(away+"-away", away))
			assert.Contains(t, git(t, repo, "worktree", "list"), filepath.ToSlash(worktree))
			require.Empty(t, git(t, worktree, "status", "--porcelain"))
			f.cleansUp(t)
			assert.NoDirExists(t, worktree)
			assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
			assert.Greater(t, f.changes.Load(), changes)
		})
	}
	t.Run("the user deleted the folder", func(t *testing.T) {
		t.Parallel()
		repo := pathutil.Canonicalize(initRepo(t))
		f, run := oldRunInWorktree(t, repo, nil)
		require.NoError(t, os.RemoveAll(run.Folders[0].Worktree))
		f.cleansUp(t)
		assert.Empty(t, f.byID(t, run.ID).Folders)
		assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
		assert.True(t, hasBranch(t, repo, run.Branch), "the cleanup did not delete the worktree, so the branch stays")
	})
	t.Run("the user deleted the folder of all worktrees, and Git forgot them", func(t *testing.T) {
		t.Parallel()
		repo := pathutil.Canonicalize(initRepo(t))
		f, run := oldRunInWorktree(t, repo, nil)
		require.NoError(t, os.RemoveAll(filepath.Dir(filepath.Dir(run.Folders[0].Worktree))))
		git(t, repo, "worktree", "prune")
		f.cleansUp(t)
		assert.Empty(t, f.byID(t, run.ID).Folders)
		assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
	})
}

// A tab of somebody else uses the folder. It stays with its reason, and after the close of the tab, the next cleanup
// deletes it.
func TestAutomationCleanup_AFolderThatAnotherTabUses(t *testing.T) {
	t.Parallel()
	terminalIn := func(dir string) func(*testing.T, *cleanupFixture, string) {
		return func(t *testing.T, f *cleanupFixture, folder string) {
			createTerminalForPath(t, f.svc, "of-the-user", filepath.Join(folder, dir))
		}
	}
	for name, tc := range map[string]struct {
		uses   func(t *testing.T, f *cleanupFixture, folder string)
		ends   func(t *testing.T, f *cleanupFixture)
		reason map[bool]string // By scratch. nil: keptInUse for both.
	}{
		"a terminal": {uses: terminalIn("")},
		"a terminal in a subfolder": {
			uses: func(t *testing.T, f *cleanupFixture, folder string) {
				require.NoError(t, os.Mkdir(filepath.Join(folder, "sub"), 0o755))
				terminalIn("sub")(t, f, folder)
			},
		},
		"a terminal in an archived workspace": {
			uses: func(t *testing.T, f *cleanupFixture, folder string) {
				terminalIn("")(t, f, folder)
				f.exec(t, `UPDATE terminals SET workspace_archived = 1 WHERE id = 'of-the-user'`)
			},
		},
		"an agent with an additional folder": {
			uses: func(t *testing.T, f *cleanupFixture, folder string) {
				seedAgentOpenedBy(t, f.svc, "of-the-user")
				f.exec(t, `UPDATE agents SET additional_dirs = json_array(?) WHERE id = 'of-the-user'`, folder)
			},
			ends: func(t *testing.T, f *cleanupFixture) {
				f.exec(t, `UPDATE agents SET closed_at = created_at WHERE id = 'of-the-user'`)
			},
		},
		"a tab that still stops": {
			uses: func(t *testing.T, f *cleanupFixture, folder string) {
				terminalIn("")(t, f, folder)
				_, err := f.svc.readTabCreationIdentity(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: "worker-1", TabID: "of-the-user"})
				require.NoError(t, err)
				f.exec(t, `UPDATE terminals SET closed_at = created_at WHERE id = 'of-the-user'`)
				f.exec(t, `UPDATE tab_creations SET teardown_pending = 1 WHERE tab_id = 'of-the-user'`)
			},
			ends: func(t *testing.T, f *cleanupFixture) {
				f.exec(t, `UPDATE tab_creations SET teardown_pending = 0 WHERE tab_id = 'of-the-user'`)
			},
			reason: map[bool]string{false: keptInUse}, // removeScratch waits for such a tab, which TestScratch covers.
		},
		"a worktree of a repository in it": {
			uses: func(t *testing.T, f *cleanupFixture, folder string) {
				clone := filepath.Join(folder, "clone")
				git(t, initRepo(t), "clone", ".", clone)
				outside := filepath.Join(t.TempDir(), "outside")
				git(t, clone, "worktree", "add", "-b", "outside", outside)
				createTerminalForPath(t, f.svc, "of-the-user", outside)
			},
			reason: map[bool]string{true: scratchRepositoryInUseBlock},
		},
	} {
		if tc.reason == nil {
			tc.reason = map[bool]string{true: keptInUse, false: keptInUse}
		}
		if tc.ends == nil {
			tc.ends = func(t *testing.T, f *cleanupFixture) {
				f.exec(t, `UPDATE terminals SET closed_at = created_at WHERE id = 'of-the-user'`)
			}
		}
		for scratch, reason := range tc.reason {
			t.Run(name+map[bool]string{true: "/scratch", false: "/worktree"}[scratch], func(t *testing.T) {
				t.Parallel()
				spec := scratchSpec()
				if !scratch {
					spec = worktreeSpec(initRepo(t), "")
				}
				f := newCleanupFixture(t, spec)
				f.keeps(t, 1)
				run := f.runs(t, "r001")
				f.finished(t, "newer")
				folder := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
				tc.uses(t, f, folder)
				f.cleansUp(t)
				after := f.byID(t, run.ID)
				require.Len(t, after.Folders, 1)
				assert.Equal(t, reason, after.Folders[0].Kept)
				assert.False(t, after.Folders[0].StaysForGood)
				assert.False(t, after.CleanedAt.Valid)
				assert.DirExists(t, folder)
				assert.False(t, f.agentIsOpen(t, run.AgentID))

				tc.ends(t, f)
				f.cleansUp(t)
				assert.NoDirExists(t, folder)
				after = f.byID(t, run.ID)
				assert.Empty(t, after.Folders)
				assert.True(t, after.CleanedAt.Valid)
			})
		}
	}
}

// The files and the pages that show only a folder of the run close with it, when they stand in the workspace of the
// Automation. Everything that can hold work of the user stays open, and the folder stays with it.
func TestAutomationCleanup_TheViewsOfAFolder(t *testing.T) {
	t.Parallel()
	const file, page = leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_BROWSER
	view := func(kind leapmuxv1.TabType, path, dir, opener string) *leapmuxv1.TabPayload {
		if kind == file {
			return fileTabPayload(path, dir)
		}
		payload := browserTabPayload("http://localhost:5173/", opener, "")
		payload.WorkingDir = dir
		return payload
	}
	for name, tc := range map[string]struct {
		kind leapmuxv1.TabType
		// The folder of the run is "" here. A page has only dir.
		path, dir string
		opener    string // "own": the agent of the run.
		arrange   func(t *testing.T, f *cleanupFixture)
		stays     bool
	}{
		"a file":                         {kind: file, path: "out/report.md"},
		"a file with an outer folder":    {kind: file, path: "report.md", dir: "elsewhere", stays: true},
		"a file outside of the folder":   {kind: file, path: "elsewhere/notes.md", stays: true},
		"a pinned file":                  {kind: file, path: "report.md", arrange: func(t *testing.T, f *cleanupFixture) { f.hub.pin(t, "view", true) }, stays: true},
		"a file in another workspace":    {kind: file, path: "report.md", arrange: func(t *testing.T, f *cleanupFixture) { f.hub.moveTo(t, "view", "of-the-user") }, stays: true},
		"a page of the agent of the run": {kind: page, opener: "own"},
		"a page of an opened terminal":   {kind: page, opener: "terminal"},
		"a page of the user":             {kind: page, stays: true},
		"a page of an ordinary agent":    {kind: page, opener: "ordinary", stays: true},
		"a page that the user took over": {kind: page, opener: "own", stays: true, arrange: func(t *testing.T, f *cleanupFixture) {
			f.svc.Browsers = newFakeBrowserManager(f.svc)
			_, err := f.svc.Browsers.Session(t.Context(), browser.SessionKey{UserID: f.svc.RegisteredBy(), TabID: "view"})
			require.NoError(t, err)
			f.svc.registeredBrowserSession(f.svc.RegisteredBy(), "view").SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.keeps(t, 1)
			run := f.starts(t, "r001")
			f.opens(t, agentTabCaller(run.AgentID), tabOfTerminal, "terminal", t.TempDir(), nil)
			run = f.ends(t, "r001")
			f.finished(t, "newer")
			seedAgentOpenedBy(t, f.svc, "ordinary")
			folder, elsewhere := requireAgentRow(t, f.svc, run.AgentID).WorkingDir, t.TempDir()
			place := func(path string) string {
				if rest, outside := strings.CutPrefix(path, "elsewhere"); outside {
					return filepath.Join(elsewhere, rest)
				}
				return filepath.Join(folder, path)
			}
			writeIn(t, folder, "out/report.md", "the result")
			opener := tc.opener
			if opener == "own" {
				opener = run.AgentID
			}
			payload, err := proto.Marshal(view(tc.kind, place(tc.path), place(tc.dir), opener))
			require.NoError(t, err)
			require.NoError(t, f.svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
				UserID: "user-1", TabID: "view", TabType: int64(tc.kind), Payload: payload, WorkingDir: place(tc.dir),
			}))
			f.hub.has(&leapmuxv1.TabIdent{TabType: tc.kind, TabId: "view"})
			if tc.arrange != nil {
				tc.arrange(t, f)
			}
			f.cleansUp(t)
			_, err = f.svc.Queries.GetWorkerTabPayload(t.Context(), db.GetWorkerTabPayloadParams{UserID: "user-1", TabID: "view"})
			after := f.byID(t, run.ID)
			if !tc.stays {
				require.ErrorIs(t, err, sql.ErrNoRows)
				assert.NotContains(t, f.hub.open(), "view")
				assert.NoDirExists(t, folder)
				assert.True(t, after.CleanedAt.Valid)
				return
			}
			require.NoError(t, err, "the view stays")
			assert.Contains(t, f.hub.open(), "view")
			assert.DirExists(t, folder)
			assert.Equal(t, keptInUse, after.Folders[0].Kept)
			assert.False(t, after.CleanedAt.Valid)
		})
	}
}

// A registration for another user leaves the files of the earlier one behind. The cleanup neither closes nor counts them,
// and an unknown owner has none.
func TestAutomationCleanup_TheViewsOfAnotherOwner(t *testing.T) {
	t.Parallel()
	f := newCleanupFixture(t, scratchSpec())
	run := f.runs(t, "r001")
	folder := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
	for _, user := range []string{"user-1", "user-2"} {
		require.NoError(t, f.svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
			UserID: user, TabID: "of-" + user, TabType: int64(leapmuxv1.TabType_TAB_TYPE_FILE),
			Payload: mustMarshalFilePayload(filepath.Join(folder, "report.md"), folder), WorkingDir: folder,
		}))
		f.hub.has(fileTabIdent("of-" + user))
	}
	for _, tc := range []struct {
		owner userid.UserID
		want  []string
	}{
		{userid.MustNew("user-1"), []string{"of-user-1"}},
		{userid.MustNew("user-2"), []string{"of-user-2"}},
		{userid.UserID{}, []string{}},
	} {
		views, err := f.engine().viewsOfFolder(t.Context(), tc.owner, &run, workspaceOfRuns, folder)
		require.NoError(t, err)
		ids := []string{}
		for _, view := range views {
			ids = append(ids, view.GetTabId())
		}
		assert.Equal(t, tc.want, ids)
	}
}

// Each folder that the opened agents and terminals created goes with the run, or it stays with the title of its tab. A
// folder that a tab only used stays, and nobody asks about it.
func TestAutomationCleanup_TheFoldersOfTheOpenedAgents(t *testing.T) {
	t.Parallel()
	repo := pathutil.Canonicalize(initRepo(t))
	f := newCleanupFixture(t, sharedSpec(t))
	f.keeps(t, 1)
	shared := f.spec(t).GetLaunch().GetWorkingDir()
	existing := filepath.Join(t.TempDir(), "existing")
	git(t, repo, "worktree", "add", "-b", "existing", existing)
	run := f.starts(t, "r001")
	require.Empty(t, run.Folders)
	own := agentTabCaller(run.AgentID)
	f.opens(t, own, tabOfAgent, "clean", repo, createWorktreeSetup("clean", ""))
	f.opens(t, own, tabOfAgent, "changed", repo, createWorktreeSetup("changed", ""))
	f.opens(t, own, tabOfTerminal, "terminal", repo, createWorktreeSetup("terminal", ""))
	f.opens(t, own, tabOfAgent, "uses", repo, useWorktreePathSetup(existing))
	method, request := scratchCreationRequest(tabOfTerminal, creationIntent("scratch"))
	f.asks(t, own, method, request)
	f.exec(t, `UPDATE agents SET title = 'Load test' WHERE id = 'changed'`)
	f.exec(t, `UPDATE terminals SET title = 'Build' WHERE id = 'terminal'`)
	run = f.ends(t, "r001")
	require.Len(t, run.Folders, 4)
	paths := map[string]string{}
	for _, folder := range run.Folders {
		paths[folder.TabID] = folder.Worktree
	}
	scratch, err := f.svc.Queries.GetTerminal(t.Context(), "scratch")
	require.NoError(t, err)
	writeIn(t, paths["changed"], "result.txt", "only here")
	writeIn(t, paths["terminal"], "result.txt", "only here")
	f.finished(t, "newer")

	f.cleansUp(t)
	after := f.byID(t, run.ID)
	assert.True(t, after.CleanedAt.Valid)
	kept := map[string]string{}
	for _, folder := range after.Folders {
		assert.Equal(t, "1 changed file", folder.Kept)
		kept[folder.Title] = folder.Worktree
	}
	assert.Equal(t, map[string]string{"Load test": paths["changed"], "Build": paths["terminal"]}, kept)
	assert.FileExists(t, filepath.Join(paths["changed"], "result.txt"))
	assert.NoDirExists(t, paths["clean"])
	assert.NoDirExists(t, scratch.WorkingDir)
	assert.DirExists(t, shared, "a shared folder belongs to nobody")
	assert.DirExists(t, existing)
	assert.True(t, hasBranch(t, repo, "existing") && hasBranch(t, repo, "changed") && !hasBranch(t, repo, "clean"))
	for _, id := range []string{"clean", "changed", "uses"} {
		assert.False(t, f.agentIsOpen(t, id), id)
	}
}

// The agent of a run clones a repository into its scratch folder, and its helper works in a worktree of this clone. The
// helper left work, so its worktree stays, and with it the scratch folder.
func TestAutomationCleanup_AScratchFolderWithAWorktreeThatStays(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act    func(t *testing.T, f *cleanupFixture, worktree string)
		again  bool
		reason string
	}{
		"for good": {reason: "1 changed file", act: func(t *testing.T, _ *cleanupFixture, worktree string) {
			writeIn(t, worktree, "result.txt", "only here")
		}},
		"for now": {again: true, reason: keptInUse, act: func(t *testing.T, f *cleanupFixture, worktree string) {
			createTerminalForPath(t, f.svc, "of-the-user", worktree)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCleanupFixture(t, scratchSpec())
			f.keeps(t, 1)
			run := f.starts(t, "r001")
			scratch := requireAgentRow(t, f.svc, run.AgentID).WorkingDir
			clone := filepath.Join(scratch, "project")
			git(t, scratch, "init", clone)
			testutil.PinGitTestConfig(t, clone)
			git(t, clone, "commit", "--allow-empty", "-m", "first")
			f.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", clone, createWorktreeSetup("helper", ""))
			run = f.ends(t, "r001")
			require.Len(t, run.Folders, 2)
			worktree := run.Folders[1].Worktree
			require.True(t, pathutil.HasPathPrefix(worktree, scratch))
			tc.act(t, f, worktree)
			f.finished(t, "newer")
			f.cleansUp(t)
			after := f.byID(t, run.ID)
			require.Len(t, after.Folders, 2)
			assert.Equal(t, keptWorktreeInside, after.Folders[0].Kept)
			assert.Equal(t, tc.reason, after.Folders[1].Kept)
			assert.Equal(t, []bool{!tc.again, !tc.again}, []bool{after.Folders[0].StaysForGood, after.Folders[1].StaysForGood})
			assert.Equal(t, !tc.again, after.CleanedAt.Valid)
			assert.Equal(t, "helper", git(t, worktree, "branch", "--show-current"), "the worktree still works")
			if tc.again {
				f.exec(t, `UPDATE terminals SET closed_at = created_at WHERE id = 'of-the-user'`)
				f.cleansUp(t)
				assert.NoDirExists(t, scratch)
				assert.True(t, f.byID(t, run.ID).CleanedAt.Valid)
			}
		})
	}
}
