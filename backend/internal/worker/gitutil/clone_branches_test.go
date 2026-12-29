package gitutil

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestDefaultBranch(t *testing.T) {
	t.Parallel()
	cloneOf := func(t *testing.T, h *history, url string) *history {
		clone := filepath.Join(t.TempDir(), "clone")
		gitForTest(t, h.dir, "clone", "-q", url, clone)
		testutil.PinGitTestConfig(t, clone)
		return &history{t: t, dir: clone}
	}
	check := func(t *testing.T, clone, name, commit string) {
		t.Helper()
		gotName, gotCommit, err := DefaultBranch(t.Context(), clone)
		require.NoError(t, err)
		assert.Equal(t, []string{name, commit}, []string{gotName, gotCommit})
	}

	t.Run("a repository without a remote", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		check(t, h.clone(), "main", h.base())
		h.git("branch", "-m", "main", "master")
		check(t, h.clone(), "master", h.git("rev-parse", "master"))
		h.git("branch", "-m", "master", "trunk")
		_, _, err := DefaultBranch(t.Context(), h.clone())
		require.ErrorIs(t, err, ErrNoDefaultBranch)
	})
	// Git takes the present branch of the source for its default branch.
	t.Run("a clone of a path whose source stands on a branch", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.feat()
		c := cloneOf(t, h, h.dir)
		require.Equal(t, "origin/feat", c.git("rev-parse", "--abbrev-ref", "origin/HEAD"))
		check(t, c.clone(), "main", h.base())
		_, _, err := DefaultBranch(t.Context(), cloneOf(t, c, c.dir).clone())
		require.ErrorIs(t, err, ErrNoDefaultBranch, "the clone of the clone does not have main")
		c.git("branch", "main", "origin/main")
		check(t, cloneOf(t, c, c.dir).clone(), "main", h.base())

		require.NoError(t, os.Rename(h.dir, h.dir+"-away"))
		c.git("branch", "-D", "main")
		_, _, err = DefaultBranch(t.Context(), c.clone())
		require.ErrorIs(t, err, ErrNoDefaultBranch, "nobody can ask the source")
	})
	t.Run("a clone of a server, and a fork", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.git("branch", "-m", "main", "trunk")
		c := cloneOf(t, h, h.dir)
		c.git("remote", "set-url", "origin", "https://git.example.com/acme/app.git")
		check(t, c.clone(), "trunk", h.git("rev-parse", "trunk"))
		commit := c.git("commit-tree", "-m", "of the source", "HEAD^{tree}")
		c.git("remote", "add", "upstream", "https://git.example.com/source/app.git")
		c.git("update-ref", "refs/remotes/upstream/release/next", commit)
		c.git("symbolic-ref", "refs/remotes/upstream/HEAD", "refs/remotes/upstream/release/next")
		check(t, c.clone(), "release/next", commit)
	})
	t.Run("a bare repository with a linked worktree", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		h.onMain()
		bare := filepath.Join(t.TempDir(), "app.git")
		gitForTest(t, h.dir, "clone", "-q", "--bare", h.dir, bare)
		check(t, bare, "main", h.base())
		b, err := ReadCloneBranches(t.Context(), bare, "main")
		require.NoError(t, err)
		assert.True(t, b.Has("main"))
	})
	t.Run("a damaged repository inside of another one", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		inner := filepath.Join(h.dir, "inner", ".git")
		require.NoError(t, os.MkdirAll(inner, 0o700))
		_, _, err := DefaultBranch(t.Context(), inner)
		require.Error(t, err, "the repository around it does not answer")
	})
}

func TestReadCloneBranches_ADamagedBranch(t *testing.T) {
	t.Parallel()
	h := newHistory(t)
	h.feat()
	require.NoError(t, os.WriteFile(filepath.Join(h.clone(), "refs", "heads", "feat"), nil, 0o600))
	_, err := ReadCloneBranches(t.Context(), h.clone(), "main")
	require.ErrorContains(t, err, "damaged branch", "the branch does not count as deleted")
}

func TestReadFileAt(t *testing.T) {
	t.Parallel()
	h := newHistory(t)
	h.write("AGENTS.md", "- The port is 5433.\n")
	require.NoError(t, os.MkdirAll(filepath.Join(h.dir, "가게"), 0o700))
	h.write(filepath.Join("가게", "a [b].md"), "x")
	commit := h.commit("rules")
	h.write("AGENTS.md", "later\n")
	h.commit("later")
	for path, want := range map[string]string{"AGENTS.md": "- The port is 5433.\n", "가게/a [b].md": "x", "absent.md": "", "가게": "", "*.md": ""} {
		content, exists, err := ReadFileAt(t.Context(), h.clone(), commit, path, 100)
		require.NoError(t, err, path)
		assert.Equal(t, want, string(content), path)
		assert.Equal(t, want != "", exists, path)
	}
	content, exists, err := ReadFileAt(t.Context(), h.clone(), commit, "AGENTS.md", 5)
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Equal(t, "- The", string(content), "only the limit")
	_, _, err = ReadFileAt(t.Context(), h.clone(), strings.Repeat("a", 40), "AGENTS.md", 5)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotFetched)
	at, err := FileChangedAt(t.Context(), h.clone(), h.base(), "가게/a [b].md")
	require.NoError(t, err)
	assert.Equal(t, h.git("log", "-1", "--format=%ct", commit), strconv.FormatInt(at.Unix(), 10))
}

// Git would get the object from the server by itself, and write it into the clone of the user.
func TestReadFileAt_APartialClone(t *testing.T) {
	t.Parallel()
	server := newHistory(t)
	server.write("AGENTS.md", "- The port is 5433.\n")
	server.commit("rules")
	server.git("config", "uploadpack.allowFilter", "true")
	for filter, sameTree := range map[string]bool{"blob:none": true, "tree:0": false} {
		c := &history{t: t, dir: filepath.Join(t.TempDir(), "clone")}
		gitForTest(t, server.dir, "clone", "-q", "--no-checkout", "--filter="+filter, testutil.LocalGitFileURL(server.dir), c.dir)
		before := c.gitFiles()
		_, _, err := ReadFileAt(t.Context(), c.clone(), server.base(), "AGENTS.md", 100)
		require.ErrorIs(t, err, ErrNotFetched, filter)
		_, err = FileChangedAt(t.Context(), c.clone(), server.base(), "AGENTS.md")
		if sameTree {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrNotFetched)
		}
		assert.Equal(t, before, c.gitFiles(), "nothing comes from the server")
	}
}

func TestReadCheckout(t *testing.T) {
	t.Parallel()
	read := func(t *testing.T, h *history) Checkout {
		t.Helper()
		here, err := ReadCheckout(t.Context(), h.clone(), h.dir, h.base())
		require.NoError(t, err)
		return here
	}
	for name, tc := range map[string]struct {
		build func(h *history) Checkout
	}{
		"the start of a branch": {func(h *history) Checkout { h.early(); return Checkout{"feat", h.entry, false} }},
		"the first commit":      {func(h *history) Checkout { h.early(); h.line(5, "x"); return Checkout{"feat", h.commit("one"), true} }},
		"a commit that a branch for a helper has also": {func(h *history) Checkout {
			h.feat()
			h.git("branch", "helper")
			return Checkout{"feat", h.tip(), true}
		}},
		"a commit after its merge": {func(h *history) Checkout {
			h.feat()
			h.onMain()
			h.merge()
			h.git("switch", "-q", "feat")
			return Checkout{"feat", h.tip(), false}
		}},
		"new work after its merge": {func(h *history) Checkout {
			h.feat()
			h.onMain()
			h.merge()
			h.git("switch", "-q", "feat")
			h.line(12, "new work")
			return Checkout{"feat", h.commit("three"), true}
		}},
		"a commit that a pull from a URL brought": {func(h *history) Checkout {
			h.early()
			h.takesOver("merge", "-q", "--ff-only")
			h.git("update-ref", "refs/heads/main", "main^")
			return Checkout{"feat", h.tip(), false}
		}},
		"a commit that a pull of the branch itself brought": {func(h *history) Checkout {
			h.early()
			h.takesOver("merge", "-q", "--ff-only")
			h.git("update-ref", "refs/heads/main", "main^")
			h.git("remote", "add", "origin", "https://git.example.com/acme/app.git")
			h.git("update-ref", "refs/remotes/origin/feat", "feat")
			return Checkout{"feat", h.tip(), true}
		}},
		"a branch created from FETCH_HEAD": {func(h *history) Checkout {
			other := newHistory(h.t)
			other.feat()
			tip := other.tip()
			h.git("fetch", "-q", other.dir, "feat")
			h.git("switch", "-q", "-c", "feat", "FETCH_HEAD")
			return Checkout{"feat", tip, false}
		}},
		"a branch created from its remote copy": {func(h *history) Checkout {
			other := newHistory(h.t)
			other.feat()
			tip := other.tip()
			h.git("fetch", "-q", other.dir, "feat")
			h.git("remote", "add", "origin", other.dir)
			h.git("update-ref", "refs/remotes/origin/feat", tip)
			h.git("switch", "-q", "-c", "feat", "origin/feat")
			return Checkout{"feat", tip, true}
		}},
		"the last commit taken back": {func(h *history) Checkout {
			h.feat()
			h.git("reset", "-q", "--hard", "HEAD^")
			return Checkout{"feat", h.entry, true}
		}},
		"a new name after a commit": {func(h *history) Checkout {
			h.feat()
			h.git("branch", "helper")
			h.git("branch", "-m", "feat", "better")
			return Checkout{"better", h.git("rev-parse", "HEAD"), true}
		}},
		"a branch that followed another one": {func(h *history) Checkout {
			h.git("branch", "side")
			h.feat()
			h.git("switch", "-q", "side")
			h.git("merge", "-q", "--ff-only", "feat")
			return Checkout{"side", h.tip(), false}
		}},
		"a detached HEAD": {func(h *history) Checkout {
			h.feat()
			h.git("switch", "-q", "--detach")
			return Checkout{"", h.tip(), false}
		}},
		// HEAD stands at the commit of main then.
		"a rebase that waits": {func(h *history) Checkout {
			h.feat()
			h.onMain()
			h.line(5, "port 1")
			h.commit("m")
			h.git("switch", "-q", "feat")
			tip := h.tip()
			_, err := Output(h.t.Context(), h.dir, "rebase", "main")
			require.Error(h.t, err)
			require.Equal(h.t, h.base(), h.git("rev-parse", "HEAD"))
			return Checkout{"feat", tip, true}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHistory(t)
			want := tc.build(h)
			assert.Equal(t, want, read(t, h))
		})
	}
	t.Run("a repository without a commit", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		gitForTest(t, dir, "init", "-q")
		_, err := ReadCheckout(t.Context(), filepath.Join(dir, ".git"), dir, strings.Repeat("a", 40))
		require.Error(t, err)
	})
	t.Run("a linked worktree", func(t *testing.T) {
		t.Parallel()
		h := newHistory(t)
		tree := filepath.Join(t.TempDir(), "tree")
		h.git("worktree", "add", "-q", "-b", "feat", tree)
		here, err := ReadCheckout(t.Context(), h.clone(), tree, h.base())
		require.NoError(t, err)
		assert.Equal(t, Checkout{"feat", h.base(), false}, here)
	})
}

func TestCloneBranches_Tip(t *testing.T) {
	t.Parallel()
	var nilBranches *CloneBranches
	assert.Empty(t, nilBranches.Tip("feat"))

	b := &CloneBranches{
		local: map[string]string{"local-and-origin": "local-sha"},
		remote: map[string]map[string]string{
			"local-and-origin": {"origin": "origin-sha", "alpha": "alpha-sha"},
			"origin-and-other": {"alpha": "alpha-sha", "origin": "origin-sha", "zeta": "zeta-sha"},
			"remotes-only":     {"zeta": "zeta-sha", "beta": "beta-sha"},
		},
	}
	assert.Empty(t, b.Tip(""))
	assert.Empty(t, b.Tip("missing"))
	assert.Equal(t, "local-sha", b.Tip("local-and-origin"), "local overrides origin")
	assert.Equal(t, "origin-sha", b.Tip("origin-and-other"), "origin overrides non-origin remotes")
	assert.Equal(t, "beta-sha", b.Tip("remotes-only"), "first lexical remote when no local or origin")
}
