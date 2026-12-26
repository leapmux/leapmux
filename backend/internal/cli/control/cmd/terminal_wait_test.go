package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"google.golang.org/protobuf/proto"
)

const (
	terminalReady         = leapmuxv1.TerminalStatus_TERMINAL_STATUS_READY
	terminalExited        = leapmuxv1.TerminalStatus_TERMINAL_STATUS_EXITED
	terminalStarting      = leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTING
	terminalStartupFailed = leapmuxv1.TerminalStatus_TERMINAL_STATUS_STARTUP_FAILED
)

// screenInfo is the record of terminal t-1 whose retained bytes are screen.
func screenInfo(cols, rows uint32, screen string) *leapmuxv1.TerminalInfo {
	return &leapmuxv1.TerminalInfo{
		TerminalId: "t-1", Cols: cols, Rows: rows, Screen: []byte(screen),
		ScreenEndOffset: int64(len(screen)), Status: terminalReady,
	}
}

// containing matches a line that holds text.
func containing(t *testing.T, text string) lineMatcher {
	t.Helper()
	match, err := textMatcher(text)
	require.NoError(t, err)
	return match
}

// matching matches a line that pattern matches.
func matching(t *testing.T, pattern string) lineMatcher {
	t.Helper()
	match, err := regexMatcher(pattern)
	require.NoError(t, err)
	return match
}

// matchingWhen matches the whole of each line for which holds returns true.
func matchingWhen(holds func(line string) bool) lineMatcher {
	return func(line string) iter.Seq2[int, int] {
		return func(yield func(int, int) bool) {
			if holds(line) {
				yield(0, len(line))
			}
		}
	}
}

// newTestEmulator starts a screen emulator of cols by rows over screen.
func newTestEmulator(t *testing.T, cols, rows uint32, screen string) *screenEmulator {
	t.Helper()
	em, err := newScreenEmulator(screenInfo(cols, rows, screen))
	require.NoError(t, err)
	t.Cleanup(em.dispose)
	return em
}

// newTestScreen starts a screen watch of cols by rows over screen.
func newTestScreen(t *testing.T, cols, rows uint32, screen string, match lineMatcher) *screenWatch {
	t.Helper()
	w, err := newScreenWatch(screenInfo(cols, rows, screen), match, false)
	require.NoError(t, err)
	t.Cleanup(w.dispose)
	return w
}

// requireCheck checks the screen and returns the line that matched, or ""
// when none did.
func requireCheck(t *testing.T, w *screenWatch) string {
	t.Helper()
	line, ok, err := w.check()
	require.NoError(t, err)
	if !ok {
		return ""
	}
	return line
}

func requireWrite(t *testing.T, w interface{ write([]byte) error }, data string) {
	t.Helper()
	require.NoError(t, w.write([]byte(data)))
}

func dataEvent(data string, endOffset int64, snapshot bool) *leapmuxv1.TerminalEvent {
	return &leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_Data{
		Data: &leapmuxv1.TerminalData{Data: []byte(data), EndOffset: endOffset, IsSnapshot: snapshot},
	}}
}

func closedEvent(code int32) *leapmuxv1.TerminalEvent {
	return &leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_Closed{
		Closed: &leapmuxv1.TerminalClosed{ExitCode: &code},
	}}
}

func statusEvent(status leapmuxv1.TerminalStatus, startupError string) *leapmuxv1.TerminalEvent {
	return &leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_StatusChange{
		StatusChange: &leapmuxv1.TerminalStatusChange{Status: status, StartupError: startupError},
	}}
}

func statusEventWithExitCode(status leapmuxv1.TerminalStatus, code int32) *leapmuxv1.TerminalEvent {
	return &leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_StatusChange{
		StatusChange: &leapmuxv1.TerminalStatusChange{Status: status, ExitCode: &code},
	}}
}

func TestTerminalWaitSpec_RefusesACommandLineWithoutOneCondition(t *testing.T) {
	clearRemoteEnv(t)
	id := fullTestID("term-1")
	cases := []struct {
		name  string
		args  []string
		wants string
	}{
		{"no condition", nil, "missing the condition"},
		{"text and regex", []string{"--text", "a", "--regex", "b"}, "exclude each other"},
		{"exit and text", []string{"--exit", "--text", "a"}, "--exit takes no --text"},
		{"exit and regex", []string{"--exit", "--regex", "a"}, "--exit takes no --text"},
		{"an empty text", []string{"--text", ""}, "--text is empty"},
		{"a text with a line break", []string{"--text", "a\nb"}, "line break"},
		{"a text with a carriage return", []string{"--text", "a\rb"}, "line break"},
		{"an empty regex", []string{"--regex", ""}, "--regex is empty"},
		{"a regex that does not compile", []string{"--regex", "a("}, "does not compile"},
		{"a regex that matches an empty line", []string{"--regex", "^x*$"}, "matches an empty line"},
		{"a negative timeout", []string{"--exit", "--timeout", "-1s"}, "--timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"terminal", "wait", id, "--hub", "https://stub.invalid"}, tc.args...)
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.wants)
		})
	}
}

func TestTextMatcher_MatchesASubstringOfOneLine(t *testing.T) {
	t.Parallel()
	match := containing(t, "PASS")
	assert.True(t, match.matches("--- PASS: TestX"))
	assert.False(t, match.matches("--- pass: TestX"), "the match is case sensitive")
	assert.False(t, match.matches(""))
}

func TestRegexMatcher_AnchorsAtTheEndsOfTheLine(t *testing.T) {
	t.Parallel()
	match := matching(t, "^DONE$")
	assert.True(t, match.matches("DONE"))
	assert.False(t, match.matches("$ make; echo DONE"), "the echoed command line does not match")
}

func TestNewScreenWatch_RefusesAScreenWithoutASize(t *testing.T) {
	t.Parallel()
	_, err := newScreenWatch(screenInfo(0, 24, ""), containing(t, "x"), false)
	assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
	assert.Contains(t, err.Error(), "no size")
}

func TestNewScreenWatch_RefusesNilMatcher(t *testing.T) {
	t.Parallel()
	_, err := newScreenWatch(screenInfo(80, 24, ""), nil, false)
	require.Error(t, err)
	assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
}

func TestNewScreenWatch_RefusesAScreenTooLargeToRender(t *testing.T) {
	_, err := newScreenWatch(screenInfo(maxTerminalDimension+1, 24, ""), containing(t, "x"), false)
	assert.Contains(t, err.Error(), "too large to render")
	_, err = newScreenWatch(screenInfo(5000, 5000, ""), containing(t, "x"), false)
	assert.Contains(t, err.Error(), "too large to render", "the scrollback counts in the cells that a render allocates")
	assert.Empty(t, cli.FromError(err).Hints, "a wait has no --raw to point at")
}

// A wait reads the record of the terminal: the exit code of a shell that
// ended, the failure of a shell that did not start, or the status of a shell
// that runs.
func TestTerminalWaiterRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		spec    terminalWaitSpec
		record  *leapmuxv1.TerminalInfo
		outcome terminalWaitOutcome
		done    bool
		want    terminalWaitResult
	}{
		"a wait for exit, a shell that ended with a code": {
			exitSpec, &leapmuxv1.TerminalInfo{Status: terminalExited, ExitCode: int32Ptr(0)},
			terminalWaitHeld, true, terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, ExitCode: int32Ptr(0), mode: terminalWaitExit},
		},
		"a wait for exit, a record of an older Worker": {
			exitSpec, &leapmuxv1.TerminalInfo{Status: terminalExited},
			terminalWaitHeld, true, terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, mode: terminalWaitExit},
		},
		"a wait for text, a shell that a signal ended": {
			terminalWaitSpec{}, &leapmuxv1.TerminalInfo{Status: terminalExited, ExitCode: int32Ptr(-1)},
			terminalWaitShellEnded, true, terminalWaitResult{ID: "t-1", Status: "exited", ExitCode: int32Ptr(-1)},
		},
		"a running shell": {
			exitSpec, &leapmuxv1.TerminalInfo{Status: terminalReady},
			0, false, terminalWaitResult{ID: "t-1", Status: "ready", mode: terminalWaitExit},
		},
		"a shell that failed to start": {
			exitSpec, &leapmuxv1.TerminalInfo{Status: terminalStartupFailed, StartupError: "no shell"},
			terminalWaitStartupFailed, true, terminalWaitResult{ID: "t-1", Status: "startup_failed", StartupError: "no shell", mode: terminalWaitExit},
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTerminalWaiter("t-1", tc.spec)
			outcome, done := w.record(tc.record)
			assert.Equal(t, tc.outcome, outcome)
			assert.Equal(t, tc.done, done)
			assert.Equal(t, tc.want, w.result)
		})
	}
}

// The result keeps a copy of the exit code, so a later change of the record
// does not change what the command prints.
func TestTerminalWaiterRecord_CopiesTheExitCode(t *testing.T) {
	t.Parallel()
	record := &leapmuxv1.TerminalInfo{Status: terminalExited, ExitCode: int32Ptr(3)}
	w := newTerminalWaiter("t-1", exitSpec)
	w.record(record)
	*record.ExitCode = 9
	assert.Equal(t, int32Ptr(3), w.result.ExitCode)
}

func TestScreenWatch_MatchesTheScreenAtTheStart(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 80, 24, "ok  \r\nbuild ok\r\n$ ", containing(t, "build"))
	assert.Equal(t, "build ok", requireCheck(t, w))
}

func TestScreenWatch_MatchesATextThatArrivesInTwoChunks(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 80, 24, "$ ", containing(t, "PASS"))
	requireWrite(t, w, "PA")
	assert.Empty(t, requireCheck(t, w))
	// An escape sequence splits the word too, and the screen shows no trace of it.
	requireWrite(t, w, "\x1b[1;32mS\x1b[0")
	assert.Empty(t, requireCheck(t, w))
	requireWrite(t, w, "mS\r\n")
	assert.Equal(t, "$ PASS", requireCheck(t, w))
}

func TestScreenWatch_DropsTheTrailingBlanksOfALine(t *testing.T) {
	w := newTestScreen(t, 80, 24, "", matching(t, `^\$$`))
	requireWrite(t, w, "$ ")
	assert.Equal(t, "$", requireCheck(t, w), "a line loses its trailing blanks, as terminal read prints it")
}

func TestScreenWatch_JoinsALineThatTheTerminalWrapped(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 10, 5, "", matching(t, `^0123456789abcdefghij$`))
	requireWrite(t, w, "0123456789abcdefghij\r\n")
	assert.Equal(t, "0123456789abcdefghij", requireCheck(t, w))
}

func TestScreenWatch_JoinsAWideCharacterThatMovedToTheNextRow(t *testing.T) {
	w := newTestScreen(t, 5, 5, "", containing(t, "abcd漢"))
	// The wide character takes two cells and only one is left on the row, so
	// it moves to the next row and leaves the last cell empty.
	requireWrite(t, w, "abcd漢x\r\n")
	assert.Equal(t, "abcd漢x", requireCheck(t, w))
}

func TestScreenWatch_MatchesALineThatScrolledOffWithinOneChunk(t *testing.T) {
	w := newTestScreen(t, 20, 3, "$ run\r\n", containing(t, "MARK"))
	requireWrite(t, w, "MARK\r\n1\r\n2\r\n3\r\n4\r\n5\r\n")
	assert.Equal(t, "MARK", requireCheck(t, w))
}

func TestScreenWatch_IgnoresTheScrollbackFromBeforeTheWait(t *testing.T) {
	w := newTestScreen(t, 20, 3, "OLD\r\n1\r\n2\r\n3\r\n$ ", containing(t, "OLD"))
	assert.Empty(t, requireCheck(t, w), "OLD scrolled off before the wait began")
	requireWrite(t, w, "4\r\n5\r\n")
	assert.Empty(t, requireCheck(t, w))
	requireWrite(t, w, "OLD again\r\n")
	assert.Equal(t, "OLD again", requireCheck(t, w))
}

func TestScreenWatch_ReadsALineAboveTheScreenOnce(t *testing.T) {
	var read []string
	w := newTestScreen(t, 20, 3, "", matchingWhen(func(line string) bool {
		read = append(read, line)
		return false
	}))
	requireWrite(t, w, "a\r\nb\r\nc\r\nd\r\ne")
	requireCheck(t, w)
	assert.Equal(t, []string{"e", "d", "c", "b", "a"}, read, "the first check reads the screen and the rows that scrolled above it")
	read = nil
	requireCheck(t, w)
	assert.Equal(t, []string{"e", "d", "c"}, read, "the next check reads the screen alone")
}

func TestScreenWatch_ReadsTheAlternateScreen(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 20, 5, "PROMPT\r\n", containing(t, "MENU"))
	requireWrite(t, w, "\x1b[?1049h\x1b[HMENU")
	assert.Equal(t, "MENU", requireCheck(t, w))
}

func TestScreenWatch_ReadsTheNormalScreenAfterTheAlternateOne(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 20, 5, "", containing(t, "back"))
	requireWrite(t, w, "\x1b[?1049h\x1b[Hfull screen")
	assert.Empty(t, requireCheck(t, w))
	requireWrite(t, w, "\x1b[?1049lback\r\n")
	assert.Equal(t, "back", requireCheck(t, w))
}

func TestScreenWatch_CountsEveryLineAfterAFullReset(t *testing.T) {
	// The screen starts below two rows of scrollback, so the boundary is not
	// the first row.
	w := newTestScreen(t, 20, 3, "a\r\nb\r\nc\r\nd\r\n", containing(t, "NEW"))
	requireWrite(t, w, "\x1bcNEW\r\n1\r\n2\r\n3\r\n")
	assert.Equal(t, "NEW", requireCheck(t, w), "a line that scrolled off after the reset counts")
}

func TestScreenWatch_FollowsAClearOfTheScrollback(t *testing.T) {
	w := newTestScreen(t, 20, 3, "OLD\r\n1\r\n2\r\n3\r\n", containing(t, "OLD"))
	// Erase the screen and the scrollback, as the clear command does. The rows
	// move up, and the boundary moves with them.
	requireWrite(t, w, "\x1b[H\x1b[2J\x1b[3J")
	assert.Empty(t, requireCheck(t, w))
	requireWrite(t, w, "OLD news\r\n")
	assert.Equal(t, "OLD news", requireCheck(t, w))
}

func TestScreenWatch_ResetReplacesTheWholeState(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 20, 5, "", containing(t, "SNAP"))
	require.NoError(t, w.reset([]byte("SNAP\r\n$ ")))
	assert.Equal(t, "SNAP", requireCheck(t, w))
}

func TestScreenWatch_ReturnsTheLowestLineThatMatches(t *testing.T) {
	t.Parallel()
	w := newTestScreen(t, 20, 5, "ok 1\r\nok 2\r\n", containing(t, "ok"))
	assert.Equal(t, "ok 2", requireCheck(t, w))
}

func TestScreenWatch_StopsScanningAfterLowestMatch(t *testing.T) {
	t.Run("plain lines", func(t *testing.T) {
		var seen []string
		w := newTestScreen(t, 20, 4, "top\r\nok 1\r\nok 2\r\ntail", matchingWhen(func(line string) bool {
			seen = append(seen, line)
			return strings.Contains(line, "ok")
		}))
		assert.Equal(t, "ok 2", requireCheck(t, w))
		assert.Equal(t, []string{"tail", "ok 2"}, seen, "scanning stops as soon as the lowest matching line is found")
	})

	t.Run("wrapped lines", func(t *testing.T) {
		var seen []string
		w := newTestScreen(t, 6, 5, "top\r\n0123456789\r\ntail", matchingWhen(func(line string) bool {
			seen = append(seen, line)
			return strings.Contains(line, "0123456789")
		}))
		assert.Equal(t, "0123456789", requireCheck(t, w))
		assert.Equal(t, []string{"", "tail", "0123456789"}, seen)
	})
}

func screenItems(items ...screenFeedItem) <-chan screenFeedItem {
	ch := make(chan screenFeedItem, len(items))
	for _, item := range items {
		ch <- item
	}
	return ch
}

func eventItem(te *leapmuxv1.TerminalEvent) screenFeedItem {
	return screenFeedItem{event: te}
}

func textSpec(t *testing.T, text string) terminalWaitSpec {
	return terminalWaitSpec{match: containing(t, text), condition: `the text "` + text + `"`}
}

func awaitScreenText(ctx context.Context, clock quartz.Clock, items <-chan screenFeedItem, screen *screenWatch, w *terminalWaiter) (terminalWaitResult, terminalWaitOutcome, error) {
	return awaitScreen(ctx, clock, items, &screen.screenEmulator, w, screenTextCheck(screen, w))
}

func TestAwaitScreenText_EndsWhenTheOutputShowsTheText(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "PASS")
	screen := newTestScreen(t, 80, 24, "$ ", spec.match)
	items := screenItems(
		eventItem(statusEvent(terminalReady, "")),
		eventItem(dataEvent("make test\r\n", 12, false)),
		eventItem(dataEvent("--- PA", 18, false)),
		eventItem(dataEvent("SS: TestX\r\n", 29, false)),
	)
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "ready", Reached: true, Line: "--- PASS: TestX"}, result)
}

func TestAwaitScreenTextUsesTheGeometryBeforeNewOutput(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "READY")
	screen := newTestScreen(t, 6, 2, "", spec.match)
	base := &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 6, Rows: 2}
	resize := &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 2, Cols: 12, Rows: 2}
	const output = "\x1b[1;8HREADY\x1b[2;1HNOPE"
	data := dataEvent(output, int64(len(output)), false)
	data.GetData().ScreenEpoch, data.GetData().GeometryRevision = "screen", 2
	items := screenItems(
		eventItem(&leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_Data{Data: &leapmuxv1.TerminalData{
			IsSnapshot: true, ScreenTimeline: &leapmuxv1.TerminalScreenTimeline{Base: base},
		}}}),
		eventItem(&leapmuxv1.TerminalEvent{TerminalId: "t-1", Event: &leapmuxv1.TerminalEvent_ScreenGeometry{ScreenGeometry: resize}}),
		eventItem(data),
		eventItem(statusEvent(terminalExited, "")),
	)
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Contains(t, result.Line, "READY")
}

func TestScreenResizePreservesTheEligibleCellsOfAWrappedLine(t *testing.T) {
	t.Parallel()
	screen := newTestScreen(t, 4, 2, "0123456789AB\r\nP", matching(t, `^89AB$`))
	assert.Equal(t, "89AB", requireCheck(t, screen))
	screen.position.epoch, screen.position.revision = "screen", 1
	require.NoError(t, screen.applyScreenGeometry(&leapmuxv1.TerminalScreenGeometry{
		Epoch: "screen", Revision: 2, Offset: screen.position.offset, Cols: 12, Rows: 2,
	}, true))
	assert.Equal(t, "89AB", requireCheck(t, screen))
	screen.match = matching(t, `^0123456789AB$`)
	assert.Empty(t, requireCheck(t, screen))
	screen.match = matching(t, `^READY$`)
	requireWrite(t, screen, "\x1b[2J\x1b[1;1HREADY")
	assert.Equal(t, "READY", requireCheck(t, screen))
}

func TestScreenTimelineReplaysSeveralResizesAtOneOffset(t *testing.T) {
	screen := newTestScreen(t, 6, 2, "", containing(t, "READY"))
	const output = "\x1b[1;8HREADY\x1b[2;1HNOPE"
	require.NoError(t, screen.replayScreenTimeline(&leapmuxv1.TerminalData{
		IsSnapshot: true,
		Data:       []byte(output),
		EndOffset:  int64(len(output)),
		ScreenTimeline: &leapmuxv1.TerminalScreenTimeline{
			Base: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 6, Rows: 2},
			Changes: []*leapmuxv1.TerminalScreenGeometry{
				{Epoch: "screen", Revision: 2, Cols: 9, Rows: 2},
				{Epoch: "screen", Revision: 3, Cols: 12, Rows: 2},
			},
		},
	}, nil))
	assert.Contains(t, requireCheck(t, screen), "READY")
	assert.Equal(t, terminalScreenPosition{epoch: "screen", revision: 3, offset: int64(len(output))}, screen.position)
}

func TestScreenWatchReportsGeometryThatCannotReconstructRetainedBytes(t *testing.T) {
	t.Parallel()
	info := screenInfo(12, 2, "READY")
	info.ScreenTimeline = &leapmuxv1.TerminalScreenTimeline{
		Base:        &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Offset: 5, Revision: 2, Cols: 12, Rows: 2},
		StartOffset: 5,
	}
	screen, err := newScreenWatch(info, containing(t, "READY"), false)
	if screen != nil {
		defer screen.dispose()
	}
	require.Error(t, err)
	assert.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code)
}

func TestAwaitScreenTextChecksContinuationBeforeAResize(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "READY")
	screen := newTestScreen(t, 6, 2, "", spec.match)
	screen.position = terminalScreenPosition{epoch: "screen", revision: 1}
	const before = "READY"
	body := before + "\x1b[2J\x1b[1;1HNOPE"
	continuation := dataEvent(body, int64(len(body)), false)
	continuation.GetData().ScreenTimeline = &leapmuxv1.TerminalScreenTimeline{
		Base: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 6, Rows: 2},
		Changes: []*leapmuxv1.TerminalScreenGeometry{
			{Epoch: "screen", Offset: int64(len(before)), Revision: 2, Cols: 12, Rows: 2},
		},
	}
	items := screenItems(eventItem(continuation), eventItem(closedEvent(17)))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, "READY", result.Line)
}

func TestAwaitScreenText_ReplaysASnapshotFromScratch(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "ready")
	screen := newTestScreen(t, 80, 24, "$ ", spec.match)
	items := screenItems(eventItem(dataEvent("server ready\r\n", 14, true)))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, "server ready", result.Line)
}

// sideEvents are TerminalEvent frames that carry no output and no status
// transition that ends a wait.
func sideEvents() []*leapmuxv1.TerminalEvent {
	return []*leapmuxv1.TerminalEvent{
		{TerminalId: "t-1"},
		statusEvent(leapmuxv1.TerminalStatus_TERMINAL_STATUS_UNSPECIFIED, ""),
	}
}

// An event that carries no output and no change of the shell neither ends a
// wait for text nor changes its result.
func TestAwaitScreenText_GoesOnAfterTheEventsThatCarryNoOutput(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "PASS")
	screen := newTestScreen(t, 80, 24, "$ ", spec.match)
	var items []screenFeedItem
	for _, te := range sideEvents() {
		items = append(items, eventItem(te))
	}
	items = append(items, eventItem(dataEvent("PASS\r\n", 6, false)))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), screenItems(items...), screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: terminalStatusUnknown, Reached: true, Line: "$ PASS"}, result)
}

func TestAwaitScreenText_EndsWithoutTheConditionWhenTheShellExits(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "PASS")
	screen := newTestScreen(t, 80, 24, "$ ", spec.match)
	items := screenItems(eventItem(dataEvent("FAIL\r\n", 6, false)), eventItem(closedEvent(2)))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitShellEnded, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "exited", ExitCode: int32Ptr(2)}, result)
}

func TestAwaitScreenText_MatchesTheLastOutputBeforeTheExit(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "bye")
	screen := newTestScreen(t, 80, 24, "$ exit\r\n", spec.match)
	items := screenItems(eventItem(dataEvent("bye\r\n", 5, false)), eventItem(closedEvent(0)))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome, "the output that precedes the exit on the stream counts")
	assert.Equal(t, "bye", result.Line)
}

func TestAwaitScreenText_EndsWhenTheShellFailsToStart(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "PASS")
	screen := newTestScreen(t, 80, 24, "", spec.match)
	items := screenItems(eventItem(statusEvent(terminalStarting, "")), eventItem(statusEvent(terminalStartupFailed, "no such shell: /bin/nope")))
	result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitStartupFailed, outcome)
	assert.Equal(t, "startup_failed", result.Status)
	assert.Equal(t, "no such shell: /bin/nope", result.StartupError)
}

func TestAwaitScreenText_ReturnsTheFailureOfTheFeed(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	spec := textSpec(t, "PASS")

	t.Run("transport error", func(t *testing.T) {
		screen := newTestScreen(t, 80, 24, "", spec.match)
		cause := errors.New("the worker refused")
		_, _, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), screenItems(screenFeedItem{err: cause}), screen, newTerminalWaiter("t-1", spec))
		assert.ErrorIs(t, err, cause)
	})
	t.Run("not found rejection maps to closed during the wait", func(t *testing.T) {
		screen := newTestScreen(t, 80, 24, "", spec.match)
		rej := &leapmuxv1.WatchRejection{EntityId: "t-1", Reason: leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND}
		_, _, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), screenItems(screenFeedItem{rejected: rej}), screen, newTerminalWaiter("t-1", spec))
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeNotFound, e.Code)
		assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
		assert.Contains(t, e.Message, "closed during the wait")
	})
	t.Run("overflow maps to unavailable with exit wait ended", func(t *testing.T) {
		screen := newTestScreen(t, 80, 24, "", spec.match)
		_, _, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), screenItems(screenFeedItem{overflow: true}), screen, newTerminalWaiter("t-1", spec))
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUnavailable, e.Code)
		assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
		assert.Contains(t, e.Message, "too much screen output before replay finished")
	})
}

func TestAwaitScreenText_EndsWhenTheTimeoutPasses(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	newTimer := clock.Trap().NewTimer(terminalWaitTimerTag)
	defer newTimer.Close()
	spec := textSpec(t, "PASS")
	spec.timeout = 2 * time.Minute
	screen := newTestScreen(t, 80, 24, "", spec.match)
	type ended struct {
		result  terminalWaitResult
		outcome terminalWaitOutcome
		err     error
	}
	done := make(chan ended, 1)
	go func() {
		result, outcome, err := awaitScreenText(ctx, clock, make(chan screenFeedItem), screen, newTerminalWaiter("t-1", spec))
		done <- ended{result, outcome, err}
	}()
	assert.Equal(t, 2*time.Minute, testutil.WaitForTimer(t, ctx, newTimer))
	clock.Advance(2 * time.Minute).MustWait(ctx)
	got := receive(t, ctx, done)
	require.NoError(t, got.err)
	assert.Equal(t, terminalWaitTimedOut, got.outcome)
	assert.False(t, got.result.Reached)
}

func TestAwaitScreenText_ArmsNoTimerWithoutATimeout(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	spec := textSpec(t, "PASS")
	screen := newTestScreen(t, 80, 24, "", spec.match)
	_, _, err := awaitScreenText(ctx, clock, screenItems(eventItem(dataEvent("PASS", 4, false))), screen, newTerminalWaiter("t-1", spec))
	require.NoError(t, err)
	_, armed := clock.Peek()
	assert.False(t, armed)
}

type fakeTerminalExitSession struct {
	events      []*leapmuxv1.WorkerPrivateEvent
	endErr      error
	closeStream bool
}

type fakeTerminalExitHandle struct {
	mu      sync.Mutex
	endErr  error
	done    chan struct{}
	once    sync.Once
	stopCtx func() bool
}

func (h *fakeTerminalExitHandle) finish(err error) {
	h.once.Do(func() {
		h.mu.Lock()
		h.endErr = err
		h.mu.Unlock()
		close(h.done)
	})
}

func (h *fakeTerminalExitHandle) Cancel() {
	if h.stopCtx != nil {
		h.stopCtx()
	}
	h.finish(nil)
}

func (h *fakeTerminalExitHandle) Done() <-chan struct{} { return h.done }

func (h *fakeTerminalExitHandle) EndErr() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.endErr
}

// fakeTerminalExitTransport is a self-contained streamevents.PrivateTransport
// for testing awaitShellExit over filtered WatchWorkerPrivateEvents streams.
type fakeTerminalExitTransport struct {
	mu       sync.Mutex
	openErrs []error
	sessions []fakeTerminalExitSession
	requests []*leapmuxv1.WatchWorkerPrivateEventsRequest
	opens    int
}

func newFakeTerminalExitTransport() *fakeTerminalExitTransport {
	return &fakeTerminalExitTransport{}
}

func (tr *fakeTerminalExitTransport) failNextOpen(err error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.openErrs = append(tr.openErrs, err)
}

func (tr *fakeTerminalExitTransport) enqueueSession(s fakeTerminalExitSession) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.sessions = append(tr.sessions, s)
}

func (tr *fakeTerminalExitTransport) OpenWorkerPrivateEvents(
	ctx context.Context,
	req *leapmuxv1.WatchWorkerPrivateEventsRequest,
	onEvent func(*leapmuxv1.WorkerPrivateEvent),
) (streamevents.PrivateStreamHandle, error) {
	tr.mu.Lock()
	tr.opens++
	if len(tr.openErrs) > 0 {
		err := tr.openErrs[0]
		tr.openErrs = tr.openErrs[1:]
		tr.mu.Unlock()
		return nil, err
	}
	h := &fakeTerminalExitHandle{done: make(chan struct{})}
	h.stopCtx = context.AfterFunc(ctx, func() { h.finish(context.Cause(ctx)) })
	tr.requests = append(tr.requests, req)
	var scripted *fakeTerminalExitSession
	if len(tr.sessions) > 0 {
		s := tr.sessions[0]
		tr.sessions = tr.sessions[1:]
		scripted = &s
	}
	tr.mu.Unlock()

	if scripted != nil {
		for _, evt := range scripted.events {
			if onEvent != nil {
				onEvent(evt)
			}
		}
		if scripted.closeStream {
			if h.stopCtx != nil {
				h.stopCtx()
			}
			h.finish(scripted.endErr)
		}
	}
	return h, nil
}

func (tr *fakeTerminalExitTransport) source(clock quartz.Clock) terminalExitSource {
	return terminalExitSource{
		openTransport: func(context.Context) (streamevents.PrivateTransport, func(), error) {
			return tr, func() {}, nil
		},
		clock: clock,
	}
}

func (tr *fakeTerminalExitTransport) openCount() int {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.opens
}

func (tr *fakeTerminalExitTransport) lastRequest() *leapmuxv1.WatchWorkerPrivateEventsRequest {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return tr.requests[len(tr.requests)-1]
}

func terminalStatePrivateEvent(level *leapmuxv1.TerminalStateLevel) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
			StateUpdate: &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_TerminalState{TerminalState: level},
			},
		},
	}
}

func terminalRemovedPrivateEvent(terminalID string) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
			StateUpdate: &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_TerminalRemoved{
					TerminalRemoved: &leapmuxv1.TerminalStateRemoved{TerminalId: terminalID},
				},
			},
		},
	}
}

func bootstrapCompletePrivateEvent(bootID string) *leapmuxv1.WorkerPrivateEvent {
	return &leapmuxv1.WorkerPrivateEvent{
		Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{
			StateUpdate: &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_BootstrapComplete{
					BootstrapComplete: &leapmuxv1.WorkerBootstrapComplete{WorkerBootId: bootID},
				},
			},
		},
	}
}

var exitSpec = terminalWaitSpec{mode: terminalWaitExit}

func TestAwaitShellExit_SubscribesFilteredTerminalDomainAndPrintsExitCode(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(3)}),
		},
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, ExitCode: int32Ptr(3), mode: terminalWaitExit}, result)

	req := tr.lastRequest()
	assert.Equal(t, []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TERMINALS}, req.GetDomains())
	assert.Equal(t, []string{"t-1"}, req.GetTerminalIds())
	assert.Empty(t, req.GetAgentIds())
}

// A TerminalStateLevel with EXITED and no ExitCode is a shell that ended
// without a record of its exit, not one that exited with 0: the wait ends and
// prints no code.
func TestAwaitShellExit_PrintsNoExitCodeThatTheWorkerDoesNotRecord(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited}),
		},
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, mode: terminalWaitExit}, result)
}

// A shell that exited or failed startup before WatchWorkerPrivateEvents
// subscribed resolves directly from the bootstrap TerminalStateLevel without
// needing a follow-up ListTerminals call.
func TestAwaitShellExit_ResolvesFromBootstrapTerminalState(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		level   *leapmuxv1.TerminalStateLevel
		outcome terminalWaitOutcome
		want    terminalWaitResult
	}{
		"bootstrap exited with exit code": {
			&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(7)},
			terminalWaitHeld,
			terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, ExitCode: int32Ptr(7), mode: terminalWaitExit},
		},
		"bootstrap exited without exit code": {
			&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited},
			terminalWaitHeld,
			terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, mode: terminalWaitExit},
		},
		"bootstrap startup failed": {
			&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalStartupFailed, StartupError: "no such shell"},
			terminalWaitStartupFailed,
			terminalWaitResult{ID: "t-1", Status: "startup_failed", StartupError: "no such shell", mode: terminalWaitExit},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := testutil.DeadlineContext(t)
			tr := newFakeTerminalExitTransport()
			tr.enqueueSession(fakeTerminalExitSession{
				events: []*leapmuxv1.WorkerPrivateEvent{
					terminalStatePrivateEvent(tc.level),
					bootstrapCompletePrivateEvent("boot-1"),
				},
			})
			result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
			require.NoError(t, err)
			assert.Equal(t, tc.outcome, outcome)
			assert.Equal(t, tc.want, result)
			assert.Equal(t, 1, tr.openCount())
		})
	}
}

func TestAwaitShellExit_EndsWithoutTheConditionWhenTheShellFailsToStart(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalStarting}),
			bootstrapCompletePrivateEvent("boot-1"),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalStartupFailed, StartupError: "spawn failed"}),
		},
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitStartupFailed, outcome)
	assert.Equal(t, "startup_failed", result.Status)
	assert.Equal(t, "spawn failed", result.StartupError)
	assert.False(t, result.Reached)
}

// Updates for other terminals, non-terminal state domains, and live commands
// do not end the wait.
func TestAwaitShellExit_GoesOnAfterNonExitAndUnrelatedUpdates(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-2", Status: terminalExited, ExitCode: int32Ptr(99)}),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
			{Payload: &leapmuxv1.WorkerPrivateEvent_StateUpdate{StateUpdate: &leapmuxv1.WorkerStateUpdate{
				Update: &leapmuxv1.WorkerStateUpdate_AgentState{AgentState: &leapmuxv1.AgentStateLevel{AgentId: "a-1"}},
			}}},
			{Payload: &leapmuxv1.WorkerPrivateEvent_Command{Command: &leapmuxv1.WorkerLiveCommand{
				Command: &leapmuxv1.WorkerLiveCommand_TerminalSignal{TerminalSignal: &leapmuxv1.TerminalSignalEvent{TerminalId: "t-1"}},
			}}},
			terminalRemovedPrivateEvent("t-2"),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(5)}),
		},
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "exited", Reached: true, ExitCode: int32Ptr(5), mode: terminalWaitExit}, result)
}

func TestAwaitShellExit_EndsWhenTerminalRemoved(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
			terminalRemovedPrivateEvent("t-2"),
			terminalRemovedPrivateEvent("t-1"),
		},
	})
	_, _, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeNotFound, e.Code)
	assert.Equal(t, cli.ExitWaitEnded, e.ExitCode(), "a removed terminal ends the wait without its condition")
	assert.Contains(t, e.Message, "closed during the wait")
}

func TestAwaitShellExit_EndsAsClosedWhenAbsentAtBootstrapComplete(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			// Another terminal in bootstrap does not count for t-1.
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-2", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
		},
	})
	_, _, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeNotFound, e.Code)
	assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
	assert.Contains(t, e.Message, "closed during the wait")
}

func TestAwaitShellExit_ReconnectsAfterTransientDrop(t *testing.T) {
	t.Parallel()
	t.Run("sees exit in reconnect bootstrap", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		reconnectTimer := clock.Trap().NewTimer(terminalExitReconnectTimerTag)
		defer reconnectTimer.Close()

		tr := newFakeTerminalExitTransport()
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
				bootstrapCompletePrivateEvent("boot-1"),
			},
			closeStream: true,
			endErr:      errWatchEnded,
		})
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(9)}),
				bootstrapCompletePrivateEvent("boot-2"),
			},
		})

		type ended struct {
			result  terminalWaitResult
			outcome terminalWaitOutcome
			err     error
		}
		done := make(chan ended, 1)
		go func() {
			result, outcome, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", exitSpec))
			done <- ended{result, outcome, err}
		}()

		delay := testutil.WaitForTimer(t, ctx, reconnectTimer)
		assert.Equal(t, activityReconnectInitial, delay)
		clock.Advance(delay).MustWait(ctx)

		got := receive(t, ctx, done)
		require.NoError(t, got.err)
		assert.Equal(t, terminalWaitHeld, got.outcome)
		assert.Equal(t, int32Ptr(9), got.result.ExitCode)
		assert.Equal(t, 2, tr.openCount())
	})

	t.Run("detects terminal closed during reconnect gap via absent bootstrap", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		reconnectTimer := clock.Trap().NewTimer(terminalExitReconnectTimerTag)
		defer reconnectTimer.Close()

		tr := newFakeTerminalExitTransport()
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
				bootstrapCompletePrivateEvent("boot-1"),
			},
			closeStream: true,
			endErr:      errWatchEnded,
		})
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				bootstrapCompletePrivateEvent("boot-2"),
			},
		})

		done := make(chan error, 1)
		go func() {
			_, _, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", exitSpec))
			done <- err
		}()

		delay := testutil.WaitForTimer(t, ctx, reconnectTimer)
		clock.Advance(delay).MustWait(ctx)

		err := receive(t, ctx, done)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeNotFound, e.Code)
		assert.Equal(t, cli.ExitWaitEnded, e.ExitCode())
		assert.Contains(t, e.Message, "closed during the wait")
		assert.Equal(t, 2, tr.openCount())
	})
}

func TestAwaitShellExit_ReturnsUpfrontPermissionDeniedWithoutRetrying(t *testing.T) {
	t.Parallel()
	t.Run("upfront open refusal", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		tr := newFakeTerminalExitTransport()
		tr.failNextOpen(&channelwire.RPCError{Code: int32(codes.PermissionDenied), Message: "permission denied"})

		_, _, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", exitSpec))
		require.Error(t, err)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(err).Code)
		assert.Equal(t, 1, tr.openCount())
		_, armed := clock.Peek()
		assert.False(t, armed, "upfront refusal must not arm a reconnect timer")
	})

	t.Run("stream error before first bootstrap", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		tr := newFakeTerminalExitTransport()
		tr.enqueueSession(fakeTerminalExitSession{
			closeStream: true,
			endErr:      connect.NewError(connect.CodePermissionDenied, "permission denied"),
		})

		_, _, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", exitSpec))
		require.Error(t, err)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(err).Code)
		assert.Equal(t, 1, tr.openCount())
		_, armed := clock.Peek()
		assert.False(t, armed, "pre-bootstrap refusal must not arm a reconnect timer")
	})

	t.Run("refused for good on reconnect after bootstrap", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		reconnectTimer := clock.Trap().NewTimer(terminalExitReconnectTimerTag)
		defer reconnectTimer.Close()

		tr := newFakeTerminalExitTransport()
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
				bootstrapCompletePrivateEvent("boot-1"),
			},
			closeStream: true,
			endErr:      errWatchEnded,
		})
		tr.enqueueSession(fakeTerminalExitSession{
			closeStream: true,
			endErr:      &channelwire.RPCError{Code: int32(codes.PermissionDenied), Message: "credential revoked"},
		})

		done := make(chan error, 1)
		go func() {
			_, _, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", exitSpec))
			done <- err
		}()

		delay := testutil.WaitForTimer(t, ctx, reconnectTimer)
		clock.Advance(delay).MustWait(ctx)

		err := receive(t, ctx, done)
		require.Error(t, err)
		assert.Equal(t, cli.CodePermissionDenied, cli.FromError(err).Code)
		assert.Equal(t, 2, tr.openCount())
	})
}

func TestAwaitShellExit_DrainsExitRacingWithStreamEOF(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(42)}),
		},
		closeStream: true,
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{
		ID:       "t-1",
		Status:   "exited",
		Reached:  true,
		ExitCode: int32Ptr(42),
		mode:     terminalWaitExit,
	}, result)
}

func TestAwaitShellExit_EndsWhenTheTimeoutPasses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		clock := testutil.NewQuartzMock(t)
		newTimer := clock.Trap().NewTimer(terminalWaitTimerTag)
		defer newTimer.Close()
		spec := terminalWaitSpec{mode: terminalWaitExit, timeout: time.Minute}
		tr := newFakeTerminalExitTransport()
		tr.enqueueSession(fakeTerminalExitSession{
			events: []*leapmuxv1.WorkerPrivateEvent{
				terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
				bootstrapCompletePrivateEvent("boot-1"),
			},
		})
		type ended struct {
			result  terminalWaitResult
			outcome terminalWaitOutcome
			err     error
		}
		done := make(chan ended, 1)
		go func() {
			result, outcome, err := awaitShellExit(ctx, tr.source(clock), newTerminalWaiter("t-1", spec))
			done <- ended{result, outcome, err}
		}()
		assert.Equal(t, time.Minute, testutil.WaitForTimer(t, ctx, newTimer))
		// The wait must process the initial status before its deadline.
		synctest.Wait()
		clock.Advance(time.Minute).MustWait(ctx)
		got := receive(t, ctx, done)
		require.NoError(t, got.err)
		assert.Equal(t, terminalWaitTimedOut, got.outcome)
		assert.Equal(t, terminalWaitResult{ID: "t-1", Status: "ready", mode: terminalWaitExit}, got.result)
	})
}

func TestAwaitShellExit_EndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	cancel()
	tr := newFakeTerminalExitTransport()
	_, _, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	assert.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, tr.openCount())
}

func TestTerminalWaitResult_RenderText(t *testing.T) {
	cases := []struct {
		name   string
		result terminalWaitResult
		want   string
	}{
		{"an exit code", terminalWaitResult{Reached: true, ExitCode: int32Ptr(3), mode: terminalWaitExit}, "3\n"},
		{"an exit without a code", terminalWaitResult{Reached: true, mode: terminalWaitExit}, ""},
		{"a screen change", terminalWaitResult{Reached: true, Screen: "$ hello", mode: terminalWaitChange}, "$ hello\n"},
		{"a screen change to an empty screen", terminalWaitResult{Reached: true, mode: terminalWaitChange}, ""},
		{"a matched line", terminalWaitResult{Reached: true, Line: "--- PASS"}, "--- PASS\n"},
		{"a wait for text that ended with the shell", terminalWaitResult{ExitCode: int32Ptr(1)}, ""},
		{"a wait that timed out", terminalWaitResult{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			require.NoError(t, tc.result.RenderText(&out))
			assert.Equal(t, tc.want, out.String())
		})
	}
}

func TestTerminalWaitEnded_SaysWhyOnStderrAndExitsSix(t *testing.T) {
	cases := []struct {
		name    string
		result  terminalWaitResult
		outcome terminalWaitOutcome
		spec    terminalWaitSpec
		want    string
	}{
		{"a wait for exit that timed out", terminalWaitResult{ID: "t-1", mode: terminalWaitExit}, terminalWaitTimedOut, terminalWaitSpec{mode: terminalWaitExit, timeout: time.Minute},
			"the wait ended after 1m0s, before the shell of terminal t-1 ended"},
		{"a wait for text that timed out", terminalWaitResult{ID: "t-1"}, terminalWaitTimedOut, terminalWaitSpec{condition: `the text "PASS"`, timeout: time.Minute},
			`the wait ended after 1m0s, before terminal t-1 showed the text "PASS"`},
		{"a shell that exited", terminalWaitResult{ID: "t-1", ExitCode: int32Ptr(2)}, terminalWaitShellEnded, terminalWaitSpec{condition: `the text "PASS"`},
			`the shell of terminal t-1 exited with code 2 before the terminal showed the text "PASS"`},
		{"a shell that ended without a code", terminalWaitResult{ID: "t-1"}, terminalWaitShellEnded, terminalWaitSpec{condition: `the text "PASS"`},
			`the shell of terminal t-1 ended before the terminal showed the text "PASS"`},
		{"a shell that failed to start", terminalWaitResult{ID: "t-1", StartupError: "no shell"}, terminalWaitStartupFailed, terminalWaitSpec{mode: terminalWaitExit},
			"the shell of terminal t-1 failed to start: no shell"},
		{"a shell that failed to start without a reason", terminalWaitResult{ID: "t-1"}, terminalWaitStartupFailed, terminalWaitSpec{mode: terminalWaitExit},
			"the shell of terminal t-1 failed to start\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := terminalWaitEnded(&cli.Printer{Out: &out, Err: &errOut}, tc.result, tc.outcome, tc.spec)
			var status *cli.ExitStatus
			require.ErrorAs(t, err, &status)
			assert.Equal(t, cli.ExitWaitEnded, status.Code)
			assert.Contains(t, errOut.String(), tc.want)
			assert.True(t, strings.HasSuffix(errOut.String(), "\n"))
		})
	}
}

func TestTerminalWaitEnded_ReceiptOnlyOnTimeout(t *testing.T) {
	spec := terminalWaitSpec{
		condition:    `the text "PASS"`,
		timeout:      time.Minute,
		requestID:    "req-123",
		retryCommand: "leapmux terminal run t-1 --wait --text PASS --request-id req-123 'make test'",
	}

	t.Run("timeout attaches receipt and prints notices", func(t *testing.T) {
		var out, errOut bytes.Buffer
		err := terminalWaitEnded(&cli.Printer{Format: cli.FormatJSON, Out: &out, Err: &errOut}, terminalWaitResult{ID: "t-1", RequestID: "req-123", Status: "ready"}, terminalWaitTimedOut, spec)
		var status *cli.ExitStatus
		require.ErrorAs(t, err, &status)
		assert.Equal(t, cli.ExitWaitEnded, status.Code)
		var env struct {
			Data terminalWaitResult `json:"data"`
		}
		require.NoError(t, json.Unmarshal(out.Bytes(), &env))
		assert.Equal(t, "req-123", env.Data.RequestID)
		require.NotNil(t, env.Data.Receipt)
		assert.Equal(t, dispositionInProgress, env.Data.Receipt.Disposition)
		assert.Equal(t, spec.retryCommand, env.Data.Receipt.RetryCommand)
		assert.Contains(t, errOut.String(), "disposition: in_progress (request_id: req-123)")
		assert.Contains(t, errOut.String(), "safe retry: "+spec.retryCommand)
	})

	for name, outcome := range map[string]terminalWaitOutcome{
		"shell ended":    terminalWaitShellEnded,
		"startup failed": terminalWaitStartupFailed,
	} {
		t.Run(name+" omits receipt and safe retry", func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := terminalWaitEnded(&cli.Printer{Format: cli.FormatJSON, Out: &out, Err: &errOut}, terminalWaitResult{ID: "t-1", RequestID: "req-123", Status: "exited"}, outcome, spec)
			var status *cli.ExitStatus
			require.ErrorAs(t, err, &status)
			assert.Equal(t, cli.ExitWaitEnded, status.Code)
			var env struct {
				Data terminalWaitResult `json:"data"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &env))
			assert.Equal(t, "req-123", env.Data.RequestID)
			assert.Nil(t, env.Data.Receipt)
			assert.NotContains(t, errOut.String(), "disposition:")
			assert.NotContains(t, errOut.String(), "safe retry:")
		})
	}
}

func TestRecoverTerminalEmulator_ConvertsPanicToInternalError(t *testing.T) {
	run := func() (err error) {
		defer recoverTerminalEmulator("read the screen of terminal t-1", &err)
		panic("bad escape")
	}
	err := run()
	require.Error(t, err)
	assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
	assert.Contains(t, err.Error(), "the terminal emulator failed to read the screen of terminal t-1: bad escape")
}

func TestScreenEmulator_DiffVisibleScreen(t *testing.T) {
	t.Run("unchanged blank screen reports no diff", func(t *testing.T) {
		em := newTestEmulator(t, 20, 4, "")
		cur, changed, err := em.diffVisibleScreen(nil)
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, cur)
	})

	t.Run("new line below empty lines reports diff", func(t *testing.T) {
		em := newTestEmulator(t, 20, 4, "\r\n\r\nhello")
		cur, changed, err := em.diffVisibleScreen(nil)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "\n\nhello", cur)
	})

	t.Run("no-op OSC sequence reports no diff and text change reports diff", func(t *testing.T) {
		em := newTestEmulator(t, 20, 4, "line1\r\n\r\nline3")
		initial, err := em.visibleLines()
		require.NoError(t, err)
		requireWrite(t, em, "\x1b]0;title\x07")
		_, changed, err := em.diffVisibleScreen(initial)
		require.NoError(t, err)
		assert.False(t, changed)

		requireWrite(t, em, "!")
		cur, changed, err := em.diffVisibleScreen(initial)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "line1\n\nline3!", cur)
	})

	t.Run("clearing a trailing line reports diff", func(t *testing.T) {
		em := newTestEmulator(t, 20, 4, "a\r\n\r\nb")
		initial, err := em.visibleLines()
		require.NoError(t, err)
		requireWrite(t, em, "\x1b[3;1H\x1b[2K")
		cur, changed, err := em.diffVisibleScreen(initial)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "a", cur)
	})
}

func TestWaitForScreen_PreOpenBaselineMatchesExistingOutputImmediately(t *testing.T) {
	t.Parallel()
	info := &leapmuxv1.TerminalInfo{
		TerminalId:      "t-1",
		Cols:            80,
		Rows:            24,
		Status:          terminalReady,
		Screen:          []byte("welcome\r\n"),
		ScreenEndOffset: 9,
	}
	spec := terminalWaitSpec{mode: terminalWaitChange, preOpenBaseline: true, timeout: time.Second}
	res, outcome, err := waitForScreen(nil, tabTarget{ID: "t-1"}, info, spec)
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.True(t, res.Reached)
	assert.True(t, res.Changed)
	assert.Equal(t, "ready", res.Status)
	assert.Equal(t, "welcome", res.Screen)
	assert.Equal(t, int64(9), res.ScreenEndOffset)
}

func TestConsumeScreenOutput_SkipsRedundantFinalObserveWhenNoTrailingBytes(t *testing.T) {
	screen := newTestEmulator(t, 6, 2, "")
	screen.position = terminalScreenPosition{epoch: "screen", revision: 1}
	calls := 0
	err := screen.consumeScreenOutput(&leapmuxv1.TerminalData{
		Data:      []byte("hi"),
		EndOffset: 2,
		ScreenTimeline: &leapmuxv1.TerminalScreenTimeline{
			Base: &leapmuxv1.TerminalScreenGeometry{Epoch: "screen", Revision: 1, Cols: 6, Rows: 2},
			Changes: []*leapmuxv1.TerminalScreenGeometry{
				{Epoch: "screen", Offset: 2, Revision: 2, Cols: 12, Rows: 2},
			},
		},
	}, func() (bool, error) {
		calls++
		return false, nil
	})
	require.NoError(t, err)
	// Once after writing "hi" before the resize, once after the resize; no extra
	// third call because zero trailing bytes remained after the resize.
	assert.Equal(t, 2, calls)
}

func TestAwaitShellExit_ResolvesImmediatelyOnLiveTerminalStateWithExitCode(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	tr := newFakeTerminalExitTransport()
	tr.enqueueSession(fakeTerminalExitSession{
		events: []*leapmuxv1.WorkerPrivateEvent{
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalReady}),
			bootstrapCompletePrivateEvent("boot-1"),
			terminalStatePrivateEvent(&leapmuxv1.TerminalStateLevel{TerminalId: "t-1", Status: terminalExited, ExitCode: int32Ptr(42)}),
		},
	})
	result, outcome, err := awaitShellExit(ctx, tr.source(testutil.NewQuartzMock(t)), newTerminalWaiter("t-1", exitSpec))
	require.NoError(t, err)
	assert.Equal(t, terminalWaitHeld, outcome)
	assert.Equal(t, terminalWaitResult{
		ID:       "t-1",
		Status:   "exited",
		Reached:  true,
		ExitCode: int32Ptr(42),
		mode:     terminalWaitExit,
	}, result)
	assert.Equal(t, 1, tr.openCount())
}

func TestAwaitScreen_CapturesExitCodeFromExitedStatusChange(t *testing.T) {
	t.Run("text wait", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		spec := textSpec(t, "PASS")
		screen := newTestScreen(t, 80, 24, "$ ", spec.match)
		items := screenItems(eventItem(statusEventWithExitCode(terminalExited, 42)))
		result, outcome, err := awaitScreenText(ctx, testutil.NewQuartzMock(t), items, screen, newTerminalWaiter("t-1", spec))
		require.NoError(t, err)
		assert.Equal(t, terminalWaitShellEnded, outcome)
		assert.Equal(t, terminalWaitResult{
			ID:       "t-1",
			Status:   "exited",
			ExitCode: int32Ptr(42),
		}, result)
	})

	t.Run("change wait", func(t *testing.T) {
		ctx := testutil.DeadlineContext(t)
		em := newTestEmulator(t, 80, 24, "$ ")
		initialLines, err := em.visibleLines()
		require.NoError(t, err)
		spec := terminalWaitSpec{mode: terminalWaitChange, condition: "a screen change"}
		w := newTerminalWaiter("t-1", spec)
		items := screenItems(eventItem(statusEventWithExitCode(terminalExited, 42)))
		result, outcome, err := awaitScreen(ctx, testutil.NewQuartzMock(t), items, em, w, screenChangeCheck(em, w, initialLines))
		require.NoError(t, err)
		assert.Equal(t, terminalWaitShellEnded, outcome)
		assert.Equal(t, "exited", result.Status)
		assert.Equal(t, int32Ptr(42), result.ExitCode)
		assert.False(t, result.Reached)
	})
}

func TestTerminalRun_WaitOnlyFlagsRequireWaitBeforeDialing(t *testing.T) {
	clearRemoteEnv(t)
	id := fullTestID("term-run-wait")
	cases := []struct {
		flag string
		args []string
	}{
		{"exit", []string{"--exit"}},
		{"text", []string{"--text", "DONE"}},
		{"regex", []string{"--regex", "^DONE$"}},
		{"change", []string{"--change"}},
		{"timeout", []string{"--timeout", "5s"}},
		{"after-offset", []string{"--after-offset", "10"}},
	}
	for _, tc := range cases {
		t.Run("--"+tc.flag, func(t *testing.T) {
			args := append([]string{"terminal", "run", id, "echo hi", "--hub", "https://stub.invalid"}, tc.args...)
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--"+tc.flag+" needs --wait")
		})
	}
}

// The wait of `terminal run` reads only what comes after the command line, so
// a flag that adds the earlier output would contradict it.
func TestTerminalRun_OffersNoScrollback(t *testing.T) {
	clearRemoteEnv(t)
	f := runControl(t, "terminal", "run", fullTestID("term-run"), "echo hi", "--wait", "--text", "hi", "--scrollback",
		"--hub", "https://stub.invalid").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--scrollback")
}

func TestTerminalWaitOverIPC_JSONOmitsAttentionMode(t *testing.T) {
	parentID := fullTestID("wait-parent-standalone")
	termID := fullTestID("wait-term-standalone")
	hub := &recordingHub{
		workers: workerRows("worker-A"),
		locateTab: &leapmuxv1.WorkspaceTab{
			Tab:           &leapmuxv1.TabIdent{TabId: termID, TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			WorkspaceId:   "ws-1",
			TileId:        "root-1",
			WorkerId:      "worker-A",
			ParentTabId:   parentID,
			AttentionMode: leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_DELEGATED,
		},
	}
	startSpawnIPC(t, hub, &codedWorkerDispatcher{fn: func(method string, _ []byte) (proto.Message, error) {
		require.Equal(t, leapmuxv1connect.WorkerTerminalServiceListTerminalsProcedure, method)
		return &leapmuxv1.ListTerminalsResponse{
			Terminals: []*leapmuxv1.TerminalInfo{{
				TerminalId: termID,
				Cols:       80,
				Rows:       24,
				Status:     terminalExited,
				ExitCode:   int32Ptr(0),
			}},
		}, nil
	}})

	data := runControl(t, "terminal", "wait", "id:"+termID, "--exit").Data(t)
	assert.Equal(t, termID, data["id"])
	assert.Equal(t, true, data["reached"])
	assert.Equal(t, "exited", data["status"])
	assert.NotContains(t, data, "attention_mode")
	assert.NotContains(t, data, "parent_tab_id")
}
