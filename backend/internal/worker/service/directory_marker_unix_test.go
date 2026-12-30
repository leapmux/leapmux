//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
)

func TestScratchUnixDirectoryHandoff(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	var replacement string
	hooks := &markerHooks{before: func(operation, path string) error {
		if operation == "handoff child" && filepath.Base(path) == scratchMetadataDir {
			replacement = path
			require.NoError(t, os.Rename(path, path+"-original"))
			require.NoError(t, os.Mkdir(path, 0700))
		}
		return nil
	}}

	a, err := svc.createScratchWithHooks(t.Context(), svc.RegisteredBy(), hooks)
	if a != nil {
		defer a.close()
	}
	require.NotEmpty(t, replacement)
	require.Error(t, err)
	require.DirExists(t, replacement+"-original")
	entries, err := os.ReadDir(replacement)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestScratchBasePublicationRetrySyncsMarker(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("fixture does not start a provider process")
	}
	base, err := svc.scratchBase()
	require.NoError(t, err)
	marker := filepath.Join(base, scratchBaseMarker)
	const syncFailure = "injected Scratch base marker sync failure"
	svc.scratchMarkerHooks = &markerHooks{before: func(operation, path string) error {
		if operation == "sync file" && path == marker {
			return errors.New(syncFailure)
		}
		return nil
	}}

	listRows := func() []db.ScratchFolder {
		t.Helper()
		rows, err := svc.Queries.ListScratchFolders(t.Context(), db.ListScratchFoldersParams{OwnerUserID: svc.RegisteredBy().String(), PageSize: 1})
		require.NoError(t, err)
		return rows
	}
	for _, attempt := range []string{"first-publication", "retry-publication"} {
		t.Run(attempt, func(t *testing.T) {
			writer := newTestWriter()
			dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Launch: &pb.AgentLaunch{Scratch: true}, Creation: creationIntent(attempt)}, writer)
			require.Len(t, writer.rejections(), 1)
			require.Contains(t, writer.rejections()[0].message, syncFailure)
			require.FileExists(t, marker)
			entries, err := os.ReadDir(base)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			require.Empty(t, listRows())
		})
	}
	original, err := os.ReadFile(marker)
	require.NoError(t, err)
	var barriers []string
	svc.scratchMarkerHooks = &markerHooks{before: func(op, path string) error {
		switch {
		case op == "sync file" && path == marker:
			barriers = append(barriers, "marker")
		case op == "sync directory" && path == base:
			barriers = append(barriers, "base")
		case op == "sync directory" && path == filepath.Dir(base):
			barriers = append(barriers, "data")
		}
		return nil
	}}
	writer := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{Launch: &pb.AgentLaunch{Scratch: true}, Creation: creationIntent("durable-publication")}, writer)
	requireNoRejection(t, writer)
	var response pb.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(writer.responsesSnapshot()[0].GetPayload(), &response))
	require.Equal(t, []string{"marker", "base", "data", "base"}, barriers)

	rows := listRows()
	require.Len(t, rows, 1)
	require.Equal(t, rows[0].ScratchID, response.GetAgent().GetScratchId())
	token, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Equal(t, original, token)
}

func TestMarkerDirectoryRejectsRecreationAfterTokenOpen(t *testing.T) {
	t.Parallel()
	path := pathutil.Canonicalize(t.TempDir())
	dir, err := openMarkerDirectory(path)
	require.NoError(t, err)
	defer dir.close()
	token := id.Generate()
	require.NoError(t, createDirectoryMarker(dir, worktreeRegistrationMarker, token))
	file, err := dir.openMarker(worktreeRegistrationMarker)
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	require.NoError(t, os.RemoveAll(path))
	require.NoError(t, os.Mkdir(path, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(path, worktreeRegistrationMarker), []byte(token), 0600))
	got, err := readMarkerToken(file)
	require.NoError(t, err)
	require.Equal(t, token, got)
	require.Error(t, dir.verify())
	fresh, err := openMarkerDirectory(path)
	require.NoError(t, err)
	defer fresh.close()
	require.NoError(t, fresh.verify())
}

func TestWorktreeRemovalRejectsMarkerDirectoryMovedDuringRead(t *testing.T) {
	t.Parallel()
	svc, wt, info, key := nativeRemovalFixture(t)
	selection, err := captureSelectedWorktree(info)
	require.NoError(t, err)
	identity, err := svc.captureWorktreeRemovalIdentity(t.Context(), wt, key)
	require.NoError(t, err)
	identity.Selection = &selection

	marker := removalMarkerPathForTest(t, identity)
	markerDir := filepath.Dir(marker)
	replacement := markerDir + "-replacement"
	require.NoError(t, os.Mkdir(replacement, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(replacement, identity.MarkerName), []byte(identity.Token), 0600))
	_, err = readVerifiedRemovalWorktreeWithMarkers(t.Context(), wt, identity, func(admin *markerDirectory) (*markerDirectory, error) {
		markers, err := openWorktreeMarkers(admin)
		if err != nil {
			return nil, err
		}
		markers.hooks = &markerHooks{before: func(op, path string) error {
			if op == "open marker" && filepath.Base(path) == identity.MarkerName {
				require.NoError(t, os.Rename(markerDir, markerDir+"-original"))
				require.NoError(t, os.Rename(replacement, markerDir))
			}
			return nil
		}}
		return markers, nil
	})
	require.ErrorContains(t, err, "the marker directory moved")
	require.DirExists(t, wt.WorktreePath)
	require.FileExists(t, marker)
	require.FileExists(t, filepath.Join(markerDir+"-original", worktreeRegistrationMarker))
}

func TestWorktreeMarkerRejectsRegistrationDirectoryMovedDuringRead(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"verify selection", "capture created identity", "publish registration"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			repo := initRepo(t)
			dir := addLinkedWorktree(t, repo, "topic")
			info, err := queryGitPathInfo(t.Context(), dir)
			require.NoError(t, err)
			selection, err := captureSelectedWorktree(info)
			require.NoError(t, err)
			markerDir := filepath.Join(info.GitDir, worktreeMarkerDirName)
			moved := markerDir + "-original"
			reads := 0
			hooks := &markerHooks{before: func(op, path string) error {
				if op != "open marker" || filepath.Base(path) != worktreeRegistrationMarker {
					return nil
				}
				reads++
				if operation == "publish registration" && reads == 1 {
					// Enrollment reads the existing token before syncing and rereading it.
					return nil
				}
				require.NoError(t, os.Rename(markerDir, moved))
				return os.Mkdir(markerDir, 0700)
			}}
			open := func(admin *markerDirectory) (*markerDirectory, error) {
				admin.hooks = hooks
				return openWorktreeMarkers(admin)
			}

			switch operation {
			case "verify selection":
				err = verifyWorktreeRegistrationWithMarkers(selection.paths(), selection.RegistrationToken, open)
				require.ErrorIs(t, err, errSelectedWorktreeChanged)
			case "capture created identity":
				var identity *createdWorktreeGitIdentity
				identity, err = captureCreatedWorktreeGitIdentityWithMarkers(info.TopLevel, info, open)
				require.ErrorIs(t, err, errSelectedWorktreeChanged)
				require.Nil(t, identity)
			case "publish registration":
				admin, openErr := selection.paths().openAdmin()
				require.NoError(t, openErr)
				defer admin.close()
				admin.hooks = hooks
				var token string
				token, err = publishWorktreeMarker(admin, worktreeRegistrationMarker, id.Generate(), true)
				require.Error(t, err)
				require.Empty(t, token)
				require.Equal(t, 2, reads)
			}
			require.ErrorContains(t, err, "the marker directory moved")
			require.DirExists(t, info.TopLevel)
			require.DirExists(t, info.CommonDir)
			require.DirExists(t, info.GitDir)
			entries, err := os.ReadDir(markerDir)
			require.NoError(t, err)
			require.Empty(t, entries)
			entries, err = os.ReadDir(moved)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			raw, err := os.ReadFile(filepath.Join(moved, worktreeRegistrationMarker))
			require.NoError(t, err)
			require.Equal(t, selection.RegistrationToken, string(raw))
		})
	}
}

func TestScratchMarkerRejectsDirectoryMovedDuringRead(t *testing.T) {
	t.Parallel()
	for _, name := range []string{scratchBaseMarker, scratchFolderMarker} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(pathutil.Canonicalize(t.TempDir()), ".leapmux")
			require.NoError(t, os.Mkdir(path, 0700))
			d, err := openMarkerDirectory(path)
			require.NoError(t, err)
			defer d.close()
			require.NoError(t, createDirectoryMarker(d, name, id.Generate()))
			d.hooks = &markerHooks{before: func(op, _ string) error {
				if op == "open marker" {
					require.NoError(t, os.Rename(path, path+"-original"))
					return os.Mkdir(path, 0700)
				}
				return nil
			}}
			token, err := readDirectoryMarker(d, name)
			require.ErrorContains(t, err, "the marker directory moved")
			require.Empty(t, token)
			require.NoFileExists(t, filepath.Join(path, name))
			require.FileExists(t, filepath.Join(path+"-original", name))
		})
	}
}

func TestDirectoryMarkerCleansPrivateEntryAfterFailedWrite(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		size int
	}{
		{"empty", 0},
		{"partial", id.GeneratedLength / 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := pathutil.Canonicalize(t.TempDir())
			d, err := openMarkerDirectory(root)
			require.NoError(t, err)
			defer d.close()
			token := id.Generate()
			d.hooks = &markerHooks{before: func(op, path string) error {
				if op != "write marker" {
					return nil
				}
				require.FileExists(t, path)
				if test.size > 0 {
					require.NoError(t, os.WriteFile(path, []byte(token[:test.size]), 0600))
				}
				return unix.ENOSPC
			}}
			err = createDirectoryMarker(d, worktreeRegistrationMarker, token)
			entries, readErr := d.readEntryNames()
			require.NoError(t, readErr)
			require.Empty(t, entries)
			require.ErrorIs(t, err, unix.ENOSPC)
		})
	}
}

func TestDirectoryMarkerKeepsIdenticalReplacementAfterFailedWrite(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	d, err := openMarkerDirectory(root)
	require.NoError(t, err)
	defer d.close()
	token := id.Generate()
	var replacement string
	d.hooks = &markerHooks{before: func(op, path string) error {
		if op != "write marker" {
			return nil
		}
		replacement = path
		require.NoError(t, os.Rename(path, path+"-original"))
		require.NoError(t, os.WriteFile(path, []byte(token), 0600))
		return unix.ENOSPC
	}}
	err = createDirectoryMarker(d, worktreeRegistrationMarker, token)
	require.ErrorIs(t, err, unix.ENOSPC)
	require.FileExists(t, replacement)
	require.FileExists(t, replacement+"-original")
	require.NoFileExists(t, filepath.Join(root, worktreeRegistrationMarker))
	require.ErrorIs(t, err, errInvalidMarker)
}

func TestWorktreeMarkerCollisionDoesNotHideCleanupFailure(t *testing.T) {
	t.Parallel()
	repo := initRepo(t)
	dir := addLinkedWorktree(t, repo, "topic")
	info, err := queryGitPathInfo(t.Context(), dir)
	require.NoError(t, err)
	admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer admin.close()
	winner, candidate := id.Generate(), id.Generate()
	marker := filepath.Join(info.GitDir, worktreeMarkerDirName, worktreeRegistrationMarker)
	var replacement string
	admin.hooks = &markerHooks{before: func(op, path string) error {
		switch op {
		case "publish":
			require.Equal(t, marker, path)
			return os.WriteFile(path, []byte(winner), 0600)
		case "remove marker":
			replacement = path
			require.NoError(t, os.Rename(path, path+"-original"))
			return os.WriteFile(path, []byte(candidate), 0600)
		}
		return nil
	}}
	token, err := publishWorktreeMarker(admin, worktreeRegistrationMarker, candidate, true)
	require.ErrorIs(t, err, os.ErrExist)
	require.ErrorIs(t, err, errInvalidMarker)
	require.Empty(t, token)
	require.FileExists(t, replacement)
	require.FileExists(t, replacement+"-original")
	raw, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Equal(t, winner, string(raw))
}

func TestMoveCollisionAndCleanup(t *testing.T) {
	t.Parallel()
	_, _, info, _ := nativeRemovalFixture(t)
	admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer admin.close()
	admin.hooks = &markerHooks{before: func(op, path string) error {
		if op == "open child" && filepath.Base(path) != worktreeMarkerDirName {
			require.NoError(t, os.Mkdir(filepath.Join(info.GitDir, worktreeMarkerDirName), 0700))
			return os.WriteFile(filepath.Join(path, "keep"), nil, 0600)
		}
		return nil
	}}
	markers, err := ensureWorktreeMarkers(admin)
	if markers != nil {
		markers.close()
	}
	require.ErrorIs(t, err, unix.EEXIST)
	require.ErrorIs(t, err, unix.ENOTEMPTY)
	require.False(t, markerCollisionOnly(err))
}

func TestWorktreePointerLiteral(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"admin:name", "admin\\name", "embedded\nbreak"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := canonicalRepoDir(t)
			path := filepath.Join(t.TempDir(), name)
			run(t, repo, "git", "worktree", "add", "-b", "topic", path)
			info, err := queryGitPathInfo(t.Context(), path)
			require.NoError(t, err)
			if name != "embedded\nbreak" {
				admin := filepath.Join(info.CommonDir, "worktrees", name)
				require.NoError(t, os.Rename(info.GitDir, admin))
				require.NoError(t, os.WriteFile(filepath.Join(path, ".git"), []byte("gitdir: "+admin+"\n"), 0600))
				info, err = queryGitPathInfo(t.Context(), path)
				require.NoError(t, err)
				require.Equal(t, admin, info.GitDir)
			}
			selected, err := captureSelectedWorktree(info)
			require.NoError(t, err)
			require.NoError(t, selected.verify(info, false))
		})
	}
}

func TestWorktreeMarkerPublicationConsumesStagingEntry(t *testing.T) {
	t.Parallel()
	_, wt, info, key := nativeRemovalFixture(t)
	admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer admin.close()

	for _, name := range []string{worktreeRegistrationMarker, newRemovalMarkerName(wt, key)} {
		var staged string
		admin.hooks = &markerHooks{before: func(op, path string) error {
			switch op {
			case "write marker":
				staged = path
			case "remove marker":
				// A successful rename leaves no private file to unlink.
				return unix.EPERM
			}
			return nil
		}}
		token := id.Generate()
		_, err := publishWorktreeMarker(admin, name, token, false)
		require.NoError(t, err)
		require.NotEmpty(t, staged)
		require.NoFileExists(t, staged)
		final := filepath.Join(info.GitDir, worktreeMarkerDirName, name)
		data, err := os.ReadFile(final)
		require.NoError(t, err)
		require.Equal(t, token, string(data))
	}
}
