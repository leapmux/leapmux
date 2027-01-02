package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// recordedWaits decodes every WaitForBrowser request that w received.
func recordedWaits(t *testing.T, w *fakeBrowserWorker) []*leapmuxv1.WaitForBrowserRequest {
	t.Helper()
	var out []*leapmuxv1.WaitForBrowserRequest
	for _, call := range w.recorded(leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.WaitForBrowserRequest{}).(*leapmuxv1.WaitForBrowserRequest))
	}
	return out
}

// Without --wait, handoff hands the tab over and says how to wait for it;
// it waits for nothing.
func TestBrowserHandoff_HandsTheTabToTheUser(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "handoff", "Sign in to GitHub, then hand the tab back")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		`handed the browser tab to the user: "Sign in to GitHub, then hand the tab back"`,
		`wait until the user hands it back with "leapmux browser wait --agent-control --timeout 2m"`,
		"",
	}, "\n"), o.Stdout)
	assert.Empty(t, recordedWaits(t, w), "handoff waits only with --wait")

	data := runControl(t, "browser", "handoff", "Sign in").Data(t)
	assert.Equal(t, "Sign in", data["message"])
	assert.Equal(t, false, data["waited"])
	assert.NotContains(t, data, "elapsed_ms")

	quiet := runControlText(t, "browser", "handoff", "Sign in", "-q")
	assert.Equal(t, testBrowserTabID+"\n", quiet.Stdout)
}

// With --wait, handoff waits until the agents control the tab again, on the
// tab that the hand-off reached, with --timeout (2m by default).
func TestBrowserHandoff_WaitsUntilTheUserHandsTheTabBack(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "handoff", "Sign in", "--wait")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		`handed the browser tab to the user: "Sign in"`,
		"the user handed the browser tab back after 12 ms",
		"",
	}, "\n"), o.Stdout)
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure,
	}, w.methods(), "the wait follows the hand-off")
	waits := recordedWaits(t, w)
	require.Len(t, waits, 1)
	requireProtoEqual(t, &leapmuxv1.WaitForBrowserRequest{
		Target:    &leapmuxv1.BrowserTarget{TabId: testBrowserTabID},
		TimeoutMs: 120000,
		Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true},
	}, waits[0])

	data := runControl(t, "browser", "handoff", "Sign in", "--wait", "--timeout", "90s").Data(t)
	assert.Equal(t, true, data["waited"])
	assert.Equal(t, float64(12), data["elapsed_ms"])
	waits = recordedWaits(t, w)
	require.Len(t, waits, 2)
	assert.Equal(t, int32(90000), waits[1].GetTimeoutMs())
	acts := w.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure)
	require.Len(t, acts, 2)
	handoff := decodeCall(t, acts[1], &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest)
	assert.Equal(t, "Sign in", handoff.GetHandoff().GetMessage())
}

// A user who does not hand the tab back within --timeout ends the command
// with exit code 6, and the hint says that the user still controls the tab.
func TestBrowserHandoff_ExitsWithSixWhenTheUserKeepsTheTab(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.WaitForBrowserResponse{Target: &leapmuxv1.BrowserTargetInfo{TabId: testBrowserTabID}, Met: false, ElapsedMs: 60000}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "handoff", "Sign in", "--wait", "--timeout", "1m").requireFailure(t, cli.CodeTimeout)
	assert.Equal(t, "the user did not hand the browser tab back within 1m0s", f.Message)
	assert.Contains(t, f.Hints, `the user still controls the browser tab; wait again with "leapmux browser wait --agent-control --timeout 2m"`)
}

// A refused hand-off exits with 5, and handoff then waits for nothing.
func TestBrowserHandoff_StopsWhenTheWorkerRefusesIt(t *testing.T) {
	const message = "the user controls this browser tab"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, message)
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "handoff", "Sign in", "--wait").requireFailure(t, cli.CodeBrowserRefused)
	assert.Equal(t, message, f.Message)
	assert.Empty(t, recordedWaits(t, w))
}

// handoff checks every flag before the hand-off, so a flag that a wait would
// refuse never leaves the tab with the user and the command failed.
func TestBrowserHandoff_RefusesAnInvalidCommandLineBeforeTheHandoff(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{" "}, "the message is empty"},
		{[]string{"Sign in", "--timeout", "1m"}, "--timeout needs --wait"},
		{[]string{"Sign in", "--wait", "--timeout", "2m1s"}, "--timeout must be from 1ms to 2m0s"},
		{[]string{"Sign in", "--wait", "--timeout", "0s"}, "--timeout must be from 1ms to 2m0s"},
		{[]string{"Sign in", "--wait", "--timeout", "500us"}, "--timeout must be from 1ms to 2m0s"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser", "handoff"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// A hand-off whose answer states no tab id waits on the tab that the command
// addressed with --tab, so the wait never falls to the default browser tab.
func TestBrowserHandoff_WaitsOnTheGivenTabWhenTheAnswerStatesNone(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, w)

	runControl(t, "browser", "handoff", "Sign in", "--wait", "--tab", testBrowserTabID).Data(t)
	waits := recordedWaits(t, w)
	require.Len(t, waits, 1)
	assert.Equal(t, testBrowserTabID, waits[0].GetTarget().GetTabId())
}

// When the default browser tab changes between the hand-off and the wait, the
// wait still addresses the tab that the hand-off reached.
func TestBrowserHandoff_WaitsOnTheTabThatTheHandoffReached(t *testing.T) {
	handedOff := fullTestID("handed-off")
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{Target: &leapmuxv1.BrowserTargetInfo{TabId: handedOff, PageId: "p1"}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	runControl(t, "browser", "handoff", "Sign in", "--wait").Data(t)
	waits := recordedWaits(t, w)
	require.Len(t, waits, 1)
	assert.Equal(t, handedOff, waits[0].GetTarget().GetTabId())
}

// `record start` and `record stop` say what happened to the recording, as
// text and in the envelope.
func TestBrowserRecord_SaysWhatHappenedToTheRecording(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "record", "start")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nstarted a recording; stop it with \"leapmux browser record stop\"\n", o.Stdout)
	o = runControlText(t, "browser", "record", "stop")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nstopped the recording\n", o.Stdout)

	data := runControl(t, "browser", "record", "start").Data(t)
	assert.Equal(t, "started", data["recording"])
	target, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testBrowserTabID, target["tab_id"])
}

// `window show` and `window hide` say what happened to the window, as text
// and in the envelope.
func TestBrowserWindow_SaysWhatHappenedToTheWindow(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "window", "show")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nshowed the window of the active page; hide it with \"leapmux browser window hide\"\n", o.Stdout)
	o = runControlText(t, "browser", "window", "hide")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nhid the window of the active page\n", o.Stdout)

	data := runControl(t, "browser", "window", "show").Data(t)
	assert.Equal(t, "shown", data["window"])
	data = runControl(t, "browser", "window", "hide").Data(t)
	assert.Equal(t, "hidden", data["window"])
}

// The Worker refuses an agent's window action: exit code 3, with the Worker's
// words. The help of both leaves states the refusal.
func TestBrowserWindow_IsTheUsers(t *testing.T) {
	const message = "only the user can show the browser window"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, message)
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	for _, verb := range []string{"show", "hide"} {
		f := runControl(t, "browser", "window", verb).requireFailure(t, cli.CodePermissionDenied)
		assert.Equal(t, message, f.Message)

		help := runControlText(t, "browser", "window", verb, "--help")
		require.Equal(t, cli.ExitOK, help.Code, help.Stderr)
		assert.Contains(t, strings.Join(strings.Fields(help.Stdout), " "), "Inside an agent tab or a terminal tab, the Worker refuses it with exit code 3.")
	}
}

// An agent's stop of a recording that the user started is the Worker's
// refusal: exit code 5, with the Worker's words.
func TestBrowserRecord_StopOfTheUsersRecordingExitsWithFive(t *testing.T) {
	const message = "the user started this recording"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, message)
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "record", "stop").requireFailure(t, cli.CodeBrowserRefused)
	assert.Equal(t, message, f.Message)
}

// answerRecordings makes a fake Worker answer the recordings query with
// recordings.
func answerRecordings(recordings ...*leapmuxv1.MediaRecordingSummary) func([]byte) (proto.Message, error) {
	return func([]byte) (proto.Message, error) {
		return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Recordings{
			Recordings: &leapmuxv1.BrowserRecordingsResult{Recordings: recordings},
		}}, nil
	}
}

// `record list` prints each recording: a finished one with its length, and
// one that runs as such. The envelope marks the one that runs, and the quiet
// form prints the ids.
func TestBrowserRecordList_PrintsEachRecording(t *testing.T) {
	start := time.Date(2026, 12, 4, 9, 30, 0, 0, time.Local).UnixMilli()
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerRecordings(
			&leapmuxv1.MediaRecordingSummary{RecordingId: "r1finished000000", StartUnixMs: start, EndUnixMs: start + 12340, FrameCount: 45, StillCount: 3, Bytes: 123456},
			&leapmuxv1.MediaRecordingSummary{RecordingId: "r2running0000000", StartUnixMs: start + 60000, FrameCount: 3, Bytes: 900},
		),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "record", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		"r1finished000000 started 09:30:00, lasted 12.3s, 45 frames, 123456 bytes",
		"r2running0000000 started 09:31:00, recording now, 3 frames, 900 bytes",
		"",
	}, "\n"), o.Stdout)

	data := runControl(t, "browser", "record", "list").Data(t)
	recordings, ok := data["recordings"].([]any)
	require.True(t, ok)
	require.Len(t, recordings, 2)
	assert.Equal(t, map[string]any{
		"recording_id": "r1finished000000", "start_unix_ms": float64(start), "end_unix_ms": float64(start + 12340),
		"in_progress": false, "frame_count": float64(45), "still_count": float64(3), "bytes": float64(123456),
	}, recordings[0])
	assert.Equal(t, map[string]any{
		"recording_id": "r2running0000000", "start_unix_ms": float64(start + 60000),
		"in_progress": true, "frame_count": float64(3), "still_count": float64(0), "bytes": float64(900),
	}, recordings[1], "a recording that runs has no end")

	quiet := runControlText(t, "browser", "record", "list", "-q")
	assert.Equal(t, "r1finished000000\nr2running0000000\n", quiet.Stdout)
}

// With no recording, the text says so and the envelope holds an empty list.
func TestBrowserRecordList_PrintsAnEmptyList(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerRecordings(),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "record", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\nno recordings\n", o.Stdout)
	data := runControl(t, "browser", "record", "list").Data(t)
	assert.Equal(t, []any{}, data["recordings"])
}

// An action leaf checks its arguments and flags before any connection opens:
// each refusal is a usage error that states why, and the command sends
// nothing.
func TestBrowserActionLeaves_RefuseAnInvalidCommandLine(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"goto", " "}, "the URL is empty"},
		{[]string{"click", "e5", "--button", "up"}, "--button must be one of left, middle, right"},
		{[]string{"click", "e5", "--modifiers", "ctrl,hyper"}, "--modifiers takes alt, ctrl, meta, and shift"},
		{[]string{"hover", "e5", "--button", "left"}, "unknown flag"},
		{[]string{"click", "e5", "--page", " "}, "--page is empty"},
		{[]string{"fill", "e3", "x", "--stdin"}, "give the text as an argument or with --stdin, not both"},
		{[]string{"fill", "e3"}, "give the text to fill"},
		{[]string{"type", ""}, "the text is empty"},
		{[]string{"type", "x", "--delay-ms", "-1"}, "--delay-ms must be 0 or more"},
		{[]string{"press", " "}, "the keys are empty"},
		{[]string{"eval", " \n"}, "the expression is empty"},
		{[]string{"viewport", "390x844", "--scale", "-0.5"}, "--scale must be 0 or more"},
		{[]string{"viewport", "wide"}, `give "<width>x<height>" in CSS pixels`},
		{[]string{"page", "select", " "}, "the page is empty"},
		{[]string{"page", "close", ""}, "the page is empty"},
		{[]string{"upload", "e11", " "}, "a path is empty"},
		{[]string{"upload", "e11", "/srv/a.png", ""}, "a path is empty"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// fill without a text says how to clear the field or read the text.
func TestBrowserFill_SaysHowToGiveTheText(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	f := runControl(t, "browser", "fill", "e3").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, []string{`pass "" to clear the field, or --stdin to read the text`}, f.Hints)
}

// A scroll that states either delta scrolls by the deltas given, even a zero
// one; only a scroll with neither takes the default of 600 pixels down.
func TestBrowserScroll_TakesTheDefaultOnlyWithoutADelta(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		dx, dy float64
	}{
		{[]string{"--dy", "0"}, 0, 0},
		{[]string{"--dx", "0"}, 0, 0},
		{[]string{"--dx", "-15.5", "--dy", "40"}, -15.5, 40},
		{[]string{"--dy", "1e6"}, 0, 1e6},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			runControl(t, append([]string{"browser", "scroll"}, tc.args...)...).Data(t)
			actions := recordedActions(t, w)
			require.Len(t, actions, 1)
			assert.Equal(t, tc.dx, actions[0].GetScroll().GetDeltaX())
			assert.Equal(t, tc.dy, actions[0].GetScroll().GetDeltaY())
		})
	}
}

func TestParseBrowserRef(t *testing.T) {
	for raw, want := range map[string]string{"e5": "e5", "@e5": "e5", " @e12\t": "e12", "e0": "e0", "e123456789": "e123456789"} {
		got, err := parseBrowserRef(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"", " ", "e", "@", "@@e5", "E5", "e5x", "e-1", "css=a", "10,20", "@ e5"} {
		_, err := parseBrowserRef(raw)
		require.Error(t, err, raw)
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUsage, e.Code, raw)
		assert.Equal(t, `give a ref from a snapshot, such as "e5" or "@e5"`, e.Message, raw)
	}
}

// Outside a LeapMux tab, the CLI can run on another machine than the Worker,
// so upload takes only absolute paths, which it cleans. Inside a tab, a
// relative path starts at the current directory.
func TestBrowserUploadPaths(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "a.png")
	messy := filepath.Join(filepath.Dir(abs), "sub", "..", "a.png")

	t.Run("outside a tab", func(t *testing.T) {
		t.Setenv(controlenv.SocketVariable, "")
		got, err := browserUploadPaths([]string{messy, abs})
		require.NoError(t, err)
		assert.Equal(t, []string{abs, abs}, got)

		_, err = browserUploadPaths([]string{abs, "fixture.png"})
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUsage, e.Code)
		assert.Equal(t, "a path is not absolute", e.Message)
		assert.Equal(t, []string{"outside a LeapMux tab, give absolute paths on the Worker"}, e.Hints)
	})

	t.Run("inside a tab", func(t *testing.T) {
		t.Setenv(controlenv.SocketVariable, "unix:/nonexistent/leapmux-test.sock")
		dir := t.TempDir()
		t.Chdir(dir)
		cwd, err := os.Getwd()
		require.NoError(t, err)
		got, err := browserUploadPaths([]string{"fixtures/b.png", "./c.png", abs})
		require.NoError(t, err)
		assert.Equal(t, []string{filepath.Join(cwd, "fixtures", "b.png"), filepath.Join(cwd, "c.png"), abs}, got)
	})

	t.Run("no path", func(t *testing.T) {
		got, err := browserUploadPaths(nil)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("cross-OS absolute paths outside a tab", func(t *testing.T) {
		t.Setenv(controlenv.SocketVariable, "")
		winDrive := `C:\Users\ada\avatar.png`
		winSlash := `C:/Users/ada/avatar.png`
		winUNC := `\\fileserver\share\avatar.png`
		posixPath := `/home/ada/avatar.png`
		got, err := browserUploadPaths([]string{winDrive, winSlash, winUNC, posixPath})
		require.NoError(t, err)
		assert.Equal(t, []string{winDrive, winSlash, winUNC, posixPath}, got)

		_, err = browserUploadPaths([]string{`C:relative.png`})
		e := cli.FromError(err)
		assert.Equal(t, cli.CodeUsage, e.Code)
		assert.Equal(t, "a path is not absolute", e.Message)
	})
}

func TestBrowserAction_RejectsEmptyExpectURL(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "click", "e5", "--expect-url", "").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "--expect-url is empty")
	assert.Empty(t, w.methods(), "empty --expect-url must fail before contacting the Worker")
}

// `page new` prints the id of the new page in its quiet form, and the effects
// of the action in the text form.
func TestBrowserPageNew_PrintsTheNewPage(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{
				Target:  &leapmuxv1.BrowserTargetInfo{TabId: testBrowserTabID, PageId: "p3", Url: "about:blank"},
				Effects: &leapmuxv1.BrowserEffects{OpenedPageIds: []string{"p3"}},
			}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	quiet := runControlText(t, "browser", "page", "new", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "p3\n", quiet.Stdout, "the quiet form prints the new page, not the tab")
	o := runControlText(t, "browser", "page", "new")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p3 about:blank]\nopened page p3\n", o.Stdout)
	actions := recordedActions(t, w)
	require.Len(t, actions, 2)
	assert.Empty(t, actions[0].GetPage().GetUrl(), "a new page without a URL opens at the Worker's default")
}
