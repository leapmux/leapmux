package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
)

func TestMountPathsKeepNamespaceMountsLocal(t *testing.T) {
	t.Parallel()
	const root = "1 2 3:4 / / rw - ext4 /dev/root rw\n"
	const namespace = "2 1 0:4 net:[4026532599] /run/docker/netns/test rw shared:8 - nsfs nsfs rw\n"
	paths, err := parseMountPaths(root + namespace)
	require.NoError(t, err)
	mounts, err := paths.observation("/checkout")
	require.NoError(t, err)
	require.NoError(t, mounts.checkTree("/checkout"))
	require.ErrorIs(t, mounts.checkTree("/run/docker"), errCheckoutBoundary)
	require.ErrorIs(t, mounts.checkDirectory("/run/docker/netns/test", nil), errCheckoutBoundary)
	_, _, err = paths.mountRelativePath("/run/docker/netns/test")
	require.ErrorIs(t, err, errCheckoutBoundary)
	_, err = parseMountPaths(root + strings.Replace(namespace, "/run/docker", "relative", 1))
	require.ErrorIs(t, err, errCheckoutBoundary)
}

func TestMountPaths(t *testing.T) {
	t.Parallel()
	const data = "1 2 3:4 / / rw - fs a rw\n2 1 1:1 /repo /other rw - fs b rw\n3 1 4:2 /repo/sub /nested rw - fs c rw\n4 1 8:7 /else /repo/mounted rw - fs d rw\n5 1 5:4 /with\\040spaces /back\\134slash rw - fs e rw\n"
	paths, err := parseMountPaths(data)
	require.NoError(t, err)
	for _, field := range []string{"1 ", "2 ", "3:", "4 "} {
		varied, err := parseMountPaths(strings.Replace(data, field, "999"+field, 1))
		require.NoError(t, err)
		require.Equal(t, paths, varied)
	}
	m, err := paths.observation("/repo")
	require.NoError(t, err)
	for path, want := range map[string]bool{"/other": true, "/nested/child": true, "/repo2": false, "/repo/mounted": false} {
		possible, err := m.mayContainAlias("/repo", path)
		require.NoError(t, err)
		require.Equal(t, want, possible)
	}
	point, path, err := paths.mountRelativePath("/back\\slash/sub")
	require.NoError(t, err)
	require.Equal(t, "/back\\slash", point)
	require.Equal(t, "/with spaces/sub", path)
	escaped, err := parseMountPaths(data + "6 1 1:9 /a\\011b /c\\012d rw - fs f rw\n")
	require.NoError(t, err)
	point, path, err = escaped.mountRelativePath("/c\nd/leaf")
	require.NoError(t, err)
	require.Equal(t, "/c\nd", point)
	require.Equal(t, "/a\tb/leaf", path)
	for _, invalid := range []string{"relative", "/unclean/../path", "/short\\04", "/trailing\\"} {
		_, err := parseMountPaths(data + "6 1 1:9 / " + invalid + " rw - fs f rw\n")
		require.ErrorIs(t, err, errCheckoutBoundary, "%q", invalid)
	}
	require.Error(t, m.checkDirectory("/repo/mounted", nil))
	for _, invalid := range []string{"", "broken", "1 2 3 / /a rw - fs a rw", data + "1 2 3 / / rw - fs a rw", data + "1 2 3 / /bad\\000 rw - fs a rw"} {
		_, err := parseMountPaths(invalid)
		require.Error(t, err)
	}
	stacked, err := parseMountPaths(data + "6 2 7:9 /covered /other/child rw - fs f rw\n7 1 2:4 /visible /other rw - fs g rw\n")
	require.NoError(t, err)
	for _, route := range []string{"/other/dir", "/other/child", "/other/child/leaf"} {
		_, _, err = stacked.mountRelativePath(route)
		require.ErrorIs(t, err, errCheckoutBoundary, "%s", route)
	}
	top, alias := t.TempDir(), t.TempDir()
	file := filepath.Join(top, "file")
	require.NoError(t, os.WriteFile(file, nil, 0600))
	synthetic, err := parseMountPaths(fmt.Sprintf("1 2 3:4 / / rw - fs a rw\n2 1 3:4 / %s rw - fs b rw\n3 1 7:9 / %s rw - fs c rw\n4 1 1:9 / %s rw - fs d rw", top, alias, file))
	require.NoError(t, err)
	mounts, err := synthetic.observation(top)
	require.NoError(t, err)
	observed, err := mounts.observe(t.Context(), top, []string{alias}, nil)
	require.NoError(t, err)
	require.True(t, observed.matched[alias])
	require.False(t, observed.confirms(alias))
	require.Error(t, observed.blocked)
	observed, err = mounts.observe(t.Context(), top, nil, []string{})
	require.NoError(t, err)
	require.Error(t, observed.blocked)
	primary, err := captureLaunchDirectory(top)
	require.NoError(t, err)
	_, err = validateAdditionalDirs(primary, []string{alias})
	require.NoError(t, err)
}

func TestWorktreeLifecycleRechecksMountAfterLocking(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"creation", "removal"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			first := true
			var lifecycle WorktreeLifecycle
			lifecycle.mounts = func(path string) (checkoutMounts, error) {
				root := "/current"
				if first {
					first = false
					root = "/previous"
				}
				return mountPaths{path: {point: path, root: root}}.observation(path)
			}
			acquire := func() func() {
				if operation == "creation" {
					return lifecycle.beginCreation(top)
				}
				return lifecycle.remove(top)
			}
			release := acquire()
			require.NotContains(t, lifecycle.locks, "mount:/previous")
			current := lifecycle.locks["mount:/current"]
			require.NotNil(t, current)
			require.False(t, current.mu.TryLock())
			if operation == "creation" {
				require.True(t, current.mu.TryRLock())
				current.mu.RUnlock()
			} else {
				require.False(t, current.mu.TryRLock())
			}
			release()
			require.Empty(t, lifecycle.locks)
		})
	}
}

func TestMountPathsBlockActionsOnCoincidentRoots(t *testing.T) {
	t.Parallel()
	for _, user := range []string{"tab", "shell"} {
		t.Run(user, func(t *testing.T) {
			t.Parallel()
			svc, wt, info, _ := nativeRemovalFixture(t)
			alias := t.TempDir()
			paths := mountPaths{"/": {point: "/", root: "/"}, wt.WorktreePath: {point: wt.WorktreePath, root: "/same"}, alias: {point: alias, root: "/same"}}
			svc.worktreeLifecycle.mounts = paths.observation
			token := storeWorktreeRemovalTestSelection(t, svc, svc.RegisteredBy(), info)
			if user == "tab" {
				createAgentForPath(t, svc, "other", alias)
				inspection, err := svc.inspectWorktreeLiveTabs(t.Context(), svc.RegisteredBy(), wt.WorktreePath)
				require.Error(t, err)
				require.Nil(t, inspection)
			} else {
				registerQuakeShell(t, svc, "other", alias)
			}
			result := svc.removeReviewedWorktree(t.Context(), browserUserCaller(), &pb.RemoveReviewedWorktreeRequest{Path: wt.WorktreePath, RemovalSelectionId: token, Force: true}, wt.WorktreePath)
			require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
			if user == "shell" {
				require.True(t, svc.QuakeTerminals.Has("other"))
			} else {
				row, err := svc.Queries.GetAgentByID(t.Context(), "other")
				require.NoError(t, err)
				require.False(t, row.ClosedAt.Valid)
			}
			require.DirExists(t, wt.WorktreePath)
			require.True(t, localBranchExists(t, wt.RepoRoot, wt.BranchName))
		})
	}
}

func TestMountWalkRejectsRootAndLateMount(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%t", late), func(t *testing.T) {
			t.Parallel()
			top := t.TempDir()
			path := top
			if late {
				path = filepath.Join(top, "nested")
				require.NoError(t, os.Mkdir(path, 0700))
			}
			reads := 0
			read := func(root string) (checkoutMounts, error) {
				reads++
				paths := mountPaths{"/": {point: "/", root: "/"}}
				if !late || reads > 1 {
					paths[path] = mountPath{point: path, root: "/other"}
				}
				return paths.observation(root)
			}
			observation, err := observeWithMounts(t.Context(), top, nil, []string{}, read)
			require.NoError(t, err)
			require.ErrorIs(t, observation.blocked, errCheckoutBoundary)
		})
	}
}
