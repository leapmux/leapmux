package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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

func TestFindFiles_GitRepoIgnoreDeletedUntrackedDirsAndInvalidation(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "src", "components"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "ignored_dir"), 0o755))

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}

	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored_dir/\n*.log\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "components", "ChatInput.tsx"), []byte("export const ChatInput = 1;\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "src", "deleted_on_disk.ts"), []byte("bye\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "ignored_dir", "secret.ts"), []byte("ignored\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "debug.log"), []byte("log\n"), 0o644))

	runGit("add", ".gitignore", "src/components/ChatInput.tsx", "src/deleted_on_disk.ts")
	runGit("commit", "-m", "initial")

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

	// Subdirectory root is cached with the repo's toplevel and invalidated when the toplevel flushes.
	subDir := filepath.Join(repo, "src")
	subResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: subDir,
		Query:    "ChatInput",
	})
	require.Empty(t, errs)
	require.Len(t, subResp.GetEntries(), 1)
	assert.Equal(t, "components/ChatInput.tsx", subResp.GetEntries()[0].GetPath())

	// Add a new file under src/ and invalidate via toplevel; next query sees it immediately.
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "AddedAfterFlush.ts"), []byte("ok\n"), 0o644))
	svc.fileFinderCache().InvalidateToplevel(repo)

	afterResp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath: subDir,
		Query:    "AddedAfterFlush",
	})
	require.Empty(t, errs)
	require.Len(t, afterResp.GetEntries(), 1)
	assert.Equal(t, "AddedAfterFlush.ts", afterResp.GetEntries()[0].GetPath())
}

func TestFindFiles_NonGitRankingMultiRootAndHomeBoundary(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	rootA := filepath.Join(home, "projA")
	rootB := filepath.Join(home, "projB")

	require.NoError(t, os.MkdirAll(filepath.Join(rootA, "deep", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, ".venv", "lib"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(rootA, "__pycache__"), 0o755))
	require.NoError(t, os.MkdirAll(rootB, 0o755))

	require.NoError(t, os.WriteFile(filepath.Join(rootA, "app.ts"), []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "deep", "nested", "appShell.ts"), []byte("b"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, ".venv", "lib", "app.py"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootA, "__pycache__", "app.pyc"), []byte("skip"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(rootB, "appConfig.ts"), []byte("c"), 0o644))

	svc, d, _ := setupTestService(t)
	svc.HomeDir = home
	svc.fileFinder = newFilePathIndexCache(quartz.NewMock(t))

	// Multi-root query ranks exact basename ahead of camelCase/prefix and tags root_index.
	resp, errs := callFindFiles(t, d, &leapmuxv1.FindFilesRequest{
		RootPath:        rootA,
		AdditionalRoots: []string{rootB},
		Query:           "app",
		OpenPaths:       []string{"deep/nested/appShell.ts"},
		ChangedPaths:    []string{"appConfig.ts"},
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

	// Cancelled caller context returns cleanly without panicking.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := svc.loadRootFileIndex(cancelCtx, svc.fileFinderCache(), rootA)
	assert.True(t, err == nil || errors.Is(err, context.Canceled))
}
