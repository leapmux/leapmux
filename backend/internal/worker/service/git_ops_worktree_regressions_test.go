package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestGitOps_SanitizeUTF8TruncatedPreservesValidTailAndRespectsBudget(t *testing.T) {
	t.Parallel()

	// TRAPS-9: Invalid earlier UTF-8 byte must not strip valid trailing ASCII or rune.
	assert.Equal(t, "\uFFFDabc", sanitizeUTF8Truncated([]byte("\xffabc"), true))
	assert.Equal(t, "\uFFFD😀", sanitizeUTF8Truncated([]byte("\xff😀"), true))

	// Valid mid-rune split at end of truncated buffer must trim only the incomplete tail.
	full := []byte("prefix-가나다")
	// "가" is 3 bytes (EAB080); cut 1 byte into "다".
	cut := full[:len(full)-2]
	assert.Equal(t, "prefix-가나", sanitizeUTF8Truncated(cut, true))

	// SWEEP-3: Expansion of invalid UTF-8 bytes to 3-byte U+FFFD must stay within budget.
	expanded, trunc := sanitizeUTF8TruncatedWithinBudget([]byte("\xffa\xffb\xffc"), false, 8)
	assert.True(t, trunc)
	assert.LessOrEqual(t, len(expanded), 8)
	assert.Equal(t, "\uFFFDa\uFFFDb", expanded)
}

func TestGitOps_CommitSanitizesNonUTF8SubjectAndCreateWorktreeLiteralPath(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	ctx := context.Background()

	// SCAN-12: Configure git log output encoding to ISO-8859-1 so git log emits
	// non-UTF-8 bytes for a commit subject containing "café".
	require.NoError(t, gitutil.Run(ctx, repo, "config", "i18n.logOutputEncoding", "ISO-8859-1"))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "note.txt"), []byte("hello\n"), 0o644))

	wCommit := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerGitServiceGitCommitProcedure, &leapmuxv1.GitCommitRequest{
		Path:     repo,
		Message:  "café commit",
		StageAll: true,
	}, wCommit)
	require.Empty(t, wCommit.errors, "non-UTF-8 git log subject must be sanitized instead of failing proto marshal")
	var commitResp leapmuxv1.GitCommitResponse
	require.NoError(t, proto.Unmarshal(wCommit.responses[0].GetPayload(), &commitResp))
	assert.NotEmpty(t, commitResp.GetHash())
	assert.NotEmpty(t, commitResp.GetSubject())

	// SCAN-11: Whitespace-only WorktreePath must be rejected, not trimmed to empty default.
	wSpace := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{
		Path:         repo,
		Branch:       "feat-space",
		WorktreePath: "   ",
	}, wSpace)
	require.Len(t, wSpace.errors, 1, "whitespace-only worktree_path must not fall back to default path")
}

func TestGitOps_CreateWorktreeBaseCommitResolvesFromLinkedWorktree(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	ctx := context.Background()

	// Create a linked worktree with two extra commits so linked HEAD~1 differs from main HEAD.
	wtA := filepath.Join(t.TempDir(), "wt-a")
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "branch-a", wtA))
	require.NoError(t, os.WriteFile(filepath.Join(wtA, "a1.txt"), []byte("one\n"), 0o644))
	require.NoError(t, gitutil.Run(ctx, wtA, "add", "a1.txt"))
	require.NoError(t, gitutil.Run(ctx, wtA, "commit", "-m", "a1"))
	wantCommit, err := gitutil.Output(ctx, wtA, "rev-parse", "HEAD")
	require.NoError(t, err)
	wantCommit = strings.TrimSpace(wantCommit)

	require.NoError(t, os.WriteFile(filepath.Join(wtA, "a2.txt"), []byte("two\n"), 0o644))
	require.NoError(t, gitutil.Run(ctx, wtA, "add", "a2.txt"))
	require.NoError(t, gitutil.Run(ctx, wtA, "commit", "-m", "a2"))

	// RIPPLE-2: Creating a worktree from wtA with BaseBranch="HEAD~1" must resolve
	// HEAD~1 relative to wtA (a1), not fail against main repo (which has only 1 commit).
	wtB := filepath.Join(t.TempDir(), "wt-b")
	wCreate := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{
		Path:         wtA,
		Branch:       "branch-b",
		BaseBranch:   "HEAD~1",
		WorktreePath: wtB,
	}, wCreate)
	require.Empty(t, wCreate.errors)
	gotCommit, err := gitutil.Output(ctx, wtB, "rev-parse", "HEAD")
	require.NoError(t, err)
	assert.Equal(t, wantCommit, strings.TrimSpace(gotCommit))
}

func TestGitOps_RemoveWorktreeBlocksLiveTabInNestedRepoAndInheritedFileTab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	ctx := context.Background()

	wt := filepath.Join(t.TempDir(), "wt-nested")
	require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "feat-nested", wt))

	// Create a nested git repository inside the linked worktree and open an agent there.
	nested := filepath.Join(wt, "subrepo")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	require.NoError(t, gitutil.Run(ctx, nested, "init"))
	require.NoError(t, gitutil.Run(ctx, nested, "config", "core.fsmonitor", "false"))
	require.NoError(t, gitutil.Run(ctx, nested, "config", "gc.auto", "0"))
	require.NoError(t, gitutil.Run(ctx, nested, "config", "maintenance.auto", "false"))

	err := svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-nested",
		Title:         "Nested",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    nested,
	})
	require.NoError(t, err)

	// RIPPLE-1: liveWorktreeUsage must detect nested-repo live tab and Force removal must still refuse.
	usage, err := svc.liveWorktreeUsage(ctx, wt)
	require.NoError(t, err)
	assert.Equal(t, 1, usage.primary)
	assert.Zero(t, usage.secondaryOnly)

	wRm := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, &leapmuxv1.RemoveGitWorktreeRequest{
		Path:  wt,
		Force: true,
	}, wRm)
	require.Len(t, wRm.errors, 1, "worktree removal must fail while a live tab occupies a nested repo inside the worktree")
	assert.Equal(t, int32(codes.FailedPrecondition), wRm.errors[0].code)
	assert.Contains(t, wRm.errors[0].message, "1 live tab(s)")
	assert.DirExists(t, wt)
}

func TestWorktreeResolve_ClosedCallingTabDoesNotResolveWorktree(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	ctx := context.Background()

	err := svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-closed",
		Title:         "Closed",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		WorkingDir:    repo,
	})
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(ctx, "agent-closed")
	require.NoError(t, err)

	// SCAN-16: A closed tab must not resolve a calling worktree for self=true.
	_, err = svc.resolveCallingWorktree(ctx, channel.Caller{
		UserID:      svc.RegisteredBy(),
		SourceTabID: "agent-closed",
	})
	require.ErrorIs(t, err, errGitWorktreeNotFound)
}

func TestGitOps_GetGitDiffIgnoresExternalDiffHelper(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell diff.external helper test")
	}
	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "repo")
	svc.HomeDir = filepath.Dir(repoDir)
	require.NoError(t, os.MkdirAll(repoDir, 0o755))

	runGit := func(args ...string) {
		t.Helper()
		_, err := gitutil.Output(ctx, repoDir, args...)
		require.NoError(t, err)
	}
	runGit("init")
	runGit("config", "core.fsmonitor", "false")
	runGit("config", "gc.auto", "0")
	runGit("config", "maintenance.auto", "false")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")

	filePath := filepath.Join(repoDir, "hello.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("before\n"), 0o644))
	runGit("add", "hello.txt")
	runGit("commit", "-m", "initial")

	marker := filepath.Join(t.TempDir(), "ext-diff-ran")
	helper := filepath.Join(t.TempDir(), "ext-diff.sh")
	script := "#!/bin/sh\necho ran > " + marker + "\necho HIJACKED\n"
	testutil.WriteExecutable(t, helper, script)
	runGit("config", "diff.external", helper)

	require.NoError(t, os.WriteFile(filePath, []byte("after\n"), 0o644))

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitDiffProcedure, &leapmuxv1.GetGitDiffRequest{
		Path: repoDir,
	}, w)
	require.Empty(t, w.errors)
	var resp leapmuxv1.GetGitDiffResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	_, statErr := os.Stat(marker)
	assert.ErrorIs(t, statErr, os.ErrNotExist, "GetGitDiff must not execute repository diff.external hooks")
	assert.Contains(t, resp.GetDiff(), "-before")
	assert.Contains(t, resp.GetDiff(), "+after")
}

func TestGitOps_SendGitReadErrorRequiresNativeExitCode(t *testing.T) {
	t.Parallel()
	wPlain := newTestWriter()
	sendGitReadError(wPlain, "fatal: not a git repository", errors.New("boom"))
	require.Len(t, wPlain.errors, 1)
	assert.Equal(t, int32(codes.Internal), wPlain.errors[0].code)

	wCanceled := newTestWriter()
	sendGitReadError(wCanceled, "fatal: not a git repository", &gitutil.CommandError{
		RunError:     context.Canceled,
		CleanupError: errors.New("cleanup"),
	})
	require.Len(t, wCanceled.errors, 1)
	assert.Equal(t, int32(codes.Internal), wCanceled.errors[0].code)
}

func TestSelectedWorktreeRegistration(t *testing.T) {
	t.Parallel()
	svc, wt, info, _ := nativeRemovalFixture(t)
	ctx := t.Context()
	const n = 6
	selections := make(chan *selectedWorktreeIdentity, n)
	for range n {
		go func() {
			plan, err := svc.validateGitMode(ctx, wt.RepoRoot, useWorktreePathSetup(wt.WorktreePath))
			assert.NoError(t, err)
			selections <- plan.SelectedWorktree
		}()
	}
	first := <-selections
	require.NotNil(t, first)
	for range n - 1 {
		require.Equal(t, first, <-selections)
	}
	marker := filepath.Join(info.GitDir, "leapmux", "worktree-id")
	token, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.True(t, id.IsGenerated(string(token)))
	require.Equal(t, string(token), first.RegistrationToken)
	require.NoFileExists(t, filepath.Join(info.GitDir, "worktree-id"))
	require.NoDirExists(t, filepath.Join(info.TopLevel, "leapmux"))
	require.Empty(t, run(t, info.TopLevel, "git", "status", "--porcelain"))
	for _, change := range []func(*gitPathInfo){
		func(i *gitPathInfo) { i.IsWorktree = false },
		func(i *gitPathInfo) { i.TopLevel = t.TempDir() },
		func(i *gitPathInfo) { i.CommonDir = t.TempDir() },
		func(i *gitPathInfo) { i.GitDir = t.TempDir() },
	} {
		other := *info
		change(&other)
		require.ErrorIs(t, first.verify(&other, false), errSelectedWorktreeChanged)
	}
	first.RequiredBranch = "other"
	require.ErrorContains(t, first.verify(info, false), "branch")
	require.NoError(t, first.verify(info, true))
	first.RequiredBranch = ""
	for _, value := range []string{id.Generate(), "bad", ""} {
		if value == "" {
			require.NoError(t, os.Remove(marker))
		} else {
			require.NoError(t, os.WriteFile(marker, []byte(value), 0600))
		}
		require.ErrorIs(t, first.verify(info, false), errSelectedWorktreeChanged)
		require.ErrorIs(t, first.verify(info, true), errSelectedWorktreeChanged)
	}
	require.NoFileExists(t, marker)
}

func TestGitOps_CreateWorktreeExistingPathAndDirtyRemovePreconditions(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "repo")
	svc.HomeDir = filepath.Dir(repoDir)
	require.NoError(t, os.MkdirAll(repoDir, 0o755))

	runGit := func(args ...string) {
		t.Helper()
		_, err := gitutil.Output(ctx, repoDir, args...)
		require.NoError(t, err)
	}
	runGit("init")
	runGit("config", "core.fsmonitor", "false")
	runGit("config", "gc.auto", "0")
	runGit("config", "maintenance.auto", "false")
	runGit("config", "user.name", "Test")
	runGit("config", "user.email", "test@example.com")
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("a\n"), 0o644))
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")

	existingDir := filepath.Join(filepath.Dir(repoDir), "already-exists")
	require.NoError(t, os.MkdirAll(existingDir, 0o755))

	// CreateGitWorktree on an existing target path must return FailedPrecondition.
	wExists := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{
		Path:         repoDir,
		Branch:       "feat-exists",
		WorktreePath: existingDir,
	}, wExists)
	require.Len(t, wExists.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wExists.errors[0].code)

	// Create a valid worktree, dirty it, and verify non-forced RemoveGitWorktree returns FailedPrecondition.
	wtDir := filepath.Join(filepath.Dir(repoDir), "wt-dirty")
	wCreate := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{
		Path:         repoDir,
		Branch:       "feat-dirty",
		WorktreePath: wtDir,
	}, wCreate)
	require.Empty(t, wCreate.errors)

	require.NoError(t, os.WriteFile(filepath.Join(wtDir, "untracked.txt"), []byte("dirty\n"), 0o644))
	wRemove := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, &leapmuxv1.RemoveGitWorktreeRequest{
		Path:  wtDir,
		Force: false,
	}, wRemove)
	require.Len(t, wRemove.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wRemove.errors[0].code)
}

// TestRemoveReviewedWorktreeRefusesAnUnresolvablePath guards the path check of
// the reviewed removal: a path that does not resolve is refused before any
// selection is read.
func TestRemoveReviewedWorktreeRefusesAnUnresolvablePath(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path:               "relative/path",
		RemovalSelectionId: "x",
	}, w)

	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)
	assert.Equal(t, "access denied", w.errors[0].message)
	assert.Empty(t, w.responses)
}

// addLinkedWorktree adds a linked worktree of repo on a new branch, from the
// HEAD of repo, and returns its path.
func addLinkedWorktree(t *testing.T, repo, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), branch)
	run(t, repo, "git", "worktree", "add", "-b", branch, dir)
	return dir
}

// addUnmergedWorktree adds a linked worktree on branch with one commit that no
// other ref holds, and no upstream.
func addUnmergedWorktree(t *testing.T, repo, branch string) string {
	t.Helper()
	dir := addLinkedWorktree(t, repo, branch)
	run(t, dir, "git", "commit", "--allow-empty", "-m", "unmerged work")
	return dir
}

// addPushedWorktree adds a linked worktree on branch with one commit that no
// other local branch holds, pushed to a bare remote with an upstream. It returns
// the worktree, the bare remote, and the pushed commit.
func addPushedWorktree(t *testing.T, repo, branch string) (dir, remote, pushed string) {
	t.Helper()
	remote = t.TempDir()
	initBareRepo(t, remote)
	run(t, repo, "git", "remote", "add", "origin", remote)
	dir = addUnmergedWorktree(t, repo, branch)
	run(t, dir, "git", "push", "-u", "origin", branch)
	return dir, remote, strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
}

func dispatchRemoveGitWorktree(d testRPCDispatcher, request *leapmuxv1.RemoveGitWorktreeRequest) *testResponseWriter {
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, request, w)
	return w
}

// removedWorktreeResponse returns the one successful response of w.
func removedWorktreeResponse(t *testing.T, w *testResponseWriter) *leapmuxv1.RemoveGitWorktreeResponse {
	t.Helper()
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var response leapmuxv1.RemoveGitWorktreeResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
	return &response
}

// assertUnmergedRefusal asserts the refusal of a removal that loses the one
// unique commit of branch, and that the Worker changed nothing.
func assertUnmergedRefusal(t *testing.T, w *testResponseWriter, repo, dir, branch string) {
	t.Helper()
	assertForceRequired(t, w, `force deletion is required: Branch "`+branch+`" has 1 commit that no other branch, tag, or remote holds. Pass --force to remove it anyway, or --keep-branch to keep the branch`)
	assert.DirExists(t, dir)
	assert.True(t, localBranchExists(t, repo, branch))
}

func TestRemoveGitWorktreeRefusesAnUnmergedBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir := addUnmergedWorktree(t, repo, "feat-unmerged")

	w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir})

	assertUnmergedRefusal(t, w, repo, dir, "feat-unmerged")
}

func TestRemoveGitWorktreeDeletesAMergedBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir := addLinkedWorktree(t, repo, "feat-merged")
	tip := headCommitOf(t, dir)

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))

	assert.NoDirExists(t, dir)
	assert.False(t, localBranchExists(t, repo, "feat-merged"))
	assert.True(t, proto.Equal(&leapmuxv1.WorktreeBranchCleanup{BranchName: "feat-merged", DeletedCommit: tip}, response.GetBranchCleanup()), "branch cleanup %v", response.GetBranchCleanup())
}

func TestRemoveGitWorktreeDeletesAPushedBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir, remote, pushed := addPushedWorktree(t, repo, "feat-pushed")

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))

	assert.NoDirExists(t, dir)
	assert.False(t, localBranchExists(t, repo, "feat-pushed"))
	require.NotNil(t, response.GetBranchCleanup())
	assert.Empty(t, response.GetBranchCleanup().GetKeptReason())
	assert.Equal(t, pushed, strings.TrimSpace(run(t, remote, "git", "rev-parse", "refs/heads/feat-pushed")), "the remote keeps the pushed commit")
}

func TestRemoveGitWorktreeForceDeletesAnUnmergedBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir := addUnmergedWorktree(t, repo, "feat-forced")
	tip := headCommitOf(t, dir)

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true}))

	assert.NoDirExists(t, dir)
	assert.False(t, localBranchExists(t, repo, "feat-forced"))
	assert.True(t, proto.Equal(&leapmuxv1.WorktreeBranchCleanup{BranchName: "feat-forced", DeletedCommit: tip}, response.GetBranchCleanup()), "branch cleanup %v", response.GetBranchCleanup())
}

func TestRemoveGitWorktreeRefusesABranchAheadOfItsUpstream(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir, _, _ := addPushedWorktree(t, repo, "feat-ahead")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "unpushed work")

	w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir})

	assertUnmergedRefusal(t, w, repo, dir, "feat-ahead")
}

// Another local branch holds the unpushed commit, so the removal loses nothing,
// although the upstream of the branch lacks the commit.
func TestRemoveGitWorktreeDeletesABranchThatIsMergedButNotPushed(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir, _, _ := addPushedWorktree(t, repo, "feat-merged-locally")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "unpushed work")
	run(t, repo, "git", "merge", "--ff-only", "feat-merged-locally")
	tip := headCommitOf(t, dir)

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))

	assert.NoDirExists(t, dir)
	assert.False(t, localBranchExists(t, repo, "feat-merged-locally"))
	assert.Equal(t, tip, response.GetBranchCleanup().GetDeletedCommit())
	assert.Equal(t, tip, headCommitOf(t, repo), "main holds the commit")
}

func TestRemoveGitWorktreeRefusesWhenHeadIsUnborn(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir := addUnmergedWorktree(t, repo, "feat-unborn-head")
	run(t, repo, "git", "checkout", "--orphan", "empty")

	w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir})

	assertUnmergedRefusal(t, w, repo, dir, "feat-unborn-head")
}

func TestRemoveGitWorktreeKeepsTheBranch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// prepare adds the worktree and returns its path and its branch, or ""
		// for a detached HEAD.
		prepare func(t *testing.T, repo string) (dir, branch string)
		request func(dir string) *leapmuxv1.RemoveGitWorktreeRequest
	}{
		{
			name: "an unmerged branch with keep_branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				return addUnmergedWorktree(t, repo, "feat-kept"), "feat-kept"
			},
			request: func(dir string) *leapmuxv1.RemoveGitWorktreeRequest {
				return &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, KeepBranch: true}
			},
		},
		{
			name: "a dirty worktree with force and keep_branch",
			prepare: func(t *testing.T, repo string) (string, string) {
				dir := addUnmergedWorktree(t, repo, "feat-dirty-kept")
				require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("dirty\n"), 0o600))
				return dir, "feat-dirty-kept"
			},
			request: func(dir string) *leapmuxv1.RemoveGitWorktreeRequest {
				return &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true, KeepBranch: true}
			},
		},
		{
			name: "a detached HEAD",
			prepare: func(t *testing.T, repo string) (string, string) {
				dir := filepath.Join(t.TempDir(), "detached")
				run(t, repo, "git", "worktree", "add", "--detach", dir)
				return dir, ""
			},
			request: func(dir string) *leapmuxv1.RemoveGitWorktreeRequest {
				return &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, d, _ := setupTestService(t)
			repo := testutil.NewGitRepo(t)
			dir, branch := tc.prepare(t, repo)

			response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, tc.request(dir)))

			assert.NoDirExists(t, dir)
			assert.Nil(t, response.GetBranchCleanup(), "a kept or absent branch has no branch step")
			if branch != "" {
				assert.True(t, localBranchExists(t, repo, branch))
			}
		})
	}
}

func TestRemoveGitWorktreeReportsAKeptBranch(t *testing.T) {
	t.Parallel()
	_, d, _ := setupTestService(t)
	repo := testutil.NewGitRepo(t)
	dir := addLinkedWorktree(t, repo, "feat-locked-ref")
	// A held ref lock makes git refuse the branch delete.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "feat-locked-ref.lock"), nil, 0o600))

	response := removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))

	assert.NoDirExists(t, dir)
	assert.True(t, localBranchExists(t, repo, "feat-locked-ref"))
	require.NotNil(t, response.GetBranchCleanup())
	assert.True(t, strings.HasPrefix(response.GetBranchCleanup().GetKeptReason(), "Git could not delete the branch: "), response.GetBranchCleanup().GetKeptReason())
}

func TestRemoveGitWorktree_SubmodulesAndNestedTrackedWorktree(t *testing.T) {
	t.Parallel()

	t.Run("uninitialized submodule succeeds without force", func(t *testing.T) {
		t.Parallel()
		_, d, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")
		dir := addLinkedWorktree(t, repo, "feat-uninit-sub")

		removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}))
		assert.NoDirExists(t, dir)
		assert.False(t, localBranchExists(t, repo, "feat-uninit-sub"))
	})

	t.Run("initialized submodule requires force without running clean filter", func(t *testing.T) {
		t.Parallel()
		_, d, _ := setupTestService(t)
		repo, source := testutil.NewGitRepo(t), testutil.NewGitRepo(t)
		require.NoError(t, os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("tracked.txt filter=marker\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("tracked\n"), 0o600))
		run(t, source, "git", "add", ".gitattributes", "tracked.txt")
		run(t, source, "git", "commit", "-m", "Add filtered file")
		testutil.StageLocalSubmodule(t, repo, source, "vendor/lib")
		run(t, repo, "git", "commit", "-m", "Add submodule")
		dir := addLinkedWorktree(t, repo, "feat-init-sub")
		testutil.CheckoutLocalSubmodule(t, dir, "vendor/lib")
		subDir := filepath.Join(dir, "vendor/lib")
		filter, marker := gitProgramMarker(t, "clean", "cat")
		run(t, subDir, "git", "config", "filter.marker.clean", filter)
		require.NoError(t, os.Chtimes(filepath.Join(subDir, "tracked.txt"), time.Unix(1, 0), time.Unix(1, 0)))

		refused := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: false})
		require.Len(t, refused.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), refused.errors[0].code)
		assert.Contains(t, refused.errors[0].message, `Initialized submodule "vendor/lib"`)
		assert.DirExists(t, dir)
		assert.NoFileExists(t, marker)

		removedWorktreeResponse(t, dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true}))
		assert.NoDirExists(t, dir)
		assert.False(t, localBranchExists(t, repo, "feat-init-sub"))
		assert.NoFileExists(t, marker)
	})

	t.Run("nested LeapMux-tracked worktree refused even with force", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		outerRepo, innerRepo := testutil.NewGitRepo(t), testutil.NewGitRepo(t)
		outerDir := addLinkedWorktree(t, outerRepo, "outer-nested-test")
		innerDir := filepath.Join(outerDir, "nested-tracked")
		plan, err := svc.validateCreateWorktree(t.Context(), createWorktreeValidation{
			workingDir: innerRepo, branch: "inner-nested-test", explicitPath: innerDir,
		})
		require.NoError(t, err)
		_, err = svc.executeCreateWorktree(t.Context(), plan)
		require.NoError(t, err)

		w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: outerDir, Force: true})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "contains another worktree")
		assert.DirExists(t, outerDir)
	})

	t.Run("locked worktree refused even with force", func(t *testing.T) {
		t.Parallel()
		_, d, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		dir := addLinkedWorktree(t, repo, "feat-locked-force")
		run(t, repo, "git", "worktree", "lock", "--reason", "pinned", dir)

		w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true})
		require.Len(t, w.errors, 1)
		assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "locked")
		assert.DirExists(t, dir)
	})
}

type copyBeforeTracking struct {
	db.DBTX
	query string
	swap  func()
	fail  bool
	once  sync.Once
}

func (p *copyBeforeTracking) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	if strings.Contains(q, p.query) {
		failed := false
		p.once.Do(func() { p.swap(); failed = p.fail })
		if failed {
			return p.DBTX.QueryRowContext(ctx, "SELECT nonexistent_column")
		}
	}
	return p.DBTX.QueryRowContext(ctx, q, args...)
}

func (p *copyBeforeTracking) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if strings.Contains(q, p.query) {
		p.once.Do(p.swap)
	}
	return p.DBTX.QueryContext(ctx, q, args...)
}

func TestDirectCreationAncestorGuard(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"admission", "index", "source", "tracking failure", "substitute"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			parent := t.TempDir()
			dir := filepath.Join(parent, "checkout")
			moved := filepath.Join(t.TempDir(), "original")
			var exclude []byte
			swap := func(path string, descendants ...string) {
				require.NoError(t, replaceLaunchDirectory(path, moved, descendants...))
			}
			switch phase {
			case "admission":
				svc.worktreeLifecycle.beforeCreationAdmissionFn = func() { swap(parent) }
			case "index":
				svc.beforeGitIndexLockFn = func(string) { swap(parent) }
			case "source":
				svc.beforeGitIndexLockFn = func(string) { swap(repo, ".git") }
			default:
				substitute := initRepo(t)
				var err error
				exclude, err = os.ReadFile(filepath.Join(substitute, ".git", "info", "exclude"))
				require.NoError(t, err)
				svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "GetWorktreeByPath", fail: phase == "tracking failure", swap: func() {
					if phase == "tracking failure" {
						swap(dir)
						return
					}
					require.NoError(t, os.Rename(dir, moved))
					require.NoError(t, os.Rename(substitute, dir))
				}})
			}
			dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{Path: repo, Branch: "topic", WorktreePath: dir}, w)
			require.DirExists(t, moved)
			assert.NotEmpty(t, w.errors)
			_, err := svc.Queries.GetWorktreeByPath(t.Context(), dir)
			assert.ErrorIs(t, err, sql.ErrNoRows)
			if phase == "tracking failure" || phase == "substitute" {
				assert.DirExists(t, dir)
				assert.True(t, localBranchExists(t, repo, "topic"))
				if phase == "substitute" {
					got, err := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
					require.NoError(t, err)
					assert.Equal(t, exclude, got)
				}
			} else {
				assert.NoDirExists(t, dir)
				assert.False(t, localBranchExists(t, repo, "topic"))
				if phase == "source" {
					assert.False(t, localBranchExists(t, moved, "topic"))
				}
			}
		})
	}
}

func TestGuardedWorktreeTracking(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"positive", "ListLiveTabWorkingDirs", "CreateWorktree", "prior winner", "case conflict"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			parent, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			dir := filepath.Join(parent, "checkout")
			createAgentForPath(t, svc, "candidate", dir)
			other := initRepo(t)
			moved := filepath.Join(t.TempDir(), "original")
			if phase == "case conflict" {
				if runtime.GOOS != "windows" {
					t.Skip("Windows case-sensitive directories only")
				}
				common := filepath.Join(repo, ".GIT")
				if _, err := os.Stat(common); err == nil {
					t.Skip("case-insensitive filesystem")
				}
				require.NoError(t, os.Mkdir(common, 0700))
				_, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{ID: "prior", WorktreePath: dir, RepoRoot: repo, RepoGitDir: common, BranchName: "topic"})
				require.NoError(t, err)
			}
			swap := func() {
				require.NoError(t, os.Rename(dir, moved))
				require.NoError(t, os.Rename(other, dir))
			}
			if phase == "prior winner" {
				_, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{ID: "prior", WorktreePath: dir, RepoRoot: repo, RepoGitDir: filepath.Join(repo, ".git"), BranchName: "topic"})
				require.NoError(t, err)
			}
			if phase == "CreateWorktree" || phase == "prior winner" {
				plan, err := svc.validateCreateWorktree(t.Context(), createWorktreeValidation{workingDir: repo, branch: "topic", explicitPath: dir})
				require.NoError(t, err)
				plan.afterUpsert = swap
				result, err := svc.executeCreateWorktree(t.Context(), plan)
				require.Error(t, err)
				require.Zero(t, result.Rollback)
			} else {
				if phase == "ListLiveTabWorkingDirs" {
					svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: phase, swap: swap})
				}
				dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{Path: repo, Branch: "topic", WorktreePath: dir}, w)
				if phase != "positive" {
					assert.NotEmpty(t, w.errors)
				}
			}
			row, err := svc.Queries.GetWorktreeByPath(t.Context(), dir)
			if phase == "positive" {
				requireNoRejection(t, w)
				require.NoError(t, err)
				count, err := svc.Queries.CountWorktreeTabs(t.Context(), row.ID)
				require.NoError(t, err)
				require.EqualValues(t, 1, count)
				return
			}
			if phase == "case conflict" || phase == "prior winner" {
				require.NoError(t, err)
				count, err := svc.Queries.CountWorktreeTabs(t.Context(), row.ID)
				require.NoError(t, err)
				require.Zero(t, count)
				require.Equal(t, "prior", row.ID)
				return
			}
			assert.ErrorIs(t, err, sql.ErrNoRows)
			require.DirExists(t, moved)
			require.DirExists(t, filepath.Join(dir, ".git"))
			var links int
			require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM worktree_tabs WHERE tab_id=?", "candidate").Scan(&links))
			assert.Zero(t, links)
		})
	}
}

func TestRemoveGitWorktreeRejectsReplacement(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"admission", "index", "removed", "listed", "changed common directory", "unchanged"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			repo := initRepo(t)
			wt := createWorktreeForTest(t, svc, repo, "topic")
			svc.GitRepos.Stop()
			dir := wt.WorkingDir
			sentinel := filepath.Join(dir, "keep")
			originalRepo := repo
			var moved, replacement, topicTip string
			const description = "original checkout configuration"
			if phase == "changed common directory" {
				moved = filepath.Join(t.TempDir(), "original")
				replacement = filepath.Join(t.TempDir(), "replacement")
				run(t, repo, "git", "clone", "--no-hardlinks", repo, replacement)
				run(t, repo, "git", "config", "branch.topic.description", description)
				topicTip = headCommitOf(t, dir)
			}
			swap := func() {
				if phase == "listed" {
					require.NoError(t, os.Rename(dir, filepath.Join(t.TempDir(), "moved")))
					return
				}
				run(t, repo, "git", "worktree", "remove", dir)
				switch phase {
				case "removed":
					return
				case "changed common directory":
					require.NoError(t, moveGuardedTestDirectory(repo, moved, ".git"))
					require.NoError(t, os.Rename(replacement, repo))
					originalRepo = moved
					return
				}
				run(t, repo, "git", "worktree", "add", dir, "topic")
				require.NoError(t, os.WriteFile(sentinel, []byte("keep"), 0600))
			}
			if phase == "admission" {
				svc.worktreeLifecycle.beforeRemovalAdmissionFn = swap
			} else if phase != "unchanged" {
				svc.beforeGitIndexLockFn = func(string) { swap() }
			}
			w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true})
			if phase == "unchanged" {
				requireNoRejection(t, w)
				require.NoDirExists(t, dir)
				return
			}
			if phase == "removed" {
				requireNoRejection(t, w)
			} else {
				assert.NotEmpty(t, w.errors)
			}
			if phase == "index" || phase == "admission" {
				assert.FileExists(t, sentinel)
			}
			assert.True(t, localBranchExists(t, originalRepo, "topic"))
			row, err := svc.Queries.GetWorktreeByPath(t.Context(), dir)
			require.NoError(t, err)
			require.Equal(t, wt.WorktreeID, row.ID)
			require.False(t, row.DeletedAt.Valid)
			if phase == "changed common directory" {
				require.Len(t, w.errors, 1)
				assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
				assert.Equal(t, errSelectedWorktreeChanged.Error(), w.errors[0].message)
				assert.Empty(t, w.responses)
				assert.NoDirExists(t, dir)
				assert.Equal(t, topicTip, strings.TrimSpace(run(t, originalRepo, "git", "rev-parse", "refs/heads/topic")))
				assert.Equal(t, description, strings.TrimSpace(run(t, originalRepo, "git", "config", "branch.topic.description")))
			}
		})
	}
}

func TestSelectedWorktreeRejectsCaseSiblingTrackingRepository(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("requires a case-sensitive Windows directory")
	}
	svc, _, _ := setupTestService(t)
	repo := canonicalRepoDir(t)
	dir := addLinkedWorktree(t, repo, "topic")
	info, err := queryGitPathInfo(t.Context(), dir)
	require.NoError(t, err)
	otherCommon := filepath.Join(filepath.Dir(info.CommonDir), ".GIT")
	if _, err := os.Stat(otherCommon); err == nil {
		t.Skip("the test directory is case-insensitive")
	} else {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	require.NoError(t, os.Mkdir(otherCommon, 0700))
	row, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{
		ID: "case-sibling", WorktreePath: info.TopLevel, RepoRoot: repo, RepoGitDir: otherCommon, BranchName: info.BranchName,
	})
	require.NoError(t, err)
	_, err = verifyTrackedWorktreeWithInfo(t.Context(), svc.Queries, row, info.TopLevel, info.CommonDir, info.BranchName, info)
	require.ErrorIs(t, err, errTrackedWorktreeRepository)
	selected, err := captureSelectedWorktree(info)
	require.NoError(t, err)
	result, err := svc.executeUseWorktree(t.Context(), gitModePlan{
		Mode: gitModeUseWorktree, WorktreePath: info.TopLevel, RepoGitDir: info.CommonDir, SelectedWorktree: &selected,
	})
	require.Error(t, err)
	require.Empty(t, result.WorktreeID)

	createAgentForPath(t, svc, "selected", info.TopLevel)
	review, err := svc.inspectCloseCheckouts(t.Context(), []*leapmuxv1.TabIdent{agentTabIdent("selected")}, svc.RegisteredBy(), closeReviewOptions{})
	require.NoError(t, err)
	require.Len(t, review.GetCheckouts(), 1)
	require.Empty(t, review.GetCheckouts()[0].GetWorktreeId())
	run(t, repo, "git", "worktree", "remove", info.TopLevel)
	require.ErrorContains(t, svc.retireRemovedCheckoutTracking(t.Context(), info), "different worktree")
	tracked, err := svc.Queries.GetWorktreeByID(t.Context(), row.ID)
	require.NoError(t, err)
	require.False(t, tracked.DeletedAt.Valid)
}

// A caller inside the Worker, such as a cleanup, decides by the cause whether it tries again.
func TestRemoveGitWorktree_SaysWhatLiftsARefusal(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	request := func(dir string) *leapmuxv1.RemoveGitWorktreeRequest {
		return &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, KeepBranch: true}
	}

	occupied := addLinkedWorktree(t, repo, "occupied")
	createTerminalForPath(t, svc, "occupant", occupied)
	_, err := svc.removeGitWorktree(ctx, request(occupied))
	inUse, ok := errors.AsType[*folderInUseError](err)
	require.True(t, ok, "%v", err)
	assert.Contains(t, inUse.Error(), "1 live tab(s) still use it")

	changed := addDetachedWorktree(t, repo)
	commitWork(t, changed, 1)
	require.NoError(t, os.WriteFile(filepath.Join(changed, "untracked.txt"), []byte("work\n"), 0o600))
	_, err = svc.removeGitWorktree(ctx, request(changed))
	force, ok := errors.AsType[*worktreeForceRequiredError](err)
	require.True(t, ok, "%v", err)
	require.Len(t, force.reasons, 2)
	assert.Equal(t, worktreeForceReasonUncommittedChanges, force.reasons[0].kind)
	assert.Equal(t, worktreeForceReasonCommitLoss, force.reasons[1].kind)

	locked := addLinkedWorktree(t, repo, "locked")
	run(t, repo, "git", "worktree", "lock", "--reason", "on a USB disk", locked)
	_, err = svc.removeGitWorktree(ctx, request(locked))
	status, ok := errors.AsType[*rpcStatusError](err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, codes.FailedPrecondition, status.code)
	assert.Contains(t, status.message, "This worktree is locked (on a USB disk)")
	_, passes := errors.AsType[*folderInUseError](err)
	_, forceable := errors.AsType[*worktreeForceRequiredError](err)
	assert.False(t, passes || forceable, "only the user lifts a lock")

	for _, dir := range []string{occupied, changed, locked} {
		assert.DirExists(t, dir)
	}

	stopped, cancel := context.WithCancel(ctx)
	cancel()
	free := addLinkedWorktree(t, repo, "free")
	_, err = svc.removeGitWorktree(stopped, request(free))
	require.Error(t, err)
	_, refused := errors.AsType[*rpcStatusError](err)
	assert.False(t, refused, "an interrupted Git command is no refusal: %v", err)
	assert.DirExists(t, free)
	response, err := svc.removeGitWorktree(ctx, request(free))
	require.NoError(t, err)
	assert.Nil(t, response.GetBranchCleanup())
	assert.NoDirExists(t, free)
	assert.True(t, localBranchExists(t, repo, "free"))
}

func TestRemoveGitWorktree_OutlivesItsClient(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "feat")
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	writer := newTestWriter()
	svc.handleRemoveGitWorktree(gone, browserUserCaller(), &leapmuxv1.RemoveGitWorktreeRequest{Path: dir}, writer)
	requireNoRejection(t, writer)
	assert.NoDirExists(t, dir)
}
