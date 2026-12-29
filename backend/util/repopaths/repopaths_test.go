package repopaths

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), string(out))
	return string(out)
}

// allExcludeEntries is the block that EnsureExcluded appends to an exclude file
// that lists no category yet.
const allExcludeEntries = ".leapmux/plans/\n.leapmux/ledgers/\n.leapmux/uploads/\n.leapmux/tmp/\n"

// assertEachCategoryIgnored asserts that Git ignores a file in each excluded
// category of dir's repository, and does not ignore the reserved .leapmux/conf.
func assertEachCategoryIgnored(t *testing.T, dir string) {
	t.Helper()
	for _, category := range excludedCategories {
		runGit(t, dir, "check-ignore", "-q", ".leapmux/"+category+"/foo")
	}
	cmd := exec.Command("git", "-C", dir, "check-ignore", "-q", ".leapmux/conf/settings.yaml")
	assert.Error(t, cmd.Run(), ".leapmux/conf must stay visible to Git")
}

func TestGitToplevelAndExclude_RegularRepoAndSubdir(t *testing.T) {
	t.Parallel()

	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "a", "b", "c")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	gotTop, ok := GitToplevel(repo)
	require.True(t, ok)
	assert.Equal(t, filepath.Clean(repo), gotTop)

	gotSubTop, ok := GitToplevel(sub)
	require.True(t, ok)
	assert.Equal(t, filepath.Clean(repo), gotSubTop)

	// Non-existent nested path inside the repo still resolves to the toplevel.
	gotAbsentTop, ok := GitToplevel(filepath.Join(repo, "not-yet", "nested", "file.json"))
	require.True(t, ok)
	assert.Equal(t, filepath.Clean(repo), gotAbsentTop)

	wantExclude := filepath.Join(repo, ".git", "info", "exclude")
	gotExclude, ok := GitInfoExcludePath(sub)
	require.True(t, ok)
	assert.Equal(t, wantExclude, gotExclude)

	require.NoError(t, EnsureExcluded(sub))

	// git check-ignore confirms Git actually ignores each category.
	assertEachCategoryIgnored(t, repo)

	wantRoles := filepath.Join(filepath.Clean(repo), ".leapmux", "conf", "roles.yaml")
	gotRoles, ok := RolesFile(repo)
	require.True(t, ok)
	assert.Equal(t, wantRoles, gotRoles)

	gotSubRoles, ok := RolesFile(sub)
	require.True(t, ok)
	assert.Equal(t, wantRoles, gotSubRoles)

	_, ok = RolesFile(t.TempDir())
	assert.False(t, ok)
}

func TestGitInfoExcludePathAndEnsureExcluded_LinkedWorktree(t *testing.T) {
	t.Parallel()

	mainRepo := testutil.NewGitRepo(t)
	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	runGit(t, mainRepo, "worktree", "add", "-b", "wt-branch", wtDir)

	wtSub := filepath.Join(wtDir, "nested", "dir")
	require.NoError(t, os.MkdirAll(wtSub, 0o755))

	// GitToplevel returns the linked worktree directory, not the main checkout.
	gotTop, ok := GitToplevel(wtSub)
	require.True(t, ok)
	assert.Equal(t, filepath.Clean(wtDir), gotTop)

	// GitInfoExcludePath resolves through commondir to the shared main .git/info/exclude.
	gotExclude, ok := GitInfoExcludePath(wtSub)
	require.True(t, ok)
	wantExclude, err := filepath.EvalSymlinks(filepath.Join(mainRepo, ".git", "info", "exclude"))
	if err != nil {
		wantExclude = filepath.Join(mainRepo, ".git", "info", "exclude")
	}
	gotExcludeEval, err := filepath.EvalSymlinks(gotExclude)
	if err != nil {
		gotExcludeEval = gotExclude
	}
	assert.Equal(t, filepath.Clean(wantExclude), filepath.Clean(gotExcludeEval))

	require.NoError(t, EnsureExcluded(wtSub))

	// Both the main checkout and the linked worktree ignore each category.
	assertEachCategoryIgnored(t, mainRepo)
	assertEachCategoryIgnored(t, wtDir)
}

func TestGitInfoExcludePath_SubmoduleStyleGitDirWithoutCommonDir(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	fakeGitDir := filepath.Join(base, "modules", "sub")
	require.NoError(t, os.MkdirAll(fakeGitDir, 0o755))
	workDir := filepath.Join(base, "work")
	require.NoError(t, os.MkdirAll(workDir, 0o755))
	// Relative gitdir pointer without commondir (submodule layout).
	require.NoError(t, os.WriteFile(filepath.Join(workDir, ".git"), []byte("gitdir: ../modules/sub\r\n"), 0o644))

	top, ok := GitToplevel(workDir)
	require.True(t, ok)
	assert.Equal(t, filepath.Clean(workDir), top)

	excludePath, ok := GitInfoExcludePath(workDir)
	require.True(t, ok)
	assert.Equal(t, filepath.Join(fakeGitDir, "info", "exclude"), excludePath)

	// EnsureExcluded creates the missing info/ directory and writes exclude.
	require.NoError(t, EnsureExcluded(workDir))
	raw, err := os.ReadFile(excludePath)
	require.NoError(t, err)
	assert.Equal(t, allExcludeEntries, string(raw))

	// The submodule's own toplevel holds its LeapMux directory.
	dir, ok := Dir(workDir)
	require.True(t, ok)
	assert.Equal(t, filepath.Join(filepath.Clean(workDir), ".leapmux"), dir)
}

func TestNonGitDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	top, ok := GitToplevel(dir)
	assert.False(t, ok)
	assert.Empty(t, top)

	excludePath, ok := GitInfoExcludePath(dir)
	assert.False(t, ok)
	assert.Empty(t, excludePath)

	// Empty input returns false safely.
	top, ok = GitToplevel("")
	assert.False(t, ok)
	assert.Empty(t, top)

	// EnsureExcluded and EnsureExcludedIfInside do nothing outside a git repo.
	require.NoError(t, EnsureExcluded(dir))
	require.NoError(t, EnsureExcludedIfInside(filepath.Join(dir, ".leapmux", "tmp", "file.json")))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing is written outside a repository")
}

func TestDir(t *testing.T) {
	t.Parallel()

	repo := testutil.NewGitRepo(t)
	repoSub := filepath.Join(repo, "a", "b")
	require.NoError(t, os.MkdirAll(repoSub, 0o755))

	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	runGit(t, repo, "worktree", "add", "-b", "dir-branch", wtDir)
	wtSub := filepath.Join(wtDir, "nested")
	require.NoError(t, os.MkdirAll(wtSub, 0o755))

	plain := t.TempDir()
	plainSub := filepath.Join(plain, "inner")
	require.NoError(t, os.MkdirAll(plainSub, 0o755))

	file := filepath.Join(plain, "file.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))

	for _, tc := range []struct {
		name       string
		workingDir string
		want       string
	}{
		{name: "the root of a repository", workingDir: repo, want: filepath.Join(repo, ".leapmux")},
		{name: "a subdirectory of a repository", workingDir: repoSub, want: filepath.Join(repo, ".leapmux")},
		{name: "a subdirectory of a linked worktree", workingDir: wtSub, want: filepath.Join(wtDir, ".leapmux")},
		{name: "a directory outside any repository", workingDir: plainSub, want: filepath.Join(plainSub, ".leapmux")},
		{name: "an unclean path", workingDir: repoSub + string(filepath.Separator) + "..", want: filepath.Join(repo, ".leapmux")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := Dir(tc.workingDir)
			require.True(t, ok)
			assert.Equal(t, filepath.Clean(tc.want), got)
		})
	}

	for _, tc := range []struct {
		name       string
		workingDir string
	}{
		{name: "an empty value", workingDir: ""},
		{name: "a whitespace-only value", workingDir: "   "},
		{name: "a missing directory", workingDir: filepath.Join(plain, "missing")},
		{name: "a missing directory inside a repository", workingDir: filepath.Join(repo, "missing")},
		{name: "a regular file", workingDir: file},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := Dir(tc.workingDir)
			assert.False(t, ok)
			assert.Empty(t, got)
		})
	}
}

func TestDir_RelativePath(t *testing.T) {
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	t.Chdir(repo)

	got, ok := Dir("sub")
	require.True(t, ok)
	wantRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		wantRepo = repo
	}
	gotParent, err := filepath.EvalSymlinks(filepath.Dir(got))
	if err != nil {
		gotParent = filepath.Dir(got)
	}
	assert.Equal(t, filepath.Clean(wantRepo), filepath.Clean(gotParent))
	assert.Equal(t, ".leapmux", filepath.Base(got))
}

func TestApplyDirVariable(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	want := DirVariable + "=" + filepath.Join(workDir, ".leapmux")

	t.Run("replaces an inherited value with one fresh entry at the end", func(t *testing.T) {
		t.Parallel()
		env := ApplyDirVariable([]string{"HOME=/home/u", "LEAPMUX_DIR=/parent/.leapmux", "PATH=/usr/bin"}, workDir)
		assert.Equal(t, []string{"HOME=/home/u", "PATH=/usr/bin", want}, env)
	})

	t.Run("removes an inherited value whatever the case of its name", func(t *testing.T) {
		t.Parallel()
		env := ApplyDirVariable([]string{"leapmux_dir=/parent/.leapmux"}, workDir)
		assert.Equal(t, []string{want}, env)
	})

	t.Run("removes an inherited value and adds none without a working directory", func(t *testing.T) {
		t.Parallel()
		for _, dir := range []string{"", "   ", filepath.Join(workDir, "missing")} {
			env := ApplyDirVariable([]string{"LEAPMUX_DIR=/parent/.leapmux", "HOME=/home/u"}, dir)
			assert.Equal(t, []string{"HOME=/home/u"}, env, "working dir %q", dir)
		}
	})

	t.Run("leaves one entry after a second call", func(t *testing.T) {
		t.Parallel()
		env := ApplyDirVariable(ApplyDirVariable([]string{"HOME=/home/u"}, ""), workDir)
		env = ApplyDirVariable(env, workDir)
		assert.Equal(t, []string{filepath.Join(workDir, ".leapmux")}, envutil.ValuesFor(env, DirVariable))
	})

	t.Run("never changes the caller's slice", func(t *testing.T) {
		t.Parallel()
		backing := make([]string, 2, 8)
		backing[0], backing[1] = "HOME=/home/u", "LEAPMUX_DIR=/parent/.leapmux"
		env := ApplyDirVariable(backing, workDir)
		assert.Equal(t, []string{"HOME=/home/u", "LEAPMUX_DIR=/parent/.leapmux"}, backing)
		assert.Empty(t, backing[:3][2], "the spare capacity of the caller's slice stays untouched")
		assert.Equal(t, []string{"HOME=/home/u", want}, env)
	})
}

func TestEnsureExcluded(t *testing.T) {
	t.Parallel()

	t.Run("adds every category to an exclude file that lists none", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, allExcludeEntries, string(got))
		assertEachCategoryIgnored(t, repo)
	})

	t.Run("calling twice does not duplicate lines", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")

		require.NoError(t, EnsureExcluded(repo))
		first, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		for _, category := range excludedCategories {
			assert.Equal(t, 1, strings.Count(string(first), ".leapmux/"+category+"/"), category)
		}

		require.NoError(t, EnsureExcluded(repo))
		second, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, string(first), string(second))
	})

	t.Run("an entry without the trailing slash counts as listed", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		initial := "# local excludes\n.leapmux/tmp\n"
		require.NoError(t, os.WriteFile(excludePath, []byte(initial), 0o644))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, initial+".leapmux/plans/\n.leapmux/ledgers/\n.leapmux/uploads/\n", string(got))
	})

	t.Run("an entry with surrounding spaces counts as listed", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		initial := "  .leapmux/plans/  \n"
		require.NoError(t, os.WriteFile(excludePath, []byte(initial), 0o644))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, initial+".leapmux/ledgers/\n.leapmux/uploads/\n.leapmux/tmp/\n", string(got))
	})

	t.Run("an exclude file that lists every category is not rewritten", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.WriteFile(excludePath, []byte(allExcludeEntries), 0o644))
		before, err := os.Stat(excludePath)
		require.NoError(t, err)

		require.NoError(t, EnsureExcluded(repo))
		after, err := os.Stat(excludePath)
		require.NoError(t, err)
		assert.True(t, os.SameFile(before, after), "an atomic rewrite would replace the file")
	})

	t.Run("commented-out entry does not count as excluded", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		initial := "# .leapmux/plans/\n*.log\n"
		require.NoError(t, os.WriteFile(excludePath, []byte(initial), 0o644))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, initial+allExcludeEntries, string(got))
	})

	t.Run("existing file missing trailing newline gets newline before entry", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.WriteFile(excludePath, []byte("*.swp"), 0o600))
		require.NoError(t, os.Chmod(excludePath, 0o600))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, "*.swp\n"+allExcludeEntries, string(got))

		if runtime.GOOS != "windows" {
			fi, err := os.Stat(excludePath)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "existing file mode must be preserved")
		}
	})

	t.Run("missing info dir and exclude file are created", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		infoDir := filepath.Join(repo, ".git", "info")
		require.NoError(t, os.RemoveAll(infoDir))

		require.NoError(t, EnsureExcluded(repo))
		got, err := os.ReadFile(filepath.Join(infoDir, "exclude"))
		require.NoError(t, err)
		assert.Equal(t, allExcludeEntries, string(got))
	})

	t.Run("exclude path as directory returns error from EnsureExcluded", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.RemoveAll(excludePath))
		require.NoError(t, os.MkdirAll(excludePath, 0o755))

		err := EnsureExcluded(repo)
		require.Error(t, err)
		assert.ErrorContains(t, err, "is a directory")
	})

	// A .git file can point at a Git directory that no longer exists: someone
	// moved or deleted the main repository of a linked worktree. Git refuses
	// such a checkout, and every agent or terminal start in it calls
	// EnsureExcluded. The call must not create the Git directory again at the
	// stale path, outside the checkout.
	t.Run("a .git file that points at a missing Git directory creates nothing", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		staleGitDir := filepath.Join(base, "moved", ".git", "worktrees", "wt")
		workDir := filepath.Join(base, "wt")
		require.NoError(t, os.MkdirAll(workDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(workDir, ".git"), []byte("gitdir: "+staleGitDir+"\n"), 0o644))

		// The exclude file of a missing Git directory cannot be written. A start
		// logs the error and goes on.
		assert.Error(t, EnsureExcluded(workDir))

		assert.NoDirExists(t, filepath.Join(base, "moved"), "the missing Git directory must stay missing")
	})

	t.Run("symlinked info/exclude preserves symlink and updates resolved target", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		targetDir := t.TempDir()
		targetPath := filepath.Join(targetDir, "shared-exclude")
		require.NoError(t, os.WriteFile(targetPath, []byte("*.bak\n"), 0o600))
		require.NoError(t, os.Remove(excludePath))
		if err := os.Symlink(targetPath, excludePath); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable on Windows: %v", err)
			}
			require.NoError(t, err)
		}

		require.NoError(t, EnsureExcluded(repo))

		lfi, err := os.Lstat(excludePath)
		require.NoError(t, err)
		assert.NotZero(t, lfi.Mode()&os.ModeSymlink, "info/exclude must remain a symlink")

		gotTarget, err := os.ReadFile(targetPath)
		require.NoError(t, err)
		assert.Equal(t, "*.bak\n"+allExcludeEntries, string(gotTarget))

		assertEachCategoryIgnored(t, repo)
	})

	t.Run("concurrent EnsureExcluded writes each entry once with lock file", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.WriteFile(excludePath, []byte("*.tmp\n"), 0o644))

		const workers = 8
		var wg sync.WaitGroup
		errs := make([]error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				errs[idx] = EnsureExcluded(repo)
			}(i)
		}
		wg.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}

		got, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, "*.tmp\n"+allExcludeEntries, string(got))
		assert.FileExists(t, excludePath+".lock")
	})
}

func TestEnsureExcludedIfInside(t *testing.T) {
	t.Parallel()

	for _, category := range []string{CategoryPlans, CategoryLedgers, CategoryUploads, CategoryTmp} {
		t.Run("excludes every category for a path inside .leapmux/"+category, func(t *testing.T) {
			t.Parallel()
			repo := testutil.NewGitRepo(t)
			excludePath := filepath.Join(repo, ".git", "info", "exclude")
			require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

			require.NoError(t, EnsureExcludedIfInside(filepath.Join(repo, ".leapmux", category, "exports", "out.md")))
			raw, err := os.ReadFile(excludePath)
			require.NoError(t, err)
			assert.Equal(t, allExcludeEntries, string(raw))
		})
	}

	t.Run("excludes for the category directory itself", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

		require.NoError(t, EnsureExcludedIfInside(filepath.Join(repo, ".leapmux", "tmp")))
		raw, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, allExcludeEntries, string(raw))
	})

	t.Run("does not modify exclude for paths outside the categories", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		excludePath := filepath.Join(repo, ".git", "info", "exclude")
		before, err := os.ReadFile(excludePath)
		require.NoError(t, err)

		for _, p := range []string{
			"",
			"   ",
			repo,
			filepath.Join(repo, "transcript.md"),
			filepath.Join(repo, ".leapmux"),
			filepath.Join(repo, ".leapmux", "conf", "workspace.yaml"),
			filepath.Join(repo, ".leapmux", "tmp2", "file.json"),
			filepath.Join(repo, ".leapmux", "plansx", "file.md"),
			filepath.Join(repo, ".leapmux", "tmp", "..", "conf", "file.yaml"),
			filepath.Join(repo, "sub", ".leapmux", "tmp", "nested.json"),
		} {
			require.NoError(t, EnsureExcludedIfInside(p))
		}

		after, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after))
	})
}

func TestEnsureExcludedIfInside_RelativePath(t *testing.T) {
	repo := testutil.NewGitRepo(t)
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(excludePath, nil, 0o644))
	t.Chdir(repo)

	require.NoError(t, EnsureExcludedIfInside(filepath.Join(".leapmux", "tmp2", "export.json")))
	raw, err := os.ReadFile(excludePath)
	require.NoError(t, err)
	assert.Empty(t, string(raw), "a sibling of a category is not a category")

	require.NoError(t, EnsureExcludedIfInside(filepath.Join(".leapmux", "tmp", "export.json")))
	raw, err = os.ReadFile(excludePath)
	require.NoError(t, err)
	assert.Equal(t, allExcludeEntries, string(raw))
}

func TestGitToplevel_InvalidGitFileIgnored(t *testing.T) {
	t.Parallel()

	t.Run("non-gitdir content is ignored", func(t *testing.T) {
		t.Parallel()
		outer := testutil.NewGitRepo(t)
		inner := filepath.Join(outer, "sub")
		require.NoError(t, os.MkdirAll(inner, 0o755))
		// A regular .git file that does not start with "gitdir:" is not a valid git entry.
		require.NoError(t, os.WriteFile(filepath.Join(inner, ".git"), []byte("not a gitdir pointer\n"), 0o644))

		top, ok := GitToplevel(inner)
		require.True(t, ok)
		assert.Equal(t, filepath.Clean(outer), top)
	})

	t.Run("empty gitdir target is ignored", func(t *testing.T) {
		t.Parallel()
		outer := testutil.NewGitRepo(t)
		inner := filepath.Join(outer, "sub")
		require.NoError(t, os.MkdirAll(inner, 0o755))
		gitFile := filepath.Join(inner, ".git")
		require.NoError(t, os.WriteFile(gitFile, []byte("gitdir:   \n"), 0o644))

		gotDir, ok := parseGitDirFile(inner, gitFile)
		assert.False(t, ok)
		assert.Empty(t, gotDir)

		top, ok := GitToplevel(inner)
		require.True(t, ok)
		assert.Equal(t, filepath.Clean(outer), top)

		standalone := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(standalone, ".git"), []byte("gitdir:   "), 0o644))
		top, ok = GitToplevel(standalone)
		assert.False(t, ok)
		assert.Empty(t, top)
	})
}

// The Codex sandbox makes an empty .git directory where a command could make a
// repository. Git ignores it, because it has no HEAD.
func TestGitDirectoryWithoutHeadIsNoRepository(t *testing.T) {
	t.Parallel()

	placeholderIn := func(t *testing.T, dir string) (workDir, gitDir string) {
		t.Helper()
		gitDir = filepath.Join(dir, ".git")
		workDir = filepath.Join(dir, "sub")
		require.NoError(t, os.MkdirAll(gitDir, 0o755))
		require.NoError(t, os.MkdirAll(workDir, 0o755))
		return workDir, gitDir
	}

	t.Run("outside a repository", func(t *testing.T) {
		t.Parallel()
		workDir, gitDir := placeholderIn(t, t.TempDir())

		_, ok := GitToplevel(workDir)
		assert.False(t, ok)
		dir, ok := Dir(workDir)
		require.True(t, ok)
		assert.Equal(t, filepath.Join(workDir, ".leapmux"), dir)

		require.NoError(t, EnsureExcluded(workDir))
		entries, err := os.ReadDir(gitDir)
		require.NoError(t, err)
		assert.Empty(t, entries, "Codex removes the placeholder only when it is empty")
	})

	t.Run("inside a repository", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		workDir, gitDir := placeholderIn(t, filepath.Join(repo, "nested"))

		toplevel, ok := GitToplevel(workDir)
		require.True(t, ok)
		assert.Equal(t, repo, toplevel, "the search goes on to the repository around it")
		require.NoError(t, EnsureExcluded(workDir))
		entries, err := os.ReadDir(gitDir)
		require.NoError(t, err)
		assert.Empty(t, entries)
	})
}

func TestGitInfoExcludePath_CommonDirEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("empty commondir file falls back to gitDir", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		fakeGitDir := filepath.Join(base, "worktrees", "wt1")
		require.NoError(t, os.MkdirAll(fakeGitDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(fakeGitDir, "commondir"), []byte("   \n"), 0o644))
		workDir := filepath.Join(base, "work")
		require.NoError(t, os.MkdirAll(workDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(workDir, ".git"), []byte("gitdir: ../worktrees/wt1\n"), 0o644))

		excludePath, ok := GitInfoExcludePath(workDir)
		require.True(t, ok)
		assert.Equal(t, filepath.Join(fakeGitDir, "info", "exclude"), excludePath)
	})

	t.Run("commondir as directory returns false", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		fakeGitDir := filepath.Join(base, "worktrees", "wt1")
		require.NoError(t, os.MkdirAll(filepath.Join(fakeGitDir, "commondir"), 0o755))
		workDir := filepath.Join(base, "work")
		require.NoError(t, os.MkdirAll(workDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(workDir, ".git"), []byte("gitdir: ../worktrees/wt1\n"), 0o644))

		excludePath, ok := GitInfoExcludePath(workDir)
		assert.False(t, ok)
		assert.Empty(t, excludePath)
	})
}

func TestEnsureExcludedInCommonDir(t *testing.T) {
	t.Parallel()
	for _, swap := range []int{0, 1, 2, 3, 4} {
		t.Run(fmt.Sprint(swap), func(t *testing.T) {
			t.Parallel()
			repo := testutil.NewGitRepo(t)
			common := filepath.Join(repo, ".git")
			held, err := gitutil.OpenDirectoryGuard(common)
			require.NoError(t, err)
			defer func() { _ = held.Close() }()
			calls := 0
			verify := func() error {
				calls++
				if calls == swap {
					saved := t.TempDir()
					// Windows cannot move the parent of an open file.
					// The lock itself allows delete sharing, so move it
					// first without releasing the lock.
					if runtime.GOOS == "windows" && swap >= 3 {
						require.NoError(t, os.Rename(filepath.Join(common, "info", "exclude.lock"), filepath.Join(saved, "exclude.lock")))
					}
					require.NoError(t, os.Rename(common, filepath.Join(saved, "old")))
					require.NoError(t, os.Mkdir(common, 0700))
				}
				return held.Verify()
			}
			err = EnsureExcludedInCommonDir(common, verify)
			if swap != 0 {
				require.Error(t, err)
				require.Equal(t, swap, calls)
				entries, err := os.ReadDir(common)
				require.NoError(t, err)
				require.Empty(t, entries)
				return
			}
			require.NoError(t, err)
			require.NoError(t, EnsureExcludedInCommonDir(common, verify))
			data, err := os.ReadFile(filepath.Join(common, "info", "exclude"))
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(string(data), allExcludeEntries))
			for _, missing := range []string{"", "relative", filepath.Join(repo, "missing")} {
				require.Error(t, EnsureExcludedInCommonDir(missing, verify))
			}
			require.NoDirExists(t, filepath.Join(repo, "missing"))
			require.Error(t, EnsureExcludedInCommonDir(common, nil))
		})
	}
}
