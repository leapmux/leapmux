package browser

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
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
	restartID              string
	closed                 bool
	key                    SessionKey
	url                    string
	controller             leapmuxv1.BrowserController
	controllerRevision     uint64
	handBackAt             time.Time
	navigatedSinceHandBack bool
	viewport               *leapmuxv1.BrowserViewport

	// proc runs the session while it is open; contextID is its browser
	// context, empty for a profile's session, which uses the default context
	// of its own process, profile.
	proc      *browserProcess
	contextID cdp.BrowserContextID
	profile   *profileReservation
	proxy     *EgressProxy
	// route carries the proxy's connections through the network Worker of a
	// routed session; nil for a session that dials from this Worker.
	// routeStatus is the status message that the route stated while it could
	// not open again (route.go). statusRouteError is the route error whose
	// text a status message took, so the state identifies its network Worker while
	// that text is still the message. Guarded by mu.
	route            *sessionRoute
	routeStatus      string
	statusRouteError *RouteError
	pages            map[string]*Page
	pageOpenings     map[*pageOpening]struct{}
	active           string
	activeRevision   uint64
	nextPage         int
	opening          chan struct{}
	openingLoss      *pageLoss
	openFlight       *sessionOpen

	openInvalidated chan struct{}
	subscribers     map[chan struct{}]struct{}

	// refs maps the session's refs to nodes; it has its own lock.
	refs *RefTable

	// popup is the <select> popup that the user opened; nil when none is.
	popup *popup

	// The current picker and the activation that owns temporary control.
	// Guarded by mu.
	picker        *pickerActivation
	pickerControl *pickerActivation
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
	// A window's new screencast has not supplied a frame to its viewers yet.
	windowFrameSeed *screencast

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
	var restartID string
	if key.Restored {
		status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
		restartID = rand.Text()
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
		m:               m,
		tabID:           key.TabID,
		openInvalidated: make(chan struct{}),
		key:             key,
		url:             url,
		status:          status,
		restartID:       restartID,
		controller:      controller,
		viewport:        &leapmuxv1.BrowserViewport{Width: defaultViewportWidth, Height: defaultViewportHeight, DeviceScaleFactor: 1},
		pages:           map[string]*Page{},
		subscribers:     map[chan struct{}]struct{}{},
		refs:            NewRefTable(),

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
	previous := s.key.BoundAgentID
	s.key.BoundAgentID = agentID
	disconnect := s.revokeRawCDPAgentLocked(previous)
	if previous != "" && !s.agentMayUseLocked(previous) {
		delete(s.trust.admitted, previous)
		for _, pending := range slices.Clone(s.trust.waiting) {
			if pending.approval.GetAgentId() == previous {
				s.resolveApprovalLocked(pending, approvalOutcome{err: &RefusedError{Message: msgOtherAgent}})
			}
		}
	}
	s.mu.Unlock()
	disconnect()
	s.changed()
}

// URL is the URL that the session reopens at: the last committed main-frame
// URL of its active page, or the payload's URL before any commit.
func (s *Session) URL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.url
}

// TabPageMetadata is the active page's URL and title for the private tab payload.
type TabPageMetadata struct {
	URL   string
	Title string
}

// TabPage returns the last committed URL and the active page's title. It
// reports false when no page is active, such as while the session is suspended.
func (s *Session) TabPage() (TabPageMetadata, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	metadata := TabPageMetadata{URL: s.url}
	page := s.pages[s.active]
	if page == nil {
		return metadata, false
	}
	// A target update can arrive before the navigation commits. Wait for the
	// URL of the title to match the URL the tab keeps.
	if page.url == metadata.URL {
		const maxTabPageTitleBytes = 2048
		metadata.Title = capUTF8(page.title, maxTabPageTitleBytes)
	}
	return metadata, true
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
		TabId:             s.tabID,
		Status:            s.status,
		StatusMessage:     s.statusMessage,
		ActivePageId:      s.active,
		Controller:        s.controller,
		Viewport:          cloneViewport(s.viewport),
		PersistentProfile: s.key.Profile != "",
	}
	state.Pages = s.pageInfosLocked()
	if active := s.selectablePageLocked(s.active); active != nil && active.dialog != nil {
		state.Dialog = cloneDialog(active.dialog)
	}
	if active := s.pages[s.active]; active != nil && active.chooser != nil {
		state.FileChooser = active.chooser.state()
	}
	if s.picker != nil {
		state.PickerActive = true
		state.PickerActivationId = s.picker.id
	}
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
	if s.restartID != "" {
		state.Restart = &leapmuxv1.BrowserRestart{Id: s.restartID}
	}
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
	return s.pageInfosLocked()
}

func (s *Session) pageInfosLocked() []*leapmuxv1.BrowserPage {
	pages := s.sortedPagesLocked()
	for opening := range s.pageOpenings {
		if popup := s.selectablePopupPageLocked(opening); popup != nil {
			pages = append(pages, popup)
		}
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].number < pages[j].number })
	var infos []*leapmuxv1.BrowserPage
	for _, page := range pages {
		info := page.infoLocked()
		if s.pages[page.id] == nil {
			info.Loading = true
		}
		infos = append(infos, info)
	}
	return infos
}

// selectablePopupPageLocked exposes an opening popup once it needs an answer.
// A selected popup stays visible until its setup completes or the page ends.
func (s *Session) selectablePopupPageLocked(opening *pageOpening) *Page {
	popup := opening.popupPage
	if popup == nil || opening.ended || (popup.dialog == nil && s.active != popup.id) {
		return nil
	}
	return popup
}

func (s *Session) selectablePageLocked(pageID string) *Page {
	if p := s.pages[pageID]; p != nil {
		return p
	}
	for opening := range s.pageOpenings {
		if p := s.selectablePopupPageLocked(opening); p != nil && p.id == pageID {
			return p
		}
	}
	return nil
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
	p, err := s.resolvePageLocked(pageID)
	if err == nil && s.pages[p.id] != p {
		return nil, errPagePreparing
	}
	return p, err
}

var errPagePreparing = &RefusedError{Message: "the browser page is still getting ready"}

func (s *Session) resolvePageLocked(pageID string) (*Page, error) {
	if pageID == "" {
		pageID = s.active
	}
	p := s.selectablePageLocked(pageID)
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
	s.mu.Lock()
	invalidated := s.openInvalidated
	for {
		if s.closed {
			s.mu.Unlock()
			return errSessionClosed
		}
		if err := context.Cause(ctx); err != nil {
			s.mu.Unlock()
			return err
		}
		if s.openInvalidated != invalidated {
			s.mu.Unlock()
			return errSessionSuspended
		}
		if s.opening != nil {
			opening := s.opening
			s.mu.Unlock()
			select {
			case <-opening:
			case <-invalidated:
			case <-ctx.Done():
				return ctx.Err()
			}
			s.mu.Lock()
			continue
		}
		if s.proc != nil {
			s.mu.Unlock()
			return nil
		}
		openCtx, cancel := context.WithCancel(ctx)
		flight := &sessionOpen{done: make(chan struct{}), cancel: cancel}
		s.opening = flight.done
		s.openFlight = flight
		s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
		s.mu.Unlock()
		s.changed()
		err := s.open(openCtx, flight)
		cancel()
		s.mu.Lock()
		if invalid := s.openErrorLocked(flight); invalid != nil {
			err = invalid
			if s.m.ctx.Err() != nil {
				err = ErrShutdown
			}
		} else if err != nil {
			s.status = sessionStatusOf(err)
			s.statusMessage = err.Error()
			s.statusRouteError = nil
			var routeErr *RouteError
			if errors.As(err, &routeErr) {
				s.statusRouteError = routeErr
			}
		}
		s.openFlight = nil
		reopen := s.finishPageOpenLocked()
		s.mu.Unlock()
		if reopen != nil {
			go s.reopenLastPage(reopen)
		}
		s.changed()
		if reopen != nil && err == nil {
			s.mu.Lock()
			continue
		}
		return err
	}
}

// sessionOpen owns a first open's resources through their publication or
// disposal. Its identity changes when a session suspends or closes.
type sessionOpen struct {
	done   chan struct{}
	cancel context.CancelFunc
	// proc is the process the open uses, once known. The session's mu guards it.
	proc      *browserProcess
	contextID cdp.BrowserContextID
}

// open runs the steps of EnsureOpen. When a step fails, or the session
// closed while a step ran, it undoes the steps before it, so a failed open
// leaves no route, listener, browser process of a profile, browser context,
// or page.
//
// A routed session opens its route first, before it starts the browser: a
// network Worker that is offline fails the open without a browser start. Its
// proxy then dials through the route instead of the Worker's own dialer.
func (s *Session) open(ctx context.Context, flight *sessionOpen) (err error) {
	route, err := s.openRoute(ctx, flight)
	if err != nil {
		return err
	}
	profileName := s.key.Profile
	var proc *browserProcess
	dial := s.m.cfg.Dialer.Dial
	if route != nil {
		dial = route.Dial
	}
	proxy := NewEgressProxy(dial)
	var profile *profileReservation
	var contextID cdp.BrowserContextID
	var first *Page
	var opening *pageOpening
	defer func() {
		if opening != nil {
			defer s.releasePageSlot(opening)
		}
		if err == nil {
			return
		}
		if opening != nil {
			s.discardPage(opening, first)
		}
		s.mu.Lock()
		for popup := range s.pageOpenings {
			if popup.waitingFor == flight {
				delete(s.pageOpenings, popup)
			}
		}
		s.mu.Unlock()
		openResources{m: s.m, proc: proc, contextID: contextID, profile: profile, proxy: proxy, route: route}.release()
	}()
	if profileName == "" {
		if proc, err = s.m.process(ctx); err != nil {
			return err
		}
		if err := s.checkOpening(ctx, flight, proc); err != nil {
			return err
		}
	}
	proxyURL, err := proxy.Listen()
	if err != nil {
		return err
	}
	if err := s.checkOpening(ctx, flight, proc); err != nil {
		return err
	}
	if profileName != "" {
		// The profile's process takes the session's proxy as its
		// browser-wide proxy, and the session uses its default context.
		if profile, err = s.m.startProfile(ctx, s, proxyURL); err != nil {
			return err
		}
		proc = profile.proc
	} else {
		if contextID, err = s.createBrowserContext(ctx, proc, proxyURL); err != nil {
			return err
		}
	}
	if err := s.checkOpening(ctx, flight, proc); err != nil {
		return err
	}
	if err := s.setDownloadBehavior(ctx, proc, contextID); err != nil {
		return err
	}
	if err := s.checkOpening(ctx, flight, proc); err != nil {
		return err
	}
	s.mu.Lock()
	if err := s.openErrorLocked(flight); err != nil {
		s.mu.Unlock()
		return err
	}
	flight.contextID = contextID
	opening = s.reservePageLocked(proc)
	s.mu.Unlock()
	first, err = s.createPage(ctx, opening, contextID, s.URL())
	if err != nil {
		return err
	}
	s.mu.Lock()
	if err := s.openErrorLocked(flight); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return err
	}
	if connEnded(proc) {
		s.mu.Unlock()
		return cdpconn.ErrClosed
	}
	if err := s.publishPageLocked(opening, first); err != nil {
		s.mu.Unlock()
		return err
	}
	s.proc = proc
	s.contextID = contextID
	s.profile = profile
	s.proxy = proxy
	s.route = route
	s.routeStatus = ""
	s.setActivePageLocked(first.id)
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	s.statusMessage = ""
	var popups []*pageOpening
	for popup := range s.pageOpenings {
		if popup.waitingFor == flight {
			popup.waitingFor = nil
			popups = append(popups, popup)
		}
	}
	s.mu.Unlock()
	for _, popup := range popups {
		go s.adoptPopup(popup)
	}
	// Before the open returns, so no agent input reaches the first page of a
	// windowed browser before its input guard holds (window.go).
	s.syncInputGuard()
	return nil
}

// createBrowserContext receives Chromium's reply even after an open was
// cancelled. When its caller leaves, it owns disposal of the context.
func (s *Session) createBrowserContext(ctx context.Context, proc *browserProcess, proxyURL string) (cdp.BrowserContextID, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type reply struct {
		id  cdp.BrowserContextID
		err error
	}
	replied := make(chan reply)
	go func() {
		createCtx, cancel := context.WithTimeout(s.m.ctx, defaultStartTimeout)
		defer cancel()
		var created target.CreateBrowserContextResult
		err := proc.conn.Call(createCtx, "", target.CommandCreateBrowserContext, &target.CreateBrowserContextParams{
			DisposeOnDetach: ptr(true),
			ProxyServer:     proxyURL,
			// <-loopback> sends localhost and *.localhost through the proxy
			// too. Without it Chromium connects to them directly.
			ProxyBypassList: "<-loopback>",
		}, &created)
		if err != nil && errors.Is(createCtx.Err(), context.DeadlineExceeded) {
			// Chromium did not identify the context. Closing CDP
			// disposes the contexts created with DisposeOnDetach.
			_ = proc.conn.Close()
		}
		select {
		case replied <- reply{id: created.BrowserContextID, err: err}:
		case <-ctx.Done():
			if created.BrowserContextID != "" {
				openResources{m: s.m, proc: proc, contextID: created.BrowserContextID}.release()
			}
		}
	}()
	select {
	case result := <-replied:
		if result.err != nil {
			return result.id, fmt.Errorf("open the tab's browser context: %w", result.err)
		}
		return result.id, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

var errSessionSuspended = errors.New("the browser tab was suspended")

// openErrorLocked checks the generation before an open publishes its result.
func (s *Session) openErrorLocked(flight *sessionOpen) error {
	if s.closed {
		return errSessionClosed
	}
	if s.openFlight != flight {
		return errSessionSuspended
	}
	return nil
}

func (s *Session) checkOpening(ctx context.Context, flight *sessionOpen, proc *browserProcess) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.openErrorLocked(flight); err != nil {
		return err
	}
	flight.proc = proc
	return ctx.Err()
}

// pageOpening reserves one page slot and records a target end during setup.
type pageOpening struct {
	proc             *browserProcess
	target           target.ID
	ended            bool
	end              pageEnd
	targetInfo       *target.Info
	metadataRevision uint64
	cleanupPending   bool
	// waitingFor owns a popup until its initial session open publishes.
	waitingFor *sessionOpen
	// popupPage owns the attached page until setup and its window guard finish.
	popupPage *Page
	// A target can end before Chromium replies to Target.createTarget.
	// The opening keeps those events only until the reply identifies its target.
	earlyEnds map[target.ID]pageEnd
}

func (s *Session) reservePageLocked(proc *browserProcess) *pageOpening {
	opening := &pageOpening{proc: proc}
	if s.pageOpenings == nil {
		s.pageOpenings = make(map[*pageOpening]struct{})
	}
	s.pageOpenings[opening] = struct{}{}
	return opening
}

func (s *Session) releasePageSlot(opening *pageOpening) {
	s.mu.Lock()
	if !opening.cleanupPending {
		delete(s.pageOpenings, opening)
	}
	s.mu.Unlock()
}

func (s *Session) finishPageCleanup(opening *pageOpening) {
	s.mu.Lock()
	delete(s.pageOpenings, opening)
	s.mu.Unlock()
}

func (s *Session) pageOpeningErrorLocked(opening *pageOpening) error {
	if _, pending := s.pageOpenings[opening]; !pending {
		return errSessionSuspended
	}
	if opening.ended {
		if opening.end == pageCrashed {
			return errors.New("the page crashed before setup finished")
		}
		return errors.New("the page closed before setup finished")
	}
	return nil
}

func (s *Session) publishPageLocked(opening *pageOpening, p *Page) error {
	if err := s.pageOpeningErrorLocked(opening); err != nil {
		return err
	}
	if info := opening.targetInfo; info != nil && info.URL == p.url {
		p.title = info.Title
		p.browserTargetURL = info.URL
	}
	p.metadataRevision = opening.metadataRevision
	delete(s.pageOpenings, opening)
	s.pages[p.id] = p
	if s.active == p.id && p.committedURL != "" {
		s.url = p.committedURL
	}
	return nil
}

func (s *Session) setActivePageLocked(pageID string) {
	if s.active != pageID {
		s.popup = nil
		s.active = pageID
		s.activeRevision++
		if page := s.pages[pageID]; page != nil && page.committedURL != "" {
			s.url = page.committedURL
		}
	}
}

// discardPage closes a target whose setup failed or whose session stopped
// before publication. Chromium already removed a destroyed target.
func (s *Session) discardPage(opening *pageOpening, p *Page) {
	if p != nil {
		p.stop()
	}
	s.mu.Lock()
	targetID := opening.target
	destroyed := opening.ended && opening.end == pageClosed
	s.mu.Unlock()
	if targetID != "" && !destroyed {
		s.closePageTarget(opening.proc, targetID)
	}
}

// discardFailedPage keeps a canceled action from waiting for Chromium to
// close its unpublished page. The cleanup retains the page slot.
func (s *Session) discardFailedPage(ctx context.Context, opening *pageOpening, p *Page) {
	if ctx.Err() == nil {
		s.discardPage(opening, p)
		return
	}
	s.mu.Lock()
	if opening.cleanupPending {
		s.mu.Unlock()
		return
	}
	opening.cleanupPending = true
	s.mu.Unlock()
	go func() {
		defer s.finishPageCleanup(opening)
		s.discardPage(opening, p)
	}()
}

func (s *Session) closePageTarget(proc *browserProcess, id target.ID) {
	ctx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
	defer cancel()
	if err := proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: id}, nil); err != nil && !errors.Is(err, cdpconn.ErrClosed) {
		slog.Debug("browser: close a page", "tab_id", s.tabID, "error", err)
	}
}

// requestPageTarget lets the caller leave even after Chromium accepted a
// create request. The goroutine closes an unclaimed target when its reply
// arrives and releases the reserved slot only after cleanup.
func (s *Session) requestPageTarget(ctx context.Context, opening *pageOpening, params *target.CreateTargetParams) (target.ID, error) {
	type creationResult struct {
		targetID target.ID
		err      error
	}
	result := make(chan creationResult)
	callerLeft := make(chan struct{})
	go func() {
		createCtx, cancel := context.WithTimeout(s.m.ctx, pageCallTimeout)
		defer cancel()
		var created target.CreateTargetResult
		err := context.Cause(ctx)
		if err == nil {
			err = opening.proc.conn.Call(createCtx, "", target.CommandCreateTarget, params, &created)
			if err != nil && errors.Is(createCtx.Err(), context.DeadlineExceeded) {
				// Chromium might still create a target whose ID we cannot
				// recover. Closing CDP lets the manager reap that browser.
				_ = opening.proc.conn.Close()
			}
		}
		select {
		case result <- creationResult{targetID: created.TargetID, err: err}:
		case <-callerLeft:
			defer s.finishPageCleanup(opening)
			if err == nil && created.TargetID != "" {
				s.mu.Lock()
				end, ended := opening.earlyEnds[created.TargetID]
				s.mu.Unlock()
				if !ended || end != pageClosed {
					s.closePageTarget(opening.proc, created.TargetID)
				}
			}
		}
	}()
	select {
	case reply := <-result:
		return reply.targetID, reply.err
	case <-ctx.Done():
		s.mu.Lock()
		opening.cleanupPending = true
		s.mu.Unlock()
		close(callerLeft)
		return "", context.Cause(ctx)
	}
}

// createPage opens a page in the session's context at url and attaches to it.
func (s *Session) createPage(ctx context.Context, opening *pageOpening, contextID cdp.BrowserContextID, url string) (*Page, error) {
	proc := opening.proc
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetID, err := s.requestPageTarget(ctx, opening, params)
	if err != nil {
		return nil, fmt.Errorf("open a page: %w", err)
	}
	s.mu.Lock()
	opening.target = targetID
	opening.end, opening.ended = opening.earlyEnds[targetID]
	opening.earlyEnds = nil
	err = s.pageOpeningErrorLocked(opening)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.attachPage(ctx, proc, targetID)
	if err != nil {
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
	p, err := s.attachPageTarget(ctx, proc, targetID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	viewport := cloneViewport(s.viewport)
	s.mu.Unlock()
	if err := p.start(ctx, viewport); err != nil {
		p.stop()
		return nil, err
	}
	if proc.windowed {
		s.hideNewWindow(ctx, p)
	}
	return p, nil
}

func (s *Session) attachPageTarget(ctx context.Context, proc *browserProcess, targetID target.ID) (*Page, error) {
	var attached target.AttachToTargetResult
	if err := proc.conn.Call(ctx, "", target.CommandAttachToTarget, &target.AttachToTargetParams{TargetID: targetID, Flatten: ptr(true)}, &attached); err != nil {
		return nil, fmt.Errorf("attach to a page: %w", err)
	}
	s.mu.Lock()
	s.nextPage++
	number := s.nextPage
	s.mu.Unlock()
	return newPage(s, proc, number, targetID, string(attached.SessionID)), nil
}

// ptr returns a pointer to v, for the optional fields of cdproto's params.
func ptr[T any](v T) *T { return &v }

// pageID formats a page number.
func pageID(number int) string { return "p" + strconv.Itoa(number) }

// suspend closes the session's browser context and pages and keeps the
// session, which reopens at its stored URL on its next use. message, when not
// empty, becomes the state's status message.
func (s *Session) suspend(message string) {
	s.suspendOn(nil, message)
}

// suspendOn suspends the session that used proc and publishes its state.
func (s *Session) suspendOn(proc *browserProcess, message string) {
	if release := s.detachForSuspension(proc, message); release != nil {
		release()
		s.changed()
	}
}

// detachForSuspension takes the open resources of the matching process. A
// nil process suspends any generation, as when its workspace is archived.
// The caller releases the resources before notifying session observers.
func (s *Session) detachForSuspension(proc *browserProcess, message string) func() {
	s.mu.Lock()
	if s.closed || (proc != nil && s.proc != proc && (s.openFlight == nil || s.openFlight.proc != proc)) {
		s.mu.Unlock()
		return nil
	}
	held := s.detachLocked()
	if held.proc != nil {
		s.restartID = rand.Text()
	}
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	s.statusMessage = message
	// The raw CDP clients' pages are gone; the endpoint stays, and a client
	// that connects again finds the reopened pages.
	disconnectCDP := s.disconnectCDPClientsLocked(cdpReasonBrowserStopped)
	s.mu.Unlock()
	return func() {
		disconnectCDP()
		held.release()
	}
}

// close ends the session for good: an open in flight fails at its next step,
// and the browser context, the pages, the proxy, and the raw CDP endpoint go
// away.
func (s *Session) close() {
	s.closeAt(s.m.clock.Now().Add(closeGrace))
}

func (s *Session) closeAt(deadline time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	held := s.detachLocked()
	s.withdrawAllApprovalsLocked(errSessionClosed)
	handoffEnded := s.endHandoffLocked()
	closeCDP := s.detachCDPLocked(cdpReasonTabClosed)
	s.mu.Unlock()
	if handoffEnded {
		s.reportHandoffEnded()
	}
	closeCDP()
	s.closeViewers()
	held.releaseAt(deadline)
	s.changed()
}

// openResources are what an open session holds and its suspension or close
// releases.
type openResources struct {
	m         *Manager
	stopPages []func()
	proc      *browserProcess
	contextID cdp.BrowserContextID
	profile   *profileReservation
	proxy     *EgressProxy
	route     *sessionRoute
	// windowHold is the hold of a shown window; nil when none was shown.
	windowHold func()
}

// detachLocked takes the session's open resources away from it. Its
// downloads in progress end with its browser context, and its shown window
// with its pages.
func (s *Session) detachLocked() openResources {
	close(s.openInvalidated)
	s.openInvalidated = make(chan struct{})
	if s.openFlight != nil {
		s.openFlight.cancel()
		s.openFlight = nil
	}
	held := openResources{m: s.m, proc: s.proc, contextID: s.contextID, profile: s.profile, proxy: s.proxy, route: s.route, windowHold: s.windowHold}
	for _, page := range s.sortedPagesLocked() {
		held.stopPages = append(held.stopPages, page.retireLocked())
	}
	for opening := range s.pageOpenings {
		if opening.popupPage != nil {
			held.stopPages = append(held.stopPages, opening.popupPage.retireLocked())
		}
	}
	s.popup = nil
	s.clearPickerLocked()
	s.pickerControl = nil
	s.dropUnfinishedDownloadsLocked()
	s.pages = map[string]*Page{}
	s.pageOpenings = nil
	s.openingLoss = nil
	s.setActivePageLocked("")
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
	h.releaseAt(h.m.clock.Now().Add(closeGrace))
}

func (h openResources) releaseAt(deadline time.Time) {
	if h.windowHold != nil {
		defer h.windowHold()
	}
	for _, stop := range h.stopPages {
		stop()
	}
	if h.profile != nil {
		h.m.stopProfileAt(h.profile, deadline)
	}
	if remaining := deadline.Sub(h.m.clock.Now()); h.proc != nil && h.contextID != "" && remaining > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), remaining)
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
func (s *Session) onTargetCreated(proc *browserProcess, info *target.Info) {
	if info.Type != "page" || (info.OpenerID == "" && info.OpenerFrameID == "") {
		return
	}
	s.mu.Lock()
	var waitingFor *sessionOpen
	contextID := s.contextID
	if s.proc != proc && s.openFlight != nil && s.openFlight.proc == proc {
		waitingFor = s.openFlight
		contextID = waitingFor.contextID
	}
	if s.closed || (s.proc != proc && waitingFor == nil) || (contextID != "" && contextID != info.BrowserContextID) {
		s.mu.Unlock()
		return
	}
	for _, p := range s.pages {
		if p.targetID == info.TargetID {
			s.mu.Unlock()
			return
		}
	}
	for opening := range s.pageOpenings {
		if opening.target == info.TargetID {
			s.mu.Unlock()
			return
		}
	}
	if len(s.pages)+len(s.pageOpenings) >= MaxPages {
		var opener *Page
		for _, p := range s.pages {
			if p.targetID == info.OpenerID {
				opener = p
				break
			}
		}
		s.mu.Unlock()
		go func() {
			s.closePageTarget(proc, info.TargetID)
			if opener != nil {
				opener.logError(fmt.Sprintf("LeapMux closed a page that this page opened: a browser tab holds at most %d pages", MaxPages))
			}
		}()
		return
	}
	opening := s.reservePageLocked(proc)
	opening.target = info.TargetID
	opening.targetInfo = info
	opening.waitingFor = waitingFor
	s.mu.Unlock()
	if waitingFor == nil {
		go s.adoptPopup(opening)
	}
}

func (s *Session) adoptPopup(opening *pageOpening) {
	defer s.releasePageSlot(opening)
	p, err := s.preparePopup(opening)
	if err != nil {
		s.mu.Lock()
		visible := s.selectablePopupPageLocked(opening) != nil
		opening.popupPage = nil
		var reopen *reopenPlan
		if p != nil {
			reopen = s.endInitializingPopupLocked(p, pageClosed)
		}
		s.mu.Unlock()
		if reopen != nil {
			go s.reopenLastPage(reopen)
		}
		if visible {
			s.changed()
		}
		s.discardPage(opening, p)
		slog.Debug("browser: adopt a popup", "tab_id", s.tabID, "error", err)
		return
	}
	_ = s.syncPageGuard(p)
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
func (s *Session) onTargetDestroyed(proc *browserProcess, targetID target.ID, end pageEnd) {
	s.mu.Lock()
	var closedPopup *Page
	for opening := range s.pageOpenings {
		if opening.proc != proc {
			continue
		}
		switch opening.target {
		case targetID:
			opening.ended, opening.end = true, end
			if opening.popupPage != nil {
				closedPopup = opening.popupPage
			}
		case "":
			if opening.earlyEnds == nil {
				opening.earlyEnds = make(map[target.ID]pageEnd)
			}
			opening.earlyEnds[targetID] = end
		}
	}
	var gone *Page
	for _, p := range s.pages {
		if p.proc == proc && p.targetID == targetID {
			gone = p
			break
		}
	}
	if gone == nil {
		var reopen *reopenPlan
		if closedPopup != nil {
			reopen = s.endInitializingPopupLocked(closedPopup, end)
		}
		s.mu.Unlock()
		if closedPopup != nil {
			closedPopup.stop()
			if reopen != nil {
				go s.reopenLastPage(reopen)
			}
			s.changed()
		}
		return
	}
	releaseHold, publish := s.removePageLocked(gone)
	var reopen *reopenPlan
	if len(s.pages) == 0 && s.opening != nil {
		s.openingLoss = &pageLoss{page: gone, end: end}
	} else {
		reopen = s.planReopenLocked(gone, end)
	}
	s.mu.Unlock()
	releaseHold()
	if end == pageCrashed {
		go s.closePageTarget(gone.proc, gone.targetID)
	}
	if reopen != nil {
		// An action can hold actionMu while waiting for this page to open.
		go s.reopenLastPage(reopen)
	}
	publish()
}

// removePageLocked removes the page and finds the resources to release.
func (s *Session) removePageLocked(p *Page) (func(), func()) {
	finishRetirement := p.retireLocked()
	delete(s.pages, p.id)
	s.selectAfterPageEndsLocked(p)
	if s.picker != nil && s.picker.page == p {
		s.clearPickerLocked()
	}
	windowHold := s.forgetShownLocked(p)
	releaseHold := func() {
		finishRetirement()
		windowHold()
	}
	if picker := s.pickerControl; picker != nil && picker.page == p {
		return releaseHold, s.returnPickerControlLocked(picker)
	}
	return releaseHold, s.changed
}

func (s *Session) selectAfterPageEndsLocked(p *Page) {
	if s.active != p.id {
		return
	}
	if pages := s.sortedPagesLocked(); len(pages) > 0 {
		s.setActivePageLocked(pages[0].id)
		return
	}
	var next *Page
	for opening := range s.pageOpenings {
		if popup := s.selectablePopupPageLocked(opening); popup != nil && (next == nil || popup.number < next.number) {
			next = popup
		}
	}
	if next != nil {
		s.setActivePageLocked(next.id)
	} else {
		s.setActivePageLocked("")
	}
}

// endInitializingPopupLocked gives the active slot back and reopens a page
// if the popup was the last one the session could show.
func (s *Session) endInitializingPopupLocked(p *Page, end pageEnd) *reopenPlan {
	if s.active != p.id {
		return nil
	}
	s.selectAfterPageEndsLocked(p)
	return s.planReopenLocked(p, end)
}

type pageLoss struct {
	page *Page
	end  pageEnd
}

// finishPageOpenLocked releases the open waiters and reserves a replacement
// if the last page disappeared after publication while setup still ran.
func (s *Session) finishPageOpenLocked() *reopenPlan {
	close(s.opening)
	s.opening = nil
	loss := s.openingLoss
	s.openingLoss = nil
	if loss != nil {
		return s.planReopenLocked(loss.page, loss.end)
	}
	return nil
}

// reopenPlan is the reopen of a session's last page: the browser and the
// context that the session ran in when the page went away, the URL to open,
// why the page went away, and the opening that holds EnsureOpen meanwhile.
type reopenPlan struct {
	proc      *browserProcess
	contextID cdp.BrowserContextID
	url       string
	reason    string
	slot      *pageOpening
}

// planReopenLocked decides what follows the end of the page gone. Only the
// last page of an open session is opened again. The reopen runs once: when a
// page that a reopen opened goes away before it loads, the session stays
// without a page, and its status message says so. It returns nil when nothing
// is opened again. The caller holds mu.
func (s *Session) planReopenLocked(gone *Page, end pageEnd) *reopenPlan {
	reopenedBeforeLoad := s.reopened == gone
	if reopenedBeforeLoad {
		s.reopened = nil
	}
	if len(s.pages) > 0 || s.selectablePageLocked(s.active) != nil || s.closed || s.proc == nil || s.opening != nil {
		return nil
	}
	reason := end.endText(gone.proc.windowed)
	if reopenedBeforeLoad {
		s.statusMessage = reason + " again before it loaded, so the tab did not open it again. Open a page from the Pages menu, or with `leapmux browser page new`."
		s.reopenStatus = s.statusMessage
		return nil
	}
	plan := &reopenPlan{proc: s.proc, contextID: s.contextID, url: s.url, reason: reason, slot: s.reservePageLocked(s.proc)}
	s.opening = make(chan struct{})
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
	defer s.releasePageSlot(plan.slot)
	p, err := s.createPage(ctx, plan.slot, plan.contextID, plan.url)
	s.mu.Lock()
	if s.closed || s.proc != plan.proc || s.contextID != plan.contextID {
		s.finishPageOpenLocked()
		// The suspension or the close set the status; the page's target went
		// with the browser context, or with the browser.
		s.mu.Unlock()
		s.discardPage(plan.slot, p)
		return
	}
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	if err == nil {
		err = s.publishPageLocked(plan.slot, p)
	}
	if err != nil {
		slog.Warn("browser: open the last page of a browser tab again", "tab_id", s.tabID, "error", err)
		s.statusMessage = fmt.Sprintf("%s, and the tab could not open it again: %v. Open a page from the Pages menu, or with `leapmux browser page new`.", plan.reason, err)
	} else {
		if s.active == "" {
			s.setActivePageLocked(p.id)
		}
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
	} else {
		s.discardPage(plan.slot, p)
	}
	s.mu.Lock()
	reopen := s.finishPageOpenLocked()
	s.mu.Unlock()
	if reopen != nil {
		go s.reopenLastPage(reopen)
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

// onTargetInfoChanged stores metadata for a page that is opening or updates a
// published page. A published page reads its history again on a new browser
// URL because the renderer's first history read can precede the commit.
func (s *Session) onTargetInfoChanged(proc *browserProcess, info *target.Info) {
	s.mu.Lock()
	refreshHistory, changed := s.updateTargetInfoLocked(proc, info)
	s.mu.Unlock()
	s.finishTargetInfoUpdate(refreshHistory, changed)
}

func (s *Session) updateTargetInfoLocked(proc *browserProcess, info *target.Info) (refreshHistory *Page, changed bool) {
	for opening := range s.pageOpenings {
		if opening.proc == proc && opening.target == info.TargetID {
			opening.metadataRevision++
			opening.targetInfo = info
			return nil, false
		}
	}
	for _, p := range s.pages {
		if p.proc != proc || p.targetID != info.TargetID {
			continue
		}
		p.metadataRevision++
		if p.browserTargetURL != info.URL {
			p.browserTargetURL = info.URL
			refreshHistory = p
		}
		changed = p.title != info.Title || p.url != info.URL
		p.title = info.Title
		p.url = info.URL
		break
	}
	return refreshHistory, changed
}

func (s *Session) finishTargetInfoUpdate(refreshHistory *Page, changed bool) {
	if refreshHistory != nil {
		refreshHistory.scheduleHistoryRefresh()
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
	return contextID != "" && (s.contextID == contextID || (s.openFlight != nil && s.openFlight.contextID == contextID))
}

// runsOn reports whether the session's open runs in the browser proc.
func (s *Session) runsOn(proc *browserProcess) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proc != nil && (s.proc == proc || (s.openFlight != nil && s.openFlight.proc == proc))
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
	s.mu.Lock()
	s.pickerControl = nil
	var picker *pickerActivation
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
		picker = s.clearPickerLocked()
	}
	finish := s.setControllerLocked(controller)
	s.mu.Unlock()
	s.finishPickerAsync(picker)
	finish()
}

// setControllerLocked changes the controller under mu and returns the work
// that must finish after releasing mu.
func (s *Session) setControllerLocked(controller leapmuxv1.BrowserController) func() {
	previous := s.controller
	s.controller = controller
	if previous != controller {
		s.controllerRevision++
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
		s.withdrawAllApprovalsLocked(&RefusedError{Message: msgUserTookControl})
		closeCDP = s.detachCDPLocked(cdpReasonUserTookControl)
	} else {
		// A popup is the user's: it closes when the agents take over, and
		// the hand-back answers the agent's hand-off.
		s.popup = nil
		handoffEnded = s.endHandoffLocked()
	}
	return func() {
		if handoffEnded {
			s.reportHandoffEnded()
		}
		// Before the control change returns, so no raw CDP message reaches the
		// browser after the caller sees USER.
		closeCDP()
		if previous != controller {
			s.setWorldModes()
		}
		// The input guard follows the current controller (window.go).
		s.syncInputGuard()
		s.changed()
	}
}
