package service

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorktreeDirectoryMatchesFiltersAndDeduplicates(t *testing.T) {
	t.Parallel()
	checkout := existingCheckoutForSafetyTest(t)
	wt := checkout.worktree
	top := pathutil.Canonicalize(wt)
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(wt, alias))
	unrelated := t.TempDir()
	dirs := []string{alias, unrelated, filepath.Join(unrelated, "missing"), ""}
	for range 100 {
		dirs = append(dirs, wt)
	}
	var calls atomic.Int32
	probe := newBranchInfoProbe(branchProbeConcurrency)
	probe.query = func(ctx context.Context, dir string) (*gitPathInfo, error) {
		calls.Add(1)
		return queryGitPathInfo(ctx, dir)
	}
	matches := matchWorktreeDirectories(context.Background(), top, dirs, probe)
	assert.True(t, matches[wt].matches)
	assert.True(t, matches[alias].matches)
	assert.False(t, matches[unrelated].matches)
	assert.NoError(t, matches[filepath.Join(unrelated, "missing")].err)
	assert.Equal(t, int32(1), calls.Load(), "duplicate aliases and unrelated paths must not start extra Git processes")
}

func TestWorktreeDirectoryMatchesRetainsUnresolvedTargetReferences(t *testing.T) {
	t.Parallel()
	checkout := existingCheckoutForSafetyTest(t)
	wt := checkout.worktree
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(wt, alias))
	broken := filepath.Join(t.TempDir(), "broken")
	require.NoError(t, os.Symlink(filepath.Join(wt, "missing"), broken))
	dirs := []string{filepath.Join(wt, "missing"), filepath.Join(alias, "missing"), broken}
	matches := matchWorktreeDirectories(context.Background(), pathutil.Canonicalize(wt), dirs, newBranchInfoProbe(branchProbeConcurrency))
	for _, dir := range dirs {
		assert.Error(t, matches[dir].err, "an unresolved target reference must prevent deletion: %s", dir)
	}
}

func TestTabPayloadLinkDir_BrowserTabReturnsWorkingDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	payload := &leapmuxv1.TabPayload{
		WorkingDir: dir,
		Kind: &leapmuxv1.TabPayload_Browser{
			Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:5173/"},
		},
	}
	assert.Equal(t, dir, tabPayloadLinkDir(payload))
}

func TestRetiringWorktreeTabs_DecodesBrowserTeardownPayload(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	workDir := t.TempDir()
	const tabID = "b-retiring-wt"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: "user-1",
		TabID:  tabID,
		Payload: &leapmuxv1.TabPayload{
			WorkingDir: workDir,
			Kind:       &leapmuxv1.TabPayload_Browser{Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:5173/"}},
		},
	}))
	seedPendingBrowserCreation(t, svc, tabID, "")
	changed, err := svc.Queries.SetTabTeardownPending(t.Context(), db.SetTabTeardownPendingParams{
		UserID:   "user-1",
		WorkerID: svc.WorkerID,
		TabID:    tabID,
		TabType:  int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, changed)

	tabs, err := svc.retiringWorktreeTabs(t.Context())
	require.NoError(t, err)
	var found *liveWorktreeTab
	for i := range tabs {
		if tabs[i].key.tabID == tabID {
			found = &tabs[i]
			break
		}
	}
	require.NotNil(t, found)
	require.NoError(t, found.err)
	assert.Equal(t, pathutil.CanonicalizeAbsent(workDir), pathutil.CanonicalizeAbsent(found.workingDir))
	assert.Equal(t, pathutil.CanonicalizeAbsent(workDir), pathutil.CanonicalizeAbsent(found.linkDir))
}

func TestContainmentRequiresGitInventory(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	_, err := svc.observeReviewedCheckout(t.Context(), t.TempDir(), nil, nil)
	require.Error(t, err)
}

func TestContainmentProtectsExternalRegistration(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	outer := createWorktreeForTest(t, svc, repo, "outer")
	createAgentForPath(t, svc, "last", outer.WorkingDir)
	run(t, repo, "git", "worktree", "add", "-b", "inner", filepath.Join(outer.WorkingDir, "inner"))
	report, err := svc.inspectCloseCheckouts(t.Context(), []*leapmuxv1.TabIdent{agentTabIdent("last")}, svc.RegisteredBy(), true)
	require.NoError(t, err)
	require.Len(t, report.Checkouts, 1)
	assert.NotEmpty(t, report.Checkouts[0].GetWorktreeRemovalVerdict().GetBlockedReason())
	assert.Empty(t, report.Checkouts[0].GetRemovalSelectionId())
}

func TestWorktreeDirectoryMatchesCaseSibling(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("Windows case-sensitive directories only")
	}
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	parent := t.TempDir()
	first, second := filepath.Join(parent, "Upper"), filepath.Join(parent, "upper")
	run(t, repo, "git", "worktree", "add", "-b", "one", first)
	if _, err := os.Stat(second); err == nil {
		t.Skip("case-insensitive filesystem")
	}
	run(t, repo, "git", "worktree", "add", "-b", "two", second)
	createAgentForPath(t, svc, "other", second)
	wt, err := svc.Queries.CreateWorktree(t.Context(), db.CreateWorktreeParams{ID: "first", WorktreePath: first, RepoRoot: repo, RepoGitDir: filepath.Join(repo, ".git"), BranchName: "one"})
	require.NoError(t, err)
	svc.backfillWorktreeLinks(t.Context(), wt)
	registerQuakeShell(t, svc, "other-shell", second)
	listed, err := svc.inspectWorktreeLiveTabs(t.Context(), svc.RegisteredBy(), first)
	require.NoError(t, err)
	require.Empty(t, listed.LiveTabs)
	info, err := queryGitPathInfo(t.Context(), first)
	require.NoError(t, err)
	selection, err := captureRemovalSelection(svc.RegisteredBy(), info)
	require.NoError(t, err)
	defer selection.releaseReview()
	require.NoError(t, svc.reapCheckoutQuakeShells(t.Context(), selection))
	require.True(t, svc.QuakeTerminals.Has("other-shell"))
	count, err := svc.Queries.CountWorktreeTabs(t.Context(), wt.ID)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestContainmentLateRegistration(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"close", "direct"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			repo := initRepo(t)
			dir := createWorktreeForTest(t, svc, repo, "outer").WorkingDir
			inner := filepath.Join(dir, "inner")
			file := filepath.Join(inner, "keep")
			insert := func() {
				run(t, repo, "git", "worktree", "add", "-b", "inner", inner)
				require.NoError(t, os.WriteFile(file, nil, 0600))
			}
			if phase == "close" {
				svc.beforeWorktreeRemovalFn = insert
				result := closeOuterCheckout(t, svc, dir, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, ForceWorktreeRemoval: true})
				assert.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_FAILED, result.GetWorktreeRemoval(), result)
			} else {
				svc.beforeGitIndexLockFn = func(string) { insert() }
				w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: dir, Force: true})
				assert.NotEmpty(t, w.errors)
			}
			assert.FileExists(t, file)
			assert.True(t, localBranchExists(t, repo, "inner"))
			assert.True(t, localBranchExists(t, repo, "outer"))
		})
	}
	testLateIgnoredRepository(t, false)
}

func closeOuterCheckout(t *testing.T, svc *Service, dir string, choice worktreeCloseChoice) *leapmuxv1.TabCloseOutcome {
	t.Helper()
	createAgentForPath(t, svc, "outer-agent", dir)
	return svc.closeTabCommon(leapmuxv1.TabType_TAB_TYPE_AGENT, "outer-agent", svc.RegisteredBy().String(), choice, func() {}, func() (bool, error) { return rowsAffected(svc.Queries.CloseAgent(t.Context(), "outer-agent")) }, nil)
}

func testLateIgnoredRepository(t *testing.T, cancellation bool) {
	t.Helper()
	for _, phase := range []string{"reviewed", "late", "no force"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("inner/\n"), 0600))
			run(t, repo, "git", "add", ".gitignore")
			run(t, repo, "git", "commit", "-m", "Ignore the nested folder")
			dir := createWorktreeForTest(t, svc, repo, "outer").WorkingDir
			inner := filepath.Join(dir, "inner")
			file := filepath.Join(inner, "keep")
			insert := func() {
				require.NoError(t, os.Mkdir(inner, 0700))
				run(t, inner, "git", "init")
				testutil.PinGitTestConfig(t, inner)
				require.NoError(t, os.WriteFile(file, nil, 0600))
			}
			choice := worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE, ForceWorktreeRemoval: phase != "no force"}
			const reason = `Nested Git checkout "inner" (its contents were not inspected)`
			if phase == "reviewed" {
				insert()
				choice.ReviewedForceReasons = []string{reason}
			} else {
				svc.beforeWorktreeRemovalFn = insert
			}
			var result *leapmuxv1.TabCloseOutcome
			if cancellation {
				row := savedPayloadCancellation(t, svc, dir)
				encoded, err := encodeReviewedForceReasons(choice.ReviewedForceReasons)
				require.NoError(t, err)
				_, err = svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET cancel_force_worktree_removal=?, cancel_reviewed_force_reasons=? WHERE tab_id=?", choice.ForceWorktreeRemoval, encoded, row.TabID)
				require.NoError(t, err)
				key := db.GetTabCreationParams{UserID: row.UserID, WorkerID: row.WorkerID, TabID: row.TabID}
				row, err = svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				journal, err := loadCreationCancelJournal(svc, row)
				require.NoError(t, err)
				require.NoError(t, journal.prepare(t.Context(), row))
				row, err = svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				result, err = svc.runCreationCancellation(t.Context(), row)
				require.NoError(t, err)
			} else {
				result = closeOuterCheckout(t, svc, dir, choice)
			}
			if phase == "reviewed" {
				require.Equal(t, leapmuxv1.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, result.GetWorktreeRemoval(), result)
				require.NoDirExists(t, dir)
				return
			}
			want := worktreeChangedAfterReview
			if phase == "no force" {
				want = worktreeNeedsForce
			}
			assert.Equal(t, want, result.GetFailureMessage())
			assert.Contains(t, result.GetFailureDetail(), reason)
			assert.FileExists(t, file)
			assert.True(t, localBranchExists(t, repo, "outer"))
		})
	}
}

func TestPlannedWorktreeAncestorPaths(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"absent", "intermediate", "file", "loop", "dangling", "redirected", "sibling", "missing ancestor", "relative", "empty"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			parent := pathutil.Canonicalize(t.TempDir())
			child := filepath.Join(parent, "child")
			plan := gitModePlan{WorktreeAncestorPath: parent, WorktreePath: filepath.Join(child, "new")}
			switch kind {
			case "missing ancestor":
				require.NoError(t, os.Remove(parent))
			case "intermediate":
				require.NoError(t, os.Mkdir(child, 0700))
			case "file":
				require.NoError(t, os.WriteFile(child, nil, 0600))
			case "sibling":
				plan.WorktreePath = filepath.Join(parent+"2", "new")
			case "relative":
				plan.WorktreePath = "relative"
			case "empty":
				plan.WorktreePath = ""
			case "loop", "dangling", "redirected":
				target := child
				if kind == "dangling" {
					target = child + "-missing"
				}
				if kind == "redirected" {
					target = t.TempDir()
				}
				if err := os.Symlink(target, child); err != nil {
					t.Skip(err)
				}
			}
			err := plan.verifyWorktreeAncestor()
			if kind == "absent" || kind == "intermediate" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			if kind == "missing ancestor" {
				require.ErrorContains(t, err, "ancestor of the planned worktree changed")
			}
		})
	}
}

func TestContainmentCanonicalReferences(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	top := filepath.Join(root, "repo")
	sibling := top + "2"
	require.NoError(t, os.Mkdir(top, 0700))
	require.NoError(t, os.Mkdir(sibling, 0700))
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(top, alias); err != nil {
		t.Skip(err)
	}
	missing := filepath.Join(alias, "missing")
	observation, err := observeWorktreeContainment(t.Context(), top, []string{alias, sibling, missing}, nil)
	require.NoError(t, err)
	require.True(t, observation.matched[alias])
	require.False(t, observation.matched[sibling])
	require.True(t, observation.matched[missing])
	require.Error(t, observation.blocked)
	observation, err = observeWorktreeContainment(t.Context(), top, nil, []string{alias, sibling})
	require.NoError(t, err)
	require.NoError(t, observation.blocked)
	observation, err = observeWorktreeContainment(t.Context(), top, nil, []string{missing})
	require.NoError(t, err)
	require.Error(t, observation.blocked)
	broken := filepath.Join(root, "broken")
	require.NoError(t, os.Symlink(missing, broken))
	_, err = observeWorktreeContainment(t.Context(), top, []string{broken}, nil)
	require.Error(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = observeWorktreeContainment(ctx, top, nil, []string{})
	require.ErrorIs(t, err, context.Canceled)
}
