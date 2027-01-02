package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func callFindFiles(t *testing.T, d testRPCDispatcher, req *leapmuxv1.FindFilesRequest) (*leapmuxv1.FindFilesResponse, []testError) {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerFileServiceFindFilesProcedure, req, w)
	if len(w.errors) > 0 {
		return nil, w.errors
	}
	var resp leapmuxv1.FindFilesResponse
	lastResponse(t, w, &resp)
	return &resp, nil
}

func runTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v in %s failed: %s", args, dir, string(out))
}

func TestFindFiles_GitRepoIgnoreDeletedUntrackedDirsAndInvalidation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "src", "components"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "ignored_dir"), 0o755))

	runTestGit(t, repo, "init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored_dir/\n*.log\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "components", "ChatInput.tsx"), []byte("export const ChatInput = 1;\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "deleted_on_disk.ts"), []byte("bye\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "ignored_dir", "secret.ts"), []byte("ignored\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "debug.log"), []byte("log\n"), 0o644))

	runTestGit(t, repo, "add", ".gitignore", "src/components/ChatInput.tsx", "src/deleted_on_disk.ts")
	runTestGit(t, repo, "commit", "-m", "initial")

	// Delete tracked file from disk without staging removal; FindFiles must NOT return it.
	require.NoError(t, os.Remove(filepath.Join(repo, "src", "deleted_on_disk.ts")))
	// Create an untracked non-ignored file.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "untracked.ts"), []byte("new\n"), 0o644))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath:    repo,
		IncludeDirs: true,
	})
	require.Empty(t, errs)
	assert.True(t, resp.GetUsedGitIndex())

	paths := make(map[string]*leapmuxv1.FoundFileEntry)
	for _, entry := range resp.GetEntries() {
		paths[entry.GetPath()] = entry
	}
	assert.Contains(t, paths, "src/components/ChatInput.tsx")
	assert.Contains(t, paths, "src/untracked.ts")
	assert.True(t, paths["src/untracked.ts"].GetIsUntracked())
	assert.Contains(t, paths, "src/components")
	assert.True(t, paths["src/components"].GetIsDir())
	assert.NotContains(t, paths, "src/deleted_on_disk.ts", "deleted tracked file must be subtracted")
	assert.NotContains(t, paths, "ignored_dir/secret.ts", "gitignored file must be excluded")
	assert.NotContains(t, paths, "debug.log", "gitignored file must be excluded")

	// Warm gitRepoCache with the initial repository status before indexing the subdirectory.
	svc.GitRepos.TriggerRefresh(repo)
	// A flush stores the toplevel before its callbacks evict the file indexes. Wait for the
	// end of the flush, or a late callback evicts the subdirectory index that is built below.
	testutil.RequireEventuallyWallClock(t, func() bool {
		svc.GitRepos.mu.Lock()
		defer svc.GitRepos.mu.Unlock()
		return !svc.GitRepos.flushing && svc.GitRepos.dirToToplevel[repo] != ""
	}, "the first flush did not finish")

	// Subdirectory root is cached with the repo's toplevel (via repopaths.GitToplevel fallback
	// for a cold subdirectory) and invalidated when gitRepoCache flushes a status change.
	subDir := filepath.Join(repo, "src")
	subResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: subDir,
		Query:    "ChatInput",
	})
	require.Empty(t, errs)
	require.Len(t, subResp.GetEntries(), 1)
	assert.Equal(t, "components/ChatInput.tsx", subResp.GetEntries()[0].GetPath())

	// Add a new file and modify a tracked file; before gitRepoCache flushes, the cached index
	// does not yet include AddedAfterFlush.ts.
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "AddedAfterFlush.ts"), []byte("ok\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "components", "ChatInput.tsx"), []byte("export const ChatInput = 2;\n"), 0o644))

	cachedResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: subDir,
		Query:    "AddedAfterFlush",
	})
	require.Empty(t, errs)
	assert.Empty(t, cachedResp.GetEntries(), "subdirectory index must remain cached until gitRepoCache flushes")

	// Flush gitRepoCache for the repo toplevel; its onToplevelChanged hook evicts the cached subdirectory.
	svc.GitRepos.TriggerRefresh(repo)
	require.Eventually(t, func() bool {
		afterResp, callErrs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
			RootPath: subDir,
			Query:    "AddedAfterFlush",
		})
		return len(callErrs) == 0 && len(afterResp.GetEntries()) == 1 && afterResp.GetEntries()[0].GetPath() == "AddedAfterFlush.ts"
	}, 3*time.Second, 20*time.Millisecond)
}

func TestFindFiles_GitRepoWithUninitializedSubmodule(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	subOrigin := filepath.Join(home, "sub-origin")
	mainOrigin := filepath.Join(home, "main-origin")
	clonedRepo := filepath.Join(home, "cloned-repo")

	require.NoError(t, os.MkdirAll(subOrigin, 0o755))
	runTestGit(t, subOrigin, "init")
	require.NoError(t, os.WriteFile(filepath.Join(subOrigin, "sub.go"), []byte("package sub\n"), 0o644))
	runTestGit(t, subOrigin, "add", "sub.go")
	runTestGit(t, subOrigin, "commit", "-m", "init sub")

	require.NoError(t, os.MkdirAll(mainOrigin, 0o755))
	runTestGit(t, mainOrigin, "init")
	require.NoError(t, os.WriteFile(filepath.Join(mainOrigin, "main.go"), []byte("package main\n"), 0o644))
	runTestGit(t, mainOrigin, "add", "main.go")
	runTestGit(t, mainOrigin, "commit", "-m", "init main")
	runTestGit(t, mainOrigin, "-c", "protocol.file.allow=always", "submodule", "add", subOrigin, "libs/sub")
	runTestGit(t, mainOrigin, "commit", "-m", "add submodule")
	sub := filepath.Join(mainOrigin, "libs", "sub")
	require.NoError(t, os.Remove(filepath.Join(sub, "sub.go")))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "new.go"), nil, 0o644))
	entries, _, err := buildGitFileIndex(t.Context(), mainOrigin)
	require.NoError(t, err)
	var paths []string
	for _, entry := range entries {
		paths = append(paths, entry.relPath)
	}
	assert.Contains(t, paths, "libs/sub/new.go")
	assert.NotContains(t, paths, "libs/sub/sub.go")

	// Clone without --recurse-submodules so libs/sub is an uninitialized submodule.
	runTestGit(t, home, "clone", mainOrigin, clonedRepo)
	require.NoError(t, os.WriteFile(filepath.Join(clonedRepo, "untracked.go"), []byte("package main\n"), 0o644))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: clonedRepo,
	})
	require.Empty(t, errs)
	assert.True(t, resp.GetUsedGitIndex(), "repo with uninitialized submodule must still index via git")

	byPath := make(map[string]*leapmuxv1.FoundFileEntry, len(resp.GetEntries()))
	for _, entry := range resp.GetEntries() {
		byPath[entry.GetPath()] = entry
	}
	assert.Contains(t, byPath, "main.go")
	assert.Contains(t, byPath, "untracked.go")
	assert.True(t, byPath["untracked.go"].GetIsUntracked())
}

func TestFindFiles_NonGitRankingMultiRootLimitAndHomeBoundary(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	rootA := filepath.Join(home, "projA")
	rootB := filepath.Join(home, "projB")

	require.NoError(t, os.MkdirAll(filepath.Join(rootA, "deep", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".venv", "lib"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, "__pycache__"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, "node_modules", "pkg"), 0o755))
	// Placeholder .git directory without HEAD (not a git repo) must still be skipped by WalkDir.
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".git"), 0o755))
	require.NoError(t, os.MkdirAll(rootB, 0o755))

	require.NoError(t, os.WriteFile(filepath.Join(rootA, "app.ts"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "deep", "nested", "appShell.ts"), []byte("b"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, ".venv", "lib", "app.py"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "__pycache__", "app.pyc"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "node_modules", "pkg", "app.js"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, ".git", "app.conf"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootB, "appConfig.ts"), []byte("c"), 0o644))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	// Non-git walk skips .venv, __pycache__, node_modules, and .git, and tags multi-root indices.
	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath:        rootA,
		AdditionalRoots: []string{rootB},
		Query:           "app",
		OpenPaths:       []string{"deep/nested/appShell.ts"},
		ChangedPaths:    []string{filepath.Join(rootB, "appConfig.ts")},
		IncludeHidden:   true,
	})
	require.Empty(t, errs)
	assert.False(t, resp.GetUsedGitIndex())
	require.Len(t, resp.GetEntries(), 3)

	byPath := make(map[string]*leapmuxv1.FoundFileEntry)
	for _, e := range resp.GetEntries() {
		byPath[e.GetPath()] = e
		assert.NotEmpty(t, e.GetMatchIndices())
	}
	assert.Equal(t, uint32(0), byPath["app.ts"].GetRootIndex())
	assert.Equal(t, uint32(0), byPath["deep/nested/appShell.ts"].GetRootIndex())
	assert.True(t, byPath["deep/nested/appShell.ts"].GetIsOpen())
	assert.Equal(t, uint32(1), byPath["appConfig.ts"].GetRootIndex())
	assert.True(t, byPath["appConfig.ts"].GetIsChanged())
	assert.NotContains(t, byPath, ".venv/lib/app.py")
	assert.NotContains(t, byPath, "__pycache__/app.pyc")
	assert.NotContains(t, byPath, "node_modules/pkg/app.js")
	assert.NotContains(t, byPath, ".git/app.conf")

	// Smart-case: uppercase query matches camelCase Shell but not lowercase app.ts.
	caseResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: rootA,
		Query:    "Shell",
	})
	require.Empty(t, errs)
	require.Len(t, caseResp.GetEntries(), 1)
	assert.Equal(t, "deep/nested/appShell.ts", caseResp.GetEntries()[0].GetPath())

	// Relative traversal path is rejected by validate.ResolveLiteralPath.
	_, denyErrs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: "../escape",
		Query:    "a",
	})
	require.NotEmpty(t, denyErrs, "traversal path must be rejected")
}

func TestFindFiles_RankingOrderAndBoosts(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	rankRoot := filepath.Join(home, "rank")
	require.NoError(t, os.MkdirAll(filepath.Join(rankRoot, "dir"), 0o755))
	for _, name := range []string{
		"foo",      // exact basename
		"foobar",   // basename prefix
		"myFooBar", // camelCase boundary match
		"xfxoxox",  // non-boundary subsequence
	} {
		require.NoError(t, os.WriteFile(filepath.Join(rankRoot, "dir", name), []byte("x"), 0o644))
	}

	boostRoot := filepath.Join(home, "boost")
	for _, sub := range []string{"a", "b", "c"} {
		require.NoError(t, os.MkdirAll(filepath.Join(boostRoot, sub), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(boostRoot, sub, "widget.ts"), []byte("w"), 0o644))
	}

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	// Exact basename > basename prefix > boundary > subsequence.
	rankResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: rankRoot,
		Query:    "foo",
	})
	require.Empty(t, errs)
	require.Len(t, rankResp.GetEntries(), 4)
	gotOrder := make([]string, len(rankResp.GetEntries()))
	for i, entry := range rankResp.GetEntries() {
		gotOrder[i] = entry.GetPath()
	}
	assert.Equal(t, []string{
		"dir/foo",
		"dir/foobar",
		"dir/myFooBar",
		"dir/xfxoxox",
	}, gotOrder)
	assert.Greater(t, rankResp.GetEntries()[0].GetScore(), rankResp.GetEntries()[1].GetScore())
	assert.Greater(t, rankResp.GetEntries()[1].GetScore(), rankResp.GetEntries()[2].GetScore())
	assert.Greater(t, rankResp.GetEntries()[2].GetScore(), rankResp.GetEntries()[3].GetScore())

	// open_paths (+180) outranks changed_paths (+120), which outranks unboosted files despite alphabetical order.
	boostResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath:     boostRoot,
		Query:        "widget",
		OpenPaths:    []string{"c/widget.ts"},
		ChangedPaths: []string{"b/widget.ts"},
	})
	require.Empty(t, errs)
	require.Len(t, boostResp.GetEntries(), 3)
	assert.Equal(t, "c/widget.ts", boostResp.GetEntries()[0].GetPath())
	assert.True(t, boostResp.GetEntries()[0].GetIsOpen())
	assert.Equal(t, "b/widget.ts", boostResp.GetEntries()[1].GetPath())
	assert.True(t, boostResp.GetEntries()[1].GetIsChanged())
	assert.Equal(t, "a/widget.ts", boostResp.GetEntries()[2].GetPath())
	assert.Greater(t, boostResp.GetEntries()[0].GetScore(), boostResp.GetEntries()[1].GetScore())
	assert.Greater(t, boostResp.GetEntries()[1].GetScore(), boostResp.GetEntries()[2].GetScore())
}

func TestFindFiles_LimitCapAtMax100(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	manyRoot := filepath.Join(home, "many")
	require.NoError(t, os.MkdirAll(manyRoot, 0o755))
	for i := range 120 {
		require.NoError(t, os.WriteFile(filepath.Join(manyRoot, fmt.Sprintf("item-%03d.ts", i)), []byte("x"), 0o644))
	}

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: manyRoot,
		Limit:    200,
	})
	require.Empty(t, errs)
	assert.Len(t, resp.GetEntries(), maxFindFilesLimit, "FindFiles must cap returned entries at 100")
	assert.GreaterOrEqual(t, resp.GetTotalIndexed(), uint32(120))
}

func TestFindFiles_SingleflightCallerCancelIsolation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	coldRoot := filepath.Join(home, "cold")
	require.NoError(t, os.MkdirAll(coldRoot, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(coldRoot, "target.ts"), []byte("ok"), 0o644))

	svc, _, _ := setupTestService(t)
	svc.HomeDir = home
	cache := newFilePathIndexCache(quartz.NewMock(t))

	buildStarted := make(chan struct{})
	releaseBuild := make(chan struct{})
	var buildCalls atomic.Int32
	var buildCtxErr atomic.Value
	cache.buildFn = func(ctx context.Context, root string) (*cachedRootIndex, error) {
		buildCalls.Add(1)
		close(buildStarted)
		<-releaseBuild
		if ctx.Err() != nil {
			buildCtxErr.Store(ctx.Err())
		}
		return svc.buildRootFileIndex(ctx, cache, root)
	}

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()

	type loadResult struct {
		idx *cachedRootIndex
		err error
	}
	res1Ch := make(chan loadResult, 1)
	res2Ch := make(chan loadResult, 1)

	go func() {
		idx, err := svc.loadRootFileIndex(ctx1, cache, coldRoot)
		res1Ch <- loadResult{idx: idx, err: err}
	}()
	<-buildStarted

	go func() {
		idx, err := svc.loadRootFileIndex(t.Context(), cache, coldRoot)
		res2Ch <- loadResult{idx: idx, err: err}
	}()
	// Confirm caller 2 is waiting on the shared in-flight build rather than completing early.
	assert.Never(t, func() bool { return len(res2Ch) > 0 }, 30*time.Millisecond, 5*time.Millisecond)

	// Cancel caller 1; it must receive context.Canceled while caller 2 still completes.
	cancel1()
	res1 := <-res1Ch
	require.ErrorIs(t, res1.err, context.Canceled)
	assert.Nil(t, res1.idx)

	close(releaseBuild)
	res2 := <-res2Ch
	require.NoError(t, res2.err)
	require.NotNil(t, res2.idx)
	assert.Equal(t, int32(1), buildCalls.Load(), "both callers must share one singleflight build")
	assert.Nil(t, buildCtxErr.Load(), "cancelling caller 1 must not cancel the detached build context")
	require.Len(t, res2.idx.entries, 1)
	assert.Equal(t, "target.ts", res2.idx.entries[0].relPath)
}

func TestFindFiles_AdditionalRootsPreserveOriginalRootIndex(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	primary := filepath.Join(home, "primary")
	missing := filepath.Join(home, "does-not-exist")
	extraA := filepath.Join(home, "extraA")
	extraB := filepath.Join(home, "extraB")
	require.NoError(t, os.MkdirAll(primary, 0o755))
	require.NoError(t, os.MkdirAll(extraA, 0o755))
	require.NoError(t, os.MkdirAll(extraB, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(primary, "primary.ts"), []byte("p"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extraA, "from_a.ts"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(extraB, "from_b.ts"), []byte("b"), 0o644))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home

	// additional_roots[0] is empty, [1] duplicates primary, [2] is missing on disk,
	// [3] is extraA (must receive root_index 4), [4] duplicates extraA, and
	// [5] is extraB (must receive root_index 6).
	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: primary,
		AdditionalRoots: []string{
			"",
			primary,
			missing,
			extraA,
			extraA,
			extraB,
		},
	})
	require.Empty(t, errs)

	byPath := make(map[string]*leapmuxv1.FoundFileEntry)
	for _, entry := range resp.GetEntries() {
		byPath[entry.GetPath()] = entry
	}
	require.Contains(t, byPath, "primary.ts")
	require.Contains(t, byPath, "from_a.ts")
	require.Contains(t, byPath, "from_b.ts")
	assert.Equal(t, uint32(0), byPath["primary.ts"].GetRootIndex())
	assert.Equal(t, uint32(4), byPath["from_a.ts"].GetRootIndex())
	assert.Equal(t, uint32(6), byPath["from_b.ts"].GetRootIndex())
}

// A client gives the spelling of a path that the user opened, which can pass
// through a symlink, while the index holds the resolved root.
func TestFindFiles_BoostPathsThroughSymlinks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	realRoot := filepath.Join(home, "real")
	require.NoError(t, os.MkdirAll(filepath.Join(realRoot, "src"), 0o755))
	for _, name := range []string{"open.ts", "changed.ts", "plain.ts"} {
		require.NoError(t, os.WriteFile(filepath.Join(realRoot, "src", name), nil, 0o644))
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	// The index lists a symlinked file under the name of the link.
	require.NoError(t, os.Symlink("plain.ts", filepath.Join(realRoot, "src", "link.ts")))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home
	for _, root := range []string{alias, realRoot} {
		resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
			RootPath:  root,
			OpenPaths: []string{filepath.Join(alias, "src", "open.ts"), "src/link.ts"},
			ChangedPaths: []string{
				filepath.Join(alias, "src", "changed.ts"),
				// A deleted file in a deleted directory stays harmless.
				filepath.Join(alias, "gone", "deleted.ts"),
			},
		})
		require.Empty(t, errs)
		var open, changed []string
		for _, entry := range resp.GetEntries() {
			if entry.GetIsOpen() {
				open = append(open, entry.GetPath())
			}
			if entry.GetIsChanged() {
				changed = append(changed, entry.GetPath())
			}
		}
		assert.ElementsMatch(t, []string{"src/open.ts", "src/link.ts"}, open, "root %s", root)
		assert.Equal(t, []string{"src/changed.ts"}, changed, "root %s", root)
	}
}

func TestFindFilesRootIdentity(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	primary, extra := filepath.Join(home, "a"), filepath.Join(home, "b")
	for _, root := range []string{primary, extra} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
		for _, name := range []string{"xaxb-a.txt", " leading.txt", "app.ts"} {
			require.NoError(t, os.WriteFile(filepath.Join(root, "src", name), nil, 0o644))
		}
	}
	svc, d, _ := setupTestService(t)
	svc.HomeDir = home
	req := &leapmuxv1.FindFilesRequest{RootPath: primary, AdditionalRoots: []string{extra, filepath.Join(primary, "src")}, Query: "app", OpenPaths: []string{filepath.Join(extra, "src", "app.ts")}}
	resp, errs := callFindFiles(t, d, req)
	require.Empty(t, errs)
	assert.Len(t, resp.Entries, 2)
	assert.EqualValues(t, 1, resp.Entries[0].RootIndex)
	assert.False(t, resp.Entries[1].IsOpen)
	req.Query = "ab"
	resp, errs = callFindFiles(t, d, req)
	require.Empty(t, errs)
	assert.Len(t, resp.Entries, 2)
	req.Query = "leading"
	resp, errs = callFindFiles(t, d, req)
	require.Empty(t, errs)
	assert.Equal(t, "src/ leading.txt", resp.Entries[0].Path)
	req.Query = ""
	req.DirectoriesOnly = true
	req.IncludeDirs = true
	req.Limit = 1
	resp, errs = callFindFiles(t, d, req)
	require.Empty(t, errs)
	assert.True(t, resp.Entries[0].IsDir)
}

func TestFindFilesNestedRootSuppliesHiddenParentEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	nested := filepath.Join(root, ".config")
	require.NoError(t, os.Mkdir(nested, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "settings.json"), nil, 0o644))
	svc, d, _ := setupTestService(t)
	svc.HomeDir = root
	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: root, AdditionalRoots: []string{nested}, Query: "settings",
	})
	require.Empty(t, errs)
	require.Len(t, resp.Entries, 1)
	assert.Equal(t, "settings.json", resp.Entries[0].Path)
	assert.EqualValues(t, 1, resp.Entries[0].RootIndex)
}

func TestFindFilesInvalidationDuringBuild(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	root := t.TempDir()
	cache := svc.fileFinder
	cache.buildFn = func(_ context.Context, dir string) (*cachedRootIndex, error) {
		cache.InvalidateToplevel(root)
		return &cachedRootIndex{root: dir, toplevel: root, builtAt: cache.now()}, nil
	}
	_, err := svc.loadRootFileIndex(t.Context(), cache, root)
	require.NoError(t, err)
	_, hit := cache.get(root)
	assert.False(t, hit)
}

func TestFindFilesCachesAllRequestedRoots(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	svc.HomeDir = t.TempDir()
	var builds atomic.Int32
	svc.fileFinder.buildFn = func(_ context.Context, root string) (*cachedRootIndex, error) {
		builds.Add(1)
		return &cachedRootIndex{
			root:    root,
			entries: []indexedFilePath{makeIndexedFilePath("entry.txt", false, false)},
			builtAt: svc.fileFinder.now(),
		}, nil
	}
	req := &leapmuxv1.FindFilesRequest{}
	for i := range 18 {
		dir := filepath.Join(svc.HomeDir, fmt.Sprintf("repo%d", i))
		require.NoError(t, os.Mkdir(dir, 0o755))
		if i == 0 {
			req.RootPath = dir
		} else {
			req.AdditionalRoots = append(req.AdditionalRoots, dir)
		}
	}
	// The seventeenth additional root exceeds the request limit. Typing
	// another character must reuse every index from the first request.
	for _, query := range []string{"e", "en"} {
		req.Query = query
		resp, errs := callFindFiles(t, dispatcher, req)
		require.Empty(t, errs)
		require.Len(t, resp.Entries, 17)
		for i, entry := range resp.Entries {
			assert.EqualValues(t, i, entry.RootIndex)
		}
		assert.EqualValues(t, 17, builds.Load())
	}
}
