package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"sync"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// The window mode (Design → Reach and fidelity → Open in window). On a Worker
// that runs on the user's machine and has a display, the browser runs without
// --headless, and each page has a window of its own, minimized from its
// start. The user shows the window of the active page (SHOW) to watch an
// agent work, and hides it again (HIDE). The screencast of the pane goes on
// either way.
//
//   - Hiding is minimizing, on every OS: macOS ignores a move off screen, X11
//     window managers clamp one, and Wayland gives a window no position.
//   - Windows, X11, and Wayland run a minimized page that no viewer watches at
//     about one animation frame per second. A keep-alive screencast, which
//     captures one frame in 60 at 16×16 pixels, keeps such a page at full
//     speed (Probe results → Window).
//   - While an agent controls, every page ignores input
//     (Input.setIgnoreInputEvents), so the user's clicks and keys in a shown
//     window never reach a page that an agent drives. The flag also drops the
//     agent's own Input.dispatchMouseEvent and Input.dispatchKeyEvent, so
//     withAgentInput lifts it for each of them.
//   - A shown window holds the session, so the idle stop never closes it.

// windowVerifiedOS lists the operating systems, by GOOS, on which a person
// checked the window mode on a real desktop (Item 51): a minimized window
// keeps its frame rate with the keep-alive screencast, a shown window takes
// input, and the input guard drops a real click and real typing. On any other
// OS, the browser runs headless. Add an OS here once its checks pass.
var windowVerifiedOS = map[string]bool{
	"darwin": true,
}

// windowModeVerified reports whether a person verified the window mode on
// goos.
func windowModeVerified(goos string) bool { return windowVerifiedOS[goos] }

// windowState holds the session's native-window tracking and serialization
// mutexes. shownPage, windowHold, windowFollow, and keepAliveSync are guarded
// by Session.mu; windowMu serializes window operations and guardMu serializes
// per-page input guard updates.
type windowState struct {
	windowMu      sync.Mutex
	guardMu       sync.Mutex
	shownPage     *Page
	windowHold    func()
	windowFollow  bool
	keepAliveSync bool
}

// windowPlatform is what the window mode depends on: the OS, its environment,
// and whether a person verified the window mode on that OS.
type windowPlatform struct {
	goos     string
	getenv   func(string) string
	verified bool
}

// hostWindowPlatform is this machine's platform.
func hostWindowPlatform() windowPlatform {
	return windowPlatform{goos: runtime.GOOS, getenv: os.Getenv, verified: windowModeVerified(runtime.GOOS)}
}

// osName is the name of an OS for a person.
func osName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return goos
	}
}

// decideWindow decides whether the browser starts with windows. wanted is the
// Worker's setting. It returns the --ozone-platform value of a windowed
// browser on Linux, and, when wanted is true and the browser still runs
// headless, the reason.
//
// macOS and Windows always have a display. On Linux and the other Unix
// systems, DISPLAY or WAYLAND_DISPLAY states one, and the browser uses the
// session's own display server: native Wayland when WAYLAND_DISPLAY is set,
// else X11.
func decideWindow(wanted bool, p windowPlatform) (on bool, ozonePlatform, reason string) {
	if !wanted {
		return false, "", ""
	}
	if !p.verified {
		return false, "", fmt.Sprintf("the browser window is not verified on %s yet", osName(p.goos))
	}
	switch p.goos {
	case "darwin", "windows":
		return true, "", ""
	}
	switch {
	case p.getenv("WAYLAND_DISPLAY") != "":
		return true, "wayland", ""
	case p.getenv("DISPLAY") != "":
		return true, "x11", ""
	default:
		return false, "", "this machine has no display: DISPLAY and WAYLAND_DISPLAY are unset"
	}
}

// windowMode is whether a Worker's browsers start with windows. It starts as
// decideWindow decides, and turns off for good when a windowed start fails
// and a headless one works.
type windowMode struct {
	mu            sync.Mutex
	on            bool
	ozonePlatform string
}

// newWindowMode decides the window mode, and logs once why the browser runs
// headless although the setting wanted windows.
func newWindowMode(wanted bool, p windowPlatform) *windowMode {
	on, ozonePlatform, reason := decideWindow(wanted, p)
	if reason != "" {
		slog.Info("browser: the browser runs without windows", "reason", reason)
	}
	return &windowMode{on: on, ozonePlatform: ozonePlatform}
}

// enabled reports whether the next start of a browser is windowed.
func (w *windowMode) enabled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.on
}

// startFunc starts one browser process, windowed or headless.
type startFunc func(windowed bool, ozonePlatform string) (*browserProcess, error)

// start starts a browser, windowed while the mode is on. The environment can
// claim a display that does not work: a DISPLAY that outlived its SSH
// forwarding, a WAYLAND_DISPLAY that outlived the GUI session, or a Mac that
// a person reached over SSH with no GUI session. So when a windowed browser
// exits before its first CDP answer, start starts it again headless.
//
//   - When the headless browser answers, the display was the cause: the mode
//     turns off until the Worker restarts, and the windowed start's error is
//     logged once.
//   - When the headless start fails too, the cause is not the display, such
//     as a sandbox that cannot run: start returns the headless start's error,
//     and the mode stays on for the next start.
func (w *windowMode) start(start startFunc) (*browserProcess, error) {
	w.mu.Lock()
	on, ozonePlatform := w.on, w.ozonePlatform
	w.mu.Unlock()
	if !on {
		return start(false, "")
	}
	proc, err := start(true, ozonePlatform)
	if err == nil || !errors.Is(err, errExitedBeforeAnswer) {
		return proc, err
	}
	headless, headlessErr := start(false, "")
	if headlessErr != nil {
		return nil, headlessErr
	}
	w.mu.Lock()
	if w.on {
		w.on = false
		slog.Warn("browser: the browser could not open a window, so it runs without windows until the Worker restarts", "error", err)
	}
	w.mu.Unlock()
	return headless, nil
}

// ---- The session's windows ---------------------------------------------------

const (
	// windowWidth and windowHeight are the size of a window that the user
	// shows for the first time, centered on the primary display.
	windowWidth  = 1280
	windowHeight = 800
	// msgNoWindow is the refusal of a window action on a Worker whose browser
	// runs without windows.
	msgNoWindow = "this Worker's browser runs without windows; see --browser-window in the Worker's browser options"
	// msgWindowActivePage is the refusal of a window action that states a
	// page other than the active one.
	msgWindowActivePage = "the window shows the active page; select the page first"
)

// windowSupportedLocked reports whether the session can show its active page
// in a window: its browser runs with windows, or, while the session is not
// open, the next browser start does. The caller holds mu.
func (s *Session) windowSupportedLocked() bool {
	if s.proc != nil {
		return s.proc.windowed
	}
	return s.m.window.enabled()
}

// windowAction runs a user's window action: SHOW shows the window of the
// active page, and HIDE hides the shown window. pageID, when set, must be the
// active page: the shown window follows the active page (followActivePage).
func (s *Session) windowAction(ctx context.Context, pageID string, op leapmuxv1.BrowserWindowOperation) (*leapmuxv1.ActOnBrowserResponse, error) {
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, err
	}
	p, err := s.page("")
	if err != nil {
		return nil, err
	}
	if pageID != "" && pageID != p.id {
		return nil, &ArgumentError{Message: msgWindowActivePage}
	}
	if !p.proc.windowed {
		return nil, &RefusedError{Message: msgNoWindow}
	}
	s.windowMu.Lock()
	switch op {
	case leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW:
		err = s.showWindowLocked(ctx, p)
	case leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE:
		err = s.hideWindowLocked(ctx)
	default:
		err = &ArgumentError{Message: "the window operation is missing: show or hide"}
	}
	s.windowMu.Unlock()
	if err != nil {
		return nil, err
	}
	s.changed()
	return &leapmuxv1.ActOnBrowserResponse{Target: s.targetInfo(p)}, nil
}

// setWindowBounds changes a window's bounds or state.
func setWindowBounds(ctx context.Context, proc *browserProcess, windowID cdpbrowser.WindowID, bounds *cdpbrowser.Bounds) error {
	return proc.conn.Call(ctx, "", cdpbrowser.CommandSetWindowBounds, &cdpbrowser.SetWindowBoundsParams{WindowID: windowID, Bounds: bounds}, nil)
}

// showWindowLocked shows p's window, the active page's. Its bounds come from
// the first available source:
//   - the bounds that the window had when it was last hidden
//   - the bounds of the window that p replaces, so the window stays in place
//     when it follows a new active page
//   - 1280×800 centered on the primary display
//
// The window that p replaces is hidden, and the shown window holds the
// session. The caller holds windowMu.
func (s *Session) showWindowLocked(ctx context.Context, p *Page) error {
	s.mu.Lock()
	previous := s.shownPage
	windowID := p.windowID
	bounds := p.windowBounds
	pages := s.windowGuardPagesLocked()
	s.mu.Unlock()
	if windowID == 0 {
		return &ActionError{Message: "the browser did not report the window of the page"}
	}

	// A Chromium window can contain several tabs. Guard every page that
	// could take input in it before restoring or following the window.
	for _, page := range pages {
		for {
			s.mu.Lock()
			sameWindow := page.proc == p.proc && page.windowID == windowID
			lifted := sameWindow && !page.stopped &&
				s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT &&
				page.inputLifts > 0
			var wait <-chan struct{}
			if lifted {
				if page.inputLiftsDone == nil {
					page.inputLiftsDone = make(chan struct{})
				}
				wait = page.inputLiftsDone
			}
			s.mu.Unlock()
			if !sameWindow {
				break
			}
			if !lifted {
				if err := s.applyPageGuard(ctx, page); err != nil {
					if previous != nil && previous.windowID == windowID {
						_ = s.hideWindowLocked(ctx)
					}
					return err
				}
				break
			}
			select {
			case <-wait:
			case <-ctx.Done():
				if previous != nil && previous.windowID == windowID {
					_ = s.hideWindowLocked(ctx)
				}
				return ctx.Err()
			}
		}
	}
	switch {
	case previous == p:
		// The window is shown already, where the user put it: the show
		// only restores it, in case the user minimized it, and brings it to
		// the front.
		bounds = nil
	case bounds == nil && previous != nil:
		bounds = previous.currentBounds(ctx)
	}
	if bounds == nil && previous != p {
		bounds = p.centeredBounds(ctx)
	}
	// A minimized window takes no bounds: it is restored first. A state
	// other than normal takes no position or size either.
	if err := setWindowBounds(ctx, p.proc, windowID, &cdpbrowser.Bounds{WindowState: cdpbrowser.WindowStateNormal}); err != nil {
		return fmt.Errorf("show the window: %w", err)
	}
	if bounds != nil {
		next := &cdpbrowser.Bounds{Left: bounds.Left, Top: bounds.Top, Width: bounds.Width, Height: bounds.Height}
		if bounds.WindowState != "" && bounds.WindowState != cdpbrowser.WindowStateNormal {
			next = &cdpbrowser.Bounds{WindowState: bounds.WindowState}
		}
		if err := setWindowBounds(ctx, p.proc, windowID, next); err != nil {
			slog.Debug("browser: restore the bounds of a window", "tab_id", s.tabID, "error", err)
		}
	}
	if err := p.proc.conn.Call(ctx, "", target.CommandActivateTarget, &target.ActivateTargetParams{TargetID: p.targetID}, nil); err != nil {
		slog.Debug("browser: bring a window to the front", "tab_id", s.tabID, "error", err)
	}
	s.mu.Lock()
	if s.readyPageLocked(p.id) != p {
		// The page went away during the show; its window went with it.
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("the page %s went away", p.id)}
	}
	s.shownPage = p
	held := s.windowHold != nil
	s.mu.Unlock()
	if previous != nil && previous != p && previous.windowID != windowID {
		if err := s.minimizeWindow(ctx, previous); err != nil {
			slog.Debug("browser: hide the window of the page before", "tab_id", s.tabID, "error", err)
		}
	}
	if !held {
		s.holdShownWindow()
	}
	return nil
}

// holdShownWindow takes the hold of a shown window, outside mu: Manager.Hold
// takes the manager's lock.
func (s *Session) holdShownWindow() {
	release := s.m.Hold(s.tabID)
	s.mu.Lock()
	if s.shownPage == nil || s.windowHold != nil {
		// The window was hidden, or held, in the meantime.
		s.mu.Unlock()
		release()
		return
	}
	s.windowHold = release
	s.mu.Unlock()
}

// hideWindowLocked hides the shown window, if any: it keeps the window's
// bounds for the next show, minimizes the window, and ends the window's hold.
// The keep-alive screencast then starts on the page when no viewer watches
// it. The caller holds windowMu.
func (s *Session) hideWindowLocked(ctx context.Context) error {
	s.mu.Lock()
	shown := s.shownPage
	s.mu.Unlock()
	if shown == nil {
		return nil
	}
	if err := s.minimizeWindow(ctx, shown); err != nil {
		return fmt.Errorf("hide the window: %w", err)
	}
	s.mu.Lock()
	release := func() {}
	if s.shownPage == shown {
		release = s.forgetShownLocked(shown)
	}
	s.mu.Unlock()
	release()
	return nil
}

// minimizeWindow keeps the bounds of p's window, then minimizes it.
func (s *Session) minimizeWindow(ctx context.Context, p *Page) error {
	if bounds := p.currentBounds(ctx); bounds != nil {
		s.mu.Lock()
		p.windowBounds = bounds
		s.mu.Unlock()
	}
	s.mu.Lock()
	windowID := p.windowID
	s.mu.Unlock()
	return setWindowBounds(ctx, p.proc, windowID, &cdpbrowser.Bounds{WindowState: cdpbrowser.WindowStateMinimized})
}

// currentBounds reads the bounds of p's window: for a minimized window, the
// bounds that it gets back when it is restored. It is nil when the read fails.
func (p *Page) currentBounds(ctx context.Context) *cdpbrowser.Bounds {
	p.s.mu.Lock()
	windowID := p.windowID
	p.s.mu.Unlock()
	if windowID == 0 {
		return nil
	}
	var got cdpbrowser.GetWindowBoundsResult
	if err := p.proc.conn.Call(ctx, "", cdpbrowser.CommandGetWindowBounds, &cdpbrowser.GetWindowBoundsParams{WindowID: windowID}, &got); err != nil || got.Bounds == nil {
		return nil
	}
	bounds := *got.Bounds
	if bounds.WindowState == cdpbrowser.WindowStateMinimized {
		bounds.WindowState = cdpbrowser.WindowStateNormal
	}
	return &bounds
}

// centeredBounds are the bounds of a 1280×800 window centered on the primary
// display's work area, smaller when the work area is; nil when the browser
// does not report its displays, which leaves the window where the browser
// put it.
func (p *Page) centeredBounds(ctx context.Context) *cdpbrowser.Bounds {
	var screens emulation.GetScreenInfosResult
	if err := p.callDirect(ctx, emulation.CommandGetScreenInfos, nil, &screens); err != nil {
		slog.Debug("browser: read the displays", "error", err)
		return nil
	}
	var screen *emulation.ScreenInfo
	for _, info := range screens.ScreenInfos {
		if info != nil && (screen == nil || info.IsPrimary) {
			screen = info
		}
	}
	if screen == nil || screen.AvailWidth <= 0 || screen.AvailHeight <= 0 {
		return nil
	}
	width, height := min(int64(windowWidth), screen.AvailWidth), min(int64(windowHeight), screen.AvailHeight)
	left := screen.AvailLeft + (screen.AvailWidth-width)/2
	top := screen.AvailTop + (screen.AvailHeight-height)/2
	return &cdpbrowser.Bounds{Left: &left, Top: &top, Width: width, Height: height, WindowState: cdpbrowser.WindowStateNormal}
}

// forgetShownLocked marks the window of p hidden when it is the shown one, as
// when its page went away or the user hid it, and returns the end of the
// window's hold, which the caller runs after it releases mu: the hold takes
// the manager's lock. The caller holds mu.
func (s *Session) forgetShownLocked(p *Page) func() {
	if s.shownPage == nil || s.shownPage != p {
		return func() {}
	}
	s.shownPage = nil
	release := s.windowHold
	s.windowHold = nil
	if release == nil {
		return func() {}
	}
	return release
}

// claimWindowFollowLocked reports whether the shown window must move to a new
// active page, and claims the move, so that one goroutine runs it
// (followActivePage). The caller holds mu.
func (s *Session) claimWindowFollowLocked() bool {
	active := s.readyPageLocked(s.active)
	if s.windowFollow || s.shownPage == nil || active == nil || active == s.shownPage {
		return false
	}
	s.windowFollow = true
	return true
}

// followActivePage moves the shown window to the active page, so the window
// shows the page that the pane shows, such as a page that an agent opened.
func (s *Session) followActivePage() {
	s.windowMu.Lock()
	defer s.windowMu.Unlock()
	s.mu.Lock()
	s.windowFollow = false
	shown, active := s.shownPage, s.readyPageLocked(s.active)
	s.mu.Unlock()
	if shown == nil || active == nil || shown == active {
		return
	}
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if err := s.showWindowLocked(ctx, active); err != nil {
		slog.Debug("browser: move the shown window to the active page", "tab_id", s.tabID, "error", err)
	}
	s.changed()
}

// hideNewWindow learns the window of a page that opened in a windowed browser
// and minimizes it. A page that opened in the shown window, as a link's new
// tab there does, stays: minimizing its window would hide the window that the
// user looks at. A failure leaves a page whose window the session cannot
// show.
func (s *Session) hideNewWindow(ctx context.Context, p *Page) {
	var found cdpbrowser.GetWindowForTargetResult
	if err := p.proc.conn.Call(ctx, "", cdpbrowser.CommandGetWindowForTarget, &cdpbrowser.GetWindowForTargetParams{TargetID: p.targetID}, &found); err != nil {
		slog.Debug("browser: find the window of a page", "tab_id", s.tabID, "error", err)
		return
	}
	s.windowMu.Lock()
	s.mu.Lock()
	p.windowID = found.WindowID
	shared := s.shownPage != nil && s.shownPage.windowID == found.WindowID
	s.mu.Unlock()
	if shared {
		hid := false
		if err := s.applyPageGuard(ctx, p); errors.Is(err, errGuardNotSet) {
			if hideErr := s.hideWindowLocked(ctx); hideErr != nil {
				slog.Error("browser: hide the window of a page that takes input", "tab_id", s.tabID, "page_id", p.id, "error", hideErr)
			} else {
				hid = true
			}
		}
		s.windowMu.Unlock()
		if hid {
			s.changed()
		}
		return
	}
	if err := setWindowBounds(ctx, p.proc, found.WindowID, &cdpbrowser.Bounds{WindowState: cdpbrowser.WindowStateMinimized}); err != nil {
		slog.Debug("browser: hide the window of a new page", "tab_id", s.tabID, "error", err)
	}
	s.windowMu.Unlock()
}

// ---- The keep-alive screencast ------------------------------------------------

// keepAliveParams are the keep-alive screencast: one frame in 60, at 16×16
// pixels, which the session acknowledges and drops. It keeps a minimized
// page at full speed (Probe results → Window).
var keepAliveParams = &cdppage.StartScreencastParams{
	Format:        cdppage.StartScreencastFormatJpeg,
	Quality:       ptrconv.Ptr(int64(10)),
	MaxWidth:      16,
	MaxHeight:     16,
	EveryNthFrame: 60,
}

// keepAliveWantedLocked reports whether p needs the keep-alive screencast: it
// runs in a windowed browser, its window is minimized, and no viewer's
// screencast runs on it. The caller holds mu.
func (s *Session) keepAliveWantedLocked(p *Page) bool {
	return p.proc.windowed && !p.stopped && !p.preparing && s.cast.page != p && s.shownPage != p
}

// claimKeepAliveSyncLocked reports whether a page's keep-alive screencast
// must start or stop, and claims the sync, so that one goroutine runs it
// (updateKeepAlive). The caller holds mu.
func (s *Session) claimKeepAliveSyncLocked() bool {
	if s.keepAliveSync {
		return false
	}
	for _, p := range s.pages {
		if s.keepAliveWantedLocked(p) != p.keepAlive {
			s.keepAliveSync = true
			return true
		}
	}
	return false
}

// updateKeepAlive starts and stops the pages' keep-alive screencasts. castMu
// serializes it with the viewers' screencast, so a page never has two.
func (s *Session) updateKeepAlive() {
	s.castMu.Lock()
	defer s.castMu.Unlock()
	s.applyKeepAliveLocked()
}

// applyKeepAliveLocked makes each page's keep-alive screencast match
// keepAliveWantedLocked. A start that fails is tried again at the next
// change. The caller holds castMu.
func (s *Session) applyKeepAliveLocked() {
	s.mu.Lock()
	s.keepAliveSync = false
	var start, stop []*Page
	for _, p := range s.pages {
		want := s.keepAliveWantedLocked(p)
		switch {
		case want && !p.keepAlive:
			start = append(start, p)
		case !want && p.keepAlive:
			stop = append(stop, p)
		}
		p.keepAlive = want
	}
	s.mu.Unlock()
	if len(start) == 0 && len(stop) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	// The calls go past the dialog race of Page.call: the browser runs a
	// screencast while a JavaScript dialog is open.
	for _, p := range stop {
		if err := p.callDirect(ctx, cdppage.CommandStopScreencast, nil, nil); err != nil && !errors.Is(err, cdpconn.ErrClosed) {
			slog.Debug("browser: stop a keep-alive screencast", "tab_id", s.tabID, "page_id", p.id, "error", err)
		}
	}
	for _, p := range start {
		if err := p.callDirect(ctx, cdppage.CommandStartScreencast, keepAliveParams, nil); err != nil {
			slog.Debug("browser: start a keep-alive screencast", "tab_id", s.tabID, "page_id", p.id, "error", err)
			s.mu.Lock()
			p.keepAlive = false
			s.mu.Unlock()
		}
	}
}

// ---- The input guard -----------------------------------------------------------

// guardWantedLocked reports whether p must ignore input now: it runs in a
// windowed browser and is either still preparing or controlled by an agent
// that is between inputs. The caller holds mu.
func (s *Session) guardWantedLocked(p *Page) bool {
	if !p.proc.windowed || p.stopped {
		return false
	}
	if p.preparing {
		return true
	}
	return p.inputLifts == 0 && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
}

// windowGuardPagesLocked includes initializing popups because a Chromium
// window can contain a ready page and a popup that is still setting up.
func (s *Session) windowGuardPagesLocked() []*Page {
	return s.allPagesSortedLocked()
}

// errGuardNotSet is the cause of a guard that the session could not set
// again on a page.
var errGuardNotSet = &ActionError{Message: "the page's input guard could not be set"}

// syncInputGuard sets or lifts Input.setIgnoreInputEvents on every page of
// the session to match guardWantedLocked. A page whose flag could not be set
// again has its window hidden, so no shown window takes input while an agent
// drives (Item 52).
func (s *Session) syncInputGuard() {
	s.mu.Lock()
	pages := s.windowGuardPagesLocked()
	s.mu.Unlock()
	for _, p := range pages {
		_ = s.syncPageGuard(p)
	}
}

// syncPageGuard sets or lifts the flag on one page to match
// guardWantedLocked, and returns the error of a call that failed. guardMu
// serializes the decision with its call, so two syncs never send opposite
// calls out of order. A set that fails hides the page's shown window.
func (s *Session) syncPageGuard(p *Page) error {
	return s.syncPageGuardContext(s.m.ctx, p)
}

func (s *Session) syncPageGuardContext(parent context.Context, p *Page) error {
	ctx, cancel := context.WithTimeout(parent, pageCallTimeout)
	defer cancel()
	err := s.applyPageGuard(ctx, p)
	if errors.Is(err, errGuardNotSet) {
		s.hideWindowOf(p)
	}
	return err
}

// applyPageGuard sets or lifts the flag without changing window visibility.
// A caller that holds windowMu handles the hide itself when a set fails.
func (s *Session) applyPageGuard(ctx context.Context, p *Page) error {
	s.guardMu.Lock()
	defer s.guardMu.Unlock()
	s.mu.Lock()
	want, have, stopped := s.guardWantedLocked(p), p.ignoringInput, p.stopped
	s.mu.Unlock()
	if stopped || want == have {
		return nil
	}
	// Past the dialog race of Page.call: the browser takes the flag while a
	// JavaScript dialog is open.
	err := p.callDirect(ctx, input.CommandSetIgnoreInputEvents, &input.SetIgnoreInputEventsParams{Ignore: want}, nil)
	if err == nil {
		s.mu.Lock()
		p.ignoringInput = want
		s.mu.Unlock()
		return nil
	}
	if p.isStopped() {
		return nil
	}
	if !want {
		slog.Warn("browser: lift the input guard of a page", "tab_id", s.tabID, "page_id", p.id, "error", err)
		return fmt.Errorf("lift the input guard of the page: %w", err)
	}
	slog.Error("browser: set the input guard of a page again; hiding its window", "tab_id", s.tabID, "page_id", p.id, "error", err)
	return fmt.Errorf("%w: %w", errGuardNotSet, err)
}

// isStopped reports whether the page's event loop ended: the page left the
// session.
func (p *Page) isStopped() bool {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.stopped
}

// hideWindowOf hides p's window when it is the shown one.
func (s *Session) hideWindowOf(p *Page) {
	s.windowMu.Lock()
	defer s.windowMu.Unlock()
	s.mu.Lock()
	shown := s.shownPage != nil && s.shownPage.proc == p.proc && s.shownPage.windowID == p.windowID
	s.mu.Unlock()
	if !shown {
		return
	}
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if err := s.hideWindowLocked(ctx); err != nil {
		slog.Error("browser: hide the window of a page that takes input", "tab_id", s.tabID, "page_id", p.id, "error", err)
	}
	s.changed()
}

// withAgentInput runs dispatch, which sends one input event to p, with p's
// input guard lifted: Chromium drops an Input.dispatchMouseEvent or an
// Input.dispatchKeyEvent while the flag is set, the agent's own included. It
// lifts the flag, dispatches, and sets the flag again, in that order on the
// page's session; input that the user gives a shown window during the lift
// reaches the page. Input.insertText needs no lift. Outside the window mode,
// and while the user controls, the page has no flag to lift.
func (p *Page) withAgentInput(ctx context.Context, dispatch func() error) error {
	if !p.proc.windowed {
		return dispatch()
	}
	release, err := p.beginAgentInput(ctx)
	if err != nil {
		return err
	}
	defer release()
	return dispatch()
}

// beginAgentInput lifts p's input guard for one agent or raw CDP input command
// and returns an idempotent release function that restores the guard once the
// command finishes. Outside window mode it returns a no-op release function.
func (p *Page) beginAgentInput(ctx context.Context) (func(), error) {
	if !p.proc.windowed {
		return func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := p.s
	s.mu.Lock()
	p.inputLifts++
	s.mu.Unlock()
	release := sync.OnceFunc(func() {
		s.mu.Lock()
		p.endInputLiftLocked()
		s.mu.Unlock()
		_ = s.syncPageGuard(p)
	})
	if err := s.syncPageGuardContext(ctx, p); err != nil {
		release()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &ActionError{Message: fmt.Sprintf("the browser did not take the input: %v", err)}
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (p *Page) endInputLiftLocked() {
	p.inputLifts--
	if p.inputLifts == 0 && p.inputLiftsDone != nil {
		close(p.inputLiftsDone)
		p.inputLiftsDone = nil
	}
}

// guardedInputMethods are the Input methods that send the page an input
// event, which Chromium drops while the page ignores input. A raw CDP
// client's call of one goes past the page's input guard (cdpproxy.go).
// Input.insertText applies while the flag is set, so it needs no lift.
var guardedInputMethods = map[string]bool{
	input.CommandDispatchKeyEvent:           true,
	input.CommandDispatchMouseEvent:         true,
	input.CommandDispatchTouchEvent:         true,
	input.CommandDispatchDragEvent:          true,
	input.CommandEmulateTouchFromMouseEvent: true,
	input.CommandImeSetComposition:          true,
	input.CommandSynthesizePinchGesture:     true,
	input.CommandSynthesizeScrollGesture:    true,
	input.CommandSynthesizeTapGesture:       true,
}

// pageByTargetOrChild is the session's page whose target or attached child
// target is targetID, or nil.
func (s *Session) pageByTargetOrChild(targetID target.ID) *Page {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageByTargetOrChildLocked(targetID)
}
