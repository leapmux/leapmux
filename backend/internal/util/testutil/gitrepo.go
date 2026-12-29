package testutil

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// NewGitRepo returns the path to a fresh git repository holding a single
// empty initial commit on branch `main`. The repo lives under the test's own
// temp dir, so it is removed with the test and callers may mutate it freely
// (commit, branch, tag, add worktrees) without affecting any other test.
//
// The repo is materialized from an in-process template rather than built by
// running git each time. Initialization, configuration, and the initial commit
// require several process spawns; writing out the ~30 small files
// they produce costs single-digit milliseconds. The worker packages create
// hundreds of these repos per run, so that gap is most of their wall time.
//
// `--initial-branch=main` is pinned when the template is built so the helper
// does not inherit the host's `init.defaultBranch`. CI runners and contributor
// machines without that config land on `master`, but the tests here assume
// `main` (rev-parse against `refs/heads/main`, `origin/main..HEAD` ranges,
// switch-to-`main` targets).
//
// Every repo in a process is byte-identical, so they share one initial-commit
// hash. Tests that need two repos with DIFFERENT histories must add a commit
// of their own to at least one of them.
func NewGitRepo(t *testing.T) string {
	t.Helper()

	tmpl, err := gitRepoTemplate()
	require.NoError(t, err, "build git repo template")

	dir := t.TempDir()
	materializeGitTemplate(t, dir, tmpl)
	return dir
}

func materializeGitTemplate(t *testing.T, dir string, tmpl gitTemplate) {
	t.Helper()
	for _, rel := range tmpl.dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, rel), 0o755), "materialize git repo")
	}
	for _, f := range tmpl.files {
		path := filepath.Join(dir, f.path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755), "materialize git repo")
		require.NoError(t, os.WriteFile(path, f.data, f.mode), "materialize git repo")
	}
}

// gitTestConfig disables background writers and supports long fixture paths.
//
// A host with core.fsmonitor enabled globally (macOS dev machines commonly do)
// makes git spawn a filesystem-monitor DAEMON per repo. It keeps writing under
// .git and drops a unix socket there, so a test's t.TempDir() cleanup races it
// and fails with "directory not empty". gc.auto / maintenance.auto are the same
// hazard in slower motion: a background `git gc` fired by a commit writes into
// .git after the command has returned.
// Go can create removal markers beyond the Windows 260-character path limit.
// Git for Windows needs core.longpaths to remove their administrative directories.
var gitTestConfig = [][]string{
	{"config", "core.fsmonitor", "false"},
	{"config", "gc.auto", "0"},
	{"config", "maintenance.auto", "false"},
	{"config", "core.longpaths", "true"},
	{"config", "core.fsync", "none"},
	{"config", "user.email", "test@test.com"},
	{"config", "user.name", "Test"},
}

// NewEmptyGitRepo creates a repo with an UNBORN HEAD -- initialized, no commit
// -- in a fresh t.TempDir(), and returns its path.
//
// Separate from NewGitRepo because the template there carries an initial
// commit, and the unborn-HEAD paths (queryGitPathInfo, diffStatsForPath's
// numstat fallback) are exactly what several tests exist to pin. Materialized
// from an in-process template so callers skip the init+config subprocess spawns
// while keeping the test configuration above pinned.
func NewEmptyGitRepo(t *testing.T) string {
	t.Helper()
	tmpl, err := emptyGitRepoTemplate()
	require.NoError(t, err, "build empty git repo template")
	dir := t.TempDir()
	materializeGitTemplate(t, dir, tmpl)
	return dir
}

// InitBareGitRepo initializes an empty bare git repository in dir with the
// background-writer settings pinned, materialized from an in-process template
// so tests avoid spawning git init + git config per bare remote.
func InitBareGitRepo(t *testing.T, dir string) {
	t.Helper()
	tmpl, err := bareGitRepoTemplate()
	require.NoError(t, err, "build bare git repo template")
	materializeGitTemplate(t, dir, tmpl)
}

// PinGitTestConfig writes the test configuration of NewGitRepo into the
// existing repository at dir, such as a bare clone that a test creates. A
// push or a commit into an unpinned repository can start a background process
// that outlives the git command.
func PinGitTestConfig(t *testing.T, dir string) {
	t.Helper()
	for _, args := range gitTestConfig {
		runGitConfigured(t, dir, args)
	}
}

func runGitConfigured(t *testing.T, dir string, args []string) {
	t.Helper()
	_ = gitOutput(t, dir, args...)
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// StageLocalSubmodule clones source into repo at relPath and stages the gitlink.
//
// Tests must not use `git submodule add` for this. Git for Windows implements
// `git submodule` as an MSYS shell script, and that script can exit 0 without
// cloning or staging when a fork fails under load. The superproject then looks
// clean, and the next `git commit` fails with "nothing to commit".
//
// The clone uses public Git commands only: a local file URL with forward
// slashes, `--separate-git-dir` under the superproject modules directory, a
// `.gitmodules` entry, and `git add`. Callers commit when the fixture needs a
// recorded gitlink.
func StageLocalSubmodule(t *testing.T, repo, source, relPath string) {
	t.Helper()

	rel := filepath.ToSlash(relPath)
	dest := filepath.Join(repo, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(dest), 0o755), "create submodule parent")

	gitDir := gitOutput(t, repo, "rev-parse", "--absolute-git-dir")
	moduleDir := filepath.Join(gitDir, "modules", filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(moduleDir), 0o755), "create submodule modules directory")

	url := LocalGitFileURL(source)
	gitOutput(t, repo, "-c", "protocol.file.allow=always", "-c", "core.longpaths=true", "clone", "--no-local", "--separate-git-dir", moduleDir, "--", url, dest)
	PinGitTestConfig(t, dest)

	gitOutput(t, repo, "config", "-f", ".gitmodules", "submodule."+rel+".path", rel)
	gitOutput(t, repo, "config", "-f", ".gitmodules", "submodule."+rel+".url", url)
	gitOutput(t, repo, "add", "--", ".gitmodules", rel)

	staged := gitOutput(t, repo, "ls-files", "--stage", "--", rel)
	require.True(t, strings.HasPrefix(staged, "160000 "), "submodule gitlink was not staged: %s", staged)
	require.FileExists(t, filepath.Join(repo, ".gitmodules"))
}

// CheckoutLocalSubmodule populates an uninitialized gitlink in repo at relPath.
// Linked worktrees start with an empty stub directory; this clones the recorded
// URL into that stub without invoking the `git submodule` shell wrapper.
func CheckoutLocalSubmodule(t *testing.T, repo, relPath string) {
	t.Helper()

	rel := filepath.ToSlash(relPath)
	dest := filepath.Join(repo, filepath.FromSlash(rel))
	url := gitOutput(t, repo, "config", "-f", ".gitmodules", "--get", "submodule."+rel+".url")
	require.NotEmpty(t, url, "missing .gitmodules URL for %s", rel)

	if entries, err := os.ReadDir(dest); err == nil {
		require.Empty(t, entries, "submodule checkout path %s is not an empty stub", dest)
	} else {
		require.ErrorIs(t, err, os.ErrNotExist)
	}

	gitDir := gitOutput(t, repo, "rev-parse", "--absolute-git-dir")
	moduleDir := filepath.Join(gitDir, "modules", filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(moduleDir), 0o755), "create submodule modules directory")
	gitOutput(t, repo, "-c", "protocol.file.allow=always", "-c", "core.longpaths=true", "clone", "--no-local", "--separate-git-dir", moduleDir, "--", url, dest)
	PinGitTestConfig(t, dest)
}

// LocalGitFileURL formats a local directory path as a Git file:// URL.
func LocalGitFileURL(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slash := filepath.ToSlash(abs)
	if strings.HasPrefix(slash, "/") {
		return "file://" + slash
	}
	// Windows drive paths become file:///C:/... so Git never treats
	// backslashes or the drive colon as URL syntax.
	return "file:///" + slash
}

// templateFile is one regular file of the template repo, held in memory.
type templateFile struct {
	path string // relative to the repo root
	mode fs.FileMode
	data []byte
}

// gitTemplate is the in-memory snapshot of a template repo.
// Empty directories (such as objects/ and refs/ in an unborn or bare repo) are
// preserved because git checks for their existence when probing a repository.
type gitTemplate struct {
	dirs  []string
	files []templateFile
}

// gitRepoTemplate returns the process-wide template, building it on first use.
//
// sync.OnceValues rather than a hand-rolled mutex+flag pair (the same shape
// terminal.shells uses), and the scratch directory is its own rather than
// borrowed from whichever test called first -- a borrowed t.TempDir() tied the
// build to that test's lifetime for no reason, and the snapshot is in memory
// the moment it has been read, so the directory is disposable immediately.
var gitRepoTemplate = sync.OnceValues(func() (gitTemplate, error) {
	return buildTemplateFromSteps("leapmux-git-template-", "git-repo-template", append(
		append([][]string{{"-c", "core.fsmonitor=false", "init", "--initial-branch=main"}}, gitTestConfig...),
		[]string{"commit", "--allow-empty", "-m", "init"},
	))
})

var emptyGitRepoTemplate = sync.OnceValues(func() (gitTemplate, error) {
	return buildTemplateFromSteps("leapmux-empty-git-template-", "empty-git-repo-template", append(
		[][]string{{"-c", "core.fsmonitor=false", "init", "--initial-branch=main"}},
		gitTestConfig...,
	))
})

var bareGitRepoTemplate = sync.OnceValues(func() (gitTemplate, error) {
	return buildTemplateFromSteps("leapmux-bare-git-template-", "bare-git-repo-template", append(
		[][]string{{"-c", "core.fsmonitor=false", "init", "--bare"}},
		gitTestConfig...,
	))
})

func buildTemplateFromSteps(scratchPrefix, dirName string, steps [][]string) (gitTemplate, error) {
	scratch, err := os.MkdirTemp("", scratchPrefix)
	if err != nil {
		return gitTemplate{}, err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	dir := filepath.Join(scratch, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return gitTemplate{}, err
	}
	// -c on the init itself, then the same settings written INTO the repo
	// (gitTestConfig) so every materialized copy carries them -- a copy
	// that only inherited the init-time -c would spawn the daemon on its own
	// first command. The socket such a daemon drops is not a regular file, so
	// it could not be carried in the template either.
	for _, args := range steps {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return gitTemplate{}, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, out)
		}
	}

	var tmpl gitTemplate
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			tmpl.dirs = append(tmpl.dirs, rel)
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(d.Name(), ".sample") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tmpl.files = append(tmpl.files, templateFile{path: rel, mode: info.Mode().Perm(), data: data})
		return nil
	})
	if err != nil {
		return gitTemplate{}, err
	}
	return tmpl, nil
}
