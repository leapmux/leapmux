package browser_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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

func TestBrowserTabsIsolateAndDestroyCookies(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := cookiePages(t)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()

	first := h.open("tab-first", srv.URL+"/set")
	waitForCookie := func(s *browser.Session, want string) {
		t.Helper()
		waitState(t, s, "the cookie title", func(st *leapmuxv1.BrowserState) bool {
			return activePage(st).GetTitle() == "cookie:"+want
		})
	}
	waitState(t, first, "the cookie to be set", func(st *leapmuxv1.BrowserState) bool {
		return activePage(st).GetTitle() == "set"
	})
	require.NoError(t, first.Navigate(ctx, "", srv.URL+"/read"))
	waitForCookie(first, "ada")
	_, err := first.Act(ctx, browser.Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{
			Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW,
			Url:       srv.URL + "/read",
		}},
	}, browser.ActionOptions{})
	require.NoError(t, err)
	require.Len(t, first.Pages(), 2)
	waitForCookie(first, "ada")

	second := h.open("tab-second", srv.URL+"/read")
	waitForCookie(second, "none")

	h.manager.SuspendSession("tab-first")
	require.NoError(t, first.EnsureOpen(ctx))
	waitForCookie(first, "none")

	require.NoError(t, first.Navigate(ctx, "", srv.URL+"/set"))
	waitState(t, first, "the cookie to be set again", func(st *leapmuxv1.BrowserState) bool {
		return activePage(st).GetTitle() == "set"
	})
	h.manager.CloseSession(userid.MustNew("user-1"), "tab-first")
	reopened := h.open("tab-first", srv.URL+"/read")
	waitForCookie(reopened, "none")
}
