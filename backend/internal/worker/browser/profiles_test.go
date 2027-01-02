package browser

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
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

	reopenedManager := startManager(t, h.manager.cfg)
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

func TestPersistentProfileCDPProxyDefaultContext(t *testing.T) {
	t.Parallel()
	server := newFakeCDPServer()
	m := startManager(t, ManagerConfig{Locate: LocateConfig{DataDir: t.TempDir()}})
	m.profileStartFn = func(_ context.Context, dir, _ string) (*browserProcess, error) {
		proc := inProcessBrowser(t, server, nil)
		proc.profileDir = dir
		return proc, nil
	}
	t.Cleanup(func() { m.Shutdown(5 * time.Second) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s, err := m.Session(ctx, SessionKey{
		UserID:       userid.MustNew("user-1"),
		TabID:        "profile-cdp",
		ProfileID:    "persistent-cdp",
		BoundAgentID: "agent-1",
		URL:          AboutBlank,
	})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	eventually(t, "profile target discovery", func() bool { return server.called("Target.setDiscoverTargets") > 0 })

	firstPage := pageOf(t, s, "")
	firstTargetID := string(firstPage.targetID)

	server.hook("Target.getTargets", func(json.RawMessage) (any, error) {
		return map[string]any{"targetInfos": []any{
			map[string]any{
				"targetId": firstTargetID, "type": "page", "url": "https://example.com/empty-ctx",
				"browserContextId": "",
			},
			map[string]any{
				"targetId": "target-default-ctx", "type": "page", "url": "https://example.com/default-ctx",
				"browserContextId": "default-ctx",
			},
			map[string]any{
				"targetId": "target-webui", "type": "page", "url": "chrome://settings/",
				"browserContextId": "default-ctx",
			},
		}}, nil
	})
	server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		switch p.TargetID {
		case firstTargetID:
			return map[string]any{"targetInfo": map[string]any{
				"targetId": firstTargetID, "type": "page", "url": "https://example.com/empty-ctx",
				"browserContextId": "",
			}}, nil
		case "target-default-ctx":
			return map[string]any{"targetInfo": map[string]any{
				"targetId": "target-default-ctx", "type": "page", "url": "https://example.com/default-ctx",
				"browserContextId": "default-ctx",
			}}, nil
		default:
			return map[string]any{"targetInfo": map[string]any{
				"targetId": p.TargetID, "type": "page", "url": AboutBlank,
				"browserContextId": "default-ctx",
			}}, nil
		}
	})

	require.NoError(t, s.GrantProfileAccess(s.State().GetProfileSessionId(), "worker-1", "agent-1"))
	endpoint, err := s.OpenCDPEndpoint(ctx, Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	client, _, err := DialCDPForTest(t, endpoint.GetWsUrl())
	require.NoError(t, err)
	defer client.Close()

	// Target.getTargets returns both empty and non-empty default browserContextId
	// web targets on the dedicated profile process, while filtering chrome:// targets.
	targetsReply := client.Call("", "Target.getTargets", nil)
	require.Nil(t, targetsReply.Error)
	var listed struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfos"`
	}
	require.NoError(t, json.Unmarshal(targetsReply.Result, &listed))
	ids := make([]string, 0, len(listed.TargetInfos))
	for _, info := range listed.TargetInfos {
		ids = append(ids, info.TargetID)
	}
	assert.Equal(t, []string{firstTargetID, "target-default-ctx"}, ids)

	// Browser.setDownloadBehavior succeeds for both empty and non-empty default browserContextId.
	for _, ctxID := range []string{"", "default-ctx"} {
		reply := client.Call("", "Browser.setDownloadBehavior", map[string]any{
			"behavior":         "allow",
			"browserContextId": ctxID,
		})
		require.Nilf(t, reply.Error, "Browser.setDownloadBehavior with browserContextId=%q failed: %+v", ctxID, reply.Error)
	}

	// Target.createTarget succeeds for both empty and non-empty default browserContextId.
	for _, ctxID := range []string{"", "default-ctx"} {
		reply := client.Call("", "Target.createTarget", map[string]any{
			"url":              "https://example.com/new",
			"browserContextId": ctxID,
		})
		require.Nilf(t, reply.Error, "Target.createTarget with browserContextId=%q failed: %+v", ctxID, reply.Error)
		var created struct {
			TargetID string `json:"targetId"`
		}
		require.NoError(t, json.Unmarshal(reply.Result, &created))
		assert.NotEmpty(t, created.TargetID)
	}

	// Target.setDiscoverTargets relays targetCreated for both empty and non-empty default contexts.
	discoverReply := client.Call("", "Target.setDiscoverTargets", map[string]any{"discover": true})
	require.Nil(t, discoverReply.Error)
	server.emit("", "Target.targetCreated", map[string]any{"targetInfo": map[string]any{
		"targetId": "target-live-empty", "type": "page", "url": "https://example.com/live-empty", "browserContextId": "",
	}})
	server.emit("", "Target.targetCreated", map[string]any{"targetInfo": map[string]any{
		"targetId": "target-live-default", "type": "page", "url": "https://example.com/live-default", "browserContextId": "default-ctx",
	}})
	for _, wantID := range []string{"target-live-empty", "target-live-default"} {
		client.WaitEvent("Target.targetCreated", func(msg CDPTestMessage) bool {
			var ev struct {
				TargetInfo struct {
					TargetID string `json:"targetId"`
				} `json:"targetInfo"`
			}
			return json.Unmarshal(msg.Params, &ev) == nil && ev.TargetInfo.TargetID == wantID
		})
	}

	// Session-level Target.attachedToTarget relays child targets with empty or non-empty default
	// browserContextId and detaches chrome:// children.
	attachReply := client.Call("", "Target.attachToTarget", map[string]any{"targetId": firstTargetID, "flatten": true})
	require.Nil(t, attachReply.Error)
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attachReply.Result, &attached))
	require.NotEmpty(t, attached.SessionID)

	server.emit(attached.SessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "child-empty",
		"targetInfo": map[string]any{
			"targetId": "worker-empty", "type": "worker", "url": "https://example.com/w1.js", "browserContextId": "",
		},
	})
	server.emit(attached.SessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "child-default",
		"targetInfo": map[string]any{
			"targetId": "worker-default", "type": "worker", "url": "https://example.com/w2.js", "browserContextId": "default-ctx",
		},
	})
	server.emit(attached.SessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "child-webui",
		"targetInfo": map[string]any{
			"targetId": "webui-child", "type": "page", "url": "chrome://settings/", "browserContextId": "default-ctx",
		},
	})
	for _, wantChild := range []string{"child-empty", "child-default"} {
		client.WaitEvent("Target.attachedToTarget", func(msg CDPTestMessage) bool {
			if msg.SessionID != attached.SessionID {
				return false
			}
			var ev struct {
				SessionID string `json:"sessionId"`
			}
			return json.Unmarshal(msg.Params, &ev) == nil && ev.SessionID == wantChild
		})
	}
	eventually(t, "chrome:// child detached", func() bool {
		for _, c := range server.callLog("Target.detachFromTarget") {
			var p struct {
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(c.params, &p) == nil && p.SessionID == "child-webui" {
				return true
			}
		}
		return false
	})
}

func TestPersistentProfileProtections(t *testing.T) {
	t.Parallel()
	netFake := &fakeNet{}
	netFake.setAnswer("rebind.example", "93.184.216.34")
	server := newFakeCDPServer()
	m := startManager(t, ManagerConfig{
		Locate: LocateConfig{DataDir: t.TempDir()},
		Dialer: newTestDialer(netFake),
	})
	m.profileStartFn = func(_ context.Context, dir, _ string) (*browserProcess, error) {
		proc := inProcessBrowser(t, server, nil)
		proc.profileDir = dir
		return proc, nil
	}
	t.Cleanup(func() { m.Shutdown(5 * time.Second) })

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	// Manager.Session refuses combining Offline with a persistent profile.
	_, err := m.Session(ctx, SessionKey{
		UserID:    userid.MustNew("user-1"),
		TabID:     "profile-offline",
		ProfileID: "persistent-offline",
		Offline:   true,
	})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, "offline")

	// Open a non-offline persistent profile tab and verify egress and navigation rules.
	s, err := m.Session(ctx, SessionKey{
		UserID:    userid.MustNew("user-1"),
		TabID:     "profile-protected",
		ProfileID: "persistent-protected",
		URL:       AboutBlank,
	})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))

	// EgressProxy blocks cloud metadata, link-local, unspecified, and reserved document hosts.
	proxy := s.Proxy()
	require.NotNil(t, proxy)
	for _, host := range []string{"169.254.169.254", "metadata.google.internal", "0.0.0.0", "doc-1.doc.leapmux.internal"} {
		conn, dialErr := proxy.Dial(ctx, host, 80)
		requireRefused(t, dialErr)
		assert.Nil(t, conn, host)
	}

	// EgressProxy also blocks DNS rebinding from public to loopback or private addresses.
	conn, err := proxy.Dial(ctx, "rebind.example", 80)
	require.NoError(t, err)
	_ = conn.Close()
	for _, rebound := range []string{"127.0.0.1", "10.0.0.1"} {
		netFake.setAnswer("rebind.example", rebound)
		reboundConn, dialErr := proxy.Dial(ctx, "rebind.example", 80)
		requireRefused(t, dialErr)
		assert.Nil(t, reboundConn, rebound)
	}

	// Session.Navigate and Session.Act refuse forbidden schemes and offline-document URLs.
	for _, badURL := range []string{
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html,hi",
		"https://doc-1.doc.leapmux.internal/index.html",
	} {
		require.ErrorIs(t, s.Navigate(ctx, "", badURL), ErrURLNotAllowed, badURL)
		var argErr *ArgumentError
		_, actErr := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: badURL},
		}, ActionOptions{})
		require.ErrorAs(t, actErr, &argErr, badURL)
		assert.Contains(t, argErr.Message, ErrURLNotAllowed.Error(), badURL)
		_, newPageErr := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{
				Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW,
				Url:       badURL,
			}},
		}, ActionOptions{})
		require.ErrorAs(t, newPageErr, &argErr, badURL)
		assert.Contains(t, argErr.Message, ErrURLNotAllowed.Error(), badURL)
	}
}

func TestPersistentProfileUnsettledChromiumOwnership(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	const profileID = "busy-profile"
	dir, err := ProfileDir(f.dataDir, profileID)
	require.NoError(t, err)

	// Start an external browser process holding the profile's --user-data-dir.
	external, err := startBrowser(ctx, processConfig{
		exe:        Executable{Path: testBinary(t)},
		dataDir:    f.dataDir,
		profileDir: dir,
		proxyURL:   "socks5://127.0.0.1:1",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		external.stop(closeGrace)
		<-external.exited
	})
	require.DirExists(t, dir)

	// Starting a session on that profile refuses while the external process runs.
	s, err := f.m.Session(ctx, SessionKey{
		UserID:    userid.MustNew("user-1"),
		TabID:     "profile-busy",
		ProfileID: profileID,
		URL:       AboutBlank,
	})
	require.NoError(t, err)
	var refused *RefusedError
	require.ErrorAs(t, s.EnsureOpen(ctx), &refused)
	assert.Contains(t, refused.Message, "Chromium still uses the browser profile")

	// Removing the profile also refuses and preserves its directory on disk.
	err = f.m.RemoveProfile(ctx, profileID)
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, "Chromium still uses the browser profile")
	require.DirExists(t, dir)

	// Once the external process exits, opening and later removing the profile succeed.
	external.stop(closeGrace)
	<-external.exited
	require.NoError(t, s.EnsureOpen(ctx))
	assert.Len(t, f.m.BrowserPIDs(), 1)
	f.m.CloseSession(userid.MustNew("user-1"), "profile-busy")
	require.DirExists(t, dir)
	require.NoError(t, f.m.RemoveProfile(ctx, profileID))
	require.NoDirExists(t, dir)
}

func TestPersistentProfileNetworkRoutingAndProcessLifecycle(t *testing.T) {
	t.Parallel()
	var localDials atomic.Int32
	classes := map[string]AddressClass{"public.test": ClassPublic}
	router := newFakeRouter(t, classes)
	f := newManagerFixture(t, fakeBehavior{}, nil, func(cfg *ManagerConfig) {
		cfg.OpenRoute = router.open
		cfg.Dialer = unusedDialer(&localDials)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	const profileID = "routed-profile"
	dir, err := ProfileDir(f.dataDir, profileID)
	require.NoError(t, err)

	profiled, err := f.m.Session(ctx, SessionKey{
		UserID:          userid.MustNew("user-1"),
		TabID:           "profile-routed",
		ProfileID:       profileID,
		NetworkWorkerID: routeTestWorker,
		URL:             AboutBlank,
	})
	require.NoError(t, err)
	f.open(profiled)

	// Verify Chromium launched with the dedicated profile dir and the session's SOCKS5 proxy.
	runs := f.runs()
	require.Len(t, runs, 1)
	assert.True(t, slices.Contains(runs[0].Args, "--user-data-dir="+dir), "args: %v", runs[0].Args)
	var proxyArg string
	for _, arg := range runs[0].Args {
		if v, ok := strings.CutPrefix(arg, "--proxy-server="); ok {
			proxyArg = v
		}
	}
	require.True(t, strings.HasPrefix(proxyArg, "socks5://127.0.0.1:"), "unexpected proxy arg: %q", proxyArg)

	// Traffic through the profile process's --proxy-server SOCKS5 listener reaches the remote route.
	conn, err := socksClient(t, proxyArg).DialContext(ctx, "tcp", "public.test:443")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)
	echoed := make([]byte, 4)
	_, err = io.ReadFull(conn, echoed)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(echoed))
	assert.Equal(t, []string{"public.test"}, router.route(t, 0).hosts())
	assert.Zero(t, localDials.Load(), "a routed profiled tab must never dial locally")

	// Class rebinding on the routed profiled tab is refused by the same egress policy.
	classes["public.test"] = ClassLocal
	_, err = profiled.Proxy().Dial(ctx, "public.test", 80)
	requireRefused(t, err)

	// Also open an ephemeral tab so BrowserPIDs and Shutdown cover both shared and profile processes.
	ephemeral := f.session("ephemeral-tab")
	f.open(ephemeral)
	assert.Len(t, f.m.BrowserPIDs(), 2)

	f.m.Shutdown(5 * time.Second)
	assert.Empty(t, f.m.BrowserPIDs())
	assert.True(t, router.route(t, 0).closed())
	require.DirExists(t, dir, "Shutdown must preserve the persistent profile directory on disk")
}
