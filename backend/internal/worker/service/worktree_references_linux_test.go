package service

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestWorktreeContainmentRejectsAnExternalBindMountAndMatchesItsOwnAliases(t *testing.T) {
	t.Parallel()
	if !inPrivateTestMountNamespace(t) {
		return
	}
	top := t.TempDir()
	alias := t.TempDir()
	external := t.TempDir()
	mountPoint := filepath.Join(top, "nested-mount")
	require.NoError(t, os.Mkdir(mountPoint, 0o700))
	bindTestDirectory(t, top, alias)
	matched, err := observeWorktreeContainment(t.Context(), top, []string{alias}, nil)
	require.NoError(t, err)
	require.Error(t, matched.blocked)
	require.True(t, matched.matched[alias])

	bindTestDirectory(t, external, mountPoint)
	observation, err := observeWorktreeContainment(t.Context(), top, nil, []string{})
	require.NoError(t, err)
	require.ErrorContains(t, observation.blocked, "filesystem boundary")
}

func TestContainmentExternalAliasUsers(t *testing.T) {
	t.Parallel()
	if !inPrivateTestMountNamespace(t) {
		return
	}
	for _, route := range []string{"close", "cancel", "automatic", "direct", "reviewed"} {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			svc, d, _ := setupTestService(t)
			repo := initRepo(t)
			wt := createWorktreeForTest(t, svc, repo, "topic")
			dir := wt.WorkingDir
			source := filepath.Join(dir, "sub")
			require.NoError(t, os.Mkdir(source, 0700))
			alias := t.TempDir()
			bindTestDirectory(t, source, alias)
			createAgentForPath(t, svc, "observer", repo)
			extra, err := json.Marshal([]string{alias})
			require.NoError(t, err)
			_, err = svc.Queries.SetAgentDirectories(t.Context(), db.SetAgentDirectoriesParams{ID: "observer", AdditionalDirs: string(extra)})
			require.NoError(t, err)
			switch route {
			case "close":
				closeOuterCheckout(t, svc, dir, worktreeCloseChoice{Action: pb.WorktreeAction_WORKTREE_ACTION_REMOVE, ForceWorktreeRemoval: true})
			case "cancel":
				_, err = svc.runCreationCancellation(t.Context(), savedPayloadCancellation(t, svc, dir))
				require.NoError(t, err)
			case "automatic":
				svc.rollbackGitMode(wt)
			case "direct":
				require.NotEmpty(t, dispatchRemoveGitWorktree(d, &pb.RemoveGitWorktreeRequest{Path: dir, Force: true}).errors)
			case "reviewed":
				info, err := queryGitPathInfo(t.Context(), dir)
				require.NoError(t, err)
				token := storeWorktreeRemovalTestSelection(t, svc, svc.RegisteredBy(), info)
				result := svc.removeReviewedWorktree(t.Context(), browserUserCaller(), &pb.RemoveReviewedWorktreeRequest{Path: dir, RemovalSelectionId: token, Force: true}, dir)
				require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
			}
			require.DirExists(t, source)
			require.True(t, localBranchExists(t, repo, "topic"))
		})
	}
}

// Mount only inside the child after making its propagation private.
func inPrivateTestMountNamespace(t *testing.T) bool {
	t.Helper()
	const childEnv = "LEAPMUX_TEST_MOUNT_CHILD"
	if os.Getenv(childEnv) == t.Name() {
		err := unix.Mount("", "/", "", unix.MS_PRIVATE|unix.MS_REC, "")
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			t.Skip("cannot make mount propagation private")
		}
		require.NoError(t, err)
		return true
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: unix.CLONE_NEWNS}
	cmd.Env = append(os.Environ(), childEnv+"="+t.Name())
	out, err := cmd.CombinedOutput()
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("cannot create a private mount namespace")
	}
	require.NoError(t, err, string(out))
	if strings.Contains(string(out), "--- SKIP: "+t.Name()+" ") {
		t.Skip(string(out))
	}
	t.Log(string(out))
	return false
}

func bindTestDirectory(t *testing.T, source, target string) {
	t.Helper()
	err := unix.Mount(source, target, "", unix.MS_BIND, "")
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("the test process cannot create bind mounts")
	}
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, unix.Unmount(target, unix.MNT_DETACH)) })
}
