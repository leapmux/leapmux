package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// git runs a git command in dir and returns its trimmed stdout.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// Every repo NewGitRepo hands out comes from one shared template, so the thing
// most worth pinning is that sharing the TEMPLATE does not mean sharing the
// REPO: hundreds of tests mutate these, and a leak between two of them would
// surface as an unrelated test failing somewhere else entirely.
func TestNewGitRepo_ReposAreIndependent(t *testing.T) {
	t.Parallel()

	a := NewGitRepo(t)
	b := NewGitRepo(t)
	require.NotEqual(t, a, b)

	git(t, a, "commit", "--allow-empty", "-m", "only-in-a")
	git(t, a, "branch", "branch-only-in-a")

	assert.Equal(t, "init", git(t, b, "log", "-1", "--pretty=%s"),
		"a commit in one repo must not be visible in another")
	assert.Empty(t, git(t, b, "branch", "--list", "branch-only-in-a"),
		"a branch created in one repo must not appear in another")
}

// The initial branch is pinned rather than inherited: a host without
// init.defaultBranch lands on `master`, and the worker suites address the
// branch by name (refs/heads/main, origin/main..HEAD, switch-to-main).
func TestNewGitRepo_InitialBranchIsMain(t *testing.T) {
	t.Parallel()

	dir := NewGitRepo(t)
	assert.Equal(t, "main", git(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "init", git(t, dir, "log", "-1", "--pretty=%s"),
		"the repo must arrive with its initial commit already made")
}

// The background-writer settings are the reason these repos survive
// t.TempDir() cleanup. A host with core.fsmonitor on (macOS dev machines
// commonly do) makes git spawn a daemon per repo that outlives the command,
// keeps writing under .git, and races the cleanup -- which surfaces as
// "TempDir RemoveAll cleanup: ... directory not empty" against whichever test
// happened to own the dir, not against the daemon. gc/maintenance are the same
// hazard in slower motion.
//
// Asserted on the MATERIALIZED repo, not on the template build, because a `-c`
// override on `git init` would satisfy the build and leave every copy exposed.
func TestNewGitRepo_DisablesBackgroundWriters(t *testing.T) {
	t.Parallel()

	dir := NewGitRepo(t)
	for _, tc := range []struct{ key, want string }{
		{"core.fsmonitor", "false"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
	} {
		assert.Equal(t, tc.want, git(t, dir, "config", "--local", tc.key),
			"%s must be pinned in the repo's own config, not left to the host's", tc.key)
	}
}

// A bare clone that a test creates carries none of those settings until the
// test pins them, and a push into it runs Git's automatic maintenance.
func TestPinGitTestConfig_PinsABareClone(t *testing.T) {
	t.Parallel()

	bare := filepath.Join(t.TempDir(), "remote.git")
	git(t, NewGitRepo(t), "clone", "--bare", ".", bare)
	PinGitTestConfig(t, bare)
	for _, tc := range []struct{ key, want string }{
		{"core.fsmonitor", "false"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"core.longpaths", "true"},
	} {
		assert.Equal(t, tc.want, git(t, bare, "config", "--local", tc.key), tc.key)
	}
}

// The repos are handed to tests that add worktrees, so a materialized copy has
// to be a fully working repo and not merely a directory of the right shape.
func TestNewGitRepo_SupportsWorktrees(t *testing.T) {
	t.Parallel()

	dir := NewGitRepo(t)
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, dir, "worktree", "add", "-b", "wt-branch", wt)

	assert.Equal(t, "wt-branch", git(t, wt, "rev-parse", "--abbrev-ref", "HEAD"))
	assert.Equal(t, "init", git(t, wt, "log", "-1", "--pretty=%s"))
}

func TestGitReposSupportLongWorktreeMarkerPaths(t *testing.T) {
	t.Parallel()
	for _, create := range []struct {
		name string
		repo func(*testing.T) string
	}{{"committed", NewGitRepo}, {"empty", NewEmptyGitRepo}} {
		t.Run(create.name, func(t *testing.T) {
			t.Parallel()
			dir := create.repo(t)
			assert.Equal(t, "true", git(t, dir, "config", "--local", "core.longpaths"))
			if create.name == "empty" {
				git(t, dir, "config", "user.name", "Test")
				git(t, dir, "config", "user.email", "test@test.com")
				git(t, dir, "commit", "--allow-empty", "-m", "init")
			}
			// Git for Windows limits GIT_DIR even with core.longpaths.
			// Make the removal marker cross MAX_PATH inside a shorter Git directory.
			parent := filepath.Join(dir, ".git", "worktrees")
			wt := filepath.Join(t.TempDir(), strings.Repeat("w", max(1, 150-len(parent))))
			git(t, dir, "worktree", "add", "-b", "long-marker", wt)
			gitDir := git(t, wt, "rev-parse", "--path-format=absolute", "--git-dir")
			metadata := filepath.Join(gitDir, "leapmux")
			require.NoError(t, os.Mkdir(metadata, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(metadata, "worktree-id"), []byte(id.Generate()), 0600))
			marker := filepath.Join(metadata, "removal-"+strings.Repeat("a", 64)+"-"+id.Generate())
			require.Greater(t, len(marker), 260)
			require.NoError(t, os.WriteFile(marker, []byte(id.Generate()), 0o600))
			git(t, dir, "worktree", "remove", "--force", wt)
			assert.NoDirExists(t, wt)
			assert.NoDirExists(t, gitDir)
		})
	}
}

func TestStageLocalSubmodule_CommitsAGitlinkWithoutTheSubmoduleShell(t *testing.T) {
	t.Parallel()

	repo := NewGitRepo(t)
	source := NewGitRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(source, "lib.txt"), []byte("lib\n"), 0o600))
	git(t, source, "add", "lib.txt")
	git(t, source, "commit", "-m", "Add library file")

	StageLocalSubmodule(t, repo, source, "vendor/lib")
	git(t, repo, "commit", "-m", "Add submodule")

	assert.Equal(t, "160000", strings.Fields(git(t, repo, "ls-files", "--stage", "--", "vendor/lib"))[0])
	assert.FileExists(t, filepath.Join(repo, "vendor", "lib", "lib.txt"))
	assert.Contains(t, git(t, repo, "config", "-f", ".gitmodules", "--get", "submodule.vendor/lib.url"), "file://")

	wt := filepath.Join(t.TempDir(), "wt")
	git(t, repo, "worktree", "add", "-b", "sub-wt", wt)
	entries, err := os.ReadDir(filepath.Join(wt, "vendor", "lib"))
	require.NoError(t, err)
	require.Empty(t, entries)

	CheckoutLocalSubmodule(t, wt, "vendor/lib")
	assert.FileExists(t, filepath.Join(wt, "vendor", "lib", "lib.txt"))
}

func TestInitBareGitRepo_AcceptsPushesAndDisablesBackgroundWriters(t *testing.T) {
	t.Parallel()

	bare := t.TempDir()
	InitBareGitRepo(t, bare)
	assert.Equal(t, "true", git(t, bare, "rev-parse", "--is-bare-repository"))
	for _, tc := range []struct{ key, want string }{
		{"core.fsmonitor", "false"},
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
		{"core.longpaths", "true"},
	} {
		assert.Equal(t, tc.want, git(t, bare, "config", "--local", tc.key), tc.key)
	}

	repo := NewGitRepo(t)
	git(t, repo, "remote", "add", "origin", bare)
	git(t, repo, "push", "-u", "origin", "main")
	assert.Equal(t, git(t, repo, "rev-parse", "HEAD"), git(t, bare, "rev-parse", "refs/heads/main"))
}
