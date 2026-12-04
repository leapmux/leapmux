package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/quartz"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// MaxPages caps the pages of one session.
	MaxPages = 16
	// defaultViewportWidth and defaultViewportHeight are a session's page
	// size until a user or an agent changes it.
	defaultViewportWidth  = 1280
	defaultViewportHeight = 800
	// withheldAfterHandBack is how long after a hand-back to agents the
	// network ring still withholds a request from them: a sign-in that a
	// script sends right after the user hands back stays the user's.
	withheldAfterHandBack = 10 * time.Second
	// UserCaller is the read-cursor key of the user; an agent's key is its
	// tab id.
	UserCaller = "user"
)

// errSessionClosed is the error of a call on a session whose tab closed.
var errSessionClosed = &NotFoundError{Message: "the browser tab is closed"}

// msgNoPage is the refusal of a call on the active page of a session that has
// no page: its last page went away, and the reopen did not open another one
// (reopenLastPage).
const msgNoPage = "the browser tab has no page; open one with `leapmux browser page new`"

// Session is one BROWSER tab: one Chromium browser context with its pages.
type Session struct {
	m     *Manager
	tabID string

	// actionMu serializes every action and every picker change of the
	// session. Each action checks the controller under it, so an agent action
	// never runs under USER. A control change does not take it: taking control
	// cancels the agent's action in flight, which holds it. A read and an
	// approval's wait do not take it either.
	actionMu sync.Mutex

	mu                     sync.Mutex
	status                 leapmuxv1.BrowserSessionStatus
	statusMessage          string
	closed                 bool
	key                    SessionKey
	url                    string
	controller             leapmuxv1.BrowserController
	handBackAt             time.Time
	navigatedSinceHandBack bool
	viewport               *leapmuxv1.BrowserViewport

	// proc runs the session while it is open; contextID is its browser
	// context, empty for a profile's session, which uses the default context
	// of its own process, profile.
	proc      *browserProcess
	contextID cdp.BrowserContextID
	profile   *profileProcess
	proxy     *EgressProxy
	// route carries the proxy's connections through the network Worker of a
	// routed session; nil for a session that dials from this Worker.
	// routeStatus is the status message that the route stated while it could
	// not open again (route.go). statusRouteError is the route error whose
	// text a status message took, so the state names its network Worker while
	// that text is still the message. Guarded by mu.
	route            *sessionRoute
	routeStatus      string
	statusRouteError *RouteError
	pages            map[string]*Page
	active           string
	nextPage         int
	opening          chan struct{}

	subscribers map[chan struct{}]struct{}

	// refs maps the session's refs to nodes; it has its own lock.
	refs *RefTable

	// popup is the <select> popup that the user opened; nil when none is.
	popup *popup

	// The picker: whether it runs and on which page, whether it took control
	// from the agents, and the session whose frame holds the highlight.
	// Guarded by mu.
	pickerActive      bool
	pickerTookControl bool
	pickerPage        *Page
	highlighted       string
	// picks are the session's last picks, with a read cursor per caller;
	// pickSubscribers receive each new one. Guarded by mu.
	picks           *ring[*leapmuxv1.BrowserPick]
	pickSubscribers map[chan *leapmuxv1.BrowserPick]struct{}
	nextPick        int
	// sources indexes the working directory for a pick's source; sourceMaps
	// caches the decoded source maps until a navigation.
	sources    *sourceIndex
	sourceMaps *sourceMaps

	// activity is the session's activity log (activity.go). Guarded by mu.
	activity *ring[*leapmuxv1.BrowserActivityEntry]

	// recording is the recording in progress, nil when none runs
	// (recording.go), and recordingStatus is the status message of the last
	// recording that stopped by itself. The recorder changes both under its
	// own lock and mu, so either lock reads them.
	recording       *recording
	recordingStatus string

	// downloads are the session's downloads, oldest first, nextDownload
	// numbers a download that has no file name, and downloadsSeq counts the
	// changes of the downloads, which the state publishes (downloads.go).
	// Guarded by mu.
	downloads    []*download
	nextDownload int
	downloadsSeq uint64

	// inputs keeps the order of each viewer's input batches; inputMu guards
	// it.
	inputMu sync.Mutex
	inputs  map[string]*viewerInput

	// agentCancel ends the context of the agent action in flight; taking
	// control calls it with errUserTookControl. Guarded by mu.
	agentCancel context.CancelCauseFunc

	// trust holds the approvals that wait and the origins that the user
	// allowed (trust.go); handoff is the agent's open hand-off request, nil
	// when none is open, and announcedHandoff is the same request once
	// OnHandoff announced it, so only its end is reported (handoff.go).
	// Guarded by mu.
	trust            trustState
	handoff          *leapmuxv1.BrowserHandoff
	announcedHandoff *leapmuxv1.BrowserHandoff

	// viewers watch the screencast; cast is what Chromium streams, and
	// castTimer debounces its restart. Guarded by mu; castMu serializes the
	// updates of the screencast.
	viewers       map[*Viewer]struct{}
	cast          screencast
	castScheduled bool
	castTimer     *quartz.Timer
	castMu        sync.Mutex

	// rawCDPAllowed is whether the user allows raw CDP for the tab, and cdp
	// is the tab's raw CDP endpoint, nil while none runs (cdpproxy.go).
	// Guarded by mu.
	rawCDPAllowed bool
	cdp           *cdpEndpoint

	// The window mode (window.go). shownPage is the page whose window is
	// shown, nil while every window of the session is hidden, and windowHold
	// is the hold that the shown window keeps on the session. windowFollow is
	// true while a move of the shown window to a new active page is pending,
	// and keepAliveSync while a sync of the keep-alive screencasts is. Guarded
	// by mu. windowMu serializes the window operations, and guardMu the
	// changes of the pages' input guard.
	shownPage     *Page
	windowHold    func()
	windowFollow  bool
	keepAliveSync bool
	windowMu      sync.Mutex
	guardMu       sync.Mutex

	// The reopen of a session whose last page went away (reopenLastPage).
	// reopened is the page that the last reopen opened, until it loads; a
	// reopened page that goes away before it loads is not opened again.
	// reopenStatus is the status message that the reopen set, which the next
	// page leaves. Guarded by mu.
	reopened     *Page
	reopenStatus string
}

func newSession(m *Manager, key SessionKey) *Session {
	status := leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
	if key.Restored {
		status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	}
	controller := leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	if key.OwnerTabID != "" {
		controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	}
	url := key.URL
	if url == "" {
		url = AboutBlank
	}
	return &Session{
		m:           m,
		tabID:       key.TabID,
		key:         key,
		url:         url,
		status:      status,
		controller:  controller,
		viewport:    &leapmuxv1.BrowserViewport{Width: defaultViewportWidth, Height: defaultViewportHeight, DeviceScaleFactor: 1},
		pages:       map[string]*Page{},
		subscribers: map[chan struct{}]struct{}{},
		refs:        NewRefTable(),

		picks:           newRing[*leapmuxv1.BrowserPick](maxPicks),
		pickSubscribers: map[chan *leapmuxv1.BrowserPick]struct{}{},
		sourceMaps:      newSourceMaps(),
		activity:        newRing[*leapmuxv1.BrowserActivityEntry](maxActivityEntries),
	}
}

// TabID is the session's tab.
func (s *Session) TabID() string { return s.tabID }

// UserID is the user who owns the session's tab.
func (s *Session) UserID() userid.UserID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.UserID
}

// Owner is the agent or terminal tab that opened the tab; empty for the
// user's tab.
func (s *Session) Owner() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.OwnerTabID
}

// BoundAgent is the agent bound to the tab; empty when none is.
func (s *Session) BoundAgent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.BoundAgentID
}

// SetBoundAgent records a binding that the service already wrote to the
// tab's payload row, the binding's one source.
func (s *Session) SetBoundAgent(agentID string) {
	s.mu.Lock()
	s.key.BoundAgentID = agentID
	s.mu.Unlock()
	s.changed()
}

// URL is the URL that the session reopens at: the last committed main-frame
// URL of its active page, or the payload's URL before any commit.
func (s *Session) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.url
}

// Controller is the session's controller.
func (s *Session) Controller() leapmuxv1.BrowserController {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.controller
}

// Subscribe returns a channel that receives a signal after each state change,
// and a function that ends the subscription. A signal coalesces with the ones
// before it, so a slow reader sees the newest state, not every change.
func (s *Session) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subscribers, ch)
		s.mu.Unlock()
	}
}

// changed notifies the subscribers and the manager's callback, and moves
// the screencast when the active page changed. In the window mode, it also
// moves a shown window to a new active page, and starts or stops the
// keep-alive screencasts that the pages' windows need (window.go). The caller
// holds no lock of the session.
func (s *Session) changed() {
	s.mu.Lock()
	for ch := range s.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	moved := s.castWantedLocked() && s.cast.page != s.pages[s.active]
	follow := s.claimWindowFollowLocked()
	syncKeepAlive := s.claimKeepAliveSyncLocked()
	s.mu.Unlock()
	if moved {
		s.scheduleScreencast()
	}
	if follow {
		go s.followActivePage()
	}
	if syncKeepAlive {
		go s.updateKeepAlive()
	}
	if fn := s.m.cfg.OnSessionChange; fn != nil {
		fn(s.tabID)
	}
}

// State is the live state of the tab.
func (s *Session) State() *leapmuxv1.BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := &leapmuxv1.BrowserState{
		TabId:         s.tabID,
		Status:        s.status,
		StatusMessage: s.statusMessage,
		ActivePageId:  s.active,
		Controller:    s.controller,
		Viewport:      cloneViewport(s.viewport),
	}
	for _, p := range s.sortedPagesLocked() {
		state.Pages = append(state.Pages, p.infoLocked())
	}
	if active := s.pages[s.active]; active != nil {
		if active.dialog != nil {
			state.Dialog = cloneDialog(active.dialog)
		}
		if active.chooser != nil {
			state.FileChooser = active.chooser.state()
		}
	}
	state.PickerActive = s.pickerActive
	if s.popup != nil && s.popup.page.id == s.active {
		state.SelectPopup = proto.Clone(s.popup.state).(*leapmuxv1.BrowserSelectPopup)
	}
	state.ActivitySeq = s.activity.lastSeq()
	state.DownloadsSeq = s.downloadsSeq
	if e := s.statusRouteError; e != nil && s.statusMessage != "" && s.statusMessage == e.Error() {
		state.UnreachableNetworkWorkerId = e.NetworkWorkerID
	}
	if s.recording != nil {
		state.RecordingId = s.recording.id
	}
	state.Approvals = s.trust.approvalsLocked()
	state.Handoff = cloneHandoff(s.handoff)
	state.RawCdpAllowed = s.rawCDPAllowed
	state.WindowSupported = s.windowSupportedLocked()
	state.WindowShown = s.shownPage != nil
	return state
}

func cloneViewport(v *leapmuxv1.BrowserViewport) *leapmuxv1.BrowserViewport {
	if v == nil {
		return nil
	}
	return &leapmuxv1.BrowserViewport{Width: v.GetWidth(), Height: v.GetHeight(), DeviceScaleFactor: v.GetDeviceScaleFactor()}
}

func cloneDialog(d *leapmuxv1.BrowserDialog) *leapmuxv1.BrowserDialog {
	return &leapmuxv1.BrowserDialog{Kind: d.GetKind(), Message: d.GetMessage(), DefaultPrompt: d.GetDefaultPrompt()}
}

// Pages are the session's pages in the order of their ids.
func (s *Session) Pages() []*leapmuxv1.BrowserPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*leapmuxv1.BrowserPage
	for _, p := range s.sortedPagesLocked() {
		out = append(out, p.infoLocked())
	}
	return out
}

// ActivePageID is the page that the session shows and that a command with no
// page acts on.
func (s *Session) ActivePageID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

func (s *Session) sortedPagesLocked() []*Page {
	out := make([]*Page, 0, len(s.pages))
	for _, p := range s.pages {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].number < out[j].number })
	return out
}

// page returns a page by id, or the active page for an empty id.
func (s *Session) page(pageID string) (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pageID == "" {
		pageID = s.active
	}
	p := s.pages[pageID]
	if p == nil {
		if pageID == "" {
			return nil, &NotFoundError{Message: msgNoPage}
		}
		return nil, &NotFoundError{Message: fmt.Sprintf("the browser tab has no page %s", pageID)}
	}
	return p, nil
}

// NotFoundError is a page, a ref, or another object of a session that does
// not exist.
type NotFoundError struct{ Message string }

func (e *NotFoundError) Error() string { return e.Message }

// withheldLocked reports whether a request that the page sends now stays the
// user's: the user controls, or handed back less than 10 s ago and no
// main-frame navigation committed since.
func (s *Session) withheldLocked() bool {
	if s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return true
	}
	if s.handBackAt.IsZero() || s.navigatedSinceHandBack {
		return false
	}
	return s.m.clock.Since(s.handBackAt) < withheldAfterHandBack
}

// EnsureOpen makes the session ready: it starts the browser when none runs,
// opens the session's browser context through its own egress proxy, and opens
// the first page at the stored URL. A profile's session starts its profile's
// own browser instead, whose browser-wide proxy is the session's. Concurrent
// calls share one open, and a call waits for the reopen of a last page that
// went away (reopenLastPage).
func (s *Session) EnsureOpen(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return errSessionClosed
		}
		// The opening comes first: a reopen holds it while the session is
		// open and has no page.
		if s.opening != nil {
			opening := s.opening
			s.mu.Unlock()
			select {
			case <-opening:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if s.proc != nil {
			s.mu.Unlock()
			return nil
		}
		opening := make(chan struct{})
		s.opening = opening
		s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
		s.mu.Unlock()
		s.changed()
		err := s.open(ctx)
		s.mu.Lock()
		s.opening = nil
		close(opening)
		if err != nil && !s.closed {
			s.status = sessionStatusOf(err)
			s.statusMessage = err.Error()
			s.statusRouteError = nil
			var routeErr *RouteError
			if errors.As(err, &routeErr) {
				s.statusRouteError = routeErr
			}
		}
		s.mu.Unlock()
		s.changed()
		return err
	}
}

// open runs the steps of EnsureOpen. When a step fails, or the session
// closed while a step ran, it undoes the steps before it, so a failed open
// leaves no route, listener, browser process of a profile, browser context,
// or page.
//
// A routed session opens its route first, before it starts the browser: a
// network Worker that is offline fails the open without a browser start. Its
// proxy then dials through the route instead of the Worker's own dialer.
func (s *Session) open(ctx context.Context) (err error) {
	route, err := s.openRoute(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && route != nil {
			route.close()
		}
	}()
	s.mu.Lock()
	profileName := s.key.Profile
	s.mu.Unlock()
	var proc *browserProcess
	if profileName == "" {
		if proc, err = s.m.process(ctx); err != nil {
			return err
		}
	}
	dial := s.m.cfg.Dialer.Dial
	if route != nil {
		dial = route.Dial
	}
	proxy := NewEgressProxy(dial)
	var profile *profileProcess
	var contextID cdp.BrowserContextID
	var first *Page
	defer func() {
		if err == nil {
			return
		}
		if first != nil {
			first.stop()
		}
		if contextID != "" {
			disposeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = proc.conn.Call(disposeCtx, "", target.CommandDisposeBrowserContext, &target.DisposeBrowserContextParams{BrowserContextID: contextID}, nil)
			cancel()
		}
		if profile != nil {
			s.m.stopProfile(profile, closeGrace)
		}
		_ = proxy.Close()
	}()
	proxyURL, err := proxy.Listen()
	if err != nil {
		return err
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	if profileName != "" {
		// The profile's process takes the session's proxy as its
		// browser-wide proxy, and the session uses its default context.
		if profile, err = s.m.startProfile(s, proxyURL); err != nil {
			return err
		}
		proc = profile.proc
	} else {
		disposeOnDetach := true
		var created target.CreateBrowserContextResult
		if err := proc.conn.Call(ctx, "", target.CommandCreateBrowserContext, &target.CreateBrowserContextParams{
			DisposeOnDetach: &disposeOnDetach,
			ProxyServer:     proxyURL,
			// <-loopback> sends localhost and *.localhost through the proxy
			// too; without it Chromium connects to them directly (Probe
			// results → Launch).
			ProxyBypassList: "<-loopback>",
		}, &created); err != nil {
			return fmt.Errorf("open the tab's browser context: %w", err)
		}
		contextID = created.BrowserContextID
	}
	if err := s.checkOpen(); err != nil {
		return err
	}
	if err := s.setDownloadBehavior(ctx, proc, contextID); err != nil {
		return err
	}
	first, err = s.createPage(ctx, proc, contextID, s.URL())
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errSessionClosed
	}
	s.proc = proc
	s.contextID = contextID
	s.profile = profile
	s.proxy = proxy
	s.route = route
	s.routeStatus = ""
	s.pages = map[string]*Page{first.id: first}
	s.active = first.id
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	s.statusMessage = ""
	s.mu.Unlock()
	// Before the open returns, so no agent input reaches the first page of a
	// windowed browser before its input guard holds (window.go).
	s.syncInputGuard()
	return nil
}

// checkOpen fails when the session closed, so an open that a close overtook
// stops at its next step.
func (s *Session) checkOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errSessionClosed
	}
	return nil
}

// createPage opens a page in the session's context at url and attaches to it.
func (s *Session) createPage(ctx context.Context, proc *browserProcess, contextID cdp.BrowserContextID, url string) (*Page, error) {
	if url == "" {
		url = AboutBlank
	}
	if err := URLAllowed(url); err != nil {
		return nil, err
	}
	params := &target.CreateTargetParams{URL: AboutBlank, BrowserContextID: contextID}
	if proc.windowed {
		// Each page gets a window of its own, which opens minimized and
		// without the focus where the browser supports it; attachPage
		// minimizes it in any case (window.go).
		params.NewWindow = ptr(true)
		params.WindowState = target.WindowStateMinimized
		params.Focus = ptr(false)
	}
	var created target.CreateTargetResult
	if err := proc.conn.Call(ctx, "", target.CommandCreateTarget, params, &created); err != nil {
		return nil, fmt.Errorf("open a page: %w", err)
	}
	p, err := s.attachPage(ctx, proc, created.TargetID)
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = proc.conn.Call(closeCtx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: created.TargetID}, nil)
		cancel()
		return nil, err
	}
	if url != AboutBlank {
		// The page starts at about:blank. The open waits until the main frame
		// commits url, so the first action after the open acts on url's page:
		// a trust check would otherwise read about:blank, which no agent may
		// write to without an approval. It waits for the commit only, not for
		// the load, so a slow page does not hold the session in STARTING.
		if err := p.navigateAndWait(ctx, url, ""); err != nil {
			slog.Debug("browser: the stored URL did not load", "tab_id", s.tabID, "error", err)
		}
	}
	return p, nil
}

// attachPage attaches to a page target, enables what the session reads from
// it, and starts its event loop. The page gets the next page id.
func (s *Session) attachPage(ctx context.Context, proc *browserProcess, targetID target.ID) (*Page, error) {
	var attached target.AttachToTargetResult
	if err := proc.conn.Call(ctx, "", target.CommandAttachToTarget, &target.AttachToTargetParams{TargetID: targetID, Flatten: ptr(true)}, &attached); err != nil {
		return nil, fmt.Errorf("attach to a page: %w", err)
	}
	s.mu.Lock()
	s.nextPage++
	number := s.nextPage
	viewport := cloneViewport(s.viewport)
	s.mu.Unlock()
	p := newPage(s, proc, number, targetID, string(attached.SessionID))
	if err := p.start(ctx, viewport); err != nil {
		p.stop()
		return nil, err
	}
	if proc.windowed {
		s.hideNewWindow(ctx, p)
	}
	return p, nil
}

// ptr returns a pointer to v, for the optional fields of cdproto's params.
func ptr[T any](v T) *T { return &v }

// pageID formats a page number.
func pageID(number int) string { return "p" + strconv.Itoa(number) }

// suspend closes the session's browser context and pages and keeps the
// session, which reopens at its stored URL on its next use. message, when not
// empty, becomes the state's status message.
func (s *Session) suspend(message string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	held := s.detachLocked()
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	s.statusMessage = message
	// The raw CDP clients' pages are gone; the endpoint stays, and a client
	// that connects again finds the reopened pages.
	disconnectCDP := s.disconnectCDPClientsLocked(cdpReasonBrowserStopped)
	s.mu.Unlock()
	disconnectCDP()
	held.release()
	s.changed()
}

// close ends the session for good: an open in flight fails at its next step,
// and the browser context, the pages, the proxy, and the raw CDP endpoint go
// away.
func (s *Session) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	held := s.detachLocked()
	s.trust.withdrawAllLocked(errSessionClosed)
	handoffEnded := s.endHandoffLocked()
	closeCDP := s.detachCDPLocked(cdpReasonTabClosed)
	s.mu.Unlock()
	if handoffEnded {
		s.reportHandoffEnded()
	}
	closeCDP()
	s.closeViewers()
	held.release()
	s.changed()
}

// openResources are what an open session holds and its suspension or close
// releases.
type openResources struct {
	m         *Manager
	pages     []*Page
	proc      *browserProcess
	contextID cdp.BrowserContextID
	profile   *profileProcess
	proxy     *EgressProxy
	route     *sessionRoute
	// windowHold is the hold of a shown window; nil when none was shown.
	windowHold func()
}

// detachLocked takes the session's open resources away from it. Its
// downloads in progress end with its browser context, and its shown window
// with its pages.
func (s *Session) detachLocked() openResources {
	held := openResources{m: s.m, pages: s.sortedPagesLocked(), proc: s.proc, contextID: s.contextID, profile: s.profile, proxy: s.proxy, route: s.route, windowHold: s.windowHold}
	s.popup = nil
	s.dropUnfinishedDownloadsLocked()
	s.pages = map[string]*Page{}
	s.active = ""
	s.proc = nil
	s.contextID = ""
	s.profile = nil
	s.proxy = nil
	s.route = nil
	s.shownPage = nil
	s.windowHold = nil
	s.reopened = nil
	if s.routeStatus != "" && s.statusMessage == s.routeStatus {
		s.statusMessage = ""
	}
	s.routeStatus = ""
	s.clearReopenStatusLocked()
	return held
}

// release stops the pages, disposes the browser context or stops the
// profile's process, and closes the proxy and then the route, so no
// connection outlives the session's open. A profile's process stops with
// Browser.close, so it commits its cookies before the proxy goes. The hold
// of a shown window ends last.
func (h openResources) release() {
	if h.windowHold != nil {
		defer h.windowHold()
	}
	for _, p := range h.pages {
		p.stop()
	}
	if h.profile != nil {
		h.m.stopProfile(h.profile, closeGrace)
	}
	if h.proc != nil && h.contextID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := h.proc.conn.Call(ctx, "", target.CommandDisposeBrowserContext, &target.DisposeBrowserContextParams{BrowserContextID: h.contextID}, nil); err != nil && !errors.Is(err, cdpconn.ErrClosed) {
			slog.Debug("browser: dispose a browser context", "error", err)
		}
		cancel()
	}
	if h.proxy != nil {
		_ = h.proxy.Close()
	}
	if h.route != nil {
		h.route.close()
	}
}

// Proxy is the session's egress proxy while the session is open.
func (s *Session) Proxy() *EgressProxy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proxy
}

// onTargetCreated adopts a page that a page of this session opened
// (window.open, a link with target=_blank) when the session has room; beyond
// MaxPages it closes the target and logs an error to the opener's console.
func (s *Session) onTargetCreated(info *target.Info) {
	if info.Type != "page" || (info.OpenerID == "" && info.OpenerFrameID == "") {
		return
	}
	s.mu.Lock()
	proc := s.proc
	full := len(s.pages) >= MaxPages
	var opener *Page
	for _, p := range s.pages {
		if p.targetID == info.OpenerID {
			opener = p
		}
	}
	s.mu.Unlock()
	if proc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.m.ctx, 30*time.Second)
	defer cancel()
	if full {
		_ = proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: info.TargetID}, nil)
		if opener != nil {
			opener.logError(fmt.Sprintf("LeapMux closed a page that this page opened: a browser tab holds at most %d pages", MaxPages))
		}
		return
	}
	p, err := s.attachPage(ctx, proc, info.TargetID)
	if err != nil {
		slog.Debug("browser: adopt a popup", "tab_id", s.tabID, "error", err)
		return
	}
	s.mu.Lock()
	if s.closed || s.proc != proc {
		s.mu.Unlock()
		p.stop()
		return
	}
	s.pages[p.id] = p
	s.mu.Unlock()
	s.syncInputGuard()
	// The popup's title and URL may have changed while it attached, before
	// the session listed it: read them now that a change finds the page.
	go p.refreshTitle()
	s.changed()
}

// pageEnd is why a page's target ended.
type pageEnd int

const (
	// pageClosed is a target that Chromium destroyed: a script or a raw CDP
	// client closed the page, or the user closed its window.
	pageClosed pageEnd = iota
	// pageCrashed is a target whose renderer crashed.
	pageCrashed
)

// endText states why a page of a browser went away, as a status message
// starts: in a windowed browser, a page closes with its window.
func (e pageEnd) endText(windowed bool) string {
	switch {
	case e == pageCrashed:
		return "The page crashed"
	case windowed:
		return "The page's window was closed"
	default:
		return "The page was closed"
	}
}

// onTargetDestroyed forgets a page whose target ended. A crashed target stays
// in the browser, so the session closes it. A shown window that ends is
// hidden. When the page was the last one of an open session, the session
// opens it again (reopenLastPage).
func (s *Session) onTargetDestroyed(targetID target.ID, end pageEnd) {
	s.mu.Lock()
	var gone *Page
	for id, p := range s.pages {
		if p.targetID == targetID {
			gone = p
			delete(s.pages, id)
			if s.active == id {
				s.active = ""
				if next := s.sortedPagesLocked(); len(next) > 0 {
					s.active = next[0].id
				}
			}
		}
	}
	if gone == nil {
		s.mu.Unlock()
		return
	}
	releaseHold := s.forgetShownLocked(gone)
	reopen := s.planReopenLocked(gone, end)
	s.mu.Unlock()
	gone.stop()
	releaseHold()
	if end == pageCrashed {
		go s.closeCrashedTarget(gone)
	}
	if reopen != nil {
		go s.reopenLastPage(reopen)
	}
	s.changed()
}

// closeCrashedTarget closes the target of a page whose renderer crashed: the
// target stays in the browser after the crash, with a window in a windowed
// browser.
func (s *Session) closeCrashedTarget(p *Page) {
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if err := p.proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: p.targetID}, nil); err != nil && !errors.Is(err, cdpconn.ErrClosed) {
		slog.Debug("browser: close a crashed page", "tab_id", s.tabID, "error", err)
	}
}

// reopenPlan is the reopen of a session's last page: the browser and the
// context that the session ran in when the page went away, the URL to open,
// why the page went away, and the opening that holds EnsureOpen meanwhile.
type reopenPlan struct {
	proc      *browserProcess
	contextID cdp.BrowserContextID
	url       string
	reason    string
	opening   chan struct{}
}

// planReopenLocked decides what follows the end of the page gone. Only the
// last page of an open session is opened again. The reopen runs once: when a
// page that a reopen opened goes away before it loads, the session stays
// without a page, and its status message says so. It returns nil when nothing
// is opened again. The caller holds mu.
func (s *Session) planReopenLocked(gone *Page, end pageEnd) *reopenPlan {
	if len(s.pages) > 0 || s.closed || s.proc == nil || s.opening != nil {
		return nil
	}
	reason := end.endText(gone.proc.windowed)
	if s.reopened == gone {
		s.reopened = nil
		s.statusMessage = reason + " again before it loaded, so the tab did not open it again. Open a page from the Pages menu, or with `leapmux browser page new`."
		s.reopenStatus = s.statusMessage
		return nil
	}
	plan := &reopenPlan{proc: s.proc, contextID: s.contextID, url: s.url, reason: reason, opening: make(chan struct{})}
	s.opening = plan.opening
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
	return plan
}

// reopenLastPage opens a page at the stored URL for a session whose last page
// went away, so the tab keeps a page to show and to act on. EnsureOpen waits
// for it. In a windowed browser, the page opens with its window hidden. A
// suspension or a close of the session during the reopen wins: the page that
// the reopen opened then goes away with the browser context.
func (s *Session) reopenLastPage(plan *reopenPlan) {
	ctx, cancel := context.WithTimeout(s.m.ctx, defaultStartTimeout)
	defer cancel()
	p, err := s.createPage(ctx, plan.proc, plan.contextID, plan.url)
	s.mu.Lock()
	s.opening = nil
	close(plan.opening)
	if s.closed || s.proc != plan.proc || s.contextID != plan.contextID {
		// The suspension or the close set the status; the page's target went
		// with the browser context, or with the browser.
		s.mu.Unlock()
		if p != nil {
			p.stop()
		}
		return
	}
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	if err != nil {
		slog.Warn("browser: open the last page of a browser tab again", "tab_id", s.tabID, "error", err)
		s.statusMessage = fmt.Sprintf("%s, and the tab could not open it again: %v. Open a page from the Pages menu, or with `leapmux browser page new`.", plan.reason, err)
	} else {
		s.pages[p.id] = p
		s.active = p.id
		// A page at about:blank loads nothing more; any other page counts
		// as reopened until it loads.
		if plan.url != AboutBlank && !p.lifecycle["load"] {
			s.reopened = p
		}
		s.statusMessage = plan.reason + ", so the tab opened it again."
	}
	s.reopenStatus = s.statusMessage
	s.mu.Unlock()
	if err == nil {
		s.syncInputGuard()
	}
	s.changed()
}

// clearReopenStatusLocked clears the status message that a reopen set. The
// caller holds mu.
func (s *Session) clearReopenStatusLocked() {
	if s.reopenStatus != "" && s.statusMessage == s.reopenStatus {
		s.statusMessage = ""
	}
	s.reopenStatus = ""
}

// onTargetInfoChanged updates a page's title and URL. The page reads its
// history again when the browser reports a new URL, even if the renderer
// already reported it. The renderer's first history read can precede the
// browser's commit.
func (s *Session) onTargetInfoChanged(info *target.Info) {
	s.mu.Lock()
	changed := false
	var navigated []*Page
	for _, p := range s.pages {
		if p.targetID != info.TargetID {
			continue
		}
		if p.browserTargetURL != info.URL {
			p.browserTargetURL = info.URL
			navigated = append(navigated, p)
		}
		if p.title == info.Title && p.url == info.URL {
			continue
		}
		p.title = info.Title
		p.url = info.URL
		changed = true
	}
	s.mu.Unlock()
	for _, p := range navigated {
		p.scheduleHistoryRefresh()
	}
	if changed {
		s.changed()
	}
}

// ownsContext reports whether the session runs in contextID, a context that
// it created in the shared browser.
func (s *Session) ownsContext(contextID cdp.BrowserContextID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return contextID != "" && s.contextID == contextID
}

// runsOn reports whether the session's open runs in the browser proc.
func (s *Session) runsOn(proc *browserProcess) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proc != nil && s.proc == proc
}

// commitMainFrame records a committed main-frame URL of a page: the stored
// URL follows the active page, and the hand-back window ends. A navigation
// of the active page after a reopened page loaded also ends the status
// message of the reopen.
func (s *Session) commitMainFrame(p *Page, url string) {
	s.mu.Lock()
	s.navigatedSinceHandBack = true
	if s.active == p.id && URLAllowed(url) == nil {
		s.url = url
	}
	if s.active == p.id && s.reopened == nil {
		s.clearReopenStatusLocked()
	}
	s.mu.Unlock()
	s.changed()
}

// Navigate loads url in a page, the active page for an empty id.
func (s *Session) Navigate(ctx context.Context, pageID, url string) error {
	p, err := s.page(pageID)
	if err != nil {
		return err
	}
	return p.navigate(ctx, url)
}

// SetController sets the session's controller, as SetBrowserControl does. A
// change from USER to AGENT starts the window in which the network ring
// still withholds the page's requests from agents. An explicit change clears
// the picker's record that it took control, and every change to AGENT turns
// the picker off, so an agent's click never becomes a pick. Setting USER
// withdraws every waiting approval and closes the raw CDP endpoint, and
// setting AGENT (the hand-back) clears the agent's hand-off request. In a
// windowed browser, the change sets or lifts the pages' input guard before
// it is published (window.go).
func (s *Session) SetController(controller leapmuxv1.BrowserController) {
	s.setController(controller, false)
}

// setController changes the controller. byPicker marks the picker's own
// change: taking control for a pick records it, and the change back clears
// the record.
func (s *Session) setController(controller leapmuxv1.BrowserController, byPicker bool) {
	s.mu.Lock()
	previous := s.controller
	s.controller = controller
	s.pickerTookControl = byPicker && controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	var stopPicking *Page
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT && s.pickerActive {
		stopPicking = s.pickerPage
		s.pickerActive = false
		s.pickerPage = nil
		s.highlighted = ""
	}
	if previous == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER && controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
		s.handBackAt = s.m.clock.Now()
		s.navigatedSinceHandBack = false
	}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER && s.agentCancel != nil {
		// The agent's action in flight fails with "the user took control",
		// before the new controller is published.
		s.agentCancel(errUserTookControl)
	}
	handoffEnded := false
	closeCDP := func() {}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		// So do the agents' actions that wait for an approval, and a raw CDP
		// client never acts while the user controls.
		s.trust.withdrawAllLocked(&RefusedError{Message: msgUserTookControl})
		closeCDP = s.detachCDPLocked(cdpReasonUserTookControl)
	} else {
		// A popup is the user's: it closes when the agents take over, and
		// the hand-back answers the agent's hand-off.
		s.popup = nil
		handoffEnded = s.endHandoffLocked()
	}
	s.mu.Unlock()
	if handoffEnded {
		s.reportHandoffEnded()
	}
	// Before the control change returns, so no raw CDP message reaches the
	// browser after the caller sees USER.
	closeCDP()
	if stopPicking != nil {
		go stopPicking.stopInspecting()
	}
	if previous != controller {
		s.setWorldModes(controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	}
	// Before the change is published: under USER, the input that the user
	// gives a shown window reaches the page; under AGENT, it no longer does
	// (window.go).
	s.syncInputGuard()
	s.changed()
}
