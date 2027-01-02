package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/userid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// initRepo creates a temporary git repo with an initial commit and returns its
// path. The tests here address the initial branch by name (rev-parse against
// `refs/heads/main`, `origin/main..HEAD` ranges, switch-to-`main` targets), so
// they need it pinned rather than inherited from the host's
// init.defaultBranch -- which testutil.NewGitRepo does.
//
// It also supersedes the package-scoped repo the worktree tests used to share
// to dodge four git execs a call: materializing a fresh repo now costs less
// than those execs did, so every caller gets an isolated one and the
// "unique branch names only, no base-repo mutation" contract that sharing
// carried is gone.
func initRepo(t *testing.T) string {
	t.Helper()
	return testutil.NewGitRepo(t)
}

// deleteBranchInDir runs the deletion of the DeleteBranch RPC in dir, without
// force.
func deleteBranchInDir(ctx context.Context, dir, branch, switchTo string) error {
	current, err := queryGitPathInfo(ctx, dir)
	if err != nil {
		return err
	}
	_, err = deleteBranchInDirWithInfo(ctx, dir, current, &leapmuxv1.DeleteBranchRequest{BranchToDelete: branch, SwitchToBranch: switchTo})
	return err
}

// initBareRepo creates a bare remote without background Git processes.
func initBareRepo(t *testing.T, dir string) {
	t.Helper()
	testutil.InitBareGitRepo(t, dir)
}

// run executes a command in the given directory.
func run(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "command failed: %s %v\n%s", name, args, output)
	return string(output)
}

func TestGetGitFileStatusEntries_UntrackedFile(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create an untracked file with 3 lines.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("a\nb\nc\n"), 0o644))

	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "new.txt", files[0].Path)
	assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED, files[0].UnstagedStatus)
	// Untracked files don't have line counts (numstat doesn't cover them).
	assert.Equal(t, int32(0), files[0].LinesAdded)
	assert.Equal(t, int32(0), files[0].LinesDeleted)
}

func TestGetGitFileStatusEntries_UntrackedBinaryFile(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create an untracked binary file.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "image.bin"), []byte("\x89PNG\r\n\x00\x00"), 0o644))

	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "image.bin", files[0].Path)
	assert.Equal(t, int32(0), files[0].LinesAdded)
}

func TestGetGitFileStatusEntries_MixedTrackedAndUntracked(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create a committed file, then modify it (unstaged).
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("line1\n"), 0o644))
	run(t, dir, "git", "add", "tracked.txt")
	run(t, dir, "git", "commit", "-m", "add tracked")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("line1\nline2\n"), 0o644))

	// Create an untracked text file.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("a\nb\nc\nd\n"), 0o644))

	// Create an untracked binary file.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "binary.dat"), []byte("data\x00bin\n"), 0o644))

	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, files, 3)

	// Build a map for easier assertion.
	byPath := make(map[string]*leapmuxv1.GitFileStatusEntry, len(files))
	for _, f := range files {
		byPath[f.Path] = f
	}

	// tracked.txt: unstaged modification, 1 line added via numstat.
	tracked := byPath["tracked.txt"]
	assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED, tracked.UnstagedStatus)
	assert.Equal(t, int32(1), tracked.LinesAdded)
	assert.Equal(t, int32(0), tracked.LinesDeleted)

	// untracked.txt: untracked, no line counts (numstat doesn't cover them).
	untracked := byPath["untracked.txt"]
	assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED, untracked.UnstagedStatus)
	assert.Equal(t, int32(0), untracked.LinesAdded)
	assert.Equal(t, int32(0), untracked.LinesDeleted)

	// binary.dat: untracked binary, 0 lines.
	binary := byPath["binary.dat"]
	assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED, binary.UnstagedStatus)
	assert.Equal(t, int32(0), binary.LinesAdded)
}

func TestGetGitFileStatusEntries_NonGitDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.Error(t, err)
	assert.Nil(t, files)
}

// TestGetGitFileStatusEntries_CleanTreeShortCircuits pins the contract
// that a clean repository returns nil without forking the two
// `git diff --numstat` probes — `git status` short-circuits the call
// before they get dispatched. The assertion that matters here is the
// nil/nil return; the avoided-fork behaviour is exercised by the same
// code path.
func TestGetGitFileStatusEntries_CleanTreeShortCircuits(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// initRepo seeds the tree with a committed file; nothing else has
	// touched the working copy yet, so `git status --porcelain=v2`
	// emits zero entries.
	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	assert.Nil(t, files, "clean tree must short-circuit to nil before numstat fans out")
}

func TestGetGitFileStatus_ReturnsOriginUrlAndCurrentBranch(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	dir := initRepo(t)

	// Set a remote origin URL.
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/test/repo.git")

	// Create a file so there's something in the status.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file.txt"), []byte("hello\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: dir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.NotEmpty(t, resp.GetStatus().GetBranch())
	assert.Equal(t, "https://github.com/test/repo.git", resp.GetStatus().GetOriginUrl())
	assert.Equal(t, "github.com/test/repo", resp.GetStatus().GetRepositoryKey())
	assert.NotEmpty(t, resp.GetFiles())
}

// TestGetGitFileStatus_WorktreeReturnsToplevel pins that GetGitFileStatus
// returns the worktree-aware `toplevel` field separately from the
// canonical `repo_root`. The frontend keys repo state by `toplevel` so a
// worktree refresh updates only that worktree's tabs.
func TestGetGitFileStatus_WorktreeReturnsToplevel(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	wtDir := filepath.Join(t.TempDir(), "wt-feature")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-feature", wtDir)

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: wtDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	// repo_root is the MAIN repo (canonical, used for file paths).
	expectedRepoRoot, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedRepoRoot, resp.GetRepoRoot()),
		"repo_root must remain the main repo root for a worktree query")

	// toplevel is the worktree dir — different from repo_root.
	expectedToplevel, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedToplevel, resp.GetStatus().GetToplevel()),
		"toplevel must be the worktree dir for an in-worktree query")
	assert.True(t, resp.GetStatus().GetIsWorktree())
	assert.Equal(t, "wt-feature", resp.GetStatus().GetBranch(),
		"current_branch reflects the WORKTREE's HEAD, not main")
}

// TestGetGitFileStatus_MainTreeToplevelEqualsRepoRoot pins the
// non-worktree case: toplevel collapses to repo_root so the frontend's
// `resp.toplevel || resp.repoRoot` fallback never has to fire on a
// well-behaved worker, and main-tree tab stamping continues to match
// gitToplevel == repo_root.
func TestGetGitFileStatus_MainTreeToplevelEqualsRepoRoot(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: repoDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.False(t, resp.GetStatus().GetIsWorktree())
	assert.Equal(t, resp.GetRepoRoot(), resp.GetStatus().GetToplevel(),
		"main-tree query must report toplevel == repo_root")
}

// GetWorktreeStatusSummary supplies the upstream counts in GitRepoStatus.
func TestGetGitFileStatus_ReturnsAheadBehind(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "ahead-behind.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "ahead 1")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "ahead 2")

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: repoDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Equal(t, int32(2), resp.GetStatus().GetAhead(),
		"GetGitFileStatus must report commits ahead of upstream")
	assert.Equal(t, int32(0), resp.GetStatus().GetBehind())
}

// TestGetGitFileStatus_ReturnsBehind pins the behind counter when the
// local branch is behind its upstream after a fetch.
func TestGetGitFileStatus_ReturnsBehind(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "behind-remote.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	pusher := filepath.Join(t.TempDir(), "pusher")
	run(t, repoDir, "git", "clone", "-b", "main", bareDir, pusher)
	run(t, pusher, "git", "config", "user.email", "test@test.com")
	run(t, pusher, "git", "config", "user.name", "Test")
	run(t, pusher, "git", "commit", "--allow-empty", "-m", "remote ahead")
	run(t, pusher, "git", "push", "origin", "main")
	run(t, repoDir, "git", "fetch", "origin")
	run(t, repoDir, "git", "branch", "--set-upstream-to=origin/main", "main")

	behindOut, err := gitutil.Output(context.Background(), repoDir, "rev-list", "--count", "HEAD..origin/main")
	require.NoError(t, err)
	assert.Equal(t, "1", strings.TrimSpace(behindOut), "precondition: local main is one commit behind origin/main")

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: repoDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Equal(t, int32(0), resp.GetStatus().GetAhead())
	assert.Equal(t, int32(1), resp.GetStatus().GetBehind(),
		"GetGitFileStatus must report commits behind upstream after fetch")
}

// TestGetGitFileStatus_DetachedHEAD covers the branchOrShortSHA
// fallback via the GetGitFileStatus handler. On a detached HEAD,
// `--abbrev-ref HEAD` returns the literal "HEAD"; the response branch
// must be the short SHA so the UI still shows a useful label.
func TestGetGitFileStatus_DetachedHEAD(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	dir := initRepo(t)
	ctx := context.Background()

	// Detach HEAD at the initial commit.
	headSHA, err := gitutil.Output(ctx, dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	headSHA = strings.TrimSpace(headSHA)
	run(t, dir, "git", "checkout", "--detach", headSHA)

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: dir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	branch := resp.GetStatus().GetBranch()
	require.NotEmpty(t, branch, "GetGitFileStatus must fall back to short SHA on detached HEAD")
	assert.True(t, strings.HasPrefix(headSHA, branch),
		"short SHA %q must be a prefix of full HEAD SHA %q", branch, headSHA)
	assert.NotEqual(t, "HEAD", branch, "must not surface the literal 'HEAD'")
}

func TestMergeGitFileStatusFromPathInfo_NilStatusBackfillsIdentity(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/test/repo.git")
	run(t, dir, "git", "checkout", "-b", "feature-backfill")

	info, err := queryGitPathInfo(context.Background(), dir)
	require.NoError(t, err)

	merged := mergeGitFileStatusFromPathInfo(nil, info, gitutil.ReadRemoteIdentity(t.Context(), dir))

	assert.Equal(t, "feature-backfill", merged.GetBranch())
	assert.Equal(t, "https://github.com/test/repo.git", merged.GetOriginUrl())
	assert.False(t, merged.GetIsWorktree())
	expectedToplevel, err := filepath.EvalSymlinks(info.TopLevel)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedToplevel, merged.GetToplevel()))
}

func TestMergeGitFileStatusFromPathInfo_CorrectsWorktreeDisposition(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "merge-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-merge", wtDir)

	mainInfo, err := queryGitPathInfo(context.Background(), repoDir)
	require.NoError(t, err)
	require.False(t, mainInfo.IsWorktree)

	wtInfo, err := queryGitPathInfo(context.Background(), wtDir)
	require.NoError(t, err)
	require.True(t, wtInfo.IsWorktree)

	// Simulate a status summary that incorrectly identifies a linked worktree.
	wrongMain := &leapmuxv1.GitRepoStatus{IsWorktree: true, Branch: "stale"}
	mergedMain := mergeGitFileStatusFromPathInfo(wrongMain, mainInfo, gitutil.RemoteIdentity{})
	assert.False(t, mergedMain.GetIsWorktree(),
		"path-info must override a false-positive IsWorktree from GetGitStatus")
	assert.Equal(t, branchOrShortSHA(mainInfo), mergedMain.GetBranch(),
		"path-info must override a stale branch from GetGitStatus")
	assert.Equal(t, pathutil.NormalizeNative(mainInfo.RepoRoot), mergedMain.GetRepoRoot(),
		"path-info must backfill RepoRoot on main-tree status")

	// Simulate a status summary that omits the linked worktree flag.
	wrongWt := &leapmuxv1.GitRepoStatus{Branch: "stale"}
	mergedWt := mergeGitFileStatusFromPathInfo(wrongWt, wtInfo, gitutil.RemoteIdentity{})
	assert.True(t, mergedWt.GetIsWorktree(),
		"path-info must set IsWorktree when GetGitStatus omitted it")
	assert.Equal(t, "wt-merge", mergedWt.GetBranch(),
		"path-info must override a stale branch on a worktree probe")
	assert.Equal(t, pathutil.NormalizeNative(wtInfo.RepoRoot), mergedWt.GetRepoRoot(),
		"path-info must backfill shared main RepoRoot on linked-worktree status")
}

func TestMergeGitFileStatusFromPathInfo_DoesNotMutateInput(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	info, err := queryGitPathInfo(context.Background(), dir)
	require.NoError(t, err)

	input := &leapmuxv1.GitRepoStatus{
		Branch:   "stale",
		Ahead:    3,
		Behind:   1,
		Modified: true,
	}
	merged := mergeGitFileStatusFromPathInfo(input, info, gitutil.RemoteIdentity{})

	assert.Equal(t, "stale", input.GetBranch(), "merge must not mutate the caller's status pointer")
	assert.True(t, input.GetModified(), "porcelain flags on the input must survive")
	assert.Equal(t, int32(3), input.GetAhead())
	assert.Equal(t, branchOrShortSHA(info), merged.GetBranch())
	assert.True(t, merged.GetModified())
	assert.Equal(t, int32(3), merged.GetAhead())
}

func TestMergeGitFileStatusFromPathInfo_CorrectsStaleOriginUrl(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/test/correct.git")

	info, err := queryGitPathInfo(context.Background(), dir)
	require.NoError(t, err)

	stale := &leapmuxv1.GitRepoStatus{
		OriginUrl:     "https://github.com/test/stale.git",
		RepositoryKey: "github.com/test/stale",
		Branch:        "stale",
	}
	merged := mergeGitFileStatusFromPathInfo(stale, info, gitutil.ReadRemoteIdentity(t.Context(), dir))

	assert.Equal(t, "https://github.com/test/stale.git", stale.GetOriginUrl(),
		"merge must not mutate the caller's origin_url")
	assert.Equal(t, "https://github.com/test/correct.git", merged.GetOriginUrl(),
		"path-info probe must override a stale origin_url from GetGitStatus")
	assert.Equal(t, "github.com/test/correct", merged.GetRepositoryKey())
}

func TestGetGitFileStatus_BackfillsIdentityWhenGetGitStatusNil(t *testing.T) {
	t.Parallel()
	svc, _, w := setupTestService(t)
	dir := initRepo(t)
	run(t, dir, "git", "remote", "add", "origin", "https://github.com/test/nil-status.git")
	run(t, dir, "git", "checkout", "-b", "nil-status-branch")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("x\n"), 0o644))

	// Keep the missing summary local to this request. A package-wide stub
	// also suppresses the upstream counts in parallel dispatchers.
	svc.handleGetGitFileStatus(t.Context(), &leapmuxv1.GetGitFileStatusRequest{Path: dir}, w,
		func(context.Context, string) *leapmuxv1.GitRepoStatus { return nil })
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	assert.Equal(t, "nil-status-branch", resp.GetStatus().GetBranch())
	assert.Equal(t, "https://github.com/test/nil-status.git", resp.GetStatus().GetOriginUrl())
	assert.Equal(t, "github.com/test/nil-status", resp.GetStatus().GetRepositoryKey())
	assert.False(t, resp.GetStatus().GetIsWorktree())
	expectedToplevel, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedToplevel, resp.GetStatus().GetToplevel()))
	assert.NotEmpty(t, resp.GetFiles())
}

func TestCheckoutBranchIfRequested_RemoteBranch(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create a "remote" repo with a branch.
	remoteDir := initRepo(t)
	run(t, remoteDir, "git", "checkout", "-b", "feature/remote-test")
	run(t, remoteDir, "git", "commit", "--allow-empty", "-m", "remote commit")

	// Add as origin and fetch.
	run(t, dir, "git", "remote", "add", "origin", remoteDir)
	run(t, dir, "git", "fetch", "origin")

	// Checkout the remote branch via the service method.
	svc := &Service{}
	_, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{Mode: gitModeCheckoutBranch, WorkingDir: dir, CheckoutTarget: "origin/feature/remote-test"})
	require.NoError(t, err)

	// Verify we're on a local branch (not detached HEAD).
	ctx := context.Background()
	branch, err := gitutil.Output(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature/remote-test", strings.TrimSpace(branch))

	// Verify the local branch tracks the remote.
	upstream, err := gitutil.Output(ctx, dir, "rev-parse", "--abbrev-ref", "feature/remote-test@{upstream}")
	require.NoError(t, err)
	assert.Equal(t, "origin/feature/remote-test", strings.TrimSpace(upstream))
}

func TestCheckoutBranchIfRequested_RemoteBranchWithExistingLocal(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create a "remote" repo with a branch.
	remoteDir := initRepo(t)
	run(t, remoteDir, "git", "checkout", "-b", "feature/existing")
	run(t, remoteDir, "git", "commit", "--allow-empty", "-m", "remote commit")

	// Add as origin and fetch.
	run(t, dir, "git", "remote", "add", "origin", remoteDir)
	run(t, dir, "git", "fetch", "origin")

	// Create a local branch with the same name.
	run(t, dir, "git", "checkout", "-b", "feature/existing")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "local commit")
	run(t, dir, "git", "checkout", "-") // go back to default branch

	// Checkout the remote branch — should switch to existing local branch, not error.
	svc := &Service{}
	_, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{Mode: gitModeCheckoutBranch, WorkingDir: dir, CheckoutTarget: "origin/feature/existing"})
	require.NoError(t, err)

	ctx := context.Background()
	branch, err := gitutil.Output(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature/existing", strings.TrimSpace(branch))
}

func TestCheckoutBranchIfRequested_LocalBranch(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	// Create a local branch.
	run(t, dir, "git", "checkout", "-b", "my-feature")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "feature commit")
	run(t, dir, "git", "checkout", "-") // go back to default branch

	// Checkout the local branch.
	svc := &Service{}
	_, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{Mode: gitModeCheckoutBranch, WorkingDir: dir, CheckoutTarget: "my-feature"})
	require.NoError(t, err)

	ctx := context.Background()
	branch, err := gitutil.Output(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "my-feature", strings.TrimSpace(branch))
}

func TestDetachedHEAD_ShowsShortSHA(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)

	fullSHA := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
	run(t, dir, "git", "checkout", "--detach", "HEAD")
	_, d, w := setupTestService(t)
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: dir}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.True(t, resp.GetIsGitRepo())
	assert.Equal(t, fullSHA[:7], resp.GetCurrentBranch())
	assert.NotEqual(t, "HEAD", resp.GetCurrentBranch())
}

func TestGetGitInfoSeparatesTheLinkedCheckoutFromItsRepository(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	linked := createWorktreeForTest(t, svc, repo, "git-info-linked")
	subdir := filepath.Join(linked.WorkingDir, "subdir")
	require.NoError(t, os.Mkdir(subdir, 0o700))
	for _, path := range []string{linked.WorkingDir, subdir} {
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: path}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var response leapmuxv1.GetGitInfoResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
		require.True(t, response.GetIsWorktree())
		require.Equal(t, pathutil.Canonicalize(repo), response.GetRepoRoot())
		require.Equal(t, pathutil.Canonicalize(linked.WorkingDir), response.GetCheckoutRoot())
		require.Equal(t, leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_WORKTREE_FOUND, response.GetCheckoutDiscovery())
	}
}

func TestQueryGitPathInfo_RegularRepo(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	ctx := context.Background()
	info, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	assert.Equal(t, resolved, info.RepoRoot)
	assert.False(t, info.IsWorktree)
	assert.NotEmpty(t, info.BranchName, "regular repo must populate BranchName from the same rev-parse call")

	// The combined rev-parse emits the full HEAD SHA — guard against a
	// regression where the format flags are reordered (`--symbolic-full-name`
	// is sticky and silently swallows the SHA output if it precedes
	// the positional HEAD).
	expectedSHA, err := gitutil.Output(ctx, dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(expectedSHA), info.HeadSHA)
	assert.Len(t, info.HeadSHA, 40, "HeadSHA must be the full 40-char SHA, not abbreviated")
}

// TestQueryGitPathInfo_DetachedHEAD pins the single-call behaviour the
// HeadSHA refactor introduced: one rev-parse must populate both an
// empty BranchName (signalling detached) and the full HeadSHA, so
// branchOrShortSHA and currentCheckoutTarget can render the SHA
// without a second subprocess.
func TestQueryGitPathInfo_DetachedHEAD(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	ctx := context.Background()

	headSHA, err := gitutil.Output(ctx, dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	headSHA = strings.TrimSpace(headSHA)
	run(t, dir, "git", "checkout", "--detach", headSHA)

	info, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	assert.Empty(t, info.BranchName, "detached HEAD must have no attached branch identity")
	assert.Equal(t, headSHA, info.HeadSHA)
}

func TestQueryGitPathInfo_NonGitDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	_, err := queryGitPathInfo(context.Background(), dir)
	assert.ErrorIs(t, err, errNotGitRepo)
}

// TestQueryGitPathInfo_UnbornHEAD pins the unborn-HEAD fallback. A fresh
// `git init` with no commits IS a real repo, but the combined-form
// `rev-parse ... HEAD --symbolic-full-name HEAD` exits non-zero because the
// positional `HEAD` revision can't resolve. The earlier code surfaced
// the failure as errNotGitRepo, which locked every dialog whose open
// path runs through queryGitPathInfo (GetGitInfo, ChangeBranchDialog,
// linkTabToWorktree, …) out of an empty repo. The retry-without-HEAD
// path here must recognise the repo as real, return the toplevel + the
// default branch name, and leave HeadSHA empty so callers know there's
// nothing to short-SHA.
func TestQueryGitPathInfo_UnbornHEAD(t *testing.T) {
	t.Parallel()

	dir := testutil.NewEmptyGitRepo(t)

	info, err := queryGitPathInfo(context.Background(), dir)
	require.NoError(t, err, "unborn HEAD must NOT surface as errNotGitRepo — it's a real repo")
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	assert.Equal(t, resolved, info.TopLevel)
	assert.Equal(t, resolved, info.RepoRoot, "main-repo unborn HEAD resolves the same TopLevel and RepoRoot")
	assert.Equal(t, "main", info.BranchName,
		"symbolic-ref resolves the unborn branch name without a commit")
	assert.Empty(t, info.HeadSHA,
		"unborn HEAD has no commit SHA; branchOrShortSHA uses BranchName")
	assert.False(t, info.IsWorktree)
}

// TestBranchOrShortSHA_UnbornHEAD verifies that the display uses the unborn
// branch name. queryGitPathInfo reads it with symbolic-ref HEAD,
// and branchOrShortSHA returns it before checking HeadSHA.
func TestBranchOrShortSHA_UnbornHEAD(t *testing.T) {
	t.Parallel()

	dir := testutil.NewEmptyGitRepo(t)

	info, err := queryGitPathInfo(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, "main", branchOrShortSHA(info))
}

func TestQueryGitPathInfo_RepoPathWithNewline(t *testing.T) {
	t.Parallel()

	// Regression: the parser used to read lines[0..4] positionally, so a
	// `--show-toplevel` whose output legitimately spans multiple lines
	// (POSIX paths containing newlines, vanishingly rare but legal)
	// silently zeroed every field after the partial toplevel. Mirrors
	// gitutil.TestGetToplevelInfo's newline-in-path case — the same fix
	// (independent raw path responses) must apply to both.
	//
	// Skip on filesystems that refuse newline-in-path.
	base := t.TempDir()
	dirty := filepath.Join(base, "with\nnewline")
	if err := os.MkdirAll(dirty, 0o755); err != nil {
		t.Skipf("filesystem rejected newline-in-path: %v", err)
	}
	if err := exec.Command("git", "-C", dirty, "-c", "core.fsmonitor=false", "init", "--initial-branch=main").Run(); err != nil {
		t.Skipf("git refused newline-in-path: %v", err)
	}
	// Not testutil.NewEmptyGitRepo: this repo must live at a path containing a
	// newline, which the helper cannot express. Pin the daemon-off config by
	// hand for the same reason the helper does -- a host with fsmonitor on
	// otherwise spawns a daemon that races t.TempDir cleanup.
	run(t, dirty, "git", "config", "core.fsmonitor", "false")
	run(t, dirty, "git", "config", "gc.auto", "0")
	run(t, dirty, "git", "config", "maintenance.auto", "false")
	// Commit something so HEAD resolves.
	run(t, dirty, "git", "config", "user.email", "t@example.com")
	run(t, dirty, "git", "config", "user.name", "t")
	require.NoError(t, exec.Command("git", "-C", dirty, "commit", "--allow-empty", "-m", "seed").Run())

	resolved, err := filepath.EvalSymlinks(dirty)
	require.NoError(t, err)

	info, err := queryGitPathInfo(context.Background(), dirty)
	require.NoError(t, err)
	gotResolved, err := filepath.EvalSymlinks(info.TopLevel)
	require.NoError(t, err)
	assert.Equal(t, resolved, gotResolved, "TopLevel must include the newline-containing segment")
	assert.Equal(t, "main", info.BranchName, "BranchName must still parse correctly when TopLevel spans multiple lines")
	assert.Len(t, info.HeadSHA, 40, "HeadSHA must retain the full object ID")
	assert.False(t, info.IsWorktree, "main repo must not be flagged as a worktree")
}

func TestQueryGitPathInfo_Subdirectory(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	subDir := filepath.Join(dir, "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	info, err := queryGitPathInfo(context.Background(), subDir)
	require.NoError(t, err)
	assert.Equal(t, resolved, info.RepoRoot)
}

func TestQueryGitPathInfo_LinkedWorktree(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	wtDir := filepath.Join(t.TempDir(), "my-worktree")
	run(t, dir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	info, err := queryGitPathInfo(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(resolved, info.RepoRoot),
		"expected same path; got resolved=%q root=%q", resolved, info.RepoRoot)
}

func TestQueryGitPathInfo_NestedWorktree(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	wtDir := filepath.Join(t.TempDir(), "nested-wt")
	run(t, dir, "git", "worktree", "add", "-b", "nested-branch", wtDir)

	subDir := filepath.Join(wtDir, "deep")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	info, err := queryGitPathInfo(context.Background(), subDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(resolved, info.RepoRoot),
		"expected same path; got resolved=%q root=%q", resolved, info.RepoRoot)
}

// TestCurrentCheckoutTarget covers the rollbackBranch produced by the
// helper in both the attached and detached cases. The HeadSHA refactor
// reads info.HeadSHA inline instead of forking a second `rev-parse
// HEAD`, so the detached path no longer needs the fallback subprocess
// that the prior version ran — this test guards both shapes.
func TestCurrentCheckoutTarget_AttachedBranch(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	ctx := context.Background()
	run(t, dir, "git", "checkout", "-b", "feature-x")

	info, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	target, err := rollbackBranchFromPathInfo(dir, info)
	require.NoError(t, err)
	assert.Equal(t, dir, target.WorkingDir)
	assert.Equal(t, "feature-x", target.OriginalBranch)
	assert.Empty(t, target.OriginalCommit, "attached branch must not carry a SHA")
	assert.False(t, target.OriginalDetached)
}

func TestCurrentCheckoutTarget_DetachedHEAD(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	ctx := context.Background()

	headSHA, err := gitutil.Output(ctx, dir, "rev-parse", "HEAD")
	require.NoError(t, err)
	headSHA = strings.TrimSpace(headSHA)
	run(t, dir, "git", "checkout", "--detach", headSHA)

	info, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	target, err := rollbackBranchFromPathInfo(dir, info)
	require.NoError(t, err)
	assert.Empty(t, target.OriginalBranch)
	assert.Equal(t, headSHA, target.OriginalCommit, "must use HeadSHA from queryGitPathInfo, no second rev-parse")
	assert.True(t, target.OriginalDetached)
}

func TestQueryGitPathInfo_LinkedWorktreeUsesWorktreeBranch(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	ctx := context.Background()

	run(t, dir, "git", "checkout", "-b", "main-branch")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "main branch commit")

	wtDir := filepath.Join(t.TempDir(), "feature-worktree")
	run(t, dir, "git", "worktree", "add", "-b", "feature-branch", wtDir)

	infoMain, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	require.Equal(t, "main-branch", branchOrShortSHA(infoMain))

	infoWt, err := queryGitPathInfo(ctx, wtDir)
	require.NoError(t, err)
	require.Equal(t, "feature-branch", branchOrShortSHA(infoWt))
}

func createAgentForPath(t *testing.T, svc *Service, agentID, workingDir string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(context.Background(), db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:         agentID,
		WorkingDir: workingDir,
	}))
}

func createTerminalForPath(t *testing.T, svc *Service, terminalID, workingDir string) {
	t.Helper()
	require.NoError(t, svc.Queries.UpsertTerminal(context.Background(), db.UpsertTerminalParams{
		ID:         terminalID,
		WorkingDir: workingDir,
		// `screen` is NOT NULL on the terminals table; an empty buffer
		// is the natural "no screen content yet" sentinel.
		Screen: []byte{},
	}))
}

// createFileTabForPath opens a file tab the way the UI does: a file inside
// `workingDir`, registered with the working dir of the tab it was opened from.
// The file is created on disk because the git probes downstream run against a
// real directory.
func createFileTabForPath(t *testing.T, svc *Service, userID, tabID, workingDir, fileName string) string {
	t.Helper()
	filePath := filepath.Join(workingDir, fileName)
	require.NoError(t, os.WriteFile(filePath, []byte("open\n"), 0o644))
	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
		UserID:  userID,
		TabID:   tabID,
		Payload: fileTabPayload(filePath, workingDir),
	}))
	return filePath
}

// The reported bug: closing a file tab in an ordinary (non-worktree) checkout
// warned "working directory is not readable as a git repository; closed without
// checking for uncommitted changes" -- on a perfectly readable repo, with other
// tabs still open on it. getTabWorkingDir knew AGENT and TERMINAL only, so a
// file tab with no worktree link fell through to loadTabGitContext, failed
// there on `unsupported tab type`, and took the degraded branch before the
// sibling count that would have ended the inspection with no prompt at all.
//
// The repo is left dirty on purpose: it is what would make the branch-level
// prompt fire if the sibling scan below ever stopped seeing the agent.
func TestInspectLastTabClose_FileTabInRepoWithSiblingsClosesCleanly(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-file-sibling", repoDir)
	createFileTabForPath(t, svc, "user-1", "file-sibling", repoDir, "open.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, "file-sibling", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt())
	assert.Empty(t, resp.GetErrorHint(),
		"a readable repo must not produce a degraded-close warning")
	assert.Nil(t, resp.GetGitState(), "the sibling agent puts this on the fast path; no diff/push fork")
}

// The other direction of the same ref-count: an open file tab keeps its branch
// alive, so closing the last AGENT on it is not a last-tab close. Before file
// tabs carried a working dir the scan could not see them at all, and this close
// announced "you are closing the last non-worktree tab for branch X" with the
// user's file tab still sitting on that branch.
func TestInspectLastTabClose_FileTabKeepsBranchAlive(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-with-file-sibling", repoDir)
	createFileTabForPath(t, svc, "user-1", "file-holding-branch", repoDir, "open.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-with-file-sibling", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt(),
		"a file tab open on the branch is a sibling; closing the agent is not a last-tab close")
}

// ...and when the file tab really IS the last tab on a branch with work on it,
// it prompts like any other tab would. This is the assertion that keeps the fix
// from degenerating into "file tabs never prompt": the close is answered from
// the tab's working dir, not waved through.
func TestInspectLastTabClose_LoneFileTabOnDirtyBranchPrompts(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "lone-file")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createFileTabForPath(t, svc, "user-1", "file-lone", repoDir, "open.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, "file-lone", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	assert.Equal(t, "lone-file", resp.GetBranchName())
	assert.True(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Empty(t, resp.GetErrorHint())
}

// A BROWSER tab carries the working directory of the tab that opened it, so
// a close reads its branch from that directory: the lone browser tab on a
// dirty branch prompts, and an open browser tab keeps the branch alive when
// the agent beside it closes.
func TestInspectLastTabClose_BrowserTabReadsItsWorkingDir(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "lone-browser")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	payload := browserTabPayload("http://localhost:5173/", "", "")
	payload.WorkingDir = repoDir
	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{UserID: "user-1", TabID: "browser-lone", Payload: payload}))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_BROWSER, "browser-lone", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	assert.Equal(t, "lone-browser", resp.GetBranchName())
	assert.True(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Empty(t, resp.GetErrorHint(), "the browser tab's directory is a readable repository")

	createAgentForPath(t, svc, "agent-beside-browser", repoDir)
	resp, err = svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-beside-browser", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt(), "the open browser tab is a sibling on the branch")
}

// A CLOSED agent is not a branch sibling.
//
// "Open" means something different per tab type, and `tab_locations` is where
// that now lives: agents and terminals are closed SOFT by stamping closed_at,
// while a file tab is hard-deleted, so its presence is its openness. Dropping
// the `closed_at IS NULL` filter would make every agent that ever ran in a repo
// keep its branch alive forever -- the last-tab prompt would never fire again,
// and the user would never be offered the chance to push before the branch was
// orphaned.
func TestInspectLastTabClose_ClosedAgentIsNotASibling(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "closed-sibling")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-closing", repoDir)
	createAgentForPath(t, svc, "agent-already-closed", repoDir)

	// While both are open, the second one keeps the branch alive.
	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-closing", "user-1")
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"precondition: an open sibling suppresses the prompt")

	_, err = svc.Queries.CloseAgent(context.Background(), "agent-already-closed")
	require.NoError(t, err)

	resp, err = svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-closing", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget(),
		"the closed agent must not keep the branch alive")
	assert.True(t, resp.GetShouldPrompt())
}

// The self-skip matches on (tab_type, tab_id), not on tab_id alone.
//
// Across `tab_locations` an id is not unique by itself: agent and terminal ids
// are minted server-side and globally unique, but a file tab id is minted
// client-side as `file-<millis>-<counter>`, so nothing stops one from equalling
// an agent id. A bare-id skip would then drop the file tab while closing the
// agent, count one fewer sibling, and offer to delete a branch the user still
// has a file open on. (The three separate per-type scans this replaced got this
// right structurally, because each only ever skipped within its own type.)
func TestInspectLastTabClose_SelfSkipIsTypeScoped(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "collide")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	const sharedID = "collide-1"
	createAgentForPath(t, svc, sharedID, repoDir)
	createFileTabForPath(t, svc, "user-1", sharedID, repoDir, "a.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, sharedID, "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"the file tab shares an id with the closing agent but is a different tab, and it is still open on this branch")
	assert.False(t, resp.GetShouldPrompt())
}

// A file tab's branch siblings are its OWNER's tabs. `worker_tab_payloads` is
// keyed (user_id, tab_id), so an owner-blind scan resolves other users' rows
// and counts them as siblings that keep the branch alive.
//
// The other user's tab must carry a DIFFERENT id to test that. Two clients CAN
// mint the same id (`file-<millis>-<counter>`), but that shape proves nothing
// here: collectTabDirs drops every row whose id equals the closing tab's, so an
// identically-named foreign row is discarded by the self-skip whether or not
// the owner filter ran, and both scans answer "no siblings" alike.
//
// Both polarities are asserted, because "owner filter matches nothing" would
// pass the first half on its own.
func TestInspectLastTabClose_FileTabSiblingScanIsOwnerScoped(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "owner-scoped")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	const closingTabID = "file-1700000000000-1"
	createFileTabForPath(t, svc, "user-a", closingTabID, repoDir, "a.txt")
	createFileTabForPath(t, svc, "user-b", "file-1700000000000-2", repoDir, "b.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, closingTabID, "user-a")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget(),
		"user-b's tab in the same repo is not user-a's sibling")
	assert.True(t, resp.GetShouldPrompt())

	// Same repo, same branch, same shape -- only the owner differs. This one
	// IS a sibling, so the prompt must disappear.
	createFileTabForPath(t, svc, "user-a", "file-1700000000000-3", repoDir, "c.txt")
	resp, err = svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, closingTabID, "user-a")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"user-a's own second tab keeps the branch alive")
	assert.False(t, resp.GetShouldPrompt())
}

// A file tab that is the last tab on a tracked worktree still routes to the
// worktree prompt, where the user can delete the worktree. The working-dir
// lookup does not shortcut this: the worktree link answers first.
func TestInspectLastTabClose_LoneFileTabOnWorktreePrompts(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "file-lone-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "file-lone-wt-branch", wtDir)
	_, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createFileTabForPath(t, svc, "user-1", "file-lone-wt", wtDir, "open.txt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, "file-lone-wt", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	expectedWtPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedWtPath, resp.GetWorktreePath()),
		"expected same path; got expected=%q actual=%q", expectedWtPath, resp.GetWorktreePath())
	assert.Empty(t, resp.GetErrorHint())
}

// A file tab whose registration never landed (the client's fire-and-forget
// RegisterTabPayload failed) has no working dir to inspect. The close still
// wins -- with the degraded hint that says the git check was skipped, which is
// the honest answer here and exactly what the reported bug was reporting for
// tabs that DID have one.
func TestInspectLastTabClose_UnregisteredFileTabDegradesWithHint(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_FILE, "file-never-registered", "user-1")
	require.NoError(t, err, "an unknown file tab must still close")
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt())
	assert.NotEmpty(t, resp.GetErrorHint())
}

func TestInspectLastTabClose_WorktreeLastTabPromptsEvenWhenClean(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-clean-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-clean", wtDir)

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-1", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	expectedPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedPath, resp.GetWorktreePath()),
		"expected same path; got expected=%q actual=%q", expectedPath, resp.GetWorktreePath())
	assert.Equal(t, "inspect-clean", resp.GetBranchName())
}

// The prompting worktree response carries the removal preflight, because it is
// the one response that OFFERS a removal: the frontend disables its Delete
// button from this field and `control tab close` refuses --worktree=discard on
// it. Both decide while the tab is still open -- after it closes, the removal
// runs unattended and a refusal has nowhere to land.
func TestInspectLastTabClose_WorktreePromptCarriesRemovalBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-locked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-locked", wtDir)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held by the release script", wtDir)

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-locked-wt", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-locked-wt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-locked-wt", "")
	require.NoError(t, err)
	assert.True(t, resp.GetShouldPrompt(), "a lock must not suppress the prompt; it only removes the Delete option")
	assert.Contains(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason(), "locked")
	assert.Contains(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason(), "held by the release script")
}

// The mirror case, and the one that matters most: an ordinary worktree must
// come back with an EMPTY reason. A field that is populated by accident
// disables the Delete button for every close.
func TestInspectLastTabClose_UnlockedWorktreePromptCarriesNoBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-unlocked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-unlocked", wtDir)

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-unlocked-wt", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-unlocked-wt")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-unlocked-wt", "")
	require.NoError(t, err)
	assert.True(t, resp.GetShouldPrompt())
	assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
}

// A NON-worktree prompt offers no removal, so it must carry no reason either --
// the field would otherwise describe a button that response never renders.
func TestInspectLastTabClose_BranchPromptCarriesNoBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	createAgentForPath(t, svc, "agent-branch-no-reason", repoDir)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-no-reason", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
}

func TestInspectLastTabClose_BranchLastTabCleanDoesNotPrompt(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	createAgentForPath(t, svc, "agent-branch-clean", repoDir)

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-clean", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt())
}

// The request states the tab as one TabIdent. An absent tab, an empty tab id
// or an UNSPECIFIED type answers that no prompt is needed, and the RPC still
// succeeds. The UNSPECIFIED case uses the id of an agent on a dirty branch,
// which prompts when the request states its type, so the answer cannot come
// from a guessed type.
//
// The answer also carries no error hint. No git state was in scope for such a
// request, so a hint that reports an unreadable repository would show the
// user a git warning about a tab that the request never identified.
func TestInspectLastTabClose_AnIncompleteTabNeedsNoPrompt(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-dirty", repoDir)
	inspect := func(t *testing.T, tab *leapmuxv1.TabIdent) *leapmuxv1.InspectLastTabCloseResponse {
		t.Helper()
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: tab}, w)
		require.Empty(t, w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.InspectLastTabCloseResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		return &resp
	}

	require.True(t, inspect(t, agentTabIdent("agent-dirty")).GetShouldPrompt(),
		"precondition: the agent prompts when the request states its type")

	for name, tab := range map[string]*leapmuxv1.TabIdent{
		"an absent tab":       nil,
		"an empty tab id":     {TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
		"an UNSPECIFIED type": {TabId: "agent-dirty"},
	} {
		t.Run(name, func(t *testing.T) {
			resp := inspect(t, tab)
			assert.False(t, resp.GetShouldPrompt())
			assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
			assert.Empty(t, resp.GetDescendantAgentIds())
			assert.Empty(t, resp.GetErrorHint(), "a request that identifies no tab reports no git failure")
		})
	}
}

func TestInspectLastTabClose_BranchLastTabDirtyPrompts(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-branch-dirty", repoDir)

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-dirty", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	assert.True(t, resp.GetGitState().GetHasUncommittedChanges())
}

func TestInspectLastTabClose_BranchMissingRemotePrompts(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "missing-remote.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "feature-missing-remote")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature")
	run(t, repoDir, "git", "push", "-u", "origin", "feature-missing-remote")
	run(t, repoDir, "git", "push", "origin", "--delete", "feature-missing-remote")
	createAgentForPath(t, svc, "agent-branch-missing", repoDir)

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-missing", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget())
	assert.True(t, resp.GetShouldPrompt())
	assert.True(t, resp.GetGitState().GetRemoteBranchMissing())
	assert.True(t, resp.GetGitState().GetCanPush())
}

// Fast path: a worktree with more than one tab must not prompt, and
// must not pay for diffStatsForPath / pushStatusForPath. We can't
// observe the skipped subprocesses directly from a test, but we can
// assert that the diff_* and push_* fields are left zero — those are
// only populated when the full inspect path runs.
// Each WORKTREE response carries the commit that the removal pins, the early
// return included: the dialog adopts every refreshed response, so an empty
// commit there would pin an unborn HEAD. A BRANCH prompt offers no removal and
// carries no commit.
func TestInspectLastTabClose_WorktreePromptCarriesHeadCommit(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-head-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-head", wtDir)
	run(t, wtDir, "git", "commit", "--allow-empty", "-m", "worktree only")
	head := strings.TrimSpace(run(t, wtDir, "git", "rev-parse", "HEAD"))
	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-head-1", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-head-1")

	prompt, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-head-1", "")
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, prompt.GetTarget())
	require.True(t, prompt.GetShouldPrompt())
	assert.Equal(t, head, prompt.GetHeadCommit())

	createAgentForPath(t, svc, "agent-head-2", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-head-2")
	shared, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-head-1", "")
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, shared.GetTarget())
	require.False(t, shared.GetShouldPrompt(), "another live tab uses the checkout")
	assert.Equal(t, head, shared.GetHeadCommit())

	createAgentForPath(t, svc, "agent-head-branch", repoDir)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	branch, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-head-branch", "")
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, branch.GetTarget())
	require.True(t, branch.GetShouldPrompt())
	assert.Empty(t, branch.GetHeadCommit())
}

func TestInspectLastTabClose_WorktreeMultiTabFastPath(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "multi-tab-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "multi-tab", wtDir)

	// Make the worktree dirty and unpushed — the slow path would surface
	// hasUncommittedChanges=true. The fast path must skip the diff/push
	// calls and leave those fields zero.
	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "dirty.txt"), []byte("dirty\n"), 0o644))

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-mt-1", wtDir)
	createAgentForPath(t, svc, "agent-mt-2", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-mt-1")
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-mt-2")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-mt-1", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt(), "multi-tab worktree must not prompt")
	// Fast-path-specific: git_state submessage must be absent.
	assert.Nil(t, resp.GetGitState(), "fast path skips diff/push snapshot")
	// The response still carries the tracked ID and the live worktree path.
	assert.Equal(t, wtID, resp.GetWorktreeId())
	expectedWtPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedWtPath, resp.GetWorktreePath()),
		"expected same path; got expected=%q actual=%q", expectedWtPath, resp.GetWorktreePath())
	assert.Equal(t, "multi-tab", resp.GetBranchName())
}

// A file tab opened inside a worktree must count as a sibling of any
// agent/terminal tab in the same worktree. Without this, closing the
// last agent while file tabs remain open trips the last-tab dialog and
// — worse — risks deleting the worktree from disk while the file tabs
// still reference it. Regression guard for the original bug.
func TestInspectLastTabClose_WorktreeFileTabHoldsWorktree(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.TabPayloads = NewTabPayloadStore(svc.Queries, nil, &svc.worktreeLifecycle, svc.DisplayName)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "file-tab-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "file-tab-bug", wtDir)
	openPath := filepath.Join(wtDir, "open.txt")
	require.NoError(t, os.WriteFile(openPath, []byte("open\n"), 0o644))
	run(t, wtDir, "git", "add", "open.txt")
	run(t, wtDir, "git", "commit", "-m", "Add open.txt")

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	createAgentForPath(t, svc, "agent-with-file", wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-with-file")

	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-tab-1",
		Payload: fileTabPayload(openPath, wtDir),
	}))

	// Sanity: Register linked the file tab into worktree_tabs.
	count, err := svc.Queries.CountWorktreeTabs(context.Background(), wtID)
	require.NoError(t, err)
	require.Equal(t, int64(2), count, "file tab must be tracked as a worktree sibling")

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-with-file", "")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt(),
		"agent close with sibling file tab must not prompt for last-tab")
	assert.Nil(t, resp.GetGitState(), "fast path skips diff/push snapshot")

	// Closing the file tab through the shared closeTabCommon flow must
	// drop its worktree_tabs row so a subsequent agent close reverts to
	// the real last-tab path.
	closeResult := svc.closeTabCommon(
		leapmuxv1.TabType_TAB_TYPE_FILE,
		"file-tab-1",
		"user-1",
		worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP},
		func() {},
		func() (bool, error) {
			err := svc.TabPayloads.RevokeRow(context.Background(), "user-1", "file-tab-1")
			return err == nil, err
		},
		nil,
	)
	require.Equal(t, "", closeResult.GetFailureMessage(), "FILE close must not report a failure")
	count, err = svc.Queries.CountWorktreeTabs(context.Background(), wtID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count, "file-tab close must drop the worktree_tabs row")
}

// setupLastTabOnWorktree creates a fresh repo + linked worktree, registers a
// single AGENT tab on that worktree (the "last tab" case), and returns the
// repo + worktree dirs and the agent id. The caller corrupts the worktree
// (deletes the dir, removes `.git`, etc.) before calling inspectLastTabClose.
// Collapses the shared arrange harness of the worktree-degraded-close tests,
// which differ only in the corruption step.
func setupLastTabOnWorktree(t *testing.T, svc *Service, branch string) (repoDir, wtDir, agentID string) {
	t.Helper()
	repoDir = initRepo(t)
	wtDir = filepath.Join(t.TempDir(), branch+"-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", branch+"-branch", wtDir)
	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	agentID = "agent-" + branch
	createAgentForPath(t, svc, agentID, wtDir)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, agentID)
	return repoDir, wtDir, agentID
}

// If the directory disappears before inspection, discovery cannot read the
// worktree. The tab closes without a prompt and the caller receives a warning.
func TestInspectLastTabClose_WorktreeDirDeletedClosesWithoutPrompt(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	_, wtDir, agentID := setupLastTabOnWorktree(t, svc, "deleted")

	// Simulate the out-of-band deletion that produced the bug. The DB row
	// still carries wtDir, but the directory is gone on disk.
	require.NoError(t, os.RemoveAll(wtDir))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, "")
	require.NoError(t, err, "close inspection must not fail when the worktree dir is gone")
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"missing worktree dir must not prompt")
	assert.False(t, resp.GetShouldPrompt())
	assert.Nil(t, resp.GetGitState(), "no snapshot should run for a missing dir")
	assert.NotEmpty(t, resp.GetErrorHint(), "a degraded close must surface an error_hint so the user is warned")
}

// A linked worktree whose .git pointer was removed must still close without
// a prompt. The initial path probe fails before gathering a snapshot.
func TestInspectLastTabClose_WorktreeWithoutGitMetadataClosesWithoutPrompt(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	_, wtDir, agentID := setupLastTabOnWorktree(t, svc, "corrupt")

	// Removing the .git pointer prevents the initial path probe from recognizing
	// the existing working directory as a Git repository.
	require.NoError(t, os.Remove(filepath.Join(wtDir, ".git")))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, "")
	require.NoError(t, err, "close inspection must not fail when git is broken in the worktree")
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"broken git must not block the close")
	assert.False(t, resp.GetShouldPrompt())
	assert.Nil(t, resp.GetGitState(), "path-probe failure must skip the snapshot")
	assert.NotEmpty(t, resp.GetErrorHint(), "a degraded close must surface an error_hint so the user is warned")

	batch := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{agentTabIdent(agentID)})
	require.Len(t, batch.GetItems(), 1)
	assert.False(t, batch.GetItems()[0].GetShouldPrompt())
	assert.Nil(t, batch.GetItems()[0].GetGitState())
	assert.Contains(t, batch.GetItems()[0].GetErrorHint(), "the tracked worktree has no readable Git metadata")
}

// A regular checkout can report its branch while Git status and diff fail
// during gatherCloseSnapshot. Close inspection reports that failure with a
// warning so the caller knows the check for uncommitted work did not finish.
//
// The fix's contract: close still wins (no prompt, no error), but an
// error_hint is populated so the frontend can warn the user that the
// git-state check was skipped. Pointing HEAD at a bogus SHA splits the two
// git layers cleanly: rev-parse resolves the ref name and returns the SHA
// (no object read), while `git diff --shortstat HEAD` / `git status` need
// to read the commit object and exit 128.
func TestInspectLastTabClose_NonWorktreeSnapshotFailureDegradesWithHint(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	// The agent's recorded working directory supplies the initial path probe.
	createAgentForPath(t, svc, "agent-broken-head", repoDir)

	// Corrupt HEAD: point the branch ref at a SHA that has no object.
	// rev-parse still resolves toplevel/git-dir/branch; diff/status fail.
	require.NoError(t, os.WriteFile(
		filepath.Join(repoDir, ".git", "refs", "heads", "main"),
		[]byte("deadbeefdeadbeefdeadbeefdeadbeefdeadbeef\n"), 0o644))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-broken-head", "")
	require.NoError(t, err, "a snapshot failure on a non-worktree tab must not block the close")
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"broken git must not fabricate a prompt target")
	assert.False(t, resp.GetShouldPrompt(), "broken git must not prompt")
	assert.NotEmpty(t, resp.GetErrorHint(),
		"degraded non-worktree close must surface an error_hint — without it the user silently loses the uncommitted-work warning")
	// The hint must carry git's own diagnostic (here: the bogus-HEAD
	// "fatal: bad object HEAD"), not just a generic "git state unavailable"
	// preamble — so the user can act on the real cause rather than guess.
	// See truncateGitHint / the GetGitInfo error_hint pattern it mirrors.
	assert.Contains(t, resp.GetErrorHint(), "git state unavailable",
		"hint must keep its generic preamble so the toast reads as a warning, not a bare error")
	assert.Contains(t, resp.GetErrorHint(), "bad object HEAD",
		"hint must append git's diagnostic so the user can act on the underlying cause")
}

// Regression guard: an unrelated sibling tab with a broken/deleted working
// directory must not block closing a HEALTHY tab. hasOtherNonWorktreeTabOnBranch's
// scan DROPS per-dir rev-parse probe errors (it returns the hit/miss verdict,
// not the error), so a deleted sibling dir resolves to "no match" rather than a
// hard failure — the close falls through to the CLOSING tab's snapshot, which is
// the authoritative prompt determinant. This test pins that the close proceeds
// and the snapshot still drives the prompt on the healthy closing tab.
//
// NOTE: this does NOT exercise the `err != nil` fall-through at git.go:768
// directly, because the only error source scan propagates is the collectTabDirs
// DB query (a concrete *db.Queries, not injectable here). The deleted-sibling
// scenario resolves to (false, nil) from hasOther and reaches the snapshot via
// the `!hasOther` branch — the same path a clean repo with no siblings takes. The
// guard is therefore on the OUTCOME (close proceeds, snapshot prompts on the
// dirty closing repo) rather than on the specific error branch.
func TestInspectLastTabClose_SiblingCountFailureDoesNotBlockClose(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	closingRepo := initRepo(t)
	run(t, closingRepo, "git", "checkout", "-b", "shared-feature")
	// A sibling agent whose working dir is deleted out-of-band. Its rev-parse
	// probe inside hasOtherNonWorktreeTabOnBranch fails, but scan drops that
	// error and returns (false, nil) — so the close falls through to the
	// closing tab's snapshot rather than hard-blocking.
	siblingRepo := initRepo(t)
	run(t, siblingRepo, "git", "checkout", "-b", "shared-feature")
	createAgentForPath(t, svc, "agent-closing", closingRepo)
	createAgentForPath(t, svc, "agent-sibling-gone", siblingRepo)
	require.NoError(t, os.RemoveAll(siblingRepo))

	// Dirty the closing repo so a successful snapshot WOULD prompt — proving
	// the snapshot actually ran and drove the decision (rather than a clean
	// no-op close that would pass regardless of which path was taken).
	require.NoError(t, os.WriteFile(filepath.Join(closingRepo, "dirty.txt"), []byte("dirty\n"), 0o644))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-closing", "")
	require.NoError(t, err, "a sibling's broken working dir must not block closing a healthy tab")
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, resp.GetTarget(),
		"snapshot on the dirty closing repo must still drive the prompt decision")
	assert.True(t, resp.GetShouldPrompt(), "dirty closing repo must prompt")
	assert.Empty(t, resp.GetErrorHint(), "healthy closing repo must not carry a degraded hint")
}

func TestNonRepositoryGitReadsSkipGit(t *testing.T) {
	svc, dispatcher, _ := setupTestService(t)
	plainDir := t.TempDir()
	tab := agentTabIdent("agent-non-repo")
	createAgentForPath(t, svc, tab.GetTabId(), plainDir)

	// Verify that the installed Git records an invocation before relying on
	// the absence of a trace file for the plain directory.
	repo := initRepo(t)
	traceDir := t.TempDir()
	positiveTrace := filepath.Join(traceDir, "repository.json")
	t.Setenv("GIT_TRACE2_EVENT", positiveTrace)
	_, err := queryGitPathInfo(t.Context(), repo)
	require.NoError(t, err)
	trace, err := os.ReadFile(positiveTrace)
	require.NoError(t, err)
	require.Contains(t, string(trace), `"event":"start"`)
	plainTrace := filepath.Join(traceDir, "plain.json")
	t.Setenv("GIT_TRACE2_EVENT", plainTrace)

	for _, test := range []struct {
		procedure string
		request   proto.Message
		response  proto.Message
		want      proto.Message
	}{
		{
			leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure,
			&leapmuxv1.GetGitInfoRequest{Path: plainDir},
			&leapmuxv1.GetGitInfoResponse{},
			&leapmuxv1.GetGitInfoResponse{CheckoutDiscovery: leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_NO_WORKTREE},
		},
		{
			leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure,
			&leapmuxv1.GetGitFileStatusRequest{Path: plainDir},
			&leapmuxv1.GetGitFileStatusResponse{},
			&leapmuxv1.GetGitFileStatusResponse{},
		},
		{
			leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure,
			&leapmuxv1.InspectLastTabCloseRequest{Tab: tab},
			&leapmuxv1.InspectLastTabCloseResponse{},
			&leapmuxv1.InspectLastTabCloseResponse{Target: leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE},
		},
		{
			leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure,
			&leapmuxv1.InspectTabsCloseRequest{Tabs: []*leapmuxv1.TabIdent{tab}},
			&leapmuxv1.InspectTabsCloseResponse{},
			&leapmuxv1.InspectTabsCloseResponse{Items: []*leapmuxv1.TabCloseInspection{{Tab: tab, WorkingDir: plainDir}}},
		},
	} {
		t.Run(filepath.Base(test.procedure), func(t *testing.T) {
			writer := newTestWriter()
			dispatch(dispatcher, test.procedure, test.request, writer)
			require.Empty(t, writer.errors)
			require.Len(t, writer.responses, 1)
			require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), test.response))
			assert.True(t, proto.Equal(test.want, test.response), "want %v, got %v", test.want, test.response)
		})
	}
	assert.Nil(t, gitutil.GetGitStatus(t.Context(), plainDir))
	assert.Empty(t, gitutil.GetToplevel(t.Context(), plainDir))
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceListGitWorktreesProcedure, &leapmuxv1.ListGitWorktreesRequest{Path: plainDir}, writer)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.Internal), writer.errors[0].code, "listing worktrees requires a repository")
	_, err = os.Stat(plainTrace)
	assert.ErrorIs(t, err, os.ErrNotExist, "automatic Git reads launched a Git process")
}

// countGitTraceStarts counts the Git processes that trace2 recorded with
// arguments ending in argv.
func countGitTraceStarts(t *testing.T, trace string, argv ...string) int {
	t.Helper()
	content, err := os.ReadFile(trace)
	require.NoError(t, err)
	starts := 0
	for line := range strings.SplitSeq(string(content), "\n") {
		if line == "" {
			continue
		}
		var event struct {
			Event string   `json:"event"`
			Argv  []string `json:"argv"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &event), "trace line: %s", line)
		if event.Event != "start" || len(event.Argv) < len(argv) {
			continue
		}
		if slices.Equal(event.Argv[len(event.Argv)-len(argv):], argv) {
			starts++
		}
	}
	return starts
}

// A reviewed deletion of a primary checkout runs one checkout discovery. The
// branch list and the snapshot reuse it, so a dialog open pays for the
// discovery once, and a stale hint on the request specifies nothing.
func TestInspectReviewedBranchDeletionDiscoversPrimaryCheckoutOnce(t *testing.T) {
	_, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	live := strings.TrimSpace(run(t, repo, "git", "branch", "--show-current"))
	run(t, repo, "git", "branch", "second-choice")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("dirty\n"), 0o600))

	// Trace2 appends to one file per process. Set it after the fixture, so the
	// trace holds only the commands of the request below.
	trace := filepath.Join(t.TempDir(), "trace.json")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	writer := newTestWriter()
	dispatchWithContext(dispatcher, creationOutcomeContext(t), leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
		&leapmuxv1.InspectBranchDeletionRequest{Path: repo, PrepareWorktreeRemoval: true}, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	var response leapmuxv1.InspectBranchDeletionResponse
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))

	assert.Equal(t, 1, countGitTraceStarts(t, trace, "HEAD", "--symbolic-full-name", "HEAD"),
		"the reviewed route must reuse its first checkout discovery")
	assert.False(t, response.GetIsWorktree())
	assert.Equal(t, live, response.GetBranchName(), "the stale hint must not determine the branch")
	local := make([]string, 0, 2)
	for _, branch := range response.GetBranches() {
		if !branch.GetIsRemote() {
			local = append(local, branch.GetName())
		}
	}
	assert.Equal(t, []string{live, "second-choice"}, local)
	assert.True(t, response.GetGitState().GetHasUncommittedChanges(), "the dirty file must reach the dialog")
	assert.Empty(t, response.GetRemovalSelectionId(), "a primary checkout issues no worktree removal selection")
}

func TestBranchDeletionAdmissionLimits(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	_, dispatcher, _ := setupTestService(t)
	tooLong := strings.Repeat("a", maxBranchDeletionIDBytes+1)
	for _, operation := range []string{"", tooLong} {
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure,
			&leapmuxv1.GetBranchDeletionStatusRequest{OperationId: operation}, writer)
		require.Len(t, writer.rejections(), 1)
		assert.EqualValues(t, codes.InvalidArgument, writer.rejections()[0].code)
	}
	writer := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure,
		&leapmuxv1.DeleteBranchRequest{Path: repo, OperationId: tooLong, BranchToDelete: "main"}, writer)
	require.Len(t, writer.rejections(), 1)
	assert.EqualValues(t, codes.InvalidArgument, writer.rejections()[0].code)

	var outcomes branchDeletionOutcomes
	caller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	for i := range maxBranchDeletionRecords {
		caller.SourceTabID = strconv.Itoa(i)
		require.Equal(t, codes.OK, outcomes.begin(deletionKey(caller, "operation")))
	}
	assert.Equal(t, codes.AlreadyExists, outcomes.begin(deletionKey(caller, "operation")))
	assert.Equal(t, codes.ResourceExhausted, outcomes.begin(deletionKey(caller, "overflow")))
}

func TestBranchDeletionOutcome(t *testing.T) {
	t.Parallel()
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	svc, dispatcher, _ := setupTestService(t, withClock(clock))
	repo := initRepo(t)
	run(t, repo, "git", "branch", "keep")
	tip := headCommitOf(t, repo)
	const operation = "4aeecbfd-66fb-448f-99d2-6964d36740c8"
	request := &leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: "main", SwitchToBranch: "refs/heads/keep", OperationId: operation}
	lookup := func() *leapmuxv1.GetBranchDeletionStatusResponse {
		t.Helper()
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure,
			&leapmuxv1.GetBranchDeletionStatusRequest{OperationId: operation}, w)
		require.Empty(t, w.rejections())
		return decodeResponse(t, w, &leapmuxv1.GetBranchDeletionStatusResponse{})
	}
	require.Contains(t, dispatcher.Methods(), leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure)
	assert.Nil(t, lookup().Outcome)
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	hold := sync.OnceFunc(func() {
		close(entered)
		<-resume
	})
	svc.beforeGitIndexLockFn = func(string) { hold() }
	inbound, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchWithContext(dispatcher, inbound, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, request, newTestWriter())
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("the Worker refused the first deletion before locking")
	}
	disconnect()
	assert.True(t, lookup().GetPending())
	other := newTestWriter()
	dispatchAs(dispatcher, userid.MustNew("other-owner"), leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure,
		&leapmuxv1.GetBranchDeletionStatusRequest{OperationId: operation}, other)
	require.Len(t, other.rejections(), 1)
	assert.EqualValues(t, codes.PermissionDenied, other.rejections()[0].code)
	duplicate := func() {
		t.Helper()
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, request, w)
		require.Len(t, w.rejections(), 1)
		assert.EqualValues(t, codes.AlreadyExists, w.rejections()[0].code)
	}
	duplicate()
	release()
	<-done
	require.NotNil(t, lookup().GetResult())
	assert.Equal(t, "keep", lookup().GetResult().CheckedOutBranch)
	assert.Equal(t, tip, lookup().GetResult().DeletedCommit, "a lost reply still reports the commit")
	run(t, repo, "git", "branch", "main")
	duplicate()
	assert.NotEmpty(t, run(t, repo, "git", "branch", "--list", "main"))
	clock.Advance(5 * time.Minute).MustWait(t.Context())
	assert.Nil(t, lookup().Outcome)
}

func TestBranchDeletionReportsPartialAndRefusedOutcomes(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "branch", "keep")
	run(t, repo, "git", "worktree", "add", "--force", filepath.Join(t.TempDir(), "holder"), "main")
	_, dispatcher, _ := setupTestService(t)
	for _, target := range []string{"missing", "keep"} {
		request := &leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: "main", SwitchToBranch: target, OperationId: id.Generate()}
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure, request, w)
		if target == "missing" {
			require.Len(t, w.rejections(), 1)
		} else {
			require.Empty(t, w.rejections())
			result := decodeResponse(t, w, &leapmuxv1.DeleteBranchResponse{})
			assert.Equal(t, "keep", result.CheckedOutBranch)
			assert.Contains(t, result.DeletionError, "git branch -D main")
			assert.Empty(t, result.DeletedCommit)
		}
		require.Contains(t, dispatcher.Methods(), leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure)
		status := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetBranchDeletionStatusProcedure,
			&leapmuxv1.GetBranchDeletionStatusRequest{OperationId: request.OperationId}, status)
		observed := decodeResponse(t, status, &leapmuxv1.GetBranchDeletionStatusResponse{})
		if target == "missing" {
			assert.Contains(t, observed.GetRefusal(), "missing")
		} else {
			assert.Equal(t, "keep", observed.GetResult().GetCheckedOutBranch())
			assert.Contains(t, observed.GetResult().GetDeletionError(), "git branch -D main")
		}
	}
}

func TestDeleteBranch_RequiresReviewedCheckoutAndTip(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"commit", "switch", "empty tip", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			run(t, repo, "git", "branch", "keep")
			run(t, repo, "git", "branch", "other")
			_, dispatcher, writer := setupTestService(t)
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
				&leapmuxv1.InspectBranchDeletionRequest{Path: repo, PrepareWorktreeRemoval: true}, writer)
			require.Empty(t, writer.rejections())
			require.Len(t, writer.responsesSnapshot(), 1)
			var review leapmuxv1.InspectBranchDeletionResponse
			require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &review))
			assert.Equal(t, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/main")), review.ReviewedTip)
			switch change {
			case "commit":
				run(t, repo, "git", "commit", "--allow-empty", "-m", "new work")
			case "switch":
				run(t, repo, "git", "switch", "other")
			case "empty tip":
				review.ReviewedTip = ""
			}
			before := run(t, repo, "git", "symbolic-ref", "HEAD")
			refs := run(t, repo, "git", "show-ref")
			result := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure,
				&leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: review.BranchName, SwitchToBranch: "keep", ReviewedTip: &review.ReviewedTip}, result)
			if change == "unchanged" {
				require.Empty(t, result.rejections())
				assert.Equal(t, "keep", defaultBranchOf(t, repo))
				assert.Empty(t, run(t, repo, "git", "branch", "--list", "main"))
				return
			}
			require.Len(t, result.rejections(), 1)
			assert.EqualValues(t, codes.FailedPrecondition, result.rejections()[0].code)
			assert.Equal(t, before, run(t, repo, "git", "symbolic-ref", "HEAD"))
			assert.Equal(t, refs, run(t, repo, "git", "show-ref"))
		})
	}
}

func TestDeleteBranch_RechecksTipAfterCheckout(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "branch", "keep")
	run(t, repo, "git", "commit", "--allow-empty", "-m", "reviewed")
	tip := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	hooks := t.TempDir()
	run(t, repo, "git", "config", "core.hooksPath", hooks)
	testutil.WriteExecutable(t, filepath.Join(hooks, "post-checkout"), "#!/bin/sh\ngit update-ref refs/heads/main refs/heads/keep\n")
	_, dispatcher, writer := setupTestService(t)
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceDeleteBranchProcedure,
		&leapmuxv1.DeleteBranchRequest{Path: repo, BranchToDelete: "main", SwitchToBranch: "keep", ReviewedTip: &tip, Force: true}, writer)
	require.Empty(t, writer.rejections())
	result := decodeResponse(t, writer, &leapmuxv1.DeleteBranchResponse{})
	assert.Contains(t, result.DeletionError, "checkout succeeded")
	assert.Equal(t, "keep", result.CheckedOutBranch)
	assert.Equal(t, "keep", defaultBranchOf(t, repo))
	assert.Equal(t, run(t, repo, "git", "rev-parse", "refs/heads/keep"), run(t, repo, "git", "rev-parse", "refs/heads/main"))
}

func TestInspectReviewedBranchDeletionKeepsUnbornPrimary(t *testing.T) {
	t.Parallel()
	repo := testutil.NewEmptyGitRepo(t)
	run(t, repo, "git", "fetch", initRepo(t), "HEAD:refs/remotes/origin/main")

	_, dispatcher, writer := setupTestService(t)
	dispatchWithContext(dispatcher, creationOutcomeContext(t), leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
		&leapmuxv1.InspectBranchDeletionRequest{Path: repo, PrepareWorktreeRemoval: true}, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	var response leapmuxv1.InspectBranchDeletionResponse
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))
	assert.Equal(t, "main", response.BranchName)
	assert.False(t, response.IsWorktree)
	assertBranchInventory(t, response.Branches, nil, []string{"origin/main"})
	assert.Equal(t, "refs/heads/main", strings.TrimSpace(run(t, repo, "git", "symbolic-ref", "HEAD")))
}

func TestInspectReviewedBranchDeletionRefusesDetachedPrimary(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	a := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	label := a[:7]
	run(t, repo, "git", "checkout", "-b", label)
	run(t, repo, "git", "commit", "--allow-empty", "-m", "B")
	b := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	run(t, repo, "git", "checkout", "--detach", a)

	_, dispatcher, _ := setupTestService(t)
	inspect := func(review bool) *testResponseWriter {
		writer := newTestWriter()
		dispatchWithContext(dispatcher, creationOutcomeContext(t), leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
			&leapmuxv1.InspectBranchDeletionRequest{Path: repo, PrepareWorktreeRemoval: review}, writer)
		return writer
	}
	writer := inspect(true)
	assert.Empty(t, writer.responsesSnapshot())
	if failures := writer.rejections(); assert.Len(t, failures, 1) {
		assert.EqualValues(t, codes.FailedPrecondition, failures[0].code)
		assert.Contains(t, failures[0].message, "HEAD is detached")
	}
	assert.Empty(t, run(t, repo, "git", "branch", "--show-current"))
	assert.Equal(t, a, strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD")))
	assert.Equal(t, b, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/"+label)))

	for _, review := range []bool{false, true} {
		if review {
			run(t, repo, "git", "checkout", label)
		}
		writer := inspect(review)
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responsesSnapshot(), 1)
		var response leapmuxv1.InspectBranchDeletionResponse
		require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))
		if review {
			assert.Equal(t, label, response.BranchName)
			assert.Empty(t, response.DetachedHeadCommit)
		} else {
			assert.Empty(t, response.BranchName)
			assert.Equal(t, a, response.DetachedHeadCommit)
		}
		assertBranchInventory(t, response.Branches, []string{label, "main"}, nil)
	}
}

func TestIsStandardMainWorktreeConfig(t *testing.T) {
	t.Parallel()
	writeRepo := func(t *testing.T, config string) string {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config"), []byte(config), 0o600))
		return dir
	}

	assert.True(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\trepositoryformatversion = 0\n\tbare = false\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\tbare = true\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\tbare = false\n\tworktree = /tmp/other\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\tbare = false\n[include]\n\tpath = extra\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\tbare = false\n[includeIf \"gitdir:/tmp/\"]\n\tpath = extra\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core] bare = false\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\trepositoryformatversion = 0\n")))
	assert.False(t, isStandardMainWorktreeConfig(writeRepo(t, "[core]\n\tbare = false \\\n\tworktree = /x\n")))
}

// A supplied discovery already produced the snapshot from the authoritative
// branch and path. A hint beside that discovery must not start a second
// snapshot.
func TestInspectBranchDeletionWithDiscoveryIgnoresTheHint(t *testing.T) {
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	live := strings.TrimSpace(run(t, repo, "git", "branch", "--show-current"))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("dirty\n"), 0o600))
	ctx := t.Context()
	info, err := queryGitPathInfo(ctx, repo)
	require.NoError(t, err)

	// Trace2 appends to one file per process. Set it after the fixture, so the
	// trace holds only the commands of the call below.
	trace := filepath.Join(t.TempDir(), "trace.json")
	t.Setenv("GIT_TRACE2_EVENT", trace)

	response, err := svc.inspectBranchDeletionWithPathInfo(ctx, repo, info)
	require.NoError(t, err)

	assert.Equal(t, 1, countGitTraceStarts(t, trace, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=all"),
		"a snapshot taken from the discovery must run status once")
	assert.Equal(t, live, response.GetBranchName(), "the stale hint must not determine the branch")
	assert.True(t, response.GetGitState().GetHasUncommittedChanges(), "the dirty file must reach the dialog")
}

// A reviewed deletion of a clean linked checkout reports the live branch, the
// canonical checkout, its Git state, no branch picker, and the selection that
// one later removal can consume.
func TestReviewedLinkedCheckoutInspectionReportsTheLiveCheckout(t *testing.T) {
	t.Parallel()
	_, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
	require.NoError(t, gitutil.Run(ctx, repo, "add", "tracked.txt"))
	require.NoError(t, gitutil.Run(ctx, repo, "commit", "-m", "Add a tracked file"))
	worktree := filepath.Join(t.TempDir(), "linked")
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "linked-choice", worktree))

	writer := newTestWriter()
	dispatchWithContext(dispatcher, creationOutcomeContext(t), leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
		&leapmuxv1.InspectBranchDeletionRequest{Path: worktree, PrepareWorktreeRemoval: true}, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	var response leapmuxv1.InspectBranchDeletionResponse
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))

	require.True(t, response.GetIsWorktree())
	assert.Equal(t, "linked-choice", response.GetBranchName())
	assert.Equal(t, pathutil.Canonicalize(worktree), response.GetWorktreePath())
	assert.NotNil(t, response.GetGitState())
	assert.False(t, response.GetGitState().GetHasUncommittedChanges(), "a clean checkout must not read as dirty")
	assert.Empty(t, response.GetBranches(), "the worktree dialog renders no branch picker")
	assert.NotEmpty(t, response.GetRemovalSelectionId())
}

func TestGitReadResponsesKeepDiscoveryDiagnostics(t *testing.T) {
	t.Parallel()
	_, dispatcher, _ := setupTestService(t)
	broken := initRepo(t)
	require.NoError(t, os.Remove(filepath.Join(broken, ".git", "HEAD")))
	for _, test := range []struct {
		label, dir, diagnostic string
		discovery              leapmuxv1.GitCheckoutDiscovery
	}{
		{"missing HEAD", broken, "not a git repository", leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_INDETERMINATE},
		{"administrative directory", filepath.Join(initRepo(t), ".git"), "this operation must be run in a work tree", leapmuxv1.GitCheckoutDiscovery_GIT_CHECKOUT_DISCOVERY_NO_WORKTREE},
	} {
		t.Run(test.label, func(t *testing.T) {
			infoWriter := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: test.dir}, infoWriter)
			assert.Empty(t, infoWriter.errors)
			if assert.Len(t, infoWriter.responses, 1) {
				var response leapmuxv1.GetGitInfoResponse
				require.NoError(t, proto.Unmarshal(infoWriter.responses[0].GetPayload(), &response))
				assert.False(t, response.GetIsGitRepo())
				assert.Contains(t, response.GetErrorHint(), test.diagnostic)
				assert.Equal(t, test.discovery, response.GetCheckoutDiscovery())
			}

			filesWriter := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{Path: test.dir}, filesWriter)
			assert.Empty(t, filesWriter.errors)
			if assert.Len(t, filesWriter.responses, 1) {
				var response leapmuxv1.GetGitFileStatusResponse
				require.NoError(t, proto.Unmarshal(filesWriter.responses[0].GetPayload(), &response))
				assert.Nil(t, response.GetStatus())
				assert.Contains(t, response.GetErrorHint(), test.diagnostic)
			}
		})
	}
}

func TestInspectCloseReportsTrackedAncestorWithMissingGitMetadata(t *testing.T) {
	t.Parallel()
	for _, enclosing := range []bool{false, true} {
		t.Run(fmt.Sprint(enclosing), func(t *testing.T) {
			svc, dispatcher, _ := setupTestService(t)
			repo := initRepo(t)
			parent := t.TempDir()
			if enclosing {
				parent = repo
			}
			checkout := filepath.Join(parent, "linked")
			run(t, repo, "git", "worktree", "add", "-b", "linked", checkout)
			trackedID, err := svc.ensureTrackedWorktree(t.Context(), checkout)
			require.NoError(t, err)
			dir := filepath.Join(checkout, "nested")
			require.NoError(t, os.Mkdir(dir, 0o700))
			tab := agentTabIdent("nested-agent")
			createAgentForPath(t, svc, tab.GetTabId(), dir)
			svc.registerTabForWorktree(trackedID, tab.GetTabType(), tab.GetTabId())
			require.NoError(t, os.Remove(filepath.Join(checkout, ".git")))

			single, err := svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
			require.NoError(t, err)
			assert.False(t, single.GetShouldPrompt())
			assert.NotEmpty(t, single.GetErrorHint())
			batch := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{tab})
			require.Len(t, batch.GetItems(), 1)
			assert.False(t, batch.GetItems()[0].GetShouldPrompt())
			assert.Contains(t, batch.GetItems()[0].GetErrorHint(), "the tracked worktree has no readable Git metadata")

			// A repository created inside the old worktree has its own Git state.
			require.NoError(t, os.Rename(filepath.Join(initRepo(t), ".git"), filepath.Join(dir, ".git")))
			info, err := queryGitPathInfo(t.Context(), dir)
			require.NoError(t, err)
			assert.Equal(t, pathutil.Canonicalize(dir), info.TopLevel)
			single, err = svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
			require.NoError(t, err)
			assert.Empty(t, single.GetErrorHint())
		})
	}
}

func TestInspectCloseReportsTrackedWorktreeThroughPathAlias(t *testing.T) {
	t.Parallel()
	for _, aliasName := range []string{"CAFÉ", "Cafe\u0301"} {
		t.Run(aliasName, func(t *testing.T) {
			svc, dispatcher, _ := setupTestService(t)
			repo := initRepo(t)
			checkout := filepath.Join(t.TempDir(), "Café")
			run(t, repo, "git", "worktree", "add", "-b", "alias", checkout)
			alias := filepath.Join(filepath.Dir(checkout), aliasName)
			info, err := os.Stat(alias)
			if errors.Is(err, os.ErrNotExist) {
				t.Skip("the filesystem does not support this alternate path spelling")
			}
			require.NoError(t, err)
			original, err := os.Stat(checkout)
			require.NoError(t, err)
			require.True(t, os.SameFile(original, info))
			trackedID, err := svc.ensureTrackedWorktree(t.Context(), checkout)
			require.NoError(t, err)
			tab := agentTabIdent("agent-path-alias")
			createAgentForPath(t, svc, tab.GetTabId(), alias)
			svc.registerTabForWorktree(trackedID, tab.GetTabType(), tab.GetTabId())
			require.NoError(t, os.WriteFile(filepath.Join(checkout, "dirty.txt"), nil, 0o600))

			single, err := svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
			require.NoError(t, err)
			assert.True(t, single.GetShouldPrompt())
			assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE, single.GetTarget())
			require.NoError(t, os.Remove(filepath.Join(checkout, ".git")))

			single, err = svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
			require.NoError(t, err)
			assert.NotEmpty(t, single.GetErrorHint())
			batch := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{tab})
			require.Len(t, batch.GetItems(), 1)
			assert.Contains(t, batch.GetItems()[0].GetErrorHint(), "the tracked worktree has no readable Git metadata")
		})
	}
}

func TestInspectCloseReportsTrackedAncestorForAnUnlinkedFileTab(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	_, checkout, _ := setupLastTabOnWorktree(t, svc, "file-working-directory")
	dir := filepath.Join(checkout, "nested")
	require.NoError(t, os.Mkdir(dir, 0o700))
	file := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "outside-file"}
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: "user-1", TabID: tab.GetTabId(), Payload: fileTabPayload(file, dir),
	}))
	_, err := svc.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{
		TabType: tab.GetTabType(), TabID: tab.GetTabId(), UserID: "user-1",
	})
	require.ErrorIs(t, err, sql.ErrNoRows, "the file is stored outside the worktree")
	require.NoError(t, os.Remove(filepath.Join(checkout, ".git")))

	single, err := svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
	require.NoError(t, err)
	assert.NotEmpty(t, single.GetErrorHint())
	batch := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{tab})
	require.Len(t, batch.GetItems(), 1)
	assert.Contains(t, batch.GetItems()[0].GetErrorHint(), "the tracked worktree has no readable Git metadata")
}

func TestInspectCloseReportsDamagedRepository(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	tab := agentTabIdent("agent-damaged-repo")
	createAgentForPath(t, svc, tab.GetTabId(), repo)
	require.NoError(t, os.Remove(filepath.Join(repo, ".git", "HEAD")))

	_, err := queryGitPathInfo(t.Context(), repo)
	require.Error(t, err)
	assert.NotErrorIs(t, err, errNotGitRepo)

	single, err := svc.inspectLastTabClose(t.Context(), tab.GetTabType(), tab.GetTabId(), "user-1")
	require.NoError(t, err)
	assert.False(t, single.GetShouldPrompt())
	assert.NotEmpty(t, single.GetErrorHint())

	batch := inspectTabsCloseViaRPC(t, dispatcher, []*leapmuxv1.TabIdent{tab})
	require.Len(t, batch.GetItems(), 1)
	assert.False(t, batch.GetItems()[0].GetShouldPrompt())
	assert.Contains(t, batch.GetItems()[0].GetErrorHint(), "not a git repository")
}

func TestCommitComparisonAdvisorySerializesMultibyteDiagnostic(t *testing.T) {
	t.Parallel()
	hint := commitComparisonAdvisory(errors.New(strings.Repeat("x", 158) + "é!"))
	response := &leapmuxv1.InspectTabsCloseResponse{
		Checkouts: []*leapmuxv1.TabCloseCheckoutReview{{ErrorHint: hint}},
	}
	_, err := proto.Marshal(response)
	require.NoError(t, err)
	_, detail, found := strings.Cut(hint, ": ")
	require.True(t, found)
	assert.LessOrEqual(t, len(detail), maxDegradedHintDetail)
	assert.True(t, strings.HasSuffix(detail, "…"))
}

// Regression guard for the partial-snapshot fix: when the DIFF half of the
// snapshot succeeds but the PUSH half fails (here: a malformed
// refs/remotes/origin/main ref makes `git show-ref` exit 128 while
// `git status`/`git diff` still work), the close must NOT degrade — the
// uncommitted-work signal is intact and should still drive the prompt.
// Before the fix, gatherBranchSnapshot failed the whole errgroup on either
// error, so a flaky origin discarded a successful diff and the user lost the
// uncommitted-work warning along with the unpushed count.
//
// Splitter: branch.main.{remote,merge} set + a malformed
// refs/remotes/origin/main ref → `git show-ref refs/remotes/origin/main`
// exits 128 (HasRefs propagates a real error) while HEAD is valid so diff
// and porcelain status succeed.
func TestInspectLastTabClose_PushOnlyFailureKeepsDiffDrivenPrompt(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	// Configure an upstream so pushStatusForPath reaches the HasRefs probe.
	run(t, repoDir, "git", "config", "branch.main.remote", "origin")
	run(t, repoDir, "git", "config", "branch.main.merge", "refs/heads/main")
	run(t, repoDir, "git", "remote", "add", "origin", "https://example.com/repo.git")
	// A malformed origin ref: show-ref exits 128 ("bad ref ... (0000...)"),
	// which HasRefs propagates as an error. HEAD is still valid, so diff
	// and porcelain status succeed — isolating the failure to push status.
	require.NoError(t, os.MkdirAll(filepath.Join(repoDir, ".git", "refs", "remotes", "origin"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(repoDir, ".git", "refs", "remotes", "origin", "main"),
		[]byte("0000000000000000000000000000000000000000\n"), 0o644))
	// Dirty the tree so a successful diff drives shouldPrompt=true — proving
	// the diff result was kept rather than discarded with the push failure.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-push-broken", repoDir)

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-push-broken", "")
	require.NoError(t, err, "a push-only snapshot failure must not block the close")
	assert.True(t, resp.GetShouldPrompt(),
		"diff succeeded (dirty tree) — must still prompt despite the push-status failure")
	assert.NotEmpty(t, resp.GetGitState().GetDiffUntracked(),
		"diff stats must be populated from the successful diff half")
	assert.Empty(t, resp.GetErrorHint(),
		"a push-only failure keeps the diff signal — the close is not degraded, no hint")
}

// Regression guard for the ctx-cancellation fast-exit: when the caller's ctx
// is already cancelled by the time the close path reaches the snapshot, the
// inspect must degrade to a no-prompt response with a hint instead of paying
// for two git forks (diff + push) that are guaranteed to fail on the same
// ctx. Before the fix, resolveWorktreeBranchName / loadTabGitContext swallowed
// the ctx error and let the snapshot fork anyway.
func TestInspectLastTabClose_CancelledCtxDegradesWithoutSnapshot(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	// Dirty the tree so a successful snapshot WOULD prompt — proving the
	// ctx fast-exit fired before the snapshot ran (otherwise shouldPrompt
	// would be true from the dirty tree).
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-cancelled", repoDir)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately before the call

	resp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-cancelled", "")
	require.NoError(t, err, "a cancelled ctx must not block the close")
	assert.False(t, resp.GetShouldPrompt(),
		"cancelled ctx must degrade to no-prompt, not run the snapshot and prompt")
	assert.Nil(t, resp.GetGitState(), "cancelled ctx must short-circuit before the snapshot populates git_state")
	assert.NotEmpty(t, resp.GetErrorHint(),
		"cancelled-ctx degraded close must surface an error_hint so the user knows the check was skipped")
}

// FILE close with WorktreeAction.REMOVE on the last tab must remove
// the worktree from disk via closeTabCommon, mirroring the AGENT /
// TERMINAL last-close pipeline. Regression guard for the original bug
// where a FILE tab being the last tab on a worktree silently skipped
// the worktree cleanup.
func TestCloseTabCommon_FileLastTabRemoveWorktree(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.TabPayloads = NewTabPayloadStore(svc.Queries, nil, &svc.worktreeLifecycle, svc.DisplayName)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "file-only-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "file-only-branch", wtDir)
	openPath := filepath.Join(wtDir, "open.txt")
	require.NoError(t, os.WriteFile(openPath, []byte("open\n"), 0o644))
	run(t, wtDir, "git", "add", "open.txt")
	run(t, wtDir, "git", "commit", "-m", "Add open.txt")
	// The tag holds the commit, so the removal loses nothing.
	run(t, wtDir, "git", "tag", "holder")

	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)

	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-only-tab",
		Payload: fileTabPayload(openPath, ""),
	}))

	count, err := svc.Queries.CountWorktreeTabs(context.Background(), wtID)
	require.NoError(t, err)
	require.Equal(t, int64(1), count, "FILE tab must be the only tab on the worktree")

	result := svc.closeTabCommon(
		leapmuxv1.TabType_TAB_TYPE_FILE,
		"file-only-tab",
		"user-1",
		worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE},
		func() {},
		func() (bool, error) {
			err := svc.TabPayloads.RevokeRow(context.Background(), "user-1", "file-only-tab")
			return err == nil, err
		},
		nil,
	)
	require.Equal(t, "", result.GetFailureMessage(), "REMOVE on last FILE tab must succeed; got: %s / %s", result.GetFailureMessage(), result.GetFailureDetail())

	// The worktree DB row is soft-deleted (deleted_at set), so the
	// path-based lookup that filters on deleted_at IS NULL returns
	// ErrNoRows. Using GetWorktreeByID would still return the
	// tombstone row.
	_, err = svc.Queries.GetWorktreeByPath(context.Background(), pathutil.Canonicalize(wtDir))
	assert.ErrorIs(t, err, sql.ErrNoRows, "worktree DB row must be soft-deleted after REMOVE (err=%v)", err)
	// And so is the worktree directory.
	_, statErr := os.Stat(wtDir)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "worktree directory must be removed from disk (err=%v)", statErr)
	// The worktree_tabs row is also gone — symmetric to the AGENT/
	// TERMINAL last-close path.
	remaining, err := svc.Queries.CountWorktreeTabs(context.Background(), wtID)
	require.NoError(t, err)
	assert.Equal(t, int64(0), remaining, "worktree_tabs row must be dropped by closeTabCommon")
}

// A file tab whose path is outside any tracked worktree must register
// successfully but leave worktree_tabs untouched — there is nothing to
// link to, and a stray INSERT would later block the orphan-row clean up.
func TestTabPayloadStore_RegisterOutsideWorktreeSkipsLink(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	svc.TabPayloads = NewTabPayloadStore(svc.Queries, nil, &svc.worktreeLifecycle, svc.DisplayName)

	loosePath := filepath.Join(t.TempDir(), "loose.txt")
	require.NoError(t, os.WriteFile(loosePath, []byte("loose\n"), 0o644))

	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "loose-file",
		Payload: fileTabPayload(loosePath, ""),
	}))

	wt, err := svc.Queries.GetWorktreeForTab(context.Background(), db.GetWorktreeForTabParams{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE,
		TabID:   "loose-file",
		UserID:  "user-1",
	})
	assert.ErrorIs(t, err, sql.ErrNoRows,
		"file tab outside any worktree must not create a worktree_tabs row (got wt=%+v, err=%v)", wt, err)
}

// The worktree a file tab holds open is the one the FILE physically sits in,
// not the one its inherited working dir names.
//
// A file tab carries two different git facts and they are allowed to disagree.
// working_dir is the tab's IDENTITY -- which branch group it renders in, which
// branch a push targets -- inherited from the tab it was opened from. This link
// is a REF-COUNT on a directory that can be DELETED: it is what stops
// `git worktree remove` from rm-rf'ing a tree with an editor still mounted in
// it. Only physical containment can answer that second question, and keying it
// on working_dir loses exactly the case that matters -- a file opened from an
// agent in the main checkout INTO a linked worktree, which is then unlinked and
// reclaimable while it is on screen.
func TestTabPayloadStore_LinksWorktreeContainingTheFile(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "link-by-dir-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "link-by-dir", wtDir)
	wtID, err := svc.ensureTrackedWorktree(ctx, wtDir)
	require.NoError(t, err)

	// The file lives in the WORKTREE; the tab it was opened from lives in the
	// main checkout. That is the hazardous direction: nothing else ref-counts
	// the worktree on this tab's behalf.
	wtPath := filepath.Join(wtDir, "inside.txt")
	require.NoError(t, os.WriteFile(wtPath, []byte("inside\n"), 0o644))
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-cross",
		Payload: fileTabPayload(wtPath, repoDir),
	}))

	wt, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE,
		TabID:   "file-cross",
		UserID:  "user-1",
	})
	require.NoError(t, err, "the tab must ref-count the worktree its file is inside")
	assert.Equal(t, wtID, wt.ID)

	// ...and the identity half is untouched: the tab still answers branch
	// questions from the dir it was opened in, so the two facts stay separable.
	loc, err := svc.TabPayloads.Get(ctx, "user-1", "file-cross")
	require.NoError(t, err)
	assert.Equal(t, repoDir, loc.WorkingDir, "working_dir stays the originating tab's")
}

// The mirror of the above for the backfill path, which links file tabs that
// were already open when a worktree became tracked. It pre-filters lexically
// before probing git, and that filter has to read the same thing the link does
// -- filtering on working_dir would skip exactly the tabs the probe would link.
func TestTabPayloadStore_BackfillLinksWorktreeContainingTheFile(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "backfill-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "backfill-branch", wtDir)

	// Registered BEFORE the worktree is tracked, so Register's own link
	// attempt finds no row and leaves the tab unbound.
	wtPath := filepath.Join(wtDir, "inside.txt")
	require.NoError(t, os.WriteFile(wtPath, []byte("inside\n"), 0o644))
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-backfill",
		Payload: fileTabPayload(wtPath, repoDir),
	}))
	_, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "file-backfill", UserID: "user-1",
	})
	require.ErrorIs(t, err, sql.ErrNoRows, "control: untracked worktree leaves the tab unlinked")

	wtID, err := svc.ensureTrackedWorktree(ctx, wtDir)
	require.NoError(t, err)
	tracked, err := svc.Queries.GetWorktreeByID(ctx, wtID)
	require.NoError(t, err)
	svc.backfillWorktreeLinks(ctx, tracked)

	wt, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "file-backfill", UserID: "user-1",
	})
	require.NoError(t, err, "backfill must link the tab whose file is under the new worktree")
	assert.Equal(t, wtID, wt.ID)
}

// A relative file_path is refused rather than normalized: the worker's CWD is
// the only base available here and it is never the client's, so `filepath.Dir`
// would store "." and every git question about the tab -- the worktree link,
// getTabWorkingDir, the branch-sibling scan -- would be answered by `git -C .`
// in whatever repo the worker process happens to sit in.
func TestTabPayloadStore_RefusesRelativeFilePath(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	err := svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-rel",
		Payload: fileTabPayload("notes.txt", ""),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be absolute")

	_, getErr := svc.TabPayloads.Get(ctx, "user-1", "file-rel")
	require.ErrorIs(t, getErr, ErrTabPayloadNotFound, "a refused register must persist nothing")
}

// A `~/...` working dir is expanded at the write point, the same normalizer
// agents.working_dir and terminals.working_dir go through. Stored literally it
// is a dir `git -C` cannot resolve, which puts the tab back in the degraded
// "not readable as a git repository" close this column exists to eliminate.
func TestTabPayloadStore_ExpandsTildeWorkingDir(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	home, err := os.UserHomeDir()
	require.NoError(t, err)
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   "file-tilde",
		Payload: fileTabPayload(filepath.Join(home, "proj", "a.go"), "~/proj"),
	}))

	loc, err := svc.TabPayloads.Get(ctx, "user-1", "file-tilde")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, "proj"), loc.GetWorkingDir())
}

// Fast path: a non-worktree tab with other non-worktree tabs on the
// same branch must not prompt, and must not pay for diff/push.
func TestInspectLastTabClose_BranchMultiTabFastPath(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	// Dirty the branch — the slow path would set hasUncommittedChanges=true.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-branch-mt-1", repoDir)
	createAgentForPath(t, svc, "agent-branch-mt-2", repoDir)

	// A real owner, unlike the worktree-fast-path tests above: this one reaches
	// the branch-sibling scan, whose FILE branch is owner-scoped and refuses to run
	// blind rather than silently reporting "no siblings" (see
	// hasOtherNonWorktreeTabOnBranch). Production always has one here.
	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-mt-1", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt())
	assert.Nil(t, resp.GetGitState(), "fast path skips diff/push snapshot")
}

// Exercises the parallel scan's terminal-side hit in
// hasOtherNonWorktreeTabOnBranch: closing an AGENT but a TERMINAL on
// the same branch keeps the branch alive. The other existing fast-path
// test only has matches on the agents side, so this guards against a
// regression where the terminals goroutine silently stops running.
func TestInspectLastTabClose_BranchTerminalKeepsBranchAlive(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	createAgentForPath(t, svc, "agent-branch-cross-1", repoDir)
	createTerminalForPath(t, svc, "term-branch-cross-1", repoDir)

	// A real owner, not "": the sibling scan refuses a blank one outright, and
	// inspectLastTabClose swallows that error and falls through to the
	// snapshot -- which on this clean fixture yields the very NONE/no-prompt
	// the assertions below check, so a blank owner would make them vacuous.
	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-branch-cross-1", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget(),
		"sibling terminal on the same branch must keep the close routing on the fast path")
	assert.False(t, resp.GetShouldPrompt())
}

// The cross-table cache amortizes rev-parse calls in
// hasOtherNonWorktreeTabOnBranch. After parallelizing the agents and
// terminals scans, the cache map is shared across goroutines under a
// mutex. This test exercises that — two agents and two terminals all
// in the same repo — and asserts the function still returns true once.
func TestInspectLastTabClose_ManyTabsParallelScans(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	createAgentForPath(t, svc, "agent-mix-1", repoDir)
	createAgentForPath(t, svc, "agent-mix-2", repoDir)
	createAgentForPath(t, svc, "agent-mix-3", repoDir)
	createTerminalForPath(t, svc, "term-mix-1", repoDir)
	createTerminalForPath(t, svc, "term-mix-2", repoDir)

	// A real owner, for the reason spelled out in the sibling-terminal test
	// above: a blank one short-circuits the scan this test exists to exercise.
	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-mix-1", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.False(t, resp.GetShouldPrompt(),
		"any sibling tab on the same branch (agent or terminal) must keep the close on the fast path")
}

// TestIsDirty pins the boolean-only contract of the shared dirty-tree
// probe: false on a clean tree, true on a tracked-but-modified file,
// true on a stray untracked file. The probe is shared by GetGitWorkingTreeState
// and dirtyTreeForPush; both paths depend on this exact predicate.
func TestIsDirty(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	ctx := context.Background()

	dirty, err := isDirty(ctx, repoDir)
	require.NoError(t, err)
	assert.False(t, dirty, "fresh repo with only the empty init commit must be clean")

	// Untracked file -> dirty.
	stray := filepath.Join(repoDir, "stray.txt")
	require.NoError(t, os.WriteFile(stray, []byte("hello\n"), 0o644))
	dirty, err = isDirty(ctx, repoDir)
	require.NoError(t, err)
	assert.True(t, dirty, "untracked file must surface as dirty")

	// Track and commit, then modify -> dirty again.
	run(t, repoDir, "git", "add", "stray.txt")
	run(t, repoDir, "git", "commit", "-m", "track")
	dirty, err = isDirty(ctx, repoDir)
	require.NoError(t, err)
	assert.False(t, dirty, "freshly-committed file must leave the tree clean")
	require.NoError(t, os.WriteFile(stray, []byte("modified\n"), 0o644))
	dirty, err = isDirty(ctx, repoDir)
	require.NoError(t, err)
	assert.True(t, dirty, "modification to a tracked file must surface as dirty")
}

// TestIsDirty_NonRepoErrors guards the error path: the helper bubbles
// the git failure up rather than silently returning false, so callers
// can distinguish "definitely clean" from "couldn't probe".
func TestIsDirty_NonRepoErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dirty, err := isDirty(context.Background(), dir)
	require.Error(t, err, "non-repo path must error, not return false")
	assert.False(t, dirty)
}

func TestPushBranch_CreatesWIPCommitAndPushes(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-dirty.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "push-dirty")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature init")
	run(t, repoDir, "git", "push", "-u", "origin", "push-dirty")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("content\n"), 0o644))
	createAgentForPath(t, svc, "agent-push-dirty", repoDir)

	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	msg, err := gitutil.Output(context.Background(), repoDir, "log", "-1", "--pretty=%s")
	require.NoError(t, err)
	assert.Equal(t, "WIP", strings.TrimSpace(msg))

	remoteHead := run(t, bareDir, "git", "rev-parse", "refs/heads/push-dirty")
	localHead, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(localHead), strings.TrimSpace(remoteHead))
}

// TestPushBranch_ReProbesDirtyTreeIgnoringHint pins the new dirty-tree
// contract: the worker ALWAYS probes the working tree before deciding
// whether to roll a WIP commit, ignoring any HasUncommittedChanges hint.
// An earlier revision trusted the snapshot's hint, but the inspect→push
// interval allows external file mutations to drift from the snapshot —
// either silently skipping a real WIP commit (clean hint, now dirty) or
// creating an empty WIP commit (dirty hint, now clean).
func TestPushBranch_ReProbesDirtyTreeIgnoringHint(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-reprobe.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "push-reprobe")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature init")
	run(t, repoDir, "git", "push", "-u", "origin", "push-reprobe")
	// A dirty file written AFTER the snapshot the dialog cached but
	// BEFORE the user clicked Push — the stale-hint scenario the
	// regression targets.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))
	createAgentForPath(t, svc, "agent-push-reprobe", repoDir)

	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	// Latest commit is the WIP that the re-probe correctly swept up.
	// pushBranch always probes dirtyTreeForPush rather than trusting a
	// caller-supplied hint, so a dirty tree always rolls up into a WIP
	// commit regardless of what any sibling actor might have snapshotted
	// earlier.
	msg, err := gitutil.Output(context.Background(), repoDir, "log", "-1", "--pretty=%s")
	require.NoError(t, err)
	assert.Equal(t, wipCommitMessage, strings.TrimSpace(msg),
		"stale hint=clean must NOT skip the WIP commit when the tree is actually dirty")
}

// TestPushBranch_StaleDirtyHintOnCleanTreeDoesNotCreateEmptyCommit is
// the inverse of the above: hint=dirty on an actually-clean tree must
// not synthesize an empty WIP commit. The re-probe sees the clean tree
// and skips the WIP step regardless of what the hint claimed.
func TestPushBranch_StaleDirtyHintOnCleanTreeDoesNotCreateEmptyCommit(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-stale-dirty.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "push-stale-dirty")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature init")
	run(t, repoDir, "git", "push", "-u", "origin", "push-stale-dirty")
	createAgentForPath(t, svc, "agent-stale-dirty", repoDir)

	// Tree is genuinely clean (no dirty.txt). pushBranch must skip the
	// add/commit step because dirtyTreeForPush sees a clean tree —
	// regardless of any stale "dirty" snapshot the dialog might have
	// captured before the user committed externally.
	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	// HEAD must still be `feature init` — no WIP commit was synthesized.
	msg, err := gitutil.Output(context.Background(), repoDir, "log", "-1", "--pretty=%s")
	require.NoError(t, err)
	assert.Equal(t, "feature init", strings.TrimSpace(msg),
		"stale hint=dirty must NOT create an empty WIP commit on a clean tree")
}

// TestPushBranch_NoUpstreamSetsUpstreamArg verifies that pushing a new
// local branch with no upstream adds `-u origin <branch>` to the push
// args. The push configuration read discovers UpstreamExists=false
// from `git config branch.<X>.{remote,merge}`; without this branch in
// pushBranch the new branch has no upstream configuration.
func TestPushBranch_NoUpstreamSetsUpstreamArg(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-noup.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	// New local branch with no upstream. The configuration read checks
	// `git config branch.<X>.{remote,merge}`, observes the missing keys,
	// returns UpstreamExists=false, and pushBranch appends -u origin
	// <branch> on that signal.
	run(t, repoDir, "git", "checkout", "-b", "push-noup")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature init")
	createAgentForPath(t, svc, "agent-push-noup", repoDir)
	for _, key := range []string{"branch.push-noup.remote", "branch.push-noup.merge"} {
		_, err := gitutil.Output(t.Context(), repoDir, "config", "--get", key)
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 1, exitErr.ExitCode())
	}

	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	assert.Equal(t, "origin", strings.TrimSpace(run(t, repoDir, "git", "config", "branch.push-noup.remote")))
	assert.Equal(t, "refs/heads/push-noup", strings.TrimSpace(run(t, repoDir, "git", "config", "branch.push-noup.merge")))
	assert.Equal(t, "origin/push-noup", strings.TrimSpace(run(t, repoDir, "git", "rev-parse", "--symbolic-full-name", "--abbrev-ref", "push-noup@{upstream}")))
	// The remote branch must contain the pushed commit too.
	remoteHead := run(t, bareDir, "git", "rev-parse", "refs/heads/push-noup")
	localHead, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(localHead), strings.TrimSpace(remoteHead))
}

// The last-tab dialog offers Push from whichever tab is being closed, so a
// file tab that is the last one on a dirty worktree gets a Push button --
// which failed with `unsupported tab type` for as long as pushBranch could not
// resolve a working dir for FILE. Same root cause as the bogus close warning,
// different RPC.
func TestPushBranch_FromFileTab(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-file-tab.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "push-from-file")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature init")
	createFileTabForPath(t, svc, "user-1", "file-push", repoDir, "open.txt")

	require.NoError(t, svc.pushBranch(context.Background(), repoDir))

	// The untracked file the tab has open rolled into the WIP commit, and the
	// branch reached the remote -- so the push resolved this repo, not some
	// directory derived elsewhere.
	msg, err := gitutil.Output(context.Background(), repoDir, "log", "-1", "--pretty=%s")
	require.NoError(t, err)
	assert.Equal(t, wipCommitMessage, strings.TrimSpace(msg))
	remoteHead := run(t, bareDir, "git", "rev-parse", "refs/heads/push-from-file")
	localHead, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(localHead), strings.TrimSpace(remoteHead))
}

// A push aimed at a file tab nobody registered has no working dir to push
// PushBranch names a DIRECTORY, so the authorization it used to get implicitly
// from "you can only name a tab id you have" is now an explicit check: the dir
// must be the working dir of an OPEN tab this caller owns. Without it a
// client-supplied path would host `git add -A` + commit + push in any
// repository on the worker.
func TestUserOwnsLiveTabInDir(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	other := initRepo(t)
	owner, ok := userid.New("user-a")
	require.True(t, ok)

	// No tab anywhere yet.
	owns, err := svc.userOwnsLiveTabInDir(context.Background(), owner, repoDir)
	require.NoError(t, err)
	assert.False(t, owns, "a dir with no open tab is not pushable")

	createFileTabForPath(t, svc, "user-a", "file-owned", repoDir, "open.txt")
	owns, err = svc.userOwnsLiveTabInDir(context.Background(), owner, repoDir)
	require.NoError(t, err)
	assert.True(t, owns)

	// A dir the caller has no tab in stays refused even though it is a
	// perfectly good repo -- that is the whole point.
	owns, err = svc.userOwnsLiveTabInDir(context.Background(), owner, other)
	require.NoError(t, err)
	assert.False(t, owns, "another repo on the same worker is not pushable")

	// Another user's file tab is not this caller's: worker_tab_payloads is keyed
	// (user_id, tab_id), and a file tab id is unique only within a client.
	stranger, ok := userid.New("user-b")
	require.True(t, ok)
	owns, err = svc.userOwnsLiveTabInDir(context.Background(), stranger, repoDir)
	require.NoError(t, err)
	assert.False(t, owns, "a dir only another user has a tab in is not pushable")
}

func TestPushBranch_NoOriginPreservesHeadAndIndex(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "no-origin")
	file := filepath.Join(repoDir, "changes.txt")
	require.NoError(t, os.WriteFile(file, []byte("staged\n"), 0o600))
	run(t, repoDir, "git", "add", "changes.txt")
	require.NoError(t, os.WriteFile(file, []byte("staged and unstaged\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "untracked.txt"), []byte("untracked\n"), 0o600))
	head := run(t, repoDir, "git", "rev-parse", "HEAD")
	index := run(t, repoDir, "git", "ls-files", "--stage")
	status := run(t, repoDir, "git", "status", "--porcelain")

	require.ErrorContains(t, svc.pushBranch(t.Context(), repoDir), "remote origin does not exist")
	assert.Equal(t, head, run(t, repoDir, "git", "rev-parse", "HEAD"))
	assert.Equal(t, index, run(t, repoDir, "git", "ls-files", "--stage"))
	assert.Equal(t, status, run(t, repoDir, "git", "status", "--porcelain"))
}

func assertBranchInventory(t *testing.T, branches []*leapmuxv1.GitBranchEntry, locals, remotes []string) {
	t.Helper()
	require.Len(t, branches, len(locals)+len(remotes))
	for i, name := range slices.Concat(locals, remotes) {
		assert.Equal(t, name, branches[i].Name, "entry %d", i)
		assert.Equal(t, i >= len(locals), branches[i].IsRemote, "entry %d (%s)", i, name)
	}
}

// Keep real branches ending in HEAD while excluding remote default pointers.
func TestListGitBranches_LocalAndRemote(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "list-remote.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	seedDir := initRepo(t)
	run(t, seedDir, "git", "remote", "add", "origin", bareDir)
	run(t, seedDir, "git", "push", "-u", "origin", "HEAD")
	run(t, seedDir, "git", "checkout", "-b", "remote-only")
	run(t, seedDir, "git", "commit", "--allow-empty", "-m", "remote-only")
	run(t, seedDir, "git", "push", "-u", "origin", "remote-only")

	run(t, seedDir, "git", "push", "origin", "HEAD:refs/heads/feature/HEAD")

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	// Track all remote branches so origin/remote-only is fetched (default
	// remote config from `git remote add` already does refs/heads/*).
	run(t, repoDir, "git", "fetch", "origin", "refs/heads/*:refs/remotes/origin/*")
	run(t, repoDir, "git", "branch", "feature/HEAD")
	run(t, repoDir, "git", "branch", "main-local-copy")
	for _, pointer := range []string{"origin/HEAD", "group/origin/HEAD"} {
		run(t, repoDir, "git", "symbolic-ref", "refs/remotes/"+pointer, "refs/remotes/origin/main")
	}
	run(t, repoDir, "git", "update-ref", "refs/remotes/standalone", "HEAD")
	run(t, repoDir, "git", "update-ref", "refs/remotes/other/HEAD", "HEAD")

	branches, err := listGitBranches(t.Context(), repoDir)
	require.NoError(t, err)
	assertBranchInventory(t, branches, []string{"feature/HEAD", "main", "main-local-copy"},
		[]string{"origin/feature/HEAD", "origin/main", "origin/remote-only"})
}

func TestListRepositoryBranches_EnumerationFailure(t *testing.T) {
	t.Parallel()
	repository := gitutil.Repository{GitDir: t.TempDir()}
	branches, err := listRepositoryBranches(t.Context(), repository)
	require.Error(t, err)
	assert.Nil(t, branches)
}

func TestListGitBranches_InspectionParity(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "branch", "feature/auth")
	run(t, repo, "git", "branch", "origin/feature/auth")
	run(t, repo, "git", "update-ref", "refs/remotes/origin/feature/auth", "HEAD")
	run(t, repo, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	svc, dispatcher, writer := setupTestService(t)
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceListGitBranchesProcedure, &leapmuxv1.ListGitBranchesRequest{Path: repo}, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	var listed leapmuxv1.ListGitBranchesResponse
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &listed))
	change, err := svc.inspectBranchChange(t.Context(), repo)
	require.NoError(t, err)
	deletion, err := svc.inspectBranchDeletion(t.Context(), repo)
	require.NoError(t, err)

	assert.Equal(t, "main", listed.CurrentBranch)
	assert.Equal(t, "main", listed.AttachedBranch)
	assert.Equal(t, "main", change.CurrentBranch)
	assert.Equal(t, "main", change.AttachedBranch)
	assert.Equal(t, "main", deletion.BranchName)
	for route, branches := range map[string][]*leapmuxv1.GitBranchEntry{
		"list": listed.Branches, "change": change.Branches, "delete": deletion.Branches,
	} {
		t.Run(route, func(t *testing.T) {
			assertBranchInventory(t, branches, []string{"feature/auth", "main", "origin/feature/auth"},
				[]string{"origin/feature/auth", "origin/main"})
		})
	}
}

// TestListGitBranches_DetachedHead is a sanity check: the function only
// reports the actual branches, never HEAD itself. A detached HEAD must
// not synthesize a phantom entry.
func TestListGitBranches_DetachedHead(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "first")
	sha := strings.TrimSpace(captureRunOutput(t, repoDir, "git", "rev-parse", "HEAD"))
	run(t, repoDir, "git", "checkout", "--detach", sha)

	branches, err := listGitBranches(context.Background(), repoDir)
	require.NoError(t, err)
	for _, b := range branches {
		assert.NotEqual(t, "HEAD", b.Name)
		assert.NotEqual(t, sha, b.Name)
	}
}

// TestListGitBranches_NestedRefName preserves slash-containing branch
// names (e.g. "feature/foo"). The for-each-ref output uses full ref
// paths, so a sloppy splitter could mis-extract these. Git itself
// forbids ref-and-namespace conflicts (refs/heads/foo blocking
// refs/heads/foo/bar), so we use two disjoint slash-bearing names.
func TestListGitBranches_NestedRefName(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "feature/foo")
	run(t, repoDir, "git", "branch", "bugfix/bar/baz")

	branches, err := listGitBranches(context.Background(), repoDir)
	require.NoError(t, err)
	var names []string
	for _, b := range branches {
		if !b.IsRemote {
			names = append(names, b.Name)
		}
	}
	assert.Contains(t, names, "feature/foo")
	assert.Contains(t, names, "bugfix/bar/baz")
}

func defaultBranchOf(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(captureRunOutput(t, dir, "git", "rev-parse", "--abbrev-ref", "HEAD"))
}

// captureRunOutput runs a command and returns its stdout for inspection.
func captureRunOutput(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err, "command failed: %s %v", name, args)
	return string(out)
}

func TestInspectBranchDeletion_NonWorktreeClean(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.False(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetWorktreePath())
	assert.False(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Equal(t, int32(0), resp.GetGitState().GetComparison().GetAheadCount())
	assert.NotEmpty(t, resp.GetBranchName())
	// The non-worktree path returns the picker list inline so the dialog
	// can render without a second list-branches RPC. The list includes
	// the current branch — filtering is the client's responsibility.
	assert.NotEmpty(t, resp.GetBranches(), "non-worktree response should carry the picker list")
}

func TestInspectBranchDeletion_NonWorktreeBranchesIncludesCurrent(t *testing.T) {
	t.Parallel()

	// The branches field is the worker's authoritative list; the dialog
	// filters out the doomed branch client-side. Pin that the worker
	// does NOT pre-filter — a future refactor that drops the current
	// branch server-side would silently break the "switch from main to
	// main" disambiguation flow.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "f1")

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	names := make([]string, 0, len(resp.GetBranches()))
	for _, b := range resp.GetBranches() {
		names = append(names, b.GetName())
	}
	assert.Contains(t, names, "feature", "current branch must appear in response.branches; the dialog filters it")
	// Default `main`/`master` branch from initRepo also lands in the list.
	assert.GreaterOrEqual(t, len(names), 2)
}

// --- inspectWorktreeRemoval (the removal preflight) --------------------
//
// DeleteBranchDialog hands the removal off and closes, and `control tab close`
// tombstones and returns, so this probe is the LAST point at which either can
// refuse. Every case below pins one half of that contract: a blocked reason
// where git would refuse, and an EMPTY one everywhere else -- a false block
// refuses a removal the user can actually have.

func TestInspectWorktreeRemoval_LinkedWorktreeIsRemovable(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "removable-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "removable-branch", wtDir)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Empty(t, resp.GetBlockedReason(), "an ordinary linked worktree must not be blocked")
}

func TestInspectWorktreeRemoval_LockedWorktreeIsBlocked(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "locked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "locked-branch", wtDir)
	// A lock is what `git worktree remove --force` refuses -- the single
	// --force removeWorktreeFromDisk passes does NOT override it -- so this is
	// the case the preflight exists for.
	run(t, repoDir, "git", "worktree", "lock", wtDir)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Contains(t, resp.GetBlockedReason(), "locked")

	// And the refusal is real: prove git actually rejects the removal the
	// preflight predicted, so this test cannot pass on a reason we invented.
	assert.Error(t, gitutil.Run(context.Background(), repoDir, "worktree", "remove", "--force", wtDir),
		"git must refuse a locked worktree, which is what makes the block correct")
}

func TestInspectWorktreeRemoval_LockReasonIsCarried(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "locked-reason-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "locked-reason-branch", wtDir)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "pinned by the release script", wtDir)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Contains(t, resp.GetBlockedReason(), "pinned by the release script",
		"the user's own lock reason is the actionable half of the message")
}

func TestInspectWorktreeRemoval_MainWorkingTreeIsBlocked(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), repoDir)
	require.NoError(t, err)
	assert.Contains(t, resp.GetBlockedReason(), "main working tree")
}

// A directory the user already removed by hand is NOT blocked: git still lists
// the worktree, and `git worktree remove` on an unlocked one succeeds. Blocking
// here would strand the tabs on a directory that is not there.
func TestInspectWorktreeRemoval_MissingDirectoryIsRemovable(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "vanished-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "vanished-branch", wtDir)
	_, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(wtDir))

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Empty(t, resp.GetBlockedReason(), "an already-deleted directory removes cleanly")

	// And the verdict is real: git accepts the removal the preflight predicted.
	assert.NoError(t, gitutil.Run(context.Background(), repoDir, "worktree", "remove", "--force", wtDir))
}

// The case the whole missing-directory branch exists for. A LOCKED worktree
// stays locked after the user deletes its directory by hand -- `git worktree
// list` reads the admin directory, not the working tree -- and `git worktree
// remove` keeps refusing it. A preflight that answered from the absent
// directory alone reported it removable, the removal then failed, and the close
// told the user "Worktree removed" over a worktree git still held.
func TestInspectWorktreeRemoval_MissingButLockedDirectoryIsBlocked(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "vanished-locked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "vanished-locked", wtDir)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held by the release script", wtDir)
	_, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(wtDir))

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Contains(t, resp.GetBlockedReason(), "held by the release script")

	// The refusal is git's, not one this test invented.
	assert.Error(t, gitutil.Run(context.Background(), repoDir, "worktree", "remove", "--force", wtDir),
		"git must refuse a locked worktree whether or not its directory is still there")
}

// A path the worker cannot place in any repository is an ERROR, never a block.
// A block states a property of the repository, and the worker has not found one
// to state anything about. Both callers fail open on an error and let the close
// report the real outcome, which is what every close did before the preflight
// existed -- whereas a false block refuses a removal in the one dialog that
// would otherwise have gone through.
func TestInspectWorktreeRemoval_NonRepoDirectoryErrorsRatherThanBlocks(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	dir := t.TempDir()

	resp, err := svc.inspectWorktreeRemoval(context.Background(), dir)
	require.Error(t, err, "a path in no known repository must surface as an error")
	assert.Nil(t, resp, "an error carries no verdict; a caller must not read a reason off it")
}

// The same asymmetry for a probe that fails against a HEALTHY worktree. A
// cancelled ctx is the reachable case: queryGitPathInfo answers it with a ctx
// error, and reporting that as a verdict would fabricate a block against a
// worktree the user can remove.
func TestInspectWorktreeRemoval_CancelledProbeErrorsRatherThanBlocks(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "cancelled-probe-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "cancelled-probe", wtDir)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	resp, err := svc.inspectWorktreeRemoval(ctx, wtDir)
	require.Error(t, err, "a cancelled probe must surface as an error")
	assert.Nil(t, resp, "an error carries no verdict; a caller must not read a reason off it")
	// The error must stay in the ctx domain. Reported as errNotGitRepo it would
	// read as "this is not a working tree", which is the false statement the
	// asymmetry above exists to prevent. Both assertions can fail: the first
	// against a wrapper that swallows the cause, the second against the
	// mis-classification itself.
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, errNotGitRepo)
}

// A worktree of a BARE repository. `--git-common-dir` is then the bare
// directory itself, so RepoRoot -- its PARENT -- is an ordinary directory that
// holds no repository, and a listing run there dies with "not a git
// repository". The user saw that error in the dialog banner and could never
// delete the branch. The listing runs in the worktree instead, which is a
// directory the probe already proved is inside the repository.
func TestInspectWorktreeRemoval_WorktreeOfABareRepoIsRemovable(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedDir := initRepo(t)
	base := t.TempDir()
	bareDir := filepath.Join(base, "origin.git")
	run(t, base, "git", "clone", "--bare", seedDir, bareDir)
	testutil.PinGitTestConfig(t, bareDir)
	wtDir := filepath.Join(base, "bare-wt")
	run(t, bareDir, "git", "worktree", "add", "-b", "bare-branch", wtDir)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Empty(t, resp.GetBlockedReason(), "a linked worktree of a bare repository is removable")
	run(t, bareDir, "git", "worktree", "remove", "--force", wtDir)
}

// The `<repo>/.bare` + `<repo>/<branch>` layout. Its admin path holds no
// `.git/worktrees` segment, so the rev-parse heuristic reports the linked
// worktree as NOT a worktree -- and the old preflight answered "This is the
// repository's main working tree" about a directory that is not, and refused a
// removal git accepts. `git worktree list` names the main tree itself, so the
// verdict now comes from the listing rather than from the path shape.
func TestInspectWorktreeRemoval_DotBareLayoutWorktreeIsRemovable(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	seedDir := initRepo(t)
	base := t.TempDir()
	bareDir := filepath.Join(base, ".bare")
	run(t, base, "git", "clone", "--bare", seedDir, bareDir)
	testutil.PinGitTestConfig(t, bareDir)
	wtDir := filepath.Join(base, "feature")
	run(t, bareDir, "git", "worktree", "add", "-b", "dot-bare-branch", wtDir)

	resp, err := svc.inspectWorktreeRemoval(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Empty(t, resp.GetBlockedReason(),
		"a linked worktree must not be reported as the repository's main working tree")
	run(t, bareDir, "git", "worktree", "remove", "--force", wtDir)
}

// A worktree the user moved with `mv` instead of `git worktree move`. git
// matches a removal argument against the paths it RECORDED, so it refuses the
// recorded path with "is not a working tree" -- a refusal the close cannot
// change, which is what makes it a block. The old code logged a warning and
// answered "removable", so the tabs were destroyed and the removal then failed
// with nothing left to report it.
func TestInspectWorktreeRemoval_UnlistedPathIsBlocked(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	base := t.TempDir()
	wtDir := filepath.Join(base, "moved-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "moved-branch", wtDir)
	movedTo := filepath.Join(base, "moved-wt-elsewhere")
	require.NoError(t, os.Rename(wtDir, movedTo))

	// Probed at its NEW path: git holds no record of it there.
	resp, err := svc.inspectWorktreeRemoval(context.Background(), movedTo)
	require.NoError(t, err)
	assert.Contains(t, resp.GetBlockedReason(), "no longer lists this directory")

	assert.Error(t, gitutil.Run(context.Background(), repoDir, "worktree", "remove", "--force", movedTo),
		"git must refuse a path it never recorded, which is what makes the block correct")
}

// worktreeRemovalBlockedReason accepts an already-resolved rev-parse so a
// caller that holds one does not fork the identical probe again -- which is
// what inspectLastTabClose and inspectBranchDeletion both do. Nothing else
// pins that the parameter is HONOURED rather than politely ignored, so this
// hands it the info for a DIFFERENT worktree: the verdict must follow the info
// it was given, not the path.
func TestWorktreeRemovalBlockedReason_UsesTheSuppliedPathInfo(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	base := t.TempDir()
	locked := filepath.Join(base, "supplied-info-locked")
	plain := filepath.Join(base, "supplied-info-plain")
	run(t, repoDir, "git", "worktree", "add", "-b", "supplied-info-locked", locked)
	run(t, repoDir, "git", "worktree", "add", "-b", "supplied-info-plain", plain)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held by the supplied info", locked)

	lockedInfo, err := queryGitPathInfo(context.Background(), locked)
	require.NoError(t, err)

	// The path says "plain", the info says "locked". A re-probe would answer
	// for the path and come back empty.
	reason, err := svc.worktreeRemovalBlockedReason(context.Background(), plain, lockedInfo)
	require.NoError(t, err)
	assert.Contains(t, reason, "held by the supplied info",
		"the caller's resolved info must be used; re-probing the path would answer for the wrong worktree")

	// And the control: with no info, the same path answers for itself.
	reason, err = svc.worktreeRemovalBlockedReason(context.Background(), plain, nil)
	require.NoError(t, err)
	assert.Empty(t, reason)
}

// The RPC wiring, which the direct calls above do not exercise: the handler
// must unmarshal its own request type, sanitize the path, and hand the verdict
// back on the wire. Both `control tab close` and the Delete branch dialog reach
// the preflight only through this registration.
func TestInspectWorktreeRemovalRPC_AnswersForALinkedWorktree(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "rpc-removable-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "rpc-removable", wtDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{Path: wtDir}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Empty(t, resp.GetBlockedReason())
}

func TestInspectWorktreeRemovalRPC_ReportsALock(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "rpc-locked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "rpc-locked", wtDir)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held by the operator", wtDir)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{Path: wtDir}, w)
	require.Empty(t, w.errors, "a refusal is a verdict, not an RPC failure")
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.Contains(t, resp.GetBlockedReason(), "held by the operator")
}

// The handler must reject an empty path before it can run git in its own
// working directory.
func TestInspectWorktreeRemovalRPC_RejectsAnEmptyPath(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{Path: ""}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codePermissionDenied, w.errors[0].code)
	assert.Empty(t, w.responses)
}

// listGitWorktrees is the ONE parser both `ListGitWorktrees` and the preflight
// read, so the lock fields it produces are pinned directly. `git worktree lock`
// with no --reason writes the bare word, which a prefix-only match misses.
func TestListGitWorktrees_ReportsLockState(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	bare := filepath.Join(t.TempDir(), "bare-lock-wt")
	reasoned := filepath.Join(t.TempDir(), "reasoned-lock-wt")
	unlocked := filepath.Join(t.TempDir(), "unlocked-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "bare-lock", bare)
	run(t, repoDir, "git", "worktree", "add", "-b", "reasoned-lock", reasoned)
	run(t, repoDir, "git", "worktree", "add", "-b", "no-lock", unlocked)
	run(t, repoDir, "git", "worktree", "lock", bare)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held for review", reasoned)

	entries, err := listGitWorktrees(context.Background(), repoDir)
	require.NoError(t, err)

	bareEntry, err := worktreeEntryFor(entries, bare)
	require.NoError(t, err)
	require.NotNil(t, bareEntry, "the locked worktree must still be listed")
	assert.True(t, bareEntry.GetLocked())
	assert.Empty(t, bareEntry.GetLockReason(), "a lock with no --reason carries no reason text")

	reasonedEntry, err := worktreeEntryFor(entries, reasoned)
	require.NoError(t, err)
	require.NotNil(t, reasonedEntry)
	assert.True(t, reasonedEntry.GetLocked())
	assert.Equal(t, "held for review", reasonedEntry.GetLockReason())

	unlockedEntry, err := worktreeEntryFor(entries, unlocked)
	require.NoError(t, err)
	require.NotNil(t, unlockedEntry)
	assert.False(t, unlockedEntry.GetLocked())
	assert.Empty(t, unlockedEntry.GetLockReason())

	mainEntry, err := worktreeEntryFor(entries, repoDir)
	require.NoError(t, err)
	require.NotNil(t, mainEntry, "worktreeEntryFor must match across the /var -> /private/var symlink")
	assert.True(t, mainEntry.GetIsMain())
	assert.False(t, mainEntry.GetLocked())
}

// git writes a lock reason through its own quoting: it wraps the value in
// double quotes, and escapes it, when it holds a quote, a backslash, or a byte
// outside ASCII. The reason is rendered straight to the user in three places,
// so an un-decoded value shows the escapes instead of the words the user typed.
func TestListGitWorktrees_DecodesAQuotedLockReason(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	base := t.TempDir()
	accented := filepath.Join(base, "accented-lock-wt")
	backslash := filepath.Join(base, "backslash-lock-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "accented-lock", accented)
	run(t, repoDir, "git", "worktree", "add", "-b", "backslash-lock", backslash)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "réservé pour la revue", accented)
	run(t, repoDir, "git", "worktree", "lock", "--reason", `held by C:\build\agent`, backslash)

	// The premise: git really does quote these. Without this the test could
	// pass against a parser that decodes nothing.
	raw, err := gitutil.Output(context.Background(), repoDir, "worktree", "list", "--porcelain")
	require.NoError(t, err)
	require.Contains(t, raw, `locked "`, "git must quote a reason holding non-ASCII or a backslash")

	entries, err := listGitWorktrees(context.Background(), repoDir)
	require.NoError(t, err)

	accentedEntry, err := worktreeEntryFor(entries, accented)
	require.NoError(t, err)
	require.NotNil(t, accentedEntry)
	assert.Equal(t, "réservé pour la revue", accentedEntry.GetLockReason())

	backslashEntry, err := worktreeEntryFor(entries, backslash)
	require.NoError(t, err)
	require.NotNil(t, backslashEntry)
	assert.Equal(t, `held by C:\build\agent`, backslashEntry.GetLockReason())
}

// git prints the porcelain worktree path unquoted, so a directory whose name
// ends in a space arrives with that space intact. A parser that trims the line
// first drops it and names a directory that does not exist -- and every later
// path compare then misses the entry, which turns a locked worktree into a
// removable one.
//
// Skip on platforms that refuse the fixture: Windows strips trailing spaces
// from path components, so `git worktree add` cannot create the directory at
// all there.
func TestListGitWorktrees_KeepsATrailingSpaceInAPath(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "trailing-space-wt ")
	if err := exec.Command("git", "-C", repoDir, "worktree", "add", "-b", "trailing-space", wtDir).Run(); err != nil {
		t.Skipf("platform refused a trailing-space worktree path: %v", err)
	}
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held", wtDir)

	entries, err := listGitWorktrees(context.Background(), repoDir)
	require.NoError(t, err)

	entry, err := worktreeEntryFor(entries, wtDir)
	require.NoError(t, err)
	require.NotNil(t, entry, "the entry must match the path git was given, space and all")
	assert.True(t, strings.HasSuffix(entry.GetPath(), " "), "the trailing space belongs to the path")
	assert.True(t, entry.GetLocked())
}

// TestWorktreeRemoveArgs_PinsThePreflightsAssumption ties the removal command
// to the policy derived from it. worktreeRemovalBlockedReason states that a
// lock refuses the removal, and that is true of ONE --force only: a second
// --force overrides the lock. Nothing else links the two files, so this test is
// the link -- change the argv and it fails until the policy moves with it.
func TestWorktreeRemoveArgs_PinsThePreflightsAssumption(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "argv-pin-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "argv-pin", wtDir)
	run(t, repoDir, "git", "worktree", "lock", wtDir)

	safeArgs := worktreeRemoveArgs(wtDir, false)
	assert.Equal(t, []string{"worktree", "remove", wtDir}, safeArgs,
		"non-forced removal passes zero --force flags")

	args := worktreeRemoveArgs(wtDir, true)
	assert.Equal(t, []string{"worktree", "remove", "--force", wtDir}, args,
		"forced removal passes exactly one --force flag")

	// git's own behaviour, not a restatement of the line above: the argv the
	// production path builds is refused, and the two-force form is not.
	assert.Error(t, gitutil.Run(context.Background(), repoDir, safeArgs...),
		"non-forced removal must refuse a locked worktree")
	assert.Error(t, gitutil.Run(context.Background(), repoDir, args...),
		"one --force must keep refusing a locked worktree, or the lock block is wrong")
	assert.NoError(t, gitutil.Run(context.Background(), repoDir, "worktree", "remove", "--force", "--force", wtDir),
		"two --force overrides the lock, which is what the preflight must never assume")
}

func TestInspectLastTabClose_SubmoduleAndFilterSafety(t *testing.T) {
	t.Parallel()

	t.Run("initialized submodule with clean filter reports force reasons without executing filter", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo, source := initRepo(t), initRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("tracked.txt filter=marker\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("tracked\n"), 0o600))
		run(t, source, "git", "add", ".gitattributes", "tracked.txt")
		run(t, source, "git", "commit", "-m", "Add filtered file")
		testutil.StageLocalSubmodule(t, repo, source, "vendor/lib")
		run(t, repo, "git", "commit", "-m", "Add submodule")

		wtDir := filepath.Join(t.TempDir(), "last-tab-sub-filter")
		run(t, repo, "git", "worktree", "add", "-b", "last-tab-sub-filter", wtDir)
		testutil.CheckoutLocalSubmodule(t, wtDir, "vendor/lib")
		subDir := filepath.Join(wtDir, "vendor/lib")
		filter, marker := gitProgramMarker(t, "clean", "cat")
		run(t, subDir, "git", "config", "filter.marker.clean", filter)
		require.NoError(t, os.Chtimes(filepath.Join(subDir, "tracked.txt"), time.Unix(1, 0), time.Unix(1, 0)))

		wtID, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		createAgentForPath(t, svc, "agent-sub-filter", wtDir)
		svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-sub-filter")

		resp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-sub-filter", "")
		require.NoError(t, err)
		assert.True(t, resp.GetShouldPrompt())
		assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
		assert.Contains(t, strings.Join(resp.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(), "; "), `Initialized submodule "vendor/lib"`)
		assert.NoFileExists(t, marker)
	})

	t.Run("uninitialized submodule carries no blocked or force reasons", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")

		wtDir := filepath.Join(t.TempDir(), "last-tab-uninit-sub")
		run(t, repo, "git", "worktree", "add", "-b", "last-tab-uninit-sub", wtDir)
		wtID, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		createAgentForPath(t, svc, "agent-uninit-last-tab", wtDir)
		svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-uninit-last-tab")

		resp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-uninit-last-tab", "")
		require.NoError(t, err)
		assert.True(t, resp.GetShouldPrompt())
		assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
		assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
	})

	t.Run("non-worktree local Git filter never executes and surfaces ErrorHint", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("tracked.txt filter=marker\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
		run(t, repo, "git", "add", ".gitattributes", "tracked.txt")
		run(t, repo, "git", "commit", "-m", "Add filtered file")
		filter, marker := gitProgramMarker(t, "clean", "cat")
		run(t, repo, "git", "config", "filter.marker.clean", filter)
		require.NoError(t, os.Chtimes(filepath.Join(repo, "tracked.txt"), time.Unix(1, 0), time.Unix(1, 0)))

		createAgentForPath(t, svc, "agent-main-filter", repo)
		lastResp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-main-filter", "")
		require.NoError(t, err)
		assert.True(t, lastResp.GetShouldPrompt())
		assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, lastResp.GetTarget())
		assert.Contains(t, lastResp.GetErrorHint(), "local Git filters")
		assert.NoFileExists(t, marker)

		brResp, err := svc.inspectBranchDeletion(ctx, repo)
		require.NoError(t, err)
		assert.False(t, brResp.GetIsWorktree())
		assert.Contains(t, brResp.GetErrorHint(), "local Git filters")
		assert.NoFileExists(t, marker)
	})

	t.Run("non-worktree initialized submodule keeps diff stats without running submodule filter", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo, source := initRepo(t), initRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("tracked.txt filter=marker\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("tracked\n"), 0o600))
		run(t, source, "git", "add", ".gitattributes", "tracked.txt")
		run(t, source, "git", "commit", "-m", "Add filtered file")
		testutil.StageLocalSubmodule(t, repo, source, "vendor/lib")
		run(t, repo, "git", "commit", "-m", "Add submodule")
		subDir := filepath.Join(repo, "vendor/lib")
		filter, marker := gitProgramMarker(t, "clean", "cat")
		run(t, subDir, "git", "config", "filter.marker.clean", filter)
		require.NoError(t, os.Chtimes(filepath.Join(subDir, "tracked.txt"), time.Unix(1, 0), time.Unix(1, 0)))
		require.NoError(t, os.WriteFile(filepath.Join(repo, "super-dirty.txt"), []byte("dirty\n"), 0o600))

		brResp, err := svc.inspectBranchDeletion(ctx, repo)
		require.NoError(t, err)
		assert.False(t, brResp.GetIsWorktree())
		assert.Empty(t, brResp.GetErrorHint())
		assert.True(t, brResp.GetGitState().GetHasUncommittedChanges())
		assert.Equal(t, int32(1), brResp.GetGitState().GetDiffUntracked())
		assert.NoFileExists(t, marker)

		createAgentForPath(t, svc, "agent-main-submod", repo)
		lastResp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-main-submod", "")
		require.NoError(t, err)
		assert.True(t, lastResp.GetShouldPrompt())
		assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH, lastResp.GetTarget())
		assert.Empty(t, lastResp.GetErrorHint())
		assert.True(t, lastResp.GetGitState().GetHasUncommittedChanges())
		assert.Equal(t, int32(1), lastResp.GetGitState().GetDiffUntracked())
		assert.NoFileExists(t, marker)
	})
}

// The Delete branch dialog disables its Delete button from THIS field, before
// the user arms a destructive two-click confirm. The verdict rides on the
// open-time inspect, which already resolved the path info, so it costs one
// `git worktree list` and no second rev-parse.
func TestInspectBranchDeletion_WorktreeCarriesTheRemovalBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-del-locked")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-del-locked", wtDir)
	run(t, repoDir, "git", "worktree", "lock", "--reason", "held by the release script", wtDir)

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	assert.Contains(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason(), "held by the release script")
	assert.Empty(t, resp.GetErrorHint(), "a verdict is not a degraded probe")
}

// The mirror, and the case that matters most: an ordinary worktree must come
// back with an EMPTY reason. A field populated by accident disables the Delete
// button for every worktree branch.
func TestInspectBranchDeletion_UnlockedWorktreeCarriesNoBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "inspect-del-unlocked")
	run(t, repoDir, "git", "worktree", "add", "-b", "inspect-del-unlocked", wtDir)

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
	assert.Empty(t, resp.GetErrorHint())
}

// A NON-worktree delete removes no worktree, so it must carry no verdict -- the
// field would otherwise describe a removal that response never offers, and the
// dialog controls its in-place deletion on the same field.
func TestInspectBranchDeletion_NonWorktreeCarriesNoBlockedReason(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.False(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetWorktreeRemovalVerdict().GetBlockedReason())
}

func TestInspectBranchDeletion_Worktree(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "delete-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "delete-wt-branch", wtDir)

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	expectedPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedPath, resp.GetWorktreePath()))
	assert.Equal(t, "delete-wt-branch", resp.GetBranchName())
	// The worktree path renders no picker, so the worker leaves the
	// branches field empty — saves bytes on every worktree-context open.
	assert.Empty(t, resp.GetBranches(), "worktree response should omit the picker list")
	// Untracked worktrees (no DB row yet) surface worktree_id="" so the
	// dialog can toast a clear "untracked" message instead of promising
	// a removal the coupled tab-close path can't make.
	assert.Empty(t, resp.GetWorktreeId(), "worktree_id is empty when no DB row exists yet")
}

// TestInspectBranchDeletion_WorktreeReturnsTrackedID pins that a
// worktree the worker has previously attached (DB row present) returns
// its row id through the inspect RPC. DeleteBranchDialog uses the
// presence of this id to tell a tracked worktree (closing its tabs with
// REMOVE deletes the dir) from an untracked one, so it can toast
// honestly either way.
func TestInspectBranchDeletion_WorktreeReturnsTrackedID(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "delete-wt-tracked")
	run(t, repoDir, "git", "worktree", "add", "-b", "tracked-branch", wtDir)

	// Track the worktree in the DB so inspect can resolve its id.
	wtID, err := svc.ensureTrackedWorktree(context.Background(), wtDir)
	require.NoError(t, err)
	require.NotEmpty(t, wtID)

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	assert.Equal(t, wtID, resp.GetWorktreeId(),
		"worktree_id from inspect must match ensureTrackedWorktree's stored row")
}

func TestInspectBranchDeletion_WorktreeStripsBranches(t *testing.T) {
	t.Parallel()

	// Both a matching branch-name hint and an absent hint omit the picker.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "delete-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "delete-wt-branch", wtDir)
	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	require.True(t, resp.GetIsWorktree())
	require.Equal(t, "delete-wt-branch", resp.GetBranchName())
	require.Empty(t, resp.GetBranches())
}

func TestInspectBranchDeletion_NonWorktreeAlwaysReturnsBranches(t *testing.T) {
	t.Parallel()

	// Regression: an earlier revision accepted an `isWorktreeHint`
	// boolean and skipped listGitBranches when it was true, but a wrong
	// hint dropped the branches list and the dialog wrongly surfaced
	// "Cannot delete the only branch" on a repo with many branches.
	// The worker now always lists branches concurrently with the path
	// probe; the hint argument has been removed entirely.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	// Add a second branch so a populated Branches list is observable.
	run(t, repoDir, "git", "checkout", "-b", "feature")
	run(t, repoDir, "git", "checkout", "-")

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.False(t, resp.GetIsWorktree())
	assert.NotEmpty(t, resp.GetBranches(), "branches must be populated when probe reports non-worktree")
}

func TestInspectBranchDeletion_UncommittedChanges(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("dirty\n"), 0o644))

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.True(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Equal(t, int32(1), resp.GetGitState().GetDiffUntracked())
}

func TestInspectBranchDeletion_UnpushedCommits(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "unpushed.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "ahead 1")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "ahead 2")

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.True(t, resp.GetGitState().GetCanPush())
	assert.True(t, resp.GetGitState().GetUpstreamExists())
	assert.Equal(t, int32(2), resp.GetGitState().GetComparison().GetAheadCount())
}

func TestInspectBranchDeletion_NotAGitRepo(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	dir := t.TempDir()

	_, err := svc.inspectBranchDeletion(context.Background(), dir)
	require.Error(t, err)
}

// --- inspectBranchChange -------------------------------------------------

func TestInspectBranchChange_NonWorktreeClean(t *testing.T) {
	t.Parallel()

	// Happy path: a clean repo on its default branch. The response bundles
	// path info and the branches list in one RPC.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	resp, err := svc.inspectBranchChange(context.Background(), repoDir)
	require.NoError(t, err)
	assert.False(t, resp.GetIsWorktree())

	assert.NotEmpty(t, resp.GetCurrentBranch())
	// initRepo's default branch is included in the list — the dialog
	// uses the picker to drive Switch / CreateBase, so the worker MUST
	// return at least one ref.
	assert.NotEmpty(t, resp.GetBranches(), "non-worktree response must carry the picker list")
	expectedRoot, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedRoot, resp.GetRepoRoot()))
	assert.True(t, pathutil.SamePath(expectedRoot, resp.GetToplevel()))
}

func TestInspectBranchChange_DirtyTree(t *testing.T) {
	t.Parallel()

	// A dirty working tree does not prevent reading refs and branches.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("d\n"), 0o644))

	resp, err := svc.inspectBranchChange(context.Background(), repoDir)
	require.NoError(t, err)
	assert.NotEmpty(t, resp.GetBranches())
}

func TestInspectBranchChange_Worktree(t *testing.T) {
	t.Parallel()

	// Worktree row: IsWorktree must be true, Toplevel = worktree dir,
	// RepoRoot = main repo dir. The branches list is still populated
	// (the dialog's Switch picker offers branches from the main repo's
	// for-each-ref, which `git -C <worktree>` shares via gitcommondir).
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "change-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "change-wt-branch", wtDir)

	resp, err := svc.inspectBranchChange(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	expectedWtPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedWtPath, resp.GetToplevel()))
	expectedRepoRoot, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedRepoRoot, resp.GetRepoRoot()))
	assert.Equal(t, "change-wt-branch", resp.GetCurrentBranch())
	assert.NotEmpty(t, resp.GetBranches(), "worktree response must still carry branches for the switch picker")
}

func TestInspectBranchChange_NotAGitRepo(t *testing.T) {
	t.Parallel()

	// Path probe failure surfaces a friendly error string mirroring the
	// inspectBranchDeletion contract — the dialog renders it in the
	// shared error banner.
	svc, _, _ := setupTestService(t)
	dir := t.TempDir()

	_, err := svc.inspectBranchChange(context.Background(), dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a git repository")
}

func TestInspectBranchChange_FiresOneRevParse(t *testing.T) {
	t.Parallel()

	// Path info and the branch list remain in the same response.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature")

	resp, err := svc.inspectBranchChange(context.Background(), repoDir)
	require.NoError(t, err)
	assert.Equal(t, "feature", resp.GetCurrentBranch(), "path-info goroutine must populate CurrentBranch")

	assert.NotEmpty(t, resp.GetBranches(), "for-each-ref goroutine must populate Branches")
}

func TestInspectBranchDeletion_LiveProbeOverridesStaleHint(t *testing.T) {
	t.Parallel()

	// The hint is treated as a starting point for the parallel snapshot
	// fetch, but the response's BranchName is always whatever
	// queryGitPathInfo reports for the working dir's actual HEAD. This
	// prevents a stale sidebar row (e.g. an external `git checkout` ran
	// after the row was cached) from making the dialog show the wrong
	// branch label and from poisoning push/upstream/unpushed columns
	// with another branch's git-config readings.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "f1")

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.Equal(t, "feature", resp.GetBranchName(),
		"BranchName must come from the live queryGitPathInfo, not the hint")
	// Worktree disposition still resolves via queryGitPathInfo, so the
	// hint path produces identical isWorktree / worktreePath fields.
	assert.False(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetWorktreePath())
}

func TestInspectBranchDeletion_HintInWorktreeStillReportsWorktreeFields(t *testing.T) {
	t.Parallel()

	// A branch-name hint starts the snapshot without replacing the live path
	// probe. A linked worktree must return its live branch name and path.
	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "delete-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.Equal(t, "wt-branch", resp.GetBranchName())
	assert.True(t, resp.GetIsWorktree())
	expectedPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedPath, resp.GetWorktreePath()))
}

func TestInspectBranchDeletion_HintDoesNotMaskNotAGitRepoError(t *testing.T) {
	t.Parallel()

	// A hint must NOT let the call succeed against a non-git directory —
	// queryGitPathInfo still runs (we need isWorktree), and its failure
	// surfaces the same "not a git repository" error as the no-hint path.
	svc, _, _ := setupTestService(t)
	dir := t.TempDir()

	_, err := svc.inspectBranchDeletion(context.Background(), dir)
	require.Error(t, err)
}

// TestInspectBranchDeletion_HintAndNoHintAgreeOnSameRepo pins behavioural
// parity between the two orchestrations: when the hint matches the
// branch queryGitPathInfo would have derived, every observable field of
// the response must be identical. Catches a regression where the hint
// path could drift from the no-hint path (e.g. statsPath computed
// against the wrong base, missing a worktree-root adjustment).
func TestInspectBranchDeletion_HintAndNoHintAgreeOnSameRepo(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	// Set up enough state that every field can meaningfully differ
	// between the two paths if they accidentally diverged.
	bareDir := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	const branchName = "feature/parity"
	run(t, repoDir, "git", "checkout", "-b", branchName)
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "ahead 1")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("changes\n"), 0o644))

	ctx := context.Background()
	resp, err := svc.inspectBranchDeletion(ctx, repoDir)
	require.NoError(t, err)

	assert.Equal(t, branchName, resp.GetBranchName())
	assert.False(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetWorktreePath())
	gs := resp.GetGitState()
	assert.Equal(t, int32(0), gs.GetDiffAdded())
	assert.Equal(t, int32(0), gs.GetDiffDeleted())
	assert.Equal(t, int32(1), gs.GetDiffUntracked())
	assert.True(t, gs.GetHasUncommittedChanges())
	assert.Equal(t, int32(1), gs.GetComparison().GetAheadCount())
	assert.False(t, gs.GetUpstreamExists())
	assert.False(t, gs.GetRemoteBranchMissing())
	assert.True(t, gs.GetOriginExists())
	assert.True(t, gs.GetCanPush())
	names := make([]string, 0, len(resp.GetBranches()))
	for _, b := range resp.GetBranches() {
		names = append(names, b.GetName())
	}
	assert.Contains(t, names, branchName)
}

func TestCheckoutBranch_Local(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature")
	run(t, repoDir, "git", "checkout", "-")

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "feature"))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature", strings.TrimSpace(branch))
}

func TestCheckoutBranch_RemoteTrackingCreatesLocal(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "remote.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	// Seed the bare remote with a feature branch by pushing from a sibling clone.
	seedDir := initRepo(t)
	run(t, seedDir, "git", "remote", "add", "origin", bareDir)
	run(t, seedDir, "git", "push", "-u", "origin", "HEAD")
	run(t, seedDir, "git", "checkout", "-b", "tracked-feature")
	run(t, seedDir, "git", "commit", "--allow-empty", "-m", "feature")
	run(t, seedDir, "git", "push", "-u", "origin", "tracked-feature")

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "fetch", "origin")

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "origin/tracked-feature"))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "tracked-feature", strings.TrimSpace(branch))
}

// A diff against the moving tip of the base shows the commits that only the base has as
// changes of the branch, in reverse.
func TestGetGitDiff_UsesMergeBaseWhenBaseBranchAdvances(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	commit := func(name string) {
		require.NoError(t, os.WriteFile(filepath.Join(repo, name), []byte(name+"\n"), 0o600))
		run(t, repo, "git", "add", name)
		run(t, repo, "git", "commit", "-m", name)
	}
	commit("shared.txt")
	run(t, repo, "git", "switch", "-c", "feat")
	commit("feature.go")
	run(t, repo, "git", "switch", "main")
	commit("unrelated.txt")
	run(t, repo, "git", "switch", "feat")

	svc, d, _ := setupTestService(t)
	_ = svc
	diff := func(request *leapmuxv1.GetGitDiffRequest) string {
		w := newTestWriter()
		request.Path = repo
		dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure, request, w)
		return decodeResponse(t, w, &leapmuxv1.GetGitDiffResponse{}).GetDiff()
	}
	got := diff(&leapmuxv1.GetGitDiffRequest{BaseRef: "main"})
	assert.Contains(t, got, "feature.go")
	assert.NotContains(t, got, "unrelated.txt")

	got = diff(&leapmuxv1.GetGitDiffRequest{BaseRef: "main", ExactBase: true})
	assert.Contains(t, got, "feature.go")
	assert.Contains(t, got, "unrelated.txt")

	// The index is the other side of a staged diff.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "staged.txt"), []byte("staged\n"), 0o600))
	run(t, repo, "git", "add", "staged.txt")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "shared.txt"), []byte("not staged\n"), 0o600))
	got = diff(&leapmuxv1.GetGitDiffRequest{BaseRef: "main", Staged: true})
	assert.Contains(t, got, "staged.txt")
	assert.Contains(t, got, "feature.go")
	assert.NotContains(t, got, "shared.txt")
	assert.NotContains(t, got, "unrelated.txt")
}

func TestGitCommandsPreserveUnicodeRefs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := initRepo(t)
	const base = "topic\u00a0"
	const branch = "\u2003new\u00a0"
	tip := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	run(t, repo, "git", "branch", base)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "delta"), []byte("new content\n"), 0o600))
	run(t, repo, "git", "add", "delta")
	run(t, repo, "git", "commit", "-m", "advance plain topic")
	run(t, repo, "git", "branch", "topic")

	_, dispatcher, writer := setupTestService(t)
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure,
		&leapmuxv1.GetGitDiffRequest{Path: repo, BaseRef: base}, writer)
	assert.Contains(t, decodeResponse(t, writer, &leapmuxv1.GetGitDiffResponse{}).Diff, "+new content")
	writer = newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitLogProcedure,
		&leapmuxv1.GetGitLogRequest{Path: repo, Ref: base, Limit: 1}, writer)
	commits := decodeResponse(t, writer, &leapmuxv1.GetGitLogResponse{}).Commits
	require.Len(t, commits, 1)
	assert.Equal(t, tip, commits[0].Hash)
	writer = newTestWriter()
	dir := filepath.Join(t.TempDir(), "checkout")
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure,
		&leapmuxv1.CreateGitWorktreeRequest{Path: repo, WorktreePath: dir, Branch: branch, BaseBranch: base}, writer)
	require.Empty(t, writer.rejections())
	assert.Equal(t, "refs/heads/"+branch+"\n", run(t, dir, "git", "symbolic-ref", "HEAD"))
	assert.Equal(t, tip+"\n", run(t, dir, "git", "rev-parse", "HEAD"))

	unique := commitWork(t, dir, 1)
	run(t, repo, "git", "branch", "new")
	loss, err := readCommitLoss(ctx, gitutil.Repository{GitDir: filepath.Join(repo, ".git")}, branch, unique)
	require.NoError(t, err)
	assert.Equal(t, &commitLoss{branch: branch, commits: 1}, loss, "the plain spelling holds none of the commits")
}

func TestBranchMutationPreservesUnicodeWhitespace(t *testing.T) {
	t.Parallel()
	const selected = "topic\u00a0"
	const target = "\u2003keep"
	repo := initRepo(t)
	for _, name := range []string{"topic", "keep", target, selected} {
		run(t, repo, "git", "branch", name)
	}
	require.NoError(t, checkoutBranchInDir(t.Context(), repo, " "+selected+"\t"))
	assert.Equal(t, "refs/heads/"+selected+"\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
	run(t, repo, "git", "switch", selected)
	require.NoError(t, deleteBranchInDir(t.Context(), repo, selected, target))
	assert.Equal(t, "refs/heads/"+target+"\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
	refs, err := gitutil.HasRefs(t.Context(), repo, "refs/heads/topic", "refs/heads/"+selected)
	require.NoError(t, err)
	assert.True(t, refs["refs/heads/topic"])
	assert.False(t, refs["refs/heads/"+selected])
}

func TestDeleteBranch_PreservesFallbackWhitespace(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	const fallback = "keep\u00a0"
	run(t, repo, "git", "branch", fallback)
	require.NoError(t, deleteBranchInDir(t.Context(), repo, "main", ""))
	assert.Equal(t, "refs/heads/"+fallback+"\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
}

func TestCreateBranch_PreservesNewBranchWhitespace(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	const name = "topic\u00a0"
	require.NoError(t, createBranchInDir(t.Context(), repo, name, ""))
	assert.Equal(t, "refs/heads/"+name+"\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
}

func TestMappedCheckoutChoices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		remote, spec, ref, destination string
		extra                          string
	}{
		{"group/origin", "+refs/heads/*:refs/remotes/group/origin/*", "group/origin/topic", "topic", ""},
		{"mirror", "+refs/heads/release/*:refs/remotes/mirror/build/*", "mirror/build/v1", "release/v1", ""},
		{"mirror", "+refs/heads/help:refs/remotes/mirror/--help", "mirror/--help", "help", ""},
		{"mirror", "+refs/heads/*:refs/remotes/mirror/*", "mirror/--help", "", ""},
		{"mirror", "+refs/heads/*:refs/remotes/mirror/*", "gone/topic", "", ""},
		{"mirror", "+refs/heads/*:refs/remotes/mirror/*", "mirror/excluded", "", "^refs/heads/excluded"},
		{"mirror", "+refs/heads/*:refs/remotes/mirror/*", "mirror/ambiguous", "", "+refs/heads/other/*:refs/remotes/mirror/*"},
	} {
		t.Run(tc.ref+"-"+tc.destination, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			ctx := t.Context()
			run(t, repo, "git", "remote", "add", tc.remote, ".")
			key := "remote." + tc.remote + ".fetch"
			run(t, repo, "git", "config", key, tc.spec)
			if tc.extra != "" {
				run(t, repo, "git", "config", "--add", key, tc.extra)
			}
			ref := "refs/remotes/" + tc.ref
			run(t, repo, "git", "update-ref", ref, "HEAD")
			branches, err := listGitBranches(ctx, repo)
			require.NoError(t, err)
			assertBranchInventory(t, branches, []string{"main"}, []string{tc.ref})
			assert.Equal(t, tc.destination, branches[1].GetCheckoutBranch())
			if tc.destination == "" {
				require.Error(t, checkoutBranchInDir(ctx, repo, ref))
				assert.Equal(t, "main", defaultBranchOf(t, repo))
				require.NoError(t, createBranchInDir(ctx, repo, "copy", ref))
				assertNoUpstream(t, repo, "copy")
				return
			}
			choice := ref + ":refs/heads/" + tc.destination
			require.NoError(t, checkoutBranchInDir(ctx, repo, choice))
			assert.Equal(t, "refs/heads/"+tc.destination+"\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
			assert.Equal(t, tc.remote+"\n", run(t, repo, "git", "config", "branch."+tc.destination+".remote"))
		})
	}
}

func TestMappedCheckoutRejectsChangesAndAmbiguousRemotes(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "remote", "add", "one", ".")
	run(t, repo, "git", "remote", "add", "two", ".")
	const ref = "refs/remotes/one/topic"
	run(t, repo, "git", "update-ref", ref, "HEAD")
	const selected = ref + ":refs/heads/topic"
	svc, _, _ := setupTestService(t)
	plan, err := svc.validateGitMode(t.Context(), repo, checkoutBranchSetup(selected))
	require.NoError(t, err)
	run(t, repo, "git", "config", "remote.one.fetch", "+refs/heads/new/*:refs/remotes/one/*")
	_, err = svc.executeGitMode(t.Context(), plan)
	require.Error(t, err)
	require.Error(t, deleteBranchInDir(t.Context(), repo, "main", selected))
	run(t, repo, "git", "config", "remote.two.fetch", "+refs/heads/*:refs/remotes/one/*")
	entries, err := listGitBranches(t.Context(), repo)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Empty(t, entries[1].GetCheckoutBranch())
	require.Error(t, checkoutBranchInDir(t.Context(), repo, ref))
	assert.Equal(t, "main", defaultBranchOf(t, repo))
}

func TestCreationBaseUsesExactRef(t *testing.T) {
	t.Parallel()
	for _, ref := range []string{"refs/heads/origin/topic", "refs/remotes/origin/topic"} {
		t.Run(ref, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			repo := initRepo(t)
			svc, _, _ := setupTestService(t)
			run(t, repo, "git", "tag", "origin/topic")
			run(t, repo, "git", "tag", ref)
			for _, name := range []string{"refs/heads/origin/topic", "refs/remotes/origin/topic"} {
				run(t, repo, "git", "commit", "--allow-empty", "-m", name)
				run(t, repo, "git", "update-ref", name, "HEAD")
			}
			expected, err := exactRefFields(ctx, repo, ref, "%(objectname)")
			require.NoError(t, err)
			require.NotEmpty(t, expected)
			require.NoError(t, createBranchInDir(ctx, repo, "direct", ref))
			assert.Equal(t, expected+"\n", run(t, repo, "git", "rev-parse", "HEAD"))
			assertNoUpstream(t, repo, "direct")
			for _, setup := range []*leapmuxv1.GitSetup{createBranchSetup("branch-copy", ref), createWorktreeSetup("worktree-copy", ref)} {
				plan, err := svc.validateGitMode(ctx, repo, setup)
				require.NoError(t, err)
				start, err := svc.prepareCreationStartup(ctx, plan)
				require.NoError(t, err)
				assert.Equal(t, expected, start.ExpectedCommit)
				result, err := svc.executeGitMode(ctx, start.Plan)
				require.NoError(t, err)
				assert.Equal(t, expected+"\n", run(t, result.WorkingDir, "git", "rev-parse", "HEAD"))
				assertNoUpstream(t, result.WorkingDir, plan.BranchName)
			}
			run(t, repo, "git", "update-ref", "-d", ref)
			require.Error(t, createBranchInDir(ctx, repo, "lost", ref))
			_, err = svc.validateGitMode(ctx, repo, createBranchSetup("lost", ref))
			require.Error(t, err)
			_, err = svc.validateCreateWorktree(ctx, createWorktreeValidation{workingDir: repo, branch: "lost", baseBranch: ref, allowBaseCommit: true})
			require.Error(t, err)
		})
	}
}

func TestCheckoutBranch_PinnedSelection(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"literal local", "new local", "remote removed", "local removed", "remote", "local"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			run(t, repo, "git", "remote", "add", "origin", ".")
			const remote = "refs/remotes/origin/topic"
			run(t, repo, "git", "update-ref", remote, "HEAD")
			run(t, repo, "git", "commit", "--allow-empty", "-m", "different local tip")
			target := remote
			if strings.HasPrefix(change, "local") {
				run(t, repo, "git", "branch", "topic")
				target = "refs/heads/topic"
			}
			svc, dispatcher, _ := setupTestService(t)
			plan, err := svc.validateGitMode(t.Context(), repo, checkoutBranchSetup(target))
			require.NoError(t, err)
			switch change {
			case "literal local":
				run(t, repo, "git", "branch", "origin/topic")
			case "new local":
				run(t, repo, "git", "branch", "topic")
			case "remote removed":
				run(t, repo, "git", "update-ref", "-d", remote)
			case "local removed":
				run(t, repo, "git", "branch", "-D", "topic")
			default:
				tip := run(t, repo, "git", "rev-parse", target)
				_, err := svc.executeGitMode(t.Context(), plan)
				require.NoError(t, err)
				assert.Equal(t, "topic", defaultBranchOf(t, repo))
				assert.Equal(t, tip, run(t, repo, "git", "rev-parse", "HEAD"))
				return
			}
			before := run(t, repo, "git", "show-ref")
			_, err = svc.executeGitMode(t.Context(), plan)
			assert.Error(t, err)
			writer := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceCheckoutBranchProcedure,
				&leapmuxv1.CheckoutBranchRequest{Path: repo, Branch: target}, writer)
			assert.Len(t, writer.rejections(), 1)
			assert.Error(t, deleteBranchInDir(t.Context(), repo, "main", target))
			assert.Equal(t, "main", defaultBranchOf(t, repo))
			assert.Equal(t, before, run(t, repo, "git", "show-ref"))
		})
	}
}

func TestCheckoutBranch_QualifiedLocalPreservesLiteralName(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "branch", "origin/main")
	run(t, repo, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	require.NoError(t, deleteBranchInDir(t.Context(), repo, "main", "refs/heads/origin/main"))
	assert.Equal(t, "refs/heads/origin/main\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
	assert.ErrorIs(t, checkoutBranchInDir(t.Context(), repo, "refs/heads/--help"), gitutil.ErrInvalidArgument)
	require.Error(t, checkoutBranchInDir(t.Context(), repo, "refs/remotes/origin/--help"))
}

func TestCheckoutBranch_NeverRestoresFilesOrDetaches(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	file := filepath.Join(repo, "release")
	require.NoError(t, os.WriteFile(file, []byte("staged"), 0o600))
	run(t, repo, "git", "add", "release")
	require.NoError(t, os.WriteFile(file, []byte("edited"), 0o600))
	assert.Error(t, checkoutBranchInDir(t.Context(), repo, "release"))
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "edited", string(content))
	run(t, repo, "git", "tag", "version")
	require.Error(t, deleteBranchInDir(t.Context(), repo, "main", "version"))
	assert.Equal(t, "refs/heads/main\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
}

func TestCheckoutBranch_RespectsUnicodeRemoteIdentity(t *testing.T) {
	t.Parallel()
	const remote = "origin\u00a0"
	repo := initRepo(t)
	run(t, repo, "git", "branch", "topic")
	run(t, repo, "git", "remote", "add", remote, ".")
	run(t, repo, "git", "remote", "add", "origin", ".")
	for _, name := range []string{remote, "origin"} {
		run(t, repo, "git", "update-ref", "refs/remotes/"+name+"/topic", "HEAD")
	}
	run(t, repo, "git", "branch", "--set-upstream-to="+remote+"/topic", "topic")
	assert.Error(t, checkoutBranchInDir(t.Context(), repo, "origin/topic"))
	assert.Equal(t, "main", defaultBranchOf(t, repo))
	require.NoError(t, checkoutBranchInDir(t.Context(), repo, remote+"/topic"))
	assert.Equal(t, "topic", defaultBranchOf(t, repo))
}

func TestCheckoutBranch_RemoteWithSameNameTag(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	run(t, repo, "git", "remote", "add", "origin", ".")
	run(t, repo, "git", "tag", "origin/topic")
	run(t, repo, "git", "commit", "--allow-empty", "-m", "remote tip")
	run(t, repo, "git", "update-ref", "refs/remotes/origin/topic", "HEAD")
	require.NoError(t, checkoutBranchInDir(t.Context(), repo, "origin/topic"))
	assert.Equal(t, "refs/heads/topic\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
	assert.Equal(t, "refs/remotes/origin/topic\n", run(t, repo, "git", "for-each-ref", "--format=%(upstream)", "refs/heads/topic"))
	assert.Equal(t, run(t, repo, "git", "rev-parse", "refs/remotes/origin/topic"), run(t, repo, "git", "rev-parse", "HEAD"))
}

func TestCheckoutBranch_Missing(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := checkoutBranchInDir(context.Background(), repoDir, "does-not-exist")
	require.Error(t, err)
}

// TestCheckoutBranch_LocalSlashTakesPrecedenceOverRemoteCollision pins
// the original-local-ref probe added to checkoutBranchInDir's prefix-
// strip path. When a local branch ("feature/auth") shares its leading
// component with a non-origin remote name ("feature"), the remote ref
// `refs/remotes/feature/auth` and the local ref `refs/heads/feature/auth`
// can both exist. Without the originalLocalRef probe, the prefix-strip
// heuristic would substitute the target to "auth" (the stripped local
// of the remote), silently checking out a different branch from what
// the user picked. listGitBranches already preserves the local
// "feature/auth" entry alongside the (non-origin) remote-tracking ref,
// so the dialog can offer the user that exact name — the checkout
// helper must honor it.
func TestCheckoutBranch_LocalSlashTakesPrecedenceOverRemoteCollision(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// Seed a local "auth" branch so the prefix-strip path's
	// substituted target ("auth") would otherwise be a valid checkout
	// target — making the bug observable as a wrong-branch checkout
	// rather than an error.
	run(t, repoDir, "git", "checkout", "-b", "auth")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "auth")
	run(t, repoDir, "git", "checkout", "-")
	// Local literal "feature/auth".
	run(t, repoDir, "git", "checkout", "-b", "feature/auth")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature/auth tip")
	run(t, repoDir, "git", "checkout", "-")
	// Fake a non-origin remote-tracking ref that collides with the
	// local "feature/auth" suffix. Without an actual remote, an
	// `update-ref` is enough to populate refs/remotes/feature/auth so
	// HasRefs sees it. (The dialog's listGitBranches surfaces such
	// entries verbatim — see TestListGitBranches_NonOriginRemoteSurvivesLocalCollision.)
	authTip, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "refs/heads/auth")
	require.NoError(t, err)
	run(t, repoDir, "git", "update-ref", "refs/remotes/feature/auth", strings.TrimSpace(authTip))

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "feature/auth"))

	// Use `symbolic-ref --short HEAD` (not `--abbrev-ref HEAD`): when
	// `refs/heads/feature/auth` AND `refs/remotes/feature/auth` both
	// exist, `--abbrev-ref` disambiguates as "heads/feature/auth",
	// while `symbolic-ref --short` always returns the raw branch name
	// the symref targets.
	branch, err := gitutil.Output(context.Background(), repoDir, "symbolic-ref", "--short", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature/auth", strings.TrimSpace(branch),
		"checkoutBranchInDir must check out the literal local 'feature/auth', not silently strip to 'auth'")
}

// TestDeleteBranch_LocalSlashSwitchToBypassesPrefixStripGuard mirrors
// the checkoutBranchInDir test: when switchTo is a literal local branch
// whose name contains a slash and shares its suffix with branchToDelete,
// resolveBranchCheckout MUST defer to the local branch (the prefix-strip
// path won't fire in checkoutBranchInDir either) instead of rejecting
// the operation as a self-collision.
func TestDeleteBranch_LocalSlashSwitchToBypassesPrefixStripGuard(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// Local "foo" — the branch being deleted.
	run(t, repoDir, "git", "checkout", "-b", "foo")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "foo tip")
	// Local "feature/foo" — distinct from "foo"; switchTo target.
	run(t, repoDir, "git", "checkout", "-b", "feature/foo")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "feature/foo tip")
	// Fake remote-tracking ref so HasRefs's remoteRef probe sees something.
	tip, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	run(t, repoDir, "git", "update-ref", "refs/remotes/feature/foo", strings.TrimSpace(tip))
	// Park HEAD on a third branch so the delete-of-foo phase is allowed.
	run(t, repoDir, "git", "checkout", "-b", "parking")

	// switchTo='feature/foo' is the LOCAL branch; branchToDelete='foo'.
	// resolveBranchCheckout must NOT reject as self-collision.
	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "foo", "feature/foo"))
	// `symbolic-ref --short HEAD` over `--abbrev-ref HEAD`: see
	// TestCheckoutBranch_LocalSlashTakesPrecedenceOverRemoteCollision
	// for why — the heads+remotes collision triggers abbrev disambiguation.
	branch, err := gitutil.Output(context.Background(), repoDir, "symbolic-ref", "--short", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature/foo", strings.TrimSpace(branch),
		"delete must switch to the picked literal local branch, not bail on a phantom collision")
	out, err := gitutil.Output(context.Background(), repoDir, "branch", "--list", "foo")
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(out), "doomed branch 'foo' should be gone")
}

func TestCreateBranch_OffBase(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "base")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "base commit")
	baseSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	run(t, repoDir, "git", "checkout", "-")

	run(t, repoDir, "git", "config", "branch.autoSetupMerge", "always")
	require.NoError(t, createBranchInDir(context.Background(), repoDir, "off-base", "base"))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "off-base", strings.TrimSpace(branch))

	headSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(baseSHA), strings.TrimSpace(headSHA))
	assertNoUpstream(t, repoDir, "off-base")
}

func assertNoUpstream(t *testing.T, repo, branch string) {
	t.Helper()
	ref := "refs/heads/" + branch
	row := captureRunOutput(t, repo, "git", "for-each-ref", "--format=%(refname)%09%(upstream)", ref)
	assert.Equal(t, ref+"\t", strings.TrimSuffix(row, "\n"))
}

func TestCreateBranch_RemoteBaseWithoutTracking(t *testing.T) {
	t.Parallel()
	repo, origin := initRepo(t), initRepo(t)
	run(t, origin, "git", "commit", "--allow-empty", "-m", "remote only")
	run(t, repo, "git", "remote", "add", "origin", origin)
	run(t, repo, "git", "fetch", "origin")
	run(t, repo, "git", "config", "branch.autoSetupMerge", "true")
	tip := func(ref string) string {
		return captureRunOutput(t, repo, "git", "rev-parse", ref)
	}
	local, remote := tip("main"), tip("origin/main")
	require.NotEqual(t, local, remote)
	_, dispatcher, writer := setupTestService(t)
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceCreateBranchProcedure,
		&leapmuxv1.CreateBranchRequest{Path: repo, NewBranch: "feature-x", BaseBranch: "origin/main"}, writer)
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responsesSnapshot(), 1)
	assert.Equal(t, "feature-x", defaultBranchOf(t, repo))
	assert.Equal(t, remote, tip("HEAD"))
	assert.Equal(t, local, tip("main"))
	assertNoUpstream(t, repo, "feature-x")
}

func TestValidateBranchCreationArgs_TrimsOnlyASCIIPaddingAroundBase(t *testing.T) {
	t.Parallel()
	const padding = " \t\n\v\f\r"
	for _, base := range []string{"", "main", "\u2003topic\u00a0"} {
		_, got, err := validateBranchCreationArgs("feature", padding+base+padding)
		require.NoError(t, err)
		assert.Equal(t, base, got)
	}
	_, _, err := validateBranchCreationArgs("feature", padding+"--track"+padding)
	require.ErrorIs(t, err, gitutil.ErrInvalidArgument)
}

func TestCreateBranch_PreservesRemoteBaseWhitespace(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	const base = "origin/topic\u00a0"
	run(t, repo, "git", "update-ref", "refs/remotes/"+base, "HEAD")
	run(t, repo, "git", "commit", "--allow-empty", "-m", "advance plain topic")
	run(t, repo, "git", "update-ref", "refs/remotes/origin/topic", "HEAD")
	selected := captureRunOutput(t, repo, "git", "rev-parse", "refs/remotes/"+base)
	require.NotEqual(t, selected, captureRunOutput(t, repo, "git", "rev-parse", "HEAD"))
	branches, err := listGitBranches(t.Context(), repo)
	require.NoError(t, err)
	assertBranchInventory(t, branches, []string{"main"}, []string{"origin/topic", base})

	require.NoError(t, createBranchInDir(t.Context(), repo, "feature", base))
	assert.Equal(t, selected, captureRunOutput(t, repo, "git", "rev-parse", "refs/heads/feature"))
	assertNoUpstream(t, repo, "feature")

	// The remaining ref must never substitute for the selected one.
	run(t, repo, "git", "update-ref", "-d", "refs/remotes/"+base)
	require.Error(t, createBranchInDir(t.Context(), repo, "missing-base", base))
	assert.Equal(t, "feature", defaultBranchOf(t, repo))
	assert.Empty(t, captureRunOutput(t, repo, "git", "for-each-ref", "refs/heads/missing-base"))
}

func TestCreateBranch_Duplicate(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "dup")
	run(t, repoDir, "git", "checkout", "-")

	err := createBranchInDir(context.Background(), repoDir, "dup", "")
	require.Error(t, err)
}

// TestCheckoutBranch_RemoteTrackingMismatchRefuses pins the
// upstream-tracking check added to checkoutBranchInDir's prefix-strip
// branch. When a repo has multiple remotes (origin + upstream) and the
// user picks `upstream/<name>` but a same-named local already tracks
// origin's variant, silently substituting target=<localName> would
// route the user onto the origin-tracking branch — destructive UX
// because the user explicitly chose upstream. The fix refuses the
// substitution with a descriptive error.
func TestCheckoutBranch_RemoteTrackingMismatchRefuses(t *testing.T) {
	t.Parallel()

	// Build two bare "remotes" so we have refs/remotes/origin/* AND
	// refs/remotes/upstream/* in the working repo's view.
	originBare := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(originBare, 0o755))
	initBareRepo(t, originBare)
	upstreamBare := filepath.Join(t.TempDir(), "upstream.git")
	require.NoError(t, os.MkdirAll(upstreamBare, 0o755))
	initBareRepo(t, upstreamBare)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", originBare)
	run(t, repoDir, "git", "remote", "add", "upstream", upstreamBare)
	// Seed both remotes with a `shared/foo` branch.
	run(t, repoDir, "git", "checkout", "-b", "shared/foo")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "shared seed")
	run(t, repoDir, "git", "push", "-u", "origin", "shared/foo")
	run(t, repoDir, "git", "push", "upstream", "shared/foo")
	// Pull the remote-tracking refs in so refs/remotes/upstream/shared/foo exists.
	run(t, repoDir, "git", "fetch", "upstream")
	// Reset HEAD off `shared/foo` so checkoutBranchInDir's `git checkout`
	// step actually has work to do.
	run(t, repoDir, "git", "checkout", "-b", "elsewhere")

	// Local `shared/foo` exists and tracks origin/shared/foo (set up by
	// the `push -u origin` above). User picks `upstream/shared/foo`.
	err := checkoutBranchInDir(context.Background(), repoDir, "upstream/shared/foo")
	require.Error(t, err, "checkoutBranchInDir must refuse the upstream pick when the local tracks origin")
	assert.Contains(t, err.Error(), "tracks",
		"the error should explain WHY the substitution was refused (local tracks a different remote)")
	assert.Contains(t, err.Error(), "origin",
		"the error should name the conflicting remote so the user can act")

	// HEAD must NOT have moved to `shared/foo`.
	out, gerr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gerr)
	assert.Equal(t, "elsewhere", strings.TrimSpace(out),
		"refusal must be side-effect-free — HEAD stays where the user was")
}

// TestCheckoutBranch_RemoteTrackingMatchSubstitutes pins the
// positive case: when the local DOES track the picked remote,
// substitution is the intended behaviour. The user types
// `origin/main`; the local `main` tracks origin; the checkout
// lands on local `main` (saving a redundant detached-HEAD or
// `--track` create).
func TestCheckoutBranch_RemoteTrackingMatchSubstitutes(t *testing.T) {
	t.Parallel()

	originBare := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(originBare, 0o755))
	initBareRepo(t, originBare)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", originBare)
	// Commit + push so origin/main exists and local main tracks it.
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "seed")
	run(t, repoDir, "git", "branch", "-m", "main")
	run(t, repoDir, "git", "push", "-u", "origin", "main")
	run(t, repoDir, "git", "checkout", "-b", "elsewhere")

	err := checkoutBranchInDir(context.Background(), repoDir, "origin/main")
	require.NoError(t, err, "matched-tracking substitution must succeed")

	out, gerr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gerr)
	assert.Equal(t, "main", strings.TrimSpace(out),
		"HEAD must land on the local that legitimately tracks origin")
}

func TestDeleteBranch_Happy(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "keep")
	run(t, repoDir, "git", "checkout", "-b", "doomed")

	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "doomed", "keep"))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "keep", strings.TrimSpace(branch))

	out, err := gitutil.Output(context.Background(), repoDir, "branch", "--list", "doomed")
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(out), "doomed branch should be gone")
}

func TestDeleteBranch_DeleteFailureReturnsError(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// Create branches without leaving HEAD on `doomed`.
	run(t, repoDir, "git", "branch", "keep")
	run(t, repoDir, "git", "branch", "doomed")

	// Sibling worktree on `doomed` so `git branch -D doomed` from the
	// main repo refuses (branch is in use elsewhere). Step 1 (checkout
	// keep) succeeds because the main repo is on the initial branch.
	// Step 2 (delete doomed) must fail and bubble the error up.
	wtDir := filepath.Join(t.TempDir(), "block-delete-wt")
	run(t, repoDir, "git", "worktree", "add", wtDir, "doomed")

	err := deleteBranchInDir(context.Background(), repoDir, "doomed", "keep")
	require.Error(t, err)
	assert.ErrorContains(t, err, "checkout succeeded")
	assert.ErrorContains(t, err, "git branch -D doomed")
	assert.ErrorContains(t, err, headCommitOf(t, wtDir), "Git can fail after it deleted the ref, so the error gives the commit")
	var commandErr *gitutil.CommandError
	assert.ErrorAs(t, err, &commandErr)

	// The doomed branch must still exist on disk.
	out, gitErr := gitutil.Output(context.Background(), repoDir, "branch", "--list", "doomed")
	require.NoError(t, gitErr)
	assert.NotEmpty(t, strings.TrimSpace(out), "doomed must still exist after failed delete")

	// The user explicitly picked `keep` as switch_to, so on delete
	// failure HEAD stays on `keep`. Earlier revisions rolled back to
	// `doomed`, but that assumed the user was originally on the branch
	// being deleted — a wrong assumption when the dialog can pick any
	// branch from the sidebar. The current behavior leaves HEAD where
	// the user asked it to go and reports both steps.
	branch, err2 := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err2)
	assert.Equal(t, "keep", strings.TrimSpace(branch),
		"HEAD stays on the user-picked switch_to_branch when delete fails")
}

func TestDeleteBranch_NoRollbackOnDeleteFailure(t *testing.T) {
	t.Parallel()

	// Earlier revisions rolled back the checkout to `branchToDelete` on
	// delete failure, which parked HEAD on a branch the user may have
	// never been on (e.g. user originated from branch C, picked
	// switch_to=S, delete=B; rollback put them on B). The fix is to
	// keep the selected checkout and report both the completed checkout
	// and the Git deletion error.
	repoDir := initRepo(t)
	// Start on an unrelated "origin" branch (simulating the "user was
	// on a third branch" scenario).
	run(t, repoDir, "git", "checkout", "-b", "origin-branch")
	run(t, repoDir, "git", "branch", "keep")
	run(t, repoDir, "git", "branch", "doomed")

	// Sibling worktree blocks the delete.
	wtDir := filepath.Join(t.TempDir(), "blocker")
	run(t, repoDir, "git", "worktree", "add", wtDir, "doomed")

	err := deleteBranchInDir(context.Background(), repoDir, "doomed", "keep")
	require.Error(t, err)

	branch, gerr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gerr)
	assert.Equal(t, "keep", strings.TrimSpace(branch),
		"on delete failure HEAD must stay on switch_to (`keep`), not get rolled back to `doomed` or to the original `origin-branch`")

	// Only one error is returned (no rollback errors.Join wrapper).
	assert.NotContains(t, err.Error(), "restore",
		"there is no rollback any more; the error must not mention restore")
}

func TestDeleteBranch_CancelledCtxNoMutation(t *testing.T) {
	t.Parallel()

	// Pre-cancelled parent ctx: step 1's `git checkout keep` fails on
	// the cancelled ctx; the function bails before touching the delete
	// step, so the working dir is still on doomed and doomed still
	// exists. Pins that the function doesn't mutate state on a dead ctx.
	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "doomed")
	run(t, repoDir, "git", "branch", "keep")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := deleteBranchInDir(ctx, repoDir, "doomed", "keep")
	require.Error(t, err)
	branch, gerr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gerr)
	assert.Equal(t, "doomed", strings.TrimSpace(branch),
		"no mutation must happen when the parent ctx is already dead")
	out, gerr := gitutil.Output(context.Background(), repoDir, "branch", "--list", "doomed")
	require.NoError(t, gerr)
	assert.NotEmpty(t, strings.TrimSpace(out),
		"doomed must still exist when step 1 bailed on a dead ctx")

	// Sanity: with a fresh ctx the function succeeds.
	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "doomed", "keep"))
}

func TestDeleteBranch_MissingTargetKeepsCheckout(t *testing.T) {
	t.Parallel()
	for _, switchTo := range []string{"", "main"} {
		t.Run("switch to "+switchTo, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			run(t, repo, "git", "switch", "--orphan", "unborn")
			err := deleteBranchInDir(t.Context(), repo, "unborn", switchTo)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "checkout succeeded")
			assert.Equal(t, "refs/heads/unborn\n", run(t, repo, "git", "symbolic-ref", "HEAD"))
		})
	}
}

func TestDeleteBranch_SwitchTargetMissing(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "doomed")

	err := deleteBranchInDir(context.Background(), repoDir, "doomed", "does-not-exist")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "checkout succeeded")

	// We must still be on doomed: the checkout in step 1 failed, so we
	// never even attempted the delete.
	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "doomed", strings.TrimSpace(branch))

	// doomed must still exist.
	out, gitErr := gitutil.Output(context.Background(), repoDir, "branch", "--list", "doomed")
	require.NoError(t, gitErr)
	assert.NotEmpty(t, strings.TrimSpace(out))
}

// ---- Validation rejection tests (helper-level, post-refactor) -------------

func TestCheckoutBranch_RejectsEmpty(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := checkoutBranchInDir(context.Background(), repoDir, "")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

func TestCheckoutBranch_RejectsWhitespaceOnly(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := checkoutBranchInDir(context.Background(), repoDir, "   ")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

// CheckoutBranch now validates via gitutil.ValidateBranchName, which
// rejects more than just empty/whitespace (spaces inside the name,
// leading dashes, control chars, etc.). Confirm the helper surfaces
// those as *BranchNameError so the handler routes them through
// `sendInvalidArgument` like its sibling create/delete handlers.
func TestCheckoutBranch_RejectsInvalidName(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := checkoutBranchInDir(context.Background(), repoDir, "bad name")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

func TestCreateBranch_RejectsInvalidName(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// Space is one of ValidateBranchName's hard rejects.
	err := createBranchInDir(context.Background(), repoDir, "bad name", "")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

func TestCreateBranch_RejectsEmptyName(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := createBranchInDir(context.Background(), repoDir, "", "")
	require.Error(t, err)
}

func TestCreateBranch_RejectsFlagShapedBaseBranch(t *testing.T) {
	t.Parallel()

	// createBranchInDir must validate baseBranch with the same git-
	// check-ref-format rules as newBranch. Without the gate, a flag-
	// shaped value (`-f`, `--orphan`, `-c<k>=<v>`) would reach `git
	// checkout -b feature <baseBranch>` argv as a positional and git
	// would interpret it as an option.
	repoDir := initRepo(t)
	for _, base := range []string{"-f", "--orphan", "--track", "-c", "-cuser.email=hijack@example.com"} {
		err := createBranchInDir(context.Background(), repoDir, "feature-"+base, base)
		require.Error(t, err, "baseBranch=%q must be rejected", base)
		assert.True(t, gitutil.IsBranchNameError(err),
			"baseBranch=%q: want BranchNameError, got %v", base, err)
	}
}

func TestCheckoutBranch_RejectsFlagShapedStrippedLocalName(t *testing.T) {
	t.Parallel()

	// checkoutBranchInDir must validate the mapped local name
	// before using it as the positional `-b <name>` arg. Without the
	// second-pass validation, a remote ref like `refs/remotes/origin/--help`
	// (which a malicious remote can plant via `git push refs/heads/--help`)
	// would reach argv as `git checkout -b --help --track origin/--help`
	// and git would interpret `--help` as a flag.
	//
	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", ".")
	run(t, repoDir, "git", "update-ref", "refs/remotes/origin/--help", "HEAD")
	err := checkoutBranchInDir(context.Background(), repoDir, "origin/--help")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err),
		"want BranchNameError on flag-shaped stripped name, got %v", err)
	assert.Equal(t, "refs/heads/main", strings.TrimSpace(run(t, repoDir, "git", "symbolic-ref", "HEAD")))
	_, refErr := gitutil.Output(t.Context(), repoDir, "show-ref", "--verify", "refs/heads/--help")
	assert.Error(t, refErr)
}

func TestCreateBranch_EmptyBaseDefaultsToHead(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// HEAD already has the initial commit from initRepo.
	headSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)

	require.NoError(t, createBranchInDir(context.Background(), repoDir, "off-head", ""))

	branchHeadSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(headSHA), strings.TrimSpace(branchHeadSHA),
		"empty base should leave new branch at the original HEAD")
}

func TestDeleteBranch_SwitchEqualsDelete(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "same")

	err := deleteBranchInDir(context.Background(), repoDir, "same", "same")
	require.ErrorIs(t, err, gitutil.ErrInvalidArgument)
	// Pin the exact wrapped message so a future caller can't accidentally
	// swap the two invalid-arg returns under the same
	// `gitutil.ErrInvalidArgument` sentinel — `errors.Is` alone can't
	// distinguish them.
	assert.Equal(t,
		"switch_to_branch must differ from branch_to_delete: invalid argument",
		err.Error(),
	)

	// Helper must have rejected before touching git: HEAD unchanged.
	branch, gitErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gitErr)
	assert.Equal(t, "same", strings.TrimSpace(branch))
}

// Picking a remote-tracking ref (e.g. `origin/main`) as switch-to while
// the working dir is already on the local branch with the same suffix
// must be rejected up front: checkoutBranchInDir would resolve it to
// the local name, the checkout would be a no-op, and `git branch -D`
// would then fail with "cannot delete branch checked out at ...". Pin
// the early rejection so the dialog gets a clear InvalidArgument
// instead of a confusing downstream git failure.
func TestDeleteBranch_RemotePrefixCollidesWithCurrent(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	// A real fetch mapping makes origin/main resolve to main.
	run(t, repoDir, "git", "remote", "add", "origin", ".")
	mainSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	mainSHA = strings.TrimSpace(mainSHA)
	run(t, repoDir, "git", "update-ref", "refs/remotes/origin/main", mainSHA)

	// Currently on `main` (initRepo's default). Picking `origin/main`
	// as switchTo collapses to `main` via checkoutBranchInDir's
	// remote-prefix-strip rule.
	err = deleteBranchInDir(context.Background(), repoDir, "main", "origin/main")
	require.ErrorIs(t, err, gitutil.ErrInvalidArgument)
	assert.Equal(t,
		"switch_to_branch must differ from branch_to_delete: invalid argument",
		err.Error(),
	)

	// HEAD must still be on `main` — the early rejection runs before
	// any git mutation.
	branch, gitErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, gitErr)
	assert.Equal(t, "main", strings.TrimSpace(branch))
	// And `main` still exists.
	_, gitErr = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/main")
	require.NoError(t, gitErr)
}

// A missing remote does not alias the local branch with the same suffix.
func TestDeleteBranch_RemotePrefixCollisionRequiresBothRefs(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	_, err := resolveBranchCheckout(t.Context(), repo, "origin/main", "main")
	require.NoError(t, err)
	err = deleteBranchInDir(t.Context(), repo, "main", "origin/main")
	require.Error(t, err)
	assert.NotErrorIs(t, err, gitutil.ErrInvalidArgument)
	assert.Equal(t, "main", defaultBranchOf(t, repo))
}

func TestDeleteBranch_OptionalSwitchTo_NonCurrentKeepsCurrentWithoutCheckout(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "feature/old")
	run(t, repoDir, "git", "checkout", "-b", "feature/current")
	// Leave an uncommitted edit on feature/current to confirm deleting another
	// branch does not invoke git checkout.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("wip\n"), 0o600))

	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "feature/old", ""))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature/current", strings.TrimSpace(branch))

	_, err = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/feature/old")
	assert.Error(t, err, "deleted branch must be removed")

	content, err := os.ReadFile(filepath.Join(repoDir, "dirty.txt"))
	require.NoError(t, err)
	assert.Equal(t, "wip\n", string(content))
}

func TestDeleteBranch_OptionalSwitchTo_DetachedHeadStaysDetached(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "doomed")
	run(t, repoDir, "git", "checkout", "--detach", "HEAD")
	headBefore, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)

	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "doomed", ""))

	headAfter, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(headBefore), strings.TrimSpace(headAfter))

	_, symErr := gitutil.Output(context.Background(), repoDir, "symbolic-ref", "--quiet", "HEAD")
	assert.Error(t, symErr, "HEAD must remain detached")

	_, refErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/doomed")
	assert.Error(t, refErr, "doomed branch must be deleted")
}

func TestDeleteBranch_OptionalSwitchTo_CurrentBranchSwitchesToFallback(t *testing.T) {
	t.Parallel()

	t.Run("prefers main over master", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		run(t, repoDir, "git", "branch", "master")
		run(t, repoDir, "git", "checkout", "-b", "topic")

		require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "topic", ""))

		branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
		require.NoError(t, err)
		assert.Equal(t, "main", strings.TrimSpace(branch))
		_, err = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/topic")
		assert.Error(t, err)
	})

	t.Run("falls back to master when main is absent", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		run(t, repoDir, "git", "branch", "-m", "main", "master")
		run(t, repoDir, "git", "branch", "dev")
		run(t, repoDir, "git", "checkout", "-b", "topic")

		require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "topic", ""))

		branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
		require.NoError(t, err)
		assert.Equal(t, "master", strings.TrimSpace(branch))
		_, err = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/topic")
		assert.Error(t, err)
	})

	t.Run("uses sole remaining local branch and ignores remote refs", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		headSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
		require.NoError(t, err)
		run(t, repoDir, "git", "update-ref", "refs/remotes/origin/main", strings.TrimSpace(headSHA))
		run(t, repoDir, "git", "branch", "-m", "main", "release")
		run(t, repoDir, "git", "checkout", "-b", "topic")

		require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "topic", ""))

		branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
		require.NoError(t, err)
		assert.Equal(t, "release", strings.TrimSpace(branch))
		_, err = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/topic")
		assert.Error(t, err)
	})
}

func TestDeleteBranch_OptionalSwitchTo_CurrentBranchAmbiguousOrSoleFails(t *testing.T) {
	t.Parallel()

	t.Run("ambiguous non-default local branches return InvalidArgument", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		run(t, repoDir, "git", "branch", "-m", "main", "topic")
		run(t, repoDir, "git", "branch", "dev")
		run(t, repoDir, "git", "branch", "staging")

		err := deleteBranchInDir(context.Background(), repoDir, "topic", "")
		require.ErrorIs(t, err, gitutil.ErrInvalidArgument)
		assert.Contains(t, err.Error(), `cannot choose a branch to switch to before deleting current branch "topic"`)

		branch, gitErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
		require.NoError(t, gitErr)
		assert.Equal(t, "topic", strings.TrimSpace(branch))
		_, gitErr = gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/topic")
		require.NoError(t, gitErr)
	})

	t.Run("sole local branch returns InvalidArgument even when remote refs exist", func(t *testing.T) {
		t.Parallel()
		repoDir := initRepo(t)
		headSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
		require.NoError(t, err)
		run(t, repoDir, "git", "update-ref", "refs/remotes/origin/main", strings.TrimSpace(headSHA))
		run(t, repoDir, "git", "branch", "-m", "main", "only")

		err = deleteBranchInDir(context.Background(), repoDir, "only", "")
		require.ErrorIs(t, err, gitutil.ErrInvalidArgument)

		branch, gitErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
		require.NoError(t, gitErr)
		assert.Equal(t, "only", strings.TrimSpace(branch))
	})
}

// runBranchMutation's whole job is mapping fn's error category to the
// right gRPC code without a per-call closure. Pin each branch of that
// mapping with a direct unit test so a future call-site can't silently
// route a known input-validation error to Internal.
func TestRunBranchMutation_ErrorMapping(t *testing.T) {
	t.Parallel()

	t.Run("nil error sends the success response and no error", func(t *testing.T) {
		w := newTestWriter()
		runBranchMutation(context.Background(), w, &leapmuxv1.CheckoutBranchResponse{}, func(context.Context) error { return nil })
		require.Empty(t, w.errors, "success must not emit an error response")
		require.Len(t, w.responses, 1, "success must emit exactly one proto response")
		// Payload must unmarshal back to the response shape we passed,
		// not get dropped or replaced.
		var resp leapmuxv1.CheckoutBranchResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	})

	t.Run("ErrInvalidArgument wrap routes to InvalidArgument", func(t *testing.T) {
		w := newTestWriter()
		runBranchMutation(context.Background(), w, &leapmuxv1.CheckoutBranchResponse{}, func(context.Context) error {
			return fmt.Errorf("custom: %w", gitutil.ErrInvalidArgument)
		})
		require.Empty(t, w.responses, "error path must not emit a success response")
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "custom")
	})

	t.Run("switch_to_branch=delete error routes to InvalidArgument", func(t *testing.T) {
		// The invalid-arg wrap from deleteBranchInDir must reach
		// runBranchMutation as-is and produce InvalidArgument — pin the
		// route so a future caller can't silently drop the wrap.
		w := newTestWriter()
		runBranchMutation(context.Background(), w, &leapmuxv1.DeleteBranchResponse{}, func(context.Context) error {
			return fmt.Errorf("switch_to_branch must differ from branch_to_delete: %w", gitutil.ErrInvalidArgument)
		})
		require.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	})

	t.Run("missing switch_to_branch error routes to InvalidArgument", func(t *testing.T) {
		w := newTestWriter()
		runBranchMutation(context.Background(), w, &leapmuxv1.DeleteBranchResponse{}, func(context.Context) error {
			return fmt.Errorf("switch_to_branch is required: %w", gitutil.ErrInvalidArgument)
		})
		require.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	})

	t.Run("BranchNameError routes to InvalidArgument via Unwrap chain", func(t *testing.T) {
		// gitutil.BranchNameError.Unwrap returns gitutil.ErrInvalidArgument,
		// so runBranchMutation's single errors.Is check catches it the
		// same way it catches direct ErrInvalidArgument wraps. Bad-branch-
		// name failures from createBranchInDir / checkoutBranchInDir flow
		// through here.
		w := newTestWriter()
		err := gitutil.ValidateBranchName("bad name")
		require.True(t, gitutil.IsBranchNameError(err), "test setup: expected BranchNameError")
		require.ErrorIs(t, err, gitutil.ErrInvalidArgument, "BranchNameError must unwrap to ErrInvalidArgument")
		runBranchMutation(context.Background(), w, &leapmuxv1.CreateBranchResponse{}, func(context.Context) error { return err })
		require.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
	})

	t.Run("arbitrary error routes to Internal", func(t *testing.T) {
		// Everything that ISN'T a recognized input-validation category
		// must surface as Internal — the default fallback. Without this
		// check a future "is this user-fault?" predicate could silently
		// widen and start hiding real bugs as InvalidArgument.
		w := newTestWriter()
		runBranchMutation(context.Background(), w, &leapmuxv1.CheckoutBranchResponse{}, func(context.Context) error {
			return errors.New("disk on fire")
		})
		require.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.Internal), w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "disk on fire")
	})

	t.Run("derives fn ctx from the parent so cancellation propagates", func(t *testing.T) {
		// runBranchMutation wraps the parent with WithTimeout. The
		// resulting fn ctx must be a CHILD of the parent — a cancelled
		// parent (e.g. the channel session closed mid-CreateBranch)
		// must abort the subprocess inside fn rather than waiting for
		// the 30s branchMutationTimeout to expire.
		parent, cancel := context.WithCancel(context.Background())
		cancel()

		var seenCancelled bool
		w := newTestWriter()
		runBranchMutation(parent, w, &leapmuxv1.CheckoutBranchResponse{}, func(ctx context.Context) error {
			seenCancelled = ctx.Err() != nil
			return ctx.Err()
		})
		require.True(t, seenCancelled, "fn must observe ctx.Done() when parent is pre-cancelled")
		require.Len(t, w.errors, 1, "cancelled fn must surface an error response")
		assert.Equal(t, int32(codes.Internal), w.errors[0].code, "context.Canceled is not ErrInvalidArgument; falls to Internal")
	})

	t.Run("fn ctx has a deadline set even when parent has none", func(t *testing.T) {
		// The timeout cap is the OTHER half of the safety story — a
		// parent that never cancels (today: bgCtx via the destructive
		// handlers wouldn't reach this path, but pin the cap for
		// defense in depth) must still bound fn's wall-clock.
		w := newTestWriter()
		var deadlineSet bool
		runBranchMutation(context.Background(), w, &leapmuxv1.CheckoutBranchResponse{}, func(ctx context.Context) error {
			_, ok := ctx.Deadline()
			deadlineSet = ok
			return nil
		})
		require.True(t, deadlineSet, "fn ctx must carry the branchMutationTimeout deadline")
	})
}

func TestDeleteBranch_RejectsInvalidBranchName(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := deleteBranchInDir(context.Background(), repoDir, "bad name", "main")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

func TestDeleteBranch_RejectsEmptyBranchToDelete(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	err := deleteBranchInDir(context.Background(), repoDir, "", "main")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

// ---- Happy-path + edge cases beyond the original plan ---------------------

// Working dir is a subdirectory of the repo; queryGitPathInfo resolves to
// the repo root. Inspect/checkout/delete all must operate on the right
// repository.
func TestInspectBranchDeletion_FromSubdirectory(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	subDir := filepath.Join(repoDir, "deep", "nest")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	resp, err := svc.inspectBranchDeletion(context.Background(), subDir)
	require.NoError(t, err)
	assert.False(t, resp.GetIsWorktree())
	assert.NotEmpty(t, resp.GetBranchName())
}

func TestInspectBranchDeletion_DetachedHead(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	run(t, repo, "git", "worktree", "add", "--detach", linked)
	run(t, repo, "git", "checkout", "--detach", "HEAD")
	commit := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	for _, path := range []string{repo, linked} {
		resp, err := svc.inspectBranchDeletion(t.Context(), path)
		require.NoError(t, err)
		assert.Equal(t, path == linked, resp.IsWorktree)
		assert.Empty(t, resp.BranchName)
		assert.Equal(t, commit, resp.DetachedHeadCommit)
		assert.NotNil(t, resp.GitState)
	}
}

func TestInspectBranchDeletion_WorktreeWithUncommittedChanges(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "dirty-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "dirty-wt-branch", wtDir)
	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "f.txt"), []byte("x\n"), 0o644))

	resp, err := svc.inspectBranchDeletion(context.Background(), wtDir)
	require.NoError(t, err)
	assert.True(t, resp.GetIsWorktree())
	assert.True(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Equal(t, int32(1), resp.GetGitState().GetDiffUntracked())
}

// Round-trip: switch from feature → main → feature, asserting HEAD lands
// where we asked at each step. Covers the same flow as e2e Spec 3.
func TestCheckoutBranch_RoundTrip(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature")
	run(t, repoDir, "git", "checkout", "-b", "other")

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "feature"))
	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "feature", strings.TrimSpace(branch))

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "other"))
	branch, err = gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "other", strings.TrimSpace(branch))
}

// CheckoutBranch into a worktree (linked) working directory, not the main
// repo. Mirrors the same call shape used by ChangeBranchDialog when the
// branch group is a worktree.
func TestCheckoutBranch_InsideWorktree(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "target")

	wtDir := filepath.Join(t.TempDir(), "wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	require.NoError(t, checkoutBranchInDir(context.Background(), wtDir, "target"))

	branch, err := gitutil.Output(context.Background(), wtDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "target", strings.TrimSpace(branch))
}

func TestExecuteCheckoutBranch_InsideWorktreeTracksAssociation(t *testing.T) {
	t.Parallel()

	// Regression: executeCheckoutBranch used to skip worktree tracking
	// entirely (unlike executeUseCurrent), so opening an agent in
	// CheckoutBranch mode inside a worktree left WorktreeID empty.
	// registerTabForWorktree('', ...) was then a no-op and a later
	// CloseTab with WorktreeAction.REMOVE silently degraded to KEEP.
	// Both code paths must now produce the same WorktreeID for an
	// equivalent dir.
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "target")
	wtDir := filepath.Join(t.TempDir(), "wt-checkout")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	result, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{
		Mode:           gitModeCheckoutBranch,
		WorkingDir:     wtDir,
		CheckoutTarget: "target",
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.WorktreeID,
		"executeCheckoutBranch must register the worktree association so REMOVE-on-close finds the row")
	row, err := svc.Queries.GetWorktreeByID(context.Background(), result.WorktreeID)
	require.NoError(t, err)
	gotPath, err := filepath.EvalSymlinks(row.WorktreePath)
	require.NoError(t, err)
	wantPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.Equal(t, wantPath, gotPath, "tracked worktree row must point at the working dir")
}

// TestExecuteCheckoutBranch_RestampsWorktreeBranchAfterCheckout pins
// the worktree row's branch_name re-stamp added to executeCheckoutBranch.
// attachWorktreeIfPresent (called before the checkout) creates the
// tracking row with branch_name = PRE-checkout HEAD. Without the
// post-checkout re-stamp the row drifts the moment HEAD moves, and
// the fallback path in removeWorktreeFromDisk (when its live re-probe
// fails) would delete the stale name instead of the live one.
func TestExecuteCheckoutBranch_RestampsWorktreeBranchAfterCheckout(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "target")
	// `git worktree add -b <branch>` creates the worktree on `wt-branch`.
	// The first executeCheckoutBranch call against an UNREGISTERED worktree
	// is the canonical case: attachWorktreeIfPresent inserts a fresh row,
	// stamping branch_name from the pre-checkout HEAD ('wt-branch'). The
	// post-checkout re-stamp must overwrite it to 'target'.
	wtDir := filepath.Join(t.TempDir(), "wt-restamp-after-checkout")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	result, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{
		Mode:           gitModeCheckoutBranch,
		WorkingDir:     wtDir,
		CheckoutTarget: "target",
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.WorktreeID)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), result.WorktreeID)
	require.NoError(t, err)
	assert.Equal(t, "target", row.BranchName,
		"worktree row must carry post-checkout branch name; otherwise removeWorktreeFromDisk's fallback path would delete the wrong branch")
}

// TestRestampWorktreeBranch_NoOpWhenWorktreeIDEmpty pins the early
// return for non-worktree working dirs. executeCheckoutBranch
// against the main repo (not a worktree) leaves result.WorktreeID
// empty, and the re-stamp must NOT try to touch the DB or probe
// the dir again — there's no row to update.
func TestRestampWorktreeBranch_NoOpWhenWorktreeIDEmpty(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	// No assertion needed beyond "doesn't panic / doesn't query": the
	// only observable side effect of the early return is the absence
	// of any worktree row update.
	svc.restampWorktreeBranch(context.Background(), "", "/does-not-matter")
}

// TestRestampWorktreeBranch_NoOpOnDetachedHEAD pins the "skip empty
// BranchName" guard. After `git checkout <sha>`, info.BranchName is
// empty (detached); a blind UpdateWorktreeBranchName would write the
// empty string and lose the row's last branch identity. The re-stamp
// must skip in that case so the row remains useful for the live
// re-probe in removeWorktreeFromDisk.
func TestRestampWorktreeBranch_NoOpOnDetachedHEAD(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-detached-restamp")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-detached-restamp", wtDir)
	// Insert the tracking row up front so we can detect a wrong write.
	canonical := pathutil.Canonicalize(wtDir)
	_, cwErr := svc.Queries.CreateWorktree(context.Background(), db.CreateWorktreeParams{
		ID:           "wt-detached-1",
		WorktreePath: canonical,
		RepoRoot:     repoDir,
		RepoGitDir:   regularRepositoryGitDirForTest(t, repoDir),
		BranchName:   "wt-detached-restamp",
	})
	require.NoError(t, cwErr)
	// Detach HEAD.
	headSHA, err := gitutil.Output(context.Background(), wtDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	run(t, wtDir, "git", "checkout", "--detach", strings.TrimSpace(headSHA))

	svc.restampWorktreeBranch(context.Background(), "wt-detached-1", wtDir)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), "wt-detached-1")
	require.NoError(t, err)
	assert.Equal(t, "wt-detached-restamp", row.BranchName,
		"detached HEAD must NOT overwrite branch_name with empty; the row's last branch identity is the best we have for fallback delete")
}

func TestExecuteUseCurrent_ReusesTrackedWorktree(t *testing.T) {
	t.Parallel()

	// executeUseCurrent must return the existing tracked ID when its worktree
	// already has a database row.
	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-track-fail")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-track-fail", wtDir)

	// Store the canonical path before executeUseCurrent probes the worktree.
	canonicalPath := pathutil.Canonicalize(wtDir)
	_, cwErr := svc.Queries.CreateWorktree(context.Background(), db.CreateWorktreeParams{
		ID:           "pre-claimed",
		WorktreePath: canonicalPath,
		RepoRoot:     repoDir,
		RepoGitDir:   regularRepositoryGitDirForTest(t, repoDir),
		BranchName:   "wt-track-fail",
	})
	require.NoError(t, cwErr)
	// The existing row supplies the result's WorktreeID.
	result, err := svc.executeUseCurrent(context.Background(), gitModePlan{
		Mode:       gitModeUseCurrent,
		WorkingDir: wtDir,
	})
	require.NoError(t, err)
	assert.Equal(t, "pre-claimed", result.WorktreeID,
		"executeUseCurrent must reuse the existing worktree row when one exists for this path")
}

// Local branch with the same name as a remote-tracking ref must be preferred.
// The helper resolves origin/shared to the existing local shared branch
// and checks it out through the common checkout path.
func TestCheckoutBranch_PrefersLocalOverRemote(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "local-wins.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	// Seed remote with branch "shared".
	seedDir := initRepo(t)
	run(t, seedDir, "git", "remote", "add", "origin", bareDir)
	run(t, seedDir, "git", "push", "-u", "origin", "HEAD")
	run(t, seedDir, "git", "checkout", "-b", "shared")
	run(t, seedDir, "git", "commit", "--allow-empty", "-m", "remote-shared")
	run(t, seedDir, "git", "push", "-u", "origin", "shared")

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "fetch", "origin")
	// Pre-create a *local* branch with the same name; checkout of
	// "origin/shared" should prefer the local copy.
	run(t, repoDir, "git", "branch", "shared")

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "origin/shared"))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "shared", strings.TrimSpace(branch))

	// The local branch must still point at its own (original) commit, not
	// the remote's — i.e. we did NOT recreate it.
	localSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "shared")
	require.NoError(t, err)
	remoteSHA, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "origin/shared")
	require.NoError(t, err)
	assert.NotEqual(t, strings.TrimSpace(localSHA), strings.TrimSpace(remoteSHA))
}

// e2e Spec 6 equivalent: delete a non-worktree branch via the helper,
// asserting that the working directory survives and is now on the target.
func TestDeleteBranch_NonWorktreeFlow(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "stay")
	run(t, repoDir, "git", "checkout", "-b", "to-delete")

	require.NoError(t, deleteBranchInDir(context.Background(), repoDir, "to-delete", "stay"))

	// The working directory still exists.
	_, err := os.Stat(repoDir)
	require.NoError(t, err)

	// HEAD is on stay; to-delete is gone.
	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "stay", strings.TrimSpace(branch))
	out, err := gitutil.Output(context.Background(), repoDir, "branch", "--list", "to-delete")
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(out))
}

// Git accepts a working directory below the repository root, so the delete
// helper must also work when its caller supplies a subdirectory.
func TestDeleteBranch_FromSubdirectory(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "doomed")
	subDir := filepath.Join(repoDir, "deep", "nest")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	require.NoError(t, deleteBranchInDir(context.Background(), subDir, "doomed", "main"))

	out, err := gitutil.Output(context.Background(), repoDir, "branch", "--list", "doomed")
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(out))
}

// Inspect on a repo with no remote configured: origin_exists must be
// false, can_push must be false, but otherwise no error.
func TestInspectBranchDeletion_NoOrigin(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
	require.NoError(t, err)
	assert.False(t, resp.GetGitState().GetOriginExists())
	assert.False(t, resp.GetGitState().GetCanPush())
}

// CheckoutBranch tolerates surrounding whitespace (the helper trims).
func TestCheckoutBranch_TrimsWhitespace(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "target")

	require.NoError(t, checkoutBranchInDir(context.Background(), repoDir, "  target  "))

	branch, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "target", strings.TrimSpace(branch))
}

// CreateBranch inside a linked worktree directory.
func TestCreateBranch_InsideWorktree(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-branch", wtDir)

	require.NoError(t, createBranchInDir(context.Background(), wtDir, "wt-feature", ""))

	branch, err := gitutil.Output(context.Background(), wtDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, "wt-feature", strings.TrimSpace(branch))
}

// InspectBranchDeletion returns the planned branch of an unborn repository.
func TestInspectBranchDeletion_UnbornHEAD(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repoDir := testutil.NewEmptyGitRepo(t)
	_, err := gitutil.Output(t.Context(), repoDir, "rev-parse", "--verify", "HEAD")
	require.Error(t, err)
	require.Equal(t, "refs/heads/main", strings.TrimSpace(run(t, repoDir, "git", "symbolic-ref", "HEAD")))
	resp, err := svc.inspectBranchDeletion(t.Context(), repoDir)
	require.NoError(t, err)
	assert.Equal(t, "main", resp.GetBranchName())
	assert.False(t, resp.GetIsWorktree())
	assert.Empty(t, resp.GetBranches())
	require.NotNil(t, resp.GetGitState())
	assert.False(t, resp.GetGitState().GetHasUncommittedChanges())
	assert.Zero(t, resp.GetGitState().GetDiffAdded())
	assert.Zero(t, resp.GetGitState().GetDiffDeleted())
	assert.Zero(t, resp.GetGitState().GetDiffUntracked())
}

// Stress: run inspectBranchDeletion concurrently on the same path; ensure
// no deadlock or panic from the inner errgroup.
func TestInspectBranchDeletion_Concurrent(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "dirty.txt"), []byte("x\n"), 0o644))

	const N = 8
	type result struct {
		resp *leapmuxv1.InspectBranchDeletionResponse
		err  error
	}
	results := make(chan result, N)
	for range N {
		go func() {
			resp, err := svc.inspectBranchDeletion(context.Background(), repoDir)
			results <- result{resp, err}
		}()
	}
	for range N {
		r := <-results
		require.NoError(t, r.err)
		assert.True(t, r.resp.GetGitState().GetHasUncommittedChanges())
	}
}

// CheckoutBranch handler rejects whitespace-only via the helper.
func TestCheckoutBranch_RejectsWhitespaceMaps(t *testing.T) {
	t.Parallel()

	// Sanity-check that the helper error class matches what the handler
	// would surface as InvalidArgument. (We don't go through the
	// dispatcher here — IsBranchNameError is the handler's contract.)
	err := checkoutBranchInDir(context.Background(), "/no/path", "  ")
	require.Error(t, err)
	assert.True(t, gitutil.IsBranchNameError(err), "want BranchNameError, got %v", err)
}

// TestPushBranch_CleanTreeSkipsWIPCommit verifies that a clean working
// tree skips the `git add` / `commit -m WIP` step, but any unpushed
// commits must still reach the remote.
func TestPushBranch_CleanTreeSkipsWIPCommit(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-clean.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "push-clean")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "first feature commit")
	run(t, repoDir, "git", "push", "-u", "origin", "push-clean")
	// One unpushed commit on top of the tracked branch, but the working
	// tree is clean — no `git add` / `git commit -m WIP` should fire.
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "real feature commit")
	createAgentForPath(t, svc, "agent-push-clean", repoDir)

	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	// HEAD subject must be the real commit, not a WIP that the push
	// path inserted on top.
	msg, err := gitutil.Output(context.Background(), repoDir, "log", "-1", "--pretty=%s")
	require.NoError(t, err)
	assert.Equal(t, "real feature commit", strings.TrimSpace(msg))

	// No "WIP" anywhere in this branch's history (excluding the base
	// reachable from main).
	log, err := gitutil.Output(context.Background(), repoDir, "log", "--pretty=%s", "origin/main..HEAD")
	require.NoError(t, err)
	for line := range strings.SplitSeq(strings.TrimSpace(log), "\n") {
		assert.NotEqual(t, "WIP", strings.TrimSpace(line), "no WIP commit must be inserted on a clean tree")
	}

	// And the remote received the new commit.
	remoteHead := run(t, bareDir, "git", "rev-parse", "refs/heads/push-clean")
	localHead, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(localHead), strings.TrimSpace(remoteHead))
}

// TestPushBranch_BranchNameWithRegexMetachars verifies that
// pushStatusForPath's `git config -z --get-regexp` call correctly
// escapes regex metacharacters in the branch name. A branch like
// `feat/v1.0+rc1` contains `.`, `/`, and `+` — all valid in git ref
// names and all regex metachars in POSIX ERE. Without escaping, the
// regex would still match by coincidence here, but a name like
// `feat.x` would also wrongly match `feat-x`. We assert the happy path
// (correct resolution) and a deliberate near-miss (different config
// key must NOT be picked up by an unescaped `.`).
func TestPushBranch_BranchNameWithRegexMetachars(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-regex.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	const branchName = "feat/v1.0+rc1"
	run(t, repoDir, "git", "checkout", "-b", branchName)
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "release candidate")
	run(t, repoDir, "git", "push", "-u", "origin", branchName)

	// Also configure a "trap" branch.NAME.remote where NAME has `-` in
	// place of `.` — if QuoteMeta is missing, the unescaped `.` would
	// match this key too and pollute the parsed map.
	run(t, repoDir, "git", "config", "branch.feat/v1-0+rc1.remote", "should-not-match")

	createAgentForPath(t, svc, "agent-regex", repoDir)

	status, err := pushStatusForPath(context.Background(), repoDir, branchName)
	require.NoError(t, err)
	assert.True(t, status.OriginExists, "origin must be detected")
	assert.True(t, status.UpstreamExists, "upstream must resolve through escaped regex")
	assert.False(t, status.RemoteMissing, "remote ref was just pushed")
	assert.Equal(t, proto.Int32(0), comparisonCount(status.Comparison), "branch is fully pushed")
}

// TestPushStatusForPath_RemoteMissing exercises the gitutil.HasRefs
// path that replaced the local remoteRefExists helper. The branch
// still has its upstream config set (so UpstreamExists is true), but
// the locally-cached `refs/remotes/origin/<branch>` ref is gone — the
// dialog should surface this as RemoteMissing so the user knows a
// fetch is required.
// TestPushStatusForPath_UnpushedScopedToOrigin pins the contract that
// when a branch has no upstream set but origin exists, the unpushed
// count walks origin's refs only — not every remote's. Otherwise a
// commit that was pushed to a secondary remote but not origin would be
// silently counted as already-pushed and the "X unpushed commits" badge
// would hide the divergence from origin.
func TestPushStatusForPath_UnpushedScopedToOrigin(t *testing.T) {
	t.Parallel()

	// Two bare remotes, both reachable.
	originBare := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(originBare, 0o755))
	initBareRepo(t, originBare)
	secondaryBare := filepath.Join(t.TempDir(), "secondary.git")
	require.NoError(t, os.MkdirAll(secondaryBare, 0o755))
	initBareRepo(t, secondaryBare)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", originBare)
	run(t, repoDir, "git", "remote", "add", "secondary", secondaryBare)
	// Share the initial commit with both remotes so the count below
	// only reflects work added after diverging from origin.
	run(t, repoDir, "git", "push", "origin", "HEAD")
	run(t, repoDir, "git", "push", "secondary", "HEAD")

	// Branch off WITHOUT setting upstream tracking, then commit once
	// and push to `secondary` ONLY. origin never sees this commit.
	const branchName = "feature/unpushed"
	run(t, repoDir, "git", "checkout", "-b", branchName)
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "secondary-only")
	run(t, repoDir, "git", "push", "secondary", branchName)
	// Confirm there is no branch.*.remote / branch.*.merge config.
	cfg, err := readGitConfigRegexp(context.Background(), repoDir,
		fmt.Sprintf(`^branch\.%s\.(remote|merge)$`, branchName))
	require.NoError(t, err)
	require.Empty(t, cfg, "test setup: branch must have no upstream config")

	status, err := pushStatusForPath(context.Background(), repoDir, branchName)
	require.NoError(t, err)
	assert.True(t, status.OriginExists, "origin remote must be detected")
	assert.False(t, status.UpstreamExists, "branch must have no upstream config")
	// The fix: --remotes=origin counts the commit as unpushed even
	// though it's reachable on secondary. The old --remotes (no
	// suffix) would walk secondary too and return 0.
	assert.Equal(t, proto.Int32(1), comparisonCount(status.Comparison),
		"unpushed count must be scoped to origin's refs, not every remote")
}

func TestParseRevListCount(t *testing.T) {
	t.Parallel()

	for input, expected := range map[string]int32{"0\n": 0, "1\n": 1, "2147483647\n": 2147483647} {
		got, err := parseRevListCount(input)
		require.NoError(t, err)
		assert.Equal(t, expected, got)
	}
	for _, input := range []string{"", "not-a-number", "-1", "+1", "2147483648", "4294967296", "1 2"} {
		_, err := parseRevListCount(input)
		assert.Error(t, err, "input %q", input)
	}
}

func TestPushStatusForPath_RemoteMissing(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "missing.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")

	const branchName = "feature/remote-deleted"
	run(t, repoDir, "git", "checkout", "-b", branchName)
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "wip")
	run(t, repoDir, "git", "push", "-u", "origin", branchName)

	// Drop the local remote-tracking ref to simulate the case where
	// origin was rewritten/deleted out of band; the upstream config
	// is still in place but the local cache no longer knows about it.
	run(t, repoDir, "git", "update-ref", "-d", "refs/remotes/origin/"+branchName)

	status, err := pushStatusForPath(context.Background(), repoDir, branchName)
	require.NoError(t, err)
	assert.True(t, status.OriginExists, "origin remote must still be detected")
	assert.True(t, status.UpstreamExists, "branch.*.remote config is still set")
	assert.True(t, status.RemoteMissing, "deleted remote-tracking ref must flip RemoteMissing")
	// The count no longer short-circuits to 0 here. `upstreamRef..HEAD` is
	// uncountable once the tracking ref is gone, but "commits no origin ref has"
	// still is -- and after the ref is dropped, no remaining origin ref contains
	// the wip commit, so 1 is the locally accurate answer.
	//
	// A pruned upstream must not hide local-only commits from the displayed count.
	// RemoteMissing also requires the pending-work warning.
	assert.Equal(t, proto.Int32(1), comparisonCount(status.Comparison),
		"with the tracking ref gone, the branch-independent count must still report the commit no origin ref has")
}

func TestReadGitConfigRegexp_ReturnsNilWhenNoMatches(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	cfg, err := readGitConfigRegexp(context.Background(), dir, `^branch\.never-exists\.remote$`)
	require.NoError(t, err)
	assert.Nil(t, cfg)
}

func TestReadGitConfigRegexp_ParsesSingleEntry(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	run(t, dir, "git", "config", "remote.origin.url", "git@example.com:org/repo.git")

	cfg, err := readGitConfigRegexp(context.Background(), dir, `^remote\.origin\.url$`)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "git@example.com:org/repo.git", cfg["remote.origin.url"])
	assert.Len(t, cfg, 1)
}

func TestReadGitConfigRegexp_ParsesMultipleEntries(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	run(t, dir, "git", "config", "remote.origin.url", "git@example.com:o/r.git")
	run(t, dir, "git", "config", "branch.main.remote", "origin")
	run(t, dir, "git", "config", "branch.main.merge", "refs/heads/main")

	cfg, err := readGitConfigRegexp(context.Background(), dir, `^(remote\.origin\.url|branch\.main\.(remote|merge))$`)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "git@example.com:o/r.git", cfg["remote.origin.url"])
	assert.Equal(t, "origin", cfg["branch.main.remote"])
	assert.Equal(t, "refs/heads/main", cfg["branch.main.merge"])
}

// TestReadGitConfigRegexp_PreservesValuesWithNewline locks in the
// `-z` framing contract: config values that contain literal newlines
// must come through intact (the `\0` entry terminator, not `\n`,
// separates entries). Git config values can carry newlines through
// shell-escape, so the parser must not split on `\n` beyond the first
// occurrence.
func TestReadGitConfigRegexp_PreservesValuesWithNewline(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	run(t, dir, "git", "config", "leapmux.test.multiline", "line-a\nline-b")

	cfg, err := readGitConfigRegexp(context.Background(), dir, `^leapmux\.test\.multiline$`)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "line-a\nline-b", cfg["leapmux.test.multiline"])
}

// branchSnapshot.toProto projects every field straight through. The
// test pins the fields so a refactor that renames a field or swaps
// two assignments fails loudly instead of silently mismatching the
// proto schema.
func TestBranchSnapshot_ToProto_AllFieldsProjected(t *testing.T) {
	t.Parallel()

	snap := branchSnapshot{
		diffAdded:     11,
		diffDeleted:   7,
		diffUntracked: 3,
		hasChanges:    true,
		push: pushStatus{
			Comparison: &leapmuxv1.GitCommitComparison{
				Basis:  leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_FETCHED_ORIGIN,
				Result: &leapmuxv1.GitCommitComparison_AheadCount{AheadCount: 5},
			},
			Publication: &leapmuxv1.GitPublication{
				DestinationRef: "refs/heads/feature",
				State:          leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_DIFFERENT,
			},
			UpstreamExists: true,
			RemoteMissing:  true,
			OriginExists:   true,
		},
	}
	gs := snap.toProto("feature-x")
	assert.Equal(t, int32(11), gs.GetDiffAdded())
	assert.Equal(t, int32(7), gs.GetDiffDeleted())
	assert.Equal(t, int32(3), gs.GetDiffUntracked())
	assert.True(t, gs.GetHasUncommittedChanges())
	assert.Same(t, snap.push.Comparison, gs.GetComparison())
	assert.Same(t, snap.push.Publication, gs.GetPublication())
	assert.True(t, gs.GetUpstreamExists())
	assert.True(t, gs.GetRemoteBranchMissing())
	assert.True(t, gs.GetOriginExists())
	// CanPush is OriginExists && branchName != "" && != "HEAD".
	assert.True(t, gs.GetCanPush())
}

// CanPush short-circuits to false for detached HEAD (empty branch) and
// for the literal "HEAD" name, even when OriginExists is true.
func TestBranchSnapshot_ToProto_CanPushHonorsBranchName(t *testing.T) {
	t.Parallel()

	snap := branchSnapshot{push: pushStatus{OriginExists: true}}
	assert.False(t, snap.toProto("").GetCanPush(), "detached HEAD must block push")
	assert.False(t, snap.toProto("HEAD").GetCanPush(), `literal "HEAD" must block push`)
	assert.True(t, snap.toProto("main").GetCanPush(), "named branch with origin must allow push")
}

// CanPush also returns false when origin doesn't exist, regardless of
// the branch name — covers the "no remote configured" case.
func TestBranchSnapshot_ToProto_CanPushFalseWithoutOrigin(t *testing.T) {
	t.Parallel()

	snap := branchSnapshot{push: pushStatus{OriginExists: false}}
	assert.False(t, snap.toProto("main").GetCanPush())
}

// parseDiffShortstat extracts (added, deleted) from the `git diff
// --shortstat` line shape. Pinned against every spelling git can emit:
// both clauses, insertions-only, deletions-only, no-change, and the
// stray blank-line a failed `diff HEAD` yields on unborn repos.
func TestParseDiffShortstat(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		in      string
		added   int32
		deleted int32
	}{
		{"empty", "", 0, 0},
		{"both clauses", " 3 files changed, 25 insertions(+), 12 deletions(-)", 25, 12},
		{"insertions only", " 1 file changed, 7 insertions(+)", 7, 0},
		{"deletions only", " 2 files changed, 4 deletions(-)", 0, 4},
		{"single line", " 1 file changed, 1 insertion(+), 1 deletion(-)", 1, 1},
		{"trailing newline", " 1 file changed, 5 insertions(+)\n", 5, 0},
		// Counts exceeding int32 range clamp to math.MaxInt32 instead of wrapping.
		{"int32 overflow clamps", " 1 file changed, 2147483648 insertions(+), 999999999999999999999 deletions(-)", math.MaxInt32, math.MaxInt32},
		// Garbage input shouldn't crash; counts stay zero.
		{"garbage", "fatal: ambiguous argument 'HEAD'", 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			added, deleted := parseDiffShortstat(c.in)
			assert.Equal(t, c.added, added)
			assert.Equal(t, c.deleted, deleted)
		})
	}
}

func TestParseNonNegativeInt32(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int32(0), parseNonNegativeInt32(""))
	assert.Equal(t, int32(0), parseNonNegativeInt32("-"))
	assert.Equal(t, int32(0), parseNonNegativeInt32("-42"))
	assert.Equal(t, int32(0), parseNonNegativeInt32("-999999999999999999999"))
	assert.Equal(t, int32(0), parseNonNegativeInt32("0"))
	assert.Equal(t, int32(123), parseNonNegativeInt32("123"))
	assert.Equal(t, int32(math.MaxInt32), parseNonNegativeInt32("2147483647"))
	assert.Equal(t, int32(math.MaxInt32), parseNonNegativeInt32("2147483648"))
	assert.Equal(t, int32(math.MaxInt32), parseNonNegativeInt32("999999999999999999999"))
}

func TestClampNonNegativeInt32(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int32(0), clampNonNegativeInt32(math.MinInt64))
	assert.Equal(t, int32(0), clampNonNegativeInt32(-1))
	assert.Equal(t, int32(0), clampNonNegativeInt32(0))
	assert.Equal(t, int32(42), clampNonNegativeInt32(42))
	assert.Equal(t, int32(math.MaxInt32), clampNonNegativeInt32(math.MaxInt32))
	assert.Equal(t, int32(math.MaxInt32), clampNonNegativeInt32(int64(math.MaxInt32)+1))
	assert.Equal(t, int32(math.MaxInt32), clampNonNegativeInt32(math.MaxInt64))
}

func TestDiffStatsForPath_FallbackClampsSummedInt32Overflow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	// t.Setenv mutates process-wide PATH, so t.Parallel() is impossible here.
	binDir := t.TempDir()
	fakeGit := `#!/bin/sh
case "$*" in
  *"--shortstat"*)
    echo "fatal: ambiguous argument 'HEAD'" >&2
    exit 128
    ;;
  *"status --porcelain=v2"*)
    printf '1 M. N... 100644 100644 100644 0000000 0000000 a.txt\0'
    printf '1 M. N... 100644 100644 100644 0000000 0000000 b.txt\0'
    exit 0
    ;;
  *"status --porcelain"*)
    printf 'M  a.txt\nM  b.txt\n'
    exit 0
    ;;
  *"--numstat"*)
    printf '2147483647\t2147483647\ta.txt\0'
    printf '2147483647\t2147483647\tb.txt\0'
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
`
	testutil.WriteExecutable(t, filepath.Join(binDir, "git"), fakeGit)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), t.TempDir())
	require.NoError(t, err)
	assert.True(t, hasChanges)
	assert.Zero(t, untracked)
	assert.Equal(t, int32(math.MaxInt32), added, "summed added lines must saturate at math.MaxInt32 instead of overflowing negative")
	assert.Equal(t, int32(math.MaxInt32), deleted, "summed deleted lines must saturate at math.MaxInt32 instead of overflowing negative")
}

// truncateGitHint renders the appended-detail suffix for a degraded-close
// error_hint. The table pins its four branches: empty (no suffix), single-
// line, multi-line (first line only — a toast must stay one line), and
// over-cap (truncated with an ellipsis so a noisy git stderr doesn't overflow
// the toast). The cap is exercised at the boundary (exactly cap → unchanged,
// cap+1 → truncated). Every result is valid UTF-8: Git's stderr ends in a
// multi-byte character or in invalid bytes, and a cut inside a rune does not
// pass protobuf string validation.
func TestTruncateGitHint(t *testing.T) {
	t.Parallel()

	const cap = 160
	cases := []struct {
		name   string
		detail string
		want   string
	}{
		{"empty", "", ""},
		{"whitespace only", "   \t\n  ", ""},
		{"single line", "fatal: bad object HEAD", ": fatal: bad object HEAD"},
		{"multi-line keeps first only", "fatal: bad object HEAD\nwarning: loquacious second line\nthird", ": fatal: bad object HEAD"},
		{"trims surrounding whitespace", "  fatal: dubious ownership  ", ": fatal: dubious ownership"},
		{"exactly cap is unchanged", strings.Repeat("x", cap), ": " + strings.Repeat("x", cap)},
		{"over cap truncates with ellipsis", strings.Repeat("x", cap+1), ": " + strings.Repeat("x", cap-len("…")) + "…"},
		{"over cap with multi-line truncates the first line", strings.Repeat("y", cap+5) + "\nsecond", ": " + strings.Repeat("y", cap-len("…")) + "…"},
		{"a multi-byte rune that ends at the cap stays whole", strings.Repeat("x", 157) + "é!", ": " + strings.Repeat("x", 157) + "é!"},
		{"a multi-byte rune across the cap is dropped whole", strings.Repeat("x", 158) + "é!", ": " + strings.Repeat("x", 157) + "…"},
		{"invalid bytes become one replacement character", "fatal: bad \xff\xfe object", ": fatal: bad \uFFFD object"},
		{"an invalid byte that crosses the cap is dropped", strings.Repeat("x", 158) + "\xff\nsecond", ": " + strings.Repeat("x", 157) + "…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := truncateGitHint(c.detail, cap)
			assert.Equal(t, c.want, got)
			assert.True(t, utf8.ValidString(got), "the hint must be valid UTF-8")
			assert.LessOrEqual(t, len(strings.TrimPrefix(got, ": ")), cap, "the detail stays within the cap")
		})
	}
}

// parseStatusPorcelainCounts walks `git status --porcelain` output and
// reports (untracked count, hasChanges). The fixtures pin the exact
// line shapes git emits — `??` for untracked, `XY` for tracked changes,
// rename arrow notation, and bare empty input.
func TestParseStatusPorcelainCounts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		in         string
		untracked  int32
		hasChanges bool
	}{
		{"empty", "", 0, false},
		{"single untracked", "?? new.txt", 1, true},
		{"two untracked", "?? a.txt\n?? b.txt", 2, true},
		{"modified only", " M tracked.txt", 0, true},
		{
			"mix of tracked and untracked",
			" M a.txt\n?? b.txt\nA  c.txt\n?? d.txt",
			2,
			true,
		},
		{
			"rename does not count as untracked",
			"R  old.txt -> new.txt",
			0,
			true,
		},
		// Trailing blank line (from `strings.Split` + a final `\n`)
		// must not be counted as a change.
		{"trailing blank line", "?? foo\n", 1, true},
		// All-blank input degenerates to no-changes; defensive guard
		// against parsing a slice of empty strings.
		{"only blank lines", "\n\n\n", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			untracked, hasChanges := parseStatusPorcelainCounts(c.in)
			assert.Equal(t, c.untracked, untracked)
			assert.Equal(t, c.hasChanges, hasChanges)
		})
	}
}

// A clean repository has zero changes and no untracked files.
func TestDiffStatsForPath_CleanRepo(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), dir)
	require.NoError(t, err)
	assert.Zero(t, added)
	assert.Zero(t, deleted)
	assert.Zero(t, untracked)
	assert.False(t, hasChanges)
}

// diffStatsForPath against a dirty repo with staged + unstaged +
// untracked changes returns the aggregate counts. The added/deleted
// totals come from `git diff --shortstat HEAD` (staged + unstaged
// combined); untracked comes from `git status --porcelain`.
func TestDiffStatsForPath_StagedUnstagedAndUntracked(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	// Tracked file with one committed line, then a staged delete + an
	// unstaged add — exercises both diff sides ending up in the
	// `diff --shortstat HEAD` total.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nb\nc\n"), 0o644))
	run(t, dir, "git", "add", "tracked.txt")
	run(t, dir, "git", "commit", "-m", "add tracked")
	// Stage a one-line change (delete "b\n").
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nc\n"), 0o644))
	run(t, dir, "git", "add", "tracked.txt")
	// Unstaged: append a new line on top of the staged change.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nc\nd\n"), 0o644))
	// Two untracked files.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new1.txt"), []byte("n1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new2.txt"), []byte("n2\n"), 0o644))

	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), dir)
	require.NoError(t, err)
	assert.True(t, hasChanges)
	assert.Equal(t, int32(2), untracked)
	// Net diff vs HEAD: a, c, d remain after the b removal — one line
	// added (d), one line deleted (b). Numbers come from
	// `git diff --shortstat HEAD`.
	assert.Equal(t, int32(1), added)
	assert.Equal(t, int32(1), deleted)
}

// diffStatsForPath with only untracked files (no tracked diff vs HEAD)
// returns added=deleted=0, untracked>0, hasChanges=true. The
// `git diff --shortstat` clause stays empty in this case because
// untracked files don't appear in the diff.
func TestDiffStatsForPath_OnlyUntracked(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("hello\n"), 0o644))

	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), dir)
	require.NoError(t, err)
	assert.Zero(t, added)
	assert.Zero(t, deleted)
	assert.Equal(t, int32(1), untracked)
	assert.True(t, hasChanges)
}

// listGitBranches on an empty repo (no commits yet) returns an empty
// slice without error — the refactor must not throw on the
// no-refs-yet edge case.
func TestListGitBranches_EmptyRepo(t *testing.T) {
	t.Parallel()

	dir := testutil.NewEmptyGitRepo(t)

	branches, err := listGitBranches(context.Background(), dir)
	require.NoError(t, err)
	assert.Empty(t, branches)
}

// listGitBranches on a repo with no remotes returns only local entries.
// Regression: an earlier draft of the for-each-ref walk yielded
// origin/HEAD-style pseudo-refs even when no remotes existed; this
// asserts the prefix matcher only picks up real branches.
func TestListGitBranches_OnlyLocal(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "alpha")
	run(t, repoDir, "git", "branch", "beta")

	branches, err := listGitBranches(context.Background(), repoDir)
	require.NoError(t, err)
	names := make([]string, 0, len(branches))
	for _, b := range branches {
		assert.False(t, b.IsRemote, "expected only local branches, got remote %q", b.Name)
		names = append(names, b.Name)
	}
	assert.Contains(t, names, "alpha")
	assert.Contains(t, names, "beta")
}

func TestListGitBranches_KeepsRemoteCounterparts(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "counterparts.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	seedDir := initRepo(t)
	run(t, seedDir, "git", "remote", "add", "origin", bareDir)
	run(t, seedDir, "git", "push", "-u", "origin", "HEAD")
	run(t, seedDir, "git", "checkout", "-b", "feat-a")
	run(t, seedDir, "git", "commit", "--allow-empty", "-m", "a")
	run(t, seedDir, "git", "push", "-u", "origin", "feat-a")

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "fetch", "origin", "refs/heads/*:refs/remotes/origin/*")
	run(t, repoDir, "git", "branch", "feat-a", "origin/feat-a")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "local main only")
	tip := func(ref string) string {
		return captureRunOutput(t, repoDir, "git", "rev-parse", ref)
	}
	require.Equal(t, tip("feat-a"), tip("origin/feat-a"))
	require.NotEqual(t, tip("main"), tip("origin/main"))

	branches, err := listGitBranches(t.Context(), repoDir)
	require.NoError(t, err)
	assertBranchInventory(t, branches, []string{"feat-a", "main"}, []string{"origin/feat-a", "origin/main"})
}

// Both remote bases remain available regardless of which one shared tracks.
func TestListGitBranches_NonOriginRemoteSurvivesLocalCollision(t *testing.T) {
	t.Parallel()

	originBare := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(originBare, 0o755))
	initBareRepo(t, originBare)
	upstreamBare := filepath.Join(t.TempDir(), "upstream.git")
	require.NoError(t, os.MkdirAll(upstreamBare, 0o755))
	initBareRepo(t, upstreamBare)

	// Seed both bares with a 'shared' branch.
	seedDir := initRepo(t)
	run(t, seedDir, "git", "remote", "add", "origin", originBare)
	run(t, seedDir, "git", "checkout", "-b", "shared")
	run(t, seedDir, "git", "commit", "--allow-empty", "-m", "shared")
	run(t, seedDir, "git", "push", "-u", "origin", "shared")
	run(t, seedDir, "git", "remote", "add", "upstream", upstreamBare)
	run(t, seedDir, "git", "push", "upstream", "shared")

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", originBare)
	run(t, repoDir, "git", "remote", "add", "upstream", upstreamBare)
	run(t, repoDir, "git", "fetch", "origin", "refs/heads/*:refs/remotes/origin/*")
	run(t, repoDir, "git", "fetch", "upstream", "refs/heads/*:refs/remotes/upstream/*")
	run(t, repoDir, "git", "branch", "--track", "shared", "origin/shared")
	for _, remote := range []string{"origin", "upstream"} {
		t.Run(remote, func(t *testing.T) {
			if remote == "upstream" {
				run(t, repoDir, "git", "branch", "--set-upstream-to=upstream/shared", "shared")
			}
			upstream := captureRunOutput(t, repoDir, "git", "for-each-ref", "--format=%(upstream)", "refs/heads/shared")
			require.Equal(t, "refs/remotes/"+remote+"/shared\n", upstream)
			branches, err := listGitBranches(t.Context(), repoDir)
			require.NoError(t, err)
			assertBranchInventory(t, branches, []string{"main", "shared"}, []string{"origin/shared", "upstream/shared"})
		})
	}
}

// getGitFileStatusEntries: when the only change is `git add`-staged, the
// parallel `git diff --numstat --staged` must apply its line counts.
// The parallelization risked dropping the staged numstat if the loop
// ordering changed; this pins the staged path.
func TestGetGitFileStatusEntries_StagedChanges(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\n"), 0o644))
	run(t, dir, "git", "add", "tracked.txt")
	run(t, dir, "git", "commit", "-m", "add tracked")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("a\nb\nc\n"), 0o644))
	run(t, dir, "git", "add", "tracked.txt")

	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "tracked.txt", files[0].Path)
	// Staged-side numstat populates the StagedLines* fields; the
	// unstaged side must stay zero since there's no working-tree-only
	// change. Pins both halves so the parallelization can't quietly
	// drop one of them.
	assert.Equal(t, int32(2), files[0].StagedLinesAdded, "staged numstat must apply")
	assert.Equal(t, int32(0), files[0].StagedLinesDeleted)
	assert.Equal(t, int32(0), files[0].LinesAdded, "unstaged numstat must not bleed")
	assert.Equal(t, int32(0), files[0].LinesDeleted)
}

// canonicalRepoDir wraps initRepo and resolves any symlinks in the
// returned path. On macOS, `t.TempDir()` returns `/var/folders/...`
// which is a symlink to `/private/var/folders/...`. The ReadGitFile
// handler joins the caller-supplied (unresolved) path with the
// `git rev-parse --show-toplevel` output (resolved), then takes a
// textual filepath.Rel — without canonicalization the two paths
// diverge and Rel produces a bogus `../../../...` path that no ref
// can name. Resolving up-front mirrors what real callers experience
// when they pass a path already canonicalized by the frontend.
func canonicalRepoDir(t *testing.T) string {
	t.Helper()
	dir := initRepo(t)
	resolved, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	return resolved
}

// commitTrackedFile writes content to tracked.txt in repoDir, commits it, and
// returns the path of the file.
func commitTrackedFile(t *testing.T, repoDir, content string) string {
	t.Helper()
	filePath := filepath.Join(repoDir, "tracked.txt")
	require.NoError(t, os.WriteFile(filePath, []byte(content), 0o644))
	run(t, repoDir, "git", "add", "tracked.txt")
	run(t, repoDir, "git", "commit", "-m", "add tracked")
	return filePath
}

// readGitFileResponse decodes the one response of a ReadGitFile dispatch that
// failed with no error.
func readGitFileResponse(t *testing.T, w *testResponseWriter) *leapmuxv1.ReadGitFileResponse {
	t.Helper()
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ReadGitFileResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp
}

// ReadGitFile must reject GIT_FILE_REF_UNSPECIFIED (the proto zero
// value) with InvalidArgument rather than silently falling back to HEAD.
// A silent HEAD fallback would mask a future enum addition that callers
// haven't been taught about.
func TestReadGitFile_RejectsUnspecifiedRef(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	filePath := commitTrackedFile(t, canonicalRepoDir(t), "committed\n")

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_UNSPECIFIED,
	}, w)

	require.Empty(t, w.responses, "unspecified ref must not return a response")
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestReadGitFile_HeadReturnsCommittedContent(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	filePath := commitTrackedFile(t, canonicalRepoDir(t), "committed\n")
	// Overwrite the working tree so HEAD content must come from git
	// rather than the filesystem — proves the handler reads from the
	// ref, not from disk.
	require.NoError(t, os.WriteFile(filePath, []byte("dirty\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.True(t, resp.GetExists())
	assert.Equal(t, "committed\n", string(resp.GetContent()))
	assert.Equal(t, int64(len("committed\n")), resp.GetTotalSize(), "a zero limit reads a file below the default whole")
}

// The file viewer reads at most 256 KiB of each version. A limit cuts the
// content and the total size still reports the whole file, so the viewer can
// say that it truncated the file.
func TestReadGitFile_LimitCutsContentAndReportsTotalSize(t *testing.T) {
	t.Parallel()

	const committed = "0123456789\n"
	for _, tc := range []struct {
		name    string
		limit   int64
		content string
	}{
		{name: "below the size", limit: 4, content: "0123"},
		{name: "at the size", limit: int64(len(committed)), content: committed},
		{name: "above the size", limit: 100, content: committed},
		{name: "one byte", limit: 1, content: "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, d, w := setupTestService(t)
			filePath := commitTrackedFile(t, canonicalRepoDir(t), committed)

			dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
				Path:  filePath,
				Ref:   leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
				Limit: tc.limit,
			}, w)

			resp := readGitFileResponse(t, w)
			assert.True(t, resp.GetExists())
			assert.Equal(t, tc.content, string(resp.GetContent()))
			assert.Equal(t, int64(len(committed)), resp.GetTotalSize())
		})
	}
}

// A blob far larger than the pipe between git and the worker: the read takes
// the first bytes and stops git, which still has the rest to write.
func TestReadGitFile_LimitReadsThePrefixOfALargeBlob(t *testing.T) {
	t.Parallel()

	large := strings.Repeat("0123456789abcdef", 256*1024) // 4 MiB
	_, d, w := setupTestService(t)
	filePath := commitTrackedFile(t, canonicalRepoDir(t), large)

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path:  filePath,
		Ref:   leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
		Limit: 1000,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.True(t, resp.GetExists())
	assert.Equal(t, large[:1000], string(resp.GetContent()))
	assert.Equal(t, int64(len(large)), resp.GetTotalSize())
}

// assertGitReadPrefix asserts that resp holds the first n bytes of whole, and
// the size of all of it. It compares the lengths first, as numbers, so a
// failure does not print megabytes of content.
func assertGitReadPrefix(t *testing.T, resp *leapmuxv1.ReadGitFileResponse, whole string, n int) {
	t.Helper()
	assert.True(t, resp.GetExists())
	assert.Equal(t, int64(len(whole)), resp.GetTotalSize())
	require.Len(t, resp.GetContent(), n, "the length of the content")
	assert.True(t, whole[:n] == string(resp.GetContent()), "the content must be the start of the blob")
}

// `git read` sends no limit unless the user gives --limit. A zero limit reads
// the default, as ReadFile does, and total_size states the size of the whole
// blob.
func TestReadGitFile_ZeroLimitReadsTheDefault(t *testing.T) {
	t.Parallel()

	large := strings.Repeat("0123456789abcdef", 2*contracts.FileReadLimitBytes/16)
	_, d, w := setupTestService(t)
	filePath := commitTrackedFile(t, canonicalRepoDir(t), large)

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	assertGitReadPrefix(t, readGitFileResponse(t, w), large, contracts.FileReadLimitBytes)
}

// One response carries at most the payload budget. A larger limit would build
// a response that the channel refuses, and that `git read` cannot ask again
// for in smaller pieces, because the request has no offset.
func TestReadGitFile_ClampsALimitAboveThePayloadBudget(t *testing.T) {
	t.Parallel()

	const budget = 1 << 20
	large := strings.Repeat("0123456789abcdef", 2*budget/16)
	_, d, w := setupTestService(t, withMaxMessageSize(budget))
	filePath := commitTrackedFile(t, canonicalRepoDir(t), large)

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path:  filePath,
		Ref:   leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
		Limit: 8 << 20,
	}, w)

	assertGitReadPrefix(t, readGitFileResponse(t, w), large, budget)
}

// The budget also caps the default, on a worker whose max_message_size is
// below it.
func TestReadGitFile_ZeroLimitReadsAtMostThePayloadBudget(t *testing.T) {
	t.Parallel()

	const budget = contracts.FileReadLimitBytes / 4
	large := strings.Repeat("0123456789abcdef", 2*contracts.FileReadLimitBytes/16)
	_, d, w := setupTestService(t, withMaxMessageSize(budget))
	filePath := commitTrackedFile(t, canonicalRepoDir(t), large)

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	assertGitReadPrefix(t, readGitFileResponse(t, w), large, budget)
}

func TestReadGitFile_RejectsNegativeLimit(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	filePath := commitTrackedFile(t, canonicalRepoDir(t), "committed\n")

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path:  filePath,
		Ref:   leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
		Limit: -1,
	}, w)

	require.Empty(t, w.responses, "a negative limit must not return a response")
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
}

func TestReadGitFile_StagedReturnsIndexContent(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	filePath := commitTrackedFile(t, repoDir, "v1\n")
	// Stage v2; leave the working tree at v3 so we can distinguish the
	// index from both HEAD and the worktree.
	require.NoError(t, os.WriteFile(filePath, []byte("v2-staged\n"), 0o644))
	run(t, repoDir, "git", "add", "tracked.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("v3-dirty\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path:  filePath,
		Ref:   leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED,
		Limit: 4,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.True(t, resp.GetExists())
	assert.Equal(t, "v2-s", string(resp.GetContent()))
	assert.Equal(t, int64(len("v2-staged\n")), resp.GetTotalSize())
}

func TestReadGitFile_ValidatesEverySelectedRange(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		ref  leapmuxv1.GitFileRef
		move func(t *testing.T, repoDir, filePath, replacement string)
	}{
		{
			name: "HEAD",
			ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
			move: func(t *testing.T, repoDir, _ string, replacement string) {
				commitTrackedFile(t, repoDir, replacement)
			},
		},
		{
			name: "staged",
			ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED,
			move: func(t *testing.T, repoDir, filePath, replacement string) {
				require.NoError(t, os.WriteFile(filePath, []byte(replacement), 0o644))
				run(t, repoDir, "git", "add", "tracked.txt")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			const budget = contracts.FileReadLimitBytes / 4
			const procedure = leapmuxv1connect.WorkerGitServiceReadGitFileProcedure
			_, dispatcher, firstWriter := setupTestService(t, withMaxMessageSize(budget))
			repoDir := canonicalRepoDir(t)
			original := strings.Repeat("0123456789abcdef", 2*budget/16) + "tail"
			filePath := commitTrackedFile(t, repoDir, original)
			dispatch(dispatcher, procedure, &leapmuxv1.ReadGitFileRequest{
				Path: filePath, Ref: tc.ref, Limit: int64(len(original)),
			}, firstWriter)
			first := readGitFileResponse(t, firstWriter)
			require.NotEmpty(t, first.GetBlobOid())
			require.Equal(t, original[:budget], string(first.GetContent()))
			require.Equal(t, int64(len(original)), first.GetTotalSize())

			read := func(offset, limit int64, expectedOID string) *testResponseWriter {
				t.Helper()
				writer := &testResponseWriter{channelID: firstWriter.channelID}
				dispatch(dispatcher, procedure, &leapmuxv1.ReadGitFileRequest{
					Path: filePath, Ref: tc.ref, Offset: offset, Limit: limit, ExpectedBlobOid: expectedOID,
				}, writer)
				return writer
			}
			mustRefuse := func(writer *testResponseWriter, code codes.Code) {
				t.Helper()
				require.Empty(t, writer.responses)
				require.Len(t, writer.errors, 1)
				assert.Equal(t, int32(code), writer.errors[0].code)
			}
			oid := first.GetBlobOid()
			replacement := strings.Repeat("fedcba9876543210", 2*budget/16) + "next"
			replacementFile := filepath.Join(repoDir, "replacement.txt")
			require.NoError(t, os.WriteFile(replacementFile, []byte(replacement), 0o644))
			replacementOID := strings.TrimSpace(run(t, repoDir, "git", "hash-object", "-w", replacementFile))
			run(t, repoDir, "git", "replace", oid, replacementOID)
			again := readGitFileResponse(t, read(0, budget, oid))
			assert.Equal(t, original[:budget], string(again.GetContent()))
			next := readGitFileResponse(t, read(budget, int64(len(original)), oid))
			assert.Equal(t, oid, next.GetBlobOid())
			assert.Equal(t, original[budget:2*budget], string(next.GetContent()))
			tail := readGitFileResponse(t, read(2*budget, math.MaxInt64, oid))
			assert.Equal(t, "tail", string(tail.GetContent()))
			end := readGitFileResponse(t, read(int64(len(original)), math.MaxInt64, oid))
			assert.Empty(t, end.GetContent())
			assert.Equal(t, oid, end.GetBlobOid())
			mustRefuse(read(-1, budget, oid), codes.InvalidArgument)
			mustRefuse(read(1, budget, ""), codes.InvalidArgument)
			mustRefuse(read(int64(len(original))+1, math.MaxInt64, oid), codes.InvalidArgument)
			mustRefuse(read(math.MaxInt64, math.MaxInt64, oid), codes.InvalidArgument)

			// Change the selected ref after a verified prefix has arrived. Both
			// a new download and its continuation must refuse the old identity.
			tc.move(t, repoDir, filePath, replacement)
			mustRefuse(read(0, budget, oid), codes.Aborted)
			mustRefuse(read(budget, budget, oid), codes.Aborted)
			current := readGitFileResponse(t, read(0, budget, ""))
			assert.NotEqual(t, oid, current.GetBlobOid())
			assert.Equal(t, replacement[:budget], string(current.GetContent()))
		})
	}
}

// A path that isn't present at the requested ref must respond with a
// successful response carrying Exists=false rather than surfacing the
// blob-read failure as an RPC error — the frontend distinguishes
// "file not in this ref" (collapse the diff view) from "transport
// failed" (show an error banner).
func TestReadGitFile_MissingFileAtRefReturnsExistsFalse(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	// File exists in the working tree but was never committed or staged.
	filePath := filepath.Join(repoDir, "never-tracked.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("untracked\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.False(t, resp.GetExists(), "missing-at-ref must surface as Exists=false")
	assert.Empty(t, resp.GetContent())
}

// A directory at the ref is a tree, not a file to read.
func TestReadGitFile_DirectoryAtRefReturnsExistsFalse(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	dirPath := filepath.Join(repoDir, "dir")
	require.NoError(t, os.MkdirAll(dirPath, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dirPath, "inside.txt"), []byte("inside\n"), 0o644))
	run(t, repoDir, "git", "add", "dir")
	run(t, repoDir, "git", "commit", "-m", "add dir")

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: dirPath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.False(t, resp.GetExists())
	assert.Empty(t, resp.GetContent())
}

// A file below the root of the repository: the spec joins the ref and the path
// of the file relative to the root.
func TestReadGitFile_ReadsAFileBelowTheRootOfTheRepository(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	dirPath := filepath.Join(repoDir, "dir", "nested")
	require.NoError(t, os.MkdirAll(dirPath, 0o755))
	filePath := filepath.Join(dirPath, "inside.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("inside\n"), 0o644))
	run(t, repoDir, "git", "add", "dir")
	run(t, repoDir, "git", "commit", "-m", "add a nested file")
	// The working tree differs from HEAD, so the content must come from git.
	require.NoError(t, os.WriteFile(filePath, []byte("changed on disk\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: filePath,
		Ref:  leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD,
	}, w)

	resp := readGitFileResponse(t, w)
	assert.True(t, resp.GetExists())
	assert.Equal(t, "inside\n", string(resp.GetContent()))
	assert.Equal(t, int64(len("inside\n")), resp.GetTotalSize())
}

// `git rev-parse --verify --quiet` exits with 1 only for a spec that resolves to
// no object. Every other failure is a failure of the read, which the handler
// answers as an internal error, not as a file that is absent at the ref.
func TestReadGitBlob_ReportsAFailureOtherThanAMissingObjectAsAnError(t *testing.T) {
	t.Parallel()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		repoRoot func(t *testing.T) string
	}{
		// git exits with 128 outside a repository.
		{name: "a directory that is no repository", ctx: context.Background(), repoRoot: func(t *testing.T) string { return t.TempDir() }},
		// The command never starts.
		{name: "a cancelled context", ctx: cancelled, repoRoot: func(t *testing.T) string {
			repoDir := canonicalRepoDir(t)
			commitTrackedFile(t, repoDir, "committed\n")
			return repoDir
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := readGitBlobRange(tc.ctx, tc.repoRoot(t), "HEAD:tracked.txt", gitBlobRange{limit: 100})

			require.Error(t, err)
			assert.NotErrorIs(t, err, errGitBlobNotFound)
			assert.ErrorContains(t, err, "resolve HEAD:tracked.txt: ")
		})
	}
}

// The read resolves the spec to an object ID first, and `git cat-file --batch`
// reads one name per line, so a path that holds a newline still names one blob.
func TestReadGitBlob_ReadsAPathThatHoldsANewline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows file name cannot hold a newline")
	}
	t.Parallel()

	repoDir := canonicalRepoDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "a"), []byte("the file a\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "a\nb.txt"), []byte("the file a, newline, b.txt\n"), 0o644))
	run(t, repoDir, "git", "add", "a", "a\nb.txt")
	run(t, repoDir, "git", "commit", "-m", "add a file whose name holds a newline")

	blob, err := readGitBlobRange(context.Background(), repoDir, "HEAD:a\nb.txt", gitBlobRange{limit: 100})

	require.NoError(t, err)
	assert.Equal(t, "the file a, newline, b.txt\n", string(blob.content))
	assert.Equal(t, int64(len("the file a, newline, b.txt\n")), blob.totalSize)
}

// On Windows, the git on PATH is a launcher that runs the real git as a child
// process, and the kill that ends a read ends the launcher only. The real git
// keeps the pipes open while it waits to write the rest of a blob that the read
// does not need, so a Wait that waits for the pipes does not end on its own. The
// read closes its end of the output first: the real git then fails its write and
// exits, and the read returns after it. A shell script stands in for the launcher
// here. On Windows, every test that reads a prefix of a large blob runs the real
// launcher.
func TestReadGitBlob_EndsTheGitThatAKilledLauncherRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in launcher is a shell script")
	}
	repoDir, large := commitLargeTrackedFile(t)
	endedLog := filepath.Join(t.TempDir(), "ended.log")
	t.Setenv("GIT_ENDED_LOG", endedLog)
	// The subshell runs git as its child, and records the arguments of each git
	// that ends. The line after the subshell keeps the shell from replacing
	// itself with the subshell, so the kill ends the script and not the subshell.
	putGitLauncherOnPath(t, "#!/bin/sh\n(\n\t\"$REAL_GIT\" \"$@\"\n\techo \"$*\" >> \"$GIT_ENDED_LOG\"\n)\nexit $?\n")

	blob, err := readTrackedFilePrefix(t, repoDir)

	require.NoError(t, err)
	assert.Equal(t, large[:1000], string(blob.content))
	assert.Equal(t, int64(len(large)), blob.totalSize)
	// The real git had ended when the read returned. Without the close, only the
	// WaitDelay of the read ends the wait, while the real git still waits to write.
	ended, err := os.ReadFile(endedLog)
	require.NoError(t, err)
	assert.Contains(t, string(ended), "cat-file --batch\n")
}

// A process that holds the stderr of git and never writes, such as a child of
// git that hangs, does not end when the read closes its end of the output. The
// read still returns, gitBlobWaitDelay after the kill, with the prefix that it
// read.
func TestReadGitBlob_ReturnsWhileAnotherProcessHoldsTheStderrOfGit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in launcher is a shell script")
	}
	repoDir, large := commitLargeTrackedFile(t)
	holderPIDFile := filepath.Join(t.TempDir(), "holder.pid")
	t.Setenv("GIT_HOLDER_PID_FILE", holderPIDFile)
	t.Cleanup(func() {
		data, err := os.ReadFile(holderPIDFile)
		if errors.Is(err, os.ErrNotExist) {
			return // The script started no holder, and the test reports that.
		}
		require.NoError(t, err)
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		require.NoError(t, err)
		holder, err := os.FindProcess(pid)
		require.NoError(t, err)
		_ = holder.Kill() // The error only says that the holder ended already.
	})
	// For `git cat-file`, the script starts a process that inherits the stderr of
	// git, never writes to it, and outlives the test unless the cleanup ends it.
	putGitLauncherOnPath(t, "#!/bin/sh\ncase \" $* \" in\n*\" cat-file \"*)\n\tsleep 600 > /dev/null &\n\techo $! > \"$GIT_HOLDER_PID_FILE\"\n\t;;\nesac\n\"$REAL_GIT\" \"$@\"\nexit $?\n")

	blob, err := readTrackedFilePrefix(t, repoDir)

	require.NoError(t, err)
	assert.Equal(t, large[:1000], string(blob.content))
	assert.Equal(t, int64(len(large)), blob.totalSize)
	require.FileExists(t, holderPIDFile, "the script must start the process that holds stderr")
}

// commitLargeTrackedFile commits 4 MiB to tracked.txt in a new repository, far
// more than a pipe holds, and returns the repository and the content.
func commitLargeTrackedFile(t *testing.T) (repoDir, content string) {
	t.Helper()
	repoDir = canonicalRepoDir(t)
	content = strings.Repeat("0123456789abcdef", 256*1024)
	commitTrackedFile(t, repoDir, content)
	return repoDir, content
}

// putGitLauncherOnPath makes script the first git on PATH for the rest of the
// test. The script finds the real git in $REAL_GIT. A test that calls it must
// not call t.Parallel, because t.Setenv panics in a parallel test.
func putGitLauncherOnPath(t *testing.T, script string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	dir := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(dir, "git"), script)
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// readTrackedFilePrefix reads the first 1,000 bytes of tracked.txt at HEAD in
// repoDir, and fails the test when the read does not return.
func readTrackedFilePrefix(t *testing.T, repoDir string) (gitBlob, error) {
	t.Helper()
	var blob gitBlob
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		blob, err = readGitBlobRange(context.Background(), repoDir, "HEAD:tracked.txt", gitBlobRange{limit: 1000})
	}()
	select {
	case <-done:
		return blob, err
	case <-time.After(30 * time.Second):
		t.Fatal("readGitBlobRange did not return after it read the requested range")
		return gitBlob{}, nil
	}
}

// endlessReader answers the byte 'x' for every read and never ends, as git
// would for a blob too large to read whole.
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// countingReader counts the bytes that its reader answers.
type countingReader struct {
	r    io.Reader
	read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

func TestReadBatchBlob_ReadsAtMostTheLimitOfABlob(t *testing.T) {
	t.Parallel()

	const header = "94954abda49de8615a048f8d2e64b5de848e27a1 blob 1000000000\n"
	source := &countingReader{r: io.MultiReader(strings.NewReader(header), endlessReader{})}

	blob, err := readBatchBlobRange(source, gitBlobRange{limit: 10})

	require.NoError(t, err)
	assert.Equal(t, "xxxxxxxxxx", string(blob.content))
	assert.Equal(t, int64(1000000000), blob.totalSize)
	// The header and the content come through one buffered read of 4 KiB.
	assert.LessOrEqual(t, source.read, len(header)+10+4096, "the read must stop at the limit, not at the end of the blob")
}

func TestReadBatchBlob(t *testing.T) {
	t.Parallel()

	const oid = "94954abda49de8615a048f8d2e64b5de848e27a1"
	for _, tc := range []struct {
		name      string
		answer    string
		limit     int64
		content   string
		totalSize int64
	}{
		{name: "a zero limit reads no content", answer: oid + " blob 5\nhello\n", limit: 0, content: "", totalSize: 5},
		{name: "a negative limit reads no content", answer: oid + " blob 5\nhello\n", limit: -1, content: "", totalSize: 5},
		{name: "a limit above the size reads the whole blob", answer: oid + " blob 5\nhello\n", limit: 100, content: "hello", totalSize: 5},
		{name: "a limit at the size reads the whole blob", answer: oid + " blob 5\nhello\n", limit: 5, content: "hello", totalSize: 5},
		{name: "a limit below the size cuts the content", answer: oid + " blob 5\nhello\n", limit: 2, content: "he", totalSize: 5},
		{name: "an empty blob", answer: oid + " blob 0\n\n", limit: 10, content: "", totalSize: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			blob, err := readBatchBlobRange(strings.NewReader(tc.answer), gitBlobRange{limit: tc.limit})

			require.NoError(t, err)
			assert.Equal(t, tc.content, string(blob.content))
			assert.Equal(t, tc.totalSize, blob.totalSize)
		})
	}
}

func TestReadBatchBlob_AnswersNotFoundForAnObjectThatIsNoBlob(t *testing.T) {
	t.Parallel()

	const oid = "56c2439f6a8ed9ea912c1e9b62945fc54cd56c55"
	for _, answer := range []string{
		oid + " missing\n",
		oid + " ambiguous\n",
		oid + " tree 33\n100644 f.txt\n",
	} {
		_, err := readBatchBlobRange(strings.NewReader(answer), gitBlobRange{limit: 10})

		assert.ErrorIs(t, err, errGitBlobNotFound, "answer %q", answer)
	}
}

func TestReadBatchBlob_FailsOnABrokenAnswer(t *testing.T) {
	t.Parallel()

	const oid = "94954abda49de8615a048f8d2e64b5de848e27a1"
	for _, tc := range []struct {
		name   string
		answer string
		limit  int64
		want   string
	}{
		{name: "no answer", answer: "", want: "read the header of git cat-file: EOF"},
		{name: "a header with no newline", answer: oid + " blob 5", want: "read the header of git cat-file: EOF"},
		{name: "a header of four fields", answer: oid + " blob 5 extra\n", want: "unexpected header of git cat-file"},
		{name: "a size that is no number", answer: oid + " blob five\n", want: "unexpected size in the header of git cat-file"},
		{name: "a negative size", answer: oid + " blob -1\n", want: "unexpected size in the header of git cat-file"},
		{name: "content shorter than the size", answer: oid + " blob 10\nhello", limit: 100, want: "read the content of git cat-file: unexpected EOF"},
		{name: "content that ends before the limit", answer: oid + " blob 10\nhel", limit: 5, want: "read the content of git cat-file: unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := readBatchBlobRange(strings.NewReader(tc.answer), gitBlobRange{limit: tc.limit})

			require.Error(t, err)
			assert.NotErrorIs(t, err, errGitBlobNotFound)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestPushStatusForPath_CountsCurrentUnpushedCommits(t *testing.T) {
	t.Parallel()

	bareDir := filepath.Join(t.TempDir(), "resolve-live.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "live-wins")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "c1")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "c2")
	run(t, repoDir, "git", "push", "-u", "origin", "live-wins")
	// Two unpushed commits AFTER the dialog snapshot would have been
	// taken — the live probe must report 2.
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "post-snapshot-1")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "post-snapshot-2")

	got, err := pushStatusForPath(context.Background(), repoDir, "live-wins")
	require.NoError(t, err)
	assert.True(t, got.UpstreamExists)
	assert.Equal(t, proto.Int32(2), comparisonCount(got.Comparison))
}

func TestPushBranch_RecreatesUpstream(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	bareDir := filepath.Join(t.TempDir(), "push-upstream.git")
	require.NoError(t, os.MkdirAll(bareDir, 0o755))
	initBareRepo(t, bareDir)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "remote", "add", "origin", bareDir)
	run(t, repoDir, "git", "push", "-u", "origin", "HEAD")
	run(t, repoDir, "git", "checkout", "-b", "recreate-upstream")
	run(t, repoDir, "git", "commit", "--allow-empty", "-m", "branch commit")
	createAgentForPath(t, svc, "agent-recreate-upstream", repoDir)

	err := svc.pushBranch(context.Background(), repoDir)
	require.NoError(t, err)

	upstream, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "recreate-upstream@{upstream}")
	require.NoError(t, err)
	assert.Equal(t, "origin/recreate-upstream", strings.TrimSpace(upstream))
}

// ensureTrackedWorktreeWith skips the queryGitPathInfo rev-parse fork
// when the caller supplies both repoRoot and branchName. Verify by
// passing synthetic values that DIFFER from what the probe would yield —
// if the function had run the probe, those probe-derived values would
// land in the DB instead. The synthetic values pinning the bypass is
// the only thing this test cares about; we don't trust them via any
// other call site.
func TestEnsureTrackedWorktreeWith_SkipsProbeWhenHintsSupplied(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "track-with-hint-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "real-branch", wtDir)

	const syntheticRoot = "/synthetic/repo/root"
	const syntheticBranch = "hint-only"

	wtID, err := svc.ensureTrackedWorktreeWith(context.Background(), wtDir, syntheticRoot, filepath.Join(syntheticRoot, ".git"), syntheticBranch)
	require.NoError(t, err)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), wtID)
	require.NoError(t, err)
	assert.Equal(t, syntheticRoot, row.RepoRoot, "supplied repoRoot must land in the DB row unmodified")
	assert.Equal(t, syntheticBranch, row.BranchName, "supplied branchName must land in the DB row unmodified")
}

// Cold path with no hints: falls back to queryGitPathInfo. The probe
// runs against the canonicalized worktree path and yields the real
// repo root + branch.
func TestEnsureTrackedWorktreeWith_ProbesWhenBothHintsEmpty(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "track-no-hint-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "probed-branch", wtDir)

	wtID, err := svc.ensureTrackedWorktreeWith(context.Background(), wtDir, "", "", "")
	require.NoError(t, err)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), wtID)
	require.NoError(t, err)
	// Probe walks symlinks; compare canonical forms so /private/var…
	// vs /var… on macOS doesn't trip the assertion.
	expectedRoot, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedRoot, row.RepoRoot),
		"expected probe-derived repoRoot=%q, got %q", expectedRoot, row.RepoRoot)
	assert.Equal(t, "probed-branch", row.BranchName)
}

// Partial-hint path: one empty field still triggers the probe to fill
// it in. The supplied field is preserved; the missing one is derived.
func TestEnsureTrackedWorktreeWith_ProbesToFillSingleMissingHint(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "track-partial-hint-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "partial-branch", wtDir)

	const syntheticRoot = "/synthetic/repo/root"
	wtID, err := svc.ensureTrackedWorktreeWith(context.Background(), wtDir, syntheticRoot, "", "")
	require.NoError(t, err)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), wtID)
	require.NoError(t, err)
	assert.Equal(t, syntheticRoot, row.RepoRoot, "supplied repoRoot must be preserved")
	assert.Equal(t, "partial-branch", row.BranchName, "missing branchName must be filled by the probe")
}

// A stale tracking row cannot attach to the checkout of another repository.
func TestEnsureTrackedWorktreeWith_RefusesConflictingRepositoryHints(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "track-warm-wt")
	run(t, repoDir, "git", "worktree", "add", "-b", "warm-branch", wtDir)

	// First call seeds the row with probe-derived values.
	firstID, err := svc.ensureTrackedWorktreeWith(context.Background(), wtDir, "", "", "")
	require.NoError(t, err)

	// The second call refuses the mismatched repository and preserves the existing row.
	_, err = svc.ensureTrackedWorktreeWith(context.Background(), wtDir, "/bogus", "/bogus/.git", "bogus-branch")
	require.ErrorIs(t, err, errTrackedWorktreeRepository)

	row, err := svc.Queries.GetWorktreeByID(context.Background(), firstID)
	require.NoError(t, err)
	expectedRoot, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	assert.True(t, pathutil.SamePath(expectedRoot, row.RepoRoot),
		"warm-path call must not rewrite repoRoot; expected %q, got %q", expectedRoot, row.RepoRoot)
	assert.Equal(t, "warm-branch", row.BranchName, "warm-path call must not rewrite branchName")
}

// ----- hasTrackedChange unit tests -----

// hasTrackedChange differentiates the "every entry is a plain untracked
// file" case from anything else. The boolean drives the numstat-skip
// optimization in getGitFileStatusEntries, so the matrix below pins
// every status-code combination that should fall on either side.
func TestHasTrackedChange(t *testing.T) {
	t.Parallel()

	untracked := func(path string) *leapmuxv1.GitFileStatusEntry {
		return &leapmuxv1.GitFileStatusEntry{
			Path:           path,
			StagedStatus:   leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED,
			UnstagedStatus: leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED,
		}
	}
	tracked := func(path string, staged, unstaged leapmuxv1.GitFileStatusCode) *leapmuxv1.GitFileStatusEntry {
		return &leapmuxv1.GitFileStatusEntry{Path: path, StagedStatus: staged, UnstagedStatus: unstaged}
	}
	cases := []struct {
		name  string
		files []*leapmuxv1.GitFileStatusEntry
		want  bool
	}{
		{name: "empty", files: nil, want: false},
		{name: "single untracked", files: []*leapmuxv1.GitFileStatusEntry{untracked("a")}, want: false},
		{name: "many untracked", files: []*leapmuxv1.GitFileStatusEntry{untracked("a"), untracked("b"), untracked("c")}, want: false},
		{
			name: "staged modification",
			files: []*leapmuxv1.GitFileStatusEntry{
				tracked("a", leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED),
			},
			want: true,
		},
		{
			name: "unstaged modification",
			files: []*leapmuxv1.GitFileStatusEntry{
				tracked("a", leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_MODIFIED),
			},
			want: true,
		},
		{
			name: "untracked then tracked",
			files: []*leapmuxv1.GitFileStatusEntry{
				untracked("a"),
				tracked("b", leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_DELETED),
			},
			want: true,
		},
		{
			name: "deleted file (unstaged D)",
			files: []*leapmuxv1.GitFileStatusEntry{
				tracked("a", leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_DELETED),
			},
			want: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, hasTrackedChange(c.files))
		})
	}
}

// TestGetGitFileStatusEntries_OnlyUntrackedSkipsNumstat exercises the
// happy-path optimization end-to-end: a repo whose status output is
// nothing but untracked entries still returns them, but without forking
// the two numstat probes. We can't easily observe the absence of a
// subprocess fork from inside the test, so we pin the externally
// observable contract: the returned entries match the untracked-only
// shape (zero line counts on every side) and the call completes
// without error.
func TestGetGitFileStatusEntries_OnlyUntrackedSkipsNumstat(t *testing.T) {
	t.Parallel()

	dir := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "u1.txt"), []byte("a\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "u2.txt"), []byte("b\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "u3.bin"), []byte("\x00\x01\x02"), 0o644))

	files, err := getGitFileStatusEntries(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, files, 3, "every untracked entry must still surface")
	for _, f := range files {
		assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNSPECIFIED, f.GetStagedStatus(),
			"all-untracked branch must leave staged status unset for %q", f.GetPath())
		assert.Equal(t, leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED, f.GetUnstagedStatus(),
			"all-untracked branch must mark entry %q as untracked", f.GetPath())
		assert.Equal(t, int32(0), f.GetLinesAdded(), "no numstat fork ran, so LinesAdded must be zero")
		assert.Equal(t, int32(0), f.GetLinesDeleted())
		assert.Equal(t, int32(0), f.GetStagedLinesAdded())
		assert.Equal(t, int32(0), f.GetStagedLinesDeleted())
	}
}

// ----- branchInfoProbe unit tests -----

// TestBranchInfoProbe_BoundsConcurrentForks pins branchProbeConcurrency as a
// PER-CALL fork budget. It used to be a SetLimit on each per-type scan's own
// errgroup inside hasOtherNonWorktreeTabOnBranch, and those scans run
// concurrently -- so the constant that documents itself as "6 forks" actually
// permitted 6 per branch: 12 with agents+terminals, 18 once the file-tab branch
// landed. Holding the budget on the probe, which is allocated once per call and
// shared by every branch, makes the number the constant names the number the
// worker forks.
func TestBranchInfoProbe_BoundsConcurrentForks(t *testing.T) {
	t.Parallel()

	const limit = 3
	const n = 4 * limit

	probe := newBranchInfoProbe(limit)
	entered := make(chan string, n)
	release := make(chan struct{})
	// Distinct dirs on purpose: singleflight coalesces by key, so same-key
	// lookups would prove nothing about the budget.
	probe.query = func(_ context.Context, dirPath string) (*gitPathInfo, error) {
		entered <- dirPath
		<-release
		return &gitPathInfo{RepoRoot: dirPath}, nil
	}

	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		go func(i int) {
			defer wg.Done()
			_, err := probe.lookup(context.Background(), fmt.Sprintf("/repo-%d", i))
			assert.NoError(t, err)
		}(i)
	}

	// The budget must admit `limit` probes at once...
	for i := range limit {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d probes admitted; the budget must not serialize them", i, limit)
		}
	}
	// ...and not one more while those are still running.
	select {
	case dir := <-entered:
		t.Fatalf("probe for %q ran past the %d-fork budget", dir, limit)
	case <-time.After(200 * time.Millisecond):
	}

	close(release)
	wg.Wait()
	require.Len(t, entered, n-limit, "every queued lookup must run once the budget frees up")
}

// TestBranchInfoProbe_CachesAcrossLookups pins the post-completion
// cache contract: once a lookup succeeds for a workingDir, subsequent
// lookups for that same dir return the cached value without forking
// queryGitPathInfo again. The probe is allocated per
// hasOtherNonWorktreeTabOnBranch call, so we exercise it directly here.
func TestBranchInfoProbe_CachesAcrossLookups(t *testing.T) {
	t.Parallel()

	probe := newBranchInfoProbe(branchProbeConcurrency)
	dir := initRepo(t)
	ctx := context.Background()

	first, err := probe.lookup(ctx, dir)
	require.NoError(t, err)
	require.NotNil(t, first)
	second, err := probe.lookup(ctx, dir)
	require.NoError(t, err)
	assert.Same(t, first, second, "second lookup must return the cached pointer, not a fresh fetch")
}

// TestBranchInfoProbe_CoalescesConcurrentMisses pins the singleflight
// contract: when many goroutines miss the cache for the same key at
// the same time, only one queryGitPathInfo runs. The bare-map version
// of this code had each goroutine fork its own rev-parse — the
// singleflight wrapper coalesces them.
//
// We verify by snapshotting the result pointer from every goroutine
// and asserting they're all identical. queryGitPathInfo returns a
// freshly-allocated *gitPathInfo per call, so identity equality across
// every result proves only one underlying fetch ran (or all but one
// observed the cache after the first finished — both are acceptable;
// the bare-map version could not guarantee this).
func TestBranchInfoProbe_CoalescesConcurrentMisses(t *testing.T) {
	t.Parallel()

	probe := newBranchInfoProbe(branchProbeConcurrency)
	dir := initRepo(t)
	ctx := context.Background()
	const n = 16

	results := make([]*gitPathInfo, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	start := make(chan struct{})
	for i := range n {
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = probe.lookup(ctx, dir)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoErrorf(t, err, "goroutine %d", i)
	}
	for i := 1; i < n; i++ {
		assert.Samef(t, results[0], results[i],
			"every concurrent lookup must observe the same cached *gitPathInfo (goroutine %d differed)", i)
	}
}

// TestBranchInfoProbe_DifferentKeysIndependent pins the negative case:
// the singleflight key is the workingDir, so lookups for different dirs
// must each fork their own queryGitPathInfo and produce distinct
// *gitPathInfo values.
func TestBranchInfoProbe_DifferentKeysIndependent(t *testing.T) {
	t.Parallel()

	probe := newBranchInfoProbe(branchProbeConcurrency)
	repoA := initRepo(t)
	repoB := initRepo(t)
	ctx := context.Background()

	a, err := probe.lookup(ctx, repoA)
	require.NoError(t, err)
	b, err := probe.lookup(ctx, repoB)
	require.NoError(t, err)
	assert.NotSame(t, a, b, "different workingDirs must produce different *gitPathInfo")
	assert.NotEqual(t, a.RepoRoot, b.RepoRoot, "different repos must report different repoRoots")
}

// A live follower retries a canceled leader's result after joining the actual
// singleflight call. A later cache read cannot satisfy the retry assertions.
func TestBranchInfoProbe_WaiterSurvivesLeaderCancellation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const followers = 8
		probe := newBranchInfoProbe(branchProbeConcurrency)
		leaderEntered := make(chan struct{})
		releaseLeader := make(chan struct{})
		releaseRetry := make(chan struct{})
		finishLeader := sync.OnceFunc(func() { close(releaseLeader) })
		finishRetry := sync.OnceFunc(func() { close(releaseRetry) })
		defer finishLeader()
		defer finishRetry()
		want := &gitPathInfo{RepoRoot: "/repo", BranchName: "main"}
		var queryCalls atomic.Int32
		probe.query = func(ctx context.Context, _ string) (*gitPathInfo, error) {
			if queryCalls.Add(1) == 1 {
				close(leaderEntered)
				<-releaseLeader
				return nil, ctx.Err()
			}
			<-releaseRetry
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return want, nil
		}
		leaderCtx, cancelLeader := context.WithCancel(context.Background())
		defer cancelLeader()
		leaderDone := make(chan error, 1)
		go func() {
			_, err := probe.lookup(leaderCtx, "/repo")
			leaderDone <- err
		}()
		<-leaderEntered
		type result struct {
			info *gitPathInfo
			err  error
		}
		results := make(chan result, followers)
		for range followers {
			go func() {
				info, err := probe.lookup(context.Background(), "/repo")
				results <- result{info: info, err: err}
			}()
		}
		// The first query holds its flight open. Every follower must finish
		// runnable work and join that flight before this Wait returns.
		synctest.Wait()
		assert.Equal(t, int32(1), queryCalls.Load())
		assert.Empty(t, results)
		cancelLeader()
		finishLeader()
		// Hold the retry too, proving live followers do not return the
		// canceled result or consume a result that was already cached.
		synctest.Wait()
		assert.Equal(t, int32(2), queryCalls.Load())
		assert.Empty(t, results)
		finishRetry()
		assert.ErrorIs(t, <-leaderDone, context.Canceled)
		for range followers {
			got := <-results
			require.NoError(t, got.err)
			assert.Same(t, want, got.info)
		}
		cached, err := probe.lookup(context.Background(), "/repo")
		require.NoError(t, err)
		assert.Same(t, want, cached)
		assert.Equal(t, int32(2), queryCalls.Load())
	})
}

// TestBranchInfoProbe_AllCallersCancelledPropagates pins the negative
// case: when every caller's ctx is dead, lookup must NOT loop
// forever via the retry path — it returns the ctx error promptly.
// The for-loop's retry guard requires `ctx.Err() == nil`, so a
// dead caller-ctx falls through to `return nil, err` on the first
// pass.
func TestBranchInfoProbe_AllCallersCancelledPropagates(t *testing.T) {
	t.Parallel()

	probe := newBranchInfoProbe(branchProbeConcurrency)
	dir := initRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel BEFORE the call

	done := make(chan error, 1)
	go func() {
		_, err := probe.lookup(ctx, dir)
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled,
			"a caller with a dead ctx must get a ctx error, not spin in the retry loop")
	case <-time.After(2 * time.Second):
		t.Fatal("lookup did not return on a pre-cancelled ctx — retry loop probably looped forever")
	}
}

// TestBranchInfoProbe_Matches verifies the predicate composition: a
// lookup whose repoRoot matches and whose branch matches returns true;
// every mismatch returns false. The mismatch matrix here is what makes
// hasOtherNonWorktreeTabOnBranch safe across multi-worktree repos.
func TestBranchInfoProbe_Matches(t *testing.T) {
	t.Parallel()

	probe := newBranchInfoProbe(branchProbeConcurrency)
	dir := initRepo(t)
	ctx := context.Background()
	info, err := queryGitPathInfo(ctx, dir)
	require.NoError(t, err)
	branch := branchOrShortSHA(info)
	require.NotEmpty(t, branch)

	got, err := probe.matches(ctx, dir, info.CommonDir, branch)
	require.NoError(t, err)
	assert.True(t, got, "same repo + same branch must match")

	got, err = probe.matches(ctx, dir, info.CommonDir, "definitely-not-the-branch")
	require.NoError(t, err)
	assert.False(t, got, "branch mismatch must not match")

	// The matches probe should refuse to match a working dir whose
	// repoRoot is "other" — this is what keeps two different repos with
	// the same branch name (e.g. "main") from cross-matching.
	other := initRepo(t)
	got, err = probe.matches(ctx, dir, other, branch)
	require.NoError(t, err)
	assert.False(t, got, "repoRoot mismatch must not match")
}

// TestSnapshotStatsPath_CanonicalizesNonWorktreePath pins the
// canonical-path invariant: for a non-worktree path, snapshotStatsPath
// canonicalizes dirPath (resolving symlinks and cleaning trailing slashes)
// so callers receive a normalized native path.
func TestSnapshotStatsPath_CanonicalizesNonWorktreePath(t *testing.T) {
	t.Parallel()

	// Build a non-worktree info pointing at a canonical path.
	info := &gitPathInfo{
		IsWorktree: false,
		TopLevel:   "/canonical/repo",
		RepoRoot:   "/canonical/repo",
	}
	// A raw dirPath with a redundant trailing slash exercises the
	// Canonicalize call (which strips it) without depending on the
	// host having a specific symlink layout.
	got := snapshotStatsPath(info, "/canonical/repo/")
	want := pathutil.Canonicalize("/canonical/repo/")
	assert.Equal(t, want, got,
		"non-worktree snapshotStatsPath must canonicalize dirPath")
}

// TestSnapshotStatsPath_WorktreeUsesTopLevel pins the worktree-case
// branch: info.TopLevel is already canonicalized by queryGitPathInfo,
// so snapshotStatsPath must return it verbatim (NOT re-canonicalize a
// possibly-different dirPath).
func TestSnapshotStatsPath_WorktreeUsesTopLevel(t *testing.T) {
	t.Parallel()

	info := &gitPathInfo{
		IsWorktree: true,
		TopLevel:   "/canonical/worktree",
		RepoRoot:   "/canonical/repo",
	}
	got := snapshotStatsPath(info, "/some/other/dir")
	assert.Equal(t, "/canonical/worktree", got,
		"worktree-case snapshotStatsPath must return info.TopLevel — already canonical, ignores dirPath")
}

// TestExecuteCreateBranch_InsideWorktreeTracksAssociation pins the
// regression where executeCreateBranch left WorktreeID empty when the
// working dir lived in a linked worktree. Mirror of the executeCheckoutBranch
// case: a later agent-tab CloseTab(REMOVE) used to silently degrade to KEEP
// because GetWorktreeForTab returned sql.ErrNoRows.
func TestExecuteCreateBranch_InsideWorktreeTracksAssociation(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-createbranch")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-base", wtDir)

	result, err := svc.executeCreateBranch(context.Background(), gitModePlan{
		Mode:              gitModeCreateBranch,
		WorkingDir:        wtDir,
		PlannedWorkingDir: wtDir,
		BranchName:        "feat-in-wt",
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.WorktreeID,
		"executeCreateBranch in a linked worktree must register the worktree association so REMOVE-on-close finds the row")
	row, err := svc.Queries.GetWorktreeByID(context.Background(), result.WorktreeID)
	require.NoError(t, err)
	gotPath, err := filepath.EvalSymlinks(row.WorktreePath)
	require.NoError(t, err)
	wantPath, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	assert.Equal(t, wantPath, gotPath, "tracked worktree row must point at the worktree dir")
	require.NotNil(t, result.Rollback.CreatedBranch, "rollback metadata must survive the attach step")
	assert.Equal(t, "feat-in-wt", result.Rollback.CreatedBranch.CreatedBranch)
}

// TestExecuteCheckoutBranch_AttachFailureLeavesHeadAlone pins the
// probe-before-mutation contract: if attachWorktreeIfPresent fails
// (e.g. ctx cancellation, DB error) the checkout MUST NOT have run.
// Earlier revisions did checkout-then-attach, so a probe failure after
// the checkout left the working tree on the new branch with no tab
// linkage — the exact "REMOVE-on-close degrades to KEEP" hazard.
func TestExecuteCheckoutBranch_AttachFailureLeavesHeadAlone(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	run(t, repoDir, "git", "branch", "target")
	wtDir := filepath.Join(t.TempDir(), "wt-checkout-cancel")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-source", wtDir)

	// Cancel before invoking — attachWorktreeIfPresent's queryGitPathInfo
	// runs first and surfaces context.Canceled, so the checkout never
	// gets to mutate HEAD.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	headBefore, err := gitutil.Output(context.Background(), wtDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)

	_, err = svc.executeCheckoutBranch(ctx, gitModePlan{
		Mode:           gitModeCheckoutBranch,
		WorkingDir:     wtDir,
		CheckoutTarget: "target",
	})
	require.Error(t, err, "ctx-canceled probe must surface as an error from executeCheckoutBranch")

	headAfter, err := gitutil.Output(context.Background(), wtDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(headBefore), strings.TrimSpace(headAfter),
		"failed attach must abort before checkout; HEAD must remain on the original branch")
}

// TestAttachWorktreeIfPresent_NotARepoIsBenignNoOp pins the
// errNotGitRepo distinction: a dir that's just not a git repo is fine
// (no association to make), and the helper returns nil with no rollback
// requested. This is the path executeUseCurrent takes for plain-dir
// agents (no git context at all).
func TestAttachWorktreeIfPresent_NotARepoIsBenignNoOp(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	notRepo := t.TempDir()
	result := &gitModeResult{WorkingDir: notRepo}
	err := svc.attachWorktreeIfPresent(context.Background(), result, notRepo)
	require.NoError(t, err, "non-repo dir must be a silent no-op (errNotGitRepo)")
	assert.Empty(t, result.WorktreeID, "no worktree association to make for a non-repo dir")
}

// TestAttachWorktreeIfPresent_CtxCanceledSurfacesError pins the
// queryGitPathInfo-ctx-error path: cancellation must NOT be conflated
// with "not a repo" (the previous behaviour). Without this distinction,
// a cancelled OpenAgent silently registered the tab without worktree
// linkage and the user lost cleanup-on-close.
func TestAttachWorktreeIfPresent_CtxCanceledSurfacesError(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-attach-cancel")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-attach-cancel", wtDir)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result := &gitModeResult{WorkingDir: wtDir}
	err := svc.attachWorktreeIfPresent(ctx, result, wtDir)
	require.Error(t, err, "ctx-cancel must surface from attachWorktreeIfPresent — not silently degrade to nil")
	assert.Empty(t, result.WorktreeID, "failed attach must leave WorktreeID empty for the caller to handle")
}

// TestCheckoutBranchInDir_HasRefsErrorIsFatal pins the regression
// where a HasRefs probe failure caused the function to fall through to
// `git checkout origin/foo` against an unmodified target — landing on
// a DETACHED HEAD when checkout.guess=false (set by some corporate /
// hardened git installs). The fix surfaces the probe error so the user
// gets a clean failure instead of silent detached-HEAD damage.
//
// We simulate the failure by passing a non-existent workingDir, which
// makes `git show-ref` fail at the "not a git repo" gate. With the
// fall-through bug, the function would then attempt `git checkout
// origin/foo` (which also fails) but the FIRST failure is the one that
// matters — we assert the error message identifies the resolve step.
func TestCheckoutBranchInDir_HasRefsErrorIsFatal(t *testing.T) {
	t.Parallel()

	notRepo := filepath.Join(t.TempDir(), "not-a-git-dir")
	require.NoError(t, os.MkdirAll(notRepo, 0o755))

	err := checkoutBranchInDir(context.Background(), notRepo, "origin/anything")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve",
		"HasRefs probe failure must surface as a resolve error, not fall through to a detached-HEAD checkout")
}

// TestDiffStatsForPath_UnbornHEADFallsBackToNumstat pins the unborn-
// HEAD recovery: when `git diff --shortstat HEAD` fails because HEAD
// doesn't exist yet (newly-initialized repo with staged content), the
// helper falls back to per-file numstat from getGitFileStatusEntries
// so staged line counts are still reported. Previously this returned
// 0/0 silently, hiding the scope of unsaved work from the close prompt.
func TestDiffStatsForPath_UnbornHEADFallsBackToNumstat(t *testing.T) {
	t.Parallel()

	dir := testutil.NewEmptyGitRepo(t)
	// Stage a file with 3 added lines. No initial commit, so HEAD is
	// unborn.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f.txt"), []byte("a\nb\nc\n"), 0o644))
	run(t, dir, "git", "add", "f.txt")

	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), dir)
	require.NoError(t, err, "unborn HEAD must NOT propagate as a diffStatsForPath error")
	assert.True(t, hasChanges, "porcelain status must still report changes")
	assert.Equal(t, int32(0), untracked, "the staged file is not untracked")
	assert.Equal(t, int32(3), added, "staged additions must come through via the per-file numstat fallback")
	assert.Equal(t, int32(0), deleted)
}

// TestQueryGitPathInfo_CtxCanceledDoesNotMasqueradeAsNotARepo pins the
// queryGitPathInfo error-distinguishing fix: a ctx-canceled subprocess
// must surface ctx.Canceled (or wrapped form), not errNotGitRepo. The
// upstream consequence: GetGitInfo's handler routes errNotGitRepo to
// IsGitRepo=false but any other error to an RPC failure; previously a
// dispatcher-ctx cancellation conflated as errNotGitRepo silently
// hid the form behind a "not a git repo" verdict.
func TestQueryGitPathInfo_CtxCanceledDoesNotMasqueradeAsNotARepo(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := queryGitPathInfo(ctx, repoDir)
	require.Error(t, err, "cancelled ctx must surface as an error from queryGitPathInfo")
	assert.NotErrorIs(t, err, errNotGitRepo,
		"ctx cancellation must NOT be conflated with errNotGitRepo; got %v", err)
}

// TestInspectBranchChange_CtxCanceledDoesNotMasqueradeAsNotARepo pins
// the goroutine-level error routing in inspectBranchChange's errgroup:
// when the outer ctx is cancelled, queryGitPathInfo returns
// context.Canceled. An earlier revision blanket-wrapped any infoErr as
// errNotGitRepo before returning to the errgroup, and the wait-handler
// then mapped it to "not a git repository" for a real repo. The fix
// returns the raw error from the goroutine and only maps to "not a git
// repository" when infoErr really is errNotGitRepo.
func TestInspectBranchChange_CtxCanceledDoesNotMasqueradeAsNotARepo(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.inspectBranchChange(ctx, repoDir)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "not a git repository",
		"cancelled inspectBranchChange against a real repo must NOT report 'not a git repository'")
}

// TestInspectBranchDeletion_CtxCanceledDoesNotMasqueradeAsNotARepo
// mirrors the change-branch case for the deletion-inspect goroutines.
// Cancelled contexts must return the raw cancellation error rather than
// misreporting the repository as errNotGitRepo, regardless of whether the
// caller passed a branch hint.
func TestInspectBranchDeletion_CtxCanceledDoesNotMasqueradeAsNotARepo(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	repoDir := initRepo(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.inspectBranchDeletion(ctx, repoDir)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "not a git repository",
		"cancelled inspectBranchDeletion against a real repo must NOT report 'not a git repository'")
}

// TestRemoveWorktreeFromDisk_DeletesCurrentHEADNotStampedBranch pins
// the live-HEAD probe added to removeWorktreeFromDisk. The DB row's
// branch_name is stamped at attach time but an external `git checkout`
// (or executeCheckoutBranch's post-attach switch) can move HEAD without
// updating the row. Trusting wt.BranchName would attempt
// `git branch -D <stamped-name>` against the wrong branch — at worst
// deleting an unrelated branch like `main` that's still the user's
// working branch in the main worktree.
func TestRemoveWorktreeFromDisk_DeletesCurrentHEADNotStampedBranch(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	// Capture the main repo's default branch — we want to prove the
	// helper does NOT delete it even though it's the stamped name on the
	// worktree row below.
	mainBranchOut, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	require.NoError(t, err)
	mainBranch := strings.TrimSpace(mainBranchOut)
	require.NotEmpty(t, mainBranch)

	// Create a worktree on a fresh branch.
	wtDir := filepath.Join(t.TempDir(), "wt-restamp")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-real-branch", wtDir)

	// Manually insert a worktree row whose branch_name is intentionally
	// STALE (claims the worktree is on `mainBranch`, but `git worktree
	// add` above checked it out on `wt-real-branch`). This mimics the
	// attach-before-checkout sequence where the DB row's branch_name
	// drifts vs. live HEAD.
	wtCanon, err := filepath.EvalSymlinks(wtDir)
	require.NoError(t, err)
	repoCanon, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err)
	_, cwErr := svc.Queries.CreateWorktree(context.Background(), db.CreateWorktreeParams{
		ID:           "wt-stale-1",
		WorktreePath: pathutil.Canonicalize(wtCanon),
		RepoRoot:     pathutil.Canonicalize(repoCanon),
		RepoGitDir:   regularRepositoryGitDirForTest(t, pathutil.Canonicalize(repoCanon)),
		BranchName:   mainBranch, // stale: the worktree's actual HEAD is wt-real-branch
	})
	require.NoError(t, cwErr)

	wt, err := svc.Queries.GetWorktreeByID(context.Background(), "wt-stale-1")
	require.NoError(t, err)

	require.NoError(t, svc.removeWorktreeFromDisk(wt, false))

	// The stamped (wrong) branch must still exist on the main repo.
	_, mainExistsErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", mainBranch)
	require.NoError(t, mainExistsErr, "removeWorktreeFromDisk must NOT delete the stamped branch when it disagrees with live HEAD")

	// The actual worktree HEAD branch should have been deleted (it was
	// the branch that the worktree was really on).
	_, realExistsErr := gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "wt-real-branch")
	require.Error(t, realExistsErr, "removeWorktreeFromDisk must delete the live-HEAD branch of the removed worktree")
}

// TestExecuteCheckoutBranch_FailureReturnsPopulatedResult pins the
// return-shape parity between executeCheckoutBranch and
// executeCreateBranch. Earlier executeCheckoutBranch threw away the
// populated `result` (with WorktreeID from a successful attach) on
// checkout failure by returning gitModeResult{}, while
// executeCreateBranch passed `result` back. The mismatch made shared
// post-failure logic unable to read the worktree linkage off a
// checkout failure.
func TestExecuteCheckoutBranch_FailureReturnsPopulatedResult(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	repoDir := initRepo(t)
	wtDir := filepath.Join(t.TempDir(), "wt-checkout-fail")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-source", wtDir)

	// Checkout target doesn't exist — checkout will fail, but the
	// preceding attachWorktreeIfPresent should have populated WorktreeID.
	res, err := svc.executeCheckoutBranch(context.Background(), gitModePlan{
		Mode:           gitModeCheckoutBranch,
		WorkingDir:     wtDir,
		CheckoutTarget: "does-not-exist-anywhere",
	})
	require.Error(t, err, "non-existent checkout target must fail")
	assert.Equal(t, wtDir, res.WorkingDir,
		"executeCheckoutBranch must surface the populated WorkingDir even on checkout failure")
	assert.NotEmpty(t, res.WorktreeID,
		"executeCheckoutBranch must surface the WorktreeID set by attachWorktreeIfPresent before the checkout failed")
}

// TestDiffStatsForPath_FallbackSurfacesShortstatErrOnEmptyEntries pins
// the disagreement-aware fallback fix. If shortstat fails AND
// getGitFileStatusEntries returns no entries despite outer porcelain
// status saying hasChanges=true, the two inner probes disagree — the
// inner v2 status silently failed. Surface the shortstat error rather
// than reporting 0/0 to the close-prompt.
//
// We provoke the disagreement by passing a directory that has been
// nuked AFTER the outer probes run. Practically that's hard to time
// from a unit test, so instead we verify the simpler happy-path
// branch: the fallback DOES return the right counts on unborn HEAD
// (already covered by TestDiffStatsForPath_UnbornHEADFallsBackToNumstat
// — this test pins the EMPTY case: unborn HEAD with no staged files
// reports 0/0 cleanly with no error.)
func TestDiffStatsForPath_UnbornHEADEmptyRepoReportsZeroChangesCleanly(t *testing.T) {
	t.Parallel()

	dir := testutil.NewEmptyGitRepo(t)

	added, deleted, untracked, hasChanges, err := diffStatsForPath(context.Background(), dir)
	require.NoError(t, err, "an empty unborn-HEAD repo must NOT propagate as an error")
	assert.False(t, hasChanges, "no files staged → hasChanges=false")
	assert.Equal(t, int32(0), added)
	assert.Equal(t, int32(0), deleted)
	assert.Equal(t, int32(0), untracked)
}

func TestUnconfirmedRemovalPreservesEveryGitState(t *testing.T) {
	t.Parallel()

	newRepoWithOrigin := func(t *testing.T) (repoDir, bareDir string) {
		t.Helper()
		bareDir = filepath.Join(t.TempDir(), "origin.git")
		require.NoError(t, os.MkdirAll(bareDir, 0o755))
		initBareRepo(t, bareDir)
		repoDir = initRepo(t)
		run(t, repoDir, "git", "remote", "add", "origin", bareDir)
		run(t, repoDir, "git", "push", "origin", "HEAD")
		return repoDir, bareDir
	}
	svc, _, _ := setupTestService(t)
	ctx := context.Background()

	t.Run("clean worktree on a branch with no upstream is preserved", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "no-upstream-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/no-upstream", wtDir)
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/no-upstream",
		})
	})

	t.Run("uncommitted changes hold work", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "dirty-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/dirty", wtDir)
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "x.txt"), []byte("wip\n"), 0o644))
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/dirty",
		})
	})

	t.Run("commits no origin ref has hold work", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "unpushed-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/unpushed", wtDir)
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "local only")
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/unpushed",
		})
	})

	t.Run("a pruned upstream with local commits holds work", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "pruned-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/pruned", wtDir)
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "local only")
		run(t, wtDir, "git", "push", "-u", "origin", "feature/pruned")
		run(t, wtDir, "git", "update-ref", "-d", "refs/remotes/origin/feature/pruned")
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/pruned",
		})
	})

	t.Run("detached HEAD with local commits holds work", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "detached-wt")
		run(t, repoDir, "git", "worktree", "add", "--detach", wtDir)
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "detached local commit")
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "",
		})
	})

	t.Run("clean detached HEAD at a pushed commit is preserved", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "detached-clean-wt")
		run(t, repoDir, "git", "worktree", "add", "--detach", wtDir)
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "",
		})
	})

	t.Run("preserves a changed branch and its recorded branch", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		wtDir := filepath.Join(t.TempDir(), "moved-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/recorded", wtDir)
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "c1")
		run(t, wtDir, "git", "push", "-u", "origin", "feature/recorded")
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "c2")
		run(t, wtDir, "git", "checkout", "-b", "feature/actual")
		run(t, wtDir, "git", "push", "-u", "origin", "feature/actual")
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/recorded",
		})
	})

	t.Run("preserves local commits with no origin", func(t *testing.T) {
		repoDir := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "no-origin-wt")
		run(t, repoDir, "git", "worktree", "add", "-b", "feature/local", wtDir)
		run(t, wtDir, "git", "commit", "--allow-empty", "-m", "local")
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/local",
		})

		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "x.txt"), []byte("wip\n"), 0o644))
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: wtDir, RepoRoot: repoDir, RepoGitDir: regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/local",
		})
	})

	t.Run("a worktree whose directory is gone does not authorize deletion", func(t *testing.T) {
		repoDir, _ := newRepoWithOrigin(t)
		assertUnconfirmedWorktreePreserved(t, svc, ctx, db.Worktree{
			WorktreePath: filepath.Join(t.TempDir(), "never-existed"),
			RepoRoot:     repoDir,
			RepoGitDir:   regularRepositoryGitDirForTest(t, repoDir), BranchName: "feature/gone",
		})
	})
}

// assertUnconfirmedWorktreePreserved exercises stale removal without a dirty-state exception.
func assertUnconfirmedWorktreePreserved(t *testing.T, svc *Service, ctx context.Context, wt db.Worktree) {
	t.Helper()
	wt.WorktreePath = pathutil.Canonicalize(wt.WorktreePath)
	stored, err := svc.Queries.CreateWorktree(ctx, db.CreateWorktreeParams{
		ID: id.Generate(), WorktreePath: wt.WorktreePath, RepoRoot: wt.RepoRoot, RepoGitDir: regularRepositoryGitDirForTest(t, wt.RepoRoot), BranchName: wt.BranchName,
	})
	require.NoError(t, err)
	tabID := "closed-" + stored.ID
	createAgentForPath(t, svc, tabID, wt.WorktreePath)
	svc.registerTabForWorktree(stored.ID, leapmuxv1.TabType_TAB_TYPE_AGENT, tabID)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, tabID)))
	before, statErr := os.Stat(wt.WorktreePath)
	var head string
	var status, diff, branches string
	untracked := make(map[string][]byte)
	if statErr == nil {
		head, err = gitutil.Output(ctx, wt.WorktreePath, "rev-parse", "HEAD")
		require.NoError(t, err)
		status, err = gitutil.Output(ctx, wt.WorktreePath, "status", "--porcelain")
		require.NoError(t, err)
		diff, err = gitutil.Output(ctx, wt.WorktreePath, "diff", "HEAD", "--binary")
		require.NoError(t, err)
		branches, err = gitutil.Output(ctx, wt.RepoRoot, "show-ref", "--heads")
		require.NoError(t, err)
		files, err := gitutil.Output(ctx, wt.WorktreePath, "ls-files", "--others", "--exclude-standard", "-z")
		require.NoError(t, err)
		for name := range strings.SplitSeq(files, "\x00") {
			if name == "" {
				continue
			}
			content, err := os.ReadFile(filepath.Join(wt.WorktreePath, name))
			require.NoError(t, err)
			untracked[name] = content
		}
	}
	result := svc.closeAgentTabCommon("user-1", tabID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.WorktreeRemoval)
	if before != nil {
		assert.DirExists(t, wt.WorktreePath)
		after, err := gitutil.Output(ctx, wt.WorktreePath, "rev-parse", "HEAD")
		require.NoError(t, err)
		assert.Equal(t, head, after)
		for _, check := range []struct {
			dir  string
			args []string
			want string
		}{
			{wt.WorktreePath, []string{"status", "--porcelain"}, status},
			{wt.WorktreePath, []string{"diff", "HEAD", "--binary"}, diff},
			{wt.RepoRoot, []string{"show-ref", "--heads"}, branches},
		} {
			got, err := gitutil.Output(ctx, check.dir, check.args...)
			require.NoError(t, err)
			assert.Equal(t, check.want, got)
		}
		for name, want := range untracked {
			got, err := os.ReadFile(filepath.Join(wt.WorktreePath, name))
			require.NoError(t, err)
			assert.Equal(t, want, got)
		}
	}
	row, err := svc.Queries.GetWorktreeByID(ctx, stored.ID)
	require.NoError(t, err)
	assert.False(t, row.DeletedAt.Valid)
	// Remove only this test's closed database rows before reusing its fixture.
	require.NoError(t, svc.Queries.DeleteWorktree(ctx, stored.ID))
}

// TestGetGitFileStatus_AnnotatesStatsFromSubdirectory pins the base path the
// stat pass joins against. `git status --porcelain=v2` emits paths relative to
// the WORKING-TREE ROOT, not to the directory the caller queried, so joining
// them against the queried directory yields "<repo>/frontend/frontend/src/..."
// and every stat fails silently — leaving the sidebar unable to sort the flat
// list by size or modified time. A tab whose working directory is a
// subdirectory of the repo is the common case, so this is the case to pin.
func TestGetGitFileStatus_AnnotatesStatsFromSubdirectory(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	subDir := filepath.Join(repoDir, "frontend", "src")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	content := []byte("export const answer = 42\n")
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "app.ts"), content, 0o644))

	// The whole "frontend/" subtree is untracked, so git would collapse it
	// into one directory row. Add the intent-to-add so status lists the file.
	run(t, repoDir, "git", "add", "-N", "frontend/src/app.ts")

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: filepath.Join(repoDir, "frontend"),
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	var entry *leapmuxv1.GitFileStatusEntry
	for _, f := range resp.GetFiles() {
		if f.GetPath() == "frontend/src/app.ts" {
			entry = f
		}
	}
	require.NotNil(t, entry, "status paths are relative to the working-tree root: %v", resp.GetFiles())
	require.NotNil(t, entry.Size, "size must be set for a file the worker can stat")
	assert.Equal(t, int64(len(content)), entry.GetSize())
	require.NotNil(t, entry.ModTime, "mod_time must be set for a file the worker can stat")
	_, err := time.Parse(time.RFC3339, entry.GetModTime())
	assert.NoError(t, err, "mod_time must be RFC3339: %q", entry.GetModTime())
}

// TestGetGitFileStatus_AnnotatesStatsInAWorktree pins the OTHER half of the
// base-path rule that annotateFileStats documents.
//
// TestGetGitFileStatus_AnnotatesStatsFromSubdirectory cannot see this one: it
// runs against a main-tree repo, where TopLevel and RepoRoot are the same path,
// so passing either one keeps it green. In a linked worktree they differ --
// RepoRoot is the PARENT repo -- and joining a status path onto RepoRoot then
// misses every file, which drops the sidebar's size and modified orders to the
// name tiebreak with no error anywhere.
func TestGetGitFileStatus_AnnotatesStatsInAWorktree(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)
	wtDir := filepath.Join(t.TempDir(), "wt-stats")
	run(t, repoDir, "git", "worktree", "add", "-b", "wt-stats", wtDir)

	content := []byte("worktree-only file\n")
	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "wt.txt"), content, 0o644))
	run(t, wtDir, "git", "add", "-N", "wt.txt")

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: wtDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	// The two roots really do differ here; without that this test would be
	// the subdirectory test again.
	require.NotEqual(t, resp.GetRepoRoot(), resp.GetStatus().GetToplevel(),
		"a worktree query must report a toplevel distinct from repo_root")

	var entry *leapmuxv1.GitFileStatusEntry
	for _, f := range resp.GetFiles() {
		if f.GetPath() == "wt.txt" {
			entry = f
		}
	}
	require.NotNil(t, entry, "expected wt.txt in the status: %v", resp.GetFiles())
	require.NotNil(t, entry.Size, "size must be set for a file inside the worktree")
	assert.Equal(t, int64(len(content)), entry.GetSize())
	require.NotNil(t, entry.ModTime, "mod_time must be set for a file inside the worktree")
}

// TestGitFileStatusModTimeIsFixedWidthWithSubsecondPrecision pins both
// properties the frontend comparator depends on.
//
// The comparator orders these strings LEXICOGRAPHICALLY instead of parsing
// them, which is chronological only while the width is constant. And whole
// seconds are not enough: a formatter that rewrites several files inside one
// second would tie them all, so "Newest first" would fall back to the name --
// the alphabetical order the user picked a time order to escape.
func TestGitFileStatusModTimeIsFixedWidthWithSubsecondPrecision(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)

	// The handler must attach a formatted modification time to both files.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "first.txt"), []byte("1\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "second.txt"), []byte("2\n"), 0o644))
	run(t, repoDir, "git", "add", "-N", "first.txt", "second.txt")

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{
		Path: repoDir,
	}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	times := map[string]string{}
	for _, f := range resp.GetFiles() {
		if f.ModTime != nil {
			times[f.GetPath()] = f.GetModTime()
		}
	}
	first, ok := times["first.txt"]
	require.True(t, ok, "first.txt must carry a mod_time: %v", times)
	second, ok := times["second.txt"]
	require.True(t, ok, "second.txt must carry a mod_time: %v", times)

	// Fixed width, so `<` on the strings is `<` on the instants.
	assert.Len(t, first, len("2006-01-02T15:04:05.000000000Z"))
	assert.Len(t, second, len(first))
	// Still RFC3339, so any ordinary consumer can parse it.
	_, err := time.Parse(time.RFC3339, first)
	assert.NoError(t, err, "mod_time must stay RFC3339: %q", first)

	// Sub-second digits are present, so two writes in the same second can be
	// told apart rather than tying.
	assert.Regexp(t, `\.\d{9}Z$`, first, "mod_time must carry nine fractional digits")
}

// TestGetGitFileStatus_LeavesStatsUnsetWhenNotStatable pins the distinction
// the optional proto fields exist for: an entry the worker cannot stat keeps
// both unset, so the frontend sorts it last instead of treating it as a
// zero-byte file at the epoch.
func TestGetGitFileStatus_LeavesStatsUnsetWhenNotStatable(t *testing.T) {
	t.Parallel()

	_, d, w := setupTestService(t)
	repoDir := canonicalRepoDir(t)

	// A committed file that is then deleted from the working tree.
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "gone.txt"), []byte("bye\n"), 0o644))
	run(t, repoDir, "git", "add", "gone.txt")
	run(t, repoDir, "git", "commit", "-m", "add gone.txt")
	require.NoError(t, os.Remove(filepath.Join(repoDir, "gone.txt")))

	// A wholly untracked subtree, which git collapses into one "build/" row.
	require.NoError(t, os.MkdirAll(filepath.Join(repoDir, "build"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "build", "out.js"), []byte("x\n"), 0o644))

	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileStatusProcedure, &leapmuxv1.GetGitFileStatusRequest{Path: repoDir}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitFileStatusResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))

	byPath := make(map[string]*leapmuxv1.GitFileStatusEntry, len(resp.GetFiles()))
	for _, f := range resp.GetFiles() {
		byPath[f.GetPath()] = f
	}

	deleted := byPath["gone.txt"]
	require.NotNil(t, deleted, "expected a status row for the deleted file: %v", resp.GetFiles())
	assert.Nil(t, deleted.Size, "a deleted file has no size to report")
	assert.Nil(t, deleted.ModTime, "a deleted file has no modification time to report")

	untrackedDir := byPath["build/"]
	require.NotNil(t, untrackedDir, "expected git's collapsed untracked-directory row: %v", resp.GetFiles())
	assert.Nil(t, untrackedDir.Size, "a directory's inode size is not a file size")
	assert.Nil(t, untrackedDir.ModTime, "a collapsed directory row carries no file mtime")
	assert.True(t, untrackedDir.GetIsDir(), "a collapsed untracked directory is a directory too")
}

// A status path can name a DIRECTORY without git's trailing slash -- a
// submodule is the usual case. The trailing-slash check alone would let that
// through and report the directory's inode size as if it were a file size.
func TestGetGitFileStatus_LeavesStatsUnsetForADirectoryPath(t *testing.T) {
	t.Parallel()

	repoDir := canonicalRepoDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repoDir, "vendored"), 0o755))

	// A path with no trailing slash that nonetheless resolves to a directory.
	files := []*leapmuxv1.GitFileStatusEntry{{Path: "vendored"}}
	annotateFileStats(repoDir, files)

	assert.Nil(t, files[0].Size, "a directory has no file size to report")
	assert.Nil(t, files[0].ModTime, "a directory row carries no file mtime")
	assert.True(t, files[0].GetIsDir(),
		"a directory must be marked, so the sidebar groups it with the folders and refuses to open it as a file")
}

// TestAnnotateFileStats_BoundsAHungStat pins that the sweep answers even when
// the filesystem does not.
//
// os.Stat takes no context, so the handler's context.WithTimeout cannot
// interrupt one: a stalled mount would leave GetGitFileStatus with no reply at
// all and leak a goroutine per refresh. The bound trades the decorative size
// and modified columns for an answer, which the wire format already models --
// an unset pair means "not stat-able".
func TestAnnotateFileStats_BoundsAHungStat(t *testing.T) {
	t.Parallel()

	release := make(chan struct{})
	defer close(release)
	// Returns an ERROR once released, never a nil FileInfo with a nil error --
	// os.Stat has no such result, and a stub that invents one would panic the
	// abandoned goroutine rather than exercise the timeout.
	hung := func(string) (os.FileInfo, error) {
		<-release
		return nil, errors.New("released")
	}

	files := []*leapmuxv1.GitFileStatusEntry{{Path: "a.txt"}, {Path: "b.txt"}}
	done := make(chan struct{})
	go func() {
		annotateFileStatsWithTimeout("/repo", files, 50*time.Millisecond, hung)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("annotateFileStats did not return; a hung stat must not block the RPC")
	}

	assert.Nil(t, files[0].Size, "a sweep that timed out reports no size")
	assert.Nil(t, files[0].ModTime, "a sweep that timed out reports no mtime")
	assert.Nil(t, files[1].Size)
}

// A stat that answers in time still populates every entry, so the bound above
// cannot be satisfied by simply never writing anything.
func TestAnnotateFileStats_AppliesAFastStat(t *testing.T) {
	t.Parallel()

	repoDir := canonicalRepoDir(t)
	content := []byte("hello\n")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "quick.txt"), content, 0o644))

	files := []*leapmuxv1.GitFileStatusEntry{{Path: "quick.txt"}}
	annotateFileStatsWithTimeout(repoDir, files, 30*time.Second, os.Stat)

	require.NotNil(t, files[0].Size)
	assert.Equal(t, int64(len(content)), files[0].GetSize())
	require.NotNil(t, files[0].ModTime)
}

// The stat pass must be inert when the caller has no working-tree root, rather
// than joining against "" and stat-ing paths relative to the process's cwd.
func TestAnnotateFileStats_NoopWithoutATopLevel(t *testing.T) {
	t.Parallel()

	files := []*leapmuxv1.GitFileStatusEntry{{Path: "go.mod"}}
	annotateFileStats("", files)

	assert.Nil(t, files[0].Size)
	assert.Nil(t, files[0].ModTime)
}

// An IMAGE tab opened with no originating tab to inherit a working dir from
// stores a blank one by design (see resolveTabPayloadWorkingDir). It never
// touched a repository, so a close that inspects nothing skipped nothing.
//
// Every error from loading the tab's Git context used to map to the same degraded-close
// hint, so closing such a tab warned that its "working directory is not
// readable as a git repository" and that uncommitted changes went unchecked --
// about a repository the tab never had. The frontend toasts that hint verbatim
// for every tab kind, with no filter.
func TestInspectLastTabClose_ImageTabWithNoWorkingDirIsNotADegradedClose(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
		UserID: "user-1",
		TabID:  "img-no-dir",
		Payload: &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_Image{Image: &leapmuxv1.ImageTabPayload{
				AgentId: "agent-1", Seq: 7, ImageIndex: 0,
			}},
		},
	}))

	resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_IMAGE, "img-no-dir", "user-1")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.GetTarget())
	assert.Empty(t, resp.GetErrorHint(),
		"a tab that never had a working dir must not be reported as one whose dir is unreadable")
	assert.False(t, resp.GetShouldPrompt())
}

func TestSubdirectoryDetectionAndInspectionAreReadOnly(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"startup", "inspection", "push-context"} {
		t.Run(operation, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			checkout := existingCheckoutForSafetyTest(t)
			repo, wt, nested := checkout.repo, checkout.worktree, checkout.nested
			createAgentForPath(t, svc, "nested", nested)
			for range 2 {
				switch operation {
				case "startup":
					result, err := svc.executeUseCurrent(context.Background(), gitModePlan{WorkingDir: nested})
					require.NoError(t, err)
					assert.Empty(t, result.WorktreeID)
					assert.Equal(t, pathutil.Canonicalize(repo), result.RepoRoot)
				case "inspection":
					result, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "nested", "user-1")
					require.NoError(t, err)
					assert.False(t, result.ShouldPrompt)
					assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, result.Target)
					assert.Empty(t, result.ErrorHint)
				case "push-context":
					result, err := svc.loadGitContextForDir(context.Background(), nested)
					require.NoError(t, err)
					assert.Equal(t, "safety-branch", result.branchName)
					assert.Equal(t, pathutil.Canonicalize(wt), result.worktreeRoot)
				}
				_, err := svc.Queries.GetWorktreeByPath(context.Background(), pathutil.Canonicalize(wt))
				assert.ErrorIs(t, err, sql.ErrNoRows)
			}
		})
	}
}

func TestNestedTrackedTabHasNoGitConfirmation(t *testing.T) {
	t.Parallel()
	for _, dirty := range []bool{false, true} {
		t.Run(fmt.Sprint(dirty), func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			checkout := existingCheckoutForSafetyTest(t)
			wt, nested := checkout.worktree, checkout.nested
			wtID, err := svc.ensureTrackedWorktree(context.Background(), wt)
			require.NoError(t, err)
			createAgentForPath(t, svc, "nested", nested)
			svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "nested")
			if dirty {
				require.NoError(t, os.WriteFile(filepath.Join(nested, "committed.txt"), []byte("dirty\n"), 0o644))
			}
			result, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "nested", "user-1")
			require.NoError(t, err)
			assert.False(t, result.ShouldPrompt)
			assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, result.Target)
			assert.Empty(t, result.ErrorHint)
		})
	}
}

func TestSubdirectorySymlinkUsesCanonicalGitTopLevel(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	checkout := existingCheckoutForSafetyTest(t)
	wt, nested := checkout.worktree, checkout.nested
	for _, tc := range []struct {
		id, dir string
		prompt  bool
	}{
		{"root-alias", wt, true}, {"nested-alias", nested, false},
	} {
		alias := filepath.Join(t.TempDir(), "alias")
		require.NoError(t, os.Symlink(tc.dir, alias))
		createAgentForPath(t, svc, tc.id, alias)
		gm, err := svc.executeUseCurrent(context.Background(), gitModePlan{WorkingDir: alias})
		require.NoError(t, err)
		svc.registerTabForWorktree(gm.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, tc.id)
		resp, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, tc.id, "user-1")
		require.NoError(t, err)
		assert.Equal(t, tc.prompt, resp.ShouldPrompt)
		if !tc.prompt {
			assert.Equal(t, leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_NONE, resp.Target)
		}
		closed := svc.closeAgentTabCommon("user-1", tc.id, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP}, nil)
		assert.Empty(t, closed.FailureMessage)
	}
}

func gitProgramMarker(t *testing.T, name string, tail string) (script, marker string) {
	t.Helper()
	dir := t.TempDir()
	script, marker = filepath.Join(dir, name), filepath.Join(dir, "ran")
	testutil.WriteExecutable(t, script, fmt.Sprintf("#!/bin/sh\nprintf ran > %q\n%s\n", marker, tail))
	return script, marker
}

func TestReadGitFile_RunsNoRepositoryProgramForAGitlink(t *testing.T) {
	t.Parallel()
	_, d, w := setupTestService(t)
	repo := canonicalRepoDir(t)
	parent, err := gitutil.Output(t.Context(), repo, "rev-parse", "HEAD")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "x.txt"), []byte("content\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("x.txt diff=evil\n"), 0o600))
	run(t, repo, "git", "add", "x.txt", ".gitattributes")
	tree, err := gitutil.Output(t.Context(), repo, "write-tree")
	require.NoError(t, err)
	commit := fmt.Sprintf("tree %s\nparent %s\nauthor Test <test@example.com> 1 +0000\ncommitter Test <test@example.com> 1 +0000\ngpgsig -----BEGIN PGP SIGNATURE-----\n stub\n -----END PGP SIGNATURE-----\n\nadd x\n", strings.TrimSpace(tree), strings.TrimSpace(parent))
	cmd := exec.Command("git", "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Dir, cmd.Stdin = repo, strings.NewReader(commit)
	object, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", object)
	run(t, repo, "git", "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(string(object))+",sub")
	run(t, repo, "git", "commit", "-m", "add gitlink")
	textconv, textMarker := gitProgramMarker(t, "textconv", "cat \"$1\"")
	gpg, gpgMarker := gitProgramMarker(t, "gpg", "exit 1")
	run(t, repo, "git", "config", "diff.evil.textconv", textconv)
	run(t, repo, "git", "config", "log.showSignature", "true")
	run(t, repo, "git", "config", "gpg.program", gpg)
	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: filepath.Join(repo, "sub"), Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ReadGitFileResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.False(t, resp.GetExists())
	assert.Empty(t, resp.GetContent())
	for _, marker := range []string{textMarker, gpgMarker} {
		_, err := os.Stat(marker)
		assert.ErrorIs(t, err, os.ErrNotExist, marker)
	}
}

func TestGetGitInfo_RunsNoWorkingTreeProgram(t *testing.T) {
	t.Parallel()
	_, d, w := setupTestService(t)
	repo := canonicalRepoDir(t)
	file := filepath.Join(repo, "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("content\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("* filter=evil\n"), 0o600))
	run(t, repo, "git", "add", "a.txt", ".gitattributes")
	run(t, repo, "git", "commit", "-m", "add filter attributes")
	script, marker := gitProgramMarker(t, "filter", "cat")
	run(t, repo, "git", "config", "filter.evil.clean", script)
	require.NoError(t, os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)))
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure, &leapmuxv1.GetGitInfoRequest{Path: repo}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.GetGitInfoResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	assert.True(t, resp.GetIsGitRepo())
	assert.Equal(t, "main", resp.GetCurrentBranch())
	_, err := os.Stat(marker)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestGetGitWorkingTreeState(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		repo, dirty, corruptIndex bool
	}{
		{name: "clean", repo: true},
		{name: "dirty", repo: true, dirty: true},
		{name: "not a repository"},
		{name: "corrupt index after valid metadata", repo: true, corruptIndex: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := testutil.CaptureDefaultLogger(t)
			_, d, w := setupTestService(t)
			dir := t.TempDir()
			if tc.repo {
				dir = initRepo(t)
			}
			if tc.dirty {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked"), []byte("dirty"), 0o600))
			}
			if tc.corruptIndex {
				info, err := queryGitPathInfo(t.Context(), dir)
				require.NoError(t, err)
				require.NotNil(t, info)
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("invalid index"), 0o600))
			}
			dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, &leapmuxv1.GetGitWorkingTreeStateRequest{Path: dir}, w)
			if !tc.repo || tc.corruptIndex {
				require.Empty(t, w.responses, "failed status must not report a clean working tree")
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.Internal), w.errors[0].code)
				assert.Contains(t, logs.String(), "WARN")
				assert.Contains(t, logs.String(), "failed to read git working tree state")
				assert.Contains(t, logs.String(), dir)
				return
			}
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)
			var resp leapmuxv1.GetGitWorkingTreeStateResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
			assert.Equal(t, tc.dirty, resp.GetIsDirty())
		})
	}
}

func TestGetGitWorkingTreeState_RejectsAnEmptyPath(t *testing.T) {
	t.Parallel()
	_, d, w := setupTestService(t)
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, &leapmuxv1.GetGitWorkingTreeStateRequest{}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codePermissionDenied, w.errors[0].code)
	assert.Empty(t, w.responses)
}

func TestGetGitWorkingTreeState_ReportsCancellation(t *testing.T) {
	t.Parallel()
	_, d, w := setupTestService(t)
	payload, err := proto.Marshal(&leapmuxv1.GetGitWorkingTreeStateRequest{Path: initRepo(t)})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	dispatchTestRequest(d, ctx, channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure, Payload: payload}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.Internal), w.errors[0].code)
	assert.Empty(t, w.responses)
}

func TestCreatedBranchRollbackPreservesAnotherActorsCommittedProgress(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	plan, err := svc.validateCreateBranch(t.Context(), repo, "progressed-create", "")
	require.NoError(t, err)
	intent, err := svc.prepareCreationStartup(t.Context(), plan)
	require.NoError(t, err)
	result, err := svc.executeCreateBranch(t.Context(), intent.Plan)
	require.NoError(t, err)
	require.NotNil(t, result.Rollback.CreatedBranch)
	initial := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	run(t, repo, "git", "remote", "add", "origin", filepath.Join(t.TempDir(), "missing.git"))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "other-actor.txt"), []byte("preserve this work\n"), 0o600))
	err = svc.pushBranch(t.Context(), repo)
	require.ErrorContains(t, err, "push: ")
	progressed := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
	require.NotEqual(t, initial, progressed)
	require.Equal(t, "preserve this work\n", run(t, repo, "git", "show", progressed+":other-actor.txt"))
	refs := strings.Fields(run(t, repo, "git", "for-each-ref", "--contains", progressed, "--format=%(refname)"))
	require.Equal(t, []string{"refs/heads/progressed-create"}, refs)
	// An ordinary startup failure reaches this same rollback after phase 0.
	svc.rollbackGitMode(result)
	current, err := gitutil.Output(t.Context(), repo, "rev-parse", "--verify", "refs/heads/progressed-create")
	assert.NoError(t, err)
	assert.Equal(t, progressed, strings.TrimSpace(current), "rollback cannot remove the only ordinary ref to another actor's commit")
	assert.Equal(t, "refs/heads/progressed-create", strings.TrimSpace(run(t, repo, "git", "symbolic-ref", "HEAD")))
	data, err := os.ReadFile(filepath.Join(repo, "other-actor.txt"))
	assert.NoError(t, err)
	assert.Equal(t, "preserve this work\n", string(data))
}

func TestTrackedWorktreeRequiresACommonAdministrativeDirectory(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	_, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{
		ID: "missing-common-context", WorktreePath: filepath.Join(t.TempDir(), "checkout"), RepoRoot: t.TempDir(), BranchName: "main",
	})
	require.Error(t, err, "a missing Go field must not store an unusable repository authority")
	_, err = svc.Queries.GetWorktreeByID(t.Context(), "missing-common-context")
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestCreatedBranchRollbackUsesItsOwnBaseAndKeepsConfigurationPolicy(t *testing.T) {
	t.Parallel()
	for _, detached := range []bool{false, true} {
		for _, progressed := range []bool{false, true} {
			t.Run(fmt.Sprintf("detached=%t/progressed=%t", detached, progressed), func(t *testing.T) {
				t.Parallel()
				svc, _, _ := setupTestService(t)
				repo := initRepo(t)
				original := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
				run(t, repo, "git", "checkout", "-b", "selected-base")
				run(t, repo, "git", "commit", "--allow-empty", "-m", "different selected base")
				base := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
				require.NotEqual(t, original, base)
				if detached {
					run(t, repo, "git", "checkout", "--detach", original)
				} else {
					run(t, repo, "git", "checkout", "main")
				}
				plan, err := svc.validateCreateBranch(t.Context(), repo, "owned-base", "selected-base")
				require.NoError(t, err)
				intent, err := svc.prepareCreationStartup(t.Context(), plan)
				require.NoError(t, err)
				result, err := svc.executeCreateBranch(t.Context(), intent.Plan)
				require.NoError(t, err)
				require.Equal(t, base, result.Rollback.CreatedBranch.initialBranchCommit)
				run(t, repo, "git", "config", "branch.owned-base.remote", "origin")
				run(t, repo, "git", "config", "branch.owned-base.merge", "refs/heads/owned-base")
				if progressed {
					run(t, repo, "git", "commit", "--allow-empty", "-m", "another actor's progress")
				}
				before := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
				svc.rollbackGitMode(result)
				if progressed {
					assert.Equal(t, before, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/owned-base")))
					assert.Equal(t, "refs/heads/owned-base", strings.TrimSpace(run(t, repo, "git", "symbolic-ref", "HEAD")))
					assert.Equal(t, "origin", strings.TrimSpace(run(t, repo, "git", "config", "branch.owned-base.remote")))
				} else {
					refs, err := gitutil.HasRefs(t.Context(), repo, "refs/heads/owned-base")
					require.NoError(t, err)
					assert.False(t, refs["refs/heads/owned-base"])
					assert.Equal(t, original, strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD")))
					config, err := readGitConfigRegexp(t.Context(), repo, `^branch\.owned-base\.`)
					require.NoError(t, err)
					assert.Empty(t, config)
				}
			})
		}
	}
}

func TestCreatedBranchRollbackPreservesAnInUseOrUnprovedRef(t *testing.T) {
	t.Parallel()
	for _, condition := range []string{"another worktree", "missing initial evidence", "unreadable ref"} {
		t.Run(condition, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			plan, err := svc.validateCreateBranch(t.Context(), repo, "owned-keep", "")
			require.NoError(t, err)
			intent, err := svc.prepareCreationStartup(t.Context(), plan)
			require.NoError(t, err)
			result, err := svc.executeCreateBranch(t.Context(), intent.Plan)
			require.NoError(t, err)
			initial := strings.TrimSpace(run(t, repo, "git", "rev-parse", "HEAD"))
			switch condition {
			case "another worktree":
				run(t, repo, "git", "checkout", "main")
				other := filepath.Join(t.TempDir(), "other-checkout")
				run(t, repo, "git", "worktree", "add", other, "owned-keep")
			case "missing initial evidence":
				result.Rollback.CreatedBranch.initialBranchCommit = ""
			case "unreadable ref":
				run(t, repo, "git", "update-ref", "-d", "refs/heads/owned-keep")
			}
			before := run(t, repo, "git", "symbolic-ref", "HEAD")
			svc.rollbackGitMode(result)
			assert.Equal(t, before, run(t, repo, "git", "symbolic-ref", "HEAD"))
			if condition != "unreadable ref" {
				assert.Equal(t, initial, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/owned-keep")))
			}
		})
	}
}
