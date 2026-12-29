package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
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

// waitForStartupFailure blocks until the agent or terminal startup
// registry reports STARTUP_FAILED for id, so tests can synchronize on
// the async startup goroutine's post-rollback work before asserting.
func waitForStartupFailure(t *testing.T, svc *Service, id string) {
	t.Helper()
	testutil.RequireEventually(t, func() bool {
		if status, _, _, ok := svc.AgentStartup.status(id); ok && status == leapmuxv1.AgentStatus_AGENT_STATUS_STARTUP_FAILED {
			return true
		}
		if status, _, _, ok := svc.TerminalStartup.status(id); ok && status == leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED {
			return true
		}
		return false
	}, "startup never reached STARTUP_FAILED for id=%s", id)
}

func TestOpenAgent_RollsBackCreatedWorktreeOnStartFailure(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	branchName := "feature/agent-worktree"
	worktreePath := expectedWorktreePath(t, repoDir, branchName)

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
			GitSetup:   createWorktreeSetup(branchName, ""),
		},
	}, w)

	require.Empty(t, w.errors)
	// waitForStartupFailure syncs on AgentStartup.fail(), which the runAgentStartup
	// goroutine calls AFTER rollbackGitMode completes its worktree and conditional branch deletion.
	// Assert on git/DB state only once that's done — otherwise branch cleanup may
	// still be running when the earlier `directoryExists == false` poll fires.
	for _, id := range collectAgentIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
	assert.False(t, directoryExists(worktreePath))
	assert.False(t, localBranchExists(t, repoDir, branchName))

	_, err := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func directoryExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestOpenAgent_RollsBackCreatedBranchOnStartFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	originalBranch := currentBranchName(t, repoDir)
	branchName := "feature/agent-branch"

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
			GitSetup:   createBranchSetup(branchName, ""),
		},
	}, w)

	require.Empty(t, w.errors)
	// Same ordering as the worktree rollback tests: wait until failStartup has
	// finished rollbackGitMode, then assert. Polling git while rollback's
	// checkout and branch cleanup still hold the repo races Windows mandatory locks
	// on .git/config ("Permission denied").
	for _, id := range collectAgentIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
	assert.Equal(t, originalBranch, currentBranchName(t, repoDir))
	assert.False(t, localBranchExists(t, repoDir, branchName))
}

func TestOpenAgent_RollsBackCreatedBranchToDetachedHEADOnStartFailure(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initRepo(t)
	originalCommit := strings.TrimSpace(mustGitOutput(t, ctx, repoDir, "rev-parse", "HEAD"))
	run(t, repoDir, "git", "checkout", "--detach", "HEAD")
	branchName := "feature/detached-rollback"

	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("forced start failure")
	}

	dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: repoDir,
			GitSetup:   createBranchSetup(branchName, ""),
		},
	}, w)

	require.Empty(t, w.errors)
	// See TestOpenAgent_RollsBackCreatedBranchOnStartFailure for why the
	// wait-for-fail synchronization precedes the git asserts.
	for _, id := range collectAgentIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
	assert.Equal(t, "HEAD", currentBranchName(t, repoDir))
	assert.Equal(t, originalCommit, strings.TrimSpace(mustGitOutput(t, ctx, repoDir, "rev-parse", "HEAD")))
	assert.False(t, localBranchExists(t, repoDir, branchName))
}

func TestOpenTerminal_RollsBackCreatedWorktreeOnStartFailure(t *testing.T) {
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
	// See TestOpenAgent_RollsBackCreatedWorktreeOnStartFailure for why the
	// wait-for-fail synchronization precedes the git/DB asserts.
	for _, id := range collectTerminalIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
	assert.False(t, directoryExists(worktreePath))
	assert.False(t, localBranchExists(t, repoDir, branchName))

	_, err := svc.Queries.GetWorktreeByPath(ctx, worktreePath)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestOpenTerminal_RollsBackCreatedBranchOnStartFailure(t *testing.T) {
	t.Parallel()

	repoDir := initRepo(t)
	originalBranch := currentBranchName(t, repoDir)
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
	// See TestOpenAgent_RollsBackCreatedBranchOnStartFailure for why the
	// wait-for-fail synchronization precedes the git asserts.
	for _, id := range collectTerminalIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
	assert.Equal(t, originalBranch, currentBranchName(t, repoDir))
	assert.False(t, localBranchExists(t, repoDir, branchName))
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
	// Poll for the async startup to complete, then verify branch unchanged.
	for _, id := range collectTerminalIDs(w) {
		waitForStartupFailure(t, svc, id)
	}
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
