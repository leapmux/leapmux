package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chromedp/cdproto/cdp"
	cdplog "github.com/chromedp/cdproto/log"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// pageEventMarkers numbers the markers of flushPageEvents, so each one is
// new.
var pageEventMarkers atomic.Int64

// flushPageEvents waits until the page handled every event that the fake sent
// on its session before the call. The page handles its events in order, so
// the arrival of a console marker proves that the events before it arrived.
func flushPageEvents(t *testing.T, f *sessionFixture, p *Page) {
	t.Helper()
	marker := "flush-" + strconv.FormatInt(pageEventMarkers.Add(1), 10)
	f.server.emit(p.sessionID, "Runtime.consoleAPICalled", map[string]any{
		"type": "log", "args": []any{map[string]any{"type": "string", "value": marker}}, "executionContextId": 1, "timestamp": 1,
	})
	eventually(t, "the page's earlier events", func() bool {
		res, _, err := p.s.Console(t.Context(), p.id, "flush-probe", &leapmuxv1.BrowserConsoleQuery{IncludeRead: true, Limit: maxConsoleLimit})
		if err != nil {
			return false
		}
		for _, e := range res.GetEntries() {
			if e.GetText() == marker {
				return true
			}
		}
		return false
	})
}

// methodsOnSession lists the methods that the fake received on one CDP
// session, in their order of arrival.
func methodsOnSession(f *fakeCDPServer, sessionID string) []string {
	var out []string
	for _, c := range f.callLog() {
		if c.sessionID == sessionID {
			out = append(out, c.method)
		}
	}
	return out
}

// attachChildEvent is the Target.attachedToTarget event of a child target of
// kind ("iframe" or "worker") on its own CDP session.
func attachChildEvent(s *Session, sessionID, kind string, waiting bool) map[string]any {
	return map[string]any{
		"sessionId": sessionID,
		"targetInfo": map[string]any{
			"targetId": "target-" + sessionID, "type": kind, "title": "", "url": "https://child.test/",
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		},
		"waitingForDebugger": waiting,
	}
}

// httpResponseOf is the response object of a Network event.
func httpResponseOf(url string, status int) map[string]any {
	return map[string]any{
		"url": url, "status": status, "statusText": "", "headers": map[string]any{}, "mimeType": "text/html", "charset": "",
		"connectionReused": false, "connectionId": 1, "encodedDataLength": 0, "securityState": "secure",
	}
}

func TestRemoteObjectTextReadsEachKindOfValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		arg  *runtime.RemoteObject
		want string
	}{
		{"no argument", nil, ""},
		{"a string, unquoted", &runtime.RemoteObject{Type: "string", Value: []byte(`"say \"hi\"\n"`)}, "say \"hi\"\n"},
		{"an empty string", &runtime.RemoteObject{Type: "string", Value: []byte(`""`)}, ""},
		{"a lone quote is no string", &runtime.RemoteObject{Type: "string", Value: []byte(`"`)}, `"`},
		{"a quoted text that is no JSON string", &runtime.RemoteObject{Type: "string", Value: []byte(`"a\qb"`)}, `"a\qb"`},
		{"a number", &runtime.RemoteObject{Type: "number", Value: []byte(`42`)}, "42"},
		{"an object by value", &runtime.RemoteObject{Type: "object", Value: []byte(`{"a":1}`)}, `{"a":1}`},
		{"an unserializable number", &runtime.RemoteObject{Type: "number", UnserializableValue: "-Infinity"}, "-Infinity"},
		{"an object by description", &runtime.RemoteObject{Type: "object", Description: "Error: boom"}, "Error: boom"},
		{"a value with no description", &runtime.RemoteObject{Type: "undefined"}, "undefined"},
	} {
		assert.Equal(t, tc.want, remoteObjectText(tc.arg), tc.name)
	}
}

func TestExceptionTextPrefersTheDescriptionOfTheException(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "TypeError: x is undefined", exceptionText(&runtime.ExceptionDetails{Text: "Uncaught", Exception: &runtime.RemoteObject{Description: "TypeError: x is undefined"}}))
	assert.Equal(t, "Uncaught", exceptionText(&runtime.ExceptionDetails{Text: "Uncaught", Exception: &runtime.RemoteObject{Type: "string"}}), "an exception with no description")
	assert.Equal(t, "Uncaught (in promise)", exceptionText(&runtime.ExceptionDetails{Text: "Uncaught (in promise)"}), "no exception object")
}

func TestConsoleAndLogLevelsMapEveryKind(t *testing.T) {
	t.Parallel()
	const (
		debug   = leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG
		info    = leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO
		warning = leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING
		errorL  = leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR
	)
	for kind, want := range map[runtime.ConsoleAPICalledType]leapmuxv1.BrowserConsoleLevel{
		runtime.ConsoleAPICalledTypeError:   errorL,
		runtime.ConsoleAPICalledTypeAssert:  errorL,
		runtime.ConsoleAPICalledTypeWarning: warning,
		runtime.ConsoleAPICalledTypeDebug:   debug,
		runtime.ConsoleAPICalledTypeTrace:   debug,
		runtime.ConsoleAPICalledTypeLog:     info,
		runtime.ConsoleAPICalledTypeInfo:    info,
		runtime.ConsoleAPICalledTypeTable:   info,
		"":                                  info,
	} {
		assert.Equal(t, want, consoleLevel(kind), "console.%s", kind)
	}
	for level, want := range map[cdplog.EntryLevel]leapmuxv1.BrowserConsoleLevel{
		cdplog.EntryLevelError:   errorL,
		cdplog.EntryLevelWarning: warning,
		cdplog.EntryLevelVerbose: debug,
		cdplog.EntryLevelInfo:    info,
		"":                       info,
	} {
		assert.Equal(t, want, logLevel(level), "log level %q", level)
	}
}

func TestDialogKindMapsEveryDialogType(t *testing.T) {
	t.Parallel()
	for kind, want := range map[cdppage.DialogType]leapmuxv1.BrowserDialogKind{
		cdppage.DialogTypeAlert:        leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT,
		cdppage.DialogTypeConfirm:      leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM,
		cdppage.DialogTypePrompt:       leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_PROMPT,
		cdppage.DialogTypeBeforeunload: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_BEFORE_UNLOAD,
		"print":                        leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_UNSPECIFIED,
	} {
		assert.Equal(t, want, dialogKind(kind), "dialog %q", kind)
	}
}

func TestDeviceMetricsFallsBackToAScaleOfOne(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		v     *leapmuxv1.BrowserViewport
		width int64
		scale float64
	}{
		{"no viewport", nil, 0, 1},
		{"no scale", &leapmuxv1.BrowserViewport{Width: 390, Height: 844}, 390, 1},
		{"a negative scale", &leapmuxv1.BrowserViewport{Width: 390, Height: 844, DeviceScaleFactor: -2}, 390, 1},
		{"a scale of its own", &leapmuxv1.BrowserViewport{Width: 1280, Height: 720, DeviceScaleFactor: 2.5}, 1280, 2.5},
	} {
		got := deviceMetrics(tc.v)
		assert.Equal(t, tc.width, got.Width, tc.name)
		assert.Equal(t, int64(tc.v.GetHeight()), got.Height, tc.name)
		assert.Equal(t, []int64{got.Width, got.Height}, []int64{got.ScreenWidth, got.ScreenHeight}, tc.name)
		assert.InDelta(t, tc.scale, got.DeviceScaleFactor, 0, tc.name)
		assert.False(t, got.Mobile, tc.name)
	}
}

// A page emulates the session's viewport, keeps the focus without a viewer,
// and attaches its child targets paused, so the session prepares each one
// before it runs.
func TestPageStartEmulatesTheViewportAndAttachesChildrenPaused(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-page-start", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	params := func(method string) map[string]any {
		t.Helper()
		var found map[string]any
		for _, c := range f.server.callLog(method) {
			if c.sessionID == p1.sessionID {
				found = map[string]any{}
				require.NoError(t, json.Unmarshal(c.params, &found))
			}
		}
		require.NotNil(t, found, "the page sent no %s", method)
		return found
	}
	metrics := params("Emulation.setDeviceMetricsOverride")
	assert.InDelta(t, float64(defaultViewportWidth), metrics["width"], 0)
	assert.InDelta(t, float64(defaultViewportHeight), metrics["height"], 0)
	assert.InDelta(t, 1, metrics["deviceScaleFactor"], 0)
	assert.Equal(t, true, params("Emulation.setFocusEmulationEnabled")["enabled"])
	autoAttach := params("Target.setAutoAttach")
	assert.Equal(t, true, autoAttach["autoAttach"])
	assert.Equal(t, true, autoAttach["waitForDebuggerOnStart"])
	assert.Equal(t, true, autoAttach["flatten"])
	methods := methodsOnSession(f.server, p1.sessionID)
	assert.Less(t, slices.Index(methods, "Network.enable"), slices.Index(methods, "Target.setAutoAttach"), "the page reads its own requests before a child attaches")
	assert.Less(t, slices.Index(methods, "Target.setAutoAttach"), slices.Index(methods, "Page.getFrameTree"))
}

// A page that fails a step of its start reports the first failed step and
// stops before the subsequent setup phase.
func TestPageStartStopsAtTheFirstStepThatFails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method string
		want   string
		after  string
	}{
		{"Page.enable", "prepare a page (Page.enable)", "Page.getFrameTree"},
		{"Network.enable", "prepare a page (Network.enable)", "Page.getFrameTree"},
		{"Target.setAutoAttach", "prepare a page (Target.setAutoAttach)", "Page.getFrameTree"},
		{"Page.getFrameTree", "prepare a page (Page.getFrameTree)", ""},
		{"Page.getNavigationHistory", "No history for this page", ""},
	} {
		t.Run(tc.method, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			f.server.hook(tc.method, func(json.RawMessage) (any, error) {
				return nil, errors.New("No history for this page")
			})
			s := f.session("tab-start-fails", "")
			err := s.EnsureOpen(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "No history for this page", "the browser's own message stays")
			if tc.after != "" {
				assert.Zero(t, f.server.called(tc.after), "no phase after the failed one")
			}
			assert.Zero(t, f.server.liveContexts(), "the open of the session rolls back")
		})
	}
}

// A page that something else opened, such as a popup, may have committed its
// document before the session attached: the page takes its URL, fragment
// included, from the frame tree, because no Page.frameNavigated reports that
// commit.
func TestPageOpenedWithACommittedDocumentTakesItsURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-committed-popup", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		return map[string]any{"frameTree": map[string]any{
			"frame": map[string]any{
				"id": "popup-main", "loaderId": "popup-loader", "url": "https://example.com/welcome", "urlFragment": "#top",
				"securityOrigin": "https://example.com", "mimeType": "text/html",
			},
			"childFrames": []any{map[string]any{"frame": map[string]any{
				"id": "popup-ad", "parentId": "popup-main", "loaderId": "ad-loader", "url": "https://ads.test/", "securityOrigin": "https://ads.test", "mimeType": "text/html",
			}}},
		}}, nil
	})
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-committed"))
	eventually(t, "the popup", func() bool { return len(s.Pages()) == 2 })
	p2 := pageOf(t, s, "p2")
	const popupURL = "https://example.com/welcome#top"
	assert.Equal(t, popupURL, s.Pages()[1].GetUrl())
	require.NoError(t, s.selectPage(p2.id))
	metadata, active := s.TabPage()
	require.True(t, active)
	assert.Equal(t, popupURL, metadata.URL)
	assert.Equal(t, popupURL, s.URL())
	s.mu.Lock()
	mainFrameID := p2.mainFrameID
	s.mu.Unlock()
	assert.Equal(t, "popup-main", string(mainFrameID))
	adLoader, ok := s.refs.FrameLoader("popup-ad")
	assert.True(t, ok)
	assert.Equal(t, "ad-loader", string(adLoader), "the page records every frame of the tree")
}

// A frame tree with no frame leaves the page at about:blank, and the open
// succeeds: the first Page.frameNavigated reports the main frame.
func TestPageStartAcceptsAFrameTreeWithNoFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		return map[string]any{"frameTree": map[string]any{}}, nil
	})
	s := f.session("tab-no-frame", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	assert.Equal(t, AboutBlank, p1.URL())
	s.mu.Lock()
	assert.Empty(t, p1.mainFrameID)
	s.mu.Unlock()
}

func TestPageLoadingFollowsTheMainFramesLifecycle(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-lifecycle", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	loading := func() bool { return s.Pages()[0].GetLoading() }
	stage := func(frameID, name string) {
		f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{"frameId": frameID, "loaderId": "loader-1", "name": name, "timestamp": 1})
	}
	require.False(t, loading())

	stage("frame-1", "init")
	eventually(t, "the main frame's new document to load", loading)

	// A child frame's lifecycle is not the page's.
	stage("frame-child", "load")
	flushPageEvents(t, f, p1)
	assert.True(t, loading(), "a child frame's load does not end the page's")

	stage("frame-1", "DOMContentLoaded")
	flushPageEvents(t, f, p1)
	assert.True(t, loading(), "DOMContentLoaded is not the load")
	stage("frame-1", "load")
	eventually(t, "the load", func() bool { return !loading() })

	stage("frame-1", "init")
	eventually(t, "the next document to load", loading)
	f.server.emit(p1.sessionID, "Page.loadEventFired", map[string]any{"timestamp": 2})
	eventually(t, "Page.loadEventFired to end the load", func() bool { return !loading() })
}

// Chromium sends no lifecycle event for a document that the back-forward
// cache restores: its commit marks it loaded, at every stage. A plain commit
// starts a load.
func TestPageRestoredFromTheBackForwardCacheIsLoaded(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-bfcache", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	commit := func(url, kind string) {
		f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"type": kind, "frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-" + kind, "url": url, "securityOrigin": "https://example.com", "mimeType": "text/html",
		}})
	}
	commit("https://example.com/a", "Navigation")
	eventually(t, "the commit", func() bool { return p1.URL() == "https://example.com/a" })
	assert.True(t, s.Pages()[0].GetLoading(), "a plain commit starts a load")

	commit("https://example.com/b", "BackForwardCacheRestore")
	eventually(t, "the restore", func() bool { return p1.URL() == "https://example.com/b" })
	assert.False(t, s.Pages()[0].GetLoading(), "a restored document is loaded")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stage := range []string{"DOMContentLoaded", "load", "networkIdle"} {
		assert.True(t, p1.lifecycle[stage], "the restore reaches %s", stage)
	}
}

// A JavaScript dialog blocks the page, so a page call never waits behind one:
// a call in flight ends when a dialog opens, and a call that starts while
// one is open ends at once. After the dialog closes, calls wait again.
func TestPageCallEndsWhenADialogOpens(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-dialog-call", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	gate := make(chan struct{})
	t.Cleanup(sync.OnceFunc(func() { close(gate) }))
	// Fake.hold never answers while the gate is shut, as a page that waits.
	f.server.hook("Fake.hold", func(json.RawMessage) (any, error) {
		<-gate
		return nil, nil
	})

	inFlight := make(chan error, 1)
	go func() { inFlight <- p1.call(t.Context(), "Fake.hold", nil, nil) }()
	eventually(t, "the call to reach the browser", func() bool { return f.server.called("Fake.hold") == 1 })
	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "https://example.com/", "message": "Leave?", "type": "beforeunload", "hasBrowserHandler": false, "defaultPrompt": ""})
	require.ErrorIs(t, testutil.Receive(t, inFlight, "the call in flight to end behind the dialog"), errDialogOpen)
	assert.Equal(t, leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_BEFORE_UNLOAD, p1.Dialog().GetKind())

	require.ErrorIs(t, p1.call(t.Context(), "Fake.hold", nil, nil), errDialogOpen, "a call while the dialog is open ends at once")

	f.server.emit(p1.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": false, "userInput": ""})
	eventually(t, "the dialog to close", func() bool { return p1.Dialog() == nil })
	require.NoError(t, p1.call(t.Context(), "Page.bringToFront", nil, nil), "a call after the dialog closed reaches the browser")
	assert.Equal(t, 1, f.server.called("Fake.hold"), "only the call made before the dialog opened reached Chromium")
}

// The page reads its history one read at a time: the asks that arrive while
// a read runs make one more read, and the flags of the last read stand.
func TestPageHistoryReadsRunOneAtATimeAndTheLastOneWins(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-history-reads", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	var mu sync.Mutex
	reads, running, mostRunning := 0, 0, 0
	entry := func(i int) map[string]any {
		url := "https://example.com/" + strconv.Itoa(i)
		return map[string]any{"id": i, "url": url, "userTypedURL": url, "title": "", "transitionType": "link"}
	}
	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		mu.Lock()
		reads++
		n := reads
		running++
		mostRunning = max(mostRunning, running)
		mu.Unlock()
		defer func() {
			mu.Lock()
			running--
			mu.Unlock()
		}()
		if n == 1 {
			<-gate
			// The first read sees the page before its last two commits: at the
			// first of two entries.
			return map[string]any{"currentIndex": 0, "entries": []any{entry(1), entry(2)}}, nil
		}
		return map[string]any{"currentIndex": 2, "entries": []any{entry(1), entry(2), entry(3)}}, nil
	})
	readCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return reads
	}
	commit := func(i int) {
		f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-h" + strconv.Itoa(i), "url": "https://example.com/" + strconv.Itoa(i),
			"securityOrigin": "https://example.com", "mimeType": "text/html",
		}})
	}

	commit(1)
	eventually(t, "the first read", func() bool { return readCount() == 1 })
	commit(2)
	commit(3)
	flushPageEvents(t, f, p1)
	assert.Equal(t, "https://example.com/3", p1.URL())
	assert.Equal(t, 1, readCount(), "no read starts while one runs")
	release()
	eventually(t, "the reads to end", func() bool {
		p1.historyReads.mu.Lock()
		defer p1.historyReads.mu.Unlock()
		return !p1.historyReads.running
	})
	mu.Lock()
	assert.Equal(t, 2, reads, "the two asks during the read make one more read")
	assert.Equal(t, 1, mostRunning, "the reads never overlap")
	mu.Unlock()
	page := s.Pages()[0]
	assert.True(t, page.GetCanGoBack(), "the last read stands")
	assert.False(t, page.GetCanGoForward(), "the first read's forward entry is gone")
}

func TestPageNavigateReportsALoadThatFailed(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-navigate-fails", "")
	f.open(s)
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		return map[string]any{"frameId": "frame-1", "errorText": "net::ERR_CONNECTION_REFUSED"}, nil
	})
	err := s.Navigate(t.Context(), "", "http://localhost:1/")
	require.EqualError(t, err, "http://localhost:1/ did not load: net::ERR_CONNECTION_REFUSED")

	err = s.Navigate(t.Context(), "", "file:///etc/passwd")
	require.ErrorIs(t, err, ErrURLNotAllowed)
	assert.Equal(t, 1, f.server.called("Page.navigate"), "a refused URL never reaches the browser")

	var notFound *NotFoundError
	require.ErrorAs(t, s.Navigate(t.Context(), "p9", "https://example.com/"), &notFound)
}

// A redirect reuses the request id: the previous hop ends with the redirect's
// status, and the id then reads the new hop.
func TestPageRecordsEachHopOfARedirect(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-redirect", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r1", "https://example.com/start", map[string]any{}))
	hop := requestEvent("r1", "https://example.com/final", map[string]any{})
	hop["request"].(map[string]any)["urlFragment"] = "#done"
	hop["redirectResponse"] = httpResponseOf("https://example.com/start", 302)
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", hop)
	f.server.emit(p1.sessionID, "Network.responseReceived", map[string]any{"requestId": "r1", "loaderId": "loader-1", "timestamp": 10.5, "type": "Document", "hasExtraInfo": false, "response": httpResponseOf("https://example.com/final", 200)})
	f.server.emit(p1.sessionID, "Network.loadingFinished", map[string]any{"requestId": "r1", "timestamp": 10.25, "encodedDataLength": 512})
	flushPageEvents(t, f, p1)

	list, _, err := s.NetworkList(t.Context(), "", UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true})
	require.NoError(t, err)
	require.Len(t, list.GetEntries(), 2, "each hop is an entry")
	first, second := list.GetEntries()[0], list.GetEntries()[1]
	assert.Equal(t, "https://example.com/start", first.GetUrl())
	assert.Equal(t, int32(302), first.GetStatus(), "the redirect ends the previous hop with its status")
	assert.Equal(t, "https://example.com/final#done", second.GetUrl(), "the URL keeps its fragment")
	assert.Equal(t, int32(200), second.GetStatus())
	assert.Equal(t, int64(250), second.GetDurationMs())
	assert.Equal(t, int64(512), second.GetEncodedBytes())

	got, _, err := s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "r1"})
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/final#done", got.GetEntry().GetUrl(), "the id reads the newest hop")
}

func TestPageRecordsACanceledRequestAndIgnoresAnUnknownOne(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-canceled", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	failed := func(id, text string, canceled bool) {
		f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": id, "timestamp": 11.0, "type": "Fetch", "errorText": text, "canceled": canceled})
	}
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("quiet", "https://example.com/quiet", map[string]any{}))
	failed("quiet", "", true)
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("aborted", "https://example.com/aborted", map[string]any{}))
	failed("aborted", "net::ERR_ABORTED", true)
	// Events of a request that the page never saw change nothing.
	f.server.emit(p1.sessionID, "Network.responseReceived", map[string]any{"requestId": "ghost", "loaderId": "loader-1", "timestamp": 10.5, "type": "Fetch", "hasExtraInfo": false, "response": httpResponseOf("https://example.com/ghost", 200)})
	f.server.emit(p1.sessionID, "Network.loadingFinished", map[string]any{"requestId": "ghost", "timestamp": 10.75, "encodedDataLength": 10})
	failed("ghost", "net::ERR_FAILED", false)
	flushPageEvents(t, f, p1)

	list, _, err := s.NetworkList(t.Context(), "", UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true})
	require.NoError(t, err)
	require.Len(t, list.GetEntries(), 2)
	assert.Equal(t, "canceled", list.GetEntries()[0].GetFailure(), "a cancel with no error text reads as canceled")
	assert.Equal(t, int64(1000), list.GetEntries()[0].GetDurationMs())
	assert.Equal(t, "net::ERR_ABORTED", list.GetEntries()[1].GetFailure(), "the error text wins over the cancel")
	_, _, err = s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "ghost"})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
}

// A child target that waits for its debugger answers Runtime.enable only
// after the resume, so the page writes every call before it reads an answer.
// An iframe gets LeapMux's world and the page's own reads; a worker gets the
// runtime and the network only.
func TestPagePreparesAChildTargetByItsKind(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-children", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	resumed := make(chan struct{})
	resume := sync.OnceFunc(func() { close(resumed) })
	t.Cleanup(resume)
	f.server.observe("Runtime.runIfWaitingForDebugger", func(json.RawMessage) { resume() })
	f.server.hook("Runtime.enable", func(json.RawMessage) (any, error) {
		<-resumed
		return nil, nil
	})

	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", true))
	testutil.Receive(t, resumed, "the paused frame to be resumed")
	eventually(t, "the frame's calls", func() bool {
		return slices.Contains(methodsOnSession(f.server, "frame-child"), "Runtime.runIfWaitingForDebugger")
	})
	assert.Equal(t, []string{
		"Runtime.enable", "Network.enable", "Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument",
		"Page.enable", "Page.setLifecycleEventsEnabled", "Page.setInterceptFileChooserDialog", "Log.enable", "DOM.enable",
		"Target.setAutoAttach", "Runtime.runIfWaitingForDebugger",
	}, methodsOnSession(f.server, "frame-child"))

	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "worker-child", "worker", false))
	eventually(t, "the worker's calls", func() bool { return slices.Contains(methodsOnSession(f.server, "worker-child"), "Network.enable") })
	assert.Equal(t, []string{"Runtime.enable", "Network.enable"}, methodsOnSession(f.server, "worker-child"), "a worker that does not wait gets no resume")
	assert.Equal(t, []string{"iframe", "worker"}, ChildKindsForTest(s, "p1"))

	f.server.emit(p1.sessionID, "Target.detachedFromTarget", map[string]any{"sessionId": "worker-child", "targetId": "target-worker-child"})
	eventually(t, "the worker to detach", func() bool { return slices.Equal([]string{"iframe"}, ChildKindsForTest(s, "p1")) })

	// The child's events reach the page: a console line of the frame lands in
	// the page's ring.
	f.server.emit("frame-child", "Runtime.consoleAPICalled", map[string]any{"type": "warning", "args": []any{map[string]any{"type": "string", "value": "from the frame"}}, "executionContextId": 1, "timestamp": 1})
	eventually(t, "the frame's console line", func() bool {
		res, _, err := s.Console(t.Context(), "p1", "frame-probe", &leapmuxv1.BrowserConsoleQuery{IncludeRead: true})
		require.NoError(t, err)
		return len(res.GetEntries()) == 1 && res.GetEntries()[0].GetText() == "from the frame"
	})
}

func TestPageStopIsIdempotentAndKeepsNoChild(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-page-stop", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "the child", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })

	p1.stop()
	p1.stop()
	testutil.Receive(t, p1.done, "the page's event loop to end")
	assert.Empty(t, ChildKindsForTest(s, "p1"), "the stop closes the children")

	// A child that attaches after the stop is closed at once, and prepared
	// with nothing.
	p1.attachChild(p1.sessionID, target.EventAttachedToTarget{SessionID: "late-child", TargetInfo: &target.Info{TargetID: "late", Type: "iframe"}, WaitingForDebugger: true})
	assert.Empty(t, ChildKindsForTest(s, "p1"))
	assert.Empty(t, methodsOnSession(f.server, "late-child"))
}

// A navigation within the document, such as to a fragment, fires no
// lifecycle event, so the page reads its title and URL from its target.
func TestPageNavigatedWithinDocumentReadsTheTitle(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-fragment", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]any{"targetInfo": map[string]any{
			"targetId": p.TargetID, "type": "page", "title": "Section 2", "url": "https://example.com/doc#s2",
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		}}, nil
	})
	f.server.emit(p1.sessionID, "Page.navigatedWithinDocument", map[string]any{"frameId": "frame-1", "url": "https://example.com/doc#s2", "navigationType": "fragment"})
	eventually(t, "the title", func() bool {
		page := s.Pages()[0]
		return page.GetTitle() == "Section 2" && page.GetUrl() == "https://example.com/doc#s2"
	})
	metadata, active := s.TabPage()
	require.True(t, active)
	assert.Equal(t, TabPageMetadata{URL: "https://example.com/doc#s2", Title: "Section 2"}, metadata)
	assert.Equal(t, "https://example.com/doc#s2", s.URL())
}

func TestRingReadWhileStopsAtTheFirstRefusedEntry(t *testing.T) {
	t.Parallel()
	r := newRing[int](10)
	for v := 1; v <= 5; v++ {
		r.add(v)
	}
	small := func(v int) bool { return v < 3 }
	got, truncated := r.readWhile("a", false, small)
	assert.Equal(t, []int{1, 2}, got)
	assert.True(t, truncated, "an entry is left")
	got, truncated = r.readWhile("a", false, small)
	assert.Empty(t, got, "the cursor waits at the refused entry")
	assert.True(t, truncated)
	got, truncated = r.readWhile("a", false, func(int) bool { return true })
	assert.Equal(t, []int{3, 4, 5}, got, "the next read starts at the refused entry")
	assert.False(t, truncated)
	got, _ = r.readWhile("a", true, small)
	assert.Equal(t, []int{1, 2}, got, "include_read starts at the oldest entry")

	empty := newRing[int](10)
	got, truncated = empty.readWhile("a", false, small)
	assert.Empty(t, got)
	assert.False(t, truncated, "an empty ring leaves nothing")
}

// A read with a filter and a limit moves the cursor past the entries that it
// returned or skipped, and no further: the entry that the limit cut is the
// next read's first.
func TestRingReadWithAFilterAndALimitResumesAtTheCut(t *testing.T) {
	t.Parallel()
	r := newRing[int](10)
	for v := 1; v <= 6; v++ {
		r.add(v)
	}
	even := func(v int) bool { return v%2 == 0 }
	got, truncated := r.read("a", false, 1, even)
	assert.Equal(t, []int{2}, got)
	assert.True(t, truncated)
	got, truncated = r.read("a", false, 1, even)
	assert.Equal(t, []int{4}, got, "the entry that the limit cut comes next")
	assert.True(t, truncated)
	got, truncated = r.read("a", false, 1, even)
	assert.Equal(t, []int{6}, got)
	assert.False(t, truncated)
	got, _ = r.read("a", false, 0, nil)
	assert.Empty(t, got, "every entry is behind the cursor")
}

func TestPageRegistersAnAttachmentBeforeHandlingItsDetach(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-child-detach", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	const sessionID = "short-lived-child"
	attached, err := json.Marshal(attachChildEvent(s, sessionID, "iframe", true))
	require.NoError(t, err)
	p.handle(cdpconn.Event{Method: "Target.attachedToTarget", Params: attached})
	require.Len(t, ChildKindsForTest(s, p.id), 1)
	p.handle(cdpconn.Event{Method: "Target.detachedFromTarget", Params: json.RawMessage(`{"sessionId":"short-lived-child"}`)})
	assert.Empty(t, ChildKindsForTest(s, p.id))
}

func TestPageLoadEventFromChildDoesNotFinishTheMainPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-child-load", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	p.setLoading(true)
	p.handle(cdpconn.Event{SessionID: "child-session", Method: "Page.loadEventFired"})
	assert.True(t, s.Pages()[0].GetLoading())
	p.handle(cdpconn.Event{SessionID: p.sessionID, Method: "Page.loadEventFired"})
	assert.False(t, s.Pages()[0].GetLoading())
}

func TestDelayedPageTitleReadKeepsNewerTargetMetadata(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-ordered-metadata", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	started, respond := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(respond) })
	defer release()
	f.server.hook("Target.getTargetInfo", func(json.RawMessage) (any, error) {
		close(started)
		<-respond
		return map[string]any{"targetInfo": &target.Info{TargetID: p.targetID, Type: "page", URL: "https://example.test/", Title: "Earlier title"}}, nil
	})
	done := make(chan struct{})
	go func() {
		p.refreshTitle()
		close(done)
	}()
	testutil.Receive(t, started, "the old title read to start")
	s.onTargetInfoChanged(p.proc, &target.Info{TargetID: p.targetID, Type: "page", URL: "https://example.test/", Title: "Newer title"})
	release()
	testutil.Receive(t, done, "the old title reply to be processed")
	assert.Equal(t, "Newer title", s.Pages()[0].GetTitle())
}

func TestLateTargetInfoChangedAfterLoadReReadsTheDocumentTitle(t *testing.T) {
	t.Parallel()

	t.Run("during in-flight refresh", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-title-race-inflight", "")
		f.open(s)
		p := pageOf(t, s, "p1")
		started, respond := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(respond) })
		defer release()
		var calls atomic.Int32
		f.server.hook("Target.getTargetInfo", func(json.RawMessage) (any, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-respond
			}
			return map[string]any{"targetInfo": &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "More actions"}}, nil
		})
		p.lifecycleEvent(cdppage.EventLifecycleEvent{FrameID: p.mainFrameID, Name: "load"})
		testutil.Receive(t, started, "the load title read to start")
		// Delayed provisional Target.targetInfoChanged arrives from the browser session while Target.getTargetInfo is in flight.
		s.onTargetInfoChanged(p.proc, &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "127.0.0.1"})
		release()
		eventually(t, "page title to recover after delayed targetInfoChanged", func() bool {
			return s.Pages()[0].GetTitle() == "More actions"
		})
	})

	t.Run("after refresh already completed", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-title-race-after", "")
		f.open(s)
		p := pageOf(t, s, "p1")
		f.server.hook("Target.getTargetInfo", func(json.RawMessage) (any, error) {
			return map[string]any{"targetInfo": &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "More actions"}}, nil
		})
		p.lifecycleEvent(cdppage.EventLifecycleEvent{FrameID: p.mainFrameID, Name: "load"})
		eventually(t, "initial load title read", func() bool {
			return s.Pages()[0].GetTitle() == "More actions"
		})
		// Delayed provisional Target.targetInfoChanged arrives after refreshTitle already wrote the document title.
		s.onTargetInfoChanged(p.proc, &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "127.0.0.1"})
		eventually(t, "page title to re-read document title", func() bool {
			return s.Pages()[0].GetTitle() == "More actions"
		})
	})

	t.Run("provisional targetInfoChanged clobbered opening before publish", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		const pageURL = "http://127.0.0.1/"
		s, err := f.m.Session(t.Context(), SessionKey{TabID: "tab-title-race-opening", URL: pageURL})
		require.NoError(t, err)
		var targetID, sessionID atomic.Value
		f.server.hook("Target.createTarget", func(params json.RawMessage) (any, error) {
			res, err := f.server.defaultAnswer("Target.createTarget", params)
			if err == nil {
				targetID.Store(res.(map[string]any)["targetId"].(string))
			}
			return res, err
		})
		f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
			res, err := f.server.defaultAnswer("Target.attachToTarget", params)
			if err == nil {
				sessionID.Store(res.(map[string]any)["sessionId"].(string))
			}
			return res, err
		})
		f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
			var req target.GetTargetInfoParams
			_ = json.Unmarshal(params, &req)
			return map[string]any{"targetInfo": &target.Info{TargetID: req.TargetID, Type: "page", URL: pageURL, Title: "More actions"}}, nil
		})
		// Emit frameNavigated + load and then a provisional hostname Target.targetInfoChanged
		// while the page is still in pageOpenings before publishPageLocked runs.
		f.server.hook("Page.navigate", func(params json.RawMessage) (any, error) {
			res, err := f.server.defaultAnswer("Page.navigate", params)
			if err != nil {
				return nil, err
			}
			tid := targetID.Load().(string)
			sid := sessionID.Load().(string)
			loaderID := res.(map[string]any)["loaderId"].(string)
			f.server.emit(sid, "Page.frameNavigated", map[string]any{
				"frame": map[string]any{"id": "frame-1", "loaderId": loaderID, "url": pageURL, "mimeType": "text/html"},
			})
			f.server.emit(sid, "Page.lifecycleEvent", map[string]any{
				"frameId": "frame-1", "loaderId": loaderID, "name": "load", "timestamp": 1,
			})
			f.server.emit("", "Target.targetInfoChanged", map[string]any{
				"targetInfo": &target.Info{TargetID: target.ID(tid), Type: "page", URL: pageURL, Title: "127.0.0.1"},
			})
			return res, nil
		})
		require.NoError(t, s.EnsureOpen(testutil.DeadlineContext(t)))
		eventually(t, "published page to recover document title", func() bool {
			pages := s.Pages()
			return len(pages) == 1 && pages[0].GetTitle() == "More actions"
		})
	})

	t.Run("rapid lifecycle stages coalesce without cancelling in-flight read", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-title-coalesce", "")
		f.open(s)
		p := pageOf(t, s, "p1")
		started, respond := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(respond) })
		defer release()
		var calls atomic.Int32
		f.server.hook("Target.getTargetInfo", func(json.RawMessage) (any, error) {
			n := calls.Add(1)
			if n == 1 {
				close(started)
				<-respond
				return map[string]any{"targetInfo": &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "First stage"}}, nil
			}
			return map[string]any{"targetInfo": &target.Info{TargetID: p.targetID, Type: "page", URL: "http://127.0.0.1/", Title: "Final stage"}}, nil
		})
		p.lifecycleEvent(cdppage.EventLifecycleEvent{FrameID: p.mainFrameID, Name: "DOMContentLoaded"})
		testutil.Receive(t, started, "first lifecycle title read to start")
		// Fire load and networkIdle while the first read is still in flight; they must coalesce into one follow-up read.
		p.lifecycleEvent(cdppage.EventLifecycleEvent{FrameID: p.mainFrameID, Name: "load"})
		p.lifecycleEvent(cdppage.EventLifecycleEvent{FrameID: p.mainFrameID, Name: "networkIdle"})
		assert.Equal(t, int32(1), calls.Load(), "in-flight title read must serialize subsequent lifecycle triggers")
		release()
		eventually(t, "coalesced follow-up title read to publish final title", func() bool {
			return s.Pages()[0].GetTitle() == "Final stage"
		})
		assert.Equal(t, int32(2), calls.Load(), "load and networkIdle while running must coalesce into one follow-up read")
	})
}

func TestPageSerializesInitialAndNavigationHistoryReads(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-startup-history", "")
	f.open(s)
	p := newPage(s, pageOf(t, s, "p1").proc, 2, "initial-history-target", "initial-history-session")
	defer p.stop()
	reading, reply := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(reply) })
	defer release()
	var reads atomic.Int32
	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		if reads.Add(1) == 1 {
			close(reading)
			<-reply
			return map[string]any{"currentIndex": 0, "entries": []any{}}, nil
		}
		return map[string]any{"currentIndex": 1, "entries": []any{}}, nil
	})
	started := make(chan error, 1)
	go func() { started <- p.start(testutil.DeadlineContext(t), s.State().GetViewport()) }()
	testutil.Receive(t, reading, "the first history read to start")
	p.historyReads.mu.Lock()
	assert.True(t, p.historyReads.running, "the initial read holds the same reservation as navigation reads")
	p.historyReads.mu.Unlock()
	p.frameNavigated(p.sessionID, &cdp.Frame{ID: "frame-1", LoaderID: "new-loader", URL: "https://example.test/new"}, false)
	release()
	require.NoError(t, testutil.Receive(t, started, "the initial history read to finish"))
	eventually(t, "the newer history to update Back", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p.canGoBack
	})
	assert.EqualValues(t, 2, reads.Load())
}

func TestPageResumesAChildAfterItsSetupWriteTimesOut(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connReads, fakeWrites := io.Pipe()
		fakeReads, connWrites := io.Pipe()
		defer func() { _ = fakeReads.Close() }()
		defer func() { _ = fakeWrites.Close() }()
		conn := cdpconn.NewConn(connReads, connWrites)
		defer func() { _ = conn.Close() }()
		proc := &browserProcess{conn: conn}
		s := newSession(&Manager{ctx: t.Context()}, SessionKey{TabID: "tab-paused-child"})
		p := newPage(s, proc, 1, "page-target", "page-session")
		defer p.stop()
		p.attachChild(p.sessionID, target.EventAttachedToTarget{
			SessionID: "child-session", TargetInfo: &target.Info{TargetID: "child-target", Type: "worker"}, WaitingForDebugger: true,
		})
		// Chromium has not read its pipe, so the setup writer cannot finish.
		// The bubble advances to the end of the setup budget.
		<-time.After(pageCallTimeout)
		synctest.Wait()
		fake := newFakeCDPServer()
		go fake.serve(fakeReads, fakeWrites)
		synctest.Wait()
		assert.Equal(t, 1, fake.called("Runtime.runIfWaitingForDebugger"))
		assert.False(t, ended(proc.conn.Done()), "the recovered writer can continue serving the browser")
	})
}

func TestPageResumeChildDetachesOnParentSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-resume-detach", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	f.server.hook("Runtime.runIfWaitingForDebugger", func(json.RawMessage) (any, error) {
		return nil, errors.New("resume failed")
	})
	detachedOn := make(chan string, 1)
	f.server.hook("Target.detachFromTarget", func(json.RawMessage) (any, error) {
		return nil, nil
	})
	f.server.emit(p.sessionID, "Target.attachedToTarget", attachChildEvent(s, "paused-child", "iframe", true))
	eventually(t, "detachFromTarget call", func() bool {
		calls := f.server.callLog("Target.detachFromTarget")
		if len(calls) == 0 {
			return false
		}
		select {
		case detachedOn <- calls[0].sessionID:
		default:
		}
		return true
	})
	assert.Equal(t, p.sessionID, <-detachedOn, "child detach must run on the child's parent session")
}

func TestPageCallOnCancelsWhenPageRetires(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-retire-callon", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		close(started)
		<-release
		return nil, nil
	})
	done := make(chan error, 1)
	go func() {
		done <- p.callOn(t.Context(), p.sessionID, "Runtime.evaluate", nil, nil)
	}()
	testutil.Receive(t, started, "call to reach server")
	p.stop()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("callOn remained blocked after page retired")
	}
}

func TestPageStartStopsWhenDialogOpensBeforeQueueing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-start-dialog", "")
	f.open(s)
	p := newPage(s, pageOf(t, s, "p1").proc, 2, "dialog-start-target", "dialog-start-session")
	defer p.stop()
	p.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT, Message: "open"})
	beforeCalls := f.server.called("Page.enable")
	err := p.start(t.Context(), s.State().GetViewport())
	require.ErrorIs(t, err, errDialogOpen)
	assert.Equal(t, beforeCalls, f.server.called("Page.enable"), "setup must not queue commands while dialogSignal is closed")
}

func TestPageLifecycleEventFromChildDoesNotMutateMainPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-child-lifecycle", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	s.mu.Lock()
	p.mainFrameID = ""
	p.loading = true
	p.lifecycle = map[string]bool{}
	s.reopened = p
	s.mu.Unlock()

	p.handle(cdpconn.Event{
		SessionID: "oopif-session",
		Method:    "Page.lifecycleEvent",
		Params:    json.RawMessage(`{"frameId":"oopif-frame","loaderId":"l1","name":"load","timestamp":1}`),
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	assert.True(t, p.loading, "OOPIF lifecycle must not clear main page loading")
	assert.Empty(t, p.lifecycle, "OOPIF lifecycle must not mutate main page lifecycle map")
	assert.Equal(t, p, s.reopened, "OOPIF lifecycle must not clear s.reopened")
}

func TestPageLoopProcessesDialogDuringIframeSelectReport(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-binding-dialog", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	f.server.emit(p.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "child attached", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })
	f.server.emit("frame-child", "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 5, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": "frame-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "pay-frame"},
	}})
	eventually(t, "frame world", func() bool { return slices.Equal([]int{5}, worldIDsOf(s, p, "frame-child")) })

	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		close(started)
		<-release
		return map[string]any{"backendNodeId": 42}, nil
	})
	// Emit select binding on the main page session's child or main session; test both:
	// First emit on p.sessionID with a subframe world so Page.loop handles it!
	f.server.emit(p.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 6, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": "sub-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "sub-frame"},
	}})
	eventually(t, "subframe world", func() bool { return slices.Contains(worldIDsOf(s, p, p.sessionID), 6) })
	f.server.emit(p.sessionID, "Runtime.bindingCalled", map[string]any{
		"name": selectBinding, "executionContextId": 6,
		"payload": `{"popupId":"select-1","anchor":{"x":10,"y":20,"width":120,"height":24}}`,
	})
	testutil.Receive(t, started, "iframe geometry call to start")

	// A JS dialog opens on the main page while DOM.getFrameOwner is blocked.
	f.server.emit(p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "unblock"})
	deadline := time.After(2 * time.Second)
	for p.Dialog() == nil {
		select {
		case <-deadline:
			t.Fatal("Page.loop deadlocked on onBindingCalled and never processed Page.javascriptDialogOpening")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestSessionPopupPreparingTrueBeforeAttach(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-preparing", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	s.mu.Lock()
	opening := s.reservePageLocked(p.proc)
	opening.target = "popup-not-attached-yet"
	s.mu.Unlock()
	defer s.releasePageSlot(opening)

	assert.True(t, s.popupPreparing("popup-not-attached-yet"), "popupPreparing must be true even while popupPage is nil")
}

func TestPreparePopupReturnsDeadlineExceededOnViewportTimeout(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-popup-vp-timeout", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	var metricsCalls atomic.Int32
	secondStarted, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("Emulation.setDeviceMetricsOverride", func(json.RawMessage) (any, error) {
		n := metricsCalls.Add(1)
		if n == 2 {
			// Viewport changed during setup; now the resync call hangs.
			close(secondStarted)
			<-release
		}
		return nil, nil
	})
	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		// Change session viewport right before startWithCalls finishes so
		// preparePopup enters the SetDeviceMetricsOverride resync branch.
		s.mu.Lock()
		s.viewport = &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 1}
		s.mu.Unlock()
		return map[string]any{"currentIndex": 0, "entries": []any{}}, nil
	})

	s.mu.Lock()
	opening := s.reservePageLocked(p1.proc)
	opening.target = "popup-vp-target"
	s.mu.Unlock()
	defer s.releasePageSlot(opening)

	popupTimer := clock.Trap().NewTimer("browser", "popup-setup")
	defer popupTimer.Close()

	done := make(chan error, 1)
	go func() {
		p, err := s.preparePopup(opening)
		if p != nil {
			p.stop()
		}
		done <- err
	}()
	testutil.Receive(t, secondStarted, "second SetDeviceMetricsOverride to start")
	assert.Equal(t, pageCallTimeout, testutil.WaitForTimer(t, testutil.DeadlineContext(t), popupTimer))
	clock.Advance(pageCallTimeout).MustWait(t.Context())
	err := testutil.Receive(t, done, "preparePopup to time out")
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRingCircularBufferZeroAllocAndCursorCap(t *testing.T) {
	r := newRing[int](8)
	var evicted []int
	r.evict = func(v int) { evicted = append(evicted, v) }
	for i := 1; i <= 12; i++ {
		r.add(i)
	}
	assert.Equal(t, []int{1, 2, 3, 4}, evicted)
	assert.Equal(t, []int{5, 6, 7, 8, 9, 10, 11, 12}, r.newest(8))
	assert.Equal(t, []int{10, 11, 12}, r.newest(3))
	assert.Equal(t, []int{11, 12}, r.since(10))
	snap, truncated := r.snapshot(3, nil)
	assert.True(t, truncated)
	assert.Equal(t, []int{10, 11, 12}, snap)

	// Steady-state add on a full circular buffer must not allocate.
	r.evict = nil
	allocs := testing.AllocsPerRun(500, func() {
		r.add(42)
	})
	assert.Zero(t, allocs, "steady-state ring add must not allocate")

	// Per-caller cursors are capped and keep UserCaller.
	r2 := newRing[int](10)
	for i := 1; i <= 5; i++ {
		r2.add(i)
	}
	r2.read(UserCaller, false, 0, nil)
	for i := range maxRingCursors + 40 {
		r2.read("agent-"+strconv.Itoa(i), false, 0, nil)
	}
	assert.LessOrEqual(t, len(r2.cursors), maxRingCursors)
	assert.Contains(t, r2.cursors, UserCaller)
}

func TestPageApplyHistoryRevision(t *testing.T) {
	t.Parallel()
	s := &Session{}
	p := &Page{s: s, id: "p1"}

	entries := func(ids ...int64) []*cdppage.NavigationEntry {
		out := make([]*cdppage.NavigationEntry, len(ids))
		for i, id := range ids {
			out[i] = &cdppage.NavigationEntry{ID: id, URL: "http://localhost:5173/app"}
		}
		return out
	}

	snapshot := func() *leapmuxv1.BrowserPage {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p.infoLocked()
	}

	// Initial history commit establishes revision 1 with middle-of-stack flags.
	p.applyHistory(&cdppage.GetNavigationHistoryResult{
		CurrentIndex: 1,
		Entries:      entries(10, 11, 12),
	})
	info := snapshot()
	assert.Equal(t, uint64(1), info.GetHistoryRevision())
	assert.True(t, info.GetCanGoBack())
	assert.True(t, info.GetCanGoForward())

	// Identical poll does not bump history_revision.
	p.applyHistory(&cdppage.GetNavigationHistoryResult{
		CurrentIndex: 1,
		Entries:      entries(10, 11, 12),
	})
	assert.Equal(t, uint64(1), snapshot().GetHistoryRevision())

	// Same-URL pushState/replaceState entry ID change at identical index/flags bumps revision.
	p.applyHistory(&cdppage.GetNavigationHistoryResult{
		CurrentIndex: 1,
		Entries:      entries(10, 15, 12),
	})
	info = snapshot()
	assert.Equal(t, uint64(2), info.GetHistoryRevision())
	assert.True(t, info.GetCanGoBack())
	assert.True(t, info.GetCanGoForward())

	// Middle-to-edge Back updates can_go_back=false atomically with history_revision=3.
	p.applyHistory(&cdppage.GetNavigationHistoryResult{
		CurrentIndex: 0,
		Entries:      entries(10, 15, 12),
	})
	info = snapshot()
	assert.Equal(t, uint64(3), info.GetHistoryRevision())
	assert.False(t, info.GetCanGoBack())
	assert.True(t, info.GetCanGoForward())
}
