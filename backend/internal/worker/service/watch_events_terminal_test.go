package service

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/terminput"
	"github.com/leapmux/leapmux/internal/util/testutil"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

// collectTerminalData drains all TerminalData events (snapshot or
// incremental) addressed to terminalID from w's stream buffer.
func collectTerminalData(t *testing.T, w *testResponseWriter, terminalID string) []*leapmuxv1.TerminalData {
	t.Helper()
	var out []*leapmuxv1.TerminalData
	for _, s := range w.streamsSnapshot() {
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		te := resp.GetTerminalEvent()
		if te == nil || te.GetTerminalId() != terminalID {
			continue
		}
		if d := te.GetData(); d != nil {
			out = append(out, d)
		}
	}
	return out
}

// TestWatchEvents_Terminal_ResubscribeWithCurrentOffset_NoDuplicate:
// a resubscribe with after_offset == the terminal's current cumulative
// offset produces one empty catch-up TerminalData frame with
// replay_complete=true and no duplicated bytes. The backend has nothing new
// to send, so the client's xterm receives no replayed bytes while still
// learning that catch-up is complete at currentOffset.
func TestWatchEvents_Terminal_ResubscribeWithCurrentOffset_NoDuplicate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "t-resub")

	require.NoError(t, svc.Terminals.SendInput("t-resub", terminput.Input{Data: []byte("echo resubscribe_test" + testutil.TestShellEnter())}))
	testutil.AssertEventually(t, func() bool {
		_, off, _, _ := svc.Terminals.ScreenSnapshotSince("t-resub", 0)
		return off > 0
	}, "initial shell output")

	// First subscribe: after_offset=0 delivers a cold-catch-up event with
	// the current screen contents and replay_complete=true.
	w1 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t-resub", AfterOffset: 0}},
	}, w1)

	var firstCatchUp *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		for _, data := range collectTerminalData(t, w1, "t-resub") {
			if data.GetReplayComplete() {
				firstCatchUp = data
				return true
			}
		}
		return false
	}, "first subscribe delivered the catch-up screen")
	require.NotNil(t, firstCatchUp)
	assert.Greater(t, firstCatchUp.GetEndOffset(), int64(0),
		"catch-up frame must carry the current screen offset")
	assert.True(t, firstCatchUp.GetReplayComplete(),
		"catch-up frame with bytes must set replay_complete=true")

	// Freeze the screen buffer before reading the head offset. cmd.exe keeps
	// emitting prompt-setup bytes (alt-screen, title bar, cursor toggles) for
	// hundreds of ms after start, so any wall-clock "settle" is racy on slow CI.
	currentOffset := testutil.FreezeTerminalOutput(t, svc.Terminals, "t-resub")
	require.Greater(t, currentOffset, int64(0))

	w2 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t-resub", AfterOffset: currentOffset}},
	}, w2)

	var datas []*leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		datas = collectTerminalData(t, w2, "t-resub")
		return len(datas) > 0
	}, "resubscribe with after_offset=current must emit one empty catch-up marker")
	require.Len(t, datas, 1,
		"resubscribe with after_offset=current must emit exactly one catch-up marker")
	assert.Empty(t, datas[0].GetData(),
		"resubscribe with after_offset=current must not replay bytes — the client already has them")
	assert.Equal(t, currentOffset, datas[0].GetEndOffset())
	assert.False(t, datas[0].GetIsSnapshot())
	assert.True(t, datas[0].GetReplayComplete())
}

// TestWatchEvents_Terminal_IncrementalDeltaAfterResubscribe: client
// subscribes, captures the offset, more output arrives, client
// resubscribes. The second subscribe's catch-up must contain EXACTLY
// the newly-written bytes (is_snapshot=false), not the whole buffer.
//
// Uses AppendOutput for deterministic bytes: SendInput + AssertEventually
// was racy because AssertEventually fires on the first byte the shell
// emits, leaving firstOffset mid-echo. AppendOutput writes synchronously
// under the ring mutex, so the marker is fully committed before we read
// the offset. Concurrent shell prompt bytes are fine — they're nameless
// and can't collide with the markers we assert on.
func TestWatchEvents_Terminal_IncrementalDeltaAfterResubscribe(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "t-delta")

	firstMarker := []byte("FIRST_CHUNK_MARKER_BYTES\r\n")
	require.True(t, svc.Terminals.AppendOutput("t-delta", firstMarker))

	_, firstOffset, _, _ := svc.Terminals.ScreenSnapshotSince("t-delta", 0)
	require.GreaterOrEqual(t, firstOffset, int64(len(firstMarker)))

	secondMarker := []byte("SECOND_CHUNK_MARKER_BYTES\r\n")
	require.True(t, svc.Terminals.AppendOutput("t-delta", secondMarker))

	// Resubscribe at firstOffset. Must receive an incremental delta with
	// is_snapshot=false containing only the new bytes.
	w2 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t-delta", AfterOffset: firstOffset}},
	}, w2)

	var delta *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		for _, data := range collectTerminalData(t, w2, "t-delta") {
			if data.GetReplayComplete() {
				delta = data
				return true
			}
		}
		return false
	}, "resubscribe delivered a catch-up event")
	require.NotNil(t, delta)
	assert.False(t, delta.GetIsSnapshot(),
		"in-window resume must NOT be flagged as snapshot — frontend would reset unnecessarily")
	assert.True(t, delta.GetReplayComplete())
	assert.Contains(t, string(delta.GetData()), string(secondMarker),
		"delta must contain the bytes the absent client missed")
	assert.NotContains(t, string(delta.GetData()), string(firstMarker),
		"delta must NOT re-send bytes the client already has")
}

// TestWatchEvents_Terminal_AltScreenRecoveryAfterRingWrap: the bug this
// whole feature exists to fix. A subscriber that joins (or rejoins)
// after the ring has wrapped past an alt-screen toggle must receive a
// snapshot whose first bytes re-establish alt screen. Without the
// prefix, xterm.reset() drops to main screen and replays bytes that
// assume alt screen — vim/less/htop render as garbage until the
// program repaints.
func TestWatchEvents_Terminal_AltScreenRecoveryAfterRingWrap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "t-altrecover")
	wantEndOffset := freezeAndInjectAltScreenPastRing(t, svc, "t-altrecover")

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t-altrecover", AfterOffset: 0}},
	}, w)

	var snap *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		for _, data := range collectTerminalData(t, w, "t-altrecover") {
			snap = data
			return true
		}
		return false
	}, "cold subscribe delivered the snapshot")
	require.NotNil(t, snap)
	require.True(t, snap.GetIsSnapshot(),
		"fell-behind cold subscribe must be a snapshot so the frontend resets first")
	assert.True(t, snap.GetReplayComplete())
	assert.True(t, bytes.HasPrefix(snap.GetData(), []byte(altScreenEnter)),
		"snapshot must lead with the alt-screen restore — without it, vim/less render garbage after the frontend's terminal.reset()")

	// The tracker prefix is synthesized; it must NOT inflate end_offset, which
	// is the byte counter the client resumes from. Exact, not a lower bound:
	// the PTY is stopped, so every byte in that counter is one this test wrote.
	assert.Equal(t, wantEndOffset, snap.GetEndOffset(),
		"end_offset reflects total bytes written, not the snapshot payload's length")
}

// altScreenEnter is the escape a full-screen program (vim, less, htop) writes
// to switch the terminal to its alternate screen. It is the toggle the
// modeTracker has to re-synthesize once it has scrolled out of the ring.
const altScreenEnter = "\x1b[?1049h"

// preToggleOutput stands in for output a terminal emitted before the user ran
// anything full-screen. A terminal in the wild always has some, and writing it
// here is what forces the offset the callers assert to be a RUNNING TOTAL
// rather than just the length of what this helper wrote last -- the two are
// indistinguishable when the counter happens to start at zero.
const preToggleOutput = "output that predates the toggle\r\n"

// freezeAndInjectAltScreenPastRing ends the terminal's PTY (see
// testutil.FreezeTerminalOutput -- an irreversible step, hence the name), then
// writes the alt-screen toggle followed by enough plain bytes to overwrite the
// retained ring. Returns the cumulative offset the screen buffer now sits at,
// which is what callers assert ListTerminals / WatchEvents report. Shared by
// service-layer tests that assert the modeTracker prefix appears on a snapshot
// taken AFTER the toggle has fallen out of the ring.
func freezeAndInjectAltScreenPastRing(t *testing.T, svc *Service, terminalID string) int64 {
	t.Helper()
	baseline := testutil.FreezeTerminalOutput(t, svc.Terminals, terminalID)

	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte(preToggleOutput)))
	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte(altScreenEnter)))
	// 110 KB > screenBufferSize (100 KB), so the toggle is guaranteed
	// out of the ring after this single write completes.
	filler := bytes.Repeat([]byte{'a'}, 110*1024)
	require.True(t, svc.Terminals.AppendOutput(terminalID, filler))
	// AppendOutput writes through synchronously and the PTY reader has drained,
	// so nothing else can advance the counter -- the arithmetic below is exact,
	// not a guess about which bytes have landed yet.
	return baseline + int64(len(preToggleOutput)+len(altScreenEnter)+len(filler))
}

// TestWatchEvents_Terminal_ColdSubscribeAfterRingWrap: when the backend's
// ring has wrapped, a cold subscriber (after_offset=0) receives a full
// screen snapshot with is_snapshot=true so the client resets its xterm
// rather than appending to possibly-stale state. Guards the fallen-behind
// branch of SnapshotSince in the WatchEvents handler.
func TestWatchEvents_Terminal_ColdSubscribeAfterRingWrap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "t-wrap")

	// Freeze before injecting. A live shell — especially Windows ConPTY —
	// keeps emitting mode/title sequences that leave modeTracker
	// non-default. SnapshotSince correctly prepends a restore prefix for
	// that state; leaving the PTY live races those bytes into the ring
	// fill and makes a naive len(data)<=ringSize assertion flake.
	baseline := testutil.FreezeTerminalOutput(t, svc.Terminals, "t-wrap")

	const ringSize = 100 * 1024 // matches terminal.screenBufferSize
	big := bytes.Repeat([]byte{'x'}, ringSize+50*1024)
	require.True(t, svc.Terminals.AppendOutput("t-wrap", big))
	wantEnd := baseline + int64(len(big))
	testutil.AssertEventually(t, func() bool {
		_, off, _, _ := svc.Terminals.ScreenSnapshotSince("t-wrap", 0)
		return off >= wantEnd
	}, "appended bytes arrived")

	// Cold subscribe — after_offset=0 is now well below the retained
	// window.
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "t-wrap", AfterOffset: 0}},
	}, w)

	var snap *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		for _, data := range collectTerminalData(t, w, "t-wrap") {
			snap = data
			return true
		}
		return false
	}, "cold subscribe delivered a catch-up event")
	require.NotNil(t, snap)
	assert.True(t, snap.GetIsSnapshot(),
		"fell-behind-ring cold subscribe must be flagged as snapshot so the frontend resets")
	assert.True(t, snap.GetReplayComplete())

	data := snap.GetData()
	// Retained ring is ringSize bytes. Fallen-behind snapshots may also
	// prepend a synthesized mode-restore prefix that does NOT count
	// toward end_offset, so len(data) can exceed ringSize (the failure
	// mode that used to flake this test on Windows at 102432 > 102400).
	require.GreaterOrEqual(t, len(data), ringSize)
	assert.True(t, bytes.HasSuffix(data, bytes.Repeat([]byte{'x'}, ringSize)),
		"snapshot body must be the retained ring (last %d injected bytes)", ringSize)
	assert.Equal(t, wantEnd, snap.GetEndOffset(),
		"end_offset is the cumulative counter, not truncated to the ring")
	assert.Greater(t, snap.GetEndOffset(), int64(ringSize),
		"end_offset reflects the cumulative counter, which is > ring size once the ring has wrapped")
}

// A replay of a terminal whose shell already exited states EXITED. The worker
// reports the exit itself; a replay that said READY would offer input to a
// shell that no longer runs.
func TestWatchEvents_Terminal_ReplayOfAnExitedTerminalStatesExited(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	// A row with no live shell: the manager holds no terminal for it.
	seedTerminal(t, svc, "exited-term")

	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: "exited-term",
		}},
	}, w)
	waitWatchUpdateAck(t, w)

	var status leapmuxv1.TerminalStatus
	require.Eventually(t, func() bool {
		for _, s := range w.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if sc := resp.GetTerminalEvent().GetStatusChange(); sc != nil {
				status = sc.GetStatus()
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "the catch-up replay must state the terminal's status")
	assert.Equal(t, leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED, status)
}

// replayTerminalCatchUp states the derived status in one TerminalStatusChange,
// with the startup error only on STARTUP_FAILED and the phase message only on
// STARTING. Every status deriveTerminalStatus answers is covered, so a status
// change that carried a field of another status, or lost its own, fails here.
func TestReplayTerminalCatchUpStatesTheDerivedStatus(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		setup       func(t *testing.T, svc *Service, id string) db.Terminal
		wantStatus  leapmuxv1.TerminalStatus
		wantError   string
		wantMessage string
	}{
		{
			name: "a startup in flight states its phase message",
			setup: func(t *testing.T, svc *Service, id string) db.Terminal {
				beginForTest(t, &svc.TerminalStartup.startupCore, id)
				svc.TerminalStartup.setMessage(id, "Starting zsh…")
				return db.Terminal{ID: id}
			},
			wantStatus:  leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING,
			wantMessage: "Starting zsh…",
		},
		{
			name: "a failed startup states the error from the registry",
			setup: func(t *testing.T, svc *Service, id string) db.Terminal {
				handle := beginForTest(t, &svc.TerminalStartup.startupCore, id)
				require.NotNil(t, handle)
				svc.TerminalStartup.setMessage(id, "Starting zsh…")
				svc.TerminalStartup.fail(handle, "spawn failed")
				return db.Terminal{ID: id}
			},
			wantStatus: leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
			wantError:  "spawn failed",
		},
		{
			name: "a failure that predates the worker states the persisted error",
			setup: func(*testing.T, *Service, string) db.Terminal {
				return db.Terminal{ID: "persisted-failure", StartupError: "fork: permission denied"}
			},
			wantStatus: leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED,
			wantError:  "fork: permission denied",
		},
		{
			name: "a running shell states READY",
			setup: func(t *testing.T, svc *Service, id string) db.Terminal {
				startTerminalWithOutputFn(t, svc, id)
				row, err := svc.Queries.GetTerminal(t.Context(), id)
				require.NoError(t, err)
				return row
			},
			wantStatus: leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY,
		},
		{
			name: "a row with no live shell states EXITED",
			setup: func(*testing.T, *Service, string) db.Terminal {
				return db.Terminal{ID: "no-shell"}
			},
			wantStatus: leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			svc, _, _ := setupTestService(t)
			row := tc.setup(t, svc, "term-replay")
			rec := terminalRecordFromDB(row)

			// Verify derived status and PrivateEvents TerminalStateLevel for all 5 states.
			derived := svc.derivedTerminalStatusEvent(&rec, false)
			require.NotNil(t, derived.GetStatusChange())
			assert.Equal(t, tc.wantStatus.String(), derived.GetStatusChange().GetStatus().String())
			assert.Equal(t, tc.wantError, derived.GetStatusChange().GetStartupError())
			assert.Equal(t, tc.wantMessage, derived.GetStatusChange().GetStartupMessage())
			assert.Nil(t, derived.GetStatusChange().GetGitStatus(), "a replayed status carries no git status")

			level := svc.terminalStateLevel(&rec, 0)
			assert.Equal(t, tc.wantStatus.String(), level.GetStatus().String())
			assert.Equal(t, tc.wantError, level.GetStartupError())
			assert.Equal(t, tc.wantMessage, level.GetStartupMessage())

			w := newTestWriter()
			svc.replayTerminalCatchUp(newReplaySink(w, 0, nil, nil), &leapmuxv1.WatchTerminalEntry{TerminalId: row.ID}, rec)

			wantOnWatch := tc.wantStatus == leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED ||
				tc.wantStatus == leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED
			if wantOnWatch {
				waitForWireTerminalStatuses(t, w, 1)
			} else {
				require.Eventually(t, func() bool { return terminalStatusQueues(svc) == 0 }, 30*time.Second, time.Millisecond)
			}

			var changes []*leapmuxv1.TerminalStatusChange
			for _, s := range w.streamsSnapshot() {
				var resp leapmuxv1.WatchEventsResponse
				require.NoError(t, proto.Unmarshal(s.GetPayload(), &resp))
				if sc := resp.GetTerminalEvent().GetStatusChange(); sc != nil {
					assert.Equal(t, row.ID, resp.GetTerminalEvent().GetTerminalId())
					changes = append(changes, sc)
				}
			}
			if !wantOnWatch {
				assert.Empty(t, changes, "WatchEvents suppresses %s status under Option 1b", tc.wantStatus)
				return
			}
			require.Len(t, changes, 1, "the replay states the status exactly once")
			assert.Equal(t, tc.wantStatus.String(), changes[0].GetStatus().String())
			assert.Equal(t, tc.wantError, changes[0].GetStartupError())
			assert.Equal(t, tc.wantMessage, changes[0].GetStartupMessage())
			assert.Nil(t, changes[0].GetGitStatus(), "a replayed status carries no git status")
		})
	}
}

// Every subscriber receives one TerminalData catch-up frame with
// replay_complete=true, including DB-only exited terminals that have no live
// PTY buffer in memory, regardless of screen_geometry.
func TestReplayTerminalCatchUp_DBOnlyTerminalSetsReplayComplete(t *testing.T) {
	t.Parallel()

	storedScreen := []byte("persisted screen output\r\n")
	storedLen := int64(len(storedScreen))

	cases := []struct {
		name           string
		rowScreen      []byte
		afterOffset    int64
		wantData       []byte
		wantEndOffset  int64
		wantIsSnapshot bool
	}{
		{
			name:           "cold subscribe replays persisted screen as snapshot",
			rowScreen:      storedScreen,
			afterOffset:    0,
			wantData:       storedScreen,
			wantEndOffset:  storedLen,
			wantIsSnapshot: true,
		},
		{
			name:           "caught-up subscribe sends empty frame with persisted end offset",
			rowScreen:      storedScreen,
			afterOffset:    storedLen,
			wantData:       nil,
			wantEndOffset:  storedLen,
			wantIsSnapshot: false,
		},
		{
			name:           "empty persisted screen at offset 0 sends empty caught-up marker",
			rowScreen:      nil,
			afterOffset:    0,
			wantData:       nil,
			wantEndOffset:  0,
			wantIsSnapshot: false,
		},
		{
			name:           "empty non-nil persisted screen at offset 0 sends empty caught-up marker",
			rowScreen:      []byte{},
			afterOffset:    0,
			wantData:       nil,
			wantEndOffset:  0,
			wantIsSnapshot: false,
		},
		{
			name:           "reconnect past persisted screen length preserves client scrollback",
			rowScreen:      storedScreen,
			afterOffset:    storedLen + 500,
			wantData:       nil,
			wantEndOffset:  storedLen + 500,
			wantIsSnapshot: false,
		},
		{
			name:           "reconnect with positive offset and empty persisted screen preserves client scrollback",
			rowScreen:      nil,
			afterOffset:    256,
			wantData:       nil,
			wantEndOffset:  256,
			wantIsSnapshot: false,
		},
		{
			name:           "reconnect with positive offset below persisted length preserves client scrollback",
			rowScreen:      storedScreen,
			afterOffset:    5,
			wantData:       nil,
			wantEndOffset:  5,
			wantIsSnapshot: false,
		},
		{
			name:           "negative offset replays persisted screen as snapshot",
			rowScreen:      storedScreen,
			afterOffset:    -1,
			wantData:       storedScreen,
			wantEndOffset:  storedLen,
			wantIsSnapshot: true,
		},
	}

	for _, screenGeometry := range []bool{false, true} {
		modeName := "screen_geometry=false"
		if screenGeometry {
			modeName = "screen_geometry=true"
		}
		t.Run(modeName, func(t *testing.T) {
			t.Parallel()
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					svc, _, _ := setupTestService(t)
					w := newTestWriter()
					row := terminalRecord{ID: "db-only-term", Screen: tc.rowScreen}
					svc.replayTerminalCatchUp(newReplaySink(w, 0, nil, nil), &leapmuxv1.WatchTerminalEntry{
						TerminalId:     row.ID,
						AfterOffset:    tc.afterOffset,
						ScreenGeometry: screenGeometry,
					}, row)

					datas := collectTerminalData(t, w, row.ID)
					require.Len(t, datas, 1)
					assert.Equal(t, tc.wantData, datas[0].GetData())
					assert.Equal(t, tc.wantEndOffset, datas[0].GetEndOffset())
					assert.Equal(t, tc.wantIsSnapshot, datas[0].GetIsSnapshot())
					assert.True(t, datas[0].GetReplayComplete())
					if screenGeometry {
						assert.NotNil(t, datas[0].GetScreenTimeline())
					} else {
						assert.Nil(t, datas[0].GetScreenTimeline())
					}
				})
			}
		})
	}
}

// Geometry-aware WatchEvents catch-up frames for live terminals set
// replay_complete=true and include a non-nil ScreenTimeline on both cold
// subscribes and caught-up resubscribes.
func TestWatchEvents_Terminal_ScreenGeometryCatchUpSetsReplayComplete(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	startTestTerminal(t, svc, ctx, "t-geom-replay")

	baseline := testutil.FreezeTerminalOutput(t, svc.Terminals, "t-geom-replay")
	marker := []byte("SCREEN_GEOMETRY_REPLAY_MARKER\r\n")
	require.True(t, svc.Terminals.AppendOutput("t-geom-replay", marker))
	wantOffset := baseline + int64(len(marker))

	// Cold subscribe with ScreenGeometry=true.
	w1 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId:     "t-geom-replay",
			AfterOffset:    0,
			ScreenGeometry: true,
		}},
	}, w1)

	var cold *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		datas := collectTerminalData(t, w1, "t-geom-replay")
		if len(datas) == 0 {
			return false
		}
		cold = datas[0]
		return true
	}, "cold ScreenGeometry=true subscribe delivered catch-up frame")
	require.NotNil(t, cold)
	assert.True(t, cold.GetReplayComplete())
	require.NotNil(t, cold.GetScreenTimeline())
	require.NotNil(t, cold.GetScreenTimeline().GetBase())
	assert.Equal(t, wantOffset, cold.GetEndOffset())
	assert.Contains(t, string(cold.GetData()), string(marker))

	epoch := cold.GetScreenTimeline().GetBase().GetEpoch()
	revision := cold.GetScreenTimeline().GetBase().GetRevision()
	if changes := cold.GetScreenTimeline().GetChanges(); len(changes) > 0 {
		last := changes[len(changes)-1]
		epoch = last.GetEpoch()
		revision = last.GetRevision()
	}

	// Caught-up resubscribe at wantOffset preserves offset with empty data.
	w2 := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId:            "t-geom-replay",
			AfterOffset:           wantOffset,
			ScreenGeometry:        true,
			ScreenEpoch:           epoch,
			AfterGeometryRevision: revision,
		}},
	}, w2)

	var resumed *leapmuxv1.TerminalData
	testutil.AssertEventually(t, func() bool {
		datas := collectTerminalData(t, w2, "t-geom-replay")
		if len(datas) == 0 {
			return false
		}
		resumed = datas[0]
		return true
	}, "caught-up ScreenGeometry=true resubscribe delivered catch-up frame")
	require.NotNil(t, resumed)
	assert.True(t, resumed.GetReplayComplete())
	require.NotNil(t, resumed.GetScreenTimeline())
	require.NotNil(t, resumed.GetScreenTimeline().GetBase())
	assert.Empty(t, resumed.GetData())
	assert.False(t, resumed.GetIsSnapshot())
	assert.Equal(t, wantOffset, resumed.GetEndOffset())
}

// replayTerminalCatchUp with ScreenGeometry=false uses the live terminal buffer
// even when zero bytes have been buffered yet, and does not fall back to a
// stale persisted DB row.Screen.
func TestReplayTerminalCatchUp_LiveTrackedZeroBytesDoesNotFallBackToDBScreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ConPTY emits terminal-setup bytes before the shell writes; zero-byte live PTY test is POSIX-only")
	}
	t.Parallel()

	svc, _, _ := setupTestService(t)
	const id = "t-live-zero-bytes"
	workingDir := t.TempDir()
	silentShell := filepath.Join(t.TempDir(), "silent-shell")
	testutil.WriteExecutable(t, silentShell, "#!/bin/sh\nexec cat >/dev/null\n")

	require.NoError(t, svc.Terminals.StartTerminal(t.Context(), terminal.Options{
		ID:         id,
		Shell:      silentShell,
		WorkingDir: workingDir,
		Cols:       80,
		Rows:       24,
	}, func(terminal.Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, id)

	data, endOffset, isSnapshot, ok := svc.Terminals.ScreenSnapshotSince(id, 0)
	require.True(t, ok, "precondition: terminal must be tracked in the manager")
	require.Nil(t, data, "precondition: silent shell must buffer zero bytes")
	require.Zero(t, endOffset)
	require.False(t, isSnapshot)

	w := newTestWriter()
	row := terminalRecord{
		ID:     id,
		Screen: []byte("stale persisted screen from prior session\r\n"),
	}
	svc.replayTerminalCatchUp(newReplaySink(w, 0, nil, nil), &leapmuxv1.WatchTerminalEntry{
		TerminalId:     id,
		AfterOffset:    0,
		ScreenGeometry: false,
	}, row)

	datas := collectTerminalData(t, w, id)
	require.Len(t, datas, 1)
	assert.Nil(t, datas[0].GetData(), "live tracked terminal with zero buffered bytes must not fall back to row.Screen")
	assert.Zero(t, datas[0].GetEndOffset())
	assert.False(t, datas[0].GetIsSnapshot())
	assert.True(t, datas[0].GetReplayComplete())
	assert.Nil(t, datas[0].GetScreenTimeline())
}
