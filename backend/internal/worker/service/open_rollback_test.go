package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// The registry reports failure after the Git rollback and the database write.
// Wait on that transition so real Git commands can finish on a busy runner.
func waitForStartupFailure[S ~int32](t *testing.T, registry *startupRegistry[S], id string) string {
	t.Helper()
	err := registry.WaitForStartup(testutil.WallClockContext(t), id)
	require.ErrorIs(t, err, errStartupFailed, "startup of %s", id)
	status, message, _, ok := registry.status(id)
	require.True(t, ok)
	require.Equal(t, registry.failedStatus, status)
	return message
}

func requireForcedStartFailure[S ~int32](t *testing.T, registry *startupRegistry[S], ids []string) {
	t.Helper()
	require.Len(t, ids, 1)
	require.Contains(t, waitForStartupFailure(t, registry, ids[0]), "forced start failure")
}

// A start that fails after its worktree exists keeps the worktree, so that a
// restart finds its directory. The tab stays linked, so that its close can still
// offer the deletion.
func TestOpenAgent_KeepsCreatedWorktreeOnStartFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	branchName := "feature/agent-worktree"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)
	svc, d, launchDirs := failFirstAgentLaunch(t)
	id := openAgentExpectingStartFailure(t, svc, d, repoDir, createWorktreeSetup(branchName, ""))

	assert.Equal(t, branchName, currentBranchName(t, worktreePath))
	tracked, err := svc.Queries.GetWorktreeByPath(t.Context(), worktreePath)
	require.NoError(t, err)
	links, err := svc.Queries.CountWorktreeTabs(t.Context(), tracked.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), links)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: agentTabIdent(id)}, w)
	review := decodeResponse(t, w, &leapmuxv1.InspectLastTabCloseResponse{})
	assert.True(t, review.GetShouldPrompt(), "the close of the failed tab offers the deletion")
	assert.Equal(t, worktreePath, review.GetWorktreePath())
	assert.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())

	require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
	assert.Equal(t, []string{worktreePath, worktreePath}, launchDirs())
}

// failFirstAgentLaunch returns a Worker whose first agent launch fails, and a
// reader of the working directory of each launch.
func failFirstAgentLaunch(t *testing.T) (*Service, *testServiceDispatcher, func() []string) {
	t.Helper()
	svc, d, _ := manualRestartFixture(t)
	start := svc.startAgentFn
	var mu sync.Mutex
	var dirs []string
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		mu.Lock()
		dirs = append(dirs, opts.WorkingDir)
		first := len(dirs) == 1
		mu.Unlock()
		if first {
			return nil, errors.New("forced start failure")
		}
		return start(ctx, opts, sink)
	}
	return svc, d, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(dirs)
	}
}

func openAgentExpectingStartFailure(t *testing.T, svc *Service, d testRPCDispatcher, repoDir string, setup *leapmuxv1.GitSetup) string {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{WorkingDir: repoDir, GitSetup: setup},
	}, w)
	require.Empty(t, w.errors)
	ids := collectAgentIDs(w)
	requireForcedStartFailure(t, svc.AgentStartup, ids)
	// The startup commits its creation after it reports the failure, and a
	// restart needs that commit.
	svc.AgentStartup.WaitForInFlight()
	return ids[0]
}

func directoryExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The checkout of a created branch stays on that branch. A rollback would leave
// the directory on the original branch, and a restart would then run there.
func TestOpenAgent_KeepsCreatedBranchOnStartFailure(t *testing.T) {
	t.Parallel()
	for _, detached := range []bool{false, true} {
		t.Run(fmt.Sprintf("detached=%t", detached), func(t *testing.T) {
			t.Parallel()
			repoDir := canonicalRepoDir(t)
			if detached {
				run(t, repoDir, "git", "checkout", "--detach", "HEAD")
			}
			const branchName = "feature/agent-branch"
			svc, d, launchDirs := failFirstAgentLaunch(t)
			id := openAgentExpectingStartFailure(t, svc, d, repoDir, createBranchSetup(branchName, ""))
			assert.Equal(t, branchName, currentBranchName(t, repoDir))

			require.NotNil(t, restartRPC(t, d, id, nil).GetRestarted().GetActiveStatus())
			assert.Equal(t, []string{repoDir, repoDir}, launchDirs())
			assert.Equal(t, branchName, currentBranchName(t, repoDir), "the restarted agent works on the created branch")
		})
	}
}

// A creation that fails after Git made the branch restores the original HEAD.
func TestFailStartup_RollsBackTheBranchOfAnIncompleteCreation(t *testing.T) {
	t.Parallel()
	for _, detached := range []bool{false, true} {
		t.Run(fmt.Sprintf("detached=%t", detached), func(t *testing.T) {
			t.Parallel()
			repoDir := canonicalRepoDir(t)
			if detached {
				run(t, repoDir, "git", "checkout", "--detach", "HEAD")
			}
			originalBranch, originalCommit := currentBranchName(t, repoDir), run(t, repoDir, "git", "rev-parse", "HEAD")
			const branchName = "feature/incomplete-branch"
			svc, _, _ := setupTestService(t)
			plan, err := svc.validateGitMode(t.Context(), repoDir, createBranchSetup(branchName, ""))
			require.NoError(t, err)
			gm, err := svc.executeGitMode(t.Context(), plan)
			require.NoError(t, err)
			require.Equal(t, branchName, currentBranchName(t, repoDir))
			dbAgent := createAgentRowForTest(t, svc, repoDir)
			handle := svc.AgentStartup.begin(dbAgent.ID, func() {})
			require.NotNil(t, handle)

			svc.failAgentStartup(&dbAgent, gm, errors.New("the creation failed"), nil, handle)
			svc.AgentStartup.finishEntry(handle)

			assert.Equal(t, originalBranch, currentBranchName(t, repoDir))
			assert.Equal(t, originalCommit, run(t, repoDir, "git", "rev-parse", "HEAD"))
			assert.False(t, localBranchExists(t, repoDir, branchName))
		})
	}
}

func TestOpenTerminal_KeepsCreatedWorktreeOnStartFailure(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/terminal-worktree"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		return errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: repoDir,
		GitSetup:   createWorktreeSetup(branchName, ""),
		Shell:      testutil.TestShell(),
	}, w)

	require.Empty(t, w.errors)
	requireForcedStartFailure(t, svc.TerminalStartup, collectTerminalIDs(w))
	assert.Equal(t, branchName, currentBranchName(t, worktreePath))
	tracked, err := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	require.NoError(t, err)
	links, err := svc.Queries.CountWorktreeTabs(ctx, tracked.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), links)
}

func TestOpenTerminal_KeepsCreatedBranchOnStartFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	branchName := "feature/terminal-branch"

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		return errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: repoDir,
		GitSetup:   createBranchSetup(branchName, ""),
		Shell:      testutil.TestShell(),
	}, w)

	require.Empty(t, w.errors)
	requireForcedStartFailure(t, svc.TerminalStartup, collectTerminalIDs(w))
	assert.Equal(t, branchName, currentBranchName(t, repoDir))
}

// expectedWorktreePath is where the worker puts the worktree it creates for
// branchName: a `<repo>-worktrees` sibling of the repo.
//
// repoDir is symlink-resolved first, because t.TempDir() hands back
// /var/folders/... on macOS while the worker canonicalizes to the real
// /private/var/... before storing worktree_path. Comparing the unresolved form
// against the DB made every `GetWorktreeByPath(...) == sql.ErrNoRows`
// assertion pass for the wrong reason -- the row was never findable by that
// path whether or not the code under test had deleted it. os.Stat and git are
// symlink-transparent, which is why only the DB lookups noticed.
func expectedWorktreePath(t *testing.T, repoDir, branchName string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(repoDir)
	require.NoError(t, err, "resolve repo dir")
	return filepath.Join(filepath.Dir(resolved), filepath.Base(resolved)+"-worktrees", branchName)
}

func currentBranchName(t *testing.T, repoDir string) string {
	t.Helper()
	out := mustGitOutput(t, context.Background(), repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	return strings.TrimSpace(out)
}

func localBranchExists(t *testing.T, repoDir, branchName string) bool {
	t.Helper()
	_, err := gitutil.Output(context.Background(), repoDir, "rev-parse", "--verify", "refs/heads/"+branchName)
	return err == nil
}

func mustGitOutput(t *testing.T, ctx context.Context, repoDir string, args ...string) string {
	t.Helper()
	out, err := gitutil.Output(ctx, repoDir, args...)
	require.NoError(t, err)
	return out
}

// TestOpenAgent_NoWorktreeMutationOnCreateRecordFailure verifies that a
// createAgentRecord failure aborts before any git mutation. Since validate
// + DB write both run synchronously in OpenAgent and the worktree/branch
// creation lives in runAgentStartup, a sync failure must leave the repo
// untouched — there is literally nothing to roll back.
func TestOpenAgent_NoWorktreeMutationOnCreateRecordFailure(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/agent-create-failure"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.createAgentRecordFn = func(context.Context, *db.Queries, db.CreateAgentParams) error {
		return errors.New("forced create failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
			GitSetup:   createWorktreeSetup(branchName, ""),
		},
	}, w)

	require.Len(t, w.errors, 1)
	require.Equal(t, "failed to create agent", w.errors[0].message)
	assert.NoDirExists(t, worktreePath)
	assert.False(t, localBranchExists(t, repoDir, branchName))

	_, err := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestOpenAgent_NoBranchMutationOnCreateRecordFailure is the create-branch
// analogue: a failing createAgentRecord returns before `git checkout -b`
// runs, so the repo's HEAD and branch set are unchanged.
func TestOpenAgent_NoBranchMutationOnCreateRecordFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	originalBranch := currentBranchName(t, repoDir)
	branchName := "feature/agent-create-branch"

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.createAgentRecordFn = func(context.Context, *db.Queries, db.CreateAgentParams) error {
		return errors.New("forced create failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
			GitSetup:   createBranchSetup(branchName, ""),
		},
	}, w)

	require.Len(t, w.errors, 1)
	require.Equal(t, "failed to create agent", w.errors[0].message)
	assert.Equal(t, originalBranch, currentBranchName(t, repoDir))
	assert.False(t, localBranchExists(t, repoDir, branchName))
}

func TestOpenTerminal_DoesNotRollBackSwitchBranchOnStartFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	run(t, repoDir, "git", "checkout", "-b", "feature/existing")
	run(t, repoDir, "git", "checkout", "-")

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
		return errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: repoDir,
		GitSetup:   checkoutBranchSetup("feature/existing"),
		Shell:      testutil.TestShell(),
	}, w)

	require.Empty(t, w.errors)
	// Switching to an existing branch should NOT be rolled back on failure.
	// Wait for the startup failure before checking the branch.
	requireForcedStartFailure(t, svc.TerminalStartup, collectTerminalIDs(w))
	assert.Equal(t, "feature/existing", currentBranchName(t, repoDir))
}

// collectTerminalIDs extracts terminal_id values from OpenTerminal
// responses captured on the test writer.
func collectTerminalIDs(w *testResponseWriter) []string {
	var ids []string
	for _, r := range w.responses {
		var resp leapmuxv1.OpenTerminalResponse
		if err := proto.Unmarshal(r.GetPayload(), &resp); err == nil && resp.TerminalId != "" {
			ids = append(ids, resp.TerminalId)
		}
	}
	return ids
}

// collectAgentIDs extracts agent ids from OpenAgent responses on the
// test writer.
func collectAgentIDs(w *testResponseWriter) []string {
	var ids []string
	for _, r := range w.responses {
		var resp leapmuxv1.OpenAgentResponse
		if err := proto.Unmarshal(r.GetPayload(), &resp); err == nil && resp.GetAgent().GetId() != "" {
			ids = append(ids, resp.GetAgent().GetId())
		}
	}
	return ids
}
