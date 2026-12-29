//go:build unix

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func installGitFailureProgram(t *testing.T, mode string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	directory := t.TempDir()
	program := filepath.Join(directory, "git")
	gate := filepath.Join(directory, "gate.fifo")
	if mode == "snapshot" {
		require.NoError(t, syscall.Mkfifo(gate, 0o600))
		t.Setenv("LEAPMUX_TEST_GIT_GATE", gate)
	}
	testutil.WriteExecutable(t, program, `#!/bin/sh
case "$LEAPMUX_TEST_GIT_FAILURE" in
unsupported)
 case " $* " in *" show-ref --exists "*) exit 129 ;; esac ;;
reoccupied)
 case " $* " in *" worktree list --porcelain -z "*) mkdir "$LEAPMUX_TEST_WORKTREE" || exit 1 ;; esac ;;
inventory|truncated)
 case " $* " in
 *" worktree list --porcelain -z "*)
 if [ "$LEAPMUX_TEST_GIT_FAILURE" = truncated ]; then printf 'worktree /path\000HEAD abc\000'; exit 0; fi
 exit 128 ;;
 esac ;;
removed|refused|swapped|observed)
 case " $* " in
 *" show-ref --verify --hash -- refs/heads/topic "*)
 if [ "$LEAPMUX_TEST_GIT_FAILURE" = observed ] && [ ! -d "$LEAPMUX_TEST_WORKTREE" ]; then
 mv "$LEAPMUX_TEST_REPO" "$LEAPMUX_TEST_REPO.old" && mv "$LEAPMUX_TEST_COPY" "$LEAPMUX_TEST_REPO" || exit 1
 fi ;;
 *" worktree remove "*)
 if [ "$LEAPMUX_TEST_GIT_FAILURE" != refused ]; then
 PATH="$LEAPMUX_TEST_REAL_GIT_PATH" "$LEAPMUX_TEST_NATIVE_GIT" "$@" || exit 1
 fi
 if [ "$LEAPMUX_TEST_GIT_FAILURE" = swapped ]; then
 mv "$LEAPMUX_TEST_REPO" "$LEAPMUX_TEST_REPO.old" && mv "$LEAPMUX_TEST_COPY" "$LEAPMUX_TEST_REPO" || exit 1
 fi
 printf 'removal failed\n' >&2
 exit 1 ;;
 esac ;;

config)
    case " $* " in
        *" config -z --get-regexp "*) printf 'config read refused\n' >&2; exit 1 ;;
    esac ;;
symref)
    case " $* " in
        *" symbolic-ref --quiet HEAD "*) printf 'symbolic-ref read refused\n' >&2; exit 128 ;;
    esac ;;
snapshot)
    case " $* " in
        *" for-each-ref "*) printf 'branch list refused\n' >&2; printf 'done\n' > "$LEAPMUX_TEST_GIT_GATE"; exit 1 ;;
        *" status --porcelain"*) read -r _ < "$LEAPMUX_TEST_GIT_GATE"; printf 'status refused\n' >&2; exit 1 ;;
    esac ;;
esac
PATH="$LEAPMUX_TEST_REAL_GIT_PATH" exec "$LEAPMUX_TEST_NATIVE_GIT" "$@"
`)
	t.Setenv("LEAPMUX_TEST_NATIVE_GIT", realGit)
	t.Setenv("LEAPMUX_TEST_REAL_GIT_PATH", os.Getenv("PATH"))
	t.Setenv("LEAPMUX_TEST_GIT_FAILURE", mode)
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCheckoutRefusesConfigOnlyFailure(t *testing.T) {
	repo := initRepo(t)
	run(t, repo, "git", "branch", "feature")
	run(t, repo, "git", "update-ref", "refs/remotes/upstream/feature", "HEAD")
	run(t, repo, "git", "config", "branch.feature.remote", "origin")
	before := strings.TrimSpace(run(t, repo, "git", "symbolic-ref", "HEAD"))
	installGitFailureProgram(t, "config")
	err := checkoutBranchInDir(t.Context(), repo, "upstream/feature")
	require.ErrorContains(t, err, "config read refused")
	assert.Equal(t, before, strings.TrimSpace(run(t, repo, "git", "symbolic-ref", "HEAD")))
	_, err = pushStatusForPath(t.Context(), repo, "main")
	require.ErrorContains(t, err, "config read refused")
}

func TestUnbornSymbolicRefFailureIsNotSuccess(t *testing.T) {
	repo := testutil.NewEmptyGitRepo(t)
	installGitFailureProgram(t, "symref")
	info, err := queryGitPathInfo(t.Context(), repo)
	require.ErrorContains(t, err, "symbolic-ref read refused")
	assert.Nil(t, info)
	assert.NotErrorIs(t, err, errNotGitRepo)
}

// A reviewed deletion of a primary checkout reads the snapshot and the branch
// list at once. When both fail, the snapshot's failure identifies the cause. The
// list fails first here, so the probe that ends first must not decide.
func TestReviewedPrimaryDeletionKeepsTheSnapshotErrorBeforeTheBranchList(t *testing.T) {
	repo := initRepo(t)
	installGitFailureProgram(t, "snapshot")
	svc, _, _ := setupTestService(t)
	_, err := svc.inspectReviewedBranchDeletion(t.Context(), channel.LocalAgentCaller(svc.RegisteredBy()), repo, nil)
	require.ErrorContains(t, err, "status refused")
	assert.NotContains(t, err.Error(), "branch list refused")
}

func TestBlobLookupKeepsWhitespaceRootAndSymlink(t *testing.T) {
	t.Parallel()
	original := initRepo(t)
	repo := filepath.Join(t.TempDir(), "repository ")
	require.NoError(t, os.Rename(original, repo))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked"), []byte("head\n"), 0o600))
	require.NoError(t, os.Symlink("tracked", filepath.Join(repo, "link")))
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "tracked symlink")
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(repo, alias))
	// The requested alias has no trailing whitespace. The discovered root does.
	for _, ref := range []leapmuxv1.GitFileRef{leapmuxv1.GitFileRef_GIT_FILE_REF_HEAD, leapmuxv1.GitFileRef_GIT_FILE_REF_STAGED} {
		_, dispatcher, writer := setupTestService(t)
		dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceReadGitFileProcedure, &leapmuxv1.ReadGitFileRequest{Path: filepath.Join(alias, "link"), Ref: ref}, writer)
		require.Empty(t, writer.errors)
		require.Len(t, writer.responses, 1)
		var response leapmuxv1.ReadGitFileResponse
		require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
		require.True(t, response.Exists)
		assert.Equal(t, "tracked", string(response.Content))
	}
}

func TestRemoveGitWorktreeAfterFailure(t *testing.T) {
	for _, mode := range []string{"removed", "refused", "swapped", "observed"} {
		t.Run(mode, func(t *testing.T) {
			svc, d, _ := setupTestService(t)
			repo := initRepo(t)
			run(t, repo, "git", "config", "branch.topic.description", "independent")
			wt := createWorktreeForTest(t, svc, repo, "topic")
			tip := headCommitOf(t, repo)
			if mode == "swapped" || mode == "observed" {
				t.Setenv("LEAPMUX_TEST_WORKTREE", wt.WorkingDir)
				other := filepath.Join(t.TempDir(), "copy")
				run(t, repo, "git", "clone", "--no-local", repo, other)
				testutil.PinGitTestConfig(t, other)
				run(t, other, "git", "branch", "topic")
				run(t, other, "git", "config", "branch.topic.description", "independent")
				t.Setenv("LEAPMUX_TEST_REPO", repo)
				t.Setenv("LEAPMUX_TEST_COPY", other)
			}
			installGitFailureProgram(t, mode)
			w := dispatchRemoveGitWorktree(d, &leapmuxv1.RemoveGitWorktreeRequest{Path: wt.WorkingDir})
			if mode == "removed" || mode == "observed" {
				require.NoDirExists(t, wt.WorkingDir)
				result := removedWorktreeResponse(t, w)
				assertReplacementBranch(t, repo, tip, result.GetBranchCleanup())
				if mode == "observed" {
					assert.Contains(t, result.GetBranchCleanup().GetKeptReason(), "repository changed")
					require.NoDirExists(t, os.Getenv("LEAPMUX_TEST_COPY"))
				} else {
					assert.Contains(t, result.GetBranchCleanup().GetKeptReason(), "did not confirm")
				}
			} else {
				require.Len(t, w.errors, 1)
				assert.Contains(t, w.errors[0].message, "removal failed")
				if mode == "refused" {
					require.DirExists(t, wt.WorkingDir)
				}
				assert.True(t, localBranchExists(t, repo, "topic"))
			}
			_, err := svc.Queries.GetWorktreeByPath(t.Context(), wt.WorkingDir)
			require.NoError(t, err)
		})
	}
}

func TestContainmentInventoryFailure(t *testing.T) {
	for _, mode := range []string{"inventory", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			svc, _, _ := setupTestService(t)
			repo := initRepo(t)
			dir := addLinkedWorktree(t, repo, "topic")
			ctx := t.Context()
			info, err := queryGitPathInfo(ctx, dir)
			require.NoError(t, err)
			token := storeWorktreeRemovalTestSelection(t, svc, svc.RegisteredBy(), info)
			installGitFailureProgram(t, mode)
			_, err = queryGitPathInfo(ctx, dir)
			require.NoError(t, err)
			_, err = svc.observeReviewedCheckout(ctx, dir, nil, nil)
			assert.Error(t, err)
			review, err := svc.inspectReviewedBranchDeletion(ctx, channel.LocalAgentCaller(svc.RegisteredBy()), dir, nil)
			require.NoError(t, err)
			require.Empty(t, review.GetRemovalSelectionId())
			require.NotEmpty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
			result := svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.RemoveReviewedWorktreeRequest{Path: dir, RemovalSelectionId: token, Force: true}, dir)
			assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome(), result)
			assert.DirExists(t, dir)
			assert.True(t, localBranchExists(t, repo, "topic"))
		})
	}
}

func TestResumedCancellationUnsupportedRefLookup(t *testing.T) {
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	wt := createWorktreeForTest(t, svc, repo, "topic")
	row := savedPayloadCancellation(t, svc, wt.WorkingDir)
	ctx := t.Context()
	_, err := svc.DB.ExecContext(ctx, `CREATE TRIGGER interrupt BEFORE UPDATE OF deleted_at ON worktrees BEGIN SELECT RAISE(ABORT, 'interrupted'); END`)
	require.NoError(t, err)
	_, err = svc.runCreationCancellation(ctx, row)
	require.ErrorContains(t, err, "interrupted")
	require.NoDirExists(t, wt.WorkingDir)
	_, err = svc.DB.ExecContext(ctx, "DROP TRIGGER interrupt")
	require.NoError(t, err)
	installGitFailureProgram(t, "unsupported")
	result, err := svc.runCreationCancellation(ctx, row)
	require.NoError(t, err)
	require.Equal(t, "topic", result.GetBranchCleanup().GetBranchName())
	require.Contains(t, result.GetBranchCleanup().GetKeptReason(), "could not confirm")
	require.Empty(t, result.GetBranchCleanup().GetDeletedCommit())
}

func TestWorktreeAbsenceAfterInventory(t *testing.T) {
	svc, wt, _, _ := nativeRemovalFixture(t)
	svc.GitRepos.Stop()
	run(t, wt.RepoRoot, "git", "worktree", "remove", wt.WorktreePath)
	common, err := openRemovalCommon(wt.RepoGitDir)
	require.NoError(t, err)
	defer func() { _ = common.Close() }()
	t.Setenv("LEAPMUX_TEST_WORKTREE", wt.WorktreePath)
	installGitFailureProgram(t, "reoccupied")
	require.False(t, svc.confirmWorktreeAbsent(t.Context(), wt, common))
	require.DirExists(t, wt.WorktreePath)
}
