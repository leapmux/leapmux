package development

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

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
	// Raw working snapshots compare the fixture's exact bytes across checkouts.
	gitTest(t, root, "config", "core.autocrlf", "false")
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
	ignored := filepath.Join(root, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(ignored, []byte("ignored\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(a, "ignored"), nil, 0600))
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
	require.NotContains(t, res.Checkouts[0].Untracked, "ignored")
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

func TestWorktreeOverlapRejectsChangingCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Git wrapper uses a POSIX shell")
	}
	root, a, b := worktrees(t)
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	path := t.TempDir()
	marker := filepath.Join(path, "mutated")
	testutil.WriteExecutable(t, filepath.Join(path, "git"), fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
	if [ "$arg" = "write-tree" ] && [ ! -e %s ]; then
		if [ ! -e %s ]; then
			touch %s
			break
		fi
		%s "$@" || exit "$?"
		printf 'changed during capture\n' > %s
		touch %s
		exit
	fi
done
exec %s "$@"
`, shellQuote(marker), shellQuote(marker+".first"), shellQuote(marker+".first"), shellQuote(git), shellQuote(filepath.Join(a, "shared")), shellQuote(marker), shellQuote(git)))
	t.Setenv("PATH", path+string(os.PathListSeparator)+os.Getenv("PATH"))
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}}, CheckMerge: true}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.NoError(t, err)
	require.FileExists(t, marker)
	require.Contains(t, res.Checkouts[0].Error, "changed")
	require.Equal(t, "unknown", res.Merges[0].State)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func TestWorktreeOverlapMalformedNativePath(t *testing.T) {
	t.Parallel()
	root, _, _ := worktrees(t)
	path := filepath.Join(root, "invalid\xff")
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "worktrees", "a", "gitdir"), []byte(filepath.Join(path, ".git")+"\n"), 0600))
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main"}, CheckMerge: true}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.NoError(t, err)
	require.Len(t, res.Checkouts, 3)
	for _, row := range res.Checkouts {
		require.True(t, utf8.ValidString(row.Path))
		if strings.Contains(row.Error, "UTF-8") {
			return
		}
	}
	t.Fatalf("missing malformed-path diagnostic in %v", res.Checkouts)
}

func TestWorktreeOverlapLocalBaseAndDirtyReversal(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root}}
	_, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.ErrorContains(t, err, "refs/heads/main")
	gitTest(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	gitTest(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	newline := "new\nfile"
	if runtime.GOOS == "windows" {
		newline = "new-file"
	}
	require.NoError(t, os.WriteFile(filepath.Join(a, newline), nil, 0600))
	gitTest(t, a, "add", "--", newline)
	p := filepath.Join(a, "shared")
	head, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, []byte("staged content"), 0600))
	gitTest(t, a, "add", "--", "shared")
	require.NoError(t, os.WriteFile(p, head, 0600))
	require.NoError(t, os.RemoveAll(b))
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.NoError(t, err)
	require.Equal(t, "origin/HEAD", res.BaseRef)
	require.Equal(t, strings.TrimSpace(gitTest(t, root, "rev-parse", "HEAD")), res.Base)
	require.ElementsMatch(t, []string{newline, "shared"}, res.Checkouts[1].Staged)
	require.Equal(t, []string{"shared"}, res.Checkouts[1].Unstaged)
	require.Contains(t, res.Checkouts[2].Error, "missing")
}

func TestWorktreeOverlapCustomMergeDriver(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("shared merge=private\n"), 0600))
	gitTest(t, root, "add", ".gitattributes")
	gitTest(t, root, "commit", "-m", "driver")
	marker := filepath.Join(a, "merge-driver-ran")
	gitTest(t, root, "config", "merge.private.driver", "touch "+shellQuote(marker))
	for _, row := range []struct{ path, content string }{
		{a, "edited on a\ntwo\nthree\nfour\n"},
		{b, "one\ntwo\nthree\nedited on b\n"},
	} {
		gitTest(t, row.path, "reset", "--hard", "main")
		require.NoError(t, os.WriteFile(filepath.Join(row.path, "shared"), []byte(row.content), 0600))
	}
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}}, CheckMerge: true}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.NoError(t, err)
	require.Len(t, res.Merges, 1)
	require.Equal(t, "unknown", res.Merges[0].State)
	require.Contains(t, res.Merges[0].Detail, "driver")
	require.NoFileExists(t, marker)
}

func TestWorktreeOverlapFollowPublishesPendingBeforeMerge(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}}, CheckMerge: true}
	compare := func() *pb.CompareWorktreesResponse {
		t.Helper()
		res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
		require.NoError(t, err)
		require.Len(t, res.Merges, 1)
		req.PinnedBase, req.Previous = res.Base, res.Revision
		return res
	}
	require.Equal(t, "clean", compare().Merges[0].State)
	for _, wt := range []string{a, b} {
		require.NoError(t, os.WriteFile(filepath.Join(wt, "shared"), []byte(wt), 0600))
	}
	require.Equal(t, "pending", compare().Merges[0].State)
	require.Equal(t, "conflict", compare().Merges[0].State)
}

func TestWorktreeActivityBudget(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.InspectWorktreeActivityRequest{Path: root}
	_, err := m.InspectWorktreeActivity(t.Context(), channel.Caller{}, req, 1)
	require.ErrorContains(t, err, "budget")
}

func TestWorktreeActivityForgeIsolation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("forge fixture uses a POSIX shell")
	}
	root := testutil.NewGitRepo(t)
	path := t.TempDir()
	t.Setenv("LEAPMUX_WORKTREE_GH_CONFIG_DIR", "")
	t.Setenv("GH_TOKEN", "ambient credential")
	t.Setenv("GITHUB_TOKEN", "ambient credential")
	t.Setenv("GH_CONFIG_DIR", path)
	t.Setenv("PATH", path+string(os.PathListSeparator)+os.Getenv("PATH"))
	testutil.WriteExecutable(t, filepath.Join(path, "gh"), fmt.Sprintf(`#!/bin/sh
[ -z "$GH_TOKEN" ] || exit 1
[ -z "$GITHUB_TOKEN" ] || exit 1
[ "$GH_CONFIG_DIR" != %s ] || exit 1
[ "$4" = github.com/acme/example ] || exit 1
[ "$8" = main ] || exit 1
printf '{"state":"OPEN"}'
`, shellQuote(path)))
	gitTest(t, root, "remote", "add", "origin", "https://github.com/acme/example.git")
	got, err := pullRequest(t.Context(), root)
	require.NoError(t, err)
	require.JSONEq(t, `{"state":"OPEN"}`, got)
	profile := t.TempDir()
	t.Setenv("LEAPMUX_WORKTREE_GH_CONFIG_DIR", profile)
	testutil.WriteExecutable(t, filepath.Join(path, "gh"), fmt.Sprintf(`#!/bin/sh
[ "$GH_CONFIG_DIR" = %s ] && [ -z "$GH_TOKEN" ] && [ -z "$GITHUB_TOKEN" ] || exit 2
printf '{"state":"MERGED"}'
`, shellQuote(profile)))
	got, err = pullRequest(t.Context(), root)
	require.NoError(t, err)
	require.JSONEq(t, `{"state":"MERGED"}`, got)
	t.Setenv("PATH", t.TempDir()+string(os.PathListSeparator)+os.Getenv("PATH"))
	testutil.WriteExecutable(t, filepath.Join(path, "gh"), "#!/bin/sh\nexit 127\n")
	_, err = pullRequest(t.Context(), root)
	require.ErrorContains(t, err, "unavailable")
	// An origin from an included config cannot authorize forge inspection.
	gitTest(t, root, "remote", "remove", "origin")
	config := filepath.Join(path, "other.gitconfig")
	require.NoError(t, os.WriteFile(config, []byte("[remote \"origin\"]\nurl = https://github.com/acme/included.git\n"), 0600))
	gitTest(t, root, "config", "include.path", config)
	_, err = pullRequest(t.Context(), root)
	require.ErrorContains(t, err, "origin unavailable")
}

func TestWorktreeActivitySelectsCheckoutProcess(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("gopsutil does not read process working directories on Windows")
	}
	root := testutil.NewGitRepo(t)
	workspace, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestWorktreeActivityListenerProcess$")
	cmd.Dir = workspace
	cmd.Env = append(os.Environ(), "LEAPMUX_TEST_ACTIVITY_LISTENER=1")
	output, err := cmd.StdoutPipe()
	require.NoError(t, err)
	wait, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = wait.Close()
		_ = cmd.Wait()
	})
	addr, err := bufio.NewReader(output).ReadString('\n')
	require.NoError(t, err)
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	res, err := m.InspectWorktreeActivity(t.Context(), channel.Caller{}, &pb.InspectWorktreeActivityRequest{Path: root}, 1<<20)
	require.NoError(t, err)
	pid := strconv.Itoa(cmd.Process.Pid)
	require.True(t, slices.ContainsFunc(res.Processes, func(row string) bool { return strings.HasPrefix(row, pid+" ") }), "%v", res)
	require.Contains(t, res.Listeners, pid+" "+strings.TrimSpace(addr))
	require.False(t, slices.ContainsFunc(res.Processes, func(row string) bool {
		return strings.HasPrefix(row, strconv.Itoa(os.Getpid())+" ")
	}), "%v", res)
}

func TestWorktreeActivityListenerProcess(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_ACTIVITY_LISTENER") != "1" {
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	fmt.Println(listener.Addr())
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
}

func TestWorktreeOverlapEffectiveMergeDrivers(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"renamed path", "configured default"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			root, a, b := worktrees(t)
			path := "shared"
			marker := filepath.Join(root, "merge-driver-ran")
			gitTest(t, root, "config", "merge.private.driver", "touch "+shellQuote(marker)+"; exit 1")
			if mode == "renamed path" {
				path = "renamed"
				attrs := filepath.Join(root, ".git", "info", "attributes")
				require.NoError(t, os.WriteFile(attrs, []byte("renamed merge=private\n"), 0600))
				gitTest(t, a, "mv", "shared", path)
			} else {
				gitTest(t, root, "config", "merge.default", "private")
			}
			require.NoError(t, os.WriteFile(filepath.Join(a, path), []byte("ONE\ntwo\nthree\nfour\n"), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(b, "shared"), []byte("one\ntwo\nthree\nFOUR\n"), 0600))
			in := &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}, Working: true}
			m := New(t.TempDir(), root, quartz.NewReal())
			defer m.Close()
			caller := channel.LocalAgentCaller(userid.MustNew("user"))
			res, err := m.CompareWorktrees(t.Context(), caller, &pb.CompareWorktreesRequest{Inputs: in, CheckMerge: true}, 1<<20)
			require.NoError(t, err)
			require.Len(t, res.Merges, 1)
			require.Equal(t, "unknown", res.Merges[0].State)
			require.Contains(t, res.Merges[0].Paths, path)
			preview, err := m.PreviewIntegration(t.Context(), caller, &pb.PreviewIntegrationRequest{Inputs: in}, 1<<20)
			require.NoError(t, err)
			require.Empty(t, preview.Id)
			require.Equal(t, "unknown", preview.Steps[1].State)
			require.NoFileExists(t, marker)
		})
	}
}

func TestWorktreeOverlapIntentToAdd(t *testing.T) {
	t.Parallel()
	root, a, _ := worktrees(t)
	for _, name := range []string{"planned", "missing", "staged-empty"} {
		require.NoError(t, os.WriteFile(filepath.Join(a, name), nil, 0600))
	}
	gitTest(t, a, "add", "-N", "--", "planned", "missing")
	gitTest(t, a, "add", "--", "staged-empty")
	require.NoError(t, os.WriteFile(filepath.Join(a, "planned"), []byte("working bytes\n"), 0600))
	require.NoError(t, os.Remove(filepath.Join(a, "missing")))
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a}}}
	tmp := t.TempDir()
	res, err := compare(t.Context(), tmp, req, 1<<20, false)
	require.NoError(t, err)
	require.Len(t, res.Checkouts, 1)
	row := res.Checkouts[0]
	require.Empty(t, row.Error)
	require.Equal(t, []string{"staged-empty"}, row.Staged)
	require.Equal(t, []string{"planned"}, row.Unstaged)
	require.Empty(t, row.Untracked)
	require.Equal(t, "working bytes\n", gitTest(t, tmp, "show", row.Tree+":planned"))
}

func TestWorktreeOverlapFollowMergePolicy(t *testing.T) {
	t.Parallel()
	root, a, b := worktrees(t)
	require.NoError(t, os.WriteFile(filepath.Join(a, "shared"), []byte("ONE\ntwo\nthree\nfour\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "shared"), []byte("one\ntwo\nthree\nFOUR\n"), 0600))
	gitTest(t, root, "config", "merge.private.driver", "exit 1")
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a, b}}, CheckMerge: true}
	observe := func(heartbeat bool, state string) {
		t.Helper()
		res, err := compare(t.Context(), t.TempDir(), req, 1<<20, heartbeat)
		require.NoError(t, err)
		require.NotEqual(t, req.Previous, res.Revision)
		require.Len(t, res.Merges, 1)
		require.Equal(t, state, res.Merges[0].State)
		req.PinnedBase, req.Previous = res.Base, res.Revision
	}
	observe(false, "clean")
	attrs := filepath.Join(root, ".git", "info", "attributes")
	require.NoError(t, os.WriteFile(attrs, []byte("shared merge=private\n"), 0600))
	observe(true, "pending")
	observe(false, "unknown")
	require.NoError(t, os.Remove(attrs))
	gitTest(t, root, "config", "merge.default", "private")
	observe(true, "pending")
	observe(false, "unknown")
}

func TestWorktreeActivityWorkerHome(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	m := New(t.TempDir(), filepath.Dir(root), quartz.NewReal())
	defer m.Close()
	r, err := m.InspectWorktreeActivity(t.Context(), channel.Caller{}, &pb.InspectWorktreeActivityRequest{Path: "~/" + filepath.Base(root)}, 1<<20)
	require.NoError(t, err)
	require.Contains(t, r.Warnings, "origin unavailable")
}

func TestWorktreeComparisonRevalidatesSelectedBranch(t *testing.T) {
	t.Parallel()
	root, a, _ := worktrees(t)
	ctx := WithExpectedWorktreeBranches(t.Context(), map[string]string{a: "a"})
	gitTest(t, a, "switch", "-c", "changed")
	in := &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{"path:" + a}}
	res, err := compare(ctx, t.TempDir(), &pb.CompareWorktreesRequest{Inputs: in}, 1<<20, false)
	require.NoError(t, err)
	require.Len(t, res.Checkouts, 1)
	require.Equal(t, "checkout branch changed after selection", res.Checkouts[0].Error)
}

func TestWorktreeOverlapIgnoresUnusedMergePolicy(t *testing.T) {
	t.Parallel()
	root, _, _ := worktrees(t)
	f, err := os.OpenFile(filepath.Join(root, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	_, err = f.WriteString("\n[merge]\n\tdefault\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	m := New(t.TempDir(), root, quartz.NewReal())
	defer m.Close()
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: root, Base: "main"}}
	res, err := m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.NoError(t, err)
	require.Len(t, res.Checkouts, 3)
	req.CheckMerge = true
	_, err = m.CompareWorktrees(t.Context(), channel.Caller{}, req, 1<<20)
	require.ErrorContains(t, err, "merge.default")
}

func TestWorktreeAutoCRLF(t *testing.T) {
	root, a, _ := worktrees(t)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	gitTest(t, root, "config", "--global", "core.autocrlf", "true")
	gitTest(t, root, "config", "--unset", "core.autocrlf")
	file := filepath.Join(a, "shared")
	require.NoError(t, os.Remove(file))
	gitTest(t, a, "checkout", "--", "shared")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Contains(t, string(data), "\r\n")
	require.Empty(t, gitTest(t, a, "status", "--porcelain"))

	inputs := &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a}}
	read := func(dir string) *pb.CheckoutChanges {
		t.Helper()
		res, err := compare(t.Context(), dir, &pb.CompareWorktreesRequest{Inputs: inputs}, verificationBudget, false)
		require.NoError(t, err)
		require.Len(t, res.Checkouts, 1)
		require.Empty(t, res.Checkouts[0].Error)
		return res.Checkouts[0]
	}
	require.Empty(t, read(t.TempDir()).Unstaged)
	inputs.Working = true
	dir := t.TempDir()
	tree := read(dir).Tree
	require.Equal(t, string(data), gitTest(t, dir, "show", tree+":shared"))

	inputs.Working = false
	gitTest(t, root, "config", "core.autocrlf", "false")
	require.Equal(t, []string{"shared"}, read(t.TempDir()).Unstaged)
	gitTest(t, root, "config", "core.autocrlf", "input")
	require.Empty(t, read(t.TempDir()).Unstaged)
	require.NoError(t, os.WriteFile(file, []byte("changed\r\n"), 0600))
	require.Equal(t, []string{"shared"}, read(t.TempDir()).Unstaged)
}

func TestWorktreeCapturePolicy(t *testing.T) {
	for _, mode := range []string{"committed", "crlf", "ignored", "filemode", "single"} {
		t.Run(mode, func(t *testing.T) {
			root, a, _ := worktrees(t)
			req := &pb.WorktreeInputs{Dir: root, Base: "main", Selectors: []string{a}}
			file := filepath.Join(a, "shared")
			switch mode {
			case "committed":
				req.Committed = true
				gitTest(t, a, "update-index", "--assume-unchanged", "shared")
			case "crlf":
				require.NoError(t, os.WriteFile(filepath.Join(a, ".gitattributes"), []byte("shared text eol=crlf\n"), 0600))
				gitTest(t, a, "add", ".gitattributes")
				gitTest(t, a, "commit", "-m", "policy")
				require.NoError(t, os.Remove(file))
				gitTest(t, a, "checkout", "--", "shared")
			case "ignored":
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("USERPROFILE", home)
				t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
				ignore := filepath.Join(home, "ignore")
				require.NoError(t, os.WriteFile(ignore, []byte("generated\n"), 0600))
				gitTest(t, a, "config", "--global", "core.excludesFile", ignore)
				require.NoError(t, os.WriteFile(filepath.Join(a, "generated"), nil, 0600))
			case "filemode":
				if runtime.GOOS == "windows" {
					t.Skip("needs Unix permissions")
				}
				gitTest(t, a, "config", "core.filemode", "false")
				require.NoError(t, os.Chmod(file, 0700))
			}
			require.Empty(t, gitTest(t, a, "status", "--porcelain"))
			m := New(t.TempDir(), root, quartz.NewReal())
			defer m.Close()
			caller := channel.LocalAgentCaller(userid.MustNew("user"))
			if mode == "single" {
				report, err := m.CompareWorktrees(t.Context(), caller, &pb.CompareWorktreesRequest{Inputs: req, CheckMerge: true}, verificationBudget)
				require.NoError(t, err)
				require.Len(t, report.Merges, 1)
				require.Equal(t, "clean", report.Merges[0].State)
				return
			}
			res, err := m.PreviewIntegration(t.Context(), caller, &pb.PreviewIntegrationRequest{Inputs: req}, verificationBudget)
			require.NoError(t, err)
			require.Empty(t, res.Refusal)
			require.NotEmpty(t, res.Id)
			require.Equal(t, "current", freshness(t.Context(), res))
		})
	}
}
func TestIntegrationExecutable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix file modes")
	}
	g := gitSpace{dir: t.TempDir(), format: "sha1"}
	require.NoError(t, g.init(t.Context()))
	blob := strings.TrimSpace(gitTest(t, g.dir, "hash-object", "-w", filepath.Join(g.dir, ".git", "HEAD")))
	gitTest(t, g.dir, "update-index", "--add", "--cacheinfo", "100755,"+blob+",tool")
	tree := strings.TrimSpace(gitTest(t, g.dir, "write-tree"))
	head, err := g.commit(t.Context(), tree)
	require.NoError(t, err)
	files, err := g.candidateFiles(t.Context(), head)
	require.NoError(t, err)
	gitTest(t, g.dir, "config", "core.filemode", "false")
	// Simulate a filesystem that drops 100755 by checking out the same
	// blob without its executable bit, against the original manifest.
	gitTest(t, g.dir, "update-index", "--cacheinfo", "100644,"+blob+",tool")
	other, err := g.commit(t.Context(), strings.TrimSpace(gitTest(t, g.dir, "write-tree")))
	require.NoError(t, err)
	require.ErrorContains(t, g.checkoutCandidate(t.Context(), other, files), "executable")
}

func TestWorktreeMergeMessageValidation(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "tree\x00", "tree\x00file\x00", "tree\x00\x00-1\x00type\x00detail\x00", "tree\x00\x0099999999999999999999999999\x00", "tree\x00\x000\x00Auto-merging\x00invalid\x00", "tree\x00\x00\xff"} {
		_, err := parseMergeResult(raw, false)
		require.Error(t, err, "%q", raw)
	}
	raw := "tree\x00file\x00\x001\x00file\x00Auto-merging\x00message\n\x00"
	parsed, err := parseMergeResult(raw, true)
	require.NoError(t, err)
	require.Equal(t, mergeResult{tree: "tree", conflicts: []string{"file"}, candidates: []string{"file"}, detail: "message"}, parsed)
}
