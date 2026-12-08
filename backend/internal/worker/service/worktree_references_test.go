package service

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
