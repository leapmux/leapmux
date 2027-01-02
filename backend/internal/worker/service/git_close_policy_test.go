package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsGitTopLevel(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	nested := filepath.Join(root, "frontend", "src")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	sibling := t.TempDir()
	for _, tc := range []struct {
		name, dir string
		info      *gitPathInfo
		want      bool
	}{
		{"root", root, &gitPathInfo{TopLevel: root}, true},
		{"nested", nested, &gitPathInfo{TopLevel: root}, false},
		{"sibling", sibling, &gitPathInfo{TopLevel: root}, false},
		{"empty directory", "", &gitPathInfo{TopLevel: root}, false},
		{"empty top level", root, &gitPathInfo{}, false},
		{"absent information", root, nil, false},
		{"missing directory", filepath.Join(root, "missing"), &gitPathInfo{TopLevel: root}, false},
		{"missing top level", root, &gitPathInfo{TopLevel: filepath.Join(root, "missing")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, isGitTopLevel(tc.dir, tc.info)) })
	}
	for _, dir := range []string{root, nested} {
		alias := filepath.Join(t.TempDir(), "alias")
		require.NoError(t, os.Symlink(dir, alias))
		assert.Equal(t, dir == root, isGitTopLevel(alias, &gitPathInfo{TopLevel: root}))
	}
}

func TestWorktreeCloseIgnoresUnrelatedMissingDirectory(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "unrelated-missing")
	createAgentForPath(t, fx.svc, "unrelated", filepath.Join(t.TempDir(), "missing"))
	inspection, err := fx.svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, fx.tabID, "user-1")
	require.NoError(t, err)
	require.True(t, inspection.ShouldPrompt)
	require.Empty(t, inspection.ErrorHint)
	result := fx.svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.WorktreeRemoval)
	assert.NoDirExists(t, fx.wtDir)
}

func TestWorktreeRemovalSerializesTabAdmission(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_BROWSER} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "admission-race")
			ctx := testutil.WallClockContext(t)
			removalReady := make(chan struct{})
			continueRemoval := make(chan struct{})
			admissionReady := make(chan struct{})
			fx.svc.beforeWorktreeRemovalFn = func() {
				close(removalReady)
				select {
				case <-continueRemoval:
				case <-ctx.Done():
				}
			}
			fx.svc.worktreeLifecycle.beforeAdmissionFn = func() { close(admissionReady) }
			closed := make(chan *leapmuxv1.TabCloseOutcome, 1)
			go func() {
				result := fx.svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
				closed <- result
			}()
			select {
			case <-removalReady:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			admitted := make(chan error, 1)
			go func() {
				switch kind {
				case leapmuxv1.TabType_TAB_TYPE_AGENT:
					dispatch(fx.d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: fx.wtDir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}}, fx.w)
					if len(fx.w.errors) == 0 {
						admitted <- nil
					} else {
						admitted <- errors.New(fx.w.errors[0].message)
					}
				case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
					dispatch(fx.d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{WorkingDir: fx.wtDir}, fx.w)
					if len(fx.w.errors) == 0 {
						admitted <- nil
					} else {
						admitted <- errors.New(fx.w.errors[0].message)
					}
				case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_BROWSER:
					payload := fileTabPayload(filepath.Join(fx.wtDir, "README.md"), fx.wtDir)
					if kind == leapmuxv1.TabType_TAB_TYPE_BROWSER {
						payload = &leapmuxv1.TabPayload{WorkingDir: fx.wtDir, Kind: &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:5173/"}}}
					}
					admitted <- fx.svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{UserID: "user-1", TabID: "new-payload", Payload: payload})
				case leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS:
					admitted <- errors.New("invalid test tab type")
				}
			}()
			select {
			case <-admissionReady:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			close(continueRemoval)
			select {
			case result := <-closed:
				require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.WorktreeRemoval)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case err := <-admitted:
				require.ErrorContains(t, err, "directory changed during admission")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			rows, err := fx.svc.Queries.ListLiveTabWorkingDirs(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT)
			require.NoError(t, err)
			assert.Empty(t, rows)
		})
	}
}

func TestWorktreeCloseIgnoresDeadLinks(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "dead-links")
	fx.svc.registerTabForWorktree(fx.wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "absent")
	result := fx.svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.WorktreeRemoval)
	assert.NoDirExists(t, fx.wtDir)
}

func TestWorktreeCloseResolvesMissingRootLink(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, leapmuxv1.TabType_TAB_TYPE_AGENT, "missing-link")
	require.NoError(t, fx.svc.Queries.DeleteWorktreeTabsByWorktreeID(context.Background(), fx.wtID))
	result := fx.svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.WorktreeRemoval)
	assert.NoDirExists(t, fx.wtDir)
}

func TestUntrackedPayloadWorktreeRefusesDeletion(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	checkout := existingCheckoutForSafetyTest(t)
	wt, nested := checkout.worktree, checkout.nested
	ctx := context.Background()
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "file", Payload: fileTabPayload(filepath.Join(nested, "committed.txt"), wt),
	}))
	inspection, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_FILE, "file", "user-1")
	require.NoError(t, err)
	assert.True(t, inspection.ShouldPrompt)
	assert.NotEmpty(t, inspection.GetWorktreeRemovalVerdict().GetBlockedReason())
	_, err = svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(wt))
	assert.ErrorIs(t, err, sql.ErrNoRows)
	result := svc.closePayloadTabCommon("user-1", "file", leapmuxv1.TabType_TAB_TYPE_FILE, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE})
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.WorktreeRemoval)
	assert.DirExists(t, wt)
}

func TestWorktreeTrackingKeepsItsIDAfterBackfillQueryFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := context.Background()
	repo := initRepo(t)
	plan, err := svc.validateGitMode(ctx, repo, createWorktreeSetup("backfill-fault", ""))
	require.NoError(t, err)
	queries := svc.Queries
	svc.Queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "FROM tab_locations"})
	result, err := svc.executeGitMode(ctx, plan)
	require.NoError(t, err, "a backfill failure must not invalidate the stored worktree")
	require.NotEmpty(t, result.WorktreeID)
	require.Equal(t, result.WorktreeID, result.Rollback.CreatedWorktree.WorktreeID)
	svc.Queries = queries
	svc.rollbackGitMode(result)
	_, err = queries.GetWorktreeByPath(ctx, pathutil.CanonicalizeAbsent(plan.WorktreePath))
	assert.ErrorIs(t, err, sql.ErrNoRows)
	assert.NoDirExists(t, plan.WorktreePath)
}

func TestNestedReferencesBeforeRootTracking(t *testing.T) {
	t.Parallel()
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "agent", true: "terminal"}[terminal], func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			checkout := existingCheckoutForSafetyTest(t)
			wt, nested := checkout.worktree, checkout.nested
			if terminal {
				createTerminalForPath(t, svc, "nested", nested)
			} else {
				createAgentForPath(t, svc, "nested", nested)
			}
			createAgentForPath(t, svc, "root", wt)
			result, err := svc.executeUseCurrent(context.Background(), gitModePlan{WorkingDir: wt})
			require.NoError(t, err)
			require.NotEmpty(t, result.WorktreeID)
			svc.registerTabForWorktree(result.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, "root")
			inspection, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "root", "user-1")
			require.NoError(t, err)
			assert.False(t, inspection.ShouldPrompt)
			// Remove the backfill to prove that removal checks live directories too.
			require.NoError(t, svc.Queries.DeleteWorktreeTabsByWorktreeID(context.Background(), result.WorktreeID))
			svc.registerTabForWorktree(result.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, "root")
			closed := svc.closeAgentTabCommon("user-1", "root", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED, closed.WorktreeRemoval)
			checkout.assertPreserved(t)
		})
	}
}

func TestNestedRepositoryUsesItsOwnTopLevel(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	checkout := existingCheckoutForSafetyTest(t)
	wt, nested := checkout.worktree, checkout.nested
	independent := initRepo(t)
	inner := filepath.Join(nested, "library")
	require.NoError(t, os.Rename(independent, inner))
	createAgentForPath(t, svc, "inner", inner)
	info, err := queryGitPathInfo(context.Background(), inner)
	require.NoError(t, err)
	assert.True(t, isGitTopLevel(inner, info))
	other, err := svc.hasOtherLiveWorktreeTab(context.Background(), wt, ownedTabKey{})
	require.NoError(t, err)
	assert.True(t, other, "a live nested repository must protect its enclosing directory")
	createAgentForPath(t, svc, "outer", wt)
	wtID, err := svc.ensureTrackedWorktree(context.Background(), wt)
	require.NoError(t, err)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "outer")
	result := svc.closeAgentTabCommon("user-1", "outer", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED, result.WorktreeRemoval)
	assert.DirExists(t, inner)
	assert.DirExists(t, filepath.Join(inner, ".git"))
}

func TestNestedUnreadableReferencePreservesCheckout(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	checkout := existingCheckoutForSafetyTest(t)
	wt, nested := checkout.worktree, checkout.nested
	createAgentForPath(t, svc, "nested-missing", filepath.Join(nested, "missing"))
	createAgentForPath(t, svc, "root", wt)
	wtID, err := svc.ensureTrackedWorktree(context.Background(), wt)
	require.NoError(t, err)
	svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "root")
	inspection, err := svc.inspectLastTabClose(context.Background(), leapmuxv1.TabType_TAB_TYPE_AGENT, "root", "user-1")
	require.NoError(t, err)
	assert.False(t, inspection.ShouldPrompt)
	assert.NotEmpty(t, inspection.ErrorHint)
	closed := svc.closeAgentTabCommon("user-1", "root", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, closed.WorktreeRemoval)
	checkout.assertPreserved(t)
}

func TestNestedRepositoryPayloadAndTerminalPreserveCheckout(t *testing.T) {
	t.Parallel()
	for _, file := range []bool{false, true} {
		t.Run(map[bool]string{false: "terminal", true: "file"}[file], func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			checkout := existingCheckoutForSafetyTest(t)
			repo, wt, nested := checkout.repo, checkout.worktree, checkout.nested
			inner := filepath.Join(nested, "library")
			require.NoError(t, os.Rename(initRepo(t), inner))
			if file {
				require.NoError(t, svc.TabPayloads.Register(context.Background(), RegisterTabPayloadParams{
					UserID: "user-1", TabID: "inner-file", Payload: fileTabPayload(filepath.Join(inner, "README.md"), repo),
				}))
			} else {
				createTerminalForPath(t, svc, "inner-terminal", inner)
			}
			createAgentForPath(t, svc, "outer", wt)
			wtID, err := svc.ensureTrackedWorktree(context.Background(), wt)
			require.NoError(t, err)
			svc.registerTabForWorktree(wtID, leapmuxv1.TabType_TAB_TYPE_AGENT, "outer")
			result := svc.closeAgentTabCommon("user-1", "outer", worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
			assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_STILL_REFERENCED, result.WorktreeRemoval)
			assert.DirExists(t, filepath.Join(inner, ".git"))
			checkout.assertPreserved(t)
		})
	}
}

func TestWorktreeRemovalIgnoresArtifactsLibraryTab(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := context.Background()
	checkout := existingCheckoutForSafetyTest(t)
	wt := checkout.worktree

	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1",
		TabID:  "artifacts-lib",
		Payload: &leapmuxv1.TabPayload{
			WorkingDir: wt,
			Kind:       &leapmuxv1.TabPayload_ArtifactLibrary{ArtifactLibrary: &leapmuxv1.ArtifactLibraryTabPayload{}},
		},
	}))

	row, err := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: "user-1", TabID: "artifacts-lib"})
	require.NoError(t, err)
	assert.Empty(t, row.WorkingDir)

	wtID, err := svc.ensureTrackedWorktree(ctx, wt)
	require.NoError(t, err)
	wtRow, err := svc.Queries.GetWorktreeByID(ctx, wtID)
	require.NoError(t, err)
	svc.backfillWorktreeLinks(ctx, wtRow)

	count, err := svc.Queries.CountWorktreeTabs(ctx, wtID)
	require.NoError(t, err)
	assert.Zero(t, count, "backfillWorktreeLinks must not link TAB_TYPE_ARTIFACTS to a worktree")

	other, err := svc.hasOtherLiveWorktreeTab(ctx, wt, ownedTabKey{})
	require.NoError(t, err)
	assert.False(t, other, "TAB_TYPE_ARTIFACTS must not block worktree removal")
}

func TestCloseCheckoutCanonicalGroups(t *testing.T) {
	t.Parallel()
	t.Run("case-only Windows siblings", func(t *testing.T) {
		_, first, second := windowsCaseSiblingWorktrees(t)
		svc, _, _ := setupTestService(t)
		tabs := []struct{ id, dir string }{{"first", first}, {"second", second}}
		for _, tab := range tabs {
			createAgentForPath(t, svc, tab.id, tab.dir)
		}
		response, err := svc.inspectCloseCheckouts(t.Context(), []*leapmuxv1.TabIdent{agentTabIdent("first"), agentTabIdent("second")}, svc.RegisteredBy(), closeReviewOptions{prepare: true})
		require.NoError(t, err)
		require.Len(t, response.Checkouts, 2)
		paths := make(map[string]string)
		for _, checkout := range response.Checkouts {
			require.Len(t, checkout.GetTabs(), 1)
			paths[checkout.GetTabs()[0].GetTabId()] = checkout.GetCheckoutPath()
		}
		for _, tab := range tabs {
			path, err := nativeDirectory(tab.dir)
			require.NoError(t, err)
			require.Equal(t, path, paths[tab.id])
		}
	})
	repo := initRepo(t)
	first, second := addLinkedWorktree(t, repo, "one"), addLinkedWorktree(t, repo, "two")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(first, alias); err != nil {
		t.Skip(err)
	}
	svc, _, _ := setupTestService(t)
	createAgentForPath(t, svc, "first", first)
	createAgentForPath(t, svc, "alias", alias)
	createAgentForPath(t, svc, "second", second)
	response, err := svc.inspectCloseCheckouts(t.Context(), []*leapmuxv1.TabIdent{agentTabIdent("first"), agentTabIdent("alias"), agentTabIdent("second")}, svc.RegisteredBy(), closeReviewOptions{prepare: true})
	require.NoError(t, err)
	require.Len(t, response.Checkouts, 2)
	require.Len(t, response.Checkouts[0].Tabs, 2)
	require.Len(t, response.Checkouts[1].Tabs, 1)
	info, err := queryGitPathInfo(t.Context(), first)
	require.NoError(t, err)
	info.HeadSHA = "different"
	_, err = registeredCheckoutPath(t.Context(), info)
	require.Error(t, err)
	copyDir := filepath.Join(t.TempDir(), "copy")
	require.NoError(t, os.CopyFS(copyDir, os.DirFS(first)))
	createAgentForPath(t, svc, "copy", copyDir)
	response, err = svc.inspectCloseCheckouts(t.Context(), []*leapmuxv1.TabIdent{agentTabIdent("copy")}, svc.RegisteredBy(), closeReviewOptions{prepare: true})
	require.NoError(t, err)
	require.Len(t, response.Checkouts, 1)
	require.Empty(t, response.Checkouts[0].RemovalSelectionId)
	require.NotEmpty(t, response.Checkouts[0].ErrorHint)
}

func TestCloseDiscoveryResolvesAlternatePaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	alias := filepath.Join(root, "alias")
	dir := filepath.Join(root, "checkout")
	require.NoError(t, os.Mkdir(dir, 0700))
	if err := os.Symlink(dir, alias); err != nil {
		t.Skip(err)
	}
	svc, _, _ := setupTestService(t)
	top, err := svc.verifyGitCheckoutForClose(t.Context(), ownedTabKey{}, dir, &gitPathInfo{Directory: dir, TopLevel: alias}, nil)
	require.NoError(t, err)
	require.True(t, top)
}

func TestCloseDiscoveryDistinguishesCaseSiblings(t *testing.T) {
	t.Parallel()
	_, first, second := windowsCaseSiblingWorktrees(t)
	svc, _, _ := setupTestService(t)
	top, err := svc.verifyGitCheckoutForClose(t.Context(), ownedTabKey{}, second, &gitPathInfo{Directory: second, TopLevel: first}, nil)
	require.NoError(t, err)
	require.False(t, top)
}

func windowsCaseSiblingWorktrees(t *testing.T) (repo, first, second string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("requires a case-sensitive Windows directory")
	}
	repo = initRepo(t)
	parent := t.TempDir()
	first, second = filepath.Join(parent, "Upper"), filepath.Join(parent, "upper")
	run(t, repo, "git", "worktree", "add", "-b", "one", first)
	if _, err := os.Stat(second); err == nil {
		t.Skip("the test directory is case-insensitive")
	} else {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	run(t, repo, "git", "worktree", "add", "-b", "two", second)
	return repo, first, second
}

func TestWorktreeRemovalPolicyCaseSiblings(t *testing.T) {
	t.Parallel()
	repo, first, second := windowsCaseSiblingWorktrees(t)
	run(t, repo, "git", "worktree", "lock", "--reason", "first checkout", first)
	svc, _, _ := setupTestService(t)
	blocked, err := svc.worktreeRemovalBlockedReason(t.Context(), first, nil)
	require.NoError(t, err)
	require.Contains(t, blocked, "first checkout")
	blocked, err = svc.worktreeRemovalBlockedReason(t.Context(), second, nil)
	require.NoError(t, err)
	require.Empty(t, blocked)
}

func TestWorktreeRemovalPolicyNativeInventory(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "topic")
	info, err := queryGitPathInfo(t.Context(), dir)
	require.NoError(t, err)
	raw, err := listRepositoryWorktrees(t.Context(), gitutil.Repository{GitDir: info.CommonDir})
	require.NoError(t, err)
	require.Len(t, raw, 2)
	paths, err := listGitWorktreePaths(t.Context(), dir)
	require.NoError(t, err)
	for _, entry := range raw {
		if runtime.GOOS == "windows" {
			require.Contains(t, entry.GetPath(), "/")
		}
		require.Contains(t, paths, filepath.FromSlash(entry.GetPath()))
	}
}

func TestWorktreeEntryForRetainsUncertaintyForMissingRegistrations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	missing := filepath.Join(root, "missing")
	other := filepath.Join(root, "other")
	entries := []*leapmuxv1.GitWorktreeEntry{{Path: other}}
	entry, err := worktreeEntryFor(entries, missing)
	require.NoError(t, err)
	require.Nil(t, entry)
	entry, err = worktreeEntryFor(entries, filepath.Join(root, "OTHER"))
	require.Error(t, err)
	require.Nil(t, entry)
	_, err = worktreeEntryFor([]*leapmuxv1.GitWorktreeEntry{{Path: filepath.Join(root, "café")}}, filepath.Join(root, "cafe\u0301"))
	require.Error(t, err)
	entry, err = worktreeEntryFor(entries, other)
	require.NoError(t, err)
	require.Same(t, entries[0], entry)

	require.NoError(t, os.Mkdir(other, 0700))
	entry, err = worktreeEntryFor(entries, missing)
	require.NoError(t, err)
	require.Nil(t, entry)

	alias := filepath.Join(root, "alias")
	if err := os.Symlink(other, alias); err == nil {
		entries = append(entries, &leapmuxv1.GitWorktreeEntry{Path: alias, Locked: true})
		_, err = worktreeEntryFor(entries, other)
		require.ErrorContains(t, err, "multiple worktree registrations")
	}
	entries[0].Path = "relative"
	_, err = worktreeEntryFor(entries, missing)
	require.Error(t, err)
}
