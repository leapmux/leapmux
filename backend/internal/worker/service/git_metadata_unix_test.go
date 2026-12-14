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
