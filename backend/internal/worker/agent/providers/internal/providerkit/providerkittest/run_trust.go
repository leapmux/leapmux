package providerkittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// RunTrustCase is the folder of a run, and what the trust of the user means for it
// (agent.RunTrust).
type RunTrustCase struct {
	Name string
	// WorkingDir is the folder of the run.
	WorkingDir string
	// SameAs is the proof that the Worker states.
	SameAs string
	// Trusted holds the folders that the agent was told to trust before the start.
	Trusted []string
	// HoldsFile says that the folder of the run holds something to trust.
	HoldsFile bool
	// WantExact says that the run is trusted when the agent keeps an entry for each
	// folder and matches it exactly, as Hermes does.
	WantExact bool
	// WantShared says that the run is trusted when the agent keeps one entry for a
	// repository, and an entry covers each folder below it, as Copilot does.
	WantShared bool
}

// RunTrustCases builds real repositories with linked worktrees. file is the path of
// a file that the trust of the agent controls, relative to the top of a project.
func RunTrustCases(t *testing.T, file string) []RunTrustCase {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parent, runs := filepath.Join(root, "parent"), filepath.Join(root, "runs")
	require.NoError(t, os.MkdirAll(runs, 0o755))

	top := newRunTrustProject(t, filepath.Join(parent, "project"))
	commitRunTrustFile(t, top, file)
	commitRunTrustFile(t, top, filepath.Join("sub", "keep.txt"))
	linked := addRunTrustWorktree(t, top, filepath.Join(parent, "linked"), "main")
	run := addRunTrustWorktree(t, top, filepath.Join(runs, "run-1"), "main")

	// The folder of the second Automation lacks the file. The base that the run
	// fetched has it.
	bare := newRunTrustProject(t, filepath.Join(parent, "bare"))
	runTrustGit(t, bare, "switch", "--quiet", "--create", "fetched")
	commitRunTrustFile(t, bare, file)
	runTrustGit(t, bare, "switch", "--quiet", "main")
	fetchedRun := addRunTrustWorktree(t, bare, filepath.Join(runs, "fetched"), "fetched")
	bareRun := addRunTrustWorktree(t, bare, filepath.Join(runs, "bare"), "main")

	other := newRunTrustProject(t, filepath.Join(root, "other"))
	commitRunTrustFile(t, other, file)

	scratch := filepath.Join(root, "scratch", "empty")
	require.NoError(t, os.MkdirAll(scratch, 0o755))
	filledScratch := newRunTrustProject(t, filepath.Join(root, "scratch", "filled"))
	commitRunTrustFile(t, filledScratch, file)

	return []RunTrustCase{
		{Name: "a new worktree of a trusted folder", WorkingDir: run, SameAs: top, Trusted: []string{other, top}, HoldsFile: true, WantExact: true, WantShared: true},
		{Name: "a new worktree of a trusted linked worktree", WorkingDir: run, SameAs: linked, Trusted: []string{linked}, HoldsFile: true, WantExact: true, WantShared: true},
		{Name: "a folder that is trusted already", WorkingDir: run, SameAs: top, Trusted: []string{run}, HoldsFile: true, WantExact: true, WantShared: true},
		{Name: "the trusted folder of the Automation itself", WorkingDir: top, SameAs: top, Trusted: []string{top}, HoldsFile: true, WantExact: true, WantShared: true},
		{Name: "a new worktree of an untrusted folder", WorkingDir: run, SameAs: top, HoldsFile: true},
		{Name: "a trusted subfolder", WorkingDir: run, SameAs: top, Trusted: []string{filepath.Join(top, "sub")}, HoldsFile: true, WantShared: true},
		{Name: "a trusted parent of the repository", WorkingDir: run, SameAs: top, Trusted: []string{parent}, HoldsFile: true, WantShared: true},
		{Name: "another trusted repository", WorkingDir: run, Trusted: []string{other}, HoldsFile: true},
		{Name: "a fetched base with a new file, and no entry", WorkingDir: fetchedRun, SameAs: bare, HoldsFile: true},
		{Name: "a project with nothing to trust", WorkingDir: bareRun, SameAs: bare},
		{Name: "an empty scratch folder", WorkingDir: scratch, Trusted: []string{top}},
		{Name: "a filled scratch folder", WorkingDir: filledScratch, Trusted: []string{top}, HoldsFile: true},
	}
}

func newRunTrustProject(t *testing.T, path string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.Rename(testutil.NewGitRepo(t), path))
	return path
}

func addRunTrustWorktree(t *testing.T, project, path, base string) string {
	t.Helper()
	runTrustGit(t, project, "worktree", "add", "--quiet", "--detach", path, base)
	return path
}

func commitRunTrustFile(t *testing.T, project, file string) {
	t.Helper()
	agenttest.WriteFixtureFile(t, filepath.Join(project, file), "{}\n")
	runTrustGit(t, project, "add", "--force", "--", file)
	runTrustGit(t, project, "-c", "commit.gpgsign=false", "commit", "--quiet", "--message", file)
}

func runTrustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	output, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, output)
}
