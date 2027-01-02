package cmd

import (
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// recordedActions decodes every ActOnBrowser request that w received.
func recordedActions(t *testing.T, w *fakeBrowserWorker) []*leapmuxv1.ActOnBrowserRequest {
	t.Helper()
	var out []*leapmuxv1.ActOnBrowserRequest
	for _, call := range w.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest))
	}
	return out
}

// clickedRefs returns the ref of each click that w received, in order.
func clickedRefs(t *testing.T, w *fakeBrowserWorker) []string {
	t.Helper()
	var out []string
	for _, req := range recordedActions(t, w) {
		out = append(out, req.GetClick().GetLocator().GetRef())
	}
	return out
}

// The first failure stops run: the line before it ran, the line after it did
// not, and run exits with the code of the failure.
func TestBrowserRun_StopsAtTheFirstFailure(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.ActOnBrowserRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			if req.GetClick().GetLocator().GetRef() == "e2" {
				return nil, connect.NewError(connect.CodeNotFound, "ref e2 is stale; run `leapmux browser snapshot` again")
			}
			return &leapmuxv1.ActOnBrowserResponse{Target: testBrowserTarget(), Effects: &leapmuxv1.BrowserEffects{}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "click e1\nclick e2\nclick e3\n", "browser", "run", "--json")
	assert.Equal(t, cli.ExitNotFound, o.Code)
	assert.Equal(t, []string{"e1", "e2"}, clickedRefs(t, w))
	lines := o.lines()
	require.Len(t, lines, 2, "the first line printed its result, and the second its failure: %s", o.Stdout)
	assert.Contains(t, lines[0], `"data"`)
	assert.Contains(t, lines[1], `"not_found"`)
	assert.Contains(t, o.Stderr, "run stopped at line 2")
}

// A quoted text is one argument; an empty line and a comment line run
// nothing.
func TestBrowserRun_SplitsQuotedWordsAndSkipsBlankAndCommentLines(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "\n# Fill in the name.\n  fill e3 \"a b\"\n\n   # done\nclick 'e5'\r\n", "browser", "run", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	actions := recordedActions(t, w)
	require.Len(t, actions, 2)
	assert.Equal(t, "a b", actions[0].GetFill().GetText())
	assert.Equal(t, "e3", actions[0].GetFill().GetLocator().GetRef())
	assert.Equal(t, "e5", actions[1].GetClick().GetLocator().GetRef())
	require.Len(t, o.lines(), 2, "each line prints its own envelope")
	for _, line := range o.lines() {
		var env map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &env), line)
		assert.Contains(t, env, "data")
	}
}

// run checks every line before it runs the first one, so an input with one
// bad line runs nothing and exits with 2.
func TestBrowserRun_RefusesTheWholeInputBeforeRunningALine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		message string
	}{
		{"an unterminated quote", "click e1\nfill e3 \"a b\n", `line 2: a " quote is not closed`},
		{"a trailing backslash", "click e1\nfill e3 a\\\n", "line 2: the line ends with a backslash"},
		{"an unknown command", "click e1\nfrobnicate e2\n", "line 2: the line does not start with a browser command"},
		{"an abbreviation", "cli e1\n", "line 1: the line does not start with a browser command"},
		{"a group without its command", "get e5\n", "line 1: the line does not start with a browser command"},
		{"a line that starts with a flag", "--tab x click e1\n", "line 1: start the line with a browser command"},
		{"run inside run", "click e1\nrun\n", "line 2: run cannot run itself"},
		{"--stdin inside run", "fill e3 --stdin\n", "line 1: --stdin does not work inside run"},
		{"an output flag on a line", "click e1 --json\n", "line 1: unknown flag"},
		{"an unknown flag", "click e1 --force\n", "line 1: unknown flag"},
		{"a missing argument", "click\n", "line 1: missing argument <loc>"},
		{"no command at all", "\n# nothing\n", "standard input holds no browser command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControlIn(t, tc.input, "browser", "run", "--json").requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods(), "no line runs")
		})
	}
}

// The text that a command types or fills in can be a password. An error goes to logs and to
// the transcript of an agent.
func TestBrowserUsageErrorsNeverRepeatTheCommandLine(t *testing.T) {
	const secret = "hunter2-secret"
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	for _, args := range [][]string{
		{"fill", "e1", "--" + secret},
		{"fill", "e1", "-" + secret},
		{"fill", "e1", "my", secret},
		{"fill", secret, "e1"},
		{"fill", secret + ",1", "x"},
		{"fill", "--" + secret, "e1"},
		{"type", "my", secret},
		{"type", "--" + secret},
		{"type", "x", "--into", secret},
		{"type", "x", "--delay-ms", secret},
		{"press", "Enter", secret},
		{"press", "Enter", "--on", secret},
		{"get", secret},
		{"get", "text", secret},
		{secret},
		{"click", secret},
		{"click", "e1", "--button", secret},
		{"click", "e1", "--modifiers", secret},
		{"drag", "e1", secret},
		{"viewport", secret},
		{"wait", "--load", secret},
		{"wait", "--timeout", secret},
		{"console", "--level", secret},
		{"screenshot", secret},
		{"handoff", "Sign in", secret},
	} {
		out := runControl(t, append([]string{"browser"}, args...)...)
		assert.Equal(t, cli.ExitUsage, out.Code, "%v: %s", args, out.Stderr)
		assert.NotContains(t, out.Stdout+out.Stderr, "hunter2", "%v", args)
	}
	for _, line := range []string{
		`fil e1 "` + secret + `"`,
		secret,
		"fill e1 my " + secret,
		"fill e1 --" + secret,
		"fill " + secret + " e1",
		"type -" + secret,
		"get " + secret,
	} {
		out := runControlIn(t, line+"\n", "browser", "run")
		assert.Equal(t, cli.ExitUsage, out.Code, "%s: %s", line, out.Stderr)
		assert.NotContains(t, out.Stdout+out.Stderr, "hunter2", line)
		assert.Contains(t, out.Stderr, "line 1")
	}
	assert.Empty(t, w.methods())
}

// --tab and --page of run apply to each line that takes them and does not give
// its own.
func TestBrowserRun_PassesItsTargetToEachLine(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "click e1\nclick e2 --page p3\nlist\n", "browser", "run", "--page", "p2", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	actions := recordedActions(t, w)
	require.Len(t, actions, 2)
	assert.Equal(t, "p2", actions[0].GetTarget().GetPageId())
	assert.Equal(t, "p3", actions[1].GetTarget().GetPageId(), "a line's own --page wins")
	assert.Len(t, w.recorded(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure), 1, "list takes no --page, and runs without it")
}

// An explicit --worker of run applies to each line that does not give its
// own; a line's own --worker wins.
func TestBrowserRun_PassesItsWorkerToEachLine(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startBrowserIPCWithSibling(t, &recordingHub{}, local, remote)

	o := runControlIn(t, "click e1\nclick e2 --worker worker-A\n", "browser", "run", "--worker", "worker-B", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	assert.Equal(t, []string{"e1"}, clickedRefs(t, remote), "run's --worker reaches the first line")
	assert.Equal(t, []string{"e2"}, clickedRefs(t, local), "a line's own --worker wins")
}

// The text form prints each line's result in order.
func TestBrowserRun_PrintsEachResultInText(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "click e1\nwait --text Saved\n", "browser", "run")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p1 http://localhost:5173/]",
		"[tab browser0 page p1 http://localhost:5173/]",
		"met after 12 ms",
		"",
	}, "\n"), o.Stdout)
}

func TestSplitShellWords(t *testing.T) {
	for line, want := range map[string][]string{
		`click e5`:                   {"click", "e5"},
		"  fill\te3   x  ":           {"fill", "e3", "x"},
		`fill e3 "a b"`:              {"fill", "e3", "a b"},
		`fill e3 'a "b" c'`:          {"fill", "e3", `a "b" c`},
		`fill e3 "a \"b\" \\ \$x"`:   {"fill", "e3", `a "b" \ $x`},
		`fill e3 "keep \n as is"`:    {"fill", "e3", `keep \n as is`},
		`fill e3 a\ b`:               {"fill", "e3", "a b"},
		`fill e3 ""`:                 {"fill", "e3", ""},
		`fill e3 ''`:                 {"fill", "e3", ""},
		`fill e3 pre"mid dle"'post'`: {"fill", "e3", "premid dlepost"},
		`eval $HOME ~ *`:             {"eval", "$HOME", "~", "*"},
		`fill e3 "한글 텍스트"`:           {"fill", "e3", "한글 텍스트"},
		``:                           nil,
		" \t ":                       nil,
		// Single quotes keep a backslash. Double quotes keep a backslash
		// before any character that they do not escape, and keep a single
		// quote and a tab. Outside quotes, a backslash escapes a quote.
		`fill e3 'a\b'`:      {"fill", "e3", `a\b`},
		`fill e3 "it's"`:     {"fill", "e3", "it's"},
		"fill e3 \"a\tb\"":   {"fill", "e3", "a\tb"},
		`fill e3 "a\'b"`:     {"fill", "e3", `a\'b`},
		`fill e3 \"quoted\"`: {"fill", "e3", `"quoted"`},
		// A "#" after the start of a line is a word, not a comment.
		`click e5 # note`: {"click", "e5", "#", "note"},
	} {
		got, err := splitShellWords(line)
		require.NoError(t, err, line)
		assert.Equal(t, want, got, line)
	}
	for _, line := range []string{`fill e3 "a b`, `fill e3 'a b`, `fill e3 a\`, `"`} {
		_, err := splitShellWords(line)
		assert.Error(t, err, line)
	}
}

// --tab of run applies to each line that takes it and does not give its own;
// a line whose leaf takes no --tab runs without it.
func TestBrowserRun_PassesItsTabToEachLine(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, w)

	o := runControlIn(t, "click e1\nlist\nsnapshot\n", "browser", "run", "--tab", cli.ShortID(testBrowserTabID), "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	actions := recordedActions(t, w)
	require.Len(t, actions, 1)
	assert.Equal(t, testBrowserTabID, actions[0].GetTarget().GetTabId())
	inspects := w.recorded(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure)
	require.Len(t, inspects, 1)
	snapshot := decodeCall(t, inspects[0], &leapmuxv1.InspectBrowserRequest{}).(*leapmuxv1.InspectBrowserRequest)
	assert.Equal(t, testBrowserTabID, snapshot.GetTarget().GetTabId())
	assert.Len(t, w.recorded(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure), 1, "list takes no --tab, and runs without it")
}

// A blank --page of run stops the whole input before a line runs, as a blank
// --page of a line would.
func TestBrowserRun_RefusesABlankPageBeforeRunningALine(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	f := runControlIn(t, "click e1\n", "browser", "run", "--page", " ", "--json").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "--page is empty", f.Message)
	assert.Empty(t, w.methods(), "no line runs")
}

// A line resolves a leaf by its alias, as the command line does.
func TestBrowserRun_ResolvesALeafByItsAlias(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	o := runControlIn(t, "ls\n", "browser", "run", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	assert.Equal(t, []string{leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure}, w.methods())
}

func TestBrowserRunRunsNetworkAndNetworkShow(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "network --failed --url /app/\nnetwork show req-1\n", "browser", "run", "--json")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	method := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	calls := w.recorded(method)
	require.Len(t, calls, 2)
	list := decodeCall(t, calls[0], &leapmuxv1.InspectBrowserRequest{}).(*leapmuxv1.InspectBrowserRequest).GetNetworkList()
	require.NotNil(t, list)
	assert.True(t, list.GetFailedOnly())
	assert.Equal(t, "/app/", list.GetUrlContains())
	show := decodeCall(t, calls[1], &leapmuxv1.InspectBrowserRequest{}).(*leapmuxv1.InspectBrowserRequest).GetNetworkGet()
	require.NotNil(t, show)
	assert.Equal(t, "req-1", show.GetRequestId())
}

func TestBrowserRun_PageArgumentsOverrideTheBatchDefault(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	const prefix = "http://localhost:5173/safe"
	input := "page select p2\npage close p2 --expect-url " + prefix + "\n"
	o := runControlIn(t, input, "browser", "run", "--page", "p3", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)

	actions := recordedActions(t, w)
	require.Len(t, actions, 2)
	assert.Equal(t, "p2", actions[0].GetPage().GetPageId())
	assert.Empty(t, actions[0].GetTarget().GetPageId())
	assert.Equal(t, "p2", actions[1].GetPage().GetPageId())
	assert.Equal(t, "p2", actions[1].GetTarget().GetPageId())
	assert.Equal(t, prefix, actions[1].GetExpectUrlPrefix())
}

func TestBrowserRun_SupportsArtifactPublishFlags(t *testing.T) {
	t.Chdir(t.TempDir())
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: func(payload []byte) (proto.Message, error) {
			var req leapmuxv1.PublishArtifactRequest
			if err := proto.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
			return fakeArtifactView("art-run", "rev-1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "image/png", req.GetTitle(), "screenshot.png", 12, nil), nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	input := "click e1\nscreenshot --publish --title \"After submit\"\n"
	o := runControlIn(t, input, "browser", "run", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	pubs := w.recorded(leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure)
	require.Len(t, pubs, 1)
	req := decodeCall(t, pubs[0], &leapmuxv1.PublishArtifactRequest{}).(*leapmuxv1.PublishArtifactRequest)
	assert.Equal(t, "After submit", req.GetTitle())
	require.NotNil(t, req.GetBrowserCapture().GetScreenshot())
}

func TestBrowserRun_RefusesQuietUnsupportedLeafBeforeRunning(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlIn(t, "click e5\nsnapshot\n", "browser", "run", "-q")
	assert.Equal(t, cli.ExitUsage, o.Code)
	assert.Contains(t, o.Stderr, "line 2")
	assert.Empty(t, w.methods(), "no line runs when a later line rejects --quiet")
}

func TestBrowserRun_DoesNotInjectTabOrPageOntoNewBrowserOpen(t *testing.T) {
	for _, tc := range []struct {
		name string
		line string
	}{
		{"--new", "open --new http://localhost:5173/admin"},
		{"--after", "open --after self http://localhost:5173/admin"},
		{"--tile", "open --tile root-1 http://localhost:5173/admin"},
		{"--network", "open --network worker-A http://localhost:5173/admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inherited := []browserInheritedFlag{
				{name: browserTabFlag, value: cli.ShortID(testBrowserTabID)},
				{name: browserPageFlag, value: "p1"},
				{name: workerFlag, value: "worker-A"},
			}
			line, err := parseBrowserScript(tc.line)
			require.NoError(t, err)
			require.Len(t, line, 1)
			args, _, err := planBrowserStep(newBrowserCommand(), line[0], inherited, false)
			require.NoError(t, err)
			joined := strings.Join(args, " ")
			assert.NotContains(t, joined, "--tab=", "open with creation flag must not inherit --tab")
			assert.NotContains(t, joined, "--page=", "open with creation flag must not inherit --page")
			assert.Contains(t, joined, "--worker=worker-A", "open with creation flag still inherits --worker")
		})
	}
}

func TestBrowserRun_ReusedLeafDoesNotLeakFlagsAcrossLines(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	input := "click e1 --button right --page p9\nclick e2\n"
	o := runControlIn(t, input, "browser", "run", "--page", "p2", "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	actions := recordedActions(t, w)
	require.Len(t, actions, 2)
	assert.Equal(t, leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT, actions[0].GetClick().GetButton())
	assert.Equal(t, "p9", actions[0].GetTarget().GetPageId())
	assert.Equal(t, leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, actions[1].GetClick().GetButton())
	assert.Equal(t, "p2", actions[1].GetTarget().GetPageId(), "reused leaf must still inherit --page on line 2")
}

func TestBrowserRun_ReusesHubE2EEChannelAndInvalidatesLocatedTabOnOpen(t *testing.T) {
	tabID := testBrowserTabID
	row := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID},
		TileId:      "root-1",
		WorkerId:    "worker-A",
		WorkspaceId: "ws-1",
	}
	hub := &recordingHub{
		locateTab: row,
		tabs:      []*leapmuxv1.WorkspaceTab{row},
		workers:   workerRows("worker-A"),
	}
	w := &fakeBrowserWorker{}
	harness := startHubChannelHarness(t, hub, w)
	for _, procedure := range browserWorkerProcedures {
		harness.dispatcher.Handle(procedure, channel.Registration{}, w.DispatchWith)
	}

	// Three commands addressing the same tab reuse ONE E2EE channel and ONE LocateTab call.
	input := "click e1\nclick e2\nclick e3\n"
	o := runControlIn(t, input, "browser", "run", "--tab", tabID, "--json")
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	assert.Equal(t, int32(1), harness.opens.Load(), "browser run must reuse one E2EE channel per Worker across lines")
	locateCalls := 0
	for _, m := range hub.called() {
		if m == leapmuxv1connect.WorkspaceServiceLocateTabProcedure {
			locateCalls++
		}
	}
	assert.Equal(t, 1, locateCalls, "located tab cache must avoid redundant LocateTab calls between action lines")

	// Running an `open` step invalidates the located tab cache so a subsequent line re-locates.
	o2 := runControlIn(t, "open http://localhost:5173/next\nclick e4\n", "browser", "run", "--tab", tabID, "--json")
	require.Equal(t, cli.ExitOK, o2.Code, "stdout: %s\nstderr: %s", o2.Stdout, o2.Stderr)
	locateAfter := 0
	for _, m := range hub.called() {
		if m == leapmuxv1connect.WorkspaceServiceLocateTabProcedure {
			locateAfter++
		}
	}
	assert.Equal(t, 3, locateAfter, "open step must invalidate located tab cache before the following click step")
}
