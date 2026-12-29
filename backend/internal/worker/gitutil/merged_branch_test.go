package gitutil

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// history is an invented repository. main has app.conf with 30 lines, and other.txt.
type history struct {
	t   *testing.T
	dir string
	// entry is the commit from which the entry comes.
	entry             string
	beforeFirstCommit bool
	// stored is the last tip that the loop knows.
	stored string
}

func newHistory(t *testing.T) *history {
	t.Helper()
	h := &history{t: t, dir: testutil.NewGitRepo(t)}
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i+1)
	}
	h.write("app.conf", strings.Join(lines, "\n")+"\n")
	h.write("other.txt", "x\n")
	h.commit("start")
	return h
}

func (h *history) git(args ...string) string {
	h.t.Helper()
	return gitForTest(h.t, h.dir, args...)
}

func (h *history) write(name, text string) {
	h.t.Helper()
	require.NoError(h.t, os.WriteFile(filepath.Join(h.dir, name), []byte(text), 0o600))
}

// line replaces a line of app.conf. The first one has the number 1.
func (h *history) line(number int, text string) {
	h.t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.dir, "app.conf"))
	require.NoError(h.t, err)
	lines := strings.Split(string(raw), "\n")
	lines[number-1] = text
	h.write("app.conf", strings.Join(lines, "\n"))
}

func (h *history) commit(message string) string {
	h.t.Helper()
	h.git("add", "-A")
	h.git("commit", "-q", "--allow-empty", "-m", message)
	return h.git("rev-parse", "HEAD")
}

// other commits something on the present branch that has nothing to do with feat.
func (h *history) other(message string) string {
	h.t.Helper()
	h.write("other.txt", message+"\n")
	return h.commit(message)
}

// feat makes the branch with two commits. The entry comes from the first one.
func (h *history) feat() {
	h.t.Helper()
	h.git("switch", "-q", "-c", "feat")
	h.line(5, "port 7081")
	h.entry = h.commit("one")
	h.line(20, "timeout 9")
	h.write("new.txt", "n\n")
	h.commit("two")
}

// early makes the branch and takes the entry before its first commit.
func (h *history) early() {
	h.t.Helper()
	h.git("switch", "-q", "-c", "feat")
	h.entry, h.beforeFirstCommit = h.git("rev-parse", "HEAD"), true
}

// takesOver moves feat to a new commit of main before this repository has it on main, as a pull from a URL does. A
// look falls between the two moments.
func (h *history) takesOver(command ...string) {
	h.t.Helper()
	h.git("switch", "-q", "--detach", "main")
	commit := h.other("m")
	h.git("switch", "-q", "feat")
	h.git(append(command, commit)...)
	require.Equal(h.t, commit, h.tip())
	h.remember()
	h.git("branch", "-f", "main", commit)
}

// fetchesOver does the same as takesOver with a fetch into feat. Git writes other texts into the reflog then.
func (h *history) fetchesOver(refspec string) {
	h.t.Helper()
	h.git("switch", "-q", "--detach", "main")
	commit := h.other("m")
	h.git("fetch", "-q", ".", strings.ReplaceAll(refspec, "<commit>", commit))
	require.Equal(h.t, commit, h.tip())
	h.remember()
	h.git("branch", "-f", "main", commit)
}

// takesMainIn merges main into feat, as a pull of main does.
func (h *history) takesMainIn() {
	h.t.Helper()
	h.git("switch", "-q", "feat")
	h.git("merge", "-q", "--no-ff", "-m", "update", "main")
}

func (h *history) onMain() { h.t.Helper(); h.git("switch", "-q", "main") }

func (h *history) merge() { h.t.Helper(); h.git("merge", "-q", "--no-ff", "-m", "merge", "feat") }

func (h *history) squash() {
	h.t.Helper()
	h.git("merge", "-q", "--squash", "feat")
	h.commit("squashed (#12)")
}

// pick copies the commit of the entry. Another commit comes first, because the copy on the same parent in the same
// second has the ID of the original.
func (h *history) pick() {
	h.t.Helper()
	h.other("m")
	h.git("cherry-pick", h.entry)
}

func (h *history) clone() string { return filepath.Join(h.dir, ".git") }

func (h *history) base() string { h.t.Helper(); return h.git("rev-parse", "refs/heads/main") }
func (h *history) tip() string  { h.t.Helper(); return h.git("rev-parse", "refs/heads/feat") }

func (h *history) branch() EntryBranch {
	return EntryBranch{Name: "feat", Commit: h.entry, BeforeFirstCommit: h.beforeFirstCommit}
}

// remember stores what the loop knows while it sees the branch.
func (h *history) remember() {
	h.t.Helper()
	b, err := ReadCloneBranches(h.t.Context(), h.clone(), "main")
	require.NoError(h.t, err)
	tips, err := b.Tips(h.t.Context(), h.branch(), h.stored)
	require.NoError(h.t, err)
	if tips.Tip != "" {
		h.stored = tips.Tip
	}
}

// answer asks about each commit that stands for the branch, as the loop does.
func (h *history) answer(base string) Answer {
	h.t.Helper()
	b, err := ReadCloneBranches(h.t.Context(), h.clone(), "main")
	require.NoError(h.t, err)
	tips, err := b.Tips(h.t.Context(), h.branch(), h.stored)
	require.NoError(h.t, err)
	answer, err := tips.Ask(h.t.Context(), h.clone(), base, func(commit string) (Answer, error) {
		return HasWorkOf(h.t.Context(), h.clone(), base, commit)
	})
	require.NoError(h.t, err)
	if answer == No && tips.Uncertain {
		return Uncertain
	}
	return answer
}

// gitFiles lists the files in .git, to see that no question writes there.
func (h *history) gitFiles() []string {
	h.t.Helper()
	var names []string
	require.NoError(h.t, filepath.WalkDir(filepath.Join(h.dir, ".git"), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, path)
		}
		return err
	}))
	return names
}

// The rows are the invented repositories of the plan. Each one asks as the loop does, because a commit that the
// default branch has proves nothing when it is no work of the branch.
func TestHasWorkOf(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		build func(h *history)
		want  Answer
	}{
		"a merge commit": {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.other("m"); h.merge() }},
		"a fast forward": {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.git("merge", "-q", "--ff-only", "feat") }},
		"a rebase merge, and then another commit": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.other("m")
			h.git("cherry-pick", "main..feat")
			h.line(5, "port 7099")
			h.commit("later")
		}},
		"a squash":                                 {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.squash() }},
		"a squash, with other commits around it":   {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.other("y"); h.squash(); h.other("z") }},
		"a squash, and main changes another line":  {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.squash(); h.line(28, "later"); h.commit("later") }},
		"a squash, and main changes the same line": {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.squash(); h.line(5, "port 7099"); h.commit("later") }},
		"a squash of a branch that took main in": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.line(28, "main moved")
			h.commit("m")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "-m", "update", "main")
			h.line(12, "three")
			h.commit("three")
			h.onMain()
			h.squash()
			h.line(5, "port 7099")
			h.commit("later")
		}},
		"an entry from before the first commit, and a merge commit": {want: Yes, build: func(h *history) { h.early(); h.line(5, "port"); h.commit("one"); h.onMain(); h.merge() }},
		"rebased after the entry, and a merge commit": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("rebase", "-q", "main")
			h.onMain()
			h.merge()
		}},
		"a squash, and then a revert": {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.squash(); h.git("revert", "--no-edit", "HEAD") }},
		"a squash with a picture, and main changes another file of it": {want: Yes, build: func(h *history) {
			h.write("logo.png", "a\x00b")
			h.commit("logo")
			h.feat()
			h.write("logo.png", "a\x00FEAT")
			h.commit("picture")
			h.onMain()
			h.squash()
			h.line(5, "port 7099")
			h.commit("later")
		}},
		"a squash that also has a changelog": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.git("merge", "-q", "--squash", "feat")
			h.write("CHANGES.txt", "feat\n")
			h.commit("squashed")
			h.line(5, "port 7099")
			h.commit("later")
		}},

		"a squash beside a line that also changed": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.line(7, "near")
			h.commit("m")
			h.squash()
			h.line(28, "later")
			h.commit("later")
		}},
		"a squash with a change of the review": {want: No, build: func(h *history) {
			h.feat()
			h.onMain()
			h.git("merge", "-q", "--squash", "feat")
			h.line(21, "a change of the review")
			h.commit("squashed")
		}},
		"an entry from before the first commit, and a fast forward": {want: Yes, build: func(h *history) {
			h.early()
			h.line(5, "port")
			h.commit("one")
			h.onMain()
			h.git("merge", "-q", "--ff-only", "feat")
		}},
		"rebased after the entry, and a fast forward": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("rebase", "-q", "main")
			h.onMain()
			h.git("merge", "-q", "--ff-only", "feat")
		}},

		"open, and main moved":                 {want: No, build: func(h *history) { h.feat(); h.onMain(); h.other("m") }},
		"no commit yet, and main moved":        {want: Uncertain, build: func(h *history) { h.early(); h.onMain(); h.other("m") }},
		"no commit yet, and main did not move": {want: Uncertain, build: func(h *history) { h.early() }},
		"no own commit, and it follows main": {want: Uncertain, build: func(h *history) {
			h.early()
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "--ff-only", "main")
		}},
		"no own work, and it took main in": {want: No, build: func(h *history) {
			h.early()
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "--no-ff", "-m", "update", "main")
		}},
		"only an empty commit":               {want: No, build: func(h *history) { h.early(); h.commit("empty"); h.onMain(); h.other("m") }},
		"main picked one of the two commits": {want: No, build: func(h *history) { h.feat(); h.onMain(); h.pick() }},
		"reset to main after a commit":       {want: Uncertain, build: func(h *history) { h.feat(); h.git("reset", "-q", "--hard", "main"); h.onMain(); h.other("m") }},
		"the last commit taken back, its work staged": {want: Uncertain, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.line(5, "port 7081")
			h.entry = h.commit("one")
			h.git("reset", "-q", "--soft", "HEAD^")
		}},
		"force-pushed to other work": {want: No, build: func(h *history) {
			h.feat()
			h.git("reset", "-q", "--hard", "main")
			h.line(9, "again")
			h.commit("again")
		}},
		"no own commit on another branch that is merged": {want: Uncertain, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat-a")
			h.line(5, "port 7081")
			h.commit("a")
			h.early()
			h.onMain()
			h.git("merge", "-q", "--no-ff", "-m", "merge", "feat-a")
		}},
		"only a file with a name that Git quotes": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.write("가게.txt", "open\n")
			h.entry = h.commit("one")
			h.onMain()
			h.other("m")
		}},
		"a tag with the same name": {want: No, build: func(h *history) { h.git("tag", "feat"); h.feat(); h.onMain(); h.other("m") }},
		"main changed a picture in another way": {want: No, build: func(h *history) {
			h.write("logo.png", "a\x00b")
			h.commit("logo")
			h.git("switch", "-q", "-c", "feat")
			h.write("logo.png", "a\x00FEAT")
			h.entry = h.commit("picture")
			h.onMain()
			h.write("logo.png", "a\x00MAIN")
			h.commit("another picture")
		}},
		"only a new mode of a file, and main moved": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.git("update-index", "--chmod=+x", "other.txt")
			h.git("commit", "-q", "-m", "mode")
			h.entry = h.git("rev-parse", "HEAD")
			h.git("reset", "-q", "--hard")
			h.onMain()
			h.line(3, "main")
			h.commit("m")
		}},

		"a squash where the review changed the work of the entry": {want: No, build: func(h *history) {
			h.feat()
			h.onMain()
			h.git("merge", "-q", "--squash", "feat")
			h.line(5, "port 7082")
			h.commit("squashed")
		}},
		"it stands on another branch, and that one gets squashed": {want: Uncertain, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat-a")
			h.line(5, "port 7081")
			h.commit("a")
			h.early()
			h.onMain()
			h.git("merge", "-q", "--squash", "feat-a")
			h.commit("squashed a")
			h.other("m")
		}},
		"it follows another branch, and that one gets merged": {want: Uncertain, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat-a")
			h.line(5, "port 7081")
			h.commit("a")
			h.early()
			h.git("switch", "-q", "feat-a")
			h.line(6, "more")
			h.commit("b")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "--ff-only", "feat-a")
			h.onMain()
			h.git("merge", "-q", "--no-ff", "-m", "merge", "feat-a")
		}},
		"it follows main, and somebody pushes a merge of the old main": {want: Uncertain, build: func(h *history) {
			h.early()
			h.onMain()
			start := h.git("rev-parse", "HEAD")
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "--ff-only", "main")
			h.git("switch", "-q", "--detach", start)
			h.line(9, "of a colleague")
			h.commit("c")
			h.git("merge", "-q", "-m", "pull", "main")
			h.git("branch", "-f", "main", "HEAD")
		}},
		"main picked one of the two commits, and the branch is deleted": {want: No, build: func(h *history) {
			h.feat()
			h.remember()
			h.onMain()
			h.pick()
			h.git("branch", "-D", "feat")
		}},
		"main picked one of the two commits, and the branch has another name": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.line(5, "port 7081")
			h.entry = h.commit("one")
			h.remember()
			h.git("branch", "-m", "feat", "better")
			h.line(20, "timeout 9")
			h.commit("two")
			h.onMain()
			h.pick()
		}},
		"main has all of it, and it goes on after a new name and a rebase": {want: No, build: func(h *history) {
			h.feat()
			h.remember()
			first := h.tip()
			h.git("branch", "-m", "feat", "better")
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "better")
			h.git("rebase", "-q", "main")
			h.line(12, "new work")
			h.commit("three")
			h.onMain()
			h.git("merge", "-q", "--squash", first)
			h.commit("squashed")
		}},
		"a squash, and the branch takes main in": {want: Yes, build: func(h *history) { h.feat(); h.onMain(); h.squash(); h.takesMainIn() }},
		"a squash, and the branch takes main in before its deletion": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.squash()
			h.takesMainIn()
			h.remember()
			h.onMain()
			h.git("branch", "-D", "feat")
			h.other("m")
		}},
		"an entry from before the first commit, a squash, and the branch takes main in": {want: Yes, build: func(h *history) {
			h.early()
			h.line(5, "port 7081")
			h.commit("one")
			h.remember()
			h.onMain()
			h.squash()
			h.takesMainIn()
		}},
		"it takes main in, and its work is still open": {want: No, build: func(h *history) { h.feat(); h.onMain(); h.other("m"); h.takesMainIn() }},
		"a commit and its revert": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.line(5, "port 7081")
			h.entry = h.commit("one")
			h.git("revert", "--no-edit", "HEAD")
			h.onMain()
			h.other("m")
		}},
		"a colleague makes the change of the first commit also": {want: No, build: func(h *history) {
			h.feat()
			h.onMain()
			h.line(5, "port 7081")
			h.line(28, "something else")
			h.commit("of a colleague")
		}},
		"main has only the first version of an amended commit": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.line(5, "port 7081")
			h.entry = h.commit("one")
			h.line(20, "timeout 9")
			h.git("commit", "-q", "-a", "--amend", "-m", "all of it")
			h.onMain()
			h.line(5, "port 7081")
			h.commit("of a colleague")
		}},
		"it goes on after a merge commit": {want: Yes, build: func(h *history) {
			h.feat()
			h.onMain()
			h.merge()
			h.git("switch", "-q", "feat")
			h.line(12, "new work")
			h.commit("three")
		}},
		"another branch stands on it, and the first one gets squashed and deleted": {want: Yes, build: func(h *history) {
			h.feat()
			h.remember()
			h.git("switch", "-q", "-c", "next")
			h.line(12, "of the next branch")
			h.commit("three")
			h.onMain()
			h.squash()
			h.git("branch", "-D", "feat")
			h.remember()
		}},
		"another branch stands on it, and only that one is open": {want: No, build: func(h *history) {
			h.feat()
			h.remember()
			h.git("switch", "-q", "-c", "next")
			h.line(12, "of the next branch")
			h.commit("three")
			h.onMain()
			h.pick()
			h.git("branch", "-D", "feat")
			h.remember()
		}},
		"no own commit, and it follows a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.takesOver("merge", "-q", "--ff-only")
		}},
		"no own commit, and somebody resets it to a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.takesOver("reset", "-q", "--hard")
		}},
		"no own commit, and somebody creates it again at a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.takesOver("switch", "-q", "-C", "feat")
		}},
		"no own commit, and a rebase onto a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.takesOver("rebase", "-q")
		}},
		"no own commit, and a fetch into it brings a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.fetchesOver("<commit>:feat")
		}},
		"a fetch with force replaces its work with a commit that main gets later": {want: Uncertain, build: func(h *history) {
			h.early()
			h.line(5, "port 7081")
			h.commit("one")
			h.fetchesOver("+<commit>:feat")
		}},
		// The reflog of a commit has its subject, and this one ends as the line of a fast forward does.
		"its commit explains a fast forward, and somebody takes a later commit back": {want: Yes, build: func(h *history) {
			h.early()
			h.line(5, "port 7081")
			h.commit("docs: fast-forward")
			one := h.tip()
			h.line(12, "new work")
			h.commit("two")
			h.git("reset", "-q", "--hard", one)
			h.remember()
			h.onMain()
			h.git("merge", "-q", "--ff-only", "feat")
		}},
		"it follows a commit that main gets later, and then the first own commit": {want: No, build: func(h *history) {
			h.early()
			h.takesOver("merge", "-q", "--ff-only")
			h.git("branch", "-m", "feat", "renamed")
			h.remember()
			h.git("branch", "-m", "renamed", "feat")
			h.line(5, "port 7081")
			h.commit("one")
		}},
		"new work after a squash, and then its commit taken back": {want: Uncertain, build: func(h *history) {
			h.feat()
			h.onMain()
			h.squash()
			h.git("switch", "-q", "feat")
			h.line(12, "new work")
			h.entry = h.commit("three")
			h.git("reset", "-q", "--soft", "HEAD^")
		}},
		"main makes the same change at another place": {want: No, build: func(h *history) {
			h.write("app.conf", "staging:\n  a\n  b\n  port 1\n  c\n  d\n  e\nprod:\n  a\n  b\n  port 1\n  c\n  d\n  e\n")
			h.commit("two parts")
			h.git("switch", "-q", "-c", "feat")
			h.line(4, "  port 2")
			h.entry = h.commit("staging")
			h.onMain()
			h.line(11, "  port 2")
			h.commit("prod")
		}},
		"only an empty commit, and main has another one": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.entry = h.commit("draft")
			h.onMain()
			h.commit("deploy")
		}},
		"main lacks the correction in a merge commit": {want: No, build: func(h *history) {
			h.feat()
			h.onMain()
			h.other("m")
			h.git("switch", "-q", "feat")
			h.git("merge", "-q", "--no-commit", "main")
			h.line(15, "a correction")
			h.entry = h.commit("merge main")
			h.onMain()
			h.git("cherry-pick", "feat^1~1", "feat^1")
		}},
		"a squash of a file with a merge driver": {want: Yes, build: func(h *history) {
			h.write(".gitattributes", "app.conf merge=install\n")
			h.commit("driver")
			h.git("config", "merge.install.driver", "touch "+filepath.ToSlash(filepath.Join(h.dir, ".git", "started"))+"; exit 0")
			h.feat()
			h.onMain()
			h.git("config", "--unset", "merge.install.driver")
			h.squash()
			h.git("config", "merge.install.driver", "touch "+filepath.ToSlash(filepath.Join(h.dir, ".git", "started"))+"; exit 0")
		}},

		"both indent the same line in different ways": {want: No, build: func(h *history) {
			h.git("switch", "-q", "-c", "feat")
			h.line(5, "  line 5")
			h.entry = h.commit("one")
			h.onMain()
			h.line(5, "      line 5")
			h.commit("m")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHistory(t)
			tc.build(h)
			// The settings of the user change what `git diff` and `git log` print.
			for key, value := range map[string]string{"diff.noprefix": "true", "diff.context": "0", "diff.external": "false", "diff.renames": "copies", "color.ui": "always"} {
				h.git("config", key, value)
			}
			before := h.gitFiles()
			assert.Equal(t, tc.want, h.answer(h.base()))
			assert.Equal(t, before, h.gitFiles(), "a question writes nothing")
		})
	}
}

func TestHasWorkOf_WithoutAnAnswer(t *testing.T) {
	t.Parallel()

	t.Run("a shallow clone without the start of the branch", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		h.onMain()
		h.other("m")
		h.other("m2")
		clone := filepath.Join(t.TempDir(), "clone")
		gitForTest(t, h.dir, "clone", "-q", "--depth=1", "--no-single-branch", "file://"+filepath.ToSlash(h.dir), clone)
		got, err := HasWorkOf(t.Context(), filepath.Join(clone, ".git"), h.base(), h.tip())
		require.NoError(t, err, "a second question gives the same")
		assert.Equal(t, Uncertain, got)
	})

	t.Run("a branch without a common commit", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.git("switch", "-q", "--orphan", "feat")
		h.write("index.html", "x\n")
		h.commit("pages")
		got, err := HasWorkOf(t.Context(), h.clone(), h.base(), h.tip())
		require.NoError(t, err)
		assert.Equal(t, Uncertain, got)
	})

	// Such a failure can go away, so a caller must ask again.
	t.Run("an object that is away for a moment", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		tree := h.git("rev-parse", "main^{tree}")
		object := filepath.Join(h.clone(), "objects", tree[:2], tree[2:])
		require.NoError(t, os.Rename(object, object+"-away"))
		got, err := HasWorkOf(t.Context(), h.clone(), h.base(), h.tip())
		require.Error(t, err)
		assert.Equal(t, Uncertain, got)
	})

	t.Run("a commit that the clone lacks", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		got, err := HasWorkOf(t.Context(), h.clone(), h.base(), strings.Repeat("a", 40))
		require.Error(t, err)
		assert.Equal(t, Uncertain, got)
		_, err = HasWorkOf(t.Context(), h.clone(), h.base(), "--output=x")
		require.ErrorContains(t, err, "is not a commit ID")
	})

	// Git reads "-c <name>=<value>", so LeapMux cannot turn off a driver with this name, and it must not start it.
	t.Run("a merge driver whose name has an equals sign", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		h.git("config", "merge.a=b.driver", "touch "+filepath.Join(h.dir, "started"))
		h.git("switch", "-q", "main")
		h.write("other.txt", "y\n")
		h.commit("another change")
		got, err := HasWorkOf(t.Context(), h.clone(), h.base(), h.tip())
		require.NoError(t, err, "the name of the driver stays")
		assert.Equal(t, Uncertain, got)
		assert.NoFileExists(t, filepath.Join(h.dir, "started"))
	})

	t.Run("no time", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		got, err := HasWorkOf(ctx, h.clone(), h.base(), h.tip())
		require.ErrorIs(t, err, context.Canceled, "the caller had no time")
		assert.Equal(t, Uncertain, got)
		got, err = hasWorkWithin(t.Context(), time.Nanosecond, h.clone(), h.base(), h.tip())
		require.NoError(t, err, "the question itself takes too long")
		assert.Equal(t, Uncertain, got)
	})

	t.Run("too many commits", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		h.onMain()
		var stream strings.Builder
		parent := h.git("rev-parse", "main")
		for i := range branchLookMaxCommits + 1 {
			fmt.Fprintf(&stream, "commit refs/heads/main\ncommitter T <t@example.com> %d +0000\ndata 1\nx\n", 1_800_000_000+i)
			if i == 0 {
				fmt.Fprintf(&stream, "from %s\n", parent)
			}
			fmt.Fprintf(&stream, "M 100644 inline other.txt\ndata %d\n%d\n\n", len(fmt.Sprint(i)), i)
		}
		_, err := OutputWithStdin(t.Context(), h.dir, strings.NewReader(stream.String()), "fast-import", "--quiet")
		require.NoError(t, err)
		got, err := HasWorkOf(t.Context(), h.clone(), h.base(), h.tip())
		require.NoError(t, err)
		assert.Equal(t, Uncertain, got)
	})

	t.Run("a partial clone gets nothing from the server", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		h.onMain()
		h.squash()
		h.line(5, "port 7099")
		h.commit("later")
		h.git("config", "uploadpack.allowFilter", "true")
		clone := filepath.Join(t.TempDir(), "clone")
		gitForTest(t, h.dir, "clone", "-q", "--filter=blob:none", "--no-checkout", "file://"+filepath.ToSlash(h.dir), clone)
		packs := func() []string {
			names, err := filepath.Glob(filepath.Join(clone, ".git", "objects", "pack", "*.pack"))
			require.NoError(t, err)
			return names
		}
		before := packs()
		got, err := HasWorkOf(t.Context(), filepath.Join(clone, ".git"), h.base(), h.tip())
		require.NoError(t, err, "the clone does not get the object by itself")
		assert.Equal(t, Uncertain, got)
		assert.Equal(t, before, packs())
	})
}

// clonedHistory has a server and a clone of it. The default branch of the clone is origin/main.
type clonedHistory struct {
	*history // The clone.
	server   *history
}

func newClonedHistory(t *testing.T) *clonedHistory {
	t.Helper()
	server := newHistory(t)
	server.git("config", "receive.denyCurrentBranch", "ignore")
	clone := filepath.Join(t.TempDir(), "clone")
	gitForTest(t, server.dir, "clone", "-q", server.dir, clone)
	testutil.PinGitTestConfig(t, clone)
	for _, key := range []string{"user.name", "user.email"} {
		gitForTest(t, clone, "config", key, server.git("config", key))
	}
	return &clonedHistory{history: &history{t: t, dir: clone}, server: server}
}

func (c *clonedHistory) push(args ...string) {
	c.t.Helper()
	c.git(append([]string{"push", "-q"}, args...)...)
}

// serverMerges merges the pushed branch at the server, and the clone learns about it.
func (c *clonedHistory) serverMerges(squash bool) {
	c.t.Helper()
	c.server.git("reset", "-q", "--hard", "main")
	if squash {
		c.server.squash()
	} else {
		c.server.merge()
	}
	c.git("fetch", "-q")
}

// rebaseAndRename gives feat new commits and the name better. A look falls between the two.
func (c *clonedHistory) rebaseAndRename() {
	c.t.Helper()
	c.feat()
	c.remember()
	c.server.other("m")
	c.git("fetch", "-q")
	c.git("rebase", "-q", "origin/main")
	c.remember()
	c.git("branch", "-m", "feat", "better")
}

// colleaguePushes gives the server a branch with one commit, from which the entry comes, and the clone fetches it.
func (c *clonedHistory) colleaguePushes() {
	c.t.Helper()
	c.server.git("switch", "-q", "-c", "feat")
	c.server.line(5, "port 7081")
	c.entry = c.server.commit("one")
	c.server.onMain()
	c.git("fetch", "-q")
}

// mainPicksAndColleagueRebases adds a second commit to the branch at the server. main picks the first one, and the
// branch gets rebased onto it.
func (c *clonedHistory) mainPicksAndColleagueRebases() {
	c.t.Helper()
	c.server.git("switch", "-q", "feat")
	c.server.line(20, "timeout 9")
	c.server.commit("two")
	c.server.onMain()
	c.server.other("m")
	c.server.git("cherry-pick", c.entry)
	c.server.git("rebase", "-q", "main", "feat")
	c.server.onMain()
	c.git("fetch", "-q")
}

func (c *clonedHistory) read() *CloneBranches {
	c.t.Helper()
	b, err := ReadCloneBranches(c.t.Context(), c.clone(), "refs/remotes/origin/main")
	require.NoError(c.t, err)
	return b
}

func (c *clonedHistory) answerNow() Answer {
	c.t.Helper()
	return c.answer(c.git("rev-parse", "refs/remotes/origin/main"))
}

func TestBranchTips(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		build func(c *clonedHistory, squash bool)
		want  Answer
	}{
		"it goes on after its merge, and the entry has the new commit": {want: No, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.line(12, "new work")
			c.entry = c.commit("three")
		}},
		"it goes on after its merge, and the entry has the merged part": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.line(12, "new work")
			c.commit("three")
		}},
		"an old branch with the name, and an entry from before the first commit": {want: No, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("merge", "-q", "--ff-only", "origin/main")
			c.early()
			c.line(12, "new work")
			c.commit("new")
		}},
		// The remote copy of the old branch has the commit of the entry also.
		"an old branch with the name from the same commit": {want: No, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.early()
			c.line(12, "new work")
			c.commit("new")
		}},
		"the same, and no commit yet": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.early()
		}},
		"an old branch with the name, and an entry from the first commit": {want: No, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("merge", "-q", "--ff-only", "origin/main")
			c.git("switch", "-q", "-c", "feat")
			c.line(12, "new work")
			c.entry = c.commit("new")
		}},
		"only another branch gets merged, and this clone never had the branch": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.git("branch", "-m", "feat", "other")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
			c.entry, c.beforeFirstCommit = c.git("rev-parse", "main"), true
		}},
		"no commit yet and deleted, and the only other branch gets merged": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.early()
			c.remember()
			entry := c.entry
			c.onMain()
			c.git("branch", "-D", "feat")
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.git("branch", "-m", "feat", "other")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
			c.entry, c.beforeFirstCommit = entry, true
		}},
		"dropped, and another branch with the name gets merged": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.feat()
			entry := c.entry
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("switch", "-q", "-c", "feat")
			c.line(12, "another way")
			c.commit("again")
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.entry = entry
		}},
		"dropped with a stored tip, and another branch with the name gets merged": {want: No, build: func(c *clonedHistory, squash bool) {
			c.feat()
			entry := c.entry
			c.remember()
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("switch", "-q", "-c", "feat")
			c.line(12, "another way")
			c.commit("again")
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.entry = entry
		}},
		"only a clone that never had the commit has a branch with the name": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.entry = strings.Repeat("a", 40)
		}},
		"reset to main after the merge, and deleted": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.remember()
			c.serverMerges(squash)
			c.git("reset", "-q", "--hard", "origin/main")
			c.remember()
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"rebased and pushed with force": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.server.other("m")
			c.git("fetch", "-q")
			c.git("rebase", "-q", "origin/main")
			c.push("--force", "origin", "feat")
			c.serverMerges(squash)
		}},
		"renamed, and an entry from its first commit": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.git("branch", "-m", "feat", "better")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"renamed, and an entry from before its first commit": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.early()
			c.line(5, "port 7081")
			c.commit("one")
			c.remember()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.git("branch", "-m", "feat", "better")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"rebased, then renamed": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.rebaseAndRename()
			c.push("origin", "better:feat")
			c.serverMerges(squash)
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"rebased, then renamed, and only another branch gets merged": {want: No, build: func(c *clonedHistory, squash bool) {
			c.rebaseAndRename()
			c.git("switch", "-q", "--no-track", "-c", "side", "origin/main")
			c.line(12, "of another branch")
			c.commit("side")
			c.push("origin", "side:feat")
			c.serverMerges(squash)
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"deleted, with a stored tip": {want: Yes, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.remember()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
		}},
		"only a remote copy of an old branch": {want: Uncertain, build: func(c *clonedHistory, squash bool) {
			c.feat()
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("switch", "-q", "-c", "elsewhere")
			c.line(12, "new work")
			c.entry = c.commit("new")
		}},
	} {
		for way, squash := range map[string]bool{"a merge commit": false, "a squash": true} {
			t.Run(name+", "+way, func(t *testing.T) {
				t.Parallel()
				c := newClonedHistory(t)
				tc.build(c, squash)
				assert.Equal(t, tc.want, c.answerNow())
			})
		}
	}

	// Another machine works on the branch, and this clone only fetches it, or it checks the branch out after the rebase.
	t.Run("main picks one commit, and another machine rebases the rest", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct{ stored, checkedOut bool }{{false, false}, {true, false}, {true, true}} {
			c := newClonedHistory(t)
			c.colleaguePushes()
			if tc.stored {
				c.remember()
			}
			c.mainPicksAndColleagueRebases()
			if tc.checkedOut {
				c.git("switch", "-q", "feat")
			}
			assert.Equal(t, Uncertain, c.answerNow(), "%+v: feat still has a commit that main lacks", tc)
			c.server.squash()
			c.git("fetch", "-q")
			assert.Equal(t, Yes, c.answerNow(), "%+v: main has the whole branch", tc)
			c.server.git("switch", "-q", "feat")
			c.server.git("merge", "-q", "-m", "update", "main")
			c.server.onMain()
			c.git("fetch", "-q")
			assert.Equal(t, Yes, c.answerNow(), "%+v: the branch took main in, and it has no other work", tc)
		}
	})

	// The branch arrives here with its second commit, so its reflog never has the commit of the entry.
	t.Run("main has all of it, and it goes on here after a new name and a rebase", func(t *testing.T) {
		t.Parallel()
		c := newClonedHistory(t)
		c.colleaguePushes()
		c.server.git("switch", "-q", "feat")
		c.server.line(20, "timeout 9")
		c.server.commit("two")
		c.server.onMain()
		c.git("fetch", "-q")
		c.git("switch", "-q", "feat")
		c.remember()
		c.git("branch", "-m", "feat", "better")
		c.server.other("m")
		c.git("fetch", "-q")
		c.git("rebase", "-q", "origin/main")
		c.line(12, "new work")
		c.commit("three")
		c.server.squash()
		c.server.git("branch", "-D", "feat")
		c.git("fetch", "-q", "--prune")
		assert.Equal(t, Uncertain, c.answerNow(), "better still has a commit that main lacks")
	})

	t.Run("merged and deleted, and a new branch gets its name", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			squash, unrelated bool
			want              Answer
		}{
			{false, false, Yes}, // main has the commit of the entry itself.
			{true, false, Uncertain},
			{true, true, Uncertain}, // The new branch has no common commit with main.
		} {
			c := newClonedHistory(t)
			c.colleaguePushes()
			start := c.server.git("rev-parse", "main")
			if tc.squash {
				c.server.squash()
			} else {
				c.server.merge()
			}
			c.server.git("branch", "-D", "feat")
			if tc.unrelated {
				c.server.git("switch", "-q", "--orphan", "feat")
			} else {
				c.server.git("switch", "-q", "-c", "feat", start)
			}
			c.server.write("new.txt", "of the new branch\n")
			c.server.commit("new")
			c.server.onMain()
			c.git("fetch", "-q")
			assert.Equal(t, tc.want, c.answerNow(), "%+v", tc)
		}
	})

	t.Run("deleted, without a stored tip", func(t *testing.T) {
		t.Parallel()
		// The work of the entry is there after both. A later change of this work hides the squash.
		for squash, want := range map[bool]Answer{false: Yes, true: Uncertain} {
			c := newClonedHistory(t)
			c.feat()
			c.line(5, "port 7083")
			c.commit("three")
			c.push("origin", "feat")
			c.serverMerges(squash)
			c.onMain()
			c.git("branch", "-D", "feat")
			c.git("update-ref", "-d", "refs/remotes/origin/feat")
			assert.Equal(t, want, c.answerNow(), "squash: %t", squash)
		}
	})

	t.Run("a name like an option, and a tag with it", func(t *testing.T) {
		t.Parallel()
		c := newClonedHistory(t)
		c.feat()
		tip := c.git("rev-parse", "refs/heads/feat")
		c.git("update-ref", "refs/heads/--all", tip)
		c.git("update-ref", "refs/tags/--all", c.git("rev-parse", "main"))
		tips, err := c.read().Tips(t.Context(), EntryBranch{Name: "--all", Commit: c.entry}, "")
		require.NoError(t, err)
		assert.Equal(t, BranchTips{Commits: []string{tip}, Part: c.entry, Earlier: []string{c.entry}, Tip: tip}, tips)
	})

	// Another machine went on, and this clone fetched its commits. The last tip must have all of them.
	t.Run("a local branch behind its remote copy", func(t *testing.T) {
		t.Parallel()
		c := newClonedHistory(t)
		c.feat()
		behind := c.tip()
		c.line(12, "of another machine")
		c.commit("three")
		newest := c.tip()
		c.push("origin", "feat")
		c.git("reset", "-q", "--hard", behind)
		tips, err := c.read().Tips(t.Context(), EntryBranch{Name: "feat", Commit: c.entry}, "")
		require.NoError(t, err)
		assert.Equal(t, newest, tips.Tip)
	})

	t.Run("a detached worktree", func(t *testing.T) {
		t.Parallel()
		c := newClonedHistory(t)
		c.git("switch", "-q", "--detach")
		c.line(5, "port")
		c.entry = c.commit("one")
		tips, err := c.read().Tips(t.Context(), EntryBranch{Commit: c.entry}, "")
		require.NoError(t, err)
		assert.Equal(t, BranchTips{Commits: []string{c.entry}, Earlier: []string{}, Uncertain: true}, tips, "only a commit")
		c.git("switch", "-q", "-c", "later")
		c.line(6, "more")
		tip := c.commit("two")
		tips, err = c.read().Tips(t.Context(), EntryBranch{Commit: c.entry}, "")
		require.NoError(t, err)
		assert.Equal(t, BranchTips{Commits: []string{tip, c.entry}, Earlier: []string{}, Uncertain: true}, tips, "somebody made a branch of it, or a branch on it")
	})
}

func TestBranchPlaces(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		build func(c *clonedHistory)
		want  []string
	}{
		"a local branch": {want: []string{"refs/heads/feat"}, build: func(c *clonedHistory) { c.feat() }},
		"a remote copy":  {want: []string{"refs/remotes/origin/feat"}, build: func(c *clonedHistory) { c.feat(); c.push("origin", "feat"); c.onMain(); c.git("branch", "-D", "feat") }},
		"only main (pushed to origin)": {build: func(c *clonedHistory) {
			c.feat()
			c.onMain()
			c.git("merge", "-q", "feat")
			c.push("origin", "main")
			c.git("branch", "-D", "feat")
		}},
		"unpushed local main": {want: []string{"branch main"}, build: func(c *clonedHistory) {
			c.feat()
			c.onMain()
			c.git("merge", "-q", "feat")
			c.git("branch", "-D", "feat")
		}},
		"nothing":          {build: func(c *clonedHistory) { c.feat(); c.onMain(); c.git("branch", "-D", "feat") }},
		"a renamed branch": {want: []string{"branch better"}, build: func(c *clonedHistory) { c.feat(); c.git("branch", "-m", "feat", "better") }},
		"a branch on it": {want: []string{"branch next"}, build: func(c *clonedHistory) {
			c.feat()
			c.git("switch", "-q", "-c", "next")
			c.commit("n")
			c.git("branch", "-D", "feat")
		}},
		"a detached head": {want: []string{"worktree ."}, build: func(c *clonedHistory) {
			c.feat()
			c.git("switch", "-q", "--detach")
			c.commit("d")
			c.git("branch", "-D", "feat")
		}},
		"a detached worktree": {want: []string{"worktree tree"}, build: func(c *clonedHistory) {
			c.feat()
			c.onMain()
			c.git("worktree", "add", "-q", "--detach", "../tree", "feat")
			c.git("branch", "-D", "feat")
		}},
		"rebased, then renamed": {want: []string{"branch better"}, build: func(c *clonedHistory) { c.rebaseAndRename() }},
		"renamed, then rebased": {want: []string{"branch better"}, build: func(c *clonedHistory) {
			c.feat()
			c.git("branch", "-m", "feat", "new")
			c.git("branch", "-m", "new", "better")
			c.server.other("m")
			c.git("fetch", "-q")
			c.git("rebase", "-q", "origin/main")
		}},
		"an older branch with the name has another name now": {build: func(c *clonedHistory) {
			c.git("switch", "-q", "-c", "feat")
			c.line(3, "of the older branch")
			c.commit("older")
			c.git("branch", "-m", "feat", "older")
			c.onMain()
			c.feat()
			c.onMain()
			c.git("branch", "-D", "feat")
		}},
		"rebased, and a detached worktree": {want: []string{"worktree tree"}, build: func(c *clonedHistory) {
			c.rebaseAndRename()
			c.onMain()
			c.git("worktree", "add", "-q", "--detach", "../tree", "better")
			c.git("branch", "-D", "better")
		}},
		"a worktree on another branch": {build: func(c *clonedHistory) {
			c.feat()
			c.onMain()
			c.git("worktree", "add", "-q", "-b", "side", "../tree")
			c.git("branch", "-D", "feat")
		}},
		"before the first commit, every branch has the commit": {build: func(c *clonedHistory) { c.early(); c.git("switch", "-q", "-c", "side"); c.git("branch", "-D", "feat") }},
		"before the first commit, with the last tip": {want: []string{"branch next"}, build: func(c *clonedHistory) {
			c.early()
			c.line(5, "port")
			c.commit("one")
			c.remember()
			c.git("branch", "-m", "feat", "next")
			c.git("branch", "side", "main")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClonedHistory(t)
			tc.build(c)
			places, err := c.read().Places(t.Context(), c.branch(), c.stored)
			require.NoError(t, err)
			for i, place := range places {
				if path, ok := strings.CutPrefix(place, "worktree "); ok {
					places[i] = "worktree " + map[string]string{"clone": ".", "tree": "tree"}[filepath.Base(path)]
				}
			}
			assert.Equal(t, tc.want, places)
		})
	}
}

func TestReadCloneBranches(t *testing.T) {
	t.Parallel()
	c := newClonedHistory(t)
	first := c.read()
	assert.Equal(t, first.State("absent"), c.read().State("absent"))
	c.git("switch", "-q", "--detach")
	c.commit("detached")
	second := c.read()
	assert.NotEqual(t, first.State("absent"), second.State("absent"), "a worktree without a branch can hold the work")
	assert.NotContains(t, second.remote, "HEAD", "origin/HEAD is no branch")

	// Git reads the first part of a ref as the remote, but a remote can have a slash.
	c.git("remote", "add", "team/fork", c.server.dir)
	c.git("fetch", "-q", "team/fork")
	third := c.read()
	assert.Equal(t, map[string]string{"origin": c.git("rev-parse", "origin/main"), "team/fork": c.git("rev-parse", "origin/main")}, third.remote["main"])
	assert.NotContains(t, third.remote, "fork/main")

	_, err := ReadCloneBranches(t.Context(), filepath.Join(t.TempDir(), "away", ".git"), "main")
	require.Error(t, err)
}

// State decides whether the loop asks Git again, so it follows the branch, and no other one while the branch is there.
func TestCloneBranches_State(t *testing.T) {
	t.Parallel()
	c := newClonedHistory(t)
	c.git("switch", "-q", "-c", "feat")
	c.git("push", "-q", "origin", "feat")
	first := c.read().State("feat")
	c.git("switch", "-q", "main")
	c.commit("on main")
	assert.Equal(t, first, c.read().State("feat"), "another branch moved")

	c.git("switch", "-q", "feat")
	c.commit("on feat")
	second := c.read().State("feat")
	assert.NotEqual(t, first, second, "the branch moved")
	c.git("push", "-q", "origin", "feat")
	assert.NotEqual(t, second, c.read().State("feat"), "its copy at the remote moved")
	assert.NotEqual(t, c.read().State("feat"), c.read().State("absent"))
}
