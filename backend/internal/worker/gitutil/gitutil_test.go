package gitutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/repoidentity"
	"github.com/leapmux/leapmux/util/pathutil"
)

// initRepo creates a temporary git repo with an initial commit and returns its
// path. The tests here read `refs/heads/main` and `origin/main` by name, so
// they need the initial branch pinned rather than inherited from the host's
// init.defaultBranch -- which testutil.NewGitRepo does.
func initRepo(t *testing.T) string {
	t.Helper()
	return testutil.NewGitRepo(t)
}

func addRemote(t *testing.T, dir, name, url string) {
	t.Helper()
	require.NoError(t, Run(t.Context(), dir, "remote", "add", name, url))
}

func TestReadRemoteIdentity(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		remotes []string
		config  []string
		want    RemoteIdentity
	}{
		"HTTPS": {remotes: []string{"origin", "https://github.com/Acme/Api.git"}, want: RemoteIdentity{OriginURL: "https://github.com/Acme/Api.git", RepositoryKey: "github.com/acme/api"}},
		// Not GitHub: the developer who runs this test can have an insteadOf for it.
		"SSH":                 {remotes: []string{"origin", "git@git.example.com:acme/api.git"}, want: RemoteIdentity{OriginURL: "git@git.example.com:acme/api.git", RepositoryKey: "git.example.com/acme/api"}},
		"a password":          {remotes: []string{"origin", "https://me:secret@github.com/acme/api.git"}, want: RemoteIdentity{OriginURL: "https://github.com/acme/api.git", RepositoryKey: "github.com/acme/api"}},
		"a password for SSH":  {remotes: []string{"origin", "ssh://git:secret@git.example.com/acme/api"}, want: RemoteIdentity{OriginURL: "ssh://git@git.example.com/acme/api", RepositoryKey: "git.example.com/acme/api"}},
		"a fork":              {remotes: []string{"origin", "https://github.com/me/api", "upstream", "https://github.com/acme/api"}, want: RemoteIdentity{OriginURL: "https://github.com/me/api", RepositoryKey: "github.com/acme/api"}},
		"only another remote": {remotes: []string{"company", "https://git.example.com/team/api"}, want: RemoteIdentity{RepositoryKey: "git.example.com/team/api"}},
		"insteadOf": {
			remotes: []string{"origin", "gh:acme/api"}, config: []string{"url.https://github.com/.insteadOf", "gh:"},
			want: RemoteIdentity{OriginURL: "https://github.com/acme/api", RepositoryKey: "github.com/acme/api"},
		},
		"a partial clone": {
			remotes: []string{"origin", "https://github.com/acme/api"}, config: []string{"remote.origin.partialCloneFilter", "blob:none"},
			want: RemoteIdentity{OriginURL: "https://github.com/acme/api", RepositoryKey: "github.com/acme/api"},
		},
		"no remote": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := initRepo(t)
			for i := 0; i < len(c.remotes); i += 2 {
				addRemote(t, dir, c.remotes[i], c.remotes[i+1])
			}
			if c.config != nil {
				require.NoError(t, Run(t.Context(), dir, "config", c.config[0], c.config[1]))
			}
			assert.Equal(t, c.want, ReadRemoteIdentity(t.Context(), dir))
		})
	}
	assert.Zero(t, ReadRemoteIdentity(t.Context(), t.TempDir()), "no repository")
	assert.Zero(t, ReadRemoteIdentity(t.Context(), filepath.Join(t.TempDir(), "nonexistent")))
}

// The shared memory says that the facts of a repository no longer hold when an agent leaves the
// repository. A failure of Git must not look the same.
func TestRemoteURLs_NoRepositoryAndAFailure(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "nonexistent")} {
		_, err := RemoteURLs(t.Context(), dir)
		require.ErrorIs(t, err, repoidentity.ErrNoRepository)
	}
	dir := testutil.NewGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core\n"), 0o600))
	_, err := RemoteURLs(t.Context(), dir)
	require.Error(t, err)
	require.NotErrorIs(t, err, repoidentity.ErrNoRepository)
	assert.Zero(t, ReadRemoteIdentity(t.Context(), dir))
}

// Git finds a bare repository only when somebody states its directory.
func TestReadRemoteIdentity_ACloneOfABareRepository(t *testing.T) {
	t.Parallel()
	bare := filepath.Join(t.TempDir(), "api.git")
	require.NoError(t, Run(t.Context(), initRepo(t), "clone", "--bare", ".", bare))
	require.NoError(t, Repository{GitDir: bare}.Run(t.Context(), "remote", "set-url", "origin", "https://github.com/acme/api"))
	clone := initRepo(t)
	addRemote(t, clone, "origin", bare)
	assert.Equal(t, RemoteIdentity{OriginURL: bare, RepositoryKey: "github.com/acme/api"}, ReadRemoteIdentity(t.Context(), clone))
}

// Git opens a remote that is a path in its own way: it adds ".git", it reads a bundle file, and it never
// searches the parents of the path.
func TestRepositorySource_ARemoteThatIsAPath(t *testing.T) {
	t.Parallel()
	ensure := func(t *testing.T, folder string) string {
		t.Helper()
		key, err := repoidentity.EnsureKey(t.Context(), RepositorySource, folder)
		require.NoError(t, err)
		keys, err := repoidentity.Keys(t.Context(), RepositorySource, folder)
		require.NoError(t, err)
		assert.Equal(t, []string{key}, keys)
		return key
	}
	clone := func(t *testing.T, source string) string {
		t.Helper()
		folder := filepath.Join(t.TempDir(), "clone")
		require.NoError(t, Run(t.Context(), t.TempDir(), "clone", source, folder))
		return folder
	}
	bare := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "api.git")
		require.NoError(t, Run(t.Context(), initRepo(t), "clone", "--bare", ".", path))
		require.NoError(t, Repository{GitDir: path}.Run(t.Context(), "remote", "remove", "origin"))
		return path
	}

	t.Run("a bare repository without its .git", func(t *testing.T) {
		t.Parallel()
		source := bare(t)
		short, full := clone(t, strings.TrimSuffix(source, ".git")), clone(t, source)
		assert.Empty(t, ReadRemoteIdentity(t.Context(), short).RepositoryKey)
		assert.NoDirExists(t, filepath.Join(source, "leapmux"), "a read creates nothing")
		key := ensure(t, short)
		assert.True(t, repoidentity.IsLocal(key))
		assert.Equal(t, key, ensure(t, full), "both clones belong to one repository")
		assert.FileExists(t, filepath.Join(source, "leapmux", "repository-id"))

		require.NoError(t, Repository{GitDir: source}.Run(t.Context(), "remote", "add", "origin", "https://git.example.com/acme/api"))
		for _, folder := range []string{short, full} {
			assert.Equal(t, "git.example.com/acme/api", ReadRemoteIdentity(t.Context(), folder).RepositoryKey)
		}
	})
	t.Run("a checkout whose folder ends with .git", func(t *testing.T) {
		t.Parallel()
		source := filepath.Join(t.TempDir(), "api.git")
		require.NoError(t, os.Rename(initRepo(t), source))
		folder := clone(t, strings.TrimSuffix(source, ".git"))
		assert.Equal(t, ensure(t, folder), ensure(t, source))
	})
	t.Run("a linked worktree", func(t *testing.T) {
		t.Parallel()
		source, worktree := initRepo(t), filepath.Join(t.TempDir(), "worktree")
		require.NoError(t, Run(t.Context(), source, "worktree", "add", worktree))
		folder := clone(t, worktree)
		assert.Equal(t, ensure(t, folder), ensure(t, source))
	})
	t.Run("a bundle file", func(t *testing.T) {
		t.Parallel()
		bundle := filepath.Join(t.TempDir(), "api.bundle")
		require.NoError(t, Run(t.Context(), initRepo(t), "bundle", "create", bundle, "HEAD", "main"))
		one, two := clone(t, bundle), clone(t, bundle)
		key := ensure(t, one)
		assert.True(t, repoidentity.IsLocal(key))
		assert.NotEqual(t, key, ensure(t, two), "a file holds no ID, so each clone has its own")
	})
	t.Run("a folder inside of another repository", func(t *testing.T) {
		t.Parallel()
		outer := initRepo(t)
		addRemote(t, outer, "origin", "https://git.example.com/me/dotfiles")
		inside := filepath.Join(outer, "api")
		require.NoError(t, os.Mkdir(inside, 0o755))
		folder := initRepo(t)
		addRemote(t, folder, "origin", inside)
		assert.Empty(t, ReadRemoteIdentity(t.Context(), folder).RepositoryKey)
		assert.True(t, repoidentity.IsLocal(ensure(t, folder)))
	})
	t.Run("a damaged repository", func(t *testing.T) {
		t.Parallel()
		source := bare(t)
		folder := clone(t, source)
		require.NoError(t, os.WriteFile(filepath.Join(source, "config"), []byte("[core\n"), 0o600))
		_, err := repoidentity.EnsureKey(t.Context(), RepositorySource, folder)
		assert.Error(t, err, "nobody can say which key it has")
		assert.NoFileExists(t, filepath.Join(folder, ".git", "leapmux", "repository-id"))
	})
}

func TestGetToplevel(t *testing.T) {
	t.Run("returns absolute repo root for repo root", func(t *testing.T) {
		dir := initRepo(t)
		got := GetToplevel(context.Background(), dir)
		require.NotEmpty(t, got)
		expected, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)
		gotResolved, err := filepath.EvalSymlinks(got)
		require.NoError(t, err)
		assert.Equal(t, expected, gotResolved)
	})

	t.Run("returns repo root when called from a subdirectory", func(t *testing.T) {
		dir := initRepo(t)
		sub := filepath.Join(dir, "src", "nested")
		require.NoError(t, os.MkdirAll(sub, 0o755))

		got := GetToplevel(context.Background(), sub)
		require.NotEmpty(t, got)
		expected, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)
		gotResolved, err := filepath.EvalSymlinks(got)
		require.NoError(t, err)
		assert.Equal(t, expected, gotResolved)
	})

	t.Run("returns empty string for non-git directory", func(t *testing.T) {
		dir := t.TempDir()
		got := GetToplevel(context.Background(), dir)
		assert.Empty(t, got)
	})

	t.Run("returns empty string for nonexistent directory", func(t *testing.T) {
		got := GetToplevel(context.Background(), filepath.Join(t.TempDir(), "nope"))
		assert.Empty(t, got)
	})
}

func TestGetToplevelInfo(t *testing.T) {
	// GetToplevelInfo bundles the toplevel probe with the worktree
	// disposition so one rev-parse answers both. The disposition is
	// derived by comparing `--git-dir` to `--git-common-dir` — they
	// differ only for linked worktrees.
	t.Run("non-worktree repo: IsWorktree=false, Toplevel matches repo root", func(t *testing.T) {
		dir := initRepo(t)
		info := GetToplevelInfo(context.Background(), dir)
		assert.False(t, info.IsWorktree, "main repo root must not be flagged as a worktree")
		require.NotEmpty(t, info.Toplevel)
		expected, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)
		gotResolved, err := filepath.EvalSymlinks(info.Toplevel)
		require.NoError(t, err)
		assert.Equal(t, expected, gotResolved)
		gotRepoRoot, err := filepath.EvalSymlinks(info.RepoRoot)
		require.NoError(t, err)
		assert.Equal(t, expected, gotRepoRoot, "RepoRoot must match the main repo root")
	})

	t.Run("linked worktree: IsWorktree=true, Toplevel is the worktree dir", func(t *testing.T) {
		repoDir := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		cmd := exec.Command("git", "-C", repoDir, "worktree", "add", "-b", "wt-branch", wtDir)
		require.NoError(t, cmd.Run())

		info := GetToplevelInfo(context.Background(), wtDir)
		assert.True(t, info.IsWorktree, "linked worktree must be flagged")
		require.NotEmpty(t, info.Toplevel)
		expected, err := filepath.EvalSymlinks(wtDir)
		require.NoError(t, err)
		gotResolved, err := filepath.EvalSymlinks(info.Toplevel)
		require.NoError(t, err)
		assert.Equal(t, expected, gotResolved, "Toplevel must point at the worktree dir, not the main repo root")
		expectedRepoRoot, err := filepath.EvalSymlinks(repoDir)
		require.NoError(t, err)
		gotRepoRoot, err := filepath.EvalSymlinks(info.RepoRoot)
		require.NoError(t, err)
		assert.Equal(t, expectedRepoRoot, gotRepoRoot, "RepoRoot must point at the main repo root shared with the worktree")
	})

	t.Run("non-git directory: zero value", func(t *testing.T) {
		info := GetToplevelInfo(context.Background(), t.TempDir())
		assert.Empty(t, info.Toplevel)
		assert.False(t, info.IsWorktree)
	})

	t.Run("subdirectory of a linked worktree still reports IsWorktree=true", func(t *testing.T) {
		// `--git-dir` vs `--git-common-dir` is invariant to the subdir
		// the probe runs from, so deep paths inside a worktree must
		// still flip the worktree flag.
		repoDir := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		cmd := exec.Command("git", "-C", repoDir, "worktree", "add", "-b", "deep-wt", wtDir)
		require.NoError(t, cmd.Run())
		sub := filepath.Join(wtDir, "a", "b")
		require.NoError(t, os.MkdirAll(sub, 0o755))

		info := GetToplevelInfo(context.Background(), sub)
		assert.True(t, info.IsWorktree)
	})

	t.Run("repo path containing a newline still parses (last two lines are the .git dirs)", func(t *testing.T) {
		// Regression: the parser used to require exactly 3 newline-
		// separated fields and returned the zero value for anything
		// else, silently dropping a repo whose path contained a newline
		// (legal POSIX, very rare). Counting from the end — the .git
		// paths are the last two lines, everything before them is the
		// (possibly multi-line) toplevel — handles the edge case.
		//
		// Skip on systems where the FS rejects newlines in directory
		// names (Windows + some macOS sandboxes).
		base := t.TempDir()
		dirty := filepath.Join(base, "with\nnewline")
		if err := os.MkdirAll(dirty, 0o755); err != nil {
			t.Skipf("filesystem rejected newline-in-path: %v", err)
		}
		cmd := exec.Command("git", "-C", dirty, "init")
		if err := cmd.Run(); err != nil {
			t.Skipf("git refused newline-in-path: %v", err)
		}
		info := GetToplevelInfo(context.Background(), dirty)
		// IsWorktree must still be reportable (no zero-value short-
		// circuit), and Toplevel must NOT collapse to empty.
		assert.False(t, info.IsWorktree, "main repo with newline in path must not be flagged as worktree")
		assert.NotEmpty(t, info.Toplevel, "newline-in-path must not silently zero Toplevel")
	})
}

func TestGetGitStatus_IsWorktree(t *testing.T) {
	// fanoutGitStatusProbes routes through GetToplevelInfo so every
	// GitRepoStatus / Terminal git probe carries the worktree
	// disposition. Pin both ends of the dichotomy so a future probe
	// reshuffle can't drop the field.
	t.Run("populates IsWorktree=false for a main repo", func(t *testing.T) {
		dir := initRepo(t)
		status := GetGitStatus(context.Background(), dir)
		require.NotNil(t, status)
		assert.False(t, status.GetIsWorktree())
		assert.NotEmpty(t, status.GetToplevel())
		expected, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)
		gotRepoRoot, err := filepath.EvalSymlinks(status.GetRepoRoot())
		require.NoError(t, err)
		assert.Equal(t, expected, gotRepoRoot, "GitRepoStatus.RepoRoot must point to the main repo root")
	})

	t.Run("populates IsWorktree=true for a linked worktree", func(t *testing.T) {
		repoDir := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt")
		cmd := exec.Command("git", "-C", repoDir, "worktree", "add", "-b", "status-wt", wtDir)
		require.NoError(t, cmd.Run())
		status := GetGitStatus(context.Background(), wtDir)
		require.NotNil(t, status)
		assert.True(t, status.GetIsWorktree(), "GitRepoStatus.IsWorktree must mirror the worktree disposition so DeleteBranchDialog can hint without re-probing")
		expectedRepoRoot, err := filepath.EvalSymlinks(repoDir)
		require.NoError(t, err)
		gotRepoRoot, err := filepath.EvalSymlinks(status.GetRepoRoot())
		require.NoError(t, err)
		assert.Equal(t, expectedRepoRoot, gotRepoRoot, "GitRepoStatus.RepoRoot must resolve to the shared main repo root for linked worktrees")
	})
}

func TestRepoRootFromWorktreePaths(t *testing.T) {
	t.Parallel()
	// The function returns native paths: filepath.Dir rewrites the separators
	// on Windows, so every input and expectation is native too.
	p := filepath.FromSlash

	t.Run("main checkout returns toplevel", func(t *testing.T) {
		got := repoRootFromWorktreePaths(WorktreePaths{
			TopLevel:  p("/work/app"),
			GitDir:    p("/work/app/.git"),
			CommonDir: p("/work/app/.git"),
		})
		assert.Equal(t, p("/work/app"), got)
	})

	t.Run("linked worktree resolves parent of .git common dir", func(t *testing.T) {
		got := repoRootFromWorktreePaths(WorktreePaths{
			TopLevel:  p("/work/app-hotfix"),
			GitDir:    p("/work/app/.git/worktrees/app-hotfix"),
			CommonDir: p("/work/app/.git"),
		})
		assert.Equal(t, p("/work/app"), got)
	})

	t.Run("linked worktree of bare repo returns bare common dir", func(t *testing.T) {
		got := repoRootFromWorktreePaths(WorktreePaths{
			TopLevel:  p("/work/app-wt"),
			GitDir:    p("/repos/app.git/worktrees/app-wt"),
			CommonDir: p("/repos/app.git"),
		})
		assert.Equal(t, p("/repos/app.git"), got)
	})

	t.Run("empty common dir falls back to toplevel", func(t *testing.T) {
		got := repoRootFromWorktreePaths(WorktreePaths{
			TopLevel: p("/work/app"),
			GitDir:   p("/work/app/.git"),
		})
		assert.Equal(t, p("/work/app"), got)
	})
}

func TestGetToplevelInfo_NonStandardRepoRoot(t *testing.T) {
	t.Parallel()

	runGit := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}

	t.Run("separate git dir resolves identical common anchor for primary and linked worktrees", func(t *testing.T) {
		t.Parallel()

		base := t.TempDir()
		primary := filepath.Join(base, "primary")
		admin := filepath.Join(base, "admin-storage")
		linked := filepath.Join(base, "linked")
		require.NoError(t, os.MkdirAll(primary, 0o755))

		initCmd := exec.Command("git", "init", "-b", "main", "--separate-git-dir="+admin, primary)
		out, err := initCmd.CombinedOutput()
		require.NoError(t, err, "git init failed: %s", string(out))
		runGit(t, primary, "config", "core.fsmonitor", "false")
		runGit(t, primary, "config", "gc.auto", "0")
		runGit(t, primary, "config", "maintenance.auto", "false")
		runGit(t, primary, "config", "user.name", "Test")
		runGit(t, primary, "config", "user.email", "test@example.com")
		require.NoError(t, os.WriteFile(filepath.Join(primary, "README.md"), []byte("hi\n"), 0o644))
		runGit(t, primary, "add", "README.md")
		runGit(t, primary, "commit", "-m", "init")
		runGit(t, primary, "worktree", "add", "-b", "linked", linked)

		ctx := context.Background()
		primaryInfo := GetToplevelInfo(ctx, primary)
		linkedInfo := GetToplevelInfo(ctx, linked)
		expectedAnchor := pathutil.Canonicalize(admin)
		assert.Equal(t, expectedAnchor, primaryInfo.RepoRoot)
		assert.Equal(t, expectedAnchor, linkedInfo.RepoRoot)
		assert.Equal(t, primaryInfo.RepoRoot, linkedInfo.RepoRoot)
	})

	t.Run("submodule and its linked worktree resolve identical modules anchor", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		subOrigin := initRepo(t)
		super := initRepo(t)
		subDir := filepath.Join(super, "sub")
		subWt := filepath.Join(t.TempDir(), "sub-wt")

		testutil.StageLocalSubmodule(t, super, subOrigin, "sub")
		runGit(t, super, "commit", "-m", "Add submodule")
		runGit(t, subDir, "config", "core.fsmonitor", "false")
		runGit(t, subDir, "config", "gc.auto", "0")
		runGit(t, subDir, "config", "maintenance.auto", "false")
		runGit(t, subDir, "worktree", "add", "-b", "sub-wt", subWt)

		subInfo := GetToplevelInfo(ctx, subDir)
		wtInfo := GetToplevelInfo(ctx, subWt)
		expectedAnchor := pathutil.Canonicalize(filepath.Join(super, ".git", "modules", "sub"))
		assert.Equal(t, expectedAnchor, subInfo.RepoRoot)
		assert.Equal(t, expectedAnchor, wtInfo.RepoRoot)
		assert.Equal(t, subInfo.RepoRoot, wtInfo.RepoRoot)
	})
}

func TestGetGitStatus_Toplevel(t *testing.T) {
	t.Run("populates toplevel for a regular repo", func(t *testing.T) {
		dir := initRepo(t)
		status := GetGitStatus(context.Background(), dir)
		require.NotNil(t, status)
		require.NotEmpty(t, status.Toplevel)
		expected, err := filepath.EvalSymlinks(dir)
		require.NoError(t, err)
		got, err := filepath.EvalSymlinks(status.Toplevel)
		require.NoError(t, err)
		assert.Equal(t, expected, got)
	})

	t.Run("distinct repos yield distinct toplevels", func(t *testing.T) {
		repoA := initRepo(t)
		repoB := initRepo(t)
		sa := GetGitStatus(context.Background(), repoA)
		sb := GetGitStatus(context.Background(), repoB)
		require.NotNil(t, sa)
		require.NotNil(t, sb)
		assert.NotEmpty(t, sa.Toplevel)
		assert.NotEmpty(t, sb.Toplevel)
		assert.NotEqual(t, sa.Toplevel, sb.Toplevel)
	})
}

func TestGetGitStatus_OriginURL(t *testing.T) {
	t.Run("includes origin URL in status", func(t *testing.T) {
		dir := initRepo(t)
		expected := "https://github.com/example/repo.git"
		cmd := exec.Command("git", "-C", dir, "remote", "add", "origin", expected)
		require.NoError(t, cmd.Run())

		status := GetGitStatus(context.Background(), dir)
		require.NotNil(t, status)
		assert.Equal(t, expected, status.OriginUrl)
	})

	t.Run("origin URL is empty when no remote", func(t *testing.T) {
		dir := initRepo(t)

		status := GetGitStatus(context.Background(), dir)
		require.NotNil(t, status)
		assert.Empty(t, status.OriginUrl)
	})
}

func TestGetGitStatus_Branch(t *testing.T) {
	dir := initRepo(t)
	status := GetGitStatus(context.Background(), dir)
	require.NotNil(t, status)
	assert.NotEmpty(t, status.Branch)
}

func TestGetGitStatus_Modified(t *testing.T) {
	dir := initRepo(t)

	filePath := filepath.Join(dir, "test.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("hello"), 0o644))
	cmd := exec.Command("git", "-C", dir, "add", "test.txt")
	require.NoError(t, cmd.Run())
	cmd = exec.Command("git", "-C", dir, "commit", "-m", "add test.txt")
	require.NoError(t, cmd.Run())

	require.NoError(t, os.WriteFile(filePath, []byte("world"), 0o644))

	status := GetGitStatus(context.Background(), dir)
	require.NotNil(t, status)
	assert.True(t, status.Modified)
}

func TestGetGitStatus_Untracked(t *testing.T) {
	dir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("new"), 0o644))

	status := GetGitStatus(context.Background(), dir)
	require.NotNil(t, status)
	assert.True(t, status.Untracked)
}

func TestGetGitStatus_NonGitDir(t *testing.T) {
	dir := t.TempDir()
	status := GetGitStatus(context.Background(), dir)
	assert.Nil(t, status)
}

func TestGetGitStatus_DetachedHEAD(t *testing.T) {
	dir := initRepo(t)

	// Get the current commit SHA.
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD")
	out, err := cmd.Output()
	require.NoError(t, err)
	expectedSHA := string(out[:len(out)-1]) // trim newline

	// Detach HEAD by checking out the commit directly.
	cmd = exec.Command("git", "-C", dir, "checkout", "--detach", "HEAD")
	require.NoError(t, cmd.Run())

	status := GetGitStatus(context.Background(), dir)
	require.NotNil(t, status)
	// Should show short SHA, not empty string or "HEAD".
	assert.Equal(t, expectedSHA, status.Branch)
}

// TestBatchGetGitStatus_HappyPath runs BatchGetGitStatus across three
// distinct repositories and verifies every slot receives a non-nil
// status with the expected origin URL. This is the base case: no
// duplicates, no empty strings, N unique repos → N results.
func TestBatchGetGitStatus_HappyPath(t *testing.T) {
	dir1 := initRepo(t)
	dir2 := initRepo(t)
	dir3 := initRepo(t)
	for dir, origin := range map[string]string{
		dir1: "https://example.com/one.git",
		dir2: "https://example.com/two.git",
		dir3: "https://example.com/three.git",
	} {
		cmd := exec.Command("git", "-C", dir, "remote", "add", "origin", origin)
		require.NoError(t, cmd.Run())
	}

	results := BatchGetGitStatus(context.Background(), []string{dir1, dir2, dir3})
	require.Len(t, results, 3)
	assert.Equal(t, "https://example.com/one.git", results[0].GetOriginUrl())
	assert.Equal(t, "https://example.com/two.git", results[1].GetOriginUrl())
	assert.Equal(t, "https://example.com/three.git", results[2].GetOriginUrl())
}

// TestBatchGetGitStatus_DeduplicatesIdenticalPaths verifies that
// multiple slots pointing at the same directory receive the same
// status pointer (one git shell-out, reused across slots). This is
// the whole point of batching — multiple agent/terminal tabs on the
// same repo shouldn't pay N× `git status` cost.
func TestBatchGetGitStatus_DeduplicatesIdenticalPaths(t *testing.T) {
	dir := initRepo(t)
	cmd := exec.Command("git", "-C", dir, "remote", "add", "origin", "https://example.com/shared.git")
	require.NoError(t, cmd.Run())

	results := BatchGetGitStatus(context.Background(), []string{dir, dir, dir, dir})
	require.Len(t, results, 4)
	// All slots must share the identical pointer — proof that the
	// shell-out ran once and the result was fan-out to every slot.
	for i := 1; i < len(results); i++ {
		assert.Same(t, results[0], results[i],
			"slot %d should share the dedup'd status pointer with slot 0", i)
	}
	assert.Equal(t, "https://example.com/shared.git", results[0].GetOriginUrl())
}

// TestBatchGetGitStatus_MixedDirsAndEmptyPaths covers the common case:
// some slots are real repos, some share a repo, some are empty string
// (e.g. terminals with no shell_start_dir). Empty-string slots must
// map to nil; duplicates must dedupe; unique repos must get their own
// status.
func TestBatchGetGitStatus_MixedDirsAndEmptyPaths(t *testing.T) {
	repoA := initRepo(t)
	repoB := initRepo(t)
	require.NoError(t, exec.Command("git", "-C", repoA, "remote", "add", "origin", "https://example.com/a.git").Run())
	require.NoError(t, exec.Command("git", "-C", repoB, "remote", "add", "origin", "https://example.com/b.git").Run())

	results := BatchGetGitStatus(context.Background(), []string{repoA, "", repoA, repoB, ""})
	require.Len(t, results, 5)

	assert.NotNil(t, results[0])
	assert.Nil(t, results[1], "empty path must map to nil")
	assert.Same(t, results[0], results[2], "repoA slots must share the dedup'd pointer")
	assert.NotNil(t, results[3])
	assert.NotSame(t, results[0], results[3], "different repos must yield different results")
	assert.Nil(t, results[4], "second empty path must also map to nil")

	assert.Equal(t, "https://example.com/a.git", results[0].GetOriginUrl())
	assert.Equal(t, "https://example.com/b.git", results[3].GetOriginUrl())
}

// TestBatchGetGitStatus_NonGitDirsYieldNil verifies that
// non-repository paths flow through as nil (matching GetGitStatus's
// behavior for non-repo directories). Mixed with a real repo so we
// also confirm the real one succeeds alongside.
func TestBatchGetGitStatus_NonGitDirsYieldNil(t *testing.T) {
	repo := initRepo(t)
	notGit := t.TempDir()

	results := BatchGetGitStatus(context.Background(), []string{repo, notGit})
	require.Len(t, results, 2)
	assert.NotNil(t, results[0])
	assert.Nil(t, results[1], "non-git directory should map to nil")
}

// TestBatchGetGitStatus_EmptyInput handles the empty-slice edge case
// that would otherwise panic or hang if the fan-out logic assumes ≥1
// entry.
func TestBatchGetGitStatus_EmptyInput(t *testing.T) {
	results := BatchGetGitStatus(context.Background(), nil)
	assert.Empty(t, results)

	results = BatchGetGitStatus(context.Background(), []string{})
	assert.Empty(t, results)
}

// TestBatchGetGitStatus_AllEmptyPathsYieldNilSlice confirms that a
// batch of only empty-string inputs produces a slice of the correct
// length, fully populated with nil — no git shell-outs run.
func TestBatchGetGitStatus_AllEmptyPathsYieldNilSlice(t *testing.T) {
	results := BatchGetGitStatus(context.Background(), []string{"", "", ""})
	require.Len(t, results, 3)
	for i, r := range results {
		assert.Nil(t, r, "slot %d should be nil for empty-path input", i)
	}
}

// TestGetGitStatus_HonorsCtxCancellation pins the cancellation contract
// runAgentStartup depends on: when CloseTab lands during the phase-1
// "Checking Git status…" shell-out, the startup context cancels and the
// in-flight `git` processes must not continue — GetGitStatus returns nil
// (the failure path) and does not block past the cancel.
func TestGetGitStatus_HonorsCtxCancellation(t *testing.T) {
	dir := initRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before call

	status := GetGitStatus(ctx, dir)
	assert.Nil(t, status,
		"GetGitStatus must surface cancellation as a nil result, not silently run git to completion")
}

// TestIsBranchInUse_HonorsCtxCancellation pins the cancellation contract
// the validateCreateWorktree errgroup depends on: when the parent ctx
// cancels mid-call (e.g. the dialog tears down before the worktree-list
// shell-out returns), IsBranchInUse must surface the cancellation as an
// error instead of letting the git subprocess run to completion.
func TestIsBranchInUse_HonorsCtxCancellation(t *testing.T) {
	dir := initRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled before call

	inUse, err := IsBranchInUse(ctx, dir, "main")
	require.Error(t, err,
		"IsBranchInUse must surface cancellation as an error, not silently run git to completion")
	assert.False(t, inUse, "cancelled call must not report a false-positive branch usage")
}

func TestLookupRef(t *testing.T) {
	t.Run("local branch only", func(t *testing.T) {
		dir := initRepo(t)
		// Create a local branch on the existing commit.
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature").Run())

		local, remote, err := LookupRef(context.Background(), dir, "feature")
		require.NoError(t, err)
		assert.True(t, local)
		assert.False(t, remote)
	})

	t.Run("remote-tracking ref only", func(t *testing.T) {
		dir := initRepo(t)
		// Stage a remote-tracking ref under refs/remotes/origin/feature
		// without a matching local branch.
		require.NoError(t, exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/feature", "HEAD").Run())

		local, remote, err := LookupRef(context.Background(), dir, "origin/feature")
		require.NoError(t, err)
		assert.False(t, local)
		assert.True(t, remote)
	})

	t.Run("both local and remote", func(t *testing.T) {
		dir := initRepo(t)
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature").Run())
		require.NoError(t, exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/feature", "HEAD").Run())

		// Local lookup for "feature" hits refs/heads/feature; a hypothetical
		// remote-tracking ref refs/remotes/feature doesn't exist (the remote
		// one would be `origin/feature`), so only local should be true.
		local, remote, err := LookupRef(context.Background(), dir, "feature")
		require.NoError(t, err)
		assert.True(t, local)
		assert.False(t, remote)
	})

	t.Run("missing branch returns both false without error", func(t *testing.T) {
		dir := initRepo(t)
		local, remote, err := LookupRef(context.Background(), dir, "nonexistent")
		require.NoError(t, err)
		assert.False(t, local)
		assert.False(t, remote)
	})

	t.Run("non-git directory surfaces git error", func(t *testing.T) {
		dir := t.TempDir()
		_, _, err := LookupRef(context.Background(), dir, "main")
		// Outside a repo, git exits with a code other than 1 (typically 128),
		// so the helper does NOT swallow it — callers can distinguish "no
		// refs found" from "git crashed".
		require.Error(t, err)
	})

	t.Run("branch name with slash resolves intact", func(t *testing.T) {
		// Refs like "feature/foo" are legal — make sure the helper
		// doesn't treat the slash as a remote separator or otherwise
		// mangle the ref path it asks `git show-ref` for.
		dir := initRepo(t)
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature/foo").Run())

		local, remote, err := LookupRef(context.Background(), dir, "feature/foo")
		require.NoError(t, err)
		assert.True(t, local)
		assert.False(t, remote)
	})

	t.Run("similarly-named refs do not bleed into each other", func(t *testing.T) {
		// Regression guard: if the helper ever compares ref names by
		// substring rather than equality, a `refs/heads/feature` lookup
		// might falsely match a `refs/heads/feature-branch` ref. Test
		// that overlapping prefixes don't trigger a false positive.
		dir := initRepo(t)
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature-branch").Run())

		local, remote, err := LookupRef(context.Background(), dir, "feature")
		require.NoError(t, err)
		assert.False(t, local, "feature-branch must not satisfy a feature lookup")
		assert.False(t, remote)
	})

	t.Run("honours context cancellation", func(t *testing.T) {
		// The worktree validators run LookupRef inside an errgroup with
		// the dialog's context — make sure a cancelled context kills
		// the subprocess instead of letting it hang.
		dir := initRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		local, remote, err := LookupRef(ctx, dir, "main")
		require.Error(t, err)
		assert.False(t, local)
		assert.False(t, remote)
	})
}

func TestHasRefs(t *testing.T) {
	t.Run("returns map keyed by input ref strings", func(t *testing.T) {
		dir := initRepo(t)
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature").Run())
		require.NoError(t, exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/main", "HEAD").Run())

		found, err := HasRefs(context.Background(), dir,
			"refs/heads/feature",
			"refs/remotes/origin/main",
			"refs/heads/missing",
		)
		require.NoError(t, err)
		assert.True(t, found["refs/heads/feature"])
		assert.True(t, found["refs/remotes/origin/main"])
		assert.False(t, found["refs/heads/missing"])
	})

	t.Run("empty refs returns empty map without forking git", func(t *testing.T) {
		// The "no git binary" fallback is implicit — a non-existent dir
		// must not produce an error when the refs slice is empty, since
		// we should not be invoking git at all.
		found, err := HasRefs(context.Background(), filepath.Join(t.TempDir(), "no-repo-here"))
		require.NoError(t, err)
		assert.NotNil(t, found, "empty result must be a non-nil map, not nil")
		assert.Empty(t, found)
	})

	t.Run("all-missing refs return non-nil empty map (show-ref exit 1)", func(t *testing.T) {
		dir := initRepo(t)
		found, err := HasRefs(context.Background(), dir, "refs/heads/none", "refs/remotes/none/none")
		require.NoError(t, err, "show-ref exit code 1 (no refs found) is a success probe, not an error")
		assert.NotNil(t, found)
		assert.False(t, found["refs/heads/none"])
		assert.False(t, found["refs/remotes/none/none"])
	})

	t.Run("non-git directory surfaces a real error", func(t *testing.T) {
		dir := t.TempDir()
		_, err := HasRefs(context.Background(), dir, "refs/heads/main")
		require.Error(t, err)
	})

	t.Run("honours context cancellation", func(t *testing.T) {
		dir := initRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := HasRefs(ctx, dir, "refs/heads/main")
		require.Error(t, err)
	})

	t.Run("similarly-named refs do not bleed into each other", func(t *testing.T) {
		// Regression guard: substring matching on the show-ref output
		// would falsely match a `refs/heads/feature-x` line against a
		// `refs/heads/feature` query.
		dir := initRepo(t)
		require.NoError(t, exec.Command("git", "-C", dir, "branch", "feature-x").Run())

		found, err := HasRefs(context.Background(), dir, "refs/heads/feature")
		require.NoError(t, err)
		assert.False(t, found["refs/heads/feature"])
	})
}

func TestBranchOutputPreservesUnicodeWhitespace(t *testing.T) {
	t.Parallel()
	const branch = "\u2003topic\u00a0"
	repo := initRepo(t)
	require.NoError(t, Run(t.Context(), repo, "branch", "-m", branch))
	summary := getGitStatusV1(t.Context(), repo)
	require.NotNil(t, summary)
	assert.Equal(t, branch, summary.Branch)
	assert.Equal(t, []string{branch}, ParseLines("\t"+branch+"\r\n"))
}

func TestParseLines(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "typical multi-line for-each-ref output",
			in:   "refs/heads/main\nrefs/heads/feature\nrefs/remotes/origin/main\n",
			want: []string{"refs/heads/main", "refs/heads/feature", "refs/remotes/origin/main"},
		},
		{
			name: "trailing whitespace is trimmed",
			in:   "  main  \n  feature \n",
			want: []string{"main", "feature"},
		},
		{
			name: "interior blank lines are dropped",
			in:   "main\n\n\nfeature\n",
			want: []string{"main", "feature"},
		},
		{
			name: "no trailing newline",
			in:   "main\nfeature",
			want: []string{"main", "feature"},
		},
		{
			name: "single line",
			in:   "main",
			want: []string{"main"},
		},
		{
			name: "empty input returns nil",
			in:   "",
			want: nil,
		},
		{
			name: "only whitespace returns nil",
			in:   "   \n\t\n  ",
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ParseLines(tc.in))
		})
	}
}

func TestSplitNUL(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want []string
	}{
		{
			name: "typical NUL-terminated record stream",
			in:   []byte("first\x00second\x00third\x00"),
			want: []string{"first", "second", "third"},
		},
		{
			name: "no trailing NUL keeps the final record",
			in:   []byte("first\x00second"),
			want: []string{"first", "second"},
		},
		{
			name: "single record with trailing NUL",
			in:   []byte("only\x00"),
			want: []string{"only"},
		},
		{
			name: "single record without trailing NUL",
			in:   []byte("only"),
			want: []string{"only"},
		},
		{
			name: "empty input returns nil",
			in:   []byte{},
			want: nil,
		},
		{
			name: "nil input returns nil",
			in:   nil,
			want: nil,
		},
		{
			name: "interior empty records survive (only trailing-empty is dropped)",
			in:   []byte("a\x00\x00b\x00"),
			want: []string{"a", "", "b"},
		},
		{
			name: "record containing whitespace is preserved verbatim",
			in:   []byte(" leading\x00trailing \x00mid dle\x00"),
			want: []string{" leading", "trailing ", "mid dle"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, SplitNUL(tc.in))
		})
	}
}

func TestParseReportedGitPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a := filepath.Join(root, "repo")
	b := filepath.Join(a, ".git")
	c := filepath.Join(root, "common")

	got, ok := parseReportedGitPaths(a+"\n"+b+"\n"+c+"\n", 3)
	require.True(t, ok)
	assert.Equal(t, []string{pathutil.Canonicalize(a), pathutil.Canonicalize(b), pathutil.Canonicalize(c)}, got)

	_, ok = parseReportedGitPaths(a+"\nextra\n"+b+"\n"+c+"\n", 3)
	assert.False(t, ok, "embedded newline increases line count and must trigger separate-query fallback")

	_, ok = parseReportedGitPaths(a+"\n"+b, 2)
	assert.False(t, ok, "missing trailing newline must be rejected")

	_, ok = parseReportedGitPaths("relative/path\n"+b+"\n", 2)
	assert.False(t, ok, "relative path must be rejected")

	_, ok = parseReportedGitPaths("\n"+b+"\n", 2)
	assert.False(t, ok, "empty line must be rejected")
}

func TestParseReportedGitPathsAndHead(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	gitDir := filepath.Join(top, ".git")
	sha1 := "0123456789abcdef0123456789abcdef01234567"
	sha256 := sha1 + "0123456789abcdef01234567"

	got, ok := parseReportedGitPathsAndHead(top + "\n" + gitDir + "\n" + gitDir + "\n" + sha1 + "\nrefs/heads/main\n")
	require.True(t, ok)
	assert.True(t, got.HeadResolved)
	assert.False(t, got.HeadUnborn)
	assert.Equal(t, sha1, got.HeadSHA)
	assert.Equal(t, "refs/heads/main", got.HeadRef)
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(top), got.TopLevel))

	got256, ok := parseReportedGitPathsAndHead(top + "\n" + gitDir + "\n" + gitDir + "\n" + sha256 + "\nHEAD\n")
	require.True(t, ok)
	assert.Equal(t, sha256, got256.HeadSHA)
	assert.Equal(t, "HEAD", got256.HeadRef)

	_, ok = parseReportedGitPathsAndHead(top + "\nwith-newline\n" + gitDir + "\n" + gitDir + "\n" + sha1 + "\nrefs/heads/main\n")
	assert.False(t, ok, "embedded newline path must trigger fallback")

	_, ok = parseReportedGitPathsAndHead(top + "\n" + gitDir + "\n" + gitDir + "\nnot-a-sha\nrefs/heads/main\n")
	assert.False(t, ok, "invalid OID must trigger fallback")

	_, ok = parseReportedGitPathsAndHead(top + "\n" + gitDir + "\n" + gitDir + "\n" + sha1 + "\nmain\n")
	assert.False(t, ok, "non-symbolic-full-name line must trigger fallback")

	unborn, ok := parseUnbornPathsOutput(top + "\n" + gitDir + "\n" + gitDir + "\nHEAD\n")
	require.True(t, ok)
	assert.True(t, pathutil.SamePath(pathutil.Canonicalize(top), unborn.TopLevel))

	_, ok = parseUnbornPathsOutput(top + "\nnewline\n" + gitDir + "\n" + gitDir + "\nHEAD\n")
	assert.False(t, ok, "embedded newline in unborn output must trigger fallback")
}

func TestQueryWorktreePathsAndHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("attached branch", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		got, err := QueryWorktreePathsAndHead(ctx, repo)
		require.NoError(t, err)
		assert.True(t, got.HeadResolved)
		assert.False(t, got.HeadUnborn)
		assert.Equal(t, "refs/heads/main", got.HeadRef)
		assert.Len(t, got.HeadSHA, 40)
		assert.True(t, pathutil.SamePath(pathutil.Canonicalize(repo), got.TopLevel))
		assert.True(t, pathutil.SamePath(got.GitDir, got.CommonDir))
	})

	t.Run("detached HEAD", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		require.NoError(t, Run(ctx, repo, "checkout", "--detach"))
		got, err := QueryWorktreePathsAndHead(ctx, repo)
		require.NoError(t, err)
		assert.True(t, got.HeadResolved)
		assert.False(t, got.HeadUnborn)
		assert.Equal(t, "HEAD", got.HeadRef)
		assert.Len(t, got.HeadSHA, 40)
	})

	t.Run("unborn HEAD", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewEmptyGitRepo(t)
		got, err := QueryWorktreePathsAndHead(ctx, repo)
		require.NoError(t, err)
		assert.False(t, got.HeadResolved)
		assert.True(t, got.HeadUnborn)
		assert.Empty(t, got.HeadSHA)
		assert.True(t, pathutil.SamePath(pathutil.Canonicalize(repo), got.TopLevel))
	})

	t.Run("bare repository returns error", func(t *testing.T) {
		t.Parallel()
		bare := t.TempDir()
		testutil.InitBareGitRepo(t, bare)
		_, err := QueryWorktreePathsAndHead(ctx, bare)
		require.Error(t, err)
	})
}
