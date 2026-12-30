package service

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/automation/stored"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
)

// withGitSetup opens a tab with setup in dir.
func withGitSetup(kind leapmuxv1.TabType, tabID, dir string, setup *leapmuxv1.GitSetup) (string, proto.Message) {
	method, request := testProcessCreation(kind, tabID, dir)
	switch r := request.(type) {
	case *leapmuxv1.OpenAgentRequest:
		r.Launch.GitSetup = setup
	case *leapmuxv1.OpenTerminalRequest:
		r.GitSetup = setup
	}
	return method, request
}

func foldersOfRun(t *testing.T, svc *Service) stored.Folders {
	t.Helper()
	run, err := svc.Queries.GetAutomationRun(t.Context(), "run-own")
	require.NoError(t, err)
	return run.Folders
}

// expectedWorktree is the element of a new worktree of repo.
func expectedWorktree(repo, path, branch, tabID string) stored.Folder {
	return stored.Folder{TabID: tabID, Worktree: path, Repository: filepath.Join(repo, ".git"), Branch: branch}
}

// isMarked reports whether the worktree of a folder exists and says that the tab of the folder created it.
func isMarked(folder stored.Folder) bool {
	info, err := queryGitPathInfo(context.Background(), folder.Worktree)
	if err != nil {
		return false
	}
	ours, err := isWorktreeOfTab(info, folder)
	return err == nil && ours
}

// Each new worktree and each scratch folder of a run stands in the row of the run, whoever of the run created it, and in
// each workspace. A folder that a tab only uses does not stand there.
func TestRunFolders_EveryNewFolderOfTheRun(t *testing.T) {
	t.Parallel()
	const agentTab, terminalTab = leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	// Every program starts and works on, because a failed start removes its new worktree again.
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}
	withoutTerminalProcess(svc)
	repo := pathutil.Canonicalize(initRepo(t))
	worktrees := filepath.Join(filepath.Dir(repo), filepath.Base(repo)+"-worktrees")
	seedAutomationRun(t, svc, "own", runStarts)

	own := agentTabCaller("own")
	helper := tabCaller("helper", claudeAgent("helper"), claudeAgent("own"))
	open := func(caller channel.Caller, method string, request proto.Message) {
		t.Helper()
		require.Empty(t, callAs(t, d, caller, method, request))
	}
	openIn := func(caller channel.Caller, kind leapmuxv1.TabType, tabID string, setup *leapmuxv1.GitSetup) {
		t.Helper()
		method, request := withGitSetup(kind, tabID, repo, setup)
		open(caller, method, request)
		// The open reply precedes the Git work. Wait for the tab to finish
		// startup before another tab uses its worktree or we check its marker.
		ctx := testutil.WallClockContext(t)
		if kind == agentTab {
			require.NoError(t, svc.AgentStartup.WaitForStartup(ctx, tabID), tabID)
		} else {
			require.NoError(t, svc.TerminalStartup.WaitForStartup(ctx, tabID), tabID)
		}
	}

	// The engine opens the own agent as the user.
	openIn(userCaller(), agentTab, "own", createWorktreeSetup("automation/deps", ""))
	openIn(own, agentTab, "helper", createWorktreeSetup("helper", ""))
	openIn(helper, terminalTab, "terminal", createWorktreeSetup("terminal", ""))
	method, request := scratchCreationRequest(agentTab, creationIntent("scratch-agent"))
	request.(*leapmuxv1.OpenAgentRequest).Creation.Placement.WorkspaceId = "another-workspace"
	open(helper, method, request)
	method, request = scratchCreationRequest(terminalTab, creationIntent("scratch-terminal"))
	open(own, method, request)

	want := stored.Folders{
		expectedWorktree(repo, filepath.Join(worktrees, "automation/deps"), "automation/deps", "own"),
		expectedWorktree(repo, filepath.Join(worktrees, "helper"), "helper", "helper"),
		expectedWorktree(repo, filepath.Join(worktrees, "terminal"), "terminal", "terminal"),
	}
	for _, folder := range want {
		require.True(t, isMarked(folder), "the worktree of %s says who created it", folder.TabID)
	}
	agentRow := requireAgentRow(t, svc, "scratch-agent")
	terminalRow, err := svc.Queries.GetTerminal(t.Context(), "scratch-terminal")
	require.NoError(t, err)
	want = append(want, stored.Folder{ScratchID: agentRow.ScratchID, TabID: "scratch-agent"}, stored.Folder{ScratchID: terminalRow.ScratchID, TabID: "scratch-terminal"})
	assert.Equal(t, want, foldersOfRun(t, svc))

	// None of these creates a folder for the run.
	existing := filepath.Join(worktrees, "helper")
	openIn(own, agentTab, "selects-a-worktree", useWorktreePathSetup(existing))
	openIn(own, terminalTab, "uses-the-checkout", nil)
	openIn(own, agentTab, "creates-a-branch", createBranchSetup("only-a-branch", ""))
	openIn(userCaller(), agentTab, "of-the-user", createWorktreeSetup("of-the-user", ""))
	openIn(agentTabCaller("ordinary"), terminalTab, "of-another-agent", createWorktreeSetup("of-another-agent", ""))
	method, request = scratchCreationRequest(agentTab, creationIntent("scratch-of-the-user"))
	open(userCaller(), method, request)
	_, err = svc.Queries.GetWorktreeByPath(t.Context(), pathutil.CanonicalizeAbsent(filepath.Join(worktrees, "of-another-agent")))
	require.NoError(t, err, "the last worktree exists")
	assert.Equal(t, want, foldersOfRun(t, svc))
}

// The folder and the tab enter the database together. When this transaction fails, the run has no folder that nobody
// created.
func TestRunFolders_WithoutATabTheRunHasNoFolder(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	seedAutomationRun(t, svc, "own", runWorks)
	svc.commitCreationFn = func(tx *sql.Tx) error { return errors.New("the disk is full") }
	repo := initRepo(t)
	for _, tc := range []func() (string, proto.Message){
		func() (string, proto.Message) {
			return withGitSetup(leapmuxv1.TabType_TAB_TYPE_AGENT, "helper", repo, createWorktreeSetup("helper", ""))
		},
		func() (string, proto.Message) {
			return scratchCreationRequest(leapmuxv1.TabType_TAB_TYPE_TERMINAL, creationIntent("terminal"))
		},
	} {
		method, request := tc()
		require.NotEmpty(t, callAs(t, d, agentTabCaller("own"), method, request))
		assert.Empty(t, foldersOfRun(t, svc))
	}
}

// The Worker stops between two steps of a new worktree. The path stands in the run from the first step on, and the next
// start writes into the worktree which tab created it, also when the worktree is there already.
func TestRunFolders_AStopOfTheWorkerWhileTheWorktreeIsCreated(t *testing.T) {
	t.Parallel()
	for name, created := range map[string]bool{"before the worktree exists": false, "after it exists": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			seedAutomationRun(t, svc, "saved", runStarts)
			_, err := svc.DB.ExecContext(t.Context(), `UPDATE automation_runs SET id = 'run-own'`)
			require.NoError(t, err)
			plan, err := svc.validateGitMode(t.Context(), initRepo(t), createWorktreeSetup("deps", ""))
			require.NoError(t, err)
			intent, err := svc.prepareCreationStartup(t.Context(), plan)
			require.NoError(t, err)
			op := savedAgentCreation(t, svc, intent)
			want := stored.Folders{{TabID: "saved", Worktree: plan.WorktreePath, Repository: plan.RepoGitDir, Branch: "deps"}}
			assert.Equal(t, want, foldersOfRun(t, svc))

			if created {
				op.runtime.startupIntent().Started = true
				_, err = svc.executeGitMode(t.Context(), intent.Plan)
				require.NoError(t, err)
				assert.DirExists(t, plan.WorktreePath)
				assert.False(t, isMarked(want[0]))
			}
			for range 2 {
				_, err = op.runCreationPhase0(context.Background())
				require.NoError(t, err)
				assert.True(t, isMarked(want[0]))
				assert.Equal(t, want, foldersOfRun(t, svc))
				op.runtime.startupIntent().Result = nil // The stop came before the caller saw the result.
			}
		})
	}
}
