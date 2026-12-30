package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func TestSelectedWorktreeRejectsReplacementDuringTrackingLookup(t *testing.T) {
	t.Parallel()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.GitRepos.Stop()
	repo := canonicalRepoDir(t)
	checkout := addLinkedWorktree(t, repo, "topic")
	other := canonicalRepoDir(t)
	original := filepath.Join(t.TempDir(), "original")
	originalExclude := filepath.Join(repo, ".git", "info", "exclude")
	replacementExclude := filepath.Join(checkout, ".git", "info", "exclude")
	originalData := []byte("# selected repository\n")
	replacementData := []byte("# replacement repository\n")
	require.NoError(t, os.WriteFile(originalExclude, originalData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(other, ".git", "info", "exclude"), replacementData, 0o644))
	const tabID = "selected-tracking"
	var swapErr error
	svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "GetWorktreeByPath", swap: func() {
		swapErr = os.Rename(checkout, original)
		if swapErr == nil {
			swapErr = os.Rename(other, checkout)
		}
	}})
	var launches atomic.Int32
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		launches.Add(1)
		return nil, errors.New("unexpected agent start")
	}

	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
		Creation: creationIntent(tabID),
		Launch:   &pb.AgentLaunch{WorkingDir: repo, GitSetup: useWorktreePathSetup(checkout)},
	}, w)
	requireNoRejection(t, w)
	svc.AgentStartup.WaitForInFlight()
	require.NoError(t, swapErr)
	require.DirExists(t, original)
	row, err := svc.Queries.GetAgentByID(t.Context(), tabID)
	require.NoError(t, err)
	assert.Contains(t, row.StartupError, errSelectedWorktreeChanged.Error())
	assert.Zero(t, launches.Load())
	_, err = svc.Queries.GetWorktreeByPath(t.Context(), checkout)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = svc.Queries.GetWorktreeForTab(t.Context(), db.GetWorktreeForTabParams{TabType: pb.TabType_TAB_TYPE_AGENT, TabID: tabID})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	got, err := os.ReadFile(originalExclude)
	require.NoError(t, err)
	assert.Equal(t, originalData, got)
	got, err = os.ReadFile(replacementExclude)
	require.NoError(t, err)
	assert.Equal(t, replacementData, got)
	assert.NoFileExists(t, replacementExclude+".lock")
}

func TestSelectedWorktreeRejectsCommonDirectoryChangeDuringTracking(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	svc.GitRepos.Stop()
	ctx := t.Context()
	repo := canonicalRepoDir(t)
	checkout := addLinkedWorktree(t, repo, "topic")
	other := filepath.Join(t.TempDir(), "bare")
	run(t, repo, "git", "clone", "--bare", "--no-hardlinks", repo, other)
	createAgentForPath(t, svc, "candidate", checkout)

	guards := &directoryGuards{}
	t.Cleanup(guards.close)
	plan, err := svc.validateUseWorktree(ctx, repo, useWorktreePathSetup(checkout).GetUseWorktree(), guards)
	require.NoError(t, err)
	plan.destinationGuards = guards
	commonPointer := filepath.Join(plan.SelectedWorktree.GitDir, "commondir")
	svc.Queries = db.New(&copyBeforeTracking{DBTX: svc.DB, query: "ListLiveTabWorkingDirs", swap: func() {
		require.NoError(t, os.WriteFile(commonPointer, []byte(filepath.ToSlash(other)+"\n"), 0600))
	}})

	result, trackErr := svc.executeUseWorktree(ctx, plan)
	live, err := queryGitPathInfo(ctx, checkout)
	require.NoError(t, err)
	require.Equal(t, pathutil.Canonicalize(other), live.CommonDir)
	require.NoError(t, guards.verify(), "all original directories remain in place")
	assert.ErrorIs(t, trackErr, errSelectedWorktreeChanged)
	assert.Empty(t, result.WorktreeID)
	_, err = svc.Queries.GetWorktreeByPath(ctx, checkout)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{TabType: pb.TabType_TAB_TYPE_AGENT, TabID: "candidate"})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}
