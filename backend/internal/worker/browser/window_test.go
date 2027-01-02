package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// ---- The window mode's decision ------------------------------------------------

// The table states the OS on which a person verified the window mode; the
// other OS wait for the person's checks (Item 51).
func TestWindowModeIsVerifiedOnMacOSOnly(t *testing.T) {
	t.Parallel()
	assert.True(t, windowModeVerified("darwin"))
	for _, goos := range []string{"windows", "linux", "freebsd", ""} {
		assert.False(t, windowModeVerified(goos), goos)
	}
}

// envOf is a getenv over a fixed environment.
func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestWindowDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		wanted   bool
		platform windowPlatform
		on       bool
		ozone    string
		reason   string
	}{
		{name: "off by the setting", wanted: false, platform: windowPlatform{goos: "darwin", getenv: envOf(nil), verified: true}},
		{name: "macOS", wanted: true, platform: windowPlatform{goos: "darwin", getenv: envOf(nil), verified: true}, on: true},
		{name: "Windows, once verified", wanted: true, platform: windowPlatform{goos: "windows", getenv: envOf(nil), verified: true}, on: true},
		{name: "Windows, not verified yet", wanted: true, platform: windowPlatform{goos: "windows", getenv: envOf(nil)}, reason: "the browser window is not verified on Windows yet"},
		{name: "Linux, not verified yet", wanted: true, platform: windowPlatform{goos: "linux", getenv: envOf(map[string]string{"DISPLAY": ":0"})}, reason: "the browser window is not verified on Linux yet"},
		{name: "Linux on X11", wanted: true, platform: windowPlatform{goos: "linux", getenv: envOf(map[string]string{"DISPLAY": ":0"}), verified: true}, on: true, ozone: "x11"},
		{name: "Linux on Wayland", wanted: true, platform: windowPlatform{goos: "linux", getenv: envOf(map[string]string{"WAYLAND_DISPLAY": "wayland-0"}), verified: true}, on: true, ozone: "wayland"},
		{name: "Linux with XWayland too takes native Wayland", wanted: true, platform: windowPlatform{goos: "linux", getenv: envOf(map[string]string{"DISPLAY": ":0", "WAYLAND_DISPLAY": "wayland-0"}), verified: true}, on: true, ozone: "wayland"},
		{name: "Linux with no display", wanted: true, platform: windowPlatform{goos: "linux", getenv: envOf(nil), verified: true}, reason: "this machine has no display: DISPLAY and WAYLAND_DISPLAY are unset"},
		{name: "another Unix with no display", wanted: true, platform: windowPlatform{goos: "freebsd", getenv: envOf(nil), verified: true}, reason: "this machine has no display: DISPLAY and WAYLAND_DISPLAY are unset"},
		{name: "macOS, not verified", wanted: true, platform: windowPlatform{goos: "darwin", getenv: envOf(nil)}, reason: "the browser window is not verified on macOS yet"},
		{name: "another Unix, not verified", wanted: true, platform: windowPlatform{goos: "freebsd", getenv: envOf(map[string]string{"DISPLAY": ":0"})}, reason: "the browser window is not verified on freebsd yet"},
	} {
		on, ozone, reason := decideWindow(tc.wanted, tc.platform)
		assert.Equal(t, tc.on, on, tc.name)
		assert.Equal(t, tc.ozone, ozone, tc.name)
		assert.Equal(t, tc.reason, reason, tc.name)
	}
}

func TestLaunchArgs(t *testing.T) {
	t.Parallel()
	const proxy = "socks5://127.0.0.1:1"
	for _, goos := range []string{"linux", "darwin", "windows"} {
		headless := launchArgs(processConfig{}, proxy, goos)
		assert.Contains(t, headless, "--headless", goos)
		assert.Contains(t, headless, "--no-startup-window", goos)
		assert.Contains(t, headless, "--proxy-server="+proxy, goos)
		// A container's /dev/shm holds 64 MB, which a few renderers fill.
		assert.Equal(t, goos == "linux", slices.Contains(headless, "--disable-dev-shm-usage"), goos)
		assert.False(t, slices.ContainsFunc(headless, func(arg string) bool { return strings.HasPrefix(arg, "--ozone-platform=") }), goos)

		windowed := launchArgs(processConfig{windowed: true}, proxy, goos)
		assert.NotContains(t, windowed, "--headless", goos)
		assert.Contains(t, windowed, "--no-startup-window", goos, "no window of the default profile opens")
		assert.Equal(t, goos == "linux", slices.Contains(windowed, "--disable-dev-shm-usage"), goos)
		for _, flag := range []string{"--disable-backgrounding-occluded-windows", "--disable-renderer-backgrounding", "--disable-background-timer-throttling"} {
			assert.NotContains(t, windowed, flag, "the anti-throttling flags changed no measurement")
		}
	}
	assert.Contains(t, launchArgs(processConfig{windowed: true, ozonePlatform: "wayland"}, proxy, "linux"), "--ozone-platform=wayland")
	assert.Contains(t, launchArgs(processConfig{windowed: true, ozonePlatform: "x11"}, proxy, "linux"), "--ozone-platform=x11")
	assert.NotContains(t, launchArgs(processConfig{ozonePlatform: "x11"}, proxy, "linux"), "--ozone-platform=x11", "a headless browser needs no display server")
}

func TestBrowserEnvKeepsTheDisplay(t *testing.T) {
	t.Parallel()
	env := filterBrowserEnv([]string{"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0", "XAUTHORITY=/run/user/1000/xauth", "LEAPMUX_CONTROL_SOCK=/tmp/s", "PATH=/usr/bin"}, false)
	assert.Equal(t, []string{"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0", "XAUTHORITY=/run/user/1000/xauth", "PATH=/usr/bin"}, env)
}

// ---- The window mode of the manager, with the fake browser process -------------

// windowManager runs a manager of the fake browser process with the window
// setting on, on platform.
func windowManager(t *testing.T, behavior fakeBehavior, platform windowPlatform) *managerFixture {
	t.Helper()
	return newManagerFixture(t, behavior, nil, func(cfg *ManagerConfig) {
		cfg.Window = true
		cfg.platform = &platform
	})
}

func headlessRun(run fakeRun) bool { return slices.Contains(run.Args, "--headless") }

// The plan's check: `on` and no display on Linux starts the browser headless,
// and the state says that no window can show.
func TestWindowStartWithoutADisplayRunsHeadless(t *testing.T) {
	t.Parallel()
	f := windowManager(t, fakeBehavior{}, windowPlatform{goos: "linux", getenv: envOf(nil), verified: true})
	s := f.session("tab-no-display")
	f.open(s)
	runs := f.runs()
	require.Len(t, runs, 1)
	assert.True(t, headlessRun(runs[0]))
	assert.False(t, s.State().GetWindowSupported())
}

// The window mode on an OS that nobody verified yet runs headless, whatever
// its display.
func TestWindowStartOnAnUnverifiedOSRunsHeadless(t *testing.T) {
	t.Parallel()
	f := windowManager(t, fakeBehavior{}, windowPlatform{goos: "linux", getenv: envOf(map[string]string{"DISPLAY": ":0"})})
	s := f.session("tab-unverified")
	assert.False(t, s.State().GetWindowSupported(), "a session that never opened reports the next start")
	f.open(s)
	assert.True(t, headlessRun(f.runs()[0]))
	assert.False(t, s.State().GetWindowSupported())
}

// A windowed browser on Linux uses the session's display server.
func TestWindowStartOnLinuxUsesTheDisplayServer(t *testing.T) {
	t.Parallel()
	f := windowManager(t, fakeBehavior{}, windowPlatform{goos: "linux", getenv: envOf(map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}), verified: true})
	s := f.session("tab-wayland")
	assert.True(t, s.State().GetWindowSupported())
	f.open(s)
	args := f.runs()[0].Args
	assert.NotContains(t, args, "--headless")
	assert.Contains(t, args, "--ozone-platform=wayland")
	assert.True(t, s.State().GetWindowSupported())
}

// The plan's check: a browser that exits at a windowed start and runs
// headless keeps the Worker headless until it restarts.
func TestWindowFallsBackToHeadlessWhenAWindowedStartExits(t *testing.T) {
	t.Parallel()
	f := windowManager(t, fakeBehavior{Mode: "exit-when-windowed", Stderr: "Missing X server or $DISPLAY"}, windowPlatform{goos: "darwin", getenv: envOf(nil), verified: true})
	s := f.session("tab-fallback")
	f.open(s)
	runs := f.runs()
	require.Len(t, runs, 2)
	assert.False(t, headlessRun(runs[0]), "the first start is windowed")
	assert.True(t, headlessRun(runs[1]), "the next start has --headless")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	assert.False(t, s.State().GetWindowSupported())

	// A later start stays headless: the crash ends the browser, and the next
	// use starts it once, headless.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_ = f.process().conn.Call(ctx, "", "Fake.crash", nil, nil)
	eventually(t, "the crash to suspend the session", func() bool {
		return s.State().GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	})
	f.open(s)
	runs = f.runs()
	require.Len(t, runs, 3, "no windowed start again")
	assert.True(t, headlessRun(runs[2]))
	assert.False(t, s.State().GetWindowSupported())
}

// The plan's check: a browser that fails headless too fails for a cause that
// is not the display, which the session reports, and the window mode stays
// for the next start.
func TestWindowKeepsTheModeWhenTheHeadlessStartFailsToo(t *testing.T) {
	t.Parallel()
	f := windowManager(t, fakeBehavior{Mode: "exit-at-start", Stderr: "No usable sandbox! You are probably running in a container."}, windowPlatform{goos: "darwin", getenv: envOf(nil), verified: true})
	s := f.session("tab-sandbox")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	err := s.EnsureOpen(ctx)
	cancel()
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "--browser-no-sandbox")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE, s.State().GetStatus())
	runs := f.runs()
	require.Len(t, runs, 2)
	assert.False(t, headlessRun(runs[0]))
	assert.True(t, headlessRun(runs[1]))
	assert.True(t, s.State().GetWindowSupported(), "the window mode stays")

	writeFakeBehavior(t, f.dataDir, fakeBehavior{Record: f.record})
	f.open(s)
	runs = f.runs()
	require.Len(t, runs, 3)
	assert.False(t, headlessRun(runs[2]), "the next start is windowed")
	assert.True(t, s.State().GetWindowSupported())
}

// ---- The session's windows, with the in-process fake browser -------------------

// newWindowFixture runs a session fixture whose fake browser runs with
// windows.
func newWindowFixture(t *testing.T, configure ...func(*ManagerConfig)) *sessionFixture {
	t.Helper()
	f := newSessionFixture(t, nil, configure...)
	f.startWithWindows()
	return f
}

// startWithWindows makes the next start of the browser a windowed one. A test sets it
// before the start, because the session reads windowed without a lock.
func (f *sessionFixture) startWithWindows() {
	f.m.startFn = func(context.Context) (*browserProcess, error) {
		proc := inProcessBrowser(f.t, f.server, f.clock)
		proc.windowed = true
		return proc, nil
	}
}

var (
	windowUser  = Actor{User: true}
	windowAgent = Actor{AgentTabID: "agent-tab"}
)

func windowRequest(op leapmuxv1.BrowserWindowOperation) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: op}}}
}

func showWindow(t *testing.T, s *Session) {
	t.Helper()
	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW), ActionOptions{})
	require.NoError(t, err)
}

func hideWindow(t *testing.T, s *Session) {
	t.Helper()
	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE), ActionOptions{})
	require.NoError(t, err)
}

// windowOf is a page's window, as the session learned it.
func windowOf(t *testing.T, s *Session, pageID string) int64 {
	t.Helper()
	p := pageOf(t, s, pageID)
	s.mu.Lock()
	defer s.mu.Unlock()
	require.NotZero(t, p.windowID, "the session learned the window of %s", pageID)
	return int64(p.windowID)
}

// boundsCalls lists the bounds of each Browser.setWindowBounds of a window,
// in order.
func boundsCalls(f *fakeCDPServer, windowID int64) []map[string]any {
	var out []map[string]any
	for _, c := range f.callLog("Browser.setWindowBounds") {
		var p struct {
			WindowID int64          `json:"windowId"`
			Bounds   map[string]any `json:"bounds"`
		}
		if json.Unmarshal(c.params, &p) == nil && p.WindowID == windowID {
			out = append(out, p.Bounds)
		}
	}
	return out
}

var minimized = map[string]any{"windowState": "minimized"}

// tabHolds is the number of holds of one tab.
func tabHolds(m *Manager, tabID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.holds[tabID]
}

func TestWindowPageOpensMinimizedAndShowRestoresItsBounds(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-window", "")
	f.open(s)

	created := f.server.callLog("Target.createTarget")
	require.Len(t, created, 1)
	var params map[string]any
	require.NoError(t, json.Unmarshal(created[0].params, &params))
	assert.Equal(t, true, params["newWindow"], "each page has a window of its own")
	assert.Equal(t, "minimized", params["windowState"])
	assert.Equal(t, false, params["focus"])
	window := windowOf(t, s, "p1")
	assert.Equal(t, []map[string]any{minimized}, boundsCalls(f.server, window), "the page's window is minimized right after it opens")
	state := s.State()
	assert.True(t, state.GetWindowSupported())
	assert.False(t, state.GetWindowShown())

	// The first show: 1280×800, centered on the primary display's work area.
	showWindow(t, s)
	assert.Equal(t, []map[string]any{minimized, {"windowState": "normal"}, {"left": float64(320), "top": float64(152), "width": float64(1280), "height": float64(800)}}, boundsCalls(f.server, window))
	activated := f.server.callLog("Target.activateTarget")
	require.Len(t, activated, 1)
	assert.Contains(t, string(activated[0].params), string(pageOf(t, s, "p1").targetID))
	assert.True(t, s.State().GetWindowShown())
	assert.Equal(t, 1, tabHolds(f.m, "tab-window"), "a shown window holds the session")

	// The user moves the window, and hides it.
	f.server.setWindowBoundsAs(window, map[string]any{"left": float64(40), "top": float64(50), "width": float64(900), "height": float64(700)})
	hideWindow(t, s)
	assert.Equal(t, minimized, boundsCalls(f.server, window)[3])
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-window"))

	// The next show restores the bounds that the window had.
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}, {"left": float64(40), "top": float64(50), "width": float64(900), "height": float64(700)}}, boundsCalls(f.server, window)[4:])

	// A show of a shown window restores it and brings it to the front, where
	// the user put it.
	f.server.setWindowBoundsAs(window, map[string]any{"left": float64(70)})
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}}, boundsCalls(f.server, window)[6:])
	assert.Len(t, f.server.callLog("Target.activateTarget"), 3)

	// A hide of a hidden window does nothing.
	hideWindow(t, s)
	hideWindow(t, s)
	assert.Len(t, boundsCalls(f.server, window), 8)
}

// A maximized window comes back maximized.
func TestWindowShowRestoresAMaximizedWindow(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-maximized", "")
	f.open(s)
	window := windowOf(t, s, "p1")
	showWindow(t, s)
	f.server.setWindowBoundsAs(window, map[string]any{"windowState": "maximized"})
	hideWindow(t, s)
	before := len(boundsCalls(f.server, window))
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}, {"windowState": "maximized"}}, boundsCalls(f.server, window)[before:])
}

// screencastCalls lists the screencast calls on one CDP session, as "stop",
// "keep-alive", or "viewer".
func screencastCalls(f *fakeCDPServer, sessionID string) []string {
	var out []string
	for _, c := range f.callLog("Page.startScreencast", "Page.stopScreencast") {
		if c.sessionID != sessionID {
			continue
		}
		if c.method == "Page.stopScreencast" {
			out = append(out, "stop")
			continue
		}
		var p struct {
			EveryNthFrame int64 `json:"everyNthFrame"`
			MaxWidth      int64 `json:"maxWidth"`
			MaxHeight     int64 `json:"maxHeight"`
			Quality       int64 `json:"quality"`
		}
		_ = json.Unmarshal(c.params, &p)
		if p.EveryNthFrame == 60 && p.MaxWidth == 16 && p.MaxHeight == 16 && p.Quality == 10 {
			out = append(out, "keep-alive")
		} else {
			out = append(out, "viewer")
		}
	}
	return out
}

func TestWindowKeepAliveScreencast(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-keepalive", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	sequence := func(want ...string) func() bool {
		return func() bool { return slices.Equal(screencastCalls(f.server, p1.sessionID), want) }
	}
	eventually(t, "the keep-alive screencast of a minimized page with no viewer", sequence("keep-alive"))

	// Chromium requires the keep-alive screencast to stop before a viewer
	// can start a full-size screencast.
	viewer := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
	eventually(t, "the viewer's screencast", sequence("keep-alive", "stop", "viewer"))
	viewer.Close()
	eventually(t, "the keep-alive screencast after the last viewer left", sequence("keep-alive", "stop", "viewer", "stop", "keep-alive"))

	// SHOW stops it, and HIDE starts it again.
	showWindow(t, s)
	eventually(t, "the stop at SHOW", sequence("keep-alive", "stop", "viewer", "stop", "keep-alive", "stop"))
	hideWindow(t, s)
	eventually(t, "the keep-alive screencast after HIDE", sequence("keep-alive", "stop", "viewer", "stop", "keep-alive", "stop", "keep-alive"))

	// A popup's window is minimized and kept alive too.
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-keepalive"))
	eventually(t, "p2", func() bool { return len(s.Pages()) == 2 })
	p2 := pageOf(t, s, "p2")
	eventually(t, "the popup's keep-alive screencast", func() bool { return slices.Equal(screencastCalls(f.server, p2.sessionID), []string{"keep-alive"}) })
	assert.Equal(t, []map[string]any{minimized}, boundsCalls(f.server, windowOf(t, s, "p2")))
}

// A headless browser has no window: no keep-alive screencast, no guard, and
// the window action is refused.
func TestWindowHeadlessHasNoWindow(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-headless", "agent-tab")
	f.open(s)
	assert.False(t, s.State().GetWindowSupported())
	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW), ActionOptions{})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, msgNoWindow, refused.Message)
	// The page of a headless browser wants neither a keep-alive screencast
	// nor an input guard, although an agent controls, so no change of the
	// session starts either: the open's own calls are all there is.
	p1 := pageOf(t, s, "p1")
	s.mu.Lock()
	keepAlive, guard, claimed := s.keepAliveWantedLocked(p1), s.guardWantedLocked(p1), s.claimKeepAliveSyncLocked()
	s.mu.Unlock()
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
	assert.False(t, keepAlive, "no keep-alive screencast")
	assert.False(t, guard, "no input guard")
	assert.False(t, claimed, "no keep-alive sync")
	assert.Empty(t, f.server.callLog("Page.startScreencast", "Input.setIgnoreInputEvents", "Browser.setWindowBounds", "Browser.getWindowForTarget"))
	created := f.server.callLog("Target.createTarget")
	require.Len(t, created, 1)
	assert.NotContains(t, string(created[0].params), "newWindow")
}

func TestWindowActionIsTheUsersAlone(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-agent-show", "agent-tab")
	f.open(s)
	for _, op := range []leapmuxv1.BrowserWindowOperation{leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW, leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE} {
		_, err := s.Act(t.Context(), windowAgent, windowRequest(op), ActionOptions{})
		var forbidden *ForbiddenError
		require.ErrorAs(t, err, &forbidden, op.String())
		assert.Equal(t, "only the user can show the browser window", forbidden.Message)
	}
	assert.False(t, s.State().GetWindowShown())
	assert.Len(t, boundsCalls(f.server, windowOf(t, s, "p1")), 1, "only the minimize at the open")
	assert.Equal(t, []string{"window show: only the user can show the browser window", "window hide: only the user can show the browser window"}, activityVerbs(t, s))

	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_UNSPECIFIED), ActionOptions{})
	var argument *ArgumentError
	require.ErrorAs(t, err, &argument)
	_, err = s.Act(t.Context(), windowUser, &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{PageId: "p9"},
		Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW}},
	}, ActionOptions{})
	require.ErrorAs(t, err, &argument)
	assert.Equal(t, msgWindowActivePage, argument.Message)
	assert.False(t, s.State().GetWindowShown())

	// The active page, given by its id, shows.
	resp, err := s.Act(t.Context(), windowUser, &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{PageId: "p1"},
		Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW}},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())
	assert.True(t, s.State().GetWindowShown())
}

// The user shows the window while an agent controls: the controller stays,
// and the show does not wait for the agent's action in flight.
func TestWindowShowWhileAnAgentControls(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-watch-agent", "agent-tab")
	f.open(s)
	_ = s.actionMu.Lock(context.Background())
	unlocked := false
	defer func() {
		if !unlocked {
			s.actionMu.Unlock()
		}
	}()
	done := make(chan error, 1)
	go func() {
		_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW), ActionOptions{})
		done <- err
	}()
	require.NoError(t, testutil.Receive(t, done, "the show to run without waiting for the action lock"))
	unlocked = true
	s.actionMu.Unlock()
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
	assert.Contains(t, boundsCalls(f.server, windowOf(t, s, "p1")), map[string]any{"windowState": "normal"})
	assert.True(t, s.State().GetWindowShown())
}

// guardCalls lists the flags of each Input.setIgnoreInputEvents on one CDP
// session, in order.
func guardCalls(f *fakeCDPServer, sessionID string) []bool {
	var out []bool
	for _, c := range f.callLog("Input.setIgnoreInputEvents") {
		if c.sessionID != sessionID {
			continue
		}
		var p struct {
			Ignore bool `json:"ignore"`
		}
		_ = json.Unmarshal(c.params, &p)
		out = append(out, p.Ignore)
	}
	return out
}

func TestWindowGuardsEveryPageWhileAnAgentControls(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-guard", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	assert.Equal(t, []bool{true}, guardCalls(f.server, p1.sessionID), "the page that opened under AGENT ignores input when the open returns")
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-guard"))
	eventually(t, "p2", func() bool { return len(s.Pages()) == 2 })
	p2 := pageOf(t, s, "p2")
	eventually(t, "the popup to ignore input", func() bool { return slices.Equal(guardCalls(f.server, p2.sessionID), []bool{true}) })

	// The user's tab, under USER, has no guard.
	user := f.session("tab-guard-user", "")
	f.open(user)
	assert.Empty(t, guardCalls(f.server, pageOf(t, user, "p1").sessionID))
}

// dispatchCalls lists the guard calls and the input events of a session, as
// "lift", "set", or the event's type.
func dispatchCalls(f *fakeCDPServer, sessionID string, from int) []string {
	var out []string
	for _, c := range f.callLog()[from:] {
		if c.sessionID != sessionID {
			continue
		}
		switch c.method {
		case "Input.setIgnoreInputEvents":
			var p struct {
				Ignore bool `json:"ignore"`
			}
			_ = json.Unmarshal(c.params, &p)
			if p.Ignore {
				out = append(out, "set")
			} else {
				out = append(out, "lift")
			}
		case "Input.dispatchMouseEvent", "Input.dispatchKeyEvent":
			var p struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(c.params, &p)
			out = append(out, p.Type)
		case "Input.insertText":
			out = append(out, "insertText")
		}
	}
	return out
}

// openAppPage opens the fixture page and waits for it to load.
func openAppPage(t *testing.T, s *Session) {
	t.Helper()
	const appURL = "http://localhost:5173/settings"
	require.NoError(t, s.Navigate(t.Context(), "", appURL))
	eventually(t, "the page to load", func() bool {
		for _, page := range s.State().GetPages() {
			if page.GetUrl() == appURL && !page.GetLoading() {
				return true
			}
		}
		return false
	})
}

// answerPointHits makes the fake's hit test find one element of p's own
// document at every point.
func answerPointHits(server *fakeCDPServer, p *Page) {
	frame := string(p.mainFrame())
	server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 7, "frameId": frame}, nil
	})
	server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-7"}}, nil
	})
}

func pointClick(x, y float64) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: x, Y: y}}},
	}}}
}

func TestWindowAgentInputLiftsTheGuardForEachEvent(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	answerFillCalls(f.server)
	s := f.session("tab-lift", "agent-tab")
	f.open(s)
	openAppPage(t, s)
	p1 := pageOf(t, s, "p1")
	answerPointHits(f.server, p1)

	from := len(f.server.callLog())
	_, err := s.Act(t.Context(), windowAgent, pointClick(10, 20), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"lift", "mouseMoved", "set",
		"lift", "mousePressed", "mouseReleased", "set",
	}, dispatchCalls(f.server, p1.sessionID, from))

	from = len(f.server.callLog())
	_, err = s.Act(t.Context(), windowAgent, fillRequest(assignRef(t, s, "textbox", "Email", 7), "ada@example.com"), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"insertText"}, dispatchCalls(f.server, p1.sessionID, from), "Input.insertText applies while the flag is set")

	from = len(f.server.callLog())
	_, err = s.Act(t.Context(), windowAgent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter"}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"lift", "keyDown", "keyUp", "set"}, dispatchCalls(f.server, p1.sessionID, from))
	assert.True(t, IgnoresInputForTest(s))
}

// The user's own input, under USER, needs no lift: the page takes it.
func TestWindowUserInputNeedsNoLift(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-user-input", "")
	f.open(s)
	openAppPage(t, s)
	p1 := pageOf(t, s, "p1")
	from := len(f.server.callLog())
	_, err := s.Act(t.Context(), windowUser, pointClick(10, 20), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"mouseMoved", "mousePressed", "mouseReleased"}, dispatchCalls(f.server, p1.sessionID, from))
}

func TestWindowControlChangeMovesTheGuardBeforeItIsPublished(t *testing.T) {
	t.Parallel()
	var (
		mu        sync.Mutex
		published []leapmuxv1.BrowserController
		liftsSeen []int
		sessionOf func() *Session
		server    *fakeCDPServer
	)
	f := newWindowFixture(t, func(cfg *ManagerConfig) {
		cfg.OnSessionChange = func(string) {
			mu.Lock()
			defer mu.Unlock()
			if sessionOf == nil {
				return
			}
			s := sessionOf()
			lifts := 0
			for _, c := range server.callLog("Input.setIgnoreInputEvents") {
				if !strings.Contains(string(c.params), "true") {
					lifts++
				}
			}
			published = append(published, s.Controller())
			liftsSeen = append(liftsSeen, lifts)
		}
	})
	s := f.session("tab-control", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-control"))
	eventually(t, "p2", func() bool { return len(s.Pages()) == 2 })
	p2 := pageOf(t, s, "p2")
	showWindow(t, s)
	mu.Lock()
	sessionOf, server = func() *Session { return s }, f.server
	mu.Unlock()

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.Equal(t, []bool{true, false}, guardCalls(f.server, p1.sessionID))
	assert.Equal(t, []bool{true, false}, guardCalls(f.server, p2.sessionID))
	mu.Lock()
	first := slices.Index(published, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	require.GreaterOrEqual(t, first, 0, "the change was published")
	assert.Equal(t, 2, liftsSeen[first], "both pages took input before the change was published")
	mu.Unlock()

	// Hand back: the guard is set on every page again, and the window stays
	// shown.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Equal(t, []bool{true, false, true}, guardCalls(f.server, p1.sessionID))
	assert.Equal(t, []bool{true, false, true}, guardCalls(f.server, p2.sessionID))
	assert.True(t, s.State().GetWindowShown())
}

// logRecords captures the records of the default logger while the test runs.
type logRecords struct {
	slog.Handler
	mu      sync.Mutex
	records []slog.Record
}

func (h *logRecords) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r)
	h.mu.Unlock()
	return nil
}

func (h *logRecords) messages(level slog.Level) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, r := range h.records {
		if r.Level >= level {
			out = append(out, r.Message)
		}
	}
	return out
}

// The plan's check: when the flag cannot be set again after a dispatch, the
// window is hidden, so no shown window takes input while an agent drives, and
// an error is logged. slog's default logger is process state, so this test
// runs without t.Parallel.
func TestWindowHidesTheWindowWhenTheGuardCannotBeSetAgain(t *testing.T) {
	logs := &logRecords{Handler: slog.NewTextHandler(io.Discard, nil)}
	previous := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newWindowFixture(t)
	s := f.session("tab-guard-fails", "agent-tab")
	f.open(s)
	openAppPage(t, s)
	answerPointHits(f.server, pageOf(t, s, "p1"))
	showWindow(t, s)
	window := windowOf(t, s, "p1")
	shownAt := len(boundsCalls(f.server, window))
	var refuse sync.Mutex
	failing := true
	f.server.hook("Input.setIgnoreInputEvents", func(params json.RawMessage) (any, error) {
		refuse.Lock()
		defer refuse.Unlock()
		if failing && strings.Contains(string(params), "true") {
			return nil, errors.New("Internal error")
		}
		return nil, nil
	})

	_, err := s.Act(t.Context(), windowAgent, pointClick(10, 20), ActionOptions{})
	require.NoError(t, err, "the click itself ran")
	assert.False(t, s.State().GetWindowShown())
	assert.Contains(t, boundsCalls(f.server, window)[shownAt:], minimized)
	assert.Contains(t, logs.messages(slog.LevelError), "browser: set the input guard of a page again; hiding its window")
	assert.Zero(t, tabHolds(f.m, "tab-guard-fails"))

	before := len(boundsCalls(f.server, window))
	_, err = s.windowAction(t.Context(), "", leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW)
	require.ErrorIs(t, err, errGuardNotSet)
	assert.False(t, s.State().GetWindowShown())
	assert.NotContains(t, boundsCalls(f.server, window)[before:], map[string]any{"windowState": "normal"})

	refuse.Lock()
	failing = false
	refuse.Unlock()
	showWindow(t, s)
	assert.True(t, s.State().GetWindowShown())
}

// The plan's check: when the user closes the shown window of the last page,
// the session opens a hidden page at the stored URL.
func TestWindowClosedByTheUserReopensAHiddenPage(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	const stored = "http://localhost:5173/billing"
	s := f.storedSession("tab-window-closed", stored)
	f.open(s)
	showWindow(t, s)
	require.Equal(t, 1, tabHolds(f.m, "tab-window-closed"))
	p1 := pageOf(t, s, "p1")
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": string(p1.targetID)})
	eventually(t, "the reopened page", func() bool { return slices.Equal(pageIDs(s), []string{"p2"}) })
	state := s.State()
	assert.Equal(t, "The page's window was closed, so the tab opened it again.", state.GetStatusMessage())
	assert.False(t, state.GetWindowShown())
	assert.True(t, state.GetWindowSupported())
	assert.Equal(t, []map[string]any{minimized}, boundsCalls(f.server, windowOf(t, s, "p2")), "the reopened page's window is hidden")
	assert.Equal(t, []string{stored, stored}, navigatedURLs(f.server))
	assert.Zero(t, tabHolds(f.m, "tab-window-closed"), "the closed window holds the session no more")
}

// The shown window follows the active page, such as a page that an agent
// opened, and keeps its place.
func TestWindowFollowsTheActivePage(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-follow", "")
	f.open(s)
	showWindow(t, s)
	first := windowOf(t, s, "p1")
	f.server.setWindowBoundsAs(first, map[string]any{"left": float64(5), "top": float64(6), "width": float64(700), "height": float64(500)})
	_, err := s.Act(t.Context(), windowUser, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, ActionOptions{})
	require.NoError(t, err)
	second := windowOf(t, s, "p2")
	eventually(t, "the window to follow p2", func() bool {
		return slices.ContainsFunc(boundsCalls(f.server, second), func(b map[string]any) bool { return b["left"] == float64(5) })
	})
	assert.Equal(t, []map[string]any{minimized, {"windowState": "normal"}, {"left": float64(5), "top": float64(6), "width": float64(700), "height": float64(500)}}, boundsCalls(f.server, second))
	eventually(t, "p1's window to hide", func() bool {
		calls := boundsCalls(f.server, first)
		return len(calls) > 0 && maps.Equal(calls[len(calls)-1], minimized)
	})
	assert.True(t, s.State().GetWindowShown())
	assert.Equal(t, 1, tabHolds(f.m, "tab-follow"), "one hold for the one shown window")

	// Closing the shown page hides the window; nothing follows.
	_, err = s.Act(t.Context(), windowUser, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, PageId: "p2"}}}, ActionOptions{})
	require.NoError(t, err)
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-follow"))
}

// A suspension ends a shown window with the pages, and its hold.
func TestWindowSuspendEndsTheShownWindow(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-window-suspend", "")
	f.open(s)
	showWindow(t, s)
	require.Equal(t, 1, tabHolds(f.m, "tab-window-suspend"))
	f.m.SuspendSession("tab-window-suspend")
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-window-suspend"))
}

// A raw CDP client's input passes the page's input guard, as an agent's does,
// and the client cannot change the guard itself.
func TestWindowRawCDPInputPassesTheGuard(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s, url := openCDPSession(t, f, "tab-window-cdp")
	fakeContextTargets(f, s)
	p1 := pageOf(t, s, "p1")
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": string(p1.targetID), "flatten": true})
	require.Nil(t, attached.Error)
	var result struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &result))

	from := len(f.server.callLog())
	clicked := client.Call(result.SessionID, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": 1, "y": 1, "button": "left", "clickCount": 1})
	require.Nil(t, clicked.Error)
	var order []string
	for _, c := range f.server.callLog()[from:] {
		switch {
		case c.method == "Input.setIgnoreInputEvents" && c.sessionID == p1.sessionID:
			if strings.Contains(string(c.params), "true") {
				order = append(order, "set")
			} else {
				order = append(order, "lift")
			}
		case c.method == "Input.dispatchMouseEvent" && c.sessionID == result.SessionID:
			order = append(order, "dispatch")
		}
	}
	assert.Equal(t, []string{"lift", "dispatch", "set"}, order)

	refused := client.Call(result.SessionID, "Input.setIgnoreInputEvents", map[string]any{"ignore": false})
	require.NotNil(t, refused.Error)
	assert.Contains(t, refused.Error.Message, "on a page session")
}

// A page whose window the browser did not report cannot show: the session
// never minimized a window that it does not know, and the show says why.
func TestWindowShowOfAPageWithNoKnownWindowFails(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	f.server.hook("Browser.getWindowForTarget", func(json.RawMessage) (any, error) {
		return nil, errors.New("No web contents in the target")
	})
	s := f.session("tab-no-window", "")
	f.open(s)
	assert.Empty(t, f.server.callLog("Browser.setWindowBounds"), "no window was minimized")

	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW), ActionOptions{})
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)
	assert.Equal(t, "the browser did not report the window of the page", actionErr.Message)
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-no-window"))
	assert.Empty(t, f.server.callLog("Browser.setWindowBounds", "Target.activateTarget"))
}

// A show that the browser refuses shows nothing: the window stays hidden, and
// nothing holds the session for it.
func TestWindowShowThatTheBrowserRefusesShowsNothing(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-show-refused", "")
	f.open(s)
	f.server.hook("Browser.setWindowBounds", func(json.RawMessage) (any, error) {
		return nil, errors.New("Browser window not found")
	})
	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW), ActionOptions{})
	require.ErrorContains(t, err, "show the window")
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-show-refused"))
	assert.Empty(t, f.server.callLog("Target.activateTarget"), "the window was not brought to the front")
}

// A hide that the browser refuses keeps the window shown, and held, so the
// state never says that a window that the user sees is hidden.
func TestWindowHideThatTheBrowserRefusesKeepsTheWindowShown(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-hide-refused", "")
	f.open(s)
	showWindow(t, s)
	var mu sync.Mutex
	refuse := true
	f.server.hook("Browser.setWindowBounds", func(params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if refuse && strings.Contains(string(params), `"minimized"`) {
			return nil, errors.New("Browser window not found")
		}
		return f.server.defaultAnswer("Browser.setWindowBounds", params)
	})
	_, err := s.Act(t.Context(), windowUser, windowRequest(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE), ActionOptions{})
	require.ErrorContains(t, err, "hide the window")
	assert.True(t, s.State().GetWindowShown())
	assert.Equal(t, 1, tabHolds(f.m, "tab-hide-refused"), "the shown window still holds the session")

	mu.Lock()
	refuse = false
	mu.Unlock()
	hideWindow(t, s)
	assert.False(t, s.State().GetWindowShown())
	assert.Zero(t, tabHolds(f.m, "tab-hide-refused"))
}

// A window that the user minimized and then hid shows normal again at the
// place where the user put it, not minimized.
func TestWindowHideOfAMinimizedWindowShowsItNormalNextTime(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-minimized-hide", "")
	f.open(s)
	showWindow(t, s)
	window := windowOf(t, s, "p1")
	f.server.setWindowBoundsAs(window, map[string]any{"left": float64(40), "top": float64(50), "width": float64(900), "height": float64(700)})
	f.server.setWindowBoundsAs(window, map[string]any{"windowState": "minimized"})
	hideWindow(t, s)
	before := len(boundsCalls(f.server, window))
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}, {"left": float64(40), "top": float64(50), "width": float64(900), "height": float64(700)}}, boundsCalls(f.server, window)[before:])
}

// A window whose bounds the browser does not report at the hide shows
// centered again, as at its first show.
func TestWindowShowCentersAWindowWhoseBoundsTheBrowserDoesNotReport(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-unreported-bounds", "")
	f.open(s)
	showWindow(t, s)
	window := windowOf(t, s, "p1")
	f.server.hook("Browser.getWindowBounds", func(json.RawMessage) (any, error) {
		return nil, errors.New("Browser window not found")
	})
	f.server.setWindowBoundsAs(window, map[string]any{"left": float64(40), "top": float64(50)})
	hideWindow(t, s)
	assert.Equal(t, minimized, boundsCalls(f.server, window)[len(boundsCalls(f.server, window))-1], "the hide still minimizes")
	before := len(boundsCalls(f.server, window))
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}, {"left": float64(320), "top": float64(152), "width": float64(1280), "height": float64(800)}}, boundsCalls(f.server, window)[before:])
}

// The first show centers a 1280×800 window on the primary display's work
// area, smaller where the work area is, and leaves the window where the
// browser put it when the displays are unknown.
func TestWindowCenteredBounds(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-centered", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	screen := func(left, top, width, height int, primary bool) map[string]any {
		return map[string]any{
			"left": left, "top": top, "width": width, "height": height,
			"availLeft": left, "availTop": top, "availWidth": width, "availHeight": height,
			"isPrimary": primary, "id": fmt.Sprintf("%d-%d", left, top),
		}
	}
	bounds := func(left, top, width, height int64) *cdpbrowser.Bounds {
		return &cdpbrowser.Bounds{Left: &left, Top: &top, Width: width, Height: height, WindowState: cdpbrowser.WindowStateNormal}
	}
	for _, tc := range []struct {
		name    string
		screens []any
		err     error
		want    *cdpbrowser.Bounds
	}{
		{"the primary display, which is not the first", []any{screen(1920, 0, 1280, 1024, false), screen(0, 25, 1920, 1055, true)}, nil, bounds(320, 152, 1280, 800)},
		{"a work area smaller than the window", []any{screen(100, 30, 1024, 700, true)}, nil, bounds(100, 30, 1024, 700)},
		{"no display marked primary, which takes the first", []any{screen(1920, 0, 1600, 900, false), screen(0, 0, 800, 600, false)}, nil, bounds(2080, 50, 1280, 800)},
		{"a work area of no width", []any{screen(0, 0, 0, 1055, true)}, nil, nil},
		{"a work area of a negative height", []any{screen(0, 0, 1920, -1, true)}, nil, nil},
		{"no display", []any{}, nil, nil},
		{"a read that fails", nil, errors.New("Emulation is not available"), nil},
	} {
		f.server.hook("Emulation.getScreenInfos", func(json.RawMessage) (any, error) {
			if tc.err != nil {
				return nil, tc.err
			}
			return map[string]any{"screenInfos": tc.screens}, nil
		})
		assert.Equal(t, tc.want, p.centeredBounds(t.Context()), tc.name)
	}

	// With no display known, the first show only restores the window.
	window := windowOf(t, s, "p1")
	before := len(boundsCalls(f.server, window))
	showWindow(t, s)
	assert.Equal(t, []map[string]any{{"windowState": "normal"}}, boundsCalls(f.server, window)[before:])
	assert.True(t, s.State().GetWindowShown())
}

// A page that opens in the shown window, as a link's new tab there does,
// keeps that window: minimizing it would hide the window that the user looks
// at.
func TestWindowAPageThatOpensInTheShownWindowKeepsItShown(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-shared-window", "")
	f.open(s)
	showWindow(t, s)
	window := windowOf(t, s, "p1")
	p1 := pageOf(t, s, "p1")
	before := len(boundsCalls(f.server, window))
	f.server.hook("Browser.getWindowForTarget", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		if p.TargetID == "popup-shared" {
			return map[string]any{"windowId": window, "bounds": map[string]any{"left": 10, "top": 20, "width": 800, "height": 600, "windowState": "normal"}}, nil
		}
		return f.server.defaultAnswer("Browser.getWindowForTarget", params)
	})
	f.server.emit("", "Target.targetCreated", popupInfo(s, p1, "popup-shared"))
	eventually(t, "p2", func() bool { return len(s.Pages()) == 2 })
	assert.Equal(t, window, windowOf(t, s, "p2"), "the session learned the popup's window")
	assert.Empty(t, boundsCalls(f.server, window)[before:], "the shown window was not minimized")
	assert.True(t, s.State().GetWindowShown())
	assert.Equal(t, 1, tabHolds(f.m, "tab-shared-window"))
}

// A keep-alive screencast that the browser refuses to start is started again
// at the session's next change.
func TestWindowKeepAliveThatFailsToStartIsTriedAgain(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	var mu sync.Mutex
	refuse := true
	f.server.hook("Page.startScreencast", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if refuse {
			return nil, errors.New("Screencast is not available")
		}
		return nil, nil
	})
	s := f.session("tab-keepalive-retry", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	runs := func() (starts int, running bool) {
		s.mu.Lock()
		running = p1.keepAlive
		s.mu.Unlock()
		return len(screencastCalls(f.server, p1.sessionID)), running
	}
	var refused int
	eventually(t, "the refused start", func() bool {
		starts, running := runs()
		refused = starts
		return starts > 0 && !running
	})

	mu.Lock()
	refuse = false
	mu.Unlock()
	s.changed()
	eventually(t, "the start at the next change", func() bool {
		starts, running := runs()
		return starts > refused && running
	})
	for _, call := range screencastCalls(f.server, p1.sessionID) {
		assert.Equal(t, "keep-alive", call, "only starts: no stop of a screencast that never ran")
	}
}

// An agent's input fails when the browser does not lift the input guard
// first, rather than reach a page that drops it. The guard stays, and the
// user's own input lifts it once the browser takes the call.
func TestWindowAgentInputFailsWhenTheGuardCannotBeLifted(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-lift-refused", "agent-tab")
	f.open(s)
	openAppPage(t, s)
	p1 := pageOf(t, s, "p1")
	answerPointHits(f.server, p1)
	var mu sync.Mutex
	refuseLift := true
	f.server.hook("Input.setIgnoreInputEvents", func(params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if refuseLift && !strings.Contains(string(params), "true") {
			return nil, errors.New("Internal error")
		}
		return nil, nil
	})

	from := len(f.server.callLog())
	_, err := s.Act(t.Context(), windowAgent, pointClick(10, 20), ActionOptions{})
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)
	assert.Contains(t, actionErr.Message, "the browser did not take the input")
	assert.Equal(t, []string{"lift"}, dispatchCalls(f.server, p1.sessionID, from), "no event reached the page")
	assert.True(t, IgnoresInputForTest(s), "the guard still holds")

	// The user's take-over cannot lift the guard either.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.True(t, IgnoresInputForTest(s))

	mu.Lock()
	refuseLift = false
	mu.Unlock()
	from = len(f.server.callLog())
	_, err = s.Act(t.Context(), windowUser, pointClick(10, 20), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"lift", "mouseMoved", "mousePressed", "mouseReleased"}, dispatchCalls(f.server, p1.sessionID, from))
	assert.False(t, IgnoresInputForTest(s))
}

// Shows and hides that the user sends at once leave one consistent window: a
// shown window holds the session once, and a hidden one not at all.
func TestWindowConcurrentShowsAndHidesKeepOneHold(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-window-race", "")
	f.open(s)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		op := leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW
		if i%2 == 1 {
			op = leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE
		}
		wg.Go(func() {
			<-start
			_, err := s.Act(t.Context(), windowUser, windowRequest(op), ActionOptions{})
			assert.NoError(t, err, op.String())
		})
	}
	close(start)
	wg.Wait()
	if s.State().GetWindowShown() {
		assert.Equal(t, 1, tabHolds(f.m, "tab-window-race"), "a shown window holds the session once")
	} else {
		assert.Zero(t, tabHolds(f.m, "tab-window-race"), "a hidden window holds nothing")
	}
	hideWindow(t, s)
	assert.Zero(t, tabHolds(f.m, "tab-window-race"))
}

func TestShowWindowDoesNotMinimizePreviousWhenTargetDisappears(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-window-vanish", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	showWindow(t, s)

	// Open a second page in a different Chromium window.
	_, err := s.Act(t.Context(), windowUser, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Page{
			Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	p2 := pageOf(t, s, "p2")
	s.mu.Lock()
	p1.windowID = 101
	p2.windowID = 202
	s.shownPage = p1
	s.mu.Unlock()

	var minimized []int64
	var mu sync.Mutex
	f.server.hook("Browser.setWindowBounds", func(raw json.RawMessage) (any, error) {
		var p struct {
			WindowID int64 `json:"windowId"`
			Bounds   struct {
				WindowState string `json:"windowState"`
			} `json:"bounds"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.Bounds.WindowState == "minimized" {
			mu.Lock()
			minimized = append(minimized, p.WindowID)
			mu.Unlock()
		}
		return map[string]any{}, nil
	})
	// Simulate p2 disappearing right as Target.activateTarget runs.
	f.server.hook("Target.activateTarget", func(json.RawMessage) (any, error) {
		s.mu.Lock()
		delete(s.pages, p2.id)
		s.mu.Unlock()
		return map[string]any{}, nil
	})

	s.windowMu.Lock()
	err = s.showWindowLocked(t.Context(), p2)
	s.windowMu.Unlock()
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)

	mu.Lock()
	assert.NotContains(t, minimized, int64(101), "previous window must not be minimized when target page disappeared")
	mu.Unlock()
	s.mu.Lock()
	assert.Equal(t, p1, s.shownPage, "shownPage must stay on previous page")
	s.mu.Unlock()
}

func TestShowWindowWaitsForMomentaryAgentInputLift(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-show-wait-lift", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	var actionErr *ActionError
	assert.ErrorAs(t, errGuardNotSet, &actionErr, "errGuardNotSet must be a typed ActionError")

	// Hold an active agent input lift via withAgentInput.
	lifted, release := make(chan struct{}), make(chan struct{})
	inputDone := make(chan error, 1)
	go func() {
		inputDone <- p1.withAgentInput(t.Context(), func() error {
			close(lifted)
			<-release
			return nil
		})
	}()
	testutil.Receive(t, lifted, "agent input to lift guard")

	showDone := make(chan error, 1)
	go func() {
		_, err := s.windowAction(t.Context(), "", leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW)
		showDone <- err
	}()
	// Release the momentary agent input; showWindowLocked must wait and succeed.
	time.Sleep(15 * time.Millisecond)
	close(release)
	require.NoError(t, testutil.Receive(t, inputDone, "agent input to finish"))
	require.NoError(t, testutil.Receive(t, showDone, "window show to succeed after lift ends"))
	assert.True(t, s.State().GetWindowShown())
}

func TestHideNewWindowPublishesStateChangeWhenHidingSharedWindow(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-hidenew-notify", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	showWindow(t, s)
	winID := windowOf(t, s, "p1")

	p2 := newPage(s, p1.proc, 2, "popup-shared-win", "popup-shared-sess")
	defer p2.stop()
	f.server.hook("Browser.getWindowForTarget", func(json.RawMessage) (any, error) {
		return map[string]any{"windowId": winID}, nil
	})
	f.server.hook("Input.setIgnoreInputEvents", func(json.RawMessage) (any, error) {
		return nil, errors.New("guard failed")
	})

	changes, unsub := s.Subscribe()
	defer unsub()
	select {
	case <-changes:
	default:
	}

	s.hideNewWindow(t.Context(), p2)
	assert.False(t, s.State().GetWindowShown())
	select {
	case <-changes:
	default:
		t.Fatal("hideNewWindow did not notify subscribers after hiding shared window")
	}
}

func TestWithAgentInputRespectsCanceledContextBeforeLiftingGuard(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-canceled-lift", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	beforeCalls := f.server.called("Input.setIgnoreInputEvents")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := p1.withAgentInput(ctx, func() error {
		t.Fatal("dispatch must not run on canceled ctx")
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, beforeCalls, f.server.called("Input.setIgnoreInputEvents"), "must not lift guard when caller ctx is already canceled")
}

func TestWindowTypeTextHoistsInputGuardAcrossSequence(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s := f.session("tab-hoist-type", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	isIgnoring := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.ignoringInput
	}
	require.True(t, isIgnoring())

	before := f.server.called("Input.setIgnoreInputEvents")
	_, err := s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Type{
			Type: &leapmuxv1.BrowserTypeAction{Text: "abcdef"},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, f.server.called("Input.setIgnoreInputEvents")-before, "typing 6 characters without delay must lift and restore Input.setIgnoreInputEvents only once (2 calls)")
	assert.True(t, isIgnoring(), "input guard must be restored after typing")
}
