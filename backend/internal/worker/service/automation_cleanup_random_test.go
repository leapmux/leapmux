package service

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/util/pathutil"
)

// tryGit runs Git for a step that can fail, such as a merge with a conflict.
func tryGit(dir string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true", "LC_ALL=C")
	out, err := command.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// gitActors are an agent in its worktree and the user in the main checkout, who both work at random.
type gitActors struct {
	random         *rand.Rand
	repo, worktree string
	steps          []string
	written        int
}

func (a *gitActors) do(dir string, args ...string) {
	out, err := tryGit(dir, args...)
	step := filepath.Base(dir) + ": git " + strings.Join(args, " ")
	if err != nil {
		step += " -> " + strings.SplitN(out, "\n", 2)[0]
	}
	a.steps = append(a.steps, step)
}

func (a *gitActors) one(of ...string) string { return of[a.random.Intn(len(of))] }

func (a *gitActors) file() string {
	return a.one("a.txt", "b.txt", "dir/c.txt", "new1.txt", "new2/x.txt")
}

func (a *gitActors) write(dir, name string) {
	a.written++
	path := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, fmt.Appendf(nil, "content %04d\n", a.written), 0o644)
	a.steps = append(a.steps, fmt.Sprintf("write %s %d", name, a.written))
}

// agentWorks is one step of the agent.
func (a *gitActors) agentWorks() {
	dir := a.worktree
	branch, _ := tryGit(dir, "branch", "--show-current")
	steps := []func(){
		func() { a.write(dir, a.file()) },
		func() { _ = os.Remove(filepath.Join(dir, a.file())); a.steps = append(a.steps, "delete a file") },
		func() { a.do(dir, "add", "-A") },
		func() { a.do(dir, "switch", "-c", a.one("own0", "own1", "own2")) },
		func() { a.do(dir, "switch", a.one("own0", "own1", "own2", "-")) },
		func() { a.do(dir, "switch", "--detach") },
		func() { a.do(dir, "switch", "--orphan", a.one("orphan0", "orphan1")) },
		func() { a.do(dir, "stash", "push", "--include-untracked") },
		func() { a.do(dir, "stash", "pop") },
		func() { a.do(dir, "tag", a.one("t0", "t1", "t2")) },
		func() { a.do(dir, "merge", a.one("--no-ff", "--squash", "--no-commit", "-sours"), "main2") },
		func() { a.do(dir, "cherry-pick", "main2~1..main2") },
		func() { a.do(dir, "revert", "--no-edit", "HEAD") },
		func() { a.do(dir, "rebase", "--autostash", "main2") },
		func() { a.do(dir, "rebase", "--autostash", "--exec", "false", "HEAD~1") },
		func() { a.do(dir, "bisect", "start", "HEAD", "HEAD~2") },
		func() { a.do(dir, "branch", "-m", a.one("renamed0", "renamed1")) },
		func() { a.do(dir, "reset", "--hard", "HEAD~1") },
		func() { a.do(dir, "commit", "--amend", "-am", "amended", "--allow-empty") },
		func() { a.do(dir, "clean", "-fd") },
		func() { a.do(dir, "update-index", a.one("--assume-unchanged", "--skip-worktree"), "a.txt") },
		func() { a.write(dir, "ignored/"+a.file()) },
		func() {
			_ = os.Symlink(filepath.Join(a.repo, "a.txt"), filepath.Join(dir, "link"))
			a.steps = append(a.steps, "link")
		},
		func() {
			setting := [][]string{{"status.showUntrackedFiles", "no"}, {"core.fileMode", "false"}, {"core.trustctime", "false"},
				{"core.checkStat", "minimal"}, {"core.untrackedCache", "true"}, {"core.ignoreStat", "true"}, {"fetch.prune", "true"}}[a.random.Intn(7)]
			a.do(dir, "config", setting[0], setting[1])
		},
		func() {
			if branch != "" {
				a.do(dir, "push", "-f", "origin", branch)
			}
		},
		func() { // The content changes, and the size and the time do not.
			path := filepath.Join(dir, "a.txt")
			info, err := os.Stat(path)
			if err != nil {
				return
			}
			_, _ = tryGit(dir, "status")
			_ = os.WriteFile(path, []byte(strings.Repeat("z", int(info.Size()))), 0o644)
			_ = os.Chtimes(path, info.ModTime(), info.ModTime())
			a.steps = append(a.steps, "change a.txt with the same size and time")
		},
		a.userWorks,
	}
	commit := func() {
		a.write(dir, a.file())
		a.do(dir, "add", "-A")
		a.do(dir, "commit", "-m", fmt.Sprint("commit ", a.written))
	}
	finish := func() {
		a.do(dir, "rebase", "--abort")
		a.do(dir, "merge", "--abort")
		a.do(dir, "add", "-A")
		a.do(dir, "commit", "-m", "all")
	}
	steps = append(steps, commit, commit, commit, commit, finish, finish)
	steps[a.random.Intn(len(steps))]()
}

// userWorks is one step of the user.
func (a *gitActors) userWorks() {
	heads, _ := tryGit(a.repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	branch := a.one(strings.Fields(heads)...)
	[]func(){
		func() { a.do(a.repo, "merge", "--no-edit", branch) },
		func() { a.do(a.repo, "merge", "--squash", branch); a.do(a.repo, "commit", "-m", "squash") },
		func() { a.do(a.repo, "push", "origin", "--delete", branch) },
		func() { a.do(a.repo, "fetch", "--prune", "origin") },
		func() { a.do(a.repo, "pack-refs", "--all") },
		func() { a.do(a.repo, "worktree", "add", a.repo+"-"+a.one("other0", "other1"), branch) },
		func() { a.do(a.repo, "branch", "-D", branch) },
		func() { a.do(a.repo, "tag", "-a", "-m", "note", a.one("note0", "note1"), branch) },
		func() { a.do(a.repo, "tag", a.one("blob0", "blob1"), "HEAD:a.txt") },
		func() { a.do(a.repo, "symbolic-ref", "refs/heads/alias", "refs/heads/"+branch) },
	}[a.random.Intn(10)]()
}

// commits has each commit that a branch, a tag, a remote branch, a stash, or a worktree holds, also a stash of a rebase.
func (a *gitActors) commits(t *testing.T) map[string]bool {
	t.Helper()
	var held []string
	for _, args := range [][]string{{"for-each-ref", "--format=%(objectname)", "refs/"}, {"stash", "list", "--format=%H"}} {
		out, _ := tryGit(a.repo, args...)
		held = append(held, strings.Fields(out)...)
	}
	worktrees, _ := tryGit(a.repo, "worktree", "list", "--porcelain")
	for line := range strings.SplitSeq(worktrees, "\n") {
		if head, ok := strings.CutPrefix(line, "HEAD "); ok {
			held = append(held, head)
		}
		path, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		dir, err := tryGit(path, "rev-parse", "--absolute-git-dir")
		if err != nil {
			continue
		}
		for _, name := range []string{"rebase-merge/autostash", "MERGE_AUTOSTASH", "MERGE_HEAD", "CHERRY_PICK_HEAD"} {
			raw, _ := os.ReadFile(filepath.Join(dir, name))
			held = append(held, strings.Fields(string(raw))...)
		}
	}
	args := []string{"rev-list"}
	for _, object := range held {
		if commit, err := tryGit(a.repo, "rev-parse", "--verify", "--quiet", object+"^{commit}"); err == nil {
			args = append(args, commit)
		}
	}
	out, err := tryGit(a.repo, args...)
	require.NoError(t, err, out)
	commits := map[string]bool{}
	for commit := range strings.FieldsSeq(out) {
		commits[commit] = true
	}
	return commits
}

// changes says what differs from HEAD in the index and in the files that Git does not ignore. It does not ask "git status",
// because the cleanup does.
func (a *gitActors) changes() []string {
	objects := func(column int, args ...string) map[string]string {
		found := map[string]string{}
		out, _ := tryGit(a.worktree, args...)
		for line := range strings.SplitSeq(out, "\n") {
			if fields, name, ok := strings.Cut(line, "\t"); ok {
				found[name] = strings.Fields(fields)[column]
			}
		}
		return found
	}
	head, index := objects(2, "ls-tree", "-r", "HEAD"), objects(1, "ls-files", "-s")
	files := map[string]string{}
	// On an orphan branch, .gitignore is gone, and a commit can then have a file of the folder.
	hidden := func(name string) bool {
		return strings.HasPrefix(name, ".leapmux/") || strings.HasPrefix(name, "ignored/") && head[name] == "" && isThere(filepath.Join(a.worktree, ".gitignore"))
	}
	_ = filepath.WalkDir(a.worktree, func(path string, entry fs.DirEntry, err error) error {
		name, _ := filepath.Rel(a.worktree, path)
		name = filepath.ToSlash(name)
		if err != nil || entry.IsDir() || name == ".git" || hidden(name) {
			return err
		}
		if target, err := os.Readlink(path); err == nil {
			command := exec.Command("git", "-C", a.worktree, "hash-object", "--stdin")
			command.Stdin = strings.NewReader(target)
			out, _ := command.Output()
			files[name] = strings.TrimSpace(string(out))
			return nil
		}
		files[name], _ = tryGit(a.worktree, "hash-object", "--no-filters", path)
		return nil
	})
	var changes []string
	for what, found := range map[string]map[string]string{"index": index, "files": files} {
		for name, object := range found {
			if head[name] != object {
				changes = append(changes, what+" "+name)
			}
		}
		for name := range head {
			if found[name] == "" {
				changes = append(changes, what+" without "+name)
			}
		}
	}
	slices.Sort(changes)
	return changes
}

// repoForActors is a repository with a few files, a remote, and a second branch with three commits.
func repoForActors(t *testing.T) string {
	t.Helper()
	repo, origin := pathutil.Canonicalize(initRepo(t)), filepath.Join(t.TempDir(), "origin.git")
	git(t, repo, "config", "core.autocrlf", "false")
	git(t, repo, "init", "--bare", origin)
	for _, name := range []string{"a.txt", "b.txt", "dir/c.txt"} {
		writeIn(t, repo, name, "the content of "+name+"\n")
	}
	writeIn(t, repo, ".gitignore", "ignored/\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "files")
	git(t, repo, "remote", "add", "origin", origin)
	main := git(t, repo, "branch", "--show-current")
	git(t, repo, "switch", "-c", "main2")
	for i, name := range []string{"a.txt", "new1.txt", "dir/c.txt"} {
		writeIn(t, repo, name, fmt.Sprintf("version %d\n", i))
		git(t, repo, "add", ".")
		git(t, repo, "commit", "-m", "main2")
	}
	git(t, repo, "switch", main)
	return repo
}

// An agent and the user work at random with real Git. A cleanup loses no commit that something held, and no changed file. A
// worktree that stays has a reason in the list, and a trash never stays.
func TestAutomationCleanup_LosesNoWork(t *testing.T) {
	t.Parallel()
	for seed := range 24 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			a := &gitActors{random: rand.New(rand.NewSource(int64(seed))), repo: repoForActors(t)}
			f, run := oldRunInWorktree(t, a.repo, func(worktree string) {
				a.worktree = worktree
				for range 3 + a.random.Intn(12) {
					a.agentWorks()
				}
			})
			for range 3 {
				commits, changes, stood := a.commits(t), a.changes(), isThere(a.worktree)
				f.cleansUp(t)
				after, folders := a.commits(t), f.byID(t, run.ID).Folders
				told := func() string { return fmt.Sprintf("%s\n%+v", strings.Join(a.steps, "\n"), folders) }
				for commit := range commits {
					require.True(t, after[commit], "the commit %s is lost: %s", commit, told())
				}
				if isThere(a.worktree) {
					require.Len(t, folders, 1, told())
					require.NotEmpty(t, folders[0].Kept, told())
				} else if stood {
					require.Empty(t, changes, told())
				}
				require.False(t, isThere(trashOf(run.Folders[0])), told())
				a.steps = append(a.steps, "--- a cleanup")
				a.userWorks()
			}
		})
	}
}

// heldRun is an old run with a worktree of its own and one of a helper. It knows what the user expects to stay.
type heldRun struct {
	*cleanupFixture
	random  *rand.Rand
	repo    string
	actors  []*gitActors // For each worktree.
	folders []stored.Folder
	tabs    []*leapmuxv1.TabIdent // The own agent and the helper.
	steps   []string
	opened  int

	// These hold the whole run.
	unpin []func()
	moved []bool
	shell []bool
	// These hold one folder.
	kept, automation []bool
	terminal         []string

	closed []bool
	// theirs: the user made a worktree of its own at this path.
	theirs []bool
}

func (h *heldRun) step(text string, args ...any) {
	h.steps = append(h.steps, fmt.Sprintf(text, args...))
}

func (h *heldRun) told(t *testing.T) string {
	return fmt.Sprintf("%s\n%+v", strings.Join(h.steps, "\n"), h.byID(t, "r001").Folders)
}

// holds says why the user expects that a folder stays, or "". After the user deleted a pinned folder of the run, its pin holds
// nothing any more, also when another worktree is at the path.
func (h *heldRun) holds(i int) string {
	pinned := func(i int) bool { return h.unpin[i] != nil && isThere(h.folders[i].Worktree) && !h.theirs[i] }
	switch {
	case pinned(0) || pinned(1):
		return "a pin"
	case h.moved[0] && !h.closed[0] || h.moved[1] && !h.closed[1]:
		return "a tab in another workspace"
	case h.shell[0] || h.shell[1]:
		return "a Quake terminal"
	case h.kept[i]:
		return "a Keep"
	case h.automation[i]:
		return "an Automation"
	case h.terminal[i] != "":
		return "a terminal"
	}
	return ""
}

func shellOf(i int) string { return fmt.Sprint("shell-", i) }

// userActs is one step of the user, or of an agent that works in a worktree without LeapMux.
func (h *heldRun) userActs(t *testing.T) {
	i := h.random.Intn(2)
	path := h.folders[i].Worktree
	stands := isThere(path) && !h.theirs[i]
	closes := func(tab *leapmuxv1.TabIdent) {
		answer := []leapmuxv1.WorktreeAction{noAnswer, keepsAnswer, leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}[h.random.Intn(3)]
		h.step("the user closes %s in %d with %s", tab.GetTabType(), i, answer)
		h.hub.closes(tab)
		closeTabAndWait(t, h.svc, h.d, &leapmuxv1.CloseTabRequest{Tab: tab, WorktreeAction: answer})
		h.kept[i] = h.kept[i] || stands && answer == keepsAnswer
		h.shell[i] = h.svc.QuakeTerminals.Has(shellOf(i)) // The close of the last tab ends it.
	}
	[]func(){
		func() {
			if h.unpin[i] != nil {
				h.step("unpin %d", i)
				h.unpin[i]()
				h.unpin[i] = nil
			} else if stands {
				h.step("pin %d", i)
				h.unpin[i] = h.pinsFolder(t, path)
			}
		},
		func() {
			if !h.closed[i] {
				closes(h.tabs[i])
				h.closed[i] = true
			}
		},
		func() {
			if !h.closed[i] {
				h.moved[i] = !h.moved[i]
				h.step("the tab %d stands in another workspace: %t", i, h.moved[i])
				h.hub.moveTo(t, h.tabs[i].GetTabId(), map[bool]string{true: "of-the-user", false: workspaceOfRuns}[h.moved[i]])
			}
		},
		func() {
			if h.shell[i] {
				h.step("the Quake terminal in %d ends", i)
				h.svc.closeQuakeTerminal(shellOf(i))
				h.svc.QuakeTerminals.finishRetirement(shellOf(i))
				h.shell[i] = false
			} else if stands && !h.closed[i] {
				h.step("a Quake terminal in %d", i)
				_, h.shell[i] = h.svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: shellOf(i), WorkingDir: path})
			}
		},
		func() {
			id := fmt.Sprint("second-", i)
			if h.automation[i] {
				h.step("the Automation in %d goes", i)
				h.exec(t, `DELETE FROM automations WHERE id = ?`, id)
			} else if stands {
				h.step("an Automation in %d", i)
				spec := sharedSpec(t)
				spec.Launch.WorkingDir = path
				h.create(t, id, "user-1", testHub, spec)
			} else {
				return
			}
			h.automation[i] = !h.automation[i]
		},
		func() {
			if h.terminal[i] != "" {
				closes(terminalTabIdent(h.terminal[i]))
				h.terminal[i] = ""
			} else if stands {
				h.opened++
				h.terminal[i] = fmt.Sprint("terminal-", h.opened)
				h.step("a terminal in %d", i)
				createTerminalForPath(t, h.svc, h.terminal[i], path)
				h.hub.has(terminalTabIdent(h.terminal[i]))
			}
		},
		func() { h.actors[0].userWorks(); h.step("%s", h.actors[0].steps[len(h.actors[0].steps)-1]) },
		func() {
			if stands && h.random.Intn(3) == 0 {
				h.actors[i].agentWorks()
				h.step("in %d: %s", i, strings.Join(h.actors[i].steps, "; "))
			}
		},
		func() {
			if isThere(path) {
				return
			}
			h.opened++
			_, _ = tryGit(h.repo, "worktree", "prune")
			if _, err := tryGit(h.repo, "worktree", "add", "-b", fmt.Sprint("of-the-user-", h.opened), path); err == nil {
				h.step("the user makes a worktree at %d", i)
				h.theirs[i] = true
				writeIn(t, path, ".leapmux/plans/mine.md", "Git ignores it")
			}
		},
	}[h.random.Intn(9)]()
}

// fault lets the next cleanup fail at one of its steps, or does nothing. The result ends the fault.
func (h *heldRun) fault(t *testing.T) (end func()) {
	i := h.random.Intn(2)
	folder := h.folders[i]
	switch h.random.Intn(9) {
	case 0:
		h.step("the Hub does not answer")
		h.hub.fails = errors.New("no answer")
		return func() { h.hub.fails = nil }
	case 1:
		h.step("Git cannot forget a worktree")
		dir := filepath.Join(h.repo, ".git", "worktrees")
		_ = os.Chmod(dir, 0o555)
		return func() { _ = os.Chmod(dir, 0o755) }
	case 2:
		if !isThere(folder.Worktree) || h.theirs[i] {
			break
		}
		h.step("a file in %d cannot go", i) // Only macOS has such a file for its owner.
		writeIn(t, folder.Worktree, "ignored/locked", "locked")
		_ = exec.Command("chflags", "uchg", filepath.Join(folder.Worktree, "ignored/locked")).Run()
		return func() {
			for _, dir := range []string{folder.Worktree, trashOf(folder)} {
				_ = exec.Command("chflags", "nouchg", filepath.Join(dir, "ignored/locked")).Run()
			}
		}
	case 3:
		h.step("the branch of %d has a lock", i)
		writeIn(t, h.repo, ".git/refs/heads/"+folder.Branch+".lock", "")
		return func() { _ = os.Remove(filepath.Join(h.repo, ".git/refs/heads", folder.Branch+".lock")) }
	case 4:
		h.step("the disk is full for the list")
		h.exec(t, `CREATE TRIGGER full BEFORE UPDATE OF folders ON automation_runs BEGIN SELECT RAISE(ABORT, 'the disk is full'); END`)
		return func() { h.exec(t, `DROP TRIGGER full`) }
	}
	return func() {}
}

// cleansUpAndHolds runs one cleanup, often with a fault, and checks that each folder and each commit that somebody holds is
// still there.
func (h *heldRun) cleansUpAndHolds(t *testing.T) {
	commits := h.actors[0].commits(t)
	stood, reasons, changes := make([]bool, 2), make([]string, 2), make([][]string, 2)
	for i, folder := range h.folders {
		stood[i], reasons[i] = isThere(folder.Worktree), h.holds(i)
		if stood[i] && !h.theirs[i] {
			changes[i] = h.actors[i].changes()
		}
	}
	end := h.fault(t)
	h.cleansUp(t)
	end()
	h.step("--- a cleanup")
	after, folders := h.actors[0].commits(t), h.byID(t, "r001").Folders
	for commit := range commits {
		require.True(t, after[commit], "the commit %s is lost: %s", commit, h.told(t))
	}
	for i, folder := range h.folders {
		h.closed[i] = h.closed[i] || !h.agentIsOpen(t, h.tabs[i].GetTabId())
		stands, listed := isThere(folder.Worktree), stored.FolderOfTab(folders, folder.TabID) >= 0
		if stood[i] && !stands {
			require.False(t, h.theirs[i], "the worktree of the user at %d is gone: %s", i, h.told(t))
			require.Empty(t, reasons[i], "%d is gone: %s", i, h.told(t))
			require.Empty(t, changes[i], "%d is gone: %s", i, h.told(t))
		}
		if h.theirs[i] {
			require.FileExists(t, filepath.Join(folder.Worktree, ".leapmux/plans/mine.md"), h.told(t))
		} else if stands {
			require.True(t, listed, "%d stands: %s", i, h.told(t))
		}
		if isThere(trashOf(folder)) {
			require.True(t, listed, "the trash of %d stands: %s", i, h.told(t))
		}
		require.Equal(t, h.shell[i], h.svc.QuakeTerminals.Has(shellOf(i)), h.told(t))
	}
}

// The user pins, keeps, moves, and opens things at random, and the cleanup fails at random. What somebody holds stays, and
// at the end, each folder is gone or has its reason.
//
// The length of the name selects the CI job on macOS and Windows. This test is slow on Windows, so its name has another
// length than the names of the other slow cleanup tests. See the CI matrix in MAINTAINING.md.
func TestAutomationCleanup_KeepsAllThatTheUserHolds(t *testing.T) {
	t.Parallel()
	for seed := range 12 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			repo := repoForActors(t)
			h := &heldRun{
				cleanupFixture: newCleanupFixture(t, worktreeSpec(repo, "")), random: rand.New(rand.NewSource(int64(seed))), repo: repo,
				unpin: make([]func(), 2), moved: make([]bool, 2), shell: make([]bool, 2), kept: make([]bool, 2),
				automation: make([]bool, 2), terminal: make([]string, 2), closed: make([]bool, 2), theirs: make([]bool, 2),
			}
			h.engine().changed = func(string) {}
			h.keeps(t, 1)
			run := h.starts(t, "r001")
			h.opens(t, agentTabCaller(run.AgentID), tabOfAgent, "helper", repo, createWorktreeSetup("helper", ""))
			h.folders = h.ends(t, "r001").Folders
			h.finished(t, "newer")
			h.tabs = []*leapmuxv1.TabIdent{agentTabIdent(run.AgentID), agentTabIdent("helper")}
			for i, folder := range h.folders {
				actor := &gitActors{random: h.random, repo: repo, worktree: folder.Worktree}
				h.actors = append(h.actors, actor)
				if h.random.Intn(3) > 0 {
					continue // Most of the worktrees stay clean, so the cleanup has something to delete.
				}
				for range 1 + h.random.Intn(5) {
					actor.agentWorks()
				}
				h.step("in %d: %s", i, strings.Join(actor.steps, "; "))
			}
			for range 16 {
				if h.random.Intn(3) == 0 {
					h.cleansUpAndHolds(t)
				} else {
					h.userActs(t)
				}
			}

			h.step("the user lets everything go")
			for i := range h.folders {
				if h.unpin[i] != nil {
					h.unpin[i]()
				}
				if !h.closed[i] {
					h.hub.moveTo(t, h.tabs[i].GetTabId(), workspaceOfRuns)
				}
				if h.shell[i] {
					h.svc.closeQuakeTerminal(shellOf(i))
					h.svc.QuakeTerminals.finishRetirement(shellOf(i))
				}
			}
			h.exec(t, `DELETE FROM automations WHERE id LIKE 'second-%'`)
			h.exec(t, `UPDATE terminals SET closed_at = created_at WHERE closed_at IS NULL`)
			h.cleansUp(t)
			folders := h.byID(t, "r001").Folders
			for i, folder := range h.folders {
				require.False(t, isThere(trashOf(folder)), h.told(t))
				at := stored.FolderOfTab(folders, folder.TabID)
				if isThere(folder.Worktree) && !h.theirs[i] {
					require.True(t, at >= 0 && folders[at].StaysForGood, "%d stands, and nothing keeps it: %s", i, h.told(t))
				}
			}
		})
	}
}

// The forms of a repository that people use.
//
// The length of the name selects the CI job, as for TestAutomationCleanup_KeepsAllThatTheUserHolds.
func TestAutomationCleanup_EachFormOfGitRepo(t *testing.T) {
	t.Parallel()
	identity := func(t *testing.T, repo string) {
		git(t, repo, "config", "user.name", "Test")
		git(t, repo, "config", "user.email", "test@example.test")
	}
	fresh := func(option string) func(*testing.T) string {
		return func(t *testing.T) string {
			repo := pathutil.Canonicalize(t.TempDir())
			git(t, repo, "init", option, ".")
			identity(t, repo)
			git(t, repo, "commit", "--allow-empty", "-m", "first")
			return repo
		}
	}
	for name, create := range map[string]func(t *testing.T) string{
		"a bare one": func(t *testing.T) string {
			dir := pathutil.Canonicalize(t.TempDir())
			git(t, dir, "clone", "--bare", initRepo(t), "repo.git")
			git(t, dir, "--git-dir", "repo.git", "worktree", "add", "-b", "first", "first")
			identity(t, filepath.Join(dir, "first"))
			return filepath.Join(dir, "first")
		},
		"settings of its own for each worktree": func(t *testing.T) string {
			repo := pathutil.Canonicalize(initRepo(t))
			git(t, repo, "config", "extensions.worktreeConfig", "true")
			git(t, repo, "config", "--worktree", "core.worktree", repo)
			return repo
		},
		"a Git directory at another place": func(t *testing.T) string {
			dir := pathutil.Canonicalize(t.TempDir())
			git(t, dir, "clone", "--separate-git-dir", filepath.Join(dir, "store.git"), initRepo(t), "work")
			identity(t, filepath.Join(dir, "work"))
			return filepath.Join(dir, "work")
		},
		"reftable": fresh("--ref-format=reftable"),
		"SHA-256":  fresh("--object-format=sha256"),
	} {
		for state, stays := range map[string]bool{"clean": false, "changed": true, "committed": false, "detached": true} {
			t.Run(name+"/"+state, func(t *testing.T) {
				t.Parallel()
				repo := create(t)
				f, run := oldRunInWorktree(t, repo, func(worktree string) {
					switch state {
					case "changed":
						writeIn(t, worktree, "new.txt", "new")
					case "committed":
						commitIn(t, worktree, "new.txt")
					case "detached":
						git(t, worktree, "switch", "--detach")
						commitIn(t, worktree, "new.txt")
					}
				})
				f.cleansUp(t)
				after := f.byID(t, run.ID)
				assert.True(t, after.CleanedAt.Valid)
				assert.Equal(t, stays, isThere(run.Folders[0].Worktree), "%+v", after.Folders)
				assert.Equal(t, stays, len(after.Folders) == 1)
				assert.Equal(t, state != "clean", hasBranch(t, repo, run.Branch))
			})
		}
	}
}
