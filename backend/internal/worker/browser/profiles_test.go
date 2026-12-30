package browser

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestPersistentProfile(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/write" {
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "saved", MaxAge: 3600})
			_, _ = io.WriteString(w, "<script>localStorage.setItem('fixture', 'saved');document.title='written'</script>")
			return
		}
		cookie := "none"
		if c, err := r.Cookie("fixture"); err == nil && c.Value == "saved" {
			cookie = "saved"
		}
		_, _ = io.WriteString(w, "<script>document.title='"+cookie+":'+(localStorage.getItem('fixture')||'none')</script>")
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()

	open := func(m *Manager, tab, profile, path string) *Session {
		t.Helper()
		session, err := m.Session(ctx, SessionKey{
			UserID: userid.MustNew("user-1"), TabID: tab, ProfileID: profile, URL: server.URL + path,
		})
		require.NoError(t, err)
		require.NoError(t, session.EnsureOpen(ctx))
		return session
	}
	waitTitle := func(session *Session, title string) {
		t.Helper()
		waitState(t, session, title, func(state *leapmuxv1.BrowserState) bool {
			return activePage(state).GetTitle() == title
		})
	}
	original := open(h.manager, "profile-tab", "persistent", "/write")
	waitTitle(original, "written")
	require.NotEmpty(t, original.State().GetProfileSessionId())
	assert.Len(t, h.manager.BrowserPIDs(), 1)
	conn, err := original.Proxy().Dial(ctx, "169.254.169.254", 80)
	require.Error(t, err, "the persistent profile uses the existing egress policy")
	require.Nil(t, conn)

	h.manager.Shutdown(10 * time.Second)
	require.Empty(t, h.manager.BrowserPIDs())
	dir, err := ProfileDir(h.dataDir, "persistent")
	require.NoError(t, err)
	require.DirExists(t, dir)

	reopenedManager := NewManager(h.manager.cfg)
	t.Cleanup(func() { reopenedManager.Shutdown(10 * time.Second) })
	reopened := open(reopenedManager, "profile-tab", "persistent", "/read")
	waitTitle(reopened, "saved:saved")
	waitTitle(open(reopenedManager, "second-profile", "another", "/read"), "none:none")
	waitTitle(open(reopenedManager, "ephemeral", "", "/read"), "none:none")
	assert.Len(t, reopenedManager.BrowserPIDs(), 3)

	reopenedManager.CloseSession(userid.MustNew("user-1"), "profile-tab")
	require.DirExists(t, dir)
	require.NoError(t, reopenedManager.RemoveProfile(ctx, "persistent"))
	require.NoDirExists(t, dir)
}
