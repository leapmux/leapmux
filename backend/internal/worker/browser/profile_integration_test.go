package browser_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// cookiePages serves /set, which sets a persistent cookie, and /read, whose
// title states the cookies that the browser sent.
func cookiePages(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/set":
			http.SetCookie(w, &http.Cookie{Name: "signed_in", Value: "ada", Path: "/", MaxAge: 3600})
			_, _ = w.Write([]byte("<title>set</title>"))
		case "/read":
			cookie, err := r.Cookie("signed_in")
			value := "none"
			if err == nil {
				value = cookie.Value
			}
			_, _ = w.Write([]byte("<title>cookie:" + value + "</title>"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// openProfile opens the session of tabID in profile on m, at url, and waits
// for the active page's title.
func openProfile(t *testing.T, m *browser.Manager, tabID, profile, url, title string) *browser.Session {
	t.Helper()
	s, err := m.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: tabID, URL: url, Profile: profile})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.EnsureOpen(ctx))
	waitTitle(t, s, title)
	return s
}

func waitTitle(t *testing.T, s *browser.Session, title string) {
	t.Helper()
	waitState(t, s, "the title "+title, func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == title
	})
}

// profileManager starts a manager of the real browser over dataDir.
func profileManager(t *testing.T, dataDir string, clock quartz.Clock) *browser.Manager {
	t.Helper()
	return newHarness(t, func(cfg *browser.ManagerConfig) {
		cfg.Locate.DataDir = dataDir
		cfg.Clock = clock
		cfg.IdleTimeout = time.Minute
	}).manager
}

// A profile keeps its sign-ins: a cookie set in it survives the manager's stop
// and start. Chromium commits cookies to disk about every 30 s and at its
// close, so the cookie reaches the disk with the graceful stop; a SIGKILL of
// the next process, and an idle stop, keep the directory and the cookie.
func TestProfileKeepsItsCookies(t *testing.T) {
	t.Parallel()
	srv := cookiePages(t)
	dataDir := t.TempDir()
	profileDir := filepath.Join(dataDir, "browser", "profiles", "e2e")

	first := profileManager(t, dataDir, nil)
	openProfile(t, first, "tab-set", "e2e", srv.URL+"/set", "set")
	first.Shutdown(10 * time.Second)
	assert.DirExists(t, profileDir, "the stop keeps the profile's directory")

	second := profileManager(t, dataDir, nil)
	s := openProfile(t, second, "tab-read", "e2e", srv.URL+"/read", "cookie:ada")

	// A SIGKILL of the profile's process keeps the directory and the cookie
	// that the graceful stop committed.
	pids := second.BrowserPIDs()
	require.Len(t, pids, 1, "only the profile's browser runs")
	process, err := os.FindProcess(pids[0])
	require.NoError(t, err)
	require.NoError(t, process.Kill())
	waitState(t, s, "the crash to suspend the session", func(st *leapmuxv1.BrowserState) bool {
		return st.GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.DirExists(t, profileDir, "a crash keeps the profile's directory")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.EnsureOpen(ctx))
	waitTitle(t, s, "cookie:ada")
	second.Shutdown(10 * time.Second)

	// The idle stop, on a mock clock, keeps them too.
	clock := testutil.NewQuartzMock(t)
	third := profileManager(t, dataDir, clock)
	// The trap ensures that the idle timer exists before the clock moves. It
	// closes after the first timer, so the reopen's timer runs untrapped.
	idle := clock.Trap().AfterFunc("browser", "profile-idle")
	// The trap holds the open inside its start until the test releases the
	// timer, so the open runs in a goroutine. The goroutine reports its error
	// instead of failing the test, because only the test's goroutine may.
	type openResult struct {
		session *browser.Session
		err     error
	}
	opened := make(chan openResult, 1)
	go func() {
		s, err := third.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-idle", URL: srv.URL + "/read", Profile: "e2e"})
		if err == nil {
			ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
			err = s.EnsureOpen(ctx)
			cancel()
		}
		opened <- openResult{s, err}
	}()
	// The waits below cover a real browser's start, and its stop at the idle
	// timeout, so they take the deadline of an integration test: the 10 s of
	// testutil.DeadlineContext fails them on a loaded machine.
	waitCtx, cancelWait := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancelWait()
	idle.MustWait(waitCtx).MustRelease(waitCtx)
	idle.Close()
	var open openResult
	select {
	case open = <-opened:
	case <-waitCtx.Done():
		t.Fatal("the profile's session did not open")
	}
	require.NoError(t, open.err)
	s = open.session
	waitTitle(t, s, "cookie:ada")
	clock.Advance(time.Minute).MustWait(waitCtx)
	waitState(t, s, "the idle stop to suspend the session", func(st *leapmuxv1.BrowserState) bool {
		return st.GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.Empty(t, third.BrowserPIDs(), "the idle stop stopped the profile's browser")
	assert.DirExists(t, profileDir, "the idle stop keeps the profile's directory")
	ctx2, cancel2 := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel2()
	require.NoError(t, s.EnsureOpen(ctx2))
	waitTitle(t, s, "cookie:ada")
}

// A profile's process sends Chromium's own requests through its session's
// proxy, so the check allows Chromium's known background hosts, and fails
// only on another host.
func TestProfileSessionSendsNoStrayTraffic(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout+browser.StrayTrafficWindow)
	defer cancel()
	report, err := h.manager.CheckProfileStrayTraffic(ctx, browser.StrayTrafficWindow)
	require.NoError(t, err)
	assert.Equal(t, browser.ProfileBackgroundHosts, report.Allowed)
	require.NoError(t, report.Err(), "the proxy saw: %v", report.Seen)
	names, err := h.manager.ListProfiles()
	require.NoError(t, err)
	assert.Empty(t, names, "the check removes its profile")
}
