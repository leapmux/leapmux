package development

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/coder/quartz"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/require"
)

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
	b, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", b)
	return string(b)
}
func worktrees(t *testing.T) (string, string, string) {
	t.Helper()
	root := testutil.NewGitRepo(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	a, b := filepath.Join(parent, "a"), filepath.Join(parent, "b")
	require.NoError(t, os.WriteFile(filepath.Join(root, "shared"), []byte("one\ntwo\nthree\nfour\n"), 0600))
	gitTest(t, root, "add", "shared")
	gitTest(t, root, "commit", "-m", "base")
	gitTest(t, root, "worktree", "add", "-b", "a", a)
	gitTest(t, root, "worktree", "add", "-b", "b", b)
	return root, a, b
}

func TestWorktreeComparison(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	r := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{"branch:a", "branch:b"}}, CheckMerge: true}
	check := func() *pb.CompareWorktreesResponse {
		t.Helper()
		res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, r, 1<<20)
		require.NoError(t, err)
		for _, row := range res.Checkouts {
			require.Empty(t, row.Error)
		}
		return res
	}
	require.NoError(t, os.WriteFile(filepath.Join(a, "shared"), []byte("changed\ntwo\nthree\nfour\n"), 0600))
	gitTest(t, a, "add", "shared")
	gitTest(t, a, "commit", "-m", "a")
	require.NoError(t, os.WriteFile(filepath.Join(b, "shared"), []byte("one\ntwo\nthree\nchanged\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "untracked"), nil, 0600))
	before := gitTest(t, b, "status", "--porcelain")
	res := check()
	require.Equal(t, "clean", res.Merges[0].State)
	require.Equal(t, []string{"shared"}, res.Checkouts[0].Committed)
	require.Equal(t, []string{"shared"}, res.Checkouts[1].Unstaged)
	require.Equal(t, []string{"untracked"}, res.Checkouts[1].Untracked)
	require.Equal(t, before, gitTest(t, b, "status", "--porcelain"))
	r.PinnedBase = res.Base
	gitTest(t, b, "add", "shared")
	require.NoError(t, os.WriteFile(filepath.Join(b, "shared"), []byte("conflict\ntwo\nthree\nfour\n"), 0600))
	res = check()
	require.Equal(t, []string{"shared"}, res.Merges[0].Paths)
	require.Equal(t, []string{"shared"}, res.Checkouts[1].Staged)
	require.NoError(t, os.Remove(filepath.Join(b, "shared")))
	require.Equal(t, "conflict", check().Merges[0].State)
	gitTest(t, root, "branch", "other")
	r.Inputs.Base = "other"
	gitTest(t, root, "branch", "-f", "other", "a")
	res = check()
	require.NotEqual(t, res.Base, res.ObservedBase)
	gitTest(t, root, "branch", "-D", "other")
	require.Empty(t, check().ObservedBase)
	r.Inputs.Selectors = []string{"branch:a", "branch:a"}
	_, err := m.CompareWorktrees(t.Context(), channel.Caller{}, r, 1<<20)
	require.Error(t, err)
	r.Inputs.Selectors = []string{testutil.NewGitRepo(t)}
	_, err = m.CompareWorktrees(t.Context(), channel.Caller{}, r, 1<<20)
	require.Error(t, err)
}

func TestWorktreeActivity(t *testing.T) {
	t.Parallel()
	for _, remote := range []string{"git@github.com:a/b.git", "https://github.com/a/b"} {
		require.Equal(t, "a/b", githubOrigin.FindStringSubmatch(remote)[1])
	}
	for _, remote := range []string{"https://github.com.evil/a/b", "ssh://github.com@evil/a/b", "https://example.org/x/y"} {
		require.False(t, githubOrigin.MatchString(remote))
	}
	m := New(t.TempDir(), t.TempDir(), quartz.NewReal())
	defer m.Close()
	r, err := m.InspectWorktreeActivity(t.Context(), channel.Caller{}, &pb.InspectWorktreeActivityRequest{Path: testutil.NewGitRepo(t)}, 1<<20)
	require.NoError(t, err)
	require.Contains(t, r.Warnings, "origin unavailable")
}

func TestWorktreeDriverIsolation(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	marker := filepath.Join(a, "driver-ran")
	gitTest(t, a, "config", "filter.probe.clean", "touch driver-ran; cat")
	gitTest(t, a, "config", "filter.probe.required", "true")
	require.NoError(t, os.WriteFile(filepath.Join(a, ".gitattributes"), []byte("shared filter=probe\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(a, "shared"), []byte("unclean\n"), 0600))
	gitTest(t, b, "mv", "shared", "renamed")
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}}}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 16384)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"shared", "renamed"}, res.Checkouts[1].Staged)
	require.Contains(t, res.Checkouts[0].Unstaged, "shared")
	require.NoFileExists(t, marker)
}

func TestWorktreeThreeInputs(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	third := filepath.Join(filepath.Dir(a), "third")
	gitTest(t, root, "worktree", "add", "-b", "third", third)
	for _, path := range []string{a, b, third} {
		require.NoError(t, os.WriteFile(filepath.Join(path, "shared"), []byte(path), 0600))
	}
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	r, err := m.PreviewIntegration(t.Context(), channel.LocalAgentCaller(userid.MustNew("user")), &pb.PreviewIntegrationRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b, third}, Working: true}}, 1<<20)
	require.NoError(t, err)
	require.Empty(t, r.Id)
	require.Len(t, r.Steps, 3)
	require.Equal(t, "clean", r.Steps[0].State)
	require.Equal(t, "conflict", r.Steps[1].State)
	require.Equal(t, "skipped", r.Steps[2].State)
}
