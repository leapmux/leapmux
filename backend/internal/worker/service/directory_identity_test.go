package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
)

// Keep unrelated fields as raw JSON so large integers retain their precision.
func simulateRemount(t *testing.T, data []byte, change string, fields ...string) []byte {
	t.Helper()
	var record map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &record))
	require.NotNil(t, record)
	type legacyDirectoryNumbers struct {
		Volume, FileIndex  uint64
		CreatedAtUnixNanos int64
	}
	expected := make(map[string]legacyDirectoryNumbers, len(fields))
	for i, key := range fields {
		require.NotContains(t, record, key)
		nums := legacyDirectoryNumbers{
			Volume:             123 + uint64(i),
			FileIndex:          (1 << 53) + 5 + uint64(i),
			CreatedAtUnixNanos: 1700000000000000000 + int64(i),
		}
		switch change {
		case "volume":
			nums.Volume += 17
		case "index":
			nums.FileIndex += 1 << 54
		case "birth":
			nums.CreatedAtUnixNanos += 13
		case "no birth":
			nums.CreatedAtUnixNanos = 0
		case "volume without birth":
			nums.Volume += 17
			nums.CreatedAtUnixNanos = 0
		default:
			t.Fatal(change)
		}
		raw, err := json.Marshal(nums)
		require.NoError(t, err)
		record[key] = raw
		expected[key] = nums
	}
	raw, err := json.Marshal(record)
	require.NoError(t, err)
	var serialized map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &serialized))
	for key, want := range expected {
		var got legacyDirectoryNumbers
		require.NoError(t, json.Unmarshal(serialized[key], &got))
		require.Equal(t, want, got, key)
	}
	return raw
}

func remountTab(t *testing.T, database *sql.DB, tabID, change string) {
	t.Helper()
	var data []byte
	require.NoError(t, database.QueryRowContext(t.Context(), "SELECT selected_worktree_identity FROM tab_creations WHERE tab_id=?", tabID).Scan(&data))
	require.NotEmpty(t, data)
	updated := simulateRemount(t, data, change, "CheckoutID", "GitDirID")
	result, err := database.ExecContext(t.Context(), "UPDATE tab_creations SET selected_worktree_identity=? WHERE tab_id=?", updated, tabID)
	require.NoError(t, err)
	count, err := result.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func saveSelectedTab(t *testing.T, svc *Service, tab string, info *gitPathInfo) {
	t.Helper()
	selection, err := captureSelectedWorktree(info)
	require.NoError(t, err)
	selection.RequiredBranch = info.BranchName
	raw, err := json.Marshal(selection)
	require.NoError(t, err)
	_, err = svc.readTabCreationIdentity(t.Context(), db.GetTabCreationParams{UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: tab})
	require.NoError(t, err)
	result, err := svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET selected_worktree_identity=? WHERE tab_id=?", raw, tab)
	require.NoError(t, err)
	n, err := result.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestLiveWorktreeDestinationGuard(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"admin", "checkout"} {
		t.Run("agent/"+role, func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			svc.GitRepos.Stop()
			repo := initRepo(t)
			dir := addLinkedWorktree(t, repo, "topic")
			info, err := queryGitPathInfo(t.Context(), dir)
			require.NoError(t, err)
			target := dir
			if role == "admin" {
				target = info.GitDir
			}
			var launches atomic.Int32
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				launches.Add(1)
				return nil, errors.New("unexpected launch")
			}
			svc.PublishTab = func(ctx context.Context, req *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
				replaceGitDirectory(t, target)
				return fixturePublishTab(ctx, req)
			}
			dispatch(d, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{Creation: creationIntent("guarded"), Launch: &leapmuxv1.AgentLaunch{WorkingDir: repo, GitSetup: useWorktreePathSetup(dir)}}, w)
			requireNoRejection(t, w)
			svc.AgentStartup.WaitForInFlight()
			row, err := svc.Queries.GetAgentByID(t.Context(), "guarded")
			require.NoError(t, err)
			require.Contains(t, row.StartupError, "changed")
			require.Zero(t, launches.Load())
		})
		t.Run("terminal/"+role, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			start, stop := testutil.NewTimerTraps(t, clock, startupPendingResizeTimerTag)
			svc, d, w := setupTestService(t, withClock(clock))
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			pin := storeTestCheckoutPin(t, svc, "user-1", repo)
			var launches atomic.Int32
			svc.startTerminalFn = func(context.Context, terminal.Options, terminal.OutputHandler, terminal.ExitHandler) error {
				launches.Add(1)
				return errors.New("unexpected launch")
			}
			dispatch(d, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{Shell: testutil.TestShell(), WorkingDir: repo, CheckoutPinId: pin, GitSetup: createWorktreeSetup("topic", "")}, w)
			requireNoRejection(t, w)
			delay := testutil.WaitForTimer(t, ctx, start)
			dir := expectedWorktreePath(t, repo, "topic")
			info, err := queryGitPathInfo(ctx, dir)
			require.NoError(t, err)
			target := dir
			if role == "admin" {
				target = info.GitDir
			}
			replaceGitDirectory(t, target)
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stop)
			svc.TerminalStartup.WaitForInFlight()
			require.Zero(t, launches.Load())
			row, err := svc.Queries.GetTerminal(ctx, collectTerminalIDs(w)[0])
			require.NoError(t, err)
			require.Contains(t, row.StartupError, "changed")
		})
	}
}

func TestDirectoryMarker(t *testing.T) {
	t.Parallel()
	root := pathutil.Canonicalize(t.TempDir())
	d, err := openMarkerDirectory(root)
	require.NoError(t, err)
	defer d.close()
	marker := filepath.Join(root, "marker")
	_, err = readDirectoryMarker(d, "marker")
	require.ErrorIs(t, err, os.ErrNotExist)
	for _, bad := range []string{"", "short", strings.Repeat("x", 49), strings.Repeat("x", 1<<20), strings.Repeat("-", 48)} {
		require.NoError(t, os.WriteFile(marker, []byte(bad), 0600))
		_, err := readDirectoryMarker(d, "marker")
		require.ErrorIs(t, err, errInvalidMarker)
		require.Error(t, createDirectoryMarker(d, "marker", id.Generate()))
		got, err := os.ReadFile(marker)
		require.NoError(t, err)
		require.Equal(t, bad, string(got))
	}
	require.NoError(t, os.Remove(marker))
	require.NoError(t, os.Mkdir(marker, 0700))
	_, err = readDirectoryMarker(d, "marker")
	require.Error(t, err)
	require.NoError(t, os.Remove(marker))
	const n = 8
	winners := make(chan string, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			value := id.Generate()
			err := createDirectoryMarker(d, "marker", value)
			if err == nil {
				winners <- value
			}
		})
	}
	wg.Wait()
	require.Len(t, winners, 1)
	token := <-winners
	got, err := readDirectoryMarker(d, "marker")
	require.NoError(t, err)
	require.Equal(t, token, got)
	require.NoError(t, os.Rename(marker, marker+"-other"))
	entries, err := d.readEntryNames()
	require.NoError(t, err)
	require.Equal(t, []string{"marker-other"}, entries)
	require.NoError(t, os.Mkdir(filepath.Join(root, "real"), 0700))
	entries, err = d.readEntryNames()
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"marker-other", "real"}, entries)
	for _, test := range []struct{ op, name, target string }{{"open marker", "marker", "marker-other"}, {"open child", "folder", "real"}} {
		d.hooks = &markerHooks{before: func(op, path string) error {
			if op == test.op {
				if err := os.Symlink(test.target, path); err != nil {
					t.Skip(err)
				}
			}
			return nil
		}}
		if test.name == "marker" {
			_, err = readDirectoryMarker(d, test.name)
		} else {
			_, err = d.openChild(test.name)
		}
		require.Error(t, err)
	}
	data, err := os.ReadFile(marker + "-other")
	require.NoError(t, err)
	require.Equal(t, token, string(data))
}

func TestWorktreeMarkerPublication(t *testing.T) {
	t.Parallel()
	_, wt, info, key := nativeRemovalFixture(t)
	name := newRemovalMarkerName(wt, key)
	removalToken := raceMarkerWriters(t, info, name, "mkdir")
	admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer admin.close()
	for _, entry := range []string{worktreeRegistrationMarker, name} {
		_, err := publishWorktreeMarker(admin, entry, id.Generate(), false)
		require.ErrorIs(t, err, os.ErrExist)
	}
	for _, phase := range []string{"sync file", "publish", "sync directory", "admin"} {
		if runtime.GOOS == "windows" && phase == "sync file" {
			continue
		}
		entry := newRemovalMarkerName(wt, key)
		injected := errors.New("publication failed")
		admin.hooks = &markerHooks{before: func(op, path string) error {
			if op == phase || phase == "admin" && op == "sync directory" && path == info.GitDir {
				return injected
			}
			return nil
		}}
		value, err := publishWorktreeMarker(admin, entry, id.Generate(), false)
		require.ErrorIs(t, err, injected)
		require.Empty(t, value)
		path := filepath.Join(info.GitDir, "leapmux", entry)
		if phase == "admin" || phase == "sync directory" {
			require.FileExists(t, path)
		} else {
			require.NoFileExists(t, path)
		}
	}
	admin.hooks = nil
	markers, err := openWorktreeMarkers(admin)
	require.NoError(t, err)
	defer markers.close()
	entries, err := markers.readEntryNames()
	require.NoError(t, err)
	for _, entry := range entries {
		require.NotContains(t, entry, ".pending")
	}
	actual, err := readDirectoryMarker(markers, name)
	require.NoError(t, err)
	require.Equal(t, removalToken, actual)
}

func TestDirectoryMarkerKeepsSubstitutedTemporaryEntry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("this test replaces the Unix staging file before publication")
	}
	root := pathutil.Canonicalize(t.TempDir())
	dir, err := openMarkerDirectory(root)
	require.NoError(t, err)
	defer dir.close()
	var other string
	foreign := id.Generate()
	dir.hooks = &markerHooks{before: func(op, _ string) error {
		if op != "publish" {
			return nil
		}
		entries, err := dir.readEntryNames()
		require.NoError(t, err)
		require.Len(t, entries, 1)
		other = filepath.Join(root, entries[0])
		require.NoError(t, os.Rename(other, other+"-moved"))
		return os.WriteFile(other, []byte(foreign), 0600)
	}}
	err = createDirectoryMarker(dir, "worktree-id", id.Generate())
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(root, "worktree-id"))
	raw, err := os.ReadFile(other)
	require.NoError(t, err)
	require.Equal(t, foreign, string(raw))
}

// Two writers enroll the same worktree. A third publishes a removal marker.
// The barrier forces a collision on the directory or on its registration file.
func raceMarkerWriters(t *testing.T, info *gitPathInfo, name, phase string) string {
	t.Helper()
	const count = 3
	type result struct {
		value string
		err   error
	}
	var ready sync.WaitGroup
	ready.Add(count)
	var writers [count]chan result
	var handles [count]*markerDirectory
	for i := range handles {
		admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
		require.NoError(t, err)
		defer admin.close()
		handles[i] = admin
	}
	for i, admin := range handles {
		writers[i] = make(chan result, 1)
		arrive := sync.OnceFunc(ready.Done)
		admin.hooks = &markerHooks{before: func(op, _ string) error {
			if op == phase {
				arrive()
				ready.Wait()
			}
			return nil
		}}
		go func() {
			defer arrive() // Release peers if this writer fails before the barrier.
			entry := worktreeRegistrationMarker
			if i == 2 {
				entry = name
			}
			value, err := publishWorktreeMarker(admin, entry, id.Generate(), i != 2)
			writers[i] <- result{value, err}
		}()
	}
	var results [count]result
	for i, ch := range writers {
		results[i] = testutil.Receive(t, ch, "publication")
	}
	var tokens [count]string
	for i, outcome := range results {
		require.NoError(t, outcome.err, "writer %d at %s", i, phase)
		tokens[i] = outcome.value
	}
	require.Equal(t, tokens[0], tokens[1])
	require.NotEqual(t, tokens[0], tokens[2])
	return tokens[2]
}

func TestWorktreeMarkerPublicationInExistingDirectory(t *testing.T) {
	t.Parallel()
	_, wt, info, key := nativeRemovalFixture(t)
	admin, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer admin.close()
	markers, err := admin.mkdir(worktreeMarkerDirName)
	require.NoError(t, err)
	defer markers.close()
	name := newRemovalMarkerName(wt, key)
	token := raceMarkerWriters(t, info, name, "publish")
	actual, err := readDirectoryMarker(markers, name)
	require.NoError(t, err)
	require.Equal(t, token, actual)
}

func TestWorktreeMarkerPublicationBeforeWinnerSync(t *testing.T) {
	t.Parallel()
	_, _, info, _ := nativeRemovalFixture(t)
	first, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer first.close()
	second, err := openWorktreeAdmin(info.CommonDir, info.GitDir)
	require.NoError(t, err)
	defer second.close()
	markers, err := first.mkdir("leapmux")
	require.NoError(t, err)
	markers.close()
	installed, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	var once sync.Once
	first.hooks = &markerHooks{before: func(op, _ string) error {
		if op == "sync directory" {
			once.Do(func() { close(installed); <-resume })
		}
		return nil
	}}
	winner := id.Generate()
	var barriers []string
	second.hooks = &markerHooks{before: func(op, path string) error {
		if op == "sync directory" {
			barriers = append(barriers, path)
		}
		return nil
	}}
	done := make(chan error, 1)
	go func() { _, err := publishWorktreeMarker(first, "worktree-id", winner, true); done <- err }()
	testutil.Receive(t, installed, "first writer published")
	value, err := publishWorktreeMarker(second, "worktree-id", id.Generate(), true)
	release()
	require.NoError(t, testutil.Receive(t, done, "first writer synced"))
	require.NoError(t, err)
	require.Equal(t, winner, value)
	require.Equal(t, []string{filepath.Join(info.GitDir, "leapmux"), info.GitDir}, barriers)
}
