package browser

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// windowTestVariable, set to 1, runs the test against a real windowed
// browser. CI has no interactive desktop, so the test runs only where a person
// asks for it: it opens a window on the machine's display, minimized.
const windowTestVariable = "LEAPMUX_TEST_BROWSER_WINDOW"

const windowTestPage = `<!doctype html><title>LeapMux window test</title>
<button id=b style="position:absolute;left:20px;top:20px;width:200px;height:80px">Click</button>
<input id=i style="position:absolute;left:20px;top:140px;width:200px;height:30px">
<script>window.clicks = 0; document.getElementById('b').addEventListener('click', () => { window.clicks++ })</script>`

// The plan's check against a real windowed Chromium: the input guard drops a
// click that goes past it, an agent's click and typing through the session
// apply while it guards the window, the user's control lifts it, and SHOW and
// HIDE move the window. A real click in the window cannot be synthesized
// without moving the user's pointer, so a person checks that by hand (Item
// 60); a CDP click past the guard stands for it here.
func TestWindowGuardsARealWindow(t *testing.T) {
	if os.Getenv(windowTestVariable) != "1" {
		t.Skipf("set %s=1 to run the browser with a window on this machine's display", windowTestVariable)
	}
	if runtime.GOOS != "darwin" {
		t.Skip("the window mode is verified on macOS only")
	}
	h := newHarness(t, func(cfg *ManagerConfig) { cfg.Window = true })
	srv := servePages(t, map[string]string{"/": windowTestPage})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	s, err := h.manager.Session(ctx, SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-window", URL: srv.URL + "/", OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	require.True(t, s.State().GetWindowSupported())
	agent := Actor{AgentTabID: "agent-tab"}
	user := Actor{User: true}

	windowState := func() string {
		t.Helper()
		state, err := WindowStateForTest(ctx, s)
		require.NoError(t, err)
		return state
	}
	clicks := func(actor Actor) string {
		t.Helper()
		resp, err := s.Act(ctx, actor, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "window.clicks"}}}, ActionOptions{})
		require.NoError(t, err)
		return resp.GetEvalJson()
	}
	act := func(actor Actor, req *leapmuxv1.ActOnBrowserRequest) {
		t.Helper()
		_, err := s.Act(ctx, actor, req, ActionOptions{})
		require.NoError(t, err)
	}
	button := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#b"}}

	assert.Equal(t, "minimized", windowState(), "the page's window opens hidden")
	assert.True(t, IgnoresInputForTest(s), "the page ignores input while an agent controls")

	// A click past the guard: Chromium drops it.
	require.NoError(t, ClickForTest(ctx, s, 120, 60))
	assert.Equal(t, "0", clicks(agent))

	// The agent's click and typing through the session apply.
	act(agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: button}}})
	assert.Equal(t, "1", clicks(agent))
	act(agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#i"}}, Text: "abc",
	}}})
	resp, err := s.Act(ctx, agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "document.getElementById('i').value"}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, `"abc"`, resp.GetEvalJson())
	assert.True(t, IgnoresInputForTest(s), "the guard holds again after the agent's input")

	// SHOW and HIDE, while the agent controls.
	act(user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW}}})
	assert.Equal(t, "normal", windowState())
	assert.True(t, s.State().GetWindowShown())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
	require.NoError(t, ClickForTest(ctx, s, 120, 60))
	assert.Equal(t, "1", clicks(agent), "a shown window still ignores input that goes past the guard")

	// Take control: the page takes input. Hand back: it ignores it again,
	// and the window stays shown.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	assert.False(t, IgnoresInputForTest(s))
	require.NoError(t, ClickForTest(ctx, s, 120, 60))
	assert.Equal(t, "2", clicks(user))
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	require.NoError(t, ClickForTest(ctx, s, 120, 60))
	assert.Equal(t, "2", clicks(agent))
	assert.Equal(t, "normal", windowState())

	act(user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE}}})
	assert.Equal(t, "minimized", windowState())
	assert.False(t, s.State().GetWindowShown())

	// The window's page closes, as when the user closes the window: the
	// session opens a hidden page at the stored URL.
	require.NoError(t, CloseTargetForTest(ctx, s, "p1"))
	waitState(t, s, "the reopened page", func(state *leapmuxv1.BrowserState) bool {
		return state.GetActivePageId() == "p2" && state.GetStatus() == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	})
	assert.Equal(t, "The page's window was closed, so the tab opened it again.", s.State().GetStatusMessage())
	assert.Equal(t, srv.URL+"/", activePage(s.State()).GetUrl())
	assert.Equal(t, "minimized", windowState())
	assert.True(t, IgnoresInputForTest(s))
}

func TestWindowPresentsTheFirstStaticFrame(t *testing.T) {
	if os.Getenv(windowTestVariable) != "1" || runtime.GOOS != "darwin" {
		t.Skip("a minimized Chromium window on macOS requires the window test option")
	}
	h := newHarness(t, func(cfg *ManagerConfig) { cfg.Window = true })
	srv := servePages(t, map[string]string{"/": windowTestPage})
	s := h.open("tab-window-first-frame", srv.URL+"/")
	require.True(t, s.State().GetWindowSupported())
	SyncWindowKeepAliveForTest(s)
	v := s.Watch(ViewSize{Width: 985, Height: 700, DPR: 2})
	defer v.Close()
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	next := func(wait context.Context) *leapmuxv1.BrowserMediaFrame {
		t.Helper()
		select {
		case frame := <-v.Frames():
			require.NotNil(t, frame)
			size, err := jpeg.DecodeConfig(bytes.NewReader(frameData(frame)))
			require.NoError(t, err)
			require.Greater(t, size.Width, 16, "the viewer gets a full-size frame")
			v.Ack(FrameSeq(frame))
			return frame
		case <-wait.Done():
			t.Fatal("the minimized static page produced no frame")
			return nil
		}
	}
	firstFrame, cancelFirstFrame := context.WithTimeout(ctx, 10*time.Second)
	defer cancelFirstFrame()
	first := next(firstFrame)
	cancelFirstFrame()
	_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{
		Eval: &leapmuxv1.BrowserEvalAction{Expression: "document.body.style.backgroundColor = 'rgb(235, 220, 193)'"},
	}}, ActionOptions{})
	require.NoError(t, err)
	for {
		if frame := next(ctx); !bytes.Equal(frameData(frame), frameData(first)) {
			assert.Greater(t, FrameSeq(frame), FrameSeq(first))
			break
		}
	}
}

func TestScreenshotOfAWindowedPageWithAScrollbarIsNotShifted(t *testing.T) {
	if os.Getenv(windowTestVariable) != "1" || runtime.GOOS != "darwin" {
		t.Skip("a minimized Chromium window on macOS requires the window test option")
	}
	requireScreenshotsFitTheScrollbar(t, newHarness(t, func(cfg *ManagerConfig) { cfg.Window = true }))
}
