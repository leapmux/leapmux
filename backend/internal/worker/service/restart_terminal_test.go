package service

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/eventjournal"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

type closeBeforeTerminalWrite struct {
	db.DBTX
	queries  *db.Queries
	tabID    string
	renameTo string
	once     sync.Once
	err      error
}

func (d *closeBeforeTerminalWrite) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "INSERT INTO terminals") || strings.Contains(query, "UPDATE terminals SET") {
		d.once.Do(func() {
			if d.renameTo != "" {
				d.err = d.queries.UpdateTerminalTitle(ctx, db.UpdateTerminalTitleParams{ID: d.tabID, Title: d.renameTo})
				if d.err != nil {
					return
				}
			}
			_, d.err = d.queries.CloseTerminal(ctx, d.tabID)
		})
		if d.err != nil {
			return nil, d.err
		}
	}
	return d.DBTX.ExecContext(ctx, query, args...)
}

func TestLateTerminalWritesPreserveConcurrentClose(t *testing.T) {
	t.Parallel()
	for _, writer := range []string{"exit", "title"} {
		t.Run(writer, func(t *testing.T) {
			svc, d, w := setupTestService(t)
			ctx := context.Background()
			startTestTerminal(t, svc, ctx, "late-writer")
			testutil.FreezeTerminalOutput(t, svc.Terminals, "late-writer")
			queries := svc.Queries
			renameTo := ""
			if writer == "exit" {
				renameTo = "Concurrent title"
			}
			svc.Queries = db.New(&closeBeforeTerminalWrite{DBTX: svc.DB, queries: queries, tabID: "late-writer", renameTo: renameTo})
			if writer == "exit" {
				require.True(t, svc.persistTerminalOnExit("late-writer", 7))
			} else {
				dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{TerminalId: "late-writer", Title: "Updated title"}, w)
				require.Empty(t, w.errors)
			}
			row, err := queries.GetTerminal(ctx, "late-writer")
			require.NoError(t, err)
			assert.True(t, row.ClosedAt.Valid, "a late writer must retain the concurrent close")
			if writer == "exit" {
				assert.Contains(t, string(row.Screen), "[Terminal process exited (7) - Press Enter to restart or Ctrl+D to close]")
				assert.Equal(t, "Concurrent title", row.Title)
			} else {
				assert.Equal(t, "Updated title", row.Title)
			}
			live, err := queries.ListLiveTabWorkingDirs(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT)
			require.NoError(t, err)
			assert.Empty(t, live)
			svc.Queries = queries
		})
	}
}

// dispatchRestart marshals and dispatches a RestartTerminalRequest with the
// standard 200x25 dimensions. The terminal id is the only field that varies.
// Tests that need to override
// other fields should call dispatch directly.
func dispatchRestart(d testRPCDispatcher, terminalID string, w *testResponseWriter) {
	dispatch(d, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
		TerminalId: terminalID,
		// Match openTerminalViaRPC's wide-cols workaround: cmd.exe's
		// long-path prompt + `exit 42` wraps at 80 cols and ConPTY's
		// cooked-mode editor then reads the line as just `exit`.
		Cols: 200,
		Rows: 25,
	}, w)
}

// fakeRemoteIPC records every TerminalSpawning call so tests can assert
// (a) it ran the expected number of times, (b) each call minted a fresh
// token, and (c) cleanups fired before the next spawn.
type fakeRemoteIPC struct {
	mu               sync.Mutex
	count            atomic.Int64
	tokens           []string
	cleanupsPending  int
	cleanupsExecuted int
}

func (f *fakeRemoteIPC) AgentSpawning(AgentSpawnInfo) ([]string, func(), error) {
	return nil, func() {}, nil
}

func (f *fakeRemoteIPC) TerminalSpawning(info TerminalSpawnInfo) ([]string, func(), error) {
	n := f.count.Add(1)
	token := fmt.Sprintf("token-%d", n)
	envs := []string{
		"LEAPMUX_CONTROL_TAB_ID=" + info.TabID,
		"LEAPMUX_CONTROL_TOKEN=" + token,
	}
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	f.cleanupsPending++
	f.mu.Unlock()
	cleanup := func() {
		f.mu.Lock()
		f.cleanupsPending--
		f.cleanupsExecuted++
		f.mu.Unlock()
	}
	return envs, cleanup, nil
}

func (f *fakeRemoteIPC) snapshot() (tokens []string, pending, executed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...), f.cleanupsPending, f.cleanupsExecuted
}

// TestRestartTerminal_HappyPath drives the full OpenTerminal → exit →
// RestartTerminal → exit-again loop. The first exit uses code 0. On platforms
// that propagate an explicit shell exit code, the second exit uses code 7.
func TestRestartTerminal_HappyPath(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ipc := &fakeRemoteIPC{}
	svc, d, w := setupTestService(t, withRemoteIPC(ipc))
	defer drainAllInFlight(svc)

	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())
	exitTerminalAndWait(t, svc, d, terminalID, "")
	testutil.AssertEventually(t, func() bool {
		row, err := svc.Queries.GetTerminal(ctx, terminalID)
		return err == nil && bytes.Contains(row.Screen, []byte("[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]"))
	}, "first exit notice in DB")

	require.Equal(t, int64(1), ipc.count.Load(), "TerminalSpawning should fire once on initial open")
	tokensBefore, _, _ := ipc.snapshot()
	require.Len(t, tokensBefore, 1)

	// Restart.
	w3 := newTestWriter()
	dispatchRestart(d, terminalID, w3)
	require.Empty(t, w3.errors)
	require.Len(t, w3.responses, 1, "RestartTerminal should return a response")

	// New PTY must come up. openTerminalViaRPC already registered
	// terminal cleanup; WaitForExit resolves against the current
	// exitDone, so it covers this respawned PTY as well.
	testutil.AssertEventually(t, func() bool {
		return svc.Terminals.HasTerminal(terminalID) && !svc.Terminals.IsExited(terminalID)
	}, "restart spawn")

	require.Equal(t, int64(2), ipc.count.Load(), "TerminalSpawning should fire again on restart")
	tokensAfter, pending, cleanupsExecuted := ipc.snapshot()
	require.Len(t, tokensAfter, 2)
	assert.NotEqual(t, tokensAfter[0], tokensAfter[1], "restart must mint a token distinct from the previous spawn")
	assert.Equal(t, 1, cleanupsExecuted, "the previous spawn's cleanup must run exactly once")
	assert.Equal(t, 1, pending, "only the restarted shell may retain a cleanup")

	// Exit the restarted shell with a non-zero code so we can assert the
	// new notice carries a different value. Skipped on Windows because
	// cmd.exe under ConPTY does not reliably propagate `exit N` (N != 0)
	// to its OS exit code — see the skip note on
	// TestShutdown_PreservesNaturalExitCode for details. The
	// per-exit-code formatting is covered by TestFormatTerminalExitedNotice
	// and the persist-on-exit path by TestPersistTerminalOnExit_Idempotent,
	// both of which run cross-platform.
	if runtime.GOOS != "windows" {
		exitTerminalAndWait(t, svc, d, terminalID, " 7")
		testutil.AssertEventually(t, func() bool {
			row, err := svc.Queries.GetTerminal(ctx, terminalID)
			return err == nil && bytes.Contains(row.Screen, []byte("[Terminal process exited (7) - Press Enter to restart or Ctrl+D to close]"))
		}, "second exit notice with code 7")
	}
}

func TestRestartTerminal_RefusesArchivedTerminal(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: "terminal-archived", Shell: testutil.TestShell(), WorkingDir: t.TempDir(),
		Cols: 80, Rows: 25, Screen: []byte("preserved"),
	}))
	_, err := svc.Queries.SetTerminalWorkspaceArchived(t.Context(), db.SetTerminalWorkspaceArchivedParams{
		WorkspaceArchived: true,
		ID:                "terminal-archived",
	})
	require.NoError(t, err)

	w := newTestWriter()
	dispatchRestart(dispatcher, "terminal-archived", w)

	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.False(t, svc.Terminals.HasTerminal("terminal-archived"))
}

// TestRestartTerminal_StillRunning rejects restarts on a live terminal so
// the alive PTY isn't orphaned.
func TestRestartTerminal_StillRunning(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	defer drainAllInFlight(svc)

	const id = "tm-still-running"
	startTestTerminal(t, svc, ctx, id)
	// Wait for the manager to consider the PTY live so the
	// HasTerminal/!IsExited guard inside the handler fires reliably.
	testutil.AssertEventually(t, func() bool {
		return svc.Terminals.HasTerminal(id) && !svc.Terminals.IsExited(id)
	}, "spawn")

	w := newTestWriter()
	dispatchRestart(d, id, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code, "expected FailedPrecondition")
	assert.Contains(t, w.errors[0].message, "still running")
}

func TestRestartTerminal_ReplacesOnlyTheObservedRunningShell(t *testing.T) {
	t.Parallel()
	svc, dispatcher, opened := setupTestService(t)
	defer drainAllInFlight(svc)
	terminalID := openTerminalViaRPC(t, svc, dispatcher, opened, t.TempDir())
	svc.TerminalStartup.WaitForInFlight()
	before := listOneTerminal(t, dispatcher, terminalID)
	require.Len(t, before.GetShellInstanceId(), 48)

	replace := func(command string) *testResponseWriter {
		t.Helper()
		w := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
			TerminalId: terminalID, ReplaceShellInstanceId: before.GetShellInstanceId(), InitialCommand: command,
		}, w)
		return w
	}
	invalid := replace("invalid\x00command")
	require.Empty(t, invalid.responses)
	require.Len(t, invalid.errors, 1)
	assert.Equal(t, codeInvalidArgument, invalid.errors[0].code)
	assert.Equal(t, before.GetShellInstanceId(), listOneTerminal(t, dispatcher, terminalID).GetShellInstanceId())

	admit := make(chan struct{})
	results := make(chan *testResponseWriter, 2)
	for range 2 {
		go func() {
			<-admit
			results <- replace("")
		}()
	}
	close(admit)
	accepted, rejected := <-results, <-results
	if len(accepted.errors) != 0 {
		accepted, rejected = rejected, accepted
	}
	require.Empty(t, accepted.errors)
	require.Len(t, accepted.responses, 1)
	require.Empty(t, rejected.responses)
	require.Len(t, rejected.errors, 1)
	assert.Equal(t, codeFailedPrecondition, rejected.errors[0].code)
	svc.TerminalStartup.WaitForInFlight()
	after := listOneTerminal(t, dispatcher, terminalID)
	require.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY, after.GetStatus())
	require.Len(t, after.GetShellInstanceId(), 48)
	assert.NotEqual(t, before.GetShellInstanceId(), after.GetShellInstanceId())
	assert.Equal(t, before.GetTerminalId(), after.GetTerminalId())
	assert.Equal(t, before.GetWorkingDir(), after.GetWorkingDir())
	assert.Equal(t, before.GetCols(), after.GetCols())
	assert.Equal(t, before.GetRows(), after.GetRows())

	stale := replace("")
	require.Empty(t, stale.responses)
	require.Len(t, stale.errors, 1)
	assert.Equal(t, codeFailedPrecondition, stale.errors[0].code)
	assert.Contains(t, stale.errors[0].message, "observed running shell")
	assert.Equal(t, after.GetShellInstanceId(), listOneTerminal(t, dispatcher, terminalID).GetShellInstanceId())
	svc.Terminals.StopTerminal(terminalID)
	svc.Terminals.WaitForExit(terminalID)
	assert.Empty(t, listOneTerminal(t, dispatcher, terminalID).GetShellInstanceId())
}

func TestRestartTerminal_ReplacementLaunchFailureKeepsTheTab(t *testing.T) {
	t.Parallel()
	svc, dispatcher, opened := setupTestService(t)
	defer drainAllInFlight(svc)
	terminalID := openTerminalViaRPC(t, svc, dispatcher, opened, t.TempDir())
	svc.TerminalStartup.WaitForInFlight()
	before := listOneTerminal(t, dispatcher, terminalID)
	require.NotEmpty(t, before.GetShellInstanceId())
	missing := filepath.Join(t.TempDir(), "missing-shell")
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE terminals SET shell = ? WHERE id = ?", missing, terminalID)
	require.NoError(t, err)

	replacement := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
		TerminalId: terminalID, ReplaceShellInstanceId: before.GetShellInstanceId(),
	}, replacement)
	require.Empty(t, replacement.errors)
	require.Len(t, replacement.responses, 1)
	svc.TerminalStartup.WaitForInFlight()
	failed := listOneTerminal(t, dispatcher, terminalID)
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED, failed.GetStatus())
	assert.Contains(t, failed.GetStartupError(), "missing-shell")
	assert.Empty(t, failed.GetShellInstanceId())
	assert.False(t, svc.Terminals.IsRunning(terminalID))

	_, err = svc.DB.ExecContext(t.Context(), "UPDATE terminals SET shell = ? WHERE id = ?", testutil.TestShell(), terminalID)
	require.NoError(t, err)
	recovered := newTestWriter()
	dispatchRestart(dispatcher, terminalID, recovered)
	require.Empty(t, recovered.errors)
	svc.TerminalStartup.WaitForInFlight()
	after := listOneTerminal(t, dispatcher, terminalID)
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY, after.GetStatus())
	assert.Equal(t, terminalID, after.GetTerminalId())
	assert.NotEmpty(t, after.GetShellInstanceId())
	assert.NotEqual(t, before.GetShellInstanceId(), after.GetShellInstanceId())
}

// TestRestartTerminal_AfterWorkerRestart exercises the path where the
// in-memory *Terminal is gone (e.g. worker process restarted) but the
// DB row is present. The restart RPC must recreate the entry with a
// ScreenBuffer whose cumulative counter starts at the persisted-screen
// length so future end_offset values stay ahead of the frontend's
// cached lastOffset.
func TestRestartTerminal_AfterWorkerRestart(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t, withRemoteIPC(&fakeRemoteIPC{}))
	defer drainAllInFlight(svc)

	const id = "tm-worker-restart"
	workingDir := t.TempDir()
	// A large retained screen prevents the ordinary startup prompt from
	// satisfying the offset check without the persisted baseline.
	persistedScreen := append(bytes.Repeat([]byte("old output\r\n"), 6000), []byte("[Worker disconnected - Press Enter to restart or Ctrl+D to close]\r\n")...)
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID:         id,
		WorkingDir: workingDir,
		Shell:      testutil.TestShell(),
		Cols:       80,
		Rows:       25,
		Screen:     persistedScreen,
	}))

	require.False(t, svc.Terminals.HasTerminal(id), "no in-memory entry pre-restart")

	w := newTestWriter()
	dispatchRestart(d, id, w)
	require.Empty(t, w.errors)

	waitForTerminalSpawn(t, svc, id, "respawn")
	testutil.RegisterTerminalCleanup(t, svc.Terminals, id)

	// Drive a small bit of output so the ScreenBuffer's counter advances
	// past its seeded baseline.
	enter := testutil.TestShellEnter()
	require.NoError(t, svc.Terminals.SendInput(id, terminput.Input{Data: []byte("echo respawn" + enter)}))

	// Query the cumulative offset directly: it should be >= the persisted
	// screen length, proving the seed worked. A regression here would
	// surface as a frontend snapshot replay on resubscribe (silently
	// wiping the existing xterm buffer).
	persistedLen := int64(len(persistedScreen))
	testutil.AssertEventually(t, func() bool {
		_, endOffset, _, _ := svc.Terminals.ScreenSnapshotSince(id, 0)
		return endOffset >= persistedLen
	}, "cumulative offset must start at >= persisted screen length")
}

// TestPersistTerminalOnExit_Idempotent verifies the suffix-based
// idempotency check inside persistTerminalOnExit: re-persisting an
// already-noticed terminal (even with a different exit code) must not
// re-append the notice, so a worker-shutdown-then-exit race doesn't
// double-stack notices.
func TestPersistTerminalOnExit_Idempotent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "term-1")
	// The exit handler runs only after the shell exited and its reader
	// drained, so nothing else writes between two persist calls. A live test
	// shell writes its prompt at a moment the test does not control, and a
	// prompt that lands between the two calls moves the notice off the end of
	// the screen, which is the state the suffix check reads.
	testutil.FreezeTerminalOutput(t, svc.Terminals, "term-1")

	// Seed the live screen with some baseline content so the notice has
	// something to follow — the empty-screen path hits a different branch
	// (SnapshotTerminal returns ok=false).
	require.True(t, svc.Terminals.AppendOutput("term-1", []byte("hello")))

	require.True(t, svc.persistTerminalOnExit("term-1", 0))
	// Second call with a different exit code must NOT add another notice.
	require.True(t, svc.persistTerminalOnExit("term-1", 7))

	row, err := svc.Queries.GetTerminal(ctx, "term-1")
	require.NoError(t, err)
	assert.True(t, bytes.HasSuffix(row.Screen, terminalExitedNoticeSuffix))
	assert.Equal(t, 1, bytes.Count(row.Screen, []byte("[Terminal process exited")),
		"second persist call must not double-stack the exit notice")
	assert.Contains(t, string(row.Screen), "(0)", "first call's exit code wins")
	assert.NotContains(t, string(row.Screen), "(7)", "second call must not append its exit code")
}

// TestPersistTerminalOnExit_ShutdownDoesNotClobberRealExitCode mirrors
// the race between the exit handler (writes the real exit notice) and
// Shutdown (writes the disconnect notice): a Shutdown call landing AFTER the
// exit handler's persist must leave the real exit notice intact.
func TestPersistTerminalOnExit_ShutdownDoesNotClobberRealExitCode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "term-race")
	// The exit handler runs only after the shell exited and its reader
	// drained. Freeze the shell the same way, or its late prompt lands between
	// the two calls and the second call no longer sees the first call's notice
	// at the end of the screen.
	testutil.FreezeTerminalOutput(t, svc.Terminals, "term-race")
	require.True(t, svc.Terminals.AppendOutput("term-race", []byte("hello")))

	// Exit handler arrives first with a real exit code.
	require.True(t, svc.persistTerminalOnExit("term-race", 42))
	// Shutdown's late disconnect persist must be a no-op.
	require.True(t, svc.persistTerminalDisconnected("term-race"))

	row, err := svc.Queries.GetTerminal(ctx, "term-race")
	require.NoError(t, err)
	assert.Contains(t, string(row.Screen), "[Terminal process exited (42) - Press Enter to restart or Ctrl+D to close]", "exit handler's notice text must survive")
	assert.NotContains(t, string(row.Screen), "Worker disconnected",
		"Shutdown must not append the worker-disconnected notice when the exit handler already finished")
}

func TestPersistTerminalOnExitSavesObservedNegativeStatus(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const terminalID = "observed-negative-status"
	startTestTerminal(t, svc, t.Context(), terminalID)
	testutil.FreezeTerminalOutput(t, svc.Terminals, terminalID)
	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte("previous output")))
	require.True(t, svc.persistTerminalOnExit(terminalID, -1))
	svc.Terminals.UpdateTitle(terminalID, "latest title")

	require.True(t, svc.persistTerminalOnExit(terminalID, -1))

	row, err := svc.Queries.GetTerminal(t.Context(), terminalID)
	require.NoError(t, err)
	assert.Contains(t, string(row.Screen), "[Terminal process exited (-1) - Press Enter to restart or Ctrl+D to close]", "an observed negative status must still render its exit notice")
	assert.Equal(t, "latest title", row.Title, "the latest snapshot must not be skipped")
}

func TestPersistTerminalDisconnectedKeepsItsOwnNotice(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const terminalID = "disconnect-notice"
	startTestTerminal(t, svc, t.Context(), terminalID)
	testutil.FreezeTerminalOutput(t, svc.Terminals, terminalID)
	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte("retained output")))

	require.True(t, svc.persistTerminalDisconnected(terminalID))
	require.True(t, svc.persistTerminalDisconnected(terminalID))

	row, err := svc.Queries.GetTerminal(t.Context(), terminalID)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(row.Screen), "Worker disconnected - Press Enter to restart or Ctrl+D to close"))
	assert.NotContains(t, string(row.Screen), "Terminal process exited (-1)")
	assert.False(t, svc.persistTerminalDisconnected("missing-terminal"))
}

// TestFormatTerminalExitedNotice exercises the formatter directly so a
// regression in the rendered digits — the part the user actually reads —
// surfaces here and not via the brittle string-search in higher-level
// tests.
func TestFormatTerminalExitedNotice(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		code int
		want string
	}{
		{name: "zero", code: 0, want: "[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]"},
		{name: "positive", code: 255, want: "[Terminal process exited (255) - Press Enter to restart or Ctrl+D to close]"},
		{name: "negative non-sentinel", code: -2, want: "[Terminal process exited (-2) - Press Enter to restart or Ctrl+D to close]"},
		{name: "negative one", code: -1, want: "[Terminal process exited (-1) - Press Enter to restart or Ctrl+D to close]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(new(terminalExitSnapshot).formatTerminalExitedNotice(tc.code))
			assert.Contains(t, got, tc.want, "rendered notice must contain the expected exit-code text")
			assert.True(t, bytes.HasSuffix([]byte(got), terminalExitedNoticeSuffix),
				"every notice must end with the idempotency suffix")
			// The notice is limited above and below by CRLFs so xterm
			// renders it on its own line(s).
			assert.True(t, strings.HasPrefix(got, "\r\n\r\n"))
			assert.True(t, strings.HasSuffix(got, "\r\n"))
		})
	}
}

func TestPersistTerminalOnExit_ResetsStickyModes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "term-tui-exit")
	testutil.FreezeTerminalOutput(t, svc.Terminals, "term-tui-exit")
	require.True(t, svc.Terminals.AppendOutput("term-tui-exit", []byte("before\r\n\x1b[?1049h\x1b[?1000h\x1b[?1006h\x1b[?2004h\x1b[>1u")))

	require.True(t, svc.persistTerminalOnExit("term-tui-exit", -1))

	row, err := svc.Queries.GetTerminal(ctx, "term-tui-exit")
	require.NoError(t, err)
	screen := string(row.Screen)
	resetIdx := strings.Index(screen, "\x1b[?1049l\x1b[?9;1000;1002;1003;1004;1006;1015;1016;2004;2026l\x1b[!p\x1b[<99u")
	noticeIdx := strings.Index(screen, "[Terminal process exited (-1) - Press Enter to restart or Ctrl+D to close]")
	require.GreaterOrEqual(t, resetIdx, 0, "persisted screen must include the mode reset sequence")
	require.Greater(t, noticeIdx, resetIdx, "mode reset must precede the exit notice")

	liveSnap, ok := svc.Terminals.SnapshotTerminal("term-tui-exit")
	require.True(t, ok)
	assert.False(t, strings.HasPrefix(string(liveSnap.Screen), "\x1b[?1049h"), "live mode tracker must no longer emit alt-screen prefix")
	assert.False(t, strings.HasPrefix(string(liveSnap.Screen), "\x1b[?1000h"), "live mode tracker must no longer emit mouse prefix")
}

func TestPersistTerminalDisconnected_ResetsStickyModes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "term-tui-disconnect")
	testutil.FreezeTerminalOutput(t, svc.Terminals, "term-tui-disconnect")
	require.True(t, svc.Terminals.AppendOutput("term-tui-disconnect", []byte("before\r\n\x1b[?1000h\x1b[?1006h\x1b[>1u")))

	require.True(t, svc.persistTerminalDisconnected("term-tui-disconnect"))

	row, err := svc.Queries.GetTerminal(ctx, "term-tui-disconnect")
	require.NoError(t, err)
	screen := string(row.Screen)
	resetIdx := strings.Index(screen, "\x1b[?1047l\x1b[?9;1000;1002;1003;1004;1006;1015;1016;2004;2026l\x1b[!p\x1b[<99u")
	noticeIdx := strings.Index(screen, "[Worker disconnected - Press Enter to restart or Ctrl+D to close]")
	require.GreaterOrEqual(t, resetIdx, 0, "disconnect snapshot must emit normal-screen mode reset")
	require.Greater(t, noticeIdx, resetIdx, "mode reset must precede the disconnect notice")
}

// TestRestartTerminal_StartupInProgress: a RestartTerminal that lands
// while a previous startup hasn't broadcast READY/FAILED yet must be
// rejected so two competing PTYs aren't both registered under the same
// id. The handler reads svc.TerminalStartup.status() — we seed a
// STARTING entry directly so we don't have to time a real startup.
func TestRestartTerminal_StartupInProgress(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	defer drainAllInFlight(svc)

	const id = "tm-startup-busy"
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: id, Cols: 80, Rows: 25, Shell: testutil.TestShell(), Screen: []byte{},
	}))

	entry := svc.TerminalStartup.begin(id, func() {})
	require.NotNil(t, entry)
	// begin() bumps the in-flight WaitGroup. cancelAndClear only deletes
	// the entry and runs the cancel — finishEntry() is the matching Done()
	// call. Without this, drainAllInFlight would block forever.
	defer func() {
		svc.TerminalStartup.cancelAndClear(id, keepWorktreeOnClose)
		svc.TerminalStartup.finishEntry(entry)
	}()

	dispatchRestart(d, id, w)
	require.Empty(t, w.responses)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code, "expected FailedPrecondition")
	assert.Contains(t, w.errors[0].message, "startup in progress")
}

type terminalStartupTitleRead struct {
	db.DBTX
	spawned  <-chan struct{}
	selected chan struct{}
	once     sync.Once
}

func (d *terminalStartupTitleRead) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	row := d.DBTX.QueryRowContext(ctx, query, args...)
	if strings.HasPrefix(query, "-- name: GetTerminalForReady") {
		select {
		case <-d.spawned:
			d.once.Do(func() { close(d.selected) })
		default:
		}
	}
	return row
}

// The rename must survive a startup that already read the original title.
func TestRestartTerminal_PreservesTitle(t *testing.T) {
	t.Parallel()

	svc, d, w := setupTestService(t, withRemoteIPC(&fakeRemoteIPC{}))
	defer drainAllInFlight(svc)
	ctx := testutil.DeadlineContext(t)
	spawned, finishSpawn, titleSelected := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(finishSpawn) }) }
	defer release()
	svc.Queries = db.New(&terminalStartupTitleRead{DBTX: svc.DB, spawned: spawned, selected: titleSelected})
	svc.startTerminalFn = func(ctx context.Context, opts terminal.Options, out terminal.OutputHandler, exit terminal.ExitHandler) error {
		if err := svc.Terminals.StartTerminal(ctx, opts, out, exit); err != nil {
			return err
		}
		close(spawned)
		select {
		case <-finishSpawn:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	terminalID := openTerminalViaRPC(t, svc, d, w, t.TempDir())

	const newTitle = "user-renamed: ~/dir"
	writer := newTestWriter()
	renameDone := make(chan struct{})
	func() {
		// The post-spawn read precedes the interruption check. Hold the
		// startup lock so the rename lands before that check can finish.
		svc.TerminalStartup.mu.Lock()
		defer svc.TerminalStartup.mu.Unlock()
		release()
		select {
		case <-titleSelected:
		case <-ctx.Done():
			t.Fatal("terminal startup did not read the title")
		}
		go func() {
			defer close(renameDone)
			dispatch(d, leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{TerminalId: terminalID, Title: newTitle}, writer)
		}()
		// RenameTerminal commits the DB + in-memory title before calling
		// publishTerminalState (which reads TerminalStartup.status under mu).
		// Wait for the rename commit before releasing TerminalStartup.mu so
		// the rename still lands strictly ahead of interruptionOf.
		testutil.AssertEventually(t, func() bool {
			meta, ok := svc.Terminals.GetMeta(terminalID)
			return ok && meta.Title == newTitle
		}, "rename must land before interruption check")
	}()
	select {
	case <-renameDone:
	case <-ctx.Done():
		t.Fatal("RenameTerminal did not finish")
	}
	require.Empty(t, writer.errors)
	svc.TerminalStartup.WaitForInFlight()

	exitTerminalAndWait(t, svc, d, terminalID, "")

	w4 := newTestWriter()
	dispatchRestart(d, terminalID, w4)
	require.Empty(t, w4.errors)
	testutil.AssertEventually(t, func() bool {
		return svc.Terminals.HasTerminal(terminalID) && !svc.Terminals.IsExited(terminalID)
	}, "respawn")

	// In-memory meta and DB row should both still carry the user title.
	meta, ok := svc.Terminals.GetMeta(terminalID)
	require.True(t, ok)
	assert.Equal(t, newTitle, meta.Title)
	row, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Equal(t, newTitle, row.Title)
}

// TestRestartTerminal_ShellResolution pins the single-tier resolution:
// the handler reads dbTerm.Shell, and a row with an empty shell is
// rejected (the OpenTerminal write path resolves the default shell
// up front, so an empty value here is a real bug we surface rather
// than mask).
func TestRestartTerminal_ShellResolution(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("uses db shell when no in-memory entry exists", func(t *testing.T) {
		svc, d, w := setupTestService(t, withRemoteIPC(&fakeRemoteIPC{}))
		defer drainAllInFlight(svc)
		const id = "tm-db-shell"
		require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
			ID: id, WorkingDir: t.TempDir(),
			Shell: testutil.TestShell(),
			Cols:  80, Rows: 25, Screen: []byte{},
		}))
		require.False(t, svc.Terminals.HasTerminal(id), "no in-memory entry pre-restart")

		dispatchRestart(d, id, w)
		require.Empty(t, w.errors)
		waitForTerminalSpawn(t, svc, id, "respawn")
		testutil.RegisterTerminalCleanup(t, svc.Terminals, id)

		// A successful respawn proves dbTerm.Shell propagated through to
		// the spawn — startWithScreenBuffer would have failed otherwise.
	})

	t.Run("rejects when db shell is empty", func(t *testing.T) {
		svc, d, w := setupTestService(t, withRemoteIPC(&fakeRemoteIPC{}))
		defer drainAllInFlight(svc)
		const id = "tm-no-shell"
		require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
			ID: id, WorkingDir: t.TempDir(),
			// Shell intentionally empty to mimic a row written by code
			// that forgot to plumb shell through. The handler must
			// reject rather than silently swap in a different binary.
			Cols: 80, Rows: 25, Screen: []byte{},
		}))

		dispatchRestart(d, id, w)
		require.Empty(t, w.responses)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
		assert.Contains(t, w.errors[0].message, "no shell")
		assert.False(t, svc.Terminals.HasTerminal(id), "no PTY should be spawned when shell is unresolved")
	})
}

type blockingTerminalRestartIPC struct {
	fakeRemoteIPC
	entered chan struct{}
	release <-chan struct{}
}

func (f *blockingTerminalRestartIPC) TerminalSpawning(info TerminalSpawnInfo) ([]string, func(), error) {
	close(f.entered)
	<-f.release
	return f.fakeRemoteIPC.TerminalSpawning(info)
}

func TestRestartTerminal_CloseDuringRestart(t *testing.T) {
	t.Parallel()

	ctx := testutil.WallClockContext(t)
	continueStart := make(chan struct{})
	release := sync.OnceFunc(func() { close(continueStart) })
	ipc := &blockingTerminalRestartIPC{entered: make(chan struct{}), release: continueStart}
	svc, d, w := setupTestService(t, withRemoteIPC(ipc))
	svc.EnableSemanticEvents()
	t.Cleanup(func() {
		svc.Shutdown()
		svc.FinalizeSemanticEvents(true)
	})
	defer drainAllInFlight(svc)
	defer release()

	const id = "tm-close-race"
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: id, WorkingDir: t.TempDir(),
		Shell: testutil.TestShell(),
		Cols:  80, Rows: 25, Screen: []byte{},
	}))
	journal := svc.semanticEvents.journal.Load()
	require.NotNil(t, journal)
	tab := eventjournal.Tab{Type: leapmuxv1.TabType_TAB_TYPE_TERMINAL, ID: id}
	_, initial, err := journal.Open(ctx, tab, nil)
	require.NoError(t, err)

	dispatchRestart(d, id, w)
	require.Empty(t, w.errors)
	select {
	case <-ipc.entered:
	case <-ctx.Done():
		t.Fatal("the admitted restart did not reach shell setup")
	}
	require.NoError(t, closeErr(svc.Queries.CloseTerminal(ctx, id)))
	release()

	svc.TerminalStartup.WaitForInFlight()
	assert.False(t, svc.Terminals.HasTerminal(id), "the restart must remove the PTY after the close")
	require.NoError(t, svc.Terminals.WaitForTabPublishers(ctx, id))
	reader, ready, err := journal.Open(ctx, tab, initial.GetCursor())
	require.NoError(t, err)
	page, _, err := reader.Read(ctx, ready.GetAfterSequence())
	require.NoError(t, err)
	require.NotEmpty(t, page)
	assert.NotNil(t, page[len(page)-1].GetRecord().GetFact().GetTerminalExit(), "the admitted PTY reached its exit handler")
}

func TestRestartTerminal_RejectsAClosedRowBeforeTheShellStarts(t *testing.T) {
	t.Parallel()
	ipc := &fakeRemoteIPC{}
	svc, d, w := setupTestService(t, withRemoteIPC(ipc))
	const id = "closed-terminal"
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: id, WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	require.NoError(t, closeErr(svc.Queries.CloseTerminal(t.Context(), id)))
	dispatchRestart(d, id, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeNotFound, w.errors[0].code)
	assert.Zero(t, ipc.count.Load())
	assert.False(t, svc.Terminals.HasTerminal(id))
}

func (f *fakeRemoteIPC) HoldDelegation(userid.UserID) func() { return func() {} }
func (f *fakeRemoteIPC) RewriteCallingAgent(userid.UserID, string, string, channel.CallingAgent) {
}

func TestRestartTerminalGuardsSelectedWorktree(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"running", "exit", "checkout before", "admin before", "checkout during", "admin during"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			ipc := &fakeRemoteIPC{}
			svc, d, w := setupTestService(t, withRemoteIPC(ipc))
			svc.GitRepos.Stop()
			ctx := testutil.WallClockContext(t)
			dir := addLinkedWorktree(t, initRepo(t), "topic")
			info, err := queryGitPathInfo(ctx, dir)
			require.NoError(t, err)
			exiting, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer drainAllInFlight(svc)
			defer release()
			if phase == "exit" {
				svc.startTerminalFn = func(ctx context.Context, opts terminal.Options, output terminal.OutputHandler, exit terminal.ExitHandler) error {
					return svc.Terminals.StartTerminal(context.WithoutCancel(ctx), opts, output, func(id string, code int) { close(exiting); <-resume; exit(id, code) })
				}
			}
			tab := openTerminalViaRPC(t, svc, d, w, info.TopLevel)
			svc.TerminalStartup.WaitForInFlight()
			saveSelectedTab(t, svc, tab, info)
			result := newTestWriter()
			if phase == "running" || phase == "exit" {
				before := listOneTerminal(t, d, tab).GetShellInstanceId()
				require.NotEmpty(t, before)
				if phase == "running" {
					run(t, dir, "git", "switch", "-c", "different")
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					dispatch(d, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{TerminalId: tab, ReplaceShellInstanceId: before}, result)
				}()
				if phase == "exit" {
					testutil.Receive(t, exiting, "shell exit")
					replaceGitDirectory(t, dir)
					release()
				}
				testutil.Receive(t, done, "restart dispatch")
				svc.TerminalStartup.WaitForInFlight()
				_, pending, _ := ipc.snapshot()
				if phase == "running" {
					assert.True(t, svc.Terminals.IsRunning(tab))
					assert.Equal(t, before, listOneTerminal(t, d, tab).GetShellInstanceId())
					assert.Equal(t, 1, pending)
					require.Len(t, result.errors, 1)
					require.Equal(t, codeFailedPrecondition, result.errors[0].code)
				} else {
					requireNoRejection(t, result)
					require.False(t, svc.Terminals.IsRunning(tab))
					require.Zero(t, pending)
				}
				return
			}
			svc.Terminals.StopTerminal(tab)
			require.NoError(t, svc.Terminals.WaitForExitContext(ctx, tab))
			target := dir
			if strings.HasPrefix(phase, "admin") {
				target = info.GitDir
			}
			if strings.HasSuffix(phase, "before") {
				replaceGitDirectory(t, target)
				dispatchRestart(d, tab, result)
				requireNoRejection(t, result)
				svc.TerminalStartup.WaitForInFlight()
				require.True(t, svc.Terminals.IsRunning(tab))
				return
			}
			mint := &blockingTerminalRestartIPC{entered: make(chan struct{}), release: resume}
			svc.ControlIPC = mint
			dispatchRestart(d, tab, result)
			requireNoRejection(t, result)
			testutil.Receive(t, mint.entered, "mint")
			replaceGitDirectory(t, target)
			release()
			svc.TerminalStartup.WaitForInFlight()
			require.False(t, svc.Terminals.IsRunning(tab))
			_, pending, executed := mint.snapshot()
			require.Zero(t, pending)
			require.Equal(t, 1, executed)
		})
	}
}

// A terminal whose shell cannot start needs another one. The terminal keeps the
// choice, also when the chosen shell fails too.
func TestRestartTerminal_ChoosesAnotherShellAfterAFailedStart(t *testing.T) {
	t.Parallel()
	svc, dispatcher, w := setupTestService(t)
	defer drainAllInFlight(svc)
	missing, otherMissing := filepath.Join(t.TempDir(), "missing-shell"), filepath.Join(t.TempDir(), "other-missing-shell")
	dir := canonicalRepoDir(t)
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		WorkingDir: dir, GitSetup: createWorktreeSetup("choose-shell", ""), Shell: missing,
	}, w)
	require.Empty(t, w.errors)
	terminalID := collectTerminalIDs(w)[0]
	svc.TerminalStartup.WaitForInFlight()

	restart := func(shell string) *leapmuxv1.TerminalInfo {
		t.Helper()
		writer := newTestWriter()
		dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
			TerminalId: terminalID, Cols: 80, Rows: 24, Shell: shell,
		}, writer)
		require.Empty(t, writer.errors)
		svc.TerminalStartup.WaitForInFlight()
		return listOneTerminal(t, dispatcher, terminalID)
	}
	const failed = leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED

	same := restart("")
	assert.Equal(t, failed, same.GetStatus())
	assert.Equal(t, missing, same.GetShell())
	other := restart(otherMissing)
	assert.Equal(t, failed, other.GetStatus())
	assert.Equal(t, otherMissing, other.GetShell())
	assert.Contains(t, restart("").GetStartupError(), "other-missing-shell", "a restart without a choice keeps the last one")

	started := restart(testutil.TestShell())
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY, started.GetStatus())
	assert.Equal(t, testutil.TestShell(), started.GetShell())
	assert.Empty(t, started.GetStartupError())
	assert.Equal(t, expectedWorktreePath(t, dir, "choose-shell"), started.GetWorkingDir())

	svc.Terminals.StopTerminal(terminalID)
	svc.Terminals.WaitForExit(terminalID)
	assert.Equal(t, testutil.TestShell(), restart("").GetShell())
}

func TestRestartTerminal_ReplacesARunningShellWithAnotherOne(t *testing.T) {
	t.Parallel()
	svc, dispatcher, opened := setupTestService(t)
	defer drainAllInFlight(svc)
	terminalID := openTerminalViaRPC(t, svc, dispatcher, opened, t.TempDir())
	svc.TerminalStartup.WaitForInFlight()
	before := listOneTerminal(t, dispatcher, terminalID)
	require.NotEmpty(t, before.GetShellInstanceId())
	chosen := filepath.Join(t.TempDir(), "chosen-shell")

	// A request without the instance ID must not change the shell of a terminal that runs.
	refused := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
		TerminalId: terminalID, Shell: chosen,
	}, refused)
	require.Len(t, refused.errors, 1)
	assert.Equal(t, before.GetShell(), listOneTerminal(t, dispatcher, terminalID).GetShell())

	replaced := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
		TerminalId: terminalID, Shell: chosen, ReplaceShellInstanceId: before.GetShellInstanceId(),
	}, replaced)
	require.Empty(t, replaced.errors)
	svc.TerminalStartup.WaitForInFlight()
	after := listOneTerminal(t, dispatcher, terminalID)
	assert.Equal(t, chosen, after.GetShell())
	assert.Contains(t, after.GetStartupError(), "chosen-shell", "the restart starts the chosen shell")
	assert.False(t, svc.Terminals.IsRunning(terminalID))
}

type failTerminalShellWrite struct{ db.DBTX }

func (d failTerminalShellWrite) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "UPDATE terminals SET shell") {
		return nil, sql.ErrConnDone
	}
	return d.DBTX.ExecContext(ctx, query, args...)
}

// A restart that cannot save the choice starts nothing, and leaves the terminal
// free for the next restart.
func TestRestartTerminal_ShellWriteFailureKeepsTheTerminalRestartable(t *testing.T) {
	t.Parallel()
	svc, dispatcher, opened := setupTestService(t)
	defer drainAllInFlight(svc)
	terminalID := openTerminalViaRPC(t, svc, dispatcher, opened, t.TempDir())
	svc.TerminalStartup.WaitForInFlight()
	svc.Terminals.StopTerminal(terminalID)
	svc.Terminals.WaitForExit(terminalID)
	shell := listOneTerminal(t, dispatcher, terminalID).GetShell()

	svc.Queries = db.New(failTerminalShellWrite{svc.DB})
	failed := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{
		TerminalId: terminalID, Shell: filepath.Join(t.TempDir(), "unsaved-shell"),
	}, failed)
	require.Len(t, failed.errors, 1)
	assert.Contains(t, failed.errors[0].message, "failed to save the chosen shell")
	unchanged := listOneTerminal(t, dispatcher, terminalID)
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED, unchanged.GetStatus())
	assert.Equal(t, shell, unchanged.GetShell())

	again := newTestWriter()
	dispatchRestart(dispatcher, terminalID, again)
	require.Empty(t, again.errors)
	svc.TerminalStartup.WaitForInFlight()
	assert.True(t, svc.Terminals.IsRunning(terminalID))
}
