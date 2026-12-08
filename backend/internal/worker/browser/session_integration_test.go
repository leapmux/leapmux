package browser_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// activeTitleIs accepts a state whose active page shows title.
func activeTitleIs(title string) func(*leapmuxv1.BrowserState) bool {
	return func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == title
	}
}

// A real browser that closes the session's last page makes the session open
// it again at the stored URL.
func TestSessionReopensTheLastPageThatTheBrowserClosed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Reopened</title>`})
	s := h.open("tab-reopen", srv.URL+"/")
	waitState(t, s, "the title", activeTitleIs("Reopened"))

	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, browser.CloseTargetForTest(ctx, s, "p1"))
	state := waitState(t, s, "the reopened page", func(st *leapmuxv1.BrowserState) bool {
		return st.GetActivePageId() == "p2" && activeTitleIs("Reopened")(st)
	})
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, state.GetStatus())
	assert.Equal(t, "The page was closed, so the tab opened it again.", state.GetStatusMessage())
	require.Len(t, state.GetPages(), 1)
	assert.Equal(t, srv.URL+"/", activePage(state).GetUrl())
}

// A shared browser that a signal kills suspends its sessions and leaves no
// run directory; the next use starts a new browser at the stored URL.
func TestSessionStartsANewBrowserAfterTheOldOneWasKilled(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Before</title>`, "/next": `<title>Next</title>`})
	s := h.open("tab-killed", srv.URL+"/")
	waitState(t, s, "the first title", activeTitleIs("Before"))
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.Navigate(ctx, "", srv.URL+"/next"))
	waitState(t, s, "the second title", activeTitleIs("Next"))

	pids := h.manager.BrowserPIDs()
	require.Len(t, pids, 1)
	runs, err := os.ReadDir(browser.RunDir(h.dataDir))
	require.NoError(t, err)
	require.Len(t, runs, 1, "the running browser has one run directory")
	process, err := os.FindProcess(pids[0])
	require.NoError(t, err)
	require.NoError(t, process.Kill())

	state := waitState(t, s, "the session to suspend", func(st *leapmuxv1.BrowserState) bool {
		return st.GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	assert.Equal(t, "The browser stopped unexpectedly. The next use starts it again.", state.GetStatusMessage())
	assert.Empty(t, state.GetPages())
	eventually(t, "the killed browser to leave no PID", func() bool {
		return len(h.manager.BrowserPIDs()) == 0
	})
	eventually(t, "the run directory of the killed browser to go", func() bool {
		entries, err := os.ReadDir(browser.RunDir(h.dataDir))
		return err == nil && len(entries) == 0
	})

	require.NoError(t, s.EnsureOpen(ctx))
	waitState(t, s, "the stored URL in the new browser", activeTitleIs("Next"))
	restarted := h.manager.BrowserPIDs()
	require.Len(t, restarted, 1)
	assert.NotEqual(t, pids[0], restarted[0])
}

func TestSessionRestoresTheLastSameDocumentURL(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{
		"/":     `<title>Before</title><script>history.pushState({}, "", "/next#section"); document.title = "Next"</script>`,
		"/next": `<title>Restored</title>`,
	})
	s := h.open("tab-history-state", srv.URL+"/")
	wantURL := srv.URL + "/next#section"
	waitState(t, s, "the history state URL and title to persist", func(*leapmuxv1.BrowserState) bool {
		metadata, active := s.TabPage()
		return active && metadata.URL == wantURL && metadata.Title == "Next"
	})
	h.manager.SuspendSession(s.TabID())
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.EnsureOpen(ctx))
	state := waitState(t, s, "the restored history state", activeTitleIs("Restored"))
	assert.Equal(t, wantURL, activePage(state).GetUrl())
}
