package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

const (
	testBrowserExecutableEnv = "LEAPMUX_TEST_BROWSER_EXECUTABLE"
	testBrowserRequireEnv    = "LEAPMUX_TEST_REQUIRE_BROWSER"
)

var (
	testBrowserInstallOnce sync.Once
	testBrowserInstalled   string
	testBrowserInstallErr  error
)

func testBrowserExecutable(t testing.TB) string {
	t.Helper()
	if testing.Short() && os.Getenv(testBrowserRequireEnv) != "1" {
		t.Skip("skipping real-browser integration test in -short mode")
	}
	if path := os.Getenv(testBrowserExecutableEnv); path != "" {
		return path
	}
	if os.Getenv(testBrowserRequireEnv) != "1" {
		t.Skipf("no browser: set %s to a browser executable, or %s=1 to install the pinned Chrome for Testing", testBrowserExecutableEnv, testBrowserRequireEnv)
	}
	testBrowserInstallOnce.Do(func() {
		cache, err := os.UserCacheDir()
		if err != nil {
			testBrowserInstallErr = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		exe, err := Install(ctx, InstallOptions{Dir: filepath.Join(cache, "leapmux", "test-browser"), Prune: PruneStale})
		testBrowserInstalled, testBrowserInstallErr = exe.Path, err
	})
	if testBrowserInstallErr != nil {
		t.Fatalf("install the pinned Chrome for Testing: %v", testBrowserInstallErr)
	}
	return testBrowserInstalled
}

// integrationTimeout limits one wait of an integration test. A cold start of
// Chrome for Testing takes about a second; a loaded CI runner takes longer,
// and several browser tests share one runner, so a popup or a pick can wait
// well past a minute.
const integrationTimeout = 90 * time.Second

type harness struct {
	t       *testing.T
	manager *Manager
	dataDir string
}

// newHarness starts a manager of the real browser; each configure function
// adjusts its configuration first.
func newHarness(t *testing.T, configure ...func(*ManagerConfig)) *harness {
	t.Helper()
	exe := testBrowserExecutable(t)
	dataDir := t.TempDir()
	cfg := ManagerConfig{
		Locate: LocateConfig{ExplicitPath: exe, DataDir: dataDir},
		// The sandbox of a CI container or a root runner refuses to start;
		// the tests exercise LeapMux, not Chromium's sandbox.
		NoSandbox: true,
	}
	for _, fn := range configure {
		fn(&cfg)
	}
	m := startManager(t, cfg)
	// Registered before Shutdown so it runs after it (cleanup is LIFO).
	// Windows holds Chromium's Collaboration/MessageDB for a moment after
	// the process tree exits. t.TempDir's RemoveAll then fails the test even
	// when every assertion passed.
	t.Cleanup(func() { retryRemoveAll(t, dataDir) })
	t.Cleanup(func() { m.Shutdown(10 * time.Second) })
	return &harness{t: t, manager: m, dataDir: dataDir}
}

// retryRemoveAll removes dir, retrying while Windows still holds Chromium's
// profile files open.
func retryRemoveAll(t *testing.T, dir string) {
	t.Helper()
	var err error
	for range 50 {
		if err = os.RemoveAll(dir); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("remove %s: %v", dir, err)
}

func (h *harness) open(tabID, url string) *Session {
	h.t.Helper()
	s, err := h.manager.Session(h.t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: tabID, URL: url})
	require.NoError(h.t, err)
	ctx, cancel := context.WithTimeout(h.t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(h.t, s.EnsureOpen(ctx))
	return s
}

// waitState polls the session's state until ok accepts it.
func waitState(t *testing.T, s *Session, what string, ok func(*leapmuxv1.BrowserState) bool) *leapmuxv1.BrowserState {
	t.Helper()
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	deadline := time.After(integrationTimeout)
	for {
		state := s.State()
		if ok(state) {
			return state
		}
		select {
		case <-changes:
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for %s; state: %v", what, state)
		}
	}
}

func activePage(state *leapmuxv1.BrowserState) *leapmuxv1.BrowserPage {
	for _, p := range state.GetPages() {
		if p.GetPageId() == state.GetActivePageId() {
			return p
		}
	}
	return nil
}

func servePages(t *testing.T, pages map[string]string) *httptest.Server {
	t.Helper()
	return servePagesOnPort(t, func(string) map[string]string { return pages })
}

// servePagesOnPort serves the pages that build returns for the server's own
// port, for a page that links to its own server under another host name.
func servePagesOnPort(t *testing.T, build func(port string) map[string]string) *httptest.Server {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	pages := build(port)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		contentType := "text/html; charset=utf-8"
		switch {
		case strings.HasSuffix(r.URL.Path, ".js"):
			contentType = "text/javascript; charset=utf-8"
		case strings.HasSuffix(r.URL.Path, ".txt"):
			contentType = "text/plain; charset=utf-8"
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = fmt.Fprint(w, body)
	}))
	_ = srv.Listener.Close()
	srv.Listener = listener
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func TestSessionOpensThePageAndReportsItsTitle(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Hello LeapMux</title><p>hi</p>`})
	s := h.open("tab-title", srv.URL+"/")

	state := waitState(t, s, "the title", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Hello LeapMux"
	})
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Equal(t, "p1", state.GetActivePageId())
	assert.Equal(t, srv.URL+"/", activePage(state).GetUrl())
	assert.Equal(t, srv.URL+"/", s.URL(), "the stored URL follows the committed main frame")
}

// TestSessionSendsNoStrayTraffic guards Design → Egress with the check that
// `leapmux daemon worker browser check --stray-traffic` runs: a fresh session
// loads a loopback page and idles for 10 s, and its egress proxy sees only the
// page's own connections. A Chromium update that adds its own requests fails
// here instead of leaking from every Worker.
func TestSessionSendsNoStrayTraffic(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout+StrayTrafficWindow)
	defer cancel()
	report, err := h.manager.CheckStrayTraffic(ctx, StrayTrafficWindow)
	require.NoError(t, err)
	// Err fails both a connection that the page did not make, and a page
	// that did not go through the proxy.
	require.NoError(t, report.Err(), "the proxy saw: %v", report.Seen)
}

// consoleTexts reads every console entry of a page as the user.
func consoleTexts(t *testing.T, s *Session, pageID string) []string {
	t.Helper()
	res, _, err := s.Console(t.Context(), pageID, UserCaller, &leapmuxv1.BrowserConsoleQuery{IncludeRead: true, Limit: 500})
	require.NoError(t, err)
	var out []string
	for _, e := range res.GetEntries() {
		out = append(out, e.GetLevel().String()+" "+e.GetText())
	}
	return out
}

// eventually polls cond until it holds or the integration timeout passes.
func integrationEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	require.Eventually(t, cond, integrationTimeout, 50*time.Millisecond, "timed out waiting for %s", what)
}

func containsText(lines []string, part string) bool {
	for _, line := range lines {
		if strings.Contains(line, part) {
			return true
		}
	}
	return false
}

func TestSessionRecordsConsoleErrorsAndUncaughtExceptions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>console</title><script>
console.log('plain line');
console.error('bad thing', 42);
setTimeout(() => { throw new Error('uncaught boom'); }, 0);
</script>`})
	s := h.open("tab-console", srv.URL+"/")
	integrationEventually(t, "the console entries", func() bool {
		lines := consoleTexts(t, s, "")
		return containsText(lines, "BROWSER_CONSOLE_LEVEL_ERROR bad thing 42") && containsText(lines, "uncaught boom")
	})
	lines := consoleTexts(t, s, "")
	assert.True(t, containsText(lines, "BROWSER_CONSOLE_LEVEL_INFO plain line"), "%v", lines)
	errorsOnly, _, err := s.Console(t.Context(), "", "agent-tab", &leapmuxv1.BrowserConsoleQuery{MinLevel: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR})
	require.NoError(t, err)
	var errorTexts []string
	for _, e := range errorsOnly.GetEntries() {
		assert.Equal(t, leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, e.GetLevel())
		errorTexts = append(errorTexts, e.GetText())
	}
	assert.True(t, containsText(errorTexts, "bad thing 42"), "%v", errorTexts)
	assert.True(t, containsText(errorTexts, "uncaught boom"), "an uncaught exception is an error: %v", errorTexts)
	assert.False(t, containsText(errorTexts, "plain line"), "the level filter leaves out a plain line: %v", errorTexts)
}

func TestSessionRecordsAFailedRequest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// This server drops the connection without a response. A refused connection
	// needs a port without a listener, and Chrome never tries testutil.RefusedAddr:
	// it blocks port 1 by itself.
	dropping := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	t.Cleanup(dropping.Close)
	droppedURL := dropping.URL + "/gone"
	srv := servePages(t, map[string]string{"/": `<title>net</title><script>
fetch('/missing').then(() => fetch(` + "`" + droppedURL + "`" + `)).catch(() => {}).finally(() => { document.title = 'done'; });
</script>`})
	s := h.open("tab-net", srv.URL+"/")
	waitState(t, s, "the fetches", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "done"
	})
	// The page's own favicon.ico also fails with a 404, so the test looks for
	// its two requests by URL.
	byURL := map[string]*leapmuxv1.BrowserNetworkEntry{}
	integrationEventually(t, "the failed requests", func() bool {
		res, _, err := s.NetworkList(t.Context(), "", UserCaller, &leapmuxv1.BrowserNetworkListQuery{FailedOnly: true, IncludeRead: true})
		require.NoError(t, err)
		for _, e := range res.GetEntries() {
			byURL[e.GetUrl()] = e
		}
		_, missing := byURL[srv.URL+"/missing"]
		_, dropped := byURL[droppedURL]
		return missing && dropped
	})
	for url := range byURL {
		assert.NotEqual(t, srv.URL+"/", url, "a successful request is not a failed one")
	}
	assert.Equal(t, int32(404), byURL[srv.URL+"/missing"].GetStatus())
	assert.NotEmpty(t, byURL[droppedURL].GetFailure(), "a dropped connection is a network error")
}

func TestSessionReportsADialogThatOpensAndCloses(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>dialog</title><script>
setTimeout(() => { document.title = confirm('Proceed?') ? 'accepted' : 'dismissed'; }, 50);
</script>`})
	s := h.open("tab-dialog", srv.URL+"/")
	state := waitState(t, s, "the dialog", func(st *leapmuxv1.BrowserState) bool { return st.GetDialog() != nil })
	assert.Equal(t, leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, state.GetDialog().GetKind())
	assert.Equal(t, "Proceed?", state.GetDialog().GetMessage())
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}},
	}, ActionOptions{})
	require.NoError(t, err)
	waitState(t, s, "the dialog to close", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return st.GetDialog() == nil && page != nil && page.GetTitle() == "accepted"
	})
}

func TestSessionAdoptsAPopupAsTheNextPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/":      `<title>opener</title><a href="/popup" target="_blank" style="position:absolute;left:0;top:0;width:300px;height:100px;display:block">open</a>`,
		"/popup": `<title>the popup</title>`,
	})
	s := h.open("tab-popup", srv.URL+"/")
	waitState(t, s, "the opener", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "opener"
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, ClickForTest(ctx, s, 20, 20))
	state := waitState(t, s, "the popup", func(st *leapmuxv1.BrowserState) bool {
		for _, p := range st.GetPages() {
			if p.GetPageId() == "p2" && p.GetTitle() == "the popup" {
				return true
			}
		}
		return false
	})
	assert.Equal(t, "p1", state.GetActivePageId(), "a popup does not take the active page")
	assert.Equal(t, srv.URL+"/", s.URL(), "the stored URL follows the active page only")
}

func TestSessionAttachesACrossSiteIframe(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// 127.0.0.1 and localhost are different sites, so the iframe runs out of
	// process and reaches the session only through auto-attach.
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/":      `<title>parent</title><iframe src="http://localhost:` + port + `/child"></iframe>`,
			"/child": `<script>console.log('from the child frame');</script>`,
		}
	})
	s := h.open("tab-oopif", srv.URL+"/")
	integrationEventually(t, "the child frame's console line", func() bool {
		return containsText(consoleTexts(t, s, ""), "from the child frame")
	})
	assert.Contains(t, ChildKindsForTest(s, ""), "iframe")
}

func TestSessionRunsAServiceWorker(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/": `<title>sw-start</title><script>
navigator.serviceWorker.register('/sw.js')
  .then(() => navigator.serviceWorker.ready)
  .then(() => fetch('/data.txt'))
  .then((r) => r.text())
  .then((text) => { document.title = 'sw:' + text; })
  .catch((e) => { document.title = 'sw-error:' + e; });
</script>`,
		"/sw.js": `self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));
self.addEventListener('fetch', (e) => e.respondWith(fetch(e.request)));`,
		"/data.txt": `payload`,
	})
	s := h.open("tab-sw", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	// The page updates document.title after the service worker activates and
	// fetches /data.txt. Chromium can finish load and networkIdle before the
	// service worker settles, after which target title events do not fire.
	integrationEventually(t, "the service worker's fetch", func() bool {
		title := evalJSONOn(t, ctx, s, "document.title")
		if strings.HasPrefix(title, `"sw-error:`) {
			t.Fatalf("service worker failed: %s", title)
		}
		return title == `"sw:payload"`
	})
}

// refOnLine returns the ref of the first outline line that contains part.
func refOnLine(t *testing.T, outline, part string) string {
	t.Helper()
	for line := range strings.SplitSeq(outline, "\n") {
		if !strings.Contains(line, part) {
			continue
		}
		_, after, ok := strings.Cut(line, "[ref=")
		require.True(t, ok, "the line has no ref: %s", line)
		ref, _, _ := strings.Cut(after, "]")
		return ref
	}
	t.Fatalf("no line contains %q in:\n%s", part, outline)
	return ""
}

func TestSnapshotOfARealFormPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/": `<title>Settings</title><h1>Profile</h1><form>
<label>Email <input type=email value="ada@example.com"></label>
<label>Password <input type=password value="hunter2"></label>
<button disabled>Save</button>
<input type=checkbox checked aria-label="Remember">
<select aria-label="Color"><option>Red</option><option selected>Blue</option></select>
</form>
<iframe title="same" src="/inner"></iframe>
<iframe title="cross" src="http://localhost:` + port + `/inner"></iframe>`,
			"/inner": `<title>Inner</title><button>Inner button</button>`,
			"/next":  `<title>Next</title><button>Elsewhere</button>`,
		}
	})
	s := h.open("tab-snapshot", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	var outline string
	integrationEventually(t, "both frames in the outline", func() bool {
		res, _, err := s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
		require.NoError(t, err)
		outline = res.GetText()
		return strings.Count(outline, `button "Inner button"`) == 2
	})
	assert.Contains(t, outline, `- page "Settings" url=`+srv.URL+"/")
	assert.Contains(t, outline, `heading "Profile" [level=1]`)
	assert.Regexp(t, `textbox "Email" \[ref=e\d+\]: ada@example.com`, outline)
	assert.Regexp(t, `textbox "Password" \[ref=e\d+\] \[password\]\n`, outline)
	assert.Regexp(t, `button "Save" \[ref=e\d+\] \[disabled\]`, outline)
	assert.Regexp(t, `checkbox "Remember" \[ref=e\d+\] \[checked\]`, outline)
	assert.Regexp(t, `combobox "Color" \[ref=e\d+\]: Blue`, outline)
	assert.NotContains(t, outline, "hunter2")
	assert.NotContains(t, outline, "•")

	again, _, err := s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.Equal(t, outline, again.GetText(), "the refs hold across snapshots of an unchanged page")

	cross := refOnLine(t, outline, `iframe "cross"`)
	subtree, _, err := s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{Ref: "@" + cross})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(subtree.GetText(), `- iframe "cross" [ref=`+cross+"]\n"), subtree.GetText())
	assert.Contains(t, subtree.GetText(), "url=http://localhost:")
	assert.NotContains(t, subtree.GetText(), "Email")

	found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "inner button", Role: "button"})
	require.NoError(t, err)
	require.Len(t, found.GetElements(), 2, "one in each iframe")

	save := refOnLine(t, outline, `button "Save"`)
	require.NoError(t, s.Navigate(ctx, "", srv.URL+"/next"))
	waitState(t, s, "the next page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Next"
	})
	_, _, err = s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{Ref: save})
	require.ErrorIs(t, err, ErrStaleRef, "a navigation makes the old page's refs stale")
	_, _, err = s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{Ref: "e9999"})
	require.ErrorIs(t, err, ErrUnknownRef)
}

// actionsPage is the page of Item 14's integration cases: one control of
// each kind an action takes, a covered and a disabled button, the three
// dialogs, a draggable list, a file input, and a cross-site iframe.
func actionsPage(port string) map[string]string {
	return map[string]string{
		"/": `<title>Actions</title>
<style>
body { margin: 0; padding-top: 90px; }
#covered { position: fixed; left: 10px; top: 10px; }
#overlay { position: fixed; left: 0; top: 0; width: 220px; height: 70px; background: rgba(0,0,0,.2); }
li { padding: 6px; border: 1px solid #999; width: 120px; }
</style>
<button id="covered" onclick="log('covered clicked')">Covered</button>
<div id="overlay" class="veil"></div>
<button id="disabled" disabled onclick="log('disabled clicked')">Disabled</button>
<button id="ok" onclick="log('ok clicked'); console.error('click error'); fetch('/missing');" onmouseover="log('ok hovered')">OK</button>
<input id="name" aria-label="Name">
<textarea id="notes" aria-label="Notes"></textarea>
<input id="secret" type="password" aria-label="Secret" value="hunter2">
<select id="color" aria-label="Color" onchange="log('color ' + this.value)"><option value="r">Red</option><option value="b">Blue</option></select>
<input id="agree" type="checkbox" aria-label="Agree" checked onclick="log('agree clicked')">
<input type="radio" name="size" value="s" aria-label="Small" checked>
<input type="radio" name="size" value="l" aria-label="Large">
<ul id="list"><li draggable="true" id="a">Item A</li><li draggable="true" id="b">Item B</li><li draggable="true" id="c">Item C</li></ul>
<input id="file" type="file" aria-label="File" onchange="log('file ' + this.files[0].name)">
<button id="alert" onclick="alert('Hello'); log('alert closed')">Alert</button>
<button id="confirm" onclick="log('confirm ' + confirm('Sure?'))">Confirm</button>
<button id="prompt" onclick="log('prompt ' + prompt('Name?', 'x'))">Prompt</button>
<a id="next" href="/next">Next page</a>
<iframe title="cross" src="http://localhost:` + port + `/frame" style="width:300px;height:80px"></iframe>
<div style="height:2000px"></div>
<script>
window.events = [];
function log(s) { window.events.push(s); }
document.addEventListener('keydown', (e) => log('key ' + e.key));
window.addEventListener('message', (e) => log(String(e.data)));
let dragged;
for (const li of document.querySelectorAll('#list li')) {
	li.addEventListener('dragstart', (e) => { dragged = li; e.dataTransfer.setData('text/plain', li.id); });
	li.addEventListener('dragover', (e) => e.preventDefault());
	li.addEventListener('drop', (e) => { e.preventDefault(); li.after(dragged); log('dropped ' + dragged.id + ' after ' + li.id); });
}
</script>`,
		"/frame": `<button onclick="parent.postMessage('frame clicked', '*')">Frame button</button>`,
		"/next":  `<title>Next</title><p>The next page</p>`,
		"/noise": `<title>Noise</title><canvas id="c" width="1200" height="3000"></canvas><script>
const c = document.getElementById('c').getContext('2d');
const img = c.createImageData(1200, 3000);
for (let i = 0; i < img.data.length; i++) img.data[i] = (Math.random() * 256) | 0;
c.putImageData(img, 0, 0);
document.title = 'Noise ready';
</script>`,
	}
}

type actionHarness struct {
	t   *testing.T
	s   *Session
	ctx context.Context
}

func (a *actionHarness) ref(role, name string) string {
	a.t.Helper()
	ref := findRef(a.t, a.ctx, a.s, role, name)
	require.NotEmpty(a.t, ref, "no %s named %q", role, name)
	return ref
}

func findRef(t *testing.T, ctx context.Context, s *Session, role, name string) string {
	t.Helper()
	found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: name, Role: role})
	require.NoError(t, err)
	for _, e := range found.GetElements() {
		if e.GetName() == name {
			return e.GetRef()
		}
	}
	return ""
}

func (a *actionHarness) act(req *leapmuxv1.ActOnBrowserRequest) (*leapmuxv1.ActOnBrowserResponse, error) {
	return a.s.Act(a.ctx, Actor{User: true}, req, ActionOptions{})
}

func (a *actionHarness) click(ref string) (*leapmuxv1.ActOnBrowserResponse, error) {
	return a.act(clickRequest(ref))
}

func clickRequest(ref string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: refLocator(ref)}}}
}

func refLocator(ref string) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}}
}

// events reads the page's own log of what it saw.
func (a *actionHarness) events() []string {
	a.t.Helper()
	resp, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "window.events"}}})
	require.NoError(a.t, err)
	var events []string
	require.NoError(a.t, json.Unmarshal([]byte(resp.GetEvalJson()), &events))
	return events
}

func (a *actionHarness) value(ref string) string {
	a.t.Helper()
	res, _, err := a.s.Read(a.ctx, "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE}, Actor{User: true})
	require.NoError(a.t, err)
	return res.GetValue()
}

func requireActionError(t *testing.T, err error, part string) {
	t.Helper()
	var action *ActionError
	require.ErrorAs(t, err, &action)
	assert.Contains(t, action.Message, part)
}

func TestActionsOnARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePagesOnPort(t, actionsPage)
	s := h.open("tab-actions", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), 5*integrationTimeout)
	defer cancel()
	a := &actionHarness{t: t, s: s, ctx: ctx}
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Actions"
	})

	t.Run("a covered button reports what covers it", func(t *testing.T) {
		_, err := a.click(a.ref("button", "Covered"))
		requireActionError(t, err, `covered by <div id="overlay" class="veil">`)
	})
	t.Run("a disabled button is refused", func(t *testing.T) {
		_, err := a.click(a.ref("button", "Disabled"))
		requireActionError(t, err, "disabled")
		assert.NotContains(t, a.events(), "disabled clicked")
	})
	t.Run("a click reports its console error and failed request", func(t *testing.T) {
		resp, err := a.click(a.ref("button", "OK"))
		require.NoError(t, err)
		assert.Contains(t, a.events(), "ok clicked")
		require.NotEmpty(t, resp.GetEffects().GetErrors())
		assert.Equal(t, "click error", resp.GetEffects().GetErrors()[0].GetText())
		require.NotEmpty(t, resp.GetEffects().GetFailedRequests())
		assert.Equal(t, srv.URL+"/missing", resp.GetEffects().GetFailedRequests()[0].GetUrl())
		assert.False(t, resp.GetEffects().GetNavigated())
	})
	t.Run("hover moves the mouse over the element", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: refLocator(a.ref("button", "OK"))}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "ok hovered")
	})
	t.Run("fill replaces the content and an empty text clears it", func(t *testing.T) {
		name := a.ref("textbox", "Name")
		for _, text := range []string{"Ada", "Grace Hopper", ""} {
			_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: refLocator(name), Text: text}}})
			require.NoError(t, err)
			assert.Equal(t, text, a.value(name))
		}
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: refLocator(a.ref("checkbox", "Agree")), Text: "x"}}})
		requireActionError(t, err, "takes no text")
	})
	t.Run("type sends keys and inserts what the layout lacks", func(t *testing.T) {
		notes := a.ref("textbox", "Notes")
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: refLocator(notes), Text: "Hi! 한글"}}})
		require.NoError(t, err)
		assert.Equal(t, "Hi! 한글", a.value(notes))
		assert.Contains(t, a.events(), "key !")
	})
	t.Run("press sends a key", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: refLocator(a.ref("textbox", "Name")), Keys: "Shift+Tab"}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "key Tab")
	})
	t.Run("select lists the options when nothing matches", func(t *testing.T) {
		color := a.ref("combobox", "Color")
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: refLocator(color), Values: []string{"Green"}}}})
		requireActionError(t, err, `"Red" (value "r"), "Blue" (value "b")`)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: refLocator(color), Values: []string{"Blue"}}}})
		require.NoError(t, err)
		assert.Equal(t, "b", a.value(color))
		assert.Contains(t, a.events(), "color b")
	})
	t.Run("check clicks only when the state differs", func(t *testing.T) {
		agree := a.ref("checkbox", "Agree")
		check := func(ref string, checked bool) error {
			_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: refLocator(ref), Checked: checked}}})
			return err
		}
		require.NoError(t, check(agree, true))
		assert.NotContains(t, a.events(), "agree clicked", "a checked box gets no click")
		require.NoError(t, check(agree, false))
		assert.Contains(t, a.events(), "agree clicked")
		requireActionError(t, check(a.ref("radio", "Small"), false), "cannot be unchecked")
		require.NoError(t, check(a.ref("radio", "Large"), true))
	})
	t.Run("drag moves a list item", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{
			From: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#a"}},
			To:   &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#c"}},
		}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "dropped a after c")
	})
	t.Run("upload gives a file to the file input", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "report.txt")
		require.NoError(t, os.WriteFile(path, []byte("data"), 0o600))
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{Locator: refLocator(a.ref("button", "File")), Paths: []string{path}}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "file report.txt")
	})
	t.Run("a dialog refuses every other action until it is answered", func(t *testing.T) {
		confirm, ok, prompt := a.ref("button", "Confirm"), a.ref("button", "OK"), a.ref("button", "Prompt")
		resp, err := a.click(confirm)
		require.NoError(t, err)
		require.NotNil(t, resp.GetEffects().GetDialog())
		assert.Equal(t, leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, resp.GetEffects().GetDialog().GetKind())
		_, err = a.click(ok)
		var refused *RefusedError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Message, `"Sure?"`)
		_, _, err = s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
		require.ErrorAs(t, err, &refused, "a read that needs the page fails fast while a dialog is open")
		assert.Contains(t, refused.Message, "dialog is open")
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "confirm true")

		_, err = a.click(prompt)
		require.NoError(t, err)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true, PromptText: "Zed"}}})
		require.NoError(t, err)
		assert.Contains(t, a.events(), "prompt Zed")
	})
	t.Run("eval caps its result and reports a throw", func(t *testing.T) {
		resp, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "'x'.repeat(100 * 1024)"}}})
		require.NoError(t, err)
		assert.Len(t, resp.GetEvalJson(), 64<<10)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "(() => { throw new Error('boom'); })()"}}})
		requireActionError(t, err, "boom")
		resp, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "el.id", Element: refLocator(a.ref("textbox", "Name"))}}})
		require.NoError(t, err)
		assert.Equal(t, `"name"`, resp.GetEvalJson())
	})
	t.Run("a refused URL leaves the page where it is", func(t *testing.T) {
		for _, url := range []string{"javascript:alert(1)", "file:///etc/passwd", "data:text/html,hi"} {
			_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url}})
			var argErr *ArgumentError
			require.ErrorAs(t, err, &argErr)
		}
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, Url: "file:///etc/passwd"}}})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Equal(t, srv.URL+"/", s.URL())
		assert.Len(t, s.Pages(), 1)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "x", DelayMs: 1001}}})
		require.ErrorAs(t, err, &argErr)
	})
	t.Run("a click in the cross-site iframe reaches it", func(t *testing.T) {
		var ref string
		integrationEventually(t, "the frame's button", func() bool {
			found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Frame button", Role: "button"})
			require.NoError(t, err)
			if len(found.GetElements()) == 0 {
				return false
			}
			ref = found.GetElements()[0].GetRef()
			return true
		})
		_, err := a.click(ref)
		require.NoError(t, err)
		integrationEventually(t, "the frame's message", func() bool { return slices.Contains(a.events(), "frame clicked") })
	})
	t.Run("explicit reads refuse a password field for an agent and allow the user", func(t *testing.T) {
		secret := a.ref("textbox", "Secret")
		agent := Actor{AgentTabID: "agent-1"}
		user := Actor{User: true}

		var refused *RefusedError
		_, _, err := s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: secret, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE}, agent)
		require.ErrorAs(t, err, &refused)
		_, _, err = s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: secret, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, Attribute: "VALUE"}, agent)
		require.ErrorAs(t, err, &refused)

		assert.Equal(t, "hunter2", a.value(secret))
		value, _, err := s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: secret, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, Attribute: "VALUE"}, user)
		require.NoError(t, err)
		assert.Equal(t, "hunter2", value.GetValue())
		id, _, err := s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: secret, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, Attribute: "id"}, agent)
		require.NoError(t, err)
		assert.Equal(t, "secret", id.GetValue())
		box, _, err := s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: secret, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX}, agent)
		require.NoError(t, err)
		assert.Positive(t, box.GetBox().GetWidth())
		enabled, _, err := s.Read(ctx, "", &leapmuxv1.BrowserReadQuery{Ref: a.ref("button", "Disabled"), Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED}, agent)
		require.NoError(t, err)
		assert.Equal(t, "false", enabled.GetValue())
	})
	t.Run("scroll and the viewport", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{DeltaY: 600}}})
		require.NoError(t, err)
		integrationEventually(t, "the scroll", func() bool {
			resp, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "scrollY > 0"}}})
			require.NoError(t, err)
			return resp.GetEvalJson() == "true"
		})
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600}}})
		require.NoError(t, err)
		resp, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "innerWidth"}}})
		require.NoError(t, err)
		assert.Equal(t, "800", resp.GetEvalJson())
	})
	t.Run("a link click navigates and history goes back", func(t *testing.T) {
		resp, err := a.click(a.ref("link", "Next page"))
		require.NoError(t, err)
		assert.True(t, resp.GetEffects().GetNavigated())
		assert.Equal(t, srv.URL+"/next", resp.GetTarget().GetUrl(), "the target is as the action left it")
		resp, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK}})
		require.NoError(t, err)
		assert.Equal(t, srv.URL+"/", resp.GetTarget().GetUrl())
	})
	t.Run("a full-page screenshot fits in 8 MiB", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/noise"}})
		require.NoError(t, err)
		waitState(t, s, "the noise", func(st *leapmuxv1.BrowserState) bool {
			page := activePage(st)
			return page != nil && page.GetTitle() == "Noise ready"
		})
		shot, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, Actor{User: true})
		require.NoError(t, err)
		assert.LessOrEqual(t, len(shot.GetImage()), 8<<20)
		assert.Equal(t, "image/png", shot.GetMimeType())
		assert.LessOrEqual(t, shot.GetWidth(), int32(1568))
		jpeg, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{Format: leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG, MaxWidth: 400}, Actor{User: true})
		require.NoError(t, err)
		assert.Equal(t, "image/jpeg", jpeg.GetMimeType())
		assert.Equal(t, int32(400), jpeg.GetWidth())
	})
}

func TestWaitOnARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>later</title><div id="box" style="display:none">Done</div><p id="busy">Working</p><script>
setTimeout(() => { document.getElementById('box').style.display = 'block'; document.getElementById('busy').remove(); }, 300);
</script>`})
	s := h.open("tab-wait", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	for _, req := range []*leapmuxv1.WaitForBrowserRequest{
		{Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Done"}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_TextGone{TextGone: "Working"}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "#box"}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_Load{Load: leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_NETWORK_IDLE}},
	} {
		resp, err := s.Wait(ctx, req)
		require.NoError(t, err)
		assert.True(t, resp.GetMet(), "request %v", req)
	}
	resp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{TimeoutMs: 300, Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "never shown"}})
	require.NoError(t, err)
	assert.False(t, resp.GetMet())
	_, err = s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "##bad"}})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
}

func TestScreencastOfARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>ticker</title><p id="n">0</p><script>
let n = 0;
setInterval(() => { document.getElementById('n').textContent = String(++n); }, 50);
</script>`})
	s := h.open("tab-screencast", srv.URL+"/")
	v := s.Watch(ViewSize{Width: 640, Height: 400, DPR: 1})
	defer v.Close()
	var last uint64
	for range 3 {
		select {
		case frame, ok := <-v.Frames():
			require.True(t, ok)
			seq := FrameSeq(frame)
			assert.Greater(t, seq, last)
			last = seq
			data := frame.GetPacket().GetVideo().GetData()
			require.Greater(t, len(data), 2)
			assert.Equal(t, []byte{0xFF, 0xD8}, data[:2], "a frame is a JPEG")
			assert.Equal(t, "p1", frame.GetPageId())
			assert.Positive(t, frame.GetDeviceWidth())
			v.Ack(seq)
		case <-time.After(integrationTimeout):
			t.Fatal("no frame arrived from the real page")
		}
	}
}

func TestScreencastSendsAFrameOfANewViewportSize(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/":      `<title>static</title><p>A page that never changes by itself.</p>`,
		"/other": `<title>other</title><p>Another page that never changes by itself.</p>`,
	})
	for name, opensAtBlank := range map[string]bool{"a tab that opens at the page": false, "a tab that navigates from about:blank": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := srv.URL + "/"
			if opensAtBlank {
				url = AboutBlank
			}
			s := h.open("tab-viewport-"+strconv.FormatBool(opensAtBlank), url)
			v := s.Watch(ViewSize{Width: 1000, Height: 600, DPR: 1})
			defer v.Close()
			ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
			defer cancel()
			// next returns the next frame within limit, acknowledged as a pane does.
			next := func(what string, limit time.Duration) *leapmuxv1.BrowserMediaFrame {
				t.Helper()
				select {
				case frame, ok := <-v.Frames():
					require.True(t, ok, "the viewer closed before %s", what)
					v.Ack(FrameSeq(frame))
					return frame
				case <-time.After(limit):
					t.Fatalf("no frame arrived within %s: %s", limit, what)
					return nil
				}
			}
			next("the first frame", integrationTimeout)
			// A pane acknowledges each frame that it draws, so the viewer
			// takes every frame that the steps below cause.
			drained := make(chan struct{})
			stopDrain := make(chan struct{})
			go func() {
				defer close(drained)
				for {
					select {
					case frame, ok := <-v.Frames():
						if !ok {
							return
						}
						v.Ack(FrameSeq(frame))
					case <-stopDrain:
						return
					}
				}
			}()
			if opensAtBlank {
				// The steps of a user before a viewport change: two pages,
				// back, forward, and a reload.
				act := func(req *leapmuxv1.ActOnBrowserRequest) {
					t.Helper()
					_, err := s.Act(ctx, Actor{User: true}, req, ActionOptions{})
					require.NoError(t, err)
				}
				history := func(step leapmuxv1.BrowserHistoryStep) *leapmuxv1.ActOnBrowserRequest {
					return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: step}}
				}
				act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/"}})
				act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/other"}})
				act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK))
				act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD))
				act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD))
				waitState(t, s, "the reloaded page", func(st *leapmuxv1.BrowserState) bool {
					page := activePage(st)
					return page != nil && page.GetTitle() == "other" && !page.GetLoading()
				})
			}
			// Wait for the compositor to commit two animation frames so the
			// page is idle before the viewport change.
			evalJSONOn(t, ctx, s, "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))")
			close(stopDrain)
			<-drained

			_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844}}}, ActionOptions{})
			require.NoError(t, err)
			deadline := time.Now().Add(30 * time.Second)
			for {
				frame := next("a frame of the new viewport size", time.Until(deadline))
				if frame.GetDeviceWidth() == 390 && frame.GetDeviceHeight() == 844 {
					return
				}
			}
		})
	}
}

func mouseClickBatch(x, y float64) []*leapmuxv1.BrowserInputEvent {
	mouse := func(action leapmuxv1.BrowserMouseAction, buttons int32) *leapmuxv1.BrowserInputEvent {
		return &leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{
			Action: action, X: x, Y: y, Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, Buttons: buttons, ClickCount: 1,
		}}}
	}
	return []*leapmuxv1.BrowserInputEvent{
		mouse(leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE, 0),
		mouse(leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_DOWN, 1),
		mouse(leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_UP, 0),
	}
}

func evalJSONOn(t *testing.T, ctx context.Context, s *Session, expression string) string {
	t.Helper()
	resp, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: expression}}}, ActionOptions{})
	require.NoError(t, err)
	return resp.GetEvalJson()
}

func TestInputTypesKoreanThroughAComposition(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>ime</title><textarea id="t" style="position:absolute;left:0;top:0;width:300px;height:100px"></textarea>`})
	s := h.open("tab-ime", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	// A click before the page lays out the textarea focuses nothing, and the
	// composition then reaches no field. So click until the textarea has the
	// focus, as a user clicks again.
	seq := uint64(0)
	integrationEventually(t, "the textarea to take the focus", func() bool {
		seq++
		require.NoError(t, s.ApplyInput(ctx, "viewer", seq, mouseClickBatch(50, 50)))
		return evalJSONOn(t, ctx, s, "document.activeElement && document.activeElement.id") == `"t"`
	})
	composition := func(text string) *leapmuxv1.BrowserInputEvent {
		n := int32(len([]rune(text)))
		return &leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_Composition{Composition: &leapmuxv1.BrowserCompositionInput{Text: text, SelectionStart: n, SelectionEnd: n}}}
	}
	require.NoError(t, s.ApplyInput(ctx, "viewer", seq+1, []*leapmuxv1.BrowserInputEvent{
		composition("ㅎ"), composition("하"), composition("한"), composition("한ㄱ"), composition("한그"), composition("한글"),
		{Event: &leapmuxv1.BrowserInputEvent_InsertText{InsertText: "한글"}},
	}))
	var value string
	require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, "document.getElementById('t').value")), &value))
	assert.Equal(t, "한글", value)
}

func TestHistoryStatesTheWayForwardAfterEachStepBack(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/a": `<title>a</title><p>First</p>`,
		"/b": `<title>b</title><p>Second</p>`,
	})
	// A Browser tab opens at about:blank and navigates from there, as the
	// user's first URL does.
	s := h.open("tab-history-flags", AboutBlank)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	settled := func(what, title string, forward bool) {
		t.Helper()
		waitState(t, s, what, func(st *leapmuxv1.BrowserState) bool {
			page := activePage(st)
			return page != nil && page.GetTitle() == title && page.GetCanGoBack() && page.GetCanGoForward() == forward
		})
	}
	act := func(req *leapmuxv1.ActOnBrowserRequest) {
		t.Helper()
		_, err := s.Act(ctx, Actor{User: true}, req, ActionOptions{})
		require.NoError(t, err)
	}
	history := func(step leapmuxv1.BrowserHistoryStep) *leapmuxv1.ActOnBrowserRequest {
		return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: step}}
	}
	act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/a"}})
	settled("a", "a", false)
	act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/b"}})
	settled("b", "b", false)
	// Each round trips through the back-forward cache, which restores a page
	// without loading it again.
	for range 5 {
		act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK))
		settled("a, which can go forward", "a", true)
		act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD))
		settled("b again, which cannot go forward", "b", false)
	}
	// A step right after a navigation, as a user clicks Back at once: the
	// flags of the later step must win over those of the navigation.
	for i := range 10 {
		act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/b?" + strconv.Itoa(i)}})
		act(history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK))
		settled("the page before, which can go forward", "b", true)
	}
}

func TestInputWheelScrollsThePage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>tall</title><div style="height:5000px">tall</div>`})
	s := h.open("tab-wheel", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	wheel := &leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_Wheel{Wheel: &leapmuxv1.BrowserWheelInput{X: 100, Y: 100, DeltaY: 400}}}
	require.NoError(t, s.ApplyInput(ctx, "viewer", 1, []*leapmuxv1.BrowserInputEvent{wheel}))
	integrationEventually(t, "the page to scroll", func() bool {
		var scrollY float64
		require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, "window.scrollY")), &scrollY))
		return scrollY > 0
	})
}

func TestInputOpensASelectPopupForTheUser(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/": `<title>select</title>
<select id="s" style="position:absolute;left:10px;top:10px;width:160px;height:30px" onchange="window.changed = this.value">
<option value="r">Red</option><optgroup label="Cool"><option value="b">Blue</option></optgroup></select>`,
		"/next": `<title>next</title>`,
	})
	s := h.open("tab-select", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	assert.Equal(t, `"undefined"`, evalJSONOn(t, ctx, s, "typeof __leapmuxSelect"), "the page's own script cannot reach the binding")

	var state *leapmuxv1.BrowserState
	seq := uint64(0)
	integrationEventually(t, "the popup", func() bool {
		seq++
		require.NoError(t, s.ApplyInput(ctx, "viewer", seq, mouseClickBatch(60, 25)))
		state = waitStateTimeout(s, 2*time.Second, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil })
		return state != nil
	})
	popup := state.GetSelectPopup()
	require.Len(t, popup.GetOptions(), 2)
	assert.Equal(t, "Blue", popup.GetOptions()[1].GetLabel())
	assert.Equal(t, "Cool", popup.GetOptions()[1].GetGroup())
	assert.InDelta(t, 10, popup.GetAnchor().GetX(), 1)

	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: popup.GetPopupId(), Indices: []int32{1}}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, `"b"`, evalJSONOn(t, ctx, s, "window.changed"), "the answer dispatches change")
	assert.Nil(t, s.State().GetSelectPopup())

	seq++
	require.NoError(t, s.ApplyInput(ctx, "viewer", seq, mouseClickBatch(60, 25)))
	waitState(t, s, "the second popup", func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil })
	require.NoError(t, s.Navigate(ctx, "", srv.URL+"/next"))
	waitState(t, s, "the navigation to close the popup", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return st.GetSelectPopup() == nil && page != nil && page.GetTitle() == "next"
	})
}

// waitStateTimeout polls the state for up to d, and returns nil when ok never
// accepted it.
func waitStateTimeout(s *Session, d time.Duration, ok func(*leapmuxv1.BrowserState) bool) *leapmuxv1.BrowserState {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if state := s.State(); ok(state) {
			return state
		}
		time.Sleep(50 * time.Millisecond) // Polls a real browser
	}
	return nil
}

// pickFixtures serves testdata/pick/ with %WORKING_DIR% replaced by the
// fixture directory, which is the session's working directory, as a dev
// server would give absolute paths.
func pickFixtures(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("testdata", "pick"))
	require.NoError(t, err)
	dir, err = filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/frame.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, `<title>frame</title><iframe title="cross" style="position:absolute;left:0;top:0;width:400px;height:200px;border:0" src="http://localhost:%s/inner.html"></iframe>`, port)
			return
		}
		if r.URL.Path == "/inner.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<body style="margin:0"><button style="width:400px;height:200px">Inner button</button></body>`)
			return
		}
		name := filepath.Base(r.URL.Path)
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || name == "." || strings.HasPrefix(name, "..") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			data = []byte(strings.ReplaceAll(string(data), "%WORKING_DIR%", filepath.ToSlash(dir)))
		}
		_, _ = w.Write(data)
	}))
	_ = srv.Listener.Close()
	srv.Listener = listener
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, dir
}

type pickHarness struct {
	t   *testing.T
	s   *Session
	ctx context.Context
	seq uint64
}

func openPickPage(t *testing.T, h *harness, srv *httptest.Server, dir, tabID, page, title string) *pickHarness {
	t.Helper()
	userID := userid.MustNew("user-1")
	s, err := h.manager.Session(t.Context(), SessionKey{UserID: userID, TabID: tabID, URL: srv.URL + "/" + page, WorkingDir: dir})
	require.NoError(t, err)
	t.Cleanup(func() { h.manager.CloseSession(userID, tabID) })
	// The harness outlives open, a Find, and a pickAt that each take up to
	// integrationTimeout on a loaded runner.
	ctx, cancel := context.WithTimeout(t.Context(), 4*integrationTimeout)
	t.Cleanup(cancel)
	require.NoError(t, s.EnsureOpen(ctx))
	waitState(t, s, title, func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == title
	})
	// Inline scripts in the pick fixtures update document.title during HTML
	// parsing, before Chromium has necessarily painted and committed the first
	// compositor frame to Viz. Wait for two animation frames and one composite
	// pass so coordinate clicks in pickAt always hit the committed surface.
	evalJSONOn(t, ctx, s, "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))")
	_, _, err = s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
	require.NoError(t, err)
	return &pickHarness{t: t, s: s, ctx: ctx}
}

// center is the center of an element of the main frame, in the viewport.
func (p *pickHarness) center(selector string) (float64, float64) {
	p.t.Helper()
	quoted, _ := json.Marshal(selector)
	raw := evalJSONOn(p.t, p.ctx, p.s, "(() => { const r = document.querySelector("+string(quoted)+").getBoundingClientRect(); return [r.x + r.width / 2, r.y + r.height / 2] })()")
	var xy [2]float64
	require.NoError(p.t, json.Unmarshal([]byte(raw), &xy))
	return xy[0], xy[1]
}

// pickAt runs the picker and clicks a point, as the pane does.
func (p *pickHarness) pickAt(x, y float64) *leapmuxv1.BrowserPick {
	p.t.Helper()
	picks, unsubscribe := p.s.SubscribePicks()
	defer unsubscribe()
	require.NoError(p.t, p.s.SetPicker(p.ctx, true, "test-activation"))
	p.seq++
	require.NoError(p.t, p.s.ApplyInput(p.ctx, "picker", p.seq, mouseClickBatch(x, y)))
	select {
	case pick := <-picks:
		return pick
	case <-time.After(integrationTimeout):
		p.t.Fatal("no pick arrived")
		return nil
	}
}

func (p *pickHarness) pick(selector string) *leapmuxv1.BrowserPick {
	p.t.Helper()
	return p.pickAt(p.center(selector))
}

func requireSource(t *testing.T, pick *leapmuxv1.BrowserPick, file string, line int32, component, framework string) {
	t.Helper()
	source := pick.GetSource()
	require.NotNil(t, source, "the pick has no source; block:\n%s", pick.GetBlock())
	assert.Equal(t, file, source.GetFile())
	assert.Equal(t, line, source.GetLine())
	assert.Equal(t, component, source.GetComponent())
	assert.Equal(t, framework, source.GetFramework())
	assert.False(t, source.GetApproximate())
}

func TestPickLeavesOutTheValueOfEveryPasswordField(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// The click at (10, 10) lands on the box, above the fields, so the pick is
	// the box with every field inside it.
	srv := servePages(t, map[string]string{"/": `<title>login</title>
<div id="box" style="position:absolute;left:0;top:0;width:400px;height:140px;margin:0;padding-top:100px">
<input id="user" value="ada-lovelace">
<input id="typed" type="password" value="typed-secret">
<input id="managed" autocomplete="username current-password" value="managed-secret">
<input id="fresh" autocomplete="new-password" value="fresh-secret">
</div>`})
	p := openPickPage(t, h, srv, t.TempDir(), "tab-pick-password", "", "login")
	pick := p.pickAt(10, 10)
	html := pick.GetOuterHtml()
	require.Contains(t, html, `id="box"`, "the pick is the box")
	assert.Contains(t, html, "ada-lovelace", "a field that is no password keeps its value")
	for _, secret := range []string{"typed-secret", "managed-secret", "fresh-secret"} {
		assert.NotContains(t, html, secret)
		assert.NotContains(t, pick.GetBlock(), secret)
	}
}

func TestPickReadsEachFrameworksSource(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv, dir := pickFixtures(t)

	t.Run("react 18 takes the committed fiber", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-react18", "react18.html", "react18 ready")
		pick := p.pick("#save")
		requireSource(t, pick, "src/SaveBar.tsx", 8, "SaveBar", "react")
		assert.Equal(t, int32(7), pick.GetSource().GetColumn())
		assert.Equal(t, "button", pick.GetRole())
		assert.Equal(t, "Save", pick.GetName())
		assert.NotEmpty(t, pick.GetCropPng())
		assert.Contains(t, pick.GetBlock(), "source: src/SaveBar.tsx:8:7 SaveBar (react)")
	})
	t.Run("react 19 maps its stack frame through the module's source map", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-react19", "react19.html", "react19 ready")
		requireSource(t, p.pick("#save"), "src/SaveBar.tsx", 8, "SaveBar", "react")
		// The first frame under jsxDEV lies in node_modules: the owner's
		// frame stands in.
		requireSource(t, p.pick("#library"), "src/SaveBar.tsx", 8, "SaveBar", "react")
	})
	t.Run("vue reports the file that wrote the element", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-vue", "vue.html", "vue ready")
		requireSource(t, p.pick("#save"), "src/Settings.vue", 4, "Settings", "vue")
		requireSource(t, p.pick("#written"), "src/Writer.vue", 3, "Writer", "vue")
	})
	t.Run("svelte", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-svelte", "svelte.html", "svelte ready")
		pick := p.pick("#go")
		requireSource(t, pick, "src/Button.svelte", 2, "Button", "svelte")
		assert.Equal(t, int32(1), pick.GetSource().GetColumn(), "Svelte's 0-based column comes back 1-based")
	})
	t.Run("solid's attribute, and a path outside the working directory", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-attributes", "attributes.html", "attributes ready")
		pick := p.pick("#card")
		requireSource(t, pick, "src/Card.tsx", 3, "Card", "solid")
		assert.Equal(t, int32(5), pick.GetSource().GetColumn(), "solid's column is one past the <")
		assert.Nil(t, p.pick("#outside").GetSource(), "a source outside the working directory is dropped")
	})
	t.Run("a plain page has no source", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-plain", "plain.html", "plain")
		pick := p.pick("#plain")
		assert.Nil(t, pick.GetSource())
		assert.Equal(t, "Plain button", pick.GetName())
		assert.NotContains(t, pick.GetBlock(), "source:")
	})
	t.Run("a button in the cross-site iframe", func(t *testing.T) {
		p := openPickPage(t, h, srv, dir, "pick-frame", "frame.html", "frame")
		var buttonRef string
		integrationEventually(t, "the frame's button", func() bool {
			found, _, err := p.s.Find(p.ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Inner button", Role: "button"})
			if err != nil || len(found.GetElements()) != 1 {
				return false
			}
			buttonRef = found.GetElements()[0].GetRef()
			return true
		})
		// Find reads the OOPIF accessibility tree before Chromium's compositor
		// has necessarily committed the child frame and published its hit-test
		// region to Viz. Sync both frames and force a composite pass before
		// dispatching the picker click at (200, 100).
		_, err := p.s.Act(p.ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{
			Expression: "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))",
			Element:    refLocator(buttonRef),
		}}}, ActionOptions{})
		require.NoError(t, err)
		evalJSONOn(t, p.ctx, p.s, "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))")
		_, _, err = p.s.Screenshot(p.ctx, "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
		require.NoError(t, err)
		pick := p.pickAt(200, 100)
		assert.Equal(t, "Inner button", pick.GetName())
		assert.Equal(t, "button", pick.GetRole())
		resp, err := p.s.Act(p.ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: refLocator(pick.GetRef())}}}, ActionOptions{})
		require.NoError(t, err, "the pick's ref is live for the next command")
		assert.Equal(t, "p1", resp.GetTarget().GetPageId())
	})
}

// selectorClick clicks the first element that a CSS selector matches, as the
// user.
func selectorClick(t *testing.T, ctx context.Context, s *Session, selector string) {
	t.Helper()
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: selector}},
	}}}, ActionOptions{})
	require.NoError(t, err)
}

func TestRecordingOfARealPageWithNoViewer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>ticking</title><p id="n">0</p>
<script>let n = 0; setInterval(() => { document.getElementById('n').textContent = String(++n); document.body.style.background = n % 2 ? '#fee' : '#eef'; }, 50);</script>`})
	s := h.open("tab-record", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	record := func(op leapmuxv1.BrowserRecordOperation) {
		t.Helper()
		_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: op}}}, ActionOptions{})
		require.NoError(t, err)
	}
	record(leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START)
	id := s.State().GetRecordingId()
	require.NotEmpty(t, id)
	integrationEventually(t, "three recorded frames with no viewer", func() bool {
		recordings := s.Recordings().GetRecordings()
		return len(recordings) == 1 && recordings[0].GetFrameCount() >= 3
	})
	record(leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP)
	assert.Empty(t, s.State().GetRecordingId())

	resp, err := readFrames(t, s, id, 0, 0)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(resp.GetStills()), 3)
	var last int64
	for _, frame := range resp.GetStills() {
		assert.Equal(t, []byte{0xff, 0xd8}, frame.GetImage()[:2], "each frame is a JPEG")
		assert.GreaterOrEqual(t, frame.GetTimeUnixMs(), last, "frames keep their order")
		last = frame.GetTimeUnixMs()
	}
}

func TestDownloadOfARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/":           `<title>downloads</title><a id="dl" href="/report.txt" download="report.txt">Get the report</a>`,
		"/report.txt": "the quarterly report",
	})
	s := h.open("tab-download", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	complete := func(n int) []*leapmuxv1.BrowserDownload {
		t.Helper()
		var downloads []*leapmuxv1.BrowserDownload
		integrationEventually(t, "the completed downloads", func() bool {
			downloads = s.Downloads().GetDownloads()
			if len(downloads) != n {
				return false
			}
			for _, d := range downloads {
				if !d.GetComplete() {
					return false
				}
			}
			return true
		})
		return downloads
	}

	selectorClick(t, ctx, s, "#dl")
	first := complete(1)[0]
	assert.Equal(t, "report.txt", first.GetFileName())
	assert.Equal(t, srv.URL+"/report.txt", first.GetUrl())
	assert.Equal(t, filepath.Join(h.dataDir, "browser", "downloads", "tab-download", "report.txt"), first.GetPath())
	resp, err := s.ReadDownload(&leapmuxv1.ReadBrowserDownloadRequest{DownloadId: first.GetDownloadId()})
	require.NoError(t, err)
	assert.Equal(t, "the quarterly report", string(resp.GetData()))
	assert.True(t, resp.GetEnd())

	selectorClick(t, ctx, s, "#dl")
	assert.Equal(t, "report (1).txt", complete(2)[1].GetFileName(), "a second download of one name takes a number")
}

func TestFileChooserOfARealPage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>upload</title>
<input id="f" type="file" multiple accept="image/*,.pdf" onchange="window.names = Array.from(this.files).map((f) => f.name)">`})
	s := h.open("tab-chooser", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()

	selectorClick(t, ctx, s, "#f")
	state := waitState(t, s, "the file chooser", func(st *leapmuxv1.BrowserState) bool { return st.GetFileChooser() != nil })
	chooser := state.GetFileChooser()
	assert.True(t, chooser.GetMultiple())
	assert.Equal(t, "image/*,.pdf", chooser.GetAccept())

	require.NoError(t, s.ProvideFiles(ctx, &leapmuxv1.ProvideBrowserFilesRequest{TabId: "tab-chooser", ChooserId: chooser.GetChooserId(), Files: []*leapmuxv1.BrowserProvidedFile{
		{FileName: "a.png", Data: []byte("png bytes")},
		{FileName: "b.pdf", Data: []byte("pdf bytes")},
	}}, nil))
	assert.Nil(t, s.State().GetFileChooser())
	integrationEventually(t, "the page's change event", func() bool {
		return evalJSONOn(t, ctx, s, "window.names || null") == `["a.png","b.pdf"]`
	})
	assert.Equal(t, `"pdf bytes"`, evalJSONOn(t, ctx, s, "document.getElementById('f').files[1].text()"), "the page reads the user's file")
}

func TestFileChooserReportsItsRealFramesOrigin(t *testing.T) {
	t.Parallel()
	const input = `<body style="margin:0">
<input type="file" style="width:300px;height:100px"
 onchange="this.files[0].text().then(text => parent.postMessage(text, '*'))">
<script>requestAnimationFrame(() => requestAnimationFrame(() => parent.postMessage('ready', '*')))</script>
</body>`
	child := servePages(t, map[string]string{"/": input})
	_, childPort, err := net.SplitHostPort(child.Listener.Addr().String())
	require.NoError(t, err)
	childURL := "http://localhost:" + childPort
	for _, tc := range []struct {
		name    string
		sandbox string
		origin  string
	}{
		{name: "cross site", origin: childURL},
		{name: "opaque sandbox", sandbox: ` sandbox="allow-scripts"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := servePages(t, map[string]string{"/": `<body style="margin:0">
<script>addEventListener('message', e => { window.received = e.data })</script>
<iframe src="` + childURL + `/"` + tc.sandbox + ` style="border:0;width:300px;height:200px"></iframe>
</body>`})
			h := newHarness(t)
			s := h.open("tab-frame-chooser", srv.URL+"/")
			ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
			defer cancel()
			integrationEventually(t, "the frame to load", func() bool {
				return evalJSONOn(t, ctx, s, "window.received || null") == `"ready"`
			})
			// Ensure the parent compositor has committed the OOPIF surface and
			// hit-test region before dispatching a coordinate click into the frame.
			evalJSONOn(t, ctx, s, "new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))")
			_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{}, Actor{User: true})
			require.NoError(t, err)
			_, err = s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{
				Click: &leapmuxv1.BrowserPointerAction{Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{
					Point: &leapmuxv1.BrowserPoint{X: 75, Y: 50},
				}}},
			}}, ActionOptions{})
			require.NoError(t, err)
			state := waitState(t, s, "the frame's file chooser", func(st *leapmuxv1.BrowserState) bool { return st.GetFileChooser() != nil })
			chooser := state.GetFileChooser()
			assert.Equal(t, tc.origin, chooser.GetOrigin())

			require.NoError(t, s.ProvideFiles(ctx, &leapmuxv1.ProvideBrowserFilesRequest{
				ChooserId: chooser.GetChooserId(),
				Files:     []*leapmuxv1.BrowserProvidedFile{{FileName: "report.txt", Data: []byte("contents of report")}},
			}, nil))
			integrationEventually(t, "the frame to receive the file", func() bool {
				return evalJSONOn(t, ctx, s, "window.received || null") == `"contents of report"`
			})
		})
	}
}

func TestTextInputAt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/": `<style>body { margin:0 } body > * { display:block; box-sizing:border-box; width:200px; height:30px; margin:0 }</style>
				<input id="text" value="text">
				<input type="password">
				<textarea></textarea>
				<div contenteditable><span>editable</span></div>
				<label for="text"><span>label</span></label>
				<button>Save</button>
				<input readonly>
				<input disabled>
				<input type="checkbox">
				<input type="date">
				<input inputmode="none">
				<div contenteditable inputmode="none"><span>no keyboard</span></div>
				<div><input style="width:100%;height:100%"><div style="position:relative;top:-30px;height:30px">overlay</div></div>
				<div id="shadow"></div>
				<iframe style="border:0" src="http://localhost:` + port + `/child"></iframe>
				<script>
					document.getElementById('shadow').attachShadow({mode:'open'}).innerHTML = '<input type="email">';
					window.onload = () => document.title = 'ready';
				</script>`,
			"/child": `<body style="margin:0"><input style="height:25px" type="number">`,
		}
	})
	s := h.open("tab-touch", srv.URL+"/")
	waitState(t, s, "the test fields", func(st *leapmuxv1.BrowserState) bool {
		return activePage(st).GetTitle() == "ready"
	})
	for i, tc := range []struct {
		field string
		want  bool
	}{
		{"text", true}, {"password", true}, {"textarea", true}, {"editable", true}, {"label", true},
		{"button", false}, {"readonly", false}, {"disabled", false}, {"checkbox", false}, {"date", false},
		{"inputmode none", false}, {"editable inputmode none", false}, {"overlay", false},
		{"shadow", true}, {"iframe", true}, {"background", false},
	} {
		got, target, err := s.TextInputAt(t.Context(), "", &leapmuxv1.BrowserPoint{X: 10, Y: float64(i*30 + 15)})
		require.NoError(t, err, tc.field)
		assert.Equal(t, "p1", target.GetPageId())
		assert.Equal(t, tc.want, got, tc.field)
	}
	for _, at := range []*leapmuxv1.BrowserPoint{{}, {X: 100000}} {
		got, _, err := s.TextInputAt(t.Context(), "p1", at)
		require.NoError(t, err)
		assert.Equal(t, at.GetX() == 0, got)
	}
}

func TestScreencastRetainsLogicalSizeAfterDPRChange(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>size</title><input id="email" style="position:absolute;left:120px;top:110px;width:100px;height:50px"><script>document.addEventListener("pointerdown",e=>document.title=[e.clientX,e.clientY].join(","))</script>`})
	s := h.open("tab-dpr", srv.URL+"/")
	v := s.Watch(ViewSize{Width: 710, Height: 550, DPR: 2})
	v.ApplyUpdate(&leapmuxv1.MediaStreamConfig{EnableStillPatches: true}, nil)
	defer v.Close()
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	for i, size := range []*leapmuxv1.BrowserViewport{
		{Width: 390, Height: 844, DeviceScaleFactor: 1},
		{Width: 710, Height: 550, DeviceScaleFactor: 2},
	} {
		require.NoError(t, s.setViewport(ctx, size))
		for {
			select {
			case f := <-v.Frames():
				require.NotNil(t, f)
				v.Ack(FrameSeq(f))
				patch := f.GetPacket().GetStillPatch()
				if patch == nil || patch.GetFrameWidth() != size.GetWidth()*int32(size.GetDeviceScaleFactor()) {
					continue
				}
				assert.Equal(t, float64(size.GetWidth()), f.GetDeviceWidth()/f.GetPageScaleFactor(), "width %g scale %g", f.GetDeviceWidth(), f.GetPageScaleFactor())
				assert.Equal(t, float64(size.GetHeight()), f.GetDeviceHeight()/f.GetPageScaleFactor(), "height %g scale %g", f.GetDeviceHeight(), f.GetPageScaleFactor())
				require.NoError(t, s.ApplyInput(ctx, "viewer", uint64(i+1), mouseClickBatch(162, 135)))
				assert.Equal(t, `["email","162,135"]`, evalJSONOn(t, ctx, s, "[document.activeElement.id,document.title]"))
			case <-ctx.Done():
				t.Fatal("no settled screenshot at the requested pixel size")
			}
			break
		}
	}
}

// A PNG of noise needs three bytes for each pixel, which is more than a still may have.
func TestAStillOfALargePhotoIsAJPEG(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>photo</title><body style="margin:0"><canvas width=2560 height=1600 style="width:1280px;height:800px;display:block"></canvas><script>
		const g = document.querySelector("canvas").getContext("2d"), d = g.createImageData(2560, 1600), p = new Uint32Array(d.data.buffer)
		for (let i = 0, x = 1; i < p.length; i++) { x ^= x << 13; x ^= x >>> 17; x ^= x << 5; p[i] = x | 0xff000000 }
		g.putImageData(d, 0, 0)</script>`})
	s := h.open("tab-photo", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.setViewport(ctx, &leapmuxv1.BrowserViewport{Width: 1280, Height: 800, DeviceScaleFactor: 2}))
	v := s.Watch(ViewSize{Width: 1280, Height: 800, DPR: 2})
	defer v.Close()
	v.ApplyUpdate(&leapmuxv1.MediaStreamConfig{EnableStillPatches: true}, nil)
	for {
		select {
		case f := <-v.Frames():
			require.NotNil(t, f)
			v.Ack(FrameSeq(f))
			still := f.GetPacket().GetStillPatch()
			if still == nil {
				continue
			}
			assert.Equal(t, leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG, still.GetFormat())
			assert.Equal(t, []byte{0xFF, 0xD8}, still.GetImage()[:2])
			assert.Less(t, len(still.GetImage()), channelwire.MaxStillPictureBytes)
			assert.Equal(t, [2]int32{2560, 1600}, [2]int32{still.GetWidth(), still.GetHeight()})
			return
		case <-ctx.Done():
			t.Fatal("no still patch arrived")
		}
	}
}

// Chromium sends the picture of a static page again for each capture, at another scale
// when the device scale factor is not 1. No such picture starts another capture.
func TestScreencastOfAStaticPageSendsOnePictureAndOneStillPatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>static</title><body style="background:#246"><h1>Static page</h1>`})
	for _, scale := range []float64{1, 1.5, 2, 3} {
		t.Run(fmt.Sprintf("device scale factor %v", scale), func(t *testing.T) {
			t.Parallel()
			s := h.open(fmt.Sprintf("tab-static-page-%v", scale), srv.URL+"/")
			waitState(t, s, "the loaded page", func(state *leapmuxv1.BrowserState) bool {
				page := activePage(state)
				return page != nil && !page.GetLoading() && page.GetTitle() == "static"
			})
			require.NoError(t, s.setViewport(t.Context(), &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: scale}))
			p := pageOf(t, s, "")
			// The screencast starts when Chromium shows the page in its new size.
			require.NoError(t, p.call(t.Context(), runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: composedFramesExpr, AwaitPromise: new(true)}, nil))
			v := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 2})
			defer v.Close()
			v.ApplyUpdate(&leapmuxv1.MediaStreamConfig{EnableStillPatches: true}, nil)

			// collect takes the frames until the page is quiet after a still, and counts the
			// pictures. A defect captures the page again within twice settlePatchDelay, because
			// each round starts with the delay of a quiet page.
			collect := func(round int) int {
				var pictures []string
				patches := 0
				timeout := time.After(integrationTimeout)
				var quiet <-chan time.Time
				for {
					select {
					case frame := <-v.Frames():
						if patch := frame.GetPacket().GetStillPatch(); patch != nil {
							patches++
							assert.Equal(t, [2]int32{int32(800 * scale), int32(600 * scale)}, [2]int32{patch.GetWidth(), patch.GetHeight()}, "the still has each pixel of the page")
						} else {
							video := frame.GetPacket().GetVideo()
							assert.Equal(t, [2]int32{800, 600}, [2]int32{video.GetEncodedWidth(), video.GetEncodedHeight()}, "round %d: picture %d has the scale of a capture", round, len(pictures))
							pictures = append(pictures, string(video.GetData()))
						}
						if patches > 0 {
							quiet = time.After(700 * time.Millisecond)
						}
						v.Ack(FrameSeq(frame))
					case <-quiet:
						assert.LessOrEqual(t, patches, len(pictures), "round %d: each still needs a new picture", round)
						for i := 1; i < len(pictures); i++ {
							assert.False(t, pictures[i-1] == pictures[i], "round %d: picture %d repeats the one before it", round, i)
						}
						return len(pictures)
					case <-timeout:
						t.Fatalf("round %d: no still patch arrived", round)
					}
				}
			}
			const changes = 4
			total := collect(0)
			for round := 1; round <= changes; round++ {
				forgetStills(s)
				require.NoError(t, p.call(t.Context(), runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: fmt.Sprintf("void (document.body.style.background = '#24%d')", round)}, nil))
				total += collect(round)
			}
			// The first paint of a page can take two pictures. In about 1 of 180 rounds at a
			// scale above 1, Chromium also sent a picture of the right size that differs
			// slightly from the one before, and the page then gets one more still.
			assert.LessOrEqual(t, total, 1+changes+2, "a page that does not change gets no more pictures")
		})
	}
}

// forgetStills gives the next still patch the delay of a page that was quiet for
// maxSettlePatchDelay.
func forgetStills(s *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settleDelay, s.stillAt = 0, time.Time{}
}

// stillStarted reports whether a capture for a still patch started after forgetStills.
func stillStarted(s *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settleDelay > 0 || !s.stillAt.IsZero()
}

// A capture changes the page for a moment: its scale, or the place of its content when it
// hides the scrollbars. A click of an agent must reach its target also then.
func TestClicksOfAnAgentReachTheirTargetDuringCaptures(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// The button is narrower than the scrollbar, and it is at the right edge.
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>target</title><body style="margin:0"><div style="height:3000px"></div>
<button id="b" style="position:absolute;right:0;top:500px;width:10px;height:40px;padding:0">B</button>
<script>window.hits = []; addEventListener('mousedown', e => hits.push(e.target.id || e.target.localName), true)</script>`})
	agent := Actor{AgentTabID: "agent-1"}
	for name, tc := range map[string]struct {
		rounds int
		stills bool
		// during starts what captures the page before each click. It returns a wait for its end.
		during func(t *testing.T, ctx context.Context, s *Session, round int) (wait func())
	}{
		"a still patch": {12, true, func(t *testing.T, ctx context.Context, s *Session, round int) func() {
			p := pageOf(t, s, "")
			forgetStills(s)
			require.NoError(t, p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: fmt.Sprintf("void (document.body.style.background = '#ff%d')", round%10)}, nil))
			// The still starts when the pointer rests for pointerRestDelay after the last click.
			time.Sleep(pointerRestDelay + time.Duration(20+round%4*25)*time.Millisecond)
			return func() {}
		}},
		"a full-page screenshot": {8, false, func(t *testing.T, ctx context.Context, s *Session, round int) func() {
			done := make(chan error, 1)
			go func() {
				_, _, err := s.Screenshot(ctx, "", &leapmuxv1.BrowserScreenshotQuery{FullPage: true}, agent)
				done <- err
			}()
			time.Sleep(time.Duration(round%4) * 20 * time.Millisecond)
			return func() { require.NoError(t, <-done) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
			defer cancel()
			s := h.open("tab-agent-clicks-"+strings.ReplaceAll(name, " ", "-"), srv.URL+"/")
			require.NoError(t, s.setViewport(ctx, &leapmuxv1.BrowserViewport{Width: 390, Height: 600, DeviceScaleFactor: 2}))
			integrationEventually(t, "the page", func() bool {
				return evalJSONOn(t, ctx, s, "document.readyState === 'complete' && !!window.hits") == "true"
			})
			require.NotEqual(t, "390", evalJSONOn(t, ctx, s, "document.documentElement.clientWidth"), "the page has a scrollbar that takes space")
			var at [2]float64
			require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, "(r => [r.x + r.width / 2, r.y + r.height / 2])(document.getElementById('b').getBoundingClientRect())")), &at))
			v := s.Watch(ViewSize{Width: 390, Height: 600, DPR: 2})
			defer v.Close()
			v.ApplyUpdate(&leapmuxv1.MediaStreamConfig{EnableStillPatches: true}, nil)
			go func() {
				for frame := range v.Frames() {
					v.Ack(FrameSeq(frame))
				}
			}()

			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
			stills := 0
			for round := range tc.rounds {
				wait := tc.during(t, ctx, s, round)
				_, err := s.Act(ctx, agent, clickRequestAt(pointLocator(at[0], at[1])), ActionOptions{})
				require.NoError(t, err)
				wait()
				if stillStarted(s) {
					stills++
				}
			}
			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
			var hits []string
			require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, "window.hits")), &hits))
			assert.Equal(t, slices.Repeat([]string{"b"}, tc.rounds), hits, "each click reaches the button")
			if tc.stills {
				assert.GreaterOrEqual(t, stills, tc.rounds/2, "a still started before most clicks")
			}
		})
	}
}
