package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

// sessionFixture runs a manager whose browser is an in-process fake.
type sessionFixture struct {
	t      *testing.T
	m      *Manager
	server *fakeCDPServer
	clock  quartz.Clock

	mu      sync.Mutex
	proxies []string
	changes map[string]int
}

// startManager calls NewManager. Without a recorder in cfg, it adds one for the data
// directory of cfg, and loads the recordings there, as the Worker does.
func startManager(t *testing.T, cfg ManagerConfig) *Manager {
	t.Helper()
	if cfg.Recorder == nil {
		root := ""
		if cfg.Locate.DataDir != "" {
			root = filepath.Join(cfg.Locate.DataDir, "recordings")
		}
		cfg.Recorder = mediarecord.NewRecorder(mediarecord.Config{RootDir: root, Clock: cfg.Clock})
		cfg.Recorder.Load(t.Context())
	}
	m, err := NewManager(cfg)
	require.NoError(t, err)
	return m
}

// newSessionFixture builds the fixture; each configure function adjusts the
// manager's configuration before the manager starts.
func newSessionFixture(t *testing.T, clock quartz.Clock, configure ...func(*ManagerConfig)) *sessionFixture {
	t.Helper()
	if clock == nil {
		clock = quartz.NewReal()
	}
	f := &sessionFixture{t: t, server: newFakeCDPServer(), clock: clock, changes: map[string]int{}}
	f.server.hook("Target.createBrowserContext", func(params json.RawMessage) (any, error) {
		var p struct {
			ProxyServer string `json:"proxyServer"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.proxies = append(f.proxies, p.ProxyServer)
		f.mu.Unlock()
		return f.server.defaultAnswer("Target.createBrowserContext", params)
	})
	cfg := ManagerConfig{
		Locate: LocateConfig{DataDir: t.TempDir()},
		Clock:  clock,
		OnSessionChange: func(tabID string) {
			f.mu.Lock()
			f.changes[tabID]++
			f.mu.Unlock()
		},
	}
	for _, fn := range configure {
		fn(&cfg)
	}
	f.m = startManager(t, cfg)
	f.m.startFn = func(context.Context) (*browserProcess, error) {
		return inProcessBrowser(t, f.server, clock), nil
	}
	t.Cleanup(func() { f.m.Shutdown(5 * time.Second) })
	return f
}

func (f *sessionFixture) session(tabID, owner string) *Session {
	f.t.Helper()
	s, err := f.m.Session(f.t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: tabID, URL: AboutBlank, OwnerTabID: owner})
	require.NoError(f.t, err)
	return s
}

func (f *sessionFixture) open(s *Session) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(f.t, s.EnsureOpen(ctx))
	// The manager subscribes to the browser's own events in a goroutine and
	// then turns target discovery on. Chromium sends a discovery event only
	// after that, but the fake sends one whenever a test emits it, so a test
	// that emits one waits until the subscription exists.
	eventually(f.t, "the manager's target discovery", func() bool { return f.server.called("Target.setDiscoverTargets") > 0 })
}

func (f *sessionFixture) lastProxy() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(f.t, f.proxies, "no browser context was created")
	return f.proxies[len(f.proxies)-1]
}

func (f *sessionFixture) changeCount(tabID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes[tabID]
}

// pageOf returns the page of a session by id, in the package's own terms.
func pageOf(t *testing.T, s *Session, id string) *Page {
	t.Helper()
	p, err := s.page(id)
	require.NoError(t, err)
	return p
}

// contextOf is the session's browser context id.
func contextOf(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.contextID)
}

// popupInfo is the target info of a page that p opened.
func popupInfo(s *Session, opener *Page, targetID string) map[string]any {
	return map[string]any{"targetInfo": map[string]any{
		"targetId":         targetID,
		"type":             "page",
		"title":            "",
		"url":              "about:blank",
		"attached":         false,
		"canAccessOpener":  false,
		"openerId":         string(opener.targetID),
		"browserContextId": contextOf(s),
	}}
}

func TestSessionOpenRollsBackAFailedContext(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Target.createBrowserContext", func(params json.RawMessage) (any, error) {
		var p struct {
			ProxyServer string `json:"proxyServer"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.proxies = append(f.proxies, p.ProxyServer)
		f.mu.Unlock()
		return nil, errors.New("Failed to create a browser context")
	})
	s := f.session("tab-fail", "")
	err := s.EnsureOpen(t.Context())
	require.ErrorContains(t, err, "open the tab's browser context")
	requirePortRefuses(t, f.lastProxy())
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
	assert.Contains(t, state.GetStatusMessage(), "Failed to create a browser context")
	assert.Nil(t, s.Proxy())
}

func TestSessionOpenRollsBackAFailedPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Target.createTarget", func(json.RawMessage) (any, error) {
		return nil, errors.New("Target creation failed")
	})
	s := f.session("tab-page-fail", "")
	require.ErrorContains(t, s.EnsureOpen(t.Context()), "open a page")
	assert.Zero(t, f.server.liveContexts(), "the context of a failed open is disposed")
	requirePortRefuses(t, f.lastProxy())

	// The next use opens again from the start.
	f.server.hook("Target.createTarget", func(params json.RawMessage) (any, error) {
		return f.server.defaultAnswer("Target.createTarget", params)
	})
	f.open(s)
	assert.Equal(t, 1, f.server.liveContexts())
	assert.Equal(t, "p1", s.ActivePageID())
}

// blockContexts makes createBrowserContext wait until release runs, and
// reports each call on started.
func blockContexts(f *sessionFixture) (started <-chan struct{}, release func()) {
	gate := make(chan struct{})
	calls := make(chan struct{}, 8)
	f.server.hook("Target.createBrowserContext", func(params json.RawMessage) (any, error) {
		var p struct {
			ProxyServer string `json:"proxyServer"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.proxies = append(f.proxies, p.ProxyServer)
		f.mu.Unlock()
		calls <- struct{}{}
		<-gate
		return f.server.defaultAnswer("Target.createBrowserContext", params)
	})
	once := sync.OnceFunc(func() { close(gate) })
	f.t.Cleanup(once)
	return calls, once
}

func TestSessionCloseDuringOpenLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-closing", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-started
	f.m.CloseSession(userid.MustNew("user-1"), "tab-closing")
	release()
	require.ErrorIs(t, <-opened, errSessionClosed)
	eventually(t, "the context to be disposed", func() bool { return f.server.liveContexts() == 0 })
	requirePortRefuses(t, f.lastProxy())
	require.ErrorIs(t, s.EnsureOpen(t.Context()), errSessionClosed, "a closed session never opens again")
}

func TestSessionSuspendsWhileCreatingItsContext(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-suspend-context", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-started
	f.m.SuspendSession(s.TabID())
	release()
	require.Error(t, <-opened)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
	eventually(t, "the invalidated context to be disposed", func() bool {
		return f.server.called("Target.disposeBrowserContext") == 1 && f.server.liveContexts() == 0
	})
	requirePortRefuses(t, f.lastProxy())
	f.open(s)
	assert.Equal(t, 1, f.server.liveContexts())
}

func TestSessionSuspensionAlsoEndsACallerWaitingForItsOpen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-suspend-waiter", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-started
	waiting := make(chan struct{})
	ctx := processWaitObservation{Context: testutil.DeadlineContext(t), waiting: sync.OnceFunc(func() { close(waiting) })}
	waiter := make(chan error, 1)
	go func() { waiter <- s.EnsureOpen(ctx) }()
	<-waiting
	f.m.SuspendSession(s.TabID())
	release()
	require.ErrorIs(t, <-opened, errSessionSuspended)
	require.ErrorIs(t, <-waiter, errSessionSuspended)
	assert.Equal(t, 1, f.server.called("Target.createBrowserContext"))
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
}

func TestSessionReapsAContextCreatedAfterTheCallerCancels(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-cancel-context", "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(ctx) }()
	<-started
	cancel()
	require.ErrorIs(t, <-opened, context.Canceled)
	release()
	eventually(t, "the context returned by Chromium to be disposed", func() bool {
		return f.server.called("Target.disposeBrowserContext") == 1 && f.server.liveContexts() == 0
	})
	requirePortRefuses(t, f.lastProxy())
	assert.Zero(t, f.server.called("Target.createTarget"))
}

func TestSessionShutdownDuringOpenLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-shutdown", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-started
	shutdown := make(chan struct{})
	go func() {
		f.m.Shutdown(5 * time.Second)
		close(shutdown)
	}()
	eventually(t, "the session to close", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.closed
	})
	release()
	require.Error(t, <-opened)
	<-shutdown
	requirePortRefuses(t, f.lastProxy())
	_, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-late"})
	require.ErrorIs(t, err, ErrShutdown)
}

func TestSessionSuspendClosesTheProxyAndReopensAtTheStoredURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var navigated atomic.Value
	f.server.observe("Page.navigate", func(params json.RawMessage) {
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		navigated.Store(p.URL)
	})
	s := f.session("tab-suspend", "")
	f.open(s)
	first := f.lastProxy()
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-9", "url": "https://example.com/a", "securityOrigin": "https://example.com", "mimeType": "text/html",
	}})
	eventually(t, "the commit", func() bool { return s.URL() == "https://example.com/a" })

	f.m.SuspendSession("tab-suspend")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
	assert.Empty(t, s.State().GetPages())
	requirePortRefuses(t, first)
	assert.Zero(t, f.server.liveContexts())

	f.open(s)
	assert.NotEqual(t, first, f.lastProxy(), "a reopened session has a new proxy")
	assert.Equal(t, "https://example.com/a", navigated.Load(), "the session reopens at its stored URL")
	assert.Equal(t, "p2", s.ActivePageID(), "page ids are never reused")
}

func TestSessionAdoptsPopupsUpToTheLimit(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popups", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	for i := 2; i <= MaxPages; i++ {
		f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-"+strconv.Itoa(i)))
		want := i
		eventually(t, fmt.Sprintf("page p%d", i), func() bool { return len(s.Pages()) == want })
	}
	assert.Equal(t, "p1", s.ActivePageID(), "a popup does not take the active page")
	assert.Equal(t, "p2", s.Pages()[1].GetPageId())

	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-extra"))
	// The session logs the error after Target.closeTarget returns, so wait for
	// the entry itself. Each read returns only the entries after the last one.
	var entries []*leapmuxv1.BrowserConsoleEntry
	eventually(t, "the extra popup to close with an error", func() bool {
		console, _, err := s.Console(t.Context(), "p1", UserCaller, &leapmuxv1.BrowserConsoleQuery{})
		require.NoError(t, err)
		entries = append(entries, console.GetEntries()...)
		return len(entries) > 0
	})
	assert.Equal(t, 1, f.server.called("Target.closeTarget"))
	assert.Len(t, s.Pages(), MaxPages)
	require.Len(t, entries, 1)
	assert.Equal(t, leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, entries[0].GetLevel())
	assert.Contains(t, entries[0].GetText(), "at most 16 pages")

	// A page of another context, or one that nothing opened, is not adopted.
	foreign := popupInfo(s, p1, "foreign")
	foreign["targetInfo"].(map[string]any)["browserContextId"] = "ctx-other"
	f.server.emit("", "Target.targetCreated", foreign)
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": "popup-2"})
	eventually(t, "p2 to go", func() bool { return len(s.Pages()) == MaxPages-1 })
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-next"))
	eventually(t, "the next popup", func() bool { return len(s.Pages()) == MaxPages })
	ids := map[string]bool{}
	for _, page := range s.Pages() {
		ids[page.GetPageId()] = true
	}
	assert.False(t, ids["p2"], "a closed page's id is never reused")
	assert.True(t, ids[fmt.Sprintf("p%d", MaxPages+1)])
}

func TestSessionMovesTheActivePageWhenItsTargetEnds(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-active", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-a"))
	eventually(t, "p2", func() bool { return len(s.Pages()) == 2 })
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p1.targetID)})
	eventually(t, "p1 to go", func() bool { return len(s.Pages()) == 1 })
	assert.Equal(t, "p2", s.ActivePageID())
	assert.Empty(t, s.State().GetStatusMessage(), "a page that is not the last one goes without a reopen")
	assert.Equal(t, 1, f.server.called("Target.createTarget"), "nothing opens again while a page is left")
}

// pageIDs lists the ids of the session's pages.
func pageIDs(s *Session) []string {
	var ids []string
	for _, p := range s.Pages() {
		ids = append(ids, p.GetPageId())
	}
	return ids
}

// navigatedURLs lists the URLs of each Page.navigate, in order.
func navigatedURLs(f *fakeCDPServer) []string {
	var urls []string
	for _, c := range f.callLog("Page.navigate") {
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(c.params, &p)
		urls = append(urls, p.URL)
	}
	return urls
}

// storedSession registers a session whose payload URL is url, owned by the
// user.
func (f *sessionFixture) storedSession(tabID, url string) *Session {
	f.t.Helper()
	s, err := f.m.Session(f.t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: tabID, URL: url})
	require.NoError(f.t, err)
	return s
}

// A renderer crash ends the session's last page. Before, the session stayed
// READY with no page, and every action failed with "the browser tab has no
// page". The session now opens the page again, once, at its stored URL.
func TestSessionReopensTheLastPageWhenItCrashes(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	const stored = "https://example.com/a"
	s := f.storedSession("tab-crash-reopen", stored)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": string(p1.targetID), "status": "crashed", "errorCode": 1})
	eventually(t, "the reopened page", func() bool { return slices.Equal(pageIDs(s), []string{"p2"}) })
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Equal(t, "p2", state.GetActivePageId())
	assert.Equal(t, "The page crashed, so the tab opened it again.", state.GetStatusMessage())
	assert.Equal(t, []string{stored, stored}, navigatedURLs(f.server), "the reopen loads the stored URL")
	eventually(t, "the crashed target to close", func() bool {
		for _, c := range f.server.callLog("Target.closeTarget") {
			if strings.Contains(string(c.params), string(p1.targetID)) {
				return true
			}
		}
		return false
	})
	_, _, err := s.Console(t.Context(), "", UserCaller, &leapmuxv1.BrowserConsoleQuery{})
	require.NoError(t, err, "a call acts on the reopened page")
}

// A page that a raw CDP client closes with Page.close, or that closes itself,
// ends its target without a crash.
func TestSessionReopensTheLastPageWhenItIsClosed(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.storedSession("tab-close-reopen", AboutBlank)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p1.targetID)})
	eventually(t, "the reopened page", func() bool { return slices.Equal(pageIDs(s), []string{"p2"}) })
	assert.Equal(t, "The page was closed, so the tab opened it again.", s.State().GetStatusMessage())
	assert.Empty(t, f.server.callLog("Target.closeTarget"), "a destroyed target needs no close")
	assert.Empty(t, navigatedURLs(f.server), "about:blank loads nothing")

	// A page at about:blank counts as loaded, so its end opens it again too.
	p2 := pageOf(t, s, "p2")
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p2.targetID)})
	eventually(t, "the second reopen", func() bool { return slices.Equal(pageIDs(s), []string{"p3"}) })
}

// The reopen runs once: a reopened page that goes away before it loads is not
// opened again, so a page that crashes at its load does not loop.
func TestSessionDoesNotReopenAPageThatWentAwayBeforeItLoaded(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	const stored = "https://example.com/crashes"
	s := f.storedSession("tab-reopen-once", stored)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	release := f.server.holdLoads()
	f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": string(p1.targetID), "status": "crashed", "errorCode": 1})
	eventually(t, "the reopened page", func() bool { return slices.Equal(pageIDs(s), []string{"p2"}) })
	p2 := pageOf(t, s, "p2")
	f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": string(p2.targetID), "status": "crashed", "errorCode": 1})
	const stuck = "The page crashed again before it loaded, so the tab did not open it again. Open a page from the Pages menu, or with `leapmux browser page new`."
	eventually(t, "the message of the empty tab", func() bool { return s.State().GetStatusMessage() == stuck })
	state := s.State()
	assert.Empty(t, state.GetPages())
	assert.Empty(t, state.GetActivePageId())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Equal(t, 2, f.server.called("Target.createTarget"), "no third page opens")
	_, err := s.page("")
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, msgNoPage, notFound.Message)
	require.NoError(t, s.EnsureOpen(t.Context()), "the session is still open")

	// Another action has no page to act on.
	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: stored}}, ActionOptions{})
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, msgNoPage, notFound.Message)

	// A new page leaves the empty state, and its message.
	release()
	resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "p3", resp.GetTarget().GetPageId())
	assert.Equal(t, []string{"p3"}, resp.GetEffects().GetOpenedPageIds())
	assert.Equal(t, []string{"p3"}, pageIDs(s))
	assert.Equal(t, "p3", s.ActivePageID())
	assert.Empty(t, s.State().GetStatusMessage())
}

// A reopened page that loaded is opened again when it goes away later.
func TestSessionReopensAgainAfterTheReopenedPageLoaded(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.storedSession("tab-reopen-loaded", "https://example.com/b")
	f.open(s)
	for i, id := range []string{"p1", "p2"} {
		p := pageOf(t, s, id)
		f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": string(p.targetID), "status": "crashed", "errorCode": 1})
		want := pageID(i + 2)
		eventually(t, "page "+want, func() bool { return slices.Equal(pageIDs(s), []string{want}) })
		eventually(t, "the page to load", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.reopened == nil
		})
	}
	// A navigation of the reopened page ends the reopen's message.
	assert.Equal(t, "The page crashed, so the tab opened it again.", s.State().GetStatusMessage())
	p3 := pageOf(t, s, "p3")
	f.server.emit(p3.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-next", "url": "https://example.com/next", "securityOrigin": "https://example.com", "mimeType": "text/html",
	}})
	eventually(t, "the message to clear", func() bool { return s.State().GetStatusMessage() == "" })
}

// blockTargets makes Target.createTarget wait until release runs, and
// reports each call on started.
func blockTargets(f *sessionFixture) (started <-chan struct{}, release func()) {
	gate := make(chan struct{})
	calls := make(chan struct{}, 8)
	f.server.hook("Target.createTarget", func(params json.RawMessage) (any, error) {
		calls <- struct{}{}
		<-gate
		return f.server.defaultAnswer("Target.createTarget", params)
	})
	once := sync.OnceFunc(func() { close(gate) })
	f.t.Cleanup(once)
	return calls, once
}

// A call that needs the session's page waits for the reopen, instead of
// failing on a session with no page.
func TestSessionCallsWaitForTheReopen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.storedSession("tab-reopen-wait", AboutBlank)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	started, release := blockTargets(f)
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p1.targetID)})
	<-started
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, s.State().GetStatus())
	type openResult struct {
		err    error
		active string
	}
	opened := make(chan openResult, 1)
	go func() {
		err := s.EnsureOpen(t.Context())
		// Read at the return: a call that did not wait finds no page, because
		// the reopen cannot open one before the release.
		opened <- openResult{err, s.ActivePageID()}
	}()
	eventually(t, "the call to wait for the reopen", func() bool { return goroutineParkedIn("(*Session).EnsureOpen", "[select") })
	release()
	got := <-opened
	require.NoError(t, got.err)
	assert.Equal(t, "p2", got.active, "the call returned with the reopened page")
}

// goroutineParkedIn reports whether a goroutine whose state starts with state,
// such as "[select", runs the function fn.
func goroutineParkedIn(fn, state string) bool {
	for goroutine := range strings.SplitSeq(testutil.AllGoroutineStacks(), "\n\n") {
		header, _, _ := strings.Cut(goroutine, "\n")
		if strings.Contains(header, " "+state) && strings.Contains(goroutine, fn) {
			return true
		}
	}
	return false
}

// A suspension during the reopen wins: the session stays suspended, and the
// page that the reopen opened goes with the browser context.
func TestSessionSuspendDuringTheReopenWins(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.storedSession("tab-reopen-suspend", AboutBlank)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	started, release := blockTargets(f)
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p1.targetID)})
	<-started
	f.m.SuspendSession("tab-reopen-suspend")
	release()
	eventually(t, "the reopen to end", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.opening == nil
	})
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
	assert.Empty(t, state.GetPages())
	assert.Empty(t, state.GetStatusMessage())
	assert.Zero(t, f.server.liveContexts())
}

// A reopen that fails leaves the session without a page, and says why.
func TestSessionReportsAReopenThatFailed(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.storedSession("tab-reopen-fail", AboutBlank)
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("Target.createTarget", func(json.RawMessage) (any, error) {
		return nil, errors.New("Target creation failed")
	})
	f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": string(p1.targetID), "status": "crashed", "errorCode": 1})
	eventually(t, "the failure", func() bool {
		return strings.HasPrefix(s.State().GetStatusMessage(), "The page crashed, and the tab could not open it again: open a page: cdp: Target creation failed")
	})
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Empty(t, state.GetPages())
}

func TestSessionTracksTheTitleDialogAndChanges(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-state", "")
	before := f.changeCount("tab-state")
	f.open(s)
	assert.Greater(t, f.changeCount("tab-state"), before, "OnSessionChange runs for each change")
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	p1 := pageOf(t, s, "p1")

	f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{
		"targetId": string(p1.targetID), "type": "page", "title": "Hello", "url": "https://example.com/",
		"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
	}})
	testutil.Receive(t, changes, "a change signal")
	eventually(t, "the title", func() bool { return s.Pages()[0].GetTitle() == "Hello" })

	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "https://example.com/", "message": "Sure?", "type": "confirm", "hasBrowserHandler": false, "defaultPrompt": ""})
	eventually(t, "the dialog", func() bool { return s.State().GetDialog() != nil })
	assert.Equal(t, leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, s.State().GetDialog().GetKind())
	assert.Equal(t, "Sure?", s.State().GetDialog().GetMessage())
	f.server.emit(p1.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": true, "userInput": ""})
	eventually(t, "the dialog to close", func() bool { return s.State().GetDialog() == nil })
}

func TestSessionReadsTheHistoryAgainWhenTheBrowserCommitsANewURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-history-commit", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	before := f.server.called("Page.getNavigationHistory")
	info := func(title, url string) map[string]any {
		return map[string]any{"targetInfo": map[string]any{
			"targetId": string(p1.targetID), "type": "page", "title": title, "url": url,
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		}}
	}

	f.server.emit("", "Target.targetInfoChanged", info("Hello", "https://example.com/next"))
	eventually(t, "a history read after the new URL", func() bool { return f.server.called("Page.getNavigationHistory") == before+1 })

	// A new title alone is no navigation, so it reads no history.
	f.server.emit("", "Target.targetInfoChanged", info("Hello again", "https://example.com/next"))
	eventually(t, "the title", func() bool { return s.Pages()[0].GetTitle() == "Hello again" })
	assert.Equal(t, before+1, f.server.called("Page.getNavigationHistory"))
}

func TestSessionReadsCommittedHistoryAfterTheRendererReportsTheSameURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-history-commit-after-renderer", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	const earlierURL = "https://example.com/earlier"
	const laterURL = "https://example.com/later"
	var committed atomic.Bool
	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		index := 1
		if committed.Load() {
			index = 0
		}
		return map[string]any{
			"currentIndex": index,
			"entries": []any{
				map[string]any{"id": 1, "url": earlierURL, "transitionType": "link"},
				map[string]any{"id": 2, "url": laterURL, "transitionType": "link"},
			},
		}, nil
	})

	before := f.server.called("Page.getNavigationHistory")
	f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-earlier", "url": earlierURL,
	}})
	eventually(t, "the early history read to complete", func() bool {
		p.historyReads.mu.Lock()
		defer p.historyReads.mu.Unlock()
		return !p.historyReads.running && f.server.called("Page.getNavigationHistory") == before+1
	})
	page := s.Pages()[0]
	assert.Equal(t, earlierURL, page.GetUrl())
	assert.False(t, page.GetCanGoForward(), "the browser has not committed the Back step")

	committed.Store(true)
	f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{
		"targetId": string(p.targetID), "type": "page", "title": page.GetTitle(), "url": earlierURL,
		"attached": true, "browserContextId": contextOf(s),
	}})
	eventually(t, "Forward to become available after the browser commits Back", func() bool {
		return s.Pages()[0].GetCanGoForward()
	})
}

func TestTargetInfoReadDuringPendingNavigationDoesNotSuppressCommittedHistoryRefresh(t *testing.T) {
	t.Parallel()

	t.Run("published page", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-pending-gettargetinfo", "")
		f.open(s)
		p := pageOf(t, s, "p1")
		const nextURL = "https://example.com/a"

		var committed atomic.Bool
		f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
			if !committed.Load() {
				return map[string]any{
					"currentIndex": 0,
					"entries": []any{
						map[string]any{"id": 1, "url": AboutBlank, "transitionType": "auto_toplevel"},
					},
				}, nil
			}
			return map[string]any{
				"currentIndex": 1,
				"entries": []any{
					map[string]any{"id": 1, "url": AboutBlank, "transitionType": "auto_toplevel"},
					map[string]any{"id": 2, "url": nextURL, "transitionType": "typed"},
				},
			}, nil
		})
		// Chromium's Target.getTargetInfo reads WebContents::GetVisibleURL(), which
		// already returns a pending navigation's URL before NavigationController commits.
		f.server.hook("Target.getTargetInfo", func(json.RawMessage) (any, error) {
			return map[string]any{"targetInfo": &target.Info{
				TargetID: p.targetID, Type: "page", URL: nextURL, Title: AboutBlank,
				Attached: true, BrowserContextID: cdp.BrowserContextID(contextOf(s)),
			}}, nil
		})

		p.refreshTitle()
		assert.Equal(t, AboutBlank, s.Pages()[0].GetUrl(), "uncommitted URL from Target.getTargetInfo must not replace committed URL")
		assert.False(t, s.Pages()[0].GetCanGoBack())

		before := f.server.called("Page.getNavigationHistory")
		f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-a", "url": nextURL,
		}})
		eventually(t, "renderer history read before browser commit to finish", func() bool {
			p.historyReads.mu.Lock()
			defer p.historyReads.mu.Unlock()
			return !p.historyReads.running && f.server.called("Page.getNavigationHistory") >= before+1
		})
		assert.False(t, s.Pages()[0].GetCanGoBack(), "browser has not committed history yet")

		committed.Store(true)
		f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{
			"targetId": string(p.targetID), "type": "page", "title": "example.com", "url": nextURL,
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		}})
		eventually(t, "Back to become available after browser commits navigation", func() bool {
			return s.Pages()[0].GetCanGoBack()
		})
	})

	t.Run("opening page before publish", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		const nextURL = "https://example.com/a"
		s, err := f.m.Session(t.Context(), SessionKey{TabID: "tab-opening-pending-gettargetinfo", URL: nextURL})
		require.NoError(t, err)

		var targetID, sessionID atomic.Value
		var committed atomic.Bool
		titleReadDone := make(chan struct{})
		titleReadOnce := sync.OnceFunc(func() { close(titleReadDone) })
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
		f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
			if !committed.Load() {
				return map[string]any{
					"currentIndex": 0,
					"entries": []any{
						map[string]any{"id": 1, "url": AboutBlank, "transitionType": "auto_toplevel"},
					},
				}, nil
			}
			return map[string]any{
				"currentIndex": 1,
				"entries": []any{
					map[string]any{"id": 1, "url": AboutBlank, "transitionType": "auto_toplevel"},
					map[string]any{"id": 2, "url": nextURL, "transitionType": "typed"},
				},
			}, nil
		})
		f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
			var req target.GetTargetInfoParams
			_ = json.Unmarshal(params, &req)
			titleReadOnce()
			return map[string]any{"targetInfo": &target.Info{
				TargetID: req.TargetID, Type: "page", URL: nextURL, Title: AboutBlank,
				Attached: true, BrowserContextID: cdp.BrowserContextID(contextOf(s)),
			}}, nil
		})
		f.server.hook("Page.navigate", func(params json.RawMessage) (any, error) {
			res, err := f.server.defaultAnswer("Page.navigate", params)
			if err != nil {
				return nil, err
			}
			sid := sessionID.Load().(string)
			loaderID := res.(map[string]any)["loaderId"].(string)
			// Trigger about:blank's load lifecycle refresh while nextURL is pending,
			// wait for it to record on the opening, then commit frameNavigated before
			// the browser commits history.
			f.server.emit(sid, "Page.lifecycleEvent", map[string]any{
				"frameId": "frame-1", "loaderId": "initial", "name": "load", "timestamp": 1,
			})
			testutil.Receive(t, titleReadDone, "opening Target.getTargetInfo to return pending URL")
			// Wait until updateTargetInfoLocked records the Target.getTargetInfo reply on the opening.
			eventually(t, "opening targetInfo to be populated by refreshTitle", func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				for opening := range s.pageOpenings {
					if opening.targetInfo != nil && opening.targetInfo.URL == nextURL {
						return true
					}
				}
				return false
			})
			f.server.emit(sid, "Page.frameNavigated", map[string]any{
				"frame": map[string]any{"id": "frame-1", "loaderId": loaderID, "url": nextURL, "mimeType": "text/html"},
			})
			return res, nil
		})

		require.NoError(t, s.EnsureOpen(testutil.DeadlineContext(t)))
		p := pageOf(t, s, "p1")
		eventually(t, "initial renderer history read to settle", func() bool {
			p.historyReads.mu.Lock()
			defer p.historyReads.mu.Unlock()
			return !p.historyReads.running
		})
		assert.False(t, s.Pages()[0].GetCanGoBack(), "browser has not committed history yet")

		committed.Store(true)
		f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{
			"targetId": targetID.Load().(string), "type": "page", "title": "example.com", "url": nextURL,
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		}})
		eventually(t, "Back to become available after browser commits navigation", func() bool {
			return s.Pages()[0].GetCanGoBack()
		})
	})
}

func TestSessionConsoleQueries(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-console", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", map[string]any{"type": "log", "args": []any{map[string]any{"type": "string", "value": "hello"}, map[string]any{"type": "number", "value": 42}}, "executionContextId": 1, "timestamp": 1})
	f.server.emit(p1.sessionID, "Runtime.exceptionThrown", map[string]any{"timestamp": 2, "exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 4, "columnNumber": 0, "url": "https://example.com/app.js", "exception": map[string]any{"type": "object", "description": "Error: boom"}}})
	f.server.emit(p1.sessionID, "Log.entryAdded", map[string]any{"entry": map[string]any{"source": "network", "level": "warning", "text": "slow", "timestamp": 3}})
	eventually(t, "three entries", func() bool {
		res, _, err := s.Console(t.Context(), "", "probe", &leapmuxv1.BrowserConsoleQuery{IncludeRead: true})
		return err == nil && len(res.GetEntries()) == 3
	})

	user, _, err := s.Console(t.Context(), "", UserCaller, &leapmuxv1.BrowserConsoleQuery{})
	require.NoError(t, err)
	require.Len(t, user.GetEntries(), 3)
	assert.Equal(t, "hello 42", user.GetEntries()[0].GetText())
	assert.Equal(t, "Error: boom", user.GetEntries()[1].GetText())
	assert.Equal(t, int32(5), user.GetEntries()[1].GetLine(), "CDP lines are 0-based; the entry's are 1-based")
	assert.Equal(t, []uint64{1, 2, 3}, []uint64{user.GetEntries()[0].GetSeq(), user.GetEntries()[1].GetSeq(), user.GetEntries()[2].GetSeq()})

	again, _, err := s.Console(t.Context(), "", UserCaller, &leapmuxv1.BrowserConsoleQuery{})
	require.NoError(t, err)
	assert.Empty(t, again.GetEntries(), "the user's cursor moved past what it read")

	errorsOnly, _, err := s.Console(t.Context(), "", "agent-tab", &leapmuxv1.BrowserConsoleQuery{MinLevel: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING})
	require.NoError(t, err)
	require.Len(t, errorsOnly.GetEntries(), 2, "an agent's cursor is its own")
	assert.Equal(t, "slow", errorsOnly.GetEntries()[1].GetText())

	limited, _, err := s.Console(t.Context(), "", "other-agent", &leapmuxv1.BrowserConsoleQuery{Limit: 1})
	require.NoError(t, err)
	assert.Len(t, limited.GetEntries(), 1)
	assert.True(t, limited.GetTruncated())

	for _, limit := range []int32{-1, maxConsoleLimit + 1} {
		_, _, err := s.Console(t.Context(), "", UserCaller, &leapmuxv1.BrowserConsoleQuery{Limit: limit})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "limit %d", limit)
	}
	_, _, err = s.Console(t.Context(), "p9", UserCaller, &leapmuxv1.BrowserConsoleQuery{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
}

func requestEvent(id, url string, headers map[string]any) map[string]any {
	return map[string]any{
		"requestId": id, "loaderId": "loader-1", "documentURL": url, "timestamp": 10.0, "wallTime": 1700000000.0,
		"initiator": map[string]any{"type": "other"}, "redirectHasExtraInfo": false, "type": "Fetch",
		"request": map[string]any{"url": url, "method": "GET", "headers": headers, "initialPriority": "High", "referrerPolicy": "no-referrer"},
	}
}

func TestSessionNetworkQueries(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Network.getResponseBody", func(json.RawMessage) (any, error) {
		return map[string]any{"body": base64.StdEncoding.EncodeToString([]byte("0123456789")), "base64Encoded": true}, nil
	})
	s := f.session("tab-net", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r1", "https://example.com/api", map[string]any{"Cookie": "sid=secret", "Accept": "application/json"}))
	f.server.emit(p1.sessionID, "Network.responseReceived", map[string]any{"requestId": "r1", "loaderId": "loader-1", "timestamp": 10.5, "type": "Fetch", "hasExtraInfo": false,
		"response": map[string]any{"url": "https://example.com/api", "status": 200, "statusText": "OK", "headers": map[string]any{"Set-Cookie": "sid=new", "Content-Type": "application/json"}, "mimeType": "application/json", "charset": "", "connectionReused": false, "connectionId": 1, "encodedDataLength": 10, "securityState": "secure"}})
	f.server.emit(p1.sessionID, "Network.loadingFinished", map[string]any{"requestId": "r1", "timestamp": 10.75, "encodedDataLength": 10})
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r2", "https://example.com/missing", map[string]any{}))
	f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": "r2", "timestamp": 11.0, "type": "Fetch", "errorText": "net::ERR_NAME_NOT_RESOLVED", "canceled": false})
	eventually(t, "both requests to settle", func() bool {
		res, _, err := s.NetworkList(t.Context(), "", "probe", &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true, FailedOnly: true})
		return err == nil && len(res.GetEntries()) == 1
	})

	list, _, err := s.NetworkList(t.Context(), "", "agent-tab", &leapmuxv1.BrowserNetworkListQuery{UrlContains: "/api"})
	require.NoError(t, err)
	require.Len(t, list.GetEntries(), 1)
	entry := list.GetEntries()[0]
	assert.Equal(t, int32(200), entry.GetStatus())
	assert.Equal(t, int64(750), entry.GetDurationMs())
	assert.Equal(t, int64(10), entry.GetEncodedBytes())

	got, _, err := s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "r1", IncludeBodies: true, MaxBodyBytes: 4})
	require.NoError(t, err)
	assert.Equal(t, []*leapmuxv1.BrowserHeader{{Name: "Accept", Value: "application/json"}, {Name: "Cookie", Value: redactedValue}}, got.GetRequestHeaders())
	assert.Equal(t, []*leapmuxv1.BrowserHeader{{Name: "Content-Type", Value: "application/json"}, {Name: "Set-Cookie", Value: redactedValue}}, got.GetResponseHeaders())
	assert.Equal(t, []byte("0123"), got.GetResponseBody())
	assert.True(t, got.GetBodyTruncated())

	failed, _, err := s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "r2", IncludeBodies: true})
	require.NoError(t, err)
	assert.Equal(t, "net::ERR_NAME_NOT_RESOLVED", failed.GetEntry().GetFailure())
	assert.Empty(t, failed.GetResponseBody(), "a failed request has no body to read")

	_, _, err = s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "nope"})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	_, _, err = s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	_, _, err = s.NetworkGet(t.Context(), "", &leapmuxv1.BrowserNetworkGetQuery{RequestId: "r1", MaxBodyBytes: maxBodyBytes + 1})
	require.ErrorAs(t, err, &argErr)
}

func TestRingCursorsAndCapacity(t *testing.T) {
	t.Parallel()
	var evicted []int
	r := newRing[int](3)
	r.evict = func(v int) { evicted = append(evicted, v) }
	for v := 1; v <= 3; v++ {
		assert.Equal(t, uint64(v), r.add(v))
	}
	got, truncated := r.read("a", false, 0, nil)
	assert.Equal(t, []int{1, 2, 3}, got)
	assert.False(t, truncated)
	got, _ = r.read("a", false, 0, nil)
	assert.Empty(t, got, "a caller reads each entry once")
	got, _ = r.read("b", false, 2, nil)
	assert.Equal(t, []int{1, 2}, got, "each caller has its own cursor")
	got, _ = r.read("b", false, 0, nil)
	assert.Equal(t, []int{3}, got)
	got, _ = r.read("a", true, 0, nil)
	assert.Equal(t, []int{1, 2, 3}, got, "include_read returns the read entries too")

	assert.Equal(t, uint64(4), r.add(4))
	assert.Equal(t, uint64(5), r.add(5))
	assert.Equal(t, []int{1, 2}, evicted, "the oldest entries leave first")
	got, _ = r.read("a", true, 0, nil)
	assert.Equal(t, []int{3, 4, 5}, got)
	assert.Equal(t, []int{4, 5}, r.since(3))
	assert.Equal(t, uint64(5), r.lastSeq())

	odd, _ := r.read("c", false, 0, func(v int) bool { return v%2 == 1 })
	assert.Equal(t, []int{3, 5}, odd)
	got, _ = r.read("c", false, 0, nil)
	assert.Empty(t, got, "a filtered read moves the cursor past the skipped entries")
}

func TestRingOverflowKeepsTheNewestEntries(t *testing.T) {
	t.Parallel()
	r := newRing[int](consoleRingSize)
	for v := 1; v <= consoleRingSize+1; v++ {
		r.add(v)
	}
	got, _ := r.read("user", true, 0, nil)
	require.Len(t, got, consoleRingSize)
	assert.Equal(t, 2, got[0], "the 501st entry pushed out the first")
	assert.Equal(t, consoleRingSize+1, got[len(got)-1])
}

func TestPageEvictsARequestFromItsIndexWithTheRing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-evict", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	for i := 0; i <= networkRingSize; i++ {
		f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r"+strconv.Itoa(i), "https://example.com/"+strconv.Itoa(i), map[string]any{}))
	}
	eventually(t, "every request", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.network.lastSeq() == networkRingSize+1
	})
	s.mu.Lock()
	indexed := len(p1.requests)
	_, first := p1.requests["r0"]
	s.mu.Unlock()
	assert.Equal(t, networkRingSize, indexed, "the index holds no more than the ring")
	assert.False(t, first, "the request that left the ring left the index")
}

func TestSessionStatusAfterAnUnavailableStart(t *testing.T) {
	t.Parallel()
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	m.startFn = func(context.Context) (*browserProcess, error) {
		return nil, &UnavailableError{Reason: "no browser here", InstallCommand: "leapmux daemon worker browser setup"}
	}
	s, err := m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-none"})
	require.NoError(t, err)
	require.Error(t, s.EnsureOpen(t.Context()))
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, s.State().GetStatus())
	assert.Equal(t, "no browser here", s.State().GetStatusMessage())
	assert.Equal(t, "leapmux daemon worker browser setup", s.State().GetInstallCommand())
	assert.Equal(t, AboutBlank, s.URL(), "an empty payload URL reads as about:blank")
}

// The open of a session waits until the page commits the stored URL, so the
// first action runs on that page after the main frame navigates.
func TestSessionOpenWaitsUntilThePageCommitsTheStoredURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	const stored = "http://localhost:5173/settings"
	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-stored", URL: stored, OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	subscribers := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.subscribers)
	}
	baseline := subscribers()
	release := f.server.holdCommits()
	defer release()

	var openErr error
	done := make(chan struct{})
	go func() {
		openErr = s.EnsureOpen(t.Context())
		close(done)
	}()
	// The open either returns while the commit is held, which is the defect,
	// or subscribes to the session's changes to wait for the commit.
	waiting := make(chan struct{})
	go func() {
		defer close(waiting)
		for subscribers() <= baseline {
			select {
			case <-done:
				return
			default:
				runtime.Gosched()
			}
		}
	}()
	<-waiting
	select {
	case <-done:
		require.NoError(t, openErr)
		t.Fatalf("the open returned before the page committed %s; the page is at %s", stored, pageOf(t, s, "").URL())
	default:
	}
	release()
	<-done
	require.NoError(t, openErr)
	assert.Equal(t, stored, pageOf(t, s, "").URL())
}

func TestSessionStateOfANewSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	register := func(key SessionKey) *Session {
		t.Helper()
		s, err := f.m.Session(t.Context(), key)
		require.NoError(t, err)
		return s
	}
	user := register(SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-user"})
	owned := register(SessionKey{UserID: userid.MustNew("user-2"), TabID: "tab-owned", URL: "https://example.com/a", OwnerTabID: "agent-tab"})
	restored := register(SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-restored", Restored: true})

	state := user.State()
	assert.Equal(t, "tab-user", state.GetTabId())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, state.GetStatus())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, state.GetController(), "the user's own tab starts under the user")
	assert.Equal(t, int32(defaultViewportWidth), state.GetViewport().GetWidth())
	assert.Equal(t, int32(defaultViewportHeight), state.GetViewport().GetHeight())
	assert.InDelta(t, 1.0, state.GetViewport().GetDeviceScaleFactor(), 0)
	assert.Empty(t, state.GetPages())
	assert.Empty(t, user.key.OwnerTabID)
	assert.Equal(t, AboutBlank, user.URL())

	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, owned.Controller(), "a tab that an agent opened starts under the agents")
	assert.Equal(t, "agent-tab", owned.key.OwnerTabID)
	assert.Equal(t, "user-2", owned.UserID().String())
	assert.Equal(t, "https://example.com/a", owned.URL())

	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, restored.State().GetStatus(),
		"a tab from before the Worker's start reports its reload before it opens")
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "a registration opens nothing")
}

// A caller that leaves while another call opens the session fails alone: the
// open goes on for the other call.
func TestSessionOpenThatGivesUpLeavesTheSharedOpen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockContexts(f)
	s := f.session("tab-give-up", "")
	first := make(chan error, 1)
	go func() { first <- s.EnsureOpen(t.Context()) }()
	<-started

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, s.EnsureOpen(ctx), context.Canceled)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, s.State().GetStatus())
	release()
	require.NoError(t, <-first)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.Equal(t, 1, f.server.called("Target.createBrowserContext"), "the call that left started no open of its own")
}

// A close during the first page's creation stops the open before it can
// attach to the new target. The context and proxy close.
func TestSessionCloseWhileItsFirstPageOpensLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	started, release := blockTargets(f)
	s := f.session("tab-late-close", "")
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(t.Context()) }()
	<-started
	f.m.CloseSession(userid.MustNew("user-1"), "tab-late-close")
	release()
	require.ErrorIs(t, <-opened, errSessionClosed)
	assert.Zero(t, f.server.called("Target.attachToTarget"), "the closed session cannot attach to the new target")
	assert.Zero(t, f.server.liveContexts(), "the open disposed of its context before it returned")
	requirePortRefuses(t, f.lastProxy())
	assert.Empty(t, s.State().GetPages())
	assert.Nil(t, s.Proxy())
}

// targetIDOf is the targetId param of a call.
func targetIDOf(c fakeCall) string {
	var p struct {
		TargetID string `json:"targetId"`
	}
	_ = json.Unmarshal(c.params, &p)
	return p.TargetID
}

// An open whose page fails at a later step undoes the steps before it: the
// page's target closes, the browser context goes, and so does the proxy.
func TestSessionOpenUndoesAFailedStep(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		method string
		want   string
		// opened is whether a page target existed when the step failed.
		opened bool
	}{
		{"the download directory", "Browser.setDownloadBehavior", "set the tab's download directory", false},
		{"the attach", "Target.attachToTarget", "attach to a page", true},
		{"the page's preparation", "Page.enable", "prepare a page (Page.enable)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			f.server.hook(tc.method, func(json.RawMessage) (any, error) {
				return nil, errors.New("Internal error")
			})
			s := f.session("tab-undo", "")
			err := s.EnsureOpen(t.Context())
			require.ErrorContains(t, err, tc.want)
			state := s.State()
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
			assert.Contains(t, state.GetStatusMessage(), tc.want)
			assert.Empty(t, state.GetPages())
			assert.Nil(t, s.Proxy())
			assert.Zero(t, f.server.liveContexts())
			requirePortRefuses(t, f.lastProxy())
			created := f.server.callLog("Target.attachToTarget")
			closed := f.server.callLog("Target.closeTarget")
			if !tc.opened {
				assert.Zero(t, f.server.called("Target.createTarget"))
				assert.Empty(t, closed)
				return
			}
			require.Len(t, created, 1)
			require.Len(t, closed, 1, "the page target that the open created is closed")
			assert.Equal(t, targetIDOf(created[0]), targetIDOf(closed[0]))
		})
	}
}

// A stored URL that the rule refuses never loads: the open fails before it
// creates a page.
func TestSessionOpenRefusesAStoredURLThatIsNotAllowed(t *testing.T) {
	t.Parallel()
	for _, url := range []string{"file:///etc/passwd", "javascript:alert(1)"} {
		t.Run(url, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.storedSession("tab-refused-url", url)
			require.ErrorIs(t, s.EnsureOpen(t.Context()), ErrURLNotAllowed)
			assert.Zero(t, f.server.called("Target.createTarget"))
			assert.Zero(t, f.server.liveContexts())
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
		})
	}
}

// A stored URL that does not load still opens the session: the tab shows its
// page, and keeps the URL to reopen at.
func TestSessionOpenKeepsAStoredURLThatDoesNotLoad(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	const stored = "https://unreachable.example/"
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		return nil, errors.New("Cannot navigate to invalid URL")
	})
	s := f.storedSession("tab-no-load", stored)
	f.open(s)
	state := s.State()
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Empty(t, state.GetStatusMessage())
	assert.Equal(t, []string{"p1"}, pageIDs(s))
	assert.Equal(t, []string{stored}, navigatedURLs(f.server))
	assert.Equal(t, stored, s.URL())
}

// A popup that the session cannot attach to is left alone; it takes no page
// id, and the next popup is adopted.
func TestSessionIgnoresAPopupThatItCouldNotAttach(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-broken-popup", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	refused := make(chan struct{})
	f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
		if targetIDOf(fakeCall{params: params}) == "popup-broken" {
			close(refused)
			return nil, errors.New("No target with given id found")
		}
		return f.server.defaultAnswer("Target.attachToTarget", params)
	})
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-broken"))
	<-refused
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-good"))
	eventually(t, "the next popup", func() bool { return len(s.Pages()) == 2 })
	assert.Equal(t, []string{"p1", "p2"}, pageIDs(s))
	assert.Equal(t, "popup-good", string(pageOf(t, s, "p2").targetID))
}

func TestSessionNavigateRefusesAPageItDoesNotHave(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-navigate", "")
	var notFound *NotFoundError
	require.ErrorAs(t, s.Navigate(t.Context(), "", "https://example.com/"), &notFound)
	assert.Equal(t, msgNoPage, notFound.Message, "a session that never opened has no page")
	f.open(s)
	require.ErrorAs(t, s.Navigate(t.Context(), "p9", "https://example.com/"), &notFound)
	assert.Equal(t, "the browser tab has no page p9", notFound.Message)
	assert.Empty(t, navigatedURLs(f.server))
}

// A closed session stays closed: a later suspension or close changes and
// publishes nothing.
func TestSessionIgnoresASuspendOrCloseAfterItsClose(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-closed", "")
	f.open(s)
	f.m.CloseSession(userid.MustNew("user-1"), "tab-closed")
	before := f.changeCount("tab-closed")
	status := s.State().GetStatus()

	s.suspend("The browser stopped unexpectedly. The next use starts it again.")
	s.close()
	assert.Equal(t, before, f.changeCount("tab-closed"))
	assert.Equal(t, status, s.State().GetStatus())
	assert.Empty(t, s.State().GetStatusMessage())
	require.ErrorIs(t, s.EnsureOpen(t.Context()), errSessionClosed)
}

func TestPageEndText(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "The page crashed", pageCrashed.endText(false))
	assert.Equal(t, "The page crashed", pageCrashed.endText(true), "a crash is a crash in a window too")
	assert.Equal(t, "The page was closed", pageClosed.endText(false))
	assert.Equal(t, "The page's window was closed", pageClosed.endText(true))
}

func TestSessionReadyStateIdentifiesTheRestart(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, err := f.m.Session(t.Context(), SessionKey{
		UserID:   userid.MustNew("user-1"),
		TabID:    "tab-restored",
		URL:      AboutBlank,
		Restored: true,
	})
	require.NoError(t, err)
	initial := s.State()
	require.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, initial.GetStatus())
	f.open(s)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	first := s.State().GetRestartId()
	require.NotEmpty(t, first)
	assert.Equal(t, first, initial.GetRestartId())

	s.suspend("")
	second := s.State().GetRestartId()
	require.NotEmpty(t, second)
	assert.NotEqual(t, first, second)
	f.open(s)
	assert.Equal(t, second, s.State().GetRestartId())

	fresh := f.session("tab-fresh", "")
	f.open(fresh)
	assert.Empty(t, fresh.State().GetRestartId())
}

func TestSessionSharesLastPageSlotBetweenExplicitOpenAndPopup(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-page-slot", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	for range MaxPages - 2 {
		_, err := s.openPage(t.Context(), AboutBlank, false)
		require.NoError(t, err)
	}
	explicitSetup := make(chan struct{})
	release := make(chan struct{})
	var first sync.Once
	f.server.hook("Page.getNavigationHistory", func(params json.RawMessage) (any, error) {
		wait := false
		first.Do(func() { wait = true })
		if wait {
			close(explicitSetup)
			<-release
		}
		return f.server.defaultAnswer("Page.getNavigationHistory", params)
	})
	opened := make(chan error, 1)
	go func() {
		_, err := s.openPage(t.Context(), AboutBlank, false)
		opened <- err
	}()
	<-explicitSetup
	s.onTargetCreated(p1.proc, &target.Info{Type: "page", TargetID: "competing-popup", OpenerID: p1.targetID, BrowserContextID: s.contextID})
	close(release)
	require.NoError(t, <-opened)
	assert.Len(t, s.Pages(), MaxPages)
	eventually(t, "the excess popup explanation", func() bool {
		console, _, err := s.Console(t.Context(), p1.id, UserCaller, &leapmuxv1.BrowserConsoleQuery{})
		return err == nil && len(console.GetEntries()) == 1 && strings.Contains(console.GetEntries()[0].GetText(), "at most 16 pages")
	})
	assert.Equal(t, 1, f.server.called("Target.closeTarget"), "the new popup closes while the last slot is reserved")
}

func TestSessionDoesNotPublishAnExplicitPageThatEndedDuringSetup(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-ended-setup", "")
	f.open(s)
	proc := pageOf(t, s, "p1").proc
	var attaching atomic.Value
	f.server.observe("Target.attachToTarget", func(params json.RawMessage) {
		var req target.AttachToTargetParams
		if json.Unmarshal(params, &req) == nil {
			attaching.Store(req.TargetID)
		}
	})
	f.server.hook("Page.getNavigationHistory", func(params json.RawMessage) (any, error) {
		s.onTargetDestroyed(proc, attaching.Load().(target.ID), pageClosed)
		return f.server.defaultAnswer("Page.getNavigationHistory", params)
	})
	_, err := s.openPage(t.Context(), AboutBlank, true)
	require.Error(t, err)
	assert.Equal(t, []string{"p1"}, pageIDs(s))
	assert.Equal(t, "p1", s.ActivePageID())
}

func TestSessionClearsSelectPopupWhenSwitchingPages(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-switch-popup", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	second, err := s.openPage(t.Context(), AboutBlank, false)
	require.NoError(t, err)
	s.mu.Lock()
	s.popup = &popup{page: p1, state: &leapmuxv1.BrowserSelectPopup{}}
	s.mu.Unlock()
	require.NotNil(t, s.State().GetSelectPopup())
	require.NoError(t, s.selectPage(second.id))
	require.NoError(t, s.selectPage(p1.id))
	assert.Nil(t, s.State().GetSelectPopup(), "a page switch retires the old popup")
}

func TestSessionPublishesATitleReportedDuringPageSetup(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-opening-title", "")
	f.open(s)
	proc := pageOf(t, s, "p1").proc
	const pageURL = "http://localhost:12345/"
	s.mu.Lock()
	opening := s.reservePageLocked(proc)
	opening.target = "opening-target"
	pending := newPage(s, proc, 2, opening.target, "opening-session")
	pending.url = pageURL
	s.mu.Unlock()
	s.onTargetInfoChanged(proc, &target.Info{TargetID: opening.target, Type: "page", URL: pageURL, Title: "Title during setup"})
	s.mu.Lock()
	err := s.publishPageLocked(opening, pending)
	s.mu.Unlock()
	require.NoError(t, err)
	pages := s.State().GetPages()
	require.Len(t, pages, 2)
	assert.Equal(t, "Title during setup", pages[1].GetTitle())
}

func TestSessionReleasesPickerWhenTheLastPageEnds(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-ended-picker", "agent")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	require.True(t, s.PickerActive())
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller())
	func() {
		_ = s.actionMu.Lock(context.Background())
		defer s.actionMu.Unlock()
		s.onTargetDestroyed(p1.proc, p1.targetID, pageClosed)
		assert.False(t, s.PickerActive(), "the picker ends before the replacement opens")
		assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller(), "the temporary picker lease ends without waiting for the action lock")
		require.NoError(t, s.EnsureOpen(testutil.DeadlineContext(t)), "reopening cannot wait for the action lock")
	}()
	require.Equal(t, "p2", s.ActivePageID())
	eventually(t, "picker teardown and hand-back", func() bool {
		return !s.PickerActive() && s.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	})
	assert.Contains(t, s.State().GetStatusMessage(), "the tab opened it again")
}

func TestSessionReopenDiscardsATargetThatEndedBeforeItsCreationReply(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-reopen-early-end", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("Target.createTarget", func(json.RawMessage) (any, error) {
		const vanished = "target-vanished"
		s.onTargetDestroyed(p1.proc, vanished, pageClosed)
		return map[string]any{"targetId": vanished}, nil
	})
	s.onTargetDestroyed(p1.proc, p1.targetID, pageClosed)
	require.NoError(t, s.EnsureOpen(testutil.DeadlineContext(t)))
	state := s.State()
	assert.Empty(t, state.GetPages())
	assert.Contains(t, state.GetStatusMessage(), "the tab could not open it again")
	assert.Equal(t, 2, f.server.called("Target.createTarget"))
	assert.Equal(t, 1, f.server.called("Target.attachToTarget"), "Chromium had already removed the replacement target")
}

func TestSessionClosesAPageCreatedDuringCancellation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-canceled-create", "")
	f.open(s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const targetID = "target-after-cancel"
	requested, respond := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(respond) })
	defer release()
	f.server.hook("Target.createTarget", func(json.RawMessage) (any, error) {
		close(requested)
		<-respond
		return map[string]any{"targetId": targetID}, nil
	})
	opened := make(chan error, 1)
	go func() {
		_, err := s.openPage(ctx, AboutBlank, false)
		opened <- err
	}()
	testutil.Receive(t, requested, "Chromium to accept the creation request")
	cancel()
	require.ErrorIs(t, testutil.Receive(t, opened, "the canceled action to leave before Chromium replies"), context.Canceled)
	s.mu.Lock()
	assert.Len(t, s.pageOpenings, 1, "the pending target still owns a page slot")
	s.mu.Unlock()
	release()
	eventually(t, "the canceled page slot to be released", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pageOpenings) == 0
	})
	closeCalls := f.server.callLog("Target.closeTarget")
	require.Len(t, closeCalls, 1)
	assert.JSONEq(t, `{"targetId":"target-after-cancel"}`, string(closeCalls[0].params))
	assert.Equal(t, []string{"p1"}, pageIDs(s))
}

func TestSessionDoesNotPublishAPageWhoseNavigationWasCanceled(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-canceled-navigation", "")
	f.open(s)
	navigating, respond := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(respond) })
	defer release()
	f.server.hook("Page.navigate", func(params json.RawMessage) (any, error) {
		close(navigating)
		<-respond
		return f.server.defaultAnswer("Page.navigate", params)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened := make(chan error, 1)
	go func() {
		_, err := s.openPage(ctx, "http://localhost:12345/", true)
		opened <- err
	}()
	testutil.Receive(t, navigating, "the new page to start navigation")
	cancel()
	require.ErrorIs(t, testutil.Receive(t, opened, "the canceled navigation to return"), context.Canceled)
	release()
	eventually(t, "the unpublished page to close", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pageOpenings) == 0
	})
	assert.Equal(t, []string{"p1"}, pageIDs(s))
	assert.Equal(t, "p1", s.ActivePageID())
}

func TestSessionDisposesTheBrowserAfterAnUnansweredTargetCreate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connReads, fakeWrites := io.Pipe()
		fakeReads, connWrites := io.Pipe()
		defer func() { _ = fakeReads.Close() }()
		defer func() { _ = fakeWrites.Close() }()
		conn := cdpconn.NewConn(connReads, connWrites)
		defer func() { _ = conn.Close() }()
		fake := newFakeCDPServer()
		requested, release := make(chan struct{}), make(chan struct{})
		defer close(release)
		fake.hook("Target.createTarget", func(json.RawMessage) (any, error) {
			close(requested)
			<-release
			return map[string]any{"targetId": "late-target"}, nil
		})
		go fake.serve(fakeReads, fakeWrites)
		proc := &browserProcess{conn: conn}
		s := &Session{m: &Manager{ctx: t.Context()}}
		opening := s.reservePageLocked(proc)
		id, err := s.requestPageTarget(t.Context(), opening, &target.CreateTargetParams{URL: AboutBlank})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Empty(t, id)
		assert.True(t, ended(requested), "Chromium received the command before the deadline")
		assert.True(t, ended(proc.conn.Done()), "Chromium can no longer retain a target the Worker could not identify")
	})
}

func TestSessionAllowsSlowTargetCreateWithinStartTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connReads, fakeWrites := io.Pipe()
		fakeReads, connWrites := io.Pipe()
		defer func() { _ = fakeReads.Close() }()
		defer func() { _ = fakeWrites.Close() }()
		conn := cdpconn.NewConn(connReads, connWrites)
		defer func() { _ = conn.Close() }()
		fake := newFakeCDPServer()
		done := make(chan struct{})
		defer close(done)
		fake.hook("Target.createTarget", func(json.RawMessage) (any, error) {
			// Spawning Chromium's first renderer process on a loaded runner can
			// exceed pageCallTimeout while remaining within defaultStartTimeout.
			select {
			case <-time.After(pageCallTimeout + time.Second):
			case <-done:
			}
			return map[string]any{"targetId": "slow-target"}, nil
		})
		go fake.serve(fakeReads, fakeWrites)
		proc := &browserProcess{conn: conn}
		s := &Session{m: &Manager{ctx: t.Context()}}
		opening := s.reservePageLocked(proc)
		id, err := s.requestPageTarget(t.Context(), opening, &target.CreateTargetParams{URL: AboutBlank})
		require.NoError(t, err)
		assert.Equal(t, target.ID("slow-target"), id)
		assert.False(t, ended(proc.conn.Done()), "a slow Target.createTarget within defaultStartTimeout must not close CDP")
	})
}

func TestSessionReopensAFirstPageThatClosesDuringInputGuardSetup(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.m.startFn = func(context.Context) (*browserProcess, error) {
		proc := inProcessBrowser(t, f.server, f.clock)
		proc.windowed = true
		return proc, nil
	}
	s := f.session("tab-first-page-closed", "agent-tab")
	settingGuard, releaseGuard := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseGuard) })
	defer release()
	var guardCalls atomic.Int32
	f.server.hook("Input.setIgnoreInputEvents", func(json.RawMessage) (any, error) {
		if guardCalls.Add(1) == 1 {
			close(settingGuard)
			<-releaseGuard
		}
		return nil, nil
	})
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(testutil.DeadlineContext(t)) }()
	testutil.Receive(t, settingGuard, "the first page to install its input guard")
	page := pageOf(t, s, "p1")
	s.onTargetDestroyed(page.proc, page.targetID, pageClosed)
	release()
	require.NoError(t, testutil.Receive(t, opened, "the first session open to finish"))
	assert.Equal(t, "p2", s.ActivePageID())
}

func TestSessionKeepsAPopupOpenedDuringInitialNavigation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	const initialURL = "https://example.test/initial"
	s, err := f.m.Session(t.Context(), SessionKey{TabID: "tab-early-popup", URL: initialURL})
	require.NoError(t, err)
	releaseCommit := sync.OnceFunc(f.server.holdCommits())
	defer releaseCommit()
	opened := make(chan error, 1)
	go func() { opened <- s.EnsureOpen(testutil.DeadlineContext(t)) }()
	eventually(t, "the first request to navigate", func() bool { return f.server.called("Page.navigate") == 1 })
	var first *pageOpening
	s.mu.Lock()
	for opening := range s.pageOpenings {
		first = opening
		break
	}
	s.mu.Unlock()
	require.NotNil(t, first)
	f.server.mu.Lock()
	var contextID string
	for id := range f.server.contexts {
		contextID = id
		break
	}
	f.server.mu.Unlock()
	require.NotEmpty(t, contextID)
	f.server.emit("", "Target.targetCreated", map[string]any{"targetInfo": &target.Info{
		TargetID: "early-popup", Type: "page", OpenerID: first.target, BrowserContextID: cdp.BrowserContextID(contextID), URL: AboutBlank,
	}})
	f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": &target.Info{
		TargetID: first.target, Type: "page", BrowserContextID: cdp.BrowserContextID(contextID), Title: "Router checkpoint", URL: initialURL,
	}})
	eventually(t, "the root router to process both events", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return first.targetInfo != nil && first.targetInfo.Title == "Router checkpoint"
	})
	releaseCommit()
	require.NoError(t, testutil.Receive(t, opened, "the first session open to finish"))
	eventually(t, "the reserved popup to attach", func() bool { return len(s.Pages()) == 2 })
	assert.Equal(t, target.ID("early-popup"), pageOf(t, s, "p2").targetID)
}

func TestPopupKeepsItsOriginalSetupWhileTheUserAnswersADialog(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-dialog", "")
	f.open(s)
	opener := pageOf(t, s, "p1")
	setupStarted, setupReply := make(chan struct{}, 1), make(chan struct{})
	releaseSetup := sync.OnceFunc(func() { close(setupReply) })
	defer releaseSetup()
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		select {
		case setupStarted <- struct{}{}:
		default:
		}
		<-setupReply
		return map[string]any{}, nil
	})
	f.server.emit("", "Target.targetCreated", popupInfo(s, opener, "popup-with-confirm"))
	testutil.Receive(t, setupStarted, "the popup to request its frame tree")
	calls := f.server.callLog("Page.getFrameTree")
	popupSession := calls[len(calls)-1].sessionID
	f.server.emit(popupSession, "Page.javascriptDialogOpening", map[string]any{
		"type": "confirm", "message": "Keep this popup?", "url": "https://example.test/popup",
	})
	eventually(t, "the popup to become selectable or be discarded", func() bool {
		return len(s.State().GetPages()) == 2 || f.server.called("Target.closeTarget") != 0
	})
	require.Len(t, s.State().GetPages(), 2, "the user can select the popup while its dialog blocks setup")
	ctx := testutil.DeadlineContext(t)
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{
			Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, PageId: "p2",
		}},
	}, ActionOptions{})
	require.NoError(t, err)
	require.Equal(t, "Keep this popup?", s.State().GetDialog().GetMessage())
	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{
			Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW,
		}},
	}, ActionOptions{})
	require.ErrorIs(t, err, errPagePreparing)
	assert.True(t, s.popupPreparing("popup-with-confirm"), "raw CDP commands are refused during setup")

	f.server.hook("Page.handleJavaScriptDialog", func(json.RawMessage) (any, error) {
		f.server.emit(popupSession, "Page.javascriptDialogClosed", map[string]any{"result": true})
		return nil, nil
	})
	_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}},
	}, ActionOptions{})
	require.NoError(t, err)
	eventually(t, "the answered dialog to clear", func() bool { return s.State().GetDialog() == nil })
	var refused *RefusedError
	require.ErrorAs(t, s.Navigate(ctx, "p2", "https://example.test/next"), &refused)
	assert.Empty(t, navigatedURLs(f.server), "navigation waits for setup after the prompt closes")

	releaseSetup()
	eventually(t, "the popup to finish setup", func() bool {
		_, err := s.page("p2")
		return err == nil
	})
	assert.Equal(t, target.ID("popup-with-confirm"), pageOf(t, s, "p2").targetID)
	assert.False(t, s.popupPreparing("popup-with-confirm"))
	assert.Equal(t, "p2", s.ActivePageID())
	assert.Equal(t, 2, f.server.called("Page.getFrameTree"), "the opener and popup each request their frame tree once")
	assert.Zero(t, f.server.called("Target.closeTarget"))
	require.NoError(t, s.Navigate(ctx, "p2", "https://example.test/next"))
	assert.Equal(t, []string{"https://example.test/next"}, navigatedURLs(f.server))
}

func TestPopupSetupPausesItsDeadlineForTheDialog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := &Manager{ctx: t.Context(), clock: quartz.NewReal()}
		s := newSession(m, SessionKey{TabID: "tab-popup-setup-deadline"})
		p := newPage(s, nil, 2, "popup-target", "popup-session")
		setupCtx, cancel := context.WithCancelCause(p.ctx)
		defer cancel(nil)
		go p.limitPopupSetup(setupCtx, cancel)
		synctest.Wait()
		p.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM})
		synctest.Wait()
		// Advance past the original setup deadline in virtual time.
		<-time.After(2 * pageCallTimeout)
		require.NoError(t, context.Cause(setupCtx))
		p.setDialog(nil)
		synctest.Wait()
		require.NoError(t, context.Cause(setupCtx), "the setup gets time to finish after the answer")
		<-setupCtx.Done()
		assert.ErrorIs(t, context.Cause(setupCtx), context.DeadlineExceeded)
	})
}

func TestPopupDestructionCancelsSetupAndRestoresTheOpener(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-destroyed", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	p2 := newPage(s, p1.proc, 2, "popup-target", "popup-session")
	p2.preparing = true
	s.mu.Lock()
	s.pages[p2.id] = p2
	s.mu.Unlock()
	p2.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM})
	require.NoError(t, s.selectPage(p2.id))
	s.onTargetDestroyed(p2.proc, p2.targetID, pageClosed)
	assert.ErrorIs(t, context.Cause(p2.ctx), context.Canceled)
	assert.Equal(t, p1.id, s.ActivePageID())
	assert.Equal(t, []string{p1.id}, pageIDs(s))
	assert.Nil(t, s.State().GetDialog())
}

func TestOpenerCanCloseWhileItsPopupNeedsAnAnswer(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-opener-closed", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	p2 := newPage(s, p1.proc, 2, "popup-target", "popup-session")
	p2.preparing = true
	s.mu.Lock()
	s.nextPage = p2.number
	s.pages[p2.id] = p2
	s.mu.Unlock()
	p2.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, Message: "Keep this popup?"})

	s.onTargetDestroyed(p1.proc, p1.targetID, pageClosed)
	state := s.State()
	assert.Equal(t, []string{p2.id}, pageIDs(s))
	assert.Equal(t, p2.id, state.GetActivePageId())
	assert.Equal(t, "Keep this popup?", state.GetDialog().GetMessage())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())

	s.onTargetDestroyed(p2.proc, p2.targetID, pageClosed)
	eventually(t, "a replacement page after the last popup closes", func() bool {
		return len(s.State().GetPages()) == 1 && s.ActivePageID() != p2.id
	})
	assert.Equal(t, 2, f.server.called("Target.createTarget"), "one replacement opens after both targets close")
}

func TestSuspendStopsActiveRecordingAndReleasesHold(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-suspend-rec", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Record{
			Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	require.NotEmpty(t, s.State().GetRecordingId())
	require.Equal(t, 1, tabHolds(f.m, "tab-suspend-rec"))

	s.suspend("archived")
	assert.Empty(t, s.State().GetRecordingId(), "suspension must stop active recording")
	assert.Zero(t, tabHolds(f.m, "tab-suspend-rec"), "suspension must release recording hold")
}

func TestOnTargetCreatedIgnoresForeignTargetBeforeOpenFlightContextID(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-foreign-flight", "")
	f.open(s)
	proc := pageOf(t, s, "p1").proc

	s.mu.Lock()
	s.proc = nil
	s.contextID = ""
	s.openFlight = &sessionOpen{done: make(chan struct{}), cancel: func() {}, proc: proc, contextID: ""}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.openFlight = nil
		s.mu.Unlock()
	}()

	s.onTargetCreated(proc, &target.Info{
		Type:             "page",
		TargetID:         "foreign-popup",
		OpenerID:         "foreign-opener",
		BrowserContextID: "other-context",
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	assert.Empty(t, s.pageOpenings, "foreign target must not be adopted while openFlight.contextID is empty")
}

func TestSuspendCancelsReopenLastPagePromptly(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-reopen-suspend", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("Target.createTarget", func(json.RawMessage) (any, error) {
		close(started)
		<-release
		return map[string]any{"targetId": "late-target"}, nil
	})
	s.onTargetDestroyed(p1.proc, p1.targetID, pageClosed)
	testutil.Receive(t, started, "reopenLastPage createTarget to start")

	s.suspend("archived")
	// s.opening must clear promptly so a subsequent EnsureOpen does not block until defaultStartTimeout.
	deadline := time.After(2 * time.Second)
	for {
		s.mu.Lock()
		opening := s.opening
		s.mu.Unlock()
		if opening == nil {
			break
		}
		select {
		case <-opening:
		case <-deadline:
			t.Fatal("reopenLastPage did not cancel and clear s.opening on suspend")
		}
	}
}

func TestUpdateTargetInfoUpdatesExposedOpeningPopupPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-metadata", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	p2 := newPage(s, p1.proc, 2, "popup-meta-target", "popup-meta-session")
	p2.preparing = true
	defer p2.stop()

	s.mu.Lock()
	s.pages[p2.id] = p2
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pages, p2.id)
		s.mu.Unlock()
	}()

	p2.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, Message: "Continue?"})
	changes, unsub := s.Subscribe()
	defer unsub()
	// Drain any pending change from setDialog.
	select {
	case <-changes:
	default:
	}

	s.onTargetInfoChanged(p1.proc, &target.Info{
		TargetID: p2.targetID,
		Type:     "page",
		URL:      "https://auth.example/login",
		Title:    "Sign in",
	})
	assert.Equal(t, "https://auth.example/login", p2.URL())
	var found *leapmuxv1.BrowserPage
	for _, info := range s.State().GetPages() {
		if info.GetPageId() == p2.id {
			found = info
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "Sign in", found.GetTitle())
	assert.Equal(t, "https://auth.example/login", found.GetUrl())
	select {
	case <-changes:
	default:
		t.Fatal("onTargetInfoChanged did not broadcast state change for exposed opening popup")
	}
}

func TestErrSessionSuspendedIsRefusedError(t *testing.T) {
	t.Parallel()
	var refused *RefusedError
	assert.ErrorAs(t, errSessionSuspended, &refused, "errSessionSuspended must be a typed RefusedError so service layer does not map it to codes.Internal")
}

// Session.State projects subsystem statuses in fixed precedence order
// (routeError > statusMessage > reopenStatus > recordingStatus) so clearing a
// higher-priority status restores the underlying status message.
func TestSessionStatusMessagePrecedence(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-status-prec", "")
	f.open(s)

	s.mu.Lock()
	s.recordingStatus = "Recording stopped."
	s.mu.Unlock()
	assert.Equal(t, "Recording stopped.", s.State().GetStatusMessage())

	s.mu.Lock()
	s.reopenStatus = "The page crashed, so the tab opened it again."
	s.mu.Unlock()
	assert.Equal(t, "The page crashed, so the tab opened it again.", s.State().GetStatusMessage())

	s.mu.Lock()
	s.statusMessage = "Starting browser..."
	s.mu.Unlock()
	assert.Equal(t, "Starting browser...", s.State().GetStatusMessage())

	routeErr := &RouteError{NetworkWorkerID: "net-worker-1", Cause: errors.New("offline")}
	s.mu.Lock()
	s.routeError = routeErr
	s.mu.Unlock()
	assert.Equal(t, routeErr.Error(), s.State().GetStatusMessage())

	// Clearing each higher-priority status restores the next active status.
	s.mu.Lock()
	s.routeError = nil
	s.mu.Unlock()
	assert.Equal(t, "Starting browser...", s.State().GetStatusMessage())

	s.mu.Lock()
	s.statusMessage = ""
	s.mu.Unlock()
	assert.Equal(t, "The page crashed, so the tab opened it again.", s.State().GetStatusMessage())

	s.mu.Lock()
	s.reopenStatus = ""
	s.mu.Unlock()
	assert.Equal(t, "Recording stopped.", s.State().GetStatusMessage())

	s.mu.Lock()
	s.recordingStatus = ""
	s.mu.Unlock()
	assert.Empty(t, s.State().GetStatusMessage())
}
