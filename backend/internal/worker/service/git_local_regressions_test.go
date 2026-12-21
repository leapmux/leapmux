package service

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestCheckoutBranch_LocalSlashNamePreservesFullIdentity(t *testing.T) {
	t.Parallel()
	for _, branch := range []string{"feature/-foo", "feature/@"} {
		for _, remoteCollision := range []bool{false, true} {
			label := branch
			if remoteCollision {
				label += "/remote-collision"
			}
			t.Run(label, func(t *testing.T) {
				dir := initRepo(t)
				original := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
				run(t, dir, "git", "branch", branch)
				if remoteCollision {
					run(t, dir, "git", "commit", "--allow-empty", "-m", "different remote commit")
					run(t, dir, "git", "update-ref", "refs/remotes/"+branch, "HEAD")
				}
				branches, err := listGitBranches(t.Context(), dir)
				require.NoError(t, err)
				found := false
				for _, entry := range branches {
					if !entry.GetIsRemote() && entry.GetName() == branch {
						found = true
					}
				}
				require.True(t, found, "the offered branch must be checkoutable")
				require.NoError(t, checkoutBranchInDir(t.Context(), dir, branch))
				assert.Equal(t, "refs/heads/"+branch, strings.TrimSpace(run(t, dir, "git", "symbolic-ref", "HEAD")))
				assert.Equal(t, original, strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD")))
			})
		}
	}
}

func TestCheckoutBranch_RejectsInvalidSuffixOnlyForRemoteResolution(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"--help", "@"} {
		t.Run(suffix, func(t *testing.T) {
			dir := initRepo(t)
			run(t, dir, "git", "remote", "add", "origin", ".")
			run(t, dir, "git", "update-ref", "refs/remotes/origin/"+suffix, "HEAD")
			err := checkoutBranchInDir(t.Context(), dir, "origin/"+suffix)
			require.Error(t, err)
			assert.True(t, gitutil.IsBranchNameError(err))
			assert.Equal(t, "refs/heads/main", strings.TrimSpace(run(t, dir, "git", "symbolic-ref", "HEAD")))
			_, err = gitutil.Output(t.Context(), dir, "show-ref", "--verify", "refs/heads/"+suffix)
			assert.Error(t, err)
		})
	}
}

func TestReadGitFile_NestedBlobPaths(t *testing.T) {
	t.Parallel()
	for _, ref := range []leapmuxv1.GitFileRef{leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD, leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED} {
		t.Run(ref.String(), func(t *testing.T) {
			dir := canonicalRepoDir(t)
			path := filepath.Join(dir, "nested", "deep", "tracked.txt")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(path, []byte("committed\n"), 0600))
			run(t, dir, "git", "add", ".")
			run(t, dir, "git", "commit", "-m", "nested file")
			require.NoError(t, os.WriteFile(path, []byte("staged\n"), 0600))
			run(t, dir, "git", "add", ".")
			require.NoError(t, os.WriteFile(path, []byte("working\n"), 0600))
			_, d, w := setupTestService(t)
			dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: path, Ref: ref}, w)
			require.Empty(t, w.errors)
			require.Len(t, w.responses, 1)
			var resp leapmuxv1.ReadGitFileResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
			require.True(t, resp.GetExists())
			want := "committed\n"
			if ref == leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED {
				want = "staged\n"
			}
			assert.Equal(t, want, string(resp.GetContent()))
			assert.Equal(t, path, resp.GetPath())
		})
	}
}

func gitMetadata(t *testing.T, d testRPCDispatcher, path string) *leapmuxv1.GetGitFileMetadataResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, &leapmuxv1.GetGitFileMetadataRequest{Path: path}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var reply leapmuxv1.GetGitFileMetadataResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &reply))
	return &reply
}

func TestGitFileMetadata(t *testing.T) {
	t.Parallel()
	dir := canonicalRepoDir(t)
	path := filepath.Join(dir, "nested", "empty.txt")
	_, d, w := setupTestService(t)
	dispatch(d, leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure, &leapmuxv1.GetGitFileMetadataRequest{Path: path + "\n"}, w)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)
	require.Empty(t, w.responses)

	missing := gitMetadata(t, d, path)
	require.NotNil(t, missing.GetHead())
	require.NotNil(t, missing.GetStaged())
	assert.False(t, missing.GetHead().GetExists())
	assert.False(t, missing.GetStaged().GetExists())

	require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	run(t, dir, "git", "add", ".")
	added := gitMetadata(t, d, path)
	require.NotNil(t, added.GetHead())
	assert.False(t, added.GetHead().GetExists())
	assert.True(t, added.GetStaged().GetExists())
	assert.Zero(t, added.GetStaged().GetTotalSize())
	assert.Equal(t, strings.TrimSpace(run(t, dir, "git", "rev-parse", ":0:nested/empty.txt")), added.GetStaged().GetBlobOid())
	run(t, dir, "git", "commit", "-m", "empty")
	require.NoError(t, os.WriteFile(path, []byte("changed"), 0o600))
	run(t, dir, "git", "add", ".")
	w = newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{
		Path: path, Ref: leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED, ExpectedBlobOid: added.GetStaged().GetBlobOid(),
	}, w)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Aborted, w.errors[0].code)
	run(t, dir, "git", "rm", "-f", "--", "nested/empty.txt")
	deleted := gitMetadata(t, d, path)
	assert.Equal(t, added.GetStaged().GetBlobOid(), deleted.GetHead().GetBlobOid())
	require.NotNil(t, deleted.GetStaged())
	assert.False(t, deleted.GetStaged().GetExists())
	tree := gitMetadata(t, d, filepath.Dir(path))
	require.NotNil(t, tree.GetHead())
	assert.False(t, tree.GetHead().GetExists())
}

func TestGitFileMetadataPartialFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	dir := initRepo(t)
	path := filepath.Join(dir, "staged")
	require.NoError(t, os.WriteFile(path, []byte("data"), 0o600))
	run(t, dir, "git", "add", ".")
	_, d, _ := setupTestService(t)
	t.Setenv("LEAPMUX_TEST_ORIGINAL_GIT_PATH", os.Getenv("PATH"))
	putGitLauncherOnPath(t, `#!/bin/sh
export PATH="$LEAPMUX_TEST_ORIGINAL_GIT_PATH"
case " $* " in
  *" HEAD:staged "*) exit 23 ;;
esac
exec "$REAL_GIT" "$@"
`)
	reply := gitMetadata(t, d, path)
	assert.Nil(t, reply.GetHead())
	assert.True(t, reply.GetStaged().GetExists())
	assert.EqualValues(t, 4, reply.GetStaged().GetTotalSize())
}

func TestGitFileMetadataProcessCount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	dir := addLinkedWorktree(t, initRepo(t), "metadata")
	path := filepath.Join(dir, "report name ")
	require.NoError(t, os.WriteFile(path, []byte("head"), 0o600))
	run(t, dir, "git", "add", ".")
	run(t, dir, "git", "commit", "-m", "committed version")
	require.NoError(t, os.WriteFile(path, []byte("index"), 0o600))
	run(t, dir, "git", "add", ".")
	_, d, _ := setupTestService(t)
	logPath := filepath.Join(t.TempDir(), "launches")
	t.Setenv("GIT_LAUNCH_LOG", logPath)
	t.Setenv("LEAPMUX_TEST_ORIGINAL_GIT_PATH", os.Getenv("PATH"))
	putGitLauncherOnPath(t, `#!/bin/sh
export PATH="$LEAPMUX_TEST_ORIGINAL_GIT_PATH"
case " $* " in
  *" --show-toplevel "*) command=discover ;;
  *" rev-parse "*) command=resolve ;;
  *" cat-file --batch-check "*) command=metadata ;;
  *) command=other ;;
esac
printf '%s\n' "$command" >> "$GIT_LAUNCH_LOG"
exec "$REAL_GIT" "$@"
`)
	response := gitMetadata(t, d, path)
	require.True(t, response.GetHead().GetExists())
	require.True(t, response.GetStaged().GetExists())
	assert.EqualValues(t, 4, response.GetHead().GetTotalSize())
	assert.EqualValues(t, 5, response.GetStaged().GetTotalSize())
	assert.NotEqual(t, response.GetHead().GetBlobOid(), response.GetStaged().GetBlobOid())
	launches, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"discover", "resolve", "resolve", "metadata"}, strings.Fields(string(launches)))
}

func TestReadGitFileMissingParent(t *testing.T) {
	t.Parallel()
	for ref, want := range map[leapmuxv1.GitFileRef]string{
		leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD:   "committed",
		leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED: "staged",
	} {
		t.Run(ref.String(), func(t *testing.T) {
			t.Parallel()
			dir := canonicalRepoDir(t)
			parent := filepath.Join(dir, "nested")
			path := filepath.Join(parent, "deep", "file")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte("committed"), 0o600))
			run(t, dir, "git", "add", ".")
			run(t, dir, "git", "commit", "-m", "nested")
			require.NoError(t, os.WriteFile(path, []byte("staged"), 0o600))
			run(t, dir, "git", "add", ".")
			_, d, _ := setupTestService(t)
			check := func(t *testing.T) {
				t.Helper()
				read := func(path string, offset int64, oid string) *leapmuxv1.ReadGitFileResponse {
					t.Helper()
					w := newTestWriter()
					dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: path, Ref: ref, Offset: offset, Limit: 1, ExpectedBlobOid: oid}, w)
					require.Empty(t, w.errors)
					require.Len(t, w.responses, 1)
					var resp leapmuxv1.ReadGitFileResponse
					require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
					assert.Equal(t, path, resp.GetPath())
					return &resp
				}
				first := read(path, 0, "")
				require.True(t, first.GetExists())
				require.NotEmpty(t, first.GetBlobOid())
				assert.EqualValues(t, len(want), first.GetTotalSize())
				assert.Equal(t, want[:1], string(first.GetContent()))
				assert.Equal(t, want[1:2], string(read(path, 1, first.GetBlobOid()).GetContent()))
				assert.False(t, read(path+".absent", 0, "").GetExists())
				w := newTestWriter()
				dispatch(d, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: path, Ref: ref, ExpectedBlobOid: strings.Repeat("0", len(first.GetBlobOid())), Offset: 1}, w)
				require.Empty(t, w.responses)
				require.Len(t, w.errors, 1)
				assert.EqualValues(t, codes.Aborted, w.errors[0].code)
			}
			require.NoError(t, os.RemoveAll(parent))
			t.Run("missing", check)
			require.NoError(t, os.WriteFile(parent, nil, 0o600))
			t.Run("obstructed", check)
			require.NoError(t, os.Remove(parent))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			t.Run("recreated", check)
		})
	}
}

func TestQueryGitPathInfo_UsesExactLocalBranchUnderRefCollision(t *testing.T) {
	t.Parallel()
	for _, additionalLocalCollision := range []bool{false, true} {
		label := "remote collision"
		if additionalLocalCollision {
			label = "remote and local collisions"
		}
		t.Run(label, func(t *testing.T) {
			dir := canonicalRepoDir(t)
			run(t, dir, "git", "checkout", "-b", "feature/auth")
			head := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			run(t, dir, "git", "update-ref", "refs/remotes/feature/auth", head)
			if additionalLocalCollision {
				run(t, dir, "git", "update-ref", "refs/heads/heads/feature/auth", head)
			}
			run(t, dir, "git", "config", "remote.origin.url", "unused")
			run(t, dir, "git", "config", "remote.elsewhere.url", "unused")
			run(t, dir, "git", "config", "remote.elsewhere.fetch", "+refs/heads/*:refs/remotes/elsewhere/*")
			run(t, dir, "git", "config", "branch.feature/auth.remote", "elsewhere")
			run(t, dir, "git", "config", "branch.feature/auth.merge", "refs/heads/auth")
			run(t, dir, "git", "update-ref", "refs/remotes/elsewhere/auth", head)
			info, err := queryGitPathInfo(t.Context(), dir)
			require.NoError(t, err)
			assert.Equal(t, "feature/auth", info.BranchName)
			assert.Equal(t, head, info.HeadSHA)
			assert.True(t, pathutil.SamePath(dir, info.TopLevel))
			assert.True(t, pathutil.SamePath(dir, info.RepoRoot))
			assert.False(t, info.IsWorktree)
			status, err := pushStatusForPath(t.Context(), dir, info.BranchName)
			require.NoError(t, err)
			assert.True(t, status.UpstreamExists)
			assert.Equal(t, proto.Int32(0), comparisonCount(status.Comparison))
			assert.False(t, status.RemoteMissing)
		})
	}
}

func TestPushBranch_PreservesUpstreamUnderRefCollision(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	remote := t.TempDir()
	initBareRepo(t, remote)
	run(t, dir, "git", "remote", "add", "origin", remote)
	run(t, dir, "git", "remote", "add", "elsewhere", remote)
	run(t, dir, "git", "checkout", "-b", "feature/auth")
	run(t, dir, "git", "push", "-u", "elsewhere", "feature/auth")
	run(t, dir, "git", "update-ref", "refs/remotes/feature/auth", "HEAD")
	require.NoError(t, svc.pushBranch(t.Context(), dir))
	assert.Equal(t, "elsewhere", strings.TrimSpace(run(t, dir, "git", "config", "branch.feature/auth.remote")))
	assert.Equal(t, "refs/heads/feature/auth", strings.TrimSpace(run(t, dir, "git", "config", "branch.feature/auth.merge")))
}

func TestMergedBranchInspectionParity(t *testing.T) {
	t.Parallel()

	checkouts := []struct {
		label    string
		worktree bool
	}{
		{label: "main checkout"},
		{label: "linked worktree", worktree: true},
	}
	merges := []struct {
		label    string
		squash   bool
		unpushed int32
	}{
		{label: "fast-forward"},
		{label: "squash", squash: true, unpushed: 1},
	}
	for _, checkout := range checkouts {
		for _, merge := range merges {
			t.Run(checkout.label+"/"+merge.label, func(t *testing.T) {
				t.Parallel()
				svc, _, _ := setupTestService(t)
				repo := initRepo(t)
				remote := t.TempDir()
				initBareRepo(t, remote)
				run(t, repo, "git", "remote", "add", "origin", remote)
				run(t, repo, "git", "push", "-u", "origin", "main")

				dir := repo
				if checkout.worktree {
					dir = filepath.Join(t.TempDir(), "linked")
					run(t, repo, "git", "worktree", "add", "-b", "feature", dir)
				} else {
					run(t, repo, "git", "checkout", "-b", "feature")
				}
				require.NoError(t, os.WriteFile(filepath.Join(dir, "feature.txt"), []byte("feature\n"), 0o644))
				run(t, dir, "git", "add", "feature.txt")
				run(t, dir, "git", "commit", "-m", "feature")
				run(t, dir, "git", "push", "-u", "origin", "feature")
				createAgentForPath(t, svc, "feature-agent", dir)

				tip := strings.TrimSpace(run(t, remote, "git", "rev-parse", "refs/heads/feature"))
				if merge.squash {
					tip = strings.TrimSpace(run(t, remote, "git", "-c", "user.name=Fixture",
						"-c", "user.email=fixture@example.test", "commit-tree", tip+"^{tree}",
						"-p", "refs/heads/main", "-m", "squashed feature"))
				}
				// Change the bare repository directly so the checkout keeps its
				// old tracking ref until it prunes.
				run(t, remote, "git", "update-ref", "refs/heads/main", tip)
				run(t, remote, "git", "update-ref", "-d", "refs/heads/feature")

				check := func(stage string, missing bool, unpushed *int32) {
					t.Helper()
					deletion, err := svc.inspectBranchDeletion(t.Context(), dir)
					require.NoError(t, err, stage)
					close, err := svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "feature-agent", "user-1")
					require.NoError(t, err, stage)
					require.Equal(t, "feature", deletion.GetBranchName(), stage)
					require.Equal(t, deletion.GetBranchName(), close.GetBranchName(), stage)
					actual := deletion.GetGitState()
					require.NotNil(t, actual, stage)
					require.True(t, proto.Equal(actual, close.GetGitState()), "%s: delete=%v, close=%v", stage, actual, close.GetGitState())
					assert.True(t, actual.GetUpstreamExists(), stage)
					assert.Equal(t, missing, actual.GetRemoteBranchMissing(), stage)
					assert.Equal(t, unpushed, comparisonCount(actual.GetComparison()), stage)
				}

				check("before fetching", false, proto.Int32(0))
				run(t, repo, "git", "fetch", "--no-prune", "origin")
				check("after fetching without pruning", false, proto.Int32(0))
				run(t, repo, "git", "fetch", "--prune", "origin")
				check("after pruning", true, proto.Int32(merge.unpushed))
				run(t, remote, "git", "update-ref", "-d", "refs/heads/main")
				run(t, repo, "git", "fetch", "--prune", "origin")
				check("with no fetched origin refs", true, nil)
			})
		}
	}
}

func TestPushStatusForPath_UsesGitResolvedUpstream(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, remote, upstream string
	}{
		{"custom fetch mapping", "fork", "refs/custom/fork/topic\u00a0review"},
		{"local upstream", ".", "refs/heads/topic"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := initRepo(t)
			base := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			run(t, dir, "git", "commit", "--allow-empty", "-m", "local")
			run(t, dir, "git", "config", "remote.origin.url", "unused")
			run(t, dir, "git", "config", "remote.fork.url", "unused")
			run(t, dir, "git", "config", "remote.fork.fetch", "+refs/heads/*:refs/custom/fork/*")
			run(t, dir, "git", "config", "branch.main.remote", tc.remote)
			targetName := tc.upstream[strings.LastIndex(tc.upstream, "/")+1:]
			run(t, dir, "git", "config", "branch.main.merge", "refs/heads/"+targetName)
			run(t, dir, "git", "update-ref", tc.upstream, base)
			run(t, dir, "git", "update-ref", "refs/remotes/origin/main", "HEAD")

			status, err := pushStatusForPath(t.Context(), dir, "main")
			require.NoError(t, err)
			assert.True(t, status.UpstreamExists)
			assert.False(t, status.RemoteMissing)
			assert.Equal(t, proto.Int32(1), comparisonCount(status.Comparison))

			run(t, dir, "git", "update-ref", "-d", tc.upstream)
			status, err = pushStatusForPath(t.Context(), dir, "main")
			require.NoError(t, err)
			assert.True(t, status.RemoteMissing)
			assert.Equal(t, proto.Int32(0), comparisonCount(status.Comparison))
		})
	}
}

func TestInspectBranchDeletion_DiscardsFailureFromStaleBranchHint(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	for _, remote := range []string{"origin", "fork"} {
		run(t, dir, "git", "config", "remote."+remote+".url", "unused")
		run(t, dir, "git", "config", "remote."+remote+".fetch", "+refs/heads/*:refs/remotes/"+remote+"/*")
	}
	run(t, dir, "git", "config", "branch.main.remote", "fork")
	run(t, dir, "git", "config", "branch.main.merge", "refs/heads/main")
	run(t, dir, "git", "update-ref", "refs/remotes/fork/main", "HEAD")
	run(t, dir, "git", "branch", "stale")
	run(t, dir, "git", "config", "branch.stale.remote", "origin")
	run(t, dir, "git", "config", "branch.stale.merge", "refs/heads/stale")
	head := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
	broken := filepath.Join(dir, ".git", "refs", "remotes", "origin", "stale")
	require.NoError(t, os.MkdirAll(filepath.Dir(broken), 0o755))
	require.NoError(t, os.WriteFile(broken, []byte(strings.Repeat("1", len(head))+"\n"), 0o644))
	// Origin has a healthy comparison ref even though the requested
	// upstream cannot be read. This fails the lookup itself.
	run(t, dir, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	bad, err := pushStatusForPath(t.Context(), dir, "stale")
	assert.ErrorContains(t, err, "upstream")
	assert.False(t, bad.RemoteMissing)
	assert.Nil(t, comparisonCount(bad.Comparison))

	got, err := svc.inspectBranchDeletion(t.Context(), dir)
	require.NoError(t, err)
	require.Equal(t, "main", got.GetBranchName())
	require.Equal(t, proto.Int32(0), comparisonCount(got.GetGitState().GetComparison()))
}

func TestCloseInspection_PreservesPushConfigurationWhenCountFails(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	dir := initRepo(t)
	run(t, dir, "git", "config", "remote.origin.url", "unused")
	run(t, dir, "git", "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	run(t, dir, "git", "config", "branch.main.remote", "origin")
	run(t, dir, "git", "config", "branch.main.merge", "refs/heads/main")
	run(t, dir, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	tree := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD^{tree}"))
	commitFile := filepath.Join(t.TempDir(), "commit")
	rawCommit := "tree " + tree + "\nparent " + strings.Repeat("1", len(tree)) +
		"\nauthor Fixture <fixture@example.test> 1 +0000\ncommitter Fixture <fixture@example.test> 1 +0000\n\nfixture\n"
	require.NoError(t, os.WriteFile(commitFile, []byte(rawCommit), 0o644))
	brokenHead := strings.TrimSpace(run(t, dir, "git", "hash-object", "-t", "commit", "-w", commitFile))
	run(t, dir, "git", "update-ref", "refs/heads/main", brokenHead)
	createAgentForPath(t, svc, "feature-agent", dir)

	close, err := svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "feature-agent", "user-1")
	require.NoError(t, err)
	assert.False(t, close.GetShouldPrompt())
	assert.Contains(t, close.GetErrorHint(), "unpushed commits")
	tabs := []*leapmuxv1.TabIdent{agentTabIdent("feature-agent")}
	bulk := inspectTabsCloseViaRPC(t, dispatcher, tabs)
	require.Len(t, bulk.GetItems(), 1)
	assert.False(t, bulk.GetItems()[0].GetShouldPrompt())
	assert.Empty(t, bulk.GetItems()[0].GetErrorHint(), "the advisory does not refuse closing")
	assert.Contains(t, bulk.GetItems()[0].GetAdvisoryHint(), "could not check for unpushed commits")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("dirty\n"), 0o644))
	close, err = svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "feature-agent", "user-1")
	require.NoError(t, err)
	bulk = inspectTabsCloseViaRPC(t, dispatcher, tabs)
	require.Len(t, bulk.GetItems(), 1)
	assert.True(t, close.GetShouldPrompt())
	assert.True(t, bulk.GetItems()[0].GetShouldPrompt())
	assert.Empty(t, close.GetErrorHint())
	deletion, err := svc.inspectBranchDeletion(t.Context(), dir)
	require.NoError(t, err)
	for _, state := range []*leapmuxv1.BranchGitState{close.GetGitState(), bulk.GetItems()[0].GetGitState(), deletion.GetGitState()} {
		require.NotNil(t, state)
		assert.True(t, state.GetHasUncommittedChanges())
		assert.True(t, state.GetOriginExists())
		assert.True(t, state.GetUpstreamExists())
		assert.True(t, state.GetCanPush())
		assert.False(t, state.GetRemoteBranchMissing())
		assert.Nil(t, comparisonCount(state.GetComparison()))
		assert.Equal(t, leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_UPSTREAM, state.GetComparison().GetBasis())
		assert.Equal(t, leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_HISTORY, state.GetComparison().GetUnavailable())
	}
}

func comparisonCount(comparison *leapmuxv1.GitCommitComparison) *int32 {
	if count, ok := comparison.GetResult().(*leapmuxv1.GitCommitComparison_AheadCount); ok {
		return &count.AheadCount
	}
	return nil
}

func TestBranchInspectionReportsConfiguredPublicationDestination(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	remote := t.TempDir()
	initBareRepo(t, remote)
	run(t, dir, "git", "remote", "add", "origin", remote)
	run(t, dir, "git", "push", "origin", "HEAD:refs/heads/review")
	run(t, dir, "git", "checkout", "-b", "feature")
	run(t, dir, "git", "branch", "--set-upstream-to=origin/review")
	run(t, dir, "git", "config", "--add", "remote.origin.push", "refs/heads/feature:refs/heads/published")

	before, err := svc.inspectBranchDeletion(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, "refs/heads/published", before.GetGitState().GetPublication().GetDestinationRef())
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_NOT_FETCHED, before.GetGitState().GetPublication().GetState())
	assert.Equal(t, proto.Int32(0), comparisonCount(before.GetGitState().GetComparison()))
	require.NoError(t, svc.pushBranch(t.Context(), dir))
	assert.Equal(t, run(t, dir, "git", "rev-parse", "HEAD"), run(t, remote, "git", "rev-parse", "refs/heads/published"))

	after, err := svc.inspectBranchDeletion(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, "refs/heads/published", after.GetGitState().GetPublication().GetDestinationRef())
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_UP_TO_DATE, after.GetGitState().GetPublication().GetState())
}

func TestPublicationUsesNativePushDestinationAndConfiguredFetchMapping(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	remote := t.TempDir()
	initBareRepo(t, remote)
	run(t, dir, "git", "remote", "add", "origin", remote)
	run(t, dir, "git", "config", "remote.origin.fetch", "+refs/heads/*:refs/snapshots/origin/*")
	run(t, dir, "git", "push", "origin", "HEAD:refs/heads/review")
	run(t, dir, "git", "checkout", "-b", "feature")
	run(t, dir, "git", "config", "branch.feature.remote", "origin")
	run(t, dir, "git", "config", "branch.feature.merge", "refs/heads/review")
	run(t, dir, "git", "config", "push.default", "upstream")

	publication := inspectGitPublication(t.Context(), dir, "feature")
	assert.Equal(t, "refs/heads/review", publication.GetDestinationRef())
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_UP_TO_DATE, publication.GetState())

	run(t, dir, "git", "config", "remote.origin.push", "+refs/heads/*:refs/heads/publish-*")
	publication = inspectGitPublication(t.Context(), dir, "feature")
	assert.Equal(t, "refs/heads/publish-feature", publication.GetDestinationRef())
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_NOT_FETCHED, publication.GetState())
	require.NoError(t, svc.pushBranch(t.Context(), dir))
	assert.Equal(t, run(t, dir, "git", "rev-parse", "HEAD"), run(t, remote, "git", "rev-parse", "refs/heads/publish-feature"))

	run(t, dir, "git", "commit", "--allow-empty", "-m", "local work")
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_DIFFERENT, inspectGitPublication(t.Context(), dir, "feature").GetState())
	run(t, dir, "git", "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "different.git"))
	publication = inspectGitPublication(t.Context(), dir, "feature")
	assert.Equal(t, "refs/heads/publish-feature", publication.GetDestinationRef())
	assert.Equal(t, leapmuxv1.GitPublicationState_GIT_PUBLICATION_STATE_UNAVAILABLE, publication.GetState())
}

func TestUnpushedAgainstOrigin_UsesTipsObservedBeforePrune(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	dir := initRepo(t)
	run(t, dir, "git", "config", "remote.origin.url", "unused")
	run(t, dir, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
	run(t, dir, "git", "commit", "--allow-empty", "-m", "local")
	t.Setenv("LEAPMUX_TEST_ORIGINAL_GIT_PATH", os.Getenv("PATH"))
	putGitLauncherOnPath(t, `#!/bin/sh
export PATH="$LEAPMUX_TEST_ORIGINAL_GIT_PATH"
case " $* " in
  *" for-each-ref "*" refs/remotes/origin/ "*)
    captured=$("$REAL_GIT" "$@") || exit $?
    if [ -n "$captured" ]; then
      "$REAL_GIT" update-ref -d refs/remotes/origin/main || exit $?
      printf '%s\n' "$captured"
    fi
    ;;
  *) exec "$REAL_GIT" "$@" ;;
esac
`)
	// The launcher deletes the observed ref before the comparison starts.
	t.Chdir(dir)
	status, err := pushStatusForPath(t.Context(), dir, "main")
	require.NoError(t, err)
	assert.Equal(t, proto.Int32(1), comparisonCount(status.Comparison))
	again, err := pushStatusForPath(t.Context(), dir, "main")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_FETCHED_ORIGIN_REFS, again.Comparison.GetUnavailable())
}

func TestPushBranch_DoesNotRequireCommitComparison(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The Git launcher is a POSIX script")
	}
	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	remote := t.TempDir()
	initBareRepo(t, remote)
	run(t, dir, "git", "remote", "add", "origin", remote)
	run(t, dir, "git", "push", "-u", "origin", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("dirty\n"), 0o644))
	t.Setenv("LEAPMUX_TEST_ORIGINAL_GIT_PATH", os.Getenv("PATH"))
	putGitLauncherOnPath(t, `#!/bin/sh
export PATH="$LEAPMUX_TEST_ORIGINAL_GIT_PATH"
case " $* " in
  *" rev-list --count "*) echo "comparison unavailable" >&2; exit 23 ;;
  *) exec "$REAL_GIT" "$@" ;;
esac
`)
	require.NoError(t, svc.pushBranch(t.Context(), dir))
	assert.Equal(t, run(t, dir, "git", "rev-parse", "HEAD"), run(t, remote, "git", "rev-parse", "refs/heads/main"))
}

func TestDetachedGitInspection_DisplaysCommitWithoutOfferingPush(t *testing.T) {
	t.Parallel()
	for _, worktree := range []bool{false, true} {
		label := "main checkout"
		if worktree {
			label = "linked worktree"
		}
		t.Run(label, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			remote := t.TempDir()
			initBareRepo(t, remote)
			run(t, repo, "git", "remote", "add", "origin", remote)
			run(t, repo, "git", "push", "-u", "origin", "main")
			dir := repo
			if worktree {
				dir = filepath.Join(t.TempDir(), "linked")
				run(t, repo, "git", "worktree", "add", "-b", "local-work", dir)
			}
			run(t, dir, "git", "commit", "--allow-empty", "-m", "local only")
			fullSHA := strings.TrimSpace(run(t, dir, "git", "rev-parse", "HEAD"))
			run(t, dir, "git", "checkout", "--detach", "HEAD")
			brResp, err := svc.inspectBranchDeletion(t.Context(), dir)
			require.NoError(t, err)
			assert.Empty(t, brResp.GetBranchName())
			assert.Equal(t, fullSHA, brResp.GetDetachedHeadCommit())
			require.NotNil(t, brResp.GetGitState())
			assert.Equal(t, int32(1), brResp.GetGitState().GetComparison().GetAheadCount())
			assert.False(t, brResp.GetGitState().GetCanPush())
			createAgentForPath(t, svc, "detached-agent", dir)
			resp, err := svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "detached-agent", "user-1")
			require.NoError(t, err)
			assert.Equal(t, fullSHA[:7], resp.GetBranchName())
			require.NotNil(t, resp.GetGitState())
			assert.Equal(t, int32(1), resp.GetGitState().GetComparison().GetAheadCount())
			assert.False(t, resp.GetGitState().GetCanPush())
			if !worktree {
				createAgentForPath(t, svc, "detached-sibling", dir)
				resp, err = svc.inspectLastTabClose(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, "detached-agent", "user-1")
				require.NoError(t, err)
				assert.False(t, resp.GetShouldPrompt())
				assert.Nil(t, resp.GetGitState())
			}
		})
	}
}

func TestPushBranch_RefusesDetachedHEADBeforeChangingFilesOrRefs(t *testing.T) {
	t.Parallel()
	for _, dirty := range []bool{false, true} {
		label := "clean"
		if dirty {
			label = "dirty"
		}
		t.Run(label, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			dir := initRepo(t)
			remote := t.TempDir()
			initBareRepo(t, remote)
			run(t, dir, "git", "remote", "add", "origin", remote)
			run(t, dir, "git", "push", "-u", "origin", "main")
			run(t, dir, "git", "checkout", "--detach", "HEAD")
			if dirty {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("keep dirty\n"), 0600))
			}
			head := run(t, dir, "git", "rev-parse", "HEAD")
			status := run(t, dir, "git", "status", "--porcelain")
			refs := run(t, remote, "git", "show-ref")
			err := svc.pushBranch(t.Context(), dir)
			require.ErrorContains(t, err, "detached HEAD")
			assert.Equal(t, head, run(t, dir, "git", "rev-parse", "HEAD"))
			assert.Equal(t, status, run(t, dir, "git", "status", "--porcelain"))
			assert.Equal(t, refs, run(t, remote, "git", "show-ref"))
		})
	}
}

func TestPushBranch_AllowsAttachedHexadecimalBranch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	remote := t.TempDir()
	initBareRepo(t, remote)
	run(t, dir, "git", "remote", "add", "origin", remote)
	run(t, dir, "git", "checkout", "-b", "abcdef0")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "new.txt"), []byte("content\n"), 0600))
	require.NoError(t, svc.pushBranch(t.Context(), dir))
	assert.Equal(t, run(t, dir, "git", "rev-parse", "HEAD"), run(t, remote, "git", "rev-parse", "refs/heads/abcdef0"))
}

type fileInfoWithModTime struct {
	os.FileInfo
	timestamp time.Time
}

func (f fileInfoWithModTime) ModTime() time.Time { return f.timestamp }

func TestAnnotateFileStats_PreservesOrderedInstantsWithinOneSecond(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "base")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	base, err := os.Stat(path)
	require.NoError(t, err)
	files := []*leapmuxv1.GitFileStatusEntry{{Path: "first"}, {Path: "second"}}
	first := time.Date(2026, time.January, 2, 15, 4, 5, 125000000, time.UTC)
	second := time.Date(2026, time.January, 2, 15, 4, 5, 875000000, time.UTC)
	annotateFileStatsWithTimeout(dir, files, 30*time.Second, func(path string) (os.FileInfo, error) {
		timestamp := first
		if filepath.Base(path) == "second" {
			timestamp = second
		}
		return fileInfoWithModTime{FileInfo: base, timestamp: timestamp}, nil
	})
	assert.Equal(t, "2026-01-02T15:04:05.125000000Z", files[0].GetModTime())
	assert.Equal(t, "2026-01-02T15:04:05.875000000Z", files[1].GetModTime())
	assert.Less(t, files[0].GetModTime(), files[1].GetModTime())
}

func TestQueryGitPathInfo_UnbornBranchKeepsExactSymrefUnderCollision(t *testing.T) {
	t.Parallel()
	dir := testutil.NewEmptyGitRepo(t)
	donor := initRepo(t)
	run(t, dir, "git", "fetch", donor, "HEAD:refs/remotes/feature/auth")
	run(t, dir, "git", "symbolic-ref", "HEAD", "refs/heads/feature/auth")
	info, err := queryGitPathInfo(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, "feature/auth", info.BranchName)
	assert.Empty(t, info.HeadSHA)
	assert.False(t, info.IsWorktree)
}

func TestLoadGitContextForDirPreservesContextFailure(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	dir := initRepo(t)
	for _, expired := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		want := context.Canceled
		if expired {
			cancel()
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Hour))
			want = context.DeadlineExceeded
		}
		cancel()
		info, err := svc.loadGitContextForDir(ctx, dir)
		assert.Nil(t, info)
		assert.ErrorIs(t, err, want)
	}
	info, err := svc.loadGitContextForDir(t.Context(), t.TempDir())
	assert.Nil(t, info)
	assert.ErrorIs(t, err, errNotGitRepo)
	assert.EqualError(t, err, "tab is not in a git repository")
}
